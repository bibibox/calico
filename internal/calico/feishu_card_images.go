package calico

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	larksdk "github.com/larksuite/oapi-sdk-go/v3"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

const feishuMaxImageBytes = 10 << 20

func appendFeishuCardImages(els []any, body string, keys []string) []any {
	if len(keys) == 0 {
		return els
	}
	inline := make(map[string]bool)
	for _, m := range feishuMDImageRe.FindAllStringSubmatch(stripMarkdownCodeSpans(body), -1) {
		inline[m[2]] = true
	}
	missing := false
	for _, key := range keys {
		if key == "" {
			missing = true
		} else if !inline[key] {
			els = append(els, map[string]any{
				"tag":        "img",
				"img_key":    key,
				"alt":        map[string]string{"tag": "plain_text", "content": "附件"},
				"scale_type": "fit_horizontal",
				"preview":    true,
			})
		}
	}
	if missing {
		els = append(els, map[string]any{
			"tag": "markdown", "text_size": "notation",
			"content": "<font color='grey'>[附件 · 请在 Calico 查看]</font>",
		})
	}
	return els
}

// Reuse an attached image in place when the reply also references it inline.
// Other Markdown targets retain the normal card sanitizer's behavior.
func feishuCardImageText(e *Entry) string {
	text := e.Text
	if !strings.Contains(text, "[image:") && !strings.Contains(text, "![") {
		return text
	}
	keys := make(map[string]string)
	for i, key := range e.feishuImageKeys {
		if key != "" && i < len(e.Files) {
			keys[e.Files[i]] = key
		}
	}
	rewrite := func(seg string) string {
		seg = pendingImgRe.ReplaceAllStringFunc(seg, func(token string) string {
			if key := keys[token[len("[image:"):len(token)-1]]; key != "" {
				return "![附件](" + key + ")"
			}
			return feishuImagePlaceholder
		})
		return feishuMDImageRe.ReplaceAllStringFunc(seg, func(m string) string {
			sub := feishuMDImageRe.FindStringSubmatch(m)
			if key := keys[strings.Trim(strings.TrimSpace(sub[2]), "<>")]; key != "" {
				return "![" + sub[1] + "](" + key + ")"
			}
			return m
		})
	}
	lines := strings.Split(text, "\n")
	var fence string
	for i, line := range lines {
		if fence != "" {
			if isFeishuFenceClose(line, fence[0], len(fence)) {
				fence = ""
			}
			continue
		}
		if m := feishuFenceOpenRe.FindStringSubmatch(line); m != nil && (m[2][0] != '`' || !strings.ContainsRune(m[3], '`')) {
			fence = m[2]
			continue
		}
		if strings.Contains(line, "[image:") || strings.Contains(line, "![") {
			lines[i] = rewriteFeishuInlineText(line, rewrite)
		}
	}
	return strings.Join(lines, "\n")
}

// Only explicit reply attachments authorize a local read. Never fetch paths
// or URLs found in Markdown, quoted messages or notification summaries.
func (f *FeishuAdapter) uploadCardImages(ctx context.Context, client *larksdk.Client, e *Entry) []string {
	if len(e.Files) == 0 || (!e.Check && len(cleanOptions(e.Options)) == 0) {
		return nil
	}
	home, _ := os.UserHomeDir()
	if f.sp != nil && f.sp.s != nil && f.sp.s.home != "" {
		home = f.sp.s.home
	}
	// Bound all uploads for this card and leave time for the message.
	budget := 10 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/2)
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	keys := make([]string, min(len(e.Files), maxReplyFiles))
	for i := range keys {
		if ctx.Err() != nil {
			break
		}
		p := strings.TrimSpace(e.Files[i])
		if strings.Contains(p, "://") || strings.HasPrefix(p, "//") {
			continue
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".ico", ".tif", ".tiff", ".heic":
			keys[i] = uploadFeishuCardImage(ctx, client, expandIn(home, p))
		}
	}
	return keys
}

// rewindOnEOFSectionReader rewinds to the beginning on EOF so an SDK retry
// (e.g. after evicting an expired access token) re-uploads the full image.
type rewindOnEOFSectionReader struct {
	r *io.SectionReader
}

func (s *rewindOnEOFSectionReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err == io.EOF {
		_, _ = s.r.Seek(0, io.SeekStart)
	}
	return n, err
}

func uploadFeishuCardImage(ctx context.Context, client *larksdk.Client, path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > feishuMaxImageBytes {
		return ""
	}

	// Check the content too, so a renamed text file is not uploaded. Go's
	// DetectContentType does not recognize TIFF or HEIC.
	var header [512]byte
	n, err := file.ReadAt(header[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	if !isFeishuCardImage(header[:n]) {
		return ""
	}
	reader := &rewindOnEOFSectionReader{r: io.NewSectionReader(file, 0, info.Size())}
	req := larkim.NewCreateImageReqBuilder().Body(larkim.NewCreateImageReqBodyBuilder().
		ImageType(larkim.CreateImageImageTypeMessage).Image(reader).Build()).Build()
	resp, err := client.Im.V1.Image.Create(ctx, req)
	if err != nil || resp == nil {
		return ""
	}
	if status := apiRespStatusCode(resp.ApiResp); !resp.Success() || status >= 400 || resp.Data == nil {
		log.Printf("feishu: image upload failed (status=%d, code=%d)", status, resp.Code)
		return ""
	}
	key := strings.TrimSpace(deref(resp.Data.ImageKey))
	if !feishuImageKeyRe.MatchString(key) {
		return ""
	}
	return key
}

func isFeishuCardImage(header []byte) bool {
	if strings.HasPrefix(http.DetectContentType(header), "image/") ||
		bytes.HasPrefix(header, []byte("II*\x00")) || bytes.HasPrefix(header, []byte("MM\x00*")) {
		return true
	}
	if len(header) >= 12 {
		switch string(header[4:12]) {
		case "ftypheic", "ftypheix", "ftypmif1", "ftypmsf1":
			return true
		}
	}
	return false
}

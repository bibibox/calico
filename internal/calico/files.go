package calico

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// readFile lets the web app show or download a file an agent mentions (a report
// it wrote, a chart it drew), read-only. Bytes go out as an opaque download so
// a browser never runs them unless ?as=html is requested for an .html/.htm
// file, which renders inside a strict opaque-origin CSP sandbox. Opening
// an original image inline retains the script-free sandbox, including SVG.
const (
	fileTextMax     = 1 << 20
	fileHTMLMax     = 5 << 20
	fileImageMax    = 20 << 20
	fileVideoMax    = 100 << 20
	fileDownloadMax = 100 << 20
	htmlSandboxCSP  = "sandbox allow-scripts allow-forms allow-popups allow-modals allow-downloads"
)

// imageETag names what as=image answers for a file: its bytes, or a thumbnail made of them at that width.
func imageETag(p string, fi os.FileInfo, thumbW int) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%d\x00%d", p, fi.Size(), fi.ModTime().UnixNano(), thumbW))
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

func isHTMLPath(p string) bool {
	ext := strings.ToLower(path.Ext(strings.TrimSpace(p)))
	return ext == ".html" || ext == ".htm"
}

func videoMIME(p string) (string, bool) {
	switch strings.ToLower(path.Ext(strings.TrimSpace(p))) {
	case ".mp4", ".m4v":
		return "video/mp4", true
	case ".mov":
		return "video/quicktime", true
	case ".webm":
		return "video/webm", true
	default:
		return "", false
	}
}

func setHTMLSandboxHeaders(h http.Header) {
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Del("Content-Disposition")
	h.Set("Content-Security-Policy", htmlSandboxCSP)
	h.Set("Cache-Control", "no-store")
}

var fileImageTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp",
	".gif": "image/gif", ".svg": "image/svg+xml", ".bmp": "image/bmp", ".ico": "image/x-icon",
}

var errInlineImageTooLarge = errors.New("图片超过 20 MB，无法直接预览")

func isInlineImage(q url.Values) bool {
	return q.Get("inline") == "1" && q.Get("as") == "image" && q.Get("w") == "" && q.Get("download") != "1"
}

func setInlineImageHeaders(h http.Header, q url.Values) {
	if ct := fileImageTypes[strings.ToLower(path.Ext(q.Get("path")))]; ct != "" {
		h.Set("Content-Type", ct)
		h.Del("Content-Disposition")
		h.Set("Content-Security-Policy", "sandbox")
		h.Set("X-Content-Type-Options", "nosniff")
	}
}

func setVideoHeaders(h http.Header, ct string) {
	h.Set("Content-Type", ct)
	h.Del("Content-Disposition")
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "no-store")
}

func attachmentDisposition(p string) string {
	name := path.Base(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"))
	if name == "" || name == "." || name == "/" {
		name = "download"
	}
	var ascii strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 0x20 && c <= 0x7e && c != '"' && c != '\\' && c != ';' {
			ascii.WriteByte(c)
		} else {
			ascii.WriteByte('_')
		}
	}
	fallback := strings.TrimSpace(ascii.String())
	if fallback == "" {
		fallback = "download"
	}
	return `attachment; filename="` + fallback + `"; filename*=UTF-8''` + url.PathEscape(name)
}

// Keep original message text and native transcripts intact. Resolve only
// managed attachments and notebook files from the imported data directory.
func (s *Server) importedFilePath(path string) string {
	if s.home == "" || !filepath.IsAbs(path) {
		return path
	}
	for _, base := range []string{legacyDirName, ".calico"} {
		rel, err := filepath.Rel(filepath.Join(s.home, base), path)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		for _, prefix := range []string{"uploads/", "images/", "router/scratch/", "router/memory/"} {
			if strings.HasPrefix(filepath.ToSlash(rel), prefix) {
				return filepath.Join(s.calicoDataDir(), rel)
			}
		}
	}
	return path
}

func (s *Server) readFile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rawPath := q.Get("path")
	as := q.Get("as")
	download := q.Get("download") == "1"
	// exact=1 pins the read to this machine and this path (project artifacts):
	// a miss is a 404, never another machine's or subdirectory's same name.
	exact := q.Get("exact") == "1"
	p := s.importedFilePath(s.expand(rawPath))
	if !download && as == "html" && (!isHTMLPath(rawPath) || !isHTMLPath(p)) {
		writeJSON(w, 400, map[string]any{"error": "仅支持直接打开 .html 或 .htm 文件"})
		return
	}
	const unsupportedVideo = "仅支持在线播放 .mp4 / .mov / .webm / .m4v 视频文件"
	videoPreview := !download && as == "video"
	requestedVideoCT, _ := videoMIME(rawPath)
	if videoPreview && requestedVideoCT == "" {
		writeJSON(w, 400, map[string]any{"error": unsupportedVideo})
		return
	}
	f, err := os.Open(p)
	if os.IsNotExist(err) && !exact {
		// Multi-repo workspace fallback: a repo-relative path such as
		// web/app.js clicked under a workspace root ~/agent-workspace may
		// really live one subdirectory deeper (~/agent-workspace/calico/web/
		// app.js). Resolve only a unique one-level non-hidden hit; multiple
		// hits are an ambiguity the UI must surface instead of guessing.
		if resolved, candidates, found := s.resolveFileSubdirFallback(r); found {
			if len(candidates) > 1 {
				shown := make([]string, 0, len(candidates))
				for _, c := range candidates {
					shown = append(shown, s.tilde(c))
				}
				writeJSON(w, http.StatusNotFound, map[string]any{
					"error":      "多个子目录下都存在该相对路径，无法自动确定，请改用包含仓库目录的完整路径",
					"candidates": shown,
				})
				return
			}
			if len(candidates) == 1 {
				p = resolved
				f, err = os.Open(p)
				if err == nil {
					w.Header().Set("X-Calico-Resolved-Path", url.PathEscape(p))
				}
			}
		}
	}
	switch {
	case os.IsNotExist(err):
		if !s.node && s.herdr != nil && !exact {
			if download && s.tryRemoteDownloadFile(w, r, rawPath) {
				return
			}
			if !download && as == "html" && s.tryRemoteHTMLFile(w, r, rawPath) {
				return
			}
			if videoPreview && s.tryRemoteVideoFile(w, r, rawPath, requestedVideoCT) {
				return
			}
		}
		writeJSON(w, 404, map[string]any{"error": "找不到这个文件"})
		return
	case err != nil:
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	if fi.IsDir() {
		writeJSON(w, 400, map[string]any{"error": "这是一个文件夹"})
		return
	}
	w.Header().Set("X-File-Mtime-Ms", strconv.FormatInt(fi.ModTime().UnixMilli(), 10))
	// A plain exact HEAD only asks whether the file is still there and when it changed: answered without reading it.
	if r.Method == http.MethodHead && exact && as == "" && !download {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-store")
		return
	}
	videoCT, _ := videoMIME(p)
	isVideo := requestedVideoCT != "" && requestedVideoCT == videoCT
	if videoPreview && !isVideo {
		writeJSON(w, 400, map[string]any{"error": unsupportedVideo})
		return
	}
	if download && fi.Size() > fileDownloadMax && !(isVideo && fi.Mode().IsRegular()) {
		writeJSON(w, 413, map[string]any{"error": "文件超过 100 MB，无法通过网页直接下载"})
		return
	}
	if videoPreview && fi.Size() > fileVideoMax {
		w.Header().Set("X-File-Size", strconv.FormatInt(fi.Size(), 10))
		w.Header().Set("X-File-Path", url.PathEscape(s.tilde(p)))
		writeJSON(w, 413, map[string]any{"error": "视频超过 100 MB，无法在线预览"})
		return
	}

	if download {
		h := w.Header()
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", attachmentDisposition(p))
		h.Set("Content-Security-Policy", "sandbox")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
		h.Set("X-File-Kind", "download")
		h.Set("X-File-Size", strconv.FormatInt(fi.Size(), 10))
		h.Set("X-File-Path", url.PathEscape(s.tilde(p)))
		io.CopyN(w, f, fi.Size())
		return
	}

	if as == "video" {
		h := w.Header()
		setVideoHeaders(h, videoCT)
		h.Set("X-File-Kind", "video")
		h.Set("X-File-Size", strconv.FormatInt(fi.Size(), 10))
		h.Set("X-File-Path", url.PathEscape(s.tilde(p)))
		http.ServeContent(w, r, path.Base(p), fi.ModTime(), f)
		return
	}

	if as == "html" {
		b, _ := io.ReadAll(io.LimitReader(f, fileHTMLMax))
		if bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 {
			writeJSON(w, 400, map[string]any{"error": "这个文件不是有效的 HTML 文本"})
			return
		}
		h := w.Header()
		setHTMLSandboxHeaders(h)
		h.Set("X-File-Kind", "html")
		h.Set("X-File-Size", strconv.FormatInt(fi.Size(), 10))
		h.Set("X-File-Path", url.PathEscape(s.tilde(p)))
		w.Write(b)
		return
	}

	cacheControl := "no-store"
	if as == "image" {
		if isInlineImage(q) && fi.Size() > fileImageMax {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": errInlineImageTooLarge.Error()})
			return
		}
		// Kept by the browser, which asks each time whether the file is still the same: one drawn anew shows at once.
		thumbW := parseThumbWidth(q.Get("w"))
		etag := imageETag(p, fi, thumbW)
		cacheControl = "private, no-cache"
		w.Header().Set("Cache-Control", cacheControl)
		w.Header().Set("ETag", etag)
		if etagMatches(r, etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if thumbW > 0 {
			if tr, ok := buildImageThumbnail(p, fi, f, thumbW); ok {
				h := w.Header()
				h.Set("Content-Type", "application/octet-stream")
				h.Set("Content-Disposition", "attachment")
				h.Set("Content-Security-Policy", "sandbox")
				h.Set("X-File-Kind", "image")
				h.Set("X-File-Size", strconv.FormatInt(fi.Size(), 10))
				h.Set("X-File-Path", url.PathEscape(s.tilde(p)))
				h.Set("X-File-Thumb", "1")
				h.Set("X-Thumb-Mime", tr.mime)
				h.Set("X-Image-Width", strconv.Itoa(tr.origW))
				h.Set("X-Image-Height", strconv.Itoa(tr.origH))
				w.Write(tr.data)
				return
			}
			// Rewind after DecodeConfig/Decode probe before falling through to original bytes.
			_, _ = f.Seek(0, io.SeekStart)
		}
	}

	limit := int64(fileTextMax)
	if as == "image" {
		limit = fileImageMax
	}
	b, _ := io.ReadAll(io.LimitReader(f, limit))
	kind := "text"
	if as == "image" {
		kind = "image"
	} else if bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 {
		kind, b = "binary", nil
	}
	if kind == "image" && fi.Size() > limit {
		kind, b = "binary", nil
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", "attachment")
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", cacheControl)
	h.Set("X-File-Kind", kind)
	h.Set("X-File-Size", strconv.FormatInt(fi.Size(), 10))
	h.Set("X-File-Path", url.PathEscape(s.tilde(p)))
	if kind == "image" && isInlineImage(q) {
		setInlineImageHeaders(h, q)
	}
	w.Write(b)
}

// tryRemoteDownloadFile looks across connected online nodes when a direct
// ?download=1 link hits the hub without a machine parameter and is not on hub.
func (s *Server) tryRemoteDownloadFile(w http.ResponseWriter, r *http.Request, rawPath string) bool {
	for _, m := range s.herdr.Machines() {
		if m.Local || !m.Online {
			continue
		}
		client, err := s.herdr.Client(m.ID)
		if err != nil {
			continue
		}
		u := "http://node/api/file?download=1&path=" + url.QueryEscape(rawPath) + fileRelContextSuffix(r)
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			continue
		}
		defer resp.Body.Close()
		h := w.Header()
		for _, k := range []string{"Content-Type", "Content-Disposition", "Content-Security-Policy", "Cache-Control", "Content-Length", "X-File-Kind", "X-File-Size", "X-File-Path", "X-Calico-Resolved-Path"} {
			if v := resp.Header.Get(k); v != "" {
				h.Set(k, v)
			}
		}
		if resp.StatusCode == http.StatusOK {
			h.Set("Content-Type", "application/octet-stream")
			if h.Get("Content-Disposition") == "" {
				h.Set("Content-Disposition", attachmentDisposition(rawPath))
			}
			h.Set("Content-Security-Policy", "sandbox")
		}
		w.WriteHeader(resp.StatusCode)
		if _, video := videoMIME(rawPath); video && resp.StatusCode == http.StatusOK {
			io.Copy(w, resp.Body)
		} else {
			io.Copy(w, io.LimitReader(resp.Body, fileDownloadMax+4096))
		}
		return true
	}
	return false
}

// tryRemoteHTMLFile looks across connected online nodes when a direct ?as=html
// link hits the hub without a machine parameter and the file is not on the hub.
func (s *Server) tryRemoteHTMLFile(w http.ResponseWriter, r *http.Request, rawPath string) bool {
	for _, m := range s.herdr.Machines() {
		if m.Local || !m.Online {
			continue
		}
		client, err := s.herdr.Client(m.ID)
		if err != nil {
			continue
		}
		u := "http://node/api/file?as=html&path=" + url.QueryEscape(rawPath) + fileRelContextSuffix(r)
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			continue
		}
		defer resp.Body.Close()
		h := w.Header()
		for _, k := range []string{"Content-Type", "Content-Security-Policy", "Cache-Control", "X-File-Kind", "X-File-Size", "X-File-Path", "X-Calico-Resolved-Path"} {
			if v := resp.Header.Get(k); v != "" {
				h.Set(k, v)
			}
		}
		if resp.StatusCode == http.StatusOK {
			setHTMLSandboxHeaders(h)
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, io.LimitReader(resp.Body, fileHTMLMax+4096))
		return true
	}
	return false
}

// tryRemoteVideoFile looks across connected online nodes when a direct ?as=video
// request hits the hub without a machine parameter and the video is not on hub.
// Range / If-Range headers are forwarded so Safari / iOS <video> seeking works.
func (s *Server) tryRemoteVideoFile(w http.ResponseWriter, r *http.Request, rawPath, videoCT string) bool {
	for _, m := range s.herdr.Machines() {
		if m.Local || !m.Online {
			continue
		}
		client, err := s.herdr.Client(m.ID)
		if err != nil {
			continue
		}
		u := "http://node/api/file?as=video&path=" + url.QueryEscape(rawPath) + fileRelContextSuffix(r)
		method := r.Method
		if method != http.MethodHead {
			method = http.MethodGet
		}
		req, err := http.NewRequestWithContext(r.Context(), method, u, nil)
		if err != nil {
			continue
		}
		for _, k := range []string{"Range", "If-Range", "If-Modified-Since", "If-Unmodified-Since"} {
			if v := r.Header.Get(k); v != "" {
				req.Header.Set(k, v)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode == http.StatusNotFound {
			resp.Body.Close()
			continue
		}
		defer resp.Body.Close()
		h := w.Header()
		for _, k := range []string{"Content-Type", "Content-Range", "Accept-Ranges", "Content-Length", "Last-Modified", "Content-Security-Policy", "Cache-Control", "X-File-Kind", "X-File-Size", "X-File-Path", "X-Calico-Resolved-Path"} {
			if v := resp.Header.Get(k); v != "" {
				h.Set(k, v)
			}
		}
		if (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent) &&
			(resp.Header.Get("X-File-Kind") == "video" || strings.HasPrefix(resp.Header.Get("Content-Type"), "video/")) {
			setVideoHeaders(h, videoCT)
		}
		w.WriteHeader(resp.StatusCode)
		if method != http.MethodHead {
			io.Copy(w, io.LimitReader(resp.Body, fileVideoMax+4096))
		}
		return true
	}
	return false
}

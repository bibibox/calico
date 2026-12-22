package calico

import (
	"bytes"
	"encoding/binary"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// FileMeta carries lightweight, read-time attachment metadata (such as natural
// image dimensions) so clients can reserve exact aspect-ratio geometry before
// lazy-loaded thumbnails decode. Populated only on API read snapshots; never
// persisted to SQLite.
type FileMeta struct {
	Path string `json:"path"`
	W    int    `json:"w,omitempty"`
	H    int    `json:"h,omitempty"`
}

const (
	maxImageHeaderBytes     = 64 << 10
	maxJPEGHeaderBytes      = 256 << 10
	maxImageDimCacheEntries = 2048
	maxImageDimValue        = 65536
	maxEntryImageProbes     = 12
	missingImageCacheTTL    = 10 * time.Second
)

type imageDimCacheEntry struct {
	size        int64
	modUnixNano int64
	w, h        int
	ok          bool
	missing     bool
	checkedAt   time.Time
}

type imageDimCache struct {
	mu      sync.RWMutex
	entries map[string]imageDimCacheEntry
}

func isRasterImagePath(p string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(p)))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp":
		return true
	default:
		return false
	}
}

func (c *imageDimCache) probe(absPath string) (int, int, bool) {
	if c == nil || absPath == "" || !isRasterImagePath(absPath) {
		return 0, 0, false
	}
	now := time.Now()
	c.mu.RLock()
	cached, found := c.entries[absPath]
	c.mu.RUnlock()
	if found && cached.missing && now.Sub(cached.checkedAt) < missingImageCacheTTL {
		return 0, 0, false
	}

	fi, err := os.Stat(absPath)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 {
		c.store(absPath, imageDimCacheEntry{missing: true, checkedAt: now})
		return 0, 0, false
	}
	size := fi.Size()
	modNano := fi.ModTime().UnixNano()
	if found && !cached.missing && cached.size == size && cached.modUnixNano == modNano {
		return cached.w, cached.h, cached.ok
	}

	w, h, ok := probeImageFileDims(absPath)
	c.store(absPath, imageDimCacheEntry{
		size:        size,
		modUnixNano: modNano,
		w:           w,
		h:           h,
		ok:          ok,
		checkedAt:   now,
	})
	return w, h, ok
}

func (c *imageDimCache) store(absPath string, entry imageDimCacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]imageDimCacheEntry, 64)
	} else if len(c.entries) >= maxImageDimCacheEntries {
		// Evict expired/oldest entries roughly in half to stay bounded without extra structs.
		n := len(c.entries) / 2
		for k := range c.entries {
			if n <= 0 {
				break
			}
			delete(c.entries, k)
			n--
		}
	}
	c.entries[absPath] = entry
}

// probeImageFileDims reads only header bytes to determine natural image width
// and height without full pixel decoding.
func probeImageFileDims(absPath string) (int, int, bool) {
	f, err := os.Open(absPath)
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()

	head, err := io.ReadAll(io.LimitReader(f, maxImageHeaderBytes))
	if err != nil || len(head) < 12 {
		return 0, 0, false
	}

	if w, h, ok := parseWebPDims(head); ok {
		return validImageDims(w, h)
	}
	if w, h, ok := parseBMPDims(head); ok {
		return validImageDims(w, h)
	}

	cfg, format, err := image.DecodeConfig(bytes.NewReader(head))
	if err != nil && isJPEGHeader(head) {
		// Rare JPEG with >64 KiB metadata before SOF: stream up to 256 KiB header only.
		if _, seekErr := f.Seek(0, io.SeekStart); seekErr == nil {
			cfg, format, err = image.DecodeConfig(io.LimitReader(f, maxJPEGHeaderBytes))
		}
	}
	if err != nil {
		return 0, 0, false
	}
	w, h := cfg.Width, cfg.Height
	if format == "jpeg" && jpegExifSwapsAxes(head) {
		w, h = h, w
	}
	return validImageDims(w, h)
}

func validImageDims(w, h int) (int, int, bool) {
	if w <= 0 || h <= 0 || w > maxImageDimValue || h > maxImageDimValue {
		return 0, 0, false
	}
	return w, h, true
}

func isJPEGHeader(b []byte) bool {
	return len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff
}

// parseWebPDims parses VP8, VP8L, and VP8X WebP container headers (first 30 bytes).
func parseWebPDims(b []byte) (int, int, bool) {
	if len(b) < 30 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return 0, 0, false
	}
	switch string(b[12:16]) {
	case "VP8 ":
		if b[23] != 0x9d || b[24] != 0x01 || b[25] != 0x2a {
			return 0, 0, false
		}
		w := int(binary.LittleEndian.Uint16(b[26:28]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(b[28:30]) & 0x3fff)
		return w, h, true
	case "VP8L":
		if b[20] != 0x2f {
			return 0, 0, false
		}
		bits := binary.LittleEndian.Uint32(b[21:25])
		w := int(bits&0x3fff) + 1
		h := int((bits>>14)&0x3fff) + 1
		return w, h, true
	case "VP8X":
		w := (int(b[24]) | int(b[25])<<8 | int(b[26])<<16) + 1
		h := (int(b[27]) | int(b[28])<<8 | int(b[29])<<16) + 1
		return w, h, true
	default:
		return 0, 0, false
	}
}

func parseBMPDims(b []byte) (int, int, bool) {
	if len(b) < 26 || b[0] != 'B' || b[1] != 'M' {
		return 0, 0, false
	}
	dibSize := binary.LittleEndian.Uint32(b[14:18])
	if dibSize == 12 {
		w := int(binary.LittleEndian.Uint16(b[18:20]))
		h := int(binary.LittleEndian.Uint16(b[20:22]))
		return w, h, true
	}
	if dibSize >= 40 {
		w := int(int32(binary.LittleEndian.Uint32(b[18:22])))
		h := int(int32(binary.LittleEndian.Uint32(b[22:26])))
		if h < 0 {
			h = -h
		}
		return w, h, true
	}
	return 0, 0, false
}

// jpegExifSwapsAxes scans JPEG APP1 EXIF Orientation (tag 0x0112) in the
// header buffer and reports whether browsers applying image-orientation: from-image
// swap naturalWidth and naturalHeight (orientations 5, 6, 7, 8).
func jpegExifSwapsAxes(b []byte) bool {
	if !isJPEGHeader(b) {
		return false
	}
	i := 2
	for i+4 <= len(b) {
		if b[i] != 0xff {
			return false
		}
		for i < len(b) && b[i] == 0xff {
			i++
		}
		if i >= len(b) {
			return false
		}
		marker := b[i]
		i++
		if marker == 0xd9 || marker == 0xda { // EOI / SOS
			return false
		}
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd8) {
			continue
		}
		if i+2 > len(b) {
			return false
		}
		segLen := int(binary.BigEndian.Uint16(b[i : i+2]))
		if segLen < 2 || i+segLen > len(b) {
			return false
		}
		seg := b[i+2 : i+segLen]
		if marker == 0xe1 && len(seg) >= 14 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientationSwapsAxes(seg[6:])
		}
		i += segLen
	}
	return false
}

func tiffOrientationSwapsAxes(tiff []byte) bool {
	if len(tiff) < 8 {
		return false
	}
	var bo binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return false
	}
	if bo.Uint16(tiff[2:4]) != 42 {
		return false
	}
	ifdOff := int(bo.Uint32(tiff[4:8]))
	if ifdOff < 8 || ifdOff+2 > len(tiff) {
		return false
	}
	count := int(bo.Uint16(tiff[ifdOff : ifdOff+2]))
	for idx := 0; idx < count; idx++ {
		off := ifdOff + 2 + idx*12
		if off+12 > len(tiff) {
			break
		}
		if bo.Uint16(tiff[off:off+2]) != 0x0112 {
			continue
		}
		typ := bo.Uint16(tiff[off+2 : off+4])
		cnt := bo.Uint32(tiff[off+4 : off+8])
		if typ == 3 && cnt >= 1 {
			orient := bo.Uint16(tiff[off+8 : off+10])
			return orient >= 5 && orient <= 8
		}
		return false
	}
	return false
}

var (
	entryInlineImgTokenRe = regexp.MustCompile(`(?i)\[image:(~/\.calico/images/[0-9a-f]+\.(?:png|jpe?g|gif|webp|bmp))\]`)
	entryInlineAttBlockRe = regexp.MustCompile(`(?:^|\n)附件[：:][ \t]*((?:/|~/)[ \S]*(?:\n(?:/|~/)[ \S]*)*)\s*$`)
	entryMdImgPathRe      = regexp.MustCompile(`!\[[^\]\n]*\]\((<[^>\n]+>|(?:[^()\s"]|\([^()\s"]*\))+)(?:\s+(?:"[^"\n]*"|'[^'\n]*'))?\)`)
)

func looksLikeLocalPath(line string) bool {
	if strings.HasPrefix(line, "/") || strings.HasPrefix(line, "~/") || strings.HasPrefix(line, "./") || strings.HasPrefix(line, "../") {
		return true
	}
	return len(line) >= 3 && ((line[0] >= 'A' && line[0] <= 'Z') || (line[0] >= 'a' && line[0] <= 'z')) && line[1] == ':' && line[2] == '\\'
}

func extractEntryImagePaths(e *Entry) []string {
	if e == nil {
		return nil
	}
	txt := e.Text
	hasImgTok := strings.Contains(txt, "[image:")
	hasAtt := strings.Contains(txt, "附件：") || strings.Contains(txt, "附件:")
	hasMdImg := strings.Contains(txt, "![")
	if len(e.Files) == 0 && !hasImgTok && !hasAtt && !hasMdImg {
		return nil
	}

	var out []string
	seen := make(map[string]bool, 4)
	add := func(raw string) {
		if len(out) >= maxEntryImageProbes {
			return
		}
		p := strings.TrimSpace(raw)
		if p == "" || strings.Contains(p, "://") || strings.HasPrefix(p, "//") || !isRasterImagePath(p) {
			return
		}
		if seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}

	for _, f := range e.Files {
		add(f)
	}
	if hasImgTok {
		for _, m := range entryInlineImgTokenRe.FindAllStringSubmatch(txt, maxEntryImageProbes) {
			if len(m) >= 2 {
				add(m[1])
			}
		}
	}
	if hasAtt {
		body := txt
		if cut := strings.Index(body, "\n\n[The human picked"); cut >= 0 {
			body = body[:cut]
		}
		blockIdx := max(strings.LastIndex(body, "附件：\n"), strings.LastIndex(body, "附件:\n"))
		if blockIdx >= 0 && (blockIdx == 0 || body[blockIdx-1] == '\n') {
			after := body[blockIdx+len("附件："):]
			if strings.HasPrefix(body[blockIdx:], "附件:\n") {
				after = body[blockIdx+len("附件:"):]
			}
			after = strings.TrimPrefix(after, "\n")
			lines := strings.Split(after, "\n")
			valid := true
			var cands []string
			for _, l := range lines {
				l = strings.TrimSpace(l)
				if l == "" {
					continue
				}
				if strings.HasPrefix(l, "[The human picked") {
					valid = false
					break
				}
				cands = append(cands, l)
			}
			if valid {
				for _, c := range cands {
					add(c)
				}
			}
		} else if m := entryInlineAttBlockRe.FindStringSubmatch(body); len(m) >= 2 {
			for _, l := range strings.Split(m[1], "\n") {
				l = strings.TrimSpace(l)
				if l != "" && looksLikeLocalPath(l) {
					add(l)
				}
			}
		}
	}
	if hasMdImg {
		for _, m := range entryMdImgPathRe.FindAllStringSubmatch(txt, maxEntryImageProbes) {
			if len(m) >= 2 {
				p := strings.Trim(strings.TrimSpace(m[1]), "<>")
				if looksLikeLocalPath(p) {
					add(p)
				}
			}
		}
	}
	return out
}

// attachEntriesFileMeta populates ephemeral FileMeta (natural width/height) on
// cloned/read API entries without mutating persisted store rows.
func (s *Server) attachEntriesFileMeta(entries []*Entry) {
	if s == nil || len(entries) == 0 {
		return
	}
	for _, e := range entries {
		if e == nil {
			continue
		}
		paths := extractEntryImagePaths(e)
		if len(paths) == 0 {
			continue
		}
		var meta []FileMeta
		for _, raw := range paths {
			abs := s.expand(raw)
			if w, h, ok := s.imgDims.probe(abs); ok {
				meta = append(meta, FileMeta{Path: raw, W: w, H: h})
			}
		}
		if len(meta) > 0 {
			e.FileMeta = meta
		}
	}
}

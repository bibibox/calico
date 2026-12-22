package calico

import (
	"bytes"
	"container/list"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
)

const (
	thumbMinWidth       = 64
	thumbMaxWidth       = 1600
	thumbMinFileBytes   = 32 << 10   // skip tiny images already under 32 KiB
	thumbMaxSourcePixel = 40_000_000 // guard memory against decompression bombs (~40 MP)
	thumbJPEGQuality    = 84
	thumbCacheMaxBytes  = 16 << 20 // 16 MiB bounded in-memory LRU cache
	thumbCacheMaxItems  = 256
)

type thumbCacheKey struct {
	path    string
	size    int64
	modUnix int64
	width   int
}

type thumbResult struct {
	data  []byte
	mime  string
	origW int
	origH int
}

type thumbCacheEntry struct {
	key thumbCacheKey
	val thumbResult
}

type thumbLRUCache struct {
	mu       sync.Mutex
	maxBytes int64
	maxItems int
	curBytes int64
	ll       *list.List
	byKey    map[thumbCacheKey]*list.Element
}

func newThumbLRUCache(maxBytes int64, maxItems int) *thumbLRUCache {
	return &thumbLRUCache{
		maxBytes: maxBytes,
		maxItems: maxItems,
		ll:       list.New(),
		byKey:    map[thumbCacheKey]*list.Element{},
	}
}

func (c *thumbLRUCache) get(k thumbCacheKey) (thumbResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.byKey[k]
	if !ok {
		return thumbResult{}, false
	}
	c.ll.MoveToFront(el)
	return el.Value.(*thumbCacheEntry).val, true
}

func (c *thumbLRUCache) put(k thumbCacheKey, v thumbResult) {
	n := int64(len(v.data))
	if n <= 0 || n > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.byKey[k]; ok {
		ent := el.Value.(*thumbCacheEntry)
		c.curBytes -= int64(len(ent.val.data))
		ent.val = v
		c.curBytes += n
		c.ll.MoveToFront(el)
	} else {
		el := c.ll.PushFront(&thumbCacheEntry{key: k, val: v})
		c.byKey[k] = el
		c.curBytes += n
	}
	for c.ll.Len() > c.maxItems || c.curBytes > c.maxBytes {
		tail := c.ll.Back()
		if tail == nil {
			break
		}
		ent := tail.Value.(*thumbCacheEntry)
		c.ll.Remove(tail)
		delete(c.byKey, ent.key)
		c.curBytes -= int64(len(ent.val.data))
	}
}

var globalThumbCache = newThumbLRUCache(thumbCacheMaxBytes, thumbCacheMaxItems)

// parseThumbWidth parses the optional ?w=<px> thumbnail width query parameter.
// Returns 0 when omitted or invalid (caller serves the original image).
func parseThumbWidth(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	w, err := strconv.Atoi(raw)
	if err != nil || w <= 0 {
		return 0
	}
	if w < thumbMinWidth {
		return thumbMinWidth
	}
	if w > thumbMaxWidth {
		return thumbMaxWidth
	}
	return w
}

// isResizableThumbExt restricts downscaling to static PNG/JPEG formats so
// animated GIFs, vector SVGs, and WebP files always pass through untouched.
func isResizableThumbExt(p string) bool {
	switch strings.ToLower(path.Ext(strings.TrimSpace(p))) {
	case ".png", ".jpg", ".jpeg":
		return true
	default:
		return false
	}
}

// buildImageThumbnail generates (or fetches from the bounded LRU cache) a
// downscaled thumbnail for f when its pixel width exceeds targetW and the
// encoded result is strictly smaller than the original file. Returns ok=false
// whenever the caller should pass through the original bytes untouched.
func buildImageThumbnail(p string, fi os.FileInfo, f *os.File, targetW int) (thumbResult, bool) {
	if targetW <= 0 || fi == nil || f == nil {
		return thumbResult{}, false
	}
	origSize := fi.Size()
	if origSize <= thumbMinFileBytes || origSize > fileImageMax || !isResizableThumbExt(p) {
		return thumbResult{}, false
	}
	key := thumbCacheKey{
		path:    p,
		size:    origSize,
		modUnix: fi.ModTime().UnixNano(),
		width:   targetW,
	}
	if cached, ok := globalThumbCache.get(key); ok {
		return cached, true
	}

	// Fast header-only dimension probe before decoding full pixel buffer.
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return thumbResult{}, false
	}
	cfg, fmtName, err := image.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return thumbResult{}, false
	}
	if fmtName != "png" && fmtName != "jpeg" {
		return thumbResult{}, false
	}
	if cfg.Width <= targetW {
		return thumbResult{}, false
	}
	if int64(cfg.Width)*int64(cfg.Height) > thumbMaxSourcePixel {
		return thumbResult{}, false
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return thumbResult{}, false
	}
	src, _, err := image.Decode(io.LimitReader(f, fileImageMax))
	if err != nil {
		return thumbResult{}, false
	}

	dstH := int((int64(cfg.Height)*int64(targetW) + int64(cfg.Width)/2) / int64(cfg.Width))
	if dstH < 1 {
		dstH = 1
	}
	resized := downscaleAreaBox(src, targetW, dstH)

	var buf bytes.Buffer
	var outMime string
	if isOpaqueImage(src, fmtName) {
		if err := jpeg.Encode(&buf, resized, &jpeg.Options{Quality: thumbJPEGQuality}); err != nil {
			return thumbResult{}, false
		}
		outMime = "image/jpeg"
	} else {
		enc := png.Encoder{CompressionLevel: png.DefaultCompression}
		if err := enc.Encode(&buf, resized); err != nil {
			return thumbResult{}, false
		}
		outMime = "image/png"
	}
	if int64(buf.Len()) >= origSize {
		return thumbResult{}, false
	}

	res := thumbResult{
		data:  buf.Bytes(),
		mime:  outMime,
		origW: cfg.Width,
		origH: cfg.Height,
	}
	globalThumbCache.put(key, res)
	return res, true
}

func isOpaqueImage(img image.Image, fmtName string) bool {
	if fmtName == "jpeg" {
		return true
	}
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return o.Opaque()
	}
	return false
}

// downscaleAreaBox shrinks src to dstW x dstH using 2D area-box averaging
// over each destination pixel's source footprint. This avoids the aliasing and
// text moiré of naive bilinear sampling on high-DPI screenshots while keeping
// zero external dependencies.
func downscaleAreaBox(src image.Image, dstW, dstH int) *image.NRGBA {
	sb := src.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	nrgba, ok := src.(*image.NRGBA)
	if !ok {
		nrgba = image.NewNRGBA(image.Rect(0, 0, srcW, srcH))
		draw.Draw(nrgba, nrgba.Bounds(), src, sb.Min, draw.Src)
	}
	srcPix := nrgba.Pix
	srcStride := nrgba.Stride
	srcMinX, srcMinY := nrgba.Rect.Min.X, nrgba.Rect.Min.Y

	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	dstPix := dst.Pix
	dstStride := dst.Stride

	// Precompute source X ranges [x0, x1) for each destination column.
	x0s := make([]int, dstW)
	x1s := make([]int, dstW)
	for dx := 0; dx < dstW; dx++ {
		x0 := (dx * srcW) / dstW
		x1 := ((dx + 1) * srcW) / dstW
		if x1 <= x0 {
			x1 = x0 + 1
		}
		if x1 > srcW {
			x1 = srcW
		}
		x0s[dx] = x0
		x1s[dx] = x1
	}

	for dy := 0; dy < dstH; dy++ {
		y0 := (dy * srcH) / dstH
		y1 := ((dy + 1) * srcH) / dstH
		if y1 <= y0 {
			y1 = y0 + 1
		}
		if y1 > srcH {
			y1 = srcH
		}
		dstRow := dy * dstStride
		for dx := 0; dx < dstW; dx++ {
			x0, x1 := x0s[dx], x1s[dx]
			var sumR, sumG, sumB, sumA, count uint64
			for sy := y0; sy < y1; sy++ {
				rowOff := (sy + srcMinY - nrgba.Rect.Min.Y) * srcStride
				for sx := x0; sx < x1; sx++ {
					off := rowOff + (sx+srcMinX-nrgba.Rect.Min.X)*4
					a := uint64(srcPix[off+3])
					sumR += uint64(srcPix[off]) * a
					sumG += uint64(srcPix[off+1]) * a
					sumB += uint64(srcPix[off+2]) * a
					sumA += a
					count++
				}
			}
			doff := dstRow + dx*4
			if sumA == 0 || count == 0 {
				dstPix[doff] = 0
				dstPix[doff+1] = 0
				dstPix[doff+2] = 0
				dstPix[doff+3] = 0
			} else {
				dstPix[doff] = uint8((sumR + sumA/2) / sumA)
				dstPix[doff+1] = uint8((sumG + sumA/2) / sumA)
				dstPix[doff+2] = uint8((sumB + sumA/2) / sumA)
				dstPix[doff+3] = uint8((sumA + count/2) / count)
			}
		}
	}
	return dst
}

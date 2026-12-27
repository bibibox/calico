package calico

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func makeLargeTestPNG(t *testing.T, w, h int, withAlpha bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	pix := img.Pix
	for y := 0; y < h; y++ {
		row := y * img.Stride
		g := uint8(y * 255 / h)
		for x := 0; x < w; x++ {
			a := uint8(255)
			if withAlpha && x < w/4 && y < h/4 {
				a = 96
			}
			// Non-trivial gradient + pseudo-noise so PNG stays well above 32 KiB.
			v := uint8((x*7 + y*13 + (x^y)*3) & 0xff)
			off := row + x*4
			pix[off] = uint8((x * 255 / w) ^ int(v&0x3f))
			pix[off+1] = g ^ ((v >> 2) & 0x3f)
			pix[off+2] = v
			pix[off+3] = a
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestReadFileImageThumbnailDownscaleCacheAndPassthrough(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	srv := &Server{token: "tok", home: home}

	// 1) Opaque large PNG (960x540) -> ?as=image&w=640 produces much smaller JPEG thumbnail,
	//    while omitting ?w= serves exact original PNG bytes.
	opaquePath := filepath.Join(home, "screenshot.png")
	opaqueBytes := makeLargeTestPNG(t, 960, 540, false)
	if len(opaqueBytes) <= thumbMinFileBytes {
		t.Fatalf("expected large test PNG > %d B, got %d B", thumbMinFileBytes, len(opaqueBytes))
	}
	if err := os.WriteFile(opaquePath, opaqueBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	reqThumb := httptest.NewRequest(http.MethodGet, "/api/file?as=image&w=640&path="+url.QueryEscape(opaquePath), nil)
	recThumb := httptest.NewRecorder()
	srv.readFile(recThumb, reqThumb)
	if recThumb.Code != http.StatusOK {
		t.Fatalf("thumb status=%d body=%s", recThumb.Code, recThumb.Body.String())
	}
	if recThumb.Header().Get("X-File-Kind") != "image" {
		t.Fatalf("X-File-Kind=%q, want image", recThumb.Header().Get("X-File-Kind"))
	}
	if recThumb.Header().Get("X-File-Thumb") != "1" {
		t.Fatalf("X-File-Thumb=%q, want 1", recThumb.Header().Get("X-File-Thumb"))
	}
	if recThumb.Header().Get("X-Thumb-Mime") != "image/jpeg" {
		t.Fatalf("X-Thumb-Mime=%q, want image/jpeg", recThumb.Header().Get("X-Thumb-Mime"))
	}
	if recThumb.Header().Get("X-File-Size") != strconv.Itoa(len(opaqueBytes)) {
		t.Fatalf("X-File-Size=%q, want original size %d", recThumb.Header().Get("X-File-Size"), len(opaqueBytes))
	}
	if recThumb.Header().Get("X-Image-Width") != "960" || recThumb.Header().Get("X-Image-Height") != "540" {
		t.Fatalf("X-Image-Width/Height = %s x %s, want 960 x 540", recThumb.Header().Get("X-Image-Width"), recThumb.Header().Get("X-Image-Height"))
	}
	if recThumb.Body.Len() >= len(opaqueBytes)/3 {
		t.Fatalf("expected substantial byte reduction: orig=%d B thumb=%d B", len(opaqueBytes), recThumb.Body.Len())
	}
	cfg, fmtName, err := image.DecodeConfig(bytes.NewReader(recThumb.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode thumb config: %v", err)
	}
	if fmtName != "jpeg" || cfg.Width != 640 || cfg.Height != 360 {
		t.Fatalf("thumb decoded %s %dx%d, want jpeg 640x360", fmtName, cfg.Width, cfg.Height)
	}

	// Second call hits LRU cache with identical bytes.
	recThumb2 := httptest.NewRecorder()
	srv.readFile(recThumb2, httptest.NewRequest(http.MethodGet, "/api/file?as=image&w=640&path="+url.QueryEscape(opaquePath), nil))
	if !bytes.Equal(recThumb.Body.Bytes(), recThumb2.Body.Bytes()) {
		t.Fatal("cached thumbnail bytes mismatch")
	}

	// Modifying file invalidates cache entry cleanly.
	opaqueSmall := makeLargeTestPNG(t, 800, 450, false)
	if err := os.WriteFile(opaquePath, opaqueSmall, 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(opaquePath, future, future)
	recUpdated := httptest.NewRecorder()
	srv.readFile(recUpdated, httptest.NewRequest(http.MethodGet, "/api/file?as=image&w=640&path="+url.QueryEscape(opaquePath), nil))
	if recUpdated.Header().Get("X-Image-Width") != "800" {
		t.Fatalf("cache did not invalidate on file update: X-Image-Width=%q, want 800", recUpdated.Header().Get("X-Image-Width"))
	}

	// Omitting ?w= returns full original PNG untouched.
	recOrig := httptest.NewRecorder()
	srv.readFile(recOrig, httptest.NewRequest(http.MethodGet, "/api/file?as=image&path="+url.QueryEscape(opaquePath), nil))
	if recOrig.Header().Get("X-File-Thumb") != "" {
		t.Fatalf("original request unexpectedly set X-File-Thumb=%q", recOrig.Header().Get("X-File-Thumb"))
	}
	if !bytes.Equal(recOrig.Body.Bytes(), opaqueSmall) {
		t.Fatal("original image request bytes mismatch")
	}

	// 2) Transparent PNG preserves alpha by encoding thumbnail as PNG.
	alphaPath := filepath.Join(home, "alpha.png")
	alphaBytes := makeLargeTestPNG(t, 960, 640, true)
	if err := os.WriteFile(alphaPath, alphaBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	recAlpha := httptest.NewRecorder()
	srv.readFile(recAlpha, httptest.NewRequest(http.MethodGet, "/api/file?as=image&w=480&path="+url.QueryEscape(alphaPath), nil))
	if recAlpha.Header().Get("X-File-Thumb") != "1" || recAlpha.Header().Get("X-Thumb-Mime") != "image/png" {
		t.Fatalf("alpha PNG thumb headers: thumb=%q mime=%q", recAlpha.Header().Get("X-File-Thumb"), recAlpha.Header().Get("X-Thumb-Mime"))
	}
	alphaImg, err := png.Decode(bytes.NewReader(recAlpha.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode alpha thumb png: %v", err)
	}
	if alphaImg.Bounds().Dx() != 480 {
		t.Fatalf("alpha thumb width=%d, want 480", alphaImg.Bounds().Dx())
	}
	if _, _, _, a := alphaImg.At(5, 5).RGBA(); a == 0xffff {
		t.Fatalf("alpha thumb lost transparency at (5,5): a=%d", a)
	}

	// 3) Animated GIF and SVG always pass through untouched (never stripped or transcoded).
	gifPath := filepath.Join(home, "anim.gif")
	pal := color.Palette{color.Black, color.White}
	f1 := image.NewPaletted(image.Rect(0, 0, 800, 600), pal)
	f2 := image.NewPaletted(image.Rect(0, 0, 800, 600), pal)
	var gifBuf bytes.Buffer
	if err := gif.EncodeAll(&gifBuf, &gif.GIF{Image: []*image.Paletted{f1, f2}, Delay: []int{10, 10}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gifPath, gifBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	recGif := httptest.NewRecorder()
	srv.readFile(recGif, httptest.NewRequest(http.MethodGet, "/api/file?as=image&w=640&path="+url.QueryEscape(gifPath), nil))
	if recGif.Header().Get("X-File-Thumb") != "" || !bytes.Equal(recGif.Body.Bytes(), gifBuf.Bytes()) {
		t.Fatal("animated GIF must pass through untouched")
	}

	svgPath := filepath.Join(home, "chart.svg")
	svgBytes := append([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="1200" height="800">`), bytes.Repeat([]byte(`<rect width="1" height="1"/>`), 2000)...)
	svgBytes = append(svgBytes, []byte(`</svg>`)...)
	if err := os.WriteFile(svgPath, svgBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	recSvg := httptest.NewRecorder()
	srv.readFile(recSvg, httptest.NewRequest(http.MethodGet, "/api/file?as=image&w=640&path="+url.QueryEscape(svgPath), nil))
	if recSvg.Header().Get("X-File-Thumb") != "" || !bytes.Equal(recSvg.Body.Bytes(), svgBytes) {
		t.Fatal("SVG must pass through untouched")
	}

	// 4) Narrow image (width <= targetW) passes through without upscaling.
	narrowPath := filepath.Join(home, "narrow.jpg")
	narrowImg := image.NewRGBA(image.Rect(0, 0, 400, 1200))
	for y := 0; y < 1200; y++ {
		for x := 0; x < 400; x++ {
			narrowImg.SetRGBA(x, y, color.RGBA{R: uint8(x ^ y), G: uint8(y * 3), B: uint8(x * 5), A: 255})
		}
	}
	var narrowBuf bytes.Buffer
	if err := jpeg.Encode(&narrowBuf, narrowImg, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(narrowPath, narrowBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	recNarrow := httptest.NewRecorder()
	srv.readFile(recNarrow, httptest.NewRequest(http.MethodGet, "/api/file?as=image&w=640&path="+url.QueryEscape(narrowPath), nil))
	if recNarrow.Header().Get("X-File-Thumb") != "" || !bytes.Equal(recNarrow.Body.Bytes(), narrowBuf.Bytes()) {
		t.Fatal("narrow image (w=400 <= 640) must pass through untouched")
	}
}

func TestThumbLRUCacheEvictsByBytesAndCount(t *testing.T) {
	t.Parallel()
	c := newThumbLRUCache(100, 2)
	c.put(thumbCacheKey{path: "a"}, thumbResult{data: make([]byte, 60)})
	c.put(thumbCacheKey{path: "b"}, thumbResult{data: make([]byte, 60)})
	// Inserting b (60B) exceeds 100B cap -> evicts a.
	if _, ok := c.get(thumbCacheKey{path: "a"}); ok {
		t.Fatal("expected key a evicted when total exceeded maxBytes")
	}
	if _, ok := c.get(thumbCacheKey{path: "b"}); !ok {
		t.Fatal("expected key b present")
	}
	c.put(thumbCacheKey{path: "c"}, thumbResult{data: make([]byte, 30)})
	c.put(thumbCacheKey{path: "d"}, thumbResult{data: make([]byte, 30)})
	// maxItems=2 -> b (LRU) evicted.
	if _, ok := c.get(thumbCacheKey{path: "b"}); ok {
		t.Fatal("expected key b evicted when item count exceeded maxItems")
	}
	if _, ok := c.get(thumbCacheKey{path: "c"}); !ok {
		t.Fatal("expected key c present")
	}
	if _, ok := c.get(thumbCacheKey{path: "d"}); !ok {
		t.Fatal("expected key d present")
	}
}

// A picture the browser kept is asked about each time: unchanged, it is not sent again; drawn anew, it is, and a
// thumbnail and its original never stand for each other. Anything not read as a picture stays unkept.
func TestReadFileImageRevalidation(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	srv := &Server{token: "tok", home: home}
	pic := filepath.Join(home, "a.png")
	write := func(w, h int, at time.Time) {
		if err := os.WriteFile(pic, makeLargeTestPNG(t, w, h, false), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(pic, at, at); err != nil {
			t.Fatal(err)
		}
	}
	get := func(q, etag string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/file?path="+url.QueryEscape(pic)+q, nil)
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		rec := httptest.NewRecorder()
		srv.readFile(rec, req)
		return rec
	}
	write(960, 540, time.Now().Add(-time.Hour))
	tags := map[string]string{}
	for _, q := range []string{"&as=image", "&as=image&w=640"} {
		first := get(q, "")
		tags[q] = first.Header().Get("ETag")
		if first.Code != 200 || tags[q] == "" || first.Header().Get("Cache-Control") != "private, no-cache" {
			t.Fatalf("%s: %d ETag=%q Cache-Control=%q", q, first.Code, tags[q], first.Header().Get("Cache-Control"))
		}
		if again := get(q, tags[q]); again.Code != http.StatusNotModified || again.Body.Len() != 0 {
			t.Fatalf("%s unchanged: %d with %d bytes, want an empty 304", q, again.Code, again.Body.Len())
		}
	}
	if tags["&as=image"] == tags["&as=image&w=640"] {
		t.Fatal("a thumbnail shares its original's ETag")
	}
	write(960, 541, time.Now())
	for q, tag := range tags {
		if again := get(q, tag); again.Code != 200 || again.Body.Len() == 0 || again.Header().Get("ETag") == tag {
			t.Fatalf("%s drawn anew: %d with %d bytes", q, again.Code, again.Body.Len())
		}
	}
	if rec := get("", tags["&as=image"]); rec.Code != 200 || rec.Header().Get("ETag") != "" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("not read as a picture: %d ETag=%q Cache-Control=%q", rec.Code, rec.Header().Get("ETag"), rec.Header().Get("Cache-Control"))
	}
}

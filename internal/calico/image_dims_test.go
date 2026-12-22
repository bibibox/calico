package calico

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func encodeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodeTestJPEG(t *testing.T, w, h int, exifOrientation uint16) []byte {
	t.Helper()
	var raw bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	if err := jpeg.Encode(&raw, img, &jpeg.Options{Quality: 75}); err != nil {
		t.Fatal(err)
	}
	b := raw.Bytes()
	if exifOrientation == 0 {
		return b
	}
	// Inject a minimal little-endian APP1 Exif segment right after SOI (FF D8).
	tiff := make([]byte, 8+2+12+4)
	copy(tiff[0:2], "II")
	binary.LittleEndian.PutUint16(tiff[2:4], 42)
	binary.LittleEndian.PutUint32(tiff[4:8], 8)
	binary.LittleEndian.PutUint16(tiff[8:10], 1)       // 1 IFD entry
	binary.LittleEndian.PutUint16(tiff[10:12], 0x0112) // Orientation tag
	binary.LittleEndian.PutUint16(tiff[12:14], 3)      // SHORT
	binary.LittleEndian.PutUint32(tiff[14:18], 1)      // count = 1
	binary.LittleEndian.PutUint16(tiff[18:20], exifOrientation)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	seg := make([]byte, 4+len(payload))
	seg[0], seg[1] = 0xff, 0xe1
	binary.BigEndian.PutUint16(seg[2:4], uint16(len(payload)+2))
	copy(seg[4:], payload)

	out := make([]byte, 0, len(b)+len(seg))
	out = append(out, b[:2]...)
	out = append(out, seg...)
	out = append(out, b[2:]...)
	return out
}

func encodeTestGIF(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	pal := color.Palette{color.Black, color.White}
	img := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestWebPVP8(w, h int) []byte {
	b := make([]byte, 30)
	copy(b[0:4], "RIFF")
	copy(b[8:12], "WEBP")
	copy(b[12:16], "VP8 ")
	b[23], b[24], b[25] = 0x9d, 0x01, 0x2a
	binary.LittleEndian.PutUint16(b[26:28], uint16(w))
	binary.LittleEndian.PutUint16(b[28:30], uint16(h))
	return b
}

func makeTestWebPVP8L(w, h int) []byte {
	b := make([]byte, 30)
	copy(b[0:4], "RIFF")
	copy(b[8:12], "WEBP")
	copy(b[12:16], "VP8L")
	b[20] = 0x2f
	bits := uint32(w-1) | (uint32(h-1) << 14)
	binary.LittleEndian.PutUint32(b[21:25], bits)
	return b
}

func makeTestWebPVP8X(w, h int) []byte {
	b := make([]byte, 30)
	copy(b[0:4], "RIFF")
	copy(b[8:12], "WEBP")
	copy(b[12:16], "VP8X")
	wm1, hm1 := w-1, h-1
	b[24], b[25], b[26] = byte(wm1), byte(wm1>>8), byte(wm1>>16)
	b[27], b[28], b[29] = byte(hm1), byte(hm1>>8), byte(hm1>>16)
	return b
}

func makeTestBMP(w, h int) []byte {
	b := make([]byte, 26)
	b[0], b[1] = 'B', 'M'
	binary.LittleEndian.PutUint32(b[14:18], 40)
	binary.LittleEndian.PutUint32(b[18:22], uint32(int32(w)))
	binary.LittleEndian.PutUint32(b[22:26], uint32(int32(-h))) // top-down negative height
	return b
}

func TestProbeImageFileDimsFormatsAndCache(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cases := []struct {
		name string
		data []byte
		w, h int
	}{
		{"wide.png", encodeTestPNG(t, 758, 194), 758, 194},
		{"portrait.png", encodeTestPNG(t, 117, 255), 117, 255},
		{"photo.jpg", encodeTestJPEG(t, 640, 480, 1), 640, 480},
		{"rotated.jpeg", encodeTestJPEG(t, 640, 480, 6), 480, 640},
		{"anim.gif", encodeTestGIF(t, 320, 200), 320, 200},
		{"lossy.webp", makeTestWebPVP8(800, 600), 800, 600},
		{"lossless.webp", makeTestWebPVP8L(512, 256), 512, 256},
		{"ext.webp", makeTestWebPVP8X(1920, 1080), 1920, 1080},
		{"bitmap.bmp", makeTestBMP(400, 120), 400, 120},
	}

	var cache imageDimCache
	for _, tc := range cases {
		p := filepath.Join(dir, tc.name)
		if err := os.WriteFile(p, tc.data, 0o600); err != nil {
			t.Fatal(err)
		}
		w, h, ok := cache.probe(p)
		if !ok || w != tc.w || h != tc.h {
			t.Fatalf("probe(%s) = (%d, %d, %v), want (%d, %d, true)", tc.name, w, h, ok, tc.w, tc.h)
		}
		// Second call hits cache cleanly.
		w2, h2, ok2 := cache.probe(p)
		if !ok2 || w2 != tc.w || h2 != tc.h {
			t.Fatalf("cached probe(%s) = (%d, %d, %v), want (%d, %d, true)", tc.name, w2, h2, ok2, tc.w, tc.h)
		}
	}

	// Updating file size + mtime invalidates cached dimensions.
	mutPath := filepath.Join(dir, "mut.png")
	if err := os.WriteFile(mutPath, encodeTestPNG(t, 200, 100), 0o600); err != nil {
		t.Fatal(err)
	}
	if w, h, ok := cache.probe(mutPath); !ok || w != 200 || h != 100 {
		t.Fatalf("initial mut probe = (%d, %d, %v)", w, h, ok)
	}
	if err := os.WriteFile(mutPath, encodeTestPNG(t, 333, 444), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(mutPath, later, later)
	if w, h, ok := cache.probe(mutPath); !ok || w != 333 || h != 444 {
		t.Fatalf("updated mut probe = (%d, %d, %v), want (333, 444, true)", w, h, ok)
	}

	// Corrupt and non-image files return ok=false cleanly.
	badPath := filepath.Join(dir, "corrupt.png")
	_ = os.WriteFile(badPath, []byte("not a png at all"), 0o600)
	if _, _, ok := cache.probe(badPath); ok {
		t.Fatal("corrupt.png should fail probe")
	}
	txtPath := filepath.Join(dir, "notes.txt")
	_ = os.WriteFile(txtPath, []byte("hello"), 0o600)
	if _, _, ok := cache.probe(txtPath); ok {
		t.Fatal("notes.txt should skip probe")
	}
}

func TestEntriesFileMetaOnSuperEarlierTopicAndUpload(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	home := sp.s.home
	imgDir := filepath.Join(home, ".calico", "images")
	upDir := filepath.Join(home, ".calico", "uploads", "20261216")
	if err := os.MkdirAll(imgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(upDir, 0o700); err != nil {
		t.Fatal(err)
	}

	wideAbs := filepath.Join(upDir, "af6fcc-wide.png")
	portAbs := filepath.Join(imgDir, "11223344.png")
	fileAbs := filepath.Join(upDir, "report-chart.webp")
	if err := os.WriteFile(wideAbs, encodeTestPNG(t, 758, 194), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(portAbs, encodeTestPNG(t, 120, 260), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileAbs, makeTestWebPVP8X(960, 540), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Truncate(time.Second)
	eWide := &Entry{
		ID:     "e1",
		Role:   "user",
		Thread: mainThread,
		Topic:  "img-cls-check",
		Text:   "看下这张宽截图\n附件：\n" + wideAbs,
		At:     now.Add(-3 * time.Minute),
	}
	eTok := &Entry{
		ID:     "e2",
		Role:   "user",
		Thread: mainThread,
		Topic:  "img-cls-check",
		Text:   "[image:~/.calico/images/11223344.png]\n竖屏截图",
		At:     now.Add(-2 * time.Minute),
	}
	eCalico := &Entry{
		ID:     "e3",
		Role:   "calico",
		Thread: mainThread,
		Topic:  "img-cls-check",
		Text:   "图表已生成（忽略外链 ![ext](https://example.com/a.png)）",
		Files:  []string{fileAbs},
		At:     now.Add(-1 * time.Minute),
	}
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries, eWide, eTok, eCalico)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	// 1) GET /api/super populates ephemeral file_meta without mutating stored entries.
	supRec := call(http.MethodGet, "/api/super", nil)
	if supRec.Code != 200 {
		t.Fatalf("GET /api/super = %d: %s", supRec.Code, supRec.Body.String())
	}
	var supOut struct {
		Entries []*Entry `json:"entries"`
	}
	if err := json.Unmarshal(supRec.Body.Bytes(), &supOut); err != nil {
		t.Fatal(err)
	}
	byID := map[string]*Entry{}
	for _, e := range supOut.Entries {
		byID[e.ID] = e
	}
	wantMeta := map[string]FileMeta{
		"e1": {Path: wideAbs, W: 758, H: 194},
		"e2": {Path: "~/.calico/images/11223344.png", W: 120, H: 260},
		"e3": {Path: fileAbs, W: 960, H: 540},
	}
	for id, want := range wantMeta {
		got := byID[id]
		if got == nil || len(got.FileMeta) != 1 || got.FileMeta[0] != want {
			t.Fatalf("/api/super entry %s file_meta = %+v, want [%+v]", id, got, want)
		}
	}
	// Stored in-memory entries must remain clean (never persisted to SQLite).
	sp.mu.Lock()
	for _, e := range sp.st.Entries {
		if len(e.FileMeta) != 0 {
			sp.mu.Unlock()
			t.Fatalf("in-memory store entry %s must not be mutated with FileMeta: %+v", e.ID, e.FileMeta)
		}
	}
	sp.mu.Unlock()

	// 2) GET /api/super/earlier?before=e3 populates file_meta on SQLite-hydrated rows.
	earRec := call(http.MethodGet, "/api/super/earlier?before=e3&limit=10", nil)
	if earRec.Code != 200 {
		t.Fatalf("GET /api/super/earlier = %d: %s", earRec.Code, earRec.Body.String())
	}
	var earOut struct {
		Entries []*Entry `json:"entries"`
	}
	if err := json.Unmarshal(earRec.Body.Bytes(), &earOut); err != nil {
		t.Fatal(err)
	}
	if len(earOut.Entries) != 2 || len(earOut.Entries[0].FileMeta) != 1 || earOut.Entries[0].FileMeta[0].W != 758 {
		t.Fatalf("/api/super/earlier file_meta mismatch: %+v", earOut.Entries)
	}

	// 3) GET /api/super/topics/view populates file_meta for topic drawer.
	topRec := call(http.MethodGet, "/api/super/topics/view?entry=e1", nil)
	if topRec.Code != 200 {
		t.Fatalf("GET /api/super/topics/view = %d: %s", topRec.Code, topRec.Body.String())
	}
	var topOut struct {
		Entries []*Entry `json:"entries"`
	}
	if err := json.Unmarshal(topRec.Body.Bytes(), &topOut); err != nil {
		t.Fatal(err)
	}
	if len(topOut.Entries) < 3 || len(topOut.Entries[0].FileMeta) != 1 || topOut.Entries[0].FileMeta[0].H != 194 {
		t.Fatalf("/api/super/topics/view file_meta mismatch: %+v", topOut.Entries)
	}

	// 4) POST /api/uploads returns w/h for raster images and omits them for text.
	mux := http.NewServeMux()
	mux.Handle("POST /api/uploads", sp.s.auth(http.HandlerFunc(sp.s.upload)))
	pngReq := httptest.NewRequest(http.MethodPost, "/api/uploads?name=snap.png", bytes.NewReader(encodeTestPNG(t, 640, 180)))
	pngReq.Header.Set("Authorization", "Bearer "+sp.s.token)
	pngRec := httptest.NewRecorder()
	mux.ServeHTTP(pngRec, pngReq)
	if pngRec.Code != 200 {
		t.Fatalf("POST /api/uploads (png) = %d: %s", pngRec.Code, pngRec.Body.String())
	}
	var upImg struct {
		Path string `json:"path"`
		W    int    `json:"w"`
		H    int    `json:"h"`
	}
	if err := json.Unmarshal(pngRec.Body.Bytes(), &upImg); err != nil {
		t.Fatal(err)
	}
	if upImg.W != 640 || upImg.H != 180 {
		t.Fatalf("upload image dims = (%d, %d), want (640, 180)", upImg.W, upImg.H)
	}
	_ = os.Remove(upImg.Path)

	txtReq := httptest.NewRequest(http.MethodPost, "/api/uploads?name=readme.txt", bytes.NewReader([]byte("plain text")))
	txtReq.Header.Set("Authorization", "Bearer "+sp.s.token)
	txtRec := httptest.NewRecorder()
	mux.ServeHTTP(txtRec, txtReq)
	if txtRec.Code != 200 {
		t.Fatalf("POST /api/uploads (txt) = %d", txtRec.Code)
	}
	var upTxt map[string]any
	if err := json.Unmarshal(txtRec.Body.Bytes(), &upTxt); err != nil {
		t.Fatal(err)
	}
	if _, hasW := upTxt["w"]; hasW {
		t.Fatalf("non-image upload must omit w/h: %+v", upTxt)
	}
	if p, ok := upTxt["path"].(string); ok {
		_ = os.Remove(p)
	}
}

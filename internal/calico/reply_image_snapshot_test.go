package calico

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
)

func makeTestPNGBytes(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func newReplySnapshotTestServer(t *testing.T) (*Server, *Super, http.Handler, string, string) {
	t.Helper()
	calicoHome := t.TempDir()
	srv := &Server{
		token:   "snap-tok",
		home:    calicoHome,
		dataDir: calicoHome,
		web:     fstest.MapFS{"index.html": {Data: []byte("ok")}},
	}
	sp, err := newSuper(srv, calicoHome)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() {
		sp.waitMemorySnapshots(context.Background())
		if sp.roDB != nil {
			_ = sp.roDB.Close()
		}
		if sp.db != nil {
			_ = sp.db.Close()
		}
	})
	srv.sup = sp
	srv.auths = newAuth(sp.db, "snap-tok")
	mux := http.NewServeMux()
	srv.superRoutes(mux)
	mux.Handle("GET /api/file", srv.auth(http.HandlerFunc(srv.readFile)))
	return srv, sp, mux, "snap-tok", calicoHome
}

func TestSuperReplyPersistsImageSnapshotAndServesAfterSourceRemoval(t *testing.T) {
	_, sp, handler, tok, calicoHome := newReplySnapshotTestServer(t)

	srcDir := t.TempDir()
	imgBytes := makeTestPNGBytes(t, color.RGBA{R: 18, G: 140, B: 220, A: 255})
	srcPath := filepath.Join(srcDir, "a.png")
	if err := os.WriteFile(srcPath, imgBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(imgBytes)
	wantHex6 := hex.EncodeToString(wantSum[:])[:6]

	rec := postSuperReplyTest(handler, tok, map[string]any{
		"text":  "attached screenshot",
		"files": []string{srcPath},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/super/reply status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK    bool   `json:"ok"`
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !resp.OK || resp.Entry == "" {
		t.Fatalf("decode reply resp: %s (%v)", rec.Body.String(), err)
	}

	sp.mu.Lock()
	ent := sp.findEntryLocked(resp.Entry)
	var gotFiles []string
	if ent != nil {
		gotFiles = append([]string(nil), ent.Files...)
	}
	sp.mu.Unlock()

	if len(gotFiles) != 1 {
		t.Fatalf("Entry.Files = %+v, want 1 persisted path", gotFiles)
	}
	snapPath := gotFiles[0]
	uploadsRoot := filepath.Join(calicoHome, "uploads")
	if !isPathWithinDir(snapPath, uploadsRoot) {
		t.Fatalf("snapshot path %q is not under %q", snapPath, uploadsRoot)
	}
	if wantBase := wantHex6 + "-a.png"; filepath.Base(snapPath) != wantBase {
		t.Fatalf("snapshot basename = %q, want %q", filepath.Base(snapPath), wantBase)
	}
	if !filepath.IsAbs(snapPath) {
		t.Fatalf("snapshot path %q must be absolute", snapPath)
	}

	// Delete the original temporary file, then read back the exact original bytes via /api/file.
	if err := os.Remove(srcPath); err != nil {
		t.Fatalf("remove original srcPath: %v", err)
	}
	if _, err := os.Stat(srcPath); !os.IsNotExist(err) {
		t.Fatalf("expected srcPath removed, stat err=%v", err)
	}

	fileReq := httptest.NewRequest(http.MethodGet, "/api/file?as=image&path="+url.QueryEscape(snapPath), nil)
	fileReq.Header.Set("Authorization", "Bearer "+tok)
	fileRec := httptest.NewRecorder()
	handler.ServeHTTP(fileRec, fileReq)
	if fileRec.Code != http.StatusOK {
		t.Fatalf("GET /api/file after source removal status = %d; body=%s", fileRec.Code, fileRec.Body.String())
	}
	if gotKind := fileRec.Header().Get("X-File-Kind"); gotKind != "image" {
		t.Fatalf("X-File-Kind = %q, want image", gotKind)
	}
	if !bytes.Equal(fileRec.Body.Bytes(), imgBytes) {
		t.Fatalf("/api/file returned %d bytes, want exact original %d PNG bytes", fileRec.Body.Len(), len(imgBytes))
	}

	// Verify notebook artifact collector ignores persisted upload snapshots (both default ~/.calico and custom CALICO_HOME).
	if !isIgnoredNotebookArtifact("/home/alex/.calico/uploads/20261226/" + wantHex6 + "-a.png") {
		t.Fatal("default ~/.calico/uploads snapshot must be ignored by isIgnoredNotebookArtifact")
	}
	t.Setenv("CALICO_HOME", calicoHome)
	if !isIgnoredNotebookArtifact(snapPath) {
		t.Fatalf("custom CALICO_HOME snapshot %q must be ignored by isIgnoredNotebookArtifact", snapPath)
	}
}

func TestSuperReplyImageSnapshotDedupAndAlreadyUploaded(t *testing.T) {
	_, sp, handler, tok, calicoHome := newReplySnapshotTestServer(t)

	srcDir1 := t.TempDir()
	srcDir2 := t.TempDir()
	imgBytes := makeTestPNGBytes(t, color.RGBA{R: 200, G: 50, B: 80, A: 255})
	src1 := filepath.Join(srcDir1, "chart.png")
	src2 := filepath.Join(srcDir2, "chart.png")
	if err := os.WriteFile(src1, imgBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src2, imgBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Concurrent replies with identical image content must deduplicate cleanly under -race.
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		paths []string
	)
	for _, src := range []string{src1, src2, src1, src2} {
		wg.Add(1)
		go func(p string) {
			defer wg.Done()
			rec := postSuperReplyTest(handler, tok, map[string]any{
				"text":  "dedup check",
				"files": []string{p},
			})
			if rec.Code != http.StatusOK {
				t.Errorf("concurrent reply status=%d body=%s", rec.Code, rec.Body.String())
				return
			}
			var resp struct {
				Entry string `json:"entry"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
			sp.mu.Lock()
			e := sp.findEntryLocked(resp.Entry)
			var f0 string
			if e != nil && len(e.Files) > 0 {
				f0 = e.Files[0]
			}
			sp.mu.Unlock()
			mu.Lock()
			paths = append(paths, f0)
			mu.Unlock()
		}(src)
	}
	wg.Wait()

	if len(paths) != 4 {
		t.Fatalf("expected 4 reply paths, got %d", len(paths))
	}
	first := paths[0]
	for i, p := range paths {
		if p == "" || p != first {
			t.Fatalf("paths[%d] = %q, want deduplicated %q", i, p, first)
		}
	}

	// Only 1 snapshot file must exist inside the date directory.
	dayDir := filepath.Dir(first)
	entries, err := os.ReadDir(dayDir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dayDir, err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected exactly 1 deduplicated snapshot in %s, got %d", dayDir, len(entries))
	}

	// Re-attaching a path already inside <calico_home>/uploads/ must keep it untouched without copying again.
	recExisting := postSuperReplyTest(handler, tok, map[string]any{
		"text":  "already in uploads",
		"files": []string{first},
	})
	if recExisting.Code != http.StatusOK {
		t.Fatalf("reply with existing upload path status=%d body=%s", recExisting.Code, recExisting.Body.String())
	}
	var respExisting struct {
		Entry string `json:"entry"`
	}
	_ = json.Unmarshal(recExisting.Body.Bytes(), &respExisting)
	sp.mu.Lock()
	entExisting := sp.findEntryLocked(respExisting.Entry)
	sp.mu.Unlock()
	if entExisting == nil || len(entExisting.Files) != 1 || entExisting.Files[0] != first {
		t.Fatalf("already-uploaded file path mutated: got %+v, want [%s]", entExisting.Files, first)
	}
	entriesAfter, _ := os.ReadDir(filepath.Join(calicoHome, "uploads", filepath.Base(dayDir)))
	if len(entriesAfter) != 1 {
		t.Fatalf("re-attaching existing upload created extra files: count=%d", len(entriesAfter))
	}
}

func TestSuperReplyImageSnapshotFallbacksAndSafetyGuards(t *testing.T) {
	_, sp, handler, tok, calicoHome := newReplySnapshotTestServer(t)

	tmpDir := t.TempDir()

	// 1. Non-image file -> safely keeps original path.
	txtPath := filepath.Join(tmpDir, "notes.txt")
	if err := os.WriteFile(txtPath, []byte("plain text"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Oversized image (> 20 MiB) -> safely keeps original path without blocking reply.
	bigPath := filepath.Join(tmpDir, "huge.png")
	bf, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := bf.Truncate(replyImageSnapshotMax + 1); err != nil {
		bf.Close()
		t.Fatal(err)
	}
	bf.Close()

	// 3. Missing / unreadable image -> safely keeps original path.
	missingPath := filepath.Join(tmpDir, "missing.png")

	// 4. Directory with .png suffix -> rejected, keeps original path.
	dirPath := filepath.Join(tmpDir, "folder.png")
	if err := os.Mkdir(dirPath, 0o700); err != nil {
		t.Fatal(err)
	}

	// 5. Leaf symlink with .png suffix -> rejected (no symlink escape copy), keeps original path.
	realTarget := filepath.Join(tmpDir, "real-secret.txt")
	if err := os.WriteFile(realTarget, []byte("not-to-be-copied"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(tmpDir, "symlink-escape.png")
	if err := os.Symlink(realTarget, linkPath); err != nil {
		t.Fatal(err)
	}

	inputs := []string{txtPath, bigPath, missingPath, dirPath, linkPath}
	rec := postSuperReplyTest(handler, tok, map[string]any{
		"text":  "fallback guard check",
		"files": inputs,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("reply with fallback files status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Entry string `json:"entry"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	sp.mu.Lock()
	ent := sp.findEntryLocked(resp.Entry)
	var gotFiles []string
	if ent != nil {
		gotFiles = append([]string(nil), ent.Files...)
	}
	sp.mu.Unlock()

	if len(gotFiles) != len(inputs) {
		t.Fatalf("Entry.Files = %+v, want exact fallback %+v", gotFiles, inputs)
	}
	for i := range inputs {
		if gotFiles[i] != inputs[i] {
			t.Fatalf("Entry.Files[%d] = %q, want fallback original %q", i, gotFiles[i], inputs[i])
		}
	}
	// None of these rejected/fallback inputs should have created any file in uploads/.
	if _, err := os.Stat(filepath.Join(calicoHome, "uploads")); !os.IsNotExist(err) {
		t.Fatalf("expected no uploads directory created for fallback-only inputs, stat err=%v", err)
	}
}

func TestReplyImageSnapshotFrontendGalleryAndCleanAttachNameCompatJS(t *testing.T) {
	requireNode(t)
	root := filepath.Join("..", "..")
	js := `
const fs = require("fs");
const path = require("path");
const assert = require("assert/strict");

const receiptsSrc = fs.readFileSync(path.join(process.argv[1], "web/js/04b-calico-chat-receipts.js"), "utf8");
const lightboxSrc = fs.readFileSync(path.join(process.argv[1], "web/js/14-files-lightbox.js"), "utf8");

const imgExtMatch = lightboxSrc.match(/const IMG_EXT = (\/[^;]+;)/);
assert.ok(imgExtMatch, "IMG_EXT regex found");
const IMG_EXT = eval(imgExtMatch[1]);

const cleanMatch = receiptsSrc.match(/function cleanAttachName\(rawPath\) \{[\s\S]*?\n  \}/);
assert.ok(cleanMatch, "cleanAttachName found");
const cleanAttachName = eval("(" + cleanMatch[0] + ")");

const snapPath = "/home/alex/.calico/uploads/20261226/a1b2c3-a.png";
assert.equal(cleanAttachName(snapPath), "a.png", "cleanAttachName strips 6-hex prefix to restore original filename");
assert.equal(IMG_EXT.test(snapPath), true, "snapshot path matches IMG_EXT");

// Verify extractEntryArtifacts allows explicit e.files upload paths into inline gallery.
assert.ok(
  /if \(!explicit && new RegExp\(.*uploads\|images.*\.test\(p\)\) return;/.test(receiptsSrc),
  "extractEntryArtifacts only skips non-explicit upload paths, preserving explicit e.files images"
);
assert.ok(
  receiptsSrc.includes("const inlineImgItems = items.filter((it) => it.isImg && it.explicit);"),
  "renderEntryArtifacts routes explicit images into inline gallery"
);
`
	if out, err := runNodeScript(t, js, root); err != nil {
		t.Fatalf("frontend compatibility check failed: %v\n%s", err, string(out))
	}
}

//go:build unix

package calico

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSuperReplyImageSnapshotSkipsFIFO(t *testing.T) {
	_, sp, handler, tok, calicoHome := newReplySnapshotTestServer(t)

	fifoPath := filepath.Join(t.TempDir(), "named-pipe.png")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatal(err)
	}
	rec := postSuperReplyTest(handler, tok, map[string]any{
		"text":  "fifo guard check",
		"files": []string{fifoPath},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("reply with FIFO file status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Entry string `json:"entry"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	sp.mu.Lock()
	ent := sp.findEntryLocked(resp.Entry)
	sp.mu.Unlock()
	if ent == nil || len(ent.Files) != 1 || ent.Files[0] != fifoPath {
		t.Fatalf("Entry.Files = %+v, want fallback [%s]", ent.Files, fifoPath)
	}
	if _, err := os.Stat(filepath.Join(calicoHome, "uploads")); !os.IsNotExist(err) {
		t.Fatalf("expected no uploads directory created for FIFO input, stat err=%v", err)
	}
}

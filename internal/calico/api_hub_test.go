package calico

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

type testAPIHub struct {
	t      *testing.T
	dir    string
	token  string
	srv    *Server
	sup    *Super
	http   *httptest.Server
	client *http.Client
}

func newTestAPIHub(t *testing.T, name string) *testAPIHub {
	t.Helper()
	dir := t.TempDir()
	tok := "master-" + name + "-0123456789abcdef"
	srv := &Server{
		herdr: newHerdr(filepath.Join(dir, "herdr.sock"), name, dir),
		token: tok,
		home:  dir,
	}
	sup, err := newSuper(srv, dir)
	if err != nil {
		t.Fatalf("newSuper(%s): %v", name, err)
	}
	t.Cleanup(func() { _ = sup.db.Close() })
	srv.sup = sup
	srv.auths = newAuth(sup.db, tok)

	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)
	srv.publicURLs = []string{ts.URL}

	return &testAPIHub{
		t:      t,
		dir:    dir,
		token:  tok,
		srv:    srv,
		sup:    sup,
		http:   ts,
		client: ts.Client(),
	}
}

func mustActivateTestApprovalFor(t *testing.T, sp *Super, action, target string) string {
	t.Helper()
	opts := []string{"确认发送", "取消"}
	scope, err := normalizeApprovalScope(action, target, "", nil, opts)
	if err != nil {
		t.Fatalf("normalizeApprovalScope(%q, %q): %v", action, target, err)
	}
	e, _, _, _, err := sp.postReplyWithRemind(mainThread, "草稿待确认", "", "", opts, false, nil, SourceMeta{}, false, false, "", nil, "", "", nil, scope)
	if err != nil {
		t.Fatalf("postReplyWithRemind: %v", err)
	}
	sp.mu.Lock()
	tok, ok := sp.activateApprovalOnPickLocked(e.ID, "确认发送", "t-test", sp.now())
	sp.mu.Unlock()
	if !ok || tok == "" {
		t.Fatalf("failed to activate test approval token for %s", e.ID)
	}
	return tok
}

func (h *testAPIHub) doOwner(method, path string, body any) (*http.Response, []byte) {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			h.t.Fatalf("marshal: %v", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, h.http.URL+path, rd)
	if err != nil {
		h.t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

func disableAuthDelaysForTest(t *testing.T) {
	t.Helper()
	if authFailDelay == 0 && pairFailDelay == 0 {
		return
	}
	oldAuth := authFailDelay
	oldPair := pairFailDelay
	authFailDelay = 0
	pairFailDelay = 0
	t.Cleanup(func() {
		authFailDelay = oldAuth
		pairFailDelay = oldPair
	})
}

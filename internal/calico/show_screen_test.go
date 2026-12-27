package calico

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

type paneReadRecord struct {
	PaneID string
	Source string
	Format string
	Lines  int
}

func startMockPaneReadSocket(t *testing.T, prefix string, replyText string) (string, func() []paneReadRecord) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), prefix+".sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen %s: %v", sock, err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	var calls []paneReadRecord
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				rd := bufio.NewReader(conn)
				for {
					line, err := rd.ReadBytes('\n')
					if err != nil {
						return
					}
					var req struct {
						ID     any            `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					if json.Unmarshal(line, &req) != nil {
						continue
					}
					if req.Method == "pane.read" {
						rec := paneReadRecord{
							PaneID: stringVal(req.Params["pane_id"]),
							Source: stringVal(req.Params["source"]),
							Format: stringVal(req.Params["format"]),
						}
						if f, ok := req.Params["lines"].(float64); ok {
							rec.Lines = int(f)
						}
						mu.Lock()
						calls = append(calls, rec)
						mu.Unlock()
						resp, _ := json.Marshal(map[string]any{
							"id": req.ID,
							"result": map[string]any{
								"read": map[string]any{
									"text":     replyText,
									"revision": 7,
								},
							},
						})
						_, _ = conn.Write(append(resp, '\n'))
						continue
					}
					resp, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{}})
					_, _ = conn.Write(append(resp, '\n'))
				}
			}(c)
		}
	}()
	return sock, func() []paneReadRecord {
		mu.Lock()
		defer mu.Unlock()
		return append([]paneReadRecord(nil), calls...)
	}
}

func stringVal(v any) string {
	s, _ := v.(string)
	return s
}

func TestSuperShowWorkerScreenLocalAndRemote(t *testing.T) {
	t.Parallel()
	localSock, localCalls := startMockPaneReadSocket(t, "local", "LOCAL SCREEN LINE 1\nLOCAL SCREEN LINE 2")
	remoteSock, remoteCalls := startMockPaneReadSocket(t, "remote", "REMOTE MAC SCREEN OUTPUT\n❯ ")

	root := t.TempDir()
	db, err := openDB(filepath.Join(root, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := loadState(db, root)
	if err != nil {
		t.Fatal(err)
	}

	herdr := newHerdr(localSock, "hub-box", root)
	herdr.attach(&Machine{
		ID:     "mac",
		Name:   "macbook",
		Home:   "/Users/dev",
		Online: true,
		conn:   &herdrConn{dial: unixDialer(remoteSock)},
	})
	srv := &Server{
		herdr: herdr,
		token: "tok-screen",
		home:  root,
		web:   fstest.MapFS{"index.html": {Data: []byte("ok")}, "app.js": {Data: []byte("")}, "app.css": {Data: []byte("")}},
	}
	sp := &Super{
		s:    srv,
		db:   db,
		dir:  root,
		st:   st,
		subs: map[chan struct{}]bool{},
	}
	srv.sup = sp

	sp.mu.Lock()
	sp.st.Workers["wk-local-run"] = &Worker{
		Name: "wk-local-run", Kind: "claude", Cwd: root, Status: workerStatusWorking,
		PaneID: "w1:p1", Thread: mainThread, CreatedAt: time.Now(),
	}
	sp.st.Workers["wk-remote-idle"] = &Worker{
		Name: "wk-remote-idle", Kind: "codex", Machine: "mac", Cwd: "/Users/dev/proj", Status: workerStatusIdle,
		PaneID: "w9:p2@mac", Thread: mainThread, CreatedAt: time.Now(),
	}
	sp.st.Workers["wk-ended"] = &Worker{
		Name: "wk-ended", Kind: "claude", Cwd: root, Status: workerStatusGone,
		Ended: true, EndedAt: time.Now(), Thread: mainThread, CreatedAt: time.Now(),
	}
	sp.threadLocked(mainThread)
	sp.mu.Unlock()

	handler := srv.Routes()
	doGET := func(path string) *http.Response {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer tok-screen")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Result()
	}

	// 1) Local working worker with default source/lines -> visible + 80 lines.
	resLocal := doGET("/api/super/show/wk-local-run?screen=1")
	bodyLocal, _ := io.ReadAll(resLocal.Body)
	if resLocal.StatusCode != http.StatusOK {
		t.Fatalf("local screen status=%d body=%s", resLocal.StatusCode, bodyLocal)
	}
	if string(bodyLocal) != "LOCAL SCREEN LINE 1\nLOCAL SCREEN LINE 2\n" {
		t.Fatalf("local screen body = %q", string(bodyLocal))
	}
	lc := localCalls()
	if len(lc) != 1 || lc[0].PaneID != "w1:p1" || lc[0].Source != "visible" || lc[0].Format != "text" || lc[0].Lines != 80 {
		t.Fatalf("local pane.read calls = %+v", lc)
	}

	// 2) Remote idle worker over @mac tunnel with default source -> recent_unwrapped + 80 lines,
	//    and explicit lines + hyphenated source normalization.
	resRemote := doGET("/api/super/show/wk-remote-idle?screen=1")
	bodyRemote, _ := io.ReadAll(resRemote.Body)
	if resRemote.StatusCode != http.StatusOK || !strings.Contains(string(bodyRemote), "REMOTE MAC SCREEN OUTPUT") {
		t.Fatalf("remote screen status=%d body=%q", resRemote.StatusCode, string(bodyRemote))
	}
	resRemoteCustom := doGET("/api/super/show/wk-remote-idle?screen=1&source=visible&lines=120")
	if resRemoteCustom.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resRemoteCustom.Body)
		t.Fatalf("remote custom screen status=%d body=%s", resRemoteCustom.StatusCode, b)
	}
	resRemoteDetect := doGET("/api/super/show/wk-remote-idle?screen=1&source=detection")
	if resRemoteDetect.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resRemoteDetect.Body)
		t.Fatalf("remote detection screen status=%d body=%s", resRemoteDetect.StatusCode, b)
	}
	rc := remoteCalls()
	if len(rc) != 3 {
		t.Fatalf("remote pane.read calls = %+v, want 3", rc)
	}
	if rc[0].PaneID != "w9:p2" || rc[0].Source != "recent_unwrapped" || rc[0].Lines != 80 {
		t.Fatalf("remote default call = %+v, want pane=w9:p2 source=recent_unwrapped lines=80", rc[0])
	}
	if rc[1].PaneID != "w9:p2" || rc[1].Source != "visible" || rc[1].Lines != 120 {
		t.Fatalf("remote custom call = %+v, want pane=w9:p2 source=visible lines=120", rc[1])
	}
	if rc[2].PaneID != "w9:p2" || rc[2].Source != "detection" || rc[2].Lines != 0 {
		t.Fatalf("remote detection call = %+v, want pane=w9:p2 source=detection lines=0", rc[2])
	}

	// 3) Plain /api/super/show/{id} without ?screen=1 still returns summary text (incl. chat:main via PathEscape).
	resSummary := doGET("/api/super/show/wk-remote-idle")
	bodySummary, _ := io.ReadAll(resSummary.Body)
	if resSummary.StatusCode != http.StatusOK || !strings.Contains(string(bodySummary), "worker wk-remote-idle (codex)") {
		t.Fatalf("plain show status=%d body=%q", resSummary.StatusCode, string(bodySummary))
	}
	resThread := doGET("/api/super/show/chat%3Amain")
	bodyThread, _ := io.ReadAll(resThread.Body)
	if resThread.StatusCode != http.StatusOK || !strings.Contains(string(bodyThread), "thread chat:main") {
		t.Fatalf("escaped thread show status=%d body=%q", resThread.StatusCode, string(bodyThread))
	}

	// 4) Error cases: unknown worker (404), ended worker (409), invalid source/lines (400).
	if r := doGET("/api/super/show/no-such-wk?screen=1"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown worker screen status=%d, want 404", r.StatusCode)
	}
	if r := doGET("/api/super/show/wk-ended?screen=1"); r.StatusCode != http.StatusConflict {
		t.Fatalf("ended worker screen status=%d, want 409", r.StatusCode)
	}
	if r := doGET("/api/super/show/wk-local-run?screen=1&source=bogus"); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid source status=%d, want 400", r.StatusCode)
	}
	if r := doGET("/api/super/show/wk-local-run?screen=1&lines=0"); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid lines=0 status=%d, want 400", r.StatusCode)
	}
}

func TestParseShowCLI(t *testing.T) {
	t.Parallel()
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"wk-1"}, "/api/super/show/wk-1?fold=1"},
		{[]string{"--full", "wk-1"}, "/api/super/show/wk-1"},
		{[]string{"chat:main"}, "/api/super/show/chat:main?fold=1"},
		{[]string{"github:org/repo#12"}, "/api/super/show/github:org%2Frepo%2312?fold=1"},
		{[]string{"--screen", "wk-1"}, "/api/super/show/wk-1?screen=1"},
		{[]string{"wk-1", "--screen", "--lines", "120", "--source", "recent-unwrapped"}, "/api/super/show/wk-1?lines=120&screen=1&source=recent_unwrapped"},
		{[]string{"--source", "visible", "--lines", "40", "wk-2"}, "/api/super/show/wk-2?lines=40&screen=1&source=visible"},
	}
	for _, tc := range cases {
		got, err := parseShow(tc.args)
		if err != nil {
			t.Fatalf("parseShow(%v) error: %v", tc.args, err)
		}
		if got != tc.want {
			t.Fatalf("parseShow(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}
	for _, bad := range [][]string{
		nil,
		{"--screen"},
		{"wk-1", "--source", "badsrc"},
		{"wk-1", "--lines", "-5"},
	} {
		if got, err := parseShow(bad); err == nil {
			t.Fatalf("parseShow(%v) = %q, want error", bad, got)
		}
	}
}

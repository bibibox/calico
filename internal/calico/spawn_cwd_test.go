package calico

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEnsureWorkerDirLocalAndMissingDirClassifier(t *testing.T) {
	t.Parallel()

	home := t.TempDir()

	// 1) Missing nested directory under home is created automatically (mkdir -p).
	target := filepath.Join(home, "workspace", "sub")
	resolved, created, fbNote, err := ensureWorkerDirLocal(target, home)
	if err != nil {
		t.Fatalf("ensureWorkerDirLocal(missing) err = %v", err)
	}
	if resolved != target || !created || fbNote != "" {
		t.Fatalf("got (%q, created=%v, fb=%q), want (%q, true, \"\")", resolved, created, fbNote, target)
	}
	if !isDir(target) {
		t.Fatalf("expected %s to exist on disk", target)
	}

	// 2) Existing directory returns cleanly without created=true.
	resolved2, created2, fbNote2, err := ensureWorkerDirLocal(target, home)
	if err != nil || resolved2 != target || created2 || fbNote2 != "" {
		t.Fatalf("ensureWorkerDirLocal(existing) = (%q, %v, %q, %v)", resolved2, created2, fbNote2, err)
	}

	// 3) Uncreatable path (blocked by a regular file) falls back to home with a clear notice.
	blocker := filepath.Join(home, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	uncreatable := filepath.Join(blocker, "workspace")
	resolved3, created3, fbNote3, err := ensureWorkerDirLocal(uncreatable, home)
	if err != nil {
		t.Fatalf("ensureWorkerDirLocal(uncreatable) err = %v", err)
	}
	if resolved3 != home || created3 || !strings.Contains(fbNote3, uncreatable) || !strings.Contains(fbNote3, home) {
		t.Fatalf("fallback got (%q, created=%v, fb=%q), want home %q with explanation", resolved3, created3, fbNote3, home)
	}

	// 4) isMissingDirErr matches herdr/node missing-directory errors without false positives.
	for _, msg := range []string{
		"directory not found: /Users/dev/workspace",
		"cwd does not exist: /Users/dev/agent-workspace",
		"No such file or directory (os error 2)",
		"Not a directory",
		"ENOENT",
	} {
		if !isMissingDirErr(errors.New(msg)) {
			t.Errorf("isMissingDirErr(%q) = false, want true", msg)
		}
	}
	for _, msg := range []string{
		"agent_not_ready",
		"claude executable not found in PATH",
		"permission denied connecting to socket",
	} {
		if isMissingDirErr(errors.New(msg)) {
			t.Errorf("isMissingDirErr(%q) = true, want false", msg)
		}
	}
}

func newSpawnCwdTestEnv(t *testing.T, onCreateWS func(machine, cwd string) (string, string, *HerdrError)) (*Server, *Super, string, func(method, path string, body any) *httptest.ResponseRecorder) {
	t.Helper()
	home := t.TempDir()
	db, err := openDB(filepath.Join(home, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st, err := loadState(db, home)
	if err != nil {
		t.Fatal(err)
	}

	// Put a fake "codex" binary on PATH so localAgents() sees it installed.
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeBin := filepath.Join(binDir, "codex")
	if err := writeExecFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	sock := filepath.Join(home, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, params map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "workspace.create":
			cwd, _ := params["cwd"].(string)
			wsID, paneID, herr := onCreateWS("", cwd)
			if herr != nil {
				return nil, herr, false
			}
			return map[string]any{
				"workspace": map[string]any{"workspace_id": wsID},
				"root_pane": map[string]any{"pane_id": paneID},
			}, nil, false
		case "agent.start", "agent.prompt", "pane.send_text", "pane.send_keys", "pane.send_input":
			return map[string]any{}, nil, false
		case "agent.list":
			return map[string]any{"agents": []any{}}, nil, false
		case "workspace.list":
			return map[string]any{"workspaces": []any{}}, nil, false
		default:
			return map[string]any{}, nil, false
		}
	})

	herdr := newHerdr(sock, "hub", home)
	srv := &Server{herdr: herdr, home: home, token: "test-tok"}
	sp := &Super{
		s:    srv,
		db:   db,
		dir:  home,
		bin:  "calico",
		st:   st,
		subs: map[chan struct{}]bool{},
		workerRuntime: workerRuntime{
			lastScreen:  map[string]screenMark{},
			transcripts: map[string]*transcript{},
			noAgent:     map[string]time.Time{},
		},
	}
	srv.sup = sp
	st.Settings.WorkerKind = "codex"
	st.Settings.RouterKind = "codex"

	mux := http.NewServeMux()
	srv.superRoutes(mux)
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var r *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		} else {
			r = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, r)
		req.Header.Set("Authorization", "Bearer test-tok")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	return srv, sp, home, call
}

func TestSpawnAutoCreatesMissingDefaultWorkerCwdAndFallbacksLocally(t *testing.T) {
	var mu sync.Mutex
	var createdCwds []string
	_, sp, home, call := newSpawnCwdTestEnv(t, func(_, cwd string) (string, string, *HerdrError) {
		mu.Lock()
		createdCwds = append(createdCwds, cwd)
		mu.Unlock()
		return "w1", "w1:p1", nil
	})

	// 1) Default worker_cwd = ~/agent-workspace does not exist yet -> auto mkdir -p!
	wantDir := filepath.Join(home, "agent-workspace")
	sp.mu.Lock()
	sp.st.Settings.WorkerCwd = wantDir
	sp.mu.Unlock()

	rec := call("POST", "/api/super/spawn", map[string]any{
		"name": "auto-mkdir-wk",
		"task": "verify missing default worker_cwd gets created",
	})
	if rec.Code != 202 {
		t.Fatalf("POST /api/super/spawn (auto-mkdir) = %d: %s", rec.Code, rec.Body.String())
	}
	var resp1 map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp1); err != nil {
		t.Fatal(err)
	}
	if resp1["cwd"] != wantDir {
		t.Fatalf("spawn resp cwd = %v, want %q", resp1["cwd"], wantDir)
	}
	if _, hasFB := resp1["cwd_fallback"]; hasFB {
		t.Fatalf("unexpected cwd_fallback when mkdir succeeded: %v", resp1)
	}
	if !isDir(wantDir) {
		t.Fatalf("expected %s to be created automatically", wantDir)
	}
	mu.Lock()
	got1 := append([]string(nil), createdCwds...)
	mu.Unlock()
	if len(got1) != 1 || got1[0] != wantDir {
		t.Fatalf("workspace.create cwds = %v, want [%s]", got1, wantDir)
	}

	// 2) Default worker_cwd blocked by a regular file -> falls back to home (~) with clear explanation.
	blocker := filepath.Join(home, "blocked-file")
	if err := os.WriteFile(blocker, []byte("regular file"), 0o600); err != nil {
		t.Fatal(err)
	}
	badDefault := filepath.Join(blocker, "workspace")
	sp.mu.Lock()
	sp.st.Settings.WorkerCwd = badDefault
	sp.mu.Unlock()

	rec2 := call("POST", "/api/super/spawn", map[string]any{
		"name": "fallback-home-wk",
		"task": "verify uncreatable default worker_cwd falls back to home",
	})
	if rec2.Code != 202 {
		t.Fatalf("POST /api/super/spawn (fallback) = %d: %s", rec2.Code, rec2.Body.String())
	}
	var resp2 map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
		t.Fatal(err)
	}
	if resp2["cwd"] != home {
		t.Fatalf("fallback spawn cwd = %v, want home %q", resp2["cwd"], home)
	}
	fbMsg, _ := resp2["cwd_fallback"].(string)
	if !strings.Contains(fbMsg, badDefault) || !strings.Contains(fbMsg, home) {
		t.Fatalf("missing clear cwd_fallback notice in response: %v", resp2)
	}
	sp.mu.Lock()
	wk := sp.st.Workers["fallback-home-wk"]
	var foundInfoEvent bool
	for _, e := range sp.st.Entries {
		if e.Role == "event" && e.Tone == "info" && e.Ref == "fallback-home-wk" && strings.Contains(e.Text, badDefault) && strings.Contains(e.Text, home) {
			foundInfoEvent = true
			break
		}
	}
	sp.mu.Unlock()
	if wk == nil || wk.Cwd != home {
		t.Fatalf("worker record Cwd = %+v, want %q", wk, home)
	}
	if !foundInfoEvent {
		t.Fatalf("expected clear info event explaining cwd fallback to %s", home)
	}
}

func TestSpawnRemoteNodeEnsureDirAndLegacyFallback(t *testing.T) {
	t.Run("upgraded remote node creates missing ~/workspace via /api/node/ensure-dir", func(t *testing.T) {
		remoteHome := t.TempDir()
		remoteSock := filepath.Join(remoteHome, "remote-herdr.sock")
		var mu sync.Mutex
		var remoteCwds []string
		startFakeHerdrSocket(t, remoteSock, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "workspace.create":
				cwd, _ := params["cwd"].(string)
				mu.Lock()
				remoteCwds = append(remoteCwds, cwd)
				mu.Unlock()
				if !isDir(cwd) {
					return nil, &HerdrError{Code: "invalid_params", Message: "cwd does not exist: " + cwd}, false
				}
				return map[string]any{
					"workspace": map[string]any{"workspace_id": "rw1"},
					"root_pane": map[string]any{"pane_id": "rw1:p1"},
				}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})

		nodeSrv := &Server{herdr: newHerdr(remoteSock, "mac-node", remoteHome), home: remoteHome, node: true}
		nodeTS := httptest.NewServer(nodeSrv.NodeRoutes())
		defer nodeTS.Close()

		srv, sp, _, call := newSpawnCwdTestEnv(t, func(_, _ string) (string, string, *HerdrError) {
			return "w0", "w0:p0", nil
		})
		srv.herdr.mu.Lock()
		srv.herdr.remote["mac"] = &Machine{
			ID:     "mac",
			Name:   "MacBook",
			Home:   remoteHome,
			Agents: []string{"codex"},
			Online: true,
			conn:   &herdrConn{dial: unixDialer(remoteSock)},
			client: rewriteHostClient(nodeTS),
		}
		srv.herdr.mu.Unlock()
		sp.mu.Lock()
		sp.st.Settings.WorkerMachine = "mac"
		sp.st.Settings.WorkerCwd = "~/workspace"
		sp.mu.Unlock()

		rec := call("POST", "/api/super/spawn", map[string]any{
			"name": "remote-mkdir-wk",
			"task": "spawn on remote node whose ~/workspace is missing",
		})
		if rec.Code != 202 {
			t.Fatalf("remote spawn = %d: %s", rec.Code, rec.Body.String())
		}
		wantDir := filepath.Join(remoteHome, "workspace")
		if !isDir(wantDir) {
			t.Fatalf("expected remote node to create %s via /api/node/ensure-dir", wantDir)
		}
		mu.Lock()
		got := append([]string(nil), remoteCwds...)
		mu.Unlock()
		if len(got) != 1 || got[0] != wantDir {
			t.Fatalf("remote workspace.create cwds = %v, want [%s]", got, wantDir)
		}

		// When remote mkdir -p fails (blocked by a regular file), /api/node/ensure-dir
		// falls back to remote ~ and returns a clear explanation.
		blocker := filepath.Join(remoteHome, "readonly-file")
		if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		badRemoteDir := filepath.Join(blocker, "workspace")
		sp.mu.Lock()
		sp.st.Settings.WorkerCwd = badRemoteDir
		sp.mu.Unlock()
		recFB := call("POST", "/api/super/spawn", map[string]any{
			"name": "remote-fb-wk",
			"task": "spawn on remote node when mkdir fails",
		})
		if recFB.Code != 202 {
			t.Fatalf("remote fallback spawn = %d: %s", recFB.Code, recFB.Body.String())
		}
		var respFB map[string]any
		if err := json.Unmarshal(recFB.Body.Bytes(), &respFB); err != nil {
			t.Fatal(err)
		}
		if respFB["cwd"] != remoteHome {
			t.Fatalf("remote fallback cwd = %v, want %q", respFB["cwd"], remoteHome)
		}
		if fb, _ := respFB["cwd_fallback"].(string); !strings.Contains(fb, badRemoteDir) || !strings.Contains(fb, remoteHome) {
			t.Fatalf("remote fallback missing clear explanation: %v", respFB)
		}
	})

	t.Run("legacy remote node without ensure-dir falls back cleanly to ~ on missing cwd", func(t *testing.T) {
		remoteHome := t.TempDir()
		remoteSock := filepath.Join(remoteHome, "legacy-herdr.sock")
		var mu sync.Mutex
		var remoteCwds []string
		startFakeHerdrSocket(t, remoteSock, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "workspace.create":
				cwd, _ := params["cwd"].(string)
				mu.Lock()
				remoteCwds = append(remoteCwds, cwd)
				mu.Unlock()
				if cwd != remoteHome {
					return nil, &HerdrError{Code: "invalid_params", Message: "directory does not exist: " + cwd}, false
				}
				return map[string]any{
					"workspace": map[string]any{"workspace_id": "lw1"},
					"root_pane": map[string]any{"pane_id": "lw1:p1"},
				}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})

		// Legacy node returns 404 on /api/node/ensure-dir.
		legacyTS := httptest.NewServer(http.NotFoundHandler())
		defer legacyTS.Close()

		srv, sp, _, call := newSpawnCwdTestEnv(t, func(_, _ string) (string, string, *HerdrError) {
			return "w0", "w0:p0", nil
		})
		srv.herdr.mu.Lock()
		srv.herdr.remote["oldmac"] = &Machine{
			ID:     "oldmac",
			Name:   "OldMac",
			Home:   remoteHome,
			Agents: []string{"codex"},
			Online: true,
			conn:   &herdrConn{dial: unixDialer(remoteSock)},
			client: rewriteHostClient(legacyTS),
		}
		srv.herdr.mu.Unlock()
		sp.mu.Lock()
		sp.st.Settings.WorkerMachine = "oldmac"
		sp.st.Settings.WorkerCwd = "~/workspace"
		sp.mu.Unlock()

		rec := call("POST", "/api/super/spawn", map[string]any{
			"name": "legacy-fb-wk",
			"task": "spawn on legacy remote node without ~/workspace",
		})
		if rec.Code != 202 {
			t.Fatalf("legacy remote spawn = %d: %s", rec.Code, rec.Body.String())
		}
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp["cwd"] != remoteHome {
			t.Fatalf("legacy fallback cwd = %v, want %q", resp["cwd"], remoteHome)
		}
		fb, _ := resp["cwd_fallback"].(string)
		if !strings.Contains(fb, "OldMac") || !strings.Contains(fb, remoteHome) {
			t.Fatalf("expected clear legacy fallback notice, got %v", resp)
		}
		mu.Lock()
		got := append([]string(nil), remoteCwds...)
		mu.Unlock()
		wantMissing := filepath.Join(remoteHome, "workspace")
		if len(got) != 2 || got[0] != wantMissing || got[1] != remoteHome {
			t.Fatalf("legacy remote workspace.create attempts = %v, want [%s %s]", got, wantMissing, remoteHome)
		}
	})
}

func rewriteHostClient(ts *httptest.Server) *http.Client {
	base := ts.Client()
	return &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.URL.Scheme = "http"
			cloned.URL.Host = strings.TrimPrefix(ts.URL, "http://")
			cloned.Host = cloned.URL.Host
			return base.Transport.RoundTrip(cloned)
		}),
	}
}

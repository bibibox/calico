package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestCLIReplyForwardsHerdrPaneID(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []map[string]any
	)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		requests = append(requests, body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"entry":"e1"}`))
	}))
	defer ts.Close()

	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "token"), []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "addr"), []byte(ts.URL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CALICO_HOME", home)

	// 1. Empty HERDR_PANE_ID omits "pane" for backward compatibility with manual terminals.
	t.Setenv("HERDR_PANE_ID", "")
	if err := cliReply([]string{"manual terminal reply"}); err != nil {
		t.Fatalf("cliReply without HERDR_PANE_ID: %v", err)
	}

	// 2. Non-empty HERDR_PANE_ID is trimmed and forwarded as "pane".
	t.Setenv("HERDR_PANE_ID", " w7:p2 ")
	if err := cliReply([]string{"pane-tagged reply"}); err != nil {
		t.Fatalf("cliReply with HERDR_PANE_ID: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(requests))
	}
	if _, hasPane := requests[0]["pane"]; hasPane {
		t.Fatalf("empty HERDR_PANE_ID should omit pane key, got %+v", requests[0])
	}
	if got, _ := requests[1]["pane"].(string); got != "w7:p2" {
		t.Fatalf("requests[1][pane] = %q, want %q", got, "w7:p2")
	}
}

type replyGuardMockHerdr struct {
	mu     sync.Mutex
	agents map[string]Agent
}

func (m *replyGuardMockHerdr) dial(ctx context.Context) (net.Conn, error) {
	c1, c2 := net.Pipe()
	go func() {
		defer c2.Close()
		line, err := bufio.NewReader(c2).ReadBytes('\n')
		if err != nil {
			return
		}
		var req struct {
			ID     string         `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.Unmarshal(line, &req)
		resp := map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}}
		if req.Method == "agent.get" {
			target, _ := req.Params["target"].(string)
			m.mu.Lock()
			ag, ok := m.agents[target]
			m.mu.Unlock()
			if ok {
				resp["result"] = map[string]any{"agent": ag}
			} else {
				resp["ok"] = false
				resp["error"] = map[string]any{"code": "not_found", "message": "pane not found"}
			}
		}
		b, _ := json.Marshal(resp)
		_, _ = c2.Write(append(b, '\n'))
	}()
	return c1, nil
}

func newReplyGuardTestEnv(t *testing.T, mock *replyGuardMockHerdr) (*Server, *Super, http.Handler, string) {
	t.Helper()
	dir := t.TempDir()
	dialFn := func(context.Context) (net.Conn, error) {
		return nil, os.ErrNotExist
	}
	if mock != nil {
		dialFn = mock.dial
	}
	h := &Herdr{
		local:      &Machine{ID: "", Name: "hub", Home: dir, Local: true, Online: true, conn: &herdrConn{dial: dialFn}},
		remote:     map[string]*Machine{},
		names:      map[string]string{},
		named:      map[string]string{},
		runs:       map[string][2]string{},
		asks:       map[string]askCheck{},
		lastListOK: map[string]bool{"": true},
	}
	srv := &Server{
		herdr:   h,
		token:   "owner-tok",
		home:    dir,
		dataDir: dir,
		web:     fstest.MapFS{"index.html": {Data: []byte("ok")}},
	}
	sp, err := newSuper(srv, dir)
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
	srv.auths = newAuth(sp.db, "owner-tok")
	mux := http.NewServeMux()
	srv.superRoutes(mux)
	return srv, sp, mux, "owner-tok"
}

func postSuperReplyTest(handler http.Handler, token string, payload map[string]any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/api/super/reply", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestSuperReplyPaneGuard(t *testing.T) {
	strPtr := func(s string) *string { return &s }

	t.Run("worker pane rejected 403 while canonical router and empty pane allowed", func(t *testing.T) {
		_, sp, handler, tok := newReplyGuardTestEnv(t, nil)
		sp.mu.Lock()
		sp.recordCanonicalRouterLaunchLocked("w-router:p1", "claude", "sess-r1", time.Now())
		sp.st.Workers["wk-alpha"] = &Worker{
			Name:   "wk-alpha",
			Kind:   "codex",
			PaneID: "w-wk:p1",
			Status: workerStatusWorking,
		}
		sp.mu.Unlock()

		// 1. Active worker pane (and any subprocess inheriting its HERDR_PANE_ID) -> 403.
		rec := postSuperReplyTest(handler, tok, map[string]any{
			"text": "Ready.",
			"pane": "w-wk:p1",
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("worker pane status = %d, want 403; body=%s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "calico report") || !strings.Contains(rec.Body.String(), "reply_pane_forbidden") {
			t.Fatalf("worker pane 403 body missing calico report guidance: %s", rec.Body.String())
		}

		// 2. Unregistered non-router herdr pane -> 403.
		recOther := postSuperReplyTest(handler, tok, map[string]any{
			"text": "rogue pane",
			"pane": "w-rogue:p9",
		})
		if recOther.Code != http.StatusForbidden {
			t.Fatalf("non-router pane status = %d, want 403; body=%s", recOther.Code, recOther.Body.String())
		}
		if !strings.Contains(recOther.Body.String(), "calico report") {
			t.Fatalf("non-router pane 403 body missing calico report guidance: %s", recOther.Body.String())
		}

		// Verify zero entries leaked into main chat from rejected calls.
		sp.mu.Lock()
		entryCountBefore := len(sp.st.Entries)
		sp.mu.Unlock()
		if entryCountBefore != 0 {
			t.Fatalf("rejected reply calls leaked %d entries into chat", entryCountBefore)
		}

		// 3. Canonical router pane -> 200.
		recRouter := postSuperReplyTest(handler, tok, map[string]any{
			"text": "from canonical router",
			"pane": "w-router:p1",
		})
		if recRouter.Code != http.StatusOK {
			t.Fatalf("canonical router pane status = %d, want 200; body=%s", recRouter.Code, recRouter.Body.String())
		}

		// 4. Empty pane (manual terminal / legacy CLI) -> 200.
		recManual := postSuperReplyTest(handler, tok, map[string]any{
			"text": "from manual terminal",
		})
		if recManual.Code != http.StatusOK {
			t.Fatalf("empty pane status = %d, want 200; body=%s", recManual.Code, recManual.Body.String())
		}
	})

	t.Run("paired machine worker pane blocked even on local pane ID collision while manual terminal passes", func(t *testing.T) {
		srv, sp, handler, _ := newReplyGuardTestEnv(t, nil)
		code, _ := srv.auths.newCode("machine")
		dev, machineTok, err := srv.auths.redeemAndSave(code, "machine", "MacBook", "darwin")
		if err != nil {
			t.Fatalf("auths.redeemAndSave machine: %v", err)
		}
		sp.mu.Lock()
		// Hub canonical router happens to share the raw local pane ID "w1:p1".
		sp.recordCanonicalRouterLaunchLocked("w1:p1", "claude", "sess-hub", time.Now())
		sp.st.Workers["wk-remote"] = &Worker{
			Name:    "wk-remote",
			Kind:    "codex",
			Machine: dev.ID,
			PaneID:  join("w1:p1", dev.ID),
			Status:  workerStatusWorking,
		}
		sp.mu.Unlock()

		// Remote worker sends its local HERDR_PANE_ID ("w1:p1") with machine token ->
		// normalized to "w1:p1@<dev.ID>", must NOT match Hub local "w1:p1", rejected 403.
		recRemoteWk := postSuperReplyTest(handler, machineTok, map[string]any{
			"text": "leaked remote worker reply",
			"pane": "w1:p1",
		})
		if recRemoteWk.Code != http.StatusForbidden {
			t.Fatalf("remote worker pane status = %d, want 403; body=%s", recRemoteWk.Code, recRemoteWk.Body.String())
		}

		// Manual terminal on paired machine (empty pane) -> 200.
		recRemoteManual := postSuperReplyTest(handler, machineTok, map[string]any{
			"text": "manual cli on paired machine",
		})
		if recRemoteManual.Code != http.StatusOK {
			t.Fatalf("paired machine empty pane status = %d, want 200; body=%s", recRemoteManual.Code, recRemoteManual.Body.String())
		}
	})

	t.Run("empty canonical pane boundary still blocks workers and allows fresh router", func(t *testing.T) {
		srv, sp, handler, tok := newReplyGuardTestEnv(t, nil)
		sp.mu.Lock()
		// Canonical router state intentionally nil/empty (fresh startup boundary).
		sp.st.Workers["wk-early"] = &Worker{
			Name:   "wk-early",
			Kind:   "codex",
			PaneID: "w-early:p1",
			Status: workerStatusWorking,
		}
		sp.st.Workers["wk-ended"] = &Worker{
			Name:   "wk-ended",
			Kind:   "codex",
			PaneID: "w-ended:p1",
			Ended:  true,
		}
		sp.mu.Unlock()
		srv.herdr.Remember("w-named-wk:p1", "wk-named")

		// Active worker pane -> 403 even when canonical router pane is empty.
		if rec := postSuperReplyTest(handler, tok, map[string]any{"text": "nope", "pane": "w-early:p1"}); rec.Code != http.StatusForbidden {
			t.Fatalf("active worker with empty canonical status = %d, want 403; body=%s", rec.Code, rec.Body.String())
		}
		// Remembered worker pane in Herdr -> 403 even when canonical router pane is empty.
		if rec := postSuperReplyTest(handler, tok, map[string]any{"text": "nope", "pane": "w-named-wk:p1"}); rec.Code != http.StatusForbidden {
			t.Fatalf("herdr-named worker with empty canonical status = %d, want 403; body=%s", rec.Code, rec.Body.String())
		}
		// Ended worker pane -> 403 when not reclaimed by router.
		if rec := postSuperReplyTest(handler, tok, map[string]any{"text": "nope", "pane": "w-ended:p1"}); rec.Code != http.StatusForbidden {
			t.Fatalf("ended worker with empty canonical status = %d, want 403; body=%s", rec.Code, rec.Body.String())
		}
		// Fresh router pane before canonical state is populated -> 200 (zero false positives).
		if rec := postSuperReplyTest(handler, tok, map[string]any{"text": "cold start router", "pane": "w-fresh-router:p1"}); rec.Code != http.StatusOK {
			t.Fatalf("fresh router with empty canonical status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("router handover overlapped launch and restart recovery boundaries never false-block main router", func(t *testing.T) {
		mock := &replyGuardMockHerdr{
			agents: map[string]Agent{
				"w-restored:p1": {
					Name:   strPtr(routerName),
					PaneID: "w-restored:p1",
					Agent:  strPtr("claude"),
					Session: &struct {
						Kind  string `json:"kind"`
						Value string `json:"value"`
					}{Kind: "id", Value: "sess-live-new"},
				},
				"w-retired:p1": {
					Name:   strPtr(routerName),
					PaneID: "w-retired:p1",
					Agent:  strPtr("claude"),
					Session: &struct {
						Kind  string `json:"kind"`
						Value string `json:"value"`
					}{Kind: "id", Value: "sess-retired-old"},
				},
			},
		}
		srv, sp, handler, tok := newReplyGuardTestEnv(t, mock)
		sp.mu.Lock()
		sp.recordCanonicalRouterLaunchLocked("w-old:p1", "claude", "sess-old", time.Now())
		sp.handover = &handover{pane: "w-handover:p1", kind: "claude", session: "sess-ho"}
		sp.mu.Unlock()
		// Archive sess-retired-old as an ended router session.
		srv.remember(&Ended{
			Kind:    "claude",
			Cwd:     sp.routerDir(),
			Name:    routerName,
			Session: "sess-retired-old",
			Ended:   time.Now().Add(-time.Minute),
		})

		// 1. Overlapped replacement router remembered under temporary calico-next-1 before canonical updates -> 200.
		srv.herdr.Remember("w-next:p1", "calico-next-1")
		if rec := postSuperReplyTest(handler, tok, map[string]any{"text": "overlapped launch reply", "pane": "w-next:p1"}); rec.Code != http.StatusOK {
			t.Fatalf("calico-next-1 pane status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		// 2. Promoted replacement router remembered as "calico" before canonical state writes -> 200.
		srv.herdr.ForgetName("calico-next-1")
		srv.herdr.Remember("w-promoted:p1", routerName)
		if rec := postSuperReplyTest(handler, tok, map[string]any{"text": "promoted router reply", "pane": "w-promoted:p1"}); rec.Code != http.StatusOK {
			t.Fatalf("promoted router pane status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		// 3. Active handover pane -> 200.
		if rec := postSuperReplyTest(handler, tok, map[string]any{"text": "handover pane reply", "pane": "w-handover:p1"}); rec.Code != http.StatusOK {
			t.Fatalf("handover pane status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		// 4. Restored live router under new pane ID before first reconcile tick updates canonical -> 200.
		if rec := postSuperReplyTest(handler, tok, map[string]any{"text": "restored router reply", "pane": "w-restored:p1"}); rec.Code != http.StatusOK {
			t.Fatalf("restored router pane status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		// 5. Superseded ended router session reappearing on another pane -> 403.
		if rec := postSuperReplyTest(handler, tok, map[string]any{"text": "stale retired router", "pane": "w-retired:p1"}); rec.Code != http.StatusForbidden {
			t.Fatalf("retired router pane status = %d, want 403; body=%s", rec.Code, rec.Body.String())
		}

		// 6. Ended worker pane reused later as canonical router -> 200.
		sp.mu.Lock()
		sp.st.Workers["wk-reused"] = &Worker{Name: "wk-reused", Kind: "codex", PaneID: "w-reused:p1", Ended: true}
		sp.recordCanonicalRouterLaunchLocked("w-reused:p1", "claude", "sess-reused", time.Now())
		sp.mu.Unlock()
		if rec := postSuperReplyTest(handler, tok, map[string]any{"text": "reused pane canonical router", "pane": "w-reused:p1"}); rec.Code != http.StatusOK {
			t.Fatalf("reused canonical router pane status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("dream pane keeps 409 conflict guard during active dream", func(t *testing.T) {
		srv, sp, handler, tok := newReplyGuardTestEnv(t, nil)
		sp.mu.Lock()
		sp.recordCanonicalRouterLaunchLocked("w-router:p1", "claude", "sess-r1", time.Now())
		sp.dream = &dreamRun{pane: "w-dream:p1"}
		sp.mu.Unlock()
		srv.herdr.Remember("w-dream:p1", dreamName)

		rec := postSuperReplyTest(handler, tok, map[string]any{"text": "dream leak", "pane": "w-dream:p1"})
		if rec.Code != http.StatusConflict {
			t.Fatalf("dream pane during dream status = %d, want 409; body=%s", rec.Code, rec.Body.String())
		}
	})
}

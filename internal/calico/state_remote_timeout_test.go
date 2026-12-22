package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newMockPaneHerdrConn(paneID, agentName, status string, delay *atomic.Int64, calls *atomic.Int64) *herdrConn {
	return &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				line, err := bufio.NewReader(c2).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string `json:"id"`
					Method string `json:"method"`
				}
				_ = json.Unmarshal(line, &req)
				if calls != nil {
					calls.Add(1)
				}
				if delay != nil {
					if d := time.Duration(delay.Load()); d > 0 {
						select {
						case <-time.After(d):
						case <-ctx.Done():
							return
						}
					}
				}
				var result any
				switch req.Method {
				case "workspace.list":
					result = map[string]any{"workspaces": []map[string]any{{"workspace_id": "w1", "number": 1, "label": "work"}}}
				case "pane.list":
					result = map[string]any{"panes": []map[string]any{{
						"pane_id":      paneID,
						"workspace_id": "w1",
						"agent":        "claude",
						"agent_status": status,
						"cwd":          "/tmp",
					}}}
				case "agent.list":
					result = map[string]any{"agents": []map[string]any{{
						"pane_id":      paneID,
						"workspace_id": "w1",
						"name":         agentName,
						"agent":        "claude",
						"agent_status": status,
						"cwd":          "/tmp",
					}}}
				case "pane.read":
					result = map[string]any{"read": map[string]any{"text": "> "}}
				default:
					result = map[string]any{}
				}
				b, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": result})
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}
}

func TestStateHalfOpenRemoteNodeBoundedTimeoutCooldownAndRecovery(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	localCalls := &atomic.Int64{}
	remoteCalls := &atomic.Int64{}
	remoteDelay := &atomic.Int64{}
	// Simulate a TCP half-open / sleeping remote node that hangs for 10s.
	remoteDelay.Store(int64(10 * time.Second))

	var titleHits atomic.Int64
	remoteTitleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		titleHits.Add(1)
		if d := time.Duration(remoteDelay.Load()); d > 0 {
			select {
			case <-time.After(d):
			case <-r.Context().Done():
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"sessions": map[string]paneSession{
				"w1:p2": {Title: "Remote Work", Session: "sess-remote-1"},
			},
		})
	}))
	t.Cleanup(remoteTitleSrv.Close)

	h := newHerdr(filepath.Join(home, "herdr.sock"), "hub-host", home)
	h.local.conn = newMockPaneHerdrConn("w1:p1", "local-wk", "working", nil, localCalls)
	h.remoteListTimeout = 60 * time.Millisecond
	h.remoteSlowCooldown = 2 * time.Second
	h.remoteRecoveryTimeout = 150 * time.Millisecond

	remoteID := "node-sleep-" + t.Name()
	h.attach(&Machine{
		ID:     remoteID,
		Name:   "sleep-laptop",
		Online: true,
		conn:   newMockPaneHerdrConn("w1:p2", "remote-wk", "working", remoteDelay, remoteCalls),
		client: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				u := *req.URL
				parsed, _ := http.NewRequestWithContext(req.Context(), req.Method, remoteTitleSrv.URL+u.RequestURI(), req.Body)
				return http.DefaultClient.Do(parsed)
			}),
		},
	})
	h.Remember("w1:p2@"+remoteID, "remote-wk")

	srv := &Server{herdr: h, token: "tok", home: home, remoteTitleWait: 50 * time.Millisecond}

	// 1) First cold GET /api/state must bound the half-open remote node near
	//    remoteListTimeout (60ms) instead of stalling for 5s, while returning
	//    local panes cleanly and preserving remote metadata.
	start := time.Now()
	req := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	rec := httptest.NewRecorder()
	srv.getState(rec, req)
	firstDur := time.Since(start)
	if rec.Code != http.StatusOK {
		t.Fatalf("first GET /api/state status=%d body=%s", rec.Code, rec.Body.String())
	}
	if firstDur >= 600*time.Millisecond {
		t.Fatalf("first GET /api/state took %v with half-open remote node, want <600ms (remote timeout=60ms)", firstDur)
	}
	var st1 PaneState
	if err := json.Unmarshal(rec.Body.Bytes(), &st1); err != nil {
		t.Fatalf("decode state 1: %v", err)
	}
	if !st1.OK || len(st1.Agents) != 1 || st1.Agents[0].PaneID != "w1:p1" {
		t.Fatalf("state 1 unexpected agents=%+v ok=%v", st1.Agents, st1.OK)
	}
	if h.MachineHerdrOK(remoteID) {
		t.Fatalf("expected MachineHerdrOK(%q)=false after remote timeout", remoteID)
	}
	if got := h.Name("w1:p2@" + remoteID); got != "remote-wk" {
		t.Fatalf("expected timed-out remote pane name preserved, got %q", got)
	}
	if got := titleHits.Load(); got != 0 {
		t.Fatalf("expected 0 doomed remote /api/titles calls when remote returned 0 panes, got %d", got)
	}

	// 2) Second GET /api/state during slow cooldown must skip blocking on the
	//    half-open node and complete in a few milliseconds.
	start2 := time.Now()
	rec2 := httptest.NewRecorder()
	srv.getState(rec2, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	secondDur := time.Since(start2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("second GET /api/state status=%d", rec2.Code)
	}
	if secondDur >= 150*time.Millisecond {
		t.Fatalf("second GET /api/state during cooldown took %v, want fast skip (<150ms)", secondDur)
	}

	// 3) Wake the remote node up (0ms delay) and verify automatic background
	//    recovery clears the slow cooldown (after cooldown window or probe)
	//    so GET /api/state immediately includes both local & remote panes + title.
	remoteDelay.Store(0)
	h.markRemoteSlow(remoteID, nil, time.Now())
	recoverDeadline := time.Now().Add(2 * time.Second)
	for h.isRemoteSlow(remoteID, time.Now()) {
		if time.Now().After(recoverDeadline) {
			t.Fatalf("background recovery probe did not clear remoteSlowUntil for %q", remoteID)
		}
		time.Sleep(15 * time.Millisecond)
	}

	rec3 := httptest.NewRecorder()
	srv.getState(rec3, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	if rec3.Code != http.StatusOK {
		t.Fatalf("recovered GET /api/state status=%d", rec3.Code)
	}
	var st3 PaneState
	if err := json.Unmarshal(rec3.Body.Bytes(), &st3); err != nil {
		t.Fatalf("decode state 3: %v", err)
	}
	if len(st3.Agents) != 2 {
		t.Fatalf("expected 2 agents (local + recovered remote), got %+v", st3.Agents)
	}
	var sawRemote bool
	for _, a := range st3.Agents {
		if a.PaneID == "w1:p2@"+remoteID {
			sawRemote = true
			if a.Topic != "Remote Work" || a.Session != "sess-remote-1" {
				t.Fatalf("expected recovered remote title/session, got topic=%q session=%q", a.Topic, a.Session)
			}
		}
	}
	if !sawRemote {
		t.Fatalf("missing recovered remote pane in %+v", st3.Agents)
	}
}

func TestStateRemoteTitleColdTimeoutBounded(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	h := newHerdr(filepath.Join(home, "herdr.sock"), "hub-host", home)
	h.local.conn = newMockPaneHerdrConn("w1:p1", "local-wk", "working", nil, nil)
	h.remoteListTimeout = 200 * time.Millisecond

	// Remote herdr list answers fast, but /api/titles hangs until test cleanup.
	stopHanging := make(chan struct{})
	hangingTitles := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-stopHanging:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(stopHanging)
		hangingTitles.Close()
	})

	remoteID := "node-slow-titles-" + t.Name()
	h.attach(&Machine{
		ID:     remoteID,
		Name:   "slow-titles-node",
		Online: true,
		conn:   newMockPaneHerdrConn("w1:p2", "remote-wk", "working", nil, nil),
		client: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				parsed, _ := http.NewRequestWithContext(req.Context(), req.Method, hangingTitles.URL+req.URL.RequestURI(), req.Body)
				return http.DefaultClient.Do(parsed)
			}),
		},
	})
	srv := &Server{herdr: h, token: "tok", home: home, remoteTitleWait: 50 * time.Millisecond}

	start := time.Now()
	st := srv.state(context.Background())
	dur := time.Since(start)
	if !st.OK || len(st.Agents) != 2 {
		t.Fatalf("unexpected state: ok=%v agents=%+v", st.OK, st.Agents)
	}
	if dur >= 600*time.Millisecond {
		t.Fatalf("cold remote title stall took %v, want bounded near remoteTitleWait (50ms)", dur)
	}
}

// A call that times out returns with its context expired: that is how callers
// tell a slow node, to skip it for a while, from one that failed.
func TestHerdrCallTimeoutLeavesContextExpired(t *testing.T) {
	t.Parallel()
	var delay atomic.Int64
	delay.Store(int64(5 * time.Second))
	c := newMockPaneHerdrConn("w1:p1", "wk", "done", &delay, nil)
	var early atomic.Int64
	var wg sync.WaitGroup
	for range 500 {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			if _, err := c.call(ctx, "agent.list", nil); err == nil || ctx.Err() == nil {
				early.Add(1)
			}
		})
	}
	wg.Wait()
	if n := early.Load(); n != 0 {
		t.Fatalf("%d of 500 timed-out calls returned before their context expired", n)
	}
}

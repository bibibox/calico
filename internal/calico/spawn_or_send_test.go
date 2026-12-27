package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func attachRealAgentGetMock(srv *Server, mock *workerErrMockHerdr, onAgentGet func(target string)) *int {
	var hits int
	var hitsMu sync.Mutex
	srv.herdr.local.conn = &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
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
				var res any
				var herr error
				if req.Method == "agent.get" {
					target, _ := req.Params["target"].(string)
					hitsMu.Lock()
					hits++
					hitsMu.Unlock()
					if onAgentGet != nil {
						onAgentGet(target)
					}
					mock.mu.Lock()
					found := false
					for _, p := range mock.panes {
						if p.name == target || p.paneID == target {
							agent := map[string]any{
								"name":         p.name,
								"pane_id":      p.paneID,
								"workspace_id": p.wsID,
								"agent":        p.kind,
								"agent_status": p.status,
								"cwd":          p.cwd,
							}
							if p.session != "" {
								agent["agent_session"] = map[string]any{"kind": "id", "value": p.session}
							}
							res = map[string]any{"agent": agent}
							found = true
							break
						}
					}
					mock.mu.Unlock()
					if !found {
						herr = &HerdrError{Code: "not_found", Message: "agent not found"}
					}
				} else {
					res, herr = mock.handle(req.Method, req.Params)
				}
				env := map[string]any{"id": req.ID}
				if herr != nil {
					if he, ok := herr.(*HerdrError); ok {
						env["error"] = he
					} else {
						return
					}
				} else {
					env["result"] = res
				}
				b, _ := json.Marshal(env)
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}
	return &hits
}

func TestShowWorkerFollowUpHints(t *testing.T) {
	t.Parallel()
	_, sp, _, _ := newQuotaFallbackTestEnv(t, "")
	now := time.Now()
	sp.nowFn = func() time.Time { return now }

	sp.mu.Lock()
	sp.st.Workers["wk-working"] = &Worker{
		Name: "wk-working", Kind: "codex", Cwd: sp.dir, Thread: mainThread,
		PaneID: "w1:p2", Session: "sess-work", Status: workerStatusWorking, CreatedAt: now.Add(-2 * time.Minute),
	}
	sp.st.Workers["wk-idle"] = &Worker{
		Name: "wk-idle", Kind: "claude", Cwd: sp.dir, Thread: mainThread,
		PaneID: "w1:p3", Session: "sess-idle", Status: workerStatusIdle, CreatedAt: now.Add(-5 * time.Minute),
	}
	sp.st.Workers["wk-done-live"] = &Worker{
		Name: "wk-done-live", Kind: "codex", Cwd: sp.dir, Thread: mainThread,
		PaneID: "w1:p4", Session: "sess-done", Status: workerStatusDone, CreatedAt: now.Add(-5 * time.Minute),
	}
	sp.st.Workers["wk-hib"] = &Worker{
		Name: "wk-hib", Kind: "codex", Cwd: sp.dir, Thread: mainThread,
		Session: "sess-hib", Status: workerStatusDone, Ended: true, CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.st.Workers["wk-hibernating"] = &Worker{
		Name: "wk-hibernating", Kind: "codex", Cwd: sp.dir, Thread: mainThread,
		Session: "sess-hibing", Status: workerStatusIdle, Hibernating: true, CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.st.Workers["wk-failed"] = &Worker{
		Name: "wk-failed", Kind: "codex", Cwd: sp.dir, Thread: mainThread,
		Session: "sess-fail", Status: workerStatusFailed, Ended: true, CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.st.Workers["wk-nosess"] = &Worker{
		Name: "wk-nosess", Kind: "codex", Cwd: sp.dir, Thread: mainThread,
		Status: workerStatusGone, Ended: true, Stopped: true, CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.st.Workers["wk-quar"] = &Worker{
		Name: "wk-quar", Kind: "codex", Cwd: sp.dir, Thread: mainThread,
		Session: "sess-quar", Status: workerStatusIdle, CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.workerRecoveryBlocked = true
	sp.quarantinedWorkers = map[string]*Worker{"wk-quar": sp.st.Workers["wk-quar"]}
	sp.mu.Unlock()

	tests := []struct {
		name    string
		want    []string
		notWant []string
	}{
		{
			name: "wk-working",
			want: []string{"terminal: calico show --screen wk-working --source visible --lines 80", "follow-up: online, use `calico send wk-working`"},
		},
		{
			name: "wk-idle",
			want: []string{"terminal: calico show --screen wk-idle --source recent-unwrapped --lines 80", "follow-up: online, use `calico send wk-idle`"},
		},
		{
			name: "wk-done-live",
			want: []string{"terminal: calico show --screen wk-done-live --source recent-unwrapped --lines 80", "follow-up: online, use `calico send wk-done-live`"},
		},
		{
			name:    "wk-hib",
			want:    []string{"follow-up: exited, `calico send wk-hib` resumes it"},
			notWant: []string{"follow-up: online"},
		},
		{
			name:    "wk-hibernating",
			want:    []string{"follow-up: hibernating, retry `calico send wk-hibernating` in a moment"},
			notWant: []string{"follow-up: online"},
		},
		{
			name:    "wk-failed",
			want:    []string{"follow-up: exited, resume via `calico spawn --resume wk-failed`"},
			notWant: []string{"follow-up: online", "calico send wk-failed"},
		},
		{
			name:    "wk-nosess",
			want:    []string{"follow-up: exited with no conversation to resume; spawn a new worker"},
			notWant: []string{"follow-up: online"},
		},
		{
			name:    "wk-quar",
			want:    []string{"follow-up: quarantined, cannot send or resume"},
			notWant: []string{"follow-up: online", "calico send wk-quar", "spawn --resume wk-quar"},
		},
	}

	for _, tc := range tests {
		out, ok := sp.Show(tc.name)
		if !ok {
			t.Fatalf("Show(%s) returned ok=false", tc.name)
		}
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Errorf("Show(%s) missing %q\noutput:\n%s", tc.name, w, out)
			}
		}
		for _, nw := range tc.notWant {
			if strings.Contains(out, nw) {
				t.Errorf("Show(%s) unexpectedly contained %q\noutput:\n%s", tc.name, nw, out)
			}
		}
	}
}

func TestParseSpawnOrSendValidation(t *testing.T) {
	t.Parallel()

	if _, err := parseSpawn([]string{"--or-send", "follow up"}, nil, true); err == nil || !strings.Contains(err.Error(), "--or-send requires --resume") {
		t.Fatalf("expected --or-send without --resume error, got %v", err)
	}

	body, err := parseSpawn([]string{"--resume", "wk-a", "--or-send", "follow up"}, nil, true)
	if err != nil {
		t.Fatalf("parseSpawn --resume --or-send failed: %v", err)
	}
	if body["resume"] != "wk-a" || body["or_send"] != true {
		t.Fatalf("unexpected body: %+v", body)
	}

	bodyTrail, err := parseSpawn([]string{"follow up", "--resume", "wk-a", "--or-send"}, nil, true)
	if err != nil {
		t.Fatalf("parseSpawn trailing --or-send failed: %v", err)
	}
	if bodyTrail["resume"] != "wk-a" || bodyTrail["or_send"] != true {
		t.Fatalf("unexpected trailing body: %+v", bodyTrail)
	}

	bodyDefault, err := parseSpawn([]string{"--resume", "wk-a", "follow up"}, nil, true)
	if err != nil {
		t.Fatalf("parseSpawn --resume without --or-send failed: %v", err)
	}
	if _, exists := bodyDefault["or_send"]; exists {
		t.Fatalf("expected or_send to be omitted when not passed, got %+v", bodyDefault)
	}
}

func TestSuperSpawnResumeOrSend(t *testing.T) {
	t.Parallel()

	t.Run("or_send without resume returns 400", func(t *testing.T) {
		t.Parallel()
		srv, _, _, _ := newQuotaFallbackTestEnv(t, "")
		rec := callSuperSpawn(t, srv, map[string]any{
			"or_send": true,
			"task":    "follow up task",
		})
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "or_send requires resume") {
			t.Fatalf("got code=%d body=%s, want 400 or_send requires resume", rec.Code, rec.Body.String())
		}
	})

	t.Run("online worker without or_send returns clear error", func(t *testing.T) {
		t.Parallel()
		srv, sp, mock, _ := newQuotaFallbackTestEnv(t, "")
		now := time.Now()
		sp.mu.Lock()
		sp.st.Workers["wk-live"] = &Worker{
			Name: "wk-live", Kind: "codex", Cwd: sp.dir, Thread: mainThread,
			PaneID: "w1:p1", Session: "sess-live", Status: workerStatusIdle, CreatedAt: now,
		}
		sp.mu.Unlock()
		mock.mu.Lock()
		mock.panes[0].kind = "codex"
		mock.panes[0].status = "idle"
		mock.panes[0].session = "sess-live"
		mock.mu.Unlock()

		rec := callSuperSpawn(t, srv, map[string]any{
			"resume": "wk-live",
			"task":   "follow up task",
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("got code=%d body=%s, want 400", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, want := range []string{"still running", "`send` it", "--or-send"} {
			if !strings.Contains(body, want) {
				t.Errorf("error missing %q: %s", want, body)
			}
		}
	})

	t.Run("online idle worker with or_send probes real pane_id and routes to send", func(t *testing.T) {
		t.Parallel()
		srv, sp, mock, _ := newQuotaFallbackTestEnv(t, "")
		hits := attachRealAgentGetMock(srv, mock, nil)
		now := time.Now()
		sp.mu.Lock()
		sp.st.Workers["wk-live"] = &Worker{
			Name: "wk-live", Kind: "codex", Cwd: sp.dir, Thread: "chat:topic-1",
			PaneID: "w1:p1", Session: "sess-live", Status: workerStatusIdle, CreatedAt: now,
		}
		sp.mu.Unlock()
		mock.mu.Lock()
		mock.panes[0].name = "wk-live"
		mock.panes[0].kind = "codex"
		mock.panes[0].status = "idle"
		mock.panes[0].session = "sess-live"
		mock.panes[0].cwd = sp.dir
		mock.mu.Unlock()

		recEmpty := callSuperSpawn(t, srv, map[string]any{
			"resume":  "wk-live",
			"or_send": true,
			"task":    "   ",
		})
		if recEmpty.Code != http.StatusBadRequest || !strings.Contains(recEmpty.Body.String(), "text is required") {
			t.Fatalf("empty task with or_send: got code=%d body=%s, want 400", recEmpty.Code, recEmpty.Body.String())
		}

		rec := callSuperSpawn(t, srv, map[string]any{
			"resume":  "wk-live",
			"or_send": true,
			"task":    "please also run vet",
		})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("got code=%d body=%s, want 202", rec.Code, rec.Body.String())
		}
		if *hits != 1 {
			t.Fatalf("expected agent.get probe hit=1, got %d", *hits)
		}
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if resp["action"] != "send" || resp["name"] != "wk-live" || resp["status"] != "queued" || resp["busy"] != false || resp["worker_status"] != "idle" {
			t.Fatalf("unexpected response: %+v", resp)
		}
		trigID, _ := resp["trigger"].(string)
		if trigID == "" {
			t.Fatalf("expected non-empty trigger id in response: %+v", resp)
		}
		sp.mu.Lock()
		trig := sp.st.trigger(trigID)
		sp.mu.Unlock()
		if trig == nil || trig.Text != "please also run vet" || len(trig.Targets) != 1 || trig.Targets[0] != "wk-live" {
			t.Fatalf("expected queued trigger targeting wk-live, got %+v", trig)
		}
	})

	t.Run("online done worker with live pane routes to send via real probe", func(t *testing.T) {
		t.Parallel()
		srv, sp, mock, _ := newQuotaFallbackTestEnv(t, "")
		hits := attachRealAgentGetMock(srv, mock, nil)
		now := time.Now()
		sp.mu.Lock()
		sp.st.Workers["wk-done-live"] = &Worker{
			Name: "wk-done-live", Kind: "codex", Cwd: sp.dir, Thread: "chat:topic-done",
			PaneID: "w1:p1", Session: "sess-done", Status: workerStatusDone, CreatedAt: now,
		}
		sp.mu.Unlock()
		mock.mu.Lock()
		mock.panes[0].name = "wk-done-live"
		mock.panes[0].kind = "codex"
		mock.panes[0].status = "idle"
		mock.panes[0].session = "sess-done"
		mock.panes[0].cwd = sp.dir
		mock.mu.Unlock()

		rec := callSuperSpawn(t, srv, map[string]any{
			"resume":  "wk-done-live",
			"or_send": true,
			"task":    "run one more check",
		})
		if rec.Code != http.StatusAccepted || *hits != 1 {
			t.Fatalf("got code=%d hits=%d body=%s", rec.Code, *hits, rec.Body.String())
		}
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if resp["action"] != "send" || resp["busy"] != false {
			t.Fatalf("unexpected done-live response: %+v", resp)
		}
	})

	t.Run("a hibernating worker rejects or_send", func(t *testing.T) {
		t.Parallel()
		srv, sp, _, _ := newQuotaFallbackTestEnv(t, "")
		now := time.Now()
		sp.mu.Lock()
		sp.st.Workers["wk-hibing"] = &Worker{
			Name: "wk-hibing", Kind: "codex", Cwd: sp.dir, Thread: "chat:hib",
			Session: "sess-hibing", Status: workerStatusIdle, Hibernating: true, CreatedAt: now,
		}
		sp.mu.Unlock()

		recInit := callSuperSpawn(t, srv, map[string]any{
			"resume":  "wk-hibing",
			"or_send": true,
			"task":    "should not be queued",
		})
		if recInit.Code != http.StatusBadRequest || !strings.Contains(recInit.Body.String(), "hibernating") {
			t.Fatalf("initial hibernating: got code=%d body=%s", recInit.Code, recInit.Body.String())
		}
	})

	t.Run("a worker that ends during the probe asks for a retry, which resumes it with its overrides", func(t *testing.T) {
		t.Parallel()
		srv, sp, mock, _ := newQuotaFallbackTestEnv(t, "")
		now := time.Now()
		sp.mu.Lock()
		sp.st.Workers["wk-race"] = &Worker{
			Name: "wk-race", Kind: "codex", Cwd: sp.dir, Thread: "chat:orig",
			PaneID: "w1:p1", Session: "sess-race", Status: workerStatusIdle, CreatedAt: now,
		}
		sp.mu.Unlock()
		mock.mu.Lock()
		mock.panes[0].name = "wk-race"
		mock.panes[0].kind = "codex"
		mock.panes[0].status = "idle"
		mock.panes[0].session = "sess-race"
		mock.panes[0].cwd = sp.dir
		mock.mu.Unlock()
		attachRealAgentGetMock(srv, mock, func(target string) {
			if target == "w1:p1" {
				sp.mu.Lock()
				w := sp.st.Workers["wk-race"]
				w.Ended = true
				w.PaneID = ""
				w.Status = workerStatusDone
				sp.mu.Unlock()
				mock.mu.Lock()
				mock.panes = nil
				mock.mu.Unlock()
			}
		})

		rec := callSuperSpawn(t, srv, map[string]any{
			"resume":  "wk-race",
			"or_send": true,
			"task":    "continue after hibernation race",
			"topic":   "race-topic",
			"label":   "race-label",
			"model":   "o4-mini",
			"effort":  "high",
			"oneshot": true,
		})
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "retry") {
			t.Fatalf("race: got code=%d body=%s, want 409 asking for a retry", rec.Code, rec.Body.String())
		}
		rec = callSuperSpawn(t, srv, map[string]any{
			"resume":  "wk-race",
			"or_send": true,
			"task":    "continue after hibernation race",
			"topic":   "race-topic",
			"label":   "race-label",
			"model":   "o4-mini",
			"effort":  "high",
			"oneshot": true,
		})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("race fallback: got code=%d body=%s, want 202", rec.Code, rec.Body.String())
		}
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if resp["action"] != "resume" || resp["name"] != "wk-race" || resp["topic"] != "race-topic" || resp["label"] != "race-label" || resp["oneshot"] != true {
			t.Fatalf("expected action=resume with preserved overrides, got %+v", resp)
		}
		sp.mu.Lock()
		wk := sp.st.Workers["wk-race"]
		model, effort := wk.Model, wk.Effort
		sp.mu.Unlock()
		if model != "o4-mini" || effort != "high" {
			t.Fatalf("expected model=o4-mini effort=high preserved, got model=%q effort=%q", model, effort)
		}
	})

	t.Run("ended workers with or_send resume normally", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			status  string
			ended   bool
			stopped bool
		}{
			{"wk-hib", workerStatusDone, true, false},
			{"wk-stopped", workerStatusDone, true, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				srv, sp, mock, _ := newQuotaFallbackTestEnv(t, "")
				now := time.Now()
				sp.mu.Lock()
				sp.st.Workers[tc.name] = &Worker{
					Name: tc.name, Kind: "codex", Cwd: sp.dir, Thread: "chat:topic-2",
					Session: "sess-" + tc.name, Status: tc.status, Ended: tc.ended, Stopped: tc.stopped, CreatedAt: now.Add(-10 * time.Minute),
				}
				sp.mu.Unlock()
				mock.mu.Lock()
				mock.panes = nil
				mock.mu.Unlock()

				rec := callSuperSpawn(t, srv, map[string]any{
					"resume":  tc.name,
					"or_send": true,
					"task":    "continue the fix",
				})
				if rec.Code != http.StatusAccepted {
					t.Fatalf("got code=%d body=%s, want 202", rec.Code, rec.Body.String())
				}
				var resp map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
					t.Fatalf("decode response: %v", err)
				}
				if resp["action"] != "resume" || resp["name"] != tc.name || resp["kind"] != "codex" {
					t.Fatalf("unexpected resume response: %+v", resp)
				}
			})
		}
	})
}

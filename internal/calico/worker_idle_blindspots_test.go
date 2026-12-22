package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorker404AndAgyErrorDetectionAndClassification(t *testing.T) {
	t.Parallel()

	nonRetryableCases := []struct {
		name    string
		summary string
		screen  string
		wantSub string
	}{
		{
			name:    "http 404 summary",
			summary: "HTTP 404 Not Found",
			wantSub: "HTTP 404",
		},
		{
			name:    "http error 404 screen",
			screen:  "Error: HTTP error 404\n❯ ",
			wantSub: "HTTP error 404",
		},
		{
			name:    "status code 404 screen",
			screen:  "status code: 404\n❯ ",
			wantSub: "status code: 404",
		},
		{
			name:    "status equals 404 summary",
			summary: "status=404",
			wantSub: "status=404",
		},
		{
			name:    "not_found code 404 other detail",
			screen:  "NOT_FOUND (code 404): Model endpoint does not exist.\n❯ ",
			wantSub: "NOT_FOUND (code 404)",
		},
		{
			name:    "agent execution terminated due to error standalone",
			screen:  "Agent execution terminated due to error\n❯ ",
			wantSub: "Agent execution terminated due to error",
		},
		{
			name:    "agent execution terminated due to error prefixed",
			summary: "⚠ Agent execution terminated due to error",
			wantSub: "Agent execution terminated due to error",
		},
	}
	for _, tc := range nonRetryableCases {
		t.Run("non-retryable/"+tc.name, func(t *testing.T) {
			msg := workerSummaryError(tc.summary)
			if msg == "" {
				msg = agentStopLine(tc.screen, tc.summary)
			}
			if msg == "" || !strings.Contains(msg, tc.wantSub) {
				t.Fatalf("detected=%q, want substring %q (summary=%q screen=%q)", msg, tc.wantSub, tc.summary, tc.screen)
			}
			cls := classifyWorkerAPIError(msg)
			if cls.Message == "" || cls.Retryable || cls.MaxRetries != 0 {
				t.Fatalf("classifyWorkerAPIError(%q) = %+v, want non-retryable", msg, cls)
			}
		})
	}

	transientCases := []struct {
		name    string
		summary string
		screen  string
	}{
		{
			name:    "exact phrase summary",
			summary: "⚠ NOT_FOUND (code 404): Requested entity was not found.",
		},
		{
			name:   "exact phrase screen",
			screen: "NOT_FOUND (code 404): Requested entity was not found.\n❯ ",
		},
		{
			name:   "single-line agy wrapper plus exact phrase",
			screen: "Agent execution terminated due to error: NOT_FOUND (code 404): Requested entity was not found.\n❯ ",
		},
		{
			name:   "two-line agy wrapper plus exact phrase on screen",
			screen: "✗ Agent execution terminated due to error\n  NOT_FOUND (code 404): Requested entity was not found.\n❯ ",
		},
		{
			name:    "two-line agy ERROR_MESSAGE summary",
			summary: "⚠ Agent execution terminated due to error\nNOT_FOUND (code 404): Requested entity was not found.",
		},
	}
	for _, tc := range transientCases {
		t.Run("transient-not-found/"+tc.name, func(t *testing.T) {
			msg := workerSummaryError(tc.summary)
			if msg == "" {
				msg = agentStopLine(tc.screen, tc.summary)
			}
			if !strings.Contains(msg, workerTransientNotFoundPhrase) {
				t.Fatalf("detected=%q, want transient phrase %q", msg, workerTransientNotFoundPhrase)
			}
			cls := classifyWorkerAPIError(msg)
			if !cls.Retryable || cls.RateLimit || cls.MaxRetries != 1 {
				t.Fatalf("classifyWorkerAPIError(%q) = %+v, want Retryable=true RateLimit=false MaxRetries=1", msg, cls)
			}
		})
	}

	falsePositiveCases := []struct {
		name    string
		summary string
		screen  string
	}{
		{
			name:    "bare 404",
			summary: "404",
			screen:  "404\n❯ ",
		},
		{
			name:    "bare not found",
			summary: "Error: file not found",
			screen:  "Error: file not found\n❯ ",
		},
		{
			name:    "bare 404 not found without http or status prefix",
			summary: "404 Not Found",
			screen:  "404 Not Found\n❯ ",
		},
		{
			name:    "prose discussing HTTP 404 and agy error",
			summary: "Fixed HTTP 404, status code: 404, NOT_FOUND (code 404): Requested entity was not found., and Agent execution terminated due to error handling.",
			screen:  "● Fixed HTTP 404, status code: 404, NOT_FOUND (code 404): Requested entity was not found., and Agent execution terminated due to error handling.\n❯ ",
		},
		{
			name:    "tool output containing HTTP 404 and transient phrase before clean reply",
			summary: "Verified the missing endpoint returns 404 as expected.",
			screen: strings.Join([]string{
				"⏺ Bash(curl -i https://example.com/missing)",
				"  ⎿ HTTP 404",
				"    status code: 404",
				"    NOT_FOUND (code 404): Requested entity was not found.",
				"    Agent execution terminated due to error",
				"● Verified the missing endpoint returns 404 as expected.",
				"❯ ",
			}, "\n"),
		},
		{
			name:    "old 404 before retry prompt then clean recovery",
			summary: "Recovered and finished all checks.",
			screen: strings.Join([]string{
				"NOT_FOUND (code 404): Requested entity was not found.",
				"❯ " + workerRetryPrompt,
				"● Recovered and finished all checks.",
				"❯ ",
			}, "\n"),
		},
	}
	for _, tc := range falsePositiveCases {
		t.Run("false-positive/"+tc.name, func(t *testing.T) {
			if got := workerSummaryError(tc.summary); got != "" {
				t.Fatalf("workerSummaryError(%q) = %q, want empty", tc.summary, got)
			}
			if got := agentStopLine(tc.screen, tc.summary); got != "" {
				t.Fatalf("agentStopLine(%q, %q) = %q, want empty", tc.screen, tc.summary, got)
			}
		})
	}
}

func TestWorker404GeneralImmediateFailVsTransientSingleRetry(t *testing.T) {
	t.Parallel()

	t.Run("general 404 fails immediately without retry", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-404-perm", paneID: "w41:p1", wsID: "w41", kind: "agy", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.st.Workers["wk-404-perm"] = &Worker{
			Name: "wk-404-perm", Kind: "agy", Cwd: "/tmp", Task: "run check",
			Thread: mainThread, PaneID: "w41:p1", WorkspaceID: "w41",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
		}

		mock.setPane("wk-404-perm", "idle", "HTTP error 404: model route missing\n❯ ")
		sp.tick(ctx)
		time.Sleep(60 * time.Millisecond)

		if got := mock.promptCount(); got != 0 {
			t.Fatalf("general 404 triggered %d retries, want 0", got)
		}
		sp.mu.Lock()
		w := sp.st.Workers["wk-404-perm"]
		status, rc, lastErr := w.Status, w.RetryCount, w.LastError
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if status != workerStatusError || rc != 0 || !strings.Contains(lastErr, "HTTP error 404") {
			t.Fatalf("worker = (status=%q retry=%d last_error=%q), want error/0/HTTP error 404", status, rc, lastErr)
		}
		if len(trigs) != 1 || trigs[0].Meta[triggerMetaKind] != workerTriggerError || !strings.Contains(trigs[0].Text, "HTTP error 404") {
			t.Fatalf("expected 1 workerTriggerError waking router, got %+v", trigs)
		}
	})

	t.Run("transient NOT_FOUND 404 retries once then fails immediately", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-404-once", paneID: "w42:p1", wsID: "w42", kind: "agy", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.workerRetryWaits = []time.Duration{25 * time.Millisecond, 40 * time.Millisecond, 60 * time.Millisecond}
		sp.st.Workers["wk-404-once"] = &Worker{
			Name: "wk-404-once", Kind: "agy", Cwd: "/tmp", Task: "run check",
			Thread: mainThread, PaneID: "w42:p1", WorkspaceID: "w42",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
		}

		mock.setPane("wk-404-once", "idle", workerTransientNotFoundPhrase+"\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-404-once"]
		st1, rc1, tr1 := w.Status, w.RetryCount, len(sp.st.Triggers)
		sp.mu.Unlock()
		if st1 != workerStatusRetrying || rc1 != 1 || tr1 != 0 {
			t.Fatalf("after 1st transient 404: status=%q retry=%d triggers=%d, want retrying/1/0", st1, rc1, tr1)
		}

		waitUntil(t, 2*time.Second, "single transient 404 retry prompt", func() bool { return mock.promptCount() == 1 })
		mock.setPane("wk-404-once", "working", "❯ "+workerRetryPrompt+"\nThinking...")
		sp.tick(ctx)
		mock.setPane("wk-404-once", "idle", "❯ "+workerRetryPrompt+"\n"+workerTransientNotFoundPhrase+"\n❯ ")
		sp.tick(ctx)

		time.Sleep(80 * time.Millisecond)
		if got := mock.promptCount(); got != 1 {
			t.Fatalf("transient 404 must allow at most 1 retry, got %d prompts", got)
		}
		sp.mu.Lock()
		st2, rc2, lastErr := w.Status, w.RetryCount, w.LastError
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if st2 != workerStatusError || rc2 != 1 || !strings.Contains(lastErr, workerTransientNotFoundPhrase) {
			t.Fatalf("after failed 1st retry: status=%q retry=%d last_error=%q", st2, rc2, lastErr)
		}
		if len(trigs) != 1 || trigs[0].Meta[triggerMetaKind] != workerTriggerError || !strings.Contains(trigs[0].Text, "after 1 automatic retries") {
			t.Fatalf("expected 1 workerTriggerError after 1 retry, got %+v", trigs)
		}
	})

	t.Run("transient NOT_FOUND 404 recovers cleanly on single retry", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-404-heal", paneID: "w43:p1", wsID: "w43", kind: "agy", status: "working", cwd: "/tmp", screen: "Working..."},
		})
		sp.workerRetryWaits = []time.Duration{25 * time.Millisecond, 40 * time.Millisecond}
		sp.st.Workers["wk-404-heal"] = &Worker{
			Name: "wk-404-heal", Kind: "agy", Cwd: "/tmp", Task: "run check",
			Thread: mainThread, PaneID: "w43:p1", WorkspaceID: "w43",
			CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: "working",
		}

		mock.setPane("wk-404-heal", "idle", workerTransientNotFoundPhrase+"\n❯ ")
		sp.tick(ctx)
		waitUntil(t, 2*time.Second, "transient 404 heal prompt", func() bool { return mock.promptCount() == 1 })
		mock.setPane("wk-404-heal", "working", "❯ "+workerRetryPrompt+"\nWorking...")
		sp.tick(ctx)
		mock.setPane("wk-404-heal", "done", "❯ "+workerRetryPrompt+"\n● All checks passed.\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-404-heal"]
		st, rc, lastErr := w.Status, w.RetryCount, w.LastError
		sp.mu.Unlock()
		if st != workerStatusDone || rc != 0 || lastErr != "" {
			t.Fatalf("after silent recovery: status=%q retry=%d last_error=%q, want done/0/empty", st, rc, lastErr)
		}
	})
}

func TestAgyErrorMessageParsesErrorFieldAndTriggersWorkerError(t *testing.T) {
	t.Parallel()

	t.Run("agyLine parses error field fallback and marks Error true", func(t *testing.T) {
		t.Parallel()
		tr := newTranscript("", "agy")
		if !tr.agyLine([]byte(`{"type":"ERROR_MESSAGE","created_at":"2026-12-14T10:00:00Z","error":"NOT_FOUND (code 404): Requested entity was not found."}`)) {
			t.Fatal("agyLine ignored ERROR_MESSAGE with error field")
		}
		if !tr.agyLine([]byte(`{"type":"ERROR_MESSAGE","created_at":"2026-12-14T10:00:01Z","content":"   ","error":"HTTP error 404"}`)) {
			t.Fatal("agyLine ignored ERROR_MESSAGE with whitespace content and error field")
		}
		if !tr.agyLine([]byte(`{"type":"ERROR_MESSAGE","created_at":"2026-12-14T10:00:02Z","content":"API Error: 403 Forbidden","error":"fallback"}`)) {
			t.Fatal("agyLine ignored ERROR_MESSAGE with content field")
		}
		if tr.agyLine([]byte(`{"type":"ERROR_MESSAGE","created_at":"2026-12-14T10:00:03Z","content":"  ","error":""}`)) {
			t.Fatal("agyLine accepted empty ERROR_MESSAGE")
		}
		msgs := tr.view()
		if len(msgs) != 3 {
			t.Fatalf("got %d messages, want 3: %+v", len(msgs), msgs)
		}
		wantTexts := []string{
			"⚠ " + workerTransientNotFoundPhrase,
			"⚠ HTTP error 404",
			"⚠ API Error: 403 Forbidden",
		}
		for i, want := range wantTexts {
			if msgs[i].Kind != "assistant" || !msgs[i].Error || msgs[i].Phase != "" || msgs[i].Text != want {
				t.Fatalf("msgs[%d] = %+v, want assistant Error=true Phase=\"\" Text=%q", i, msgs[i], want)
			}
		}
	})

	t.Run("end-to-end agy transcript ERROR_MESSAGE.error triggers worker error", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		t0 := time.Date(2026, 12, 14, 10, 10, 0, 0, time.UTC)
		sid := "sess-agy-err-field"
		s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-agy-404", paneID: "w44:p1", wsID: "w44", kind: "agy", status: "working", cwd: "/tmp", session: sid, screen: "Working..."},
		})
		sp.workerFlushGrace = -1
		sp.nowFn = func() time.Time { return t0 }
		sp.st.Workers["wk-agy-404"] = &Worker{
			Name: "wk-agy-404", Kind: "agy", Cwd: "/tmp", Task: "audit repo",
			Thread: mainThread, PaneID: "w44:p1", WorkspaceID: "w44", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.mu.Lock()
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-agy-404"] = t0
		sp.workerBaseline["wk-agy-404"] = workerTurnBaseline{deliveredAt: t0}
		sp.mu.Unlock()

		trPath := filepath.Join(s.agyCLIHome(), "brain", sid, ".system_generated", "logs", "transcript.jsonl")
		errLine, _ := json.Marshal(map[string]any{
			"type":       "ERROR_MESSAGE",
			"created_at": t0.Add(2 * time.Second).UTC().Format(time.RFC3339),
			"error":      "HTTP error 404: upstream route not found",
		})
		writeJSONLLines(t, trPath, []string{
			agyPlannerLine(t0.Add(time.Second), "Inspecting config before running tests.", []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "go test ./..."}},
			}),
			agyGenericResultLine(t0.Add(time.Second), t0.Add(1500*time.Millisecond), "ok"),
			string(errLine),
		})

		mock.setPane("wk-agy-404", "idle", "❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-agy-404"]
		status, lastErr := w.Status, w.LastError
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if status != workerStatusError || !strings.Contains(lastErr, "HTTP error 404") {
			t.Fatalf("agy ERROR_MESSAGE.error worker = (status=%q last_error=%q), want error/HTTP error 404", status, lastErr)
		}
		if len(trigs) != 1 || trigs[0].Meta[triggerMetaKind] != workerTriggerError {
			t.Fatalf("expected 1 workerTriggerError, got %+v", trigs)
		}
	})

	t.Run("end-to-end agy transcript ERROR_MESSAGE.error transient 404 retries once then errors", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		t0 := time.Date(2026, 12, 14, 10, 15, 0, 0, time.UTC)
		sid := "sess-agy-err-transient-404"
		s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-agy-404-tr", paneID: "w44b:p1", wsID: "w44b", kind: "agy", status: "working", cwd: "/tmp", session: sid, screen: "Working..."},
		})
		sp.workerFlushGrace = -1
		sp.workerRetryWaits = []time.Duration{25 * time.Millisecond, 40 * time.Millisecond}
		sp.nowFn = func() time.Time { return t0 }
		sp.st.Workers["wk-agy-404-tr"] = &Worker{
			Name: "wk-agy-404-tr", Kind: "agy", Cwd: "/tmp", Task: "audit repo",
			Thread: mainThread, PaneID: "w44b:p1", WorkspaceID: "w44b", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.mu.Lock()
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-agy-404-tr"] = t0
		sp.workerBaseline["wk-agy-404-tr"] = workerTurnBaseline{deliveredAt: t0}
		sp.mu.Unlock()

		trPath := filepath.Join(s.agyCLIHome(), "brain", sid, ".system_generated", "logs", "transcript.jsonl")
		errLine1, _ := json.Marshal(map[string]any{
			"type":       "ERROR_MESSAGE",
			"created_at": t0.Add(2 * time.Second).UTC().Format(time.RFC3339),
			"error":      workerTransientNotFoundPhrase,
		})
		lines := []string{
			agyPlannerLine(t0.Add(time.Second), "Checking repo.", []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "git status"}},
			}),
			agyGenericResultLine(t0.Add(time.Second), t0.Add(1500*time.Millisecond), "ok"),
			string(errLine1),
		}
		writeJSONLLines(t, trPath, lines)

		mock.setPane("wk-agy-404-tr", "idle", "❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		w := sp.st.Workers["wk-agy-404-tr"]
		st1, rc1 := w.Status, w.RetryCount
		sp.mu.Unlock()
		if st1 != workerStatusRetrying || rc1 != 1 {
			t.Fatalf("after 1st transient agy ERROR_MESSAGE: status=%q retry=%d, want retrying/1", st1, rc1)
		}

		waitUntil(t, 2*time.Second, "agy transient 404 retry prompt", func() bool { return mock.promptCount() == 1 })
		errLine2, _ := json.Marshal(map[string]any{
			"type":       "ERROR_MESSAGE",
			"created_at": t0.Add(5 * time.Second).UTC().Format(time.RFC3339),
			"error":      workerTransientNotFoundPhrase,
		})
		writeJSONLLines(t, trPath, append(lines, string(errLine2)))
		mock.setPane("wk-agy-404-tr", "working", "Working...")
		sp.tick(ctx)
		mock.setPane("wk-agy-404-tr", "idle", "❯ ")
		sp.tick(ctx)

		time.Sleep(80 * time.Millisecond)
		if got := mock.promptCount(); got != 1 {
			t.Fatalf("agy transient 404 must retry at most once, got %d prompts", got)
		}
		sp.mu.Lock()
		st2, rc2 := w.Status, w.RetryCount
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if st2 != workerStatusError || rc2 != 1 || len(trigs) != 1 || trigs[0].Meta[triggerMetaKind] != workerTriggerError {
			t.Fatalf("after failed transient agy 404 retry: status=%q retry=%d trigs=%+v", st2, rc2, trigs)
		}
	})
}

func TestInterimNarrationNeverMasqueradesAsFinalTurn(t *testing.T) {
	t.Parallel()

	t.Run("selectAssistantAfterBaseline skips interim and picks only final reply", func(t *testing.T) {
		t.Parallel()
		t1 := time.Date(2026, 12, 14, 11, 0, 1, 0, time.UTC).UnixMilli()
		t2 := time.Date(2026, 12, 14, 11, 0, 5, 0, time.UTC).UnixMilli()
		interimOnly := []*Message{
			{Kind: "user", Text: "fix tests", TurnID: "turn-1", StartedAt: t1 - 500},
			{Kind: "assistant", Phase: "interim", Text: "Reading test files now.", TurnID: "turn-1", StartedAt: t1},
			{Kind: "tool", Name: "run_command", TurnID: "turn-1", StartedAt: t1 + 100},
		}
		if txt, _, _, ok := selectAssistantAfterBaseline(interimOnly, workerTurnBaseline{}); ok || txt != "" {
			t.Fatalf("empty baseline must skip interim message, got ok=%v txt=%q", ok, txt)
		}
		base := workerTurnBaseline{deliveredAt: time.UnixMilli(t1 - 1000)}
		if txt, _, _, ok := selectAssistantAfterBaseline(interimOnly, base); ok || txt != "" {
			t.Fatalf("active baseline must skip interim message, got ok=%v txt=%q", ok, txt)
		}
		withFinal := append(append([]*Message{}, interimOnly...),
			&Message{Kind: "assistant", Text: "All tests pass now.", TurnID: "turn-1", StartedAt: t2},
		)
		if txt, tid, sat, ok := selectAssistantAfterBaseline(withFinal, base); !ok || txt != "All tests pass now." || tid != "turn-1" || sat != t2 {
			t.Fatalf("selectAssistantAfterBaseline(withFinal) = (%q, %q, %d, %v), want final reply", txt, tid, sat, ok)
		}
	})

	for _, remote := range []bool{false, true} {
		mode := "local"
		if remote {
			mode = "remote"
		}
		t.Run("interrupted_interim_plus_tool_alerts_error/"+mode, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			t0 := time.Date(2026, 12, 14, 11, 10, 0, 0, time.UTC)
			const name, pane, sid = "wk-interim", "w45:p1", "sess-interim-cut"
			paneID := pane
			hub, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
				{name: name, paneID: pane, wsID: "w45", kind: "agy", status: "working", cwd: "/tmp/proj", session: sid, screen: "Working..."},
			})
			if remote {
				paneID = join(pane, "node")
				node := &Server{home: hub.home, herdr: newHerdr("", "node", hub.home)}
				node.herdr.local.conn = mock.conn()
				hub.herdr.local.conn = (&workerErrMockHerdr{}).conn()
				hub.herdr.remote["node"] = &Machine{ID: "node", Online: true, conn: mock.conn(), client: &http.Client{
					Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						rec := httptest.NewRecorder()
						req.SetPathValue("id", pane)
						node.lastMessage(rec, req)
						return rec.Result(), nil
					}),
				}}
			}
			sp.workerFlushGrace = -1
			sp.nowFn = func() time.Time { return t0.Add(10 * time.Second) }

			trPath := filepath.Join(hub.agyCLIHome(), "brain", sid, ".system_generated", "logs", "transcript.jsonl")
			writeJSONLLines(t, trPath, []string{
				agyPlannerLine(t0.Add(time.Second), "Step 1: reading router config.", []map[string]any{
					{"name": "read_file", "args": map[string]any{"Path": "/tmp/proj/a.go"}},
				}),
				agyGenericResultLine(t0.Add(time.Second), t0.Add(2*time.Second), "ok"),
				agyPlannerLine(t0.Add(3*time.Second), "Step 2: running full test suite next.", []map[string]any{
					{"name": "run_command", "args": map[string]any{"CommandLine": "go test ./..."}},
				}),
				agyGenericResultLine(t0.Add(3*time.Second), t0.Add(5*time.Second), "PASS"),
			})

			sp.st.Workers[name] = &Worker{
				Name: name, Kind: "agy", Cwd: "/tmp/proj", Task: "fix bug",
				Thread: mainThread, PaneID: paneID, WorkspaceID: join("w45", machineOf(paneID)), Session: sid,
				CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: workerStatusWorking,
			}
			sp.mu.Lock()
			sp.initWorkerRetryMapsLocked()
			sp.workerTurnAt[name] = t0
			sp.workerBaseline[name] = workerTurnBaseline{deliveredAt: t0}
			sp.mu.Unlock()

			mock.setPane(name, "idle", "❯ ")
			sp.tick(ctx)

			sp.mu.Lock()
			if len(sp.st.Triggers) != 1 {
				sp.mu.Unlock()
				t.Fatalf("expected 1 workerTriggerError, got %d: %+v", len(sp.st.Triggers), sp.st.Triggers)
			}
			trig := sp.st.Triggers[0]
			if trig.Meta[triggerMetaKind] != workerTriggerError {
				sp.mu.Unlock()
				t.Fatalf("trigger kind = %q, want %q (text=%q)", trig.Meta[triggerMetaKind], workerTriggerError, trig.Text)
			}
			if strings.Contains(trig.Text, "finished a turn") {
				sp.mu.Unlock()
				t.Fatalf("interim narration must not masquerade as normal finished-a-turn: %q", trig.Text)
			}
			for _, want := range []string{
				"settled with empty output and no report",
				"2 tool calls (last: run_command)",
				"Last interim note: Step 2: running full test suite next.",
			} {
				if !strings.Contains(trig.Text, want) {
					sp.mu.Unlock()
					t.Fatalf("alert trigger missing %q:\n%s", want, trig.Text)
				}
			}
			if routerTriggerPriority(trig) != routerTriggerPrioNormal {
				sp.mu.Unlock()
				t.Fatalf("empty-turn alert priority = %d, want normal", routerTriggerPriority(trig))
			}
			sp.mu.Unlock()

			// Repeat working -> idle jitter with no new entries stays debounced.
			mock.setPane(name, "working", "Working...")
			sp.tick(ctx)
			mock.setPane(name, "idle", "❯ ")
			sp.tick(ctx)
			sp.mu.Lock()
			defer sp.mu.Unlock()
			if len(sp.st.Triggers) != 1 {
				t.Fatalf("repeat no-activity jitter must stay debounced, got %d triggers", len(sp.st.Triggers))
			}
		})
	}

	t.Run("reported worker with only interim plus calico report settles cleanly to done", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		t0 := time.Date(2026, 12, 14, 11, 20, 0, 0, time.UTC)
		sid := "sess-interim-reported"
		s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-rep-int", paneID: "w46:p1", wsID: "w46", kind: "agy", status: "working", cwd: "/tmp/proj", session: sid, screen: "Working..."},
		})
		sp.workerFlushGrace = -1
		sp.nowFn = func() time.Time { return t0.Add(3 * time.Second) }
		sp.st.Workers["wk-rep-int"] = &Worker{
			Name: "wk-rep-int", Kind: "agy", Cwd: "/tmp/proj", Task: "ship fix",
			Thread: mainThread, PaneID: "w46:p1", WorkspaceID: "w46", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: workerStatusWorking,
		}
		sp.mu.Lock()
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-rep-int"] = t0
		sp.workerBaseline["wk-rep-int"] = workerTurnBaseline{deliveredAt: t0}
		sp.mu.Unlock()

		trPath := filepath.Join(s.agyCLIHome(), "brain", sid, ".system_generated", "logs", "transcript.jsonl")
		writeJSONLLines(t, trPath, []string{
			agyPlannerLine(t0.Add(time.Second), "All checks green, submitting calico report now.", []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "calico report 'All checks green'"}},
			}),
			agyGenericResultLine(t0.Add(time.Second), t0.Add(2*time.Second), "ok"),
		})

		if err := sp.Report("wk-rep-int", "All checks green"); err != nil {
			t.Fatalf("Report: %v", err)
		}
		mock.setPane("wk-rep-int", "idle", "❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		w := sp.st.Workers["wk-rep-int"]
		if w.Status != workerStatusDone {
			t.Fatalf("reported worker status = %q, want done", w.Status)
		}
		if len(sp.st.Triggers) != 1 || sp.st.Triggers[0].Meta[triggerMetaKind] != workerTriggerReport {
			t.Fatalf("expected only the report trigger (no error or duplicate turn), got %+v", sp.st.Triggers)
		}
	})

	t.Run("blocked dialog after interim narration stays on blocked branch", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		t0 := time.Date(2026, 12, 14, 11, 30, 0, 0, time.UTC)
		sid := "sess-interim-blocked"
		s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-blk-int", paneID: "w47:p1", wsID: "w47", kind: "agy", status: "working", cwd: "/tmp/proj", session: sid, screen: "Working..."},
		})
		sp.workerFlushGrace = -1
		sp.st.Settings.AskPermissions = true
		sp.nowFn = func() time.Time { return t0.Add(4 * time.Second) }
		sp.st.Workers["wk-blk-int"] = &Worker{
			Name: "wk-blk-int", Kind: "agy", Cwd: "/tmp/proj", Task: "deploy release",
			Thread: mainThread, PaneID: "w47:p1", WorkspaceID: "w47", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: workerStatusWorking,
		}
		sp.mu.Lock()
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-blk-int"] = t0
		sp.workerBaseline["wk-blk-int"] = workerTurnBaseline{deliveredAt: t0}
		sp.mu.Unlock()

		trPath := filepath.Join(s.agyCLIHome(), "brain", sid, ".system_generated", "logs", "transcript.jsonl")
		writeJSONLLines(t, trPath, []string{
			agyPlannerLine(t0.Add(time.Second), "About to run migration script.", []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "./migrate.sh"}},
			}),
		})

		dialog := "Run this command?\n❯ 1. Yes\n  2. No\nEnter to confirm"
		mock.setPane("wk-blk-int", "blocked", dialog)
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		w := sp.st.Workers["wk-blk-int"]
		if w.Status != workerStatusBlocked {
			t.Fatalf("blocked worker status = %q, want blocked", w.Status)
		}
		if len(sp.st.Triggers) != 1 || sp.st.Triggers[0].Meta[triggerMetaKind] != workerTriggerBlocked {
			t.Fatalf("expected 1 workerTriggerBlocked, got %+v", sp.st.Triggers)
		}
		if !strings.Contains(sp.st.Triggers[0].Text, "Run this command?") {
			t.Fatalf("blocked trigger should show dialog screen text, got:\n%s", sp.st.Triggers[0].Text)
		}
	})

	t.Run("zero baseline with interim plus tool transcript still alerts error instead of raw screen fallback", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		t0 := time.Date(2026, 12, 14, 11, 40, 0, 0, time.UTC)
		sid := "sess-interim-nobase"
		s, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-nobase", paneID: "w48:p1", wsID: "w48", kind: "agy", status: "working", cwd: "/tmp/proj", session: sid, screen: "Working..."},
		})
		sp.workerFlushGrace = -1
		sp.nowFn = func() time.Time { return t0.Add(5 * time.Second) }
		sp.st.Workers["wk-nobase"] = &Worker{
			Name: "wk-nobase", Kind: "agy", Cwd: "/tmp/proj", Task: "inspect logs",
			Thread: mainThread, PaneID: "w48:p1", WorkspaceID: "w48", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: workerStatusWorking,
		}
		trPath := filepath.Join(s.agyCLIHome(), "brain", sid, ".system_generated", "logs", "transcript.jsonl")
		writeJSONLLines(t, trPath, []string{
			agyPlannerLine(t0.Add(time.Second), "Reading log tail now.", []map[string]any{
				{"name": "run_command", "args": map[string]any{"CommandLine": "tail -n 50 app.log"}},
			}),
			agyGenericResultLine(t0.Add(time.Second), t0.Add(2*time.Second), "ok"),
		})

		mock.setPane("wk-nobase", "idle", "Reading log tail now.\n❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Triggers) != 1 || sp.st.Triggers[0].Meta[triggerMetaKind] != workerTriggerError {
			t.Fatalf("zero-baseline interim+tool must alert workerTriggerError, got %+v", sp.st.Triggers)
		}
		if !strings.Contains(sp.st.Triggers[0].Text, "Last interim note: Reading log tail now.") {
			t.Fatalf("zero-baseline alert missing last interim note:\n%s", sp.st.Triggers[0].Text)
		}
	})
}

func TestWorkerGCHibernationUnreportedOneShotAlertVsDoneSilent(t *testing.T) {
	resetHistoryForTest(t)
	now := time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC)
	lastActIdle := now.Add(-150 * time.Minute)
	lastActDone := now.Add(-140 * time.Minute)
	repAt := now.Add(-145 * time.Minute)
	faultAt := now.Add(-40 * time.Minute)

	local := &gcMockNode{panes: []gcMockPane{
		{name: "wk-unreported-idle", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "idle", cwd: "/tmp/p", sess: "s-unrep", screen: "> "},
		{name: "wk-reported-done", paneID: "w2:p1", wsID: "w2", kind: "claude", status: "done", cwd: "/tmp/p", sess: "s-rep", screen: "> "},
		{name: "wk-startup-fault", paneID: "w3:p1", wsID: "w3", kind: "", status: "idle", cwd: "/tmp/p", sess: "", screen: "$ "},
	}}
	srv, sp := newWorkerGCTestEnv(t, local, nil)
	sp.nowFn = func() time.Time { return now }
	sp.st.Settings.WorkerMaxLivePerMachine = -1
	sp.st.Workers["wk-unreported-idle"] = &Worker{
		Name: "wk-unreported-idle", Kind: "claude", Cwd: "/tmp/p", Task: "investigate bug",
		Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: "s-unrep",
		CreatedBy: routerName, CreatedAt: now.Add(-180 * time.Minute),
		Status: workerStatusIdle, IdleSince: &lastActIdle,
	}
	sp.st.Workers["wk-reported-done"] = &Worker{
		Name: "wk-reported-done", Kind: "claude", Cwd: "/tmp/p", Task: "finished task",
		Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2", Session: "s-rep",
		CreatedBy: routerName, CreatedAt: now.Add(-175 * time.Minute),
		Status: workerStatusDone, ReportAt: repAt, LastReport: "all done", IdleSince: &lastActDone,
	}
	sp.st.Workers["wk-startup-fault"] = &Worker{
		Name: "wk-startup-fault", Kind: "claude", Cwd: "/tmp/p", Task: "broken boot",
		Thread: mainThread, PaneID: "w3:p1", WorkspaceID: "w3",
		CreatedBy: routerName, CreatedAt: now.Add(-45 * time.Minute),
		Status: workerStatusFailed, Ended: true, StartupFailed: true, IdleSince: &faultAt,
	}

	ctx := context.Background()
	for i := 0; i < 2; i++ {
		live, answered, _ := sp.liveAgentsWithStatus(ctx)
		sp.runWorkerGCSweep(ctx, live, answered, now.Add(time.Duration(i)*3*time.Minute))
	}

	sp.mu.Lock()
	unrepRef := sp.workerRefLocked(sp.st.Workers["wk-unreported-idle"])
	unrepEnded := sp.st.Workers["wk-unreported-idle"].Ended
	doneEnded := sp.st.Workers["wk-reported-done"].Ended
	faultWS := sp.st.Workers["wk-startup-fault"].WorkspaceID
	entriesCount := len(sp.st.Entries)
	notifyCount := len(sp.notifyBuf)
	trigs := append([]*Trigger(nil), sp.st.Triggers...)
	sp.mu.Unlock()

	if !unrepEnded || !doneEnded || faultWS != "" {
		t.Fatalf("hibernation did not complete cleanly: unrepEnded=%v doneEnded=%v faultWS=%q", unrepEnded, doneEnded, faultWS)
	}
	if entriesCount != 0 || notifyCount != 0 {
		t.Fatalf("GC hibernation must stay silent in chat:main/notifyBuf, got entries=%d notifies=%d", entriesCount, notifyCount)
	}
	if len(trigs) != 1 {
		t.Fatalf("expected exactly 1 router reminder (only for unreported idle), got %d: %+v", len(trigs), trigs)
	}
	trig := trigs[0]
	if trig.From != "wk-unreported-idle" || trig.Meta[triggerMetaKind] != workerTriggerHibernated {
		t.Fatalf("unexpected hibernation trigger metadata: %+v", trig)
	}
	if routerTriggerPriority(trig) != routerTriggerPrioNormal {
		t.Fatalf("unreported hibernation reminder priority = %d, want normal", routerTriggerPriority(trig))
	}
	if strings.Contains(trig.Text, "exited") {
		t.Fatalf("hibernation reminder must not contain 'exited': %q", trig.Text)
	}
	for _, want := range []string{
		"wk-unreported-idle",
		lastActIdle.Format("01-02 15:04"),
		"2h30m ago",
		"长时间闲置",
		"spawn --resume wk-unreported-idle",
		"stop wk-unreported-idle",
	} {
		if !strings.Contains(trig.Text, want) {
			t.Fatalf("hibernation reminder missing %q:\n%s", want, trig.Text)
		}
	}
	if arch := srv.findEndedByName("wk-unreported-idle"); arch == nil || arch.Session != "s-unrep" || arch.Reason != "hibernated" {
		t.Fatalf("unreported worker session archive lost: %+v", arch)
	}

	// Re-calling finalizeHibernatedWorker on the already-ended generation must be a no-op (strictly one-shot).
	if sp.finalizeHibernatedWorker(unrepRef, "长时间闲置", false, now.Add(time.Minute)) {
		t.Fatal("duplicate finalizeHibernatedWorker unexpectedly succeeded")
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if len(sp.st.Triggers) != 1 {
		t.Fatalf("duplicate finalize emitted extra triggers: %+v", sp.st.Triggers)
	}
}

func TestShowAndListHibernatedStatusDisplayAndJSONCompat(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	lastAct := now.Add(-2 * time.Hour)
	srv, sp := newWorkerGCTestEnv(t, &gcMockNode{}, nil)
	sp.nowFn = func() time.Time { return now }
	sp.st.Workers = map[string]*Worker{
		"wk-hib-idle": {
			Name: "wk-hib-idle", Kind: "claude", Cwd: "/tmp/p", Task: "unreported task",
			Thread: mainThread, Session: "s-hib-idle", CreatedBy: routerName,
			CreatedAt: now.Add(-3 * time.Hour), EndedAt: now.Add(-30 * time.Minute),
			IdleSince: &lastAct, Status: workerStatusIdle, Ended: true, Stopped: false,
		},
		"wk-hib-done": {
			Name: "wk-hib-done", Kind: "codex", Cwd: "/tmp/p", Task: "reported task",
			Thread: mainThread, Session: "s-hib-done", CreatedBy: routerName,
			CreatedAt: now.Add(-3 * time.Hour), EndedAt: now.Add(-20 * time.Minute),
			ReportAt: lastAct, LastReport: "done", IdleSince: &lastAct,
			Status: workerStatusDone, Ended: true, Stopped: false,
		},
		"wk-live-idle": {
			Name: "wk-live-idle", Kind: "claude", Cwd: "/tmp/p", Task: "live idle task",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: "s-live-idle",
			CreatedBy: routerName, CreatedAt: now.Add(-10 * time.Minute),
			Status: workerStatusIdle, Ended: false, Stopped: false,
		},
		"wk-live-done": {
			Name: "wk-live-done", Kind: "claude", Cwd: "/tmp/p", Task: "live done task",
			Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2", Session: "s-live-done",
			CreatedBy: routerName, CreatedAt: now.Add(-10 * time.Minute),
			ReportAt: now.Add(-2 * time.Minute), Status: workerStatusDone, Ended: false, Stopped: false,
		},
		"wk-stopped": {
			Name: "wk-stopped", Kind: "claude", Cwd: "/tmp/p", Task: "explicitly stopped",
			Thread: mainThread, CreatedBy: routerName, CreatedAt: now.Add(-20 * time.Minute),
			EndedAt: now.Add(-5 * time.Minute), Status: workerStatusIdle, Ended: true, Stopped: true,
		},
		"wk-failed": {
			Name: "wk-failed", Kind: "claude", Cwd: "/tmp/p", Task: "failed boot",
			Thread: mainThread, CreatedBy: routerName, CreatedAt: now.Add(-20 * time.Minute),
			EndedAt: now.Add(-5 * time.Minute), Status: workerStatusFailed, Ended: true, Stopped: false,
		},
	}

	wantShow := map[string]string{
		"wk-hib-idle":  "status: idle (hibernated)  thread:",
		"wk-hib-done":  "status: done (hibernated)  thread:",
		"wk-live-idle": "status: idle  thread:",
		"wk-live-done": "status: done  thread:",
		"wk-stopped":   "status: idle  thread:",
		"wk-failed":    "status: failed  thread:",
	}
	for name, want := range wantShow {
		out, ok := sp.Show(name)
		if !ok {
			t.Fatalf("Show(%s) not found", name)
		}
		if !strings.Contains(out, want) {
			t.Fatalf("Show(%s) missing %q:\n%s", name, want, out)
		}
	}

	listOut := sp.List()
	findLine := func(name string) string {
		for _, line := range strings.Split(listOut, "\n") {
			if strings.Contains(line, " "+name+" ") {
				return line
			}
		}
		return ""
	}
	if line := findLine("wk-hib-idle"); !strings.Contains(line, "idle (hibernated)") {
		t.Fatalf("List() wk-hib-idle line = %q, want idle (hibernated)", line)
	}
	if line := findLine("wk-hib-done"); !strings.Contains(line, "done (hibernated)") {
		t.Fatalf("List() wk-hib-done line = %q, want done (hibernated)", line)
	}
	for _, plain := range []string{"wk-live-idle", "wk-live-done", "wk-stopped", "wk-failed"} {
		if line := findLine(plain); strings.Contains(line, "(hibernated)") {
			t.Fatalf("List() %s must not show (hibernated): %q", plain, line)
		}
	}

	// JSON/machine contracts (/api/super and /api/super/worker/{name}) stay unchanged.
	handler := srv.Routes()
	req := httptest.NewRequest(http.MethodGet, "/api/super/worker/wk-hib-idle", nil)
	req.Header.Set("Authorization", "Bearer test-tok")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/worker/wk-hib-idle = %d body=%s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Worker Worker `json:"worker"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode worker detail: %v", err)
	}
	if detail.Worker.Status != workerStatusIdle || !detail.Worker.Ended || detail.Worker.Stopped {
		t.Fatalf("JSON worker detail changed contract: %+v", detail.Worker)
	}

	req2 := httptest.NewRequest(http.MethodGet, "/api/super", nil)
	req2.Header.Set("Authorization", "Bearer test-tok")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("GET /api/super = %d body=%s", rec2.Code, rec2.Body.String())
	}
	var sv superView
	if err := json.Unmarshal(rec2.Body.Bytes(), &sv); err != nil {
		t.Fatalf("decode /api/super: %v", err)
	}
	gotStatus := map[string]string{}
	for _, w := range sv.Workers {
		gotStatus[w.Name] = w.Status
	}
	if gotStatus["wk-hib-idle"] != workerStatusIdle || gotStatus["wk-hib-done"] != workerStatusDone {
		t.Fatalf("/api/super JSON statuses changed contract: %+v", gotStatus)
	}
}

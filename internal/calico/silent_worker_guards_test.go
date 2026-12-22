package calico

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWorkerMonitorNotificationSettlesSilently(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	const name, pane, session = "worker", "w1:p1", "monitor-session"
	for _, remote := range []bool{false, true} {
		label := "local"
		if remote {
			label = "remote"
		}
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			paneID := pane
			hub, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
				{name: name, paneID: pane, wsID: "w1", kind: "claude", status: "working", cwd: "/tmp/project", session: session},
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
			logPath := filepath.Join(sp.s.home, ".claude", "projects", "-tmp-project", session+".jsonl")
			lines := []string{
				claudeUserTextLine(t0.Add(-2*time.Second), "start monitoring"),
				claudeAssistantTextLine(t0.Add(-time.Second), "prior", "Monitor started"),
			}
			writeJSONLLines(t, logPath, lines)
			w := &Worker{
				Name: name, PaneID: paneID, WorkspaceID: join("w1", machineOf(paneID)), Cwd: "/tmp/project",
				Kind: "claude", Status: workerStatusWorking, Session: session, Thread: mainThread, CreatedAt: t0,
			}
			sp.st.Workers[name] = w
			sp.initWorkerRetryMapsLocked()
			sp.workerBaseline[name] = workerTurnBaseline{
				deliveredAt: t0, lastTurnID: "turn-0", lastAssistantAt: t0.Add(-time.Second).UnixMilli(),
				msgCount: 2, rawAssistantCount: 1, userCount: 1,
			}
			sp.workerTurnAt[name] = t0

			for i, origin := range []string{"task-notification", "monitor-event", "task-notification"} {
				at := t0.Add(time.Duration(3*i+1) * time.Second)
				lines = append(lines, claudeMonitorNotificationLine(at, origin), claudeEmptyAssistantLine(at.Add(time.Second)))
				if i == 1 {
					lines = append(lines, claudeToolUseLine(at.Add(2*time.Second), "check", "monitor-check", "Bash", map[string]any{"command": "cat job.log"}))
				}
				writeJSONLLines(t, logPath, lines)
				// The idle frame lacks the footer, as can happen during a redraw or
				// after the final monitor event. Transcript provenance must suffice.
				mock.setPane(name, "working", "Working...")
				sp.tick(ctx)
				mock.setPane(name, "done", "❯ ")
				sp.tick(ctx)
				sp.mu.Lock()
				if len(sp.st.Triggers) != 0 || w.Status != workerStatusDone {
					sp.mu.Unlock()
					t.Fatalf("background event %d settled with status=%q triggers=%+v", i, w.Status, sp.st.Triggers)
				}
				sp.mu.Unlock()
			}

			at := t0.Add(12 * time.Second)
			lines = append(lines, claudeUserTextLine(at, "check the current status"), claudeEmptyAssistantLine(at.Add(time.Second)))
			writeJSONLLines(t, logPath, lines)
			mock.setPane(name, "working", "Working...")
			sp.tick(ctx)
			mock.setPane(name, "done", "❯ ")
			sp.tick(ctx)
			sp.mu.Lock()
			defer sp.mu.Unlock()
			if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "assistant response with no visible text") {
				t.Fatalf("foreground empty reply did not alert: %+v", sp.st.Triggers)
			}
		})
	}
}

func TestWorkerMonitorVisibleCompletionAfterLongTranscript(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t0 := time.Now().UTC().Truncate(time.Millisecond)
	const name, pane, session = "worker", "w1:p1", "monitor-session"
	_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
		{name: name, paneID: pane, wsID: "w1", kind: "claude", status: "working", cwd: "/tmp/project", session: session},
	})
	sp.workerFlushGrace = -1
	w := &Worker{
		Name: name, PaneID: pane, WorkspaceID: "w1", Cwd: "/tmp/project",
		Kind: "claude", Status: workerStatusWorking, Session: session, Thread: mainThread, CreatedAt: t0,
	}
	sp.st.Workers[name] = w
	path := filepath.Join(sp.s.home, ".claude", "projects", "-tmp-project", session+".jsonl")
	lines := []string{claudeUserTextLine(t0, "start monitoring")}
	for i := 1; i <= maxMessages; i++ {
		at := t0.Add(time.Duration(i) * time.Second)
		lines = append(lines, claudeMonitorNotificationLine(at, "monitor-event"), claudeAssistantTextLine(at.Add(time.Millisecond), "status", "Still running"))
	}
	writeJSONLLines(t, path, lines)
	sp.initWorkerRetryMapsLocked()
	sp.workerBaseline[name] = sp.captureLocalWorkerBaseline(ctx, w)
	sp.workerTurnAt[name] = t0
	completeAt := t0.Add(time.Duration(maxMessages+1) * time.Second)
	lines = append(lines,
		claudeMonitorNotificationLine(completeAt, "task-notification"),
		claudeAssistantTextLine(completeAt.Add(time.Millisecond), "final", "Job finished successfully"),
	)
	writeJSONLLines(t, path, lines)

	mock.setPane(name, "done", "❯ ")
	sp.tick(ctx)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "Job finished successfully") {
		t.Fatalf("latest visible monitor reply was lost behind a full tail window: %+v", sp.st.Triggers)
	}
}

func TestClaudeMonitorProvenanceLeavesHumanAndRetryTurnsIntact(t *testing.T) {
	t.Parallel()
	at := time.Now().UTC()
	for _, notification := range []string{
		claudeMonitorNotificationLine(at, "task-notification"),
		`{"type":"attachment","attachment":{"type":"queued_command","commandMode":"task-notification","prompt":"Job update"}}`,
		`{"type":"user","isMeta":true,"message":{"content":[{"type":"text","text":"<system-reminder>\n<monitor-event>Job update</monitor-event>\n</system-reminder>"}]}}`,
	} {
		tr := newTranscript("", "claude")
		tr.claudeLine([]byte(notification))
		tr.claudeLine([]byte(claudeEmptyAssistantLine(at)))
		if activity := selectTurnActivityAfterBaseline(tr.view(), tr, workerTurnBaseline{}); !activity.hasBackground || activity.hasActivity || tr.userCount != 0 {
			t.Fatalf("background record was classified as user work: %+v", activity)
		}
		tr.claudeLine([]byte(claudeUserTextLine(at.Add(time.Second), "retrying after a temporary model interruption — please continue your previous task from where you left off.")))
		tr.claudeLine([]byte(claudeEmptyAssistantLine(at.Add(2 * time.Second))))
		if !selectTurnActivityAfterBaseline(tr.view(), tr, workerTurnBaseline{}).rawAssistant || tr.userCount != 0 {
			t.Fatal("retry input did not begin a foreground turn")
		}
	}
}

func TestWorkerSettleDiscardsBackgroundProbeFromReboundPane(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
		{name: "worker", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "done", screen: "❯ \n  2 shells, 1 monitor"},
	})
	now := time.Now()
	w := &Worker{Name: "worker", PaneID: "w1:p1", Session: "old", Kind: "claude", Status: workerStatusWorking, CreatedAt: now}
	sp.st.Workers[w.Name] = w
	conn := mock.conn()
	probing, release := make(chan struct{}), make(chan struct{})
	first := true
	sp.s.herdr.local.conn = &herdrConn{dial: func(ctx context.Context) (net.Conn, error) {
		if first {
			first = false
			close(probing)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return conn.dial(ctx)
	}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		sp.testSettleWorker(ctx, w, false, workerStatusDone, false)
	}()
	select {
	case <-probing:
	case <-ctx.Done():
		t.Fatal("settlement did not start its activity probe")
	}
	sp.mu.Lock()
	w.PaneID, w.Session = "w2:p1", "new"
	sp.mu.Unlock()
	close(release)
	<-done

	sp.mu.Lock()
	defer sp.mu.Unlock()
	if w.Status != workerStatusWorking || w.PaneID != "w2:p1" || len(sp.st.Triggers) != 0 {
		t.Fatalf("stale probe changed the rebound worker: %+v, triggers=%+v", w, sp.st.Triggers)
	}
}

func claudeMonitorNotificationLine(at time.Time, origin string) string {
	return `{"type":"attachment","timestamp":"` + at.Format(time.RFC3339Nano) +
		`","attachment":{"type":"queued_command","prompt":"Job update","origin":{"kind":"` + origin + `"}}}`
}

func claudeEmptyAssistantLine(at time.Time) string {
	return `{"type":"assistant","timestamp":"` + at.Format(time.RFC3339Nano) +
		`","message":{"id":"empty","role":"assistant","content":[{"type":"redacted_thinking","data":"opaque"}]}}`
}

// TestSilentWorkerGuardP0AbnormalZeroTextSettle verifies that when a worker
// runs a substantive turn (thinking, tool calls, redacted/empty assistant, or
// unreported working turn without a readable transcript) and settles with zero
// visible assistant text and no `calico report`, Calico alerts the router once
// instead of silently suppressing the wake, while keeping pure duplicate /
// no-activity settles suppressed.
func TestSilentWorkerGuardP0AbnormalZeroTextSettle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("thought_only_turn_alerts_once_then_suppresses_repeat_jitter", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-think", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "working", cwd: "/tmp/proj", screen: "❯ "},
		})
		sp.workerFlushGrace = -1

		projDir := filepath.Join(sp.s.home, ".claude", "projects", "-tmp-proj")
		if err := os.MkdirAll(projDir, 0o700); err != nil {
			t.Fatal(err)
		}
		sid := "sess-think-only-1"
		logPath := filepath.Join(projDir, sid+".jsonl")
		prior := `{"type":"assistant","timestamp":"2026-12-06T10:00:00Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"prior turn ok"}]}}` + "\n"
		thoughtOnly := strings.Join([]string{
			`{"type":"user","timestamp":"2026-12-06T10:05:01Z","message":{"role":"user","content":"diagnose timeout"}}`,
			`{"type":"assistant","timestamp":"2026-12-06T10:05:10Z","message":{"id":"m2","role":"assistant","content":[{"type":"thinking","thinking":"deep private chain of thought exhausting output budget"}]}}`,
		}, "\n") + "\n"
		if err := os.WriteFile(logPath, []byte(prior+thoughtOnly), 0o600); err != nil {
			t.Fatal(err)
		}

		t0 := time.Date(2026, 12, 6, 10, 5, 0, 0, time.UTC)
		sp.st.Workers["wk-think"] = &Worker{
			Name: "wk-think", Kind: "claude", Cwd: "/tmp/proj", Task: "diagnose timeout",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.mu.Lock()
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-think"] = t0
		sp.workerBaseline["wk-think"] = workerTurnBaseline{
			deliveredAt:       t0,
			lastAssistantAt:   time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC).UnixMilli(),
			msgCount:          1,
			rawAssistantCount: 1,
		}
		sp.mu.Unlock()

		mock.setPane("wk-think", "done", "❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		if len(sp.st.Triggers) != 1 {
			sp.mu.Unlock()
			t.Fatalf("expected 1 abnormal empty-turn alert trigger, got %d: %+v", len(sp.st.Triggers), sp.st.Triggers)
		}
		trig := sp.st.Triggers[0]
		if !strings.Contains(trig.Text, "settled with empty output and no report") || !strings.Contains(trig.Text, "1 thought block") {
			sp.mu.Unlock()
			t.Fatalf("unexpected alert text: %q", trig.Text)
		}
		if strings.Contains(trig.Text, "deep private chain of thought") {
			sp.mu.Unlock()
			t.Fatalf("alert must never leak raw thinking prose: %q", trig.Text)
		}
		if routerTriggerPriority(trig) != routerTriggerPrioNormal {
			sp.mu.Unlock()
			t.Fatalf("abnormal empty-turn alert should have normal (non-deferred) priority, got %d", routerTriggerPriority(trig))
		}
		sp.mu.Unlock()

		// Repeat working -> done jitter with NO new transcript entries must be suppressed.
		mock.setPane("wk-think", "working", "Working...")
		sp.tick(ctx)
		mock.setPane("wk-think", "done", "❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Triggers) != 1 {
			t.Fatalf("repeat no-activity jitter must stay debounced, got %d triggers: %+v", len(sp.st.Triggers), sp.st.Triggers)
		}
	})

	t.Run("tool_only_turn_with_zero_text_alerts_router", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-tool", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "working", cwd: "/tmp/proj", screen: "❯ "},
		})
		sp.workerFlushGrace = -1

		projDir := filepath.Join(sp.s.home, ".claude", "projects", "-tmp-proj")
		if err := os.MkdirAll(projDir, 0o700); err != nil {
			t.Fatal(err)
		}
		sid := "sess-tool-only-1"
		logPath := filepath.Join(projDir, sid+".jsonl")
		t0 := time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC)
		lines := []string{
			claudeUserTextLine(t0.Add(time.Second), "run checks"),
			claudeToolUseLine(t0.Add(2*time.Second), "m1", "tu1", "Bash", map[string]any{"command": "go test ./..."}),
			claudeToolResultLine(t0.Add(5*time.Second), "tu1", "ok"),
		}
		writeJSONLLines(t, logPath, lines)

		sp.st.Workers["wk-tool"] = &Worker{
			Name: "wk-tool", Kind: "claude", Cwd: "/tmp/proj", Task: "run checks",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.mu.Lock()
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-tool"] = t0
		sp.workerBaseline["wk-tool"] = workerTurnBaseline{deliveredAt: t0}
		sp.mu.Unlock()

		mock.setPane("wk-tool", "done", "❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Triggers) != 1 {
			t.Fatalf("expected 1 alert trigger for tool-only zero-text turn, got %d: %+v", len(sp.st.Triggers), sp.st.Triggers)
		}
		if !strings.Contains(sp.st.Triggers[0].Text, "1 tool call (last: Bash)") {
			t.Fatalf("expected tool summary in alert, got: %q", sp.st.Triggers[0].Text)
		}
	})

	t.Run("redacted_or_empty_assistant_entry_alerts_router", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-redacted", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "working", cwd: "/tmp/proj", screen: "❯ "},
		})
		sp.workerFlushGrace = -1

		projDir := filepath.Join(sp.s.home, ".claude", "projects", "-tmp-proj")
		if err := os.MkdirAll(projDir, 0o700); err != nil {
			t.Fatal(err)
		}
		sid := "sess-redacted-1"
		logPath := filepath.Join(projDir, sid+".jsonl")
		t0 := time.Date(2026, 12, 6, 11, 10, 0, 0, time.UTC)
		lines := []string{
			`{"type":"assistant","timestamp":"2026-12-06T11:00:00Z","message":{"id":"m0","role":"assistant","content":[{"type":"text","text":"earlier reply"}]}}`,
			`{"type":"assistant","timestamp":"2026-12-06T11:10:05Z","message":{"id":"m1","role":"assistant","content":[{"type":"redacted_thinking","data":"opaque"}]}}`,
		}
		writeJSONLLines(t, logPath, lines)

		sp.st.Workers["wk-redacted"] = &Worker{
			Name: "wk-redacted", Kind: "claude", Cwd: "/tmp/proj", Task: "audit",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.mu.Lock()
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-redacted"] = t0
		sp.workerBaseline["wk-redacted"] = workerTurnBaseline{
			deliveredAt:       t0,
			lastAssistantAt:   time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC).UnixMilli(),
			msgCount:          1,
			rawAssistantCount: 1,
		}
		sp.mu.Unlock()

		mock.setPane("wk-redacted", "done", "❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "settled with empty output and no report") {
			t.Fatalf("expected abnormal alert for redacted-thinking empty turn, got %+v", sp.st.Triggers)
		}
	})

	t.Run("pure_empty_no_activity_settle_stays_suppressed", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-empty-noop", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "working", cwd: "/tmp/proj", screen: "❯ "},
		})
		sp.workerFlushGrace = -1

		projDir := filepath.Join(sp.s.home, ".claude", "projects", "-tmp-proj")
		if err := os.MkdirAll(projDir, 0o700); err != nil {
			t.Fatal(err)
		}
		sid := "sess-noop-1"
		logPath := filepath.Join(projDir, sid+".jsonl")
		t0 := time.Date(2026, 12, 6, 11, 20, 0, 0, time.UTC)
		writeJSONLLines(t, logPath, []string{
			claudeUserTextLine(t0.Add(-10*time.Minute), "old prompt"),
			claudeAssistantTextLine(t0.Add(-9*time.Minute), "m0", "old answer"),
		})

		sp.st.Workers["wk-empty-noop"] = &Worker{
			Name: "wk-empty-noop", Kind: "claude", Cwd: "/tmp/proj", Task: "idle check",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: sid,
			CreatedBy: routerName, CreatedAt: t0.Add(-15 * time.Minute), Status: "working",
		}
		sp.mu.Lock()
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-empty-noop"] = t0
		sp.workerBaseline["wk-empty-noop"] = workerTurnBaseline{
			deliveredAt:       t0,
			lastAssistantAt:   t0.Add(-9 * time.Minute).UnixMilli(),
			msgCount:          2,
			userCount:         1,
			rawAssistantCount: 1,
		}
		sp.mu.Unlock()

		mock.setPane("wk-empty-noop", "done", "❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Triggers) != 0 {
			t.Fatalf("pure no-activity settle must remain suppressed, got triggers=%+v", sp.st.Triggers)
		}
		if len(sp.st.Entries) != 0 {
			t.Fatalf("pure no-activity settle must emit 0 entries, got %+v", sp.st.Entries)
		}
	})

	t.Run("unreported_working_settle_without_transcript_alerts_once_then_debounces", func(t *testing.T) {
		t.Parallel()
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-notx", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "working", cwd: "/tmp/proj", screen: "❯ "},
		})
		sp.workerFlushGrace = -1

		t0 := time.Date(2026, 12, 6, 11, 30, 0, 0, time.UTC)
		sp.st.Workers["wk-notx"] = &Worker{
			Name: "wk-notx", Kind: "claude", Cwd: "/tmp/proj", Task: "resumed job",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: "missing-sess-file",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}
		sp.mu.Lock()
		sp.initWorkerRetryMapsLocked()
		sp.workerTurnAt["wk-notx"] = t0
		sp.workerBaseline["wk-notx"] = workerTurnBaseline{
			deliveredAt: t0,
			resumed:     true, // prevents raw terminal fallback when transcript is missing
		}
		sp.mu.Unlock()

		mock.setPane("wk-notx", "done", "❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "without a readable transcript") {
			sp.mu.Unlock()
			t.Fatalf("expected 1 unreported no-transcript alert, got %+v", sp.st.Triggers)
		}
		sp.mu.Unlock()

		// Repeat jitter without a new prompt delivery must stay debounced.
		mock.setPane("wk-notx", "working", "Working...")
		sp.tick(ctx)
		mock.setPane("wk-notx", "done", "❯ ")
		sp.tick(ctx)

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Triggers) != 1 {
			t.Fatalf("expected repeat no-transcript jitter to stay debounced, got %d", len(sp.st.Triggers))
		}
	})

	t.Run("remote_last_endpoint_reports_thought_activity_without_leaking_text", func(t *testing.T) {
		t.Parallel()
		srv, _, _ := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: "wk-rem", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "done", cwd: "/tmp/proj", screen: "❯ "},
		})
		projDir := filepath.Join(srv.home, ".claude", "projects", "-tmp-proj")
		if err := os.MkdirAll(projDir, 0o700); err != nil {
			t.Fatal(err)
		}
		sid := "sess-remote-think"
		logPath := filepath.Join(projDir, sid+".jsonl")
		t0 := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
		writeJSONLLines(t, logPath, []string{
			claudeAssistantTextLine(t0.Add(-5*time.Minute), "m0", "old reply"),
			claudeUserTextLine(t0.Add(time.Second), "new turn"),
			`{"type":"assistant","timestamp":"2026-12-06T12:00:05Z","message":{"id":"m1","role":"assistant","content":[{"type":"thinking","thinking":"secret chain of thought"}]}}`,
		})

		req := httptest.NewRequest(http.MethodGet,
			"/api/panes/w1:p1/last?session="+sid+"&since_ms="+jsonNumber(int(t0.UnixMilli()))+"&after_ms="+jsonNumber(int(t0.Add(-5*time.Minute).UnixMilli()))+"&after_count=1",
			nil)
		req.SetPathValue("id", "w1:p1")
		rec := httptest.NewRecorder()
		srv.lastMessage(rec, req)
		if rec.Code != 200 {
			t.Fatalf("/last status=%d body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "secret chain of thought") {
			t.Fatalf("/last leaked thinking prose: %s", rec.Body.String())
		}
		var out struct {
			Text          string `json:"text"`
			Stale         bool   `json:"stale"`
			HasTranscript bool   `json:"has_transcript"`
			HasActivity   bool   `json:"has_activity"`
			ThoughtCount  int    `json:"thought_count"`
			MsgCount      int    `json:"msg_count"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode /last: %v", err)
		}
		if out.Text != "" || !out.Stale || !out.HasTranscript || !out.HasActivity || out.ThoughtCount != 1 || out.MsgCount != 3 {
			t.Fatalf("unexpected /last payload: %+v", out)
		}
	})
}

// TestSilentWorkerGuardP1DetectAsShowAndHibernateActiveTime verifies:
//  1. Standalone TUI plugins declaring detect_as ("claude", "codex") resolve
//     through resolveTranscriptKind so `calico show` locates the real transcript
//     and reports true last-active time & TodoProgress instead of CreatedAt.
//  2. `worker_gc` hibernation preserves the worker's last-active timestamp so
//     `calico show` after hibernation (and even after restart / missing log)
//     does not regress to CreatedAt.
func TestSilentWorkerGuardP1DetectAsShowAndHibernateActiveTime(t *testing.T) {
	resetHistoryForTest(t)

	t.Run("detect_as_claude_plugin_show_hits_transcript_mtime_and_progress", func(t *testing.T) {
		srv, sp := newWorkerGCTestEnv(t, &gcMockNode{}, nil)
		agentsDir := filepath.Join(srv.calicoDataDir(), "agents")
		if err := os.MkdirAll(agentsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		manifest := `{"id":"custom-claude-proxy","name":"Custom Claude Proxy","protocol":"tui","command":"claude","detect_as":"claude"}`
		if err := os.WriteFile(filepath.Join(agentsDir, "custom-claude-proxy.json"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}

		workDir := filepath.Join(srv.home, "repo-alpha")
		if err := os.MkdirAll(workDir, 0o700); err != nil {
			t.Fatal(err)
		}
		projDir := filepath.Join(srv.home, ".claude", "projects", claudeProjectSlug(workDir))
		if err := os.MkdirAll(projDir, 0o700); err != nil {
			t.Fatal(err)
		}
		sid := "sess-plugin-claude-42"
		logPath := filepath.Join(projDir, sid+".jsonl")
		now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.Local)
		createdAt := now.Add(-2 * time.Hour)
		txModAt := now.Add(-4 * time.Minute)
		writeJSONLLines(t, logPath, []string{
			claudeUserTextLine(createdAt, "audit parser"),
			claudeToolUseLine(txModAt, "m1", "tu1", "TodoWrite", map[string]any{
				"todos": []map[string]any{
					{"content": "Inspect parser", "status": "completed"},
					{"content": "Patch edge case", "status": "in_progress"},
					{"content": "Run race suite", "status": "pending"},
				},
			}),
		})
		if err := os.Chtimes(logPath, txModAt, txModAt); err != nil {
			t.Fatal(err)
		}

		sp.nowFn = func() time.Time { return now }
		sp.st.Workers["wk-plugin-claude"] = &Worker{
			Name: "wk-plugin-claude", Kind: "custom-claude-proxy", Cwd: workDir, Task: "audit parser",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: sid,
			CreatedBy: routerName, CreatedAt: createdAt, Status: "working",
		}

		out, ok := sp.Show("wk-plugin-claude")
		if !ok {
			t.Fatal("Show(wk-plugin-claude) not found")
		}
		wantLast := "last active: " + txModAt.Format("01-02 15:04") + " (4m ago)\n"
		if !strings.Contains(out, wantLast) {
			t.Fatalf("Show(wk-plugin-claude) did not use detect_as claude transcript mtime (want %q):\n%s", wantLast, out)
		}
		wantProg := "progress: step 2/3 · Patch edge case\n"
		if !strings.Contains(out, wantProg) {
			t.Fatalf("Show(wk-plugin-claude) missing todo progress from transcript (want %q):\n%s", wantProg, out)
		}

		// Also verify Server.findTranscript directly resolves detect_as="claude" to format "claude".
		gotPath, gotFmt := srv.findTranscript("custom-claude-proxy", "id", sid, "", workDir)
		if gotPath != logPath || gotFmt != "claude" {
			t.Fatalf("findTranscript(custom-claude-proxy) = (%q, %q), want (%q, %q)", gotPath, gotFmt, logPath, "claude")
		}

		// A standalone TUI plugin with detect_as="none" must NOT match native Claude logs,
		// and a standalone ACP plugin must stay bound to its own ACP bridge transcript dir.
		noneManifest := `{"id":"custom-none-tui","name":"Custom None","protocol":"tui","command":"sh","detect_as":"none"}`
		if err := os.WriteFile(filepath.Join(agentsDir, "custom-none-tui.json"), []byte(noneManifest), 0o600); err != nil {
			t.Fatal(err)
		}
		if p, _ := srv.findTranscript("custom-none-tui", "id", sid, "", workDir); p != "" {
			t.Fatalf("detect_as=none plugin must not match claude transcript, got %q", p)
		}
		acpManifest := `{"id":"custom-acp-agent","name":"Custom ACP","protocol":"acp","command":"sh","detect_as":"claude"}`
		if err := os.WriteFile(filepath.Join(agentsDir, "custom-acp-agent.json"), []byte(acpManifest), 0o600); err != nil {
			t.Fatal(err)
		}
		acpDir := srv.bridgeTranscriptDir("custom-acp-agent")
		if err := os.MkdirAll(acpDir, 0o700); err != nil {
			t.Fatal(err)
		}
		acpPath := filepath.Join(acpDir, "acp-sess-1.jsonl")
		if err := os.WriteFile(acpPath, []byte(`{"type":"assistant","text":"hi"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if gotACP, gotACPFmt := srv.findTranscript("custom-acp-agent", "id", "acp-sess-1", "", workDir); gotACP != acpPath || gotACPFmt != "acp" {
			t.Fatalf("findTranscript(custom-acp-agent) = (%q, %q), want (%q, %q)", gotACP, gotACPFmt, acpPath, "acp")
		}
	})

	t.Run("detect_as_codex_plugin_findTranscript_resolves_codex", func(t *testing.T) {
		srv, _ := newWorkerGCTestEnv(t, &gcMockNode{}, nil)
		agentsDir := filepath.Join(srv.calicoDataDir(), "agents")
		if err := os.MkdirAll(agentsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		manifest := `{"id":"custom-codex-tui","name":"Custom Codex","protocol":"tui","command":"codex","detect_as":"codex"}`
		if err := os.WriteFile(filepath.Join(agentsDir, "custom-codex-tui.json"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CODEX_HOME", filepath.Join(srv.home, ".codex"))
		sid := "01944444-1111-7222-8333-444444444444"
		sessDir := filepath.Join(srv.home, ".codex", "sessions", "2026", "12", "06")
		if err := os.MkdirAll(sessDir, 0o700); err != nil {
			t.Fatal(err)
		}
		logPath := filepath.Join(sessDir, "rollout-2026-12-06T12-00-00-"+sid+".jsonl")
		if err := os.WriteFile(logPath, []byte(codexAssistantLine(time.Now().UTC(), "hello")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		gotPath, gotFmt := srv.findTranscript("custom-codex-tui", "id", sid, "", srv.home)
		if gotPath != logPath || gotFmt != "codex" {
			t.Fatalf("findTranscript(custom-codex-tui) = (%q, %q), want (%q, %q)", gotPath, gotFmt, logPath, "codex")
		}
	})

	t.Run("worker_gc_hibernation_preserves_last_active_time_for_show", func(t *testing.T) {
		now := time.Now().UTC().Truncate(time.Second)
		createdAt := now.Add(-5 * time.Hour)
		lastActiveAt := now.Add(-150 * time.Minute) // 2h30m ago

		local := &gcMockNode{panes: []gcMockPane{
			{name: "wk-hib-time", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "idle", cwd: "/tmp/proj", sess: "sess-hib-time", screen: "> "},
		}}
		_, sp := newWorkerGCTestEnv(t, local, nil)
		sp.nowFn = func() time.Time { return now }
		sp.st.Settings.WorkerMaxLivePerMachine = -1
		sp.st.Workers["wk-hib-time"] = &Worker{
			Name: "wk-hib-time", Kind: "claude", Cwd: "/tmp/proj", Task: "long analysis",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: "sess-hib-time",
			CreatedBy: routerName, CreatedAt: createdAt, Status: "idle", IdleSince: &lastActiveAt,
		}

		ctx := context.Background()
		live, answered, _ := sp.liveAgentsWithStatus(ctx)
		if got := sp.runWorkerGCSweep(ctx, live, answered, now); got != 1 {
			t.Fatalf("runWorkerGCSweep = %d, want 1", got)
		}

		// Simulate Hub restart (in-memory activity maps cleared; no transcript file on disk).
		sp.mu.Lock()
		sp.gc.activity = map[string]time.Time{}
		sp.workerTurnAt = map[string]time.Time{}
		sp.workerPromptAt = map[string]time.Time{}
		sp.lastScreen = map[string]screenMark{}
		w := sp.st.Workers["wk-hib-time"]
		if w.IdleSince == nil || !w.IdleSince.Equal(lastActiveAt) {
			sp.mu.Unlock()
			t.Fatalf("IdleSince was lost on hibernation: got %v, want %v", w.IdleSince, lastActiveAt)
		}
		sp.mu.Unlock()

		out, ok := sp.Show("wk-hib-time")
		if !ok {
			t.Fatal("Show(wk-hib-time) not found")
		}
		wantLast := "last active: " + lastActiveAt.Format("01-02 15:04") + " (2h30m ago)\n"
		if !strings.Contains(out, wantLast) {
			t.Fatalf("Show(wk-hib-time) regressed to CreatedAt instead of preserved last active (want %q):\n%s", wantLast, out)
		}
	})
}

// TestSilentWorkerGuardP2HibernateUnreportedNotDone verifies that non-fault GC
// hibernation never masquerades an unreported worker (ReportAt.IsZero()) as
// "done", clears its recycled PaneID/WorkspaceID, preserves resumable archive,
// and keeps reported workers transitioning to "done" cleanly.
func TestSilentWorkerGuardP2HibernateUnreportedNotDone(t *testing.T) {
	resetHistoryForTest(t)
	now := time.Now().UTC().Truncate(time.Second)
	oldIdle := now.Add(-150 * time.Minute)
	repAt := now.Add(-155 * time.Minute)

	local := &gcMockNode{panes: []gcMockPane{
		// Even if herdr reported status="done" on turn end, without `calico report`
		// GC hibernation must NOT mark it "done".
		{name: "wk-unreported", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "done", cwd: "/tmp/p", sess: "s-unrep", screen: "> "},
		{name: "wk-reported", paneID: "w2:p1", wsID: "w2", kind: "claude", status: "done", cwd: "/tmp/p", sess: "s-rep", screen: "> "},
	}}
	srv, sp := newWorkerGCTestEnv(t, local, nil)
	sp.nowFn = func() time.Time { return now }
	sp.st.Settings.WorkerMaxLivePerMachine = -1
	sp.st.Workers["wk-unreported"] = &Worker{
		Name: "wk-unreported", Kind: "claude", Cwd: "/tmp/p", Task: "never reported",
		Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: "s-unrep",
		CreatedBy: routerName, CreatedAt: now.Add(-180 * time.Minute), Status: "done", IdleSince: &oldIdle,
	}
	sp.st.Workers["wk-reported"] = &Worker{
		Name: "wk-reported", Kind: "claude", Cwd: "/tmp/p", Task: "properly reported",
		Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2", Session: "s-rep",
		CreatedBy: routerName, CreatedAt: now.Add(-175 * time.Minute), Status: "done",
		ReportAt: repAt, LastReport: "all checks green", IdleSince: &oldIdle,
	}

	ctx := context.Background()
	live, answered, _ := sp.liveAgentsWithStatus(ctx)
	if got := sp.runWorkerGCSweep(ctx, live, answered, now); got != 2 {
		t.Fatalf("runWorkerGCSweep = %d, want 2", got)
	}

	unrep := sp.st.Workers["wk-unreported"]
	if !unrep.Ended || unrep.Hibernating || unrep.Status != "idle" || unrep.PaneID != "" || unrep.WorkspaceID != "" {
		t.Fatalf("unreported hibernated worker bad state: %+v (want Ended=true Status=idle empty PaneID/WorkspaceID)", unrep)
	}
	if unrep.IdleSince == nil || !unrep.IdleSince.Equal(oldIdle) {
		t.Fatalf("unreported hibernated worker lost IdleSince: %v", unrep.IdleSince)
	}
	if arch := srv.findEndedByName("wk-unreported"); arch == nil || arch.Session != "s-unrep" || arch.Reason != "hibernated" {
		t.Fatalf("unreported hibernated worker must still be archived for lossless resume: %+v", arch)
	}

	rep := sp.st.Workers["wk-reported"]
	if !rep.Ended || rep.Hibernating || rep.Status != "done" || rep.PaneID != "" || rep.WorkspaceID != "" {
		t.Fatalf("reported hibernated worker bad state: %+v (want Ended=true Status=done empty PaneID/WorkspaceID)", rep)
	}
	if arch := srv.findEndedByName("wk-reported"); arch == nil || arch.Session != "s-rep" || arch.Reason != "hibernated" {
		t.Fatalf("reported hibernated worker must be archived: %+v", arch)
	}
}

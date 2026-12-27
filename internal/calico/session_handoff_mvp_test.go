package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func writeClaudeRouterLogLines(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestHandoverLocalTranscriptEndTurnAndToolUseGapGuard verifies:
//   - A tool_use gap (stop_reason="tool_use" or running tool without tool_result)
//     sets h.worked=true (avoiding the 90s blind hang) yet NEVER finishes handover
//     prematurely while the old router is still writing memory/.
//   - A genuine terminal end_turn / result event settles handover immediately on
//     idle without waiting 5s or 90s, even if a.Status was never sampled as working.
//   - Pre-handover turns (userCount <= preUserCnt) never false-positive.
func TestHandoverLocalTranscriptEndTurnAndToolUseGapGuard(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	routerDir := filepath.Join(home, "router")
	sessID := "sess-handoff-endturn-1"
	projDir := filepath.Join(claudeDir, "projects", claudeProjectSlug(routerDir))
	logPath := filepath.Join(projDir, sessID+".jsonl")

	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	preUserLine := `{"type":"user","timestamp":"2026-12-26T09:55:00Z","message":{"role":"user","content":"normal prior turn"}}`
	preAssistLine := `{"type":"assistant","timestamp":"2026-12-26T09:55:05Z","message":{"id":"m0","stop_reason":"end_turn","content":[{"type":"text","text":"Prior reply done."}]}}`
	writeClaudeRouterLogLines(t, logPath, []string{preUserLine, preAssistLine})

	var closedMu sync.Mutex
	var closedWS []string
	var startedCount atomic.Int32

	sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "pane.get":
			paneID, _ := params["pane_id"].(string)
			return map[string]any{"pane": map[string]any{"pane_id": paneID, "workspace_id": "w-old"}}, nil, false
		case "workspace.list":
			return map[string]any{"workspaces": []map[string]any{{"workspace_id": "w-old", "label": routerLabel}}}, nil, false
		case "workspace.close":
			wsID, _ := params["workspace_id"].(string)
			closedMu.Lock()
			closedWS = append(closedWS, wsID)
			closedMu.Unlock()
			return map[string]any{}, nil, false
		case "workspace.create":
			return map[string]any{
				"workspace": map[string]any{"workspace_id": "w-new"},
				"root_pane": map[string]any{"pane_id": "w-new:p1"},
			}, nil, false
		case "agent.start":
			startedCount.Add(1)
			return map[string]any{}, nil, false
		default:
			return map[string]any{}, nil, false
		}
	})
	t.Cleanup(func() { waitRouterLaunchDone(t, sp) })
	sp.dir = home
	sp.s.home = home
	sp.st.Settings.RouterKind = "claude"
	sp.nowFn = func() time.Time { return now }
	herdr.Remember("w-old:p1", routerName)
	sp.ensureMemory()

	h := &handover{
		at:         now,
		kind:       "claude",
		session:    sessID,
		pane:       "w-old:p1",
		pct:        80,
		preUserCnt: 1,
	}
	sp.mu.Lock()
	sp.handover = h
	sp.mu.Unlock()

	liveIdle := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "w-old:p1", Kind: "claude", Status: "idle", Session: sessID},
	}

	// 1) Before handover prompt hits transcript (userCount == preUserCnt == 1):
	//    must NOT match pre-handover end_turn!
	sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(2*time.Second))
	sp.mu.Lock()
	if sp.handover == nil || sp.handover.worked {
		sp.mu.Unlock()
		t.Fatalf("pre-handover turn falsely matched: handover=%+v", sp.handover)
	}
	sp.mu.Unlock()

	// 2) Handover prompt arrives + model emits text with stop_reason="tool_use" + tool_use block (still running).
	//    Herdr briefly flickers "idle" in the tool gap — even past 5s (wait=15s):
	//    MUST mark worked=true, MUST NOT finish handover prematurely!
	hoUserLine := `{"type":"user","timestamp":"2026-12-26T10:00:01Z","message":{"role":"user","content":"[calico] Handover. Context is 80% full."}}`
	hoToolGapLine := `{"type":"assistant","timestamp":"2026-12-26T10:00:02Z","message":{"id":"m1","stop_reason":"tool_use","content":[{"type":"text","text":"Writing handoff.md now."},{"type":"tool_use","id":"tu1","name":"Write","input":{"file_path":"memory/handoff.md"}}]}}`
	writeClaudeRouterLogLines(t, logPath, []string{preUserLine, preAssistLine, hoUserLine, hoToolGapLine})

	sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(3*time.Second))
	sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(15*time.Second))
	sp.mu.Lock()
	if sp.handover == nil {
		sp.mu.Unlock()
		t.Fatal("handover prematurely finished during active tool_use gap (>5s)!")
	}
	if !sp.handover.worked {
		sp.mu.Unlock()
		t.Fatal("expected h.worked=true once handover prompt appeared in local transcript")
	}
	sp.mu.Unlock()

	// 3) Tool completes (tool_result) + streaming text WITHOUT stop_reason yet (wait=45s) -> still MUST NOT settle!
	hoToolResLine := `{"type":"user","timestamp":"2026-12-26T10:00:03Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"ok"}]}}`
	hoStreamNoStop := `{"type":"assistant","timestamp":"2026-12-26T10:00:03Z","message":{"id":"m2","content":[{"type":"text","text":"Updating instructions"}]}}`
	writeClaudeRouterLogLines(t, logPath, []string{preUserLine, preAssistLine, hoUserLine, hoToolGapLine, hoToolResLine, hoStreamNoStop})

	sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(45*time.Second))
	sp.mu.Lock()
	if sp.handover == nil {
		sp.mu.Unlock()
		t.Fatal("handover prematurely finished on streaming text without explicit end_turn (>5s)!")
	}
	sp.mu.Unlock()

	// 4) Final assistant message arrives with explicit stop_reason="end_turn" while status stays "idle"
	//    (even < 5s and without ever sampling status=="working"!) -> settles IMMEDIATELY!
	hoFinalLine := `{"type":"assistant","timestamp":"2026-12-26T10:00:04Z","message":{"id":"m3","stop_reason":"end_turn","content":[{"type":"text","text":"Handover complete."}]}}`
	writeClaudeRouterLogLines(t, logPath, []string{preUserLine, preAssistLine, hoUserLine, hoToolGapLine, hoToolResLine, hoStreamNoStop, hoFinalLine})

	sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(4*time.Second))
	waitRouterLaunchDone(t, sp)

	sp.mu.Lock()
	stillHandingOver := sp.handover != nil
	sp.mu.Unlock()
	if stillHandingOver {
		t.Fatal("expected handover to finish immediately once end_turn appeared on idle pane")
	}
	if startedCount.Load() != 1 {
		t.Fatalf("expected 1 fresh router start after handover, got %d", startedCount.Load())
	}
	closedMu.Lock()
	gotClosed := append([]string(nil), closedWS...)
	closedMu.Unlock()
	if len(gotClosed) == 0 || gotClosed[0] != "w-old" {
		t.Fatalf("expected old workspace w-old closed, got %v", gotClosed)
	}
}

// TestHandoverOverlappedRestartSingleWriterBarrierAndWake verifies:
//   - Cold-starting the fresh empty router overlaps with closing the old workspace.
//   - Strict single-writer barrier prevents Turn-1 delivery until old workspace close completes.
//   - finishRouterLaunch immediately signals routerWakeCh.
func TestHandoverOverlappedRestartSingleWriterBarrierAndWake(t *testing.T) {
	t.Parallel()

	closeStarted := make(chan struct{})
	releaseClose := make(chan struct{})
	newCreated := make(chan struct{})
	var promptCount atomic.Int32

	sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "pane.get":
			paneID, _ := params["pane_id"].(string)
			if paneID == "w-old:p1" {
				return map[string]any{"pane": map[string]any{"pane_id": "w-old:p1", "workspace_id": "w-old"}}, nil, false
			}
			return map[string]any{"pane": map[string]any{"pane_id": paneID, "workspace_id": "w-new"}}, nil, false
		case "workspace.list":
			return map[string]any{"workspaces": []map[string]any{{"workspace_id": "w-old", "label": routerLabel}}}, nil, false
		case "workspace.close":
			wsID, _ := params["workspace_id"].(string)
			if wsID == "w-old" {
				select {
				case <-closeStarted:
				default:
					close(closeStarted)
				}
				<-releaseClose
			}
			return map[string]any{}, nil, false
		case "workspace.create":
			select {
			case <-newCreated:
			default:
				close(newCreated)
			}
			return map[string]any{
				"workspace": map[string]any{"workspace_id": "w-new"},
				"root_pane": map[string]any{"pane_id": "w-new:p1"},
			}, nil, false
		case "agent.start":
			return map[string]any{}, nil, false
		case "agent.prompt":
			promptCount.Add(1)
			return map[string]any{}, nil, false
		default:
			return map[string]any{}, nil, false
		}
	})
	t.Cleanup(func() {
		select {
		case <-releaseClose:
		default:
			close(releaseClose)
		}
		waitRouterLaunchDone(t, sp)
	})
	sp.routerWakeCh = make(chan struct{}, 1)
	sp.routerDebounceDisabled = true
	herdr.Remember("w-old:p1", routerName)
	sp.ensureMemory()

	if err := sp.restartRouterOverlapped(context.Background(), "w-old:p1", true); err != nil {
		t.Fatalf("restartRouterOverlapped: %v", err)
	}

	// 1) Prove true overlap: new workspace creation starts WHILE old close is still blocked!
	select {
	case <-closeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("old workspace close did not start")
	}
	select {
	case <-newCreated:
	case <-time.After(2 * time.Second):
		t.Fatal("new workspace create did not overlap with blocked old workspace close")
	}

	// 2) Prove strict single-writer barrier: while old workspace is still closing,
	//    routerLaunching stays true and dispatchRouterTick MUST NOT deliver Turn 1!
	time.Sleep(40 * time.Millisecond)
	sp.mu.Lock()
	launchingDuringClose := sp.routerLaunching
	blockedDuringClose := sp.routerDeliveryBlockedLocked()
	trig := sp.ingestLocked("chat", mainThread, "you", "hello after handover", "", "", "e-turn1")
	sp.mu.Unlock()
	if !launchingDuringClose || !blockedDuringClose {
		t.Fatalf("single-writer barrier broken during old close: launching=%v blocked=%v", launchingDuringClose, blockedDuringClose)
	}
	liveNew := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "w-new:p1", Kind: "fake-cli", Status: "idle", Ready: true},
	}
	sp.dispatchRouterTick(context.Background(), context.Background(), liveNew, []*Trigger{trig}, false, time.Now())
	if promptCount.Load() != 0 {
		t.Fatalf("Turn 1 must NEVER be delivered before old workspace finishes closing, prompts=%d", promptCount.Load())
	}

	// 3) Release old close -> barrier opens, routerLaunching clears, routerWakeCh fires immediately!
	close(releaseClose)
	select {
	case <-sp.routerWakeCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected finishRouterLaunch to wake routerWakeCh immediately")
	}
	waitRouterLaunchDone(t, sp)

	sp.mu.Lock()
	fresh := sp.routerFresh
	sp.mu.Unlock()
	if !fresh {
		t.Fatal("expected routerFresh=true once overlapped restart completed")
	}
}

// TestSoftIdlePreRotation5mWarmCacheGuardAndCooldown enforces Guardrail #1:
//   - Never destroys <5m warm prompt cache (4m59s blocked, 5m01s allowed).
//   - Respects longer active cache TTL (e.g. 1h).
//   - Blocks on <78% usage, recent human interaction, typing, queued triggers,
//     and minimum 15m cooldown between rotations.
//   - Fires silently with zero chat:main info spam when all guards pass.
func TestSoftIdlePreRotation5mWarmCacheGuardAndCooldown(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
		{name: routerName, paneID: "w0:p0", wsID: "w0", kind: "cursor", status: "idle", cwd: "/tmp", screen: "❯ "},
	})
	sp.nowFn = func() time.Time { return now }
	sp.routerLaunching = false
	sp.st.Settings.RouterKind = "cursor"
	sp.st.Settings.RotatePct = 0 // 200K * 75% = 150K cap -> 78% soft cap = 117K

	sid := "cur-soft-prerotate-1"
	curDir := filepath.Join(sp.dir, "transcripts", "cursor")
	if err := os.MkdirAll(curDir, 0o700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(curDir, sid+".jsonl")
	writeUsage := func(used int, bump time.Duration) {
		t.Helper()
		if err := os.WriteFile(logPath, []byte(fmt.Sprintf(`{"type":"usage","used":%d,"window":200000}`+"\n", used)), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := time.Now().Add(bump)
		_ = os.Chtimes(logPath, ts, ts)
	}
	if err := writeACPPaneMeta(curDir, acpPaneMeta{
		PaneID: "w0:p0", SessionID: sid, Path: logPath, Cwd: sp.routerDir(),
	}); err != nil {
		t.Fatal(err)
	}
	live := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "w0:p0", Kind: "cursor", Status: "idle", Session: sid},
	}

	// Meter boundary check: 77% (<117K) omits "rotating soon"; 78% (117K) includes it.
	sp.mu.Lock()
	sp.routerUsage = ctxUsage{Used: 116000, Window: 200000}
	m77 := formatRouterMeter(sp.snapshotRouterMeterLocked(false))
	sp.routerUsage = ctxUsage{Used: 117000, Window: 200000}
	m78 := formatRouterMeter(sp.snapshotRouterMeterLocked(false))
	sp.mu.Unlock()
	if strings.Contains(m77, "rotating soon") {
		t.Fatalf("77%% usage should not emit rotating soon: %q", m77)
	}
	if !strings.Contains(m78, "rotating soon") {
		t.Fatalf("78%% usage must emit rotating soon: %q", m78)
	}

	// Setup clean launch > 20m ago.
	sp.mu.Lock()
	sp.routerLaunchAt = now.Add(-20 * time.Minute)
	sp.routerIdleSince = now.Add(-6 * time.Minute)
	sp.mu.Unlock()

	// 1) 77% (116K < 117K) at 6m idle -> must NOT pre-rotate.
	writeUsage(116000, time.Second)
	sp.checkHandoverAt(context.Background(), live, false, now)
	if sp.handover != nil || mock.promptCount() != 0 {
		t.Fatalf("below 78%% soft cap must not pre-rotate: handover=%+v prompts=%d", sp.handover, mock.promptCount())
	}

	// 2) 78% (117K) at 4m59s idle (< 5m warm cache!) -> MUST NOT pre-rotate!
	writeUsage(117000, 2*time.Second)
	sp.mu.Lock()
	sp.routerIdleSince = now.Add(-4*time.Minute - 59*time.Second)
	sp.mu.Unlock()
	sp.checkHandoverAt(context.Background(), live, false, now)
	if sp.handover != nil || mock.promptCount() != 0 {
		t.Fatalf("4m59s idle must NEVER destroy <5m warm prompt cache: handover=%+v prompts=%d", sp.handover, mock.promptCount())
	}

	// 3) 78% at 5m05s idle, BUT human spoke 3m ago -> blocked!
	sp.mu.Lock()
	sp.routerIdleSince = now.Add(-5*time.Minute - 5*time.Second)
	uRecent := sp.addEntryLocked("user", mainThread, "just checking", "", "")
	uRecent.At = now.Add(-3 * time.Minute)
	sp.mu.Unlock()
	sp.checkHandoverAt(context.Background(), live, false, now)
	if sp.handover != nil {
		t.Fatal("recent human interaction within 5m must block soft pre-rotation")
	}

	// 4) Age human message past 5m, but user is actively typing -> blocked!
	sp.mu.Lock()
	uRecent.At = now.Add(-8 * time.Minute)
	sp.webTypingUntil = now.Add(2 * time.Second)
	sp.mu.Unlock()
	sp.checkHandoverAt(context.Background(), live, false, now)
	if sp.handover != nil {
		t.Fatal("active typing must block soft pre-rotation")
	}

	// 5) Clear typing, but queued=true -> blocked!
	sp.mu.Lock()
	sp.webTypingUntil = time.Time{}
	sp.mu.Unlock()
	sp.checkHandoverAt(context.Background(), live, true, now)
	if sp.handover != nil {
		t.Fatal("queued trigger must block soft pre-rotation")
	}

	// 6) Launch only 10m ago (< 15m cooldown) -> blocked!
	sp.mu.Lock()
	sp.routerLaunchAt = now.Add(-10 * time.Minute)
	sp.mu.Unlock()
	sp.checkHandoverAt(context.Background(), live, false, now)
	if sp.handover != nil {
		t.Fatal("launch within 15m cooldown must block soft pre-rotation")
	}

	// 7) All guards satisfied (>=78%, >=5m idle, >=15m since launch, no recent human, !typing, !queued):
	//    triggers SILENT pre-rotation with zero chat:main info notices!
	sp.mu.Lock()
	sp.routerLaunchAt = now.Add(-20 * time.Minute)
	entriesBefore := len(sp.st.Entries)
	sp.mu.Unlock()
	sp.checkHandoverAt(context.Background(), live, false, now)
	sp.mu.Lock()
	h := sp.handover
	entriesAfter := len(sp.st.Entries)
	lastSoft := sp.routerLastSoftPreRotateAt
	sp.mu.Unlock()
	if h == nil || !h.silent {
		t.Fatalf("expected silent soft pre-rotation to start, got %+v", h)
	}
	if entriesAfter != entriesBefore {
		t.Fatalf("soft idle pre-rotation must be silent in chat:main, added %d entries", entriesAfter-entriesBefore)
	}
	if !lastSoft.Equal(now) {
		t.Fatalf("routerLastSoftPreRotateAt = %v, want %v", lastSoft, now)
	}

	// 8) Minimum 15m cooldown prevents immediate re-trigger 10m later!
	sp.mu.Lock()
	sp.handover = nil
	sp.routerLaunchAt = now.Add(-20 * time.Minute)
	sp.routerIdleSince = now.Add(4 * time.Minute)
	sp.mu.Unlock()
	sp.checkHandoverAt(context.Background(), live, false, now.Add(10*time.Minute))
	if sp.handover != nil {
		t.Fatal("soft pre-rotation must respect 15m cooldown after previous soft pre-rotation")
	}
}

// TestLightweightHandoffSheetLifecycleSecurityAndLongTermPrompt verifies Guardrail #2:
//   - handoverPrompt still explicitly asks to persist long-term rules/notes/tasks
//     AND overwrite <=3 KiB handoff.md, staying <=512 B.
//   - finalizeHandoffFile caps <=3 KiB, stamps session_id + as_of_entry_id + written_at,
//     redacts secrets & apv_* tokens, and removes untouched stale files.
//   - readValidatedHandoff enforces 2h short TTL, session_id binding, consumed flag,
//     and Advisory fence; consumeHandoffFile deletes handoff.md after Turn-1 delivery.
func TestLightweightHandoffSheetLifecycleSecurityAndLongTermPrompt(t *testing.T) {
	t.Parallel()

	sp, _, _ := newPendingTestEnv(t)
	sp.ensureMemory()
	ss, err := openSecretStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := ss.Update("svc", map[string]string{"tok": "sk-super-secret-handoff-999"}); err != nil {
		t.Fatal(err)
	}
	sp.secrets = ss

	// 1) Prompt contract: preserves long-term persistence + delta plain-text direct capture + no hardcoded byte cap + <=512 B budget.
	hp := sp.handoverPrompt(ctxUsage{Used: 150000, Window: 200000})
	for _, want := range []string{
		"[calico] Handover.",
		"instructions.md",
		"notes/",
		"tasks/",
		"tasks/done/",
		"when in doubt, keep open",
		"Plain-text delta",
		"## Decided",
		"## Open",
		"## Active",
	} {
		if !strings.Contains(hp, want) {
			t.Fatalf("handoverPrompt missing %q:\n%s", want, hp)
		}
	}
	for _, banned := range []string{"<=3 KB", "overwrite "} {
		if strings.Contains(hp, banned) {
			t.Fatalf("handoverPrompt must not contain hardcoded size/file-write instruction %q:\n%s", banned, hp)
		}
	}
	if len(hp) > 512 {
		t.Fatalf("handoverPrompt exceeded 512 B: len=%d\n%s", len(hp), hp)
	}

	// 2) Oversized 5 KiB handoff.md with secrets + apv_* token gets bounded <=3 KiB, redacted, and stamped.
	now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }
	sp.mu.Lock()
	lastE := sp.addEntryLocked("calico", mainThread, "Decided on approach B", "", "")
	lastE.At = now.Add(-time.Minute)
	sp.mu.Unlock()

	handoffPath := filepath.Join(sp.memDir(), handoffRelPath)
	rawHandoff := "# Handoff\n- Ruled out option A because of lock contention.\n- Secret: sk-super-secret-handoff-999\n- Approval: apv_liveSecretToken_9988\n- Next: wait for wk-1.\n" + strings.Repeat("extra detail line\n", 300)
	if err := os.WriteFile(handoffPath, []byte(rawHandoff), 0o600); err != nil {
		t.Fatal(err)
	}

	h := &handover{at: now.Add(-10 * time.Second), kind: "claude", session: "sess-prev-1"}
	writtenBytes := sp.finalizeHandoffFile(h, now)
	if writtenBytes <= 0 || writtenBytes > handoffMaxBytes {
		t.Fatalf("finalized handoff.md size = %d, want 1..%d", writtenBytes, handoffMaxBytes)
	}
	stampedRaw, err := os.ReadFile(handoffPath)
	if err != nil {
		t.Fatal(err)
	}
	stamped := string(stampedRaw)
	if strings.Contains(stamped, "sk-super-secret-handoff-999") || strings.Contains(stamped, "apv_liveSecretToken_9988") {
		t.Fatalf("handoff.md leaked secret or approval token:\n%s", stamped)
	}
	if !strings.Contains(stamped, `"session_id":"sess-prev-1"`) || !strings.Contains(stamped, `"as_of_entry_id":"`+lastE.ID+`"`) {
		t.Fatalf("handoff.md missing metadata header:\n%s", stamped)
	}
	if audit := sp.auditMemoryBudget(); audit.HasViolations() {
		t.Fatalf("temporary handoff.md must not trigger upFrontBudget violations: %+v", audit)
	}

	// 3) Validated read succeeds for matching session within 2h TTL.
	sp.mu.Lock()
	sp.lastHandoverSession = "sess-prev-1"
	sp.mu.Unlock()
	start := sp.sessionStart()
	for _, want := range []string{
		sessionStartHandoffStartMarker,
		"session_id=sess-prev-1",
		"as_of_entry_id=" + lastE.ID,
		"Ruled out option A",
		sessionStartHandoffEndMarker,
	} {
		if !strings.Contains(start, want) {
			t.Fatalf("sessionStart missing handoff content %q:\n%s", want, start)
		}
	}

	// 4) Session mismatch and >2h short TTL silently discard handoff.md.
	if got := sp.readValidatedHandoff(sp.memDir(), "sess-other", now); got != "" {
		t.Fatalf("mismatched session_id must discard handoff.md, got:\n%s", got)
	}
	if got := sp.readValidatedHandoff(sp.memDir(), "sess-prev-1", now.Add(handoffMaxAge+time.Minute)); got != "" {
		t.Fatalf("expired (>2h) handoff.md must be silently discarded, got:\n%s", got)
	}

	// 5) Consumption cleanup deletes handoff.md so it is strictly one-shot.
	sp.consumeHandoffFile()
	if _, err := os.Stat(handoffPath); !os.IsNotExist(err) {
		t.Fatalf("consumeHandoffFile must remove memory/handoff.md, stat err=%v", err)
	}
	if strings.Contains(sp.sessionStart(), sessionStartHandoffStartMarker) {
		t.Fatal("consumed handoff.md must not reappear in subsequent sessionStart()")
	}

	// 6) Untouched stale handoff.md from an earlier session is removed on next handover.
	if err := os.WriteFile(handoffPath, []byte("old notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	staleHash := handoffFileHashHex(handoffPath)
	if n := sp.finalizeHandoffFile(&handover{session: "sess-next", preHandoffHash: staleHash}, now); n != 0 {
		t.Fatalf("untouched stale handoff.md should return 0 bytes, got %d", n)
	}
	if _, err := os.Stat(handoffPath); !os.IsNotExist(err) {
		t.Fatalf("untouched stale handoff.md must be deleted, stat err=%v", err)
	}
}

// TestSessionStartDeterministicSlidingWindowClosedTopicsAndAnchorCap verifies
// Item 5 + Guardrail #5:
//   - Closed topics occupy 0 bytes across Active topics, anchors, and sliding window;
//     revived closed topics remain included.
//   - 20 concurrent workers stay strictly <= 3.5 KiB with blocked/error prioritized
//     first and open --opt / approval / --check cards never starved or leaking apv_*.
//   - Strict monotonic prefix order (static -> Hub anchors -> sliding window -> advisory handoff)
//     and cold-switch / Dream preamble strippers remove all new blocks cleanly.
func TestSessionStartDeterministicSlidingWindowClosedTopicsAndAnchorCap(t *testing.T) {
	t.Parallel()

	sp, _, _ := newPendingTestEnv(t)
	sp.ensureMemory()
	now := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	if err := os.WriteFile(filepath.Join(sp.memDir(), "instructions.md"), []byte("# Instructions\n- Keep replies tight.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sp.memDir(), "notes", "index.md"), []byte("# Notes\n- design.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	sp.mu.Lock()
	// 1) An old open --opt decision card on an active topic 15 turns ago.
	uOpt := sp.addEntryLocked("user", mainThread, "要不要把 v0.5.1 切到方案 B？", "", "")
	uOpt.At = now.Add(-50 * time.Minute)
	uOpt.Topic = "核心架构决策"
	cOpt := sp.addEntryLocked("calico", mainThread, "确认方案 B 还是保留方案 A？", "", "")
	cOpt.At = now.Add(-49 * time.Minute)
	cOpt.Topic = "核心架构决策"
	cOpt.Options = []string{"选方案 B", "保留方案 A"}

	// 2) 12 turns of chatter on a topic that is now CLOSED -> must occupy 0 bytes!
	var lastClosedID string
	for i := 1; i <= 12; i++ {
		u := sp.addEntryLocked("user", mainThread, fmt.Sprintf("已关话题闲聊第%d轮", i), "", "")
		u.At = now.Add(-time.Duration(45-i) * time.Minute)
		u.Topic = "已归档旧话题"
		c := sp.addEntryLocked("calico", mainThread, fmt.Sprintf("已关话题回复第%d轮", i), "", "")
		c.At = now.Add(-time.Duration(45-i)*time.Minute + 20*time.Second)
		c.Topic = "已归档旧话题"
		lastClosedID = c.ID
	}

	// 3) A previously closed topic that was REVIVED by a newer message -> MUST stay!
	uOldRev := sp.addEntryLocked("user", mainThread, "复活话题旧消息", "", "")
	uOldRev.At = now.Add(-40 * time.Minute)
	uOldRev.Topic = "复活话题"
	uNewRev := sp.addEntryLocked("user", mainThread, "复活话题新追问：再核实下回归用例", "", "")
	uNewRev.At = now.Add(-5 * time.Minute)
	uNewRev.Topic = "复活话题"

	sp.st.ClosedTopics = map[string]string{
		cleanClosedTopicKey("已归档旧话题"): lastClosedID,
		cleanClosedTopicKey("复活话题"):   uOldRev.ID,
	}

	// 4) An active approval token (secret apv_* MUST NOT leak!) and an open --check todo.
	sp.approvalLoaded = true
	sp.approvalTokens = map[string]*approvalToken{
		"apv_topsecret_do_not_leak": {
			Token:     "apv_topsecret_do_not_leak",
			EntryID:   cOpt.ID,
			Action:    approvalActionFeishuReply,
			Target:    "oc_chat_1",
			Status:    approvalStatusActive,
			CreatedAt: now.Add(-10 * time.Minute),
			ExpiresAt: now.Add(time.Hour),
		},
	}
	cTodo := sp.addEntryLocked("calico", mainThread, "发布前核对 CHANGELOG", "", "")
	cTodo.At = now.Add(-20 * time.Minute)
	cTodo.Topic = "发布清单"
	cTodo.Check = true

	// 5) 20 concurrent workers (blocked, errored, working, idle, recent-ended, stale-ended).
	sp.st.Workers["wk-blocked"] = &Worker{Name: "wk-blocked", Kind: "claude", Status: workerStatusBlocked, Topic: "核心架构决策", Task: "waiting confirmation", CreatedAt: now.Add(-10 * time.Minute)}
	sp.st.Workers["wk-err"] = &Worker{Name: "wk-err", Kind: "codex", Status: workerStatusError, Topic: "发布清单", LastError: "compile failed on pkg/x", CreatedAt: now.Add(-8 * time.Minute)}
	for i := 1; i <= 16; i++ {
		name := fmt.Sprintf("wk-run-%02d", i)
		sp.st.Workers[name] = &Worker{
			Name:      name,
			Kind:      "claude",
			Status:    workerStatusWorking,
			Topic:     "并行研发",
			Task:      strings.Repeat("implementing feature detail ", 6),
			CreatedAt: now.Add(-time.Duration(i) * time.Minute),
		}
	}
	sp.st.Workers["wk-recent-ended"] = &Worker{Name: "wk-recent-ended", Kind: "claude", Status: workerStatusDone, Ended: true, Topic: "并行研发", LastReport: "finished smoke", ReportAt: now.Add(-10 * time.Minute)}
	sp.st.Workers["wk-stale-ended"] = &Worker{Name: "wk-stale-ended", Kind: "claude", Status: workerStatusDone, Ended: true, Topic: "并行研发", LastReport: "ancient run", ReportAt: now.Add(-2 * time.Hour)}
	sp.lastHandoverSession = "sess-adv-1"
	sp.mu.Unlock()

	// Seed an adversarial stale handoff.md contradicting live Hub worker state.
	if err := os.WriteFile(filepath.Join(sp.memDir(), handoffRelPath), []byte("wk-err is still running fine; remember tradeoff X."), 0o600); err != nil {
		t.Fatal(err)
	}
	sp.finalizeHandoffFile(&handover{session: "sess-adv-1"}, now)

	start := sp.sessionStart()

	// A) Closed topic occupies 0 bytes anywhere in sessionStart!
	if strings.Contains(start, "已归档旧话题") || strings.Contains(start, "已关话题闲聊") {
		t.Fatalf("closed topic leaked into sessionStart:\n%s", start)
	}
	// B) Revived topic is preserved!
	if !strings.Contains(start, "复活话题新追问") {
		t.Fatalf("revived topic missing from sessionStart:\n%s", start)
	}
	// C) Layer 2 Hub anchor block strictly <= 3.5 KiB (3584 B), prioritizes blocked/error,
	//    never starves open --opt / approval / --check cards, and never leaks apv_* secret!
	aStart := strings.Index(start, sessionStartAnchorsStartMarker)
	aEnd := strings.Index(start, sessionStartAnchorsEndMarker)
	if aStart < 0 || aEnd <= aStart {
		t.Fatalf("missing Live Hub state anchor block:\n%s", start)
	}
	anchorBlock := start[aStart : aEnd+len(sessionStartAnchorsEndMarker)+1]
	if len(anchorBlock) > sessionStartAnchorsMaxBytes {
		t.Fatalf("Live Hub state anchor block len=%d exceeds hard cap %d:\n%s", len(anchorBlock), sessionStartAnchorsMaxBytes, anchorBlock)
	}
	for _, want := range []string{
		"wk-blocked | blocked",
		"wk-err | error",
		"[opt] " + cOpt.ID,
		"选方案 B / 保留方案 A",
		"[approval] " + cOpt.ID,
		"[todo] " + cTodo.ID,
	} {
		if !strings.Contains(anchorBlock, want) {
			t.Fatalf("anchor block missing %q:\n%s", want, anchorBlock)
		}
	}
	if strings.Contains(anchorBlock, "wk-stale-ended") {
		t.Fatalf("stale ended worker (>30m) leaked into anchors:\n%s", anchorBlock)
	}
	if strings.Contains(start, "apv_topsecret_do_not_leak") {
		t.Fatalf("secret apv_* token leaked into sessionStart:\n%s", start)
	}
	if strings.Index(anchorBlock, "wk-blocked") > strings.Index(anchorBlock, "wk-err") {
		t.Fatalf("blocked worker must sort ahead of error worker:\n%s", anchorBlock)
	}

	// D) Monotonic prefix order: instructions -> notes -> tasks -> Hub anchors -> sliding window -> advisory handoff.
	orderMarkers := []string{
		"/instructions.md ===",
		"/notes/index.md ===",
		"/tasks/index.md ===",
		sessionStartAnchorsStartMarker,
		sessionStartSlidingStartMarker,
		sessionStartHandoffStartMarker,
	}
	prevPos := -1
	for _, m := range orderMarkers {
		pos := strings.Index(start, m)
		if pos <= prevPos {
			t.Fatalf("monotonic order violated at %q (pos=%d prev=%d):\n%s", m, pos, prevPos, start)
		}
		prevPos = pos
	}

	// E) The cold-switch preamble cleaner strips all new blocks while keeping real event batch.
	combined := start + "\n[calico] 1 new event\n\n#t88 · chat:main · chat · from you · 15:01\n  real follow-up question\n"
	if cleaned := cleanColdSwitchUserMessage(combined, nil); !strings.Contains(cleaned, "real follow-up question") ||
		strings.Contains(cleaned, "wk-blocked") || strings.Contains(cleaned, "remember tradeoff X") {
		t.Fatalf("cleanColdSwitchUserMessage leaked new preamble blocks: %q", cleaned)
	}
}

// TestDispatchRouterTickMidTurnHighWatermarkDeferralAndHumanPassthrough verifies Guardrail #4:
//   - Busy router below cap: both immediate background & chat:main deliver mid-turn.
//   - Busy router at high watermark (>= 272K on 1M, below hard red line):
//     defers immediate background & non-main chat triggers, while chat:main human
//     interruptions STILL pass through!
//   - Busy router at hard AutoCompactWindow/window blowup red line:
//     defers even chat:main mid-turn injection until current turn finishes.
func TestDispatchRouterTickMidTurnHighWatermarkDeferralAndHumanPassthrough(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 26, 16, 0, 0, 0, time.UTC)
	_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
		{name: routerName, paneID: "w0:p0", wsID: "w0", kind: "cursor", status: "working", cwd: "/tmp", screen: "working..."},
	})
	sp.nowFn = func() time.Time { return now }
	sp.routerLaunching = false
	sp.st.Settings.RouterKind = "cursor"
	sp.st.Settings.RotatePct = 0 // 1M -> 272K anti-rot cap; hard red line = safeAutoCompactTokens(1M) = 820K

	sid := "cur-midturn-1"
	curDir := filepath.Join(sp.dir, "transcripts", "cursor")
	if err := os.MkdirAll(curDir, 0o700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(curDir, sid+".jsonl")
	writeUsage := func(used, window int, bump time.Duration) {
		t.Helper()
		if err := os.WriteFile(logPath, []byte(fmt.Sprintf(`{"type":"usage","used":%d,"window":%d}`+"\n", used, window)), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := time.Now().Add(bump)
		_ = os.Chtimes(logPath, ts, ts)
	}
	if err := writeACPPaneMeta(curDir, acpPaneMeta{
		PaneID: "w0:p0", SessionID: sid, Path: logPath, Cwd: sp.routerDir(),
	}); err != nil {
		t.Fatal(err)
	}
	liveWorking := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "w0:p0", Kind: "cursor", Status: "working", Ready: true, Session: sid},
	}

	// 1) High watermark (280K / 1M >= 272K cap, well below 820K hard red line):
	//    Immediate background worker & non-main external chat MUST be deferred!
	writeUsage(280000, 1000000, time.Second)
	bgImm := &Trigger{ID: "t-bg", Thread: mainThread, Source: "worker", From: "wk-1", Text: "worker alert", Status: "queued", Immediate: true, Targets: []string{routerName}, At: now}
	extChat := &Trigger{ID: "t-ext", Thread: "feishu:oc_1", Source: "chat", From: "alice", Text: "external ping", Status: "queued", Targets: []string{routerName}, At: now}
	sp.mu.Lock()
	sp.st.Triggers = []*Trigger{bgImm, extChat}
	sp.mu.Unlock()

	sp.dispatchRouterTick(context.Background(), context.Background(), liveWorking, []*Trigger{bgImm, extChat}, false, now)
	if mock.promptCount() != 0 {
		t.Fatalf("high-watermark busy router must defer background/external mid-turn triggers, prompts=%d", mock.promptCount())
	}

	// 2) Same high watermark (280K / 1M, below hard red line):
	//    Direct chat:main human interruption MUST pass through!
	humanMain := &Trigger{ID: "t-human", Thread: mainThread, Source: "chat", From: "you", Text: "stop and pivot", Status: "queued", Targets: []string{routerName}, At: now}
	sp.mu.Lock()
	sp.st.Triggers = []*Trigger{bgImm, humanMain}
	sp.mu.Unlock()

	sp.dispatchRouterTick(context.Background(), context.Background(), liveWorking, []*Trigger{bgImm, humanMain}, false, now)
	if mock.promptCount() != 1 {
		t.Fatalf("chat:main human interruption below hard red line must pass through mid-turn, prompts=%d", mock.promptCount())
	}
	_, delivered := mock.lastPrompt()
	if !strings.Contains(delivered, "stop and pivot") || strings.Contains(delivered, "worker alert") {
		t.Fatalf("mid-turn batch should deliver ONLY chat:main human trigger, got:\n%s", delivered)
	}

	// 3) Hard blowup red line (170K / 200K >= safeAutoCompactTokens(200K)=150K):
	//    Even chat:main mid-turn injection MUST be deferred to prevent direct window blowup!
	writeUsage(170000, 200000, 2*time.Second)
	humanRedLine := &Trigger{ID: "t-human-red", Thread: mainThread, Source: "chat", From: "you", Text: "another ping at red line", Status: "queued", Targets: []string{routerName}, At: now}
	sp.mu.Lock()
	sp.routerPendingAck = nil
	sp.st.Triggers = []*Trigger{humanRedLine}
	sp.mu.Unlock()

	sp.dispatchRouterTick(context.Background(), context.Background(), liveWorking, []*Trigger{humanRedLine}, false, now)
	if mock.promptCount() != 1 {
		t.Fatalf("hard blowup red line must defer even chat:main mid-turn injection, prompts=%d", mock.promptCount())
	}
	if humanRedLine.Status != "queued" {
		t.Fatalf("deferred red-line trigger status = %q, want queued", humanRedLine.Status)
	}
}

// TestManagedClaudeRouterDisableAutoCompactAndPctOverride verifies root-cause fix #6 + P2-2:
//   - router/.claude/settings.json NEVER writes DISABLE_AUTO_COMPACT (so Dream in router/ stays unaffected).
//   - Managed Claude router receives DISABLE_AUTO_COMPACT=1 strictly per-process via
//     its shell's environment (claudeWorkspaceEnv), including overlapped temp names (calico-next-*),
//     while Dream (calico-dream), ordinary workers, remote machines, and non-Claude engines stay untouched.
//   - Explicit plugin/override DISABLE_AUTO_COMPACT and CALICO_ROUTER_ALLOW_AUTO_COMPACT=1 opt out cleanly.
//   - CLAUDE_AUTOCOMPACT_PCT_OVERRIDE is parsed into AutoCompactWindow accurately.
func TestManagedClaudeRouterDisableAutoCompactAndPctOverride(t *testing.T) {
	// 1) writeRouterFiles does NOT write DISABLE_AUTO_COMPACT into router/.claude/settings.json
	//    so calico-dream sharing router/ never inherits it.
	t.Setenv(routerAllowAutoCompactEnv, "")
	sp, _, _ := newPendingTestEnv(t)
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	rawCfg, err := os.ReadFile(filepath.Join(sp.routerDir(), ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(rawCfg, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Env["DISABLE_AUTO_COMPACT"] != "" {
		t.Fatalf("router/.claude/settings.json must NOT leak DISABLE_AUTO_COMPACT to Dream, got env=%+v", parsed.Env)
	}

	// 2) claudeWorkspaceEnv + live startAgent scoping.
	for _, nm := range []string{routerName, routerName + "-next-1"} {
		if got := claudeWorkspaceEnv(context.Background(), "", "claude", nm, nil); got["DISABLE_AUTO_COMPACT"] != "1" {
			t.Fatalf("claudeWorkspaceEnv(local, claude, %q) = %+v, want DISABLE_AUTO_COMPACT=1", nm, got)
		}
	}
	for _, tc := range []struct {
		machine, kind, name string
	}{
		{"", "claude", dreamName},
		{"", "claude", "wk-ordinary"},
		{"remote-box", "claude", routerName},
		{"", "codex", routerName},
	} {
		if got := claudeWorkspaceEnv(context.Background(), tc.machine, tc.kind, tc.name, nil); got["DISABLE_AUTO_COMPACT"] != "" {
			t.Fatalf("claudeWorkspaceEnv(%q,%q,%q) leaked DISABLE_AUTO_COMPACT: %+v", tc.machine, tc.kind, tc.name, got)
		}
	}

	// End-to-end startAgent check: the shell gets DISABLE_AUTO_COMPACT=1
	// for routerName, NOT for dreamName or workers.
	var wsEnvMu sync.Mutex
	wsEnvByLabel := map[string]map[string]string{}
	spStart, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "workspace.create":
			lbl, _ := params["label"].(string)
			env := map[string]string{}
			if raw, ok := params["env"].(map[string]any); ok {
				for k, v := range raw {
					if s, ok := v.(string); ok {
						env[k] = s
					}
				}
			}
			wsEnvMu.Lock()
			wsEnvByLabel[lbl] = env
			wsEnvMu.Unlock()
			id := "w-" + lbl
			return map[string]any{
				"workspace": map[string]any{"workspace_id": id},
				"root_pane": map[string]any{"pane_id": id + ":p1"},
			}, nil, false
		case "agent.start":
			return map[string]any{}, nil, false
		default:
			return map[string]any{}, nil, false
		}
	})
	spStart.s.herdr.local.Agents = []string{"claude"}
	if _, _, err := spStart.s.startAgent(context.Background(), "", "claude", routerName, spStart.routerDir(), "lbl-router", nil); err != nil {
		t.Fatalf("startAgent(router): %v", err)
	}
	if _, _, err := spStart.s.startAgent(context.Background(), "", "claude", dreamName, spStart.routerDir(), "lbl-dream", nil); err != nil {
		t.Fatalf("startAgent(dream): %v", err)
	}
	if _, _, err := spStart.s.startAgent(context.Background(), "", "claude", "wk-1", spStart.dir, "lbl-worker", nil); err != nil {
		t.Fatalf("startAgent(worker): %v", err)
	}
	wsEnvMu.Lock()
	rEnv := wsEnvByLabel["lbl-router"]
	dEnv := wsEnvByLabel["lbl-dream"]
	wEnv := wsEnvByLabel["lbl-worker"]
	wsEnvMu.Unlock()
	if rEnv["DISABLE_AUTO_COMPACT"] != "1" {
		t.Fatalf("router workspace.create env = %+v, want DISABLE_AUTO_COMPACT=1", rEnv)
	}
	if dEnv["DISABLE_AUTO_COMPACT"] != "" {
		t.Fatalf("dream workspace.create env must omit DISABLE_AUTO_COMPACT, got %+v", dEnv)
	}
	if wEnv["DISABLE_AUTO_COMPACT"] != "" {
		t.Fatalf("worker workspace.create env must omit DISABLE_AUTO_COMPACT, got %+v", wEnv)
	}

	// 3) An engine override's own env wins: it goes on the command line, over the shell's.
	explicit := buildCustomCommandLine(EngineLaunchOverride{Command: "claude-custom", DetectAs: "claude",
		Env: map[string]string{"DISABLE_AUTO_COMPACT": "0"}}, "claude", nil, "/home/u")
	if !strings.Contains(explicit, "DISABLE_AUTO_COMPACT=0 ") {
		t.Fatalf("explicit plugin DISABLE_AUTO_COMPACT=0 must be preserved, got %s", explicit)
	}

	// 4) Opt-out env CALICO_ROUTER_ALLOW_AUTO_COMPACT=1 leaves auto-compaction on.
	t.Setenv(routerAllowAutoCompactEnv, "1")
	if got := claudeWorkspaceEnv(context.Background(), "", "claude", routerName, nil); got["DISABLE_AUTO_COMPACT"] != "" {
		t.Fatalf("opt-out env must omit DISABLE_AUTO_COMPACT from workspace env, got %+v", got)
	}

	// 5) CLAUDE_AUTOCOMPACT_PCT_OVERRIDE resolves percentage-based AutoCompactWindow.
	spec := contextWindowFromEnvMap(map[string]string{
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS":  "1000000",
		"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "30",
	})
	if spec.ContextWindow != 1000000 || spec.AutoCompactWindow != 300000 {
		t.Fatalf("contextWindowFromEnvMap with PCT_OVERRIDE = %+v, want {1000000 300000}", spec)
	}
	if safe := safeAutoCompactTokens(spec.AutoCompactWindow); safe != 246000 {
		t.Fatalf("safeAutoCompactTokens(300000) = %d, want 246000", safe)
	}
}

// TestAsyncMemorySnapshotsFIFOAndConcurrentMemoryEditsNoLockCollision verifies
// Guardrail #3: serialized FIFO async git snapshots preserve point-in-time
// commit ordering without colliding with concurrent new-session memory/ edits
// or leaving behind .git/index.lock.
func TestAsyncMemorySnapshotsFIFOAndConcurrentMemoryEditsNoLockCollision(t *testing.T) {
	t.Parallel()
	requireGitForMemoryTest(t)

	sp, _, _ := newPendingTestEnv(t)
	sp.ensureMemory()
	insPath := filepath.Join(sp.memDir(), "instructions.md")
	if err := os.WriteFile(insPath, []byte("# Instructions\n- v1 baseline\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	sp.snapshotMemoryHistoryAsync("handover: pre")
	// Immediately mutate memory/ before async git finishes -> pre snapshot MUST keep v1 only!
	if err := os.WriteFile(insPath, []byte("# Instructions\n- v2 post-handover\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sp.snapshotMemoryHistoryAsync("handover: post")

	// Concurrently write memory/notes while async git commits run (simulating Turn 1 edits).
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := filepath.Join(sp.memDir(), "notes", fmt.Sprintf("turn1-%d.md", i))
			for j := 0; j < 5; j++ {
				_ = os.WriteFile(p, []byte(fmt.Sprintf("# Turn1 %d-%d\n", i, j)), 0o600)
			}
		}()
	}
	wg.Wait()

	// Synchronous Dream snapshot drains async queue first so order stays strictly FIFO.
	if !sp.snapshotMemoryHistory(context.Background(), "dream: pre") {
		t.Fatal("expected dream: pre snapshot to commit Turn-1 note additions")
	}

	gitDir := sp.memoryHistoryDir()
	if _, err := os.Stat(filepath.Join(gitDir, "index.lock")); !os.IsNotExist(err) {
		t.Fatalf("unexpected leftover index.lock: %v", err)
	}
	runGitForMemoryTest(t, gitDir, "", "fsck", "--full")

	subjects := strings.Split(runGitForMemoryTest(t, gitDir, "", "log", "--reverse", "--format=%s"), "\n")
	if len(subjects) != 3 || subjects[0] != "handover: pre" || subjects[1] != "handover: post" || subjects[2] != "dream: pre" {
		t.Fatalf("unexpected async/sync snapshot order: %v", subjects)
	}
	// Verify handover: pre captured frozen v1, NOT v2!
	revs := strings.Split(runGitForMemoryTest(t, gitDir, "", "rev-list", "--reverse", "HEAD"), "\n")
	preIns := runGitForMemoryTest(t, gitDir, "", "show", revs[0]+":instructions.md")
	if !strings.Contains(preIns, "v1 baseline") || strings.Contains(preIns, "v2 post-handover") {
		t.Fatalf("handover: pre did not capture point-in-time v1 state:\n%s", preIns)
	}
}

// TestHandoverTurn1DeliveryConsumesHandoffFileEndToEnd verifies Guardrail #2
// end-to-end across deliverWithLive: failed Turn-1 prompt keeps handoff.md
// intact for retry, while successful Turn-1 delivery deletes handoff.md so it
// is strictly one-shot.
func TestHandoverTurn1DeliveryConsumesHandoffFileEndToEnd(t *testing.T) {
	t.Parallel()

	var failNext atomic.Bool
	failNext.Store(true)
	var promptsMu sync.Mutex
	var prompts []string

	sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "agent.prompt":
			if failNext.Load() {
				return nil, &HerdrError{Code: "agent_blocked", Message: "busy"}, false
			}
			txt, _ := params["text"].(string)
			if txt == "" {
				txt, _ = params["prompt"].(string)
			}
			promptsMu.Lock()
			prompts = append(prompts, txt)
			promptsMu.Unlock()
			return map[string]any{}, nil, false
		default:
			return map[string]any{}, nil, false
		}
	})
	sp.routerDebounceDisabled = true
	herdr.Remember("w1:p1", routerName)
	sp.ensureMemory()

	now := time.Now().UTC()
	handoffPath := filepath.Join(sp.memDir(), handoffRelPath)
	if err := os.WriteFile(handoffPath, []byte("Short-term note: retry path B if A flakes."), 0o600); err != nil {
		t.Fatal(err)
	}
	sp.finalizeHandoffFile(&handover{session: "sess-1"}, now)
	sp.mu.Lock()
	sp.lastHandoverSession = "sess-1"
	sp.routerFresh = true
	trig := sp.ingestLocked("chat", mainThread, "you", "proceed with plan", "", "", "e-go")
	sp.mu.Unlock()

	live := liveAgent{Name: routerName, Pane: "w1:p1", Kind: "fake-cli", Status: "idle", Ready: true}
	// 1) Failed Turn-1 prompt must preserve handoff.md for retry.
	sp.deliverWithLive(context.Background(), routerName, []*Trigger{trig}, &live, false)
	if _, err := os.Stat(handoffPath); err != nil {
		t.Fatalf("failed Turn-1 prompt must keep handoff.md intact for retry, err=%v", err)
	}

	// 2) Successful Turn-1 delivery injects handoff.md AND deletes it immediately.
	failNext.Store(false)
	sp.deliverWithLive(context.Background(), routerName, []*Trigger{trig}, &live, false)
	if _, err := os.Stat(handoffPath); !os.IsNotExist(err) {
		t.Fatalf("successful Turn-1 delivery must clean up handoff.md, stat err=%v", err)
	}
	promptsMu.Lock()
	gotPrompts := append([]string(nil), prompts...)
	promptsMu.Unlock()
	if len(gotPrompts) != 1 || !strings.Contains(gotPrompts[0], "retry path B if A flakes") {
		t.Fatalf("Turn-1 prompt did not carry handoff.md: %+v", gotPrompts)
	}
}

// TestSoftIdlePreRotationRespects1hPromptCacheTTL verifies Guardrail #1 when
// Claude enables a 1h prompt cache TTL: 5m-59m idle must NOT rotate; >=1h does.
func TestSoftIdlePreRotationRespects1hPromptCacheTTL(t *testing.T) {
	t.Setenv("ENABLE_PROMPT_CACHING_1H", "1")
	t.Setenv("DISABLE_PROMPT_CACHING", "")
	t.Setenv("DISABLE_PROMPT_CACHING_1H", "")
	t.Setenv("ENABLE_PROMPT_CACHING_5M", "")

	now := time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC)
	_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
		{name: routerName, paneID: "w0:p0", wsID: "w0", kind: "claude", status: "idle", cwd: "/tmp", screen: "❯ "},
	})
	sp.nowFn = func() time.Time { return now }
	sp.routerLaunching = false
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RotatePct = 0 // 200K * 75% = 150K -> 78% soft = 117K

	sid := "sess-1h-cache"
	writeTestClaudeTranscriptUsage(t, sp.s.home, sp.routerDir(), sid, 1000, 118000, 1000)
	live := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "w0:p0", Kind: "claude", Status: "idle", Session: sid},
	}

	sp.mu.Lock()
	sp.routerLaunchAt = now.Add(-2 * time.Hour)
	sp.routerIdleSince = now.Add(-30 * time.Minute)
	sp.mu.Unlock()

	// 30m idle with 1h cache TTL still warm -> MUST NOT pre-rotate!
	sp.checkHandoverAt(context.Background(), live, false, now)
	if sp.handover != nil || mock.promptCount() != 0 {
		t.Fatalf("30m idle with 1h prompt cache must not pre-rotate: handover=%+v prompts=%d", sp.handover, mock.promptCount())
	}

	// 61m idle (past 1h cache expiry, within 25m post-expiry warm window) -> pre-rotates silently!
	sp.mu.Lock()
	sp.routerIdleSince = now.Add(-61 * time.Minute)
	sp.mu.Unlock()
	sp.checkHandoverAt(context.Background(), live, false, now)
	if sp.handover == nil || !sp.handover.silent || mock.promptCount() != 1 {
		t.Fatalf("61m idle past 1h cache TTL should trigger silent pre-rotation: handover=%+v prompts=%d", sp.handover, mock.promptCount())
	}
}

// TestRouterContextOverflowAutoColdSwitchAndLoopBreaker verifies the safety net
// paired with DISABLE_AUTO_COMPACT=1:
//   - First context_length_exceeded hit skips retries, archives the overflowed
//     session as Unflushed (reason=context_overflow) with 0 LLM flush calls,
//     re-queues the unanswered user trigger, arms sessionStart() cold-switch
//     pickup context, and restarts into a fresh session.
//   - A second hit within the 2m anti-loop cooldown degrades cleanly to the
//     permanent error notice instead of restarting forever.
func TestRouterContextOverflowAutoColdSwitchAndLoopBreaker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	screen := "Reply with `calico reply`.\nAPI Error: 400 invalid_request_error: maximum context length exceeded\n❯ \n"
	_, sp, mock, _ := newQuotaFallbackTestEnv(t, screen)
	t.Cleanup(func() {
		sp.cancelRouterRetry()
		waitRouterLaunchDone(t, sp)
	})

	now := time.Now().UTC().Add(-2 * time.Minute)
	sp.nowFn = func() time.Time { return now }

	sp.mu.Lock()
	uPrev := sp.addEntryLocked("user", mainThread, "超限前的关键决策：保留灰度白名单", "", "")
	uPrev.At = now.Add(-4 * time.Minute)
	cPrev := sp.addEntryLocked("calico", mainThread, "收到，白名单配置已确认。", "", "")
	cPrev.At = now.Add(-3 * time.Minute)
	trig := sp.ingestLocked("chat", mainThread, "you", "继续把刚才的超长日志分析完", "", "", "e-overflow-1")
	trig.Status = "delivered"
	trig.Targets = nil
	sp.routerAskedAt = now.Add(-15 * time.Second)
	sp.routerAskedChat = true
	sp.routerTurnTriggers = []string{trig.ID}
	sp.routerTurnPane = "w1:p1"
	sp.routerTurnSession = "sess-overflow-1"
	sp.mu.Unlock()

	// 1) First hit -> zero-LLM automatic cold-switch rescue!
	sp.routerSettled(ctx, "w1:p1")
	waitRouterLaunchDone(t, sp)

	sp.mu.Lock()
	retries := sp.routerRetries
	retrying := sp.routerRetrying
	rErr := sp.routerErr
	prevPtr := sp.routerPrevUnflushed
	trigStatus := trig.Status
	entries := append([]*Entry(nil), sp.st.Entries...)
	sp.mu.Unlock()

	mock.mu.Lock()
	promptCount := len(mock.prompts)
	mock.mu.Unlock()

	if retries != 0 || retrying || promptCount != 0 {
		t.Fatalf("context overflow cold-switch must do 0 retries and 0 LLM flush prompts: retries=%d retrying=%v prompts=%d", retries, retrying, promptCount)
	}
	if rErr != nil {
		t.Fatalf("expected routerErr cleared after automatic cold-switch rescue, got %+v", rErr)
	}
	if trigStatus != "queued" {
		t.Fatalf("unanswered trigger must be re-queued for fresh session, status=%q", trigStatus)
	}
	if prevPtr == nil || prevPtr.Reason != routerUnflushedReasonContextOverflow {
		t.Fatalf("routerPrevUnflushed = %+v, want reason=%q", prevPtr, routerUnflushedReasonContextOverflow)
	}
	foundNotice := false
	for _, e := range entries {
		if e != nil && e.Tone == "info" && strings.Contains(e.Text, "已自动零整理冷切至新会话") {
			foundNotice = true
			if strings.Contains(e.Text, "400") || strings.Contains(e.Text, "invalid_request_error") {
				t.Fatalf("cold-switch notice leaked raw API text: %q", e.Text)
			}
		}
	}
	if !foundNotice {
		t.Fatalf("expected cold-switch info notice in timeline, got %+v", entries)
	}

	// Verify fresh sessionStart carries context_overflow pickup note + prior conversation.
	start := sp.sessionStart()
	if !strings.Contains(start, "hit the context length limit and cold-switched without a memory handover") {
		t.Fatalf("sessionStart missing context_overflow note:\n%s", start)
	}
	if !strings.Contains(start, "保留灰度白名单") {
		t.Fatalf("sessionStart missing pre-overflow conversation pickup:\n%s", start)
	}

	// 2) Second hit 30s later (inside 2m anti-loop cooldown) -> breaks loop & surfaces error!
	sp.nowFn = func() time.Time { return now.Add(30 * time.Second) }
	sp.mu.Lock()
	sp.routerAskedAt = now.Add(20 * time.Second)
	sp.mu.Unlock()
	sp.routerSettled(ctx, "w1:p1")

	sp.mu.Lock()
	rErr2 := sp.routerErr
	lastEntry := sp.st.Entries[len(sp.st.Entries)-1]
	sp.mu.Unlock()
	if rErr2 == nil || lastEntry == nil || lastEntry.Tone != "error" || !strings.Contains(lastEntry.Text, "上下文超出模型限制") {
		t.Fatalf("second overflow inside 2m cooldown must stop looping and surface permanent error: rErr=%+v entry=%+v", rErr2, lastEntry)
	}
}

// TestOverlappedRouterRestartStrictNameUniquenessNoLeakAndConcurrentRace verifies P0-1:
//   - Under a strict Herdr enforcing unique agent names (returning agent_name_taken
//     when "calico" is still held by the closing workspace), overlapped restart
//     launches with a unique temp name, waits for closeDone, then atomically renames
//     to "calico" with zero agent_name_taken errors and zero leaked workspaces.
//   - A hard agent.start failure cleans up the freshly created workspace (zero leak).
//   - A concurrent RestartRouter during an active routerLaunching waits on its own
//     closeDone (never skipped), preserves the barrier, and chains a follow-up restart.
func TestOverlappedRouterRestartStrictNameUniquenessNoLeakAndConcurrentRace(t *testing.T) {
	t.Parallel()

	t.Run("strict unique name enforcement avoids agent_name_taken and promotes to canonical", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		liveWS := map[string]string{"w-old": "w-old:p1"}
		paneName := map[string]string{"w-old:p1": routerName}
		var startedNames []string
		var renamedTo []string
		closeStarted := make(chan struct{})
		releaseClose := make(chan struct{})
		newStarted := make(chan struct{})
		nextWS := 0

		sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "pane.get":
				pid, _ := params["pane_id"].(string)
				ws := strings.Split(pid, ":")[0]
				return map[string]any{"pane": map[string]any{"pane_id": pid, "workspace_id": ws}}, nil, false
			case "workspace.list":
				mu.Lock()
				var wss []map[string]any
				for ws := range liveWS {
					wss = append(wss, map[string]any{"workspace_id": ws, "label": routerLabel})
				}
				mu.Unlock()
				return map[string]any{"workspaces": wss}, nil, false
			case "workspace.close":
				wsID, _ := params["workspace_id"].(string)
				if wsID == "w-old" {
					select {
					case <-closeStarted:
					default:
						close(closeStarted)
					}
					<-releaseClose
				}
				mu.Lock()
				if pid, ok := liveWS[wsID]; ok {
					delete(paneName, pid)
					delete(liveWS, wsID)
				}
				mu.Unlock()
				return map[string]any{}, nil, false
			case "workspace.create":
				mu.Lock()
				nextWS++
				wsID := fmt.Sprintf("w-new-%d", nextWS)
				pid := wsID + ":p1"
				liveWS[wsID] = pid
				mu.Unlock()
				return map[string]any{
					"workspace": map[string]any{"workspace_id": wsID},
					"root_pane": map[string]any{"pane_id": pid},
				}, nil, false
			case "agent.start":
				pid, _ := params["pane_id"].(string)
				nm, _ := params["name"].(string)
				mu.Lock()
				for otherPID, otherNM := range paneName {
					if otherPID != pid && otherNM == nm {
						mu.Unlock()
						return nil, &HerdrError{Code: "agent_name_taken", Message: "name already taken: " + nm}, false
					}
				}
				paneName[pid] = nm
				startedNames = append(startedNames, nm)
				mu.Unlock()
				select {
				case <-newStarted:
				default:
					close(newStarted)
				}
				return map[string]any{}, nil, false
			case "agent.rename":
				target, _ := params["target"].(string)
				newNM, _ := params["name"].(string)
				mu.Lock()
				for otherPID, otherNM := range paneName {
					if otherPID != target && otherNM == newNM {
						mu.Unlock()
						return nil, &HerdrError{Code: "agent_name_taken", Message: "rename conflict: " + newNM}, false
					}
				}
				paneName[target] = newNM
				renamedTo = append(renamedTo, newNM)
				mu.Unlock()
				return map[string]any{}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})
		t.Cleanup(func() {
			select {
			case <-releaseClose:
			default:
				close(releaseClose)
			}
			waitRouterLaunchDone(t, sp)
		})
		herdr.Remember("w-old:p1", routerName)
		sp.ensureMemory()

		if err := sp.restartRouterOverlapped(context.Background(), "w-old:p1", true); err != nil {
			t.Fatalf("restartRouterOverlapped: %v", err)
		}
		select {
		case <-closeStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("old close did not start")
		}
		// New agent.start succeeds concurrently BEFORE w-old finishes closing!
		select {
		case <-newStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("overlapped agent.start blocked or failed under strict name uniqueness")
		}
		// Release w-old -> promotes temp name to canonical "calico".
		close(releaseClose)
		waitRouterLaunchDone(t, sp)

		sp.mu.Lock()
		rErr := sp.routerErr
		sp.mu.Unlock()
		if rErr != nil {
			t.Fatalf("unexpected routerErr after strict overlapped restart: %+v", rErr)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(startedNames) != 1 || !strings.HasPrefix(startedNames[0], routerName+"-next-") {
			t.Fatalf("expected temp launch name calico-next-*, got %v", startedNames)
		}
		if len(renamedTo) != 1 || renamedTo[0] != routerName {
			t.Fatalf("expected atomic rename to %q, got %v", routerName, renamedTo)
		}
		if len(liveWS) != 1 || paneName["w-new-1:p1"] != routerName {
			t.Fatalf("expected single live canonical router workspace, liveWS=%v paneName=%v", liveWS, paneName)
		}
	})

	t.Run("failed overlapped start cleans up newly created workspace", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		closedWS := map[string]bool{}
		sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "pane.get":
				return map[string]any{"pane": map[string]any{"pane_id": "w-old:p1", "workspace_id": "w-old"}}, nil, false
			case "workspace.list":
				return map[string]any{"workspaces": []map[string]any{{"workspace_id": "w-old", "label": routerLabel}}}, nil, false
			case "workspace.create":
				return map[string]any{
					"workspace": map[string]any{"workspace_id": "w-leaked"},
					"root_pane": map[string]any{"pane_id": "w-leaked:p1"},
				}, nil, false
			case "agent.start":
				return nil, &HerdrError{Code: "invalid_agent_argument", Message: "bad flag"}, false
			case "workspace.close":
				wsID, _ := params["workspace_id"].(string)
				mu.Lock()
				closedWS[wsID] = true
				mu.Unlock()
				return map[string]any{}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})
		t.Cleanup(func() { waitRouterLaunchDone(t, sp) })
		herdr.Remember("w-old:p1", routerName)
		sp.ensureMemory()

		if err := sp.restartRouterOverlapped(context.Background(), "w-old:p1", true); err != nil {
			t.Fatalf("restartRouterOverlapped: %v", err)
		}
		waitRouterLaunchDone(t, sp)

		mu.Lock()
		oldClosed := closedWS["w-old"]
		newClosed := closedWS["w-leaked"]
		mu.Unlock()
		if !oldClosed || !newClosed {
			t.Fatalf("expected both w-old and failed w-leaked closed (zero leak), closed=%v", closedWS)
		}
	})

	t.Run("concurrent RestartRouter during active launch waits on closeDone and chains restart", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		nextWS := 0
		var createdWS []string
		closedWS := map[string]bool{}
		firstLaunchEntered := make(chan struct{})
		releaseFirstLaunch := make(chan struct{})
		secondCloseEntered := make(chan struct{})
		releaseSecondClose := make(chan struct{})
		var firstEnteredOnce sync.Once

		sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "agent.list":
				return map[string]any{"agents": []any{}}, nil, false
			case "pane.get":
				pid, _ := params["pane_id"].(string)
				ws := strings.Split(pid, ":")[0]
				return map[string]any{"pane": map[string]any{"pane_id": pid, "workspace_id": ws}}, nil, false
			case "workspace.list":
				return map[string]any{"workspaces": []any{}}, nil, false
			case "workspace.create":
				mu.Lock()
				nextWS++
				wsID := fmt.Sprintf("w-conc-%d", nextWS)
				createdWS = append(createdWS, wsID)
				mu.Unlock()
				return map[string]any{
					"workspace": map[string]any{"workspace_id": wsID},
					"root_pane": map[string]any{"pane_id": wsID + ":p1"},
				}, nil, false
			case "agent.start":
				pid, _ := params["pane_id"].(string)
				if pid == "w-conc-1:p1" {
					firstEnteredOnce.Do(func() { close(firstLaunchEntered) })
					<-releaseFirstLaunch
				}
				return map[string]any{}, nil, false
			case "workspace.close":
				wsID, _ := params["workspace_id"].(string)
				if wsID == "w-stale-2" {
					select {
					case <-secondCloseEntered:
					default:
						close(secondCloseEntered)
					}
					<-releaseSecondClose
				}
				mu.Lock()
				closedWS[wsID] = true
				mu.Unlock()
				return map[string]any{}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})
		t.Cleanup(func() {
			select {
			case <-releaseFirstLaunch:
			default:
				close(releaseFirstLaunch)
			}
			select {
			case <-releaseSecondClose:
			default:
				close(releaseSecondClose)
			}
			waitRouterLaunchDone(t, sp)
		})
		sp.ensureMemory()
		herdr.Remember("w-stale-2:p1", routerName)

		// Launch #1 starts and blocks inside agent.start.
		sp.ensureRouterOpts(context.Background(), true)
		select {
		case <-firstLaunchEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("first launch did not enter agent.start")
		}

		// Launch #2 arrives concurrently while routerLaunching == true.
		secondReturned := make(chan struct{})
		go func() {
			defer close(secondReturned)
			_ = sp.restartRouterOverlapped(context.Background(), "w-stale-2:p1", true)
		}()
		select {
		case <-secondCloseEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent restart did not start closing w-stale-2")
		}
		// Concurrent restart MUST NOT return before its closeDone completes!
		select {
		case <-secondReturned:
			t.Fatal("concurrent restartRouterOverlapped skipped waiting on closeDone while routerLaunching was active")
		case <-time.After(60 * time.Millisecond):
		}

		// Release second close -> second returns after queueing follow-up restart.
		close(releaseSecondClose)
		select {
		case <-secondReturned:
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent restart did not return after closeDone finished")
		}

		// Release first launch -> chains into the queued follow-up restart (w-conc-2)!
		close(releaseFirstLaunch)
		waitRouterLaunchDone(t, sp)

		mu.Lock()
		nCreated := len(createdWS)
		staleClosed := closedWS["w-stale-2"]
		mu.Unlock()
		if !staleClosed {
			t.Fatal("expected w-stale-2 closed")
		}
		if nCreated < 2 {
			t.Fatalf("expected queued follow-up restart to launch a fresh workspace after launch #1, created=%v", createdWS)
		}
	})
}

// TestClaudeTranscriptTurnDurationIgnoresBackgroundTurnAndToolError verifies P1-1:
//   - system/turn_duration during a Claude background task-notification turn MUST NOT
//     falsely mark the foreground handover turn cleanDone.
//   - system/turn_duration right after a failed tool_result (is_error:true) with no
//     clean recovery MUST NOT falsely mark turnEndClean=true.
//   - system/turn_duration after a clean foreground reply DOES settle cleanly.
func TestClaudeTranscriptTurnDurationIgnoresBackgroundTurnAndToolError(t *testing.T) {
	t.Parallel()

	p := filepath.Join(t.TempDir(), "sess-bg-err.jsonl")
	// 1) Foreground handover starts tool_use, then background task-notification arrives and finishes with turn_duration.
	lines := []string{
		`{"type":"user","timestamp":"2026-12-26T10:00:00Z","message":{"role":"user","content":"[calico] Handover. Save memory."}}`,
		`{"type":"assistant","timestamp":"2026-12-26T10:00:01Z","message":{"id":"m1","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu1","name":"Edit","input":{"file_path":"memory/instructions.md"}}]}}`,
		`{"type":"user","timestamp":"2026-12-26T10:00:02Z","isMeta":true,"message":{"role":"user","content":"<task-notification>bg done</task-notification>"}}`,
		`{"type":"assistant","timestamp":"2026-12-26T10:00:03Z","message":{"id":"m-bg","stop_reason":"end_turn","content":[{"type":"text","text":"bg ack"}]}}`,
		`{"type":"system","subtype":"turn_duration","timestamp":"2026-12-26T10:00:03Z","durationMs":1200}`,
	}
	writeClaudeRouterLogLines(t, p, lines)
	tr := newTranscript(p, "claude")
	tr.openTail()
	if tr.turnEndClean {
		t.Fatal("backgroundTurn end_turn/turn_duration must NOT mark foreground handover turnEndClean=true")
	}

	// 2) New foreground turn where tool_result returns is_error:true followed directly by turn_duration.
	p2 := filepath.Join(t.TempDir(), "sess-tool-err.jsonl")
	lines2 := []string{
		`{"type":"user","timestamp":"2026-12-26T10:01:00Z","message":{"role":"user","content":"[calico] Handover. Save memory."}}`,
		`{"type":"assistant","timestamp":"2026-12-26T10:01:01Z","message":{"id":"m1","stop_reason":"tool_use","content":[{"type":"tool_use","id":"tu1","name":"Write","input":{"file_path":"memory/handoff.md"}}]}}`,
		`{"type":"user","timestamp":"2026-12-26T10:01:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","is_error":true,"content":"permission denied"}]}}`,
		`{"type":"system","subtype":"turn_duration","timestamp":"2026-12-26T10:01:03Z","durationMs":2000}`,
	}
	writeClaudeRouterLogLines(t, p2, lines2)
	tr2 := newTranscript(p2, "claude")
	tr2.openTail()
	if tr2.turnEndClean {
		t.Fatal("turn_duration immediately after failed tool_result must NOT mark turnEndClean=true")
	}

	// 3) After Claude recovers with a clean assistant text and turn_duration, turnEndClean becomes true.
	lines2 = append(lines2,
		`{"type":"assistant","timestamp":"2026-12-26T10:01:04Z","message":{"id":"m2","content":[{"type":"text","text":"Saved memory cleanly."}]}}`,
		`{"type":"system","subtype":"turn_duration","timestamp":"2026-12-26T10:01:05Z","durationMs":4000}`,
	)
	writeClaudeRouterLogLines(t, p2, lines2)
	tr2.update()
	if !tr2.turnEndClean || tr2.turnEndUserCount != tr2.userCount {
		t.Fatalf("expected clean turn_duration after recovery to set turnEndClean=true, got clean=%v endCnt=%d userCnt=%d", tr2.turnEndClean, tr2.turnEndUserCount, tr2.userCount)
	}
}

// TestHandoffFailClosedPersistenceHeadReadAndRemoveFailureIdempotency verifies P1-2:
//   - Oversized >20 KiB handoff.md preserves leading metadata header via head-read.
//   - Unstamped files and WrittenAt.IsZero() are strictly fail-closed (rejected).
//   - last_handover_session persists in SQLite KV across Hub restart so session_id
//     validation cannot be bypassed after a restart.
//   - When os.Remove fails (e.g. read-only memory/ dir), consumeHandoffFile persists
//     Consumed:true in place and clears SQLite KV so re-injection is impossible.
func TestHandoffFailClosedPersistenceHeadReadAndRemoveFailureIdempotency(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	now := time.Date(2026, 12, 26, 16, 0, 0, 0, time.UTC)

	srv1 := &Server{home: dir}
	sp1, err := newSuper(srv1, dir)
	if err != nil {
		t.Fatalf("newSuper 1: %v", err)
	}
	t.Cleanup(func() {
		sp1.waitMemorySnapshots(context.Background())
		if sp1.db != nil {
			_ = sp1.db.Close()
		}
	})
	sp1.nowFn = func() time.Time { return now }
	sp1.ensureMemory()

	handoffPath := filepath.Join(sp1.memDir(), handoffRelPath)

	// 1) Unstamped file -> fail-closed!
	if err := os.WriteFile(handoffPath, []byte("manual forged note without header"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := sp1.readValidatedHandoff(sp1.memDir(), "sess-1", now); got != "" {
		t.Fatalf("unstamped handoff.md must be rejected (fail-closed), got:\n%s", got)
	}

	// 2) Stamped file with zero WrittenAt -> fail-closed (never bypasses 2h TTL)!
	zeroTsContent := handoffMetaLinePrefix + ` {"session_id":"sess-1"} ` + handoffMetaLineSuffix + "\nzero timestamp body\n"
	if err := os.WriteFile(handoffPath, []byte(zeroTsContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := sp1.readValidatedHandoff(sp1.memDir(), "sess-1", now); got != "" {
		t.Fatalf("WrittenAt.IsZero() handoff.md must be rejected (fail-closed), got:\n%s", got)
	}

	// 3) Oversized (>20 KiB) stamped file -> readBoundedHeadFile still sees leading meta header!
	oversized := handoffMetaLinePrefix + fmt.Sprintf(` {"session_id":"sess-1","written_at":%q} `, now.Format(time.RFC3339)) + handoffMetaLineSuffix +
		"\nHEAD-MARKER-OK\n" + strings.Repeat("padding line for >20KiB test\n", 900)
	if err := os.WriteFile(handoffPath, []byte(oversized), 0o600); err != nil {
		t.Fatal(err)
	}
	gotHead := sp1.readValidatedHandoff(sp1.memDir(), "sess-1", now)
	if !strings.Contains(gotHead, "HEAD-MARKER-OK") || !strings.Contains(gotHead, "session_id=sess-1") {
		t.Fatalf("oversized handoff.md must preserve head metadata via head read, got:\n%s", gotHead)
	}
	// Empty expectedPrevSession -> fail-closed!
	if got := sp1.readValidatedHandoff(sp1.memDir(), "", now); got != "" {
		t.Fatalf("empty expectedPrevSession must be rejected (fail-closed), got:\n%s", got)
	}

	// 4) Persist last_handover_session across Hub restart via SQLite KV.
	if err := os.WriteFile(handoffPath, []byte("survives hub restart for matching session"), 0o600); err != nil {
		t.Fatal(err)
	}
	sp1.finalizeHandoffFile(&handover{session: "sess-persisted"}, now)
	sp1.mu.Lock()
	sp1.setLastHandoverSessionLocked("sess-persisted")
	sp1.mu.Unlock()
	sp1.flush()
	_ = sp1.db.Close()
	sp1.db = nil

	srv2 := &Server{home: dir}
	sp2, err := newSuper(srv2, dir)
	if err != nil {
		t.Fatalf("newSuper 2: %v", err)
	}
	t.Cleanup(func() {
		sp2.waitMemorySnapshots(context.Background())
		if sp2.db != nil {
			_ = sp2.db.Close()
		}
	})
	sp2.nowFn = func() time.Time { return now.Add(time.Minute) }

	// Matching persisted session passes after Hub restart.
	if start := sp2.sessionStart(); !strings.Contains(start, "survives hub restart for matching session") {
		t.Fatalf("Hub restart lost persisted last_handover_session, sessionStart:\n%s", start)
	}
	// Forged mismatched session_id on disk is rejected after Hub restart!
	forged := handoffMetaLinePrefix + fmt.Sprintf(` {"session_id":"sess-forged","written_at":%q} `, now.Format(time.RFC3339)) + handoffMetaLineSuffix + "\nforged body\n"
	if err := os.WriteFile(handoffPath, []byte(forged), 0o600); err != nil {
		t.Fatal(err)
	}
	if start := sp2.sessionStart(); strings.Contains(start, "forged body") {
		t.Fatalf("mismatched session_id must be rejected after Hub restart:\n%s", start)
	}

	// 5) os.Remove failure (read-only memory/ dir with writable handoff.md) persists Consumed:true in place.
	validAgain := handoffMetaLinePrefix + fmt.Sprintf(` {"session_id":"sess-persisted","written_at":%q} `, now.Format(time.RFC3339)) + handoffMetaLineSuffix + "\none-shot body\n"
	if err := os.WriteFile(handoffPath, []byte(validAgain), 0o600); err != nil {
		t.Fatal(err)
	}
	memDir := sp2.memDir()
	if os.Geteuid() != 0 {
		if err := os.Chmod(memDir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(memDir, 0o700) })

		sp2.consumeHandoffFile()
		rawAfter, err := os.ReadFile(handoffPath)
		if err != nil {
			t.Fatalf("expected file to still exist in 0500 dir, err=%v", err)
		}
		metaAfter, hasMetaAfter, _ := parseHandoffFile(rawAfter)
		if !hasMetaAfter || !metaAfter.Consumed {
			t.Fatalf("expected Consumed:true persisted when os.Remove failed, raw=%q", string(rawAfter))
		}
		// Even if expectedPrevSession is passed directly, Consumed:true blocks re-injection!
		if got := sp2.readValidatedHandoff(memDir, "sess-persisted", now.Add(2*time.Minute)); got != "" {
			t.Fatalf("consumed handoff.md must never be re-injected, got:\n%s", got)
		}
		_ = os.Chmod(memDir, 0o700)
	}
}

// TestSessionStartHasLiveConvOmitsMessagesMDInstruction verifies P1-3:
// when hasLiveConv=true (filtered sliding window is inlined), sessionStart()
// removes messages.md from the upfront "then read ..." instruction so Turn 1
// never wastes a Read tool call reloading unfiltered ClosedTopics from messages.md.
func TestSessionStartHasLiveConvOmitsMessagesMDInstruction(t *testing.T) {
	t.Parallel()

	sp, _, _ := newPendingTestEnv(t)
	sp.ensureMemory()
	now := time.Date(2026, 12, 26, 16, 30, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	// 1) Empty Hub (hasLiveConv=false) still tells router to read messages.md.
	emptyStart := sp.sessionStart()
	firstLineEmpty, _, _ := strings.Cut(emptyStart, "\n")
	if !strings.Contains(firstLineEmpty, "/messages.md") {
		t.Fatalf("empty Hub sessionStart should retain messages.md fallback:\n%s", firstLineEmpty)
	}

	// 2) Live conversation exists (hasLiveConv=true) -> opening line MUST omit messages.md!
	sp.mu.Lock()
	e := sp.addEntryLocked("user", mainThread, "继续推进测试验证", "", "")
	e.At = now.Add(-time.Minute)
	sp.mu.Unlock()
	liveStart := sp.sessionStart()
	firstLineLive, _, _ := strings.Cut(liveStart, "\n")
	if strings.Contains(firstLineLive, "messages.md") {
		t.Fatalf("hasLiveConv=true sessionStart must NOT instruct Turn 1 to read messages.md:\n%s", firstLineLive)
	}
	if !strings.Contains(liveStart, sessionStartSlidingStartMarker) || !strings.Contains(liveStart, "继续推进测试验证") {
		t.Fatalf("hasLiveConv=true sessionStart missing live sliding window:\n%s", liveStart)
	}
}

// TestClaudeAutoCompactPctOverrideDecoupledFromMaxContext verifies P1-4:
// CLAUDE_AUTOCOMPACT_PCT_OVERRIDE works independently of same-layer
// CLAUDE_CODE_MAX_CONTEXT_TOKENS on default 200K, [1m], and cross-layer configs.
func TestClaudeAutoCompactPctOverrideDecoupledFromMaxContext(t *testing.T) {
	t.Setenv("ANTHROPIC_MODEL", "")
	t.Setenv("CLAUDE_CODE_MAX_CONTEXT_TOKENS", "")
	t.Setenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW", "")
	t.Setenv("CLAUDE_AUTOCOMPACT_PCT_OVERRIDE", "")

	// 1) Default 200K Claude model + ~/.claude/settings.json PCT_OVERRIDE=30 -> 60K.
	home1 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home1, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home1, ".claude", "settings.json"), []byte(`{"env":{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE":"30"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	srv1 := &Server{home: home1}
	spec200k := srv1.claudeWindowSpec(nil)
	if spec200k.ContextWindow != 200000 || spec200k.AutoCompactWindow != 60000 {
		t.Fatalf("default 200K + PCT_OVERRIDE=30 got %+v, want {200000 60000}", spec200k)
	}

	// 2) [1m] Claude model + PCT_OVERRIDE=30 -> 300K.
	spec1m := srv1.claudeWindowSpec([]string{"--model", "claude-sonnet-4-6[1m]"})
	if spec1m.ContextWindow != 1000000 || spec1m.AutoCompactWindow != 300000 {
		t.Fatalf("[1m] + PCT_OVERRIDE=30 got %+v, want {1000000 300000}", spec1m)
	}

	// 3) Cross-layer: --settings sets PCT_OVERRIDE=40 while ~/.claude/settings.json sets MAX_CONTEXT=1000000.
	home2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home2, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home2, ".claude", "settings.json"), []byte(`{"env":{"CLAUDE_CODE_MAX_CONTEXT_TOKENS":"1000000","CLAUDE_AUTOCOMPACT_PCT_OVERRIDE":"30"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	srv2 := &Server{home: home2}
	// Higher-precedence --settings PCT_OVERRIDE=40 overrides settings.json PCT_OVERRIDE=30!
	specCross := srv2.claudeWindowSpec([]string{"--settings", `{"env":{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE":"40"}}`})
	if specCross.ContextWindow != 1000000 || specCross.AutoCompactWindow != 400000 {
		t.Fatalf("cross-layer --settings PCT_OVERRIDE=40 over settings.json 1M/30%% got %+v, want {1000000 400000}", specCross)
	}

	// 4) Reverse cross-layer: --settings sets MAX_CONTEXT=1000000, ~/.claude/settings.json sets PCT_OVERRIDE=35.
	home3 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home3, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home3, ".claude", "settings.json"), []byte(`{"env":{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE":"35"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	srv3 := &Server{home: home3}
	specRev := srv3.claudeWindowSpec([]string{"--settings", `{"env":{"CLAUDE_CODE_MAX_CONTEXT_TOKENS":"1000000"}}`})
	if specRev.ContextWindow != 1000000 || specRev.AutoCompactWindow != 350000 {
		t.Fatalf("reverse cross-layer --settings 1M + settings.json PCT_OVERRIDE=35 got %+v, want {1000000 350000}", specRev)
	}
}

// TestRouterContextOverflowUnderscoreAndPartialReplyNoRequeue verifies P2-1:
//   - Underscore form "context_length_exceeded" matches routerPermanentErrRe & routerContextErrRe.
//   - When a turn partially answered trigger #1 before overflowing on trigger #2,
//     cold-switch ONLY re-queues unanswered trigger #2 and never re-queues trigger #1.
func TestRouterContextOverflowUnderscoreAndPartialReplyNoRequeue(t *testing.T) {
	t.Parallel()

	if classifyRouterTurnError("API Error: 400 context_length_exceeded") != routerErrPermanent {
		t.Fatal("context_length_exceeded (underscores) must classify as routerErrPermanent")
	}
	if !routerContextErrRe.MatchString("API Error: 400 context_length_exceeded") {
		t.Fatal("routerContextErrRe must match context_length_exceeded with underscores")
	}

	screen := "Reply with `calico reply`.\nAPI Error: 400 context_length_exceeded\n❯ \n"
	_, sp, _, _ := newQuotaFallbackTestEnv(t, screen)
	t.Cleanup(func() {
		sp.cancelRouterRetry()
		waitRouterLaunchDone(t, sp)
	})

	now := time.Now().UTC().Add(-2 * time.Minute)
	sp.nowFn = func() time.Time { return now }

	sp.mu.Lock()
	u1 := sp.addEntryLocked("user", mainThread, "第一条问题（已回复）", "", "")
	u1.At = now.Add(-20 * time.Second)
	u2 := sp.addEntryLocked("user", mainThread, "第二条问题（超限未回复）", "", "")
	u2.At = now.Add(-18 * time.Second)
	t1 := sp.ingestLocked("chat", mainThread, "you", u1.Text, "", "", u1.ID)
	t1.Status = "delivered"
	t1.Targets = nil
	t2 := sp.ingestLocked("chat", mainThread, "you", u2.Text, "", "", u2.ID)
	t2.Status = "delivered"
	t2.Targets = nil
	asked := now.Add(-15 * time.Second)
	deliverAfter := map[string]int64{t1.ID: idNum(u2.ID), t2.ID: idNum(u2.ID)}
	// Calico replied specifically to u1 (--reply-to u1.ID), leaving u2 unanswered.
	r1 := sp.addEntryLocked("calico", mainThread, "第一条已经处理完成。", "", "")
	r1.Re = &Quote{Entry: u1.ID}
	r1.At = now.Add(-10 * time.Second)
	sp.routerAskedAt = asked
	sp.routerAskedChat = true
	sp.routerTurnTriggers = []string{t1.ID, t2.ID}
	sp.routerTurnDeliverAfter = deliverAfter
	sp.routerTurnPane = "w1:p1"
	sp.routerTurnSession = "sess-partial-overflow"
	sp.mu.Unlock()

	sp.routerSettled(context.Background(), "w1:p1")
	waitRouterLaunchDone(t, sp)

	sp.mu.Lock()
	s1, s2 := t1.Status, t2.Status
	sp.mu.Unlock()
	if s1 == "queued" {
		t.Fatalf("already-answered trigger t1 must NOT be re-queued on partial-reply context overflow, status=%q", s1)
	}
	if s2 != "queued" {
		t.Fatalf("unanswered trigger t2 must be re-queued on partial-reply context overflow, status=%q", s2)
	}
}

// TestClosedTopicsFilterEndedWorkersAndCheckTodosAndSoftCacheTTL verifies P2-3:
//   - Ended workers and --check todos on closed topics are filtered out of Layer 2 anchors.
//   - Non-Claude engines honor u.CacheTTL (e.g. 1h), and Claude honors max(u.CacheTTL, envTTL)
//     without else-if shadowing envTTL when u.CacheTTL is 5m.
func TestClosedTopicsFilterEndedWorkersAndCheckTodosAndSoftCacheTTL(t *testing.T) {
	// 1) ClosedTopics filtering on ended workers and --check todos.
	sp, _, _ := newPendingTestEnv(t)
	sp.ensureMemory()
	now := time.Date(2026, 12, 26, 17, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	sp.mu.Lock()
	uClosed := sp.addEntryLocked("user", mainThread, "收尾旧专题", "", "")
	uClosed.At = now.Add(-20 * time.Minute)
	uClosed.Topic = "已关闭专题"
	cTodoClosed := sp.addEntryLocked("calico", mainThread, "旧专题已关的待办", "", "")
	cTodoClosed.At = now.Add(-19 * time.Minute)
	cTodoClosed.Topic = "已关闭专题"
	cTodoClosed.Check = true

	cTodoOpen := sp.addEntryLocked("calico", mainThread, "活跃专题待办", "", "")
	cTodoOpen.At = now.Add(-10 * time.Minute)
	cTodoOpen.Topic = "活跃专题"
	cTodoOpen.Check = true

	sp.st.ClosedTopics = map[string]string{
		cleanClosedTopicKey("已关闭专题"): cTodoClosed.ID,
	}
	sp.st.Workers["wk-ended-closed"] = &Worker{
		Name: "wk-ended-closed", Kind: "claude", Status: workerStatusDone, Ended: true,
		Topic: "已关闭专题", LastReport: "closed report", ReportAt: now.Add(-5 * time.Minute),
	}
	sp.st.Workers["wk-ended-open"] = &Worker{
		Name: "wk-ended-open", Kind: "claude", Status: workerStatusDone, Ended: true,
		Topic: "活跃专题", LastReport: "open report", ReportAt: now.Add(-5 * time.Minute),
	}
	anchors := sp.buildSessionStartAnchorsLocked(now)
	sp.mu.Unlock()

	if strings.Contains(anchors, "wk-ended-closed") || strings.Contains(anchors, "旧专题已关的待办") {
		t.Fatalf("closed-topic ended worker or --check todo leaked into anchors:\n%s", anchors)
	}
	if !strings.Contains(anchors, "wk-ended-open") || !strings.Contains(anchors, "活跃专题待办") {
		t.Fatalf("active-topic ended worker or --check todo missing from anchors:\n%s", anchors)
	}

	// 2) Claude with u.CacheTTL=5m (from ephemeral_5m_input_tokens) AND ENABLE_PROMPT_CACHING_1H=1 (envTTL=1h):
	//    must take max(5m, 1h) = 1h (not let u.CacheTTL=5m shadow envTTL via else-if).
	t.Setenv("ENABLE_PROMPT_CACHING_1H", "1")
	t.Setenv("DISABLE_PROMPT_CACHING", "")
	t.Setenv("DISABLE_PROMPT_CACHING_1H", "")
	t.Setenv("ENABLE_PROMPT_CACHING_5M", "")

	_, spC, mockC := newWorkerErrTestEnv(t, []workerErrMockPane{
		{name: routerName, paneID: "w0:p0", wsID: "w0", kind: "claude", status: "idle", cwd: "/tmp", screen: "❯ "},
	})
	spC.nowFn = func() time.Time { return now }
	spC.routerLaunching = false
	spC.st.Settings.RouterKind = "claude"
	spC.st.Settings.RotatePct = 0
	sid := "sess-5m-plus-1h-env"
	logDir := filepath.Join(spC.s.home, ".claude", "projects", claudeProjectSlug(spC.routerDir()))
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Transcript explicitly reports 5m cache_creation -> u.CacheTTL = 5m, while env sets 1h.
	line5m := `{"type":"assistant","timestamp":"2026-12-26T16:59:00Z","message":{"id":"m1","usage":{"input_tokens":1000,"cache_read_input_tokens":118000,"cache_creation_input_tokens":1000,"cache_creation":{"ephemeral_5m_input_tokens":1000}},"content":[{"type":"text","text":"ok"}]}}`
	if err := os.WriteFile(filepath.Join(logDir, sid+".jsonl"), []byte(line5m+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	liveC := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "w0:p0", Kind: "claude", Status: "idle", Session: sid},
	}
	spC.mu.Lock()
	spC.routerLaunchAt = now.Add(-2 * time.Hour)
	spC.routerIdleSince = now.Add(-30 * time.Minute)
	spC.mu.Unlock()
	spC.checkHandoverAt(context.Background(), liveC, false, now)
	if spC.handover != nil || mockC.promptCount() != 0 {
		t.Fatalf("Claude u.CacheTTL=5m must NOT shadow envTTL=1h at 30m idle: handover=%+v prompts=%d", spC.handover, mockC.promptCount())
	}
}

// TestSuperRunShutdownDrainsAsyncMemorySnapshots verifies P2-4:
// Super.Run shutdown waits for queued async memory snapshots before returning.
func TestSuperRunShutdownDrainsAsyncMemorySnapshots(t *testing.T) {
	t.Parallel()
	requireGitForMemoryTest(t)

	sp, _, _ := newPendingTestEnv(t)
	sp.ensureMemory()
	if err := os.WriteFile(filepath.Join(sp.memDir(), "instructions.md"), []byte("# Instructions\n- shutdown drain test\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		sp.Run(ctx)
	}()

	// Wait briefly until Run loop has started, enqueue an async snapshot, and cancel immediately.
	deadline := time.Now().Add(2 * time.Second)
	for !sp.liveLoopRunning.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	sp.snapshotMemoryHistoryAsync("shutdown-drain: post")
	cancel()

	select {
	case <-runDone:
	case <-time.After(10 * time.Second):
		t.Fatal("Super.Run did not shut down in time")
	}

	gitDir := sp.memoryHistoryDir()
	if _, err := os.Stat(filepath.Join(gitDir, "index.lock")); !os.IsNotExist(err) {
		t.Fatalf("unexpected leftover index.lock after shutdown: %v", err)
	}
	subj := runGitForMemoryTest(t, gitDir, "", "log", "-1", "--format=%s")
	if subj != "shutdown-drain: post" {
		t.Fatalf("expected async memory snapshot drained on Super.Run shutdown, latest commit = %q", subj)
	}
}

// TestOverlappedRouterRenamePreservesPaneBindingsAndTranscriptClaims verifies R2-P1-1:
//   - renameLaunchedRouterToCanonical syncs observedNames to routerName so the
//     first tick's recordLiveSessionIDs -> observePaneName never misclassifies
//     the calico-next-<n> -> calico promotion as a reused pane.
//   - Even if observePaneName races ahead of renameLaunchedRouterToCanonical's
//     local map update, transitioning between managed router names skips
//     markStarted(), preserving paneSessions (--session-id), paneKinds,
//     customCommandPanes, and transcript claims without polluting excludedSessions.
//   - Genuine pane reuse by a different agent name (e.g. a worker) still runs
//     markStarted() and retires the prior session claim.
func TestOverlappedRouterRenamePreservesPaneBindingsAndTranscriptClaims(t *testing.T) {
	t.Parallel()

	seedPane := func(t *testing.T, sp *Super, paneID, tempName, sessID string) string {
		t.Helper()
		home := sp.s.home
		routerDir := sp.routerDir()
		logPath := filepath.Join(home, ".claude", "projects", claudeProjectSlug(routerDir), sessID+".jsonl")
		writeClaudeRouterLogLines(t, logPath, []string{
			`{"type":"user","timestamp":"2026-12-26T10:00:00Z","message":{"role":"user","content":"hello"}}`,
		})
		sp.s.herdr.Remember(paneID, tempName)
		gotSess := sp.s.preparePaneLaunch(context.Background(), "", "claude", paneID, tempName, routerDir, "", []string{"--session-id", sessID})
		if gotSess != sessID {
			t.Fatalf("preparePaneLaunch explicitSess = %q, want %q", gotSess, sessID)
		}
		sp.s.markCustomCommandPane(paneID)
		return logPath
	}

	assertPreserved := func(t *testing.T, s *Server, paneID, sessID, logPath, wantObserved string) {
		t.Helper()
		if got := s.boundSessionFor("claude", paneID); got != sessID {
			t.Fatalf("paneSessions wiped for %s: got %q, want %q", paneID, got, sessID)
		}
		s.startMu.Lock()
		gotKind := s.paneKinds[paneID]
		gotObs := s.observedNames[paneID]
		excluded := s.excludedSessions[sessionExcludeKey("claude", sessID)]
		s.startMu.Unlock()
		if gotKind != "claude" {
			t.Fatalf("paneKinds wiped for %s: got %q, want claude", paneID, gotKind)
		}
		if gotObs != wantObserved {
			t.Fatalf("observedNames[%s] = %q, want %q", paneID, gotObs, wantObserved)
		}
		if !s.isCustomCommandPane(paneID) {
			t.Fatalf("customCommandPanes wiped for %s", paneID)
		}
		if excluded {
			t.Fatalf("active router session %s polluted into excludedSessions", sessID)
		}
		claimed.Lock()
		owner := claimed.m[logPath]
		claimed.Unlock()
		if owner != paneID {
			t.Fatalf("transcript claim for %s = %q, want %q", logPath, owner, paneID)
		}
	}

	t.Run("rename updates observedNames and first tick recordLiveSessionIDs preserves all pane bindings", func(t *testing.T) {
		t.Parallel()
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			return map[string]any{}, nil, false
		})
		sp.s.home = t.TempDir()
		sp.dir = sp.s.home
		sp.ensureMemory()

		const paneID = "w-r2-1:p1"
		const sessID = "11111111-2222-4333-8444-555555555551"
		logPath := seedPane(t, sp, paneID, routerName+"-next-1", sessID)

		if err := sp.renameLaunchedRouterToCanonical(context.Background(), paneID, "w-r2-1", routerName+"-next-1"); err != nil {
			t.Fatalf("renameLaunchedRouterToCanonical: %v", err)
		}
		// Simulate first tickRouter calling recordLiveSessionIDs with canonical name "calico".
		canonName := routerName
		claudeKind := "claude"
		sp.s.recordLiveSessionIDs([]Agent{{
			PaneID:      paneID,
			WorkspaceID: "w-r2-1",
			Name:        &canonName,
			Agent:       &claudeKind,
			AgentStatus: "idle",
		}}, true)

		assertPreserved(t, sp.s, paneID, sessID, logPath, routerName)
	})

	t.Run("observePaneName race before rename local update still skips reused reset for managed router promotion", func(t *testing.T) {
		t.Parallel()
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			return map[string]any{}, nil, false
		})
		sp.s.home = t.TempDir()
		sp.dir = sp.s.home
		sp.ensureMemory()

		const paneID = "w-r2-2:p1"
		const sessID = "11111111-2222-4333-8444-555555555552"
		logPath := seedPane(t, sp, paneID, routerName+"-next-7", sessID)

		// Do NOT call renameLaunchedRouterToCanonical: directly simulate a tick
		// observing "calico" while observedNames/herdr still say "calico-next-7".
		sp.s.observePaneName(paneID, routerName)
		assertPreserved(t, sp.s, paneID, sessID, logPath, routerName)

		// Negative control: a genuinely different agent name reusing the same pane
		// MUST still trigger markStarted() and retire the old session claim.
		sp.s.observePaneName(paneID, "wk-different")
		if got := sp.s.boundSessionFor("claude", paneID); got != "" {
			t.Fatalf("expected non-router pane reuse to clear paneSessions, got %q", got)
		}
		sp.s.startMu.Lock()
		excluded := sp.s.excludedSessions[sessionExcludeKey("claude", sessID)]
		sp.s.startMu.Unlock()
		if !excluded {
			t.Fatalf("expected non-router pane reuse to exclude prior session %s", sessID)
		}
	})
}

// TestStandaloneACPHandoverSettlesAt5sAndProtectsRunningTool verifies R2-P1-2:
//   - Standalone ACP plugin routers use trFormat="acp", and acp_bridge.go does
//     not emit "turn_end"/"result" JSONL lines.
//   - While an ACP tool call is still running (hasRunningTool=true), wait>5s
//     MUST NOT kill the handing-over router (even at 15s/45s).
//   - Once all ACP tools complete cleanly without any turn_end/result line,
//     handover settles promptly at wait>5s instead of hanging until the 5m ceiling.
func TestStandaloneACPHandoverSettlesAt5sAndProtectsRunningTool(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	now := time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC)

	var closedMu sync.Mutex
	var closedWS []string
	var startedCount atomic.Int32

	sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "pane.get":
			paneID, _ := params["pane_id"].(string)
			return map[string]any{"pane": map[string]any{"pane_id": paneID, "workspace_id": "w-acp-old"}}, nil, false
		case "workspace.list":
			return map[string]any{"workspaces": []map[string]any{{"workspace_id": "w-acp-old", "label": routerLabel}}}, nil, false
		case "workspace.close":
			wsID, _ := params["workspace_id"].(string)
			closedMu.Lock()
			closedWS = append(closedWS, wsID)
			closedMu.Unlock()
			return map[string]any{}, nil, false
		case "workspace.create":
			return map[string]any{
				"workspace": map[string]any{"workspace_id": "w-acp-new"},
				"root_pane": map[string]any{"pane_id": "w-acp-new:p1"},
			}, nil, false
		case "agent.start":
			startedCount.Add(1)
			return map[string]any{}, nil, false
		default:
			return map[string]any{}, nil, false
		}
	})
	t.Cleanup(func() { waitRouterLaunchDone(t, sp) })
	sp.dir = home
	sp.s.dataDir = home
	sp.s.home = home
	sp.st.Settings.RouterKind = "demo-acp"
	sp.nowFn = func() time.Time { return now }
	herdr.Remember("w-acp-old:p1", routerName)
	sp.ensureMemory()

	const sessID = "sess-acp-handover-1"
	logPath := filepath.Join(sp.s.bridgeTranscriptDir("demo-acp"), sessID+".jsonl")
	preUser := fmt.Sprintf(`{"type":"user","text":"prior turn","ts":%d}`, now.Add(-time.Minute).UnixMilli())
	preReply := fmt.Sprintf(`{"type":"assistant","id":"m0","text":"prior reply","ts":%d}`, now.Add(-55*time.Second).UnixMilli())
	hoUser := fmt.Sprintf(`{"type":"user","text":"[calico] Handover. Context is 80%% full.","ts":%d}`, now.Add(time.Second).UnixMilli())
	hoToolRunning := fmt.Sprintf(`{"type":"tool","id":"tc1","title":"Write","status":"in_progress","ts":%d}`, now.Add(2*time.Second).UnixMilli())
	writeClaudeRouterLogLines(t, logPath, []string{preUser, preReply, hoUser, hoToolRunning})

	// Confirm findTranscript resolves demo-acp to format="acp".
	gotPath, gotFmt := sp.s.findTranscript("demo-acp", "id", sessID, "w-acp-old:p1", sp.routerDir())
	if gotPath != logPath || gotFmt != "acp" {
		t.Fatalf("findTranscript(demo-acp) = (%q, %q), want (%q, \"acp\")", gotPath, gotFmt, logPath)
	}

	h := &handover{
		at:         now,
		kind:       "demo-acp",
		session:    sessID,
		pane:       "w-acp-old:p1",
		pct:        80,
		preUserCnt: 1,
	}
	sp.mu.Lock()
	sp.handover = h
	sp.mu.Unlock()

	liveIdle := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "w-acp-old:p1", Kind: "demo-acp", Status: "idle", Session: sessID},
	}

	// 1) Active ACP tool call in progress -> even at wait=15s and 45s (>5s), MUST NOT kill handover!
	sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(15*time.Second))
	sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(45*time.Second))
	sp.mu.Lock()
	if sp.handover == nil {
		sp.mu.Unlock()
		t.Fatal("ACP handover prematurely finished while tool call was still running!")
	}
	if !sp.handover.worked {
		sp.mu.Unlock()
		t.Fatal("expected h.worked=true once ACP handover user message appeared in transcript")
	}
	sp.mu.Unlock()

	// 2) Tool finishes cleanly + assistant text written (NO turn_end/result line, matching acp_bridge.go).
	//    At wait=4s (<=5s) stays open; at wait=6s (>5s, far below 5m ceiling) settles cleanly!
	hoToolDone := fmt.Sprintf(`{"type":"tool","id":"tc1","title":"Write","status":"completed","output":"ok","ts":%d}`, now.Add(3*time.Second).UnixMilli())
	hoReply := fmt.Sprintf(`{"type":"assistant","id":"m1","text":"Handover complete.","ts":%d}`, now.Add(4*time.Second).UnixMilli())
	writeClaudeRouterLogLines(t, logPath, []string{preUser, preReply, hoUser, hoToolRunning, hoToolDone, hoReply})

	sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(4*time.Second))
	sp.mu.Lock()
	if sp.handover == nil {
		sp.mu.Unlock()
		t.Fatal("ACP handover without explicit turn_end should wait past 5s settle guard")
	}
	sp.mu.Unlock()

	sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(6*time.Second))
	waitRouterLaunchDone(t, sp)

	sp.mu.Lock()
	stillHandingOver := sp.handover != nil
	sp.mu.Unlock()
	if stillHandingOver {
		t.Fatal("clean ACP handover without turn_end/result stalled instead of settling at wait>5s!")
	}
	if startedCount.Load() != 1 {
		t.Fatalf("expected 1 fresh router start after ACP handover, got %d", startedCount.Load())
	}
	closedMu.Lock()
	gotClosed := append([]string(nil), closedWS...)
	closedMu.Unlock()
	if len(gotClosed) == 0 || gotClosed[0] != "w-acp-old" {
		t.Fatalf("expected old ACP workspace w-acp-old closed, got %v", gotClosed)
	}
}

// TestSoftIdlePreRotationTieredWindowGuardsAndConcurrentCancel verifies the
// two-tier soft-watermark idle pre-rotation window and concurrency guardrails:
//   - Tier 1 (78%..84.99% of capTokens) preserves max(5m, activeCacheTTL).
//   - Tier 2 (>=85% of capTokens) narrows to a 2m (120s) quiet gap (even under
//     1h cache TTL) while staying strictly bounded below 30m dormancy and
//     never firing during active back-and-forth chat (<2m idle, recent human
//     turn, typing, queued trigger, or in-flight turn).
//   - Concurrent human message or typing arriving mid-flight before Prompt
//     cancels the soft pre-rotation cleanly with 0 prompts sent.
func TestSoftIdlePreRotationTieredWindowGuardsAndConcurrentCancel(t *testing.T) {
	t.Run("pure two-tier window boundaries", func(t *testing.T) {
		type tc struct {
			name     string
			u        ctxUsage
			rotPct   int
			maxTok   int
			cacheTTL time.Duration
			wantOK   bool
			wantMin  time.Duration
			wantMax  time.Duration
		}
		cases := []tc{
			// 272K anti-rot soft cap: 78% = 212160, 85% = 231200.
			{name: "272k below 78%", u: ctxUsage{Used: 212159, Window: 1000000}, rotPct: 75, maxTok: 272000, cacheTTL: 5 * time.Minute, wantOK: false},
			{name: "272k tier1 78% 5m cache", u: ctxUsage{Used: 212160, Window: 1000000}, rotPct: 75, maxTok: 272000, cacheTTL: 5 * time.Minute, wantOK: true, wantMin: 5 * time.Minute, wantMax: 30 * time.Minute},
			{name: "272k tier1 84.99% 1h cache", u: ctxUsage{Used: 231199, Window: 1000000}, rotPct: 75, maxTok: 272000, cacheTTL: time.Hour, wantOK: true, wantMin: time.Hour, wantMax: 85 * time.Minute},
			{name: "272k tier2 85% ignores 1h cache", u: ctxUsage{Used: 231200, Window: 1000000}, rotPct: 75, maxTok: 272000, cacheTTL: time.Hour, wantOK: true, wantMin: 2 * time.Minute, wantMax: 30 * time.Minute},
			// 200K * 75% = 150K cap: 78% = 117000, 85% = 127500.
			{name: "150k below 78%", u: ctxUsage{Used: 116999, Window: 200000}, rotPct: 75, maxTok: 272000, wantOK: false},
			{name: "150k tier1 84.99%", u: ctxUsage{Used: 127499, Window: 200000}, rotPct: 75, maxTok: 272000, wantOK: true, wantMin: 5 * time.Minute, wantMax: 30 * time.Minute},
			{name: "150k tier2 85%", u: ctxUsage{Used: 127500, Window: 200000}, rotPct: 75, maxTok: 272000, wantOK: true, wantMin: 2 * time.Minute, wantMax: 30 * time.Minute},
			{name: "rotation disabled", u: ctxUsage{Used: 250000, Window: 1000000}, rotPct: 0, maxTok: 272000, wantOK: false},
		}
		for _, c := range cases {
			minD, maxD, ok := softPreRotateIdleWindowWithCap(c.u, c.rotPct, c.maxTok, c.cacheTTL)
			if ok != c.wantOK || minD != c.wantMin || maxD != c.wantMax {
				t.Errorf("%s: got (%v, %v, %v), want (%v, %v, %v)", c.name, minD, maxD, ok, c.wantMin, c.wantMax, c.wantOK)
			}
		}
	})

	t.Run("tier2 85% 2m live boundaries anti-misfire and 1h override", func(t *testing.T) {
		t.Setenv("ENABLE_PROMPT_CACHING_1H", "1")
		t.Setenv("DISABLE_PROMPT_CACHING", "")
		t.Setenv("DISABLE_PROMPT_CACHING_1H", "")
		t.Setenv("ENABLE_PROMPT_CACHING_5M", "")

		now := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
		_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
			{name: routerName, paneID: "w0:p0", wsID: "w0", kind: "claude", status: "idle", cwd: "/tmp", screen: "❯ "},
		})
		sp.nowFn = func() time.Time { return now }
		sp.routerLaunching = false
		sp.st.Settings.RouterKind = "claude"
		sp.st.Settings.RotatePct = 0 // 200K * 75% = 150K -> 78%=117K, 85%=127.5K

		sid := "sess-tier2-live"
		live := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "w0:p0", Kind: "claude", Status: "idle", Session: sid},
		}
		sp.mu.Lock()
		sp.routerLaunchAt = now.Add(-2 * time.Hour)
		sp.mu.Unlock()

		// 1) 84% (126K < 127.5K) at 2m30s idle -> Tier 1 still waits for 1h cache!
		writeTestClaudeTranscriptUsage(t, sp.s.home, sp.routerDir(), sid, 1000, 124000, 1000)
		sp.mu.Lock()
		sp.routerIdleSince = now.Add(-2*time.Minute - 30*time.Second)
		sp.mu.Unlock()
		sp.checkHandoverAt(context.Background(), live, false, now)
		if sp.handover != nil || mock.promptCount() != 0 {
			t.Fatalf("84%% Tier 1 must NOT fire at 2m30s: handover=%+v prompts=%d", sp.handover, mock.promptCount())
		}

		// 2) Cross into Tier 2 (85.3% = 128K >= 127.5K), idle only 1m59s -> BLOCKED!
		writeTestClaudeTranscriptUsage(t, sp.s.home, sp.routerDir(), sid, 1000, 126000, 1000)
		sp.mu.Lock()
		sp.routerIdleSince = now.Add(-1*time.Minute - 59*time.Second)
		sp.mu.Unlock()
		sp.checkHandoverAt(context.Background(), live, false, now)
		if sp.handover != nil || mock.promptCount() != 0 {
			t.Fatalf("Tier 2 at 1m59s idle must NOT fire: handover=%+v prompts=%d", sp.handover, mock.promptCount())
		}

		// 3) 2m05s idle, but human spoke 90s ago -> BLOCKED (no active-chat cut)!
		sp.mu.Lock()
		sp.routerIdleSince = now.Add(-2*time.Minute - 5*time.Second)
		u := sp.addEntryLocked("user", mainThread, "active discussion", "", "")
		u.At = now.Add(-90 * time.Second)
		sp.mu.Unlock()
		sp.checkHandoverAt(context.Background(), live, false, now)
		if sp.handover != nil || mock.promptCount() != 0 {
			t.Fatal("Tier 2 must block when human spoke within 2m window")
		}

		// 4) Age human message >2m, but in-flight turn (routerAskedAt != 0) -> BLOCKED!
		sp.mu.Lock()
		u.At = now.Add(-3 * time.Minute)
		sp.routerAskedAt = now.Add(-10 * time.Second)
		sp.mu.Unlock()
		sp.checkHandoverAt(context.Background(), live, false, now)
		if sp.handover != nil || mock.promptCount() != 0 {
			t.Fatal("Tier 2 must block while routerAskedAt is active")
		}

		// 5) Clear routerAskedAt, idle 31m (>= 30m dormancy ceiling) -> BLOCKED!
		sp.mu.Lock()
		sp.routerAskedAt = time.Time{}
		sp.routerIdleSince = now.Add(-31 * time.Minute)
		sp.mu.Unlock()
		sp.checkHandoverAt(context.Background(), live, false, now)
		if sp.handover != nil || mock.promptCount() != 0 {
			t.Fatal("Tier 2 must not fire past 30m dormancy ceiling")
		}

		// 6) Clean 2m05s quiet gap at 85.3% -> FIRES SILENTLY even under 1h cache TTL!
		sp.mu.Lock()
		sp.routerIdleSince = now.Add(-2*time.Minute - 5*time.Second)
		entriesBefore := len(sp.st.Entries)
		sp.mu.Unlock()
		sp.checkHandoverAt(context.Background(), live, false, now)
		sp.mu.Lock()
		h := sp.handover
		entriesAfter := len(sp.st.Entries)
		sp.mu.Unlock()
		if h == nil || !h.silent || mock.promptCount() != 1 {
			t.Fatalf("expected Tier 2 silent pre-rotation at 2m05s idle, handover=%+v prompts=%d", h, mock.promptCount())
		}
		if entriesAfter != entriesBefore {
			t.Fatalf("Tier 2 soft pre-rotation must stay silent in chat:main, added %d entries", entriesAfter-entriesBefore)
		}
	})

	t.Run("concurrent human message or typing cancels soft pre-rotation before Prompt", func(t *testing.T) {
		for _, mode := range []string{"queued_human", "typing"} {
			t.Run(mode, func(t *testing.T) {
				now := time.Date(2026, 12, 26, 16, 0, 0, 0, time.UTC)
				var sp *Super
				var promptCalls atomic.Int32
				var injected atomic.Bool

				var herdr *Herdr
				sp, herdr = newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
					switch method {
					case "pane.read":
						// Simulate a human message or typing arriving concurrently right
						// after checkHandoverAt passed its initial checks and entered
						// sendHandoverPromptWithSoftGuard -> agentReadyForDelivery.
						if injected.CompareAndSwap(false, true) && sp != nil {
							sp.mu.Lock()
							if mode == "queued_human" {
								sp.st.Triggers = append(sp.st.Triggers, &Trigger{
									ID: "t-concurrent-1", Source: "chat", Thread: mainThread,
									From: "you", Text: "wait one more thing", Status: "queued", At: now,
								})
							} else {
								sp.webTypingUntil = now.Add(5 * time.Second)
							}
							sp.mu.Unlock()
						}
						return map[string]any{"text": "❯ "}, nil, false
					case "agent.prompt":
						promptCalls.Add(1)
						return map[string]any{}, nil, false
					default:
						return map[string]any{}, nil, false
					}
				})
				home := t.TempDir()
				sp.dir = home
				sp.s.dataDir = home
				sp.s.home = home
				sp.nowFn = func() time.Time { return now }
				sp.routerLaunching = false
				sp.st.Settings.RouterKind = "claude"
				sp.st.Settings.RotatePct = 0 // 150K cap -> 85% = 127.5K
				sp.ensureMemory()
				herdr.Remember("w0:p0", routerName)

				sid := "sess-concurrent-" + mode
				writeTestClaudeTranscriptUsage(t, home, sp.routerDir(), sid, 1000, 127000, 1000)
				live := map[string]liveAgent{
					routerName: {Name: routerName, Pane: "w0:p0", Kind: "claude", Status: "idle", Ready: true, Session: sid},
				}
				sp.mu.Lock()
				sp.routerLaunchAt = now.Add(-30 * time.Minute)
				sp.routerIdleSince = now.Add(-2*time.Minute - 10*time.Second)
				sp.mu.Unlock()

				sp.checkHandoverAt(context.Background(), live, false, now)

				if !injected.Load() {
					t.Fatalf("expected pane.read hook to fire during sendHandoverPromptWithSoftGuard")
				}
				if promptCalls.Load() != 0 {
					t.Fatalf("concurrent %s must cancel soft pre-rotation with 0 prompts, got %d", mode, promptCalls.Load())
				}
				sp.mu.Lock()
				busy := sp.handoverBusyLocked()
				sp.mu.Unlock()
				if busy {
					t.Fatalf("concurrent %s must leave handover and handoverStarting cleanly cleared", mode)
				}
			})
		}
	})
}

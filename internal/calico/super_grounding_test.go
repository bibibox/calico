package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestTranscriptGrounding(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	user := &Message{Kind: "user", Text: "#t2 Current request"}
	older := &Message{Kind: "user", Text: "#t1 Previous request"}
	live := &Message{Kind: "tool", Name: "Read", Category: "read", Input: "README.md", Status: "done"}
	for _, tc := range []struct {
		name  string
		after []*Message
		want  string
	}{
		{"unflushed", nil, ""},
		{"no tools", []*Message{{Kind: "assistant", Text: "Thanks"}}, GroundingModeNoCheck},
		{"memory file tool", []*Message{{Kind: "tool", Name: "Read", Category: "read", Input: filepath.Join(dir, "memory", "notes", "topic.md"), Status: "done"}}, GroundingModeMemory},
		{"sibling memory stays live", []*Message{{Kind: "tool", Name: "Read", Category: "read", Input: filepath.Join(filepath.Dir(dir), "memory", "topic.md"), Status: "done"}}, GroundingModeChecked},
		{"memory tool", []*Message{{Kind: "tool", Name: "memory/search", Status: "done"}}, GroundingModeMemory},
		{"live file tool", []*Message{live}, GroundingModeChecked},
		{"shell cat memory", []*Message{{Kind: "tool", Name: "Bash", Category: "command", Input: "cat memory/notes/topic.md", Status: "done"}}, GroundingModeMemory},
		{"shell grep memory pipeline", []*Message{{Kind: "tool", Name: "Bash", Category: "command", Input: "rg -n foo memory/notes/ | head -20", Status: "done"}}, GroundingModeMemory},
		{"shell calico memory", []*Message{{Kind: "tool", Name: "Bash", Category: "command", Input: "calico memory search status", Status: "done"}}, GroundingModeMemory},
		{"shell calico show entry", []*Message{{Kind: "tool", Name: "Bash", Category: "command", Input: "calico show e123", Status: "done"}}, GroundingModeMemory},
		{"shell calico reply ignored", []*Message{{Kind: "tool", Name: "Bash", Category: "command", Input: "calico reply <<'EOF'\nService is online\nEOF", Status: "done"}}, GroundingModeNoCheck},
		{"shell live command", []*Message{{Kind: "tool", Name: "Bash", Category: "command", Input: "git status -sb", Status: "done"}}, GroundingModeChecked},
		{"shell calico show worker live", []*Message{{Kind: "tool", Name: "Bash", Category: "command", Input: "calico show worker-a", Status: "done"}}, GroundingModeChecked},
		{"failed and pending", []*Message{{Kind: "tool", Status: "error"}, {Kind: "tool", Status: "running"}}, GroundingModeNoCheck},
		{"internal plan", []*Message{{Kind: "tool", Name: "update_plan", Status: "done"}}, GroundingModeNoCheck},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msgs := append([]*Message{older, live, user}, tc.after...)
			if got := transcriptGrounding(msgs, 2, 1, []string{"t2"}, dir); got != tc.want {
				t.Errorf("mode = %q, want %q", got, tc.want)
			}
			if got := transcriptGrounding(msgs, 2, 1, []string{"t3"}, dir); got != "" {
				t.Errorf("unrelated turn = %q", got)
			}
		})
	}
}

func TestReplyHasFactualOrStateClaim(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		text  string
		files []string
		want  bool
	}{
		{"casual greeting zh", "早安！今天思路很清晰，我们可以先从结构聊起。", nil, false},
		{"casual ack en", "Sounds good! I agree with that design direction.", nil, false},
		{"numbered opinion list", "我有两点建议：\n1. 先保住体验再瘦身\n2. 保持视觉克制", nil, false},
		{"numbered opinion list zh no space", "我有两点建议：\n1、先保住体验再瘦身\n2、保持视觉克制", nil, false},
		{"numbered opinion list zh fullwidth paren", "可以这样推进：\n1）先改视觉降权\n2）再调整文案语气", nil, false},
		{"numbered zh list with real metric", "两点情况：\n1、端口是 7788\n2、目前服务正常", nil, true},
		{"decimal version at line start", "1.5 版本已发布", nil, true},
		{"live status zh", "目前服务在线，测试全部通过。", nil, true},
		{"memory hedge zh", "按之前记忆里记录，默认策略是静默开启。", nil, true},
		{"numeric port or metric", "当前监听在端口 7788，延迟约 12ms。", nil, true},
		{"file path or code ref", "入口在 `internal/calico/super.go` 里。", nil, true},
		{"live status en", "The service is currently running and tests pass.", nil, true},
		{"attached file", "请查收", []string{"/tmp/report.md"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := replyHasFactualOrStateClaim(tc.text, tc.files); got != tc.want {
				t.Errorf("replyHasFactualOrStateClaim(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

func TestReplyGroundingFromTranscriptAndExemptions(t *testing.T) {
	t.Parallel()
	// The bubble clock only advances when every goroutine is durably blocked, so the
	// real transcript read always beats the 150ms grounding scan deadline under load.
	synctest.Test(t, testReplyGroundingFromTranscriptAndExemptions)
}

func testReplyGroundingFromTranscriptAndExemptions(t *testing.T) {
	sp, _, call := newPendingTestEnv(t)
	now := time.Now()
	const session = "example-session"
	sp.st.Settings.RouterKind = "pi"
	run := sp.ingestLocked("chat", mainThread, "you", "Check the status", "", "", "")
	sp.routerAskedAt, sp.routerTurnSession = now, session
	sp.routerTurnTriggers = []string{run.ID}
	tr := filepath.Join(sp.s.bridgeTranscriptDir("pi"), session+".jsonl")
	mustWriteFileWithMod(t, tr, `{"type":"user","text":"#`+run.ID+` Check the status"}`+"\n"+
		`{"type":"tool","title":"Bash","kind":"execute","input":"calico reply","status":"in_progress"}`+"\n", now)

	// 1. Casual non-factual reply stays silent (no false-positive no_check).
	rec := call(http.MethodPost, "/api/super/reply", map[string]any{
		"text": "好的，我们先按这个思路推进。", "topic": "Status",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("casual reply: %d %s", rec.Code, rec.Body.String())
	}
	var casualResp struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &casualResp); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	casualEntry := cloneEntry(sp.findEntryLocked(casualResp.Entry))
	sp.mu.Unlock()
	if casualEntry == nil || casualEntry.Grounding != nil {
		t.Fatalf("casual reply must not be flagged, got grounding=%+v", casualEntry)
	}

	// 2. Concrete factual/state claim without live checks gets flagged no_check.
	rec = call(http.MethodPost, "/api/super/reply", map[string]any{
		"text": "目前服务在线，单测已经全部通过。", "topic": "Status",
		"source_label": "Reference", "source_url": "https://example.com/status",
		"grounding": map[string]string{"mode": "checked"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("reply: %d %s", rec.Code, rec.Body.String())
	}
	var reply struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	e := cloneEntry(sp.findEntryLocked(reply.Entry))
	sp.mu.Unlock()
	if e == nil || e.Grounding == nil || e.Grounding.Mode != GroundingModeNoCheck || e.SourceLabel != "Reference" {
		t.Fatalf("reply = %+v", e)
	}

	// 3. Shell read of memory/ only marks memory mode instead of checked.
	const memSession = "example-session-mem"
	sp.mu.Lock()
	sp.routerAskedAt = now.Add(time.Second)
	sp.routerTurnSession = memSession
	sp.mu.Unlock()
	trMem := filepath.Join(sp.s.bridgeTranscriptDir("pi"), memSession+".jsonl")
	mustWriteFileWithMod(t, trMem, `{"type":"user","text":"#`+run.ID+` Check the status"}`+"\n"+
		`{"type":"tool","id":"t1","title":"Bash","kind":"execute","input":"cat memory/notes/status.md","status":"completed"}`+"\n"+
		`{"type":"tool","id":"t2","title":"Bash","kind":"execute","input":"calico reply","status":"in_progress"}`+"\n", now.Add(time.Second))
	rec = call(http.MethodPost, "/api/super/reply", map[string]any{
		"text": "根据记忆里记录，线上端口为 7788。", "topic": "Status",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("memory reply: %d %s", rec.Code, rec.Body.String())
	}
	var memResp struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &memResp); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	memEntry := cloneEntry(sp.findEntryLocked(memResp.Entry))
	sp.mu.Unlock()
	if memEntry == nil || memEntry.Grounding == nil || memEntry.Grounding.Mode != GroundingModeMemory {
		t.Fatalf("memory shell read reply grounding = %+v, want mode=memory", memEntry.Grounding)
	}

	// 4. Worker report relay turn is exempt (from_task, never no_check).
	const wkSession = "example-session-wk"
	sp.mu.Lock()
	sp.st.Workers["wk-audit"] = &Worker{
		Name: "wk-audit", Task: "Audit release", Thread: mainThread, Topic: "发版验收",
		Status: "done", CreatedAt: now.Add(-time.Minute),
	}
	wTrig := sp.ingestLocked("worker", mainThread, "wk-audit", "单测全部通过，耗时 12s", "发版验收", "", "wk-audit")
	sp.routerAskedAt = now.Add(2 * time.Second)
	sp.routerTurnSession = wkSession
	sp.routerTurnTriggers = []string{wTrig.ID}
	sp.mu.Unlock()
	trWk := filepath.Join(sp.s.bridgeTranscriptDir("pi"), wkSession+".jsonl")
	mustWriteFileWithMod(t, trWk, `{"type":"user","text":"#`+wTrig.ID+` worker wk-audit done"}`+"\n"+
		`{"type":"tool","id":"t3","title":"Bash","kind":"execute","input":"calico reply","status":"in_progress"}`+"\n", now.Add(2*time.Second))
	rec = call(http.MethodPost, "/api/super/reply", map[string]any{
		"text": "验收完成：单测全部通过，耗时 12s。", "topic": "发版验收",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("worker relay reply: %d %s", rec.Code, rec.Body.String())
	}
	var wkResp struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &wkResp); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	wkEntry := cloneEntry(sp.findEntryLocked(wkResp.Entry))
	sp.mu.Unlock()
	if wkEntry == nil || wkEntry.Grounding == nil || wkEntry.Grounding.Mode != GroundingModeFromTask || wkEntry.Grounding.Worker != "wk-audit" {
		t.Fatalf("worker relay reply = %+v, want mode=from_task worker=wk-audit", wkEntry)
	}

	// 5. Verification request still quotes the unverified entry.
	rec = call(http.MethodPost, "/api/super/say", map[string]string{
		"text": "Please verify this reply.", "topic": e.Topic, "reply_to": e.ID,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("verify: %d %s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	verified := cloneEntry(sp.st.Entries[len(sp.st.Entries)-1])
	sp.mu.Unlock()
	if verified.Re == nil || verified.Re.Entry != e.ID || verified.Topic != e.Topic {
		t.Fatalf("verification request = %+v", verified)
	}
}

func TestLegacyGroundingRoundTrip(t *testing.T) {
	t.Parallel()
	const raw = `{"id":"e1","role":"calico","thread":"chat:main","text":"Build passed","at":"2026-01-01T00:00:00Z","grounding":{"mode":"from_task","label":"Build","worker":"builder","evidence":[{"kind":"worker","summary":"Build passed","worker":"builder"}]}}`
	var e Entry
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	clone := cloneEntry(&e)
	clone.Grounding.Evidence[0].Summary = "Changed"
	got, err := json.Marshal(e)
	if err != nil || string(got) != raw {
		t.Fatalf("legacy entry = %s, %v", got, err)
	}
}

func TestBaselineInFlightSlotIsolationAndDedup(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	now := time.Now()
	const (
		pane = "w0:p0"
		sess = "slot-iso-session"
	)
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "pi"
	t1 := sp.ingestLocked("chat", mainThread, "you", "First prompt", "", "", "")
	t2 := sp.ingestLocked("chat", mainThread, "you", "Second prompt", "", "", "")
	sp.routerAskedAt = now
	sp.routerTurnPane = pane
	sp.routerTurnSession = sess
	sp.routerTurnPreUserCnt = 1
	sp.routerTurnTriggers = []string{t2.ID}
	sp.mu.Unlock()

	tr := filepath.Join(sp.s.bridgeTranscriptDir("pi"), sess+".jsonl")
	mustWriteFileWithMod(t, tr,
		`{"type":"user","text":"#`+t1.ID+` First prompt"}`+"\n"+
			`{"type":"assistant","text":"Done first"}`+"\n"+
			`{"type":"user","text":"#`+t2.ID+` Second prompt"}`+"\n"+
			`{"type":"tool","id":"tl1","title":"Read","kind":"read","input":"README.md","status":"completed"}`+"\n"+
			`{"type":"assistant","text":"Checked"}`+"\n", now)

	// 1. In-flight grounding slot deduplicates concurrent grounding scans while leaving delivery baseline intact.
	groundKey := "grounding:router:" + pane
	if !sp.tryStartBaselineRead(groundKey) {
		t.Fatal("failed to reserve grounding slot")
	}
	if got := sp.scanRouterTurnGrounding(context.Background()); got != nil {
		sp.finishBaselineRead(groundKey)
		t.Fatalf("concurrent grounding scan should deduplicate while %q is in flight, got %+v", groundKey, got)
	}
	snap := sp.readRouterTranscriptSnapBounded(context.Background(), sp.s, "pi", sess, pane, sp.routerDir())
	if !snap.hasTranscript || snap.userCount != 2 {
		sp.finishBaselineRead(groundKey)
		t.Fatalf("delivery baseline blanked by grounding slot: got %+v, want hasTranscript=true userCount=2", snap)
	}
	sp.finishBaselineRead(groundKey)

	// After grounding slot is released, grounding scan succeeds.
	gotGround := sp.scanRouterTurnGrounding(context.Background())
	if gotGround == nil || !gotGround.scan.HasTranscript || !gotGround.scan.HasLiveCheck {
		t.Fatalf("grounding scan after release = %+v, want HasTranscript & HasLiveCheck", gotGround)
	}

	// 2. In-flight delivery slot deduplicates concurrent delivery reads while leaving grounding scan intact.
	deliveryKey := "router:" + pane
	if !sp.tryStartBaselineRead(deliveryKey) {
		t.Fatal("failed to reserve delivery slot")
	}
	degraded := sp.readRouterTranscriptSnapBounded(context.Background(), sp.s, "pi", sess, pane, sp.routerDir())
	if degraded.hasTranscript || degraded.userCount != 0 {
		sp.finishBaselineRead(deliveryKey)
		t.Fatalf("concurrent delivery baseline should deduplicate while %q is in flight, got %+v", deliveryKey, degraded)
	}
	gotGroundWhileDelivery := sp.scanRouterTurnGrounding(context.Background())
	sp.finishBaselineRead(deliveryKey)
	if gotGroundWhileDelivery == nil || !gotGroundWhileDelivery.scan.HasTranscript || !gotGroundWhileDelivery.scan.HasLiveCheck {
		t.Fatalf("grounding scan blocked by delivery slot: got %+v, want HasTranscript & HasLiveCheck", gotGroundWhileDelivery)
	}

	// 3. Concurrent race coverage hammering both grounding and delivery reads on the same pane/session.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				_ = sp.scanRouterTurnGrounding(context.Background())
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				_ = sp.readRouterTranscriptSnapBounded(context.Background(), sp.s, "pi", sess, pane, sp.routerDir())
			}
		}()
	}
	wg.Wait()

	sp.baselineMu.Lock()
	remaining := len(sp.baselineInFlight)
	sp.baselineMu.Unlock()
	if remaining != 0 {
		t.Fatalf("baselineInFlight leaked %d entries after concurrent stress", remaining)
	}
}

func TestGroundingSlowReadDoesNotBlankDeliveryBaseline(t *testing.T) {
	resetClaimedForTest(t)
	resetCodexRolloutCache()
	setupTCCGuardTest(t)

	sp, _, _ := newPendingTestEnv(t)
	now := time.Now().UTC()
	const (
		pane          = "w0:p0"
		groundingSess = "01950000-0000-7000-8000-000000000111"
		deliverySess  = "01950000-0000-7000-8000-000000000123"
	)
	codexRoot := filepath.Join(sp.s.home, ".codex")
	dayDir := filepath.Join(codexRoot, "sessions", now.Format("2006"), now.Format("01"), now.Format("02"))
	if err := os.MkdirAll(dayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", codexRoot)

	rolloutPath := filepath.Join(dayDir, "rollout-"+now.Format("2006-01-02")+"T12-00-00-"+deliverySess+".jsonl")
	rolloutBody := `{"timestamp":"2026-12-15T12:00:00Z","type":"session_meta","payload":{"id":"` + deliverySess + `","cwd":"` + sp.routerDir() + `","timestamp":"2026-12-15T12:00:00Z"}}` + "\n" +
		`{"timestamp":"2026-12-15T12:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"#t1 first request"}]}}` + "\n" +
		`{"timestamp":"2026-12-15T12:00:02Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"#t2 second request"}]}}` + "\n"
	if err := os.WriteFile(rolloutPath, []byte(rolloutBody), 0o600); err != nil {
		t.Fatal(err)
	}
	// Warm the rollout path cache for deliverySess so delivery reads the file directly
	// while the uncached groundingSess scan blocks inside tccPermGuard.ReadDir on the same pane.
	if gotPath, gotFmt := sp.s.findTranscriptByExplicitID("codex", deliverySess); gotPath != rolloutPath || gotFmt != "codex" {
		t.Fatalf("warm findTranscriptByExplicitID = (%q, %q), want (%q, codex)", gotPath, gotFmt, rolloutPath)
	}

	sp.mu.Lock()
	sp.st.Settings.RouterKind = "codex"
	sp.routerAskedAt = now
	sp.routerTurnPane = pane
	sp.routerTurnSession = groundingSess
	sp.routerTurnPreUserCnt = 1
	sp.routerTurnTriggers = []string{"t2"}
	sp.mu.Unlock()

	sessionsDir := filepath.Clean(filepath.Join(codexRoot, "sessions"))
	var dirCalls atomic.Int32
	slowEntered := make(chan struct{})
	releaseSlow := make(chan struct{})
	var slowWG sync.WaitGroup
	t.Cleanup(func() {
		select {
		case <-releaseSlow:
		default:
			close(releaseSlow)
		}
		slowWG.Wait()
	})

	tccPermGuard.mu.Lock()
	tccPermGuard.readDirFn = func(p string) ([]os.DirEntry, error) {
		if filepath.Clean(p) == sessionsDir {
			if dirCalls.Add(1) == 1 {
				slowWG.Add(1)
				defer slowWG.Done()
				close(slowEntered)
				<-releaseSlow
			}
		}
		return os.ReadDir(p)
	}
	tccPermGuard.mu.Unlock()

	// Grounding scan times out on a slow disk read, leaving its background goroutine in flight.
	shortCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if got := sp.scanRouterTurnGrounding(shortCtx); got != nil {
		t.Fatalf("timed-out grounding scan = %+v, want nil", got)
	}
	select {
	case <-slowEntered:
	case <-time.After(time.Second):
		t.Fatal("expected slow grounding scan to enter readDir hook")
	}

	// Second grounding scan deduplicates immediately without launching another disk read.
	if got := sp.scanRouterTurnGrounding(context.Background()); got != nil {
		t.Fatalf("duplicate grounding scan while wedged = %+v, want nil", got)
	}
	if calls := dirCalls.Load(); calls != 1 {
		t.Fatalf("duplicate grounding scan triggered extra readDir calls: got %d, want 1", calls)
	}

	// Delivery baseline read uses its own slot ("router:<pane>") and still captures the real pre-delivery baseline.
	snap := sp.readRouterTranscriptSnapBounded(context.Background(), sp.s, "codex", deliverySess, pane, sp.routerDir())
	if !snap.hasTranscript || snap.userCount != 2 {
		t.Fatalf("delivery baseline degraded while grounding read was slow: got %+v, want hasTranscript=true userCount=2", snap)
	}

	close(releaseSlow)
	slowWG.Wait()

	// Wait briefly for the released grounding goroutine's finishBaselineRead cleanup.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		sp.baselineMu.Lock()
		n := len(sp.baselineInFlight)
		sp.baselineMu.Unlock()
		if n == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	sp.baselineMu.Lock()
	remaining := len(sp.baselineInFlight)
	sp.baselineMu.Unlock()
	if remaining != 0 {
		t.Fatalf("baselineInFlight still holds %d entries after slow read finished", remaining)
	}
}

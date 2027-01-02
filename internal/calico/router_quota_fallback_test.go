package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func waitRouterLaunchSettled(t *testing.T, sp *Super) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sp.mu.Lock()
		launching := sp.routerLaunching
		sp.mu.Unlock()
		if !launching {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("routerLaunching did not settle within 5s")
}

func newQuotaFallbackTestEnv(t *testing.T, routerScreen string) (*Server, *Super, *workerErrMockHerdr, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "herd.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	mock := &workerErrMockHerdr{
		panes: []workerErrMockPane{
			{
				name:   routerName,
				paneID: "w1:p1",
				wsID:   "w1",
				kind:   "agy",
				status: "idle",
				cwd:    filepath.Join(dir, "router"),
				screen: routerScreen,
			},
		},
	}
	h := newHerdr(filepath.Join(dir, "unused.sock"), "test-hub", dir)
	h.local.conn = mock.conn()
	srv := &Server{
		token:        "handover-test-tok",
		home:         dir,
		herdr:        h,
		engineLookup: engineTestLookup("agy", "claude", "codex"),
	}
	sp := &Super{
		s:    srv,
		db:   db,
		bin:  "calico",
		dir:  dir,
		st:   defaultState(dir),
		subs: map[chan struct{}]bool{},
		workerRuntime: workerRuntime{
			lastScreen: map[string]screenMark{},
		},
		deliveryQueue: deliveryQueue{
			routerDebounceDisabled: true, // quota/retry tests drive immediate synchronous tick() steps
		},
		routerRuntime: routerRuntime{
			quotaModelProbe: func(_ context.Context, canonKind string) *ModelInfo {
				switch canonKind {
				case "agy":
					return &ModelInfo{
						Kind:    "agy",
						Default: "gemini-4-neon-medium",
						Models: []ModelOpt{
							{ID: "claude-opus-4-6-thinking", Label: "Claude Opus 4.6 (Thinking)"},
							{ID: "gemini-4-neon-medium", Label: "Gemini 4 Neon (Medium)"},
							{ID: "gemini-3-flash", Label: "Gemini 3 Flash"},
						},
					}
				case "claude":
					return &ModelInfo{
						Kind:    "claude",
						Default: "sonnet",
						Models: []ModelOpt{
							{ID: "sonnet", Label: "Sonnet"},
							{ID: "haiku", Label: "Haiku"},
						},
					}
				case "codex":
					return &ModelInfo{
						Kind:    "codex",
						Default: "gpt-5.4",
						Models: []ModelOpt{
							{ID: "gpt-5.4", Label: "GPT-5.4"},
						},
					}
				default:
					return &ModelInfo{Kind: canonKind}
				}
			},
		},
	}
	srv.sup = sp
	t.Cleanup(func() { sp.waitMemorySnapshots(nil) })
	return srv, sp, mock, dbPath
}

func TestDeterministicQuotaExhaustionClassification(t *testing.T) {
	t.Parallel()

	quotaCases := []struct {
		name      string
		msg       string
		wantReset string
		wantClock bool
	}{
		{
			name:      "third-party quota reached with resets in",
			msg:       "Third-party quota reached. Please switch to Gemini models or wait. Resets in 4h 12m.",
			wantReset: "4h 12m",
		},
		{
			name: "rate/usage limit reached",
			msg:  "Error: rate/usage limit reached for this plan",
		},
		{
			name:      "usage limit with clock reset",
			msg:       "You've hit your usage limit. Resets at 15:00 UTC.",
			wantReset: "15:00 UTC",
			wantClock: true,
		},
		{
			name: "credit balance too low",
			msg:  "API Error: 400 Your credit balance is too low to access the API.",
		},
		{
			name: "insufficient_quota",
			msg:  "Error: insufficient_quota — You exceeded your current quota",
		},
		{
			name: "out of credits",
			msg:  "out of credits; please add billing",
		},
		{
			name:      "chinese quota full with reset",
			msg:       "当前模型额度已满，预计 2小时30分钟 后重置",
			wantReset: "2小时30分钟",
		},
	}
	for _, tc := range quotaCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			exhausted, reset := classifyRouterQuotaError(tc.msg)
			if !exhausted {
				t.Fatalf("classifyRouterQuotaError(%q) exhausted=false, want true", tc.msg)
			}
			if reset.Text != tc.wantReset || reset.IsClock != tc.wantClock {
				t.Fatalf("reset = %+v, want {Text:%q IsClock:%v}", reset, tc.wantReset, tc.wantClock)
			}
			if code := classifyRouterErrorCode(tc.msg); code != "quota" {
				t.Fatalf("classifyRouterErrorCode(%q) = %q, want quota", tc.msg, code)
			}
		})
	}

	for _, msg := range []string{ // tokens and requests a quota counts are no full context
		"API Error: 429 quota exceeded: too many tokens per day",
		"Error: daily limit reached: too many tokens used today",
		"API Error: 429 insufficient_quota: request too large for your remaining credits",
	} {
		if exhausted, _ := classifyRouterQuotaError(msg); !exhausted {
			t.Errorf("classifyRouterQuotaError(%q) exhausted=false, want true", msg)
		}
	}

	transientCases := []string{
		"API Error: 503 Service Unavailable",
		"API Error: 502 Bad Gateway",
		"⎿  API Error: 529 overloaded",
		"connection reset by peer",
		"HTTP 429 Too Many Requests, retry-after: 30",
		"Rate limit reached for requests per min (RPM): try again in 20s",
		"upstream stream error: unexpected EOF",
		"Context limit reached · /compact to continue", // a full context, not a quota
	}
	for _, msg := range transientCases {
		if exhausted, _ := classifyRouterQuotaError(msg); exhausted {
			t.Fatalf("transient error %q must NOT classify as deterministic quota exhaustion", msg)
		}
	}

	// Verify routerScreenError captures multi-line third-party quota banners verbatim.
	screen := strings.Join([]string{
		"reply with calico reply if needed.",
		"Third-party quota reached. Please switch to Gemini models.",
		"Resets in 3h 20m.",
		"",
		"❯ ",
	}, "\n")
	got := routerScreenError(screen)
	if !strings.Contains(got, "Third-party quota reached") || !strings.Contains(got, "Resets in 3h 20m") {
		t.Fatalf("routerScreenError missed multi-line quota banner: %q", got)
	}
}

func TestRouterQuotaExhaustedSkipsRetriesWhileTransient503Retries(t *testing.T) {
	// Not parallel because it temporarily shrinks routerRetryWait.
	oldWait := routerRetryWait
	routerRetryWait = []time.Duration{5 * time.Second, 10 * time.Second, 15 * time.Second}
	defer func() { routerRetryWait = oldWait }()

	t.Run("transient 503 enters normal retry loop", func(t *testing.T) {
		screen503 := "reply with calico reply if needed.\nAPI Error: 503 Service Unavailable\n❯ \n"
		_, sp, _, _ := newQuotaFallbackTestEnv(t, screen503)
		t.Cleanup(sp.cancelRouterRetry)
		sp.mu.Lock()
		sp.st.Settings.RouterKind = "antigravity"
		sp.st.Settings.RouterModel = "claude-opus-4-6-thinking"
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()

		sp.routerSettled(context.Background(), "w1:p1")

		sp.mu.Lock()
		retries := sp.routerRetries
		retrying := sp.routerRetrying
		entries := append([]*Entry(nil), sp.st.Entries...)
		rErr := sp.routerErr
		sp.mu.Unlock()

		if retries != 1 {
			t.Fatalf("transient 503 routerRetries = %d, want 1", retries)
		}
		if !retrying {
			t.Fatal("transient 503 should schedule a silent automatic retry")
		}
		if rErr != nil {
			t.Fatalf("transient 503 should not fail hard on first attempt, got %+v", rErr)
		}
		if len(entries) != 0 {
			t.Fatalf("transient 503 first retry must stay silent without persisting raw error events, got %+v", entries)
		}
	})

	t.Run("deterministic quota skips all 3 retries and emits one-click switch card", func(t *testing.T) {
		screenQuota := "reply with calico reply if needed.\nThird-party quota reached. Please switch to Gemini models.\nResets in 4h 12m.\n❯ \n"
		_, sp, _, _ := newQuotaFallbackTestEnv(t, screenQuota)
		sp.mu.Lock()
		sp.st.Settings.RouterKind = "antigravity"
		sp.st.Settings.RouterModel = "claude-opus-4-6-thinking"
		sp.st.Settings.RouterFallbackKind = ""
		sp.st.Settings.RouterFallbackModel = ""
		trig := sp.ingestLocked("chat", mainThread, "you", "帮我看一下发布清单", "", "", "e0")
		trig.Status = "delivered"
		trig.Targets = nil
		sp.routerTurnTriggers = []string{trig.ID}
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()

		sp.routerSettled(context.Background(), "w1:p1")

		sp.mu.Lock()
		retries := sp.routerRetries
		rErr := sp.routerErr
		blocked := append([]string(nil), sp.routerBlockedTriggersLocked()...)
		var switchCard *Entry
		for _, e := range sp.st.Entries {
			if strings.Contains(e.Text, "自动重试") {
				sp.mu.Unlock()
				t.Fatalf("deterministic quota must skip retries, found retry event: %q", e.Text)
			}
			if e.Role == "calico" && e.Tone == "quota-switch" {
				switchCard = e
			}
		}
		sp.mu.Unlock()

		if retries != 0 {
			t.Fatalf("quota exhausted routerRetries = %d, want 0", retries)
		}
		if rErr == nil || rErr.Code != "quota" || rErr.Retries != 0 {
			t.Fatalf("routerErr = %+v, want code=quota retries=0", rErr)
		}
		if len(blocked) != 1 || blocked[0] != trig.ID {
			t.Fatalf("blocked triggers = %v, want [%s]", blocked, trig.ID)
		}
		if switchCard == nil {
			t.Fatal("expected quota-switch recovery card in chat:main")
		}
		if !strings.Contains(switchCard.Text, "4h 12m") {
			t.Fatalf("switch card should include reset hint: %q", switchCard.Text)
		}
		if len(switchCard.SwitchOptions) < 2 || len(switchCard.SwitchOptions) > 3 {
			t.Fatalf("expected 2-3 one-click switch options, got %+v", switchCard.SwitchOptions)
		}
		if switchCard.SwitchOptions[0].Kind != "antigravity" || !strings.Contains(switchCard.SwitchOptions[0].Model, "gemini") {
			t.Fatalf("first option should prioritize same-engine Gemini model, got %+v", switchCard.SwitchOptions[0])
		}
		if len(switchCard.Options) != len(switchCard.SwitchOptions) {
			t.Fatalf("Options len %d != SwitchOptions len %d", len(switchCard.Options), len(switchCard.SwitchOptions))
		}
	})
}

func TestRouterQuotaAutoFallbackResumeAndAntiLoop(t *testing.T) {
	screenQuota := "reply with calico reply if needed.\nThird-party quota reached. Please switch to Gemini models.\nResets in 2h 15m.\n❯ \n"
	srv, sp, mock, dbPath := newQuotaFallbackTestEnv(t, screenQuota)

	sp.mu.Lock()
	sp.st.Settings.RouterKind = "antigravity"
	sp.st.Settings.RouterModel = "claude-opus-4-6-thinking"
	sp.st.Settings.RouterFallbackKind = "antigravity"
	sp.st.Settings.RouterFallbackModel = "gemini-4-neon-medium"
	sp.st.Settings.NotifyWebhook = "https://example.invalid/hook" // verify channel notification is queued too
	trig := sp.ingestLocked("chat", mainThread, "you", "整理今天的线上回归结果", "", "", "e1")
	trig.Status = "delivered"
	trig.Targets = nil
	sp.routerTurnTriggers = []string{trig.ID}
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.mu.Unlock()

	// 1) Primary hits deterministic quota -> auto-switch to fallback immediately.
	sp.routerSettled(context.Background(), "w1:p1")
	waitRouterLaunchSettled(t, sp)

	sp.mu.Lock()
	primaryKind := sp.st.Settings.RouterKind
	primaryModel := sp.st.Settings.RouterModel
	eff := sp.effectiveRouterSettingsLocked()
	fb := sp.routerFallbackLocked().clone()
	trigStatus := trig.Status
	trigTargets := append([]string(nil), trig.Targets...)
	notifyLen := len(sp.notifyBuf)
	var noticeEntry *Entry
	for _, e := range sp.st.Entries {
		if e.Role == "event" && e.Tone == "info" && strings.Contains(e.Text, "已自动切至备用") {
			noticeEntry = e
		}
	}
	sp.mu.Unlock()

	if primaryKind != "antigravity" || primaryModel != "claude-opus-4-6-thinking" {
		t.Fatalf("primary preference must NOT be overwritten: got %s/%s", primaryKind, primaryModel)
	}
	if eff.RouterKind != "antigravity" || eff.RouterModel != "gemini-4-neon-medium" {
		t.Fatalf("effective router settings = %s/%s, want antigravity/gemini-4-neon-medium", eff.RouterKind, eff.RouterModel)
	}
	if fb == nil || !fb.Active || !fb.AutoSwitchUsed {
		t.Fatalf("fallback state = %+v, want active & auto_switch_used", fb)
	}
	if trigStatus != "queued" || len(trigTargets) == 0 || trigTargets[0] != routerName {
		t.Fatalf("blocked trigger must be re-queued for router: status=%q targets=%v", trigStatus, trigTargets)
	}
	if noticeEntry == nil {
		t.Fatal("expected visible light notification event in chat:main")
	}
	if noticeEntry.Ref == routerName {
		t.Fatalf("light notification ref must not be routerName (would be hidden as wakeup chatter)")
	}
	if !strings.Contains(noticeEntry.Text, "2h 15m") || !strings.Contains(noticeEntry.Text, "gemini-4-neon-medium") {
		t.Fatalf("light notification copy unexpected: %q", noticeEntry.Text)
	}
	if notifyLen == 0 {
		t.Fatal("expected light notification to also queue into notifyBuf for external channels")
	}

	// Verify GET /api/super surfaces fallback_active + preserved primary without false pending flag.
	snap := srv.superState(context.Background())
	if !snap.Router.FallbackActive || snap.Router.PrimaryKind != "antigravity" || snap.Router.PrimaryModel != "claude-opus-4-6-thinking" {
		t.Fatalf("superState router fallback view wrong: %+v", snap.Router)
	}
	if snap.Router.Model != "gemini-4-neon-medium" || snap.Router.Pending {
		t.Fatalf("superState router should show running fallback model without pending: %+v", snap.Router)
	}

	// 2) Anti-loop across Hub restart: a fresh Super opened on the same SQLite DB
	// must stay on the active fallback instead of bouncing back into the exhausted primary.
	sp.flush()
	db2, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer db2.Close()
	st2, err := loadState(db2, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	sp2 := &Super{db: db2, st: st2, subs: map[chan struct{}]bool{}}
	sp2.mu.Lock()
	effAfterRestart := sp2.effectiveRouterSettingsLocked()
	fbAfterRestart := sp2.routerFallbackLocked().clone()
	sp2.mu.Unlock()
	if effAfterRestart.RouterKind != "antigravity" || effAfterRestart.RouterModel != "gemini-4-neon-medium" {
		t.Fatalf("after restart effective router bounced back to %s/%s, want fallback", effAfterRestart.RouterKind, effAfterRestart.RouterModel)
	}
	if fbAfterRestart == nil || !fbAfterRestart.Active || !fbAfterRestart.AutoSwitchUsed {
		t.Fatalf("fallback state not persisted across restart: %+v", fbAfterRestart)
	}

	// 3) Double-exhaustion stop-loss: fallback model ALSO hits quota -> MUST NOT
	// auto-switch again or loop back to primary; emits one-click switch options
	// excluding BOTH exhausted models.
	mock.setPane(routerName, "idle", "reply with calico reply if needed.\nError: usage limit reached\n❯ \n")
	sp.mu.Lock()
	trig.Status = "delivered"
	trig.Targets = nil
	sp.routerTurnTriggers = []string{trig.ID}
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.mu.Unlock()

	sp.routerSettled(context.Background(), "w1:p1")

	sp.mu.Lock()
	var fallbackExhaustedCard *Entry
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		if e := sp.st.Entries[i]; e.Role == "calico" && e.Tone == "quota-switch" {
			fallbackExhaustedCard = e
			break
		}
	}
	sp.mu.Unlock()
	if fallbackExhaustedCard == nil {
		t.Fatal("expected quota-switch stop-loss card when fallback also exhausted")
	}
	if !strings.Contains(fallbackExhaustedCard.Text, "备用模型") || !strings.Contains(fallbackExhaustedCard.Text, "停止自动切换") {
		t.Fatalf("stop-loss card text unexpected: %q", fallbackExhaustedCard.Text)
	}
	for _, opt := range fallbackExhaustedCard.SwitchOptions {
		if opt.Kind == "antigravity" && (opt.Model == "claude-opus-4-6-thinking" || opt.Model == "gemini-4-neon-medium") {
			t.Fatalf("stop-loss options must exclude BOTH exhausted models, got %+v", fallbackExhaustedCard.SwitchOptions)
		}
	}

	// 4) Explicit restore to primary clears fallback override and anti-loop state.
	rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/recover", `{"restore_primary":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("restore_primary status = %d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	fbCleared := sp.routerFallbackLocked()
	sp.mu.Unlock()
	if fbCleared != nil {
		t.Fatalf("restore_primary must clear routerFallback, got %+v", fbCleared)
	}
	waitRouterLaunchSettled(t, sp)
	waitRouterFilesSettled(t, sp.dir)
}

func TestRouterQuotaAutoFallbackGuardsSameAndUninstalled(t *testing.T) {
	t.Run("same fallback as primary skips auto-switch", func(t *testing.T) {
		screen := "reply with calico reply if needed.\nError: credit balance is too low\n❯ \n"
		_, sp, _, _ := newQuotaFallbackTestEnv(t, screen)
		sp.mu.Lock()
		sp.st.Settings.RouterKind = "antigravity"
		sp.st.Settings.RouterModel = "gemini-4-neon-medium"
		sp.st.Settings.RouterFallbackKind = "agy" // alias of antigravity!
		sp.st.Settings.RouterFallbackModel = "gemini-4-neon-medium"
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()

		sp.routerSettled(context.Background(), "w1:p1")

		sp.mu.Lock()
		fb := sp.routerFallbackLocked()
		hasCard := false
		for _, e := range sp.st.Entries {
			if e.Role == "calico" && e.Tone == "quota-switch" {
				hasCard = true
			}
		}
		sp.mu.Unlock()
		if fb != nil && fb.Active {
			t.Fatalf("identical fallback must not activate auto-switch: %+v", fb)
		}
		if !hasCard {
			t.Fatal("identical fallback must fall through to one-click switch card")
		}
	})

	t.Run("uninstalled fallback engine skips auto-switch", func(t *testing.T) {
		screen := "reply with calico reply if needed.\nError: out of credits\n❯ \n"
		srv, sp, _, _ := newQuotaFallbackTestEnv(t, screen)
		srv.engineLookup = engineTestLookup("agy", "claude") // codex NOT installed
		sp.mu.Lock()
		sp.st.Settings.RouterKind = "antigravity"
		sp.st.Settings.RouterModel = "claude-opus-4-6-thinking"
		sp.st.Settings.RouterFallbackKind = "codex"
		sp.st.Settings.RouterFallbackModel = ""
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()

		sp.routerSettled(context.Background(), "w1:p1")

		sp.mu.Lock()
		fb := sp.routerFallbackLocked()
		var card *Entry
		for _, e := range sp.st.Entries {
			if e.Role == "calico" && e.Tone == "quota-switch" {
				card = e
			}
		}
		sp.mu.Unlock()
		if fb != nil && fb.Active {
			t.Fatalf("uninstalled fallback engine must not activate auto-switch: %+v", fb)
		}
		if card == nil {
			t.Fatal("expected one-click switch card")
		}
		for _, opt := range card.SwitchOptions {
			if opt.Kind == "codex" {
				t.Fatalf("uninstalled engine codex must not appear in one-click options: %+v", card.SwitchOptions)
			}
		}
	})
}

func TestQuotaOneClickSwitchWebFeishuAndLegacyPick(t *testing.T) {
	t.Run("quota-aware ranking and Web POST /api/super/router/recover", func(t *testing.T) {
		screen := "reply with calico reply if needed.\nThird-party quota reached.\n❯ \n"
		srv, sp, _, _ := newQuotaFallbackTestEnv(t, screen)
		// Seed cached QuotaSnapshot: Claude/GPT pool at 0%, Gemini pool at 100%, Codex at 80%.
		qm := newQuotaManager(sp.dir, sp.dir)
		qm.mu.Lock()
		qm.loaded = true
		qm.fetchedAt = time.Now()
		qm.snapshot = QuotaSnapshot{
			Agents: []AgentQuota{
				{
					Kind:   "agy",
					Status: "ok",
					Pools: []QuotaPool{
						{Group: "Claude", Models: []string{"claude-opus-4-6-thinking"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
						{Group: "Gemini", Models: []string{"gemini-4-neon-medium", "gemini-3-flash"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 100}}},
					},
				},
				{
					Kind:   "codex",
					Status: "ok",
					Pools:  []QuotaPool{{Group: "Codex", Windows: []QuotaWindow{{ID: "5h", RemainingPct: 80}}}},
				},
			},
		}
		qm.mu.Unlock()
		srv.quota = qm

		sp.mu.Lock()
		sp.st.Settings.RouterKind = "antigravity"
		sp.st.Settings.RouterModel = "claude-opus-4-6-thinking"
		trig := sp.ingestLocked("chat", mainThread, "you", "继续把单测补完", "", "", "e1")
		trig.Status = "delivered"
		trig.Targets = nil
		sp.routerTurnTriggers = []string{trig.ID}
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()

		sp.routerSettled(context.Background(), "w1:p1")

		sp.mu.Lock()
		var card *Entry
		for _, e := range sp.st.Entries {
			if e.Role == "calico" && e.Tone == "quota-switch" {
				card = e
			}
		}
		sp.mu.Unlock()
		if card == nil || len(card.SwitchOptions) < 2 {
			t.Fatalf("expected >=2 switch options, got %+v", card)
		}
		if card.SwitchOptions[0].Kind != "antigravity" || card.SwitchOptions[0].Model != "gemini-4-neon-medium" {
			t.Fatalf("top option should pick remaining-quota Gemini default, got %+v", card.SwitchOptions[0])
		}

		// Click option 0 via Web API POST /api/super/router/recover.
		rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/recover",
			`{"entry_id":"`+card.ID+`","option_index":0}`)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("recover status = %d body=%s", rec.Code, rec.Body.String())
		}
		body := decodeEngineBody(t, rec)
		if body["kind"] != "antigravity" || body["model"] != "gemini-4-neon-medium" {
			t.Fatalf("recover response = %#v", body)
		}
		waitRouterLaunchSettled(t, sp)

		sp.mu.Lock()
		gotSt := sp.st.Settings
		gotPick := card.Pick
		gotTrigStatus := trig.Status
		gotErr := sp.routerErr
		sp.mu.Unlock()

		if gotSt.RouterKind != "antigravity" || gotSt.RouterModel != "gemini-4-neon-medium" {
			t.Fatalf("settings not switched: %+v", gotSt)
		}
		if gotPick == nil || gotPick.State != "picked" {
			t.Fatalf("card not resolved on recover: %+v", gotPick)
		}
		if gotTrigStatus != "queued" {
			t.Fatalf("blocked trigger not re-queued on recover: status=%q", gotTrigStatus)
		}
		if gotErr != nil {
			t.Fatalf("routerErr not cleared on recover: %+v", gotErr)
		}
	})

	t.Run("Feishu card callback pick_opt executes one-click switch and resumes", func(t *testing.T) {
		screen := "reply with calico reply if needed.\nError: rate/usage limit reached\n❯ \n"
		_, sp, _, _ := newQuotaFallbackTestEnv(t, screen)
		sp.mu.Lock()
		sp.st.Settings.RouterKind = "antigravity"
		sp.st.Settings.RouterModel = "claude-opus-4-6-thinking"
		trig := sp.ingestLocked("chat", mainThread, "you", "飞书发来的任务", "", "", "e1")
		trig.Status = "delivered"
		trig.Targets = nil
		sp.routerTurnTriggers = []string{trig.ID}
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()

		sp.routerSettled(context.Background(), "w1:p1")

		sp.mu.Lock()
		var card *Entry
		for _, e := range sp.st.Entries {
			if e.Role == "calico" && e.Tone == "quota-switch" {
				card = e
			}
		}
		sp.mu.Unlock()
		if card == nil || len(card.SwitchOptions) < 2 {
			t.Fatalf("missing switch card: %+v", card)
		}
		// Pick option 1 (another installed engine, e.g. Claude or Codex) via Feishu card callback!
		wantOpt := card.SwitchOptions[1]
		fa := newFeishuAdapter(sp, nil)
		fa.mu.Lock()
		fa.activeCfg = FeishuConfig{AppID: "cli_test", AllowOpenIDs: []string{"ou_owner"}}
		fa.mu.Unlock()

		resp, err := fa.handleCardAction(context.Background(), &larkcallback.CardActionTriggerEvent{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_quota_switch_1"}},
			Event: &larkcallback.CardActionTriggerRequest{
				Operator: &larkcallback.Operator{OpenID: "ou_owner"},
				Context:  &larkcallback.Context{OpenChatID: "oc_chat_1", OpenMessageID: "om_msg_1"},
				Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": card.ID, "opt_idx": "1"}},
			},
		}, nil)
		if err != nil {
			t.Fatalf("handleCardAction: %v", err)
		}
		if resp == nil || resp.Toast == nil || resp.Toast.Type != "success" || resp.Card == nil {
			t.Fatalf("unexpected Feishu card response: %+v", resp)
		}
		waitRouterLaunchSettled(t, sp)

		sp.mu.Lock()
		gotKind := sp.st.Settings.RouterKind
		gotModel := sp.st.Settings.RouterModel
		gotTrigStatus := trig.Status
		gotPick := card.Pick
		sp.mu.Unlock()

		if gotKind != wantOpt.Kind || gotModel != wantOpt.Model {
			t.Fatalf("Feishu pick switched to %s/%s, want %s/%s", gotKind, gotModel, wantOpt.Kind, wantOpt.Model)
		}
		if gotTrigStatus != "queued" {
			t.Fatalf("blocked trigger status = %q, want queued", gotTrigStatus)
		}
		if gotPick == nil || gotPick.State != "picked" {
			t.Fatalf("card pick = %+v, want picked", gotPick)
		}
	})

	t.Run("legacy POST /api/super/say pick intercepts SwitchOptions cleanly", func(t *testing.T) {
		screen := "reply with calico reply if needed.\nError: insufficient_quota\n❯ \n"
		srv, sp, _, _ := newQuotaFallbackTestEnv(t, screen)
		sp.mu.Lock()
		sp.st.Settings.RouterKind = "antigravity"
		sp.st.Settings.RouterModel = "claude-opus-4-6-thinking"
		trig := sp.ingestLocked("chat", mainThread, "you", "旧客户端发来的消息", "", "", "e1")
		trig.Status = "delivered"
		trig.Targets = nil
		sp.routerTurnTriggers = []string{trig.ID}
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()

		sp.routerSettled(context.Background(), "w1:p1")

		sp.mu.Lock()
		var card *Entry
		for _, e := range sp.st.Entries {
			if e.Role == "calico" && e.Tone == "quota-switch" {
				card = e
			}
		}
		sp.mu.Unlock()
		if card == nil || len(card.SwitchOptions) == 0 {
			t.Fatal("missing switch card")
		}
		payload, _ := json.Marshal(map[string]any{
			"text": card.SwitchOptions[0].Label,
			"re":   card.ID,
			"pick": true,
		})
		rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/say", string(payload))
		if rec.Code != http.StatusOK {
			t.Fatalf("say pick status = %d body=%s", rec.Code, rec.Body.String())
		}
		body := decodeEngineBody(t, rec)
		if body["switched"] != true {
			t.Fatalf("expected switched=true from say pick, got %#v", body)
		}
		waitRouterLaunchSettled(t, sp)
		sp.mu.Lock()
		if trig.Status != "queued" {
			sp.mu.Unlock()
			t.Fatalf("blocked trigger not re-queued on say pick: %q", trig.Status)
		}
		sp.mu.Unlock()
	})
}

func TestSettingsRouterFallbackPersistenceAndValidation(t *testing.T) {
	t.Parallel()

	srv, sp := newHandoverTestSuper(t)
	srv.engineLookup = engineTestLookup("agy", "claude", "codex")

	// 1) Save valid fallback (with alias normalization "agy" -> "antigravity").
	rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/settings",
		`{"settings":{"router_kind":"claude","router_model":"opus","router_fallback_kind":"agy","router_fallback_model":"gemini-4-neon-medium","worker_kind":"claude","worker_cwd":"~"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("save settings status = %d body=%s", rec.Code, rec.Body.String())
	}
	var saved struct {
		Settings Settings `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Settings.RouterFallbackKind != "antigravity" || saved.Settings.RouterFallbackModel != "gemini-4-neon-medium" {
		t.Fatalf("saved fallback = %q/%q, want antigravity/gemini-4-neon-medium", saved.Settings.RouterFallbackKind, saved.Settings.RouterFallbackModel)
	}

	// 2) Active fallback stays active when editing an unrelated field (e.g. reply_chars).
	sp.mu.Lock()
	sp.setRouterFallbackLocked(&routerFallbackState{Active: true, AutoSwitchUsed: true, ToKind: "antigravity", ToModel: "gemini-4-neon-medium"})
	sp.mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/settings",
		`{"settings":{"router_kind":"claude","router_model":"opus","router_fallback_kind":"antigravity","router_fallback_model":"gemini-4-neon-medium","worker_kind":"claude","worker_cwd":"~","reply_chars":260}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("unrelated save status = %d", rec.Code)
	}
	sp.mu.Lock()
	if fb := sp.routerFallbackLocked(); fb == nil || !fb.Active {
		sp.mu.Unlock()
		t.Fatalf("unrelated settings edit must not clear active fallback: %+v", fb)
	}
	sp.mu.Unlock()

	// 3) Invalid fallback kind or empty kind clears both kind and model cleanly.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/settings",
		`{"settings":{"router_kind":"claude","router_model":"sonnet","router_fallback_kind":"invalid-engine","router_fallback_model":"foo","worker_kind":"claude","worker_cwd":"~"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("invalid fallback save status = %d", rec.Code)
	}
	saved.Settings = Settings{}
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Settings.RouterFallbackKind != "" || saved.Settings.RouterFallbackModel != "" {
		t.Fatalf("invalid fallback should clear both fields, got %q/%q", saved.Settings.RouterFallbackKind, saved.Settings.RouterFallbackModel)
	}
	// Changing primary router_model from opus -> sonnet clears active fallback.
	sp.mu.Lock()
	if fb := sp.routerFallbackLocked(); fb != nil {
		sp.mu.Unlock()
		t.Fatalf("primary model change should clear active fallback, got %+v", fb)
	}
	sp.mu.Unlock()

	waitRouterFilesSettled(t, sp.dir)
}

func TestRouterQuotaFallbackFrontendI18nAndCleanRoom(t *testing.T) {
	t.Parallel()

	root := filepath.Join("..", "..")
	read := func(rel string) string {
		b, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}

	readAll := func(rel string) string {
		b, err := readWebAllAppJS(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s app bundle: %v", rel, err)
		}
		return string(b)
	}

	appJS := readAll("web")
	appCSS := read("web/app.css")
	i18nJS := read("web/i18n.js")

	// 1) Frontend markers in web/.
	for _, marker := range []string{
		"function routerFallbackFieldHTML(",
		"function fillRouterFallback(",
		"/api/super/router/recover",
		"data-switch-opt-idx",
		"data-restore-primary",
	} {
		if !strings.Contains(appJS, marker) {
			t.Errorf("web/app.js missing marker %q", marker)
		}
	}
	for _, cssMarker := range []string{".set-fallback-row", ".chp-fallback-bar", ".chp-restore-btn"} {
		if !strings.Contains(appCSS, cssMarker) {
			t.Errorf("CSS marker %q missing in web/app.css", cssMarker)
		}
	}

	// 2) Bilingual key parity (each key once in D.zh and once in D.en).
	keys := []string{
		"set.routerFallbackLabel",
		"set.routerFallbackTitle",
		"set.routerFallbackOff",
		"set.routerFallbackOffSub",
		"set.routerFallbackHelp",
		"set.routerFallbackSameGroup",
		"set.routerFallbackOtherGroup",
		"set.routerFallbackDefaultModel",
		"set.routerFallbackEngineSub",
		"calico.quotaSwitchOk",
		"calico.quotaSwitchFailed",
		"calico.head.fallbackActive",
		"calico.head.fallbackRestore",
		"calico.head.fallbackRestoring",
		"calico.head.fallbackRestored",
	}
	for _, k := range keys {
		if n := strings.Count(i18nJS, `"`+k+`":`); n != 2 {
			t.Errorf("web/i18n.js key %q must appear twice (zh + en), got %d", k, n)
		}
	}

	// 3) Run Node.js VM tests for i18n localization + JS syntax + fallback helper logic.
	if _, err := exec.LookPath("node"); err == nil {
		script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");
const path = require("path");

const root = process.argv[1];
const i18nSrc = fs.readFileSync(path.join(root, "web/i18n.js"), "utf8");
const ctx = { window: {}, globalThis: {}, navigator: { language: "en-US" } };
ctx.window = ctx;
ctx.globalThis = ctx;
vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const I = ctx.CalicoI18n;
assert.ok(I && typeof I.localizeEventText === "function");

// Auto-fallback light notice EN localization (with and without reset time).
const autoZh = "原模型（Antigravity · claude-opus-4-6）额度已满（预计 4h 12m 后重置），已自动切至备用 Antigravity · gemini-4-neon-medium 并继续处理刚才的消息（原主模型偏好未改，随时可在顶栏切回）";
const autoEn = I.localizeEventText(autoZh, "en");
assert.ok(autoEn.includes("auto-switched to fallback Antigravity · gemini-4-neon-medium") && autoEn.includes("resets in 4h 12m"), autoEn);

// Unconfigured & fallback-exhausted card copy EN localization.
const cardZh = "当前模型（Antigravity · claude-opus-4-6）额度已满（预计 2h 后重置），已跳过重试以免空等。点下方按钮直接切换并继续处理刚才的消息：";
const cardEn = I.localizeEventText(cardZh, "en");
assert.ok(cardEn.includes("skipped retries") && cardEn.includes("resets in 2h"), cardEn);

const stopZh = "备用模型（Antigravity · gemini-4-neon-medium）额度也已满，已停止自动切换。点下方按钮换一个模型并继续处理刚才的消息：";
const stopEn = I.localizeEventText(stopZh, "en");
assert.ok(stopEn.includes("Fallback model") && stopEn.includes("auto-switch paused"), stopEn);

assert.strictEqual(I.localizeEventText("切到 Codex", "en"), "Switch to Codex");
assert.strictEqual(I.localizeEventText("切到 Claude 默认模型", "en"), "Switch to Claude default model");

// Extract and verify fallback encoder/decoder + settings HTML contract from web/app.js + web/app-panels.js.
const appSrc = require(path.resolve(root, "scripts/web-bundle.cjs")).readWebAllAppJS(root);
const mStart = appSrc.indexOf('const ROUTER_FALLBACK_SEP = "|";');
const mEnd = appSrc.indexOf("  function engineOverridesSectionHTML(", mStart);
assert.ok(mStart > 0 && mEnd > mStart, "could not locate fallback helpers block in web/app.js");
const helperEnd = appSrc.indexOf("  async function fillRouterFallback(", mStart);
const fieldStart = appSrc.indexOf("  function routerFallbackFieldHTML(", mStart);
const fieldEnd = appSrc.indexOf("\n  }", fieldStart) + 4;
const snippet = appSrc.slice(mStart, helperEnd) + "\n" + appSrc.slice(fieldStart, fieldEnd) + "\n;({ normRouterFallbackKind, encodeRouterFallback, parseRouterFallback, formatRouterFallbackLabel, routerFallbackModelBaseKey, routerFallbackFieldHTML })";
const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const tx = (k, def, vars) => I.t(k, vars) || def;
const fbCtx = {
  esc, tx, chpEngines: [], __S: { chpEngines: [] }, standalonePluginsFor: () => [], pluginLabelOf: (k) => k, pluginGlyphKey: () => "plugin", modelNameOf: (id) => id || "",
};
const fb = vm.runInNewContext(snippet, fbCtx, { filename: "fallback-helpers.js" });

assert.strictEqual(fb.encodeRouterFallback("", ""), "");
assert.strictEqual(fb.encodeRouterFallback("agy", "gemini-4-neon-medium"), "antigravity|gemini-4-neon-medium");
assert.deepStrictEqual({ ...fb.parseRouterFallback("") }, { kind: "", model: "" });
assert.deepStrictEqual({ ...fb.parseRouterFallback("antigravity|gemini-4-neon-medium") }, { kind: "antigravity", model: "gemini-4-neon-medium" });
assert.deepStrictEqual({ ...fb.parseRouterFallback("codex|") }, { kind: "codex", model: "" });
assert.strictEqual(fb.routerFallbackModelBaseKey("gemini-4-neon-medium"), "gemini-4-neon");
assert.strictEqual(fb.routerFallbackModelBaseKey("gemini-4-neon-high"), "gemini-4-neon");
assert.strictEqual(fb.routerFallbackModelBaseKey("gemini-4-neon-xhigh"), "gemini-4-neon");
assert.strictEqual(fb.routerFallbackModelBaseKey("Gemini 4 Neon (High)"), "gemini-4-neon");
assert.strictEqual(fb.routerFallbackModelBaseKey("claude-opus-4-6[1m]:thinking"), "claude-opus-4-6");
assert.strictEqual(fb.routerFallbackModelBaseKey("Claude Opus 4.6 (Thinking)"), "claude-opus-4-6");

// Verify fillRouterFallback excludes same-baseModel thinking variants and matching default.
const fillEnd = appSrc.indexOf("  function routerFallbackFieldHTML(", helperEnd);
assert.ok(fillEnd > helperEnd, "could not locate fillRouterFallback body");
const fillSnippet = appSrc.slice(mStart, fillEnd) + "\n;({ fillRouterFallback })";
const fillEnv = {
  esc,
  tx,
  chpEngines: [{ kind: "antigravity", label: "Antigravity" }, { kind: "codex", label: "Codex" }],
  chpEnginesLoaded: true,
  latestSettingsBase: { router_kind: "antigravity", router_model: "gemini-4-neon-medium" },
  __S: {
    chpEngines: [{ kind: "antigravity", label: "Antigravity" }, { kind: "codex", label: "Codex" }],
    chpEnginesLoaded: true,
    latestSettingsBase: { router_kind: "antigravity", router_model: "gemini-4-neon-medium" },
  },
  normModelKind: (k) => (k === "antigravity" ? "agy" : k),
  modelInfoResolved: {
    "agy@": {
      default: "gemini-4-neon-medium",
      models: [
        { id: "gemini-4-neon-medium", label: "Gemini 4 Neon (Medium)" },
        { id: "gemini-4-neon-high", label: "Gemini 4 Neon (High)" },
        { id: "gemini-4-neon-xhigh", label: "Gemini 4 Neon (XHigh)" },
        { id: "gemini-3-flash", label: "Gemini 3 Flash" },
        { id: "claude-opus-4-6-thinking", label: "Claude Opus 4.6 (Thinking)" },
        { id: "claude-opus-4-6-thinking-high", label: "Claude Opus 4.6 (High)" },
      ],
    },
  },
  standalonePluginsFor: () => [],
  pluginLabelOf: (k) => k,
  pluginGlyphKey: () => "plugin",
  catalogModelName: (m) => m.label || m.id, modelNameOf: (id) => id,
  syncPick: () => {},
};
const fillMod = vm.runInNewContext(fillSnippet, fillEnv, { filename: "fill-fallback.js" });
const fakeSel = { dataset: { value: "" }, value: "", innerHTML: "", isConnected: true };
const fakeForm = {
  router_kind: { value: "antigravity" },
  router_model: { value: "gemini-4-neon-medium", dataset: {} },
  router_fallback: fakeSel,
};
fillMod.fillRouterFallback(fakeForm);
assert.strictEqual(fakeSel.innerHTML.includes("gemini-4-neon-high"), false, "fallback select must exclude high thinking variant");
assert.strictEqual(fakeSel.innerHTML.includes("gemini-4-neon-xhigh"), false, "fallback select must exclude xhigh thinking variant");
assert.strictEqual(fakeSel.innerHTML.includes('value="antigravity|"'), false, "fallback select must exclude default option matching current baseModel");
assert.strictEqual(fakeSel.innerHTML.includes("claude-opus-4-6-thinking"), true, "fallback select keeps cross-pool model");
assert.strictEqual(fakeSel.innerHTML.includes("claude-opus-4-6-thinking-high"), false, "fallback select deduplicates effort variants of other models");
assert.strictEqual(fakeSel.innerHTML.includes('value="codex|"'), true, "fallback select keeps other engines");

// Verify default (off) settings row renders accessible label/for/id/aria-describedby and default off label.
I.setLang("zh", { persist: false, notify: false });
const htmlOffZh = fb.routerFallbackFieldHTML({ router_fallback_kind: "", router_fallback_model: "" });
assert.ok(htmlOffZh.includes('for="set-router-fallback"') && htmlOffZh.includes('id="set-router-fallback"'), "explicit label-select for/id association");
assert.ok(htmlOffZh.includes('aria-describedby="set-router-fallback-help"') && htmlOffZh.includes('id="set-router-fallback-help"'), "aria-describedby helper text");
assert.ok(htmlOffZh.includes("不自动切换（问我再切）"), "default ZH off option");
assert.ok(htmlOffZh.includes("备用模型"), "ZH label");

I.setLang("en", { persist: false, notify: false });
const htmlOffEn = fb.routerFallbackFieldHTML({ router_fallback_kind: "", router_fallback_model: "" });
assert.ok(htmlOffEn.includes("Fallback model") && htmlOffEn.includes("Don&#39;t auto-switch (ask first)"), "EN fallback row: " + htmlOffEn);
const htmlSetEn = fb.routerFallbackFieldHTML({ router_fallback_kind: "agy", router_fallback_model: "gemini-4-neon-medium" });
assert.ok(htmlSetEn.includes('value="antigravity|gemini-4-neon-medium"') && htmlSetEn.includes("Antigravity · gemini-4-neon-medium"), htmlSetEn);
`
		if out, err := runNodeScript(t, script, root); err != nil {
			t.Fatalf("node i18n test failed: %v\n%s", err, string(out))
		}
	}

}

func seedTestQuotaSnapshot(srv *Server, dir string, snap QuotaSnapshot, fetchedAt time.Time) {
	qm := newQuotaManager(dir, dir)
	qm.mu.Lock()
	qm.loaded = true
	qm.fetchedAt = fetchedAt
	qm.snapshot = snap
	qm.mu.Unlock()
	srv.quota = qm
}

func TestNormalizeModelBaseKeyAndResolveModelQuotaPool(t *testing.T) {
	t.Parallel()

	baseCases := map[string]string{
		"gemini-4-neon-medium":          "gemini-4-neon",
		"gemini-4-neon-high":            "gemini-4-neon",
		"gemini-4-neon-xhigh":           "gemini-4-neon",
		"Gemini 4 Neon (Medium)":        "gemini-4-neon",
		"Gemini 4 Neon (XHigh)":         "gemini-4-neon",
		"claude-opus-4-6-thinking":      "claude-opus-4-6",
		"claude-opus-4-6:thinking":      "claude-opus-4-6",
		"claude-opus-4-6[1m]":           "claude-opus-4-6",
		"claude-opus-4-6[1m]:thinking":  "claude-opus-4-6",
		"Claude Opus 4.6 (Thinking)":    "claude-opus-4-6",
		"Claude Opus 4.6 [1m] (High)":   "claude-opus-4-6",
		"gemini-3-flash-off":            "gemini-3-flash",
		"gemini-3-flash-none":           "gemini-3-flash",
		"gemini-3-flash-minimal":        "gemini-3-flash",
		"gemini-3-flash-low":            "gemini-3-flash",
		"gemini-3-flash-max":            "gemini-3-flash",
		"gemini-3-flash-ultra":          "gemini-3-flash",
		"gemini-3-flash-auto":           "gemini-3-flash",
		"openai/gpt-5.4 (high)":         "gpt-5-4",
		"gpt-5.3-codex-spark (minimal)": "gpt-5-3-codex-spark",
	}
	for in, want := range baseCases {
		if got := normalizeModelBaseKey(in); got != want {
			t.Errorf("normalizeModelBaseKey(%q) = %q, want %q", in, got, want)
		}
	}

	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	past := now.Add(-5 * time.Minute).Format(time.RFC3339)
	future := now.Add(2 * time.Hour).Format(time.RFC3339)

	snap := QuotaSnapshot{
		UpdatedAt: now.Format(time.RFC3339),
		Agents: []AgentQuota{
			{
				Kind:   "agy",
				Status: "ok",
				Pools: []QuotaPool{
					{
						Group:  "Gemini",
						Models: []string{"gemini-4-neon-medium", "gemini-3-flash"},
						Windows: []QuotaWindow{
							{ID: "5h", RemainingPct: 0, ResetsAt: &past}, // expired -> ignored
							{ID: "weekly", RemainingPct: 75, ResetsAt: &future},
						},
					},
					{
						Group:   "Claude / GPT",
						Models:  []string{"claude-opus-4-6-thinking"},
						Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0, ResetsAt: &future}},
					},
				},
			},
			{
				Kind:   "codex",
				Status: "ok",
				Pools: []QuotaPool{
					{Group: "", Windows: []QuotaWindow{{ID: "5h", RemainingPct: 80, ResetsAt: &future}}},
					{Group: "GPT-5.3-Codex-Spark", Models: []string{"gpt-5.3-codex-spark"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0, ResetsAt: &future}}},
				},
			},
		},
	}

	// Expired 0% window is ignored; sibling thinking effort hits the same Gemini pool.
	pk, pct, scoped := resolveModelQuotaPool(snap, true, "antigravity", "gemini-4-neon-xhigh", "Gemini 4 Neon (XHigh)", now)
	if pk != "snap:agy:#0" || pct != 75 || !scoped {
		t.Fatalf("agy gemini-4-neon-xhigh = (%q, %d, %v), want (snap:agy:#0, 75, true)", pk, pct, scoped)
	}
	// All-named-subpool engine with unknown model must NOT fall back to global min (0%).
	pk, pct, scoped = resolveModelQuotaPool(snap, true, "agy", "custom-model-high", "", now)
	if pk != "struct:agy:base:custom-model" || pct != -1 || scoped {
		t.Fatalf("agy unhit named subpools = (%q, %d, %v), want (struct:agy:base:custom-model, -1, false)", pk, pct, scoped)
	}
	// Empty model on all-named-subpool engine also refuses global min fallback.
	pk, pct, scoped = resolveModelQuotaPool(snap, true, "agy", "", "", now)
	if pct != -1 || scoped {
		t.Fatalf("agy empty model = (%q, %d, %v), want pct=-1 scoped=false", pk, pct, scoped)
	}
	// Codex default model maps to unscoped Pool 0 (80%), NOT Spark Pool 1 (0%).
	pk, pct, _ = resolveModelQuotaPool(snap, true, "codex", "gpt-5.4", "GPT-5.4", now)
	if pk != "snap:codex:#0" || pct != 80 {
		t.Fatalf("codex gpt-5.4 = (%q, %d), want (snap:codex:#0, 80)", pk, pct)
	}
	pk, pct, scoped = resolveModelQuotaPool(snap, true, "codex", "gpt-5.3-codex-spark", "", now)
	if pk != "snap:codex:#1" || pct != 0 || !scoped {
		t.Fatalf("codex spark = (%q, %d, %v), want (snap:codex:#1, 0, true)", pk, pct, scoped)
	}

	// Structural fallback without snapshot.
	if pk, pct, _ := resolveModelQuotaPool(QuotaSnapshot{}, false, "agy", "gemini-3-flash", "", now); pk != "struct:agy:gemini" || pct != -1 {
		t.Fatalf("struct agy gemini = (%q, %d)", pk, pct)
	}
	if pk, pct, _ := resolveModelQuotaPool(QuotaSnapshot{}, false, "agy", "claude-opus-4-6-thinking", "", now); pk != "struct:agy:third-party" || pct != -1 {
		t.Fatalf("struct agy third-party = (%q, %d)", pk, pct)
	}
	if pk, pct, _ := resolveModelQuotaPool(QuotaSnapshot{}, false, "claude", "opus", "", now); pk != "struct:claude:account" || pct != -1 {
		t.Fatalf("struct claude = (%q, %d)", pk, pct)
	}
	if pk, pct, _ := resolveModelQuotaPool(QuotaSnapshot{}, false, "cursor", "sonnet", "", now); pk != "struct:cursor:account" || pct != -1 {
		t.Fatalf("struct cursor = (%q, %d)", pk, pct)
	}
	if pk, pct, _ := resolveModelQuotaPool(QuotaSnapshot{}, false, "codex", "gpt-5.4", "", now); pk != "struct:codex:default" || pct != -1 {
		t.Fatalf("struct codex = (%q, %d)", pk, pct)
	}
	if pk, pct, _ := resolveModelQuotaPool(QuotaSnapshot{}, false, "custom-agent", "my-model-high", "", now); pk != "struct:custom-agent:base:my-model" || pct != -1 {
		t.Fatalf("struct other = (%q, %d)", pk, pct)
	}
}

func TestQuotaSwitchAgyPoolFilteringCrossPoolAndDualExhaustion(t *testing.T) {
	richAgyProbe := func(_ context.Context, canonKind string) *ModelInfo {
		switch canonKind {
		case "agy":
			return &ModelInfo{
				Kind:    "agy",
				Default: "gemini-4-neon-medium",
				Models: []ModelOpt{
					{ID: "gemini-4-neon-xhigh", Label: "Gemini 4 Neon (XHigh)"},
					{ID: "gemini-4-neon-high", Label: "Gemini 4 Neon (High)"},
					{ID: "gemini-4-neon-medium", Label: "Gemini 4 Neon (Medium)"},
					{ID: "gemini-3-flash", Label: "Gemini 3 Flash"},
					{ID: "claude-opus-4-6-thinking", Label: "Claude Opus 4.6 (Thinking)"},
					{ID: "claude-opus-4-6-thinking-high", Label: "Claude Opus 4.6 (High)"},
					{ID: "claude-sonnet-4-6-thinking", Label: "Claude Sonnet 4.6 (Thinking)"},
				},
			}
		case "codex":
			return &ModelInfo{Kind: "codex", Default: "gpt-5.4", Models: []ModelOpt{{ID: "gpt-5.4", Label: "GPT-5.4"}}}
		case "claude":
			return &ModelInfo{Kind: "claude", Default: "sonnet", Models: []ModelOpt{{ID: "sonnet", Label: "Sonnet"}}}
		default:
			return &ModelInfo{Kind: canonKind}
		}
	}

	t.Run("agy Gemini exhausted never recommends thinking variants or sibling Gemini; crosses to healthy sub-pool with baseModel dedup", func(t *testing.T) {
		for _, withSnap := range []bool{false, true} {
			name := "no-snapshot"
			if withSnap {
				name = "with-snapshot"
			}
			t.Run(name, func(t *testing.T) {
				srv, sp, _, _ := newQuotaFallbackTestEnv(t, "")
				sp.quotaModelProbe = richAgyProbe
				if withSnap {
					seedTestQuotaSnapshot(srv, sp.dir, QuotaSnapshot{
						UpdatedAt: time.Now().UTC().Format(time.RFC3339),
						Agents: []AgentQuota{
							{
								Kind:   "agy",
								Status: "ok",
								Pools: []QuotaPool{
									{Group: "Gemini", Models: []string{"gemini-4-neon-medium", "gemini-3-flash"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
									{Group: "Claude / GPT", Models: []string{"claude-opus-4-6-thinking", "claude-sonnet-4-6-thinking"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 90}}},
								},
							},
							{Kind: "codex", Status: "ok", Pools: []QuotaPool{{Group: "", Windows: []QuotaWindow{{ID: "5h", RemainingPct: 80}}}}},
						},
					}, time.Now())
				}

				opts := sp.buildQuotaSwitchOptions(
					context.Background(),
					"antigravity",
					"gemini-4-neon-medium",
					map[string]bool{routerTargetKey("antigravity", "gemini-4-neon-medium"): true},
					"Gemini quota reached. Resets in 2h.",
				)
				if len(opts) < 2 {
					t.Fatalf("expected >=2 options, got %+v", opts)
				}
				if opts[0].Kind != "antigravity" || !strings.Contains(opts[0].Model, "claude") {
					t.Fatalf("slot 1 should cross to healthy Claude/third-party sub-pool, got %+v (all=%+v)", opts[0], opts)
				}
				seenClaudeOpus := 0
				for _, opt := range opts {
					if opt.Kind == "antigravity" {
						if strings.Contains(strings.ToLower(opt.Model), "gemini") || opt.Model == "" {
							t.Fatalf("must never suggest Gemini thinking variant, sibling Gemini, or default model in exhausted Gemini pool: %+v", opts)
						}
						if normalizeModelBaseKey(opt.Model) == "claude-opus-4-6" {
							seenClaudeOpus++
						}
					}
				}
				if seenClaudeOpus > 1 {
					t.Fatalf("must deduplicate thinking variants by baseModel, got %+v", opts)
				}
			})
		}
	})

	t.Run("agy third-party exhausted deduplicates healthy Gemini thinking variants keeping best default representative", func(t *testing.T) {
		srv, sp, _, _ := newQuotaFallbackTestEnv(t, "")
		srv.engineLookup = engineTestLookup("agy", "codex") // 1 other engine -> up to 2 same-engine + 1 other
		sp.quotaModelProbe = richAgyProbe
		seedTestQuotaSnapshot(srv, sp.dir, QuotaSnapshot{
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
			Agents: []AgentQuota{
				{
					Kind:   "agy",
					Status: "ok",
					Pools: []QuotaPool{
						{Group: "Gemini", Models: []string{"gemini-4-neon-medium", "gemini-3-flash"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 100}}},
						{Group: "Claude / GPT", Models: []string{"claude-opus-4-6-thinking", "claude-sonnet-4-6-thinking"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
					},
				},
				{Kind: "codex", Status: "ok", Pools: []QuotaPool{{Group: "", Windows: []QuotaWindow{{ID: "5h", RemainingPct: 80}}}}},
			},
		}, time.Now())

		opts := sp.buildQuotaSwitchOptions(
			context.Background(),
			"antigravity",
			"claude-opus-4-6-thinking",
			map[string]bool{routerTargetKey("antigravity", "claude-opus-4-6-thinking"): true},
			"Third-party quota reached. Please switch to Gemini models.",
		)
		if len(opts) != 3 {
			t.Fatalf("expected 3 options (2 distinct Gemini baseModels + Codex), got %+v", opts)
		}
		if opts[0].Model != "gemini-4-neon-medium" {
			t.Fatalf("best gemini-4-neon representative should be default medium, got %+v", opts[0])
		}
		if opts[1].Model != "gemini-3-flash" {
			t.Fatalf("second same-engine option should be distinct baseModel gemini-3-flash (not -high/-xhigh), got %+v", opts[1])
		}
		if opts[2].Kind != "codex" {
			t.Fatalf("third option should be Codex, got %+v", opts[2])
		}
		for _, opt := range opts {
			if opt.Kind == "antigravity" && strings.Contains(strings.ToLower(opt.Model), "claude") {
				t.Fatalf("exhausted third-party sibling must be excluded: %+v", opts)
			}
		}
	})

	t.Run("agy both pools exhausted skips default-model fallback and jumps Slot 1 straight to Codex", func(t *testing.T) {
		srv, sp, _, _ := newQuotaFallbackTestEnv(t, "")
		srv.engineLookup = engineTestLookup("agy", "codex", "claude")
		sp.quotaModelProbe = richAgyProbe
		seedTestQuotaSnapshot(srv, sp.dir, QuotaSnapshot{
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
			Agents: []AgentQuota{
				{
					Kind:   "agy",
					Status: "ok",
					Pools: []QuotaPool{
						{Group: "Gemini", Models: []string{"gemini-4-neon-medium", "gemini-3-flash"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
						{Group: "Claude / GPT", Models: []string{"claude-opus-4-6-thinking"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
					},
				},
				{Kind: "codex", Status: "ok", Pools: []QuotaPool{{Group: "", Windows: []QuotaWindow{{ID: "5h", RemainingPct: 85}}}}},
				{Kind: "claude", Status: "ok", Pools: []QuotaPool{{Group: "", Windows: []QuotaWindow{{ID: "5h", RemainingPct: 60}}}}},
			},
		}, time.Now())

		opts := sp.buildQuotaSwitchOptions(
			context.Background(),
			"antigravity",
			"gemini-4-neon-medium",
			map[string]bool{
				routerTargetKey("antigravity", "gemini-4-neon-medium"):     true,
				routerTargetKey("antigravity", "claude-opus-4-6-thinking"): true,
			},
			"Quota reached",
		)
		if len(opts) < 1 {
			t.Fatalf("expected healthy other-engine options, got empty")
		}
		if opts[0].Kind != "codex" {
			t.Fatalf("Slot 1 must jump directly to healthiest other engine Codex, got %+v (all=%+v)", opts[0], opts)
		}
		for _, opt := range opts {
			if opt.Kind == "antigravity" {
				t.Fatalf("must NOT emit any antigravity option (including default model) when all agy pools are exhausted: %+v", opts)
			}
		}
	})
}

func TestQuotaSwitchClaudeAndCodexPoolBoundaries(t *testing.T) {
	t.Run("claude single account pool jumps directly to next healthy engine without sonnet/haiku/default", func(t *testing.T) {
		srv, sp, _, _ := newQuotaFallbackTestEnv(t, "")
		srv.engineLookup = engineTestLookup("claude", "codex", "agy")
		opts := sp.buildQuotaSwitchOptions(
			context.Background(),
			"claude",
			"opus",
			map[string]bool{routerTargetKey("claude", "opus"): true},
			"You've hit your 5-hour usage limit.",
		)
		if len(opts) == 0 {
			t.Fatal("expected other installed engines")
		}
		for _, opt := range opts {
			if opt.Kind == "claude" {
				t.Fatalf("claude shares one account pool; must NOT suggest sonnet/haiku/default: %+v", opts)
			}
		}
	})

	t.Run("codex without Spark sub-pool jumps directly to next healthy engine", func(t *testing.T) {
		srv, sp, _, _ := newQuotaFallbackTestEnv(t, "")
		srv.engineLookup = engineTestLookup("codex", "claude", "agy")
		sp.quotaModelProbe = func(_ context.Context, canonKind string) *ModelInfo {
			if canonKind == "codex" {
				return &ModelInfo{
					Kind:    "codex",
					Default: "gpt-5.4",
					Models: []ModelOpt{
						{ID: "gpt-5.4", Label: "GPT-5.4"},
						{ID: "gpt-5.4-high", Label: "GPT-5.4 (High)"},
						{ID: "gpt-5.3-codex", Label: "GPT-5.3 Codex"},
					},
				}
			}
			return &ModelInfo{Kind: canonKind}
		}
		opts := sp.buildQuotaSwitchOptions(
			context.Background(),
			"codex",
			"gpt-5.4",
			map[string]bool{routerTargetKey("codex", "gpt-5.4"): true},
			"You've hit your usage limit.",
		)
		if len(opts) == 0 {
			t.Fatal("expected other installed engines")
		}
		for _, opt := range opts {
			if opt.Kind == "codex" {
				t.Fatalf("codex single default pool must NOT suggest sibling or default codex model: %+v", opts)
			}
		}
	})

	t.Run("codex with healthy Spark sub-pool allows cross-pool switch to Spark while excluding default siblings", func(t *testing.T) {
		srv, sp, _, _ := newQuotaFallbackTestEnv(t, "")
		srv.engineLookup = engineTestLookup("codex", "claude")
		sp.quotaModelProbe = func(_ context.Context, canonKind string) *ModelInfo {
			if canonKind == "codex" {
				return &ModelInfo{
					Kind:    "codex",
					Default: "gpt-5.4",
					Models: []ModelOpt{
						{ID: "gpt-5.4", Label: "GPT-5.4"},
						{ID: "gpt-5.3-codex", Label: "GPT-5.3 Codex"},
						{ID: "gpt-5.3-codex-spark", Label: "GPT-5.3 Codex Spark"},
					},
				}
			}
			return &ModelInfo{Kind: canonKind}
		}
		seedTestQuotaSnapshot(srv, sp.dir, QuotaSnapshot{
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
			Agents: []AgentQuota{
				{
					Kind:   "codex",
					Status: "ok",
					Pools: []QuotaPool{
						{Group: "", Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
						{Group: "GPT-5.3-Codex-Spark", Models: []string{"gpt-5.3-codex-spark"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 90}}},
					},
				},
			},
		}, time.Now())

		opts := sp.buildQuotaSwitchOptions(
			context.Background(),
			"codex",
			"gpt-5.4",
			map[string]bool{routerTargetKey("codex", "gpt-5.4"): true},
			"You've hit your usage limit.",
		)
		if len(opts) < 2 || opts[0].Kind != "codex" || opts[0].Model != "gpt-5.3-codex-spark" {
			t.Fatalf("expected healthy Spark sub-pool as Slot 1, got %+v", opts)
		}
		for _, opt := range opts {
			if opt.Kind == "codex" && opt.Model == "gpt-5.3-codex" {
				t.Fatalf("default-pool sibling gpt-5.3-codex must be excluded: %+v", opts)
			}
		}
	})
}

func TestRouterQuotaCrossPoolGuardAndPendingConfig(t *testing.T) {
	oldWait := routerRetryWait
	routerRetryWait = []time.Duration{5 * time.Second, 10 * time.Second, 15 * time.Second}
	defer func() { routerRetryWait = oldWait }()

	t.Run("active agy Gemini does NOT trip on explicit third-party or Claude quota error", func(t *testing.T) {
		for _, screen := range []string{
			"reply with calico reply if needed.\nThird-party quota reached. Please switch to Gemini models.\n❯ \n",
			"reply with calico reply if needed.\nError: Claude quota limit reached. Resets in 2h.\n❯ \n",
			"reply with calico reply if needed.\nError: Claude quota reached; Gemini remains available.\n❯ \n",
			"reply with calico reply if needed.\nThird-party quota reached, using Gemini\n❯ \n",
		} {
			_, sp, _, _ := newQuotaFallbackTestEnv(t, screen)
			t.Cleanup(sp.cancelRouterRetry)
			sp.mu.Lock()
			sp.st.Settings.RouterKind = "antigravity"
			sp.st.Settings.RouterModel = "gemini-4-neon-medium"
			sp.setRouterLaunch(routerLaunchOf(sp.st.Settings))
			sp.routerAskedAt = time.Now().Add(-10 * time.Second)
			sp.mu.Unlock()

			sp.routerSettled(context.Background(), "w1:p1")

			sp.mu.Lock()
			retries := sp.routerRetries
			retrying := sp.routerRetrying
			fb := sp.routerFallbackLocked()
			var hasQuotaCard bool
			for _, e := range sp.st.Entries {
				if e.Role == "calico" && e.Tone == "quota-switch" {
					hasQuotaCard = true
				}
			}
			sp.mu.Unlock()

			if hasQuotaCard {
				t.Fatalf("must NOT emit quota-switch card for cross-pool error on healthy Gemini: %q", screen)
			}
			if fb != nil && len(fb.ExhaustedKeys) > 0 {
				t.Fatalf("must NOT mark Gemini exhausted: %+v", fb)
			}
			if retries != 1 || !retrying {
				t.Fatalf("expected downgrade to normal backoff retry (retries=1, retrying=true), got retries=%d retrying=%v", retries, retrying)
			}
		}
	})

	t.Run("fresh snapshot with healthy active sub-pool and 0% other sub-pool downgrades generic quota error to retry", func(t *testing.T) {
		screen := "reply with calico reply if needed.\nError: usage limit reached\n❯ \n"
		srv, sp, _, _ := newQuotaFallbackTestEnv(t, screen)
		t.Cleanup(sp.cancelRouterRetry)
		seedTestQuotaSnapshot(srv, sp.dir, QuotaSnapshot{
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
			Agents: []AgentQuota{
				{
					Kind:      "agy",
					Status:    "ok",
					UpdatedAt: time.Now().UTC().Format(time.RFC3339),
					Pools: []QuotaPool{
						{Group: "Gemini", Models: []string{"gemini-4-neon-medium"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 85}}},
						{Group: "Claude / GPT", Models: []string{"claude-opus-4-6-thinking"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
					},
				},
			},
		}, time.Now())

		sp.mu.Lock()
		sp.st.Settings.RouterKind = "antigravity"
		sp.st.Settings.RouterModel = "gemini-4-neon-medium"
		sp.setRouterLaunch(routerLaunchOf(sp.st.Settings))
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()

		sp.routerSettled(context.Background(), "w1:p1")

		sp.mu.Lock()
		retries := sp.routerRetries
		retrying := sp.routerRetrying
		var hasQuotaCard bool
		for _, e := range sp.st.Entries {
			if e.Role == "calico" && e.Tone == "quota-switch" {
				hasQuotaCard = true
			}
		}
		sp.mu.Unlock()
		if hasQuotaCard || retries != 1 || !retrying {
			t.Fatalf("expected silent backoff retry instead of false quota card: hasQuotaCard=%v retries=%d retrying=%v", hasQuotaCard, retries, retrying)
		}

		// When error explicitly names the active pool ("Gemini"), still short-circuit even if snapshot looks healthy.
		if !sp.confirmRouterQuotaErrorMatchesActivePool("antigravity", "gemini-4-neon-medium", "Gemini quota reached. Resets in 2h.") {
			t.Fatal("explicit error naming active Gemini pool must still be confirmed")
		}
		// Clause-level attribution: availability / fallback / usage mentions of Gemini
		// must NOT implicate active Gemini when another pool (or generic clause) is blamed.
		for _, msg := range []string{
			"Claude quota reached; Gemini remains available.",
			"Third-party quota reached, using Gemini",
			"Third-party quota reached; Gemini has 85% quota remaining.",
			"Claude quota exceeded; fallback to Gemini.",
			"Claude 额度已用完；Gemini 仍可用",
			"Usage limit reached; Gemini remains available.",
		} {
			if sp.confirmRouterQuotaErrorMatchesActivePool("antigravity", "gemini-4-neon-medium", msg) {
				t.Fatalf("healthy active Gemini must NOT match cross-pool/availability message (with snapshot): %q", msg)
			}
		}
		// Even without any cached quota snapshot, explicit other-pool exhaustion +
		// non-exhaustion mention of the active family must return false, while an
		// active-clause exhaustion still returns true.
		noSnapCases := []struct {
			kind  string
			model string
			msg   string
			want  bool
		}{
			{"antigravity", "gemini-4-neon-medium", "Gemini quota reached. Resets in 2h.", true},
			{"antigravity", "gemini-4-neon-medium", "Gemini 额度已满，预计 2小时 后重置", true},
			{"antigravity", "gemini-4-neon-medium", "Claude quota reached; Gemini remains available.", false},
			{"antigravity", "gemini-4-neon-medium", "Third-party quota reached, using Gemini", false},
			{"antigravity", "gemini-4-neon-medium", "Claude 额度已用完；Gemini 仍可用", false},
			{"antigravity", "claude-opus-4-6-thinking", "Third-party quota reached, using Gemini", true},
			{"antigravity", "claude-opus-4-6-thinking", "Claude quota reached; Gemini remains available.", true},
			{"antigravity", "claude-opus-4-6-thinking", "Gemini quota reached; Claude remains available.", false},
			{"codex", "gpt-5.4", "Codex Spark quota reached; GPT-5.4 remains available.", false},
			{"codex", "gpt-5.4", "GPT-5.4 quota reached. Resets in 2h.", true},
		}
		for _, tc := range noSnapCases {
			if got := quotaErrorMatchesActivePool(QuotaSnapshot{}, false, tc.kind, tc.model, tc.msg, time.Now()); got != tc.want {
				t.Fatalf("quotaErrorMatchesActivePool(no-snap, %s/%s, %q) = %v, want %v", tc.kind, tc.model, tc.msg, got, tc.want)
			}
		}
		// When snapshot is stale, do NOT suppress generic quota error.
		seedTestQuotaSnapshot(srv, sp.dir, QuotaSnapshot{
			UpdatedAt: time.Now().Add(-20 * time.Minute).UTC().Format(time.RFC3339),
			Agents: []AgentQuota{
				{
					Kind:      "agy",
					Status:    "ok",
					UpdatedAt: time.Now().Add(-20 * time.Minute).UTC().Format(time.RFC3339),
					Pools: []QuotaPool{
						{Group: "Gemini", Models: []string{"gemini-4-neon-medium"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 85}}},
						{Group: "Claude / GPT", Models: []string{"claude-opus-4-6-thinking"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
					},
				},
			},
		}, time.Now().Add(-20*time.Minute))
		if !sp.confirmRouterQuotaErrorMatchesActivePool("antigravity", "gemini-4-neon-medium", "Error: usage limit reached") {
			t.Fatal("stale snapshot must NOT suppress generic quota exhaustion")
		}
	})

	t.Run("pending settings edit does NOT mislabel healthy pending model; attributes exhaustion to live running launch/run model", func(t *testing.T) {
		screen := "reply with calico reply if needed.\nThird-party quota reached. Please switch to Gemini models.\n❯ \n"
		_, sp, _, _ := newQuotaFallbackTestEnv(t, screen)
		sp.mu.Lock()
		// Live running router is claude-opus-4-6-thinking; user edited Settings to pending gemini-4-neon-medium.
		sp.setRouterLaunch(routerLaunchConfig{Kind: "agy", Model: "claude-opus-4-6-thinking"})
		sp.st.Settings.RouterKind = "antigravity"
		sp.st.Settings.RouterModel = "gemini-4-neon-medium"
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()

		sp.routerSettled(context.Background(), "w1:p1")

		sp.mu.Lock()
		fb := sp.routerFallbackLocked().clone()
		var card *Entry
		for _, e := range sp.st.Entries {
			if e.Role == "calico" && e.Tone == "quota-switch" {
				card = e
			}
		}
		sp.mu.Unlock()

		if card == nil {
			t.Fatal("expected quota-switch card for live exhausted claude-opus-4-6-thinking")
		}
		if !strings.Contains(card.Text, "claude-opus-4-6-thinking") {
			t.Fatalf("card should attribute exhaustion to live running model, got %q", card.Text)
		}
		if fb == nil || !fb.hasExhausted(routerTargetKey("antigravity", "claude-opus-4-6-thinking")) {
			t.Fatalf("live model must be marked exhausted, got %+v", fb)
		}
		if fb.hasExhausted(routerTargetKey("antigravity", "gemini-4-neon-medium")) {
			t.Fatalf("pending healthy gemini-4-neon-medium must NOT be marked exhausted: %+v", fb)
		}
		if len(card.SwitchOptions) == 0 || card.SwitchOptions[0].Model != "gemini-4-neon-medium" {
			t.Fatalf("healthy pending gemini-4-neon-medium should remain available as Slot 1, got %+v", card.SwitchOptions)
		}
	})
	t.Run("normal router analysis prose mentioning weekly limit or available Gemini never triggers routerScreenError or quota fallback", func(t *testing.T) {
		for _, screen := range []string{
			"reply with calico reply if needed.\n● Checked quota: Gemini weekly limit at 67% remaining.\n❯ \n",
			"reply with calico reply if needed.\n● Checked quota pools:\n  Claude quota reached; Gemini remains available.\n  Gemini weekly limit at 67% remaining.\n❯ \n",
			"reply with calico reply if needed.\nGemini weekly limit at 67% remaining\n❯ \n",
			"reply with calico reply if needed.\nClaude quota reached; Gemini remains available\n❯ \n",
			"Third-party quota reached. Please switch to Gemini models.\n● Finished check — all workers healthy.\n❯ \n",
		} {
			if got := routerScreenError(screen); got != "" {
				t.Fatalf("routerScreenError falsely matched normal reply screen %q: got %q", screen, got)
			}
			_, sp, _, _ := newQuotaFallbackTestEnv(t, screen)
			t.Cleanup(sp.cancelRouterRetry)
			sp.mu.Lock()
			sp.st.Settings.RouterKind = "antigravity"
			sp.st.Settings.RouterModel = "gemini-4-neon-medium"
			sp.setRouterLaunch(routerLaunchOf(sp.st.Settings))
			sp.routerAskedAt = time.Now().Add(-10 * time.Second)
			sp.mu.Unlock()

			sp.routerSettled(context.Background(), "w1:p1")

			sp.mu.Lock()
			retries := sp.routerRetries
			retrying := sp.routerRetrying
			rErr := sp.routerErr
			fb := sp.routerFallbackLocked()
			entries := len(sp.st.Entries)
			sp.mu.Unlock()

			if retries != 0 || retrying || rErr != nil || entries != 0 || (fb != nil && (fb.Active || len(fb.ExhaustedKeys) > 0)) {
				t.Fatalf("normal quota prose must stay completely silent on screen %q: retries=%d retrying=%v err=%+v fb=%+v entries=%d",
					screen, retries, retrying, rErr, fb, entries)
			}
		}
	})

	t.Run("handleRouterQuotaExhausted logs single-line truncated rawErr at entry", func(t *testing.T) {
		_, sp, _, _ := newQuotaFallbackTestEnv(t, "")
		sp.mu.Lock()
		sp.st.Settings.RouterKind = "antigravity"
		sp.st.Settings.RouterModel = "gemini-4-neon-medium"
		sp.setRouterLaunch(routerLaunchOf(sp.st.Settings))
		sp.mu.Unlock()

		var logMu sync.Mutex
		var logBuf bytes.Buffer
		origOut := log.Writer()
		log.SetOutput(quotaTestSyncWriter{mu: &logMu, buf: &logBuf})
		t.Cleanup(func() { log.SetOutput(origOut) })

		longRaw := "Gemini quota reached.\nResets in 2h.\t" + strings.Repeat("detail ", 60)
		sp.handleRouterQuotaExhausted(context.Background(), "w1:p1", longRaw, quotaResetHint{Text: "2h"})

		logMu.Lock()
		out := logBuf.String()
		logMu.Unlock()

		if !strings.Contains(out, "router quota exhausted (antigravity/gemini-4-neon-medium, reset=\"2h\"): rawErr=\"Gemini quota reached. Resets in 2h.") {
			t.Fatalf("missing single-line rawErr entry log: %s", out)
		}
		if !strings.Contains(out, " …\"") {
			t.Fatalf("expected long rawErr to be truncated cleanly in log: %s", out)
		}
	})
}

type quotaTestSyncWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w quotaTestSyncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func TestRouterQuotaAutoFallbackBlocksSamePoolSwitch(t *testing.T) {
	cases := []struct {
		name       string
		kind       string
		model      string
		fbKind     string
		fbModel    string
		screen     string
		wantAutoSw bool
	}{
		{
			name:       "agy gemini-medium to gemini-high blocked (same base and pool)",
			kind:       "antigravity",
			model:      "gemini-4-neon-medium",
			fbKind:     "antigravity",
			fbModel:    "gemini-4-neon-high",
			screen:     "reply with calico reply if needed.\nGemini quota reached.\n❯ \n",
			wantAutoSw: false,
		},
		{
			name:       "agy gemini-medium to gemini-3-flash blocked (same Gemini pool)",
			kind:       "antigravity",
			model:      "gemini-4-neon-medium",
			fbKind:     "antigravity",
			fbModel:    "gemini-3-flash",
			screen:     "reply with calico reply if needed.\nGemini quota reached.\n❯ \n",
			wantAutoSw: false,
		},
		{
			name:       "agy gemini-medium to agy default model blocked (default is gemini-medium)",
			kind:       "antigravity",
			model:      "gemini-4-neon-medium",
			fbKind:     "antigravity",
			fbModel:    "",
			screen:     "reply with calico reply if needed.\nGemini quota reached.\n❯ \n",
			wantAutoSw: false,
		},
		{
			name:       "claude opus to claude sonnet blocked (same account pool)",
			kind:       "claude",
			model:      "opus",
			fbKind:     "claude",
			fbModel:    "sonnet",
			screen:     "reply with calico reply if needed.\nYou've hit your usage limit.\n❯ \n",
			wantAutoSw: false,
		},
		{
			name:       "codex gpt-5.4 to codex gpt-5.3-codex blocked (same default pool)",
			kind:       "codex",
			model:      "gpt-5.4",
			fbKind:     "codex",
			fbModel:    "gpt-5.3-codex",
			screen:     "reply with calico reply if needed.\nYou've hit your usage limit.\n❯ \n",
			wantAutoSw: false,
		},
		{
			name:       "agy gemini-medium to agy claude-opus allowed (distinct sub-pool)",
			kind:       "antigravity",
			model:      "gemini-4-neon-medium",
			fbKind:     "antigravity",
			fbModel:    "claude-opus-4-6-thinking",
			screen:     "reply with calico reply if needed.\nGemini quota reached.\n❯ \n",
			wantAutoSw: true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			_, sp, _, _ := newQuotaFallbackTestEnv(t, tc.screen)
			sp.mu.Lock()
			sp.st.Settings.RouterKind = tc.kind
			sp.st.Settings.RouterModel = tc.model
			sp.st.Settings.RouterFallbackKind = tc.fbKind
			sp.st.Settings.RouterFallbackModel = tc.fbModel
			sp.routerAskedAt = time.Now().Add(-10 * time.Second)
			sp.mu.Unlock()

			sp.routerSettled(context.Background(), "w1:p1")
			waitRouterLaunchSettled(t, sp)

			sp.mu.Lock()
			fb := sp.routerFallbackLocked().clone()
			var hasCard bool
			for _, e := range sp.st.Entries {
				if e.Role == "calico" && e.Tone == "quota-switch" {
					hasCard = true
				}
			}
			sp.mu.Unlock()

			gotActive := fb != nil && fb.Active
			if gotActive != tc.wantAutoSw {
				t.Fatalf("autoSwitch active=%v, want %v (fb=%+v)", gotActive, tc.wantAutoSw, fb)
			}
			if !tc.wantAutoSw && !hasCard {
				t.Fatal("blocked same-pool auto-fallback must fall through to one-click switch card")
			}
		})
	}
}

func TestQuotaSwitchOtherEngineMultiPoolHealthyRetention(t *testing.T) {
	t.Run("multi-pool agy with healthy default Gemini pool and 0% Claude pool is retained", func(t *testing.T) {
		srv, sp, _, _ := newQuotaFallbackTestEnv(t, "")
		srv.engineLookup = engineTestLookup("claude", "agy", "codex")
		seedTestQuotaSnapshot(srv, sp.dir, QuotaSnapshot{
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
			Agents: []AgentQuota{
				{
					Kind:   "agy",
					Status: "ok",
					Pools: []QuotaPool{
						{Group: "Claude / GPT", Models: []string{"claude-opus-4-6-thinking"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
						{Group: "Gemini", Models: []string{"gemini-4-neon-medium"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 100}}},
					},
				},
				{
					Kind:   "codex",
					Status: "ok",
					Pools: []QuotaPool{
						{Group: "", Windows: []QuotaWindow{{ID: "5h", RemainingPct: 80}}},
						{Group: "GPT-5.3-Codex-Spark", Models: []string{"gpt-5.3-codex-spark"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
					},
				},
			},
		}, time.Now())

		opts := sp.buildQuotaSwitchOptions(
			context.Background(),
			"claude",
			"opus",
			map[string]bool{routerTargetKey("claude", "opus"): true},
			"You've hit your usage limit.",
		)
		hasAgy, hasCodex := false, false
		for _, opt := range opts {
			if opt.Kind == "antigravity" {
				hasAgy = true
			}
			if opt.Kind == "codex" {
				hasCodex = true
			}
		}
		if !hasAgy || !hasCodex {
			t.Fatalf("both multi-pool engines with healthy default/active sub-pools must be retained, got %+v", opts)
		}
	})

	t.Run("multi-pool agy without default model uses max active sub-pool remaining pct", func(t *testing.T) {
		srv, sp, _, _ := newQuotaFallbackTestEnv(t, "")
		srv.engineLookup = engineTestLookup("claude", "agy")
		sp.quotaModelProbe = func(_ context.Context, canonKind string) *ModelInfo {
			return &ModelInfo{Kind: canonKind} // no Default set
		}
		seedTestQuotaSnapshot(srv, sp.dir, QuotaSnapshot{
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
			Agents: []AgentQuota{
				{
					Kind:   "agy",
					Status: "ok",
					Pools: []QuotaPool{
						{Group: "Claude / GPT", Models: []string{"claude-opus-4-6-thinking"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
						{Group: "Gemini", Models: []string{"gemini-4-neon-medium"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 95}}},
					},
				},
			},
		}, time.Now())

		opts := sp.buildQuotaSwitchOptions(
			context.Background(),
			"claude",
			"opus",
			map[string]bool{routerTargetKey("claude", "opus"): true},
			"You've hit your usage limit.",
		)
		if len(opts) != 1 || opts[0].Kind != "antigravity" {
			t.Fatalf("expected antigravity retained via max valid sub-pool pct (95%%), got %+v", opts)
		}

		// When ALL sub-pools are 0%, antigravity IS excluded.
		seedTestQuotaSnapshot(srv, sp.dir, QuotaSnapshot{
			UpdatedAt: time.Now().UTC().Format(time.RFC3339),
			Agents: []AgentQuota{
				{
					Kind:   "agy",
					Status: "ok",
					Pools: []QuotaPool{
						{Group: "Claude / GPT", Models: []string{"claude-opus-4-6-thinking"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
						{Group: "Gemini", Models: []string{"gemini-4-neon-medium"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
					},
				},
			},
		}, time.Now())
		optsAllZero := sp.buildQuotaSwitchOptions(
			context.Background(),
			"claude",
			"opus",
			map[string]bool{routerTargetKey("claude", "opus"): true},
			"You've hit your usage limit.",
		)
		if len(optsAllZero) != 0 {
			t.Fatalf("engine with ALL sub-pools at 0%% must be excluded, got %+v", optsAllZero)
		}
	})
}

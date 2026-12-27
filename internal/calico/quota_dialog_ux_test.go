package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const agyQuotaLimitMenuScreen = "Quota limit reached\n" +
	"You have reached your Google AI Ultra quota limit for Gemini 3.1 Pro.\n\n" +
	"❯ 1. Add AI credits\n" +
	"  2. Switch model\n" +
	"  3. Not now\n" +
	"  4. Wait until quota resets (3h 42m)\n\n" +
	"↑/↓ to navigate · Enter to confirm · Esc to cancel"

const agyQuotaCursorFramedScreen = "╭──────────────────────────────────────────────────╮\n" +
	"│ Quota limit reached                              │\n" +
	"│                                                  │\n" +
	"│ You have reached your quota limit for this model │\n" +
	"│                                                  │\n" +
	"│ ❯ Add AI credits                                 │\n" +
	"│   Switch model                                   │\n" +
	"│   Not now                                        │\n" +
	"│   Wait until quota resets (in 2h 15m)            │\n" +
	"│                                                  │\n" +
	"│ ↑/↓ to navigate · Enter to select · Esc to close │\n" +
	"╰──────────────────────────────────────────────────╯"

const agyQuotaCursorNoHintScreen = "Quota limit reached\n" +
	"You have reached your Google AI Ultra quota limit.\n\n" +
	"❯ Add AI credits\n" +
	"  Switch model\n" +
	"  Not now\n" +
	"  Wait until quota resets in 45m"

func TestDetectQuotaExhaustedDialogMatrix(t *testing.T) {
	t.Parallel()

	positives := []struct {
		name        string
		screen      string
		wantReason  string
		wantReset   string
		wantClock   bool
		wantDismiss string
	}{
		{
			name:        "antigravity_numbered_google_ai_ultra",
			screen:      agyQuotaLimitMenuScreen,
			wantReason:  "Quota limit reached",
			wantReset:   "3h 42m",
			wantDismiss: "Not now",
		},
		{
			name:        "antigravity_cursor_framed",
			screen:      agyQuotaCursorFramedScreen,
			wantReason:  "Quota limit reached",
			wantReset:   "2h 15m",
			wantDismiss: "Not now",
		},
		{
			name:        "antigravity_cursor_without_hint",
			screen:      agyQuotaCursorNoHintScreen,
			wantReason:  "Quota limit reached",
			wantReset:   "45m",
			wantDismiss: "Not now",
		},
		{
			name: "antigravity_option_desc_clock_reset",
			screen: "Quota limit reached\n\n" +
				"❯ 1. Add AI credits\n" +
				"     Purchase credits to continue immediately\n" +
				"  2. Switch model\n" +
				"     Continue with another available model\n" +
				"  3. Not now\n" +
				"     Dismiss and return to prompt\n" +
				"  4. Wait until quota resets\n" +
				"     Resets at 15:00 UTC\n\n" +
				"Enter to confirm · Esc to cancel",
			wantReason:  "Quota limit reached",
			wantReset:   "15:00 UTC",
			wantClock:   true,
			wantDismiss: "Not now",
		},
		{
			name: "claude_usage_limit_menu_esc_fallback",
			screen: "You've hit your 5-hour limit · resets 3pm UTC\n\n" +
				"❯ 1. Stop and wait for limit to reset\n" +
				"  2. Switch to Haiku 4.5\n" +
				"  3. Add extra usage\n\n" +
				"Enter to confirm · Esc to cancel",
			wantReason:  "You've hit your 5-hour limit · resets 3pm UTC",
			wantReset:   "3pm UTC",
			wantClock:   true,
			wantDismiss: "",
		},
		{
			name: "codex_usage_limit_menu",
			screen: "You've hit your usage limit. Resets in 2h 30m.\n\n" +
				"❯ 1. Upgrade to Pro\n" +
				"  2. Switch model\n" +
				"  3. Not now\n\n" +
				"Enter to confirm · Esc to cancel",
			wantReason:  "You've hit your usage limit. Resets in 2h 30m.",
			wantReset:   "2h 30m",
			wantDismiss: "Not now",
		},
		{
			name: "zh_quota_exhausted_menu",
			screen: "额度已耗尽（预计 2小时30分钟 后重置）\n\n" +
				"❯ 1. 切换模型\n" +
				"  2. 购买额度\n" +
				"  3. 暂不处理\n\n" +
				"Enter to confirm · Esc to cancel",
			wantReason:  "额度已耗尽（预计 2小时30分钟 后重置）",
			wantReset:   "2小时30分钟",
			wantDismiss: "暂不处理",
		},
		{
			name: "model_fallback_choice_with_model_context",
			screen: "Quota limit reached\n" +
				"You have reached your Google AI Ultra quota limit for Gemini 3.1 Pro.\n\n" +
				"❯ 1. Fall back to Gemini Flash\n" +
				"  2. Not now\n\n" +
				"Enter to confirm · Esc to cancel",
			wantReason:  "Quota limit reached",
			wantReset:   "",
			wantDismiss: "Not now",
		},
	}

	for _, tc := range positives {
		t.Run("positive/"+tc.name, func(t *testing.T) {
			dlg, ok := detectQuotaExhaustedDialog(tc.screen, cliAuthDetectOptions{})
			if !ok {
				t.Fatalf("detectQuotaExhaustedDialog() = false, want true")
			}
			if dlg.Reason != tc.wantReason {
				t.Errorf("Reason = %q, want %q", dlg.Reason, tc.wantReason)
			}
			if tc.name == "antigravity_numbered_google_ai_ultra" || tc.name == "model_fallback_choice_with_model_context" {
				if !strings.Contains(dlg.Context, "Gemini 3.1 Pro") {
					t.Errorf("Context = %q, want full multi-line snippet including model name", dlg.Context)
				}
			}
			if dlg.ResetHint.Text != tc.wantReset || dlg.ResetHint.IsClock != tc.wantClock {
				t.Errorf("ResetHint = %+v, want {Text:%q IsClock:%v}", dlg.ResetHint, tc.wantReset, tc.wantClock)
			}
			if tc.wantDismiss == "" {
				if dlg.DismissChoice != nil {
					t.Errorf("DismissChoice = %+v, want nil (Esc fallback)", dlg.DismissChoice)
				}
			} else {
				if dlg.DismissChoice == nil || !strings.HasPrefix(dlg.DismissChoice.Label, tc.wantDismiss) {
					t.Errorf("DismissChoice = %+v, want label starting with %q", dlg.DismissChoice, tc.wantDismiss)
				}
			}
		})
	}

	negatives := []struct {
		name   string
		screen string
		opts   cliAuthDetectOptions
	}{
		{
			name: "ask_before_tool_command_mentioning_quota_limit",
			screen: "Run this command?\n" +
				"  rg \"Quota limit reached\" internal/calico/\n\n" +
				"❯ 1. Yes, run command\n" +
				"  2. Yes, and always allow in this conversation\n" +
				"  3. No\n\n" +
				"Enter to confirm · Esc to cancel",
		},
		{
			name: "ask_before_tool_proceed_mentioning_quota",
			screen: "Do you want to proceed?\n" +
				"Edit worker_error.go: Quota limit reached handler\n\n" +
				"❯ 1. Yes\n" +
				"  2. Yes, and don't ask again\n" +
				"  3. No\n\n" +
				"Enter to confirm · Esc to cancel",
		},
		{
			name: "folder_trust_dialog_with_quota_path",
			screen: "Do you trust the contents of this directory?\n" +
				"/tmp/quota-limit-reached\n\n" +
				"❯ 1. Yes, I trust this folder\n" +
				"  2. No, quit\n\n" +
				"Enter to confirm · Esc to cancel",
		},
		{
			name: "codex_hooks_review_dialog",
			screen: "Hooks need review\n" +
				"Quota limit reached hook script detected.\n\n" +
				"❯ 1. Continue without trusting\n" +
				"  2. Review hooks\n\n" +
				"Enter to confirm · Esc to cancel",
		},
		{
			name: "interrogative_human_design_question",
			screen: "How should we handle Quota limit reached?\n\n" +
				"❯ 1. Switch model\n" +
				"  2. Not now\n\n" +
				"Enter to confirm · Esc to cancel",
		},
		{
			name: "meta_design_prose_not_real_quota_wall",
			screen: "Design choice for Quota limit reached dialog\n\n" +
				"❯ 1. Switch model\n" +
				"  2. Not now\n\n" +
				"Enter to confirm · Esc to cancel",
		},
		{
			name: "negated_quota_status",
			screen: "No usage limit reached · 80% remaining\n\n" +
				"❯ 1. Switch model\n" +
				"  2. Not now\n\n" +
				"Enter to confirm · Esc to cancel",
		},
		{
			name: "idle_prompt_below_quoted_menu",
			screen: "Quota limit reached\n" +
				"❯ 1. Add AI credits\n" +
				"  2. Switch model\n" +
				"  3. Not now\n" +
				"❯ ",
		},
		{
			name: "transient_rpm_burst",
			screen: "Rate limit reached: requests per minute, try again in 5s\n\n" +
				"❯ 1. Switch model\n" +
				"  2. Not now\n\n" +
				"Enter to confirm · Esc to cancel",
		},
		{
			name: "worker_task_brief_echo_ignored",
			screen: "Quota limit reached — add regression test\n\n" +
				"❯ 1. Switch model\n" +
				"  2. Not now\n\n" +
				"Enter to confirm · Esc to cancel",
			opts: cliAuthDetectOptions{IgnoreSpans: []string{"Quota limit reached — add regression test"}},
		},
		{
			name: "multiline_business_prompt_daily_limit_switch_to_prod",
			screen: "Customer hit the daily limit for CSV exports.\n" +
				"Should we switch the job to prod or cancel?\n\n" +
				"❯ 1. Switch to prod\n" +
				"  2. Cancel\n\n" +
				"Enter to confirm · Esc to cancel",
		},
		{
			name: "declarative_daily_limit_switch_to_prod_without_question_mark",
			screen: "Daily limit reached on staging pipeline.\n" +
				"Select target environment:\n\n" +
				"❯ 1. Switch to prod\n" +
				"  2. Cancel\n\n" +
				"Enter to confirm · Esc to cancel",
		},
		{
			name: "daily_limit_fallback_to_cache_rejected",
			screen: "Daily limit exceeded on upstream API.\n\n" +
				"❯ 1. Fall back to cache\n" +
				"  2. Cancel\n\n" +
				"Enter to confirm · Esc to cancel",
		},
		{
			name: "multiline_question_vetoes_even_with_model_switch_choice",
			screen: "API daily limit exceeded on staging.\n" +
				"Which target should this benchmark use?\n\n" +
				"❯ 1. Switch to Gemini Flash\n" +
				"  2. Cancel\n\n" +
				"Enter to confirm · Esc to cancel",
		},
		{
			name: "multiselect_checkbox_tab_vetoes_whole_dialog",
			screen: "☐ Scope   ☐ Quota\n" +
				"API daily limit reached on staging\n\n" +
				"❯ 1. Switch to Gemini Flash\n" +
				"  2. Cancel\n\n" +
				"Enter to confirm · Esc to cancel",
		},
	}

	for _, tc := range negatives {
		t.Run("negative/"+tc.name, func(t *testing.T) {
			if dlg, ok := detectQuotaExhaustedDialog(tc.screen, tc.opts); ok {
				t.Fatalf("detectQuotaExhaustedDialog() unexpectedly matched: %+v", dlg)
			}
		})
	}
}

type quotaDialogMockPane struct {
	name     string
	paneID   string
	wsID     string
	kind     string
	status   string
	cwd      string
	screen   string
	revision uint64
}

type quotaDialogSentKey struct {
	paneID string
	keys   []string
	text   string
}

type quotaDialogMockHerdr struct {
	mu     sync.Mutex
	panes  []*quotaDialogMockPane
	sent   []quotaDialogSentKey
	onSend func(p *quotaDialogMockPane, keys []string, text string)
}

func (m *quotaDialogMockHerdr) set(name, status, screen string, rev uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.panes {
		if p.name == name {
			p.status = status
			p.screen = screen
			p.revision = rev
			return
		}
	}
}

func (m *quotaDialogMockHerdr) sentLog() []quotaDialogSentKey {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]quotaDialogSentKey, len(m.sent))
	copy(out, m.sent)
	return out
}

func newQuotaDialogTestEnv(t *testing.T, initial []quotaDialogMockPane, startNow time.Time, askPermissions bool) (*Server, *Super, *quotaDialogMockHerdr, func(time.Time)) {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	mock := &quotaDialogMockHerdr{}
	for i := range initial {
		cp := initial[i]
		mock.panes = append(mock.panes, &cp)
	}

	h := newHerdr(filepath.Join(dir, "mock.sock"), "hub", dir)
	h.local.conn = &herdrConn{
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

				mock.mu.Lock()
				var res any
				var rpcErr map[string]any
				switch req.Method {
				case "agent.list":
					agents := make([]map[string]any, 0, len(mock.panes))
					for _, p := range mock.panes {
						agents = append(agents, map[string]any{
							"pane_id":           p.paneID,
							"workspace_id":      p.wsID,
							"name":              p.name,
							"agent":             p.kind,
							"agent_status":      p.status,
							"interactive_ready": p.status == "idle" || p.status == "done",
							"cwd":               p.cwd,
						})
					}
					res = map[string]any{"agents": agents}
				case "agent.get":
					target, _ := req.Params["target"].(string)
					for _, p := range mock.panes {
						if p.paneID == target || p.name == target {
							res = map[string]any{
								"agent": map[string]any{
									"pane_id":      p.paneID,
									"workspace_id": p.wsID,
									"name":         p.name,
									"agent":        p.kind,
									"agent_status": p.status,
									"cwd":          p.cwd,
								},
							}
							break
						}
					}
					if res == nil {
						rpcErr = map[string]any{"code": "not_found", "message": "pane not found"}
					}
				case "pane.read":
					paneID, _ := req.Params["pane_id"].(string)
					for _, p := range mock.panes {
						if p.paneID == paneID {
							res = map[string]any{
								"read": map[string]any{
									"text":     p.screen,
									"revision": p.revision,
								},
							}
							break
						}
					}
					if res == nil {
						rpcErr = map[string]any{"code": "not_found", "message": "pane not found"}
					}
				case "pane.send_keys":
					paneID, _ := req.Params["pane_id"].(string)
					var keys []string
					if raw, ok := req.Params["keys"].([]any); ok {
						for _, item := range raw {
							if s, ok := item.(string); ok {
								keys = append(keys, s)
							}
						}
					}
					mock.sent = append(mock.sent, quotaDialogSentKey{paneID: paneID, keys: keys})
					for _, p := range mock.panes {
						if p.paneID == paneID && mock.onSend != nil {
							mock.onSend(p, keys, "")
						}
					}
					res = map[string]any{"ok": true}
				case "pane.send_text":
					paneID, _ := req.Params["pane_id"].(string)
					text, _ := req.Params["text"].(string)
					mock.sent = append(mock.sent, quotaDialogSentKey{paneID: paneID, text: text})
					for _, p := range mock.panes {
						if p.paneID == paneID && mock.onSend != nil {
							mock.onSend(p, nil, text)
						}
					}
					res = map[string]any{"ok": true}
				default:
					res = map[string]any{"ok": true}
				}
				mock.mu.Unlock()

				resp := map[string]any{"id": req.ID}
				if rpcErr != nil {
					resp["error"] = rpcErr
				} else {
					resp["result"] = res
				}
				b, _ := json.Marshal(resp)
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}

	var nowMu sync.Mutex
	curNow := startNow
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curNow
	}
	setNow := func(next time.Time) {
		nowMu.Lock()
		curNow = next
		nowMu.Unlock()
	}

	st := defaultState(dir)
	st.Settings.Paused = true
	st.Settings.AskPermissions = askPermissions
	srv := &Server{
		herdr: h,
		home:  dir,
		token: "test-tok",
		auths: newAuth(db, "test-tok"),
	}
	sp := &Super{
		s:     srv,
		db:    db,
		dir:   dir,
		st:    st,
		subs:  map[chan struct{}]bool{},
		nowFn: getNow,
		workerRuntime: workerRuntime{
			bypassBlockedGraceOverride: 28 * time.Second,
			workerBlockedActivity:      map[string]workerBlockedActivity{},
			workerSeenLive:             map[string]bool{},
			workerMissed:               map[string]int{},
			workerTurnAt:               map[string]time.Time{},
			workerPromptAt:             map[string]time.Time{},
			workerBaseline:             map[string]workerTurnBaseline{},
			workerPendingAck:           map[string]pendingWorkerDelivery{},
			lastScreen:                 map[string]screenMark{},
			workerWatchdog:             map[string]workerWatchdogState{},
		},
	}
	srv.sup = sp
	return srv, sp, mock, setNow
}

// sentKeys joins the keys of every call: Calico sends a menu's Enter on its own.
func sentKeys(sent []quotaDialogSentKey) string {
	var keys []string
	for _, c := range sent {
		keys = append(keys, c.keys...)
	}
	return strings.Join(keys, ",")
}

func TestWorkerQuotaDialogFastClassifiesSkips28sGraceAndNotifiesRouter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("working_to_blocked_antigravity_quota_menu", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
		srv, sp, mock, setNow := newQuotaDialogTestEnv(t, []quotaDialogMockPane{
			{
				name: "wk-agy", paneID: "w1:p1", wsID: "w1", kind: "agy",
				status: "working", cwd: "/tmp/repo", screen: "Working...", revision: 1,
			},
		}, t0, false)
		sp.st.Workers["wk-agy"] = &Worker{
			Name: "wk-agy", Kind: "agy", Cwd: "/tmp/repo", Task: "implement feature",
			Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}

		// Antigravity hits quota limit and renders the interactive menu.
		mock.set("wk-agy", "blocked", agyQuotaLimitMenuScreen, 2)
		sp.tick(ctx)

		// Must classify IMMEDIATELY at t=0 without waiting 28s grace!
		sp.mu.Lock()
		w := sp.st.Workers["wk-agy"]
		status, lastErr := w.Status, w.LastError
		trigs := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()

		if status != workerStatusError {
			t.Fatalf("status = %q, want %q immediately on quota menu", status, workerStatusError)
		}
		if !strings.Contains(lastErr, "Quota limit reached") || !strings.Contains(lastErr, "3h 42m") {
			t.Fatalf("LastError = %q, want quota reason + reset hint", lastErr)
		}
		if got := countBlockedCards(sp, "wk-agy"); got != 0 {
			t.Fatalf("blocked cards = %d, want 0 (never impersonate human approval)", got)
		}
		if len(trigs) != 1 {
			t.Fatalf("triggers = %d, want 1 immediate quota trigger to router", len(trigs))
		}
		if trigs[0].Meta["error_kind"] != "quota_exhausted" || trigs[0].Meta["quota_exhausted"] != "true" || trigs[0].Meta["reset_hint"] != "3h 42m" {
			t.Fatalf("unexpected trigger meta: %+v", trigs[0].Meta)
		}
		if !strings.Contains(trigs[0].Text, "Switch model/engine") {
			t.Fatalf("trigger text missing switch guidance: %q", trigs[0].Text)
		}

		// Must have immediately dismissed "Not now" (2 downs + enter from choice 1).
		sent := mock.sentLog()
		if sent[0].paneID != "w1:p1" || sentKeys(sent) != "down,down,enter" {
			t.Fatalf("sent keys = %+v, want single Not now dismiss [down,down,enter]", sent)
		}

		// Even if herdr transiently still reports "blocked" before the screen
		// refreshes, view projection keeps status="error".
		kindStr, nameStr := "agy", "wk-agy"
		ps := srv.stateFromSnapshot(ctx, herdrSnapshot{
			ws:     []Workspace{{ID: "w1", Number: 1, Label: "wk-agy"}},
			panes:  []Pane{{ID: "w1:p1", WorkspaceID: "w1", Agent: &kindStr, AgentStatus: "blocked"}},
			agents: []Agent{{PaneID: "w1:p1", Name: &nameStr, Agent: &kindStr, AgentStatus: "blocked"}},
		})
		if len(ps.Agents) != 1 || ps.Agents[0].Status != workerStatusError || ps.Agents[0].AskSilenced {
			t.Fatalf("stateFromSnapshot = %+v, want status=error ask_silenced=false", ps.Agents)
		}
		sv := srv.superStateWithLive(map[string]liveAgent{"wk-agy": {Pane: "w1:p1", Name: "wk-agy", Kind: "agy", Status: "blocked"}})
		if len(sv.Workers) != 1 || sv.Workers[0].Status != workerStatusError {
			t.Fatalf("superStateWithLive = %+v, want status=error", sv.Workers)
		}

		// Advancing past 28s with the popup still lingering never flips back to
		// blocked, never emits orange approval cards, and never duplicates triggers.
		setNow(t0.Add(35 * time.Second))
		sp.tick(ctx)
		if got := countBlockedCards(sp, "wk-agy"); got != 0 {
			t.Fatalf("after 35s: blocked cards = %d, want 0", got)
		}
		sp.mu.Lock()
		gotStatus := sp.st.Workers["wk-agy"].Status
		gotTrigs := len(sp.st.Triggers)
		sp.mu.Unlock()
		if gotStatus != workerStatusError || gotTrigs != 1 {
			t.Fatalf("after 35s: status=%q triggers=%d, want error/1", gotStatus, gotTrigs)
		}
	})

	t.Run("error_followed_by_lingering_blocked_quota_menu_never_reverts", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 26, 1, 5, 0, 0, time.UTC)
		_, sp, mock, setNow := newQuotaDialogTestEnv(t, []quotaDialogMockPane{
			{
				name: "wk-agy-err", paneID: "w2:p1", wsID: "w2", kind: "agy",
				status: "blocked", cwd: "/tmp/repo", screen: agyQuotaLimitMenuScreen, revision: 5,
			},
		}, t0, false)
		sp.st.Workers["wk-agy-err"] = &Worker{
			Name: "wk-agy-err", Kind: "agy", Cwd: "/tmp/repo", Task: "run audit",
			Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute),
			Status: workerStatusError, LastError: "Quota limit reached",
		}

		// Production sequence: worker already marked error from transcript, then
		// herdr reports blocked on the leftover interactive quota menu.
		sp.tick(ctx)
		setNow(t0.Add(30 * time.Second))
		sp.tick(ctx)

		sp.mu.Lock()
		st := sp.st.Workers["wk-agy-err"].Status
		trigCount := len(sp.st.Triggers)
		sp.mu.Unlock()
		if st != workerStatusError {
			t.Fatalf("status reverted to %q, want %q", st, workerStatusError)
		}
		if trigCount != 0 {
			t.Fatalf("expected 0 duplicate triggers when already in quota error, got %d", trigCount)
		}
		if got := countBlockedCards(sp, "wk-agy-err"); got != 0 {
			t.Fatalf("blocked cards = %d, want 0", got)
		}
		if len(mock.sentLog()) == 0 {
			t.Fatal("expected leftover quota menu to be dismissed")
		}
	})

	t.Run("ask_before_tool_real_permission_preserved", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 26, 1, 10, 0, 0, time.UTC)
		const realPermScreen = "Run this command?\n" +
			"  rg \"Quota limit reached\" internal/calico/\n\n" +
			"❯ 1. Yes, run command\n" +
			"  2. Yes, and always allow in this conversation\n" +
			"  3. No\n\n" +
			"Enter to confirm · Esc to cancel"

		srv, sp, mock, _ := newQuotaDialogTestEnv(t, []quotaDialogMockPane{
			{
				name: "wk-perm", paneID: "w3:p1", wsID: "w3", kind: "agy",
				status: "working", cwd: "/tmp/repo", screen: "Working...", revision: 1,
			},
		}, t0, true) // AskPermissions=true (ask-before-tool)
		sp.st.Workers["wk-perm"] = &Worker{
			Name: "wk-perm", Kind: "agy", Cwd: "/tmp/repo", Task: "search repo",
			Thread: mainThread, PaneID: "w3:p1", WorkspaceID: "w3",
			CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: "working",
		}

		mock.set("wk-perm", "blocked", realPermScreen, 2)
		sp.tick(ctx)

		if len(mock.sentLog()) != 0 {
			t.Fatalf("ask-before-tool permission prompt must NEVER be auto-dismissed: sent=%+v", mock.sentLog())
		}
		sp.mu.Lock()
		st := sp.st.Workers["wk-perm"].Status
		sp.mu.Unlock()
		if st != workerStatusBlocked {
			t.Fatalf("status = %q, want %q for real human permission prompt", st, workerStatusBlocked)
		}
		if got := countBlockedCards(sp, "wk-perm"); got != 1 {
			t.Fatalf("blocked cards = %d, want 1 immediate human approval card", got)
		}
		sv := srv.superStateWithLive(map[string]liveAgent{"wk-perm": {Pane: "w3:p1", Name: "wk-perm", Kind: "agy", Status: "blocked"}})
		if len(sv.Workers) != 1 || sv.Workers[0].AskSilenced {
			t.Fatalf("ask-before-tool worker view = %+v, want ask_silenced=false", sv.Workers)
		}
	})

	t.Run("router_blocked_on_antigravity_quota_menu_dismisses_and_triggers_recovery", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 26, 1, 20, 0, 0, time.UTC)
		_, sp, mock, _ := newQuotaDialogTestEnv(t, []quotaDialogMockPane{
			{
				name: routerName, paneID: "r1:p1", wsID: "r1", kind: "agy",
				status: "blocked", cwd: "/tmp/router", screen: agyQuotaLimitMenuScreen, revision: 1,
			},
		}, t0, false)
		sp.st.Settings.RouterKind = "agy"
		sp.st.Settings.RouterModel = "gemini-3.1-pro"

		live := map[string]liveAgent{
			routerName: {Pane: "r1:p1", Name: routerName, Kind: "agy", Status: "blocked"},
		}
		plan := tickPlan{blockedRouterPane: "r1:p1", blockedRouterKind: "agy"}
		sp.processBlockedRouterPane(ctx, live, &plan, t0)

		// Menu dismissed via Not now and router removed from live for recovery.
		sent := mock.sentLog()
		if sent[0].paneID != "r1:p1" || sentKeys(sent) != "down,down,enter" {
			t.Fatalf("router sent keys = %+v, want Not now dismiss [down,down,enter]", sent)
		}
		if _, stillLive := live[routerName]; stillLive {
			t.Fatal("expected router removed from live map after quota-exhausted recovery")
		}
		sp.mu.Lock()
		rErr := sp.routerErr
		sp.mu.Unlock()
		if rErr == nil || rErr.Code != "quota" {
			t.Fatalf("routerErr = %+v, want code=quota", rErr)
		}
	})

	t.Run("ask_permissions_true_quota_dialog_never_leaks_blocked_card", func(t *testing.T) {
		t.Parallel()
		for _, startStatus := range []string{workerStatusWorking, workerStatusBlocked} {
			t.Run("from_"+startStatus, func(t *testing.T) {
				t.Parallel()
				t0 := time.Date(2026, 12, 26, 1, 25, 0, 0, time.UTC)
				_, sp, mock, _ := newQuotaDialogTestEnv(t, []quotaDialogMockPane{
					{
						name: "wk-agy-ask", paneID: "w6:p1", wsID: "w6", kind: "agy",
						status: "blocked", cwd: "/tmp/repo", screen: agyQuotaLimitMenuScreen, revision: 2,
					},
				}, t0, true) // AskPermissions=true
				sp.st.Workers["wk-agy-ask"] = &Worker{
					Name: "wk-agy-ask", Kind: "agy", Cwd: "/tmp/repo", Task: "audit docs",
					Thread: mainThread, PaneID: "w6:p1", WorkspaceID: "w6",
					CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: startStatus,
				}

				sp.tick(ctx)

				if got := countBlockedCards(sp, "wk-agy-ask"); got != 0 {
					t.Fatalf("AskPermissions=true quota dialog leaked %d blocked cards, want 0", got)
				}
				sp.mu.Lock()
				w := sp.st.Workers["wk-agy-ask"]
				status, lastErr := w.Status, w.LastError
				trigs := append([]*Trigger(nil), sp.st.Triggers...)
				sp.mu.Unlock()
				if status != workerStatusError {
					t.Fatalf("status = %q, want %q", status, workerStatusError)
				}
				if !strings.Contains(lastErr, "Quota limit reached") || !strings.Contains(lastErr, "3h 42m") {
					t.Fatalf("LastError = %q, want quota reason + reset hint", lastErr)
				}
				if len(trigs) != 1 || trigs[0].Meta["error_kind"] != "quota_exhausted" {
					t.Fatalf("triggers = %+v, want 1 quota_exhausted trigger", trigs)
				}
				sent := mock.sentLog()
				if sentKeys(sent) != "down,down,enter" {
					t.Fatalf("sent keys = %+v, want Not now dismiss [down,down,enter]", sent)
				}
			})
		}
	})

	t.Run("router_quota_dialog_passes_full_context_for_cross_pool_confirmation", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 26, 1, 30, 0, 0, time.UTC)
		freshSnap := QuotaSnapshot{
			UpdatedAt: t0.Add(-time.Minute).UTC().Format(time.RFC3339),
			Agents: []AgentQuota{
				{
					Kind:      "agy",
					Status:    "ok",
					UpdatedAt: t0.Add(-time.Minute).UTC().Format(time.RFC3339),
					Pools: []QuotaPool{
						{Group: "Gemini", Models: []string{"gemini-3.1-pro"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 85}}},
						{Group: "Claude / GPT", Models: []string{"claude-opus-4-6"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 0}}},
					},
				},
			},
		}

		// Subcase A: line 1 is generic "Quota limit reached", line 2 names active Gemini 3.1 Pro.
		// Full context prevents healthy Gemini snapshot + exhausted Claude pool from falsely skipping.
		srvA, spA, _, _ := newQuotaDialogTestEnv(t, []quotaDialogMockPane{
			{
				name: routerName, paneID: "r2:p1", wsID: "r2", kind: "agy",
				status: "blocked", cwd: "/tmp/router", screen: agyQuotaLimitMenuScreen, revision: 1,
			},
		}, t0, false)
		seedTestQuotaSnapshot(srvA, spA.dir, freshSnap, t0.Add(-time.Minute))
		spA.st.Settings.RouterKind = "agy"
		spA.st.Settings.RouterModel = "gemini-3.1-pro"
		liveA := map[string]liveAgent{
			routerName: {Pane: "r2:p1", Name: routerName, Kind: "agy", Status: "blocked"},
		}
		planA := tickPlan{blockedRouterPane: "r2:p1", blockedRouterKind: "agy"}
		spA.processBlockedRouterPane(ctx, liveA, &planA, t0)
		if _, stillLive := liveA[routerName]; stillLive {
			t.Fatal("subcase A: expected active Gemini pool confirmed via line-2 model name")
		}
		spA.mu.Lock()
		rErrA := spA.routerErr
		spA.mu.Unlock()
		if rErrA == nil || rErrA.Code != "quota" {
			t.Fatalf("subcase A: routerErr = %+v, want code=quota", rErrA)
		}

		// Subcase B: line 2 explicitly blames Claude Opus 4.6 while active router runs Gemini 3.1 Pro.
		// Full context lets cross-pool guard skip killing the healthy Gemini router.
		claudeQuotaScreen := "Quota limit reached\n" +
			"You have reached your Google AI Ultra quota limit for Claude Opus 4.6.\n\n" +
			"❯ 1. Add AI credits\n" +
			"  2. Switch model\n" +
			"  3. Not now\n\n" +
			"Enter to confirm · Esc to cancel"
		srvB, spB, mockB, _ := newQuotaDialogTestEnv(t, []quotaDialogMockPane{
			{
				name: routerName, paneID: "r3:p1", wsID: "r3", kind: "agy",
				status: "blocked", cwd: "/tmp/router", screen: claudeQuotaScreen, revision: 1,
			},
		}, t0, false)
		seedTestQuotaSnapshot(srvB, spB.dir, freshSnap, t0.Add(-time.Minute))
		spB.st.Settings.RouterKind = "agy"
		spB.st.Settings.RouterModel = "gemini-3.1-pro"
		liveB := map[string]liveAgent{
			routerName: {Pane: "r3:p1", Name: routerName, Kind: "agy", Status: "blocked"},
		}
		planB := tickPlan{blockedRouterPane: "r3:p1", blockedRouterKind: "agy"}
		spB.processBlockedRouterPane(ctx, liveB, &planB, t0)
		if len(mockB.sentLog()) == 0 {
			t.Fatal("subcase B: expected popup dismissed even on cross-pool skip")
		}
		if _, stillLive := liveB[routerName]; !stillLive {
			t.Fatal("subcase B: cross-pool Claude popup must NOT trigger recovery on active healthy Gemini router")
		}
		spB.mu.Lock()
		rErrB := spB.routerErr
		spB.mu.Unlock()
		if rErrB != nil {
			t.Fatalf("subcase B: unexpected routerErr = %+v, want nil", rErrB)
		}
	})
}

// A worker's dialog waits for the main assistant in bypass mode, else for the
// human; the human's own session at its CLI's quota menu says so.
func TestBlockedAndErrorKinds(t *testing.T) {
	const routine = "Choose output format:\n\n❯ 1. Compact\n  2. Detailed\n\nEnter to confirm · Esc to cancel"
	t0 := time.Now()
	for ask, want := range map[bool]string{false: blockedKindRouter, true: ""} {
		srv, sp, _, _ := newQuotaDialogTestEnv(t, []quotaDialogMockPane{
			{name: "wk", paneID: "w4:p1", wsID: "w4", kind: "codex", status: "blocked", cwd: "/tmp/repo", screen: routine, revision: 1},
			{name: "mine", paneID: "w5:p1", wsID: "w5", kind: "agy", status: "blocked", cwd: "/tmp/repo", screen: agyQuotaLimitMenuScreen, revision: 1},
		}, t0, ask)
		worker := func(name, status, lastErr string) *Worker {
			return &Worker{Name: name, Kind: "codex", Thread: mainThread, CreatedBy: routerName, CreatedAt: t0.Add(-2 * time.Minute), Status: status, LastError: lastErr}
		}
		wk := worker("wk", workerStatusBlocked, "")
		wk.PaneID, wk.WorkspaceID = "w4:p1", "w4"
		sp.st.Workers["wk"] = wk
		sp.st.Workers["spent"] = worker("spent", workerStatusFailed, "You've hit your usage limit.")
		sp.st.Workers["broken"] = worker("broken", workerStatusError, "exit status 1")
		sp.workerBlockedAt = map[string]time.Time{"wk": t0.Add(-35 * time.Second)}

		pane := func(id, ws, kind string) Pane {
			return Pane{ID: id, WorkspaceID: ws, Agent: &kind, AgentStatus: "blocked"}
		}
		agent := func(id, ws, name, kind string) Agent {
			return Agent{PaneID: id, WorkspaceID: ws, Name: &name, Agent: &kind, AgentStatus: "blocked"}
		}
		st := srv.stateFromSnapshot(t.Context(), herdrSnapshot{
			ws:     []Workspace{{ID: "w4"}, {ID: "w5"}},
			panes:  []Pane{pane("w4:p1", "w4", "codex"), pane("w5:p1", "w5", "agy")},
			agents: []Agent{agent("w4:p1", "w4", "wk", "codex"), agent("w5:p1", "w5", "mine", "agy")},
		})
		srv.withTodo(t.Context(), &st, nil)
		got := map[string]string{}
		for _, a := range st.Agents {
			got[a.Name] = a.Status + "/" + a.BlockedKind
		}
		if got["wk"] != "blocked/"+want || got["mine"] != "blocked/"+blockedKindQuota {
			t.Errorf("ask=%v: agents = %v, want wk %q and mine quota", ask, got, want)
		}
		for _, w := range srv.superStateWithLive(map[string]liveAgent{"wk": {Pane: "w4:p1", Name: "wk", Kind: "codex", Status: "blocked"}}).Workers {
			got[w.Name] = w.BlockedKind + "/" + w.ErrorKind
		}
		if got["wk"] != want+"/" || got["spent"] != "/"+blockedKindQuota || got["broken"] != "/" {
			t.Errorf("ask=%v: workers = %v", ask, got)
		}
		for pane, kind := range map[string]string{"w4:p1": want, "w5:p1": blockedKindQuota} {
			rec, req := httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/panes/"+pane+"/ask", nil)
			req.SetPathValue("id", pane)
			srv.paneAsk(rec, req)
			var got struct {
				Asking      bool   `json:"asking"`
				BlockedKind string `json:"blocked_kind"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.Asking || got.BlockedKind != kind {
				t.Errorf("ask=%v: pane %s asks %s (%v), want kind %q", ask, pane, rec.Body, err, kind)
			}
		}
	}
}

// A node tells of a dialog only what its screen shows; who answers it is its Hub's to say.
func TestNodeLiveLeavesWhoAnswersToItsHub(t *testing.T) {
	const routine = "Choose output format:\n\n❯ 1. Compact\n  2. Detailed\n\nEnter to confirm · Esc to cancel"
	for screen, want := range map[string]any{routine: nil, agyQuotaLimitMenuScreen: blockedKindQuota} {
		s, _, _, _ := newQuotaDialogTestEnv(t, []quotaDialogMockPane{{name: "wk", paneID: "w4:p1", wsID: "w4", kind: "agy", status: "blocked", cwd: "/tmp/repo", screen: screen, revision: 1}}, time.Now(), false)
		s.sup, s.node = nil, true
		ctx, cancel := context.WithCancel(t.Context())
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w4:p1/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w4:p1")
		rec, done := newSSETestRecorder(), make(chan struct{})
		go func() { defer close(done); s.streamChat(rec, req) }()
		var live map[string]any
		for deadline := time.After(4 * time.Second); live == nil; {
			select {
			case <-rec.flushed:
			case <-deadline:
				t.Fatalf("no dialog in %+v", rec.events())
			}
			for _, e := range rec.events() {
				if e.Event == "live" && e.Data["approval"] != nil {
					live = e.Data
				}
			}
		}
		cancel()
		<-done
		if live["blocked_kind"] != want {
			t.Errorf("node's live = %v, want blocked_kind %v", live, want)
		}
	}
}

// A request a worker holds open to the Hub while herdr calls it working, as a
// sub-agent's: nothing tells the main assistant of it, so it waits on the human.
func TestHeldRequestWaitsOnTheHuman(t *testing.T) {
	for _, status := range []string{workerStatusWorking, workerStatusBlocked} {
		s, _, _ := askTestServer(t, "✻ Waiting for 2 background agents to finish", nil)
		now := time.Now()
		st := defaultState(t.TempDir())
		st.Workers["wk"] = &Worker{Name: "wk", Kind: "claude", PaneID: "w1:p1", CreatedAt: now.Add(-time.Hour), Status: status}
		s.sup = &Super{s: s, st: st, subs: map[chan struct{}]bool{}, workerRuntime: workerRuntime{workerBlockedSurfaced: map[string]bool{"wk": true}}}
		s.desk.put(claudeRequest{Pane: "w1:p1", Agent: "a1", Tool: "Bash", Input: json.RawMessage(`{"command":"ls"}`)}.ask())
		kind, want := "claude", map[string]string{workerStatusBlocked: blockedKindRouter}[status]
		v := s.stateFromSnapshotWithPrune(t.Context(), herdrSnapshot{at: now, panes: []Pane{{ID: "w1:p1", WorkspaceID: "w1", TerminalID: "t1", Agent: &kind, AgentStatus: status}}}, false).Agents[0]
		if v.Status != workerStatusBlocked || v.BlockedKind != want {
			t.Errorf("herdr %s: state = %s/%q, want blocked/%q", status, v.Status, v.BlockedKind, want)
		}
		rec, req := httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/panes/w1:p1/ask", nil)
		req.SetPathValue("id", "w1:p1")
		s.paneAsk(rec, req)
		if !strings.Contains(rec.Body.String(), `"blocked_kind":"`+want+`"`) {
			t.Errorf("herdr %s: ask = %s, want kind %q", status, rec.Body, want)
		}
	}
}

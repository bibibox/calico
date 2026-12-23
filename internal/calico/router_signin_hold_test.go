package calico

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	holdSession = "a11c5b12-3d55-42e6-a126-ea74e3b0ed01"
	// Its choices are ways to sign in, so it reads as agy's own page.
	agySignInQuestion = "网页用哪种登录方式？\n> 1. Sign in with Google\n  2. Use an API key\n\n  ↑/↓ Navigate\nesc to cancel    auto · Orchestrator"
	signedOutScreen   = "Login expired · Please run /login\n❯ "
)

// holdRig is an agy router on session holdSession, at work on a message it was
// just given, trig.
type holdRig struct {
	t    *testing.T
	mock *cliAuthMockHerdr
	s    *Server
	sp   *Super
	now  time.Time
	pane string
	trig *Trigger
	ack  []pendingRouterDelivery
}

func newHoldRig(t *testing.T) *holdRig {
	t.Helper()
	r := &holdRig{t: t, mock: newCLIAuthMockHerdr(), now: time.Now()}
	r.mock.startScreen = "❯ "
	r.s, r.sp = newCLIAuthTestSuper(t, r.mock, "antigravity")
	r.sp.nowFn = func() time.Time { return r.now }
	r.trig = r.sp.Ingest("chat", mainThread, "you", "改一下登录页", "", "", "e1")
	r.tick()
	waitRouterLaunchSettled(t, r.sp)
	r.tick()
	r.mock.mu.Lock()
	for id := range r.mock.panes {
		r.pane = id
	}
	prompts := len(r.mock.prompts)
	r.mock.mu.Unlock()
	if prompts != 1 {
		t.Fatalf("its message went in %d times", prompts)
	}
	r.sp.mu.Lock()
	r.ack, r.sp.routerPendingAck = r.sp.routerPendingAck, nil // taken
	r.sp.routerLaunchAt = r.now.Add(-time.Minute)
	r.sp.recordCanonicalRouterLaunchWithWindowLocked(r.pane, "agy", holdSession, contextWindowSpec{}, time.Time{}, r.now)
	r.sp.mu.Unlock()
	return r
}

func (r *holdRig) tick() { r.sp.tick(context.Background()) }

// shows has the router's screen read so, long enough to be believed.
func (r *holdRig) shows(status, screen string) {
	r.mock.mu.Lock()
	r.mock.panes[r.pane].status, r.mock.panes[r.pane].screen = status, screen
	r.mock.mu.Unlock()
	r.tick()
	r.now = r.now.Add(3 * time.Second)
	r.tick()
}

func (r *holdRig) err() *RouterErrorView {
	r.sp.mu.Lock()
	defer r.sp.mu.Unlock()
	return r.sp.routerErr
}

// untouched: nothing was typed into the router's process since its message, nor it closed.
func (r *holdRig) untouched(why string) {
	r.t.Helper()
	r.mock.mu.Lock()
	defer r.mock.mu.Unlock()
	if r.mock.panes[r.pane] == nil || len(r.mock.closedWS)+len(r.mock.sentKeys) != 0 || len(r.mock.prompts) != 1 {
		r.t.Fatalf("%s: panes %v, closed %v, keys %q, prompts %q", why, r.mock.panes, r.mock.closedWS, r.mock.sentKeys, r.mock.prompts)
	}
}

// resumed: a new process went on with the same conversation and has its message again.
func (r *holdRig) resumed(why string) {
	r.t.Helper()
	waitRouterLaunchSettled(r.t, r.sp)
	r.tick()
	r.mock.mu.Lock()
	defer r.mock.mu.Unlock()
	if len(r.mock.startArgs) != 2 || explicitSessionArg("agy", r.mock.startArgs[1]) != holdSession || r.mock.panes[r.pane] != nil {
		r.t.Fatalf("%s: started %q, panes %v", why, r.mock.startArgs, r.mock.panes)
	}
	if n := len(r.mock.prompts); n < 2 || !strings.Contains(strings.Join(r.mock.prompts[1:], "\n"), "改一下登录页") {
		r.t.Fatalf("%s: given %q", why, r.mock.prompts)
	}
	if e := r.err(); e != nil {
		r.t.Fatalf("%s: still %+v", why, e)
	}
}

// A dialog that reads as a sign-in page costs nothing: the router keeps its process and its turn, and goes on once the
// human answered.
func TestRouterHeldAtSignInPageGoesOn(t *testing.T) {
	r := newHoldRig(t)
	r.shows("blocked", agySignInQuestion)
	e := r.err()
	if e == nil || !e.Held || e.Code != "auth" {
		t.Fatalf("not held: %+v", e)
	}
	r.sp.Ingest("chat", mainThread, "you", "还有吗", "", "", "e2")
	r.sp.mu.Lock()
	e.At = e.At.Add(-time.Minute)
	r.sp.freshMessageForAuthLocked()
	r.sp.mu.Unlock()
	r.tick()
	r.untouched("held, with another message waiting")
	if err := r.sp.handoverPreflight(t.Context()); err != ErrHandoverRouterDown {
		t.Fatalf("asked to hand over: %v", err)
	}

	r.shows("working", "⏺ 正在改登录页…")
	r.sp.mu.Lock()
	turn := slices.Clone(r.sp.routerTurnTriggers)
	r.sp.mu.Unlock()
	if e := r.err(); e != nil || !slices.Contains(turn, r.trig.ID) {
		t.Fatalf("answered: %+v, its turn %q", e, turn)
	}
	r.mock.mu.Lock()
	starts := r.mock.startCalls
	r.mock.mu.Unlock()
	if starts != 1 {
		t.Fatalf("started %d times", starts)
	}
}

// Signed in, the human has it started again, or just writes to it: on the conversation it had, with what it was asked.
func TestRouterHeldAtSignInPageResumes(t *testing.T) {
	t.Run("the retry button", func(t *testing.T) {
		r := newHoldRig(t)
		r.shows("blocked", realAgyLoginSelectorScreen)
		if e := r.err(); e == nil || !e.Held {
			t.Fatalf("not held: %+v", e)
		}
		r.untouched("held")
		w := httptest.NewRecorder()
		r.s.superRestartRouter(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"resume":true}`)))
		if w.Code != 202 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		r.resumed("retried")
	})
	t.Run("a message, its turn over", func(t *testing.T) {
		r := newHoldRig(t)
		r.sp.mu.Lock()
		r.sp.routerAskedAt = r.sp.routerAskedAt.Add(-time.Minute)
		r.sp.mu.Unlock()
		r.shows("idle", signedOutScreen)
		e := r.err()
		if e == nil || !e.Held {
			t.Fatalf("not held: %+v", e)
		}
		r.untouched("held at rest")
		r.sp.mu.Lock()
		e.At = e.At.Add(-time.Minute)
		r.sp.freshMessageForAuthLocked()
		r.sp.mu.Unlock()
		r.tick()
		r.resumed("written to")
	})
	t.Run("signed in on that page, its turn over", func(t *testing.T) {
		r := newHoldRig(t)
		r.sp.mu.Lock()
		r.sp.routerAskedAt = r.sp.routerAskedAt.Add(-time.Minute)
		r.sp.mu.Unlock()
		r.shows("idle", signedOutScreen)
		r.shows("idle", "Login successful\n❯ ")
		r.mock.mu.Lock()
		defer r.mock.mu.Unlock()
		if len(r.mock.startArgs) != 1 || len(r.mock.prompts) != 2 || !strings.Contains(r.mock.prompts[1], "改一下登录页") {
			t.Fatalf("started %d times, given %q", len(r.mock.startArgs), r.mock.prompts)
		}
	})
	for how, change := range map[string]func(*holdRig){
		"another engine in the settings": func(r *holdRig) {
			w := httptest.NewRecorder()
			if r.s.superPatchSettings(w, httptest.NewRequest("PATCH", "/", strings.NewReader(`{"router_kind":"claude"}`))); w.Code != 200 {
				r.t.Fatalf("%d %s", w.Code, w.Body)
			}
		},
		"a queued engine switch": func(r *holdRig) {
			r.sp.mu.Lock()
			r.sp.pendingEngineSwitch = &pendingEngineSwitch{Kind: "claude"}
			r.sp.mu.Unlock()
		},
	} {
		t.Run(how, func(t *testing.T) {
			r := newHoldRig(t)
			r.shows("blocked", realAgyLoginSelectorScreen)
			change(r)
			r.tick()
			waitRouterLaunchSettled(t, r.sp)
			r.tick()
			r.mock.mu.Lock()
			defer r.mock.mu.Unlock()
			for _, p := range r.mock.panes {
				if p.kind != "claude" {
					t.Fatalf("%s still runs in %s", p.kind, p.paneID)
				}
			}
			if len(r.mock.panes) != 1 || !strings.Contains(strings.Join(r.mock.prompts[1:], "\n"), "改一下登录页") {
				t.Fatalf("panes %v, given %q", r.mock.panes, r.mock.prompts)
			}
		})
	}
	t.Run("its process gone", func(t *testing.T) {
		r := newHoldRig(t)
		r.shows("blocked", realAgyLoginSelectorScreen)
		r.mock.mu.Lock()
		delete(r.mock.panes, r.pane)
		r.mock.mu.Unlock()
		r.tick()
		if e := r.err(); e == nil || e.Held || e.Code != "auth" {
			t.Fatalf("%+v", e)
		}
	})
}

// Whatever ends a hold, each message is answered once and none goes into the page.
func TestRouterHeldLosesNoMessage(t *testing.T) {
	over := func(r *holdRig) { // its turn is old enough to have ended
		r.sp.mu.Lock()
		r.sp.routerAskedAt = r.sp.routerAskedAt.Add(-time.Minute)
		r.sp.mu.Unlock()
	}
	const working = "Login expired · Please run /login\n✻ Working… (esc to interrupt)"
	for _, c := range []struct {
		why  string
		do   func(*holdRig)
		held bool
		// how often the message went in, in all, and the later one
		first, later int
	}{
		{"an event waits as its turn ends at the page", func(r *holdRig) {
			over(r)
			r.sp.Ingest("worker", mainThread, "w1", "后来的事", "", "", "")
			r.shows("idle", signedOutScreen)
		}, true, 1, 0},
		{"signed in on a page that came up mid-turn", func(r *holdRig) {
			r.shows("blocked", realAgyLoginSelectorScreen)
			over(r)
			r.shows("idle", "❯ ")
		}, false, 2, 0},
		{"answered, its turn over with a word on what it was told", func(r *holdRig) {
			r.shows("blocked", agySignInQuestion)
			over(r)
			r.sp.mu.Lock()
			r.sp.addEntryLocked("calico", mainThread, "都好了", "", "")
			r.sp.mu.Unlock()
			r.shows("idle", "❯ ")
		}, false, 1, 0},
		{"answered with the words still in sight", func(r *holdRig) {
			r.shows("working", working)
			if e := r.err(); e == nil || !e.Held {
				r.t.Fatalf("not held: %+v", e)
			}
			over(r)
			r.sp.mu.Lock()
			r.sp.addEntryLocked("calico", mainThread, "改好了", "", "")
			r.sp.st.Entries[len(r.sp.st.Entries)-1].At = time.Now()
			r.sp.st.Entries[len(r.sp.st.Entries)-1].Re = &Quote{Entry: "e1"}
			r.sp.mu.Unlock()
			r.shows("idle", signedOutScreen)
		}, false, 1, 0},
		{"signed in with /login", func(r *holdRig) {
			over(r)
			r.shows("idle", signedOutScreen)
			r.shows("idle", "Login expired · Please run /login\n❯ /login\n  ⎿  Login successful\n\n❯ ")
		}, false, 2, 0},
		{"its process gone, then written to", func(r *holdRig) {
			over(r)
			r.shows("idle", signedOutScreen)
			r.mock.mu.Lock()
			delete(r.mock.panes, r.pane)
			r.mock.mu.Unlock()
			r.tick()
			r.sp.mu.Lock()
			r.sp.routerErr.At = r.sp.routerErr.At.Add(-time.Minute)
			r.sp.freshMessageForAuthLocked()
			r.sp.mu.Unlock()
			r.sp.Ingest("chat", mainThread, "you", "后来的事", "", "", "e2")
			r.tick()
			waitRouterLaunchSettled(r.t, r.sp)
			r.tick()
		}, false, 2, 1},
		{"the same engine picked again", func(r *holdRig) {
			r.shows("blocked", realAgyLoginSelectorScreen)
			r.sp.applyRouterEngineSwitch("antigravity", r.sp.st.Settings.RouterModel, r.sp.st.Settings.RouterEffort, r.now)
			r.tick()
		}, true, 1, 0},
		{"another engine queued, its message not confirmed yet", func(r *holdRig) {
			r.sp.mu.Lock()
			r.sp.routerPendingAck = r.ack
			r.sp.pendingEngineSwitch = &pendingEngineSwitch{Kind: "claude"}
			r.sp.mu.Unlock()
			r.shows("blocked", realAgyLoginSelectorScreen)
			r.tick()
			waitRouterLaunchSettled(r.t, r.sp)
			r.tick()
		}, false, 2, 0},
		{"back to the primary engine", func(r *holdRig) {
			r.sp.mu.Lock()
			r.sp.setRouterFallbackLocked(&routerFallbackState{Active: true, FromKind: "claude", ToKind: "antigravity"})
			r.sp.st.Settings.RouterKind = "claude"
			r.sp.mu.Unlock()
			r.shows("blocked", realAgyLoginSelectorScreen)
			if _, _, _, err := r.sp.RestorePrimaryRouter(r.t.Context()); err != nil {
				r.t.Fatal(err)
			}
			waitRouterLaunchSettled(r.t, r.sp)
			r.tick()
		}, false, 2, 0},
	} {
		t.Run(c.why, func(t *testing.T) {
			r := newHoldRig(t)
			c.do(r)
			e := r.err()
			r.mock.mu.Lock()
			defer r.mock.mu.Unlock()
			all := strings.Join(r.mock.prompts, "\n")
			if first, later := strings.Count(all, "改一下登录页"), strings.Count(all, "后来的事"); (e != nil && e.Held) != c.held || first != c.first || later != c.later {
				t.Fatalf("held %+v, its message in %d times (want %d), the later one %d (want %d):\n%s", e, first, c.first, later, c.later, all)
			}
		})
	}
}

// A message that goes in while a retry still waits for the CLI to come up starts a turn like any other.
func TestRouterRetryKeepsTurnStartedMeanwhile(t *testing.T) {
	r := newHoldRig(t)
	r.shows("blocked", realAgyLoginSelectorScreen)
	r.mock.mu.Lock()
	r.mock.startScreen = "❯ "
	r.mock.mu.Unlock()
	r.sp.RetryRouter(t.Context())
	until(t, "the message in", func() bool {
		r.tick()
		r.mock.mu.Lock()
		defer r.mock.mu.Unlock()
		return len(r.mock.prompts) == 2
	})
	r.sp.mu.Lock()
	early := r.sp.routerLaunching
	r.sp.mu.Unlock()
	waitRouterLaunchSettled(t, r.sp)
	r.sp.mu.Lock()
	defer r.sp.mu.Unlock()
	if !early || r.sp.routerAskedAt.IsZero() || len(r.sp.routerTurnTriggers) != 1 {
		t.Fatalf("in before its start was over %v, its turn since %v: %q", early, r.sp.routerAskedAt, r.sp.routerTurnTriggers)
	}
}

// What makes a menu a sign-in page is what it has to choose from, not the words around.
func TestDialogSayingSignInIsNone(t *testing.T) {
	question := func(title, a, b string) string {
		return askRule + "\n ☐ 登录\n\n" + title + "\n\n❯ 1. " + a + "\n  2. " + b + "\n  3. Type something.\n" + askRule + "\n  4. Chat about this\n\nEnter to select · ↑/↓ to navigate · Esc to cancel\n"
	}
	// Claude Code 2.1.355, one question.
	asks := func(title, a, b string) string {
		return askRule + "\n  Ask · 登录\n\n  " + title + "\n\n  ❯ 1. " + a + "\n       说明\n    2. " + b + "\n       说明\n    3. Type something else\n\n  ↑/↓ to navigate · enter to select · esc to cancel\n"
	}
	approval := func(why string) string {
		s := claudeDialog("calico doctor", why, "")
		return s[strings.Index(s, askRule):] // no reply above it in sight
	}
	for name, c := range map[string]struct {
		screen string
		signIn bool
	}{
		"approval, 请重新登录":                {approval("请重新登录后检查状态"), false},
		"approval, /login":               {approval("Not logged in · Please run /login"), false},
		"one question, 登录已过期":            {asks("登录已过期，请重新登录", "现在处理", "先不管"), false},
		"one question, ways to sign in":  {asks("How would you like to sign in?", "Sign in with Google", "Use an API key"), false},
		"question, 登录已过期":                {question("登录已过期，怎么处理？", "现在处理", "先不管"), false},
		"tall question, ways to sign in": {asks("How would you like to sign in?", "Sign in with Google\n"+strings.Repeat("       更多说明\n", 18), "Use an API key"), false},
		"question, ways to sign in":      {question("How would you like to sign in?", "Sign in with Google", "Use an API key"), false},
		"agy question, 登录已过期":            {"登录已过期，怎么处理？\n> 1. 现在处理\n  2. 先不管\n\n  ↑/↓ Navigate\nesc to cancel    auto · Orchestrator", false},
		"trust, under a signed-out bar":  {"Not logged in · Run /login\n\nDo you trust the files in this folder?\n❯ 1. Yes, I trust this folder\n  2. No, exit\n\nEnter to confirm · Esc to cancel", false},
		"agy's page":                     {realAgyLoginSelectorScreen, true},
		"agy's page now":                 {realAgySSOSelectorScreen, true},
		"agy's page, ways unknown yet":   {strings.NewReplacer("Continue with Google", "Scan a code", "Use enterprise SSO", "Ask your admin").Replace(realAgySSOSelectorScreen), true},
		"Claude Code's page":             {realClaudeLoginSelectorScreen, true},
		"Codex's page":                   {realCodexLoginSelectorScreen, true},
		"signed in since":                {"Login expired · Please run /login\n❯ /login\n  ⎿  Login successful\n❯ ", false},
		"a page under an old to-do list": {" ☐ 写测试\n" + strings.Repeat("输出\n", 25) + realAgyLoginSelectorScreen, true},
		"signed out, no menu":            {signedOutScreen, true},
	} {
		if _, ok := detectCLIAuthWall(c.screen); ok != c.signIn {
			t.Errorf("%s: a sign-in page %v, want %v", name, ok, c.signIn)
		}
		if a, asks := screenAsk(c.screen); asks && a.SignIn != c.signIn {
			t.Errorf("%s: its card says %v, want %v", name, a.SignIn, c.signIn)
		}
	}
}

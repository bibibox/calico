package calico

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func modeScreen(foot string) string {
	return "  ⏸ plan mode on\n" + askRule + "\n❯\u00a0\n" + askRule + "\n" + foot + "\n"
}

func TestOffDutyCodexForkPermission(t *testing.T) {
	s := &Server{home: t.TempDir()}
	t.Setenv("CODEX_HOME", t.TempDir())
	const full = `{"type":"turn_context","payload":{"approval_policy":"never","permission_profile":{"type":"disabled"}}}`
	for _, tc := range []struct{ id, base, want string }{{cxC, "", ""}, {cxG, cxP, "full-access"}} {
		path, _ := cxRollout(t, s.codexHome(), tc.id, cxMeta(tc.id, cxP, tc.base, 15, 1000), full)
		v := &AgentView{Kind: "codex", PaneID: "w1:p1", Session: tc.id}
		live := s.permNow(v, map[string]paneSession{v.PaneID: {rollout: path}})
		saved := s.lastRecordedPerm(&Ended{Kind: v.Kind, Session: tc.id})
		if live != tc.want || saved != tc.want {
			t.Errorf("fork %s: live %q, saved %q, want %q", tc.id, live, saved, tc.want)
		}
	}
}

func TestBackfillOffDutyPerms(t *testing.T) {
	h, f := sessionCommandHub(t)
	s := h.srv
	t.Setenv("CODEX_HOME", t.TempDir())
	path, _ := cxRollout(t, s.codexHome(), cxP, cxMeta(cxP, "", "", 0, 0),
		`{"type":"turn_context","payload":{"approval_policy":"never","permission_profile":{"type":"disabled"}}}`,
		`{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"approval_policy":"on-request","permission_profile":{"type":"managed","file_system":{"type":"restricted"}}}}}`)
	cxCompress(t, path)
	cxRollout(t, s.codexHome(), cxG, cxMeta(cxG, "", "", 0, 0),
		`{"type":"turn_context","payload":{"approval_policy":"on-request","permission_profile":{"type":"disabled"}}}`)
	dir := filepath.Join(s.claudeConfigDir(), "projects", "-work")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	branch := &Ended{Kind: "claude", Session: cxC, Cwd: "/work", Reason: "off_duty", CalicoBorn: true}
	copied := `{"type":"user","sessionId":"` + cxC + `","forkedFrom":{"sessionId":"` + cxP + `"},"permissionMode":"bypassPermissions"}`
	file := filepath.Join(dir, cxC+".jsonl")
	if err := os.WriteFile(file, []byte(copied), 0600); err != nil {
		t.Fatal(err)
	}
	if mode := s.lastRecordedPerm(branch); mode != "" {
		t.Fatalf("inherited parent's permission %q", mode)
	}
	log := copied + `
{"type":"user","sessionId":"` + cxC + `","permissionMode":"auto"}
{"type":"permission-mode","sessionId":"` + cxC + `","permissionMode":"plan"}
{"type":"permission-mode","sessionId":"` + cxP + `","permissionMode":"bypassPermissions"}
{"type":"user","sessionId":"` + cxC + `","isSidechain":true,"permissionMode":"bypassPermissions"}
{"type":"assistant","text":"` + strings.Repeat("x", 140<<10) + `"}`
	if err := os.WriteFile(file, []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	s.remember(&Ended{Kind: "codex", Session: cxP, Reason: "off_duty", CalicoBorn: true})
	s.remember(branch)
	s.remember(&Ended{Kind: "codex", Session: cxG, Reason: "off_duty", CalicoBorn: true})
	s.remember(&Ended{Kind: "claude", Session: cxP, Cwd: "/work", Reason: "off_duty", CalicoBorn: true}) // missing log
	before := s.endedSessions()
	s.backfillOffDutyPerms(t.Context())
	if before[1].Perm != nil || before[2].Perm != nil || before[3].Perm != nil || len(f.started()) != 0 {
		t.Fatal("backfill mutated an earlier snapshot or launched an agent")
	}
	history.Lock()
	history.list, history.loaded = nil, false
	history.Unlock()
	got := s.endedViews(s.endedSessions())
	if len(got) != 4 || s.endedSessions()[0].Perm != nil {
		t.Fatal("missing log should be retried on the next load")
	}
	for i, mode := range []string{codexCustom, "plan", "read-only"} {
		e := got[i+1]
		if e.Perm == nil || *e.Perm != mode || !slices.Contains(e.Actions.ResumeSettings.Permissions, mode) {
			t.Fatalf("%s: want %q after reload, got %+v", e.Session, mode, e)
		}
	}
	// The next clock-out explicitly left permissions to the agent.
	s.remember(&Ended{Kind: "claude", Session: cxC, Cwd: "/work", Reason: "off_duty", CalicoBorn: true, Perm: offDutyPerm("claude", "")})
	s.backfillOffDutyPerms(t.Context())
	if h := s.endedSessions()[0]; h.Perm == nil || *h.Perm != "" {
		t.Fatal("an older log overrode an explicit reset")
	}
}

// Claude Code's mode is what stands under its input box, not what a message above says.
func TestClaudeScreenPerm(t *testing.T) {
	for foot, want := range map[string]string{
		"  ⏸ manual mode on · ? for shortcuts · ← for agents":            "default",
		"  ⏸ plan mode on (shift+tab to cycle)     ✘ Auto-update failed": "plan",
		"  ⏵⏵ accept edits on (shift+tab to cycle)":                      "acceptEdits",
		"  ⏵⏵ auto mode on · esc to interrupt":                           "auto",
		"  -- INSERT -- ⏵⏵ bypass permissions on (shift+tab to cycle)":   "bypassPermissions",
		"  ⏵⏵ don't ask on (shift+tab to cycle)":                         "dontAsk",
		"  Press Ctrl-C again to exit":                                   "",
	} {
		if got := claudeScreenPerm(modeScreen(foot)); got != want {
			t.Errorf("%q reads as %q, want %q", foot, got, want)
		}
	}
}

// The state tells the mode a session is in, not the one it was started in: at rest, at work, and behind a dialog keys were
// just sent to; never that of the session its pane had before.
func TestStateTellsPerm(t *testing.T) {
	resetTitlesForTest(t)
	r := newPaneRig(t)
	s := r.h.srv
	h := s.herdr
	h.RememberPerm("w1:p1", "bypassPermissions")
	now := func() string {
		t.Helper()
		h.mu.Lock()
		if c, ok := h.asks["w1:p1"]; ok {
			c.at = time.Time{} // time to look again
			h.asks["w1:p1"] = c
		}
		h.mu.Unlock()
		st := s.state(t.Context())
		if len(st.Agents) != 1 || !slices.Equal(st.Agents[0].Actions.Permissions, launchPermissionIDs()["claude"]) {
			t.Fatalf("agents %+v", st.Agents)
		}
		return st.Agents[0].Perm
	}
	show := func(screen string, busy bool) {
		r.mu.Lock()
		r.screen, r.busy = screen, busy
		r.mu.Unlock()
	}
	for _, c := range []struct {
		why, screen string
		busy        bool
		want        string
	}{
		{"at rest", modeScreen("  ⏵⏵ auto mode on"), false, "auto"},
		{"moved on at work", modeScreen("  ⏵⏵ accept edits on"), true, "acceptEdits"},
	} {
		show(c.screen, c.busy)
		until(t, c.why+": "+c.want, func() bool { return now() == c.want })
	}
	until(t, "no look under way", func() bool { h.mu.RLock(); defer h.mu.RUnlock(); return !h.probing["w1:p1"] })
	show(claudeDialog("ls", "List", ""), true)
	if err := h.Call(t.Context(), "pane.send_keys", map[string]any{"pane_id": "w1:p1", "keys": []string{"1"}}, nil); err != nil {
		t.Fatal(err)
	}
	until(t, "a look at the dialog", func() bool {
		if got := now(); got != "acceptEdits" {
			t.Fatalf("behind a dialog: %q", got)
		}
		return h.lastProbe("w1:p1").asks
	})

	// What was read while it worked says nothing of the dialog it then stops at.
	until(t, "no look under way", func() bool { h.mu.RLock(); defer h.mu.RUnlock(); return !h.probing["w1:p1"] })
	show(modeScreen("  ⏵⏵ accept edits on"), true)
	now()
	until(t, "a look at work", func() bool { c := h.lastProbe("w1:p1"); return c.busy && !c.asks && !c.at.IsZero() })
	show("Which one?\n\n❯ 1. Yes, use the helper\n  2. No\n\nEnter to select · ↑/↓ to navigate · Esc to cancel\n", false)
	if st := s.state(t.Context()); st.Agents[0].Status != workerStatusBlocked {
		t.Fatalf("it stopped at a question: %q", st.Agents[0].Status)
	}

	s.markStarted("w1:p1") // another session in a pane of that id
	if got := s.permNow(&AgentView{PaneID: "w1:p1", Kind: "claude"}, nil); got != "" {
		t.Fatalf("a new session shows %q", got)
	}
}

// Codex's is what its rollout last set, by a turn or between two.
func TestCodexLinePerm(t *testing.T) {
	const (
		read  = `{"type":"managed","file_system":{"type":"restricted","entries":[{"path":{"type":"special","value":{"kind":"root"}},"access":"read"}]},"network":"restricted"}`
		write = `{"type":"managed","file_system":{"type":"restricted","entries":[{"path":{"type":"special","value":{"kind":"root"}},"access":"read"},{"path":{"type":"path","path":"/w"},"access":"write"}]},"network":"enabled"}`
		off   = `{"type":"disabled"}`
	)
	turn := func(approval, profile, more string) string {
		return fmt.Sprintf(`{"type":"turn_context","payload":{"turn_id":"t1","approval_policy":%s,"permission_profile":%s%s}}`, approval, profile, more)
	}
	applied := func(approval, profile, more string) string {
		return fmt.Sprintf(`{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"approval_policy":%s,"permission_profile":%s%s}}}`, approval, profile, more)
	}
	sc := codexQuestionScan{}
	for _, c := range [][2]string{
		{turn(`"on-request"`, write, ""), "auto"},
		{applied(`"on-request"`, write, `,"approvals_reviewer":"auto_review"`), "auto-review"},
		{turn(`"on-request"`, write, `,"approvals_reviewer":"user"`), "auto"},
		{applied(`"on-request"`, read, `,"approvals_reviewer":"auto_review"`), "read-only"},
		{`{"type":"event_msg","payload":{"type":"agent_message","message":"\"permission_profile\":{"}}`, "read-only"},
		{applied(`"never"`, off, `,"approvals_reviewer":"auto_review"`), "full-access"},
		{`{"type":"turn_context","payload":{"approval_policy":"on-request","sandbox_policy":{"type":"read-only"}}}`, "read-only"},
		{applied(`"on-request"`, read, `,"active_permission_profile":{"id":":read-only"}`), "read-only"},
		{applied(`"on-request"`, read, `,"active_permission_profile":{"id":"mine"}`), codexCustom},
		{turn(`{"granular":{"rules":true}}`, write, ""), codexCustom},
		{turn(`"on-request"`, off, ""), codexCustom},
	} {
		if sc.line([]byte(c[0])); sc.perm != c[1] {
			t.Errorf("after %s: %q, want %q", c[0], sc.perm, c[1])
		}
	}
}

// What an agent starts in with no mode picked: Claude Code's settings, the project's over the user's but for the modes a
// project can't set.
func TestOwnPerm(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	s, work := &Server{home: home}, filepath.Join(home, "work")
	write := func(dir, name, body string) {
		os.MkdirAll(filepath.Join(dir, ".claude"), 0o755)
		os.WriteFile(filepath.Join(dir, ".claude", name), []byte(body), 0o600)
	}
	mode := func(m string) string { return fmt.Sprintf(`{"permissions":{"defaultMode":%q}}`, m) }
	for _, c := range []struct{ dir, name, body, want string }{
		{home, "none.json", "", ""},
		{home, "settings.json", mode("manual"), "default"},
		{home, "settings.json", mode("auto"), "auto"},
		{work, "settings.json", mode("bypassPermissions"), "auto"},
		{work, "settings.json", mode("plan"), "plan"},
		{work, "settings.local.json", mode("acceptEdits"), "acceptEdits"},
		{work, "settings.local.json", `{"permissions":{"disableAutoMode":"disable"}}`, "plan"},
		{work, "settings.json", "{}", "default"},
	} {
		write(c.dir, c.name, c.body)
		if got := s.ownPerm("claude", work); got != c.want {
			t.Errorf("with %s in %s: %q, want %q", c.body, c.name, got, c.want)
		}
	}

	write(home, "settings.json", mode("plan"))
	write(home, "settings.local.json", mode("acceptEdits"))
	if got := s.ownPerm("claude", ""); got != "plan" {
		t.Errorf("a new folder of its own: %q", got)
	}
}

// Claude Code goes to another permission mode as it runs, a key at a time by what its screen shows: no new run, no key more
// than it takes, none on a dialog, which it would answer, and the first only at rest.
func TestModelCommandCyclesPerm(t *testing.T) {
	r := newPaneRig(t)
	s := r.h.srv
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(r.h.dir, ".claude"))
	log := filepath.Join(r.h.dir, ".claude", "projects", "p", paneRigNative+".jsonl")
	os.MkdirAll(filepath.Dir(log), 0o755)
	os.WriteFile(log, []byte(fmt.Sprintf(`{"type":"user","uuid":"u1","sessionId":%q,"cwd":%q,"message":{"role":"user","content":"hi"}}`+"\n", paneRigNative, r.h.dir)), 0o600)
	wait := permKeyWait
	permKeyWait = 300 * time.Millisecond
	t.Cleanup(func() { permKeyWait = wait })
	const manual, edits, plan, auto = "  ⏸ manual mode on · ? for shortcuts", "  ⏵⏵ accept edits on (shift+tab to cycle)", "  ⏸ plan mode on (shift+tab to cycle)", "  ⏵⏵ auto mode on (shift+tab to cycle)"
	dialog := "Ready to code?\n\n❯ 1. Yes, and use auto mode\n  2. No, keep planning\n\nEnter to confirm · Esc to cancel\n"
	const offer = offerOverBox
	r.mu.Lock()
	r.cwd = r.h.dir
	r.mu.Unlock()
	for _, c := range []struct {
		why    string
		round  []string // the screens a key steps through, from the first
		busy   bool
		draw   time.Duration // how long a key takes to show
		turn   bool          // the first key finds a turn just started
		want   string
		code   int
		says   string
		keys   int
		ends   string // the mode the state tells right after keys, "" not looked at
		record string
	}{
		{why: "two on", round: []string{manual, edits, plan, auto}, draw: 120 * time.Millisecond, want: "plan", code: 200, keys: 2, ends: "plan", record: "plan"},
		{why: "round the end", round: []string{auto, manual, edits, plan}, want: "default", code: 200, keys: 1, ends: "default", record: "default"},
		{why: "in it already", round: []string{plan, auto}, want: "plan", code: 200, record: "plan"},
		{why: "a turn starts on the way", round: []string{plan, auto, manual}, turn: true, want: "default", code: 200, keys: 2, ends: "default", record: "default"},
		{why: "not in this one's round", round: []string{manual, edits, plan}, want: "auto", code: 409, says: "perm_restart", keys: 3, ends: "default", record: "bypassPermissions"},
		{why: "from a mode no key leads back to", round: []string{"  ⏵⏵ don't ask on", manual, edits, plan}, want: "plan", code: 409, says: "perm_restart", record: "bypassPermissions"},
		{why: "no mode on screen", round: []string{"  ? for shortcuts", plan}, want: "plan", code: 409, says: "perm_restart", record: "bypassPermissions"},
		{why: "a key that does nothing", round: []string{manual}, want: "plan", code: 409, says: "没能确认", keys: 1, ends: "default", record: "bypassPermissions"},
		{why: "a dialog after a key", round: []string{manual, dialog, plan}, want: "plan", code: 409, says: "没能确认", keys: 1, record: "bypassPermissions"},
		{why: "an offer over the box comes with the mode", round: []string{manual, plan, offer}, want: "auto", code: 200, keys: 2, record: "auto"},
		{why: "on a dialog", round: []string{dialog, plan}, want: "plan", code: 409, says: "对话框", record: "bypassPermissions"},
		{why: "at work", round: []string{manual, edits, plan}, busy: true, want: "plan", code: 409, says: "这一轮还没结束", record: "bypassPermissions"},
	} {
		at := 0
		show := func() {
			if r.screen = c.round[at]; r.screen != dialog && r.screen != offer {
				r.screen = askRule + "\n❯\u00a0半句话\n" + askRule + "\n" + c.round[at] + "\n"
			}
		}
		r.mu.Lock()
		show()
		r.busy = c.busy
		r.onKeys = func(string) {
			at, r.busy = (at+1)%len(c.round), c.turn
			if c.draw == 0 {
				show()
				return
			}
			time.AfterFunc(c.draw, func() { r.mu.Lock(); defer r.mu.Unlock(); show() })
		}
		r.mu.Unlock()
		s.herdr.dropProbe("w1:p1")
		s.herdr.RememberPerm("w1:p1", "bypassPermissions")
		code, says, sent := r.do("model", r.mine, map[string]any{"permission": c.want, "live": true})
		if code != c.code || !strings.Contains(says, c.says) || !slices.Equal(sent, slices.Repeat([]string{"keys w1:p1 [shift+tab]"}, c.keys)) {
			t.Errorf("%s: %d %q, sent %q", c.why, code, says, sent)
		}
		if got, rec := s.herdr.lastProbe("w1:p1").perm, s.herdr.Perm("w1:p1"); c.ends != "" && got != c.ends || rec != c.record {
			t.Errorf("%s: the state tells %q, recorded %q", c.why, got, rec)
		}
	}
	for _, in := range []map[string]any{{"live": true}, {"live": true, "permission": "full-access"}} {
		if code, says, sent := r.do("model", r.mine, in); code != 400 || len(sent) != 0 {
			t.Errorf("%v: %d %q, sent %q", in, code, says, sent)
		}
	}
}

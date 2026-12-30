package calico

import (
	"encoding/json"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// sessionHerdr is the fake herdr of sessionCommandHub. It opens pane w1:p1,
// whose agent herdr says runs told ("" none); pane.list shows that pane once
// listed and fails while down. It keeps each agent's start args and each
// prompt's text.
type sessionHerdr struct {
	mu           sync.Mutex
	told         string
	listed, down bool
	starts       [][]string
	prompts      []string
	stdin        <-chan string
	late, noHook bool
	dialogAt     time.Time
	dialogDelay  time.Duration
}

func (f *sessionHerdr) set(change func(*sessionHerdr)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *sessionHerdr) started() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.starts)
}

func (f *sessionHerdr) prompted() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.prompts)
}

func sessionCommandHub(t *testing.T) (*testAPIHub, *sessionHerdr) {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	fakeAgentBins(t, "claude")
	isolateHistory(t)
	isolateForkOrigins(t)
	h, f := newTestAPIHub(t, "hub"), &sessionHerdr{}
	claude := fakeClaudeStdin(t)
	startFakeHerdrSocket(t, filepath.Join(h.dir, "herdr.sock"), func(method string, p map[string]any) (any, *HerdrError, bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch method {
		case "workspace.create":
			return map[string]any{"workspace": map[string]any{"workspace_id": "w1"}, "root_pane": map[string]any{"pane_id": "w1:p1"}}, nil, false
		case "agent.start":
			list, _ := p["args"].([]any)
			args := []string{}
			for _, a := range list {
				args = append(args, a.(string))
			}
			f.starts = append(f.starts, args)
		case "pane.send_input":
			s := h.srv
			if f.noHook {
				s = nil
			}
			args, stdin, err := claude(s, p)
			if err != nil {
				return nil, &HerdrError{Code: "failed", Message: err.Error()}, false
			}
			f.starts = append(f.starts, args)
			f.stdin = stdin
		case "agent.prompt":
			text, _ := p["text"].(string)
			f.prompts = append(f.prompts, text)
		case "agent.rename":
			if f.late {
				time.Sleep(2100 * time.Millisecond) // the shell is up but identifying it is slow
			}
		case "pane.read":
			if f.noHook && len(f.stdin) > 0 && f.dialogDelay >= 0 { // only after reading EOF
				if f.dialogAt.IsZero() {
					f.dialogAt = time.Now().Add(f.dialogDelay)
				}
				if time.Now().After(f.dialogAt) {
					return map[string]any{"read": map[string]any{"text": "Trust this folder?\n❯ No, exit\n  Yes, I trust this folder\nEnter to confirm"}}, nil, false
				}
			}
		case "agent.get":
			if f.stdin != nil {
				return fakeClaudeAgent(f.told), nil, false
			}
			if f.told != "" {
				return map[string]any{"agent": map[string]any{"agent_session": map[string]any{"kind": "id", "value": f.told}}}, nil, false
			}
		case "pane.list":
			if f.down {
				return nil, &HerdrError{Code: "unavailable", Message: "herdr is down"}, false
			}
			if f.listed {
				return map[string]any{"panes": []map[string]any{{"pane_id": "w1:p1", "workspace_id": "w1"}}}, nil, false
			}
		}
		return map[string]any{}, nil, false
	})
	return h, f
}

func postSessionCommand(h *testAPIHub, action string, target, input map[string]any) (int, map[string]any) {
	h.t.Helper()
	resp, raw := h.doOwner(http.MethodPost, "/api/session/"+action, map[string]any{"target": target, "input": input})
	var v map[string]any
	_ = json.Unmarshal(raw, &v)
	return resp.StatusCode, v
}

// An ended session reopens only as the Hub lists it now, by its own record:
// an old or other identity, a read-only entry, or a message where it takes
// none starts nothing; the one it allows starts once, with the record's args
// and, by default, its model, its message typed in only once herdr says its
// pane runs that very session. With no pane writing it, nothing starts while
// herdr can't list what runs; reopened, it isn't started again, listed yet or
// not, herdr listing or not.
func TestResumeCommand(t *testing.T) {
	h, f := sessionCommandHub(t)
	const native, other = "55555555-5555-4555-8555-555555555555", "88888888-8888-4888-8888-888888888888"
	history.Lock()
	history.list, history.loaded = []*Ended{
		{ID: "h-off", Kind: "claude", Session: native, Cwd: h.dir, Model: "opus", Perm: offDutyPerm("claude", "dontAsk"), Reason: "off_duty", Ended: time.Now()},
		{ID: "h-other", Kind: "claude", Session: other, Cwd: h.dir, Reason: "off_duty", Ended: time.Now()},
		{ID: "h-done", Kind: "claude", Session: "66666666-6666-4666-8666-666666666666", Cwd: h.dir, Ended: time.Now()},
		{ID: "h-read", Kind: "claude", Cwd: h.dir, Ended: time.Now()},
	}, true
	history.Unlock()
	_, raw := h.doOwner(http.MethodGet, "/api/history", nil)
	var hist struct {
		Sessions []*Ended `json:"sessions"`
	}
	_ = json.Unmarshal(raw, &hist)
	view := map[string]map[string]any{}
	for _, e := range hist.Sessions {
		view[e.ID] = map[string]any{"id": e.ID, "sid": e.SID, "machine": e.Machine, "kind": e.Kind, "session": e.Session}
	}
	if off := view["h-off"]; off == nil || off["sid"] == "" || len(view) != 4 {
		t.Fatalf("history = %s", raw)
	}
	with := func(id, k string, v any) map[string]any {
		out := maps.Clone(view[id])
		out[k] = v
		return out
	}
	send := map[string]any{"label": "接着", "prompt": "接着做", "args": []string{"--dangerously-skip-permissions"}}
	for _, tc := range []struct {
		why, action string
		target      map[string]any
		input       map[string]any
		code        int
		reason      string
	}{
		{"an old sid", "resume-send", with("h-off", "sid", "s-old"), send, 409, "target_changed"},
		{"another session", "resume-send", with("h-off", "session", "77777777-7777-4777-8777-777777777777"), send, 409, "target_changed"},
		{"another machine", "resume", with("h-off", "machine", "mac"), map[string]any{}, 409, "target_changed"},
		{"a pane's binding too", "resume", with("h-off", "binding", "b1"), map[string]any{}, 409, "target_changed"},
		{"gone from history", "resume", with("h-off", "id", "h-gone"), map[string]any{}, 409, "target_changed"},
		{"read only", "resume", view["h-read"], map[string]any{}, 409, "action_unavailable"},
		{"a message it takes none of", "resume-send", view["h-done"], send, 409, "action_unavailable"},
		{"a message with the continue button", "resume", view["h-off"], send, 400, ""},
		{"picks without a send", "resume", view["h-off"], map[string]any{"model": "sonnet"}, 400, ""},
		{"another agent's permission", "resume-send", view["h-off"], map[string]any{"prompt": "go", "permission": "full-access"}, 400, ""},
		{"a flag as a model", "resume-send", view["h-off"], map[string]any{"prompt": "go", "model": "--help"}, 400, ""},
	} {
		if code, r := postSessionCommand(h, tc.action, tc.target, tc.input); code != tc.code || tc.reason != "" && r["code"] != tc.reason {
			t.Errorf("%s: %d %v, want %d %s", tc.why, code, r, tc.code, tc.reason)
		}
	}
	f.set(func(f *sessionHerdr) { f.down = true })
	if code, r := postSessionCommand(h, "resume", view["h-off"], map[string]any{}); code != http.StatusBadGateway {
		t.Errorf("resume while herdr can't list = %d %v", code, r)
	}
	f.set(func(f *sessionHerdr) { f.down = false })
	if n := len(f.started()); n != 0 {
		t.Fatalf("refused commands started %d agents", n)
	}

	// Its pane runs another session: the message stays out.
	f.set(func(f *sessionHerdr) { f.told = native })
	code, r := postSessionCommand(h, "resume-send", view["h-other"], send)
	if w, _ := r["warning"].(string); code != http.StatusAccepted || r["sent"] != false || !strings.Contains(w, "另一个会话") ||
		len(f.started()) != 1 || len(f.prompted()) != 0 {
		t.Fatalf("resume-send into another session = %d %v, prompts %q", code, r, f.prompted())
	}

	code, r = postSessionCommand(h, "resume-send", view["h-off"], send)
	runs := f.started()
	if code != http.StatusOK || r["pane_id"] != "w1:p1" || r["sid"] != view["h-off"]["sid"] || r["sent"] != true || len(runs) != 2 ||
		!slices.Equal(f.prompted(), []string{"接着做"}) {
		t.Fatalf("resume-send = %d %v, %d starts, prompts %q", code, r, len(runs), f.prompted())
	}
	if args := strings.Join(runs[1], " "); !strings.Contains(args, "--permission-mode dontAsk --resume "+native) || !strings.Contains(args, "--model opus") ||
		strings.Contains(args, "--dangerously-skip-permissions") {
		t.Fatalf("resumed with %q", args)
	}

	for _, tc := range []struct {
		why   string
		herdr func(*sessionHerdr)
	}{
		{"not listed yet", func(*sessionHerdr) {}},
		{"listed", func(f *sessionHerdr) { f.listed = true }},
		{"herdr can't list", func(f *sessionHerdr) { f.down = true }},
	} {
		f.set(tc.herdr)
		if code, r := postSessionCommand(h, "resume", view["h-off"], map[string]any{}); code != http.StatusConflict || r["code"] != "session_live" || r["pane_id"] != "w1:p1" {
			t.Errorf("resume of a running session, %s = %d %v", tc.why, code, r)
		}
	}
	if n := len(f.started()); n != 2 {
		t.Fatalf("%d starts, want 2", n)
	}
}

func TestResumeSendSettings(t *testing.T) {
	h, f := sessionCommandHub(t)
	const native = "55555555-5555-4555-8555-555555555555"
	e := &Ended{ID: "off", Kind: "claude", Session: native, Cwd: h.dir, Model: "opus", Effort: "low", Perm: offDutyPerm("claude", "auto"), Reason: "off_duty", Ended: time.Now()}
	history.Lock()
	history.list, history.loaded = []*Ended{e}, true
	history.Unlock()
	f.set(func(f *sessionHerdr) { f.told = native })
	target := map[string]any{"id": e.ID, "sid": h.srv.endedViews([]*Ended{e})[0].SID, "machine": "", "kind": e.Kind, "session": native}
	input := map[string]any{"prompt": "继续", "model": "sonnet", "effort": "high", "permission": "plan", "args": []string{"--resume", "other"}}
	code, r := postSessionCommand(h, "resume-send", target, input)
	runs := f.started()
	if code != http.StatusOK || len(runs) != 1 || !strings.Contains(strings.Join(runs[0], " "), "--model sonnet --effort high --permission-mode plan --resume "+native) ||
		!slices.Equal(f.prompted(), []string{"继续"}) || h.srv.herdr.Perm("w1:p1") != "plan" || e.Model != "opus" || e.Effort != "low" || *e.Perm != "auto" {
		t.Fatalf("resume-send = %d %v, starts %q, prompts %q, history %+v", code, r, runs, f.prompted(), e)
	}
}

// A Calico-launched Claude receives its first task through stdin only after
// Herdr reports the right session. A retried operation cannot repeat it.
func TestResumeSendClaudeStdin(t *testing.T) {
	const native, other = "55555555-5555-4555-8555-555555555555", "88888888-8888-4888-8888-888888888888"
	const task = "--help \n下一行 '$(echo hello)'"
	for _, tc := range []struct {
		name, told, msg string
	}{
		{"same", native, task},
		{"another", other, task},
		{"held", native, task},
		{"slow-dialog", native, task},
		{"timeout", native, task},
		{"late", native, task},
		{"long", native, strings.Repeat("x", claudeStdinLimit+1)},
		{"image", native, "看图\n\n附件：\n/tmp/picture.png"},
		{"pasted", native, "看图 /tmp/screen shot.JPG"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, f := sessionCommandHub(t)
			e := &Ended{Kind: "claude", Session: native, Cwd: h.dir, CalicoBorn: true, Reason: "off_duty", Ended: time.Now()}
			h.srv.remember(e)
			dialogDelay, held := map[string]time.Duration{"held": 0, "slow-dialog": 1400 * time.Millisecond, "timeout": -1}[tc.name]
			f.set(func(f *sessionHerdr) {
				f.told, f.late, f.noHook, f.dialogDelay = tc.told, tc.name == "late", held, dialogDelay
			})
			target := map[string]any{"id": e.ID, "sid": h.srv.endedViews([]*Ended{e})[0].SID, "machine": "", "kind": e.Kind, "session": native}
			op := opID(1)
			for range 2 {
				code, r := postOp(h, op, "resume-send", target, map[string]any{"prompt": tc.msg, "model": "sonnet", "permission": "plan"})
				if held {
					note, _ := r["warning"].(string)
					want := "确认或登录"
					if tc.name == "timeout" {
						want = "尚未确认提交"
					}
					if code != 202 || r["delivery"] != "held" || r["sent"] != true || !strings.Contains(note, want) || !strings.Contains(note, "勿重复发送") {
						t.Fatalf("waiting for submit: %d %v", code, r)
					}
				} else if tc.told == native {
					if code != 200 || r["delivery"] != "written" || r["sent"] != true {
						t.Fatalf("resumed: %d %v", code, r)
					}
				} else if code != 202 || r["delivery"] != "rejected" || r["sent"] != false {
					t.Fatalf("wrong session: %d %v", code, r)
				}
			}
			runs := f.started()
			if len(runs) != 1 || !strings.Contains(strings.Join(runs[0], " "), "--model sonnet --permission-mode plan --resume "+native) || slices.Contains(runs[0], tc.msg) {
				t.Fatalf("unexpected starts %q", runs)
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			switch tc.name {
			case "late", "long", "image", "pasted":
				if !slices.Equal(f.prompts, []string{tc.msg}) || (f.stdin != nil) != f.late || f.late && <-f.stdin != "" {
					t.Fatal("expected agent.prompt alone, with an empty pipe on timeout")
				}
			default:
				if f.stdin == nil || len(f.prompts) != 0 {
					t.Fatal("expected stdin alone")
				}
				if msg := <-f.stdin; tc.told == native && msg != task || tc.told != native && msg != "" {
					t.Fatalf("sent %q to %s", msg, tc.told)
				}
			}
		})
	}
}

func TestResumeSendAgyPermission(t *testing.T) {
	for _, keep := range []bool{true, false} {
		t.Run(map[bool]string{true: "keep", false: "clear"}[keep], func(t *testing.T) {
			h, f := sessionCommandHub(t)
			t.Cleanup(func() { forgetAgySession("w1:p1") })
			fakeAgentBins(t, "agy")
			e := &Ended{Kind: "agy", Session: actionsTestSession, Cwd: h.dir, CalicoBorn: true, Reason: "off_duty", Perm: offDutyPerm("agy", "auto"), Ended: time.Now()}
			h.srv.remember(e)
			f.set(func(f *sessionHerdr) { f.told = e.Session })
			target := map[string]any{"id": e.ID, "sid": h.srv.endedViews([]*Ended{e})[0].SID, "machine": "", "kind": e.Kind, "session": e.Session}
			input := map[string]any{"prompt": "继续"}
			if !keep {
				input["permission"] = ""
			}
			code, r := postSessionCommand(h, "resume-send", target, input)
			want := []string{"--conversation", e.Session}
			if keep {
				want = append([]string{"--mode", "auto"}, want...)
			}
			if runs := f.started(); code != 200 || len(runs) != 1 || !slices.Equal(runs[0], want) || !slices.Equal(f.prompted(), []string{"继续"}) {
				t.Fatalf("keep %v: %d %v, starts %q, prompts %q", keep, code, r, runs, f.prompted())
			}
		})
	}
}

// An already loaded thread ignores resume flags. The first prompt must wait for
// the daemon to accept the settings, even if its terminal is ready.
func TestResumeSendCodex(t *testing.T) {
	for _, mode := range []string{"standalone", "custom", "applied", "refused"} {
		t.Run(mode, func(t *testing.T) {
			h, f := sessionCommandHub(t)
			fakeAgentBins(t, "codex")
			e := &Ended{ID: "off", Kind: "codex", Session: actionsTestSession, Cwd: h.dir, CalicoBorn: true, Reason: "off_duty", Ended: time.Now()}
			if mode == "applied" {
				e.Model, e.Effort, e.Perm = "gpt-x", "high", offDutyPerm("codex", "auto-review")
			} else if mode == "custom" {
				e.Perm = offDutyPerm("codex", codexCustom)
			}
			history.Lock()
			history.list, history.loaded = []*Ended{e}, true
			history.Unlock()
			f.set(func(f *sessionHerdr) { f.told = e.Session })
			target := map[string]any{"id": e.ID, "sid": h.srv.endedViews([]*Ended{e})[0].SID, "machine": "", "kind": e.Kind, "session": e.Session}
			input := map[string]any{"prompt": "继续", "model": "gpt-x", "effort": "high", "permission": "auto-review"}
			if mode == "applied" {
				input = map[string]any{"prompt": "继续"} // no picks: apply the saved mode through the daemon too
			}
			if mode == "custom" {
				t.Setenv("CODEX_HOME", t.TempDir())
				code, r := postSessionCommand(h, "resume-send", target, map[string]any{"prompt": "继续", "permission": codexCustom})
				if runs := f.started(); code != 200 || len(runs) != 1 || slices.Contains(runs[0], "--sandbox") || slices.Contains(runs[0], "--ask-for-approval") {
					t.Fatalf("custom Codex permissions overridden: %d %v, starts %q", code, r, runs)
				}
				return
			}
			if mode == "standalone" {
				t.Setenv("CODEX_HOME", t.TempDir())
				code, r := postSessionCommand(h, "resume-send", target, input)
				perm, _ := launchPermissionArgs("codex", "auto-review")
				want := withCodexNoUpdateCheck(slices.Concat(modelArgs("codex", "gpt-x", "high"), perm, resumeArgs("codex", e.Session)))
				if runs := f.started(); code != 200 || len(runs) != 1 || !slices.Equal(runs[0], want) || !slices.Equal(f.prompted(), []string{"继续"}) {
					t.Fatalf("standalone resume = %d %v, starts %q, prompts %q", code, r, runs, f.prompted())
				}
				return
			}
			var applied map[string]any
			sock, _, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
				if method == "thread/settings/update" {
					if len(f.prompted()) != 0 {
						t.Error("message sent before settings")
					}
					applied = p
					if mode == "refused" {
						return codexRefusal("settings refused")
					}
				}
				return map[string]any{}
			})
			code, r := postSessionCommand(h, "resume-send", target, input)
			want := withCodexNoUpdateCheck([]string{"--remote", "unix://" + sock, "-c", codexThreadTitleArg, "resume", e.Session})
			if runs := f.started(); len(runs) != 1 || !slices.Equal(runs[0], want) {
				t.Fatalf("remote resume args %q, want %q", runs, want)
			}
			mu.Lock()
			defer mu.Unlock()
			if applied["threadId"] != e.Session || applied["model"] != "gpt-x" || applied["effort"] != "high" || applied["approvalsReviewer"] != "auto_review" {
				t.Fatalf("settings %v, resume-send = %d %v, starts %q", applied, code, r, f.started())
			}
			if mode == "refused" {
				if code != 202 || r["sent"] != false || len(f.prompted()) != 0 || h.srv.herdr.Perm("w1:p1") != "" {
					t.Fatalf("refused settings: %d %v, prompts %q", code, r, f.prompted())
				}
			} else if code != 200 || !slices.Equal(f.prompted(), []string{"继续"}) || h.srv.herdr.Perm("w1:p1") != "auto-review" {
				t.Fatalf("accepted settings: %d %v, prompts %q", code, r, f.prompted())
			}
		})
	}
}

// A launch command starts only a fresh session on the machine it names, with
// the picks its launch actions allow.
func TestLaunchCommandChecksSettings(t *testing.T) {
	h, f := sessionCommandHub(t)
	started := f.started
	here := map[string]any{"machine": ""}
	for _, tc := range []struct {
		why    string
		target map[string]any
		input  map[string]any
		code   int
	}{
		{"resume args", here, map[string]any{"kind": "claude", "cwd": h.dir, "args": resumeArgs("claude", "55555555-5555-4555-8555-555555555555")}, 400},
		{"another machine than its target", here, map[string]any{"kind": "claude", "cwd": h.dir, "machine": "mac"}, 400},
		{"a session's target", map[string]any{"machine": "", "sid": "s1"}, map[string]any{"kind": "claude", "cwd": h.dir}, 400},
		{"an offline machine", map[string]any{"machine": "mac"}, map[string]any{"kind": "claude", "machine": "mac"}, 503},
		{"another agent's mode", here, map[string]any{"kind": "codex", "cwd": h.dir, "permission": "plan"}, 400},
		{"an effort a model sets itself", here, map[string]any{"kind": "cursor", "cwd": h.dir, "model": "claude-opus-4-8[context=1m,effort=high]", "effort": "max"}, 400},
		{"an effort for a shell", here, map[string]any{"kind": "shell", "cwd": h.dir, "effort": "high"}, 400},
		{"a model for a shell", here, map[string]any{"kind": "shell", "cwd": h.dir, "model": "opus"}, 400},
		{"an unknown agent", here, map[string]any{"kind": "nope", "cwd": h.dir}, 400},
	} {
		if code, r := postSessionCommand(h, "launch", tc.target, tc.input); code != tc.code || r["error"] == nil {
			t.Errorf("%s: %d %v, want %d", tc.why, code, r, tc.code)
		}
	}
	if n := len(started()); n != 0 {
		t.Fatalf("refused launches started %d agents", n)
	}
	code, r := postSessionCommand(h, "launch", here, map[string]any{"kind": "claude", "name": "fresh", "cwd": h.dir, "model": "opus", "permission": "plan"})
	if runs := started(); code != http.StatusOK || r["pane_id"] != "w1:p1" || len(runs) != 1 || !strings.Contains(strings.Join(runs[0], " "), "--permission-mode plan") {
		t.Fatalf("launch = %d %v, started %q", code, r, runs)
	}
}

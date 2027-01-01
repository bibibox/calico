package calico

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const terminalWarmAPI = "/api/super/project-sessions/prewarm"

type launchTerminal struct {
	sync.Mutex
	label, name, terminal   string
	created, closed, starts int
	stdin                   <-chan string
	argv                    []string
	session, prompt, typed  string
}

func warmHub(t *testing.T, kind string) (*testAPIHub, *launchTerminal, map[string]any) {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	fakeAgentBins(t, kind)
	h := newTestAPIHub(t, "hub")
	s := h.srv
	s.native.ctx = t.Context()
	claude := fakeClaudeStdin(t)
	f := &launchTerminal{terminal: "term1"}
	startFakeHerdrSocket(t, filepath.Join(h.dir, "herdr.sock"), func(method string, p map[string]any) (any, *HerdrError, bool) {
		f.Lock()
		defer f.Unlock()
		ws := Workspace{ID: "w1", Label: f.label, PaneCount: 1}
		pane := Pane{ID: "w1:p1", WorkspaceID: "w1", TerminalID: f.terminal, Agent: &kind}
		agent := Agent{Name: &f.name, Agent: &kind, PaneID: pane.ID, WorkspaceID: ws.ID}
		if f.name == "" {
			agent.Name = nil
		}
		if f.session != "" {
			agent.Session = &struct {
				Kind  string `json:"kind"`
				Value string `json:"value"`
			}{"id", f.session}
		}
		switch method {
		case "workspace.create":
			f.created++
			f.label = p["label"].(string)
			return map[string]any{"workspace": ws, "root_pane": pane}, nil, false
		case "workspace.list":
			return map[string]any{"workspaces": []Workspace{ws}}, nil, false
		case "workspace.rename":
			f.label = p["label"].(string)
		case "pane.list":
			return map[string]any{"panes": []Pane{pane}}, nil, false
		case "pane.close":
			f.closed++
		case "pane.send_input":
			args, in, err := claude(s, p)
			if err != nil {
				t.Errorf("launch Claude: %v", err)
				return nil, &HerdrError{Code: "failed"}, false
			}
			f.session, f.stdin, f.argv = claudeSessionArg(args), in, args
		case "agent.start":
			f.starts++
			if f.starts == 1 {
				return nil, &HerdrError{Code: "agent_pane_busy"}, false
			}
			f.name = p["name"].(string)
		case "agent.rename":
			f.name = p["name"].(string)
		case "agent.get":
			return map[string]any{"agent": agent}, nil, false
		case "agent.list":
			return map[string]any{"agents": []Agent{agent}}, nil, false
		case "pane.process_info":
			proc := PaneProcess{Name: kind, Argv: append([]string{kind}, f.argv...), PID: 123}
			return map[string]any{"process_info": PaneProcessInfo{ShellPID: 122, ForegroundGroupID: 123, ForegroundProcesses: []PaneProcess{proc}}}, nil, false
		case "pane.read":
			const rule = "────────────────────────────\n"
			text := rule + "❯\u00a0" + f.typed + "\n" + rule
			if kind == "agy" {
				text = "Antigravity CLI 1.6.5\n" + rule + ">\n" + rule + "? for shortcuts    Gemini 4 Neon · medium\n"
				if f.typed != "" {
					text = rule + "> first\n" + rule + "  Gemini 4 Neon · medium\n"
				}
			}
			return map[string]any{"read": ReadResult{Text: text}}, nil, false
		case "agent.prompt":
			f.prompt += p["text"].(string)
		case "pane.send_text":
			f.typed += p["text"].(string)
		case "pane.send_keys":
			f.typed += p["keys"].([]any)[0].(string)
		}
		return map[string]any{}, nil, false
	})
	perm := "plan"
	if kind == "agy" {
		perm = "request-review"
		if err := os.MkdirAll(filepath.Dir(agySettings(h.dir)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	body := withLaunch(projectLaunchBody("", kind, "", "", "~"), "permission", perm, "warm", "1234567890000.0123456789abcdef0123456789abcdef")
	return h, f, body
}

func warmForTest(t *testing.T, h *testAPIHub, body map[string]any) *preparedTerminal {
	t.Helper()
	if err := trustLocalFolder(body["kind"].(string), h.dir, h.dir); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		resp, raw := h.doOwner("POST", terminalWarmAPI, body)
		if resp.StatusCode != 200 || !strings.Contains(string(raw), `"accepted":true`) {
			t.Fatalf("prepare: %d %s", resp.StatusCode, raw)
		}
	}
	p := &h.srv.terminals
	p.Lock()
	w := p.m[body["warm"].(string)]
	p.Unlock()
	if w == nil {
		t.Fatal("prewarm missing")
	}
	return w
}

func TestTerminalPrewarmFirstSend(t *testing.T) {
	for _, name := range []string{"claude", "claude after EOF", "claude with an image", "agy"} {
		t.Run(name, func(t *testing.T) {
			kind, prompt := strings.Fields(name)[0], "first"
			if name == "claude with an image" {
				prompt = "first\n附件：\n/tmp/a.png"
			}
			h, f, body := warmHub(t, kind)
			w := warmForTest(t, h, body)
			s := h.srv
			if name != "claude" {
				<-w.ready
				if !w.ok {
					t.Fatal("did not start")
				}
				snap := s.fetchHerdrSnapshot(t.Context())
				if len(snap.ws)+len(snap.agents)+len(snap.panes) != 0 || !snap.agentsOK || countProjectLaunches(t, s.sup.db) != 0 || s.herdr.Born("w1:p1") {
					t.Fatal("published the draft before its first send")
				}
				if name == "claude after EOF" {
					w.input.until = time.Now() // at EOF, before the timer fires
				}
			}
			resp, raw := h.doOwner("POST", projectLaunchAPI, withLaunch(body, "prompt", prompt, "title", "title"))
			var r struct {
				Sent bool
				SID  string
			}
			if resp.StatusCode != 200 || json.Unmarshal(raw, &r) != nil || !r.Sent || r.SID == "" || !s.herdr.Born("w1:p1") ||
				s.herdr.Perm("w1:p1") != body["permission"] || countProjectLaunches(t, s.sup.db) != 1 || s.dropTerminal(body["warm"].(string), nil) {
				t.Fatalf("launch: %d %s", resp.StatusCode, raw)
			}
			f.Lock()
			defer f.Unlock()
			var recorded string
			if err := s.sup.db.QueryRow("SELECT name FROM project_launches WHERE pane = ?", "w1:p1").Scan(&recorded); err != nil || recorded != f.name {
				t.Fatalf("recorded name %q, want %q (%v)", recorded, f.name, err)
			}
			if f.created != 1 || f.closed != 0 || f.label != "title" || !strings.HasPrefix(f.name, "ps-") {
				t.Fatalf("did not adopt one terminal: starts %d, closed %d, label %q, name %q", f.created, f.closed, f.label, f.name)
			}
			if kind == "agy" {
				if f.typed != "\x1b[200~first\x1b[201~enter" || f.prompt != "" || f.starts != 2 {
					t.Fatalf("typed %q, prompt %q, starts %d", f.typed, f.prompt, f.starts)
				}
			} else if got := <-f.stdin; got+f.prompt != prompt || (got == prompt) != (name == "claude") || w.input.session != f.session {
				t.Fatalf("stdin %q, prompt %q, session %q", got, f.prompt, f.session)
			}
		})
	}
}

func TestTerminalPrewarmCleanup(t *testing.T) {
	for _, name := range []string{"cancel", "restart", "lost rename", "reused pane", "trust revoked", "agy used", "agy draft"} {
		t.Run(name, func(t *testing.T) {
			h, f, body := warmHub(t, "agy")
			s := h.srv
			_, raw := h.doOwner("POST", terminalWarmAPI, body)
			if !strings.Contains(string(raw), `"accepted":false`) {
				t.Fatal("prepared untrusted folder")
			}
			w := warmForTest(t, h, body)
			<-w.ready
			switch name {
			case "cancel":
				h.doOwner("POST", terminalWarmAPI, withLaunch(body, "cancel", true))
			case "trust revoked":
				if err := os.WriteFile(agySettings(h.dir), []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
				_, raw := h.doOwner("POST", projectLaunchAPI, withLaunch(body, "prompt", "first"))
				if !strings.Contains(string(raw), `"sent":true`) {
					t.Fatalf("cold start: %s", raw)
				}
			default:
				s.terminals.take(body["warm"].(string), w)
				switch name {
				case "reused pane":
					f.Lock()
					f.terminal = "term2"
					f.Unlock()
					if panes, err := s.herdr.Panes(t.Context()); err != nil || len(panes) != 1 {
						t.Fatalf("hidden a different terminal: %v %v", panes, err)
					}
				case "lost rename":
					f.Lock()
					w.owner.Target, f.label = "custom", "custom"
					f.Unlock()
					if !w.owner.update(s) {
						t.Fatal("record rename")
					}
				case "agy used":
					f.Lock()
					f.session = newUUIDv4()
					f.Unlock()
				case "agy draft":
					f.Lock()
					f.typed = "writing"
					f.Unlock()
				}
				if name != "restart" && name != "lost rename" && w.owner.usable(t.Context(), s, nil) {
					t.Fatal("would send to an already used terminal")
				}
				s.reapPrewarms(t.Context())
			}
			nativeWait(t, func() bool { _, err := os.Stat(w.owner.path(s)); return os.IsNotExist(err) })
			f.Lock()
			defer f.Unlock()
			if name == "trust revoked" {
				if f.created != 2 || f.closed != 0 {
					t.Fatalf("wrong launch: %d starts, %d closed", f.created, f.closed)
				}
			} else if (f.closed == 1) != (name == "cancel" || name == "restart" || name == "lost rename") || f.prompt != "" {
				t.Fatalf("closed %d, typed %q prompt %q", f.closed, f.typed, f.prompt)
			}
		})
	}
}

func TestTerminalPrewarmClaudeRecovery(t *testing.T) {
	for _, cause := range []string{"submit hook", "transcript after restart", "draft", "before rename", "replaced before rename"} {
		t.Run(cause, func(t *testing.T) {
			h, f, body := warmHub(t, "claude")
			w := warmForTest(t, h, body)
			<-w.ready
			s, o := h.srv, w.owner
			s.terminals.take(body["warm"].(string), w)
			w.input.close()
			<-f.stdin
			switch cause {
			case "submit hook":
				s.claudeTold(claudeRequest{Pane: o.Pane, Session: o.Session, Event: "UserPromptSubmit"})
			case "transcript after restart":
				writeClaudeSession(t, s.claudeConfigDir(), claudeProjectSlug(h.dir), o.Session+".jsonl", claudeMainLines(o.Session, h.dir, time.Now(), "private"), time.Now())
			case "draft":
				f.Lock()
				f.typed = "writing"
				f.Unlock()
			case "before rename", "replaced before rename":
				o.PID = 0
				if !o.update(s) {
					t.Fatal("save receipt before rename")
				}
				f.Lock()
				f.name = ""
				if cause == "replaced before rename" {
					f.argv = []string{"--session-id", newUUIDv4()} // even if agent.get is stale
				}
				f.Unlock()
			}
			if owned, err := o.owns(t.Context(), s, false); err != nil || owned {
				t.Fatalf("would adopt used Claude: %v %v", owned, err)
			}
			s.reapPrewarms(t.Context())
			f.Lock()
			defer f.Unlock()
			if (f.closed == 1) != (cause == "before rename") {
				t.Fatalf("closed %d terminals", f.closed)
			}
		})
	}
}

func TestTerminalPrewarmConfigFiles(t *testing.T) {
	s := &Server{home: t.TempDir()}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	cwd := filepath.Join(s.home, "work")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ kind, file string }{
		{"claude", ".mcp.json"}, // inherited from the parent
		{"agy", ".gemini/config/mcp_config.json"},
		{"agy", "work/.agents/hooks.json"},
	} {
		if err := trustLocalFolder(tc.kind, s.home, cwd); err != nil {
			t.Fatal(err)
		}
		a := &agentRun{canon: tc.kind, cwd: cwd}
		before := s.terminalConfig(a)
		if err := writeFileAtomic0600(filepath.Join(s.home, tc.file), []byte("{}")); err != nil {
			t.Fatal(err)
		}
		if after := s.terminalConfig(a); before == "" || after == "" || after == before {
			t.Fatalf("did not track %s", tc.file)
		}
	}
}

func TestTerminalPrewarmClaudeConfig(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	// The home is a link, as on a Devbox; Claude trusts the real path only.
	home, project, moved := filepath.Join(t.TempDir(), "home"), filepath.Join(root, "project"), filepath.Join(root, "moved")
	if err := errors.Join(os.Mkdir(project, 0700), os.MkdirAll(filepath.Join(moved, "project"), 0700), os.Symlink(root, home)); err != nil {
		t.Fatal(err)
	}
	s := &Server{home: home}
	a := &agentRun{canon: "claude", cwd: filepath.Join(home, "project")}
	const trusted = `":{"hasTrustDialogAccepted":true,"disabledMcpServers":["two"]}`
	cfg := `{"mcpServers":{"one":{"command":"a"}},"projects":{"` + project + trusted + `,"` + moved + "/project" + trusted + `}}`
	state := func(raw string) string {
		if err := writeFileAtomic0600(claudeStateFile(root), []byte(raw)); err != nil {
			t.Fatal(err)
		}
		return s.terminalConfig(a)
	}
	before := state(cfg)
	if before == "" || state(strings.Replace(cfg, `"a"`, `"b"`, 1)) == before || state(strings.Replace(cfg, "two", "one", 1)) == before {
		t.Fatal("ignored user or project MCP settings")
	}
	if err := errors.Join(os.Remove(home), os.Symlink(moved, home)); err != nil {
		t.Fatal(err)
	}
	if after := state(cfg); after == "" || after == before {
		t.Fatal("would adopt a Claude running in the directory the link led to before")
	}
	if err := writeFileAtomic0600(filepath.Join(root, "settings.json"), []byte(`{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"echo start"}]}]}}`)); err != nil {
		t.Fatal(err)
	}
	if s.terminalConfig(a) != "" {
		t.Fatal("would run a custom hook before send")
	}
}

// Herdr may not answer its first scrollback read while Claude receives a
// prompt. The next transcript poll still needs to show the reply.
func TestStreamChatClaudeStartupRead(t *testing.T) {
	resetClaimedForTest(t)
	h := newTestAPIHub(t, "hub")
	s := h.srv
	const pane = "w1:p1"
	s.herdr.SetBorn(pane, true)
	log := filepath.Join(h.dir, "first.jsonl")
	release := make(chan struct{})
	defer close(release)
	startFakeHerdrSocket(t, filepath.Join(h.dir, "herdr.sock"), func(method string, p map[string]any) (any, *HerdrError, bool) {
		if method == "agent.get" {
			return map[string]any{"agent": map[string]any{"agent": "claude", "agent_status": "idle", "agent_session": map[string]string{"kind": "path", "value": log}}}, nil, false
		}
		if p["source"] == "recent_unwrapped" {
			if err := os.WriteFile(log, []byte(`{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"reply"}]}}`+"\n"), 0600); err != nil {
				t.Error(err)
			}
			<-release
		}
		return map[string]any{}, nil, false
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
	req.SetPathValue("id", pane)
	rec := newSSETestRecorder()
	done := make(chan struct{})
	go func() { defer close(done); s.streamChat(rec, req) }()
	defer func() { cancel(); <-done }()
	for {
		select {
		case <-ctx.Done():
			t.Fatal("a stalled startup probe held back the first reply")
		case <-rec.flushed:
			for _, e := range rec.events() {
				if e.Event == "patch" {
					return
				}
			}
		}
	}
}

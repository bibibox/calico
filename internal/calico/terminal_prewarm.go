package calico

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// A native terminal cannot move to another directory or change its launch
// flags after startup. Prepare only existing, explicitly trusted folders.
// Re-read trust and the relevant settings before releasing any input.
func (s *Server) agyTerminalConfig(cwd string) string {
	var cfg struct{ TrustedWorkspaces []string }
	b, err := os.ReadFile(agySettings(s.home))
	if err != nil || json.Unmarshal(b, &cfg) != nil || !slices.Contains(cfg.TrustedWorkspaces, cwd) {
		return ""
	}
	hash := sha256.New()
	hash.Write(b)
	root := filepath.Join(s.home, ".gemini")
	// AGY runs these hooks only on first input.
	paths := []string{filepath.Join(root, "config", "mcp_config.json")}
	for _, dir := range []string{root, filepath.Join(root, "config"), filepath.Join(root, "antigravity-cli"),
		filepath.Join(cwd, ".agent"), filepath.Join(cwd, ".agents")} {
		paths = append(paths, filepath.Join(dir, "hooks.json"))
	}
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return ""
		}
		hash.Write([]byte(path))
		hash.Write(b)
	}
	return string(hash.Sum(nil))
}

func (s *Server) terminalConfig(a *agentRun) string {
	if a.canon == "agy" {
		return s.agyTerminalConfig(a.cwd)
	}
	// The new-session page treats other Magpie sources as separate
	// engines. Never reuse one after changing its gateway or credential.
	if magpieAtRe.MatchString(a.launch.model) {
		return ""
	}
	// Claude files trust and project settings under the directory's real
	// path; a.cwd is under the home as spelled, which may itself be a link.
	cwd, err := filepath.EvalSymlinks(a.cwd)
	if err != nil {
		return ""
	}
	// Ignore Claude's unrelated, frequently updated counters, but include
	// both levels of server definitions and enable / disable lists.
	type access struct {
		HasTrustDialogAccepted, EnableAllProjectMcpServers bool
		McpServers                                         json.RawMessage
		EnabledMcpjsonServers, DisabledMcpjsonServers      []string
		EnabledMcpServers, DisabledMcpServers              []string
	}
	var cfg struct {
		access
		Projects map[string]access
	}
	b, err := os.ReadFile(claudeStateFile(envOr("CLAUDE_CONFIG_DIR", s.home)))
	if err != nil || json.Unmarshal(b, &cfg) != nil || !cfg.Projects[cwd].HasTrustDialogAccepted {
		return ""
	}
	hash := sha256.New()
	json.NewEncoder(hash).Encode([]any{cwd, cfg.access, cfg.Projects[cwd]})

	// A trusted CLI initializes its enabled plugins and MCP servers as
	// usual. Leave explicit startup / shutdown hooks to the real launch.
	root, policy := s.claudeConfigDir(), "/etc/claude-code"
	if runtime.GOOS == "darwin" {
		policy = "/Library/Application Support/ClaudeCode"
	}
	paths := []string{filepath.Join(root, "settings.json"), filepath.Join(cwd, ".claude", "settings.json"),
		filepath.Join(cwd, ".claude", "settings.local.json"),
		filepath.Join(policy, "managed-settings.json"), filepath.Join(policy, "managed-mcp.json")}
	for dir := cwd; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		paths = append(paths, filepath.Join(dir, ".mcp.json"))
	}
	dropins, err := os.ReadDir(filepath.Join(policy, "managed-settings.d"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return ""
	}
	for _, item := range dropins {
		if strings.HasSuffix(item.Name(), ".json") {
			paths = append(paths, filepath.Join(policy, "managed-settings.d", item.Name()))
		}
	}
	herdrHook := "bash '" + filepath.Join(root, "hooks", "herdr-agent-state.sh") + "' session"
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		var settings struct {
			Hooks map[string][]struct {
				Hooks []struct{ Type, Command string }
			}
		}
		if err != nil || json.Unmarshal(b, &settings) != nil {
			return ""
		}
		for _, event := range []string{"SessionStart", "SessionEnd"} {
			for _, group := range settings.Hooks[event] {
				for _, h := range group.Hooks {
					if event != "SessionStart" || h.Type != "command" || h.Command != herdrHook {
						return "" // don't run custom startup / exit hooks on opening a page
					}
				}
			}
		}
		hash.Write([]byte(path))
		hash.Write(b)
	}
	return string(hash.Sum(nil))
}

type terminalPrewarms struct {
	sync.Mutex
	m map[string]*preparedTerminal // draft token
}

type preparedTerminal struct {
	run    agentRun
	config string
	timer  *time.Timer
	ready  chan struct{}
	// Only read after ready closes.
	owner terminalOwner
	args  []string
	input *claudeLaunchInput
	ok    bool
}

func (w *preparedTerminal) matches(a *agentRun) bool {
	b := w.run
	return b.draft == a.draft && b.canon == a.canon && b.cwd == a.cwd && b.perm == a.perm &&
		b.launch.model == a.launch.model && b.launch.effort == a.launch.effort && slices.Equal(b.launch.flags, a.launch.flags)
}

func (s *Server) prewarmTerminal(a agentRun) bool {
	if _, _, override := s.effectiveEngineOverride(a.canon); override || s.agentMissing("", a.canon) != nil {
		return false
	}
	config := s.terminalConfig(&a)
	if config == "" {
		return false
	}
	token, p := a.draft.token, &s.terminals
	p.Lock()
	defer p.Unlock()
	w := p.m[token]
	if w != nil {
		if !w.matches(&a) || w.config != config {
			return false
		}
		w.timer.Stop()
	} else {
		if len(p.m) >= 3 { // a full CLI process tree per open tab
			return false
		}
		if p.m == nil {
			p.m = map[string]*preparedTerminal{}
		}
		w = &preparedTerminal{run: a, config: config, ready: make(chan struct{})}
		p.m[token] = w
		go func() {
			w.ok = s.prepareTerminal(w)
			close(w.ready)
			if !w.ok {
				s.dropTerminal(token, w)
			}
		}()
	}
	var expiry *time.Timer
	expiry = time.AfterFunc(time.Minute, func() {
		p.Lock()
		defer p.Unlock()
		if w.timer == expiry && p.m[token] == w {
			delete(p.m, token)
			go s.discardTerminal(w)
		}
	})
	w.timer = expiry
	return true
}

// Taking the entry transfers exclusive ownership, including an unfinished
// launch. An expiry or a late cancellation can no longer close its pane.
func (p *terminalPrewarms) take(token string, want *preparedTerminal) *preparedTerminal {
	p.Lock()
	defer p.Unlock()
	w := p.m[token]
	if w == nil || (want != nil && want != w) {
		return nil
	}
	delete(p.m, token)
	w.timer.Stop()
	return w
}

func (s *Server) dropTerminal(token string, want *preparedTerminal) bool {
	if w := s.terminals.take(token, want); w != nil {
		go s.discardTerminal(w)
		return true
	}
	return false
}

func (s *Server) prepareTerminal(w *preparedTerminal) bool {
	ctx, cancel := context.WithTimeout(s.native.ctx, 10*time.Second)
	defer cancel()
	a := &w.run
	args, env := s.freshNativeLaunch(ctx, a.canon, slices.Clone(a.launch.flags))
	if a.canon == "claude" {
		w.input = newClaudeLaunchInput()
		if w.input == nil {
			return false
		}
		w.input.session = newUUIDv4()
		var err error
		args, env, err = s.nativeClaudeLaunch(ctx, append(args, "--session-id", w.input.session), a.cwd, env, true, false, w.input)
		if err != nil {
			return false
		}
	}
	w.args = args
	o := &w.owner
	o.Tag = "draft-" + strings.ToLower(rand.Text())
	o.Kind, o.Name = a.canon, newProjectRunName()
	if w.input != nil {
		o.Session = w.input.session
	}
	if !s.parkTerminal(ctx, o, a.cwd, env) {
		return false
	}
	if w.input != nil {
		if w.input.start(ctx, s, o.Pane, o.Name, args) != nil {
			return false
		}
	} else {
		params := map[string]any{"kind": a.canon, "name": o.Name, "pane_id": o.Pane, "timeout_ms": 8000}
		if len(args) != 0 {
			params["args"] = args
		}
		for {
			err := s.herdr.Call(ctx, "agent.start", params, nil)
			if err == nil {
				break
			}
			var he *HerdrError
			if !errors.As(err, &he) || he.Code != "agent_pane_busy" || ctx.Err() != nil {
				return false
			}
			time.Sleep(50 * time.Millisecond) // the new shell is still initializing
		}
	}
	// agent.start can return before the shell has run AGY.
	for {
		if agent, err := s.agentIn(ctx, o.Pane); err == nil && deref(agent.Agent) == o.Kind && deref(agent.Name) == o.Name {
			if pid, _, err := o.foreground(ctx, s.herdr); err == nil && pid > 0 {
				o.PID = pid
				return o.update(s)
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (s *Server) takeTerminal(caller context.Context, a *agentRun) *terminalOwner {
	w := s.terminals.take(a.draft.token, nil)
	if w == nil {
		return nil
	}
	claimed := false
	defer func() {
		if !claimed {
			// Herdr can block other RPCs while closing a terminal. Let
			// the ordinary launch finish first.
			context.AfterFunc(caller, func() { s.discardTerminal(w) })
		}
	}()
	if !w.matches(a) || terminalCommand(a.prompt) {
		return nil
	}
	ctx, cancel := context.WithTimeout(caller, 1500*time.Millisecond)
	defer cancel()
	select {
	case <-ctx.Done():
		return nil
	case <-w.ready:
	}
	if w.ok && w.input != nil && !claudeStdinPrompt(a.prompt) {
		w.input.until = time.Now() // leave it to the TUI: usable closes the pipe and waits for its input box
	}
	o, h := &w.owner, s.herdr
	if !w.ok || w.config != s.terminalConfig(a) || !o.usable(ctx, s, w.input) {
		return nil
	}
	// AGY can take input while Herdr still refuses agent.rename. Keep
	// the prepared agent's unique name, including in its binding and record.
	label := a.label
	if label == a.name {
		label = o.Name
	}
	// The rename can take effect even if its reply gets lost.
	o.Target = label
	if !o.update(s) || h.Call(ctx, "workspace.rename", map[string]any{"workspace_id": o.WorkspaceID, "label": label}, nil) != nil {
		return nil
	}
	claimed = true
	a.name, a.id.name = o.Name, o.Name
	a.stdin, a.agyInput = w.input, a.canon == "agy"
	h.Remember(o.Pane, a.name)
	s.preparePaneLaunch(caller, "", a.canon, o.Pane, a.name, a.cwd, a.prompt, w.args)
	h.SetBorn(o.Pane, true)
	a.id.attach(o.Pane)
	o.release(s)
	notifyWorkspaceCreated(caller, o.Pane, o.WorkspaceID)
	return o
}

func (o *terminalOwner) usable(ctx context.Context, s *Server, input *claudeLaunchInput) bool {
	if owns, _ := o.owns(ctx, s, false); !owns {
		return false
	}
	if input == nil {
		return true
	}
	// Leave time to verify the binding before a pipe write. At the
	// boundary, finish an empty stdin now and give the TUI a moment to
	// draw. input.ready will leave delivery exclusively to agent.prompt.
	if time.Until(input.until) > 150*time.Millisecond {
		return true
	}
	input.expire.Stop()
	input.writer.Close()
	wait, cancel := context.WithTimeout(ctx, 350*time.Millisecond)
	defer cancel()
	for {
		rr, err := s.herdr.Read(wait, o.Pane, "visible", "ansi", 0)
		if err != nil || screenAsks(stripANSI(rr.Text)) {
			return false
		}
		if typed, _, ok := promptBox(rr.Text); ok {
			return typed == ""
		}
		select {
		case <-wait.Done():
			return false
		case <-time.After(30 * time.Millisecond):
		}
	}
}

func (s *Server) discardTerminal(w *preparedTerminal) {
	<-w.ready
	if w.input != nil {
		w.input.close()
	}
	if w.owner.Tag != "" {
		s.reapTerminal(s.native.ctx, &w.owner)
	}
}

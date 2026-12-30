package calico

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Keep these workspaces out of all Hub lists, including title matching and
// worker discovery. Creation and list reads are ordered so a fast Herdr event
// cannot expose the shell before workspace.create returns its ID.
type parkedWorkspaces struct {
	sync.RWMutex
	ids map[string]terminalOwner // by local workspace ID
}

func (p *parkedWorkspaces) contains(item json.RawMessage) bool {
	var v struct {
		WorkspaceID string `json:"workspace_id"`
		PaneID      string `json:"pane_id"`
		TerminalID  string `json:"terminal_id"`
		Label, Name string
	}
	if json.Unmarshal(item, &v) != nil {
		return false
	}
	o, ok := p.ids[v.WorkspaceID]
	return ok && (v.PaneID == "" || v.PaneID == o.Pane) && (v.TerminalID == "" || v.TerminalID == o.Terminal) &&
		(v.Label == "" || v.Label == o.Tag || v.Label == o.Target) && (v.Name == "" || v.Name == o.Name)
}

// A private receipt, written before creation and updated as IDs become
// known. Never close by workspace or pane ID alone: Herdr can reuse both.
type terminalOwner struct {
	Tag, Target, Name, Kind, WorkspaceID, Pane, Terminal, Session string
	PID                                                           int
}

func (o *terminalOwner) path(s *Server) string {
	return filepath.Join(s.calicoDataDir(), "prewarm", o.Tag)
}

func (o *terminalOwner) save(s *Server) error {
	b, _ := json.Marshal(o)
	return writeFileAtomic0600(o.path(s), b)
}

func (s *Server) parkTerminal(ctx context.Context, o *terminalOwner, cwd string, env map[string]string) bool {
	if o.save(s) != nil {
		return false
	}
	p := &s.herdr.parked
	p.Lock()
	defer p.Unlock()
	root, err := s.herdr.createWorkspace(ctx, "", cwd, o.Tag, env)
	if err != nil || root.WorkspaceID == "" {
		return false
	}
	o.WorkspaceID, o.Pane, o.Terminal = root.WorkspaceID, root.ID, root.TerminalID
	if p.ids == nil {
		p.ids = map[string]terminalOwner{}
	}
	p.ids[o.WorkspaceID] = *o
	return o.Pane != "" && o.Terminal != "" && o.save(s) == nil
}

func (o *terminalOwner) update(s *Server) bool {
	p := &s.herdr.parked
	p.Lock()
	defer p.Unlock()
	if p.ids[o.WorkspaceID].Tag != o.Tag {
		return false
	}
	p.ids[o.WorkspaceID] = *o
	return o.save(s) == nil
}

// A person can also open the underlying Herdr terminal. A submission
// before adoption belongs to them, even before Claude writes a transcript.
func (s *Server) unparkSubmitted(pane, session string) {
	p := &s.herdr.parked
	p.RLock()
	for _, o := range p.ids {
		if o.Pane == pane && o.Session != "" && o.Session == session {
			p.RUnlock()
			o.release(s)
			return
		}
	}
	p.RUnlock()
}

func (o *terminalOwner) release(s *Server) {
	p := &s.herdr.parked
	p.Lock()
	if p.ids[o.WorkspaceID].Tag == o.Tag {
		delete(p.ids, o.WorkspaceID)
	}
	p.Unlock()
	os.Remove(o.path(s))
}

// Negative means a different foreground job, zero the workspace shell.
func (o *terminalOwner) foreground(ctx context.Context, h *Herdr) (int, []string, error) {
	pi, err := h.ProcessInfo(ctx, o.Pane)
	if err != nil {
		return 0, nil, err
	}
	if pi.ForegroundGroupID <= 0 || pi.ShellPID <= 0 {
		return -1, nil, nil
	}
	if pi.ForegroundGroupID == pi.ShellPID {
		return 0, nil, nil
	}
	for _, proc := range pi.ForegroundProcesses {
		if proc.PID == pi.ForegroundGroupID && matchesNativeAgentProcess(o.Kind, proc) {
			return proc.PID, proc.Argv, nil
		}
	}
	return -1, nil, nil
}

func (o *terminalOwner) owns(ctx context.Context, s *Server, cleanup bool) (bool, error) {
	h := s.herdr
	ws, err := h.workspacesOnMachine(ctx, "")
	if err != nil {
		return false, err
	}
	for _, w := range ws {
		renamed := o.Target != "" && o.Target == w.Label
		if w.Label != o.Tag && !renamed || w.PaneCount != 1 || o.WorkspaceID != "" && o.WorkspaceID != w.ID {
			continue
		}
		panes, err := h.PanesOnMachine(ctx, "")
		if err != nil {
			return false, err
		}
		for _, p := range panes {
			if p.WorkspaceID != w.ID || o.Pane != "" && p.ID != o.Pane || o.Terminal != "" && p.TerminalID != o.Terminal {
				continue
			}
			identified := o.WorkspaceID != "" && o.Pane != "" && o.Terminal != ""
			o.WorkspaceID, o.Pane = w.ID, p.ID
			pid, argv, err := o.foreground(ctx, h)
			if err != nil || pid < 0 || (pid != o.PID && (renamed || pid > 0 && o.PID != 0)) {
				return false, err
			}
			if !isFile(o.path(s)) || o.Session != "" && findClaudeSessionByID(s.claudeConfigDir(), o.Session, "") != "" {
				return false, nil
			}
			if pid == 0 {
				return cleanup, nil // our original shell after the CLI exited
			}
			// A crash between pane.send_input and agent.rename leaves an
			// unnamed Claude. Only its explicit launch UUID proves ownership.
			unnamed := cleanup && identified && !renamed && o.PID == 0 && o.Kind == "claude" &&
				o.Session != "" && claudeSessionArg(argv) == o.Session
			return o.unused(ctx, s, cleanup, unnamed)
		}
	}
	return false, nil
}

// Apply the same checks to cancellation, crash recovery and handoff.
// A new AGY reports no session until the first input. Claude's session ID
// is pinned at launch, so its log (checked above) tells of a first turn.
func (o *terminalOwner) unused(ctx context.Context, s *Server, cleanup, unnamed bool) (bool, error) {
	a, err := s.agentIn(ctx, o.Pane)
	if err != nil || deref(a.Agent) != o.Kind || a.Status == "working" || a.Status == "done" {
		return false, err
	}
	if name := deref(a.Name); name != o.Name && !(unnamed && (name == "" || name == o.Tag)) {
		return false, nil
	}
	if a.Session != nil && (o.Session == "" || sessionID(a.Session.Kind, a.Session.Value) != o.Session) {
		return false, nil
	}
	if !cleanup && a.Status == "blocked" {
		return false, nil
	}
	rr, err := s.herdr.Read(ctx, o.Pane, "visible", "ansi", 0)
	if err != nil {
		return false, err
	}
	if o.Kind == "agy" {
		empty, box := agyInputBox(stripANSI(rr.Text), "")
		return !box || empty, nil
	}
	typed, _, _ := promptBox(rr.Text)
	return typed == "", nil
}

// A crash leaves a receipt in this Hub's own data directory. Reap only
// terminals that still match, including a rename whose response was lost.
func (s *Server) reapPrewarms(ctx context.Context) {
	dir := filepath.Join(s.calicoDataDir(), "prewarm")
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if !strings.HasPrefix(f.Name(), "draft-") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		var o terminalOwner
		if err == nil && json.Unmarshal(b, &o) == nil && o.Tag == f.Name() {
			s.reapTerminal(ctx, &o)
		}
	}
}

func (s *Server) reapTerminal(life context.Context, o *terminalOwner) {
	ctx, cancel := context.WithTimeout(life, 3*time.Second)
	defer cancel()
	owned, err := o.owns(ctx, s, true)
	if owned {
		err = s.herdr.Call(ctx, "pane.close", map[string]any{"pane_id": o.Pane}, nil)
	}
	if err != nil && !isHerdrNotFoundErr(err) {
		if life.Err() == nil {
			time.AfterFunc(5*time.Second, func() { s.reapTerminal(life, o) })
		}
		return
	}
	o.release(s)
}

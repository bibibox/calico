package calico

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A fork's life once it is made. Codex forks in the shared daemon when one
// answers, so the new pane resumes the thread where it already is. The pane
// counts only once its own agent runs the forked session and can write it: a
// launch argument, a log that reads back or a pane prove neither. A branch
// that can't be opened so (another client holds it, Claude Code resumed a
// copy, the agent never came up) goes to history with where it came from and
// the question it was forked at: read it there now, continue it later. It is
// never forked again, and nothing is sent to it on the user's behalf.

// callCodexFork runs thread/fork in the shared daemon, else (none answers) in
// a short-lived stdio app-server. Once the request has gone to the daemon its
// answer stands, whatever it is: asking again elsewhere could fork twice.
func (s *Server) callCodexFork(ctx context.Context, bin string, params map[string]any) (json.RawMessage, error) {
	if sock := s.codexDaemonSock(); sock != "" {
		dctx, cancel := context.WithCancel(ctx)
		defer cancel()
		// The connection keeps the dial's context: bound the dial alone.
		slow := time.AfterFunc(5*time.Second, cancel)
		c, err := dialCodex(dctx, sock)
		if slow.Stop() && err == nil {
			defer c.close()
			// Both message forks and side chats load here. The daemon ignores
			// thread/resume config once it has the new thread in memory.
			if s.nativePersonal("codex", nil) {
				params["config"] = nativeCodexConfig("")
				c.withPlanPrompt(params)
			}
			var raw json.RawMessage
			if err := c.call("thread/fork", params, &raw); err != nil {
				return nil, err
			}
			return raw, nil
		}
		if err == nil {
			c.close()
		}
	}
	return codexAppServerCall(ctx, bin, true, "thread/fork", params)
}

var (
	errForkHeld   = errors.New("分叉出的会话正被别的客户端（Codex App、另一个终端或 Claude Code）打开着")
	errForkOther  = errors.New("新窗格接上的不是分叉出的会话（可能开成了另一份副本）")
	errForkExited = errors.New("新窗格里的 agent 已经退出")
	errForkUnsure = errors.New("等了一会儿，仍没能确认新窗格接上了分叉出的会话并能接着写")
	errForkWait   = errors.New("fork launch not settled yet")
)

// How long a new pane gets to show it runs its fork, and how often it is looked at.
var forkCheckWait, forkCheckEvery = 20 * time.Second, 500 * time.Millisecond

// codexLockedScreen is what Codex shows when another client writes the thread.
var codexLockedScreen = []string{"open in another app", "active writer", "live local writer"}

// forkLaunchCheck waits until pane's own agent runs session and can write it.
// Codex on the shared daemon: its title names the thread and the daemon, its
// writer, has it loaded; run on its own, its processes hold the thread's
// writer lock. Claude Code: the registration its process keeps
// (sessions/<pid>.json) names the session, and no other live process does.
func (s *Server) forkLaunchCheck(ctx context.Context, kind, pane, session string) error {
	deadline := time.Now().Add(forkCheckWait)
	for {
		if err := s.forkLaunchState(ctx, kind, pane, session); err != errForkWait {
			return err
		}
		if !time.Now().Before(deadline) {
			return errForkUnsure
		}
		select {
		case <-ctx.Done():
			return errForkUnsure
		case <-time.After(forkCheckEvery):
		}
	}
}

// forkLaunchState is nil once pane runs and writes session, errForkWait while
// it can't tell yet, else why it never will.
func (s *Server) forkLaunchState(ctx context.Context, kind, pane, session string) error {
	var info struct {
		Agent agentDetail `json:"agent"`
	}
	if err := s.herdr.Call(ctx, "agent.get", map[string]any{"target": pane}, &info); err != nil {
		if isHerdrNotFoundErr(err) {
			return errForkExited
		}
		return errForkWait
	}
	switch kind {
	case "codex":
		// A takeover's pane isn't born (codexTitleFor), yet its title names its
		// thread just the same; one run on its own still holds the lock itself.
		_, onDaemon := s.codexTitleFor(pane)
		_, prefix := codexTitleThread(info.Agent.TerminalTitle)
		switch {
		case prefix != "" && !strings.HasPrefix(session, prefix):
			return errForkOther
		case !onDaemon && s.paneHoldsCodexThread(ctx, pane, session):
			return nil
		case prefix != "":
			if ids, err := s.codexLoadedNow(ctx); err == nil && ids[session] {
				return nil
			}
		}
		// Only now: the conversation a resumed thread shows may quote these words.
		if rr, err := s.herdr.Read(ctx, pane, "visible", "text", 0); err == nil && slices.ContainsFunc(codexLockedScreen, func(m string) bool { return strings.Contains(rr.Text, m) }) {
			return errForkHeld
		}
		return errForkWait
	case "claude":
		pi, err := s.herdr.ProcessInfo(ctx, pane)
		if err != nil {
			return errForkWait
		}
		regs, mine, on := s.claudeRegs(), map[int]bool{}, false
		for _, p := range pi.ForegroundProcesses {
			if !matchesNativeAgentProcess("claude", p) {
				continue
			}
			mine[p.PID] = true
			if r := regs[p.PID]; r != nil {
				if r.SessionID != session {
					return errForkOther
				}
				on = true
			}
		}
		if !on {
			return errForkWait
		}
		for _, r := range regs {
			if r.SessionID == session && !mine[r.PID] {
				return errForkHeld
			}
		}
		return nil
	}
	return errForkOther
}

// agentRunsIn: an agent process of kind is in pane's foreground.
func (s *Server) agentRunsIn(ctx context.Context, kind, pane string) bool {
	pi, err := s.herdr.ProcessInfo(ctx, pane)
	return err == nil && slices.ContainsFunc(pi.ForegroundProcesses, func(p PaneProcess) bool { return matchesNativeAgentProcess(kind, p) })
}

// codexLoadedNow is which threads the shared daemon runs this moment
// (codexLoaded's cache can predate a thread just resumed).
func (s *Server) codexLoadedNow(ctx context.Context) (map[string]bool, error) {
	sock := s.codexDaemonSock()
	if sock == "" {
		return nil, errors.New("no Codex daemon")
	}
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := dialCodex(dctx, sock)
	if err != nil {
		return nil, err
	}
	defer c.close()
	return c.loaded()
}

// paneHoldsCodexThread: pane's processes hold thread id's writer lock, or,
// for a Codex that keeps no such locks, its rollout.
func (s *Server) paneHoldsCodexThread(ctx context.Context, pane, id string) bool {
	pi, err := s.herdr.ProcessInfo(ctx, pane)
	if err != nil {
		return false
	}
	pids := make([]string, 0, len(pi.ForegroundProcesses))
	for _, p := range pi.ForegroundProcesses {
		pids = append(pids, strconv.Itoa(p.PID))
	}
	locks := isDir(filepath.Join(s.codexHome(), "thread-writer-locks"))
	for _, f := range openFiles(ctx, pids) {
		base := filepath.Base(f)
		if locks && base == id+".lock" && filepath.Base(filepath.Dir(f)) == "thread-writer-locks" ||
			!locks && isCodexRolloutPath(f) && strings.HasSuffix(base, "-"+id+".jsonl") {
			return true
		}
	}
	return false
}

// codexThreadLocked: a process holds thread id's writer lock this moment. Only
// a lock file already there is opened, read-only; Close lets go at once. A
// Codex that keeps no such locks reads as free.
func (s *Server) codexThreadLocked(id string) bool {
	if !isForkUUID(id) {
		return false
	}
	f, err := tccPermGuard.open(filepath.Join(s.codexHome(), "thread-writer-locks", id+".lock"))
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

var codexForkTakeovers sync.Map // thread → a takeover under way

// takeOverCodexFork reopens a Codex fork child that no process of its own runs
// as itself: never forked again, never Calico's own, nothing else stopped.
// Whether the daemon runs it or another writer holds it is asked anew; the
// pane joins the daemon when one answers, and counts only once seen running
// and writing the thread (forkLaunchCheck), else it is closed.
func (s *Server) takeOverCodexFork(ctx context.Context, w http.ResponseWriter, e *External) {
	if _, busy := codexForkTakeovers.LoadOrStore(e.Session, true); busy {
		writeJSON(w, 409, map[string]any{"error": "正在接管这个分支"})
		return
	}
	defer codexForkTakeovers.Delete(e.Session)
	if ids, err := s.codexLoadedNow(ctx); err == nil && ids[e.Session] {
		writeJSON(w, 409, map[string]any{"error": "这个分支已经在 Codex 共享后台里运行，直接在这里发消息"})
		return
	}
	if s.codexThreadLocked(e.Session) {
		writeJSON(w, 409, map[string]any{"error": errForkHeld.Error() + "：等那边关掉它再接管"})
		return
	}
	name := "codex-" + strings.SplitN(e.Session, "-", 2)[0]
	id, err := s.reserveLaunch(newSessionKey("codex", e.Session, ""), name)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	defer id.settle()
	forgetExternalSessions()
	head, _ := s.freshNativeLaunch(ctx, "codex", nil)
	pane, ws, rebound, err := s.startAgentWithAnchor(ctx, "", "codex", name, e.Cwd, name, append(head, resumeArgs("codex", e.Session)...), "", startAgentAnchor{})
	var he *HerdrError
	if err == nil || errors.As(err, &he) && he.Code == "agent_not_ready" {
		err = s.forkLaunchCheck(ctx, "codex", pane, e.Session)
	}
	if err != nil {
		if rebound {
			pane = ""
		}
		s.putForkAside(pane, ws, nil)
		writeJSON(w, 409, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, id.answer(map[string]any{"pane_id": pane, "workspace_id": ws, "name": name}))
}

// putForkAside closes the pane a fork could not open in ("" when none was
// made, or it was someone else's) and keeps branch, if any, in history under
// its own id, with Calico as where it was born: a pane that reopens it is a
// personal session again, forkOrigins still names its source, and its draft
// waits on its entry. It returns the entry's id.
func (s *Server) putForkAside(pane, ws string, branch *Ended) string {
	if pane != "" && ws != "" {
		if s.sup != nil {
			// A poll still listing the pane must not forget the entry made below (observeEndings).
			s.sup.mu.Lock()
			s.sup.recordRecentlyClosedPaneLocked(pane, time.Now())
			s.sup.mu.Unlock()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := s.herdr.Call(ctx, "workspace.close", map[string]any{"workspace_id": ws}, nil); err != nil && !isHerdrNotFoundErr(err) {
			log.Printf("fork: close pane %s: %v", pane, err)
		}
		cancel()
		s.forgetPaneSession(pane)
		s.herdr.ForgetPane(pane)
	}
	if branch == nil {
		return ""
	}
	e := *branch
	e.CalicoBorn, e.Ended = true, time.Now()
	if e.Reason == "" {
		e.Reason = "fork"
	}
	s.remember(&e)
	log.Printf("fork: %s %s kept in history (%s)", e.Kind, e.Session, e.ID)
	return e.ID
}

// forkAsideMsg tells why a branch went to history and how to go on with it.
func forkAsideMsg(why error) string {
	when := ""
	if errors.Is(why, errForkHeld) {
		when = "等那边关掉它后，"
	}
	return why.Error() + "。这个分支已经放进历史记录：现在可以在那里查看，" + when + "点“继续这个会话”就能接着它，不会再分叉"
}

// forkBranchOf is the branch a reopening continues, when the session args
// resume is a fork Calico made: its history entry, or one made up from the
// launch should it have none; nil for any other launch.
func (s *Server) forkBranchOf(kind string, args []string, cwd, model, effort string) *Ended {
	if len(args) != 2 || !slices.Equal(args, resumeArgs(kind, args[1])) || (kind != "codex" && kind != "claude") {
		return nil
	}
	forkOrigins.Lock()
	s.loadForkOriginsLocked()
	o := forkOrigins.bySession[sessionExcludeKey(kind, args[1])]
	forkOrigins.Unlock()
	if o == nil {
		return nil
	}
	for _, h := range s.endedSessions() {
		if h.Machine == "" && h.Kind == kind && h.Session == args[1] {
			e := *h
			return &e
		}
	}
	return &Ended{Kind: kind, Cwd: cwd, Title: o.Name, Model: model, Effort: effort, Session: args[1]}
}

// codexForkHeads remembers, by rollout, whether Codex forked it (its first
// line, which never changes once whole, names a thread it came from).
var codexForkHeads = struct {
	sync.Mutex
	m map[string]bool
}{m: map[string]bool{}}

// codexForkChild: the rollout at path is a thread Codex forked off another
// (forked_from_id, or a paginated fork's history_base), read from its first
// line alone.
func codexForkChild(path string) bool {
	if path == "" {
		return false
	}
	codexForkHeads.Lock()
	fork, ok := codexForkHeads.m[path]
	codexForkHeads.Unlock()
	if ok {
		return fork
	}
	f, err := tccPermGuard.open(path)
	if err != nil {
		return false
	}
	h, err := readCodexHead(f)
	f.Close()
	if err != nil {
		return false
	}
	fork = h.forkedFrom != "" || h.base != nil
	codexForkHeads.Lock()
	if len(codexForkHeads.m) >= 1024 {
		clear(codexForkHeads.m)
	}
	codexForkHeads.m[path] = fork
	codexForkHeads.Unlock()
	return fork
}

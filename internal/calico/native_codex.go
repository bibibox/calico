package calico

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The official daemon owns the processes and the turns. A native run here
// is only a subscription: losing the Hub never interrupts the turn. Keep
// the connection from thread/start until the binding has been committed,
// since even thread/resume can deliver requests before its reply.
type nativeCodex struct {
	ctx  context.Context // set only on a serving Hub
	ops  commandLocks
	runs sync.Map // thread id -> *nativeCodexRun
	warm codexPrewarms
}

type nativeCodexOptions struct {
	Name, Cwd, Model, Effort, Permission string
	draft                                launchDraft
}

type nativeCodexRun struct {
	*codexFollow
	once       sync.Once
	defaults   nativeCodexOptions
	resumed    bool
	background atomic.Bool
	status     string                  // only used by the subscription reader
	turnID     string                  // the daemon's id, independent of the rollout's byte offsets
	plan       atomic.Pointer[Message] // immutable snapshot of the current turn's checklist
	began      atomic.Int64            // Unix ms the current turn started, later by what it waited on me, 0 when joined after that
	asked      time.Time               // since when it waits on me; only used by the subscription reader
	thinks     atomic.Bool             // the model reasons now
}

func (n *nativeCodex) current(thread string) *nativeCodexRun {
	v, _ := n.runs.Load(thread)
	r, _ := v.(*nativeCodexRun)
	return r
}

// Only preflight failures may fall back to a terminal. A lost reply to
// thread/start or turn/start is never a reason to try a second writer.
var (
	errNativeUnavailable       = errors.New("Codex 共享后台不可用")
	errNativeBackgroundRunning = errors.New("还有运行中的后台任务，暂时不能关闭")
)

func (s *Server) startCodexDaemon(ctx context.Context) error {
	if s.isolated {
		return errNativeUnavailable
	}
	bin := findBin("codex", s.home)
	if bin == "" {
		return errNativeUnavailable
	}
	args := []string{bin, "app-server", "daemon", "start"}
	// The CLI can use a detached PID. Under systemd that PID would still
	// belong to calico-hub.service and could be killed on a Hub upgrade.
	if runtime.GOOS == "linux" && os.Getenv("INVOCATION_ID") != "" {
		args = append([]string{"systemd-run", "--user", "--scope", "--quiet", "--"}, args...)
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = cmp.Or(darwinSafeSubprocessDir(s.home), s.home)
	return cmd.Run()
}

func (s *Server) dialNativeCodex(ctx, lifetime context.Context, launch bool) (*codexRPC, error) {
	sock := s.codexDaemonSock()
	if sock != "" {
		c, err := dialCodex(lifetime, sock)
		if !launch || err == nil || !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, os.ErrNotExist) {
			return c, err
		}
	}
	if !launch {
		return nil, os.ErrNotExist
	}
	unlock, err := s.native.ops.lock(ctx, []string{"daemon"})
	if err != nil {
		return nil, err
	}
	defer unlock()
	// daemon start checks the existing instance itself, including a stale
	// socket. Do not remove the socket or stop any daemon here.
	if sock != "" || s.codexDaemonSock() == "" {
		if err := s.startCodexDaemon(ctx); err != nil {
			return nil, err
		}
	}
	return dialCodex(lifetime, s.codexDaemonSock())
}

func nativeCodexConfig(effort string) map[string]any {
	config := map[string]any{"tools.update_plan.enabled": true}
	if effort != "" {
		config["model_reasoning_effort"] = effort
	}
	return config
}

//go:embed codex_plan.md
var codexPlanPrompt string

// withPlanPrompt asks the thread p opens to keep the progress card. A thread's
// developerInstructions replace the user's own from config.toml, so theirs go
// first; if those can't be read, only the prompt is left out. A resume or fork
// needs it too: compacting rebuilds the context from what was passed last.
func (c *codexRPC) withPlanPrompt(p map[string]any) {
	var r struct {
		Config struct {
			Own string `json:"developer_instructions"`
		} `json:"config"`
	}
	in := map[string]any{"includeLayers": false}
	if cwd, _ := p["cwd"].(string); cwd != "" {
		in["cwd"] = cwd
	}
	if c.call("config/read", in, &r) == nil {
		p["developerInstructions"] = strings.TrimSpace(r.Config.Own + "\n\n" + codexPlanPrompt)
	}
}

func (o nativeCodexOptions) params(thread string) (string, map[string]any, error) {
	method := "thread/start"
	p := map[string]any{"config": nativeCodexConfig(o.Effort)}
	if thread != "" {
		method = "thread/resume"
		p["threadId"], p["excludeTurns"] = thread, true
	}
	if o.Cwd != "" {
		p["cwd"] = o.Cwd
	}
	if o.Model != "" {
		p["model"] = o.Model
	}
	if o.Permission != "" && o.Permission != codexCustom {
		args, ok := launchPermissionArgs("codex", o.Permission)
		if !ok {
			return "", nil, errors.New("未知的 Codex 权限模式")
		}
		p["sandbox"], p["approvalPolicy"] = args[1], args[3]
		if len(args) > 5 {
			p["approvalsReviewer"] = strings.TrimPrefix(args[5], "approvals_reviewer=")
		}
	}
	return method, p, nil
}

type codexThreadStatus struct {
	Type  string   `json:"type"`
	Flags []string `json:"activeFlags"`
}

func (v codexThreadStatus) state() string {
	switch v.Type {
	case "active":
		if len(v.Flags) > 0 {
			return workerStatusBlocked
		}
		return workerStatusWorking
	case "idle":
		return workerStatusIdle
	default:
		return workerStatusError
	}
}

type nativeCodexReply struct {
	Model    string `json:"model"`
	Effort   string `json:"reasoningEffort"`
	Approval any    `json:"approvalPolicy"`
	Reviewer string `json:"approvalsReviewer"`
	Profile  *struct {
		ID string `json:"id"`
	} `json:"activePermissionProfile"`
	Sandbox struct {
		Type string `json:"type"`
	} `json:"sandbox"`
	Thread struct {
		ID     string            `json:"id"`
		Status codexThreadStatus `json:"status"`
	} `json:"thread"`
}

func (v nativeCodexReply) defaults() nativeCodexOptions {
	o := nativeCodexOptions{Model: v.Model, Effort: v.Effort}
	sandbox := map[string]string{"workspaceWrite": "workspace-write", "dangerFullAccess": "danger-full-access", "readOnly": "read-only"}[v.Sandbox.Type]
	if v.Profile != nil && !strings.HasPrefix(v.Profile.ID, ":") {
		o.Permission = codexCustom
	} else if v.Sandbox.Type != "" {
		o.Permission = codexPerm(sandbox, v.Approval, v.Reviewer)
	}
	return o
}

func (s *Server) nativeCodexDefaults(thread string) nativeCodexOptions {
	if r := s.native.current(thread); r != nil {
		return r.defaults
	}
	return nativeCodexOptions{}
}

func (s *Server) openNativeCodex(ctx context.Context, thread string, o nativeCodexOptions) (string, error) {
	if s.native.ctx == nil || s.node {
		return "", errNativeUnavailable
	}
	if thread != "" {
		unlock, err := s.native.ops.lock(ctx, []string{thread})
		if err != nil {
			return "", err
		}
		defer unlock()
		if s.native.current(thread) != nil {
			return "", errors.New("这个 Codex 会话已经打开")
		}
	}
	return s.subscribeCodex(ctx, thread, o, false)
}

// Reclaim only a live daemon thread. Opening history, restarting the Hub,
// and reconnecting a socket must never load a dormant conversation.
func (s *Server) subscribeCodex(caller context.Context, thread string, o nativeCodexOptions, reclaim bool) (string, error) {
	method, p, err := o.params(thread)
	if err != nil {
		return "", err
	}
	var f *codexFollow
	var reply nativeCodexReply
	if thread == "" && o.draft.token != "" {
		f, reply = s.native.warm.take(caller, o)
	}
	// A discarded prewarm must not consume the ordinary launch budget.
	ctx, deadline := context.WithTimeout(caller, codexDriveWait)
	defer deadline()
	if f == nil {
		life, cancel := context.WithCancel(s.native.ctx)
		defer context.AfterFunc(ctx, cancel)()
		c, err := s.dialNativeCodex(ctx, life, !reclaim)
		if err != nil {
			cancel()
			if caller.Err() != nil {
				return "", caller.Err()
			}
			if s.native.ctx.Err() != nil {
				return "", s.native.ctx.Err()
			}
			// Even if our preflight deadline elapsed, no thread RPC was sent.
			return "", fmt.Errorf("%w：%w", errNativeUnavailable, err)
		}
		f = s.newCodexFollow(c, cancel, 256)
	} else {
		defer context.AfterFunc(ctx, f.over)()
	}
	c, cancel := f.conn, f.over
	var previous *personalRun
	if thread != "" {
		previous = s.personalByID(s.personalCodexThreads()[thread])
	}
	pending := previous != nil && (previous.Status == workerStatusWorking || previous.Status == workerStatusBlocked)
	if reclaim {
		loaded, e := c.loaded()
		if e != nil || !loaded[thread] {
			defer cancel()
			if e == nil && pending {
				// turns/list reads the persisted outcome without loading the thread.
				state, err := c.finishedState(thread)
				if err != nil {
					return "", err
				}
				s.nativeCodexChanged(thread, state)
			}
			return "", e
		}
	}
	if reply.Thread.ID == "" {
		if !reclaim { // a live thread keeps the instructions it has
			c.withPlanPrompt(p)
		}
		err = c.call(method, p, &reply)
	}
	if err != nil {
		cancel()
		var ce *codexError
		if errors.As(err, &ce) && ce.Code == -32601 {
			return "", fmt.Errorf("%w：%v", errNativeUnavailable, err)
		}
		return "", err
	}
	id := reply.Thread.ID
	if id == "" || thread != "" && id != thread {
		cancel()
		return "", errors.New("Codex 返回的会话 ID 不匹配")
	}
	switch reply.Thread.Status.Type {
	case "active":
		if !reclaim && previous == nil {
			cancel()
			return "", errors.New("这个 Codex 会话正在其他客户端运行，未发送消息")
		}
	case "idle", "systemError":
		// A live thread ignores overrides passed to thread/resume, even
		// permission changes. Apply explicit settings before the first send.
		if thread != "" && !reclaim {
			if err := o.apply(c, id); err != nil {
				cancel()
				return "", err
			}
		}
	default:
		cancel()
		return "", errors.New("无法确认 Codex 会话状态，未发送消息")
	}
	if thread == "" {
		// An empty thread has no rollout yet, even though start gives it a
		// path. Naming it materializes it, so a Hub restart before the first
		// message can still resume exactly this thread.
		name := cmp.Or(strings.TrimSpace(o.Name), "Calico")
		if err := c.call("thread/name/set", map[string]any{"threadId": id, "name": name}, nil); err != nil {
			cancel()
			return "", err
		}
	}
	r := &nativeCodexRun{codexFollow: f, status: reply.Thread.Status.state(), defaults: reply.defaults(), resumed: thread != ""}
	if r.status == workerStatusIdle && pending {
		if r.status, err = c.finishedState(thread); err != nil {
			cancel()
			return "", err
		}
	}
	if previous != nil {
		f.reconcileSent(thread)
	}
	f.native = r
	if _, dup := s.native.runs.LoadOrStore(id, r); dup {
		cancel()
		return "", errors.New("这个 Codex 会话已经打开")
	}
	return id, nil
}

func (c *codexRPC) finishedState(thread string) (string, error) {
	_, last, err := c.lastTurn(thread)
	switch last {
	case "completed", "interrupted":
		return workerStatusDone, nil
	default:
		return workerStatusError, err
	}
}

func (s *Server) activateNativeCodex(thread string) {
	r := s.native.current(thread)
	if r == nil {
		return
	}
	r.once.Do(func() {
		pane := s.personalCodexThreads()[thread]
		if pane == "" {
			s.native.runs.CompareAndDelete(thread, r)
			r.over()
			return
		}
		r.joined[thread] = pane
		go r.watch(s, thread)
	})
}

func (s *Server) nativeCodexBackground(thread string) bool {
	r := s.native.current(thread)
	return r != nil && r.background.Load()
}

func (r *nativeCodexRun) hasBackground(thread string) (bool, error) {
	var bg struct {
		Data []json.RawMessage `json:"data"`
	}
	err := r.conn.call("thread/backgroundTerminals/list", map[string]any{"threadId": thread, "limit": 1}, &bg)
	return len(bg.Data) > 0, err
}

func (r *nativeCodexRun) watch(s *Server, thread string) {
	defer func() {
		r.over()
		r.leave(func(string) bool { return true })
		if s.native.runs.CompareAndDelete(thread, r) && s.native.ctx.Err() == nil {
			go s.rejoinCodex(s.native.ctx, thread)
		}
	}()
	if r.status != workerStatusIdle && s.native.current(thread) == r {
		s.nativeCodexChanged(thread, r.status)
	}
	// The daemon reports no terminal-exit notification. Sample once after
	// a turn or a reconnect, and poll only while a background job lives.
	var check <-chan time.Time
	if r.resumed && r.status != workerStatusWorking && r.status != workerStatusBlocked {
		check = time.After(0)
	}
	for {
		select {
		case <-r.conn.ctx.Done():
			return
		case <-check:
			check = nil
			late := time.AfterFunc(codexAsksCall, r.over)
			busy, err := r.hasBackground(thread)
			late.Stop()
			if err == nil && r.background.Swap(busy) != busy {
				s.wakeState()
			}
			if r.background.Load() {
				check = time.After(10 * time.Second)
			}
		case msg := <-r.heard:
			if s.native.current(thread) != r || !r.take(msg) {
				return
			}
			if msg.method == "turn/completed" {
				check = time.After(0)
			}
		}
	}
}

type nativeCodexEvent struct {
	Thread string            `json:"threadId"`
	Status codexThreadStatus `json:"status"`
	Turn   struct{ ID, Status string }
	TurnID string `json:"turnId"`
	Plan   []struct{ Step, Status string }
}

func (n *nativeCodex) plan(thread string) *Message {
	if r := n.current(thread); r != nil {
		return r.plan.Load()
	}
	return nil
}

// ran is how long the thread's current turn has run, as a terminal's status
// line would say, "" when not known; and whether the model reasons now.
func (n *nativeCodex) ran(thread string) (clock string, thinks bool) {
	if r := n.current(thread); r != nil {
		if at := r.began.Load(); at > 0 {
			clock = time.Since(time.UnixMilli(at)).Truncate(time.Second).String()
		}
		thinks = r.thinks.Load()
	}
	return clock, thinks
}

// In code mode the rollout only shows exec. The daemon sends the complete
// checklist separately, including updates with no new line in the log.
func (r *nativeCodexRun) updatePlan(p nativeCodexEvent) {
	r.turnID = p.TurnID // on rejoining an active thread we may have missed turn/started
	var steps []planStep
	for _, item := range p.Plan {
		if title := strings.TrimSpace(item.Step); title != "" {
			steps = append(steps, planStep{Content: title, Status: item.Status})
		}
	}
	if len(steps) == 0 {
		r.plan.Store(nil)
		return
	}
	m := &Message{Kind: "tool", Name: "turn/plan/updated", TurnID: p.TurnID}
	m.setPlan(steps, "")
	var prev []planStep
	if old := r.plan.Load(); old != nil {
		prev = old.PlanSteps
	}
	m.stampPlan(prev, time.Now().UnixMilli())
	r.plan.Store(m)
}

func (r *nativeCodexRun) event(s *Server, method string, p nativeCodexEvent) {
	var status string
	switch method {
	case "thread/status/changed":
		// A resume can replay notLoaded → idle after reporting idle.
		// Loading the thread says nothing about a turn's outcome.
		if p.Status.Type == "notLoaded" && (r.status == workerStatusIdle || r.status == workerStatusDone) {
			return
		}
		status = p.Status.state()
		if status == workerStatusIdle && (r.status == workerStatusDone || r.status == workerStatusError) {
			return
		}
		// The thread may become active before turn/started. A failed
		// turn's last step belongs on the error, never on its retry.
		if p.Status.Type == "active" && r.status == workerStatusError {
			r.plan.Store(nil)
		}
	case "turn/started":
		r.turnID = p.Turn.ID
		r.plan.Store(nil)
		r.asked = time.Now()
		r.began.Store(r.asked.UnixMilli())
		status = workerStatusWorking
	case "turn/plan/updated":
		if p.TurnID == "" || r.turnID != "" && r.turnID != p.TurnID || r.status != workerStatusWorking && r.status != workerStatusBlocked {
			return
		}
		r.updatePlan(p)
		s.wakeState()
		return
	case "turn/completed":
		if r.turnID != "" && p.Turn.ID != r.turnID {
			return
		}
		r.began.Store(0)
		r.thinks.Store(false) // cut short, its reasoning has no end of its own
		status = workerStatusDone
		if p.Turn.Status == "failed" {
			status = workerStatusError
		} else {
			r.plan.Store(nil)
		}
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval", codexAskMethod, codexMCPRequest:
		status = workerStatusBlocked
	default:
		return
	}
	if r.status != status {
		if status == workerStatusBlocked {
			r.asked = time.Now()
		} else if r.status == workerStatusBlocked && r.began.Load() > 0 {
			r.began.Add(time.Since(r.asked).Milliseconds())
		}
		r.status = status
		s.nativeCodexChanged(p.Thread, status)
	}
}

func (s *Server) reclaimNativeCodex(ctx context.Context) {
	for thread := range s.personalCodexThreads() {
		go s.rejoinCodex(ctx, thread)
	}
}

func (s *Server) rejoinCodex(ctx context.Context, thread string) {
	for delay := time.Second; ctx.Err() == nil; delay = min(delay*2, 30*time.Second) {
		unlock, err := s.native.ops.lock(ctx, []string{thread})
		if err != nil {
			return
		}
		id := s.personalCodexThreads()[thread]
		if id == "" || s.native.current(thread) != nil {
			unlock()
			return
		}
		joined, err := s.subscribeCodex(ctx, thread, nativeCodexOptions{}, true)
		if joined != "" {
			s.activateNativeCodex(thread)
		} else if p := s.personalByID(id); p != nil {
			switch p.Status {
			case workerStatusWorking, workerStatusBlocked:
				if errors.Is(err, errNativeUnavailable) {
					s.nativeCodexChanged(thread, workerStatusError)
				}
			case workerStatusDone, workerStatusIdle:
				if errors.Is(err, errNativeUnavailable) {
					unlock()
					return
				}
			}
		}
		unlock()
		if err == nil {
			return
		}
		if delay == time.Second {
			log.Printf("rejoin Codex %s: %v", thread, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

// withNativeCodex serializes reconnect, settings and release for one
// thread. Never retry a command after a write, even on a broken socket.
func (s *Server) withNativeCodex(ctx context.Context, thread string, fn func(*codexRPC) error) error {
	ctx, cancel := context.WithTimeout(ctx, codexDriveWait)
	defer cancel()
	unlock, err := s.native.ops.lock(ctx, []string{thread})
	if err != nil {
		return err
	}
	defer unlock()
	opts, ok := s.nativeCodexOptions(thread)
	if !ok || s.native.ctx == nil {
		return errors.New("这个 Codex 会话已关闭")
	}
	r := s.native.current(thread)
	if r == nil {
		if _, err := s.subscribeCodex(ctx, thread, opts, false); err != nil {
			return err
		}
		s.activateNativeCodex(thread)
		r = s.native.current(thread)
		if r == nil {
			return errors.New("Codex 后台已断开")
		}
	}
	defer context.AfterFunc(ctx, r.over)()
	return fn(r.conn)
}

func (o nativeCodexOptions) apply(c *codexRPC, thread string) error {
	if o.Permission == codexCustom {
		o.Permission = ""
	}
	if _, ok := launchPermissionArgs("codex", o.Permission); !ok {
		return errors.New("未知的 Codex 权限模式")
	}
	if o.Model == "" && o.Effort == "" && o.Permission == "" {
		return nil
	}
	return c.setRun(thread, o.Cwd, o.Model, o.Effort, o.Permission)
}

func (s *Server) setNativeCodex(ctx context.Context, thread string, o nativeCodexOptions) error {
	return s.withNativeCodex(ctx, thread, func(c *codexRPC) error { return o.apply(c, thread) })
}

func (s *Server) releaseNativeCodex(ctx context.Context, thread string) error {
	ctx, cancel := context.WithTimeout(ctx, codexDriveWait)
	defer cancel()
	unlock, err := s.native.ops.lock(ctx, []string{thread})
	if err != nil {
		return err
	}
	defer unlock()
	r := s.native.current(thread)
	if r == nil {
		if s.native.ctx == nil || s.codexDaemonSock() == "" {
			return nil
		}
		id, err := s.subscribeCodex(ctx, thread, nativeCodexOptions{}, true)
		if id == "" {
			// A crashed daemon can leave its socket behind. There is no
			// subscription to release in that case, and no reason to start it.
			if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		s.activateNativeCodex(thread)
		r = s.native.current(thread)
		if r == nil {
			return errors.New("Codex 后台已断开")
		}
	}
	defer context.AfterFunc(ctx, r.over)()
	if _, registered := s.nativeCodexOptions(thread); !registered {
		// The binding failed. Always drop this unpublished subscription,
		// including when the launch request itself has already gone away.
		defer s.native.runs.CompareAndDelete(thread, r)
		defer r.over()
	} else {
		var now nativeCodexReply
		if err := r.conn.call("thread/read", map[string]any{"threadId": thread}, &now); err != nil {
			return err
		}
		if now.Thread.ID != thread || now.Thread.Status.Type != "idle" && now.Thread.Status.Type != "systemError" {
			return errors.New("这一轮还在进行，请先停止再关闭")
		}
		if busy, err := r.hasBackground(thread); err != nil {
			return err
		} else if busy {
			return errNativeBackgroundRunning
		}
	}
	if err := r.conn.call("thread/unsubscribe", map[string]any{"threadId": thread}, nil); err != nil {
		return err
	}
	s.native.runs.CompareAndDelete(thread, r)
	r.over()
	return nil
}

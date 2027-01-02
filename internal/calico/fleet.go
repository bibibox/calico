package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultRemoteListTimeout     = 450 * time.Millisecond
	defaultRemoteSlowCooldown    = 3 * time.Second
	defaultRemoteRecoveryTimeout = 2 * time.Second
)

type remoteFastListKey struct{}

// withRemoteFastListPolicy scopes the aggressive 450ms remote list/screen
// timeout and 3s slow-node cooldown strictly to the /api/state and SSE
// broadcaster fast path so background worker polling keeps its own budget.
func withRemoteFastListPolicy(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, remoteFastListKey{}, true)
}

func useRemoteFastListPolicy(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(remoteFastListKey{}).(bool)
	return v
}

// A Machine is one computer whose herdr Calico can drive: the hub's own
// machine, or a computer whose node has dialed in (see node.go).
type Machine struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Alias is the human-chosen display name; "" falls back to Name (the
	// node-reported hostname). It never participates in routing or identity.
	Alias string `json:"alias,omitempty"`
	OS    string `json:"os,omitempty"`
	// Version of calico it runs; "" for nodes from before v0.2.5.
	Version string `json:"version,omitempty"`
	// HerdrVersion is the node's installed herdr CLI version (e.g. "0.9.5").
	HerdrVersion string `json:"herdr_version,omitempty"`
	// Agents it has installed (herdr kinds); nil when not known.
	Agents []string `json:"agents"`
	// PluginAgents are installed standalone local plugin IDs (~/.calico/agents/*.json).
	PluginAgents []string `json:"plugin_agents,omitempty"`
	// LaunchPerm: a node that starts an agent in a permission mode picked for
	// that launch, of the same ones as this Hub (launchPermsVersion).
	LaunchPerm bool      `json:"launch_perm,omitempty"`
	Home       string    `json:"home,omitempty"`
	Bin        string    `json:"-"`
	Local      bool      `json:"local"`
	Online     bool      `json:"online"`
	Since      time.Time `json:"since,omitempty"`

	conn        *herdrConn
	client      *http.Client // remote only: the node's own API, through the tunnel
	ip          string       // remote only: where it connects from
	ui          string       // remote only: its local web UI (http://127.0.0.1:port), if any
	relayUpdate bool         // remote only: node advertised /api/update/relay support
	close       func()
}

// Herdr is the herdr API across every connected machine. It speaks herdr's
// own protocol, so callers never care where a pane lives:
//
//   - IDs on remote machines carry a suffix: pane "w1:p1" on machine "mac"
//     is "w1:p1@mac". IDs on the hub's own machine stay bare.
//   - Calls that name a pane, workspace or agent go to that machine, with the
//     suffix removed; IDs in the result get the suffix added back.
//   - List calls fan out to every machine and merge.
//   - workspace.create takes an extra "_machine" parameter.
type Herdr struct {
	parked   parkedWorkspaces
	mu       sync.RWMutex
	local    *Machine
	remote   map[string]*Machine
	names    map[string]string // agent name → its pane id, suffixed on remote machines
	onChange func()

	// named remembers the names Calico gave the agents it started. herdr 0.8
	// drops an agent's name once the launch is confirmed; newer versions keep
	// it, and their answer wins.
	named     map[string]string // pane id → name
	saveNames func(map[string]string)

	// aliases remembers human-chosen computer display names keyed by machine
	// id ("" is the hub's own machine). The raw hostname in Machine.Name is
	// untouched and stays available as the secondary/tooltip name.
	aliases     map[string]string
	saveAliases func(map[string]string)

	// runs: the model and effort Calico started an agent with ("" = the
	// agent's own default), by pane id. What it runs now may differ if the
	// human switched models inside the agent.
	runs     map[string][2]string
	saveRuns func(map[string][2]string)

	// perms: the permission mode a person picked for an agent's launch
	// (launchPermissions), by pane id; none for the agent's own setting.
	perms     map[string]string
	savePerms func(map[string]string)

	// born: when Calico marked a pane's conversation as one it started (not a
	// takeover or a resume of someone else's), by pane id; it stays Calico's
	// history after the pane.
	born     map[string]time.Time
	saveBorn func(map[string]time.Time)

	asks         map[string]askCheck // pane → recent screen probe
	probing      map[string]bool     // pane → a background probe under way (background)
	screenFixed  map[string]bool     // pane → its last listed status came from its screen
	lastListOK   map[string]bool     // machine id → whether its herdr answered the latest list call
	customCmd    map[string]bool     // pane → started via shell custom command / TUI plugin
	localSocket  string
	guardTracker *herdrGuardTracker
	// localOnlineSeen: the first local list has set local.Online.
	localOnlineSeen bool

	rev                   atomic.Uint64        // bumped on fleet metadata/online changes (stateCacheKey)
	remoteSlowUntil       map[string]time.Time // machine id → skip blocking fan-out until this deadline
	remoteProbing         map[string]bool      // machine id → background recovery probe in flight
	remoteListTimeout     time.Duration        // optional test override (default defaultRemoteListTimeout)
	remoteSlowCooldown    time.Duration        // optional test override (default defaultRemoteSlowCooldown)
	remoteRecoveryTimeout time.Duration        // optional test override (default defaultRemoteRecoveryTimeout)
}

func newHerdr(socket, hostname, home string) *Herdr {
	return newHerdrWithOptions(socket, hostname, home, herdrOptions{})
}

func newHerdrWithOptions(socket, hostname, home string, opts herdrOptions) *Herdr {
	tracker := newHerdrGuardTracker()
	dialCfg := herdrDialConfig{
		Socket:     socket,
		CalicoHome: opts.CalicoHome,
		UserHome:   home,
		Isolated:   opts.Isolated,
		Tracker:    tracker,
	}
	return &Herdr{
		local:        &Machine{ID: "", Name: hostname, Home: home, Local: true, conn: newUnixHerdrConn(dialCfg)},
		remote:       map[string]*Machine{},
		names:        map[string]string{},
		named:        map[string]string{},
		aliases:      map[string]string{},
		runs:         map[string][2]string{},
		born:         map[string]time.Time{},
		asks:         map[string]askCheck{},
		lastListOK:   map[string]bool{},
		customCmd:    map[string]bool{},
		localSocket:  socket,
		guardTracker: tracker,
	}
}

// LocalSocket returns the configured local herdr Unix socket path.
func (h *Herdr) LocalSocket() string {
	if h == nil {
		return ""
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.localSocket
}

// DialLocal opens one connection to this computer's herdr socket using the
// Herdr instance's configured lifecycle policy and guard tracker.
func (h *Herdr) DialLocal(ctx context.Context) (net.Conn, error) {
	if h == nil || h.local == nil || h.local.conn == nil || h.local.conn.dial == nil {
		return nil, errors.New("herdr local dialer unavailable")
	}
	return h.local.conn.dial(ctx)
}

// Close stops any isolated `herdr server` guard launched by this Herdr
// instance. For production persistent daemons it is a complete no-op.
func (h *Herdr) Close() error {
	if h == nil || h.guardTracker == nil {
		return nil
	}
	return h.guardTracker.Close()
}

// MarkCustomCommand records that pane was launched via a custom shell command
// or TUI plugin override (rather than herdr's built-in agent.start).
func (h *Herdr) MarkCustomCommand(pane string) {
	if h == nil || pane == "" {
		return
	}
	local, _ := split(pane)
	h.mu.Lock()
	if h.customCmd == nil {
		h.customCmd = map[string]bool{}
	}
	h.customCmd[pane] = true
	if local != "" && local != pane {
		h.customCmd[local] = true
	}
	h.mu.Unlock()
	h.rev.Add(1)
}

func (h *Herdr) metadataRev() uint64 {
	if h == nil {
		return 0
	}
	return h.rev.Load()
}

func (h *Herdr) effectiveRemoteListTimeout() time.Duration {
	if h != nil && h.remoteListTimeout > 0 {
		return h.remoteListTimeout
	}
	return defaultRemoteListTimeout
}

func (h *Herdr) effectiveRemoteSlowCooldown() time.Duration {
	if h != nil && h.remoteSlowCooldown > 0 {
		return h.remoteSlowCooldown
	}
	return defaultRemoteSlowCooldown
}

func (h *Herdr) effectiveRemoteRecoveryTimeout() time.Duration {
	if h != nil && h.remoteRecoveryTimeout > 0 {
		return h.remoteRecoveryTimeout
	}
	return defaultRemoteRecoveryTimeout
}

func (h *Herdr) isRemoteSlow(id string, now time.Time) bool {
	if h == nil || id == "" {
		return false
	}
	h.mu.RLock()
	until := h.remoteSlowUntil[id]
	h.mu.RUnlock()
	return !until.IsZero() && now.Before(until)
}

func (h *Herdr) clearRemoteSlow(id string) {
	if h == nil || id == "" {
		return
	}
	h.mu.Lock()
	_, had := h.remoteSlowUntil[id]
	if had {
		delete(h.remoteSlowUntil, id)
	}
	h.mu.Unlock()
	if had {
		h.rev.Add(1)
	}
}

func (h *Herdr) markRemoteSlow(id string, mc *Machine, now time.Time) {
	if h == nil || id == "" {
		return
	}
	cooldown := h.effectiveRemoteSlowCooldown()
	if cooldown <= 0 {
		return
	}
	startProbe := false
	h.mu.Lock()
	cur := h.remote[id]
	if cur != nil && cur.Online && (mc == nil || cur == mc) {
		if h.remoteSlowUntil == nil {
			h.remoteSlowUntil = map[string]time.Time{}
		}
		h.remoteSlowUntil[id] = now.Add(cooldown)
		if cur.conn != nil {
			if h.remoteProbing == nil {
				h.remoteProbing = map[string]bool{}
			}
			if !h.remoteProbing[id] {
				h.remoteProbing[id] = true
				mc = cur
				startProbe = true
			}
		}
	}
	h.mu.Unlock()
	if startProbe {
		go h.probeRemoteRecovery(id, mc)
	}
}

func (h *Herdr) probeRemoteRecovery(id string, mc *Machine) {
	defer func() {
		h.mu.Lock()
		delete(h.remoteProbing, id)
		h.mu.Unlock()
	}()
	if mc == nil || mc.conn == nil {
		return
	}
	pctx, cancel := context.WithTimeout(context.Background(), h.effectiveRemoteRecoveryTimeout())
	defer cancel()
	if _, err := mc.conn.call(pctx, "workspace.list", nil); err == nil {
		h.mu.Lock()
		if cur := h.remote[id]; cur == mc && cur != nil && cur.Online {
			delete(h.remoteSlowUntil, id)
			h.rev.Add(1)
		}
		h.mu.Unlock()
	}
}

// IsCustomCommand reports whether pane was launched via a custom shell command
// or TUI plugin override.
func (h *Herdr) IsCustomCommand(pane string) bool {
	if h == nil || pane == "" {
		return false
	}
	local, _ := split(pane)
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.customCmd[pane] || (local != "" && h.customCmd[local])
}

// MachineHerdrOK reports whether machine id's herdr answered its most recent
// list call (so transient herdr restarts on one machine don't wipe its metadata).
func (h *Herdr) MachineHerdrOK(id string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.lastListOK != nil {
		if ok, seen := h.lastListOK[id]; seen {
			return ok
		}
	}
	if id == "" {
		return h.local != nil && h.local.Online
	}
	m := h.remote[id]
	return m != nil && m.Online
}

// AgentsWithStatus returns all agents plus the set of machine IDs whose herdr
// answered this exact call ("" for the hub's local machine).
func (h *Herdr) AgentsWithStatus(ctx context.Context) ([]Agent, map[string]bool, error) {
	return h.listAgents(ctx, false, true)
}

// listAgents lets the ticks take a presence snapshot without reading every
// pane's screen. They correct the status of each pane when they service it.
func (h *Herdr) listAgents(ctx context.Context, localOnly, probeScreens bool) ([]Agent, map[string]bool, error) {
	raw, answered, err := h.listWithStatus(ctx, "agent.list", localOnly, probeScreens)
	if err != nil {
		return nil, answered, err
	}
	var r struct {
		Agents []Agent `json:"agents"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, answered, err
	}
	return r.Agents, answered, nil
}

func (h *Herdr) workspacesOnMachine(ctx context.Context, machine string) ([]Workspace, error) {
	mc, err := h.machine(machine)
	if err != nil {
		return nil, err
	}
	raw, err := mc.conn.call(ctx, "workspace.list", nil)
	if err != nil {
		return nil, err
	}
	if machine != "" {
		raw = suffixIDs(raw, machine)
	}
	var r struct {
		Workspaces []Workspace `json:"workspaces"`
	}
	err = json.Unmarshal(raw, &r)
	return r.Workspaces, err
}

func (h *Herdr) listTickResources(ctx context.Context, method string, out any) (map[string]bool, error) {
	return h.listInto(ctx, method, false, out)
}

// listInto decodes one list across machines into out, with the machines
// whose herdr answered this very call.
func (h *Herdr) listInto(ctx context.Context, method string, probeScreens bool, out any) (map[string]bool, error) {
	raw, answered, err := h.listWithStatus(ctx, method, false, probeScreens)
	if err != nil {
		return answered, err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, err // nothing read: none answered
	}
	return answered, nil
}

type askCheck struct {
	at       time.Time
	read     bool // the screen was read
	asks     bool
	approval *Approval // the dialog, while it asks
	bgShell  bool      // a Claude background shell or monitor
	bg       bool      // any background work (hasBackground)
	queued   bool      // Antigravity holds messages for the turn it is in (screenHasQueuedFollowUpWorking)
	perm     string    // the permission mode Claude Code last showed there (claudeScreenPerm)
	busy     bool      // read while its agent worked (freshProbe): says nothing of a dialog once it stops
}

func isClaudeAgentKind(kind string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	return k == "claude" || strings.HasPrefix(k, "claude-") || strings.HasPrefix(k, "claude_")
}

func (h *Herdr) probeScreenStatus(ctx context.Context, pane string) askCheck {
	h.mu.RLock()
	c, ok := h.asks[pane]
	h.mu.RUnlock()
	if ok && !c.busy && time.Since(c.at) < 3*time.Second {
		return c
	}
	machine := machineOf(pane)
	fastRemote := useRemoteFastListPolicy(ctx)
	if machine != "" && fastRemote && h.isRemoteSlow(machine, time.Now()) {
		return c
	}
	next := askCheck{at: time.Now(), perm: c.perm}
	readCtx := ctx
	var cancel context.CancelFunc
	if machine != "" && fastRemote {
		readCtx, cancel = context.WithTimeout(ctx, h.effectiveRemoteListTimeout())
		defer cancel()
	}
	if res, err := h.Read(readCtx, pane, "detection", "text", 0); err == nil {
		next.read = true
		if a, ok := screenAsk(res.Text); ok {
			next.asks, next.approval = true, &a
		}
		next.bgShell = hasClaudeBackgroundShell(res.Text)
		next.bg = next.bgShell || hasBackground(res.Text)
		next.queued = !next.asks && screenHasQueuedFollowUpWorking(bottomNonEmptyLines(res.Text, 12))
		next.perm = cmp.Or(claudeScreenPerm(res.Text), c.perm) // a dialog hides it
	} else if machine != "" && fastRemote && readCtx.Err() != nil && ctx.Err() == nil {
		// A slow node: keep its last probe and skip it for the cooldown.
		if mc, merr := h.machine(machine); merr == nil {
			h.markRemoteSlow(machine, mc, time.Now())
		}
		return c
	} else if ctx.Err() != nil {
		return next
	}
	h.mu.Lock()
	if h.asks == nil {
		h.asks = map[string]askCheck{}
	}
	h.asks[pane] = next
	h.mu.Unlock()
	return next
}

// forgetProbe has pane's screen read anew when next asked about.
func (h *Herdr) forgetProbe(pane string) {
	h.mu.Lock()
	h.expireProbeLocked(pane)
	h.mu.Unlock()
}

// dropProbe forgets pane's screen altogether: another agent starts there.
func (h *Herdr) dropProbe(pane string) {
	h.mu.Lock()
	delete(h.asks, pane)
	h.mu.Unlock()
}

// expireProbeLocked drops what pane's screen showed but for the permission
// mode, which the next one may hide (a dialog).
func (h *Herdr) expireProbeLocked(pane string) {
	if c, ok := h.asks[pane]; ok {
		h.asks[pane] = askCheck{perm: c.perm}
	}
}

// lastProbe is pane's last screen probe, read nowhere anew: for a pane shown
// from a kept list, whose herdr is not to be asked again.
func (h *Herdr) lastProbe(pane string) askCheck {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.asks[pane]
}

// idleButAsking corrects herdr's "idle" for a pane whose screen shows a
// question (herdr 0.8 misses some dialogs, like claude's folder trust).
func (h *Herdr) idleButAsking(ctx context.Context, pane string) bool {
	return h.probeScreenStatus(ctx, pane).asks
}

func (h *Herdr) localReconnectEpoch() uint64 {
	if h == nil || h.local == nil || h.local.conn == nil {
		return 0
	}
	return h.local.conn.reconnectEpoch.Load()
}

func (h *Herdr) invalidateScreenProbe(pane string) {
	if h == nil || pane == "" {
		return
	}
	h.mu.Lock()
	delete(h.asks, pane)
	h.mu.Unlock()
}

// PendingAsk is the dialog pane shows, from the screen probe the status fix
// shares; read is false when the screen could not be read.
func (h *Herdr) PendingAsk(ctx context.Context, pane string) (a *Approval, read bool) {
	c := h.probeScreenStatus(ctx, pane)
	return c.approval, c.read
}

// fixStatus rewrites "idle", "done", "unknown", or "starting" to "blocked"
// when the screen asks (agy can report "done" during file approval). A Codex
// question queued while it works ("? 1 question") keeps herdr's "blocked": it
// waits on you (codex_questions.go). Antigravity with a queued message is still
// "working": its footer then hides the cue herdr goes by. Background work
// leaves the foreground status as herdr reports it.
func (h *Herdr) fixStatus(ctx context.Context, item map[string]any) bool {
	pane, _ := item["pane_id"].(string)
	st, _ := item["agent_status"].(string)
	kind, _ := item["agent"].(string)
	corrected := h.probeStatus(ctx, pane, st, kind, false)
	h.mu.Lock()
	if corrected != st {
		if h.screenFixed == nil {
			h.screenFixed = map[string]bool{}
		}
		h.screenFixed[pane] = true
	} else {
		delete(h.screenFixed, pane)
	}
	h.mu.Unlock()
	if corrected != st {
		item["agent_status"] = corrected
		return true
	}
	return false
}

// screenHeld: a pane listed shows a status only its screen told (fixStatus),
// whose change herdr's own events never report.
func (h *Herdr) screenHeld(panes []Pane) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return slices.ContainsFunc(panes, func(p Pane) bool { return h.screenFixed[p.ID] })
}

// screenStatus is fixStatus's correction for the Super's own agents (router,
// dream, managed workers), which a Claude background shell or monitor also
// keeps "working" so they are neither settled nor GC'd early.
func (h *Herdr) screenStatus(ctx context.Context, pane, st, kind string) string {
	return h.probeStatus(ctx, pane, st, kind, true)
}

// bgHeld is screenStatus's background hold from pane's last probe alone, for
// views that must not read the screen; the Super's ticks keep it fresh.
func (h *Herdr) bgHeld(pane, st, kind string) string {
	if h == nil || !isClaudeAgentKind(kind) || (st != "idle" && st != "done") {
		return st
	}
	h.mu.RLock()
	held := h.asks[pane].bgShell
	h.mu.RUnlock()
	if held {
		return "working"
	}
	return st
}

func (h *Herdr) probeStatus(ctx context.Context, pane, st, kind string, holdBg bool) string {
	checkAsks := st == "idle" || st == "done" || st == "unknown" || st == "starting"
	checkBg := holdBg && isClaudeAgentKind(kind) && (st == "idle" || st == "done")
	checkQueued := canonicalSessionKind(kind) == "agy" && (st == "idle" || st == "done")
	if pane == "" || kind == "" || (!checkAsks && !checkBg) {
		return st
	}
	probe := h.probeScreenStatus(ctx, pane)
	if checkAsks && probe.asks {
		return "blocked"
	}
	if checkBg && probe.bgShell || checkQueued && probe.queued {
		return "working"
	}
	return st
}

// LoadNames restores remembered agent names and sets how to persist them.
func (h *Herdr) LoadNames(m map[string]string, save func(map[string]string)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, v := range m {
		h.named[k] = v
	}
	h.saveNames = save
}

// Remember records the name of an agent Calico started in pane.
func (h *Herdr) Remember(pane, name string) {
	if pane == "" || name == "" {
		return
	}
	h.mu.Lock()
	if isHubSystemName(name) && isHubLocalPane(pane) {
		for p, n := range h.named {
			if p != pane && n == name && isHubLocalPane(p) {
				delete(h.named, p)
			}
		}
	}
	h.named[pane] = name
	if !isHubSystemName(name) || isHubLocalPane(pane) {
		h.names[name] = pane
	}
	h.persistNamesLocked()
	h.mu.Unlock()
	h.rev.Add(1)
}

// ForgetPane clears cached name mappings for a single pane without disturbing
// any newer canonical pane that now owns the same agent name.
func (h *Herdr) ForgetPane(pane string) {
	if h == nil || pane == "" {
		return
	}
	local, _ := split(pane)
	h.mu.Lock()
	changed := false
	for _, p := range []string{pane, local} {
		if p == "" {
			continue
		}
		delete(h.customCmd, p)
		if name, ok := h.named[p]; ok {
			delete(h.named, p)
			changed = true
			if cur, exists := h.names[name]; exists && (cur == pane || cur == local) {
				delete(h.names, name)
			}
		}
	}
	for name, cur := range h.names {
		if cur == pane || (local != "" && cur == local) {
			delete(h.names, name)
		}
	}
	if changed {
		h.persistNamesLocked()
	}
	h.mu.Unlock()
	h.rev.Add(1)
}

// ForgetName clears cached name→pane mappings for name (e.g. when closing a
// router or dream workspace) so a subsequent lookup never targets a stale pane.
func (h *Herdr) ForgetName(name string) {
	h.forgetName(name, "", false)
}

func (h *Herdr) forgetWorkerName(name, pane string) {
	h.forgetName(name, pane, true)
}

func (h *Herdr) forgetName(name, pane string, checkPane bool) {
	if h == nil || name == "" {
		return
	}
	h.mu.Lock()
	if checkPane && h.names[name] != "" && h.names[name] != pane {
		h.mu.Unlock()
		return
	}
	delete(h.names, name)
	changed := false
	for pane, n := range h.named {
		if n == name {
			delete(h.named, pane)
			changed = true
		}
	}
	if changed {
		h.persistNamesLocked()
	}
	h.mu.Unlock()
	h.rev.Add(1)
}

// Name returns the agent or worker name Calico recorded for pane, if any.
func (h *Herdr) Name(pane string) string {
	if h == nil || pane == "" {
		return ""
	}
	local, _ := split(pane)
	h.mu.RLock()
	defer h.mu.RUnlock()
	if n := h.named[pane]; n != "" {
		return n
	}
	return h.named[local]
}

// LoadRuns restores the recorded launch models and sets how to persist them.
func (h *Herdr) LoadRuns(m map[string][2]string, save func(map[string][2]string)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, v := range m {
		h.runs[k] = v
	}
	h.saveRuns = save
}

// RememberRun records what model and effort an agent in pane was started with.
func (h *Herdr) RememberRun(pane, model, effort string) {
	if pane == "" {
		return
	}
	h.mu.Lock()
	h.runs[pane] = [2]string{model, effort}
	h.persistRunsLocked()
	h.mu.Unlock()
	h.rev.Add(1)
}

// Run returns what RememberRun recorded for pane.
func (h *Herdr) Run(pane string) (*[2]string, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	r, ok := h.runs[pane]
	if !ok {
		return nil, false
	}
	return &r, true
}

// LoadPerms restores the recorded launch permission modes and sets how to persist them.
func (h *Herdr) LoadPerms(m map[string]string, save func(map[string]string)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.perms == nil {
		h.perms = map[string]string{}
	}
	maps.Copy(h.perms, m)
	h.savePerms = save
}

// RememberPerm records the permission mode the agent in pane was started in;
// "" (its own setting) clears what a reused pane id had.
func (h *Herdr) RememberPerm(pane, perm string) {
	if pane == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.perms[pane] == perm {
		return
	}
	if perm == "" {
		delete(h.perms, pane)
	} else {
		if h.perms == nil {
			h.perms = map[string]string{}
		}
		h.perms[pane] = perm
	}
	if h.savePerms != nil {
		h.savePerms(maps.Clone(h.perms))
	}
}

// Perm returns what RememberPerm recorded for pane.
func (h *Herdr) Perm(pane string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.perms[pane]
}

// LoadBorn restores the panes SetBorn marked and sets how to persist them.
func (h *Herdr) LoadBorn(m map[string]time.Time, save func(map[string]time.Time)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	maps.Copy(h.born, m)
	h.saveBorn = save
}

// SetBorn records whether the conversation in pane is one Calico started.
func (h *Herdr) SetBorn(pane string, born bool) {
	if pane == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, was := h.born[pane]; was == born {
		return
	}
	if born {
		if h.born == nil {
			h.born = map[string]time.Time{}
		}
		h.born[pane] = time.Now()
	} else {
		delete(h.born, pane)
	}
	h.persistBornLocked()
}

// Born reports whether SetBorn marked pane.
func (h *Herdr) Born(pane string) bool {
	return !h.BornAt(pane).IsZero()
}

// BornAt is when SetBorn marked pane, or zero.
func (h *Herdr) BornAt(pane string) time.Time {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.born[pane]
}

// pruneRuns forgets panes that are gone (herdr reuses pane ids), on the
// machines it has a full list from.
func (h *Herdr) pruneRuns(alive map[string]bool, listed func(machine string) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := len(h.runs)
	for p := range h.runs {
		if _, m := split(p); !alive[p] && listed(m) {
			delete(h.runs, p)
		}
	}
	if len(h.runs) != n {
		h.persistRunsLocked()
		h.rev.Add(1)
	}
	n = len(h.perms)
	for p := range h.perms {
		if _, m := split(p); !alive[p] && listed(m) {
			delete(h.perms, p)
		}
	}
	if len(h.perms) != n && h.savePerms != nil {
		h.savePerms(maps.Clone(h.perms))
	}
	n = len(h.born)
	for p, at := range h.born {
		// A pane made after the list was taken is not in it yet.
		if _, m := split(p); !alive[p] && listed(m) && time.Since(at) > time.Minute {
			delete(h.born, p)
		}
	}
	if len(h.born) != n {
		h.persistBornLocked()
	}
}

func (h *Herdr) persistBornLocked() {
	if h.saveBorn == nil {
		return
	}
	h.saveBorn(maps.Clone(h.born))
}

func (h *Herdr) persistRunsLocked() {
	if h.saveRuns == nil {
		return
	}
	cp := make(map[string][2]string, len(h.runs))
	for k, v := range h.runs {
		cp[k] = v
	}
	h.saveRuns(cp)
}

func (h *Herdr) persistNamesLocked() {
	if h.saveNames == nil {
		return
	}
	cp := make(map[string]string, len(h.named))
	for k, v := range h.named {
		cp[k] = v
	}
	h.saveNames(cp)
}

// LoadMachineAliases restores custom computer display names (keyed by machine
// id, "" = the hub itself) and installs the persistence callback.
func (h *Herdr) LoadMachineAliases(m map[string]string, save func(map[string]string)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, v := range m {
		h.aliases[k] = v
	}
	h.saveAliases = save
}

// MachineAlias returns the custom display name for machine id ("" = hub).
// It returns "" when no alias is set, so callers fall back to Machine.Name.
func (h *Herdr) MachineAlias(id string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.aliases[id]
}

// SetMachineAlias stores a custom display name for machine id. An empty alias
// deletes the entry and restores the reported hostname. The map is copied
// before the persistence callback runs (which may take the DB lock).
func (h *Herdr) SetMachineAlias(id, alias string) {
	h.mu.Lock()
	if alias == "" {
		delete(h.aliases, id)
	} else {
		h.aliases[id] = alias
	}
	cp := make(map[string]string, len(h.aliases))
	for k, v := range h.aliases {
		cp[k] = v
	}
	save := h.saveAliases
	h.mu.Unlock()
	h.rev.Add(1)
	if save != nil {
		save(cp)
	}
}

// split turns "w1:p1@mac" into ("w1:p1", "mac").
func split(id string) (local, machine string) {
	if i := strings.LastIndexByte(id, '@'); i >= 0 {
		return id[:i], id[i+1:]
	}
	return id, ""
}

func join(id, machine string) string {
	if machine == "" || id == "" {
		return id
	}
	return id + "@" + machine
}

func (h *Herdr) machine(id string) (*Machine, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if id == "" {
		return h.local, nil
	}
	m := h.remote[id]
	if m == nil || !m.Online {
		return nil, &HerdrError{Code: "machine_offline", Message: fmt.Sprintf("machine %q is not connected", id)}
	}
	return m, nil
}

// Machines lists the hub's machine first, then the others by name.
func (h *Herdr) Machines() []Machine {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := []Machine{*h.local}
	out[0].Version = version
	out[0].Agents = localAgents(h.local.Home, false)
	out[0].PluginAgents = localPluginAgentIDs(localPluginDirForHome(h.local.Home), h.local.Home)
	out[0].Alias = h.aliases[""]
	out[0].LaunchPerm = true
	var rs []Machine
	for _, m := range h.remote {
		cp := *m
		cp.Alias = h.aliases[m.ID]
		rs = append(rs, cp)
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].Name < rs[j].Name })
	return append(out, rs...)
}

// machineIDs are the machines Machines lists, in its order, looked up without
// what each runs.
func (h *Herdr) machineIDs() []string {
	h.mu.RLock()
	rs := slices.Collect(maps.Values(h.remote))
	h.mu.RUnlock()
	sort.Slice(rs, func(i, j int) bool { return rs[i].Name < rs[j].Name || rs[i].Name == rs[j].Name && rs[i].ID < rs[j].ID })
	ids := []string{""}
	for _, m := range rs {
		ids = append(ids, m.ID)
	}
	return ids
}

func (h *Herdr) attach(m *Machine) {
	h.mu.Lock()
	if old := h.remote[m.ID]; old != nil && old.close != nil {
		old.close()
	}
	h.remote[m.ID] = m
	delete(h.remoteSlowUntil, m.ID)
	delete(h.remoteProbing, m.ID)
	cb := h.onChange
	h.mu.Unlock()
	h.rev.Add(1)
	if cb != nil {
		cb()
	}
}

func (h *Herdr) detach(id string, m *Machine) {
	h.mu.Lock()
	if cur := h.remote[id]; cur == m || m == nil {
		if cur != nil {
			cur.Online = false
			if cur.close != nil && m == nil {
				cur.close()
			}
		}
		delete(h.remoteSlowUntil, id)
		delete(h.remoteProbing, id)
		if m == nil {
			delete(h.remote, id)
		}
	}
	cb := h.onChange
	h.mu.Unlock()
	h.rev.Add(1)
	if cb != nil {
		cb()
	}
}

// Client returns the HTTP client for a remote machine's node API.
func (h *Herdr) Client(machine string) (*http.Client, error) {
	_, client, err := h.MachineInfo(machine)
	return client, err
}

// MachineInfo returns a snapshot of a connected remote machine along with its
// tunnel HTTP client.
func (h *Herdr) MachineInfo(machine string) (Machine, *http.Client, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if machine == "" {
		return *h.local, nil, fmt.Errorf("machine %q has no node API", machine)
	}
	m := h.remote[machine]
	if m == nil || !m.Online {
		return Machine{}, nil, &HerdrError{Code: "machine_offline", Message: fmt.Sprintf("machine %q is not connected", machine)}
	}
	if m.client == nil {
		return *m, nil, fmt.Errorf("machine %q has no node API", machine)
	}
	return *m, m.client, nil
}

var routeKeys = []string{"pane_id", "workspace_id", "tab_id", "target"}

// Call routes one herdr request and decodes its result into out.
func (h *Herdr) Call(ctx context.Context, method string, params any, out any) error {
	raw, err := h.call(ctx, method, params)
	if err != nil || out == nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (h *Herdr) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	switch method {
	case "workspace.list", "pane.list", "agent.list":
		return h.fanOut(ctx, method)
	}
	p := map[string]any{}
	if params != nil {
		b, _ := json.Marshal(params)
		json.Unmarshal(b, &p)
	}
	target, found := "", false
	if v, ok := p["_machine"].(string); ok {
		target, found = v, true
		delete(p, "_machine")
	}
	for _, k := range routeKeys {
		v, ok := p[k].(string)
		if !ok || v == "" {
			continue
		}
		if k == "target" && !strings.Contains(v, ":") {
			// An agent name. Older herdr (0.8) only resolves pane ids, and
			// the name may live on another machine: resolve it here.
			if pane := h.paneOfName(ctx, v); pane != "" {
				v = pane
			}
		}
		id, m := split(v)
		if found && m != target {
			return nil, &HerdrError{Code: "cross_machine", Message: "ids from different machines in one call"}
		}
		target, found = m, true
		p[k] = id
	}
	mc, err := h.machine(target)
	if err != nil {
		return nil, err
	}
	raw, err := mc.conn.call(ctx, method, p)
	if err != nil {
		return raw, err
	}
	if method == "pane.send_keys" || method == "pane.send_text" {
		if id, _ := p["pane_id"].(string); id != "" {
			h.mu.Lock()
			h.expireProbeLocked(id)
			h.expireProbeLocked(join(id, target))
			h.mu.Unlock()
		}
	}
	if target != "" {
		raw = suffixIDs(raw, target)
	}
	if method == "agent.get" || method == "pane.get" {
		key := map[string]string{"agent.get": "agent", "pane.get": "pane"}[method]
		var body map[string]json.RawMessage
		if json.Unmarshal(raw, &body) == nil && len(body[key]) > 0 {
			var item map[string]any
			if json.Unmarshal(body[key], &item) == nil && item != nil {
				changed := h.fixStatus(ctx, item)
				pane, _ := item["pane_id"].(string)
				if item["name"] == nil && h.namedFor(pane) != "" {
					item["name"], changed = h.namedFor(pane), true
				}
				if name, _ := item["name"].(string); currentHubSystemName(name, pane) != name {
					item["name"], changed = currentHubSystemName(name, pane), true
				}
				if changed {
					if b, err := json.Marshal(item); err == nil {
						body[key] = b
						raw, _ = json.Marshal(body)
					}
				}
			}
		}
	}
	return raw, nil
}

func (h *Herdr) namedFor(pane string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.named[pane]
}

func (h *Herdr) paneOfName(ctx context.Context, name string) string {
	h.mu.RLock()
	p, ok := h.names[name]
	h.mu.RUnlock()
	if ok {
		return p
	}
	h.Agents(ctx) // refreshes the name index
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.names[name]
}

// fanOut runs a list call on every online machine and merges the results.
// The hub's machine failing is reported only when nothing else answered.
func (h *Herdr) fanOut(ctx context.Context, method string) (json.RawMessage, error) {
	raw, _, err := h.fanOutWithStatus(ctx, method)
	return raw, err
}

func (h *Herdr) fanOutWithStatus(ctx context.Context, method string) (json.RawMessage, map[string]bool, error) {
	return h.listWithStatus(ctx, method, false, true)
}

func (h *Herdr) listWithStatus(ctx context.Context, method string, localOnly, probeScreens bool) (json.RawMessage, map[string]bool, error) {
	key := map[string]string{"workspace.list": "workspaces", "pane.list": "panes", "agent.list": "agents"}[method]
	ms := []Machine{{Local: true}}
	if !localOnly {
		ms = h.Machines()
	}
	type res struct {
		id    string
		items []json.RawMessage
		err   error
		shape bool // its herdr answered, but not a whole list
	}
	ch := make(chan res, len(ms))
	attempted := make([]string, 0, len(ms))
	now := time.Now()
	fastRemote := useRemoteFastListPolicy(ctx)
	remoteTimeout := h.effectiveRemoteListTimeout()
	n := 0
	for _, m := range ms {
		if !m.Local && !m.Online {
			continue
		}
		attempted = append(attempted, m.ID)
		if !m.Local && fastRemote && h.isRemoteSlow(m.ID, now) {
			continue
		}
		n++
		go func(m Machine) {
			mc, err := h.machine(m.ID)
			if err != nil {
				ch <- res{id: m.ID, err: err}
				return
			}
			callCtx := ctx
			var cancel context.CancelFunc
			if !m.Local && fastRemote {
				callCtx, cancel = context.WithTimeout(ctx, remoteTimeout)
				defer cancel()
			}
			if m.Local {
				h.parked.RLock()
				defer h.parked.RUnlock()
			}
			raw, err := mc.conn.call(callCtx, method, nil)
			if err != nil {
				if !m.Local && fastRemote && callCtx.Err() != nil && ctx.Err() == nil {
					h.markRemoteSlow(m.ID, mc, time.Now())
				}
				ch <- res{id: m.ID, err: err}
				return
			}
			if !m.Local && fastRemote {
				h.clearRemoteSlow(m.ID)
			}
			list, err := wholeList(raw, key)
			var items []json.RawMessage
			if err == nil {
				if m.ID != "" {
					list = suffixIDs(list, m.ID)
				}
				err = json.Unmarshal(list, &items)
				if m.Local && len(h.parked.ids) != 0 {
					items = slices.DeleteFunc(items, h.parked.contains)
				}
			}
			ch <- res{id: m.ID, items: items, err: err, shape: err != nil}
		}(m)
	}
	merged := []json.RawMessage{}
	// localErr is the hub machine's failure, returned when nothing answered;
	// only one its herdr gave no answer to marks the hub machine offline.
	var localErr error
	localUp := true
	ok := 0
	byMachine := map[string][]json.RawMessage{}
	answered := make(map[string]bool, len(attempted))
	for i := 0; i < n; i++ {
		r := <-ch
		if r.err != nil {
			if r.id == "" {
				localErr, localUp = r.err, r.shape
			}
			continue
		}
		ok++
		answered[r.id] = true
		byMachine[r.id] = r.items
	}
	h.mu.Lock()
	wasOnline := h.local.Online
	wasSeen := h.localOnlineSeen
	h.local.Online = localUp
	h.localOnlineSeen = true
	if h.lastListOK == nil {
		h.lastListOK = map[string]bool{}
	}
	for _, id := range attempted {
		h.lastListOK[id] = answered[id]
	}
	cb := h.onChange
	h.mu.Unlock()
	if wasOnline != localUp {
		if wasSeen {
			h.rev.Add(1)
		}
		if cb != nil {
			cb()
		}
	}
	if ok == 0 && localErr != nil {
		return nil, answered, localErr
	}
	for _, m := range ms { // stable order: hub machine first
		merged = append(merged, byMachine[m.ID]...)
	}
	if probeScreens && (method == "agent.list" || method == "pane.list") {
		for i, it := range merged {
			var a map[string]any
			if json.Unmarshal(it, &a) == nil && h.fixStatus(ctx, a) {
				merged[i], _ = json.Marshal(a)
			}
		}
	}
	if method == "agent.list" {
		names := map[string]string{}
		h.mu.Lock()
		if localOnly || !probeScreens {
			for name, pane := range h.names {
				if (localOnly && machineOf(pane) != "") || (!localOnly && isHubSystemName(name)) {
					names[name] = pane
				}
			}
		}
		current := map[string]bool{} // names carried by herdr itself in this list
		for i, it := range merged {
			var a map[string]any
			if json.Unmarshal(it, &a) != nil {
				continue
			}
			pane, _ := a["pane_id"].(string)
			name, _ := a["name"].(string)
			if name == "" && h.named[pane] != "" {
				name = h.named[pane]
				a["name"] = name
				merged[i], _ = json.Marshal(a)
			}
			// A Router or Dream session started before the rename keeps its old
			// herdr name; adopt it so no second session is launched.
			adopted := false
			if cur := currentHubSystemName(name, pane); cur != name {
				name, adopted = cur, true
				a["name"] = name
				merged[i], _ = json.Marshal(a)
			}
			if name != "" && pane != "" {
				// Router and Dream are strictly Hub-local system sessions: never let a
				// leftover same-named pane on a remote node hijack Hub routing.
				if isHubSystemName(name) && !isHubLocalPane(pane) {
					continue
				}
				if !localOnly && !probeScreens && isHubSystemName(name) {
					continue
				}
				if adopted && current[name] {
					continue
				}
				names[name] = pane
				if !adopted {
					current[name] = true
				}
			}
		}
		h.names = names
		h.mu.Unlock()
	}
	if method == "pane.list" {
		// Forget names of panes that are gone, on machines that answered.
		live := map[string]bool{}
		for _, it := range merged {
			var p struct {
				ID string `json:"pane_id"`
			}
			if json.Unmarshal(it, &p) == nil {
				live[p.ID] = true
			}
		}
		h.mu.Lock()
		changed := false
		for pane := range h.named {
			if _, ok := byMachine[machineOf(pane)]; ok && !live[pane] {
				delete(h.named, pane)
				changed = true
			}
		}
		for pane := range h.customCmd {
			if _, ok := byMachine[machineOf(pane)]; ok && !live[pane] {
				delete(h.customCmd, pane)
			}
		}
		if changed {
			h.persistNamesLocked()
		}
		h.mu.Unlock()
	}
	out, err := json.Marshal(map[string]any{key: merged})
	return out, answered, err
}

// wholeList reads one machine's answer to a list, before its machine suffix:
// the list under key as it came, null or [] for none. One without key,
// saying there is more, or with an item that does not read as what the list
// holds or lacks its id (null, {}) is no whole answer: it tells nothing of
// what is gone, nor sinks the other machines' items read with it.
func wholeList(raw json.RawMessage, key string) (json.RawMessage, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	list, ok := body[key]
	if !ok {
		return nil, fmt.Errorf("herdr list without %q", key)
	}
	for _, k := range []string{"has_more", "truncated", "next_cursor", "cursor"} {
		if v := string(body[k]); v != "" && v != "null" && v != "false" && v != `""` {
			return nil, fmt.Errorf("herdr list in part (%s)", k)
		}
	}
	var err error
	switch key {
	case "panes":
		err = everyID(list, key, func(p Pane) string { return p.ID })
	case "agents":
		err = everyID(list, key, func(a Agent) string { return a.PaneID })
	default:
		err = everyID(list, key, func(w Workspace) string { return w.ID })
	}
	if err != nil {
		return nil, err
	}
	return list, nil
}

// everyID reads list as items of T, each with its id.
func everyID[T any](list json.RawMessage, key string, id func(T) string) error {
	var items []T
	if err := json.Unmarshal(list, &items); err != nil {
		return err
	}
	for _, it := range items {
		if id(it) == "" {
			return fmt.Errorf("herdr %s item without id", key)
		}
	}
	return nil
}

func machineOf(id string) string { _, m := split(id); return m }

// The removed project Dream ran its sessions in panes of these exact names
// and workspace labels. They stay Calico's own, so their ended records keep
// its old sessions off every list; a name that only starts alike is the
// user's.
var (
	projectDreamNames  = []string{"calico-project-dream", "calico-project-dream-1", "calico-project-dream-2", "calico-project-dream-3"}
	projectDreamLabels = []string{"calico · project dream", "calico · project dream 1", "calico · project dream 2", "calico · project dream 3"}
)

// isManagedRouterName: the router, or one still starting under a temporary
// name (ensureRouterLaunch). A name that only starts alike is the user's.
func isManagedRouterName(name string) bool {
	n, next := strings.CutPrefix(name, routerName+"-next-")
	return name == routerName || next && n != "" && strings.Trim(n, "0123456789") == ""
}

func isHubSystemName(name string) bool {
	return isManagedRouterName(name) || name == dreamName || slices.Contains(projectDreamNames, name)
}

// isHubSystemPane: Calico's own router or Dream pane, or an old project
// Dream's. Its name can lag behind after a restart, its workspace label
// doesn't.
func isHubSystemPane(a AgentView) bool {
	return isHubSystemName(a.Name) || a.WorkspaceLabel == routerLabel || a.WorkspaceLabel == dreamLabel || slices.Contains(projectDreamLabels, a.WorkspaceLabel)
}

func isHubLocalPane(paneID string) bool {
	return paneID != "" && !strings.Contains(paneID, "@")
}

// PanesOnMachine queries pane.list on a single machine ("" = hub local) without
// fanning out to unrelated nodes. Remote IDs receive the usual "@machine" suffix.
func (h *Herdr) PanesOnMachine(ctx context.Context, machine string) ([]Pane, error) {
	mc, err := h.machine(machine)
	if err != nil {
		return nil, err
	}
	raw, err := mc.conn.call(ctx, "pane.list", nil)
	if err != nil {
		return nil, err
	}
	if machine != "" {
		raw = suffixIDs(raw, machine)
	}
	var r struct {
		Panes []Pane `json:"panes"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	return r.Panes, nil
}

// suffixIDs appends "@machine" to every id-like string in a herdr result.
func suffixIDs(raw json.RawMessage, machine string) json.RawMessage {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	var walk func(any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if s, ok := val.(string); ok && s != "" && (k == "pane_id" || k == "workspace_id" || k == "tab_id") {
					t[k] = join(s, machine)
				} else {
					t[k] = walk(val)
				}
			}
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
		}
		return x
	}
	b, _ := json.Marshal(walk(v))
	return b
}

// streamDialer opens a fresh multiplexed stream for one purpose on a node.
func streamDialer(open func() (net.Conn, error), kind string) func(ctx context.Context) (net.Conn, error) {
	// yamux Open has its own timeout and cannot be interrupted by ctx.
	// Keep at most one such open per dialer when callers give up waiting.
	opening := make(chan struct{}, 1)
	type result struct {
		conn net.Conn
		err  error
	}
	return func(ctx context.Context) (net.Conn, error) {
		select {
		case opening <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			<-opening
			return nil, err
		}
		ready := make(chan result)
		go func() {
			defer func() { <-opening }()
			c, err := open()
			if err == nil {
				err = ctx.Err()
				if err == nil {
					conn := c
					stop := context.AfterFunc(ctx, func() { _ = conn.SetWriteDeadline(time.Now()) })
					_, err = conn.Write([]byte(kind + "\n"))
					if !stop() && err == nil {
						err = ctx.Err()
					}
				}
			}
			if err != nil && c != nil {
				c.Close()
				c = nil
			}
			select {
			case ready <- result{conn: c, err: err}:
			case <-ctx.Done():
				if c != nil {
					c.Close()
				}
			}
		}()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case r := <-ready:
			return r.conn, r.err
		}
	}
}

// isHerdrUnsupportedPromptErr reports whether Herdr's native agent.prompt RPC
// structurally refuses a pane whose lifecycle is reported via pane.report_agent
// (such as `calico _bridge <kind>` for built-in bridges or standalone ACP
// plugins) rather than tracked as a built-in foreground manifest agent.
func isHerdrUnsupportedPromptErr(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "not an active named agent") ||
		strings.Contains(low, "no longer the pane foreground process")
}

func isBridgeTerminalTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	if strings.Contains(t, " _bridge ") || strings.HasSuffix(t, " _bridge") {
		return true
	}
	fields := strings.Fields(t)
	if len(fields) >= 2 {
		cmd := strings.ToLower(strings.TrimLeft(fields[0], "/~"))
		if cmd == "calico" || strings.HasSuffix(cmd, "/calico") || strings.HasSuffix(cmd, "\\calico") || strings.HasSuffix(cmd, "/calico.exe") {
			arg := strings.TrimRight(fields[1], "….")
			if strings.HasPrefix(arg, "_b") && strings.HasPrefix("_bridge", arg) {
				return true
			}
		}
	}
	return false
}

// shouldFallbackBridgePrompt decides whether a Herdr `agent_not_ready` error
// on an idle/done pane should fall back to bracketed paste + Enter.
// Built-in native Herdr agents (Claude, Codex, Agy, Gemini) never bypass
// `agent_not_ready` so startup readiness gates (launch_pending /
// interactive_ready) remain strictly enforced. Reported `calico _bridge`
// sessions (built-in bridges and standalone ACP plugins) are structurally
// rejected by Herdr 0.9+ `agent.prompt`, so once reported idle they submit via
// bracketed paste.
func shouldFallbackBridgePrompt(kind, status, title, errMsg string, launchPending bool, interactiveReady *bool) bool {
	if kind == "" || launchPending {
		return false
	}
	if status != "idle" && status != "done" {
		return false
	}
	switch kind {
	case "claude", "codex", "agy", "antigravity", "gemini":
		return false
	}
	if kind == windowsCodexKind || isBridgeTerminalTitle(title) {
		return true
	}
	if isHerdrUnsupportedPromptErr(errMsg) {
		return true
	}
	if isBridgeKind(kind) && interactiveReady == nil {
		return true
	}
	return false
}

// Prompt submits text to an agent via herdr's native agent.prompt RPC
// (requires herdr 0.9+). Built-in native agents (Claude, Codex, Agy, Gemini)
// never force-paste past agent_not_ready; reported `calico _bridge` agents
// (built-in bridges and standalone ACP plugins) fall back to bracketed paste
// once confirmed idle and free of interactive dialogs.
func (h *Herdr) Prompt(ctx context.Context, target, text string) error {
	err := h.Call(ctx, "agent.prompt", map[string]any{"target": target, "text": text}, nil)
	var he *HerdrError
	if err == nil || !errors.As(err, &he) {
		return err
	}
	pane := ""
	if he.Code == "agent_not_found" && !strings.Contains(target, ":") {
		if pane = h.paneOfName(ctx, target); pane != "" {
			err = h.Call(ctx, "agent.prompt", map[string]any{"target": pane, "text": text}, nil)
			he = nil
			if err == nil || !errors.As(err, &he) {
				return err
			}
		}
	}
	if he.Code != "agent_not_ready" {
		return err
	}
	if pane == "" {
		pane = target
		if !strings.Contains(pane, ":") {
			if pane = h.paneOfName(ctx, target); pane == "" {
				return err
			}
		}
	}
	var info struct {
		Agent struct {
			Agent         *string `json:"agent"`
			Status        string  `json:"agent_status"`
			Ready         *bool   `json:"interactive_ready"`
			LaunchPending bool    `json:"launch_pending"`
			TerminalTitle string  `json:"terminal_title_stripped"`
		} `json:"agent"`
	}
	if h.Call(ctx, "agent.get", map[string]any{"target": pane}, &info) != nil {
		return err
	}
	if !info.Agent.LaunchPending && (info.Agent.Status == "working" || info.Agent.Status == "blocked") {
		return &HerdrError{Code: "agent_blocked", Message: "agent is " + info.Agent.Status}
	}
	bridgeFallback := shouldFallbackBridgePrompt(deref(info.Agent.Agent), info.Agent.Status, info.Agent.TerminalTitle, he.Message, info.Agent.LaunchPending, info.Agent.Ready)
	customFallback := !bridgeFallback &&
		h.IsCustomCommand(pane) &&
		!info.Agent.LaunchPending &&
		(info.Agent.Status == "idle" || info.Agent.Status == "done")
	if !bridgeFallback && !customFallback {
		return err
	}
	// Guard against pasting over an interactive approval/question dialog,
	// active turn, bare shell, or still-booting custom TUI screen.
	res, rerr := h.Read(ctx, pane, "detection", "text", 0)
	if rerr == nil && screenAsks(res.Text) {
		return &HerdrError{Code: "agent_blocked", Message: "agent is showing a question"}
	}
	if customFallback {
		if rerr != nil {
			return err
		}
		if screenLooksActivelyWorking(res.Text) {
			return &HerdrError{Code: "agent_blocked", Message: "agent is working"}
		}
		if screenLooksLikeBareShell(res.Text) || (!screenLooksCodexReady(res.Text) && !screenLooksIdle(res.Text)) {
			return err
		}
	}
	return h.sendBracketedPrompt(ctx, pane, text)
}

var promptPasteEnterDelay = 300 * time.Millisecond

func promptPasteDelayForText(text string) time.Duration {
	base := promptPasteEnterDelay
	if base <= 0 {
		return 0
	}
	n := len(text)
	switch {
	case n > 4000:
		return base + (base*5)/3 // 300ms -> 800ms
	case n > 1500:
		return base + (base*5)/6 // 300ms -> 550ms
	default:
		return base
	}
}

func (h *Herdr) sendBracketedPrompt(ctx context.Context, pane, text string) error {
	if err := h.pastePrompt(ctx, pane, text); err != nil {
		return err
	}
	return h.Call(ctx, "pane.send_keys", map[string]any{"pane_id": pane, "keys": []string{"enter"}}, nil)
}

// pastePrompt leaves submission to the caller after the paste has settled.
func (h *Herdr) pastePrompt(ctx context.Context, pane, text string) error {
	// Bracketed paste keeps multi-line text in one message.
	if e := h.Call(ctx, "pane.send_text", map[string]any{"pane_id": pane, "text": "\x1b[200~" + text + "\x1b[201~"}, nil); e != nil {
		return e
	}
	opSent(ctx, nil) // its text is in: a failed enter leaves it unsure, not refused (opWrote)
	if delay := promptPasteDelayForText(text); delay > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	return nil
}

// PromptPaneDirect submits text directly to a pane whose screen has been
// verified idle (e.g. when herdr still reports "working" because of a stale
// spinner glyph in the terminal title). It re-reads the screen immediately
// before sending and refuses if a dialog or active working cue is present.
func (h *Herdr) PromptPaneDirect(ctx context.Context, pane, text string) error {
	if pane == "" {
		return &HerdrError{Code: "agent_not_found", Message: "empty pane id"}
	}
	res, err := h.Read(ctx, pane, "detection", "text", 0)
	if err != nil {
		return err
	}
	if screenAsks(res.Text) {
		return &HerdrError{Code: "agent_blocked", Message: "agent is showing a question"}
	}
	if screenLooksActivelyWorking(res.Text) {
		return &HerdrError{Code: "agent_blocked", Message: "agent is working"}
	}
	return h.sendBracketedPrompt(ctx, pane, text)
}

// ScreenAsks reports whether a pane's screen shows a question with choices.
func (h *Herdr) ScreenAsks(ctx context.Context, pane string) bool {
	res, err := h.Read(ctx, pane, "detection", "text", 0)
	if err != nil {
		return false
	}
	return screenAsks(res.Text)
}

// screenAsks: a live interactive dialog at the bottom of the screen. Ordinary
// prose (including Markdown numbered lists above an idle prompt) and dialogs
// quoted in the transcript must not match:
//   - an idle prompt (">", "❯", "›") or idle footer ("? for shortcuts") below
//     the menu disqualifies it;
//   - a cursorless numbered list needs a key hint ("Enter to confirm · Esc to cancel");
//   - a numbered list without a key hint needs a single selection cursor ("❯ 1." / "› 1.");
//   - a non-numbered cursor menu needs both a key hint and a single selection cursor.
func screenAsks(screen string) bool {
	_, ok := screenAsk(screen)
	return ok
}

// screenAsk returns the dialog screenAsks finds, with its id; the id is only
// computed when the screen asks.
func screenAsk(screen string) (a Approval, ok bool) {
	a = parseDialog(screen)
	switch {
	case a.idleBelow || a.after > maxBelowMenu:
	case isSingleEnterContinueChoice(a):
		ok = true
	case isFreeformApproval(a): // a typed-answer question (Codex freeform)
		ok = true
	case len(a.Choices) < 2:
	case a.Choices[0].Text == "":
		ok = a.Hint != "" && a.cursors == 1
	default:
		ok = a.Hint != "" || a.cursors == 1
	}
	if ok {
		a.fingerprint()
		if _, quota := quotaDialogIn(a, cliAuthDetectOptions{}); quota {
			a.Kind = blockedKindQuota
		}
	}
	return a, ok
}

// maxBelowMenu: a live dialog has at most a footer or status line or two
// under its options (agy: "auto · Gemini 4 Carbon · high").
const maxBelowMenu = 4

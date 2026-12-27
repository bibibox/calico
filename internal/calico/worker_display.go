package calico

import (
	"cmp"
	"math"
	"strings"
	"time"
)

type workerLiveSnapshot struct {
	at     time.Time
	byPane map[string]liveAgent
}

func (snap herdrSnapshot) workerLiveSnapshot() workerLiveSnapshot {
	live := workerLiveSnapshot{at: snap.at, byPane: make(map[string]liveAgent, len(snap.panes))}
	for _, p := range snap.panes {
		live.byPane[p.ID] = liveAgent{Pane: p.ID, Workspace: p.WorkspaceID, Kind: deref(p.Agent), Status: p.AgentStatus}
	}
	for _, a := range snap.agents {
		p := live.byPane[a.PaneID]
		if p.Workspace != "" && a.WorkspaceID != "" && p.Workspace != a.WorkspaceID {
			// The workspace changed between the two herdr reads.
			delete(live.byPane, a.PaneID)
			continue
		}
		p.Pane, p.Name = a.PaneID, deref(a.Name)
		p.Workspace = firstNonEmpty(a.WorkspaceID, p.Workspace)
		p.Kind = firstNonEmpty(deref(a.Agent), p.Kind)
		p.Status = firstNonEmpty(p.Status, a.AgentStatus)
		if a.Session != nil {
			p.Session = sessionID(a.Session.Kind, a.Session.Value)
		}
		live.byPane[a.PaneID] = p
	}
	return live
}

// Use the pane binding as the join key. An observation from before a worker
// was created, or one carrying a different workspace or session, cannot
// contribute status or receive metadata from the current worker.
func workerMatchesLivePane(w *Worker, a liveAgent, at time.Time) bool {
	return w.PaneID != "" && a.Pane != "" &&
		w.PaneID == a.Pane &&
		(at.IsZero() || (!at.Before(w.CreatedAt) && !at.Before(w.bindingAt))) &&
		(a.Name == "" || a.Name == w.Name) &&
		(w.WorkspaceID == "" || a.Workspace == "" || w.WorkspaceID == a.Workspace ||
			join(w.WorkspaceID, machineOf(a.Pane)) == a.Workspace) &&
		(w.Session == "" || a.Session == "" || w.Session == a.Session)
}

// What a blocked agent waits for, "" for the human; quota is an error's kind too.
const (
	blockedKindRouter = "router" // a worker's dialog the main assistant may answer (AskPermissions off)
	blockedKindQuota  = "quota"
)

// errorKind tells an error a spent quota caused.
func errorKind(status, lastError string) string {
	if (status == workerStatusError || status == workerStatusFailed) && isQuotaExhaustedError(lastError) {
		return blockedKindQuota
	}
	return ""
}

type workerDisplayStatus struct {
	status      string
	askSilenced bool
	blockedKind string
	display     string // final user-visible status, shared by every client
	live        string // its pane's status, held working by background work (bgHeld): what its finish mark runs on
	foreground  string // status with a finish read still done
}

func newWorkerDisplayStatus(status string, silenceAsk, ended bool) workerDisplayStatus {
	d := workerDisplayStatus{status: status, askSilenced: status == workerStatusBlocked && silenceAsk, display: status}
	if ended && status != workerStatusFailed && status != workerStatusError {
		d.display = workerStatusGone
	} else if d.askSilenced {
		d.display = workerStatusWorking
	}
	return d
}

// resolveWorkerDisplayStatus applies the same precedence to every view of a
// worker. The caller supplies live status only for a matching pane binding.
func resolveWorkerDisplayStatus(w *Worker, live string, staleWorking, silenceAsk bool) workerDisplayStatus {
	status := w.Status
	if w.Ended || w.Stopped || w.Hibernating || status == workerStatusGone || status == workerStatusFailed {
		return newWorkerDisplayStatus(status, false, w.Ended)
	}
	if (status == "" || status == "shell") && isWorkerAgentKind(w.Kind) {
		status = workerStatusStarting
	}
	sticky := status == workerStatusError || status == workerStatusRetrying || status == workerStatusWaiting
	switch live {
	case workerStatusWorking:
		if !(staleWorking && (status == workerStatusError || status == workerStatusRetrying)) {
			status = live
		}
	case workerStatusIdle, workerStatusDone, workerStatusUnknown:
		if !sticky && !(status == workerStatusStarting && live == workerStatusUnknown) {
			status = live
		}
	case workerStatusBlocked:
		// Never let a lingering quota-limit popup override a classified
		// quota-exhausted error back into an orange blocked prompt.
		if !(status == workerStatusError && isQuotaExhaustedError(w.LastError)) {
			status = live
		}
	case workerStatusWaiting:
		status = live
	}
	return newWorkerDisplayStatus(status, silenceAsk, false)
}

func isWorkerAgentKind(kind string) bool {
	kind = strings.TrimSpace(kind)
	return kind != "" && !strings.EqualFold(kind, "shell")
}

func (sp *Super) workerAskSilencedLocked(w *Worker, now time.Time) bool {
	if w.Ended || w.Stopped || w.Name == "" || w.Name == routerName ||
		sp.st.Settings.AskPermissions || sp.workerBlockedSurfaced[w.Name] {
		return false
	}
	at := sp.workerBlockedSinceLocked(w.Name)
	return at.IsZero() || now.Sub(at) < sp.bypassBlockedGrace()
}

func (s *Server) workerLivePaneDisplayLocked(w *Worker, live workerLiveSnapshot, now time.Time) (workerDisplayStatus, string, bool) {
	if w.PaneID == "" || len(live.byPane) == 0 {
		return workerDisplayStatus{}, "", false
	}
	a, found := live.byPane[w.PaneID]
	if !found || !workerMatchesLivePane(w, a, live.at) {
		return workerDisplayStatus{}, "", false
	}
	phase, shown := "", ""
	if a.Kind != "" && !w.Ended && !w.Stopped && !w.Hibernating {
		phase = s.herdr.bgHeld(a.Pane, a.Status, a.Kind)
		shown = phase
		// Read only, under sp.mu: the broadcaster's pass marks the finish (advanceLifecycle).
		if phase == workerStatusDone && s.seen.finishRead(a.Pane, w.CreatedAt) {
			shown = workerStatusIdle
		}
	}
	d := s.sup.workerDisplayStatusLocked(w, shown, now)
	d.live, d.foreground = phase, d.status
	if shown != phase && d.status == shown {
		d.foreground = phase
	}
	return d, a.Pane, true
}

func (s *Server) workerDisplayLocked(w *Worker, live workerLiveSnapshot, now time.Time) (workerDisplayStatus, string) {
	if display, pane, ok := s.workerLivePaneDisplayLocked(w, live, now); ok {
		return display, pane
	}
	return s.sup.workerDisplayStatusLocked(w, "", now), ""
}

func (sp *Super) workerDisplayStatusLocked(w *Worker, live string, now time.Time) workerDisplayStatus {
	if w.Ended || w.Stopped || w.Hibernating || w.Status == workerStatusGone || w.Status == workerStatusFailed {
		return newWorkerDisplayStatus(w.Status, false, w.Ended)
	}
	mark := sp.workerStaleWorking[w.Name]
	d := resolveWorkerDisplayStatus(w, live, mark.paneID != "" && mark.paneID == w.PaneID, sp.workerAskSilencedLocked(w, now))
	if d.status == workerStatusBlocked && w.Name != routerName && !sp.st.Settings.AskPermissions {
		d.blockedKind = blockedKindRouter
	}
	return d
}

// cloneWorkerForDisplay is w's view copy; run is its workerRunLocked.
func cloneWorkerForDisplay(w *Worker, display workerDisplayStatus, run string) *Worker {
	cp := cloneWorker(w)
	normalizeWorkerViewMeta(cp)
	cp.Status, cp.AskSilenced, cp.DisplayStatus = display.status, display.askSilenced, display.display
	cp.BlockedKind, cp.ErrorKind = display.blockedKind, errorKind(display.status, w.LastError)
	cp.WorkerRun = run
	cp.Aborted = isWorkerAborted(w)
	return cp
}

func (sp *Super) workerPaneDisplay(a liveAgent, at, now time.Time) (workerDisplayStatus, bool) {
	if sp == nil {
		return workerDisplayStatus{}, false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return workerDisplayStatus{}, false
	}
	var w *Worker
	for _, candidate := range sp.st.Workers {
		if candidate == nil || !workerMatchesLivePane(candidate, a, at) || candidate.Name == routerName {
			continue
		}
		if w == nil || preferWorkerPane(candidate, w.Name, w.CreatedAt, !w.Ended && !w.Stopped) {
			w = candidate
		}
	}
	if w == nil {
		return workerDisplayStatus{}, false
	}
	live := a.Status
	if sp.s != nil {
		live = sp.s.herdr.bgHeld(a.Pane, live, w.Kind)
	}
	return sp.workerDisplayStatusLocked(w, live, now), true
}

// The per-pane snapshot contains only value fields. It can be compared to the
// last SSE projection to detect display changes even without a lifecycle event.
type workerPaneDisplay struct {
	name, kind, label, session, lastError, topic string
	createdAt, bindingAt                         time.Time
	generation                                   uint64
	run                                          [2]string
	hasRun, active, ended                        bool
	retryCount                                   int
	workerDisplayStatus
}

type workerStateSnap struct {
	lastReadEntryID string
	generation      uint64
	byPane          map[string]workerPaneDisplay
	takeover        map[string]topicTakeover // normalized topic → candidates
}

// topicTakeover indexes one topic's takeover candidates: the newest one and
// the newest on any other pane. Worker names are unique and an error row is
// never a candidate itself, so its own pane is the only exclusion left.
type topicTakeover struct {
	pane          string // newest candidate's pane; "" matches no row
	newest, other int64  // Unix ms, the precision clients compare at
}

func (t *topicTakeover) add(ms int64, pane string) {
	switch {
	case ms > t.newest:
		if pane == "" || pane != t.pane {
			t.other = t.newest
		}
		t.newest, t.pane = ms, pane
	case pane == "" || pane != t.pane:
		t.other = max(t.other, ms)
	}
}

// newerThan reports a candidate created strictly after ms on another pane.
func (t topicTakeover) newerThan(ms int64, pane string) bool {
	if t.pane != "" && t.pane == pane {
		return t.other > ms
	}
	return t.newest > ms
}

func isWorkerTakeoverStatus(display string) bool {
	switch display {
	case workerStatusWorking, workerStatusStarting, workerStatusWaiting, workerStatusRetrying, workerStatusBlocked, workerStatusDone:
		return true
	}
	return false
}

// addTakeover records a live worker, bound to a pane or not, that can take
// over an errored worker of the same topic.
func (snap *workerStateSnap) addTakeover(w *Worker, display workerDisplayStatus) {
	if w.Ended || w.Name == routerName || w.Topic == "" || !isWorkerTakeoverStatus(display.display) {
		return
	}
	key := normalizeTopicKey(w.Topic)
	if key == "" {
		return
	}
	if snap.takeover == nil {
		snap.takeover = map[string]topicTakeover{}
	}
	t, ok := snap.takeover[key]
	if !ok {
		t = topicTakeover{newest: math.MinInt64, other: math.MinInt64}
	}
	t.add(w.CreatedAt.UnixMilli(), w.PaneID)
	snap.takeover[key] = t
}

// workerGroup places a managed worker's row: "hidden" once read, "recent" for
// an error a human has seen or a newer same-topic worker has taken over, and
// "active" otherwise, including unread done and unseen errors. v carries the
// final display status and Seen.
func (snap *workerStateSnap) workerGroup(wk workerPaneDisplay, v *AgentView) string {
	switch v.DisplayStatus {
	case workerStatusIdle, workerStatusGone:
		return "hidden"
	case workerStatusError:
		if v.Seen || snap.takenOver(wk, v) {
			return "recent"
		}
	}
	return "active"
}

func (snap *workerStateSnap) takenOver(wk workerPaneDisplay, v *AgentView) bool {
	t, ok := snap.takeover[normalizeTopicKey(cmp.Or(wk.topic, v.Topic))]
	if !ok {
		return false
	}
	created := wk.createdAt
	if v.CreatedAt != nil {
		created = *v.CreatedAt
	}
	return t.newerThan(created.UnixMilli(), v.PaneID)
}

// add records w for topic takeover, then, if it is bound to pane, as that
// pane's display row.
func (snap *workerStateSnap) add(w *Worker, display workerDisplayStatus, pane string) {
	snap.addTakeover(w, display)
	if pane == "" {
		return
	}
	if snap.byPane == nil {
		snap.byPane = map[string]workerPaneDisplay{}
	}
	active := !w.Ended && !w.Stopped
	if prev, ok := snap.byPane[pane]; ok && !preferWorkerPane(w, prev.name, prev.createdAt, prev.active) {
		return
	}
	p := workerPaneDisplay{
		name: w.Name, kind: strings.TrimSpace(w.Kind), label: cleanWorkerLabel(w.Label), session: w.Session, topic: w.Topic,
		createdAt: w.CreatedAt, bindingAt: w.bindingAt, generation: w.generation, active: active, ended: w.Ended, workerDisplayStatus: display,
	}
	if _, _, run := resolveWorkerEffectiveRun(w); run != nil {
		p.run, p.hasRun = *run, true
	}
	p.lastError, p.retryCount = w.LastError, w.RetryCount
	snap.byPane[pane] = p
}

func preferWorkerPane(w *Worker, name string, createdAt time.Time, active bool) bool {
	// Resolve duplicate bindings consistently when the pane has no agent name.
	if live := !w.Ended && !w.Stopped; live != active {
		return live
	}
	return w.CreatedAt.After(createdAt) || (w.CreatedAt.Equal(createdAt) && w.Name < name)
}

func (s *Server) workerStateSnapshot(live workerLiveSnapshot, now time.Time) workerStateSnap {
	if s.sup == nil {
		return workerStateSnap{}
	}
	sp := s.sup
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return workerStateSnap{}
	}
	snap := workerStateSnap{lastReadEntryID: sp.st.LastReadEntryID, generation: sp.sseGeneration()}
	if len(live.byPane) == 0 {
		return snap
	}
	for _, w := range sp.st.Workers {
		// Live workers without a pane can still take over a topic.
		if w == nil || (w.PaneID == "" && w.Ended) {
			continue
		}
		if display, pane, ok := s.workerLivePaneDisplayLocked(w, live, now); ok {
			snap.add(w, display, pane)
		} else if !w.Ended {
			snap.add(w, s.sup.workerDisplayStatusLocked(w, "", now), "")
		}
	}
	return snap
}

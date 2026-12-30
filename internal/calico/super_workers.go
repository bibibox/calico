package calico

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------- workers

func (sp *Super) workerSpawnOriginLocked(ref, fallback string) string {
	id := strings.TrimPrefix(ref, "#")
	var w *Worker
	if e := sp.findEntryLocked(id); e != nil {
		if e.Role != "event" || e.WorkerID == "" {
			return fallback
		}
		w = sp.workerForIdentityLocked(e.Ref, e.WorkerID, e.At)
	} else if t := sp.findTriggerLocked(id); t != nil && t.Source == "worker" && t.Meta[triggerMetaWorkerID] != "" {
		w = sp.workerForTriggerLocked(t)
	} else {
		return fallback
	}
	if w == nil {
		return ""
	}
	return strings.TrimSpace(w.OriginEntry)
}

// workerTargetMatches: a trigger addressed to one worker run (its brief, a
// send, a `timer --to wN`) never reaches a newer run under the same name.
func workerTargetMatches(t *Trigger, w *Worker) bool {
	id := t.Meta[triggerMetaToWorker]
	if id == "" && t.Meta[triggerMetaKind] == workerTriggerBrief {
		id = t.Meta[triggerMetaWorkerID]
	}
	return id == "" || workerIDMatches(w, id)
}

var (
	workerNameRe = regexp.MustCompile(`[^a-z0-9_-]+`)
	// A worker run's immutable ID w_59 is written w59 in commands and links.
	// Names of this shape are reserved, so an ID never falls back to a name.
	workerIDRe = regexp.MustCompile(`^w_?(\d{1,15})$`)
)

func workerShortID(id string) string { return strings.Replace(id, "_", "", 1) }

// workerCmdRef is how event text and command output name a worker run.
func workerCmdRef(w *Worker) string { return orStr(workerShortID(w.ID), w.Name) }

// lookupWorkerLocked finds a worker by name, or a run by its ID: only that
// run, never a newer one that took its name.
func (sp *Super) lookupWorkerLocked(ref string) *Worker {
	ref = strings.TrimSpace(ref)
	m := workerIDRe.FindStringSubmatch(ref)
	if m == nil {
		return sp.st.Workers[ref]
	}
	return sp.workerByIDLocked("w_" + m[1])
}

func (sp *Super) workerByIDLocked(id string) *Worker {
	for _, w := range sp.st.Workers {
		if w != nil && w.ID == id {
			return w
		}
	}
	return nil
}

const (
	workerTriggerReport       = "report"
	workerTriggerTurn         = "turn"
	workerTriggerBlocked      = "blocked"
	workerTriggerError        = "error"
	workerTriggerStartFailure = "start_failed"
	workerTriggerExited       = "exited"
	workerTriggerRestored     = "restored"
	workerTriggerHibernated   = "hibernated"
	workerTriggerWatchdog     = "watchdog"
	workerTriggerQueueStalled = "queue_stalled"
	workerTriggerBrief        = "brief"
)

// ponytail: the queue is in memory only. After a Hub restart a queued spawn is
// reported to the main assistant as failed to start, for it to spawn again; keep
// the queue in the database should limits see much use.
type engineSlotWaiter struct {
	ref   workerRef
	canon string
	ch    chan struct{}
}

func (sp *Super) engineMaxConcurrentLocked(kind string) int {
	if sp == nil || sp.st == nil || len(sp.st.Settings.EngineMaxConcurrent) == 0 {
		return 0
	}
	canon := canonicalEngineKind(kind)
	if canon == "" {
		return 0
	}
	if n := sp.st.Settings.EngineMaxConcurrent[canon]; n > 0 {
		return n
	}
	if raw := strings.ToLower(strings.TrimSpace(kind)); raw != "" && raw != canon {
		if n := sp.st.Settings.EngineMaxConcurrent[raw]; n > 0 {
			return n
		}
	}
	return 0
}

func (sp *Super) isWorkerSlotWaitingLocked(w *Worker) bool {
	if sp == nil || w == nil || w.Name == "" {
		return false
	}
	gen, ok := sp.workerSlotWaiting[w.Name]
	return ok && gen == w.generation
}

func (sp *Super) isWorkerSlotWaiting(name string) bool {
	if sp == nil || name == "" {
		return false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.isWorkerSlotWaitingLocked(sp.st.Workers[name])
}

func (sp *Super) hasQueuedTriggerForWorkerLocked(name string) bool {
	if sp == nil || sp.st == nil || name == "" {
		return false
	}
	for _, t := range sp.st.Triggers {
		if t != nil && t.Status == "queued" && !sp.isQuarantinedTriggerLocked(t) && contains(t.Targets, name) {
			return true
		}
	}
	return false
}

func (sp *Super) activeEngineWorkersLocked(canon, excludeName string) int {
	if sp == nil || sp.st == nil || canon == "" {
		return 0
	}
	n := 0
	for _, w := range sp.st.Workers {
		if w == nil || w.Name == routerName || w.Name == excludeName || w.Ended || w.Stopped || w.Hibernating || sp.isQuarantinedWorkerLocked(w) {
			continue
		}
		if canonicalEngineKind(w.Kind) != canon {
			continue
		}
		if sp.isWorkerSlotWaitingLocked(w) {
			continue
		}
		if isActiveWorkingWorker(w) || ((w.Status == workerStatusIdle || w.Status == workerStatusDone) && sp.hasQueuedTriggerForWorkerLocked(w.Name)) {
			n++
		}
	}
	return n
}

func (sp *Super) enqueueEngineSlotWaiterLocked(w *Worker, ref workerRef, canon string, limit int) *engineSlotWaiter {
	if sp.workerSlotWaiting == nil {
		sp.workerSlotWaiting = map[string]uint64{}
	}
	if sp.engineSlotWaiters == nil {
		sp.engineSlotWaiters = map[string][]*engineSlotWaiter{}
	}
	sp.workerSlotWaiting[ref.name] = ref.generation
	if w != nil {
		sp.setWorkerNoteLocked(w, fmt.Sprintf("waiting for %s slot (limit %d)", canon, limit))
	}
	waiter := &engineSlotWaiter{
		ref:   ref,
		canon: canon,
		ch:    make(chan struct{}, 1),
	}
	sp.engineSlotWaiters[canon] = append(sp.engineSlotWaiters[canon], waiter)
	return waiter
}

func (sp *Super) removeEngineSlotWaiterLocked(waiter *engineSlotWaiter) {
	if sp == nil || waiter == nil {
		return
	}
	if gen, ok := sp.workerSlotWaiting[waiter.ref.name]; ok && gen == waiter.ref.generation {
		delete(sp.workerSlotWaiting, waiter.ref.name)
	}
	list := sp.engineSlotWaiters[waiter.canon]
	if len(list) == 0 {
		return
	}
	out := slices.DeleteFunc(list, func(x *engineSlotWaiter) bool { return x == waiter })
	if len(out) == 0 {
		delete(sp.engineSlotWaiters, waiter.canon)
	} else {
		sp.engineSlotWaiters[waiter.canon] = out
	}
}

func (sp *Super) notifyEngineSlotLocked() {
	if sp == nil || len(sp.engineSlotWaiters) == 0 {
		return
	}
	for canon, list := range sp.engineSlotWaiters {
		for len(list) > 0 && sp.spawningWorkerLocked(list[0].ref) == nil {
			head := list[0]
			if gen, ok := sp.workerSlotWaiting[head.ref.name]; ok && gen == head.ref.generation {
				delete(sp.workerSlotWaiting, head.ref.name)
			}
			list = list[1:]
		}
		if len(list) == 0 {
			delete(sp.engineSlotWaiters, canon)
			continue
		}
		sp.engineSlotWaiters[canon] = list
		select {
		case list[0].ch <- struct{}{}:
		default:
		}
	}
}

// cancelWaitingWorkerSpawns ends the spawns still queued for an engine slot when
// the Hub stops. One already launching goes on: the next Hub finds its pane
// (recoverStartingWorkers).
func (sp *Super) cancelWaitingWorkerSpawns() {
	if sp == nil {
		return
	}
	sp.mu.Lock()
	for name := range sp.workerSpawnCancels {
		if sp.isWorkerSlotWaitingLocked(sp.st.Workers[name]) {
			sp.cancelWorkerSpawnLocked(name)
		}
	}
	sp.mu.Unlock()
}

func (sp *Super) waitForEngineSlot(ctx context.Context, waiter *engineSlotWaiter) error {
	if waiter == nil {
		return nil
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		sp.mu.Lock()
		w := sp.spawningWorkerLocked(waiter.ref)
		if w == nil || ctx.Err() != nil {
			sp.removeEngineSlotWaiterLocked(waiter)
			sp.notifyEngineSlotLocked()
			sp.mu.Unlock()
			return errors.New("worker stopped")
		}
		if !sp.st.Settings.Paused {
			// Prune cancelled/stale entries ahead of this waiter.
			list := sp.engineSlotWaiters[waiter.canon]
			for len(list) > 0 && list[0] != waiter && sp.spawningWorkerLocked(list[0].ref) == nil {
				head := list[0]
				if gen, ok := sp.workerSlotWaiting[head.ref.name]; ok && gen == head.ref.generation {
					delete(sp.workerSlotWaiting, head.ref.name)
				}
				list = list[1:]
			}
			sp.engineSlotWaiters[waiter.canon] = list
			isHead := len(list) > 0 && list[0] == waiter
			limit := sp.engineMaxConcurrentLocked(waiter.canon)
			if isHead && (limit <= 0 || sp.activeEngineWorkersLocked(waiter.canon, waiter.ref.name) < limit) {
				sp.removeEngineSlotWaiterLocked(waiter)
				if sp.workerSlotAcquiredAt == nil {
					sp.workerSlotAcquiredAt = map[string]time.Time{}
				}
				sp.workerSlotAcquiredAt[w.Name] = sp.now()
				if strings.HasPrefix(w.Note, "waiting for ") && strings.Contains(w.Note, " slot (limit ") {
					sp.setWorkerNoteLocked(w, "")
				}
				sp.changedLocked()
				sp.notifyEngineSlotLocked()
				sp.mu.Unlock()
				return nil
			}
		}
		sp.mu.Unlock()

		select {
		case <-ctx.Done():
			sp.mu.Lock()
			sp.removeEngineSlotWaiterLocked(waiter)
			sp.notifyEngineSlotLocked()
			sp.mu.Unlock()
			return errors.New("worker stopped")
		case <-waiter.ch:
		case <-ticker.C:
		}
	}
}

func workerTriggerMeta(w *Worker, kind, summary string) map[string]string {
	return map[string]string{
		triggerMetaKind:     kind,
		triggerMetaWorkerID: w.ID,
		triggerMetaSummary:  clip(strings.TrimSpace(strings.ToValidUTF8(summary, "\ufffd")), 600),
	}
}

// workerOnlineError: the conversation asked to be resumed is live, in ref.
type workerOnlineError struct{ asked, ref string }

func (e *workerOnlineError) Error() string {
	return fmt.Sprintf("%s's conversation is still running as %s: `send` it instead, or pass --or-send", e.asked, e.ref)
}

// Spawn starts a worker session asynchronously (start() returns at once; the
// outcome arrives later as a trigger — the async ReAct pattern).
// model and effort are launch choices for this worker; "" falls back to the
// default worker settings when kind is the default kind, else the agent's own.
// resumeFrom is what `spawn --resume` carries over from a stopped worker:
// where it ran and the conversation to open again. A run ID carries on exactly
// that run's conversation, or once a newer run took its name, the one it left
// (same kind, machine and session); it never falls back to another by name.
// A kept worker with no session resumes only its own archive (findEndedForWorker).
func (sp *Super) resumeFrom(ref string) (*Worker, error) {
	m := workerIDRe.FindStringSubmatch(ref)
	sp.mu.Lock()
	w, former := sp.st.Workers[ref], false
	if m != nil {
		if w = sp.workerByIDLocked("w_" + m[1]); w == nil {
			w, former = sp.formerRunLocked("w_"+m[1]), true
		}
	}
	if w != nil && (former || w.Ended) {
		if o := sp.liveRunOfSessionLocked(w); o != nil {
			w = o // continued by a live run since
		}
	}
	if w != nil {
		w = cloneWorker(w)
	}
	srv := sp.s
	sp.mu.Unlock()
	switch {
	case w != nil && w.Hibernating:
		return nil, fmt.Errorf("%s is hibernating; retry in a moment", ref)
	case w != nil && !w.Ended:
		return nil, &workerOnlineError{asked: ref, ref: workerCmdRef(w)}
	case m != nil && (w == nil || w.Session == ""):
		return nil, fmt.Errorf("%s left no conversation to resume; spawn a fresh worker", ref)
	case former:
		if e := srv.findEndedForWorker(w); e != nil {
			return e.resumeTemplate(), nil
		}
		return w, nil
	case m != nil, w != nil && w.Session != "":
		return w, nil
	}
	var e *Ended
	if w != nil {
		e = srv.findEndedForWorker(w)
	} else {
		e = srv.findEndedByName(ref) // a worker no longer kept: its name is all there is
	}
	if e != nil {
		res := e.resumeTemplate()
		if w != nil {
			if res.Label == "" {
				res.Label = w.Label
			}
			if res.Model == "" && res.Effort == "" {
				res.Model, res.Effort = w.Model, w.Effort
				res.Run = w.Run
			}
			if res.Thread == "" {
				res.Thread = w.Thread
			}
			if res.CreatedBy == "" {
				res.CreatedBy = w.CreatedBy
			}
		}
		return res, nil
	}
	if w != nil {
		return nil, fmt.Errorf("%s left no conversation to resume; spawn a fresh worker", ref)
	}
	return nil, fmt.Errorf("no worker named %s", ref)
}

// liveRunOfSessionLocked is the live run on w's session, if any: two agents
// must not share one.
func (sp *Super) liveRunOfSessionLocked(w *Worker) *Worker {
	for _, o := range sp.st.Workers {
		if o != nil && !o.Ended && w.Session != "" && workerNativeKey(o) == workerNativeKey(w) {
			return o
		}
	}
	return nil
}

func (e *Ended) resumeTemplate() *Worker {
	return &Worker{Name: e.Name, Label: e.Label, Kind: e.Kind, Machine: e.Machine, Cwd: e.Cwd, Model: e.Model,
		Effort: e.Effort, Thread: e.Thread, CreatedBy: e.CreatedBy, Session: e.Session, Ended: true}
}

func (sp *Super) Spawn(kind, cwd, task, thread, name, label, by, machine, model, effort string, subscribe bool, resume string, origin ...string) (*Worker, <-chan error, error) {
	var explicitOrigin string
	if len(origin) > 0 {
		explicitOrigin = strings.TrimSpace(origin[0])
	}
	return sp.SpawnWithTopic(kind, cwd, task, thread, name, label, by, machine, model, effort, subscribe, resume, explicitOrigin, "")
}

type spawnOpts struct {
	oneShot bool
	// revives is the ended run a message brings back: it keeps that run's
	// origin and topic, and fails once the name has another run.
	revives workerRef
}

var errWorkerChanged = errors.New("worker changed, retry send")

// spawnNameTakenLocked says why name cannot start a run now, if so.
func (sp *Super) spawnNameTakenLocked(name string, opts spawnOpts) error {
	if opts.revives.generation != 0 && sp.workerForRefLocked(opts.revives) == nil {
		return errWorkerChanged
	}
	if w := sp.st.Workers[name]; w != nil && (!w.Ended || w.Hibernating) {
		return fmt.Errorf("worker %s already exists", name)
	}
	return nil
}

func (sp *Super) SpawnWithTopic(kind, cwd, task, thread, name, label, by, machine, model, effort string, subscribe bool, resume, explicitOrigin, explicitTopic string) (*Worker, <-chan error, error) {
	return sp.spawnWithOptions(kind, cwd, task, thread, name, label, by, machine, model, effort, subscribe, resume, explicitOrigin, explicitTopic, spawnOpts{})
}

const machineAuto = "auto" // spawn --machine auto: pickMachine's choice

// workingByMachineLocked counts the workers at work on each machine, by ID.
func (sp *Super) workingByMachineLocked() map[string]int {
	out := map[string]int{}
	for _, w := range sp.st.Workers {
		if isActiveWorkingWorker(w) && !sp.isQuarantinedWorkerLocked(w) {
			out[workerMachineID(w)]++
		}
	}
	return out
}

// machineHasAgentLocked reports whether m can run the built-in agent canon,
// installed (have: what it has, nil when not known) or through an override.
func (sp *Super) machineHasAgentLocked(m *Machine, canon string) (have []string, ok bool) {
	have = m.Agents
	if m.Local {
		have = localAgents(sp.s.home, false)
	}
	if have == nil || slices.Contains(have, canon) {
		return have, true
	}
	if isBridgeKind(canon) {
		return have, false
	}
	ov := strings.TrimSpace(sp.st.Settings.EngineOverrides[canon].Command)
	if !m.Local {
		return have, ov != ""
	}
	if ov != "" && resolvePluginCommand(ov, sp.s.home) != "" {
		return have, true
	}
	fp := sp.s.localBuiltinOverridePlugin(canon)
	return have, fp != nil && resolvePluginCommand(fp.Command, sp.s.home) != ""
}

// pickMachine is the least loaded connected machine that has kind and isn't
// short of memory, by its workers at work and load per CPU; one that says
// neither counts as a single busy CPU. It holds a place there, so spawns at
// once spread out, until releaseLocked.
func (sp *Super) pickMachine(kind string) (id string, releaseLocked func(), err error) {
	machines, statuses := sp.s.herdr.Machines(), sp.machineStatuses()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	kind = orStr(kind, sp.st.Settings.WorkerKind)
	working := sp.workingByMachineLocked()
	best := math.Inf(1)
	var skipped []string
	for _, m := range machines {
		if !m.Local && !m.Online {
			continue
		}
		name, st := orStr(m.ID, "hub"), statuses[m.ID]
		canon, has := kinds[kind], false
		if canon != "" {
			_, has = sp.machineHasAgentLocked(&m, canon)
		} else {
			has = slices.Contains(m.PluginAgents, strings.ToLower(strings.TrimSpace(kind)))
		}
		switch {
		case !has:
			skipped = append(skipped, name+" has no "+kind)
			continue
		case st.critical:
			skipped = append(skipped, name+" is short of memory")
			continue
		}
		load, cpus := 1.0, 1
		if st.CPUs > 0 && st.Load1Known {
			load, cpus = st.Load1, st.CPUs
		}
		if score := (float64(working[m.ID]+sp.autoSpawning[m.ID]) + load) / float64(cpus); score < best {
			best, id = score, m.ID
		}
	}
	if math.IsInf(best, 1) {
		return "", nil, fmt.Errorf("no computer for --machine auto: %s", strings.Join(skipped, "; "))
	}
	if sp.autoSpawning == nil {
		sp.autoSpawning = map[string]int{}
	}
	sp.autoSpawning[id]++
	held := true
	return id, func() {
		if !held {
			return
		}
		held = false
		if sp.autoSpawning[id]--; sp.autoSpawning[id] <= 0 {
			delete(sp.autoSpawning, id)
		}
	}, nil
}

// defaultWorkerCwd is the default worker directory cwd as it goes on another
// computer than the one it was set for, whose home is one of homes: the same
// place under that home, or "" (home itself) when it is outside.
func defaultWorkerCwd(cwd string, homes ...string) string {
	if cwd = strings.TrimSpace(cwd); cwd == "" {
		return ""
	}
	for _, home := range homes {
		if rel, err := filepath.Rel(home, expandIn(home, cwd)); home != "" && err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
			return path.Join("~", rel)
		}
	}
	return ""
}

func (sp *Super) spawnWithOptions(kind, cwd, task, thread, name, label, by, machine, model, effort string, subscribe bool, resume, explicitOrigin, explicitTopic string, opts spawnOpts) (*Worker, <-chan error, error) {
	by = normalizeWorkerCreatedBy(by)
	if by == "" {
		by = routerName
	}
	m, err := sp.s.herdr.machine(machine)
	placedLocked := func() {}
	if err != nil && machine == machineAuto {
		id, releaseLocked, perr := sp.pickMachine(kind)
		if perr != nil {
			return nil, nil, perr
		}
		placedLocked = releaseLocked
		defer func() {
			sp.mu.Lock()
			releaseLocked()
			sp.mu.Unlock()
		}()
		machine = id
		m, err = sp.s.herdr.machine(id)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("machine %q is not connected", machine)
	}
	if memErr := sp.checkMachineMemoryForSpawn(m); memErr != nil {
		return nil, nil, memErr
	}
	sp.mu.Lock()
	if kind == "" {
		kind = sp.st.Settings.WorkerKind
	}
	canon, isBuiltin := kinds[kind]
	var localPlugin *AgentPluginSpec
	var remotePlugin *AgentPluginView
	if !isBuiltin {
		norm := strings.ToLower(strings.TrimSpace(kind))
		if m.Local {
			localPlugin = sp.s.localStandalonePlugin(norm)
			if localPlugin == nil {
				sp.mu.Unlock()
				return nil, nil, fmt.Errorf("unknown kind %q (claude, codex, antigravity, doubao, cursor, pi, omp, or a local plugin id)", kind)
			}
			if resolvePluginCommand(localPlugin.Command, sp.s.home) == "" {
				sp.mu.Unlock()
				return nil, nil, fmt.Errorf("%s has no %s installed (command %q not found)", m.Name, localPlugin.Label, localPlugin.Command)
			}
			canon = localPlugin.ID
			kind = localPlugin.ID
		} else {
			sp.mu.Unlock()
			rlist, rerr := sp.s.remoteAgentPlugins(context.Background(), m.ID)
			sp.mu.Lock()
			if rerr == nil {
				for i := range rlist {
					if !rlist[i].BuiltinOverride && rlist[i].ID == norm {
						cp := rlist[i]
						remotePlugin = &cp
						break
					}
				}
			}
			if remotePlugin == nil {
				sp.mu.Unlock()
				return nil, nil, fmt.Errorf("unknown kind %q on %s (claude, codex, antigravity, doubao, cursor, pi, omp, or a registered plugin id)", kind, m.Name)
			}
			if !remotePlugin.Installed {
				sp.mu.Unlock()
				return nil, nil, fmt.Errorf("%s has no %s installed (command %q not found)", m.Name, remotePlugin.Label, remotePlugin.Command)
			}
			canon = remotePlugin.ID
			kind = remotePlugin.ID
		}
	} else {
		// Say so now, while the router can still pick another computer or kind.
		if have, ok := sp.machineHasAgentLocked(m, canon); !ok {
			sp.mu.Unlock()
			return nil, nil, fmt.Errorf("%s has no %s installed (it has: %s); pick another computer or kind", m.Name, kind, strings.Join(append(have, "none")[:max(len(have), 1)], ", "))
		}
	}
	if st := sp.st.Settings; cwd == "" && (m.ID == st.WorkerMachine || m.Local && st.WorkerMachine == machineAuto) {
		cwd = st.WorkerCwd
	} else if cwd == "" {
		homes := append([]string{sp.s.home}, sp.s.homeAliases()...)
		if dm, err := sp.s.herdr.machine(st.WorkerMachine); err == nil && !dm.Local {
			homes = []string{dm.Home}
		}
		cwd = defaultWorkerCwd(st.WorkerCwd, homes...)
	}
	if thread == "" {
		thread = mainThread
	}
	if name == "" {
		base := kind
		if base == "antigravity" {
			base = "agy"
		} else if base == "cursor-agent" {
			base = "cursor"
		} else if base == "oh-my-pi" {
			base = "omp"
		}
		for i := 1; ; i++ {
			n := fmt.Sprintf("%s-%d", base, i)
			if w := sp.st.Workers[n]; w == nil || (w.Ended && !w.Hibernating) {
				name = n
				break
			}
		}
	}
	name = strings.Trim(workerNameRe.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if !nameRe.MatchString(name) || isHubSystemName(name) {
		sp.mu.Unlock()
		return nil, nil, fmt.Errorf("invalid worker name %q", name)
	}
	if workerIDRe.MatchString(name) {
		sp.mu.Unlock()
		return nil, nil, fmt.Errorf("worker name %q reads as a worker ID; pick another name", name)
	}
	if err := sp.spawnNameTakenLocked(name, opts); err != nil {
		sp.mu.Unlock()
		return nil, nil, err
	}
	dir := expandIn(m.Home, cwd)
	var cwdFallbackNote string
	var cwdCreatedEmpty bool
	if m.Local {
		resolved, created, fbNote, derr := ensureWorkerDirLocal(dir, m.Home)
		if derr != nil {
			sp.mu.Unlock()
			return nil, nil, derr
		}
		if created {
			log.Printf("spawn: created missing worker cwd %s for %s", resolved, name)
		}
		dir = resolved
		cwdFallbackNote = fbNote
	} else {
		sp.mu.Unlock()
		rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
		resolved, created, fbNote, handled := sp.s.ensureRemoteDir(rctx, m.ID, dir)
		rcancel()
		sp.mu.Lock()
		if err := sp.spawnNameTakenLocked(name, opts); err != nil {
			sp.mu.Unlock()
			return nil, nil, err
		}
		if handled {
			if created {
				log.Printf("spawn: created missing worker cwd %s on %s for %s", resolved, m.Name, name)
				cwdCreatedEmpty = resolved != "~" && resolved != m.Home
			}
			dir = resolved
			cwdFallbackNote = fbNote
		}
	}
	explicitOrigin = strings.TrimSpace(explicitOrigin)
	var retiredKind, retiredMachine, retiredSession string
	var prevPane, prevWS, prevSess string
	var prevHist []string
	if prev := sp.st.Workers[name]; prev != nil {
		prevHist = appendUniqueWorkspace(prev.WorkspaceHistory, prev.WorkspaceID)
		// A workspace owned by a pending stop may already be closing.
		if sp.workerStopLocked(prev) == nil {
			if prev.Session != "" && prev.Session != resume {
				retiredKind, retiredMachine, retiredSession = prev.Kind, prev.Machine, prev.Session
			}
			prevPane, prevWS, prevSess = prev.PaneID, prev.WorkspaceID, prev.Session
		}
	}
	originEntry := sp.resolveSpawnOriginLocked(thread, name, by, resume, explicitOrigin)
	if explicitOrigin != "" {
		// A worker event can be an explicit --origin. Use its stored ID even
		// when a replacement has the same creation timestamp.
		originEntry = sp.workerSpawnOriginLocked(explicitOrigin, originEntry)
	}
	topicBy := by
	if old := sp.workerForRefLocked(opts.revives); old != nil {
		originEntry, explicitTopic = old.OriginEntry, old.Topic
		topicBy = old.Name // it carries on: the topic of the turn at hand is not its own
	}
	topic := sp.resolveSpawnTopicLocked(thread, name, topicBy, resume, explicitOrigin, originEntry, explicitTopic)
	w := &Worker{Name: name, Label: cleanWorkerLabel(label), Kind: kind, Model: model, Effort: effort, Machine: m.ID, Cwd: dir, Task: task, Thread: thread, WorkspaceHistory: prevHist, CreatedBy: by, CreatedAt: sp.now(), Status: workerStatusStarting, OneShot: opts.oneShot, OriginEntry: originEntry, Topic: topic, Session: resume, cwdFallbackNote: cwdFallbackNote, cwdCreatedEmpty: cwdCreatedEmpty}
	if o := sp.liveRunOfSessionLocked(w); o != nil {
		sp.mu.Unlock()
		return nil, nil, fmt.Errorf("that conversation is still running as %s: `send` it instead", workerCmdRef(o))
	}
	if topic != "" && originEntry != "" {
		sp.bindEntryTopicLocked(originEntry, topic)
	}
	if normalizeThreadID(thread) == mainThread {
		reviveRoot := originEntry
		if topic != "" && reviveRoot != "" {
			if orig := sp.findEntryLocked(reviveRoot); orig != nil && topicsConflict(sp.entryExplicitTopicLocked(orig), topic) {
				reviveRoot = ""
			}
		}
		sp.reviveClosedTopicLocked(topic, reviveRoot, "", true)
	}
	spawnRef := sp.installWorkerGenerationLocked(w)
	placedLocked() // from here on the worker itself counts
	slotCanon := canonicalEngineKind(kind)
	var slotWaiter *engineSlotWaiter
	if slotLimit := sp.engineMaxConcurrentLocked(slotCanon); slotLimit > 0 {
		if len(sp.engineSlotWaiters[slotCanon]) > 0 || sp.activeEngineWorkersLocked(slotCanon, name) >= slotLimit {
			slotWaiter = sp.enqueueEngineSlotWaiterLocked(w, spawnRef, slotCanon, slotLimit)
		}
	}
	if explicitOrigin == "" && (by == "" || isRouterCreatedBy(by)) {
		if trig := sp.uniqueRunningTimerTurnTriggerLocked(); trig != nil {
			sp.markTimerRunDispatchedLocked(trig, name, cleanIntentSummary(task), sp.now())
		}
	}
	if subscribe {
		th := sp.threadLocked(thread)
		if !contains(th.Subscribers, name) {
			th.Subscribers = append(th.Subscribers, name)
		}
	}
	where := ""
	if !m.Local {
		where = " @ " + m.Name
	}
	verb := "派出"
	if resume != "" {
		verb = "续上"
	}
	sp.addEntryLocked("event", thread, fmt.Sprintf("%s %s（%s%s）：%s", verb, name, kind, where, clip(cleanIntentSummary(task), 120)), name, "spawn")
	if cwdFallbackNote != "" {
		log.Printf("spawn: %s: %s", name, cwdFallbackNote)
		sp.addEntryLocked("event", thread, name+"："+cwdFallbackNote, name, "info")
	}
	spDir := sp.dir
	sp.mu.Unlock()
	if topic != "" && spDir != "" {
		sp.writeMessages()
	}
	sp.forgetWorkerTranscripts(name)
	if retiredSession != "" && retiredMachine == "" && sp.s != nil {
		sp.s.excludeSession(retiredKind, retiredSession)
	}
	if resume != "" && sp.s != nil {
		sp.s.forgetSession(canon, m.ID, resume)
		if m.Local {
			sp.s.unexcludeSession(canon, resume)
		}
	}

	// w.Model/w.Effort keep what was asked for; w.Run is what it runs with.
	sp.mu.Lock()
	launch := spawnLaunch(sp.st.Settings, kind, canon, localPlugin, remotePlugin, model, effort)
	w.Run = &[2]string{launch.model, launch.effort}
	sp.mu.Unlock()

	// started answers whoever is still waiting on the spawn (superSpawn waits
	// a few seconds): a failure it hears it can say at once, as the spawn's
	// own error, instead of as an event after it already said "started".
	started := make(chan error)
	tell := func(err error) bool {
		select {
		case started <- err:
			return true
		default:
			return false
		}
	}
	spawnBaseCtx, spawnCancel := context.WithCancel(context.Background())
	sp.mu.Lock()
	if sp.spawningWorkerLocked(spawnRef) != nil {
		sp.registerWorkerSpawnLocked(spawnRef, spawnCancel)
	} else {
		if slotWaiter != nil {
			sp.removeEngineSlotWaiterLocked(slotWaiter)
		}
		spawnCancel()
	}
	sp.mu.Unlock()
	go func() {
		defer func() {
			spawnCancel()
			sp.mu.Lock()
			if slotWaiter != nil {
				sp.removeEngineSlotWaiterLocked(slotWaiter)
			}
			sp.clearWorkerSpawnLocked(name, spawnRef.generation)
			sp.notifyEngineSlotLocked()
			sp.mu.Unlock()
		}()
		if spawnBaseCtx.Err() != nil {
			tell(errors.New("worker stopped"))
			return
		}
		if slotWaiter != nil {
			if err := sp.waitForEngineSlot(spawnBaseCtx, slotWaiter); err != nil {
				tell(err)
				return
			}
			slotWaiter = nil
		}
		spawnCtx, launchCancel := context.WithTimeout(spawnBaseCtx, 2*time.Minute)
		defer launchCancel()
		if spawnCtx.Err() != nil {
			tell(errors.New("worker stopped"))
			return
		}
		// Its sid holds from its pane's start on: the session it resumes', else
		// one made for it, let go should it not start.
		id, idErr := sp.s.reserveLaunch(newSessionKey(kind, resume, m.ID), name)
		if idErr != nil {
			log.Printf("spawn %s: reserve session: %v", name, idErr)
		}
		id.worker = spawnRef.generation
		defer id.settle()
		var createdMu sync.Mutex
		var createdPane, createdWS string
		ctx := withWorkspaceCreatedCallback(spawnCtx, func(pID, wID string) {
			createdMu.Lock()
			if pID != "" {
				createdPane = pID
			}
			if wID != "" {
				createdWS = wID
			}
			createdMu.Unlock()

			sp.mu.Lock()
			w := sp.waitForSpawningWorkerLocked(spawnRef)
			stoppedOrGone := w == nil
			if !stoppedOrGone {
				sp.bindWorkerLocked(w, pID, wID, "")
				sp.changedLocked()
			}
			hasDB := sp.db != nil
			sp.mu.Unlock()

			if stoppedOrGone {
				if wID != "" && wID != prevWS && sp.s != nil && sp.s.herdr != nil {
					closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
					_ = sp.s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": wID}, nil)
					closeCancel()
				}
				if pID != "" && pID != prevPane && sp.s != nil && sp.s.herdr != nil {
					sp.s.herdr.ForgetPane(pID)
				}
				return
			}
			id.attach(pID)
			if hasDB {
				sp.flush()
			}
		})
		bin := sp.bin
		if !m.Local && m.Bin != "" {
			bin = m.Bin
		} else if !m.Local {
			bin = "calico"
		}
		var pane, ws string
		var rebound bool
		var err error
		initialPrompt := ""
		if resume == "" {
			initialPrompt = task
		}
		anchor := startAgentAnchor{
			paneID:    prevPane,
			wsID:      prevWS,
			sessionID: firstNonEmpty(resume, prevSess),
			resume:    resume != "",
		}
		launchIn := func(launchDir string) (string, string, bool, error) {
			return sp.startWorkerAgent(ctx, m.ID, launch, localPlugin, remotePlugin, name, launchDir, resume, bin, initialPrompt, anchor)
		}
		pane, ws, rebound, err = launchIn(dir)
		createdMu.Lock()
		if pane == "" {
			pane = createdPane
		}
		if ws == "" {
			ws = createdWS
		}
		createdMu.Unlock()
		if err != nil && !m.Local && isMissingDirErr(err) && m.Home != "" && dir != m.Home {
			if ws != "" && ws != prevWS && sp.s != nil && sp.s.herdr != nil {
				closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = sp.s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": ws}, nil)
				closeCancel()
				if pane != "" && pane != prevPane {
					sp.s.herdr.ForgetPane(pane)
				}
			}
			createdMu.Lock()
			createdPane, createdWS = "", ""
			createdMu.Unlock()
			origDir := dir
			dir = m.Home
			pane, ws, rebound, err = launchIn(dir)
			createdMu.Lock()
			if pane == "" {
				pane = createdPane
			}
			if ws == "" {
				ws = createdWS
			}
			createdMu.Unlock()
			var retryHE *HerdrError
			if err == nil || (errors.As(err, &retryHE) && retryHE.Code == "agent_not_ready") {
				fbNote := fmt.Sprintf("目录 %s 在 %s 上不存在，已自动回退到家目录 %s", origDir, m.Name, dir)
				log.Printf("spawn: %s: %s", name, fbNote)
				sp.mu.Lock()
				if w := sp.spawningWorkerLocked(spawnRef); w != nil {
					w.Cwd = dir
					w.cwdFallbackNote = fbNote
				}
				sp.addEntryLocked("event", thread, name+"："+fbNote, name, "info")
				sp.mu.Unlock()
			}
		}
		var he *HerdrError
		var authErr *CLIAuthRequiredError
		var quotaErr *WorkerQuotaExhaustedError
		blocked := err != nil && errors.As(err, &he) && he.Code == "agent_not_ready"
		if blocked && pane != "" && sp.s != nil && sp.s.herdr != nil {
			sp.mu.Lock()
			var obs workerObservation
			var wSnap *Worker
			if w := sp.spawningWorkerLocked(spawnRef); w != nil {
				obs = sp.observeWorkerLocked(w)
				cp := Worker{Name: w.Name, Task: w.Task}
				wSnap = &cp
			}
			sp.mu.Unlock()
			authOpts := sp.workerAuthDetectOptions(wSnap)
			rctx, rcancel := context.WithTimeout(context.Background(), 3*time.Second)
			rr, rerr := sp.s.herdr.Read(rctx, pane, "detection", "text", 0)
			rcancel()
			if rerr == nil {
				switch wall, res := sp.evaluateWorkerAuthWall(obs, pane, rr.Text, sp.now()); res {
				case workerAuthConfirmed:
					err = &CLIAuthRequiredError{Kind: canon, Reason: wall.Reason, Rule: wall.Rule, Waiting: wall.Waiting}
					blocked = false
				default:
					if qMsg, qReset, qOK := detectWorkerStartupQuotaScreen(rr.Text, authOpts); qOK {
						err = &WorkerQuotaExhaustedError{Kind: canon, Reason: qMsg, ResetHint: qReset, Phase: "init"}
						blocked = false
					}
				}
			}
		}
		isCLIAuthErr := errors.As(err, &authErr)
		isQuotaErr := errors.As(err, &quotaErr)

		// Re-check worker state before tearing down the workspace: if the
		// startup watchdog already escalated a live dialog to "blocked" and
		// cancelled spawnCtx, keep the workspace open and proceed to brief queuing.
		sp.mu.Lock()
		curPre := sp.spawningWorkerLocked(spawnRef)
		alreadyBlocked := curPre != nil && curPre.Status == workerStatusBlocked
		alreadyStoppedOrEnded := curPre == nil
		if alreadyBlocked && err != nil && !isCLIAuthErr && !isQuotaErr {
			blocked = true
		}
		sp.mu.Unlock()

		if pane != "" && (err == nil || blocked) {
			sp.s.herdr.RememberRun(pane, launch.model, launch.effort)
		}
		closedFailedWS := false
		if err != nil && !blocked && !alreadyStoppedOrEnded && ws != "" && ws != prevWS && sp.s != nil && sp.s.herdr != nil {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
			cerr := sp.s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": ws}, nil)
			closeCancel()
			if cerr == nil || isHerdrNotFoundErr(cerr) {
				closedFailedWS = true
				if pane != "" && pane != prevPane {
					sp.s.herdr.ForgetPane(pane)
				}
			} else {
				log.Printf("spawn %s: cleanup failed workspace %s: %v", name, ws, cerr)
			}
		}
		sp.mu.Lock()
		w := sp.waitForSpawningWorkerLocked(spawnRef)
		if w == nil {
			cur := sp.st.Workers[name]
			stopped := cur != nil && cur.generation == spawnRef.generation && cur.Stopped
			sp.mu.Unlock()
			if ws != "" && ws != prevWS && !closedFailedWS && (!rebound || stopped) && sp.s != nil && sp.s.herdr != nil {
				closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = sp.s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": ws}, nil)
				closeCancel()
				if pane != "" && pane != prevPane {
					sp.s.herdr.ForgetPane(pane)
				}
			}
			tell(errors.New("worker stopped"))
			return
		}
		if err != nil && !blocked {
			// Preserve the prior pane/workspace anchor when a spawn/resume fails
			// so a follow-up stop or resume never loses track of the original pane.
			// If cleanup failed to close the new workspace, retain its pane/ws so
			// follow-up stop/GC can still clean it up; if cleanup succeeded, clear
			// the early-bound IDs so we don't keep pointers to a closed workspace.
			failedPane, failedWS, history := pane, ws, w.WorkspaceHistory
			if prevPane != "" || prevWS != "" {
				failedPane, failedWS = prevPane, prevWS
				if ws != "" && ws != prevWS {
					if closedFailedWS {
						history = remove(history, ws)
					} else {
						history = appendUniqueWorkspace(history, ws)
					}
				}
			} else if !closedFailedWS {
				history = appendUniqueWorkspace(history, ws)
			} else {
				failedPane, failedWS = "", ""
				if ws != "" {
					history = remove(history, ws)
				}
			}
			errText := err.Error()
			transition := workerTransitionSpawnFailed
			if isCLIAuthErr {
				errText = formatWorkerCLIAuthError(canon)
			} else if isQuotaErr {
				transition = workerTransitionHardQuota
				errText = fmt.Sprintf("额度已耗尽（初始化期）：%s", clip(quotaErr.Reason, 200))
			}
			now := sp.now()
			if !sp.endWorkerLocked(w, transition, failedPane, failedWS, history, errText, now) {
				sp.mu.Unlock()
				tell(errors.New("worker state changed during spawn"))
				return
			}
			if !tell(err) {
				if isQuotaErr {
					sp.ingestLocked("worker", w.Thread, w.Name, formatWorkerHardQuotaTrigger(name, canon, quotaErr.Reason), "", "", w.Name,
						workerQuotaTriggerMeta(w, canon, errText, quotaErr.ResetHint, orStr(quotaErr.Phase, "init")))
				} else {
					trigBody := fmt.Sprintf("worker %s failed to start: %v", name, err)
					if isCLIAuthErr {
						trigBody = formatWorkerCLIAuthTrigger(name, canon, firstNonEmpty(authErr.Rule, authErr.Reason))
					}
					sp.ingestWorkerTriggerLocked(w, workerTriggerStartFailure, trigBody, "启动失败："+errText)
				}
			}
			sp.changedLocked()
			sp.mu.Unlock()
			if isQuotaErr && sp.s != nil {
				sp.s.onWorkerSettledQuota(canon)
			}
			return
		}
		session := ""
		if rebound {
			if w.Session == "" {
				session = prevSess
			}
			log.Printf("spawn %s: re-bound existing live pane %s (ws %s) on agent_name_taken", name, pane, ws)
		}
		sp.bindWorkerLocked(w, pane, ws, session)
		now := sp.now()
		if rebound {
			if sp.noAgent == nil {
				sp.noAgent = map[string]time.Time{}
			}
			sp.noAgent[w.Name] = now
		}
		if sp.workerReadyAt == nil {
			sp.workerReadyAt = map[string]time.Time{}
		}
		sp.initWorkerRetryMapsLocked()
		sp.workerReadyAt[w.Name] = now
		delete(sp.workerMissed, w.Name)
		delete(sp.workerPendingAck, w.Name)
		if resume != "" {
			// Mark resumed baseline before unlocking so startup working->idle
			// jitter cannot settle and replay a prior turn's final reply.
			ref := sp.workerRefLocked(w)
			cp := *cloneWorker(w)
			sp.mu.Unlock()
			resumeBase := sp.captureLocalWorkerBaseline(ctx, &cp)
			resumeBase.resumed = true
			sp.mu.Lock()
			if sp.activeWorkerForRefLocked(ref) == nil {
				sp.mu.Unlock()
				tell(errors.New("worker stopped"))
				return
			}
			sp.initWorkerRetryMapsLocked()
			sp.workerBaseline[w.Name] = resumeBase
		} else {
			delete(sp.workerBaseline, w.Name)
		}
		status, reason := workerStatusIdle, workerTransitionSpawnReady
		if blocked {
			status, reason = workerStatusBlocked, workerTransitionSpawnBlocked
		}
		if !sp.transitionWorkerLiveLocked(w, status, reason, "", now) {
			sp.mu.Unlock()
			tell(errors.New("worker state changed during spawn"))
			return
		}
		// Queue the task brief under sp.mu before signalling started so a fast
		// stopWorker or respawn cannot race ahead and leave an orphan queued
		// brief (or inject this generation's brief into a successor). The brief
		// is delivered like any other trigger, so it waits politely if the
		// worker is stuck on a startup dialog.
		sp.ingestLocked("system", thread, routerName, workerBrief(bin, w), "", name, name, workerTriggerMeta(w, workerTriggerBrief, w.Task))
		ref := sp.workerRefLocked(w)
		sp.changedLocked()
		sp.mu.Unlock()
		id.keep(pane)
		close(started) // heard as nil, also by one that starts to listen only now
		if sp.s != nil {
			sp.s.notifyQuotaWorkerUsage()
			// Stale same-topic error workers are cleaned up only after the spawn
			// has been acknowledged and its brief delivered, and off the spawn
			// path entirely, so stopping stale panes never delays `calico spawn`
			// returning. Use a fresh context: this goroutine's 2-minute spawn ctx
			// is cancelled as soon as it returns.
			go func() {
				cctx, ccancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer ccancel()
				sp.s.cleanupSupersededErrorWorkers(cctx, ref)
			}()
		}
	}()
	return w, started, nil
}

// waitForSpawningWorkerLocked lets a launch commit after an unsuccessful Stop.
// The caller holds Super.mu and receives it back after the bounded stop attempt.
func (sp *Super) waitForSpawningWorkerLocked(ref workerRef) *Worker {
	for {
		w := sp.workerForGenerationLocked(ref)
		stop := sp.workerStopLocked(w)
		if stop == nil {
			return sp.spawningWorkerLocked(ref)
		}
		sp.mu.Unlock()
		<-stop.done
		sp.mu.Lock()
	}
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

var (
	intentFenceRe     = regexp.MustCompile("(?s)```.*?```")
	intentImgRe       = regexp.MustCompile(`\[image:[^\]]+\]|!\[[^\]\n]*\]\([^)\n]+\)`)
	intentMdLinkRe    = regexp.MustCompile(`\[([^\]\n]+)\]\([^)\n]+\)`)
	intentLeadMdRe    = regexp.MustCompile(`^\s*(?:[#>*•\-]+|\d+[.)])\s+`)
	intentHeadingRe   = regexp.MustCompile(`^\s*(?:#{1,6}\s+.*|\*\*[^*]{1,28}\*\*\s*[:：]?|【[^】]{1,18}】|\[[^\]]{1,18}\])$`)
	intentGoalOnlyRe  = regexp.MustCompile(`(?i)^(?:任务目标|核心目标|目标|任务说明|目的|需求|工作目标|Goal|Objective|Task)\s*[:：]?\s*$`)
	intentSecOnlyRe   = regexp.MustCompile(`(?i)^(?:背景|上下文|约束|注意|安全红线|交付物|要求|前置条件|验收标准|Context|Background|Constraints|Requirements|Deliverables)\s*[:：]?\s*$`)
	intentInlineGoalR = regexp.MustCompile(`(?i)^(?:任务目标|核心目标|目标|任务说明|目的|Goal|Objective)\s*[:：]\s*(.+)$`)
)

// cleanIntentSummary extracts the first meaningful human-readable intent line
// from a worker task brief, skipping Markdown heading shells like "### 目标"
// and bare section headers while promoting the line immediately following a
// goal heading.
func cleanIntentSummary(task string) string {
	raw := strings.TrimSpace(task)
	if raw == "" {
		return ""
	}
	if idx := strings.Index(raw, workerBriefFooterHeading); idx >= 0 {
		raw = strings.TrimSpace(raw[:idx])
	}
	raw = intentFenceRe.ReplaceAllString(raw, " ")
	raw = intentImgRe.ReplaceAllString(raw, " ")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return firstLine(task)
	}
	stripLine := func(line string) string {
		s := intentLeadMdRe.ReplaceAllString(line, "")
		s = intentMdLinkRe.ReplaceAllString(s, "$1")
		s = strings.NewReplacer("**", "", "__", "", "~~", "", "`", "").Replace(s)
		return strings.Join(strings.Fields(s), " ")
	}
	var goalCands, bodyCands []string
	expectGoalNext := false
	for _, rawLine := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		plain := stripLine(trimmed)
		if plain == "" {
			continue
		}
		if m := intentInlineGoalR.FindStringSubmatch(plain); len(m) > 1 && strings.TrimSpace(m[1]) != "" {
			goalCands = append(goalCands, strings.TrimSpace(m[1]))
			expectGoalNext = false
			continue
		}
		isMdHeading := strings.HasPrefix(trimmed, "#") && intentLeadMdRe.MatchString(trimmed)
		if intentGoalOnlyRe.MatchString(plain) {
			expectGoalNext = true
			continue
		}
		if intentSecOnlyRe.MatchString(plain) || (isMdHeading && len([]rune(plain)) <= 16) || intentHeadingRe.MatchString(trimmed) {
			expectGoalNext = false
			continue
		}
		if expectGoalNext {
			goalCands = append(goalCands, plain)
			expectGoalNext = false
		} else {
			bodyCands = append(bodyCands, plain)
		}
	}
	if len(goalCands) > 0 {
		return goalCands[0]
	}
	if len(bodyCands) > 0 {
		return bodyCands[0]
	}
	return firstLine(task)
}

// workerBriefDefaultScopeNote is the positive default delivery boundary appended
// inside the "Local collaboration notes" footer of every freshly spawned worker.
// Carrying this baseline at runtime keeps routine spawn briefs slim without
// conflicting with tasks that explicitly request push, deploy, external sends,
// or standalone summary files.
const workerBriefDefaultScopeNote = "- Default scope: local edits and local verification; perform git push, production deploys/restarts, external messages, or standalone summary files only when explicitly requested in the task above."

// workerBrief builds the first task prompt handed to a freshly spawned
// Worker. The task body leads; the closing notes are plain, neutral local CLI
// collaboration guidance (keeping the stable "Local collaboration notes" footer
// anchor without bracketed control headers or exfiltration-shaped wording).
func workerBrief(bin string, w *Worker) string {
	bin = orStr(strings.TrimSpace(bin), "calico")
	task := strings.TrimSpace(w.Task)
	var b strings.Builder
	b.WriteString(task)
	b.WriteString("\n\n")
	fmt.Fprintf(&b, "%s for worker %q (thread %s):\n", workerBriefFooterHeading, w.Name, w.Thread)
	b.WriteString(workerBriefDefaultScopeNote)
	b.WriteByte('\n')
	if canonicalSessionKind(w.Kind) == windowsCodexKind {
		// The backend shell is native Windows, not the Herdr/WSL shell.
		// The bridge exports the originating distro and Calico data directory.
		psQuote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }
		cmd := fmt.Sprintf(`wsl.exe --distribution $env:CALICO_WSL_DISTRO --exec env "CALICO_HOME=$env:CALICO_WSL_HOME" %s report --worker %s`, psQuote(bin), psQuote(workerCmdRef(w)))
		fmt.Fprintf(&b, "- Required when done or awaiting confirmation: from Windows PowerShell, if permitted, run `%s` followed by your quoted summary. Prefix blocked updates with BLOCKED:. If the environment or permission is unavailable, just reply in this chat; do not bypass approvals.\n", cmd)
		return b.String()
	}
	fmt.Fprintf(&b, "- Required when done or awaiting confirmation (including read-only findings/proposals): run `%s report` with a brief summary of your result.\n", bin)
	fmt.Fprintf(&b, "- If you are blocked on a user decision or missing access, note it via `%s report` prefixed with BLOCKED: and your suggested option.\n", bin)
	return b.String()
}

func (sp *Super) Report(name, text string) error {
	return sp.reportWorker(name, "", text)
}

func (sp *Super) reportWorker(name, pane, text string) error {
	return sp.reportWorkerWithOpts(name, pane, text, false)
}

func (sp *Super) reportWorkerWithOpts(name, pane, text string, done bool) error {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	w := sp.lookupWorkerLocked(name)
	if name == "" && pane != "" {
		for _, candidate := range sp.st.Workers {
			if candidate != nil && candidate.PaneID == pane && !candidate.Ended {
				w = candidate
				break
			}
		}
	}
	if w == nil {
		if name == "" {
			return errWorkerReportUnknownPane
		}
		return fmt.Errorf("unknown worker %s", name)
	}
	name = w.Name
	now := sp.now()
	if !sp.recordWorkerReportLocked(w, text, now) {
		return fmt.Errorf("worker %s changed before report", name)
	}
	tr := sp.ingestWorkerEventLocked(w, workerTriggerReport, fmt.Sprintf("report from %s:\n%s", name, text),
		text, name+" 回报："+clip(text, 160), "done")
	if isBlockedWorkerReport(text) {
		sp.cancelWorkerOneShotRetireLocked(w.Name)
	} else if done {
		if tr != nil {
			if tr.Meta == nil {
				tr.Meta = map[string]string{}
			}
			tr.Meta[triggerMetaReportDone] = "1"
		}
		sp.markWorkerReportDoneLocked(w, now)
		// Arm immediately only when the worker is already idle/done at explicit
		// `--done` report time; while still working, defer until workerSettled
		// confirms suppressSettled==true so closing replies >6s are not raced.
		if w.Status == workerStatusIdle || w.Status == workerStatusDone {
			sp.scheduleWorkerOneShotRetireLocked(w, now)
		}
	} else {
		sp.cancelWorkerOneShotRetireLocked(w.Name)
	}
	// When w.OneShot && !done, do not arm hibernation here: intermediate
	// progress reports may be followed by further work, while models that finish without `--done` still auto-hibernate
	// once workerSettled confirms the turn truly settled with no post-report work.
	return nil
}

var errWorkerReportUnknownPane = errors.New("could not tell which worker you are; pass --worker <name>")

// startWorkerAgent starts a worker's agent as launch plans it, on session if
// any, through its plugin's own launcher when it is one.
func (sp *Super) startWorkerAgent(ctx context.Context, machine string, launch agentLaunchPlan, local *AgentPluginSpec, remote *AgentPluginView, name, cwd, session, bin, prompt string, anchor startAgentAnchor) (paneID, wsID string, rebound bool, err error) {
	ctx = withoutAutoMemory(ctx)
	switch {
	case remote != nil && remote.Protocol == "acp":
		paneID, wsID, err = sp.s.startBridgeAgent(ctx, machine, launch.canon, name, cwd, name, launch.argv(session))
	case remote != nil && remote.Protocol == "tui":
		// The node expands model, effort and permissions for its own
		// plugin; the plan has no flags for it, so argv is just the resume args.
		args := launch.argv(session)
		if strings.EqualFold(strings.TrimSpace(remote.DetectAs), "codex") {
			args = withCodexNoUpdateCheck(args) // no update prompt on an unattended start
		}
		paneID, wsID, err = sp.s.launchRemoteNodeAgent(ctx, machine, launch.canon, name, cwd, name, args, launch.model, launch.effort, launch.bypass)
		if paneID != "" {
			sp.s.markCustomCommandPane(paneID)
		}
	case local != nil && local.Protocol == "tui":
		paneID, wsID, err = sp.s.startCustomCommandAgentWithPrompt(ctx, "", launch.canon, launch.tuiOverride(local), name, cwd, name, launch.argv(session), prompt)
	default:
		return sp.s.startAgentWithAnchor(ctx, machine, launch.canon, name, cwd, name, launch.nativeArgv(session, bin), prompt, anchor)
	}
	return paneID, wsID, false, err
}

// relaunchWorkerWithBypass losslessly relaunches an idle/done native CLI
// worker whose live process argv lost its bypass flag (for example after herdr
// restarts and restores a bare `agy --conversation <id>` pane). Requires a
// known sessionID so conversation history is never lost.
func (sp *Super) relaunchWorkerWithBypass(ctx context.Context, ref workerRef, canon, sessionID string) bool {
	_, ok := sp.relaunchWorkerLossless(ctx, ref, canon, sessionID, false)
	return ok
}

// relaunchWorkerLossless closes a worker's pane and relaunches it via
// resumeArgs(canon, sessionID) without losing conversation history. When
// network is true, it targets retrying workers for 2nd+ network-error retries.
func (sp *Super) relaunchWorkerLossless(ctx context.Context, ref workerRef, canon, sessionID string, network bool) (workerRef, bool) {
	name, oldPane := ref.name, ref.paneID
	sessionID = strings.TrimSpace(sessionID)
	reason := "bypass"
	if network {
		reason = "network-retry"
	}
	if sp == nil || sp.s == nil || sp.s.herdr == nil || name == "" || oldPane == "" || sessionID == "" ||
		(!network && !isNativeBypassCheckedKind(canon)) || len(resumeArgs(canon, sessionID)) == 0 {
		return ref, false
	}
	now := sp.now()
	sp.mu.Lock()
	w := sp.activeWorkerForRefLocked(ref)
	statusOK := w != nil && ((network && w.Status == workerStatusRetrying) ||
		(!network && (w.Status == workerStatusIdle || w.Status == workerStatusDone)))
	if !statusOK || sp.isQuarantinedWorkerLocked(w) {
		sp.mu.Unlock()
		return ref, false
	}
	if sp.bypassRelaunching[name] {
		sp.mu.Unlock()
		return ref, false
	}
	if !network {
		if sp.bypassRelaunchAt == nil {
			sp.bypassRelaunchAt = map[string]time.Time{}
		}
		if last := sp.bypassRelaunchAt[name]; !last.IsZero() && now.Sub(last) < 45*time.Second {
			sp.mu.Unlock()
			return ref, false
		}
		sp.bypassRelaunchAt[name] = now
		delete(sp.workerNeedsBypassRelaunch, name)
	}
	if sp.bypassRelaunching == nil {
		sp.bypassRelaunching = map[string]bool{}
	}
	sp.bypassRelaunching[name] = true
	obs := sp.observeWorkerLocked(w)
	wsID, cwd, machine := w.WorkspaceID, w.Cwd, workerMachineID(w)
	launch := selfHealLaunch(w, canon)
	askPerms := network && sp.st.Settings.AskPermissions
	kind, ran := w.Kind, w.Run != nil
	sp.mu.Unlock()
	bin := sp.binForTarget(name)

	defer func() {
		sp.mu.Lock()
		delete(sp.bypassRelaunching, name)
		sp.mu.Unlock()
	}()

	if err := sp.s.agentMissing(machine, canon); err != nil {
		log.Printf("worker %s %s relaunch skipped (kind=%s): %v", name, reason, canon, err)
		return ref, false
	}
	normCanon := strings.ToLower(strings.TrimSpace(canon))
	_, isBuiltin := kinds[normCanon]
	var localPlugin *AgentPluginSpec
	var remotePlugin *AgentPluginView
	if !isBuiltin && sp.s != nil {
		if machine == "" {
			localPlugin = sp.s.localStandalonePlugin(normCanon)
		} else {
			pctx, pcancel := context.WithTimeout(ctx, 5*time.Second)
			rlist, rerr := sp.s.remoteAgentPlugins(pctx, machine)
			pcancel()
			if rerr == nil {
				for i := range rlist {
					if !rlist[i].BuiltinOverride && rlist[i].ID == normCanon {
						cp := rlist[i]
						remotePlugin = &cp
						break
					}
				}
			}
			if remotePlugin == nil || !remotePlugin.Installed {
				log.Printf("worker %s %s relaunch skipped (kind=%s machine=%s): remote plugin unavailable (err=%v)", name, reason, canon, machine, rerr)
				return ref, false
			}
		}
	}
	if network { // as it was spawned, permission setting included
		sp.mu.Lock()
		st := sp.st.Settings
		if ran { // on the model and effort it has, not on defaults set since
			st.WorkerModel, st.WorkerEffort, st.EngineDefaultEfforts = "", "", nil
		}
		launch = spawnLaunch(st, kind, canon, localPlugin, remotePlugin, launch.model, launch.effort)
		sp.mu.Unlock()
	}
	if wsID == "" {
		var p Pane
		if sp.s.herdr.Call(ctx, "pane.get", map[string]any{"pane_id": oldPane}, &struct {
			Pane *Pane `json:"pane"`
		}{&p}) == nil && p.WorkspaceID != "" {
			wsID = p.WorkspaceID
		}
	}
	if !sp.workerObservationCurrent(obs) {
		return ref, false
	}
	if wsID != "" {
		closeCtx, closeCancel := context.WithTimeout(ctx, 8*time.Second)
		_ = sp.s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": wsID}, nil)
		closeCancel()
	}
	sp.s.herdr.ForgetPane(oldPane)
	if !sp.workerObservationCurrent(obs) {
		return ref, false
	}

	lctx, lcancel := context.WithTimeout(ctx, 90*time.Second)
	newPane, newWS, _, err := sp.startWorkerAgent(lctx, machine, launch, localPlugin, remotePlugin, name, cwd, sessionID, bin, "", startAgentAnchor{})
	lcancel()

	var he *HerdrError
	if err != nil && !(errors.As(err, &he) && he.Code == "agent_not_ready") {
		if newWS != "" {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = sp.s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": newWS}, nil)
			closeCancel()
		}
		if newPane != "" {
			sp.s.herdr.ForgetPane(newPane)
		}
		log.Printf("worker %s %s relaunch failed (kind=%s session=%s): %v", name, reason, canon, sessionID, err)
		if !network {
			sp.mu.Lock()
			if sp.observedWorkerLocked(obs) != nil {
				if sp.workerNeedsBypassRelaunch == nil {
					sp.workerNeedsBypassRelaunch = map[string]bool{}
				}
				sp.workerNeedsBypassRelaunch[name] = true
			}
			sp.mu.Unlock()
		}
		return ref, false
	}

	var newRef workerRef
	if newPane != "" {
		sp.s.herdr.RememberRun(newPane, launch.model, launch.effort)
	}
	sp.mu.Lock()
	if cur := sp.observedWorkerLocked(obs); cur != nil {
		cur.Run = &[2]string{launch.model, launch.effort}
		sp.bindWorkerLocked(cur, newPane, newWS, sessionID)
		if sp.workerReadyAt == nil {
			sp.workerReadyAt = map[string]time.Time{}
		}
		sp.workerReadyAt[name] = time.Now()
		delete(sp.workerMissed, name)
		sp.clearWorkerBlockedLocked(name)
		newRef = sp.workerRefLocked(cur)
		sp.changedLocked()
	} else {
		sp.mu.Unlock()
		if newWS != "" && newWS != wsID {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = sp.s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": newWS}, nil)
			cancel()
		}
		return ref, false
	}
	if sp.bypassVerified == nil {
		sp.bypassVerified = map[string]bool{}
	}
	delete(sp.bypassVerified, oldPane)
	delete(sp.bypassVerifiedPID, oldPane)
	delete(sp.bypassCheckedAt, oldPane)
	if !askPerms && newPane != "" {
		sp.bypassVerified[newPane] = true
		delete(sp.bypassVerifiedPID, newPane)
		if sp.bypassCheckedAt == nil {
			sp.bypassCheckedAt = map[string]time.Time{}
		}
		sp.bypassCheckedAt[newPane] = sp.now()
	}
	hasDB := sp.db != nil
	sp.mu.Unlock()
	if hasDB {
		sp.flush()
	}
	log.Printf("worker %s %s relaunch succeeded: kind=%s pane=%s->%s session=%s", name, reason, canon, oldPane, newPane, sessionID)
	return newRef, true
}

// workerLabels returns the display labels of active workers, keyed by pane_id
// and ASCII worker name, so GET /api/state can expose them without holding
// sp.mu across herdr RPCs.
func cleanEffortForView(raw string) string {
	e := strings.TrimSpace(raw)
	if strings.EqualFold(e, "default") {
		return ""
	}
	return e
}

func resolveWorkerEffectiveRun(w *Worker) (model, effort string, run *[2]string) {
	if w == nil {
		return "", "", nil
	}
	if w.Run != nil {
		model = strings.TrimSpace(w.Run[0])
		effort = cleanEffortForView(w.Run[1])
	}
	if model == "" {
		model = strings.TrimSpace(w.Model)
	}
	if effort == "" {
		effort = cleanEffortForView(w.Effort)
	}
	if w.Run != nil || model != "" || effort != "" {
		r := [2]string{model, effort}
		run = &r
	}
	return model, effort, run
}

type workerSessionRef struct {
	Kind    string
	Session string
}

type workerDirRecord struct {
	dir string
	at  time.Time
}

func (sp *Super) localWorkerCreatedAt(pane, local string) (time.Time, bool) {
	if sp == nil {
		return time.Time{}, false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return time.Time{}, false
	}
	for _, w := range sp.st.Workers {
		if w == nil || w.Ended || w.Machine != "" || w.PaneID == "" || w.CreatedAt.IsZero() {
			continue
		}
		wLocal, _ := split(w.PaneID)
		if w.PaneID == pane || wLocal == local {
			return w.CreatedAt, true
		}
	}
	return time.Time{}, false
}

func (sp *Super) knownWorkerPane(pane, local, machine string) (kind, status string, ok bool) {
	if sp == nil {
		return "", "", false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return "", "", false
	}
	for _, w := range sp.st.Workers {
		if w == nil || w.Ended || w.PaneID == "" {
			continue
		}
		wLocal, _ := split(w.PaneID)
		if w.PaneID != pane && !(machine == "" && w.Machine == "" && wLocal == local) {
			continue
		}
		k := strings.TrimSpace(w.Kind)
		if k == "" || strings.EqualFold(k, "shell") {
			continue
		}
		st := strings.TrimSpace(w.Status)
		if st == "" || st == "shell" {
			st = "starting"
		}
		return k, st, true
	}
	return "", "", false
}

func (sp *Super) localWorkerSessionForPane(pane, local, kind string) string {
	if sp == nil {
		return ""
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return ""
	}
	for _, w := range sp.st.Workers {
		if w == nil || w.Ended || w.Session == "" || w.Machine != "" || w.PaneID == "" {
			continue
		}
		wLocal, _ := split(w.PaneID)
		if (w.PaneID == pane || wLocal == local) && canonicalSessionKind(w.Kind) == kind {
			return w.Session
		}
	}
	return ""
}

func (sp *Super) localWorkerInitialTask(pane, local, wantName string) string {
	if sp == nil {
		return ""
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return ""
	}
	for _, w := range sp.st.Workers {
		if w == nil || w.Ended || w.Machine != "" || strings.TrimSpace(w.Task) == "" {
			continue
		}
		// Resumed workers keep an earlier conversation whose first user
		// message is unrelated to the follow-up task.
		if w.Session != "" {
			continue
		}
		wLocal, _ := split(w.PaneID)
		if (w.PaneID != "" && (w.PaneID == pane || wLocal == local)) || (wantName != "" && w.Name == wantName) {
			return w.Task
		}
	}
	return ""
}

func (sp *Super) appendLocalWorkerClaimedSessions(out map[string]bool, kind, excludePane, excludeLocal string) {
	if sp == nil || out == nil {
		return
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return
	}
	for _, w := range sp.st.Workers {
		if w == nil || w.Session == "" || w.Machine != "" {
			continue
		}
		if canonicalSessionKind(w.Kind) != kind {
			continue
		}
		if !w.Ended && w.PaneID != "" {
			wLocal, _ := split(w.PaneID)
			if w.PaneID == excludePane || wLocal == excludeLocal {
				continue
			}
		}
		out[w.Session] = true
	}
}

func (sp *Super) workerSessionsForMachine(machine string) []workerSessionRef {
	if sp == nil || machine == "" {
		return nil
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return nil
	}
	var out []workerSessionRef
	for _, w := range sp.st.Workers {
		if w != nil && w.Machine == machine && w.Session != "" {
			out = append(out, workerSessionRef{Kind: w.Kind, Session: w.Session})
		}
	}
	return out
}

func (sp *Super) activeWorkerPaneContexts(machine string) []nodePaneContext {
	if sp == nil || machine == "" {
		return nil
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return nil
	}
	var out []nodePaneContext
	for _, w := range sp.st.Workers {
		if w == nil || w.Ended || w.Machine != machine || w.PaneID == "" {
			continue
		}
		local, _ := split(w.PaneID)
		pc := nodePaneContext{
			PaneID:          local,
			Name:            w.Name,
			Kind:            canonicalSessionKind(w.Kind),
			Cwd:             w.Cwd,
			ExplicitSession: w.Session,
		}
		if w.Session == "" && strings.TrimSpace(w.Task) != "" {
			pc.Prompt = w.Task
		}
		out = append(out, pc)
	}
	return out
}

func (sp *Super) recentWorkerDirs(machine string) []workerDirRecord {
	if sp == nil {
		return nil
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return nil
	}
	var out []workerDirRecord
	for _, w := range sp.st.Workers {
		if w == nil || w.Machine != machine || strings.TrimSpace(w.Cwd) == "" {
			continue
		}
		at := w.CreatedAt
		if w.ReportAt.After(at) {
			at = w.ReportAt
		}
		out = append(out, workerDirRecord{dir: w.Cwd, at: at})
	}
	st := sp.st.Settings
	if st.WorkerMachine == machine && strings.TrimSpace(st.WorkerCwd) != "" {
		out = append(out, workerDirRecord{dir: st.WorkerCwd})
	}
	return out
}

// ownedWorkerSessions: each worker's machine and name, and the session each
// is on (calicoOwned).
func (sp *Super) ownedWorkerSessions() (names map[[2]string]bool, sessions map[sessionKey]bool) {
	names, sessions = map[[2]string]bool{}, map[sessionKey]bool{}
	if sp == nil {
		return names, sessions
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return names, sessions
	}
	for name, w := range sp.st.Workers {
		if w == nil {
			continue
		}
		names[[2]string{workerMachineID(w), name}] = true
		if w.Session != "" {
			sessions[workerNativeKey(w)] = true
		}
	}
	return names, sessions
}

func (sp *Super) storedWorkerLabel(name string) (string, bool) {
	rdb := sp.readDB()
	if rdb == nil || name == "" {
		return "", false
	}
	var wLabel string
	if err := rdb.QueryRow(`SELECT label FROM workers WHERE name=?`, name).Scan(&wLabel); err != nil {
		return "", false
	}
	return wLabel, true
}

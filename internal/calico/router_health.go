package calico

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
)

const (
	routerHealthActive = "active"
	routerHealthSlow   = "slow"
	routerHealthStuck  = "stuck"

	routerSlowSilencePct  = 30
	routerStuckSilencePct = 60
	// When no local child process is active, cap slow/stuck thresholds so
	// upstream silence surfaces at <=2m / <=5m without changing the conservative
	// automatic Esc interrupt threshold (StallMinutes).
	routerUpstreamSlowCap  = 2 * time.Minute
	routerUpstreamStuckCap = 5 * time.Minute
	// routerMinScreenSamples requires at least two progress samples before
	// escalating silence to slow/stuck, preventing false positives right
	// after a Hub restart or fresh turn start.
	routerMinScreenSamples = 2
)

var (
	errRouterNotLive      = errors.New("router is not currently running")
	errRouterNotWorking   = errors.New("router is not currently busy")
	errRouterNudgeBusy    = errors.New("router interrupt is already in progress")
	errRouterNudgeBlocked = errors.New("router cannot be interrupted during handover, dream, or update, or at a sign-in page")
)

type routerHealthSnap struct {
	TurnStartedAt  *time.Time
	LastProgressAt *time.Time
	StallMinutes   int
	Health         string
	Nudged         bool
}

func maxTime(a, b time.Time) time.Time {
	if a.IsZero() {
		return b
	}
	if b.IsZero() || !b.After(a) {
		return a
	}
	return b
}

func routerSilenceThresholds(stallMinutes int, localWork bool) (slowSilent, stuckSilent time.Duration) {
	if stallMinutes <= 0 {
		return 0, 0
	}
	stall := time.Duration(stallMinutes) * time.Minute
	slowSilent = stall * routerSlowSilencePct / 100
	stuckSilent = stall * routerStuckSilencePct / 100
	if !localWork {
		if slowSilent > routerUpstreamSlowCap {
			slowSilent = routerUpstreamSlowCap
		}
		if stuckSilent > routerUpstreamStuckCap {
			stuckSilent = routerUpstreamStuckCap
		}
	}
	return slowSilent, stuckSilent
}

// computeRouterHealth derives the discrete 3-tier health state ("active" | "slow" | "stuck")
// from the router's turn start time and watchRouter's progress heartbeat,
// assuming no local child process is active.
func computeRouterHealth(
	status string,
	alive, dreaming, handover, retrying, staleWorking, nudged, stallFlag bool,
	askedAt, workingSince, lastScreenAt, hubStartAt time.Time,
	screenSamples, stallMinutes int,
	now time.Time,
) routerHealthSnap {
	return computeRouterHealthWithLocalWork(
		status,
		alive, dreaming, handover, retrying, staleWorking, nudged, stallFlag,
		false,
		askedAt, workingSince, lastScreenAt, hubStartAt,
		screenSamples, stallMinutes,
		now,
	)
}

// computeRouterHealthWithLocalWork derives the discrete 3-tier health state
// ("active" | "slow" | "stuck"). When localWork is false and StallMinutes > 0,
// slow/stuck silence thresholds are capped at min(30% stall, 2m) and
// min(60% stall, 5m); when localWork is true, full 30%/60% thresholds apply.
func computeRouterHealthWithLocalWork(
	status string,
	alive, dreaming, handover, retrying, staleWorking, nudged, stallFlag, localWork bool,
	askedAt, workingSince, lastScreenAt, hubStartAt time.Time,
	screenSamples, stallMinutes int,
	now time.Time,
) routerHealthSnap {
	if stallMinutes < 0 {
		stallMinutes = 0
	}
	out := routerHealthSnap{StallMinutes: stallMinutes}
	if !alive || dreaming || handover || staleWorking {
		return out
	}
	if status != "working" && !retrying {
		return out
	}

	turnStart := askedAt
	if turnStart.IsZero() {
		turnStart = workingSince
	}
	if !turnStart.IsZero() {
		ts := turnStart
		out.TurnStartedAt = &ts
	}

	sampled := !lastScreenAt.IsZero() && screenSamples >= routerMinScreenSamples
	progressAt := lastScreenAt
	if progressAt.IsZero() {
		progressAt = maxTime(turnStart, hubStartAt)
	}
	if !progressAt.IsZero() {
		pa := progressAt
		out.LastProgressAt = &pa
	}

	silentBase := progressAt
	if !hubStartAt.IsZero() && (silentBase.IsZero() || silentBase.Before(hubStartAt)) {
		silentBase = hubStartAt
	}
	var silent time.Duration
	if !silentBase.IsZero() && now.After(silentBase) {
		silent = now.Sub(silentBase)
	}

	slowSilent, stuckSilent := routerSilenceThresholds(stallMinutes, localWork)

	out.Nudged = nudged
	switch {
	case stallFlag || (sampled && stuckSilent > 0 && silent >= stuckSilent) || (nudged && sampled && slowSilent > 0 && silent >= slowSilent):
		out.Health = routerHealthStuck
	case retrying || (sampled && slowSilent > 0 && silent >= slowSilent):
		out.Health = routerHealthSlow
	default:
		out.Health = routerHealthActive
	}
	return out
}

func (sp *Super) routerHealthLocked(routerAlive bool, routerStatus string, retrying bool, now time.Time) routerHealthSnap {
	if sp == nil || sp.st == nil {
		return routerHealthSnap{}
	}
	var m screenMark
	if sp.lastScreen != nil {
		m = sp.lastScreen[routerName]
	}
	hubStart := sp.hubStartAt
	if hubStart.IsZero() {
		hubStart = sp.gc.startedAt
	}
	return computeRouterHealthWithLocalWork(
		routerStatus,
		routerAlive,
		sp.dream != nil,
		sp.handover != nil,
		retrying,
		sp.routerStaleWorking,
		sp.routerNudged,
		m.flag,
		sp.routerLocalWork,
		sp.routerAskedAt,
		sp.routerWorkingSince,
		m.since,
		hubStart,
		sp.routerScreenSamples,
		sp.st.Settings.StallMinutes,
		now,
	)
}

// routerHealthDigest returns only the discrete router health enum ("", "active",
// "slow", "stuck") for stateBroadcaster's superLiveDigest so SSE pushes
// immediately on tier transitions with zero per-second churn.
func (sp *Super) routerHealthDigest(live map[string]liveAgent, now time.Time) string {
	if sp == nil {
		return ""
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return ""
	}
	lr, alive := live[routerName]
	status := "asleep"
	if alive {
		status = lr.Status
	} else if sp.routerLaunching {
		status = "starting"
	}
	if sp.dream != nil {
		status = "dreaming"
	}
	retrying := sp.routerRetrying && alive && sp.dream == nil && sp.handover == nil && (status == "idle" || status == "done")
	if retrying {
		status = "working"
	}
	return sp.routerHealthLocked(alive, status, retrying, now).Health
}

// NudgeRouter manually interrupts a live working router pane (or resumes a
// retrying turn after cancelling its backoff timer) and synchronously surfaces
// any herdr send/prompt error to the HTTP caller.
func (sp *Super) NudgeRouter(ctx context.Context) error {
	if sp == nil || sp.s == nil || sp.s.herdr == nil {
		return errRouterNotLive
	}
	live, _, ok := sp.routerTickSnapshot(ctx)
	if !ok {
		return errRouterNotLive
	}
	a, alive := live[routerName]
	if !alive || a.Pane == "" {
		return errRouterNotLive
	}

	sp.mu.Lock()
	if sp.hubUpdating || sp.handoverBusyLocked() || sp.dream != nil || sp.routerHeldLocked() {
		sp.mu.Unlock()
		return errRouterNudgeBlocked
	}
	if sp.routerNudgeInFlight != nil {
		sp.mu.Unlock()
		return errRouterNudgeBusy
	}
	if sp.routerStaleWorking {
		sp.mu.Unlock()
		return errRouterNotWorking
	}
	if a.Status != "working" && !sp.routerRetrying {
		sp.mu.Unlock()
		return errRouterNotWorking
	}
	if sp.routerRetrying {
		// Cancel any pending silent-retry timer so manual resume never double-prompts.
		sp.cancelRouterRetryLocked()
	}
	now := sp.now()
	mins := 0
	if m, has := sp.lastScreen[routerName]; has && !m.since.IsZero() && now.After(m.since) {
		mins = int(now.Sub(m.since).Minutes())
	} else if !sp.routerAskedAt.IsZero() && now.After(sp.routerAskedAt) {
		mins = int(now.Sub(sp.routerAskedAt).Minutes())
	}
	if mins < 1 {
		mins = 1
	}
	sendEsc := a.Status == "working"
	attempt := a
	sp.routerNudgeInFlight = &attempt
	sp.hubDeliveries++
	sp.changedLocked()
	sp.mu.Unlock()

	return sp.runRouterNudge(ctx, &attempt, mins, true, sendEsc)
}

// ---------------------------------------------------------------- lightweight per-topic busy timing

type topicBusyMap struct {
	byEntry  map[string]time.Time
	byTopic  map[string]time.Time
	byWorker map[string]time.Time
}

func putEarlierTime(m *map[string]time.Time, key string, at time.Time) {
	if key == "" {
		return
	}
	if *m == nil {
		*m = map[string]time.Time{}
	}
	if prev, ok := (*m)[key]; !ok || (!at.IsZero() && (prev.IsZero() || at.Before(prev))) {
		(*m)[key] = at
	}
}

func topicBusyFromProcessing(processing map[string]bool) topicBusyMap {
	if len(processing) == 0 {
		return topicBusyMap{}
	}
	out := topicBusyMap{byEntry: make(map[string]time.Time, len(processing))}
	for id, ok := range processing {
		if ok && id != "" {
			out.byEntry[id] = time.Time{}
		}
	}
	return out
}

// topicRouterBusy collects busy timestamps for active human chat entries plus
// explicitly-attributed worker/topic-timer triggers in the active turn, without
// leaking global unattributed triggers across topics.
func (m routerMessageView) topicRouterBusy(
	st *State,
	history messageHistory,
	router routerView,
	msgStates map[string]MsgStateView,
	retrying bool,
) topicBusyMap {
	var out topicBusyMap
	for eid, ms := range msgStates {
		if ms.State == "processing" && eid != "" {
			putEarlierTime(&out.byEntry, eid, ms.Since)
		}
	}

	routerActiveTurn := retrying || len(m.pendingAckIDs) > 0 || len(m.delivering) > 0 ||
		(!m.askedAt.IsZero() && router.Alive && !router.Dreaming && !router.Handover &&
			(router.Status == "working" || router.Status == "starting"))
	if !routerActiveTurn || st == nil {
		return out
	}

	seen := map[string]bool{}
	var activeIDs []string
	addID := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			activeIDs = append(activeIDs, id)
		}
	}
	for id := range m.delivering {
		addID(id)
	}
	for _, id := range m.pendingAckIDs {
		addID(id)
	}
	for _, id := range m.turnTriggers {
		addID(id)
	}

	hasTurnReplyFor := func(afterNum int64, tk, origID, wName string) bool {
		for i := len(st.Entries) - 1; i >= 0; i-- {
			e := st.Entries[i]
			if e == nil {
				continue
			}
			// Prefer the monotonic delivery watermark when available so a
			// mid-turn nudge refreshing m.askedAt never hides an earlier reply.
			if afterNum > 0 {
				if en := idNum(e.ID); en > 0 && en <= afterNum {
					break
				}
			} else if !m.askedAt.IsZero() && !e.At.IsZero() && e.At.Before(m.askedAt) {
				break
			}
			if !isCalicoChatReplyEntry(e) || normalizeThreadID(e.Thread) != mainThread {
				continue
			}
			if wName != "" && e.Re != nil && strings.TrimSpace(e.Re.Worker) == wName {
				return true
			}
			if origID != "" && e.Re != nil && strings.TrimSpace(e.Re.Entry) == origID {
				reWorker := strings.TrimSpace(e.Re.Worker)
				if (wName == "" || reWorker == "" || reWorker == wName) &&
					(tk == "" || !topicsConflict(history.topic(e), tk)) {
					return true
				}
			}
			if tk != "" && normalizeTopicKey(history.topic(e)) == tk {
				return true
			}
		}
		return false
	}

	for _, tid := range activeIDs {
		t := history.trigger(tid)
		if t == nil || t.Status == "ignored" || t.Source == "chat" || normalizeThreadID(t.Thread) != mainThread {
			continue
		}
		if !m.delivering[t.ID] && !deliveredToRouter(t) {
			continue
		}
		since := m.askedAt
		if since.IsZero() {
			since = t.At
		}
		var afterNum int64
		if m.deliverAfter != nil {
			afterNum = m.deliverAfter[t.ID]
		}

		switch {
		case t.Source == "worker" || (t.Source == "system" && t.From == "watchdog"):
			wName := firstNonEmpty(strings.TrimSpace(t.Ref), strings.TrimSpace(t.From))
			tp := cleanTopic(t.Topic)
			origID := ""
			if wName != "" && st.Workers != nil {
				if w := st.Workers[wName]; w != nil {
					origID = strings.TrimSpace(w.OriginEntry)
					if tp == "" {
						tp = cleanTopic(w.Topic)
					}
					if tp == "" && origID != "" {
						if orig := history.entry(origID); orig != nil {
							tp = cleanTopic(history.topic(orig))
						}
					}
				}
			}
			tk := normalizeTopicKey(tp)
			if (tk == "" && origID == "" && wName == "") || hasTurnReplyFor(afterNum, tk, origID, wName) {
				continue
			}
			if tk != "" {
				putEarlierTime(&out.byTopic, tk, since)
			} else if origID != "" {
				putEarlierTime(&out.byEntry, origID, since)
			} else if wName != "" {
				putEarlierTime(&out.byWorker, wName, since)
			}
		case t.Source == "timer":
			tk := normalizeTopicKey(cleanTopic(t.Topic))
			if tk == "" || hasTurnReplyFor(afterNum, tk, "", "") {
				continue
			}
			putEarlierTime(&out.byTopic, tk, since)
		}
	}
	return out
}

// routerThinkingTopics names what a chat turn works on, or queued chat waits
// in, by topic key and entry ID, a conversation's root among them. It is nil
// with neither and empty when they belong to no topic, so a topic's view can
// show the thinking indicator for its own turns only.
func routerThinkingTopics(st *State, history messageHistory, router routerView, msgStates map[string]MsgStateView, busy topicBusyMap, groups []SuperTopicView) *[]string {
	working := !router.Replied && router.TurnKind == "chat" && (router.Status == "working" || router.Status == "starting")
	if router.Dreaming || router.Handover || !working && !router.QueuedChat {
		return nil
	}
	names, entries := map[string]bool{}, map[string]bool{}
	for id, ms := range msgStates {
		if ms.Reason != "auth" && (ms.State == "processing" || router.QueuedChat && ms.State == "queued") {
			entries[id] = true
		}
	}
	if router.QueuedChat {
		for _, t := range st.Triggers {
			if t == nil || t.Status != "queued" || t.Source != "chat" || normalizeThreadID(t.Thread) != mainThread ||
				len(t.Targets) > 0 && !slices.Contains(t.Targets, routerName) {
				continue
			}
			if id := chatTriggerEntryID(t); id != "" {
				entries[id] = true
			} else {
				names[normalizeTopicKey(t.Topic)] = true
			}
		}
	}
	if working {
		for id := range busy.byEntry {
			entries[id] = true
		}
		for key := range busy.byTopic {
			names[key] = true
		}
	}
	for id := range entries {
		names[id] = true
		if e := history.entry(id); e != nil {
			names[normalizeTopicKey(history.topic(e))] = true
		}
	}
	for _, g := range groups {
		key := normalizeTopicKey(g.Topic)
		at := key != "" && names[key] || entries[g.RootID] || slices.ContainsFunc(g.EntryIDs, func(id string) bool { return entries[id] })
		if working && !at {
			for name, link := range g.WorkerLinks {
				_, busyWorker := busy.byWorker[name]
				at = at || link.Owns && busyWorker
			}
		}
		if at {
			names[key], names[g.RootID] = true, true
		}
	}
	delete(names, "")
	out := slices.AppendSeq([]string{}, maps.Keys(names))
	slices.Sort(out)
	return &out
}

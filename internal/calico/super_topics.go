package calico

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

func (sp *Super) entryOriginFromTriggerLocked(t *Trigger, depth int) string {
	if t == nil || depth > 4 {
		return ""
	}
	switch t.Source {
	case "chat":
		if eid := strings.TrimSpace(t.Ref); eid != "" {
			return eid
		}
		if eid := strings.TrimSpace(t.Entry); eid != "" {
			return eid
		}
		return ""
	case "worker":
		name := strings.TrimSpace(t.Ref)
		if name == "" {
			name = strings.TrimSpace(t.From)
		}
		if w := sp.workerForEventLocked(name, t.At); w != nil {
			return strings.TrimSpace(w.OriginEntry)
		}
		return ""
	default:
		return ""
	}
}

func (sp *Super) resolveSpawnOriginLocked(thread, name, by, resume, explicitOrigin string) string {
	explicitOrigin = strings.TrimSpace(explicitOrigin)
	var prevOrigin string
	if resume != "" {
		if old := sp.st.Workers[name]; old != nil && strings.TrimSpace(old.OriginEntry) != "" {
			prevOrigin = strings.TrimSpace(old.OriginEntry)
		} else {
			var best *Worker
			for _, cand := range sp.st.Workers {
				if cand == nil || cand.Session != resume || strings.TrimSpace(cand.OriginEntry) == "" {
					continue
				}
				if best == nil || cand.CreatedAt.After(best.CreatedAt) || (cand.CreatedAt.Equal(best.CreatedAt) && cand.Name < best.Name) {
					best = cand
				}
			}
			if best != nil {
				prevOrigin = strings.TrimSpace(best.OriginEntry)
			}
		}
	}
	switch {
	case explicitOrigin != "":
		return sp.resolveExplicitOriginLocked(explicitOrigin)
	case by == "" || isRouterCreatedBy(by):
		if captured, _ := sp.captureActiveOriginLocked(thread); captured != "" {
			return captured
		}
		// On resume without an explicit --origin, keep the worker's prior
		// origin whenever auto-capture returns empty (e.g. a multi-topic
		// router batch hitting the ambiguity guard or a non-chat turn) so
		// existing topic ownership is never silently wiped out.
		return prevOrigin
	default:
		return prevOrigin
	}
}

func (sp *Super) workerTopicLocked(name string) string {
	if sp == nil || sp.st == nil || name == "" {
		return ""
	}
	w := sp.st.Workers[name]
	if w == nil {
		return ""
	}
	if tp := cleanTopic(w.Topic); tp != "" {
		return tp
	}
	if orig := sp.findEntryLocked(w.OriginEntry); orig != nil {
		return cleanTopic(orig.Topic)
	}
	return ""
}

// effectiveEntryTopicDisplayLocked resolves e's display topic title (preserving
// original casing after cleanTopic) by checking e.Topic first, then its quoted
// or referenced worker's topic (and OriginEntry), then walking its Re.Entry and
// pre-resolved origin chain (cycle-safe, bounded depth). Returns "" when untagged.
func (sp *Super) effectiveEntryTopicDisplayLocked(e *Entry) string {
	if sp == nil || sp.st == nil {
		if e != nil {
			return cleanTopic(e.Topic)
		}
		return ""
	}
	return effectiveEntryTopicDisplay(e, sp.st.Workers, sp.findEntryLocked)
}

func effectiveEntryTopicDisplay(e *Entry, workers map[string]*Worker, entry func(string) *Entry) string {
	if e == nil {
		return ""
	}
	if tp := cleanTopic(e.Topic); tp != "" {
		return tp
	}
	seenEntries := map[string]bool{}
	if e.ID != "" {
		seenEntries[e.ID] = true
	}
	seenWorkers := map[string]bool{}

	var walkEntry func(cur *Entry, depth int) string
	walkWorker := func(name string, at time.Time, depth int) string {
		name = strings.TrimSpace(name)
		if name == "" || depth > 64 || seenWorkers[name] {
			return ""
		}
		w := workers[name]
		if w == nil || workerStartedAfterEvent(w, at, entry) {
			return ""
		}
		seenWorkers[name] = true
		if tp := cleanTopic(w.Topic); tp != "" {
			return tp
		}
		if origID := strings.TrimSpace(w.OriginEntry); origID != "" && !seenEntries[origID] {
			seenEntries[origID] = true
			if orig := entry(origID); orig != nil {
				return walkEntry(orig, depth+1)
			}
		}
		return ""
	}
	walkEntry = func(cur *Entry, depth int) string {
		if cur == nil || depth > 64 {
			return ""
		}
		if tp := cleanTopic(cur.Topic); tp != "" {
			return tp
		}
		if cur.Re != nil && cur.Re.Worker != "" {
			if tp := walkWorker(cur.Re.Worker, quotedWorkerEventAt(cur.Re, cur.At, entry), depth+1); tp != "" {
				return tp
			}
		}
		if cur.Role == "event" && isWorkerEntryRef(cur.Ref) {
			if tp := walkWorker(cur.Ref, cur.At, depth+1); tp != "" {
				return tp
			}
		}
		if cur.Re != nil && cur.Re.Entry != "" && !seenEntries[cur.Re.Entry] {
			seenEntries[cur.Re.Entry] = true
			if parent := entry(cur.Re.Entry); parent != nil {
				if tp := walkEntry(parent, depth+1); tp != "" {
					return tp
				}
			}
		}
		for _, oid := range cur.feishuOriginChain {
			oid = strings.TrimSpace(oid)
			if oid == "" || seenEntries[oid] {
				continue
			}
			seenEntries[oid] = true
			if orig := entry(oid); orig != nil {
				if tp := walkEntry(orig, depth+1); tp != "" {
					return tp
				}
			}
		}
		return ""
	}
	return walkEntry(e, 0)
}

func (sp *Super) effectiveEntryTopicDisplay(e *Entry) string {
	if e == nil {
		return ""
	}
	if tp := cleanTopic(e.Topic); tp != "" {
		return tp
	}
	if sp == nil {
		return ""
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.effectiveEntryTopicDisplayLocked(e)
}

func isWorkerEntryRef(ref string) bool {
	return ref != "" && ref != routerName && ref != memGuardRef &&
		!strings.HasPrefix(ref, "h:") &&
		!strings.HasPrefix(ref, "peer:") &&
		!strings.HasPrefix(ref, "peer-req:")
}

func (sp *Super) readableWorkerLabelLocked(name string) string {
	if sp == nil || sp.st == nil {
		return ""
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	w := sp.st.Workers[name]
	if w == nil {
		return ""
	}
	lbl := cleanWorkerLabel(w.Label)
	if !isReadableWorkerLabel(lbl, w.Name) {
		return ""
	}
	return lbl
}

// effectiveEntryWorkerLabelLocked resolves a human-readable Worker.Label
// associated with e (without altering topic aggregation or persisted fields).
func (sp *Super) effectiveEntryWorkerLabelLocked(e *Entry) string {
	if e == nil {
		return ""
	}
	if lbl := cleanWorkerLabel(e.feishuWorkerLabel); isReadableWorkerLabel(lbl, "") {
		return lbl
	}
	if sp == nil || sp.st == nil {
		return ""
	}
	if e.Re != nil && sp.workerForEventLocked(e.Re.Worker, quotedWorkerEventAt(e.Re, e.At, sp.findEntryLocked)) != nil {
		if lbl := sp.readableWorkerLabelLocked(e.Re.Worker); lbl != "" {
			return lbl
		}
	}
	if e.Role == "event" && isWorkerEntryRef(e.Ref) && sp.workerForEventLocked(e.Ref, e.At) != nil {
		if lbl := sp.readableWorkerLabelLocked(e.Ref); lbl != "" {
			return lbl
		}
	}
	if e.Re != nil && e.Re.Entry != "" {
		if ref := sp.findEntryLocked(e.Re.Entry); ref != nil && ref.Role == "event" && isWorkerEntryRef(ref.Ref) &&
			sp.workerForEventLocked(ref.Ref, ref.At) != nil {
			if lbl := sp.readableWorkerLabelLocked(ref.Ref); lbl != "" {
				return lbl
			}
		}
	}
	return ""
}

func (sp *Super) effectiveEntryWorkerLabel(e *Entry) string {
	if e == nil {
		return ""
	}
	if lbl := cleanWorkerLabel(e.feishuWorkerLabel); isReadableWorkerLabel(lbl, "") {
		return lbl
	}
	if sp == nil {
		return ""
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.effectiveEntryWorkerLabelLocked(e)
}

func (sp *Super) workerEventTopicLocked(source, from, ref string) string {
	switch {
	case source == "worker":
		name := strings.TrimSpace(ref)
		if name == "" {
			name = strings.TrimSpace(from)
		}
		return sp.workerTopicLocked(name)
	case source == "system" && from == "watchdog":
		return sp.workerTopicLocked(strings.TrimSpace(ref))
	default:
		return ""
	}
}

func (sp *Super) entryExplicitTopicLocked(e *Entry) string {
	if e == nil {
		return ""
	}
	if e.Role == "event" && isWorkerEntryRef(e.Ref) {
		if tp := cleanTopic(e.Topic); tp != "" {
			return tp
		}
		if w := sp.workerForIdentityLocked(e.Ref, e.WorkerID, e.At); w != nil {
			if tp := sp.workerTopicLocked(w.Name); tp != "" {
				return tp
			}
			if orig := sp.findEntryLocked(w.OriginEntry); orig != nil {
				return sp.effectiveEntryTopicDisplayLocked(orig)
			}
		}
		return ""
	}
	return sp.effectiveEntryTopicDisplayLocked(e)
}

func (sp *Super) triggerExplicitTopicLocked(t *Trigger) string {
	if t == nil || sp == nil || sp.st == nil {
		return ""
	}
	if tp := cleanTopic(t.Topic); tp != "" {
		return tp
	}
	if tp := sp.workerTopicForTriggerLocked(t); tp != "" {
		return tp
	}
	if t.Source == "worker" || (t.Source == "system" && t.From == "watchdog") {
		if w := sp.workerForTriggerLocked(t); w != nil && strings.TrimSpace(w.OriginEntry) != "" {
			if orig := sp.findEntryLocked(w.OriginEntry); orig != nil {
				if tp := sp.entryExplicitTopicLocked(orig); tp != "" {
					return tp
				}
			}
		}
	}
	if t.Source == "chat" {
		if eid := strings.TrimSpace(t.Ref); eid != "" {
			if ref := sp.findEntryLocked(eid); ref != nil {
				if tp := sp.entryExplicitTopicLocked(ref); tp != "" {
					return tp
				}
			}
		}
	}
	if eid := strings.TrimSpace(t.Entry); eid != "" {
		if ref := sp.findEntryLocked(eid); ref != nil {
			if tp := sp.entryExplicitTopicLocked(ref); tp != "" {
				return tp
			}
		}
	}
	return ""
}

func (sp *Super) explicitRefTopicLocked(rawID string) string {
	id := strings.TrimPrefix(strings.TrimSpace(rawID), "#")
	if id == "" || sp == nil || sp.st == nil {
		return ""
	}
	if e := sp.findEntryLocked(id); e != nil {
		return sp.entryExplicitTopicLocked(e)
	}
	if t := sp.findTriggerLocked(id); t != nil {
		return sp.triggerExplicitTopicLocked(t)
	}
	return ""
}

// explicitReplyTargetTopicLocked resolves the existing explicit topic that an
// accepted --re reference already belongs to (preferring a referenced worker's
// own topic over its shared OriginEntry). Returns "" when untagged.
func (sp *Super) explicitReplyTargetTopicLocked(re *Quote, effReID string, originChain []string, now time.Time) string {
	if sp == nil || sp.st == nil {
		return ""
	}
	if re != nil {
		if wn := strings.TrimSpace(re.Worker); wn != "" {
			if w := sp.workerForQuoteLocked(re, now); w != nil {
				if tp := sp.workerTopicLocked(w.Name); tp != "" {
					return tp
				}
				if orig := sp.findEntryLocked(w.OriginEntry); orig != nil {
					if tp := sp.entryExplicitTopicLocked(orig); tp != "" {
						return tp
					}
				}
			}
		}
		if eid := strings.TrimSpace(re.Entry); eid != "" {
			if ref := sp.findEntryLocked(eid); ref != nil {
				if tp := sp.entryExplicitTopicLocked(ref); tp != "" {
					return tp
				}
			}
		}
	}
	for _, oid := range originChain {
		if ref := sp.findEntryLocked(oid); ref != nil {
			if tp := sp.entryExplicitTopicLocked(ref); tp != "" {
				return tp
			}
		}
	}
	return sp.explicitRefTopicLocked(effReID)
}

func (sp *Super) explicitSpawnOriginTopicLocked(explicitOrigin, originEntry string) string {
	if sp == nil || sp.st == nil {
		return ""
	}
	if tp := sp.explicitRefTopicLocked(explicitOrigin); tp != "" {
		return tp
	}
	if originEntry = strings.TrimSpace(originEntry); originEntry != "" {
		if orig := sp.findEntryLocked(originEntry); orig != nil {
			if tp := sp.entryExplicitTopicLocked(orig); tp != "" {
				return tp
			}
		}
	}
	return ""
}

// resolveSpawnTopicLocked resolves a spawned worker's topic:
//   - An explicit --topic is always respected (canonicalizing case-only matches
//     with an explicit --origin's existing topic), so parallel spawns sharing
//     one --origin can fan out into distinct topics without losing origin_entry.
//   - When --topic is omitted, inherit from an explicit --origin (entry, child,
//     chat/worker/timer trigger), then --resume prior worker topic, then the
//     unambiguous active turn topic (so follow-up spawns in a single-worker turn
//     inherit that worker's topic rather than a shared origin_entry's first topic),
//     then any auto-captured originEntry's topic.
func (sp *Super) resolveSpawnTopicLocked(thread, name, by, resume, explicitOrigin, originEntry, explicitTopic string) string {
	reqTP := cleanTopic(explicitTopic)
	var explicitOriginTopic string
	if strings.TrimSpace(explicitOrigin) != "" {
		explicitOriginTopic = sp.explicitSpawnOriginTopicLocked(explicitOrigin, originEntry)
	}
	if reqTP != "" {
		if explicitOriginTopic != "" && !topicsConflict(explicitOriginTopic, reqTP) {
			return explicitOriginTopic
		}
		return reqTP
	}
	if explicitOriginTopic != "" {
		return explicitOriginTopic
	}
	if resume != "" {
		if old := sp.st.Workers[name]; old != nil {
			if tp := cleanTopic(old.Topic); tp != "" {
				return tp
			}
		}
		var best *Worker
		for _, cand := range sp.st.Workers {
			if cand == nil || cand.Session != resume || cleanTopic(cand.Topic) == "" {
				continue
			}
			if best == nil || cand.CreatedAt.After(best.CreatedAt) || (cand.CreatedAt.Equal(best.CreatedAt) && cand.Name < best.Name) {
				best = cand
			}
		}
		if best != nil {
			return cleanTopic(best.Topic)
		}
	}
	turnAmbiguous := false
	if strings.TrimSpace(explicitOrigin) == "" && (by == "" || isRouterCreatedBy(by)) {
		if turnTopic, amb := sp.captureActiveSpawnTopicLocked(thread); turnTopic != "" {
			return turnTopic
		} else if amb {
			turnAmbiguous = true
		}
	}
	if !turnAmbiguous && originEntry != "" {
		if orig := sp.findEntryLocked(originEntry); orig != nil {
			if tp := sp.entryExplicitTopicLocked(orig); tp != "" {
				return tp
			}
		}
	}
	return ""
}

// captureActiveSpawnTopicLocked resolves the unambiguous topic of the Router's
// active/latest delivered turn on thread for omitted-topic spawns, preferring
// each trigger's worker/timer topic over any shared OriginEntry. Returns
// ("", true) when the active batch on thread spans conflicting topics or
// untagged triggers so resolveSpawnTopicLocked does not guess from originEntry.
func (sp *Super) captureActiveSpawnTopicLocked(thread string) (string, bool) {
	if sp == nil || sp.st == nil {
		return "", false
	}
	wantThread := normalizeThreadID(thread)
	isActionableOnThread := func(t *Trigger) bool {
		if t == nil || t.Status == "ignored" || t.Source == "router" {
			return false
		}
		if len(t.Targets) > 0 && !contains(t.Targets, routerName) {
			return false
		}
		if t.Source == "system" && !strings.HasPrefix(t.From, "routine:") && t.From != "watchdog" {
			return false
		}
		return normalizeThreadID(t.Thread) == wantThread
	}
	if len(sp.routerTurnTriggers) > 0 {
		if tp := sp.captureActiveTurnTopicLocked(thread); tp != "" {
			return tp, false
		}
		for _, tid := range sp.routerTurnTriggers {
			if isActionableOnThread(sp.findTriggerLocked(tid)) {
				return "", true
			}
		}
	}
	var latestDelivered *Trigger
	var uniqueQueued string
	queuedAmbiguous := false
	queuedHasUntagged := false
	hasQueued := false
	for i := len(sp.st.Triggers) - 1; i >= 0; i-- {
		t := sp.st.Triggers[i]
		if !isActionableOnThread(t) {
			continue
		}
		if t.Status == "delivered" {
			latestDelivered = t
			break
		}
		if t.Status == "queued" {
			hasQueued = true
			if tp := sp.triggerExplicitTopicLocked(t); tp != "" {
				if uniqueQueued == "" {
					uniqueQueued = tp
				} else if topicsConflict(uniqueQueued, tp) {
					queuedAmbiguous = true
				}
			} else {
				queuedHasUntagged = true
			}
		}
	}
	if latestDelivered != nil {
		if tp := sp.triggerExplicitTopicLocked(latestDelivered); tp != "" {
			return tp, false
		}
		return "", true
	}
	if hasQueued {
		if !queuedAmbiguous && !queuedHasUntagged && uniqueQueued != "" {
			return uniqueQueued, false
		}
		return "", true
	}
	return "", false
}

// bindEntryTopicLocked attaches topic to an existing user/calico entry only
// when it has no explicit topic yet and does not already inherit a conflicting
// topic from an ancestor. Uses copy-on-write on sp.st.Entries so concurrent
// JSON marshaling of a previous superView stays race-free.
func (sp *Super) bindEntryTopicLocked(eid, topic string) bool {
	eid = strings.TrimSpace(eid)
	topic = cleanTopic(topic)
	if eid == "" || topic == "" {
		return false
	}
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e == nil || e.ID != eid {
			continue
		}
		if (e.Role != "user" && e.Role != "calico") || cleanTopic(e.Topic) != "" {
			return false
		}
		if inherited := sp.entryExplicitTopicLocked(e); inherited != "" && topicsConflict(inherited, topic) {
			return false
		}
		cp := *e
		cp.Topic = topic
		sp.st.Entries[i] = &cp
		if sp.entryCache != nil {
			if _, ok := sp.entryCache[eid]; ok {
				sp.entryCache[eid] = &cp
			}
		}
		sp.markDirtyLocked()
		sp.reviveClosedTopicLocked(topic, "", cp.ID, false)
		return true
	}
	if sp.db != nil {
		if e := loadEntryByID(sp.db, eid); e != nil {
			if (e.Role != "user" && e.Role != "calico") || cleanTopic(e.Topic) != "" {
				return false
			}
			if inherited := sp.entryExplicitTopicLocked(e); inherited != "" && topicsConflict(inherited, topic) {
				return false
			}
			e.Topic = topic
			_ = upsertEntryPinned(sp.db, e, sp.pinnedSetLocked())
			sp.reviveClosedTopicLocked(topic, "", e.ID, false)
			sp.markDirtyLocked()
			if sp.entryCache != nil {
				if _, ok := sp.entryCache[eid]; ok {
					cp := *e
					sp.entryCache[eid] = &cp
				}
			}
			return true
		}
	}
	return false
}

func (sp *Super) resolveExplicitOriginLocked(raw string) string {
	id := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if id == "" {
		return ""
	}
	if e := sp.findEntryLocked(id); e != nil {
		switch e.Role {
		case "user", "calico":
			return e.ID
		case "event":
			if isWorkerEntryRef(e.Ref) {
				if w := sp.workerForEventLocked(e.Ref, e.At); w != nil {
					return strings.TrimSpace(w.OriginEntry)
				}
			}
			return ""
		}
	}
	if t := sp.findTriggerLocked(id); t != nil {
		return sp.entryOriginFromTriggerLocked(t, 0)
	}
	if isValidEntryID(id) {
		return id
	}
	return ""
}

func (sp *Super) captureActiveOriginLocked(thread string) (string, bool) {
	wantThread := normalizeThreadID(thread)
	sameThread := func(t *Trigger) bool {
		return t != nil && normalizeThreadID(t.Thread) == wantThread
	}
	// 1. Deterministic pass-through from the Router's active/latest delivered turn:
	//    capture automatically ONLY when the turn's triggers on this thread map to
	//    a single unambiguous origin entry. If multiple distinct origins share the
	//    same turn batch, refuse to guess — leave topic ownership to explicit
	//    --origin / --re from the Router model (falling back safely to main chat).
	if len(sp.routerTurnTriggers) > 0 {
		foundOnThread := false
		var uniqueOrigin string
		ambiguous := false
		hasUnattributed := false
		for _, tid := range sp.routerTurnTriggers {
			t := sp.findTriggerLocked(tid)
			if !sameThread(t) {
				continue
			}
			foundOnThread = true
			eid := sp.entryOriginFromTriggerLocked(t, 0)
			if eid == "" {
				// A timer/system/unattributed trigger shares this Router batch
				// with human messages: never guess that replies/spawns belong
				// solely to the human message's origin.
				hasUnattributed = true
				continue
			}
			if uniqueOrigin == "" {
				uniqueOrigin = eid
			} else if uniqueOrigin != eid {
				ambiguous = true
				break
			}
		}
		if foundOnThread {
			if !ambiguous && !hasUnattributed && uniqueOrigin != "" {
				return uniqueOrigin, false
			}
			return "", true
		}
	}
	// 2. Cold fallback right after a Hub restart (before the next deliver call)
	//    or direct Spawn without a live Router loop: check the latest delivered
	//    trigger on this thread, or if none has been delivered yet, pass through
	//    ONLY when queued triggers on this thread point to one unambiguous origin.
	var latestDelivered *Trigger
	var uniqueQueued string
	queuedAmbiguous := false
	queuedHasUnattributed := false
	hasQueued := false
	for i := len(sp.st.Triggers) - 1; i >= 0; i-- {
		t := sp.st.Triggers[i]
		if !sameThread(t) || t.Status == "ignored" {
			continue
		}
		if t.Status == "delivered" {
			latestDelivered = t
			break
		}
		if t.Status == "queued" {
			hasQueued = true
			if eid := sp.entryOriginFromTriggerLocked(t, 0); eid != "" {
				if uniqueQueued == "" {
					uniqueQueued = eid
				} else if uniqueQueued != eid {
					queuedAmbiguous = true
				}
			} else {
				queuedHasUnattributed = true
			}
		}
	}
	if latestDelivered != nil {
		if eid := sp.entryOriginFromTriggerLocked(latestDelivered, 0); eid != "" {
			return eid, false
		}
		return "", true
	}
	if hasQueued {
		if !queuedAmbiguous && !queuedHasUnattributed && uniqueQueued != "" {
			return uniqueQueued, false
		}
		return "", true
	}
	return "", false
}

// originEntryChainLocked returns candidate chat entry IDs to inspect when
// routing a reply back to its originating external topic (ordered most-specific
// first, deduplicated). It walks worker reports through worker.OriginEntry and
// Calico reply chains without ever walking past a human ("user") entry.
func (sp *Super) originEntryChainLocked(re *Quote, reID string, replyAt time.Time) []string {
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}

	var walkQuote func(q *Quote, at time.Time, depth int)
	var walkEntry func(eid string, depth int)

	walkWorker := func(name string, at time.Time, depth int) {
		if depth > 6 {
			return
		}
		if w := sp.workerForEventLocked(name, at); w != nil && strings.TrimSpace(w.OriginEntry) != "" {
			orig := strings.TrimSpace(w.OriginEntry)
			add(orig)
			walkEntry(orig, depth+1)
		}
	}

	walkEntry = func(eid string, depth int) {
		eid = strings.TrimSpace(eid)
		if eid == "" || depth > 6 {
			return
		}
		e := sp.findEntryLocked(eid)
		if e == nil {
			return
		}
		switch e.Role {
		case "user":
			// Stop at leaf human messages so a Web UI message quoting a Feishu
			// message cannot inherit that Feishu group/topic route.
			return
		case "event":
			if isWorkerEntryRef(e.Ref) {
				walkWorker(e.Ref, e.At, depth+1)
			}
		case "calico":
			if e.Re != nil {
				walkQuote(e.Re, e.At, depth+1)
			}
		}
	}

	walkQuote = func(q *Quote, at time.Time, depth int) {
		if q == nil || depth > 6 {
			return
		}
		if q.Entry != "" {
			add(q.Entry)
		}
		if q.Worker != "" {
			walkWorker(q.Worker, quotedWorkerEventAt(q, at, sp.findEntryLocked), depth+1)
		}
		if q.Entry != "" {
			walkEntry(q.Entry, depth+1)
		}
	}

	if re != nil {
		walkQuote(re, replyAt, 0)
	}
	if tid := strings.TrimPrefix(strings.TrimSpace(reID), "#"); tid != "" {
		if t := sp.findTriggerLocked(tid); t != nil {
			switch t.Source {
			case "chat":
				if t.Ref != "" {
					add(t.Ref)
					walkEntry(t.Ref, 1)
				}
			case "worker":
				name := strings.TrimSpace(t.Ref)
				if name == "" {
					name = strings.TrimSpace(t.From)
				}
				walkWorker(name, t.At, 1)
			}
		}
	}
	return out
}

func (sp *Super) originEntryChain(e *Entry) []string {
	if sp == nil || e == nil || e.Re == nil {
		return nil
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.originEntryChainLocked(e.Re, "", e.At)
}

func (sp *Super) isLinkedToEntryLocked(entryID, targetID string) bool {
	if entryID == "" || targetID == "" {
		return false
	}
	if entryID == targetID {
		return true
	}
	cur := entryID
	for steps := 0; steps < 8 && cur != ""; steps++ {
		ent := sp.findEntryLocked(cur)
		if ent == nil {
			return false
		}
		next := ""
		if ent.Re != nil && ent.Re.Entry != "" {
			next = ent.Re.Entry
		} else if ent.Role == "event" && isWorkerEntryRef(ent.Ref) && sp.st != nil {
			if w := sp.workerForEventLocked(ent.Ref, ent.At); w != nil {
				next = strings.TrimSpace(w.OriginEntry)
			}
		}
		if next == "" {
			return false
		}
		if next == targetID {
			return true
		}
		cur = next
	}
	return false
}

func isExternalEntry(e *Entry) bool {
	if e == nil {
		return false
	}
	return cleanSourceURL(e.SourceURL) != "" || strings.TrimSpace(e.Channel) != "" || cleanSourceLabel(e.SourceLabel) != ""
}

// topicConflictsWithExternalEntryLocked reports whether an explicit reply
// --topic conflicts with attaching or backbinding an external human message
// target when --re was omitted:
//   - Always conflicts when target (or a quoted ancestor of target) already
//     carries a different topic.
//   - Allows a brand-new topic title that does not exist on other entries or
//     workers, or a topic already linked to target.
//   - When tp already exists elsewhere (e.g. an ongoing Web UI / worker /
//     other-group topic), conflicts unless an existing entry/origin in topic tp
//     shares target's external source (same Feishu chat/thread or external
//     source label/URL).
func (sp *Super) topicConflictsWithExternalEntryLocked(tp string, target *Entry) bool {
	tpKey := normalizeTopicKey(tp)
	if tpKey == "" || target == nil {
		return false
	}
	if targetKey := normalizeTopicKey(target.Topic); targetKey != "" {
		return targetKey != tpKey
	}
	if target.Re != nil && target.Re.Entry != "" {
		cur := target.Re.Entry
		for steps := 0; steps < 8 && cur != ""; steps++ {
			anc := sp.findEntryLocked(cur)
			if anc == nil {
				break
			}
			if ancKey := normalizeTopicKey(anc.Topic); ancKey != "" {
				return ancKey != tpKey
			}
			if anc.Re == nil {
				break
			}
			cur = anc.Re.Entry
		}
	}
	var inTopic []*Entry // newest first
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e == nil || e.ID == target.ID || normalizeTopicKey(e.Topic) != tpKey {
			continue
		}
		if sp.isLinkedToEntryLocked(e.ID, target.ID) {
			return false
		}
		inTopic = append(inTopic, e)
	}
	elsewhere := len(inTopic) > 0
	for _, w := range sp.st.Workers {
		if w == nil || normalizeTopicKey(w.Topic) != tpKey || w.OriginEntry != "" && sp.isLinkedToEntryLocked(w.OriginEntry, target.ID) {
			continue
		}
		elsewhere = true
		if orig := sp.findEntryLocked(w.OriginEntry); orig != nil {
			inTopic = append(inTopic, orig)
		}
	}
	if !elsewhere {
		cutoff := sp.now().Add(-recentTopicsWindow)
		return topicSince(sp.recentBeyondWindowLocked(cutoff), tpKey, cutoff)
	}

	targetLabel := cleanSourceLabel(target.SourceLabel)
	targetURL := cleanSourceURL(target.SourceURL)
	targetChannel := strings.TrimSpace(target.Channel)
	var targetFeishuRoute feishuRoute
	hasTargetFeishuRoute := false
	var routes map[string]feishuRoute // of inTopic and what it replies to
	if targetChannel == feishuKind && sp.feishu != nil {
		targetFeishuRoute, hasTargetFeishuRoute = sp.feishu.lookupFirstOrigin([]string{target.ID}, "")
	}
	if hasTargetFeishuRoute {
		var ids []string
		for _, e := range inTopic {
			if ch := strings.TrimSpace(e.Channel); ch != "" && ch != feishuKind {
				continue
			}
			ids = append(ids, e.ID)
			if e.Re != nil && e.Re.Entry != "" {
				ids = append(ids, e.Re.Entry)
			}
		}
		routes = sp.feishu.lookupOrigins(ids)
	}

	sharesExternalSource := func(e *Entry) bool {
		if e == nil {
			return false
		}
		eLabel := cleanSourceLabel(e.SourceLabel)
		eURL := cleanSourceURL(e.SourceURL)
		if eLabel == "" && e.Re != nil {
			eLabel = cleanSourceLabel(e.Re.SourceLabel)
		}
		if eURL == "" && e.Re != nil {
			eURL = cleanSourceURL(e.Re.SourceURL)
		}
		eChannel := strings.TrimSpace(e.Channel)
		if eChannel == "" && e.Re != nil && e.Re.Entry != "" {
			if ref := sp.findEntryLocked(e.Re.Entry); ref != nil {
				eChannel = strings.TrimSpace(ref.Channel)
			}
		}
		if targetChannel != "" && eChannel != "" && targetChannel != eChannel {
			return false
		}
		if hasTargetFeishuRoute {
			er, ok := routes[e.ID]
			if !ok && e.Re != nil {
				er, ok = routes[e.Re.Entry]
			}
			if ok {
				if er.chatID != targetFeishuRoute.chatID {
					return false
				}
				if targetFeishuRoute.threadID != "" && er.threadID != "" && er.threadID != targetFeishuRoute.threadID {
					return false
				}
				return true
			}
		}
		if targetLabel != "" && eLabel != "" {
			if targetChannel != "" && eChannel == "" && eURL == "" {
				return false
			}
			return strings.EqualFold(targetLabel, eLabel)
		}
		if targetURL != "" && eURL != "" {
			return targetURL == eURL
		}
		return false
	}

	return !slices.ContainsFunc(inTopic, sharesExternalSource)
}

// topicSince: some entry in db since cutoff carries the topic tpKey.
func topicSince(db *sql.DB, tpKey string, cutoff time.Time) bool {
	if db == nil {
		return false
	}
	rows, err := db.Query(`
		SELECT topic FROM entries INDEXED BY entries_topic_at WHERE topic IS NOT NULL AND topic > '' AND at >= ? GROUP BY topic
		UNION ALL
		SELECT json_extract(data,'$.topic') FROM entries INDEXED BY entries_topic_null
		WHERE topic IS NULL AND at >= ? AND json_valid(data) AND COALESCE(json_extract(data,'$.topic'),'') > ''`,
		cutoff.Unix(), cutoff.Unix())
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var topic string
		if rows.Scan(&topic) == nil && normalizeTopicKey(topic) == tpKey {
			return true
		}
	}
	return false
}

// captureDeliveredReplyOriginLocked resolves the unambiguous origin entry of
// the Router's active/latest delivered turn on thread for unquoted --topic
// backbinding. Unlike captureActiveOriginLocked (which keeps a cold-start
// queued fallback for direct Spawn), replies NEVER backbind to queued /
// undelivered triggers, NEVER guess across mixed batches, and refuse to
// cross-tag an external entry with an unrelated existing topic.
func (sp *Super) captureDeliveredReplyOriginLocked(thread, replyTopic string) string {
	if len(sp.routerTurnTriggers) == 0 {
		return ""
	}
	wantThread := normalizeThreadID(thread)
	tp := cleanTopic(replyTopic)
	var uniqueOrigin string
	for _, tid := range sp.routerTurnTriggers {
		t := sp.findTriggerLocked(tid)
		if t == nil || t.Status == "ignored" {
			continue
		}
		if t.Source == "router" {
			continue
		}
		if len(t.Targets) > 0 && !contains(t.Targets, routerName) {
			continue
		}
		if t.Source == "system" && !strings.HasPrefix(t.From, "routine:") && t.From != "watchdog" {
			continue
		}
		if normalizeThreadID(t.Thread) != wantThread {
			return ""
		}
		if tp != "" && (t.Source == "worker" || (t.Source == "system" && t.From == "watchdog")) {
			wTopic := cleanTopic(t.Topic)
			if wTopic == "" {
				wTopic = sp.workerEventTopicLocked(t.Source, t.From, t.Ref)
			}
			if topicsConflict(wTopic, tp) {
				return ""
			}
		}
		eid := sp.entryOriginFromTriggerLocked(t, 0)
		if eid == "" {
			return ""
		}
		if uniqueOrigin == "" {
			uniqueOrigin = eid
		} else if uniqueOrigin != eid {
			return ""
		}
	}
	if uniqueOrigin == "" {
		return ""
	}
	ref := sp.findEntryLocked(uniqueOrigin)
	if ref == nil || (ref.Role != "user" && ref.Role != "calico") {
		return ""
	}
	if tp != "" {
		if topicsConflict(ref.Topic, tp) {
			return ""
		}
		if ref.Re != nil && ref.Re.Entry != "" {
			cur := ref.Re.Entry
			for steps := 0; steps < 8 && cur != ""; steps++ {
				anc := sp.findEntryLocked(cur)
				if anc == nil {
					break
				}
				if cleanTopic(anc.Topic) != "" {
					if topicsConflict(anc.Topic, tp) {
						return ""
					}
					break
				}
				if anc.Re == nil {
					break
				}
				cur = anc.Re.Entry
			}
		}
		if isExternalEntry(ref) && sp.topicConflictsWithExternalEntryLocked(tp, ref) {
			return ""
		}
	}
	return ref.ID
}

// captureActiveTurnTopicLocked resolves the single unambiguous topic of the
// Router's active delivered turn on thread. It returns "" whenever there is no
// active turn, any trigger belongs to a different thread or has no topic, or
// the batch spans multiple distinct topics (matched via cleanTopic +
// normalizeTopicKey).
func (sp *Super) captureActiveTurnTopicLocked(thread string) string {
	if sp == nil || sp.st == nil || len(sp.routerTurnTriggers) == 0 {
		return ""
	}
	wantThread := normalizeThreadID(thread)
	var uniqueKey, uniqueDisplay string
	for _, tid := range sp.routerTurnTriggers {
		t := sp.findTriggerLocked(tid)
		if t == nil || t.Status == "ignored" {
			continue
		}
		if t.Source == "router" {
			continue
		}
		if len(t.Targets) > 0 && !contains(t.Targets, routerName) {
			continue
		}
		if t.Source == "system" && !strings.HasPrefix(t.From, "routine:") && t.From != "watchdog" {
			continue
		}
		if normalizeThreadID(t.Thread) != wantThread {
			return ""
		}
		tp := sp.triggerExplicitTopicLocked(t)
		if tp == "" {
			if eid := sp.entryOriginFromTriggerLocked(t, 0); eid != "" {
				if e := sp.findEntryLocked(eid); e != nil {
					tp = sp.effectiveEntryTopicDisplayLocked(e)
				}
			}
		}
		if tp == "" {
			return ""
		}
		tk := normalizeTopicKey(tp)
		if tk == "" {
			return ""
		}
		if uniqueKey == "" {
			uniqueKey = tk
			uniqueDisplay = tp
		} else if tk != uniqueKey {
			return ""
		}
	}
	return uniqueDisplay
}

// WaitingTimerView summarizes the earliest active one-shot waiting timer for a
// main-chat topic so both in-window and off-window topics render a quiet
// waiting indicator.
type WaitingTimerView struct {
	Topic   string    `json:"topic"`
	NextRun time.Time `json:"next_run"`
}

func activeWaitingTimersByTopic(st *State) map[string]WaitingTimerView {
	if st == nil || len(st.Timers) == 0 {
		return nil
	}
	var byTopic map[string]WaitingTimerView
	for _, t := range st.Timers {
		if !isActiveOneShotTimer(t) || normalizeThreadID(t.Thread) != mainThread || strings.TrimSpace(t.For) != "" {
			continue
		}
		tp := cleanTopic(t.Topic)
		tk := normalizeTopicKey(tp)
		if tp == "" || tk == "" {
			continue
		}
		if byTopic == nil {
			byTopic = make(map[string]WaitingTimerView)
		}
		prev, ok := byTopic[tk]
		if !ok || t.NextRun.Before(prev.NextRun) || (t.NextRun.Equal(prev.NextRun) && tp < prev.Topic) {
			byTopic[tk] = WaitingTimerView{Topic: tp, NextRun: t.NextRun}
		}
	}
	return byTopic
}

func (sp *Super) activeWaitingTimersViewLocked() []WaitingTimerView {
	byTopic := activeWaitingTimersByTopic(sp.st)
	if len(byTopic) == 0 {
		return nil
	}
	keys := make([]string, 0, len(byTopic))
	for tk := range byTopic {
		keys = append(keys, tk)
	}
	sort.Strings(keys)
	out := make([]WaitingTimerView, 0, len(keys))
	for _, tk := range keys {
		out = append(out, byTopic[tk])
	}
	return out
}

// SuperTopicView is the conversation projection used by HTTP, SSE and the drawer.
type SuperTopicView struct {
	RootID              string                     `json:"root_id"`
	LatestID            string                     `json:"latest_id"`
	LatestAt            time.Time                  `json:"latest_at,omitempty"`
	LatestRole          string                     `json:"latest_role,omitempty"`
	Topic               string                     `json:"topic,omitempty"`
	Title               string                     `json:"title,omitempty"`
	Preview             string                     `json:"preview,omitempty"`
	TotalCount          int                        `json:"total_count"`
	ReplyCount          int                        `json:"reply_count,omitempty"`
	PendingIDs          []string                   `json:"pending_ids,omitempty"`
	PendingKind         string                     `json:"pending_kind,omitempty"` // "opt" | "check"
	Workers             []string                   `json:"workers,omitempty"`
	HasInPlace          bool                       `json:"has_in_place,omitempty"`
	RouterBusy          bool                       `json:"router_busy,omitempty"`
	RouterBusySince     *time.Time                 `json:"router_busy_since,omitempty"`
	HasWaitingTimer     bool                       `json:"has_waiting_timer,omitempty"`
	WaitingTimerNextRun *time.Time                 `json:"waiting_timer_next_run,omitempty"`
	Pinned              bool                       `json:"pinned"`
	Closed              bool                       `json:"closed,omitempty"`
	Unread              bool                       `json:"unread"` // topicUnread
	EntryIDs            []string                   `json:"entry_ids,omitempty"`
	ParentIDs           map[string]string          `json:"parent_ids,omitempty"`
	WorkerReports       map[string]string          `json:"worker_reports,omitempty"`
	WorkerLinks         map[string]topicWorkerLink `json:"worker_links,omitempty"`
	WorkerLinksTrimmed  bool                       `json:"worker_links_trimmed,omitempty"`
	ActiveWorkers       []string                   `json:"active_workers,omitempty"`
	Stuck               bool                       `json:"stuck,omitempty"`
	FocusID             string                     `json:"focus_id,omitempty"`
	BranchCount         int                        `json:"branch_count,omitempty"`
	FullTitle           string                     `json:"full_title,omitempty"`
	PreviewRole         string                     `json:"preview_role,omitempty"`
	MissingRoot         *Quote                     `json:"missing_root,omitempty"`
	Progress            *topicProgress             `json:"progress,omitempty"`
	fromTail            int
}

// A worker can be mentioned in several conversations. Only an owned link
// can make a conversation active or connect it to a task file.
type topicWorkerLink struct {
	EntryID    string    `json:"entry_id"`
	MentionAt  time.Time `json:"mention_at,omitzero"`
	Structured bool      `json:"structured,omitempty"`
	Owns       bool      `json:"owns,omitempty"`
	TopicMatch bool      `json:"topic_match,omitempty"`
}

func peerThreadKeyGo(raw string) string {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "peer:") {
		return ""
	}
	rest := s[5:]
	sep := strings.IndexByte(rest, ':')
	if sep > 0 && sep < len(rest)-1 {
		return s
	}
	return ""
}

func isIgnoredThreadWorkerName(name string) bool {
	if name == "" || name == routerName || strings.HasPrefix(name, "h:") || strings.HasPrefix(name, "peer:") || strings.HasPrefix(name, "peer-req:") {
		return true
	}
	switch strings.ToLower(name) {
	case "you", "你", "user", "system", "watchdog", "calico", "assistant", "router", "feishu", "lark", "github", "gitlab", "webhook", "timer", "定时", "cron", memGuardRef:
		return true
	}
	return false
}

// Chat writes and worker changes advance dirtyGen. Transactional chat
// deletion and retagging advance ChatRevision.
type topicRevision struct {
	dirty      uint64
	chat       int
	entryCount int // a successful flush may trim the window without a write
}

type topicWindowCacheKey struct {
	revision  topicRevision
	tasksSig  string
	pinsSig   string
	closedSig string
}

type superTopicsCache struct {
	revision  topicRevision
	key       topicWindowCacheKey
	groups    []SuperTopicView
	pending7d []PendingItem
	builds    uint64
	tasksSig  string
	tasks     []topicTaskRef
}

const (
	superTopicsRecallWindow = 14 * 24 * time.Hour
	maxColdRecallTopics     = 120
)

func (sp *Super) topicRevisionLocked() topicRevision {
	return topicRevision{sp.dirtyGen, sp.st.ChatRevision, len(sp.st.Entries)}
}

func topicPinsSignature(raw []string) string {
	pins := normalizePinnedTopics(raw)
	if len(pins) == 0 {
		return ""
	}
	return strings.Join(pins, "\x00")
}

func topicClosedSignature(raw map[string]string) string {
	closed := normalizeClosedTopics(raw)
	if len(closed) == 0 {
		return ""
	}
	keys := make([]string, 0, len(closed))
	for k := range closed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(0)
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(closed[k])
	}
	return b.String()
}

func (sp *Super) topicGroups(ctx context.Context, st *State, revision topicRevision, h historySnapshot) []SuperTopicView {
	groups, _ := sp.topicGroupsAndPending7d(ctx, st, revision, h, sp.now(), nil, "")
	return groups
}

// topicGroupsAndPending7d builds (or reuses from topicsCache) both the topic
// graph and the 7-day unanswered pending list. When the cache key is unchanged
// (dirtyGen, chatRevision, entryCount, and when backed by SQLite, tasks/pins/
// closed signatures), it performs zero SQLite queries.
func (sp *Super) topicGroupsAndPending7d(ctx context.Context, st *State, revision topicRevision, h historySnapshot, now time.Time, tasks []topicTaskRef, tasksSig string) ([]SuperTopicView, []PendingItem) {
	rdb := sp.readDB()
	key := topicWindowCacheKey{revision: revision}
	if rdb != nil {
		key.tasksSig = tasksSig
		key.pinsSig = topicPinsSignature(st.PinnedTopics)
		key.closedSig = topicClosedSignature(st.ClosedTopics)
	}
	sp.topicsMu.Lock()
	defer sp.topicsMu.Unlock()
	cache := &sp.topicsCache
	if cache.builds != 0 && cache.key == key {
		return cache.groups, filterPendingByMaxAge(cache.pending7d, now, topicPendingMaxAge)
	}
	entries, err := sp.topicWindowEntries(ctx, st, h, now, tasks)
	groups := buildTopicGroups(entries, st.Workers)
	snap := State{
		Entries:    entries,
		Dismissed:  st.Dismissed,
		Workers:    st.Workers,
		PendingIDs: st.PendingIDs,
	}
	pendingAll, _ := pendingForThread(&snap, mainThread, time.Time{}, 0, func(id string) *Entry { return h.entries[id] })
	if err == nil {
		cache.revision, cache.key = revision, key
		cache.groups, cache.pending7d = groups, pendingAll
		cache.builds++
	}
	return groups, filterPendingByMaxAge(pendingAll, now, topicPendingMaxAge)
}

func filterPendingByMaxAge(items []PendingItem, now time.Time, maxAge time.Duration) []PendingItem {
	if len(items) == 0 {
		return nil
	}
	if now.IsZero() || maxAge <= 0 {
		return slices.Clone(items)
	}
	var out []PendingItem
	for _, p := range items {
		if !p.At.IsZero() && now.Sub(p.At) > maxAge {
			continue
		}
		out = append(out, p)
	}
	return out
}

func mergeTopicPending(base24h, pending7d []PendingItem, now time.Time) []PendingItem {
	if len(pending7d) == 0 {
		return base24h
	}
	seen := make(map[string]bool, len(base24h)+len(pending7d))
	out := make([]PendingItem, 0, len(base24h)+len(pending7d))
	for _, p := range pending7d {
		if p.ID == "" || seen[p.ID] {
			continue
		}
		if !now.IsZero() && !p.At.IsZero() && now.Sub(p.At) > topicPendingMaxAge {
			continue
		}
		seen[p.ID] = true
		out = append(out, p)
	}
	for _, p := range base24h {
		if p.ID == "" || seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		out = append(out, p)
	}
	return out
}

// Include cold roots, 7-day open pending cards, 14-day unclosed named topics,
// pinned topics, active waiting-timer topics, and open memory/tasks/*.md linked
// topics from the read-only SQLite WAL pool.
func (sp *Super) topicWindowEntries(ctx context.Context, st *State, h historySnapshot, now time.Time, tasks []topicTaskRef) ([]*Entry, error) {
	entries := st.Entries
	rdb := sp.readDB()
	if rdb == nil {
		return entries, nil
	}
	if now.IsZero() {
		now = time.Now()
	}

	seen := make(map[string]bool, len(entries))
	inMemChatTopics := make(map[string]bool)
	inMemTopicSpellings := make(map[string][]string)
	inMemSpellingSeen := make(map[string]bool)
	roots := slices.Clone(st.PendingIDs)
	for _, w := range st.Workers {
		if w != nil && !w.Ended && !w.Stopped {
			roots = append(roots, w.OriginEntry)
		}
	}
	for _, e := range entries {
		if e != nil && e.ID != "" {
			seen[e.ID] = true
		}
		if !entryInThread(e, mainThread) {
			continue
		}
		if e.Role == "user" || e.Role == "calico" {
			if rawTopic := cleanTopic(e.Topic); rawTopic != "" {
				if tk := normalizeTopicKey(rawTopic); tk != "" {
					inMemChatTopics[tk] = true
					if !inMemSpellingSeen[rawTopic] {
						inMemSpellingSeen[rawTopic] = true
						inMemTopicSpellings[tk] = append(inMemTopicSpellings[tk], rawTopic)
					}
				}
			}
		}
		if e.Role == "event" {
			if w := st.Workers[e.Ref]; w != nil {
				roots = append(roots, w.OriginEntry)
			}
		}
		if e.Re == nil {
			continue
		}
		roots = append(roots, e.Re.Entry)
		if w := st.Workers[e.Re.Worker]; w != nil {
			roots = append(roots, w.OriginEntry)
		}
	}

	wantedColdTopics := map[string]bool{}
	for _, pin := range normalizePinnedTopics(st.PinnedTopics) {
		if isValidEntryID(pin) {
			roots = append(roots, pin)
		} else if tk := normalizeTopicKey(pin); tk != "" {
			wantedColdTopics[tk] = true
		}
	}
	waitingTimerTopics := activeWaitingTimersByTopic(st)
	for tk := range waitingTimerTopics {
		wantedColdTopics[tk] = true
	}

	// Pull references from all open memory/tasks/*.md files (including files
	// without [ ] checkboxes).
	if len(tasks) > 0 {
		var triggerIDs []string
		for _, task := range tasks {
			roots = append(roots, task.entries...)
			triggerIDs = append(triggerIDs, task.triggers...)
			if task.topic != "" {
				wantedColdTopics[task.topic] = true
			} else if task.title != "" {
				wantedColdTopics[task.title] = true
			}
			for _, tok := range task.workers {
				if w := st.Workers[tok]; w != nil {
					if w.OriginEntry != "" {
						roots = append(roots, w.OriginEntry)
					}
					if tk := normalizeTopicKey(w.Topic); tk != "" {
						wantedColdTopics[tk] = true
					}
				}
			}
		}
		if len(triggerIDs) > 0 {
			if err := h.loadTriggers(ctx, rdb, triggerIDs); err == nil {
				for _, tid := range triggerIDs {
					if tr := h.triggers[tid]; tr != nil && normalizeThreadID(tr.Thread) == mainThread {
						if eid := firstNonEmpty(tr.Entry, chatTriggerEntryID(tr)); eid != "" {
							roots = append(roots, eid)
						}
					}
				}
			}
		}
	}

	// 1) Collect cold 7-day unanswered pending cards (--opt / --check) and walk
	// their forward reply descendants so already-answered cards never resurrect.
	pendingSince := now.Add(-topicPendingMaxAge).Unix() - 1
	pendingCandIDs, err := queryColdPendingCandidateIDs(ctx, rdb, pendingSince, seen, st.Dismissed)
	if err != nil {
		return entries, err
	}
	roots = append(roots, pendingCandIDs...)

	var cold []*Entry
	walkAncestors := func(seed []string) error {
		cur := seed
		for depth := 0; len(cur) > 0 && depth < 64; depth++ {
			if err := h.loadEntries(ctx, rdb, cur, st.offWindowAcks); err != nil {
				return err
			}
			var next []string
			for _, id := range cur {
				e := h.entries[id]
				if seen[id] || e == nil || !entryInThread(e, mainThread) {
					continue
				}
				seen[id] = true
				cold = append(cold, e)
				if e.Re != nil {
					next = append(next, e.Re.Entry)
					if w := st.Workers[e.Re.Worker]; w != nil {
						next = append(next, w.OriginEntry)
					}
				}
				if e.Role == "event" {
					if w := st.Workers[e.Ref]; w != nil {
						next = append(next, w.OriginEntry)
					}
				}
			}
			cur = next
		}
		return nil
	}
	if err := walkAncestors(roots); err != nil {
		return entries, err
	}

	// Walk forward descendants for cold pending candidates (and off-window
	// st.PendingIDs) via entries_reply_target so cold user replies resolve them.
	if len(pendingCandIDs) > 0 {
		descIDs, err := queryReplyDescendantIDs(ctx, rdb, pendingCandIDs)
		if err != nil {
			return entries, err
		}
		if err := walkAncestors(descIDs); err != nil {
			return entries, err
		}
		lookup := func(id string) *Entry { return h.entries[id] }
		for _, id := range pendingCandIDs {
			if e := h.entries[id]; e != nil {
				if tk := normalizeTopicKey(effectiveEntryTopicDisplay(e, st.Workers, lookup)); tk != "" {
					wantedColdTopics[tk] = true
				}
			}
		}
	}

	// 2) Supplement near-14-day unclosed explicit named topics + any wanted cold
	// topics (pinned, waiting timer, 7d pending, open tasks) using the covering
	// entries_topic_at index. Load at most 3 anchor entries per cold topic
	// (earliest + latest 2) so payload & query cost remain O(topics).
	closedTopics := normalizeClosedTopics(st.ClosedTopics)
	activeWorkerTopics := map[string]bool{}
	for _, w := range st.Workers {
		if w != nil && !w.Ended && !w.Stopped && !w.Hibernating {
			if tk := normalizeTopicKey(w.Topic); tk != "" {
				activeWorkerTopics[tk] = true
			}
		}
	}

	recallSince := now.Add(-superTopicsRecallWindow).Unix() - 1
	recentSpellings, recentOrder, err := queryRecentNamedTopicSpellings(ctx, rdb, recallSince)
	if err != nil {
		return entries, err
	}

	coldTopicsToHydrate := map[string][]string{}
	addedRecent := 0
	for _, tk := range recentOrder {
		if inMemChatTopics[tk] {
			continue
		}
		spellings := recentSpellings[tk]
		if archivedID, isClosed := closedTopics[tk]; isClosed && !activeWorkerTopics[tk] && waitingTimerTopics[tk].Topic == "" {
			// Skip genuinely closed cold topics unless a newer main-thread chat
			// entry auto-revived them.
			maxN, err := queryTopicLatestChatEntryNum(ctx, rdb, spellings)
			if err != nil {
				return entries, err
			}
			if maxN == 0 || (archivedID != "" && maxN <= idNum(archivedID)) {
				continue
			}
		}
		coldTopicsToHydrate[tk] = spellings
		addedRecent++
		if addedRecent >= maxColdRecallTopics {
			break
		}
	}

	// Resolve spellings for older (>14d) pinned, waiting-timer, 7d-pending, or
	// open-task topics in one single covering-index pass if any are missing.
	var needAllSpellings []string
	for tk := range wantedColdTopics {
		if inMemChatTopics[tk] || len(coldTopicsToHydrate[tk]) > 0 {
			continue
		}
		if spList := recentSpellings[tk]; len(spList) > 0 {
			coldTopicsToHydrate[tk] = spList
		} else {
			needAllSpellings = append(needAllSpellings, tk)
		}
	}
	if len(needAllSpellings) > 0 {
		needSet := make(map[string]bool, len(needAllSpellings))
		for _, tk := range needAllSpellings {
			needSet[tk] = true
		}
		extra, err := queryTopicSpellingsBatch(ctx, rdb, needSet)
		if err != nil {
			return entries, err
		}
		for tk, spList := range extra {
			if len(spList) > 0 {
				coldTopicsToHydrate[tk] = spList
			}
		}
	}

	if len(coldTopicsToHydrate) > 0 || len(inMemChatTopics) > 0 {
		var anchorIDs []string
		earliestByTopic := make([]string, 0, len(coldTopicsToHydrate)+len(inMemChatTopics))
		anchorSeen := map[string]bool{}
		addAnchor := func(id string) {
			if id != "" && !seen[id] && !anchorSeen[id] {
				anchorSeen[id] = true
				anchorIDs = append(anchorIDs, id)
			}
		}
		hydrateKeys := make([]string, 0, len(coldTopicsToHydrate))
		for tk := range coldTopicsToHydrate {
			hydrateKeys = append(hydrateKeys, tk)
		}
		sort.Strings(hydrateKeys)
		for _, tk := range hydrateKeys {
			firstID, tailIDs, err := queryTopicAnchorEntryIDs(ctx, rdb, coldTopicsToHydrate[tk])
			if err != nil {
				return entries, err
			}
			if firstID != "" {
				addAnchor(firstID)
				earliestByTopic = append(earliestByTopic, firstID)
			}
			for _, id := range tailIDs {
				addAnchor(id)
			}
		}
		// Align root_id for in-memory cross-window named topics with /api/super/topics/view
		// by hydrating only each topic's earliest historical anchor (when older than the hot window).
		if len(inMemChatTopics) > 0 {
			inMemKeys := make([]string, 0, len(inMemChatTopics))
			for tk := range inMemChatTopics {
				inMemKeys = append(inMemKeys, tk)
			}
			sort.Strings(inMemKeys)
			for _, tk := range inMemKeys {
				spellings := inMemTopicSpellings[tk]
				if len(recentSpellings[tk]) > 0 {
					merged := slices.Clone(spellings)
					for _, spName := range recentSpellings[tk] {
						if !slices.Contains(merged, spName) {
							merged = append(merged, spName)
						}
					}
					spellings = merged
				}
				firstID, err := queryTopicEarliestEntryID(ctx, rdb, spellings)
				if err != nil {
					return entries, err
				}
				if firstID != "" && !seen[firstID] {
					addAnchor(firstID)
					earliestByTopic = append(earliestByTopic, firstID)
				}
			}
		}
		if len(anchorIDs) > 0 {
			if err := h.loadEntries(ctx, rdb, anchorIDs, st.offWindowAcks); err != nil {
				return entries, err
			}
			for _, id := range anchorIDs {
				if e := h.entries[id]; e != nil && !seen[id] && entryInThread(e, mainThread) {
					seen[id] = true
					cold = append(cold, e)
				}
			}
			// Walk parents only from each cold topic's earliest tagged entry so
			// untagged root user messages are preserved without pulling the full
			// middle of long historical threads.
			var rootParents []string
			for _, firstID := range earliestByTopic {
				if e := h.entries[firstID]; e != nil && e.Re != nil && e.Re.Entry != "" && !seen[e.Re.Entry] {
					rootParents = append(rootParents, e.Re.Entry)
				}
			}
			if len(rootParents) > 0 {
				if err := walkAncestors(rootParents); err != nil {
					return entries, err
				}
			}
		}
	}

	if len(cold) > 0 {
		entries = slices.Concat(cold, entries)
		sort.SliceStable(entries, func(i, j int) bool {
			a, b := entries[i], entries[j]
			if a == nil || b == nil {
				return a == nil && b != nil
			}
			return idNum(a.ID) < idNum(b.ID)
		})
	}
	return entries, nil
}

func queryColdPendingCandidateIDs(ctx context.Context, db *sql.DB, sinceUnix int64, seen, dismissed map[string]bool) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT id FROM entries
		WHERE at >= ? AND thread IN ('','chat:main') AND json_valid(data)
		  AND json_extract(data,'$.role') = 'calico'
		  AND json_extract(data,'$.pick') IS NULL
		  AND (json_extract(data,'$.check') = 1 OR COALESCE(json_array_length(data,'$.options'), 0) > 0)
		ORDER BY n ASC`, sinceUnix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id == "" || seen[id] || dismissed[id] {
			continue
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func queryReplyDescendantIDs(ctx context.Context, db *sql.DB, seed []string) ([]string, error) {
	visited := make(map[string]bool, len(seed))
	frontier := make([]string, 0, len(seed))
	for _, id := range seed {
		if id != "" && !visited[id] {
			visited[id] = true
			frontier = append(frontier, id)
		}
	}
	var descendants []string
	for depth := 0; len(frontier) > 0 && depth < 64; depth++ {
		var next []string
		for batch := range slices.Chunk(frontier, 400) {
			args := make([]any, len(batch))
			for i, id := range batch {
				args[i] = id
			}
			q := `SELECT id FROM entries INDEXED BY entries_reply_target
				WHERE json_valid(data)
				  AND json_extract(data,'$.re.entry') IS NOT NULL
				  AND json_extract(data,'$.re.entry') != ''
				  AND json_extract(data,'$.re.entry') IN (` +
				strings.Repeat("?,", len(batch)-1) + `?) AND thread IN ('','chat:main')`
			rows, err := db.QueryContext(ctx, q, args...)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return nil, err
				}
				if id != "" && !visited[id] {
					visited[id] = true
					descendants = append(descendants, id)
					next = append(next, id)
				}
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return nil, err
			}
			rows.Close()
		}
		frontier = next
	}
	return descendants, nil
}

func queryRecentNamedTopicSpellings(ctx context.Context, db *sql.DB, sinceUnix int64) (map[string][]string, []string, error) {
	spellings := map[string][]string{}
	maxAtByKey := map[string]int64{}
	add := func(tp string, maxAt int64) {
		tk := normalizeTopicKey(tp)
		if tk == "" {
			return
		}
		if !slices.Contains(spellings[tk], tp) {
			spellings[tk] = append(spellings[tk], tp)
		}
		if prev, ok := maxAtByKey[tk]; !ok || maxAt > prev {
			maxAtByKey[tk] = maxAt
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT topic, MAX(at) FROM entries
		WHERE topic IS NOT NULL AND topic > '' AND at >= ?
		GROUP BY topic`, sinceUnix)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var tp string
		var maxAt int64
		if err := rows.Scan(&tp, &maxAt); err != nil {
			rows.Close()
			return nil, nil, err
		}
		add(tp, maxAt)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	rows.Close()

	// Fold any unmaterialized rows (topic IS NULL) via entries_topic_null.
	nullRows, err := db.QueryContext(ctx, `SELECT COALESCE(json_extract(data,'$.topic'),''), at
		FROM entries WHERE topic IS NULL AND json_valid(data) AND at >= ?`, sinceUnix)
	if err != nil {
		return nil, nil, err
	}
	for nullRows.Next() {
		var tp string
		var at int64
		if err := nullRows.Scan(&tp, &at); err != nil {
			nullRows.Close()
			return nil, nil, err
		}
		add(tp, at)
	}
	if err := nullRows.Err(); err != nil {
		nullRows.Close()
		return nil, nil, err
	}
	nullRows.Close()

	order := make([]string, 0, len(maxAtByKey))
	for tk := range maxAtByKey {
		order = append(order, tk)
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := maxAtByKey[order[i]], maxAtByKey[order[j]]
		if a != b {
			return a > b
		}
		return order[i] < order[j]
	})
	return spellings, order, nil
}

func queryTopicSpellingsBatch(ctx context.Context, db *sql.DB, wantKeys map[string]bool) (map[string][]string, error) {
	if len(wantKeys) == 0 {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT topic FROM entries WHERE topic > ''
		UNION ALL SELECT DISTINCT json_extract(data,'$.topic') FROM entries
		WHERE topic IS NULL AND json_valid(data) AND json_extract(data,'$.topic') > ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if tk := normalizeTopicKey(name); wantKeys[tk] && !slices.Contains(out[tk], name) {
			out[tk] = append(out[tk], name)
		}
	}
	return out, rows.Err()
}

func queryTopicLatestChatEntryNum(ctx context.Context, db *sql.DB, spellings []string) (int64, error) {
	if len(spellings) == 0 {
		return 0, nil
	}
	args := make([]any, 0, len(spellings)*2)
	for _, s := range spellings {
		args = append(args, s)
	}
	ph := strings.Repeat("?,", len(spellings)-1) + "?"
	for _, s := range spellings {
		args = append(args, s)
	}
	q := `SELECT COALESCE(MAX(n), 0) FROM (
		SELECT n FROM entries INDEXED BY entries_topic_at
			WHERE topic IS NOT NULL AND topic IN (` + ph + `)
			  AND thread IN ('','chat:main') AND json_valid(data)
			  AND json_extract(data,'$.role') IN ('user','calico')
		UNION ALL
		SELECT n FROM entries INDEXED BY entries_topic_null
			WHERE topic IS NULL AND json_valid(data)
			  AND json_extract(data,'$.topic') IN (` + ph + `)
			  AND thread IN ('','chat:main')
			  AND json_extract(data,'$.role') IN ('user','calico')
	)`
	var maxN int64
	if err := db.QueryRowContext(ctx, q, args...).Scan(&maxN); err != nil {
		return 0, err
	}
	return maxN, nil
}

func topicAnchorBaseQuery(spellings []string) (string, []any) {
	ph := strings.Repeat("?,", len(spellings)-1) + "?"
	args := make([]any, 0, len(spellings)*2)
	for _, s := range spellings {
		args = append(args, s)
	}
	for _, s := range spellings {
		args = append(args, s)
	}
	base := `SELECT id, at, n FROM entries INDEXED BY entries_topic_at
		WHERE topic IS NOT NULL AND topic IN (` + ph + `)
		  AND thread IN ('','chat:main') AND json_valid(data)
		  AND json_extract(data,'$.role') IN ('user','calico')
		UNION ALL
		SELECT id, at, n FROM entries INDEXED BY entries_topic_null
		WHERE topic IS NULL AND json_valid(data)
		  AND json_extract(data,'$.topic') IN (` + ph + `)
		  AND thread IN ('','chat:main')
		  AND json_extract(data,'$.role') IN ('user','calico')`
	return base, args
}

func queryTopicEarliestEntryID(ctx context.Context, db *sql.DB, spellings []string) (string, error) {
	if len(spellings) == 0 {
		return "", nil
	}
	base, args := topicAnchorBaseQuery(spellings)
	var firstID string
	var dummyAt, dummyN int64
	if err := db.QueryRowContext(ctx, `SELECT id, at, n FROM (`+base+`) ORDER BY at ASC, n ASC LIMIT 1`, args...).Scan(&firstID, &dummyAt, &dummyN); err != nil && err != sql.ErrNoRows {
		return "", err
	}
	return firstID, nil
}

func queryTopicAnchorEntryIDs(ctx context.Context, db *sql.DB, spellings []string) (string, []string, error) {
	if len(spellings) == 0 {
		return "", nil, nil
	}
	base, args := topicAnchorBaseQuery(spellings)
	var firstID string
	var dummyAt, dummyN int64
	if err := db.QueryRowContext(ctx, `SELECT id, at, n FROM (`+base+`) ORDER BY at ASC, n ASC LIMIT 1`, args...).Scan(&firstID, &dummyAt, &dummyN); err != nil && err != sql.ErrNoRows {
		return "", nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT id, at, n FROM (`+base+`) ORDER BY at DESC, n DESC LIMIT 2`, args...)
	if err != nil {
		return firstID, nil, err
	}
	defer rows.Close()
	var tail []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id, &dummyAt, &dummyN); err != nil {
			return firstID, nil, err
		}
		if id != "" && id != firstID {
			tail = append(tail, id)
		}
	}
	return firstID, tail, rows.Err()
}

func buildTopicGroups(es []*Entry, workers map[string]*Worker) []SuperTopicView {
	byID := make(map[string]*Entry, len(es))
	idxByID := make(map[string]int, len(es))
	knownWorkers := map[string]bool{}
	addKnownWorker := func(raw string) {
		name := strings.TrimSpace(raw)
		if !isIgnoredThreadWorkerName(name) {
			knownWorkers[name] = true
		}
	}

	// Deterministic worker ordering for tie-breaking when two workers share OriginEntry.
	workerNames := make([]string, 0, len(workers))
	for name := range workers {
		workerNames = append(workerNames, name)
	}
	sort.Strings(workerNames)

	workerTopicByName := map[string]string{}
	workerOriginByName := map[string]string{}
	type originTopicMeta struct {
		topic     string
		ended     bool
		createdAt time.Time
		name      string
	}
	workerTopicByOrigin := map[string]originTopicMeta{}
	workersByTopic := map[string][]string{}
	workersByOrigin := map[string][]string{}
	for _, name := range workerNames {
		w := workers[name]
		if w == nil || isIgnoredThreadWorkerName(name) {
			continue
		}
		addKnownWorker(name)
		wt := cleanTopic(w.Topic)
		if wt != "" {
			workerTopicByName[name] = wt
			tk := normalizeTopicKey(wt)
			workersByTopic[tk] = append(workersByTopic[tk], name)
		}
		wo := strings.TrimSpace(w.OriginEntry)
		if wo != "" {
			workerOriginByName[name] = wo
			workersByOrigin[wo] = append(workersByOrigin[wo], name)
			if wt != "" {
				ended := w.Ended || w.Stopped
				prev, ok := workerTopicByOrigin[wo]
				better := !ok || (prev.ended && !ended) ||
					(prev.ended == ended && (w.CreatedAt.After(prev.createdAt) || (w.CreatedAt.Equal(prev.createdAt) && name < prev.name)))
				if better {
					workerTopicByOrigin[wo] = originTopicMeta{topic: wt, ended: w.Ended || w.Stopped, createdAt: w.CreatedAt, name: name}
				}
			}
		}
	}

	eventsByReEntry := map[string][]*Entry{}
	for i, e := range es {
		if !entryInThread(e, mainThread) {
			continue
		}
		byID[e.ID] = e
		idxByID[e.ID] = i
		if e.Role == "event" {
			addKnownWorker(e.Ref)
			if e.Re != nil && e.Re.Entry != "" {
				eventsByReEntry[e.Re.Entry] = append(eventsByReEntry[e.Re.Entry], e)
			}
		} else if e.Role == "calico" && e.Re != nil {
			addKnownWorker(e.Re.Worker)
		}
	}

	lookupEntry := func(id string) *Entry { return byID[id] }

	replyQuoteWorker := func(m *Entry) string {
		if m == nil || m.Role != "calico" || m.Re == nil {
			return ""
		}
		q := m.Re
		pick := func(raw string, requireKnown bool) string {
			name := strings.TrimSpace(raw)
			if isIgnoredThreadWorkerName(name) {
				return ""
			}
			if requireKnown && !knownWorkers[name] {
				return ""
			}
			return name
		}
		if w := pick(q.Worker, false); w != "" {
			return w
		}
		if q.Entry != "" {
			if target := byID[q.Entry]; target != nil && target.Role == "event" {
				if w := pick(target.Ref, false); w != "" {
					return w
				}
			}
		}
		if q.Entry == "" || byID[q.Entry] == nil {
			if w := pick(q.Who, true); w != "" {
				return w
			}
		}
		return ""
	}

	parentOf := func(m *Entry) string {
		if m == nil || m.Re == nil || m.Re.Entry == "" {
			return ""
		}
		pid := m.Re.Entry
		if target := byID[pid]; target != nil {
			if target.Role == "user" || target.Role == "calico" {
				return pid
			}
			return ""
		}
		if m.Re.Worker != "" {
			// A reply to a worker's report quotes the human's message, or their pick, that asked for it.
			who := strings.TrimSpace(m.Re.Who)
			if who != "你" && who != "你选择了" && who != "You" && who != "You picked" {
				return ""
			}
		}
		if knownWorkers[strings.TrimSpace(m.Re.Who)] {
			return ""
		}
		return pid
	}

	peerThreadOf := func(m *Entry) string {
		if m == nil {
			return ""
		}
		if direct := peerThreadKeyGo(m.Ref); direct != "" {
			return direct
		}
		if m.Re != nil && m.Re.Entry != "" {
			if target := byID[m.Re.Entry]; target != nil {
				return peerThreadKeyGo(target.Ref)
			}
		}
		return ""
	}

	missingRoots := map[string]*Quote{}
	mergedRoot := map[string]string{}
	workerReportOf := map[string]string{}
	originRootByWorker := map[string]string{}
	originRootByPeer := map[string]string{}
	resolvedCache := map[string]string{}

	resolveRoot := func(id string) string {
		if r, ok := resolvedCache[id]; ok {
			return r
		}
		curID := id
		seen := map[string]bool{}
		for curID != "" && !seen[curID] {
			seen[curID] = true
			if r, ok := resolvedCache[curID]; ok {
				curID = r
				break
			}
			if mr, ok := mergedRoot[curID]; ok {
				curID = mr
				continue
			}
			cur := byID[curID]
			if cur == nil {
				break
			}
			pid := parentOf(cur)
			if pid == "" {
				break
			}
			if byID[pid] == nil {
				if missingRoots[pid] == nil && cur.Re != nil {
					quote := *cur.Re
					quote.Text = clip(quote.Text, 300)
					missingRoots[pid] = &quote
				}
			}
			curID = pid
		}
		resolvedCache[id] = curID
		return curID
	}

	recordOrigin := func(rawName, rootID, entryTopicKey string) {
		name := strings.TrimSpace(rawName)
		if name == "" || rootID == "" || !knownWorkers[name] {
			return
		}
		if entryTopicKey != "" {
			if wTk := normalizeTopicKey(workerTopicByName[name]); wTk != "" && wTk != entryTopicKey {
				return
			}
		}
		if _, exists := originRootByWorker[name]; !exists {
			originRootByWorker[name] = rootID
		}
	}

	var baseOrder []string
	baseGroups := map[string][]*Entry{}

	workerMentions := make(map[string][]string)
	for _, m := range es {
		if !entryInThread(m, mainThread) || (m.Role != "user" && m.Role != "calico") {
			continue
		}
		directPid := parentOf(m)
		repW := ""
		if directPid == "" {
			repW = replyQuoteWorker(m)
		}
		currentWorker := repW
		if w := workers[repW]; w != nil && workerStartedAfterEvent(w, quotedWorkerEventAt(m.Re, m.At, lookupEntry), lookupEntry) {
			currentWorker = ""
		}
		if repW != "" {
			workerReportOf[m.ID] = repW
		}
		peerTh := peerThreadOf(m)
		var r string
		if currentWorker != "" {
			origID := workerOriginByName[repW]
			var existingOrigin string
			if origEntry := byID[origID]; pinnableEntry(origEntry) && origID != m.ID && !topicsConflict(workerTopicByName[repW], origEntry.Topic) {
				existingOrigin = resolveRoot(origID)
			} else {
				existingOrigin = originRootByWorker[repW]
			}
			if existingOrigin != "" {
				r = existingOrigin
				mergedRoot[m.ID] = r
				resolvedCache[m.ID] = r
			} else {
				r = resolveRoot(m.ID)
				originRootByWorker[repW] = r
			}
		} else if directPid == "" && peerTh != "" {
			if existingPeer, ok := originRootByPeer[peerTh]; ok {
				r = existingPeer
				mergedRoot[m.ID] = r
				resolvedCache[m.ID] = r
			} else {
				r = resolveRoot(m.ID)
				originRootByPeer[peerTh] = r
			}
		} else {
			r = resolveRoot(m.ID)
			if peerTh != "" {
				if _, ok := originRootByPeer[peerTh]; !ok {
					originRootByPeer[peerTh] = r
				}
			}
		}
		mTopicKey := normalizeTopicKey(m.Topic)
		recordOrigin(m.Ref, r, mTopicKey)
		if m.Re != nil && (repW == "" || currentWorker != "") {
			recordOrigin(m.Re.Worker, r, mTopicKey)
		}
		// Older dispatch receipts may have only a worker name in the prose.
		if len(workers) > 0 && m.Text != "" {
			body := m.Text
			if m.Role == "user" {
				body = humanText(body)
			}
			for _, name := range topicWorkerTokens(body) {
				w := workers[name]
				if w == nil || workerStartedAfterEvent(w, m.At, lookupEntry) {
					continue
				}
				workerMentions[m.ID] = append(workerMentions[m.ID], name)
				if workerOriginByName[name] == "" && !topicsConflict(workerTopicByName[name], m.Topic) {
					recordOrigin(name, r, mTopicKey)
				}
			}
		}
		if len(baseGroups[r]) == 0 {
			baseOrder = append(baseOrder, r)
		}
		baseGroups[r] = append(baseGroups[r], m)
	}

	type finalGroup struct {
		rootID         string
		list           []*Entry
		topic          string
		topicKey       string
		missingRoot    *Quote
		hasDirectTopic bool
	}
	var finalGroups []*finalGroup
	topicGroupByKey := map[string]*finalGroup{}

	explicitTopicOf := func(m *Entry) string {
		if direct := cleanTopic(m.Topic); direct != "" {
			return direct
		}
		repW := workerReportOf[m.ID]
		if repW == "" {
			repW = replyQuoteWorker(m)
		}
		if repW != "" {
			if w := workers[repW]; w != nil && workerStartedAfterEvent(w, quotedWorkerEventAt(m.Re, m.At, lookupEntry), lookupEntry) {
				return ""
			}
			if wt := workerTopicByName[repW]; wt != "" {
				return wt
			}
		}
		return ""
	}

	for _, baseRootID := range baseOrder {
		list := baseGroups[baseRootID]
		chainFirstTopic := ""
		type topicHit struct {
			tp       string
			isDirect bool
		}
		topicByID := make(map[string]topicHit, len(list))
		listIDSet := make(map[string]bool, len(list))
		for _, m := range list {
			listIDSet[m.ID] = true
			rawDirect := cleanTopic(m.Topic)
			tp := rawDirect
			if tp == "" {
				tp = explicitTopicOf(m)
			}
			if tp != "" {
				topicByID[m.ID] = topicHit{tp: tp, isDirect: rawDirect != ""}
				if chainFirstTopic == "" {
					chainFirstTopic = tp
				}
			}
		}
		if chainFirstTopic == "" {
			if wt, ok := workerTopicByOrigin[baseRootID]; ok && wt.topic != "" {
				chainFirstTopic = wt.topic
			} else {
				for _, m := range list {
					if wt, ok := workerTopicByOrigin[m.ID]; ok && wt.topic != "" {
						chainFirstTopic = wt.topic
						break
					}
				}
			}
		}
		missingRoot := missingRoots[baseRootID]
		if chainFirstTopic == "" {
			finalGroups = append(finalGroups, &finalGroup{
				rootID:      baseRootID,
				list:        list,
				missingRoot: missingRoot,
			})
			continue
		}
		type partGroup struct {
			tk       string
			display  string
			isDirect bool
			list     []*Entry
		}
		partOrder := []string{}
		partsByTk := map[string]*partGroup{}
		for _, m := range list {
			chosen, ok := topicByID[m.ID]
			if !ok {
				cur := m
				seen := map[string]bool{m.ID: true}
				for cur != nil {
					pid := parentOf(cur)
					if pid == "" || !listIDSet[pid] || seen[pid] {
						break
					}
					seen[pid] = true
					if hit, hok := topicByID[pid]; hok {
						chosen = hit
						ok = true
						break
					}
					cur = byID[pid]
				}
				// Descendants can reuse this result instead of walking the
				// entire chain back to the first tagged ancestor each time.
				if !ok {
					chosen.tp = chainFirstTopic
				}
				topicByID[m.ID] = chosen
			}
			tp, isDirect := chosen.tp, chosen.isDirect
			tk := normalizeTopicKey(tp)
			part, pok := partsByTk[tk]
			if !pok {
				part = &partGroup{tk: tk, display: tp, isDirect: isDirect}
				partsByTk[tk] = part
				partOrder = append(partOrder, tk)
			} else if isDirect {
				part.display = tp
				part.isDirect = true
			}
			part.list = append(part.list, m)
		}
		for _, tk := range partOrder {
			part := partsByTk[tk]
			coversBase := len(part.list) == len(list) || part.list[0].ID == baseRootID || (missingRoot != nil && part.list[0] == list[0])
			candRootID := part.list[0].ID
			var candMR *Quote
			if coversBase {
				candRootID = baseRootID
				candMR = missingRoot
			}
			if tg, exists := topicGroupByKey[tk]; !exists {
				tg = &finalGroup{
					rootID:         candRootID,
					list:           append([]*Entry(nil), part.list...),
					topic:          part.display,
					topicKey:       tk,
					missingRoot:    candMR,
					hasDirectTopic: part.isDirect,
				}
				topicGroupByKey[tk] = tg
				finalGroups = append(finalGroups, tg)
			} else {
				tg.list = append(tg.list, part.list...)
				if part.isDirect || !tg.hasDirectTopic {
					tg.topic = part.display
					if part.isDirect {
						tg.hasDirectTopic = true
					}
				}
			}
		}
	}

	groups := make([]SuperTopicView, 0, len(finalGroups))
	for _, g := range finalGroups {
		// Interleaved chains need one sort after all same-name merges.
		if g.topicKey != "" && len(g.list) > 1 {
			sort.Slice(g.list, func(i, j int) bool {
				return idxByID[g.list[i].ID] < idxByID[g.list[j].ID]
			})
		}
		latest := g.list[len(g.list)-1]
		root := byID[g.rootID]
		total := len(g.list)
		if g.missingRoot != nil {
			total++
		}
		v := SuperTopicView{
			RootID: g.rootID, Topic: g.topic,
			LatestID: latest.ID, LatestAt: latest.At, LatestRole: latest.Role,
			TotalCount: total, ReplyCount: total - 1, MissingRoot: g.missingRoot,
			fromTail: len(es) - idxByID[latest.ID],
		}
		v.Title, v.FullTitle, v.Preview = topicSummaries(g.topic, root, g.missingRoot, g.list[0], latest)
		if v.FullTitle == v.Title {
			v.FullTitle = ""
		}
		addWorker := func(name, focus string, at time.Time, structured bool) {
			name = strings.TrimSpace(name)
			w := workers[name]
			if w == nil || isIgnoredThreadWorkerName(name) || workerStartedAfterEvent(w, at, lookupEntry) {
				return
			}
			if v.WorkerLinks == nil {
				v.WorkerLinks = map[string]topicWorkerLink{}
			}
			link, exists := v.WorkerLinks[name]
			if !exists {
				v.Workers = append(v.Workers, name)
				key := normalizeTopicKey(w.Topic)
				link.Owns = key == "" || key == g.topicKey
				link.TopicMatch = key != "" && key == g.topicKey
			}
			if link.EntryID == "" || (!at.IsZero() && idxByID[focus] > idxByID[link.EntryID]) {
				link.EntryID = focus
			}
			if at.After(link.MentionAt) {
				link.MentionAt = at
			}
			link.Structured = link.Structured || structured
			v.WorkerLinks[name] = link
		}
		for i, e := range g.list {
			v.EntryIDs = append(v.EntryIDs, e.ID)
			v.HasInPlace = v.HasInPlace || e.InPlace
			if pid := parentOf(e); pid != "" {
				if v.ParentIDs == nil {
					v.ParentIDs = map[string]string{}
				}
				v.ParentIDs[e.ID] = pid
				if i > 0 && pid != g.list[i-1].ID {
					v.BranchCount++
				}
			}
			if wn := workerReportOf[e.ID]; wn != "" {
				if v.WorkerReports == nil {
					v.WorkerReports = map[string]string{}
				}
				v.WorkerReports[e.ID] = wn
			}
			addWorker(e.Ref, e.ID, e.At, true)
			if e.Re != nil {
				addWorker(e.Re.Worker, e.ID, quotedWorkerEventAt(e.Re, e.At, lookupEntry), true)
				if target := byID[e.Re.Entry]; target != nil && target.Role == "event" {
					addWorker(target.Ref, e.ID, target.At, true)
				}
			}
			for _, name := range workerMentions[e.ID] {
				addWorker(name, e.ID, e.At, false)
			}
		}
		for _, id := range append([]string{g.rootID}, v.EntryIDs...) {
			for _, ev := range eventsByReEntry[id] {
				addWorker(ev.Ref, id, ev.At, true)
			}
			for _, wn := range workersByOrigin[id] {
				if tk := normalizeTopicKey(workerTopicByName[wn]); tk == "" || tk == g.topicKey {
					addWorker(wn, id, time.Time{}, true)
				}
			}
		}
		for _, wn := range workersByTopic[g.topicKey] {
			addWorker(wn, latest.ID, time.Time{}, true)
		}
		sort.Strings(v.Workers)
		groups = append(groups, v)
	}
	return groups
}

var (
	topicWorkerPath  = regexp.MustCompile(`(?:https?://|[~/][^\s]*/)[^\s]+`)
	topicSentenceEnd = regexp.MustCompile(`[。！？!?]|\.(?:\s|$)`)
	topicAck         = regexp.MustCompile(`(?i)^(?:好[的呀啊]?|收到[了啦]?|明白[了啦]?|了解了?|搞定了?|可以|谢谢|嗯+|ok(?:ay)?|got it|thanks|done|sure)(?:[，。！？、：,.!? :]\s*|$)`)
	topicWorkerTitle = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[-_][a-z0-9]+)+(?:\s*（([^）]+)）|\s*\(([^)]+)\))\s*[:：\-—· ]*(.*)$`)
	topicTableRow    = regexp.MustCompile(`^\s*\|.*\|\s*$`)
	topicPreviewPath = regexp.MustCompile(`(?:~?/|(?:[\w.-]+/){2,})(?:[\w.-]+/)+([\w.-]+)(?::\d+(?:-\d+)?)?`)
	topicPreviewWord = regexp.MustCompile(`[\p{L}\p{N}]`)
)

func topicWorkerTokens(text string) []string {
	if strings.Contains(text, "```") || strings.Contains(text, "~~~") {
		text = pendingFenceRe.ReplaceAllString(text, " ")
	}
	if strings.Contains(text, "](") {
		text = pendingLinkRe.ReplaceAllString(text, "$1")
	}
	if strings.ContainsAny(text, "/~") {
		text = topicWorkerPath.ReplaceAllString(text, " ")
	}
	var out []string
	forEachWordToken(text, func(tok string) bool {
		out = append(out, tok)
		return true
	})
	return out
}

func topicSummaries(topic string, root *Entry, missing *Quote, first, latest *Entry) (title, full, preview string) {
	if topic != "" {
		title, full = topic, topic
	} else {
		if root == nil {
			root = first
		}
		body := root.Text
		if root.Role == "user" {
			body = userEntryQuotePreview(root)
		}
		if missing != nil && missing.Text != "" {
			body = missing.Text
		}
		// Prefer the first substantive line or clause for an unnamed topic.
		body = pendingFenceRe.ReplaceAllString(body, "\n")
		full = clip(pendingSummary(body, nil), 120)
		for _, line := range strings.Split(body, "\n") {
			line = clip(pendingText(line), 120)
			if !topicPreviewWord.MatchString(line) {
				continue // the head of a callout, an image, a bare quote mark
			}
			title = strings.TrimSpace(topicAck.ReplaceAllString(line, ""))
			if title != "" {
				break
			}
		}
		if title == "" {
			title = full
		}
		if m := topicWorkerTitle.FindStringSubmatch(title); len(m) != 0 {
			title = firstNonEmpty(m[1], m[2])
			if rest := strings.TrimSpace(topicSentenceEnd.Split(m[3], 2)[0]); rest != "" {
				title += " · " + rest
			}
		} else if clause := topicSentenceEnd.Split(title, 2)[0]; len([]rune(clause)) > 4 {
			title = clause
		}
		title = clipRunes(title, 48)
	}
	if latest != root || topic != "" || latest.Check || len(latest.Options) > 0 {
		body := latest.Text
		if latest.Role == "user" {
			body = userEntryQuotePreview(latest)
		}
		body = pendingFenceRe.ReplaceAllString(body, "\n")
		lines := strings.Split(body, "\n")
		for i, line := range lines {
			if topicTableRow.MatchString(line) {
				lines[i] = ""
			}
		}
		body = pendingLinkRe.ReplaceAllString(strings.Join(lines, "\n"), "$1")
		body = nbURLStripRe.ReplaceAllString(body, " ")
		body = topicPreviewPath.ReplaceAllString(body, "$1")
		if topicPreviewWord.MatchString(body) {
			preview = clip(pendingSummary(body, nil), 100)
			withoutAck := normalizeDedupKey(topicAck.ReplaceAllString(preview, ""))
			if withoutAck != "" && (withoutAck == normalizeDedupKey(title) || withoutAck == normalizeDedupKey(full)) {
				preview = ""
			}
		}
	}
	return title, full, preview
}

type topicProgress struct {
	TaskID   string              `json:"task_id"`
	Done     int                 `json:"done"`
	Doing    int                 `json:"doing,omitempty"`
	Total    int                 `json:"total"`
	FilePath string              `json:"file_path,omitempty"`
	Current  string              `json:"current,omitempty"` // the step being done, else the next one
	Phases   []notebookTaskPhase `json:"phases,omitempty"`  // the steps around it
}

type topicTaskRef struct {
	file         string
	mod          time.Time
	topic, title string
	topicDisplay string
	titleDisplay string
	entries      []string
	triggers     []string
	workers      []string
	progress     topicProgress
	steps        []notebookTaskPhase
	note, text   string
}

func (sp *Super) topicTaskRefs(sig string) []topicTaskRef {
	sp.topicsMu.Lock()
	defer sp.topicsMu.Unlock()
	cache := &sp.topicsCache
	if sig == "" {
		cache.tasksSig, cache.tasks = "", nil
		return nil
	}
	if cache.tasksSig != sig {
		var refs []topicTaskRef
		for _, file := range readNotebookTaskFiles(sp.memDir()) {
			if strings.HasPrefix(file.base, ".") || strings.TrimSpace(file.text) == "" {
				continue
			}
			task := file.parsed
			ref := topicTaskRef{
				file: file.base, mod: file.mod,
				topic: normalizeTopicKey(task.TopicHint), title: normalizeTopicKey(task.Title),
				topicDisplay: cleanTopic(task.TopicHint), titleDisplay: task.Title,
				entries: task.EntryRefs, triggers: task.TriggerRefs,
				progress: topicProgress{TaskID: file.stem, Done: task.ProgressDone, Doing: task.ProgressInProgress, Total: task.ProgressTotal, FilePath: sp.s.taskFilePath(file.path)},
				steps:    task.Phases, note: task.Note, text: file.text,
			}
			// Save whole tokens so task links can reflect a worker added later.
			forEachWordToken(file.stem, func(tok string) bool { ref.workers = append(ref.workers, tok); return true })
			forEachWordToken(file.text, func(tok string) bool { ref.workers = append(ref.workers, tok); return true })
			refs = append(refs, ref)
		}
		// An edit racing the read is retried on the next snapshot.
		if memoryTasksDirSig(sp.memDir()) == sig {
			cache.tasksSig, cache.tasks = sig, refs
		}
		return refs
	}
	return cache.tasks
}

func (sp *Super) topicTaskProgress(ctx context.Context, tasks []topicTaskRef, groups []SuperTopicView, h historySnapshot) map[string]*topicProgress {
	progress := map[string]*topicProgress{}
	for root, linked := range sp.topicTasks(ctx, tasks, groups, h) {
		progress[root] = joinTaskProgress(linked)
	}
	return progress
}

const maxTopicSteps = 6

// joinTaskProgress sums up the tasks of one topic.
func joinTaskProgress(tasks []topicTaskRef) *topicProgress {
	p := tasks[0].progress
	steps, note := slices.Clip(tasks[0].steps), tasks[0].note
	for _, task := range tasks[1:] {
		p.Done += task.progress.Done
		p.Doing += task.progress.Doing
		p.Total += task.progress.Total
		steps, note = append(steps, task.steps...), firstNonEmpty(note, task.note)
	}
	at := slices.IndexFunc(steps, func(s notebookTaskPhase) bool { return s.Status == "doing" })
	if at < 0 {
		at = slices.IndexFunc(steps, func(s notebookTaskPhase) bool { return s.Status == "todo" })
	}
	if at >= 0 {
		p.Current = clipRunes(steps[at].Text, 36)
	} else if p.Total == 0 || p.Done < p.Total {
		p.Current = clipRunes(note, 36)
	}
	if extra := len(steps) - maxTopicSteps; extra > 0 {
		start := extra // all done: the last ones
		if at >= 0 {
			start = min(max(at-2, 0), extra)
		}
		steps = steps[start : start+maxTopicSteps]
	}
	p.Phases = steps
	return &p
}

// topicTasks finds each conversation's task files, by its root ID.
func (sp *Super) topicTasks(ctx context.Context, tasks []topicTaskRef, groups []SuperTopicView, h historySnapshot) map[string][]topicTaskRef {
	if len(tasks) == 0 {
		return nil
	}
	byTopic, byTitle, byEntry, byWorker := map[string]string{}, map[string]string{}, map[string]string{}, map[string]string{}
	index := func(m map[string]string, key, root string) {
		if key == "" {
			return
		}
		if old, found := m[key]; !found {
			m[key] = root
		} else if old != root {
			m[key] = ""
		}
	}
	for _, g := range groups {
		if g.Topic == "" && g.TotalCount < 2 {
			continue
		}
		index(byTopic, normalizeTopicKey(g.Topic), g.RootID)
		index(byTitle, normalizeTopicKey(g.Title), g.RootID)
		for _, id := range g.EntryIDs {
			index(byEntry, id, g.RootID)
		}
		index(byEntry, g.RootID, g.RootID)
		for name, link := range g.WorkerLinks {
			if link.Owns {
				index(byWorker, name, g.RootID)
			}
		}
	}
	var triggerIDs []string
	for _, task := range tasks {
		triggerIDs = append(triggerIDs, task.triggers...)
	}
	_ = h.loadTriggers(ctx, sp.readDB(), triggerIDs)
	linked := map[string][]topicTaskRef{}
	for _, task := range tasks {
		root := byTopic[task.topic]
		if root == "" {
			link := func(matches map[string]string, keys []string) string {
				var linked string
				for _, key := range keys {
					if target := matches[key]; target != "" {
						if linked != "" && linked != target {
							return ""
						}
						linked = target
					}
				}
				return linked
			}
			entries := slices.Clone(task.entries)
			for _, tid := range task.triggers {
				if tr := h.triggers[tid]; tr != nil && normalizeThreadID(tr.Thread) == mainThread {
					entries = append(entries, firstNonEmpty(tr.Entry, chatTriggerEntryID(tr)))
				}
			}
			if task.topic == "" {
				root = firstNonEmpty(link(byEntry, entries), link(byWorker, task.workers), byTopic[task.title], byTitle[task.title])
			} else {
				root = firstNonEmpty(link(byEntry, entries), link(byWorker, task.workers))
			}
		}
		if root != "" {
			linked[root] = append(linked[root], task)
		}
	}
	return linked
}

const (
	superTopicsMinTail            = 200
	superTopicsWindow             = 24 * time.Hour
	superTopicEndedWorkerLinksCap = 6
)

// trimTopicWorkerLinks caps historical ended worker_links and workers in
// /api/super snapshots to the most recent `limit` ended links (always keeping
// ActiveWorkers and live unended workers in `activity` intact so transient
// working<->idle flickers never churn topics) without mutating cached maps.
// Complete worker_links/workers remain available via /api/super/topics/view.
func trimTopicWorkerLinks(g SuperTopicView, limit int, activity map[string]string) SuperTopicView {
	if limit <= 0 || len(g.WorkerLinks) == 0 {
		return g
	}
	keepSet := make(map[string]struct{}, len(g.ActiveWorkers)+4)
	for _, name := range g.ActiveWorkers {
		keepSet[name] = struct{}{}
	}
	for name := range g.WorkerLinks {
		if _, isLive := activity[name]; isLive {
			keepSet[name] = struct{}{}
		}
	}
	if len(g.WorkerLinks) <= len(keepSet)+limit {
		return g
	}
	type cand struct {
		name string
		link topicWorkerLink
	}
	ended := make([]cand, 0, len(g.WorkerLinks)-len(keepSet))
	for name, link := range g.WorkerLinks {
		if _, ok := keepSet[name]; ok {
			continue
		}
		ended = append(ended, cand{name: name, link: link})
	}
	if len(ended) <= limit {
		return g
	}
	sort.Slice(ended, func(i, j int) bool {
		a, b := ended[i], ended[j]
		if !a.link.MentionAt.Equal(b.link.MentionAt) {
			return a.link.MentionAt.After(b.link.MentionAt)
		}
		if ia, ib := idNum(a.link.EntryID), idNum(b.link.EntryID); ia != ib {
			return ia > ib
		}
		if a.link.Owns != b.link.Owns {
			return a.link.Owns
		}
		return a.name < b.name
	})
	trimmed := make(map[string]topicWorkerLink, len(keepSet)+limit)
	for name := range keepSet {
		if link, ok := g.WorkerLinks[name]; ok {
			trimmed[name] = link
		}
	}
	for _, c := range ended[:limit] {
		trimmed[c.name] = c.link
	}
	if len(g.Workers) > 0 {
		keptWorkers := make([]string, 0, len(trimmed))
		for _, name := range g.Workers {
			if _, ok := trimmed[name]; ok {
				keptWorkers = append(keptWorkers, name)
			}
		}
		g.Workers = keptWorkers
	}
	g.WorkerLinks = trimmed
	g.WorkerLinksTrimmed = true
	return g
}

func projectTopics(groups []SuperTopicView, now time.Time, st *State, pending []PendingItem, processing map[string]bool, activity map[string]string, progress map[string]*topicProgress) (topics, threads []SuperTopicView) {
	return projectTopicsWithBusy(groups, now, st, pending, topicBusyFromProcessing(processing), activity, progress)
}

func projectTopicsWithBusy(groups []SuperTopicView, now time.Time, st *State, pending []PendingItem, busy topicBusyMap, activity map[string]string, progress map[string]*topicProgress) (topics, threads []SuperTopicView) {
	pendingByID := make(map[string]PendingItem, len(pending))
	for _, p := range pending {
		pendingByID[p.ID] = p
	}
	timerByTopic := activeWaitingTimersByTopic(st)
	pins := normalizePinnedTopics(st.PinnedTopics)
	closedTopics := normalizeClosedTopics(st.ClosedTopics)
	for _, g := range groups {
		tk := normalizeTopicKey(g.Topic)
		g.Progress = progress[g.RootID]
		g.Pinned = slices.ContainsFunc(pins, func(pin string) bool {
			return strings.EqualFold(pin, g.RootID) || strings.EqualFold(pin, firstNonEmpty(g.Topic, g.Title))
		})
		if timer, ok := timerByTopic[tk]; ok {
			g.HasWaitingTimer = true
			g.WaitingTimerNextRun = &timer.NextRun
		}
		var busySince time.Time
		noteBusy := func(at time.Time) {
			g.RouterBusy = true
			if !at.IsZero() && (busySince.IsZero() || at.Before(busySince)) {
				busySince = at
			}
		}
		if at, ok := busy.byEntry[g.RootID]; ok {
			noteBusy(at)
		}
		g.FocusID = g.LatestID
		for _, id := range g.EntryIDs {
			if at, ok := busy.byEntry[id]; ok {
				noteBusy(at)
			}
			if p, ok := pendingByID[id]; ok {
				g.PendingIDs = append(g.PendingIDs, id)
				kind := "check"
				if p.Kind == "opt" || len(p.Options) > 0 {
					kind = "opt"
				}
				if kind == "opt" || g.PendingKind != "opt" {
					g.PendingKind, g.FocusID = kind, id
				}
			}
		}
		if tk != "" {
			if at, ok := busy.byTopic[tk]; ok {
				noteBusy(at)
			}
		}
		origPreview, origPreviewRole := g.Preview, g.PreviewRole
		if g.PendingKind != "" && g.FocusID != g.LatestID {
			g.Preview, g.PreviewRole = clip(pendingByID[g.FocusID].Summary, 100), "calico"
		}
		for _, name := range g.Workers {
			link := g.WorkerLinks[name]
			if !link.Owns {
				continue
			}
			if at, ok := busy.byWorker[name]; ok {
				noteBusy(at)
			}
			switch activity[name] {
			case workerStatusBlocked, workerStatusError:
				if !g.Stuck {
					g.Stuck, g.FocusID = true, link.EntryID
				}
				g.ActiveWorkers = append(g.ActiveWorkers, name)
			case workerStatusWorking, workerStatusStarting, workerStatusWaiting, workerStatusRetrying:
				g.ActiveWorkers = append(g.ActiveWorkers, name)
			}
		}
		if g.RouterBusy && !busySince.IsZero() {
			sinceCopy := busySince
			g.RouterBusySince = &sinceCopy
		}
		g.Unread = topicUnread(&g, st)
		g.Closed = isTopicClosed(g, closedTopics)
		if g.Closed {
			g.PendingIDs = nil
			g.PendingKind = ""
			g.Unread = false
			g.FocusID = g.LatestID
			g.Preview, g.PreviewRole = origPreview, origPreviewRole
		}
		if g.Topic == "" && g.TotalCount <= 1 && g.PendingKind == "check" && !g.Pinned && len(g.Workers) == 0 && len(g.ActiveWorkers) == 0 && !g.HasWaitingTimer && g.Progress == nil && !g.Stuck && !g.RouterBusy {
			continue
		}
		conversation := g.TotalCount > 1 || g.Topic != ""
		active := !g.Closed && (g.Pinned || (g.RouterBusy && conversation) || g.HasWaitingTimer || len(g.ActiveWorkers) > 0 || g.PendingKind != "" || g.Progress != nil)
		g = trimTopicWorkerLinks(g, superTopicEndedWorkerLinksCap, activity)
		// Keep the historical 24h / recent 200 bounds for quiet notebook rows.
		inWindow := g.fromTail <= superTopicsMinTail || (!g.LatestAt.IsZero() && now.Sub(g.LatestAt) <= superTopicsWindow)
		visible := active || (g.Closed && g.Pinned) || (inWindow && (g.TotalCount >= 3 || g.Topic != "" || g.LatestRole == "calico"))
		if !visible {
			if conversation || len(g.Workers) > 0 {
				threads = append(threads, g)
			}
			continue
		}
		topics = append(topics, g)
	}
	sort.SliceStable(topics, func(i, j int) bool {
		a, b := topics[i], topics[j]
		aPin, bPin := a.Pinned && !a.Closed, b.Pinned && !b.Closed
		if aPin != bPin {
			return aPin
		}
		if a.Closed != b.Closed {
			return !a.Closed
		}
		if !a.LatestAt.Equal(b.LatestAt) {
			return a.LatestAt.After(b.LatestAt)
		}
		return idNum(a.LatestID) > idNum(b.LatestID)
	})
	return topics, threads
}

// findTopic finds the conversation holding entryID, or named rawTopic when
// entryID is empty, the same way the topic drawer opens it (drawerTopic): the
// cached groups first, then the whole conversation across the database. nil
// means not found.
func (sp *Super) findTopic(ctx context.Context, st *State, revision topicRevision, h historySnapshot, entryID, rawTopic string) (*SuperTopicView, error) {
	g, err := sp.drawerTopic(ctx, st, h, sp.topicGroups(ctx, st, revision, h), entryID, normalizeTopicKey(rawTopic))
	if err != nil || len(g.EntryIDs) == 0 {
		return nil, err
	}
	return &g, nil
}

func lookupClosedTopicEntryID(closedTopics map[string]string, topic, rootID string) (string, bool) {
	if len(closedTopics) == 0 {
		return "", false
	}
	if tk := cleanClosedTopicKey(topic); tk != "" {
		if eid, ok := closedTopics[tk]; ok {
			return eid, true
		}
	}
	if rk := cleanClosedTopicKey(rootID); rk != "" {
		if eid, ok := closedTopics[rk]; ok {
			return eid, true
		}
	}
	return "", false
}

// isTopicClosed reports whether g is currently archived in closedTopics without
// having auto-revived via an active worker, waiting timer, or newer message.
func isTopicClosed(g SuperTopicView, closedTopics map[string]string) bool {
	if len(closedTopics) == 0 || len(g.ActiveWorkers) > 0 || g.HasWaitingTimer {
		return false
	}
	archivedID, ok := lookupClosedTopicEntryID(closedTopics, g.Topic, g.RootID)
	if !ok {
		return false
	}
	if archivedID != "" && idNum(g.LatestID) > idNum(archivedID) {
		return false
	}
	return true
}

// reviveClosedTopicLocked removes a closed topic from sp.st.ClosedTopics when
// new activity arrives (force=true for an active worker or waiting timer, or a
// newer main-thread entry with idNum(entryID) > idNum(archivedID)).
// Caller holds sp.mu.
func (sp *Super) reviveClosedTopicLocked(topic, rootID, entryID string, force bool) bool {
	if sp == nil || sp.st == nil || len(sp.st.ClosedTopics) == 0 {
		return false
	}
	changed := false
	tryKey := func(raw string) {
		k := cleanClosedTopicKey(raw)
		if k == "" {
			return
		}
		archivedID, ok := sp.st.ClosedTopics[k]
		if !ok {
			return
		}
		if force || archivedID == "" || (entryID != "" && idNum(entryID) > idNum(archivedID)) {
			delete(sp.st.ClosedTopics, k)
			changed = true
		}
	}
	tryKey(topic)
	tryKey(rootID)
	return changed
}

// reviveClosedTopicForEntryLocked auto-revives any closed topic matched by e's
// effective topic or reply-chain root when idNum(e.ID) > archived entry_id.
// Caller holds sp.mu.
func (sp *Super) reviveClosedTopicForEntryLocked(e *Entry) bool {
	if sp == nil || sp.st == nil || len(sp.st.ClosedTopics) == 0 || e == nil || e.ID == "" {
		return false
	}
	tp := sp.effectiveEntryTopicDisplayLocked(e)
	rootID := e.ID
	seen := map[string]bool{e.ID: true}
	cur := e
	for step := 0; step < 64 && cur != nil && cur.Re != nil && cur.Re.Entry != ""; step++ {
		pid := cur.Re.Entry
		if seen[pid] {
			break
		}
		seen[pid] = true
		next := sp.findEntryLocked(pid)
		if tp != "" && next != nil && topicsConflict(sp.effectiveEntryTopicDisplayLocked(next), tp) {
			break
		}
		rootID = pid
		cur = next
	}
	return sp.reviveClosedTopicLocked(tp, rootID, e.ID, false)
}

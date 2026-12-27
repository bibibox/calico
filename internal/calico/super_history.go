package calico

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"
)

type routerMessageView struct {
	askedAt       time.Time
	askedChat     bool
	retryWasChat  bool
	retries       int
	restored      bool
	launching     bool
	queuedReason  string
	turnTriggers  []string
	pendingAckIDs []string
	blockedIDs    []string
	switchIDs     []string // blocked triggers an engine switch requeues
	deliverAfter  map[string]int64
	delivering    map[string]bool
	missed        map[string]missedHumanEntry
}

func (sp *Super) routerMessageViewLocked() routerMessageView {
	m := routerMessageView{
		askedAt: sp.routerAskedAt, askedChat: sp.routerAskedChat, retryWasChat: sp.routerRetryWasChat,
		retries: sp.routerRetries, restored: sp.routerRestoredTurn != nil, launching: sp.routerLaunching,
		turnTriggers: slices.Clone(sp.routerTurnTriggers), deliverAfter: maps.Clone(sp.routerTurnDeliverAfter),
		delivering: maps.Clone(sp.routerDelivering), missed: maps.Clone(sp.routerMissedEntriesLocked()),
	}
	for _, ack := range sp.routerPendingAck {
		m.pendingAckIDs = append(m.pendingAckIDs, ack.TriggerIDs...)
	}
	m.switchIDs = slices.Clone(sp.routerBlockedTriggersLocked())
	authBlocked := sp.routerErr != nil && sp.routerErr.Code == "auth"
	if authBlocked {
		m.blockedIDs = m.switchIDs
	}
	switch {
	case sp.st.Settings.Paused:
		m.queuedReason = "paused"
	case authBlocked:
		m.queuedReason = "auth"
	case sp.hubUpdating:
		m.queuedReason = "updating"
	case sp.handoverBusyLocked() || sp.dream != nil:
		m.queuedReason = "rotating"
	}
	return m
}

func cloneHistoryEntry(e *Entry) *Entry {
	cp := cloneEntry(e)
	cp.feishuOriginChain = slices.Clone(e.feishuOriginChain)
	return cp
}

// Only copy the working-set fields used to build the message and topic views.
func (sp *Super) snapshotMessagesLocked() (*State, map[string]*Entry) {
	st := &State{
		Entries: make([]*Entry, len(sp.st.Entries)), Triggers: make([]*Trigger, len(sp.st.Triggers)),
		Workers: make(map[string]*Worker, len(sp.st.Workers)), Timers: make([]*Timer, len(sp.st.Timers)),
		Pinned: slices.Clone(sp.st.Pinned), PinnedTopics: slices.Clone(sp.st.PinnedTopics), ClosedTopics: maps.Clone(sp.st.ClosedTopics), LastReadEntryID: sp.st.LastReadEntryID,
		PendingIDs: slices.Clone(sp.st.PendingIDs), Dismissed: maps.Clone(sp.st.Dismissed),
		offWindowAcks: maps.Clone(sp.st.offWindowAcks), readAhead: sp.st.readAhead, topicReads: sp.st.topicReads,
	}
	for i, e := range sp.st.Entries {
		if e != nil {
			st.Entries[i] = cloneHistoryEntry(e)
		}
	}
	for i, t := range sp.st.Triggers {
		if t != nil {
			cp := *t
			cp.Targets = slices.Clone(t.Targets)
			st.Triggers[i] = &cp
		}
	}
	for name, w := range sp.st.Workers {
		if w != nil {
			st.Workers[name] = &Worker{ID: w.ID, Name: w.Name, Label: w.Label, Topic: w.Topic, OriginEntry: w.OriginEntry,
				Thread: w.Thread, Ended: w.Ended, Stopped: w.Stopped, Hibernating: w.Hibernating, CreatedAt: w.CreatedAt, ReportAt: w.ReportAt, Status: w.Status}
		}
	}
	for i, t := range sp.st.Timers {
		if t != nil {
			st.Timers[i] = &Timer{Enabled: t.Enabled, Thread: t.Thread, Spec: t.Spec, Topic: t.Topic, For: t.For, NextRun: t.NextRun}
		}
	}
	cached := make(map[string]*Entry, len(sp.entryCache))
	for id, e := range sp.entryCache {
		if e != nil {
			cached[id] = cloneHistoryEntry(e)
		}
	}
	return st, cached
}

type historySnapshot struct {
	entries  map[string]*Entry
	triggers map[string]*Trigger
}

func indexHistory(st *State, cached map[string]*Entry) historySnapshot {
	h := historySnapshot{entries: make(map[string]*Entry, len(st.Entries)+len(cached)), triggers: make(map[string]*Trigger, len(st.Triggers))}
	maps.Copy(h.entries, cached)
	for _, e := range st.Entries {
		if e != nil {
			h.entries[e.ID] = e
		}
	}
	for _, t := range st.Triggers {
		if t != nil {
			h.triggers[t.ID] = t
		}
	}
	return h
}

func (h historySnapshot) reader(workers map[string]*Worker) messageHistory {
	entry := func(id string) *Entry { return h.entries[id] }
	return messageHistory{
		entry: entry, trigger: func(id string) *Trigger { return h.triggers[id] },
		topic: func(e *Entry) string { return effectiveEntryTopicDisplay(e, workers, entry) },
	}
}

// Load only rows absent from the captured working set. A nil map value records
// a missing ID for the duration of the read. Batches bound SQLite parameters.
func loadHistoryRows[T any](ctx context.Context, db *sql.DB, query string, ids []string, rowsByID map[string]*T, scan func(*sql.Rows) (string, *T, error)) error {
	if db == nil {
		return nil
	}
	var missing []string
	for _, id := range ids {
		if _, found := rowsByID[id]; id != "" && !found {
			rowsByID[id] = nil
			missing = append(missing, id)
		}
	}
	for batch := range slices.Chunk(missing, 400) {
		args := make([]any, len(batch))
		for i, id := range batch {
			args[i] = id
		}
		rows, err := db.QueryContext(ctx, query+"("+strings.Repeat("?,", len(args)-1)+"?)", args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			id, row, err := scan(rows)
			if err != nil {
				rows.Close()
				return err
			}
			if row != nil {
				rowsByID[id] = row
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (h historySnapshot) loadTriggers(ctx context.Context, db *sql.DB, ids []string) error {
	return loadHistoryRows(ctx, db, "SELECT id, data FROM triggers WHERE id IN ", ids, h.triggers,
		func(rows *sql.Rows) (string, *Trigger, error) {
			var id, data string
			if err := rows.Scan(&id, &data); err != nil {
				return id, nil, err
			}
			var t Trigger
			if json.Unmarshal([]byte(data), &t) != nil {
				return id, nil, nil
			}
			return id, &t, nil
		})
}

func (h historySnapshot) loadEntries(ctx context.Context, db *sql.DB, ids []string, acks map[string]bool) error {
	return loadHistoryRows(ctx, db, "SELECT id, data, source_label, source_url, source_handoff FROM entries WHERE id IN ", ids, h.entries,
		func(rows *sql.Rows) (string, *Entry, error) {
			var id, data, label, url string
			var handoff int
			if err := rows.Scan(&id, &data, &label, &url, &handoff); err != nil {
				return id, nil, err
			}
			e, ok := hydrateEntryRow(data, label, url, handoff)
			if ok {
				if ack, found := acks[id]; found {
					e.SilentAck = ack
				}
			}
			return id, e, nil
		})
}

// Walk the same quote and worker origin links used to resolve topics. Read each
// level in a batch so a cold page avoids a query per pin or pending item.
func (h historySnapshot) loadEntryLinks(ctx context.Context, db *sql.DB, st *State, roots []string) error {
	if db == nil {
		return nil
	}
	seen := make(map[string]bool, len(roots))
	for depth := 0; len(roots) > 0 && depth <= 64; depth++ {
		if err := h.loadEntries(ctx, db, roots, st.offWindowAcks); err != nil {
			return err
		}
		var next []string
		for _, id := range roots {
			e := h.entries[id]
			if seen[id] || e == nil {
				continue
			}
			seen[id] = true
			// Pair an in-place reply with its card even when it has a topic.
			if e.InPlace && e.Re != nil {
				next = append(next, e.Re.Entry)
			}
			// Follow superseded By chains so timer anchors resolve off-window cards.
			if e.Pick != nil && e.Pick.State == PickStateSuperseded && e.Pick.By != "" {
				next = append(next, e.Pick.By)
			}
			if cleanTopic(e.Topic) != "" {
				continue
			}
			if e.Re != nil {
				next = append(next, e.Re.Entry)
				if w := st.Workers[strings.TrimSpace(e.Re.Worker)]; workerIDMatches(w, e.Re.WorkerID) && cleanTopic(w.Topic) == "" {
					next = append(next, strings.TrimSpace(w.OriginEntry))
				}
			}
			if e.Role == "event" && isWorkerEntryRef(e.Ref) {
				if w := st.Workers[strings.TrimSpace(e.Ref)]; workerIDMatches(w, e.WorkerID) && cleanTopic(w.Topic) == "" {
					next = append(next, strings.TrimSpace(w.OriginEntry))
				}
			}
			next = append(next, e.feishuOriginChain...)
		}
		roots = next
	}
	return nil
}

func (m routerMessageView) loadHistory(ctx context.Context, db *sql.DB, st *State, h historySnapshot) error {
	if db == nil {
		return nil
	}
	ids := slices.Concat(m.turnTriggers, m.pendingAckIDs, m.blockedIDs)
	for id := range m.delivering {
		ids = append(ids, id)
	}
	if err := h.loadTriggers(ctx, db, ids); err != nil {
		return err
	}
	roots := append(pendingHistoryRoots(st), st.Pinned...)
	for id := range m.missed {
		roots = append(roots, id)
	}
	for _, id := range ids {
		if t := h.triggers[id]; t != nil && t.Source == "chat" {
			roots = append(roots, chatTriggerEntryID(t))
		}
	}
	for _, t := range st.Triggers {
		if t != nil && t.Status == "queued" && t.Source == "chat" {
			roots = append(roots, chatTriggerEntryID(t))
		}
	}

	return h.loadEntryLinks(ctx, db, st, roots)
}

func pendingHistoryRoots(st *State) []string {
	roots := slices.Clone(st.PendingIDs)
	for _, e := range st.Entries {
		if e != nil && e.Role == "calico" && (e.Check || len(e.Options) > 0) && e.Pick == nil && !st.Dismissed[e.ID] {
			roots = append(roots, e.ID)
		}
	}
	for _, t := range st.Timers {
		if t != nil && t.Enabled {
			if fid := normalizeEntryIDToken(t.For); fid != "" {
				roots = append(roots, fid)
			}
		}
	}
	return roots
}

// Reconcile an interrupted turn using cold rows loaded outside Super.mu. The
// checkpoint stays active if the read fails or the turn changes during it.
func (sp *Super) reconcileRouterPresence(ctx context.Context, live map[string]liveAgent, localOK bool, now time.Time) {
	if !localOK {
		return
	}
	ra, alive := live[routerName]
	sp.mu.Lock()
	restored := sp.routerRestoredTurn
	if restored != nil && alive && sameRouterTurnSession(restored.Session, restored.PaneID, ra) {
		sp.reconcileRestoredRouterTurnWithHistoryLocked(live, localOK, now, messageHistory{})
		sp.mu.Unlock()
		return
	}
	if restored == nil && (alive || sp.routerNetRebuildPendingLocked() || sp.routerLaunching || sp.handoverBusyLocked() || sp.dream != nil ||
		sp.hubUpdating || len(sp.routerDelivering) > 0 ||
		(sp.routerAskedAt.IsZero() && !sp.routerRetrying && len(sp.routerPendingAck) == 0)) {
		sp.mu.Unlock()
		return
	}
	ids := sp.routerRecoveryTriggerIDsLocked()
	if len(ids) == 0 && restored == nil {
		sp.mu.Unlock()
		return
	}
	asked := sp.routerAskedAt
	st, cached := sp.snapshotMessagesLocked()
	revision := sp.st.ChatRevision
	sp.mu.Unlock()

	known := indexHistory(st, cached)
	if err := known.loadTurnHistory(ctx, sp.readDB(), st, ids); err != nil {
		return
	}

	sp.mu.Lock()
	if sp.routerRestoredTurn != restored || sp.routerAskedAt != asked || !slices.Equal(ids, sp.routerRecoveryTriggerIDsLocked()) {
		sp.mu.Unlock()
		return
	}
	// A chat deletion can run while cold rows are being loaded. Avoid reusing
	// rows captured before it committed.
	if sp.st.ChatRevision != revision {
		sp.mu.Unlock()
		return
	}
	history := sp.mergeTurnHistoryLocked(known)
	before := sp.dirtyGen
	var crashGuard *instructionsGuardSnapshot
	if localOK && !alive && sp.routerRestoredTurn == nil && !sp.routerNetRebuildPendingLocked() &&
		!sp.routerLaunching && !sp.handoverBusyLocked() && sp.dream == nil && !sp.hubUpdating && len(sp.routerDelivering) == 0 &&
		(!sp.routerAskedAt.IsZero() || sp.routerRetrying || len(sp.routerPendingAck) > 0) {
		crashGuard = sp.takeInstructionsGuardLocked()
	}
	sp.reconcileRestoredRouterTurnWithHistoryLocked(live, localOK, now, history)
	sp.reconcileCrashedRouterTurnWithHistoryLocked(alive, localOK, now, history)
	changed := sp.dirtyGen != before
	sp.mu.Unlock()
	sp.enforceInstructionsGuard(crashGuard)
	if changed {
		sp.flush()
	}
}

func (sp *Super) mergeTurnHistoryLocked(history historySnapshot) messageHistory {
	current := indexHistory(sp.st, sp.entryCache)
	mergeMissingHistory(current.entries, history.entries)
	mergeMissingHistory(current.triggers, history.triggers)
	for id, ack := range sp.st.offWindowAcks {
		if e := current.entries[id]; e != nil {
			e.SilentAck = ack
		}
	}
	return current.reader(sp.st.Workers)
}

func mergeMissingHistory[T any](live, history map[string]*T) {
	for id, row := range history {
		if live[id] == nil && row != nil {
			live[id] = row
		}
	}
}

func (sp *Super) routerRecoveryTriggerIDsLocked() []string {
	ids := slices.Clone(sp.routerTurnTriggers)
	for _, ack := range sp.routerPendingAck {
		ids = append(ids, ack.TriggerIDs...)
	}
	return ids
}

func (h historySnapshot) loadTurnHistory(ctx context.Context, db *sql.DB, st *State, ids []string) error {
	if err := h.loadTriggers(ctx, db, ids); err != nil {
		return err
	}
	var roots []string
	for _, id := range ids {
		if t := h.triggers[id]; t != nil && t.Source == "chat" {
			roots = append(roots, chatTriggerEntryID(t))
		}
	}
	return h.loadEntryLinks(ctx, db, st, roots)
}

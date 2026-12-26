package calico

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"
)

// humanWriteTimeout exceeds openDB's 5s busy_timeout with margin for execution
// and commit so brief contention does not starve foreground human writes.
const humanWriteTimeout = 6 * time.Second

type humanWrite struct {
	entries   map[string]*Entry
	approvals map[string]*approvalToken
	threads   map[string]*Thread
	timers    map[string]*Timer
	triggers  []*Trigger
	origin    *FeishuOriginRecord
	cardID    string
}

type humanKey struct {
	source string
	id     string
	at     time.Time
}

func (sp *Super) lockHumanWrite() func() {
	sp.flushMu.Lock()
	sp.mu.Lock()
	return sync.OnceFunc(func() {
		sp.mu.Unlock()
		sp.flushMu.Unlock()
	})
}

// stageHumanWriteLocked runs the existing chat and decision rules on private
// copies. It leaves the live working set untouched until the transaction commits.
func (sp *Super) stageHumanWriteLocked() *Super {
	st := &State{
		Seq: sp.st.Seq, Settings: sp.st.Settings,
		Triggers: sp.st.Triggers,
		Entries:  make([]*Entry, len(sp.st.Entries), len(sp.st.Entries)+1),
		Threads:  maps.Clone(sp.st.Threads), Workers: sp.st.Workers,
		Timers: make([]*Timer, len(sp.st.Timers)),
		Pinned: sp.st.Pinned, ClosedTopics: maps.Clone(sp.st.ClosedTopics), PendingIDs: slices.Clone(sp.st.PendingIDs),
		Dismissed: maps.Clone(sp.st.Dismissed), LastReadEntryID: sp.st.LastReadEntryID, readAhead: sp.st.readAhead,
		offWindowAcks: maps.Clone(sp.st.offWindowAcks), routerKV: maps.Clone(sp.st.routerKV),
	}
	for i, e := range sp.st.Entries {
		if e != nil {
			cp := *e
			st.Entries[i] = &cp // the decision rules replace Pick instead of editing it in place
		}
	}
	for i, t := range sp.st.Timers {
		if t != nil {
			st.Timers[i] = cloneTimer(t)
		}
	}
	next := &Super{
		st: st, db: sp.db, nowFn: sp.nowFn,
		routerRuntime: routerRuntime{
			routerMissed: maps.Clone(sp.routerMissed), routerMissedLoaded: sp.routerMissedLoaded,
			routerBlockedTriggers: sp.routerBlockedTriggers, routerBlockedLoaded: sp.routerBlockedLoaded,
		},
		dreamHandover: dreamHandover{
			dreamSkills: sp.dreamSkills, dreamSkillsLoaded: sp.dreamSkillsLoaded,
		},
		deliveryQueue: deliveryQueue{
			entryCache:     make(map[string]*Entry, len(sp.entryCache)),
			approvalLoaded: sp.approvalLoaded, approvalTokens: make(map[string]*approvalToken, len(sp.approvalTokens)),
			notifyBuf:  slices.Clone(sp.notifyBuf),
			humanWrite: &humanWrite{entries: map[string]*Entry{}, approvals: map[string]*approvalToken{}, threads: map[string]*Thread{}, timers: map[string]*Timer{}},
		},
	}
	for id, e := range sp.entryCache {
		if e != nil {
			cp := *e
			next.entryCache[id] = &cp
		}
	}
	for tok, rec := range sp.approvalTokens {
		if rec != nil {
			cp := *rec
			next.approvalTokens[tok] = &cp
		}
	}
	return next
}

// queueHumanLocked records the linked trigger and thread on a candidate
// created by stageHumanWriteLocked.
func (sp *Super) queueHumanLocked(thread, from, text, target, entryID string) *Trigger {
	t := sp.newTriggerLocked("chat", thread, from, text, "", target, entryID)
	t.ID = sp.st.nextID("t")
	h := sp.humanWrite
	th := h.threads[thread]
	if th == nil {
		th = &Thread{ID: thread, Subscribers: []string{}, Triggers: []string{}}
		if live := sp.st.Threads[thread]; live != nil {
			*th = *live
			th.Triggers = slices.Clone(live.Triggers)
		}
		h.threads[thread] = th
	}
	th.LastAt = t.At
	th.Triggers = append(th.Triggers, t.ID)
	h.triggers = append(h.triggers, t)
	return t
}

func (sp *Super) appendHumanLocked(e *Entry) {
	e.ID = sp.st.nextID("e")
	e.At = time.Now()
	sp.st.Entries = append(sp.st.Entries, e)
	if entryInThread(e, mainThread) && (e.Role == "user" || e.Role == "calico") {
		sp.reviveClosedTopicForEntryLocked(e)
	}
}

func humanKeyExists(ctx context.Context, db *sql.DB, key humanKey) (bool, error) {
	if db == nil || key.source == "" || key.id == "" {
		return false, nil
	}
	var found bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM integration_dedup WHERE source=? AND dedup_key=?)", key.source, key.id).Scan(&found)
	return found, err
}

func (sp *Super) saveHumanWrite(ctx context.Context, next *Super, key humanKey) (bool, error) {
	if sp.db == nil {
		return true, nil
	}
	return withSQLiteWrite(ctx, sp.db, humanWriteTimeout, func(tx sqlExecer) (bool, error) {
		return sp.writeHumanReceipt(tx, next, key)
	})
}

func (sp *Super) writeHumanReceipt(tx sqlExecer, next *Super, key humanKey) (bool, error) {
	if key.source != "" && key.id != "" {
		ok, err := insertDedupRow(tx, key.source, key.id, key.at)
		if err != nil || !ok {
			return false, err
		}
	}
	h := next.humanWrite
	if h.cardID != "" {
		var resolved bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM integration_messages WHERE entry_id=? AND kind=? AND resolved=1)", h.cardID, key.source).Scan(&resolved); err != nil || resolved {
			return false, err
		}
		if _, err := resolveIntegrationMessage(tx, h.cardID, key.source); err != nil {
			return false, err
		}
	}
	if h.origin != nil {
		if err := writeFeishuOrigin(tx, *h.origin); err != nil {
			return false, fmt.Errorf("save human message origin: %w", err)
		}
	}
	pinned := next.pinnedSetLocked()
	for _, e := range next.st.Entries[len(sp.st.Entries):] {
		if err := writeEntryWithSearch(tx, insertEntrySQL, e, pinned); err != nil {
			return false, fmt.Errorf("insert human entry: %w", err)
		}
		for _, doc := range searchDocsForEntryFiles(e) {
			if err := upsertSearchDoc(tx, doc); err != nil {
				return false, fmt.Errorf("index human attachment: %w", err)
			}
		}
	}
	for _, e := range h.entries {
		if err := writeEntryWithSearch(tx, upsertEntrySQL, e, pinned); err != nil {
			return false, fmt.Errorf("update human entry: %w", err)
		}
	}
	for _, t := range h.triggers {
		raw, err := json.Marshal(t)
		if err != nil {
			return false, err
		}
		if err := execOneChangedRow(tx, insertTriggerSQL, t.ID, idNum(t.ID), t.At.Unix(), t.Status, t.Source, t.Thread, string(raw)); err != nil {
			return false, fmt.Errorf("insert human trigger: %w", err)
		}
	}
	for _, th := range h.threads {
		if sp.st.Threads[th.ID] == nil {
			// The startup working set only has the most recently used threads.
			var raw string
			var old Thread
			err := tx.QueryRow("SELECT data FROM threads WHERE id=?", th.ID).Scan(&raw)
			if err == nil {
				if err := json.Unmarshal([]byte(raw), &old); err != nil {
					return false, fmt.Errorf("decode human thread: %w", err)
				}
				th.Title = old.Title
				th.Subscribers = old.Subscribers
				th.Triggers = append(old.Triggers, th.Triggers...)
			} else if err != sql.ErrNoRows {
				return false, fmt.Errorf("read human thread: %w", err)
			}
		}
		raw, err := json.Marshal(th)
		if err != nil {
			return false, err
		}
		if err := execOneChangedRow(tx, upsertThreadSQL, th.ID, th.LastAt.Unix(), string(raw)); err != nil {
			return false, fmt.Errorf("update human thread: %w", err)
		}
		if err := upsertSearchDoc(tx, searchDocForThread(th)); err != nil {
			return false, err
		}
	}
	for _, rec := range h.approvals {
		if err := writeApprovalToken(tx, rec); err != nil {
			return false, fmt.Errorf("update human approval: %w", err)
		}
	}
	for _, tm := range h.timers {
		raw, err := json.Marshal(tm)
		if err != nil {
			return false, err
		}
		if _, err := tx.Exec(`INSERT INTO timers(id,data) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data`, tm.ID, string(raw)); err != nil {
			return false, fmt.Errorf("update linked timer: %w", err)
		}
	}
	if len(h.triggers) > 0 {
		if err := execOneChangedRow(tx, upsertKVSQL, "seq", strconv.Itoa(next.st.Seq)); err != nil {
			return false, err
		}
		if !slices.Equal(next.st.PendingIDs, sp.st.PendingIDs) || !maps.Equal(next.st.Dismissed, sp.st.Dismissed) {
			if err := saveHumanPending(tx, next.st); err != nil {
				return false, err
			}
		}
		for _, key := range []string{kvRouterMissedEntriesKey, kvRouterBlockedTriggersKey, dreamSkillSuggestionsKVKey} {
			if raw, ok := next.st.routerKV[key]; ok && raw != sp.st.routerKV[key] {
				var err error
				if raw == "" {
					_, err = tx.Exec("DELETE FROM kv WHERE k=?", key)
				} else {
					_, err = tx.Exec(upsertKVSQL, key, raw)
				}
				if err != nil {
					return false, err
				}
			}
		}
		if next.st.LastReadEntryID != sp.st.LastReadEntryID {
			if err := writeChatRead(tx, next.st.LastReadEntryID, next.st.readAhead); err != nil {
				return false, err
			}
		}
	}
	if !maps.Equal(next.st.ClosedTopics, sp.st.ClosedTopics) {
		raw, err := json.Marshal(normalizeClosedTopics(next.st.ClosedTopics))
		if err != nil {
			return false, err
		}
		if err := execOneChangedRow(tx, upsertKVSQL, "closed_topics", string(raw)); err != nil {
			return false, err
		}
	}
	return true, nil
}

func saveHumanPending(tx sqlExecer, st *State) error {
	dismissed := make([]string, 0, len(st.Dismissed))
	for id, on := range st.Dismissed {
		if on && id != "" {
			dismissed = append(dismissed, id)
		}
	}
	slices.Sort(dismissed)
	pending := st.PendingIDs
	if pending == nil {
		pending = []string{}
	}
	for key, ids := range map[string][]string{"pending_ids": pending, "dismissed": dismissed} {
		raw, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		if err := execOneChangedRow(tx, upsertKVSQL, key, string(raw)); err != nil {
			return err
		}
	}
	return nil
}

// The caller holds flushMu then mu through durable commit and publication.
// Preserve pointers already handed to the scheduler and existing entry callers.
func (sp *Super) commitHumanWriteLocked(ctx context.Context, next *Super, key humanKey) (bool, error) {
	if next.st.LastReadEntryID != sp.st.LastReadEntryID {
		next.st.readAhead = readAfter(next.st.readAhead, next.st.LastReadEntryID)
	}
	ok, err := sp.saveHumanWrite(ctx, next, key)
	if err != nil || !ok {
		return false, err
	}
	h := next.humanWrite
	for _, e := range sp.st.Entries {
		if e == nil {
			continue
		}
		if cp := h.entries[e.ID]; cp != nil {
			e.Pick = cp.Pick
			e.SilentAck = cp.SilentAck
		}
	}
	sp.st.Entries = append(sp.st.Entries, next.st.Entries[len(sp.st.Entries):]...)
	sp.st.Triggers = append(sp.st.Triggers, h.triggers...)
	maps.Copy(sp.st.Threads, h.threads)
	if len(h.timers) > 0 {
		for _, t := range sp.st.Timers {
			if t == nil {
				continue
			}
			if upd := h.timers[t.ID]; upd != nil {
				t.Enabled = upd.Enabled
				t.For = upd.For
				t.Runs = cloneTimerRuns(upd.Runs)
			}
		}
	}
	sp.st.PendingIDs, sp.st.Dismissed = next.st.PendingIDs, next.st.Dismissed
	sp.st.ClosedTopics = next.st.ClosedTopics
	sp.st.Seq, sp.st.LastReadEntryID, sp.st.readAhead = next.st.Seq, next.st.LastReadEntryID, next.st.readAhead
	sp.st.routerKV, sp.st.offWindowAcks = next.st.routerKV, next.st.offWindowAcks
	sp.dreamSkills, sp.dreamSkillsLoaded = next.dreamSkills, next.dreamSkillsLoaded
	sp.routerMissed, sp.routerMissedLoaded = next.routerMissed, next.routerMissedLoaded
	sp.routerBlockedTriggers, sp.routerBlockedLoaded = next.routerBlockedTriggers, next.routerBlockedLoaded
	sp.entryCache, sp.notifyBuf = next.entryCache, next.notifyBuf
	sp.approvalLoaded, sp.approvalTokens = next.approvalLoaded, next.approvalTokens
	if sp.saved != nil {
		// Invalidate previously flushed values which this receipt overwrote.
		for id := range h.entries {
			delete(sp.saved.entries, id)
			delete(sp.saved.search, "entry:"+id)
		}
		for id := range h.threads {
			delete(sp.saved.threads, id)
			delete(sp.saved.search, "thread:"+id)
		}
		for id := range h.timers {
			delete(sp.saved.timers, id)
		}
		for _, key := range []string{"seq", "pending_ids", "dismissed", "closed_topics", "last_read_entry_id", kvRouterMissedEntriesKey, kvRouterBlockedTriggersKey, dreamSkillSuggestionsKVKey} {
			delete(sp.saved.kv, key)
		}
	}
	sp.changedLocked()
	return true, nil
}

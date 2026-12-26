package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	kvRouterMissedEntriesKey = "router_missed_entries"
	kvRouterActiveTurnKey    = "router_active_turn"
	maxRouterMissedEntries   = 64
	routerMissedMaxAge       = 7 * 24 * time.Hour
)

// MsgStateView describes the live lifecycle status of an unclosed human
// chat:main message (or resolved decision receipt). Closed/replied messages
// are omitted completely from snapshots.
type MsgStateView struct {
	State  string    `json:"state"`            // "queued" | "processing" | "missed"
	Reason string    `json:"reason,omitempty"` // queued: paused|rotating|auth; processing: retrying; missed: error|interrupted|restart|quota|region
	Since  time.Time `json:"since,omitempty"`
	Switch bool      `json:"switch,omitempty"` // missed: still blocked, so an engine switch continues it
}

type missedHumanEntry struct {
	EntryID   string    `json:"entry_id"`
	TriggerID string    `json:"trigger_id,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	At        time.Time `json:"at"`
}

type routerActiveTurnCheckpoint struct {
	AskedAt      time.Time              `json:"asked_at"`
	PaneID       string                 `json:"pane_id,omitempty"`
	Session      string                 `json:"session,omitempty"`
	PreUserCnt   int                    `json:"pre_user_cnt,omitempty"`
	Triggers     []string               `json:"triggers"`
	DeliverAfter map[string]int64       `json:"deliver_after,omitempty"`
	Delivery     *routerDeliveryAttempt `json:"delivery,omitempty"`
	hotRestart   bool
}

// routerDeliveryAttempt reserves the queued triggers of a single prompt across
// process exit. It is replaced by the delivered turn in the post-send commit.
type routerDeliveryAttempt struct {
	At           time.Time `json:"at"`
	PaneID       string    `json:"pane_id,omitempty"`
	Kind         string    `json:"kind"`
	Session      string    `json:"session,omitempty"`
	PreUserCnt   int       `json:"pre_user_cnt,omitempty"`
	Triggers     []string  `json:"triggers"`
	DeliverAfter int64     `json:"deliver_after,omitempty"`
	NewTurn      bool      `json:"new_turn,omitempty"`
}

var (
	errMsgNotFound = errors.New("entry not found")
	errMsgNotHuman = errors.New("entry is not a resendable human message")
	errMsgNotAcked = errors.New("entry is not silently absorbed")
)

func cloneDeliverAfter(src map[string]int64) map[string]int64 {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]int64, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func isHumanActionableEntry(e *Entry) bool {
	if e == nil || e.ID == "" || normalizeThreadID(e.Thread) != mainThread {
		return false
	}
	if e.Role == "user" {
		return true
	}
	return e.Role == "calico" && e.Pick != nil && (e.Pick.State == "picked" || e.Pick.State == "custom")
}

// pairedInPlaceCardIDLocked returns the option card entry ID paired with an
// in-place user reply, or "" when e is not an in-place option note.
func (sp *Super) pairedInPlaceCardIDLocked(e *Entry) string {
	if sp == nil {
		return ""
	}
	return pairedInPlaceCardID(e, sp.findEntryLocked)
}

func pairedInPlaceCardID(e *Entry, entry func(string) *Entry) string {
	if e == nil || e.Role != "user" || !e.InPlace || e.Re == nil {
		return ""
	}
	cid := strings.TrimSpace(e.Re.Entry)
	if cid == "" {
		return ""
	}
	card := entry(cid)
	if card != nil && card.Role == "calico" && card.Pick != nil && card.Pick.InPlace &&
		(card.Pick.State == "picked" || card.Pick.State == "custom") {
		return card.ID
	}
	return ""
}

// resolveHumanTargetEntryLocked maps either a user entry or an in-place option
// card receipt back to the canonical entry ID that owns its trigger.
func (sp *Super) resolveHumanTargetEntryLocked(entryID string) (*Entry, *Entry) {
	return resolveHumanTargetEntry(sp.st.Entries, entryID, sp.findEntryLocked)
}

func resolveHumanTargetEntry(entries []*Entry, entryID string, entry func(string) *Entry) (*Entry, *Entry) {
	e := entry(entryID)
	if e == nil {
		return nil, nil
	}
	if e.Role == "user" {
		if cid := pairedInPlaceCardID(e, entry); cid != "" {
			return e, entry(cid)
		}
		return e, nil
	}
	if e.Role == "calico" && e.Pick != nil && e.Pick.InPlace && e.Pick.State == "custom" {
		for i := len(entries) - 1; i >= 0; i-- {
			u := entries[i]
			if u != nil && u.Role == "user" && u.InPlace && u.Re != nil && strings.TrimSpace(u.Re.Entry) == e.ID {
				return u, e
			}
		}
	}
	return e, nil
}

// ---------------------------------------------------------------- persistence

// Stage Router KV writes under mu for the next SQLite snapshot. An empty value
// deletes the key. flushMu orders these snapshots with all other state flushes.
func (sp *Super) setRouterKVLocked(key, value string) {
	if sp.db == nil || sp.st == nil {
		return
	}
	if current, ok := sp.st.routerKV[key]; ok && current == value {
		return
	}
	if sp.st.routerKV == nil {
		sp.st.routerKV = make(map[string]string)
	}
	sp.st.routerKV[key] = value
	sp.markDirtyLocked()
}

func (sp *Super) stageSilentAckLocked(e *Entry, ack bool) {
	if e == nil || e.SilentAck == ack {
		return
	}
	e.SilentAck = ack
	if _, ok := sp.entryCache[e.ID]; ok {
		sp.entryCache[e.ID] = cloneEntry(e)
	}
	sp.markDirtyLocked()
	for _, live := range sp.st.Entries {
		if live == e {
			return
		}
	}
	if sp.st.offWindowAcks == nil {
		sp.st.offWindowAcks = make(map[string]bool)
	}
	sp.st.offWindowAcks[e.ID] = ack
}

func (sp *Super) applyPendingSilentAckLocked(e *Entry) {
	if ack, ok := sp.st.offWindowAcks[e.ID]; ok {
		e.SilentAck = ack
	}
}

func (sp *Super) clearSilentAckLocked(e *Entry) {
	if e == nil || !e.SilentAck {
		return
	}
	if sp.humanWrite == nil {
		if _, pending := sp.st.offWindowAcks[e.ID]; pending {
			sp.stageSilentAckLocked(e, false)
			return
		}
	} else {
		delete(sp.st.offWindowAcks, e.ID)
	}
	e.SilentAck = false
	sp.persistEntryMutationLocked(e)
	sp.markDirtyLocked()
}

func (sp *Super) routerMissedEntriesLocked() map[string]missedHumanEntry {
	if sp == nil {
		return nil
	}
	if !sp.routerMissedLoaded && sp.st != nil {
		sp.routerMissedLoaded = true
		var list []missedHumanEntry
		if json.Unmarshal([]byte(sp.st.routerKV[kvRouterMissedEntriesKey]), &list) == nil && len(list) > 0 {
			m := make(map[string]missedHumanEntry, len(list))
			now := sp.now()
			for _, item := range list {
				id := strings.TrimSpace(item.EntryID)
				if id == "" {
					continue
				}
				if !item.At.IsZero() && now.Sub(item.At) > routerMissedMaxAge {
					continue
				}
				item.EntryID = id
				m[id] = item
			}
			if len(m) > 0 {
				sp.routerMissed = m
			}
		}
	}
	return sp.routerMissed
}

func (sp *Super) saveRouterMissedEntriesLocked() {
	if sp == nil {
		return
	}
	sp.routerMissedLoaded = true
	now := sp.now()
	list := make([]missedHumanEntry, 0, len(sp.routerMissed))
	for id, item := range sp.routerMissed {
		if id == "" {
			delete(sp.routerMissed, id)
			continue
		}
		if !item.At.IsZero() && now.Sub(item.At) > routerMissedMaxAge {
			delete(sp.routerMissed, id)
			continue
		}
		list = append(list, item)
	}
	if len(list) == 0 {
		sp.routerMissed = nil
		sp.setRouterKVLocked(kvRouterMissedEntriesKey, "")
		return
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].At.Equal(list[j].At) {
			return list[i].At.Before(list[j].At)
		}
		return idNum(list[i].EntryID) < idNum(list[j].EntryID)
	})
	if len(list) > maxRouterMissedEntries {
		dropped := list[:len(list)-maxRouterMissedEntries]
		for _, d := range dropped {
			delete(sp.routerMissed, d.EntryID)
		}
		list = list[len(list)-maxRouterMissedEntries:]
	}
	if b, err := json.Marshal(list); err == nil {
		sp.setRouterKVLocked(kvRouterMissedEntriesKey, string(b))
	}
}

func (sp *Super) clearMissedEntryLocked(entryID string) bool {
	if sp == nil {
		return false
	}
	return sp.clearMissedEntryWithLookupLocked(entryID, sp.findEntryLocked)
}

func (sp *Super) clearMissedEntryWithLookupLocked(entryID string, entry func(string) *Entry) bool {
	entryID = strings.TrimSpace(entryID)
	if entryID == "" {
		return false
	}
	m := sp.routerMissedEntriesLocked()
	if len(m) == 0 {
		return false
	}
	removed := false
	drop := func(id string) {
		if id != "" {
			if _, ok := m[id]; ok {
				delete(m, id)
				removed = true
			}
		}
	}
	drop(entryID)
	if primary, paired := resolveHumanTargetEntry(sp.st.Entries, entryID, entry); primary != nil {
		drop(primary.ID)
		if paired != nil {
			drop(paired.ID)
		}
	}
	if removed {
		sp.saveRouterMissedEntriesLocked()
	}
	return removed
}

func (sp *Super) clearMissedForTriggersLocked(triggerIDs []string) bool {
	return sp.clearMissedForTriggersWithHistoryLocked(triggerIDs, sp.messageHistoryLocked())
}

func (sp *Super) clearMissedForTriggersWithHistoryLocked(triggerIDs []string, history messageHistory) bool {
	if sp == nil || len(triggerIDs) == 0 || len(sp.routerMissedEntriesLocked()) == 0 {
		return false
	}
	cleared := false
	for _, tid := range triggerIDs {
		t := history.trigger(strings.TrimSpace(tid))
		if t == nil || t.Source != "chat" {
			continue
		}
		if eid := chatTriggerEntryID(t); eid != "" {
			if sp.clearMissedEntryWithLookupLocked(eid, history.entry) {
				cleared = true
			}
		}
	}
	return cleared
}

func (sp *Super) saveActiveTurnCheckpointLocked() {
	if sp.routerAskedAt.IsZero() || len(sp.routerTurnTriggers) == 0 {
		sp.clearActiveTurnCheckpointLocked()
		return
	}
	cp := routerActiveTurnCheckpoint{
		AskedAt:      sp.routerAskedAt,
		PaneID:       strings.TrimSpace(sp.routerTurnPane),
		Session:      strings.TrimSpace(sp.routerTurnSession),
		PreUserCnt:   sp.routerTurnPreUserCnt,
		Triggers:     sp.routerTurnTriggers,
		DeliverAfter: sp.routerTurnDeliverAfter,
		Delivery:     sp.routerInterruptedDelivery,
	}
	sp.writeRouterTurnCheckpointLocked(cp)
}

func (sp *Super) writeRouterTurnCheckpointLocked(cp routerActiveTurnCheckpoint) {
	if b, err := json.Marshal(&cp); err == nil {
		sp.setRouterKVLocked(kvRouterActiveTurnKey, string(b))
	}
}

func (sp *Super) clearActiveTurnCheckpointLocked() {
	if sp.routerInterruptedDelivery == nil {
		sp.setRouterKVLocked(kvRouterActiveTurnKey, "")
		return
	}
	// A turn can be reset while the result of a transport failure is still
	// unknown. Keep that attempt available for the next recovery tick.
	sp.writeRouterTurnCheckpointLocked(routerActiveTurnCheckpoint{Delivery: sp.routerInterruptedDelivery})
}

func (sp *Super) restoreRouterDeliveryCheckpointLocked(cp *routerActiveTurnCheckpoint) {
	if cp.Delivery != nil && len(cp.Delivery.Triggers) > 0 && !cp.Delivery.At.IsZero() {
		sp.routerInterruptedDelivery = cp.Delivery
	}
}

func (sp *Super) loadActiveTurnCheckpointLocked() {
	if sp == nil || sp.db == nil {
		return
	}
	var cp routerActiveTurnCheckpoint
	if json.Unmarshal([]byte(sp.st.routerKV[kvRouterActiveTurnKey]), &cp) != nil {
		return
	}
	sp.restoreRouterDeliveryCheckpointLocked(&cp)
	if cp.AskedAt.IsZero() || len(cp.Triggers) == 0 {
		return
	}
	ids := make([]string, 0, len(cp.Triggers))
	var hasChat, hasScheduled bool
	for _, id := range cp.Triggers {
		if t := sp.findTriggerLocked(id); deliveredToRouter(t) {
			ids = append(ids, id)
			hasChat = hasChat || t.Source == "chat"
			if len(timerIDsForTrigger(t)) > 0 {
				hasScheduled = true
			}
		}
	}
	if len(ids) == 0 {
		sp.saveActiveTurnCheckpointLocked()
		return
	}
	// Completed replies normally need no further recovery. Scheduled
	// triggers still need a chance to settle their run.
	if !hasScheduled {
		if _, unanswered := sp.classifyChatTriggersLocked(ids, cp.AskedAt, cp.DeliverAfter); len(unanswered) == 0 {
			sp.saveActiveTurnCheckpointLocked()
			return
		}
	}
	cp.Triggers = ids
	cp.Delivery = nil
	sp.routerAskedAt = cp.AskedAt
	sp.routerAskedChat = hasChat
	sp.routerTurnTriggers = append([]string(nil), ids...)
	sp.routerTurnDeliverAfter = cloneDeliverAfter(cp.DeliverAfter)
	sp.routerTurnPane = cp.PaneID
	sp.routerTurnSession = cp.Session
	sp.routerTurnPreUserCnt = cp.PreUserCnt
	sp.routerRestoredTurn = &cp
}

// recoverRouterDelivery checks the terminal before dispatching a queued batch
// whose Hub exited during Prompt. Recovery uses the trigger headers in a
// transcript written by the CLI and the existing missed/resend path when the
// outcome cannot be established.
func (sp *Super) recoverRouterDelivery(ctx context.Context, live liveAgent, alive, localOK bool) {
	if !localOK {
		return
	}
	sp.mu.Lock()
	delivery := sp.routerInterruptedDelivery
	if delivery == nil || sp.hubUpdating || len(sp.routerDelivering) > 0 {
		sp.mu.Unlock()
		return
	}
	sp.hubDeliveries++
	sp.mu.Unlock()
	defer sp.finishHubDelivery()

	var snap routerTranscriptSnap
	if alive && sameRouterTurnSession(delivery.Session, delivery.PaneID, live) {
		snap = sp.readRouterTranscriptSnapBounded(ctx, sp.s, delivery.Kind,
			firstNonEmpty(live.Session, delivery.Session), firstNonEmpty(live.Pane, delivery.PaneID), sp.routerDir())
	}
	consumed := false
	for _, user := range snap.recentUsers {
		if user.seq > delivery.PreUserCnt && routerUserHasDeliveryHeaders(user.text, delivery.Triggers) {
			consumed = true
			break
		}
	}
	if ctx.Err() != nil {
		return
	}

	sp.mu.Lock()
	st, cached := sp.snapshotMessagesLocked()
	revision := sp.st.ChatRevision
	sp.mu.Unlock()
	cold := indexHistory(st, cached)
	if err := cold.loadTurnHistory(ctx, sp.readDB(), st, delivery.Triggers); err != nil {
		return
	}
	sp.mu.Lock()
	if sp.routerInterruptedDelivery != delivery || sp.st.ChatRevision != revision {
		sp.mu.Unlock()
		return
	}
	var delivered []*Trigger
	for _, id := range delivery.Triggers {
		if t := sp.st.trigger(id); t != nil && t.Status == "queued" &&
			(len(t.Targets) == 0 || slices.Contains(t.Targets, routerName)) {
			delivered = append(delivered, t)
		}
	}
	reader := sp.mergeTurnHistoryLocked(cold)
	sp.routerInterruptedDelivery = nil
	if len(delivered) > 0 {
		for _, t := range delivered {
			removeTriggerTarget(t, routerName)
		}
		ids := triggerIDSlice(delivered)
		if consumed {
			recovered := *delivery
			recovered.Triggers = ids
			recovered.PaneID = firstNonEmpty(live.Pane, delivery.PaneID)
			recovered.Session = firstNonEmpty(live.Session, delivery.Session)
			sp.clearRouterFreshLocked()
			sp.recordRouterDeliveryLocked(delivered, &recovered, reader)
			sp.routerRestoredTurn = &routerActiveTurnCheckpoint{
				PaneID: sp.routerTurnPane, Session: sp.routerTurnSession,
			}
		} else {
			after := make(map[string]int64, len(ids))
			for _, id := range ids {
				after[id] = delivery.DeliverAfter
			}
			now := sp.now()
			sp.markMissedChatTriggersWithHistoryLocked(reader, ids, delivery.At, after, "restart", now)
			sp.settleRunningTimerTriggersWithLookupLocked(reader.trigger, ids, timerRunStatusFailed, "", now)
		}
		sp.changedLocked()
		log.Printf("router delivery recovered: triggers=%v consumed=%v", ids, consumed)
	}
	sp.saveActiveTurnCheckpointLocked()
	sp.mu.Unlock()
	sp.flush()
}

func routerUserHasDeliveryHeaders(text string, ids []string) bool {
	if !strings.HasPrefix(text, "[calico] ") && !strings.Contains(text, "\n[calico] ") {
		return false
	}
	for _, id := range ids {
		if !strings.Contains(text, "\n#"+id+" · ") && !strings.HasPrefix(text, "#"+id+" · ") {
			return false
		}
	}
	return len(ids) > 0
}

func sameRouterTurnSession(session, pane string, live liveAgent) bool {
	if liveSession := strings.TrimSpace(live.Session); session != "" && liveSession != "" {
		return session == liveSession
	}
	livePane := strings.TrimSpace(live.Pane)
	return pane == "" || livePane == "" || pane == livePane
}

// ---------------------------------------------------------------- per-trigger accounting

// A batch can leave a trigger queued for another target after Router accepts it.
// Check both fields when examining a trigger listed in a Router turn.
func deliveredToRouter(t *Trigger) bool {
	return t != nil && t.Status != "ignored" &&
		(t.Status != "queued" || (len(t.Targets) > 0 && !slices.Contains(t.Targets, routerName)))
}

// classifyChatTriggersLocked partitions delivered human chat:main triggers in
// triggerIDs into those already answered by a Calico reply vs those still
// unanswered. Pure background triggers (worker/timer/system/webhook) and
// ignored triggers or those still queued for Router are excluded.
func (sp *Super) classifyChatTriggersLocked(triggerIDs []string, asked time.Time, deliverAfter map[string]int64) (answered []*Trigger, unanswered []*Trigger) {
	if sp == nil || sp.st == nil {
		return nil, nil
	}
	return classifyChatTriggers(sp.st.Entries, sp.messageHistoryLocked(), triggerIDs, asked, deliverAfter)
}

type messageHistory struct {
	entry   func(string) *Entry
	trigger func(string) *Trigger
	topic   func(*Entry) string
}

func (sp *Super) messageHistoryLocked() messageHistory {
	return messageHistory{sp.findEntryLocked, sp.findTriggerLocked, sp.effectiveEntryTopicDisplayLocked}
}

func classifyChatTriggers(entries []*Entry, history messageHistory, triggerIDs []string, asked time.Time, deliverAfter map[string]int64) (answered, unanswered []*Trigger) {
	if len(triggerIDs) == 0 {
		return nil, nil
	}
	entryIdx := make(map[string]int, len(entries))
	for i, e := range entries {
		if e != nil && e.ID != "" {
			entryIdx[e.ID] = i
		}
	}
	var chatTrigs []*Trigger
	chatEntries := make(map[string]bool, len(triggerIDs))
	seenTrig := make(map[string]bool, len(triggerIDs))
	for _, tid := range triggerIDs {
		tid = strings.TrimSpace(tid)
		if tid == "" || seenTrig[tid] {
			continue
		}
		seenTrig[tid] = true
		t := history.trigger(tid)
		if !deliveredToRouter(t) || t.Source != "chat" || normalizeThreadID(t.Thread) != mainThread {
			continue
		}
		chatTrigs = append(chatTrigs, t)
		if eid := chatTriggerEntryID(t); eid != "" {
			chatEntries[eid] = true
		}
	}
	if len(chatTrigs) == 0 {
		return nil, nil
	}
	for _, t := range chatTrigs {
		eid := chatTriggerEntryID(t)
		ti := -1
		var u *Entry
		if eid != "" {
			if idx, ok := entryIdx[eid]; ok {
				ti = idx
				u = entries[idx]
			}
		}
		var afterNum int64
		if deliverAfter != nil {
			afterNum = deliverAfter[t.ID]
		}
		startIdx := 0
		if ti >= 0 {
			startIdx = ti + 1
		}
		hit := false
		for ci := len(entries) - 1; ci >= startIdx; ci-- {
			if calicoReplyAnswersChatTrigger(entries[ci], ci, t, ti, u, eid, afterNum, asked, entryIdx, entries, chatEntries, history.topic) {
				hit = true
				break
			}
		}
		if hit {
			answered = append(answered, t)
		} else {
			unanswered = append(unanswered, t)
		}
	}
	return answered, unanswered
}

func triggerIDSlice(list []*Trigger) []string {
	if len(list) == 0 {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, t := range list {
		if t != nil && t.ID != "" {
			out = append(out, t.ID)
		}
	}
	return out
}

// markMissedChatTriggersLocked persists unanswered human chat:main entries from
// an interrupted/errored/restarted turn as missed so the UI surfaces a low-noise
// inline resend prompt without ever marking already-answered entries.
func (sp *Super) markMissedChatTriggersLocked(triggerIDs []string, asked time.Time, deliverAfter map[string]int64, reason string, now time.Time) []string {
	return sp.markMissedChatTriggersWithHistoryLocked(sp.messageHistoryLocked(), triggerIDs, asked, deliverAfter, reason, now)
}

func (sp *Super) markMissedChatTriggersWithHistoryLocked(history messageHistory, triggerIDs []string, asked time.Time, deliverAfter map[string]int64, reason string, now time.Time) []string {
	if sp == nil || sp.st == nil || len(triggerIDs) == 0 {
		return nil
	}
	if now.IsZero() {
		now = sp.now()
	}
	_, unanswered := classifyChatTriggers(sp.st.Entries, history, triggerIDs, asked, deliverAfter)
	if len(unanswered) == 0 {
		return nil
	}
	m := sp.routerMissedEntriesLocked()
	if m == nil {
		m = map[string]missedHumanEntry{}
		sp.routerMissed = m
	}
	var marked []string
	seen := map[string]bool{}
	record := func(e *Entry, trigID string) {
		if !isHumanActionableEntry(e) {
			return
		}
		sp.stageSilentAckLocked(e, false)
		m[e.ID] = missedHumanEntry{
			EntryID:   e.ID,
			TriggerID: trigID,
			Reason:    reason,
			At:        now,
		}
		if !seen[e.ID] {
			seen[e.ID] = true
			marked = append(marked, e.ID)
		}
	}
	for _, t := range unanswered {
		eid := chatTriggerEntryID(t)
		if eid == "" {
			continue
		}
		// Skip if a newer queued trigger already supersedes this entry.
		if sp.hasQueuedChatTriggerForEntryLocked(eid) {
			continue
		}
		u := history.entry(eid)
		if !isHumanActionableEntry(u) {
			continue
		}
		record(u, t.ID)
		if cid := pairedInPlaceCardID(u, history.entry); cid != "" {
			if card := history.entry(cid); card != nil {
				record(card, t.ID)
			}
		}
	}
	if len(marked) > 0 {
		sp.saveRouterMissedEntriesLocked()
		sp.changedLocked()
	}
	return marked
}

func (sp *Super) hasQueuedChatTriggerForEntryLocked(entryID string) bool {
	if sp == nil || sp.st == nil || entryID == "" {
		return false
	}
	for i := len(sp.st.Triggers) - 1; i >= 0; i-- {
		t := sp.st.Triggers[i]
		if t == nil || t.Status != "queued" || t.Source != "chat" || normalizeThreadID(t.Thread) != mainThread {
			continue
		}
		if len(t.Targets) > 0 && !slices.Contains(t.Targets, routerName) {
			continue
		}
		if chatTriggerEntryID(t) == entryID {
			return true
		}
	}
	return false
}

// reconcileRestoredRouterTurnLocked resolves a turn checkpoint restored after
// a Hub restart once live herdr agent info is available. Caller holds sp.mu.
func (sp *Super) reconcileRestoredRouterTurnLocked(live map[string]liveAgent, localOK bool, now time.Time) {
	sp.reconcileRestoredRouterTurnWithHistoryLocked(live, localOK, now, sp.messageHistoryLocked())
}

func (sp *Super) reconcileRestoredRouterTurnWithHistoryLocked(live map[string]liveAgent, localOK bool, now time.Time, history messageHistory) {
	if sp == nil || sp.routerRestoredTurn == nil || !localOK {
		return
	}
	cp := sp.routerRestoredTurn
	ra, alive := live[routerName]
	if !alive {
		if sp.routerLaunching || sp.handoverBusyLocked() || sp.dream != nil || sp.hubUpdating {
			return
		}
		sp.missRestoredRouterTurnLocked(now, history)
		return
	}
	if !sameRouterTurnSession(cp.Session, cp.PaneID, ra) {
		sp.missRestoredRouterTurnLocked(now, history)
		return
	}
	if cp.hotRestart {
		// Keep the original acknowledgement queue ahead of new deliveries to
		// this pane. The same herdr session continues even if it is blocked.
		if len(sp.routerPendingAck) == 0 {
			sp.routerRestoredTurn = nil
		}
		return
	}
	if ra.Status == "working" {
		// Same router session is still running the exact turn across Hub restart.
		sp.routerRestoredTurn = nil
		return
	}
	// Router is idle/done on the same pane: keep routerRestoredTurn for Phase 5
	// routerSettled so screen/transcript checks determine restart-drop vs silent_ack.
}

func (sp *Super) missRestoredRouterTurnLocked(now time.Time, history messageHistory) {
	ids, asked, deliverAfter := sp.routerTurnTriggers, sp.routerAskedAt, sp.routerTurnDeliverAfter
	sp.resetRouterTurnStateLocked()
	sp.markMissedChatTriggersWithHistoryLocked(history, ids, asked, deliverAfter, "restart", now)
	sp.settleRunningTimerTriggersWithLookupLocked(history.trigger, ids, timerRunStatusFailed, "", now)
}

// reconcileCrashedRouterTurnLocked catches an unexpected router pane exit while
// a human chat turn was active, marking unanswered triggers as missed instead
// of silently dropping them on the next relaunch. Caller holds sp.mu.
func (sp *Super) reconcileCrashedRouterTurnLocked(routerAlive, localOK bool, now time.Time) {
	sp.reconcileCrashedRouterTurnWithHistoryLocked(routerAlive, localOK, now, sp.messageHistoryLocked())
}

func (sp *Super) reconcileCrashedRouterTurnWithHistoryLocked(routerAlive, localOK bool, now time.Time, history messageHistory) {
	if sp == nil || !localOK || routerAlive || sp.routerRestoredTurn != nil {
		return
	}
	if sp.routerNetRebuildPendingLocked() || sp.routerLaunching || sp.handoverBusyLocked() || sp.dream != nil || sp.hubUpdating || len(sp.routerDelivering) > 0 {
		return
	}
	if sp.routerAskedAt.IsZero() && !sp.routerRetrying && len(sp.routerPendingAck) == 0 {
		return
	}
	var ids []string
	ids = append(ids, sp.routerTurnTriggers...)
	for _, ack := range sp.routerPendingAck {
		ids = append(ids, ack.TriggerIDs...)
	}
	if len(ids) == 0 {
		return
	}
	blockedSet := map[string]bool{}
	for _, bid := range sp.routerBlockedTriggersLocked() {
		blockedSet[bid] = true
	}
	filtered := make([]string, 0, len(ids))
	for _, id := range ids {
		if id != "" && !blockedSet[id] {
			filtered = append(filtered, id)
		}
	}
	asked := sp.routerAskedAt
	da := cloneDeliverAfter(sp.routerTurnDeliverAfter)
	sp.resetRouterTurnStateLocked()
	if len(filtered) > 0 {
		sp.markMissedChatTriggersWithHistoryLocked(history, filtered, asked, da, "interrupted", now)
		sp.settleRunningTimerTriggersWithLookupLocked(history.trigger, filtered, timerRunStatusFailed, "", now)
	}
}

// ---------------------------------------------------------------- snapshot view

func (sp *Super) computeMsgStatesLocked(router routerView, retrying bool, now time.Time) (map[string]MsgStateView, map[string]bool) {
	if sp == nil || sp.st == nil {
		return nil, nil
	}
	return sp.routerMessageViewLocked().msgStates(sp.st, sp.messageHistoryLocked(), router, retrying, now)
}

func (m routerMessageView) msgStates(st *State, history messageHistory, router routerView, retrying bool, now time.Time) (map[string]MsgStateView, map[string]bool) {
	out := map[string]MsgStateView{}
	processingEntries := map[string]bool{}

	setState := func(eid string, st MsgStateView) {
		if eid == "" {
			return
		}
		out[eid] = st
		if st.State == "processing" {
			processingEntries[eid] = true
		}
		if u := history.entry(eid); u != nil {
			if cid := pairedInPlaceCardID(u, history.entry); cid != "" {
				out[cid] = st
				if st.State == "processing" {
					processingEntries[cid] = true
				}
			}
		}
	}

	// 1. Persisted missed human entries (lowest precedence; superseded by active queued/processing).
	for eid, miss := range m.missed {
		if !miss.At.IsZero() && now.Sub(miss.At) > routerMissedMaxAge {
			continue
		}
		u := history.entry(eid)
		if !isHumanActionableEntry(u) || u.SilentAck {
			continue
		}
		out[eid] = MsgStateView{
			State:  "missed",
			Reason: miss.Reason,
			Since:  miss.At,
			Switch: miss.TriggerID != "" && slices.Contains(m.switchIDs, miss.TriggerID),
		}
	}

	// 2. Auth-blocked triggers waiting on CLI login.
	if len(m.blockedIDs) > 0 {
		_, unansweredBlocked := classifyChatTriggers(st.Entries, history, m.blockedIDs, time.Time{}, nil)
		for _, t := range unansweredBlocked {
			if eid := chatTriggerEntryID(t); eid != "" {
				setState(eid, MsgStateView{
					State:  "queued",
					Reason: "auth",
					Since:  t.At,
				})
			}
		}
	}

	// 3. Active processing triggers (mid-flight delivery, pending ack, active turn, or silent retry).
	var activeIDs []string
	activeSet := map[string]bool{}
	addActive := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !activeSet[id] {
			activeSet[id] = true
			activeIDs = append(activeIDs, id)
		}
	}
	for id := range m.delivering {
		addActive(id)
	}
	for _, id := range m.pendingAckIDs {
		addActive(id)
	}
	routerActiveTurn := retrying || len(m.pendingAckIDs) > 0 || len(m.delivering) > 0 ||
		(!m.askedAt.IsZero() && router.Alive && !router.Dreaming && !router.Handover &&
			(router.Status == "working" || router.Status == "starting" ||
				(!m.restored && (router.Status == "idle" || router.Status == "done"))))
	if routerActiveTurn {
		for _, id := range m.turnTriggers {
			addActive(id)
		}
	}
	if len(activeIDs) > 0 {
		// Include queued triggers currently mid-flight in m.delivering.
		for id := range m.delivering {
			t := history.trigger(id)
			if t == nil || t.Source != "chat" || normalizeThreadID(t.Thread) != mainThread || t.Status == "ignored" {
				continue
			}
			if eid := chatTriggerEntryID(t); eid != "" {
				since := m.askedAt
				if since.IsZero() {
					since = t.At
				}
				setState(eid, MsgStateView{
					State: "processing",
					Since: since,
				})
			}
		}
		_, unansweredActive := classifyChatTriggers(st.Entries, history, activeIDs, m.askedAt, m.deliverAfter)
		reason := ""
		if retrying || router.Activity == routerActivityRetrying || m.retries > 0 {
			reason = "retrying"
		}
		for _, t := range unansweredActive {
			eid := chatTriggerEntryID(t)
			if eid == "" {
				continue
			}
			since := m.askedAt
			if since.IsZero() {
				since = t.At
			}
			setState(eid, MsgStateView{
				State:  "processing",
				Reason: reason,
				Since:  since,
			})
		}
	} else if m.restored && !router.Alive && !m.launching {
		// Pre-first-tick read after a Hub restart while router is down: surface honestly as missed.
		_, unansweredRestored := classifyChatTriggers(st.Entries, history, m.turnTriggers, m.askedAt, m.deliverAfter)
		for _, t := range unansweredRestored {
			if eid := chatTriggerEntryID(t); eid != "" {
				setState(eid, MsgStateView{
					State:  "missed",
					Reason: "restart",
					Since:  m.askedAt,
				})
			}
		}
	}

	// 4. Queued human chat:main triggers waiting for router delivery.
	for _, t := range st.Triggers {
		if t == nil || t.Status != "queued" || t.Source != "chat" || normalizeThreadID(t.Thread) != mainThread {
			continue
		}
		if len(t.Targets) > 0 && !slices.Contains(t.Targets, routerName) {
			continue
		}
		if m.delivering[t.ID] {
			continue
		}
		if eid := chatTriggerEntryID(t); eid != "" {
			setState(eid, MsgStateView{
				State:  "queued",
				Reason: m.queuedReason,
				Since:  t.At,
			})
		}
	}

	if len(out) == 0 {
		return nil, nil
	}
	return out, processingEntries
}

// ---------------------------------------------------------------- in-place resend & ask-reply

func (sp *Super) findActiveChatTriggerForEntryLocked(entryID string) (string, string) {
	if sp == nil || sp.st == nil || entryID == "" {
		return "", ""
	}
	for i := len(sp.st.Triggers) - 1; i >= 0; i-- {
		t := sp.st.Triggers[i]
		if t == nil || t.Status != "queued" || t.Source != "chat" || normalizeThreadID(t.Thread) != mainThread {
			continue
		}
		if len(t.Targets) > 0 && !slices.Contains(t.Targets, routerName) {
			continue
		}
		if chatTriggerEntryID(t) == entryID {
			if sp.routerDelivering[t.ID] {
				return t.ID, "processing"
			}
			return t.ID, "queued"
		}
	}
	var inFlight []string
	for id := range sp.routerDelivering {
		inFlight = append(inFlight, id)
	}
	for _, ack := range sp.routerPendingAck {
		inFlight = append(inFlight, ack.TriggerIDs...)
	}
	if !sp.routerAskedAt.IsZero() || sp.routerRetrying {
		inFlight = append(inFlight, sp.routerTurnTriggers...)
	}
	if len(inFlight) > 0 {
		_, unanswered := sp.classifyChatTriggersLocked(inFlight, sp.routerAskedAt, sp.routerTurnDeliverAfter)
		for _, t := range unanswered {
			if chatTriggerEntryID(t) == entryID {
				return t.ID, "processing"
			}
		}
	}
	return "", ""
}

func (sp *Super) latestChatTriggerForEntryLocked(entryID string) *Trigger {
	if sp == nil || sp.st == nil || entryID == "" {
		return nil
	}
	for i := len(sp.st.Triggers) - 1; i >= 0; i-- {
		t := sp.st.Triggers[i]
		if t != nil && t.Source == "chat" && normalizeThreadID(t.Thread) == mainThread && chatTriggerEntryID(t) == entryID {
			return t
		}
	}
	return nil
}

func (sp *Super) removeTriggerFromBlockedLocked(trigID string) {
	if trigID == "" {
		return
	}
	cur := sp.routerBlockedTriggersLocked()
	if !slices.Contains(cur, trigID) {
		return
	}
	next := make([]string, 0, len(cur)-1)
	for _, id := range cur {
		if id != trigID {
			next = append(next, id)
		}
	}
	sp.setRouterBlockedTriggersLocked(next)
}

func (sp *Super) rebuildChatTriggerTextLocked(e *Entry) string {
	if e == nil {
		return ""
	}
	if e.Role == "calico" && e.Pick != nil {
		picked := strings.TrimSpace(e.Pick.Text)
		return "[The human picked option \"" + clip(oneLine(picked), 300) + "\" in reply to your message \"" + clipQuoteRunes(e.Text, silentPickTargetClipRunes) + "\"]\n" + picked
	}
	text := e.Text
	if e.Re != nil && !isExternalStructuredQuote(e.Re) {
		text = formatReplyQuoteContext(e.Re) + "\n" + text
	}
	return formatSessionRefsHint(e) + text
}

// ResendEntry re-enqueues an existing human message (or resolved option receipt)
// in place without creating a duplicate chat bubble. Calling it when the entry
// is already queued or actively processing is idempotent and returns
// alreadyActive=true without spawning duplicate work.
func (sp *Super) ResendEntry(entryID string) (triggerID string, state string, alreadyActive bool, err error) {
	if sp == nil {
		return "", "", false, errors.New("super not initialized")
	}
	entryID = strings.TrimSpace(entryID)
	if entryID == "" {
		return "", "", false, errMsgNotFound
	}
	unlock := sp.lockHumanWrite()
	defer unlock()
	next := sp.stageHumanWriteLocked()
	primary, paired := next.resolveHumanTargetEntryLocked(entryID)
	if primary == nil {
		return "", "", false, errMsgNotFound
	}
	if !isHumanActionableEntry(primary) {
		return "", "", false, errMsgNotHuman
	}
	canonID := primary.ID
	if existing, existingState := sp.findActiveChatTriggerForEntryLocked(canonID); existing != "" {
		return existing, existingState, true, nil
	}
	orig := sp.latestChatTriggerForEntryLocked(canonID)
	text := ""
	from := "you"
	channel := strings.TrimSpace(primary.Channel)
	srcLabel := cleanSourceLabel(primary.SourceLabel)
	srcCtx := ""
	topic := cleanTopic(primary.Topic)
	if orig != nil {
		text = orig.Text
		if orig.From != "" {
			from = orig.From
		}
		if orig.Channel != "" {
			channel = orig.Channel
		}
		if orig.SourceLabel != "" {
			srcLabel = orig.SourceLabel
		}
		srcCtx = orig.SourceContext
		if orig.Topic != "" {
			topic = orig.Topic
		}
		next.removeTriggerFromBlockedLocked(orig.ID)
	}
	hasOrigExtQuote := hasTriggerExternalQuote(orig)
	if strings.TrimSpace(text) == "" && !hasOrigExtQuote {
		text = sp.rebuildChatTriggerTextLocked(primary)
	}
	next.clearHumanReceiptLocked(primary, paired)
	t := next.queueHumanLocked(mainThread, from, text, routerName, canonID)
	t.Immediate = true
	t.Channel = channel
	t.SourceLabel = srcLabel
	t.SourceContext = srcCtx
	t.Topic = topic
	if !copyTriggerExternalQuote(t, orig) && isExternalStructuredQuote(primary.Re) {
		setTriggerExternalQuote(t, primary.Re)
	}
	if err := sp.commitHumanRetryLocked(next, primary, paired); err != nil {
		return "", "", false, err
	}
	paused := sp.st.Settings.Paused
	unlock()
	if !paused {
		sp.wakeRouterLoop()
	}
	return t.ID, "queued", false, nil
}

// AskReplyEntry sends a lightweight zero-bubble nudge asking Calico to give a
// brief direct reply to a human message that was previously absorbed silently
// (SilentAck=true). Idempotent when already queued or processing.
func (sp *Super) AskReplyEntry(entryID string) (triggerID string, state string, alreadyActive bool, err error) {
	if sp == nil {
		return "", "", false, errors.New("super not initialized")
	}
	entryID = strings.TrimSpace(entryID)
	if entryID == "" {
		return "", "", false, errMsgNotFound
	}
	unlock := sp.lockHumanWrite()
	defer unlock()
	next := sp.stageHumanWriteLocked()
	primary, paired := next.resolveHumanTargetEntryLocked(entryID)
	if primary == nil {
		return "", "", false, errMsgNotFound
	}
	if !isHumanActionableEntry(primary) {
		return "", "", false, errMsgNotHuman
	}
	canonID := primary.ID
	if existing, existingState := sp.findActiveChatTriggerForEntryLocked(canonID); existing != "" {
		return existing, existingState, true, nil
	}
	isAcked := primary.SilentAck || (paired != nil && paired.SilentAck)
	if !isAcked {
		return "", "", false, errMsgNotAcked
	}
	next.clearHumanReceiptLocked(primary, paired)
	snippet := primary.Text
	if primary.Role == "calico" && primary.Pick != nil && strings.TrimSpace(primary.Pick.Text) != "" {
		snippet = primary.Pick.Text
	} else if primary.Role == "user" {
		snippet = userEntryQuotePreview(primary)
	}
	snippet = clip(oneLine(snippet), 240)
	nudgeText := fmt.Sprintf("[The human tapped \"Reply to this\" on their earlier message (entry %s) which you absorbed silently without replying: %q. Please give a brief direct reply with `--re %s`.]", canonID, snippet, canonID)
	t := next.queueHumanLocked(mainThread, "you", nudgeText, routerName, canonID)
	t.Immediate = true
	t.Topic = cleanTopic(primary.Topic)
	if err := sp.commitHumanRetryLocked(next, primary, paired); err != nil {
		return "", "", false, err
	}
	paused := sp.st.Settings.Paused
	unlock()
	if !paused {
		sp.wakeRouterLoop()
	}
	return t.ID, "queued", false, nil
}

func (sp *Super) clearHumanReceiptLocked(primary, paired *Entry) {
	sp.clearSilentAckLocked(primary)
	sp.clearSilentAckLocked(paired)
	sp.clearMissedEntryLocked(primary.ID)
	if paired != nil {
		sp.clearMissedEntryLocked(paired.ID)
	}
}

func (sp *Super) commitHumanRetryLocked(next *Super, primary, paired *Entry) error {
	ctx, cancel := context.WithTimeout(context.Background(), humanWriteTimeout)
	defer cancel()
	if _, err := sp.commitHumanWriteLocked(ctx, next, humanKey{}); err != nil {
		log.Printf("super retry: save human message failed: %v", err)
		return err
	}
	if sp.routerSilentAck != nil && (slices.Contains(sp.routerSilentAck.Entries, primary.ID) || (paired != nil && slices.Contains(sp.routerSilentAck.Entries, paired.ID))) {
		sp.routerSilentAck = nil
	}
	if sp.freshMessageForAuthLocked(); sp.routerErr != nil && sp.routerErr.Code != "auth" {
		if sp.routerErr.Code == "network" {
			sp.routerNeedsNetRebuild = true
		} else {
			sp.routerErr = nil
			sp.routerLaunchAt = time.Time{}
		}
	}
	sp.webTypingUntil = time.Time{}
	return nil
}

// ---------------------------------------------------------------- HTTP handlers

func (s *Server) superResend(w http.ResponseWriter, r *http.Request) {
	var body struct {
		EntryID string `json:"entry_id"`
		ID      string `json:"id"`
	}
	if !decode(w, r, &body) {
		return
	}
	id := strings.TrimSpace(body.EntryID)
	if id == "" {
		id = strings.TrimSpace(body.ID)
	}
	if id == "" || !isValidEntryID(id) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid entry_id"})
		return
	}
	trigID, state, alreadyActive, err := s.sup.ResendEntry(id)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, errMsgNotFound) {
			code = http.StatusNotFound
		} else if errors.Is(err, errMsgNotHuman) {
			code = http.StatusBadRequest
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"entry_id":       id,
		"trigger":        trigID,
		"state":          state,
		"already_active": alreadyActive,
	})
}

func (s *Server) superAskReply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		EntryID string `json:"entry_id"`
		ID      string `json:"id"`
	}
	if !decode(w, r, &body) {
		return
	}
	id := strings.TrimSpace(body.EntryID)
	if id == "" {
		id = strings.TrimSpace(body.ID)
	}
	if id == "" || !isValidEntryID(id) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid entry_id"})
		return
	}
	trigID, state, alreadyActive, err := s.sup.AskReplyEntry(id)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, errMsgNotFound) {
			code = http.StatusNotFound
		} else if errors.Is(err, errMsgNotHuman) || errors.Is(err, errMsgNotAcked) {
			code = http.StatusConflict
			if errors.Is(err, errMsgNotHuman) {
				code = http.StatusBadRequest
			}
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"entry_id":       id,
		"trigger":        trigID,
		"state":          state,
		"already_active": alreadyActive,
	})
}

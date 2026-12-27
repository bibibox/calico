package calico

import (
	"strings"
	"time"
)

// Router chat-turn reply matching and silent-ack evaluation (sunk out of
// superapi.go so snapshot assembly, router settlement, and message-lifecycle
// tracking share one pure *Super domain file).

func chatTriggerEntryID(t *Trigger) string {
	if t == nil {
		return ""
	}
	if id := strings.TrimSpace(t.Entry); id != "" {
		return id
	}
	return strings.TrimSpace(t.Ref)
}

func isCalicoChatReplyEntry(e *Entry) bool {
	if e == nil || e.Role != "calico" {
		return false
	}
	if len(e.SwitchOptions) > 0 || e.Tone == "peer-note" {
		return false
	}
	return true
}

func calicoReplyTargetsNonChat(c *Entry, entryIdx map[string]int, entries []*Entry) bool {
	if c == nil || c.Re == nil {
		return false
	}
	reEntry := strings.TrimSpace(c.Re.Entry)
	if reEntry != "" {
		if idx, ok := entryIdx[reEntry]; ok && idx >= 0 && idx < len(entries) {
			target := entries[idx]
			if target != nil {
				if target.Role == "event" {
					return true
				}
				if target.Role == "user" {
					return false
				}
				if target.Role == "calico" && target.Pick != nil {
					return false
				}
			}
		}
	}
	if strings.TrimSpace(c.Re.Worker) != "" {
		return true
	}
	who := strings.TrimSpace(c.Re.Who)
	if who != "" && who != "你" && who != "你选择了" {
		return true
	}
	return false
}

func calicoReplyAnswersChatTrigger(
	c *Entry, ci int, t *Trigger, ti int, u *Entry, eid string, afterEntryNum int64, asked time.Time,
	entryIdx map[string]int, entries []*Entry, chatEntryIDs map[string]bool, topicOf func(*Entry) string,
) bool {
	if !isCalicoChatReplyEntry(c) || t == nil {
		return false
	}
	if normalizeThreadID(c.Thread) != normalizeThreadID(t.Thread) {
		return false
	}
	if afterEntryNum > 0 {
		if cn := idNum(c.ID); cn > 0 && cn <= afterEntryNum {
			return false
		}
	}
	if ti >= 0 && u != nil {
		if ci <= ti {
			return false
		}
		if u.Role == "user" {
			if !u.At.IsZero() && !c.At.IsZero() && c.At.Before(u.At) {
				return false
			}
		} else {
			if !t.At.IsZero() && !c.At.IsZero() && c.At.Before(t.At) {
				return false
			}
			if u.Pick != nil && !u.Pick.At.IsZero() && !c.At.IsZero() && c.At.Before(u.Pick.At) {
				return false
			}
		}
	} else if !t.At.IsZero() && !c.At.IsZero() && c.At.Before(t.At) {
		return false
	}
	if c.Re != nil {
		reEntry := strings.TrimSpace(c.Re.Entry)
		if c.Re.Report != "" { // it answers the worker, and so only whoever asked for that work
			return eid != "" && reEntry == eid
		}
		if reEntry != "" {
			if eid != "" {
				if reEntry == eid {
					return true
				}
				if u != nil && u.Role == "user" && u.Re != nil && strings.TrimSpace(u.Re.Entry) == reEntry && !chatEntryIDs[reEntry] {
					if !asked.IsZero() && !c.At.IsZero() && c.At.Before(asked) {
						return false
					}
					return true
				}
				return false
			}
			if chatEntryIDs[reEntry] || calicoReplyTargetsNonChat(c, entryIdx, entries) {
				return false
			}
			if !asked.IsZero() && !c.At.IsZero() && c.At.Before(asked) {
				return false
			}
			who := strings.TrimSpace(c.Re.Who)
			return who == "你" || who == "你选择了"
		}
		if calicoReplyTargetsNonChat(c, entryIdx, entries) {
			return false
		}
		if !asked.IsZero() && !c.At.IsZero() && c.At.Before(asked) {
			return false
		}
		who := strings.TrimSpace(c.Re.Who)
		return ti < 0 && (who == "你" || who == "你选择了")
	}
	if !asked.IsZero() && !c.At.IsZero() && c.At.Before(asked) {
		return false
	}
	if u != nil && cleanTopic(c.Topic) != "" && topicsConflict(c.Topic, topicOf(u)) {
		return false
	}
	return true
}

func (sp *Super) hasCalicoReplySinceLocked(asked time.Time) bool {
	if sp == nil || sp.st == nil || asked.IsZero() {
		return false
	}
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e == nil {
			continue
		}
		if e.At.Before(asked) {
			break
		}
		if isCalicoChatReplyEntry(e) {
			return true
		}
	}
	return false
}

// markSilentAckTriggersLocked finds unanswered human chat:main triggers from
// the settled router turn, marks their corresponding user message or resolved
// decision receipt entries with SilentAck=true (persisted via SQLite), and
// returns the marked entry IDs. Background triggers (worker/timer/system/webhook)
// are ignored so they never receive a silent-ack paw or UI flash.
func (sp *Super) markSilentAckTriggersLocked(triggerIDs []string, asked time.Time, deliverAfter map[string]int64) []string {
	if sp == nil || sp.st == nil || len(triggerIDs) == 0 {
		return nil
	}
	entries := sp.st.Entries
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
		if tid == "" || seenTrig[tid] {
			continue
		}
		seenTrig[tid] = true
		t := sp.findTriggerLocked(tid)
		if !deliveredToRouter(t) || t.Source != "chat" || normalizeThreadID(t.Thread) != mainThread {
			continue
		}
		chatTrigs = append(chatTrigs, t)
		if eid := chatTriggerEntryID(t); eid != "" {
			chatEntries[eid] = true
		}
	}
	if len(chatTrigs) == 0 {
		return nil
	}
	var acked []string
	seenAck := make(map[string]bool, len(chatTrigs))
	markEntry := func(e *Entry) {
		if e == nil || e.ID == "" || normalizeThreadID(e.Thread) != mainThread {
			return
		}
		sp.stageSilentAckLocked(e, true)
		if !seenAck[e.ID] {
			seenAck[e.ID] = true
			acked = append(acked, e.ID)
		}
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
		answered := false
		for ci := len(entries) - 1; ci >= startIdx; ci-- {
			if calicoReplyAnswersChatTrigger(entries[ci], ci, t, ti, u, eid, afterNum, asked, entryIdx, entries, chatEntries, sp.effectiveEntryTopicDisplayLocked) {
				answered = true
				break
			}
		}
		if answered {
			continue
		}
		if u == nil && eid != "" {
			u = sp.findEntryLocked(eid)
		}
		if u == nil || normalizeThreadID(u.Thread) != mainThread {
			continue
		}
		if u.Role == "user" {
			markEntry(u)
			if u.InPlace && u.Re != nil && strings.TrimSpace(u.Re.Entry) != "" {
				if card := sp.findEntryLocked(strings.TrimSpace(u.Re.Entry)); card != nil && card.Role == "calico" && card.Pick != nil && card.Pick.InPlace && (card.Pick.State == "picked" || card.Pick.State == "custom") {
					markEntry(card)
				}
			}
		} else if u.Role == "calico" && u.Pick != nil && (u.Pick.State == "picked" || u.Pick.State == "custom") {
			markEntry(u)
		}
	}
	return acked
}

func (m routerMessageView) turnState(st *State, history messageHistory, status string, retrying, hasQueuedChat bool, queuedChatEntries map[string]bool) (replied bool, turnKind string, pendingAckChat bool) {
	entries := st.Entries
	var entryIdx map[string]int
	ensureEntryIdx := func() map[string]int {
		if entryIdx == nil {
			entryIdx = make(map[string]int, len(entries))
			for i, e := range entries {
				if e != nil && e.ID != "" {
					entryIdx[e.ID] = i
				}
			}
		}
		return entryIdx
	}

	collectDeliveredChatTrigs := func(ids []string) ([]*Trigger, map[string]bool) {
		var list []*Trigger
		chatEntries := make(map[string]bool, len(queuedChatEntries)+len(ids))
		for k := range queuedChatEntries {
			chatEntries[k] = true
		}
		seen := make(map[string]bool, len(ids))
		for _, tid := range ids {
			if tid == "" || seen[tid] {
				continue
			}
			seen[tid] = true
			t := history.trigger(tid)
			if t == nil || t.Source != "chat" || t.Status == "ignored" || t.Status == "queued" {
				continue
			}
			list = append(list, t)
			if eid := chatTriggerEntryID(t); eid != "" {
				chatEntries[eid] = true
			}
		}
		return list, chatEntries
	}

	isTriggerAnswered := func(t *Trigger, asked time.Time, chatEntries map[string]bool) bool {
		idxMap := ensureEntryIdx()
		eid := chatTriggerEntryID(t)
		ti := -1
		var u *Entry
		if eid != "" {
			if idx, ok := idxMap[eid]; ok {
				ti = idx
				u = entries[idx]
			}
		}
		var afterEntryNum int64
		if m.deliverAfter != nil {
			afterEntryNum = m.deliverAfter[t.ID]
		}
		startIdx := 0
		if ti >= 0 {
			startIdx = ti + 1
		}
		for ci := len(entries) - 1; ci >= startIdx; ci-- {
			if calicoReplyAnswersChatTrigger(entries[ci], ci, t, ti, u, eid, afterEntryNum, asked, idxMap, entries, chatEntries, history.topic) {
				return true
			}
		}
		return false
	}

	// Preserve continuity during the brief window between deliverWithLive
	// flipping a chat trigger to "delivered" and herdr reporting "working".
	if (status == "idle" || status == "done") && len(m.pendingAckIDs) > 0 {
		ackChatTrigs, ackChatEntries := collectDeliveredChatTrigs(m.pendingAckIDs)
		for _, t := range ackChatTrigs {
			if !isTriggerAnswered(t, m.askedAt, ackChatEntries) {
				pendingAckChat = true
				break
			}
		}
	}

	hasOnlyKnownBackgroundTrigs := len(m.turnTriggers) > 0
	for _, tid := range m.turnTriggers {
		t := history.trigger(tid)
		if t == nil || t.Source == "chat" {
			hasOnlyKnownBackgroundTrigs = false
			break
		}
	}

	if status == "starting" {
		if hasQueuedChat || (m.askedChat && !hasOnlyKnownBackgroundTrigs) {
			return false, "chat", pendingAckChat
		}
		return false, "background", pendingAckChat
	}

	if status != "working" {
		return false, "", pendingAckChat
	}

	asked := m.askedAt
	if asked.IsZero() && !retrying {
		return false, "", pendingAckChat
	}

	activeChatTrigs, activeChatEntries := collectDeliveredChatTrigs(m.turnTriggers)
	if len(activeChatTrigs) > 0 {
		allAnswered := true
		for _, t := range activeChatTrigs {
			if !isTriggerAnswered(t, asked, activeChatEntries) {
				allAnswered = false
				break
			}
		}
		if allAnswered {
			return true, "", pendingAckChat
		}
		return false, "chat", pendingAckChat
	}

	// Fallback when routerTurnTriggers has no chat trigger entries (e.g. direct
	// retry state or legacy tests setting routerAskedChat without trigger IDs).
	// Never let stale askedChat promote a turn whose recorded triggers are all
	// known non-chat background sources (worker/timer/system/webhook/peer).
	if !hasOnlyKnownBackgroundTrigs && (m.askedChat || (retrying && m.retryWasChat)) {
		if !asked.IsZero() {
			idxMap := ensureEntryIdx()
			for i := len(entries) - 1; i >= 0 && !entries[i].At.Before(asked); i-- {
				ent := entries[i]
				if ent == nil {
					continue
				}
				if ent.Role == "calico" {
					if !isCalicoChatReplyEntry(ent) || calicoReplyTargetsNonChat(ent, idxMap, entries) {
						continue
					}
					replied = true
					break
				}
				if ent.Role == "user" {
					replied = false
					break
				}
			}
		}
		if replied {
			return true, "", pendingAckChat
		}
		return false, "chat", pendingAckChat
	}

	// Active background turn: never conflate queued human chat into TurnKind="chat".
	if !asked.IsZero() && !retrying {
		for i := len(entries) - 1; i >= 0 && !entries[i].At.Before(asked); i-- {
			if isCalicoChatReplyEntry(entries[i]) {
				replied = true
				break
			}
		}
	}
	if replied {
		return true, "", pendingAckChat
	}
	return false, "background", pendingAckChat
}

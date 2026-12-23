package calico

import (
	"context"
	"log"
	"sort"
	"strings"
	"time"
)

// Smart pending resolution rules (#t17337):
//
//  1. Quoted text reply closes the referenced pending --opt or --check card in
//     the same thread immediately (Pick.State = "custom" + Dismissed).
//  2. Unquoted plain-text reply checks ONLY the immediately preceding chat
//     message (role user/calico, skipping system/worker events) in the same
//     thread: if it is an open --opt card sent within adjacentRecedeMaxAge
//     (5 minutes), ONLY that card recedes out of pending (Pick.State =
//     "receded") while staying softly dimmed and clickable in the chat stream.
//     Older cards, --check items, and async earlier pending cards are NEVER
//     touched.
//  3. Batch DismissAll clears all currently pending items in a thread in one
//     idempotent call and broadcasts immediately over SSE.
//
// Locking convention: helpers with the Locked suffix require sp.mu to be held.

const (
	// PickStateReceded marks an immediately-preceding --opt card that stepped
	// back from the pending count/bar after an unquoted direct reply within
	// adjacentRecedeMaxAge. Unlike dismissed/picked, its buttons remain
	// clickable so the human can still tap one if the direct reply was another
	// topic.
	PickStateReceded = "receded"

	// adjacentRecedeMaxAge bounds Rule 2 so stale --opt cards older than 5
	// minutes are never auto-receded by an unquoted message.
	adjacentRecedeMaxAge = 5 * time.Minute
)

// effectiveEntryTopicInMap resolves an entry's canonical topic key by checking
// its own Topic first, then its quoted worker's Topic, then walking its
// Re.Entry parent chain (cycle-safe, max 64 hops). Returns "" when untagged.
func effectiveEntryTopicInMap(e *Entry, byID map[string]*Entry, workers map[string]*Worker) string {
	return normalizeTopicKey(entryTopicWithHistory(e, byID, workers, nil))
}

// effectiveEntryTopicLocked resolves e's canonical topic key under sp.mu.
func (sp *Super) effectiveEntryTopicLocked(e *Entry) string {
	if e == nil {
		return ""
	}
	if k := normalizeTopicKey(e.Topic); k != "" {
		return k
	}
	if e.Re != nil && e.Re.Worker != "" && sp.st.Workers != nil {
		if w := sp.workerForQuoteLocked(e.Re, e.At); w != nil {
			if k := normalizeTopicKey(w.Topic); k != "" {
				return k
			}
		}
	}
	if e.Re == nil || e.Re.Entry == "" {
		return ""
	}
	byID := make(map[string]*Entry, len(sp.st.Entries))
	for _, x := range sp.st.Entries {
		if x != nil && x.ID != "" {
			byID[x.ID] = x
		}
	}
	return effectiveEntryTopicInMap(e, byID, sp.st.Workers)
}

func pendingKindRank(p PendingItem) int {
	switch p.Kind {
	case "opt":
		return 0
	case "check":
		return 1
	}
	if len(p.Options) > 0 {
		return 0
	}
	if p.Check {
		return 1
	}
	return 2
}

func (sp *Super) effectiveEntryTopicDisplayWithCacheLocked(e *Entry, byID map[string]*Entry) string {
	return entryTopicWithHistory(e, byID, sp.st.Workers, sp.entryByIDCachedLocked)
}

func entryTopicWithHistory(e *Entry, byID map[string]*Entry, workers map[string]*Worker, entry func(string) *Entry) string {
	lookup := func(id string) *Entry {
		if found := byID[id]; found != nil || entry == nil {
			return found
		}
		return entry(id)
	}
	cur := e
	for step := 0; step < 64 && cur != nil; step++ {
		if tp := cleanTopic(cur.Topic); tp != "" {
			return tp
		}
		if cur.Re != nil && cur.Re.Worker != "" {
			if w := workers[cur.Re.Worker]; w != nil {
				if tp := cleanTopic(w.Topic); tp != "" && workerMatchesEvent(w, cur.Re.WorkerID, quotedWorkerEventAt(cur.Re, cur.At, lookup), lookup) {
					return tp
				}
			}
		}
		if cur.Re == nil || cur.Re.Entry == "" {
			break
		}
		if next := byID[cur.Re.Entry]; next != nil {
			cur = next
		} else if entry != nil && step < 8 {
			cur = entry(cur.Re.Entry)
		} else {
			break
		}
	}
	return ""
}

// pendingForThreadLocked computes active unanswered --opt and --check Calico
// messages in thread (empty defaults to chat:main) within pendingMaxAge (24h).
//
// Tracked --opt/--check IDs (st.PendingIDs) fall back to SQLite when an entry
// has rolled off the 600-entry in-memory window within 24h. Pinned messages are
// completely separate and never included here.
// Output is sorted by priority: opt > check, newest first within each kind.
func (sp *Super) pendingForThreadLocked(thread string, now time.Time) []PendingItem {
	return sp.pendingForThreadWithMaxAgeLocked(thread, now, pendingMaxAge)
}

type superEntryIndex struct {
	byID    map[string]*Entry
	idxByID map[string]int
}

func (sp *Super) pendingForThreadWithMaxAgeLocked(thread string, now time.Time, optMaxAge time.Duration) []PendingItem {
	items, _ := sp.pendingForThreadWithIndexLocked(thread, now, optMaxAge)
	return items
}

func (sp *Super) pendingForThreadWithIndexLocked(thread string, now time.Time, optMaxAge time.Duration) ([]PendingItem, superEntryIndex) {
	return pendingForThread(sp.st, thread, now, optMaxAge, sp.entryByIDCachedLocked)
}

func pendingForThread(st *State, thread string, now time.Time, optMaxAge time.Duration, entry func(string) *Entry) ([]PendingItem, superEntryIndex) {
	th := normalizeThreadID(thread)
	es := st.Entries
	parentOf := make(map[string]string, len(es))
	byID := make(map[string]*Entry, len(es))
	idxByID := make(map[string]int, len(es))
	type userReplyRef struct {
		idx int
		ent *Entry
	}
	var userReplies []userReplyRef
	for i, x := range es {
		if x == nil || x.ID == "" {
			continue
		}
		byID[x.ID] = x
		idxByID[x.ID] = i
		if x.Re != nil && x.Re.Entry != "" {
			parentOf[x.ID] = x.Re.Entry
			if x.Role == "user" && normalizeThreadID(x.Thread) == th {
				userReplies = append(userReplies, userReplyRef{idx: i, ent: x})
			}
		}
	}

	resolvedByReply := func(e *Entry, startIdx int, eTopic string) bool {
		if len(userReplies) == 0 {
			return false
		}
		eNum := idNum(e.ID)
		for _, ur := range userReplies {
			if startIdx >= 0 && ur.idx <= startIdx {
				continue
			}
			next := ur.ent
			if startIdx < 0 && eNum > 0 && idNum(next.ID) > 0 && idNum(next.ID) <= eNum {
				continue
			}
			reID := next.Re.Entry
			if reID == e.ID {
				return true
			}
			// Only walk upward from reID to its ancestors: quoting an upstream
			// message must never cascade downward to close later descendant
			// pending cards in the same reply chain.
			if inReplyChain(reID, e.ID, parentOf) {
				nextTopic := effectiveEntryTopicInMap(next, byID, st.Workers)
				if topicsConflict(eTopic, nextTopic) {
					continue
				}
				return true
			}
		}
		return false
	}

	var out []PendingItem
	seen := map[string]bool{}
	considerAction := func(e *Entry, idx int) {
		if e == nil || e.Role != "calico" || normalizeThreadID(e.Thread) != th || e.ID == "" || seen[e.ID] {
			return
		}
		if len(e.Options) == 0 && !e.Check {
			return
		}
		if st.Dismissed[e.ID] || e.Pick != nil || isRetiredPeerApproval(e) {
			return
		}
		opts := cleanOptions(e.Options)
		if len(opts) == 0 && !e.Check {
			return
		}
		if !now.IsZero() && !e.At.IsZero() && optMaxAge > 0 && now.Sub(e.At) > optMaxAge {
			return
		}
		if idx < 0 && e.Re != nil && e.Re.Entry != "" {
			if _, ok := parentOf[e.ID]; !ok {
				parentOf[e.ID] = e.Re.Entry
			}
		}
		topicDisplay := entryTopicWithHistory(e, byID, st.Workers, entry)
		if resolvedByReply(e, idx, normalizeTopicKey(topicDisplay)) {
			return
		}
		kind := "check"
		if len(opts) > 0 {
			kind = "opt"
		}
		seen[e.ID] = true
		out = append(out, PendingItem{
			ID:      e.ID,
			At:      e.At,
			Summary: pendingEntrySummary(e, opts),
			Topic:   topicDisplay,
			Options: opts,
			Check:   e.Check,
			Kind:    kind,
		})
	}

	for _, id := range st.PendingIDs {
		if id == "" || seen[id] {
			continue
		}
		e := byID[id]
		idx := -1
		if e != nil {
			idx = idxByID[id]
		} else {
			e = entry(id)
		}
		considerAction(e, idx)
	}
	for i, e := range es {
		considerAction(e, i)
	}

	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := pendingKindRank(out[i]), pendingKindRank(out[j])
		if ri != rj {
			return ri < rj
		}
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.After(out[j].At)
		}
		ni, nj := idNum(out[i].ID), idNum(out[j].ID)
		if ni != nj {
			return ni > nj
		}
		return out[i].ID > out[j].ID
	})
	return out, superEntryIndex{byID: byID, idxByID: idxByID}
}

// pendingWithin7Days reads the full seven-day history (SQLite + in-memory
// overlay), including newer replies that can resolve an older card. The flush
// lock keeps entries from rolling out of memory between the SQLite read and the
// in-memory overlay. Reused by stale follow-up, weekly review, morning brief,
// combined morning+weekly, and proactive check-in so routines can check old
// open cards beyond the 24h UI pendingMaxAge window.
func (sp *Super) pendingWithin7Days(now time.Time) []PendingItem {
	if sp == nil {
		return nil
	}
	const maxAge = 7 * 24 * time.Hour
	since := now.Add(-maxAge)
	sp.flushMu.Lock()
	defer sp.flushMu.Unlock()

	byID := map[string]*Entry{}
	if rdb := sp.readDB(); rdb != nil {
		if err := loadEntryRows(rdb, `SELECT data, source_label, source_url, source_handoff
			FROM entries WHERE at >= ? AND at <= ?`, func(e *Entry) { byID[e.ID] = e }, since.Unix(), now.Unix()); err != nil {
			log.Printf("pending 7d: read history: %v", err)
		}
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return nil
	}
	for _, e := range sp.st.Entries {
		if e != nil && e.ID != "" {
			byID[e.ID] = e
		}
	}
	entries := make([]*Entry, 0, len(byID))
	for _, e := range byID {
		if !e.At.Before(since) && !e.At.After(now) {
			entries = append(entries, e)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i].ID, entries[j].ID
		if na, nb := idNum(a), idNum(b); na != nb {
			return na < nb
		}
		return a < b
	})
	snapshot := State{Entries: entries, Dismissed: sp.st.Dismissed, Workers: sp.st.Workers}
	items, _ := pendingForThread(&snapshot, mainThread, now, maxAge, sp.entryByIDCachedLocked)
	return items
}

// resolvePendingChainForUserReplyLocked durably closes tracked --opt/--check
// items resolved via reply chain by userEntry so they never resurrect after
// userEntry rolls off the 600-entry memory window. Caller holds sp.mu.
func (sp *Super) resolvePendingChainForUserReplyLocked(userEntry *Entry, thread string) []string {
	if sp == nil || sp.st == nil || len(sp.st.PendingIDs) == 0 || userEntry == nil || userEntry.Role != "user" {
		return nil
	}
	if userEntry.Re == nil || userEntry.Re.Entry == "" {
		return nil
	}
	th := normalizeThreadID(thread)
	es := sp.st.Entries
	byID := make(map[string]*Entry, len(es))
	parentOf := make(map[string]string, len(es))
	for _, x := range es {
		if x == nil || x.ID == "" {
			continue
		}
		byID[x.ID] = x
		if x.Re != nil && x.Re.Entry != "" {
			parentOf[x.ID] = x.Re.Entry
		}
	}
	reID := userEntry.Re.Entry
	// Seed parentOf along reID's ancestor chain (falling back to SQLite for
	// off-window entries) so quoting a reply still closes tracked ancestor
	// pending items without ever cascading downward to descendants.
	cur := reID
	for step := 0; step < 64 && cur != ""; step++ {
		if p, ok := parentOf[cur]; ok {
			cur = p
			continue
		}
		anc := byID[cur]
		if anc == nil {
			anc = sp.entryByIDCachedLocked(cur)
		}
		if anc == nil || anc.Re == nil || anc.Re.Entry == "" {
			break
		}
		parentOf[cur] = anc.Re.Entry
		cur = anc.Re.Entry
	}
	userTopic := normalizeTopicKey(sp.effectiveEntryTopicDisplayWithCacheLocked(userEntry, byID))
	var closed []string
	kept := make([]string, 0, len(sp.st.PendingIDs))
	for _, id := range sp.st.PendingIDs {
		e := sp.entryByIDCachedLocked(id)
		if e == nil || normalizeThreadID(e.Thread) != th {
			kept = append(kept, id)
			continue
		}
		match := reID == id
		if !match && inReplyChain(reID, id, parentOf) {
			eTopic := normalizeTopicKey(sp.effectiveEntryTopicDisplayWithCacheLocked(e, byID))
			if !topicsConflict(eTopic, userTopic) {
				match = true
			}
		}
		if match {
			isAction := e.Role == "calico" && (len(cleanOptions(e.Options)) > 0 || e.Check)
			alreadyResolved := sp.st.Dismissed[id] || (e.Pick != nil && e.Pick.State != PickStateReceded)
			if isAction && !alreadyResolved {
				if sp.st.Dismissed == nil {
					sp.st.Dismissed = map[string]bool{}
				}
				sp.st.Dismissed[id] = true
				at := userEntry.At
				if at.IsZero() {
					at = time.Now()
				}
				e.Pick = &DecisionPick{
					State: "custom",
					Text:  strings.TrimSpace(userEntry.Text),
					At:    at,
				}
				sp.persistEntryMutationLocked(e)
				sp.resolveDreamSkillsForEntryLocked(id, classifyDreamSkillDecisionReason("custom", userEntry.Text), at)
				sp.dropNotifyBufLocked(map[string]bool{id: true})
			}
			sp.revokeApprovalForEntryLocked(id)
			closed = append(closed, id)
			continue
		}
		kept = append(kept, id)
	}
	if len(closed) > 0 {
		sp.st.PendingIDs = kept
		for _, id := range closed {
			sp.pruneEntryCacheIfUnusedLocked(id)
		}
		sp.changedLocked()
	}
	return closed
}

// resolveQuotedPendingLocked implements Rule 1: when the human sends a quoted
// plain-text reply referencing an unresolved --opt (including a soft-receded
// one) or --check Calico entry in the same thread, settle it as "custom" and
// record Dismissed durably. Caller holds sp.mu.
func (sp *Super) resolveQuotedPendingLocked(target *Entry, thread, text string, now time.Time, inPlace bool) bool {
	if target == nil || target.ID == "" || target.Role != "calico" {
		return false
	}
	if normalizeThreadID(target.Thread) != normalizeThreadID(thread) {
		return false
	}
	hasOpts := len(cleanOptions(target.Options)) > 0
	if !hasOpts && !target.Check {
		return false
	}
	if target.Pick != nil && target.Pick.State != PickStateReceded {
		return false
	}
	if sp.st.Dismissed[target.ID] {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	if sp.st.Dismissed == nil {
		sp.st.Dismissed = map[string]bool{}
	}
	target.Pick = &DecisionPick{
		State:   "custom",
		Text:    strings.TrimSpace(text),
		At:      now,
		InPlace: inPlace,
	}
	sp.st.Dismissed[target.ID] = true
	sp.untrackPendingLocked(target.ID)
	sp.revokeApprovalForEntryLocked(target.ID)
	sp.persistEntryMutationLocked(target)
	sp.resolveDreamSkillsForEntryLocked(target.ID, classifyDreamSkillDecisionReason("custom", text), now)
	sp.dropNotifyBufLocked(map[string]bool{target.ID: true})
	sp.changedLocked()
	return true
}

// isExternalUserFollow reports whether a user entry originated from an external
// channel, bridge, or forwarded message (Feishu, SourceLabel/SourceURL, or an
// external structured quote). External messages without an explicit reference
// to an older decision card (Re.Entry != old.ID) must never act as same-topic
// progression signals for existing cards.
func isExternalUserFollow(e *Entry) bool {
	if e == nil {
		return false
	}
	return isExternalEntry(e) || isExternalQuote(e.Re)
}

// optionSetsSubstantiallyOverlap reports whether two option sets share
// substantial decision intent: either optionSetsDuplicate holds, or one set
// completely contains the other with at least dupOptMinShared (2) identical
// labels (covering 2->3 option expansion or 3->2 narrowing without matching
// unrelated cards that merely share a single generic label like "暂缓").
func optionSetsSubstantiallyOverlap(a, b []string) bool {
	if optionSetsDuplicate(a, b) {
		return true
	}
	sa, sb := optLabelSet(a), optLabelSet(b)
	if len(sa) < dupOptMinShared || len(sb) < dupOptMinShared {
		return false
	}
	shared := 0
	for k := range sa {
		if _, ok := sb[k]; ok {
			shared++
		}
	}
	return shared >= dupOptMinShared && (shared == len(sa) || shared == len(sb))
}

// recedeAdjacentOptionLocked implements Rule 2: when the human sends an
// unquoted plain-text message in thread, inspect ONLY the immediately
// preceding same-topic chat message (user or calico; system/worker events —
// and, when userEntry has an explicit topic, entries from conflicting topics —
// are skipped) before beforeIdx. If that single entry is an open --opt card
// sharing the exact same effective topic (or both untagged) created within
// adjacentRecedeMaxAge (5 minutes), mark it PickStateReceded so it leaves the
// pending count/bar while staying softly dimmed and clickable in the stream.
// Cross-topic cards, earlier pending cards, and --check cards are never
// touched. Returns the receded entry ID, or "" if nothing changed.
// Caller holds sp.mu.
func (sp *Super) recedeAdjacentOptionLocked(thread string, beforeIdx int, userEntry *Entry, now time.Time) string {
	th := normalizeThreadID(thread)
	if beforeIdx > len(sp.st.Entries) {
		beforeIdx = len(sp.st.Entries)
	}
	if beforeIdx <= 0 {
		return ""
	}
	if now.IsZero() {
		now = time.Now()
	}
	byID := make(map[string]*Entry, len(sp.st.Entries))
	for _, x := range sp.st.Entries {
		if x != nil && x.ID != "" {
			byID[x.ID] = x
		}
	}
	uTopic := effectiveEntryTopicInMap(userEntry, byID, sp.st.Workers)
	// External forwards/channel messages must never auto-recede a named-topic
	// card (including via topic backbind); bridged messages carrying external
	// source badges/URLs/quotes never auto-recede even untagged cards. Direct
	// unquoted Feishu P2P replies without external badges still keep Rule 2 for
	// untagged chat:main cards.
	if userEntry != nil && isExternalUserFollow(userEntry) {
		if uTopic != "" || cleanSourceLabel(userEntry.SourceLabel) != "" || cleanSourceURL(userEntry.SourceURL) != "" || isExternalQuote(userEntry.Re) {
			return ""
		}
	}
	var prev *Entry
	var prevTopic string
	for i := beforeIdx - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e == nil || normalizeThreadID(e.Thread) != th {
			continue
		}
		if e.Role == "event" {
			continue
		}
		eTopic := effectiveEntryTopicInMap(e, byID, sp.st.Workers)
		if uTopic != "" && eTopic != uTopic {
			continue
		}
		prev = e
		prevTopic = eTopic
		break
	}
	if prev == nil || prev.Role != "calico" || prev.ID == "" {
		return ""
	}
	// Cross-topic safety: require the exact same effective topic (or both
	// untagged). An unquoted user message arriving before topic classification
	// (uTopic == "") must never prematurely recede a named-topic --opt card;
	// if the router later binds the same topic onto the user message,
	// recedeAdjacentOptionForEntryLocked handles the recede then.
	if prevTopic != uTopic {
		return ""
	}
	// Strictly --opt cards only: pure --check todos never auto-recede.
	if len(cleanOptions(prev.Options)) == 0 {
		return ""
	}
	// Already settled, dismissed, or receded.
	if prev.Pick != nil || sp.st.Dismissed[prev.ID] {
		return ""
	}
	if prev.At.IsZero() {
		return ""
	}
	age := now.Sub(prev.At)
	if age < 0 {
		age = 0
	}
	if age > adjacentRecedeMaxAge {
		return ""
	}
	prev.Pick = &DecisionPick{State: PickStateReceded, At: now}
	sp.untrackPendingLocked(prev.ID)
	sp.persistEntryMutationLocked(prev)
	sp.dropNotifyBufLocked(map[string]bool{prev.ID: true})
	sp.changedLocked()
	return prev.ID
}

// recedeAdjacentOptionForEntryLocked re-evaluates Rule 2 for an unquoted user
// entry after a topic is backbound onto it (e.g. via reply/spawn --topic).
// Caller holds sp.mu.
func (sp *Super) recedeAdjacentOptionForEntryLocked(eid string) string {
	idx := sp.entryIndexLocked(eid)
	if idx <= 0 {
		return ""
	}
	u := sp.st.Entries[idx]
	if u == nil || u.Role != "user" || u.Re != nil {
		return ""
	}
	return sp.recedeAdjacentOptionLocked(u.Thread, idx, u, u.At)
}

type topicUserFollow struct {
	idx      int
	reID     string
	reIdx    int
	reIsDec  bool
	reKnown  bool
	external bool
}

// collectTopicUserFollowsLocked gathers all qualifying user messages before
// beforeIdx in the same thread and canonical topic, along with metadata about
// any entry they quote, so both recedeTopicProgressedOptionsLocked and
// supersedeTopicProgressedOptionsLocked share the exact same Signal (a)
// progression predicate. External channel/bridge messages that do not
// explicitly quote an internal entry are excluded so forwarded chats never
// recede or supersede unrelated same-topic decision cards. Caller holds sp.mu.
func (sp *Super) collectTopicUserFollowsLocked(th, rTopic string, beforeIdx int, byID map[string]*Entry, idxByID map[string]int) []topicUserFollow {
	var userFollows []topicUserFollow
	for j := 0; j < beforeIdx; j++ {
		u := sp.st.Entries[j]
		if u == nil || u.Role != "user" || normalizeThreadID(u.Thread) != th {
			continue
		}
		if effectiveEntryTopicInMap(u, byID, sp.st.Workers) != rTopic {
			continue
		}
		ext := isExternalUserFollow(u)
		if ext && (u.Re == nil || u.Re.Entry == "") {
			continue
		}
		uf := topicUserFollow{idx: j, reIdx: -1, external: ext}
		if u.Re != nil && u.Re.Entry != "" {
			uf.reID = u.Re.Entry
			if reEntry := byID[uf.reID]; reEntry != nil {
				uf.reKnown = true
				uf.reIdx = idxByID[uf.reID]
				uf.reIsDec = reEntry.Role == "calico" && (len(cleanOptions(reEntry.Options)) > 0 || reEntry.Check)
			}
		}
		userFollows = append(userFollows, uf)
	}
	return userFollows
}

// hasTopicUserProgression reports whether userFollows contains at least one
// qualifying same-topic user message strictly after candIdx. A user message
// quoting an earlier upstream entry (reIdx < candIdx) or a different decision
// card is a side-branch / targeted reply and must never recede or supersede a
// later open --opt card. External messages only qualify when they explicitly
// quote candID itself.
func hasTopicUserProgression(candID string, candIdx int, userFollows []topicUserFollow) bool {
	for k := len(userFollows) - 1; k >= 0; k-- {
		uf := userFollows[k]
		if uf.idx <= candIdx {
			break
		}
		if uf.external {
			if uf.reID == candID {
				return true
			}
			continue
		}
		if uf.reID == "" || uf.reID == candID || (uf.reKnown && !uf.reIsDec && uf.reIdx > candIdx) {
			return true
		}
	}
	return false
}

// hasExplicitCandUserFollow reports whether any same-topic user message strictly
// after candIdx explicitly references candID (or, for non-external messages,
// replies along candID's descendant chain).
func hasExplicitCandUserFollow(candID string, candIdx int, userFollows []topicUserFollow, parentOf map[string]string) bool {
	for k := len(userFollows) - 1; k >= 0; k-- {
		uf := userFollows[k]
		if uf.idx <= candIdx {
			break
		}
		if uf.reID == "" {
			continue
		}
		if uf.reID == candID {
			return true
		}
		if !uf.external && inReplyChain(uf.reID, candID, parentOf) {
			return true
		}
	}
	return false
}

func withinBurstWindow(a, b time.Time, max time.Duration) bool {
	if a.IsZero() || b.IsZero() {
		return false
	}
	d := b.Sub(a)
	if d < 0 {
		d = -d
	}
	return d <= max
}

// recedeTopicProgressedOptionsLocked relaxes Rule 2 for named-topic threads:
// when Calico posts a substantive progression reply in a named topic, any
// earlier still-open --opt card in the exact same thread and canonical topic
// that has at least one subsequent qualifying user message in the same topic
// before this Calico reply is marked PickStateReceded — even if more than
// adjacentRecedeMaxAge (5 minutes) has elapsed or other topics were
// interleaved in between.
//
// Safety invariants:
//   - Requires a non-empty canonical topic on calicoReply (untagged chat never
//     triggers this rule).
//   - Never touches --opt cards from a different topic or untagged cards.
//   - Never touches pure --check items (only cards with options).
//   - Requires a subsequent user message in the same topic between the old
//     --opt card and calicoReply (a follow-up Calico note alone never recedes).
//   - A user message explicitly targeting a DIFFERENT --opt/--check card does
//     not count as answering a sibling --opt card.
//
// Caller holds sp.mu.
func (sp *Super) recedeTopicProgressedOptionsLocked(calicoReply *Entry, now time.Time) []string {
	if sp == nil || sp.st == nil || calicoReply == nil || calicoReply.Role != "calico" || calicoReply.ID == "" {
		return nil
	}
	if len(calicoReply.SwitchOptions) > 0 || calicoReply.Tone == "peer-note" || strings.TrimSpace(calicoReply.Text) == "" {
		return nil
	}
	rIdx := sp.entryIndexLocked(calicoReply.ID)
	if rIdx <= 0 {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	th := normalizeThreadID(calicoReply.Thread)
	byID := make(map[string]*Entry, len(sp.st.Entries))
	idxByID := make(map[string]int, len(sp.st.Entries))
	for idx, x := range sp.st.Entries {
		if x != nil && x.ID != "" {
			byID[x.ID] = x
			idxByID[x.ID] = idx
		}
	}
	rTopic := effectiveEntryTopicInMap(calicoReply, byID, sp.st.Workers)
	if rTopic == "" {
		return nil
	}

	userFollows := sp.collectTopicUserFollowsLocked(th, rTopic, rIdx, byID, idxByID)
	if len(userFollows) == 0 {
		return nil
	}

	var receded []string
	recededSet := map[string]bool{}
	for i := 0; i < rIdx; i++ {
		cand := sp.st.Entries[i]
		if cand == nil || cand.Role != "calico" || cand.ID == "" || normalizeThreadID(cand.Thread) != th {
			continue
		}
		// Strictly --opt cards only: pure --check todos never auto-recede.
		if len(cleanOptions(cand.Options)) == 0 || len(cand.SwitchOptions) > 0 {
			continue
		}
		if cand.Pick != nil || sp.st.Dismissed[cand.ID] {
			continue
		}
		if effectiveEntryTopicInMap(cand, byID, sp.st.Workers) != rTopic {
			continue
		}
		if !hasTopicUserProgression(cand.ID, i, userFollows) {
			continue
		}
		cand.Pick = &DecisionPick{State: PickStateReceded, At: now}
		sp.untrackPendingLocked(cand.ID)
		sp.persistEntryMutationLocked(cand)
		receded = append(receded, cand.ID)
		recededSet[cand.ID] = true
	}
	if len(receded) > 0 {
		sp.dropNotifyBufLocked(recededSet)
		sp.changedLocked()
	}
	return receded
}

// supersedeTopicProgressedOptionsLocked upgrades earlier open or softly
// receded --opt cards in the exact same thread and canonical named topic to
// PickStateSuperseded (pointing at newE, with chain compression) when Calico
// writes a newer --opt card strongly associated with cand:
//
//  1. Explicit link: newE directly replies to cand (or continues cand's reply
//     chain), or a same-topic user message strictly after cand explicitly
//     references cand (or, for non-external user messages, cand's descendant
//     chain).
//  2. Substantial option overlap + human progression: newE and cand pass
//     optionSetsSubstantiallyOverlap AND a qualifying non-external same-topic
//     human progression signal exists — either Signal (a) in (idx(cand),
//     idx(newE)) via hasTopicUserProgression, or Signal (b) <=5m
//     burst-inversion where cand replied to non-external candOrigin and newE
//     replied to unquoted non-external uNew in (originIdx, idx(cand)).
//
// Safety invariants:
//   - Requires a non-empty canonical topic on newE (cross-topic and untagged
//     cards are strictly isolated).
//   - Never hard-supersedes an unrelated same-topic card that has neither an
//     explicit reference/reply-chain link nor substantial option overlap.
//   - External channel/bridge messages without an explicit reference to cand
//     never act as progression signals.
//   - Skips SwitchOptions and peer-note replies; never touches pure --check
//     cards or SwitchOptions cards.
//   - Protects parallel sibling --opt cards emitted without a qualifying signal
//     (including two cards replying to the same user turn).
//
// Caller holds sp.mu.
func (sp *Super) supersedeTopicProgressedOptionsLocked(newE *Entry, now time.Time) []string {
	if sp == nil || sp.st == nil || newE == nil || newE.Role != "calico" || newE.ID == "" {
		return nil
	}
	if len(cleanOptions(newE.Options)) == 0 || len(newE.SwitchOptions) > 0 || newE.Tone == "peer-note" {
		return nil
	}
	if newE.Pick != nil && newE.Pick.State == PickStateSuperseded {
		return nil
	}
	newIdx := sp.entryIndexLocked(newE.ID)
	if newIdx <= 0 {
		return nil
	}
	if now.IsZero() {
		now = newE.At
	}
	if now.IsZero() {
		now = time.Now()
	}
	th := normalizeThreadID(newE.Thread)
	byID := make(map[string]*Entry, len(sp.st.Entries))
	idxByID := make(map[string]int, len(sp.st.Entries))
	parentOf := make(map[string]string, len(sp.st.Entries))
	for idx, x := range sp.st.Entries {
		if x != nil && x.ID != "" {
			byID[x.ID] = x
			idxByID[x.ID] = idx
			if x.Re != nil && x.Re.Entry != "" {
				parentOf[x.ID] = x.Re.Entry
			}
		}
	}
	rTopic := effectiveEntryTopicInMap(newE, byID, sp.st.Workers)
	if rTopic == "" {
		return nil
	}

	userFollows := sp.collectTopicUserFollowsLocked(th, rTopic, newIdx, byID, idxByID)

	// Signal (b) pre-check: newE explicitly replies to an unquoted, non-external
	// same-topic user message uNew in the same thread.
	var uNew *Entry
	uNewIdx := -1
	newReID := ""
	if newE.Re != nil && newE.Re.Entry != "" {
		newReID = newE.Re.Entry
		if u := byID[newReID]; u != nil && u.Role == "user" &&
			!isExternalUserFollow(u) &&
			normalizeThreadID(u.Thread) == th && u.Re == nil &&
			effectiveEntryTopicInMap(u, byID, sp.st.Workers) == rTopic {
			if idx, ok := idxByID[u.ID]; ok && idx < newIdx {
				uNew = u
				uNewIdx = idx
			}
		}
	}
	if len(userFollows) == 0 && uNew == nil && newReID == "" {
		return nil
	}

	var superseded []string
	supersededSet := map[string]bool{}
	for i := 0; i < newIdx; i++ {
		cand := sp.st.Entries[i]
		if cand == nil || cand.ID == "" || cand.ID == newE.ID || normalizeThreadID(cand.Thread) != th {
			continue
		}
		if len(cand.SwitchOptions) > 0 || !sp.optionCardOpenLocked(cand) {
			continue
		}
		if effectiveEntryTopicInMap(cand, byID, sp.st.Workers) != rTopic {
			continue
		}
		if sp.approvalScopesConflictLocked(cand, newE) {
			continue
		}

		explicitLink := newReID != "" && (newReID == cand.ID || inReplyChain(newReID, cand.ID, parentOf))
		if !explicitLink {
			explicitLink = hasExplicitCandUserFollow(cand.ID, i, userFollows, parentOf)
		}
		if explicitLink {
			if sp.markSupersededLocked(cand, newE.ID, now) {
				superseded = append(superseded, cand.ID)
				supersededSet[cand.ID] = true
			}
			continue
		}

		if !optionSetsSubstantiallyOverlap(cand.Options, newE.Options) {
			continue
		}

		progressed := hasTopicUserProgression(cand.ID, i, userFollows)
		if !progressed && uNew != nil && uNewIdx < i && cand.Re != nil && cand.Re.Entry != "" {
			if candOrigin := byID[cand.Re.Entry]; candOrigin != nil &&
				candOrigin.Role == "user" && !isExternalUserFollow(candOrigin) &&
				normalizeThreadID(candOrigin.Thread) == th &&
				!topicsConflict(effectiveEntryTopicInMap(candOrigin, byID, sp.st.Workers), rTopic) {
				if originIdx, ok := idxByID[candOrigin.ID]; ok && originIdx < uNewIdx &&
					withinBurstWindow(candOrigin.At, uNew.At, adjacentRecedeMaxAge) &&
					withinBurstWindow(uNew.At, cand.At, adjacentRecedeMaxAge) {
					progressed = true
				}
			}
		}
		if !progressed {
			continue
		}
		if sp.markSupersededLocked(cand, newE.ID, now) {
			superseded = append(superseded, cand.ID)
			supersededSet[cand.ID] = true
		}
	}
	if len(superseded) > 0 {
		sp.dropNotifyBufLocked(supersededSet)
		sp.changedLocked()
	}
	return superseded
}

// DismissAll implements Rule 3: idempotently marks all currently pending items
// in thread (default chat:main), or the specified subset of IDs if non-empty,
// as dismissed, persists immediately, wakes SSE subscribers, and syncs
// external cards. Returns the slice of newly dismissed entry IDs.
func (sp *Super) DismissAll(thread string, ids []string) []string {
	th := normalizeThreadID(thread)
	now := sp.now()

	sp.mu.Lock()
	var targets []string
	seen := map[string]bool{}
	if len(ids) > 0 {
		for _, id := range cleanEntryIDList(ids) {
			if seen[id] {
				continue
			}
			if e := sp.entryByIDCachedLocked(id); e != nil && normalizeThreadID(e.Thread) != th {
				sp.pruneEntryCacheIfUnusedLocked(id)
				continue
			}
			seen[id] = true
			targets = append(targets, id)
		}
	} else {
		for _, p := range sp.pendingForThreadLocked(th, now) {
			if p.ID == "" || seen[p.ID] {
				continue
			}
			seen[p.ID] = true
			targets = append(targets, p.ID)
		}
	}

	dismissed := make([]string, 0, len(targets))
	dismissedSet := map[string]bool{}
	syncIDs := make([]string, 0, len(targets))
	dirtyPending := false
	for _, id := range targets {
		if sp.st.Dismissed == nil {
			sp.st.Dismissed = map[string]bool{}
		}
		e := sp.entryByIDCachedLocked(id)
		isAction := e == nil || (e.Role == "calico" && (len(cleanOptions(e.Options)) > 0 || e.Check))
		alreadyResolved := e != nil && e.Pick != nil && e.Pick.State != PickStateReceded
		untracked := sp.untrackPendingLocked(id)
		if alreadyResolved {
			if untracked {
				dirtyPending = true
			}
			sp.pruneEntryCacheIfUnusedLocked(id)
			continue
		}
		changed := untracked
		if isAction && !sp.st.Dismissed[id] {
			sp.st.Dismissed[id] = true
			changed = true
		}
		if e != nil && isAction && (e.Pick == nil || e.Pick.State == PickStateReceded) {
			e.Pick = &DecisionPick{State: "dismissed", At: now}
			sp.persistEntryMutationLocked(e)
			changed = true
		}
		if isAction {
			sp.resolveDreamSkillsForEntryLocked(id, "dismissed", now)
			sp.revokeApprovalForEntryLocked(id)
		}
		sp.pruneEntryCacheIfUnusedLocked(id)
		if changed {
			dismissed = append(dismissed, id)
			dismissedSet[id] = true
			if isAction {
				syncIDs = append(syncIDs, id)
			}
		}
	}
	if len(dismissed) > 0 {
		sp.dropNotifyBufLocked(dismissedSet)
		sp.changedLocked()
	} else if dirtyPending {
		sp.changedLocked()
	}
	hasDB := sp.db != nil
	mgr := sp.integrations
	sp.mu.Unlock()

	if (len(dismissed) > 0 || dirtyPending) && hasDB {
		sp.flush()
	}
	if len(syncIDs) > 0 && mgr != nil {
		idsCopy := append([]string(nil), syncIDs...)
		go func() {
			for _, id := range idsCopy {
				mgr.SyncResolved(context.Background(), id, "已在网页端标记已处理", "")
			}
		}()
	}
	return dismissed
}

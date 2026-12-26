package calico

import (
	"strings"
	"time"
)

// Automatic supersession of duplicate quick-option groups (#t17087).
//
// When Calico writes a new --opt card whose choice set duplicates a still-open
// card in the same thread (the same decision asked again), the older card is
// closed as "superseded" instead of leaving two bright primary button groups
// stacked in the timeline and the pending bar. The same cleanup runs when the
// human answers one card of an exact-duplicate set. Matching is deliberately
// conservative so parallel cards about different topics never touch each
// other:
//
//   - exact rule: normalized option sets are identical (whitespace/order/
//     duplicate-insensitive);
//   - fuzzy rule: set Jaccard similarity >= dupOptJaccardFloor AND at least
//     dupOptMinShared option labels are exactly equal.
//
// All helpers here follow the Super locking convention: callers hold sp.mu.

const (
	// PickStateSuperseded marks a decision card closed because a newer card
	// with the same/near-same option set replaced it (an automatic Hub action,
	// not a human answer).
	PickStateSuperseded = "superseded"

	// dupOptScanEntries bounds how many recent same-thread entries are walked
	// backwards/forwards when looking for a duplicate.
	dupOptScanEntries = 20
	// dupOptScanAge bounds the age of an older open card eligible for
	// automatic supersession on write/answer paths.
	dupOptScanAge = 30 * time.Minute
	// dupOptJaccardFloor is the fuzzy-match similarity gate (see package doc).
	dupOptJaccardFloor = 0.67
	// dupOptMinShared is the minimum number of exactly-equal option labels
	// required by the fuzzy rule.
	dupOptMinShared = 2
)

// normOptLabel normalizes one option label for comparison: surrounding and
// internal whitespace runs collapse to single spaces. Option labels are
// cleaned at write time, but this also tolerates hand-built/test entries.
func normOptLabel(s string) string { return strings.Join(strings.Fields(s), " ") }

// optLabelSet returns the normalized, de-duplicated set of option labels.
func optLabelSet(opts []string) map[string]struct{} {
	set := make(map[string]struct{}, len(opts))
	for _, o := range opts {
		if n := normOptLabel(o); n != "" {
			set[n] = struct{}{}
		}
	}
	return set
}

// sameOptionSet reports whether two option lists are the same choice set after
// whitespace normalization (order- and duplicate-insensitive).
func sameOptionSet(a, b []string) bool {
	sa, sb := optLabelSet(a), optLabelSet(b)
	if len(sa) == 0 || len(sa) != len(sb) {
		return false
	}
	for k := range sa {
		if _, ok := sb[k]; !ok {
			return false
		}
	}
	return true
}

// optionSetsDuplicate reports whether two open option groups are the same
// decision: exact set equality, or a near-identical set passing the fuzzy
// gate (Jaccard >= 0.67 with at least two identical labels).
func optionSetsDuplicate(a, b []string) bool {
	if sameOptionSet(a, b) {
		return true
	}
	sa, sb := optLabelSet(a), optLabelSet(b)
	if len(sa) == 0 || len(sb) == 0 {
		return false
	}
	shared := 0
	for k := range sa {
		if _, ok := sb[k]; ok {
			shared++
		}
	}
	if shared < dupOptMinShared {
		return false
	}
	union := len(sa) + len(sb) - shared
	if union <= 0 {
		return false
	}
	return float64(shared)/float64(union) >= dupOptJaccardFloor
}

// normalizeThreadID maps the empty thread (legacy entries and the default
// Reply target) to mainThread so dedup is scoped to real conversations.
func normalizeThreadID(t string) string {
	t = strings.TrimSpace(t)
	if t == "" {
		return mainThread
	}
	return t
}

// normalizeEntryIDToken strips surrounding whitespace and an optional leading
// "#" so callers can pass either "e123" or "#e123".
func normalizeEntryIDToken(raw string) string {
	return strings.TrimPrefix(strings.TrimSpace(raw), "#")
}

// cleanEntryIDList splits comma-separated entry IDs, strips optional leading
// "#", drops blanks, and deduplicates while preserving order.
func cleanEntryIDList(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	var out []string
	seen := make(map[string]bool, len(raw))
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			id := normalizeEntryIDToken(part)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// optionCardOpenLocked reports whether e is a Calico option card that still
// awaits a human action (including softly receded cards whose buttons remain
// clickable so they can cleanly upgrade to superseded when a newer card
// replaces them). Caller holds sp.mu.
func (sp *Super) optionCardOpenLocked(e *Entry) bool {
	if e == nil || e.Role != "calico" || e.ID == "" || len(cleanOptions(e.Options)) == 0 {
		return false
	}
	if sp.st.Dismissed[e.ID] {
		return false
	}
	if e.Pick != nil && e.Pick.State != PickStateReceded {
		return false
	}
	return true
}

// pendingCardOpenLocked reports whether e is a Calico pending card (--opt or
// --check, including softly receded --opt cards) that still awaits closure.
// Caller holds sp.mu.
func (sp *Super) pendingCardOpenLocked(e *Entry) bool {
	if e == nil || e.Role != "calico" || e.ID == "" {
		return false
	}
	if len(cleanOptions(e.Options)) == 0 && !e.Check {
		return false
	}
	if sp.st.Dismissed[e.ID] {
		return false
	}
	if e.Pick != nil && e.Pick.State != PickStateReceded {
		return false
	}
	return true
}

// markSupersededLocked closes an open option card as replaced by newerID. It
// records a superseded DecisionPick (driving the grey receipt UI and pending
// exclusion) and the durable Dismissed marker. Caller holds sp.mu.
// Returns true when the entry actually changed.
//
// Chain compression: when e itself is later superseded by newerID, any older
// receipt whose By pointed at e is redirected to newerID, so every grey
// receipt in a duplicate cluster jumps straight to the currently live card
// instead of walking a chain of intermediate receipts.
func (sp *Super) markSupersededLocked(e *Entry, newerID string, at time.Time) bool {
	if !sp.optionCardOpenLocked(e) {
		return false
	}
	return sp.markCardSupersededLocked(e, newerID, at)
}

func (sp *Super) markCardSupersededLocked(e *Entry, newerID string, at time.Time) bool {
	if !sp.pendingCardOpenLocked(e) || newerID == "" || newerID == e.ID {
		return false
	}
	newer := sp.findEntryLocked(newerID)
	if newer != nil && newer.Pick != nil && newer.Pick.State == PickStateSuperseded {
		return false
	}
	if sp.st.Dismissed == nil {
		sp.st.Dismissed = map[string]bool{}
	}
	if at.IsZero() {
		at = time.Now()
	}
	e.Pick = &DecisionPick{State: PickStateSuperseded, At: at, By: newerID}
	sp.st.Dismissed[e.ID] = true
	sp.untrackPendingLocked(e.ID)
	sp.revokeApprovalForEntryLocked(e.ID)
	sp.persistEntryMutationLocked(e)
	sp.relinkTimersLocked(e.ID, newerID)
	if newer != nil && newer.Pick != nil &&
		(newer.Pick.State == "picked" || newer.Pick.State == "custom" || newer.Pick.State == "dismissed") {
		sp.resolveDreamSkillsForEntryLocked(e.ID, newer.Pick.State, at)
	} else if !sp.pendingCardOpenLocked(newer) {
		sp.resolveDreamSkillsForEntryLocked(e.ID, "dismissed", at)
	} else {
		sp.rebindDreamSkillsEntryLocked(e.ID, newerID)
	}
	for _, x := range sp.st.Entries {
		if x != nil && x != e && x.ID != newerID && x.Pick != nil &&
			x.Pick.State == PickStateSuperseded && x.Pick.By == e.ID {
			pk := *x.Pick
			pk.By = newerID
			x.Pick = &pk
			sp.persistEntryMutationLocked(x)
		}
	}
	return true
}

// supersedeExplicitOnWriteLocked closes open pending cards explicitly listed
// via `calico reply --supersedes`, marking each as superseded by newE. Unlike
// automatic duplicate detection, explicit supersession is not restricted by
// age, option similarity, or topic equality, while preserving same-thread
// isolation and skipping already-resolved or non-pending entries. Returns the
// IDs closed. Caller holds sp.mu.
func (sp *Super) supersedeExplicitOnWriteLocked(newE *Entry, targetIDs []string, now time.Time) []string {
	ids := cleanEntryIDList(targetIDs)
	if newE == nil || newE.ID == "" || len(ids) == 0 {
		return nil
	}
	if now.IsZero() {
		now = newE.At
	}
	if now.IsZero() {
		now = time.Now()
	}
	thread := normalizeThreadID(newE.Thread)
	var closed []string
	closedSet := map[string]bool{}
	for _, id := range ids {
		if id == newE.ID {
			continue
		}
		old := sp.entryByIDCachedLocked(id)
		if old == nil || normalizeThreadID(old.Thread) != thread {
			continue
		}
		if sp.markCardSupersededLocked(old, newE.ID, now) {
			closed = append(closed, old.ID)
			closedSet[old.ID] = true
		}
	}
	if len(closed) > 0 {
		sp.dropNotifyBufLocked(closedSet)
		sp.changedLocked()
	}
	return closed
}

// dropNotifyBufLocked removes still-buffered outbound notices for the given
// entry IDs (only notices not already sent instantly), so a card that was just
// auto-superseded is not pushed to external channels as a fresh actionable
// card. Caller holds sp.mu.
func (sp *Super) dropNotifyBufLocked(ids map[string]bool) {
	if len(ids) == 0 || len(sp.notifyBuf) == 0 {
		return
	}
	kept := sp.notifyBuf[:0]
	for _, n := range sp.notifyBuf {
		if n.entryID != "" && ids[n.entryID] && n.instant != instantNoticeSent {
			continue
		}
		kept = append(kept, n)
	}
	sp.notifyBuf = kept
}

// entryIndexLocked returns the index of id in sp.st.Entries, or -1.
// Caller holds sp.mu.
func (sp *Super) entryIndexLocked(id string) int {
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		if sp.st.Entries[i] != nil && sp.st.Entries[i].ID == id {
			return i
		}
	}
	return -1
}

// approvalScopesConflictLocked reports whether two option cards carry
// incompatible explicit approval scopes and therefore must not automatically
// supersede each other. When neither side has an explicit approval scope,
// returns false. When either side has an explicit scope,
// automatic supersession is allowed only when both Action and Target are
// non-empty and match exactly. Explicit --supersedes bypasses this guard.
// Caller holds sp.mu.
func (sp *Super) approvalScopesConflictLocked(old, newE *Entry) bool {
	if old == nil || newE == nil {
		return false
	}
	oldTok := sp.findApprovalByEntryLocked(old.ID)
	newTok := sp.findApprovalByEntryLocked(newE.ID)
	var oldAction, oldTarget, newAction, newTarget string
	if oldTok != nil {
		oldAction = strings.TrimSpace(oldTok.Action)
		oldTarget = strings.TrimSpace(oldTok.Target)
	}
	if newTok != nil {
		newAction = strings.TrimSpace(newTok.Action)
		newTarget = strings.TrimSpace(newTok.Target)
	}
	if !approvalTokenHasExplicitScope(oldTok) && !approvalTokenHasExplicitScope(newTok) {
		return false
	}
	if oldAction == "" || oldTarget == "" || newAction == "" || newTarget == "" {
		return true
	}
	return oldAction != newAction || oldTarget != newTarget
}

// supersedeDuplicatesOnWriteLocked is the write-time hook invoked right after
// a new option card newE is appended: close recent open cards in the same
// thread whose option set duplicates newE's. The scan walks at most
// dupOptScanEntries preceding same-thread entries and only considers cards
// younger than dupOptScanAge. Returns the IDs closed. Caller holds sp.mu.
func (sp *Super) supersedeDuplicatesOnWriteLocked(newE *Entry) []string {
	if newE == nil || len(newE.Options) == 0 {
		return nil
	}
	now := newE.At
	if now.IsZero() {
		now = time.Now()
	}
	thread := normalizeThreadID(newE.Thread)
	newIdx := sp.entryIndexLocked(newE.ID)
	if newIdx < 0 {
		return nil
	}
	byID := make(map[string]*Entry, len(sp.st.Entries))
	for _, x := range sp.st.Entries {
		if x != nil && x.ID != "" {
			byID[x.ID] = x
		}
	}
	newTopic := effectiveEntryTopicInMap(newE, byID, sp.st.Workers)
	var closed []string
	closedSet := map[string]bool{}
	sameThreadScanned := 0
	for i := newIdx - 1; i >= 0 && sameThreadScanned < dupOptScanEntries; i-- {
		old := sp.st.Entries[i]
		if old == nil || normalizeThreadID(old.Thread) != thread {
			continue
		}
		sameThreadScanned++
		if !sp.optionCardOpenLocked(old) {
			continue
		}
		if !old.At.IsZero() && now.Sub(old.At) > dupOptScanAge {
			continue
		}
		if effectiveEntryTopicInMap(old, byID, sp.st.Workers) != newTopic {
			continue
		}
		if (isPeerEventRef(old.Ref) || isPeerEventRef(newE.Ref)) && strings.TrimSpace(old.Ref) != strings.TrimSpace(newE.Ref) {
			continue
		}
		if sp.approvalScopesConflictLocked(old, newE) {
			continue
		}
		if optionSetsDuplicate(old.Options, newE.Options) {
			if sp.markSupersededLocked(old, newE.ID, now) {
				closed = append(closed, old.ID)
				closedSet[old.ID] = true
			}
		}
	}
	if len(closed) > 0 {
		sp.dropNotifyBufLocked(closedSet)
		sp.changedLocked()
	}
	return closed
}

// supersedeExactPeersOnPickLocked is the answer-time cleanup: once the human
// resolves target (tapped an option or sent a note on its card), close other
// recent open cards in the same thread with the EXACT same option set. It
// scans a bounded window on both sides of the target so answering either the
// older or the newer copy collapses the whole duplicate cluster. Returns the
// IDs closed. Caller holds sp.mu.
func (sp *Super) supersedeExactPeersOnPickLocked(target *Entry, now time.Time) []string {
	if target == nil || target.ID == "" || len(target.Options) == 0 {
		return nil
	}
	// Only an answered card ("picked" or "custom") may supersede exact-duplicate
	// peers; an already-superseded or receded card must never sweep live peers.
	if target.Pick == nil || (target.Pick.State != "picked" && target.Pick.State != "custom") {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}
	thread := normalizeThreadID(target.Thread)
	targetIdx := sp.entryIndexLocked(target.ID)
	if targetIdx < 0 {
		return nil
	}
	byID := make(map[string]*Entry, len(sp.st.Entries))
	for _, x := range sp.st.Entries {
		if x != nil && x.ID != "" {
			byID[x.ID] = x
		}
	}
	targetTopic := effectiveEntryTopicInMap(target, byID, sp.st.Workers)
	var closed []string
	closedSet := map[string]bool{}
	consider := func(old *Entry) {
		if old == nil || old.ID == target.ID || normalizeThreadID(old.Thread) != thread {
			return
		}
		if !sp.optionCardOpenLocked(old) {
			return
		}
		if !old.At.IsZero() && now.Sub(old.At) > dupOptScanAge {
			return
		}
		if effectiveEntryTopicInMap(old, byID, sp.st.Workers) != targetTopic {
			return
		}
		if sp.approvalScopesConflictLocked(old, target) {
			return
		}
		if sameOptionSet(old.Options, target.Options) {
			if sp.markSupersededLocked(old, target.ID, now) {
				closed = append(closed, old.ID)
				closedSet[old.ID] = true
			}
		}
	}
	scanned := 0
	for i := targetIdx - 1; i >= 0 && scanned < dupOptScanEntries; i-- {
		if normalizeThreadID(sp.st.Entries[i].Thread) == thread {
			scanned++
			consider(sp.st.Entries[i])
		}
	}
	scanned = 0
	for i := targetIdx + 1; i < len(sp.st.Entries) && scanned < dupOptScanEntries; i++ {
		if normalizeThreadID(sp.st.Entries[i].Thread) == thread {
			scanned++
			consider(sp.st.Entries[i])
		}
	}
	if len(closed) > 0 {
		sp.dropNotifyBufLocked(closedSet)
		sp.changedLocked()
	}
	return closed
}

// reconcileDuplicateOptionsLocked collapses duplicate open option groups
// already present in the loaded working set when the Hub starts (for example
// stacks accumulated before this feature or cards created through direct
// entry paths). Iterating chronologically, every newer open card supersedes
// earlier duplicates in its thread; unlike the write/answer paths this runs
// over the whole loaded set without the 20/30-minute window, while the strict
// matching gates and the pendingMaxAge bound still apply. Returns the IDs
// closed. Caller holds sp.mu.
func (sp *Super) reconcileDuplicateOptionsLocked(now time.Time) []string {
	if now.IsZero() {
		now = time.Now()
	}
	byID := make(map[string]*Entry, len(sp.st.Entries))
	for _, x := range sp.st.Entries {
		if x != nil && x.ID != "" {
			byID[x.ID] = x
		}
	}
	var closed []string
	closedSet := map[string]bool{}
	// openByThread holds chronological open cards per thread; cards closed
	// earlier in this same pass are re-checked via optionCardOpenLocked.
	openByThread := map[string][]*Entry{}
	for _, e := range sp.st.Entries {
		if e == nil || e.Role != "calico" || e.ID == "" || len(e.Options) == 0 {
			continue
		}
		thread := normalizeThreadID(e.Thread)
		if !sp.optionCardOpenLocked(e) {
			continue
		}
		if !e.At.IsZero() && now.Sub(e.At) > pendingMaxAge {
			continue
		}
		eTopic := effectiveEntryTopicInMap(e, byID, sp.st.Workers)
		for _, old := range openByThread[thread] {
			if !sp.optionCardOpenLocked(old) ||
				effectiveEntryTopicInMap(old, byID, sp.st.Workers) != eTopic {
				continue
			}
			if (isPeerEventRef(old.Ref) || isPeerEventRef(e.Ref)) && strings.TrimSpace(old.Ref) != strings.TrimSpace(e.Ref) {
				continue
			}
			if sp.approvalScopesConflictLocked(old, e) {
				continue
			}
			if optionSetsDuplicate(old.Options, e.Options) {
				if sp.markSupersededLocked(old, e.ID, e.At) {
					closed = append(closed, old.ID)
					closedSet[old.ID] = true
				}
			}
		}
		openByThread[thread] = append(openByThread[thread], e)
	}
	if len(closed) > 0 {
		sp.dropNotifyBufLocked(closedSet)
		sp.changedLocked()
	}
	return closed
}

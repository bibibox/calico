package calico

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	ReactionAck      = "ack"
	ReactionWatching = "watching"
	ReactionApproved = "approved"
	ReactionClap     = "clap"
	ReactionDownvote = "downvote"

	ReactionByCalico = "calico"
	ReactionByYou    = "you"

	legacyReactionNoted  = "noted"
	maxReactionNoteRunes = 80
)

var (
	errInvalidReactionKind = errors.New("invalid reaction kind (supported: ack | watching | approved | clap | downvote)")
	errInvalidReactionBy   = errors.New("invalid reaction actor (supported: calico | you)")
	errNotReactable        = errors.New("只能给主对话中的消息贴轻表态")
)

func isFeedbackReactionKind(kind string) bool {
	return kind == ReactionClap || kind == ReactionDownvote
}

func isStampReactionKind(kind string) bool {
	return kind == ReactionAck || kind == ReactionWatching || kind == ReactionApproved
}

// normalizeStampReactionKind normalizes the 3 monochrome stamp reaction kinds
// accepted by Calico CLI (`calico react`).
func normalizeStampReactionKind(raw string) (string, bool) {
	k := strings.ToLower(strings.TrimSpace(raw))
	switch k {
	case ReactionAck, "paw", "ok", "got_it", "got-it", "received", "on_it", "on-it":
		return ReactionAck, true
	case ReactionWatching, "eyes", "look", "looking", "listening":
		return ReactionWatching, true
	case ReactionApproved, "nod", "spark", "sparkle", "agree", "lgtm", "like", "check", "check_mark":
		return ReactionApproved, true
	default:
		return "", false
	}
}

// normalizeReactionKind is the backend single source of truth for canonical
// reaction kind resolution across stamps (ack/watching/approved) and human
// reply feedback (clap/downvote).
func normalizeReactionKind(raw string) (string, bool) {
	if kind, ok := normalizeStampReactionKind(raw); ok {
		return kind, true
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ReactionClap:
		return ReactionClap, true
	case ReactionDownvote:
		return ReactionDownvote, true
	default:
		return "", false
	}
}

// normalizeStoredReactionKind validates persisted reaction rows and gracefully
// degrades legacy "noted" records onto "ack" without accepting "noted" on new writes.
func normalizeStoredReactionKind(raw string) (string, bool) {
	if kind, ok := normalizeReactionKind(raw); ok {
		return kind, true
	}
	if strings.ToLower(strings.TrimSpace(raw)) == legacyReactionNoted {
		return ReactionAck, true
	}
	return "", false
}

func normalizeReactionBy(raw string) (string, bool) {
	b := strings.ToLower(strings.TrimSpace(raw))
	switch b {
	case "", ReactionByCalico, "assistant", "router":
		return ReactionByCalico, true
	case ReactionByYou, "human", "user":
		return ReactionByYou, true
	default:
		return "", false
	}
}

func normalizeReactionByForKind(rawBy, kind string) (string, bool) {
	if isFeedbackReactionKind(kind) {
		if strings.TrimSpace(rawBy) == "" {
			return ReactionByYou, true
		}
		by, ok := normalizeReactionBy(rawBy)
		if !ok || by != ReactionByYou {
			return "", false
		}
		return ReactionByYou, true
	}
	return normalizeReactionBy(rawBy)
}

func cleanReactionNote(raw string) string {
	s := strings.TrimSpace(oneLine(raw))
	if s == "" {
		return ""
	}
	if len(s) <= maxReactionNoteRunes || utf8.RuneCountInString(s) <= maxReactionNoteRunes {
		return s
	}
	n := 0
	for i := range s {
		if n == maxReactionNoteRunes {
			return strings.TrimRight(s[:i], " \t")
		}
		n++
	}
	return s
}

type reactionSlot struct {
	by       string
	feedback bool
}

func reactionSlotOf(by, kind string) reactionSlot {
	return reactionSlot{by: by, feedback: isFeedbackReactionKind(kind)}
}

func reactionSlotRank(r EntryReaction) int {
	if r.By == ReactionByCalico {
		return 0
	}
	if !isFeedbackReactionKind(r.Kind) {
		return 1
	}
	return 2
}

// normalizeEntryReactions validates, deduplicates (at most one active stamp per
// actor plus one independent human feedback slot for clap/downvote), and orders
// reactions deterministically (calico stamp, you stamp, you feedback).
func normalizeEntryReactions(in []EntryReaction) []EntryReaction {
	if len(in) == 0 {
		return nil
	}
	var out []EntryReaction
	idxBySlot := make(map[reactionSlot]int, 3)
	for _, r := range in {
		kind, ok := normalizeStoredReactionKind(r.Kind)
		if !ok {
			continue
		}
		by, ok := normalizeReactionByForKind(r.By, kind)
		if !ok {
			continue
		}
		count := 0
		if kind == ReactionClap {
			count = clampClaps(r.Count)
			if count <= 0 {
				continue
			}
		}
		clean := EntryReaction{
			Kind:  kind,
			By:    by,
			Count: count,
			Note:  cleanReactionNote(r.Note),
			At:    r.At,
		}
		slot := reactionSlotOf(by, kind)
		if idx, exists := idxBySlot[slot]; exists {
			out[idx] = clean
		} else {
			idxBySlot[slot] = len(out)
			out = append(out, clean)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortStableFunc(out, func(a, b EntryReaction) int {
		return reactionSlotRank(a) - reactionSlotRank(b)
	})
	return out
}

func reactionsClapCount(rs []EntryReaction) int {
	for _, r := range rs {
		if r.Kind == ReactionClap && r.By == ReactionByYou {
			return clampClaps(r.Count)
		}
	}
	return 0
}

func reactionsDownvoted(rs []EntryReaction) bool {
	for _, r := range rs {
		if r.Kind == ReactionDownvote && r.By == ReactionByYou {
			return true
		}
	}
	return false
}

// clapCount returns the effective clap count from canonical Reactions, falling
// back to the legacy Entry.Claps field for un-normalized in-memory fixtures.
func (e *Entry) clapCount() int {
	if e == nil {
		return 0
	}
	for _, r := range e.Reactions {
		if r.By == ReactionByYou && isFeedbackReactionKind(r.Kind) {
			if r.Kind == ReactionClap {
				return clampClaps(r.Count)
			}
			return 0
		}
	}
	return clampClaps(e.Claps)
}

// isDownvoted reports whether the human downvoted this entry from canonical
// Reactions, falling back to legacy Entry.Downvoted for un-normalized fixtures.
func (e *Entry) isDownvoted() bool {
	if e == nil {
		return false
	}
	for _, r := range e.Reactions {
		if r.By == ReactionByYou && isFeedbackReactionKind(r.Kind) {
			return r.Kind == ReactionDownvote
		}
	}
	return e.Downvoted
}

// normalizeEntryFeedback folds legacy Claps / Downvoted fields into canonical
// Reactions and clears the legacy fields so persisted rows and snapshots have
// one single source of truth.
func normalizeEntryFeedback(e *Entry) {
	if e == nil {
		return
	}
	rs := normalizeEntryReactions(e.Reactions)
	hasYouFeedback := false
	for _, r := range rs {
		if r.By == ReactionByYou && isFeedbackReactionKind(r.Kind) {
			hasYouFeedback = true
			break
		}
	}
	if !hasYouFeedback {
		if claps := clampClaps(e.Claps); claps > 0 {
			rs = append(rs, EntryReaction{Kind: ReactionClap, By: ReactionByYou, Count: claps})
			rs = normalizeEntryReactions(rs)
		} else if e.Downvoted {
			rs = append(rs, EntryReaction{Kind: ReactionDownvote, By: ReactionByYou})
			rs = normalizeEntryReactions(rs)
		}
	}
	e.Reactions = rs
	e.Claps = 0
	e.Downvoted = false
}

func cloneEntryReactions(in []EntryReaction) []EntryReaction {
	if len(in) == 0 {
		return nil
	}
	cp := make([]EntryReaction, len(in))
	copy(cp, in)
	return cp
}

// ReactEntryOpts configures a lightweight reaction or feedback update on a chat entry.
type ReactEntryOpts struct {
	Target string // entry ID ("e42") or trigger ID ("t123" / "#t123")
	Kind   string // ack | watching | approved | clap | downvote (empty allowed when Remove=true)
	Note   string // optional short semantic hover note (<= 80 runes)
	By     string // "calico" (default for stamps) | "you" (default/required for clap/downvote)
	Delta  *int   // for clap: increment/decrement count (clamped 0..maxEntryClaps; 0 removes)
	Count  *int   // for clap: absolute count (clamped 0..maxEntryClaps; 0 removes)
	Toggle bool   // if true: same (by, kind) removes it; different kind switches to it
	Remove bool   // if true: removes actor's reaction (if Kind specified, only when matching)
}

// ReactEntryResult summarizes the persisted post-mutation reaction state on an entry.
type ReactEntryResult struct {
	EntryID   string          `json:"entry_id"`
	Reactions []EntryReaction `json:"reactions"`
	SilentAck bool            `json:"silent_ack"`
	Claps     int             `json:"claps"`
	Downvoted bool            `json:"downvoted"`
	Changed   bool            `json:"changed"`
}

func (sp *Super) resolveReactionTargetIDLocked(raw string) (string, error) {
	id := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if id == "" {
		return "", errors.New("invalid entry_id")
	}
	if strings.HasPrefix(id, "t") && idNum(id) > 0 {
		trig := sp.findTriggerLocked(id)
		if trig == nil {
			return "", errEntryNotFound
		}
		if eid := chatTriggerEntryID(trig); isValidEntryID(eid) {
			return eid, nil
		}
		if ref := strings.TrimSpace(trig.Ref); isValidEntryID(ref) {
			return ref, nil
		}
		return "", errEntryNotFound
	}
	if !isValidEntryID(id) {
		return "", errors.New("invalid entry_id")
	}
	return id, nil
}

// ReactEntry sets, switches, toggles, increments, or removes a reaction or
// human feedback signal on a chat:main entry and persists it directly to SQLite
// without waking the router, creating triggers, adding a chat floor, or
// consuming tokens.
//
// Coexistence with SilentAck:
//   - Setting or switching Calico's explicit reaction preserves SilentAck so the
//     human retains the "ask for reply" affordance when Calico did not send text,
//     while the unified UI bottom-edge slot displays the explicit reaction alone
//     with zero duplicate paw.
//   - Removing Calico's "ack" reaction (or clearing with Kind="") or toggling off
//     an active/implicit "ack" clears SilentAck so no ghost paw remains.
func (sp *Super) ReactEntry(opts ReactEntryOpts) (ReactEntryResult, error) {
	if sp == nil {
		return ReactEntryResult{}, errors.New("super not initialized")
	}
	kind := ""
	if !opts.Remove {
		var okKind bool
		kind, okKind = normalizeReactionKind(opts.Kind)
		if !okKind {
			return ReactEntryResult{}, errInvalidReactionKind
		}
	} else if strings.TrimSpace(opts.Kind) != "" {
		var okKind bool
		kind, okKind = normalizeReactionKind(opts.Kind)
		if !okKind {
			return ReactEntryResult{}, errInvalidReactionKind
		}
	}
	by, ok := normalizeReactionByForKind(opts.By, kind)
	if !ok {
		return ReactEntryResult{}, errInvalidReactionBy
	}
	if kind == ReactionClap && opts.Count != nil && *opts.Count < 0 {
		return ReactEntryResult{}, errors.New("invalid claps: must be >= 0")
	}
	note := cleanReactionNote(opts.Note)

	// This writes the whole entry, including SilentAck. Order it with Router
	// settlement snapshots so an older flush cannot undo the reaction.
	sp.flushMu.Lock()
	defer sp.flushMu.Unlock()
	sp.mu.Lock()
	defer sp.mu.Unlock()

	id, err := sp.resolveReactionTargetIDLocked(opts.Target)
	if err != nil {
		return ReactEntryResult{}, err
	}

	memIdx := -1
	var target *Entry
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		if sp.st.Entries[i] != nil && sp.st.Entries[i].ID == id {
			memIdx = i
			target = sp.st.Entries[i]
			break
		}
	}
	if target == nil && sp.entryCache != nil {
		if cached, ok := sp.entryCache[id]; ok && cached != nil {
			target = cached
		}
	}
	if target == nil && sp.db != nil {
		target = loadEntryByID(sp.db, id)
		if target != nil {
			sp.applyPendingSilentAckLocked(target)
		}
	}
	if target == nil {
		return ReactEntryResult{}, errEntryNotFound
	}
	if target.Thread != "" && target.Thread != mainThread {
		if kind == ReactionClap {
			return ReactEntryResult{}, errNotClappable
		}
		if kind == ReactionDownvote {
			return ReactEntryResult{}, errNotDownvotable
		}
		return ReactEntryResult{}, errNotReactable
	}
	if isFeedbackReactionKind(kind) {
		if target.Role != "calico" {
			if kind == ReactionClap {
				return ReactEntryResult{}, errNotClappable
			}
			return ReactEntryResult{}, errNotDownvotable
		}
	} else if target.Role != "user" && target.Role != "calico" {
		return ReactEntryResult{}, errNotReactable
	}

	// Copy on stack to fold any legacy in-memory Claps/Downvoted before diffing.
	base := *target
	normalizeEntryFeedback(&base)
	cur := base.Reactions
	wantSlot := reactionSlotOf(by, kind)
	existIdx := -1
	for i := range cur {
		if reactionSlotOf(cur[i].By, cur[i].Kind) == wantSlot {
			existIdx = i
			break
		}
	}

	next := cloneEntryReactions(cur)
	nextSilentAck := target.SilentAck
	changed := false
	now := sp.now()

	switch {
	case opts.Remove:
		if existIdx >= 0 && (kind == "" || next[existIdx].Kind == kind) {
			next = append(next[:existIdx], next[existIdx+1:]...)
			changed = true
		}
		if by == ReactionByCalico && nextSilentAck && (kind == "" || kind == ReactionAck) {
			nextSilentAck = false
			changed = true
		}

	case kind == ReactionClap:
		curCount := reactionsClapCount(cur)
		nextCount := curCount
		switch {
		case opts.Count != nil:
			nextCount = clampClaps(*opts.Count)
		case opts.Delta != nil:
			nextCount = clampClaps(curCount + *opts.Delta)
		case opts.Toggle:
			if curCount > 0 {
				nextCount = 0
			} else {
				nextCount = 1
			}
		default:
			nextCount = clampClaps(curCount + 1)
		}
		if nextCount <= 0 {
			if existIdx >= 0 && next[existIdx].Kind == ReactionClap {
				next = append(next[:existIdx], next[existIdx+1:]...)
				changed = true
			}
		} else {
			if existIdx < 0 || next[existIdx].Kind != ReactionClap || next[existIdx].Count != nextCount {
				rec := EntryReaction{Kind: ReactionClap, By: ReactionByYou, Count: nextCount, At: now}
				if existIdx >= 0 {
					next[existIdx] = rec
				} else {
					next = append(next, rec)
				}
				changed = true
			}
		}

	case opts.Toggle:
		if existIdx >= 0 && next[existIdx].Kind == kind {
			next = append(next[:existIdx], next[existIdx+1:]...)
			changed = true
			if by == ReactionByCalico && kind == ReactionAck && nextSilentAck {
				nextSilentAck = false
			}
		} else if existIdx < 0 && by == ReactionByCalico && kind == ReactionAck && nextSilentAck && note == "" {
			nextSilentAck = false
			changed = true
		} else {
			rec := EntryReaction{Kind: kind, By: by, Note: note, At: now}
			if existIdx >= 0 {
				next[existIdx] = rec
			} else {
				next = append(next, rec)
			}
			changed = true
		}

	default: // idempotent set / switch
		if existIdx >= 0 && next[existIdx].Kind == kind && next[existIdx].Note == note {
			return ReactEntryResult{
				EntryID:   id,
				Reactions: cloneEntryReactions(cur),
				SilentAck: target.SilentAck,
				Claps:     reactionsClapCount(cur),
				Downvoted: reactionsDownvoted(cur),
				Changed:   false,
			}, nil
		}
		rec := EntryReaction{Kind: kind, By: by, Note: note, At: now}
		if existIdx >= 0 {
			next[existIdx] = rec
		} else {
			next = append(next, rec)
		}
		changed = true
	}

	next = normalizeEntryReactions(next)
	if !changed {
		return ReactEntryResult{
			EntryID:   id,
			Reactions: cloneEntryReactions(cur),
			SilentAck: target.SilentAck,
			Claps:     reactionsClapCount(cur),
			Downvoted: reactionsDownvoted(cur),
			Changed:   false,
		}, nil
	}

	// Copy-on-write so any concurrent JSON marshaling of a previous superView snapshot stays race-free.
	cp := *target
	cp.Reactions = next
	cp.Claps = 0
	cp.Downvoted = false
	cp.SilentAck = nextSilentAck
	if sp.db != nil {
		if err := upsertEntryPinned(sp.db, &cp, sp.pinnedSetLocked()); err != nil {
			return ReactEntryResult{}, err
		}
		if _, pending := sp.st.offWindowAcks[id]; pending {
			sp.st.offWindowAcks[id] = nextSilentAck
			sp.markDirtyLocked()
		}
	} else {
		sp.dirty = true
	}
	if memIdx >= 0 {
		sp.st.Entries[memIdx] = &cp
	}
	if sp.entryCache != nil {
		if _, ok := sp.entryCache[id]; ok {
			sp.entryCache[id] = &cp
		}
	}
	if target.SilentAck && !nextSilentAck && sp.routerSilentAck != nil && slices.Contains(sp.routerSilentAck.Entries, id) {
		sp.routerSilentAck = nil
	}
	sp.broadcastSSELocked()
	return ReactEntryResult{
		EntryID:   id,
		Reactions: cloneEntryReactions(next),
		SilentAck: nextSilentAck,
		Claps:     reactionsClapCount(next),
		Downvoted: reactionsDownvoted(next),
		Changed:   true,
	}, nil
}

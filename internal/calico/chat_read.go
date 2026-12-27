package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
)

// The Hub keeps how far the human has read chat:main, the timeline and the
// topics apart. The timeline has a cursor plus the unread-counting rows read
// out of order past it. Each topic has its own cursor above one floor, so
// reading or answering a topic never clears another's dot. Clients only report
// when something was seen.

const (
	readAheadKV        = "read_entry_ids"
	topicReadFloorKV   = "topic_read_floor"
	topicReadCursorsKV = "topic_read_cursors"
	// One statement, so the timeline's and the topics' progress persist together.
	upsertChatReadSQL = `INSERT INTO kv(k,v) VALUES('last_read_entry_id',?),('` + readAheadKV + `',?),('` + topicReadFloorKV + `',?),('` + topicReadCursorsKV + `',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`

	maxTopicReadCursors = 300 // up to three a topic
)

// topicReads is how far topics are read. A topic without a cursor is read up
// to floor; an empty floor follows the timeline's cursor. cursors is never
// edited in place, so copies of State share it.
type topicReads struct {
	floor   string
	cursors map[string]string // topic name, root ID or a row's own ID -> last entry read
}

// chatReadView is the read progress as clients get it.
type chatReadView struct {
	// LastReadEntryID: how far the main timeline is read, shared across devices.
	LastReadEntryID string `json:"last_read_entry_id,omitempty"`
	// ReadEntryIDs: rows read out of order past it (topic reads).
	ReadEntryIDs []string `json:"read_entry_ids,omitempty"`
	// TopicReadFloor: every topic is read up to here, and further up to its entry in TopicReadCursors.
	TopicReadFloor   string            `json:"topic_read_floor,omitempty"`
	TopicReadCursors map[string]string `json:"topic_read_cursors,omitempty"`
}

func (st *State) chatReadView() chatReadView {
	return chatReadView{st.LastReadEntryID, st.readAhead, st.topicFloor(), st.topicReads.cursors}
}

func compareEntryID(a, b string) int { return cmp.Compare(idNum(a), idNum(b)) }

func laterEntryID(a, b string) string {
	if compareEntryID(b, a) > 0 {
		return b
	}
	return a
}

// readAheadHas reports whether id was read out of order. The list is kept
// sorted and unique.
func readAheadHas(read []string, id string) bool {
	_, ok := slices.BinarySearchFunc(read, id, compareEntryID)
	return ok
}

// readAfter returns the sorted reads past cursor. It shares read's backing
// array, which is never edited in place.
func readAfter(read []string, cursor string) []string {
	i, found := slices.BinarySearchFunc(read, cursor, compareEntryID)
	if found {
		i++
	}
	return read[i:]
}

// loadChatRead restores the progress past LastReadEntryID. Before topics had
// cursors they were read up to the timeline's, and so were the rows ahead of it.
func (st *State) loadChatRead(kv map[string]string) {
	json.Unmarshal([]byte(kv[readAheadKV]), &st.readAhead)
	if floor, ok := kv[topicReadFloorKV]; ok {
		st.topicReads.floor = floor
		json.Unmarshal([]byte(kv[topicReadCursorsKV]), &st.topicReads.cursors)
		return
	}
	st.topicReads.floor = st.LastReadEntryID
	for _, id := range st.readAhead {
		st.readTopics(id, id)
	}
}

// writeChatRead persists st's read progress.
func writeChatRead(tx sqlExecer, st *State) error {
	ahead, _ := json.Marshal(st.readAhead)
	cursors, _ := json.Marshal(st.topicReads.cursors)
	_, err := tx.Exec(upsertChatReadSQL, st.LastReadEntryID, string(ahead), st.topicReads.floor, string(cursors))
	return err
}

func (st *State) sameChatRead(o *State) bool {
	return st.LastReadEntryID == o.LastReadEntryID && slices.Equal(st.readAhead, o.readAhead) &&
		st.topicReads.floor == o.topicReads.floor && maps.Equal(st.topicReads.cursors, o.topicReads.cursors)
}

func (st *State) topicFloor() string { return cmp.Or(st.topicReads.floor, st.LastReadEntryID) }

// readAll marks the timeline and every topic read up to id.
func (st *State) readAll(id string) {
	st.readTimeline(id)
	st.raiseTopicFloor(id)
}

// readTimeline moves the timeline's cursor forward to id and leaves the
// topics' floor where it was. Only a cursor move trims the rows read ahead.
func (st *State) readTimeline(id string) {
	st.topicReads.floor = st.topicFloor()
	st.LastReadEntryID = laterEntryID(st.LastReadEntryID, id)
	st.readAhead = readAfter(st.readAhead, st.LastReadEntryID)
}

// readRows marks rows past the timeline's cursor read out of order.
func (st *State) readRows(ids []string) {
	read := append(slices.Clone(st.readAhead), ids...)
	slices.SortFunc(read, compareEntryID)
	st.readAhead = readAfter(slices.Compact(read), st.LastReadEntryID)
}

// readTopics moves the cursors at keys forward to id.
func (st *State) readTopics(id string, keys ...string) {
	st.topicReads.floor = st.topicFloor()
	if compareEntryID(id, st.topicReads.floor) <= 0 {
		return
	}
	cursors := maps.Clone(st.topicReads.cursors)
	if cursors == nil {
		cursors = map[string]string{}
	}
	for _, key := range keys {
		cursors[key] = laterEntryID(cursors[key], id)
	}
	st.topicReads.cursors = cursors
	// The oldest cursors give way to the floor: what was read stays read.
	if over := len(cursors) - maxTopicReadCursors; over > 0 {
		st.raiseTopicFloor(slices.SortedFunc(maps.Values(cursors), compareEntryID)[over-1])
	}
}

// forgetRowReads drops the cursors up to id that rows, a topic's, have of their
// own: the topic is read up to id, and its latest row gets a new one.
func (st *State) forgetRowReads(id string, rows []string) {
	st.topicReads.cursors = maps.Clone(st.topicReads.cursors)
	maps.DeleteFunc(st.topicReads.cursors, func(key, read string) bool {
		return compareEntryID(read, id) <= 0 && slices.Contains(rows, key)
	})
}

// readAnswered marks e, a row the human quoted or answered, read by itself.
func (st *State) readAnswered(e *Entry) {
	if countsAsUnread(e) {
		st.readTopics(e.ID, e.ID)
	}
}

func (st *State) raiseTopicFloor(id string) {
	floor := laterEntryID(st.topicFloor(), id)
	cursors := maps.Clone(st.topicReads.cursors)
	maps.DeleteFunc(cursors, func(_, read string) bool { return compareEntryID(read, floor) <= 0 })
	st.topicReads = topicReads{floor, cursors}
}

// topicReadKey is where a topic, by its name or root ID, keeps its cursor.
func topicReadKey(raw string) string { return cleanClosedTopicKey(raw) }

func topicReadKeys(topic, rootID string) []string {
	return slices.DeleteFunc([]string{topicReadKey(topic), topicReadKey(rootID)}, func(key string) bool { return key == "" })
}

// topicUnread is a conversation's dot: its latest row is a Calico reply neither
// its topic was read up to nor was read, or answered, by itself. There are no
// dots before the first read.
func topicUnread(g *SuperTopicView, st *State) bool {
	floor := st.topicFloor()
	if g.LatestRole != "calico" || floor == "" || compareEntryID(g.LatestID, floor) <= 0 {
		return false
	}
	// A single untitled message has no topic to open: reading the timeline past it reads it.
	if g.Topic == "" && g.RootID == g.LatestID && compareEntryID(st.LastReadEntryID, g.LatestID) >= 0 {
		return false
	}
	return !slices.ContainsFunc(append(topicReadKeys(g.Topic, g.RootID), g.LatestID), func(key string) bool {
		return compareEntryID(st.topicReads.cursors[key], g.LatestID) >= 0
	})
}

// chatReadReport is what a client saw, up to EntryID: with Topic, of the
// conversation holding it; with TopicKeys, of the ones they name by topic or
// root ID; with TimelineOnly, of the main timeline; else all of chat:main.
type chatReadReport struct {
	EntryID         string   `json:"entry_id"`
	LastReadEntryID string   `json:"last_read_entry_id"` // older name of EntryID
	Topic           bool     `json:"topic"`
	TopicKey        string   `json:"topic_key"`
	TopicKeys       []string `json:"topic_keys"`
	// Advance lets a topic read move the timeline's cursor across rows already
	// read; AdvanceGlobal moves it to EntryID.
	Advance       bool `json:"advance"`
	AdvanceGlobal bool `json:"advance_global"`
	TimelineOnly  bool `json:"timeline_only"`
}

func (s *Server) superMarkRead(w http.ResponseWriter, r *http.Request) {
	var report chatReadReport
	if !decode(w, r, &report) {
		return
	}
	view, changed, err := s.sup.MarkRead(r.Context(), report)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, struct {
		OK      bool `json:"ok"`
		Changed bool `json:"changed"`
		chatReadView
	}{true, changed, view})
}

// MarkRead records report and returns the progress after it. Everything only
// moves forward, so reports from several pages may arrive in any order.
func (sp *Super) MarkRead(ctx context.Context, report chatReadReport) (chatReadView, bool, error) {
	id := firstNonEmpty(strings.TrimSpace(report.EntryID), strings.TrimSpace(report.LastReadEntryID))
	if !isValidEntryID(id) {
		return chatReadView{}, false, errors.New("invalid entry_id")
	}
	var keys []string
	for _, raw := range append(report.TopicKeys, report.TopicKey) {
		if key := topicReadKey(raw); key != "" {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 && (report.TopicKey != "" || len(report.TopicKeys) > 0) {
		return chatReadView{}, false, errors.New("invalid topic_key")
	}
	inTopic := report.Topic || len(keys) > 0
	var seen topicsSeen
	if inTopic {
		var err error
		if seen, err = sp.seenTopics(ctx, id, keys, report.Topic); err != nil {
			return chatReadView{}, false, err
		}
	}

	unlock := sp.lockHumanWrite()
	defer unlock()
	next := State{LastReadEntryID: sp.st.LastReadEntryID, readAhead: sp.st.readAhead, topicReads: sp.st.topicReads}
	if !inTopic && !report.TimelineOnly {
		next.readAll(id)
	} else {
		next.readRows(seen.unread)
		next.forgetRowReads(id, seen.rows)
		next.readTopics(id, seen.keys...)
		advance := report.Advance && seen.conversation // a lone message only clears its own dot
		if report.TimelineOnly || report.AdvanceGlobal || advance && next.LastReadEntryID == "" {
			next.readTimeline(id)
		} else if advance {
			next.readTimeline(readThrough(sp.st.Entries, next.LastReadEntryID, next.readAhead))
		}
	}
	if next.sameChatRead(sp.st) {
		return next.chatReadView(), false, nil
	}
	if sp.db != nil {
		if err := writeChatRead(sp.db, &next); err != nil {
			return chatReadView{}, false, err
		}
		if sp.saved != nil {
			sp.saved.kv["last_read_entry_id"] = next.LastReadEntryID
		}
	}
	sp.st.LastReadEntryID, sp.st.readAhead, sp.st.topicReads = next.LastReadEntryID, next.readAhead, next.topicReads
	sp.broadcastSSELocked()
	return next.chatReadView(), true, nil
}

// topicsSeen is what reading some conversations up to an entry covers.
type topicsSeen struct {
	keys         []string // where their cursors go: name, root, and the latest row in case it moves to another topic
	rows         []string // up to the entry, over all of history
	unread       []string // those that count as unread past the timeline's cursor
	conversation bool     // any is more than a lone message
}

// seenTopics looks up the conversations keys name, and with holding the one id
// is in, as /topics/view does, so a cold one it shows can be read.
func (sp *Super) seenTopics(ctx context.Context, id string, keys []string, holding bool) (seen topicsSeen, err error) {
	sp.mu.Lock()
	st, cached := sp.snapshotMessagesLocked()
	revision := sp.topicRevisionLocked()
	sp.mu.Unlock()
	h := indexHistory(st, cached)
	refs := slices.Clone(keys)
	if holding {
		refs = append(refs, id)
	}
	later := func(rid string) bool { return compareEntryID(rid, id) > 0 }
	for _, ref := range refs {
		if slices.Contains(seen.keys, ref) || slices.Contains(seen.rows, ref) {
			continue
		}
		entryID := ""
		if isValidEntryID(ref) {
			entryID = ref
		}
		g, err := sp.findTopic(ctx, st, revision, h, entryID, ref)
		if err != nil {
			return seen, err
		}
		seen.keys = append(seen.keys, ref)
		if g == nil {
			seen.rows = append(seen.rows, ref)
			continue
		}
		seen.keys = append(seen.keys, topicReadKeys(g.Topic, g.RootID)...)
		if rows := slices.DeleteFunc(slices.Clone(g.EntryIDs), later); len(rows) > 0 {
			seen.keys = append(seen.keys, slices.MaxFunc(rows, compareEntryID))
			seen.rows = append(seen.rows, rows...)
		}
		seen.conversation = seen.conversation || g.TotalCount > 1 || g.Topic != ""
	}
	// The timeline's cursor only moves forward: rows before it are read.
	seen.unread = slices.DeleteFunc(slices.Clone(seen.rows), func(rid string) bool {
		return compareEntryID(rid, st.LastReadEntryID) <= 0 || later(rid)
	})
	if err := h.loadEntries(ctx, sp.db, seen.unread, st.offWindowAcks); err != nil {
		return seen, err
	}
	seen.unread = slices.DeleteFunc(seen.unread, func(rid string) bool { return !countsAsUnread(h.entries[rid]) })
	return seen, nil
}

// readThrough extends the cursor over unread-counting rows already read, up to
// the first one still unread. Rows older than the working set are unknown, so
// a cursor before it stays put. read is sorted and unique.
func readThrough(entries []*Entry, cursor string, read []string) string {
	n := idNum(cursor)
	if len(entries) == 0 || entries[0] == nil || idNum(entries[0].ID) > n {
		return cursor
	}
	for _, e := range entries {
		if e == nil || idNum(e.ID) <= n || !entryInThread(e, mainThread) || !countsAsUnread(e) {
			continue
		}
		if !readAheadHas(read, e.ID) {
			break
		}
		cursor = e.ID
	}
	return cursor
}

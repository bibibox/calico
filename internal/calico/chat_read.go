package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// The Hub keeps how far the human has read chat:main: a cursor plus the
// unread-counting rows read out of order past it. Clients only report when
// something was seen.

const (
	readAheadKV = "read_entry_ids"
	// One statement, so the cursor and the read list persist together.
	upsertChatReadSQL = `INSERT INTO kv(k,v) VALUES('last_read_entry_id',?),('` + readAheadKV + `',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`
)

func compareEntryID(a, b string) int { return cmp.Compare(idNum(a), idNum(b)) }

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

// writeChatRead persists the cursor and the reads past it together.
func writeChatRead(tx sqlExecer, cursor string, read []string) error {
	raw, _ := json.Marshal(read)
	_, err := tx.Exec(upsertChatReadSQL, cursor, string(raw))
	return err
}

// topicUnread is a conversation's dot: its latest Calico reply is past the
// cursor and was not read out of order.
func topicUnread(g *SuperTopicView, st *State) bool {
	read := idNum(st.LastReadEntryID)
	return g.LatestRole == "calico" && read > 0 && idNum(g.LatestID) > read && !readAheadHas(st.readAhead, g.LatestID)
}

// MarkChatRead moves the shared read cursor forward to entryID.
func (sp *Super) MarkChatRead(entryID string) (string, bool, error) {
	id := strings.TrimSpace(entryID)
	if !isValidEntryID(id) {
		return "", false, errors.New("invalid entry_id")
	}
	unlock := sp.lockHumanWrite()
	defer unlock()
	if idNum(id) <= idNum(sp.st.LastReadEntryID) {
		return sp.st.LastReadEntryID, false, nil
	}
	return sp.saveChatReadLocked(id, sp.st.readAhead)
}

// MarkTopicRead records that the human read the conversation holding entryID
// up to that entry. Rows read out of order are kept apart from the cursor, so
// reading B never swallows an earlier unread A. With advance, a conversation
// moves the cursor across rows already read; a lone message only clears its
// own dot.
func (sp *Super) MarkTopicRead(ctx context.Context, entryID string, advance bool) (string, bool, error) {
	id := strings.TrimSpace(entryID)
	if !isValidEntryID(id) {
		return "", false, errors.New("invalid entry_id")
	}
	sp.mu.Lock()
	st, cached := sp.snapshotMessagesLocked()
	revision := sp.topicRevisionLocked()
	sp.mu.Unlock()
	h := indexHistory(st, cached)
	// Same lookup as /topics/view, so a cold conversation it shows can be read.
	g, err := sp.findTopic(ctx, st, revision, h, id, "")
	if err != nil {
		return "", false, err
	}
	ids, conversation := []string{id}, false
	if g != nil {
		// The whole conversation, all of history: only rows past the cursor
		// (which only moves forward) up to id can still be unread.
		floor := idNum(st.LastReadEntryID)
		ids = slices.DeleteFunc(slices.Clone(g.EntryIDs), func(rid string) bool { n := idNum(rid); return n <= floor || n > idNum(id) })
		conversation = g.TotalCount > 1 || g.Topic != ""
	}
	if err := h.loadEntries(ctx, sp.db, ids, st.offWindowAcks); err != nil {
		return "", false, err
	}

	unlock := sp.lockHumanWrite()
	defer unlock()
	cur, read := sp.st.LastReadEntryID, slices.Clone(sp.st.readAhead)
	for _, rid := range ids {
		if n := idNum(rid); n > idNum(cur) && n <= idNum(id) && countsAsUnread(h.entries[rid]) {
			read = append(read, rid)
		}
	}
	slices.SortFunc(read, compareEntryID)
	read = slices.Compact(read)
	if advance && conversation {
		if cur == "" {
			cur = id
		} else {
			cur = readThrough(sp.st.Entries, cur, read)
		}
	}
	return sp.saveChatReadLocked(cur, read)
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

// saveChatReadLocked keeps sparse reads, sorted and unique, until the cursor
// covers them; only a cursor move trims the list, so no unread row is
// skipped. It persists cursor and list in one statement, then publishes them.
// The caller holds lockHumanWrite; read is sorted and unique.
func (sp *Super) saveChatReadLocked(cursor string, read []string) (string, bool, error) {
	read = readAfter(read, cursor)
	if cursor == sp.st.LastReadEntryID && slices.Equal(read, sp.st.readAhead) {
		return cursor, false, nil
	}
	if sp.db != nil {
		if err := writeChatRead(sp.db, cursor, read); err != nil {
			return sp.st.LastReadEntryID, false, err
		}
		if sp.saved != nil {
			sp.saved.kv["last_read_entry_id"] = cursor
		}
	}
	sp.st.LastReadEntryID, sp.st.readAhead = cursor, read
	sp.broadcastSSELocked()
	return cursor, true, nil
}

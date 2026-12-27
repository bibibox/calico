package calico

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	topicPageSize    = 60
	maxTopicPageSize = 100
)

type topicPage struct {
	Topic    SuperTopicView `json:"topic"`
	Entries  mainEntries    `json:"entries"` // with the Hub's main-timeline classification
	HasOlder bool           `json:"has_older"`
	HasNewer bool           `json:"has_newer"`
	// Artifacts of the whole topic, whatever the page.
	Artifacts []notebookArtifact `json:"artifacts,omitempty"`
}

// A name, or an entry with tail=1, opens the tail. An entry opens a centered
// page, filling spare space from the other side near either end. Both cursors
// are exclusive.
func (s *Server) superTopicView(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	entryID := strings.TrimSpace(q.Get("entry"))
	topic := normalizeTopicKey(q.Get("topic"))
	before, after := q.Get("before"), q.Get("after")
	limit := topicPageSize
	if q.Has("limit") {
		var err error
		limit, err = strconv.Atoi(q.Get("limit"))
		if err != nil {
			limit = 0
		}
	}
	if (entryID != "" && !isValidEntryID(entryID)) || (entryID == "" && topic == "") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "entry or topic is required"})
		return
	}
	if limit < 1 || (q.Has("before") && q.Has("after")) ||
		(q.Has("before") && !isValidEntryID(before)) || (q.Has("after") && !isValidEntryID(after)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid topic page"})
		return
	}
	limit = min(limit, maxTopicPageSize)
	sp := s.sup
	sp.mu.Lock()
	st, cached := sp.snapshotMessagesLocked()
	revision := sp.topicRevisionLocked()
	sp.mu.Unlock()

	ctx := r.Context()
	h := indexHistory(st, cached)
	groups := sp.topicGroups(ctx, st, revision, h)
	g, err := sp.drawerTopic(ctx, st, h, groups, entryID, topic)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "could not read topic history"})
		return
	}
	if len(g.EntryIDs) == 0 {
		if entryID == "" && topic != "" && before == "" && after == "" {
			if wg, ok := workerOnlyTopicView(st, q.Get("topic"), topic); ok {
				writeJSONETag(w, r, topicPage{Topic: wg, Entries: mainEntries{}})
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "topic not found"})
		return
	}
	ids := g.EntryIDs
	start, end := max(0, len(ids)-limit), len(ids)
	if cursor := firstNonEmpty(before, after); cursor != "" {
		i := slices.Index(ids, cursor)
		if i < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cursor outside topic"})
			return
		}
		if before != "" {
			start, end = max(0, i-limit), i
		} else {
			start, end = i+1, min(len(ids), i+1+limit)
		}
	} else if entryID != "" && q.Get("tail") != "1" {
		start = min(start, max(0, slices.Index(ids, entryID)-limit/2))
		end = min(len(ids), start+limit)
	}

	// Only hydrate this page and the two endpoints used for the summary.
	g.EntryIDs = ids[start:end]
	wanted := append(slices.Clone(g.EntryIDs), ids[0], g.LatestID)
	if err := h.loadEntries(ctx, sp.readDB(), wanted, st.offWindowAcks); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "could not read topic messages"})
		return
	}
	for _, id := range wanted {
		if !pinnableEntry(h.entries[id]) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "topic changed during read"})
			return
		}
	}
	g.TotalCount, g.ReplyCount = len(ids), len(ids)-1
	g.Title, g.FullTitle, g.Preview = topicSummaries(g.Topic, h.entries[ids[0]], g.MissingRoot, h.entries[ids[0]], h.entries[g.LatestID])
	if g.FullTitle == g.Title {
		g.FullTitle = ""
	}
	entries := make([]*Entry, 0, len(g.EntryIDs))
	parents, reports := map[string]string{}, map[string]string{}
	for _, id := range g.EntryIDs {
		entries = append(entries, h.entries[id])
		if parent := g.ParentIDs[id]; parent != "" {
			parents[id] = parent
		}
		if worker := g.WorkerReports[id]; worker != "" {
			reports[id] = worker
		}
	}
	g.ParentIDs, g.WorkerReports = parents, reports
	g.Unread = topicUnread(&g, st) // the same dot as /api/super
	s.attachEntriesFileMeta(entries)

	// The topic's own row among the others, so that a task goes to one of them.
	others := slices.DeleteFunc(slices.Clone(groups), func(o SuperTopicView) bool {
		return o.RootID == g.RootID || o.Topic != "" && normalizeTopicKey(o.Topic) == normalizeTopicKey(g.Topic)
	})
	whole := g
	whole.EntryIDs = ids
	tasks := sp.topicTasks(ctx, sp.topicTaskRefs(memoryTasksDirSig(sp.memDir())), append(others, whole), h)[g.RootID]
	if len(tasks) > 0 {
		g.Progress = joinTaskProgress(tasks)
	}
	writeJSONETag(w, r, topicPage{g, entries, start > 0, end < len(ids), s.topicArtifacts(ctx, h, &g, ids, tasks, st)})
}

// topicArtifacts lists what g's latest messages and its task files hand over.
func (s *Server) topicArtifacts(ctx context.Context, h historySnapshot, g *SuperTopicView, ids []string, tasks []topicTaskRef, st *State) []notebookArtifact {
	ids = ids[max(0, len(ids)-topicArtifactEntries):]
	_ = h.loadEntries(ctx, s.sup.readDB(), ids, st.offWindowAcks) // what could not be read is left out
	at := notebookArtifact{Topic: firstNonEmpty(g.Topic, g.Title), RootID: g.RootID}
	found := artifactCollector{s: s, links: true}
	for _, id := range slices.Backward(ids) {
		if e := h.entries[id]; e != nil && e.Role == "calico" {
			found.message(e, at)
		}
	}
	for _, task := range tasks {
		at.At = task.mod
		found.text(task.text, "", nil, at)
	}
	return found.list(maxTopicArtifacts)
}

// workerOnlyTopicView synthesizes an empty-history view when a topic name has
// main-thread workers attached in state (for example when their origin entry
// belongs to a different topic) but zero entries tagged with that topic.
func workerOnlyTopicView(st *State, rawTopic, topicKey string) (SuperTopicView, bool) {
	if st == nil || topicKey == "" {
		return SuperTopicView{}, false
	}
	type matchedWorker struct {
		name      string
		topic     string
		mentionAt time.Time
		active    bool
		stuck     bool
	}
	var matched []matchedWorker
	for _, w := range st.Workers {
		if w == nil || normalizeThreadID(w.Thread) != mainThread || normalizeTopicKey(w.Topic) != topicKey {
			continue
		}
		name := strings.TrimSpace(w.Name)
		if isIgnoredThreadWorkerName(name) {
			continue
		}
		mentionAt := w.CreatedAt
		if w.ReportAt.After(mentionAt) {
			mentionAt = w.ReportAt
		}
		var active, stuck bool
		if !w.Ended && !w.Stopped && !w.Hibernating {
			switch w.Status {
			case workerStatusBlocked, workerStatusError:
				stuck = true
				active = true
			case workerStatusWorking, workerStatusStarting, workerStatusWaiting, workerStatusRetrying:
				active = true
			}
		}
		matched = append(matched, matchedWorker{
			name:      name,
			topic:     cleanTopic(w.Topic),
			mentionAt: mentionAt,
			active:    active,
			stuck:     stuck,
		})
	}
	if len(matched) == 0 {
		return SuperTopicView{}, false
	}
	sort.Slice(matched, func(i, j int) bool {
		a, b := matched[i], matched[j]
		if !a.mentionAt.Equal(b.mentionAt) {
			return a.mentionAt.After(b.mentionAt)
		}
		if a.active != b.active {
			return a.active
		}
		return a.name < b.name
	})
	displayTopic := ""
	var names, active []string
	links := make(map[string]topicWorkerLink, len(matched))
	var latestAt time.Time
	stuck := false
	for _, m := range matched {
		if displayTopic == "" && m.topic != "" {
			displayTopic = m.topic
		}
		if m.mentionAt.After(latestAt) {
			latestAt = m.mentionAt
		}
		if prev, exists := links[m.name]; !exists {
			names = append(names, m.name)
			links[m.name] = topicWorkerLink{
				MentionAt:  m.mentionAt,
				Owns:       true,
				TopicMatch: true,
			}
		} else if m.mentionAt.After(prev.MentionAt) {
			prev.MentionAt = m.mentionAt
			links[m.name] = prev
		}
		if m.active {
			active = append(active, m.name)
		}
		if m.stuck {
			stuck = true
		}
	}
	if displayTopic == "" {
		displayTopic = cleanTopic(rawTopic)
	}
	slices.Sort(names)
	if len(active) > 0 {
		slices.Sort(active)
		active = slices.Compact(active)
	}
	view := SuperTopicView{
		RootID:        "topic:" + topicKey,
		Topic:         displayTopic,
		Title:         displayTopic,
		LatestAt:      latestAt,
		TotalCount:    0,
		ReplyCount:    0,
		Workers:       names,
		ActiveWorkers: active,
		WorkerLinks:   links,
		Stuck:         stuck,
	}
	if timer, ok := activeWaitingTimersByTopic(st)[topicKey]; ok {
		view.HasWaitingTimer = true
		nextRun := timer.NextRun
		view.WaitingTimerNextRun = &nextRun
	}
	pins := normalizePinnedTopics(st.PinnedTopics)
	view.Pinned = slices.ContainsFunc(pins, func(pin string) bool {
		return strings.EqualFold(pin, view.RootID) || strings.EqualFold(pin, displayTopic)
	})
	view.Closed = isTopicClosed(view, normalizeClosedTopics(st.ClosedTopics))
	return view, true
}

// Start with the snapshot's worker and peer links, then extend membership
// across the database even when the anchor is still in the working set.
func (sp *Super) drawerTopic(ctx context.Context, st *State, h historySnapshot, groups []SuperTopicView, entryID, topic string) (SuperTopicView, error) {
	var seed SuperTopicView
	find := func(groups []SuperTopicView) int {
		byTitle := -1
		for i, g := range groups {
			if entryID != "" {
				if g.RootID == entryID || slices.Contains(g.EntryIDs, entryID) {
					return i
				}
			} else if normalizeTopicKey(g.Topic) == topic {
				return i
			} else if byTitle < 0 && g.Topic == "" &&
				(normalizeTopicKey(g.Title) == topic ||
					(seed.Topic == "" && seed.LatestID != "" && slices.Contains(g.EntryIDs, seed.LatestID))) {
				// A pinned unnamed chain can use its title as a fallback; with a warm
				// cache, projected history rows omit Text so match via seed.LatestID.
				byTitle = i
			}
		}
		return byTitle
	}
	if i := find(groups); i >= 0 {
		seed = groups[i]
	}
	rdb := sp.readDB()
	if rdb == nil {
		return seed, nil
	}
	key := topic
	if entryID != "" {
		if err := h.loadEntries(ctx, rdb, []string{entryID}, st.offWindowAcks); err != nil {
			return SuperTopicView{}, err
		}
		anchor := h.entries[entryID]
		if anchor == nil && seed.MissingRoot != nil {
			key = normalizeTopicKey(seed.Topic)
		} else if !pinnableEntry(anchor) {
			return SuperTopicView{}, nil
		} else {
			key = normalizeTopicKey(firstNonEmpty(anchor.Topic, seed.Topic))
		}
	}
	roots := slices.Clone(seed.EntryIDs)
	if entryID != "" {
		roots = append(roots, entryID)
	}
	for _, id := range roots {
		if e := h.entries[id]; e != nil && e.Re != nil && e.Re.Entry != "" {
			roots = append(roots, e.Re.Entry)
		}
	}
	for {
		for _, w := range st.Workers {
			if key != "" && w != nil && w.OriginEntry != "" && normalizeTopicKey(w.Topic) == key {
				roots = append(roots, w.OriginEntry)
			}
		}
		members, err := topicHistoryMembers(ctx, rdb, h, roots, key)
		if err != nil {
			return SuperTopicView{}, err
		}
		groups = buildTopicGroups(members, st.Workers)
		i := find(groups)
		if i < 0 {
			if entryID == "" && len(seed.EntryIDs) == 0 {
				return sp.drawerTopicFromSearch(ctx, st, h, topic)
			}
			return SuperTopicView{}, nil
		}
		g := groups[i]
		// A cold untagged reply may discover its name only through a parent.
		if key != "" || g.Topic == "" {
			return g, nil
		}
		key = normalizeTopicKey(g.Topic)
	}
}

// Search hits on unnamed chains have no title. Walk their reply links in one
// batch and check the actual root titles in search order, ignoring body matches.
func (sp *Super) drawerTopicFromSearch(ctx context.Context, st *State, h historySnapshot, topic string) (SuperTopicView, error) {
	var ids []string
	for _, hit := range sp.Search(mainThread, topic, 20).Results {
		if id := firstNonEmpty(hit.TargetID, hit.ID); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return SuperTopicView{}, nil
	}
	rdb := sp.readDB()
	if rdb == nil {
		return SuperTopicView{}, nil
	}
	members, err := topicHistoryMembers(ctx, rdb, h, ids, "")
	if err != nil {
		return SuperTopicView{}, err
	}
	groups := buildTopicGroups(members, st.Workers)
	candidates := make([]*SuperTopicView, len(ids))
	var roots []string
	for i := range groups {
		g := &groups[i]
		if g.Topic != "" {
			continue
		}
		for j, id := range ids {
			if slices.Contains(g.EntryIDs, id) {
				candidates[j] = g
				roots = append(roots, g.EntryIDs[0])
			}
		}
	}
	if err := h.loadEntries(ctx, rdb, roots, st.offWindowAcks); err != nil {
		return SuperTopicView{}, err
	}
	for _, g := range candidates {
		if g == nil {
			continue
		}
		first := h.entries[g.EntryIDs[0]]
		if !pinnableEntry(first) {
			continue
		}
		title, _, _ := topicSummaries("", first, g.MissingRoot, first, first)
		if normalizeTopicKey(title) == topic {
			return *g, nil
		}
	}
	return SuperTopicView{}, nil
}

// Use the covering topic index to resolve historical spellings. SQLite's
// built-in lower() folds ASCII only, while normalizeTopicKey handles Unicode.
func topicSpellings(ctx context.Context, db *sql.DB, key string) ([]string, error) {
	if key == "" {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT topic FROM entries WHERE topic > ''
		UNION ALL SELECT DISTINCT json_extract(data,'$.topic') FROM entries
		WHERE topic IS NULL AND json_valid(data) AND json_extract(data,'$.topic') IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if normalizeTopicKey(name) == key {
			names = append(names, name)
		}
	}
	return names, rows.Err()
}

// Walk quote links in both directions. UNION also terminates broken cycles.
// CROSS JOIN keeps the small set of related IDs on the outside of each
// index lookup. Read only grouping fields, never bodies or attachments.
const topicMembersQuery = `WITH RECURSIVE
	names(name) AS (SELECT value FROM json_each(?)),
	related(id) AS (
		SELECT value FROM json_each(?)
		UNION SELECT id FROM entries INDEXED BY entries_topic_at
			WHERE topic IS NOT NULL AND topic IN names AND thread IN ('','chat:main')
		UNION SELECT id FROM entries INDEXED BY entries_topic_null
			WHERE topic IS NULL AND json_valid(data)
			AND json_extract(data,'$.topic') IN names AND thread IN ('','chat:main')
		UNION SELECT json_extract(e.data,'$.re.entry') FROM related r CROSS JOIN entries e ON e.id=r.id
			WHERE e.thread IN ('','chat:main') AND json_valid(e.data) AND json_extract(e.data,'$.re.entry') IS NOT NULL
			AND json_extract(e.data,'$.re.entry') != ''
		UNION SELECT e.id FROM related r CROSS JOIN entries e INDEXED BY entries_reply_target
			ON json_extract(e.data,'$.re.entry')=r.id
			WHERE e.thread IN ('','chat:main') AND json_valid(e.data) AND json_extract(e.data,'$.re.entry') IS NOT NULL
			AND json_extract(e.data,'$.re.entry') != ''
	)
	SELECT e.id, COALESCE(e.topic,json_extract(e.data,'$.topic'),''), COALESCE(json_extract(e.data,'$.role'),''),
		COALESCE(json_extract(e.data,'$.at'),''), COALESCE(json_extract(e.data,'$.ref'),''),
		COALESCE(json_extract(e.data,'$.re.entry'),''), COALESCE(json_extract(e.data,'$.re.worker'),''),
		COALESCE(json_extract(e.data,'$.re.who'),''), COALESCE(json_extract(e.data,'$.re.worker_id'),''),
		COALESCE(json_extract(e.data,'$.in_place'),0)
	FROM related r CROSS JOIN entries e ON e.id=r.id
	WHERE e.thread IN ('','chat:main') AND json_valid(e.data)`

func topicHistoryMembers(ctx context.Context, db *sql.DB, h historySnapshot, roots []string, key string) ([]*Entry, error) {
	names, err := topicSpellings(ctx, db, key)
	if err != nil {
		return nil, err
	}
	rawNames, _ := json.Marshal(names)
	rawRoots, _ := json.Marshal(roots)
	rows, err := db.QueryContext(ctx, topicMembersQuery, string(rawNames), string(rawRoots))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []*Entry
	for rows.Next() {
		var e Entry
		var q Quote
		var at string
		if err := rows.Scan(&e.ID, &e.Topic, &e.Role, &at, &e.Ref, &q.Entry, &q.Worker, &q.Who, &q.WorkerID, &e.InPlace); err != nil {
			return nil, err
		}
		if h.entries[e.ID] != nil {
			continue
		}
		e.At, _ = time.Parse(time.RFC3339Nano, at)
		if q.Entry != "" || q.Worker != "" || q.Who != "" {
			e.Re = &q
		}
		members = append(members, &e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, e := range h.entries {
		if entryInThread(e, mainThread) {
			members = append(members, e)
		}
	}
	sort.Slice(members, func(i, j int) bool { return idNum(members[i].ID) < idNum(members[j].ID) })
	return members, nil
}

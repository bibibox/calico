package calico

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"time"
)

const (
	chatDeleteTTL     = time.Minute
	chatDeleteHoldTTL = 12 * time.Second
)

type chatDeleteRequest struct {
	ID    string   `json:"id"`
	Scope string   `json:"scope"`
	IDs   []string `json:"ids"` // Exact turn shown by the preview, checked again at commit.
}

type chatDeletePreview struct {
	ID   string `json:"id"`
	Role string `json:"role"`
	Text string `json:"text"`
}

type chatDeleteResult struct {
	Items     []chatDeletePreview `json:"items,omitempty"`
	IDs       []string            `json:"ids"`
	QueuedIDs []string            `json:"queued_ids,omitempty"`
	Revision  int                 `json:"revision"`
}

var errTurnChanged = errors.New("the conversation changed, preview it again")

func (s *Server) superDeleteChat(w http.ResponseWriter, r *http.Request) {
	var req chatDeleteRequest
	if !decode(w, r, &req) {
		return
	}
	if !isValidEntryID(req.ID) || (req.Scope != "preview" && req.Scope != "hold" && req.Scope != "release" && req.Scope != "message" && req.Scope != "turn") {
		writeJSON(w, 400, map[string]string{"error": "invalid message or deletion scope"})
		return
	}
	result, err := s.sup.deleteChat(r.Context(), req)
	switch {
	case errors.Is(err, errEntryNotFound):
		writeJSON(w, 404, map[string]string{"error": "message not found in main chat"})
	case errors.Is(err, errTurnChanged):
		writeJSON(w, 409, map[string]string{"error": "turn changed, preview again"})
	case err != nil:
		writeJSON(w, 500, map[string]string{"error": "chat deletion failed"})
	default:
		writeJSON(w, 200, result)
	}
}

// A turn follows explicit replies and worker origins. Another independent human
// message starts a new turn even when it quotes a previous answer. Concurrent
// work can interleave, so neither proximity nor a shared topic is an edge.
type chatLink struct {
	role, parent     string
	worker, workerID string
	report           string // hidden row of the worker's report it answers
	inline           bool
}

func (sp *Super) chatLinks(ctx context.Context) (map[string]chatLink, error) {
	// History can extend well beyond the in-memory window. Only project links,
	// never load the whole transcript or its attachments into memory.
	rows, err := sp.db.QueryContext(ctx, `SELECT id, json_extract(data,'$.role'),
		coalesce(json_extract(data,'$.re.entry'),json_extract(data,'$.re.report'),json_extract(data,'$.turn_origin'),''),
		coalesce(json_extract(data,'$.re.worker'),json_extract(data,'$.ref'),''),
		coalesce(json_extract(data,'$.re.worker_id'),json_extract(data,'$.worker_id'),''),
		coalesce(json_extract(data,'$.re.report'),''),
		coalesce(json_extract(data,'$.in_place'),0)
		FROM entries WHERE thread IN ('',?) AND json_valid(data)`, mainThread)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := map[string]chatLink{}
	for rows.Next() {
		var id string
		var link chatLink
		if err := rows.Scan(&id, &link.role, &link.parent, &link.worker, &link.workerID, &link.report, &link.inline); err != nil {
			return nil, err
		}
		links[id] = link
	}
	return links, rows.Err()
}

func (sp *Super) turnIDsLocked(id string, links map[string]chatLink) []string {
	for _, e := range sp.st.Entries {
		if !entryInThread(e, mainThread) {
			continue
		}
		l := chatLink{role: e.Role, parent: e.TurnOrigin, worker: e.Ref, workerID: e.WorkerID, inline: e.InPlace}
		if e.Re != nil {
			l.parent, l.report = cmp.Or(e.Re.Entry, e.Re.Report, e.TurnOrigin), e.Re.Report
			l.workerID = cmp.Or(e.Re.WorkerID, e.WorkerID)
			if e.Re.Worker != "" {
				l.worker = e.Re.Worker
			}
		}
		links[e.ID] = l
	}
	placed := map[string]bool{} // reports whose reply names their turn
	for _, l := range links {
		if l.parent != l.report {
			placed[l.report] = true
		}
	}
	adj := map[string][]string{}
	for child, l := range links {
		if l.role == "user" && !l.inline {
			continue
		}
		parent := l.parent
		if parent == "" && l.worker != "" {
			// A resumed worker has a new ID and the same origin, so its earlier rows
			// go by name. A placed one must not: the name may have passed to another
			// turn's worker, and would join the two.
			if w := sp.st.Workers[l.worker]; w != nil && (!placed[child] || workerIDMatches(w, l.workerID)) {
				parent = w.OriginEntry
			}
		}
		for _, up := range []string{parent, l.report} {
			if _, ok := links[up]; !ok || idNum(up) >= idNum(child) {
				continue
			}
			adj[up] = append(adj[up], child)
			adj[child] = append(adj[child], up)
		}
	}
	ids := []string{id}
	seen := map[string]bool{id: true}
	for i := 0; i < len(ids); i++ {
		for _, next := range adj[ids[i]] {
			if !seen[next] {
				seen[next] = true
				ids = append(ids, next)
			}
		}
	}
	slices.SortFunc(ids, func(a, b string) int { return cmp.Compare(idNum(a), idNum(b)) })
	return ids
}

func (sp *Super) queuedChatEntryIDsLocked(ids []string) []string {
	if sp == nil || sp.st == nil || len(ids) == 0 {
		return nil
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	hit := make(map[string]bool)
	for _, tr := range sp.st.Triggers {
		if tr == nil || tr.Source != "chat" || tr.Status != "queued" ||
			normalizeThreadID(tr.Thread) != mainThread ||
			sp.routerDelivering[tr.ID] || sp.isRouterTriggerHandledLocked(tr.ID) {
			continue
		}
		if want[tr.Ref] {
			hit[tr.Ref] = true
		}
		if want[tr.Entry] {
			hit[tr.Entry] = true
		}
	}
	if len(hit) == 0 {
		return nil
	}
	out := make([]string, 0, len(hit))
	for _, id := range ids {
		if hit[id] {
			out = append(out, id)
		}
	}
	return out
}

func (sp *Super) pruneChatDeleteHoldLocked(now time.Time) bool {
	if sp == nil || len(sp.chatDeleteHold) == 0 {
		return false
	}
	expired := false
	for id, exp := range sp.chatDeleteHold {
		if !now.Before(exp) {
			delete(sp.chatDeleteHold, id)
			expired = true
		}
	}
	if len(sp.chatDeleteHold) == 0 {
		sp.chatDeleteHold = nil
	}
	return expired
}

func (sp *Super) isChatDeleteHeldLocked(t *Trigger, now time.Time) bool {
	if sp == nil || len(sp.chatDeleteHold) == 0 || t == nil || t.Source != "chat" || normalizeThreadID(t.Thread) != mainThread {
		return false
	}
	check := func(id string) bool {
		if id == "" {
			return false
		}
		exp, ok := sp.chatDeleteHold[id]
		if !ok {
			return false
		}
		if now.Before(exp) {
			return true
		}
		delete(sp.chatDeleteHold, id)
		if len(sp.chatDeleteHold) == 0 {
			sp.chatDeleteHold = nil
		}
		return false
	}
	return check(t.Ref) || check(t.Entry)
}

func (sp *Super) armChatDeleteHoldTimerLocked(now time.Time) {
	if sp == nil {
		return
	}
	if sp.chatDeleteHoldTimer != nil {
		sp.chatDeleteHoldTimer.Stop()
		sp.chatDeleteHoldTimer = nil
	}
	sp.pruneChatDeleteHoldLocked(now)
	if len(sp.chatDeleteHold) == 0 {
		return
	}
	var earliest time.Time
	for _, exp := range sp.chatDeleteHold {
		if earliest.IsZero() || exp.Before(earliest) {
			earliest = exp
		}
	}
	wait := earliest.Sub(now)
	if wait < time.Millisecond {
		wait = time.Millisecond
	}
	sp.chatDeleteHoldTimer = time.AfterFunc(wait, sp.onChatDeleteHoldTimer)
}

func (sp *Super) onChatDeleteHoldTimer() {
	if sp == nil {
		return
	}
	sp.mu.Lock()
	now := sp.now()
	expired := sp.pruneChatDeleteHoldLocked(now)
	sp.armChatDeleteHoldTimerLocked(now)
	sp.mu.Unlock()
	if expired {
		sp.wakeRouterLoop()
	}
}

func (sp *Super) clearChatDeleteHoldLocked(ids []string) bool {
	if sp == nil || len(sp.chatDeleteHold) == 0 || len(ids) == 0 {
		return false
	}
	removed := false
	for _, id := range ids {
		if _, ok := sp.chatDeleteHold[id]; ok {
			delete(sp.chatDeleteHold, id)
			removed = true
		}
	}
	if len(sp.chatDeleteHold) == 0 {
		sp.chatDeleteHold = nil
	}
	if removed {
		sp.armChatDeleteHoldTimerLocked(sp.now())
	}
	return removed
}

func normalizedDeleteTargetIDs(req chatDeleteRequest) []string {
	out := make([]string, 0, max(1, len(req.IDs)))
	seen := map[string]bool{}
	add := func(id string) {
		if !isValidEntryID(id) || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	for _, id := range req.IDs {
		add(id)
	}
	add(req.ID)
	return out
}

func (sp *Super) deleteChat(ctx context.Context, req chatDeleteRequest) (chatDeleteResult, error) {
	var result chatDeleteResult
	if sp.db == nil {
		return result, errors.New("chat storage unavailable")
	}
	if req.Scope == "hold" {
		ids := normalizedDeleteTargetIDs(req)
		sp.mu.Lock()
		target := sp.findEntryLocked(req.ID)
		if !entryInThread(target, mainThread) || (target.Role != "user" && target.Role != "calico") {
			sp.mu.Unlock()
			return result, errEntryNotFound
		}
		now := sp.now()
		exp := now.Add(chatDeleteHoldTTL)
		if sp.chatDeleteHold == nil {
			sp.chatDeleteHold = map[string]time.Time{}
		}
		for _, id := range ids {
			sp.chatDeleteHold[id] = exp
		}
		sp.armChatDeleteHoldTimerLocked(now)
		result.IDs = ids
		result.QueuedIDs = sp.queuedChatEntryIDsLocked(ids)
		result.Revision = sp.st.ChatRevision
		sp.mu.Unlock()
		return result, nil
	}
	if req.Scope == "release" {
		ids := normalizedDeleteTargetIDs(req)
		sp.mu.Lock()
		released := sp.clearChatDeleteHoldLocked(ids)
		result.IDs = ids
		result.Revision = sp.st.ChatRevision
		sp.mu.Unlock()
		if released {
			sp.wakeRouterLoop()
		}
		return result, nil
	}
	// Preview reads a best-effort snapshot. The write rechecks the exact set
	// under both writer locks before it commits.
	if req.Scope != "preview" {
		if sp.searchBackfillDone != nil {
			select {
			case <-sp.searchBackfillDone:
			case <-ctx.Done():
				return result, ctx.Err()
			}
		}
		sp.flushMu.Lock()
		defer sp.flushMu.Unlock()
	}
	var links map[string]chatLink
	if req.Scope != "message" {
		var err error
		links, err = sp.chatLinks(ctx)
		if err != nil {
			return result, err
		}
	}
	if req.Scope != "preview" {
		sp.searchSyncMu.Lock()
		defer sp.searchSyncMu.Unlock()
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	target := sp.findEntryLocked(req.ID)
	if !entryInThread(target, mainThread) || (target.Role != "user" && target.Role != "calico") {
		return result, errEntryNotFound
	}
	result.IDs = []string{req.ID}
	if req.Scope != "message" {
		result.IDs = sp.turnIDsLocked(req.ID, links)
		if req.Scope == "preview" {
			// Include off-screen history so confirmation shows exactly what will go.
			live := map[string]*Entry{}
			for _, e := range sp.st.Entries {
				live[e.ID] = e
			}
			for _, id := range result.IDs {
				e := live[id]
				if e == nil {
					e = sp.findEntryLocked(id)
				}
				if e == nil {
					return result, errTurnChanged
				}
				result.Items = append(result.Items, chatDeletePreview{id, e.Role, clip(cleanSearchText(e, false), 96)})
			}
			result.QueuedIDs = sp.queuedChatEntryIDsLocked(result.IDs)
			result.Revision = sp.st.ChatRevision
			return result, nil
		}
		if !slices.Equal(result.IDs, req.IDs) {
			return result, errTurnChanged
		}
	}
	if err := sp.removeChatEntriesLocked(result.IDs); err != nil {
		return result, err
	}
	result.Revision = sp.st.ChatRevision
	return result, nil
}

// Stage new slices and copies first. On a failed SQLite commit the published
// timeline, pins, pending decisions and the next SSE snapshot stay intact.
func (sp *Super) removeChatEntriesLocked(ids []string) error {
	gone := make(map[string]bool, len(ids))
	next := *sp.st
	next.ChatRevision++
	next.Dismissed = maps.Clone(sp.st.Dismissed)
	for _, id := range ids {
		gone[id] = true
		delete(next.Dismissed, id)
	}
	removed := func(id string) bool { return gone[id] }
	next.Pinned = slices.DeleteFunc(slices.Clone(next.Pinned), removed)
	next.PendingIDs = slices.DeleteFunc(slices.Clone(next.PendingIDs), removed)
	// Stage queue changes with the deletion. Delivery can already hold a slice
	// of these pointers, so publish to the original objects only after commit.
	var ignored []*Trigger
	next.Triggers = slices.Clone(sp.st.Triggers)
	for i, tr := range next.Triggers {
		if tr == nil || tr.Source != "chat" || tr.Status != "queued" ||
			normalizeThreadID(tr.Thread) != mainThread || (!gone[tr.Ref] && !gone[tr.Entry]) ||
			sp.routerDelivering[tr.ID] || sp.isRouterTriggerHandledLocked(tr.ID) {
			continue
		}
		cp := *tr
		cp.Status = "ignored"
		next.Triggers[i] = &cp
		ignored = append(ignored, tr)
	}
	next.Entries = nil
	current := map[string]*Entry{}
	changed := map[string]*Entry{}
	add := func(e *Entry) {
		if gone[e.ID] {
			return
		}
		quoted := e.Re != nil && gone[cmp.Or(e.Re.Entry, e.Re.Report)] // without an entry, the text is the report's
		if quoted || gone[e.TurnOrigin] || (e.Pick != nil && gone[e.Pick.By]) {
			e = cloneEntry(e)
			if quoted {
				if re := e.Re; re.Report != "" && !gone[re.Report] { // it still answers the worker
					e.Re = &Quote{Worker: re.Worker, WorkerID: re.WorkerID, Report: re.Report, Who: re.Worker}
				} else {
					e.Re = nil
				}
				e.InPlace = false
			}
			if gone[e.TurnOrigin] {
				e.TurnOrigin = ""
			}
			if e.Pick != nil && gone[e.Pick.By] {
				e.Pick.By = ""
			}
			changed[e.ID] = e
		}
		next.Entries = append(next.Entries, e)
	}
	for _, e := range sp.st.Entries {
		add(e)
	}
	for _, e := range next.Entries {
		current[e.ID] = e
	}
	live := next.Entries
	raw, _ := json.Marshal(ids)
	// Quoted text is copied into replies, including older pages outside st.Entries.
	err := loadEntryRows(sp.db, `WITH gone AS (SELECT value FROM json_each(?))
		SELECT data,source_label,source_url,source_handoff FROM entries
		WHERE json_valid(data) AND (coalesce(json_extract(data,'$.re.entry'),json_extract(data,'$.re.report')) IN gone
		OR json_extract(data,'$.turn_origin') IN gone OR json_extract(data,'$.pick.by') IN gone)`,
		func(e *Entry) {
			if current[e.ID] == nil {
				add(e)
			}
		}, string(raw))
	if err != nil {
		return err
	}
	if _, err = saveStateWithChatDelete(sp.db, &next, nil, sp.saved, ids); err != nil {
		return err
	}
	for _, tr := range ignored {
		tr.Status = "ignored"
	}
	sp.st.Entries = live
	if len(live) < 60 {
		// Preserve a paging anchor even when the whole live window was deleted.
		var tail []*Entry
		if err := loadEntryRows(sp.db, `SELECT data, source_label, source_url, source_handoff
          FROM (SELECT * FROM entries ORDER BY n DESC LIMIT 600) ORDER BY n`, func(e *Entry) { tail = append(tail, e) }); err == nil && len(tail) > len(live) {
			for i, e := range tail {
				if cur := current[e.ID]; cur != nil {
					tail[i] = cur
				}
			}
			sp.st.Entries = tail
		}
	}
	sp.st.Pinned, sp.st.PendingIDs, sp.st.Dismissed = next.Pinned, next.PendingIDs, next.Dismissed
	sp.st.ChatRevision = next.ChatRevision
	sp.lastChatDelete = ids
	sp.lastChatDeleteUntil = sp.now().Add(chatDeleteTTL)
	// Bound repeated SSE snapshots. Clients discard older pages on a revision gap.
	if len(ids) > 256 {
		sp.lastChatDelete = nil
	}
	sp.clearChatDeleteHoldLocked(ids)
	if sp.saved != nil {
		sp.saved.topicAggs = nil
	}
	for _, id := range ids {
		delete(sp.entryCache, id)
		if sp.saved != nil {
			delete(sp.saved.entries, id)
			delete(sp.saved.search, "entry:"+id)
		}
		sp.clearMissedEntryLocked(id)
	}
	for id, e := range changed {
		if sp.entryCache[id] != nil {
			sp.entryCache[id] = e
		}
	}
	for token, approval := range sp.approvalTokens {
		if gone[approval.EntryID] {
			delete(sp.approvalTokens, token)
		}
	}
	sp.changedLocked()
	return nil
}

func deleteChatRows(tx *sql.Tx, ids []string, st *State, nextSearch map[string]string) error {
	raw, _ := json.Marshal(ids)
	for _, q := range []string{
		"DELETE FROM entries WHERE id IN (SELECT value FROM json_each(?))",
		"DELETE FROM approval_tokens WHERE entry_id IN (SELECT value FROM json_each(?))",
	} {
		if _, err := tx.Exec(q, string(raw)); err != nil {
			return err
		}
	}
	for _, id := range ids {
		if err := deleteSearchDoc(tx, "entry:"+id); err != nil {
			return err
		}
	}
	// A file or topic may be shared. Only remove routes pointing at deleted
	// messages, and let surviving sources supply the replacement route.
	rows, err := tx.Query(`SELECT doc_id FROM search_docs WHERE kind IN ('file','topic')
		AND json_extract(route_json,'$.entry') IN (SELECT value FROM json_each(?))`, string(raw))
	if err != nil {
		return err
	}
	stale := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		stale[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for key := range stale {
		if err := deleteSearchDoc(tx, key); err != nil {
			return err
		}
		if nextSearch != nil {
			nextSearch[key] = "" // evict after commit unless rebuilt below
		}
	}
	if len(stale) == 0 {
		return nil
	}
	// Recover shared file/topic routes from surviving history, including pages
	// beyond the flush cache. Only index paths whose previous source vanished.
	replacements := map[string]searchDoc{}
	topics := map[string]*topicAgg{}
	for _, w := range st.Workers {
		if isTopicAggWorker(w) && stale[topicDocID(w.Topic)] {
			addTopicAgg(topics, w.Topic, w.CreatedAt, w.Thread, w.Name)
		}
	}
	// Search documents contain the topic and every indexed path. Limit decoding
	// to possible matches and verify each source against the actual entry.
	keys := make([]string, 0, len(stale))
	for key := range stale {
		keys = append(keys, key)
	}
	keysJSON, _ := json.Marshal(keys)
	rows, err = tx.Query(`WITH wanted AS (SELECT value AS key FROM json_each(?))
        SELECT e.data FROM entries e JOIN search_docs d ON d.doc_id='entry:'||e.id
        WHERE EXISTS (SELECT 1 FROM wanted WHERE
          (key LIKE 'topic:%' AND lower(trim(d.title)) = substr(key,7)) OR
          (key LIKE 'file:%' AND instr(d.body,substr(key,6))>0)) ORDER BY e.n`, string(keysJSON))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return err
		}
		var e Entry
		if json.Unmarshal([]byte(data), &e) != nil {
			continue
		}
		if stale[topicDocID(e.Topic)] && isTopicAggEntry(&e) {
			addTopicAgg(topics, e.Topic, e.At, e.Thread, e.ID)
		}
		for _, d := range searchDocsForEntryFiles(&e) {
			if stale[d.DocID] {
				replacements[d.DocID] = d
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, d := range topicDocsFromAggs(topics) {
		replacements[d.DocID] = d
	}
	for _, d := range replacements {
		if err := upsertSearchDoc(tx, d); err != nil {
			return err
		}
		if nextSearch != nil {
			nextSearch[d.DocID] = d.Hash
		}
	}
	return nil
}

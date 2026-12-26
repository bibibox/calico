package calico

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Doc kinds stored in search_docs.kind.
const (
	searchKindEntry  = "entry"
	searchKindWorker = "worker"
	searchKindTopic  = "topic"
	searchKindMemory = "memory"
	searchKindDream  = "dream"
	searchKindFile   = "file"

	// Cap indexed body text for gone history workers so large historical fleets
	// cannot bloat search_docs or the FTS5 inverted index.
	searchGoneWorkerMaxBodyBytes = 4096
)

func isGoneWorkerStatus(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "gone")
}

func searchRouteStatus(routeJSON string) string {
	if strings.TrimSpace(routeJSON) == "" {
		return ""
	}
	var route struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(routeJSON), &route); err != nil {
		return ""
	}
	return route.Status
}

// truncateUTF8Bytes clips s to at most maxBytes bytes without splitting a
// multi-byte UTF-8 rune.
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// searchDoc is one indexed unit. title/meta/body are the raw text kept for
// snippets; the FTS table stores their tokenized forms.
type searchDoc struct {
	DocID      string
	Kind       string
	Title      string
	Body       string
	Meta       string
	RouteJSON  string
	TS         int64
	Boost      float64
	Hash       string
	ChatThread string
}

func searchDocChatThread(d searchDoc) string {
	if d.Kind != searchKindEntry {
		return ""
	}
	if d.ChatThread != "" {
		return d.ChatThread
	}
	if strings.TrimSpace(d.RouteJSON) == "" {
		return ""
	}
	var route struct {
		Role      string `json:"role"`
		Thread    string `json:"thread"`
		PeerEvent bool   `json:"peer_event"`
	}
	if err := json.Unmarshal([]byte(d.RouteJSON), &route); err != nil {
		return ""
	}
	if route.Role == "user" || route.Role == "calico" || (route.Role == "event" && route.PeerEvent) {
		if route.Thread == "" {
			return mainThread
		}
		return route.Thread
	}
	return ""
}

func (d searchDoc) withHash() searchDoc {
	h := sha256.New()
	for _, s := range []string{d.Kind, d.Title, d.Meta, d.Body} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	h.Write([]byte(strconv.FormatFloat(d.Boost, 'g', -1, 64)))
	h.Write([]byte(strconv.FormatInt(d.TS, 10)))
	d.Hash = hex.EncodeToString(h.Sum(nil))[:32]
	return d
}

// sqlExecer is satisfied by *sql.DB, *sql.Tx and sqliteWriteConn.
type sqlExecer interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// upsertSearchDoc writes the metadata row and refreshes its FTS5 row in the
// caller's transaction (or autocommit when given a *sql.DB).
func upsertSearchDoc(ex sqlExecer, d searchDoc) error {
	if d.DocID == "" {
		return nil
	}
	chatThread := searchDocChatThread(d)
	_, err := ex.Exec(`INSERT INTO search_docs(doc_id,kind,title,body,meta,route_json,ts,boost,hash,chat_thread)
		VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(doc_id) DO UPDATE SET kind=excluded.kind, title=excluded.title, body=excluded.body,
			meta=excluded.meta, route_json=excluded.route_json, ts=excluded.ts, boost=excluded.boost, hash=excluded.hash, chat_thread=excluded.chat_thread`,
		d.DocID, d.Kind, d.Title, d.Body, d.Meta, d.RouteJSON, d.TS, d.Boost, d.Hash, chatThread)
	if err != nil {
		return err
	}
	var id int64
	// id is an INTEGER PRIMARY KEY alias for rowid, so search_fts.rowid and
	// search_docs.id stay aligned even after VACUUM renumbers nothing.
	if err := ex.QueryRow(`SELECT id FROM search_docs WHERE doc_id=?`, d.DocID).Scan(&id); err != nil {
		return err
	}
	if _, err := ex.Exec(`DELETE FROM search_fts WHERE rowid=?`, id); err != nil {
		return err
	}
	_, err = ex.Exec(`INSERT INTO search_fts(rowid,doc_id,kind,title,meta,body) VALUES(?,?,?,?,?,?)`,
		id, d.DocID, d.Kind, searchIndexText(d.Title), searchIndexText(d.Meta), searchIndexText(d.Body))
	return err
}

func deleteSearchDoc(ex sqlExecer, docID string) error {
	if docID == "" {
		return nil
	}
	var id int64
	err := ex.QueryRow(`SELECT id FROM search_docs WHERE doc_id=?`, docID).Scan(&id)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := ex.Exec(`DELETE FROM search_fts WHERE rowid=?`, id); err != nil {
		return err
	}
	_, err = ex.Exec(`DELETE FROM search_docs WHERE doc_id=?`, docID)
	return err
}

func indexSearchDocs(db *sql.DB, docs []searchDoc) error {
	if db == nil || len(docs) == 0 {
		return nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, d := range docs {
		if err := upsertSearchDoc(tx, d); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------------------------------------------------------------- doc builders

func entryBoost(e *Entry, pinned map[string]bool) float64 {
	if e == nil {
		return 0
	}
	b := 0.05
	if pinned[e.ID] {
		b += 0.35
	}
	if claps := e.clapCount(); claps > 0 {
		b += math.Min(0.25, 0.05*float64(claps))
	}
	if e.isDownvoted() {
		b -= 0.6
	}
	return b
}

// searchDocForEntry indexes the cleaned message text plus the structured bits
// the legacy substring search surfaced indirectly: quoted author/text (re),
// decision receipts (pick) and deliverable file paths.
func searchDocForEntry(e *Entry, pinned map[string]bool) searchDoc {
	if e == nil || e.ID == "" {
		return searchDoc{}
	}
	var b strings.Builder
	b.WriteString(cleanSearchText(e, true))
	var reWho string
	if e.Re != nil {
		reWho = strings.TrimSpace(e.Re.Who)
		if reWho != "" {
			b.WriteString("\n")
			b.WriteString(reWho)
		}
		if strings.TrimSpace(e.Re.Text) != "" {
			b.WriteString("\n")
			b.WriteString(e.Re.Text)
		}
	}
	if e.Pick != nil && strings.TrimSpace(e.Pick.Text) != "" {
		b.WriteString("\n")
		b.WriteString(e.Pick.Text)
	}
	for _, fp := range e.Files {
		if strings.TrimSpace(fp) != "" {
			b.WriteString("\n")
			b.WriteString(fp)
		}
	}
	routeMap := map[string]any{
		"scope":  "chat",
		"thread": e.Thread,
		"role":   e.Role,
		"n":      idNum(e.ID),
	}
	if e.Role == "event" && isPeerEventRef(e.Ref) {
		routeMap["peer_event"] = true
	}
	route, _ := json.Marshal(routeMap)
	// Role is query-controlled metadata, not content: indexing it made a search
	// for "calico"/"user" recall the entire history. Keep only real provenance.
	meta := strings.TrimSpace(strings.Join(searchNonEmpty([]string{e.SourceLabel, e.Ref, reWho}), " "))
	title := strings.TrimSpace(e.Topic)
	chatThread := ""
	if searchEntryIndexable(e) {
		chatThread = orStr(e.Thread, mainThread)
	}
	return searchDoc{
		DocID:      "entry:" + e.ID,
		Kind:       searchKindEntry,
		Title:      title,
		Body:       b.String(),
		Meta:       meta,
		RouteJSON:  string(route),
		TS:         e.At.UnixMilli(),
		Boost:      entryBoost(e, pinned),
		ChatThread: chatThread,
	}.withHash()
}

func searchDocForWorker(w *Worker) searchDoc {
	if w == nil || w.Name == "" {
		return searchDoc{}
	}
	body := strings.Join(searchNonEmpty([]string{
		w.Name, w.Label, w.Topic, w.Task, w.Note, w.LastReport, w.LastError, w.Cwd, w.Model, w.Kind,
	}), "\n")
	if isGoneWorkerStatus(w.Status) {
		body = truncateUTF8Bytes(body, searchGoneWorkerMaxBodyBytes)
	}
	title := strings.TrimSpace(w.Label)
	if title == "" {
		title = w.Name
	}
	meta := strings.Join(searchNonEmpty([]string{w.Kind, w.Status, w.Machine, w.CreatedBy}), " ")
	boost := 0.1
	switch strings.ToLower(w.Status) {
	case "working", "starting", "retrying":
		boost += 0.3
	case "blocked":
		boost += 0.45
	case "error", "failed":
		boost += 0.2
	}
	if w.Ended || w.Stopped {
		boost -= 0.15
	}
	ts := w.CreatedAt
	if !w.ReportAt.IsZero() {
		ts = w.ReportAt
	}
	route, _ := json.Marshal(map[string]any{
		"scope":  "worker",
		"worker": w.Name,
		"status": w.Status,
		"thread": w.Thread,
	})
	return searchDoc{
		DocID:     "worker:" + w.Name,
		Kind:      searchKindWorker,
		Title:     title,
		Body:      body,
		Meta:      meta,
		RouteJSON: string(route),
		TS:        ts.UnixMilli(),
		Boost:     boost,
	}.withHash()
}

type topicAgg struct {
	label, thread, entry string
	ts, entryTS          int64
}

func isTopicAggThread(thread string) bool {
	return thread == "" || thread == mainThread
}

func isTopicAggRole(role string) bool {
	return role == "user" || role == "calico"
}

func isTopicAggEntry(e *Entry) bool {
	return e != nil && e.ID != "" && isTopicAggThread(e.Thread) && isTopicAggRole(e.Role)
}

func isTopicAggWorker(w *Worker) bool {
	return w != nil && isTopicAggThread(w.Thread)
}

func addTopicAgg(aggs map[string]*topicAgg, topic string, at time.Time, thread, entry string) {
	topic = cleanTopic(topic)
	if topic == "" {
		return
	}
	key := strings.ToLower(topic)
	a := aggs[key]
	if a == nil {
		a = &topicAgg{label: topic}
		aggs[key] = a
	}
	ms := at.UnixMilli()
	valid := isValidEntryID(entry)
	if ms > a.ts {
		a.ts = ms
		if valid || !isValidEntryID(a.entry) {
			a.thread, a.entry = thread, entry
		} else if a.thread == "" {
			a.thread = thread
		}
	}
	if valid && (ms > a.entryTS || !isValidEntryID(a.entry)) {
		a.entryTS, a.thread, a.entry = ms, thread, entry
	}
}

func topicDocsFromAggs(aggs map[string]*topicAgg) []searchDoc {
	out := make([]searchDoc, 0, len(aggs))
	for key, a := range aggs {
		route, _ := json.Marshal(map[string]any{
			"scope":  "topic",
			"topic":  a.label,
			"entry":  a.entry,
			"thread": a.thread,
		})
		out = append(out, searchDoc{
			DocID: "topic:" + key,
			Kind:  searchKindTopic,
			Title: a.label,
			Body:  a.label,
			// An empty meta keeps the kind name out of the searchable text.
			Meta:      "",
			RouteJSON: string(route),
			TS:        a.ts,
			Boost:     0.08,
		}.withHash())
	}
	return out
}

// searchDocsForTopics aggregates the short topic titles declared on entries and
// workers, so scope=topic covers the whole historical topic vocabulary (not just
// peer thread subjects).
func searchDocsForTopics(st *State) []searchDoc {
	if st == nil {
		return nil
	}
	aggs := map[string]*topicAgg{}
	for _, e := range st.Entries {
		if isTopicAggEntry(e) {
			addTopicAgg(aggs, e.Topic, e.At, e.Thread, e.ID)
		}
	}
	for _, w := range st.Workers {
		if isTopicAggWorker(w) {
			addTopicAgg(aggs, w.Topic, w.CreatedAt, w.Thread, w.Name)
		}
	}
	return topicDocsFromAggs(aggs)
}

func searchDocForThread(th *Thread) searchDoc {
	if th == nil || th.ID == "" {
		return searchDoc{}
	}
	body := strings.Join(searchNonEmpty(append([]string{th.ID, th.Title}, th.Subscribers...)), "\n")
	title := strings.TrimSpace(th.Title)
	if title == "" {
		title = th.ID
	}
	route, _ := json.Marshal(map[string]any{"scope": "topic", "thread": th.ID})
	return searchDoc{
		DocID: "topic:thread:" + th.ID,
		Kind:  searchKindTopic,
		Title: title,
		Body:  body,
		// The thread id already lives in body; keep it out of meta too.
		Meta:      "",
		RouteJSON: string(route),
		TS:        th.LastAt.UnixMilli(),
		Boost:     0.05,
	}.withHash()
}

var searchFilePathRe = regexp.MustCompile(`(?:^|[\s(（"'"])((?:~|/)[^\s"'()（）\[\]]+\.(?:png|jpe?g|gif|webp|svg|pdf|md|txt|csv|jsonl?|log|zip|tarball|tar|gz|bz2|xlsx?|docx?|pptx?|html?|go|py|js|ts|sh|sql|yaml|yml|toml))`)

// entryFilePaths collects explicit --file deliverables plus file-looking paths
// found in the message body (uploads/ and local paths), de-duplicated.
func entryFilePaths(e *Entry) []string {
	if e == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, p := range e.Files {
		add(p)
	}
	for _, m := range searchFilePathRe.FindAllStringSubmatch(e.Text, -1) {
		add(m[1])
	}
	return out
}

func isPeerEventRef(ref string) bool {
	r := strings.TrimSpace(ref)
	return strings.HasPrefix(r, "peer:") || strings.HasPrefix(r, "peer-req:")
}

// searchEntryIndexable reports whether an entry belongs in the searchable
// corpus. Ordinary role=event rows (spawn/done/info chatter) are skipped,
// while inbound peer events (peer:* / peer-req:*) are indexed into chat search
// so clicking a peer gray bar or searching a pal name reliably matches.
func searchEntryIndexable(e *Entry) bool {
	return e != nil && e.ID != "" && (e.Role == "user" || e.Role == "calico" || (e.Role == "event" && isPeerEventRef(e.Ref)))
}

func searchDocsForEntryFiles(e *Entry) []searchDoc {
	if !searchEntryIndexable(e) {
		return nil
	}
	paths := entryFilePaths(e)
	if len(paths) == 0 {
		return nil
	}
	out := make([]searchDoc, 0, len(paths))
	for _, p := range paths {
		base := filepath.Base(strings.ReplaceAll(p, "\\", "/"))
		route, _ := json.Marshal(map[string]any{
			"scope":  "file",
			"path":   p,
			"entry":  e.ID,
			"thread": e.Thread,
		})
		out = append(out, searchDoc{
			DocID:     "file:" + p,
			Kind:      searchKindFile,
			Title:     base,
			Body:      p,
			Meta:      p,
			RouteJSON: string(route),
			TS:        e.At.UnixMilli(),
			Boost:     0,
		}.withHash())
	}
	return out
}

func searchNonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ---------------------------------------------------------------- pending sync

// pinnedSetLocked returns the current pin set as a lookup map. Callers hold
// sp.mu. A nil return means nothing is pinned (entryBoost reads nil maps fine).
func (sp *Super) pinnedSetLocked() map[string]bool {
	if sp == nil || sp.st == nil || len(sp.st.Pinned) == 0 {
		return nil
	}
	out := make(map[string]bool, len(sp.st.Pinned))
	for _, id := range sp.st.Pinned {
		if id != "" {
			out[id] = true
		}
	}
	return out
}

// searchStateSnapshot is the lock-free view of the working set that the search
// indexer builds documents from. It is copied under sp.mu; all text cleaning,
// hashing and SQLite writes then happen without holding the lock.
type searchStateSnapshot struct {
	entries      []Entry
	workers      []Worker
	threads      []Thread
	pinned       map[string]bool
	pinnedTopics []string
	dirty        bool
}

func snapshotSearchStateLocked(sp *Super) searchStateSnapshot {
	snap := searchStateSnapshot{
		pinned:       sp.pinnedSetLocked(),
		pinnedTopics: slices.Clone(sp.st.PinnedTopics),
		dirty:        sp.dirty,
	}
	snap.entries = make([]Entry, 0, len(sp.st.Entries))
	for _, e := range sp.st.Entries {
		if e != nil {
			snap.entries = append(snap.entries, *e)
		}
	}
	snap.workers = make([]Worker, 0, len(sp.st.Workers))
	for _, w := range sp.st.Workers {
		if w != nil {
			snap.workers = append(snap.workers, *w)
		}
	}
	snap.threads = make([]Thread, 0, len(sp.st.Threads))
	for _, th := range sp.st.Threads {
		if th != nil {
			snap.threads = append(snap.threads, *th)
		}
	}
	return snap
}

// candidateDocIDs lists every doc id derivable from the working set; it seeds
// the in-memory hash cache from SQLite after a restart.
func (snap searchStateSnapshot) candidateDocIDs() []string {
	seen := make(map[string]bool, len(snap.entries)+len(snap.workers)+len(snap.threads))
	ids := make([]string, 0, len(seen))
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	for i := range snap.entries {
		e := &snap.entries[i]
		add("entry:" + e.ID)
		if isTopicAggEntry(e) {
			add(topicDocID(e.Topic))
		}
	}
	for i := range snap.workers {
		w := &snap.workers[i]
		add("worker:" + w.Name)
		if isTopicAggWorker(w) {
			add(topicDocID(w.Topic))
		}
	}
	for i := range snap.threads {
		add("topic:thread:" + snap.threads[i].ID)
	}
	return ids
}

func topicDocID(topic string) string {
	if key := strings.ToLower(cleanTopic(topic)); key != "" {
		return "topic:" + key
	}
	return ""
}

// loadSearchDocHashes reads indexed content hashes for the given doc ids. It
// runs outside sp.mu; a non-nil error means the caller must not mark the cache
// initialized, so the next search retries instead of rebuilding from scratch.
func loadSearchDocHashes(db *sql.DB, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	for start := 0; start < len(ids); start += 400 {
		end := start + 400
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		q := `SELECT doc_id,hash FROM search_docs WHERE doc_id IN (?` + strings.Repeat(",?", len(chunk)-1) + `)`
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := db.Query(q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, hash string
			if err := rows.Scan(&id, &hash); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = hash
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// syncPendingSearchDocs indexes in-memory entries/workers/topics whose content
// differs from what search_docs already holds. It snapshots the working set
// under sp.mu, then does every DB read/write unlocked, so a slow query or a
// concurrent mutation can never deadlock or race the indexer.
func (sp *Super) syncPendingSearchDocs() {
	if sp == nil || sp.db == nil {
		return
	}
	sp.searchSyncMu.Lock()
	defer sp.searchSyncMu.Unlock()

	sp.mu.Lock()
	if sp.st == nil {
		sp.mu.Unlock()
		return
	}
	if sp.searchHashesInit && !sp.dirty && sp.searchSyncedClean &&
		sp.searchSyncedGen == sp.dirtyGen && sp.searchSyncedRev == sp.st.ChatRevision {
		sp.mu.Unlock()
		return
	}
	curGen := sp.dirtyGen
	curRev := sp.st.ChatRevision
	curDirty := sp.dirty
	if sp.saved == nil {
		sp.saved = newFlushCache()
	}
	if sp.saved.search == nil {
		sp.saved.search = map[string]string{}
	}
	snap := snapshotSearchStateLocked(sp)
	ids := snap.candidateDocIDs()
	existing := make(map[string]string, len(ids))
	for _, id := range ids {
		if h := sp.saved.search[id]; h != "" {
			existing[id] = h
		}
	}
	needHashes := !sp.searchHashesInit
	sp.mu.Unlock()

	if needHashes {
		loaded, err := loadSearchDocHashes(sp.db, ids)
		sp.mu.Lock()
		if err == nil {
			for id, h := range loaded {
				sp.saved.search[id] = h
				existing[id] = h
			}
			sp.searchHashesInit = true
		}
		sp.mu.Unlock()
	}

	docs := make([]searchDoc, 0, len(snap.entries)+len(snap.workers)+len(snap.threads))
	seen := make(map[string]bool, cap(docs))
	add := func(d searchDoc) {
		if d.DocID == "" || seen[d.DocID] || existing[d.DocID] == d.Hash {
			return
		}
		seen[d.DocID] = true
		docs = append(docs, d)
	}
	// When the state is clean, documents already present in the index cannot
	// have changed (mutating paths set dirty or index themselves), so skip the
	// expensive clean-text/hash work and only pick up brand-new doc IDs.
	var stale []string
	for i := range snap.entries {
		e := &snap.entries[i]
		if e.ID == "" {
			continue
		}
		docID := "entry:" + e.ID
		if !searchEntryIndexable(e) {
			if existing[docID] != "" {
				stale = append(stale, docID)
				for _, fd := range searchDocsForEntryFiles(e) {
					stale = append(stale, fd.DocID)
				}
			}
			continue
		}
		if !snap.dirty && existing[docID] != "" {
			continue
		}
		add(searchDocForEntry(e, snap.pinned))
		// Unflushed files must be searchable in scope=file before the next flush.
		for _, fd := range searchDocsForEntryFiles(e) {
			add(fd)
		}
	}
	for i := range snap.workers {
		w := &snap.workers[i]
		if w.Name == "" || (!snap.dirty && existing["worker:"+w.Name] != "") {
			continue
		}
		add(searchDocForWorker(w))
	}
	for i := range snap.threads {
		th := &snap.threads[i]
		if th.ID == "" || (!snap.dirty && existing["topic:thread:"+th.ID] != "") {
			continue
		}
		add(searchDocForThread(th))
	}
	aggs := map[string]*topicAgg{}
	for i := range snap.entries {
		e := &snap.entries[i]
		if isTopicAggEntry(e) {
			addTopicAgg(aggs, e.Topic, e.At, e.Thread, e.ID)
		}
	}
	for i := range snap.workers {
		w := &snap.workers[i]
		if isTopicAggWorker(w) {
			addTopicAgg(aggs, w.Topic, w.CreatedAt, w.Thread, w.Name)
		}
	}
	needed := make(map[string]*topicAgg, len(aggs))
	for key, a := range aggs {
		if !snap.dirty && existing["topic:"+key] != "" {
			continue
		}
		needed[key] = a
	}
	for _, d := range topicDocsFromAggs(needed) {
		add(d)
	}

	if len(docs) == 0 && len(stale) == 0 {
		if !curDirty {
			sp.mu.Lock()
			if sp.searchHashesInit && !sp.dirty && sp.st != nil &&
				sp.dirtyGen == curGen && sp.st.ChatRevision == curRev {
				sp.searchSyncedGen = curGen
				sp.searchSyncedRev = curRev
				sp.searchSyncedClean = true
			}
			sp.mu.Unlock()
		}
		return
	}
	var deleted []string
	for _, id := range stale {
		if err := deleteSearchDoc(sp.db, id); err != nil {
			log.Printf("search: prune stale doc %s: %v", id, err)
			continue
		}
		deleted = append(deleted, id)
	}
	indexed := false
	if len(docs) > 0 {
		if err := indexSearchDocs(sp.db, docs); err != nil {
			log.Printf("search: pending index: %v", err)
		} else {
			indexed = true
		}
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.saved == nil || sp.saved.search == nil {
		return
	}
	for _, id := range deleted {
		delete(sp.saved.search, id)
	}
	if indexed {
		for _, d := range docs {
			sp.saved.search[d.DocID] = d.Hash
		}
	}
	if !curDirty && sp.searchHashesInit && !sp.dirty && sp.st != nil &&
		sp.dirtyGen == curGen && sp.st.ChatRevision == curRev &&
		len(deleted) == len(stale) && (len(docs) == 0 || indexed) {
		sp.searchSyncedGen = curGen
		sp.searchSyncedRev = curRev
		sp.searchSyncedClean = true
	}
}

// refreshEntrySearchDoc re-indexes one entry outside sp.mu after its boost
// inputs (pin state) changed without touching the entry JSON.
func (sp *Super) refreshEntrySearchDoc(id string) {
	if sp == nil || sp.db == nil || id == "" {
		return
	}
	sp.searchSyncMu.Lock()
	defer sp.searchSyncMu.Unlock()
	sp.mu.Lock()
	var cp *Entry
	if e := sp.entryByIDCachedLocked(id); e != nil {
		v := *e
		cp = &v
	}
	pinned := sp.pinnedSetLocked()
	sp.mu.Unlock()
	if cp == nil || !searchEntryIndexable(cp) {
		return
	}
	doc := searchDocForEntry(cp, pinned)
	if doc.DocID == "" {
		return
	}
	if err := indexSearchDocs(sp.db, []searchDoc{doc}); err != nil {
		log.Printf("search: refresh %s: %v", id, err)
		return
	}
	sp.mu.Lock()
	if sp.saved != nil && sp.saved.search != nil {
		sp.saved.search[doc.DocID] = doc.Hash
	}
	sp.mu.Unlock()
}

// ---------------------------------------------------------------- memory docs

// searchDreamPaths lists every dream journal (no 30-entry cap) for indexing.
func (sp *Super) searchDreamPaths() []string {
	m, _ := filepath.Glob(filepath.Join(sp.routerDir(), "dreams", "*.md"))
	return m
}

func memoryDocFor(text, rel, routePath, kind string, size int64, mtime time.Time) searchDoc {
	title := memTitleFromText(text)
	if title == "" {
		title = filepath.Base(rel)
	}
	if kind == searchKindDream {
		base := strings.TrimSuffix(filepath.Base(rel), ".md")
		title = formatDreamStampGo(base) + " " + title
	}
	boost := 0.2
	if kind == searchKindDream {
		boost = 0.05
	} else if strings.HasPrefix(rel, "memory/tasks/done/") {
		boost = -0.25
	}
	route, _ := json.Marshal(map[string]any{
		"scope": "memory",
		"kind":  kind,
		"rel":   rel,
		"path":  routePath,
	})
	// Keep the relative subpath searchable but drop the fixed "memory/",
	// "dreams/" prefixes and ".md" suffix; otherwise q=memory or q=md matches
	// every file in the corpus.
	meta := strings.TrimSuffix(rel, ".md")
	meta = strings.TrimPrefix(meta, "memory/")
	meta = strings.TrimPrefix(meta, "dreams/")
	return searchDoc{
		DocID:     kind + ":" + rel,
		Kind:      kind,
		Title:     title,
		Body:      text,
		Meta:      meta,
		RouteJSON: string(route),
		TS:        mtime.UnixMilli(),
		Boost:     boost,
	}.withHash()
}

// syncMemorySearchDocs reconciles memory/ and dreams/ on disk with the index,
// reading only files whose (size, mtime_ns) watermark changed and serving
// queries from the indexed bodies afterwards.
func (sp *Super) syncMemorySearchDocs() {
	if sp == nil || sp.db == nil {
		return
	}
	sp.searchSyncMu.Lock()
	defer sp.searchSyncMu.Unlock()

	type scanFile struct {
		rel, kind, routePath string
		size                 int64
		mtime                time.Time
	}
	var files []scanFile
	addWalk := func(root, prefix, kind string) {
		if root == "" {
			return
		}
		filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
				return nil
			}
			relRaw, rerr := filepath.Rel(root, p)
			if rerr != nil {
				return nil
			}
			fi, serr := d.Info()
			if serr != nil {
				return nil
			}
			rel := prefix + filepath.ToSlash(relRaw)
			routePath := filepath.ToSlash(relRaw)
			if kind == searchKindDream {
				routePath = rel
			}
			files = append(files, scanFile{rel: rel, kind: kind, routePath: routePath, size: fi.Size(), mtime: fi.ModTime()})
			return nil
		})
	}
	addWalk(sp.memDir(), "memory/", searchKindMemory)
	for _, name := range []string{"memory.md", "memory-archive.md"} {
		p := filepath.Join(sp.routerDir(), name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			files = append(files, scanFile{rel: name, kind: searchKindMemory, routePath: name, size: fi.Size(), mtime: fi.ModTime()})
		}
	}
	// Dreams live directly under router/dreams; walk them all (no 30 cap).
	for _, p := range sp.searchDreamPaths() {
		fi, err := os.Stat(p)
		if err != nil || fi.IsDir() {
			continue
		}
		name := filepath.Base(p)
		files = append(files, scanFile{rel: "dreams/" + name, kind: searchKindDream, routePath: "dreams/" + name, size: fi.Size(), mtime: fi.ModTime()})
	}

	known := sp.searchFileCache
	if !sp.searchFileCacheInit || known == nil {
		known = map[string]searchFileWatermark{}
		rows, err := sp.db.Query(`SELECT rel,size,mtime_ns,hash,doc_id FROM search_files`)
		if err == nil {
			for rows.Next() {
				var w searchFileWatermark
				if rows.Scan(&w.rel, &w.size, &w.mtimeNS, &w.hash, &w.docID) == nil {
					known[w.rel] = w
				}
			}
			rows.Close()
			sp.searchFileCache = known
			sp.searchFileCacheInit = true
		}
	}

	var docs []searchDoc
	var updatedWatermarks []searchFileWatermark
	seen := map[string]bool{}
	for _, f := range files {
		if seen[f.rel] {
			continue
		}
		seen[f.rel] = true
		docID := f.kind + ":" + f.rel
		if w, ok := known[f.rel]; ok && w.size == f.size && w.mtimeNS == f.mtime.UnixNano() && w.docID == docID {
			continue
		}
		// rel is relative to routerDir: memory/... , dreams/... , or legacy memory.md.
		b, rerr := os.ReadFile(filepath.Join(sp.routerDir(), filepath.FromSlash(f.rel)))
		if rerr != nil {
			continue
		}
		text := string(b)
		d := memoryDocFor(text, f.rel, f.routePath, f.kind, f.size, f.mtime)
		docs = append(docs, d)
		h := sha256.Sum256(b)
		updatedWatermarks = append(updatedWatermarks, searchFileWatermark{
			rel: f.rel, size: f.size, mtimeNS: f.mtime.UnixNano(), hash: hex.EncodeToString(h[:])[:32], docID: d.DocID,
		})
	}

	var stale []searchFileWatermark
	for rel, w := range known {
		if seen[rel] {
			continue
		}
		if strings.HasPrefix(rel, "memory/") || strings.HasPrefix(rel, "dreams/") || rel == "memory.md" || rel == "memory-archive.md" {
			stale = append(stale, w)
		}
	}
	if len(docs) == 0 && len(stale) == 0 && len(updatedWatermarks) == 0 {
		return
	}
	tx, err := beginWriteTx(sp.db)
	if err != nil {
		log.Printf("search: memory sync begin: %v", err)
		return
	}
	defer tx.Rollback()
	for _, d := range docs {
		if err := upsertSearchDoc(tx, d); err != nil {
			log.Printf("search: memory index: %v", err)
			return
		}
	}
	for _, w := range updatedWatermarks {
		if _, err := tx.Exec(`INSERT INTO search_files(rel,size,mtime_ns,hash,doc_id) VALUES(?,?,?,?,?)
			ON CONFLICT(rel) DO UPDATE SET size=excluded.size, mtime_ns=excluded.mtime_ns, hash=excluded.hash, doc_id=excluded.doc_id`,
			w.rel, w.size, w.mtimeNS, w.hash, w.docID); err != nil {
			log.Printf("search: watermark: %v", err)
			return
		}
	}
	for _, w := range stale {
		if err := deleteSearchDoc(tx, w.docID); err != nil {
			log.Printf("search: stale memory doc: %v", err)
			return
		}
		if _, err := tx.Exec(`DELETE FROM search_files WHERE rel=?`, w.rel); err != nil {
			return
		}
	}
	if err := tx.Commit(); err != nil {
		log.Printf("search: memory sync commit: %v", err)
		return
	}
	if sp.searchFileCacheInit && sp.searchFileCache != nil {
		for _, w := range updatedWatermarks {
			sp.searchFileCache[w.rel] = w
		}
		for _, w := range stale {
			delete(sp.searchFileCache, w.rel)
		}
	}
}

type searchFileWatermark struct {
	rel     string
	size    int64
	mtimeNS int64
	hash    string
	docID   string
}

// ---------------------------------------------------------------- backfill

const (
	searchBackfillPrevMarker = "search_index_v2"
	searchBackfillMarker     = "search_index_v3"
)

func (sp *Super) startSearchBackfill() {
	if sp == nil || sp.db == nil {
		return
	}
	sp.searchBackfillOnce.Do(func() {
		done := make(chan struct{})
		sp.searchBackfillDone = done
		var marker string
		if err := sp.db.QueryRow(`SELECT v FROM kv WHERE k=?`, searchBackfillMarker).Scan(&marker); err == nil && marker == "done" {
			close(done)
			return
		}
		// Fresh databases have nothing to backfill: mark them synchronously so
		// tests and first runs do not spawn a competing background writer.
		var pending int
		if err := sp.db.QueryRow(`SELECT (SELECT COUNT(*) FROM entries) + (SELECT COUNT(*) FROM workers) + (SELECT COUNT(*) FROM threads)`).Scan(&pending); err == nil && pending == 0 {
			sp.syncMemorySearchDocs()
			_, _ = sp.db.Exec(`INSERT INTO kv(k,v) VALUES(?, 'done') ON CONFLICT(k) DO UPDATE SET v=excluded.v`, searchBackfillMarker)
			close(done)
			return
		}
		go func() {
			defer close(done)
			sp.runSearchBackfill()
		}()
	})
}

// waitForSearchBackfill gives the first search after an upgrade a bounded
// chance to see the full history without ever blocking startup itself.
func (sp *Super) waitForSearchBackfill() {
	ch := sp.searchBackfillDone
	if ch == nil {
		return
	}
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
	}
}

var errSearchBackfillStopped = errors.New("search backfill stopped")

// searchStopNotify returns the shutdown channel (nil when unset, which makes
// the select block forever — the right behaviour for tests and ad-hoc Supers).
func (sp *Super) searchStopNotify() <-chan struct{} {
	if sp == nil {
		return nil
	}
	return sp.searchStop
}

func (sp *Super) searchStopped() bool {
	ch := sp.searchStopNotify()
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// stopSearchBackfill closes the shutdown signal exactly once; Run calls it on
// context cancellation so a half-built index never marks itself complete.
func (sp *Super) stopSearchBackfill() {
	if sp == nil {
		return
	}
	sp.searchStopOnce.Do(func() {
		if sp.searchStop != nil {
			close(sp.searchStop)
		}
	})
}

// searchBackfillStep retries a transient backfill stage with bounded backoff and
// aborts as soon as the server shuts down.
func (sp *Super) searchBackfillStep(name string, fn func() error) bool {
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		if sp.searchStopped() {
			return false
		}
		if attempt > 0 {
			delay := time.Duration(1<<uint(attempt-1)) * 150 * time.Millisecond
			select {
			case <-sp.searchStopNotify():
				return false
			case <-time.After(delay):
			}
		}
		err := fn()
		if err == nil {
			return true
		}
		if errors.Is(err, errSearchBackfillStopped) {
			return false
		}
		lastErr = err
		log.Printf("search: backfill %s attempt %d: %v", name, attempt+1, err)
	}
	log.Printf("search: backfill %s failed after retries: %v", name, lastErr)
	return false
}

func (sp *Super) runSearchBackfill() {
	var marker string
	_ = sp.db.QueryRow(`SELECT v FROM kv WHERE k=?`, searchBackfillMarker).Scan(&marker)
	if marker == "done" {
		return
	}
	var prevMarker string
	_ = sp.db.QueryRow(`SELECT v FROM kv WHERE k=?`, searchBackfillPrevMarker).Scan(&prevMarker)
	if prevMarker == "done" {
		log.Printf("search: starting lightweight topic-only index upgrade")
		var aggs map[string]*topicAgg
		if !sp.searchBackfillStep("topics/collect", func() error {
			collected, err := sp.collectTopicAggsFromDB()
			if err != nil {
				return err
			}
			aggs = collected
			return nil
		}) {
			return
		}
		if !sp.searchBackfillStep("topics", func() error { return sp.backfillTopicDocs(aggs) }) {
			return
		}
	} else {
		log.Printf("search: starting background index backfill")
		sp.mu.Lock()
		pinned := sp.pinnedSetLocked()
		sp.mu.Unlock()
		aggs := map[string]*topicAgg{}
		if !sp.searchBackfillStep("entries", func() error { return sp.backfillEntries(aggs, pinned) }) {
			return
		}
		if !sp.searchBackfillStep("workers/topics", func() error { return sp.backfillWorkersAndTopics(aggs) }) {
			return
		}
		if !sp.searchBackfillStep("topics", func() error { return sp.backfillTopicDocs(aggs) }) {
			return
		}
		sp.syncMemorySearchDocs()
	}
	if sp.searchStopped() {
		return
	}
	_, err := sp.db.Exec(`INSERT INTO kv(k,v) VALUES(?, 'done') ON CONFLICT(k) DO UPDATE SET v=excluded.v`, searchBackfillMarker)
	if err != nil {
		log.Printf("search: backfill marker: %v", err)
		return
	}
	_, _ = walCheckpointBounded(context.Background(), sp.db, "TRUNCATE", walCheckpointMaxWait)
	log.Printf("search: background index backfill complete")
}

// collectTopicAggsFromDB aggregates valid main-thread topic metadata directly
// from SQLite indexes and lightweight columns without full JSON unmarshaling.
// Used by the v2->v3 topic-only upgrade path so existing entry/file/worker/
// thread/memory FTS docs are never rewritten.
func (sp *Super) collectTopicAggsFromDB() (map[string]*topicAgg, error) {
	if sp.searchStopped() {
		return nil, errSearchBackfillStopped
	}
	aggs := map[string]*topicAgg{}
	scanEntries := func(query string, args ...any) error {
		rows, err := sp.db.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if sp.searchStopped() {
				return errSearchBackfillStopped
			}
			var id, topic, thread, rawAt string
			var sec int64
			if err := rows.Scan(&id, &topic, &thread, &sec, &rawAt); err != nil {
				return err
			}
			if id == "" || !isTopicAggThread(thread) {
				continue
			}
			at, perr := time.Parse(time.RFC3339Nano, rawAt)
			if perr != nil && sec != 0 {
				at = time.Unix(sec, 0).UTC()
			}
			addTopicAgg(aggs, topic, at, thread, id)
		}
		return rows.Err()
	}
	if err := scanEntries(`SELECT id, topic, thread, at, COALESCE(json_extract(data,'$.at'),'')
		FROM entries INDEXED BY entries_topic_at
		WHERE topic IS NOT NULL AND topic > ''
		  AND thread IN ('', ?)
		  AND json_valid(data)
		  AND COALESCE(json_extract(data,'$.thread'),'') IN ('', ?)
		  AND json_extract(data,'$.role') IN ('user','calico')`, mainThread, mainThread); err != nil {
		return nil, err
	}
	if err := scanEntries(`SELECT id, COALESCE(json_extract(data,'$.topic'),''), thread, at, COALESCE(json_extract(data,'$.at'),'')
		FROM entries INDEXED BY entries_topic_null
		WHERE topic IS NULL
		  AND thread IN ('', ?)
		  AND json_valid(data)
		  AND COALESCE(json_extract(data,'$.thread'),'') IN ('', ?)
		  AND COALESCE(json_extract(data,'$.topic'),'') != ''
		  AND json_extract(data,'$.role') IN ('user','calico')`, mainThread, mainThread); err != nil {
		return nil, err
	}
	if sp.searchStopped() {
		return nil, errSearchBackfillStopped
	}
	wrows, err := sp.db.Query(`SELECT name, created_at,
		COALESCE(json_extract(data,'$.topic'),''),
		COALESCE(json_extract(data,'$.thread'),''),
		COALESCE(json_extract(data,'$.created_at'),'')
		FROM workers
		WHERE json_valid(data)
		  AND COALESCE(json_extract(data,'$.topic'),'') != ''
		  AND COALESCE(json_extract(data,'$.thread'),'') IN ('', ?)`, mainThread)
	if err != nil {
		return nil, err
	}
	defer wrows.Close()
	for wrows.Next() {
		if sp.searchStopped() {
			return nil, errSearchBackfillStopped
		}
		var name, topic, thread, rawAt string
		var sec int64
		if err := wrows.Scan(&name, &sec, &topic, &thread, &rawAt); err != nil {
			return nil, err
		}
		if !isTopicAggThread(thread) {
			continue
		}
		at, perr := time.Parse(time.RFC3339Nano, rawAt)
		if perr != nil && sec != 0 {
			at = time.Unix(sec, 0).UTC()
		}
		addTopicAgg(aggs, topic, at, thread, name)
	}
	if err := wrows.Err(); err != nil {
		return nil, err
	}
	return aggs, nil
}

func (sp *Super) backfillEntries(aggs map[string]*topicAgg, pinned map[string]bool) error {
	clear(aggs)
	last := int64(0)
	for {
		if sp.searchStopped() {
			return errSearchBackfillStopped
		}
		rows, err := sp.db.Query(`SELECT rowid,data,source_label,source_url,source_handoff
			FROM entries WHERE rowid > ? ORDER BY rowid ASC LIMIT 500`, last)
		if err != nil {
			return err
		}
		type row struct {
			rowid int64
			data  string
			sl    string
			su    string
			sh    int
		}
		var batch []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.rowid, &r.data, &r.sl, &r.su, &r.sh); err != nil {
				rows.Close()
				return err
			}
			batch = append(batch, r)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		var batchEntries []*Entry
		batchDocIDs := make([]string, 0, len(batch))
		for _, r := range batch {
			last = r.rowid
			e, ok := hydrateEntryRow(r.data, r.sl, r.su, r.sh)
			if !ok {
				continue
			}
			if isTopicAggEntry(e) {
				addTopicAgg(aggs, e.Topic, e.At, e.Thread, e.ID)
			}
			if !searchEntryIndexable(e) {
				continue
			}
			batchEntries = append(batchEntries, e)
			batchDocIDs = append(batchDocIDs, "entry:"+e.ID)
		}
		if len(batchEntries) == 0 {
			continue
		}
		existingHashes, _ := loadSearchDocHashes(sp.db, batchDocIDs)
		var docsToWrite []searchDoc
		for _, e := range batchEntries {
			doc := searchDocForEntry(e, pinned)
			if existingHashes[doc.DocID] != doc.Hash {
				docsToWrite = append(docsToWrite, doc)
			}
			for _, fd := range searchDocsForEntryFiles(e) {
				docsToWrite = append(docsToWrite, fd)
			}
		}
		if len(docsToWrite) == 0 {
			continue
		}
		tx, err := sp.db.Begin()
		if err != nil {
			return err
		}
		for _, d := range docsToWrite {
			if err := upsertSearchDoc(tx, d); err != nil {
				tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		// Low priority: yield so startup and live requests stay responsive.
		time.Sleep(10 * time.Millisecond)
	}
}

func (sp *Super) backfillWorkersAndTopics(aggs map[string]*topicAgg) error {
	rows, err := sp.db.Query(`SELECT label,origin_entry,data FROM workers`)
	if err != nil {
		return err
	}
	var workers []*Worker
	for rows.Next() {
		var label, origin, data string
		if err := rows.Scan(&label, &origin, &data); err != nil {
			rows.Close()
			return err
		}
		w := new(Worker)
		if json.Unmarshal([]byte(data), w) == nil {
			if w.Label == "" && label != "" {
				w.Label = cleanWorkerLabel(label)
			} else if w.Label != "" {
				w.Label = cleanWorkerLabel(w.Label)
			}
			if w.OriginEntry == "" && origin != "" {
				w.OriginEntry = strings.TrimSpace(origin)
			}
			if w.Topic != "" {
				w.Topic = cleanTopic(w.Topic)
			}
			workers = append(workers, w)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	// Read every topic before opening the write transaction: the pool has a
	// single connection, so a query inside the tx would wait forever.
	rows, err = sp.db.Query(`SELECT data FROM threads`)
	if err != nil {
		return err
	}
	var threads []*Thread
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			rows.Close()
			return err
		}
		th := new(Thread)
		if json.Unmarshal([]byte(data), th) == nil {
			threads = append(threads, th)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	docs := make([]searchDoc, 0, len(workers)+len(threads))
	for _, w := range workers {
		if isTopicAggWorker(w) {
			addTopicAgg(aggs, w.Topic, w.CreatedAt, w.Thread, w.Name)
		}
		docs = append(docs, searchDocForWorker(w))
	}
	for _, th := range threads {
		docs = append(docs, searchDocForThread(th))
	}
	// Batch the writes so a large history never holds one giant transaction.
	for start := 0; start < len(docs); start += 200 {
		if sp.searchStopped() {
			return errSearchBackfillStopped
		}
		end := start + 200
		if end > len(docs) {
			end = len(docs)
		}
		if err := indexSearchDocs(sp.db, docs[start:end]); err != nil {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

func topicRouteEqual(a, b string) bool {
	if a == b {
		return true
	}
	var ra, rb struct {
		Scope  string `json:"scope"`
		Topic  string `json:"topic"`
		Entry  string `json:"entry"`
		Thread string `json:"thread"`
	}
	if json.Unmarshal([]byte(a), &ra) != nil || json.Unmarshal([]byte(b), &rb) != nil {
		return false
	}
	return ra == rb
}

// backfillTopicDocs reconciles aggregated topic:* docs with search_docs:
// it holds searchSyncMu (preserving global lock order searchSyncMu -> mu),
// merges live in-memory entries/workers/pinned topics before computing the
// keep set, upserts only changed topic:* docs, deletes stale topic:* docs
// (preserving topic:thread:*), and syncs the in-memory flush cache.
func (sp *Super) backfillTopicDocs(aggs map[string]*topicAgg) error {
	if sp.searchStopped() {
		return errSearchBackfillStopped
	}
	sp.searchSyncMu.Lock()
	defer sp.searchSyncMu.Unlock()

	merged := make(map[string]*topicAgg, len(aggs))
	for key, a := range aggs {
		if a != nil {
			cp := *a
			merged[key] = &cp
		}
	}
	var pinnedTopics []string
	sp.mu.Lock()
	if sp.st != nil {
		snap := snapshotSearchStateLocked(sp)
		pinnedTopics = snap.pinnedTopics
		sp.mu.Unlock()
		for i := range snap.entries {
			e := &snap.entries[i]
			if isTopicAggEntry(e) {
				addTopicAgg(merged, e.Topic, e.At, e.Thread, e.ID)
			}
		}
		for i := range snap.workers {
			w := &snap.workers[i]
			if isTopicAggWorker(w) {
				addTopicAgg(merged, w.Topic, w.CreatedAt, w.Thread, w.Name)
			}
		}
	} else {
		sp.mu.Unlock()
	}

	docs := topicDocsFromAggs(merged)
	keep := make(map[string]bool, len(merged)+len(pinnedTopics))
	docIDs := make([]string, 0, len(docs))
	for key := range merged {
		keep["topic:"+key] = true
	}
	for _, pin := range normalizePinnedTopics(pinnedTopics) {
		if id := topicDocID(pin); id != "" {
			keep[id] = true
		}
	}
	for _, d := range docs {
		docIDs = append(docIDs, d.DocID)
	}

	existingHashes, err := loadSearchDocHashes(sp.db, docIDs)
	if err != nil {
		return err
	}

	rows, err := sp.db.Query(`SELECT doc_id, route_json FROM search_docs WHERE kind=? AND doc_id LIKE 'topic:%' AND doc_id NOT LIKE 'topic:thread:%'`, searchKindTopic)
	if err != nil {
		return err
	}
	existingRoutes := make(map[string]string, len(docs))
	var stale []string
	for rows.Next() {
		var id, routeJSON string
		if err := rows.Scan(&id, &routeJSON); err != nil {
			rows.Close()
			return err
		}
		if keep[id] {
			existingRoutes[id] = routeJSON
		} else {
			stale = append(stale, id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}

	toWrite := make([]searchDoc, 0, len(docs))
	for _, d := range docs {
		if existingHashes[d.DocID] == d.Hash && topicRouteEqual(existingRoutes[d.DocID], d.RouteJSON) {
			continue
		}
		toWrite = append(toWrite, d)
	}

	var upserted []searchDoc
	var deleted []string
	// Runs before searchSyncMu unlocks (LIFO), preserving lock order searchSyncMu -> mu.
	defer func() {
		if len(upserted) == 0 && len(deleted) == 0 {
			return
		}
		sp.mu.Lock()
		if sp.saved != nil {
			if sp.saved.search != nil {
				for _, d := range upserted {
					sp.saved.search[d.DocID] = d.Hash
				}
				for _, id := range deleted {
					delete(sp.saved.search, id)
				}
			}
			sp.saved.topicAggs = nil
		}
		sp.mu.Unlock()
	}()

	for start := 0; start < len(toWrite); start += 500 {
		if sp.searchStopped() {
			return errSearchBackfillStopped
		}
		end := start + 500
		if end > len(toWrite) {
			end = len(toWrite)
		}
		batch := toWrite[start:end]
		if err := indexSearchDocs(sp.db, batch); err != nil {
			return err
		}
		upserted = append(upserted, batch...)
		if end < len(toWrite) {
			time.Sleep(10 * time.Millisecond)
		}
	}
	for start := 0; start < len(stale); start += 200 {
		if sp.searchStopped() {
			return errSearchBackfillStopped
		}
		end := start + 200
		if end > len(stale) {
			end = len(stale)
		}
		tx, err := sp.db.Begin()
		if err != nil {
			return err
		}
		for _, id := range stale[start:end] {
			if err := deleteSearchDoc(tx, id); err != nil {
				tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		deleted = append(deleted, stale[start:end]...)
		if end < len(stale) {
			time.Sleep(5 * time.Millisecond)
		}
	}
	return nil
}

// searchEscapeDebug is kept for tests/logging convenience.
func searchDocKey(kind, id string) string { return fmt.Sprintf("%s:%s", kind, id) }

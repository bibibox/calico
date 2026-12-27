package calico

import (
	"encoding/base64"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"time"
)

// Unified, FTS5-backed search across every durable dimension. Chat results keep
// the legacy newest-first ordering; worker/topic/memory/file (and scope=all)
// rank by BM25 + a mild recency decay + light business boosts.

const (
	searchScopeChat   = "chat"
	searchScopeAll    = "all"
	searchScopeWorker = "worker"
	searchScopeTopic  = "topic"
	searchScopeMemory = "memory"
	searchScopeFile   = "file"

	searchRecencyWeight   = 0.35
	searchRecencyWindowMS = int64(180 * 24 * 60 * 60 * 1000)
)

func normalizeSearchScope(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", searchScopeChat:
		return searchScopeChat
	case searchScopeAll, searchScopeWorker, searchScopeTopic, searchScopeMemory, searchScopeFile:
		return strings.ToLower(strings.TrimSpace(raw))
	}
	return searchScopeChat
}

func normalizeSearchRole(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "user") {
		return "user"
	}
	return ""
}

func encodeSearchCursor(offset int) string {
	if offset <= 0 {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte("o:" + strconv.Itoa(offset)))
}

func decodeSearchCursor(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if b, err := base64.RawURLEncoding.DecodeString(raw); err == nil {
		if s := strings.TrimPrefix(string(b), "o:"); s != string(b) {
			if n, err := strconv.Atoi(s); err == nil && n > 0 {
				return n
			}
		}
	}
	if n, err := strconv.Atoi(raw); err == nil && n > 0 {
		return n
	}
	return 0
}

// searchRankExpr is the shared relevance expression: BM25 (title weighted
// highest) plus a bounded recency term plus the document's business boost. It
// carries one ? placeholder for "now" in milliseconds and is always used as a
// full expression so FTS5's hidden, negative "rank" column cannot shadow it.
func searchRankExpr() string {
	return `(-bm25(search_fts,0.0,0.0,3.0,2.0,1.0) + ` +
		strconv.FormatFloat(searchRecencyWeight, 'f', 2, 64) +
		` * (1.0 - MIN(1.0, MAX(0.0, (? - d.ts) / ` + strconv.FormatInt(searchRecencyWindowMS, 10) + `.0))) + d.boost)`
}

func searchQueryTerms(q string) [][]rune {
	terms := make([][]rune, 0, 4)
	seen := map[string]bool{}
	for _, f := range strings.Fields(q) {
		f = strings.TrimRight(f, "*")
		lr := toLowerRunes(f)
		key := string(lr)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		terms = append(terms, lr)
	}
	return terms
}

// Search is the backward-compatible chat-scope entry point.
func (sp *Super) Search(thread, query string, limit int) SearchResult {
	return sp.SearchScoped(thread, query, limit, searchScopeChat, "")
}

type searchRawRow struct {
	docID     string
	kind      string
	title     string
	body      string
	meta      string
	routeJSON string
	ts        int64
	boost     float64
	rank      float64
}

// SearchScoped runs one FTS5 query over search_docs. scope=chat (or empty) is
// the legacy conversation search; scope=all covers every dimension.
func (sp *Super) SearchScoped(thread, query string, limit int, scope, cursor string) SearchResult {
	return sp.searchScopedLimit(thread, query, limit, scope, cursor, maxSearchLimit)
}

func (sp *Super) searchScopedLimit(thread, query string, limit int, scope, cursor string, capLimit int) SearchResult {
	return sp.searchScopedRoleLimit(thread, query, limit, scope, "", cursor, capLimit)
}

// SearchScopedRole extends SearchScoped with an optional role filter (e.g.
// role=user). When query is empty and role=user, it returns a newest-first
// (n DESC) paginated directory of the user's own messages in the thread.
func (sp *Super) SearchScopedRole(thread, query string, limit int, scope, role, cursor string) SearchResult {
	return sp.searchScopedRoleLimit(thread, query, limit, scope, role, cursor, maxSearchLimit)
}

func (sp *Super) searchScopedRoleLimit(thread, query string, limit int, scope, role, cursor string, capLimit int) SearchResult {
	scope = normalizeSearchScope(scope)
	role = normalizeSearchRole(role)
	if thread = strings.TrimSpace(thread); thread == "" {
		thread = mainThread
	}
	if capLimit <= 0 {
		capLimit = maxSearchLimit
	}
	if limit <= 0 {
		limit = defaultSearchLimit
	} else if limit > capLimit {
		limit = capLimit
	}
	q := strings.TrimSpace(query)
	out := SearchResult{Query: q, Results: []SearchHit{}, Scope: scope}
	if sp == nil || sp.db == nil {
		return out
	}
	if q == "" {
		if role == "user" && (scope == searchScopeChat || scope == searchScopeAll) {
			return sp.searchUserTimeline(thread, limit, cursor)
		}
		return out
	}
	match, groups := buildFTSQuery(q)
	if match == "" {
		return out
	}
	terms := searchQueryTerms(q)
	sp.waitForSearchBackfill()

	if role == "" && (scope == searchScopeAll || scope == searchScopeMemory) {
		sp.syncMemorySearchDocs()
	}
	sp.syncPendingSearchDocs()

	var where []string
	var filterArgs []any
	switch scope {
	case searchScopeChat:
		where = append(where, "d.kind = 'entry'")
		where = append(where, "d.chat_thread = ?")
		filterArgs = append(filterArgs, thread)
		if role != "" {
			where = append(where, "json_extract(d.route_json, '$.role') = ?")
			filterArgs = append(filterArgs, role)
		}
	case searchScopeAll:
		if role != "" {
			where = append(where, "d.kind = 'entry'")
			where = append(where, "d.chat_thread != ''")
			where = append(where, "json_extract(d.route_json, '$.role') = ?")
			filterArgs = append(filterArgs, role)
		} else {
			where = append(where, "(d.kind != 'entry' OR d.chat_thread != '')")
		}
	case searchScopeWorker:
		where = append(where, "d.kind = 'worker'")
	case searchScopeTopic:
		where = append(where, "d.kind = 'topic'")
	case searchScopeMemory:
		where = append(where, "d.kind IN ('memory','dream')")
	case searchScopeFile:
		where = append(where, "d.kind = 'file'")
	}
	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " AND " + strings.Join(where, " AND ")
	}

	offset := decodeSearchCursor(cursor)
	nowMS := time.Now().UnixMilli()

	buildPageQuery := func(matchExpr string, ranked bool, rowLimit, rowOffset int) (string, []any) {
		if !ranked {
			// Single-pass CTE: scans search_fts once for both total count and
			// top-N rowids ordered by d.ts DESC without pulling wide body/meta
			// columns or bm25 computations into the top-N sorter.
			sqlStr := `WITH hits AS MATERIALIZED (
					SELECT search_fts.rowid AS rid, d.ts AS ts
					FROM search_fts JOIN search_docs d NOT INDEXED ON d.id = search_fts.rowid
					WHERE search_fts MATCH ?` + whereSQL + `
				),
				cnt AS (SELECT COUNT(*) AS total FROM hits),
				page AS (SELECT rid, ts FROM hits ORDER BY ts DESC, rid DESC LIMIT ? OFFSET ?)
				SELECT d.doc_id,d.kind,d.title,d.body,d.meta,d.route_json,d.ts,d.boost,0.0 AS rank,cnt.total
				FROM page CROSS JOIN cnt JOIN search_docs d ON d.id = page.rid
				ORDER BY page.ts DESC, page.rid DESC`
			args := make([]any, 0, len(filterArgs)+3)
			args = append(args, matchExpr)
			args = append(args, filterArgs...)
			args = append(args, rowLimit, rowOffset)
			return sqlStr, args
		}
		sqlStr := `WITH hits AS MATERIALIZED (
				SELECT search_fts.rowid AS rid, d.ts AS ts,
					(-bm25(search_fts,0.0,0.0,3.0,2.0,1.0)) AS rank,
					` + searchRankExpr() + ` AS score
				FROM search_fts JOIN search_docs d NOT INDEXED ON d.id = search_fts.rowid
				WHERE search_fts MATCH ?` + whereSQL + `
			),
			cnt AS (SELECT COUNT(*) AS total FROM hits),
			page AS (SELECT rid, ts, rank, score FROM hits ORDER BY score DESC, ts DESC, rid DESC LIMIT ? OFFSET ?)
			SELECT d.doc_id,d.kind,d.title,d.body,d.meta,d.route_json,d.ts,d.boost,page.rank,cnt.total
			FROM page CROSS JOIN cnt JOIN search_docs d ON d.id = page.rid
			ORDER BY page.score DESC, page.ts DESC, page.rid DESC`
		args := make([]any, 0, len(filterArgs)+4)
		args = append(args, nowMS, matchExpr)
		args = append(args, filterArgs...)
		args = append(args, rowLimit, rowOffset)
		return sqlStr, args
	}

	countSQL := `SELECT COUNT(*) FROM search_fts JOIN search_docs d NOT INDEXED ON d.id = search_fts.rowid WHERE search_fts MATCH ?` + whereSQL

	// Chat keeps newest-first unless it fell back to loose bigram recall, where
	// relevance ordering is the only sensible ranking.
	useRank := scope != searchScopeChat
	qSQL, qArgs := buildPageQuery(match, useRank, limit, offset)
	firstRows, count, err := sp.searchRowsWithTotal(qSQL, qArgs)
	if err != nil {
		log.Printf("search: query: %v", err)
		return out
	}
	if len(firstRows) == 0 && offset > 0 {
		count = sp.searchCount(countSQL, append([]any{match}, filterArgs...))
	}
	// Zero strict hits: retry with ANDed bigrams, then the maximally permissive
	// OR tier. Only the OR tier is "loose" and gets relevance ordering.
	if count == 0 {
		for _, fb := range ftsFallbackQueries(groups) {
			if fb.query == "" || fb.query == match {
				continue
			}
			fbRank := scope != searchScopeChat || fb.loose
			fbSQL, fbArgs := buildPageQuery(fb.query, fbRank, limit, offset)
			rows, n, qerr := sp.searchRowsWithTotal(fbSQL, fbArgs)
			if qerr != nil {
				log.Printf("search: query: %v", qerr)
				return out
			}
			if len(rows) == 0 && offset > 0 {
				n = sp.searchCount(countSQL, append([]any{fb.query}, filterArgs...))
			}
			if n > 0 {
				match, count, useRank, firstRows = fb.query, n, fbRank, rows
				break
			}
		}
	}
	if count == 0 {
		return out
	}

	// Only entry hydration needs the in-memory entry window.
	memByID := map[string]*Entry{}
	if scope == searchScopeChat || scope == searchScopeAll {
		memByID = sp.searchMemEntries()
	}
	var hits []SearchHit
	// consumed counts SQL rows fully accounted for; NextCursor starts after
	// exactly the row that produced the last returned hit, so a truncated page
	// never skips hits it did not return.
	consumed := 0
	cur := offset
	// scope=all can drop un-jumpable entry rows during hydration, so it pages
	// like chat instead of returning an empty page with has_more=true.
	paged := scope == searchScopeChat || scope == searchScopeAll
	for round := 0; round < 8; round++ {
		var rows []searchRawRow
		if round == 0 {
			rows = firstRows
		} else {
			pSQL, pArgs := buildPageQuery(match, useRank, limit, cur)
			var qerr error
			rows, _, qerr = sp.searchRowsWithTotal(pSQL, pArgs)
			if qerr != nil {
				log.Printf("search: query: %v", qerr)
				return out
			}
		}
		if len(rows) == 0 {
			break
		}
		batch, srcRows := sp.hydrateSearchRows(rows, scope, thread, role, terms, memByID)
		if len(hits)+len(batch) > limit {
			need := limit - len(hits)
			if need > len(batch) {
				need = len(batch)
			}
			hits = append(hits, batch[:need]...)
			consumed += srcRows[need-1] + 1
			cur += srcRows[need-1] + 1
			break
		}
		hits = append(hits, batch...)
		consumed += len(rows)
		cur += len(rows)
		if len(hits) >= limit || len(rows) < limit || !paged {
			break
		}
	}

	total := count
	if offset == 0 && consumed >= count {
		// Every match was scanned; report the jumpable count so filters that
		// hide un-jumpable main-chat rows do not inflate the total.
		total = len(hits)
	}
	hasMore := offset+consumed < count
	if scope == searchScopeWorker || scope == searchScopeAll {
		sp.addWorkerSearchRouteDetails(hits)
	}
	out.Results = hits
	out.Total = total
	out.HasMore = hasMore
	if hasMore {
		out.NextCursor = encodeSearchCursor(offset + consumed)
	}
	return out
}

func (sp *Super) hasDirtyState() bool {
	sp.mu.Lock()
	dirty := sp.st != nil && sp.dirty
	sp.mu.Unlock()
	return dirty
}

// searchUserTimeline returns a newest-first (n DESC) paginated list of the
// user's own messages in `thread`. It reads limit+1 rows in a single index
// scan (doing at most one refill pass if orphan in-place entries were skipped)
// and only flushes when in-memory state is dirty on the first page.
func (sp *Super) searchUserTimeline(thread string, limit int, cursor string) SearchResult {
	out := SearchResult{Query: "", Results: []SearchHit{}, Scope: searchScopeChat}
	if sp == nil || sp.db == nil {
		return out
	}
	offset := decodeSearchCursor(cursor)
	if offset == 0 && sp.hasDirtyState() {
		sp.flush()
	}
	memByID, memList := sp.searchMemEntriesWithList()
	hits := make([]SearchHit, 0, limit)
	hitEntries := make([]*Entry, 0, limit)
	consumed := 0
	cur := offset
	hasMore := false
	fetchN := limit + 1
	var upperBoundUserN int64
	for round := 0; round < 2; round++ {
		var page []*Entry
		if round == 0 && offset > 0 {
			raw := entryUserTimelinePage(sp.readDB(), thread, fetchN+1, cur-1)
			if len(raw) > 0 {
				upperBoundUserN = idNum(raw[0].ID)
				page = raw[1:]
			}
		} else {
			page = entryUserTimelinePage(sp.readDB(), thread, fetchN, cur)
		}
		if len(page) == 0 {
			break
		}
		for i, e := range page {
			if e == nil || e.Role != "user" {
				continue
			}
			routeBytes, _ := json.Marshal(map[string]any{
				"scope":  "chat",
				"thread": e.Thread,
				"role":   e.Role,
				"n":      idNum(e.ID),
			})
			hit, ok := sp.hydrateEntrySearchHit(e, searchScopeChat, thread, nil, string(routeBytes), 0, memByID)
			if !ok {
				continue
			}
			if len(hits) >= limit {
				hasMore = true
				break
			}
			hits = append(hits, hit)
			hitEntries = append(hitEntries, e)
			consumed = (cur - offset) + i + 1
		}
		if hasMore {
			break
		}
		cur += len(page)
		if len(page) < fetchN {
			break
		}
		if round == 1 && len(hits) >= limit {
			hasMore = true
		}
	}
	sp.attachUserTimelineReplySnippets(thread, hits, hitEntries, upperBoundUserN, memList)
	out.Results = hits
	out.Total = len(hits)
	out.HasMore = hasMore
	if hasMore {
		out.NextCursor = encodeSearchCursor(offset + consumed)
	}
	return out
}

func isValidTimelineReplyCandidate(c *Entry, thread string) bool {
	if !isCalicoChatReplyEntry(c) || c.Tone == "quota-switch" {
		return false
	}
	return entryInThread(c, thread)
}

func (sp *Super) attachUserTimelineReplySnippets(thread string, hits []SearchHit, hitEntries []*Entry, upperBoundUserN int64, memList []*Entry) {
	if len(hits) == 0 || len(hits) != len(hitEntries) {
		return
	}
	var minHitN int64
	for _, e := range hitEntries {
		if n := idNum(e.ID); n > 0 && (minHitN == 0 || n < minHitN) {
			minHitN = n
		}
	}
	if minHitN <= 0 {
		return
	}
	var beforeN int64
	if upperBoundUserN > 0 {
		beforeN = upperBoundUserN + 64
	}
	scanLimit := len(hits) * 16
	if scanLimit < 256 {
		scanLimit = 256
	}
	if scanLimit > 1000 {
		scanLimit = 1000
	}
	dbReplies := entryCalicoRange(sp.readDB(), thread, minHitN, beforeN, scanLimit)

	// Merge SQLite results with in-memory entries (covers unflushed tails and
	// preserves chronological n ASC order without duplicate rows).
	byID := make(map[string]*Entry, len(dbReplies)+32)
	var candidates []*Entry
	for _, c := range dbReplies {
		if c == nil || c.ID == "" || !isValidTimelineReplyCandidate(c, thread) {
			continue
		}
		if _, dup := byID[c.ID]; dup {
			continue
		}
		byID[c.ID] = c
		candidates = append(candidates, c)
	}
	for _, c := range memList {
		if c == nil || c.ID == "" || !isValidTimelineReplyCandidate(c, thread) {
			continue
		}
		cn := idNum(c.ID)
		if cn <= minHitN {
			continue
		}
		if beforeN > 0 && cn >= beforeN {
			continue
		}
		if _, dup := byID[c.ID]; dup {
			continue
		}
		byID[c.ID] = c
		candidates = append(candidates, c)
	}
	if len(candidates) == 0 {
		return
	}
	// Ensure chronological n ASC order after merging in-memory tail.
	for i := 1; i < len(candidates); i++ {
		if idNum(candidates[i].ID) < idNum(candidates[i-1].ID) {
			for j := i; j > 0 && idNum(candidates[j].ID) < idNum(candidates[j-1].ID); j-- {
				candidates[j], candidates[j-1] = candidates[j-1], candidates[j]
			}
		}
	}

	type candInfo struct {
		entry      *Entry
		n          int64
		snippet    string
		reEntry    string
		turnOrigin string
		topic      string
		seqBlocked bool
	}
	directRe := make(map[string]candInfo)
	directOrigin := make(map[string]candInfo)
	valid := make([]candInfo, 0, len(candidates))
	for _, c := range candidates {
		snip := cleanSearchReplySnippet(c)
		if snip == "" {
			continue
		}
		reEntry := ""
		seqBlocked := strings.TrimSpace(c.Ref) != ""
		if c.Re != nil {
			reEntry = strings.TrimSpace(c.Re.Entry)
			if reEntry != "" || strings.TrimSpace(c.Re.Worker) != "" || strings.TrimSpace(c.Re.Who) == "定时" {
				seqBlocked = true
			}
		}
		origin := strings.TrimSpace(c.TurnOrigin)
		if origin != "" {
			seqBlocked = true
		}
		ci := candInfo{
			entry:      c,
			n:          idNum(c.ID),
			snippet:    snip,
			reEntry:    reEntry,
			turnOrigin: origin,
			topic:      strings.TrimSpace(c.Topic),
			seqBlocked: seqBlocked,
		}
		valid = append(valid, ci)
		if reEntry != "" {
			// Chronological order -> overwriting keeps the latest direct reply.
			directRe[reEntry] = ci
		} else if origin != "" {
			directOrigin[origin] = ci
		}
	}
	if len(valid) == 0 {
		return
	}

	// hits is ordered newest-first (n DESC). Track the nearest newer user entry
	// for sequential fallback bounds: non-in-place user messages bound normal
	// prompts, while any newer user message bounds an in-place prompt.
	nextMainUserN := upperBoundUserN
	nextAnyUserN := upperBoundUserN
	for i := 0; i < len(hits); i++ {
		u := hitEntries[i]
		uN := idNum(u.ID)
		uTopic := strings.TrimSpace(hits[i].Topic)
		if uTopic == "" {
			uTopic = strings.TrimSpace(u.Topic)
		}
		var chosen, chosenTopic string
		if ci, ok := directRe[u.ID]; ok && ci.n > uN && (u.At.IsZero() || ci.entry.At.IsZero() || !ci.entry.At.Before(u.At)) {
			chosen, chosenTopic = ci.snippet, ci.topic
		} else if ci, ok := directOrigin[u.ID]; ok && ci.n > uN && (u.At.IsZero() || ci.entry.At.IsZero() || !ci.entry.At.Before(u.At)) {
			chosen, chosenTopic = ci.snippet, ci.topic
		} else if !u.SilentAck {
			boundN := nextMainUserN
			if u.InPlace {
				boundN = nextAnyUserN
			}
			for _, ci := range valid {
				if ci.n <= uN {
					continue
				}
				if boundN > 0 && ci.n >= boundN {
					break
				}
				if ci.seqBlocked {
					continue
				}
				if !u.At.IsZero() && !ci.entry.At.IsZero() && ci.entry.At.Before(u.At) {
					continue
				}
				if uTopic != "" && ci.topic != "" && !strings.EqualFold(uTopic, ci.topic) {
					continue
				}
				chosen, chosenTopic = ci.snippet, ci.topic
				break
			}
		}
		if chosen != "" {
			hits[i].ReplySnippet = chosen
			if hits[i].Topic == "" && chosenTopic != "" {
				hits[i].Topic = chosenTopic
				if hits[i].Title == "" {
					hits[i].Title = chosenTopic
				}
			}
		}
		if uN > 0 {
			nextAnyUserN = uN
			if !u.InPlace {
				nextMainUserN = uN
			}
		}
	}
}

// Add routing details from the current worker so existing FTS rows can be
// opened and deduplicated by session without a search index rebuild. A session
// is one agent's, so the route names it (agent_kind: kind is the hit's own).
func (sp *Super) addWorkerSearchRouteDetails(hits []SearchHit) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return
	}
	for i := range hits {
		h := &hits[i]
		if h.Kind != searchKindWorker {
			continue
		}
		w := sp.st.Workers[h.ID]
		if w == nil {
			continue
		}
		var route map[string]any
		if json.Unmarshal(h.Route, &route) != nil || route == nil {
			continue
		}
		route["status"] = w.Status
		route["ended"] = isEndedWorkerView(w)
		if w.Stopped {
			route["stopped"] = true
		}
		if isWorkerAborted(w) {
			route["aborted"] = true
		}
		route["session"] = w.Session
		route["agent_kind"] = w.Kind
		route["machine"] = workerMachineID(w)
		route["created_at"] = w.CreatedAt
		if !w.EndedAt.IsZero() {
			route["ended_at"] = w.EndedAt
		}
		h.Route, _ = json.Marshal(route)
	}
}

func (sp *Super) searchCount(query string, args []any) int {
	var n int
	if err := sp.readDB().QueryRow(query, args...).Scan(&n); err != nil {
		log.Printf("search: count: %v", err)
		return 0
	}
	return n
}

func (sp *Super) searchRowsWithTotal(query string, args []any) ([]searchRawRow, int, error) {
	rows, err := sp.readDB().Query(query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []searchRawRow
	total := 0
	for rows.Next() {
		var r searchRawRow
		if err := rows.Scan(&r.docID, &r.kind, &r.title, &r.body, &r.meta, &r.routeJSON, &r.ts, &r.boost, &r.rank, &total); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

func (sp *Super) searchMemEntries() map[string]*Entry {
	byID, _ := sp.searchMemEntriesWithList()
	return byID
}

func (sp *Super) searchMemEntriesWithList() (map[string]*Entry, []*Entry) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil {
		return map[string]*Entry{}, nil
	}
	out := make(map[string]*Entry, len(sp.st.Entries))
	list := make([]*Entry, 0, len(sp.st.Entries))
	for _, e := range sp.st.Entries {
		if e == nil || e.ID == "" {
			continue
		}
		cp := *e
		out[e.ID] = &cp
		list = append(list, &cp)
	}
	return out, list
}

// searchLoadEntry finds an entry in the in-memory window first, then SQLite.
func (sp *Super) searchLoadEntry(id string, mem map[string]*Entry) *Entry {
	if e := mem[id]; e != nil {
		return e
	}
	return loadEntryByID(sp.readDB(), id)
}

// reportReplyWindow is how many rows after a report its reply is looked for.
const reportReplyWindow = 100

// visibleReplyTo finds the first visible chat:main row that answers hidden, an
// event such as a worker's report, or quotes it; a Calico reply comes before
// any other.
func (sp *Super) visibleReplyTo(hidden *Entry, mem map[string]*Entry) *Entry {
	var best *Entry
	consider := func(e *Entry) {
		if e == nil || e.Re == nil || e.Re.Entry != hidden.ID && e.Re.Report != hidden.ID || !entryInThread(e, mainThread) || hiddenOnMainTimeline(e) {
			return
		}
		if best == nil || e.Role == "calico" && best.Role != "calico" ||
			(e.Role == "calico") == (best.Role == "calico") && compareEntryID(e.ID, best.ID) < 0 {
			best = e
		}
	}
	for _, e := range mem {
		consider(e)
	}
	rdb := sp.readDB()
	if rdb == nil {
		return best
	}
	_ = loadEntryRowsWithN(rdb, `SELECT `+entryHistoryCols+` FROM entries INDEXED BY entries_reply_target
		WHERE json_valid(data) AND json_extract(data,'$.re.entry') IS NOT NULL
		AND json_extract(data,'$.re.entry') != '' AND json_extract(data,'$.re.entry') = ?`, consider, hidden.ID)
	if best == nil && entryKind(hidden) == entryKindWorkerReport {
		after, _ := entryHistoryAfter(rdb, mainThread, idNum(hidden.ID), reportReplyWindow)
		for _, e := range after {
			consider(e)
		}
	}
	return best
}

// searchResolveTarget mirrors resolveSearchTarget but can walk parents that
// only exist in SQLite (history trimmed from memory).
func (sp *Super) searchResolveTarget(e *Entry, thread string, mem map[string]*Entry) (*Entry, bool) {
	if e == nil || e.ID == "" {
		return nil, false
	}
	if thread != mainThread {
		return e, true
	}
	if !hiddenOnMainTimeline(e) {
		return e, true
	}
	if e.Role == "event" {
		reply := sp.visibleReplyTo(e, mem)
		return reply, reply != nil
	}
	if e.Role != "user" || !e.InPlace || e.Re == nil || e.Re.Entry == "" {
		return nil, false
	}
	seen := map[string]bool{e.ID: true}
	cur := e.Re.Entry
	for cur != "" && !seen[cur] {
		seen[cur] = true
		parent := sp.searchLoadEntry(cur, mem)
		if parent == nil || !entryInThread(parent, thread) {
			return nil, false
		}
		if !hiddenOnMainTimeline(parent) {
			return parent, true
		}
		if parent.Role == "user" && parent.InPlace && parent.Re != nil && parent.Re.Entry != "" {
			cur = parent.Re.Entry
			continue
		}
		return nil, false
	}
	return nil, false
}

func entrySearchSnippet(e *Entry, terms [][]rune) string {
	clean := cleanSearchText(e, false)
	if len(terms) > 0 {
		if snip, ok := matchTermsSnippet(clean, terms); ok {
			return snip
		}
		full := cleanSearchText(e, true)
		if full != clean {
			if snip, ok := matchTermsSnippet(full, terms); ok {
				return snip
			}
		}
	}
	return clip(oneLine(clean), searchSnippetRunes)
}

func entrySelfMatches(e *Entry, terms [][]rune) bool {
	candidates := []string{cleanSearchText(e, false), cleanSearchText(e, true), e.Topic}
	if e.Pick != nil {
		candidates = append(candidates, e.Pick.Text)
	}
	if len(e.Files) > 0 {
		candidates = append(candidates, strings.Join(e.Files, " "))
	}
	for _, s := range candidates {
		if s == "" {
			continue
		}
		if _, ok := matchTermsSnippet(s, terms); ok {
			return true
		}
		if termsBigramMatch(s, terms) {
			return true
		}
	}
	return false
}

// cjkRuns returns the contiguous CJK runs of a term.
func cjkRuns(rs []rune) [][]rune {
	var out [][]rune
	for i := 0; i < len(rs); {
		if !isCJKRune(rs[i]) {
			i++
			continue
		}
		j := i
		for j < len(rs) && isCJKRune(rs[j]) {
			j++
		}
		out = append(out, rs[i:j])
		i = j
	}
	return out
}

// termsBigramMatch mirrors the FTS5 bigram fallback: every CJK-bearing term
// counts as matched when at least one of its adjacent bigrams appears in text.
// It keeps quote-only classification aligned with what the fallback recalled.
func termsBigramMatch(text string, terms [][]rune) bool {
	low := toLowerRunes(text)
	sawCJK := false
	for _, term := range terms {
		runs := cjkRuns(term)
		if len(runs) == 0 {
			continue
		}
		sawCJK = true
		matched := false
		for _, run := range runs {
			if len(run) == 1 {
				if runesIndexFold(low, run) >= 0 {
					matched = true
					break
				}
				continue
			}
			for i := 0; i+1 < len(run); i++ {
				if runesIndexFold(low, run[i:i+2]) >= 0 {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			return false
		}
	}
	return sawCJK
}

func bodySearchSnippet(body string, terms [][]rune) string {
	clean := oneLine(body)
	if snip, ok := matchTermsSnippet(clean, terms); ok {
		return snip
	}
	return clip(clean, searchSnippetRunes)
}

func (sp *Super) hydrateEntrySearchHit(e *Entry, scope, thread string, terms [][]rune, routeJSON string, score float64, mem map[string]*Entry) (SearchHit, bool) {
	if e == nil || e.ID == "" {
		return SearchHit{}, false
	}
	resolveThread := thread
	if scope == searchScopeAll {
		resolveThread = e.Thread
		if resolveThread == "" {
			resolveThread = mainThread
		}
	}
	target, ok := sp.searchResolveTarget(e, resolveThread, mem)
	if !ok {
		return SearchHit{}, false
	}
	topic := strings.TrimSpace(e.Topic)
	if topic == "" && target != nil && target.ID != e.ID {
		topic = strings.TrimSpace(target.Topic)
	}
	sm := cleanSourceMeta(SourceMeta{Label: e.SourceLabel, URL: e.SourceURL, Handoff: e.SourceHandoff})
	hit := SearchHit{
		ID:            e.ID,
		Role:          e.Role,
		At:            e.At,
		Snippet:       entrySearchSnippet(e, terms),
		Topic:         topic,
		SourceLabel:   sm.Label,
		SourceURL:     sm.URL,
		SourceHandoff: sm.Handoff,
		Kind:          searchKindEntry,
		Title:         topic,
		Thread:        e.Thread,
		Score:         score,
	}
	if target.ID != e.ID {
		hit.InPlace = e.InPlace
		hit.TargetID = target.ID
	}
	if routeJSON != "" && json.Valid([]byte(routeJSON)) {
		hit.Route = json.RawMessage(routeJSON)
	}
	return hit, true
}

// hydrateSearchRows converts raw FTS rows into hits and reports, for each hit,
// the index of the row it came from. Callers use that to advance NextCursor by
// exactly the rows they consumed.
func (sp *Super) hydrateSearchRows(rows []searchRawRow, scope, thread, role string, terms [][]rune, mem map[string]*Entry) ([]SearchHit, []int) {
	out := make([]SearchHit, 0, len(rows))
	srcRows := make([]int, 0, len(rows))
	// Quote-only hits (matched only through re.text) are dropped when the
	// quoted message itself is in the same result set, so a reply never
	// duplicates its parent.
	quoteOnly := map[int]string{}
	entryIDs := map[string]bool{}
	for rowIdx, r := range rows {
		var route map[string]any
		_ = json.Unmarshal([]byte(r.routeJSON), &route)
		at := time.UnixMilli(r.ts)
		switch r.kind {
		case searchKindEntry:
			id := strings.TrimPrefix(r.docID, "entry:")
			e := sp.searchLoadEntry(id, mem)
			if e == nil {
				continue
			}
			if role != "" && e.Role != role {
				continue
			}
			if role == "user" && len(terms) > 0 && e.Re != nil && strings.TrimSpace(e.Re.Text) != "" && !entrySelfMatches(e, terms) {
				continue
			}
			hit, ok := sp.hydrateEntrySearchHit(e, scope, thread, terms, r.routeJSON, r.rank+r.boost, mem)
			if !ok {
				continue
			}
			if e.Re != nil && e.Re.Entry != "" && !entrySelfMatches(e, terms) {
				quoteOnly[len(out)] = e.Re.Entry
			} else {
				entryIDs[e.ID] = true
			}
			out = append(out, hit)
			srcRows = append(srcRows, rowIdx)
		case searchKindWorker, searchKindTopic, searchKindMemory, searchKindDream, searchKindFile:
			hit := SearchHit{
				ID:      r.docID,
				At:      at,
				Snippet: bodySearchSnippet(r.body, terms),
				Kind:    r.kind,
				Title:   r.title,
				Score:   r.rank + r.boost,
			}
			if route != nil {
				if v, ok := route["worker"].(string); ok {
					hit.ID = v
				}
				if v, ok := route["thread"].(string); ok {
					hit.Thread = v
				}
				if r.kind == searchKindTopic {
					if v, ok := route["topic"].(string); ok && v != "" {
						hit.ID = v
					} else if v, ok := route["thread"].(string); ok && v != "" {
						hit.ID = v
					}
				}
				if v, ok := route["path"].(string); ok && (r.kind == searchKindMemory || r.kind == searchKindDream || r.kind == searchKindFile) {
					// Memory uploads it as the navigable file path but keeps the
					// body-derived snippet; files have no body beyond the path.
					hit.ID = v
					if r.kind == searchKindFile {
						hit.Snippet = bodySearchSnippet(v, terms)
					}
				}
			}
			if r.routeJSON != "" && json.Valid([]byte(r.routeJSON)) {
				hit.Route = json.RawMessage(r.routeJSON)
			}
			out = append(out, hit)
			srcRows = append(srcRows, rowIdx)
		}
	}
	if len(quoteOnly) > 0 {
		kept := out[:0]
		keptRows := srcRows[:0]
		for i, hit := range out {
			if parent, ok := quoteOnly[i]; ok && entryIDs[parent] {
				continue
			}
			kept = append(kept, hit)
			keptRows = append(keptRows, srcRows[i])
		}
		out, srcRows = kept, keptRows
	}
	return out, srcRows
}

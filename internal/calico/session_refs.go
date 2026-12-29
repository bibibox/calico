package calico

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// A session ID like s456 names one agent session on this hub (kind + full
// native id + machine), allocated on first use and never reused. The composer
// gets one when the human @-picks a session and writes `[title](#s456)`; the
// web links by it, and `calico session show` / `--session-ref` locate the
// session by it, from any machine paired with the hub. Messages from before
// IDs keep their `#/s/<kind>/<session>[@machine]` links and read as `eID:N`.
//
// A worker run's ID w_59 (written w59) names that run only. Once a newer run
// takes its name, worker_runs keeps where its conversation was, so `#w59` and
// `--resume w59` still reach that conversation and nothing else.

// SessionRef is one @-referenced agent session of a user message, or one
// session_ids row.
type SessionRef struct {
	ID      string `json:"id,omitempty"` // sN; empty on messages from before IDs
	Title   string `json:"title"`
	Kind    string `json:"kind"`
	Session string `json:"session"`
	Machine string `json:"machine,omitempty"` // a node of this hub; "" = the hub computer
	Cwd     string `json:"cwd,omitempty"`     // display hint only, never used to locate files
	// What the page knows it by (identify), on replies only, never on a
	// message. A pointer, so SessionRef stays comparable.
	SID        string    `json:"sid,omitempty"`
	SIDAliases *[]string `json:"sid_aliases,omitempty"`
}

// identify gives r its record's ID and the ids that record took in, as
// sessionIdentities read them; one they name nothing keeps its own.
func (r *SessionRef) identify(ids map[sessionKey]string, aliases map[string][]string) {
	if id := ids[r.key()]; id != "" {
		r.SID = id
		if a := aliases[id]; len(a) > 0 {
			r.SIDAliases = &a
		}
	}
}

const (
	sessionRefShowPattern  = "/api/super/session/{ref}"
	sessionListPath        = "/api/super/sessions"
	sessionListMax         = 20
	maxSessionRefsPerEntry = 8
	sessionShowDefaultLast = 10
	sessionShowMaxLast     = 40
	sessionShowBudgetRunes = 12000
	sessionRefFlagUsage    = "a session ID like s456 for the worker to read, added to its task as a read command (repeatable)"
	// The same grammar as the web's SESSION_REF_TARGET_RE.
	sessionTargetPat = `/s/([a-z0-9][a-z0-9_-]{0,31})/([A-Za-z0-9][\w.:-]{0,127})(?:@([a-z0-9][a-z0-9-]{0,63}))?(?:\?cwd=([~\w./-]{1,240}))?`
)

var (
	sessionRefTokenRe  = regexp.MustCompile(`\[([^\[\]\n]{1,80})\]\(#(?:(s\d{1,15})|` + sessionTargetPat + `)\)`)
	sessionTargetRe    = regexp.MustCompile(`^` + sessionTargetPat + `$`)
	sessionRefHandleRe = regexp.MustCompile(`^(?:s\d{1,15}|e\d{1,15}:[1-9]\d?)$`)
)

// sessionID returns the ID of a session's record (session_index.go), its
// first when an older kind alias gave it two, allocating one on first use. A
// later call may refresh its title and cwd, which are display hints only.
func (sp *Super) sessionID(ref SessionRef) (string, error) {
	if sp.db == nil {
		return "", errors.New("no database")
	}
	k := ref.key()
	var n sql.NullInt64
	err := inTx(sp.db, func(tx *sql.Tx) error {
		sid, err := registerSession(tx, k)
		if err != nil {
			return err
		}
		// Only a change is written: lists ask again for the IDs they print.
		if _, err := tx.Exec(`UPDATE sessions SET title = coalesce(nullif(?1, ''), title), cwd = coalesce(nullif(?2, ''), cwd)
			WHERE id = ?3 AND (title != coalesce(nullif(?1, ''), title) OR cwd != coalesce(nullif(?2, ''), cwd))`, ref.Title, ref.Cwd, sid); err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT min(n) FROM session_ids WHERE sid = ?`, sid).Scan(&n); err != nil || n.Valid {
			return err
		}
		// AUTOINCREMENT: a number once given is never given again.
		return tx.QueryRow(`INSERT INTO session_ids (kind, machine, session, title, cwd, sid) VALUES (?, ?, ?, ?, ?, ?) RETURNING n`,
			k[0], k[1], k[2], ref.Title, ref.Cwd, sid).Scan(&n)
	})
	return "s" + strconv.FormatInt(n.Int64, 10), err
}

// sessionByID is the session an ID names, through its record.
func (sp *Super) sessionByID(id string) (SessionRef, bool) {
	ref := SessionRef{ID: id}
	n, err := strconv.ParseInt(strings.TrimPrefix(id, "s"), 10, 64)
	if err != nil || !strings.HasPrefix(id, "s") || sp.db == nil ||
		sp.db.QueryRow(`SELECT s.kind, s.machine, s.native, s.title, s.cwd FROM session_ids i JOIN sessions s ON s.id = i.sid WHERE i.n = ?`, n).
			Scan(&ref.Kind, &ref.Machine, &ref.Session, &ref.Title, &ref.Cwd) != nil {
		return SessionRef{}, false
	}
	return ref, true
}

// sessionRefsIn reads the sessions a message being sent references: each
// `[title](#sN)` of a known ID, and an older `#/s/…` link, which is rewritten
// to its ID. Any other `#sN`, and an older link to a short Codex id, which is
// never given one, stays plain text.
func (sp *Super) sessionRefsIn(text string) (string, []SessionRef) {
	var b strings.Builder
	var refs []SessionRef
	last := 0
	for _, m := range sessionRefTokenRe.FindAllStringSubmatchIndex(text, -1) {
		part := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return text[m[2*i]:m[2*i+1]]
		}
		title := strings.TrimSpace(part(1))
		ref, ok := sp.sessionByID(part(2))
		if part(2) == "" {
			ref = SessionRef{Title: title, Kind: part(3), Session: part(4), Machine: part(5), Cwd: part(6)}
			if ok = !sp.s.partialCodexRef(ref); !ok {
				continue
			}
			if id, err := sp.sessionID(ref); err == nil {
				ref.ID = id
				b.WriteString(text[last:m[0]])
				fmt.Fprintf(&b, "[%s](#%s)", part(1), id)
				last = m[1]
			}
		}
		dup := slices.ContainsFunc(refs, func(o SessionRef) bool { return o.key() == ref.key() })
		if ok && !dup && len(refs) < maxSessionRefsPerEntry {
			ref.Title = title
			refs = append(refs, ref)
		}
	}
	b.WriteString(text[last:])
	return b.String(), refs
}

// rememberWorkerRunLocked keeps where a run's conversation was once a newer
// run takes its name, as its session's record; until then the run itself is
// in the workers table.
func (sp *Super) rememberWorkerRunLocked(w *Worker) {
	if sp.db == nil || w.ID == "" || w.Session == "" {
		return
	}
	k := workerNativeKey(w)
	if err := inTx(sp.db, func(tx *sql.Tx) error {
		sid, err := registerSession(tx, k)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT OR REPLACE INTO worker_runs (id, name, kind, machine, session, cwd, sid) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			w.ID, w.Name, w.Kind, k[1], w.Session, w.Cwd, sid)
		return err
	}); err != nil {
		log.Printf("remember worker run %s: %v", w.ID, err)
	}
}

// formerRunLocked is the run id once a newer run took its name, as far as it
// was kept: its name and its session's record, ended.
func (sp *Super) formerRunLocked(id string) *Worker {
	w := &Worker{ID: id, Ended: true}
	if sp.db == nil || sp.db.QueryRow(`SELECT r.name, s.kind, s.machine, s.native, r.cwd FROM worker_runs r JOIN sessions s ON s.id = r.sid WHERE r.id = ?`, id).
		Scan(&w.Name, &w.Kind, &w.Machine, &w.Session, &w.Cwd) != nil {
		return nil
	}
	return w
}

// superRef locates a `[label](#w59)` or `[label](#s456)` link for the web: a
// current worker run by its name, a former one only by the archive of its own
// conversation, a session by kind, native id and machine, with what the page
// knows it by (sessionIDsOf).
func (s *Server) superRef(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sp := s.sup
	if m := workerIDRe.FindStringSubmatch(id); m != nil {
		sp.mu.Lock()
		cur, former := sp.workerByIDLocked("w_"+m[1]), (*Worker)(nil)
		if cur == nil {
			former = sp.formerRunLocked("w_" + m[1])
		}
		name := ""
		if cur != nil {
			name = cur.Name
		}
		sp.mu.Unlock()
		if name != "" {
			writeJSON(w, http.StatusOK, map[string]any{"worker": name})
			return
		}
		if former != nil {
			if e := s.findEndedForWorker(former); e != nil {
				writeJSON(w, http.StatusOK, map[string]any{"worker": e.Name, "hist": e.ID})
				return
			}
		}
	} else if ref, ok := sp.sessionByID(id); ok {
		ref.identify(s.sessionIDsOf([]sessionKey{ref.key()}))
		writeJSON(w, http.StatusOK, ref)
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"error": "no worker run or session " + id})
}

// tidySessionRef readies a ref for an ID: false unless kind, session and
// machine name one agent session. The cwd is display only, kept as one line.
func tidySessionRef(ref *SessionRef) bool {
	target := "/s/" + ref.Kind + "/" + ref.Session
	if ref.Machine != "" {
		target += "@" + ref.Machine
	}
	if !sessionTargetRe.MatchString(target) {
		return false
	}
	ref.Cwd = clip(oneLine(ref.Cwd), 240)
	ref.Title = clip(oneLine(ref.Title), 80)
	return true
}

// partialCodexRef: Codex lookup falls back to suffix matching, so only a full
// native id reads.
func (s *Server) partialCodexRef(ref SessionRef) bool {
	k := s.resolveTranscriptKind(ref.Kind)
	return (k == "codex" || k == windowsCodexKind) && (len(ref.Session) != 36 || !uuidRe.MatchString(ref.Session))
}

// superSessionID gives a session its ID by kind, full native id and machine;
// a short Codex id gets none (IDs given one before still open).
func (s *Server) superSessionID(w http.ResponseWriter, r *http.Request) {
	var ref SessionRef
	if !decode(w, r, &ref) {
		return
	}
	if !tidySessionRef(&ref) || s.partialCodexRef(ref) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "kind, session and machine must name one agent session (Codex by its full id)"})
		return
	}
	id, err := s.sup.sessionID(ref)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

// listedSession is a session `calico session list` can name.
type listedSession struct {
	SessionRef
	at   time.Time
	find string // what keywords match, lower case: title, name, cwd, kind, machine
}

// personalSessions are the sidebar's sessions the human started, on the hub
// and its connected nodes: live panes, sessions in other terminals and apps,
// ended ones. Newest first, one per session; Calico's router, Dream and
// workers are left out, and so is what `session show` cannot read.
func (s *Server) personalSessions(panes []AgentView, ext []*External, ended []*Ended) []listedSession {
	var out []listedSession
	for _, r := range s.personalRows(panes, ext, ended) {
		out = append(out, r.listedSession)
	}
	slices.SortStableFunc(out, func(a, b listedSession) int { return b.at.Compare(a.at) })
	seen := map[sessionKey]bool{}
	return slices.DeleteFunc(out, func(l listedSession) bool {
		dup := seen[l.key()]
		seen[l.key()] = true
		return dup
	})
}

// personalRow is a personal session as one of its sources lists it.
type personalRow struct {
	listedSession
	cwd      string // full, on its machine; listedSession's is for show
	status   string // candidateWork… (project_candidates.go)
	untitled bool   // Title is a stand-in (its name, folder or kind): its agent has not titled it
	live     bool   // its source runs it: a pane, a live process or turn
	stale    bool   // its source is a stale sample
}

// personalRows are personalSessions in their sources' order (panes, other
// terminals and apps, ended), duplicates and all. Calico's own are left out by
// one calicoOwned of ended, those outside herdr as filterCalicoOwnedExternal
// leaves them out, so a source may come unfiltered; so are side chats, their
// source's alone.
func (s *Server) personalRows(panes []AgentView, ext []*External, ended []*Ended) []personalRow {
	owned, born, clash := s.calicoOwned(ended)
	var out []personalRow
	// mine: the Hub marks it a personal session it started (a pane's duty, a
	// history's calico_born), so a worker's name it reuses there does not hide it.
	add := func(name, label string, mine bool, ref SessionRef, at time.Time, status string, live, stale bool) {
		if ref.Session == "" || isHubSystemName(name) || !mine && clash[[2]string{ref.Machine, name}] || owned[ref.key()] ||
			s.sideChatOrigin(ref.Kind, ref.Session, ref.Machine) != nil {
			return
		}
		dir := ""
		if ref.Cwd != "" {
			dir = path.Base(ref.Cwd)
		}
		if isDirtyTerminalTitle(ref.Title) {
			ref.Title = ""
		}
		shown := name
		if n, ok := strings.CutPrefix(name, strings.ToLower(ref.Kind)+"-"); ok && strings.Trim(n, "0123456789") == "" {
			shown = "" // herdr's <kind>-N, which the next pane reuses
		}
		ref.Kind = canonicalSessionKind(ref.Kind)
		titled := firstNonEmpty(cleanWorkerLabel(label), ref.Title)
		ref.Title = firstNonEmpty(titled, shown, dir, ref.Kind)
		full := ref.Cwd
		ref.Cwd = s.tilde(ref.Cwd)
		if tidySessionRef(&ref) && !s.partialCodexRef(ref) {
			find := strings.ToLower(strings.Join([]string{ref.Title, name, ref.Cwd, ref.Kind, ref.Machine}, " "))
			out = append(out, personalRow{listedSession{ref, at, find}, full, status, titled == "", live, stale})
		}
	}
	for _, a := range panes {
		if !a.IsAgent || isHubSystemPane(a) {
			continue
		}
		var at time.Time
		if t := cmp.Or(a.Updated, a.CreatedAt); t != nil {
			at = *t
		}
		add(a.Name, a.Label, a.Duty != "", SessionRef{Title: a.Topic, Kind: a.Kind, Session: a.Session, Machine: a.Machine, Cwd: a.Cwd}, at,
			candidateStatus(a.Status), true, a.Stale)
	}
	for _, e := range ext {
		if !s.calicoExternal(e, owned, born) {
			add("", "", false, SessionRef{Title: e.Title, Kind: e.Kind, Session: e.Session, Machine: e.Machine, Cwd: e.Cwd}, lastActive(e),
				candidateStatus(e.Status), e.Live, e.Stale)
		}
	}
	for _, h := range ended {
		if h != nil {
			add(h.Name, h.Label, h.CalicoBorn, SessionRef{Title: h.Title, Kind: h.Kind, Session: h.Session, Machine: h.Machine, Cwd: h.Cwd}, h.Ended,
				candidateRead, false, false)
		}
	}
	return out
}

// superSessionList names the newest personal sessions by ID, for linking or
// reading one the human did not @-reference; never their content. Only the
// rows it prints get an ID, so listing again reuses theirs.
func (s *Server) superSessionList(w http.ResponseWriter, r *http.Request) {
	terms := strings.Fields(strings.ToLower(r.URL.Query().Get("q")))
	var b strings.Builder
	n := 0
	ext, _ := s.hubExternalFacts()
	for _, l := range s.personalSessions(s.state(r.Context()).Agents, ext, s.endedSessions()) {
		if n == sessionListMax {
			break
		}
		if slices.ContainsFunc(terms, func(t string) bool { return !strings.Contains(l.find, t) }) {
			continue
		}
		id, err := s.sup.sessionID(l.SessionRef)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		n++
		fmt.Fprintf(&b, "%s · %s · %s", id, l.Title, l.Kind)
		if l.Machine != "" {
			fmt.Fprintf(&b, " · machine %s", l.Machine)
		}
		if l.Cwd != "" {
			fmt.Fprintf(&b, " · %s", l.Cwd)
		}
		if !l.at.IsZero() {
			fmt.Fprintf(&b, " · %s", formatShowAgo(time.Since(l.at)))
		}
		b.WriteByte('\n')
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case n == 0 && len(terms) > 0:
		io.WriteString(w, "no personal session matches "+strconv.Quote(strings.Join(terms, " "))+"\n")
	case n == 0:
		io.WriteString(w, "no personal sessions\n")
	default:
		io.WriteString(w, "personal sessions, newest first (no machine = the hub computer):\n"+b.String()+
			"\nRead one with `calico session show <ID>`; link it as `[title](#<ID>)`.\n")
		if n == sessionListMax {
			fmt.Fprintf(w, "Only the newest %d; add keywords to narrow.\n", sessionListMax)
		}
	}
}

// sessionRefLocked is the session a ref names: its ID, or on messages from
// before IDs, `eID:N` (the Nth reference of message eID).
func (sp *Super) sessionRefLocked(ref string) (SessionRef, bool) {
	if strings.HasPrefix(ref, "s") {
		return sp.sessionByID(ref)
	}
	id, num, _ := strings.Cut(ref, ":")
	n, _ := strconv.Atoi(num)
	e := sp.findEntryLocked(id)
	if e == nil || e.Role != "user" || n > len(e.SessionRefs) {
		return SessionRef{}, false
	}
	return e.SessionRefs[n-1], true
}

// sessionRefsTaskLocked is what Calico appends to a worker's task for the
// --session-ref IDs of a spawn/send: one read command each. Nothing is read.
func (s *Server) sessionRefsTaskLocked(refs []string) (string, error) {
	var b strings.Builder
	seen := map[string]bool{}
	for _, raw := range refs {
		ref := strings.TrimSpace(raw)
		if !sessionRefHandleRe.MatchString(ref) {
			return "", fmt.Errorf("session ref %q: pass a session ID like s456", raw)
		}
		if seen[ref] {
			continue
		}
		seen[ref] = true
		sr, ok := s.sup.sessionRefLocked(ref)
		if !ok {
			return "", fmt.Errorf("session ref %s: no such session", ref)
		}
		fmt.Fprintf(&b, "\n- %s: `calico session show %s`", orStr(sr.Title, sr.Session), orStr(sr.ID, ref))
	}
	return "\n\n[Referenced sessions, read only what you need:" + b.String() + "]", nil
}

// formatSessionRefsHint leads the router's copy of a message that
// @-references sessions: each ID and title, and when to read it. It comes
// first so a long message cannot push it out; the content is never included.
func formatSessionRefsHint(e *Entry) string {
	if e == nil || len(e.SessionRefs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[Referenced sessions:")
	for i, ref := range e.SessionRefs {
		if i > 0 {
			b.WriteString(" ·")
		}
		fmt.Fprintf(&b, " %s %s", orStr(ref.ID, fmt.Sprintf("%s:%d", e.ID, i+1)), ref.Title)
	}
	b.WriteString(". Read only if needed with `calico session show <id>`. For execution, pass `--session-ref <id>` per session to spawn/send without reading first. For reminders, don't read.]\n")
	return b.String()
}

// superSessionShow reads one @-referenced session: the latest visible
// messages of a transcript page, older ones through the printed cursor.
func (s *Server) superSessionShow(w http.ResponseWriter, r *http.Request) {
	handle := strings.TrimPrefix(strings.TrimSpace(r.PathValue("ref")), "#")
	if !sessionRefHandleRe.MatchString(handle) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "a session ref is a session ID like s456"})
		return
	}
	s.sup.mu.Lock()
	ref, found := s.sup.sessionRefLocked(handle)
	s.sup.mu.Unlock()
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "no session " + handle})
		return
	}
	q := r.URL.Query()
	full := q.Get("full") == "1"
	if full && !s.isOwnerInteraction(r) { // tool inputs and results: the owner's alone, never a machine's
		writeOwnerInteractionRequired(w)
		return
	}
	before, err1 := strconv.ParseInt(orStr(q.Get("before"), "0"), 10, 64)
	skip, err2 := strconv.Atoi(orStr(q.Get("skip"), "0"))
	last, err3 := strconv.Atoi(orStr(q.Get("last"), "0"))
	if err1 != nil || err2 != nil || err3 != nil || before < 0 || skip < 0 || last < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "before, skip and last must be non-negative integers"})
		return
	}
	if last == 0 {
		last = sessionShowDefaultLast
	}
	last = min(last, sessionShowMaxLast)
	msgs, earlier, status, err := s.sessionRefPage(r.Context(), ref, before)
	if err != nil {
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	io.WriteString(w, formatSessionRefPage(handle, ref, msgs, before, earlier, skip, last, full))
}

// sessionRefPage reads a transcript page, the log's own messages (raw), where
// the session lives: on this computer directly, on a node through the node's
// own /api/transcript.
func (s *Server) sessionRefPage(ctx context.Context, ref SessionRef, before int64) ([]*Message, int64, int, error) {
	if s.partialCodexRef(ref) {
		return nil, 0, http.StatusBadRequest, errors.New("a Codex session ref needs its full session id")
	}
	if ref.Machine == "" {
		msgs, earlier, _, err := s.transcriptPage(ref.Kind, ref.Session, "", 0, before, earlierPage, true)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, 0, http.StatusNotFound, errors.New("this session's transcript is no longer on the hub computer")
		case err != nil: // a broken log is never read as an empty one
			return nil, 0, http.StatusInternalServerError, err
		}
		return msgs, earlier, http.StatusOK, nil
	}
	var client *http.Client
	err := errors.New("no machines connected")
	if s.herdr != nil {
		client, err = s.herdr.Client(ref.Machine)
	}
	if err != nil {
		return nil, 0, http.StatusServiceUnavailable, fmt.Errorf("machine %s is offline; this session can be read once it reconnects", ref.Machine)
	}
	q := url.Values{"kind": {ref.Kind}, "session": {ref.Session}, "raw": {"1"}}
	if before > 0 {
		q.Set("before", strconv.FormatInt(before, 10))
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/api/transcript?"+q.Encode(), nil)
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, http.StatusBadGateway, fmt.Errorf("could not reach machine %s: %v", ref.Machine, err)
	}
	defer resp.Body.Close()
	var body struct {
		Messages []*Message `json:"messages"`
		Earlier  int64      `json:"earlier"`
		Error    string     `json:"error"`
	}
	decodeErr := json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode == http.StatusNotFound {
		return nil, 0, http.StatusNotFound, fmt.Errorf("this session's transcript is no longer on machine %s", ref.Machine)
	}
	if resp.StatusCode != http.StatusOK || decodeErr != nil {
		return nil, 0, http.StatusBadGateway, fmt.Errorf("machine %s could not read the session: %s", ref.Machine, orStr(body.Error, resp.Status))
	}
	return body.Messages, body.Earlier, http.StatusOK, nil
}

// formatSessionRefPage prints up to `last` user/assistant messages of a page,
// oldest first, ending `skip` visible messages before the page's end, within
// a rune budget. The footer names the exact flags for what comes before.
// full prints every item sessionShowFull makes of the page instead: each
// whole, a long one in parts of its own, so paging never cuts one.
func formatSessionRefPage(handle string, ref SessionRef, msgs []*Message, before, earlier int64, skip, last int, full bool) string {
	var vis []sessionShowItem
	for _, m := range msgs {
		switch {
		case full:
			vis = append(vis, sessionShowFull(m)...)
		case m != nil && (m.Kind == "user" || m.Kind == "assistant") && strings.TrimSpace(m.Text) != "":
			vis = append(vis, sessionShowItem{m.Kind, strings.TrimSpace(m.Text)})
		}
	}
	end := max(len(vis)-skip, 0)
	start, budget := end, sessionShowBudgetRunes
	for start > 0 && end-start < last {
		n := utf8.RuneCountInString(vis[start-1].text)
		if end > start && n > budget {
			break
		}
		budget -= n
		start--
	}
	var b strings.Builder
	fmt.Fprintf(&b, "session %s · %s · %s", handle, ref.Title, ref.Kind)
	if ref.Machine != "" {
		fmt.Fprintf(&b, " · machine %s", ref.Machine)
	}
	if ref.Cwd != "" {
		fmt.Fprintf(&b, " · %s", ref.Cwd)
	}
	switch {
	case start == end && full:
		b.WriteString("\n(no messages or tool calls here)\n")
	case start == end:
		b.WriteString("\n(no user/assistant text here)\n")
	case full:
		fmt.Fprintf(&b, "\nitems %d-%d of %d on this page, oldest first: messages whole (a long one in parts), tool calls as Calico's transcript reader keeps them, thinking omitted\n", start+1, end, len(vis))
	default:
		fmt.Fprintf(&b, "\nvisible messages %d-%d of %d on this page, oldest first (tool calls and thinking omitted)\n", start+1, end, len(vis))
	}
	for _, it := range vis[start:end] {
		text := it.text
		if rs := []rune(text); len(rs) > sessionShowBudgetRunes {
			text = string(rs[:sessionShowBudgetRunes]) + fmt.Sprintf("\n… [truncated %d more chars of this message]", len(rs)-sessionShowBudgetRunes)
		}
		fmt.Fprintf(&b, "\n[%s]\n%s\n", it.label, text)
	}
	cmd := "\nolder: calico session show " + handle
	if full {
		cmd += " --full"
	}
	switch {
	case start > 0:
		if before > 0 {
			cmd += " --before " + strconv.FormatInt(before, 10)
		}
		fmt.Fprintf(&b, "%s --skip %d\n", cmd, skip+end-start)
	case earlier > 0:
		fmt.Fprintf(&b, "%s --before %d\n", cmd, earlier)
	default:
		b.WriteString("\n(start of session)\n")
	}
	return b.String()
}

// sessionShowItem is one item of a printed page: what it is and its text.
type sessionShowItem struct{ label, text string }

// sessionShowFull is m as `session show --full` prints it: a user message, a
// reply (one mid-turn or failed marked so), a question to the human or a tool
// call with its result, whole, in parts of at most sessionShowBudgetRunes;
// nothing for thinking or anything else. A tool call has only what the
// transcript reader kept of it, and says where that was cut.
func sessionShowFull(m *Message) []sessionShowItem {
	if m == nil {
		return nil
	}
	label, text := m.Kind, strings.TrimSpace(m.Text)
	switch m.Kind {
	case "user":
	case "assistant":
		if m.Phase == "interim" {
			label += " · interim"
		}
		if m.Error {
			label += " · error"
		}
	case "ask":
		var parts []string
		for _, f := range [][2]string{{"", m.Text}, {"options: ", strings.Join(m.Options, " | ")}, {"recap: ", m.Input}, {"answer: ", m.Output}} {
			if v := strings.TrimSpace(f[1]); v != "" {
				parts = append(parts, f[0]+v)
			}
		}
		text = strings.Join(parts, "\n")
	case "tool":
		label = strings.TrimSpace("tool " + m.Name)
		if m.Error || m.Status == "error" {
			label += " · error"
		}
		input, limit := m.Detail, maxDetail
		if strings.TrimSpace(input) == "" {
			input, limit = m.Input, maxInput
		}
		var parts []string
		for _, f := range []struct {
			head, v string
			limit   int
		}{{"input", input, limit}, {"diff", m.Diff, maxDiff}, {"result", m.Output, maxOutput}} {
			if v := strings.TrimSpace(f.v); v != "" {
				if len(v) > f.limit && strings.HasSuffix(v, " …") { // what clip leaves of a longer one
					v += fmt.Sprintf("\n[cut upstream: Calico keeps only the first %d bytes of a tool's %s]", f.limit, f.head)
				}
				parts = append(parts, f.head+":\n"+v)
			}
		}
		text = strings.Join(parts, "\n")
	default:
		return nil
	}
	var out []sessionShowItem
	for rs := []rune(text); len(rs) > 0; {
		n := readableCut(rs, sessionShowBudgetRunes)
		out = append(out, sessionShowItem{label, string(rs[:n])})
		rs = rs[n:]
	}
	if len(out) > 1 {
		for i := range out {
			out[i].label += fmt.Sprintf(" · part %d/%d", i+1, len(out))
		}
	}
	return out
}

// readableCut is how many of rs's first runes to take for at most n: all of
// them if they fit, else up to the last paragraph break, line break, sentence
// end or space in the second half of those n, else n.
func readableCut(rs []rune, n int) int {
	if len(rs) <= n {
		return len(rs)
	}
	half := string(rs[n/2 : n])
	for _, sep := range []string{"\n\n", "\n", "。", "！", "？", ". ", "；", "; ", " "} {
		if i := strings.LastIndex(half, sep); i >= 0 {
			return n/2 + utf8.RuneCountInString(half[:i+len(sep)])
		}
	}
	return n
}

func cliSession(args []string) error {
	const usage = "usage: calico session list [keywords] | calico session show <ID like s456> [--last N] [--before CURSOR] [--skip N] [--full]"
	if len(args) > 0 && args[0] == "list" {
		if slices.ContainsFunc(args[1:], func(a string) bool { return a == "-h" || a == "--help" }) {
			fmt.Printf("%s\nlist: the newest %d personal sessions by ID; keywords match title, name, directory, engine or machine\n", usage, sessionListMax)
			return nil
		}
		path := sessionListPath
		if q := strings.TrimSpace(strings.Join(args[1:], " ")); q != "" {
			path += "?" + url.Values{"q": {q}}.Encode()
		}
		b, err := cliCall("GET", path, nil)
		if err == nil {
			os.Stdout.Write(b)
		}
		return err
	}
	if len(args) == 0 || args[0] != "show" {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("session show", flag.ContinueOnError)
	last := fs.Int("last", 0, fmt.Sprintf("visible messages to show (default %d, max %d)", sessionShowDefaultLast, sessionShowMaxLast))
	before := fs.Int64("before", 0, "page cursor printed by an earlier call")
	skip := fs.Int("skip", 0, "visible messages to skip from the end of the page")
	full := fs.Bool("full", false, "every message whole (a long one in parts) with tool calls and their results; thinking omitted")
	err := fs.Parse(reorderKnownFlagsFirst(args[1:], map[string]bool{"last": true, "before": true, "skip": true}, map[string]bool{"h": true, "help": true, "full": true}))
	if err == flag.ErrHelp {
		return nil
	}
	if err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New(usage)
	}
	q := url.Values{}
	for k, v := range map[string]int64{"last": int64(*last), "before": *before, "skip": int64(*skip)} {
		if v != 0 {
			q.Set(k, strconv.FormatInt(v, 10))
		}
	}
	if *full {
		q.Set("full", "1")
	}
	path := "/api/super/session/" + url.PathEscape(strings.TrimSpace(fs.Arg(0)))
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	b, err := cliCall("GET", path, nil)
	if err == nil {
		os.Stdout.Write(b)
	}
	return err
}

package calico

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// A project's artifacts are the files its sessions delivered (as
// project_delivery.go reads their messages) and the files and URLs added by
// hand. What a session delivered is kept per session, so it follows the
// session's current project (projectSessionRows): it moves with the session
// and shows under no project once the session is unclassified. A project keeps
// its own row for an artifact, by machine and path or by URL, once it is added,
// pinned or removed; a removed one stays hidden however often it is delivered
// again, listed apart with its title, time and source, until it is restored as
// it was (pin included) or added by hand anew. A removed delivery shows only
// while a session of the project delivers it. A path is kept under ~/ when within its
// machine's home, so both spellings are one file. New local deliveries
// in the session directory may be snapshotted
// (project_artifact_snapshots.go). No URL is fetched and no messages are stored.
//
// Each GET reads, projectArtifactParallel sessions at a time hub-wide and
// within projectArtifactTimeout, each of the project's projectArtifactSessions
// newest sessions whose updated time moved since it was last read: back from
// its newest transcript page, up to projectArtifactPages pages or until a page
// brings the count of final replies to projectArtifactReplies, keeping only
// user messages and final replies. Deliveries further back in a session, or in
// older sessions, are only those captured before; a session that can't be read
// now (offline, gone) keeps what it had, and one read only in part keeps what
// was read and is read again next time.

const (
	projectArtifactSessions = 24              // a project's newest sessions read per GET
	projectArtifactPages    = 8               // transcript pages read back per session
	projectArtifactReplies  = 8               // final replies that end reading back early
	projectArtifactParallel = 4               // sessions read at once, hub-wide
	projectArtifactTimeout  = 5 * time.Second // all reads of one GET; what was stored shows anyway
)

var (
	errProjectArtifactNotFound = errors.New("产物不存在")
	projectArtifactReads       = make(chan struct{}, projectArtifactParallel)
)

// projectArtifact is one artifact of GET /api/super/projects/{id}/artifacts.
type projectArtifact struct {
	ID      string                 `json:"id"` // stable within its project
	Title   string                 `json:"title"`
	Path    string                 `json:"path,omitempty"`
	URL     string                 `json:"url,omitempty"`
	Machine string                 `json:"machine,omitempty"`
	At      string                 `json:"at"`
	Pinned  bool                   `json:"pinned,omitempty"`
	Source  *projectArtifactSource `json:"source,omitempty"` // nil when added by hand only
	// Group is shared by the shown artifacts that are versions of one file
	// (project_artifact_versions.go); PreviousAt is when the same path was
	// delivered before, which may predate snapshots.
	Group      string `json:"group,omitempty"`
	PreviousAt string `json:"previousAt,omitempty"`
	at         int64  // Unix ms
	prev       int64  // Unix ms, PreviousAt's
	removed    bool   // listed under "removed"
}

// projectArtifactSource is the session of the project that delivered an
// artifact last.
type projectArtifactSource struct {
	Kind    string `json:"kind"`
	Session string `json:"session"`
	Machine string `json:"machine,omitempty"`
	Title   string `json:"title,omitempty"`
}

// projectArtifactRequest adds a file (path on machine) or a URL, or pins,
// unpins, removes or restores artifact id, joins its group with linkWith's or
// takes it out of its group.
type projectArtifactRequest struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Path     string `json:"path"`
	Machine  string `json:"machine"`
	URL      string `json:"url"`
	Pinned   *bool  `json:"pinned"`
	Remove   bool   `json:"remove"`
	Restore  bool   `json:"restore"`
	LinkWith string `json:"linkWith"`
	Unlink   bool   `json:"unlink"`
}

// sessionDeliveries is what one session delivered, as far as it was read.
type sessionDeliveries struct {
	updated string // the session's updated time when read; "" reads it again
	list    []projectDelivery
}

// superProjectArtifacts lists project {id}'s artifacts and, apart, its removed
// ones (GET), or adds, pins, unpins, removes or restores one (POST) and lists
// them after the change.
func (s *Server) superProjectArtifacts(w http.ResponseWriter, r *http.Request) {
	var req *projectArtifactRequest
	if r.Method == http.MethodPost {
		req = new(projectArtifactRequest)
		if !decode(w, r, req) {
			return
		}
		if err := s.tidyProjectArtifact(req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	}
	list, err := s.projectArtifacts(r.Context(), r.PathValue("id"), req)
	switch {
	case errors.Is(err, errHubProjectNotFound), errors.Is(err, errProjectArtifactNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
	default:
		shown, removed := []projectArtifact{}, []projectArtifact{}
		for _, a := range list {
			if a.removed {
				removed = append(removed, a)
			} else {
				shown = append(shown, a)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"artifacts": shown, "removed": removed})
	}
}

// tidyProjectArtifact checks req, writing an added file's path as kept. A URL
// passes as a project link does.
func (s *Server) tidyProjectArtifact(req *projectArtifactRequest) error {
	if req.ID != "" || req.Remove || req.Restore || req.Pinned != nil || req.LinkWith != "" || req.Unlink {
		ops := 0
		for _, on := range []bool{req.Remove, req.Restore, req.Pinned != nil, req.LinkWith != "", req.Unlink} {
			if on {
				ops++
			}
		}
		if req.ID == "" || ops != 1 || req.LinkWith == req.ID {
			return errors.New("固定、取消固定、移除、恢复、关联或拆出须提供 id，一次只做其中一项，且不能关联自身")
		}
		return nil
	}
	req.Title, req.URL, req.Path = strings.TrimSpace(req.Title), strings.TrimSpace(req.URL), strings.TrimSpace(req.Path)
	switch {
	case utf8.RuneCountInString(req.Title) > maxProjectLinkTitleRunes || strings.IndexFunc(req.Title, badProjectLinkRune) >= 0:
		return errors.New("标题最多 100 个字符，且不能含有控制字符")
	case (req.URL == "") == (req.Path == ""):
		return errors.New("须提供文件路径或网址，且只能其中一项")
	case req.URL != "":
		req.Machine = ""
		_, err := projectLink{Title: "网址", URL: req.URL}.normalize() // the title is checked above
		return err
	}
	var err error
	req.Machine = strings.TrimSpace(req.Machine)
	req.Path, err = s.projectArtifactPath(req.Machine, req.Path)
	return err
}

// projectArtifactPath writes raw, a file's absolute or ~/ path on machine (""
// is this one, else a known node), as an artifact keeps it: cleaned, with the
// hub's other spellings of its home as its home, and under ~/ when within that
// home. With the home unknown (a paired machine not seen since the hub
// started) it is only cleaned. No disk is looked at.
func (s *Server) projectArtifactPath(machine, raw string) (string, error) {
	p := strings.TrimSpace(raw)
	switch {
	case utf8.RuneCountInString(p) > maxProjectLinkURLRunes:
		return "", errors.New("文件路径最多 4096 个字符")
	case strings.IndexFunc(p, badProjectLinkRune) >= 0:
		return "", errors.New("文件路径含有不允许的字符")
	case !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~/"), strings.HasPrefix(p, "//"):
		return "", errors.New("文件路径须为绝对路径，或以 ~/ 开头，不能以 // 开头")
	}
	h, err := s.lookupProjectDirHost(machine)
	if err != nil {
		return "", err
	}
	if p = path.Clean(p); h.home != "" {
		var aliases []string
		if machine == "" {
			aliases = s.homeAliases()
		}
		p = tildeFor(h.home, canonicalDirFor(h.home, aliases, p))
	}
	if p == "/" || p == "~" || !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~/") {
		return "", errors.New("文件路径须指向一个文件")
	}
	return p, nil
}

// projectArtifacts applies req, unless nil, to project's artifacts and lists
// them, removed ones included, newest first. A GET (req nil) first reads what
// the project's sessions delivered lately.
func (s *Server) projectArtifacts(ctx context.Context, project string, req *projectArtifactRequest) ([]projectArtifact, error) {
	db := s.sup.db
	sessions, stored, err := s.projectArtifactRows(ctx, project, req == nil)
	if err != nil {
		return nil, err
	}
	list, err := listProjectArtifacts(db, project, sessions, stored)
	if err != nil || req == nil {
		return list, err
	}
	if err := saveProjectArtifact(db, project, req, list); err != nil {
		return nil, err
	}
	list, err = listProjectArtifacts(db, project, sessions, stored)
	if err == nil && req.Path != "" && req.ID == "" && req.Machine == "" {
		for _, a := range list {
			if a.Path == req.Path && a.Machine == "" && a.Source == nil && !a.removed {
				_, _ = s.saveOutputSnapshot(ctx, "project:"+project, a, "", 0)
				break
			}
		}
	}
	return list, err
}

func (s *Server) projectArtifactRows(ctx context.Context, project string, scan bool) ([]projectSessionRow, map[sessionKey]sessionDeliveries, error) {
	db := s.sup.db
	if err := db.QueryRow(`SELECT 1 FROM projects WHERE id = ?`, project).Scan(new(int)); errors.Is(err, sql.ErrNoRows) {
		return nil, nil, errHubProjectNotFound
	} else if err != nil {
		return nil, nil, err
	}
	var owners map[sessionKey]string
	var machines map[string]bool
	if !scan {
		var err error
		owners, machines, err = outputCandidates(ctx, db, project)
		if err != nil || len(owners) == 0 {
			return nil, nil, err
		}
	}
	rows, _, recorded, _, err := s.projectSessionRowsFor(ctx, projectSessionQuery{owners: owners, machines: machines})
	if err != nil {
		return nil, nil, err
	}
	var sessions []projectSessionRow
	var keys []sessionKey
	for _, r := range slices.Concat(rows, recorded) {
		if r.Project == project && r.Session != "" {
			sessions = append(sessions, r)
			keys = append(keys, r.key())
		}
	}
	stored, err := loadSessionDeliveries(db, keys)
	if err != nil {
		return nil, nil, err
	}
	if scan {
		s.readProjectDeliveries(ctx, sessions, stored)
	}
	return sessions, stored, nil
}

// readProjectDeliveries reads each of a project's newest sessions whose updated
// time moved since it was read, back from its newest page, and keeps what each
// delivered, in stored and in the store.
func (s *Server) readProjectDeliveries(ctx context.Context, sessions []projectSessionRow, stored map[sessionKey]sessionDeliveries) {
	newest := slices.Clone(sessions)
	slices.SortStableFunc(newest, func(a, b projectSessionRow) int { return strings.Compare(b.Updated, a.Updated) })
	type due struct {
		row  projectSessionRow
		got  sessionDeliveries
		read bool
	}
	var todo []due
	for _, r := range newest[:min(len(newest), projectArtifactSessions)] {
		got := stored[r.key()]
		read := r.Updated == "" || got.updated != r.Updated
		if read || slices.ContainsFunc(got.list, func(d projectDelivery) bool { return d.Pending > 0 }) {
			todo = append(todo, due{r, got, read})
		}
	}
	ctx, cancel := context.WithTimeout(ctx, projectArtifactTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for i := range todo {
		d := &todo[i]
		wg.Go(func() {
			select {
			case projectArtifactReads <- struct{}{}:
				defer func() { <-projectArtifactReads }()
			case <-ctx.Done():
				return
			}
			r := d.row
			if !d.read {
				s.captureDeliveries(ctx, r, d.got.list)
				return
			}
			msgs, err := s.projectSessionMessages(ctx, SessionRef{Kind: r.Kind, Session: r.Session, Machine: r.Machine})
			if len(msgs) == 0 && err != nil {
				return
			}
			got := s.addSessionDeliveries(r, d.got, projectDeliveriesIn(msgs, r.Cwd))
			if err != nil {
				got.updated = "" // read in part: the rest is read next time
			}
			markOutputCaptures(r, d.got.list, got.list)
			got, err = saveSessionDeliveries(s.sup.db, r.key(), got)
			if err != nil {
				log.Printf("project artifacts: %v", err)
				return
			}
			s.captureDeliveries(ctx, r, got.list)
			d.got = got
		})
	}
	wg.Wait()
	for _, d := range todo {
		stored[d.row.key()] = d.got
	}
}

// projectSessionMessages reads session ref back from its newest page, up to
// projectArtifactPages pages or until a page brings the count of final replies
// to projectArtifactReplies, and returns its user messages and final replies,
// oldest first. On an error, ctx's included, it returns what it read before.
func (s *Server) projectSessionMessages(ctx context.Context, ref SessionRef) ([]*Message, error) {
	var out []*Message
	var before int64 // 0: the newest page
	replies := 0
	for range projectArtifactPages {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		page, earlier, _, err := s.sessionRefPage(ctx, ref, before)
		if err != nil {
			return out, err
		}
		var keep []*Message
		for _, m := range page {
			if m != nil && (m.Kind == "user" || isForkReply(m)) {
				keep = append(keep, m)
				if m.Kind != "user" {
					replies++
				}
			}
		}
		out = append(keep, out...)
		// earlier is 0 at the top of the log, and must move back to go on.
		if earlier <= 0 || before > 0 && earlier >= before || replies >= projectArtifactReplies {
			break
		}
		before = earlier
	}
	return out, nil
}

// addSessionDeliveries adds the deliveries read from session r to got: a
// file delivered again keeps its latest time and title, and one with no time
// takes r's updated time when first seen. got is then read as of r.Updated,
// unless r is still at work, so it is read again next time.
func (s *Server) addSessionDeliveries(r projectSessionRow, got sessionDeliveries, page []projectDelivery) sessionDeliveries {
	fallback := time.Now().UnixMilli()
	if u, err := time.Parse(time.RFC3339, r.Updated); err == nil {
		fallback = u.UnixMilli()
	}
	var clean []projectDelivery
	for _, d := range page {
		p, err := s.projectArtifactPath(r.Machine, d.Path)
		if err != nil {
			continue
		}
		title := oneLine(d.Title)
		if strings.IndexFunc(title, badProjectLinkRune) >= 0 {
			title = ""
		}
		clean = append(clean, projectDelivery{Path: p, Title: clip(title, 3*maxProjectLinkTitleRunes), At: d.At, Prev: d.Prev, ref: d.ref})
	}
	got.list, got.updated = mergeDeliveries(got.list, clean, fallback), r.Updated
	if r.Status == candidateWork || r.Status == candidateConfirm {
		got.updated = ""
	}
	return got
}

// mergeDeliveries adds page to a copy of list: a file delivered again keeps its
// latest time and title, and the latest of its earlier ones as Prev, and a new
// one with no time takes at. A time in list that is exactly a reply page's file
// only listed again (ref), as an earlier read took it, goes back to page's and
// is no earlier delivery.
func mergeDeliveries(list, page []projectDelivery, at int64) []projectDelivery {
	list = slices.Clone(list)
	for _, d := range page {
		i := slices.IndexFunc(list, func(o projectDelivery) bool { return o.Path == d.Path })
		if i < 0 {
			d.At = cmp.Or(d.At, at)
			list = append(list, d)
			continue
		}
		o := list[i]
		if d.At >= o.At || d.At > 0 && d.ref == o.At && d.Title == o.Title {
			if d.At == o.At {
				d.Pending = max(d.Pending, o.Pending)
			}
			list[i] = d
		}
		list[i].Prev = latestBefore(list[i].At, d.ref, o.At, o.Prev, d.At, d.Prev)
	}
	return list
}

// loadSessionDeliveries reads what the sessions of keys delivered, as far as
// they were read, through their records.
func loadSessionDeliveries(db *sql.DB, keys []sessionKey) (map[sessionKey]sessionDeliveries, error) {
	out := map[sessionKey]sessionDeliveries{}
	if len(keys) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT s.kind, s.machine, s.native, d.updated, d.deliveries FROM json_each(?) j
		JOIN sessions s ON s.kind = j.value ->> 0 AND s.machine = j.value ->> 1 AND s.native = j.value ->> 2
		JOIN project_session_deliveries d ON d.sid = s.id`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k sessionKey
		var sd sessionDeliveries
		var list string
		if err := rows.Scan(&k[0], &k[1], &k[2], &sd.updated, &list); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(list), &sd.list) != nil {
			sd = sessionDeliveries{} // a bad row is read afresh
		}
		out[k] = sd
	}
	return out, rows.Err()
}

// saveSessionDeliveries keeps sd for session k (kind, machine, session) merged,
// in one transaction, with what is stored by then, and returns what it kept: a
// slower read that began from the same stored list adds to a newer one instead
// of overwriting it, each file at its latest delivery. sd.updated is kept as
// is; the merged list covers at least what it says was read.
//
// shortcut: rows of sessions gone for good are never pruned, like
// project_activity_sessions'; prune them together if either grows.
func saveSessionDeliveries(db *sql.DB, k sessionKey, sd sessionDeliveries) (sessionDeliveries, error) {
	err := inTx(db, func(tx *sql.Tx) error {
		sid, err := registerSession(tx, k)
		if err != nil {
			return err
		}
		var raw string
		err = tx.QueryRow(`SELECT deliveries FROM project_session_deliveries WHERE sid = ?`, sid).Scan(&raw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var list []projectDelivery
		if raw != "" && json.Unmarshal([]byte(raw), &list) != nil {
			list = nil // a bad row is replaced
		}
		sd.list = mergeDeliveries(list, sd.list, 0)
		b, err := json.Marshal(sd.list)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO project_session_deliveries (kind, machine, session, sid, updated, deliveries) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (kind, machine, session) DO UPDATE SET sid = excluded.sid, updated = excluded.updated, deliveries = excluded.deliveries`,
			k[0], k[1], k[2], sid, sd.updated, string(b))
		return err
	})
	return sd, err
}

// listProjectArtifacts lists project's artifacts, newest first: what its
// sessions delivered, one per machine and path at its latest delivery, with
// the latest earlier one of any session, and what it added by hand, what it
// removed marked so and never pinned, each shown one with its group.
func listProjectArtifacts(db *sql.DB, project string, sessions []projectSessionRow, stored map[sessionKey]sessionDeliveries) ([]projectArtifact, error) {
	type key struct{ machine, path, url string }
	byKey := map[key]*projectArtifact{}
	for _, r := range sessions {
		for _, d := range stored[r.key()].list {
			k := key{r.Machine, d.Path, ""}
			a := byKey[k]
			var was []int64
			if a != nil {
				was = []int64{a.at, a.prev}
			}
			if a == nil || d.At > a.at {
				a = &projectArtifact{Title: d.Title, Path: d.Path, Machine: r.Machine, at: d.At,
					Source: &projectArtifactSource{Kind: r.Kind, Session: r.Session, Machine: r.Machine, Title: r.Title}}
				byKey[k] = a
			}
			a.prev = latestBefore(a.at, 0, append(was, a.prev, d.At, d.Prev)...)
		}
	}
	rows, err := db.Query(`SELECT machine, path, url, title, at, manual, pinned, removed FROM project_artifacts WHERE project = ?`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k key
		var title string
		var at int64
		var manual, pinned, removed bool
		if err := rows.Scan(&k.machine, &k.path, &k.url, &title, &at, &manual, &pinned, &removed); err != nil {
			return nil, err
		}
		// Only adding by hand sets a time; removing before restores existed
		// cleared manual (and the pin) but kept the title and time.
		manual = manual || at > 0
		a := byKey[k]
		switch {
		case a == nil && !manual:
			continue // a delivery no session of the project delivers now
		case a == nil:
			a = &projectArtifact{Path: k.path, URL: k.url, Machine: k.machine}
			byKey[k] = a
		}
		if manual {
			a.Title, a.at = cmp.Or(title, a.Title), max(a.at, at)
		}
		a.Pinned, a.removed = pinned && !removed, removed
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	list := make([]projectArtifact, 0, len(byKey))
	for k, a := range byKey {
		a.ID = projectItemID("a", project, k.machine, k.path, k.url)
		a.Title = cmp.Or(a.Title, a.URL, path.Base(a.Path))
		// Nano keeps the ms to tell versions apart; a whole second reads as before.
		a.At = time.UnixMilli(a.at).UTC().Format(time.RFC3339Nano)
		if a.prev > 0 {
			a.PreviousAt = time.UnixMilli(a.prev).UTC().Format(time.RFC3339Nano)
		}
		list = append(list, *a)
	}
	slices.SortFunc(list, func(a, b projectArtifact) int { return cmp.Or(cmp.Compare(b.at, a.at), strings.Compare(a.ID, b.ID)) })
	manual, err := loadArtifactGroups(db, project)
	if err != nil {
		return nil, err
	}
	showArtifactGroups(list, artifactGroups(project, list, manual))
	return list, nil
}

// projectItemID names an item within one project: its letter and the first
// 12 hex digits of the sha256 of the project and the item's full key.
func projectItemID(letter, project string, key ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(append([]string{project}, key...), "\x00")))
	return letter + hex.EncodeToString(sum[:6])
}

// saveProjectArtifact adds req's file or URL to project, or pins, unpins or
// removes its shown artifact req.ID, or restores its removed one, or groups
// it, all of list. Adding again brings back a removed one, unpinned; pinning
// keeps its time; removing keeps the rest of its row, so restoring brings it
// back as it was.
func saveProjectArtifact(db *sql.DB, project string, req *projectArtifactRequest, list []projectArtifact) error {
	if req.LinkWith != "" || req.Unlink {
		return saveProjectArtifactGroup(db, project, req, list)
	}
	if req.ID == "" {
		_, err := db.Exec(`INSERT INTO project_artifacts (project, machine, path, url, title, at, manual, pinned, removed)
			VALUES (?, ?, ?, ?, ?, ?, 1, 0, 0) ON CONFLICT (project, machine, path, url)
			DO UPDATE SET title = excluded.title, at = excluded.at, manual = 1, pinned = pinned AND NOT removed, removed = 0`,
			project, req.Machine, req.Path, req.URL, req.Title, time.Now().UnixMilli())
		return err
	}
	i := slices.IndexFunc(list, func(a projectArtifact) bool { return a.ID == req.ID && a.removed == req.Restore })
	if i < 0 {
		return errProjectArtifactNotFound
	}
	a := list[i]
	var pin any // nil: as it is
	if req.Pinned != nil {
		pin = *req.Pinned
	}
	// The WHERE guards against a stale list: a concurrent remove/restore must not be undone.
	res, err := db.Exec(`INSERT INTO project_artifacts (project, machine, path, url, title, at, manual, pinned, removed)
		VALUES (?1, ?2, ?3, ?4, '', 0, 0, coalesce(?5, 0), ?6) ON CONFLICT (project, machine, path, url)
		DO UPDATE SET pinned = coalesce(?5, pinned), removed = ?6 WHERE project_artifacts.removed = ?7`,
		project, a.Machine, a.Path, a.URL, pin, req.Remove, req.Restore)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errProjectArtifactNotFound
	}
	return nil
}

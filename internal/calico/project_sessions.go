package calico

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// A personal session belongs to the project linking the deepest directory
// that holds its cwd on its own machine: a linked directory, or any worktree
// root of a linked repository. A manual choice in project_session_overrides
// (by the session's record, session_index.go) wins, '' filing it as
// unclassified.

// projectSessionRow is one session of GET /api/super/project-sessions.
type projectSessionRow struct {
	SessionRef
	Updated   string `json:"updated,omitempty"`
	Status    string `json:"status,omitempty"`
	Project   string `json:"project,omitempty"`
	Automatic string `json:"automatic,omitempty"`
	Manual    bool   `json:"manual,omitempty"`
	Branch    string `json:"branch,omitempty"`
	PaneID    string `json:"pane_id,omitempty"` // live, started from a project
	// Talked: Updated is its talk time (session_talk.go), read now or as last
	// stored; a session without one has no Updated. talk is the one read now,
	// Unix ms, 0 for none.
	Talked bool `json:"talked,omitempty"`
	// Archived: put away by hand (session_archive.go).
	Archived bool `json:"archived,omitempty"`
	talk     int64
	bound    string // the linked directory that gave Automatic
	stale    bool   // its candidate's: its record is read, never made
}

const projectTalkWait = time.Second // how long a list waits for talk times not read yet

// projectRootInfo is a linked directory as probed now, with its project.
type projectRootInfo struct {
	Project string `json:"project"`
	projectDirInfo
	bound string // the linked path, matched even when probing fails
}

func (s *Server) superProjectSessions(w http.ResponseWriter, r *http.Request) {
	sidebar := r.URL.Query().Get("sidebar") == "1"
	var q uint64
	if sidebar && wantsSessions(w, r) {
		q = s.projectVersion.begin()
	}
	rows, roots, recorded, pending, err := s.projectSessionRowsFor(r.Context(), projectSessionQuery{sidebar: sidebar})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	shown, archived := make([]*projectSessionRow, 0, len(rows)), []*projectSessionRow{}
	for i := range rows {
		r := &rows[i]
		if r.Archived {
			archived = append(archived, r)
		} else {
			shown = append(shown, r)
		}
	}
	out := map[string]any{"sessions": shown, "archived": archived, "roots": roots, "pending": pending}
	if !sidebar {
		out["recorded"] = recorded
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	if q != 0 {
		s.projectVersion.write(w, r, q, out)
		return
	}
	writeJSONETag(w, r, out)
}

// projectSessionRows files every session as of now and records the project
// activity: the listed rows, newest first by their talk times, those with
// none last, the linked roots, and the recorded rows that listing no longer
// shows but a project still claims, less those archived in their apps. The
// rows archived by hand are marked, and there whether a source still lists them
// or not. A list waits projectTalkWait for talk times not read yet (pending:
// some still were then, so asking again soon gets more).
func (s *Server) projectSessionRows(ctx context.Context) ([]projectSessionRow, []projectRootInfo, []projectSessionRow, bool, error) {
	return s.projectSessionRowsFor(ctx, projectSessionQuery{})
}

type projectSessionQuery struct {
	// Only project pages need unlisted rows for the Activity tab.
	sidebar bool
	// An output review only checks current membership. Probe the machines
	// that may have a match, without reading talk times or updating activity.
	owners   map[sessionKey]string
	machines map[string]bool
}

func (s *Server) projectSessionRowsFor(ctx context.Context, q projectSessionQuery) (rows []projectSessionRow, roots []projectRootInfo, recorded []projectSessionRow,
	pending bool, err error) {
	seen := time.Now()
	// Listing the machines can involve a network request or a process scan.
	// The directory probes and the activity table need none of its results.
	var cands []projectCandidate
	var archived map[sessionKey]bool
	var listErr error
	var wg sync.WaitGroup
	wg.Go(func() { cands, archived, listErr = s.projectCandidates(ctx) })
	roots, err = s.listProjectRootsFor(ctx, q.machines)
	stored, serr := queryProjectActivity(s.sup.db, q.sidebar)
	wg.Wait()
	if err == nil {
		err = listErr
	}
	var manual map[sessionKey]string
	if err == nil {
		manual, err = loadSessionProjectOverrides(s.sup.db)
	}
	var away map[sessionKey]archivedSession
	if err == nil {
		away, err = archivedSessions(s.sup.db)
	}
	if err != nil {
		return nil, nil, nil, false, err
	}
	unlisted := maps.Clone(away)
	// A pinned terminal may no longer have a process or desktop index entry.
	// Keep it addressable without launching it or inventing a live pane.
	for _, k := range s.seen.sessionPins() {
		if _, hidden := away[k]; hidden || archived[k] || slices.ContainsFunc(cands, func(c projectCandidate) bool { return c.key() == k }) {
			continue
		}
		ref := SessionRef{Kind: k[0], Machine: k[1], Session: k[2]}
		err := s.sup.db.QueryRowContext(ctx, `SELECT title,cwd FROM sessions WHERE kind=? AND machine=? AND native=?`, k[0], k[1], k[2]).Scan(&ref.Title, &ref.Cwd)
		if err != nil && err != sql.ErrNoRows {
			return nil, nil, nil, false, err
		}
		unlisted[k] = archivedSession{SessionRef: ref}
	}
	for _, c := range cands {
		delete(unlisted, c.key())
	}
	for _, a := range slices.SortedFunc(maps.Values(unlisted), func(a, b archivedSession) int { return cmp.Compare(b.at, a.at) }) {
		cands = append(cands, projectCandidate{SessionRef: a.SessionRef, Status: candidateRead})
	}
	if owners := q.owners; owners != nil {
		cands = slices.DeleteFunc(cands, func(c projectCandidate) bool { return owners[c.key()] == "" })
	}
	rows = s.assignSessionProjects(roots, manual, cands)
	for i := range rows {
		_, rows[i].Archived = away[rows[i].key()]
	}
	if owners := q.owners; owners != nil {
		if serr != nil {
			return nil, nil, nil, false, serr
		}
		stored = slices.DeleteFunc(stored, func(r projectSessionRow) bool { return owners[r.key()] == "" })
		recorded = s.recordProjectActivity(time.Time{}, roots, manual, rows, stored, nil, archived)
		for _, list := range [][]projectSessionRow{rows, recorded} {
			for i := range list {
				list[i].SID = owners[list[i].key()]
			}
		}
		return rows, roots, recorded, false, nil
	}
	if serr != nil {
		log.Printf("project activity: %v", serr)
	}
	// Listed first, newest first, so they are read first; then those recorded, less the archived.
	keys := make([]sessionKey, 0, len(rows)+len(stored))
	asked := make(map[sessionKey]bool, cap(keys))
	for _, r := range rows {
		if k := r.key(); r.Session != "" && !asked[k] {
			asked[k] = true
			keys = append(keys, k)
		}
	}
	if q.sidebar {
		// Keep the previous talk times and activity writes for listed rows.
		// Don't read logs of sessions that only appear in the timeline.
		stored = slices.DeleteFunc(stored, func(r projectSessionRow) bool { return !asked[r.key()] })
	} else {
		for _, r := range stored {
			if k := r.key(); r.Session != "" && !asked[k] && !archived[k] {
				asked[k] = true
				keys = append(keys, k)
			}
		}
	}
	tctx, cancel := context.WithTimeout(ctx, projectTalkWait)
	talk, unread := s.sessionTalk(tctx, keys)
	cancel()
	for i := range rows {
		if r := &rows[i]; r.Session != "" { // a launch with no session yet keeps its pane's time
			r.Updated = ""
			if t, ok := talk[r.key()]; ok {
				r.Updated, r.Talked, r.talk = t.UTC().Format(time.RFC3339), true, t.UnixMilli()
			}
		}
	}
	recorded = []projectSessionRow{}
	if serr == nil {
		recorded = s.recordProjectActivity(seen, roots, manual, rows, stored, talk, archived)
	}
	if q.sidebar {
		recorded = nil
	}
	if err := identifyProjectRows(s.sup.db, rows, recorded); err != nil {
		return nil, nil, nil, false, err
	}
	sortProjectRows(rows)
	return rows, roots, recorded, unread > 0, nil
}

// identifyProjectRows gives each row with a native session its record's ID
// and aliases, those known read at once, once its activity is recorded; a
// launch's row with none has the launch's already. A session only stale rows
// name gets none made.
func identifyProjectRows(db *sql.DB, lists ...[]projectSessionRow) error {
	n := 0
	for _, rows := range lists {
		n += len(rows)
	}
	keys, stale := make([]sessionKey, 0, n), make([]bool, 0, n)
	for _, rows := range lists {
		for _, r := range rows {
			keys, stale = append(keys, r.key()), append(stale, r.stale)
		}
	}
	ids, aliases, err := readSessionIdentities(db, keys, staleOnly(keys, stale))
	if err != nil {
		return err
	}
	for _, rows := range lists {
		for i := range rows {
			rows[i].identify(ids, aliases)
		}
	}
	return nil
}

// listProjectRoots probes every linked directory at once, so offline or slow
// machines cost one timeout in all. A failed probe keeps the link as stored.
func (s *Server) listProjectRoots(ctx context.Context) ([]projectRootInfo, error) {
	return s.listProjectRootsFor(ctx, nil)
}

func (s *Server) listProjectRootsFor(ctx context.Context, machines map[string]bool) ([]projectRootInfo, error) {
	projects, err := listHubProjects(s.sup.db)
	if err != nil {
		return nil, err
	}
	roots := []projectRootInfo{}
	for _, p := range projects {
		for _, d := range p.Directories {
			if machines != nil && !machines[d.Machine] {
				continue
			}
			info := projectDirInfo{Machine: d.Machine, Path: d.Path, Display: d.Path, Status: projectDirUnavailable}
			roots = append(roots, projectRootInfo{p.ID, info, d.Path})
		}
	}
	var wg sync.WaitGroup
	for i := range roots {
		r := &roots[i]
		wg.Go(func() {
			if info, err := s.inspectProjectDir(ctx, r.Machine, r.bound); err == nil {
				r.projectDirInfo = info
			}
		})
	}
	wg.Wait()
	return roots, nil
}

// assignSessionProjects gives each candidate its automatic project, then its
// manual one if any. Only the hub's own cwds touch the disk, to resolve links;
// other machines' are matched as written, after ~, and never against the hub's.
func (s *Server) assignSessionProjects(roots []projectRootInfo, manual map[sessionKey]string, cands []projectCandidate) []projectSessionRow {
	type root struct{ path, prefix, project, branch, bound string }
	byMachine := map[string][]root{}
	for _, r := range roots {
		add := func(dir, branch string) {
			prefix := strings.TrimSuffix(dir, "/") + "/"
			byMachine[r.Machine] = append(byMachine[r.Machine], root{dir, prefix, r.Project, branch, r.bound})
		}
		// Worktrees first: on a tie the entry with a branch wins.
		for _, wt := range r.Worktrees {
			add(wt.Path, wt.Branch)
		}
		add(r.Path, "")
		if r.bound != r.Path {
			add(r.bound, "")
		}
	}
	homes, aliases := map[string]string{"": s.home}, s.homeAliases()
	localKeys := map[string]string{} // hub cwd -> resolved match key, probed once per request
	rows := make([]projectSessionRow, 0, len(cands))
	for _, c := range cands {
		row := projectSessionRow{SessionRef: c.SessionRef, Status: c.Status, PaneID: c.pane, stale: c.stale}
		row.ID = "" // listing never hands out session IDs
		if !c.Updated.IsZero() {
			row.Updated = c.Updated.UTC().Format(time.RFC3339)
		}
		home, ok := homes[c.Machine]
		if !ok {
			h, _ := s.lookupProjectDirHost(c.Machine)
			home, homes[c.Machine] = h.home, h.home
		}
		if dir, err := normalizeProjectDirIn(home, c.Cwd); err == nil {
			key := dir
			if c.Machine == "" {
				dir = canonicalDirFor(home, aliases, dir)
				k, ok := localKeys[dir]
				if !ok {
					// No hub roots, or a macOS background path: match as written.
					k = dir
					if len(byMachine[""]) > 0 && !shouldSkipMacOSBackgroundPath(home, dir) {
						if resolved, err := filepath.EvalSymlinks(dir); err == nil {
							k = canonicalDirFor(home, aliases, resolved)
						}
					}
					k = projectDirShortPath(k)
					localKeys[dir] = k
				}
				key = k
			}
			row.Cwd = tildeFor(home, dir)
			var best root
			for _, r := range byMachine[c.Machine] {
				if len(r.path) > len(best.path) && (key == r.path || strings.HasPrefix(key, r.prefix)) {
					best = r
				}
			}
			row.Automatic, row.Branch, row.bound = best.project, best.branch, best.bound
		}
		row.Project = row.Automatic
		if p, ok := manual[c.key()]; ok {
			row.Project, row.Manual = p, true
		} else if c.pin != nil {
			row.Project, row.Manual = *c.pin, true
		}
		rows = append(rows, row)
	}
	return rows
}

// loadSessionProjectOverrides maps each session's native key to its manual
// project, through its record; one since deleted reads as unclassified.
func loadSessionProjectOverrides(db *sql.DB) (map[sessionKey]string, error) {
	rows, err := db.Query(`SELECT s.kind, s.machine, s.native, coalesce(p.id, '') FROM project_session_overrides o
		JOIN sessions s ON s.id = o.sid LEFT JOIN projects p ON p.id = o.project`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[sessionKey]string{}
	for rows.Next() {
		var k sessionKey
		var p string
		if err := rows.Scan(&k[0], &k[1], &k[2], &p); err != nil {
			return nil, err
		}
		m[k] = p
	}
	return m, rows.Err()
}

// saveSessionProjectOverride files ref under project ("" = unclassified), or
// with project nil restores its automatic project. The existence check and
// the write are one statement, in the transaction that finds its record.
func saveSessionProjectOverride(db *sql.DB, ref SessionRef, project *string) error {
	k := ref.key()
	if project == nil {
		_, err := db.Exec(`DELETE FROM project_session_overrides WHERE sid = (SELECT id FROM sessions WHERE kind = ? AND machine = ? AND native = ?)`,
			k[0], k[1], k[2])
		return err
	}
	return inTx(db, func(tx *sql.Tx) error {
		sid, err := registerSession(tx, k)
		if err != nil {
			return err
		}
		res, err := tx.Exec(`INSERT INTO project_session_overrides (kind, machine, session, sid, project) SELECT ?, ?, ?, ?, ?
			WHERE ? = '' OR EXISTS (SELECT 1 FROM projects WHERE id = ?)
			ON CONFLICT (kind, machine, session) DO UPDATE SET sid = excluded.sid, project = excluded.project`,
			k[0], k[1], k[2], sid, *project, *project, *project)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return errHubProjectNotFound
		}
		return nil
	})
}

// superSetProjectSession files one session by hand: a project ID, "" for
// unclassified, or null to restore its automatic project. Calico's own
// sessions (calicoOwned) belong to no project and cannot be filed.
func (s *Server) superSetProjectSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionRef
		Project json.RawMessage `json:"project"`
	}
	if !decode(w, r, &req) {
		return
	}
	ref := SessionRef{Kind: strings.ToLower(req.Kind), Machine: req.Machine, Session: req.Session}
	var project *string
	if string(req.Project) != "null" {
		project = new(string)
		if json.Unmarshal(req.Project, project) != nil { // also when missing
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": `project must be a project ID, "" or null`})
			return
		}
	}
	if !tidySessionRef(&ref) || s.partialCodexRef(ref) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "kind, session and machine must name one agent session"})
		return
	}
	if owned, _, _ := s.calicoOwned(s.endedSessions()); project != nil && owned[ref.key()] {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "a Calico worker's session belongs to no project"})
		return
	}
	err := saveSessionProjectOverride(s.sup.db, ref, project)
	switch {
	case errors.Is(err, errHubProjectNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

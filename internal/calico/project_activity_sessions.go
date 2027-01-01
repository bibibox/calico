package calico

import (
	"database/sql"
	"log"
	"slices"
	"strings"
	"time"
)

// Project activity (docs/projects.md) keeps the latest objective metadata of
// each native session a GET of project sessions filed under a project: title,
// time, cwd, branch, project. No transcript, status or
// pane. Each GET writes only the rows that changed, and returns as recorded
// the sessions it no longer lists under a project that their manual override,
// or else the directory link that filed them automatically, still files under
// one, so they stay on the activity timeline; not those their app says were
// archived there, while it does. Rows once recorded for workers (worker = 1)
// stay stored but are never read.
//
// The time is the session's talk time (session_talk.go) once one was read,
// talked marking it: read anew it replaces the stored one, later or earlier,
// so times the apps' own metadata made too new are put right. A session with
// no talk time now keeps the one stored; else it has none. Rows stored before
// talk times keep their apps' times, unmarked, but are listed with none.

// recordProjectActivity saves rows' changes, rows taking their stored talk
// time where they have none now, and returns the recorded ones, less archived
// (by kind, machine and native id), with the talk times read now (talk). seen
// is when the GET began: an older GET never overwrites a newer one's row.
// Storage errors are only logged, so the list never fails on them. A zero
// seen projects records read-only, for output review membership checks.
func (s *Server) recordProjectActivity(seen time.Time, roots []projectRootInfo, manual map[sessionKey]string, rows, stored []projectSessionRow,
	talk map[sessionKey]time.Time, archived map[sessionKey]bool) []projectSessionRow {
	recorded := []projectSessionRow{}
	old := make(map[sessionKey]*projectSessionRow, len(stored))
	for i := range stored {
		old[stored[i].key()] = &stored[i]
	}
	listed := map[sessionKey]bool{}
	var changed, talked []projectSessionRow
	for i := range rows {
		r := &rows[i]
		if r.Project == "" || r.Session == "" {
			continue
		}
		k := r.key()
		listed[k] = true
		o := old[k]
		if !r.Talked && o != nil && o.Talked {
			r.Updated, r.Talked = o.Updated, true
		}
		w := *r
		w.Status, w.PaneID, w.talk, w.Archived = "", "", 0, false
		if o == nil || *o != w {
			changed = append(changed, w)
		}
	}
	linked := map[[3]string]bool{}
	for _, r := range roots {
		linked[[3]string{r.Machine, r.bound, r.Project}] = true
	}
	for _, r := range stored {
		k := r.key()
		if listed[k] {
			continue
		}
		if t, ok := talk[k]; ok {
			u := t.UTC().Format(time.RFC3339)
			if u != r.Updated || !r.Talked {
				talked = append(talked, projectSessionRow{SessionRef: r.SessionRef, Updated: u})
			}
			r.Updated, r.Talked, r.talk = u, true, t.UnixMilli()
		} else if !r.Talked {
			r.Updated = "" // its app's, from before talk times
		}
		// Filed as listing would now: the manual choice, else the automatic
		// project while the link that gave it still belongs to it.
		p, moved := manual[k]
		if r.Project, r.Manual = p, moved; !moved && linked[[3]string{r.Machine, r.bound, r.Automatic}] {
			r.Project = r.Automatic
		}
		if r.Project != "" && !archived[k] {
			recorded = append(recorded, r)
		}
	}
	if seen.IsZero() {
		return recorded
	}
	if err := saveProjectActivity(s.sup.db, seen.UnixNano(), changed); err != nil {
		log.Printf("project activity: %v", err)
	}
	if err := saveProjectTalk(s.sup.db, seen.UnixNano(), talked); err != nil {
		log.Printf("project activity: %v", err)
	}
	sortProjectRows(recorded)
	return recorded
}

// sortProjectRows puts rows newest first, as their RFC 3339 UTC times sort.
func sortProjectRows(rows []projectSessionRow) {
	slices.SortStableFunc(rows, func(a, b projectSessionRow) int { return strings.Compare(b.Updated, a.Updated) })
}

// loadProjectActivity reads every recorded personal session, newest first,
// each by its record.
func loadProjectActivity(db *sql.DB) ([]projectSessionRow, error) {
	return queryProjectActivity(db, false)
}

func queryProjectActivity(db *sql.DB, sidebar bool) ([]projectSessionRow, error) {
	query := `SELECT s.kind, s.machine, s.native, a.title, a.cwd, a.updated, a.project, a.automatic, a.manual, a.branch, a.bound, a.talked
		FROM project_activity_sessions a JOIN sessions s ON s.id = a.sid WHERE a.worker = 0`
	if !sidebar { // Only the timeline needs stored order. The sidebar looks up rows by key.
		query += ` ORDER BY a.updated DESC, s.kind, s.machine, s.native`
	}
	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []projectSessionRow
	for rows.Next() {
		var r projectSessionRow
		if err := rows.Scan(&r.Kind, &r.Machine, &r.Session, &r.Title, &r.Cwd, &r.Updated, &r.Project, &r.Automatic, &r.Manual,
			&r.Branch, &r.bound, &r.Talked); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// saveProjectActivity upserts rows in one transaction, each by its record,
// unless a GET begun after seen wrote them.
func saveProjectActivity(db *sql.DB, seen int64, rows []projectSessionRow) error {
	if len(rows) == 0 {
		return nil
	}
	return inTx(db, func(tx *sql.Tx) error {
		for _, r := range rows {
			k := r.key()
			sid, err := registerSession(tx, k)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO project_activity_sessions (kind, machine, session, sid, title, cwd, updated, project, automatic, manual,
				branch, worker, bound, seen, talked) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)
				ON CONFLICT (kind, machine, session) DO UPDATE SET sid = excluded.sid, title = excluded.title, cwd = excluded.cwd, updated = excluded.updated,
				project = excluded.project, automatic = excluded.automatic, manual = excluded.manual, branch = excluded.branch,
				worker = 0, bound = excluded.bound, seen = excluded.seen, talked = excluded.talked WHERE excluded.seen >= seen`,
				k[0], k[1], k[2], sid, r.Title, r.Cwd, r.Updated, r.Project, r.Automatic, r.Manual, r.Branch, r.bound, seen, r.Talked); err != nil {
				return err
			}
		}
		return nil
	})
}

// saveProjectTalk stores recorded rows' talk times read anew, and nothing
// else of them, unless a GET begun after seen wrote them.
func saveProjectTalk(db *sql.DB, seen int64, rows []projectSessionRow) error {
	if len(rows) == 0 {
		return nil
	}
	return inTx(db, func(tx *sql.Tx) error {
		for _, r := range rows {
			k := r.key()
			if _, err := tx.Exec(`UPDATE project_activity_sessions SET updated = ?, talked = 1, seen = ?
				WHERE sid = (SELECT id FROM sessions WHERE kind = ? AND machine = ? AND native = ?) AND worker = 0 AND seen <= ?`,
				r.Updated, seen, k[0], k[1], k[2], seen); err != nil {
				return err
			}
		}
		return nil
	})
}

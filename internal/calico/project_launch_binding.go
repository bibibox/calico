package calico

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"
)

// A session started from a project (project_launch.go) is kept under its
// pane's unique agent name, with the ID it was given at once (sid,
// session_index_bind.go). Until it has a native session, the live pane on that
// ID lists with no session. Its native session binds it, once (bindSession):
// a later /new in the pane is a session of its own, not the launch's. A launch
// with no directory is filed under its project when first bound, or when
// recorded if bound by then, and never again, so a manual move or restore
// holds; one with a directory goes by it. A pane or a session is a launch's
// by its ID alone, never by its name.

// A title typed at launch (older pages) is kept but never shown: the
// session goes by its agent's own title.
type projectLaunch struct {
	sid, kind, machine, cwd, project string
	manual                           bool
	session                          string // its native session, once bound
	created                          time.Time
}

// recordProjectLaunch remembers session sid just started from project ("" =
// unclassified); manual: no directory was chosen.
func recordProjectLaunch(db *sql.DB, sid, name, pane, kind, machine, cwd, title, project string, manual bool) error {
	return inTx(db, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO project_launches (name, pane, kind, machine, cwd, title, project, manual, created_at, sid)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, name, pane, strings.ToLower(kind), machine, cwd, title, project, manual, time.Now().Unix(), sid); err != nil || !manual {
			return err
		}
		_, err := tx.Exec(`INSERT OR IGNORE INTO project_session_overrides (kind, machine, session, sid, project)
			SELECT kind, machine, native, id, ? FROM sessions WHERE id = ? AND native IS NOT NULL`, project, sid)
		return err
	})
}

// loadProjectLaunches reads launches in insertion order, restricted to sids
// when given. A project since deleted reads "".
func loadProjectLaunches(db *sql.DB, sids ...string) ([]projectLaunch, error) {
	query := `SELECT coalesce(l.sid, ''), l.kind, l.machine, l.cwd, coalesce(p.id, ''), l.manual, coalesce(s.native, ''), l.created_at
		FROM project_launches l LEFT JOIN projects p ON p.id = l.project LEFT JOIN sessions s ON s.id = l.sid`
	var args []any
	if len(sids) > 0 {
		raw, err := json.Marshal(sids)
		if err != nil {
			return nil, err
		}
		query += ` WHERE l.sid IN (SELECT value FROM json_each(?))`
		args = append(args, string(raw))
	}
	rows, err := db.Query(query+` ORDER BY l.rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []projectLaunch
	for rows.Next() {
		var l projectLaunch
		var at int64
		if err := rows.Scan(&l.sid, &l.kind, &l.machine, &l.cwd, &l.project, &l.manual, &l.session, &at); err != nil {
			return nil, err
		}
		l.created = time.Unix(at, 0)
		out = append(out, l)
	}
	return out, rows.Err()
}

// withProjectLaunches returns cands with each launch's live pane on its
// session, and a row with no session but the launch's ID, titled by its
// pane's agent if at all, for each launch whose live pane has none yet.
// Listing binds nothing.
func (s *Server) withProjectLaunches(panes []AgentView, cands []projectCandidate) ([]projectCandidate, error) {
	live := map[string]AgentView{}
	for _, a := range panes {
		if a.IsAgent && a.SID != "" {
			live[a.SID] = a
		}
	}
	if len(live) == 0 {
		return cands, nil
	}
	launches, err := loadProjectLaunches(s.sup.db, slices.Collect(maps.Keys(live))...)
	if err != nil || len(launches) == 0 {
		return cands, err
	}
	at := map[sessionKey]int{}
	for i, c := range cands {
		at[c.key()] = i
	}
	n := len(cands)
	for _, l := range launches {
		a := live[l.sid]
		switch {
		case l.session != "":
			if i, found := at[newSessionKey(l.kind, l.session, l.machine)]; found {
				cands[i].pane = a.PaneID
			}
		case a.Session == "": // listed by its native session once bound
			title := a.Topic
			if isDirtyTerminalTitle(title) {
				title = ""
			}
			c := projectCandidate{SessionRef: SessionRef{SID: l.sid, Title: title, Kind: l.kind, Machine: l.machine, Cwd: cmp.Or(a.Cwd, l.cwd)},
				Updated: l.created, Status: candidateStatus(a.Status), pane: a.PaneID}
			if t := cmp.Or(a.Updated, a.CreatedAt); t != nil {
				c.Updated = *t
			}
			if l.manual {
				c.pin = &l.project
			}
			cands = append(cands, c)
		}
	}
	if len(cands) > n { // only new rows with no session are out of order
		slices.SortStableFunc(cands, func(a, b projectCandidate) int { return b.Updated.Compare(a.Updated) })
	}
	return cands, nil
}

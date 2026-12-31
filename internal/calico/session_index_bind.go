package calico

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// A session Calico starts or resumes gets its ID (sid) before it runs, given
// out at once (reserveSession): its native one's record, when that is known,
// else a record of its kind and machine holding no native id yet. Either is
// launched: its ID holds for good. Its native id binds it, once
// (bindSession). A record the Hub found that native session by before then (a
// scan, a session ID, project activity, deliveries, a run) is merged into the
// launched one in that transaction: all that pointed at it points at the
// launched one, which keeps any title or cwd it lacked, and the found one's ID
// is kept only as its alias, for the page to know it by (sessionIdentities),
// never followed. One native session of a kind on a machine has one record.

var (
	errNoSessionRecord  = errors.New("no such session")
	errSessionElsewhere = errors.New("the session is of another kind or machine")
)

// reserveSession is the ID of a session about to start or resume, kind
// k[0] on machine k[1]: with native id k[2] its record's, made if there is
// none, else a new one's holding no native id until bindSession.
func reserveSession(db *sql.DB, k sessionKey) (string, error) {
	if k[0] == "" {
		return "", errNoNativeSession
	}
	var id string
	err := db.QueryRow(`INSERT INTO sessions (id, kind, machine, native, launched) VALUES (?, ?, ?, nullif(?, ''), 1)
		ON CONFLICT (kind, machine, native) DO UPDATE SET launched = 1 RETURNING id`, randomToken()[:16], k[0], k[1], k[2]).Scan(&id)
	return id, err
}

// bindSession binds session sid to native key k in tx and returns its ID:
// sid's, unless sid is "" (found by k alone, made if there is none), sid's
// record has another native id already (a /new or a fork in its pane: k is a
// session of its own, sid's never changes), or k's record was launched
// already (the same session resumed again: that one's, and sid its alias).
// Binding sid first files it under the project its launch chose by hand,
// unless it was filed by hand already. A sid of another kind or machine than
// k's, or none, is refused.
func bindSession(tx *sql.Tx, sid string, k sessionKey) (string, error) {
	if k[0] == "" || k[2] == "" {
		return "", errNoNativeSession
	}
	if sid == "" {
		return registerSession(tx, k)
	}
	var kind, machine string
	var native sql.NullString
	err := tx.QueryRow(`SELECT kind, machine, native FROM sessions WHERE id = ?`, sid).Scan(&kind, &machine, &native)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", fmt.Errorf("%w: %s", errNoSessionRecord, sid)
	case err != nil:
		return "", err
	case kind != k[0] || machine != k[1]:
		return "", errSessionElsewhere
	case native.Valid && native.String == k[2]:
		return sid, nil
	case native.Valid:
		return registerSession(tx, k)
	}
	keep, gone, launched := sid, "", false
	err = tx.QueryRow(`SELECT id, launched FROM sessions WHERE kind = ? AND machine = ? AND native = ?`, k[0], k[1], k[2]).Scan(&gone, &launched)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if launched {
		keep, gone = gone, sid
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO project_session_overrides (kind, machine, session, sid, project)
		SELECT ?, ?, ?, ?, project FROM project_launches WHERE sid = ? AND manual`, k[0], k[1], k[2], keep, sid); err != nil {
		return "", err
	}
	if gone != "" {
		if err := mergeSession(tx, gone, keep); err != nil {
			return "", err
		}
	}
	if keep == sid {
		if _, err := tx.Exec(`UPDATE sessions SET native = ? WHERE id = ?`, k[2], sid); err != nil {
			return "", err
		}
	}
	return keep, nil
}

// mergeSession makes all that points at record gone point at keep, in tx:
// gone's ID stays only as an alias of keep's, and keep takes gone's title and
// cwd where it has none.
func mergeSession(tx *sql.Tx, gone, keep string) error {
	tables := []string{"session_bindings", "session_aliases", "project_launch_ops"}
	for _, t := range sessionIndexed {
		tables = append(tables, t.table)
	}
	for _, t := range tables {
		if _, err := tx.Exec(`UPDATE `+t+` SET sid = ? WHERE sid = ?`, keep, gone); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE project_output_versions SET owner = ? WHERE owner = ?`, keep, gone); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO session_aliases (alias, sid) VALUES (?, ?)`, gone, keep); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sessions SET title = coalesce(nullif(title, ''), (SELECT title FROM sessions WHERE id = ?1)),
		cwd = coalesce(nullif(cwd, ''), (SELECT cwd FROM sessions WHERE id = ?1)) WHERE id = ?2`, gone, keep); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM sessions WHERE id = ?`, gone)
	return err
}

// discardSession drops the record reserveSession made for a session that
// failed to start, as long as it holds no native id.
func discardSession(db *sql.DB, sid string) error {
	_, err := db.Exec(`DELETE FROM sessions WHERE id = ? AND native IS NULL`, sid)
	return err
}

// sessionIdentities is the ID of each of keys with a kind and a native id,
// those known read at once, the rest made, and each such ID's aliases, oldest
// first, for those that have any.
func sessionIdentities(db *sql.DB, keys []sessionKey) (map[sessionKey]string, map[string][]string, error) {
	return readSessionIdentities(db, keys, nil)
}

// staleOnly are those of keys no copy but a stale one names (stale[i] for
// keys[i]): their records are read, never made. nil for none.
func staleOnly(keys []sessionKey, stale []bool) map[sessionKey]bool {
	var only map[sessionKey]bool
	for i, k := range keys {
		if stale[i] {
			if only == nil {
				only = map[sessionKey]bool{}
			}
			only[k] = true
		}
	}
	for i, k := range keys {
		if !stale[i] {
			delete(only, k)
		}
	}
	return only
}

// readSessionIdentities is sessionIdentities making none for those of keys
// in readOnly (staleOnly): each has its ID only if known.
func readSessionIdentities(db *sql.DB, keys []sessionKey, readOnly map[sessionKey]bool) (map[sessionKey]string, map[string][]string, error) {
	ids, aliases := make(map[sessionKey]string, len(keys)), map[string][]string{}
	// One flat list per agent kind and machine lets SQLite probe the unique
	// index directly. Return the position instead of decoding each triple
	// again and copying three strings back across the database boundary.
	groups := make(map[[2]string][]string)
	asked := make(map[sessionKey]bool, len(keys))
	for _, k := range keys {
		if k[0] != "" && k[2] != "" && !asked[k] {
			asked[k] = true
			group := [2]string{k[0], k[1]}
			groups[group] = append(groups[group], k[2])
		}
	}
	if len(groups) == 0 {
		return ids, aliases, nil
	}
	err := inTx(db, func(tx *sql.Tx) error {
		for group, native := range groups {
			b, err := json.Marshal(native)
			if err != nil {
				return err
			}
			rs, err := tx.Query(`SELECT j.key, s.id, a.alias FROM json_each(?) j
				JOIN sessions s ON s.kind = ? AND s.machine = ? AND s.native = j.value
				LEFT JOIN session_aliases a ON a.sid = s.id ORDER BY a.rowid`, string(b), group[0], group[1])
			if err != nil {
				return err
			}
			for rs.Next() {
				var i int
				var id string
				var alias sql.NullString
				if err := rs.Scan(&i, &id, &alias); err != nil {
					rs.Close()
					return err
				}
				ids[sessionKey{group[0], group[1], native[i]}] = id
				if alias.Valid {
					aliases[id] = append(aliases[id], alias.String)
				}
			}
			rs.Close()
			if err := rs.Err(); err != nil {
				return err
			}
		}
		var add *sql.Stmt
		var err error
		for k := range asked {
			if ids[k] != "" || readOnly[k] {
				continue
			}
			if add == nil {
				if add, err = tx.Prepare(`INSERT INTO sessions (id, kind, machine, native) VALUES (?, ?, ?, ?)`); err != nil {
					return err
				}
				defer add.Close()
			}
			id := randomToken()[:16]
			if _, err := add.Exec(id, k[0], k[1], k[2]); err != nil {
				return err
			}
			ids[k] = id
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return ids, aliases, nil
}

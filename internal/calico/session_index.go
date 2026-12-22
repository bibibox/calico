package calico

import (
	"database/sql"
	"errors"
	"slices"
)

// The sessions index gives every agent session the Hub keeps anything about
// one record: an internal ID, opaque and never a session ID like s456, and its
// native key, unique. Session IDs (session_ids), worker runs, a project
// launch's bound session and a session's project choice, activity and
// deliveries point at their record by its ID (sid), found or made by native
// key in the transaction of their own write, and are read back through it.
// History, reminders and the sessions Calico owns compare by the same native
// key. The kind, machine and session columns those tables keep are what each
// row was written with: kept for the record and to migrate, never read for
// identity. A session started or resumed has its record (launched) before its
// native id is known, if it is not yet (session_index_bind.go).

// sessionKey is a session's native key: its canonical kind, its machine ("" =
// the hub computer, else the ID the node is paired as) and its full native id.
type sessionKey = [3]string

func newSessionKey(kind, session, machine string) sessionKey {
	return sessionKey{canonicalSessionKind(kind), machine, session}
}

func (r SessionRef) key() sessionKey { return newSessionKey(r.Kind, r.Session, r.Machine) }

func (e *Ended) key() sessionKey { return newSessionKey(e.Kind, e.Session, e.Machine) }

// workerNativeKey is the session a worker run is on, on the machine it runs on.
func workerNativeKey(w *Worker) sessionKey {
	return newSessionKey(w.Kind, w.Session, workerMachineID(w))
}

var errNoNativeSession = errors.New("kind and session must name one agent session")

// registerSession is the ID of k's record, made when there is none. Call it in
// the transaction of the write that needs it: the database has one
// connection, so a statement outside that transaction would wait on it.
func registerSession(tx *sql.Tx, k sessionKey) (string, error) {
	if k[0] == "" || k[2] == "" {
		return "", errNoNativeSession
	}
	var id string
	err := tx.QueryRow(`SELECT id FROM sessions WHERE kind = ? AND machine = ? AND native = ?`, k[0], k[1], k[2]).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		id = randomToken()[:16]
		_, err = tx.Exec(`INSERT INTO sessions (id, kind, machine, native) VALUES (?, ?, ?, ?)`, id, k[0], k[1], k[2])
	}
	return id, err
}

// inTx runs f in one transaction, committed when f returns nil.
func inTx(db *sql.DB, f func(*sql.Tx) error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// sessionIndexed are the tables whose rows point at a record by sid. unique:
// one row a record, so the row bound takes the canonical kind, and a write by
// native key (canonical) finds it.
var sessionIndexed = []struct {
	table  string
	unique bool
}{
	{"session_ids", false}, // an older kind alias's ID and the canonical one's name one record
	{"worker_runs", false},
	{"project_launches", false},
	{"project_session_overrides", true},
	{"project_activity_sessions", true},
	{"project_session_deliveries", true},
}

// migrateSessionIndex makes the index, in one transaction, for each table of
// sessionIndexed that has no sid yet (a table made afresh too), once a table:
// its rows are bound to their native keys' records. The sessions only JSON
// kept get their records when session_ids gains its sid, not again. A row of a
// unique table whose record another row there holds already (kinds that read
// alike) keeps its own key and no sid: kept, never bound later. Session IDs
// keep their numbers, and their record the title and cwd of the latest that
// has them.
func migrateSessionIndex(db *sql.DB) error {
	return inTx(db, func(tx *sql.Tx) error {
		for _, t := range sessionIndexed {
			var done int
			if err := tx.QueryRow(`SELECT count(*) FROM pragma_table_info(?) WHERE name = 'sid'`, t.table).Scan(&done); err != nil {
				return err
			}
			if done > 0 {
				continue
			}
			if t.table == "session_ids" {
				if err := registerKeptSessions(tx); err != nil {
					return err
				}
			}
			idx := `CREATE INDEX `
			if t.unique {
				idx = `CREATE UNIQUE INDEX `
			}
			if _, err := tx.Exec(`ALTER TABLE ` + t.table + ` ADD COLUMN sid TEXT`); err != nil {
				return err
			}
			if _, err := tx.Exec(idx + t.table + `_sid ON ` + t.table + `(sid)`); err != nil {
				return err
			}
			if err := bindSessionRows(tx, t.table, t.unique); err != nil {
				return err
			}
		}
		return nil
	})
}

func bindSessionRows(tx *sql.Tx, table string, unique bool) error {
	type row struct {
		rowid      int64
		kind       string
		key        sessionKey
		title, cwd string
	}
	meta := `'', ''`
	if table == "session_ids" {
		meta = `title, cwd`
	}
	rs, err := tx.Query(`SELECT rowid, kind, machine, session, ` + meta + ` FROM ` + table + ` WHERE sid IS NULL AND session != '' ORDER BY rowid`)
	if err != nil {
		return err
	}
	var rows []row
	for rs.Next() {
		var r row
		if err := rs.Scan(&r.rowid, &r.kind, &r.key[1], &r.key[2], &r.title, &r.cwd); err != nil {
			rs.Close()
			return err
		}
		r.key[0] = canonicalSessionKind(r.kind)
		rows = append(rows, r)
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return err
	}
	if unique { // a row already of the canonical kind first: an alias's never takes its record
		slices.SortStableFunc(rows, func(a, b row) int {
			switch ca, cb := a.kind == a.key[0], b.kind == b.key[0]; {
			case ca == cb:
				return 0
			case ca:
				return -1
			}
			return 1
		})
	}
	for _, r := range rows {
		if r.key[0] == "" {
			continue // no kind: no native key to bind
		}
		sid, err := registerSession(tx, r.key)
		if err != nil {
			return err
		}
		q, args := `UPDATE `+table+` SET sid = ? WHERE rowid = ?`, []any{sid, r.rowid}
		if unique {
			q, args = `UPDATE OR IGNORE `+table+` SET sid = ?, kind = ? WHERE rowid = ?`, []any{sid, r.key[0], r.rowid}
		}
		if _, err := tx.Exec(q, args...); err != nil {
			return err
		}
		if r.title != "" || r.cwd != "" {
			if _, err := tx.Exec(`UPDATE sessions SET title = coalesce(nullif(?, ''), title), cwd = coalesce(nullif(?, ''), cwd) WHERE id = ?`,
				r.title, r.cwd, sid); err != nil {
				return err
			}
		}
	}
	return nil
}

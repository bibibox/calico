package calico

import (
	"database/sql"
	"encoding/json"
	"strings"
)

// registerKeptSessions registers the sessions the hub kept only as JSON
// before the index: those workers run on, the history, reminders, forks and
// their origins, and the session references of entries. migrateSessionIndex
// calls it once, in the transaction that makes the index; from then on each
// registers what it writes. The JSON and the session IDs stay as they are; a
// part malformed, or without kind or session, names none.
func registerKeptSessions(tx *sql.Tx) error {
	rs, err := tx.Query(`SELECT 'worker', coalesce(data, '') FROM workers
		UNION ALL SELECT k, coalesce(v, '') FROM kv WHERE k IN (?, ?, ?)
		UNION ALL SELECT DISTINCT 'ref', r.value FROM entries e, json_each(CASE WHEN json_valid(e.data) THEN
			CASE json_type(e.data, '$.session_refs') WHEN 'array' THEN json_extract(e.data, '$.session_refs') END END) r
		WHERE r.type = 'object'`, "ended_sessions", sessionRemindersKVKey, "forked_sessions")
	if err != nil {
		return err
	}
	var keys []sessionKey
	for rs.Next() {
		var from, v string
		if err := rs.Scan(&from, &v); err != nil {
			rs.Close()
			return err
		}
		switch from {
		case "worker":
			var w Worker
			if json.Unmarshal([]byte(v), &w) == nil {
				keys = append(keys, workerNativeKey(&w))
			}
		case "ref":
			keys = append(keys, refSessionKey([]byte(v)))
		default:
			keys = append(keys, kvSessionKeys(from, []byte(v))...)
		}
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return err
	}
	return registerSessionKeys(tx, keys)
}

// refSessionKey is the native key a JSON object gives by its kind, machine and
// session; zero when raw is malformed.
func refSessionKey(raw []byte) sessionKey {
	var r struct{ Kind, Machine, Session string }
	if json.Unmarshal(raw, &r) != nil {
		return sessionKey{}
	}
	return newSessionKey(r.Kind, r.Session, r.Machine)
}

// kvSessionKeys are the sessions kv value v of k names: the history's and the
// reminders' by kind, machine and session; each fork, on this computer, by
// its key "kind:session" and by its origin. Parts malformed name none.
func kvSessionKeys(k string, v []byte) []sessionKey {
	var keys []sessionKey
	switch k {
	case "ended_sessions", sessionRemindersKVKey:
		var list []json.RawMessage
		if json.Unmarshal(v, &list) == nil {
			for _, raw := range list {
				keys = append(keys, refSessionKey(raw))
			}
		}
	case "forked_sessions":
		var forks map[string]json.RawMessage
		if json.Unmarshal(v, &forks) == nil {
			for fork, origin := range forks {
				kind, session, _ := strings.Cut(fork, ":")
				keys = append(keys, newSessionKey(kind, session, ""), refSessionKey(origin))
			}
		}
	}
	return keys
}

// registerSessionKeys registers those of keys with a kind and a session that
// have no record yet, found in one lookup; the rest are left be.
func registerSessionKeys(tx *sql.Tx, keys []sessionKey) error {
	if len(keys) == 0 {
		return nil
	}
	b, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	rs, err := tx.Query(`SELECT DISTINCT kind, machine, native FROM (SELECT json_extract(value, '$[0]') kind,
			json_extract(value, '$[1]') machine, json_extract(value, '$[2]') native FROM json_each(?)) k
		WHERE kind <> '' AND native <> '' AND NOT EXISTS (SELECT 1 FROM sessions s
			WHERE s.kind = k.kind AND s.machine = k.machine AND s.native = k.native)`, string(b))
	if err != nil {
		return err
	}
	var fresh []sessionKey
	for rs.Next() {
		var k sessionKey
		if err := rs.Scan(&k[0], &k[1], &k[2]); err != nil {
			rs.Close()
			return err
		}
		fresh = append(fresh, k)
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return err
	}
	for _, k := range fresh {
		if _, err := registerSession(tx, k); err != nil {
			return err
		}
	}
	return nil
}

// saveKVSessions writes kv k = v, JSON kvSessionKeys reads, and in the same
// transaction registers the sessions it names that have no record yet: the
// JSON stays what is kept, and the index has each session from its first save
// on.
func saveKVSessions(db *sql.DB, k, v string) error {
	if db == nil {
		return nil
	}
	return inTx(db, func(tx *sql.Tx) error {
		if _, err := tx.Exec(upsertKVSQL, k, v); err != nil {
			return err
		}
		return registerSessionKeys(tx, kvSessionKeys(k, []byte(v)))
	})
}

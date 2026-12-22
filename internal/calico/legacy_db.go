package calico

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	// legacyMarkerKey is written to kv once legacy identifiers have been migrated.
	legacyMarkerKey = "migrated_legacy_names"
)

var legacyRouterJSON = json.RawMessage(`"` + routerName + `"`)

// legacyField names one JSON string to rename. If arr is set, path applies to each element of that array.
type legacyField struct{ table, col, arr, path, from, to string }

// migrateLegacyNames renames exact legacy router identifiers in one transaction, once per database.
func migrateLegacyNames(db *sql.DB) (err error) {
	// Read the marker before any INSERT so already-migrated databases never compile kv insert triggers.
	switch e := db.QueryRow(`SELECT 1 FROM kv WHERE k=?`, legacyMarkerKey).Scan(new(int)); e {
	case nil:
		return nil
	case sql.ErrNoRows:
	default:
		return e
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Claiming the marker first takes the write lock and turns later runs into no-ops.
	res, err := tx.Exec(`INSERT OR IGNORE INTO kv(k,v) VALUES(?,'1')`, legacyMarkerKey)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return tx.Rollback()
	}
	var one int
	switch e := tx.QueryRow(`SELECT 1 FROM workers WHERE name=?`, routerName).Scan(&one); e {
	case nil:
		return fmt.Errorf("legacy worker named %q conflicts with the reserved router name. Rename it first", routerName)
	case sql.ErrNoRows:
	default:
		return e
	}
	from, to := legacyName, routerName
	title := func(s string) string { return strings.ToUpper(s[:1]) + s[1:] }
	for _, f := range []legacyField{
		{"entries", "data", "", "$.role", from, to},
		{"entries", "data", "", "$.ref", from, to},
		{"entries", "data", "", "$.re.who", title(from), title(to)},
		{"entries", "data", "$.reactions", ".by", from, to},
		{"triggers", "data", "", "$.from", from, to},
		{"triggers", "data", "$.targets", "", from, to},
		{"workers", "data", "", "$.created_by", from, to},
		{"timers", "data", "", "$.owner", from, to},
		{"search_docs", "route_json", "", "$.role", from, to},
	} {
		if err = f.apply(tx); err != nil {
			return fmt.Errorf("migrate legacy names in %s %s%s: %w", f.table, f.arr, f.path, err)
		}
	}
	if err = migrateLegacyKV(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (f legacyField) apply(tx *sql.Tx) error {
	if f.arr == "" {
		_, err := tx.Exec(fmt.Sprintf(`UPDATE %[1]s SET %[2]s=json_set(%[2]s,'%[3]s',?)
			WHERE CASE WHEN json_valid(%[2]s) THEN json_extract(%[2]s,'%[3]s')=? END`,
			f.table, f.col, f.path), f.to, f.from)
		return err
	}
	// Each pass renames one matching array element per row; repeat until none remain.
	q := fmt.Sprintf(`UPDATE %[1]s SET %[2]s=json_set(%[2]s,
		(SELECT j.fullkey||'%[4]s' FROM json_each(%[1]s.%[2]s,'%[3]s') j
		 WHERE typeof(j.key)='integer' AND json_extract(%[1]s.%[2]s,j.fullkey||'%[4]s')=? LIMIT 1),?)
		WHERE rowid IN (SELECT t.rowid FROM %[1]s t,
		 json_each(CASE WHEN json_valid(t.%[2]s) THEN t.%[2]s END,'%[3]s') j
		 WHERE typeof(j.key)='integer' AND json_extract(t.%[2]s,j.fullkey||'%[4]s')=?)`,
		f.table, f.col, f.arr, f.path)
	for {
		res, err := tx.Exec(q, f.from, f.to, f.from)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
	}
}

func migrateLegacyKV(tx *sql.Tx) error {
	for _, k := range []string{"hub_binding", "agent_names", "ended_sessions"} {
		var v string
		err := tx.QueryRow(`SELECT v FROM kv WHERE k=? AND v IS NOT NULL`, k).Scan(&v)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		nv, err := legacyFixKV(k, v)
		if err != nil {
			return fmt.Errorf("migrate kv %s: %w", k, err)
		}
		if nv != v {
			if _, err := tx.Exec(`UPDATE kv SET v=? WHERE k=?`, nv, k); err != nil {
				return err
			}
		}
	}
	return nil
}

// legacyFixKV returns v with legacy names renamed. Invalid or unexpected JSON is returned unchanged.
func legacyFixKV(k, v string) (string, error) {
	var out any
	switch k {
	case "hub_binding":
		var m map[string]json.RawMessage
		oldK, newK := legacyName+"_home", routerName+"_home"
		if json.Unmarshal([]byte(v), &m) != nil || m[oldK] == nil {
			return v, nil
		}
		if cur, ok := m[newK]; ok && !bytes.Equal(cur, m[oldK]) {
			return "", fmt.Errorf("%s and %s disagree", oldK, newK)
		} else if !ok {
			m[newK] = m[oldK]
		}
		delete(m, oldK)
		out = m
	case "agent_names":
		var m map[string]json.RawMessage
		if json.Unmarshal([]byte(v), &m) != nil {
			return v, nil
		}
		n := 0
		for pane, name := range m {
			switch legacyStr(name) {
			case routerName:
				return "", fmt.Errorf("pane %s already uses reserved name %q", pane, routerName)
			case legacyName:
				m[pane] = legacyRouterJSON
				n++
			}
		}
		if n == 0 {
			return v, nil
		}
		out = m
	case "ended_sessions":
		var a []json.RawMessage
		if json.Unmarshal([]byte(v), &a) != nil {
			return v, nil
		}
		n := 0
		for i, raw := range a {
			var m map[string]json.RawMessage
			if json.Unmarshal(raw, &m) != nil || !legacyRename(m, "name", "created_by") {
				continue
			}
			s, err := legacyEncode(m)
			if err != nil {
				return "", err
			}
			a[i] = json.RawMessage(s)
			n++
		}
		if n == 0 {
			return v, nil
		}
		out = a
	default:
		return v, nil
	}
	return legacyEncode(out)
}

func legacyRename(m map[string]json.RawMessage, keys ...string) (changed bool) {
	for _, k := range keys {
		if legacyStr(m[k]) == legacyName {
			m[k], changed = legacyRouterJSON, true
		}
	}
	return changed
}

func legacyStr(raw json.RawMessage) (s string) {
	json.Unmarshal(raw, &s)
	return s
}

func legacyEncode(v any) (string, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return strings.TrimSuffix(b.String(), "\n"), err
}

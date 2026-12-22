package calico

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

var legacyTitle = strings.ToUpper(legacyName[:1]) + legacyName[1:]

func newLegacyDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1) // one connection keeps one in-memory database
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		`CREATE TABLE kv(k TEXT PRIMARY KEY, v TEXT)`,
		`CREATE TABLE entries(id TEXT PRIMARY KEY, data TEXT)`,
		`CREATE TABLE triggers(id TEXT PRIMARY KEY, data TEXT)`,
		`CREATE TABLE workers(name TEXT PRIMARY KEY, data TEXT)`,
		`CREATE TABLE timers(id TEXT PRIMARY KEY, data TEXT)`,
		`CREATE TABLE search_docs(doc_id TEXT, route_json TEXT)`,
	} {
		legacyExec(t, db, q)
	}
	return db
}

func legacyExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func legacyOne(t *testing.T, db *sql.DB, q string, args ...any) (s string) {
	t.Helper()
	if err := db.QueryRow(q, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return s
}

func TestMigrateLegacyNames(t *testing.T) {
	db := newLegacyDB(t)
	cols := map[string][2]string{
		"kv": {"k", "v"}, "entries": {"id", "data"}, "triggers": {"id", "data"},
		"workers": {"name", "data"}, "timers": {"id", "data"}, "search_docs": {"doc_id", "route_json"},
	}
	rows := []struct{ table, key, before, after string }{ // empty after means unchanged
		{"kv", "hub_binding",
			`{"` + legacyName + `_home":"/u/.` + legacyName + `","nonce":12345678901234567890,"sig":"h1","zz":{"b":[1,2.50]}}`,
			`{"calico_home":"/u/.` + legacyName + `","nonce":12345678901234567890,"sig":"h1","zz":{"b":[1,2.50]}}`},
		{"kv", "agent_names", `{"%1":"` + legacyName + `","%2":"w1"}`, `{"%1":"calico","%2":"w1"}`},
		{"kv", "ended_sessions",
			`[{"created_by":"` + legacyName + `","name":"` + legacyName + `","note":"` + legacyName + `"},{"created_by":"` + legacyName + `","name":"w2"},"` + legacyName + `"]`,
			`[{"created_by":"calico","name":"calico","note":"` + legacyName + `"},{"created_by":"calico","name":"w2"},"` + legacyName + `"]`},
		{"kv", "settings", `{"name":"` + legacyName + `"}`, ""},
		{"entries", "e1",
			`{"role":"` + legacyName + `","ref":"` + legacyName + `","text":"` + legacyName + ` ` + legacyTitle + `","re":{"who":"` + legacyTitle + `","text":"` + legacyName + `"},"reactions":[{"by":"` + legacyName + `","e":"+1"},{"by":"u"},{"by":"` + legacyName + `"}],"opts":["` + legacyName + `"],"file":"/u/.` + legacyName + `/a.png","big":12345678901234567890}`,
			`{"role":"calico","ref":"calico","text":"` + legacyName + ` ` + legacyTitle + `","re":{"who":"Calico","text":"` + legacyName + `"},"reactions":[{"by":"calico","e":"+1"},{"by":"u"},{"by":"calico"}],"opts":["` + legacyName + `"],"file":"/u/.` + legacyName + `/a.png","big":12345678901234567890}`},
		{"entries", "e2", `{"role":"` + legacyTitle + `","ref":"` + legacyName + `2","who":"` + legacyName + `","reactions":{"a":{"by":"` + legacyName + `"}}}`, ""},
		{"entries", "e3", legacyName, ""},
		{"entries", "e4",
			`{"role":"` + legacyName + `","re":"` + legacyTitle + `","reactions":["` + legacyName + `",{"by":"` + legacyName + `"}]}`,
			`{"role":"calico","re":"` + legacyTitle + `","reactions":["` + legacyName + `",{"by":"calico"}]}`},
		{"triggers", "t1",
			`{"from":"` + legacyName + `","targets":["w1","` + legacyName + `","` + legacyName + `"],"task":"ask ` + legacyName + `"}`,
			`{"from":"calico","targets":["w1","calico","calico"],"task":"ask ` + legacyName + `"}`},
		{"workers", "w1", `{"created_by":"` + legacyName + `","task":"` + legacyName + `"}`, `{"created_by":"calico","task":"` + legacyName + `"}`},
		{"timers", "tm1", `{"owner":"` + legacyName + `","text":"` + legacyName + `"}`, `{"owner":"calico","text":"` + legacyName + `"}`},
		{"search_docs", "d1", `{"role":"` + legacyName + `","path":"/u/.` + legacyName + `"}`, `{"role":"calico","path":"/u/.` + legacyName + `"}`},
	}
	for _, r := range rows {
		c := cols[r.table]
		legacyExec(t, db, fmt.Sprintf(`INSERT INTO %s(%s,%s) VALUES(?,?)`, r.table, c[0], c[1]), r.key, r.before)
	}
	for range 2 { // the second run must be a no-op
		if err := migrateLegacyNames(db); err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			c := cols[r.table]
			want := r.after
			if want == "" {
				want = r.before
			}
			got := legacyOne(t, db, fmt.Sprintf(`SELECT %s FROM %s WHERE %s=?`, c[1], r.table, c[0]), r.key)
			if got != want {
				t.Errorf("%s/%s:\n got %s\nwant %s", r.table, r.key, got, want)
			}
		}
	}
	// The marker keeps later runs from rescanning or touching post-upgrade data.
	legacyExec(t, db, `INSERT INTO timers VALUES('late','{"owner":"`+legacyName+`"}')`)
	if err := migrateLegacyNames(db); err != nil {
		t.Fatal(err)
	}
	if got := legacyOne(t, db, `SELECT data FROM timers WHERE id='late'`); got != `{"owner":"`+legacyName+`"}` {
		t.Errorf("late timer rewritten: %s", got)
	}
}

func TestMigrateLegacyNamesEmpty(t *testing.T) {
	db := newLegacyDB(t)
	for range 2 {
		if err := migrateLegacyNames(db); err != nil {
			t.Fatal(err)
		}
	}
	if got := legacyOne(t, db, `SELECT group_concat(k) FROM kv`); got != legacyMarkerKey {
		t.Errorf("kv keys = %q, want only marker", got)
	}
}

func TestMigrateLegacyNamesConflicts(t *testing.T) {
	for name, q := range map[string]string{
		"worker":  `INSERT INTO workers VALUES('calico','{}')`,
		"pane":    `INSERT INTO kv VALUES('agent_names','{"%1":"` + legacyName + `","%2":"calico"}')`,
		"binding": `INSERT INTO kv VALUES('hub_binding','{"calico_home":"/new","` + legacyName + `_home":"/old"}')`,
	} {
		t.Run(name, func(t *testing.T) {
			db := newLegacyDB(t)
			legacyExec(t, db, q)
			legacyExec(t, db, `INSERT INTO timers VALUES('t','{"owner":"`+legacyName+`"}')`)
			if err := migrateLegacyNames(db); err == nil {
				t.Fatal("want conflict error")
			}
			if got := legacyOne(t, db, `SELECT data FROM timers`); got != `{"owner":"`+legacyName+`"}` {
				t.Errorf("not rolled back: %s", got)
			}
			if got := legacyOne(t, db, `SELECT count(*) FROM kv WHERE k=?`, legacyMarkerKey); got != "0" {
				t.Errorf("marker written on failure")
			}
		})
	}
}

func TestLegacyFixKVBindingKeepsNewKey(t *testing.T) {
	got, err := legacyFixKV("hub_binding", `{"calico_home":"/a","`+legacyName+`_home":"/a","x":1}`)
	if err != nil || got != `{"calico_home":"/a","x":1}` {
		t.Fatalf("got %s, %v", got, err)
	}
}

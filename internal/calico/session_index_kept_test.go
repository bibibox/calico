package calico

import (
	"database/sql"
	"maps"
	"path/filepath"
	"testing"
)

func keptTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := openDB(filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func keptSessionRecords(t *testing.T, db *sql.DB) map[sessionKey]string {
	t.Helper()
	rs, err := db.Query(`SELECT kind, machine, native, id FROM sessions`)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	got := map[sessionKey]string{}
	for rs.Next() {
		var k sessionKey
		var id string
		if err := rs.Scan(&k[0], &k[1], &k[2], &id); err != nil {
			t.Fatal(err)
		}
		got[k] = id
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestRegisterKeptSessions(t *testing.T) {
	db := keptTestDB(t)
	ended := `[{"kind":"codex","machine":"m1","session":"h1","ended":"2024-01-01T00:00:00Z"},{"kind":"codex"},7]`
	for _, q := range [][]any{
		{`INSERT INTO workers(name,created_at,label,origin_entry,data) VALUES ('w1',0,'','',?), ('w2',0,'','',?), ('w3',0,'','',?)`,
			`{"name":"w1","kind":"claude","session":"run1"}`, `{"name":"w2","kind":"claude"}`, `not json`},
		{upsertKVSQL, "ended_sessions", ended},
		{upsertKVSQL, sessionRemindersKVKey, `[{"kind":"claude","session":"r1","machine":"","mode":"once"}]`},
		{upsertKVSQL, "forked_sessions", `{"claude:f1":{"kind":"claude","session":"o1"},"bare":{"kind":"claude"}}`},
		{`INSERT INTO entries(id,n,at,thread,data) VALUES ('e1',1,0,'t',?), ('e2',2,0,'t',?)`,
			`{"text":"body","session_refs":[{"kind":"codex","machine":"m2","session":"e1"},"junk",{"kind":"codex","session":5}]}`,
			`{"session_refs":"junk"}`},
	} {
		if _, err := db.Exec(q[0].(string), q[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	want := []sessionKey{
		workerNativeKey(&Worker{Kind: "claude", Session: "run1"}),
		newSessionKey("codex", "h1", "m1"),
		newSessionKey("claude", "r1", ""),
		newSessionKey("claude", "f1", ""),
		newSessionKey("claude", "o1", ""),
		newSessionKey("codex", "e1", "m2"),
	}
	if err := inTx(db, registerKeptSessions); err != nil {
		t.Fatal(err)
	}
	got := keptSessionRecords(t, db)
	if len(got) != len(want) {
		t.Fatalf("records %v, want %v", got, want)
	}
	for _, k := range want {
		if got[k] == "" {
			t.Errorf("no record for %v", k)
		}
	}
	if err := inTx(db, registerKeptSessions); err != nil {
		t.Fatal(err)
	}
	if again := keptSessionRecords(t, db); !maps.Equal(again, got) {
		t.Errorf("run again: %v, want %v", again, got)
	}
	var v string
	if err := db.QueryRow(`SELECT v FROM kv WHERE k = 'ended_sessions'`).Scan(&v); err != nil || v != ended {
		t.Errorf("history kept as %q (%v)", v, err)
	}
}

func TestSaveKVSessions(t *testing.T) {
	db := keptTestDB(t)
	kv := func() string {
		var v string
		db.QueryRow(`SELECT v FROM kv WHERE k = 'ended_sessions'`).Scan(&v)
		return v
	}
	save := func(v string) {
		t.Helper()
		if err := saveKVSessions(db, "ended_sessions", v); err != nil || kv() != v {
			t.Fatalf("save %q: %v, kv %q", v, err, kv())
		}
	}
	a, b := newSessionKey("claude", "a", ""), newSessionKey("claude", "b", "")
	save(`[{"kind":"claude","session":"a"},{"kind":"claude"},7]`)
	first := keptSessionRecords(t, db)
	if len(first) != 1 || first[a] == "" {
		t.Fatalf("records %v", first)
	}
	v := `[{"kind":"claude","session":"a"},{"kind":"claude","session":"b"}]`
	save(v)
	got := keptSessionRecords(t, db)
	if len(got) != 2 || got[a] != first[a] || got[b] == "" {
		t.Fatalf("records %v, want %v kept as %q and %v added", got, a, first[a], b)
	}
	// The kv and the index commit together: the index failing keeps both.
	if _, err := db.Exec(`CREATE TRIGGER fail BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT, 'injected'); END`); err != nil {
		t.Fatal(err)
	}
	if err := saveKVSessions(db, "ended_sessions", `[{"kind":"claude","session":"c"}]`); err == nil {
		t.Fatal("saved with the index failing")
	}
	if kv() != v {
		t.Errorf("kv %q, want %q", kv(), v)
	}
	if again := keptSessionRecords(t, db); !maps.Equal(again, got) {
		t.Errorf("records %v, want %v", again, got)
	}
}

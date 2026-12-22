package calico

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A database from before the sessions index keeps every session ID, worker
// run, project choice (one with no activity too), activity row, delivery and
// launch binding, each now through one record per native key: an older kind
// alias's ID and the canonical one's open the same record, numbers are kept
// and never reused, and of two choices whose kinds read alike the canonical
// one's holds, the other's row kept as it was, never bound later. Opening it
// again changes nothing.
func TestSessionIndexMigratesLegacyDatabase(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "herd.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{schema, // as an older Calico made it: no sid anywhere
		`INSERT INTO projects (id, n, name) VALUES ('p1', 1, 'Alpha'), ('p2', 2, 'Beta'), ('p3', 3, 'Gamma')`,
		`INSERT INTO session_ids (n, kind, machine, session, title, cwd) VALUES (1, 'claude', '', 'same', 'local', '~/a'),
			(2, 'claude', 'mbp', 'same', 'remote', ''), (3, 'codex', '', 'same', 'other kind', ''),
			(5, 'antigravity', '', 'g', 'old title', '/g'), (6, 'agy', '', 'g', 'new title', ''), (7, 'claude', '', 'dropped', '', '')`,
		`DELETE FROM session_ids WHERE n = 7`,
		`INSERT INTO worker_runs (id, name, kind, machine, session, cwd) VALUES ('w_3', 'fix', 'claude', '', 'same', '/a'), ('w_4', 'fix', 'Claude', 'mbp', 'run-4', '')`,
		`INSERT INTO project_session_overrides (kind, machine, session, project) VALUES ('claude', '', 'same', 'p1'),
			('antigravity', '', 'g', 'p2'), ('agy', '', 'g', 'p3'), ('codex', 'mbp', 'lonely', '')`,
		`INSERT INTO project_activity_sessions (kind, machine, session, title, cwd, updated, project, automatic, manual, branch, worker, bound, seen, talked)
			VALUES ('claude', '', 'same', 't', '~/a', '2026-12-01T00:00:00Z', 'p1', 'p1', 0, 'main', 0, '/a', 1, 1)`,
		`INSERT INTO project_session_deliveries (kind, machine, session, updated, deliveries) VALUES ('claude', 'mbp', 'same', 'u', '[{"Path":"/r.md","Title":"r","At":5}]')`,
		`INSERT INTO project_launches (name, pane, kind, machine, cwd, title, project, manual, session, created_at)
			VALUES ('claude-9', '%9', 'claude', '', '/a', '', 'p1', 1, 'same', 100), ('codex-2', '%2', 'codex', 'mbp', '/b', '', 'p2', 0, '', 100)`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatalf("%.50s: %v", q, err)
		}
	}
	raw.Close()

	var db *sql.DB
	var sp *Super
	open := func() {
		t.Helper()
		if db != nil {
			db.Close()
		}
		if db, err = openDB(path); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		sp = &Super{db: db}
	}
	refs := func() []string {
		var out []string
		for n := 1; n <= 7; n++ {
			r, ok := sp.sessionByID(fmt.Sprintf("s%d", n))
			out = append(out, fmt.Sprintf("%v %s|%s|%s|%s|%s", ok, r.Kind, r.Machine, r.Session, r.Title, r.Cwd))
		}
		return out
	}
	one := func(q string, args ...any) (v string) {
		t.Helper()
		if err := db.QueryRow(q, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return v
	}
	state := func() string {
		var b strings.Builder
		for _, q := range []string{
			`SELECT n, kind, coalesce(sid, '-') FROM session_ids ORDER BY n`,
			`SELECT id, kind, coalesce(sid, '-') FROM worker_runs ORDER BY id`,
			`SELECT session, kind || project, coalesce(sid, '-') FROM project_session_overrides ORDER BY rowid`,
			`SELECT session, kind, coalesce(sid, '-') FROM project_activity_sessions ORDER BY rowid`,
			`SELECT session, kind, coalesce(sid, '-') FROM project_session_deliveries ORDER BY rowid`,
			`SELECT name, session, coalesce(sid, '-') FROM project_launches ORDER BY name`,
			`SELECT id, kind || '|' || machine || '|' || native, title || '|' || cwd FROM sessions ORDER BY id`,
		} {
			rows, err := db.Query(q)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var x, y, z string
				rows.Scan(&x, &y, &z)
				fmt.Fprintln(&b, x, y, z)
			}
			rows.Close()
		}
		return b.String()
	}

	open()
	want := []string{"true claude||same|local|~/a", "true claude|mbp|same|remote|", "true codex||same|other kind|", "false ||||",
		"true agy||g|new title|/g", "true agy||g|new title|/g", "false ||||"}
	if got := refs(); !slices.Equal(got, want) {
		t.Fatalf("session IDs after the migration:\n%q\nwant\n%q", got, want)
	}
	// One record per native key, by an ID of its own; what names one session shares it.
	if n := one(`SELECT count(*) FROM sessions`); n != "6" {
		t.Fatalf("%s records, want 6", n)
	}
	rows, _ := db.Query(`SELECT id FROM sessions`)
	for rows.Next() {
		var id string
		rows.Scan(&id)
		if sessionRefHandleRe.MatchString(id) || workerIDRe.MatchString(id) || len(id) != 16 {
			t.Errorf("record ID %q reads as a session or run ID", id)
		}
	}
	rows.Close()
	sid := func(q string) string { return one(`SELECT coalesce(sid, '-') FROM ` + q) }
	local, remote, g := sid(`session_ids WHERE n = 1`), sid(`session_ids WHERE n = 2`), sid(`session_ids WHERE n = 6`)
	if local == "-" || remote == "-" || g == "-" || local == remote || local == sid(`session_ids WHERE n = 3`) {
		t.Fatalf("records %s %s %s: one per native key", local, remote, g)
	}
	for q, want := range map[string]string{
		`worker_runs WHERE id = 'w_3'`:                   local,
		`project_session_overrides WHERE project = 'p1'`: local,
		`project_activity_sessions`:                      local,
		`project_launches WHERE name = 'claude-9'`:       local,
		`project_session_deliveries`:                     remote,
		`session_ids WHERE n = 5`:                        g,
		`project_session_overrides WHERE project = 'p3'`: g,
		`project_session_overrides WHERE project = 'p2'`: "-", // the alias's choice, kept unbound
		`project_launches WHERE name = 'codex-2'`:        "-",
	} {
		if got := sid(q); got != want {
			t.Errorf("%s: sid %s, want %s", q, got, want)
		}
	}
	if k := one(`SELECT kind FROM project_session_overrides WHERE project = 'p2'`); k != "antigravity" {
		t.Errorf("the unbound row's kind became %q", k)
	}
	for id, want := range map[string]string{"w_3": "fix claude||same /a", "w_4": "fix claude|mbp|run-4 "} {
		if w := sp.formerRunLocked(id); w == nil || fmt.Sprintf("%s %s|%s|%s %s", w.Name, w.Kind, w.Machine, w.Session, w.Cwd) != want {
			t.Errorf("run %s: %+v, want %s", id, w, want)
		}
	}
	manual, err := loadSessionProjectOverrides(db)
	if wantManual := map[sessionKey]string{{"claude", "", "same"}: "p1", {"agy", "", "g"}: "p3", {"codex", "mbp", "lonely"}: ""}; err != nil || !maps.Equal(manual, wantManual) {
		t.Fatalf("project choices %v, %v; want %v", manual, err, wantManual)
	}
	act, err := loadProjectActivity(db)
	if err != nil || len(act) != 1 || act[0].key() != (sessionKey{"claude", "", "same"}) || act[0].Project != "p1" || !act[0].Talked {
		t.Fatalf("activity %+v, %v", act, err)
	}
	got, err := loadSessionDeliveries(db, []sessionKey{{"claude", "mbp", "same"}, {"claude", "", "same"}})
	if err != nil || len(got) != 1 || len(got[sessionKey{"claude", "mbp", "same"}].list) != 1 {
		t.Fatalf("deliveries %+v, %v", got, err)
	}
	launches, err := loadProjectLaunches(db)
	if err != nil || len(launches) != 2 || launches[0].session+launches[1].session != "same" {
		t.Fatalf("launches %+v, %v", launches, err)
	}

	// Again: nothing changes.
	before := state()
	open()
	if after := state(); after != before {
		t.Fatalf("a second migration changed:\n%s\nto\n%s", before, after)
	}
	if got := refs(); !slices.Equal(got, want) {
		t.Fatalf("session IDs after a second migration: %q", got)
	}

	// An ID asked again is the record's first; a new one never takes a number once given.
	ids := func() {
		t.Helper()
		for _, c := range []struct {
			ref  SessionRef
			want string
		}{{SessionRef{Kind: "antigravity", Session: "g"}, "s5"}, {SessionRef{Kind: "claude", Session: "same"}, "s1"},
			{SessionRef{Kind: "claude", Session: "fresh"}, "s8"}, {SessionRef{Kind: "claude", Session: "fresh"}, "s8"}} {
			if id, err := sp.sessionID(c.ref); err != nil || id != c.want {
				t.Fatalf("ID of %+v: %s %v, want %s", c.ref, id, err, c.want)
			}
		}
	}
	ids()

	// g's choice taken back and opened again: the alias's row it held off is
	// kept as it was, never bound, and every ID keeps its number.
	if err := saveSessionProjectOverride(db, SessionRef{Kind: "agy", Session: "g"}, nil); err != nil {
		t.Fatal(err)
	}
	open()
	if m, err := loadSessionProjectOverrides(db); err != nil || len(m) != 2 || m[sessionKey{"claude", "", "same"}] != "p1" {
		t.Fatalf("project choices after g's was taken back: %v, %v", m, err)
	} else if _, ok := m[sessionKey{"agy", "", "g"}]; ok {
		t.Fatalf("g's choice came back: %v", m)
	}
	if got := one(`SELECT group_concat(kind || ' ' || project || ' ' || coalesce(sid, '-')) FROM project_session_overrides WHERE session = 'g'`); got != "antigravity p2 -" {
		t.Fatalf("g's rows: %q, want the alias's alone, unbound", got)
	}
	if got := refs(); !slices.Equal(got, want) {
		t.Fatalf("session IDs opened again: %q", got)
	}
	ids()
	if r, ok := sp.sessionByID("s9"); ok || one(`SELECT count(*) FROM sessions`) != "7" {
		t.Fatalf("opening again made a session: s9 %+v %v", r, ok)
	}
}

// A new database works the same: IDs from s1, kinds read alike.
func TestSessionIndexOnEmptyDatabase(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "herd.db")
	for range 2 {
		db, err := openDB(path)
		if err != nil {
			t.Fatal(err)
		}
		sp := &Super{db: db}
		id, err := sp.sessionID(SessionRef{Kind: "Claude", Session: "a", Title: "t"})
		r, ok := sp.sessionByID(id)
		db.Close()
		if err != nil || id != "s1" || !ok || r.Kind != "claude" || r.Session != "a" || r.Title != "t" {
			t.Fatalf("%s %v: %+v %v", id, err, r, ok)
		}
	}
}

// The same native id in another app or on another machine, the same number
// on another Hub, and a worker's name on a session marked the human's or on
// another machine each stay a session of their own: none is taken for
// another, and none for the worker's.
func TestSessionIdentityIsolation(t *testing.T) {
	resetHistoryForTest(t)
	a, b := newTestAPIHub(t, "iso-a"), newTestAPIHub(t, "iso-b")
	call := func(hub *testAPIHub, method, path string, body any) []byte {
		t.Helper()
		r := doJSONReq(t, hub.srv.Routes(), method, path, body, "Bearer "+hub.token)
		if r.Code != http.StatusOK {
			t.Fatalf("%s %s: HTTP %d %s", method, path, r.Code, r.Body)
		}
		return r.Body.Bytes()
	}
	id := func(hub *testAPIHub, kind, machine, session string) string {
		var out struct{ ID string }
		json.Unmarshal(call(hub, http.MethodPost, "/api/super/ref", map[string]any{"kind": kind, "machine": machine, "session": session}), &out)
		return out.ID
	}
	opens := func(hub *testAPIHub, id string) string {
		var r SessionRef
		json.Unmarshal(call(hub, http.MethodGet, "/api/super/ref/"+id, nil), &r)
		return r.Kind + "|" + r.Machine + "|" + r.Session
	}
	const x, cx = "019a0000-1111-2222-3333-444444444440", "019a0000-1111-2222-3333-444444444441"
	ids := []string{id(a, "claude", "", x), id(a, "claude", "mbp", x), id(a, "codex", "", x), id(b, "claude", "", "y"), id(a, "claude", "", x)}
	if !slices.Equal(ids, []string{"s1", "s2", "s3", "s1", "s1"}) || opens(a, "s1") != "claude||"+x || opens(a, "s2") != "claude|mbp|"+x ||
		opens(a, "s3") != "codex||"+x || opens(b, "s1") != "claude||y" {
		t.Fatalf("IDs %v must each open their own session on their own Hub", ids)
	}
	srv, sp, now := a.srv, a.sup, time.Now()
	// A short Codex id, asked or in an older link, is given no number: the link stays as written.
	for _, kind := range []string{"codex", windowsCodexKind} {
		if r := doJSONReq(t, srv.Routes(), http.MethodPost, "/api/super/ref", map[string]any{"kind": kind, "session": "444444444441"}, "Bearer "+a.token); r.Code != http.StatusBadRequest {
			t.Fatalf("short %s id: HTTP %d %s", kind, r.Code, r.Body)
		}
		link := "[旧](#/s/" + kind + "/444444444441)"
		if got, refs := sp.sessionRefsIn(link); got != link || len(refs) != 0 {
			t.Fatalf("older short %s link: %q %+v", kind, got, refs)
		}
	}
	if got := id(a, "codex", "", cx); got != "s4" {
		t.Fatalf("the next ID: %s, want s4", got)
	}

	sp.mu.Lock()
	sp.installWorkerGenerationLocked(&Worker{Name: "fix", Kind: "claude", Thread: mainThread, Session: cx, Status: workerStatusIdle, CreatedAt: now})
	sp.mu.Unlock()
	for _, e := range []*Ended{
		{Kind: "claude", Session: "born", Name: "fix", CalicoBorn: true, Ended: now.Add(-time.Hour)},
		{Kind: "claude", Session: "away", Name: "fix", Machine: "mbp", Ended: now.Add(-2 * time.Hour)},
		{Kind: "codex", Session: cx, Name: "notes", Ended: now.Add(-3 * time.Hour)},
		{Kind: "claude", Session: "unmarked", Name: "fix", Ended: now.Add(-4 * time.Hour)},
	} {
		srv.remember(e)
	}
	var kept []string
	for _, e := range srv.filterCalicoOwnedExternal([]*External{
		{ID: "worker's", Kind: "claude", Session: cx},
		{ID: "mbp's", Kind: "claude", Session: cx, Machine: "mbp"},
		{ID: "codex's", Kind: "codex", Session: cx},
		{ID: "unmarked", Kind: "claude", Session: "unmarked"},
	}) {
		kept = append(kept, e.ID)
	}
	if want := []string{"mbp's", "codex's"}; !slices.Equal(kept, want) {
		t.Fatalf("other sessions kept %v, want %v", kept, want)
	}
	var listed []string
	for _, l := range srv.personalSessions(nil, nil, srv.endedSessions()) {
		listed = append(listed, l.Kind+"|"+l.Machine+"|"+l.Session)
	}
	if want := []string{"claude||born", "claude|mbp|away", "codex||" + cx}; !slices.Equal(listed, want) {
		t.Fatalf("personal sessions %q, want %q", listed, want)
	}
	// A run's archive is its session's; with none, the one under its name, of
	// its machine and kind, ended since it was made and not the human's: never
	// another machine's or an earlier generation's, nor a guess.
	archive := func(w Worker) string {
		if e := srv.findEndedForWorker(&w); e != nil {
			return e.Session
		}
		return ""
	}
	made := now.Add(-5 * time.Hour)
	for _, c := range []struct {
		w    Worker
		want string
	}{
		{Worker{Name: "fix", Kind: "codex", Session: cx}, cx},
		{Worker{Name: "fix", Kind: "claude", Machine: "mbp", Session: cx}, ""},
		{Worker{Name: "notes", Session: cx}, ""}, // of no kind: no native key
		{Worker{Name: "fix", Kind: "claude", CreatedAt: made}, "unmarked"},
		{Worker{Name: "fix", Kind: "claude", Machine: "mbp", CreatedAt: made}, "away"},
		{Worker{Name: "fix", Kind: "claude", CreatedAt: now.Add(-210 * time.Minute)}, ""}, // a newer generation
		{Worker{Name: "fix", Kind: "claude"}, ""},                                         // since when unknown
		{Worker{Name: "fix", CreatedAt: made}, ""},
		{Worker{Kind: "claude", CreatedAt: made}, ""},
	} {
		if got := archive(c.w); got != c.want {
			t.Errorf("archive of %+v: %q, want %q", c.w, got, c.want)
		}
	}
	// Resumed by name, a stopped worker with no session takes only that, never
	// the newer remote one by the same name.
	resume := func(created time.Time) string {
		t.Helper()
		sp.mu.Lock()
		sp.st.Workers["fix"] = &Worker{Name: "fix", Kind: "claude", Thread: mainThread, Status: "done", Ended: true, CreatedAt: created}
		sp.mu.Unlock()
		w, err := sp.resumeFrom("fix")
		if err != nil {
			return err.Error()
		}
		return w.Machine + "|" + w.Session
	}
	if got := resume(made); got != "|unmarked" {
		t.Fatalf("resumed %q, want its own local archive", got)
	}
	if got := resume(now.Add(-210 * time.Minute)); !strings.Contains(got, "no conversation to resume") {
		t.Fatalf("a newer generation resumed %q", got)
	}
	// Two that would do: neither.
	srv.remember(&Ended{Kind: "claude", Session: "again", Name: "fix", Ended: now.Add(-30 * time.Minute)})
	if got := archive(Worker{Name: "fix", Kind: "claude", CreatedAt: made}); got != "" {
		t.Fatalf("of two archives, took %q", got)
	}
	if got := archive(Worker{Name: "fix", Kind: "claude", CreatedAt: now.Add(-time.Hour)}); got != "again" {
		t.Fatalf("the newest generation's archive: %q", got)
	}
	// A worker no longer kept resumes by name only as the one conversation
	// under it: never another machine's by the same name.
	srv.remember(&Ended{Kind: "claude", Session: "gone-here", Name: "gone", Ended: now.Add(-2 * time.Hour)})
	if e := srv.findEndedByName("gone"); e == nil || e.Session != "gone-here" {
		t.Fatalf("the one archive by its name: %+v", e)
	}
	srv.remember(&Ended{Kind: "claude", Machine: "mbp", Session: "gone-there", Name: "gone", Ended: now.Add(-time.Hour)})
	if e := srv.findEndedByName("gone"); e != nil {
		t.Fatalf("of two machines' archives under one name, took %+v", e)
	}
}

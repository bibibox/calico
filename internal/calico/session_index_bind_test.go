package calico

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
)

// bindTestSession binds sid to k in a transaction of its own.
func bindTestSession(db *sql.DB, sid string, k sessionKey) (string, error) {
	var got string
	err := inTx(db, func(tx *sql.Tx) (err error) {
		got, err = bindSession(tx, sid, k)
		return err
	})
	return got, err
}

func mustBind(t *testing.T, db *sql.DB, sid string, k sessionKey) string {
	t.Helper()
	got, err := bindTestSession(db, sid, k)
	if err != nil || got == "" {
		t.Fatalf("bind %q to %v: %q %v", sid, k, got, err)
	}
	return got
}

func reserveTestSession(t *testing.T, db *sql.DB, k sessionKey) string {
	t.Helper()
	sid, err := reserveSession(db, k)
	if err != nil || sid == "" {
		t.Fatalf("reserve %v: %q %v", k, sid, err)
	}
	return sid
}

// nativeOf is the native id record id holds: "-" for none yet, "" for no record.
func nativeOf(t *testing.T, db *sql.DB, id string) string {
	t.Helper()
	var native sql.NullString
	switch err := db.QueryRow(`SELECT native FROM sessions WHERE id = ?`, id).Scan(&native); {
	case errors.Is(err, sql.ErrNoRows):
		return ""
	case err != nil:
		t.Fatal(err)
	case !native.Valid:
		return "-"
	}
	return native.String
}

func sessionRecordCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Found first every way the Hub finds a session, then started (its native id
// known only once it runs): the ID given out at the start holds, all the found
// record had is its own, the found ID only its alias, which names nothing.
func TestSessionBindKeepsLaunchID(t *testing.T) {
	db := keptTestDB(t)
	sp := &Super{db: db}
	k := newSessionKey("claude", "n1", "")
	ref := SessionRef{Kind: "claude", Session: "n1", Title: "旧标题", Cwd: "/a"}
	if id, err := sp.sessionID(ref); err != nil || id != "s1" {
		t.Fatalf("ID %s, %v", id, err)
	}
	sp.rememberWorkerRunLocked(&Worker{ID: "w_7", Name: "fix", Kind: "claude", Session: "n1", Cwd: "/a"})
	unclassified := ""
	err1 := saveSessionProjectOverride(db, ref, &unclassified)
	err2 := saveProjectActivity(db, 1, []projectSessionRow{{SessionRef: ref, Updated: "2026-12-01T00:00:00Z", Project: "p"}})
	_, err3 := saveSessionDeliveries(db, k, sessionDeliveries{updated: "u", list: []projectDelivery{{Path: "/r.md", Title: "r", At: 5}}})
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}
	found := mustBind(t, db, "", k)
	if ids, aliases, err := sessionIdentities(db, []sessionKey{k}); err != nil || ids[k] != found || len(aliases) != 0 {
		t.Fatalf("found %s: %v %v %v", found, ids, aliases, err)
	}

	// Started from a project, filed by hand: a choice made already holds.
	sid := reserveTestSession(t, db, newSessionKey("claude", "", ""))
	if err := recordProjectLaunch(db, sid, "ps-x", "%1", "claude", "", "/a", "", "px", true); err != nil {
		t.Fatal(err)
	}
	if sid == found || nativeOf(t, db, sid) != "-" {
		t.Fatalf("reserved %s holds %q", sid, nativeOf(t, db, sid))
	}
	if got := mustBind(t, db, sid, k); got != sid {
		t.Fatalf("bound as %s, want the launch's %s", got, sid)
	}
	for _, table := range []string{"session_ids", "worker_runs", "project_session_overrides", "project_activity_sessions", "project_session_deliveries", "project_launches"} {
		var n, stale int
		if err := db.QueryRow(`SELECT count(*) FILTER (WHERE sid = ?), count(*) FILTER (WHERE sid = ?) FROM `+table, sid, found).Scan(&n, &stale); err != nil || n != 1 || stale != 0 {
			t.Errorf("%s: %d rows of the launch, %d of the found ID (%v)", table, n, stale, err)
		}
	}
	if id, err := sp.sessionID(SessionRef{Kind: "claude", Session: "n1"}); err != nil || id != "s1" {
		t.Fatalf("ID asked again: %s %v", id, err)
	}
	if r, ok := sp.sessionByID("s1"); !ok || r.Session != "n1" || r.Title != "旧标题" || r.Cwd != "/a" {
		t.Fatalf("s1 opens %+v %v", r, ok)
	}
	if w := sp.formerRunLocked("w_7"); w == nil || w.Session != "n1" {
		t.Fatalf("run w7: %+v", w)
	}
	if m, err := loadSessionProjectOverrides(db); err != nil || len(m) != 1 || m[k] != "" {
		t.Fatalf("project choices %v %v", m, err)
	}
	if act, err := loadProjectActivity(db); err != nil || len(act) != 1 || act[0].Project != "p" {
		t.Fatalf("activity %+v %v", act, err)
	}
	if d, err := loadSessionDeliveries(db, []sessionKey{k}); err != nil || len(d[k].list) != 1 {
		t.Fatalf("deliveries %+v %v", d, err)
	}

	// Asked, bound and found again: the same ID; the alias names nothing.
	ids, aliases, err := sessionIdentities(db, []sessionKey{k, k, newSessionKey("claude", "", ""), {}})
	if err != nil || len(ids) != 1 || ids[k] != sid || len(aliases) != 1 || !slices.Equal(aliases[sid], []string{found}) {
		t.Fatalf("identities %v %v %v", ids, aliases, err)
	}
	for _, again := range []string{sid, ""} {
		if got := mustBind(t, db, again, k); got != sid {
			t.Fatalf("bound again (%q) as %s", again, got)
		}
	}
	if _, err := bindTestSession(db, found, k); !errors.Is(err, errNoSessionRecord) {
		t.Fatalf("the alias bound: %v", err)
	}
	if err := discardSession(db, sid); err != nil || nativeOf(t, db, sid) != "n1" || sessionRecordCount(t, db) != 1 {
		t.Fatalf("a bound session discarded: %v", err)
	}

	// The page knows it by the launch's ID and the found one, opened from s1
	// or a project; a message keeps neither. An older ID of a short Codex id
	// opens with none, one never given with nothing.
	srv := &Server{sup: sp}
	opened := func(id string) (int, SessionRef) {
		rec, req := httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/super/ref/"+id, nil)
		req.SetPathValue("id", id)
		srv.superRef(rec, req)
		var r SessionRef
		json.Unmarshal(rec.Body.Bytes(), &r)
		return rec.Code, r
	}
	known := func(r SessionRef) bool {
		return r.SID == sid && r.SIDAliases != nil && slices.Equal(*r.SIDAliases, []string{found})
	}
	if code, r := opened("s1"); code != http.StatusOK || r.Session != "n1" || !known(r) {
		t.Fatalf("s1 opens %d %+v", code, r)
	}
	rows := []projectSessionRow{{SessionRef: ref}, {SessionRef: SessionRef{Kind: "claude", Session: "n2"}}}
	launch := []projectSessionRow{{SessionRef: SessionRef{Kind: "claude", SID: "launch"}}}
	if err := identifyProjectRows(db, rows, launch); err != nil || !known(rows[0].SessionRef) || rows[1].SID == "" || rows[1].SID == sid ||
		rows[1].SIDAliases != nil || launch[0].SID != "launch" || launch[0].SIDAliases != nil {
		t.Fatalf("project rows %+v %+v: %v", rows, launch, err)
	}
	if _, refs := sp.sessionRefsIn("[看](#s1)"); len(refs) != 1 || refs[0].SID != "" || refs[0].SIDAliases != nil {
		t.Fatalf("a message keeps %+v", refs)
	}
	short, err := sp.sessionID(SessionRef{Kind: "codex", Session: "e1067bf381"})
	if err != nil {
		t.Fatal(err)
	}
	if code, r := opened(short); code != http.StatusOK || r.Session != "e1067bf381" || r.SID != "" || r.SIDAliases != nil {
		t.Fatalf("%s opens %d %+v", short, code, r)
	}
	for _, id := range []string{"s99", "sx"} {
		if code, _ := opened(id); code != http.StatusNotFound {
			t.Fatalf("%s: HTTP %d", id, code)
		}
	}
}

// Started and bound before it is found: found by that ID. Resumed: the ID it
// has, however often and from however many panes at once. A /new or a fork in
// its pane is a session of its own; another kind or machine is refused.
func TestSessionBindResumeAndNew(t *testing.T) {
	db := keptTestDB(t)
	sp := &Super{db: db}
	fresh := func(kind, machine string) string { return reserveTestSession(t, db, newSessionKey(kind, "", machine)) }
	k1, k2 := newSessionKey("claude", "n1", ""), newSessionKey("claude", "n2", "")
	a := fresh("claude", "")
	if got := mustBind(t, db, a, k1); got != a {
		t.Fatalf("bound as %s, want %s", got, a)
	}
	if got := mustBind(t, db, "", k1); got != a {
		t.Fatalf("found as %s, want %s", got, a)
	}
	if ids, aliases, err := sessionIdentities(db, []sessionKey{k1}); err != nil || ids[k1] != a || len(aliases) != 0 {
		t.Fatalf("identities %v %v %v", ids, aliases, err)
	}
	if _, err := sp.sessionID(SessionRef{Kind: "claude", Session: "n1"}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM session_ids WHERE sid = ?`, a).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d session IDs of %s, %v", n, a, err)
	}

	// Resumed by its native id: that ID at once. With its native id known
	// only once it runs: the ID it has holds, the new one its alias.
	if got := reserveTestSession(t, db, k1); got != a {
		t.Fatalf("resumed as %s, want %s", got, a)
	}
	var gone []string
	for range 2 {
		b := fresh("claude", "")
		if got := mustBind(t, db, b, k1); got != a || nativeOf(t, db, b) != "" {
			t.Fatalf("resumed as %s, want %s; %s left %q", got, a, b, nativeOf(t, db, b))
		}
		gone = append(gone, b)
	}
	if _, aliases, err := sessionIdentities(db, []sessionKey{k1}); err != nil || !slices.Equal(aliases[a], gone) {
		t.Fatalf("aliases %v %v, want %v", aliases, err, gone)
	}
	// Found first, then resumed by its native id: the found ID is given out, and holds.
	k9 := newSessionKey("codex", "n9", "mbp")
	found := mustBind(t, db, "", k9)
	if got := reserveTestSession(t, db, k9); got != found {
		t.Fatalf("resumed as %s, want %s", got, found)
	}
	if got := mustBind(t, db, fresh("codex", "mbp"), k9); got != found {
		t.Fatalf("resumed again as %s, want %s", got, found)
	}
	// From many panes at once: one ID holds, the rest are its aliases.
	k5 := newSessionKey("claude", "n5", "")
	sids, got, errs := make([]string, 4), make([]string, 4), make([]error, 4)
	for i := range sids {
		sids[i] = fresh("claude", "")
	}
	var wg sync.WaitGroup
	for i := range sids {
		wg.Go(func() { got[i], errs[i] = bindTestSession(db, sids[i], k5) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil || !slices.Contains(sids, got[0]) || slices.ContainsFunc(got, func(s string) bool { return s != got[0] }) {
		t.Fatalf("bound at once as %v, %v", got, err)
	}
	_, aliases, err := sessionIdentities(db, []sessionKey{k5})
	if left := slices.DeleteFunc(slices.Clone(sids), func(s string) bool { return s == got[0] }); err != nil || len(aliases[got[0]]) != 3 ||
		slices.ContainsFunc(left, func(s string) bool { return !slices.Contains(aliases[got[0]], s) }) {
		t.Fatalf("aliases %v %v, want %v", aliases, err, left)
	}

	// A /new in its pane: a session of its own, the bound one unchanged.
	n2 := mustBind(t, db, a, k2)
	if n2 == a || nativeOf(t, db, a) != "n1" || mustBind(t, db, a, k2) != n2 || mustBind(t, db, "", k2) != n2 {
		t.Fatalf("/new bound as %s; %s holds %q", n2, a, nativeOf(t, db, a))
	}

	// Refused, changing nothing.
	d := fresh("claude", "")
	for _, c := range []struct {
		sid  string
		k    sessionKey
		want error
	}{
		{d, newSessionKey("codex", "n3", ""), errSessionElsewhere},
		{d, newSessionKey("claude", "n3", "mbp"), errSessionElsewhere},
		{a, newSessionKey("claude", "n1", "mbp"), errSessionElsewhere},
		{"missing", k1, errNoSessionRecord},
		{d, newSessionKey("claude", "", ""), errNoNativeSession},
	} {
		if got, err := bindTestSession(db, c.sid, c.k); !errors.Is(err, c.want) {
			t.Errorf("bind %s to %v: %q %v, want %v", c.sid, c.k, got, err, c.want)
		}
	}
	if _, err := reserveSession(db, sessionKey{}); !errors.Is(err, errNoNativeSession) {
		t.Fatalf("reserved with no kind: %v", err)
	}
	// A start that failed leaves no record; a bound one is never dropped.
	if nativeOf(t, db, d) != "-" {
		t.Fatalf("%s holds %q", d, nativeOf(t, db, d))
	}
	if err := errors.Join(discardSession(db, d), discardSession(db, a)); err != nil || nativeOf(t, db, d) != "" || nativeOf(t, db, a) != "n1" {
		t.Fatalf("discarded: %v; %s %q, %s %q", err, d, nativeOf(t, db, d), a, nativeOf(t, db, a))
	}
	// One record each: n1, n2, n5, n9.
	if n := sessionRecordCount(t, db); n != 4 {
		t.Fatalf("%d records, want 4", n)
	}
}

func TestSessionIdentityGroups(t *testing.T) {
	db := keptTestDB(t)
	local, remote, other := sessionKey{"claude", "", "same"}, sessionKey{"claude", "node", "same"}, sessionKey{"agy", "", "same"}
	missing := sessionKey{"claude", "", "missing"}
	before := sessionKey{"claude", "", "before"}
	want := map[sessionKey]string{}
	for _, k := range []sessionKey{local, remote, other} {
		want[k] = reserveTestSession(t, db, k)
	}
	var merged []string
	for range 2 {
		id := reserveTestSession(t, db, sessionKey{"claude", "", ""})
		mustBind(t, db, id, local)
		merged = append(merged, id)
	}
	// The first two entries of this group lack records. Only the fresh
	// one gets an ID. A repeated key never repeats its aliases.
	ids, aliases, err := readSessionIdentities(db, []sessionKey{before, remote, missing, local, other, local}, map[sessionKey]bool{missing: true, remote: true})
	if err != nil || len(ids) != 4 || ids[before] == "" || ids[missing] != "" || len(aliases) != 1 || !slices.Equal(aliases[want[local]], merged) {
		t.Fatalf("ids %v, aliases %v, err %v", ids, aliases, err)
	}
	for k, id := range want {
		if ids[k] != id {
			t.Fatalf("%v got %s, want %s", k, ids[k], id)
		}
	}
}

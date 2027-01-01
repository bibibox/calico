package calico

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestProjectLaunchBinding(t *testing.T) {
	h := newTestAPIHub(t, "hub")
	db := h.srv.sup.db
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, other := projectDirShortPath(dir), t.TempDir()
	one, err := createHubProject(db, hubProjectRequest{Name: "One", Directories: []projectDirectory{{"", dir}}})
	if err != nil {
		t.Fatal(err)
	}
	// Each launch has its ID at once, as the launch answers; the pane binder
	// binds it to its native session (bindSession), before or after the
	// launch is recorded.
	fresh := func() string { return reserveTestSession(t, db, newSessionKey("claude", "", "")) }
	launch := func(sid, name, pane, cwd, title string, manual bool) {
		t.Helper()
		if err := recordProjectLaunch(db, sid, name, pane, "claude", "", cwd, title, one.ID, manual); err != nil {
			t.Fatal(err)
		}
	}
	bind := func(sid, session string) string { return mustBind(t, db, sid, newSessionKey("claude", session, "")) }
	// A in the project's directory, B with none (started from home, filed by hand).
	a, b := fresh(), fresh()
	launch(a, "ps-a", "p1", dir, "Alpha", false)
	launch(b, "ps-b", "p2", other, "Beta", true)
	pane := func(id, sid, name, session, cwd string) AgentView {
		return AgentView{PaneID: id, SID: sid, Name: name, Kind: "claude", Session: session, Cwd: cwd, Status: workerStatusWorking, IsAgent: true}
	}
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	ended := func(name, session, cwd string, ago time.Duration) *Ended {
		return &Ended{Name: name, Kind: "claude", Session: session, Cwd: cwd, Ended: at.Add(-ago)}
	}
	// list keys rows by session, or "@pane" without one.
	list := func(panes []AgentView, ended ...*Ended) map[string]projectSessionRow {
		t.Helper()
		cands, err := h.srv.withProjectLaunches(panes, h.srv.collectProjectCandidates(panes, nil, nil, ended, nil))
		roots, err2 := h.srv.listProjectRoots(context.Background())
		manual, err3 := loadSessionProjectOverrides(db)
		if err := errors.Join(err, err2, err3); err != nil {
			t.Fatal(err)
		}
		listed := h.srv.assignSessionProjects(roots, manual, cands)
		if err := identifyProjectRows(db, listed); err != nil {
			t.Fatal(err)
		}
		rows := map[string]projectSessionRow{}
		for _, r := range listed {
			k := r.Session
			if k == "" {
				k = "@" + r.PaneID
			}
			rows[k] = r
		}
		return rows
	}
	type want struct {
		pane, title, project string
		manual               bool
		sid                  string // "": any, as every row has one
	}
	check := func(rows map[string]projectSessionRow, w map[string]want) {
		t.Helper()
		if len(rows) != len(w) {
			t.Fatalf("rows = %+v, want %v", rows, w)
		}
		for k, x := range w {
			r := rows[k]
			got := want{r.PaneID, r.Title, r.Project, r.Manual, r.SID}
			if x.sid == "" {
				got.sid = ""
			}
			if r.SID == "" || got != x {
				t.Fatalf("%s = %+v (sid %q), want %+v", k, got, r.SID, x)
			}
		}
	}

	// No native session yet: A's live pane lists without one, by A's ID,
	// untitled (the page shows it as new) until its agent titles it; B's pane
	// number now runs another session by B's very name, which is not B.
	rows := list([]AgentView{pane("p1", a, "ps-a", "", dir), pane("p2", fresh(), "ps-b", "", other)})
	check(rows, map[string]want{"@p1": {"p1", "", one.ID, false, a}})
	if rows["@p1"].Status != candidateWork {
		t.Fatalf("status = %q", rows["@p1"].Status)
	}
	// Nor is an earlier session ended under B's name B's: it is never filed as B.
	bp := pane("p2", b, "ps-b", "", other)
	bp.Topic = "整理目录识别"
	stray := ended("ps-b", "stray", other, 2*time.Hour)
	check(list([]AgentView{pane("p1", a, "ps-a", "", dir), bp}, stray), map[string]want{
		"@p1": {"p1", "", one.ID, false, a}, "@p2": {"p2", "整理目录识别", one.ID, true, b}, "stray": {"", "", "", false, ""}})

	// Native sessions show by the IDs given at launch: A's pane's; B's first,
	// ended before a /new, not the pane's current one, which is a session of
	// its own. C, filed by hand, is bound before its launch is recorded, and
	// filed then. Only B and C are filed by hand. A title typed at launch never
	// covers the agent's, and an internal name never shows.
	if bind(a, "s1") != a || bind(b, "s0") != b {
		t.Fatal("bound as other IDs")
	}
	s2, c := bind(b, "s2"), fresh()
	if s2 == b || bind(c, "s5") != c {
		t.Fatalf("/new bound as %s", s2)
	}
	launch(c, "ps-c", "p3", other, "", true)
	// Equal timestamps keep launch order, independent of the live SID set's traversal order.
	if live, err := loadProjectLaunches(db, c, a); err != nil || len(live) != 2 || live[0].sid != a || live[1].sid != c {
		t.Fatalf("live launches = %+v, %v", live, err)
	}
	panes := []AgentView{pane("p1", a, "ps-a", "s1", dir), pane("p2", s2, "ps-b", "s2", other), pane("p3", c, "ps-c", "s5", other)}
	panes[0].Topic = "修复登录跳转"
	b0 := ended("ps-b", "s0", other, time.Hour)
	check(list(panes, b0, stray), map[string]want{
		"s1": {"p1", "修复登录跳转", one.ID, false, a}, "s0": {"", "", one.ID, true, b}, "s2": {"", "", "", false, s2},
		"s5": {"p3", "", one.ID, true, c}, "stray": {"", "", "", false, ""}})

	// Restoring B's automatic project holds, bound again or not; a /new in
	// A's pane is not A's, and A's ended session has no pane.
	if err := saveSessionProjectOverride(db, SessionRef{Kind: "claude", Session: "s0"}, nil); err != nil {
		t.Fatal(err)
	}
	s3 := bind(a, "s3")
	if s3 == a || bind(b, "s0") != b {
		t.Fatalf("/new bound as %s", s3)
	}
	check(list([]AgentView{pane("p1", s3, "ps-a", "s3", dir)}, b0, ended("ps-a", "s1", dir, 0)), map[string]want{
		"s1": {"", "", one.ID, false, a}, "s0": {"", "", "", false, b}, "s3": {"", "", one.ID, false, s3}})

	// A resumed in another pane, by any name: the same ID, and the launch's pane is that one.
	if got := reserveTestSession(t, db, newSessionKey("claude", "s1", "")); got != a {
		t.Fatalf("resumed as %s, want %s", got, a)
	}
	check(list([]AgentView{pane("p4", a, "claude-9", "s1", dir)}, b0), map[string]want{
		"s1": {"p4", "", one.ID, false, a}, "s0": {"", "", "", false, b}})
}

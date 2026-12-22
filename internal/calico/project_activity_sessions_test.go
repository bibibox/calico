package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProjectActivityRecorded(t *testing.T) {
	h := newTestAPIHub(t, "hub")
	s, db := h.srv, h.srv.sup.db
	linkedTo := func(project string) []projectRootInfo {
		return []projectRootInfo{{Project: project, projectDirInfo: projectDirInfo{Machine: "mac", Path: "/w"}, bound: "/w"}}
	}
	row := func(session, project, updated string, manual bool) projectSessionRow {
		return projectSessionRow{SessionRef: SessionRef{Title: "t", Kind: "claude", Machine: "mac", Session: session, Cwd: "~/w"},
			Updated: updated, Status: candidateWork, Project: project, Automatic: "P", Manual: manual, Branch: "main", PaneID: "%1", bound: "/w"}
	}
	// record runs a GET begun at second seen that read talk; it returns "session:project:manual" of each recorded one.
	record := func(seen int64, roots []projectRootInfo, manual map[[3]string]string, archived map[[3]string]bool, talk map[[3]string]time.Time,
		rows ...projectSessionRow) string {
		t.Helper()
		stored, err := loadProjectActivity(db)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range s.recordProjectActivity(time.Unix(seen, 0), roots, manual, rows, stored, talk, archived) {
			if r.Status != "" || r.PaneID != "" || r.Title != "t" || r.Cwd != "~/w" || r.Branch != "main" {
				t.Errorf("recorded %+v: want metadata kept, no status or pane", r)
			}
			got = append(got, fmt.Sprintf("%s:%s:%v", r.Session, r.Project, r.Manual))
		}
		return strings.Join(got, " ")
	}
	stored := func() string {
		t.Helper()
		var p, u string
		var talked, seen int64
		if err := db.QueryRow(`SELECT project, updated, talked, seen FROM project_activity_sessions WHERE session = 'a'`).Scan(&p, &u, &talked, &seen); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%s %s %d %d", p, u, talked, seen/1e9)
	}
	key := func(session string) [3]string { return [3]string{"claude", "mac", session} }
	const at8, at9 = "2026-12-01T08:00:00Z", "2026-12-01T09:00:00Z"

	// Only sessions under a project with a native id are written; listed ones are never recorded too.
	manual := map[[3]string]string{key("b"): "Q", key("c"): ""}
	a, b := row("a", "P", at8, false), row("b", "Q", "2026-12-01T06:00:00Z", true)
	if got := record(100, linkedTo("P"), manual, nil, nil, a, b, row("c", "", at9, true), row("", "P", at9, false)); got != "" {
		t.Fatalf("all listed: recorded %q", got)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM project_activity_sessions`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("stored %d rows, %v; want a and b", n, err)
	}

	// An older GET writes nothing. A talk time read now replaces the stored
	// time, earlier ones too; with none now, a stored talk time stands, listed
	// as is, over the app's time however new.
	talked := func(r projectSessionRow) projectSessionRow { r.Talked = true; return r }
	record(50, linkedTo("P"), manual, nil, nil, talked(row("a", "Q", at9, true)))
	if got := stored(); got != "P "+at8+" 0 100" {
		t.Fatalf("after a stale GET a = %q", got)
	}
	record(300, linkedTo("P"), manual, nil, nil, talked(row("a", "P", "2026-12-01T07:00:00Z", false)))
	if got := stored(); got != "P 2026-12-01T07:00:00Z 1 300" {
		t.Fatalf("after an earlier talk time a = %q", got)
	}
	listed := []projectSessionRow{row("a", "P", "2026-12-18T10:00:00Z", false)} // its app reopened it
	record(500, linkedTo("P"), manual, nil, nil, listed...)
	if got := stored(); got != "P 2026-12-01T07:00:00Z 1 300" || listed[0].Updated != "2026-12-01T07:00:00Z" || !listed[0].Talked {
		t.Fatalf("with no talk time now a = %q, listed %+v", got, listed[0])
	}

	for _, c := range []struct {
		name     string
		roots    []projectRootInfo
		manual   map[[3]string]string
		archived map[[3]string]bool
		rows     []projectSessionRow
		want     string
	}{
		{"offline, newest first", linkedTo("P"), manual, nil, nil, "a:P:false b:Q:true"},
		{"a listed under its project", linkedTo("P"), manual, nil, []projectSessionRow{a}, "b:Q:true"},
		{"a's worktree gone", linkedTo("P"), manual, nil, []projectSessionRow{row("a", "", at8, false)}, "a:P:false b:Q:true"},
		{"a moved, b moved out", linkedTo("P"), map[[3]string]string{key("a"): "Q", key("b"): ""}, nil, nil, "a:Q:true"},
		{"b restored to automatic", linkedTo("P"), nil, nil, nil, "a:P:false b:P:false"},
		{"link handed to another project", linkedTo("Q"), nil, nil, nil, ""},
		{"link removed", nil, manual, nil, nil, "b:Q:true"},
		// Archived in its app, b is no source any more; a, merely not listed, still is.
		{"b archived", linkedTo("P"), manual, map[[3]string]bool{key("b"): true}, nil, "a:P:false"},
	} {
		if got := record(600, c.roots, c.manual, c.archived, nil, c.rows...); got != c.want {
			t.Errorf("%s: recorded %q, want %q", c.name, got, c.want)
		}
	}

	// Recorded, a talk time read anew puts the stored time right, and nothing
	// else of it, unless a GET begun later wrote it; b, stored by its app's
	// time before talk times, is listed with none, last.
	talk := map[[3]string]time.Time{key("a"): time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)}
	before, err := loadProjectActivity(db)
	if err != nil {
		t.Fatal(err)
	}
	rec := s.recordProjectActivity(time.Unix(200, 0), linkedTo("P"), manual, nil, before, talk, nil)
	if len(rec) != 2 || rec[0].Session != "a" || rec[0].Updated != "2026-11-24T09:00:00Z" || !rec[0].Talked || rec[1].Session != "b" || rec[1].Updated != "" ||
		stored() != "P 2026-12-01T07:00:00Z 1 300" {
		t.Fatalf("a stale GET's talk time: recorded %+v, stored a = %q", rec, stored())
	}
	record(700, linkedTo("P"), manual, nil, talk)
	if got := stored(); got != "P 2026-11-24T09:00:00Z 1 700" {
		t.Fatalf("after a talk time read anew a = %q", got)
	}
}

func TestProjectActivityKeepsRemovedWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base = projectDirShortPath(base)
	repo, wt := filepath.Join(base, "repo"), filepath.Join(base, "wt")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runProjectGit(t, repo, "init", "-q")
	runProjectGit(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	runProjectGit(t, repo, "worktree", "add", "-q", "-b", "feat", wt)

	h := newTestAPIHub(t, "hub")
	p, err := createHubProject(h.srv.sup.db, hubProjectRequest{Name: "P", Directories: []projectDirectory{{"", repo}}})
	if err != nil {
		t.Fatal(err)
	}
	cands := []projectCandidate{{SessionRef: SessionRef{Kind: "claude", Session: "a", Cwd: wt}, Updated: time.Now()}}
	list := func() (projectSessionRow, []projectSessionRow) {
		t.Helper()
		roots, err := h.srv.listProjectRoots(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		rows := h.srv.assignSessionProjects(roots, nil, cands)
		stored, err := loadProjectActivity(h.srv.sup.db)
		if err != nil {
			t.Fatal(err)
		}
		return rows[0], h.srv.recordProjectActivity(time.Now(), roots, nil, rows, stored, nil, nil)
	}
	if row, rec := list(); row.Project != p.ID || row.bound != repo || len(rec) != 0 {
		t.Fatalf("listed %+v, recorded %+v; want it under P through %s, none recorded", row, rec, repo)
	}
	runProjectGit(t, repo, "worktree", "remove", wt)
	if row, rec := list(); row.Project != "" || len(rec) != 1 || rec[0].Project != p.ID || rec[0].Branch != "feat" {
		t.Fatalf("listed %+v, recorded %+v; want it unclassified, recorded under P on feat", row, rec)
	}

	// A broken store still lists.
	if _, err := h.srv.sup.db.Exec(`DROP TABLE project_activity_sessions`); err != nil {
		t.Fatal(err)
	}
	resp, raw := h.doOwner(http.MethodGet, "/api/super/project-sessions", nil)
	var got struct{ Recorded []projectSessionRow }
	if err := json.Unmarshal(raw, &got); err != nil || resp.StatusCode != http.StatusOK || got.Recorded == nil {
		t.Fatalf("GET with no table = %d %s, want 200 with recorded []", resp.StatusCode, raw)
	}
}

package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestProjectSessionsAutomaticAndManual(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base = projectDirShortPath(base)
	repo, wt, sub := filepath.Join(base, "repo"), filepath.Join(base, "wt"), filepath.Join(base, "repo", "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	runProjectGit(t, repo, "init", "-q")
	runProjectGit(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	runProjectGit(t, repo, "branch", "-M", "main")
	runProjectGit(t, repo, "worktree", "add", "-q", "-b", "feat", wt)
	if err := os.Symlink(repo, filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}

	h := newTestAPIHub(t, "hub")
	h.srv.herdr.attach(&Machine{ID: "mac", Name: "mac", Home: "/Users/m"}) // known, offline
	db := h.srv.sup.db
	one, err1 := createHubProject(db, hubProjectRequest{Name: "One", Directories: []projectDirectory{{"", repo}}})
	two, err2 := createHubProject(db, hubProjectRequest{Name: "Two", Directories: []projectDirectory{{"", sub}, {"mac", "/Users/m/app"}}})
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	const api = "/api/super/project-sessions"

	// Roots: a repository with its worktrees, a plain folder, an offline machine's link kept as stored.
	resp, raw := h.doOwner(http.MethodGet, api, nil)
	var list struct{ Roots []projectRootInfo }
	if err := json.Unmarshal(raw, &list); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET = %d %s", resp.StatusCode, raw)
	}
	var roots []string
	for _, r := range list.Roots {
		roots = append(roots, fmt.Sprintf("%s %s:%s %s %d", r.Project, r.Machine, r.Path, r.Status, len(r.Worktrees)))
	}
	if want := []string{one.ID + " :" + repo + " git 2", two.ID + " :" + sub + " plain 0", two.ID + " mac:/Users/m/app offline 0"}; !slices.Equal(roots, want) {
		t.Fatalf("roots = %q, want %q", roots, want)
	}

	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	var cands []projectCandidate
	for _, c := range [][3]string{
		{"", "root", repo}, {"", "deep", repo + "/a/b"}, {"", "wt", wt + "/x"}, {"", "sub", sub + "/y"},
		{"", "link", base + "/link"}, {"", "sibling", repo + "2"}, {"", "none", ""},
		{"mac", "remote", "~/app/q"}, {"mac", "root", repo},
	} {
		cands = append(cands, projectCandidate{SessionRef: SessionRef{Kind: "claude", Machine: c[0], Session: c[1], Cwd: c[2], ID: "s9"}, Updated: at, Status: "done"})
	}
	name := map[string]string{one.ID: "One", two.ID: "Two", "": "-"}
	// check compares each session's "project|automatic|manual|branch".
	check := func(want map[string]string) {
		t.Helper()
		roots, err := h.srv.listProjectRoots(context.Background())
		manual, err2 := loadSessionProjectOverrides(db)
		if err := errors.Join(err, err2); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, r := range h.srv.assignSessionProjects(roots, manual, cands) {
			if r.ID != "" || r.Updated != "2026-12-01T08:00:00Z" || r.Status != "done" || (r.Session == "remote" && r.Cwd != "~/app/q") {
				t.Errorf("row %+v: want no id, updated/status kept, remote cwd ~/app/q", r)
			}
			got[r.Machine+"/"+r.Session] = fmt.Sprintf("%s|%s|%v|%s", name[r.Project], name[r.Automatic], r.Manual, r.Branch)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("sessions = %v\nwant %v", got, want)
		}
	}
	want := map[string]string{
		"/root": "One|One|false|main", "/deep": "One|One|false|main", "/wt": "One|One|false|feat",
		"/sub": "Two|Two|false|", "/link": "One|One|false|main", "/sibling": "-|-|false|", "/none": "-|-|false|",
		"mac/remote": "Two|Two|false|", "mac/root": "-|-|false|",
	}
	check(want)

	post := func(body map[string]any, code int) {
		t.Helper()
		resp, raw := h.doOwner(http.MethodPost, api, body)
		var r struct {
			OK    bool
			Error string
		}
		_ = json.Unmarshal(raw, &r)
		if ok := code == http.StatusOK; resp.StatusCode != code || r.OK != ok || ok == (r.Error != "") {
			t.Fatalf("POST %v = %d %s, want %d", body, resp.StatusCode, raw, code)
		}
	}
	move := func(machine, session string, project any) map[string]any {
		return map[string]any{"kind": "claude", "machine": machine, "session": session, "project": project}
	}
	// In, out to unclassified, and back to automatic; the same id on another machine is untouched.
	post(move("", "sibling", one.ID), http.StatusOK)
	post(move("", "root", ""), http.StatusOK)
	post(move("", "wt", two.ID), http.StatusOK)
	post(move("", "wt", nil), http.StatusOK)
	want["/sibling"], want["/root"] = "One|-|true|", "-|One|true|main"
	check(want)

	for _, bad := range []map[string]any{
		{"kind": "claude", "session": "root"},
		{"kind": "claude", "session": "root", "project": 1},
		{"kind": "", "session": "root", "project": one.ID},
		{"kind": "claude", "session": "bad id", "project": one.ID},
		{"kind": "claude", "session": "root", "machine": "Mac!", "project": one.ID},
		{"kind": "codex", "session": "019a", "project": one.ID},
	} {
		post(bad, http.StatusBadRequest)
	}
	post(move("", "root", "nope"), http.StatusNotFound)
	check(want)

	post(move("", "root", nil), http.StatusOK)
	want["/root"] = "One|One|false|main"
	check(want)
}

func TestSessionProjectOverridesPersistAcrossReopen(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "herd.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := createHubProject(db, hubProjectRequest{Name: "P"})
	if err != nil {
		t.Fatal(err)
	}
	local, mac, gone := SessionRef{Kind: "claude", Session: "a"}, SessionRef{Kind: "claude", Session: "a", Machine: "mac"}, SessionRef{Kind: "claude", Session: "b"}
	empty, nope := "", "nope"
	err = errors.Join(
		saveSessionProjectOverride(db, local, &p.ID),
		saveSessionProjectOverride(db, mac, &empty),
		saveSessionProjectOverride(db, gone, &p.ID),
		saveSessionProjectOverride(db, gone, nil),
	)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	if db, err = openDB(path); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := saveSessionProjectOverride(db, gone, &nope); !errors.Is(err, errHubProjectNotFound) {
		t.Fatalf("unknown project: %v, want errHubProjectNotFound", err)
	}
	want := map[[3]string]string{{"claude", "", "a"}: p.ID, {"claude", "mac", "a"}: ""}
	if got, err := loadSessionProjectOverrides(db); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("after reopen = %v, %v; want %v", got, err, want)
	}
}

func TestProjectSidebarSessions(t *testing.T) {
	h := newTestAPIHub(t, "sidebar")
	setupTCCGuardTest(t)
	isolateHistory(t)
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("CODEX_HOME", dir)
	p, err := createHubProject(h.sup.db, hubProjectRequest{Name: "Project", Directories: []projectDirectory{{"", dir}}})
	if err != nil {
		t.Fatal(err)
	}
	seen := projectSessionRow{SessionRef: SessionRef{Kind: "claude", Session: "listed", Cwd: dir}, Updated: "2026-12-01T01:02:03Z", Talked: true, Project: p.ID, Automatic: p.ID, bound: dir}
	old := seen
	old.Session = "unlisted"
	if err := saveProjectActivity(h.sup.db, 1, []projectSessionRow{seen, old}); err != nil {
		t.Fatal(err)
	}
	history.Lock()
	history.list, history.loaded = []*Ended{{ID: "h", Kind: "claude", Session: "listed", Cwd: dir, Title: "Changed", CalicoBorn: true, Ended: time.Now()}}, true
	history.Unlock()
	type response struct {
		Sessions, Archived, Recorded []projectSessionRow
		Roots                        []projectRootInfo
	}
	get := func(query string) (response, string) {
		t.Helper()
		resp, raw := h.doOwner(http.MethodGet, "/api/super/project-sessions"+query, nil)
		var r response
		if err := json.Unmarshal(raw, &r); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET: %d %s", resp.StatusCode, raw)
		}
		return r, resp.Header.Get("ETag")
	}
	side, tag := get("?sidebar=1")
	if side.Recorded != nil || len(side.Roots) != 1 || side.Archived == nil || !slices.ContainsFunc(side.Sessions, func(r projectSessionRow) bool {
		return r.Session == seen.Session && r.Project == p.ID && r.Talked && r.Updated == seen.Updated && r.SID != ""
	}) {
		t.Fatalf("sidebar lost project data or included activity: %+v", side)
	}
	stored, err := loadProjectActivity(h.sup.db)
	if err != nil || !slices.ContainsFunc(stored, func(r projectSessionRow) bool { return r.Session == seen.Session && r.Title == "Changed" }) {
		t.Fatalf("sidebar activity: %+v %v", stored, err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/super/project-sessions?sidebar=1", nil)
	req.Header.Set("If-None-Match", tag)
	rec := httptest.NewRecorder()
	h.srv.superProjectSessions(rec, req)
	if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 || rec.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("unchanged sidebar: %d, %d bytes, %v", rec.Code, rec.Body.Len(), rec.Header())
	}
	full, fullTag := get("")
	if tag == fullTag || !reflect.DeepEqual(side.Sessions, full.Sessions) || len(full.Recorded) != 1 || full.Recorded[0].Session != old.Session {
		t.Fatalf("full project list: %+v", full)
	}

	// Only versioned sidebar readers share a base. A cancelled directory
	// probe must not get ahead of a concurrent, still complete answer.
	req.Header.Set(sessionsHeader, "1")
	req.Header.Del("If-None-Match")
	rec = httptest.NewRecorder()
	h.srv.superProjectSessions(rec, req)
	version := jsonObject(t, rec.Body.Bytes())
	if version["recorded"] != nil || version["revision"] != float64(1) || version["stream"] == nil || !variesBySessions(rec.Result()) {
		t.Fatalf("versioned sidebar: %s", rec.Body)
	}
	held := h.srv.projectVersion.held
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	h.srv.superProjectSessions(httptest.NewRecorder(), req.WithContext(ctx))
	if h.srv.projectVersion.held != held {
		t.Fatal("cancelled request published a sidebar snapshot")
	}
	req.Header.Set("If-None-Match", rec.Header().Get("ETag"))
	req.Header.Set(listDeltaHeader, "1")
	rec = httptest.NewRecorder()
	h.srv.superProjectSessions(rec, req)
	if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Fatalf("unchanged versioned sidebar: %d %s", rec.Code, rec.Body)
	}
}

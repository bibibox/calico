package calico

import (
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
	"strings"
	"sync"
	"testing"
)

func TestProjectsAPICreateUpdateList(t *testing.T) {
	s, _, h := newMemoryTestServer(t)
	const create = "/api/super/projects"

	do := func(method, path, body, tok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	body := func(name, desc string) string {
		b, _ := json.Marshal(map[string]string{"name": name, "description": desc})
		return string(b)
	}
	// save POSTs payload and checks the status: 200 returns the project, any
	// other status must carry {"error": ...}.
	save := func(path, payload string, want int) hubProject {
		t.Helper()
		rec := do(http.MethodPost, path, payload, s.token)
		var v struct {
			hubProject
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		if rec.Code != want || (want == http.StatusOK) == (v.Error != "") {
			t.Fatalf("POST %s %s = %d %s, want %d", path, payload, rec.Code, rec.Body.String(), want)
		}
		return v.hubProject
	}

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if rec := do(method, create, body("Alpha", ""), ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s = %d, want 401", method, rec.Code)
		}
	}
	if rec := do(http.MethodGet, create, "", s.token); strings.TrimSpace(rec.Body.String()) != `{"projects":[]}` {
		t.Fatalf("empty list = %d %s, want {\"projects\":[]}", rec.Code, rec.Body.String())
	}

	a := save(create, body("  Alpha  ", " first "), http.StatusOK)
	if a.ID == "" || a.Name != "Alpha" || a.Description != "first" {
		t.Fatalf("created %+v, want trimmed Alpha/first with an id", a)
	}
	b := save(create, body("测试项目", ""), http.StatusOK)
	c := save(create, body(strings.Repeat("项", 16), strings.Repeat("述", 60)), http.StatusOK)
	d := save(create, body("Équipe", ""), http.StatusOK)

	for _, bad := range []string{
		body("", "x"),
		body("   ", ""),
		`{"description":"x"}`,
		body("a\x00b", ""),
		body(strings.Repeat("a", 17), ""),
		body("Delta", strings.Repeat("述", 61)),
		`not json`,
	} {
		save(create, bad, http.StatusBadRequest)
	}
	// Only English letters fold case: "ÉQUIPE" clashes with "Équipe", "équipe" doesn't.
	for _, dup := range []string{body("alpha", ""), body(" ALPHA ", "other"), body("ÉQUIPE", "")} {
		save(create, dup, http.StatusConflict)
	}
	e := save(create, body("équipe", ""), http.StatusOK)

	renamed := save(create+"/"+a.ID, body("Gamma", ""), http.StatusOK)
	if !reflect.DeepEqual(renamed, hubProject{ID: a.ID, N: 1, Name: "Gamma"}) {
		t.Fatalf("renamed %+v, want id kept and full replace", renamed)
	}
	f := save(create, body("alpha", "freed by rename"), http.StatusOK)
	save(create+"/"+a.ID, body("测试项目", ""), http.StatusConflict)
	save(create+"/"+a.ID, body("GAMMA", "own name, new case"), http.StatusOK)
	save(create+"/"+a.ID, body("", ""), http.StatusBadRequest)
	save(create+"/nope", body("Nope", ""), http.StatusNotFound)

	want := []hubProject{
		{ID: a.ID, N: 1, Name: "GAMMA", Description: "own name, new case"},
		{ID: b.ID, N: 2, Name: "测试项目"},
		{ID: c.ID, N: 3, Name: strings.Repeat("项", 16), Description: strings.Repeat("述", 60)},
		{ID: d.ID, N: 4, Name: "Équipe"},
		{ID: e.ID, N: 5, Name: "équipe"},
		{ID: f.ID, N: 6, Name: "alpha", Description: "freed by rename"},
	}
	rec := do(http.MethodGet, create, "", s.token)
	var got struct{ Projects []hubProject }
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || !reflect.DeepEqual(got.Projects, want) {
		t.Fatalf("list = %d %s, want %+v", rec.Code, rec.Body.String(), want)
	}
}

func TestHubProjectsPersistAcrossReopen(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "herd.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	dirs := []projectDirectory{{"", "/work/a"}, {"mac", "/work/a"}}
	a, errA := createHubProject(db, hubProjectRequest{Name: "Alpha", Description: "one", Directories: dirs})
	b, errB := createHubProject(db, hubProjectRequest{Name: "Beta"})
	_, errU := updateHubProject(db, a.ID, hubProjectRequest{Name: "Renamed", Description: "two"}) // keeps dirs
	if err := errors.Join(errA, errB, errU, db.Close()); err != nil {
		t.Fatal(err)
	}

	db, err = openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	want := []hubProject{{ID: a.ID, N: 1, Name: "Renamed", Description: "two", Directories: dirs}, {ID: b.ID, N: 2, Name: "Beta"}}
	if got, err := listHubProjects(db); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("after reopen = %+v, %v; want %+v", got, err, want)
	}
	// Uniqueness lives in the schema, and an id clash must not pass for a duplicate name.
	if _, err := createHubProject(db, hubProjectRequest{Name: "RENAMED"}); !errors.Is(err, errHubProjectDuplicate) {
		t.Fatalf("duplicate name after reopen: %v, want errHubProjectDuplicate", err)
	}
	_, err = db.Exec(`INSERT INTO projects (id, n, name) VALUES (?, 0, 'Fresh')`, b.ID)
	if err == nil || errors.Is(hubProjectWriteErr(err), errHubProjectDuplicate) {
		t.Fatalf("id clash: %v, want a non-duplicate error", err)
	}

	// A v1 database has no directories table: opening it adds one and keeps the projects.
	_, err = db.Exec(`DROP TABLE project_directories`)
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}
	if db, err = openDB(path); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	want[0].Directories = nil
	if got, err := listHubProjects(db); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("after v1 upgrade = %+v, %v; want %+v", got, err, want)
	}
}

func TestHubProjectsConcurrentDuplicateNames(t *testing.T) {
	t.Parallel()
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	names := []string{"Same", "same", "SAME", "sAmE", "Same", "SAME", "same", "Same"}
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() { _, errs[i] = createHubProject(db, hubProjectRequest{Name: name}) })
	}
	wg.Wait()

	created := 0
	for i, err := range errs {
		if err == nil {
			created++
		} else if !errors.Is(err, errHubProjectDuplicate) {
			t.Fatalf("create %q: %v, want errHubProjectDuplicate", names[i], err)
		}
	}
	if got, err := listHubProjects(db); err != nil || created != 1 || len(got) != 1 {
		t.Fatalf("created %d, stored %+v (%v); want exactly one project", created, got, err)
	}
}

func TestHubProjectsConcurrentDirectoryClaims(t *testing.T) {
	t.Parallel()
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	app := projectDirectory{"", "/work/app"}
	errs := make([]error, 8)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = createHubProject(db, hubProjectRequest{Name: string(rune('a' + i)), Directories: []projectDirectory{app}})
		})
	}
	wg.Wait()

	var dirErr *projectDirError
	linked := 0
	for i, err := range errs {
		if err == nil {
			linked++
		} else if !errors.As(err, &dirErr) || dirErr.status != http.StatusConflict {
			t.Fatalf("create %d: %v, want a directory conflict", i, err)
		}
	}
	got, err := listHubProjects(db)
	if err != nil || linked != 1 || len(got) != 1 || !slices.Equal(got[0].Directories, []projectDirectory{app}) {
		t.Fatalf("linked %d, stored %+v (%v); want one project holding %v", linked, got, err, app)
	}

	// A worktree's claim on its repository's other roots binds other projects
	// only, and only on the same machine: the holder swaps one root for the
	// other instead of keeping both.
	wt := projectDirectory{"", "/work/app-wt"}
	claim := func(machine string) []projectDirClaim {
		return []projectDirClaim{{projectDirectory{machine, app.Path}, wt.Path}}
	}
	_, err = createHubProject(db, hubProjectRequest{Name: "wt", Directories: []projectDirectory{wt}, claims: claim("")})
	if !errors.As(err, &dirErr) || dirErr.status != http.StatusConflict || !strings.Contains(dirErr.msg, got[0].Name) {
		t.Fatalf("claimed worktree: %v, want a conflict naming %q", err, got[0].Name)
	}
	own, errOwn := updateHubProject(db, got[0].ID, hubProjectRequest{Name: got[0].Name, Directories: []projectDirectory{wt}, claims: claim("")})
	_, errMac := createHubProject(db, hubProjectRequest{Name: "mac", Directories: []projectDirectory{{"mac", wt.Path}}, claims: claim("mac")})
	if err := errors.Join(errOwn, errMac); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(own.Directories, []projectDirectory{wt}) {
		t.Fatalf("swapped roots to %+v, want only %v", own.Directories, wt)
	}
}

// hubProjectReply is the body of POST /api/super/projects[/{id}].
type hubProjectReply struct {
	hubProject
	Error, Code string
}

// postHubProject POSTs body and checks the status and error code; any status
// but 200 must carry an error.
func postHubProject(t *testing.T, h *testAPIHub, path string, body map[string]any, want int, code string) hubProjectReply {
	t.Helper()
	resp, raw := h.doOwner(http.MethodPost, path, body)
	var r hubProjectReply
	_ = json.Unmarshal(raw, &r)
	if resp.StatusCode != want || r.Code != code || (want == http.StatusOK) == (r.Error != "") {
		t.Fatalf("POST %s %v = %d %s, want %d %q", path, body, resp.StatusCode, raw, want, code)
	}
	return r
}

// projectBody is a save request; nil dirs leaves directories out.
func projectBody(name string, dirs []projectDirectory) map[string]any {
	body := map[string]any{"name": name}
	if dirs != nil {
		body["directories"] = dirs
	}
	return body
}

func TestProjectDirectoriesAPI(t *testing.T) {
	h := newTestAPIHub(t, "hub")
	h.srv.herdr.attach(&Machine{ID: "mac", Name: "mac"}) // known, but offline
	// Paths are written the way the hub stores them, so a link resolved on this
	// machine and one kept as typed for an offline machine are the same string.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base = projectDirShortPath(base)
	a, b, c, file := filepath.Join(base, "a"), filepath.Join(base, "b"), filepath.Join(base, "c"), filepath.Join(base, "file")
	for _, d := range []string{a, b, c} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	const create = "/api/super/projects"
	type dirs = []projectDirectory
	save := func(path string, body map[string]any, want int, code string) hubProjectReply {
		t.Helper()
		return postHubProject(t, h, path, body, want, code)
	}
	list := func(want ...hubProject) {
		t.Helper()
		resp, raw := h.doOwner(http.MethodGet, create, nil)
		var got struct{ Projects []hubProject }
		if err := json.Unmarshal(raw, &got); err != nil || resp.StatusCode != http.StatusOK || !reflect.DeepEqual(got.Projects, want) {
			t.Fatalf("list = %d %s, want %+v", resp.StatusCode, raw, want)
		}
	}

	// One path may be linked on several machines; an offline one is checked later.
	one := save(create, projectBody("One", dirs{{"", a}, {"", b}, {"mac", a}}), http.StatusOK, "")
	if want := (dirs{{"", a}, {"", b}, {"mac", a}}); !slices.Equal(one.Directories, want) {
		t.Fatalf("created with %+v, want %+v", one.Directories, want)
	}
	two := save(create, projectBody("Two", nil), http.StatusOK, "")

	// Directory errors carry their code, name the holder, and save nothing.
	if r := save(create+"/"+two.ID, projectBody("Renamed", dirs{{"", c}, {"", a}}), http.StatusConflict, "project_directory"); !strings.Contains(r.Error, "One") {
		t.Fatalf("conflict error %q, want the holder's name", r.Error)
	}
	for _, bad := range []dirs{
		{{"", c}, {"", c}},
		{{"", "rel/dir"}},
		{{"", filepath.Join(base, "nope")}},
		{{"", file}},
		{{"ghost", c}},
	} {
		save(create+"/"+two.ID, projectBody("Renamed", bad), http.StatusBadRequest, "project_directory")
		save(create, projectBody("Three", bad), http.StatusBadRequest, "project_directory")
	}
	save(create, projectBody("one", dirs{{"", c}}), http.StatusConflict, "")
	list(one.hubProject, two.hubProject)

	two = save(create+"/"+two.ID, projectBody("Two", dirs{{"", c}, {"mac", "/srv/app"}}), http.StatusOK, "")

	// Kept directories skip the checks, so one gone from disk stays linked.
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	if r := save(create+"/"+one.ID, projectBody("One", nil), http.StatusOK, ""); !slices.Equal(r.Directories, one.Directories) {
		t.Fatalf("omitted directories became %+v, want %+v kept", r.Directories, one.Directories)
	}
	one = save(create+"/"+one.ID, projectBody("One", dirs{{"mac", a}, {"", a}}), http.StatusOK, "")
	if want := (dirs{{"mac", a}, {"", a}}); !slices.Equal(one.Directories, want) {
		t.Fatalf("kept %+v, want %+v", one.Directories, want)
	}

	// Unlinking frees a directory for another project and leaves it on disk.
	save(create+"/"+two.ID, projectBody("Two", dirs{{"", c}, {"mac", "/srv/app"}, {"", b}}), http.StatusOK, "")
	if _, err := os.Stat(b); err != nil {
		t.Fatalf("unlinked directory: %v", err)
	}
	save(create+"/"+one.ID, projectBody("One", dirs{}), http.StatusOK, "")
	list(hubProject{ID: one.ID, N: 1, Name: "One"}, hubProject{ID: two.ID, N: 2, Name: "Two", Directories: dirs{{"", c}, {"mac", "/srv/app"}, {"", b}}})
}

func TestProjectDirectoriesGitWorktrees(t *testing.T) {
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
	runProjectGit(t, repo, "worktree", "add", "-q", wt)

	h := newTestAPIHub(t, "hub")
	const create = "/api/super/projects"
	local := func(paths ...string) []projectDirectory {
		dirs := []projectDirectory{}
		for _, p := range paths {
			dirs = append(dirs, projectDirectory{"", p})
		}
		return dirs
	}
	// The roots of one repository go to one project, whichever is linked first.
	one := postHubProject(t, h, create, projectBody("One", local(wt)), http.StatusOK, "")
	two := postHubProject(t, h, create, projectBody("Two", nil), http.StatusOK, "")
	if r := postHubProject(t, h, create+"/"+two.ID, projectBody("Two", local(repo)), http.StatusConflict, "project_directory"); !strings.Contains(r.Error, "One") {
		t.Fatalf("conflict error %q, want the holder's name", r.Error)
	}
	// One project holds one root of a repository, never two at once, whether
	// both are new or one of them is already linked.
	postHubProject(t, h, create, projectBody("Three", local(repo, wt)), http.StatusBadRequest, "project_directory")
	postHubProject(t, h, create+"/"+one.ID, projectBody("One", local(wt, repo)), http.StatusBadRequest, "project_directory")

	// Swapping one root for the other keeps a single link, and a subdirectory
	// of the repository stands alone.
	if r := postHubProject(t, h, create+"/"+one.ID, projectBody("One", local(repo)), http.StatusOK, ""); !slices.Equal(r.Directories, local(repo)) {
		t.Fatalf("swapped roots to %+v, want %+v", r.Directories, local(repo))
	}
	postHubProject(t, h, create+"/"+two.ID, projectBody("Two", local(sub)), http.StatusOK, "")
}

// Deleting a project takes all that is its own, leaves the others alone, and
// files its sessions by their directories again.
func TestDeleteHubProject(t *testing.T) {
	s, _, h := newMemoryTestServer(t)
	db := s.sup.db
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(projectDirShortPath(dir), "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	outer, err1 := createHubProject(db, hubProjectRequest{Name: "Outer", Directories: []projectDirectory{{"", filepath.Dir(sub)}}})
	inner, err2 := createHubProject(db, hubProjectRequest{Name: "Inner", Directories: []projectDirectory{{"", sub}}})
	last, err3 := createHubProject(db, hubProjectRequest{Name: "Last"})
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}
	ref := func(id string) SessionRef { return SessionRef{Kind: "claude", Session: id} }
	own := []string{"project_directories", "project_links", "project_artifacts", "project_artifact_groups", "project_session_overrides", "project_launches"}
	for _, p := range []string{inner.ID, last.ID} {
		_, err1 := db.Exec(`INSERT INTO project_links (id, project, title, url) VALUES (?1, ?1, 'x', 'https://x.dev')`, p)
		_, err2 := db.Exec(`INSERT INTO project_artifacts (project, machine, path, url, title, at, manual, pinned, removed) VALUES (?, '', '/a', '', 'a', 1, 0, 0, 0)`, p)
		_, err3 := db.Exec(`INSERT INTO project_artifact_groups (project, artifact, grp, auto) VALUES (?, 'a', '', 0)`, p)
		err4 := recordProjectLaunch(db, reserveTestSession(t, db, newSessionKey("claude", "", "")), "ps-"+p, "p1", "claude", "", "/tmp", "", p, true)
		if err := errors.Join(err1, err2, err3, err4); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(saveSessionProjectOverride(db, ref("moved"), &inner.ID), saveSessionProjectOverride(db, ref("kept"), &last.ID)); err != nil {
		t.Fatal(err)
	}
	filed := func() string {
		t.Helper()
		roots, err1 := s.listProjectRoots(t.Context())
		manual, err2 := loadSessionProjectOverrides(db)
		if err := errors.Join(err1, err2); err != nil {
			t.Fatal(err)
		}
		names := map[string]string{outer.ID: "Outer", inner.ID: "Inner", last.ID: "Last"}
		var out []string
		for _, c := range [][2]string{{"in", sub}, {"moved", "/elsewhere"}, {"kept", sub}} {
			r := ref(c[0])
			r.Cwd = c[1]
			row := s.assignSessionProjects(roots, manual, []projectCandidate{{SessionRef: r}})[0]
			out = append(out, fmt.Sprintf("%s=%s,%v", c[0], names[row.Project], row.Manual))
		}
		return strings.Join(out, " ")
	}
	if got := filed(); got != "in=Inner,false moved=Inner,true kept=Last,true" {
		t.Fatalf("filed before: %s", got)
	}

	del := func(tok string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/super/projects/"+inner.ID+"/delete", strings.NewReader("{}"))
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if a, b, c := del(""), del(s.token), del(s.token); a != http.StatusUnauthorized || b != http.StatusOK || c != http.StatusNotFound {
		t.Fatalf("delete signed out, once, twice = %d %d %d, want 401 200 404", a, b, c)
	}
	for _, table := range own {
		var gone, kept int
		if err := db.QueryRow(`SELECT count(*) FILTER (WHERE project = ?), count(*) FILTER (WHERE project = ?) FROM `+table, inner.ID, last.ID).Scan(&gone, &kept); err != nil {
			t.Fatal(err)
		}
		if gone != 0 || kept == 0 && table != "project_directories" {
			t.Errorf("%s: %d rows of the deleted project, %d of another", table, gone, kept)
		}
	}
	if got := filed(); got != "in=Outer,false moved=,false kept=Last,true" {
		t.Fatalf("filed after: %s", got)
	}
	if launches, err := loadProjectLaunches(db); err != nil || slices.ContainsFunc(launches, func(l projectLaunch) bool { return l.manual != (l.project == last.ID) }) {
		t.Fatalf("launches = %+v, %v; want only the other project's still filed by hand", launches, err)
	}
	// Its name and directory are free again; the others keep their numbers.
	again, err := createHubProject(db, hubProjectRequest{Name: "Inner", Directories: inner.Directories})
	if err != nil || again.N != 4 {
		t.Fatalf("made again = %+v, %v; want number 4", again, err)
	}
	if left, err := listHubProjects(db); err != nil || len(left) != 3 || left[0].N != 1 || left[1].N != 3 {
		t.Fatalf("left = %+v, %v", left, err)
	}
}

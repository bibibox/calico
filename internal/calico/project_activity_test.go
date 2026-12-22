package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func projectCommitURL(project, machine, path, hash string) string {
	return "/api/super/project-commit?" + url.Values{"project": {project}, "machine": {machine}, "path": {path}, "hash": {hash}}.Encode()
}

func TestProjectActivityAccess(t *testing.T) {
	base := projectLaunchTempDir(t)
	app, other := filepath.Join(base, "app"), filepath.Join(base, "other")
	if err := os.Mkdir(app, 0o755); err != nil {
		t.Fatal(err)
	}
	h := newTestAPIHub(t, "hub")
	h.srv.herdr.attach(&Machine{ID: "mac", Name: "mac", Home: "/Users/m"}) // known, offline
	db := h.srv.sup.db
	one, err1 := createHubProject(db, hubProjectRequest{Name: "One", Directories: []projectDirectory{{"", app}, {"mac", "/Users/m/app"}}})
	_, err2 := createHubProject(db, hubProjectRequest{Name: "Two", Directories: []projectDirectory{{"", other}}})
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a1", 20)
	for _, tc := range []struct {
		why, url string
		code     int
	}{
		{"no project", "/api/super/project-activity", 400},
		{"unknown project", "/api/super/project-activity?project=nope", 404},
		{"commit without project", projectCommitURL("", "", app, hash), 400},
		{"commit of unknown project", projectCommitURL("nope", "", app, hash), 404},
		{"no hash", projectCommitURL(one.ID, "", app, ""), 400},
		{"short hash", projectCommitURL(one.ID, "", app, hash[:12]), 400},
		{"upper-case hash", projectCommitURL(one.ID, "", app, strings.ToUpper(hash)), 400},
		{"another project's directory", projectCommitURL(one.ID, "", other, hash), 404},
		{"spelled otherwise", projectCommitURL(one.ID, "", app+"/", hash), 404},
		{"same path, other machine", projectCommitURL(one.ID, "mac", app, hash), 404},
		{"node link on this machine", projectCommitURL(one.ID, "", "/Users/m/app", hash), 404},
		{"offline machine", projectCommitURL(one.ID, "mac", "/Users/m/app", hash), 503},
	} {
		resp, raw := h.doOwner(http.MethodGet, tc.url, nil)
		var e struct{ Error string }
		if resp.StatusCode != tc.code || json.Unmarshal(raw, &e) != nil || e.Error == "" {
			t.Errorf("%s: %d %s, want %d with an error", tc.why, resp.StatusCode, raw, tc.code)
		}
	}

	// A plain folder has no commits and is not unavailable; the offline machine's link is.
	resp, raw := h.doOwner(http.MethodGet, "/api/super/project-activity?project="+one.ID, nil)
	var view projectActivityView
	if err := json.Unmarshal(raw, &view); err != nil || resp.StatusCode != http.StatusOK || len(view.Commits) != 0 || view.More ||
		view.Limit != projectCommitLimit || !slices.Equal(view.Unavailable, []projectDirectory{{"mac", "/Users/m/app"}}) {
		t.Fatalf("activity = %d %s", resp.StatusCode, raw)
	}

	// The hub doesn't serve the node route, and a paired computer reads neither API.
	if resp, raw := h.doOwner(http.MethodGet, nodeProjectGitPath+"?"+url.Values{"path": {app}}.Encode(), nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("hub served the node route: %d %s", resp.StatusCode, raw)
	}
	code, _ := h.srv.auths.newCode("machine")
	_, tok, err := h.srv.auths.redeem(code, "machine", "laptop", "darwin")
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"/api/super/project-activity?project=" + one.ID, projectCommitURL(one.ID, "", app, hash)} {
		req, _ := http.NewRequest(http.MethodGet, h.http.URL+u, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("paired computer GET %s = %d, want 401", u, resp.StatusCode)
		}
	}
}

// TestProjectActivityNodes reads a project spread over nodes: answers are
// checked and merged, and a machine that can't answer is only unavailable.
func TestProjectActivityNodes(t *testing.T) {
	local := projectLaunchTempDir(t)      // a folder here, linked as an older node's
	studioHome := projectLaunchTempDir(t) // a plain folder on a current node
	h1, h2, h3, h9 := strings.Repeat("1", 40), strings.Repeat("2", 64), strings.Repeat("3", 40), strings.Repeat("9", 40)
	commit := func(hash string, hour int, branch string) map[string]any {
		// machine and path are the node's own claims, never taken.
		return map[string]any{"hash": hash, "title": "t", "time": time.Date(2026, 12, 1, hour, 0, 0, 0, time.UTC), "branch": branch, "machine": "evil", "path": "/etc"}
	}
	var many []any
	for i := range projectCommitLimit + 1 {
		many = append(many, commit(fmt.Sprintf("%040x", i+1), 1, ""))
	}
	files := []any{map[string]any{"path": "a.go", "added": 3, "deleted": 1}, map[string]any{"path": "logo.png", "binary": true}}
	replies := map[string]any{
		"/n/app":       map[string]any{"commits": []any{commit(h1, 9, "feat"), commit(h2, 7, "")}, "more": true},
		"/n/wt":        map[string]any{"commits": []any{commit(h1, 9, "main"), commit(h3, 8, "main")}},
		"/n/two":       map[string]any{"commits": []any{commit(h9, 10, "")}},
		"/n/bad":       map[string]any{"commits": []any{commit("XYZ", 9, "")}},
		"/n/many":      map[string]any{"commits": many},
		"/n/app@" + h1: map[string]any{"commits": []any{commit(h1, 9, "")}, "files": files},
		"/n/app@" + h2: map[string]any{"commits": []any{commit(h3, 8, "")}, "files": files},
		"/n/app@" + h3: map[string]any{"commits": []any{commit(h3, 8, "")}, "files": []any{map[string]any{"path": "a.go", "added": -1}}},
	}
	var mu sync.Mutex
	asked := map[string]bool{}
	mac := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Query().Get("path")
		if hash := r.URL.Query().Get("hash"); hash != "" {
			key += "@" + hash
		}
		mu.Lock()
		asked[key] = true
		mu.Unlock()
		if reply, ok := replies[key]; ok && r.URL.Path == nodeProjectGitPath {
			writeJSON(w, http.StatusOK, reply)
		} else {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "no such commit"})
		}
	}))
	t.Cleanup(mac.Close)
	old := httptest.NewServer(http.NotFoundHandler()) // a node from before the timeline
	t.Cleanup(old.Close)
	studio := httptest.NewServer((&Server{node: true, home: studioHome}).NodeRoutes())
	t.Cleanup(studio.Close)

	h := newTestAPIHub(t, "hub")
	noHerdr := func(context.Context) (net.Conn, error) { return nil, errors.New("no herdr in this test") }
	for _, m := range []struct {
		id, home string
		ts       *httptest.Server
	}{{"mac", "/n", mac}, {"old", h.dir, old}, {"studio", studioHome, studio}} {
		h.srv.herdr.attach(&Machine{ID: m.id, Name: m.id, Home: m.home, Online: true, conn: &herdrConn{dial: noHerdr}, client: projectDirTestClient(m.ts)})
	}
	h.srv.herdr.attach(&Machine{ID: "off", Name: "off", Home: "/o"}) // known, offline; "gone" is unknown
	db := h.srv.sup.db
	one, err1 := createHubProject(db, hubProjectRequest{Name: "One", Directories: []projectDirectory{
		{"mac", "/n/app"}, {"mac", "/n/wt"}, {"mac", "/n/bad"}, {"mac", "/n/many"}, {"mac", "/n/fail"},
		{"old", local}, {"off", "/o/app"}, {"gone", "/g/app"}, {"studio", studioHome},
	}})
	_, err2 := createHubProject(db, hubProjectRequest{Name: "Two", Directories: []projectDirectory{{"mac", "/n/two"}}})
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}

	resp, raw := h.doOwner(http.MethodGet, "/api/super/project-activity?project="+one.ID, nil)
	var view projectActivityView
	if err := json.Unmarshal(raw, &view); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("activity = %d %s", resp.StatusCode, raw)
	}
	var got []string
	for _, c := range view.Commits {
		got = append(got, fmt.Sprintf("%s:%s %s %s %s", c.Machine, c.Path, c.Hash[:1], c.Time.UTC().Format("15"), cmp.Or(c.Branch, "-")))
	}
	if want := []string{"mac:/n/app 1 09 feat", "mac:/n/wt 3 08 main", "mac:/n/app 2 07 -"}; !slices.Equal(got, want) || !view.More {
		t.Errorf("commits = %q more %v, want %q and more", got, view.More, want)
	}
	gone := []projectDirectory{{"mac", "/n/bad"}, {"mac", "/n/many"}, {"mac", "/n/fail"}, {"old", local}, {"off", "/o/app"}, {"gone", "/g/app"}}
	if !slices.Equal(view.Unavailable, gone) {
		t.Errorf("unavailable = %v, want %v", view.Unavailable, gone)
	}
	mu.Lock()
	if asked["/n/two"] {
		t.Error("the node was asked about another project's directory")
	}
	mu.Unlock()

	resp, raw = h.doOwner(http.MethodGet, projectCommitURL(one.ID, "mac", "/n/app", h1), nil)
	var detail projectGitResult
	wantFiles := []projectCommitFile{{Path: "a.go", Added: 3, Deleted: 1}, {Path: "logo.png", Binary: true}}
	if err := json.Unmarshal(raw, &detail); err != nil || resp.StatusCode != http.StatusOK || len(detail.Commits) != 0 || !slices.Equal(detail.Files, wantFiles) {
		t.Errorf("commit detail = %d %s", resp.StatusCode, raw)
	}
	for _, tc := range []struct {
		why, machine, path, hash string
		code                     int
	}{
		{"answered another commit", "mac", "/n/app", h2, http.StatusBadGateway},
		{"negative count", "mac", "/n/app", h3, http.StatusBadGateway},
		{"node failed", "mac", "/n/fail", h1, http.StatusBadGateway},
		{"older node", "old", local, h1, http.StatusBadGateway},
		{"offline", "off", "/o/app", h1, http.StatusServiceUnavailable},
		{"unknown machine", "gone", "/g/app", h1, http.StatusServiceUnavailable},
		{"another project's", "mac", "/n/two", h9, http.StatusNotFound},
	} {
		resp, raw := h.doOwner(http.MethodGet, projectCommitURL(one.ID, tc.machine, tc.path, tc.hash), nil)
		var e struct{ Error string }
		if resp.StatusCode != tc.code || json.Unmarshal(raw, &e) != nil || e.Error == "" {
			t.Errorf("%s: %d %s, want %d with an error", tc.why, resp.StatusCode, raw, tc.code)
		}
	}

	// The node itself only reads absolute paths and full ids.
	for _, q := range []url.Values{{"path": {"rel/dir"}}, {"path": {studioHome}, "hash": {"XYZ"}}} {
		resp, err := studio.Client().Get(studio.URL + nodeProjectGitPath + "?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("node GET %v = %d, want 400", q, resp.StatusCode)
		}
	}
}

// TestProjectActivityCache shows the last list of a directory that can't be
// read now only while it stays linked to the project, after any live copy.
func TestProjectActivityCache(t *testing.T) {
	h1, h2 := strings.Repeat("1", 40), strings.Repeat("2", 40)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	replies := map[string][]projectCommit{
		"/n/a": {{Hash: h1, Title: "a", Time: at}, {Hash: h2, Title: "b", Time: at.Add(-time.Hour)}},
		"/n/b": {{Hash: h2, Title: "b", Time: at.Add(-time.Hour)}},
		"/n/c": nil,
	}
	mac := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if c, ok := replies[r.URL.Query().Get("path")]; ok {
			writeJSON(w, http.StatusOK, projectGitResult{Commits: c})
		} else {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "unreadable"})
		}
	}))
	t.Cleanup(mac.Close)
	h := newTestAPIHub(t, "hub")
	noHerdr := func(context.Context) (net.Conn, error) { return nil, errors.New("no herdr in this test") }
	h.srv.herdr.attach(&Machine{ID: "mac", Name: "mac", Home: "/n", Online: true, conn: &herdrConn{dial: noHerdr}, client: projectDirTestClient(mac)})
	db := h.srv.sup.db
	one, err1 := createHubProject(db, hubProjectRequest{Name: "One", Directories: []projectDirectory{{"mac", "/n/a"}, {"mac", "/n/b"}}})
	two, err2 := createHubProject(db, hubProjectRequest{Name: "Two", Directories: []projectDirectory{{"mac", "/n/c"}}})
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	move := func(project string) func() {
		return func() {
			if _, err := db.Exec(`UPDATE project_directories SET project = ? WHERE machine = 'mac' AND path = '/n/a'`, project); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, step := range []struct {
		why     string
		change  func()
		project string
		want    []string
	}{
		{"read", nil, one.ID, []string{"/n/a 1 false", "/n/a 2 false"}},
		{"unreadable", func() { mu.Lock(); delete(replies, "/n/a"); mu.Unlock() }, one.ID, []string{"/n/a 1 true", "/n/b 2 false", "unavailable /n/a"}},
		{"moved to another project", move(two.ID), two.ID, []string{"unavailable /n/a"}},
		{"left the project", nil, one.ID, []string{"/n/b 2 false"}},
		{"moved back", move(one.ID), one.ID, []string{"/n/b 2 false", "unavailable /n/a"}},
	} {
		if step.change != nil {
			step.change()
		}
		resp, raw := h.doOwner(http.MethodGet, "/api/super/project-activity?project="+step.project, nil)
		var view projectActivityView
		if err := json.Unmarshal(raw, &view); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: activity = %d %s", step.why, resp.StatusCode, raw)
		}
		var got []string
		for _, c := range view.Commits {
			got = append(got, fmt.Sprintf("%s %s %v", c.Path, c.Hash[:1], c.Cached))
		}
		for _, d := range view.Unavailable {
			got = append(got, "unavailable "+d.Path)
		}
		if !slices.Equal(got, step.want) {
			t.Errorf("%s: got %q, want %q", step.why, got, step.want)
		}
	}
}

package calico

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// runProjectGit runs git for test setup, isolated from the developer's config
// and from any GIT_* variables of a surrounding hook.
func runProjectGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	base := []string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}
	cmd := exec.Command("git", append(base, args...)...)
	env := []string{"HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1"}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "HOME=") {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestProjectDirLocalRepositoriesAndFolders(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	srv, _, h := newMemoryTestServer(t)
	home := srv.home
	repo := filepath.Join(home, "my repo")
	if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	runProjectGit(t, repo, "init", "-q")
	runProjectGit(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	runProjectGit(t, repo, "branch", "-M", "main")
	runProjectGit(t, repo, "worktree", "add", "-q", "-b", "feat", filepath.Join(home, "wt feat"))
	runProjectGit(t, repo, "worktree", "add", "-q", "--detach", filepath.Join(home, "wt detached"))
	gone := filepath.Join(home, "wt gone")
	runProjectGit(t, repo, "worktree", "add", "-q", "--detach", gone)
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(repo, filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "file.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// A hub started inside another repository must not lend it to these checks.
	t.Setenv("GIT_DIR", filepath.Join(home, "elsewhere.git"))

	get := func(machine, raw string) (int, projectDirInfo) {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/project-dir?"+url.Values{"machine": {machine}, "path": {raw}}.Encode(), nil)
		req.Header.Set("Authorization", "Bearer "+srv.token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var info projectDirInfo
		var e struct{ Error string }
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
				t.Fatalf("%q: decode %s: %v", raw, rec.Body.String(), err)
			}
		} else if json.Unmarshal(rec.Body.Bytes(), &e) != nil || e.Error == "" {
			t.Fatalf("%q: %d without an error message: %s", raw, rec.Code, rec.Body.String())
		}
		return rec.Code, info
	}

	worktrees := []projectWorktree{
		{Path: repo, Display: "~/my repo", Branch: "main"},
		{Path: filepath.Join(home, "wt detached"), Display: "~/wt detached", Branch: projectDetachedBranch},
		{Path: filepath.Join(home, "wt feat"), Display: "~/wt feat", Branch: "feat"},
	}
	for _, tc := range []struct {
		raw, path, display, status string
		worktrees                  []projectWorktree
	}{
		{"~/my repo", repo, "~/my repo", projectDirGit, worktrees},
		{"~/wt feat/", filepath.Join(home, "wt feat"), "~/wt feat", projectDirGit, worktrees},
		{repo + "/../link", repo, "~/my repo", projectDirGit, worktrees},
		{"~/my repo/sub", filepath.Join(repo, "sub"), "~/my repo/sub", projectDirPlain, nil},
		{"~/wt gone", gone, "~/wt gone", projectDirMissing, nil},
		{"~/file.txt", filepath.Join(home, "file.txt"), "~/file.txt", projectDirMissing, nil},
		{"~/file.txt/x", filepath.Join(home, "file.txt", "x"), "~/file.txt/x", projectDirMissing, nil},
	} {
		code, got := get("", tc.raw)
		if code != http.StatusOK || got.Machine != "" || got.Path != tc.path || got.Display != tc.display || got.Status != tc.status || !slices.Equal(got.Worktrees, tc.worktrees) {
			t.Errorf("%q = %d %+v, want %s %s %s %+v", tc.raw, code, got, tc.status, tc.path, tc.display, tc.worktrees)
		}
	}
	for _, bad := range [][2]string{{"", "relative/dir"}, {"", ""}, {"", "~other/x"}, {"ghost", "/tmp"}} {
		if code, _ := get(bad[0], bad[1]); code != http.StatusBadRequest {
			t.Errorf("machine %q path %q = %d, want 400", bad[0], bad[1], code)
		}
	}
}

func projectDirTestClient(ts *httptest.Server) *http.Client {
	addr := ts.Listener.Addr().String()
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}}}
}

func TestProjectDirRemoteMachines(t *testing.T) {
	t.Parallel()
	hubHome, nodeHome := t.TempDir(), t.TempDir()
	for _, d := range []string{filepath.Join(nodeHome, "proj"), filepath.Join(hubHome, "proj")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A chat in a subdirectory follows the worktree on the node, even when
	// this Hub has an unrelated plain directory under the same name.
	runProjectGit(t, nodeHome, "init", "-q", "-b", "main")
	nodeAPI := httptest.NewServer((&Server{node: true, home: nodeHome}).NodeRoutes())
	t.Cleanup(nodeAPI.Close)
	oldAPI := httptest.NewServer(http.NotFoundHandler()) // a node from before /api/project-dir
	t.Cleanup(oldAPI.Close)

	srv := &Server{home: hubHome, herdr: newHerdr(filepath.Join(hubHome, "herdr.sock"), "hub", hubHome), auths: newAuth(nil, "tok")}
	noHerdr := func(context.Context) (net.Conn, error) { return nil, errors.New("no herdr in this test") }
	mac := &Machine{ID: "mac", Name: "Studio", Home: nodeHome, Online: true, conn: &herdrConn{dial: noHerdr}, client: projectDirTestClient(nodeAPI)}
	srv.herdr.attach(mac)
	// The old node reports the hub's home, where ~/proj does exist: it must not be looked up here.
	srv.herdr.attach(&Machine{ID: "old", Name: "Old", Home: hubHome, Online: true, conn: &herdrConn{dial: noHerdr}, client: projectDirTestClient(oldAPI)})
	code, _ := srv.auths.newCode("machine")
	laptop, _, err := srv.auths.redeem(code, "machine", "laptop", "darwin")
	if err != nil {
		t.Fatal(err)
	}

	if got, err := srv.inspectProjectPath(context.Background(), "mac", "~/proj", true); err != nil ||
		got.Path != nodeHome || got.Machine != "mac" || len(got.Worktrees) != 1 || got.Worktrees[0].Branch != "main" {
		t.Fatalf("enclosing worktree on node = %+v, %v", got, err)
	}
	check := func(machine, raw string, want projectDirInfo) {
		t.Helper()
		got, err := srv.inspectProjectDir(context.Background(), machine, raw)
		if err != nil || got.Machine != want.Machine || got.Path != want.Path || got.Display != want.Display || got.Status != want.Status || len(got.Worktrees) != 0 {
			t.Errorf("%s:%q = %+v, %v; want %+v", machine, raw, got, err, want)
		}
	}
	check("mac", "~/proj", projectDirInfo{Machine: "mac", Path: filepath.Join(nodeHome, "proj"), Display: "~/proj", Status: projectDirPlain})
	check("mac", "~/none", projectDirInfo{Machine: "mac", Path: filepath.Join(nodeHome, "none"), Display: "~/none", Status: projectDirMissing})
	check("old", "~/proj", projectDirInfo{Machine: "old", Path: filepath.Join(hubHome, "proj"), Display: "~/proj", Status: projectDirUnavailable})
	check(laptop.ID, "/srv/app/", projectDirInfo{Machine: laptop.ID, Path: "/srv/app", Display: "/srv/app", Status: projectDirOffline})

	srv.herdr.detach("mac", mac)
	check("mac", "~/proj/./", projectDirInfo{Machine: "mac", Path: filepath.Join(nodeHome, "proj"), Display: "~/proj", Status: projectDirOffline})

	// A never-seen computer has no known home; names and unknown ids never fall back to this machine.
	for _, bad := range [][2]string{{laptop.ID, "~/app"}, {"Studio", "/srv/app"}, {"ghost", "/srv/app"}, {"mac", "proj"}} {
		if got, err := srv.inspectProjectDir(context.Background(), bad[0], bad[1]); err == nil {
			t.Errorf("%s:%q = %+v, want an error", bad[0], bad[1], got)
		}
	}

	for _, tc := range [][3]string{{"mac", "~/a/../b/", filepath.Join(nodeHome, "b")}, {"", "~", hubHome}, {laptop.ID, "/srv//app", "/srv/app"}} {
		if got, err := srv.normalizeProjectDir(tc[0], tc[1]); err != nil || got != tc[2] {
			t.Errorf("normalizeProjectDir(%q, %q) = %q, %v; want %q", tc[0], tc[1], got, err, tc[2])
		}
	}
	if _, err := srv.normalizeProjectDir("ghost", "/srv/app"); err == nil {
		t.Error("normalizeProjectDir accepted an unknown machine")
	}
}

func TestParseProjectWorktreesNul(t *testing.T) {
	t.Parallel()
	out := "worktree /r/main repo\x00HEAD 1\x00branch refs/heads/main\x00\x00" +
		"worktree /r/line\nbreak\x00HEAD 2\x00detached\x00\x00" +
		"worktree /r/gone\x00HEAD 3\x00branch refs/heads/old\x00prunable gitdir file points to non-existent location\x00\x00" +
		"worktree /r/bare.git\x00bare\x00\x00"
	want := []projectGitEntry{
		{path: "/r/main repo", branch: "main", head: "1"},
		{path: "/r/line\nbreak", branch: projectDetachedBranch, head: "2"},
		{path: "/r/gone", branch: "old", head: "3", skip: true},
		{path: "/r/bare.git", skip: true},
	}
	if got := parseProjectWorktrees([]byte(out), 0); !slices.Equal(got, want) {
		t.Fatalf("parse = %+v, want %+v", got, want)
	}
}

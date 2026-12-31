package calico

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"testing/fstest"
	"time"
)

func TestFindGitRepos(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	home, away := t.TempDir(), t.TempDir()
	at := func(parts ...string) string { return filepath.Join(append([]string{home}, parts...)...) }
	initRepo := func(dir string, ago time.Duration) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		runProjectGit(t, dir, "init", "-q")
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		runProjectGit(t, dir, "add", "f")
		runProjectGit(t, dir, "commit", "-q", "-m", "init")
		used := time.Now().Add(-ago)
		if err := os.Chtimes(filepath.Join(dir, ".git", "index"), used, used); err != nil {
			t.Fatal(err)
		}
	}
	initRepo(at("code", "old"), 3*time.Hour)
	initRepo(at("code", "app"), 5*time.Hour) // its worktrees are newer
	runProjectGit(t, at("code", "app"), "worktree", "add", "-q", "--detach", at("code", "app-fix"))
	runProjectGit(t, at("code", "app"), "worktree", "add", "-q", "--detach", filepath.Join(away, "app-far"))
	runProjectGit(t, at("code", "app"), "worktree", "add", "-q", "--detach", at("gone"))
	if err := os.RemoveAll(at("gone")); err != nil {
		t.Fatal(err)
	}
	initRepo(filepath.Join(away, "work", "linked"), 4*time.Hour)
	if err := os.Symlink(filepath.Join(away, "work"), at("work")); err != nil {
		t.Fatal(err)
	}
	// A bare repository in a folder of its own, just used in a worktree; and one alone, seen by its worktrees only.
	initRepo(filepath.Join(away, "seed"), 0)
	if err := os.MkdirAll(at("bare"), 0o700); err != nil {
		t.Fatal(err)
	}
	runProjectGit(t, away, "clone", "-q", "--bare", "seed", at("bare", ".bare"))
	if err := os.WriteFile(at("bare", ".git"), []byte("gitdir: ./.bare\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runProjectGit(t, at("bare"), "worktree", "add", "-q", "--detach", at("bare", "tree"))
	runProjectGit(t, away, "clone", "-q", "--bare", "seed", "alone.git")
	for _, tree := range []string{"alone-1", "alone-2"} {
		runProjectGit(t, filepath.Join(away, "alone.git"), "worktree", "add", "-q", "--detach", at("code", tree))
	}
	for dir, ago := range map[string]time.Duration{at("bare", ".bare"): 6 * time.Hour, filepath.Join(away, "alone.git"): 7 * time.Hour} {
		used := time.Now().Add(-ago)
		indexes, _ := filepath.Glob(filepath.Join(dir, "worktrees", "*", "index"))
		for _, f := range append(indexes, filepath.Join(dir, "HEAD")) {
			if err := os.Chtimes(f, used, used); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A worktree whose repository is gone is an ordinary folder again.
	if err := os.MkdirAll(at("orphan"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at("orphan", ".git"), []byte("gitdir: "+at("nowhere", ".git", "worktrees", "orphan")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// None of these is one to pick: inside a repository, hidden, installed, too deep, a plain folder.
	initRepo(at("code", "old", "vendor", "inner"), 0)
	initRepo(at(".cache", "hidden"), 0)
	initRepo(at("code", "node_modules", "dep"), 0)
	initRepo(at("a", "b", "c", "d", "e", "deep"), 0)
	if err := os.MkdirAll(at("notes"), 0o700); err != nil {
		t.Fatal(err)
	}

	srv := &Server{home: home, node: true, web: fstest.MapFS{}}
	far, err := filepath.EvalSymlinks(away)
	if err != nil {
		t.Fatal(err)
	}
	name := srv.projectDirNamer()
	shown := func(p string) string { s, _ := name(p); return s }
	trees := []string{at("code", "app-fix"), shown(filepath.Join(far, "app-far"))}
	if trees[0] > trees[1] {
		trees[0], trees[1] = trees[1], trees[0]
	}
	want := []DirRepo{
		{Path: at("code", "app"), Worktrees: trees},
		{Path: at("code", "old")},
		{Path: shown(filepath.Join(far, "work", "linked"))},
		{Path: at("bare"), Worktrees: []string{at("bare", "tree")}},
		{Path: at("code", "alone-1"), Worktrees: []string{at("code", "alone-2")}},
	}
	if desktopGOOS == "darwin" {
		want = slices.Delete(want, 2, 3) // there no link is followed
	}
	if got := findGitRepos(t.Context(), home, name); !reflect.DeepEqual(got, want) {
		t.Fatalf("repositories\n got %+v\nwant %+v", got, want)
	}

	// The hub asks the computer they are on, and only when the picker wants them.
	node := httptest.NewServer(srv.NodeRoutes())
	defer node.Close()
	target, _ := url.Parse(node.URL)
	hubHome := t.TempDir()
	herdr := newHerdr(filepath.Join(hubHome, "missing.sock"), "hub", hubHome)
	herdr.attach(&Machine{ID: "mac", Name: "mac", Home: home, Online: true, client: &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cp := req.Clone(req.Context())
			cp.URL.Scheme, cp.URL.Host, cp.RequestURI = target.Scheme, target.Host, ""
			return http.DefaultTransport.RoundTrip(cp)
		}),
	}})
	db, err := openDB(filepath.Join(hubHome, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hub := &Server{herdr: herdr, home: hubHome, sup: &Super{db: db, st: defaultState(hubHome), subs: map[chan struct{}]bool{}}}
	if got := hub.readRemoteDirs(t.Context(), "mac", "~", false, true).Repos; !reflect.DeepEqual(got, want) {
		t.Fatalf("over the hub\n got %+v\nwant %+v", got, want)
	}
	if got := hub.readRemoteDirs(t.Context(), "mac", "~", false, false).Repos; got != nil {
		t.Fatalf("not asked for, yet listed: %+v", got)
	}
}

// Listing repositories must not make macOS ask for a permission: its protected folders are left out.
func TestFindGitReposSkipsMacOSProtectedFolders(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir()) // as git writes its paths; a Mac's /tmp is a link
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"Documents/a", "Library/b", "Library/CloudStorage/Drive/e", "Pictures/c", "code/d"} {
		if err := os.MkdirAll(filepath.Join(home, dir, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Nor through a link, whose target would be read to see what it is.
	for link, to := range map[string]string{"docs": "Documents", "drive": "Library/CloudStorage/Drive"} {
		if err := os.Symlink(filepath.Join(home, to), filepath.Join(home, link)); err != nil {
			t.Fatal(err)
		}
	}
	// A worktree of a repository kept there is one by itself, and not looked into.
	if err := os.MkdirAll(filepath.Join(home, "code/tree/vendored/.git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "code/tree/.git"), []byte("gitdir: "+filepath.Join(home, "Documents/a/.git/worktrees/tree")), 0o600); err != nil {
		t.Fatal(err)
	}
	oldGOOS, oldProbe := desktopGOOS, macOSFDAProbeFn
	desktopGOOS, macOSFDAProbeFn = "darwin", func(string) bool { return false }
	resetMacOSFDACache()
	t.Cleanup(func() { desktopGOOS, macOSFDAProbeFn = oldGOOS, oldProbe; resetMacOSFDACache() })
	name := (&Server{home: home}).projectDirNamer()
	shown := func(dir string) string { s, _ := name(filepath.Join(home, dir)); return s } // a Mac's /private/tmp as /tmp
	got := findGitRepos(t.Context(), home, name)
	if want := []DirRepo{{Path: shown("code/d")}, {Path: shown("code/tree")}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

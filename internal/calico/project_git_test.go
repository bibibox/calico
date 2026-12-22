package calico

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const projectGitTestEpoch = 1_700_000_000

// projectGitAt runs git in dir for test setup, isolated from the developer's
// config, with both commit dates at projectGitTestEpoch+at, and returns its output.
func projectGitAt(t *testing.T, dir string, at int, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	date := fmt.Sprintf("@%d +0000", projectGitTestEpoch+at)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

func TestLocalProjectGitTimeline(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	actual := t.TempDir()
	home := filepath.Join(t.TempDir(), "home") // the spelling projects are saved under
	if err := os.Symlink(actual, home); err != nil {
		t.Fatal(err)
	}
	s := &Server{home: home}
	repo, root := filepath.Join(actual, "my repo"), filepath.Join(home, "my repo")
	if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	projectGitAt(t, repo, 0, "init", "-q")
	projectGitAt(t, repo, 0, "symbolic-ref", "HEAD", "refs/heads/main")
	// A hub started inside another repository must not lend it to these reads.
	t.Setenv("GIT_DIR", filepath.Join(actual, "elsewhere.git"))
	ctx := context.Background()
	if got, err := s.localProjectGit(ctx, root, ""); err != nil || got.Commits != nil {
		t.Fatalf("before the first commit = %+v, %v; want nothing", got, err)
	}

	write := func(dir, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tabbed := "中文 名\t.txt"
	write(repo, "a.txt", "1\n2\n")
	write(repo, "bin.dat", "\x00\x01")
	write(repo, "old name.txt", "x\ny\n")
	projectGitAt(t, repo, 0, "add", "-A")
	projectGitAt(t, repo, 10, "commit", "-q", "-m", "root")
	write(repo, "a.txt", "1\nz\n")
	write(repo, "bin.dat", "\x00\x02")
	projectGitAt(t, repo, 0, "mv", "old name.txt", tabbed)
	projectGitAt(t, repo, 20, "commit", "-q", "-am", "edit")
	feat, detached := filepath.Join(actual, "wt feat"), filepath.Join(actual, "wt detached")
	projectGitAt(t, repo, 0, "worktree", "add", "-q", "--detach", detached)
	projectGitAt(t, detached, 30, "commit", "-q", "--allow-empty", "-m", "detached")
	projectGitAt(t, repo, 0, "worktree", "add", "-q", "-b", "feat", feat)
	write(feat, "f.txt", "f\n")
	projectGitAt(t, feat, 0, "add", "f.txt")
	projectGitAt(t, feat, 40, "commit", "-q", "-m", "feat")
	projectGitAt(t, repo, 50, "merge", "-q", "--no-ff", "-m", "merge feat", "feat")

	hashes := map[string]string{}
	timeline := func(p string) []string {
		t.Helper()
		got, err := s.localProjectGit(ctx, p, "")
		if err != nil || got.More || got.Files != nil {
			t.Fatalf("%s = %+v, %v", p, got, err)
		}
		var brief []string
		for _, c := range got.Commits {
			brief = append(brief, fmt.Sprintf("%s@%s@%d", c.Title, c.Branch, c.Time.Unix()-projectGitTestEpoch))
			hashes[c.Title] = c.Hash
		}
		return brief
	}
	// The bound worktree's branch names every commit it reaches; the detached
	// commit is reachable from no branch.
	if got, want := timeline(root), []string{"merge feat@main@50", "feat@main@40", "detached@@30", "edit@main@20", "root@main@10"}; !slices.Equal(got, want) {
		t.Errorf("root timeline = %q, want %q", got, want)
	}
	if got, want := timeline(filepath.Join(home, "wt feat")), []string{"merge feat@main@50", "feat@feat@40", "detached@@30", "edit@feat@20", "root@feat@10"}; !slices.Equal(got, want) {
		t.Errorf("feat timeline = %q, want %q", got, want)
	}

	for _, tc := range []struct {
		title string
		files []projectCommitFile
	}{
		{"root", []projectCommitFile{{Path: "a.txt", Added: 2}, {Path: "bin.dat", Binary: true}, {Path: "old name.txt", Added: 2}}},
		{"edit", []projectCommitFile{{Path: "a.txt", Added: 1, Deleted: 1}, {Path: "bin.dat", Binary: true}, {Path: "old name.txt", Deleted: 2}, {Path: tabbed, Added: 2}}},
		{"merge feat", []projectCommitFile{{Path: "f.txt", Added: 1}}}, // against the first parent only
		{"detached", nil},
	} {
		got, err := s.localProjectGit(ctx, root, hashes[tc.title])
		if err != nil || len(got.Commits) != 1 || got.Commits[0].Hash != hashes[tc.title] || got.Commits[0].Title != tc.title || !slices.Equal(got.Files, tc.files) {
			t.Errorf("%s = %+v, %v; want files %+v", tc.title, got, err, tc.files)
		}
	}

	for _, p := range []string{filepath.Join(root, "sub"), home} {
		if got, err := s.localProjectGit(ctx, p, ""); err != nil || got.Commits != nil {
			t.Errorf("%s = %+v, %v; want no commits", p, got, err)
		}
	}
	for _, bad := range [][2]string{
		{filepath.Join(home, "gone"), ""},
		{repo, ""}, // not how the directory is named here
		{root, "HEAD"},
		{root, strings.ToUpper(hashes["root"])},
		{root, strings.Repeat("0", 40)},
	} {
		if got, err := s.localProjectGit(ctx, bad[0], bad[1]); err == nil {
			t.Errorf("%q %q = %+v, want an error", bad[0], bad[1], got)
		}
	}
}

func TestLocalProjectGitMore(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Parallel()
	dir := t.TempDir()
	projectGitAt(t, dir, 0, "init", "-q")
	for i := 1; i <= projectCommitLimit+1; i++ {
		projectGitAt(t, dir, i, "commit", "-q", "--allow-empty", "-m", strconv.Itoa(i))
	}
	s := &Server{home: dir}
	got, err := s.localProjectGit(context.Background(), dir, "")
	if err != nil || !got.More || len(got.Commits) != projectCommitLimit || got.Commits[0].Title != "51" || got.Commits[projectCommitLimit-1].Title != "2" {
		t.Fatalf("= %d commits, more %v, %v; want the newest %d and more", len(got.Commits), got.More, err, projectCommitLimit)
	}
	oldest := projectGitAt(t, dir, 0, "rev-list", "--max-parents=0", "HEAD")
	if _, err := s.localProjectGit(context.Background(), dir, oldest); err == nil {
		t.Error("read a commit beyond the timeline")
	}
}

func TestValidProjectHash(t *testing.T) {
	t.Parallel()
	h := strings.Repeat("0a9f", 10)
	for hash, want := range map[string]bool{
		h: true, h + h[:24]: true,
		"": false, h[1:]: false, h + "0": false, strings.ToUpper(h): false, "-" + h[1:]: false, "g" + h[1:]: false,
	} {
		if validProjectHash(hash) != want {
			t.Errorf("validProjectHash(%q) = %v", hash, !want)
		}
	}
}

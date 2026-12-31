package calico

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// dirRepoDepth is how far below home a repository is looked for: ~/go/src/<host>/<org>/<repo>.
const dirRepoDepth = 5

// DirRepo is a git repository on a computer: its main tree and the worktrees linked to it.
type DirRepo struct {
	Path      string   `json:"path"`
	Worktrees []string `json:"worktrees,omitempty"`
}

// foundRepo is a repository findGitRepos came across, by the git directory its trees share.
type foundRepo struct {
	main  string   // its main tree; "" for a bare one
	trees []string // the worktrees linked to it
	used  time.Time
}

// findGitRepos lists the repositories under home, the one worked in last first. It reads the nearest folders
// first and none inside a repository, so a home too big for the time allowed still shows its nearest ones. No git runs.
func findGitRepos(ctx context.Context, home string, name func(string) (string, string)) []DirRepo {
	root, err := filepath.EvalSymlinks(home)
	if home == "" || err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, dirScanTimeout)
	defer cancel()
	found := map[string]*foundRepo{}
	seen := map[string]bool{root: true}
	level := []string{root}
	for depth := 1; depth <= dirRepoDepth && len(level) > 0; depth++ {
		var next []string
		for _, dir := range level {
			if ctx.Err() != nil {
				break
			}
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				p := filepath.Join(dir, e.Name())
				if strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" || macOSAsks(root, p) {
					continue
				}
				if e.Type()&os.ModeSymlink != 0 && depth == 1 && desktopGOOS != "darwin" {
					// ~/work kept on another disk. Not on a Mac, where following one may ask for a permission.
					if p, err = filepath.EvalSymlinks(p); err != nil || !isDir(p) {
						continue
					}
				} else if !e.IsDir() {
					continue
				}
				if seen[p] {
					continue
				}
				seen[p] = true
				if !addGitRepo(found, root, p) {
					next = append(next, p)
				}
			}
		}
		level = next
	}
	list := make([]*foundRepo, 0, len(found))
	for _, r := range found {
		slices.Sort(r.trees)
		if r.main == "" {
			r.main, r.trees = r.trees[0], r.trees[1:]
		}
		list = append(list, r)
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].used.Equal(list[j].used) {
			return list[i].used.After(list[j].used)
		}
		return list[i].main < list[j].main
	})
	var out []DirRepo
	for _, r := range list[:min(len(list), dirMaxResults)] {
		var d DirRepo
		d.Path, _ = name(r.main)
		for _, t := range r.trees {
			shown, _ := name(t)
			d.Worktrees = append(d.Worktrees, shown)
		}
		out = append(out, d)
	}
	return out
}

// addGitRepo adds the repository whose root is dir to found, with every tree of it; false for an ordinary folder.
func addGitRepo(found map[string]*foundRepo, home, dir string) bool {
	gitDir := filepath.Join(dir, ".git")
	fi, err := os.Stat(gitDir)
	if err != nil {
		return false
	}
	if !fi.IsDir() { // a worktree, or a repository kept elsewhere
		if gitDir = readGitPath(gitDir, "gitdir:"); gitDir != "" && macOSAsks(home, gitDir) {
			found[dir] = &foundRepo{main: dir} // all that can be told without asking
			return true
		}
		if gitDir == "" || !isDir(gitDir) {
			return false
		}
	}
	common, linked := gitDir, false
	if c := readGitPath(filepath.Join(gitDir, "commondir"), ""); c != "" {
		common, linked = c, true
	}
	if macOSAsks(home, common) {
		found[dir] = &foundRepo{main: dir}
		return true
	}
	if common, err = filepath.EvalSymlinks(common); err != nil {
		return false
	}
	r := found[common]
	if r == nil {
		r = &foundRepo{used: gitUsed(common)}
		if filepath.Base(common) == ".git" {
			r.main = filepath.Dir(common)
		}
		links, _ := os.ReadDir(filepath.Join(common, "worktrees"))
		for _, l := range links {
			link := filepath.Join(common, "worktrees", l.Name())
			tree := filepath.Dir(readGitPath(filepath.Join(link, "gitdir"), ""))
			if !filepath.IsAbs(tree) || macOSAsks(home, tree) {
				continue
			}
			if tree, err = filepath.EvalSymlinks(tree); err != nil || !isDir(tree) {
				continue
			}
			r.trees = append(r.trees, tree)
			if t := gitUsed(link); t.After(r.used) {
				r.used = t
			}
		}
		found[common] = r
	}
	if !linked {
		r.main = dir
	} else if dir != r.main && !slices.Contains(r.trees, dir) { // moved by hand
		r.trees = append(r.trees, dir)
	}
	return true
}

// macOSAsks reports a place macOS may ask the user about before this process reads it, or that holds no code: its
// protected folders, a home's media and app folders, and disks other than the home's.
func macOSAsks(home, p string) bool {
	if desktopGOOS != "darwin" {
		return false
	}
	rest, inHome := strings.CutPrefix(p, home+"/")
	if shouldSkipMacOSBackgroundPath(home, p) || (!inHome && strings.HasPrefix(p, "/Volumes/")) {
		return true
	}
	top, _, _ := strings.Cut(rest, "/")
	return inHome && slices.Contains([]string{"library", "pictures", "movies", "music", "applications"}, strings.ToLower(top))
}

// readGitPath reads the path git keeps in file after prefix, relative to where the file is; "" when it has none.
func readGitPath(file, prefix string) string {
	b, err := os.ReadFile(file)
	p, ok := strings.CutPrefix(strings.TrimSpace(string(b)), prefix)
	if p = strings.TrimSpace(p); err != nil || !ok || p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(filepath.Dir(file), p)
	}
	return filepath.Clean(p)
}

// gitUsed is when the tree of gitDir last changed its index: a commit, checkout or add.
func gitUsed(gitDir string) time.Time {
	for _, f := range []string{"index", "HEAD"} {
		if fi, err := os.Stat(filepath.Join(gitDir, f)); err == nil {
			return fi.ModTime()
		}
	}
	return time.Time{}
}

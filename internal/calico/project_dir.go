package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Statuses of a directory a project wants to claim (GET /api/project-dir).
const (
	projectDirGit         = "git"         // a repository root (main tree or linked worktree)
	projectDirPlain       = "plain"       // an ordinary directory, including folders inside a repository
	projectDirOffline     = "offline"     // a known computer that is not connected; kept for later checks
	projectDirMissing     = "missing"     // the machine answered: nothing there, or not a directory
	projectDirUnavailable = "unavailable" // the machine could not tell (older node, read error)

	// projectDetachedBranch is a worktree's Branch while its HEAD is detached;
	// git never allows a branch with this name.
	projectDetachedBranch = "HEAD"
	projectGitTimeout     = 2 * time.Second
)

type projectDirInfo struct {
	Machine   string            `json:"machine"`
	Path      string            `json:"path"`
	Display   string            `json:"display"`
	Status    string            `json:"status"`
	Worktrees []projectWorktree `json:"worktrees,omitempty"`
}

type projectWorktree struct {
	Path    string `json:"path"`
	Display string `json:"display"`
	Branch  string `json:"branch"`
}

// getProjectDir previews one directory for the project editor. The hub
// answers for itself and asks nodes through their tunnel; a node only ever
// answers for itself.
func (s *Server) getProjectDir(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	machine := q.Get("machine")
	if s.node {
		machine = ""
	}
	info, err := s.inspectProjectPath(r.Context(), machine, q.Get("path"), q.Get("containing") == "1")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// projectDirHost is what this hub knows about the machine a directory is on.
type projectDirHost struct {
	home   string
	online bool
	client *http.Client // the node API; nil for this machine
}

// lookupProjectDirHost finds a machine by its exact id ("" is this machine),
// never by name. A paired computer the hub has not seen since it started is
// known but offline, with no home.
func (s *Server) lookupProjectDirHost(machine string) (projectDirHost, error) {
	if machine == "" {
		return projectDirHost{home: s.home, online: true}, nil
	}
	if s.herdr != nil {
		s.herdr.mu.RLock()
		m := s.herdr.remote[machine]
		var h projectDirHost
		if m != nil {
			h = projectDirHost{home: m.Home, online: m.Online, client: m.client}
		}
		s.herdr.mu.RUnlock()
		if m != nil {
			return h, nil
		}
	}
	if s.auths != nil {
		if d := s.auths.get(machine); d != nil && d.Kind == "machine" {
			return projectDirHost{}, nil
		}
	}
	return projectDirHost{}, fmt.Errorf("没有找到机器 %q", machine)
}

// normalizeProjectDir turns a typed directory into the absolute path kept for
// machine without touching any disk: "~" becomes that machine's home and the
// result is cleaned lexically.
func (s *Server) normalizeProjectDir(machine, rawPath string) (string, error) {
	h, err := s.lookupProjectDirHost(machine)
	if err != nil {
		return "", err
	}
	return normalizeProjectDirIn(h.home, rawPath)
}

func normalizeProjectDirIn(home, raw string) (string, error) {
	p := strings.TrimSpace(raw)
	switch {
	case p == "":
		return "", errors.New("请填写目录")
	case strings.ContainsRune(p, 0):
		return "", errors.New("目录路径含有非法字符")
	case p == "~" || strings.HasPrefix(p, "~/"):
		if !strings.HasPrefix(home, "/") {
			return "", errors.New("还不知道这台电脑的主目录，请填写绝对路径")
		}
		p = home + p[1:]
	case !strings.HasPrefix(p, "/"):
		return "", errors.New("目录需是绝对路径，或以 ~ 开头")
	}
	return path.Clean(p), nil
}

// inspectProjectDir normalizes rawPath on machine and reports what is there.
// The error is only for requests that can never name a directory (unknown
// machine, relative path); anything about the directory itself is a status.
func (s *Server) inspectProjectDir(ctx context.Context, machine, rawPath string) (projectDirInfo, error) {
	return s.inspectProjectPath(ctx, machine, rawPath, false)
}

// A chat can start below its worktree root. Resolve the enclosing tree on the
// owning machine only. Project bindings still require the exact directory.
func (s *Server) inspectProjectPath(ctx context.Context, machine, rawPath string, containing bool) (projectDirInfo, error) {
	h, err := s.lookupProjectDirHost(machine)
	if err != nil {
		return projectDirInfo{}, err
	}
	p, err := normalizeProjectDirIn(h.home, rawPath)
	if err != nil {
		return projectDirInfo{}, err
	}
	if machine == "" {
		return s.inspectLocalProjectDir(ctx, p, containing), nil
	}
	info := projectDirInfo{Machine: machine, Path: p, Display: tildeFor(h.home, p), Status: projectDirOffline}
	if !h.online {
		return info, nil
	}
	info.Status = projectDirUnavailable
	if h.client != nil {
		if got, ok := fetchNodeProjectDir(ctx, h.client, p, containing); ok {
			got.Machine = machine
			return got, nil
		}
	}
	return info, nil
}

func enclosingWorktree(p string) string {
	for dir := p; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); !errors.Is(err, fs.ErrNotExist) {
			return dir
		}
		if filepath.Dir(dir) == dir {
			return p
		}
	}
}

// fetchNodeProjectDir asks a node about one of its own directories. Anything
// but a well-formed answer (an older node's 404, a dropped tunnel) is false, so
// the caller reports unavailable instead of guessing from the hub's own disk.
func fetchNodeProjectDir(ctx context.Context, client *http.Client, p string, containing bool) (projectDirInfo, bool) {
	ctx, cancel := context.WithTimeout(ctx, dirRemoteTimeout)
	defer cancel()
	q := url.Values{"path": {p}}
	if containing {
		q.Set("containing", "1")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/api/project-dir?"+q.Encode(), nil)
	if err != nil {
		return projectDirInfo{}, false
	}
	resp, err := client.Do(req)
	if err != nil {
		return projectDirInfo{}, false
	}
	defer resp.Body.Close()
	var out projectDirInfo
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out) != nil {
		return projectDirInfo{}, false
	}
	switch out.Status {
	case projectDirGit, projectDirPlain, projectDirMissing, projectDirUnavailable:
	default:
		return projectDirInfo{}, false
	}
	if !isProjectDirPath(out.Path) {
		return projectDirInfo{}, false
	}
	out.Worktrees = slices.DeleteFunc(out.Worktrees, func(wt projectWorktree) bool { return !isProjectDirPath(wt.Path) })
	return out, true
}

func isProjectDirPath(p string) bool { return strings.HasPrefix(p, "/") && path.Clean(p) == p }

// inspectLocalProjectDir looks at p on this machine. Links are resolved so
// every spelling of a directory yields one path, which is then written the way
// people type it: under this machine's home spelling, and /tmp rather than
// macOS's /private/tmp.
func (s *Server) inspectLocalProjectDir(ctx context.Context, p string, containing bool) projectDirInfo {
	info := projectDirInfo{Path: p, Display: tildeFor(s.home, p), Status: projectDirMissing}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			info.Status = projectDirUnavailable
		}
		return info
	}
	if !isDir(resolved) {
		return info
	}
	if containing {
		resolved = enclosingWorktree(resolved)
	}
	name := s.projectDirNamer()
	info.Path, info.Display = name(resolved)
	info.Status = projectDirPlain
	wts := projectGitWorktrees(ctx, resolved, name)
	if slices.ContainsFunc(wts, func(wt projectWorktree) bool { return wt.Path == info.Path }) {
		info.Status, info.Worktrees = projectDirGit, wts
	}
	return info
}

// projectDirNamer names a resolved local directory as a project keeps it: the
// path and its display form.
func (s *Server) projectDirNamer() func(string) (string, string) {
	aliases := s.homeAliases()
	return func(resolved string) (string, string) {
		p := projectDirShortPath(canonicalDirFor(s.home, aliases, resolved))
		return p, tildeFor(s.home, p)
	}
}

// projectDirShortPath writes macOS's /private/tmp, /private/var and
// /private/etc as /tmp, /var and /etc when those really link there.
func projectDirShortPath(p string) string {
	rest, ok := strings.CutPrefix(p, "/private/")
	if !ok {
		return p
	}
	top, _, _ := strings.Cut(rest, "/")
	if top != "tmp" && top != "var" && top != "etc" {
		return p
	}
	if r, err := filepath.EvalSymlinks("/" + top); err != nil || r != "/private/"+top {
		return p
	}
	return "/" + rest
}

// projectGitWorktrees lists the worktrees of the repository whose root is dir
// (main tree first), or nil. Git runs only when dir has its own .git, with
// discovery capped at dir and the caller's GIT_* variables dropped, so a folder
// inside a repository stays plain. Bare, prunable and vanished entries are left
// out. Without git, or when it fails, a repository reads as a plain folder.
func projectGitWorktrees(ctx context.Context, dir string, name func(string) (string, string)) []projectWorktree {
	trees, _ := projectGitTrees(ctx, dir, name)
	var wts []projectWorktree
	for _, t := range trees {
		wts = append(wts, t.projectWorktree)
	}
	return wts
}

// projectGitTree is a listed worktree with its HEAD commit (all zeros while
// its branch is unborn).
type projectGitTree struct {
	projectWorktree
	head string
}

// projectGitTrees is projectGitWorktrees with each HEAD, reporting why git
// could not list them.
func projectGitTrees(ctx context.Context, dir string, name func(string) (string, string)) ([]projectGitTree, error) {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, projectGitTimeout)
	defer cancel()
	out, err := projectGitWorktreeList(ctx, dir, true)
	sep := byte(0)
	if err != nil && ctx.Err() == nil {
		// git before 2.36 has no -z; its line form only breaks on names with newlines.
		out, err = projectGitWorktreeList(ctx, dir, false)
		sep = '\n'
	}
	if err != nil {
		return nil, err
	}
	var trees []projectGitTree
	mainKept := false
	for i, e := range parseProjectWorktrees(out, sep) {
		if e.skip || !filepath.IsAbs(e.path) {
			continue
		}
		resolved, err := filepath.EvalSymlinks(e.path)
		if err != nil || !isDir(resolved) {
			continue
		}
		p, display := name(resolved)
		trees = append(trees, projectGitTree{projectWorktree{Path: p, Display: display, Branch: e.branch}, e.head})
		mainKept = mainKept || i == 0
	}
	rest := trees
	if mainKept {
		rest = trees[1:]
	}
	sort.Slice(rest, func(i, j int) bool { return rest[i].Path < rest[j].Path })
	return trees, nil
}

// projectGitWorktreeList runs `git worktree list --porcelain` read-only.
func projectGitWorktreeList(ctx context.Context, dir string, nul bool) ([]byte, error) {
	args := []string{"worktree", "list", "--porcelain"}
	if nul {
		args = append(args, "-z")
	}
	return projectGitOutput(ctx, dir, args...)
}

type projectGitEntry struct {
	path, branch, head string
	skip               bool // bare, or prunable because its directory is gone
}

func parseProjectWorktrees(out []byte, sep byte) []projectGitEntry {
	var list []projectGitEntry
	for _, field := range strings.Split(string(out), string(sep)) {
		key, val, _ := strings.Cut(field, " ")
		if key == "worktree" {
			list = append(list, projectGitEntry{path: val})
			continue
		}
		if len(list) == 0 {
			continue
		}
		e := &list[len(list)-1]
		switch key {
		case "bare", "prunable":
			e.skip = true
		case "HEAD":
			e.head = val
		case "detached":
			e.branch = projectDetachedBranch
		case "branch":
			e.branch = strings.TrimPrefix(val, "refs/heads/")
		}
	}
	return list
}

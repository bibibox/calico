package calico

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	projectCommitLimit     = 50
	projectCommitTitleCols = 200 // longer subjects end in ".."
	projectGitReadTimeout  = 5 * time.Second
	projectGitOutputMax    = 4 << 20
)

// projectCommit is one commit of a project timeline. Branch is a worktree
// branch shown to reach it, not a claim about where it was made.
type projectCommit struct {
	Hash   string    `json:"hash"`
	Title  string    `json:"title"`
	Time   time.Time `json:"time"`
	Branch string    `json:"branch,omitempty"`
}

type projectCommitFile struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary,omitempty"`
}

type projectGitResult struct {
	Commits []projectCommit     `json:"commits,omitempty"`
	Files   []projectCommitFile `json:"files,omitempty"`
	More    bool                `json:"more,omitempty"`
}

// validProjectHash accepts only a full SHA-1 or SHA-256 commit id in lower case.
func validProjectHash(hash string) bool {
	if len(hash) != 40 && len(hash) != 64 {
		return false
	}
	for i := 0; i < len(hash); i++ {
		if c := hash[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// projectGitNode is a listed commit with its parents.
type projectGitNode struct {
	projectCommit
	parents []string
}

// localProjectGit reads the newest commits reachable from the HEADs of the
// repository bound at path on this machine and its worktrees, newest committer
// time first; with hash, that one listed commit and the files it changed
// against its first parent. path must still be how its directory is named
// here. A folder that is not a worktree root lists no commits and has none to
// detail.
func (s *Server) localProjectGit(ctx context.Context, path, hash string) (projectGitResult, error) {
	if hash != "" && !validProjectHash(hash) {
		return projectGitResult{}, errors.New("提交编号无效")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return projectGitResult{}, err
	}
	name := s.projectDirNamer()
	if p, _ := name(resolved); p != path || !isDir(resolved) {
		return projectGitResult{}, fmt.Errorf("目录 %s 已变更", path)
	}
	ctx, cancel := context.WithTimeout(ctx, projectGitReadTimeout)
	defer cancel()
	trees, err := projectGitTrees(ctx, resolved, name)
	if err != nil {
		return projectGitResult{}, err
	}
	bound := slices.IndexFunc(trees, func(t projectGitTree) bool { return t.Path == path })
	if bound < 0 {
		if hash != "" {
			return projectGitResult{}, errors.New("目录不是 Git 工作树，没有这一条提交")
		}
		return projectGitResult{}, nil
	}
	first := trees[bound]
	trees = append([]projectGitTree{first}, slices.Delete(trees, bound, bound+1)...)
	nodes, more, err := readProjectCommits(ctx, resolved, trees)
	if err != nil {
		return projectGitResult{}, err
	}
	labelProjectCommits(nodes, trees)
	if hash != "" {
		i := slices.IndexFunc(nodes, func(n projectGitNode) bool { return n.Hash == hash })
		if i < 0 {
			return projectGitResult{}, errors.New("最近的提交里没有这一条")
		}
		files, err := readProjectCommitFiles(ctx, resolved, nodes[i])
		if err != nil {
			return projectGitResult{}, err
		}
		return projectGitResult{Commits: []projectCommit{nodes[i].projectCommit}, Files: files}, nil
	}
	res := projectGitResult{More: more}
	for _, n := range nodes {
		res.Commits = append(res.Commits, n.projectCommit)
	}
	slices.SortStableFunc(res.Commits, func(a, b projectCommit) int { return b.Time.Compare(a.Time) })
	return res, nil
}

// readProjectCommits walks once from every distinct born HEAD and returns the
// first projectCommitLimit commits in git's order, and whether there are more.
func readProjectCommits(ctx context.Context, dir string, trees []projectGitTree) ([]projectGitNode, bool, error) {
	var tips []string
	for _, t := range trees {
		if validProjectHash(t.head) && strings.Trim(t.head, "0") != "" && !slices.Contains(tips, t.head) {
			tips = append(tips, t.head)
		}
	}
	if len(tips) == 0 {
		return nil, false, nil
	}
	args := append([]string{"log", "-z", "--no-notes", "--no-color", "--max-count=" + strconv.Itoa(projectCommitLimit+1),
		"--format=%H%x00%P%x00%cI%x00%<(" + strconv.Itoa(projectCommitTitleCols) + ",trunc)%s"}, tips...)
	out, err := projectGitOutput(ctx, dir, append(args, "--")...)
	if err != nil {
		return nil, false, err
	}
	bad := errors.New("无法读取 git 提交记录")
	fields := strings.Split(string(out), "\x00")
	if len(fields)%4 != 1 {
		return nil, false, bad
	}
	var nodes []projectGitNode
	for f := fields; len(f) >= 4; f = f[4:] {
		parents := strings.Fields(f[1])
		at, err := time.Parse(time.RFC3339, f[2])
		if err != nil || !validProjectHash(f[0]) || slices.ContainsFunc(parents, func(p string) bool { return !validProjectHash(p) }) {
			return nil, false, bad
		}
		nodes = append(nodes, projectGitNode{projectCommit{Hash: f[0], Title: strings.TrimRight(f[3], " "), Time: at}, parents})
	}
	if len(nodes) > projectCommitLimit {
		return nodes[:projectCommitLimit], true, nil
	}
	return nodes, false, nil
}

// labelProjectCommits gives each commit the branch of the first tree, in
// order, whose HEAD reaches it through parents among nodes. Once a commit is
// labelled, all its ancestors among nodes are too, so the walk stops there.
func labelProjectCommits(nodes []projectGitNode, trees []projectGitTree) {
	index := make(map[string]int, len(nodes))
	for i, n := range nodes {
		index[n.Hash] = i
	}
	for _, t := range trees {
		if t.Branch == "" || t.Branch == projectDetachedBranch {
			continue
		}
		for stack := []string{t.head}; len(stack) > 0; {
			i, ok := index[stack[len(stack)-1]]
			stack = stack[:len(stack)-1]
			if ok && nodes[i].Branch == "" {
				nodes[i].Branch = t.Branch
				stack = append(stack, nodes[i].parents...)
			}
		}
	}
}

// readProjectCommitFiles counts the lines each file changed in c against its
// first parent, or against nothing for a root commit, without diff text.
func readProjectCommitFiles(ctx context.Context, dir string, c projectGitNode) ([]projectCommitFile, error) {
	args := []string{"diff-tree", "-r", "-z", "--numstat", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-commit-id", "--root"}
	if len(c.parents) > 0 {
		args = append(args, c.parents[0])
	}
	out, err := projectGitOutput(ctx, dir, append(args, c.Hash, "--")...)
	if err != nil {
		return nil, err
	}
	var files []projectCommitFile
	for _, rec := range strings.Split(string(out), "\x00") {
		if rec == "" {
			continue
		}
		f := strings.SplitN(rec, "\t", 3)
		if len(f) != 3 {
			return nil, errors.New("无法读取 git 改动统计")
		}
		file := projectCommitFile{Path: f[2], Binary: f[0] == "-"}
		if !file.Binary {
			if file.Added, err = strconv.Atoi(f[0]); err == nil {
				file.Deleted, err = strconv.Atoi(f[1])
			}
			if err != nil {
				return nil, errors.New("无法读取 git 改动统计")
			}
		}
		files = append(files, file)
	}
	return files, nil
}

// projectGitOutput runs git read-only in dir and returns at most
// projectGitOutputMax bytes of its output. Discovery stops at dir, the
// caller's GIT_* variables are dropped, and repository config can neither run
// anything (hooks, fsmonitor, signature checks) nor reach the network (lazy
// fetches of a partial clone).
func projectGitOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	base := []string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "log.showSignature=false", "-C", dir}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	env := []string{
		"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_NO_REPLACE_OBJECTS=1",
	}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	cmd.WaitDelay = time.Second
	var out projectGitBuffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if out.full {
			return nil, fmt.Errorf("git %s 输出过多", args[0])
		}
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return out.buf.Bytes(), nil
}

// projectGitBuffer keeps output until projectGitOutputMax, then fails the
// write so git stops. The buffer is a named field: embedding it would expose
// ReadFrom, which io.Copy prefers over the bounded Write.
type projectGitBuffer struct {
	buf  bytes.Buffer
	full bool
}

func (b *projectGitBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > projectGitOutputMax {
		b.full = true
		return 0, errors.New("output too long")
	}
	return b.buf.Write(p)
}

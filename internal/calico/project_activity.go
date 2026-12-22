package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"sync"
	"time"
)

// A project's timeline lists the latest commits of every directory it links,
// newest first, and the files of one of them. The Hub reads its own
// directories and asks each node about its own; which session made a commit
// is never inferred. The last list read from each linked directory is kept in
// kv, so one that can't be read now still shows it, marked cached.

const (
	nodeProjectGitPath      = "/api/node/project-git"
	projectActivityTimeout  = 10 * time.Second
	projectGitResponseLimit = 4 << 20
	projectGitPerMachine    = 4 // directories read at once on one machine
)

type projectActivityCommit struct {
	Machine string `json:"machine"`
	Path    string `json:"path"`
	projectCommit
	Cached bool `json:"cached,omitempty"`
}

// projectActivityView is GET /api/super/project-activity. More: some
// directory has commits beyond its latest Limit.
type projectActivityView struct {
	Commits     []projectActivityCommit `json:"commits,omitempty"`
	Unavailable []projectDirectory      `json:"unavailable,omitempty"`
	Limit       int                     `json:"limit"`
	More        bool                    `json:"more"`
}

func (s *Server) superProjectActivity(w http.ResponseWriter, r *http.Request) {
	if p, ok := s.activityProject(w, r.URL.Query().Get("project")); ok {
		writeJSON(w, http.StatusOK, s.projectActivity(r.Context(), p.ID, p.Directories))
	}
}

// superProjectCommit lists the files of one commit, always read live, in a
// directory linked to the project exactly as named.
func (s *Server) superProjectCommit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	hash := q.Get("hash")
	if !validProjectHash(hash) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "hash must be a full commit id"})
		return
	}
	p, ok := s.activityProject(w, q.Get("project"))
	if !ok {
		return
	}
	d := projectDirectory{Machine: q.Get("machine"), Path: q.Get("path")}
	if !slices.Contains(p.Directories, d) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "目录没有关联到这个项目"})
		return
	}
	res, err := s.projectGit(r.Context(), d, hash)
	var bad *projectDirError
	switch {
	case errors.As(err, &bad):
		writeJSON(w, bad.status, map[string]any{"error": bad.msg})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
	default:
		writeJSON(w, http.StatusOK, projectGitResult{Files: res.Files})
	}
}

// activityProject loads project id, itself answering when it can't.
func (s *Server) activityProject(w http.ResponseWriter, id string) (hubProject, bool) {
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "project is required"})
		return hubProject{}, false
	}
	saved, err := queryHubProjects(s.sup.db, id)
	switch {
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
	case len(saved) == 0:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": errHubProjectNotFound.Error()})
	default:
		return saved[0], true
	}
	return hubProject{}, false
}

// projectActivity reads every directory at once: each machine has one
// deadline and a few directories under way, so a slow or dropped machine
// costs one timeout and never holds up another. A commit reachable from
// several directories is listed once, as read from the first that has it:
// this machine's directories before the nodes', each in link order, and any
// read now before a cached one.
func (s *Server) projectActivity(ctx context.Context, project string, dirs []projectDirectory) projectActivityView {
	results := make([]projectGitResult, len(dirs))
	failed := make([]bool, len(dirs))
	byMachine := map[string][]int{}
	for i, d := range dirs {
		byMachine[d.Machine] = append(byMachine[d.Machine], i)
	}
	var wg sync.WaitGroup
	for _, idx := range byMachine {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, projectActivityTimeout)
			defer cancel()
			sem := make(chan struct{}, projectGitPerMachine)
			var mwg sync.WaitGroup
			for _, i := range idx {
				sem <- struct{}{}
				mwg.Go(func() {
					defer func() { <-sem }()
					var err error
					results[i], err = s.projectGit(ctx, dirs[i], "")
					failed[i] = err != nil
				})
			}
			mwg.Wait()
		})
	}
	wg.Wait()

	view := projectActivityView{Limit: projectCommitLimit}
	seen := map[string]bool{}
	add := func(c projectActivityCommit) {
		if !seen[c.Hash] {
			seen[c.Hash] = true
			view.Commits = append(view.Commits, c)
		}
	}
	for _, local := range []bool{true, false} {
		for i, d := range dirs {
			if (d.Machine == "") != local || failed[i] {
				continue
			}
			view.More = view.More || results[i].More
			for _, c := range results[i].Commits {
				add(projectActivityCommit{d.Machine, d.Path, c, false})
			}
		}
	}
	for _, c := range s.cacheProjectActivity(project, dirs, results, failed) {
		c.Cached = true
		add(c)
	}
	for i, d := range dirs {
		if failed[i] {
			view.Unavailable = append(view.Unavailable, d)
		}
	}
	sort.Slice(view.Commits, func(i, j int) bool {
		a, b := view.Commits[i], view.Commits[j]
		if !a.Time.Equal(b.Time) {
			return a.Time.After(b.Time)
		}
		return a.Hash < b.Hash
	})
	return view
}

// cacheProjectActivity saves each list just read in place of its directory's
// last one, keeping only directories linked now, and returns the saved lists
// of those that failed. Storage errors only lose the cache.
func (s *Server) cacheProjectActivity(project string, dirs []projectDirectory, results []projectGitResult, failed []bool) (stale []projectActivityCommit) {
	key := "project_activity:" + project
	var old string
	var saved, keep []projectActivityCommit
	if s.sup.db.QueryRow(`SELECT v FROM kv WHERE k = ?`, key).Scan(&old) == nil {
		_ = json.Unmarshal([]byte(old), &saved)
	}
	for i, d := range dirs {
		if !failed[i] {
			for _, c := range results[i].Commits {
				keep = append(keep, projectActivityCommit{d.Machine, d.Path, c, false})
			}
			continue
		}
		for _, c := range saved {
			if c.Machine == d.Machine && c.Path == d.Path {
				keep = append(keep, c)
				stale = append(stale, c)
			}
		}
	}
	if b, err := json.Marshal(keep); err == nil && string(b) != cmp.Or(old, "null") {
		_, _ = s.sup.db.Exec(upsertKVSQL, key, string(b))
	}
	return stale
}

// projectGit reads directory d for hash ("" = its latest commits): on this
// machine itself, on a node through its tunnel. A node that can't be asked
// or answers badly is never stood in for by this machine. Errors are
// *projectDirError with the status for the commit API.
func (s *Server) projectGit(ctx context.Context, d projectDirectory, hash string) (projectGitResult, error) {
	ctx, cancel := context.WithTimeout(ctx, projectActivityTimeout)
	defer cancel()
	if d.Machine == "" {
		res, err := s.localProjectGit(ctx, d.Path, hash)
		if err != nil {
			return projectGitResult{}, projectDirErr(http.StatusConflict, "无法读取目录 %s 的提交：%v", d.Path, err)
		}
		return res, nil
	}
	h, err := s.lookupProjectDirHost(d.Machine)
	if err != nil || !h.online || h.client == nil {
		return projectGitResult{}, projectDirErr(http.StatusServiceUnavailable, "目录 %s 所在的电脑不在线", d.Path)
	}
	res, ok := fetchNodeProjectGit(ctx, h.client, d.Path, hash)
	if !ok {
		return projectGitResult{}, projectDirErr(http.StatusBadGateway, "目录 %s 所在的电脑没能读出提交", d.Path)
	}
	return res, nil
}

// fetchNodeProjectGit asks a node about one of its own directories; anything
// but a well-formed answer for hash is false.
func fetchNodeProjectGit(ctx context.Context, client *http.Client, p, hash string) (projectGitResult, bool) {
	q := url.Values{"path": {p}}
	if hash != "" {
		q.Set("hash", hash)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node"+nodeProjectGitPath+"?"+q.Encode(), nil)
	if err != nil {
		return projectGitResult{}, false
	}
	resp, err := client.Do(req)
	if err != nil {
		return projectGitResult{}, false
	}
	defer resp.Body.Close()
	var out projectGitResult
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, projectGitResponseLimit)).Decode(&out) != nil {
		return projectGitResult{}, false
	}
	return out, wellFormedProjectGit(out, hash)
}

func wellFormedProjectGit(r projectGitResult, hash string) bool {
	if hash == "" && len(r.Commits) > projectCommitLimit || hash != "" && (len(r.Commits) != 1 || r.Commits[0].Hash != hash) {
		return false
	}
	for _, c := range r.Commits {
		if !validProjectHash(c.Hash) || c.Time.IsZero() {
			return false
		}
	}
	for _, f := range r.Files {
		if f.Path == "" || f.Added < 0 || f.Deleted < 0 {
			return false
		}
	}
	return true
}

// handleNodeProjectGit answers the hub about one of this node's own
// directories, never asking another machine.
func (s *Server) handleNodeProjectGit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p, hash := q.Get("path"), q.Get("hash")
	if !isProjectDirPath(p) || hash != "" && !validProjectHash(hash) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid path or hash"})
		return
	}
	res, err := s.localProjectGit(r.Context(), p, hash)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

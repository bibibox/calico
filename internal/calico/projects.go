package calico

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Projects are user-named groups kept in the Hub SQLite. A project's id is
// random and never changes on rename; lists come back in creation order (n).
// Names are unique via the column's UNIQUE COLLATE NOCASE: English letters
// compare case-insensitively, everything else exactly.
//
// A project also links directories, each a canonical absolute path on one
// machine. A directory belongs to at most one project, and so do the worktree
// roots of one git repository as a group. Links are Hub records only: saving
// inspects newly linked directories but never changes anything on a machine,
// and listing reads SQLite alone.

const (
	maxHubProjectNameRunes        = 32 // a repository's name fits
	maxHubProjectDescriptionRunes = 60
	maxHubProjectDirectories      = 50
)

var (
	errHubProjectNotFound  = errors.New("project not found")
	errHubProjectDuplicate = errors.New("a project with this name already exists")
)

// projectDirectory is a directory on a machine: a node ID, or "" for the Hub's own.
type projectDirectory struct {
	Machine string `json:"machine"`
	Path    string `json:"path"`
}

type hubProject struct {
	ID          string             `json:"id"`
	N           int                `json:"n"` // from 1, by creation; its color, kept when others go
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Directories []projectDirectory `json:"directories,omitempty"`
}

type hubProjectRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Directories replaces the project's: [] clears them, while nil (omitted
	// or null) keeps them, as v1 clients expect.
	Directories []projectDirectory `json:"directories"`
	claims      []projectDirClaim  // set by verifyProjectDirs
}

// projectDirError rejects a directory with status 400 (it can't be linked) or
// 409 (another project holds it); the API tags it code "project_directory".
type projectDirError struct {
	status int
	msg    string
}

func (e *projectDirError) Error() string { return e.msg }

func projectDirErr(status int, format string, args ...any) error {
	return &projectDirError{status: status, msg: fmt.Sprintf(format, args...)}
}

// projectDirClaim is a worktree root of the repository of dir, a directory
// being linked: another project holding it is a conflict too.
type projectDirClaim struct {
	projectDirectory
	dir string
}

// normalize trims both fields and enforces the length limits (in Unicode characters).
func (p hubProjectRequest) normalize() (hubProjectRequest, error) {
	p.Name = strings.TrimSpace(p.Name)
	p.Description = strings.TrimSpace(p.Description)
	switch {
	case p.Name == "":
		return p, errors.New("name is required")
	case strings.ContainsRune(p.Name, 0):
		// NOCASE stops comparing at NUL, so "a\x00b" would clash with "a\x00c".
		return p, errors.New("name must not contain NUL characters")
	case utf8.RuneCountInString(p.Name) > maxHubProjectNameRunes:
		return p, fmt.Errorf("name must be at most %d characters", maxHubProjectNameRunes)
	case utf8.RuneCountInString(p.Description) > maxHubProjectDescriptionRunes:
		return p, fmt.Errorf("description must be at most %d characters", maxHubProjectDescriptionRunes)
	}
	return p, nil
}

func listHubProjects(db *sql.DB) ([]hubProject, error) {
	return queryHubProjects(db, "")
}

// queryHubProjects reads every project, or only project id, with its
// directories, in creation and then save order.
func queryHubProjects(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, id string) ([]hubProject, error) {
	rows, err := q.Query(`SELECT p.id, p.n, p.name, p.description, d.machine, d.path FROM projects p
		LEFT JOIN project_directories d ON d.project = p.id WHERE ? = '' OR p.id = ? ORDER BY p.n, d.rowid`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := []hubProject{}
	for rows.Next() {
		var p hubProject
		var machine, path sql.NullString
		if err := rows.Scan(&p.ID, &p.N, &p.Name, &p.Description, &machine, &path); err != nil {
			return nil, err
		}
		if n := len(projects); n == 0 || projects[n-1].ID != p.ID {
			projects = append(projects, p)
		}
		if path.Valid {
			last := &projects[len(projects)-1]
			last.Directories = append(last.Directories, projectDirectory{machine.String, path.String})
		}
	}
	return projects, rows.Err()
}

func createHubProject(db *sql.DB, req hubProjectRequest) (hubProject, error) {
	id := rand.Text()
	return writeHubProject(db, id, req, `INSERT INTO projects (id, n, name, description) SELECT ?, IFNULL(MAX(n), 0) + 1, ?, ? FROM projects`,
		id, req.Name, req.Description)
}

func updateHubProject(db *sql.DB, id string, req hubProjectRequest) (hubProject, error) {
	return writeHubProject(db, id, req, `UPDATE projects SET name = ?, description = ? WHERE id = ?`, req.Name, req.Description, id)
}

// writeHubProject runs the insert or update of project id and, unless
// req.Directories is nil, replaces its directories, all in one transaction.
// The transaction does no IO besides SQLite, and holds the only connection.
func writeHubProject(db *sql.DB, id string, req hubProjectRequest, query string, args ...any) (hubProject, error) {
	tx, err := db.Begin()
	if err != nil {
		return hubProject{}, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(query, args...)
	if err != nil {
		return hubProject{}, hubProjectWriteErr(err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return hubProject{}, err
	} else if n == 0 {
		return hubProject{}, errHubProjectNotFound
	}
	if req.Directories != nil {
		if err := replaceProjectDirs(tx, id, req.Directories, req.claims); err != nil {
			return hubProject{}, err
		}
	}
	saved, err := queryHubProjects(tx, id)
	if err != nil {
		return hubProject{}, err
	}
	if len(saved) != 1 {
		return hubProject{}, errHubProjectNotFound
	}
	return saved[0], tx.Commit()
}

// deleteHubProject removes project id with its directories, links and outputs.
// Its sessions are filed by their directories again, those moved there by hand
// or started there with none too; what they did stays recorded.
func deleteHubProject(db *sql.DB, id string) error {
	return inTx(db, func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM projects WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return errHubProjectNotFound
		}
		for _, q := range []string{
			`DELETE FROM project_directories WHERE project = ?`,
			`DELETE FROM project_links WHERE project = ?`,
			`DELETE FROM project_artifacts WHERE project = ?`,
			`DELETE FROM project_output_versions WHERE owner = 'project:' || ?`,
			`DELETE FROM project_artifact_groups WHERE project = ?`,
			`DELETE FROM project_session_overrides WHERE project = ?`,
			`UPDATE project_launches SET project = '', manual = 0 WHERE project = ?`,
		} {
			if _, err := tx.Exec(q, id); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`DELETE FROM project_output_blobs WHERE NOT EXISTS (SELECT 1 FROM project_output_versions WHERE hash = project_output_blobs.hash)`)
		return err
	})
}

// replaceProjectDirs makes dirs the directories of project id. It fails if
// another project links any of dirs or claims: checking inside the write
// transaction keeps concurrent saves from both taking one.
func replaceProjectDirs(tx *sql.Tx, id string, dirs []projectDirectory, claims []projectDirClaim) error {
	holder := func(d projectDirectory) (string, error) {
		var name string
		err := tx.QueryRow(`SELECT p.name FROM project_directories d JOIN projects p ON p.id = d.project
			WHERE d.machine = ? AND d.path = ? AND d.project != ?`, d.Machine, d.Path, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return name, err
	}
	for _, d := range dirs {
		if name, err := holder(d); err != nil {
			return err
		} else if name != "" {
			return projectDirErr(http.StatusConflict, "目录 %s 已关联到项目「%s」", d.Path, name)
		}
	}
	for _, c := range claims {
		if name, err := holder(c.projectDirectory); err != nil {
			return err
		} else if name != "" {
			return projectDirErr(http.StatusConflict, "目录 %s 与项目「%s」关联的 %s 属于同一个 Git 仓库", c.dir, name, c.Path)
		}
	}
	if _, err := tx.Exec(`DELETE FROM project_directories WHERE project = ?`, id); err != nil {
		return err
	}
	for _, d := range dirs {
		if _, err := tx.Exec(`INSERT INTO project_directories (project, machine, path) VALUES (?, ?, ?)`, id, d.Machine, d.Path); err != nil {
			return err
		}
	}
	return nil
}

// hubProjectWriteErr maps a name clash to errHubProjectDuplicate. name is the
// table's only UNIQUE column; an id clash reports SQLITE_CONSTRAINT_PRIMARYKEY
// and stays an internal error. SQLite enforces the constraint itself, so it
// rejects concurrent duplicates atomically instead of relying on check-then-write.
func hubProjectWriteErr(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) && se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		return errHubProjectDuplicate
	}
	return err
}

func (s *Server) superProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := listHubProjects(s.sup.db)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": projects})
}

// verifyProjectDirs canonicalizes req.Directories for project id ("" for a
// new one) and rejects repeats. Directories the project already links are
// kept as stored without any IO, so an offline or removed machine never
// blocks an edit; new ones are inspected first.
func (s *Server) verifyProjectDirs(ctx context.Context, id string, req hubProjectRequest) (hubProjectRequest, error) {
	if len(req.Directories) > maxHubProjectDirectories {
		return req, projectDirErr(http.StatusBadRequest, "一个项目最多关联 %d 个目录", maxHubProjectDirectories)
	}
	var old []projectDirectory
	if id != "" {
		saved, err := queryHubProjects(s.sup.db, id)
		if err != nil {
			return req, err
		}
		if len(saved) == 0 {
			return req, errHubProjectNotFound
		}
		old = saved[0].Directories
	}
	dirs := make([]projectDirectory, 0, len(req.Directories))
	for _, d := range req.Directories {
		d.Machine = strings.TrimSpace(d.Machine)
		if !slices.Contains(old, d) {
			var claims []projectDirClaim
			var err error
			if d, claims, err = s.linkableProjectDir(ctx, d, old); err != nil {
				return req, err
			}
			req.claims = append(req.claims, claims...)
		}
		if slices.Contains(dirs, d) {
			return req, projectDirErr(http.StatusBadRequest, "目录 %s 重复", d.Path)
		}
		dirs = append(dirs, d)
	}
	for _, c := range req.claims {
		if slices.Contains(dirs, c.projectDirectory) {
			return req, projectDirErr(http.StatusBadRequest, "目录 %s 与 %s 属于同一个 Git 仓库", c.dir, c.Path)
		}
	}
	req.Directories = dirs
	return req, nil
}

// linkableProjectDir canonicalizes d and checks it is a directory, letting
// one on a known offline machine through to be checked later. A git worktree
// root claims the other worktree roots of its repository.
func (s *Server) linkableProjectDir(ctx context.Context, d projectDirectory, old []projectDirectory) (projectDirectory, []projectDirClaim, error) {
	path, err := s.normalizeProjectDir(d.Machine, d.Path)
	if err != nil {
		return d, nil, projectDirErr(http.StatusBadRequest, "目录无效：%v", err)
	}
	if d.Path = path; slices.Contains(old, d) {
		return d, nil, nil // already linked, spelled differently
	}
	info, err := s.inspectProjectDir(ctx, d.Machine, path)
	if err != nil {
		return d, nil, projectDirErr(http.StatusBadRequest, "无法检查目录 %s：%v", path, err)
	}
	d.Path = cmp.Or(info.Path, path)
	switch info.Status {
	case "git":
		var claims []projectDirClaim
		for _, wt := range info.Worktrees {
			if wt.Path != d.Path {
				claims = append(claims, projectDirClaim{projectDirectory{d.Machine, wt.Path}, d.Path})
			}
		}
		return d, claims, nil
	case "plain", "offline":
		return d, nil, nil
	case "missing":
		return d, nil, projectDirErr(http.StatusBadRequest, "目录 %s 不存在或不是文件夹", cmp.Or(info.Display, d.Path))
	default:
		return d, nil, projectDirErr(http.StatusBadRequest, "无法读取目录 %s", cmp.Or(info.Display, d.Path))
	}
}

// superSaveProject creates a project, or fully replaces the one named by {id};
// omitted directories are kept.
func (s *Server) superSaveProject(w http.ResponseWriter, r *http.Request) {
	var req hubProjectRequest
	if !decode(w, r, &req) {
		return
	}
	req, err := req.normalize()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	id := r.PathValue("id")
	if req.Directories != nil {
		req, err = s.verifyProjectDirs(r.Context(), id, req)
	}
	var p hubProject
	if err == nil && id == "" {
		p, err = createHubProject(s.sup.db, req)
	} else if err == nil {
		p, err = updateHubProject(s.sup.db, id, req)
	}
	var dirErr *projectDirError
	switch {
	case errors.As(err, &dirErr):
		writeJSON(w, dirErr.status, map[string]any{"error": dirErr.msg, "code": "project_directory"})
	case errors.Is(err, errHubProjectDuplicate):
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
	case errors.Is(err, errHubProjectNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
	default:
		writeJSON(w, http.StatusOK, p)
	}
}

func (s *Server) superDeleteProject(w http.ResponseWriter, r *http.Request) {
	switch err := deleteHubProject(s.sup.db, r.PathValue("id")); {
	case errors.Is(err, errHubProjectNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

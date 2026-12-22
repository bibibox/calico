package calico

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A project's links are bookmarks the user keeps on its page, listed in
// creation order (n). They are Hub records only: nothing fetches the URLs,
// and no agent is shown them.

const (
	maxProjectLinkTitleRunes = 100
	maxProjectLinkURLRunes   = 4096
)

var errProjectLinkNotFound = errors.New("链接不存在")

type projectLink struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// projectLinkRequest adds a link (no id), edits link id, or removes it.
type projectLinkRequest struct {
	projectLink
	Remove bool `json:"remove"`
}

// normalize trims title and URL and requires an absolute http(s) URL with a
// host and no credentials.
func (l projectLink) normalize() (projectLink, error) {
	l.Title, l.URL = strings.TrimSpace(l.Title), strings.TrimSpace(l.URL)
	switch n := utf8.RuneCountInString(l.Title); {
	case n == 0 || n > maxProjectLinkTitleRunes:
		return l, errors.New("标题须为 1–100 个字符")
	case l.URL == "":
		return l, errors.New("链接地址不能为空")
	case utf8.RuneCountInString(l.URL) > maxProjectLinkURLRunes:
		return l, errors.New("链接地址最多 4096 个字符")
	case strings.IndexFunc(l.Title+l.URL, badProjectLinkRune) >= 0:
		return l, errors.New("标题或链接地址含有不允许的字符")
	}
	u, err := url.Parse(l.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return l, errors.New("链接地址须为带主机名的 http(s) 网址，且不含用户名或密码")
	}
	return l, nil
}

// badProjectLinkRune is a control character, a bidi override that would
// disguise the text, or U+FFFD, which JSON decoding puts for invalid UTF-8.
func badProjectLinkRune(r rune) bool {
	return unicode.IsControl(r) || r == utf8.RuneError || (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

// projectLinks applies req, unless nil, to the links of project id and returns
// them all, in one transaction. An edit or removal names a link of this project.
func projectLinks(db *sql.DB, project string, req *projectLinkRequest) ([]projectLink, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := tx.QueryRow(`SELECT 1 FROM projects WHERE id = ?`, project).Scan(new(int)); errors.Is(err, sql.ErrNoRows) {
		return nil, errHubProjectNotFound
	} else if err != nil {
		return nil, err
	}
	if req != nil {
		var res sql.Result
		switch {
		case req.ID == "":
			res, err = tx.Exec(`INSERT INTO project_links (id, project, title, url) VALUES (?, ?, ?, ?)`, rand.Text(), project, req.Title, req.URL)
		case req.Remove:
			res, err = tx.Exec(`DELETE FROM project_links WHERE id = ? AND project = ?`, req.ID, project)
		default:
			res, err = tx.Exec(`UPDATE project_links SET title = ?, url = ? WHERE id = ? AND project = ?`, req.Title, req.URL, req.ID, project)
		}
		if err != nil {
			return nil, err
		}
		if n, err := res.RowsAffected(); err != nil {
			return nil, err
		} else if n == 0 {
			return nil, errProjectLinkNotFound
		}
	}
	rows, err := tx.Query(`SELECT id, title, url FROM project_links WHERE project = ? ORDER BY n`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := []projectLink{}
	for rows.Next() {
		var l projectLink
		if err := rows.Scan(&l.ID, &l.Title, &l.URL); err != nil {
			return nil, err
		}
		links = append(links, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return links, tx.Commit()
}

// superProjectLinks lists the links of project {id} (GET), or adds, edits or
// removes one (POST) and returns the links after the change.
func (s *Server) superProjectLinks(w http.ResponseWriter, r *http.Request) {
	var req *projectLinkRequest
	if r.Method == http.MethodPost {
		req = new(projectLinkRequest)
		if !decode(w, r, req) {
			return
		}
		var err error
		if req.Remove && req.ID == "" {
			err = errors.New("删除链接须提供 id")
		} else if !req.Remove {
			req.projectLink, err = req.normalize()
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	}
	links, err := projectLinks(s.sup.db, r.PathValue("id"), req)
	switch {
	case errors.Is(err, errHubProjectNotFound), errors.Is(err, errProjectLinkNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"links": links})
	}
}

package calico

import (
	"database/sql"
	"errors"
	"net/http"
	"time"
)

// The links the user saved from the main chat, newest first. Like a project's
// links (project_links.go) they are Hub records only: nothing fetches the URLs,
// and no agent is shown them.

var errSavedLinkNotFound = errors.New("这个链接已不在收藏里")

type savedLink struct {
	URL   string `json:"url"` // names the link: one is saved once
	Title string `json:"title"`
	Entry string `json:"entry,omitempty"` // the message it was saved from, while that is kept
	At    int64  `json:"at"`              // when it was saved, Unix ms
}

// savedLinkRequest saves a link, renames it, or removes it.
type savedLinkRequest struct {
	savedLink
	Rename bool `json:"rename"`
	Remove bool `json:"remove"`
}

func (r *savedLinkRequest) normalize(now time.Time) error {
	if r.Remove {
		if r.URL == "" {
			return errors.New("取消收藏须提供链接地址")
		}
		return nil
	}
	l, err := projectLink{Title: r.Title, URL: r.URL}.normalize()
	if err != nil {
		return err
	}
	r.Title, r.URL = l.Title, l.URL
	if r.Entry != "" && !isValidEntryID(r.Entry) {
		return errors.New("来源消息的 id 无效")
	}
	// An undone removal comes back at its own time.
	if ms := now.UnixMilli(); r.At <= 0 || r.At > ms {
		r.At = ms
	}
	return nil
}

// savedLinks applies req, unless nil, and returns every saved link, in one
// transaction. Saving a link again, or removing one that is gone, changes
// nothing, so a page that hasn't seen another's change can't undo it.
func savedLinks(db *sql.DB, req *savedLinkRequest) ([]savedLink, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	switch {
	case req == nil:
	case req.Remove:
		_, err = tx.Exec(`DELETE FROM saved_links WHERE url = ?`, req.URL)
	case req.Rename:
		var res sql.Result
		if res, err = tx.Exec(`UPDATE saved_links SET title = ? WHERE url = ?`, req.Title, req.URL); err == nil {
			var n int64
			if n, err = res.RowsAffected(); err == nil && n == 0 {
				err = errSavedLinkNotFound
			}
		}
	default:
		_, err = tx.Exec(`INSERT INTO saved_links (url, title, entry, at) VALUES (?, ?, ?, ?) ON CONFLICT(url) DO NOTHING`,
			req.URL, req.Title, req.Entry, req.At)
	}
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(`SELECT l.url, l.title, COALESCE(e.id, ''), l.at
		FROM saved_links l LEFT JOIN entries e ON e.id = l.entry ORDER BY l.at DESC, l.n DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := []savedLink{}
	for rows.Next() {
		var l savedLink
		if err := rows.Scan(&l.URL, &l.Title, &l.Entry, &l.At); err != nil {
			return nil, err
		}
		links = append(links, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return links, tx.Commit()
}

// superSavedLinks lists the saved links (GET), or saves, renames or removes one
// (POST) and returns them all after the change.
func (s *Server) superSavedLinks(w http.ResponseWriter, r *http.Request) {
	var req *savedLinkRequest
	if r.Method == http.MethodPost {
		req = new(savedLinkRequest)
		if !decode(w, r, req) {
			return
		}
		if err := req.normalize(s.sup.now()); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	}
	links, err := savedLinks(s.sup.db, req)
	switch {
	case errors.Is(err, errSavedLinkNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"links": links})
	}
}

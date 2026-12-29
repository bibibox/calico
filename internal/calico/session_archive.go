package calico

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Archiving a session by hand puts it out of the page's lists until it is
// restored or goes on. Only its record (session_index.go) changes: when, with
// the title and folder it had, so it still lists as archived once its app or
// the history no longer names it. Its conversation is never touched. One in a
// pane is archived as its pane closes (closeArchived). This is apart from an
// app's own archive (projectHistory), which only that app undoes.
//
// It goes on when a pane is bound to it (saveBinding), or once its log has
// talk since, wherever that was (reviveArchived).

// archivedSession is an archived session, its Cwd full on its machine unless
// a reference shortened it to ~ since, and when it was archived (Unix ms).
type archivedSession struct {
	SessionRef
	at int64
}

func archivedSessions(db *sql.DB) (map[sessionKey]archivedSession, error) {
	rs, err := db.Query(`SELECT kind, machine, native, title, cwd, archived FROM sessions WHERE archived > 0 AND native IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	m := map[sessionKey]archivedSession{}
	for rs.Next() {
		var a archivedSession
		if err := rs.Scan(&a.Kind, &a.Machine, &a.Session, &a.Title, &a.Cwd, &a.at); err != nil {
			return nil, err
		}
		m[a.key()] = a
	}
	return m, rs.Err()
}

// archivedNow is archivedSessions for a view: none on a node, with no
// database, or when the read fails (logged).
func (s *Server) archivedNow() map[sessionKey]archivedSession {
	db := s.bindingsDB()
	if db == nil {
		return nil
	}
	m, err := archivedSessions(db)
	if err != nil {
		log.Printf("archived sessions: %v", err)
		return nil
	}
	return m
}

func archiveSession(db *sql.DB, a archivedSession) error {
	return inTx(db, func(tx *sql.Tx) error {
		sid, err := registerSession(tx, a.key())
		if err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE sessions SET archived = ?, title = coalesce(nullif(?, ''), title), cwd = coalesce(nullif(?, ''), cwd) WHERE id = ?`,
			a.at, a.Title, a.Cwd, sid)
		return err
	})
}

// endedFirst puts session k's history entry, if any, first there: archived it
// had no cap (Server.record), so once it is not it might sit past it.
func (s *Server) endedFirst(k sessionKey) {
	for _, e := range s.endedSessions() {
		if e.key() == k {
			c := *e
			s.remember(&c)
			return
		}
	}
}

// restoreArchived takes session k out of the archive.
func (s *Server) restoreArchived(k sessionKey) error {
	s.endedFirst(k)
	_, err := s.sup.db.Exec(`UPDATE sessions SET archived = 0 WHERE kind = ? AND machine = ? AND native = ?`, k[0], k[1], k[2])
	return err
}

// superArchiveSession archives one personal session no pane runs, or restores
// it: one no source lists any more goes to the history, to be found again.
func (s *Server) superArchiveSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionRef
		Archived *bool `json:"archived"`
	}
	if !decode(w, r, &req) {
		return
	}
	ref := SessionRef{Kind: strings.ToLower(req.Kind), Machine: req.Machine, Session: req.Session}
	if req.Archived == nil || !tidySessionRef(&ref) || s.partialCodexRef(ref) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "kind, session and machine must name one agent session, with archived true or false"})
		return
	}
	a, listed, paned := s.personalSession(r.Context(), ref.key())
	if !listed && *req.Archived && slices.Contains(s.seen.sessionPins(), ref.key()) {
		// The pinned record outlives its terminal. Archive the existing display hints.
		listed = true
	}
	var err error
	switch was, archived := s.archivedNow()[ref.key()]; {
	case *req.Archived && !listed:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "没有找到这个会话"})
		return
	case *req.Archived && paned:
		writeJSON(w, http.StatusConflict, map[string]any{"code": "session_running", "error": "这个会话正在窗口里运行，刷新后再归档"})
		return
	case *req.Archived:
		err = archiveSession(s.sup.db, a)
		if err == nil {
			err = s.setSessionPin(ref.key(), false)
		}
	default:
		if archived && !listed {
			s.remember(&Ended{Kind: was.Kind, Machine: was.Machine, Cwd: was.Cwd, Title: was.Title, Session: was.Session, Ended: time.UnixMilli(was.at)})
		}
		err = s.restoreArchived(ref.key())
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// archiveGrace is how long after its pane closed a session may still write what
// it was at, an interrupted turn's mark say, without that bringing it back.
const archiveGrace = 5 * time.Second

// closeArchived closes workspace ws of the pane that runs session k, then
// archives it, so that one that stays open is not archived. Calico's own, or
// one not told yet, closes nothing.
func (s *Server) closeArchived(w http.ResponseWriter, r *http.Request, ws string, k sessionKey) {
	a, listed, _ := s.personalSession(r.Context(), k)
	if !listed {
		writeJSON(w, http.StatusConflict, map[string]any{"code": "action_unavailable", "error": "还没认出这个窗口里的会话，暂时不能归档，可以先直接关闭"})
		return
	}
	if err := s.herdr.Call(r.Context(), "workspace.close", map[string]any{"workspace_id": ws}, nil); err != nil && !isHerdrNotFoundErr(err) {
		fail(w, err)
		return
	}
	a.at = max(a.at, time.Now().Add(archiveGrace).UnixMilli())
	if err := archiveSession(s.sup.db, a); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "会话已关闭，但没能归档：" + err.Error()})
		return
	}
	if err := s.setSessionPin(k, false); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// personalSession is personal session k as its sources list it now, to be
// archived at the later of now and its last activity and talk there (another
// machine's clock may run ahead). listed: some source does, and it is not
// Calico's own; paned: a pane runs it.
func (s *Server) personalSession(ctx context.Context, k sessionKey) (a archivedSession, listed, paned bool) {
	a = archivedSession{SessionRef: SessionRef{Kind: k[0], Machine: k[1], Session: k[2]}, at: time.Now().UnixMilli()}
	if k[1] != "" {
		tctx, cancel := context.WithTimeout(ctx, projectTalkWait)
		t := talkKey{k[0], k[2]}
		talk, _, _ := s.fetchNodeTalk(tctx, k[1], []talkKey{t})
		cancel()
		a.at = max(a.at, talk[t])
	}
	panes := s.paneAgents(ctx)
	paned = slices.ContainsFunc(panes, func(p AgentView) bool { return newSessionKey(p.Kind, p.Session, p.Machine) == k })
	ext, _ := s.hubExternalFacts()
	hist, _ := s.projectHistory()
	for _, r := range s.personalRows(panes, slices.Concat(ext, hist), s.endedSessions()) {
		if r.key() != k {
			continue
		}
		listed = true
		a.at = max(a.at, r.at.UnixMilli())
		if a.Cwd == "" {
			a.Cwd = r.cwd
		}
		if a.Title == "" && !r.untitled {
			a.Title = r.Title
		}
	}
	return a, listed, paned
}

const archivedLookEvery = 30 * time.Second

func (s *Server) watchArchivedLoop(ctx context.Context) {
	tick := time.NewTicker(archivedLookEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.reviveArchived(ctx)
		}
	}
}

// reviveArchived restores the archived sessions that talked since, each by its
// own log's talk time (session_talk.go) whatever lists it or not: merely
// opening one never moves that. Cursor's logs carry no times, so its sessions
// come back only by hand or in a pane. A node is asked apart from sessionTalk,
// whose last answer is the one the lists show.
func (s *Server) reviveArchived(ctx context.Context) {
	away, byMachine := s.archivedNow(), map[string][]talkKey{}
	for k := range away {
		byMachine[k[1]] = append(byMachine[k[1]], talkKey{k[0], k[2]})
	}
	for machine, keys := range byMachine {
		var talk map[talkKey]int64
		mctx, cancel := context.WithTimeout(ctx, projectActivityTimeout)
		if machine == "" {
			talk, _ = s.localTalk(mctx, keys)
		} else {
			talk, _, _ = s.fetchNodeTalk(mctx, machine, keys)
		}
		cancel()
		for t, at := range talk {
			k := sessionKey{t.kind, machine, t.session}
			if at <= away[k].at {
				continue
			}
			if err := s.restoreArchived(k); err != nil {
				log.Printf("restore archived session: %v", err)
			}
		}
	}
}

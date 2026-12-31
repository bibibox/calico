package calico

import (
	"cmp"
	"context"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// projectCandidate is one personal session a project can claim: the sidebar's
// own on the hub and its nodes (live panes, other terminals and apps, ended
// ones), plus the apps' older conversations on this computer; never Calico's
// workers, which belong to no project. Cwd is the full path on its machine, for
// matching directories; it is never shortened or cut. No session ID is given
// out here. Title is its agent's own (a worker's label), "" until it has one.
type projectCandidate struct {
	SessionRef
	Updated time.Time `json:"updated"`
	Status  string    `json:"status"` // candidateWork | candidateConfirm | candidateDone | candidateError | candidateRead
	pane    string    // its live pane, when started from a project (project_launch_binding.go)
	pin     *string   // the project of such a launch with no directory, still without a session
	stale   bool      // only stale samples list it, herdr's or others': its record is read, never made
}

const (
	candidateWork    = "work"    // working
	candidateConfirm = "confirm" // waits for the human to confirm
	candidateDone    = "done"    // finished, not read yet
	candidateError   = "error"   // stopped on an error, looked at or not (as the status sidebar shows it)
	candidateRead    = "read"    // read, idle, or ended
)

// candidateStatus reads a pane's or external session's status.
func candidateStatus(status string) string {
	switch status {
	case workerStatusWorking, workerStatusWaiting, workerStatusStarting, workerStatusRetrying:
		return candidateWork
	case workerStatusBlocked:
		return candidateConfirm
	case workerStatusDone:
		return candidateDone
	case workerStatusError:
		return candidateError
	}
	return candidateRead
}

// projectCandidates are the personal sessions, newest first, one each by kind,
// machine and native session id, unlimited, each with its record's ID and the
// project launches' live panes (project_launch_binding.go); and those archived
// in their apps here (projectHistory). They come from the sidebar's own facts
// (paneAgents, hubExternalFacts, ended) and the apps' older conversations.
func (s *Server) projectCandidates(ctx context.Context) ([]projectCandidate, map[sessionKey]bool, error) {
	panes, ended := s.paneAgents(ctx), s.endedSessions()
	// External discovery can wait for a node. Read the local app indexes
	// in the meantime, then combine the two in their usual priority order.
	var ext []*External
	var wg sync.WaitGroup
	wg.Go(func() { ext, _ = s.hubExternalFacts() })
	hist, archived := s.projectHistory()
	wg.Wait()
	cands := s.collectProjectCandidates(panes, ext, hist, ended, archived)
	cands, err := s.withProjectLaunches(panes, cands)
	return cands, archived, err
}

// collectProjectCandidates merges the sources live first, less Calico's own
// (personalRows): a session listed twice keeps its livest row's status and
// title, its latest time, and a cwd from any row that has one. One archived in
// its app (by kind, machine and native id) is left out from every source
// unless it runs: in a pane, or a live process or turn elsewhere. One only
// stale samples list, herdr's or others', no fresh source nor ended one, is
// stale. A pane counts as it lists, any other source once Calico's own are
// left out.
func (s *Server) collectProjectCandidates(panes []AgentView, ext, hist []*External, ended []*Ended, archived map[sessionKey]bool) []projectCandidate {
	rows := s.personalRows(panes, slices.Concat(ext, hist), ended)
	running, fresh := map[sessionKey]bool{}, make(map[sessionKey]bool, len(rows))
	note := func(k sessionKey, live, stale bool) {
		if live {
			running[k] = true
		}
		if !stale {
			fresh[k] = true
		}
	}
	for _, a := range panes {
		note(newSessionKey(a.Kind, a.Session, a.Machine), true, a.Stale)
	}
	for _, r := range rows {
		note(r.key(), r.live, r.stale)
	}
	out := make([]projectCandidate, 0, len(rows))
	at := make(map[sessionKey]int, len(rows))
	add := func(c projectCandidate) {
		k := c.key()
		if archived[k] && !running[k] {
			return
		}
		if i, ok := at[k]; ok {
			o := &out[i]
			if c.Updated.After(o.Updated) {
				o.Updated = c.Updated
			}
			o.Cwd = cmp.Or(o.Cwd, c.Cwd)
			return
		}
		at[k] = len(out)
		out = append(out, c)
	}
	for _, r := range rows {
		c := projectCandidate{SessionRef: r.SessionRef, Updated: r.at, Status: r.status, stale: !fresh[r.key()]}
		c.Cwd = r.cwd
		if r.untitled {
			c.Title = "" // the page shows it as new, never by its internal name
		}
		add(c)
	}
	slices.SortStableFunc(out, func(a, b projectCandidate) int { return b.Updated.Compare(a.Updated) })
	return out
}

// projectHistory is every conversation this computer's apps index, past the
// sidebar's newest desktopMax of the week, each app read as for its sidebar
// rows: the Claude and Antigravity desktop apps, the Codex App, the
// Antigravity and Cursor CLIs and the Cursor IDE. The Codex App's come from
// index metadata alone; Claude's and Antigravity's are kept only with the
// non-empty transcript reading them would open (claudeTranscripts,
// agyTranscriptByID). archived are those the apps say were archived there, by
// kind, machine ("") and native id; they are not listed. A Codex thread a
// terminal Calico started is on lists as that pane (codexTitleHolds); an
// Antigravity conversation whose transcript carries Calico's prompts is
// Calico's, as on the sidebar (calicoTranscriptMarked; Cursor's rows are
// checked so already).
func (s *Server) projectHistory() (hist []*External, archived map[sessionKey]bool) {
	archived = map[sessionKey]bool{}
	claude := s.claudeDesktopIndex(time.Time{}, -1)
	logged := s.claudeTranscripts(claude)
	brain := filepath.Join(s.agyCLIHome(), "brain") // as findTranscript reads it
	for _, d := range slices.Concat(claude, s.codexAppThreads(time.Time{}, -1),
		s.agyDesktopRows(time.Time{}, -1), s.agyCLIRows(time.Time{}, -1), s.cursorRows(time.Time{}, -1)) {
		switch {
		case d.archived:
			archived[newSessionKey(d.kind, d.session, "")] = true
			continue
		case d.kind == "claude" && !logged[d.session], d.kind == "codex" && s.codexTitleHolds(d.session):
			continue // nothing to read, or its pane's
		case d.kind == "agy":
			p := s.agyTranscriptByID(brain, d.session)
			if fi, err := tccPermGuard.stat(p); err != nil || fi.Size() == 0 || calicoTranscriptMarked(p) {
				continue // nothing to read, or a worker's
			}
		}
		hist = append(hist, &External{ID: d.id, Kind: d.kind, App: d.app, Cwd: d.cwd, Session: d.session, Title: d.title,
			Started: d.created, Updated: d.updated, desktop: true})
	}
	return hist, archived
}

// claudeTranscripts are which of the indexed, unarchived Claude sessions have
// a regular, non-empty transcript at the top of a project directory, as
// findClaudeSessionByID finds one: one pass over the directories' file names,
// whatever their cwd, a stat only for an indexed name. Nothing is read.
func (s *Server) claudeTranscripts(rows []desktopRow) map[string]bool {
	want, got := map[string]bool{}, map[string]bool{}
	for _, d := range rows {
		if !d.archived {
			want[d.session] = true
		}
	}
	if len(want) == 0 {
		return got
	}
	projects := filepath.Join(s.claudeConfigDir(), "projects")
	dirs, _ := tccPermGuard.readDir(projects)
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		dir := filepath.Join(projects, d.Name())
		files, _ := tccPermGuard.readDir(dir)
		for _, f := range files {
			id := claudeSessionID(f.Name())
			if !want[id] || got[id] || !isClaudeCandidateFile(f.Name()) || !f.Type().IsRegular() {
				continue
			}
			if fi, err := tccPermGuard.stat(filepath.Join(dir, f.Name())); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
				got[id] = true
			}
		}
	}
	return got
}

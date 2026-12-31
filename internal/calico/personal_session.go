package calico

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"strings"
	"sync"
	"time"
)

// A personal session keeps its sid across launches. A run owns the right to
// send to its native session until it is closed. The binding changes on
// every launch, including a resume. Pane-backed runs already have this
// information in session_bindings; only runs without a pane live here.
type personalRun struct {
	SID, Binding, Kind, Session string
	Name, Label, Cwd            string
	TitleOnSend                 bool   `json:",omitempty"` // fresh and waiting for its first accepted prompt
	Model, Effort, Permission   string // only an explicit permission may be sent on reconnect
	DisplayPermission           string // inferred from the server; never a launch override
	Created                     time.Time
	Status                      string
}

func personalID(sid string) string { return "local-" + sid }

func (a AgentView) routeID() string { return cmp.Or(a.ID, a.PaneID) }

func (p personalRun) options() nativeCodexOptions {
	return nativeCodexOptions{Name: cmp.Or(p.Label, "新对话"), Cwd: p.Cwd, Model: p.Model, Effort: p.Effort, Permission: p.Permission}
}

func (s *Server) personalTitle(p personalRun) string {
	topic := s.codexThreadName(p.Session)
	if topic == "" || topic == "新对话" || topic == p.Name {
		return cmp.Or(p.Label, "新对话")
	}
	return topic
}

func (s *Server) personalPermission(p personalRun) string {
	if p.Permission != "" {
		return p.Permission
	}
	if p.DisplayPermission == codexCustom {
		return codexCustom
	}
	path, _ := s.findTranscriptByExplicitID(p.Kind, p.Session)
	codexQuestionScanned(path, func(sc *codexQuestionScan) { p.DisplayPermission = cmp.Or(sc.perm, p.DisplayPermission) })
	return p.DisplayPermission
}

func (p personalRun) reply() map[string]any {
	return map[string]any{"id": personalID(p.SID), "backend": p.Kind, "sid": p.SID, "binding": p.Binding, "session": p.Session, "cwd": p.Cwd}
}

type personalRuns struct {
	sync.Mutex
	byID map[string]personalRun
}

// load reads just the Hub's own open runs, including before the first
// state snapshot. Reading a list or history never opens a thread.
func (r *personalRuns) load(db *sql.DB) error {
	if r.byID != nil || db == nil {
		return nil
	}
	rows, err := db.Query(`SELECT p.data,s.id,s.native FROM personal_runs p JOIN sessions s ON p.sid=s.id WHERE s.kind='codex' AND s.machine='' AND s.launched=1`)
	if err != nil {
		return err
	}
	defer rows.Close()
	runs := map[string]personalRun{}
	for rows.Next() {
		var b []byte
		var id, thread string
		if err := rows.Scan(&b, &id, &thread); err != nil {
			return err
		}
		var p personalRun
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		if p.SID == id && p.Binding != "" && p.Session == thread && p.Kind == "codex" {
			runs[personalID(id)] = p
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	r.byID = runs
	return nil
}

func (s *Server) personalByID(id string) *personalRun {
	if !strings.HasPrefix(id, "local-") {
		return nil
	}
	r := &s.personal
	r.Lock()
	defer r.Unlock()
	if err := r.load(s.bindingsDB()); err != nil {
		log.Printf("personal runs: %v", err)
		return nil
	}
	p, ok := r.byID[id]
	if !ok {
		return nil
	}
	return &p
}

func (s *Server) personalList() []personalRun {
	r := &s.personal
	r.Lock()
	defer r.Unlock()
	if err := r.load(s.bindingsDB()); err != nil {
		log.Printf("personal runs: %v", err)
		return nil
	}
	list := make([]personalRun, 0, len(r.byID))
	for _, p := range r.byID {
		list = append(list, p)
	}
	slices.SortFunc(list, func(a, b personalRun) int { return a.Created.Compare(b.Created) })
	return list
}

func (s *Server) personalCodexThreads() map[string]string {
	m := map[string]string{}
	for _, p := range s.personalList() {
		m[p.Session] = personalID(p.SID)
	}
	return m
}

func (s *Server) nativeCodexOptions(thread string) (nativeCodexOptions, bool) {
	for _, p := range s.personalList() {
		if p.Session == thread {
			return p.options(), true
		}
	}
	return nativeCodexOptions{}, false
}

func (s *Server) registerPersonal(id *launchSID, p *personalRun) error {
	r := &s.personal
	r.Lock()
	defer r.Unlock()
	db := s.bindingsDB()
	if err := r.load(db); err != nil {
		return err
	}
	err := inTx(db, func(tx *sql.Tx) error {
		sid, err := bindSession(tx, id.sid, newSessionKey(p.Kind, p.Session, ""))
		if err != nil {
			return err
		}
		p.SID, p.Binding = sid, newBindingToken()
		if _, err = tx.Exec("UPDATE sessions SET archived=0 WHERE id=?", sid); err != nil {
			return err
		}
		b, err := json.Marshal(p)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO personal_runs (sid,data) VALUES (?,?)`, sid, b)
		return err
	})
	if err == nil {
		id.sid, id.binding, id.kept = p.SID, p.Binding, true
		r.byID[personalID(p.SID)] = *p
	}
	return err
}

// A stale command, daemon event or duty clock must not update the next
// run on this sid. No network call or state broadcast holds this lock.
func (s *Server) updatePersonal(run personalRun, change func(*personalRun)) error {
	r := &s.personal
	r.Lock()
	defer r.Unlock()
	id := personalID(run.SID)
	p, ok := r.byID[id]
	if !ok || run.Binding != p.Binding {
		return errors.New("会话已变化，请刷新后重试")
	}
	db := s.bindingsDB()
	if change == nil {
		if _, err := db.Exec("DELETE FROM personal_runs WHERE sid=?", p.SID); err != nil {
			return err
		}
		delete(r.byID, id)
		return nil
	}
	change(&p)
	if p == r.byID[id] {
		return nil
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if _, err = db.Exec("UPDATE personal_runs SET data=? WHERE sid=?", data, p.SID); err != nil {
		return err
	}
	r.byID[id] = p
	return nil
}

func (s *Server) nativeCodexChanged(thread, status string) {
	for _, p := range s.personalList() {
		if p.Session != thread {
			continue
		}
		if status != "" && p.Status != status {
			if err := s.updatePersonal(p, func(v *personalRun) { v.Status = status }); err != nil {
				log.Printf("personal status: %v", err)
			}
		}
		s.wakeState()
		return
	}
}

// personalViews feeds the same read marks, duty clocks and reminders as
// pane-backed sessions. Nothing in this path reaches into a terminal.
func (s *Server) personalViews(now time.Time) []AgentView {
	list := s.personalList()
	out := make([]AgentView, 0, len(list))
	for _, p := range list {
		id := personalID(p.SID)
		topic := s.personalTitle(p)
		v := AgentView{ID: id, Backend: p.Kind, SID: p.SID, Binding: p.Binding, Session: p.Session, IsAgent: true,
			Name: p.Name, Kind: p.Kind, Title: topic, Topic: topic, Cwd: p.Cwd, CreatedAt: &p.Created,
			Run: &[2]string{p.Model, p.Effort}, Model: p.Model, Effort: p.Effort, Perm: s.personalPermission(p),
			ForkedFrom: s.forkOriginOf(p.Kind, p.Session), Foreground: p.Status, Questions: s.nativeCodexQuestions(id), Queue: s.queueOf(p.SID)}
		if p.Status == workerStatusWorking {
			v.Todo = parseTodoProgressFromPlan(s.native.plan(p.Session))
		}
		if p.Status == workerStatusError {
			path, _ := s.findTranscriptByExplicitID(p.Kind, p.Session)
			if path != "" {
				v.LastError = clip(codexTurnFailure(path), 200)
				v.ErrorKind = errorKind(p.Status, v.LastError)
			}
		}
		if p.Status == workerStatusIdle || p.Status == workerStatusDone {
			v.Background = s.nativeCodexBackground(p.Session)
		}
		if len(v.Questions) > 0 || s.agentAskOf(id) != nil {
			v.Working = v.Foreground == workerStatusWorking
			v.Foreground = workerStatusBlocked
		}
		v.life = &paneLife{fg: v.Foreground, failed: v.Foreground == workerStatusError, run: p.Created, errRun: p.Created, duty: true, side: v.sideChat(), first: true, fresh: true}
		if sent := s.seen.sentAt(id); !sent.IsZero() {
			v.SentAt = &sent
		}
		s.seen.look(&v, now)
		v.Actions = paneActions(paneFacts{kind: p.Kind, session: p.Session, agent: true, readable: true, born: true, daemon: true, side: v.sideChat()})
		v.Actions.Terminal = false
		out = append(out, v)
	}
	return out
}

func (s *Server) personalTranscript(p personalRun) *transcript {
	path, format := s.findTranscript(p.Kind, "id", p.Session, "", p.Cwd)
	if path == "" {
		return nil
	}
	return newTranscript(path, format)
}

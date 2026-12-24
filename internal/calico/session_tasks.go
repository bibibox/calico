package calico

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Tasks a personal Claude Code session here puts to the human as sessions of
// their own (its start_session and dismiss_task, claude_tools.go). A proposal
// is a card in the session's chat, open till it is answered, withdrawn
// or a week old, then a line saying what became of it; an offer, or a start the user is said to have asked for, is a
// question on the pane's desk (agent_asks.go) the call waits on. The Hub keeps
// them: a card is never read off a log, and a session starts only on a click
// here, once, whatever the model says it was told.
//
// The new session is this Hub's own as the new-session page's are: in the same
// folder and project, with the same model, fresh with the brief or a fork of
// the conversation. It does not take over a mode that asks for no leave.

const (
	taskOpen     = "open"      // a card, waiting
	taskChosen   = "chosen"    // an offer the user took: its brief is to come
	taskStarting = "starting"  // claimed: no other answer counts
	taskStarted  = "started"   // its session has the brief
	taskUnsent   = "unsent"    // its session is up, the brief left for the user to send there
	taskEditing  = "editing"   // a draft on the new-session page, no session yet
	taskHere     = "here"      // to be done in the session that proposed it
	taskGone     = "dismissed" // passed over
	taskBack     = "withdrawn" // by the session that proposed it

	taskKeep     = 7 * 24 * time.Hour
	chosenKeep   = time.Hour
	maxOpenTasks = 3 // of one session
	maxTasks     = 200
	tasksKV      = "session_tasks"

	askSession = "session" // askCall.Kind: a task (What) for a session of its own
	actSession = "session" // Choice.Act
	actHere    = "here"
)

type sessionTask struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Prompt     string    `json:"prompt,omitempty"`
	Background string    `json:"background,omitempty"`
	Context    string    `json:"context,omitempty"` // fresh | fork
	State      string    `json:"state"`
	At         time.Time `json:"at"`
	Pane       string    `json:"pane"`
	Born       time.Time `json:"born"`              // the run of Pane that proposed it (Herdr.BornAt)
	Session    string    `json:"session,omitempty"` // its Claude session, whichever pane reopens that
	Started    string    `json:"started,omitempty"` // the pane it runs in
	SID        string    `json:"sid,omitempty"`     // and this Hub's record of the session there, whichever pane has it later
}

type taskDesk struct {
	mu     sync.Mutex
	loaded bool
	list   []*sessionTask // oldest first
}

// withTasks runs fn on the tasks still kept, alone, and saves what it says it changed.
func (s *Server) withTasks(fn func(d *taskDesk) (changed bool)) {
	d := &s.tasks
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.loaded {
		d.loaded = true
		if raw, ok := s.sup.loadKV(tasksKV); ok {
			json.Unmarshal([]byte(raw), &d.list)
		}
		for _, t := range d.list {
			if t != nil && t.State == taskStarting { // the Hub went mid-start: it may well run, so never again
				t.State = taskStarted
			}
		}
	}
	n := len(d.list)
	d.list = slices.DeleteFunc(d.list, func(t *sessionTask) bool {
		return t == nil || time.Since(t.At) > taskKeep || t.State == taskChosen && time.Since(t.At) > chosenKeep
	})
	changed := fn(d)
	if over := len(d.list) - maxTasks; over > 0 {
		d.list = slices.Delete(d.list, 0, over)
	}
	if !changed && len(d.list) == n || !s.sup.hasDB() {
		return
	}
	b, _ := json.Marshal(d.list)
	if err := s.sup.saveKV(tasksKV, string(b)); err != nil {
		log.Printf("save session tasks: %v", err)
	}
}

// taskOwner is what a task of the session in pane is known by.
func (s *Server) taskOwner(pane string) (born time.Time, session string) {
	if _, session = s.paneSession(pane); session == "" {
		session = s.boundSessionFor("claude", pane)
	}
	return s.herdr.BornAt(pane), session
}

// of says whether t is that owner's: by its session where both name one (a
// pane moves on to another), else by the run of its pane.
func (t *sessionTask) of(pane string, born time.Time, session string) bool {
	if session != "" && t.Session != "" {
		return t.Session == session
	}
	return t.Pane == pane && !born.IsZero() && t.Born.Equal(born)
}

// tasksOn are the tasks the session in pane shows: the cards, those starting
// among them, and what became of the others, their briefs left out.
func (s *Server) tasksOn(pane string) []sessionTask {
	born, session := s.taskOwner(pane)
	out := []sessionTask{}
	s.withTasks(func(d *taskDesk) bool {
		for _, t := range d.list {
			if !t.of(pane, born, session) {
				continue
			}
			switch o := *t; t.State {
			case taskStarted, taskUnsent, taskHere, taskGone:
				o.Prompt, o.Background = "", ""
				out = append(out, o)
			case taskOpen, taskStarting:
				out = append(out, o)
			}
		}
		return false
	})
	return out
}

// tasksShown are tasksOn's for the chat open on pane: with session, the one
// herdr or its log names, none of another's, though the binding is behind.
func (s *Server) tasksShown(pane, session string) []sessionTask {
	list := s.tasksOn(pane)
	if session == "" {
		return list
	}
	born := s.herdr.BornAt(pane)
	return slices.DeleteFunc(list, func(t sessionTask) bool { return !t.of(pane, born, session) })
}

// moveTask takes task id of pane's session from one of the states from to to,
// edit's changes with it: of several answers the first counts. t is the task
// as it stands then, ok whether it moved; found is false when there is none.
func (s *Server) moveTask(pane, id string, from []string, to string, edit func(t *sessionTask)) (t sessionTask, found, ok bool) {
	born, session := s.taskOwner(pane)
	s.withTasks(func(d *taskDesk) bool {
		i := slices.IndexFunc(d.list, func(t *sessionTask) bool { return t.ID == id && t.of(pane, born, session) })
		if i < 0 {
			return false
		}
		if found, ok = true, slices.Contains(from, d.list[i].State); ok {
			d.list[i].State = to
			if edit != nil {
				edit(d.list[i])
			}
		}
		t = *d.list[i]
		return ok
	})
	return t, found, ok
}

// addTask keeps t as pane's session's. A proposal the session made already, or
// one past how many may wait, is refused; anything else the user said yes to.
func (s *Server) addTask(ctx context.Context, pane string, t sessionTask) (sessionTask, error) {
	// The binding can still name the previous conversation after /new.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var info struct {
		Agent agentDetail `json:"agent"`
	}
	if err := s.herdr.Call(ctx, "agent.get", map[string]any{"target": pane}, &info); err != nil || deref(info.Agent.Agent) != "claude" {
		return t, errors.New("Nothing was proposed or started: cannot verify the Claude session in this pane.")
	}
	t.ID, t.At, t.Pane = "task_"+strings.ToLower(rand.Text()[:8]), time.Now(), pane
	t.Born, t.Session = s.taskOwner(pane)
	if a := info.Agent.Session; a != nil {
		if live := sessionID(a.Kind, a.Value); live != "" {
			if t.Session != "" && t.Session != live {
				return t, errors.New("Nothing was proposed or started: the session changed. Wait for the session list to refresh and retry.")
			}
			t.Session = live
		}
	}
	var err error
	s.withTasks(func(d *taskDesk) bool {
		if t.State == taskOpen {
			waiting := 0
			for _, o := range d.list {
				if !o.of(pane, t.Born, t.Session) {
					continue
				}
				if strings.EqualFold(o.Title, t.Title) {
					err = fmt.Errorf("Not proposed: %q was proposed already (task_id: %s); %s.", o.Title, o.ID, o.stands())
					return false
				}
				if o.State == taskOpen {
					waiting++
				}
			}
			if waiting >= maxOpenTasks {
				err = fmt.Errorf("Not proposed: %d proposals wait on the user already. Withdraw one with dismiss_task first, or leave this one out.", waiting)
				return false
			}
		}
		d.list = append(d.list, &t)
		return true
	})
	return t, err
}

// stands says how t stands, to the model.
func (t *sessionTask) stands() string {
	switch t.State {
	case taskOpen:
		return "its card waits on the user"
	case taskChosen:
		return "the user chose a new session for it, and its brief is to come with that proposal_id"
	case taskStarting:
		return "a session of its own is being opened for it"
	case taskStarted:
		return "the user started it in a session of its own"
	case taskUnsent:
		return "a session of its own is open for it, but its brief did not go in: nothing works on it until the user sends the brief there"
	case taskEditing:
		return "the user took it as a draft to edit: it runs only once they send that, which is not known here"
	case taskHere:
		return "the user took it up in this session"
	}
	return "the user passed it over, or it was withdrawn"
}

// checkBrief says why t cannot start as it is, nil when it can.
func (t *sessionTask) checkBrief() error {
	if t.Context == "" {
		t.Context = "fresh"
	}
	switch {
	case strings.TrimSpace(t.Prompt) == "":
		return errors.New("Not started: prompt is missing. Send the brief there: the task, the files or area, what done looks like. background does not stand in for it.")
	case t.Context != "fresh" && t.Context != "fork":
		return errors.New(`Not started: context is "fresh" or "fork".`)
	case t.Context == "fresh" && utf8.RuneCountInString(strings.TrimSpace(t.Background)) < minBackground:
		return fmt.Errorf(`Not started: a "fresh" session knows nothing of this conversation. Send background too, at least %d characters: the goal, decisions and constraints so far.`, minBackground)
	case len(t.Prompt)+len(t.Background) > maxTaskBrief:
		return fmt.Errorf("Not started: the brief is over %d bytes. Name the files to read instead of quoting them.", maxTaskBrief)
	}
	return nil
}

// brief is the new session's first message. Its title leads it: words, never
// a command, whatever the prompt starts with.
func (t *sessionTask) brief() string {
	text := t.Title + "\n\n" + strings.TrimSpace(t.Prompt)
	if background := strings.TrimSpace(t.Background); background != "" && t.Context != "fork" {
		text += "\n\nBackground:\n" + background
	}
	return text
}

// ---------------------------------------------------------------- the tools

// takeToolCall answers a session tool's call from pane down conn, whose end
// takes it back.
func (s *Server) takeToolCall(ctx context.Context, conn net.Conn, r io.Reader, pane string, c toolRequest) {
	conn.SetReadDeadline(time.Time{}) // the human may take their time
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { // nothing more comes: this waits for the line to end
		io.Copy(io.Discard, r)
		cancel()
	}()
	text, err := s.taskCall(ctx, pane, c)
	if err != nil {
		text = err.Error()
	}
	json.NewEncoder(conn).Encode(toolReply{Text: text, Error: err != nil})
}

type taskArgs struct {
	Initiation string `json:"initiation"`
	Proposal   string `json:"proposal_id"`
	Title      string `json:"title"`
	Prompt     string `json:"prompt"`
	Context    string `json:"context"`
	Background string `json:"background"`
	Task       string `json:"task_id"`
	Reason     string `json:"reason"`
}

func (s *Server) taskCall(ctx context.Context, pane string, c toolRequest) (string, error) {
	if s.herdr == nil || !s.herdr.Born(pane) || s.isCustomCommandPane(pane) {
		return "", errors.New("Calico starts no sessions from this one: nothing was proposed or started. Do the work here, or tell the user.")
	}
	var a taskArgs
	dec := json.NewDecoder(bytes.NewReader(c.Args))
	dec.DisallowUnknownFields() // a place, model or mode it cannot pick is said so, never dropped
	if err := dec.Decode(&a); err != nil {
		return "", fmt.Errorf("Nothing was proposed or started: Calico does not take these arguments (%v). A new session works in this folder, on this computer, with this session's model.", err)
	}
	switch c.Name {
	case "dismiss_task":
		return s.withdrawTask(pane, a.Task)
	case "start_session":
	default:
		return "", fmt.Errorf("unknown tool %q", c.Name)
	}
	if a.Proposal != "" {
		return s.startProposal(ctx, pane, a)
	}
	t := sessionTask{Title: strings.TrimSpace(a.Title), Prompt: a.Prompt, Background: a.Background, Context: a.Context}
	if n := utf8.RuneCountInString(t.Title); n == 0 || n > maxTaskTitle || strings.ContainsFunc(t.Title, unicode.IsControl) || runsAsCommand(t.Title) {
		return "", fmt.Errorf("Nothing was proposed or started: title names the task on one line, 1 to %d characters, starting with a word.", maxTaskTitle)
	}
	switch a.Initiation {
	case "offer":
		got, err := s.askTask(ctx, pane, t.Title, "")
		if err != nil {
			return "", err
		}
		switch got.pick {
		case actSession:
			t.State, t.Prompt, t.Background, t.Context = taskChosen, "", "", ""
			if t, err = s.addTask(ctx, pane, t); err != nil {
				return "", err
			}
			return fmt.Sprintf(`The user chose a new session. Call start_session again now with proposal_id %q, prompt and background (or context "fork" and prompt): it starts at once. Do not do the task here.`, t.ID), nil
		case actHere:
			return "The user wants it done here: carry on with the task in this session, update_plan first.", nil
		}
		return got.declined(), nil
	case "own_initiative":
		if err := t.checkBrief(); err != nil {
			return "", err
		}
		t.State = taskOpen
		t, err := s.addTask(ctx, pane, t)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Proposed as a card; task_id: %s. Nothing runs until the user starts it, so do not say it has started, and do not start on it here. Carry on.", t.ID), nil
	case "user_asked":
		if err := t.checkBrief(); err != nil {
			return "", err
		}
		got, err := s.askTask(ctx, pane, t.Title, t.brief())
		if err != nil {
			return "", err
		}
		switch got.pick {
		case actSession:
			t.State = taskStarting
			if t, err = s.addTask(ctx, pane, t); err != nil {
				return "", err
			}
			return s.sayStarted(ctx, pane, t)
		case actHere:
			return "The user wants it done here after all: do it in this session.", nil
		}
		return got.declined(), nil
	}
	return "", errors.New(`Nothing was proposed or started: initiation is "offer", "own_initiative" or "user_asked", or send proposal_id.`)
}

// startProposal starts one the user chose, now that its brief is here; one
// whose card still waits, the model says the user told it to: they are asked.
func (s *Server) startProposal(ctx context.Context, pane string, a taskArgs) (string, error) {
	t, found, _ := s.moveTask(pane, a.Proposal, nil, "", nil)
	if !found {
		return "", errors.New("Not started: this session has no such proposal; one goes a week after it was made, one the user chose after an hour.")
	}
	from := t.State
	switch from {
	case taskChosen:
		t.Prompt, t.Background, t.Context = a.Prompt, a.Background, a.Context
		if err := t.checkBrief(); err != nil {
			return "", err
		}
	case taskOpen:
		got, err := s.askTask(ctx, pane, t.Title, t.brief())
		if err != nil {
			return "", err
		}
		switch got.pick {
		case actSession:
		case actHere:
			if t, _, ok := s.moveTask(pane, t.ID, []string{taskOpen}, taskHere, nil); !ok {
				return "", errors.New("Not started: " + t.stands() + ".")
			}
			return "The user wants it done here: do it in this session.", nil
		default:
			return got.declined(), nil
		}
	default:
		return "", errors.New("Not started: " + t.stands() + ".")
	}
	brief := t
	t, _, ok := s.moveTask(pane, t.ID, []string{from}, taskStarting, func(t *sessionTask) {
		t.Prompt, t.Background, t.Context = brief.Prompt, brief.Background, brief.Context
	})
	if !ok { // its card was answered meanwhile
		return "", errors.New("Not started: " + t.stands() + ".")
	}
	return s.sayStarted(ctx, pane, t)
}

func (s *Server) withdrawTask(pane, id string) (string, error) {
	t, found, ok := s.moveTask(pane, id, []string{taskOpen, taskChosen}, taskBack, nil)
	switch {
	case !found:
		return "", errors.New("Not withdrawn: this session has no such proposal; one goes a week after it was made.")
	case ok:
		return "Withdrawn: its card is gone.", nil
	case t.State == taskGone || t.State == taskBack:
		return "It has left already: " + t.stands() + ".", nil
	}
	return "", errors.New("Not withdrawn: " + t.stands() + ".")
}

func (s *Server) sayStarted(ctx context.Context, pane string, t sessionTask) (string, error) {
	res, err := s.runTask(ctx, pane, t)
	if err != nil {
		return "", fmt.Errorf("Not started: %v. Its card is back for the user to try again; do not call again by yourself.", err)
	}
	note, _ := res["warning"].(string)
	if res["sent"] == false {
		return fmt.Sprintf("Not running yet: a session of its own is open for %q (%v), but its brief did not go in, and nothing works on it until the user sends the brief there. Give them the brief to paste; do not call again for it. Tell the user: %s", t.Title, res["pane_id"], note), nil
	}
	said := fmt.Sprintf("Started: %q runs in a session of its own (%v). Calico brings no report back from it: do not wait for it or guess its result, and leave its files alone. Carry on here.", t.Title, res["pane_id"])
	if note != "" {
		said += " Tell the user: " + note
	}
	return said, nil
}

// ---------------------------------------------------------------- the human

// taskAnswer is what the human said to a task: actSession, actHere, words of
// their own, or none of them.
type taskAnswer struct{ pick, words string }

func (g taskAnswer) declined() string {
	if g.words != "" {
		return "Nothing was started. The user answered in their own words: " + g.words
	}
	return "Nothing was started: the user closed the question. Leave the task be; ask what they want in one line, or carry on with what was under way."
}

// askTask asks on pane's desk whether the task goes to a session of its own,
// and waits for the answer, or for ctx, the call's line, to end.
func (s *Server) askTask(ctx context.Context, pane, title, brief string) (taskAnswer, error) {
	said := make(chan taskAnswer, 1)
	a := &agentAsk{id: askIDBase + "t" + strconv.FormatUint(askIDs.Add(1), 36), pane: pane,
		call: askCall{Kind: askSession, What: title, Ask: "为「" + title + "」开启新会话吗？", Detail: brief}}
	a.choices = []agentChoice{{Choice{Label: "开启新会话", Act: actSession}, taskAnswer{pick: actSession}}, {Choice{Label: "在这里处理", Act: actHere}, taskAnswer{pick: actHere}}}
	a.refuse = func() any { return taskAnswer{} }
	a.words = func(words string) any { return taskAnswer{words: words} }
	a.answer = func(_ context.Context, reply any) error {
		got, ok := reply.(taskAnswer)
		if !ok || ctx.Err() != nil {
			return errAskLeft
		}
		select {
		case said <- got:
			return nil
		default:
			return errAskLeft
		}
	}
	s.desk.put(a)
	defer s.dropAsk(a)
	select {
	case got := <-said:
		return got, nil
	case <-ctx.Done():
		return taskAnswer{}, errors.New("Nothing was started: the question was taken back before the user answered.")
	}
}

// paneTask is the card's answer: POST /api/panes/{id}/tasks/{task} {action,
// context}: start it (context fresh or fork, in place of the proposal's), or
// take it off the desk: here (the page sends it to this session), edit (the
// new-session page has it as a draft) or dismiss. A start whose brief did not
// go in (sent: false) answers with it as draft, for the new session's composer.
func (s *Server) paneTask(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action  string `json:"action"`
		Context string `json:"context"`
	}
	if !decode(w, r, &body) {
		return
	}
	to := map[string]string{"start": taskStarting, "here": taskHere, "edit": taskEditing, "dismiss": taskGone}[body.Action]
	if to == "" || !slices.Contains([]string{"", "fresh", "fork"}, body.Context) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "action is start, here, edit or dismiss; context fresh or fork"})
		return
	}
	pane, id := r.PathValue("id"), r.PathValue("task")
	if to == taskStarting && body.Context != "" { // one proposed as a fork may have no background: started fresh, it would know nothing
		if t, _, _ := s.moveTask(pane, id, nil, "", nil); t.State == taskOpen {
			if t.Context = body.Context; t.checkBrief() != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "这个任务没有写够背景说明，全新上下文的会话看不到这里的对话。请带上当前对话，或先编辑再开启"})
				return
			}
		}
	}
	t, _, ok := s.moveTask(pane, id, []string{taskOpen}, to, func(t *sessionTask) {
		if body.Context != "" {
			t.Context = body.Context
		}
	})
	if !ok {
		writeJSON(w, http.StatusConflict, map[string]any{"code": "task_gone", "error": "这个建议已经处理过，或者过期了"})
		return
	}
	if to != taskStarting {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	res, err := s.runTask(r.Context(), pane, t)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "没能开启新会话：" + err.Error()})
		return
	}
	if res["sent"] == false {
		res["draft"] = t.brief()
	}
	writeJSON(w, http.StatusOK, res)
}

// ---------------------------------------------------------------- the start

// runTask starts t, claimed for it, and keeps how that went: one that did not
// start is a card again; one whose session is up without its brief is not.
func (s *Server) runTask(ctx context.Context, pane string, t sessionTask) (map[string]any, error) {
	res, err := s.startTask(ctx, pane, t)
	to := taskStarted
	if err != nil {
		log.Printf("session task %s from %s: %v", t.ID, pane, err)
		to = taskOpen
	} else if res["sent"] == false {
		to = taskUnsent
	}
	s.withTasks(func(d *taskDesk) bool { // by its id alone: pane may be on another session by now
		i := slices.IndexFunc(d.list, func(o *sessionTask) bool { return o.ID == t.ID && o.State == taskStarting })
		if i < 0 {
			return false
		}
		d.list[i].State = to
		d.list[i].Started, _ = res["pane_id"].(string)
		d.list[i].SID, _ = res["sid"].(string)
		return true
	})
	return res, err
}

// startTask starts t from the session in pane, which has to be one a fork may
// come from (forkSource), and answers as a launch does.
func (s *Server) startTask(ctx context.Context, pane string, t sessionTask) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute) // asked for: it starts though the page or the call goes
	defer cancel()
	src, err := s.forkSource(ctx, pane)
	if err != nil {
		return nil, err
	}
	if src.kind != "claude" || !s.sup.hasDB() {
		return nil, errors.New("这个会话不能开启新会话")
	}
	if !t.of(pane, s.herdr.BornAt(pane), src.session) { // the pane moved on, the binding that claimed t behind
		return nil, errors.New("这个窗格已经换到另一个会话，请回到提出这个任务的会话再开启")
	}
	req := projectLaunchRequest{Kind: "claude", Cwd: src.cwd, Title: clipWorkerSummaryRunes(t.Title, maxProjectSessionTitleRunes-1), Permission: s.herdr.Perm(pane)}
	if req.Permission == "bypassPermissions" { // given to that session, not to what it proposes
		req.Permission = ""
	}
	if src.run != nil {
		req.Model, req.Effort = src.run[0], src.run[1]
	}
	// The project it was filed under by hand; else the folder says, for the new one too.
	s.sup.db.QueryRow(`SELECT o.project FROM project_session_overrides o JOIN projects p ON p.id = o.project
		WHERE o.kind = 'claude' AND o.machine = '' AND o.session = ?`, src.session).Scan(&req.Project)
	st, err := s.checkProjectLaunch(ctx, &req)
	if err != nil {
		return nil, err
	}
	run := agentRun{canon: "claude", name: "ps-" + strings.ToLower(rand.Text()[:12]), cwd: st.cwd, label: req.Title, prompt: t.brief(), perm: req.Permission, fresh: true, born: true}
	native, args := "", []string(nil)
	if t.Context == "fork" {
		if native, err = s.forkNow(ctx, src); err != nil {
			return nil, err
		}
		s.recordForkOrigin("claude", native, "", &ForkOrigin{Kind: "claude", Session: src.session, Cwd: src.cwd, Title: src.title, At: time.Now()})
		args, run.fresh = resumeArgs("claude", native), false
		run.fork = &Ended{Kind: "claude", Cwd: src.cwd, Title: t.Title, Model: req.Model, Effort: req.Effort, Session: native, Draft: run.prompt}
	}
	run.launch = manualLaunch("claude", "claude", nil, req.Model, req.Effort, args, s.engineDefaultEfforts())
	run.launch.flags = slices.Insert(run.launch.flags, len(run.launch.flags)-len(args), st.perm...) // a resume's args stay last
	if run.id, err = s.reserveLaunch(newSessionKey("claude", native, ""), run.name); err != nil {
		return nil, err
	}
	defer run.id.settle()
	var code int
	var res map[string]any
	s.runAgent(ctx, run, func(c int, v map[string]any) { code, res = c, v }, func(started string, _ bool) string {
		if err := recordProjectLaunch(s.sup.db, run.id.sid, run.name, started, "claude", "", st.cwd, req.Title, req.Project, st.manual); err != nil {
			return "会话已启动，但没能记下它所属的项目：" + err.Error()
		}
		return ""
	})
	if code >= 300 {
		why, _ := res["error"].(string)
		if pane, _ := res["pane_id"].(string); pane != "" {
			// Like ncSend, keep the pane and its unsent draft. Another start would open a second pane.
			return map[string]any{"pane_id": pane, "sent": false, "warning": why}, nil
		}
		return res, errors.New(orStr(why, "没有拿到新会话的窗口"))
	}
	return res, nil
}

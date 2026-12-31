package calico

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// queueRig is a paneRig whose Claude Code logs, with the broadcaster's passes
// taken by hand.
type queueRig struct {
	*paneRig
	t    *testing.T
	log  string
	last *PaneState
}

func newQueueRig(t *testing.T) *queueRig {
	r := &queueRig{paneRig: newPaneRig(t), t: t}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(r.h.dir, ".claude"))
	r.log = filepath.Join(r.h.dir, ".claude", "projects", "-p", paneRigNative+".jsonl")
	if err := os.MkdirAll(filepath.Dir(r.log), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, r.log, loggedUser("go")+"\n")
	return r
}

func loggedUser(text string) string {
	return string(jsonNoEscape(map[string]any{"type": "user", "timestamp": time.Now().UTC().Format(time.RFC3339Nano), "message": map[string]any{"role": "user", "content": text}}))
}

func loggedQueue(op, text string) string {
	return string(jsonNoEscape(map[string]any{"type": "queue-operation", "operation": op, "content": text, "timestamp": time.Now().UTC().Format(time.RFC3339Nano)}))
}

// pass has herdr show status and takes that in, sends included; it returns
// what reached herdr for it.
func (r *queueRig) pass(status string) []string {
	r.t.Helper()
	r.mu.Lock()
	r.status = status
	n := len(r.sent)
	r.mu.Unlock()
	s := r.h.srv
	s.samples.dirty()
	st := s.statePass(context.Background(), s.fetchHerdrSnapshot(context.Background()), true)
	s.withTodo(context.Background(), &st, nil)
	s.sendQueues(st)
	r.settle()
	r.last = &st
	return r.sentNow()[n:]
}

func (r *queueRig) settle() {
	r.t.Helper()
	waitUntil(r.t, 5*time.Second, "a queued send to end", func() bool {
		busy := false
		r.h.srv.withQueues(func(m map[string]*sessionQueue) bool {
			for _, sq := range m {
				busy = busy || sq.busy
			}
			return false
		})
		return !busy
	})
}

func (r *queueRig) op(in map[string]any) (int, map[string]any, []string) {
	r.t.Helper()
	n := len(r.sentNow())
	code, body := postSessionCommand(r.h, "queue", r.mine, in)
	return code, body, r.sentNow()[n:]
}

func (r *queueRig) add(text string) string {
	r.t.Helper()
	code, body, sent := r.op(map[string]any{"op": "add", "text": text})
	id, _ := body["queued"].(string)
	if code != 200 || id == "" || len(sent) != 0 {
		r.t.Fatalf("add %q: %d %v, sent %q", text, code, body, sent)
	}
	return id
}

// shows is the queue of the session as its page has it: how it is paused, then
// each message, its state behind it.
func (r *queueRig) shows() string {
	v := r.h.srv.queueOf(r.sid)
	if v == nil {
		return ""
	}
	out := []string{v.Paused}
	for _, it := range v.Items {
		out = append(out, strings.TrimSuffix(it.Text+"/"+it.State, "/"))
	}
	return strings.Join(out, " ")
}

func (r *queueRig) want(name, shows string, sent []string, wantSent ...string) {
	r.t.Helper()
	if got := r.shows(); got != shows || !slices.Equal(sent, wantSent) {
		r.t.Fatalf("%s: shows %q, want %q; sent %q, want %q", name, got, shows, sent, wantSent)
	}
}

// Messages sent to a session at work wait, and go one by one, each only once
// the round before it is over.
func TestSessionQueueGoesRoundByRound(t *testing.T) {
	r := newQueueRig(t)
	r.pass("working")
	r.add("一")
	r.add("二")
	if a := r.h.srv.state(context.Background()).Agents[0]; a.Queue == nil || len(a.Queue.Items) != 2 || !a.Actions.Queue || !a.Actions.Insert {
		t.Fatalf("the state: %+v %+v", a.Queue, a.Actions)
	}
	r.want("at work", " 一 二", r.pass("working"))
	if code, body, sent := r.op(map[string]any{"op": "add", "text": "/compact"}); code != 200 || body["queued"] != nil || !slices.Equal(sent, []string{"prompt w1:p1 /compact"}) {
		t.Fatalf("a command never waits here: %d %v %q", code, body, sent)
	}
	r.want("waiting on me", " 一 二", r.pass("blocked"))
	r.h.srv.seen.noteSent("w1:p1", time.Now().Add(-time.Hour)) // /compact, long ago
	r.want("over", " 一/sending 二", r.pass("done"), "prompt w1:p1 一")
	r.want("the rest before it shows", " 一/sending 二", r.pass("done"))
	r.add("三")
	r.want("under way", " 二 三", r.pass("working"))
	r.want("over again", " 二/sending 三", r.pass("done"), "prompt w1:p1 二")
	r.pass("working")
	r.want("the last", " 三/sending", r.pass("done"), "prompt w1:p1 三")
	r.want("none left", "", r.pass("working"))
	r.pass("done")
	code, body, sent := r.op(map[string]any{"op": "add", "text": "四"})
	if r.want("at rest", "", sent, "prompt w1:p1 四"); code != 200 || body["queued"] != nil {
		t.Fatalf("at rest: %d %v", code, body)
	}
	r.add("五") // 四 has yet to show
}

// A stop holds the queue till I say go on, wherever it was made.
func TestSessionQueuePauses(t *testing.T) {
	for _, c := range []struct {
		name string
		stop func(r *queueRig)
	}{
		{"stopped", func(r *queueRig) { r.do("interrupt", r.mine, map[string]any{}) }},
		{"esc", func(r *queueRig) { r.do("keys", r.mine, map[string]any{"keys": []string{"esc"}}) }},
		{"esc at the terminal", func(r *queueRig) {
			appendLines(r.t, r.log, loggedUser("[Request interrupted by user]"))
		}},
	} {
		r := newQueueRig(t)
		r.pass("working")
		r.add("一")
		c.stop(r)
		r.want(c.name, pausedStopped+" 一", r.pass("done"))
		r.want(c.name+", later", pausedStopped+" 一", r.pass("done"))
		_, body, sent := r.op(map[string]any{"op": "add", "text": "先做这个"})
		if r.want(c.name+", another message goes at once", pausedStopped+" 一", sent, "prompt w1:p1 先做这个"); body["queued"] != nil {
			t.Fatalf("%s: %v", c.name, body)
		}
		if code, _, _ := r.op(map[string]any{"op": "resume"}); code != 200 {
			t.Fatalf("%s: resume %d", c.name, code)
		}
		r.pass("working")
		r.want(c.name+", resumed", " 一/sending", r.pass("done"), "prompt w1:p1 一")
	}
}

// So does a round that failed: a local Codex's by its status, Claude Code's by
// its log, herdr calling it done as any other.
func TestSessionQueuePausesOnError(t *testing.T) {
	r := newQueueRig(t)
	r.pass("working")
	r.add("一")
	st := *r.last
	st.Agents = slices.Clone(st.Agents)
	st.Agents[0].Status, st.Agents[0].Foreground = workerStatusError, workerStatusError
	r.h.srv.seen.errorSince = map[string]time.Time{"w1:p1": time.Now()}
	r.h.srv.sendQueues(st)
	r.settle()
	r.want("failed", pausedError+" 一", r.sentNow())
	r.mu.Lock()
	r.status = "idle"
	r.mu.Unlock()
	time.Sleep(2 * time.Millisecond)
	r.op(map[string]any{"op": "resume"})
	r.h.srv.sendQueues(st)
	r.settle()
	r.want("told to go on", " 一/sending", r.sentNow(), "prompt w1:p1 一")

	r = newQueueRig(t)
	r.pass("working")
	r.add("一")
	r.add("二")
	time.Sleep(2 * time.Millisecond)
	appendLines(t, r.log, loggedFailure("API Error: 529 overloaded_error"))
	r.want("Claude Code's failed", pausedError+" 一 二", r.pass("done"))
	time.Sleep(2 * time.Millisecond)
	r.op(map[string]any{"op": "resume"})
	r.want("told to go on", " 一/sending 二", r.pass("done"), "prompt w1:p1 一")
	r.pass("working")
	appendLines(t, r.log, loggedUser("一"), loggedFailure("Claude usage limit reached."))
	r.want("failed again", pausedError+" 二", r.pass("done"))
}

func loggedFailure(text string) string {
	return string(jsonNoEscape(map[string]any{"type": "assistant", "timestamp": time.Now().UTC().Format(time.RFC3339Nano), "isApiErrorMessage": true,
		"message": map[string]any{"id": newBindingToken(), "role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}}))
}

// Only a stop since a message was written, or since I last said to go on, is
// one it waits for.
func TestSessionQueueMindsLaterStopsOnly(t *testing.T) {
	r := newQueueRig(t)
	r.pass("working")
	r.do("interrupt", r.mine, map[string]any{})
	appendLines(t, r.log, loggedUser("[Request interrupted by user]"))
	time.Sleep(2 * time.Millisecond)
	r.add("改做这个") // the list still has the round going
	r.want("written after the stop", " 改做这个/sending", r.pass("done"), "prompt w1:p1 改做这个")

	r = newQueueRig(t)
	r.pass("working")
	r.add("一")
	r.do("interrupt", r.mine, map[string]any{})
	r.pass("done")
	r.op(map[string]any{"op": "add", "text": "先做这个"})
	r.pass("working")
	r.op(map[string]any{"op": "resume"})
	time.Sleep(2 * time.Millisecond)
	appendLines(t, r.log, loggedUser("先做这个"), loggedUser("[Request interrupted by user]"))
	r.want("the round stopped after I said go on", pausedStopped+" 一", r.pass("done"))

	// The list still has the stopped round going, its log yet to say so: what I write then goes as it ends, ahead of
	// what the stop holds, unless I stop again.
	r = newQueueRig(t)
	r.pass("working")
	r.add("一")
	r.do("interrupt", r.mine, map[string]any{})
	r.add("改做这个")
	r.add("还有这个")
	r.want("written after the stop", pausedStopped+" 改做这个 还有这个 一", nil)
	time.Sleep(2 * time.Millisecond)
	appendLines(t, r.log, loggedUser("[Request interrupted by user]"))
	r.want("it is over", pausedStopped+" 改做这个/sending 还有这个 一", r.pass("done"), "prompt w1:p1 改做这个")
	r.pass("working")
	r.do("interrupt", r.mine, map[string]any{})
	r.want("stopped again", pausedStopped+" 还有这个 一", r.pass("done"))

	// It is ahead of that stop alone: the round it starts holds what comes after as any does, another session too.
	stopped := func() *queueRig {
		r := newQueueRig(t)
		r.pass("working")
		r.add("一")
		r.do("interrupt", r.mine, map[string]any{})
		r.add("先")
		r.add("后")
		return r
	}
	r = stopped()
	r.pass("done")
	r.pass("working")
	r.add("再补一句")
	time.Sleep(2 * time.Millisecond)
	appendLines(t, r.log, loggedUser("先"), loggedFailure("Claude usage limit reached."))
	r.want("its round failed", pausedError+" 后 一 再补一句", r.pass("done"))
	r.want("and stays so", pausedError+" 后 一 再补一句", r.pass("done"))
	r = stopped()
	r.screen = inputBoxScreen("❯\u00a0半句话")
	r.want("refused", pausedFailed+" 先 后 一", r.pass("done"))
	r.want("the next no sooner", pausedFailed+" 先 后 一", r.pass("done"))
	r = stopped()
	r.pass("blocked")
	st := *r.last
	st.Agents = slices.Clone(st.Agents)
	st.Agents[0].SID, st.Agents[0].Binding, st.Agents[0].Foreground = "cleared", "b2", workerStatusDone
	n := len(r.sentNow())
	r.h.srv.sendQueues(st)
	r.h.srv.sendQueues(st)
	r.settle()
	r.sid = "cleared"
	r.want("another session", pausedSwitched+" 先 后 一", r.sentNow()[n:])
}

// Another message going in as a round ends has a round of its own to wait for.
func TestSessionQueueWaitsForOneUnderWay(t *testing.T) {
	r := newQueueRig(t)
	r.pass("working")
	r.add("一")
	s := r.h.srv
	unlock, err := s.commands.lock(context.Background(), []string{"sid " + r.sid}) // it holds the session
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for end := time.Now().Add(5 * time.Second); r.users("sid "+r.sid) < 2 && time.Now().Before(end); { // the queue's waits its turn
			time.Sleep(time.Millisecond)
		}
		r.h.doOwner("POST", "/api/agents/w1:p1/prompt", map[string]any{"text": "插入"}) // by the route a linked Hub takes
		unlock()
	}()
	r.want("behind it", " 一", r.pass("done"), "prompt w1:p1 插入")
	r.want("and till its round shows", " 一", r.pass("done"))
	r.pass("working")
	r.want("over", " 一/sending", r.pass("done"), "prompt w1:p1 一")

	// Its round's end, marked while a message was on its way in, is not that one's.
	r = newQueueRig(t)
	r.pass("working")
	r.add("一")
	var mid time.Time
	r.mu.Lock()
	r.onPrompt = func() { mid = time.Now(); time.Sleep(2 * time.Millisecond) }
	r.mu.Unlock()
	time.Sleep(2 * time.Millisecond)
	r.h.doOwner("POST", "/api/agents/w1:p1/prompt", map[string]any{"text": "插入"})
	r.h.srv.seen.mu.Lock()
	r.h.srv.seen.doneSince["w1:p1"] = mid
	r.h.srv.seen.mu.Unlock()
	r.want("marked in between", " 一", r.pass("done"))
}

// A database that fails loses no message: one taken back is still in the
// queue, and a queue that can't be read is not written over.
func TestSessionQueueDatabaseFails(t *testing.T) {
	r := newQueueRig(t)
	r.pass("working")
	id := r.add("一")
	r.add("二")
	db := r.h.sup.db
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER full BEFORE UPDATE ON kv WHEN NEW.k = 'session_queues' BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	if code, body, _ := r.op(map[string]any{"op": "take", "id": id}); code != 500 || body["code"] != "queue_unsaved" || body["text"] != nil {
		t.Fatalf("take: %d %v", code, body)
	}
	if code, body, sent := r.op(map[string]any{"op": "add", "text": "三"}); code != 500 || len(sent) != 0 {
		t.Fatalf("add: %d %v %q", code, body, sent)
	}
	r.want("not kept", " 一 二", r.pass("working"))
	exec(`DROP TRIGGER full`)
	r.op(map[string]any{"op": "take", "id": r.h.srv.queueOf(r.sid).Items[1].ID})
	r.do("interrupt", r.mine, map[string]any{})
	exec(`CREATE TRIGGER full BEFORE UPDATE ON kv WHEN NEW.k = 'session_queues' BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	r.op(map[string]any{"op": "take", "id": id})
	r.want("the only one, not taken: as paused as it was", pausedStopped+" 一", nil)
	exec(`DROP TRIGGER full`)
	r.h.srv.queues = sessionQueues{}
	exec(`ALTER TABLE kv RENAME TO kv_away`)
	if code, body, sent := r.op(map[string]any{"op": "add", "text": "三"}); code != 500 || len(sent) != 0 {
		t.Fatalf("unread: %d %v %q", code, body, sent)
	}
	exec(`ALTER TABLE kv_away RENAME TO kv`)
	r.want("read again", pausedStopped+" 一", nil)
}

// A session with messages waiting is not off duty for good.
func TestSessionQueueHoldsOffDuty(t *testing.T) {
	r := newQueueRig(t)
	r.pass("working")
	r.add("一")
	r.do("interrupt", r.mine, map[string]any{})
	r.pass("done")
	s := r.h.srv
	rests := func() bool {
		s.seen.mark("w1:p1")
		s.seen.view("w1:p1", s.dutyNow(), true)
		r.pass("done")
		s.seen.mu.Lock()
		defer s.seen.mu.Unlock()
		return !s.seen.duty["w1:p1"].Since.IsZero()
	}
	if rests() {
		t.Fatal("counting down over a message that waits")
	}
	r.op(map[string]any{"op": "take", "id": s.queueOf(r.sid).Items[0].ID})
	if !rests() {
		t.Fatal("nothing waits: it counts down as ever")
	}
}

// A message that was refused stays, the queue paused with why; one that may
// have gone is never sent again by itself, also after a restart.
func TestSessionQueueKeepsWhatDidNotGo(t *testing.T) {
	r := newQueueRig(t)
	r.pass("working")
	r.add("一")
	second := r.add("二")
	r.screen = inputBoxScreen("❯\u00a0半句话")
	r.want("text in the terminal's box", pausedFailed+" 一 二", r.pass("done"))
	if v := r.h.srv.queueOf(r.sid); v.Code != "input_pending" || !strings.Contains(v.Why, "半句话") {
		t.Fatalf("why: %+v", v)
	}
	r.screen = inputBoxScreen("❯\u00a0")
	r.h.srv.withQueues(func(m map[string]*sessionQueue) bool {
		m[r.sid].Items[0].State = queueSending // the Hub ends right here
		m[r.sid].pause("", "", "")
		return true
	})
	r.h.srv.queues = sessionQueues{}
	r.want("after a restart", pausedUnsure+" 一/unsure 二", r.pass("done"))
	r.op(map[string]any{"op": "resume"})
	r.want("gone on with", " 二/sending 一/unsure", r.pass("done"), "prompt w1:p1 二")
	if code, body, _ := r.op(map[string]any{"op": "take", "id": second}); code != 409 || body["code"] != "not_queued" {
		t.Fatalf("one sent is not taken back: %d %v", code, body)
	}
}

// What the page does with one that waits.
func TestSessionQueueOps(t *testing.T) {
	r := newQueueRig(t)
	r.pass("working")
	a, b, c := r.add("一"), r.add("二"), r.add("三")
	r.op(map[string]any{"op": "move", "id": c, "before": a})
	r.want("moved up", " 三 一 二", nil)
	r.op(map[string]any{"op": "move", "id": c})
	r.want("moved last", " 一 二 三", nil)
	if code, body, _ := r.op(map[string]any{"op": "take", "id": b}); code != 200 || body["text"] != "二" {
		t.Fatalf("taken: %d %v", code, body)
	}
	_, _, sent := r.op(map[string]any{"op": "insert", "id": c})
	r.want("inserted", " 一", sent, "prompt w1:p1 三")

	// Now, Claude Code gets it by its own key, once it has left the input box,
	// though the screen offers that for another before.
	defer func(d time.Duration) { hurryStep = d }(hurryStep)
	hurryStep = 20 * time.Millisecond
	r.mu.Lock()
	offered := r.screen
	r.onKeys = func(string) { r.screen = offered } // taken
	r.screen = strings.Replace(inputBoxScreen("❯\u00a0"), "更早的一条消息", "一\n  ⎿  Queued · ctrl+x ctrl+s to send now", 1)
	waits := r.screen
	r.onPrompt = func() { // it stands in the box for a while
		r.screen = strings.Replace(waits, "\n❯\u00a0\n", "\n❯\u00a0一\n", 1)
		time.AfterFunc(150*time.Millisecond, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if n := len(r.sent); strings.HasPrefix(r.sent[n-1], "keys") {
				t.Errorf("pressed while it was in the box: %q", r.sent)
			}
			r.screen = waits
		})
	}
	r.mu.Unlock()
	_, _, sent = r.op(map[string]any{"op": "now", "id": a})
	r.want("now", "", sent, "prompt w1:p1 一", "keys w1:p1 [ctrl+x ctrl+s]")
}

// Another agent is stopped for a message sent now, which goes first once its
// round is over, never into the one being stopped.
func TestSessionQueueCutsIn(t *testing.T) {
	r := newQueueRig(t)
	sid, err := reserveSession(r.h.sup.db, sessionKey{"pi", "", paneRigNative})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := r.h.srv.attachSession("w1:p1", "mine", sid, 0)
	if err != nil {
		t.Fatal(err)
	}
	r.kind, r.sid = "pi", sid
	r.mine = with(with(r.mine, "sid", sid), "binding", binding)
	r.pass("working")
	r.add("一")
	b := r.add("二")
	if code, _, sent := r.op(map[string]any{"op": "insert", "id": b}); code != 409 || len(sent) != 0 {
		t.Fatalf("it takes none into a round: %d %q", code, sent)
	}
	_, _, sent := r.op(map[string]any{"op": "now", "id": b})
	r.want("stopping", " 二 一", sent, "keys w1:p1 [ctrl+c]")
	c := r.add("零")
	r.want("written meanwhile, it waits behind", " 二 一 零", r.pass("working"))
	r.op(map[string]any{"op": "take", "id": c})
	r.want("stopped", " 二/sending 一", r.pass("done"), "prompt w1:p1 二")
	r.pass("working")
	r.want("the others after it", " 一/sending", r.pass("done"), "prompt w1:p1 一")

	// The grace for that stop ends with the message it was for: a failure right after holds the rest.
	r.pass("working")
	r.add("三")
	r.op(map[string]any{"op": "now", "id": r.add("四")})
	r.want("stopped", " 四/sending 三", r.pass("done"), "prompt w1:p1 四")
	time.Sleep(2 * time.Millisecond)
	st := *r.last
	st.Agents = slices.Clone(st.Agents)
	st.Agents[0].Status, st.Agents[0].Foreground = workerStatusError, workerStatusError
	r.h.srv.seen.errorSince = map[string]time.Time{"w1:p1": time.Now()}
	n := len(r.sentNow())
	r.h.srv.sendQueues(st)
	r.settle()
	r.want("failed", pausedError+" 三", r.sentNow()[n:])
}

// Its terminal on another session (/clear), the queue goes along, paused; so
// does it wait for me with its session on another run. Another terminal in the
// same pane takes nothing.
func TestSessionQueueFollowsItsTerminal(t *testing.T) {
	r := newQueueRig(t)
	r.pass("working")
	r.add("一")
	r.pass("blocked")
	st := *r.last
	on := func(sid, binding, terminal string) {
		st.Agents = slices.Clone(st.Agents)
		st.Agents[0].SID, st.Agents[0].Binding, st.Agents[0].TerminalID = sid, binding, terminal
		r.h.srv.sendQueues(st)
		r.settle()
	}
	n := len(r.sentNow())
	on("reused", "b2", "t9")
	r.want("another terminal", " 一", r.sentNow()[n:])
	on("cleared", "b2", "t1")
	if left := r.shows(); left != "" {
		t.Fatalf("left behind: %s", left)
	}
	r.sid = "cleared"
	r.want("another session", pausedSwitched+" 一", r.sentNow()[n:])
	r.h.srv.withQueues(func(m map[string]*sessionQueue) bool { m["cleared"].pause("", "", ""); return true })
	on("cleared", "b3", "t2")
	r.want("another run", pausedSwitched+" 一", r.sentNow()[n:])
}

// What Claude Code had not read of the round I stop would start one of its
// own: it is taken back first, and waits here with the rest, though its input
// box can't be seen empty. A worker's stays where it is: nothing here keeps it.
func TestStopTakesBackClaudeQueue(t *testing.T) {
	defer func(d time.Duration) { clearInputSettle = d }(clearInputSettle)
	clearInputSettle = 0
	start := func(cleared string) *queueRig {
		r := newQueueRig(t)
		r.pass("working")
		appendLines(t, r.log, loggedQueue("enqueue", "插一句"))
		r.mu.Lock()
		defer r.mu.Unlock()
		r.screen = inputBoxScreen("❯\u00a0\x1b[2mPress up to edit queued messages\x1b[0m")
		r.onKeys = func(keys string) {
			switch {
			case keys == "[up]":
				appendLines(t, r.log, loggedQueue("popAll", "插一句"))
				r.screen = inputBoxScreen("❯\u00a0插一句")
			case strings.Contains(keys, "ctrl+u"):
				r.screen = cleared
			}
		}
		return r
	}
	for _, c := range []struct{ name, cleared string }{{"emptied", inputBoxScreen("❯\u00a0")}, {"emptied unseen", "⏺ 好的\n"}} {
		r := start(c.cleared)
		r.add("一")
		n := len(r.sentNow())
		_, body := postSessionCommand(r.h, "interrupt", r.mine, map[string]any{})
		sent := r.sentNow()[n:]
		if len(sent) < 3 || sent[0] != "keys w1:p1 [up]" || sent[1] != "keys w1:p1 [ctrl+c]" || !strings.Contains(sent[2], "ctrl+u") {
			t.Fatalf("%s: keys %q", c.name, sent)
		}
		if b, _ := json.Marshal(body); !strings.Contains(string(b), `"requeued":["插一句"]`) {
			t.Fatalf("%s: answered %s", c.name, b)
		}
		r.want(c.name, pausedStopped+" 插一句 一", nil)
	}

	r := start(inputBoxScreen("❯\u00a0")) // a linked Hub's page, on a session of this one's
	n := len(r.sentNow())
	resp, raw := r.h.doOwner("POST", "/api/panes/w1:p1/queue?binding="+r.binding, map[string]any{"op": "stop"})
	if resp.StatusCode != 200 || r.sentNow()[n] != "keys w1:p1 [up]" {
		t.Fatalf("from a linked Hub: %d %s, %q", resp.StatusCode, raw, r.sentNow()[n:])
	}
	r.want("from a linked Hub", pausedStopped+" 插一句", nil)
	if resp, _ := r.h.doOwner("POST", "/api/panes/w1:p1/queue?binding=other", map[string]any{"op": "stop"}); resp.StatusCode != 409 {
		t.Fatalf("on another run: %d", resp.StatusCode)
	}

	r = start(inputBoxScreen("❯\u00a0"))
	sp := r.h.srv.sup
	sp.mu.Lock()
	sp.installWorkerGenerationLocked(&Worker{Name: "wk", Kind: "claude", Cwd: "/tmp/a", Thread: mainThread, PaneID: "w1:p1",
		WorkspaceID: "w1", CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: workerStatusWorking})
	sp.mu.Unlock()
	id, run := commandRun(sp, "wk")
	n = len(r.sentNow())
	postSessionCommand(r.h, "interrupt", with(with(r.mine, "worker_id", id), "worker_run", run), map[string]any{})
	r.want("a worker's", "", r.sentNow()[n:], "keys w1:p1 [ctrl+c]")
}

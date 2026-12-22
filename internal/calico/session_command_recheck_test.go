package calico

import (
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// recheckRig is a Hub whose herdr runs what live says now, whatever its last
// list showed: w1:p1 a "pi" agent on session sess-a in terminal term-a, bound
// (mine); w2:p1 a shell; w3:p1 an agent no session is bound to yet; w4:p1 an
// agent in the router's workspace. sent is what reached herdr to act.
type recheckRig struct {
	h    *testAPIHub
	sid  string
	mine map[string]any

	mu        sync.Mutex
	live      map[string]recheckPane
	listFails bool
	onGet     func() // runs once, as herdr is asked of a pane, before it answers
	sent      []string
}

type recheckPane struct{ ws, term, kind, session string }

func newRecheckRig(t *testing.T) *recheckRig {
	t.Helper()
	r := &recheckRig{h: newTestAPIHub(t, "hub"), live: map[string]recheckPane{
		"w1:p1": {"w1", "term-a", "pi", "sess-a"},
		"w2:p1": {"w2", "term-s", "", ""},
		"w3:p1": {"w3", "term-c", "pi", ""},
		"w4:p1": {"w4", "term-r", "claude", ""},
	}}
	startFakeHerdrSocket(t, filepath.Join(r.h.dir, "herdr.sock"), r.herdr)
	var err error
	if r.sid, err = reserveSession(r.h.sup.db, sessionKey{"pi", "", "sess-a"}); err != nil {
		t.Fatal(err)
	}
	binding, err := r.h.srv.attachSession("w1:p1", "mine", r.sid, 0)
	if err != nil || binding == "" {
		t.Fatalf("attach: %q %v", binding, err)
	}
	r.mine = map[string]any{"sid": r.sid, "binding": binding, "machine": "", "pane_id": "w1:p1", "workspace_id": "w1", "terminal_id": "term-a"}
	r.h.srv.fetchHerdrSnapshot(t.Context()) // the Hub's last list: all as above, in full
	return r
}

func (r *recheckRig) herdr(method string, p map[string]any) (any, *HerdrError, bool) {
	r.mu.Lock()
	hook := r.onGet
	if method == "pane.get" {
		r.onGet = nil
	}
	r.mu.Unlock()
	if method == "pane.get" && hook != nil {
		hook()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	id, _ := p["pane_id"].(string)
	if id == "" {
		id, _ = p["target"].(string)
	}
	x, ok := r.live[id]
	view := func(id string, x recheckPane) map[string]any {
		m := map[string]any{"pane_id": id, "workspace_id": x.ws, "terminal_id": x.term, "agent_status": "working"}
		if x.kind != "" {
			m["agent"] = x.kind
		}
		return m
	}
	switch method {
	case "pane.get":
		if !ok {
			return nil, &HerdrError{Code: "pane_not_found", Message: "no pane " + id}, false
		}
		return map[string]any{"pane": view(id, x)}, nil, false
	case "agent.get":
		if !ok || x.kind == "" {
			return nil, &HerdrError{Code: "agent_not_found", Message: "no agent"}, false
		}
		a := view(id, x)
		if x.session != "" {
			a["agent_session"] = map[string]any{"kind": "id", "value": x.session}
		}
		return map[string]any{"agent": a}, nil, false
	case "pane.list", "agent.list":
		if r.listFails {
			return nil, &HerdrError{Code: "unavailable", Message: "herdr is down"}, false
		}
		list := []any{}
		for id, x := range r.live {
			if method == "pane.list" || x.kind != "" {
				list = append(list, view(id, x))
			}
		}
		key := map[string]string{"pane.list": "panes", "agent.list": "agents"}[method]
		return map[string]any{key: list}, nil, false
	case "workspace.list":
		return map[string]any{"workspaces": []any{map[string]any{"workspace_id": "w4", "label": routerLabel}}}, nil, false
	case "agent.prompt":
		r.sent = append(r.sent, fmt.Sprintf("prompt %v %v", p["target"], p["text"]))
	case "pane.send_text":
		r.sent = append(r.sent, fmt.Sprintf("text %s %v", id, p["text"]))
	case "pane.send_keys":
		r.sent = append(r.sent, fmt.Sprintf("keys %s %v", id, p["keys"]))
	case "workspace.close":
		r.sent = append(r.sent, fmt.Sprintf("close %v", p["workspace_id"]))
	}
	return map[string]any{}, nil, false
}

func (r *recheckRig) set(pane string, x recheckPane) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.live[pane] = x
}

// expect posts a command and checks its status, its code ("" none) and what
// reached herdr for it ("" nothing).
func (r *recheckRig) expect(why, action string, target, input map[string]any, code int, says, sent string) {
	r.h.t.Helper()
	r.mu.Lock()
	n := len(r.sent)
	r.mu.Unlock()
	got, body := postSessionCommand(r.h, action, target, input)
	r.mu.Lock()
	went := strings.Join(r.sent[n:], "; ")
	r.mu.Unlock()
	if gotSays, _ := body["code"].(string); got != code || gotSays != says || went != sent {
		r.h.t.Fatalf("%s: %s → %d %v, sent %q; want %d %q, sent %q", why, action, got, body, went, code, says, sent)
	}
}

var (
	recheckNone  = map[string]any{}
	recheckEnter = map[string]any{"keys": []string{"enter"}}
	recheckHi    = map[string]any{"text": "hi"}
)

// A command acts on the run its page saw only as the pane's herdr tells it
// right then, never as the Hub's last list still shows it: a pane id and
// workspace herdr gave another terminal's agent, or a session its terminal
// moved on to, take no chat, Ctrl-C or close; a binding or worker run that
// changed while herdr answered is checked after; a pane gone, or a machine
// whose last read failed, takes nothing.
func TestPaneCommandRechecksTheLivePane(t *testing.T) {
	r := newRecheckRig(t)

	r.set("w1:p1", recheckPane{"w1", "term-next", "codex", "thread-x"})
	if r.h.srv.samples.stale("") {
		t.Fatal("the last list is not fresh")
	}
	const swapped = "another terminal's agent under its pane and workspace"
	r.expect(swapped, "prompt", r.mine, recheckHi, 409, "target_changed", "")
	r.expect(swapped, "close", r.mine, recheckNone, 409, "target_changed", "")
	r.expect(swapped, "keys", r.mine, recheckEnter, 409, "target_changed", "")
	r.expect(swapped, "interrupt", r.mine, recheckNone, 409, "target_changed", "")

	r.set("w1:p1", recheckPane{"w1", "term-a", "pi", "sess-b"})
	const moved = "its terminal on another session"
	r.expect(moved, "prompt", r.mine, recheckHi, 409, "target_changed", "")
	r.expect(moved, "interrupt", r.mine, recheckNone, 409, "target_changed", "")
	r.expect(moved, "close", r.mine, recheckNone, 409, "target_changed", "")
	r.expect("keys typed into the terminal it shows", "keys", r.mine, recheckEnter, 200, "", "keys w1:p1 [enter]")

	r.set("w1:p1", recheckPane{"w1", "term-a", "pi", "sess-a"})
	r.expect("its run again", "prompt", r.mine, recheckHi, 200, "", "prompt w1:p1 hi")

	var again string
	r.onGet = func() {
		var err error
		if again, err = r.h.srv.attachSession("w1:p1", "again", r.sid, 7); err != nil || again == "" {
			t.Errorf("reattach: %q %v", again, err)
		}
	}
	r.expect("its pane bound to a new run of its session meanwhile", "prompt", r.mine, recheckHi, 409, "target_changed", "")
	r.mine = maps.Clone(r.mine)
	r.mine["binding"] = again
	r.expect("that new run", "prompt", r.mine, recheckHi, 200, "", "prompt w1:p1 hi")

	sp := r.h.sup
	r.onGet = func() {
		sp.mu.Lock()
		sp.installWorkerGenerationLocked(&Worker{Name: "wk", Kind: "pi", Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1",
			CreatedBy: routerName, CreatedAt: time.Now(), Status: workerStatusIdle})
		sp.mu.Unlock()
	}
	r.expect("a worker run put on its pane meanwhile", "prompt", r.mine, recheckHi, 409, "target_changed", "")
	sp.mu.Lock()
	delete(sp.st.Workers, "wk")
	sp.mu.Unlock()

	r.mu.Lock()
	delete(r.live, "w1:p1")
	r.mu.Unlock()
	r.expect("its pane gone", "prompt", r.mine, recheckHi, 409, "target_changed", "")

	r.mu.Lock()
	r.listFails = true
	r.mu.Unlock()
	r.h.srv.fetchHerdrSnapshot(t.Context())
	shell := map[string]any{"machine": "", "pane_id": "w2:p1", "workspace_id": "w2", "terminal_id": "term-s"}
	r.expect("its machine's last read failed", "keys", shell, recheckEnter, 409, "action_unavailable", "")
}

// What a pane takes is paneActions' judgment of what runs there now: a chat
// only a session's agent running, never typed into a shell; a fork only a
// local personal Claude Code or Codex this Hub started; an agent no session
// is bound to its keys, never a close as if a shell; a shell and the Hub's
// own close.
func TestPaneCommandGoesByWhatRunsNow(t *testing.T) {
	r := newRecheckRig(t)
	target := func(pane, ws, term string) map[string]any {
		return map[string]any{"machine": "", "pane_id": pane, "workspace_id": ws, "terminal_id": term}
	}

	r.set("w1:p1", recheckPane{"w1", "term-a", "", ""})
	r.expect("its agent gone from its terminal", "prompt", r.mine, recheckHi, 409, "action_unavailable", "")
	r.set("w1:p1", recheckPane{"w1", "term-a", "pi", "sess-a"})
	r.expect("a fork of what it can't fork", "fork", r.mine, map[string]any{"turn_id": "turn-0", "msg": "user"}, 409, "action_unavailable", "")

	unbound := target("w3:p1", "w3", "term-c")
	r.expect("an unbound agent's chat", "prompt", unbound, recheckHi, 409, "action_unavailable", "")
	r.expect("an unbound agent closed as a shell", "close", unbound, recheckNone, 409, "action_unavailable", "")
	r.expect("an unbound agent's terminal", "keys", unbound, recheckEnter, 200, "", "keys w3:p1 [enter]")

	shell := target("w2:p1", "w2", "term-s")
	r.expect("a shell's chat", "prompt", shell, recheckHi, 409, "action_unavailable", "")
	r.expect("typed into a shell", "text", shell, map[string]any{"text": "ls"}, 200, "", "text w2:p1 ls")
	r.expect("a shell closed", "close", shell, recheckNone, 200, "", "close w2")
	r.expect("the router's pane closed", "close", target("w4:p1", "w4", "term-r"), recheckNone, 200, "", "close w4")
}

package calico

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// paneRig is a Hub whose herdr has in w1:p1, terminal t1, a Claude Code this
// Hub started on session paneRigNative, bound, and a shell w2:p1 in t2; sent
// is what reached herdr, gets its pane.get calls, lists its full lists.
type paneRig struct {
	h            *testAPIHub
	sid, binding string
	mine, shell  map[string]any // their command targets

	mu          sync.Mutex
	panes       map[string][2]string // pane → workspace, terminal
	claude      string               // the pane the Claude Code runs in, "" none
	native      string               // on this session, "" paneRigNative
	kind        string               // or another agent, "" Claude Code
	sent        []string
	gets, lists int

	screen    string // what every pane shows
	cwd       string // where the Claude Code runs, at rest unless busy
	busy      bool
	status    string // what herdr calls it instead of idle or working, if anything
	exited    bool   // no agent process is left in a pane
	title     string // the Claude Code's, which /rename sets
	startErr  *HerdrError
	onRun     func(starts bool) // an agent started, or its workspace closed, under mu
	onKeys    func(keys string) // a pane took keys, under mu
	onPrompt  func()            // the Claude Code took a prompt, under mu
	promptErr *HerdrError
}

const paneRigNative = "11111111-1111-4111-8111-111111111111"

func newPaneRig(t *testing.T) *paneRig {
	t.Helper()
	resetTitlesForTest(t) // the next test may have a w1:p1 of its own
	r := &paneRig{h: newTestAPIHub(t, "hub"), panes: map[string][2]string{"w1:p1": {"w1", "t1"}, "w2:p1": {"w2", "t2"}}, claude: "w1:p1"}
	startFakeHerdrSocket(t, filepath.Join(r.h.dir, "herdr.sock"), r.herdr)
	var err error
	if r.sid, err = reserveSession(r.h.sup.db, sessionKey{"claude", "", paneRigNative}); err != nil {
		t.Fatal(err)
	}
	if r.binding, err = r.h.srv.attachSession("w1:p1", "mine", r.sid, 0); err != nil || r.binding == "" {
		t.Fatalf("attach: %q %v", r.binding, err)
	}
	r.h.srv.herdr.SetBorn("w1:p1", true)
	r.mine = map[string]any{"sid": r.sid, "binding": r.binding, "machine": "", "pane_id": "w1:p1", "workspace_id": "w1", "terminal_id": "t1"}
	r.shell = map[string]any{"machine": "", "pane_id": "w2:p1", "workspace_id": "w2", "terminal_id": "t2"}
	return r
}

func (r *paneRig) herdr(method string, p map[string]any) (any, *HerdrError, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if strings.HasSuffix(method, ".list") {
		r.lists++
	}
	id, _ := p["pane_id"].(string)
	if id == "" {
		id, _ = p["target"].(string)
	}
	at, ok := r.panes[id]
	view := func(id string, at [2]string) map[string]any {
		v := map[string]any{"pane_id": id, "workspace_id": at[0], "terminal_id": at[1]}
		if id == r.claude {
			v["agent"], v["agent_session"] = cmp.Or(r.kind, "claude"), map[string]any{"kind": "id", "value": cmp.Or(r.native, paneRigNative)}
			v["terminal_title_stripped"] = r.title
			v["cwd"], v["agent_status"] = r.cwd, map[bool]string{false: "idle", true: "working"}[r.busy]
			if r.status != "" {
				v["agent_status"] = r.status
			}
		}
		return v
	}
	switch method {
	case "pane.get":
		r.gets++
		if !ok {
			return nil, &HerdrError{Code: "pane_not_found", Message: "no pane " + id}, false
		}
		return map[string]any{"pane": view(id, at)}, nil, false
	case "pane.list", "agent.list":
		list := []any{}
		for id, at := range r.panes {
			if method == "pane.list" || id == r.claude {
				list = append(list, view(id, at))
			}
		}
		return map[string]any{map[string]string{"pane.list": "panes", "agent.list": "agents"}[method]: list}, nil, false
	case "workspace.list":
		return map[string]any{"workspaces": []any{}}, nil, false
	case "agent.get":
		if !ok || id != r.claude {
			return nil, &HerdrError{Code: "agent_not_found", Message: "no agent"}, false
		}
		return map[string]any{"agent": view(id, at)}, nil, false
	case "pane.read":
		text := r.screen
		if p["strip_ansi"] == true {
			text = stripANSI(text)
		}
		return map[string]any{"read": map[string]any{"text": text}}, nil, false
	case "agent.prompt":
		if r.promptErr != nil {
			return nil, r.promptErr, false
		}
		r.sent = append(r.sent, fmt.Sprintf("prompt %v %v", p["target"], p["text"]))
		if r.onPrompt != nil {
			r.onPrompt()
		}
		if name, ok := strings.CutPrefix(fmt.Sprint(p["text"]), "/rename "); ok && !r.exited {
			r.title = name
		}
	case "pane.send_text":
		r.sent = append(r.sent, fmt.Sprintf("text %s %v", id, p["text"]))
	case "pane.send_keys":
		r.sent = append(r.sent, fmt.Sprintf("keys %s %v", id, p["keys"]))
		if r.onKeys != nil {
			r.onKeys(fmt.Sprint(p["keys"]))
		}
	case "workspace.close":
		ws, _ := p["workspace_id"].(string)
		r.sent = append(r.sent, "close "+ws)
		maps.DeleteFunc(r.panes, func(_ string, at [2]string) bool { return at[0] == ws })
		if r.onRun != nil {
			r.onRun(false)
		}
	case "pane.process_info":
		if r.exited {
			return map[string]any{"process_info": map[string]any{"pane_id": id}}, nil, false
		}
		return map[string]any{"process_info": map[string]any{"pane_id": id,
			"foreground_processes": []map[string]any{{"pid": os.Getpid(), "name": "claude", "argv": []string{"claude"}}}}}, nil, false
	case "workspace.create":
		r.panes["w9:p1"] = [2]string{"w9", "t9"}
		return map[string]any{"workspace": map[string]any{"workspace_id": "w9"}, "root_pane": map[string]any{"pane_id": "w9:p1"}}, nil, false
	case "agent.start":
		if r.startErr != nil && r.startErr.Code != "agent_not_ready" {
			return nil, r.startErr, false
		}
		if r.claude = id; r.startErr != nil { // up, on a dialog
			return nil, r.startErr, false
		}
		r.sent = append(r.sent, fmt.Sprintf("start %s %v", id, p["args"]))
		if r.onRun != nil {
			r.onRun(true)
		}
	}
	return map[string]any{}, nil, false
}

// do posts a command: its status, what it says (code and error) and what
// reached herdr for it.
func (r *paneRig) do(action string, target, input map[string]any) (int, string, []string) {
	r.h.t.Helper()
	r.mu.Lock()
	n := len(r.sent)
	r.mu.Unlock()
	code, body := postSessionCommand(r.h, action, target, input)
	r.mu.Lock()
	defer r.mu.Unlock()
	return code, fmt.Sprint(body["code"], " ", body["error"]), slices.Clone(r.sent[n:])
}

// post is do off the test's goroutine, with ctx: its status, -1 for none.
func (r *paneRig) post(ctx context.Context, action string, target, input map[string]any) int {
	b, _ := json.Marshal(map[string]any{"target": target, "input": input})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, r.h.http.URL+"/api/session/"+action, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+r.h.token)
	resp, err := r.h.client.Do(req)
	if err != nil {
		return -1
	}
	resp.Body.Close()
	return resp.StatusCode
}

// sentNow is what reached herdr so far; asked, how many times it was asked
// of one pane, and for a full list.
func (r *paneRig) sentNow() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.sent)
}

func (r *paneRig) asked() (gets, lists int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gets, r.lists
}

// users is how many commands run or wait on key.
func (r *paneRig) users(key string) int {
	c := &r.h.srv.commands
	c.mu.Lock()
	defer c.mu.Unlock()
	if turn := c.m[key]; turn != nil {
		return turn.users
	}
	return 0
}

func with(m map[string]any, k string, v any) map[string]any {
	c := maps.Clone(m)
	if v == nil {
		delete(c, k)
	} else {
		c[k] = v
	}
	return c
}

// A command on a pane runs only on the run its page acted on: that session's
// binding, terminal and workspace now; a chat goes to a session's agent, never
// typed into a terminal; Ctrl-C is the Hub's; a target that names another
// machine, or more than a target has, does nothing.
func TestPaneCommandChecksItsRun(t *testing.T) {
	r := newPaneRig(t)
	keys := func(k string) map[string]any { return map[string]any{"keys": []string{k}} }
	none := map[string]any{}
	for _, c := range []struct {
		why           string
		action        string
		target, input map[string]any
		code          int
		says, sent    string // sent: what reaches herdr, "" nothing
	}{
		{"its chat", "prompt", r.mine, map[string]any{"text": "hi"}, 200, "", "prompt w1:p1 hi"},
		{"an old run's chat", "prompt", with(r.mine, "binding", "old"), map[string]any{"text": "hi"}, 409, "target_changed", ""},
		{"a shell's chat", "prompt", r.shell, map[string]any{"text": "hi"}, 409, "action_unavailable", ""},
		{"typed into a shell", "text", r.shell, map[string]any{"text": "ls"}, 200, "", "text w2:p1 ls"},
		{"keys into its terminal", "keys", r.mine, keys("esc"), 200, "", "keys w1:p1 [esc]"},
		{"another terminal under its pane id", "keys", with(r.shell, "terminal_id", "t0"), keys("enter"), 409, "target_changed", ""},
		{"a session's pane as a shell", "keys", with(with(r.mine, "sid", nil), "binding", nil), keys("enter"), 409, "target_changed", ""},
		{"interrupt", "interrupt", r.mine, none, 200, "", "keys w1:p1 [ctrl+c]"},
		{"interrupt with keys", "interrupt", r.mine, keys("enter"), 400, "bad_command", ""},
		{"fork of its run", "fork", r.mine, map[string]any{"turn_id": "x"}, 400, "bad fork point", ""},
		{"fork of an old run", "fork", with(r.mine, "binding", "old"), map[string]any{"turn_id": "turn-0", "msg": "user"}, 409, "target_changed", ""},
		{"close another workspace", "close", with(r.mine, "workspace_id", "w2"), none, 409, "target_changed", ""},
		{"no machine", "keys", with(r.shell, "machine", nil), keys("enter"), 400, "bad_command", ""},
		{"a machine not a string", "keys", with(r.shell, "machine", 0), keys("enter"), 400, "bad_command", ""},
		{"a pane of another machine", "keys", with(r.shell, "pane_id", "w2:p1@mac"), keys("enter"), 400, "bad_command", ""},
		{"a field no target has", "keys", with(r.shell, "name", "x"), keys("enter"), 400, "bad_command", ""},
		{"an external's field", "keys", with(r.shell, "via", "inbox"), keys("enter"), 400, "bad_command", ""},
		{"a query", "keys?pane_id=w1:p1", r.shell, keys("enter"), 400, "bad_command", ""},
		{"no such command", "explode", r.shell, none, 400, "bad_command", ""},
		{"its workspace closed", "close", r.mine, none, 200, "", "close w1"},
		{"the closed pane", "keys", r.mine, keys("enter"), 409, "target_changed", ""},
	} {
		code, says, sent := r.do(c.action, c.target, c.input)
		if code != c.code || !strings.Contains(says, c.says) || strings.Join(sent, "; ") != c.sent {
			t.Fatalf("%s: %d %q, sent %q; want %d %q, sent %q", c.why, code, says, sent, c.code, c.says, c.sent)
		}
	}
}

// Commands on one session run one at a time, in order, while another
// session's run alongside; one whose page gave up waiting runs nothing.
func TestPaneCommandsTakeTurns(t *testing.T) {
	r := newPaneRig(t)
	key := "sid " + r.sid
	unlock, err := r.h.srv.commands.lock(t.Context(), []string{key})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() { done <- r.post(context.Background(), "prompt", r.mine, map[string]any{"text": "first"}) }()
	waitUntil(t, 5*time.Second, "the prompt to wait its turn", func() bool { return r.users(key) == 2 })
	if code, _, sent := r.do("keys", r.shell, map[string]any{"keys": []string{"enter"}}); code != 200 || len(sent) != 1 {
		t.Fatalf("another session's keys while one waits: %d %q", code, sent)
	}
	unlock()
	if code, sent := <-done, r.sentNow(); code != 200 || len(sent) != 2 || sent[1] != "prompt w1:p1 first" {
		t.Fatalf("the prompt after its turn: %d, sent %q", code, sent)
	}

	if unlock, err = r.h.srv.commands.lock(t.Context(), []string{key}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { done <- r.post(ctx, "prompt", r.mine, map[string]any{"text": "late"}) }()
	waitUntil(t, 5*time.Second, "the late prompt to wait", func() bool { return r.users(key) == 2 })
	cancel()
	<-done
	waitUntil(t, 5*time.Second, "the late prompt to give up", func() bool { return r.users(key) == 1 })
	unlock()
	if sent := r.sentNow(); r.users(key) != 0 || len(sent) != 2 {
		t.Fatalf("a prompt given up: %d waiting, sent %q", r.users(key), sent)
	}
}

// Each command asks its pane's herdr of that pane once, though the last full
// list of its machine is still current, and asks no full list: the pane a
// close took, which no list shows gone yet, takes none.
func TestPaneCommandGoesByAFreshList(t *testing.T) {
	r := newPaneRig(t)
	if snap := r.h.srv.fetchHerdrSnapshot(t.Context()); !r.h.srv.samples.current(snap.turn) {
		t.Fatal("the last list is not current")
	}
	_, lists := r.asked()
	keys := map[string]any{"keys": []string{"enter"}}
	for i, c := range []struct {
		why, action string
		input       map[string]any
		code        int
		says        string
		sent        int
	}{
		{"keys by a fresh list", "keys", keys, 200, "", 1},
		{"close", "close", map[string]any{}, 200, "", 1},
		{"keys to the pane closed", "keys", keys, 409, "target_changed", 0},
	} {
		code, says, sent := r.do(c.action, r.shell, c.input)
		if gets, now := r.asked(); code != c.code || !strings.Contains(says, c.says) || len(sent) != c.sent || gets != i+1 || now != lists {
			t.Fatalf("%s: %d %q %q, %d pane reads, %d more lists", c.why, code, says, sent, gets, now-lists)
		}
	}
}

// A command on another machine's pane is checked against that machine's
// herdr, then goes to its node on the node's own route, its ids the node's.
func TestPaneCommandOnItsNode(t *testing.T) {
	r := newPaneRig(t)
	node := &paneRig{panes: map[string][2]string{"w1:p1": {"w1", "t9"}}}
	sock := filepath.Join(r.h.dir, "mac.sock")
	startFakeHerdrSocket(t, sock, node.herdr)
	var mu sync.Mutex
	var got []string
	old := false // from before a node stopped a turn itself
	r.h.srv.herdr.attach(&Machine{ID: "mac", Name: "mac", Online: true,
		conn: &herdrConn{dial: func(ctx context.Context) (net.Conn, error) { return (&net.Dialer{}).DialContext(ctx, "unix", sock) }},
		client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(req.Body)
			mu.Lock()
			got = append(got, req.Method+" "+req.URL.Path+" "+string(b)+" "+req.Header.Get("Authorization"))
			refused := old && strings.HasSuffix(req.URL.Path, "/interrupt")
			mu.Unlock()
			if err := req.Context().Err(); err != nil {
				return nil, err
			}
			if refused {
				return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("404 page not found")), Request: req}, nil
			}
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Request: req}, nil
		})}})
	target := map[string]any{"machine": "mac", "pane_id": "w1:p1@mac", "workspace_id": "w1@mac", "terminal_id": "t9"}
	keys := map[string]any{"keys": []string{"esc"}}
	if code, _, _ := r.do("keys", target, keys); code != 200 || len(got) != 1 || got[0] != `POST /api/panes/w1:p1/keys {"keys":["esc"]} ` {
		t.Fatalf("keys on mac: %d, node got %q", code, got)
	}
	if code, _, _ := r.do("keys", with(target, "terminal_id", "t1"), keys); code != 409 || len(got) != 1 {
		t.Fatalf("keys to another terminal on mac: %d, node got %q", code, got)
	}
	for _, o := range []bool{false, true} {
		got, old = nil, o
		want := []string{`POST /api/panes/w1:p1/interrupt {"take_back":false} `}
		if o {
			want = append(want, `POST /api/panes/w1:p1/keys {"keys":["ctrl+c"]} `)
		}
		if code, _, _ := r.do("interrupt", target, map[string]any{}); code != 200 || !slices.Equal(got, want) {
			t.Fatalf("a stop on mac, old node %v: %d, node got %q", o, code, got)
		}
	}
	// The page goes before the node answers: what it hands back is still heard.
	got, old = nil, false
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	w := httptest.NewRecorder()
	r.h.srv.stopRemote(w, httptest.NewRequest("POST", "/", nil).WithContext(gone), "w1:p1@mac", true)
	if w.Code != 200 || !slices.Equal(got, []string{`POST /api/panes/w1:p1/interrupt {"take_back":true} `}) {
		t.Fatalf("a stop whose page went: %d %s, node got %q", w.Code, w.Body, got)
	}
}

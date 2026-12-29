package calico

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// launchLines reads a launch's reply: one JSON object, or an early one's lines.
func launchLines(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var v map[string]any
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			t.Fatalf("reply line %q: %v", l, err)
		}
		out = append(out, v)
	}
	return out
}

// sessionOf is the key of record sid, its native session "" while it has
// none; false when there is no such record.
func sessionOf(t *testing.T, db *sql.DB, sid string) (sessionKey, bool) {
	t.Helper()
	var k sessionKey
	var native sql.NullString
	err := db.QueryRow(`SELECT kind, machine, native FROM sessions WHERE id = ?`, sid).Scan(&k[0], &k[1], &native)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	k[2] = native.String
	return k, err == nil
}

// paneSID is the sid pane is bound to, "" when none.
func paneSID(t *testing.T, db *sql.DB, pane string) string {
	t.Helper()
	var sid string
	if err := db.QueryRow(`SELECT sid FROM session_bindings WHERE pane = ?`, pane).Scan(&sid); err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return sid
}

// knownSession is the sid of k, a session the hub found (not launched).
func knownSession(t *testing.T, db *sql.DB, k sessionKey) string {
	t.Helper()
	ids, _, err := sessionIdentities(db, []sessionKey{k})
	if err != nil || ids[k] == "" {
		t.Fatalf("record of %v: %v", k, err)
	}
	return ids[k]
}

func countSessions(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// isolateForkOrigins gives the test forkOrigins of its own, loaded from its
// hub's database, as isolateHistory does the history.
func isolateForkOrigins(t *testing.T) {
	t.Helper()
	forkOrigins.Lock()
	by, byPane, loaded := forkOrigins.bySession, forkOrigins.byPane, forkOrigins.loaded
	forkOrigins.bySession, forkOrigins.byPane, forkOrigins.loaded = nil, nil, false
	forkOrigins.Unlock()
	t.Cleanup(func() {
		forkOrigins.Lock()
		forkOrigins.bySession, forkOrigins.byPane, forkOrigins.loaded = by, byPane, loaded
		forkOrigins.Unlock()
	})
}

// A launch from the page has its session's sid before any reply names its
// pane, the pane bound to it: an early launch's first line carries it, and
// its last line the same. A fresh session gets one made for it, a resumed one
// its own, and a pane already running it answers with it. A start that fails
// gets none: one made for it goes, its pane unbound, a session's own stays.
func TestLaunchAgentGivesSessionID(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	fakeAgentBins(t, "claude")
	isolateHistory(t)
	isolateForkOrigins(t)
	h := newTestAPIHub(t, "hub")
	db := h.srv.sup.db
	var mu sync.Mutex
	claude := fakeClaudeStdin(t)
	var nativeID string
	var input <-chan string
	panes, failStart, failPrompt := 0, false, false
	startFakeHerdrSocket(t, filepath.Join(h.dir, "herdr.sock"), func(method string, p map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "workspace.create":
			panes++
			ws := "w" + strconv.Itoa(panes)
			return map[string]any{"workspace": map[string]any{"workspace_id": ws}, "root_pane": map[string]any{"pane_id": ws + ":p1"}}, nil, false
		case "agent.start":
			if failStart { // refused at once: the pane exists, the agent never runs
				return nil, &HerdrError{Code: "agent_name_taken", Message: "taken"}, false
			}
		case "pane.send_input":
			args, stdin, err := claude(h.srv, p)
			if err != nil {
				return nil, &HerdrError{Code: "failed", Message: err.Error()}, false
			}
			nativeID, input = claudeSessionArg(args), stdin
			if failPrompt {
				nativeID = newUUIDv4() // the wrong session must never receive the prompt
			}
		case "agent.get":
			return fakeClaudeAgent(nativeID), nil, false
		case "agent.prompt":
			if failPrompt {
				return nil, &HerdrError{Code: "input_gone", Message: "输入框不见了"}, false
			}
		case "pane.list":
			return map[string]any{"panes": []map[string]any{{"pane_id": "w9:p1", "workspace_id": "w9"}}}, nil, false
		}
		return map[string]any{}, nil, false
	})
	fail := func(start, prompt bool) {
		mu.Lock()
		failStart, failPrompt = start, prompt
		mu.Unlock()
	}
	received := func() string {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if input == nil {
			t.Fatal("Claude launched without its input pipe")
		}
		text := <-input
		input = nil
		return text
	}
	launch := func(body map[string]any) (int, []map[string]any) {
		t.Helper()
		body["kind"], body["cwd"] = "claude", h.dir
		resp, raw := h.doOwner(http.MethodPost, "/api/agents", body)
		return resp.StatusCode, launchLines(t, raw)
	}

	// Fresh and early: the pane with its sid first, then the same once its task is in.
	code, lines := launch(map[string]any{"name": "fresh", "prompt": "hi", "early": true})
	first, last := lines[0], lines[len(lines)-1]
	sid, _ := first["sid"].(string)
	binding, _ := first["binding"].(string)
	pane, _ := first["pane_id"].(string)
	if k, ok := sessionOf(t, db, sid); code != 200 || len(lines) != 2 || first["starting"] != true || binding == "" ||
		last["pane_id"] != pane || last["sid"] != sid || last["binding"] != binding || last["sent"] != true ||
		!ok || k != (sessionKey{"claude", "", ""}) || paneSID(t, db, pane) != sid || received() != "hi" {
		t.Fatalf("early launch: %d %v, record %v %v", code, lines, k, ok)
	}

	// Its first task not in: it runs all the same, and keeps its sid.
	fail(false, true)
	code, lines = launch(map[string]any{"name": "unsent", "prompt": "hi"})
	sid, _ = lines[0]["sid"].(string)
	pane, _ = lines[0]["pane_id"].(string)
	if _, ok := sessionOf(t, db, sid); code != 202 || lines[0]["sent"] != false || !ok || paneSID(t, db, pane) != sid || received() != "" {
		t.Fatalf("unsent launch: %d %v", code, lines)
	}

	// Failed once its pane was answered: the sid made for it goes, its pane unbound.
	fail(true, false)
	n := countSessions(t, db)
	code, lines = launch(map[string]any{"name": "broken", "early": true})
	sid, _ = lines[0]["sid"].(string)
	pane, _ = lines[0]["pane_id"].(string)
	if _, ok := sessionOf(t, db, sid); code != 200 || len(lines) != 2 || sid == "" || lines[1]["error"] == nil || lines[1]["sid"] != nil ||
		ok || paneSID(t, db, pane) != "" || countSessions(t, db) != n {
		t.Fatalf("failed early launch: %v", lines)
	}

	// Reopening a session the hub knows: its own sid. Failed, it keeps it; started,
	// the pane has it; a pane already running it answers with it.
	const native = "44444444-4444-4444-8444-444444444444"
	known := knownSession(t, db, newSessionKey("claude", native, ""))
	n = countSessions(t, db)
	code, lines = launch(map[string]any{"name": "again", "args": resumeArgs("claude", native)})
	if k, _ := sessionOf(t, db, known); code != 502 || lines[0]["sid"] != nil || countSessions(t, db) != n || k[2] != native {
		t.Fatalf("failed resume: %d %v", code, lines)
	}
	fail(false, false)
	code, lines = launch(map[string]any{"name": "again", "args": resumeArgs("claude", native)})
	pane, _ = lines[0]["pane_id"].(string)
	if code != 200 || lines[0]["sid"] != known || paneSID(t, db, pane) != known || countSessions(t, db) != n {
		t.Fatalf("resume: %d %v", code, lines)
	}
	h.srv.rememberPaneSession("w9:p1", "claude", native)
	code, lines = launch(map[string]any{"name": "again", "args": resumeArgs("claude", native)})
	if code != 409 || lines[0]["code"] != "session_live" || lines[0]["pane_id"] != "w9:p1" || lines[0]["sid"] != known || paneSID(t, db, "w9:p1") != known {
		t.Fatalf("resume of a running session: %d %v", code, lines)
	}
}

// A fork's branch is a session of its own: its pane gets the branch's sid,
// found by the branch's id, on the first line and the last, and the source
// pane keeps its session and run.
func TestForkPaneGivesBranchItsOwnSID(t *testing.T) {
	shortForkChecks(t)
	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	fakeAgentBins(t, "claude")
	isolateHistory(t)
	isolateForkOrigins(t)
	h := newTestAPIHub(t, "hub")
	db := h.srv.sup.db
	const src = "11111111-1111-4111-8111-111111111111"
	entry := func(m map[string]any) string {
		m["sessionId"], m["cwd"] = src, h.dir
		b, _ := json.Marshal(m)
		return string(b) + "\n"
	}
	reply := func(s string) []any { return []any{map[string]any{"type": "text", "text": s}} }
	srcLog := filepath.Join(cfg, "projects", "w", src+".jsonl")
	if err := errors.Join(os.MkdirAll(filepath.Dir(srcLog), 0o700), os.MkdirAll(filepath.Join(cfg, "sessions"), 0o700), os.WriteFile(srcLog, []byte(
		entry(map[string]any{"type": "user", "uuid": "u1", "parentUuid": nil, "message": map[string]any{"role": "user", "content": "first"}})+
			entry(map[string]any{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "message": map[string]any{"id": "m1", "role": "assistant", "content": reply("one")}})+
			entry(map[string]any{"type": "user", "uuid": "u2", "parentUuid": "a1", "message": map[string]any{"role": "user", "content": "second"}})+
			entry(map[string]any{"type": "assistant", "uuid": "a2", "parentUuid": "u2", "message": map[string]any{"id": "m2", "role": "assistant", "content": reply("two")}})), 0o600)); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	branch := ""
	startFakeHerdrSocket(t, filepath.Join(h.dir, "herdr.sock"), func(method string, p map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "workspace.create":
			return map[string]any{"workspace": map[string]any{"workspace_id": "w1"}, "root_pane": map[string]any{"pane_id": "w1:p1"}}, nil, false
		case "agent.get":
			a := map[string]any{"agent": "claude", "name": "mine", "cwd": h.dir, "agent_status": "idle"}
			if p["target"] == "w0:p1" {
				a["agent_session"] = map[string]any{"kind": "path", "value": srcLog}
			}
			return map[string]any{"agent": a}, nil, false
		case "agent.start": // Claude Code registers the session it runs
			args, _ := p["args"].([]any)
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "--resume" {
					branch, _ = args[i+1].(string)
				}
			}
			b, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "sessionId": branch})
			os.WriteFile(filepath.Join(cfg, "sessions", strconv.Itoa(os.Getpid())+".json"), b, 0o600)
		case "pane.process_info":
			return map[string]any{"process_info": map[string]any{"pane_id": "w1:p1",
				"foreground_processes": []map[string]any{{"pid": os.Getpid(), "name": "claude", "argv": []string{"claude", "--resume", branch}}}}}, nil, false
		}
		return map[string]any{}, nil, false
	})
	h.srv.herdr.SetBorn("w0:p1", true)
	srcSID := knownSession(t, db, newSessionKey("claude", src, ""))
	srcRun, err := h.srv.attachSession("w0:p1", "mine", srcSID, 0)
	if err != nil {
		t.Fatal(err)
	}

	resp, raw := h.doOwner(http.MethodPost, "/api/panes/w0:p1/fork", map[string]any{"turn_id": "turn-0", "msg": "assistant", "text": "one", "session": src, "early": true})
	lines := launchLines(t, raw)
	first, last := lines[0], lines[len(lines)-1]
	sid, _ := first["sid"].(string)
	mu.Lock()
	fork := branch
	mu.Unlock()
	if k, _ := sessionOf(t, db, sid); resp.StatusCode != 200 || len(lines) != 2 || first["starting"] != true || first["pane_id"] != "w1:p1" ||
		last["pane_id"] != "w1:p1" || last["error"] != nil || last["sid"] != sid || last["binding"] != first["binding"] ||
		!isForkUUID(fork) || fork == src || k != newSessionKey("claude", fork, "") {
		t.Fatalf("fork: %d %s; branch %q", resp.StatusCode, raw, fork)
	}
	if run, _ := h.srv.attachSession("w0:p1", "mine", srcSID, 0); sid == srcSID || paneSID(t, db, "w1:p1") != sid || paneSID(t, db, "w0:p1") != srcSID || run != srcRun {
		t.Fatalf("branch %s in w1:p1 (bound to %s), source %s in w0:p1 (bound to %s, run %s, was %s)",
			sid, paneSID(t, db, "w1:p1"), srcSID, paneSID(t, db, "w0:p1"), run, srcRun)
	}
}

// A node keeps no sids: the hub reserves one for a launch it forwards once
// the node answers with the pane, and binds the pane by its hub-wide id. A
// resumed or taken-over session has its own; a launch that fails there gets
// none and leaves none; a takeover of a session that node no longer lists is
// answered by the hub.
func TestForwardedLaunchGetsHubSID(t *testing.T) {
	const machine = "mac-sid"
	const resumed, outside = "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	var mu sync.Mutex
	took := 0
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/agents", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Name string }
		_ = json.NewDecoder(r.Body).Decode(&b)
		switch b.Name {
		case "bad":
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": "节点启动失败", "pane_id": "w2:p1"})
		case "live":
			writeJSON(w, http.StatusConflict, map[string]any{"code": "session_live", "pane_id": "w3:p1", "error": "这个会话已经在运行"})
		default:
			writeJSON(w, http.StatusOK, map[string]any{"pane_id": "w1:p1", "workspace_id": "w1"})
		}
	})
	mux.HandleFunc("GET /api/external", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"sessions": []map[string]any{{"id": "cx-1", "kind": "codex", "session": outside, "cwd": "/w"}}})
	})
	mux.HandleFunc("POST /api/external/{id}/takeover", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		took++
		mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"pane_id": "w4:p1", "workspace_id": "w4", "name": "codex-33333333"})
	})
	node := httptest.NewServer(mux)
	t.Cleanup(node.Close)
	h := newTestAPIHub(t, "hub")
	db := h.srv.sup.db
	noHerdr := func(context.Context) (net.Conn, error) { return nil, errors.New("no herdr in this test") }
	h.srv.herdr.attach(&Machine{ID: machine, Name: machine, Home: "/w", Online: true, conn: &herdrConn{dial: noHerdr}, client: projectDirTestClient(node)})
	t.Cleanup(func() {
		remoteExternal.Lock()
		delete(remoteExternal.m, machine)
		remoteExternal.Unlock()
	})
	post := func(path string, body map[string]any) (int, map[string]any) {
		t.Helper()
		resp, raw := h.doOwner(http.MethodPost, path, body)
		var v map[string]any
		_ = json.Unmarshal(raw, &v)
		return resp.StatusCode, v
	}
	launch := func(name string, args []string) (int, map[string]any) {
		t.Helper()
		return post("/api/agents", map[string]any{"machine": machine, "kind": "codex", "name": name, "cwd": "/w", "args": args})
	}

	// Fresh: one made for it, of that machine, its pane bound by the hub-wide id.
	code, r := launch("ok", nil)
	sid, _ := r["sid"].(string)
	if k, ok := sessionOf(t, db, sid); code != 200 || r["pane_id"] != join("w1:p1", machine) || r["binding"] == nil ||
		!ok || k != (sessionKey{"codex", machine, ""}) || paneSID(t, db, join("w1:p1", machine)) != sid {
		t.Fatalf("fresh launch there: %d %v, record %v", code, r, k)
	}

	// Reopened, or already running there: the session's own.
	known := knownSession(t, db, newSessionKey("codex", resumed, machine))
	for _, name := range []string{"ok", "live"} {
		code, r = launch(name, resumeArgs("codex", resumed))
		if pane, _ := r["pane_id"].(string); (code == 409) != (name == "live") || r["sid"] != known || paneSID(t, db, pane) != known {
			t.Fatalf("%s resume there: %d %v", name, code, r)
		}
	}

	// Failed there: no sid, none made.
	n := countSessions(t, db)
	if code, r = launch("bad", nil); code != 502 || r["sid"] != nil || countSessions(t, db) != n {
		t.Fatalf("failed launch there: %d %v", code, r)
	}

	// Taken over there: the session that node lists under the id, by its own sid.
	outsideSID := knownSession(t, db, newSessionKey("codex", outside, machine))
	code, r = post("/api/external/cx-1@"+machine+"/takeover", nil)
	if code != 200 || r["pane_id"] != join("w4:p1", machine) || r["sid"] != outsideSID || paneSID(t, db, join("w4:p1", machine)) != outsideSID {
		t.Fatalf("takeover there: %d %v", code, r)
	}
	code, _ = post("/api/external/cx-9@"+machine+"/takeover", nil)
	mu.Lock()
	defer mu.Unlock()
	if code != 404 || took != 1 {
		t.Fatalf("takeover of a session gone there: %d, node asked %d times", code, took)
	}
}

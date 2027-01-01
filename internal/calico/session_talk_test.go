package calico

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// cxAt is a rollout line logged at at.
func cxAt(at time.Time, typ string, payload map[string]any) string {
	b, _ := json.Marshal(map[string]any{"timestamp": at.UTC().Format(time.RFC3339Nano), "type": typ, "payload": payload})
	return string(b)
}

func cxSaid(at time.Time, role, phase, text string) string {
	p := map[string]any{"type": "message", "role": role, "content": []any{map[string]any{"type": "input_text", "text": text}}}
	if phase != "" {
		p["phase"] = phase
	}
	return cxAt(at, "response_item", p)
}

// cxReopened is what Codex logs when a thread is merely reopened at at, and
// later: settings, injected context, a failed turn and plenty of bookkeeping,
// past a first read's window. None of it talks.
func cxReopened(at time.Time) []string {
	lines := []string{
		cxAt(at, "event_msg", map[string]any{"type": "thread_settings_applied"}),
		cxSaid(at, "user", "", "<environment_context>\n  <cwd>/w</cwd>\n</environment_context>"),
		cxSaid(at, "user", "", "# AGENTS.md instructions for /w\n\n<INSTRUCTIONS>…</INSTRUCTIONS>"),
		cxAt(at, "turn_context", map[string]any{"cwd": "/w"}),
		cxAt(at, "event_msg", map[string]any{"type": "task_complete", "error": map[string]any{"message": "stream disconnected"}}),
	}
	for range talkWindow / 1000 * 2 {
		lines = append(lines, cxAt(at, "event_msg", map[string]any{"type": "token_count", "info": strings.Repeat("x", 1000)}))
	}
	return lines
}

// cxTalk is a thread asked at asked, working through commentary and a tool,
// answered at answered.
func cxTalk(id string, asked, answered time.Time) []string {
	return []string{
		cxMeta(id, "", "", 0, 0),
		cxSaid(asked, "user", "", "按真实对话时间排序"),
		cxSaid(asked.Add(time.Minute), "assistant", "commentary", "先看看代码"),
		cxAt(asked.Add(2*time.Minute), "response_item", map[string]any{"type": "function_call", "name": "shell", "arguments": `{"command":["ls"]}`, "call_id": "c1"}),
		cxAt(asked.Add(3*time.Minute), "response_item", map[string]any{"type": "function_call_output", "call_id": "c1", "output": "ok"}),
		cxSaid(answered, "assistant", "final_answer", "改好了"),
	}
}

// talkRollout writes a rollout of thread id under home's sessions, dated day.
func talkRollout(t *testing.T, home, id string, day time.Time, lines ...string) string {
	t.Helper()
	dir := filepath.Join(home, "sessions", day.Format("2006"), day.Format("01"), day.Format("02"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "rollout-"+day.Format("2006-01-02T15-04-05")+"-"+id+".jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A log's talk time is its last user message or final reply, by the log's own
// time: what a reopening app writes after, context it injects, tools,
// commentary and errors are not talk, however much of it follows. A
// compressed rollout reads the same; a log with no timed message has none,
// one that can't be read is told apart.
func TestReadTalk(t *testing.T) {
	readTalk := func(path, format string) int64 {
		fi, _ := statTalkLog(path)
		return (talkPath{path: path, format: format}).read(fi, talkLog{}).at
	}
	home := t.TempDir()
	const id = "019b0000-1111-4222-8333-444444444441"
	asked, answered := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 24, 10, 5, 0, 0, time.UTC)
	p := talkRollout(t, home, id, asked, slices.Concat(cxTalk(id, asked, answered), cxReopened(time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)))...)
	if fi, _ := os.Stat(p); fi.Size() <= talkWindow {
		t.Fatalf("rollout of %d bytes: the window's growth is not covered", fi.Size())
	}
	if got := readTalk(p, "codex"); got != answered.UnixMilli() {
		t.Fatalf("talk time %v, want the final answer's %v", time.UnixMilli(got).UTC(), answered)
	}
	if got := readTalk(cxCompress(t, p), "codex"); got != answered.UnixMilli() {
		t.Fatalf("compressed: talk time %v, want %v", time.UnixMilli(got).UTC(), answered)
	}
	untimed := filepath.Join(home, "untimed.jsonl") // as Cursor's logs: no times
	if err := os.WriteFile(untimed, []byte(`{"type":"user","message":{"content":"问"}}`+"\n"+
		`{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"答"}]}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readTalk(untimed, "claude"); got != 0 {
		t.Fatalf("untimed log: %d, want none", got)
	}
	if got := readTalk(filepath.Join(home, "gone.jsonl"), "claude"); got != -1 {
		t.Fatalf("missing log: %d, want unreadable", got)
	}
}

func TestTalkLongTurn(t *testing.T) {
	const id = "019b0000-1111-4222-8333-444444444448"
	asked := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
	later := asked.Add(time.Hour)
	home := t.TempDir()
	note := cxSaid(later, "assistant", "commentary", strings.Repeat("x", 1200))
	notes := strings.Repeat(note+"\n", maxTailTurnMessages+1)
	write := func(at time.Time, tail string) string {
		return talkRollout(t, home, id, asked, cxMeta(id, "", "", 0, 0), cxSaid(at, "user", "", "开始"), notes+tail)
	}
	p := talkPath{path: write(asked, ""), format: "codex"}
	var old talkLog
	check := func(want time.Time, resume bool) {
		t.Helper()
		fi, err := os.Stat(p.path)
		if err != nil {
			t.Fatal(err)
		}
		old = p.read(fi, old)
		if old.at != want.UnixMilli() || (old.stamp != nil) != resume {
			t.Fatalf("got %v, resumable=%t, want %v, %t", time.UnixMilli(old.at), old.stamp != nil, want, resume)
		}
	}
	check(asked, true)         // the speaker is outside the chat view and the first read window
	old.at = later.UnixMilli() // the cached time stands until a new speaker or a rewrite
	appendLines(t, p.path, note)
	check(later, true)
	replaced := asked.Add(-time.Hour)
	write(replaced, strings.Repeat(note+"\n", 3))
	check(replaced, true)

	// A tool following untagged prose makes it commentary retroactively.
	appendLines(t, p.path, cxSaid(later, "assistant", "", "我先看看"))
	check(later, false)
	appendLines(t, p.path, cxAt(later, "response_item", map[string]any{"type": "function_call", "name": "shell"}))
	check(replaced, true)
	final := cxSaid(later, "assistant", "final_answer", "好了")
	appendLog(t, p.path, final[:20])
	check(replaced, false)
	appendLines(t, p.path, final[20:])
	check(later, true)
}

// A session's log is found once, by one walk, and read again only when it
// changes: appended settings leave the time, a new message moves it, a
// rollout compressed in place is found again, and a plain one Codex writes
// beside it is read before it. After a restart, a log stored as read and
// unchanged is not read again; a session with no log has no time, and one
// still being read is told pending.
func TestSessionTalkKeepsReadLogs(t *testing.T) {
	h := newTestAPIHub(t, "talk")
	codex := filepath.Join(h.dir, "codex")
	t.Setenv("CODEX_HOME", codex)
	const id, none = "019b0000-1111-4222-8333-444444444442", "019b0000-1111-4222-8333-444444444443"
	asked, answered := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 23, 9, 5, 0, 0, time.UTC)
	p := talkRollout(t, codex, id, asked, cxTalk(id, asked, answered)...)
	key := [3]string{"codex", "", id}
	talk := func(s *Server) time.Time {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		got, pending := s.sessionTalk(ctx, [][3]string{key, {"codex", "", none}})
		if _, ok := got[[3]string{"codex", "", none}]; ok || len(got) != 1 || pending != 0 {
			t.Fatalf("talk times %v, %d pending; want %s's alone, none pending", got, pending, id)
		}
		return got[key]
	}
	if got := talk(h.srv); !got.Equal(answered) {
		t.Fatalf("talk time %v, want %v", got, answered)
	}
	appendLines(t, p, cxReopened(time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC))...)
	if got := talk(h.srv); !got.Equal(answered) {
		t.Fatalf("reopened: talk time %v, want %v", got, answered)
	}
	again := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	appendLines(t, p, cxSaid(again, "user", "", "继续"))
	if got := talk(h.srv); !got.Equal(again) {
		t.Fatalf("talked again: %v, want %v", got, again)
	}
	z := cxCompress(t, p)
	if got := talk(h.srv); !got.Equal(again) {
		t.Fatalf("compressed: %v, want %v", got, again)
	}

	// A stored answer for the very file stands: the log is not read again.
	stored := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if res, err := h.srv.sup.db.Exec(`UPDATE session_talk SET at = ? WHERE path = ?`, stored.UnixMilli(), z); err != nil {
		t.Fatal(err)
	} else if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("%d stored rows for %s, want 1", n, z)
	}
	restarted := &Server{home: h.dir, sup: h.srv.sup, herdr: h.srv.herdr}
	if got := talk(restarted); !got.Equal(stored) {
		t.Fatalf("after a restart: %v, want the stored %v", got, stored)
	}
	var gone int
	if err := h.srv.sup.db.QueryRow(`SELECT count(*) FROM session_talk WHERE path = ?`, p).Scan(&gone); err != nil || gone != 0 {
		t.Fatalf("the plain rollout compressed away stays stored: %d, %v", gone, err)
	}

	// Codex goes on with the thread in a plain rollout beside the compressed
	// one, which stays: the plain one is read, as reading the session does.
	later := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	if err := os.WriteFile(p, []byte(strings.Join(append(cxTalk(id, asked, answered), cxSaid(later, "user", "", "再看看")), "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := talk(h.srv); !got.Equal(later) {
		t.Fatalf("beside a plain rollout: %v, want %v", got, later)
	}
	if got := talk(restarted); !got.Equal(later) {
		t.Fatalf("beside a plain rollout, after a restart: %v, want %v", got, later)
	}

	// A log still being read is told pending, and has no time yet.
	reading := talkKey{"codex", "019b0000-1111-4222-8333-444444444449"}
	h.srv.talk.mu.Lock()
	h.srv.talk.busy[reading] = make(chan struct{}) // queued by someone else, not done
	h.srv.talk.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if got, pending := h.srv.localTalk(ctx, []talkKey{reading, {"codex", id}}); pending != 1 || len(got) != 1 || got[talkKey{"codex", id}] != later.UnixMilli() {
		t.Fatalf("with one being read: %v, %d pending; want %s's alone, 1 pending", got, pending, id)
	}
}

// A node's sessions get their talk times from the node, one batch per
// machine, later from its last answer. A node from before talk times, or one
// offline, gives none, and the same id on the hub is the hub's own. A node
// answers in the order asked, looking for no session historyTranscript would
// not take.
func TestSessionTalkFromNodes(t *testing.T) {
	h := newTestAPIHub(t, "talk-hub")
	t.Setenv("CODEX_HOME", "") // each machine's own
	nodeHome := t.TempDir()
	const id = "019b0000-1111-4222-8333-444444444444"
	asked, answered := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	p := talkRollout(t, filepath.Join(nodeHome, ".codex"), id, asked, cxTalk(id, asked, answered)...)
	nodeAPI := httptest.NewServer((&Server{node: true, home: nodeHome}).NodeRoutes())
	t.Cleanup(nodeAPI.Close)
	oldAPI := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(oldAPI.Close)
	noHerdr := func(context.Context) (net.Conn, error) { return nil, errors.New("no herdr in this test") }
	h.srv.herdr.attach(&Machine{ID: "mac", Name: "mac", Home: nodeHome, Online: true, conn: &herdrConn{dial: noHerdr}, client: projectDirTestClient(nodeAPI)})
	h.srv.herdr.attach(&Machine{ID: "old", Name: "old", Home: nodeHome, Online: true, conn: &herdrConn{dial: noHerdr}, client: projectDirTestClient(oldAPI)})
	h.srv.herdr.attach(&Machine{ID: "off", Name: "off", Home: nodeHome})
	keys := [][3]string{{"codex", "mac", id}, {"codex", "old", id}, {"codex", "off", id}, {"codex", "", id}}
	talk := func() map[[3]string]time.Time {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		got, _ := h.srv.sessionTalk(ctx, keys)
		return got
	}
	if got := talk(); len(got) != 1 || !got[keys[0]].Equal(answered) {
		t.Fatalf("talk times %v, want mac's alone at %v", got, answered)
	}
	resp, err := http.Post(nodeAPI.URL+nodeTalkPath, "application/json",
		strings.NewReader(`{"sessions":[["codex",""],["codex","../`+id+`"],["codex","`+id+`"]],"wait":5000}`))
	if err != nil {
		t.Fatal(err)
	}
	var answer struct {
		At      []int64 `json:"at"`
		Pending int     `json:"pending"`
	}
	if json.NewDecoder(resp.Body).Decode(&answer) != nil || resp.Body.Close() != nil ||
		!slices.Equal(answer.At, []int64{0, 0, answered.UnixMilli()}) || answer.Pending != 0 {
		t.Fatalf("node answer %+v, want only the valid id's time, in order", answer)
	}
	again := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	appendLines(t, p, cxSaid(again, "user", "", "继续"))
	if got := talk(); !got[keys[0]].Equal(answered) {
		t.Fatalf("a list: %v, want the node's last answer %v", got[keys[0]], answered)
	}
}

// The case reported: two Codex App threads the app reopened an hour ago (its
// updated time) last talked 25 and 26 days ago. They list by when they
// talked, newest first, marked so, and the activity a GET stored before by
// the app's time goes back to it. A thread whose log is gone has no time,
// never the app's: listed last.
func TestProjectSessionsListByTalk(t *testing.T) {
	h := newTestAPIHub(t, "talk-list")
	setupTCCGuardTest(t)
	codex := filepath.Join(h.dir, "codex")
	for k, v := range map[string]string{"CODEX_HOME": codex, "CLAUDE_CONFIG_DIR": filepath.Join(h.dir, ".claude"),
		"CURSOR_CONFIG_DIR": "", "CURSOR_DATA_DIR": "", "XDG_CONFIG_HOME": ""} {
		t.Setenv(k, v)
	}
	dir := projectLaunchTempDir(t)
	db := h.srv.sup.db
	p, err := createHubProject(db, hubProjectRequest{Name: "P", Directories: []projectDirectory{{"", dir}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(codex, 0o700); err != nil {
		t.Fatal(err)
	}
	state, err := sql.Open("sqlite", filepath.Join(codex, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	if _, err := state.Exec(`CREATE TABLE threads(id TEXT, name TEXT, title TEXT, first_user_message TEXT, cwd TEXT, rollout_path TEXT,
		created_at INTEGER, created_at_ms INTEGER, updated_at INTEGER, updated_at_ms INTEGER, originator TEXT, archived INTEGER, source TEXT)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	reopened := now.Add(-time.Hour)
	threads := map[string]time.Time{"019b0000-1111-4222-8333-444444444445": now.Add(-26 * 24 * time.Hour), "019b0000-1111-4222-8333-444444444446": now.Add(-25 * 24 * time.Hour)}
	const gone = "019b0000-1111-4222-8333-444444444447"
	threads[gone] = time.Time{}
	for id, answered := range threads {
		asked, path := answered.Add(-time.Hour), filepath.Join(codex, "missing.jsonl")
		if id != gone {
			path = talkRollout(t, codex, id, asked, slices.Concat(cxTalk(id, asked, answered), cxReopened(reopened))...)
		}
		if _, err := state.Exec(`INSERT INTO threads VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, "", "", "thread "+id, dir, path,
			reopened.Unix(), reopened.UnixMilli(), reopened.Unix(), reopened.UnixMilli(), "", 0, "vscode"); err != nil {
			t.Fatal(err)
		}
	}
	newer := "019b0000-1111-4222-8333-444444444446"
	// A GET from before stored it by its app's time.
	if err := saveProjectActivity(db, 1, []projectSessionRow{{SessionRef: SessionRef{Kind: "codex", Session: newer, Cwd: dir},
		Updated: reopened.UTC().Format(time.RFC3339), Project: p.ID, Automatic: p.ID, bound: dir}}); err != nil {
		t.Fatal(err)
	}

	rows, _, _, _, err := h.srv.projectSessionRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rows {
		if r.Project == p.ID {
			got = append(got, fmt.Sprintf("%s %s %v", r.Session, r.Updated, r.Talked))
		}
	}
	at := func(id string) string { return threads[id].UTC().Format(time.RFC3339) }
	older := "019b0000-1111-4222-8333-444444444445"
	if want := []string{newer + " " + at(newer) + " true", older + " " + at(older) + " true", gone + "  false"}; !slices.Equal(got, want) {
		t.Fatalf("listed %q, want %q", got, want)
	}
	var updated string
	var talked bool
	if err := db.QueryRow(`SELECT updated, talked FROM project_activity_sessions WHERE session = ?`, newer).Scan(&updated, &talked); err != nil ||
		updated != at(newer) || !talked {
		t.Fatalf("stored %q talked %v, %v; want %s by its talk", updated, talked, err, at(newer))
	}
}

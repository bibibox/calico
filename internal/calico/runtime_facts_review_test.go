package calico

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A machine's herdr list with an item that names nothing (null, {}, a pane
// with no pane_id) is no whole answer from that machine: the others' stand,
// it is not answered. An empty list is whole, and a node's ids take its
// suffix once checked. This computer alone answering no whole list is an
// error, its herdr still up.
func TestHerdrListItemsNeedIDs(t *testing.T) {
	var mu sync.Mutex
	replies := map[string]map[string]string{"": {}, "mac": {}}
	set := func(machine, method, raw string) { mu.Lock(); replies[machine][method] = raw; mu.Unlock() }
	conn := func(machine string) *herdrConn {
		return &herdrConn{dial: func(context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				line, err := bufio.NewReader(c2).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct{ ID, Method string }
				_ = json.Unmarshal(line, &req)
				mu.Lock()
				res := replies[machine][req.Method]
				mu.Unlock()
				fmt.Fprintf(c2, "{\"id\":%q,\"result\":%s}\n", req.ID, res)
			}()
			return c1, nil
		}}
	}
	h := newHerdr("", "local", t.TempDir())
	h.local.conn = conn("")
	h.remote["mac"] = &Machine{ID: "mac", Name: "mac", Online: true, conn: conn("mac")}
	set("", "workspace.list", `{"workspaces":[{"workspace_id":"w1"}]}`)
	set("", "pane.list", `{"panes":[{"pane_id":"w1:p1","workspace_id":"w1"}]}`)
	set("", "agent.list", `{"agents":[{"pane_id":"w1:p1","agent":"pi"}]}`)
	list := func(method string) ([]string, map[string]bool, error) {
		t.Helper()
		raw, answered, err := h.listWithStatus(t.Context(), method, false, false)
		if err != nil {
			return nil, answered, err
		}
		var body map[string][]map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, items := range body {
			for _, it := range items {
				id, _ := it["pane_id"].(string)
				if id == "" {
					id, _ = it["workspace_id"].(string)
				}
				ids = append(ids, id)
			}
		}
		return ids, answered, nil
	}

	for _, c := range []struct{ method, reply string }{
		{"pane.list", `{"panes":[null]}`},
		{"pane.list", `{"panes":[{}]}`},
		{"pane.list", `{"panes":[{"workspace_id":"w2"}]}`},
		{"agent.list", `{"agents":[null]}`},
		{"agent.list", `{"agents":[{}]}`},
		{"workspace.list", `{"workspaces":[{}]}`},
	} {
		set("mac", c.method, c.reply)
		ids, answered, err := list(c.method)
		if err != nil || !answered[""] || answered["mac"] || len(ids) != 1 || ids[0] != "w1:p1" && ids[0] != "w1" {
			t.Fatalf("%s %s: ids %v answered %v err %v", c.method, c.reply, ids, answered, err)
		}
	}
	for reply, want := range map[string][]string{
		`{"panes":[]}`:                    {"w1:p1"},
		`{"panes":null}`:                  {"w1:p1"},
		`{"panes":[{"pane_id":"w1:p1"}]}`: {"w1:p1", "w1:p1@mac"},
	} {
		set("mac", "pane.list", reply)
		if ids, answered, err := list("pane.list"); err != nil || !answered["mac"] || !slices.Equal(ids, want) {
			t.Fatalf("%s: ids %v answered %v err %v; want %v", reply, ids, answered, err, want)
		}
	}

	h.mu.Lock()
	delete(h.remote, "mac")
	h.mu.Unlock()
	set("", "agent.list", `{"agents":[{}]}`)
	if _, answered, err := list("agent.list"); err == nil || answered[""] || !h.local.Online {
		t.Fatalf("this computer alone, no whole list: answered %v err %v online %v", answered, err, h.local.Online)
	}
}

// A node's list with a session without its id is no answer: the last one
// stands, kept. A session the node itself marks stale is none to take over,
// and the node is asked again for it only once its copy is no longer fresh.
func TestRemoteExternalRowsNeedIDsAndFreshness(t *testing.T) {
	var answer atomic.Value
	var asked atomic.Int32
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		row := map[string]any{"id": "cx-1", "kind": "codex", "session": "s1"}
		switch answer.Load() {
		case "noid":
			row = map[string]any{}
		case "stale":
			row["stale"] = true
		}
		writeJSON(w, http.StatusOK, map[string]any{"sessions": []map[string]any{row}})
	}))
	t.Cleanup(node.Close)
	const id = "ext-ids-node"
	dir := t.TempDir()
	s := &Server{herdr: newHerdr(filepath.Join(dir, "herdr.sock"), "hub", dir), home: dir}
	s.herdr.attach(&Machine{ID: id, Name: id, Online: true, client: projectDirTestClient(node)})
	forgetRemoteExternal(t, id)
	online := Machine{ID: id, Online: true}

	answer.Store("ok")
	if got := s.refreshRemoteExternal(online); len(got) != 1 {
		t.Fatalf("first answer: %v", got)
	}
	answer.Store("noid")
	if got := s.refreshRemoteExternal(online); got != nil {
		t.Fatalf("a session without its id is no answer: %v", got)
	}
	if list, src := s.remoteExternalView(online); len(list) != 1 || list[0].ID != join("cx-1", id) || src[sourceNode] != sampleKept {
		t.Fatalf("the last answer stands, kept: %v %v", list, src)
	}

	answer.Store("stale")
	n := asked.Load()
	if e := s.remoteExternalByID(join("cx-1", id)); e != nil || asked.Load() != n+1 {
		t.Fatalf("marked stale by its node: %+v, asked %d times", e, asked.Load()-n)
	}
	if e := s.remoteExternalByID(join("cx-1", id)); e != nil || asked.Load() != n+1 {
		t.Fatalf("its copy fresh, not asked again: %+v, asked %d times", e, asked.Load()-n)
	}
	answer.Store("ok")
	remoteExternal.Lock()
	c := remoteExternal.m[id]
	c.at, c.tried = c.at.Add(-remoteFresh), c.tried.Add(-remoteFresh)
	remoteExternal.Unlock()
	if e := s.remoteExternalByID(join("cx-1", id)); e == nil || e.Stale || asked.Load() != n+2 {
		t.Fatalf("its copy no longer fresh, asked again: %+v, asked %d times", e, asked.Load()-n)
	}
}

// A session only stale samples list gets the record it has, and none is made
// for it, outside herdr and on the project list alike; one fresh copy of it
// makes one as usual.
func TestStaleSamplesMakeNoRecord(t *testing.T) {
	t.Parallel()
	r := newBindingRig(t)
	known := sessionKey{"claude", "", "n-known"}
	ids, _, err := sessionIdentities(r.db, []sessionKey{known})
	if err != nil || ids[known] == "" {
		t.Fatalf("known: %v %v", ids, err)
	}
	records := func(native string) int {
		t.Helper()
		var n int
		if err := r.db.QueryRow(`SELECT count(*) FROM sessions WHERE native = ?`, native).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	ext := []*External{
		{Kind: "claude", Session: "n-stale", Stale: true},
		{Kind: "claude", Session: "n-known", Stale: true},
		{Kind: "claude", Session: "n-both", Stale: true},
		{Kind: "claude", Session: "n-both"},
	}
	r.s.withExternalSIDs(ext)
	if ext[0].SID != "" || records("n-stale") != 0 || ext[1].SID != ids[known] || ext[2].SID == "" || ext[2].SID != ext[3].SID {
		b, _ := json.Marshal(ext)
		t.Fatalf("external sids = %s; n-stale records %d", b, records("n-stale"))
	}

	// Calico's own listing (here by its title) is no fresh source of a personal session.
	cands := r.s.collectProjectCandidates([]AgentView{{IsAgent: true, Kind: "claude", Session: "p-pane", Stale: true},
		{IsAgent: true, Kind: "claude", Session: "p-titled", Stale: true}}, []*External{
		{ID: "c1", Kind: "claude", Session: "p-stale", Stale: true},
		{ID: "c2", Kind: "claude", Session: "p-ended", Stale: true},
	}, []*External{{ID: "c3", Kind: "claude", Session: "p-titled", Title: "[calico] 1 new event"}},
		[]*Ended{{Kind: "claude", Session: "p-ended", Ended: time.Now()}}, nil)
	stale := map[string]bool{}
	for _, c := range cands {
		stale[c.Session] = c.stale
	}
	if len(stale) != 4 || !stale["p-stale"] || !stale["p-pane"] || !stale["p-titled"] || stale["p-ended"] {
		t.Fatalf("candidates stale = %v", stale)
	}

	ref := func(native string) SessionRef { return SessionRef{Kind: "claude", Session: native} }
	rows := []projectSessionRow{{SessionRef: ref("p-stale"), stale: true}, {SessionRef: ref("n-known"), stale: true}, {SessionRef: ref("p-both"), stale: true}}
	recorded := []projectSessionRow{{SessionRef: ref("p-both")}}
	if err := identifyProjectRows(r.db, rows, recorded); err != nil {
		t.Fatal(err)
	}
	if rows[0].SID != "" || records("p-stale") != 0 || rows[1].SID != ids[known] || rows[2].SID == "" || rows[2].SID != recorded[0].SID {
		t.Fatalf("project rows = %+v %+v; p-stale records %d", rows, recorded, records("p-stale"))
	}
}

// An app index read in part (a folder under it denied) or not read keeps the
// rows it gave last that it does not give now, stale, and its last full
// sample stands; one not here reads as none. The Antigravity CLI's stands for
// Claude's and Cursor's, read alike.
func TestDesktopIndexInPartKeepsRows(t *testing.T) {
	s, home := historyServer(t)
	desktopCache.Lock()
	at, rows, app, sources := desktopCache.at, desktopCache.rows, desktopCache.app, desktopCache.sources
	desktopCache.rows, desktopCache.sources = nil, nil
	desktopCache.Unlock()
	t.Cleanup(func() {
		desktopCache.Lock()
		desktopCache.at, desktopCache.rows, desktopCache.app, desktopCache.sources = at, rows, app, sources
		desktopCache.Unlock()
	})
	brain := filepath.Join(home, ".gemini", "antigravity-cli", "brain")
	const a, b = "aaaaaaaa-1111-1111-1111-111111111111", "bbbbbbbb-2222-2222-2222-222222222222"
	for _, id := range []string{a, b} {
		p := filepath.Join(brain, id, ".system_generated", "logs", "transcript.jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{\"type\":\"USER_INPUT\",\"content\":\"q\"}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(step string, src string, want map[string]bool) {
		t.Helper()
		forgetDesktopRows()
		got := map[string]bool{}
		listed, _ := s.desktopRows()
		for _, d := range listed {
			if d.app == appAgyCLI {
				got[d.session] = d.stale
			}
		}
		desktopCache.Lock()
		gotSrc := desktopCache.sources[sourceAgyCLI]
		desktopCache.Unlock()
		if gotSrc != src || len(got) != len(want) {
			t.Fatalf("%s: rows %v source %s; want %v %s", step, got, gotSrc, want, src)
		}
		for id, stale := range want {
			if was, ok := got[id]; !ok || was != stale {
				t.Fatalf("%s: rows %v; want %v", step, got, want)
			}
		}
	}

	read("read whole", sampleFresh, map[string]bool{a: false, b: false})
	tccPermGuard.markDenied(filepath.Join(brain, b), fs.ErrPermission)
	read("b's folder denied", sampleKept, map[string]bool{a: false, b: true})
	tccPermGuard.reset()
	if err := os.RemoveAll(filepath.Join(brain, b)); err != nil {
		t.Fatal(err)
	}
	read("b gone, read whole", sampleFresh, map[string]bool{a: false})
	if err := os.RemoveAll(brain); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brain, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	read("its folder unread", sampleKept, map[string]bool{a: true})
	tccPermGuard.reset()
	if err := os.Remove(brain); err != nil {
		t.Fatal(err)
	}
	read("no CLI here", sampleFresh, map[string]bool{})

	if got := s.cursorRows(time.Time{}, -1); got == nil || len(got) != 0 {
		t.Fatalf("no Cursor here reads as none: %v", got)
	}
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".cursor", "chats"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := s.cursorRows(time.Time{}, -1); got != nil {
		t.Fatalf("a Cursor folder unread is no read: %v", got)
	}
}

// A Codex App index row that can't be read leaves the index unread, not read
// without it.
func TestCodexAppIndexRowUnreadIsNoRead(t *testing.T) {
	s, home := historyServer(t)
	db, err := sql.Open("sqlite", filepath.Join(home, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	row := func(id, cwd string) string {
		return fmt.Sprintf(`INSERT INTO threads VALUES('%s','','','hello',%s,'',%d,%d,%d,%d,'',0,'vscode')`,
			id, cwd, now.Unix(), now.UnixMilli(), now.Unix(), now.UnixMilli())
	}
	for _, q := range []string{
		`CREATE TABLE threads(id TEXT, name TEXT, title TEXT, first_user_message TEXT, cwd TEXT, rollout_path TEXT,
			created_at INTEGER, created_at_ms INTEGER, updated_at INTEGER, updated_at_ms INTEGER, originator TEXT, archived INTEGER, source TEXT)`,
		row("t1", "'/w'"),
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.codexAppThreads(time.Time{}, -1); len(got) != 1 {
		t.Fatalf("read whole: %v", got)
	}
	if _, err := db.Exec(`UPDATE threads SET first_user_message = NULL WHERE id = 't1'`); err != nil {
		t.Fatal(err)
	}
	if got := s.codexAppThreads(time.Time{}, -1); len(got) != 1 || got[0].title != "" {
		t.Fatalf("title NULL reads untitled: %v", got)
	}
	if _, err := db.Exec(row("t2", "NULL")); err != nil {
		t.Fatal(err)
	}
	if got := s.codexAppThreads(time.Time{}, -1); got != nil {
		t.Fatalf("a row unread: %v", got)
	}
}

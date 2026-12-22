package calico

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

// TestMachineIDNeverReissuedAcrossRemovalAndRestart: a machine id, once
// issued or held by stored data, is never given to another machine, also
// after the device is removed and the hub restarts.
func TestMachineIDNeverReissuedAcrossRemovalAndRestart(t *testing.T) {
	t.Parallel()
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// A hub from before issued ids were kept: one paired machine, and one
	// removed long ago that only a session and the ended history still name.
	exec(`INSERT INTO kv(k,v) VALUES('devices','[{"id":"studio","kind":"machine","name":"studio","hash":"studio-token-hash"}]')`)
	exec(`INSERT INTO sessions(id,kind,machine,native) VALUES('s1','codex','legacy-mac','n1')`)
	exec(`INSERT INTO kv(k,v) VALUES('ended_sessions','[{"id":"h1","kind":"codex","machine":"old-box","cwd":"/w"},"broken"]')`)
	// Machines only the kv maps still name: agent maps keyed by pane@machine,
	// computer aliases keyed by machine id (the value is a display name, not
	// an id). A damaged map must not stop the scan of the others.
	exec(`INSERT INTO kv(k,v) VALUES
		('agent_names','{"w1:p1@named-box":"builder","w2:p1":"local"}'),
		('agent_born','{"w1:p2@born-box":"2026-01-01T00:00:00Z"}'),
		('agent_runs','{"w1:p3@run-box":["codex","gpt-5"]}'),
		('agent_perms','{"w1:p4@perm-'),
		('machine_aliases','{"alias-box":"desk"}'),
		('settings','{"worker_machine":"cfg-box"}')`)
	pair := func(a *Auth, kind, name string) string {
		t.Helper()
		code, _ := a.newCode(kind)
		d, _, err := a.redeem(code, kind, name, "")
		if err != nil {
			t.Fatalf("redeem %s %q: %v", kind, name, err)
		}
		return d.ID
	}

	a := newAuth(db, "master")
	for _, c := range [][3]string{
		{"machine", "legacy-mac", "legacy-mac-2"},
		{"machine", "old-box", "old-box-2"},
		{"machine", "named-box", "named-box-2"},
		{"machine", "born-box", "born-box-2"},
		{"machine", "run-box", "run-box-2"},
		{"machine", "alias-box", "alias-box-2"},
		{"machine", "cfg-box", "cfg-box-2"}, // the default worker machine
		{"machine", "desk", "desk"},         // an alias name holds no id
		{"machine", "Laptop", "laptop"},     // first ids are unchanged
		{"browser", "iPhone", "iphone"},
	} {
		if got := pair(a, c[0], c[1]); got != c[2] {
			t.Fatalf("pair %s %q = %q, want %q", c[0], c[1], got, c[2])
		}
	}
	a.remove("studio")
	a.remove("laptop")
	a.save()
	if got := pair(a, "machine", "laptop"); got != "laptop-2" {
		t.Fatalf("same name after removal = %q, want laptop-2", got)
	}
	a.save()
	ids := kvRaw(t, db, "machine_ids")
	if !strings.Contains(ids, `"studio"`) || !strings.Contains(ids, `"laptop"`) || strings.Contains(ids, "studio-token-hash") || strings.Contains(ids, "iphone") ||
		strings.Contains(ids, "@") || strings.Contains(ids, "w2:p1") {
		t.Fatalf("machine_ids kv = %s, want machine ids only, no credentials or pane ids", ids)
	}

	// Restart after the old references are pruned: the stored ids alone keep
	// them retired.
	exec(`DELETE FROM sessions`)
	exec(`DELETE FROM kv WHERE k IN ('ended_sessions','agent_names','agent_born','agent_runs','agent_perms','machine_aliases','settings')`)
	b := newAuth(db, "master")
	for name, want := range map[string]string{
		"studio": "studio-2", "legacy-mac": "legacy-mac-3", "old-box": "old-box-3", "laptop": "laptop-3",
		"named-box": "named-box-3", "born-box": "born-box-3", "run-box": "run-box-3", "alias-box": "alias-box-3",
		"cfg-box": "cfg-box-3",
	} {
		if got := pair(b, "machine", name); got != want {
			t.Fatalf("after restart pair %q = %q, want %q", name, got, want)
		}
	}
}

// TestRemovedMachineTunnelClosesAndOldRefsNeverReachNewNode re-pairs a
// removed computer under the same name: its live tunnel closes, its token is
// refused, and its old pane and history references answer offline instead of
// reaching the new node.
func TestRemovedMachineTunnelClosesAndOldRefsNeverReachNewNode(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "ReissueHub")
	oldID, oldTok := pairTestMachine(t, hub, "studio")
	oldNode, _ := connectTestNode(t, hub, oldTok, testNodeAPI("old", nil))
	waitTestMachine(t, hub, oldID)
	if _, raw := hub.doOwner(http.MethodGet, "/api/models?machine="+oldID, nil); !strings.Contains(string(raw), `"node":"old"`) {
		t.Fatalf("old node not reachable before removal: %s", raw)
	}

	if resp, raw := hub.doOwner(http.MethodPost, "/api/devices/"+oldID+"/delete", map[string]any{}); resp.StatusCode != http.StatusOK {
		t.Fatalf("delete machine = %d: %s", resp.StatusCode, raw)
	}
	waitTestTunnelClosed(t, oldNode)
	if _, code := connectTestNode(t, hub, oldTok, testNodeAPI("old", nil)); code != http.StatusUnauthorized {
		t.Fatalf("removed machine reconnect = %d, want 401", code)
	}

	newID, newTok := pairTestMachine(t, hub, "studio")
	if newID != "studio-2" {
		t.Fatalf("re-paired machine id = %q, want studio-2 (never %q)", newID, oldID)
	}
	var mu sync.Mutex
	var hits []string
	connectTestNode(t, hub, newTok, testNodeAPI("new", func(p string) {
		mu.Lock()
		hits = append(hits, p)
		mu.Unlock()
	}))
	waitTestMachine(t, hub, newID)
	if m, _, _ := hub.srv.herdr.MachineInfo(newID); m.Name != oldID {
		t.Fatalf("new node name = %q, want %q like the real node reports", m.Name, oldID)
	}
	// The old id is never the new node's name: id resolution stays offline.
	if _, raw := hub.doOwner(http.MethodGet, "/api/dirs?machine="+oldID, nil); !strings.Contains(string(raw), `"machine":"`+oldID+`"`) || !strings.Contains(string(raw), `"offline":true`) {
		t.Fatalf("dirs by old id = %s, want offline %s", raw, oldID)
	}
	for _, path := range []string{
		"/api/panes/w1:p1@" + oldID + "/last",
		"/api/transcript?machine=" + oldID + "&kind=codex&session=s1",
		"/api/models?machine=" + oldID,
	} {
		resp, raw := hub.doOwner(http.MethodGet, path, nil)
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(raw), "machine_offline") {
			t.Fatalf("old ref %s = %d %s, want 503 machine_offline", path, resp.StatusCode, raw)
		}
	}
	if _, raw := hub.doOwner(http.MethodGet, "/api/models?machine="+newID, nil); !strings.Contains(string(raw), `"node":"new"`) {
		t.Fatalf("new node not reachable under its own id: %s", raw)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, p := range hits {
		if strings.HasPrefix(p, "/api/panes/") || p == "/api/transcript" || p == "/api/dirs" {
			t.Fatalf("old reference reached the new node: %s (all: %v)", p, hits)
		}
	}
}

// TestMachineRemovedWhileTunnelConnectsNeverAttaches: a tunnel that passed
// authentication just before its machine was removed must not attach after.
func TestMachineRemovedWhileTunnelConnectsNeverAttaches(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "ReattachHub")
	id, tok := pairTestMachine(t, hub, "racer")
	hub.srv.auths.tunnelMu.Lock()
	// The 101 answer comes after authentication, so the tunnel now waits to
	// attach while the machine is removed.
	sess, code := connectTestNode(t, hub, tok, testNodeAPI("racer", nil))
	if code != http.StatusSwitchingProtocols {
		hub.srv.auths.tunnelMu.Unlock()
		t.Fatalf("connect = %d, want 101", code)
	}
	hub.srv.auths.remove(id)
	hub.srv.auths.tunnelMu.Unlock()
	waitTestTunnelClosed(t, sess)
	if _, err := hub.srv.herdr.Client(id); err == nil {
		t.Fatal("removed machine's tunnel attached")
	}
	for _, m := range hub.srv.herdr.Machines() {
		if m.ID == id {
			t.Fatalf("removed machine still listed: %+v", m)
		}
	}
}

func pairTestMachine(t *testing.T, hub *testAPIHub, name string) (id, token string) {
	t.Helper()
	code, _ := hub.srv.auths.newCode("machine")
	resp, raw := hub.doOwner(http.MethodPost, "/api/pair", map[string]any{"code": code, "kind": "machine", "name": name})
	var pr struct{ ID, Token string }
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &pr) != nil || pr.Token == "" {
		t.Fatalf("pair machine %q = %d: %s", name, resp.StatusCode, raw)
	}
	return pr.ID, pr.Token
}

func testNodeAPI(label string, seen func(path string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			seen(r.URL.Path)
		}
		writeJSON(w, http.StatusOK, map[string]any{"node": label})
	})
}

// connectTestNode opens a node tunnel like `calico node` and serves api on
// its http streams. A refused upgrade returns a nil session and the status.
func connectTestNode(t *testing.T, hub *testAPIHub, token string, api http.Handler) (*yamux.Session, int) {
	t.Helper()
	conn, err := net.Dial("tcp", hub.http.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, hub.http.URL+"/api/node/connect", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "calico-node")
	if err := req.Write(conn); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		conn.Close()
		return nil, resp.StatusCode
	}
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	sess, err := yamux.Server(&bufConn{Conn: conn, r: br}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ln := &chanListener{ch: make(chan net.Conn), done: make(chan struct{}), addr: conn.LocalAddr()}
	hs := &http.Server{Handler: api}
	go hs.Serve(ln)
	t.Cleanup(func() { hs.Close(); sess.Close() })
	go func() {
		for {
			st, err := sess.Accept()
			if err != nil {
				ln.Close()
				return
			}
			go func() {
				if kind, err := readLine(st); err == nil && kind == "http" {
					select {
					case ln.ch <- st:
						return
					case <-ln.done:
					}
				}
				st.Close()
			}()
		}
	}()
	return sess, resp.StatusCode
}

func waitTestMachine(t *testing.T, hub *testAPIHub, id string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := hub.srv.herdr.Client(id); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("machine %s never attached", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitTestTunnelClosed(t *testing.T, sess *yamux.Session) {
	t.Helper()
	select {
	case <-sess.CloseChan():
	case <-time.After(3 * time.Second):
		t.Fatal("tunnel still open")
	}
}

package calico

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"
)

// An ACP or Pi session's id needn't be a UUID, nor herdr echo it: the pane's
// live bridge wrote it in its pane meta, which the titles read on its own
// machine marks, and that binds the pane's run in that terminal, for that kind,
// on that machine. A dead bridge's meta still shows, but binds nothing.
func TestBridgePaneMetaBindsItsSession(t *testing.T) {
	resetTitlesForTest(t)
	live, stale := "ses_live-01", "ses_stale-02"
	echoed := "/data/transcripts/pi/" + live + ".jsonl" // herdr's echo of the bridge's path names no UUID
	sp, h := newFakeHerdrSuper(t, func(method string, _ map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "agent.list":
			return map[string]any{"agents": []map[string]any{
				{"name": "pi-1", "pane_id": "w1:p1", "agent": "pi", "agent_status": "idle", "agent_session": map[string]any{"kind": "path", "value": echoed}},
				{"name": "pi-2", "pane_id": "w2:p1", "agent": "pi", "agent_status": "idle", "agent_session": nil},
			}}, nil, false
		case "pane.list":
			return map[string]any{"panes": []map[string]any{{"pane_id": "w1:p1", "terminal_id": "t1"}, {"pane_id": "w2:p1", "terminal_id": "t2"}}}, nil, false
		}
		return map[string]any{}, nil, false
	})
	s := sp.s
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	dir := s.bridgeTranscriptDir("pi")
	for _, m := range []acpPaneMeta{
		{PaneID: "w1:p1", SessionID: live, PID: os.Getpid()},
		{PaneID: "w2:p1", SessionID: stale, PID: gone.Process.Pid}, // its bridge died, its meta left behind
	} {
		if err := writeACPPaneMeta(dir, m); err != nil {
			t.Fatal(err)
		}
	}

	// What a node reports over /api/titles is what its Hub reads.
	raw, err := json.Marshal(s.localSessions(t.Context()))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]paneSession
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if ps := got["w1:p1"]; ps.Session != live || ps.Bridge == nil || *ps.Bridge != [2]string{"pi", "t1"} {
		t.Fatalf("live bridge's pane, want %s told for pi on t1: %s", live, raw)
	}
	if ps := got["w2:p1"]; ps.Session != stale || ps.Bridge != nil {
		t.Fatalf("dead bridge's pane, want %s shown but not told: %s", stale, raw)
	}

	noHerdr := func(context.Context) (net.Conn, error) { return nil, errors.New("no herdr in this test") }
	h.mu.Lock()
	h.remote["mac"] = &Machine{ID: "mac", Name: "mac", Online: true, conn: &herdrConn{dial: noHerdr}}
	h.mu.Unlock()
	mark := func(term, sess string) paneSession { return paneSession{Session: sess, Bridge: &[2]string{"pi", term}} }
	got["w3:p1"] = mark("t-before", "ses_old-03") // its pane id shows in another terminal now
	got["w4:p1"] = mark("t4", "ses_pi-04")        // its terminal runs claude now
	got["w6:p1"] = mark("t6", "ses_here-06")      // this machine's word, not mac's
	titles.Lock()
	titles.by[""] = &titleCache{at: time.Now().Add(time.Hour), ok: true, m: got}
	titles.by["mac"] = &titleCache{at: time.Now().Add(time.Hour), ok: true, m: map[string]paneSession{"w5:p1": mark("t5", "ses_mac-05")}}
	titles.Unlock()

	pi, claude := "pi", "claude"
	pane := func(id, term string, kind *string) Pane {
		return Pane{ID: id, WorkspaceID: "w", Agent: kind, AgentStatus: "idle", TerminalID: term}
	}
	told := &struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	}{"path", echoed}
	st := s.stateFromSnapshot(t.Context(), herdrSnapshot{at: time.Now(),
		panes: []Pane{pane("w1:p1", "t1", &pi), pane("w2:p1", "t2", &pi), pane("w3:p1", "t3", &pi), pane("w4:p1", "t4", &claude),
			pane("w5:p1@mac", "t5", &pi), pane("w6:p1@mac", "t6", &pi)},
		agents: []Agent{{PaneID: "w1:p1", Agent: &pi, AgentStatus: "idle", Session: told}},
	})
	sids := map[string]string{}
	for _, a := range st.Agents {
		sids[a.PaneID] = a.SID
	}
	if len(sids) != 6 {
		t.Fatalf("agents = %+v", st.Agents)
	}
	for pane, want := range map[string][2]string{"w1:p1": {live, ""}, "w5:p1@mac": {"ses_mac-05", "mac"}} {
		var native, machine string
		err := sp.db.QueryRow(`SELECT coalesce(native, ''), machine FROM sessions WHERE id = ?`, sids[pane]).Scan(&native, &machine)
		if err != nil || native != want[0] || machine != want[1] {
			t.Fatalf("%s bound to %q: %q on %q (%v), want %q on %q", pane, sids[pane], native, machine, err, want[0], want[1])
		}
	}
	for _, pane := range []string{"w2:p1", "w3:p1", "w4:p1", "w6:p1@mac"} {
		if sids[pane] != "" {
			t.Fatalf("%s bound to %s with no word of its own live bridge", pane, sids[pane])
		}
	}
}

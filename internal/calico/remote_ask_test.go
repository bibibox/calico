package calico

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A remote pane's dialog: the Hub's /ask names the showing its to-do queue
// has, the node tells only the menu (what its /chat card carries), and the
// card's answer and the queue's go to the pane once between them.
func TestRemoteAskHubShowing(t *testing.T) {
	const machine = "remote"
	menu := "Choose a format\n› 1. Compact\n  2. Detailed\nEnter to confirm · Esc to cancel"
	remote, _, mock, _ := newBlockedActivityTestEnv(t, []blockedActivityMockPane{{name: "asker", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "blocked", screen: menu, revision: 1}}, time.Now())
	node := &Server{node: true, herdr: remote.herdr, home: remote.home}
	ns := httptest.NewServer(node.NodeRoutes())
	defer ns.Close()
	hub := newTestAPIHub(t, "hub")
	hub.srv.herdr.attach(&Machine{ID: machine, Name: machine, Online: true, client: projectDirTestClient(ns), conn: remote.herdr.local.conn})
	pane := join("w1:p1", machine)
	st := PaneState{Agents: []AgentView{{PaneID: pane, Name: "asker", Machine: machine, Status: "blocked", Kind: "claude", IsAgent: true}}}
	hub.srv.withTodo(t.Context(), &st, nil)
	if len(st.Todo) != 1 || st.Todo[0].Ask == nil || st.Todo[0].Ask.Interaction == nil {
		t.Fatalf("todo = %+v", st.Todo)
	}
	queued := st.Todo[0].Ask

	type ask struct{ Approval Approval }
	var viaHub, viaNode ask
	if resp, raw := hub.doOwner("GET", "/api/panes/"+pane+"/ask", nil); resp.StatusCode != 200 || json.Unmarshal(raw, &viaHub) != nil || viaHub.Approval.Interaction == nil || viaHub.Approval.Interaction.ID != queued.Interaction.ID {
		t.Fatalf("hub /ask = %d %s, want the queue's showing %s", resp.StatusCode, raw, queued.Interaction.ID)
	}
	resp, err := http.Get(ns.URL + "/api/panes/w1:p1/ask")
	if err != nil || json.NewDecoder(resp.Body).Decode(&viaNode) != nil || viaNode.Approval.Interaction != nil || viaNode.Approval.ID != queued.ID {
		t.Fatalf("node /ask = %+v, %v: want the menu alone", viaNode, err)
	}
	resp.Body.Close()

	answer := func(interaction string) int {
		resp, _ := hub.doOwner("POST", "/api/super/ask/answer", map[string]any{"pane": pane, "id": queued.ID, "interaction": interaction, "choice": 1})
		return resp.StatusCode
	}
	if card, todo := answer(""), answer(queued.Interaction.ID); card != 200 || todo != 409 {
		t.Fatalf("card answer = %d, queue answer = %d, want 200 then 409", card, todo)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.sent) != 2 { // the cursor, then Enter
		t.Fatalf("writes = %v, want one answer", mock.sent)
	}
}

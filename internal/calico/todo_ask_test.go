package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestDoneAgyFileAccessShowsPendingAsk(t *testing.T) {
	t.Parallel()
	const menu = `File access
Read: /tmp/example.md
Reason: outside workspace

Allow access to this file?
> 1. Yes, allow access
  2. Yes, and always allow non-workspace access
  3. No, deny access

  ↑/↓ Navigate
esc to cancel    auto · Orchestrator · Gemini Neon · high · ⚑ 1 needs you`
	srv, _, _ := newStartupTrustWatchdogEnv(t, &stwMockHerdr{panes: []stwMockPane{
		{name: "agy", paneID: "w1:p1", wsID: "w1", kind: "agy", status: "done", screen: menu},
	}}, nil)
	st := srv.state(t.Context())
	srv.withTodo(t.Context(), &st, nil)
	if len(st.Agents) != 1 || st.Agents[0].DisplayStatus != "blocked" {
		t.Fatalf("expected a blocked session, got %+v", st.Agents)
	}
	if len(st.Todo) != 1 || st.Todo[0].Ask == nil || len(st.Todo[0].Ask.Choices) != 3 {
		t.Fatalf("expected a three-choice file access dialog, got %+v", st.Todo)
	}
}

// The Hub builds the main chat's to-do queue and turns a dialog answer into
// keys only while the dialog on screen is still the one the human saw.
func TestStateTodoQueueAndAskAnswer(t *testing.T) {
	t.Parallel()
	const menu = "Choose a format\n› 1. Compact\n  2. Detailed\nEnter to confirm · Esc to cancel"
	srv, _, mock, _ := newBlockedActivityTestEnv(t, []blockedActivityMockPane{
		{name: "asker", paneID: "w1:p1", kind: "claude", status: "blocked", screen: menu},
		{name: "menu-gone", paneID: "w2:p1", kind: "claude", status: "blocked", screen: "plain output"},
		{name: "unreadable", paneID: "w3:p1", kind: "claude", status: "blocked", readErr: errors.New("boom")},
		{name: "helped", paneID: "w6:p1", kind: "claude", status: "blocked", screen: menu},
	}, time.Now())
	t1, t2 := time.Unix(100, 0), time.Unix(200, 0)
	st := PaneState{Agents: []AgentView{
		{PaneID: "w1:p1", Name: "asker", Status: "blocked", CreatedAt: &t1},
		{PaneID: "w2:p1", Name: "menu-gone", Status: "blocked", CreatedAt: &t2},
		{PaneID: "w3:p1", Name: "unreadable", Status: "blocked", CreatedAt: &t2},
		{PaneID: "w4:p1", Name: "silenced", Status: "blocked", AskSilenced: true},
		{PaneID: "w5:p1", Name: "busy", Status: "working"},
		{PaneID: "w6:p1", Name: "helped", Status: "blocked", CreatedAt: &t2, BlockedKind: blockedKindRouter},
	}}
	srv.withTodo(context.Background(), &st, []PendingItem{{ID: "e1", Kind: "opt"}})
	var ids []string
	for _, it := range st.Todo {
		ids = append(ids, it.ID)
	}
	// Newest dialog first; an unreadable one stays listed, a closed menu does not. What the assistant may answer goes last.
	if want := []string{"ask:w3:p1", "ask:w1:p1", "e1", "ask:w6:p1"}; !slices.Equal(ids, want) || st.TodoCount != len(want) {
		t.Fatalf("todo = %v (count %d), want %v", ids, st.TodoCount, want)
	}
	ask := st.Todo[1].Ask
	if st.Todo[0].Ask != nil || ask == nil || ask.ID == "" || len(ask.Choices) != 2 {
		t.Fatalf("asks = %+v / %+v", st.Todo[0].Ask, ask)
	}

	answer := func(body map[string]any) int {
		b, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		srv.superAskAnswer(rec, httptest.NewRequest(http.MethodPost, "/api/super/ask/answer", bytes.NewReader(b)))
		return rec.Code
	}
	sent := func() []map[string]any {
		mock.mu.Lock()
		defer mock.mu.Unlock()
		return slices.Clone(mock.sent)
	}
	for _, tc := range []struct {
		body map[string]any
		code int
	}{
		{map[string]any{"pane": "w1:p1", "id": "stale", "choice": 1}, http.StatusConflict},
		{map[string]any{"pane": "w2:p1", "id": ask.ID, "key": "esc"}, http.StatusConflict},
		{map[string]any{"pane": "w1:p1", "id": ask.ID, "key": "tab"}, http.StatusBadRequest},
		{map[string]any{"pane": "w1:p1", "id": ask.ID, "choice": 2}, http.StatusBadRequest},
	} {
		if code := answer(tc.body); code != tc.code {
			t.Fatalf("answer %v = %d, want %d", tc.body, code, tc.code)
		}
	}
	if got := sent(); len(got) != 0 {
		t.Fatalf("a refused answer sent %v", got)
	}
	if code := answer(map[string]any{"pane": "w1:p1", "id": ask.ID, "choice": 1}); code != http.StatusOK {
		t.Fatalf("answer = %d", code)
	}
	got := sent()
	if len(got) != 2 || got[0]["pane_id"] != "w1:p1" || got[1]["pane_id"] != "w1:p1" {
		t.Fatalf("sent = %v", got)
	}
	first, _ := got[0]["keys"].([]any)
	last, _ := got[1]["keys"].([]any)
	keys, _ := json.Marshal(slices.Concat(first, last))
	if want, _ := json.Marshal(ask.Choices[1].Keys); len(ask.Choices[1].Keys) == 0 || string(keys) != string(want) {
		t.Fatalf("sent keys %s, want the Hub's keys for choice 2 %s", keys, want)
	}
}

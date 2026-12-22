package calico

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestThreeRunningWorkersConsistencyAcrossSuperAndState verifies that when
// three managed workers are concurrently running (including a freshly spawned
// worker whose pane has not yet surfaced an agent kind and a retrying worker),
// /api/super and /api/state emit all three with matching statuses and unique
// pane IDs so the sidebar count and rendered list stay 100% consistent.
func TestThreeRunningWorkersConsistencyAcrossSuperAndState(t *testing.T) {
	t.Parallel()

	s, sp := newWorkerGCTestEnv(t, &gcMockNode{
		panes: []gcMockPane{
			{name: "alpha-job", paneID: "ws1:p1", wsID: "ws1", kind: "claude", status: workerStatusWorking, sess: "sess-1"},
			{name: "beta-job", paneID: "ws2:p1", wsID: "ws2", kind: "codex", status: workerStatusWorking, sess: "sess-2"},
			// Freshly spawned worker whose pane is still booting as a shell (Agent == nil):
			{name: "gamma-job", paneID: "ws3:p1", wsID: "ws3", kind: "", status: "shell", sess: "sess-3"},
		},
	}, nil)

	now := time.Now().UTC()
	sp.mu.Lock()
	for _, w := range []*Worker{
		{Name: "alpha-job", Label: "Alpha Benchmark", Kind: "claude", PaneID: "ws1:p1", WorkspaceID: "ws1", Session: "sess-1", CreatedAt: now.Add(-18 * time.Minute), Status: workerStatusWorking},
		{Name: "beta-job", Label: "Beta Pipeline", Kind: "codex", PaneID: "ws2:p1", WorkspaceID: "ws2", Session: "sess-2", CreatedAt: now.Add(-42 * time.Minute), Status: workerStatusWorking},
		{Name: "gamma-job", Label: "Gamma Verify", Kind: "claude", PaneID: "ws3:p1", WorkspaceID: "ws3", Session: "sess-3", CreatedAt: now.Add(-2 * time.Minute), Status: workerStatusStarting},
	} {
		sp.installWorkerGenerationLocked(w)
	}
	sp.mu.Unlock()

	superRec := httptest.NewRecorder()
	s.superSnapshot(superRec, httptest.NewRequest(http.MethodGet, "/api/super", nil))
	if superRec.Code != http.StatusOK {
		t.Fatalf("/api/super status = %d, want 200", superRec.Code)
	}
	var sv superView
	if err := json.Unmarshal(superRec.Body.Bytes(), &sv); err != nil {
		t.Fatalf("unmarshal /api/super: %v", err)
	}

	stateRec := httptest.NewRecorder()
	s.getState(stateRec, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	if stateRec.Code != http.StatusOK {
		t.Fatalf("/api/state status = %d, want 200", stateRec.Code)
	}
	var ps PaneState
	if err := json.Unmarshal(stateRec.Body.Bytes(), &ps); err != nil {
		t.Fatalf("unmarshal /api/state: %v", err)
	}

	isRunning := func(st string) bool {
		switch st {
		case workerStatusWorking, workerStatusStarting, workerStatusWaiting, workerStatusRetrying:
			return true
		default:
			return false
		}
	}

	superRunning := map[string]string{}
	for _, w := range sv.Workers {
		if !w.Ended && isRunning(w.Status) {
			superRunning[w.PaneID] = w.Status
		}
	}
	stateRunning := map[string]AgentView{}
	for _, a := range ps.Agents {
		if a.Name == routerName {
			continue
		}
		if _, dup := stateRunning[a.PaneID]; dup {
			t.Fatalf("duplicate pane_id %q in /api/state agents", a.PaneID)
		}
		if isRunning(a.Status) {
			stateRunning[a.PaneID] = a
		}
	}

	if len(superRunning) != 3 {
		t.Fatalf("/api/super running workers = %d (%+v), want 3", len(superRunning), superRunning)
	}
	if len(stateRunning) != 3 {
		t.Fatalf("/api/state running agents = %d (%+v), want 3 (shells=%+v)", len(stateRunning), stateRunning, ps.Shells)
	}
	for paneID, wantSt := range superRunning {
		got, ok := stateRunning[paneID]
		if !ok {
			t.Fatalf("running worker pane %q present in /api/super but missing from /api/state", paneID)
		}
		if got.Status != wantSt {
			t.Fatalf("pane %q status mismatch: /api/super=%q /api/state=%q", paneID, wantSt, got.Status)
		}
	}
}

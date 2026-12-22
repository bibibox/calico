package calico

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newCommandWorkerEnv: worker wk on pane w1:p1, a personal pane w2:p1.
func newCommandWorkerEnv(t *testing.T) (*Server, *Super) {
	t.Helper()
	srv, sp := newWorkerGCTestEnv(t, &gcMockNode{panes: []gcMockPane{
		{name: "wk", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "idle", cwd: "/tmp/a"},
		{paneID: "w2:p1", wsID: "w2", kind: "claude", status: "idle", cwd: "/tmp/b"},
	}}, nil)
	setStopDrainTimingsForTest(t, sp, stopDrainTimings{})
	sp.mu.Lock()
	sp.st.Settings.Paused = true
	sp.installWorkerGenerationLocked(&Worker{Name: "wk", Kind: "claude", Cwd: "/tmp/a", Thread: mainThread, PaneID: "w1:p1",
		WorkspaceID: "w1", CreatedBy: routerName, CreatedAt: time.Now().Add(-time.Minute), Status: workerStatusIdle})
	sp.mu.Unlock()
	return srv, sp
}

// commandRun is the worker_id and worker_run a page holds for name's run.
func commandRun(sp *Super, name string) (id, run string) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	w := sp.st.Workers[name]
	return w.ID, sp.workerRunLocked(w)
}

func TestWorkerRunOnViewCopiesOnly(t *testing.T) {
	t.Parallel()
	srv, sp := newCommandWorkerEnv(t)
	_, run := commandRun(sp, "wk")
	if v := srv.superStateWithLive(map[string]liveAgent{}); len(v.Workers) != 1 || v.Workers[0].WorkerRun != run {
		t.Fatalf("/api/super workers = %+v, want worker_run %q", v.Workers, run)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/super/worker/wk", nil)
	req.SetPathValue("name", "wk")
	srv.superWorker(rec, req)
	var got struct {
		Worker map[string]any `json:"worker"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Worker["worker_run"] != run {
		t.Fatalf("/api/super/worker/wk = %s, want worker_run %q", rec.Body, run)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st.Workers["wk"].WorkerRun != "" {
		t.Fatal("worker_run was kept on the worker")
	}
}

func TestCheckCommandWorkerNamesTheRun(t *testing.T) {
	t.Parallel()
	srv, sp := newCommandWorkerEnv(t)
	id, run := commandRun(sp, "wk")
	worker := commandTarget{PaneID: "w1:p1", WorkspaceID: "w1", WorkerID: id, WorkerRun: run}
	for _, c := range []struct {
		name, action string
		t            commandTarget
		ok           bool
	}{
		{"its run", "prompt", worker, true},
		{"no run on a worker's pane", "keys", commandTarget{PaneID: "w1:p1", WorkspaceID: "w1"}, false},
		{"another run", "prompt", commandTarget{PaneID: "w1:p1", WorkspaceID: "w1", WorkerID: id, WorkerRun: run + "0"}, false},
		{"close, a worker's stop", "close", worker, false},
		{"a personal pane", "close", commandTarget{PaneID: "w2:p1", WorkspaceID: "w2"}, true},
		{"a run on a personal pane", "text", commandTarget{PaneID: "w2:p1", WorkspaceID: "w2", WorkerID: id, WorkerRun: run}, false},
	} {
		current, ok := srv.checkCommandWorker(c.t, c.action)
		if ok != c.ok || (current != nil) != ok || ok && !current() {
			t.Errorf("%s: ok=%v current=%v, want ok=%v", c.name, ok, current != nil, c.ok)
		}
	}

	current, ok := srv.checkCommandWorker(worker, "prompt")
	if !ok {
		t.Fatal("its run refused")
	}
	sp.mu.Lock()
	w := sp.st.Workers["wk"]
	sp.bindWorkerLocked(w, "w3:p1", "", "")
	sp.bindWorkerLocked(w, "w1:p1", "", "")
	sp.mu.Unlock()
	if current() {
		t.Fatal("a command checked before the run was rebound to its pane still holds")
	}
	if _, ok := srv.checkCommandWorker(worker, "prompt"); ok {
		t.Fatal("the run from before the rebind was taken")
	}

	worker.WorkerID, worker.WorkerRun = commandRun(sp, "wk")
	if current, ok = srv.checkCommandWorker(worker, "keys"); !ok {
		t.Fatal("the rebound run refused")
	}
	sp.mu.Lock()
	sp.installWorkerGenerationLocked(&Worker{Name: "wk", Kind: "claude", Cwd: "/tmp/a", Thread: mainThread, PaneID: "w1:p1",
		WorkspaceID: "w1", CreatedBy: routerName, CreatedAt: time.Now(), Status: workerStatusIdle})
	sp.mu.Unlock()
	if current() {
		t.Fatal("a command for a run its name's next run replaced still holds")
	}
	if _, ok := srv.checkCommandWorker(worker, "keys"); ok {
		t.Fatal("the replaced run was taken")
	}
}

func TestStopCommandStopsOnlyTheNamedRun(t *testing.T) {
	t.Parallel()
	srv, sp := newCommandWorkerEnv(t)
	sp.mu.Lock()
	sp.installWorkerGenerationLocked(&Worker{Name: "fresh", Kind: "claude", Cwd: "/tmp/c", Thread: mainThread,
		CreatedBy: routerName, CreatedAt: time.Now(), Status: workerStatusStarting})
	sp.mu.Unlock()
	stop := func(tgt commandTarget) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.stopCommand(rec, httptest.NewRequest(http.MethodPost, "/api/session/stop", nil), tgt)
		return rec
	}
	stopped := func(name string) bool {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return sp.st.Workers[name].Stopped
	}
	id, run := commandRun(sp, "wk")
	for name, tgt := range map[string]commandTarget{
		"another run":     {WorkerID: id, WorkerRun: run + "0", PaneID: "w1:p1", WorkspaceID: "w1"},
		"its name":        {WorkerID: "wk", WorkerRun: run, PaneID: "w1:p1", WorkspaceID: "w1"},
		"another machine": {WorkerID: id, WorkerRun: run, Machine: "mac", PaneID: "w1:p1", WorkspaceID: "w1"},
		"another pane":    {WorkerID: id, WorkerRun: run, PaneID: "w2:p1", WorkspaceID: "w2"},
	} {
		if rec := stop(tgt); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "target_changed") || stopped("wk") {
			t.Fatalf("%s: %d %s, stopped %v", name, rec.Code, rec.Body, stopped("wk"))
		}
	}
	its := commandTarget{WorkerID: id, WorkerRun: run, PaneID: "w1:p1", WorkspaceID: "w1"}
	if rec := stop(its); rec.Code != http.StatusOK || !stopped("wk") {
		t.Fatalf("its run: %d %s", rec.Code, rec.Body)
	}
	if rec := stop(its); rec.Code != http.StatusConflict {
		t.Fatalf("a stopped run's stop again: %d %s", rec.Code, rec.Body)
	}
	id, run = commandRun(sp, "fresh")
	if rec := stop(commandTarget{WorkerID: id, WorkerRun: run}); rec.Code != http.StatusOK || !stopped("fresh") {
		t.Fatalf("a run with no pane yet: %d %s", rec.Code, rec.Body)
	}
}

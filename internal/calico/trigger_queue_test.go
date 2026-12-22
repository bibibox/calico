package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestWorkerQueueTimeouts(t *testing.T) {
	t.Setenv("CALICO_QUEUE_TIMEOUT_SEC", "")
	sp, _, call := newPendingTestEnv(t)
	sp.routerWakeCh = make(chan struct{}, 1)
	t.Cleanup(sp.stopRouterDebounceTimer)
	now := time.Now()
	sp.nowFn = func() time.Time { return now }
	worker := sp.Ingest("router", mainThread, routerName, "work", "", "worker", "")
	human := sp.Ingest("chat", mainThread, "human", "new", "", routerName, "")
	sp.Ingest("chat", "other", "human", "other thread", "", routerName, "")
	var logs lockedLogBuffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logs)
	now = now.Add(45*time.Second - time.Millisecond)
	sp.tickWorkers(context.Background(), false)
	if len(sp.st.Triggers) != 3 || len(sp.queueTimedOut) != 0 {
		t.Fatal("early timeout")
	}
	now = now.Add(time.Millisecond)
	result := call(http.MethodGet, "/api/super/triggers?queued=1", nil)
	var view struct {
		Triggers []*Trigger         `json:"triggers"`
		Timeouts queueTimeoutCounts `json:"queue_timeouts"`
	}
	if err := json.Unmarshal(result.Body.Bytes(), &view); err != nil || result.Code != http.StatusOK ||
		view.Timeouts.Worker["worker"] != 1 || view.Timeouts.MainChat != 1 || len(view.Triggers) != 3 {
		t.Fatalf("queue view: %d %s (%v)", result.Code, result.Body, err)
	}
	if len(sp.queueTimedOut) != 0 || strings.Contains(logs.String(), "queue timeout:") {
		t.Fatal("early scan or passive GET logged a timeout")
	}
	sp.tickWorkers(t.Context(), false)
	sp.tickWorkers(t.Context(), false)
	for _, tr := range []*Trigger{worker, human} {
		want := fmt.Sprintf("queue timeout: target=%q trigger=%q waited_sec=45", tr.Targets[0], tr.ID)
		if strings.Count(logs.String(), want) != 1 {
			t.Fatalf("expected one %q in %q", want, logs.String())
		}
	}
	if len(sp.st.Triggers) != 3 || sp.routerDebounceTimer != nil || len(sp.routerWakeCh) != 0 ||
		worker.Status != "queued" || human.Status != "queued" {
		t.Fatal("timeout injected a trigger, woke the router or consumed work")
	}
	t.Setenv("CALICO_QUEUE_TIMEOUT_SEC", " 12\t")
	if got := queueTimeoutThreshold(); got != 12*time.Second {
		t.Fatalf("override threshold = %v", got)
	}
	for _, invalid := range []string{"0", "-1", "oops", "9223372036854775807"} {
		t.Setenv("CALICO_QUEUE_TIMEOUT_SEC", invalid)
		if got := queueTimeoutThreshold(); got != 45*time.Second {
			t.Errorf("threshold for %q = %v", invalid, got)
		}
	}
}

func TestWorkerQueueTimeoutReopen(t *testing.T) {
	t.Setenv("CALICO_QUEUE_TIMEOUT_SEC", "45")
	sp, db, _ := newPendingTestEnv(t)
	work := sp.Ingest("router", mainThread, routerName, "work", "", "worker", "")
	work.At = sp.now().Add(-time.Minute)
	for i := 0; i < 2; i++ {
		sp.routerWakeCh = make(chan struct{}, 1)
		t.Cleanup(sp.stopRouterDebounceTimer)
		sp.tickWorkers(t.Context(), false)
		sp.tickWorkers(t.Context(), false)
		if sp.routerDebounceTimer != nil || len(sp.routerWakeCh) != 0 || len(sp.st.Triggers) != 1 ||
			len(sp.queueTimedOut) != 1 || !sp.queueTimedOut[queueTarget{sp.st.Triggers[0], "worker"}] {
			t.Fatalf("pass %d: expected a passive timeout for the original trigger only", i)
		}
		if err := sp.flushErr(); err != nil {
			t.Fatal(err)
		}
		st, err := loadState(db, sp.dir)
		if err != nil || len(st.Triggers) != 1 || st.Triggers[0].ID != work.ID || st.Triggers[0].Status != "queued" {
			t.Fatalf("pass %d: unexpected persisted queue, err=%v", i, err)
		}
		sp = &Super{db: db, dir: sp.dir, st: st}
	}
}

func TestWorkerQueueTimeoutFilters(t *testing.T) {
	t.Setenv("CALICO_QUEUE_TIMEOUT_SEC", "1")
	sp, _, call := newPendingTestEnv(t)
	now := sp.now()
	sp.nowFn = func() time.Time { return now }
	for _, worker := range []*Worker{
		{Name: "stopped", Stopped: true}, {Name: "ended", Ended: true},
		{Name: "stopping"}, {Name: "quarantined"},
		{Name: "restorable", Ended: true, Status: workerStatusGone, PaneID: "w:p"},
	} {
		sp.installWorkerGenerationLocked(worker)
		sp.Ingest("router", mainThread, routerName, "work", "", worker.Name, "")
	}
	stopping := sp.workerRefLocked(sp.st.Workers["stopping"])
	sp.workerStops = map[string]*workerStop{stopping.name: {ref: stopping}}
	sp.workerRecoveryBlocked = true
	sp.quarantinedWorkers = map[string]*Worker{"quarantined": sp.st.Workers["quarantined"]}
	human := sp.Ingest("chat", mainThread, "human", "new", "", routerName, "")
	now = now.Add(time.Second)

	sp.st.Settings.Paused = true
	sp.scanQueueTimeouts()
	if len(sp.queueTimedOut) != 0 || len(sp.st.Triggers) != 6 {
		t.Fatalf("paused scan counted/queued a timeout: %+v", sp.queueTimedOut)
	}
	if resp := call(http.MethodGet, "/api/super/triggers?queued=1", nil); !strings.Contains(resp.Body.String(), `"worker":{}`) {
		t.Fatalf("empty queue timeouts = %d %s", resp.Code, resp.Body)
	}
	sp.st.Settings.Paused = false
	sp.routerDelivering = map[string]bool{human.ID: true}
	sp.scanQueueTimeouts()
	if len(sp.queueTimedOut) != 1 || !sp.queueTimedOut[queueTarget{sp.st.Triggers[4], "restorable"}] {
		t.Fatalf("filtered queue timeouts = %+v", sp.queueTimedOut)
	}
	delete(sp.routerDelivering, human.ID)
	sp.scanQueueTimeouts()
	if len(sp.queueTimedOut) != 2 || !sp.queueTimedOut[queueTarget{human, routerName}] {
		t.Fatal("released main chat not counted")
	}
}

func TestWorkerQueueTimeoutExpires(t *testing.T) {
	t.Setenv("CALICO_QUEUE_TIMEOUT_SEC", "1")
	sp, _, call := newPendingTestEnv(t)
	now := sp.now()
	sp.nowFn = func() time.Time { return now }
	sp.st.Workers["worker"] = &Worker{Name: "worker", Status: workerStatusIdle}
	cancelled := sp.Ingest("router", mainThread, routerName, "cancel", "", "worker", "")
	delivered := sp.Ingest("router", mainThread, routerName, "deliver", "", "worker", "")
	now = now.Add(time.Second)
	sp.scanQueueTimeouts()
	if len(sp.queueTimedOut) != 2 || len(sp.st.Triggers) != 2 {
		t.Fatalf("timeout setup: dedup=%d triggers=%d", len(sp.queueTimedOut), len(sp.st.Triggers))
	}
	rec := call("POST", "/api/super/queue/cancel", map[string]string{"id": cancelled.ID})
	if rec.Code != http.StatusOK || cancelled.Status != "ignored" || len(sp.queueTimedOut) != 1 {
		t.Fatalf("cancel = %d, status=%s dedup=%d", rec.Code, cancelled.Status, len(sp.queueTimedOut))
	}
	removeTriggerTarget(delivered, "worker")
	if rec := call("GET", "/api/super/triggers?queued=1", nil); !strings.Contains(rec.Body.String(), `"worker":{}`) {
		t.Errorf("delivered work still counted before scan: %s", rec.Body)
	}
	plan := tickPlan{}
	sp.routeQueuedTriggersLocked(&plan)
	sp.scanQueueTimeouts()
	if len(plan.deliveries[routerName]) != 0 || len(sp.queueTimedOut) != 0 {
		t.Fatal("delivered work left a router prompt or a stale timeout")
	}
}

func TestWorkerQueueSendBusyPolicies(t *testing.T) {
	sp, _, call := newPendingTestEnv(t)
	now := sp.now()
	sp.nowFn = func() time.Time { return now }
	w := &Worker{Name: "worker", Status: workerStatusWorking}
	sp.st.Workers[w.Name] = w
	sp.workerTurnAt = map[string]time.Time{w.Name: now.Add(-19 * time.Second)}
	for _, tc := range []struct {
		policy, status string
		queued, code   int
		warn           bool
	}{
		{"invalid", "", 0, http.StatusBadRequest, false},
		{"fail", workerStatusWorking, 0, http.StatusConflict, false},
		{"", workerStatusWorking, 1, http.StatusAccepted, true},
		{"queue", workerStatusWorking, 2, http.StatusAccepted, false},
		{"idle-fail", workerStatusIdle, 2, http.StatusConflict, false},
		{"idle-warn", workerStatusIdle, 3, http.StatusAccepted, true},
	} {
		policy := tc.policy
		if policy == "idle-fail" {
			w.Status, policy = workerStatusIdle, "fail"
		} else if policy == "idle-warn" {
			policy = ""
		}
		resp := call(http.MethodPost, "/api/super/send", map[string]string{"to": w.Name, "text": "follow-up", "if_busy": policy})
		if resp.Code != tc.code || len(sp.st.Triggers) != tc.queued {
			t.Fatalf("%s: response %d %s, queue %d", tc.policy, resp.Code, resp.Body, len(sp.st.Triggers))
		}
		if tc.status == "" {
			continue
		}
		var result struct {
			Status  string `json:"worker_status"`
			Busy    bool   `json:"busy"`
			BusySec int    `json:"busy_for_sec"`
			Queued  int    `json:"queued"`
			Warning string `json:"busy_warning"`
			Error   string `json:"error"`
		}
		wantSeconds := 0
		if tc.status == workerStatusWorking {
			wantSeconds = 19
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil ||
			result.Status != tc.status || !result.Busy || result.BusySec != wantSeconds ||
			result.Queued != tc.queued || (result.Warning != "") != tc.warn {
			t.Fatalf("%s: bad gate metadata: %+v (%v)", tc.policy, result, err)
		}
		if strings.HasPrefix(tc.policy, "idle-") && !strings.Contains(result.Warning+result.Error, "2 queued") {
			t.Fatalf("%s: missing existing queue count: %s", tc.policy, resp.Body)
		}
	}
}

func TestWorkerQueueSendUsesLiveBusyStatus(t *testing.T) {
	mock := &stwMockHerdr{panes: []stwMockPane{{name: "worker", paneID: "w:p", status: workerStatusWorking}}}
	server, sp, _ := newStartupTrustWatchdogEnv(t, mock, nil)
	w := &Worker{Name: "worker", PaneID: "w:p", Status: workerStatusIdle}
	sp.installWorkerGenerationLocked(w)
	sp.workerTurnAt = map[string]time.Time{w.Name: sp.now().Add(-time.Hour)}
	send := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/super/send",
			strings.NewReader(`{"to":"worker","text":"work","if_busy":"fail"}`))
		resp := httptest.NewRecorder()
		server.superSend(resp, req)
		return resp
	}
	if resp := send(); resp.Code != http.StatusConflict || !strings.Contains(resp.Body.String(), `"worker_status":"working"`) ||
		!strings.Contains(resp.Body.String(), `"busy_for_sec":0`) {
		t.Fatalf("stale idle state allowed a send: %d %s", resp.Code, resp.Body)
	}
	mock.mu.Lock()
	mock.panes[0].status = workerStatusIdle
	mock.mu.Unlock()
	if resp := send(); resp.Code != http.StatusAccepted || len(sp.st.Triggers) != 1 {
		t.Fatalf("live idle worker rejected the send: %d %s", resp.Code, resp.Body)
	}
}

func TestWorkerQueueSendProbeOutcome(t *testing.T) {
	for _, tc := range []struct {
		name, kind, initial, want string
		settles                   bool
		code                      int
	}{
		{"stale probe", "codex", workerStatusWorking, workerStatusIdle, true, http.StatusAccepted},
		{"shell without agent", "shell", workerStatusIdle, workerStatusIdle, false, http.StatusAccepted},
		{"probe error", "codex", workerStatusIdle, workerStatusUnknown, false, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := &stwMockHerdr{}
			server, sp, _ := newStartupTrustWatchdogEnv(t, mock, nil)
			worker := &Worker{Name: "worker", Kind: tc.kind, PaneID: "w:p", Status: tc.initial}
			sp.installWorkerGenerationLocked(worker)
			if tc.settles {
				mock.panes = []stwMockPane{{name: worker.Name, paneID: worker.PaneID, status: workerStatusWorking}}
				conn := server.herdr.local.conn
				dial := conn.dial
				conn.dial = func(ctx context.Context) (net.Conn, error) {
					sp.mu.Lock()
					worker.Status = workerStatusIdle
					sp.mu.Unlock()
					return dial(ctx)
				}
			}
			req := httptest.NewRequest(http.MethodPost, "/api/super/send",
				strings.NewReader(`{"to":"worker","text":"work","if_busy":"fail"}`))
			rec := httptest.NewRecorder()
			server.superSend(rec, req)
			if rec.Code != tc.code || !strings.Contains(rec.Body.String(), `"worker_status":"`+tc.want+`"`) {
				t.Fatalf("send = %d %s, want %d %s", rec.Code, rec.Body, tc.code, tc.want)
			}
		})
	}
}

func TestWorkerQueueSendHibernating(t *testing.T) {
	for _, tc := range []struct {
		policy              string
		before, code, after int
		warn                bool
	}{
		{"fail", 0, 202, 1, false},
		{"warn", 0, 202, 1, false},
		{"queue", 0, 202, 1, false},
		{"fail", 1, 409, 1, false},
		{"warn", 1, 202, 2, true},
		{"queue", 1, 202, 2, false},
	} {
		t.Run(fmt.Sprintf("%s/queued=%d", tc.policy, tc.before), func(t *testing.T) {
			sp, _, call := newPendingTestEnv(t)
			w := &Worker{Name: "worker", Status: workerStatusIdle, Hibernating: true}
			sp.installWorkerGenerationLocked(w)
			if tc.before > 0 {
				sp.Ingest("router", mainThread, routerName, "first", "", w.Name, "")
			}
			resp := call("POST", "/api/super/send", map[string]string{"to": w.Name, "text": "work", "if_busy": tc.policy})
			var got struct {
				Status  string `json:"worker_status"`
				Busy    *bool  `json:"busy"`
				Seconds int    `json:"busy_for_sec"`
				Queued  int    `json:"queued"`
				Warning string `json:"busy_warning"`
				Error   string `json:"error"`
			}
			if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil || resp.Code != tc.code ||
				got.Status != "hibernating" || got.Busy == nil || *got.Busy != (tc.before > 0) || got.Seconds != 0 ||
				got.Queued != tc.after || len(sp.st.Triggers) != tc.after ||
				(got.Warning != "") != tc.warn || (got.Error != "") != (tc.code == 409) {
				t.Fatalf("send = %d %s, queue length = %d (%v)", resp.Code, resp.Body, len(sp.st.Triggers), err)
			}
			if (tc.warn || tc.code == 409) && !strings.Contains(got.Warning+got.Error, "1 queued") {
				t.Fatalf("missing prior queue depth: %s", resp.Body)
			}
			if tc.code == 202 && sp.gc.activity[w.Name].IsZero() {
				t.Fatal("accepted send did not record worker activity")
			}
		})
	}
}

func TestWorkerQueueSendBusyDuration(t *testing.T) {
	for _, tc := range []struct {
		status string
		want   int
	}{
		{workerStatusWorking, 19}, {workerStatusStarting, 11}, {workerStatusBlocked, 7},
		{workerStatusUnknown, 0}, {workerStatusError, 0}, {workerStatusWaiting, 0},
		{workerStatusIdle, 0},
	} {
		t.Run(tc.status, func(t *testing.T) {
			sp, _, call := newPendingTestEnv(t)
			now := sp.now()
			sp.nowFn = func() time.Time { return now }
			worker := &Worker{Name: "worker", Status: tc.status, CreatedAt: now.Add(-11 * time.Second)}
			sp.st.Workers[worker.Name] = worker
			sp.workerTurnAt = map[string]time.Time{worker.Name: now.Add(-19 * time.Second)}
			if tc.status == workerStatusBlocked {
				sp.workerPromptAt = sp.workerTurnAt
				sp.workerBlockedAt = map[string]time.Time{worker.Name: now.Add(-7 * time.Second)}
			}
			if tc.status == workerStatusIdle {
				trigger := sp.Ingest("router", mainThread, routerName, "in flight", "", worker.Name, "")
				sp.workerQueueDelivering = map[queueTarget]int{{trigger, worker.Name}: 1}
			}
			resp := call(http.MethodPost, "/api/super/send", map[string]string{"to": worker.Name, "text": "work", "if_busy": "fail"})
			var result struct {
				Seconds int `json:"busy_for_sec"`
			}
			if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil || resp.Code != http.StatusConflict || result.Seconds != tc.want {
				t.Fatalf("send = %d %s (%v), want 409 with busy_for_sec=%d", resp.Code, resp.Body, err, tc.want)
			}
		})
	}
}

func TestWorkerQueueCancelDuringDelivery(t *testing.T) {
	s, sp, herdr := newWorkerErrTestEnv(t, []workerErrMockPane{{name: "worker", paneID: "w:p"}})
	w := &Worker{Name: "worker", PaneID: "w:p", Status: workerStatusIdle}
	sp.installWorkerGenerationLocked(w)
	first := sp.Ingest("router", mainThread, routerName, "first", "", w.Name, "")
	second := sp.Ingest("router", mainThread, routerName, "second", "", w.Name, "")
	human := sp.Ingest("chat", mainThread, "human", "new", "", routerName, "")
	cancel := func(id string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/super/queue/cancel", strings.NewReader(`{"id":"`+id+`"}`))
		rec := httptest.NewRecorder()
		s.superQueueCancel(rec, req)
		return rec.Code
	}
	var inFlightCode int
	herdr.onPrompt = func(string, string) { inFlightCode = cancel(first.ID) }
	if code := cancel("#" + second.ID); code != http.StatusOK {
		t.Fatalf("cancel queued message = %d", code)
	}
	// A delivery selected just before cancellation must skip the canceled item.
	sp.deliver(t.Context(), w.Name, []*Trigger{second})
	if herdr.promptCount() != 0 || len(sp.workerQueueDelivering) != 0 {
		t.Fatal("canceled work was sent or reserved")
	}
	if code := cancel(human.ID); code != http.StatusConflict {
		t.Fatalf("cancel human message = %d", code)
	}
	sp.deliver(context.Background(), w.Name, []*Trigger{first, second})
	if inFlightCode != http.StatusConflict || first.Status != "delivered" || second.Status != "ignored" ||
		human.Status != "queued" || w.Ended || w.Stopped || herdr.promptCount() != 1 {
		t.Fatalf("in-flight=%d, first=%s, second=%s, human=%s, stopped=%v, prompts=%d",
			inFlightCode, first.Status, second.Status, human.Status, w.Stopped, herdr.promptCount())
	}
}

func TestWorkerQueueSendFailCLIExit(t *testing.T) {
	const childEnv = "CALICO_TEST_QUEUE_SEND_CHILD"
	if os.Getenv(childEnv) == "1" {
		runCLI("send", []string{"worker", "follow-up", "--if-busy", "fail"})
		return
	}
	sp, _, call := newPendingTestEnv(t)
	sp.st.Workers["worker"] = &Worker{Name: "worker", Status: workerStatusIdle}
	if resp := call(http.MethodPost, "/api/super/send", map[string]string{"to": "worker", "text": "first", "if_busy": "fail"}); resp.Code != http.StatusAccepted {
		t.Fatalf("first send = %d %s", resp.Code, resp.Body)
	}
	mux := http.NewServeMux()
	sp.s.superRoutes(mux)
	hub := httptest.NewServer(mux)
	defer hub.Close()
	home := t.TempDir()
	writeTestHubTarget(t, home, hub.URL, sp.s.token)
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(testBin, "-test.run=^TestWorkerQueueSendFailCLIExit$")
	child.Env = append(os.Environ(), childEnv+"=1", "CALICO_HOME="+home, "HERDR_PANE_ID=")
	var stdout, stderr bytes.Buffer
	child.Stdout, child.Stderr = &stdout, &stderr
	err = child.Run()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 1 || stdout.Len() != 0 ||
		!strings.Contains(stderr.String(), "1 queued") || !strings.Contains(stderr.String(), "message not queued") {
		t.Fatalf("send exit = %v, stdout=%q stderr=%q", err, &stdout, &stderr)
	}
}

func TestWorkerQueueParseSendBusyPolicy(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"worker", "work"}, "warn"},
		{[]string{"worker", "--if-busy", "fail", "work"}, "fail"},
		{[]string{"--if-busy=queue", "worker", "work"}, "queue"},
		{[]string{"--if-busy=no", "worker", "work"}, ""},
	} {
		body, err := parseSend(tc.args, nil, true)
		if (tc.want == "") != (err != nil) || (err == nil && (body["if_busy"] != tc.want || body["text"] != "work")) {
			t.Fatalf("%v: body=%v, error=%v", tc.args, body, err)
		}
	}
}

func TestQueueRoutingDiscardsTerminalWorkerTargets(t *testing.T) {
	sp, _, call := newPendingTestEnv(t)
	now := sp.now()
	sp.st.Workers["stopped"] = &Worker{Name: "stopped", Status: workerStatusGone, Ended: true, Stopped: true}
	sp.st.Workers["failed"] = &Worker{Name: "failed", Status: workerStatusFailed, Ended: true}
	sp.st.Workers["ended-error"] = &Worker{Name: "ended-error", Status: workerStatusError, Ended: true}
	sp.st.Workers["retryable-error"] = &Worker{Name: "retryable-error", Status: workerStatusError}
	sp.st.Workers["starting"] = &Worker{Name: "starting", Status: workerStatusStarting}
	sp.st.Threads["events"] = &Thread{ID: "events", Subscribers: []string{"stopped", "failed", "starting"}}

	for _, source := range []string{"router", "system", "chat", "worker", "webhook:example", "peer:example"} {
		sp.Ingest(source, mainThread, "", "follow-up", "", "stopped", "")
	}
	timers := []*Timer{
		addDueTimerForTest(sp, "m1", "every 1h", "stopped", "check", now),
		addDueTimerForTest(sp, "m2", "every 1h", "failed", "check", now),
	}
	sp.mu.Lock()
	sp.fireDueTimersLocked(now)
	terminal := slices.Clone(sp.st.Triggers)
	fanout := sp.ingestLocked("webhook:example", "events", "service", "update", "", "", "")
	fanout.Targets = []string{"stopped", routerName, "ended-error", "starting"}
	subscribed := sp.ingestLocked("webhook:example", "events", "service", "new update", "", "", "")
	retryable := sp.ingestLocked("router", mainThread, routerName, "retry", "", "retryable-error", "")
	chat := sp.ingestLocked("chat", "events", "human", "message", "", "", "")
	worker := sp.ingestLocked("worker", "events", "starting", "report", "", "", "")
	plan := tickPlan{}
	sp.routeQueuedTriggersLocked(&plan)
	sp.mu.Unlock()

	for _, tr := range terminal {
		if tr.Status != "ignored" || len(tr.Targets) != 0 {
			t.Errorf("%s trigger %s = %s %v, want ignored", tr.Source, tr.ID, tr.Status, tr.Targets)
		}
	}
	for i, want := range []string{timerRunStatusSkipped, timerRunStatusFailed} {
		if run := timers[i].Runs[0]; run.Status != want || run.EndedAt == nil {
			t.Errorf("run = %+v, want %s with an end time", run, want)
		}
	}
	if !slices.Equal(fanout.Targets, []string{routerName, "starting"}) ||
		!slices.Equal(plan.deliveries["starting"], []*Trigger{fanout, subscribed}) ||
		!slices.Equal(plan.deliveries[routerName], []*Trigger{fanout, chat, worker}) ||
		!slices.Equal(plan.deliveries["retryable-error"], []*Trigger{retryable}) {
		t.Fatalf("routing = %+v, fanout targets = %v", plan.deliveries, fanout.Targets)
	}
	if resp := call(http.MethodPost, "/api/super/send", map[string]string{"to": "stopped", "text": "follow-up"}); resp.Code != http.StatusNotFound {
		t.Fatalf("send to stopped worker = %d, want 404", resp.Code)
	}
}

func TestQueueRoutingPreservesUncommittedStop(t *testing.T) {
	sp, db, _ := newPendingTestEnv(t)
	now := sp.now()
	w := &Worker{Name: "worker", Status: workerStatusIdle}
	sp.st.Workers[w.Name] = w
	tr := sp.Ingest("router", mainThread, routerName, "follow-up", "", w.Name, "")

	sp.mu.Lock()
	stop := sp.beginWorkerStopLocked(w, now)
	plan := tickPlan{}
	sp.routeQueuedTriggersLocked(&plan)
	sp.mu.Unlock()
	if stop == nil || len(plan.deliveries) != 0 || tr.Status != "queued" {
		t.Fatalf("pending stop routed or discarded its trigger: %+v %+v", plan.deliveries, tr)
	}
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	saved, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Workers[w.Name].Stopped || saved.trigger(tr.ID).Status != "queued" {
		t.Fatal("an interrupted stop must restore the worker and its queued trigger")
	}

	sp.mu.Lock()
	rolledBack := sp.rollbackWorkerStopLocked(w, stop, "", "", nil, now)
	sp.finishWorkerStopAttemptLocked(stop, http.StatusBadGateway, nil)
	sp.routeQueuedTriggersLocked(&plan)
	sp.mu.Unlock()
	if !rolledBack || !slices.Equal(plan.deliveries[w.Name], []*Trigger{tr}) {
		t.Fatalf("trigger did not survive stop rollback: %+v", plan.deliveries)
	}
}

func TestQueueRoutingDiscardsStoppedTargetsBeforeNameReuse(t *testing.T) {
	sp, _, _ := newPendingTestEnv(t)
	name := "worker"
	sp.st.Workers[name] = &Worker{Name: name, Status: workerStatusGone, Ended: true, Stopped: true}
	old := sp.Ingest("router", mainThread, routerName, "old follow-up", "", name, "")
	quarantined := sp.Ingest("router", mainThread, routerName, "historical follow-up", "", name, "")

	sp.mu.Lock()
	sp.workerRecoveryBlocked = true
	sp.quarantinedTriggers = map[string]bool{quarantined.ID: true}
	sp.installWorkerGenerationLocked(&Worker{Name: name, Status: workerStatusStarting})
	fresh := sp.ingestLocked("router", mainThread, routerName, "new follow-up", "", name, "")
	plan := tickPlan{}
	sp.routeQueuedTriggersLocked(&plan)
	sp.mu.Unlock()
	if old.Status != "ignored" || quarantined.Status != "queued" ||
		!slices.Equal(plan.deliveries[name], []*Trigger{fresh}) {
		t.Fatalf("old trigger = %+v, quarantined = %+v, replacement delivery plan = %+v", old, quarantined, plan.deliveries)
	}
}

func TestQueueRoutingWaitsForWorkerReconciliation(t *testing.T) {
	const name = "worker"
	for _, tc := range []struct {
		name      string
		worker    *Worker
		livePane  string
		unnamed   bool
		wantTo    string
		delivered bool
	}{
		{name: "starting", worker: &Worker{Status: workerStatusStarting}, wantTo: name},
		{name: "hibernation in progress", worker: &Worker{Status: workerStatusIdle, Hibernating: true}, wantTo: name},
		{name: "worker machine offline", worker: &Worker{Status: workerStatusGone, Ended: true, Machine: "remote", PaneID: "w1:p1@remote"}, wantTo: name},
		{name: "gone with restored pane", worker: &Worker{Status: workerStatusGone, Ended: true, PaneID: "w1:p1"}, livePane: "w1:p1", delivered: true},
		{name: "gone with restored unnamed pane", worker: &Worker{Status: workerStatusGone, Ended: true, PaneID: "w1:p1"}, livePane: "w1:p1", unnamed: true, delivered: true},
		{name: "gone with unrelated pane", worker: &Worker{Status: workerStatusGone, Ended: true, PaneID: "w1:p1"}, livePane: "w2:p1", wantTo: routerName},
		{name: "gone and still missing", worker: &Worker{Status: workerStatusGone, Ended: true, PaneID: "w1:p1"}, wantTo: routerName},
		{name: "hibernation complete", worker: &Worker{Status: workerStatusDone, Ended: true, Session: "session"}, livePane: "w2:p1"},
		{name: "untracked live agent", livePane: "w1:p1", delivered: true},
		{name: "unknown target", wantTo: routerName},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := &stabilityMockHerdr{screens: map[string]string{tc.livePane: "❯ "}}
			if tc.livePane != "" {
				liveName := name
				if tc.unnamed {
					liveName = ""
				}
				mock.agents = []map[string]any{{
					"name": liveName, "pane_id": tc.livePane, "workspace_id": tc.livePane[:2],
					"agent": "claude", "agent_status": "idle", "interactive_ready": true,
				}}
			}
			_, sp := newStabilitySuperEnv(t, mock)
			sp.st.Settings.AskPermissions = true
			// Pin time so the startup watchdog does not interfere with a launch in progress.
			now := time.Now()
			sp.nowFn = func() time.Time { return now }
			if w := tc.worker; w != nil {
				w.Name, w.Kind, w.CreatedAt = name, "codex", now
				sp.st.Workers[name] = w
			}
			tr := sp.Ingest("router", mainThread, routerName, "follow-up", "", name, "")
			if tc.worker != nil && tc.worker.Hibernating {
				sp.mu.Lock()
				plan := tickPlan{}
				sp.routeQueuedTriggersLocked(&plan)
				sp.mu.Unlock()
				if len(plan.deliveries) != 0 {
					t.Fatalf("planned deliveries during hibernation: %+v", plan.deliveries)
				}
				// A tick may already have selected a delivery before the close began.
				ref := sp.testWorkerObservation(tc.worker).workerRef
				sp.rerouteToRouter(name, []*Trigger{tr}, ref)
				if !slices.Equal(tr.Targets, []string{name}) {
					t.Fatalf("hibernation in progress rerouted %+v", tr)
				}
				return
			}

			sp.tickWorkers(t.Context(), false)
			if tc.delivered {
				if tr.Status != "delivered" || len(mock.prompts[tc.livePane]) != 1 {
					t.Fatalf("trigger = %+v, prompts = %v", tr, mock.prompts)
				}
			} else if tc.wantTo == "" {
				if tr.Status != "ignored" || len(tr.Targets) != 0 || len(mock.prompts) != 0 {
					t.Fatalf("trigger = %+v, prompts = %v, want ignored", tr, mock.prompts)
				}
			} else if tr.Status != "queued" || !slices.Equal(tr.Targets, []string{tc.wantTo}) || len(mock.prompts) != 0 {
				t.Fatalf("trigger = %+v, prompts = %v, want queued for %q", tr, mock.prompts, tc.wantTo)
			}
		})
	}
}

func TestQueueRoutingWaitsForRunningWorkerMissThreshold(t *testing.T) {
	mock := &stabilityMockHerdr{}
	_, sp := newStabilitySuperEnv(t, mock)
	now := time.Now()
	sp.nowFn = func() time.Time { return now }
	w := &Worker{Name: "worker", Status: workerStatusIdle, PaneID: "w1:p1", CreatedAt: now.Add(-time.Hour)}
	sp.st.Workers[w.Name] = w
	tr := sp.Ingest("router", mainThread, routerName, "follow-up", "", w.Name, "")
	for i := 1; i < workerMissThreshold; i++ {
		sp.tickWorkers(t.Context(), false)
		if w.Ended || !slices.Equal(tr.Targets, []string{w.Name}) {
			t.Fatalf("missing observation %d: worker = %+v, targets = %v", i, w, tr.Targets)
		}
	}
	sp.tickWorkers(t.Context(), false)
	if !w.Ended || !slices.Equal(tr.Targets, []string{routerName}) {
		t.Fatalf("after %d misses: worker = %+v, targets = %v", workerMissThreshold, w, tr.Targets)
	}
}

func TestQueueCLIInputAndRecovery(t *testing.T) {
	for _, tc := range []struct{ input, out, warnings string }{
		{"plain text", "plain text", ""},
		{`{"warning":"legacy","value":1}`, "{\"value\":1}\n", "warning: legacy\n"},
		{`{"busy_warning":"busy","queued":2}`, "{\"queued\":2}\n", "warning: busy\n"},
		{`{"busy_warning":"busy","warning":"legacy"}`, "{}\n", "warning: legacy\nwarning: busy\n"},
	} {
		var out, errOut bytes.Buffer
		writeResult(&out, &errOut, []byte(tc.input))
		if out.String() != tc.out || errOut.String() != tc.warnings {
			t.Fatalf("%s: stdout=%q stderr=%q", tc.input, out.String(), errOut.String())
		}
	}
	for _, args := range [][]string{nil, {"rm"}, {"cancel"}, {"list", "t1"}, {"list", "--bad"}} {
		if cliQueue(args) == nil {
			t.Errorf("accepted %q", args)
		}
	}
	for _, args := range [][]string{{"--help"}, {"list", "-h"}, {"cancel", "-h"}, {"cancel", "--help"}} {
		if err := cliQueue(args); err != nil {
			t.Fatal(err)
		}
	}
	if err := cliSend([]string{"--help"}); err != nil {
		t.Fatal(err)
	}
	if cliSend(nil) == nil {
		t.Fatal("missing destination accepted")
	}
	if body, err := parseSend([]string{"w", "-", "--if-busy", "queue"}, strings.NewReader("from stdin"), false); err != nil || body["text"] != "from stdin" || body["if_busy"] != "queue" {
		t.Fatalf("stdin send: %v %v", body, err)
	}
	if _, err := parseSend([]string{"w", "-"}, iotest.ErrReader(io.ErrUnexpectedEOF), false); err != io.ErrUnexpectedEOF {
		t.Fatalf("stdin: %v", err)
	}
	if _, err := parseSend([]string{"w", " "}, nil, true); err == nil {
		t.Fatal("empty send accepted")
	}
	if _, err := parseSend([]string{"w", "[Pal mail: Alex] check"}, nil, true); err == nil {
		t.Fatal("channel tag accepted")
	}
	home := t.TempDir()
	t.Setenv("CALICO_HOME", home)
	if cliQueue([]string{"list"}) == nil {
		t.Fatal("missing target accepted")
	}
	sp, _, _ := newPendingTestEnv(t)
	sp.st.Workers["w"] = &Worker{Name: "w", Status: workerStatusWorking}
	mux := http.NewServeMux()
	sp.s.superRoutes(mux)
	hub := httptest.NewServer(mux)
	defer hub.Close()
	writeTestHubTarget(t, home, hub.URL, sp.s.token)
	if err := cliSend([]string{"w", "follow-up"}); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	id := sp.st.Triggers[0].ID
	sp.mu.Unlock()
	if err := cliQueue([]string{"list", "--before", id}); err != nil {
		t.Fatal(err)
	}
	if err := cliQueue([]string{"cancel", id}); err != nil {
		t.Fatal(err)
	}
	if cliQueue([]string{"cancel", id}) == nil {
		t.Fatal("canceled the same item twice")
	}
}

func TestQueuePageAndVisibility(t *testing.T) {
	sp, _, call := newPendingTestEnv(t)
	sp.routerDebounceDisabled = true
	for i := 0; i < 243; i++ {
		sp.Ingest("router", mainThread, routerName, "work", "", "worker", "")
	}
	hidden := sp.st.Triggers[0]
	sp.workerRecoveryBlocked = true
	sp.quarantinedTriggers = map[string]bool{hidden.ID: true}
	sp.st.Triggers[1].Status = "delivered"
	const path = "/api/super/triggers"
	if rec := call("GET", path+"?queued=1&before=invalid", nil); rec.Code != 400 {
		t.Fatal(rec.Code)
	}
	var seen []string
	cursor := ""
	for page := 0; page < 2; page++ {
		rec := call("GET", path+"?queued=1&before="+cursor, nil)
		var view struct {
			Triggers []*Trigger
			Before   string `json:"next_before"`
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &view) != nil || strings.Contains(rec.Body.String(), `"threads":`) || strings.Contains(rec.Body.String(), `"peer_names":`) {
			t.Fatalf("invalid page %d", page)
		}
		for _, tr := range view.Triggers {
			if tr.ID != sp.st.Triggers[242-len(seen)].ID || tr.Status != "queued" {
				t.Fatalf("unexpected trigger: %s", tr.ID)
			}
			seen = append(seen, tr.ID)
		}
		cursor = view.Before
		if page == 0 && (len(seen) != 240 || cursor != seen[239]) {
			t.Fatalf("first page len=%d cursor=%q", len(seen), cursor)
		}
	}
	if len(seen) != 241 || cursor != "" {
		t.Fatalf("got %d, cursor=%q", len(seen), cursor)
	}
	rec := call("GET", path, nil)
	if !strings.Contains(rec.Body.String(), `"threads":`) || strings.Contains(rec.Body.String(), `"queue_timeouts":`) {
		t.Fatal("ordinary feed changed")
	}
	for _, tc := range []struct {
		body any
		code int
	}{{nil, 400}, {map[string]string{"id": " # "}, 400}, {map[string]string{"id": hidden.ID}, 404}, {map[string]string{"id": "t9999"}, 404}} {
		if r := call("POST", "/api/super/queue/cancel", tc.body); r.Code != tc.code {
			t.Fatalf("cancel %v: %d", tc.body, r.Code)
		}
	}
}

func TestQueueConcurrentSendAndCancel(t *testing.T) {
	sp, _, call := newPendingTestEnv(t)
	sp.st.Workers["w"] = &Worker{Name: "w", Status: workerStatusIdle}
	for _, tc := range []struct {
		path    string
		body    any
		success int
	}{
		{"/api/super/send", map[string]string{"to": "w", "text": "work", "if_busy": "fail"}, 202},
		{"/api/super/queue/cancel", nil, 200},
	} {
		if tc.body == nil {
			tc.body = map[string]string{"id": sp.st.Triggers[0].ID}
		}
		results := make(chan int, 8)
		for range cap(results) {
			go func() { results <- call("POST", tc.path, tc.body).Code }()
		}
		counts := map[int]int{}
		for range cap(results) {
			counts[<-results]++
		}
		if counts[tc.success] != 1 || counts[409] != 7 || len(sp.st.Triggers) != 1 {
			t.Fatalf("%s: %v", tc.path, counts)
		}
	}
}

func TestQueueProbeBindingChange(t *testing.T) {
	for _, change := range []string{"replaced", "wrong name", "launch pending"} {
		t.Run(change, func(t *testing.T) {
			pane := stwMockPane{name: "w", paneID: "w:p", status: workerStatusIdle, launchPending: change == "launch pending"}
			if change == "wrong name" {
				pane.name = "other"
			}
			server, sp, _ := newStartupTrustWatchdogEnv(t, &stwMockHerdr{panes: []stwMockPane{pane}}, nil)
			sp.installWorkerGenerationLocked(&Worker{Name: "w", PaneID: "w:p", Status: workerStatusIdle})
			if change == "replaced" {
				conn := server.herdr.local.conn
				dial := conn.dial
				conn.dial = func(ctx context.Context) (net.Conn, error) {
					sp.mu.Lock()
					sp.installWorkerGenerationLocked(&Worker{Name: "w", PaneID: "w:p", Status: workerStatusIdle})
					sp.mu.Unlock()
					return dial(ctx)
				}
			}
			req := httptest.NewRequest("POST", "/api/super/send", strings.NewReader(`{"to":"w","text":"work","if_busy":"fail"}`))
			rec := httptest.NewRecorder()
			server.superSend(rec, req)
			if rec.Code != 409 || len(sp.st.Triggers) != 0 {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestQueueStopAndInvalidSend(t *testing.T) {
	sp, _, call := newPendingTestEnv(t)
	const path = "/api/super/send"
	for _, body := range []any{nil, map[string]string{"text": " "}, map[string]string{"text": "[Peer mail: Alex] check"}} {
		if r := call("POST", path, body); r.Code != 400 {
			t.Fatal(r.Code)
		}
	}
	body := map[string]string{"to": "w", "text": "work", "if_busy": "queue"}
	if r := call("POST", path, body); r.Code != 404 {
		t.Fatal(r.Code)
	}
	w := &Worker{Name: "w", Status: workerStatusIdle}
	sp.installWorkerGenerationLocked(w)
	sp.workerStops = map[string]*workerStop{"w": {ref: sp.workerRefLocked(w)}}
	if r := call("POST", path, body); r.Code != 409 || len(sp.st.Triggers) != 0 {
		t.Fatal(r.Code)
	}
}

func TestQueueTimeoutBoundaries(t *testing.T) {
	sp, _, _ := newPendingTestEnv(t)
	sp.routerDebounceDisabled = true
	t.Setenv("CALICO_QUEUE_TIMEOUT_SEC", "1")
	human := sp.Ingest("chat", mainThread, "human", "message", "", routerName, "e10")
	human.At = sp.now().Add(-time.Minute)
	sp.chatDeleteHold = map[string]time.Time{"e10": sp.now().Add(time.Minute)}
	var plan tickPlan
	sp.routeQueuedTriggersLocked(&plan)
	if len(plan.deliveries[routerName]) != 0 || human.Status != "queued" {
		t.Fatal("held chat must remain queued without a router delivery")
	}
	work := sp.Ingest("router", mainThread, routerName, "work", "", "w", "")
	work.At = sp.now().Add(-time.Hour)
	sp.workerQueueDelivering = map[queueTarget]int{{work, "w"}: 1}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	sp.tickWorkers(ctx, false)
	sp.scanQueueTimeouts()
	if len(sp.queueTimedOut) != 0 {
		t.Fatal("held or in-flight item counted")
	}
	delete(sp.chatDeleteHold, human.Ref)
	sp.scanQueueTimeouts()
	if len(sp.queueTimedOut) != 1 || !sp.queueTimedOut[queueTarget{human, routerName}] {
		t.Fatal("released main chat not counted")
	}
}

func TestQueueFanoutExpiresPerWorker(t *testing.T) {
	sp, _, call := newPendingTestEnv(t)
	sp.routerDebounceDisabled = true
	t.Setenv("CALICO_QUEUE_TIMEOUT_SEC", "1")
	item := sp.Ingest("router", mainThread, routerName, "work", "", "first", "")
	item.Targets = append(item.Targets, "second")
	item.At = sp.now().Add(-time.Minute)
	sp.workerQueueDelivering = map[queueTarget]int{{item, "first"}: 1}
	sp.scanQueueTimeouts()
	if len(sp.queueTimedOut) != 1 || !sp.queueTimedOut[queueTarget{item, "second"}] {
		t.Fatal("one in-flight delivery masked the other overdue target")
	}
	sp.st.Workers["second"] = &Worker{Name: "second", Status: workerStatusIdle}
	if status, queued, _ := sp.workerSendBusySnapshotLocked(sp.st.Workers["second"], liveAgent{}, false, sp.now()); status != workerStatusIdle || queued != 1 {
		t.Fatalf("in-flight state leaked across targets: status=%s queued=%d", status, queued)
	}
	if r := call("POST", "/api/super/queue/cancel", map[string]string{"id": item.ID}); r.Code != 409 || len(item.Targets) != 2 {
		t.Fatal("cancel affected an in-flight fanout")
	}
	delete(sp.workerQueueDelivering, queueTarget{item, "first"})
	sp.scanQueueTimeouts()
	if len(sp.queueTimedOut) != 2 {
		t.Fatal("fanout did not count both targets")
	}
	removeTriggerTarget(item, "first")
	rec := call("GET", "/api/super/triggers?queued=1", nil)
	var page struct {
		Triggers []*Trigger
		Timeouts queueTimeoutCounts `json:"queue_timeouts"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Triggers) != 1 ||
		!slices.Equal(page.Triggers[0].Targets, []string{"second"}) || len(page.Timeouts.Worker) != 1 || page.Timeouts.Worker["second"] != 1 {
		t.Fatal(rec.Body)
	}
	sp.scanQueueTimeouts()
	if len(sp.queueTimedOut) != 1 || !sp.queueTimedOut[queueTarget{item, "second"}] {
		t.Fatal("stale target survived partial delivery")
	}
}

func TestQueueSession(t *testing.T) {
	sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
		agent := map[string]any{"agent_status": "idle"}
		if params["target"] == "w:p" {
			agent["pane_id"] = "w:p"
			agent["agent_session"] = map[string]string{"kind": "id", "value": "other"}
		}
		return map[string]any{"agent": agent}, nil, false
	})
	w := &Worker{Name: "w", Status: workerStatusIdle, PaneID: "w:p", Session: "current"}
	sp.installWorkerGenerationLocked(w)
	for _, tc := range []struct {
		pane, policy, want string
		code               int
	}{
		{"w:p", "warn", "binding changed", 409},
		{"w:q", "fail", workerStatusUnknown, 409},
		{"w:q", "warn", "busy_warning", 202},
	} {
		w.PaneID = tc.pane
		req := httptest.NewRequest("POST", "/api/super/send", strings.NewReader(`{"to":"w","text":"work","if_busy":"`+tc.policy+`"}`))
		rec := httptest.NewRecorder()
		sp.s.superSend(rec, req)
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("%+v: %d %s", tc, rec.Code, rec.Body)
		}
	}
}

func TestWorkerQueueStopOverlapsDispatch(t *testing.T) {
	_, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{{name: "w", paneID: "w:p"}})
	w := &Worker{Name: "w", PaneID: "w:p", Status: workerStatusIdle}
	sp.installWorkerGenerationLocked(w)
	tick := sp.Ingest("timer", mainThread, "m1", "check", "", w.Name, "m1")
	ref := sp.workerRefLocked(w)
	other := sp.Ingest("router", mainThread, routerName, "other", "", "other", "")
	old := sp.Ingest("router", mainThread, routerName, "old", "", w.Name, "")
	old.Meta = map[string]string{triggerMetaKind: workerTriggerBrief, triggerMetaWorkerID: "previous"}
	batch := []*Trigger{tick, other, old}
	for len(batch) <= maxDeliverBatchSize {
		batch = append(batch, tick)
	}
	sp.workerBaseline = map[string]workerTurnBaseline{w.Name: {lastTurnID: "prior", lastAssistantAt: 1, lastActivityAt: 2, msgCount: 3, rawAssistantCount: 4}}
	mock.onPrompt = func(string, string) {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		sp.beginWorkerStopLocked(w, sp.now())
	}
	for range 2 {
		sp.deliverToSnapshot(t.Context(), w.Name, batch, nil, false, ref)
	}
	if mock.promptCount() != 1 || tick.Status != "delivered" || old.Status != "queued" || other.Status != "queued" || len(sp.workerQueueDelivering) != 0 {
		t.Fatalf("dispatch overlapped stop: prompts=%d timer=%s old=%s other=%s", mock.promptCount(), tick.Status, old.Status, other.Status)
	}
}

package calico

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHubUpdateWithLiveRouter(t *testing.T) {
	for _, tc := range []struct{ source, status string }{
		{"manual", "working"}, {"manual", "blocked"},
		{"auto", "working"}, {"auto", "blocked"},
	} {
		t.Run(tc.source+"/"+tc.status, func(t *testing.T) {
			saveUpdateHooks(t)
			srv, sp, mock, _ := newRouterAckTestEnv(t, "claude", tc.status, "", false)
			sp.st.Settings.AutoUpdate = newBool(true)
			_, exe, _, release := newTestReleaseFixture(t, "v0.4.3", "v0.4.4", nil, nil)
			version, releaseRepoURL = "v0.4.3", release.URL
			executablePath = func() (string, error) { return exe, nil }
			restarted := make(chan string, 1)
			execUpdated = func(path string) { restarted <- path }
			t.Cleanup(sp.pendingUpdWG.Wait)
			t.Cleanup(func() { sp.cancelPendingUpdate(false, false) })
			var herdrCalls atomic.Int32
			dial := srv.herdr.local.conn.dial
			srv.herdr.local.conn.dial = func(ctx context.Context) (net.Conn, error) {
				herdrCalls.Add(1)
				return dial(ctx)
			}
			if tc.status == "working" {
				sp.routerAskedAt = time.Now()
			}
			// A stale Dream marker from a prior process is startup recovery work.
			sp.setActiveDream(time.Now().Add(-time.Hour), "nightly")
			sp.activeDreamPending = true
			if tc.source == "auto" {
				if !srv.maybeAutoUpdate(context.Background(), "v0.4.4") {
					t.Fatal("auto-update did not start")
				}
			} else {
				rec := httptest.NewRecorder()
				srv.selfUpdate(rec, httptest.NewRequest(http.MethodPost, "/api/update", nil))
				if rec.Code != http.StatusOK || sp.pendingUpdateView() != nil {
					t.Fatalf("update with %s router = %d %s", tc.status, rec.Code, rec.Body)
				}
			}
			awaitHubRestart(t, restarted, exe)
			if herdrCalls.Load() != 0 {
				t.Fatal("cutover made an RPC to herdr")
			}
			mock.mu.Lock()
			defer mock.mu.Unlock()
			if mock.pane.status != tc.status || len(mock.prompts) != 0 {
				t.Fatalf("upgrade touched the running Router: status=%s prompts=%d", mock.pane.status, len(mock.prompts))
			}
		})
	}
}

func awaitHubRestart(t *testing.T, restarted <-chan string, exe string) {
	t.Helper()
	select {
	case path := <-restarted:
		if path != exe {
			t.Fatalf("exec path = %q, want %q", path, exe)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Hub cutover did not run")
	}
}

func TestHubUpdateReceiptThroughLocalUIProxy(t *testing.T) {
	for _, tc := range []struct {
		name, protocol string
		queued         bool
	}{
		{"HTTP1", "HTTP/1.1", false},
		{"HTTP2", "HTTP/2.0", false},
		{"queued_HTTP2", "HTTP/2.0", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveUpdateHooks(t)
			_, exe, _, release := newTestReleaseFixture(t, "v0.4.3", "v0.4.4", nil, nil)
			version, releaseRepoURL = "v0.4.3", release.URL
			executablePath = func() (string, error) { return exe, nil }
			sp := &Super{st: &State{Settings: Settings{AutoUpdate: newBool(true)}}}
			srv := &Server{sup: sp}
			sp.s = srv
			t.Cleanup(sp.pendingUpdWG.Wait)
			t.Cleanup(func() { sp.cancelPendingUpdate(false, false) })
			handlerDone := make(chan struct{})
			hub := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(handlerDone)
				if r.Proto != tc.protocol || r.ContentLength != 2 {
					t.Errorf("upstream got %s with body length %d", r.Proto, r.ContentLength)
				}
				srv.selfUpdate(w, r)
				if tc.queued {
					sp.mu.Lock()
					sp.dream = nil
					sp.notifyPendingUpdateWakeLocked()
					sp.mu.Unlock()
					// The updater is ready before the handler returns its 202.
					time.Sleep(50 * time.Millisecond)
				}
			}))
			if tc.protocol == "HTTP/2.0" {
				hub.EnableHTTP2 = true
				hub.StartTLS()
			} else {
				hub.Start()
			}
			defer hub.Close()
			target, err := url.Parse(hub.URL)
			if err != nil {
				t.Fatal(err)
			}
			proxy := newLocalUIProxy(hub.URL, "", "", target)
			if hub.EnableHTTP2 {
				proxy.proxy.Transport = hub.Client().Transport
			}
			local := httptest.NewServer(proxy)
			defer local.Close()
			restarted := make(chan string, 1)
			execUpdated = func(path string) {
				if selfUpdateMu.TryLock() {
					t.Error("another update could start before exec")
					selfUpdateMu.Unlock()
				}
				select {
				case <-handlerDone:
				default:
					t.Error("exec interrupted the HTTP handler")
				}
				hub.CloseClientConnections()
				restarted <- path
			}
			wantStatus := http.StatusOK
			if tc.queued {
				staged, err := stageHubRelease(context.Background(), "v0.4.4", exe, false)
				if err != nil {
					t.Fatal(err)
				}
				sp.mu.Lock()
				sp.dream = &dreamRun{}
				busy := sp.classifyHubUpdateBusyLocked()
				sp.startPendingUpdateLocked(version, "v0.4.4", "auto", exe, false, busy, staged)
				sp.mu.Unlock()
				wantStatus = http.StatusAccepted
			}

			client := local.Client()
			client.Timeout = 3 * time.Second
			resp, err := client.Post(local.URL+"/api/update", "application/json", strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var receipt updateAPIResp
			if err := json.NewDecoder(resp.Body).Decode(&receipt); err != nil {
				t.Fatal(err)
			}
			if _, err := io.Copy(io.Discard, resp.Body); err != nil {
				t.Fatalf("incomplete update receipt: %v", err)
			}
			if resp.StatusCode != wantStatus || !receipt.OK || receipt.Queued != tc.queued || receipt.Version != "v0.4.4" {
				t.Fatalf("proxy update = %d %+v", resp.StatusCode, receipt)
			}
			awaitHubRestart(t, restarted, exe)
		})
	}
}

func TestHubRestartDrainsDeliveryAndRestoresAcksInOrder(t *testing.T) {
	saveUpdateHooks(t)
	srv, sp, mock, transcript := newRouterAckTestEnv(t, "claude", "working", "", true)
	_, exe, _, release := newTestReleaseFixture(t, "v0.4.3", "v0.4.4", nil, nil)
	version, releaseRepoURL = "v0.4.3", release.URL
	executablePath = func() (string, error) { return exe, nil }
	restarted := make(chan string, 1)
	execUpdated = func(path string) { restarted <- path }
	srv.token = "test-hub-owner"
	srv.auths = newAuth(sp.db, srv.token)
	code, _ := srv.auths.newCode("browser")
	_, browserToken, err := srv.auths.redeem(code, "browser", "test browser", "node-local-ui")
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	ackAt := time.Now().UTC()
	worker := &Worker{Name: "worker-test", Kind: "claude", PaneID: "w1:p1", Status: "idle", Thread: mainThread}
	workerAck := pendingWorkerDelivery{
		deliveredAt: ackAt, prompt: "test worker delivery", paneID: worker.PaneID,
		preUserCnt: 3, triggerIDs: []string{"t-test"}, attempts: 2, enterSent: true,
		emptyGraceUntil: ackAt.Add(time.Second),
	}
	baseline := workerTurnBaseline{deliveredAt: ackAt, lastTurnID: "test-turn", userCount: 3, lastAssistantAt: 1200, rawAssistantCount: 2}
	sp.st.Workers[worker.Name] = worker
	sp.workerPendingAck = map[string]pendingWorkerDelivery{worker.Name: workerAck}
	sp.workerBaseline = map[string]workerTurnBaseline{worker.Name: baseline}
	sp.workerPromptAt = map[string]time.Time{worker.Name: ackAt}
	sp.workerTurnAt = map[string]time.Time{worker.Name: ackAt}
	if _, _, _, _, err := sp.queuePendingEngineSwitch("codex", "test-model", "low", true, nil, ackAt); err != nil {
		t.Fatal(err)
	}
	router := liveAgent{Name: routerName, Kind: "claude", Status: "working", Pane: mock.pane.paneID, Session: mock.session, Ready: true}
	live := map[string]liveAgent{routerName: router}
	first := sp.Ingest("chat", mainThread, "you", "first", "", "", "")
	sp.deliverWithLive(ctx, routerName, []*Trigger{first}, &router, false)
	appendRouterUserLog(t, transcript, mock.promptTexts()[0], time.Now())

	promptInFlight := make(chan struct{})
	promptDone := make(chan struct{})
	releasePrompt := sync.OnceFunc(func() { close(promptDone) })
	defer releasePrompt()
	mock.mu.Lock()
	mock.onPrompt = func(num int, _, _ string) {
		if num == 2 {
			close(promptInFlight)
			<-promptDone
		}
	}
	mock.mu.Unlock()
	second := sp.Ingest("chat", mainThread, "you", "second", "", "", "")
	delivered := make(chan struct{})
	go func() {
		defer close(delivered)
		sp.deliverWithLive(ctx, routerName, []*Trigger{second}, &router, false)
	}()
	select {
	case <-promptInFlight:
	case <-time.After(time.Second):
		t.Fatal("second prompt never reached herdr")
	}

	rec := httptest.NewRecorder()
	updated := make(chan struct{})
	go func() {
		defer close(updated)
		srv.selfUpdate(rec, httptest.NewRequest(http.MethodPost, "/api/update", nil))
	}()
	t.Cleanup(func() {
		<-delivered
		<-updated
	})
	waitUntil(t, time.Second, "cutover waiting for the prompt RPC", func() bool {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return sp.hubUpdating && sp.hubDeliveriesDrained != nil
	})
	third := sp.Ingest("chat", mainThread, "you", "third", "", "", "")
	sp.deliverWithLive(ctx, routerName, []*Trigger{third}, &router, false)
	releasePrompt()
	select {
	case <-updated:
	case <-time.After(2 * time.Second):
		t.Fatal("cutover stayed blocked on acknowledgement after the prompt completed")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("update = %d %s", rec.Code, rec.Body)
	}
	if mock.promptCount() != 2 {
		t.Fatalf("unexpected extra prompt before cutover: %v", mock.promptTexts())
	}
	awaitHubRestart(t, restarted, exe)

	// Open the same SQLite file through the production startup path.
	version = "v0.4.4"
	nextServer := &Server{herdr: srv.herdr, home: srv.home, token: srv.token}
	next, err := newSuper(nextServer, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	nextServer.sup = next
	nextServer.auths = newAuth(next.db, nextServer.token)
	t.Cleanup(func() {
		next.stopSearchBackfill()
		if next.searchBackfillDone != nil {
			<-next.searchBackfillDone
		}
		next.db.Close()
	})
	session := httptest.NewRequest(http.MethodGet, "/api/session", nil)
	session.AddCookie(&http.Cookie{Name: srv.cookieName(), Value: browserToken})
	sessionReceipt := httptest.NewRecorder()
	nextServer.Routes().ServeHTTP(sessionReceipt, session)
	if sessionReceipt.Code != http.StatusOK {
		t.Fatalf("existing browser cookie rejected after restart: %d", sessionReceipt.Code)
	}

	next.mu.Lock()
	next.reconcileRestoredRouterTurnLocked(live, true, time.Now())
	if !reflect.DeepEqual(next.workerPendingAck[worker.Name], workerAck) || next.workerBaseline[worker.Name] != baseline ||
		!next.workerPromptAt[worker.Name].Equal(ackAt) || !next.workerTurnAt[worker.Name].Equal(ackAt) ||
		!reflect.DeepEqual(next.pendingEngineSwitch, sp.pendingEngineSwitch) {
		t.Errorf("Worker acknowledgement or engine switch did not survive restart: ack=%+v baseline=%+v switch=%+v",
			next.workerPendingAck[worker.Name], next.workerBaseline[worker.Name], next.pendingEngineSwitch)
	}
	var ackIDs []string
	for _, ack := range next.routerPendingAck {
		ackIDs = append(ackIDs, ack.TriggerIDs...)
	}
	nextFirst, nextSecond, nextThird := next.st.trigger(first.ID), next.st.trigger(second.ID), next.st.trigger(third.ID)
	next.mu.Unlock()
	if !slices.Equal(ackIDs, []string{first.ID, second.ID}) || nextFirst == nil || nextFirst.Status != "delivered" ||
		nextSecond == nil || nextSecond.Status != "delivered" || nextThird == nil || nextThird.Status != "queued" {
		t.Fatalf("restored acks=%v, first=%+v second=%+v third=%+v", ackIDs, nextFirst, nextSecond, nextThird)
	}
	next.verifyRouterPendingAck(ctx, live, false, time.Now()) // transcript already proves the first prompt
	next.deliverWithLive(ctx, routerName, []*Trigger{nextThird}, &router, false)
	if mock.promptCount() != 2 {
		t.Fatal("new prompt overtook the unfinished acknowledgement")
	}
	appendRouterUserLog(t, transcript, mock.promptTexts()[1], time.Now())
	next.verifyRouterPendingAck(ctx, live, false, time.Now())
	next.deliverWithLive(ctx, routerName, []*Trigger{nextThird}, &router, false)
	prompts := mock.promptTexts()
	if len(prompts) != 3 || !strings.Contains(prompts[2], "#"+third.ID+" ") {
		t.Fatalf("expected one new prompt after the two restored ones, got %v", prompts)
	}
	var raw string
	if err := next.db.QueryRow(`SELECT v FROM kv WHERE k=?`, kvHubRestartCheckpoint).Scan(&raw); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("checkpoint was not consumed: %v", err)
	}
}

func TestHubUpdateDefersWhileHandoverPromptIsInFlight(t *testing.T) {
	saveUpdateHooks(t)
	pendingUpdatePollInterval = time.Hour
	srv, sp, mock, _ := newRouterAckTestEnv(t, "claude", "idle", "", true)
	_, exe, _, release := newTestReleaseFixture(t, "v0.4.3", "v0.4.4", nil, nil)
	version, releaseRepoURL = "v0.4.3", release.URL
	executablePath = func() (string, error) { return exe, nil }
	restarted := make(chan string, 1)
	execUpdated = func(path string) { restarted <- path }
	t.Cleanup(func() {
		sp.cancelPendingUpdate(false, false)
		sp.pendingUpdWG.Wait()
	})

	promptStarted := make(chan struct{})
	promptDone := make(chan struct{})
	releasePrompt := sync.OnceFunc(func() { close(promptDone) })
	defer releasePrompt()
	mock.onPrompt = func(int, string, string) {
		close(promptStarted)
		<-promptDone
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	handoverResult := make(chan error, 1)
	go func() {
		_, err := sp.RequestHandover(ctx)
		handoverResult <- err
	}()
	select {
	case <-promptStarted:
	case err := <-handoverResult:
		t.Fatalf("handover failed before sending its prompt: %v", err)
	case <-ctx.Done():
		t.Fatal("handover prompt never reached herdr")
	}
	rec := httptest.NewRecorder()
	srv.selfUpdate(rec, httptest.NewRequest(http.MethodPost, "/api/update", nil))
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"reason":"handover"`) {
		t.Fatalf("update during handover startup = %d %s", rec.Code, rec.Body)
	}
	releasePrompt()
	if err := <-handoverResult; err != nil {
		t.Fatal(err)
	}
	waitUntil(t, time.Second, "handover update is staged", func() bool {
		view := sp.pendingUpdateView()
		return view != nil && view.DownloadState == "ready"
	})
	select {
	case <-restarted:
		t.Fatal("cutover interrupted the handover")
	default:
	}
	sp.mu.Lock()
	active := sp.handover
	sp.mu.Unlock()
	sp.finishHandover(ctx, active)
	awaitHubRestart(t, restarted, exe)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.handoverBusyLocked() || sp.routerLaunching || !sp.routerLaunchAt.IsZero() {
		t.Fatal("finishing the handover did not give cutover priority over restarting the Router")
	}
}

func TestHubUpdateWaitsForRouterLaunch(t *testing.T) {
	saveUpdateHooks(t)
	pendingUpdatePollInterval = time.Hour
	srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "", false)
	sp.st.Settings.AutoUpdate = newBool(true)
	_, exe, _, release := newTestReleaseFixture(t, "v0.4.3", "v0.4.4", nil, nil)
	version, releaseRepoURL = "v0.4.3", release.URL
	executablePath = func() (string, error) { return exe, nil }
	restarted := make(chan string, 1)
	execUpdated = func(path string) { restarted <- path }
	t.Cleanup(sp.pendingUpdWG.Wait)
	t.Cleanup(func() { sp.cancelPendingUpdate(false, false) })

	launchStarted, launchDone := make(chan struct{}), make(chan struct{})
	finishLaunch := sync.OnceFunc(func() { close(launchDone) })
	holdLaunch := sync.OnceFunc(func() {
		close(launchStarted)
		<-launchDone
	})
	dial := srv.herdr.local.conn.dial
	srv.herdr.local.conn.dial = func(ctx context.Context) (net.Conn, error) {
		holdLaunch()
		return dial(ctx)
	}
	sp.ensureRouter(context.Background())
	defer func() {
		finishLaunch()
		waitRouterLaunchDone(t, sp)
	}()
	select {
	case <-launchStarted:
	case <-time.After(time.Second):
		t.Fatal("Router never began launching")
	}
	if !srv.maybeAutoUpdate(context.Background(), "v0.4.4") {
		t.Fatal("auto-update did not stage while Router was launching")
	}
	waitUntil(t, time.Second, "staged update is waiting for Router launch", func() bool {
		view := sp.pendingUpdateView()
		return view != nil && view.Reason == "router_launching" && view.DownloadState == "ready"
	})
	select {
	case <-restarted:
		t.Fatal("cutover interrupted Router launch")
	default:
	}
	finishLaunch()
	awaitHubRestart(t, restarted, exe)
}

func TestLastRestoredRouterAckSettlesQuietlyInSameTick(t *testing.T) {
	for _, confirmation := range []string{"transcript-count", "screen-active"} {
		t.Run(confirmation, func(t *testing.T) {
			ctx := context.Background()
			_, sp, mock, transcript := newRouterAckTestEnv(t, "claude", "idle", "", confirmation == "transcript-count")
			sp.mu.Lock()
			entry := sp.addEntryLocked("user", mainThread, "test message", "", "")
			trigger := sp.ingestLocked("chat", mainThread, "you", entry.Text, "", routerName, entry.ID)
			sp.mu.Unlock()

			router := liveAgent{Name: routerName, Pane: mock.pane.paneID, Session: mock.session, Kind: "claude", Status: "idle", Ready: true}
			sp.deliverWithLive(ctx, routerName, []*Trigger{trigger}, &router, false)
			now := time.Now()
			sp.mu.Lock()
			sp.routerAskedAt = now.Add(-5 * time.Second)
			sp.routerPendingAck[0].DeliveredAt = sp.routerAskedAt
			sp.routerRestoredTurn = &routerActiveTurnCheckpoint{
				AskedAt: sp.routerAskedAt, PaneID: router.Pane, Session: router.Session, hotRestart: true,
			}
			sp.mu.Unlock()
			if transcript != "" {
				appendRouterUserLog(t, transcript, "Test message without a trigger marker", now)
			} else {
				mock.setStatusScreen("idle", "· Thinking…")
			}
			sp.tick(ctx)

			sp.mu.Lock()
			defer sp.mu.Unlock()
			if len(sp.routerPendingAck) != 0 || sp.routerRestoredTurn != nil || !sp.routerAskedAt.IsZero() || !entry.SilentAck {
				t.Fatalf("last confirmed ack did not settle quietly: acks=%d turn=%v silent_ack=%v",
					len(sp.routerPendingAck), sp.routerAskedAt, entry.SilentAck)
			}
			if missed, ok := sp.routerMissedEntriesLocked()[entry.ID]; ok || mock.promptCount() != 1 {
				t.Fatalf("confirmed message marked missed or delivered twice: missed=%+v prompts=%d", missed, mock.promptCount())
			}
		})
	}
}

func TestHubUpdateRetainsStagedReleaseAfterDeliveryTimeout(t *testing.T) {
	for _, source := range []string{"manual", "auto"} {
		t.Run(source, func(t *testing.T) {
			saveUpdateHooks(t)
			pendingUpdatePollInterval = time.Hour
			dir, exe, want, release := newTestReleaseFixture(t, "v0.4.3", "v0.4.4", nil, nil)
			version, releaseRepoURL = "v0.4.3", release.URL
			executablePath = func() (string, error) { return exe, nil }
			restarted := make(chan string, 1)
			execUpdated = func(path string) { restarted <- path }

			sp := &Super{st: &State{Settings: Settings{AutoUpdate: newBool(true)}}, dreamHandover: dreamHandover{hubDeliveries: 1}}
			srv := &Server{sup: sp}
			sp.s = srv
			t.Cleanup(sp.pendingUpdWG.Wait)
			t.Cleanup(func() { sp.cancelPendingUpdate(false, false) })
			if source == "manual" {
				rec := httptest.NewRecorder()
				srv.selfUpdate(rec, httptest.NewRequest(http.MethodPost, "/api/update", nil))
				if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"reason":"delivery_drain"`) {
					t.Fatalf("update while a delivery is in flight = %d %s", rec.Code, rec.Body)
				}
			} else if !srv.maybeAutoUpdate(context.Background(), "v0.4.4") {
				t.Fatal("auto-update did not start")
			}
			waitUntil(t, 4*time.Second, "staged release retained after delivery drain timed out", func() bool {
				sp.mu.Lock()
				defer sp.mu.Unlock()
				pu := sp.pendingUpdate
				return !sp.hubUpdating && pu != nil && pu.reason == "delivery_drain" && pu.stagedPath != ""
			})
			staged, err := filepath.Glob(filepath.Join(dir, ".calico.new.*"))
			if err != nil || len(staged) != 1 {
				t.Fatalf("staged file missing after drain timeout: %v, %v", staged, err)
			}
			sp.mu.Lock()
			failures := sp.autoUpdFailures
			sp.mu.Unlock()
			if failures != 0 || sp.lastUpdateErrorView() != nil {
				t.Fatal("transient drain timeout was recorded as a failed update")
			}
			release.Close() // retry must use the staged package
			sp.finishHubDelivery()
			awaitHubRestart(t, restarted, exe)
			if b, err := os.ReadFile(exe); err != nil || string(b) != want {
				t.Fatalf("updated executable = %q, %v", b, err)
			}
		})
	}
}

func TestHubCutoverFlushFailureLeavesExecutableAndQueue(t *testing.T) {
	saveUpdateHooks(t)
	srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "working", "", false)
	_, exe, _, release := newTestReleaseFixture(t, "v0.4.3", "v0.4.4", nil, nil)
	version, releaseRepoURL = "v0.4.3", release.URL
	executablePath = func() (string, error) { return exe, nil }
	execUpdated = func(string) { t.Error("exec on failed SQLite checkpoint") }
	sp.flushSaveFn = func(*sql.DB, *State, []string, *flushCache) (map[string]string, error) {
		return nil, errors.New("test SQLite write failure")
	}
	trigger := sp.Ingest("chat", mainThread, "you", "keep this queued", "", "", "")
	rec := httptest.NewRecorder()
	srv.selfUpdate(rec, httptest.NewRequest(http.MethodPost, "/api/update", nil))
	current, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusBadGateway || !strings.Contains(string(current), "v0.4.3") ||
		sp.isHubUpdating() || trigger.Status != "queued" {
		t.Fatalf("bad recovery after flush failure: status=%d binary=%q updating=%v trigger=%+v",
			rec.Code, current, sp.isHubUpdating(), trigger)
	}
}

func TestHubCutoverRenameFailureClearsCheckpoint(t *testing.T) {
	srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "working", "", false)
	dir := t.TempDir()
	selfUpdateMu.Lock()
	defer selfUpdateMu.Unlock()
	sp.hubUpdating = true
	err := srv.cutOverHub(filepath.Join(dir, "missing-staged-file"), filepath.Join(dir, "calico"), "v0.4.4", nil)
	var fileErr *updateFileError
	if !errors.As(err, &fileErr) {
		t.Fatalf("cutover = %v, want rename error", err)
	}
	var raw string
	if err := sp.db.QueryRow(`SELECT v FROM kv WHERE k=?`, kvHubRestartCheckpoint).Scan(&raw); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("rollback left a restart checkpoint: %v", err)
	}
	if _, ok := sp.saved.kv[kvHubRestartCheckpoint]; ok {
		t.Fatal("rollback left a cached restart checkpoint")
	}
}

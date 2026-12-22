package calico

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunCommitsHumanMessagesAndFlushesDuringWorkerRPC(t *testing.T) {
	for _, probe := range []string{"remote_list", "remote_settlement", "local_screen"} {
		t.Run(probe, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			entered, release := make(chan struct{}), make(chan struct{})
			var enterOnce, releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			var calls atomic.Int32
			block := func() {
				calls.Add(1)
				enterOnce.Do(func() { close(entered) })
				<-release
			}
			local := &raceTestMockNode{panes: []gcMockPane{{
				name: routerName, paneID: "w0:p0", wsID: "w0", kind: "claude", status: "working", sess: "router-session",
			}}}
			srv, sp := newRaceTestEnv(t, local)
			srv.node = true // no release lookup during the run loop test
			sp.st.Settings.DreamAt = "off"
			sp.st.Settings.AskPermissions = true
			workerPane := gcMockPane{name: "slow", paneID: "w1:p1", wsID: "w1", kind: "codex", status: "done", sess: "worker-session"}
			worker := &Worker{Name: workerPane.name, Thread: mainThread, Kind: workerPane.kind, PaneID: workerPane.paneID,
				WorkspaceID: workerPane.wsID, Session: workerPane.sess, Status: workerStatusWorking, CreatedAt: time.Now().Add(-time.Minute)}
			sp.st.Workers[worker.Name] = worker
			remote := &raceTestMockNode{panes: []gcMockPane{workerPane}}
			if probe == "local_screen" {
				workerPane.status = "idle"
				local.panes = append(local.panes, workerPane)
				// Hold the first Worker screen read at the RPC handler. The
				// Router still has its own connection and a fresh local list.
				local.onCall = func(method string, params map[string]any) (any, error, bool) {
					if method == "pane.read" && params["pane_id"] == workerPane.paneID {
						block()
					}
					return nil, nil, false
				}
			} else {
				worker.Machine = "node-a"
				worker.PaneID = join(worker.PaneID, worker.Machine)
				worker.WorkspaceID = join(worker.WorkspaceID, worker.Machine)
				conn := remote.conn()
				client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if probe == "remote_settlement" && strings.HasSuffix(req.URL.Path, "/last") {
						block()
					}
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
				})}
				if probe == "remote_list" {
					dial := conn.dial
					conn.dial = func(ctx context.Context) (net.Conn, error) {
						block()
						return dial(ctx)
					}
				}
				srv.herdr.remote[worker.Machine] = &Machine{ID: worker.Machine, Online: true, conn: conn, client: client}
			}

			first := sp.Ingest("chat", mainThread, "you", "first human message", "", routerName, "")
			first.At = first.At.Add(-routerDebounceWebHuman)
			secondCommitted, periodicFlushed := make(chan struct{}), make(chan struct{})
			var secondOnce, flushOnce sync.Once
			sp.flushSaveFn = func(db *sql.DB, state *State, deleted []string, cache *flushCache) (map[string]string, error) {
				result, err := saveStateCachedWithSearchDelta(db, state, deleted, cache)
				if err == nil {
					for _, trigger := range state.Triggers {
						if trigger.Text == "second human message" && trigger.Status == "delivered" {
							secondOnce.Do(func() { close(secondCommitted) })
						}
					}
					if n := len(state.Entries); n > 0 && state.Entries[n-1].Text == "periodic flush marker" {
						flushOnce.Do(func() { close(periodicFlushed) })
					}
				}
				return result, err
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				sp.Run(ctx)
			}()
			defer func() {
				unblock()
				cancel()
				<-done
			}()
			waitForWorkerBarrier(t, ctx, entered, "slow Worker RPC")
			assertPersistedTriggerStatus(t, sp.db, first.ID, "delivered")

			sp.mu.Lock()
			second := sp.ingestLocked("chat", mainThread, "you", "second human message", "", routerName, "")
			second.Immediate = true
			sp.mu.Unlock()
			sp.wakeRouterLoop()
			waitForWorkerBarrier(t, ctx, secondCommitted, "second human message commit while Worker RPC is blocked")
			assertPersistedTriggerStatus(t, sp.db, second.ID, "delivered")
			if probe != "local_screen" {
				sp.mu.Lock()
				sp.addSilentEntryLocked("event", mainThread, "periodic flush marker", "", "info")
				sp.mu.Unlock()
				waitForWorkerBarrier(t, ctx, periodicFlushed, "periodic flush while remote RPC is blocked")
				if got := calls.Load(); got != 1 {
					t.Fatalf("remote calls in flight = %d, want 1", got)
				}
			}
			if got := sp.tickStats.priorityDeliveries.Load(); got != 2 {
				waitUntil(t, time.Second, "two committed priority batches", func() bool { return sp.tickStats.priorityDeliveries.Load() == 2 })
			}
		})
	}
}

func assertPersistedTriggerStatus(t *testing.T, db *sql.DB, id, want string) {
	t.Helper()
	var status string
	if err := db.QueryRow(`SELECT status FROM triggers WHERE id=?`, id).Scan(&status); err != nil || status != want {
		t.Fatalf("persisted trigger %s = %q (%v), want %q", id, status, err, want)
	}
}

func TestWorkerTickResumesAfterSlowSettlement(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	local := &raceTestMockNode{panes: []gcMockPane{{name: "z-fast", paneID: "w2:p1", wsID: "w2", kind: "codex", status: "done", sess: "fast-session"}}}
	srv, sp := newRaceTestEnv(t, local)
	sp.st.Settings.AskPermissions = true
	sp.st.Workers["z-fast"] = &Worker{Name: "z-fast", PaneID: "w2:p1", WorkspaceID: "w2", Kind: "codex", Session: "fast-session", Status: workerStatusWorking}
	slow := &Worker{Name: "a-slow", Machine: "node-a", PaneID: "w1:p1@node-a", WorkspaceID: "w1@node-a", Kind: "codex", Session: "slow-session", Status: workerStatusWorking}
	sp.st.Workers[slow.Name] = slow
	remote := &raceTestMockNode{panes: []gcMockPane{{name: slow.Name, paneID: "w1:p1", wsID: "w1", kind: slow.Kind, status: "done", sess: slow.Session}}}
	var attempts atomic.Int32
	srv.herdr.remote[slow.Machine] = &Machine{ID: slow.Machine, Online: true, conn: remote.conn(), client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		attempts.Add(1)
		<-req.Context().Done()
		return nil, req.Context().Err()
	})}}

	sp.tickWorkers(ctx, false)
	if got := sp.tickStats.probeYields.Load(); got != 1 {
		t.Fatalf("first scan yields = %d, want one time-budget yield", got)
	}
	if got := sp.tickStats.slowProbes.Load(); got != 1 || time.Duration(sp.tickStats.slowProbeNanos.Load()) < slowWorkerProbe {
		t.Fatalf("slow probe metrics = %d (%s), want one measured slow probe", got, time.Duration(sp.tickStats.slowProbeNanos.Load()))
	}
	if status := sp.st.Workers["z-fast"].Status; status != workerStatusWorking {
		t.Fatalf("second Worker status = %q before the next scan", status)
	}
	if slow.Status != workerStatusWorking || attempts.Load() != 1 {
		t.Fatalf("timeout changed unfinished Worker to %q (attempts %d)", slow.Status, attempts.Load())
	}

	sp.tickWorkers(ctx, false)
	if status := sp.st.Workers["z-fast"].Status; status != workerStatusDone {
		t.Fatalf("second Worker status = %q after rotation, want %q", status, workerStatusDone)
	}
	if slow.Status != workerStatusWorking {
		t.Fatalf("slow Worker status after rotation = %q, want %q", slow.Status, workerStatusWorking)
	}
}

func TestStreamDialerHonorsDeadlineWhileOpening(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, peer := net.Pipe()
	defer peer.Close()
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	var opens atomic.Int32
	dial := streamDialer(func() (net.Conn, error) {
		if opens.Add(1) == 1 {
			close(entered)
		}
		<-release
		return client, nil
	}, "herdr")
	first, cancelFirst := context.WithCancel(ctx)
	defer cancelFirst()
	done := make(chan error, 1)
	go func() {
		_, err := dial(first)
		done <- err
	}()
	waitForWorkerBarrier(t, ctx, entered, "stream open")
	cancelFirst()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("dial after cancellation = %v", err)
		}
	case <-ctx.Done():
		t.Fatal("dial waited for the stalled stream opener")
	}
	second, cancelSecond := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancelSecond()
	if _, err := dial(second); !errors.Is(err, context.DeadlineExceeded) || opens.Load() != 1 {
		t.Fatalf("second dial error = %v, open calls = %d", err, opens.Load())
	}
	unblock()
	deadline, _ := ctx.Deadline()
	_ = peer.SetReadDeadline(deadline)
	if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("late stream was not closed without writing a prefix: %v", err)
	}
}

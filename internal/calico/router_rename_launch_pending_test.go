package calico

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRouterRenamePending(t *testing.T) {
	t.Parallel()

	t.Run("overlapped_waits_via_get", func(t *testing.T) {
		t.Parallel()
		var mu sync.Mutex
		liveWS := map[string]string{"w-old": "w-old:p1"}
		paneName := map[string]string{"w-old:p1": routerName}
		launchPending := map[string]bool{}
		var closedWS []string
		var startedNames []string
		var getCalls atomic.Int32
		var renameCalls atomic.Int32
		closeStarted := make(chan struct{})
		releaseClose := make(chan struct{})
		newStarted := make(chan struct{})
		nextWS := 0

		sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "pane.get":
				pid, _ := params["pane_id"].(string)
				ws := strings.Split(pid, ":")[0]
				return map[string]any{"pane": map[string]any{"pane_id": pid, "workspace_id": ws}}, nil, false
			case "workspace.list":
				mu.Lock()
				var wss []map[string]any
				for ws := range liveWS {
					wss = append(wss, map[string]any{"workspace_id": ws, "label": routerLabel})
				}
				mu.Unlock()
				return map[string]any{"workspaces": wss}, nil, false
			case "workspace.close":
				wsID, _ := params["workspace_id"].(string)
				if wsID == "w-old" {
					select {
					case <-closeStarted:
					default:
						close(closeStarted)
					}
					<-releaseClose
				}
				mu.Lock()
				closedWS = append(closedWS, wsID)
				if pid, ok := liveWS[wsID]; ok {
					delete(paneName, pid)
					delete(launchPending, pid)
					delete(liveWS, wsID)
				}
				mu.Unlock()
				return map[string]any{}, nil, false
			case "workspace.create":
				mu.Lock()
				nextWS++
				wsID := fmt.Sprintf("w-new-%d", nextWS)
				pid := wsID + ":p1"
				liveWS[wsID] = pid
				mu.Unlock()
				return map[string]any{
					"workspace": map[string]any{"workspace_id": wsID},
					"root_pane": map[string]any{"pane_id": pid},
				}, nil, false
			case "agent.start":
				pid, _ := params["pane_id"].(string)
				nm, _ := params["name"].(string)
				mu.Lock()
				for otherPID, otherNM := range paneName {
					if otherPID != pid && otherNM == nm {
						mu.Unlock()
						return nil, &HerdrError{Code: "agent_name_taken", Message: "name already taken: " + nm}, false
					}
				}
				paneName[pid] = nm
				// Simulate Herdr returning ok while startup is still pending.
				launchPending[pid] = true
				startedNames = append(startedNames, nm)
				mu.Unlock()
				select {
				case <-newStarted:
				default:
					close(newStarted)
				}
				go func(pane string) {
					time.Sleep(60 * time.Millisecond)
					mu.Lock()
					launchPending[pane] = false
					mu.Unlock()
				}(pid)
				return map[string]any{}, nil, false
			case "agent.get":
				getCalls.Add(1)
				target, _ := params["target"].(string)
				mu.Lock()
				pending := launchPending[target]
				nm := paneName[target]
				mu.Unlock()
				return map[string]any{
					"agent": map[string]any{
						"pane_id":        target,
						"name":           nm,
						"agent":          "fake-cli",
						"agent_status":   "idle",
						"launch_pending": pending,
					},
				}, nil, false
			case "agent.rename":
				renameCalls.Add(1)
				target, _ := params["target"].(string)
				newNM, _ := params["name"].(string)
				mu.Lock()
				if launchPending[target] {
					mu.Unlock()
					return nil, &HerdrError{
						Code:    "agent_launch_pending",
						Message: "agent name cannot change while startup is pending",
					}, false
				}
				for otherPID, otherNM := range paneName {
					if otherPID != target && otherNM == newNM {
						mu.Unlock()
						return nil, &HerdrError{Code: "agent_name_taken", Message: "rename conflict: " + newNM}, false
					}
				}
				paneName[target] = newNM
				mu.Unlock()
				return map[string]any{}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})
		sp.routerRenamePoll = 10 * time.Millisecond
		t.Cleanup(func() {
			select {
			case <-releaseClose:
			default:
				close(releaseClose)
			}
			waitRouterLaunchDone(t, sp)
		})
		herdr.Remember("w-old:p1", routerName)
		sp.ensureMemory()

		if err := sp.restartRouterOverlapped(context.Background(), "w-old:p1", true); err != nil {
			t.Fatalf("restartRouterOverlapped: %v", err)
		}
		select {
		case <-closeStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("old close did not start")
		}
		select {
		case <-newStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("overlapped agent.start did not run")
		}
		// Old workspace finishes closing immediately while new pane still has launch_pending=true.
		close(releaseClose)
		waitRouterLaunchDone(t, sp)

		sp.mu.Lock()
		rErr := sp.routerErr
		sp.mu.Unlock()
		if rErr != nil {
			t.Fatalf("overlapped restart failed during launch_pending: %+v", rErr)
		}
		if got := renameCalls.Load(); got != 1 {
			t.Fatalf("agent.rename calls = %d, want 1 (agent.get should wait out launch_pending first)", got)
		}
		if got := getCalls.Load(); got < 2 {
			t.Fatalf("agent.get calls = %d, want >= 2 while waiting for launch_pending to clear", got)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(startedNames) != 1 || !strings.HasPrefix(startedNames[0], routerName+"-next-") {
			t.Fatalf("startedNames = %v, want temp calico-next-*", startedNames)
		}
		if len(liveWS) != 1 || paneName["w-new-1:p1"] != routerName {
			t.Fatalf("expected healthy renamed canonical router, liveWS=%v paneName=%v closedWS=%v", liveWS, paneName, closedWS)
		}
		if herdr.Name("w-new-1:p1") != routerName {
			t.Fatalf("herdr remembered name = %q, want %q", herdr.Name("w-new-1:p1"), routerName)
		}
		sp.s.startMu.Lock()
		gotObs := sp.s.observedNames["w-new-1:p1"]
		sp.s.startMu.Unlock()
		if gotObs != routerName {
			t.Fatalf("observedNames[w-new-1:p1] = %q, want %q", gotObs, routerName)
		}
	})

	t.Run("fast_close_direct_vs_dirty", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name       string
			closeClean bool
			wantDirect bool
		}{
			{name: "clean_close_skips_rename", closeClean: true, wantDirect: true},
			{name: "failed_close_keeps_temp", closeClean: false, wantDirect: false},
		} {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var mu sync.Mutex
				var startedName string
				var renameCount atomic.Int32
				sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
					switch method {
					case "workspace.create":
						return map[string]any{
							"workspace": map[string]any{"workspace_id": "w-fast"},
							"root_pane": map[string]any{"pane_id": "w-fast:p1"},
						}, nil, false
					case "agent.start":
						mu.Lock()
						startedName, _ = params["name"].(string)
						mu.Unlock()
						return map[string]any{}, nil, false
					case "agent.rename":
						renameCount.Add(1)
						return map[string]any{}, nil, false
					default:
						return map[string]any{}, nil, false
					}
				})
				t.Cleanup(func() { waitRouterLaunchDone(t, sp) })
				sp.ensureMemory()

				closeDone := make(chan struct{})
				close(closeDone)
				var closeClean atomic.Bool
				closeClean.Store(tc.closeClean)

				if ok := sp.ensureRouterLaunch(context.Background(), true, closeDone, &closeClean, true, false); !ok {
					t.Fatal("ensureRouterLaunch returned false")
				}
				waitRouterLaunchDone(t, sp)

				mu.Lock()
				gotStart := startedName
				mu.Unlock()
				if tc.wantDirect {
					if gotStart != routerName {
						t.Fatalf("agent.start name = %q, want canonical %q when close already completed cleanly", gotStart, routerName)
					}
					if got := renameCount.Load(); got != 0 {
						t.Fatalf("agent.rename calls = %d, want 0", got)
					}
				} else {
					if !strings.HasPrefix(gotStart, routerName+"-next-") {
						t.Fatalf("agent.start name = %q, want temp %s-next-* when close was not clean", gotStart, routerName)
					}
					if got := renameCount.Load(); got != 1 {
						t.Fatalf("agent.rename calls = %d, want 1", got)
					}
				}
			})
		}
	})

	t.Run("retry_direct_then_taken", func(t *testing.T) {
		t.Parallel()
		var renameAttempts atomic.Int32
		var mu sync.Mutex
		var closedWS []string
		sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "agent.get":
				// Deliberately omit launch_pending to exercise direct agent_launch_pending retry path.
				return map[string]any{}, nil, false
			case "workspace.list":
				return map[string]any{
					"workspaces": []map[string]any{
						{"workspace_id": "w-stale", "label": routerLabel},
						{"workspace_id": "w-cur", "label": routerLabel},
					},
				}, nil, false
			case "workspace.close":
				wsID, _ := params["workspace_id"].(string)
				mu.Lock()
				closedWS = append(closedWS, wsID)
				mu.Unlock()
				return map[string]any{}, nil, false
			case "agent.rename":
				n := renameAttempts.Add(1)
				if n <= 8 {
					return nil, &HerdrError{
						Code:    "agent_launch_pending",
						Message: "agent name cannot change while startup is pending",
					}, false
				}
				if n <= 10 {
					return nil, &HerdrError{
						Code:    "agent_name_taken",
						Message: "name already taken: calico",
					}, false
				}
				return map[string]any{}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})
		sp.routerRenamePoll = 5 * time.Millisecond
		sp.routerRenamePendingMax = 2 * time.Second
		sp.ensureMemory()
		herdr.Remember("w-cur:p1", routerName+"-next-1")

		if err := sp.renameLaunchedRouterToCanonical(context.Background(), "w-cur:p1", "w-cur", routerName+"-next-1"); err != nil {
			t.Fatalf("renameLaunchedRouterToCanonical: %v", err)
		}
		if got := renameAttempts.Load(); got != 11 {
			t.Fatalf("agent.rename attempts = %d, want 11 (8 launch_pending + 2 name_taken + 1 ok)", got)
		}
		mu.Lock()
		gotClosed := append([]string(nil), closedWS...)
		mu.Unlock()
		if len(gotClosed) != 1 || gotClosed[0] != "w-stale" {
			t.Fatalf("closed stale workspaces = %v, want only [w-stale] (must never close w-cur)", gotClosed)
		}
		if got := herdr.Name("w-cur:p1"); got != routerName {
			t.Fatalf("herdr remembered name = %q, want %q", got, routerName)
		}
	})

	t.Run("timeout_fail_closed", func(t *testing.T) {
		t.Parallel()
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "agent.get":
				return map[string]any{"agent": map[string]any{"launch_pending": true}}, nil, false
			case "agent.rename":
				return nil, &HerdrError{
					Code:    "agent_launch_pending",
					Message: "agent name cannot change while startup is pending",
				}, false
			default:
				return map[string]any{}, nil, false
			}
		})
		sp.routerRenamePoll = 5 * time.Millisecond
		sp.routerRenamePendingMax = 40 * time.Millisecond
		sp.ensureMemory()

		start := time.Now()
		err := sp.renameLaunchedRouterToCanonical(context.Background(), "w-to:p1", "w-to", routerName+"-next-1")
		elapsed := time.Since(start)
		var he *HerdrError
		if !errors.As(err, &he) || he.Code != "agent_launch_pending" {
			t.Fatalf("err = %v, want HerdrError{Code: agent_launch_pending}", err)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("timeout took too long: %v", elapsed)
		}
	})

	t.Run("ctx_canceled", func(t *testing.T) {
		t.Parallel()
		getHit := make(chan struct{}, 1)
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			if method == "agent.get" {
				select {
				case getHit <- struct{}{}:
				default:
				}
				return map[string]any{"agent": map[string]any{"launch_pending": true}}, nil, false
			}
			return map[string]any{}, nil, false
		})
		sp.routerRenamePoll = 500 * time.Millisecond
		sp.routerRenamePendingMax = 30 * time.Second
		sp.ensureMemory()

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() {
			done <- sp.renameLaunchedRouterToCanonical(ctx, "w-cc:p1", "w-cc", routerName+"-next-1")
		}()
		select {
		case <-getHit:
		case <-time.After(2 * time.Second):
			t.Fatal("agent.get was not called")
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("renameLaunchedRouterToCanonical did not exit promptly on context cancel")
		}
	})

	t.Run("terminal_err_fast_fail", func(t *testing.T) {
		t.Parallel()
		var renameCalls atomic.Int32
		sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "agent.get":
				return nil, &HerdrError{Code: "agent_not_found", Message: "gone"}, false
			case "agent.rename":
				renameCalls.Add(1)
				return nil, &HerdrError{Code: "agent_not_found", Message: "gone"}, false
			default:
				return map[string]any{}, nil, false
			}
		})
		sp.routerRenamePoll = 5 * time.Millisecond
		sp.routerRenamePendingMax = 2 * time.Second
		sp.ensureMemory()

		err := sp.renameLaunchedRouterToCanonical(context.Background(), "w-gone:p1", "w-gone", routerName+"-next-1")
		var he *HerdrError
		if !errors.As(err, &he) || he.Code != "agent_not_found" {
			t.Fatalf("err = %v, want HerdrError{Code: agent_not_found}", err)
		}
		if got := renameCalls.Load(); got != 1 {
			t.Fatalf("agent.rename calls = %d, want 1 (must fail fast on terminal error)", got)
		}
	})

	t.Run("herdr_unavailable_fast_fail", func(t *testing.T) {
		t.Parallel()
		sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			return map[string]any{}, nil, false
		})
		sp.routerRenamePoll = 5 * time.Millisecond
		sp.routerRenamePendingMax = 30 * time.Second
		sp.ensureMemory()

		herdr.local.conn = &herdrConn{
			dial: func(ctx context.Context) (net.Conn, error) {
				return nil, errors.New("herdr socket unavailable: connection refused")
			},
		}

		start := time.Now()
		err := sp.renameLaunchedRouterToCanonical(context.Background(), "w-down:p1", "w-down", routerName+"-next-1")
		if err == nil || !isHerdrUnavailableErr(err) {
			t.Fatalf("err = %v, want herdr unavailable error", err)
		}
		if time.Since(start) > 2*time.Second {
			t.Fatalf("herdr unavailable error took too long: %v", time.Since(start))
		}
	})
}

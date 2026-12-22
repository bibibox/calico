package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func startMockRouterPromptSocket(t *testing.T, routerStatus string) (string, func() []string) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "router.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen %s: %v", sock, err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	var prompts []string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				rd := bufio.NewReader(conn)
				for {
					line, err := rd.ReadBytes('\n')
					if err != nil {
						return
					}
					var req struct {
						ID     any            `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					if json.Unmarshal(line, &req) != nil {
						continue
					}
					var result any = map[string]any{}
					switch req.Method {
					case "agent.list":
						result = map[string]any{
							"agents": []map[string]any{
								{
									"pane_id":           "r1:p1",
									"workspace_id":      "r1",
									"name":              routerName,
									"agent":             "claude",
									"agent_status":      routerStatus,
									"interactive_ready": true,
									"session":           map[string]any{"kind": "id", "value": "sess-router-1"},
								},
							},
						}
					case "agent.prompt":
						text := stringVal(req.Params["text"])
						mu.Lock()
						prompts = append(prompts, text)
						mu.Unlock()
					case "pane.read":
						result = map[string]any{
							"read": map[string]any{"text": "All handled.\n❯ ", "revision": 3},
						}
					}
					resp, _ := json.Marshal(map[string]any{"id": req.ID, "result": result})
					_, _ = conn.Write(append(resp, '\n'))
				}
			}(c)
		}
	}()
	return sock, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), prompts...)
	}
}

func TestEngineSwitchAndHandoverWorkerNotificationDedup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("replied or settled worker completion is never requeued on engine switch while unhandled blocked trigger still requeues", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := newPendingTestEnv(t)
		now := time.Now()

		// 1) Worker trigger replied to via --re is marked handled and skipped on requeue.
		sp.mu.Lock()
		tDone1 := sp.ingestWorkerTurnLocked(&Worker{Name: "wk-1", Thread: mainThread}, "All green.")
		tDone1.Status = "delivered"
		tDone1.Targets = nil
		tChatBlocked := sp.ingestLocked("chat", mainThread, "you", "帮我看一下下一个任务", "", "", "e-chat-1")
		tChatBlocked.Status = "delivered"
		tChatBlocked.Targets = nil
		sp.routerTurnTriggers = []string{tDone1.ID, tChatBlocked.ID}
		sp.routerAskedAt = now.Add(-10 * time.Second)
		sp.recordBlockedTriggersLocked([]string{tDone1.ID, tChatBlocked.ID})
		sp.mu.Unlock()

		// Router replies specifically to the worker completion trigger before switching engines.
		sp.ReplyWithTopic(mainThread, "wk-1 已完成。", tDone1.ID, nil, false, nil, SourceMeta{}, false, "")

		// Simulate a stale blocked list still referencing both triggers (e.g. race or recovery path).
		sp.mu.Lock()
		sp.recordBlockedTriggersLocked([]string{tDone1.ID, tChatBlocked.ID})
		sp.routerErr = &RouterErrorView{Code: "quota"}
		sp.mu.Unlock()

		sp.applyRouterEngineSwitch("codex", "", "", now)

		sp.mu.Lock()
		stDone1 := tDone1.Status
		stChat := tChatBlocked.Status
		sp.mu.Unlock()
		if stDone1 != "delivered" {
			t.Fatalf("already-replied worker trigger %s was re-queued (status=%q), want delivered", tDone1.ID, stDone1)
		}
		if stChat != "queued" {
			t.Fatalf("unhandled blocked chat trigger %s status=%q, want queued", tChatBlocked.ID, stChat)
		}
	})

	t.Run("clean routerSettled marks worker completion handled so subsequent requeue skips it", func(t *testing.T) {
		t.Parallel()
		sock, _ := startMockRouterPromptSocket(t, "idle")
		sp, _, _ := newPendingTestEnv(t)
		sp.s.herdr = newHerdr(sock, "hub", sp.dir)

		sp.mu.Lock()
		tDone := sp.ingestWorkerTurnLocked(&Worker{Name: "wk-2", Thread: mainThread}, "Patched.")
		tDone.Status = "delivered"
		tDone.Targets = nil
		sp.routerTurnTriggers = []string{tDone.ID}
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()

		sp.routerSettled(ctx, "r1:p1")

		sp.mu.Lock()
		requeued := sp.requeueTriggersForRouterLocked([]string{tDone.ID})
		st := tDone.Status
		sp.mu.Unlock()
		if requeued != 0 || st != "delivered" {
			t.Fatalf("cleanly settled worker trigger must not requeue: requeued=%d status=%q", requeued, st)
		}
	})

	t.Run("RequestHandover on idle router marks recent turn worker triggers handled and blocks mid-handover delivery", func(t *testing.T) {
		t.Parallel()
		sock, prompts := startMockRouterPromptSocket(t, "idle")
		sp, _, _ := newPendingTestEnv(t)
		sp.s.herdr = newHerdr(sock, "hub", sp.dir)

		// Worker completion trigger delivered <4s ago (before routerSettled cleared routerTurnTriggers).
		sp.mu.Lock()
		tRecent := sp.ingestWorkerTurnLocked(&Worker{Name: "wk-3", Thread: mainThread}, "Built.")
		tRecent.Status = "delivered"
		tRecent.Targets = nil
		sp.routerTurnTriggers = []string{tRecent.ID}
		sp.routerAskedAt = time.Now().Add(-1 * time.Second)
		sp.mu.Unlock()

		if _, err := sp.RequestHandover(ctx); err != nil {
			t.Fatalf("RequestHandover: %v", err)
		}

		sp.mu.Lock()
		turnLen := len(sp.routerTurnTriggers)
		handled := sp.isRouterTriggerHandledLocked(tRecent.ID)
		requeued := sp.requeueTriggersForRouterLocked([]string{tRecent.ID})
		tQueuedDuringHandover := sp.ingestWorkerTurnLocked(&Worker{Name: "wk-4", Thread: mainThread}, "New.")
		sp.mu.Unlock()

		if turnLen != 0 || !handled || requeued != 0 {
			t.Fatalf("after RequestHandover: turnLen=%d handled=%v requeued=%d, want 0/true/0", turnLen, handled, requeued)
		}
		// deliverWithLive during active handover must skip delivery so old router never gets double-fed.
		beforePrompts := len(prompts())
		sp.deliverWithLive(ctx, routerName, []*Trigger{tQueuedDuringHandover}, &liveAgent{Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"}, false)
		if got := len(prompts()); got != beforePrompts {
			t.Fatalf("deliverWithLive delivered %d prompt(s) during active handover, want 0", got-beforePrompts)
		}
	})

	t.Run("deliverWithLive deduplicates repeated IDs, already-delivered, and already-handled triggers", func(t *testing.T) {
		t.Parallel()
		sock, prompts := startMockRouterPromptSocket(t, "idle")
		sp, _, _ := newPendingTestEnv(t)
		sp.s.herdr = newHerdr(sock, "hub", sp.dir)

		sp.mu.Lock()
		tOnce := sp.ingestWorkerTurnLocked(&Worker{Name: "wk-5", Thread: mainThread}, "OK.")
		tHandled := sp.ingestWorkerTurnLocked(&Worker{Name: "wk-6", Thread: mainThread}, "Old.")
		sp.markRouterTriggersHandledLocked([]string{tHandled.ID}, time.Now())
		sp.mu.Unlock()

		live := &liveAgent{Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"}
		// Pass duplicate [tOnce, tOnce, tHandled]: only tOnce should appear once in a single prompt.
		sp.deliverWithLive(ctx, routerName, []*Trigger{tOnce, tOnce, tHandled}, live, false)
		// Second call with the now-delivered tOnce must be a no-op.
		sp.deliverWithLive(ctx, routerName, []*Trigger{tOnce}, live, false)

		gotPrompts := prompts()
		if len(gotPrompts) != 1 {
			t.Fatalf("expected exactly 1 prompt delivery, got %d: %v", len(gotPrompts), gotPrompts)
		}
		if strings.Count(gotPrompts[0], "#"+tOnce.ID) != 1 {
			t.Fatalf("expected #%s exactly once in prompt:\n%s", tOnce.ID, gotPrompts[0])
		}
		if strings.Contains(gotPrompts[0], "#"+tHandled.ID) {
			t.Fatalf("handled trigger #%s must not be delivered:\n%s", tHandled.ID, gotPrompts[0])
		}
	})
}

func TestServeHubNameAndListAliasPriority(t *testing.T) {
	t.Parallel()

	// 1) resolveHubLocalName prioritizes -name / CALICO_NAME over hostname and strips .local from fallback hostname.
	if got := resolveHubLocalName("Studio Hub", "dev-mac.local"); got != "Studio Hub" {
		t.Fatalf("resolveHubLocalName explicit = %q, want %q", got, "Studio Hub")
	}
	if got := resolveHubLocalName("  cloud-box  ", "raw-host"); got != "cloud-box" {
		t.Fatalf("resolveHubLocalName trimmed = %q, want %q", got, "cloud-box")
	}
	if got := resolveHubLocalName("   ", "mini.local"); got != "mini" {
		t.Fatalf("resolveHubLocalName blank fallback = %q, want %q", got, "mini")
	}

	// 2) internal/calico/main.go exposes -name flag backed by CALICO_NAME.
	mainSrc, err := os.ReadFile(filepath.Join("..", "..", "internal", "calico", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mainSrc), `flag.String("name", os.Getenv("CALICO_NAME")`) {
		t.Fatalf("internal/calico/main.go must define -name flag defaulting to CALICO_NAME")
	}

	// 3) calico list prefers m.Alias when non-empty (both hub and remote machines) and machineByName resolves aliases.
	sp, _, _ := newPendingTestEnv(t)
	h := newHerdr("", resolveHubLocalName("primary-hub", "raw-host.local"), sp.dir)
	h.attach(&Machine{ID: "node-1", Name: "raw-laptop", Home: "/Users/dev", Online: true})
	h.attach(&Machine{ID: "node-2", Name: "build-box", Home: "/home/ci", Online: true})
	sp.s.herdr = h

	// Without aliases, List() shows hub's configured display name and remote machine names.
	listDefault := sp.List()
	if !strings.Contains(listDefault, "hub") || !strings.Contains(listDefault, "primary-hub") {
		t.Fatalf("List() missing configured hub display name:\n%s", listDefault)
	}
	if !strings.Contains(listDefault, "raw-laptop") || !strings.Contains(listDefault, "build-box") {
		t.Fatalf("List() missing remote machine names:\n%s", listDefault)
	}
	if got := sp.s.machineByName("primary-hub"); got != "" {
		t.Fatalf("machineByName(primary-hub) = %q, want empty (hub)", got)
	}

	// With aliases set, List() shows m.Alias instead of raw m.Name, and machineByName resolves aliases too.
	h.SetMachineAlias("", "主力开发机")
	h.SetMachineAlias("node-1", "便携本")
	listAliased := sp.List()
	if !strings.Contains(listAliased, "主力开发机") || strings.Contains(listAliased, "primary-hub") {
		t.Fatalf("List() should prefer hub alias over Name:\n%s", listAliased)
	}
	if !strings.Contains(listAliased, "便携本") || strings.Contains(listAliased, "raw-laptop") {
		t.Fatalf("List() should prefer remote alias over Name:\n%s", listAliased)
	}
	if !strings.Contains(listAliased, "build-box") {
		t.Fatalf("List() should fall back to Name when remote alias is empty:\n%s", listAliased)
	}
	if got := sp.s.machineByName("主力开发机"); got != "" {
		t.Fatalf("machineByName(hub alias) = %q, want empty (hub)", got)
	}
	if got := sp.s.machineByName("便携本"); got != "node-1" {
		t.Fatalf("machineByName(remote alias) = %q, want node-1", got)
	}
}

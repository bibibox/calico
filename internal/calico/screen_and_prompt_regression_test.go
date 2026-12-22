package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCLIAuthRequiresStandaloneDiagnosticsAndConfirmedEcho(t *testing.T) {
	const login = "Not logged in · Please run /login"
	for _, line := range []string{
		"日志中曾出现「" + login + "」，请求已恢复。",
		"• 日志中曾出现「" + login + "」，请求已恢复。",
		"⏺ We quoted Please sign in to continue in the incident report.",
		"说明里引用了 Select login method: Google OAuth，测试已通过。",
		"The screenshot mentioned Signing in and your browser should open automatically.",
	} {
		if wall, ok, msg := inspectRouterScreen(line, nil); ok || msg != "" {
			t.Errorf("router classified %q as an error: %+v %q", line, wall, msg)
		}
		if wall, ok, msg := inspectWorkerScreen(line, "", cliAuthDetectOptions{}); ok || msg != "" {
			t.Errorf("worker classified %q as an error: %+v %q", line, wall, msg)
		}
	}
	old := "[calico] 1 new event\n#t1 · chat:main · chat\n  Restored previous session\n  " + login
	for _, screen := range []string{
		"Restored previous session\n" + login,
		"Restored previous session\n  " + login,
		login,
	} {
		if wall, ok, _ := inspectRouterScreen(screen, []string{old, login}); !ok || wall.Rule != cliAuthRuleLoginBanner {
			t.Errorf("history suppressed a real login wall in %q: %+v", screen, wall)
		}
	}
}

func TestRouterScreenClassifiesSingleHardWrapAndClippedBridgeEcho(t *testing.T) {
	const header = "❯ [calico] 1 new event\n#t1 · chat:main · chat · 14:30\n"
	const first = "  Please inspect this exact output text "
	const api = "⎿ API Error: 529 overloaded_error"
	_, sp, mock, _ := newRouterAckTestEnv(t, "claude", "idle", "", false)
	pane := mock.pane.paneID
	mock.columns = displayCols(first)
	if mock.columns != 40 {
		t.Fatalf("fixture width = %d, want 40", mock.columns)
	}
	ctx := context.Background()
	if wall, ok, msg := sp.inspectRouterScreen(ctx, pane, header+first+"\n"+api+"\n❯ "); ok || msg != "" {
		t.Fatalf("hard-wrapped input classified as an error: %+v %q", wall, msg)
	}
	if _, _, msg := sp.inspectRouterScreen(ctx, pane, header+"  Please inspect the output:\n"+api); msg != api {
		t.Fatalf("genuine API error after short input = %q, want %q", msg, api)
	}

	prompt := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{{
		ID: "t320", Thread: mainThread, Source: "chat", From: "you", At: time.Date(2026, 1, 1, 14, 30, 0, 0, time.UTC),
		Text: "Logs show: Not logged in · Please run /login and here is the rest of the terminal log from this morning",
	}})
	preview := "> " + clip(oneLine(prompt), bridgePromptPreviewBytes)
	screen := hardWrapForTest(preview, 39)
	if !strings.Contains(screen, "\nNot logged in") || !strings.HasSuffix(screen, "…") {
		t.Fatalf("fixture did not wrap the login text inside a clipped echo: %q", screen)
	}
	for _, history := range [][]string{nil, {prompt}} {
		if wall, ok, msg := inspectRouterScreen(screen+"\n❯ ", history); ok || msg != "" {
			t.Fatalf("bridge echo classified as an error: %+v %q", wall, msg)
		}
		if wall, ok, _ := inspectRouterScreen(screen+"\nNot logged in · Please run /login", history); !ok || wall.Rule != cliAuthRuleLoginBanner {
			t.Fatalf("bridge echo masked the following login wall: %+v", wall)
		}
	}
}

func TestScreenDiagnosticsReuseEchoAndToolBoundaries(t *testing.T) {
	const task = "Inspect this transcript:\nNot logged in · Please run /login\nCompare with the current session."
	const prompt = "❯ " + task
	opts := cliAuthDetectOptions{IgnoreSpans: []string{task}}
	if wall, ok, msg := inspectWorkerScreen(prompt+"\n❯ ", "", opts); ok || msg != "" {
		t.Fatalf("worker error scan consumed an echo: %+v %q", wall, msg)
	}
	const api = "API Error: 500 Internal Server Error"
	const tools = "\n⏺ Bash(cat saved_log)\n  ⎿ insufficient_quota\n  > [calico] 1 new event\n  #t7 · chat:main · chat"
	if _, ok, msg := inspectWorkerScreen(prompt+"\n"+api+tools, "", opts); ok || msg != api {
		t.Fatalf("worker inspection = %q (auth=%v), want only %q", msg, ok, api)
	}
	if _, ok, msg := inspectRouterScreen(api+tools, nil); ok || msg != api || isQuotaExhaustedError(msg) {
		t.Fatalf("router stitched tool output into the error: %q (auth=%v)", msg, ok)
	}
}

func TestHotRestartKeepsOlderAcksOutOfPromptHistory(t *testing.T) {
	_, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ ", false)
	history := []string{"prompt-B", "prompt-C", "prompt-D", "prompt-E"}
	sp.mu.Lock()
	for _, prompt := range history {
		sp.recordRouterPromptLocked(prompt)
	}
	sp.routerPendingAck = []pendingRouterDelivery{{Seq: 1, Prompt: "prompt-A"}, {Seq: 4, Prompt: "prompt-D"}}
	cp := sp.hubRestartCheckpointLocked(version)
	sp.mu.Unlock()
	raw, err := json.Marshal(cp)
	if err != nil {
		t.Fatal(err)
	}
	if err := sp.saveKV(kvHubRestartCheckpoint, string(raw)); err != nil {
		t.Fatal(err)
	}
	restored := &Super{db: sp.db}
	if !restored.loadHubRestartCheckpointLocked() {
		t.Fatal("checkpoint did not restore")
	}
	if !slices.Equal(restored.routerLastPrompts, history) || len(restored.routerPendingAck) != 2 || restored.routerAckSeq != 4 {
		t.Fatalf("restored history %v and acks %+v (seq=%d)", restored.routerLastPrompts, restored.routerPendingAck, restored.routerAckSeq)
	}
	if got, want := restored.routerDeliveredPrompts("prompt-E"), append(slices.Clone(history), "prompt-A"); !slices.Equal(got, want) {
		t.Fatalf("aggregated prompts = %v, want %v", got, want)
	}
}

func TestReusedWorkerCannotSupplyOriginsForOldEvents(t *testing.T) {
	sp, _, _ := newPendingTestEnv(t)
	now := time.Now()
	sp.mu.Lock()
	old := sp.addEntryLocked("event", mainThread, "builder failed", "builder", "error")
	old.At = now.Add(-time.Second)
	oldTrigger := sp.ingestLocked("worker", mainThread, "builder", "worker builder stopped on an error: old job failed", "", "", "builder")
	oldTrigger.At, oldTrigger.Status = old.At, "delivered"
	newOrigin := sp.addEntryLocked("user", mainThread, "New job", "", "")
	newOrigin.Channel = feishuKind
	spawn := sp.addEntryLocked("event", mainThread, "New builder", "builder", "spawn")
	sp.st.Workers["builder"] = &Worker{Name: "builder", CreatedAt: newOrigin.At, OriginEntry: newOrigin.ID}
	sp.routerTurnTriggers = []string{oldTrigger.ID}
	if linked, _ := sp.workerTriggerEntryLocked(oldTrigger, "builder"); linked == spawn.ID {
		t.Errorf("a nearby new spawn replaced the old event: %s", linked)
	}
	if sp.resolveExplicitOriginLocked(old.ID) != "" || sp.resolveExplicitOriginLocked(oldTrigger.ID) != "" || sp.singleTurnWorkerLocked(mainThread, "") != "" {
		t.Error("an old entry, trigger or implicit turn resolved to the new worker")
	}
	legacy := &Quote{Worker: "builder", Who: "builder", Text: "Old failure"}
	if chain := sp.originEntryChainLocked(legacy, "", old.At); len(chain) != 0 {
		t.Errorf("legacy quote resolved to the new origin: %v", chain)
	}
	sp.mu.Unlock()

	reply, warn := sp.ReplyWithTopic(mainThread, "Old job failed", oldTrigger.ID, nil, false, nil, SourceMeta{}, false, "Old job")
	if warn != "" || reply == nil || reply.Re == nil || reply.Re.Worker != "" || reply.Re.Entry != "" || reply.Re.Who != "builder" {
		t.Fatalf("old reply did not keep a display-only quote: %+v (warn=%q)", reply, warn)
	}
	if len(reply.feishuOriginChain) != 0 || reply.Grounding != nil {
		t.Fatalf("old reply picked up route %v or grounding %+v", reply.feishuOriginChain, reply.Grounding)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if current := sp.findEntryLocked(newOrigin.ID); current.Topic != "" {
		t.Fatalf("old reply retagged the new task as %q", current.Topic)
	}
	if chain := sp.originEntryChainLocked(&Quote{Worker: "builder"}, "", time.Now()); !slices.Equal(chain, []string{newOrigin.ID}) {
		t.Fatalf("current worker origin = %v, want %s", chain, newOrigin.ID)
	}
}

func TestRoutinePendingContextIncludesFreshAndOverflowCards(t *testing.T) {
	sp, _, _ := newPendingTestEnv(t)
	now := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	sp.mu.Lock()
	var cards []*Entry
	for i := range 12 {
		card := sp.addEntryLocked("calico", mainThread, strings.Repeat("Confirm deployment timing. ", 3), "", "")
		card.At, card.Topic, card.Options = now.Add(-time.Hour), fmt.Sprintf("Deployment %02d", i), []string{"Confirm", "Wait"}
		cards = append(cards, card)
	}
	sp.mu.Unlock()
	if sp.evalStaleFollowGate(now).Fired {
		t.Fatal("fresh cards alone triggered stale follow-up")
	}
	mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "deployment.md"), "# Deployment\nAwaiting decision.\n", now.Add(-72*time.Hour))
	sp.mu.Lock()
	cards[0].At = now.Add(-6 * 24 * time.Hour)
	cards[1].At = now.Add(-8 * 24 * time.Hour)
	sp.st.Dismissed[cards[2].ID] = true
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()
	sp.mu.Lock()
	sp.st.Entries = slices.DeleteFunc(sp.st.Entries, func(e *Entry) bool { return e == cards[0] })
	sp.mu.Unlock()
	signal := sp.evalStaleFollowGate(now)
	full := buildRoutinePrompt("calico", routineStaleFollow, now, signal.Summary)
	for i, card := range cards {
		want := i != 1 && i != 2
		if got := strings.Contains(full, card.ID+" ["+card.Topic+"]"); got != want {
			t.Errorf("card %s (%s) included=%v, want %v", card.ID, card.Topic, got, want)
		}
	}
	if !signal.Fired {
		t.Fatal("stale work did not trigger a follow-up")
	}
	preview := formatTriggerBody(routerName, &Trigger{ID: "t1", Source: "system", Text: full}, "calico")
	if !strings.Contains(preview, routinePendingOptRule) {
		t.Fatalf("follow-up lost the dedup rule: %q", preview)
	}
	oversized := formatTriggerBody(routerName, &Trigger{ID: "t1", Source: "system", Text: full + "\n" + strings.Repeat("extra pending item details. ", 60)}, "calico")
	if !strings.Contains(oversized, routinePendingOptRule) || !strings.Contains(oversized, "calico show t1") {
		t.Fatalf("spilled follow-up lost the dedup rule or the full-list pointer: %q", oversized)
	}
}

package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestAgyLongWrappedApprovalAndBypassAutoPass(t *testing.T) {
	t.Parallel()

	// Real-world Antigravity CLI "Run this command?" dialog with >110-char
	// wrapped options (2-space indented continuation lines).
	screen := strings.Join([]string{
		"Run this command?",
		"  /home/user/.local/bin/calico report \"Finished worker verification\"",
		"",
		"  1. Yes, run command",
		"  2. Yes, and always allow in this conversation for commands that start with",
		"     '/home/user/.local/bin/calico'",
		"  3. Yes, and always allow for commands that start with '/home/user/.local/bin/calico'",
		"     (persist to settings.json)",
		"  4. No, reject command",
		"",
		"  ↑/↓ Navigate · enter Confirm",
	}, "\n")

	app := parseApproval(screen)
	if len(app.Choices) != 4 {
		t.Fatalf("parseApproval choices = %d (%+v), want 4", len(app.Choices), app.Choices)
	}
	if !strings.Contains(app.Choices[1].Label, "in this conversation") || !strings.Contains(app.Choices[1].Label, "/home/user/.local/bin/calico") {
		t.Fatalf("choice[1] did not merge wrapped continuation: %q", app.Choices[1].Label)
	}
	if !strings.Contains(app.Choices[2].Label, "persist to settings.json") {
		t.Fatalf("choice[2] did not merge persist continuation: %q", app.Choices[2].Label)
	}

	// Prefer conversation/session-scoped approval, never persist to global settings.json.
	picked, ok := isBypassCommandApprovalDialog(screen)
	if !ok {
		t.Fatal("expected isBypassCommandApprovalDialog to match agy Run this command? dialog")
	}
	if picked.Text != "2" {
		t.Fatalf("picked choice = %+v, want option 2 (conversation-scoped, not settings.json)", picked)
	}

	// When only once + persist exist, choose once (never persist).
	onceOnlyScreen := strings.Join([]string{
		"Run this command?",
		"  calico list",
		"  > 1. Yes, run command",
		"    2. Yes, always allow (persist to settings.json)",
		"    3. No, cancel",
		"  ↑/↓ Navigate · enter Confirm",
	}, "\n")
	pickedOnce, ok := isBypassCommandApprovalDialog(onceOnlyScreen)
	if !ok || !strings.EqualFold(pickedOnce.Label, "Yes, run command") {
		t.Fatalf("once-only choice = (%+v, %v), want Yes, run command", pickedOnce, ok)
	}

	// Must NOT auto-answer non-permission human design questions.
	humanQuestion := strings.Join([]string{
		"Which rollout plan should we take?",
		"  1. Yes, roll out to 10% first",
		"  2. No, wait until Monday",
	}, "\n")
	if c, ok := isBypassCommandApprovalDialog(humanQuestion); ok {
		t.Fatalf("human design question must not be auto-approved, got %+v", c)
	}

	// End-to-end answerTrust: auto-approves when AskPermissions=false, leaves alone when AskPermissions=true.
	var mu sync.Mutex
	var sentText []string
	var sentKeys [][]string
	dial := func(ctx context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go func() {
			defer c2.Close()
			line, err := bufio.NewReader(c2).ReadBytes('\n')
			if err != nil {
				return
			}
			var req struct {
				ID     string         `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(line, &req)
			env := map[string]any{"id": req.ID, "result": map[string]any{"ok": true}}
			switch req.Method {
			case "pane.read":
				env["result"] = map[string]any{"read": map[string]any{"text": screen, "revision": 1}}
			case "pane.send_text":
				mu.Lock()
				if s, ok := req.Params["text"].(string); ok {
					sentText = append(sentText, s)
				}
				mu.Unlock()
			case "pane.send_keys":
				mu.Lock()
				var ks []string
				if raw, ok := req.Params["keys"].([]any); ok {
					for _, k := range raw {
						if s, ok := k.(string); ok {
							ks = append(ks, s)
						}
					}
				}
				sentKeys = append(sentKeys, ks)
				mu.Unlock()
			}
			b, _ := json.Marshal(env)
			_, _ = c2.Write(append(b, '\n'))
		}()
		return c1, nil
	}

	dir := t.TempDir()
	h := &Herdr{
		local:  &Machine{ID: "", Name: "hub", Home: dir, Local: true, Online: true, conn: &herdrConn{dial: dial}},
		remote: map[string]*Machine{},
	}
	srv := &Server{herdr: h, home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, dir: dir, st: defaultState(dir)}

	// AskPermissions=true: must NOT auto-approve command dialog.
	sp.st.Settings.AskPermissions = true
	if sp.answerTrust(context.Background(), "w1:p1", dir) {
		t.Fatal("answerTrust must not auto-approve command dialog when AskPermissions=true")
	}

	// AskPermissions=false (bypass): MUST auto-approve option 2.
	sp.st.Settings.AskPermissions = false
	sp.lastTrust = nil
	if !sp.answerTrust(context.Background(), "w1:p1", dir) {
		t.Fatal("answerTrust should auto-approve agy Run this command? dialog in bypass mode")
	}
	mu.Lock()
	gotText := append([]string(nil), sentText...)
	gotKeys := append([][]string(nil), sentKeys...)
	mu.Unlock()
	if len(gotText) == 0 && len(gotKeys) == 0 {
		t.Fatal("expected pane.send_text or pane.send_keys on auto-approve")
	}
	if len(gotText) > 0 && gotText[0] != "2" {
		t.Fatalf("sent text = %v, want [\"2\"]", gotText)
	}
}

func TestLiveProcessBypassAndModelSelfHeal(t *testing.T) {
	t.Parallel()

	// Unit checks on process matching and drift detection.
	if !matchesNativeAgentProcess("claude", PaneProcess{Name: "node", Argv: []string{"node", "/usr/local/bin/claude", "--resume", "abc"}}) {
		t.Fatal("expected node-wrapped claude to match")
	}
	if !liveArgvMissingBypass("agy", []string{"agy", "--conversation", "sess-1"}) {
		t.Fatal("bare agy --conversation must be detected as missing bypass")
	}
	if liveArgvMissingBypass("agy", []string{"agy", "--conversation", "sess-1", "--dangerously-skip-permissions"}) {
		t.Fatal("agy with --dangerously-skip-permissions must not be flagged")
	}
	if !liveArgvBareRestoreMissingModel("agy", "gemini-4-neon-medium", []string{"agy", "--conversation", "sess-1", "--dangerously-skip-permissions"}) {
		t.Fatal("bare restored agy missing --model must be detected")
	}
	if liveArgvBareRestoreMissingModel("agy", "gemini-4-neon-medium", []string{"agy", "--conversation", "sess-1", "--model", "gemini-4-neon-medium"}) {
		t.Fatal("agy with --model must not be flagged as missing model")
	}

	// End-to-end Super.tick() self-heal with mock herdr supporting pane.process_info.
	type mockPane struct {
		name   string
		paneID string
		wsID   string
		kind   string
		status string
		cwd    string
		sess   string
		argv   []string
	}
	var mu sync.Mutex
	panes := []mockPane{
		{
			name: routerName, paneID: "wr1:p1", wsID: "wr1", kind: "agy", status: "working",
			cwd: "", sess: "sess-router-1", argv: []string{"agy", "--conversation", "sess-router-1"},
		},
		{
			name: "wk-bare", paneID: "ww1:p1", wsID: "ww1", kind: "agy", status: "idle",
			cwd: "", sess: "sess-wk-1", argv: []string{"agy", "--conversation", "sess-wk-1"},
		},
	}
	var closedWS []string
	var startedByName = map[string][]string{}
	nextWS := 10

	dial := func(ctx context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go func() {
			defer c2.Close()
			line, err := bufio.NewReader(c2).ReadBytes('\n')
			if err != nil {
				return
			}
			var req struct {
				ID     string         `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(line, &req)
			mu.Lock()
			var res any = map[string]any{"ok": true}
			switch req.Method {
			case "agent.list":
				var as []map[string]any
				for _, p := range panes {
					as = append(as, map[string]any{
						"name":              p.name,
						"pane_id":           p.paneID,
						"workspace_id":      p.wsID,
						"agent":             p.kind,
						"agent_status":      p.status,
						"cwd":               p.cwd,
						"interactive_ready": true,
						"agent_session":     map[string]any{"kind": "id", "value": p.sess},
					})
				}
				res = map[string]any{"agents": as}
			case "pane.get":
				pid, _ := req.Params["pane_id"].(string)
				for _, p := range panes {
					if p.paneID == pid {
						res = map[string]any{"pane": map[string]any{"pane_id": p.paneID, "workspace_id": p.wsID}}
						break
					}
				}
			case "workspace.list":
				var wss []map[string]any
				for _, p := range panes {
					lbl := p.name
					if p.name == routerName {
						lbl = routerLabel
					}
					wss = append(wss, map[string]any{"workspace_id": p.wsID, "label": lbl})
				}
				res = map[string]any{"workspaces": wss}
			case "pane.process_info":
				pid, _ := req.Params["pane_id"].(string)
				for _, p := range panes {
					if p.paneID == pid {
						res = map[string]any{
							"process_info": map[string]any{
								"pane_id": pid,
								"foreground_processes": []map[string]any{
									{"pid": 1234, "name": p.kind, "argv": p.argv},
								},
							},
						}
						break
					}
				}
			case "workspace.close":
				wsID, _ := req.Params["workspace_id"].(string)
				closedWS = append(closedWS, wsID)
				kept := panes[:0]
				for _, p := range panes {
					if p.wsID != wsID {
						kept = append(kept, p)
					}
				}
				panes = kept
			case "workspace.create":
				nextWS++
				wsID := fmt.Sprintf("w-new-%d", nextWS)
				paneID := wsID + ":p1"
				cwd, _ := req.Params["cwd"].(string)
				panes = append(panes, mockPane{paneID: paneID, wsID: wsID, cwd: cwd, status: "idle"})
				res = map[string]any{
					"workspace": map[string]any{"workspace_id": wsID},
					"root_pane": map[string]any{"pane_id": paneID},
				}
			case "agent.start":
				pid, _ := req.Params["pane_id"].(string)
				name, _ := req.Params["name"].(string)
				kind, _ := req.Params["kind"].(string)
				var args []string
				if raw, ok := req.Params["args"].([]any); ok {
					for _, v := range raw {
						if s, ok := v.(string); ok {
							args = append(args, s)
						}
					}
				}
				startedByName[name] = append([]string(nil), args...)
				for i := range panes {
					if panes[i].paneID == pid {
						panes[i].name = name
						panes[i].kind = kind
						panes[i].status = "idle"
						panes[i].argv = append([]string{kind}, args...)
					}
				}
			}
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
			_, _ = c2.Write(append(b, '\n'))
		}()
		return c1, nil
	}

	dir := t.TempDir()
	workDir := filepath.Join(dir, "proj")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	panes[0].cwd = filepath.Join(dir, "router")
	panes[1].cwd = workDir

	h := &Herdr{
		local:      &Machine{ID: "", Name: "hub", Home: dir, Local: true, Online: true, Agents: []string{"agy"}, conn: &herdrConn{dial: dial}},
		remote:     map[string]*Machine{},
		names:      map[string]string{},
		named:      map[string]string{},
		runs:       map[string][2]string{},
		asks:       map[string]askCheck{},
		lastListOK: map[string]bool{"": true},
	}
	srv := &Server{herdr: h, home: dir, web: fstest.MapFS{}}
	st := defaultState(dir)
	st.Settings.AskPermissions = false
	st.Settings.RouterKind = "agy"
	st.Settings.RouterModel = "gemini-4-neon-medium"
	testNow := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	st.Workers["wk-bare"] = &Worker{
		Name: "wk-bare", Kind: "agy", Cwd: workDir, Thread: mainThread,
		PaneID: "ww1:p1", WorkspaceID: "ww1", Status: "idle", Session: "sess-wk-1",
		CreatedAt: testNow.Add(-5 * time.Minute),
	}
	sp := &Super{
		s: srv, dir: dir, bin: "calico", st: st,
		nowFn: func() time.Time { return testNow },
		subs:  map[chan struct{}]bool{},
		workerRuntime: workerRuntime{
			lastScreen:  map[string]screenMark{},
			transcripts: map[string]*transcript{},
			noAgent:     map[string]time.Time{},
		},
		deliveryQueue: deliveryQueue{
			sayDedup: map[string]sayReceipt{},
		},
	}
	srv.sup = sp

	// Tick 1: Router is working (must defer, NOT interrupt), idle worker self-heals immediately.
	sp.tick(context.Background())

	mu.Lock()
	wkArgs := append([]string(nil), startedByName["wk-bare"]...)
	_, routerStartedEarly := startedByName[routerName]
	mu.Unlock()
	if routerStartedEarly {
		t.Fatal("working router must not be interrupted mid-turn for bypass relaunch")
	}
	if !sp.routerNeedsBypassRelaunch {
		t.Fatal("working router with stripped bypass must set routerNeedsBypassRelaunch=true")
	}
	if !slices.Contains(wkArgs, "--conversation") || !slices.Contains(wkArgs, "sess-wk-1") || !slices.Contains(wkArgs, "--dangerously-skip-permissions") {
		t.Fatalf("worker bypass self-heal args = %v, want --conversation sess-wk-1 + --dangerously-skip-permissions", wkArgs)
	}
	if w := sp.st.Workers["wk-bare"]; w.Ended || w.PaneID == "ww1:p1" || w.Session != "sess-wk-1" {
		t.Fatalf("worker state after lossless self-heal invalid: %+v", w)
	}

	// Tick 2: Router settles to idle -> losslessly relaunches with full bypass, model, and guard settings.
	mu.Lock()
	for i := range panes {
		if panes[i].name == routerName {
			panes[i].status = "idle"
		}
	}
	mu.Unlock()
	sp.tick(context.Background())

	mu.Lock()
	rArgs := append([]string(nil), startedByName[routerName]...)
	mu.Unlock()
	for _, want := range []string{"--conversation", "sess-router-1", "--model", "gemini-4-neon-medium", "--dangerously-skip-permissions"} {
		if !slices.Contains(rArgs, want) {
			t.Fatalf("router bypass self-heal args = %v, missing %q", rArgs, want)
		}
	}
}

func TestRouterThreeGuardrailsAndDreamIsolation(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "/usr/local/bin/calico"
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "agy"
	sp.st.Settings.RouterModel = "gemini-4-neon-medium"
	sp.s.home = sp.dir
	sp.st.Settings.WorkerCwd = sp.dir
	sp.st.Settings.AskPermissions = false
	sp.mu.Unlock()

	// Seed obsolete engine-layer hard-lock files from earlier builds to verify
	// writeRouterFiles cleans them up automatically on upgrade.
	if err := os.MkdirAll(filepath.Join(sp.routerDir(), ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	legacyAgyPath := filepath.Join(sp.routerDir(), legacyRouterAgySettingsFile)
	legacyClaudeGuardPath := filepath.Join(sp.routerDir(), legacyRouterClaudeGuardRelPath)
	if err := os.WriteFile(legacyAgyPath, []byte(`{"allowNonWorkspaceAccess":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyClaudeGuardPath, []byte(`{"permissions":{"deny":["Bash(git:*)"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}

	// 1. ROUTER.md positive project-lead delegation boundary & restored high-leverage guidance.
	docBytes, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(docBytes)
	checkRouterDocBudget(t, docBytes)
	// Also verify default short-bin ROUTER.md stays within budget.
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles short bin: %v", err)
	}
	shortDocBytes, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	checkRouterDocBudget(t, shortDocBytes)
	sp.bin = "/usr/local/bin/calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles restore bin: %v", err)
	}
	for _, want := range []string{
		"Single-thread coordinator & accountable interface: own discussion, decisions, `router/memory/`, light read-only grounding & verify deliverables; keep main fast.",
		"Workers own execution loops (project edits/builds/dives/research/scripts/multi-step checks, however small); pass goal/constraints/pointers; let workers plan steps.",
		"NEVER write/leak/edit `instructions.md`",
		"read-only check",
		"[spilled; run ...]",
		"[--resume W]",
		"expand on demand",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ROUTER.md missing expected guidance %q", want)
		}
	}
	// Opening role-guidance block stays strictly positive (guidance > prohibition).
	if turnIdx := strings.Index(doc, "\n## Turn & Reply"); turnIdx > 0 {
		openLower := strings.ToLower(doc[:turnIdx])
		for _, neg := range []string{"never", "don't", "do not", "avoid", "forbid", "must not"} {
			if strings.Contains(openLower, neg) {
				t.Fatalf("ROUTER.md opening role guidance must stay strictly positive (found %q):\n%s", neg, doc[:turnIdx])
			}
		}
	}
	for _, stale := range []string{
		"read only `memory/` and uploads",
		"handling only routing and `memory/` yourself",
	} {
		if strings.Contains(doc, stale) {
			t.Fatalf("ROUTER.md must not contain rigid directory lock %q", stale)
		}
	}

	// 2. Router .claude/settings.json keeps calico CLI, memory/, uploads/, herdr peeks, and read-only lookups with zero deny locks.
	claudeSettingsBytes, err := os.ReadFile(filepath.Join(sp.routerDir(), ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var claudeSettings struct {
		Permissions struct {
			Allow []string `json:"allow"`
			Deny  []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(claudeSettingsBytes, &claudeSettings); err != nil {
		t.Fatal(err)
	}
	for _, mustHave := range []string{"Bash(calico:*)", "Read(memory/**)", "Write(memory/**)", "Read(~/.calico/uploads/**)", "Bash(herdr agent read:*)", "Bash(cat:*)", "Bash(grep:*)"} {
		if !slices.Contains(claudeSettings.Permissions.Allow, mustHave) {
			t.Fatalf(".claude/settings.json missing %q (got %v)", mustHave, claudeSettings.Permissions.Allow)
		}
	}
	if len(claudeSettings.Permissions.Deny) != 0 {
		t.Fatalf(".claude/settings.json must not write engine-layer deny locks: %v", claudeSettings.Permissions.Deny)
	}

	// 3. Legacy engine-layer hard-lock files are cleaned up on disk and never passed to routerArgsLocked.
	if _, err := os.Stat(legacyAgyPath); !os.IsNotExist(err) {
		t.Fatalf("legacy %s must be removed by writeRouterFiles, stat err=%v", legacyAgyPath, err)
	}
	if _, err := os.Stat(legacyClaudeGuardPath); !os.IsNotExist(err) {
		t.Fatalf("legacy %s must be removed by writeRouterFiles, stat err=%v", legacyClaudeGuardPath, err)
	}

	// 4. Consistent launch args across engines: no --settings/--add-dir hard-lock overlays on router or dream.
	sp.mu.Lock()
	agyRouterArgs := sp.routerArgsLocked()
	agyDreamArgs := sp.dreamArgsLocked()
	sp.st.Settings.RouterKind = "claude"
	claudeRouterArgs := sp.routerArgsLocked()
	claudeDreamArgs := sp.dreamArgsLocked()
	sp.mu.Unlock()

	for name, args := range map[string][]string{
		"agyRouterArgs":    agyRouterArgs,
		"agyDreamArgs":     agyDreamArgs,
		"claudeRouterArgs": claudeRouterArgs,
		"claudeDreamArgs":  claudeDreamArgs,
	} {
		if slices.Contains(args, "--settings") || slices.Contains(args, "--add-dir") {
			t.Fatalf("%s must not inject engine-layer hard-lock --settings/--add-dir flags: %v", name, args)
		}
	}
	if joined := strings.Join(claudeDreamArgs, " "); !strings.Contains(joined, "--allowedTools") || !strings.Contains(joined, "Bash(git status:*)") || !strings.Contains(joined, "Bash(df:*)") {
		t.Fatalf("claude dreamArgsLocked must retain memoryRules read-only inventory: %v", claudeDreamArgs)
	}
}

func TestReplyWithTopicRejectsUndeliveredAndCrossTopicPeerQuote(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)

	// Seed an existing unrelated topic in chat:main and simulate a live router.
	sp.mu.Lock()
	sp.routerWasAlive = true
	eTopic := sp.addEntryLocked("calico", mainThread, "已完成恢复复盘初稿", "", "")
	eTopic.Topic = "恢复与异常复盘"

	// Peer FYI trigger still sitting in inbox (status=queued, never delivered to router).
	peerEntry := sp.addEntryLocked("event", mainThread, "好友小助手 [知会] 同步一份清单状态", "peer:pal1:sync-inventory", "info")
	tPeerQueued := sp.ingestLocked("peer:pal1", "peer:pal1:sync-inventory", "好友小助手", "[好友边牧来信 · 来自 好友小助手(pal1)]\n同步一份清单状态", "", "", "msg-1")
	tPeerQueued.Entry = peerEntry.ID

	// Ignored trigger.
	tIgnored := sp.ingestLocked("chat", mainThread, "you", "已忽略的历史消息", "", "", "")
	tIgnored.Status = "ignored"
	sp.mu.Unlock()

	// 1) Guessed/undelivered queued peer trigger with unrelated --topic: MUST reject --re and never leak peer Ref.
	reply1, warn1 := sp.ReplyWithTopic(mainThread, "已汇总三项异常的恢复路径。", tPeerQueued.ID, nil, false, nil, SourceMeta{}, false, "恢复与异常复盘")
	if reply1.Re != nil {
		t.Fatalf("undelivered queued trigger must not attach Re, got %+v", reply1.Re)
	}
	if reply1.Ref != "" {
		t.Fatalf("rejected peer --re must not leak peer Ref, got %q", reply1.Ref)
	}
	if reply1.Topic != "恢复与异常复盘" {
		t.Fatalf("reply1 topic = %q, want 恢复与异常复盘", reply1.Topic)
	}
	if !strings.Contains(warn1, "still queued") {
		t.Fatalf("expected queued-trigger warning, got %q", warn1)
	}

	// 2) Even if the peer trigger WAS delivered, attaching it to an unrelated existing --topic MUST be rejected.
	sp.mu.Lock()
	tPeerQueued.Status = "delivered"
	sp.mu.Unlock()
	reply2, warn2 := sp.ReplyWithTopic(mainThread, "继续补充恢复复盘结论。", tPeerQueued.ID, nil, false, nil, SourceMeta{}, false, "恢复与异常复盘")
	if reply2.Re != nil || reply2.Ref != "" {
		t.Fatalf("cross-topic peer --re must be rejected even when delivered: Re=%+v Ref=%q", reply2.Re, reply2.Ref)
	}
	if !strings.Contains(warn2, "conflicts with existing --topic") {
		t.Fatalf("expected cross-topic conflict warning, got %q", warn2)
	}

	// 3) Delivered peer trigger with a brand-new topic title MUST succeed cleanly.
	reply3, warn3 := sp.ReplyWithTopic(mainThread, "收到好友小助手同步的清单，建议记入笔记。", tPeerQueued.ID, nil, false, nil, SourceMeta{}, false, "清单同步核对")
	if reply3.Re == nil || reply3.Ref != "peer:pal1:sync-inventory" || warn3 != "" {
		t.Fatalf("valid delivered peer reply with new topic failed: Re=%+v Ref=%q warn=%q", reply3.Re, reply3.Ref, warn3)
	}

	// 4) Delivered peer trigger continuing its own peer topic MUST succeed cleanly.
	reply4, warn4 := sp.ReplyWithTopic(mainThread, "已记入清单同步笔记。", tPeerQueued.ID, nil, false, nil, SourceMeta{}, false, "清单同步核对")
	if reply4.Re == nil || reply4.Ref != "peer:pal1:sync-inventory" || warn4 != "" {
		t.Fatalf("valid delivered peer reply continuing same peer topic failed: Re=%+v Ref=%q warn=%q", reply4.Re, reply4.Ref, warn4)
	}

	// 5) Ignored trigger MUST always be rejected.
	reply5, warn5 := sp.ReplyWithTopic(mainThread, "回复测试", tIgnored.ID, nil, false, nil, SourceMeta{}, false, "")
	if reply5.Re != nil || !strings.Contains(warn5, "ignored") {
		t.Fatalf("ignored trigger must be rejected: Re=%+v warn=%q", reply5.Re, warn5)
	}

	// 6) In-flight routerDelivering queued trigger MUST be allowed.
	sp.mu.Lock()
	tInFlight := sp.ingestLocked("chat", mainThread, "you", "正在投递中的人类问题", "", "", "")
	sp.routerDelivering = map[string]bool{tInFlight.ID: true}
	sp.mu.Unlock()
	reply6, warn6 := sp.ReplyWithTopic(mainThread, "立刻答复。", tInFlight.ID, nil, false, nil, SourceMeta{}, false, "")
	if reply6.Re == nil || warn6 != "" {
		t.Fatalf("in-flight delivering trigger should be allowed: Re=%+v warn=%q", reply6.Re, warn6)
	}
}

func TestWorkerGCAutoSleepHumanCopy(t *testing.T) {
	resetHistoryForTest(t)
	now := time.Now().UTC().Truncate(time.Second)

	// Soft-cap memory release (LRU) + idle timeout + startup fault hibernate silently in chat:main
	// while still archiving resumable sessions, marking state ended, and waking SSE subscribers.
	mac := &gcMockNode{panes: []gcMockPane{
		{name: "mem-1", paneID: "m1:p1", wsID: "m1", kind: "claude", status: "idle", sess: "s1", screen: "> "},
		{name: "mem-2", paneID: "m2:p1", wsID: "m2", kind: "claude", status: "idle", sess: "s2", screen: "> "},
		{name: "idle-1", paneID: "m3:p1", wsID: "m3", kind: "claude", status: "idle", sess: "s3", screen: "> "},
		{name: "fault-1", paneID: "m4:p1", wsID: "m4", kind: "", status: "idle", sess: "", screen: ""},
	}}
	srv, sp := newWorkerGCTestEnv(t, mac, nil)
	sp.st.Settings.WorkerMaxLivePerMachine = 1
	idle60 := now.Add(-60 * time.Minute)
	idle50 := now.Add(-50 * time.Minute)
	idle150 := now.Add(-150 * time.Minute)
	faultAt := now.Add(-35 * time.Minute)
	sp.st.Workers["mem-1"] = &Worker{Name: "mem-1", Kind: "claude", CreatedBy: routerName, Thread: mainThread, PaneID: "m1:p1", WorkspaceID: "m1", Status: "idle", Session: "s1", IdleSince: &idle60, CreatedAt: idle60}
	sp.st.Workers["mem-2"] = &Worker{Name: "mem-2", Kind: "claude", CreatedBy: routerName, Thread: mainThread, PaneID: "m2:p1", WorkspaceID: "m2", Status: "idle", Session: "s2", IdleSince: &idle50, CreatedAt: idle50}
	sp.st.Workers["idle-1"] = &Worker{Name: "idle-1", Kind: "claude", CreatedBy: routerName, Thread: mainThread, PaneID: "m3:p1", WorkspaceID: "m3", Status: "idle", Session: "s3", IdleSince: &idle150, CreatedAt: idle150}
	sp.st.Workers["fault-1"] = &Worker{Name: "fault-1", Kind: "claude", CreatedBy: routerName, Thread: mainThread, PaneID: "m4:p1", WorkspaceID: "m4", Status: "idle", StartupFailed: true, IdleSince: &faultAt, CreatedAt: faultAt}

	subCh, unsub := sp.subscribe()
	defer unsub()

	ctx := context.Background()
	totalClosed := 0
	for i := 0; i < 2; i++ {
		live, answered, _ := sp.liveAgentsWithStatus(ctx)
		totalClosed += sp.runWorkerGCSweep(ctx, live, answered, now)
	}
	if totalClosed < 3 {
		t.Fatalf("runWorkerGCSweep total closed = %d, want >= 3", totalClosed)
	}

	// Main chat timeline must stay silent: zero "已自动休眠" event rows.
	for _, e := range sp.st.Entries {
		if e.Role == "event" && strings.Contains(e.Text, "已自动休眠") {
			t.Fatalf("auto-hibernation must stay silent in chat:main, got event: %+v", e)
		}
	}
	// SSE subscribers must still be woken so sidebar/drawer reflect ended workers immediately.
	select {
	case <-subCh:
	default:
		t.Fatalf("expected SSE wakeup after silent auto-hibernation")
	}
	// Ended state + archive metadata preserved for resumable workers; startup fault marked failed without archive.
	for _, name := range []string{"mem-1", "idle-1"} {
		w := sp.st.Workers[name]
		if w == nil || !w.Ended || w.Status != "idle" || w.Hibernating || w.PaneID != "" {
			t.Fatalf("worker %s state = %+v, want ended/idle with cleared pane", name, w)
		}
		if arch := srv.findEndedByName(name); arch == nil || arch.Reason != "hibernated" || arch.Session == "" {
			t.Fatalf("resumable worker %s missing archived hibernated session: %+v", name, arch)
		}
	}
	if fw := sp.st.Workers["fault-1"]; fw == nil || !fw.Ended || fw.Status != "failed" || fw.PaneID != "" {
		t.Fatalf("fault-1 state = %+v, want ended/failed with cleared pane", fw)
	}
	if arch := srv.findEndedByName("fault-1"); arch != nil {
		t.Fatalf("fault-1 without session must not be archived: %+v", arch)
	}
	if keep := sp.st.Workers["mem-2"]; keep == nil || keep.Ended {
		t.Fatalf("mem-2 should remain active within soft cap, got %+v", keep)
	}
}

func TestThreadDrawerNotesHandoffColorAndZeroMidGlideReflowJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	script := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);
const assert = require("assert");
const { readWebAppJS, readWebAppThreadJS, readWebAppCSS } = require(path.resolve("scripts/web-bundle.cjs"));

const css = readWebAppCSS(path.resolve("."));
// 1) Color block & sticky table surface parity CSS contracts
assert.ok(css.includes("linear-gradient(to right, var(--md-table-bg, var(--bg)), transparent)"), "table left fade must honor --md-table-bg");
assert.ok(css.includes("linear-gradient(to left, var(--md-table-bg, var(--bg)) 22%, transparent)"), "table right fade must honor --md-table-bg");
assert.ok(css.includes(".td-node:not(.is-branch):hover {\n  --md-table-bg: color-mix(in oklab, var(--bg-2) 65%, var(--bg));"), "drawer node hover must pass --md-table-bg");
assert.ok(css.includes(".td-node.is-branch:hover { --md-table-bg: color-mix(in oklab, var(--bg-2) 65%, var(--bg)); }"), "branch node hover must pass --md-table-bg");
const focusIdx = css.indexOf(".td-node.is-focused::after {");
assert.ok(focusIdx >= 0, ".td-node.is-focused::after must exist");
const focusBlock = css.slice(focusIdx, css.indexOf("}", focusIdx));
assert.ok(!focusBlock.includes("var(--attn)"), ".td-node.is-focused::after must not flood warm peach --attn");
assert.ok(focusBlock.includes("z-index: 3"), ".td-node.is-focused::after must paint cleanly over table surfaces");
assert.ok(css.includes(".app.has-thread #v-calico .viewer"), "thread drawer dims main viewer cleanly");
const scrollIdx = css.indexOf(".md-table-vp.is-scrollable thead th:first-child");
const scrollBlock = css.slice(scrollIdx, css.indexOf("}", scrollIdx));
assert.ok(scrollBlock.includes("background: transparent;"), "unscrolled sticky th:first-child must stay transparent");
const canLIdx = css.indexOf(".md-table-vp.can-scroll-l thead th:first-child");
const canLBlock = css.slice(canLIdx, css.indexOf("}", canLIdx));
assert.ok(canLBlock.includes("background: var(--md-table-bg, var(--bg));"), "horizontally scrolled sticky th:first-child must inherit --md-table-bg");

// 2) Runtime VM check: opening a 45-msg table-heavy topic directly from wide #notes-pane
//    must clear #notes-pane immediately (.no-notes-anim), cold-slice Frame 0 to <= 4 rows,
//    trigger 0 mid-glide focus layout reads, apply .is-focused after glide settles, and hydrate all 45 rows.
let src = readWebAppJS(path.resolve("."));
const threadSrc = readWebAppThreadJS(path.resolve("."));
const i18nSrc = fs.readFileSync(path.resolve("web/i18n.js"), "utf8");
const hook = '\n;window.__T = { setSup(v){ sup = Object.assign(sup, v); }, setState(v){ state = Object.assign(state, v); }, setView(v){ view = v; }, setUnifiedDrawerWide, openThreadDrawer, syncNotebookVisibility, isLayoutGliding, getTdLastCount(){ return tdLastCount; }, getNotesOpen(){ return notesOpen; } };\n';
src = src.replace(/boot\(\);\s*\n\}\)\(\);\s*$/, hook + "})();\n");

let mockNow = 1000;
let nextRaf = 1;
const rafQueue = [];
let nextTimer = 1;
const timers = [];
const els = new Map();
let midGlideRectReads = 0;

function makeClassList(el) {
  const s = new Set();
  return {
    add(...xs) { xs.forEach((x) => x && s.add(x)); },
    remove(...xs) { xs.forEach((x) => s.delete(x)); },
    toggle(x, f) { if (f === undefined) { if (s.has(x)) { s.delete(x); return false; } s.add(x); return true; } if (f) s.add(x); else s.delete(x); return !!f; },
    contains(x) { return s.has(x); },
  };
}
function makeEl(id, tag = "DIV") {
  const el = {
    id, tagName: tag, hidden: false, style: { setProperty(k,v){ this[k]=v; }, removeProperty(k){ delete this[k]; } },
    dataset: {}, children: [], attrs: {},
    scrollTop: 0, scrollHeight: 1600, clientHeight: 800, clientWidth: 680, offsetWidth: 680,
    classList: null,
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {}, focus() {}, blur() {},
    setAttribute(k, v) { this.attrs[k] = String(v); },
    getAttribute(k) { return this.attrs[k] ?? null; },
    removeAttribute(k) { delete this.attrs[k]; },
    appendChild(c) { c.parentNode = this; this.children.push(c); return c; },
    append(...xs) { xs.forEach((x) => { if (x && typeof x === "object") this.appendChild(x); }); },
    prepend(...xs) { xs.reverse().forEach((x) => { if (x && typeof x === "object") { x.parentNode = this; this.children.unshift(x); } }); },
    insertBefore(c, ref) { c.parentNode = this; const i = this.children.indexOf(ref); if (i < 0) this.children.push(c); else this.children.splice(i, 0, c); return c; },
    remove() { if (this.parentNode) { const i = this.parentNode.children.indexOf(this); if (i >= 0) this.parentNode.children.splice(i, 1); } },
    replaceChildren(...xs) { this.children = []; xs.forEach((x) => this.appendChild(x)); },
    contains(o) { return o === this || this.children.some((c) => c.contains?.(o)); },
    get childElementCount() { return this.children.length; },
    get firstChild() { return this.children[0] || null; },
    get firstElementChild() { return this.children[0] || null; },
    set innerHTML(html) {
      this._html = String(html || "");
      this.children = [];
      const re = /data-td-id="([^"]+)"/g;
      let m;
      while ((m = re.exec(this._html))) {
        const n = makeEl("", "ARTICLE");
        n.classList.add("td-node");
        n.dataset.tdId = m[1];
        this.appendChild(n);
      }
    },
    get innerHTML() { return this._html || ""; },
    querySelector(sel) {
      const m = sel.match(/data-td-id="([^"]+)"/);
      if (m) return this.children.find((c) => c.dataset?.tdId === m[1]) || null;
      return getEl(this.id + " " + sel);
    },
    querySelectorAll(sel) {
      if (sel.includes(".is-focused")) return this.children.filter((c) => c.classList.contains("is-focused"));
      if (sel.includes(".td-node")) return this.children.filter((c) => c.classList.contains("td-node"));
      return [];
    },
    getBoundingClientRect() {
      if (ctx.__T && ctx.__T.isLayoutGliding() && (this.id === "td-body" || this.classList.contains("td-node"))) {
        midGlideRectReads++;
      }
      return { left: 0, top: 0, right: 680, bottom: 800, width: 680, height: 800 };
    },
  };
  el.classList = makeClassList(el);
  if (id) els.set("#" + id, el);
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
function getEl(sel) {
  if (els.has(sel)) return els.get(sel);
  const id = sel.startsWith("#") ? sel.slice(1) : "";
  const el = makeEl(id);
  els.set(sel, el);
  return el;
}
const appEl = getEl("#app");
const vCalico = getEl("#v-calico");
const notesPane = getEl("#notes-pane");
notesPane.classList.add("is-hidden");
const tdDrawer = getEl("#thread-drawer");
tdDrawer.hidden = true;
const tdBody = getEl("#td-body");
const tdList = getEl("#td-list");

const ctx = {
  console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Promise, Error, TypeError, URL, URLSearchParams, Intl,
  performance: { now: () => mockNow },
  innerWidth: 1920, innerHeight: 1000,
  visualViewport: { height: 1000, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController, DOMException,
  crypto: { randomUUID: () => "drawer-handoff-uuid" },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  matchMedia: (q) => ({
    matches: q.includes("min-width: 1281px") || q.includes("min-width: 1360px") || q.includes("hover: hover") || q.includes("pointer: fine"),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  }),
  getComputedStyle: () => ({ paddingLeft: "0px", paddingRight: "0px", width: "280px", getPropertyValue: (k) => (k === "--col" ? "840px" : "") }),
  localStorage: { _m: new Map(), getItem(k){ return this._m.has(k) ? this._m.get(k) : null; }, setItem(k,v){ this._m.set(k, String(v)); }, removeItem(k){ this._m.delete(k); } },
  sessionStorage: { getItem(){ return null; }, setItem(){}, removeItem(){} },
  history: { replaceState(){}, pushState(){} },
  location: { hash: "#/calico", pathname: "/", search: "", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico" },
  navigator: { clipboard: { writeText: async () => {} } },
  fetch: async () => ({ ok: true, json: async () => ({}) }),
  requestAnimationFrame(fn) { const id = nextRaf++; rafQueue.push({ id, fn }); return id; },
  cancelAnimationFrame(id) { const i = rafQueue.findIndex((r) => r.id === id); if (i >= 0) rafQueue.splice(i, 1); },
  setTimeout(fn, ms = 0) { const id = nextTimer++; timers.push({ id, fn, at: mockNow + Math.max(0, ms) }); return id; },
  clearTimeout(id) { const i = timers.findIndex((t) => t.id === id); if (i >= 0) timers.splice(i, 1); },
  setInterval: () => 1, clearInterval() {},
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  document: {
    hidden: false, activeElement: null,
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    head: makeEl("head", "HEAD"),
    querySelector: (s) => getEl(s),
    querySelectorAll: () => [],
    getElementById: (id) => getEl("#" + id),
    createElement: (tag) => makeEl("", tag.toUpperCase()),
    createDocumentFragment: () => makeEl("", "FRAG"),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  },
  EventSource: class { close(){} addEventListener(){} },
  MutationObserver: class { observe(){} disconnect(){} },
  IntersectionObserver: class { observe(){} unobserve(){} disconnect(){} },
  ResizeObserver: class { observe(){} unobserve(){} disconnect(){} },
};
ctx.window = ctx;
ctx.globalThis = ctx;
ctx.self = ctx;
vm.createContext(ctx);
vm.runInContext(i18nSrc, ctx);
topicFixture.install(ctx);
vm.runInContext(topicFixture.instrument(src), ctx);
vm.runInContext(threadSrc, ctx, { filename: "web/app-thread.js" });
ctx.__T.setState({ agents: [], shells: [], machines: [] });

const T = ctx.__T;
T.setView("calico");
T.setUnifiedDrawerWide(true);

// Seed a 45-message topic with wide Markdown tables.
const entries = [];
const tableMd = "Summary:\n\n| Service | Region | Latency | Status | Owner | Notes | Updated |\n| --- | --- | --- | --- | --- | --- | --- |\n| api-gw | us-east | 14ms | ok | core | healthy | today |\n";
entries.push({ id: "e1", role: "calico", topic: "性能与色块复盘", text: tableMd, at: "2026-12-04T10:00:00Z" });
for (let i = 2; i <= 45; i++) {
  entries.push({
    id: "e" + i,
    role: i % 2 === 0 ? "user" : "calico",
    topic: "性能与色块复盘",
    text: i % 2 === 0 ? ("跟进第 " + i + " 条") : (tableMd + "详情 #" + i),
    at: "2026-12-04T10:" + String(i % 60).padStart(2, "0") + ":00Z",
    re: { entry: "e" + (i - 1), who: "Calico", text: "prev" },
  });
}
T.setSup({ entries, workers: [] });

// Open wide #notes-pane first, then click directly into the 45-msg topic drawer.
T.syncNotebookVisibility({ immediate: true });
assert.equal(T.getNotesOpen(), true, "wide #notes-pane must start open");

T.openThreadDrawer("e1", "e1", "e1");
assert.equal(T.isLayoutGliding(), true, "desktop open from #notes-pane must run synchronized desktop drawer glide");
assert.equal(vCalico.classList.contains("no-notes-anim"), true, "switching from wide #notes-pane to thread drawer must clear #notes-pane immediately without transition collision");
assert.ok(T.getTdLastCount() <= 4, "45-msg table-heavy topic must cold-slice Frame 0 to <= 4 rows, got " + T.getTdLastCount());

// Pump rAF + timers to verify glide settles and chunked 45-msg backfill mounts all rows.
for (let k = 0; k < 60; k++) {
  mockNow += 20;
  const batch = rafQueue.splice(0);
  for (const r of batch) r.fn(mockNow);
  if (!timers.length && !rafQueue.length) break;
  if (timers.length) {
    timers.sort((a, b) => a.at - b.at);
    if (timers[0].at <= mockNow || !rafQueue.length) {
      const t = timers.shift();
      if (t.at > mockNow) mockNow = t.at;
      t.fn();
    }
  }
}
assert.equal(T.isLayoutGliding(), false, "desktop drawer glide clears cleanly after settle");
assert.equal(T.getTdLastCount(), 45, "chunked backfill must mount all 45 messages, got " + T.getTdLastCount());
console.log("OK: drawer color parity, #notes-pane immediate handoff, <=4 cold slice, synchronized glide, 45/45 backfill");
`
	out, err := runTopicNodeScript(t, root, script)
	if err != nil {
		t.Fatalf("drawer JS/CSS regression test failed: %v\n%s", err, string(out))
	}
}

func TestWorkerErrorDetectsGenericACPRPCAndMissingLLMConfig(t *testing.T) {
	t.Parallel()

	// 1) ACP bridge screen error with JSON-RPC -32000 & missing LLM config must be caught as non-retryable error (never silently "done").
	acpScreen1 := "⚠ Error: rpc error -32000: Internal error (agent \"demo-agent\" has no LLM config)\n\n❯ "
	if got := agentStopLine(acpScreen1, ""); got == "" {
		t.Fatal("agentStopLine missed ACP rpc error -32000 / has no LLM config")
	} else if c := classifyWorkerAPIError(got); c.Retryable {
		t.Fatalf("missing LLM config error must be non-retryable, got %+v", c)
	}

	// 2) Generic unconfigured provider message in screen or summary must also be caught as non-retryable error.
	acpScreen2 := "⚠ Error: rpc error -32000: no provider is configured\n\n❯ "
	if got := agentStopLine(acpScreen2, ""); got == "" {
		t.Fatal("agentStopLine missed ACP no provider is configured error")
	} else if c := classifyWorkerAPIError(got); c.Retryable {
		t.Fatalf("no provider is configured error must be non-retryable, got %+v", c)
	}
	if got := workerSummaryError("no provider is configured for this session"); got == "" {
		t.Fatal("workerSummaryError missed bare 'no provider is configured'")
	}
	if got := workerSummaryError("rpc error -32000: server error"); got == "" {
		t.Fatal("workerSummaryError missed bare 'rpc error -32000'")
	}

	// 3) Router fatal error scanner also catches missing LLM/provider config.
	if !isAgentErrLine("⚠ Error: rpc error -32000: no provider is configured") {
		t.Fatal("isAgentErrLine must match generic ACP rpc error -32000 / no provider is configured")
	}
	if !isAgentErrLine("has no LLM config") {
		t.Fatal("isAgentErrLine must match 'has no LLM config'")
	}
}

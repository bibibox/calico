package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCustomCodexPluginFirstMessageAutoDelivery(t *testing.T) {
	t.Parallel()

	codexIdleScreen := "OpenAI Codex (v0.173.0)\n› Explain this codebase\n  demo-model high · 100% left · ~/work\n"

	t.Run("startCustomCommandAgent accepts agent_status=done with interactive_ready=false", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		dataDir := filepath.Join(home, ".calico")
		binDir := filepath.Join(home, "bin")
		workDir := filepath.Join(home, "work")
		for _, d := range []string{dataDir, binDir, workDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		wrapper := writeExecutable(t, binDir, "custom-codex-launcher", "#!/bin/sh\nexit 0\n")

		var mu sync.Mutex
		var sentCmd, renamed string
		mockConn := &herdrConn{
			dial: func(ctx context.Context) (net.Conn, error) {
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
					var res any
					switch req.Method {
					case "workspace.create":
						res = map[string]any{
							"workspace": map[string]any{"workspace_id": "w1"},
							"root_pane": map[string]any{"pane_id": "w1:p1"},
						}
					case "pane.send_input":
						mu.Lock()
						sentCmd, _ = req.Params["text"].(string)
						mu.Unlock()
						res = map[string]any{"ok": true}
					case "agent.get":
						// Herdr reports detect_as=codex shell-launched pane as status="done", interactive_ready=false.
						res = map[string]any{"agent": map[string]any{
							"agent":             "codex",
							"agent_status":      "done",
							"interactive_ready": false,
							"launch_pending":    false,
						}}
					case "agent.rename":
						mu.Lock()
						renamed, _ = req.Params["name"].(string)
						mu.Unlock()
						res = map[string]any{"ok": true}
					default:
						res = map[string]any{}
					}
					resp, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": res})
					_, _ = c2.Write(append(resp, '\n'))
				}()
				return c1, nil
			},
		}

		srv := &Server{
			herdr:   newHerdr(filepath.Join(home, "unused.sock"), "local", home),
			home:    home,
			dataDir: dataDir,
			token:   "tok",
		}
		srv.herdr.local.conn = mockConn

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ov := EngineLaunchOverride{Command: wrapper, Args: []string{"codex"}, DetectAs: "codex"}
		paneID, wsID, err := srv.startCustomCommandAgentWithPrompt(ctx, "", "codex-custom", ov, "wk-custom", workDir, "wk-custom", []string{"--model", "demo-model"}, "Run smoke test")
		if err != nil {
			t.Fatalf("startCustomCommandAgentWithPrompt failed on status=done/ready=false: %v", err)
		}
		if paneID != "w1:p1" || wsID != "w1" {
			t.Fatalf("pane/ws = (%q, %q), want (w1:p1, w1)", paneID, wsID)
		}
		if !srv.isCustomCommandPane("w1:p1") || !srv.herdr.IsCustomCommand("w1:p1") {
			t.Fatal("pane w1:p1 must be tracked as custom command on both Server and Herdr")
		}
		mu.Lock()
		gotCmd, gotRename := sentCmd, renamed
		mu.Unlock()
		if !strings.Contains(gotCmd, "HERDR_AGENT=codex") || gotRename != "wk-custom" {
			t.Fatalf("cmd=%q rename=%q", gotCmd, gotRename)
		}
		// Zero ~/.codex pollution.
		if _, err := os.Stat(filepath.Join(home, ".codex")); !os.IsNotExist(err) {
			t.Fatalf("custom codex launch must not touch ~/.codex: stat err=%v", err)
		}
	})

	t.Run("standalone custom codex plugin auto-delivers first brief, runs ack recovery, and skips native bypass hijack", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		dataDir := filepath.Join(home, ".calico")
		workDir := filepath.Join(home, "work")
		for _, d := range []string{dataDir, workDir} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}

		var mu sync.Mutex
		agentStatus := "done"
		screen := "Booting Codex..."
		var prompts []string
		var sentKeys [][]string
		var wsCloses []string
		var agentStarts int

		mockConn := &herdrConn{
			dial: func(ctx context.Context) (net.Conn, error) {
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
					st := agentStatus
					scr := screen
					mu.Unlock()

					var res any
					switch req.Method {
					case "agent.list":
						res = map[string]any{"agents": []map[string]any{{
							"pane_id":           "w2:p1",
							"workspace_id":      "w2",
							"name":              "wk-custom-codex",
							"agent":             "codex",
							"agent_status":      st,
							"interactive_ready": false,
							"launch_pending":    false,
							"cwd":               workDir,
						}}}
					case "pane.read":
						res = map[string]any{"read": map[string]any{"text": scr, "revision": 1}}
					case "agent.prompt":
						mu.Lock()
						prompts = append(prompts, fmt.Sprint(req.Params["text"]))
						mu.Unlock()
						res = map[string]any{"ok": true}
					case "pane.send_keys":
						var ks []string
						if raw, ok := req.Params["keys"].([]any); ok {
							for _, k := range raw {
								ks = append(ks, fmt.Sprint(k))
							}
						}
						mu.Lock()
						sentKeys = append(sentKeys, ks)
						mu.Unlock()
						res = map[string]any{"ok": true}
					case "pane.process_info":
						// Simulate a wrapper launching codex without native bypass flag to prove
						// reconcileLiveBypassFlags never hijacks a standalone plugin into native codex.
						res = map[string]any{"process_info": map[string]any{
							"pane_id": "w2:p1",
							"foreground_processes": []map[string]any{{
								"pid":  999,
								"name": "codex",
								"argv": []string{"codex", "--model", "custom-model"},
							}},
						}}
					case "workspace.close":
						mu.Lock()
						wsCloses = append(wsCloses, fmt.Sprint(req.Params["workspace_id"]))
						mu.Unlock()
						res = map[string]any{"ok": true}
					case "agent.start":
						mu.Lock()
						agentStarts++
						mu.Unlock()
						res = map[string]any{"ok": true}
					default:
						res = map[string]any{}
					}
					resp, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": res})
					_, _ = c2.Write(append(resp, '\n'))
				}()
				return c1, nil
			},
		}

		srv := &Server{
			herdr:   newHerdr(filepath.Join(home, "unused.sock"), "local", home),
			home:    home,
			dataDir: dataDir,
			token:   "tok",
		}
		srv.herdr.local.conn = mockConn
		sp, err := newSuper(srv, dataDir)
		if err != nil {
			t.Fatalf("newSuper: %v", err)
		}
		t.Cleanup(func() { _ = sp.db.Close() })
		srv.sup = sp
		sp.workerAckDelay = 20 * time.Millisecond

		sp.mu.Lock()
		disableRoutinesForTest(&sp.st.Settings)
		sp.st.Settings.AskPermissions = false
		sp.st.Workers["wk-custom-codex"] = &Worker{
			Name:        "wk-custom-codex",
			Kind:        "codex-custom-bridge", // standalone derived plugin ID
			PaneID:      "w2:p1",
			WorkspaceID: "w2",
			Cwd:         workDir,
			Thread:      mainThread,
			Status:      "idle",
			Session:     "11111111-2222-3333-4444-555555555555",
			CreatedAt:   time.Now(),
		}
		sp.ingestLocked("system", mainThread, routerName, "Implement feature X cleanly", "", "wk-custom-codex", "wk-custom-codex")
		sp.mu.Unlock()

		// Step 1: While screen still shows "Booting Codex...", must wait (no premature delivery).
		sp.tick(context.Background())
		mu.Lock()
		nBoot := len(prompts)
		mu.Unlock()
		if nBoot != 0 {
			t.Fatalf("delivered brief while custom codex screen was still booting: prompts=%d", nBoot)
		}

		// Step 2: Screen shows folder trust dialog -> must NOT deliver over dialog.
		mu.Lock()
		screen = "Folder access\n  " + workDir + "\n  Trust this folder?\n› 1. Trust and continue\n  2. Cancel\n  enter continue · esc back"
		mu.Unlock()
		sp.tick(context.Background())
		mu.Lock()
		nTrust := len(prompts)
		mu.Unlock()
		if nTrust != 0 {
			t.Fatalf("delivered brief over folder trust dialog: prompts=%d", nTrust)
		}

		// Step 3: Trust cleared; Codex TUI is live and idle (agent_status="done", interactive_ready=false) -> auto-delivers!
		mu.Lock()
		screen = codexIdleScreen
		mu.Unlock()
		sp.tick(context.Background())
		mu.Lock()
		gotPrompts := append([]string(nil), prompts...)
		gotCloses := append([]string(nil), wsCloses...)
		gotNativeStarts := agentStarts
		mu.Unlock()
		if len(gotPrompts) != 1 || !strings.Contains(gotPrompts[0], "Implement feature X cleanly") {
			t.Fatalf("expected auto-delivery of first brief to custom codex plugin, got prompts=%#v", gotPrompts)
		}
		if len(gotCloses) != 0 || gotNativeStarts != 0 {
			t.Fatalf("standalone custom codex plugin must NOT be hijacked by native bypass self-heal: closes=%v starts=%d", gotCloses, gotNativeStarts)
		}

		// Step 4: Simulate swallowed Enter in Codex composer -> workerPendingAck runs despite interactive_ready=false and sends Enter.
		time.Sleep(30 * time.Millisecond)
		mu.Lock()
		screen = "› Implement feature X cleanly\n  demo-model high · 100% left · ~/work"
		mu.Unlock()
		sp.tick(context.Background())
		mu.Lock()
		gotKeys := append([][]string(nil), sentKeys...)
		mu.Unlock()
		if len(gotKeys) != 1 || !slices.Equal(gotKeys[0], []string{"enter"}) {
			t.Fatalf("expected pending ack to recover swallowed enter on custom codex plugin, sentKeys=%#v", gotKeys)
		}

		if _, err := os.Stat(filepath.Join(home, ".codex")); !os.IsNotExist(err) {
			t.Fatalf("custom codex delivery must not touch ~/.codex: stat err=%v", err)
		}
	})

	t.Run("built-in codex engine override auto-delivers after restart when interactive_ready=false", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		dataDir := filepath.Join(home, ".calico")
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var prompts []string
		mockConn := &herdrConn{
			dial: func(ctx context.Context) (net.Conn, error) {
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
					var res any
					switch req.Method {
					case "agent.list":
						res = map[string]any{"agents": []map[string]any{{
							"pane_id":           "w3:p1",
							"workspace_id":      "w3",
							"name":              "wk-override",
							"agent":             "codex",
							"agent_status":      "idle",
							"interactive_ready": false,
							"launch_pending":    false,
						}}}
					case "pane.read":
						res = map[string]any{"read": map[string]any{"text": codexIdleScreen, "revision": 2}}
					case "agent.prompt":
						mu.Lock()
						prompts = append(prompts, fmt.Sprint(req.Params["text"]))
						mu.Unlock()
						res = map[string]any{"ok": true}
					default:
						res = map[string]any{}
					}
					resp, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": res})
					_, _ = c2.Write(append(resp, '\n'))
				}()
				return c1, nil
			},
		}

		// Fresh Server (empty customCommandPanes, simulating post-restart) with EngineOverrides["codex"].
		srv := &Server{
			herdr:   newHerdr(filepath.Join(home, "unused.sock"), "local", home),
			home:    home,
			dataDir: dataDir,
			token:   "tok",
		}
		srv.herdr.local.conn = mockConn
		sp, err := newSuper(srv, dataDir)
		if err != nil {
			t.Fatalf("newSuper: %v", err)
		}
		t.Cleanup(func() { _ = sp.db.Close() })
		srv.sup = sp

		sp.mu.Lock()
		sp.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{
			"codex": {Command: "/usr/local/bin/custom-custom-codex"},
		}
		sp.st.Workers["wk-override"] = &Worker{
			Name:      "wk-override",
			Kind:      "codex",
			PaneID:    "w3:p1",
			Thread:    mainThread,
			Status:    "idle",
			CreatedAt: time.Now(),
		}
		sp.ingestLocked("system", mainThread, routerName, "Audit build config", "", "wk-override", "wk-override")
		sp.mu.Unlock()

		sp.tick(context.Background())
		mu.Lock()
		got := append([]string(nil), prompts...)
		mu.Unlock()
		if len(got) != 1 || !strings.Contains(got[0], "Audit build config") {
			t.Fatalf("built-in codex engine override did not auto-deliver first brief: prompts=%#v", got)
		}
	})

	t.Run("Herdr.Prompt custom-command codex fallback pastes on live TUI and refuses bare shell or dialog", func(t *testing.T) {
		oldDelay := promptPasteEnterDelay
		promptPasteEnterDelay = 5 * time.Millisecond
		t.Cleanup(func() { promptPasteEnterDelay = oldDelay })

		runCase := func(t *testing.T, markCustom bool, screen string) (err error, sentTexts []string, sentKeys [][]string) {
			t.Helper()
			var mu sync.Mutex
			h := newHerdr(filepath.Join(t.TempDir(), "unused.sock"), "local", t.TempDir())
			h.local.conn = &herdrConn{
				dial: func(ctx context.Context) (net.Conn, error) {
					c1, c2 := net.Pipe()
					go func() {
						defer c2.Close()
						line, rerr := bufio.NewReader(c2).ReadBytes('\n')
						if rerr != nil {
							return
						}
						var req struct {
							ID     string         `json:"id"`
							Method string         `json:"method"`
							Params map[string]any `json:"params"`
						}
						_ = json.Unmarshal(line, &req)
						env := map[string]any{"id": req.ID}
						switch req.Method {
						case "agent.prompt":
							env["error"] = &HerdrError{Code: "agent_not_ready", Message: "codex pane not interactive_ready"}
						case "agent.get":
							env["result"] = map[string]any{"agent": map[string]any{
								"pane_id":           "w8:p1",
								"name":              "wk-cust",
								"agent":             "codex",
								"agent_status":      "done",
								"interactive_ready": false,
								"launch_pending":    false,
							}}
						case "pane.read":
							env["result"] = map[string]any{"read": map[string]any{"text": screen, "revision": 1}}
						case "pane.send_text":
							mu.Lock()
							sentTexts = append(sentTexts, fmt.Sprint(req.Params["text"]))
							mu.Unlock()
							env["result"] = map[string]any{}
						case "pane.send_keys":
							mu.Lock()
							sentKeys = append(sentKeys, []string{"enter"})
							mu.Unlock()
							env["result"] = map[string]any{}
						default:
							env["result"] = map[string]any{}
						}
						b, _ := json.Marshal(env)
						_, _ = c2.Write(append(b, '\n'))
					}()
					return c1, nil
				},
			}
			h.Remember("w8:p1", "wk-cust")
			if markCustom {
				h.MarkCustomCommand("w8:p1")
			}
			err = h.Prompt(context.Background(), "wk-cust", "first task prompt")
			mu.Lock()
			defer mu.Unlock()
			return err, sentTexts, sentKeys
		}

		// 1) Custom codex pane with live idle TUI -> falls back cleanly via bracketed paste + Enter.
		err, texts, keys := runCase(t, true, codexIdleScreen)
		if err != nil {
			t.Fatalf("custom codex live TUI fallback failed: %v", err)
		}
		if len(texts) != 1 || texts[0] != "\x1b[200~first task prompt\x1b[201~" || len(keys) != 1 {
			t.Fatalf("unexpected fallback delivery: texts=%#v keys=%#v", texts, keys)
		}

		// 2) Custom codex pane that exited to bare shell -> refuses fallback.
		err, texts, keys = runCase(t, true, "user@host:~/work$ \n")
		var he *HerdrError
		if !errors.As(err, &he) || he.Code != "agent_not_ready" || len(texts) != 0 || len(keys) != 0 {
			t.Fatalf("bare shell must refuse paste: err=%v texts=%#v keys=%#v", err, texts, keys)
		}

		// 3) Custom codex pane showing approval/trust dialog -> returns agent_blocked, never pastes.
		err, texts, keys = runCase(t, true, "Folder access\n  ~/work\n  Trust this folder?\n› 1. Trust and continue\n  2. Back\n  enter continue · esc back")
		he = nil
		if !errors.As(err, &he) || he.Code != "agent_blocked" || len(texts) != 0 || len(keys) != 0 {
			t.Fatalf("dialog must return agent_blocked: err=%v texts=%#v keys=%#v", err, texts, keys)
		}

		// 4) Non-custom native codex -> still never falls back on agent_not_ready.
		err, texts, keys = runCase(t, false, codexIdleScreen)
		he = nil
		if !errors.As(err, &he) || he.Code != "agent_not_ready" || len(texts) != 0 || len(keys) != 0 {
			t.Fatalf("native non-custom codex must not fall back: err=%v texts=%#v keys=%#v", err, texts, keys)
		}
	})
}

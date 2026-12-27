package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHarness1222RemotePluginBypassArgOrderAndSupportsEffort(t *testing.T) {
	t.Parallel()

	remoteHome := t.TempDir()
	remoteData := filepath.Join(remoteHome, ".calico")
	remoteAgents := filepath.Join(remoteData, "agents")
	remoteBin := filepath.Join(remoteHome, "bin")
	workDir := filepath.Join(remoteHome, "repo")
	for _, d := range []string{remoteAgents, remoteBin, workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	exe := writeExecutable(t, remoteBin, "custom-tui-cli", "#!/bin/sh\nexit 0\n")
	// Plugin defines effort_flag WITHOUT a static efforts slice!
	manifest := map[string]any{
		"id":          "remote-tui",
		"label":       "Remote TUI",
		"protocol":    "tui",
		"command":     exe,
		"model_flag":  "--model",
		"effort_flag": "--reasoning",
		"bypass_args": []string{"--yolo"},
		"bypass_env":  map[string]string{"REMOTE_BYPASS_MODE": "1"},
		"detect_as":   "codex",
	}
	mb, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(remoteAgents, "remote-tui.json"), mb, 0o600); err != nil {
		t.Fatal(err)
	}

	sock := filepath.Join(t.TempDir(), "remote-node-herdr.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var cmdMu sync.Mutex
	var sentCmds []string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				sc := bufio.NewScanner(conn)
				sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
				for sc.Scan() {
					var req struct {
						ID     any            `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					if json.Unmarshal(sc.Bytes(), &req) != nil {
						continue
					}
					var res any = map[string]any{"ok": true}
					switch req.Method {
					case "workspace.create":
						res = map[string]any{
							"workspace": map[string]any{"workspace_id": "rw1"},
							"root_pane": map[string]any{"pane_id": "rw1:p1"},
						}
					case "pane.send_input", "pane.send_text":
						txt, _ := req.Params["text"].(string)
						cmdMu.Lock()
						sentCmds = append(sentCmds, txt)
						cmdMu.Unlock()
					case "agent.get":
						res = map[string]any{"agent": map[string]any{"pane_id": "rw1:p1", "agent": "codex", "agent_status": "idle"}}
					case "pane.read":
						res = map[string]any{"read": map[string]any{"text": "❯ \n"}}
					}
					resp, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": res})
					_, _ = conn.Write(append(resp, '\n'))
				}
			}(c)
		}
	}()

	remoteSrv := &Server{
		herdr:   newHerdr(sock, "remotebox", remoteHome),
		home:    remoteHome,
		dataDir: remoteData,
		node:    true,
	}
	remoteTS := httptest.NewServer(remoteSrv.NodeRoutes())
	defer remoteTS.Close()

	tunnelClient := &http.Client{
		Transport: pluginRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			u := *req.URL
			base, _ := req.URL.Parse(remoteTS.URL)
			u.Scheme = base.Scheme
			u.Host = base.Host
			out := req.Clone(req.Context())
			out.URL = &u
			out.RequestURI = ""
			return remoteTS.Client().Transport.RoundTrip(out)
		}),
	}

	hubHome := t.TempDir()
	hubData := filepath.Join(hubHome, ".calico")
	_ = os.MkdirAll(hubData, 0o700)
	hubSrv := &Server{
		herdr:   newHerdr(filepath.Join(hubHome, "unused.sock"), "hub", hubHome),
		home:    hubHome,
		dataDir: hubData,
		token:   "tok",
	}
	hubSrv.herdr.attach(&Machine{
		ID:           "node-r1",
		Name:         "buildbox",
		Home:         remoteHome,
		Online:       true,
		PluginAgents: []string{"remote-tui"},
		client:       tunnelClient,
	})

	// 1) /api/agent-plugins exposes supports_effort=true even when efforts slice is empty.
	views, err := hubSrv.remoteAgentPlugins(context.Background(), "node-r1")
	if err != nil {
		t.Fatalf("remoteAgentPlugins: %v", err)
	}
	if len(views) != 1 || views[0].SupportsEffort == nil || !*views[0].SupportsEffort || !views[0].supportsEffort() {
		t.Fatalf("expected SupportsEffort=true in AgentPluginView, got %+v", views)
	}

	// 2) launchRemoteNodeAgent with bypass=true + resume subcommand in args:
	//    must apply bypass_env and bypass_args, the resume arguments staying last.
	_, _, err = hubSrv.launchRemoteNodeAgent(context.Background(), "node-r1", "remote-tui", "wk-r1", workDir, "wk-r1",
		[]string{"resume", "sess-9"}, "m-pro", "high", true)
	if err != nil {
		t.Fatalf("launchRemoteNodeAgent bypass=true: %v", err)
	}
	cmdMu.Lock()
	cmdBypass := sentCmds[len(sentCmds)-1]
	cmdMu.Unlock()
	for _, want := range []string{"REMOTE_BYPASS_MODE=1", "resume sess-9", "--model m-pro", "--reasoning high", "--yolo"} {
		if !strings.Contains(cmdBypass, want) {
			t.Fatalf("bypass=true remote cmd %q missing %q", cmdBypass, want)
		}
	}
	if strings.Index(cmdBypass, "resume sess-9") < strings.Index(cmdBypass, "--yolo") {
		t.Fatalf("the resume arguments must stay last: %q", cmdBypass)
	}

	// 3) Legacy/manual POST /api/agents omitting bypass defaults to bypass=false (no bypass_env / bypass_args).
	legacyBody := `{"kind":"remote-tui","name":"wk-manual","cwd":"` + workDir + `","model":"m-pro","effort":"high"}`
	reqManual := httptest.NewRequest(http.MethodPost, "/api/agents", strings.NewReader(legacyBody))
	recManual := httptest.NewRecorder()
	remoteSrv.launchAgent(recManual, reqManual)
	if recManual.Code != http.StatusOK {
		t.Fatalf("manual launchAgent = %d body=%s, want 200", recManual.Code, recManual.Body.String())
	}
	cmdMu.Lock()
	cmdManual := sentCmds[len(sentCmds)-1]
	cmdMu.Unlock()
	if strings.Contains(cmdManual, "REMOTE_BYPASS_MODE") || strings.Contains(cmdManual, "--yolo") {
		t.Fatalf("default bypass=false launch must not inject bypass_env/bypass_args: %q", cmdManual)
	}

	// 4) End-to-end spawnWithOptions on remote TUI plugin preserves --effort (despite empty Efforts slice) and forwards bypass=!ask.
	hubSp := &Super{
		s:    hubSrv,
		dir:  hubData,
		st:   defaultState(hubHome),
		subs: map[chan struct{}]bool{},
	}
	hubSp.st.Settings.AskPermissions = false
	hubSrv.sup = hubSp
	wk, started, err := hubSp.spawnWithOptions("remote-tui", workDir, "check remote build", mainThread, "wk-remote-spawn", "", routerName, "node-r1", "m-pro", "high", false, "", "", "", spawnOpts{})
	if err != nil {
		t.Fatalf("spawnWithOptions remote-tui: %v", err)
	}
	select {
	case serr := <-started:
		if serr != nil {
			t.Fatalf("remote spawn failed: %v", serr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for remote spawn")
	}
	if wk.Run == nil || wk.Run[0] != "m-pro" || wk.Run[1] != "high" {
		t.Fatalf("remote plugin spawn stripped effort: wk.Run=%v, want [m-pro high]", wk.Run)
	}
	cmdMu.Lock()
	cmdSpawn := sentCmds[len(sentCmds)-1]
	cmdMu.Unlock()
	for _, want := range []string{"REMOTE_BYPASS_MODE=1", "--model m-pro", "--reasoning high", "--yolo"} {
		if !strings.Contains(cmdSpawn, want) {
			t.Fatalf("remote spawnWithOptions cmd %q missing %q", cmdSpawn, want)
		}
	}
}

func TestHarness1222ExtractImagePathsAndPiMultimodalAndIdleEsc(t *testing.T) {
	t.Parallel()

	// 1) extractACPPromptImagePaths supports backticks and same-line 附件：/path.
	sample := "请看 `/tmp/shot-1.png` 和 `~/.calico/uploads/shot-2.webp`，另外\n" +
		"附件：/tmp/inline-1.png\n" +
		"补充 附件: `/tmp/inline-2.jpg` 请帮我分析\n" +
		"Attached file: /tmp/inline-3.gif\n" +
		"附件：\n- `/tmp/list-1.png`\n"
	got := extractACPPromptImagePaths(sample)
	for _, want := range []string{
		"/tmp/shot-1.png",
		"~/.calico/uploads/shot-2.webp",
		"/tmp/inline-1.png",
		"/tmp/inline-2.jpg",
		"/tmp/inline-3.gif",
		"/tmp/list-1.png",
	} {
		if !slices.Contains(got, want) {
			t.Fatalf("extractACPPromptImagePaths missing %q; got=%v", want, got)
		}
	}

	for _, text := range []string{"请看附件：\n/tmp/a.png", "参考附件：\n- /tmp/a.png", "See the attached files:\n/tmp/a.png"} {
		if got := extractACPPromptImagePaths(text); !slices.Equal(got, []string{"/tmp/a.png"}) {
			t.Errorf("paths under the header in %q = %v", text, got)
		}
	}

	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}

	// 2) End-to-end Pi RPC bridge: multimodal images payload + idle Esc re-reports idle + case "idle" race guard.
	tmp := t.TempDir()
	calicoHome := filepath.Join(tmp, ".calico")
	if err := os.MkdirAll(calicoHome, 0o700); err != nil {
		t.Fatal(err)
	}
	pngBytes := makeTinyPNGBytes(t)
	imgPath := filepath.Join(tmp, "screen.png")
	if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	fakeSock := filepath.Join(tmp, "herdr.sock")
	ln, err := net.Listen("unix", fakeSock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var rpcMu sync.Mutex
	var reportedStates []string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				r := bufio.NewReader(conn)
				line, err := r.ReadBytes('\n')
				if err != nil {
					return
				}
				var req map[string]any
				if json.Unmarshal(line, &req) == nil {
					if params, _ := req["params"].(map[string]any); params != nil {
						if st, _ := params["state"].(string); st != "" {
							rpcMu.Lock()
							reportedStates = append(reportedStates, st)
							rpcMu.Unlock()
						}
					}
					resp, _ := json.Marshal(map[string]any{"id": req["id"], "result": map[string]any{"type": "ok"}})
					_, _ = conn.Write(append(resp, '\n'))
				}
			}(c)
		}
	}()

	fakePi := filepath.Join(tmp, "fake-pi-mm")
	b64PNG := base64.StdEncoding.EncodeToString(pngBytes)
	script := fmt.Sprintf(`#!/usr/bin/env python3
import json, sys

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    m = json.loads(raw)
    t = m.get("type")
    mid = m.get("id")
    if t == "get_state":
        send({"id": mid, "type": "response", "command": "get_state", "success": True, "data": {"sessionId": "pi-mm-1"}})
    elif t == "get_messages":
        send({"id": mid, "type": "response", "command": "get_messages", "success": True, "data": {"messages": []}})
    elif t == "prompt":
        imgs = m.get("images") or []
        if len(imgs) != 1 or imgs[0].get("type") != "image" or imgs[0].get("mimeType") != "image/png" or imgs[0].get("data") != %q:
            send({"id": mid, "type": "response", "command": "prompt", "success": False, "error": f"bad images: {imgs}"})
            continue
        send({"id": mid, "type": "response", "command": "prompt", "success": True})
        send({"type": "agent_start"})
        send({"type": "message_start", "message": {"role": "assistant"}})
        send({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "contentIndex": 0, "delta": "saw png ok"}})
        send({"type": "message_end", "message": {"role": "assistant", "stopReason": "stop"}})
        send({"type": "agent_end", "messages": [], "willRetry": False})
        send({"type": "agent_settled"})
`, b64PNG)
	if err := writeExecFile(fakePi, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	inR, inW := io.Pipe()
	var out syncTestBuffer
	b := &piRPCBridge{
		cfg:           acpBridgeConfig{Bin: fakePi, Cwd: tmp, CalicoHome: calicoHome},
		herdrSock:     fakeSock,
		paneID:        "w1:p1",
		transcriptDir: filepath.Join(calicoHome, "transcripts", "pi"),
		stdin:         inR,
		stdout:        &out,
		stderr:        &out,
		tty:           false,
		endGraceDelay: 20 * time.Millisecond,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	runDone := make(chan error, 1)
	go func() { runDone <- b.run(ctx) }()

	// Wait until initial idle state reported.
	waitUntil := func(desc string, cond func() bool) {
		t.Helper()
		dl := time.Now().Add(4 * time.Second)
		for time.Now().Before(dl) {
			if cond() {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s; out=%s", desc, out.String())
	}
	countState := func(want string) int {
		rpcMu.Lock()
		defer rpcMu.Unlock()
		n := 0
		for _, s := range reportedStates {
			if s == want {
				n++
			}
		}
		return n
	}

	waitUntil("initial idle", func() bool { return countState("idle") >= 1 })

	// Send multimodal prompt using inline 附件：/path.
	_, _ = inW.Write([]byte("分析这张图 附件：" + imgPath + "\n"))
	waitUntil("turn idle after multimodal prompt", func() bool {
		return strings.Contains(out.String(), "saw png ok") && countState("idle") >= 2
	})

	// Send idle Esc -> must re-report idle once more!
	idleBeforeEsc := countState("idle")
	_, _ = inW.Write([]byte{0x1b})
	waitUntil("idle re-report on Esc", func() bool { return countState("idle") > idleBeforeEsc })

	// Race guard: while b.working=true, calling reportAgent("idle", "") must be suppressed by allow().
	idleBeforeGuard := countState("idle")
	b.stateMu.Lock()
	b.working = true
	b.stateMu.Unlock()
	b.reportAgent("idle", "")
	b.stateMu.Lock()
	b.working = false
	b.stateMu.Unlock()
	if countState("idle") != idleBeforeGuard {
		t.Fatalf("case \"idle\" allow guard failed: idle count grew from %d to %d while working=true", idleBeforeGuard, countState("idle"))
	}

	_ = inW.Close()
	if err := <-runDone; err != nil {
		t.Fatalf("piRPCBridge run failed: %v", err)
	}
}

func TestHarness1222ACPMultimodal32603FallbackRetry(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}

	runCase := func(t *testing.T, mode string, keys ...string) (outStr string, promptCalls int) {
		t.Helper()
		dir := t.TempDir()
		calicoHome := filepath.Join(dir, ".calico")
		_ = os.MkdirAll(calicoHome, 0o700)
		imgPath := filepath.Join(dir, "pic.png")
		if err := os.WriteFile(imgPath, makeTinyPNGBytes(t), 0o600); err != nil {
			t.Fatal(err)
		}
		countFile := filepath.Join(dir, "calls.txt")
		bin := filepath.Join(dir, "mock-acp-32603")
		script := fmt.Sprintf(`#!/usr/bin/env python3
import json, sys

mode = %q
count_file = %q
calls = 0

for raw in sys.stdin:
    m = json.loads(raw)
    method = m.get("method")
    mid = m.get("id")
    if method == "initialize":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"protocolVersion":1,"agentCapabilities":{"promptCapabilities":{"image":True}}}}), flush=True)
    elif method == "session/new":
        print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"sessionId":"sid-fb"}}), flush=True)
    elif method == "session/prompt":
        calls += 1
        with open(count_file, "w") as f:
            f.write(str(calls))
        blocks = m["params"]["prompt"]
        if mode == "retry-before-output":
            if len(blocks) > 1:
                print(json.dumps({"jsonrpc":"2.0","id":mid,"error":{"code":-32603,"message":"internal image decode failure"}}), flush=True)
            else:
                print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sid-fb","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"text fallback succeeded"}}}}), flush=True)
                print(json.dumps({"jsonrpc":"2.0","id":mid,"result":{"stopReason":"end_turn"}}), flush=True)
        elif mode == "no-retry-after-cancel":
            sys.stdin.readline()  # session/cancel
            print(json.dumps({"jsonrpc":"2.0","id":mid,"error":{"code":-32603,"message":"aborted"}}), flush=True)
        elif mode == "no-retry-after-chunk":
            print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sid-fb","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"partial chunk"}}}}), flush=True)
            print(json.dumps({"jsonrpc":"2.0","id":mid,"error":{"code":-32603,"message":"mid-stream crash"}}), flush=True)
        elif mode == "no-retry-non-32603":
            print(json.dumps({"jsonrpc":"2.0","id":mid,"error":{"code":-32602,"message":"invalid params"}}), flush=True)
        elif mode == "no-retry-after-usage":
            print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sid-fb","update":{"sessionUpdate":"usage_update","used":1200,"size":200000}}}), flush=True)
            print(json.dumps({"jsonrpc":"2.0","id":mid,"error":{"code":-32603,"message":"post-usage error"}}), flush=True)
        elif mode == "no-retry-after-server-req":
            print(json.dumps({"jsonrpc":"2.0","id":999,"method":"session/request_permission","params":{"sessionId":"sid-fb","toolCall":{"toolCallId":"tc1","title":"Bash"},"options":[{"optionId":"allow","kind":"allow_once"}]}}), flush=True)
            print(json.dumps({"jsonrpc":"2.0","id":mid,"error":{"code":-32603,"message":"post-perm error"}}), flush=True)
`, mode, countFile)
		if err := writeExecFile(bin, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		var out syncTestBuffer
		in, inW := io.Pipe()
		go func() {
			defer inW.Close()
			io.WriteString(inW, "Describe `"+imgPath+"`\n")
			for _, k := range keys { // once the prompt is with the agent
				for {
					if raw, _ := os.ReadFile(countFile); len(raw) > 0 {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				io.WriteString(inW, k)
				time.Sleep(200 * time.Millisecond) // a lone Esc is told from a sequence by the pause after it
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		b := &acpBridge{
			provider:      cursorProvider{},
			cfg:           acpBridgeConfig{Bin: bin, Cwd: dir, CalicoHome: calicoHome},
			transcriptDir: filepath.Join(calicoHome, "transcripts", "cursor"),
			stdin:         in,
			stdout:        &out,
			stderr:        &out,
		}
		if err := b.run(ctx); err != nil {
			t.Fatalf("acpBridge run (%s) failed: %v\n%s", mode, err, out.String())
		}
		rawCalls, _ := os.ReadFile(countFile)
		fmt.Sscanf(strings.TrimSpace(string(rawCalls)), "%d", &promptCalls)
		return out.String(), promptCalls
	}

	t.Run("retries text-only once on -32603 before any streaming chunk", func(t *testing.T) {
		t.Parallel()
		out, calls := runCase(t, "retry-before-output")
		if calls != 2 {
			t.Fatalf("prompt calls = %d, want 2 (1 multimodal + 1 text-only retry); out=%s", calls, out)
		}
		if !strings.Contains(out, "text fallback succeeded") || strings.Contains(out, "⚠ Error:") {
			t.Fatalf("expected clean fallback success, got:\n%s", out)
		}
	})

	t.Run("does not retry when streaming output already began before -32603", func(t *testing.T) {
		t.Parallel()
		out, calls := runCase(t, "no-retry-after-chunk")
		if calls != 1 {
			t.Fatalf("must NOT retry after streaming chunk started: prompt calls = %d, want 1; out=%s", calls, out)
		}
		if !strings.Contains(out, "mid-stream crash") {
			t.Fatalf("expected surfaced error, got:\n%s", out)
		}
	})

	t.Run("does not run a cancelled turn again", func(t *testing.T) {
		t.Parallel()
		if out, calls := runCase(t, "no-retry-after-cancel", "\x1b"); calls != 1 {
			t.Fatalf("prompt calls = %d, want 1; out=%s", calls, out)
		}
	})

	t.Run("does not retry on non--32603 RPC error", func(t *testing.T) {
		t.Parallel()
		_, calls := runCase(t, "no-retry-non-32603")
		if calls != 1 {
			t.Fatalf("must NOT retry on -32602: prompt calls = %d, want 1", calls)
		}
	})

	t.Run("does not retry after usage_update or server request before -32603", func(t *testing.T) {
		t.Parallel()
		if _, calls := runCase(t, "no-retry-after-usage"); calls != 1 {
			t.Fatalf("must NOT retry after usage_update: prompt calls = %d, want 1", calls)
		}
		if _, calls := runCase(t, "no-retry-after-server-req"); calls != 1 {
			t.Fatalf("must NOT retry after server request: prompt calls = %d, want 1", calls)
		}
	})
}

func TestHarness1222WorkerBridgeStaleWorkingSelfHeal(t *testing.T) {
	t.Parallel()

	newSelfHealEnv := func(t *testing.T, kind, screen string, txEntries []map[string]any) (*Super, func() int) {
		t.Helper()
		home := t.TempDir()
		dataDir := filepath.Join(home, ".calico")
		_ = os.MkdirAll(dataDir, 0o700)

		sock := filepath.Join(t.TempDir(), "sh-herdr.sock")
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })

		var mu sync.Mutex
		escCount := 0
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func(conn net.Conn) {
					defer conn.Close()
					sc := bufio.NewScanner(conn)
					for sc.Scan() {
						var req struct {
							ID     any            `json:"id"`
							Method string         `json:"method"`
							Params map[string]any `json:"params"`
						}
						if json.Unmarshal(sc.Bytes(), &req) != nil {
							continue
						}
						var res any = map[string]any{"ok": true}
						switch req.Method {
						case "pane.read":
							res = map[string]any{"read": map[string]any{"text": screen}}
						case "pane.send_keys":
							mu.Lock()
							if ks, ok := req.Params["keys"].([]any); ok {
								for _, k := range ks {
									if s, ok := k.(string); ok && s == "esc" {
										escCount++
									}
								}
							}
							mu.Unlock()
						}
						resp, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": res})
						_, _ = conn.Write(append(resp, '\n'))
					}
				}(c)
			}
		}()

		srv := &Server{
			herdr:   newHerdr(sock, "hub", home),
			home:    home,
			dataDir: dataDir,
		}
		sp := &Super{
			s:    srv,
			dir:  dataDir,
			st:   defaultState(home),
			subs: map[chan struct{}]bool{},
		}
		srv.sup = sp

		sess := "sess-sh-1"
		if len(txEntries) > 0 {
			writeACPTestTranscript(t, sp, kind, sess, "w5:p1", txEntries)
		}
		sp.mu.Lock()
		w := &Worker{
			Name: "wk-sh", Kind: kind, Cwd: dataDir, Thread: mainThread,
			PaneID: "w5:p1", WorkspaceID: "w5", Session: sess, Status: workerStatusWorking,
			CreatedAt: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC),
		}
		sp.installWorkerGenerationLocked(w)
		sp.mu.Unlock()
		return sp, func() int {
			mu.Lock()
			defer mu.Unlock()
			return escCount
		}
	}

	settledTx := []map[string]any{
		{"type": "user", "text": "run audit"},
		{"type": "tool", "id": "tc1", "title": "Bash", "kind": "command", "input": "ls", "output": "ok", "status": "completed"},
		{"type": "assistant", "text": "Audit complete."},
	}
	runningTx := []map[string]any{
		{"type": "user", "text": "run audit"},
		{"type": "tool", "id": "tc1", "title": "Bash", "kind": "command", "input": "sleep 60", "status": "running"},
	}

	t.Run("bridge/Pi worker past threshold with settled transcript and clean bottom prompt sends Esc once with cooldown", func(t *testing.T) {
		t.Parallel()
		sp, escCount := newSelfHealEnv(t, "pi", "Audit complete.\n\n❯ \n", settledTx)
		base := time.Date(2026, 12, 22, 12, 1, 0, 0, time.UTC)
		a := liveAgent{Name: "wk-sh", Pane: "w5:p1", Kind: "pi", Status: workerStatusWorking, Session: "sess-sh-1"}

		sp.mu.Lock()
		obs := sp.observeWorkerLocked(sp.st.Workers["wk-sh"])
		sp.mu.Unlock()

		// t=0s: initializes observation; no Esc yet.
		sp.watchWorker(context.Background(), obs, a, 12*time.Minute, base)
		if n := escCount(); n != 0 {
			t.Fatalf("t=0s: expected 0 Esc, got %d", n)
		}
		// t=29s: still no Esc.
		sp.watchWorker(context.Background(), obs, a, 12*time.Minute, base.Add(29*time.Second))
		if n := escCount(); n != 0 {
			t.Fatalf("t=29s: expected 0 Esc below threshold, got %d", n)
		}
		// t=30s: sends Esc once.
		sp.watchWorker(context.Background(), obs, a, 12*time.Minute, base.Add(30*time.Second))
		if n := escCount(); n != 1 {
			t.Fatalf("t=30s: expected 1 Esc self-heal, got %d", n)
		}
		if !sp.workerWatchdog["wk-sh"].escSent {
			t.Fatal("an Esc sent is not marked, so it would be logged again and again")
		}
		// t=59s: not again yet.
		sp.watchWorker(context.Background(), obs, a, 12*time.Minute, base.Add(59*time.Second))
		if n := escCount(); n != 1 {
			t.Fatalf("t=59s: cooldown violated, got %d Esc", n)
		}
		// t=60s: herdr still says working, so once more.
		sp.watchWorker(context.Background(), obs, a, 12*time.Minute, base.Add(60*time.Second))
		if n := escCount(); n != 2 {
			t.Fatalf("t=60s: expected a second Esc, got %d", n)
		}
		// It never answers: the stall is still told.
		sp.watchWorker(context.Background(), obs, a, 12*time.Minute, base.Add(13*time.Minute))
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if !slices.ContainsFunc(sp.st.Triggers, func(t *Trigger) bool { return strings.Contains(t.Text, "no progress for") }) {
			t.Fatal("a worker Esc does not help must still be told as stalled")
		}
	})

	t.Run("does NOT send Esc to native TUI, running-tool transcript, or non-clean prompt", func(t *testing.T) {
		t.Parallel()
		base := time.Date(2026, 12, 22, 12, 1, 0, 0, time.UTC)

		// 1) A native TUI never gets Esc, its prompt clean and its transcript settled.
		spNative, escNative := newSelfHealEnv(t, "agy", "done\n❯ \n", nil)
		aNative := liveAgent{Name: "wk-sh", Pane: "w5:p1", Kind: "agy", Status: workerStatusWorking, Session: "sess-sh-1"}
		writeAgyTestTranscript(t, spNative.s.home, "sess-sh-1", []map[string]any{
			{"type": "USER_INPUT", "content": "run audit"},
			{"type": "PLANNER_RESPONSE", "content": "Audit complete."},
		})
		spNative.mu.Lock()
		if !spNative.bridgeStaleWorking(spNative.st.Workers["wk-sh"], aNative, "done\n❯ \n", workerTurnBaseline{}) {
			t.Fatal("the case must rest on the kind alone")
		}
		obsNative := spNative.observeWorkerLocked(spNative.st.Workers["wk-sh"])
		spNative.mu.Unlock()
		spNative.watchWorker(context.Background(), obsNative, aNative, 12*time.Minute, base)
		spNative.watchWorker(context.Background(), obsNative, aNative, 12*time.Minute, base.Add(30*time.Second))
		if n := escNative(); n != 0 {
			t.Fatalf("native TUI worker must never receive Esc self-heal, got %d", n)
		}

		// 2) Bridge worker with running tool in transcript must NOT receive Esc.
		spRunning, escRunning := newSelfHealEnv(t, "pi", "working...\n❯ \n", runningTx)
		aPi := liveAgent{Name: "wk-sh", Pane: "w5:p1", Kind: "pi", Status: workerStatusWorking, Session: "sess-sh-1"}
		spRunning.mu.Lock()
		obsRunning := spRunning.observeWorkerLocked(spRunning.st.Workers["wk-sh"])
		spRunning.mu.Unlock()
		spRunning.watchWorker(context.Background(), obsRunning, aPi, 12*time.Minute, base)
		spRunning.watchWorker(context.Background(), obsRunning, aPi, 12*time.Minute, base.Add(30*time.Second))
		if n := escRunning(); n != 0 {
			t.Fatalf("bridge worker with running tool in transcript must not receive Esc, got %d", n)
		}
		if spRunning.workerWatchdog["wk-sh"].escSent {
			t.Fatal("no Esc was sent, so the one that is must still be logged")
		}

		// 3) Bridge worker without clean bottom ❯ (unsent text or spinner) must NOT receive Esc.
		spDirty, escDirty := newSelfHealEnv(t, "pi", "Audit complete.\n❯ draft prompt not submitted\n", settledTx)
		spDirty.mu.Lock()
		obsDirty := spDirty.observeWorkerLocked(spDirty.st.Workers["wk-sh"])
		spDirty.mu.Unlock()
		spDirty.watchWorker(context.Background(), obsDirty, aPi, 12*time.Minute, base)
		spDirty.watchWorker(context.Background(), obsDirty, aPi, 12*time.Minute, base.Add(30*time.Second))
		if n := escDirty(); n != 0 {
			t.Fatalf("bridge worker with non-clean prompt must not receive Esc, got %d", n)
		}

		// 4) Standalone ACP plugin qualifies for self-heal while standalone TUI plugin does NOT.
		spPlug, _ := newSelfHealEnv(t, "pi", "done\n❯ \n", nil)
		agentsDir := filepath.Join(spPlug.dir, "agents")
		_ = os.MkdirAll(agentsDir, 0o700)
		_ = os.WriteFile(filepath.Join(agentsDir, "plug-acp.json"), []byte(`{"id":"plug-acp","label":"Plug ACP","protocol":"acp","command":"echo"}`), 0o600)
		_ = os.WriteFile(filepath.Join(agentsDir, "plug-tui.json"), []byte(`{"id":"plug-tui","label":"Plug TUI","protocol":"tui","command":"echo"}`), 0o600)
		if !isBridgeOrACPWorkerKind(spPlug.s, "plug-acp") {
			t.Fatal("standalone ACP plugin must qualify for bridge/ACP stale-working self-heal")
		}
		if isBridgeOrACPWorkerKind(spPlug.s, "plug-tui") || isBridgeOrACPWorkerKind(spPlug.s, "shell") || isBridgeOrACPWorkerKind(spPlug.s, "claude") || isBridgeOrACPWorkerKind(spPlug.s, windowsCodexKind) {
			t.Fatal("standalone TUI plugin, windows-codex, and native TUIs must NOT qualify for bridge/ACP stale-working self-heal")
		}

		// 5) Bridge worker with pending delivery ack must NOT receive Esc.
		spAck, escAck := newSelfHealEnv(t, "pi", "Audit complete.\n\n❯ \n", settledTx)
		spAck.mu.Lock()
		spAck.workerPendingAck = map[string]pendingWorkerDelivery{"wk-sh": {deliveredAt: base}}
		obsAck := spAck.observeWorkerLocked(spAck.st.Workers["wk-sh"])
		spAck.mu.Unlock()
		spAck.watchWorker(context.Background(), obsAck, aPi, 12*time.Minute, base)
		spAck.watchWorker(context.Background(), obsAck, aPi, 12*time.Minute, base.Add(30*time.Second))
		if n := escAck(); n != 0 {
			t.Fatalf("bridge worker with pending ack must not receive Esc, got %d", n)
		}

		// 6) Nor one a message is on its way to: Esc would cancel the turn it starts.
		spSend, escSend := newSelfHealEnv(t, "pi", "Audit complete.\n\n❯ \n", settledTx)
		spSend.mu.Lock()
		spSend.workerQueueDelivering = map[queueTarget]int{{&Trigger{ID: "t1"}, "wk-sh"}: 1}
		obsSend := spSend.observeWorkerLocked(spSend.st.Workers["wk-sh"])
		spSend.mu.Unlock()
		spSend.watchWorker(context.Background(), obsSend, aPi, 12*time.Minute, base)
		spSend.watchWorker(context.Background(), obsSend, aPi, 12*time.Minute, base.Add(30*time.Second))
		if n := escSend(); n != 0 {
			t.Fatalf("bridge worker being delivered to must not receive Esc, got %d", n)
		}
	})
}

func TestHarness1222EndedWorkerScreen(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	srv := sp.s
	srv.token = "owner-tok"
	now := time.Date(2026, 12, 22, 11, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	sess := "pi-done-fallback-1"
	writeACPTestTranscript(t, sp, "pi", sess, "w9:p1", []map[string]any{
		{"type": "user", "text": "check build pipeline"},
		{"type": "tool", "id": "t1", "title": "Bash", "kind": "command", "input": "go test ./...", "output": "ok", "status": "completed"},
		{"type": "assistant", "text": "Build green across all packages.\nLine two summary."},
	})

	sp.mu.Lock()
	sp.st.Workers["wk-done-fb"] = &Worker{
		Name: "wk-done-fb", Kind: "pi", Cwd: sp.dir, Thread: mainThread,
		Session: sess, Status: workerStatusDone, Ended: true, CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.st.Workers["wk-gone-notx"] = &Worker{
		Name: "wk-gone-notx", Kind: "pi", Cwd: sp.dir, Thread: mainThread,
		Session: "", Status: workerStatusGone, Ended: true, Stopped: true, CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.mu.Unlock()

	// 1) Owner request to ?screen=1 gets 200 with [transcript fallback] + structured lines.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/super/show/{id}", srv.superShow)

	reqOwner := httptest.NewRequest(http.MethodGet, "/api/super/show/wk-done-fb?screen=1&lines=20", nil)
	reqOwner.Header.Set("Authorization", "Bearer owner-tok")
	recOwner := httptest.NewRecorder()
	mux.ServeHTTP(recOwner, reqOwner)
	if recOwner.Code != http.StatusOK {
		t.Fatalf("owner ?screen=1 = %d body=%s, want 200", recOwner.Code, recOwner.Body.String())
	}
	body := recOwner.Body.String()
	for _, want := range []string{
		"[transcript fallback] worker wk-done-fb has no live terminal pane",
		"[user] check build pipeline",
		"[tool] Bash: go test ./...",
		"[assistant] Build green across all packages.",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("transcript fallback missing %q:\n%s", want, body)
		}
	}

	// 2) ?with_screen=1 includes screen (transcript, ...) section.
	reqWith := httptest.NewRequest(http.MethodGet, "/api/super/show/wk-done-fb?with_screen=1", nil)
	reqWith.Header.Set("Authorization", "Bearer owner-tok")
	recWith := httptest.NewRecorder()
	mux.ServeHTTP(recWith, reqWith)
	if recWith.Code != http.StatusOK || !strings.Contains(recWith.Body.String(), "screen (transcript,") ||
		!strings.Contains(recWith.Body.String(), "[transcript fallback]") {
		t.Fatalf("owner ?with_screen=1 = %d body=%s", recWith.Code, recWith.Body.String())
	}

	// 3) Non-owner request (no owner token / guest) MUST still be rejected with 403.
	reqGuest := httptest.NewRequest(http.MethodGet, "/api/super/show/wk-done-fb?screen=1", nil)
	recGuest := httptest.NewRecorder()
	mux.ServeHTTP(recGuest, reqGuest)
	if recGuest.Code != http.StatusForbidden {
		t.Fatalf("non-owner ?screen=1 = %d, want 403", recGuest.Code)
	}

	// 4) Worker without local transcript still returns 409 Conflict.
	reqNoTx := httptest.NewRequest(http.MethodGet, "/api/super/show/wk-gone-notx?screen=1", nil)
	reqNoTx.Header.Set("Authorization", "Bearer owner-tok")
	recNoTx := httptest.NewRecorder()
	mux.ServeHTTP(recNoTx, reqNoTx)
	if recNoTx.Code != http.StatusConflict {
		t.Fatalf("sessionless worker ?screen=1 = %d body=%s, want 409", recNoTx.Code, recNoTx.Body.String())
	}

	// 5) Ended sessionless native worker with stale PaneID must NOT heuristically guess another transcript in Cwd.
	claudeProj := filepath.Join(srv.home, ".claude", "projects", claudeProjectSlug(sp.dir))
	if err := os.MkdirAll(claudeProj, 0o700); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(claudeProj, "unrelated-sess.jsonl")
	if err := os.WriteFile(unrelated, []byte(`{"type":"user","message":{"role":"user","content":"secret other session"}}`+"\n"+
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"private answer"}]}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	sp.st.Workers["wk-native-nosess"] = &Worker{
		Name: "wk-native-nosess", Kind: "claude", Cwd: sp.dir, Thread: mainThread,
		PaneID: "w77:p1", Session: "", Status: workerStatusGone, Ended: true, CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.mu.Unlock()
	reqNativeNoSess := httptest.NewRequest(http.MethodGet, "/api/super/show/wk-native-nosess?screen=1", nil)
	reqNativeNoSess.Header.Set("Authorization", "Bearer owner-tok")
	recNativeNoSess := httptest.NewRecorder()
	mux.ServeHTTP(recNativeNoSess, reqNativeNoSess)
	if recNativeNoSess.Code != http.StatusConflict {
		t.Fatalf("sessionless ended native worker must not guess unrelated transcript: code=%d body=%s", recNativeNoSess.Code, recNativeNoSess.Body.String())
	}

	// 6) Oversized assistant transcript output is bounded cleanly to valid UTF-8 tail.
	huge := formatWorkerTranscriptFallback(&Worker{Name: "wk-big", Status: workerStatusDone, Ended: true}, "s-big", []*Message{
		{Kind: "assistant", Text: strings.Repeat("中", 90000) + "TAIL_MARKER"},
	}, 80)
	if len(huge) > 132<<10 || !strings.Contains(huge, "... (truncated)") || !strings.Contains(huge, "TAIL_MARKER") {
		t.Fatalf("oversized fallback not properly tail-bounded: len=%d", len(huge))
	}
}

type syncTestBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncTestBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncTestBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

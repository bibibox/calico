package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPiBridgeArgsAndRPCArgs(t *testing.T) {
	t.Parallel()
	t.Run("bypass passes --approve, --model, --thinking, and --session", func(t *testing.T) {
		cfg, err := parsePiBridgeArgs([]string{"--approve", "--model", "anthropic/claude-sonnet-4-5", "--effort", "high", "--resume", "pi-sess-1"})
		if err != nil {
			t.Fatal(err)
		}
		got := piRPCArgs(cfg)
		want := []string{"--mode", "rpc", "--approve", "--model", "anthropic/claude-sonnet-4-5", "--thinking", "high", "--session", "pi-sess-1"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	})

	t.Run("non-bypass omits --approve and accepts --thinking / --session aliases", func(t *testing.T) {
		cfg, err := parsePiBridgeArgs([]string{"--model=openai/gpt-5.4", "--thinking=low", "--session=s-abc", "--pi-bin", "/tmp/pi"})
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Bin != "/tmp/pi" || cfg.Bypass {
			t.Fatalf("parsed cfg = %+v", cfg)
		}
		got := piRPCArgs(cfg)
		want := []string{"--mode", "rpc", "--model", "openai/gpt-5.4", "--thinking", "low", "--session", "s-abc"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	})

	t.Run("model with :thinking suffix suppresses duplicate --thinking", func(t *testing.T) {
		cfg, err := parsePiBridgeArgs([]string{"--approve", "--model", "anthropic/claude-sonnet-4-5:medium", "--effort", "high"})
		if err != nil {
			t.Fatal(err)
		}
		got := piRPCArgs(cfg)
		want := []string{"--mode", "rpc", "--approve", "--model", "anthropic/claude-sonnet-4-5:medium"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	})
}

func TestPiBridgeEndToEndWithFakeRPC(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	fakeSock := filepath.Join(tmp, "herdr.sock")

	ln, err := net.Listen("unix", fakeSock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var rpcMu sync.Mutex
	var herdrCalls []map[string]any
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				line, err := r.ReadBytes('\n')
				if err != nil {
					return
				}
				var req map[string]any
				if json.Unmarshal(line, &req) == nil {
					rpcMu.Lock()
					herdrCalls = append(herdrCalls, req)
					rpcMu.Unlock()
					resp, _ := json.Marshal(map[string]any{"id": req["id"], "result": map[string]any{"type": "ok"}})
					_, _ = c.Write(append(resp, '\n'))
				}
			}(conn)
		}
	}()

	fakePi := filepath.Join(tmp, "fake-pi")
	script := `#!/usr/bin/env python3
import json, sys

argv = sys.argv[1:]
if "--mode" not in argv or argv[argv.index("--mode") + 1] != "rpc":
    sys.stderr.write(f"expected --mode rpc: {argv}\n")
    sys.exit(2)

session_id = "pi-1111-2222-3333-444444444444"
if "--session" in argv:
    session_id = argv[argv.index("--session") + 1]

def send(obj):
    sys.stdout.write(json.dumps(obj, ensure_ascii=False) + "\n")
    sys.stdout.flush()

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    t = msg.get("type")
    mid = msg.get("id")
    if t == "get_state":
        # Include a >90KB field to confirm ReadBytes('\n') handles large JSONL lines.
        send({
            "id": mid, "type": "response", "command": "get_state", "success": True,
            "data": {
                "sessionId": session_id,
                "sessionFile": f"/tmp/{session_id}.jsonl",
                "sessionName": "Initial Pi Session",
                "thinkingLevel": "high",
                "model": {"id": "claude-sonnet-4-5", "name": "Claude Sonnet 4.5", "provider": "anthropic"},
                "bigPadding": "x" * 95000,
            },
        })
    elif t == "get_messages":
        send({
            "id": mid, "type": "response", "command": "get_messages", "success": True,
            "data": {
                "messages": [
                    {"role": "user", "content": "old pi question"},
                    {"role": "assistant", "content": [
                        {"type": "thinking", "thinking": "hidden"},
                        {"type": "toolCall", "id": "old-tc1", "name": "read", "arguments": {"path": "README.md"}},
                        {"type": "text", "text": "old pi answer"},
                    ]},
                    {"role": "toolResult", "toolCallId": "old-tc1", "toolName": "read", "content": [{"type": "text", "text": "readme body"}], "isError": False},
                ],
            },
        })
    elif t == "prompt":
        text = msg.get("message", "")
        if "reject-prompt" in text:
            send({"id": mid, "type": "response", "command": "prompt", "success": False, "error": "no api key configured"})
            continue
        send({"id": mid, "type": "response", "command": "prompt", "success": True})
        send({"type": "agent_start"})
        # Fire-and-forget UI updates
        send({"type": "extension_ui_request", "id": "u-title", "method": "setTitle", "title": "Pi Updated Title"})
        send({"type": "extension_ui_request", "id": "u-status", "method": "setStatus", "statusKey": "k", "statusText": "running"})
        send({"type": "extension_ui_request", "id": "u-notify", "method": "notify", "message": "hook ready", "notifyType": "info"})

        if "ext-dialogs" in text:
            # 1) input dialog must auto-cancel so headless bridge never hangs
            send({"type": "extension_ui_request", "id": "dlg-in", "method": "input", "title": "Need input"})
            r_in = json.loads(sys.stdin.readline())
            if r_in.get("id") != "dlg-in" or not r_in.get("cancelled"):
                sys.stderr.write(f"input dialog not cancelled: {r_in}\n")
                sys.exit(2)
            # 2) editor dialog must auto-cancel too
            send({"type": "extension_ui_request", "id": "dlg-ed", "method": "editor", "title": "Edit note"})
            r_ed = json.loads(sys.stdin.readline())
            if r_ed.get("id") != "dlg-ed" or not r_ed.get("cancelled"):
                sys.stderr.write(f"editor dialog not cancelled: {r_ed}\n")
                sys.exit(2)
            # 3) confirm dialog answered with "1" -> confirmed: True
            send({"type": "extension_ui_request", "id": "dlg-cf", "method": "confirm", "title": "Apply patch?", "message": "Modify main.go"})
            r_cf = json.loads(sys.stdin.readline())
            # 4) select dialog answered with "2" -> value: "Staging"
            send({"type": "extension_ui_request", "id": "dlg-sel", "method": "select", "title": "Target env", "options": ["Dev", "Staging", "Prod"]})
            r_sel = json.loads(sys.stdin.readline())

            send({"type": "message_start", "message": {"role": "assistant"}})
            reply = f"cf={r_cf.get('confirmed')} sel={r_sel.get('value')}"
            send({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "contentIndex": 0, "delta": reply}})
            send({"type": "message_end", "message": {"role": "assistant", "stopReason": "stop"}})
            send({"type": "agent_end", "messages": [], "willRetry": False})
            send({"type": "agent_settled"})
            continue

        if "error-turn" in text:
            send({"type": "message_start", "message": {"role": "assistant"}})
            send({"type": "message_end", "message": {"role": "assistant", "stopReason": "error", "errorMessage": "Model not found: demo/missing"}})
            send({"type": "agent_end", "messages": [], "willRetry": False})
            send({"type": "agent_settled"})
            continue

        # Standard turn: thinking delta (ignored) + text delta + tool start/end + second assistant message
        send({"type": "message_start", "message": {"role": "assistant"}})
        send({"type": "message_update", "assistantMessageEvent": {"type": "thinking_delta", "contentIndex": 0, "delta": "secret thought"}})
        send({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "contentIndex": 1, "delta": "Checking "}})
        send({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "contentIndex": 1, "delta": "repo."}})
        send({"type": "message_end", "message": {"role": "assistant", "stopReason": "toolUse"}})

        send({"type": "tool_execution_start", "toolCallId": "tc-bash-1", "toolName": "bash", "args": {"command": "git status -s"}})
        send({"type": "tool_execution_end", "toolCallId": "tc-bash-1", "toolName": "bash", "result": {"content": [{"type": "text", "text": "M main.go\n"}]}, "isError": False})

        send({"type": "message_start", "message": {"role": "assistant"}})
        send({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "contentIndex": 0, "delta": "All clean."}})
        send({"type": "message_end", "message": {"role": "assistant", "stopReason": "stop"}})
        send({"type": "agent_end", "messages": [], "willRetry": False})
        send({"type": "agent_settled"})
`
	if err := writeExecFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	calicoHome := filepath.Join(tmp, "calico-home")
	transcriptDir := filepath.Join(calicoHome, "transcripts", "pi")

	// Part 1: Standard streaming + tools + extension UI dialogs + errors
	pr, pw := io.Pipe()
	var outBuf bytes.Buffer
	b := &piRPCBridge{
		cfg: acpBridgeConfig{
			Cwd:        tmp,
			CalicoHome: calicoHome,
			Bin:        fakePi,
			Model:      "anthropic/claude-sonnet-4-5",
			Effort:     "high",
			Bypass:     true,
		},
		herdrSock:     fakeSock,
		paneID:        "w5:p1",
		transcriptDir: transcriptDir,
		stdin:         pr,
		stdout:        &outBuf,
		stderr:        &outBuf,
	}

	var confirmMenu, selectMenu string
	var updatedTitle string
	go func() {
		deadline := time.Now().Add(8 * time.Second)
		waitForOut := func(sub string) {
			for time.Now().Before(deadline) {
				b.outMu.Lock()
				has := strings.Contains(outBuf.String(), sub)
				b.outMu.Unlock()
				if has {
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
		}
		waitForOut("❯ ")

		// Turn 1: standard streaming + tool
		_, _ = pw.Write([]byte("\x1b[200~inspect\nrepo\x1b[201~\r"))
		waitForOut("All clean.")
		for time.Now().Before(deadline) {
			if meta, ok := readACPPaneMeta(transcriptDir, "w5:p1"); ok && meta.Title == "Pi Updated Title" {
				updatedTitle = meta.Title
				break
			}
			time.Sleep(15 * time.Millisecond)
		}

		// Turn 2: extension UI dialogs (input/editor auto-cancel, confirm=1, select=2)
		_, _ = pw.Write([]byte("ext-dialogs\r"))
		for time.Now().Before(deadline) {
			b.stateMu.Lock()
			dlg := b.activeDialog
			b.stateMu.Unlock()
			if dlg != nil && dlg.ID == "dlg-cf" {
				b.outMu.Lock()
				confirmMenu = outBuf.String()
				b.outMu.Unlock()
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		_, _ = pw.Write([]byte("1"))
		for time.Now().Before(deadline) {
			b.stateMu.Lock()
			dlg := b.activeDialog
			b.stateMu.Unlock()
			if dlg != nil && dlg.ID == "dlg-sel" {
				b.outMu.Lock()
				selectMenu = outBuf.String()
				b.outMu.Unlock()
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		_, _ = pw.Write([]byte("2"))
		waitForOut("cf=True sel=Staging")

		// Turn 3: prompt rejection error + Turn 4: message_end stopReason=error
		_, _ = pw.Write([]byte("reject-prompt\r"))
		waitForOut("no api key configured")
		_, _ = pw.Write([]byte("error-turn\r"))
		waitForOut("Model not found: demo/missing")
		_ = pw.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := b.run(ctx); err != nil {
		t.Fatalf("pi bridge failed: %v\noutput:\n%s", err, outBuf.String())
	}

	if updatedTitle != "Pi Updated Title" {
		t.Errorf("updatedTitle = %q, want 'Pi Updated Title'", updatedTitle)
	}
	if !screenAsks(confirmMenu) {
		t.Fatalf("screenAsks failed on confirm menu:\n%s", confirmMenu)
	}
	if ap := parseApproval(confirmMenu); len(ap.Choices) != 2 || ap.Choices[0].Label != "Yes" || ap.Choices[1].Label != "No" {
		t.Fatalf("confirm parseApproval = %+v", ap.Choices)
	}
	if ap := parseApproval(selectMenu); len(ap.Choices) != 3 || ap.Choices[1].Label != "Staging" {
		t.Fatalf("select parseApproval = %+v", ap.Choices)
	}

	// Verify Herdr reports
	var states, methods []string
	rpcMu.Lock()
	for _, c := range herdrCalls {
		m, _ := c["method"].(string)
		methods = append(methods, m)
		if p, ok := c["params"].(map[string]any); ok {
			if p["source"] != piBridgeSource || p["agent"] != "pi" {
				t.Errorf("%s unexpected source/agent: %v / %v", m, p["source"], p["agent"])
			}
			if argv, ok := p["resume_argv"].([]any); ok && len(argv) >= 4 {
				if argv[0] != "calico" || argv[1] != "_bridge" || argv[2] != "pi" || argv[3] != "--approve" {
					t.Errorf("%s resume_argv = %v", m, argv)
				}
			}
			if m == "pane.report_agent" {
				if st, ok := p["state"].(string); ok {
					states = append(states, st)
				}
			}
		}
	}
	rpcMu.Unlock()
	for _, wantM := range []string{"pane.report_agent", "pane.report_agent_session", "pane.release_agent"} {
		if !slices.Contains(methods, wantM) {
			t.Fatalf("missing herdr call %q in %v", wantM, methods)
		}
	}
	for _, wantSt := range []string{"idle", "working", "blocked"} {
		if !slices.Contains(states, wantSt) {
			t.Fatalf("states %v missing %q", states, wantSt)
		}
	}

	// Verify transcript parsing & no thinking leakage
	logPath := filepath.Join(transcriptDir, "pi-1111-2222-3333-444444444444.jsonl")
	rawLog, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("transcript missing: %v", err)
	}
	if strings.Contains(string(rawLog), "secret thought") {
		t.Fatal("thinking_delta leaked into transcript")
	}
	tr := newTranscript(logPath, "pi")
	tr.update()
	msgs := tr.view()
	if len(msgs) < 8 {
		t.Fatalf("expected >=8 messages, got %d: %+v", len(msgs), msgs)
	}
	if msgs[0].Kind != "user" || msgs[0].Text != "inspect\nrepo" {
		t.Errorf("msgs[0] = %+v", msgs[0])
	}
	if msgs[1].Kind != "assistant" || msgs[1].Text != "Checking repo." {
		t.Errorf("msgs[1] = %+v", msgs[1])
	}
	if msgs[2].Kind != "tool" || msgs[2].Name != "bash" || msgs[2].Input != "git status -s" || msgs[2].Output != "M main.go" {
		t.Errorf("msgs[2] = %+v", msgs[2])
	}
	if msgs[3].Kind != "assistant" || msgs[3].Text != "All clean." {
		t.Errorf("msgs[3] = %+v", msgs[3])
	}
	if msgs[5].Kind != "assistant" || msgs[5].Text != "cf=True sel=Staging" {
		t.Errorf("msgs[5] = %+v", msgs[5])
	}
	if !strings.Contains(msgs[7].Text, "no api key configured") {
		t.Errorf("msgs[7] = %+v, want prompt error", msgs[7])
	}

	// Part 2A: Resume WITH existing JSONL must not duplicate history.
	prR1, pwR1 := io.Pipe()
	_ = pwR1.Close()
	var outR1 bytes.Buffer
	bR1 := &piRPCBridge{
		cfg: acpBridgeConfig{
			Cwd:        tmp,
			CalicoHome: calicoHome,
			Bin:        fakePi,
			Bypass:     true,
			Resume:     "pi-1111-2222-3333-444444444444",
		},
		transcriptDir: transcriptDir,
		stdin:         prR1,
		stdout:        &outR1,
		stderr:        &outR1,
	}
	if err := bR1.run(ctx); err != nil {
		t.Fatalf("pi resume with existing log failed: %v", err)
	}
	rawAfter, _ := os.ReadFile(logPath)
	if string(rawAfter) != string(rawLog) {
		t.Fatalf("pi resume modified existing transcript")
	}

	// Part 2B: Resume WITHOUT existing JSONL backfills via get_messages.
	_ = os.Remove(logPath)
	prR2, pwR2 := io.Pipe()
	_ = pwR2.Close()
	var outR2 bytes.Buffer
	bR2 := &piRPCBridge{
		cfg: acpBridgeConfig{
			Cwd:        tmp,
			CalicoHome: calicoHome,
			Bin:        fakePi,
			Bypass:     true,
			Resume:     "pi-1111-2222-3333-444444444444",
		},
		transcriptDir: transcriptDir,
		stdin:         prR2,
		stdout:        &outR2,
		stderr:        &outR2,
	}
	if err := bR2.run(ctx); err != nil {
		t.Fatalf("pi resume without existing log failed: %v", err)
	}
	tr2 := newTranscript(logPath, "pi")
	tr2.update()
	rebuilt := tr2.view()
	if len(rebuilt) != 3 || rebuilt[0].Text != "old pi question" || rebuilt[1].Name != "read" || rebuilt[1].Output != "readme body" || rebuilt[2].Text != "old pi answer" {
		t.Fatalf("rebuilt pi transcript = %+v", rebuilt)
	}
}

func TestPiBridgeLegacyAgentEndAndAbort(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	fakePi := filepath.Join(tmp, "fake-pi-legacy")
	script := `#!/usr/bin/env python3
import json, sys, threading, time

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

abort_ev = threading.Event()
seen_cmds = []

def run_retry_then_end():
    send({"type": "agent_start"})
    # First agent_end has willRetry=True -> bridge must stay working.
    send({"type": "agent_end", "messages": [], "willRetry": True})
    time.sleep(0.06)
    send({"type": "auto_retry_start", "attempt": 1, "maxAttempts": 2, "delayMs": 10, "errorMessage": "529 overloaded"})
    send({"type": "auto_retry_end", "success": True, "attempt": 1})
    send({"type": "message_start", "message": {"role": "assistant"}})
    send({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "contentIndex": 0, "delta": "recovered"}})
    send({"type": "message_end", "message": {"role": "assistant", "stopReason": "stop"}})
    # Legacy pi omits agent_settled and only emits agent_end(willRetry=False).
    send({"type": "agent_end", "messages": [], "willRetry": False})

def run_slow():
    send({"type": "agent_start"})
    abort_ev.wait(timeout=5)
    send({"type": "message_start", "message": {"role": "assistant"}})
    send({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "contentIndex": 0, "delta": "aborted-ok:" + ",".join(seen_cmds)}})
    send({"type": "message_end", "message": {"role": "assistant", "stopReason": "aborted"}})
    send({"type": "agent_end", "messages": [], "willRetry": False})
    send({"type": "agent_settled"})

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    t = msg.get("type")
    mid = msg.get("id")
    if t == "get_state":
        send({"id": mid, "type": "response", "command": "get_state", "success": True, "data": {"sessionId": "pi-legacy-1", "thinkingLevel": "low"}})
    elif t == "prompt":
        send({"id": mid, "type": "response", "command": "prompt", "success": True})
        if msg.get("message") == "slow":
            threading.Thread(target=run_slow, daemon=True).start()
        else:
            threading.Thread(target=run_retry_then_end, daemon=True).start()
    elif t == "clear_queue":
        seen_cmds.append("clear_queue")
        send({"id": mid, "type": "response", "command": "clear_queue", "success": True, "data": {"steering": [], "followUp": []}})
    elif t == "abort":
        seen_cmds.append("abort")
        abort_ev.set()
        send({"id": mid, "type": "response", "command": "abort", "success": True})
`
	if err := writeExecFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	calicoHome := filepath.Join(tmp, "calico-home")
	pr, pw := io.Pipe()
	var outBuf bytes.Buffer
	b := &piRPCBridge{
		cfg: acpBridgeConfig{
			Cwd:        tmp,
			CalicoHome: calicoHome,
			Bin:        fakePi,
			Bypass:     true,
		},
		transcriptDir: filepath.Join(calicoHome, "transcripts", "pi"),
		stdin:         pr,
		stdout:        &outBuf,
		stderr:        &outBuf,
		endGraceDelay: 40 * time.Millisecond,
	}

	go func() {
		deadline := time.Now().Add(8 * time.Second)
		waitForOut := func(sub string) {
			for time.Now().Before(deadline) {
				b.outMu.Lock()
				has := strings.Contains(outBuf.String(), sub)
				b.outMu.Unlock()
				if has {
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
		}
		waitForOut("❯ ")

		// 1) Retry + legacy agent_end without agent_settled
		_, _ = pw.Write([]byte("retry-test\r"))
		waitForOut("recovered")
		for time.Now().Before(deadline) {
			b.stateMu.Lock()
			w := b.working
			b.stateMu.Unlock()
			if !w {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}

		// 2) Slow turn interrupted by Esc -> sends clear_queue + abort
		_, _ = pw.Write([]byte("slow\r"))
		for time.Now().Before(deadline) {
			b.stateMu.Lock()
			w := b.working
			b.stateMu.Unlock()
			if w {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		time.Sleep(25 * time.Millisecond)
		_, _ = pw.Write([]byte{0x1b})
		waitForOut("aborted-ok:clear_queue,abort")
		_ = pw.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := b.run(ctx); err != nil {
		t.Fatalf("legacy/abort test failed: %v\noutput:\n%s", err, outBuf.String())
	}
	out := outBuf.String()
	if !strings.Contains(out, "recovered") {
		t.Fatalf("missing recovered output:\n%s", out)
	}
	if !strings.Contains(out, "aborted-ok:clear_queue,abort") {
		t.Fatalf("Esc did not send clear_queue + abort in order:\n%s", out)
	}
}

func TestPiBridgeConcurrentToolAndDialogGuards(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	fakeSock := filepath.Join(tmp, "herdr.sock")

	ln, err := net.Listen("unix", fakeSock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	type herdrEvent struct {
		Seq     int64
		State   string
		Message string
	}
	var rpcMu sync.Mutex
	var events []herdrEvent
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				line, err := r.ReadBytes('\n')
				if err != nil {
					return
				}
				var req map[string]any
				if json.Unmarshal(line, &req) == nil {
					if req["method"] == "pane.report_agent" {
						if p, ok := req["params"].(map[string]any); ok {
							seqF, _ := p["seq"].(float64)
							st, _ := p["state"].(string)
							msg, _ := p["message"].(string)
							rpcMu.Lock()
							events = append(events, herdrEvent{Seq: int64(seqF), State: st, Message: msg})
							rpcMu.Unlock()
						}
					}
					resp, _ := json.Marshal(map[string]any{"id": req["id"], "result": map[string]any{"type": "ok"}})
					_, _ = c.Write(append(resp, '\n'))
				}
			}(conn)
		}
	}()

	rpcInR, rpcInW := io.Pipe()
	defer rpcInR.Close()
	defer rpcInW.Close()

	var sentMu sync.Mutex
	var sentFrames []map[string]any
	sentDone := make(chan struct{})
	go func() {
		defer close(sentDone)
		sc := bufio.NewScanner(rpcInR)
		for sc.Scan() {
			var f map[string]any
			if json.Unmarshal(sc.Bytes(), &f) == nil {
				sentMu.Lock()
				sentFrames = append(sentFrames, f)
				sentMu.Unlock()
			}
		}
	}()

	var out bytes.Buffer
	b := &piRPCBridge{
		herdrSock:   fakeSock,
		paneID:      "w10:p1",
		rpcIn:       rpcInW,
		stdout:      &out,
		stderr:      &out,
		toolNames:   map[string]string{},
		permReply:   make(chan string, 4),
		done:        make(chan struct{}),
		sessionID:   "pi-race-1",
		working:     true,
		promptQueue: make(chan string, 4),
	}
	defer close(b.done)

	b.reportAgent("working", "Thinking…")

	mustJSON := func(v any) []byte {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	waitForEventCount := func(want int) {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			rpcMu.Lock()
			n := len(events)
			rpcMu.Unlock()
			if n >= want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %d herdr events", want)
	}
	waitForActiveDialog := func(notID string) string {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			b.stateMu.Lock()
			dlg := b.activeDialog
			b.stateMu.Unlock()
			if dlg != nil && dlg.ID != notID {
				return dlg.ID
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for activeDialog (not %q)", notID)
		return ""
	}

	// 1) Fire two concurrent extension UI dialogs.
	b.dispatchLine(mustJSON(map[string]any{
		"type":    "extension_ui_request",
		"id":      "dlg-1",
		"method":  "confirm",
		"title":   "Apply patch?",
		"message": "Modify main.go",
	}))
	firstID := waitForActiveDialog("")
	waitForEventCount(2) // working("Thinking…"), blocked(dlg-1)
	b.dispatchLine(mustJSON(map[string]any{
		"type":    "extension_ui_request",
		"id":      "dlg-2",
		"method":  "select",
		"title":   "Target env",
		"options": []string{"Dev", "Staging"},
	}))
	time.Sleep(30 * time.Millisecond)

	b.stateMu.Lock()
	curDlg := b.activeDialog
	b.stateMu.Unlock()
	if curDlg == nil || curDlg.ID != firstID {
		t.Fatalf("second concurrent dialog overwrote activeDialog: got %+v, want %s", curDlg, firstID)
	}

	// 2) Concurrent tool_execution_start while dialog is blocked must NOT overwrite blocked.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b.dispatchLine(mustJSON(map[string]any{
				"type":       "tool_execution_start",
				"toolCallId": "tc-conc-" + itoa(i),
				"toolName":   "bash",
				"args":       map[string]any{"command": "echo " + itoa(i)},
			}))
			b.reportAgent("working", "Direct working "+itoa(i))
		}(i)
	}
	wg.Wait()

	rpcMu.Lock()
	if len(events) != 2 || events[len(events)-1].State != "blocked" {
		t.Fatalf("concurrent tool events clobbered blocked state: events=%+v", events)
	}
	rpcMu.Unlock()

	// 3) Answer first dialog ("1" -> confirmed=true); second queued dialog must open next.
	b.permReply <- "1"
	secondID := waitForActiveDialog(firstID)
	if secondID == firstID {
		t.Fatalf("expected queued second dialog, still saw %s", secondID)
	}
	waitForEventCount(4) // working(Continuing…), blocked(dlg-2)

	// Tool start during second dialog is also suppressed.
	b.dispatchLine(mustJSON(map[string]any{
		"type":       "tool_execution_start",
		"toolCallId": "tc-during-2",
		"toolName":   "read",
	}))
	rpcMu.Lock()
	if len(events) != 4 || events[len(events)-1].State != "blocked" {
		t.Fatalf("tool event clobbered second blocked dialog: events=%+v", events)
	}
	rpcMu.Unlock()

	// Answer second dialog ("2" -> value="Staging").
	b.permReply <- "2"
	waitForEventCount(5) // working(Continuing…)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sentMu.Lock()
		n := len(sentFrames)
		sentMu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	sentMu.Lock()
	if len(sentFrames) != 2 {
		t.Fatalf("expected 2 dialog responses, got %d: %+v", len(sentFrames), sentFrames)
	}
	byID := map[string]map[string]any{}
	for _, f := range sentFrames {
		if id, ok := f["id"].(string); ok {
			byID[id] = f
		}
	}
	sentMu.Unlock()
	if byID["dlg-1"] == nil || byID["dlg-1"]["confirmed"] != true {
		t.Fatalf("unexpected dlg-1 response: %+v", byID["dlg-1"])
	}
	if byID["dlg-2"] == nil || byID["dlg-2"]["value"] != "Staging" {
		t.Fatalf("unexpected dlg-2 response: %+v", byID["dlg-2"])
	}

	// 4) Turn ends -> idle; late tool_execution_start must NOT flip back to working.
	b.stateMu.Lock()
	b.working = false
	b.stateMu.Unlock()
	b.reportAgent("idle", "")
	waitForEventCount(6)

	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b.dispatchLine(mustJSON(map[string]any{
				"type":       "tool_execution_start",
				"toolCallId": "tc-late-" + itoa(i),
				"toolName":   "bash",
			}))
			b.reportAgent("working", "Late direct "+itoa(i))
		}(i)
	}
	wg.Wait()

	rpcMu.Lock()
	defer rpcMu.Unlock()
	if len(events) != 6 || events[len(events)-1].State != "idle" {
		t.Fatalf("late tool events flipped idle back to working: events=%+v", events)
	}
	for i := 1; i < len(events); i++ {
		if events[i].Seq <= events[i-1].Seq {
			t.Fatalf("herdr reports delivered out of seq order: %+v", events)
		}
	}
	_ = rpcInW.Close()
	<-sentDone
}

func TestPiBridgeUsageTranscriptionAndContextParsing(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	fakePi := filepath.Join(tmp, "fake-pi-usage")
	script := `#!/usr/bin/env python3
import json, sys

session_id = "pi-usage-001"
if "--session" in sys.argv:
    session_id = sys.argv[sys.argv.index("--session") + 1]

def send(obj):
    sys.stdout.write(json.dumps(obj, ensure_ascii=False) + "\n")
    sys.stdout.flush()

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    t = msg.get("type")
    mid = msg.get("id")
    if t == "get_state":
        send({
            "id": mid, "type": "response", "command": "get_state", "success": True,
            "data": {
                "sessionId": session_id,
                "thinkingLevel": "medium",
                "model": {
                    "id": "claude-sonnet-4-5",
                    "name": "Claude Sonnet 4.5",
                    "provider": "anthropic",
                    "contextWindow": 256000,
                },
            },
        })
    elif t == "get_messages":
        send({
            "id": mid, "type": "response", "command": "get_messages", "success": True,
            "data": {
                "messages": [
                    {"role": "user", "content": "resumed question"},
                    {
                        "role": "assistant",
                        "content": [{"type": "text", "text": "resumed answer"}],
                        "stopReason": "stop",
                        "usage": {"input": 4000, "cacheRead": 96000, "cacheWrite": 1000, "output": 500, "totalTokens": 101500},
                    },
                ],
            },
        })
    elif t == "prompt":
        text = msg.get("message", "")
        send({"id": mid, "type": "response", "command": "prompt", "success": True})
        send({"type": "agent_start"})
        if "turn-one" in text:
            send({"type": "message_start", "message": {"role": "assistant"}})
            send({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "delta": "first reply"}})
            send({
                "type": "message_end",
                "message": {
                    "role": "assistant",
                    "stopReason": "stop",
                    "usage": {"input": 12000, "cacheRead": 108000, "cacheWrite": 4000, "output": 1600, "totalTokens": 125600},
                },
            })
        elif "turn-two" in text:
            send({
                "type": "model_select",
                "model": {"id": "gpt-5.4", "name": "GPT-5.4", "contextWindow": 200000},
            })
            send({"type": "message_start", "message": {"role": "assistant"}})
            send({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "delta": "second reply"}})
            # Omit totalTokens to verify component sum (input + cacheRead + cacheWrite + output).
            send({
                "type": "message_end",
                "message": {
                    "role": "assistant",
                    "stopReason": "stop",
                    "usage": {"input": 5000, "cacheRead": 145000, "cacheWrite": 2000, "output": 800},
                },
            })
            # Error and aborted messages must not overwrite valid usage.
            send({
                "type": "message_end",
                "message": {
                    "role": "assistant",
                    "stopReason": "error",
                    "errorMessage": "transient error",
                    "usage": {"input": 1, "output": 1, "totalTokens": 2},
                },
            })
            send({
                "type": "message_end",
                "message": {
                    "role": "assistant",
                    "stopReason": "aborted",
                    "usage": {"input": 1, "output": 1, "totalTokens": 2},
                },
            })
        send({"type": "agent_end", "messages": [], "willRetry": False})
        send({"type": "agent_settled"})
`
	if err := writeExecFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	calicoHome := filepath.Join(tmp, "calico-home")
	transcriptDir := filepath.Join(calicoHome, "transcripts", "pi")
	logPath := filepath.Join(transcriptDir, "pi-usage-001.jsonl")

	pr, pw := io.Pipe()
	var outBuf bytes.Buffer
	b := &piRPCBridge{
		cfg: acpBridgeConfig{
			Cwd:        tmp,
			CalicoHome: calicoHome,
			Bin:        fakePi,
			Bypass:     true,
		},
		paneID:        "w8:p1",
		transcriptDir: transcriptDir,
		stdin:         pr,
		stdout:        &outBuf,
		stderr:        &outBuf,
	}

	var uAfterTurn1 ctxUsage
	go func() {
		deadline := time.Now().Add(8 * time.Second)
		waitForOut := func(sub string) {
			for time.Now().Before(deadline) {
				b.outMu.Lock()
				has := strings.Contains(outBuf.String(), sub)
				b.outMu.Unlock()
				if has {
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
		}
		waitForOut("❯ ")
		_, _ = pw.Write([]byte("turn-one\r"))
		waitForOut("first reply")
		time.Sleep(50 * time.Millisecond)
		uAfterTurn1 = contextUsage(logPath, "pi", 200000)

		_, _ = pw.Write([]byte("turn-two\r"))
		waitForOut("second reply")
		time.Sleep(50 * time.Millisecond)
		_ = pw.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := b.run(ctx); err != nil {
		t.Fatalf("pi usage bridge run failed: %v\nstdout:\n%s", err, outBuf.String())
	}

	if uAfterTurn1.Used != 125600 || uAfterTurn1.Window != 256000 || uAfterTurn1.Pct() != 49 {
		t.Fatalf("after turn 1 contextUsage = %+v, want Used=125600 Window=256000 Pct=49", uAfterTurn1)
	}

	uFinal := contextUsage(logPath, "pi", 200000)
	if uFinal.Used != 152800 || uFinal.Window != 200000 || uFinal.Pct() != 76 {
		t.Fatalf("after turn 2 contextUsage = %+v, want Used=152800 Window=200000 Pct=76", uFinal)
	}
	if rotate, why := shouldRotateForSize(uFinal, defaultRotatePct); !rotate || why != "pct" {
		t.Fatalf("pi shouldRotateForSize = (%v, %q), want (true, pct)", rotate, why)
	}

	// Verify resume without local JSONL backfills assistant usage + get_state contextWindow.
	_ = os.Remove(logPath)
	prR, pwR := io.Pipe()
	_ = pwR.Close()
	var outR bytes.Buffer
	bR := &piRPCBridge{
		cfg: acpBridgeConfig{
			Cwd:        tmp,
			CalicoHome: calicoHome,
			Bin:        fakePi,
			Bypass:     true,
			Resume:     "pi-usage-001",
		},
		transcriptDir: transcriptDir,
		stdin:         prR,
		stdout:        &outR,
		stderr:        &outR,
	}
	if err := bR.run(ctx); err != nil {
		t.Fatalf("pi resume usage backfill failed: %v", err)
	}
	uResumed := contextUsage(logPath, "pi", 200000)
	if uResumed.Used != 101500 || uResumed.Window != 256000 || uResumed.Pct() != 39 {
		t.Fatalf("resumed pi contextUsage = %+v, want Used=101500 Window=256000 Pct=39", uResumed)
	}
}

func TestPiRPCBridgeCancelTimeoutExitsForRebuild(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	fakePi := filepath.Join(tmp, "fake-pi-stuck")
	script := `#!/usr/bin/env python3
import json, sys

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    t = msg.get("type")
    mid = msg.get("id")
    if t == "get_state":
        send({"id": mid, "type": "response", "command": "get_state", "success": True, "data": {"sessionId": "pi-stuck-1"}})
    elif t == "prompt":
        send({"id": mid, "type": "response", "command": "prompt", "success": True})
        send({"type": "agent_start"})
        send({"type": "message_start", "message": {"role": "assistant"}})
        send({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "contentIndex": 0, "delta": "pi-hanging"}})
    elif t in ("clear_queue", "abort"):
        # Acknowledge RPC but deliberately never emit agent_end / agent_settled.
        send({"id": mid, "type": "response", "command": t, "success": True})
`
	if err := writeExecFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	var outBuf bytes.Buffer
	b := &piRPCBridge{
		cfg: acpBridgeConfig{
			Cwd:        tmp,
			CalicoHome: filepath.Join(tmp, "calico"),
			Bin:        fakePi,
			Bypass:     true,
		},
		transcriptDir: filepath.Join(tmp, "tx"),
		stdin:         pr,
		stdout:        &outBuf,
		stderr:        &outBuf,
		cancelTimeout: 120 * time.Millisecond,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- b.run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	waitOut := func(sub string) {
		for time.Now().Before(deadline) {
			b.outMu.Lock()
			ok := strings.Contains(outBuf.String(), sub)
			b.outMu.Unlock()
			if ok {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %q", sub)
	}
	waitOut("❯ ")
	if _, err := pw.Write([]byte("hang\r")); err != nil {
		t.Fatal(err)
	}
	waitOut("pi-hanging")

	sentEscAt := time.Now()
	if _, err := pw.Write([]byte{0x1b}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "cancel timed out") {
			t.Fatalf("expected pi cancel timed out error, got err=%v", err)
		}
		if elapsed := time.Since(sentEscAt); elapsed < 100*time.Millisecond || elapsed > 4*time.Second {
			t.Fatalf("pi bridge exited in %v after Esc, want shortly after 120ms cancelTimeout", elapsed)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("pi bridge hung after Esc instead of exiting on cancel timeout")
	}
	_ = pw.Close()
}

func TestPiRPCBridgeCancelProgressResetAndGracefulEOFFlush(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	flushMarker := filepath.Join(tmp, "flushed.txt")
	fakePi := filepath.Join(tmp, "fake-pi-wrap")
	script := fmt.Sprintf(`#!/usr/bin/env python3
import json, sys, threading, time

def send(obj):
    sys.stdout.write(json.dumps(obj) + "\n")
    sys.stdout.flush()

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    t = msg.get("type")
    mid = msg.get("id")
    if t == "get_state":
        send({"id": mid, "type": "response", "command": "get_state", "success": True, "data": {"sessionId": "pi-wrap-1"}})
    elif t == "prompt":
        send({"id": mid, "type": "response", "command": "prompt", "success": True})
        send({"type": "agent_start"})
        send({"type": "message_start", "message": {"role": "assistant"}})
        send({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "contentIndex": 0, "delta": "pi-start"}})
    elif t == "clear_queue":
        send({"id": mid, "type": "response", "command": t, "success": True})
    elif t == "abort":
        send({"id": mid, "type": "response", "command": t, "success": True})
        def wrap():
            for i in range(8):
                time.sleep(0.1)
                send({"type": "message_update", "assistantMessageEvent": {"type": "text_delta", "contentIndex": 0, "delta": f"-w{i}"}})
            send({"type": "agent_settled"})
        threading.Thread(target=wrap, daemon=True).start()

# Clean EOF reached (not SIGKILL): flush session marker.
with open(%q, "w") as f:
    f.write("flushed")
`, flushMarker)
	if err := writeExecFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	var outBuf bytes.Buffer
	b := &piRPCBridge{
		cfg:           acpBridgeConfig{Cwd: tmp, CalicoHome: filepath.Join(tmp, "calico"), Bin: fakePi, Bypass: true},
		transcriptDir: filepath.Join(tmp, "tx"),
		stdin:         pr,
		stdout:        &outBuf,
		stderr:        &outBuf,
		cancelTimeout: 600 * time.Millisecond, // progress every 100ms across 800ms: a slow machine's gaps stay well under it
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- b.run(ctx) }()

	deadline := time.Now().Add(8 * time.Second)
	waitOut := func(sub string) {
		for time.Now().Before(deadline) {
			b.outMu.Lock()
			ok := strings.Contains(outBuf.String(), sub)
			b.outMu.Unlock()
			if ok {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %q", sub)
	}
	waitOut("❯ ")
	_, _ = pw.Write([]byte("wrap\r"))
	waitOut("pi-start")
	_, _ = pw.Write([]byte{0x1b})
	waitOut("-w7")
	_ = pw.Close()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("pi bridge must allow active wrap-up progress without cancel timeout, got err=%v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("pi bridge did not exit cleanly after wrap-up")
	}
	if raw, err := os.ReadFile(flushMarker); err != nil || string(raw) != "flushed" {
		t.Fatalf("pi child did not receive graceful EOF to flush session: err=%v raw=%q", err, string(raw))
	}
}

func TestPiRPCBridgeStripsHerdrHookEnv(t *testing.T) {
	t.Setenv("HERDR_ENV", "1")
	t.Setenv("HERDR_SOCKET_PATH", "/tmp/test-pi.sock")
	t.Setenv("HERDR_PANE_ID", "p77")

	tmp := t.TempDir()
	fakePi := filepath.Join(tmp, "fake-pi")
	const script = `#!/usr/bin/env python3
import json, os, sys
with open("child_env.json", "w") as f:
    json.dump(dict(os.environ), f)
for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    if msg.get("type") == "get_state":
        sys.stdout.write(json.dumps({
            "id": msg.get("id"),
            "type": "response",
            "command": "get_state",
            "success": True,
            "data": {
                "sessionId": "pi-env-001",
                "sessionName": "Env Check",
                "thinkingLevel": "high",
                "model": {"id": "claude-sonnet-4-5", "name": "Claude Sonnet 4.5", "provider": "anthropic"},
            },
        }) + "\n")
        sys.stdout.flush()
`
	if err := writeExecFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b := &piRPCBridge{
		cfg: acpBridgeConfig{
			Cwd:        tmp,
			CalicoHome: filepath.Join(tmp, "calico"),
			Bin:        fakePi,
			Bypass:     true,
		},
		transcriptDir: filepath.Join(tmp, "tx"),
		stdin:         strings.NewReader(""),
		stdout:        &out,
		stderr:        &out,
	}
	if err := b.run(ctx); err != nil {
		t.Fatalf("pi bridge run failed: %v\n%s", err, out.String())
	}

	raw, err := os.ReadFile(filepath.Join(tmp, "child_env.json"))
	if err != nil {
		t.Fatalf("read child_env.json: %v", err)
	}
	var env map[string]string
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal child_env.json: %v", err)
	}
	if v, ok := env["HERDR_ENV"]; ok {
		t.Fatalf("pi child env leaked HERDR_ENV=%q", v)
	}
	if v, ok := env["HERDR_SOCKET_PATH"]; ok {
		t.Fatalf("pi child env leaked HERDR_SOCKET_PATH=%q", v)
	}
	if got := env["HERDR_PANE_ID"]; got != "p77" {
		t.Fatalf("pi child env HERDR_PANE_ID = %q, want %q", got, "p77")
	}
}

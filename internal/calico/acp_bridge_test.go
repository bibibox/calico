package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestACPConfigGroupedAndFlat(t *testing.T) {
	var opt acpConfigOption
	raw := `{"id":"model","category":"model","currentValue":"[\"vendor-a\",\"model-lite\"]","options":[{"group":"vendor-a","options":[{"value":"[\"vendor-a\",\"model-lite\"]","name":"Lite"},{"value":"[\"vendor-a\",\"model-pro\"]","name":"Pro"}]},{"group":"other","options":[{"value":"[\"other\",\"model-pro\"]"}]},{"value":"legacy","name":"Legacy"}]}`
	if err := json.Unmarshal([]byte(raw), &opt); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ want, value, label string }{
		{"model-lite", `["vendor-a","model-lite"]`, "Lite"},
		{"model-pro", `["vendor-a","model-pro"]`, "Pro"},
		{"other/model-pro", `["other","model-pro"]`, "other/model-pro"},
		{"legacy", "legacy", "Legacy"},
		{"unknown", "unknown", "unknown"},
	} {
		if v := resolveACPConfigValue(tc.want, opt); v != tc.value || opt.label(v) != tc.label {
			t.Errorf("%s: %s / %s", tc.want, v, opt.label(v))
		}
	}
}

// Prefer an advertised resume method; old agents still load/replay. Retry
// only on method-not-found, in either direction.
func TestACPResumeMethodFallback(t *testing.T) {
	for _, tc := range []struct {
		name, caps           string
		resumeCode, loadCode int
		methods              string
		wantOK               bool
	}{
		{"legacy-load", `{}`, 0, 0, "load", true},
		{"load-advertised", `{"loadSession":true}`, 0, 0, "load", true},
		{"resume-advertised", `{"sessionCapabilities":{"resume":{}}}`, 0, 0, "resume", true},
		{"both-advertised", `{"loadSession":true,"sessionCapabilities":{"resume":{}}}`, 0, 0, "resume", true},
		{"resume-not-found", `{"sessionCapabilities":{"resume":{}}}`, -32601, 0, "resume load", true},
		{"load-not-found", `{}`, 0, -32601, "load resume", true},
		{"resume-session-error", `{"sessionCapabilities":{"resume":{}}}`, -32602, 0, "resume", false},
		{"load-session-error", `{}`, 0, -32602, "load", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "mock")
			script := fmt.Sprintf(`#!/usr/bin/env python3
import json,sys,os
for line in sys.stdin:
    m=json.loads(line)
    method=m["method"]
    with open("methods","a") as f: f.write(method+"\n")
    res={"jsonrpc":"2.0","id":m["id"]}
    if method=="initialize":
        res["result"]={"protocolVersion":1,"agentCapabilities":json.loads('%s')}
    elif method in ("session/load","session/resume"):
        p = m["params"]
        assert os.path.isabs(p["cwd"])
        assert dict(p, cwd=os.path.realpath(p["cwd"])) == {"sessionId":"sid","cwd":os.getcwd(),"mcpServers":[]}
        code = %d if method=="session/resume" else %d
        if code: res["error"]={"code":code,"message":"session error"}
        else:
            if method=="session/load":
                print(json.dumps({"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sid","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"history"}}}}),flush=True)
            res["result"]={}
    else: raise AssertionError(method)
    print(json.dumps(res),flush=True)
`, tc.caps, tc.resumeCode, tc.loadCode)
			if err := writeExecFile(bin, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			txDir := filepath.Join(dir, "tx")
			if err := os.MkdirAll(txDir, 0700); err != nil {
				t.Fatal(err)
			}
			logPath := filepath.Join(txDir, "sid.jsonl")
			oldLog := []byte("{\"type\":\"assistant_chunk\",\"text\":\"history\"}\n")
			if err := os.WriteFile(logPath, oldLog, 0600); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			b := &acpBridge{provider: cursorProvider{}, cfg: acpBridgeConfig{Bin: bin, Cwd: dir, Resume: "sid"}, transcriptDir: txDir, stdin: strings.NewReader(""), stdout: &out, stderr: &out}
			err := b.run(ctx)
			if (err == nil) != tc.wantOK {
				t.Fatalf("run=%v, want success=%v\n%s", err, tc.wantOK, out.String())
			}
			raw, err := os.ReadFile(filepath.Join(dir, "methods"))
			if err != nil {
				t.Fatal(err)
			}
			want := "initialize\n"
			for _, method := range strings.Fields(tc.methods) {
				want += "session/" + method + "\n"
			}
			if string(raw) != want {
				t.Fatalf("methods=%q want %q", raw, want)
			}
			if got, err := os.ReadFile(logPath); err != nil || !bytes.Equal(got, oldLog) {
				t.Fatalf("replayed transcript was duplicated: %s, %v", got, err)
			}
		})
	}
}

// Legacy flat config options and config/set remain usable, including for
// external plugins that describe their choices without launch-time flags.
func TestACPConfigLegacyMethodFallback(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "mock-flat")
	script := `#!/usr/bin/env python3
import json,sys
for line in sys.stdin:
    m=json.loads(line); method=m["method"]
    with open("methods","a") as f: f.write(method+"\n")
    res={"jsonrpc":"2.0","id":m["id"]}
    if method=="initialize":
        res["result"]={"protocolVersion":1,"agentCapabilities":{"loadSession":True}}
    elif method=="session/load":
        res["result"]={"configOptions":[
            {"id":"model","currentValue":"old","options":[{"value":"new","name":"New Model"}]},
            {"id":"thinking","category":"thought_level","currentValue":"low","options":[{"value":"high","name":"High"}]}
        ]}
    elif method=="session/set_config_option":
        res["error"]={"code":-32601,"message":"method not supported"}
    elif method=="session/config/set":
        assert m["params"] in [{"sessionId":"sid","configId":"model","value":"new"},{"sessionId":"sid","configId":"thinking","value":"high"}]
        res["result"]={}
    else: raise AssertionError(method)
    print(json.dumps(res),flush=True)
`
	if err := writeExecFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := &pluginProvider{spec: &AgentPluginSpec{ID: "mock-flat", Label: "Mock Flat", Efforts: []string{"low", "high"}}}
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b := &acpBridge{provider: p, cfg: acpBridgeConfig{Bin: bin, Cwd: dir, Resume: "sid", Model: "new", Effort: "high"}, transcriptDir: filepath.Join(dir, "tx"), stdin: strings.NewReader(""), stdout: &out, stderr: &out}
	if err := b.run(ctx); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "New Model · high") {
		t.Fatalf("banner=%s", out.String())
	}
	raw, err := os.ReadFile(filepath.Join(dir, "methods"))
	if err != nil {
		t.Fatal(err)
	}
	want := "initialize\nsession/load\nsession/set_config_option\nsession/config/set\nsession/set_config_option\nsession/config/set\n"
	if string(raw) != want {
		t.Fatalf("methods=%q want %q", raw, want)
	}
}

// A mock ACP v1.4 agent. No credentials or external service are needed:
// the child asserts exact method names/opaque values and persists evidence
// only after receiving close and EOF, including across process restarts.
const mockACP14 = `#!/usr/bin/env python3
import json, os, sys, time
assert sys.argv[1:] == ["--serve"]
sid = "mock-session"
model = '["vendor-a","model-lite"]'
pro = '["vendor-a","model-pro"]'
effort = "high"
pending = None
closed = False
def send(obj):
    print(json.dumps({"jsonrpc":"2.0", **obj}), flush=True)
def result(rid, obj):
    send({"id": rid, "result": obj})
def update(**update):
    send({"method":"session/update", "params":{"sessionId":sid, "update":update}})
def cfg():
    return [
        {"id":"model", "category":"model", "type":"select", "currentValue":model,
         "options":[{"group":"vendor-a", "name":"Vendor A", "options":[
            {"value":'["vendor-a","model-lite"]', "name":"Model Lite"},
            {"value":pro, "name":"Model Pro"}]}]},
        {"id":"reasoning_effort", "category":"thought_level", "type":"select", "currentValue":effort,
         "options":[{"value":v,"name":v} for v in ["off","low","high","max"]]}
    ]
def evidence(line):
    with open("wire.log", "a") as f:
        f.write(line + "\n")
for raw in sys.stdin:
    msg = json.loads(raw)
    method = msg.get("method")
    mid = msg.get("id")
    p = msg.get("params", {})
    if method:
        evidence(method)
    if method == "initialize":
        result(mid, {"protocolVersion":1, "agentCapabilities":{"sessionCapabilities":{"close":{}, "list":{}, "resume":{}}}, "authMethods":[]})
    elif method == "session/new":
        assert os.path.isabs(p["cwd"])
        assert dict(p, cwd=os.path.realpath(p["cwd"])) == {"cwd":os.getcwd(), "mcpServers":[]}
        result(mid, {"sessionId":sid, "configOptions":cfg()})
    elif method == "session/resume":
        assert os.path.isabs(p["cwd"])
        assert dict(p, cwd=os.path.realpath(p["cwd"])) == {"sessionId":sid,"cwd":os.getcwd(),"mcpServers":[]}
        with open("persisted.json") as f:
            model, effort = json.load(f)
        result(mid, {"configOptions":cfg()})
    elif method == "session/set_config_option":
        assert p["sessionId"] == sid
        if p["configId"] == "model" and p["value"] == pro:
            model = p["value"]
            # A model change can change the effort selection.
            effort = "low"
        elif p["configId"] == "reasoning_effort" and p["value"] == "max":
            effort = p["value"]
        else:
            send({"id":mid, "error":{"code":-32602,"message":"unknown model or effort option"}})
            continue
        evidence(p["configId"]+"="+p["value"])
        options = cfg()
        if p["configId"] == "model":
            # Some agents omit currentValue in the updated config options.
            del options[0]["currentValue"]
        result(mid, {"configOptions":options})
    elif method == "session/prompt":
        assert p["sessionId"] == sid and len(p["prompt"]) == 1
        text = p["prompt"][0]["text"]
        if text == "line one\nline two":
            pending = mid
            update(sessionUpdate="tool_call", toolCallId="call-1", title="bash", kind="execute", status="pending", rawInput={"command":"ls"})
            send({"id":100,"method":"session/request_permission","params":{
                "sessionId":sid,"toolCall":{"toolCallId":"call-1"},
                "options":[{"optionId":"allow-once","name":"Allow once","kind":"allow_once"},
                           {"optionId":"reject-once","name":"Reject","kind":"reject_once"}]}})
        elif text == "cancel me":
            pending = mid
            update(sessionUpdate="agent_message_chunk", content={"type":"text","text":"cancellable"})
        elif text in ("second turn", "resumed turn"):
            update(sessionUpdate="agent_message_chunk", content={"type":"text","text":text+" OK"})
            result(mid, {"stopReason":"end_turn"})
        else:
            raise AssertionError(text)
    elif method is None and mid == 100:
        assert msg["result"]["outcome"] == {"outcome":"selected","optionId":"allow-once"}
        evidence("allow-once")
        update(sessionUpdate="tool_call_update", toolCallId="call-1", status="completed",rawOutput="ok")
        update(sessionUpdate="agent_thought_chunk",content={"type":"text","text":"thinking"})
        update(sessionUpdate="agent_message_chunk",content={"type":"text","text":"first turn OK"})
        update(sessionUpdate="usage_update",used=123,size=1000000)
        result(pending, {"stopReason":"end_turn"})
        pending = None
    elif method == "session/cancel":
        assert p["sessionId"] == sid and pending is not None
        result(pending, {"stopReason":"cancelled"})
        pending = None
    elif method == "session/close":
        assert p == {"sessionId":sid}
        closed = True
        result(mid, {})
    else:
        send({"id":mid,"error":{"code":-32601,"message":"method not supported"}})
assert closed
# Flush after EOF, not earlier; killing the child prematurely loses state.
time.sleep(0.1)
with open("persisted.json", "w") as f:
    json.dump([model, effort], f)
evidence("EOF flushed")
`

func TestACP14ExternalPluginEndToEnd(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "mock-acp14")
	if err := writeExecFile(bin, []byte(mockACP14), 0700); err != nil {
		t.Fatal(err)
	}
	// Exercise the real registry rather than a special built-in provider.
	calicoHome := filepath.Join(dir, "calico")
	agentsDir := filepath.Join(calicoHome, "agents")
	if err := os.MkdirAll(agentsDir, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := AgentPluginSpec{
		ID: "mock-acp14", Label: "Mock ACP 1.4", Protocol: "acp",
		Command: bin, Args: []string{"--serve"},
		Models:       []AgentPluginModel{{ID: "model-pro"}},
		DefaultModel: "model-pro", Efforts: []string{"low", "high", "max"}, DefaultEffort: "max",
	}
	rawManifest, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "mock-acp14.json"), rawManifest, 0600); err != nil {
		t.Fatal(err)
	}
	provider := pluginACPProviderForKind(manifest.ID, calicoHome, dir)
	if provider == nil {
		t.Fatal("external ACP plugin not discovered")
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relativeCwd, err := filepath.Rel(cwd, dir)
	if err != nil {
		t.Fatal(err)
	}
	txDir := filepath.Join(calicoHome, "transcripts", provider.Kind())
	sock := filepath.Join(dir, "h.sock")
	var mu sync.Mutex
	var states []string
	startFakeHerdrSocket(t, sock, func(method string, params map[string]any) (any, *HerdrError, bool) {
		if method == "pane.report_agent" {
			mu.Lock()
			states = append(states, params["state"].(string))
			mu.Unlock()
		}
		return map[string]any{"type": "ok"}, nil, false
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	var out bytes.Buffer
	b := &acpBridge{
		provider: provider, cfg: acpBridgeConfig{Bin: bin, Cwd: relativeCwd, CalicoHome: calicoHome},
		herdrSock: sock, paneID: "w1:p1", transcriptDir: txDir, stdin: r, stdout: &out, stderr: &out,
	}
	done := make(chan error, 1)
	go func() { done <- b.run(ctx) }()
	readOut := func() string { b.outMu.Lock(); defer b.outMu.Unlock(); return out.String() }
	wait := func(pred func(string) bool) string {
		t.Helper()
		for ctx.Err() == nil {
			v := readOut()
			if pred(v) {
				return v
			}
			select {
			case err := <-done:
				t.Fatalf("bridge stopped early: %v\n%s", err, v)
			case <-time.After(10 * time.Millisecond):
			}
		}
		t.Fatalf("timed out waiting for output: %s", readOut())
		return ""
	}
	write := func(s string) {
		t.Helper()
		if _, err := io.WriteString(w, s); err != nil {
			t.Fatal(err)
		}
	}
	wait(func(v string) bool {
		return strings.Contains(v, "Model Pro · max") && strings.Contains(v, "❯ ")
	})
	meta, ok := readACPPaneMeta(txDir, "w1:p1")
	if !ok || meta.Model != "Model Pro" || meta.Effort != "max" || meta.Cwd != dir {
		t.Fatalf("meta=%+v", meta)
	}
	write("\x1b[200~line one\nline two\x1b[201~\r")
	menu := wait(func(v string) bool { return strings.Contains(v, "Allow once") && strings.Contains(v, "Reject") })
	ap := parseApproval(menu)
	if !strings.Contains(menu, "请求执行权限：bash") || !strings.Contains(menu, "ls") || len(ap.Choices) != 2 || !screenAsks(menu) {
		t.Fatalf("approval: %+v\n%s", ap, menu)
	}
	write("1")
	wait(func(v string) bool { return strings.Contains(v, "first turn OK") && strings.HasSuffix(v, "❯ ") })
	write("second turn\r")
	wait(func(v string) bool { return strings.Contains(v, "second turn OK") && strings.HasSuffix(v, "❯ ") })
	write("cancel me\r")
	wait(func(v string) bool { return strings.Contains(v, "cancellable") })
	write("\x1b")
	wait(func(v string) bool { return strings.Contains(v, "cancellable") && strings.HasSuffix(v, "❯ ") })
	_ = w.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("bridge failed: %v\n%s", err, readOut())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	mu.Lock()
	gotStates := append([]string{}, states...)
	mu.Unlock()
	for _, state := range []string{"idle", "working", "blocked"} {
		if !slices.Contains(gotStates, state) {
			t.Fatalf("missing %s: %v", state, gotStates)
		}
	}
	logPath := filepath.Join(txDir, "mock-session.jsonl")
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"used":123`)) || !bytes.Contains(raw, []byte(`"window":1000000`)) {
		t.Fatalf("missing usage in transcript: %s", raw)
	}
	var resumedOut bytes.Buffer
	resumed := &acpBridge{provider: provider, cfg: acpBridgeConfig{Bin: bin, Cwd: relativeCwd, CalicoHome: calicoHome, Resume: "mock-session"}, transcriptDir: txDir, stdin: strings.NewReader("resumed turn\n"), stdout: &resumedOut, stderr: &resumedOut}
	if err := resumed.run(ctx); err != nil {
		t.Fatalf("resume: %v\n%s", err, resumedOut.String())
	}
	if !strings.Contains(resumedOut.String(), "Model Pro · max") || !strings.Contains(resumedOut.String(), "resumed turn OK") {
		t.Fatalf("resume output=%s", resumedOut.String())
	}
	after, err := os.ReadFile(logPath)
	if err != nil || !bytes.HasPrefix(after, raw) || bytes.Count(after, []byte("first turn OK")) != 1 || bytes.Count(after, []byte("resumed turn OK")) != 1 {
		t.Fatalf("resume transcript=%s, %v", after, err)
	}
	wire, err := os.ReadFile(filepath.Join(dir, "wire.log"))
	if err != nil {
		t.Fatal(err)
	}
	want := "initialize\nsession/new\nsession/set_config_option\nmodel=[\"vendor-a\",\"model-pro\"]\nsession/set_config_option\nreasoning_effort=max\nsession/prompt\nallow-once\nsession/prompt\nsession/prompt\nsession/cancel\nsession/close\nEOF flushed\ninitialize\nsession/resume\nsession/prompt\nsession/close\nEOF flushed\n"
	if string(wire) != want {
		t.Fatalf("wire:\n%s\nwant:\n%s", wire, want)
	}
}

func TestACPBridgeCancelTimeoutExitsForRebuild(t *testing.T) {
	if defaultBridgeCancelTimeout != 10*time.Second {
		t.Fatalf("defaultBridgeCancelTimeout = %v, want 10s", defaultBridgeCancelTimeout)
	}
	dir := t.TempDir()
	mockBin := filepath.Join(dir, "mock-acp-stuck-cancel")
	const stuckScript = `#!/usr/bin/env python3
import json, sys, time

def send(obj):
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", **obj}) + "\n")
    sys.stdout.flush()

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method")
    if method == "initialize":
        send({"id": mid, "result": {"protocolVersion": 1, "agentCapabilities": {}}})
    elif method == "session/new":
        send({"id": mid, "result": {"sessionId": "sid-stuck-1"}})
    elif method == "session/prompt":
        # Deliberately never respond, even after session/cancel arrives.
        send({"method": "session/update", "params": {"sessionId": "sid-stuck-1", "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "hanging..."}}}})
    elif method == "session/cancel":
        # Ignore cancel to simulate a stuck network socket inside the child.
        pass
`
	if err := writeExecFile(mockBin, []byte(stuckScript), 0o700); err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	var out bytes.Buffer
	b := &acpBridge{
		provider: &pluginProvider{spec: &AgentPluginSpec{
			ID:       "mock-acp",
			Label:    "Mock ACP",
			Protocol: "acp",
		}},
		cfg:           acpBridgeConfig{Cwd: dir, CalicoHome: dir, Bin: mockBin, Bypass: true},
		transcriptDir: filepath.Join(dir, "tx"),
		stdin:         pr,
		stdout:        &out,
		stderr:        &out,
		cancelTimeout: 120 * time.Millisecond,
	}
	readOut := func() string {
		b.outMu.Lock()
		defer b.outMu.Unlock()
		return out.String()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- b.run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(readOut(), "❯ ") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, err := io.WriteString(pw, "hang please\r"); err != nil {
		t.Fatal(err)
	}
	for time.Now().Before(deadline) {
		if strings.Contains(readOut(), "hanging...") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	sentEscAt := time.Now()
	if _, err := pw.Write([]byte{0x1b}); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "cancel timed out") {
			t.Fatalf("expected cancel timed out exit error, got err=%v\noutput:\n%s", err, readOut())
		}
		if elapsed := time.Since(sentEscAt); elapsed < 100*time.Millisecond || elapsed > 4*time.Second {
			t.Fatalf("bridge exited in %v after Esc, want shortly after 120ms cancelTimeout", elapsed)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("acp bridge hung after Esc instead of exiting on cancel timeout\noutput:\n%s", readOut())
	}
	_ = pw.Close()
}

func TestACPBridgeCancelWatchdogResetsOnProgress(t *testing.T) {
	dir := t.TempDir()
	mockBin := filepath.Join(dir, "mock-acp-slow-wrap")
	const script = `#!/usr/bin/env python3
import json, sys, threading, time

def send(obj):
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", **obj}) + "\n")
    sys.stdout.flush()

prompt_id = None
for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    msg = json.loads(line)
    mid = msg.get("id")
    method = msg.get("method")
    if method == "initialize":
        send({"id": mid, "result": {"protocolVersion": 1, "agentCapabilities": {}}})
    elif method == "session/new":
        send({"id": mid, "result": {"sessionId": "sid-wrap-1"}})
    elif method == "session/prompt":
        prompt_id = mid
        send({"method": "session/update", "params": {"sessionId": "sid-wrap-1", "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "start"}}}})
    elif method == "session/cancel":
        # Emit progress every 100ms across 800ms (> 600ms watchdog), then finish cleanly.
        pid = prompt_id
        def finish():
            for i in range(8):
                time.sleep(0.1)
                send({"method": "session/update", "params": {"sessionId": "sid-wrap-1", "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": f"-p{i}"}}}})
            send({"id": pid, "result": {"stopReason": "cancelled"}})
        threading.Thread(target=finish, daemon=True).start()
`
	if err := writeExecFile(mockBin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	var out bytes.Buffer
	b := &acpBridge{
		provider:      &pluginProvider{spec: &AgentPluginSpec{ID: "mock-acp", Label: "Mock ACP", Protocol: "acp"}},
		cfg:           acpBridgeConfig{Cwd: dir, CalicoHome: dir, Bin: mockBin, Bypass: true},
		transcriptDir: filepath.Join(dir, "tx"),
		stdin:         pr,
		stdout:        &out,
		stderr:        &out,
		cancelTimeout: 600 * time.Millisecond, // a slow machine's gaps stay well under it
	}
	readOut := func() string {
		b.outMu.Lock()
		defer b.outMu.Unlock()
		return out.String()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- b.run(ctx) }()

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(readOut(), "❯ ") {
		time.Sleep(15 * time.Millisecond)
	}
	_, _ = io.WriteString(pw, "wrap cleanly\r")
	for time.Now().Before(deadline) && !strings.Contains(readOut(), "start") {
		time.Sleep(15 * time.Millisecond)
	}
	_, _ = pw.Write([]byte{0x1b})
	for time.Now().Before(deadline) && !strings.Contains(readOut(), "-p7") {
		time.Sleep(15 * time.Millisecond)
	}
	_ = pw.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("bridge must not kill active wrap-up while progress streams, got err=%v\noutput:\n%s", err, readOut())
		}
	case <-time.After(4 * time.Second):
		t.Fatal("bridge did not exit cleanly on EOF after wrap-up")
	}
}

func TestACPBridgeStripsHerdrHookEnv(t *testing.T) {
	t.Setenv("HERDR_ENV", "1")
	t.Setenv("HERDR_SOCKET_PATH", "/tmp/test.sock")
	t.Setenv("HERDR_PANE_ID", "p42")

	const mockEnvACP = `#!/usr/bin/env python3
import json, os, sys
with open("child_env.json", "w") as f:
    json.dump(dict(os.environ), f)
for raw in sys.stdin:
    m = json.loads(raw)
    method = m.get("method")
    mid = m.get("id")
    if method == "initialize":
        print(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentCapabilities": {}}}), flush=True)
    elif method == "session/new":
        print(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": "sid-env"}}), flush=True)
    elif method == "session/close":
        print(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {}}), flush=True)
`
	providers := []struct {
		name     string
		provider acpProvider
	}{
		{
			name: "pluginProvider",
			provider: &pluginProvider{spec: &AgentPluginSpec{
				ID:       "agy-acp",
				Label:    "Agy ACP",
				Protocol: "acp",
			}},
		},
		{name: "cursorProvider", provider: cursorProvider{}},
		{name: "ompProvider", provider: ompProvider{}},
		{name: "doubaoProvider", provider: doubaoProvider{}},
	}

	for _, tc := range providers {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "mock-acp")
			if err := writeExecFile(bin, []byte(mockEnvACP), 0o700); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			b := &acpBridge{
				provider:      tc.provider,
				cfg:           acpBridgeConfig{Bin: bin, Cwd: dir, CalicoHome: filepath.Join(dir, "calico")},
				transcriptDir: filepath.Join(dir, "tx"),
				stdin:         strings.NewReader(""),
				stdout:        &out,
				stderr:        &out,
			}
			if err := b.run(ctx); err != nil {
				t.Fatalf("run: %v\n%s", err, out.String())
			}
			raw, err := os.ReadFile(filepath.Join(dir, "child_env.json"))
			if err != nil {
				t.Fatalf("read child_env.json: %v", err)
			}
			var env map[string]string
			if err := json.Unmarshal(raw, &env); err != nil {
				t.Fatalf("unmarshal child_env.json: %v", err)
			}
			if v, ok := env["HERDR_ENV"]; ok {
				t.Fatalf("child env leaked HERDR_ENV=%q", v)
			}
			if v, ok := env["HERDR_SOCKET_PATH"]; ok {
				t.Fatalf("child env leaked HERDR_SOCKET_PATH=%q", v)
			}
			if got := env["HERDR_PANE_ID"]; got != "p42" {
				t.Fatalf("child env HERDR_PANE_ID = %q, want %q", got, "p42")
			}
		})
	}
}

func TestACPBridgeIdleEscReReportsIdle(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "mock-acp")
	const script = `#!/usr/bin/env python3
import json, sys
for raw in sys.stdin:
    m = json.loads(raw)
    method = m.get("method")
    mid = m.get("id")
    if method == "initialize":
        print(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentCapabilities": {}}}), flush=True)
    elif method == "session/new":
        print(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": "sid-esc"}}), flush=True)
    elif method == "session/close":
        print(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {}}), flush=True)
`
	if err := writeExecFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	sock := filepath.Join(dir, "h.sock")
	var mu sync.Mutex
	var idleReports int
	idleCh := make(chan int, 8)
	startFakeHerdrSocket(t, sock, func(method string, params map[string]any) (any, *HerdrError, bool) {
		if method == "pane.report_agent" {
			if st, _ := params["state"].(string); st == "idle" {
				mu.Lock()
				idleReports++
				n := idleReports
				mu.Unlock()
				select {
				case idleCh <- n:
				default:
				}
			}
		}
		return map[string]any{"type": "ok"}, nil, false
	})

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()

	var out bytes.Buffer
	b := &acpBridge{
		provider: &pluginProvider{spec: &AgentPluginSpec{
			ID:       "agy-acp",
			Label:    "Agy ACP",
			Protocol: "acp",
		}},
		cfg:           acpBridgeConfig{Bin: bin, Cwd: dir, CalicoHome: filepath.Join(dir, "calico")},
		herdrSock:     sock,
		paneID:        "w1:p1",
		transcriptDir: filepath.Join(dir, "tx"),
		stdin:         r,
		stdout:        &out,
		stderr:        &out,
	}
	done := make(chan error, 1)
	go func() { done <- b.run(ctx) }()

	waitIdleCount := func(want int) {
		t.Helper()
		deadline := time.After(4 * time.Second)
		for {
			mu.Lock()
			got := idleReports
			mu.Unlock()
			if got >= want {
				return
			}
			select {
			case err := <-done:
				t.Fatalf("bridge exited early while waiting for %d idle reports: %v\n%s", want, err, out.String())
			case <-idleCh:
			case <-deadline:
				mu.Lock()
				got = idleReports
				mu.Unlock()
				t.Fatalf("timed out waiting for %d idle reports, got %d", want, got)
			}
		}
	}

	// Wait for initial startup idle report.
	waitIdleCount(1)

	// Send bare Esc while idle (!working); bridge must re-report pane.report_agent(state="idle").
	if _, err := io.WriteString(w, "\x1b"); err != nil {
		t.Fatal(err)
	}
	waitIdleCount(2)

	_ = w.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("bridge failed: %v\n%s", err, out.String())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

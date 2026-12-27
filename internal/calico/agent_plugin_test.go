package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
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

func writeExecutable(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := writeExecFile(p, []byte(body), 0o755); err != nil {
		t.Fatalf("write executable %s: %v", p, err)
	}
	return p
}

func TestDiscoverAgentPluginsAndValidation(t *testing.T) {
	t.Parallel()
	calicoHome := t.TempDir()
	agentsDir := filepath.Join(calicoHome, "agents")
	if err := os.MkdirAll(agentsDir, 0o700); err != nil {
		t.Fatal(err)
	}

	writeJSONFile := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(agentsDir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	// Valid standalone ACP plugin
	writeJSONFile("01-custom-acp.json", `{
		"id": "custom-acp",
		"label": "Custom ACP",
		"protocol": "acp",
		"icon": "spark",
		"command": "/usr/bin/env",
		"args": ["mock-acp"],
		"env": {"CUSTOM_ENDPOINT": "http://127.0.0.1:9100"},
		"models": ["model-a", {"id": "model-b", "label": "Model B", "efforts": ["low", "high"]}],
		"models_command": ["--models", "--json"],
		"default_model": "model-a",
		"model_env": "CUSTOM_MODEL"
	}`)

	// Valid built-in TUI override (alias "antigravity" -> canonical "agy")
	writeJSONFile("02-agy-override.json", `{
		"id": "antigravity",
		"protocol": "tui",
		"command": "my-agy-launcher",
		"args": ["--profile", "dev"],
		"env": {"MY_ENV": "1"},
		"detect_as": "agy"
	}`)

	// Valid standalone TUI plugin
	writeJSONFile("03-my-tui.json", `{
		"id": "my-tui",
		"label": "My TUI",
		"protocol": "tui",
		"command": "my-tui-cli",
		"detect_as": "none"
	}`)

	// Duplicate ID (must be skipped with error, keeping 01-custom-acp.json)
	writeJSONFile("04-dup.json", `{"id":"custom-acp","protocol":"acp","command":"/bin/true"}`)

	// Invalid files: malformed JSON, reserved ID, built-in with ACP, shell metacharacters, bad env key
	writeJSONFile("05-broken.json", `{not-json`)
	writeJSONFile("06-reserved.json", `{"id":"shell","protocol":"acp","command":"/bin/true"}`)
	writeJSONFile("07-builtin-acp.json", `{"id":"codex","protocol":"acp","command":"/bin/true"}`)
	writeJSONFile("08-bad-cmd.json", `{"id":"bad-cmd","protocol":"acp","command":"foo; rm -rf /"}`)
	writeJSONFile("09-bad-env.json", `{"id":"bad-env","protocol":"acp","command":"/bin/true","env":{"123BAD":"x"}}`)
	writeJSONFile("10-multiline-env.json", `{"id":"bad-env2","protocol":"acp","command":"/bin/true","env":{"OK":"line1\nline2"}}`)
	writeJSONFile(".hidden.json", `{"id":"hidden","protocol":"acp","command":"/bin/true"}`)
	writeJSONFile("readme.txt", `ignored`)

	cat := DiscoverAgentPlugins(calicoHome)
	if len(cat.Plugins) != 3 {
		t.Fatalf("valid plugins = %d, want 3: %+v", len(cat.Plugins), cat.Plugins)
	}
	if len(cat.Errors) != 7 {
		t.Fatalf("error count = %d, want 7: %+v", len(cat.Errors), cat.Errors)
	}

	byID := map[string]*AgentPluginSpec{}
	for _, p := range cat.Plugins {
		byID[p.ID] = p
	}
	acp := byID["custom-acp"]
	if acp == nil || acp.Protocol != "acp" || acp.BuiltinOverride || acp.ModelEnv != "CUSTOM_MODEL" || len(acp.Models) != 2 {
		t.Fatalf("custom-acp parsed wrong: %+v", acp)
	}
	agyOv := byID["agy"]
	if agyOv == nil || !agyOv.BuiltinOverride || agyOv.Protocol != "tui" || agyOv.Command != "my-agy-launcher" {
		t.Fatalf("agy override parsed wrong: %+v", agyOv)
	}
	tui := byID["my-tui"]
	if tui == nil || tui.BuiltinOverride || tui.Protocol != "tui" || tui.DetectAs != "none" {
		t.Fatalf("my-tui parsed wrong: %+v", tui)
	}
}

func TestBuildCustomCommandLinePrecedenceAndQuoting(t *testing.T) {
	t.Parallel()
	ov := EngineLaunchOverride{
		Command: "~/bin/my-codex-launcher",
		Args:    []string{"--profile", "team alpha"},
		Env: map[string]string{
			"Z_VAR": "hello world",
			"A_VAR": "x'y",
		},
	}
	line := buildCustomCommandLine(ov, "codex", []string{"-m", "demo-model", "--dangerously-bypass-approvals-and-sandbox"}, "/home/tester")
	want := `A_VAR='x'\''y' Z_VAR='hello world' HERDR_AGENT=codex /home/tester/bin/my-codex-launcher --profile 'team alpha' -m demo-model --dangerously-bypass-approvals-and-sandbox`
	if line != want {
		t.Fatalf("command line =\n  %s\nwant\n  %s", line, want)
	}

	// detect_as="none" omits HERDR_AGENT completely.
	ovNone := EngineLaunchOverride{Command: "my-cli", DetectAs: "none"}
	if got := buildCustomCommandLine(ovNone, "codex", []string{"--flag"}, "/home/tester"); got != "my-cli --flag" {
		t.Fatalf("detect_as=none line = %q, want %q", got, "my-cli --flag")
	}
}

func TestEngineOverridesValidationAndSettingsAPI(t *testing.T) {
	t.Parallel()
	srv, sp := newHandoverTestSuper(t)

	// Valid save with alias normalization ("antigravity" -> "agy")
	payload := map[string]any{
		"settings": map[string]any{
			"router_kind": "claude",
			"worker_kind": "codex",
			"worker_cwd":  "~",
			"engine_overrides": map[string]any{
				"codex": map[string]any{
					"command": "my-codex-launcher",
					"args":    []string{"--profile", "dev"},
					"env":     map[string]string{"MY_GW": "https://gateway.example.com"},
				},
				"antigravity": map[string]any{
					"command":   "/usr/local/bin/my-agy",
					"detect_as": "agy",
				},
			},
		},
	}
	raw, _ := json.Marshal(payload)
	rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/settings", string(raw))
	if rec.Code != http.StatusOK {
		t.Fatalf("save valid overrides = %d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	gotOv := cloneEngineOverrides(sp.st.Settings.EngineOverrides)
	sp.mu.Unlock()
	if gotOv["codex"].Command != "my-codex-launcher" || !slices.Equal(gotOv["codex"].Args, []string{"--profile", "dev"}) {
		t.Fatalf("persisted codex override = %+v", gotOv["codex"])
	}
	if gotOv["agy"].Command != "/usr/local/bin/my-agy" {
		t.Fatalf("antigravity alias did not normalize to agy: %+v", gotOv)
	}

	// Invalid overrides must fail with 400 and leave persisted settings untouched.
	badCases := []map[string]any{
		{"codex": map[string]any{"command": "bad cmd with space"}},
		{"codex": map[string]any{"command": "foo;evil"}},
		{"unknown-kind": map[string]any{"command": "my-bin"}},
		{"codex": map[string]any{"command": "my-bin", "env": map[string]string{"BAD-KEY": "1"}}},
		{"codex": map[string]any{"command": "my-bin", "env": map[string]string{"OK": "a\nb"}}},
	}
	for i, bc := range badCases {
		b, _ := json.Marshal(map[string]any{"settings": map[string]any{
			"router_kind":      "claude",
			"worker_kind":      "codex",
			"engine_overrides": bc,
		}})
		rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/settings", string(b))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("case %d: status = %d, want 400 body=%s", i, rec.Code, rec.Body.String())
		}
		if decodeEngineBody(t, rec)["code"] != "invalid_engine_override" {
			t.Fatalf("case %d: code = %v, want invalid_engine_override", i, decodeEngineBody(t, rec)["code"])
		}
	}

	// Clearing override command removes entry cleanly.
	clearRaw, _ := json.Marshal(map[string]any{"settings": map[string]any{
		"router_kind":      "claude",
		"worker_kind":      "codex",
		"engine_overrides": map[string]any{"codex": map[string]any{"command": ""}},
	}})
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/settings", string(clearRaw))
	if rec.Code != http.StatusOK {
		t.Fatalf("clear overrides = %d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	afterClear := sp.st.Settings.EngineOverrides
	sp.mu.Unlock()
	if len(afterClear) != 0 {
		t.Fatalf("expected cleared engine_overrides, got %+v", afterClear)
	}
}

func TestPluginDynamicModelsAndHTTP(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	home := t.TempDir()
	dataDir := filepath.Join(home, ".calico")
	agentsDir := filepath.Join(dataDir, "agents")
	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(agentsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}

	mockBin := writeExecutable(t, binDir, "mock-acp-models", `#!/bin/sh
if [ "$1" = "--models" ] && [ "$2" = "--json" ]; then
  if [ "$MOCK_PLUGIN_TAG" != "verified" ]; then
    echo "missing env" >&2
    exit 1
  fi
  cat <<'EOF'
[
  {"key": "demo-fast", "display_name": "Demo Fast", "compatible": true},
  {"key": "demo-reason-xhigh", "display_name": "Demo Reason XHigh", "compatible": true},
  {"key": "demo-broken", "display_name": "Deprecated", "compatible": false}
]
EOF
  exit 0
fi
exit 1
`)

	manifest := map[string]any{
		"id":             "mock-acp",
		"label":          "Mock ACP",
		"protocol":       "acp",
		"command":        mockBin,
		"env":            map[string]string{"MOCK_PLUGIN_TAG": "verified"},
		"models_command": []string{"--models", "--json"},
		"default_model":  "demo-reason-xhigh",
	}
	mb, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(agentsDir, "mock-acp.json"), mb, 0o600); err != nil {
		t.Fatal(err)
	}

	srv := &Server{home: home, dataDir: dataDir, token: "tok"}
	mux := http.NewServeMux()
	srv.machineRoutes(mux, func(h http.HandlerFunc) http.Handler { return h })

	req := httptest.NewRequest(http.MethodGet, "/api/models?kind=mock-acp&refresh=1", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/models?kind=mock-acp = %d body=%s", rec.Code, rec.Body.String())
	}
	var info ModelInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatalf("decode models: %v", err)
	}
	if info.Kind != "mock-acp" || info.Default != "demo-reason-xhigh" {
		t.Fatalf("unexpected ModelInfo header: %+v", info)
	}
	if len(info.Models) != 2 || info.Models[0].ID != "demo-fast" || info.Models[1].ID != "demo-reason-xhigh" {
		t.Fatalf("expected 2 compatible models, got %+v", info.Models)
	}
}

func TestReadACPLine2MiBAndOversizeDrain(t *testing.T) {
	t.Parallel()
	// 1) A 400 KiB JSON line (well above old 256 KiB buffer) must read intact.
	bigPayload := strings.Repeat("a", 400*1024)
	line1 := `{"jsonrpc":"2.0","id":1,"result":{"text":"` + bigPayload + `"}}` + "\n"
	// 2) An oversize (>2 MiB) line must be skipped cleanly without breaking subsequent lines.
	hugeLine := `{"jsonrpc":"2.0","method":"session/update","params":"` + strings.Repeat("b", acpMaxFrameBytes+1024) + `"}` + "\n"
	// 3) Trailing small line after the oversize frame must still arrive intact.
	line3 := `{"jsonrpc":"2.0","id":2,"result":{"ok":true}}` + "\n"

	r := bufio.NewReaderSize(strings.NewReader(line1+hugeLine+line3), acpReadBufBytes)

	got1, over1, err1 := readACPLine(r, acpMaxFrameBytes)
	if err1 != nil || over1 || string(got1) != line1 {
		t.Fatalf("line1 failed: len=%d over=%v err=%v", len(got1), over1, err1)
	}
	got2, over2, err2 := readACPLine(r, acpMaxFrameBytes)
	if err2 != nil || !over2 || len(got2) != 0 {
		t.Fatalf("line2 expected oversize skip: len=%d over=%v err=%v", len(got2), over2, err2)
	}
	got3, over3, err3 := readACPLine(r, acpMaxFrameBytes)
	if err3 != nil || over3 || string(got3) != line3 {
		t.Fatalf("line3 after oversize failed: got=%q over=%v err=%v", string(got3), over3, err3)
	}
}

func TestFakeACPPluginBridgeE2E(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}

	home := t.TempDir()
	calicoHome := filepath.Join(home, ".calico")
	agentsDir := filepath.Join(calicoHome, "agents")
	binDir := filepath.Join(home, "bin")
	workDir := filepath.Join(home, "work")
	for _, d := range []string{agentsDir, binDir, workDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	envEvidence := filepath.Join(home, "acp-env.json")
	mockACP := writeExecutable(t, binDir, "mock-acp-server", `#!/usr/bin/env python3
import json, os, sys

with open(os.environ["MOCK_EVIDENCE_FILE"], "w", encoding="utf-8") as f:
    json.dump({
        "model_env": os.environ.get("MOCK_ACP_MODEL", ""),
        "custom_env": os.environ.get("MOCK_CUSTOM_FLAG", ""),
        "argv": sys.argv[1:],
    }, f)

current_model = "server-initial-model"
config_set_calls = []

def send(obj):
    sys.stdout.write(json.dumps(obj, separators=(",", ":")) + "\n")
    sys.stdout.flush()

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    mid = msg.get("id")
    method = msg.get("method", "")
    params = msg.get("params") or {}
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentInfo": {"name": "mock-acp", "version": "0.1"}}})
    elif method == "session/new":
        send({
            "jsonrpc": "2.0",
            "id": mid,
            "result": {
                "sessionId": "mock-sess-001",
                "models": {
                    "currentModelId": current_model,
                    "availableModels": [
                        {"modelId": "server-initial-model", "name": "Initial"},
                        {"modelId": "demo-xhigh", "name": "Demo XHigh"},
                    ],
                },
                "configOptions": [{
                    "id": "model",
                    "category": "model",
                    "currentValue": current_model,
                    "options": [
                        {"value": "server-initial-model", "name": "Initial"},
                        {"value": "demo-xhigh", "name": "Demo XHigh"},
                    ],
                }],
            },
        })
    elif method == "session/config/set":
        if params.get("configId") == "model":
            current_model = params.get("value", current_model)
            config_set_calls.append(current_model)
        send({"jsonrpc": "2.0", "id": mid, "result": {}})
    elif method == "session/prompt":
        # Emit a >350 KiB single-line chunk to exercise the 2 MiB frame reader.
        big_pad = "x" * (350 * 1024)
        send({
            "jsonrpc": "2.0",
            "method": "session/update",
            "params": {
                "sessionId": "mock-sess-001",
                "update": {
                    "sessionUpdate": "agent_message_chunk",
                    "messageId": "m1",
                    "content": {"type": "text", "text": f"MODEL={current_model}|SET={len(config_set_calls)}|PAD={big_pad}|END"},
                },
            },
        })
        send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
    else:
        send({"jsonrpc": "2.0", "id": mid, "error": {"code": -32601, "message": "method not supported"}})
`)

	manifest := map[string]any{
		"id":            "mock-acp",
		"label":         "Mock ACP",
		"protocol":      "acp",
		"command":       mockACP,
		"args":          []string{"--serve"},
		"env":           map[string]string{"MOCK_CUSTOM_FLAG": "yes", "MOCK_EVIDENCE_FILE": envEvidence},
		"default_model": "demo-xhigh",
		"model_env":     "MOCK_ACP_MODEL",
	}
	mb, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(agentsDir, "mock-acp.json"), mb, 0o600); err != nil {
		t.Fatal(err)
	}

	prov := pluginACPProviderForKind("mock-acp", calicoHome, home)
	if prov == nil {
		t.Fatal("pluginACPProviderForKind returned nil")
	}

	var stdoutBuf, stderrBuf bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	b := &acpBridge{
		provider: prov,
		cfg: acpBridgeConfig{
			Bin:        mockACP,
			Cwd:        workDir,
			CalicoHome: calicoHome,
			Model:      "demo-xhigh",
		},
		paneID:        "w1:p1",
		transcriptDir: filepath.Join(calicoHome, "transcripts", "mock-acp"),
		stdin:         strings.NewReader("hello mock acp\n"),
		stdout:        &stdoutBuf,
		stderr:        &stderrBuf,
		tty:           false,
		pending:       map[int64]chan rpcFrame{},
		promptQueue:   make(chan string, 16),
		permReply:     make(chan string, 4),
	}
	if err := b.run(ctx); err != nil {
		t.Fatalf("acpBridge.run failed: %v\nstdout=%s\nstderr=%s", err, stdoutBuf.String(), stderrBuf.String())
	}

	// Verify model_env + custom env + static args arrived at the child process.
	evRaw, err := os.ReadFile(envEvidence)
	if err != nil {
		t.Fatalf("read env evidence: %v", err)
	}
	var ev struct {
		ModelEnv  string   `json:"model_env"`
		CustomEnv string   `json:"custom_env"`
		Argv      []string `json:"argv"`
	}
	if err := json.Unmarshal(evRaw, &ev); err != nil {
		t.Fatalf("parse env evidence: %v", err)
	}
	if ev.ModelEnv != "demo-xhigh" || ev.CustomEnv != "yes" || !slices.Equal(ev.Argv, []string{"--serve"}) {
		t.Fatalf("unexpected child env/argv: %+v", ev)
	}

	// Verify >350 KiB streamed chunk and session/config/set took effect.
	out := stdoutBuf.String()
	if !strings.Contains(out, "MODEL=demo-xhigh|SET=1|PAD=") || !strings.Contains(out, "|END") {
		t.Fatalf("missing expected streamed response in stdout (len=%d)", len(out))
	}
	if !strings.Contains(out, "Demo XHigh") {
		t.Fatalf("banner did not reflect updated model label from session/config/set: %s", out[:min(len(out), 256)])
	}

	// Verify Server.findTranscript resolves the plugin's ACP transcript cleanly.
	srv := &Server{home: home, dataDir: calicoHome}
	tp, tfmt := srv.findTranscript("mock-acp", "id", "mock-sess-001", "w1:p1", workDir)
	if tp == "" || tfmt != "acp" {
		t.Fatalf("findTranscript = (%q, %q), want non-empty path and format \"acp\"", tp, tfmt)
	}
}

func TestCustomCommandOverrideHerdrE2E(t *testing.T) {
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
	wrapperPath := writeExecutable(t, binDir, "my-codex-launcher", "#!/bin/sh\nexit 0\n")

	// Mock Herdr Unix socket capturing workspace.create, pane.send_input, agent.get, agent.rename.
	sock := filepath.Join(home, "herdr.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	var (
		mu          sync.Mutex
		sentCommand string
		renamedTo   string
		getCalls    int
		failScreen  bool
		agentKind   = "codex" // what the mock reports running
	)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				r := bufio.NewReader(conn)
				for {
					line, err := r.ReadBytes('\n')
					if err != nil {
						return
					}
					var req struct {
						ID     string         `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					if json.Unmarshal(line, &req) != nil {
						continue
					}
					var result any
					switch req.Method {
					case "workspace.create":
						result = map[string]any{
							"workspace": map[string]any{"workspace_id": "w1"},
							"root_pane": map[string]any{"pane_id": "w1:p1"},
						}
					case "pane.send_input":
						mu.Lock()
						sentCommand, _ = req.Params["text"].(string)
						mu.Unlock()
						result = map[string]any{"ok": true}
					case "agent.get":
						mu.Lock()
						getCalls++
						n := getCalls
						fail, kind := failScreen, agentKind
						mu.Unlock()
						if !fail && n >= 2 {
							result = map[string]any{"agent": map[string]any{"agent": kind, "agent_status": "idle"}}
						} else {
							result = map[string]any{"agent": map[string]any{"agent": nil, "agent_status": ""}}
						}
					case "agent.rename":
						mu.Lock()
						renamedTo, _ = req.Params["name"].(string)
						mu.Unlock()
						result = map[string]any{"ok": true}
					case "pane.read":
						mu.Lock()
						fail := failScreen
						mu.Unlock()
						if fail {
							result = map[string]any{"read": map[string]any{"text": "sh: 1: missing-launcher: command not found\n$ "}}
						} else {
							result = map[string]any{"read": map[string]any{"text": "starting...\n"}}
						}
					default:
						result = map[string]any{}
					}
					resp, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "result": result})
					_, _ = conn.Write(append(resp, '\n'))
				}
			}(c)
		}
	}()

	srv := &Server{
		herdr:   newHerdr(sock, "testbox", home),
		home:    home,
		dataDir: dataDir,
		token:   "tok",
	}
	sp := &Super{s: srv, dir: dataDir, st: defaultState(home), subs: map[chan struct{}]bool{}}
	sp.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{
		"codex": {
			Command: wrapperPath,
			Args:    []string{"--profile", "team"},
			Env:     map[string]string{"GATEWAY_URL": "https://gateway.example.com"},
		},
	}
	srv.sup = sp

	// For all the launches below together: they take about 8 s on an idle machine.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	paneID, wsID, err := srv.startAgent(ctx, "", "codex", "worker-1", workDir, "worker-1", []string{"-m", "demo-model"})
	if err != nil {
		t.Fatalf("startAgent with override failed: %v", err)
	}
	if paneID != "w1:p1" || wsID != "w1" {
		t.Fatalf("pane/ws = (%q, %q), want (w1:p1, w1)", paneID, wsID)
	}
	mu.Lock()
	gotCmd, gotRename := sentCommand, renamedTo
	mu.Unlock()
	for _, want := range []string{
		"GATEWAY_URL=https://gateway.example.com",
		"HERDR_AGENT=codex",
		wrapperPath,
		"--profile team",
		"-m demo-model",
	} {
		if !strings.Contains(gotCmd, want) {
			t.Fatalf("sent command %q missing %q", gotCmd, want)
		}
	}
	if gotRename != "worker-1" {
		t.Fatalf("agent.rename = %q, want worker-1", gotRename)
	}

	// A Claude Code wrapper gets a model's Magpie along with its args (claudeSettingsArgs).
	magpiePair(t, srv)
	sp.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{"claude": {Command: wrapperPath}}
	mu.Lock()
	agentKind = "claude"
	mu.Unlock()
	if _, _, err := srv.startAgent(ctx, "", "claude", "worker-3", workDir, "worker-3", []string{"--model", "gpt/sol@" + devboxSrc}); err != nil {
		t.Fatalf("claude override with an engine model: %v", err)
	}
	mu.Lock()
	gotCmd = sentCommand
	mu.Unlock()
	if !strings.Contains(gotCmd, "--model gpt/sol ") || !strings.Contains(gotCmd, "--settings ") || strings.Contains(gotCmd, "@"+devboxSrc) {
		t.Fatalf("claude override sent %q", gotCmd)
	}
	// A command that is Claude Code itself gets Calico's settings (the hook) once, as a plugin or a claude
	// override, through env too; a wrapper of another name gets none, detect_as claude or not; a command
	// naming settings of its own, however quoted, gets no more.
	claudeBin := writeExecutable(t, binDir, "claude", "#!/bin/sh\nexit 0\n")
	for _, c := range []struct {
		kind string
		ov   EngineLaunchOverride
		want int
		hook bool
	}{
		{"claude", EngineLaunchOverride{Command: claudeBin}, 1, true},
		// A value that merely names --settings brings none: the hook goes along (the value counts once).
		{"claude", EngineLaunchOverride{Command: claudeBin, Args: []string{"--append-system-prompt", "Explain how --settings works"}}, 2, true},
		{"claude", EngineLaunchOverride{Command: "env", Args: []string{"-S", claudeBin + " --settings team.json"}}, 1, false},
		{"claude-custom", EngineLaunchOverride{Command: claudeBin, DetectAs: "claude"}, 1, true},
		{"claude-shim", EngineLaunchOverride{Command: wrapperPath, DetectAs: "claude"}, 0, false},
		{"claude-own", EngineLaunchOverride{Command: claudeBin, Args: []string{"--settings", "team.json"}, DetectAs: "claude"}, 1, false},
		{"claude-env", EngineLaunchOverride{Command: "env", Args: []string{"-S", claudeBin + " --settings team.json"}, DetectAs: "claude"}, 1, false},
		{"claude-quoted", EngineLaunchOverride{Command: "env", Args: []string{"-S", claudeBin + ` "--settings=My Team.json"`}, DetectAs: "claude"}, 1, false},
		{"claude-env-var", EngineLaunchOverride{Command: "env", Args: []string{"--", "VAR=1", claudeBin}, DetectAs: "claude"}, 1, true},
		{"claude", EngineLaunchOverride{Command: "env", Args: []string{"-vS", claudeBin + " --settings team.json"}}, 1, false},
		// -S's words are split as a shell does: a quoted value naming --settings is no settings (Calico's flag once more).
		{"claude-env-prompt", EngineLaunchOverride{Command: "env", Args: []string{"-S", claudeBin + ` --append-system-prompt "Explain how --settings works"`}, DetectAs: "claude"}, 2, true},
	} {
		if c.kind == "claude" {
			sp.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{"claude": c.ov}
			_, _, err = srv.startAgent(ctx, "", "claude", "worker-4", workDir, "worker-4", nil)
		} else {
			_, _, err = srv.startCustomCommandAgent(ctx, "", c.kind, c.ov, "worker-4", workDir, "worker-4", nil)
		}
		mu.Lock()
		gotCmd = sentCommand
		mu.Unlock()
		if err != nil || strings.Count(gotCmd, "--settings") != c.want || strings.Contains(gotCmd, "unset HERDR_ENV") != c.hook {
			t.Fatalf("%s %v sent %q (%v), want --settings %d time(s), hook %t", c.kind, c.ov.Args, gotCmd, err, c.want, c.hook)
		}
	}

	// Also verify file-based ~/.calico/agents/codex.json works when Settings override is empty,
	// and shell command-not-found fails fast.
	sp.st.Settings.EngineOverrides = nil
	mu.Lock()
	failScreen = true
	getCalls = 0
	mu.Unlock()
	_, _, err = srv.startCustomCommandAgent(ctx, "", "codex", EngineLaunchOverride{Command: "missing-launcher"}, "worker-2", workDir, "worker-2", nil)
	if err == nil || !strings.Contains(err.Error(), "command not found") {
		t.Fatalf("expected fast command-not-found error, got %v", err)
	}
}

func TestRemoteMachinePluginDiscoveryAndRouting(t *testing.T) {
	t.Parallel()
	// Remote node home has a plugin; Hub home has none.
	hubHome := t.TempDir()
	hubData := filepath.Join(hubHome, ".calico")
	remoteHome := t.TempDir()
	remoteData := filepath.Join(remoteHome, ".calico")
	remoteAgents := filepath.Join(remoteData, "agents")
	remoteBin := filepath.Join(remoteHome, "bin")
	for _, d := range []string{hubData, remoteAgents, remoteBin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	exe := writeExecutable(t, remoteBin, "remote-acp-cli", "#!/bin/sh\nexit 0\n")
	manifest := map[string]any{
		"id":            "remote-acp",
		"label":         "Remote ACP",
		"protocol":      "acp",
		"command":       exe,
		"env":           map[string]string{"SECRET_LOCAL_ONLY": "must-not-leak"},
		"models":        []string{"remote-m1", "remote-m2"},
		"default_model": "remote-m1",
	}
	mb, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(remoteAgents, "remote-acp.json"), mb, 0o600); err != nil {
		t.Fatal(err)
	}

	// Verify header round-trip.
	hdr := pluginAgentsHeader(DiscoverAgentPlugins(remoteData).Plugins, remoteHome)
	if hdr != "remote-acp" {
		t.Fatalf("pluginAgentsHeader = %q, want remote-acp", hdr)
	}
	if parsed := parsePluginAgentsHeader(hdr + ",codex,bad id"); !slices.Equal(parsed, []string{"remote-acp"}) {
		t.Fatalf("parsePluginAgentsHeader = %v, want [remote-acp]", parsed)
	}

	remoteSrv := &Server{home: remoteHome, dataDir: remoteData, node: true}
	remoteTS := httptest.NewServer(remoteSrv.NodeRoutes())
	defer remoteTS.Close()

	// Route "http://node/..." through the httptest server just like a yamux tunnel client.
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

	hubSrv := &Server{
		herdr:   newHerdr(filepath.Join(hubHome, "unused.sock"), "hub", hubHome),
		home:    hubHome,
		dataDir: hubData,
		token:   "hub-tok",
	}
	hubSrv.herdr.attach(&Machine{
		ID:           "node-1",
		Name:         "laptop",
		Home:         remoteHome,
		Online:       true,
		PluginAgents: parsePluginAgentsHeader(hdr),
		client:       tunnelClient,
	})

	mux := http.NewServeMux()
	hubSrv.machineRoutes(mux, func(h http.HandlerFunc) http.Handler { return hubSrv.auth(hubSrv.routed(h)) })

	// 1) Local Hub has 0 plugins.
	reqLocal := httptest.NewRequest(http.MethodGet, "/api/agent-plugins", nil)
	reqLocal.Header.Set("Authorization", "Bearer hub-tok")
	recLocal := httptest.NewRecorder()
	mux.ServeHTTP(recLocal, reqLocal)
	if recLocal.Code != http.StatusOK {
		t.Fatalf("hub /api/agent-plugins = %d body=%s", recLocal.Code, recLocal.Body.String())
	}
	var localResp struct {
		Plugins []AgentPluginView `json:"plugins"`
	}
	_ = json.Unmarshal(recLocal.Body.Bytes(), &localResp)
	if len(localResp.Plugins) != 0 {
		t.Fatalf("expected 0 hub plugins, got %+v", localResp.Plugins)
	}

	// 2) Remote query forwards over tunnel and never leaks env values.
	reqRem := httptest.NewRequest(http.MethodGet, "/api/agent-plugins?machine=node-1", nil)
	reqRem.Header.Set("Authorization", "Bearer hub-tok")
	recRem := httptest.NewRecorder()
	mux.ServeHTTP(recRem, reqRem)
	if recRem.Code != http.StatusOK {
		t.Fatalf("remote /api/agent-plugins = %d body=%s", recRem.Code, recRem.Body.String())
	}
	if strings.Contains(recRem.Body.String(), "must-not-leak") {
		t.Fatalf("raw env value leaked in /api/agent-plugins response: %s", recRem.Body.String())
	}
	var remResp struct {
		Plugins []AgentPluginView `json:"plugins"`
	}
	_ = json.Unmarshal(recRem.Body.Bytes(), &remResp)
	if len(remResp.Plugins) != 1 || remResp.Plugins[0].ID != "remote-acp" || !remResp.Plugins[0].Installed {
		t.Fatalf("unexpected remote plugins: %+v", remResp.Plugins)
	}
	if !slices.Equal(remResp.Plugins[0].EnvKeys, []string{"SECRET_LOCAL_ONLY"}) {
		t.Fatalf("expected env_keys=[SECRET_LOCAL_ONLY], got %v", remResp.Plugins[0].EnvKeys)
	}

	// 3) Remote /api/models?kind=remote-acp&machine=node-1 forwards and returns remote models.
	reqMod := httptest.NewRequest(http.MethodGet, "/api/models?kind=remote-acp&machine=node-1", nil)
	reqMod.Header.Set("Authorization", "Bearer hub-tok")
	recMod := httptest.NewRecorder()
	mux.ServeHTTP(recMod, reqMod)
	if recMod.Code != http.StatusOK {
		t.Fatalf("remote /api/models = %d body=%s", recMod.Code, recMod.Body.String())
	}
	var modInfo ModelInfo
	_ = json.Unmarshal(recMod.Body.Bytes(), &modInfo)
	if modInfo.Kind != "remote-acp" || len(modInfo.Models) != 2 || modInfo.Default != "remote-m1" {
		t.Fatalf("unexpected remote ModelInfo: %+v", modInfo)
	}
}

type pluginRoundTripFunc func(*http.Request) (*http.Response, error)

func (f pluginRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSuperRouterEnginesIncludesPluginsAndOverrides(t *testing.T) {
	t.Parallel()
	srv, sp := newHandoverTestSuper(t)
	agentsDir := filepath.Join(sp.dir, "agents")
	if err := os.MkdirAll(agentsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"custom-acp","label":"Custom ACP","protocol":"acp","command":"custom-acp-bin","default_model":"m1"}`
	if err := os.WriteFile(filepath.Join(agentsDir, "custom-acp.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	sp.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{
		"codex": {Command: "my-codex-launcher"},
	}
	srv.engineLookup = engineTestLookup("claude", "my-codex-launcher", "custom-acp-bin")

	rec := engineSwitchRequest(t, srv, http.MethodGet, "/api/super/engines", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/engines = %d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Engines []RouterEngineView `json:"engines"`
		Current string             `json:"current"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode engines: %v", err)
	}
	byKind := map[string]RouterEngineView{}
	for _, e := range body.Engines {
		byKind[e.Kind] = e
	}
	if !byKind["codex"].Custom || byKind["codex"].OverrideCommand != "my-codex-launcher" {
		t.Fatalf("codex override view wrong: %+v", byKind["codex"])
	}
	if !byKind["custom-acp"].Plugin || byKind["custom-acp"].Protocol != "acp" || byKind["custom-acp"].Label != "Custom ACP" {
		t.Fatalf("custom-acp plugin view wrong: %+v", byKind["custom-acp"])
	}

	// Switching Router to the installed local ACP plugin succeeds cleanly.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"custom-acp","model":"m1","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("switch to plugin status = %d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	rk := sp.st.Settings.RouterKind
	sp.mu.Unlock()
	if rk != "custom-acp" {
		t.Fatalf("persisted RouterKind = %q, want custom-acp", rk)
	}
}

func TestWebEnginePluginsContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const assert = require("assert");

const app = require("./scripts/web-bundle.cjs").readWebAllAppJS();
const css = require("./scripts/web-bundle.cjs").readWebAppCSS();
const i18n = fs.readFileSync("web/i18n.js", "utf8");

for (const needle of [
  'api("/api/agent-plugins"',
  "function engineOverridesSectionHTML",
  "function readEngineOverridesFromForm",
  "function localPluginsListHTML",
  'data-engine-plugins-sec',
  'data-act="plugins-reload"',
  // The new-session picker (07g) lists a computer's installed plugin agents beside the built-ins.
  "function ncAgents(machine)",
  "...standalonePluginsFor(machine).filter((p) => p.installed",
]) {
  assert.ok(app.includes(needle), "web/app.js missing: " + needle);
}
for (const cls of [".eng-ov-row", ".eng-plugin-row", ".eng-plugin-tag", ".pl-kind"]) {
  assert.ok(css.includes(cls), "web/app.css missing: " + cls);
}
assert.ok(i18n.includes('"set.enginesTitle"') && i18n.includes('"Local engines & command overrides"'), "i18n must include bilingual engine plugin strings");
console.log("web engine plugin contracts ok");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("web engine plugins contract failed: %v\n%s", err, string(out))
	}
	t.Log(strings.TrimSpace(string(out)))
}

// Keep unused io import guard happy if refactored.
var _ = io.EOF

package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWithCodexNoUpdateCheck(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{
			name: "empty args",
			in:   nil,
			want: []string{"-c", "check_for_update_on_startup=false"},
		},
		{
			name: "model effort and bypass args",
			in:   []string{"-m", "gpt-5", "-c", `model_reasoning_effort="high"`, "--dangerously-bypass-approvals-and-sandbox"},
			want: []string{"-m", "gpt-5", "-c", `model_reasoning_effort="high"`, "--dangerously-bypass-approvals-and-sandbox", "-c", "check_for_update_on_startup=false"},
		},
		{
			name: "resume subcommand",
			in:   []string{"resume", "019a0000-0000-7000-8000-000000000001", "--dangerously-bypass-approvals-and-sandbox"},
			want: []string{"resume", "019a0000-0000-7000-8000-000000000001", "--dangerously-bypass-approvals-and-sandbox", "-c", "check_for_update_on_startup=false"},
		},
		{
			name: "already disabled via -c",
			in:   []string{"-c", "check_for_update_on_startup=false"},
			want: []string{"-c", "check_for_update_on_startup=false"},
		},
		{
			name: "caller explicit true via -c is respected",
			in:   []string{"-c", "check_for_update_on_startup=true"},
			want: []string{"-c", "check_for_update_on_startup=true"},
		},
		{
			name: "already set via --config",
			in:   []string{"--config", "check_for_update_on_startup = false"},
			want: []string{"--config", "check_for_update_on_startup = false"},
		},
		{
			name: "already set via --config=",
			in:   []string{"--config=check_for_update_on_startup=false"},
			want: []string{"--config=check_for_update_on_startup=false"},
		},
		{
			name: "already set via attached -c",
			in:   []string{"-ccheck_for_update_on_startup=false"},
			want: []string{"-ccheck_for_update_on_startup=false"},
		},
		{
			name: "already set via -c=",
			in:   []string{"-c=check_for_update_on_startup=false"},
			want: []string{"-c=check_for_update_on_startup=false"},
		},
		{
			name: "inserted before double-dash separator",
			in:   []string{"-m", "gpt-5", "--", "-c", "check_for_update_on_startup=false"},
			want: []string{"-m", "gpt-5", "-c", "check_for_update_on_startup=false", "--", "-c", "check_for_update_on_startup=false"},
		},
		{
			name: "uppercase -C working dir is not treated as -c",
			in:   []string{"-C", "/tmp/work"},
			want: []string{"-C", "/tmp/work", "-c", "check_for_update_on_startup=false"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := slices.Clone(tc.in)
			got := withCodexNoUpdateCheck(tc.in)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("withCodexNoUpdateCheck(%v) = %v, want %v", tc.in, got, tc.want)
			}
			if !slices.Equal(tc.in, orig) {
				t.Fatalf("input slice mutated: got %v, orig %v", tc.in, orig)
			}
		})
	}
}

func TestStartAgentInjectsCodexNoUpdateCheckWithoutTouchingGlobalConfig(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	dataDir := filepath.Join(home, ".calico")
	workDir := filepath.Join(home, "work")
	codexDir := filepath.Join(home, ".codex")
	for _, d := range []string{dataDir, workDir, codexDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	codexConfigPath := filepath.Join(codexDir, "config.toml")
	const origCodexConfig = "model = \"gpt-5\"\n"
	if err := os.WriteFile(codexConfigPath, []byte(origCodexConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	type startCall struct {
		kind string
		args []string
	}
	var mu sync.Mutex
	var calls []startCall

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
				case "agent.start":
					var args []string
					if rawArgs, ok := req.Params["args"].([]any); ok {
						for _, item := range rawArgs {
							if s, ok := item.(string); ok {
								args = append(args, s)
							}
						}
					}
					kind, _ := req.Params["kind"].(string)
					mu.Lock()
					calls = append(calls, startCall{kind: kind, args: args})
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
		herdr:        newHerdr(filepath.Join(home, "unused.sock"), "local", home),
		home:         home,
		dataDir:      dataDir,
		token:        "tok",
		engineLookup: engineTestLookup("codex", "claude"),
	}
	srv.herdr.local.conn = mockConn

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Fresh native codex launch (empty args)
	if _, _, err := srv.startAgent(ctx, "", "codex", "cx-fresh", workDir, "cx-fresh", nil); err != nil {
		t.Fatalf("startAgent(codex fresh): %v", err)
	}
	// 2. Resumed native codex launch
	if _, _, err := srv.startAgent(ctx, "", "codex", "cx-resume", workDir, "cx-resume", []string{"resume", "019a0000-0000-7000-8000-000000000001", "--dangerously-bypass-approvals-and-sandbox"}); err != nil {
		t.Fatalf("startAgent(codex resume): %v", err)
	}
	// 3. Non-codex agent must not receive codex -c flag
	if _, _, err := srv.startAgent(ctx, "", "claude", "cl-1", workDir, "cl-1", []string{"--model", "sonnet"}); err != nil {
		t.Fatalf("startAgent(claude): %v", err)
	}

	mu.Lock()
	gotCalls := slices.Clone(calls)
	mu.Unlock()
	if len(gotCalls) != 3 {
		t.Fatalf("agent.start call count = %d, want 3", len(gotCalls))
	}
	wantFresh := []string{"-c", "check_for_update_on_startup=false"}
	if !slices.Equal(gotCalls[0].args, wantFresh) {
		t.Fatalf("codex fresh args = %v, want %v", gotCalls[0].args, wantFresh)
	}
	wantResume := []string{"resume", "019a0000-0000-7000-8000-000000000001", "--dangerously-bypass-approvals-and-sandbox", "-c", "check_for_update_on_startup=false"}
	if !slices.Equal(gotCalls[1].args, wantResume) {
		t.Fatalf("codex resume args = %v, want %v", gotCalls[1].args, wantResume)
	}
	if hasCodexConfigKey(gotCalls[2].args, codexNoUpdateCheckKey) {
		t.Fatalf("claude launch unexpectedly received codex update flag: %v", gotCalls[2].args)
	}

	// Verify ~/.codex/config.toml was never modified.
	gotConfig, err := os.ReadFile(codexConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotConfig) != origCodexConfig {
		t.Fatalf("~/.codex/config.toml mutated: got %q, want %q", string(gotConfig), origCodexConfig)
	}
}

func TestStartCustomCommandAgentCodexNoUpdateCheck(t *testing.T) {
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
	wrapper := writeExecutable(t, binDir, "my-codex-launcher", "#!/bin/sh\nexit 0\n")

	var mu sync.Mutex
	var sentCmds []string
	mockAgent := "codex"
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
					if s, ok := req.Params["text"].(string); ok {
						sentCmds = append(sentCmds, s)
					}
					mu.Unlock()
					res = map[string]any{"ok": true}
				case "agent.get":
					mu.Lock()
					ag := mockAgent
					mu.Unlock()
					res = map[string]any{"agent": map[string]any{
						"agent":             ag,
						"agent_status":      "idle",
						"interactive_ready": true,
					}}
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
		herdr:                     newHerdr(filepath.Join(home, "unused.sock"), "local", home),
		home:                      home,
		dataDir:                   dataDir,
		token:                     "tok",
		customCommandPollInterval: 5 * time.Millisecond,
	}
	srv.herdr.local.conn = mockConn

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Standalone TUI plugin with detect_as="codex" gets the flag.
	if _, _, err := srv.startCustomCommandAgent(ctx, "", "codex-custom", EngineLaunchOverride{
		Command:  wrapper,
		Args:     []string{"codex"},
		DetectAs: "codex",
	}, "wk-1", workDir, "wk-1", []string{"--model", "demo"}); err != nil {
		t.Fatalf("detect_as=codex launch failed: %v", err)
	}

	// 2. Plugin whose static override args already set check_for_update_on_startup does not duplicate it.
	if _, _, err := srv.startCustomCommandAgent(ctx, "", "codex-custom-pre", EngineLaunchOverride{
		Command:  wrapper,
		Args:     []string{"-c", "check_for_update_on_startup=false"},
		DetectAs: "codex",
	}, "wk-2", workDir, "wk-2", nil); err != nil {
		t.Fatalf("preconfigured codex plugin failed: %v", err)
	}

	// 3. Built-in codex override with detect_as="none" does not force codex -c flag.
	if _, _, err := srv.startCustomCommandAgent(ctx, "", "codex", EngineLaunchOverride{
		Command:  wrapper,
		DetectAs: "none",
	}, "wk-3", workDir, "wk-3", []string{"--custom-flag"}); err != nil {
		t.Fatalf("detect_as=none launch failed: %v", err)
	}

	// 4. Non-codex TUI plugin does not receive codex flag.
	mu.Lock()
	mockAgent = "claude"
	mu.Unlock()
	if _, _, err := srv.startCustomCommandAgent(ctx, "", "claude-custom", EngineLaunchOverride{
		Command:  wrapper,
		DetectAs: "claude",
	}, "wk-4", workDir, "wk-4", []string{"--model", "sonnet"}); err != nil {
		t.Fatalf("detect_as=claude launch failed: %v", err)
	}

	mu.Lock()
	cmds := slices.Clone(sentCmds)
	mu.Unlock()
	if len(cmds) != 4 {
		t.Fatalf("sent command count = %d, want 4", len(cmds))
	}
	if !strings.Contains(cmds[0], "-c check_for_update_on_startup=false") {
		t.Fatalf("detect_as=codex command missing no-update flag: %q", cmds[0])
	}
	if n := strings.Count(cmds[1], "check_for_update_on_startup"); n != 1 {
		t.Fatalf("preconfigured plugin command duplicated flag (count=%d): %q", n, cmds[1])
	}
	if strings.Contains(cmds[2], "check_for_update_on_startup") {
		t.Fatalf("detect_as=none command should not get codex flag: %q", cmds[2])
	}
	if strings.Contains(cmds[3], "check_for_update_on_startup") {
		t.Fatalf("detect_as=claude command should not get codex flag: %q", cmds[3])
	}
}

func TestStartupLaunchFlagsReRecognizesCodexNoUpdateCheck(t *testing.T) {
	t.Parallel()
	if !startupLaunchFlagsRe.MatchString("-c check_for_update_on_startup=false") {
		t.Fatal("startupLaunchFlagsRe should match check_for_update_on_startup=")
	}
}

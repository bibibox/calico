package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClassifyStartupLog(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		raw          string
		wantBootOnly bool
		wantAlert    string
		wantDetail   string
		wantContains []string
		wantAbsent   []string
	}{
		{
			name:         "empty_screen",
			raw:          "   \n\n  ",
			wantBootOnly: true,
			wantAlert:    "",
		},
		{
			name: "shell_prompt_and_claude_launch_flags_with_banner",
			raw: strings.Join([]string{
				`dev@box:~/repo$ claude --dangerously-skip-permissions --model opus --allowedTools 'Bash(/usr/local/bin/calico *),Read,Edit,Write,Grep,Glob'`,
				` ██████╗ ██████╗ ██╗     ██╗     ██╗███████╗`,
				`Claude Code v2.4.0 · Opus`,
				`Loading MCP servers…`,
				`❯ `,
			}, "\n"),
			wantBootOnly: true,
			wantAlert:    "",
		},
		{
			name: "wrapped_quoted_launch_args_mentioning_login_and_error_never_false_alert",
			raw: strings.Join([]string{
				`dev@box:~/repo$ claude --dangerously-skip-permissions --allowedTools 'Bash(calico *)`,
				`Read,Edit' --append-system-prompt "Investigate Error: 401 and /login handling`,
				`without triggering false alerts"`,
				`⠋ initializing…`,
			}, "\n"),
			wantBootOnly: true,
			wantAlert:    "",
		},
		{
			name: "shell_command_not_found_after_launch_cmd",
			raw: strings.Join([]string{
				`dev@box:~/repo$ claude --dangerously-skip-permissions --allowedTools Read`,
				`bash: claude: command not found`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantDetail:   "bash: claude: command not found",
		},
		{
			name: "api_error_during_startup",
			raw: strings.Join([]string{
				`dev@box:~/repo$ claude --dangerously-skip-permissions`,
				`API Error: 502 Bad Gateway`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantDetail:   "API Error: 502 Bad Gateway",
		},
		{
			name: "bare_warning_prefix_auth_notice_never_false_error",
			raw: strings.Join([]string{
				`dev@box:~/repo$ claude --dangerously-skip-permissions`,
				`⚠ Auth conflict: Both a token (claude.ai) and an API key (ANTHROPIC_API_KEY) are set.`,
				`Claude Code v2.4.0`,
				`❯ `,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "",
		},
		{
			name: "warning_prefix_with_real_api_error_body_reports_error_and_detail",
			raw: strings.Join([]string{
				`⚠ API Error: 502 Bad Gateway`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantDetail:   "API Error: 502 Bad Gateway",
		},
		{
			name: "warning_prefix_with_quota_error_in_body_reports_error_and_detail",
			raw: strings.Join([]string{
				`⚠ Request rejected: invalid api key`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantDetail:   "Request rejected: invalid api key",
		},
		{
			name: "hard_error_prefix_cross_reports_error_with_detail",
			raw: strings.Join([]string{
				`✗ Failed to load configuration`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantDetail:   "Failed to load configuration",
		},
		{
			name: "hard_error_prefix_heavy_cross_reports_error_with_detail",
			raw: strings.Join([]string{
				`✘ Startup aborted: port already in use`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantDetail:   "Startup aborted: port already in use",
		},
		{
			name: "hard_error_prefix_square_decodes_json_error",
			raw: strings.Join([]string{
				`■ {"error":{"code":"InvalidParameter","message":"Model unknown is not available"}}`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantDetail:   "InvalidParameter: Model unknown is not available",
		},
		{
			name: "hard_error_prefix_zero_errors_not_error",
			raw: strings.Join([]string{
				`✗ 0 errors`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "",
		},
		{
			name: "error_detail_strips_flags_tokens_urls_and_sensitive_paths",
			raw: strings.Join([]string{
				`Error: failed launching /srv/home/alice.dev/.local/bin/claude --dangerously-skip-permissions --allowedTools 'Bash(calico *),Read' --append-system-prompt "secret prompt" --api-key sk-ant-secret123456789 --model opus against https://alice:hunter2@api.example.com/v1/chat?token=xyz999 (Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload12345.sig67890)`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantContains: []string{"Error: failed launching", "…/claude", "https://api.example.com/v1/chat", "[REDACTED]"},
			wantAbsent:   []string{"--dangerously-skip-permissions", "--allowedTools", "--append-system-prompt", "secret prompt", "--api-key", "sk-ant-", "alice.dev", "hunter2", "token=xyz999", "eyJhbGci"},
		},
		{
			name: "error_detail_redacts_macos_path_and_env_secret",
			raw: strings.Join([]string{
				`bash: /Users/bob/private-repo/bin/codex: Permission denied (ANTHROPIC_API_KEY=sk-ant-1234567890)`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantContains: []string{"bash: …/codex: Permission denied", "ANTHROPIC_API_KEY=[REDACTED]"},
			wantAbsent:   []string{"bob", "private-repo", "sk-ant-1234567890"},
		},
		{
			name: "error_detail_truncates_to_160_runes_single_line",
			raw: strings.Join([]string{
				"✗ Failed to initialize session: " + strings.Repeat("reason ", 40),
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantContains: []string{"Failed to initialize session:", "…"},
		},
		{
			name: "login_timeout_banner",
			raw: strings.Join([]string{
				`dev@box:~/repo$ claude --dangerously-skip-permissions`,
				`⏺ Login reached its time limit · Please run /login`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "auth",
		},
		{
			name: "cli_not_signed_in_wall",
			raw: strings.Join([]string{
				`Welcome to the Antigravity CLI. You are currently not signed in.`,
				`Select login method`,
				`❯ 1. Google OAuth`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "auth",
		},
		{
			name: "folder_trust_prompt",
			raw: strings.Join([]string{
				`Do you trust the files in this folder?`,
				`❯ 1. Yes, trust this folder`,
				`  2. No, exit`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "prompt",
		},
		{
			name: "normal_non_error_output",
			raw: strings.Join([]string{
				`Running go test ./...`,
				`ok internal/calico 1.2s`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "",
		},
		{
			name: "codex_launch_flags_and_banner",
			raw: strings.Join([]string{
				`dev@box:~/repo$ codex --dangerously-bypass-approvals-and-sandbox -m gpt-5.4 -c model_reasoning_effort="high"`,
				`>_ OpenAI Codex`,
				`❯ `,
			}, "\n"),
			wantBootOnly: true,
			wantAlert:    "",
		},
		{
			name: "codex_hooks_need_review_prompt",
			raw: strings.Join([]string{
				`Hooks need review`,
				` 1 hook is new or changed.`,
				`› 1. Review hooks`,
				`  2. Trust all and continue`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "prompt",
		},
		{
			name: "codex_folder_trust_contents",
			raw: strings.Join([]string{
				`Do you trust the contents of this directory?`,
				`› 1. Yes, continue`,
				`  2. No, quit`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "prompt",
		},
		{
			name: "codex_tui_login_wall",
			raw: strings.Join([]string{
				`Welcome to Codex`,
				`Sign in with ChatGPT`,
				`Sign in with API key`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "auth",
		},
		{
			name: "codex_command_not_found",
			raw: strings.Join([]string{
				`dev@box:~/repo$ codex --dangerously-bypass-approvals-and-sandbox`,
				`bash: codex: command not found`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantDetail:   "bash: codex: command not found",
		},
		{
			name: "gemini_auth_method_selector",
			raw: strings.Join([]string{
				`Select Auth Method`,
				`1. Login with Google`,
				`2. Use Gemini API Key`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "auth",
		},
		{
			name: "gemini_launch_flags_and_banner",
			raw: strings.Join([]string{
				`dev@box:~/repo$ gemini --approval-mode yolo`,
				`Gemini CLI`,
				`Loading…`,
			}, "\n"),
			wantBootOnly: true,
			wantAlert:    "",
		},
		{
			name: "pre_launch_dircolors_with_launch_cmd_and_active_tui_never_false_alerts",
			raw: strings.Join([]string{
				`bash: dircolors: command not found`,
				`dev@box:~/repo$ agy --auto-approve`,
				`○ Thought for 3m 39s`,
				`● Ran commands`,
				`2/4 steps Running command...`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "",
		},
		{
			name: "pre_launch_dircolors_without_launch_cmd_and_active_tui_never_false_alerts",
			raw: strings.Join([]string{
				`bash: dircolors: command not found`,
				`○ Thought for 3m 39s`,
				`● Ran commands`,
				`2/4 steps Running command...`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "",
		},
		{
			name: "pre_launch_custom_shell_rc_error_before_launch_cmd_reset",
			raw: strings.Join([]string{
				`bash: custom_rc_helper: command not found`,
				`dev@box:~/repo$ agy --auto-approve`,
				`Antigravity CLI`,
				`Loading…`,
			}, "\n"),
			wantBootOnly: true,
			wantAlert:    "",
		},
		{
			name: "pre_launch_custom_shell_rc_error_superseded_by_agent_tui_banner",
			raw: strings.Join([]string{
				`bash: custom_rc_helper: command not found`,
				`Antigravity CLI`,
				`Loading…`,
			}, "\n"),
			wantBootOnly: true,
			wantAlert:    "",
		},
		{
			name: "pre_launch_bashrc_noise_only_stays_boot_only",
			raw: strings.Join([]string{
				`-bash: /home/dev/.bashrc: line 42: dircolors: command not found`,
				`dev@box:~/repo$ `,
			}, "\n"),
			wantBootOnly: true,
			wantAlert:    "",
		},
		{
			name: "tool_output_shell_error_inside_active_agent_tui_never_false_alerts",
			raw: strings.Join([]string{
				`○ Thought for 1m 12s`,
				`● Ran commands`,
				`│ ls: /tmp/missing: No such file or directory`,
				`2/4 步 · Running command...`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "",
		},
		{
			name: "scrolled_up_trust_prompt_superseded_by_active_agent_work",
			raw: strings.Join([]string{
				`Do you trust the files in this folder?`,
				`○ Thought for 18s`,
				`2/4 steps Running command...`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "",
		},
		{
			name: "real_agent_binary_missing_after_dircolors_still_reports_error",
			raw: strings.Join([]string{
				`bash: dircolors: command not found`,
				`dev@box:~/repo$ claude --dangerously-skip-permissions`,
				`bash: claude: command not found`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantDetail:   "bash: claude: command not found",
		},
		{
			name: "real_agent_exited_with_code_1_after_launch_still_reports_error",
			raw: strings.Join([]string{
				`dev@box:~/repo$ codex --dangerously-bypass-approvals-and-sandbox`,
				`Process exited with code 1`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantDetail:   "Process exited with code 1",
		},
		{
			name: "real_agent_permission_denied_after_launch_still_reports_error",
			raw: strings.Join([]string{
				`dev@box:~/repo$ /opt/agents/claude --dangerously-skip-permissions`,
				`bash: /opt/agents/claude: Permission denied`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantContains: []string{"bash: …/claude: Permission denied"},
			wantAbsent:   []string{"/opt/agents"},
		},
		{
			name: "real_agent_exec_format_error_still_reports_error",
			raw: strings.Join([]string{
				`dev@box:~/repo$ agy --auto-approve`,
				`bash: /usr/local/bin/agy: cannot execute binary file: Exec format error`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantContains: []string{"Exec format error"},
		},
		{
			name: "post_error_prose_mentioning_cli_does_not_reset_error",
			raw: strings.Join([]string{
				`✗ Startup failed: missing credentials`,
				`claude auth login`,
			}, "\n"),
			wantBootOnly: false,
			wantAlert:    "error",
			wantDetail:   "Startup failed: missing credentials",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotBoot, gotAlert, gotDetail := classifyStartupLog(tc.raw)
			if gotBoot != tc.wantBootOnly || gotAlert != tc.wantAlert {
				t.Fatalf("classifyStartupLog() = (bootOnly=%v, alert=%q, detail=%q), want (bootOnly=%v, alert=%q)",
					gotBoot, gotAlert, gotDetail, tc.wantBootOnly, tc.wantAlert)
			}
			if tc.wantAlert != "error" && gotDetail != "" {
				t.Fatalf("non-error alert %q should not attach detail, got %q", gotAlert, gotDetail)
			}
			if tc.wantDetail != "" && gotDetail != tc.wantDetail {
				t.Fatalf("detail = %q, want %q", gotDetail, tc.wantDetail)
			}
			if len([]rune(gotDetail)) > startupErrorDetailMaxRunes {
				t.Fatalf("detail rune len = %d > %d: %q", len([]rune(gotDetail)), startupErrorDetailMaxRunes, gotDetail)
			}
			if strings.ContainsAny(gotDetail, "\r\n") {
				t.Fatalf("detail must be single-line, got %q", gotDetail)
			}
			for _, sub := range tc.wantContains {
				if !strings.Contains(gotDetail, sub) {
					t.Fatalf("detail %q missing expected substring %q", gotDetail, sub)
				}
			}
			for _, bad := range tc.wantAbsent {
				if strings.Contains(gotDetail, bad) {
					t.Fatalf("detail %q leaked sensitive substring %q", gotDetail, bad)
				}
			}
		})
	}
}

func TestTranscriptTodoProgressAcrossFormatsAndCache(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1. Antigravity update_steps: step 1 in_progress -> update to step 2 -> all done
	agyPath := filepath.Join(dir, "transcript.jsonl")
	step1 := `{"type":"PLANNER_RESPONSE","created_at":"2026-12-04T04:00:01Z","tool_calls":[{"name":"update_steps","args":{"steps":[{"title":"分析需求","status":"in_progress"},{"title":"编写实现","status":"pending"},{"title":"运行验证","status":"pending"}]}}]}` + "\n"
	if err := os.WriteFile(agyPath, []byte(step1), 0600); err != nil {
		t.Fatal(err)
	}
	got := transcriptTodoProgress(agyPath, "agy")
	if got == nil || got.Done != 0 || got.Total != 3 || got.Step != 1 || got.Current != "分析需求" {
		t.Fatalf("agy step1 = %+v, want done=0 total=3 step=1 current=分析需求", got)
	}
	// Cache hit should return an independent copy.
	got.Current = "mutated"
	gotCached := transcriptTodoProgress(agyPath, "agy")
	if gotCached == nil || gotCached.Current != "分析需求" {
		t.Fatalf("cache should return cloned copy, got %+v", gotCached)
	}

	// Append step 2 update; ensure file growth invalidates cache.
	step2 := `{"type":"PLANNER_RESPONSE","created_at":"2026-12-04T04:01:00Z","tool_calls":[{"name":"update_steps","args":{"steps":[{"title":"分析需求","status":"done"},{"title":"编写实现","status":"in_progress"},{"title":"运行验证","status":"pending"}]}}]}` + "\n"
	f, err := os.OpenFile(agyPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(step2)
	f.Close()
	got2 := transcriptTodoProgress(agyPath, "agy")
	if got2 == nil || got2.Done != 1 || got2.Total != 3 || got2.Step != 2 || got2.Current != "编写实现" {
		t.Fatalf("agy step2 = %+v, want done=1 total=3 step=2 current=编写实现", got2)
	}

	// Append all done.
	step3 := `{"type":"PLANNER_RESPONSE","created_at":"2026-12-04T04:02:00Z","tool_calls":[{"name":"update_steps","args":{"steps":[{"title":"分析需求","status":"done"},{"title":"编写实现","status":"done"},{"title":"运行验证","status":"done"}]}}]}` + "\n"
	f, err = os.OpenFile(agyPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(step3)
	f.Close()
	got3 := transcriptTodoProgress(agyPath, "agy")
	if got3 == nil || got3.Done != 3 || got3.Total != 3 || got3.Step != 3 || got3.Current != "" {
		t.Fatalf("agy all-done = %+v, want done=3 total=3 step=3 current=\"\"", got3)
	}

	// 2. Claude TodoWrite
	claudePath := filepath.Join(dir, "claude.jsonl")
	claudeLine := `{"type":"assistant","timestamp":"2026-12-04T04:00:02Z","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"tu1","name":"TodoWrite","input":{"todos":[{"content":"Audit sidebar","status":"completed"},{"content":"Expose todo API","status":"in_progress"},{"content":"Run go test","status":"pending"}]}}]}}` + "\n"
	if err := os.WriteFile(claudePath, []byte(claudeLine), 0600); err != nil {
		t.Fatal(err)
	}
	gotClaude := transcriptTodoProgress(claudePath, "claude")
	if gotClaude == nil || gotClaude.Done != 1 || gotClaude.Total != 3 || gotClaude.Step != 2 || gotClaude.Current != "Expose todo API" {
		t.Fatalf("claude todo = %+v, want done=1 total=3 step=2 current=Expose todo API", gotClaude)
	}

	// 3. Codex update_plan
	codexPath := filepath.Join(dir, "codex.jsonl")
	codexLine := `{"type":"response_item","timestamp":"2026-12-04T04:00:03Z","payload":{"type":"function_call","call_id":"fc1","name":"update_plan","arguments":"{\"plan\":[{\"step\":\"Read server.go\",\"status\":\"in_progress\"},{\"step\":\"Add unit test\",\"status\":\"pending\"}]}"}}` + "\n"
	if err := os.WriteFile(codexPath, []byte(codexLine), 0600); err != nil {
		t.Fatal(err)
	}
	gotCodex := transcriptTodoProgress(codexPath, "codex")
	if gotCodex == nil || gotCodex.Done != 0 || gotCodex.Total != 2 || gotCodex.Step != 1 || gotCodex.Current != "Read server.go" {
		t.Fatalf("codex plan = %+v, want done=0 total=2 step=1 current=Read server.go", gotCodex)
	}

	// 4. ACP update_steps JSON array
	acpPath := filepath.Join(dir, "acp.jsonl")
	acpLines := strings.Join([]string{
		`{"type":"tool","id":"t1","ts":1700000002000,"title":"update_steps","status":"running"}`,
		`{"type":"tool","id":"t1","ts":1700000003000,"title":"update_steps","status":"completed","input":"[{\"title\":\"Step A\",\"status\":\"done\"},{\"title\":\"Step B\",\"status\":\"in_progress\"},{\"title\":\"Step C\",\"status\":\"pending\"}]"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(acpPath, []byte(acpLines), 0600); err != nil {
		t.Fatal(err)
	}
	gotACP := transcriptTodoProgress(acpPath, "acp")
	if gotACP == nil || gotACP.Done != 1 || gotACP.Total != 3 || gotACP.Step != 2 || gotACP.Current != "Step B" {
		t.Fatalf("acp todo = %+v, want done=1 total=3 step=2 current=Step B", gotACP)
	}

	// 5. Transcript without any todo calls -> nil
	noTodoPath := filepath.Join(dir, "plain.jsonl")
	if err := os.WriteFile(noTodoPath, []byte(`{"type":"user","timestamp":"2026-12-04T04:00:00Z","message":{"role":"user","content":"Hello"}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if gotNone := transcriptTodoProgress(noTodoPath, "claude"); gotNone != nil {
		t.Fatalf("plain transcript todo = %+v, want nil", gotNone)
	}
}

func TestFindLatestPlanBeforeOversizedSingleLine(t *testing.T) {
	t.Parallel()

	runWithDeadline := func(t *testing.T, fn func() *TodoProgress) *TodoProgress {
		t.Helper()
		ch := make(chan *TodoProgress, 1)
		go func() { ch <- fn() }()
		select {
		case got := <-ch:
			return got
		case <-time.After(5 * time.Second):
			t.Fatal("findLatestPlanBefore/transcriptTodoProgress hung (infinite loop on >512 KiB single line)")
			return nil
		}
	}

	t.Run("recovers latest plan before a 600 KiB single line near file start", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "near-start.jsonl")
		plan1 := `{"type":"PLANNER_RESPONSE","created_at":"2026-12-05T01:00:00Z","tool_calls":[{"name":"update_steps","args":{"steps":[{"title":"Step 1","status":"in_progress"},{"title":"Step 2","status":"pending"},{"title":"Step 3","status":"pending"}]}}]}` + "\n"
		plan2 := `{"type":"PLANNER_RESPONSE","created_at":"2026-12-05T01:05:00Z","tool_calls":[{"name":"update_steps","args":{"steps":[{"title":"Step 1","status":"done"},{"title":"Step 2","status":"in_progress"},{"title":"Step 3","status":"pending"}]}}]}` + "\n"
		hugeLine := `{"type":"TOOL_RESULT","payload":"` + strings.Repeat("x", 600<<10) + `"}` + "\n"
		if err := os.WriteFile(path, []byte(plan1+plan2+hugeLine), 0o600); err != nil {
			t.Fatal(err)
		}
		got := runWithDeadline(t, func() *TodoProgress {
			return transcriptTodoProgress(path, "agy")
		})
		if got == nil || got.Done != 1 || got.Total != 3 || got.Step != 2 || got.Current != "Step 2" {
			t.Fatalf("got = %+v, want done=1 total=3 step=2 current=Step 2", got)
		}
	})

	t.Run("recovers latest plan across multiple chunks and consecutive >512 KiB lines with start>0", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "mid-file.jsonl")
		var b strings.Builder
		pad := strings.Repeat("p", 32<<10)
		// Write ~1.5 MiB prefix so even after expanding to 1 MiB, start remains > 0.
		for i := 0; i < 48; i++ {
			b.WriteString(`{"type":"assistant","message":{"id":"p` + fmt.Sprint(i) + `","content":[{"type":"text","text":"` + pad + `"}]}}` + "\n")
		}
		b.WriteString(`{"type":"assistant","message":{"id":"plan-old","content":[{"type":"tool_use","id":"tu1","name":"TodoWrite","input":{"todos":[{"content":"S1","status":"in_progress"},{"content":"S2","status":"pending"},{"content":"S3","status":"pending"},{"content":"S4","status":"pending"}]}}]}}` + "\n")
		b.WriteString(`{"type":"assistant","message":{"id":"plan-new","content":[{"type":"tool_use","id":"tu2","name":"TodoWrite","input":{"todos":[{"content":"S1","status":"completed"},{"content":"S2","status":"completed"},{"content":"S3","status":"in_progress"},{"content":"S4","status":"pending"}]}}]}}` + "\n")
		// Follow with two >512 KiB single lines (600 KiB and 700 KiB), each ending with '\n'.
		b.WriteString(`{"type":"user","message":{"role":"user","content":"` + strings.Repeat("a", 600<<10) + `"}}` + "\n")
		b.WriteString(`{"type":"user","message":{"role":"user","content":"` + strings.Repeat("b", 700<<10) + `"}}` + "\n")
		if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		got := runWithDeadline(t, func() *TodoProgress {
			return transcriptTodoProgress(path, "claude")
		})
		if got == nil || got.Done != 2 || got.Total != 4 || got.Step != 3 || got.Current != "S3" {
			t.Fatalf("got = %+v, want done=2 total=4 step=3 current=S3", got)
		}
	})

	t.Run("exits cleanly when a single line exceeds 16 MiB cap", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "over-16m.jsonl")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString(`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"update_steps","args":{"steps":[{"title":"Early","status":"in_progress"}]}}]}` + "\n")
		_, _ = f.WriteString(`{"type":"TOOL_RESULT","payload":"`)
		chunk := bytes.Repeat([]byte("z"), 1<<20)
		for i := 0; i < 17; i++ {
			_, _ = f.Write(chunk)
		}
		_, _ = f.WriteString(`"}` + "\n")
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		got := runWithDeadline(t, func() *TodoProgress {
			return transcriptTodoProgress(path, "agy")
		})
		if got != nil {
			t.Fatalf("expected nil when trailing single line exceeds 16 MiB maxLineChunk cap, got %+v", got)
		}
	})
}

func TestStateExposesTodoOnlyForWorkingNonRouterWorkers(t *testing.T) {
	// Not parallel: uses package-level titles cache for local machine "".
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude", "projects", "-tmp-proj")
	if err := os.MkdirAll(claudeDir, 0700); err != nil {
		t.Fatal(err)
	}
	workSess := "sess-work-todo"
	idleSess := "sess-idle-todo"
	routerSess := "sess-router-todo"
	noTodoSess := "sess-no-todo"

	todoRec := `{"type":"assistant","timestamp":"2026-12-04T04:00:02Z","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"tu1","name":"TodoWrite","input":{"todos":[{"content":"分析代码","status":"in_progress"},{"content":"编写测试","status":"pending"},{"content":"提交验收","status":"pending"}]}}]}}` + "\n"
	for _, id := range []string{workSess, idleSess, routerSess} {
		if err := os.WriteFile(filepath.Join(claudeDir, id+".jsonl"), []byte(todoRec), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(claudeDir, noTodoSess+".jsonl"), []byte(`{"type":"user","timestamp":"2026-12-04T04:00:00Z","message":{"role":"user","content":"hi"}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	mockDial := func(ctx context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go func() {
			defer c2.Close()
			r := bufio.NewReader(c2)
			line, err := r.ReadBytes('\n')
			if err != nil {
				return
			}
			var req struct {
				ID     string `json:"id"`
				Method string `json:"method"`
			}
			if err := json.Unmarshal(line, &req); err != nil {
				return
			}
			var res any
			switch req.Method {
			case "workspace.list":
				res = map[string]any{"workspaces": []map[string]any{{"workspace_id": "w1", "number": 1, "label": "main"}}}
			case "pane.list":
				res = map[string]any{"panes": []map[string]any{
					{"pane_id": "w1:p1", "workspace_id": "w1", "agent": "claude", "agent_status": "working", "cwd": "/tmp/proj", "terminal_title_stripped": "wk-work"},
					{"pane_id": "w1:p2", "workspace_id": "w1", "agent": "claude", "agent_status": "idle", "cwd": "/tmp/proj", "terminal_title_stripped": "wk-idle"},
					{"pane_id": "w1:p3", "workspace_id": "w1", "agent": "claude", "agent_status": "working", "cwd": "/tmp/proj", "terminal_title_stripped": "router"},
					{"pane_id": "w1:p4", "workspace_id": "w1", "agent": "claude", "agent_status": "working", "cwd": "/tmp/proj", "terminal_title_stripped": "wk-plain"},
				}}
			case "agent.list":
				res = map[string]any{"agents": []map[string]any{
					{"pane_id": "w1:p1", "workspace_id": "w1", "name": "wk-work", "agent": "claude", "agent_status": "working", "cwd": "/tmp/proj", "agent_session": map[string]any{"kind": "id", "value": workSess}},
					{"pane_id": "w1:p2", "workspace_id": "w1", "name": "wk-idle", "agent": "claude", "agent_status": "idle", "cwd": "/tmp/proj", "agent_session": map[string]any{"kind": "id", "value": idleSess}},
					{"pane_id": "w1:p3", "workspace_id": "w1", "name": routerName, "agent": "claude", "agent_status": "working", "cwd": "/tmp/proj", "agent_session": map[string]any{"kind": "id", "value": routerSess}},
					{"pane_id": "w1:p4", "workspace_id": "w1", "name": "wk-plain", "agent": "claude", "agent_status": "working", "cwd": "/tmp/proj", "agent_session": map[string]any{"kind": "id", "value": noTodoSess}},
				}}
			default:
				res = map[string]any{"ok": true}
			}
			resp, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
			_, _ = c2.Write(append(resp, '\n'))
		}()
		return c1, nil
	}

	h := newHerdr(filepath.Join(home, "mock-herdr.sock"), "devbox", home)
	h.local.conn.dial = mockDial

	titles.Lock()
	delete(titles.by, "")
	titles.Unlock()
	t.Cleanup(func() {
		titles.Lock()
		delete(titles.by, "")
		titles.Unlock()
	})

	srv := &Server{home: home, herdr: h}
	st := srv.state(context.Background())
	if !st.OK {
		t.Fatalf("state error: %s", st.Error)
	}
	byPane := map[string]AgentView{}
	for _, a := range st.Agents {
		byPane[a.PaneID] = a
	}

	wkWork := byPane["w1:p1"]
	if wkWork.Todo == nil || wkWork.Todo.Step != 1 || wkWork.Todo.Total != 3 || wkWork.Todo.Current != "分析代码" {
		t.Fatalf("working worker Todo = %+v, want 1/3 分析代码", wkWork.Todo)
	}
	if byPane["w1:p2"].Todo != nil {
		t.Fatalf("idle worker must not expose Todo, got %+v", byPane["w1:p2"].Todo)
	}
	if byPane["w1:p3"].Todo != nil {
		t.Fatalf("router must not expose Todo, got %+v", byPane["w1:p3"].Todo)
	}
	if byPane["w1:p4"].Todo != nil {
		t.Fatalf("worker without todo must have nil Todo, got %+v", byPane["w1:p4"].Todo)
	}
	rawPlain, err := json.Marshal(byPane["w1:p4"])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawPlain), `"todo"`) {
		t.Fatalf("nil Todo must be omitted from JSON, got %s", string(rawPlain))
	}
}

func TestWebWorkerBootUxAndSidebarProgress(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

// ─── 1. Static CSS / JS / i18n Contracts ───
{
  const name = "web/app.css", src = cssSrc;
  assert.ok(src.includes(".wd-startup-btn.is-ghost"), name + " must style quiet on-demand terminal button in startup rail");
  assert.ok(src.includes(".wd-startup-note.is-delayed.is-alert"), name + " must highlight startup alert fallback");
  assert.ok(src.includes(".wd-startup-note.is-ready"), name + " must style neutral ready startup note");
  assert.ok(src.includes(".wd-startup-detail") && src.includes("overflow-wrap: anywhere") && src.includes("word-break: break-word"), name + " must style soft-wrapping .wd-startup-detail");
  assert.ok(!src.includes(".wd-startup-term"), name + " must not keep removed .wd-startup-term styles");
  assert.ok(src.includes(".side.is-plan-a .sub-todo-ratio"), name + " must style sidebar tabular-nums todo ratio");
}
{
  const name = "web/i18n.js", src = i18nSrc;
  assert.ok(src.includes('"worker.startupReady": "新会话已就绪，等待消息"'), name + " must define ZH worker.startupReady");
  assert.ok(src.includes('"worker.startupReady": "Session ready, waiting for first message"'), name + " must define EN worker.startupReady");
  assert.ok(src.includes('"worker.startupAlertAuth":'), name + " must define worker.startupAlertAuth");
  assert.ok(src.includes('"worker.startupAlertPrompt":'), name + " must define worker.startupAlertPrompt");
  assert.ok(src.includes('"worker.startupAlertError":'), name + " must define worker.startupAlertError");
}
{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("const STARTUP_FALLBACK_MS = 20000;"), name + " must use 20s startup fallback window");
  assert.ok(src.includes("function formatSidebarTodo("), name + " must define formatSidebarTodo");
  assert.ok(src.includes("function resolveStartupLogAlert("), name + " must define resolveStartupLogAlert");
  assert.ok(src.includes("function syncStartupStatus("), name + " must define syncStartupStatus");
  assert.ok(src.includes("function normalizeStartupDetail("), name + " must define normalizeStartupDetail");
}

// ─── 2. Runtime VM Harness ───
let nowMs = 1764820000000;
let timerSeq = 1;
const timers = new Map();

function makeClassList(el) {
  const set = new Set();
  const sync = () => { el._className = [...set].join(" "); };
  return {
    _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
    add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
    remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _innerHTML = "", _innerHTMLWrites = 0;
  const el = {
    id, tagName, _className: "", value: "", textContent: "",
    get className() { return el._className; },
    set className(v) { el.classList._setFromString(v); },
    get innerHTML() { return _innerHTML; },
    set innerHTML(v) { _innerHTML = String(v); _innerHTMLWrites++; },
    get _innerHTMLWrites() { return _innerHTMLWrites; },
    get childElementCount() { return el.children.length || (_innerHTML ? 1 : 0); },
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    title: "", href: "",
    style: {
      transform: "", opacity: "", transition: "", top: "", right: "", left: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 800, clientHeight: 600, scrollWidth: 1440, clientWidth: 1440,
    offsetWidth: 480, offsetHeight: 600, offsetLeft: 0, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (l) listeners.set(type, l.filter((x) => x !== fn)); },
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    matches: () => false,
    querySelector(sel) {
      if (sel === ".thread-skel") return _innerHTML.includes("thread-skel") ? makeEl("skel") : null;
      if (el._qs[sel]) return el._qs[sel];
      const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c;
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); if (k === "href") el.href = String(v); if (k === "title") el.title = String(v); if (k === "class") el.className = String(v); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : (k === "href" ? el.href : ""); },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest(sel) { return sel === "#worker-drawer" && id === "wd-thread" ? getEl("#worker-drawer") : null; },
    contains(node) { return node === el || el.children.includes(node); },
    append() {}, appendChild(c) { c.parentNode = el; el.children.push(c); return c; },
    remove() {}, after() {}, focus() {}, blur() {}, click() { el.dispatch("click"); }, scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return { top: 0, bottom: 56, left: 0, right: 480, width: 480, height: 56 }; },
  };
  el.classList = makeClassList(el);
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const id = sel.startsWith("#") ? sel.slice(1) : sel;
    const el = makeEl(id);
    el.parentElement = makeEl(id + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}
for (const [formSel, inputSel] of [
  ["#super-composer", "#super-input"],
  ["#composer", "#input"],
  ["#x-composer", "#x-input"],
  ["#td-composer", "#td-input"],
  ["#wd-composer", "#wd-input"],
]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
for (const hiddenId of ["#worker-drawer", "#worker-scrim", "#thread-drawer", "#file-view", "#super-search", "#calico-menu", "#wd-live", "#live"]) {
  getEl(hiddenId).hidden = true;
}
const wdModeChatBtn = makeEl("wd-mode-chat", "BUTTON"); wdModeChatBtn.dataset.wdMode = "chat";
const wdModeScreenBtn = makeEl("wd-mode-screen", "BUTTON"); wdModeScreenBtn.dataset.wdMode = "screen";
const wdModeLogBtn = makeEl("wd-mode-log", "BUTTON"); wdModeLogBtn.dataset.wdMode = "log";
for (const b of [wdModeChatBtn, wdModeScreenBtn, wdModeLogBtn]) b.closest = (sel) => (sel === "button[data-wd-mode]" ? b : null);
getEl("#wd-mode-seg")._qsa["button"] = [wdModeChatBtn, wdModeScreenBtn, wdModeLogBtn];

const docListeners = new Map();
const storage = new Map();
const openedES = [];
class FakeEventSource {
  constructor(url) { this.url = String(url); this.closed = false; this._ls = new Map(); openedES.push(this); }
  addEventListener(type, fn) { if (!this._ls.has(type)) this._ls.set(type, []); this._ls.get(type).push(fn); }
  emit(type, payload) {
    if (this.closed) return;
    const data = typeof payload === "string" ? payload : JSON.stringify(payload);
    for (const fn of [...(this._ls.get(type) || [])]) fn({ type, data });
  }
  close() { this.closed = true; }
}
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  activeElement: null,
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag, tag.toUpperCase()),
  createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
  removeEventListener() {},
};
doc.activeElement = doc.body;

class FakeDate extends Date {
  constructor(...args) { super(...(args.length ? args : [nowMs])); }
  static now() { return nowMs; }
}

const ctx = {
  console, Math, Date: FakeDate, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { id, fn, at: nowMs + (Number(ms) || 0) }); return id; },
  clearTimeout: (id) => { timers.delete(id); },
  setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(nowMs); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", language: "zh-CN", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  CSS: { escape: (s) => String(s), supports: () => false },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController, DOMException,
  crypto: { randomUUID: () => "boot-progress-uuid" },
  performance: { now: () => nowMs },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: FakeEventSource,
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true, models: [], default: "" }) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setView: (v) => { view = v; }, setCurrent: (c) => { current = c; }, setSup: (s) => { sup = normSup(s); }, setState: (s) => { state = s; }, openWorkerDrawer, closeWorkerDrawer, curWdMode, curMode, openChat, resetChat, closeStream, drawThread, groupThreadMsgs, itemSpec, patchSidebarItemInPlace, formatSidebarTodo, resolveStartupLogAlert, isLiveActiveWorkingProgress, STARTUP_FALLBACK_MS, store, syncDevModeUI };\n})();",
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
const T = ctx.__test;

function advanceTimers(ms) {
  nowMs += ms;
  let guard = 0;
  while (guard++ < 64) {
    const due = [...timers.values()].filter((t) => t.at <= nowMs).sort((a, b) => a.at - b.at || a.id - b.id);
    if (!due.length) break;
    const item = due[0];
    timers.delete(item.id);
    item.fn();
  }
}
function clickDoc(target) {
  const ev = { type: "click", target, currentTarget: doc, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {} };
  for (const fn of [...(docListeners.get("click") || [])]) fn(ev);
}

// ─── Case A: Fresh worker (<20s, already status=working) with raw CLI flags stays in quiet startup rail + on-demand terminal button ───
const created5sAgo = new FakeDate(nowMs - 5000).toISOString();
const cliFlagsEcho = [
  "dev@box:~/repo$ claude --dangerously-skip-permissions --allowedTools 'Bash(/usr/local/bin/calico *),Read,Edit,Write,Grep'",
  "Claude Code v2.4.0 · Opus",
  "Loading MCP servers…",
  "❯ ",
].join("\n");

T.setView("calico");
T.store.set("devMode", false);
T.syncDevModeUI();
T.setState({
  ok: true,
  agents: [
    { pane_id: "w1:p1", name: "wk-boot", label: "优化启动体验", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/repo", created_at: created5sAgo },
  ],
  shells: [],
  machines: [{ id: "", name: "local", local: true, online: true }],
});
T.setSup({
  router: { status: "idle", alive: true },
  workers: [
    { name: "wk-boot", label: "优化启动体验", pane_id: "w1:p1", kind: "claude", status: "working", task: "Optimize startup state", cwd: "/tmp/repo", created_at: created5sAgo, ended: false },
  ],
  entries: [],
});

T.openWorkerDrawer({ worker: "wk-boot", immediate: true });
const esA = openedES[openedES.length - 1];
const wdThread = getEl("#wd-thread");
esA.emit("meta", { kind: "claude", status: "working", structured: false });
esA.emit("log", { text: cliFlagsEcho, boot_only: true });

assert.ok(wdThread.innerHTML.includes("正在启动，等待首条输出…"), "fresh worker shows lightweight startup rail");
assert.ok(wdThread.innerHTML.includes('class="wd-startup-btn is-ghost"') && wdThread.innerHTML.includes('data-act="startup-term"') && wdThread.innerHTML.includes("打开实时终端"), "lightweight startup rail includes on-demand Open live terminal button");
assert.ok(!wdThread.innerHTML.includes("暂未检测到结构化对话记录"), "must NOT show no-structured-log fallback within 20s");
assert.ok(!wdThread.innerHTML.includes("--dangerously-skip-permissions") && !wdThread.innerHTML.includes("--allowedTools"), "must NOT dump CLI launch flags during startup");

// Advancing 10s (worker age = 15s < 20s) MUST still keep quiet startup rail (no premature 3s cutover!)
advanceTimers(10000);
assert.ok(!wdThread.innerHTML.includes("wd-startup-fallback") && !wdThread.innerHTML.includes("--dangerously-skip-permissions"), "at 15s (<20s), still stays in lightweight waiting state");

// Clicking on-demand Open live terminal button works even while starting & with devMode OFF
const ghostBtn = makeEl("ghost-term-btn", "BUTTON");
ghostBtn.dataset.act = "startup-term";
ghostBtn.dataset.scope = "wd";
ghostBtn.closest = (sel) => (sel === '[data-act="startup-term"]' ? ghostBtn : null);
clickDoc(ghostBtn);
assert.equal(T.curWdMode(), "screen", "clicking on-demand startup terminal button opens live screen");
assert.ok(openedES[openedES.length - 1].url.includes("/stream?mode=screen"), "opens /stream?mode=screen");
getEl("#wd-mode-seg").dispatch("click", { target: wdModeChatBtn });
assert.equal(T.curWdMode(), "chat", "returns to chat mode cleanly");

// Re-emit startup log and advance past 20s -> automatically cuts over to delayed notice WITHOUT raw terminal text
const esA2 = openedES[openedES.length - 1];
esA2.emit("meta", { kind: "claude", status: "working", structured: false });
esA2.emit("log", { text: cliFlagsEcho, boot_only: true });
advanceTimers(6000); // worker age now 21s > 20s
assert.ok(wdThread.innerHTML.includes("wd-startup-fallback") && wdThread.innerHTML.includes("wd-startup-note is-delayed is-timeout"), "after 20s with no transcript, auto-switches to highlighted timeout notice");
assert.ok(wdThread.innerHTML.includes('data-act="startup-term"'), "timeout notice preserves manual terminal button");
assert.ok(!wdThread.innerHTML.includes("wd-startup-term") && !wdThread.innerHTML.includes("--dangerously-skip-permissions") && !wdThread.innerHTML.includes("Claude Code v2.4.0"), "timeout notice must NEVER auto-expand raw terminal output");
T.closeWorkerDrawer({ immediate: true });

// ─── Case B: Immediate highlighted cutover on auth / trust / error BEFORE 20s (Claude + Codex + server empty-text alerts), zero raw terminal text ───
for (const [idx, [label, engineKind, logPayload, wantCls, wantCopy]] of [
  ["auth_timeout_server_empty", "claude", { text: "", alert: "auth" }, "is-alert-auth", "请打开实时终端完成登录"],
  ["trust_prompt_server_empty", "codex", { text: "", alert: "prompt" }, "is-alert-prompt", "请打开实时终端处理"],
  ["startup_error_server_empty", "codex", { text: "", alert: "error" }, "is-alert-error", "请打开实时终端查看详情"],
  ["codex_auth_client_detect", "codex", { text: "dev@box$ codex --dangerously-bypass-approvals-and-sandbox\nSign in with ChatGPT\nSign in with API key" }, "is-alert-auth", "请打开实时终端完成登录"],
  ["codex_hooks_client_detect", "codex", { text: "Hooks need review\n 1 hook is new or changed.\n› 1. Review hooks" }, "is-alert-prompt", "请打开实时终端处理"],
  ["codex_trust_client_detect", "codex", { text: "Do you trust the contents of this directory?\n› 1. Yes, continue" }, "is-alert-prompt", "请打开实时终端处理"],
  ["cli_error_fallback_client_detect", "claude", { text: cliFlagsEcho + "\nbash: claude: command not found" }, "is-alert-error", "请打开实时终端查看详情"],
  ["trust_prompt_client_detect", "claude", { text: cliFlagsEcho + "\nDo you trust the files in this folder?\n❯ 1. Yes" }, "is-alert-prompt", "请打开实时终端处理"],
].entries()) {
  const pid = "w1:p" + (10 + idx);
  const wName = "wk-alert-" + idx;
  const createdNow = new FakeDate(nowMs - 2000).toISOString();
  T.setState({
    ok: true,
    agents: [{ pane_id: pid, name: wName, label: "优化启动体验", kind: engineKind, status: "starting", is_agent: true, cwd: "/tmp/repo", created_at: createdNow }],
    shells: [],
    machines: [{ id: "", name: "local", local: true, online: true }],
  });
  T.setSup({
    router: { status: "idle", alive: true },
    workers: [{ name: wName, label: "优化启动体验", pane_id: pid, kind: engineKind, status: "starting", task: "Check alert", cwd: "/tmp/repo", created_at: createdNow, ended: false }],
    entries: [],
  });
  T.openWorkerDrawer({ worker: wName, immediate: true });
  const esB = openedES[openedES.length - 1];
  esB.emit("meta", { kind: engineKind, status: "starting", structured: false });
  esB.emit("log", logPayload);
  assert.ok(wdThread.innerHTML.includes("wd-startup-fallback"), label + ": alert switches immediately before 20s");
  assert.ok(wdThread.innerHTML.includes("is-alert") && wdThread.innerHTML.includes(wantCls), label + ": renders alert highlight class " + wantCls);
  assert.ok(wdThread.innerHTML.includes(wantCopy), label + ": renders actionable localized guidance");
  assert.ok(wdThread.innerHTML.includes('data-act="startup-term"') && wdThread.innerHTML.includes("打开实时终端"), label + ": preserves manual terminal button");
  assert.ok(!wdThread.innerHTML.includes("wd-startup-term") && !wdThread.innerHTML.includes("termcard") && !wdThread.innerHTML.includes("command not found") && !wdThread.innerHTML.includes("Hooks need review") && !wdThread.innerHTML.includes("Sign in with ChatGPT"), label + ": never leaks raw terminal text on alert");
  // Structured transcript arriving later clears alert fallback
  esB.emit("patch", { base: 0, from: 0, msgs: [{ kind: "user", text: "Check alert" }, { kind: "assistant", text: "Recovered." }] });
  assert.ok(!wdThread.innerHTML.includes("wd-startup-fallback") && wdThread.innerHTML.includes("Recovered."), label + ": structured patch restores normal thread");
  T.closeWorkerDrawer({ immediate: true });
}

// ─── Case C: Standalone #detail booting Codex worker before herdr sets is_agent (and past 90s) hides raw shell launch flags ───
{
  const createdOld = new FakeDate(nowMs - 150000).toISOString();
  T.setState({
    ok: true,
    agents: [],
    shells: [{ pane_id: "w9:p1", name: "wk-fresh", kind: "", status: "shell", is_agent: false, cwd: "/tmp/repo" }],
    machines: [{ id: "", name: "local", local: true, online: true }],
  });
  T.setSup({
    router: { status: "idle", alive: true },
    workers: [{ name: "wk-fresh", label: "刚启动", pane_id: "w9:p1", kind: "codex", status: "starting", task: "Fresh detail check", cwd: "/tmp/repo", created_at: createdOld, ended: false }],
    entries: [],
  });
  T.setView("pane");
  T.setCurrent("w9:p1");
  assert.equal(T.curMode(), "chat", "booting Codex worker opens in chat mode even before herdr marks is_agent or past 90s");
  T.openChat("w9:p1");
  const esC = openedES[openedES.length - 1];
  esC.emit("meta", { kind: "", status: "shell", structured: false });
  esC.emit("log", { text: "dev@box:~/repo$ codex --dangerously-bypass-approvals-and-sandbox\n>_ OpenAI Codex", boot_only: true });
  const detailTh = getEl("#thread");
  assert.ok(detailTh.innerHTML.includes("正在启动，等待首条输出…") && !detailTh.innerHTML.includes("--dangerously-bypass") && !detailTh.innerHTML.includes("termcard"), "standalone detail hides launch flags during booting");
  advanceTimers(T.STARTUP_FALLBACK_MS + 500);
  assert.ok(detailTh.innerHTML.includes("wd-startup-fallback") && !detailTh.innerHTML.includes("wd-startup-term") && !detailTh.innerHTML.includes("OpenAI Codex"), "standalone detail timeout never leaks raw Codex terminal output");
  T.closeStream();
  T.setView("calico");
}

// ─── Case D: Sidebar working Worker todo progress display & fallback/transition safety ───
{
  T.setState({
    ok: true,
    agents: [],
    shells: [],
    machines: [{ id: "", name: "local", local: true, online: true }],
  });
  T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "wk-prog", label: "优化侧栏", pane_id: "w2:p1", kind: "claude", status: "working", task: "Fallback summary task", cwd: "/tmp/repo", ended: false },
      { name: "wk-plain", label: "无计划任务", pane_id: "w2:p2", kind: "codex", status: "working", task: "Inspect build script", cwd: "/tmp/repo", ended: false },
    ],
    entries: [],
  });

  const workingWithTodo = {
    pane_id: "w2:p1", name: "wk-prog", label: "优化侧栏", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/repo",
    todo: { done: 0, total: 3, step: 1, current: "读取代码" },
  };
  const spec1 = T.itemSpec(workingWithTodo, new Map(), []);
  assert.ok(spec1.html.includes('class="sub item-sum is-todo"'), "working worker with todo gets is-todo sub class");
  assert.ok(spec1.html.includes('<span class="sub-todo-ratio">第1/3步</span> · 读取代码'), "renders localized ZH 第1/3步 · 当前步骤");
  assert.equal(spec1.patch.subTitle, "第1/3步 · 读取代码", "tooltip shows full localized todo progress");

  // English localization: Step {step}/{total}
  ctx.window.CalicoI18n.setLang("en");
  const spec1En = T.itemSpec({ ...workingWithTodo, todo: { done: 0, total: 3, step: 1, current: "Read code" } }, new Map(), []);
  assert.ok(spec1En.html.includes('<span class="sub-todo-ratio">Step 1/3</span> · Read code'), "renders localized EN Step 1/3 · step title");
  assert.equal(spec1En.patch.subTitle, "Step 1/3 · Read code", "EN tooltip shows Step 1/3");

  // Zero-step fallback (step=0, done=0) -> falls back to worker.todoSteps instead of Step 0/3 / 第0/3步
  const zeroStepV = { ...workingWithTodo, todo: { done: 0, total: 3, step: 0, current: "Queued" } };
  const specZeroEn = T.itemSpec(zeroStepV, new Map(), []);
  assert.ok(specZeroEn.html.includes('<span class="sub-todo-ratio">0/3 steps</span> · Queued'), "EN zero-step falls back to 0/3 steps");
  ctx.window.CalicoI18n.setLang("zh");
  const specZeroZh = T.itemSpec({ ...workingWithTodo, todo: { done: 0, total: 3, step: 0, current: "待开始" } }, new Map(), []);
  assert.ok(specZeroZh.html.includes('<span class="sub-todo-ratio">0/3 步</span> · 待开始'), "ZH zero-step falls back to 0/3 步");

  // No todo -> keeps original task summary unchanged
  const workingNoTodo = {
    pane_id: "w2:p2", name: "wk-plain", label: "无计划任务", kind: "codex", status: "working", is_agent: true, cwd: "/tmp/repo",
  };
  const specNoTodo = T.itemSpec(workingNoTodo, new Map(), []);
  assert.ok(!specNoTodo.html.includes("sub-todo-ratio") && !specNoTodo.html.includes("is-todo"), "worker without todo keeps original display");
  assert.ok(specNoTodo.html.includes("Inspect build script"), "worker without todo still displays task summary");

  // Non-working statuses (idle / done / blocked / error) never show todo progress
  for (const st of ["idle", "done", "blocked", "error"]) {
    const vSt = { ...workingWithTodo, status: st };
    const sp = T.itemSpec(vSt, new Map(), []);
    assert.ok(!sp.html.includes("sub-todo-ratio"), "status=" + st + " must not show todo progress");
  }

  // All done while still working -> localized all-done text
  const allDoneV = { ...workingWithTodo, todo: { done: 3, total: 3, step: 3, current: "" } };
  const specAllDoneZh = T.itemSpec(allDoneV, new Map(), []);
  assert.ok(specAllDoneZh.html.includes('<span class="sub-todo-ratio">第3/3步</span> · 全部步骤已完成'), "ZH all-done working todo copy");
  ctx.window.CalicoI18n.setLang("en");
  const specAllDoneEn = T.itemSpec(allDoneV, new Map(), []);
  assert.ok(specAllDoneEn.html.includes('<span class="sub-todo-ratio">Step 3/3</span> · All steps completed'), "EN all-done working todo copy");
  ctx.window.CalicoI18n.setLang("zh");

  // XSS escaping in step title
  const xssV = { ...workingWithTodo, todo: { done: 1, total: 3, step: 2, current: '<img src=x onerror="alert(1)">' } };
  const specXss = T.itemSpec(xssV, new Map(), []);
  assert.ok(!specXss.html.includes("<img") && specXss.html.includes("&lt;img"), "step title must be HTML-escaped");

  // In-place patching: todo update 第1/3步 -> 第2/3步 -> cleared (no todo) & glyph update cleanly patch DOM
  const li = makeEl("li", "LI");
  const aEl = makeEl("a", "A");
  const glyphEl = makeEl("glyph", "SPAN");
  const nameEl = makeEl("name", "DIV");
  const nmEl = makeEl("nm", "SPAN");
  const subEl = makeEl("sub", "DIV");
  const dotEl = makeEl("dot", "SPAN");
  nameEl._qs[".nm"] = nmEl;
  nameEl._qs[".item-st-badge"] = null;
  aEl._qs[".glyph"] = glyphEl;
  aEl._qs[".name"] = nameEl;
  aEl._qs[".sub"] = subEl;
  aEl._qs[".dot"] = dotEl;
  li._qs["a.item"] = aEl;
  li._qs[".item-th-btn"] = null;
  li._qs[".item-close-btn"] = null;
  const origQuery = li.querySelector.bind(li);
  li.querySelector = (sel) => (sel in li._qs ? li._qs[sel] : origQuery(sel));
  const origAQuery = aEl.querySelector.bind(aEl);
  aEl.querySelector = (sel) => (sel in aEl._qs ? aEl._qs[sel] : origAQuery(sel));
  const origNameQuery = nameEl.querySelector.bind(nameEl);
  nameEl.querySelector = (sel) => (sel in nameEl._qs ? nameEl._qs[sel] : origNameQuery(sel));

  assert.equal(T.patchSidebarItemInPlace(li, spec1), true);
  assert.equal(subEl.className, "sub item-sum is-todo");
  assert.ok(subEl.innerHTML.includes("第1/3步") && subEl.innerHTML.includes("读取代码"));
  assert.ok(glyphEl.innerHTML.includes('class="eng-fill"'), "in-place patch writes engine brand SVG glyph");
  const prevGlyph = glyphEl.innerHTML;

  const spec2 = T.itemSpec({ ...workingWithTodo, kind: "codex", todo: { done: 1, total: 3, step: 2, current: "编写测试" } }, new Map(), []);
  assert.equal(T.patchSidebarItemInPlace(li, spec2), true);
  assert.ok(subEl.innerHTML.includes("第2/3步") && subEl.innerHTML.includes("编写测试"));
  assert.notEqual(glyphEl.innerHTML, prevGlyph, "in-place patch updates .glyph when worker engine kind changes");

  const specCleared = T.itemSpec({ ...workingWithTodo, todo: null }, new Map(), []);
  assert.equal(T.patchSidebarItemInPlace(li, specCleared), true);
  assert.equal(subEl.className, "sub item-sum");
  assert.equal(subEl.textContent, "Fallback summary task");
}

// ─── Case E: Interrupted / replyless done turn folds interim notes into collapsed steps capsule (#t26887) ───
// As the hub sends it: Turn 1, closed by the next message, one run (block) with its notes; Turn 2's run its own.
{
  const interruptedMsgs = [
    { kind: "user", turn_id: "t1", text: "排查构建耗时问题", first: true },
    { kind: "thought", turn_id: "t1", block: "s1", step_id: "s1", summary: "读取构建配置", duration_ms: 900, text: "Inspecting Makefile" },
    { kind: "assistant", turn_id: "t1", block: "s1", phase: "interim", text: "已读取配置，下一步检查缓存命中率。" },
    { kind: "tool", turn_id: "t1", block: "s1", step_id: "s2", name: "read_file", category: "read", input: "scripts/build.sh", output: "ok", status: "done" },
    { kind: "assistant", turn_id: "t1", block: "s1", phase: "interim", text: "定位到缓存目录未挂载，准备修改脚本。" },
    { kind: "user", turn_id: "t2", text: "顺手把多余临时目录清理也加上" },
    { kind: "thought", turn_id: "t2", block: "s3", step_id: "s3", summary: "合并新要求", status: "running", text: "Incorporating follow-up" },
  ];

  const turns = T.groupThreadMsgs(interruptedMsgs, { isLiveWorking: true, isWaiting: false, isEnded: false });
  assert.equal(turns.length, 2, "two turns built");
  assert.equal(turns[0].status, "done", "interrupted Turn 1 without final reply settles to done");
  assert.equal(turns[0].replies.length, 0, "Turn 1 has no final reply");
  assert.equal(turns[0].segments.length, 1, "Turn 1 steps and interim notes merge into a single done steps segment");
  assert.equal(turns[0].segments[0].kind, "steps");
  assert.equal(turns[0].segments[0].status, "done");
  assert.equal(turns[0].segments[0].steps.filter((x) => x.asNote).length, 2, "both interim broadcasts converted to asNote inside folded steps");
  assert.equal(turns[1].status, "active", "active Turn 2 remains live");

  // Also verify ask boundary preservation when an ended/interrupted replyless turn contains an ask
  const withAskMsgs = [
    { kind: "user", turn_id: "ta", text: "执行迁移", first: true },
    { kind: "assistant", turn_id: "ta", block: "ta1", phase: "interim", text: "准备检查迁移脚本。" },
    { kind: "tool", turn_id: "ta", block: "ta1", step_id: "ta1", name: "read_file", category: "read", input: "migrate.sql", output: "ok", status: "done" },
    { kind: "ask", turn_id: "ta", text: "确认执行？", options: ["确认", "取消"], output: "确认" },
    { kind: "assistant", turn_id: "ta", block: "ta2", phase: "interim", text: "已收到确认，正在收尾。" },
    { kind: "tool", turn_id: "ta", block: "ta2", step_id: "ta2", name: "run_command", category: "command", input: "echo ok", output: "ok", status: "done" },
  ];
  const endedTurns = T.groupThreadMsgs(withAskMsgs, { isLiveWorking: false, isWaiting: false, isEnded: true });
  assert.equal(endedTurns.length, 1);
  assert.equal(endedTurns[0].segments.map((s) => s.kind).join(","), "steps,ask,steps", "ask boundary preserved while folding surrounding interim+steps");

  // Full DOM render check: Turn 1 interim broadcasts are folded into collapsed .tl-capsule.is-done and NOT exposed as .msg.assistant.is-interim
  T.setState({
    ok: true,
    agents: [{ pane_id: "w8:p1", name: "wk-int", label: "追发打断测试", kind: "claude", status: "working", is_agent: true, cwd: "/tmp/repo" }],
    shells: [],
    machines: [{ id: "", name: "local", local: true, online: true }],
  });
  T.setSup({
    router: { status: "idle", alive: true },
    workers: [{ name: "wk-int", label: "追发打断测试", pane_id: "w8:p1", kind: "claude", status: "working", task: "排查构建耗时问题", cwd: "/tmp/repo", ended: false }],
    entries: [],
  });
  T.openWorkerDrawer({ worker: "wk-int", immediate: true });
  const esInt = openedES[openedES.length - 1];
  esInt.emit("patch", { base: 0, from: 0, msgs: interruptedMsgs });
  const renderedHtml = wdThread.innerHTML;
  assert.equal(renderedHtml.includes("msg assistant is-interim"), false, "interrupted Turn 1 interim broadcasts must NOT stay exposed in thread body");
  assert.equal((renderedHtml.match(/class="tl-capsule is-done"/g) || []).length, 1, "interrupted Turn 1 renders single collapsed .tl-capsule.is-done");
  assert.equal(renderedHtml.includes('class="tl-capsule is-live"'), true, "active Turn 2 renders live capsule");
  T.closeWorkerDrawer({ immediate: true });
}

// ─── Case F: Startup alert dynamic reset, bare ⚠ tolerance, neutral ready state, and sanitized error detail ───
{
  const createdNow = new FakeDate(nowMs - 2000).toISOString();
  T.setState({
    ok: true,
    agents: [
      { pane_id: "w1:p77", name: "wk-ready", label: "交接就绪", kind: "claude", status: "starting", is_agent: true, cwd: "/tmp/repo", created_at: createdNow },
      { pane_id: "w1:p78", name: "calico-router", label: "Calico 的终端", kind: "claude", status: "idle", is_agent: true, cwd: "/tmp/repo", created_at: createdNow },
    ],
    shells: [],
    machines: [{ id: "", name: "local", local: true, online: true }],
  });
  T.setSup({
    router: { status: "idle", alive: true, pane_id: "w1:p78" },
    workers: [
      { name: "wk-ready", label: "交接就绪", pane_id: "w1:p77", kind: "claude", status: "starting", task: "Verify startup banner", cwd: "/tmp/repo", created_at: createdNow, ended: false },
    ],
    entries: [],
  });

  // F1: Bare ⚠ warning line must NOT trigger error alert in client fallback
  T.openWorkerDrawer({ worker: "wk-ready", immediate: true });
  const esF1 = openedES[openedES.length - 1];
  esF1.emit("meta", { kind: "claude", status: "starting", structured: false });
  esF1.emit("log", { text: "⚠ Auth conflict: Both a token and an API key are set." });
  assert.equal(wdThread.innerHTML.includes("is-alert-error"), false, "bare ⚠ warning must not false-trigger error alert");
  assert.equal(wdThread.innerHTML.includes("正在启动，等待首条输出…"), true, "bare ⚠ warning stays in quiet startup rail");

  // F2: Server alert="error" with sanitized detail displays .wd-startup-detail (HTML-escaped), clears on alert:"", and transitions cleanly to ready:true without 20s timeout
  esF1.emit("log", { text: "", alert: "error", detail: "bash: …/codex: command not found <tag>" });
  assert.equal(wdThread.innerHTML.includes("is-alert-error"), true, "server error alert mounts red card");
  assert.equal(wdThread.innerHTML.includes('role="alert"'), true, "error alert carries role=alert");
  assert.equal(wdThread.innerHTML.includes('class="wd-startup-detail"'), true, "sanitized detail renders inside alert card");
  assert.equal(wdThread.innerHTML.includes("bash: …/codex: command not found &lt;tag&gt;"), true, "detail text is HTML-escaped");
  assert.equal(wdThread.innerHTML.includes("<tag>"), false, "raw HTML must never inject into detail");

  // Server clears alert with alert:"" while still starting
  esF1.emit("log", { text: "", alert: "" });
  assert.equal(wdThread.innerHTML.includes("is-alert-error"), false, "server alert:\"\" clears stale startup error");
  assert.equal(wdThread.innerHTML.includes("wd-startup-detail"), false, "clearing alert also clears detail");
  assert.equal(wdThread.innerHTML.includes("正在启动，等待首条输出…"), true, "clearing alert restores starting rail");

  // Re-trigger error then clear via ready:true
  esF1.emit("log", { text: "", alert: "error", detail: "API Error: 502 Bad Gateway" });
  assert.equal(wdThread.innerHTML.includes("API Error: 502 Bad Gateway"), true, "detail updates for new error");
  esF1.emit("log", { text: "", ready: true, alert: "" });
  assert.equal(wdThread.innerHTML.includes("is-alert-error"), false, "ready:true clears error alert");
  assert.equal(wdThread.innerHTML.includes("wd-startup-fallback"), false, "ready:true exits fallback card");
  assert.equal(wdThread.innerHTML.includes("wd-startup-note") && wdThread.innerHTML.includes("is-ready"), true, "ready:true mounts neutral ready note");
  assert.equal(wdThread.innerHTML.includes("新会话已就绪，等待消息"), true, "ZH ready copy renders");
  assert.equal(wdThread.innerHTML.includes("aria-live"), false, "neutral ready state must not emit live-region spam");

  // Locale toggle ZH <-> EN updates neutral ready copy cleanly
  ctx.window.CalicoI18n.setLang("en");
  assert.equal(wdThread.innerHTML.includes("Session ready, waiting for first message"), true, "EN ready copy renders");
  ctx.window.CalicoI18n.setLang("zh");
  assert.equal(wdThread.innerHTML.includes("新会话已就绪，等待消息"), true, "ZH ready copy restores");

  // Advancing well past 20s must NEVER trigger yellow timeout box while ready
  advanceTimers(T.STARTUP_FALLBACK_MS + 15000);
  assert.equal(wdThread.innerHTML.includes("is-timeout"), false, "ready session must never trip 20s timeout warning");
  assert.equal(wdThread.innerHTML.includes("is-ready"), true, "ready state persists past 20s waiting for first message");
  T.closeWorkerDrawer({ immediate: true });

  // F3: Standalone #detail (post-handover Router): live/meta idle/done clears stale non-auth error, preserves auth wall, and ready:true renders solo neutral ready state
  T.setView("pane");
  T.setCurrent("w1:p78");
  T.openChat("w1:p78");
  const esF3 = openedES[openedES.length - 1];
  const detailTh = getEl("#thread");
  esF3.emit("meta", { kind: "claude", status: "starting", structured: false });
  esF3.emit("log", { text: "", alert: "error", detail: "Transient startup failure" });
  assert.equal(detailTh.innerHTML.includes("is-alert-error") && detailTh.innerHTML.includes("Transient startup failure"), true, "detail view shows startup error + detail");

  esF3.emit("live", { status: "idle" });
  assert.equal(detailTh.innerHTML.includes("is-alert-error"), false, "live status=idle clears stale startup error alert");
  assert.equal(detailTh.innerHTML.includes("Transient startup failure"), false, "live status=idle clears stale error detail");

  esF3.emit("log", { text: "", alert: "error", detail: "Another stale error" });
  assert.equal(detailTh.innerHTML.includes("is-alert-error"), true, "error alert mounted before meta done");
  esF3.emit("meta", { kind: "claude", status: "done", structured: false });
  assert.equal(detailTh.innerHTML.includes("is-alert-error"), false, "meta status=done clears stale startup error alert");

  // Explicit auth wall must NOT be cleared by idle/done meta or live
  esF3.emit("log", { text: "", alert: "auth" });
  assert.equal(detailTh.innerHTML.includes("is-alert-auth"), true, "auth alert mounts");
  esF3.emit("live", { status: "idle" });
  assert.equal(detailTh.innerHTML.includes("is-alert-auth"), true, "live status=idle preserves explicit auth wall alert");
  esF3.emit("meta", { kind: "claude", status: "done", structured: false });
  assert.equal(detailTh.innerHTML.includes("is-alert-auth"), true, "meta status=done preserves explicit auth wall alert");

  // Explicit ready:true clears auth alert and shows centered neutral ready prompt without 20s timeout
  esF3.emit("log", { text: "", ready: true, alert: "" });
  assert.equal(detailTh.innerHTML.includes("is-alert-auth"), false, "explicit ready:true clears auth alert");
  assert.equal(detailTh.innerHTML.includes("wd-startup-note is-solo is-ready"), true, "standalone detail renders centered neutral ready state");
  assert.equal(detailTh.innerHTML.includes("新会话已就绪，等待消息"), true, "standalone detail shows ZH ready copy");
  advanceTimers(T.STARTUP_FALLBACK_MS + 10000);
  assert.equal(detailTh.innerHTML.includes("is-timeout"), false, "standalone ready session never triggers 20s timeout");

  // First real message replaces ready placeholder cleanly
  esF3.emit("patch", { base: 0, from: 0, msgs: [{ kind: "user", text: "Hello" }, { kind: "assistant", text: "Ready to help." }] });
  assert.equal(detailTh.innerHTML.includes("is-ready"), false, "first transcript patch clears neutral ready placeholder");
  assert.equal(detailTh.innerHTML.includes("Ready to help."), true, "first transcript message renders");
  T.closeStream();
  T.setView("calico");
}

// ─── Case G: Pre-launch shell RC noise suppression & stale startup error clearing on active working progress / structured meta / messages ───
{
  // G1: Client fallback resolveStartupLogAlert ignores pre-launch RC noise & active-TUI-superseded noise, keeps genuine startup errors
  assert.equal(
    T.resolveStartupLogAlert(
      "bash: dircolors: command not found\ndev@box:~/repo$ agy --auto-approve\n○ Thought for 3m 39s\n● Ran commands\n2/4 steps Running command...",
      {},
    ),
    "",
    "pre-launch dircolors + launch cmd + active TUI must not false-alert",
  );
  assert.equal(
    T.resolveStartupLogAlert(
      "bash: dircolors: command not found\n○ Thought for 3m 39s\n● Ran commands\n2/4 步 · Running command...",
      {},
    ),
    "",
    "pre-launch dircolors without echoed launch cmd + active TUI must not false-alert",
  );
  assert.equal(
    T.resolveStartupLogAlert("bash: custom_rc_helper: command not found\nAntigravity CLI\nLoading…", {}),
    "",
    "pre-launch shell error superseded by Agent TUI banner must not false-alert",
  );
  assert.equal(
    T.resolveStartupLogAlert(
      "bash: dircolors: command not found\ndev@box:~/repo$ claude --dangerously-skip-permissions\nbash: claude: command not found",
      {},
    ),
    "error",
    "genuine claude command not found after launch must still alert error",
  );
  assert.equal(
    T.resolveStartupLogAlert("dev@box:~/repo$ codex --full-auto\nProcess exited with code 1", {}),
    "error",
    "genuine exited with code 1 must still alert error",
  );
  assert.equal(
    T.resolveStartupLogAlert("dev@box:~/repo$ /opt/agents/claude\nbash: /opt/agents/claude: Permission denied", {}),
    "error",
    "genuine permission denied must still alert error",
  );
  assert.equal(
    T.resolveStartupLogAlert("bash: /usr/local/bin/agy: cannot execute binary file: Exec format error", {}),
    "error",
    "genuine exec format error must still alert error",
  );

  // isLiveActiveWorkingProgress guards against empty or error tails while recognizing real progress
  assert.equal(T.isLiveActiveWorkingProgress({ status: "working", tail: "2/4 步 · Running command..." }), true);
  assert.equal(T.isLiveActiveWorkingProgress({ status: "working", tail: "2/4 步" }), true);
  assert.equal(T.isLiveActiveWorkingProgress({ status: "working", tail: "Thought for 3m 39s" }), true);
  assert.equal(T.isLiveActiveWorkingProgress({ status: "working", tail: "Step 2", meta: "12s · 3.2k tokens" }), true);
  assert.equal(T.isLiveActiveWorkingProgress({ status: "working", tail: "" }), false);
  assert.equal(T.isLiveActiveWorkingProgress({ status: "working", tail: "bash: claude: command not found" }), false);
  assert.equal(T.isLiveActiveWorkingProgress({ status: "starting", tail: "2/4 steps Running command..." }), false);

  // G2: Worker Drawer (#wd-thread) clears stale startup error card on active live progress, structured meta, and messages
  const createdNow = new FakeDate(nowMs - 3000).toISOString();
  T.setState({
    ok: true,
    agents: [
      { pane_id: "w1:p88", name: "wk-agy", label: "实时进度恢复", kind: "antigravity", status: "working", is_agent: true, cwd: "/tmp/repo", created_at: createdNow },
    ],
    shells: [],
    machines: [{ id: "", name: "local", local: true, online: true }],
  });
  T.setSup({
    router: { status: "idle", alive: true },
    workers: [
      { name: "wk-agy", label: "实时进度恢复", pane_id: "w1:p88", kind: "antigravity", status: "error", task: "Verify startup alert clearing", cwd: "/tmp/repo", created_at: createdNow, ended: false },
    ],
    entries: [],
  });
  T.openWorkerDrawer({ worker: "wk-agy", immediate: true });
  const esG2 = openedES[openedES.length - 1];
  esG2.emit("meta", { kind: "antigravity", status: "working", structured: false });
  esG2.emit("log", { text: "", alert: "error", detail: "bash: dircolors: command not found" });
  assert.equal(wdThread.innerHTML.includes("is-alert-error"), true, "stale error card mounts before active progress arrives");
  assert.equal(wdThread.innerHTML.includes("bash: dircolors: command not found"), true, "stale error detail renders");

  // Empty tail or error tail while status=working MUST NOT falsely clear an error card
  esG2.emit("live", { status: "working", tail: "" });
  assert.equal(wdThread.innerHTML.includes("is-alert-error"), true, "empty working live tail must not clear error card");
  esG2.emit("live", { status: "working", tail: "bash: claude: command not found" });
  assert.equal(wdThread.innerHTML.includes("is-alert-error"), true, "error-looking working live tail must not clear error card");

  // Active working progress clears stale error card immediately even when supW.status was transiently "error"
  esG2.emit("live", { status: "working", tail: "2/4 步 · Running command..." });
  assert.equal(wdThread.innerHTML.includes("is-alert-error"), false, "active live progress clears stale startup error card");
  assert.equal(wdThread.innerHTML.includes("bash: dircolors: command not found"), false, "active live progress clears stale error detail");
  assert.equal(wdThread.innerHTML.includes("正在启动，等待首条输出…"), true, "clearing error restores quiet startup rail");

  // Re-mount error, then meta.structured=true clears it and suppresses 20s timeout
  esG2.emit("log", { text: "", alert: "error", detail: "bash: dircolors: command not found" });
  assert.equal(wdThread.innerHTML.includes("is-alert-error"), true, "error re-mounted before structured meta");
  esG2.emit("meta", { kind: "antigravity", status: "working", structured: true });
  assert.equal(wdThread.innerHTML.includes("is-alert-error"), false, "meta.structured=true clears stale startup error card");
  advanceTimers(T.STARTUP_FALLBACK_MS + 5000);
  assert.equal(wdThread.innerHTML.includes("is-timeout"), false, "meta.structured=true stops startup timeout timer");

  // Explicit auth alert is preserved across working live progress & structured meta until real messages arrive
  esG2.emit("log", { text: "", alert: "auth" });
  assert.equal(wdThread.innerHTML.includes("is-alert-auth"), true, "auth alert mounts");
  esG2.emit("live", { status: "working", tail: "2/4 步 · Running command..." });
  assert.equal(wdThread.innerHTML.includes("is-alert-auth"), true, "working live progress preserves explicit auth wall");
  esG2.emit("meta", { kind: "antigravity", status: "working", structured: true });
  assert.equal(wdThread.innerHTML.includes("is-alert-auth"), true, "structured meta preserves explicit auth wall until messages arrive");

  // Legacy "messages" event clears startup state permanently and subsequent stale log cannot re-mount error card
  esG2.emit("messages", [{ kind: "user", text: "Verify startup alert clearing" }, { kind: "assistant", text: "Working on it." }]);
  assert.equal(wdThread.innerHTML.includes("is-alert-auth") || wdThread.innerHTML.includes("wd-startup-fallback"), false, "messages event clears startup alert card");
  assert.equal(wdThread.innerHTML.includes("Working on it."), true, "messages event renders assistant reply");
  esG2.emit("log", { text: "", alert: "error", detail: "bash: dircolors: command not found" });
  assert.equal(wdThread.innerHTML.includes("is-alert-error"), false, "stale log after messages arrived cannot re-mount startup error card");
  T.closeWorkerDrawer({ immediate: true });

  // G3: Standalone #detail (#thread) clears stale error on live active working progress, meta.structured=true, and messages
  T.resetChat();
  T.setView("pane");
  T.setCurrent("w1:p88");
  T.openChat("w1:p88");
  const esG3 = openedES[openedES.length - 1];
  const detailTh = getEl("#thread");
  esG3.emit("meta", { kind: "antigravity", status: "working", structured: false });
  esG3.emit("log", { text: "", alert: "error", detail: "bash: dircolors: command not found" });
  assert.equal(detailTh.innerHTML.includes("is-alert-error"), true, "detail view mounts stale error card");
  esG3.emit("live", { status: "working", tail: "Thought for 3m 39s" });
  assert.equal(detailTh.innerHTML.includes("is-alert-error"), false, "detail view clears stale error card on active live working progress");

  esG3.emit("log", { text: "", alert: "error", detail: "bash: dircolors: command not found" });
  assert.equal(detailTh.innerHTML.includes("is-alert-error"), true, "detail view re-mounts error before structured meta");
  esG3.emit("meta", { kind: "antigravity", status: "working", structured: true });
  assert.equal(detailTh.innerHTML.includes("is-alert-error"), false, "detail view clears stale error card on meta.structured=true");

  esG3.emit("log", { text: "", alert: "error", detail: "bash: dircolors: command not found" });
  esG3.emit("messages", [{ kind: "user", text: "Run checks" }, { kind: "assistant", text: "Checks running." }]);
  assert.equal(detailTh.innerHTML.includes("is-alert-error"), false, "detail view clears stale error card on messages event");
  assert.equal(detailTh.innerHTML.includes("Checks running."), true, "detail view renders messages event");
  T.closeStream();
  T.setView("calico");
}

console.log("ALL_WORKER_BOOT_AND_PROGRESS_TESTS_OK");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("web worker boot & sidebar progress test failed: %v\n%s", err, out)
	}
	t.Log(string(out))
}

type sseTestRecorder struct {
	mu      sync.Mutex
	hdr     http.Header
	code    int
	buf     bytes.Buffer
	flushed chan struct{}
}

func newSSETestRecorder() *sseTestRecorder {
	return &sseTestRecorder{
		hdr:     make(http.Header),
		flushed: make(chan struct{}, 64),
	}
}

func (r *sseTestRecorder) Header() http.Header { return r.hdr }
func (r *sseTestRecorder) WriteHeader(statusCode int) {
	r.mu.Lock()
	r.code = statusCode
	r.mu.Unlock()
}
func (r *sseTestRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.Write(p)
}
func (r *sseTestRecorder) Flush() {
	select {
	case r.flushed <- struct{}{}:
	default:
	}
}

type parsedSSEEvent struct {
	Event string
	Data  map[string]any
}

func (r *sseTestRecorder) events() []parsedSSEEvent {
	r.mu.Lock()
	raw := r.buf.String()
	r.mu.Unlock()
	var out []parsedSSEEvent
	for _, block := range strings.Split(raw, "\n\n") {
		var ev, data string
		for _, ln := range strings.Split(block, "\n") {
			if strings.HasPrefix(ln, "event: ") {
				ev = strings.TrimSpace(strings.TrimPrefix(ln, "event: "))
			} else if strings.HasPrefix(ln, "data: ") {
				data = strings.TrimSpace(strings.TrimPrefix(ln, "data: "))
			}
		}
		if ev == "" || data == "" {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(data), &m) == nil {
			out = append(out, parsedSSEEvent{Event: ev, Data: m})
		}
	}
	return out
}

func TestStreamChatKnownWorkerOmitsRawTerminalLogAndPreservesAgentMeta(t *testing.T) {
	t.Parallel()

	type mockState struct {
		mu           sync.Mutex
		agentKind    *string
		agentSt      string
		screen       string
		detectScreen string
	}
	newMockServer := func(ms *mockState) *herdrConn {
		return &herdrConn{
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
					ms.mu.Lock()
					ak := ms.agentKind
					ast := ms.agentSt
					scr := ms.screen
					dscr := ms.detectScreen
					ms.mu.Unlock()
					var res any
					switch req.Method {
					case "agent.get":
						res = map[string]any{
							"agent": map[string]any{
								"name":         "wk-test",
								"agent":        ak,
								"agent_status": ast,
								"cwd":          "/tmp/repo",
							},
						}
					case "pane.read":
						txt := scr
						if src, _ := req.Params["source"].(string); src == "detection" && dscr != "" {
							txt = dscr
						}
						res = map[string]any{
							"read": map[string]any{
								"text":     txt,
								"revision": 1,
							},
						}
					default:
						res = map[string]any{"ok": true}
					}
					b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
					_, _ = c2.Write(append(b, '\n'))
				}()
				return c1, nil
			},
		}
	}

	waitEvents := func(t *testing.T, rec *sseTestRecorder, pred func([]parsedSSEEvent) bool) []parsedSSEEvent {
		t.Helper()
		deadline := time.After(4 * time.Second)
		for {
			evs := rec.events()
			if pred(evs) {
				return evs
			}
			select {
			case <-rec.flushed:
			case <-deadline:
				t.Fatalf("timed out waiting for SSE events; got %+v", rec.events())
			}
		}
	}

	t.Run("codex_worker_before_herdr_detect_omits_raw_text_and_surfaces_alerts", func(t *testing.T) {
		t.Parallel()
		ms := &mockState{
			agentKind: nil, // herdr has not detected codex yet
			agentSt:   "",
			screen:    "dev@box:~/repo$ codex --dangerously-bypass-approvals-and-sandbox -m gpt-5.4\n>_ OpenAI Codex\n❯ ",
		}
		h := newHerdr(filepath.Join(t.TempDir(), "mock.sock"), "devbox", t.TempDir())
		h.local.conn = newMockServer(ms)
		srv := &Server{
			home:  t.TempDir(),
			herdr: h,
			sup: &Super{
				st: &State{
					Workers: map[string]*Worker{
						"wk-codex": {
							Name:      "wk-codex",
							PaneID:    "w1:p1",
							Kind:      "codex",
							Status:    "starting",
							CreatedAt: time.Now().Add(-3 * time.Minute), // even past old 90s grace
							Ended:     false,
						},
					},
				},
			},
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w1:p1/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w1:p1")
		rec := newSSETestRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.streamChat(rec, req)
		}()

		evs := waitEvents(t, rec, func(es []parsedSSEEvent) bool {
			hasMeta, hasLog := false, false
			for _, e := range es {
				if e.Event == "meta" {
					hasMeta = true
				}
				if e.Event == "log" {
					hasLog = true
				}
			}
			return hasMeta && hasLog
		})

		var metaEv, logEv *parsedSSEEvent
		for i := range evs {
			if evs[i].Event == "meta" && metaEv == nil {
				metaEv = &evs[i]
			}
			if evs[i].Event == "log" && logEv == nil {
				logEv = &evs[i]
			}
		}
		if metaEv == nil || metaEv.Data["kind"] != "codex" || metaEv.Data["status"] != "starting" {
			t.Fatalf("meta = %+v, want kind=codex status=starting (never shell)", metaEv)
		}
		if logEv == nil || logEv.Data["text"] != "" {
			t.Fatalf("known worker startup log must omit raw terminal text, got %+v", logEv)
		}
		if logEv.Data["boot_only"] != true {
			t.Fatalf("boot banner log must set boot_only=true, got %+v", logEv)
		}

		// Transition terminal to Codex Hooks review prompt -> emits alert="prompt" STILL with empty text.
		ms.mu.Lock()
		ms.screen = "Hooks need review\n 1 hook is new or changed.\n› 1. Review hooks\n  2. Trust all and continue"
		ms.mu.Unlock()

		evs2 := waitEvents(t, rec, func(es []parsedSSEEvent) bool {
			for _, e := range es {
				if e.Event == "log" && e.Data["alert"] == "prompt" {
					return true
				}
			}
			return false
		})
		for _, e := range evs2 {
			if e.Event == "log" && e.Data["text"] != "" {
				t.Fatalf("known worker SSE log leaked raw text: %+v", e.Data)
			}
		}
		cancel()
		<-done
	})

	t.Run("remote_node_pane_context_preserves_agent_meta_and_omits_raw_text", func(t *testing.T) {
		t.Parallel()
		ms := &mockState{
			agentKind: nil,
			screen:    "Welcome to Codex\nSign in with ChatGPT\nSign in with API key",
		}
		h := newHerdr(filepath.Join(t.TempDir(), "mock.sock"), "mac", t.TempDir())
		h.local.conn = newMockServer(ms)
		srv := &Server{
			home:  t.TempDir(),
			herdr: h,
			node:  true,
		}
		srv.applyNodePaneContext(nodePaneContext{
			PaneID:      "w8:p1",
			Name:        "mac-codex",
			Kind:        "codex",
			MarkStarted: true,
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w8:p1/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w8:p1")
		rec := newSSETestRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.streamChat(rec, req)
		}()

		evs := waitEvents(t, rec, func(es []parsedSSEEvent) bool {
			for _, e := range es {
				if e.Event == "log" && e.Data["alert"] == "auth" {
					return true
				}
			}
			return false
		})
		sawMeta := false
		for _, e := range evs {
			if e.Event == "meta" {
				sawMeta = true
				if e.Data["kind"] != "codex" || e.Data["status"] == "shell" {
					t.Fatalf("remote node meta = %+v, want kind=codex non-shell", e.Data)
				}
			}
			if e.Event == "log" && e.Data["text"] != "" {
				t.Fatalf("remote node log leaked raw text: %+v", e.Data)
			}
		}
		if !sawMeta {
			t.Fatal("expected meta event from remote node streamChat")
		}
		cancel()
		<-done
	})

	t.Run("idle_ready_with_bare_warning_emits_ready_and_no_error", func(t *testing.T) {
		t.Parallel()
		claudeKind := "claude"
		ms := &mockState{
			agentKind: &claudeKind,
			agentSt:   "idle",
			screen: strings.Join([]string{
				`dev@box:~/repo$ claude --dangerously-skip-permissions`,
				`⚠ Auth conflict: Both a token (claude.ai) and an API key (ANTHROPIC_API_KEY) are set.`,
				`Claude Code v2.4.0`,
				`❯ `,
				`? for shortcuts`,
			}, "\n"),
		}
		h := newHerdr(filepath.Join(t.TempDir(), "mock.sock"), "devbox", t.TempDir())
		h.local.conn = newMockServer(ms)
		srv := &Server{home: t.TempDir(), herdr: h}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w5:p1/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w5:p1")
		rec := newSSETestRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.streamChat(rec, req)
		}()

		evs := waitEvents(t, rec, func(es []parsedSSEEvent) bool {
			for _, e := range es {
				if e.Event == "log" {
					return true
				}
			}
			return false
		})
		var logEv *parsedSSEEvent
		for i := range evs {
			if evs[i].Event == "log" {
				logEv = &evs[i]
				break
			}
		}
		if logEv == nil {
			t.Fatal("expected log event for idle ready session")
		}
		if logEv.Data["ready"] != true {
			t.Fatalf("idle ready session must emit ready=true, got %+v", logEv.Data)
		}
		if logEv.Data["alert"] != "" {
			t.Fatalf("idle ready session must emit alert=\"\", got %+v", logEv.Data)
		}
		if logEv.Data["text"] != "" {
			t.Fatalf("idle ready session must omit raw terminal text, got %+v", logEv.Data)
		}
		if _, hasDetail := logEv.Data["detail"]; hasDetail {
			t.Fatalf("idle ready session must not emit error detail, got %+v", logEv.Data)
		}
		cancel()
		<-done
	})

	t.Run("idle_screen_with_auth_wall_still_reports_auth_not_ready", func(t *testing.T) {
		t.Parallel()
		claudeKind := "claude"
		ms := &mockState{
			agentKind: &claudeKind,
			agentSt:   "idle",
			screen: strings.Join([]string{
				`⏺ Login reached its time limit · Please run /login`,
				`❯ `,
				`? for shortcuts`,
			}, "\n"),
		}
		h := newHerdr(filepath.Join(t.TempDir(), "mock.sock"), "devbox", t.TempDir())
		h.local.conn = newMockServer(ms)
		srv := &Server{home: t.TempDir(), herdr: h}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w5:p2/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w5:p2")
		rec := newSSETestRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.streamChat(rec, req)
		}()

		evs := waitEvents(t, rec, func(es []parsedSSEEvent) bool {
			for _, e := range es {
				if e.Event == "log" && e.Data["alert"] == "auth" {
					return true
				}
			}
			return false
		})
		for _, e := range evs {
			if e.Event == "log" && e.Data["ready"] == true {
				t.Fatalf("auth wall must never emit ready=true, got %+v", e.Data)
			}
		}
		cancel()
		<-done
	})

	t.Run("real_startup_error_emits_sanitized_detail_then_clears_on_idle_ready", func(t *testing.T) {
		t.Parallel()
		codexKind := "codex"
		ms := &mockState{
			agentKind: &codexKind,
			agentSt:   "starting",
			screen: strings.Join([]string{
				`dev@box:~/repo$ codex --dangerously-bypass-approvals-and-sandbox --api-key sk-secret12345678`,
				`✗ Failed to read /Users/alice/secret-proj/config.toml with --api-key sk-secret12345678`,
			}, "\n"),
		}
		h := newHerdr(filepath.Join(t.TempDir(), "mock.sock"), "devbox", t.TempDir())
		h.local.conn = newMockServer(ms)
		srv := &Server{home: t.TempDir(), herdr: h}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w5:p3/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w5:p3")
		rec := newSSETestRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.streamChat(rec, req)
		}()

		evs := waitEvents(t, rec, func(es []parsedSSEEvent) bool {
			for _, e := range es {
				if e.Event == "log" && e.Data["alert"] == "error" {
					return true
				}
			}
			return false
		})
		var errEv *parsedSSEEvent
		for i := range evs {
			if evs[i].Event == "log" && evs[i].Data["alert"] == "error" {
				errEv = &evs[i]
				break
			}
		}
		if errEv == nil {
			t.Fatal("expected error log event")
		}
		detail, _ := errEv.Data["detail"].(string)
		if !strings.Contains(detail, "Failed to read") || !strings.Contains(detail, "…/config.toml") {
			t.Fatalf("expected sanitized detail with reason and basename, got %q", detail)
		}
		for _, bad := range []string{"--api-key", "sk-secret", "alice", "secret-proj", "--dangerously-bypass"} {
			if strings.Contains(detail, bad) {
				t.Fatalf("detail %q leaked sensitive text %q", detail, bad)
			}
		}
		if errEv.Data["text"] != "" {
			t.Fatalf("known worker error log must keep text empty, got %+v", errEv.Data)
		}

		// Recover into idle prompt -> emits ready:true + alert:"" with no detail.
		ms.mu.Lock()
		ms.agentSt = "idle"
		ms.screen = "⚠ Auth notice: local config\n› \n? for shortcuts"
		ms.mu.Unlock()

		evs2 := waitEvents(t, rec, func(es []parsedSSEEvent) bool {
			for _, e := range es {
				if e.Event == "log" && e.Data["ready"] == true {
					return true
				}
			}
			return false
		})
		var readyEv *parsedSSEEvent
		for i := range evs2 {
			if evs2[i].Event == "log" && evs2[i].Data["ready"] == true {
				readyEv = &evs2[i]
				break
			}
		}
		if readyEv == nil || readyEv.Data["alert"] != "" {
			t.Fatalf("recovery ready event = %+v, want ready=true alert=\"\"", readyEv)
		}
		if _, hasDetail := readyEv.Data["detail"]; hasDetail {
			t.Fatalf("recovery ready event must omit detail, got %+v", readyEv.Data)
		}
		cancel()
		<-done
	})

	t.Run("plain_shell_keeps_raw_terminal_log_fallback", func(t *testing.T) {
		t.Parallel()
		ms := &mockState{
			agentKind: nil,
			screen:    "$ tail -f app.log\nserver listening on :8080",
		}
		h := newHerdr(filepath.Join(t.TempDir(), "mock.sock"), "devbox", t.TempDir())
		h.local.conn = newMockServer(ms)
		srv := &Server{
			home:  t.TempDir(),
			herdr: h,
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w3:p1/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w3:p1")
		rec := newSSETestRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.streamChat(rec, req)
		}()

		evs := waitEvents(t, rec, func(es []parsedSSEEvent) bool {
			for _, e := range es {
				if e.Event == "log" {
					return true
				}
			}
			return false
		})
		var metaEv, logEv *parsedSSEEvent
		for i := range evs {
			if evs[i].Event == "meta" {
				metaEv = &evs[i]
			}
			if evs[i].Event == "log" {
				logEv = &evs[i]
			}
		}
		if metaEv == nil || metaEv.Data["status"] != "shell" || metaEv.Data["kind"] != "" {
			t.Fatalf("plain shell meta = %+v, want kind=\"\" status=shell", metaEv)
		}
		if logEv == nil || !strings.Contains(logEv.Data["text"].(string), "tail -f app.log") {
			t.Fatalf("plain shell must keep raw log text, got %+v", logEv)
		}
		cancel()
		<-done
	})

	t.Run("working_agent_with_pre_launch_dircolors_and_active_tui_never_false_alerts", func(t *testing.T) {
		t.Parallel()
		agyKind := "antigravity"
		ms := &mockState{
			agentKind: &agyKind,
			agentSt:   "working",
			screen: strings.Join([]string{
				`bash: dircolors: command not found`,
				`○ Thought for 3m 39s`,
				`● Ran commands`,
				`2/4 steps Running command...`,
			}, "\n"),
			detectScreen: strings.Join([]string{
				`○ Thought for 3m 39s`,
				`● Ran commands`,
				`2/4 steps Running command...`,
			}, "\n"),
		}
		h := newHerdr(filepath.Join(t.TempDir(), "mock.sock"), "devbox", t.TempDir())
		h.local.conn = newMockServer(ms)
		srv := &Server{home: t.TempDir(), herdr: h}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w6:p1/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w6:p1")
		rec := newSSETestRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.streamChat(rec, req)
		}()

		evs := waitEvents(t, rec, func(es []parsedSSEEvent) bool {
			hasLog, hasLive := false, false
			for _, e := range es {
				if e.Event == "log" {
					hasLog = true
				}
				if e.Event == "live" && e.Data["status"] == "working" {
					hasLive = true
				}
			}
			return hasLog && hasLive
		})
		for _, e := range evs {
			if e.Event == "log" {
				if e.Data["alert"] != "" {
					t.Fatalf("active working agent with pre-launch dircolors must emit alert=\"\", got %+v", e.Data)
				}
				if _, hasDetail := e.Data["detail"]; hasDetail {
					t.Fatalf("active working agent must not emit error detail, got %+v", e.Data)
				}
				if e.Data["text"] != "" {
					t.Fatalf("known worker must omit raw log text, got %+v", e.Data)
				}
			}
		}
		cancel()
		<-done
	})

	t.Run("transient_startup_error_clears_when_agent_enters_active_working_state", func(t *testing.T) {
		t.Parallel()
		agyKind := "antigravity"
		ms := &mockState{
			agentKind: &agyKind,
			agentSt:   "starting",
			screen: strings.Join([]string{
				`dev@box:~/repo$ agy --auto-approve`,
				`✗ Connection reset by peer`,
			}, "\n"),
		}
		h := newHerdr(filepath.Join(t.TempDir(), "mock.sock"), "devbox", t.TempDir())
		h.local.conn = newMockServer(ms)
		srv := &Server{home: t.TempDir(), herdr: h}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w6:p2/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w6:p2")
		rec := newSSETestRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.streamChat(rec, req)
		}()

		waitEvents(t, rec, func(es []parsedSSEEvent) bool {
			for _, e := range es {
				if e.Event == "log" && e.Data["alert"] == "error" && e.Data["detail"] == "Connection reset by peer" {
					return true
				}
			}
			return false
		})

		// Agent recovers into active working TUI while recent_unwrapped still retains the historical error line above.
		ms.mu.Lock()
		ms.agentSt = "working"
		ms.detectScreen = "○ Thought for 12s\n● Ran commands\n2/4 steps Running command..."
		ms.mu.Unlock()

		evs2 := waitEvents(t, rec, func(es []parsedSSEEvent) bool {
			sawErr := false
			for _, e := range es {
				if e.Event == "log" && e.Data["alert"] == "error" {
					sawErr = true
				} else if sawErr && e.Event == "log" && e.Data["alert"] == "" {
					return true
				}
			}
			return false
		})
		var clearEv *parsedSSEEvent
		for i := len(evs2) - 1; i >= 0; i-- {
			if evs2[i].Event == "log" {
				clearEv = &evs2[i]
				break
			}
		}
		if clearEv == nil || clearEv.Data["alert"] != "" {
			t.Fatalf("expected final log event to clear alert, got %+v", clearEv)
		}
		if _, hasDetail := clearEv.Data["detail"]; hasDetail {
			t.Fatalf("cleared log event must omit detail, got %+v", clearEv.Data)
		}
		cancel()
		<-done
	})

	t.Run("working_status_with_real_command_not_found_still_alerts", func(t *testing.T) {
		t.Parallel()
		claudeKind := "claude"
		ms := &mockState{
			agentKind: &claudeKind,
			agentSt:   "working",
			screen: strings.Join([]string{
				`dev@box:~/repo$ claude --dangerously-skip-permissions`,
				`bash: claude: command not found`,
			}, "\n"),
		}
		h := newHerdr(filepath.Join(t.TempDir(), "mock.sock"), "devbox", t.TempDir())
		h.local.conn = newMockServer(ms)
		srv := &Server{home: t.TempDir(), herdr: h}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w6:p3/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w6:p3")
		rec := newSSETestRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.streamChat(rec, req)
		}()

		waitEvents(t, rec, func(es []parsedSSEEvent) bool {
			for _, e := range es {
				if e.Event == "log" && e.Data["alert"] == "error" && e.Data["detail"] == "bash: claude: command not found" {
					return true
				}
			}
			return false
		})
		cancel()
		<-done
	})

	t.Run("working_active_tui_with_auth_wall_still_alerts_auth", func(t *testing.T) {
		t.Parallel()
		agyKind := "antigravity"
		ms := &mockState{
			agentKind: &agyKind,
			agentSt:   "working",
			screen: strings.Join([]string{
				`○ Thought for 2s`,
				`Welcome to the Antigravity CLI. You are currently not signed in.`,
				`Select login method`,
			}, "\n"),
		}
		h := newHerdr(filepath.Join(t.TempDir(), "mock.sock"), "devbox", t.TempDir())
		h.local.conn = newMockServer(ms)
		srv := &Server{home: t.TempDir(), herdr: h}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/panes/w6:p4/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w6:p4")
		rec := newSSETestRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.streamChat(rec, req)
		}()

		waitEvents(t, rec, func(es []parsedSSEEvent) bool {
			for _, e := range es {
				if e.Event == "log" && e.Data["alert"] == "auth" {
					return true
				}
			}
			return false
		})
		cancel()
		<-done
	})
}

func TestStatePromotesActiveBootingWorkerOutOfShells(t *testing.T) {
	home := t.TempDir()
	mockDial := func(ctx context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go func() {
			defer c2.Close()
			line, err := bufio.NewReader(c2).ReadBytes('\n')
			if err != nil {
				return
			}
			var req struct {
				ID     string `json:"id"`
				Method string `json:"method"`
			}
			_ = json.Unmarshal(line, &req)
			var res any
			switch req.Method {
			case "workspace.list":
				res = map[string]any{"workspaces": []map[string]any{
					{"workspace_id": "w1", "number": 1, "label": "wk-codex"},
					{"workspace_id": "w2", "number": 2, "label": "standalone-gemini"},
					{"workspace_id": "w3", "number": 3, "label": "plain-shell"},
					{"workspace_id": "w4", "number": 4, "label": "ended-wk"},
				}}
			case "pane.list":
				res = map[string]any{"panes": []map[string]any{
					{"pane_id": "w1:p1", "workspace_id": "w1", "agent": nil, "agent_status": "", "cwd": "/tmp/repo"},
					{"pane_id": "w2:p1", "workspace_id": "w2", "agent": nil, "agent_status": "", "cwd": "/tmp/repo"},
					{"pane_id": "w3:p1", "workspace_id": "w3", "agent": nil, "agent_status": "", "cwd": "/tmp/repo"},
					{"pane_id": "w4:p1", "workspace_id": "w4", "agent": nil, "agent_status": "", "cwd": "/tmp/repo"},
				}}
			case "agent.list":
				res = map[string]any{"agents": []map[string]any{}}
			default:
				res = map[string]any{"ok": true}
			}
			resp, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
			_, _ = c2.Write(append(resp, '\n'))
		}()
		return c1, nil
	}

	h := newHerdr(filepath.Join(home, "mock-herdr.sock"), "devbox", home)
	h.local.conn.dial = mockDial
	srv := &Server{
		home:  home,
		herdr: h,
		sup: &Super{
			st: &State{
				Workers: map[string]*Worker{
					"wk-codex": {
						Name:      "wk-codex",
						Label:     "Codex 启动排查",
						PaneID:    "w1:p1",
						Kind:      "codex",
						Status:    "starting",
						CreatedAt: time.Now().Add(-2 * time.Minute),
						Ended:     false,
					},
					"ended-wk": {
						Name:      "ended-wk",
						PaneID:    "w4:p1",
						Kind:      "claude",
						Status:    "failed",
						CreatedAt: time.Now().Add(-5 * time.Minute),
						Ended:     true,
					},
				},
			},
		},
	}
	srv.preparePaneLaunch(context.Background(), "", "gemini", "w2:p1", "standalone-gemini", "/tmp/repo", "", nil)

	st := srv.state(context.Background())
	if !st.OK {
		t.Fatalf("state error: %s", st.Error)
	}
	agents := map[string]AgentView{}
	for _, a := range st.Agents {
		agents[a.PaneID] = a
	}
	shells := map[string]AgentView{}
	for _, sh := range st.Shells {
		shells[sh.PaneID] = sh
	}

	if a, ok := agents["w1:p1"]; !ok || !a.IsAgent || a.Kind != "codex" || a.Status != "starting" || a.Label != "Codex 启动排查" {
		t.Fatalf("active booting worker w1:p1 must be promoted to Agents, got agents=%+v shells=%+v", agents, shells)
	}
	if a, ok := agents["w2:p1"]; !ok || !a.IsAgent || a.Kind != "gemini" || a.Status != "starting" {
		t.Fatalf("recently launched standalone pane w2:p1 must be promoted to Agents, got agents=%+v shells=%+v", agents, shells)
	}
	if sh, ok := shells["w3:p1"]; !ok || sh.IsAgent || sh.Status != "shell" {
		t.Fatalf("plain shell w3:p1 must remain in Shells, got agents=%+v shells=%+v", agents, shells)
	}
	if sh, ok := shells["w4:p1"]; !ok || sh.IsAgent || sh.Status != "shell" {
		t.Fatalf("ended worker pane w4:p1 must remain in Shells, got agents=%+v shells=%+v", agents, shells)
	}
}

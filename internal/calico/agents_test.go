package calico

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAgentsHeader(t *testing.T) {
	if got := parseAgentsHeader(agentsHeader([]string{"claude", "agy", "doubao", "cursor", "pi", "omp"})); len(got) != 6 || got[0] != "claude" || got[1] != "agy" || got[2] != "doubao" || got[3] != "cursor" || got[4] != "pi" || got[5] != "omp" {
		t.Fatalf("round trip: %v", got)
	}
	if got := parseAgentsHeader(agentsHeader(nil)); got == nil || len(got) != 0 {
		t.Fatalf("none should be known and empty: %#v", got)
	}
	if parseAgentsHeader("") != nil {
		t.Fatal("an older node's missing header should be unknown")
	}
	if got := parseAgentsHeader("claude, rm -rf ,codex"); len(got) != 2 {
		t.Fatalf("unknown names should be dropped: %v", got)
	}
}

func TestAgentMissingRemote(t *testing.T) {
	h := &Herdr{local: &Machine{Local: true}, remote: map[string]*Machine{
		"old": {ID: "old", Name: "old", Online: true},
		"mac": {ID: "mac", Name: "mac", Online: true, Agents: []string{"claude"}},
	}}
	s := &Server{herdr: h}
	if err := s.agentMissing("old", "codex"); err != nil {
		t.Fatalf("unknown list should let it try: %v", err)
	}
	if err := s.agentMissing("mac", "claude"); err != nil {
		t.Fatalf("installed: %v", err)
	}
	if err := s.agentMissing("mac", "codex"); err == nil || !strings.Contains(err.Error(), "mac 上没装 Codex") {
		t.Fatalf("missing: %v", err)
	}
	if err := s.agentMissing("mac", "cursor"); err == nil || !strings.Contains(err.Error(), "找不到 cursor-agent 命令") {
		t.Fatalf("missing cursor: %v", err)
	}
	if err := s.agentMissing("mac", "pi"); err == nil || !strings.Contains(err.Error(), "mac 上没装 Pi（找不到 pi 命令）") {
		t.Fatalf("missing pi: %v", err)
	}
	if err := s.agentMissing("mac", "omp"); err == nil || !strings.Contains(err.Error(), "mac 上没装 Oh My Pi（找不到 omp 命令）") {
		t.Fatalf("missing omp: %v", err)
	}
}

func TestCursorAgentBinMapping(t *testing.T) {
	if got := binForKind("cursor"); got != "cursor-agent" {
		t.Fatalf("binForKind(cursor) = %q, want cursor-agent", got)
	}
	if got := binForKind("claude"); got != "claude" {
		t.Fatalf("binForKind(claude) = %q, want claude", got)
	}

	// Ensure a generic `agent` binary does not falsely detect Cursor, while
	// `cursor-agent` in ~/.local/bin does.
	home := t.TempDir()
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeExecFile(filepath.Join(localBin, "agent"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	prev, hadPrev := binCache.Load("cursor-agent")
	binCache.Delete("cursor-agent")
	defer func() {
		if hadPrev {
			binCache.Store("cursor-agent", prev)
		} else {
			binCache.Delete("cursor-agent")
		}
	}()

	t.Setenv("PATH", localBin)
	if got := findBin("cursor-agent", home); got != "" {
		t.Fatalf("generic agent must not satisfy cursor-agent lookup, got %q", got)
	}

	cursorBin := filepath.Join(localBin, "cursor-agent")
	if err := writeExecFile(cursorBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	binCache.Delete("cursor-agent")
	if got := detectAgents(home); !slices.Contains(got, "cursor") {
		t.Fatalf("detectAgents with cursor-agent = %v, want cursor included", got)
	}
}

func TestDetectAgentsPiAndOmp(t *testing.T) {
	if got := binForKind("pi"); got != "pi" {
		t.Fatalf("binForKind(pi) = %q, want pi", got)
	}
	if got := binForKind("omp"); got != "omp" {
		t.Fatalf("binForKind(omp) = %q, want omp", got)
	}
	home := t.TempDir()
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pi", "omp"} {
		if err := writeExecFile(filepath.Join(localBin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		prev, hadPrev := binCache.Load(name)
		binCache.Delete(name)
		n := name
		t.Cleanup(func() {
			if hadPrev {
				binCache.Store(n, prev)
			} else {
				binCache.Delete(n)
			}
		})
	}
	t.Setenv("PATH", localBin)
	got := detectAgents(home)
	if !slices.Contains(got, "pi") || !slices.Contains(got, "omp") {
		t.Fatalf("detectAgents = %v, want pi and omp included", got)
	}
}

func TestAgentErrRe(t *testing.T) {
	for l, want := range map[string]bool{
		// Fatal API / auth / quota / prefix errors -> true
		"● Please run /login · API Error: 403 Gateway: quota exceeded: Daily Limits exceeded.": true,
		"⎿  API Error: 529 overloaded":                                                 true,
		"■ unexpected status 401 Unauthorized":                                         true,
		"■ stream disconnected unexpectedly":                                           true,
		"Error: invalid api key":                                                       true,
		"error: connection refused":                                                    true,
		"Rate limit exceeded, try again later":                                         true,
		"unexpected status 502 Bad Gateway":                                            true,
		"⚠ Credit balance is too low":                                                  true,
		"⚠ Error: upstream request failed":                                             true,
		"⚠ Connection timed out":                                                       true,
		"⚠ Warning: API Error: 529 overloaded":                                         true,
		"API Error: 429 RESOURCE_EXHAUSTED":                                            true,
		"RESOURCE_EXHAUSTED":                                                           true,
		"Gemini quota reached. Resets in 2h.":                                          true,
		"You've hit your limit":                                                        true,
		"You've hit your 5-hour usage limit.":                                          true,
		"Claude AI usage limit reached. Resets at 14:00 UTC.":                          true,
		"Claude 5-hour limit reached":                                                  true,
		"Opus weekly limit reached ∙ resets Oct 6, 1pm":                                true,
		"⎿  Session limit reached ∙ resets 5pm":                                        true,
		"You’ve hit your Opus limit · resets 3pm":                                      true,
		"Your quota has been reached":                                                  true,
		"Your credit balance is too low to access the API":                             true,
		"You exceeded your current quota, please check your plan and billing details.": true,
		"You have reached your Google AI Ultra quota limit for Gemini 3.1 Pro.":        true,
		"您的账户余额不足":                                                                     true,
		"当前额度已用完，请稍后再试":                                                                true,

		"⎿  API Error (429): You have reached your daily limit": true,
		"Request failed: rate limit exceeded":                   true,
		"HTTP 429: rate limit exceeded":                         true,
		"stream error: rate limit exceeded":                     true,
		"Daily quota exceeded":                                  true,
		"Agent model quota exhausted.":                          true,
		"⎿  Context limit reached · /compact to continue":       true,
		"● 5-hour limit reached ∙ resets 3pm":                   true,

		// Prose summarizing a worker's exhausted quota -> false
		"Worker beta stopped after hitting usage limit reached and quota exceeded on its account.": false,
		"The worker hit your weekly limit, so I moved the job to Codex.":                           false,
		"● 本轮已完成汇总：子助手 worker-a 触发额度已满，已等待人工确认。":                                                   false,
		"已复核：worker-a 的额度已用完，主助手自身无异常。":                                                            false,
		"已复核：worker-a 报告 usage limit reached for gemini-4-neon-medium，主路由自身无异常。":                   false,
		"Context limit reached 的处理逻辑在 router_retry.go，我加了测试。":                                      false,
		"Your quota has not been reached yet.":                                                     false,

		// Non-fatal CLI warnings (including model fallback and soft quota/limit notices) -> false
		`⚠ Warning`: false,
		`⚠ Warning └ "gemini-4-neon-xhigh" is no longer available. Using "Gemini 4 Neon (High)"`:         false,
		`⚠ Warning: "gemini-4-neon-xhigh" is no longer available. Using "Gemini 4 Neon (High)" instead.`: false,
		`  │ ⚠ warning: deprecated flag ignored`:                                                         false,
		`⚠ Warn: a newer CLI version is available`:                                                       false,
		`⚠ [Warning] experimental feature enabled`:                                                       false,
		`⚠ 警告：当前模型已自动回退`:                                                                                 false,
		`⚠ "gemini-4-neon-xhigh" is no longer available. Using "Gemini 4 Neon (High)"`:                   false,
		`└ "gemini-4-neon-xhigh" is no longer available. Using "Gemini 4 Neon (High)"`:                   false,
		`⚠ Warning: Third-party quota reached; falling back to Gemini 4 Neon`:                            false,
		`⚠ Warning: Approaching your 5-hour limit (90% used)`:                                            false,
		`⚠ 警告：第三方模型额度已满，当前继续使用 Gemini`:                                                                   false,

		// Tool JSON / third-party API error stdout -> false
		`  └ {"status":"error","data":null,"error":{"message":"Remote API error: missing cluster or queue name"}}`: false,
		`{"status":"error","code":401,"error":"401 Unauthorized"}`:                                                 false,

		// Normal agent reasoning / task text / quota status prose -> false
		"○ Thought for 8.0s (The backup has failed twice, so I'm considering a different route)":        false,
		"○ Thought for 4.2s (Claude quota reached; Gemini weekly limit at 67% remaining)":               false,
		"purchase-ingest-run is waiting for the logs of the f2-vs-f4 comparison and the failed backup.": false,
		"purchase-ingest-run is pulling the comparison job's latest error output (python.stderr).":      false,
		"Gemini weekly limit at 67% remaining":                                                          false,
		"Gemini weekly limit at 67%":                                                                    false,
		"Gemini 5-hour limit has 80% left":                                                              false,
		"Claude quota reached; Gemini remains available":                                                false,
		"No usage limit reached yet; Gemini is available":                                               false,
		"Haven't hit your daily limit yet":                                                              false,
		"Credit balance is $50 remaining":                                                               false,
	} {
		if got := isAgentErrLine(l); got != want {
			t.Errorf("isAgentErrLine(%q): got %v, want %v", l, got, want)
		}
	}
}

func TestRouterScreenError(t *testing.T) {
	cases := []struct {
		name   string
		screen string
		want   string
	}{
		{
			name: "model fallback warning block is ignored on silent turn",
			screen: strings.Join([]string{
				"reply with calico reply if needed.",
				"⚠ Warning",
				`└ "gemini-4-neon-xhigh" is no longer available. Using "Gemini 4 Neon (High)" instead.`,
				"",
				"❯ ",
			}, "\n"),
			want: "",
		},
		{
			name: "warning block with error-prefixed continuation line is ignored",
			screen: strings.Join([]string{
				"reply with calico reply if needed.",
				"⚠ Warning",
				"└ Error loading optional plugin config; continuing with defaults.",
				"",
				"❯ ",
			}, "\n"),
			want: "",
		},
		{
			name: "real API error after non-fatal warning is still caught",
			screen: strings.Join([]string{
				"reply with calico reply if needed.",
				"⚠ Warning",
				`└ "gemini-4-neon-xhigh" is no longer available. Using "Gemini 4 Neon (High)" instead.`,
				"",
				"⎿  API Error: 529 overloaded",
				"❯ ",
			}, "\n"),
			want: "⎿  API Error: 529 overloaded",
		},
		{
			name: "real warning-symbol error is still caught",
			screen: strings.Join([]string{
				"reply with calico reply if needed.",
				"⚠ Credit balance is too low",
				"Please top up your account.",
				"",
			}, "\n"),
			want: "⚠ Credit balance is too low Please top up your account.",
		},
		{
			name: "fatal API error inside warning continuation is still caught",
			screen: strings.Join([]string{
				"reply with calico reply if needed.",
				"⚠ Warning",
				"└ unexpected status 429 Too Many Requests",
				"",
			}, "\n"),
			want: "└ unexpected status 429 Too Many Requests",
		},
		{
			name: "tool JSON error line is ignored on silent turn",
			screen: strings.Join([]string{
				"reply with calico reply if needed.",
				"• Ran cli-tool query --dry-run",
				`  └ {"status":"error","data":null,"error":{"message":"Remote API error: missing cluster or queue name"}}`,
				"❯ ",
			}, "\n"),
			want: "",
		},
		{
			name: "tool output tree lines with quota text are ignored",
			screen: strings.Join([]string{
				"reply with calico reply if needed.",
				"• Ran calico peek worker-a",
				"  │ Third-party quota reached. Please switch to Gemini models.",
				"  ├ Error: rate/usage limit reached",
				"  └ insufficient_quota",
				"❯ ",
			}, "\n"),
			want: "",
		},
		{
			name: "code and diff lines with quota error literals are ignored",
			screen: strings.Join([]string{
				"reply with calico reply if needed.",
				`+	msg := "Third-party quota reached. Please switch to Gemini models."`,
				`-	// Error: usage limit reached`,
				`142 | Error: insufficient_quota`,
				`"quota exceeded"`,
				"❯ ",
			}, "\n"),
			want: "",
		},
		{
			name: "non-fatal warning containing quota/limit prose is not overridden by broad agentFatalErrRe",
			screen: strings.Join([]string{
				"reply with calico reply if needed.",
				"⚠ Warning: Third-party quota reached; falling back to Gemini 4 Neon",
				"⚠ Warning",
				"└ Approaching your 5-hour limit; continuing with current model.",
				"⚠ 警告：第三方模型额度已满，继续使用当前模型",
				"❯ ",
			}, "\n"),
			want: "",
		},
		{
			name: "normal assistant reply discussing quota status never triggers routerScreenError",
			screen: strings.Join([]string{
				"reply with calico reply if needed.",
				"○ Thought for 3.1s (Checking pools: Claude quota reached; Gemini weekly limit at 67% remaining.)",
				"● Checked quota snapshot for all pools:",
				"  Gemini weekly limit at 67% remaining.",
				"  Claude quota reached; Gemini remains available.",
				"❯ ",
			}, "\n"),
			want: "",
		},
		{
			name: "stale quota banner before normal assistant reply is ignored",
			screen: strings.Join([]string{
				"Third-party quota reached. Please switch to Gemini models.",
				"● Checked all workers — everything is green, staying silent.",
				"❯ ",
			}, "\n"),
			want: "",
		},
		{
			name: "unprefixed quota status prose lines are ignored",
			screen: strings.Join([]string{
				"reply with calico reply if needed.",
				"Gemini weekly limit at 67% remaining",
				"Claude quota reached; Gemini remains available",
				"No usage limit reached; credit balance is $50 remaining",
				"❯ ",
			}, "\n"),
			want: "",
		},
		{
			name: "real CLI 429 RESOURCE_EXHAUSTED after partial assistant line is still caught",
			screen: strings.Join([]string{
				"reply with calico reply if needed.",
				"● Checking worker logs...",
				"API Error: 429 RESOURCE_EXHAUSTED",
				"❯ ",
			}, "\n"),
			want: "API Error: 429 RESOURCE_EXHAUSTED",
		},
		{
			name: "real bare quota exhaustion banner after partial assistant line is still caught",
			screen: strings.Join([]string{
				"reply with calico reply if needed.",
				"● Checking worker logs...",
				"Gemini quota reached. Resets in 2h.",
				"❯ ",
			}, "\n"),
			want: "Gemini quota reached. Resets in 2h.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := routerScreenError(tc.screen); got != tc.want {
				t.Errorf("routerScreenError() = %q, want %q", got, tc.want)
			}
		})
	}
	// A bulleted line is an error only as a whole banner, not as the start of a sentence.
	for line, isErr := range map[string]bool{
		"● 5-hour limit reached ∙ resets 3pm":                        true,
		"● Claude usage limit reached. Your limit will reset at 3pm": true,
		"● You've reached your quota limit. Resets 3pm":              true,
		"● Gemini quota exceeded for quota metric 'requests'":        true,
		"● 当前额度已用完。":                                                 true,
		"● 当前模型额度已满，所以我把 worker-a 切到了 Codex。":                        false,
		"● Claude 额度已满，我改用 Codex 继续。":                                false,
		"● API rate limit exceeded 这个报错来自测试夹具，已经修好。":                 false,
		"● Context limit reached 的处理逻辑在 router_retry.go，我加了测试。":      false,
	} {
		if got := routerScreenError("Reply with `calico reply` if needed.\n" + line + "\n❯ \n"); (got != "") != isErr {
			t.Errorf("routerScreenError(%q) = %q, want an error: %v", line, got, isErr)
		}
	}
}

func TestHasBackground(t *testing.T) {
	for screen, want := range map[string]bool{
		" How's the CLI experience so far?\n [1] Good  [2] Fine\n? for shortcuts      auto · Gemini 4 Neon · xhigh · 1 task(s) · /tasks\n": true,
		"❯ \n  ⏵⏵ bypass permissions on · 1 background task · ↓ to manage":                                                                 true,
		"❯ \n  ⏵⏵ bypass permissions on (shift+tab to cycle)":                                                                              false,
		"● Created 3 tasks for the release\n\n❯ \n  ? for shortcuts":                                                                       false,
		"? for shortcuts      auto · Gemini 4 Neon · xhigh":                                                                                false,
	} {
		if got := hasBackground(screen); got != want {
			t.Errorf("%q: got %v, want %v", screen, got, want)
		}
	}
}

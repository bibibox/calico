package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestModelArgs(t *testing.T) {
	cases := []struct {
		name   string
		kind   string
		model  string
		effort string
		want   []string
	}{
		{
			name:   "agy suffixed model drops conflicting effort",
			kind:   "agy",
			model:  "gemini-4-neon-medium",
			effort: "xhigh",
			want:   []string{"--model", "gemini-4-neon-medium"},
		},
		{
			name:   "antigravity alias suffixed model drops effort",
			kind:   "antigravity",
			model:  "claude-opus-5-5-high",
			effort: "low",
			want:   []string{"--model", "claude-opus-5-5-high"},
		},
		{
			name:   "agy all effort suffixes strip --effort",
			kind:   "agy",
			model:  "gemini-4-neon-max",
			effort: "high",
			want:   []string{"--model", "gemini-4-neon-max"},
		},
		{
			name:   "agy xhigh suffix strips --effort case-insensitively",
			kind:   "agy",
			model:  "gemini-4-hydrogen-XHigh",
			effort: "medium",
			want:   []string{"--model", "gemini-4-hydrogen-XHigh"},
		},
		{
			name:   "agy orchestrator drops unsupported effort",
			kind:   "agy",
			model:  "gemini-pro-orchestrator",
			effort: "high",
			want:   []string{"--model", "gemini-pro-orchestrator"},
		},
		{
			name:   "agy orchestrator variant drops unsupported effort",
			kind:   "antigravity",
			model:  "gemini-pro-orchestrator-neon",
			effort: "medium",
			want:   []string{"--model", "gemini-pro-orchestrator-neon"},
		},
		{
			name:   "agy default model keeps effort",
			kind:   "agy",
			model:  "",
			effort: "low",
			want:   []string{"--effort", "low"},
		},
		{
			name:   "agy base family model without suffix keeps effort",
			kind:   "agy",
			model:  "gemini-4-neon",
			effort: "high",
			want:   []string{"--model", "gemini-4-neon", "--effort", "high"},
		},
		{
			name:   "claude keeps model and effort",
			kind:   "claude",
			model:  "sonnet",
			effort: "high",
			want:   []string{"--model", "sonnet", "--effort", "high"},
		},
		{
			name:   "claude model ending with -high still keeps effort",
			kind:   "claude",
			model:  "custom-high",
			effort: "medium",
			want:   []string{"--model", "custom-high", "--effort", "medium"},
		},
		{
			name:   "codex keeps model and effort",
			kind:   "codex",
			model:  "gpt-6.2-sol",
			effort: "xhigh",
			want:   []string{"-m", "gpt-6.2-sol", "-c", `model_reasoning_effort="xhigh"`},
		},
		{
			name:   "doubao empty defaults to Auto + high",
			kind:   "doubao",
			model:  "",
			effort: "",
			want:   []string{"--model", "Auto", "--effort", "high"},
		},
		{
			name:   "doubao Auto ID without effort defaults effort to high",
			kind:   "doubao",
			model:  "9",
			effort: "",
			want:   []string{"--model", "9", "--effort", "high"},
		},
		{
			name:   "doubao empty model with explicit effort uses Auto + effort",
			kind:   "doubao",
			model:  "",
			effort: "low",
			want:   []string{"--model", "Auto", "--effort", "low"},
		},
		{
			name:   "doubao explicit model and effort",
			kind:   "doubao",
			model:  "5101",
			effort: "max",
			want:   []string{"--model", "5101", "--effort", "max"},
		},
		{
			name:   "doubao explicit non-default model omits empty effort",
			kind:   "doubao",
			model:  "5101",
			effort: "",
			want:   []string{"--model", "5101"},
		},
		{
			name:   "cursor passes model and effort for non-parameterized model",
			kind:   "cursor",
			model:  "composer-2.5",
			effort: "high",
			want:   []string{"--model", "composer-2.5", "--effort", "high"},
		},
		{
			name:   "cursor parameterized model with baked effort omits redundant --effort",
			kind:   "cursor-agent",
			model:  "claude-opus-4-8[context=1m,effort=high,fast=false]",
			effort: "max",
			want:   []string{"--model", "claude-opus-4-8[context=1m,effort=high,fast=false]"},
		},
		{
			name:   "cursor empty model passes effort without model flag",
			kind:   "cursor",
			model:  "",
			effort: "high",
			want:   []string{"--effort", "high"},
		},
		{
			name:   "pi passes model and effort",
			kind:   "pi",
			model:  "anthropic/claude-sonnet-4-5",
			effort: "high",
			want:   []string{"--model", "anthropic/claude-sonnet-4-5", "--effort", "high"},
		},
		{
			name:   "pi drops effort when model carries :thinking suffix",
			kind:   "pi",
			model:  "anthropic/claude-sonnet-4-5:medium",
			effort: "high",
			want:   []string{"--model", "anthropic/claude-sonnet-4-5:medium"},
		},
		{
			name:   "omp alias passes model and effort",
			kind:   "oh-my-pi",
			model:  "openai/gpt-5.4",
			effort: "auto",
			want:   []string{"--model", "openai/gpt-5.4", "--effort", "auto"},
		},
		{
			name:   "omp preserves effort for non-thinking :free tag",
			kind:   "omp",
			model:  "openrouter/demo:free",
			effort: "high",
			want:   []string{"--model", "openrouter/demo:free", "--effort", "high"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := modelArgs(tc.kind, tc.model, tc.effort)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("modelArgs(%q, %q, %q) = %#v, want %#v", tc.kind, tc.model, tc.effort, got, tc.want)
			}
		})
	}
	if got := bypassArgs("doubao"); !reflect.DeepEqual(got, []string{"-y"}) {
		t.Fatalf("bypassArgs(doubao) = %#v, want [-y]", got)
	}
	if got := bypassArgs("cursor"); !reflect.DeepEqual(got, []string{"--force"}) {
		t.Fatalf("bypassArgs(cursor) = %#v, want [--force]", got)
	}
	if got := bypassArgs("pi"); !reflect.DeepEqual(got, []string{"--approve"}) {
		t.Fatalf("bypassArgs(pi) = %#v, want [--approve]", got)
	}
	if got := bypassArgs("omp"); !reflect.DeepEqual(got, []string{"--auto-approve"}) {
		t.Fatalf("bypassArgs(omp) = %#v, want [--auto-approve]", got)
	}
	if got := bypassArgs("oh-my-pi"); !reflect.DeepEqual(got, []string{"--auto-approve"}) {
		t.Fatalf("bypassArgs(oh-my-pi) = %#v, want [--auto-approve]", got)
	}
	if got := effectiveEffort("cursor", "auto", "high"); got != "high" {
		t.Fatalf("effectiveEffort(cursor auto) = %q, want high", got)
	}
	if got := effectiveEffort("cursor", "claude-opus-4-8[context=1m,effort=high,fast=false]", "max"); got != "" {
		t.Fatalf("effectiveEffort(cursor baked effort) = %q, want empty", got)
	}
	if got := effectiveEffort("omp", "openai/gpt-5.4:high", "medium"); got != "" {
		t.Fatalf("effectiveEffort(omp suffixed) = %q, want empty", got)
	}
}

func TestParseAndApplyAgyModels(t *testing.T) {
	raw := `
gemini-4-neon-high	Gemini 4 Neon (High)
gemini-4-neon-xhigh	Gemini 4 Neon (XHigh)
gemini-4-neon-medium	Gemini 4 Neon (Medium)
gemini-4-neon-low	Gemini 4 Neon (Low)
gemini-4-carbon-medium	Gemini 4 Carbon (Medium)
gemini-4-carbon-high	Gemini 4 Carbon (High)
gemini-4-carbon-low	Gemini 4 Carbon (Low)
gemini-pro-orchestrator-neon	Orchestrator (Neon)
gemini-pro-orchestrator	Orchestrator (Carbon)
gpt-oss-120b-medium	GPT-OSS 120B (Medium)
`
	t.Run("default configured to carbon high", func(t *testing.T) {
		info := &ModelInfo{Kind: "agy", Models: parseAgyModels(raw)}
		applyAgyModelCapabilities(info, "Gemini 4 Carbon (High)")

		if len(info.Models) != 10 {
			t.Fatalf("parsed %d models, want 10", len(info.Models))
		}
		if info.Default != "gemini-4-carbon-high" {
			t.Fatalf("default = %q, want gemini-4-carbon-high", info.Default)
		}
		if info.DefaultEffort != "high" {
			t.Fatalf("default_effort = %q, want high", info.DefaultEffort)
		}
		wantDefEffs := []string{"low", "medium", "high"}
		if !reflect.DeepEqual(info.Efforts, wantDefEffs) {
			t.Fatalf("info.Efforts = %#v, want %#v", info.Efforts, wantDefEffs)
		}
		for _, m := range info.Models {
			if m.Efforts == nil || len(m.Efforts) != 0 {
				t.Fatalf("model %s: Efforts = %#v, want explicit empty []string{}", m.ID, m.Efforts)
			}
		}

		// Verify JSON preserves empty arrays ("efforts": []) rather than omitting them.
		b, err := json.Marshal(info)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var wire struct {
			Efforts []string `json:"efforts"`
			Models  []struct {
				ID      string          `json:"id"`
				Efforts json.RawMessage `json:"efforts"`
			} `json:"models"`
		}
		if err := json.Unmarshal(b, &wire); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		for _, m := range wire.Models {
			if string(m.Efforts) != "[]" {
				t.Fatalf("model %s JSON efforts = %s, want []", m.ID, string(m.Efforts))
			}
		}
	})

	t.Run("default configured to orchestrator has no efforts", func(t *testing.T) {
		info := &ModelInfo{Kind: "agy", Models: parseAgyModels(raw)}
		applyAgyModelCapabilities(info, "Orchestrator (Carbon)")

		if info.Default != "gemini-pro-orchestrator" {
			t.Fatalf("default = %q, want gemini-pro-orchestrator", info.Default)
		}
		if info.DefaultEffort != "" {
			t.Fatalf("default_effort = %q, want empty", info.DefaultEffort)
		}
		if info.Efforts == nil || len(info.Efforts) != 0 {
			t.Fatalf("info.Efforts = %#v, want empty []string{}", info.Efforts)
		}
	})

	t.Run("no default setting yields empty kind efforts", func(t *testing.T) {
		info := &ModelInfo{Kind: "agy", Models: parseAgyModels(raw)}
		applyAgyModelCapabilities(info, "")

		if info.Default != "" || info.DefaultEffort != "" {
			t.Fatalf("unexpected default %q / %q", info.Default, info.DefaultEffort)
		}
		if info.Efforts == nil || len(info.Efforts) != 0 {
			t.Fatalf("info.Efforts = %#v, want empty []string{}", info.Efforts)
		}
	})
}

func TestModelOptEffortsJSONDistinguishesInheritAndNone(t *testing.T) {
	opts := []ModelOpt{
		{ID: "opus", Label: "Opus"}, // nil -> inherit
		{ID: "gemini-4-neon-medium", Label: "Neon (Med)", Efforts: []string{}}, // [] -> none
		{ID: "sonnet", Efforts: []string{"low", "medium", "high"}},
	}
	b, err := json.Marshal(opts)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var wire []struct {
		ID      string          `json:"id"`
		Efforts json.RawMessage `json:"efforts"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if string(wire[0].Efforts) != "null" {
		t.Fatalf("nil Efforts serialized as %s, want null", string(wire[0].Efforts))
	}
	if string(wire[1].Efforts) != "[]" {
		t.Fatalf("empty Efforts serialized as %s, want []", string(wire[1].Efforts))
	}
	if string(wire[2].Efforts) != `["low","medium","high"]` {
		t.Fatalf("populated Efforts serialized as %s", string(wire[2].Efforts))
	}
}

func TestClaudeModelsPreservesInheritAndExplicitEmptyEfforts(t *testing.T) {
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	settings := `{"model":"sonnet","env":{"CLAUDE_CODE_MODEL_CAPABILITIES":"gw/full=effort,xhigh_effort;gw/noeff=;gw/bare"}}`
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	t.Setenv("CLAUDE_CODE_MODEL_CAPABILITIES", "")

	s := &Server{home: home}
	info := &ModelInfo{Kind: "claude", Efforts: allEfforts}
	s.claudeModels(context.Background(), info)

	byID := map[string]ModelOpt{}
	for _, m := range info.Models {
		byID[m.ID] = m
	}
	if byID["opus"].Efforts != nil {
		t.Fatalf("alias opus should inherit (nil), got %#v", byID["opus"].Efforts)
	}
	if !reflect.DeepEqual(byID["gw/full"].Efforts, []string{"low", "medium", "high", "xhigh"}) {
		t.Fatalf("gw/full efforts = %#v", byID["gw/full"].Efforts)
	}
	if byID["gw/noeff"].Efforts == nil || len(byID["gw/noeff"].Efforts) != 0 {
		t.Fatalf("gw/noeff should be explicit empty [], got %#v", byID["gw/noeff"].Efforts)
	}
	if byID["gw/bare"].Efforts != nil {
		t.Fatalf("gw/bare without '=' should inherit (nil), got %#v", byID["gw/bare"].Efforts)
	}
}

func TestParseAndFetchDoubaoModels(t *testing.T) {
	sample := `{"type":"result","subtype":"success","is_error":false,"result":{"type":"model_list","models":[{"id":"9","name":"Auto","is_default":true,"efforts":["low","medium","high"],"default_effort":"high"},{"id":"5","name":"Doubao 2.1 Pro","is_default":false,"efforts":["low","medium","high"],"default_effort":"high"},{"id":"5101","name":"DeepSeek V4.1 Flash","is_default":false,"efforts":["low","high","max"],"default_effort":"high"}]}}`

	models, defID, defEffort, defEfforts, ok := parseDoubaoModels([]byte(sample))
	if !ok {
		t.Fatal("parseDoubaoModels failed on valid output")
	}
	if defID != "9" || defEffort != "high" {
		t.Fatalf("default = %q / %q, want 9 / high", defID, defEffort)
	}
	if !reflect.DeepEqual(defEfforts, []string{"low", "medium", "high"}) {
		t.Fatalf("defEfforts = %#v", defEfforts)
	}
	if len(models) != 3 || models[0].Label != "Auto" || !reflect.DeepEqual(models[2].Efforts, []string{"low", "high", "max"}) {
		t.Fatalf("models = %#v", models)
	}

	// Error envelope must be rejected.
	if _, _, _, _, ok := parseDoubaoModels([]byte(`{"type":"result","subtype":"error","is_error":true}`)); ok {
		t.Fatal("expected error envelope to fail")
	}

	// End-to-end doubaoModels with noisy stderr (must only parse stdout).
	dir := t.TempDir()
	fakeBin := filepath.Join(dir, "doubao")
	script := "#!/bin/sh\necho '正在拉取必要资源，请稍后...' >&2\necho '[cli-chat] {\"level\":\"info\"}' >&2\nprintf '%s\\n' '" + sample + "'\n"
	if err := writeExecFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	prev, hadPrev := binCache.Load("doubao")
	binCache.Store("doubao", fakeBin)
	defer func() {
		if hadPrev {
			binCache.Store("doubao", prev)
		} else {
			binCache.Delete("doubao")
		}
	}()

	s := &Server{home: dir}
	info := &ModelInfo{Kind: "doubao", Efforts: allEfforts}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.doubaoModels(ctx, info)
	if info.Default != "9" || info.DefaultEffort != "high" || len(info.Models) != 3 {
		t.Fatalf("doubaoModels = %+v", info)
	}
	if !reflect.DeepEqual(info.Efforts, []string{"low", "medium", "high"}) {
		t.Fatalf("info.Efforts = %#v, want [low medium high]", info.Efforts)
	}
}

func TestDesktopCodexFallback(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bundled := writeFakeCLIScript(t, dir, "codex", "exit 0")
	if runtime.GOOS != "darwin" {
		if got := desktopCodex(home); got != "" {
			t.Fatalf("unexpected macOS bundle on %s: %s", runtime.GOOS, got)
		}
		return
	}
	if got := desktopCodex(home); got != bundled {
		t.Fatalf("desktopCodex = %q, want %q", got, bundled)
	}
	pathDir := t.TempDir()
	t.Setenv("PATH", pathDir)
	t.Setenv("SHELL", "/usr/bin/false")
	old, ok := binCache.LoadAndDelete("codex")
	t.Cleanup(func() {
		binCache.Delete("codex")
		if ok {
			binCache.Store("codex", old)
		}
	})
	// Developer machines may already have a system-wide standalone installation.
	want := bundled
	for _, system := range []string{"/opt/homebrew/bin/codex", "/usr/local/bin/codex"} {
		if isFile(system) {
			want = system
			break
		}
	}
	if got := findBin("codex", home); got != want {
		t.Fatalf("findBin with launchd PATH = %q, want %q", got, want)
	}
	binCache.Delete("codex")
	standalone := writeFakeCLIScript(t, pathDir, "codex", "exit 0")
	if got := findBin("codex", home); got != standalone {
		t.Fatalf("findBin = %q, want standalone CLI %q", got, standalone)
	}
}

func TestParseAndFetchCursorModels(t *testing.T) {
	raw := "\x1b[1mAvailable models\x1b[0m\n\n" +
		"\x1b[32mauto\x1b[0m \x1b[2m- Auto (current, default)\x1b[0m\n" +
		"\x1b[36mcomposer-2.5\x1b[0m \x1b[2m- Composer 2.5\x1b[0m\n" +
		"\x1b[36mclaude-4.6-opus-max\x1b[0m \x1b[2m- Claude 4.6 Opus (Max) (current)\x1b[0m\n" +
		"- claude-opus-4-8[context=1m,effort=high,fast=false] - Claude Opus 4.8\n" +
		"gpt-5.4-high\n\n" +
		"\x1b[2mTip: use --model <id> (or /model <id> in interactive mode) to switch. Parameterized models also accept quoted overrides, e.g. --model 'claude-opus-4-8[context=1m,effort=high,fast=false]'.\x1b[0m\n"

	models, defID := parseCursorModels(raw)
	if defID != "auto" {
		t.Fatalf("defID = %q, want auto", defID)
	}
	if len(models) != 5 {
		t.Fatalf("got %d models: %+v", len(models), models)
	}
	if models[0].ID != "auto" || models[0].Label != "Auto" {
		t.Errorf("models[0] = %+v", models[0])
	}
	if models[2].ID != "claude-4.6-opus-max" || models[2].Label != "Claude 4.6 Opus (Max)" {
		t.Errorf("models[2] display parenthetical disturbed: %+v", models[2])
	}
	if models[3].ID != "claude-opus-4-8[context=1m,effort=high,fast=false]" || models[3].Label != "Claude Opus 4.8" {
		t.Errorf("models[3] parameterized mismatch: %+v", models[3])
	}
	if models[4].ID != "gpt-5.4-high" || models[4].Label != "" {
		t.Errorf("models[4] bare id mismatch: %+v", models[4])
	}
	for _, m := range models {
		if cursorModelHasBakedEffort(m.ID) {
			if m.Efforts == nil || len(m.Efforts) != 0 {
				t.Fatalf("baked-effort cursor model %s Efforts = %#v, want explicit empty []string{}", m.ID, m.Efforts)
			}
		} else if m.Efforts != nil {
			t.Fatalf("unparameterized cursor model %s Efforts = %#v, want nil (inherit catalog efforts)", m.ID, m.Efforts)
		}
	}

	// Empty account / error output must yield zero models.
	if ms, def := parseCursorModels("\x1b[33mNo models available for this account.\x1b[0m\n"); len(ms) != 0 || def != "" {
		t.Fatalf("expected empty on no models, got %+v / %q", ms, def)
	}
	if ms, def := parseCursorModels("\x1b[33m⚠ Warning: The provided API key is invalid.\x1b[0m\n"); len(ms) != 0 || def != "" {
		t.Fatalf("expected empty on warning, got %+v / %q", ms, def)
	}

	// End-to-end cursorModels with ANSI stderr noise and explicit empty Efforts JSON.
	dir := t.TempDir()
	fakeBin := filepath.Join(dir, "cursor-agent")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" != \"--list-models\" ]; then exit 2; fi\n" +
		"printf '\\033[33m⚠ stderr notice\\033[0m\\n' >&2\n" +
		"printf 'Available models\\n\\n\\033[32mauto\\033[0m - Auto (default)\\ncomposer-2.5 - Composer 2.5\\n\\nTip: use --model <id>\\n'\n"
	if err := writeExecFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	prev, hadPrev := binCache.Load("cursor-agent")
	binCache.Store("cursor-agent", fakeBin)
	defer func() {
		if hadPrev {
			binCache.Store("cursor-agent", prev)
		} else {
			binCache.Delete("cursor-agent")
		}
	}()

	s := &Server{home: dir}
	info := &ModelInfo{Kind: "cursor", Efforts: allEfforts}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.cursorModels(ctx, info)
	if info.Default != "auto" || len(info.Models) != 2 {
		t.Fatalf("cursorModels = %+v", info)
	}
	if !reflect.DeepEqual(info.Efforts, allEfforts) {
		t.Fatalf("info.Efforts = %#v, want %#v", info.Efforts, allEfforts)
	}
	b, _ := json.Marshal(info)
	var wire struct {
		Efforts []string `json:"efforts"`
	}
	_ = json.Unmarshal(b, &wire)
	if !reflect.DeepEqual(wire.Efforts, allEfforts) {
		t.Fatalf("cursor ModelInfo JSON efforts = %#v, want %#v", wire.Efforts, allEfforts)
	}
}

func TestParseAndFetchPiModels(t *testing.T) {
	raw := "provider   model              context  max-out  thinking  images\n" +
		"anthropic  claude-sonnet-4-5  200K     64K      yes       yes\n" +
		"deepseek   deepseek-chat      128K     8K       no        no\n"
	models := parsePiModels(raw)
	if len(models) != 2 {
		t.Fatalf("got %d models: %+v", len(models), models)
	}
	if models[0].ID != "anthropic/claude-sonnet-4-5" || models[0].Label != "claude-sonnet-4-5" || models[0].Note != "anthropic · 200K" {
		t.Fatalf("models[0] = %+v", models[0])
	}
	if !reflect.DeepEqual(models[0].Efforts, piEfforts) {
		t.Fatalf("models[0].Efforts = %#v, want %#v", models[0].Efforts, piEfforts)
	}
	if models[1].ID != "deepseek/deepseek-chat" || models[1].Efforts == nil || len(models[1].Efforts) != 0 {
		t.Fatalf("non-thinking model should have explicit empty efforts: %+v", models[1])
	}

	dir := t.TempDir()
	piDir := filepath.Join(dir, ".pi", "agent")
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(piDir, "settings.json"), []byte(`{"defaultProvider":"anthropic","defaultModel":"claude-sonnet-4-5","defaultThinkingLevel":"high"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", piDir)

	fakeBin := filepath.Join(dir, "pi")
	script := "#!/bin/sh\nif [ \"$1\" != \"--list-models\" ] || [ \"$2\" != \"--offline\" ]; then exit 2; fi\n" +
		"printf 'provider   model              context  max-out  thinking  images\\n" +
		"anthropic  claude-sonnet-4-5  200K     64K      yes       yes\\n" +
		"deepseek   deepseek-chat      128K     8K       no        no\\n'\n"
	if err := writeExecFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	prev, hadPrev := binCache.Load("pi")
	binCache.Store("pi", fakeBin)
	defer func() {
		if hadPrev {
			binCache.Store("pi", prev)
		} else {
			binCache.Delete("pi")
		}
	}()

	s := &Server{home: dir}
	info := &ModelInfo{Kind: "pi", Efforts: allEfforts}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.piModels(ctx, info)
	if info.Default != "anthropic/claude-sonnet-4-5" || info.DefaultEffort != "high" || len(info.Models) != 2 {
		t.Fatalf("piModels = %+v", info)
	}
	b, _ := json.Marshal(info.Models[1])
	if !strings.Contains(string(b), `"efforts":[]`) {
		t.Fatalf("non-thinking pi model JSON = %s, want efforts:[]", string(b))
	}

	// Regression: pi >=0.73 prints --list-models to stderr, and gateway providers
	// (e.g. OpenRouter / local proxies) use slashed model IDs such as
	// defaultProvider="gateway", defaultModel="openai/gpt-5".
	if err := os.WriteFile(filepath.Join(piDir, "settings.json"), []byte(`{"defaultProvider":"gateway","defaultModel":"openai/gpt-5"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stderrScript := "#!/bin/sh\nif [ \"$1\" != \"--list-models\" ] || [ \"$2\" != \"--offline\" ]; then exit 2; fi\n" +
		"printf 'warning: cache stale using local yes no\\n" +
		"provider  model                   context  max-out  thinking  images\\n" +
		"gateway   openai/gpt-5            200K     64K      yes       yes\\n" +
		"gateway   deepseek/deepseek-chat  128K     8K       no        no\\n' >&2\n"
	if err := writeExecFile(fakeBin, []byte(stderrScript), 0o755); err != nil {
		t.Fatal(err)
	}
	info2 := &ModelInfo{Kind: "pi", Efforts: allEfforts}
	s.piModels(ctx, info2)
	if info2.Default != "gateway/openai/gpt-5" {
		t.Fatalf("piModels default with slashed gateway model = %q, want gateway/openai/gpt-5", info2.Default)
	}
	if len(info2.Models) != 2 || info2.Models[0].ID != "gateway/openai/gpt-5" || info2.Models[1].ID != "gateway/deepseek/deepseek-chat" {
		t.Fatalf("piModels from stderr = %+v", info2.Models)
	}
	if !reflect.DeepEqual(info2.Efforts, piEfforts) {
		t.Fatalf("piModels matched default efforts = %#v, want %#v", info2.Efforts, piEfforts)
	}

	// Regression: thinking=no default model should expose explicit empty efforts.
	if err := os.WriteFile(filepath.Join(piDir, "settings.json"), []byte(`{"defaultProvider":"gateway","defaultModel":"deepseek/deepseek-chat"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	infoNoThink := &ModelInfo{Kind: "pi", Efforts: allEfforts}
	s.piModels(ctx, infoNoThink)
	if infoNoThink.Default != "gateway/deepseek/deepseek-chat" {
		t.Fatalf("piModels thinking=no default = %q, want gateway/deepseek/deepseek-chat", infoNoThink.Default)
	}
	if infoNoThink.Efforts == nil || len(infoNoThink.Efforts) != 0 {
		t.Fatalf("piModels thinking=no efforts = %#v, want explicit empty slice", infoNoThink.Efforts)
	}

	// Regression: stderr warning lines must not pollute a valid stdout model table,
	// including 6-column warnings whose trailing columns are not booleans.
	mixedScript := "#!/bin/sh\nif [ \"$1\" != \"--list-models\" ] || [ \"$2\" != \"--offline\" ]; then exit 2; fi\n" +
		"printf 'warn fake-model 128K 8K maybe unknown\\n" +
		"notice loading cache file yes no\\n" +
		"warning: deprecated offline flag enabled true\\n' >&2\n" +
		"printf 'provider   model              context  max-out  thinking  images\\n" +
		"anthropic  claude-sonnet-4-5  200K     64K      yes       yes\\n'\n"
	if err := writeExecFile(fakeBin, []byte(mixedScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(piDir, "settings.json"), []byte(`{"defaultProvider":"anthropic","defaultModel":"claude-sonnet-4-5"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	infoMixed := &ModelInfo{Kind: "pi", Efforts: allEfforts}
	s.piModels(ctx, infoMixed)
	if len(infoMixed.Models) != 1 || infoMixed.Models[0].ID != "anthropic/claude-sonnet-4-5" {
		t.Fatalf("piModels mixed stdout/stderr = %+v, want only anthropic/claude-sonnet-4-5", infoMixed.Models)
	}

	// Regression: self-prefixed provider model IDs (e.g. nvidia/nvidia/...).
	if err := os.WriteFile(filepath.Join(piDir, "settings.json"), []byte(`{"defaultProvider":"nvidia","defaultModel":"nvidia/llama-3.1-nemotron-70b-instruct"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	nvidiaScript := "#!/bin/sh\nif [ \"$1\" != \"--list-models\" ] || [ \"$2\" != \"--offline\" ]; then exit 2; fi\n" +
		"printf 'provider  model                                   context  max-out  thinking  images\\n" +
		"nvidia    nvidia/llama-3.1-nemotron-70b-instruct  128K     8K       no        no\\n'\n"
	if err := writeExecFile(fakeBin, []byte(nvidiaScript), 0o755); err != nil {
		t.Fatal(err)
	}
	infoNvidia := &ModelInfo{Kind: "pi", Efforts: allEfforts}
	s.piModels(ctx, infoNvidia)
	if infoNvidia.Default != "nvidia/nvidia/llama-3.1-nemotron-70b-instruct" {
		t.Fatalf("piModels self-prefixed default = %q, want nvidia/nvidia/llama-3.1-nemotron-70b-instruct", infoNvidia.Default)
	}
	if infoNvidia.Efforts == nil || len(infoNvidia.Efforts) != 0 {
		t.Fatalf("piModels self-prefixed thinking=no efforts = %#v, want explicit empty slice", infoNvidia.Efforts)
	}
	if infoNvidia.ContextWindow != 128000 {
		t.Fatalf("piModels self-prefixed ContextWindow = %d, want 128000", infoNvidia.ContextWindow)
	}
}

func TestParseAndFetchOmpModels(t *testing.T) {
	rawJSON := `{
		"models": [
			{"provider":"deepseek","id":"deepseek-flash","selector":"deepseek/deepseek-flash","name":"DeepSeek Flash","reasoning":false,"thinking":null},
			{"provider":"openai","id":"gpt-5.4","selector":"openai/gpt-5.4","name":"GPT-5.4","reasoning":true,"thinking":["medium","high","xhigh"]}
		]
	}`
	models := parseOmpModels([]byte(rawJSON))
	if len(models) != 2 {
		t.Fatalf("got %d models: %+v", len(models), models)
	}
	if models[0].ID != "deepseek/deepseek-flash" || models[0].Efforts == nil || len(models[0].Efforts) != 0 {
		t.Fatalf("non-reasoning omp model = %+v", models[0])
	}
	wantEff := []string{"off", "medium", "high", "xhigh", "auto"}
	if models[1].ID != "openai/gpt-5.4" || models[1].Label != "GPT-5.4" || !reflect.DeepEqual(models[1].Efforts, wantEff) {
		t.Fatalf("reasoning omp model = %+v, want efforts %#v", models[1], wantEff)
	}

	defM, defE := parseOmpConfig("theme:\n  dark: titanium\nmodelRoles:\n  default: openai/gpt-5.4:medium\n  smol: deepseek/deepseek-flash\ndefaultThinkingLevel: auto\n")
	if defM != "openai/gpt-5.4" || defE != "medium" {
		t.Fatalf("parseOmpConfig = %q / %q, want openai/gpt-5.4 / medium", defM, defE)
	}
	defM2, defE2 := parseOmpConfig("modelRoles:\n  default: openai/gpt-5.4\ndefaultThinkingLevel: auto\n")
	if defM2 != "openai/gpt-5.4" || defE2 != "auto" {
		t.Fatalf("parseOmpConfig fallback = %q / %q, want openai/gpt-5.4 / auto", defM2, defE2)
	}

	dir := t.TempDir()
	ompDir := filepath.Join(dir, ".omp", "agent")
	if err := os.MkdirAll(ompDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ompDir, "config.yml"), []byte("modelRoles:\n  default: openai/gpt-5.4:high\ndefaultThinkingLevel: auto\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PI_CODING_AGENT_DIR", "")

	fakeBin := filepath.Join(dir, "omp")
	script := "#!/bin/sh\nif [ \"$1\" != \"models\" ] || [ \"$2\" != \"--json\" ]; then exit 2; fi\ncat <<'EOF'\n" + rawJSON + "\nEOF\n"
	if err := writeExecFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	prev, hadPrev := binCache.Load("omp")
	binCache.Store("omp", fakeBin)
	defer func() {
		if hadPrev {
			binCache.Store("omp", prev)
		} else {
			binCache.Delete("omp")
		}
	}()

	s := &Server{home: dir}
	info := &ModelInfo{Kind: "omp", Efforts: allEfforts}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.ompModels(ctx, info)
	if info.Default != "openai/gpt-5.4" || info.DefaultEffort != "high" || len(info.Models) != 2 {
		t.Fatalf("ompModels = %+v", info)
	}
	if !reflect.DeepEqual(info.Efforts, wantEff) {
		t.Fatalf("info.Efforts = %#v, want %#v", info.Efforts, wantEff)
	}
	b, _ := json.Marshal(info.Models[0])
	if !strings.Contains(string(b), `"efforts":[]`) {
		t.Fatalf("non-reasoning omp model JSON = %s, want efforts:[]", string(b))
	}
}

func TestParseAgyModelsFormats(t *testing.T) {
	t.Parallel()
	raw := strings.Join([]string{
		"\r⠋ Fetching available models...\r\x1b[32mgemini-4-neon-high\x1b[0m\tGemini 4 Neon (High)",
		"gemini-4-carbon-high             Gemini 4 Carbon (High)",
		"claude-opus-5-5-medium\t\tClaude Opus 5.5 (Medium)",
		"claude-opus-5-5-medium\tDuplicate Should Be Ignored",
		"⠋ Fetching available models...",
		"MODEL   DESCRIPTION",
		"Error:   failed to reach upstream",
		"",
	}, "\n")
	got := parseAgyModels(raw)
	want := []ModelOpt{
		{ID: "gemini-4-neon-high", Label: "Gemini 4 Neon (High)"},
		{ID: "gemini-4-carbon-high", Label: "Gemini 4 Carbon (High)"},
		{ID: "claude-opus-5-5-medium", Label: "Claude Opus 5.5 (Medium)"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseAgyModels = %#v, want %#v", got, want)
	}
}

func TestFetchAgyModelsWaitDelayKeepsValidOutput(t *testing.T) {
	dir := t.TempDir()
	fakeBin := filepath.Join(dir, "agy")
	// Print models, fork a child that briefly holds stdout open beyond WaitDelay
	// (500ms), and exit 0 immediately so exec.ErrWaitDelay triggers on clean exit.
	script := "#!/bin/sh\nprintf 'gemini-4-neon-high\\tGemini 4 Neon (High)\\nclaude-opus-5-5-medium\\tClaude Opus 5.5 (Medium)\\n'\n(sleep 1) &\nexit 0\n"
	if err := writeExecFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	models, err := fetchAgyModels(ctx, fakeBin)
	if err != nil {
		t.Fatalf("fetchAgyModels unexpected error on WaitDelay with valid stdout: %v", err)
	}
	if time.Since(start) < 400*time.Millisecond {
		t.Fatalf("expected WaitDelay path (>=400ms), finished in %v", time.Since(start))
	}
	if len(models) != 2 || models[0].ID != "gemini-4-neon-high" || models[1].ID != "claude-opus-5-5-medium" {
		t.Fatalf("fetchAgyModels = %#v", models)
	}
}

func TestFetchAgyModelsCredentialPrecheckAndHeadlessEnv(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("AGY_ADC_AUTH", "")
	t.Setenv("DISPLAY", ":0")
	t.Setenv("BROWSER", "/usr/bin/open")
	t.Setenv("SSH_CONNECTION", "")

	home := t.TempDir()
	marker := filepath.Join(home, "spawned")
	envDump := filepath.Join(home, "env")
	fakeBin := filepath.Join(home, "agy")
	script := "#!/bin/sh\n" +
		"touch \"" + marker + "\"\n" +
		"printf 'NO_OPEN_BROWSER=%s\\nBROWSER=%s\\nSSH_CONNECTION=%s\\nDISPLAY=%s\\n' \"$NO_OPEN_BROWSER\" \"$BROWSER\" \"$SSH_CONNECTION\" \"$DISPLAY\" > \"" + envDump + "\"\n" +
		"printf 'gemini-4-neon-high\\tGemini 4 Neon (High)\\n'\n"
	if err := writeExecFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	prevBin, hadBin := binCache.Load("agy")
	binCache.Store("agy", fakeBin)
	t.Cleanup(func() {
		if hadBin {
			binCache.Store("agy", prevBin)
		} else {
			binCache.Delete("agy")
		}
	})

	// 1. Missing credentials -> Server.agyModels & fetchAgyModelsForHome must not spawn agy.
	s := &Server{home: home}
	info := &ModelInfo{Kind: "agy"}
	s.agyModels(context.Background(), info)
	if len(info.Models) != 0 {
		t.Fatalf("expected empty models without creds, got %+v", info.Models)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("agyModels spawned agy binary despite missing local credentials")
	}

	// 2. Present token file -> spawns agy with headless env injected.
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyDir, "antigravity-oauth-token"), []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.agyModels(context.Background(), info)
	if len(info.Models) != 1 || info.Models[0].ID != "gemini-4-neon-high" {
		t.Fatalf("expected probed model with creds, got %+v", info.Models)
	}
	rawEnv, err := os.ReadFile(envDump)
	if err != nil {
		t.Fatalf("read env dump: %v", err)
	}
	gotEnv := string(rawEnv)
	for _, want := range []string{"NO_OPEN_BROWSER=1\n", "BROWSER=false\n", "SSH_CONNECTION=127.0.0.1 1 127.0.0.1 22\n", "DISPLAY=\n"} {
		if !strings.Contains(gotEnv, want) {
			t.Fatalf("fetchAgyModels missing headless env %q; got:\n%s", want, gotEnv)
		}
	}

	// 3. Interactive auth prompt on stderr cancels promptly without waiting full timeout.
	authHangBin := filepath.Join(home, "agy-auth-hang")
	hangScript := "#!/bin/sh\necho 'Authentication required. Please visit the URL to log in:' >&2\nsleep 5\n"
	if err := writeExecFile(authHangBin, []byte(hangScript), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	start := time.Now()
	_, err = fetchAgyModels(ctx, authHangBin)
	if err == nil {
		t.Fatal("expected error when agy models prints auth prompt")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("fetchAgyModels did not fast-cancel on auth prompt, took %v", time.Since(start))
	}
}

func TestListModelsCacheResilienceAndSingleflight(t *testing.T) {
	home := t.TempDir()
	agyCfgDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyCfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyCfgDir, "settings.json"), []byte(`{"model":"Gemini 4 Carbon (High)"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyCfgDir, "antigravity-oauth-token"), []byte("dummy-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	modeFile := filepath.Join(home, "mode")
	countFile := filepath.Join(home, "count")
	fakeBin := filepath.Join(home, "agy")
	script := "#!/bin/sh\n" +
		"n=0\n" +
		"if [ -f \"" + countFile + "\" ]; then n=$(cat \"" + countFile + "\"); fi\n" +
		"n=$((n + 1))\n" +
		"printf '%s' \"$n\" > \"" + countFile + "\"\n" +
		"mode=$(cat \"" + modeFile + "\")\n" +
		"case \"$mode\" in\n" +
		"  fail) echo 'upstream unavailable' >&2; exit 1 ;;\n" +
		"  slow) sleep 0.25; printf 'gemini-4-carbon-high\\tGemini 4 Carbon (High)\\nclaude-opus-5-5-medium\\tClaude Opus 5.5 (Medium)\\n' ;;\n" +
		"  ok)   printf 'gemini-4-carbon-high\\tGemini 4 Carbon (High)\\nclaude-opus-5-5-medium\\tClaude Opus 5.5 (Medium)\\n' ;;\n" +
		"esac\n"
	if err := writeExecFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	prevBin, hadBin := binCache.Load("agy")
	binCache.Store("agy", fakeBin)
	resetCache := func() {
		modelCache.Lock()
		delete(modelCache.m, "agy")
		delete(modelCache.inflight, "agy")
		modelCache.Unlock()
	}
	resetCache()
	t.Cleanup(func() {
		resetCache()
		if hadBin {
			binCache.Store("agy", prevBin)
		} else {
			binCache.Delete("agy")
		}
	})

	s := &Server{home: home}
	call := func(ctx context.Context, path string) (*httptest.ResponseRecorder, ModelInfo) {
		req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		s.listModels(rec, req)
		var out ModelInfo
		if rec.Body.Len() > 0 {
			_ = json.Unmarshal(rec.Body.Bytes(), &out)
		}
		return rec, out
	}
	readCount := func() int {
		b, err := os.ReadFile(countFile)
		if err != nil {
			return 0
		}
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		return n
	}

	// 1) Initial probe failure must NOT poison modelCache; immediate retry recovers without refresh=1.
	if err := os.WriteFile(modeFile, []byte("fail"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec1, out1 := call(context.Background(), "/api/models?kind=agy")
	if rec1.Code != 200 || len(out1.Models) != 0 {
		t.Fatalf("failed probe = %d %+v, want 200 empty", rec1.Code, out1)
	}
	if err := os.WriteFile(modeFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec2, out2 := call(context.Background(), "/api/models?kind=antigravity")
	if rec2.Code != 200 || len(out2.Models) != 2 || out2.Default != "gemini-4-carbon-high" {
		t.Fatalf("recovery probe = %d %+v, want 2 models + default", rec2.Code, out2)
	}
	if got := readCount(); got != 2 {
		t.Fatalf("probe count after fail+recover = %d, want 2", got)
	}

	// 2) After cache expiry, a transient failure must preserve the last known-good catalog.
	modelCache.Lock()
	mk := modelCache.m["agy"]
	mk.at = time.Now().Add(-20 * time.Minute)
	modelCache.m["agy"] = mk
	modelCache.Unlock()

	if err := os.WriteFile(modeFile, []byte("fail"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec3, out3 := call(context.Background(), "/api/models?kind=agy")
	if rec3.Code != 200 || len(out3.Models) != 2 || out3.Default != "gemini-4-carbon-high" {
		t.Fatalf("stale fallback on transient error = %d %+v, want preserved 2 models", rec3.Code, out3)
	}

	// 3) Client disconnect mid-probe must NOT abort the detached singleflight probe,
	// concurrent callers share a single CLI invocation, and the warmed cache serves follow-ups.
	resetCache()
	if err := os.WriteFile(countFile, []byte("0"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modeFile, []byte("slow"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctxCancel, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		call(ctxCancel, "/api/models?kind=agy")
	}()
	var recJoin *httptest.ResponseRecorder
	var outJoin ModelInfo
	go func() {
		defer wg.Done()
		time.Sleep(15 * time.Millisecond)
		recJoin, outJoin = call(context.Background(), "/api/models?kind=antigravity")
	}()
	wg.Wait()

	if recJoin == nil || recJoin.Code != 200 || len(outJoin.Models) != 2 {
		t.Fatalf("concurrent join after peer cancel = %v %+v, want 2 models", recJoin, outJoin)
	}
	recCached, outCached := call(context.Background(), "/api/models?kind=agy")
	if recCached.Code != 200 || len(outCached.Models) != 2 {
		t.Fatalf("post-singleflight cached call = %d %+v, want 2 models", recCached.Code, outCached)
	}
	if got := readCount(); got != 1 {
		t.Fatalf("singleflight probe invocations = %d, want 1", got)
	}
}

func TestWebModelCatalogRetryAndPopoverRecovery(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}
function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _innerHTML = "";
  const el = {
    id, tagName, value: "", textContent: "",
    get innerHTML() { return _innerHTML; },
    set innerHTML(v) { _innerHTML = String(v); },
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", href: "",
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 400, clientHeight: 400, scrollWidth: 390, clientWidth: 390,
    offsetWidth: 390, offsetHeight: 40, offsetLeft: 0, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest() { return null; }, contains(node) { return node === el; },
    append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
    focus() {}, blur() {}, click() {}, scrollIntoView() {}, showModal() {}, close() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 390, width: 390, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const el = makeEl(sel);
    el.parentElement = makeEl(sel + ":parent");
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
getEl("#calico-menu").hidden = true;

function okJSON(data) {
  const raw = JSON.stringify(data);
  return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => raw, json: async () => data };
}
function makeDeferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

const fullAgyCatalog = {
  kind: "agy",
  default: "gemini-4-carbon-high",
  default_effort: "high",
  efforts: ["low", "medium", "high"],
  models: [
    { id: "gemini-4-neon-xhigh", label: "Gemini 4 Neon (XHigh)", efforts: [] },
    { id: "gemini-4-carbon-high", label: "Gemini 4 Carbon (High)", efforts: [] },
    { id: "claude-opus-5-5-medium", label: "Claude Opus 5.5 (Medium)", efforts: [] },
  ],
};

let modelsBehavior = () => Promise.reject(new Error("network down"));
const modelRequests = [];
let settingsPayload = { settings: { router_kind: "antigravity", router_model: "claude-opus-5-5-medium" } };

const storage = new Map();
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
  addEventListener() {}, removeEventListener() {},
};
doc.activeElement = doc.body;
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "iPhone", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 390, innerHeight: 844,
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  crypto: { randomUUID: () => "model-retry-uuid" },
  performance: { now: () => 1000 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async (url) => {
    const u = String(url);
    if (u.startsWith("/api/models?")) {
      modelRequests.push(u);
      return modelsBehavior(u);
    }
    if (u === "/api/super/settings") {
      return okJSON(settingsPayload);
    }
    return okJSON({ ok: true });
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setSup: (s) => { sup = normSup(s); }, setChpOpen: (v) => { chpOpen = !!v; }, modelsFor, ensureChpPopData, renderCalicoHeadPop, modelInfo, modelInfoResolved };\n})();",
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
const T = ctx.__test;

(async () => {
  // 1) Transient network failure must NOT poison modelInfo / modelInfoResolved,
  // and antigravity + agy must normalize onto the same cache key.
  const failInfo = await T.modelsFor("agy", "");
  assert.deepEqual(failInfo.models, [], "failed fetch degrades cleanly to empty models");
  assert.equal(T.modelInfo["agy@"], undefined, "failed fetch must clear modelInfo cache entry");
  assert.equal(T.modelInfoResolved["agy@"], undefined, "failed fetch must not poison modelInfoResolved");

  // 2) Server returning empty catalog must render retry affordance and recover on next open.
  T.setSup({ router: { kind: "agy", model: "claude-opus-5-5-medium", alive: true, status: "idle" } });
  T.setChpOpen(true);
  modelsBehavior = async () => okJSON({ kind: "agy", models: [], efforts: [] });
  await T.ensureChpPopData("agy");
  T.renderCalicoHeadPop();
  const pop = getEl("#calico-head-pop");
  assert.ok(pop.innerHTML.includes("data-models-retry"), "empty catalog must surface inline retry control");
  assert.equal(T.modelInfo["agy@"], undefined, "empty server catalog must not be pinned in modelInfo");

  // 3) Slow fetch shows loading hint (without noisy aria-live) and then populates full catalog.
  const slowDef = makeDeferred();
  modelsBehavior = async () => okJSON(await slowDef.promise);
  const loadP = T.ensureChpPopData("antigravity");
  assert.ok(pop.innerHTML.includes('aria-busy="true"') && pop.innerHTML.includes("正在读取可选模型…"), "loading state must show calm busy hint");
  assert.ok(!pop.innerHTML.includes('aria-live="polite"'), "interstitial loading state must not spam aria-live");
  slowDef.resolve(fullAgyCatalog);
  await loadP;
  T.renderCalicoHeadPop();

  assert.ok(pop.innerHTML.includes("Gemini 4 Neon (XHigh)"), "recovered popover must render full Antigravity catalog");
  assert.ok(pop.innerHTML.includes("Claude Opus 5.5 (Medium)"), "current model must upgrade from raw id to catalog label");
  assert.ok(pop.innerHTML.includes("现在是 Gemini 4 Carbon (High) · 默认"), "default row must reflect resolved default model");
  assert.ok(!pop.innerHTML.includes("data-models-retry"), "retry affordance clears once catalog loads");
  assert.ok(T.modelInfoResolved["agy@"] && T.modelInfoResolved["agy@"].models.length === 3, "non-empty catalog is cached under normalized agy@ key");

  // 4) Explicit refresh passes refresh=1 and falls back to cached non-empty catalog on error.
  const beforeReqs = modelRequests.length;
  modelsBehavior = () => Promise.reject(new Error("transient blip"));
  const kept = await T.modelsFor("antigravity", "", { refresh: true });
  assert.ok(modelRequests[beforeReqs].includes("kind=agy") && modelRequests[beforeReqs].includes("refresh=1"), "refresh must send normalized kind=agy&refresh=1");
  assert.equal(kept.models.length, 3, "failed refresh must preserve previously resolved non-empty catalog");

  console.log("web model catalog retry & popover recovery ok");
})();
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("web model catalog retry test failed: %v\n%s", err, string(out))
	}
}

func TestWebEffortsForDefaultModelFallback(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}

function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let _innerHTML = "";
  const el = {
    id, tagName, value: "", textContent: "",
    get innerHTML() { return _innerHTML; },
    set innerHTML(v) { _innerHTML = String(v); },
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "", href: "",
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 400, clientHeight: 400, scrollWidth: 390, clientWidth: 390,
    offsetWidth: 390, offsetHeight: 40, offsetLeft: 0, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    closest(sel) { return el._closest?.[sel] || null; },
    contains(node) { return node === el; },
    append() {}, appendChild(c) { el.children.push(c); return c; }, remove() {}, after() {},
    focus() {}, blur() {}, click() {}, scrollIntoView() {}, showModal() {}, close() {},
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 390, width: 390, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

function optionValues(html) {
  const vals = [];
  const re = /<option\b[^>]*value="([^"]*)"/g;
  let m;
  while ((m = re.exec(html)) !== null) vals.push(m[1]);
  return vals;
}

function okJSON(data) {
  const raw = JSON.stringify(data);
  return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => raw, json: async () => data };
}

const mockAgentCatalog = {
  kind: "mock-agent",
  default: "mock-model-a",
  default_effort: "medium",
  efforts: ["low", "medium", "high", "xhigh", "max"],
  models: [
    { id: "mock-model-a", label: "Mock Model A", efforts: ["low", "medium", "high"] },
    { id: "mock-model-b", label: "Mock Model B", efforts: ["low", "high"] },
    { id: "mock-model-c", label: "Mock Model C", efforts: [] },
    { id: "mock-model-null", label: "Mock Model Inherit", efforts: null },
  ],
};

const mockFallbackCatalog = {
  kind: "mock-fallback-agent",
  default: "",
  default_effort: "high",
  efforts: ["low", "medium", "high", "xhigh"],
  models: [
    { id: "mock-m1", label: "Mock M1", efforts: ["low", "high"] },
  ],
};

const mockDefaultNoEffortsCatalog = {
  kind: "mock-noeff-agent",
  default: "mock-model-unset",
  efforts: ["low", "medium", "high", "max"],
  models: [
    { id: "mock-model-unset", label: "Mock Model Unset" },
    { id: "mock-model-empty", label: "Mock Model Empty", efforts: [] },
  ],
};

async function runSuite(label, appSrc, panelsSrc) {
  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const el = makeEl(sel);
      el.parentElement = makeEl(sel + ":parent");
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
  getEl("#calico-menu").hidden = true;

  const routerEnginePosts = [];
  const catalogs = {
    "mock-agent": mockAgentCatalog,
    "mock-fallback-agent": mockFallbackCatalog,
    "mock-noeff-agent": mockDefaultNoEffortsCatalog,
  };

  const storage = new Map();
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    activeElement: null,
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => {
      if (sel === "dialog[open]") return null;
      return getEl(sel);
    },
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };
  doc.activeElement = doc.body;
  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1280, innerHeight: 800,
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "effort-default-uuid" },
    performance: { now: () => 1000 },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: async (url, init = {}) => {
      const u = String(url);
      if (u.startsWith("/api/models?")) {
        const q = new URLSearchParams(u.split("?")[1] || "");
        const kind = q.get("kind") || "";
        return okJSON(catalogs[kind] || { kind, models: [], efforts: [] });
      }
      if (u === "/api/super/router/engine") {
        routerEnginePosts.push(init.body ? JSON.parse(init.body) : null);
        return okJSON({ ok: true });
      }
      if (u === "/api/super/onboarding") return okJSON({ clis: [], engines: [], current: "mock-agent" });
      if (u === "/api/super") return okJSON({ router: { kind: "mock-agent", alive: true, status: "idle" }, entries: [], pending: [], pinned: [], workers: [] });
      return okJSON({ ok: true });
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  const marker = "  boot();\n})();";
  const instrumented = appSrc.replace(
    marker,
    "  askUser = (q) => globalThis.asking(q); globalThis.__test = { effortsFor, formatRunModelDisplay, launchModelOptions, launchEffortOptions, renderModelChips, onbLaunchEngine, onbLaunchSettled, mountAppPanelsIfRegistered, setTargetDefault: (d) => { targetDefault = d; target = null; } };\n})();",
  );
  vm.runInNewContext(instrumented, ctx, { filename: label });
  vm.runInNewContext(panelsSrc.replace("  return __panelsExport;\n};", "  Object.assign(globalThis.__test, { fillModels });\n  return __panelsExport;\n};"), ctx, { filename: label.replace(/app\.js$/, "app-panels.js") });
  ctx.__test.mountAppPanelsIfRegistered();
  const T = ctx.__test;

  // ── 1) Direct unit tests for effortsFor ──
  const eff = (...args) => Array.from(T.effortsFor(...args));
  // 1a) Empty model + info.default matching a model with non-empty model-level efforts
  assert.deepEqual(eff(mockAgentCatalog, "mock-agent", ""), ["low", "medium", "high"], label + ": empty model uses default model efforts instead of top-level fallback");
  assert.deepEqual(eff(mockAgentCatalog, "mock-agent", "   "), ["low", "medium", "high"], label + ": whitespace model uses default model efforts");
  assert.deepEqual(eff(mockAgentCatalog, "mock-agent", null), ["low", "medium", "high"], label + ": null model uses default model efforts");
  assert.deepEqual(eff(mockAgentCatalog, "mock-agent", undefined), ["low", "medium", "high"], label + ": undefined model uses default model efforts");

  // 1b) Explicit models behave consistently
  assert.deepEqual(eff(mockAgentCatalog, "mock-agent", "mock-model-a"), ["low", "medium", "high"], label + ": explicit default model matches empty model");
  assert.deepEqual(eff(mockAgentCatalog, "mock-agent", "mock-model-b"), ["low", "high"], label + ": explicit non-default model uses its own efforts");
  assert.deepEqual(eff(mockAgentCatalog, "mock-agent", "mock-model-c"), [], label + ": explicit model with empty efforts array disables effort");
  assert.deepEqual(eff(mockAgentCatalog, "mock-agent", "mock-model-null"), ["low", "medium", "high", "xhigh", "max"], label + ": explicit model with null efforts inherits top-level efforts");
  assert.deepEqual(eff(mockAgentCatalog, "mock-agent", "unknown-model"), ["low", "medium", "high", "xhigh", "max"], label + ": unknown explicit model falls back to top-level efforts");

  // 1c) Fallback to top-level info.efforts when info.default is absent, unmatched, unset, or empty []
  assert.deepEqual(eff(mockFallbackCatalog, "mock-fallback-agent", ""), ["low", "medium", "high", "xhigh"], label + ": empty model without info.default falls back to info.efforts");
  assert.deepEqual(eff({ kind: "mock-agent", default: "missing-default", efforts: ["low", "high"], models: [{ id: "mock-model-a", efforts: ["medium"] }] }, "mock-agent", ""), ["low", "high"], label + ": unmatched info.default falls back to info.efforts");
  assert.deepEqual(eff(mockDefaultNoEffortsCatalog, "mock-noeff-agent", ""), ["low", "medium", "high", "max"], label + ": default model without efforts field falls back to info.efforts");
  assert.deepEqual(eff({ ...mockDefaultNoEffortsCatalog, default: "mock-model-empty" }, "mock-noeff-agent", ""), ["low", "medium", "high", "max"], label + ": default model with empty efforts array falls back to info.efforts");

  // 1d) Built-in engine special rules preserved (agy base-family default vs concrete suffix, cursor, pi/omp suffix, null info)
  const mockAgyCatalog = {
    kind: "agy",
    default: "mock-family-high",
    default_effort: "high",
    efforts: ["low", "medium", "high"],
    models: [
      { id: "mock-family-high", label: "Mock Family (High)", efforts: [] },
      { id: "mock-family-low", label: "Mock Family (Low)", efforts: [] },
    ],
  };
  assert.deepEqual(eff(mockAgyCatalog, "agy", ""), ["low", "medium", "high"], label + ": agy empty model preserves top-level base-family efforts when default entry has []");
  assert.deepEqual(eff(mockAgyCatalog, "agy", "mock-family-high"), [], label + ": agy explicit suffixed model still rejects effort");
  assert.deepEqual(eff(mockAgentCatalog, "cursor", ""), ["low", "medium", "high"], label + ": cursor unparameterized inherits catalog efforts");
  assert.deepEqual(eff(mockAgentCatalog, "cursor-agent", "claude-opus-4-8[context=1m,effort=high,fast=false]"), [], label + ": cursor baked-effort model returns []");
  assert.deepEqual(eff({ kind: "pi", default: "mock-pi/reasoner", efforts: ["off", "low", "high"], models: [{ id: "mock-pi/reasoner", efforts: ["off", "low", "high"] }] }, "pi", "mock-pi/reasoner:high"), [], label + ": pi explicit thinking suffix still returns []");
  assert.deepEqual(eff({ kind: "mock-agent", default: "mock-model-a", efforts: ["low", "high"] }, "mock-agent", ""), ["low", "high"], label + ": missing models array falls back to top-level info.efforts");
  assert.deepEqual(eff(null, "mock-agent", ""), [], label + ": null info safely returns []");

  // ── 2) New-session launch choices (launchModelOptions / launchEffortOptions, 07g) ──
  assert.deepEqual(optionValues(T.launchModelOptions(mockAgentCatalog)), ["", "mock-model-a", "mock-model-b", "mock-model-c", "mock-model-null"], label + ": launch models: the agent's default, then its catalog");
  const launchEff = (model) => T.launchEffortOptions(mockAgentCatalog, "mock-agent", model);
  assert.deepEqual(optionValues(launchEff("").html), ["", "low", "medium", "high"], label + ": launch default model excludes unsupported xhigh/max");
  assert.ok(!launchEff("").effs.includes("xhigh"), label + ": an unsupported effort is not one to keep");
  assert.deepEqual(optionValues(launchEff("mock-model-a").html), ["", "low", "medium", "high"], label + ": launch explicit default model matches default-option efforts");
  assert.ok(launchEff("mock-model-a").effs.includes("high"), label + ": a valid effort stays");
  assert.deepEqual(optionValues(launchEff("mock-model-b").html), ["", "low", "high"], label + ": launch alternate model narrows efforts");
  assert.ok(!launchEff("mock-model-b").effs.includes("medium"), label + ": effort unsupported by the alternate model goes");
  assert.deepEqual(launchEff("mock-model-c").effs, [], label + ": a model without efforts offers none (the chip hides)");

  // ── 3) Settings page router & worker (fillModels) ──
  for (const who of ["router", "worker"]) {
    const kindSel = makeEl(who + "_kind", "SELECT");
    kindSel.value = "mock-agent";
    const modelSel = makeEl(who + "_model", "SELECT");
    modelSel.value = "";
    modelSel.dataset.value = "";
    const effSel = makeEl(who + "_effort", "SELECT");
    const effLabel = makeEl(who + "_effort_label", "LABEL");
    effSel._closest = { label: effLabel };
    effSel.value = "xhigh";
    effSel.dataset.value = "xhigh";
    let flushCount = 0;
    const form = {
      [who + "_kind"]: kindSel,
      [who + "_model"]: modelSel,
      [who + "_effort"]: effSel,
      _autoSave: { flush() { flushCount++; } },
    };

    await T.fillModels(form, who);
    assert.equal(modelSel.value, "", label + ": settings " + who + " starts on default model");
    assert.deepEqual(optionValues(effSel.innerHTML), ["", "low", "medium", "high"], label + ": settings " + who + " default model shows only default model efforts");
    assert.equal(effSel.value, "", label + ": settings " + who + " drops unsupported saved xhigh on default model");
    assert.equal(effLabel.hidden, false, label + ": settings " + who + " keeps effort field visible");

    // Select concrete default model -> identical options
    modelSel.value = "mock-model-a";
    effSel.value = "medium";
    modelSel.onchange();
    assert.deepEqual(optionValues(effSel.innerHTML), ["", "low", "medium", "high"], label + ": settings " + who + " concrete default model matches empty model");
    assert.equal(effSel.value, "medium", label + ": settings " + who + " retains supported medium");

    // Select alternate model -> narrows to low/high and resets medium
    modelSel.value = "mock-model-b";
    modelSel.onchange();
    assert.deepEqual(optionValues(effSel.innerHTML), ["", "low", "high"], label + ": settings " + who + " concrete alternate model uses model efforts");
    assert.equal(effSel.value, "", label + ": settings " + who + " clears unsupported medium on alternate model");

    // Switch back to default ("") -> matches mock-model-a again
    modelSel.value = "";
    effSel.value = "high";
    modelSel.onchange();
    assert.deepEqual(optionValues(effSel.innerHTML), ["", "low", "medium", "high"], label + ": settings " + who + " returning to default matches default model");
    assert.equal(effSel.value, "high", label + ": settings " + who + " preserves supported high");
    assert.equal(flushCount, 3, label + ": settings " + who + " auto-save flushed cleanly on model changes");

    // Fallback catalog with no info.default -> falls back to top-level info.efforts
    kindSel.value = "mock-fallback-agent";
    modelSel.value = "";
    modelSel.dataset.value = "";
    effSel.value = "xhigh";
    effSel.dataset.value = "xhigh";
    await T.fillModels(form, who);
    assert.deepEqual(optionValues(effSel.innerHTML), ["", "low", "medium", "high", "xhigh"], label + ": settings " + who + " without info.default falls back to top-level efforts");
    assert.equal(effSel.value, "xhigh", label + ": settings " + who + " keeps xhigh when top-level efforts allow it");

    // 其他…: a model by its name. The choice before stays while it is asked for (the autosave may read the form then),
    // and when it is not given; a form drawn anew meanwhile takes the name, one for another agent by then does not.
    Object.assign(form, { isConnected: true, id: who + "-form" });
    modelSel.value = "mock-model-a";
    modelSel.onchange();
    const other = async (name, meanwhile) => {
      flushCount = 0;
      modelSel.value = "__custom";
      ctx.asking = async () => { assert.equal(modelSel.value, "mock-model-a", label + ": the choice before stays"); meanwhile?.(); return name; };
      await modelSel.onchange();
      return [modelSel.value, flushCount];
    };
    assert.deepEqual(await other(false), ["mock-model-a", 0], label + ": settings " + who + " no name, nothing saved");
    // Its own list still on its way (nothing bound to its picker yet).
    const anew = getEl("#" + form.id), anewSel = makeEl("anew_model", "SELECT"), anewEff = makeEl("anew_effort", "SELECT"), saved = [];
    anewEff._closest = { label: makeEl("anew_effort_label", "LABEL") };
    Object.assign(anew, { [who + "_kind"]: { value: "mock-agent" }, [who + "_model"]: anewSel, [who + "_effort"]: anewEff, _autoSave: { flush: () => saved.push(anewSel.value) } });
    assert.deepEqual([await other("mine", () => { form.isConnected = false; }), saved], [["mock-model-a", 0], []], label + ": another agent's form by then");
    anew[who + "_kind"].value = kindSel.value;
    assert.deepEqual([await other("mine"), saved], [["mock-model-a", 0], ["mine"]], label + ": the form on the page takes it");
    form.isConnected = true;
    assert.deepEqual(await other("mine"), ["mine", 1], label + ": settings " + who + " takes the name and saves once");
  }

  // ── 4) Dispatch chips (renderModelChips) & run display (formatRunModelDisplay) ──
  T.setTargetDefault({ machine: "", kind: "mock-agent", model: "", effort: "" });
  await T.renderModelChips();
  assert.deepEqual(optionValues(getEl("#t-effort").innerHTML), ["", "low", "medium", "high"], label + ": dispatch chips on default model match default model efforts");
  T.setTargetDefault({ machine: "", kind: "mock-agent", model: "mock-model-a", effort: "" });
  await T.renderModelChips();
  assert.deepEqual(optionValues(getEl("#t-effort").innerHTML), ["", "low", "medium", "high"], label + ": dispatch chips on explicit default model match empty model");
  T.setTargetDefault({ machine: "", kind: "mock-agent", model: "mock-model-b", effort: "" });
  await T.renderModelChips();
  assert.deepEqual(optionValues(getEl("#t-effort").innerHTML), ["", "low", "high"], label + ": dispatch chips on explicit alternate model narrow efforts");

  const runOk = T.formatRunModelDisplay(["", ""], "mock-agent", mockAgentCatalog);
  assert.equal(runOk.effort, "medium", label + ": formatRunModelDisplay applies valid default_effort");
  const runBad = T.formatRunModelDisplay(["", ""], "mock-agent", { ...mockAgentCatalog, default_effort: "xhigh" });
  assert.equal(runBad.effort, "", label + ": formatRunModelDisplay rejects default_effort outside default model efforts");

  // ── 5) Onboarding launch sends empty effort consistently for default & explicit models ──
  await T.onbLaunchEngine("claude", "");
  assert.equal(routerEnginePosts[0].model, "", label + ": onboarding default launch keeps empty model");
  assert.equal(routerEnginePosts[0].effort, "", label + ": onboarding default launch keeps empty effort");
  T.onbLaunchSettled();
  await T.onbLaunchEngine("claude", "mock-model-a");
  assert.equal(routerEnginePosts[1].model, "mock-model-a", label + ": onboarding explicit launch sends selected model");
  assert.equal(routerEnginePosts[1].effort, "", label + ": onboarding explicit launch keeps empty effort");
}

(async () => {
  const bundle = require("./scripts/web-bundle.cjs");
  const webAppSrc = bundle.readWebAppJS();
  const webPanelsSrc = bundle.readWebAppPanelsJS();
  await runSuite("web/app.js", webAppSrc, webPanelsSrc);
  console.log("web effortsFor default model fallback ok");
})();
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("web effortsFor default model fallback test failed: %v\n%s", err, string(out))
	}
}

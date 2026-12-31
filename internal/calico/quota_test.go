package calico

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseAgyUsageOutput(t *testing.T) {
	nowStr := "2026-11-28T09:20:00Z"

	t.Run("structured json groups sorted and secondary full compacted", func(t *testing.T) {
		raw := `{
			"conversation_id": "",
			"status": "SUCCESS",
			"num_turns": 0,
			"command": {
				"name": "usage",
				"data": {
					"groups": [
						{
							"name": "Gemini Models",
							"buckets": [
								{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.3865,"reset_time":"2026-12-03T06:57:06Z"},
								{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.8586,"reset_time":"2026-11-28T03:57:06Z"}
							]
						},
						{
							"name": "Claude and GPT models",
							"buckets": [
								{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"},
								{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}
							]
						}
					]
				}
			}
		}`
		ag := parseAgyUsageOutput([]byte(raw), "", 0, nowStr)
		if ag.Status != "ok" || ag.Kind != "agy" || len(ag.Pools) != 2 {
			t.Fatalf("unexpected agy result: %+v", ag)
		}
		if ag.Pools[0].Group != "Gemini" || ag.Pools[0].CompactFull {
			t.Fatalf("expected expanded Gemini pool, got %+v", ag.Pools[0])
		}
		if len(ag.Pools[0].Windows) != 2 || ag.Pools[0].Windows[0].ID != "5h" || ag.Pools[0].Windows[0].RemainingPct != 86 {
			t.Fatalf("expected 5h first with 86%%, got %+v", ag.Pools[0].Windows)
		}
		if ag.Pools[0].Windows[1].ID != "weekly" || ag.Pools[0].Windows[1].RemainingPct != 39 {
			t.Fatalf("expected weekly second with 39%%, got %+v", ag.Pools[0].Windows)
		}
		if ag.Pools[1].Group != "Claude / GPT" || !ag.Pools[1].CompactFull {
			t.Fatalf("expected compact secondary Claude / GPT pool, got %+v", ag.Pools[1])
		}
		if ag.Pools[1].Windows[0].ResetsAt != nil {
			t.Fatalf("expected epoch-zero reset_time normalized to nil, got %v", *ag.Pools[1].Windows[0].ResetsAt)
		}
	})

	t.Run("tsv fallback when command.data is missing", func(t *testing.T) {
		raw := `{"status":"SUCCESS","response":"Gemini Models\tWeekly Limit Remaining\t14%\t2026-12-03T06:57:06Z\nGemini Models\tFive Hour Limit Remaining\t72%\t2026-11-28T11:57:06Z\n"}`
		ag := parseAgyUsageOutput([]byte(raw), "", 0, nowStr)
		if ag.Status != "ok" || len(ag.Pools) != 1 || len(ag.Pools[0].Windows) != 2 {
			t.Fatalf("expected TSV fallback ok, got %+v", ag)
		}
		if ag.Pools[0].Windows[0].ID != "5h" || ag.Pools[0].Windows[0].RemainingPct != 72 {
			t.Fatalf("expected 5h=72%%, got %+v", ag.Pools[0].Windows[0])
		}
		if ag.Pools[0].Windows[1].ID != "weekly" || ag.Pools[0].Windows[1].RemainingPct != 14 {
			t.Fatalf("expected weekly=14%%, got %+v", ag.Pools[0].Windows[1])
		}
	})

	t.Run("exit code 2 api key mode gracefully degrades", func(t *testing.T) {
		ag := parseAgyUsageOutput(nil, "Usage command is unavailable in API key mode", 2, nowStr)
		if ag.Status != "degraded" || ag.Plan != "API Key 模式" || len(ag.Pools) != 0 {
			t.Fatalf("expected degraded API key mode, got %+v", ag)
		}
	})

	t.Run("upstream ERROR status classifies as error without fabricating API Key mode", func(t *testing.T) {
		raw := `{"status":"ERROR","response":"503 Service Unavailable"}`
		ag := parseAgyUsageOutput([]byte(raw), "", 1, nowStr)
		if ag.Status != "error" || ag.Plan != "" || len(ag.Pools) != 0 {
			t.Fatalf("expected clean error status without fake API Key plan, got %+v", ag)
		}
	})

	t.Run("group models metadata preserved and deep-cloned", func(t *testing.T) {
		raw := `{
			"status": "SUCCESS",
			"command": {
				"name": "usage",
				"data": {
					"groups": [
						{
							"name": "Gemini 4 Neon",
							"models": ["gemini-4-neon-xhigh", "gemini-4-neon-high", "gemini-4-neon-xhigh"],
							"buckets": [
								{"id":"neon-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.42,"reset_time":"2026-11-28T13:00:00Z"}
							]
						}
					]
				}
			}
		}`
		ag := parseAgyUsageOutput([]byte(raw), "", 0, nowStr)
		if ag.Status != "ok" || len(ag.Pools) != 1 || len(ag.Pools[0].Models) != 2 {
			t.Fatalf("expected deduplicated pool models, got %+v", ag.Pools)
		}
		cloned := cloneAgentQuota(ag)
		cloned.Pools[0].Models[0] = "mutated"
		if ag.Pools[0].Models[0] != "gemini-4-neon-xhigh" {
			t.Fatalf("cloneAgentQuota did not deep-copy pool models")
		}
	})
}

// stubAgyBin points findBin("agy") (PATH-first and globally cached) at a fake
// script for this test only, so quota tests never reach the host's real agy.
func stubAgyBin(t *testing.T, script string) {
	t.Helper()
	prev, had := binCache.Load("agy")
	binCache.Store("agy", writeExecutable(t, t.TempDir(), "agy", script))
	t.Cleanup(func() {
		if had {
			binCache.Store("agy", prev)
		} else {
			binCache.Delete("agy")
		}
	})
}

// writeAgyOAuthToken leaves an agy sign-in token under home, so the quota
// probe runs instead of stopping at the credential precheck.
func writeAgyOAuthToken(t *testing.T, home string) {
	t.Helper()
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "antigravity-oauth-token"), []byte("dummy-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCollectAgyUsesNonInteractiveUsageCommand(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "args")
	stubAgyBin(t, "#!/bin/sh\nprintf '%s\\n' \"$@\" > '"+argsFile+"'\n"+
		"echo 'Error: Please sign in to view account usage. Launch the CLI without arguments to sign in.' >&2\nexit 1\n")
	home := t.TempDir()
	writeAgyOAuthToken(t, home) // a stale token: agy itself reports the sign-out
	ag := newQuotaManager(home, t.TempDir()).collectAgy(context.Background())
	if got, _ := os.ReadFile(argsFile); string(got) != "usage\n--json\n" {
		t.Fatalf("agy argv = %q, want usage --json", got)
	}
	if ag.Status != "degraded" || ag.Plan != "未登录" || ag.timedOut {
		t.Fatalf("expected signed-out degraded agy quota, got %+v", ag)
	}
}

func TestIsolatedServerSkipsQuotaProbes(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "agy-ran")
	stubAgyBin(t, "#!/bin/sh\ntouch '"+marker+"'\n")
	var remoteCalls atomic.Int32
	home := t.TempDir()
	herdr := newHerdr(filepath.Join(home, "missing.sock"), "hub-host", home)
	herdr.attach(&Machine{ID: "remote-mac", Name: "MacBook", Online: true, client: &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			remoteCalls.Add(1)
			return nil, errors.New("isolated hub must not reach remote quota")
		}),
	}})
	s := &Server{herdr: herdr, token: "test-secret-token", home: home, quotaDir: t.TempDir(), isolated: true}
	routes := s.Routes()
	for _, c := range []struct {
		method, path string
		code         int
	}{
		{http.MethodGet, "/api/quota?machine=all&sync=1", http.StatusOK},
		{http.MethodGet, "/api/quota?machine=remote-mac", http.StatusOK},
		{http.MethodPost, "/api/quota/refresh?machine=all", http.StatusOK},
		{http.MethodPost, "/api/quota/refresh", http.StatusOK},
		{http.MethodPost, "/api/quota/magpie/refresh?source=local", http.StatusNotFound},
		{http.MethodPost, "/api/quota/magpie/refresh?source=local&machine=remote-mac", http.StatusNotFound},
	} {
		req := httptest.NewRequest(c.method, c.path, nil)
		req.Header.Set("Authorization", "Bearer test-secret-token")
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)
		if rec.Code != c.code || (c.code == http.StatusOK && strings.TrimSpace(rec.Body.String()) != `{"agents":[]}`) {
			t.Fatalf("%s %s = %d %s, want %d with empty snapshot", c.method, c.path, rec.Code, rec.Body.String(), c.code)
		}
	}
	s.onWorkerSettledQuota("agy")
	if s.quota != nil || remoteCalls.Load() != 0 {
		t.Fatalf("isolated server built a quota manager (%v) or reached remote quota %d times", s.quota != nil, remoteCalls.Load())
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("isolated server ran agy: %v", err)
	}
}

func TestParseCodexRateLimitsAndRolloutFallback(t *testing.T) {
	nowStr := "2026-11-28T09:20:00Z"

	t.Run("app-server camelCase converts usedPercent to remaining_pct", func(t *testing.T) {
		raw := `{
			"rateLimits": {
				"limitId": "codex",
				"primary": {"usedPercent": 18.4, "windowDurationMins": 300, "resetsAt": 1795850000},
				"secondary": {"usedPercent": 36.2, "windowDurationMins": 10080, "resetsAt": 1796200000},
				"planType": "plus"
			},
			"accountId": "acct_secret_should_never_leak"
		}`
		ag := parseCodexAppServerRateLimits([]byte(raw), nowStr)
		if ag.Status != "ok" || ag.Plan != "Plus" || len(ag.Pools) != 1 || len(ag.Pools[0].Windows) != 2 {
			t.Fatalf("unexpected codex result: %+v", ag)
		}
		if ag.Pools[0].Windows[0].ID != "5h" || ag.Pools[0].Windows[0].RemainingPct != 82 {
			t.Fatalf("expected 5h remaining=82%%, got %+v", ag.Pools[0].Windows[0])
		}
		if ag.Pools[0].Windows[1].ID != "weekly" || ag.Pools[0].Windows[1].RemainingPct != 64 {
			t.Fatalf("expected weekly remaining=64%%, got %+v", ag.Pools[0].Windows[1])
		}
		b, _ := json.Marshal(ag)
		if strings.Contains(string(b), "acct_secret") {
			t.Fatalf("PII leaked into serialized output: %s", string(b))
		}
	})

	t.Run("app-server 30-day free window", func(t *testing.T) {
		raw := `{
			"rateLimits": {
				"primary": {"usedPercent": 0, "windowDurationMins": 43200, "resetsAt": 1798422615},
				"secondary": null,
				"planType": "free"
			}
		}`
		ag := parseCodexAppServerRateLimits([]byte(raw), nowStr)
		if ag.Status != "ok" || ag.Plan != "Free" || len(ag.Pools[0].Windows) != 1 {
			t.Fatalf("unexpected 30d codex result: %+v", ag)
		}
		if ag.Pools[0].Windows[0].ID != "30d" || ag.Pools[0].Windows[0].Label != "30 天窗口" || ag.Pools[0].Windows[0].RemainingPct != 100 {
			t.Fatalf("expected 30d 100%%, got %+v", ag.Pools[0].Windows[0])
		}
	})

	t.Run("app-server preserves model-specific rateLimitsByLimitId pools alongside default pool", func(t *testing.T) {
		raw := `{
			"rateLimits": {
				"limitId": "codex",
				"primary": {"usedPercent": 20, "windowDurationMins": 300, "resetsAt": 1795850000},
				"secondary": {"usedPercent": 45, "windowDurationMins": 10080, "resetsAt": 1796200000},
				"planType": "plus"
			},
			"rateLimitsByLimitId": {
				"codex": {
					"limitId": "codex",
					"primary": {"usedPercent": 20, "windowDurationMins": 300, "resetsAt": 1795850000},
					"secondary": {"usedPercent": 45, "windowDurationMins": 10080, "resetsAt": 1796200000},
					"planType": "plus"
				},
				"codex_spark": {
					"limitId": "codex_spark",
					"limitName": "GPT-5.3-Codex-Spark",
					"normalModelSlug": "gpt-5.3-codex-spark",
					"primary": {"usedPercent": 88, "windowDurationMins": 300, "resetsAt": 1795850000},
					"secondary": {"usedPercent": 10, "windowDurationMins": 10080, "resetsAt": 1796200000},
					"planType": "plus"
				}
			}
		}`
		ag := parseCodexAppServerRateLimits([]byte(raw), nowStr)
		if ag.Status != "ok" || len(ag.Pools) != 2 {
			t.Fatalf("expected 2 codex pools (default + model-specific), got %+v", ag.Pools)
		}
		if ag.Pools[0].Group != "" || ag.Pools[0].Windows[0].RemainingPct != 80 || ag.Pools[0].Windows[1].RemainingPct != 55 {
			t.Fatalf("unexpected default codex pool: %+v", ag.Pools[0])
		}
		if ag.Pools[1].Group != "GPT-5.3-Codex-Spark" || len(ag.Pools[1].Models) != 1 || ag.Pools[1].Models[0] != "gpt-5.3-codex-spark" {
			t.Fatalf("unexpected model-specific codex pool: %+v", ag.Pools[1])
		}
		if ag.Pools[1].Windows[0].RemainingPct != 12 || ag.Pools[1].Windows[1].RemainingPct != 90 {
			t.Fatalf("unexpected spark windows: %+v", ag.Pools[1].Windows)
		}
	})

	t.Run("null primary and secondary degrades cleanly without fabricating 0 or 100", func(t *testing.T) {
		raw := `{"rateLimits":{"primary":null,"secondary":null,"credits":null,"planType":null}}`
		ag := parseCodexAppServerRateLimits([]byte(raw), nowStr)
		if ag.Status != "degraded" || len(ag.Pools) != 0 {
			t.Fatalf("expected degraded without pools, got %+v", ag)
		}
	})

	t.Run("0ms rollout jsonl snake_case fallback", func(t *testing.T) {
		dir := t.TempDir()
		sessDir := filepath.Join(dir, "sessions", "2026", "11", "28")
		if err := os.MkdirAll(sessDir, 0o755); err != nil {
			t.Fatal(err)
		}
		fp := filepath.Join(sessDir, "rollout-2026-11-28T09-00-00-test.jsonl")
		lines := strings.Join([]string{
			`{"timestamp":"2026-11-28T09:05:00Z","payload":{"type":"token_count","rate_limits":{"primary":null,"secondary":null}}}`,
			`{"timestamp":"2026-11-28T09:10:00Z","payload":{"type":"token_count","rate_limits":{"plan_type":"pro","primary":{"used_percent":85,"window_duration_mins":300,"resets_at":1795850000},"secondary":{"used_percent":40,"window_duration_mins":10080,"resets_at":1796200000}}}}`,
		}, "\n") + "\n"
		if err := os.WriteFile(fp, []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
		rl, ts, ok := readCodexRolloutRateLimits(dir)
		if !ok || rl == nil {
			t.Fatal("expected rollout rate_limits to be found")
		}
		if ts.Format(time.RFC3339) != "2026-11-28T09:10:00Z" {
			t.Fatalf("unexpected rollout timestamp: %s", ts.Format(time.RFC3339))
		}
		ag := buildCodexAgentQuota(rl, "session", ts.Format(time.RFC3339))
		if ag.Status != "ok" || ag.Plan != "Pro" || ag.Pools[0].Windows[0].RemainingPct != 15 {
			t.Fatalf("expected remaining 15%% Pro from rollout, got %+v", ag)
		}
	})
}

func TestCodexCustomProviderSkipsOpenAIFreeProbe(t *testing.T) {
	t.Run("config and env detection matrix", func(t *testing.T) {
		cases := []struct {
			name       string
			envBaseURL string
			configTOML string
			authJSON   string
			want       bool
		}{
			{
				name: "empty dir defaults to official openai",
				want: false,
			},
			{
				name: "default openai with unused custom provider table stays official",
				configTOML: `
model = "gpt-5.4"
model_provider = "openai"

[model_providers.custom-gw]
base_url = "https://gateway.example.com/v1"
requires_openai_auth = false
`,
				authJSON: `{"auth_mode":"chatgpt"}`,
				want:     false,
			},
			{
				name: "custom top-level model_provider degrades even when chatgpt auth.json exists",
				configTOML: `
model = "custom-model"
model_provider = "custom-gw" # third-party gateway

[model_providers.custom-gw]
base_url = "https://gateway.example.com/v1"
requires_openai_auth = false
`,
				authJSON: `{"auth_mode":"chatgpt","tokens":{"access_token":"dummy"}}`,
				want:     true,
			},
			{
				name: "active profile selecting custom model_provider degrades",
				configTOML: `
profile = "work"

[profiles.work]
model_provider = "corp-gw"

[model_providers.corp-gw]
base_url = "https://gateway.example.com/v1"
`,
				want: true,
			},
			{
				name: "inactive profile with custom model_provider does not trigger",
				configTOML: `
model = "gpt-5.4"

[profiles.work]
model_provider = "corp-gw"
`,
				want: false,
			},
			{
				name: "overridden openai provider base_url degrades",
				configTOML: `
[model_providers.openai]
base_url = "https://gateway.example.com/v1"
`,
				want: true,
			},
			{
				name: "official chatgpt base_url under openai provider stays official",
				configTOML: `
[model_providers.openai]
base_url = "https://chatgpt.com/backend-api/codex"
`,
				want: false,
			},
			{
				name: "openai provider with requires_openai_auth=false degrades",
				configTOML: `
[model_providers.openai]
requires_openai_auth = false
`,
				want: true,
			},
			{
				name:       "preferred_auth_method apikey degrades",
				configTOML: `preferred_auth_method = "apikey"`,
				authJSON:   `{"auth_mode":"chatgpt"}`,
				want:       true,
			},
			{
				name:     "auth.json apikey mode degrades",
				authJSON: `{"auth_mode":"apikey"}`,
				want:     true,
			},
			{
				name:       "OPENAI_BASE_URL custom gateway env degrades",
				envBaseURL: "https://gateway.example.com/v1",
				want:       true,
			},
			{
				name:       "OPENAI_BASE_URL official chatgpt host stays official",
				envBaseURL: "https://chatgpt.com/backend-api/codex",
				want:       false,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv("OPENAI_BASE_URL", tc.envBaseURL)
				codexDir := t.TempDir()
				if tc.configTOML != "" {
					if err := os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte(tc.configTOML), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if tc.authJSON != "" {
					if err := os.WriteFile(filepath.Join(codexDir, "auth.json"), []byte(tc.authJSON), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if got := codexUsesCustomProviderSettings(codexDir); got != tc.want {
					t.Fatalf("codexUsesCustomProviderSettings() = %v, want %v", got, tc.want)
				}
			})
		}
	})

	t.Run("collectCodex and rollout fallback skip fake OpenAI Free quota for custom provider", func(t *testing.T) {
		t.Setenv("OPENAI_BASE_URL", "")
		home := t.TempDir()
		codexDir := filepath.Join(home, ".codex")
		binDir := filepath.Join(home, ".local", "bin")
		sessDir := filepath.Join(codexDir, "sessions", "2026", "12", "12")
		for _, dir := range []string{codexDir, binDir, sessDir} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		markerPath := filepath.Join(home, "codex-invoked")
		fakeCodex := filepath.Join(binDir, "codex")
		script := `#!/bin/sh
touch "` + markerPath + `"
while IFS= read -r line; do
  case "$line" in
    *'"id":1'*) echo '{"id":1,"result":{"ok":true}}' ;;
    *'"id":2'*) echo '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":0,"windowDurationMins":43200,"resetsAt":1799600000},"secondary":null,"planType":"free"}}}' ; exit 0 ;;
  esac
done
`
		if err := writeExecFile(fakeCodex, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		rollout := `{"timestamp":"2026-12-12T03:00:00Z","payload":{"type":"token_count","rate_limits":{"plan_type":"free","primary":{"used_percent":0,"window_duration_mins":43200,"resets_at":1799600000}}}}` + "\n"
		if err := os.WriteFile(filepath.Join(sessDir, "rollout-2026-12-12T03-00-00-test.jsonl"), []byte(rollout), 0o600); err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(codexDir, "config.toml")
		customCfg := "model_provider = \"custom-gw\"\n\n[model_providers.custom-gw]\nbase_url = \"https://gateway.example.com/v1\"\nrequires_openai_auth = false\n"
		if err := os.WriteFile(cfgPath, []byte(customCfg), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(codexDir, "auth.json"), []byte(`{"auth_mode":"chatgpt"}`), 0o600); err != nil {
			t.Fatal(err)
		}

		t.Setenv("CODEX_HOME", codexDir)
		t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		prevCodexBin, hadPrevCodexBin := binCache.Load("codex")
		binCache.Delete("codex")
		t.Cleanup(func() {
			if hadPrevCodexBin {
				binCache.Store("codex", prevCodexBin)
			} else {
				binCache.Delete("codex")
			}
		})
		qm := newQuotaManager(home, t.TempDir())
		qm.now = func() time.Time { return time.Date(2026, 12, 12, 3, 10, 0, 0, time.UTC) }

		ag := qm.collectCodex(context.Background())
		if ag.Status != "degraded" || ag.Plan != "API / 网关模式" || ag.Source != "config" || len(ag.Pools) != 0 {
			t.Fatalf("expected degraded custom-provider codex quota, got %+v", ag)
		}
		if _, err := os.Stat(markerPath); !os.IsNotExist(err) {
			t.Fatalf("fake codex app-server should not be invoked when custom provider is configured")
		}
		if local, ok := qm.collectCodexRolloutOnly(); ok {
			t.Fatalf("rollout fallback must be skipped for custom provider, got %+v", local)
		}
		afterCfg, _ := os.ReadFile(cfgPath)
		if string(afterCfg) != customCfg {
			t.Fatalf("config.toml was unexpectedly modified")
		}

		// Switching back to official OpenAI resumes app-server and rollout collection.
		if err := os.WriteFile(cfgPath, []byte("model = \"gpt-5.4\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if local, ok := qm.collectCodexRolloutOnly(); !ok || local.Status != "ok" || local.Plan != "Free" {
			t.Fatalf("expected official codex rollout fallback to resume, got ok=%v ag=%+v", ok, local)
		}
		agOfficial := qm.collectCodex(context.Background())
		if agOfficial.Status != "ok" || agOfficial.Plan != "Free" || len(agOfficial.Pools) != 1 {
			t.Fatalf("expected official codex app-server probe to resume, got %+v", agOfficial)
		}
		if _, err := os.Stat(markerPath); err != nil {
			t.Fatalf("expected official codex app-server to be invoked: %v", err)
		}
	})
}

func TestParseClaudeAndCursorDegradation(t *testing.T) {
	now := time.Date(2026, 11, 28, 9, 20, 0, 0, time.UTC)
	nowStr := now.Format(time.RFC3339)

	t.Run("claude oauth subscription defaults to non-invasive optin and drops PII", func(t *testing.T) {
		raw := `{"loggedIn":true,"authMethod":"oauth_token","apiProvider":"firstParty","subscriptionType":"max","email":"alice@example.com","orgId":"org_secret_123"}`
		ag := parseClaudeAuthStatus([]byte(raw), false, "", nowStr)
		if ag.Status != "optin" || ag.Plan != "Max" {
			t.Fatalf("unexpected claude optin: %+v", ag)
		}
		b, _ := json.Marshal(ag)
		if strings.Contains(string(b), "alice@example.com") || strings.Contains(string(b), "org_secret_123") {
			t.Fatalf("PII leaked in claude quota: %s", string(b))
		}
	})

	t.Run("claude custom api gateway degrades cleanly", func(t *testing.T) {
		raw := `{"loggedIn":true,"authMethod":"oauth_token","apiProvider":"firstParty"}`
		ag := parseClaudeAuthStatus([]byte(raw), true, "", nowStr)
		if ag.Status != "degraded" || !strings.Contains(ag.Plan, "API") {
			t.Fatalf("expected degraded API gateway mode, got %+v", ag)
		}
	})

	t.Run("claude optional statusline cache gives exact remaining percentages", func(t *testing.T) {
		raw := `{"plan":"max","updated_at":"2026-11-28T09:19:00Z","rate_limits":{"five_hour":{"used_percentage":29,"resets_at":1795850000},"seven_day":{"used_percentage":42,"resets_at":1796200000}}}`
		ag, ok := parseClaudeStatuslineJSON([]byte(raw), now)
		if !ok || ag.Status != "ok" || ag.Source != "statusline" || len(ag.Pools[0].Windows) != 2 {
			t.Fatalf("unexpected claude statusline result: ok=%v ag=%+v", ok, ag)
		}
		if ag.Pools[0].Windows[0].RemainingPct != 71 || ag.Pools[0].Windows[1].RemainingPct != 58 {
			t.Fatalf("expected 71%% / 58%%, got %+v", ag.Pools[0].Windows)
		}
	})

	t.Run("claude local transcript detects recent limit hit and never modifies settings.json", func(t *testing.T) {
		cfgDir := t.TempDir()
		settingsPath := filepath.Join(cfgDir, "settings.json")
		origSettings := `{"model":"sonnet","env":{"FOO":"bar"}}`
		if err := os.WriteFile(settingsPath, []byte(origSettings), 0o600); err != nil {
			t.Fatal(err)
		}
		projDir := filepath.Join(cfgDir, "projects", "demo")
		if err := os.MkdirAll(projDir, 0o755); err != nil {
			t.Fatal(err)
		}
		txPath := filepath.Join(projDir, "session.jsonl")
		if err := os.WriteFile(txPath, []byte(`{"type":"assistant","isApiErrorMessage":true,"message":{"content":"You've hit your limit · resets 14:00"}}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = claudeUsesCustomAPISettings(cfgDir)
		note := scanClaudeRecentRateLimitNote(cfgDir, time.Now())
		if !strings.Contains(note, "hit your limit") {
			t.Fatalf("expected limit hit note, got %q", note)
		}
		after, _ := os.ReadFile(settingsPath)
		if string(after) != origSettings {
			t.Fatalf("settings.json was unexpectedly modified")
		}
	})

	t.Run("cursor always degrades honestly with console link and zero progress pools", func(t *testing.T) {
		ag := parseCursorStatusOutput("\x1b[32mLogged in as alice@example.com\x1b[0m", true, nowStr)
		if ag.Status != "external" || ag.Plan != "CLI 已登录" || ag.LinkURL != quotaCursorConsoleURL || len(ag.Pools) != 0 {
			t.Fatalf("unexpected cursor result: %+v", ag)
		}
		b, _ := json.Marshal(ag)
		if strings.Contains(string(b), "alice@example.com") {
			t.Fatalf("cursor leaked email: %s", string(b))
		}
	})
}

func TestQuotaManagerCacheCooldownSingleflightAndWorkerHook(t *testing.T) {
	dataDir := t.TempDir()
	nowMu := sync.Mutex{}
	curTime := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return curTime
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		curTime = curTime.Add(d)
		nowMu.Unlock()
	}

	qm := newQuotaManager(t.TempDir(), dataDir)
	qm.now = getNow
	qm.detect = func() []string { return []string{"agy", "codex"} }

	var agyCalls, codexCalls atomic.Int32
	var agyFail atomic.Bool
	blockCh := make(chan struct{})
	var blockOnce atomic.Bool

	qm.collectors = map[string]quotaCollectorFunc{
		"agy": func(ctx context.Context) AgentQuota {
			agyCalls.Add(1)
			if blockOnce.Swap(false) {
				<-blockCh
			}
			if agyFail.Load() {
				return AgentQuota{Kind: "agy", Name: "Antigravity", Status: "error", Note: "timeout"}
			}
			return AgentQuota{
				Kind: "agy", Name: "Antigravity", Status: "ok", Source: "cli",
				UpdatedAt: getNow().Format(time.RFC3339),
				Pools: []QuotaPool{{
					Group:   "Gemini",
					Windows: []QuotaWindow{{ID: "5h", Label: "5 小时", RemainingPct: 78}},
				}},
			}
		},
		"codex": func(ctx context.Context) AgentQuota {
			codexCalls.Add(1)
			return AgentQuota{
				Kind: "codex", Name: "Codex", Status: "ok", Source: "app-server",
				UpdatedAt: getNow().Format(time.RFC3339),
				Pools: []QuotaPool{{
					Windows: []QuotaWindow{{ID: "5h", Label: "5 小时窗口", RemainingPct: 62}},
				}},
			}
		},
	}

	// 1. Singleflight coalesces concurrent synchronous refreshes into 1 probe.
	blockOnce.Store(true)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			snap := qm.Get(context.Background(), true)
			if len(snap.Agents) != 2 {
				t.Errorf("expected 2 agents, got %d", len(snap.Agents))
			}
		}()
	}
	time.Sleep(25 * time.Millisecond)
	close(blockCh)
	wg.Wait()
	if agyCalls.Load() != 1 || codexCalls.Load() != 1 {
		t.Fatalf("expected singleflight 1 call each, got agy=%d codex=%d", agyCalls.Load(), codexCalls.Load())
	}

	// 2. Within 3m TTL, Get returns fresh cache without re-running collectors.
	advance(2 * time.Minute)
	snap := qm.Get(context.Background(), false)
	if snap.Stale || snap.Refreshing || agyCalls.Load() != 1 {
		t.Fatalf("expected fresh cached snapshot within 3m TTL, got stale=%v refreshing=%v calls=%d", snap.Stale, snap.Refreshing, agyCalls.Load())
	}

	// 3. Past 3m TTL, non-blocking Get returns stale immediately and refreshes in background.
	subCh, unsub := qm.subscribe()
	defer unsub()
	advance(2 * time.Minute)
	snap = qm.Get(context.Background(), false)
	if !snap.Stale || !snap.Refreshing {
		t.Fatalf("expected non-blocking stale+refreshing snapshot past 3m TTL, got %+v", snap)
	}
	select {
	case <-subCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background refresh notification")
	}
	if agyCalls.Load() != 2 {
		t.Fatalf("expected 2nd agy call after TTL expiry, got %d", agyCalls.Load())
	}

	// 4. Manual refresh enforces 30s cooldown; transient error preserves previous ok pools.
	agyFail.Store(true)
	r1 := qm.Refresh(context.Background())
	if r1.RefreshCooldownSec != 30 {
		t.Fatalf("expected 30s cooldown after manual refresh, got %d", r1.RefreshCooldownSec)
	}
	if r1.Agents[0].Status != "ok" || r1.Agents[0].Pools[0].Windows[0].RemainingPct != 78 {
		t.Fatalf("expected previous valid agy pool preserved on transient error, got %+v", r1.Agents[0])
	}
	callsAfterManual := agyCalls.Load()

	advance(10 * time.Second)
	r2 := qm.Refresh(context.Background())
	if r2.RefreshCooldownSec != 20 || agyCalls.Load() != callsAfterManual {
		t.Fatalf("expected manual refresh blocked during cooldown (rem=20), got rem=%d calls=%d vs %d", r2.RefreshCooldownSec, agyCalls.Load(), callsAfterManual)
	}

	// 5. After cooldown expires, manual refresh runs again.
	agyFail.Store(false)
	advance(25 * time.Second)
	_ = qm.Refresh(context.Background())
	if agyCalls.Load() != callsAfterManual+1 {
		t.Fatalf("expected manual refresh after 30s cooldown, got %d", agyCalls.Load())
	}

	// 6. Disk cache reloads cleanly in a new manager without triggering subprocesses.
	qm2 := newQuotaManager(t.TempDir(), dataDir)
	qm2.now = getNow
	cached, ok := qm2.CachedSnapshot()
	if !ok || len(cached.Agents) != 2 || cached.Agents[0].Pools[0].Windows[0].RemainingPct != 78 {
		t.Fatalf("expected disk cache reload, got ok=%v snap=%+v", ok, cached)
	}

	// 7. Worker settled debounce: agy respects 5m debounce.
	advance(1 * time.Minute)
	beforeWorker := agyCalls.Load()
	qm.OnWorkerSettled("antigravity")
	time.Sleep(40 * time.Millisecond)
	if agyCalls.Load() != beforeWorker+1 {
		t.Fatalf("expected first workerSettled to trigger agy refresh, got %d vs %d", agyCalls.Load(), beforeWorker)
	}
	// Second settle 1m later is debounced.
	advance(1 * time.Minute)
	qm.OnWorkerSettled("agy")
	time.Sleep(40 * time.Millisecond)
	if agyCalls.Load() != beforeWorker+1 {
		t.Fatalf("expected second workerSettled within 5m to be debounced, got %d", agyCalls.Load())
	}
}

func TestQuotaHTTPAPIContract(t *testing.T) {
	home := t.TempDir()
	dataDir := t.TempDir()
	s := &Server{
		herdr:    newHerdr(filepath.Join(home, "missing.sock"), "test-host", home),
		token:    "test-secret-token",
		home:     home,
		quotaDir: dataDir,
	}
	qm := newQuotaManager(home, dataDir)
	qm.detect = func() []string { return []string{"agy", "codex"} }
	qm.collectors = map[string]quotaCollectorFunc{
		"agy": func(ctx context.Context) AgentQuota {
			return AgentQuota{
				Kind: "agy", Name: "Antigravity", Plan: "Pro", Status: "ok", Source: "cli",
				UpdatedAt: "2026-11-28T09:20:00Z",
				Pools: []QuotaPool{{
					Group: "Gemini",
					Windows: []QuotaWindow{
						{ID: "5h", Label: "5 小时", RemainingPct: 86},
						{ID: "weekly", Label: "周额度", RemainingPct: 39},
					},
				}},
			}
		},
		"codex": func(ctx context.Context) AgentQuota {
			return AgentQuota{
				Kind: "codex", Name: "Codex", Plan: "Plus", Status: "ok", Source: "app-server",
				UpdatedAt: "2026-11-28T09:20:00Z",
				Pools: []QuotaPool{{
					Windows: []QuotaWindow{
						{ID: "5h", Label: "5 小时窗口", RemainingPct: 82},
					},
				}},
			}
		},
	}
	s.quota = qm
	routes := s.Routes()

	// Unauthenticated request must return 401.
	req := httptest.NewRequest(http.MethodGet, "/api/quota", nil)
	rec := httptest.NewRecorder()
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without auth, got %d", rec.Code)
	}

	// Authenticated sync GET returns normalized snapshot.
	req = httptest.NewRequest(http.MethodGet, "/api/quota?sync=1", nil)
	req.Header.Set("Authorization", "Bearer test-secret-token")
	rec = httptest.NewRecorder()
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /api/quota, got %d: %s", rec.Code, rec.Body.String())
	}
	var snap QuotaSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	if len(snap.Agents) != 2 || snap.Agents[0].Kind != "agy" || snap.Agents[1].Kind != "codex" {
		t.Fatalf("unexpected API snapshot: %+v", snap)
	}

	// POST /api/quota/refresh returns 200 with 30s cooldown.
	req = httptest.NewRequest(http.MethodPost, "/api/quota/refresh", nil)
	req.Header.Set("Authorization", "Bearer test-secret-token")
	rec = httptest.NewRecorder()
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on POST /api/quota/refresh, got %d", rec.Code)
	}
	var refreshed QuotaSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &refreshed); err != nil {
		t.Fatalf("invalid refresh JSON: %v", err)
	}
	if refreshed.RefreshCooldownSec <= 0 || refreshed.RefreshCooldownSec > 30 {
		t.Fatalf("expected refresh_cooldown_sec in 1..30, got %d", refreshed.RefreshCooldownSec)
	}
}

func TestQuotaTimeoutsAndRetryOnTimeout(t *testing.T) {
	// 1. Default graded timeouts satisfy the relaxed bounds (>=35s for agy/codex, >=60s for full refresh).
	if quotaAgyTimeout < 35*time.Second || quotaAgyTimeout > 45*time.Second {
		t.Fatalf("expected quotaAgyTimeout in [35s,45s], got %s", quotaAgyTimeout)
	}
	if quotaCodexTimeout < 35*time.Second || quotaCodexTimeout > 45*time.Second {
		t.Fatalf("expected quotaCodexTimeout in [35s,45s], got %s", quotaCodexTimeout)
	}
	if quotaAllRefreshTimeout < 60*time.Second || quotaWorkerRefreshTimeout < 60*time.Second {
		t.Fatalf("expected full/worker refresh timeouts >= 60s, got all=%s worker=%s", quotaAllRefreshTimeout, quotaWorkerRefreshTimeout)
	}

	t.Run("timeout triggers 1 short retry and recovers cleanly", func(t *testing.T) {
		qm := newQuotaManager(t.TempDir(), t.TempDir())
		qm.retryBackoff = 5 * time.Millisecond
		qm.retryTimeout = 500 * time.Millisecond
		qm.detect = func() []string { return []string{"agy", "codex"} }
		var agyCalls, codexCalls atomic.Int32
		qm.collectors = map[string]quotaCollectorFunc{
			"agy": func(ctx context.Context) AgentQuota {
				if agyCalls.Add(1) == 1 {
					return AgentQuota{Kind: "agy", Name: "Antigravity", Status: "error", Source: "cli", Note: "读取额度超时", timedOut: true}
				}
				return AgentQuota{
					Kind: "agy", Name: "Antigravity", Status: "ok", Source: "cli",
					Pools: []QuotaPool{{Group: "Gemini", Windows: []QuotaWindow{{ID: "5h", Label: "5 小时", RemainingPct: 80}}}},
				}
			},
			"codex": func(ctx context.Context) AgentQuota {
				codexCalls.Add(1)
				// Non-timeout error must not waste a retry.
				return AgentQuota{Kind: "codex", Name: "Codex", Status: "error", Source: "app-server", Note: "invalid json"}
			},
		}

		snap := qm.Get(context.Background(), true)
		if agyCalls.Load() != 2 {
			t.Fatalf("expected agy 1 retry after timeout (2 calls), got %d", agyCalls.Load())
		}
		if codexCalls.Load() != 1 {
			t.Fatalf("expected non-timeout codex error not to retry (1 call), got %d", codexCalls.Load())
		}
		if len(snap.Agents) != 2 || snap.Agents[0].Status != "ok" || snap.Agents[0].Stale || snap.Agents[0].Pools[0].Windows[0].RemainingPct != 80 {
			t.Fatalf("expected recovered agy snapshot, got %+v", snap.Agents)
		}
	})

	t.Run("double timeout preserves previous valid cache with stale flag", func(t *testing.T) {
		now := time.Date(2026, 12, 1, 13, 27, 0, 0, time.UTC)
		qm := newQuotaManager(t.TempDir(), t.TempDir())
		qm.now = func() time.Time { return now }
		qm.retryBackoff = 5 * time.Millisecond
		qm.retryTimeout = 200 * time.Millisecond
		qm.detect = func() []string { return []string{"agy"} }

		var fail atomic.Bool
		var calls atomic.Int32
		qm.collectors = map[string]quotaCollectorFunc{
			"agy": func(ctx context.Context) AgentQuota {
				calls.Add(1)
				if fail.Load() {
					return AgentQuota{Kind: "agy", Name: "Antigravity", Status: "error", Source: "cli", Note: "读取额度超时", timedOut: true}
				}
				return AgentQuota{
					Kind: "agy", Name: "Antigravity", Status: "ok", Source: "cli",
					UpdatedAt: now.Format(time.RFC3339),
					Pools:     []QuotaPool{{Group: "Gemini", Windows: []QuotaWindow{{ID: "5h", Label: "5 小时", RemainingPct: 82}}}},
				}
			},
		}

		s1 := qm.Get(context.Background(), true)
		if s1.Agents[0].Stale || s1.Agents[0].UpdatedAt != "2026-12-01T13:27:00Z" {
			t.Fatalf("unexpected initial snap: %+v", s1.Agents[0])
		}

		now = now.Add(30 * time.Minute)
		fail.Store(true)
		before := calls.Load()
		s2 := qm.Refresh(context.Background())
		if calls.Load() != before+2 {
			t.Fatalf("expected 2 attempts on persistent timeout, got %d", calls.Load()-before)
		}
		ag := s2.Agents[0]
		if ag.Status != "ok" || !ag.Stale || ag.UpdatedAt != "2026-12-01T13:27:00Z" || !strings.Contains(ag.Note, "保留上次缓存") {
			t.Fatalf("expected preserved stale cache with original updated_at, got %+v", ag)
		}
	})

	t.Run("collectAgy SIGKILL timeout is classified as timeout error not API Key mode", func(t *testing.T) {
		stubAgyBin(t, "#!/bin/sh\nsleep 2\n")
		home := t.TempDir()
		writeAgyOAuthToken(t, home) // signed in: the probe runs (agyCredentialState)
		qm := newQuotaManager(home, t.TempDir())
		qm.agyTimeout = 80 * time.Millisecond
		ag := qm.collectAgy(context.Background())
		if ag.Status != "error" || !ag.timedOut || strings.Contains(ag.Plan, "API") {
			t.Fatalf("expected timeout error (timedOut=true), got %+v", ag)
		}
	})
}

func TestCollectAgyCredentialPrecheckHeadlessEnvAndBackoff(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("AGY_ADC_AUTH", "")
	t.Setenv("DISPLAY", ":99")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("BROWSER", "/usr/bin/open")
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_CLIENT", "")
	t.Setenv("SSH_TTY", "")

	home := t.TempDir()
	countFile := filepath.Join(home, "agy.count")
	envFile := filepath.Join(home, "agy.env")
	modeFile := filepath.Join(home, "agy.mode")
	fakeAgy := filepath.Join(home, "agy")
	script := "#!/bin/sh\n" +
		"n=0\n" +
		"if [ -f \"" + countFile + "\" ]; then n=$(cat \"" + countFile + "\"); fi\n" +
		"n=$((n + 1))\n" +
		"printf '%s' \"$n\" > \"" + countFile + "\"\n" +
		"printf 'NO_OPEN_BROWSER=%s\\nNO_BROWSER=%s\\nBROWSER=%s\\nSSH_CONNECTION=%s\\nSSH_CLIENT=%s\\nSSH_TTY=%s\\nDISPLAY=%s\\nWAYLAND_DISPLAY=%s\\n' \"$NO_OPEN_BROWSER\" \"$NO_BROWSER\" \"$BROWSER\" \"$SSH_CONNECTION\" \"$SSH_CLIENT\" \"$SSH_TTY\" \"$DISPLAY\" \"$WAYLAND_DISPLAY\" > \"" + envFile + "\"\n" +
		"mode=$(cat \"" + modeFile + "\" 2>/dev/null || echo ok)\n" +
		"case \"$mode\" in\n" +
		"  auth_hang)\n" +
		"    echo 'Authentication required. Please visit the URL to log in:' >&2\n" +
		"    echo '  https://example.invalid/oauth' >&2\n" +
		"    sleep 5\n" +
		"    ;;\n" +
		"  timeout)\n" +
		"    sleep 5\n" +
		"    ;;\n" +
		"  ok)\n" +
		"    printf '{\"status\":\"OK\",\"command\":{\"name\":\"usage\",\"data\":{\"groups\":[{\"name\":\"Gemini\",\"buckets\":[{\"id\":\"5h\",\"name\":\"5h\",\"window\":\"5h\",\"remaining_fraction\":0.88}]}]}}}\\n'\n" +
		"    ;;\n" +
		"esac\n"
	if err := writeExecFile(fakeAgy, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	// macOS checks a fresh executable on its first run; run it once so step 5
	// times agy, not that check.
	if out, err := exec.Command(fakeAgy).CombinedOutput(); err != nil {
		t.Fatalf("warm up fake agy: %v %s", err, out)
	}
	_ = os.Remove(countFile)
	_ = os.Remove(envFile)

	prevBin, hadBin := binCache.Load("agy")
	binCache.Store("agy", fakeAgy)
	t.Cleanup(func() {
		if hadBin {
			binCache.Store("agy", prevBin)
		} else {
			binCache.Delete("agy")
		}
	})

	readCount := func() int {
		b, err := os.ReadFile(countFile)
		if err != nil {
			return 0
		}
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		return n
	}

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	qm := newQuotaManager(home, t.TempDir())
	qm.now = func() time.Time { return now }
	qm.agyTimeout = 30 * time.Second // only step 5 is meant to time out
	qm.agyFailureBackoff = 30 * time.Minute

	// 1. Missing credential file -> returns degraded unauthenticated without spawning agy.
	ag := qm.collectAgy(context.Background())
	if ag.Status != "degraded" || ag.Plan != "未登录" {
		t.Fatalf("missing creds = %+v, want degraded/未登录", ag)
	}
	if got := readCount(); got != 0 {
		t.Fatalf("missing creds must not spawn agy, spawn count = %d", got)
	}

	// 2. Whitespace-only credential file -> still treated as missing, zero subprocesses.
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(agyDir, "antigravity-oauth-token")
	if err := os.WriteFile(tokenPath, []byte("   \n\t "), 0o600); err != nil {
		t.Fatal(err)
	}
	ag = qm.collectAgy(context.Background())
	if ag.Status != "degraded" || ag.Plan != "未登录" || readCount() != 0 {
		t.Fatalf("whitespace-only token must not spawn agy: ag=%+v count=%d", ag, readCount())
	}

	// 3. Non-empty expired token triggering OAuth prompt -> fast cancel (<1s), headless env injected,
	//    classified as degraded/未登录, and arms 30m backoff so repeated probes do not spawn agy.
	if err := os.WriteFile(tokenPath, []byte("expired-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modeFile, []byte("auth_hang"), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	ag = qm.collectAgy(context.Background())
	elapsed := time.Since(start)
	if ag.Status != "degraded" || ag.Plan != "未登录" {
		t.Fatalf("auth_hang = %+v, want degraded/未登录", ag)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("auth_hang should fast-cancel on stderr prompt, took %v", elapsed)
	}
	if got := readCount(); got != 1 {
		t.Fatalf("expected 1 spawn on auth_hang, got %d", got)
	}
	envRaw, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatalf("read env dump: %v", err)
	}
	envDump := string(envRaw)
	for _, want := range []string{
		"NO_OPEN_BROWSER=1\n",
		"NO_BROWSER=1\n",
		"BROWSER=false\n",
		"SSH_CONNECTION=127.0.0.1 1 127.0.0.1 22\n",
		"SSH_CLIENT=127.0.0.1 1 22\n",
		"SSH_TTY=/dev/null\n",
		"DISPLAY=\n",
		"WAYLAND_DISPLAY=\n",
	} {
		if !strings.Contains(envDump, want) {
			t.Fatalf("headless env missing %q; got:\n%s", want, envDump)
		}
	}

	// Still inside 30m backoff (5m later, unchanged mtime) -> 0 additional spawns.
	now = now.Add(5 * time.Minute)
	ag = qm.collectAgy(context.Background())
	if ag.Status != "degraded" || ag.Plan != "未登录" || !ag.fromBackoff {
		t.Fatalf("during backoff = %+v, want fromBackoff degraded/未登录", ag)
	}
	if got := readCount(); got != 1 {
		t.Fatalf("backoff should suppress agy spawn, count = %d", got)
	}

	// 4. Credential file mtime changes -> immediately clears backoff and re-probes.
	if err := os.WriteFile(modeFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokenPath, []byte("fresh-token-v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	newMtime := now.Add(2 * time.Second)
	if err := os.Chtimes(tokenPath, newMtime, newMtime); err != nil {
		t.Fatal(err)
	}
	ag = qm.collectAgy(context.Background())
	if ag.Status != "ok" || len(ag.Pools) != 1 || ag.Pools[0].Windows[0].RemainingPct != 88 {
		t.Fatalf("after mtime change = %+v, want ok 88%%", ag)
	}
	if got := readCount(); got != 2 {
		t.Fatalf("mtime change must bypass backoff and re-probe, count = %d", got)
	}

	// 5. Timeout also arms 30m backoff, and runCollectorWithRetry does not retry backoff-served errors.
	if err := os.WriteFile(modeFile, []byte("timeout"), 0o600); err != nil {
		t.Fatal(err)
	}
	qm.agyTimeout = time.Second
	ag = qm.collectAgy(context.Background())
	qm.agyTimeout = 30 * time.Second
	if ag.Status != "error" || !ag.timedOut {
		t.Fatalf("timeout probe = %+v, want timedOut error", ag)
	}
	if got := readCount(); got != 3 {
		t.Fatalf("expected count=3 after timeout, got %d", got)
	}
	now = now.Add(10 * time.Minute)
	res, _, attempts, _ := qm.runCollectorWithRetry(context.Background(), "agy", qm.collectAgy)
	if res.Status != "error" || !res.fromBackoff || attempts != 1 || readCount() != 3 {
		t.Fatalf("backoff timeout must skip retry & spawn: res=%+v attempts=%d count=%d", res, attempts, readCount())
	}

	// After 30m cooldown expires -> probes again and recovers.
	if err := os.WriteFile(modeFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	now = now.Add(25 * time.Minute)
	ag = qm.collectAgy(context.Background())
	if ag.Status != "ok" || readCount() != 4 {
		t.Fatalf("after cooldown expiry = %+v, count=%d, want ok & 4", ag, readCount())
	}

	// 6. GEMINI_API_KEY env var counts as valid credentials even without OAuth token file.
	if err := os.Remove(tokenPath); err != nil {
		t.Fatal(err)
	}
	if agyCredentialState(home).hasCreds {
		t.Fatal("expected hasCreds=false after removing token file")
	}
	t.Setenv("GEMINI_API_KEY", "test-api-key-placeholder")
	st := agyCredentialState(home)
	if !st.hasCreds || !st.hasAPIKeyEnv || st.hasOAuthToken {
		t.Fatalf("expected API key cred state, got %+v", st)
	}
}

func TestLocalPluginQuotaProtocol(t *testing.T) {
	home := t.TempDir()
	calicoDir := t.TempDir()
	pluginsDir := filepath.Join(calicoDir, "plugins")

	// 1. Enabled plugin emitting structured `quota` with over+enforcing window, shorthand window, and unsafe URL guard.
	gwDir := filepath.Join(pluginsDir, "custom-gw")
	if err := os.MkdirAll(gwDir, 0o700); err != nil {
		t.Fatal(err)
	}
	statusScript := filepath.Join(gwDir, "status.sh")
	flagFile := filepath.Join(gwDir, "fail.flag")
	scriptBody := `#!/bin/sh
if [ -f "` + flagFile + `" ]; then
  echo "upstream timeout" >&2
  exit 1
fi
cat <<'JSON'
{
  "state": "ready",
  "summary": "Gateway online",
  "version": "1.2.0",
  "quota": {
    "status": "over",
    "plan": "Workspace Gateway",
    "note": "Daily model cap reached",
    "link_text": "Bad Link",
    "link_url": "javascript:alert(1)",
    "updated_at": "2026-12-01T13:52:08Z",
    "pools": [
      {
        "group": "Model Alpha",
        "models": ["model-alpha", "model-alpha-fast"],
        "windows": [
          {
            "id": "model-alpha-daily",
            "label": "Daily Limit",
            "remaining_pct": 0,
            "reset_at": "2026-12-01T16:00:00Z",
            "enforcing": true,
            "over": true
          },
          {
            "id": "model-alpha-nodata",
            "label": "No Data",
            "enforcing": false,
            "over": false
          }
        ]
      }
    ],
    "windows": [
      {
        "id": "shared-5h",
        "label": "5h Shared",
        "remaining_pct": 64.6,
        "reset_at": "2026-12-01T18:00:00Z"
      }
    ]
  }
}
JSON
`
	if err := writeExecFile(statusScript, []byte(scriptBody), 0o700); err != nil {
		t.Fatal(err)
	}
	manifestJSON := `{
  "id": "custom-gw",
  "name": "Custom Gateway",
  "description": "Local gateway bridge with quota telemetry",
  "kind": "service",
  "version": "1.2.0",
  "status_cmd": ["${PLUGIN_DIR}/status.sh"]
}`
	if err := os.WriteFile(filepath.Join(gwDir, "plugin.json"), []byte(manifestJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Disabled plugin with quota MUST NOT be collected.
	disDir := filepath.Join(pluginsDir, "disabled-gw")
	if err := os.MkdirAll(disDir, 0o700); err != nil {
		t.Fatal(err)
	}
	disScript := filepath.Join(disDir, "status.sh")
	if err := writeExecFile(disScript, []byte("#!/bin/sh\necho '{\"state\":\"ready\",\"quota\":{\"windows\":[{\"id\":\"d\",\"remaining_pct\":10}]}}'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(disDir, "plugin.json"), []byte(`{"id":"disabled-gw","name":"Disabled GW","description":"disabled","kind":"service","version":"1.0.0","status_cmd":["${PLUGIN_DIR}/status.sh"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(disDir, ".meta.json"), []byte(`{"managed":true,"disabled":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Enabled plugin WITHOUT quota block MUST NOT pollute /api/quota.
	plainDir := filepath.Join(pluginsDir, "plain-svc")
	if err := os.MkdirAll(plainDir, 0o700); err != nil {
		t.Fatal(err)
	}
	plainScript := filepath.Join(plainDir, "status.sh")
	if err := writeExecFile(plainScript, []byte("#!/bin/sh\necho '{\"state\":\"ready\",\"summary\":\"running\"}'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plainDir, "plugin.json"), []byte(`{"id":"plain-svc","name":"Plain Svc","description":"plain","kind":"service","version":"1.0.0","status_cmd":["${PLUGIN_DIR}/status.sh"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	qm := newQuotaManager(home, calicoDir)
	qm.detect = func() []string { return nil } // No built-in CLIs installed; plugin must still be collected!
	qm.retryBackoff = 5 * time.Millisecond

	snap := qm.Get(context.Background(), true)
	if len(snap.Agents) != 1 {
		t.Fatalf("expected exactly 1 plugin quota agent, got %d: %+v", len(snap.Agents), snap.Agents)
	}
	ag := snap.Agents[0]
	if ag.Kind != "custom-gw" || ag.Name != "Custom Gateway" || ag.Status != "ok" || ag.Source != "plugin" || ag.Plan != "Workspace Gateway" {
		t.Fatalf("unexpected plugin AgentQuota header: %+v", ag)
	}
	if ag.UpdatedAt != "2026-12-01T13:52:08Z" {
		t.Fatalf("expected plugin updated_at preserved, got %q", ag.UpdatedAt)
	}
	if ag.LinkURL != "" {
		t.Fatalf("unsafe javascript: link_url must be stripped, got %q", ag.LinkURL)
	}
	if len(ag.Pools) != 2 {
		t.Fatalf("expected 2 pools (shorthand top windows + Model Alpha pool), got %+v", ag.Pools)
	}
	if ag.Pools[0].Group != "" || len(ag.Pools[0].Windows) != 1 || ag.Pools[0].Windows[0].RemainingPct != 65 {
		t.Fatalf("unexpected shorthand window pool: %+v", ag.Pools[0])
	}
	alphaPool := ag.Pools[1]
	if alphaPool.Group != "Model Alpha" || len(alphaPool.Windows) != 1 {
		t.Fatalf("expected no_data window skipped and 1 over window kept, got %+v", alphaPool)
	}
	overWin := alphaPool.Windows[0]
	if overWin.ID != "model-alpha-daily" || overWin.RemainingPct != 0 || !overWin.Over || !overWin.Enforcing || overWin.ResetsAt == nil || *overWin.ResetsAt != "2026-12-01T16:00:00Z" {
		t.Fatalf("unexpected over/enforcing plugin window: %+v", overWin)
	}

	// When plugin status_cmd subsequently fails, previous valid plugin cache is preserved with Stale=true.
	if err := os.WriteFile(flagFile, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	qm.cooldown = 0
	snap2 := qm.Refresh(context.Background())
	if len(snap2.Agents) != 1 || snap2.Agents[0].Status != "ok" || !snap2.Agents[0].Stale || len(snap2.Agents[0].Pools) != 2 {
		t.Fatalf("expected failed plugin probe to preserve cached pools with stale=true, got %+v", snap2.Agents)
	}

	// 4. Cold-start plugin returning quota error (e.g. HTTP 503) preserves error status, note, and safe https link without fabricating 0% pools.
	errDir := filepath.Join(pluginsDir, "err-gw")
	if err := os.MkdirAll(errDir, 0o700); err != nil {
		t.Fatal(err)
	}
	errScript := filepath.Join(errDir, "status.sh")
	errScriptBody := `#!/bin/sh
cat <<'JSON'
{
  "state": "ready",
  "quota": {
    "status": "error",
    "note": "HTTP 503 Service Unavailable",
    "link_text": "控制台 ↗",
    "link_url": "https://console.example.com/quota"
  }
}
JSON
`
	if err := writeExecFile(errScript, []byte(errScriptBody), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(errDir, "plugin.json"), []byte(`{"id":"err-gw","name":"Error Gateway","description":"503 test","kind":"service","version":"1.0.0","status_cmd":["${PLUGIN_DIR}/status.sh"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	qmErr := newQuotaManager(home, calicoDir)
	qmErr.detect = func() []string { return nil }
	qmErr.cacheDir = t.TempDir() // isolated cold start
	snapErr := qmErr.Get(context.Background(), true)
	var foundErr *AgentQuota
	for i := range snapErr.Agents {
		if snapErr.Agents[i].Kind == "err-gw" {
			foundErr = &snapErr.Agents[i]
			break
		}
	}
	if foundErr == nil {
		t.Fatalf("expected err-gw agent in snapshot, got %+v", snapErr.Agents)
	}
	if foundErr.Status != "error" || len(foundErr.Pools) != 0 || foundErr.Note != "HTTP 503 Service Unavailable" || foundErr.LinkURL != "https://console.example.com/quota" || foundErr.LinkText != "控制台 ↗" {
		t.Fatalf("unexpected cold-start error plugin quota: %+v", *foundErr)
	}

	// normalizePluginQuotaPayload normalizes unavailable/timeout/failed without pools into status="error".
	for _, st := range []string{"unavailable", "timeout", "failed", "unreachable"} {
		agNorm, ok := normalizePluginQuotaPayload("gw", "GW", &PluginQuotaPayload{
			Status:   st,
			Note:     "upstream 503",
			LinkText: "Console ↗",
			LinkURL:  "https://console.example.com/usage",
		}, nil, time.Date(2026, 12, 5, 1, 0, 0, 0, time.UTC))
		if !ok || agNorm.Status != "error" || len(agNorm.Pools) != 0 || agNorm.LinkURL != "https://console.example.com/usage" {
			t.Fatalf("status %q normalization mismatch: ok=%v ag=%+v", st, ok, agNorm)
		}
	}
}

type rewriteHostTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt *rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = rt.target.Scheme
	clone.URL.Host = rt.target.Host
	return rt.base.RoundTrip(clone)
}

func TestQuotaMultiMachineAllEndpoint(t *testing.T) {
	var remoteRefreshCalls atomic.Int32
	remoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/quota" && r.Method == http.MethodGet:
			writeJSON(w, http.StatusOK, QuotaSnapshot{
				UpdatedAt: "2026-12-01T13:55:00Z",
				Agents: []AgentQuota{
					{
						Kind: "agy", Name: "Antigravity", Plan: "Pro", Status: "ok", Source: "cli",
						UpdatedAt: "2026-12-01T13:55:00Z",
						Pools:     []QuotaPool{{Group: "Gemini", Windows: []QuotaWindow{{ID: "5h", Label: "5 小时", RemainingPct: 60}}}},
					},
					{
						Kind: "claude", Name: "Claude Code", Plan: "未登录", Status: "degraded", Source: "auth-status",
						UpdatedAt: "2026-12-01T13:55:00Z", Note: "本机 Claude Code 尚未登录",
					},
				},
			})
		case r.URL.Path == "/api/quota/refresh" && r.Method == http.MethodPost:
			remoteRefreshCalls.Add(1)
			writeJSON(w, http.StatusOK, QuotaSnapshot{
				UpdatedAt:          "2026-12-01T13:56:00Z",
				RefreshCooldownSec: 30,
				Agents: []AgentQuota{
					{
						Kind: "agy", Name: "Antigravity", Plan: "Pro", Status: "ok", Source: "cli",
						UpdatedAt: "2026-12-01T13:56:00Z",
						Pools:     []QuotaPool{{Group: "Gemini", Windows: []QuotaWindow{{ID: "5h", Label: "5 小时", RemainingPct: 58}}}},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer remoteSrv.Close()

	remoteURL, err := url.Parse(remoteSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	remoteClient := &http.Client{
		Transport: &rewriteHostTransport{target: remoteURL, base: remoteSrv.Client().Transport},
	}

	home := t.TempDir()
	dataDir := t.TempDir()
	herdr := newHerdr(filepath.Join(home, "missing.sock"), "hub-host", home)
	herdr.attach(&Machine{ID: "remote-mac", Name: "MacBook", Online: true, client: remoteClient})
	herdr.attach(&Machine{ID: "sleep-laptop", Name: "Offline Laptop", Online: false})

	s := &Server{
		herdr:    herdr,
		token:    "test-secret-token",
		home:     home,
		quotaDir: dataDir,
	}
	qm := newQuotaManager(home, dataDir)
	qm.detect = func() []string { return []string{"agy", "codex"} }
	qm.collectors = map[string]quotaCollectorFunc{
		"agy": func(ctx context.Context) AgentQuota {
			return AgentQuota{
				Kind: "agy", Name: "Antigravity", Plan: "Pro", Status: "ok", Source: "cli",
				UpdatedAt: "2026-12-01T13:54:00Z",
				Pools:     []QuotaPool{{Group: "Gemini", Windows: []QuotaWindow{{ID: "5h", Label: "5 小时", RemainingPct: 80}}}},
			}
		},
		"codex": func(ctx context.Context) AgentQuota {
			return AgentQuota{
				Kind: "codex", Name: "Codex", Plan: "Free", Status: "ok", Source: "app-server",
				UpdatedAt: "2026-12-01T13:54:00Z",
				Pools:     []QuotaPool{{Windows: []QuotaWindow{{ID: "30d", Label: "30 天窗口", RemainingPct: 99}}}},
			}
		},
	}
	s.quota = qm
	routes := s.Routes()

	// 1. GET /api/quota?sync=1 (without machine) keeps legacy single-machine shape (no machines array).
	req := httptest.NewRequest(http.MethodGet, "/api/quota?sync=1&model=gemini-4-neon", nil)
	req.Header.Set("Authorization", "Bearer test-secret-token")
	rec := httptest.NewRecorder()
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on local GET /api/quota, got %d", rec.Code)
	}
	var localOnly QuotaSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &localOnly); err != nil {
		t.Fatal(err)
	}
	if len(localOnly.Machines) != 0 || len(localOnly.Agents) != 2 {
		t.Fatalf("expected legacy single-machine snapshot without machines[], got %+v", localOnly)
	}
	if display := localOnly.Agents[0].Display; display == nil || !display.Models["gemini-4-neon"].Scoped {
		t.Fatalf("expected model projection on local GET, got %+v", display)
	}

	// 2. GET /api/quota?machine=all returns both local and online remote grouped without overwriting.
	req = httptest.NewRequest(http.MethodGet, "/api/quota?machine=all&sync=1&model=gemini-4-neon&model=unknown-v1", nil)
	req.Header.Set("Authorization", "Bearer test-secret-token")
	rec = httptest.NewRecorder()
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /api/quota?machine=all, got %d: %s", rec.Code, rec.Body.String())
	}
	var allSnap QuotaSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &allSnap); err != nil {
		t.Fatal(err)
	}
	if len(allSnap.Machines) != 2 {
		t.Fatalf("expected 2 online machines (local + remote-mac, skipping offline), got %d: %+v", len(allSnap.Machines), allSnap.Machines)
	}
	if !allSnap.Machines[0].Local || allSnap.Machines[0].Name != "hub-host" || allSnap.Machines[0].Agents[0].Pools[0].Windows[0].RemainingPct != 80 {
		t.Fatalf("unexpected local machine entry: %+v", allSnap.Machines[0])
	}
	if allSnap.Machines[1].Local || allSnap.Machines[1].Machine != "remote-mac" || allSnap.Machines[1].Name != "MacBook" || allSnap.Machines[1].Agents[0].Pools[0].Windows[0].RemainingPct != 60 {
		t.Fatalf("unexpected remote machine entry: %+v", allSnap.Machines[1])
	}
	// The hub projects both selections even though the node sent only raw pools.
	for _, machine := range allSnap.Machines {
		display := machine.Agents[0].Display
		if display == nil || len(display.Models) != 2 || !display.Models["gemini-4-neon"].Scoped || len(display.Models["unknown-v1"].Windows) != 1 {
			t.Fatalf("machine %q model projections = %+v", machine.Machine, display)
		}
	}

	// 3. GET /api/quota?machine=remote-mac still forwards directly to remote-mac.
	req = httptest.NewRequest(http.MethodGet, "/api/quota?machine=remote-mac", nil)
	req.Header.Set("Authorization", "Bearer test-secret-token")
	rec = httptest.NewRecorder()
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 forwarding ?machine=remote-mac, got %d", rec.Code)
	}
	var forwarded QuotaSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &forwarded); err != nil {
		t.Fatal(err)
	}
	if len(forwarded.Agents) != 2 || forwarded.Agents[0].Pools[0].Windows[0].RemainingPct != 60 {
		t.Fatalf("unexpected forwarded remote snapshot: %+v", forwarded)
	}

	// 4. POST /api/quota/refresh?machine=all fans out refresh to remote node as well.
	req = httptest.NewRequest(http.MethodPost, "/api/quota/refresh?machine=all&model=gemini-4-neon", nil)
	req.Header.Set("Authorization", "Bearer test-secret-token")
	rec = httptest.NewRecorder()
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on POST /api/quota/refresh?machine=all, got %d", rec.Code)
	}
	if remoteRefreshCalls.Load() != 1 {
		t.Fatalf("expected remote /api/quota/refresh invoked once, got %d", remoteRefreshCalls.Load())
	}
	var refreshedAll QuotaSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &refreshedAll); err != nil {
		t.Fatal(err)
	}
	if len(refreshedAll.Machines) != 2 || refreshedAll.Machines[1].Agents[0].Pools[0].Windows[0].RemainingPct != 58 {
		t.Fatalf("expected refreshed remote value 58%%, got %+v", refreshedAll.Machines)
	}
	if display := refreshedAll.Machines[1].Agents[0].Display; display == nil || !display.Models["gemini-4-neon"].Scoped {
		t.Fatalf("expected remote model projection on refresh, got %+v", display)
	}
}

func TestWebQuotaBadgeContracts(t *testing.T) {
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const cssSrc = fs.readFileSync("web/quota.css", "utf8");
const appCssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const jsSrc = fs.readFileSync("web/quota.js", "utf8");
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

// ─── 1. Static Contracts (Zero height increase, zero mobile header bloat, Modern Web Guidance) ───
const sideFootMatch = htmlSrc.match(/<footer class="side-foot">[\s\S]*?<\/footer>/);
assert.ok(sideFootMatch, ".side-foot must exist");
assert.ok(!sideFootMatch[0].includes("quota-foot-btn"), "must NOT add extra 32px text row in .side-foot (pure icon inside .sf-acts only)");
assert.ok(sideFootMatch[0].includes('id="nav-quota"') && sideFootMatch[0].includes('class="icon-btn sf-btn sf-quota-btn"'), "pure icon button #nav-quota must live inside .sf-acts");
assert.ok(cssSrc.includes(".sf-quota-btn[hidden]") && cssSrc.includes(".sr-quota-btn[hidden]"), "web/quota.css must explicitly hide footer/rail quota triggers when [hidden]");

const railFootMatch = htmlSrc.match(/<div class="sr-foot">[\s\S]*?<\/div>\s*<\/nav>/);
assert.ok(railFootMatch && railFootMatch[0].includes('id="rail-quota"'), "pure icon button #rail-quota must live in 54px .sr-foot");

const calicoHeadMatch = htmlSrc.match(/<section class="view" id="v-calico"[\s\S]*?<\/header>/);
assert.ok(calicoHeadMatch, "#v-calico header must exist");
assert.ok(!calicoHeadMatch[0].includes("mob-quota-chip"), "mobile main chat header must have ZERO extra chips (#t14082)");
assert.ok(!calicoHeadMatch[0].includes('id="calico-menu-btn"'), "topbar ⋯ menu must be removed in minimal header");
assert.ok(jsSrc.includes("#chp-quota-sub"), "quota.js updates secondary quota label inside #calico-head-pop maintenance fold");

assert.ok(htmlSrc.includes('id="quota-scrim"') && htmlSrc.includes('popover="manual"'), "top-layer mobile quota scrim with popover=manual must exist");
assert.ok(htmlSrc.indexOf('id="quota-scrim"') < htmlSrc.indexOf('id="quota-popover"'), "#quota-scrim must precede #quota-popover in web/index.html");
assert.ok(htmlSrc.includes('id="quota-popover"') && htmlSrc.includes('popover="auto"'), "native popover=auto container must exist");
assert.ok(!htmlSrc.includes("/quota.css") && !htmlSrc.includes("/quota.js"), "quota.css and quota.js load after the first screen (ensureQuotaLoaded)");

// #t16489/#t16491: the two q-ring corner badge dots (#nav-quota-dot /
// #rail-quota-dot) were redundant double encoding — the q-ring itself changes
// color by remaining quota. They must be gone from markup, logic and quota CSS;
// the rail badges still serve the navigation dots and the mobile
// ⋯ dot remains the only mobile low-quota signal.
assert.ok(!htmlSrc.includes('id="nav-quota-dot"'), "#nav-quota-dot corner badge must be removed from web/index.html");
assert.ok(!htmlSrc.includes('id="rail-quota-dot"'), "#rail-quota-dot corner badge must be removed from web/index.html");
assert.ok(!jsSrc.includes("nav-quota-dot") && !jsSrc.includes("rail-quota-dot"), "web/quota.js must no longer read or write the removed quota corner dots");
assert.ok(!cssSrc.includes("sf-quota-btn .sf-badge-dot") && !cssSrc.includes("sr-quota-btn .sr-badge-dot"), "web/quota.css must drop the quota-specific corner-dot rules");
assert.ok(appCssSrc.includes(".sr-badge-dot {"), "rail badge dots must remain styled");
assert.ok(htmlSrc.includes('id="gp-badge"') && htmlSrc.includes('id="rail-calico-dot"'), "global and chat badges must remain");

// Mobile scrim pure-GPU opacity & zero-click-through CSS contracts
const scrimRuleMatch = cssSrc.match(/\.quota-scrim\s*\{[^}]*\}/);
assert.ok(scrimRuleMatch, ".quota-scrim rule must exist in web/quota.css");
assert.ok(
  cssSrc.includes(".quota-scrim:is(:popover-open, .\\:popover-open)") &&
    cssSrc.includes("pointer-events: auto;") &&
    scrimRuleMatch[0].includes("touch-action: none;"),
  ".quota-scrim must absorb pointer/touch events",
);
assert.ok(
  scrimRuleMatch[0].includes("transition-property: opacity, display, overlay;") &&
    scrimRuleMatch[0].includes("backdrop-filter: none;") &&
    !/blur\(/i.test(scrimRuleMatch[0]),
  ".quota-scrim must animate pure GPU opacity with zero backdrop-filter blur",
);
assert.ok(!cssSrc.includes("#quota-popover.is-sheet:is(:popover-open, .\\:popover-open)::backdrop"), "mobile sheet must render dimming via blocking #quota-scrim instead of non-modal ::backdrop");

// Modern Web Guidance checks
assert.ok(appCssSrc.includes("@property --q-val"), "ring animation must register @property --q-val");
assert.ok(cssSrc.includes("background-clip: border-area") && cssSrc.includes("@supports not (background-clip: border-area)"), "ring must use border-area with mask-image fallback");
assert.ok(cssSrc.includes("forced-colors: active") && cssSrc.includes("forced-color-adjust: none"), "ring must support forced-colors mode");
assert.ok(cssSrc.includes("@supports (position-area: block-start)"), "anchor positioning inset:auto must be gated inside @supports");
assert.ok(cssSrc.includes("transition-behavior: allow-discrete") && cssSrc.includes("overlay") && cssSrc.includes("@starting-style"), "top-layer popover must use allow-discrete + overlay + @starting-style");
assert.ok(cssSrc.includes("progress.q-ring::-webkit-progress-value") && cssSrc.includes("progress.q-ring::-moz-progress-bar"), "progress ring pseudo-elements must be styled separately");
assert.ok(!cssSrc.includes("::-webkit-progress-value,") && !cssSrc.includes("::-moz-progress-bar,"), "never group -webkit- and -moz- progress pseudo-elements");
const quotaPopTag = (htmlSrc.match(/<div[^>]*id="quota-popover"[^>]*>/) || [""])[0];
const navQuotaTag = (htmlSrc.match(/<button[^>]*id="nav-quota"[^>]*>/) || [""])[0];
const railQuotaTag = (htmlSrc.match(/<button[^>]*id="rail-quota"[^>]*>/) || [""])[0];
for (const tag of [quotaPopTag, navQuotaTag, railQuotaTag]) {
  assert.ok(tag && !tag.includes('role="menu"') && !tag.includes('aria-haspopup="menu"'), "quota popover trigger/panel must not falsely claim ARIA menu semantics: " + tag);
}

// Minimal bridge in app.js
assert.ok(appSrc.includes('ev.addEventListener("quota"'), "app.js must bridge SSE quota event");
assert.ok((appSrc.match(/^      startQuota\(\);$/gm) || []).length === 2, "app.js must start the quota module on boot");
assert.ok(appSrc.includes('getContext: resolveActiveQuotaContext') && appSrc.includes('window.__calicoQuota?.onContextChange?.()'), "app.js must bridge active agent/model context to quota module");

// i18n bilingual parity for quota keys
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
for (const k of [
  "quota.activeMinTag",
  "quota.minTag",
  "quota.unavailableHeadline",
  "quota.unavailableShort",
  "quota.activeUnavailable",
  "quota.activeResetDue",
  "quota.resetDueShort",
  "quota.noRollingShort",
  "quota.noRollingFallback",
  "quota.activeNoQuota",
  "quota.fetchFailDetail",
  "quota.fallbackShort",
  "quota.fallbackTag",
  "quota.fallbackWorkerTag",
  "quota.fallbackShowing",
  "quota.fallbackLow",
  "quota.fallbackExhausted",
  "quota.fallbackWorkerShowing",
  "quota.fallbackWorkerLow",
]) {
  const count = i18nSrc.split('"' + k + '":').length - 1;
  assert.strictEqual(count, 2, "i18n.js must define both zh and en for " + k);
}
assert.ok(!/"quota\.[^"]+":\s*"无额度"/.test(i18nSrc), "quota i18n must never label unavailable/non-rolling states as 无额度");
assert.ok(!/"quota\.[^"]+":\s*"No quota"/.test(i18nSrc), "quota i18n must never label unavailable/non-rolling states as No quota");

// ─── 2. Runtime VM Tests for web/quota.js ───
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
function makeEl(id = "") {
  const listeners = new Map(), attrs = new Map(), styles = new Map();
  let popOpen = false;
  const el = {
    id, textContent: "", innerHTML: "", title: "", hidden: false, disabled: false,
    classList: makeClassList(),
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      left: "", right: "", top: "", bottom: "",
    },
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    dispatch(type, ev = {}) {
      const e = { type, target: el, stopPropagation() {}, preventDefault() {}, ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
    },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    matches(sel) { return sel === ":popover-open" ? popOpen : false; },
    showPopover() { popOpen = true; el.dispatch("toggle", { newState: "open" }); },
    hidePopover() { popOpen = false; el.dispatch("toggle", { newState: "closed" }); },
    getBoundingClientRect() { return { left: 160, right: 192, top: 840, bottom: 872, width: 32, height: 32 }; },
    focus() {},
    contains() { return false; },
  };
  return el;
}
const els = new Map();
const getEl = (sel) => { if (!els.has(sel)) els.set(sel, makeEl(sel)); return els.get(sel); };
let narrowMode = false;
const docListeners = new Map();
const doc = {
  querySelector: (sel) => getEl(sel),
  querySelectorAll: () => [],
  createElement: (t) => makeEl(t),
  body: { append() {} },
  addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, []); docListeners.get(t).push(fn); },
  dispatch(type, ev = {}) {
    const e = { type, target: null, stopPropagation() {}, preventDefault() {}, ...ev };
    for (const fn of [...(docListeners.get(type) || [])]) fn(e);
  },
};
const nowMs = Date.parse("2026-11-28T10:00:00Z");
class FixedDate extends Date {
  constructor(...args) { super(...(args.length ? args : [nowMs])); }
  static now() { return nowMs; }
}
const winListeners = new Map();
const ctx = {
  console, Math, Date: FixedDate, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, Promise,
  setInterval: () => 1, clearInterval() {}, setTimeout: (fn) => { fn(); return 1; }, clearTimeout() {},
  CSS: { supports: (q) => q === "position-area: block-start" },
  matchMedia: () => ({ matches: narrowMode }),
  document: doc,
};
ctx.window = {
  innerWidth: 1440, innerHeight: 900,
  addEventListener(t, fn) { if (!winListeners.has(t)) winListeners.set(t, []); winListeners.get(t).push(fn); },
  dispatch(type, ev = {}) {
    const e = { type, ...ev };
    for (const fn of [...(winListeners.get(type) || [])]) fn(e);
  },
};
vm.createContext(ctx);
vm.runInContext(jsSrc, ctx);

const Q = ctx.window.__calicoQuota;
assert.ok(Q, "window.__calicoQuota must be registered");

const normalSnap = {
  updated_at: "2026-11-28T09:58:00Z",
  agents: [
    { kind: "agy", name: "Antigravity", plan: "Pro", status: "ok", pools: [
      { group: "Gemini", windows: [
        { id: "5h", label: "5 小时", remaining_pct: 88, resets_at: "2026-11-28T12:30:00Z" },
        { id: "weekly", label: "周额度", remaining_pct: 78, resets_at: "2026-12-03T10:00:00Z" },
      ]},
      { group: "Claude / GPT", compact_full: true, windows: [{ id: "5h", label: "5 小时", remaining_pct: 100 }] },
    ]},
    { kind: "codex", name: "Codex", plan: "Plus", status: "ok", pools: [
      { group: "", windows: [{ id: "5h", label: "5 小时窗口", remaining_pct: 62, resets_at: "2026-11-28T13:15:00Z" }] },
    ]},
    { kind: "claude", name: "Claude Code", plan: "Max", status: "optin", note: "按对话被动同步 · 未开启状态行采集" },
    { kind: "cursor", name: "Cursor", plan: "CLI 已登录", status: "external", note: "CLI 未开放实时额度接口", link_text: "控制台 ↗", link_url: "https://cursor.com/settings" },
  ],
};

// Pure helper assertions
const sumNorm = Q.summarizeQuota(normalSnap, nowMs);
assert.strictEqual(sumNorm.level, "normal");
assert.strictEqual(sumNorm.min, 62);
assert.strictEqual(sumNorm.tooltip, "订阅额度 · agy 78% · codex 62%");
assert.strictEqual(Q.formatResetCountdown("2026-11-28T12:30:00Z", 88, nowMs), "2h 30m 后重置");
assert.strictEqual(Q.formatResetCountdown("2026-11-28T09:00:00Z", 10, nowMs), "已到重置点，待刷新");
assert.strictEqual(Q.formatUpdatedAgo("2026-11-28T09:58:00Z", nowMs), "2 分钟前");

// Init & normal state UI checks (quiet grayscale ring; the redundant corner dots are gone)
const calls = [];
Q.init({
  api: async (path, opts) => {
    calls.push({ path, method: opts?.method || "GET" });
    if (path.startsWith("/api/quota/refresh")) return { ...normalSnap, updated_at: "2026-11-28T10:00:00Z", refresh_cooldown_sec: 30 };
    return normalSnap;
  },
  toast() {},
});
assert.ok(calls.some((c) => c.path === "/api/quota"), "init must fetch local-only /api/quota by default");
assert.ok(!calls.some((c) => c.path.includes("machine=all")), "init must not eagerly fan out ?machine=all on local boot");
Q.onEvent(normalSnap);
assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-low"), false);
assert.strictEqual(getEl("#rail-quota-ring").classList.contains("is-low"), false);
assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "62");
assert.strictEqual(getEl("#nav-quota").title, "订阅额度 · agy 78% · codex 62%");
assert.strictEqual(getEl("#chp-quota-sub").textContent, "codex 62%", "global view maintenance fold quota subtitle must explicitly label engine name");

// Low quota (<20%) turns both q-rings amber.
const lowSnap = {
  updated_at: "2026-11-28T09:59:00Z",
  agents: [
    { kind: "agy", name: "Antigravity", status: "ok", pools: [
      { group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 14, resets_at: "2026-11-28T11:00:00Z" }] },
    ]},
  ],
};
Q.onEvent(lowSnap);
assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-low"), true);
assert.strictEqual(getEl("#rail-quota-ring").classList.contains("is-low"), true);
assert.strictEqual(getEl("#chp-quota-sub").textContent, "最低 agy 14%", "global view low-quota subtitle must explicitly label engine name");

// Open desktop popover from #nav-quota -> anchored upward (pos-anchor-full)
Q.onEvent(normalSnap);
narrowMode = false;
Q.open(getEl("#nav-quota"));
const pop = getEl("#quota-popover");
assert.strictEqual(pop.matches(":popover-open"), true);
assert.strictEqual(pop.classList.contains("pos-anchor-full"), true);
assert.ok(getEl("#qp-body").innerHTML.includes("<b>Antigravity</b><small>Claude / GPT</small>"), "a compact full pool still gets its own entry");
assert.ok(getEl("#qp-body").innerHTML.includes("https://cursor.com/settings"));

// Open from 54px rail -> anchored rightward (pos-anchor-rail)
Q.open(getEl("#rail-quota"));
assert.strictEqual(pop.classList.contains("pos-anchor-rail"), true);

// Open on mobile -> bottom sheet (is-sheet)
narrowMode = true;
Q.open(getEl("#nav-quota"));
assert.strictEqual(pop.classList.contains("is-sheet"), true);

// XSS / javascript: link URL guard
Q.onEvent({
  updated_at: "2026-11-28T10:00:00Z",
  agents: [{ kind: "cursor", name: "<img src=x onerror=1>", status: "external", note: "<b>test</b>", link_text: "bad", link_url: "javascript:alert(1)" }],
});
const htmlOut = getEl("#qp-body").innerHTML;
assert.ok(!htmlOut.includes("javascript:alert"), "unsafe link_url must be rejected");
assert.ok(!htmlOut.includes("<img src=x"), "agent name must be HTML escaped");

const quotaRef = (pool, window = 0) => ({ pool, window });
const quotaModel = (pool, window = 0, scoped = true) => ({ windows: [quotaRef(pool, window)], scoped });

// ─── 3. Model-Aware Bottleneck Selection & Live Switching Regressions ───
const multiSnap = {
  updated_at: "2026-11-28T09:59:00Z",
  agents: [
    {
      kind: "agy", name: "Antigravity", plan: "Pro", status: "ok",
      display: { model_scoped: true, default: [quotaRef(0, 1)], models: {
        "gemini-4-neon-xhigh": quotaModel(0, 1),
        "claude-opus-5-5-medium": quotaModel(1),
        "claude-opus-5-5-high": quotaModel(1),
        "gpt-oss-120b-medium": quotaModel(1),
        "experimental-v1-high": quotaModel(0, 1, false),
      } },
      pools: [
        {
          group: "Gemini",
          windows: [
            { id: "5h", label: "5 小时", remaining_pct: 86, resets_at: "2026-11-28T12:30:00Z" },
            { id: "weekly", label: "周额度", remaining_pct: 39, resets_at: "2026-12-03T10:00:00Z" },
          ],
        },
        {
          group: "Claude / GPT", compact_full: true,
          windows: [
            { id: "5h", label: "5 小时", remaining_pct: 100 },
            { id: "weekly", label: "周额度", remaining_pct: 100 },
          ],
        },
      ],
    },
    {
      kind: "codex", name: "Codex", plan: "Plus", status: "ok",
      display: { model_scoped: true, default: [quotaRef(0, 1)], models: {
        "gpt-5.3-codex-spark": quotaModel(1), "gpt-5.4": quotaModel(0, 1, false),
      } },
      pools: [
        {
          group: "",
          windows: [
            { id: "5h", label: "5 小时窗口", remaining_pct: 72, resets_at: "2026-11-28T13:15:00Z" },
            { id: "weekly", label: "周额度", remaining_pct: 55, resets_at: "2026-12-02T10:00:00Z" },
          ],
        },
        {
          group: "GPT-5.3-Codex-Spark",
          models: ["gpt-5.3-codex-spark"],
          windows: [
            { id: "5h", label: "5 小时窗口", remaining_pct: 8, resets_at: "2026-11-28T11:30:00Z" },
            { id: "weekly", label: "周额度", remaining_pct: 90, resets_at: "2026-12-02T10:00:00Z" },
          ],
        },
      ],
    },
    {
      kind: "claude", name: "Claude Code", plan: "Max", status: "ok",
      pools: [
        {
          group: "",
          windows: [
            { id: "5h", label: "5 小时窗口", remaining_pct: 10, resets_at: "2026-11-28T12:00:00Z" },
            { id: "weekly", label: "7 天窗口", remaining_pct: 80, resets_at: "2026-12-04T10:00:00Z" },
          ],
        },
      ],
    },
  ],
};

// 3a. Antigravity Gemini model (with -xhigh effort suffix) picks Gemini min(86, 39) = 39%, ignoring codex 8% and claude 10%
const sumAgyGem = Q.summarizeQuota(multiSnap, nowMs, { kind: "antigravity", model: "gemini-4-neon-xhigh" });
assert.strictEqual(sumAgyGem.min, 39);
assert.strictEqual(sumAgyGem.level, "normal");
assert.strictEqual(sumAgyGem.scope, "model");
assert.strictEqual(sumAgyGem.bottleneck.kind, "agy");
assert.strictEqual(sumAgyGem.bottleneck.poolIndex, 0);
assert.strictEqual(sumAgyGem.bottleneck.winIndex, 1);
assert.ok(sumAgyGem.tooltip.includes("agy") && sumAgyGem.tooltip.includes("Gemini") && sumAgyGem.tooltip.includes("39%"));

// 3b. Antigravity Claude/GPT model (with -medium suffix) picks Claude / GPT pool = 100%
const sumAgyClaude = Q.summarizeQuota(multiSnap, nowMs, { kind: "agy", model: "claude-opus-5-5-medium" });
assert.strictEqual(sumAgyClaude.min, 100);
assert.strictEqual(sumAgyClaude.level, "normal");
assert.strictEqual(sumAgyClaude.scope, "model");
assert.strictEqual(sumAgyClaude.bottleneck.poolIndex, 1);
assert.strictEqual(sumAgyClaude.bottleneck.compact, true);

const sumAgyGpt = Q.summarizeQuota(multiSnap, nowMs, { kind: "agy", model: "gpt-oss-120b-medium" });
assert.strictEqual(sumAgyGpt.min, 100);
assert.strictEqual(sumAgyGpt.bottleneck.poolIndex, 1);

// 3c. Per-model pools: exact / effort-stripped / same-series prefix / token subset matching
const perModelSnap = {
  updated_at: "2026-11-28T09:59:00Z",
  agents: [
    {
      kind: "agy", name: "Antigravity", status: "ok",
      display: { model_scoped: true, default: [quotaRef(0, 1)], models: {
        "gemini-4-neon-xhigh": quotaModel(0, 1),
        "gemini-4-carbon-high": quotaModel(1, 1),
        "gemini-3.8-flash-low": quotaModel(2),
        "claude-4.6-opus-max": quotaModel(3),
      } },
      pools: [
        { group: "Gemini 4 Neon", windows: [{ id: "5h", label: "5 小时", remaining_pct: 60 }, { id: "weekly", label: "周额度", remaining_pct: 18 }] },
        { group: "Gemini 4", windows: [{ id: "5h", label: "5 小时", remaining_pct: 75 }, { id: "weekly", label: "周额度", remaining_pct: 70 }] },
        { group: "Gemini 3.8 Flash", windows: [{ id: "5h", label: "5 小时", remaining_pct: 95 }] },
        { group: "Claude Opus", windows: [{ id: "5h", label: "5 小时", remaining_pct: 42 }] },
      ],
    },
  ],
};
const mNeon = Q.summarizeQuota(perModelSnap, nowMs, { kind: "agy", model: "gemini-4-neon-xhigh" });
assert.strictEqual(mNeon.min, 18, "effort-stripped exact match Gemini 4 Neon must beat broader Gemini 4");
assert.strictEqual(mNeon.level, "low");
assert.strictEqual(mNeon.bottleneck.poolIndex, 0);
assert.strictEqual(mNeon.bottleneck.winIndex, 1);

const mCarbon = Q.summarizeQuota(perModelSnap, nowMs, { kind: "agy", model: "gemini-4-carbon-high" });
assert.strictEqual(mCarbon.min, 70, "same-series prefix must match Gemini 4");
assert.strictEqual(mCarbon.bottleneck.poolIndex, 1);

const mFlash = Q.summarizeQuota(perModelSnap, nowMs, { kind: "agy", model: "gemini-3.8-flash-low" });
assert.strictEqual(mFlash.min, 95, "dot/dash normalized exact match must match Gemini 3.8 Flash");
assert.strictEqual(mFlash.bottleneck.poolIndex, 2);

const mOpus = Q.summarizeQuota(perModelSnap, nowMs, { kind: "agy", model: "claude-4.6-opus-max" });
assert.strictEqual(mOpus.min, 42, "token subset match must match Claude Opus");
assert.strictEqual(mOpus.bottleneck.poolIndex, 3);

// 3d. Unknown model under active agent falls back to min across all valid pools of that agent
const mUnknown = Q.summarizeQuota(multiSnap, nowMs, { kind: "agy", model: "experimental-v1-high" });
assert.strictEqual(mUnknown.min, 39, "unmatched model must fall back to current agent's all pools min (not codex/claude)");
assert.strictEqual(mUnknown.scope, "agent");
assert.strictEqual(mUnknown.bottleneck.kind, "agy");

// 3e. Claude 5h + 7d multi-window: short-window bottleneck 10% must NOT be masked by 7d 80%
const sumClaude = Q.summarizeQuota(multiSnap, nowMs, { kind: "claude", model: "sonnet" });
assert.strictEqual(sumClaude.min, 10);
assert.strictEqual(sumClaude.level, "low");
assert.strictEqual(sumClaude.bottleneck.kind, "claude");
assert.strictEqual(sumClaude.bottleneck.winIndex, 0);

// 3f. Mixed unscoped 5h + model-scoped 7d windows in one pool
const mixedClaudeSnap = {
  updated_at: "2026-11-28T09:59:00Z",
  agents: [{
    kind: "claude", name: "Claude Code", status: "ok",
    display: { model_scoped: true, default: [quotaRef(0, 1)], models: {
      sonnet: quotaModel(0, 1), "claude-opus-4-6": quotaModel(0),
    } },
    pools: [{
      group: "",
      windows: [
        { id: "5h", label: "5 小时窗口", remaining_pct: 45 },
        { id: "7d-sonnet", label: "Sonnet 7 天", remaining_pct: 15 },
        { id: "7d-opus", label: "Opus 7 天", remaining_pct: 90 },
      ],
    }],
  }],
};
assert.strictEqual(Q.summarizeQuota(mixedClaudeSnap, nowMs, { kind: "claude", model: "sonnet" }).min, 15);
assert.strictEqual(Q.summarizeQuota(mixedClaudeSnap, nowMs, { kind: "claude", model: "claude-opus-4-6" }).min, 45);

// 3g. Codex default pool vs model-specific pool
const sumCodexSpark = Q.summarizeQuota(multiSnap, nowMs, { kind: "codex", model: "gpt-5.3-codex-spark" });
assert.strictEqual(sumCodexSpark.min, 8);
assert.strictEqual(sumCodexSpark.level, "low");
assert.strictEqual(sumCodexSpark.bottleneck.poolIndex, 1);

const sumCodexMain = Q.summarizeQuota(multiSnap, nowMs, { kind: "codex", model: "gpt-5.4" });
assert.strictEqual(sumCodexMain.min, 55, "non-spark codex model must use default codex pool min(72, 55)=55, not spark 8%");
assert.strictEqual(sumCodexMain.level, "normal");
assert.strictEqual(sumCodexMain.bottleneck.poolIndex, 0);
assert.strictEqual(sumCodexMain.bottleneck.winIndex, 1);

// 3h. Fallback when active agent has no numeric quota but other connected engines do:
// picks the healthiest available engine (highest remaining_pct: agy 78% > codex 62%) and clearly discloses both.
const sumFallbackOptin = Q.summarizeQuota(normalSnap, nowMs, { kind: "claude", model: "sonnet" });
assert.strictEqual(sumFallbackOptin.known, true, "optin active agent must fall back to valid connected engine when available");
assert.strictEqual(sumFallbackOptin.fallback, true);
assert.strictEqual(sumFallbackOptin.fallbackKind, "agy");
assert.strictEqual(sumFallbackOptin.min, 78);
assert.strictEqual(sumFallbackOptin.level, "normal");
assert.strictEqual(sumFallbackOptin.scope, "fallback");
assert.strictEqual(sumFallbackOptin.bottleneck.kind, "agy");
assert.strictEqual(sumFallbackOptin.shortLabel, "兜底 agy 78%");
assert.ok(sumFallbackOptin.tooltip.includes("Claude Code") && sumFallbackOptin.tooltip.includes("兜底展示") && sumFallbackOptin.tooltip.includes("agy") && sumFallbackOptin.tooltip.includes("78%"));

const sumFallbackUntracked = Q.summarizeQuota(normalSnap, nowMs, { kind: "doubao", model: "Auto" });
assert.strictEqual(sumFallbackUntracked.known, true, "untracked active agent must fall back to valid connected engine when available");
assert.strictEqual(sumFallbackUntracked.fallback, true);
assert.strictEqual(sumFallbackUntracked.fallbackKind, "agy");
assert.strictEqual(sumFallbackUntracked.min, 78);
assert.strictEqual(sumFallbackUntracked.level, "normal");
assert.strictEqual(sumFallbackUntracked.scope, "fallback");
assert.strictEqual(sumFallbackUntracked.shortLabel, "兜底 agy 78%");
assert.ok(sumFallbackUntracked.tooltip.includes("doubao") && sumFallbackUntracked.tooltip.includes("未接入额度") && sumFallbackUntracked.tooltip.includes("兜底展示") && sumFallbackUntracked.tooltip.includes("agy") && sumFallbackUntracked.tooltip.includes("78%"));

// When NO engine has any valid numeric quota, stay unknown/unavailable and hide the empty ring
const noNumericSnap = {
  updated_at: "2026-11-28T09:58:00Z",
  agents: [
    { kind: "claude", name: "Claude Code", plan: "Max", status: "optin", note: "按对话被动同步 · 未开启状态行采集" },
    { kind: "cursor", name: "Cursor", plan: "CLI 已登录", status: "external", note: "CLI 未开放实时额度接口" },
  ],
};
const sumNoneOptin = Q.summarizeQuota(noNumericSnap, nowMs, { kind: "claude", model: "sonnet" });
assert.strictEqual(sumNoneOptin.known, false);
assert.strictEqual(sumNoneOptin.fallback, false);
assert.strictEqual(sumNoneOptin.min, null);
assert.strictEqual(sumNoneOptin.level, "unknown");
assert.strictEqual(sumNoneOptin.scope, "unavailable");
assert.strictEqual(sumNoneOptin.bottleneck, null);
const sumNoneUntracked = Q.summarizeQuota(noNumericSnap, nowMs, { kind: "doubao", model: "Auto" });
assert.strictEqual(sumNoneUntracked.known, false);
assert.strictEqual(sumNoneUntracked.fallback, false);
assert.strictEqual(sumNoneUntracked.shortLabel, "未接入");

// 3i. Live switching via setContext / onContextChange updates ring and open popover highlight immediately
narrowMode = false;
Q.onEvent(multiSnap);
Q.close();
Q.open(getEl("#nav-quota"));
assert.strictEqual(pop.matches(":popover-open"), true, "popover must be open for live switching test");
Q.setContext({ kind: "agy", model: "gemini-4-neon-xhigh", source: "router" });
assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "39");
assert.ok(getEl("#qp-body").innerHTML.includes("<small>Gemini · 当前最低</small>"), "popover must label the active bottleneck pool");
const bnLabel = () => (/<span class="cq-lbl is-bn" data-quota-bottleneck="true" title="([^"]+)"/.exec(getEl("#qp-body").innerHTML) || [])[1];
assert.strictEqual(bnLabel(), "周额度", "popover must mark the exact bottleneck window");

// One Codex entry holds both pools; switching models moves the marked window.
Q.setContext({ kind: "codex", model: "gpt-5.4", source: "router" });
assert.strictEqual(bnLabel(), "周额度");
Q.setContext({ kind: "codex", model: "gpt-5.3-codex-spark", source: "router" });
assert.strictEqual(bnLabel(), "GPT-5.3-Codex-Spark · 5 小时窗口");

// Switch to Claude (5h = 10% -> amber ring turns on, bottleneck shifts to Claude 5h)
Q.setContext({ kind: "claude", model: "sonnet", source: "dispatch" });
assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "10");
assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-low"), true);
assert.strictEqual(getEl("#chp-quota-sub").textContent, "最低 10%");

// Switch to Antigravity Claude/GPT model (compact_full 100% -> warning clears, compact pool highlighted)
Q.setContext({ kind: "agy", model: "claude-opus-5-5-high", source: "dispatch" });
assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "100");
assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-low"), false);
assert.ok(getEl("#qp-body").innerHTML.includes("<small>Claude / GPT · 当前最低</small>"), "matched compact_full pool must be highlighted");

// Expired window inside matched pool is ignored
const expiredSnap = {
  updated_at: "2026-11-28T09:59:00Z",
  agents: [{
    kind: "agy", name: "Antigravity", status: "ok",
      display: { model_scoped: true, default: [quotaRef(0, 1)], models: {
        "gemini-4-neon-high": { scoped: true, windows: [quotaRef(0), quotaRef(0, 1)] },
      } },
    pools: [{
      group: "Gemini",
      windows: [
        { id: "5h", label: "5 小时", remaining_pct: 0, resets_at: "2026-11-28T09:30:00Z" },
        { id: "weekly", label: "周额度", remaining_pct: 48, resets_at: "2026-12-03T10:00:00Z" },
      ],
    }],
  }],
};
const sumExp = Q.summarizeQuota(expiredSnap, nowMs, { kind: "agy", model: "gemini-4-neon-high" });
assert.strictEqual(sumExp.min, 48, "expired 0% window must be skipped");

// ─── 4. Native popover="auto" Light-Dismiss + Click Toggle Race Regressions ───
const navBtn = getEl("#nav-quota");
const railBtn = getEl("#rail-quota");
const outsideEl = makeEl("#chat-area");
narrowMode = false;
Q.onEvent(normalSnap);
Q.close();

// Helper simulating browser native light-dismiss sequence on pointer click:
// pointerdown (popover still open) -> browser light-dismiss hides popover -> pointerup -> click
function pointerClick(btn, pointerType = "mouse") {
  btn.dispatch("pointerdown", { pointerType, button: 0, isPrimary: true, target: btn });
  if (pop.matches(":popover-open")) pop.hidePopover();
  doc.dispatch("pointerup", { pointerType, button: 0, target: btn });
  btn.dispatch("click", { detail: 1, target: btn });
}

// 4a. #nav-quota desktop mouse: click opens -> click again cleanly closes (no flash/reopen) -> click again opens
pointerClick(navBtn, "mouse");
assert.strictEqual(pop.matches(":popover-open"), true, "#nav-quota first click must open popover");
assert.strictEqual(navBtn.getAttribute("aria-expanded"), "true");

pointerClick(navBtn, "mouse");
assert.strictEqual(pop.matches(":popover-open"), false, "#nav-quota second click after native light-dismiss must stay closed");
assert.strictEqual(navBtn.getAttribute("aria-expanded"), "false");

pointerClick(navBtn, "mouse");
assert.strictEqual(pop.matches(":popover-open"), true, "#nav-quota third click must reopen cleanly");

// 4b. Clicking the other trigger (#rail-quota) while #nav-quota opened it must switch cleanly to #rail-quota
pointerClick(railBtn, "touch");
assert.strictEqual(pop.matches(":popover-open"), true, "clicking #rail-quota while open on #nav-quota must switch anchor and stay open");
assert.strictEqual(pop.classList.contains("pos-anchor-rail"), true);
assert.strictEqual(railBtn.getAttribute("aria-expanded"), "true");
assert.strictEqual(navBtn.getAttribute("aria-expanded"), "false");

// 4c. Tapping #rail-quota again (touch / iPad) closes cleanly without reopening
pointerClick(railBtn, "touch");
assert.strictEqual(pop.matches(":popover-open"), false, "#rail-quota second tap after native light-dismiss must stay closed");
assert.strictEqual(railBtn.getAttribute("aria-expanded"), "false");

// 4d. Keyboard Enter / Space (no pointerdown) toggles cleanly on both triggers
navBtn.dispatch("keydown", { key: "Enter" });
navBtn.dispatch("click", { detail: 0 });
assert.strictEqual(pop.matches(":popover-open"), true, "Enter on #nav-quota must open");
navBtn.dispatch("keydown", { key: "Enter" });
navBtn.dispatch("click", { detail: 0 });
assert.strictEqual(pop.matches(":popover-open"), false, "Enter again on #nav-quota must close");

railBtn.dispatch("keydown", { key: " " });
railBtn.dispatch("click", { detail: 0 });
assert.strictEqual(pop.matches(":popover-open"), true, "Space on #rail-quota must open");
railBtn.dispatch("keydown", { key: " " });
railBtn.dispatch("click", { detail: 0 });
assert.strictEqual(pop.matches(":popover-open"), false, "Space again on #rail-quota must close");

// 4e. Abandoned pointerdown (drag-off, pointercancel, right-click, window blur) must not swallow next open
pointerClick(navBtn, "mouse");
assert.strictEqual(pop.matches(":popover-open"), true);
navBtn.dispatch("pointerdown", { pointerType: "mouse", button: 0, isPrimary: true, target: navBtn });
pop.hidePopover();
doc.dispatch("pointerup", { pointerType: "mouse", button: 0, target: outsideEl });
// Next keyboard activation without pointerdown must open immediately
navBtn.dispatch("keydown", { key: "Enter" });
navBtn.dispatch("click", { detail: 0 });
assert.strictEqual(pop.matches(":popover-open"), true, "dragged-off pointerdown must not leave stale close intent");

// pointercancel clears pending close intent
navBtn.dispatch("pointerdown", { pointerType: "touch", isPrimary: true, target: navBtn });
pop.hidePopover();
doc.dispatch("pointercancel", {});
navBtn.dispatch("click", { detail: 0 });
assert.strictEqual(pop.matches(":popover-open"), true, "pointercancel must clear pending close intent");

// right-click does not arm close intent
navBtn.dispatch("pointerdown", { pointerType: "mouse", button: 2, isPrimary: true, target: navBtn });
pop.hidePopover();
navBtn.dispatch("click", { detail: 0 });
assert.strictEqual(pop.matches(":popover-open"), true, "right-click pointerdown must not arm close intent");

// window blur clears pending close intent
navBtn.dispatch("pointerdown", { pointerType: "mouse", button: 0, isPrimary: true, target: navBtn });
pop.hidePopover();
ctx.window.dispatch("blur", {});
navBtn.dispatch("click", { detail: 0 });
assert.strictEqual(pop.matches(":popover-open"), true, "window blur must clear pending close intent");

// 4f. Outside click light-dismiss followed by clicking trigger reopens cleanly
pop.hidePopover();
assert.strictEqual(pop.matches(":popover-open"), false);
pointerClick(navBtn, "mouse");
assert.strictEqual(pop.matches(":popover-open"), true, "click after outside light-dismiss must reopen");

// 4g. Fallback browser (no native light-dismiss between pointerdown and click) still closes cleanly
navBtn.dispatch("pointerdown", { pointerType: "mouse", button: 0, isPrimary: true, target: navBtn });
navBtn.dispatch("click", { detail: 1, target: navBtn });
assert.strictEqual(pop.matches(":popover-open"), false, "click without prior native light-dismiss must still close");
assert.strictEqual(navBtn.getAttribute("aria-expanded"), "false");

// ─── 5. Mobile Scrim Top-Layer Blocking, Touch/Mouse Anti-Click-Through & Ghost Shield Regressions ───
{
  let sNow = Date.parse("2026-11-29T05:00:00Z");
  class StepDate extends Date {
    constructor(...args) { super(...(args.length ? args : [sNow])); }
    static now() { return sNow; }
  }
  let sNarrow = true;
  let timerSeq = 1;
  const timers = new Map();
  const topLayer = [];
  const sEls = new Map();
  const sDocCapture = new Map();
  const sDocBubble = new Map();
  const sWinListeners = new Map();

  function makeSEl(id = "") {
    const ls = new Map(), attrs = new Map(), styles = new Map();
    let popOpen = false;
    const el = {
      id, textContent: "", innerHTML: "", title: "", hidden: false, disabled: false,
      classList: makeClassList(),
      style: {
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        left: "", right: "", top: "", bottom: "", opacity: "", transform: "", willChange: "",
      },
      addEventListener(type, fn) { if (!ls.has(type)) ls.set(type, []); ls.get(type).push(fn); },
      dispatchLocal(e) {
        for (const fn of [...(ls.get(e.type) || [])]) {
          if (e._immStopped) break;
          fn(e);
        }
      },
      setAttribute(k, v) { attrs.set(k, String(v)); },
      getAttribute(k) { return attrs.get(k) ?? ""; },
      matches(sel) { return sel === ":popover-open" ? popOpen : false; },
      showPopover() {
        popOpen = true;
        const idx = topLayer.indexOf(el.id);
        if (idx >= 0) topLayer.splice(idx, 1);
        topLayer.push(el.id);
        el.dispatchLocal({ type: "toggle", target: el, newState: "open", preventDefault() {}, stopPropagation() {}, stopImmediatePropagation() {} });
      },
      hidePopover() {
        popOpen = false;
        const idx = topLayer.indexOf(el.id);
        if (idx >= 0) topLayer.splice(idx, 1);
        el.dispatchLocal({ type: "toggle", target: el, newState: "closed", preventDefault() {}, stopPropagation() {}, stopImmediatePropagation() {} });
      },
      getBoundingClientRect() { return { left: 160, right: 192, top: 800, bottom: 832, width: 32, height: 32 }; },
      focus() {},
      contains(node) { return node === el; },
    };
    return el;
  }
  const getSEl = (sel) => { if (!sEls.has(sel)) sEls.set(sel, makeSEl(sel)); return sEls.get(sel); };
  const sDoc = {
    querySelector: (sel) => getSEl(sel),
    querySelectorAll: () => [],
    createElement: (t) => makeSEl(t),
    body: { append() {} },
    addEventListener(type, fn, opts) {
      const cap = typeof opts === "boolean" ? opts : !!opts?.capture;
      const map = cap ? sDocCapture : sDocBubble;
      if (!map.has(type)) map.set(type, []);
      map.get(type).push(fn);
    },
  };
  function dispatchDOM(target, type, extra = {}) {
    const e = {
      type, target, detail: 1,
      defaultPrevented: false, _stopped: false, _immStopped: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() { this._stopped = true; },
      stopImmediatePropagation() { this._stopped = true; this._immStopped = true; },
      ...extra,
    };
    for (const fn of [...(sDocCapture.get(type) || [])]) {
      if (e._immStopped) break;
      fn(e);
    }
    if (!e._stopped && !e._immStopped && target?.dispatchLocal) {
      target.dispatchLocal(e);
    }
    if (!e._stopped && !e._immStopped) {
      for (const fn of [...(sDocBubble.get(type) || [])]) {
        if (e._immStopped) break;
        fn(e);
      }
    }
    return e;
  }
  const sCtx = {
    console, Math, Date: StepDate, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, Promise,
    setInterval: () => 1, clearInterval() {},
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, at: sNow + (Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    CSS: { supports: (q) => q === "position-area: block-start" },
    matchMedia: () => ({ matches: sNarrow }),
    document: sDoc,
  };
  sCtx.window = {
    innerWidth: 390, innerHeight: 844,
    addEventListener(t, fn) { if (!sWinListeners.has(t)) sWinListeners.set(t, []); sWinListeners.get(t).push(fn); },
    dispatch(t, ev = {}) { for (const fn of [...(sWinListeners.get(t) || [])]) fn({ type: t, ...ev }); },
  };
  vm.createContext(sCtx);
  vm.runInContext(jsSrc, sCtx);
  const SQ = sCtx.window.__calicoQuota;
  SQ.init({ api: async () => normalSnap, toast() {} });

  const sPop = getSEl("#quota-popover");
  const sScrim = getSEl("#quota-scrim");
  const underBtn = makeSEl("#underlying-chat-btn");
  let underClicks = 0, underMouseDowns = 0, underTouchStarts = 0;
  underBtn.addEventListener("click", () => { underClicks++; });
  underBtn.addEventListener("mousedown", () => { underMouseDowns++; });
  underBtn.addEventListener("touchstart", () => { underTouchStarts++; });

  // 5a. Mobile open mounts #quota-scrim strictly BEFORE #quota-popover in the top layer
  SQ.open(getSEl("#nav-quota"));
  assert.strictEqual(sPop.classList.contains("is-sheet"), true);
  assert.strictEqual(sScrim.matches(":popover-open"), true, "mobile open must show #quota-scrim");
  assert.strictEqual(sPop.matches(":popover-open"), true, "mobile open must show #quota-popover");
  assert.deepStrictEqual(topLayer, ["#quota-scrim", "#quota-popover"], "#quota-scrim must sit directly beneath #quota-popover in top layer");

  // 5b. Mouse click on #quota-scrim absorbs pointerdown/mousedown/pointerup/mouseup/click with 0 pass-through
  const hitTarget = () => (sScrim.matches(":popover-open") ? sScrim : underBtn);
  dispatchDOM(hitTarget(), "pointerdown", { pointerId: 1, pointerType: "mouse", button: 0, isPrimary: true, clientX: 195, clientY: 220 });
  const mdEv = dispatchDOM(hitTarget(), "mousedown", { button: 0, clientX: 195, clientY: 220 });
  assert.strictEqual(mdEv.defaultPrevented, true, "scrim mousedown must preventDefault to block underlying focus");
  dispatchDOM(hitTarget(), "pointerup", { pointerId: 1, pointerType: "mouse", button: 0, isPrimary: true, clientX: 195, clientY: 220 });
  assert.strictEqual(sPop.matches(":popover-open"), false, "pointerup on scrim closes #quota-popover immediately");
  assert.strictEqual(sScrim.matches(":popover-open"), true, "scrim stays mounted through pointerup to absorb trailing mouseup/click");
  const muEv = dispatchDOM(hitTarget(), "mouseup", { button: 0, clientX: 195, clientY: 220 });
  assert.strictEqual(muEv.defaultPrevented, true, "scrim mouseup must be absorbed");
  const ckEv = dispatchDOM(hitTarget(), "click", { clientX: 195, clientY: 220 });
  assert.strictEqual(ckEv.defaultPrevented, true, "scrim click must be absorbed");
  assert.strictEqual(sScrim.matches(":popover-open"), false, "scrim hides cleanly after absorbing click");
  assert.strictEqual(underClicks, 0, "underlying button must receive 0 clicks");
  assert.strictEqual(underMouseDowns, 0, "underlying button must receive 0 mousedowns");

  // 5c. iOS Safari touch sequence (pointerdown -> touchstart -> touchmove -> pointerup -> touchend)
  // blocks scroll & synthetic mouse/click, plus Layer-3 shield kills any rogue delayed ghost click
  SQ.open(getSEl("#nav-quota"));
  assert.deepStrictEqual(topLayer, ["#quota-scrim", "#quota-popover"]);
  dispatchDOM(hitTarget(), "pointerdown", { pointerId: 2, pointerType: "touch", isPrimary: true, clientX: 180, clientY: 240 });
  const tsEv = dispatchDOM(hitTarget(), "touchstart", { touches: [{ clientX: 180, clientY: 240 }], changedTouches: [{ clientX: 180, clientY: 240 }] });
  assert.strictEqual(tsEv.defaultPrevented, true, "scrim touchstart must preventDefault");
  const tmEv = dispatchDOM(hitTarget(), "touchmove", { touches: [{ clientX: 180, clientY: 245 }], changedTouches: [{ clientX: 180, clientY: 245 }] });
  assert.strictEqual(tmEv.defaultPrevented, true, "scrim touchmove must preventDefault to stop background scroll");
  dispatchDOM(hitTarget(), "pointerup", { pointerId: 2, pointerType: "touch", isPrimary: true, clientX: 180, clientY: 240 });
  assert.strictEqual(sPop.matches(":popover-open"), false);
  assert.strictEqual(sScrim.matches(":popover-open"), true, "scrim stays mounted through pointerup until touchend");
  const teEv = dispatchDOM(hitTarget(), "touchend", { changedTouches: [{ clientX: 180, clientY: 240 }] });
  assert.strictEqual(teEv.defaultPrevented, true, "scrim touchend must preventDefault");
  assert.strictEqual(sScrim.matches(":popover-open"), false, "scrim hides cleanly after touchend");
  // Simulate a rogue delayed synthetic ghost click arriving 80ms later with no new touchstart/pointerdown
  sNow += 80;
  const ghostMd = dispatchDOM(underBtn, "mousedown", { clientX: 182, clientY: 242 });
  const ghostCk = dispatchDOM(underBtn, "click", { clientX: 182, clientY: 242 });
  assert.strictEqual(ghostMd.defaultPrevented, true, "Layer-3 ghost shield must cancel rogue mousedown");
  assert.strictEqual(ghostCk.defaultPrevented, true, "Layer-3 ghost shield must cancel rogue click");
  assert.strictEqual(underClicks, 0, "rogue delayed ghost click must never reach underlying element");
  assert.strictEqual(underTouchStarts, 0, "underlying element must receive 0 touchstarts");

  // 5d. A genuine second tap 50ms after scrim dismiss (starts with fresh pointerdown/touchstart) is NEVER eaten
  SQ.open(getSEl("#nav-quota"));
  dispatchDOM(hitTarget(), "touchstart", { changedTouches: [{ clientX: 150, clientY: 200 }] });
  dispatchDOM(hitTarget(), "touchend", { changedTouches: [{ clientX: 150, clientY: 200 }] });
  assert.strictEqual(sPop.matches(":popover-open"), false);
  assert.strictEqual(sScrim.matches(":popover-open"), false);
  sNow += 50;
  dispatchDOM(underBtn, "pointerdown", { pointerId: 3, pointerType: "touch", isPrimary: true, clientX: 150, clientY: 200 });
  dispatchDOM(underBtn, "click", { clientX: 150, clientY: 200 });
  assert.strictEqual(underClicks, 1, "genuine second tap after dismiss must work immediately on first try");

  // 5e. Reverse WebKit order (touchstart -> pointerdown -> touchend -> pointerup) holds scrim until pointerup
  SQ.open(getSEl("#nav-quota"));
  dispatchDOM(hitTarget(), "touchstart", { changedTouches: [{ clientX: 160, clientY: 210 }] });
  dispatchDOM(hitTarget(), "pointerdown", { pointerId: 4, pointerType: "touch", isPrimary: true, clientX: 160, clientY: 210 });
  dispatchDOM(hitTarget(), "touchend", { changedTouches: [{ clientX: 160, clientY: 210 }] });
  assert.strictEqual(sPop.matches(":popover-open"), false);
  assert.strictEqual(sScrim.matches(":popover-open"), true, "scrim stays up until matching pointerup completes");
  dispatchDOM(hitTarget(), "pointerup", { pointerId: 4, pointerType: "touch", isPrimary: true, clientX: 160, clientY: 210 });
  assert.strictEqual(sScrim.matches(":popover-open"), false, "scrim hides cleanly on matching pointerup");

  // 5f. Close via #qp-close-btn and via native Esc toggle both close #quota-scrim cleanly
  SQ.open(getSEl("#nav-quota"));
  assert.strictEqual(sScrim.matches(":popover-open"), true);
  dispatchDOM(getSEl("#qp-close-btn"), "click", { clientX: 350, clientY: 460 });
  assert.strictEqual(sPop.matches(":popover-open"), false);
  assert.strictEqual(sScrim.matches(":popover-open"), false, "close button must also hide #quota-scrim");

  SQ.open(getSEl("#nav-quota"));
  sPop.hidePopover(); // simulates browser Escape key native light-dismiss
  assert.strictEqual(sScrim.matches(":popover-open"), false, "native Esc close must also hide #quota-scrim");

  // 5g. Desktop open keeps #quota-scrim closed; viewport resize desktop <-> mobile updates scrim & top-layer stacking
  sNarrow = false;
  SQ.open(getSEl("#nav-quota"));
  assert.strictEqual(sPop.matches(":popover-open"), true);
  assert.strictEqual(sScrim.matches(":popover-open"), false, "desktop popover must NOT open mobile scrim");
  sNarrow = true;
  sCtx.window.dispatch("resize");
  assert.strictEqual(sPop.classList.contains("is-sheet"), true);
  assert.deepStrictEqual(topLayer, ["#quota-scrim", "#quota-popover"], "resizing desktop->mobile while open must restack #quota-popover above #quota-scrim");
  sNarrow = false;
  sCtx.window.dispatch("resize");
  assert.strictEqual(sScrim.matches(":popover-open"), false, "resizing mobile->desktop while open must hide #quota-scrim");

  // 5h. Orphaned #quota-scrim left open when popover is closed is cleared on resize & visibilitychange
  SQ.close();
  sNarrow = true;
  SQ.open(getSEl("#nav-quota"));
  assert.strictEqual(sScrim.matches(":popover-open"), true);
  // Simulate stray scrim remaining open after popover closed
  sPop.hidePopover();
  sScrim.showPopover();
  assert.strictEqual(sPop.matches(":popover-open"), false);
  assert.strictEqual(sScrim.matches(":popover-open"), true);
  sNarrow = false;
  sCtx.window.dispatch("resize");
  assert.strictEqual(sScrim.matches(":popover-open"), false, "resizing to >760px must clear orphaned #quota-scrim");
  // Simulate stray scrim on resume (visibilitychange -> visible)
  sScrim.showPopover();
  assert.strictEqual(sScrim.matches(":popover-open"), true);
  sDoc.hidden = false;
  dispatchDOM(sDoc, "visibilitychange");
  assert.strictEqual(sScrim.matches(":popover-open"), false, "visibilitychange visible must clear orphaned #quota-scrim");
}

// ─── 6. Stale Cache Visibility, Over-Limit Pinned Alerts, Cross-Engine Honesty & Multi-Machine Grouping ───
{
  narrowMode = false;
  Q.setContext({ kind: "", model: "", machine: "", source: "" });

  // 6a. Stale per-agent timestamp & micro-badge; header #qp-updated must never disguise 32m frozen bucket as "刚刚同步"
  const staleSnap = {
    updated_at: "2026-11-28T10:00:00Z", // envelope refreshed 0s ago
    agents: [
      {
        kind: "agy", name: "Antigravity", plan: "Pro", status: "ok", stale: true,
        updated_at: "2026-11-28T09:28:00Z", // 32 minutes old!
        note: "最近刷新超时，保留上次缓存",
        pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 82, resets_at: "2026-11-28T12:00:00Z" }] }],
      },
      {
        kind: "codex", name: "Codex", plan: "Free", status: "ok",
        updated_at: "2026-11-28T10:00:00Z",
        pools: [{ group: "", windows: [{ id: "30d", label: "30 天窗口", remaining_pct: 99, resets_at: "2026-12-28T10:00:00Z" }] }],
      },
    ],
  };
  Q.onEvent(staleSnap);
  Q.close();
  Q.open(getEl("#nav-quota"));
  const updEl = getEl("#qp-updated");
  assert.ok(!updEl.textContent.includes("刚刚同步"), "header #qp-updated must NOT disguise a 32m stale bucket as 刚刚同步");
  assert.ok(updEl.textContent.includes("agy") && updEl.textContent.includes("32 分钟前"), "header must report stale agent and age, got: " + updEl.textContent);
  assert.strictEqual(updEl.classList.contains("is-stale"), true);
  const staleBody = getEl("#qp-body").innerHTML;
  assert.ok(staleBody.includes("<small>Gemini · 最低 · 滞后</small>") && staleBody.includes("最近刷新超时，保留上次缓存"), "stale agent entry must carry the 滞后 badge and its note");
  assert.ok(staleBody.includes("<b>Codex</b><small>Free</small>"), "a fresh agent carries no 滞后 badge");
  const agySumStale = Q.summarizeQuota(staleSnap, nowMs, { kind: "agy", model: "gemini-4" });
  assert.strictEqual(agySumStale.stale, true);
  assert.ok(agySumStale.tooltip.includes("滞后"), "stale bottleneck tooltip must mention 滞后");

  // 6b. Plugin quota over==true / enforcing==true pinned alert banner & bottleneck participation
  const pluginOverSnap = {
    updated_at: "2026-11-28T10:00:00Z",
    agents: [
      {
        kind: "agy", name: "Antigravity", plan: "Pro", status: "ok", updated_at: "2026-11-28T09:59:00Z",
        pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 80, resets_at: "2026-11-28T12:00:00Z" }] }],
      },
      {
        kind: "custom-gw", name: "Custom Gateway", plan: "Workspace", status: "ok", source: "plugin",
        display: { model_scoped: true, default: [quotaRef(0)], models: {
          "model-alpha": quotaModel(0), "model-beta": quotaModel(1),
        } },
        updated_at: "2026-11-28T10:00:00Z",
        pools: [
          {
            group: "Model Alpha", models: ["model-alpha"],
            windows: [
              { id: "daily", label: "日限额", remaining_pct: 0, resets_at: "2026-11-28T16:00:00Z", enforcing: true, over: true },
            ],
          },
          {
            group: "Model Beta", models: ["model-beta"],
            windows: [
              { id: "daily-beta", label: "日限额", remaining_pct: 5, resets_at: "2026-11-28T16:00:00Z", enforcing: false, over: true },
            ],
          },
        ],
      },
    ],
  };
  const sumOverAlpha = Q.summarizeQuota(pluginOverSnap, nowMs, { kind: "custom-gw", model: "model-alpha" });
  assert.strictEqual(sumOverAlpha.min, 0);
  assert.strictEqual(sumOverAlpha.level, "exhausted");
  assert.strictEqual(sumOverAlpha.bottleneck.over, true);
  assert.strictEqual(sumOverAlpha.bottleneck.enforcing, true);

  const sumOverBeta = Q.summarizeQuota(pluginOverSnap, nowMs, { kind: "custom-gw", model: "model-beta" });
  assert.strictEqual(sumOverBeta.min, 0, "over==true window must be treated as exhausted bottleneck even if remaining_pct > 0");
  assert.strictEqual(sumOverBeta.level, "exhausted");

  Q.onEvent(pluginOverSnap);
  Q.setContext({ kind: "custom-gw", model: "model-alpha", source: "pane" });
  const overHtml = getEl("#qp-body").innerHTML;
  const alertIdx = overHtml.indexOf('data-quota-over-alert="true"');
  const firstSecIdx = overHtml.indexOf('<section class="cq-block');
  assert.ok(alertIdx >= 0 && alertIdx < firstSecIdx, "over-limit alert banner must be pinned at top before first agent section");
  assert.ok(overHtml.includes("额度触限告警") && overHtml.includes("强制限流"), "over-limit alert must display clear title and enforcing tag");
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-exhausted"), true);

  // 6c. Cross-engine active context without numeric quota:
  // (1) Falls back to other valid engine with clear fallback disclosure when available;
  // (2) Hides empty dashed ring triggers when NO engine has valid numeric quota at all.
  const gatewayClaudeSnap = {
    updated_at: "2026-11-28T10:00:00Z",
    agents: [
      {
        kind: "agy", name: "Antigravity", status: "ok", updated_at: "2026-11-28T09:59:00Z",
        pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 75 }] }],
      },
      {
        kind: "claude", name: "Claude Code", plan: "API / 网关模式", status: "degraded",
        updated_at: "2026-11-28T10:00:00Z", note: "当前走 API 通道，无订阅周期窗口",
      },
    ],
  };
  Q.onEvent(gatewayClaudeSnap);
  Q.setContext({ kind: "claude", model: "custom-model", source: "pane" });
  assert.strictEqual(getEl("#nav-quota").hidden, false, "fallback engine available must keep #nav-quota visible");
  assert.strictEqual(getEl("#rail-quota").hidden, false, "fallback engine available must keep #rail-quota visible");
  assert.strictEqual(getEl("#nav-quota").classList.contains("is-quota-fallback"), true, "fallback trigger must carry is-quota-fallback class");
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-fallback"), true, "fallback ring must carry calm is-fallback class");
  assert.strictEqual(getEl("#rail-quota-ring").classList.contains("is-fallback"), true, "rail fallback ring must carry calm is-fallback class");
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-unknown"), false, "fallback ring must render valid percentage instead of dashed empty circle");
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-unavailable"), false);
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-low"), false);
  assert.strictEqual(getEl("#nav-quota-ring").classList.contains("is-exhausted"), false);
  assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "75");
  assert.strictEqual(getEl("#chp-quota-sub").textContent, "兜底 agy 75%");
  assert.ok(!getEl("#chp-quota-sub").textContent.includes("无额度"), "must never display misleading 无额度");
  assert.ok(
    getEl("#nav-quota").title.includes("Claude Code") &&
      getEl("#nav-quota").title.includes("兜底展示") &&
      getEl("#nav-quota").title.includes("agy") &&
      getEl("#nav-quota").title.includes("75%") &&
      !getEl("#nav-quota").title.includes("无额度"),
    "fallback tooltip must clearly disclose both active unavailable engine and fallback engine: " + getEl("#nav-quota").title,
  );
  assert.strictEqual(getEl("#nav-quota").getAttribute("aria-label"), getEl("#nav-quota").title);
  const fallbackHtml = getEl("#qp-body").innerHTML;
  assert.ok(fallbackHtml.includes('data-quota-ctx-unavailable="true"') && fallbackHtml.includes('data-quota-ctx-fallback="agy"'), "popover must show honest context hint with fallback disclosure");
  assert.ok(fallbackHtml.includes("<small>Gemini · 兜底</small>"), "fallback bucket row must carry calm 兜底 tag instead of 最低/当前最低");
  assert.ok(!fallbackHtml.includes("当前最低"), "fallback engine must not be highlighted as active bottleneck (当前最低)");

  // When NO engine has valid numeric quota at all, hide footer/rail ring triggers and keep popover reachable via manual fallback positioning
  const noValidGatewaySnap = {
    updated_at: "2026-11-28T10:00:00Z",
    agents: [
      {
        kind: "claude", name: "Claude Code", plan: "API / 网关模式", status: "degraded",
        updated_at: "2026-11-28T10:00:00Z", note: "当前走 API 通道，无订阅周期窗口",
      },
    ],
  };
  Q.onEvent(noValidGatewaySnap);
  assert.strictEqual(getEl("#nav-quota").hidden, true, "all-unavailable must hide #nav-quota empty dashed ring");
  assert.strictEqual(getEl("#rail-quota").hidden, true, "all-unavailable must hide #rail-quota empty dashed ring");
  assert.strictEqual(getEl("#chp-quota-sub").textContent, "无周期额度");
  Q.close();
  Q.open();
  assert.strictEqual(pop.matches(":popover-open"), true, "full quota panel must remain openable even when footer rings are hidden");
  assert.strictEqual(pop.classList.contains("pos-manual"), true, "desktop popover must use safe manual viewport positioning when footer rings are hidden");

  // 6d. Multi-machine grouping keeps per-machine values separate & SSE local updates preserve remote machines
  const multiMachineSnap = {
    updated_at: "2026-11-28T10:00:00Z",
    agents: [
      {
        kind: "agy", name: "Antigravity", status: "ok", updated_at: "2026-11-28T09:59:00Z",
        pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 80 }] }],
      },
    ],
    machines: [
      {
        machine: "", name: "hub-host", local: true, online: true, updated_at: "2026-11-28T09:59:00Z",
        agents: [
          {
            kind: "agy", name: "Antigravity", status: "ok", updated_at: "2026-11-28T09:59:00Z",
            pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 80 }] }],
          },
        ],
      },
      {
        machine: "mac", name: "MacBook", local: false, online: true, updated_at: "2026-11-28T09:58:00Z",
        agents: [
          {
            kind: "agy", name: "Antigravity", status: "ok", updated_at: "2026-11-28T09:58:00Z",
            pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 60 }] }],
          },
          {
            kind: "claude", name: "Claude Code", plan: "未登录", status: "degraded", updated_at: "2026-11-28T09:58:00Z",
            note: "本机 Claude Code 尚未登录",
          },
        ],
      },
    ],
  };
  Q.onEvent(multiMachineSnap);
  Q.setContext({ kind: "agy", model: "gemini-4", machine: "mac", source: "pane" });
  assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "60", "active context on remote machine mac must use mac's 60%, not local 80%");
  Q.setContext({ kind: "agy", model: "gemini-4", machine: "", source: "router" });
  assert.strictEqual(getEl("#nav-quota-ring").style.getPropertyValue("--q-val"), "80", "active context on local hub must use local 80%");
  const mmHtml = getEl("#qp-body").innerHTML;
  assert.ok(mmHtml.includes('data-quota-machine-group="local"') && mmHtml.includes('data-quota-machine-group="mac"'), "popover must render separate groups for local and remote machines");
  assert.ok(mmHtml.includes("hub-host") && mmHtml.includes("MacBook") && mmHtml.includes("80%") && mmHtml.includes("60%"), "both machines' distinct quota values must be displayed without overwriting");

  // Local-only SSE quota push updates local machine while preserving remote machine group
  Q.onEvent({
    updated_at: "2026-11-28T10:00:00Z",
    agents: [
      {
        kind: "agy", name: "Antigravity", status: "ok", updated_at: "2026-11-28T10:00:00Z",
        pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 77 }] }],
      },
    ],
  });
  const afterSseHtml = getEl("#qp-body").innerHTML;
  assert.ok(afterSseHtml.includes("77%") && afterSseHtml.includes("60%") && afterSseHtml.includes("MacBook"), "local SSE quota event must update local machine while preserving remote machine");

  // 6e. quota.js / quota.css carry the freshness, over-quota alert and machine-group helpers
  assert.ok(jsSrc.includes("summarizeFreshness") && jsSrc.includes("collectOverAlerts") && jsSrc.includes("/api/quota?machine=all"), "web/quota.js must carry freshness, over-alert and all-machine helpers");
  assert.ok(cssSrc.includes(".qa-stale") && cssSrc.includes(".qp-alert") && cssSrc.includes(".cq-block"), "web/quota.css must style stale, alert and source-block states");
}

// ─── 7. Three-State UX Distinction: API Error/503 vs No Rolling Quota vs True 0% Exhausted ───
{
  // 7a. Dual-theme CSS, high-contrast and forced-colors contracts
  assert.strictEqual((appCssSrc.match(/--q-muted-ring:/g) || []).length >= 3, true, "app stylesheet must define --q-muted-ring for light, prefers-color-scheme dark, and data-theme=dark");
  assert.strictEqual((appCssSrc.match(/--q-muted-fg:/g) || []).length >= 3, true, "app stylesheet must define --q-muted-fg across themes");
  assert.strictEqual((appCssSrc.match(/--q-muted-sub:/g) || []).length >= 3, true, "app stylesheet must define --q-muted-sub across themes");
  assert.strictEqual((appCssSrc.match(/--q-fallback-ring:/g) || []).length >= 3, true, "app stylesheet must define --q-fallback-ring across themes");
  assert.strictEqual((appCssSrc.match(/--q-fallback-track:/g) || []).length >= 3, true, "app stylesheet must define --q-fallback-track across themes");
  assert.ok(cssSrc.includes("progress.q-ring.is-fallback"), "calm fallback ring style must exist");
  assert.ok(cssSrc.includes(".q-ring-box:has(> progress.q-ring.is-exhausted:not(.is-fallback))::after"), "CSS red center dot must explicitly exclude .is-fallback");
  const fallbackRingBlock = cssSrc.match(/progress\.q-ring\.is-fallback\s*\{[^}]*\}/);
  assert.ok(fallbackRingBlock && !/danger|attn/i.test(fallbackRingBlock[0]), "fallback ring must use calm neutral tokens, never red/amber");
  assert.ok(cssSrc.includes("progress.q-ring.is-unavailable"), "muted dashed ring style must exist");
  assert.ok(cssSrc.includes(".qp-ctx-hint.is-unavailable"), "frameless muted active hint style must exist");
  assert.ok(cssSrc.includes(".cq-ent.is-unavailable") && cssSrc.includes(".qa-err-detail"), "muted error section and secondary detail styles must exist");
  assert.ok(cssSrc.includes("prefers-contrast: more"), "muted styles must reinforce contrast for prefers-contrast: more");
  const unavailBlock = cssSrc.match(/progress\.q-ring\.is-unavailable\s*\{[^}]*\}/);
  assert.ok(unavailBlock && !/danger|attn/i.test(unavailBlock[0]), "unavailable ring must use neutral gray, never red/amber");
  const errDetailBlock = cssSrc.match(/\.qa-err-detail\s*\{[^}]*\}/);
  assert.ok(errDetailBlock && !/danger|attn/i.test(errDetailBlock[0]), "secondary error detail must use muted neutral gray, never glaring red");

  // 7b. Runtime 3-state verification in BOTH zh and en via real web/i18n.js
  function runThreeStateVM(lang) {
    const tEls = new Map();
    const getTEl = (sel) => { if (!tEls.has(sel)) tEls.set(sel, makeEl(sel)); return tEls.get(sel); };
    const tDoc = {
      documentElement: { lang: "", dataset: {}, setAttribute() {} },
      querySelector: (sel) => getTEl(sel),
      querySelectorAll: () => [],
      createElement: (t) => makeEl(t),
      body: { append() {} },
      addEventListener() {},
    };
    const storage = new Map([["calico.lang", lang]]);
    const tCtx = {
      console, Math, Date: FixedDate, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, Promise,
      setInterval: () => 1, clearInterval() {}, setTimeout: () => 1, clearTimeout() {},
      CSS: { supports: (q) => q === "position-area: block-start" },
      matchMedia: () => ({ matches: false }),
      localStorage: { getItem: (k) => storage.get(k) ?? null, setItem: (k, v) => storage.set(k, String(v)) },
      navigator: { language: lang === "en" ? "en-US" : "zh-CN" },
      document: tDoc,
    };
    tCtx.window = {
      innerWidth: 1280, innerHeight: 800,
      localStorage: tCtx.localStorage,
      navigator: tCtx.navigator,
      addEventListener() {},
    };
    vm.createContext(tCtx);
    vm.runInContext(i18nSrc, tCtx);
    vm.runInContext(jsSrc, tCtx);
    const TQ = tCtx.window.__calicoQuota;

    const healthyOtherAgent = {
      kind: "agy", name: "Antigravity", plan: "Pro", status: "ok",
      updated_at: "2026-11-28T09:59:00Z",
      pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 75, resets_at: "2026-11-28T12:00:00Z" }] }],
    };
    const threeSnap = {
      updated_at: "2026-11-28T10:00:00Z",
      agents: [
        {
          kind: "err-gw", name: "Upstream Gateway", status: "error", source: "plugin",
          updated_at: "2026-11-28T09:20:00Z", // >10m old: must NOT flash amber stale badge on error row
          note: "HTTP 503 Service Unavailable",
          link_text: "控制台 ↗", link_url: "https://console.example.com/quota",
        },
        {
          kind: "degraded-503", name: "Relay Proxy", status: "degraded", source: "plugin",
          updated_at: "2026-11-28T10:00:00Z",
          note: "上游接口 503，读取失败",
          link_text: "bad", link_url: "javascript:alert(1)",
        },
        {
          kind: "api-gw", name: "Pay-As-You-Go", plan: "API 模式", status: "degraded", source: "plugin",
          updated_at: "2026-11-28T10:00:00Z",
          note: "当前走 API 计费，无订阅周期窗口",
          link_text: "控制台 ↗", link_url: "https://billing.example.com/usage",
        },
        {
          kind: "exhausted-gw", name: "Exhausted Engine", plan: "Pro", status: "ok", source: "plugin",
          updated_at: "2026-11-28T10:00:00Z",
          pools: [{ group: "Core", windows: [{ id: "5h", label: "5 小时", remaining_pct: 0, resets_at: "2026-11-28T12:00:00Z", enforcing: true, over: true }] }],
        },
      ],
    };

    const ring = getTEl("#nav-quota-ring");
    const railRing = getTEl("#rail-quota-ring");
    const navBtn = getTEl("#nav-quota");
    const railBtn = getTEl("#rail-quota");
    const menuSub = getTEl("#chp-quota-sub");

    // ─── Scenario A: Current engine has valid numeric window (behavior unchanged) ───
    const validAndErrSnap = {
      updated_at: "2026-11-28T10:00:00Z",
      agents: [healthyOtherAgent, threeSnap.agents[0], threeSnap.agents[1], threeSnap.agents[2]],
    };
    TQ.init({ api: async () => validAndErrSnap, toast() {} });
    TQ.onEvent(validAndErrSnap);
    TQ.setContext({ kind: "agy", model: "gemini-4", source: "router" });
    assert.strictEqual(navBtn.hidden, false, lang + ": active valid engine must show #nav-quota");
    assert.strictEqual(railBtn.hidden, false, lang + ": active valid engine must show #rail-quota");
    assert.strictEqual(navBtn.classList.contains("is-quota-fallback"), false, lang + ": active valid engine must NOT mark fallback");
    assert.strictEqual(ring.classList.contains("is-fallback"), false, lang + ": active valid engine ring must NOT carry is-fallback");
    assert.strictEqual(ring.style.getPropertyValue("--q-val"), "75");
    assert.strictEqual(ring.classList.contains("is-unknown"), false);
    assert.strictEqual(menuSub.textContent, "75%");
    assert.ok(navBtn.title.includes("agy") && navBtn.title.includes("75%") && !navBtn.title.includes(lang === "en" ? "fallback" : "兜底"));

    // True 0% exhausted on active engine (explicit red ring + alert banner + 0% bar)
    TQ.onEvent(threeSnap);
    TQ.setContext({ kind: "exhausted-gw", model: "core", source: "router" });
    TQ.open(navBtn);
    assert.strictEqual(navBtn.hidden, false, lang + ": active 0% exhausted must show #nav-quota");
    assert.strictEqual(navBtn.classList.contains("is-quota-fallback"), false);
    assert.strictEqual(ring.classList.contains("is-fallback"), false);
    assert.strictEqual(ring.classList.contains("is-exhausted"), true, lang + ": true 0% must activate exhausted danger ring");
    assert.strictEqual(ring.classList.contains("is-unknown"), false);
    assert.strictEqual(ring.classList.contains("is-unavailable"), false);
    assert.strictEqual(menuSub.classList.contains("is-exhausted"), true);
    assert.strictEqual(menuSub.textContent, lang === "en" ? "Min 0%" : "最低 0%");
    assert.ok(navBtn.title.includes(lang === "en" ? "Quota exhausted" : "额度已用尽") && navBtn.title.includes("0%"));
    assert.ok(getTEl("#qp-body").innerHTML.includes('data-quota-over-alert="true"'), lang + ": true 0% must render pinned over-limit alert");

    // ─── Scenario B: Current engine unavailable (503 / degraded-503 / non-rolling), other engine valid -> calm healthiest fallback ───
    TQ.onEvent(validAndErrSnap);
    TQ.setContext({ kind: "err-gw", model: "model-x", source: "router" });
    const fbBodyHtml = getTEl("#qp-body").innerHTML;
    assert.strictEqual(navBtn.hidden, false, lang + ": fallback must keep #nav-quota visible");
    assert.strictEqual(railBtn.hidden, false, lang + ": fallback must keep #rail-quota visible");
    assert.strictEqual(navBtn.classList.contains("is-quota-fallback"), true, lang + ": fallback must mark #nav-quota");
    assert.strictEqual(railBtn.classList.contains("is-quota-fallback"), true, lang + ": fallback must mark #rail-quota");
    assert.strictEqual(ring.classList.contains("is-fallback"), true, lang + ": fallback ring must carry is-fallback");
    assert.strictEqual(railRing.classList.contains("is-fallback"), true, lang + ": rail fallback ring must carry is-fallback");
    assert.strictEqual(ring.classList.contains("is-unknown"), false, lang + ": fallback ring must show valid percentage");
    assert.strictEqual(ring.classList.contains("is-low"), false, lang + ": fallback ring must NOT carry is-low");
    assert.strictEqual(ring.classList.contains("is-exhausted"), false, lang + ": healthy fallback must NOT look exhausted");
    assert.strictEqual(ring.style.getPropertyValue("--q-val"), "75");
    assert.strictEqual(railRing.style.getPropertyValue("--q-val"), "75");
    assert.strictEqual(menuSub.textContent, lang === "en" ? "Fallback agy 75%" : "兜底 agy 75%");
    assert.strictEqual(menuSub.classList.contains("is-fallback"), true);
    assert.strictEqual(menuSub.classList.contains("is-low"), false);
    assert.strictEqual(menuSub.classList.contains("is-exhausted"), false);
    assert.strictEqual(navBtn.getAttribute("aria-label"), navBtn.title);
    assert.ok(
      navBtn.title.includes(lang === "en" ? "Quota unavailable for Upstream Gateway" : "Upstream Gateway 暂未获取到额度") &&
        navBtn.title.includes(lang === "en" ? "Showing fallback" : "兜底展示") &&
        navBtn.title.includes("agy") &&
        navBtn.title.includes("75%"),
      lang + ": fallback tooltip must disclose active error + fallback engine, got: " + navBtn.title,
    );
    assert.ok(!navBtn.title.includes("无额度") && !navBtn.title.includes("No quota"), lang + ": fallback tooltip must never say 无额度/No quota");
    assert.ok(fbBodyHtml.includes('class="qp-ctx-hint is-unavailable"') && fbBodyHtml.includes('data-quota-ctx-reason="error"') && fbBodyHtml.includes('data-quota-ctx-fallback="agy"'), lang + ": panel must show frameless muted unavailable hint with fallback attr");
    assert.ok(fbBodyHtml.includes(lang === "en" ? "<small>Gemini · Fallback</small>" : "<small>Gemini · 兜底</small>"), lang + ": panel must tag fallback bucket with Fallback/兜底");
    assert.ok(fbBodyHtml.includes('<div class="cq-ent cq-stat is-unavailable" data-quota-kind="err-gw">') && !/data-quota-kind="err-gw">[^]*?滞后|Stale/.test(fbBodyHtml.slice(fbBodyHtml.indexOf('data-quota-kind="err-gw"'), fbBodyHtml.indexOf('data-quota-kind="degraded-503"'))), lang + ": error entry must carry muted class without stale amber");
    assert.ok(fbBodyHtml.includes('href="https://console.example.com/quota"'), lang + ": error section must retain safe external console link");
    assert.ok(fbBodyHtml.includes('class="qa-err-detail" data-quota-err-detail="true"') && fbBodyHtml.includes("HTTP 503 Service Unavailable"), lang + ": specific error reason must be demoted to secondary detail");
    assert.ok(!fbBodyHtml.includes("javascript:alert"), lang + ": unsafe link on degraded-503 must still be rejected");

    // Degraded with 503 note also falls back cleanly and preserves error unavailableKind
    const sumDeg503Fb = TQ.summarizeQuota(validAndErrSnap, nowMs, { kind: "degraded-503", source: "router" });
    assert.strictEqual(sumDeg503Fb.fallback, true);
    assert.strictEqual(sumDeg503Fb.fallbackKind, "agy");
    assert.strictEqual(sumDeg503Fb.unavailableKind, "error");
    assert.strictEqual(sumDeg503Fb.activeMuted, true);
    assert.strictEqual(sumDeg503Fb.shortLabel, lang === "en" ? "Fallback agy 75%" : "兜底 agy 75%");

    // Mixed healthy + low + exhausted fallback candidates: MUST pick highest remaining_pct (75%), never 0% or 12%, and never flash red/amber
    const lowOtherAgent = {
      kind: "low-gw", name: "Low Engine", plan: "Pro", status: "ok", source: "plugin",
      updated_at: "2026-11-28T10:00:00Z",
      pools: [{ group: "Core", windows: [{ id: "5h", label: "5 小时", remaining_pct: 12, resets_at: "2026-11-28T12:00:00Z" }] }],
    };
    const mixedFallbackSnap = {
      updated_at: "2026-11-28T10:00:00Z",
      agents: [threeSnap.agents[0], threeSnap.agents[3], lowOtherAgent, healthyOtherAgent],
    };
    TQ.onEvent(mixedFallbackSnap);
    TQ.setContext({ kind: "err-gw", model: "model-x", source: "router" });
    assert.strictEqual(ring.style.getPropertyValue("--q-val"), "75", lang + ": fallback must pick healthiest 75% over 0% and 12%");
    assert.strictEqual(ring.classList.contains("is-fallback"), true);
    assert.strictEqual(ring.classList.contains("is-low"), false);
    assert.strictEqual(ring.classList.contains("is-exhausted"), false);

    // Low-only (>0% vs 0%) fallback picks 12% over 0% and stays calmly neutral (no is-low amber alert on fallback ring)
    const lowVsZeroSnap = {
      updated_at: "2026-11-28T10:00:00Z",
      agents: [threeSnap.agents[0], threeSnap.agents[3], lowOtherAgent],
    };
    TQ.onEvent(lowVsZeroSnap);
    TQ.setContext({ kind: "err-gw", model: "model-x", source: "router" });
    assert.strictEqual(ring.style.getPropertyValue("--q-val"), "12", lang + ": fallback must prefer available 12% over exhausted 0%");
    assert.strictEqual(ring.classList.contains("is-fallback"), true);
    assert.strictEqual(ring.classList.contains("is-low"), false, lang + ": fallback ring must NEVER activate is-low amber");
    assert.strictEqual(ring.classList.contains("is-exhausted"), false, lang + ": fallback ring must NEVER activate is-exhausted red");
    assert.strictEqual(menuSub.classList.contains("is-fallback"), true);
    assert.strictEqual(menuSub.classList.contains("is-low"), false);
    assert.strictEqual(menuSub.classList.contains("is-exhausted"), false);

    // Exhausted fallback (current engine 503, only other valid engine is 0% exhausted):
    // degrades to 0% fallback with clear attribution, yet NEVER activates red is-exhausted ring/dot!
    const sumErrExhaustedFb = TQ.summarizeQuota(threeSnap, nowMs, { kind: "err-gw", model: "model-x", source: "router" });
    assert.strictEqual(sumErrExhaustedFb.fallback, true);
    assert.strictEqual(sumErrExhaustedFb.fallbackKind, "exhausted-gw");
    assert.strictEqual(sumErrExhaustedFb.level, "exhausted");
    assert.ok(
      sumErrExhaustedFb.tooltip.includes(lang === "en" ? "Quota unavailable for Upstream Gateway" : "Upstream Gateway 暂未获取到额度") &&
        sumErrExhaustedFb.tooltip.includes(lang === "en" ? "Fallback exhausted" : "兜底额度已用尽") &&
        sumErrExhaustedFb.tooltip.includes("exhausted-gw"),
      lang + ": exhausted fallback tooltip must attribute 0% to fallback engine, got: " + sumErrExhaustedFb.tooltip,
    );
    TQ.onEvent(threeSnap);
    TQ.setContext({ kind: "err-gw", model: "model-x", source: "router" });
    assert.strictEqual(navBtn.hidden, false, lang + ": all-0% fallback still degrades to visible calm ring");
    assert.strictEqual(navBtn.classList.contains("is-quota-fallback"), true);
    assert.strictEqual(ring.style.getPropertyValue("--q-val"), "0");
    assert.strictEqual(ring.classList.contains("is-fallback"), true, lang + ": 0% fallback ring must use calm is-fallback");
    assert.strictEqual(railRing.classList.contains("is-fallback"), true, lang + ": rail 0% fallback ring must use calm is-fallback");
    assert.strictEqual(ring.classList.contains("is-exhausted"), false, lang + ": 0% fallback ring must NEVER activate red is-exhausted");
    assert.strictEqual(railRing.classList.contains("is-exhausted"), false, lang + ": rail 0% fallback ring must NEVER activate red is-exhausted");
    assert.strictEqual(ring.classList.contains("is-low"), false);
    assert.strictEqual(menuSub.classList.contains("is-fallback"), true);
    assert.strictEqual(menuSub.classList.contains("is-exhausted"), false, lang + ": 0% fallback maintenance label must not flash exhausted");

    // Multi-machine fallback: local-first among healthy, remote healthy beats local 0%, tie preserves traversal order, machine name always disclosed
    const mmFallbackSnap = {
      updated_at: "2026-11-28T10:00:00Z",
      machines: [
        {
          machine: "mac", name: "MacBook", local: false, online: true, updated_at: "2026-11-28T10:00:00Z",
          agents: [
            { kind: "agy", name: "Antigravity", status: "ok", pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 96 }] }] },
          ],
        },
        {
          machine: "", name: "hub-host", local: true, online: true, updated_at: "2026-11-28T10:00:00Z",
          agents: [
            threeSnap.agents[0],
            threeSnap.agents[3], // local 0%
            { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 70 }] }] },
            { kind: "tie-first", name: "Tie First", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 80 }] }] },
            { kind: "tie-second", name: "Tie Second", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 80 }] }] },
          ],
        },
      ],
    };
    const mmLocalFirst = TQ.summarizeQuota(mmFallbackSnap, nowMs, { kind: "err-gw", source: "router" });
    assert.strictEqual(mmLocalFirst.fallback, true);
    assert.strictEqual(mmLocalFirst.fallbackMachine, "");
    assert.strictEqual(mmLocalFirst.fallbackKind, "tie-first", lang + ": local healthy highest (80%) must beat remote 96% and break ties by traversal order");
    assert.strictEqual(mmLocalFirst.min, 80);
    assert.ok(mmLocalFirst.tooltip.includes("hub-host/tie-first") && mmLocalFirst.summary.includes("hub-host/tie-first"), lang + ": multi-machine fallback must disclose machine+engine even for unique kind");

    const mmRemoteHealthySnap = {
      updated_at: "2026-11-28T10:00:00Z",
      machines: [
        {
          machine: "", name: "hub-host", local: true, online: true, updated_at: "2026-11-28T10:00:00Z",
          agents: [threeSnap.agents[0], threeSnap.agents[3]], // local only has err + 0%
        },
        {
          machine: "mac", name: "MacBook", local: false, online: true, updated_at: "2026-11-28T10:00:00Z",
          agents: [
            { kind: "codex", name: "Codex", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时", remaining_pct: 64 }] }] },
            { kind: "agy", name: "Antigravity", status: "ok", pools: [{ group: "Gemini", windows: [{ id: "5h", label: "5 小时", remaining_pct: 88 }] }] },
          ],
        },
      ],
    };
    TQ.onEvent(mmRemoteHealthySnap);
    TQ.setContext({ kind: "err-gw", source: "router" });
    assert.strictEqual(ring.style.getPropertyValue("--q-val"), "88", lang + ": remote healthy 88% must beat local exhausted 0%");
    assert.strictEqual(ring.classList.contains("is-fallback"), true);
    assert.strictEqual(ring.classList.contains("is-exhausted"), false);
    assert.ok(navBtn.title.includes("MacBook/agy") && navBtn.title.includes("88%"), lang + ": tooltip must identify remote machine and engine");
    const mmRemoteBody = getTEl("#qp-body").innerHTML;
    assert.ok(mmRemoteBody.includes("MacBook/agy") && mmRemoteBody.includes('data-quota-ctx-fallback-machine="mac"'), lang + ": expanded popover must identify remote fallback machine and engine");

    // ─── Scenario C: NO engine has any valid numeric quota -> hide empty dashed ring triggers ───
    // C1. Only error agents
    const errOnlySnap = { updated_at: "2026-11-28T10:00:00Z", agents: [threeSnap.agents[0], threeSnap.agents[1]], machines: [] };
    TQ.onEvent(errOnlySnap);
    TQ.setContext({ kind: "err-gw", model: "model-x", source: "router" });
    assert.strictEqual(navBtn.hidden, true, lang + ": all-error must hide #nav-quota empty dashed ring");
    assert.strictEqual(railBtn.hidden, true, lang + ": all-error must hide #rail-quota empty dashed ring");
    assert.strictEqual(ring.classList.contains("is-unknown"), true);
    assert.strictEqual(ring.classList.contains("is-unavailable"), true);
    assert.strictEqual(ring.classList.contains("is-exhausted"), false, lang + ": error ring must NEVER be exhausted red");
    assert.strictEqual(menuSub.classList.contains("is-muted"), true, lang + ": maintenance sub must carry muted class");
    assert.strictEqual(menuSub.classList.contains("is-exhausted"), false);
    assert.strictEqual(menuSub.textContent, lang === "en" ? "Unavailable" : "暂未获取");
    const errSum = TQ.summarizeQuota(errOnlySnap, nowMs, { kind: "err-gw", model: "model-x", source: "router" });
    assert.strictEqual(errSum.known, false);
    assert.strictEqual(errSum.fallback, false);
    assert.strictEqual(errSum.summary, lang === "en" ? "Quota unavailable for Upstream Gateway" : "Upstream Gateway 暂未获取到额度");
    assert.ok(!errSum.summary.includes("无额度") && !errSum.summary.includes("No quota") && !errSum.summary.includes("0%"));
    assert.ok(!navBtn.title.includes("无额度") && !navBtn.title.includes("No quota") && !navBtn.title.includes("0%"));
    assert.ok(!getTEl("#qp-body").innerHTML.includes('data-quota-over-alert="true"'), lang + ": error-only snapshot must NOT show red over-limit alert banner");
    assert.ok(!getTEl("#qp-body").innerHTML.includes('data-quota-stale="true"'), lang + ": error-only row must NOT flash amber stale badge");

    // Global view with only error agents also hides footer/rail ring triggers & stays calm
    TQ.setContext({ kind: "", model: "", source: "" });
    assert.strictEqual(navBtn.hidden, true, lang + ": global all-error must hide #nav-quota");
    assert.strictEqual(railBtn.hidden, true, lang + ": global all-error must hide #rail-quota");
    assert.strictEqual(ring.classList.contains("is-unavailable"), true);
    assert.ok(navBtn.title.includes(lang === "en" ? "Quota unavailable" : "暂未获取到额度"));
    assert.ok(!navBtn.title.includes("无额度") && !navBtn.title.includes("No quota") && !navBtn.title.includes("0%"));

    // C2. Only non-rolling API/gateway + error agents (zero valid numeric windows) -> hidden triggers, calm non-muted short label
    TQ.onEvent({ updated_at: "2026-11-28T10:00:00Z", agents: [threeSnap.agents[0], threeSnap.agents[2]] });
    TQ.setContext({ kind: "api-gw", model: "model-y", source: "router" });
    assert.strictEqual(navBtn.hidden, true, lang + ": all-non-numeric must hide #nav-quota");
    assert.strictEqual(railBtn.hidden, true, lang + ": all-non-numeric must hide #rail-quota");
    assert.strictEqual(ring.classList.contains("is-unknown"), true);
    assert.strictEqual(ring.classList.contains("is-unavailable"), false, lang + ": no-rolling must NOT use error-muted class");
    assert.strictEqual(menuSub.classList.contains("is-muted"), false);
    assert.strictEqual(menuSub.textContent, lang === "en" ? "No window" : "无周期额度");
    assert.ok(!navBtn.title.includes("无额度") && !navBtn.title.includes("No quota") && !navBtn.title.includes("0%"));
    assert.ok(getTEl("#qp-body").innerHTML.includes('href="https://billing.example.com/usage"'), lang + ": non-rolling degraded agent must preserve safe external link");

    // C3. Completely empty snapshot -> hidden triggers, "View" / "查看" entry in maintenance menu
    TQ.onEvent({ updated_at: "2026-11-28T10:00:00Z", agents: [] });
    TQ.setContext({ kind: "", model: "", source: "" });
    assert.strictEqual(navBtn.hidden, true, lang + ": empty snapshot must hide #nav-quota");
    assert.strictEqual(railBtn.hidden, true, lang + ": empty snapshot must hide #rail-quota");
    assert.strictEqual(menuSub.textContent, lang === "en" ? "View" : "查看");
  }

  runThreeStateVM("zh");
  runThreeStateVM("en");

  // 7c. Initial /api/quota HTTP 503 fetch failure renders calm muted unavailable state instead of "no agent detected"
  const fEls = new Map();
  const getFEl = (sel) => { if (!fEls.has(sel)) fEls.set(sel, makeEl(sel)); return fEls.get(sel); };
  const fCtx = {
    console, Math, Date: FixedDate, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, Promise,
    setInterval: () => 1, clearInterval() {}, setTimeout: () => 1, clearTimeout() {},
    CSS: { supports: (q) => q === "position-area: block-start" },
    matchMedia: () => ({ matches: false }),
    document: { querySelector: getFEl, querySelectorAll: () => [], createElement: makeEl, body: { append() {} }, addEventListener() {} },
    window: { innerWidth: 1280, innerHeight: 800, addEventListener() {} },
  };
  vm.createContext(fCtx);
  vm.runInContext(jsSrc, fCtx);
  const FQ = fCtx.window.__calicoQuota;
  let failCheckRan = false;
  FQ.init({
    api: () => Promise.reject(new Error("HTTP 503 Service Unavailable")),
    toast() {},
  });
  setImmediate(() => {
    assert.strictEqual(getFEl("#nav-quota").hidden, true, "initial 503 fetch must hide #nav-quota empty dashed ring");
    assert.strictEqual(getFEl("#rail-quota").hidden, true, "initial 503 fetch must hide #rail-quota empty dashed ring");
    FQ.open();
    assert.strictEqual(getFEl("#quota-popover").classList.contains("pos-manual"), true, "initial 503 open must position safely without visible ring anchor");
    assert.strictEqual(getFEl("#nav-quota-ring").classList.contains("is-unavailable"), true);
    assert.strictEqual(getFEl("#nav-quota-ring").classList.contains("is-exhausted"), false);
    assert.ok(getFEl("#nav-quota").title.includes("暂未获取到额度") && !getFEl("#nav-quota").title.includes("无额度"));
    const failBody = getFEl("#qp-body").innerHTML;
    assert.ok(failBody.includes("暂未获取到额度") && failBody.includes("HTTP 503 Service Unavailable"), "initial 503 fetch must show calm headline + muted detail");
    assert.ok(!failBody.includes("未检测到支持额度查询的本机 Agent"), "initial 503 fetch must not falsely claim no local agents found");
    failCheckRan = true;
  });
  process.on("beforeExit", () => {
    assert.strictEqual(failCheckRan, true, "async initial 503 fetch check must execute");
  });
}

console.log("quota web contracts ok");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("quota web contract tests failed: %v\n%s", err, string(out))
	}
}

func TestQuotaRecentWorkerUsageAggregationAndAPI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	idleRecent := now.Add(-2 * time.Hour)
	runAgyNeon := [2]string{"gemini-4-neon-xhigh", "xhigh"}
	runCodexMain := [2]string{"gpt-5.4", "high"}
	runProxySonnet := [2]string{"claude-sonnet-4-6", ""}

	st := &State{
		Settings: Settings{
			EngineOverrides: map[string]EngineLaunchOverride{
				"claude": {
					Command:   "/bin/true",
					QuotaKind: "shared-gw",
				},
			},
		},
		Workers: map[string]*Worker{
			// 3x agy gemini-4-neon-xhigh (including mixed alias "antigravity" and case-folded model)
			"w-agy-1": {Name: "w-agy-1", Kind: "agy", Run: &runAgyNeon, CreatedAt: now.Add(-3 * time.Hour)},
			"w-agy-2": {Name: "w-agy-2", Kind: "antigravity", Model: "Gemini-4-Neon-XHigh", CreatedAt: now.Add(-2 * time.Hour)},
			// Created 10 days ago, but reported within 7d window -> counted using ReportAt
			"w-agy-3": {Name: "w-agy-3", Kind: "agy", Model: "gemini-4-neon-xhigh", CreatedAt: now.Add(-10 * 24 * time.Hour), ReportAt: now.Add(-30 * time.Minute)},
			// 2x codex gpt-5.4 (more recent than agy? no, -1h vs -30m)
			"w-codex-1": {Name: "w-codex-1", Kind: "codex", Run: &runCodexMain, CreatedAt: now.Add(-5 * time.Hour)},
			"w-codex-2": {Name: "w-codex-2", Kind: "codex", Run: &runCodexMain, CreatedAt: now.Add(-1 * time.Hour)},
			// 2x local claude override -> resolves quota_kind="shared-gw" (more recent than codex -> beats codex on count=2 tie!)
			"w-gw-1": {Name: "w-gw-1", Kind: "claude", Run: &runProxySonnet, CreatedAt: now.Add(-4 * time.Hour)},
			"w-gw-2": {Name: "w-gw-2", Kind: "claude", Run: &runProxySonnet, CreatedAt: now.Add(-9 * 24 * time.Hour), IdleSince: &idleRecent, Ended: true, EndedAt: now.Add(-15 * time.Minute)},
			// 1x remote machine worker -> keeps Machine="node-b" and does NOT apply local claude override
			"w-remote": {Name: "w-remote", Kind: "claude", Machine: "node-b", Model: "sonnet", CreatedAt: now.Add(-20 * time.Minute)},
			// Excluded: older than 7 days
			"w-old": {Name: "w-old", Kind: "cursor", Model: "auto", CreatedAt: now.Add(-8 * 24 * time.Hour), Ended: true, EndedAt: now.Add(-7*24*time.Hour - time.Minute)},
			// Excluded: StartupFailed
			"w-fail": {Name: "w-fail", Kind: "codex", Model: "gpt-5.4", CreatedAt: now.Add(-10 * time.Minute), StartupFailed: true},
			// Excluded: shell
			"w-shell": {Name: "w-shell", Kind: "shell", CreatedAt: now.Add(-5 * time.Minute)},
		},
	}

	srv, _, _, qm := newQuotaMatchTestServer(t, dir, st)
	qm.now = func() time.Time { return now }
	qm.detect = func() []string { return []string{"agy", "codex"} }
	qm.collectors["agy"] = func(context.Context) AgentQuota {
		return AgentQuota{
			Kind: "agy", Name: "Antigravity", Status: "ok", UpdatedAt: now.Format(time.RFC3339),
			Pools: []QuotaPool{{Group: "Gemini", Windows: []QuotaWindow{{ID: "5h", Label: "5 小时", RemainingPct: 45}}}},
		}
	}
	qm.collectors["codex"] = func(context.Context) AgentQuota {
		return AgentQuota{
			Kind: "codex", Name: "Codex", Status: "ok", UpdatedAt: now.Format(time.RFC3339),
			Pools: []QuotaPool{{Group: "", Windows: []QuotaWindow{{ID: "5h", Label: "5 小时窗口", RemainingPct: 72}}}},
		}
	}

	// 1. Single-machine GET /api/quota?sync=1 includes aggregated recent_worker_usage.
	rec := httptest.NewRecorder()
	srv.getQuota(rec, httptest.NewRequest(http.MethodGet, "/api/quota?sync=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/quota?sync=1 status = %d", rec.Code)
	}
	var snap QuotaSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode /api/quota: %v", err)
	}
	if len(snap.RecentWorkerUsage) != 4 {
		t.Fatalf("recent_worker_usage len = %d, want 4: %+v", len(snap.RecentWorkerUsage), snap.RecentWorkerUsage)
	}
	// #0: agy gemini-4-neon-xhigh (count=3, last=-30m)
	if u := snap.RecentWorkerUsage[0]; u.Kind != "agy" || u.QuotaKind != "" || u.Model != "gemini-4-neon-xhigh" || u.Machine != "" || u.Count != 3 || u.LastUsedAt != now.Add(-30*time.Minute).Format(time.RFC3339) {
		t.Fatalf("recent_worker_usage[0] = %+v", u)
	}
	// #1: claude -> quota_kind=shared-gw (count=2, last=-15m beats codex -1h)
	if u := snap.RecentWorkerUsage[1]; u.Kind != "claude" || u.QuotaKind != "shared-gw" || u.Model != "claude-sonnet-4-6" || u.Machine != "" || u.Count != 2 || u.LastUsedAt != now.Add(-15*time.Minute).Format(time.RFC3339) {
		t.Fatalf("recent_worker_usage[1] = %+v", u)
	}
	// #2: codex gpt-5.4 (count=2, last=-1h)
	if u := snap.RecentWorkerUsage[2]; u.Kind != "codex" || u.QuotaKind != "" || u.Model != "gpt-5.4" || u.Machine != "" || u.Count != 2 {
		t.Fatalf("recent_worker_usage[2] = %+v", u)
	}
	// #3: remote claude on node-b (count=1, no local quota_kind override leakage)
	if u := snap.RecentWorkerUsage[3]; u.Kind != "claude" || u.QuotaKind != "" || u.Machine != "node-b" || u.Model != "sonnet" || u.Count != 1 {
		t.Fatalf("recent_worker_usage[3] = %+v", u)
	}

	// 2. Multi-machine GET /api/quota?machine=all&sync=1 also attaches hub's recent_worker_usage.
	recAll := httptest.NewRecorder()
	srv.getQuota(recAll, httptest.NewRequest(http.MethodGet, "/api/quota?machine=all&sync=1", nil))
	var snapAll QuotaSnapshot
	if err := json.Unmarshal(recAll.Body.Bytes(), &snapAll); err != nil {
		t.Fatalf("decode /api/quota?machine=all: %v", err)
	}
	if len(snapAll.RecentWorkerUsage) != 4 || snapAll.RecentWorkerUsage[0].Kind != "agy" || snapAll.RecentWorkerUsage[0].Count != 3 {
		t.Fatalf("machine=all recent_worker_usage = %+v", snapAll.RecentWorkerUsage)
	}

	// 3. POST /api/quota/refresh also attaches recent_worker_usage.
	recRef := httptest.NewRecorder()
	srv.refreshQuota(recRef, httptest.NewRequest(http.MethodPost, "/api/quota/refresh", nil))
	var snapRef QuotaSnapshot
	if err := json.Unmarshal(recRef.Body.Bytes(), &snapRef); err != nil {
		t.Fatalf("decode /api/quota/refresh: %v", err)
	}
	if len(snapRef.RecentWorkerUsage) != 4 || snapRef.RecentWorkerUsage[0].Count != 3 {
		t.Fatalf("refresh recent_worker_usage = %+v", snapRef.RecentWorkerUsage)
	}

	// 4. Empty / expired worker map omits recent_worker_usage from JSON cleanly.
	srv.sup.mu.Lock()
	srv.sup.st.Workers = map[string]*Worker{
		"only-old": {Name: "only-old", Kind: "codex", CreatedAt: now.Add(-14 * 24 * time.Hour)},
	}
	srv.sup.mu.Unlock()
	recEmpty := httptest.NewRecorder()
	srv.getQuota(recEmpty, httptest.NewRequest(http.MethodGet, "/api/quota", nil))
	if strings.Contains(recEmpty.Body.String(), "recent_worker_usage") {
		t.Fatalf("expected recent_worker_usage to be omitted when empty, got: %s", recEmpty.Body.String())
	}
}

func TestQuotaRecentWorkerUsageSSEBroadcast(t *testing.T) {
	t.Parallel()
	srv, sp, _, _, ts := newBroadcasterTestServer(t, 5*time.Millisecond, 30*time.Second)

	qm := srv.quotaMgr()
	qm.mu.Lock()
	qm.loaded = true
	qm.snapshot = QuotaSnapshot{
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Agents: []AgentQuota{{
			Kind: "codex", Name: "Codex", Status: "ok",
			Pools: []QuotaPool{{Windows: []QuotaWindow{{ID: "5h", Label: "5h", RemainingPct: 62}}}},
		}},
	}
	qm.mu.Unlock()

	frames, cancel := startSSETestReader(t, ts.URL+"/api/events", "tok")
	defer cancel()

	// Initial quota push has no recent_worker_usage yet.
	initFrame := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
		return f.event == "quota" && strings.Contains(f.data, `"codex"`)
	}, "initial quota event")
	if strings.Contains(initFrame.data, `"recent_worker_usage"`) {
		t.Fatalf("expected initial quota event to omit empty recent_worker_usage, got: %s", initFrame.data)
	}

	// Recording a recent worker and notifying quota pushes updated recent_worker_usage over SSE.
	sp.mu.Lock()
	sp.st.Workers["wk-codex-1"] = &Worker{
		Name:      "wk-codex-1",
		Kind:      "codex",
		Model:     "gpt-5.4",
		CreatedAt: time.Now().UTC().Add(-2 * time.Minute),
	}
	sp.mu.Unlock()
	srv.notifyQuotaWorkerUsage()

	updFrame := waitSSEFrame(t, frames, 3*time.Second, func(f sseFrame) bool {
		return f.event == "quota" && strings.Contains(f.data, `"recent_worker_usage"`)
	}, "updated quota event with recent_worker_usage")
	var snap QuotaSnapshot
	if err := json.Unmarshal([]byte(updFrame.data), &snap); err != nil {
		t.Fatalf("decode SSE quota event: %v", err)
	}
	if len(snap.RecentWorkerUsage) != 1 || snap.RecentWorkerUsage[0].Kind != "codex" || snap.RecentWorkerUsage[0].Model != "gpt-5.4" || snap.RecentWorkerUsage[0].Count != 1 {
		t.Fatalf("unexpected SSE recent_worker_usage: %+v", snap.RecentWorkerUsage)
	}
	display := snap.RecentWorkerUsage[0].Display
	if display == nil || display.Kind != "codex" || display.Pool != 0 || display.Window != 0 || snap.Agents[0].Display == nil {
		t.Fatalf("SSE event missing agent/worker quota display: %s", updFrame.data)
	}
}

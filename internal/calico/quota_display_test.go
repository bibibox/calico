package calico

import (
	"testing"
	"time"
)

func TestQuotaDisplayModelSelection(t *testing.T) {
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	past := now.Add(-time.Minute).Format(time.RFC3339)
	snap := QuotaSnapshot{Agents: []AgentQuota{
		{Kind: "agy", Status: "ok", Pools: []QuotaPool{
			{Group: "Gemini 4 Neon", Windows: []QuotaWindow{{ID: "5h", ResetsAt: &past}, {ID: "weekly", RemainingPct: 18}}},
			{Group: "Gemini 4", Windows: []QuotaWindow{{ID: "5h", RemainingPct: 70}}},
			{Group: "Gemini 3.8 Flash", Windows: []QuotaWindow{{ID: "5h", RemainingPct: 95}}},
			{Group: "Claude Opus", Windows: []QuotaWindow{{ID: "5h", RemainingPct: 42}}},
		}},
		{Kind: "claude", Status: "ok", Pools: []QuotaPool{
			{Windows: []QuotaWindow{
				{ID: "5h", RemainingPct: 45},
				{ID: "weekly", Model: "sonnet[effort=low]", RemainingPct: 15},
				{ID: "weekly", Model: "sonnet[effort=high]", RemainingPct: 35},
				{ID: "weekly", Model: "opus", RemainingPct: 90},
			}},
		}},
		{Kind: "codex", Status: "ok", Pools: []QuotaPool{
			{Windows: []QuotaWindow{{ID: "5h", RemainingPct: 80}}},
			{Models: []string{"gpt-5.3-codex-spark"}, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 8, Over: true}}},
		}},
	}}
	for _, tc := range []struct {
		agent  int
		model  string
		pool   int
		window int
		scoped bool
	}{
		{0, "google/gemini-4-neon-xhigh", 0, 1, true},
		{0, "gemini-4-carbon-high", 1, 0, true},
		{0, "gemini-3.8-flash-low", 2, 0, true},
		{0, "claude-4.6-opus-max", 3, 0, true},
		{0, "custom-model", 0, 1, false},
		{1, "sonnet[effort=high]", 0, 2, true},
		{1, "sonnet (low)", 0, 1, true},
		{1, "claude-opus-4-6", 0, 0, true},
		{2, "openai/gpt-5.4:high", 0, 0, false},
		{2, "gpt-5.3-codex-spark", 1, 0, true},
	} {
		projectQuotaDisplay(&snap, now, []string{tc.model})
		result := snap.Agents[tc.agent].Display.Models[tc.model]
		want := quotaWindowRef{Pool: tc.pool, Window: tc.window}
		if len(result.Windows) == 0 || result.Windows[0] != want || result.Scoped != tc.scoped {
			t.Errorf("model %q display = %+v, want first window %+v, scoped=%v", tc.model, result, want, tc.scoped)
		}
	}
}

func TestQuotaDisplayRecentWorkerBindings(t *testing.T) {
	makeAgent := func(kind string, pct int) []AgentQuota {
		return []AgentQuota{{Kind: kind, Status: "ok", AgentKinds: []string{"proxy"}, Pools: []QuotaPool{
			{Group: "Gemini", Windows: []QuotaWindow{{ID: "5h", RemainingPct: pct}}},
			{Group: "Third-Party", CompactFull: true, Windows: []QuotaWindow{{ID: "5h", RemainingPct: 100}}},
		}}}
	}
	snap := QuotaSnapshot{
		Machines: []MachineQuota{
			{Local: true, Online: true, Agents: makeAgent("gateway", 62)},
			{Machine: "node-a", Online: true, Agents: makeAgent("gateway", 0)},
			{Machine: "offline", Agents: makeAgent("gateway", 80)},
		},
		RecentWorkerUsage: []QuotaWorkerUsage{
			{Kind: "proxy", Model: "claude-opus-4-6", Count: 1},
			{Kind: "proxy", Model: "custom-v1", Count: 1},
			{Kind: "proxy", Count: 1},
			{Kind: "proxy", Machine: "node-a", Count: 1},
			{Kind: "proxy", Machine: "offline", Model: "gemini", Count: 1},
		},
	}
	projectQuotaDisplay(&snap, time.Now(), nil)
	for i, want := range []int{1, -1, 0, 1, -1} {
		got := snap.RecentWorkerUsage[i].Display
		if want < 0 && got != nil || want >= 0 && (got == nil || got.Kind != "gateway" || got.Pool != want) {
			t.Errorf("worker %d display = %+v, want pool %d", i, got, want)
		}
	}
}

func TestQuotaErrorScopeStructuredSignals(t *testing.T) {
	for _, tc := range []struct{ msg, want string }{
		{`HTTP 429: {"error":{"code":429,"model":"gemini-4-neon","message":"Try Claude"}}`, "gemini-4-neon"},
		{`{"model":"claude-sonnet-4-6","error":{"code":"insufficient_quota"}}`, "claude-sonnet-4-6"},
		{`{"error":{"status":"RESOURCE_EXHAUSTED","model":"gemini-4"}}`, "gemini-4"},
		{`{"error":{"code":503,"model":"gemini-4"}}`, ""},
		{"HTTP 429 Too Many Requests", ""},
		{"Gemini is available while Claude quota reached", ""},
	} {
		if got := quotaErrorScope(tc.msg); got != tc.want {
			t.Errorf("quotaErrorScope(%q) = %q, want %q", tc.msg, got, tc.want)
		}
	}
	msg := `{"error":{"code":"insufficient_quota","model":"claude-sonnet-4-6"}}`
	if quotaErrorMatchesActivePool(QuotaSnapshot{}, false, "agy", "gemini-4-neon", msg, time.Now()) {
		t.Fatal("a structured error for another sub-pool must not mark the current pool exhausted")
	}
}

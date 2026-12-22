package calico

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func pbTestVarint(v uint64) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v == 0 {
			out = append(out, b)
			return out
		}
		out = append(out, b|0x80)
	}
}

func pbTestFieldVarint(num int, v uint64) []byte {
	out := pbTestVarint(uint64(num<<3 | 0))
	return append(out, pbTestVarint(v)...)
}

func pbTestFieldBytes(num int, data []byte) []byte {
	out := pbTestVarint(uint64(num<<3 | 2))
	out = append(out, pbTestVarint(uint64(len(data)))...)
	return append(out, data...)
}

func buildTestAgyStepMeta(unixSec int64) []byte {
	ts := pbTestFieldVarint(1, uint64(unixSec))
	return pbTestFieldBytes(1, ts)
}

func buildTestAgyGenMeta(inTok, outTok, cachedTok uint64, reqID string, stepIdx string) []byte {
	var f4 []byte
	if inTok > 0 {
		f4 = append(f4, pbTestFieldVarint(2, inTok)...)
	}
	if outTok > 0 {
		f4 = append(f4, pbTestFieldVarint(3, outTok)...)
	}
	if cachedTok > 0 {
		f4 = append(f4, pbTestFieldVarint(5, cachedTok)...)
	}
	if reqID != "" {
		f4 = append(f4, pbTestFieldBytes(7, []byte(reqID))...)
	}
	var f1 []byte
	f1 = append(f1, pbTestFieldBytes(4, f4)...)
	if stepIdx != "" {
		var kv []byte
		kv = append(kv, pbTestFieldBytes(1, []byte("last_step_index"))...)
		kv = append(kv, pbTestFieldBytes(2, []byte(stepIdx))...)
		f1 = append(f1, pbTestFieldBytes(20, kv)...)
	}
	return pbTestFieldBytes(1, f1)
}

func createTestAgyDB(t *testing.T, dbPath string, steps map[int]int64, gens [][]byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(`CREATE TABLE steps (idx INTEGER PRIMARY KEY, metadata BLOB); CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB);`); err != nil {
		t.Fatal(err)
	}
	for idx, sec := range steps {
		if _, err := conn.Exec(`INSERT INTO steps(idx, metadata) VALUES(?, ?)`, idx, buildTestAgyStepMeta(sec)); err != nil {
			t.Fatal(err)
		}
	}
	for i, blob := range gens {
		if _, err := conn.Exec(`INSERT INTO gen_metadata(idx, data) VALUES(?, ?)`, i, blob); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTokenUsageCollectorMultiEngineDedupCacheAndRollover(t *testing.T) {
	home := t.TempDir()
	calicoDir := filepath.Join(home, ".calico")
	cacheDir := filepath.Join(calicoDir, "cache")
	claudeDir := filepath.Join(home, ".claude")
	codexDir := filepath.Join(home, ".codex")

	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	todayTS := now.Add(-1 * time.Hour)
	twoDaysAgoTS := now.AddDate(0, 0, -2)
	tenDaysAgoTS := now.AddDate(0, 0, -10)

	// 1. Claude Code JSONL: streaming duplicate message.id+requestId + oversized line + 2d ago + >7d old
	claudeProj := filepath.Join(claudeDir, "projects", "demo-proj")
	if err := os.MkdirAll(claudeProj, 0o755); err != nil {
		t.Fatal(err)
	}
	oversized := `{"type":"user","content":"` + strings.Repeat("x", tokenUsageMaxLineBytes+2048) + `"}`
	claudeLines := strings.Join([]string{
		// Streaming repeat 1 (partial output)
		`{"type":"assistant","timestamp":"` + todayTS.Format(time.RFC3339Nano) + `","requestId":"req-1","message":{"id":"msg-1","usage":{"input_tokens":1000,"cache_creation_input_tokens":200,"cache_read_input_tokens":300,"output_tokens":50}}}`,
		// Streaming repeat 2 (final larger output for same msg-1+req-1 -> must dedup, count 1600 not 3150)
		`{"type":"assistant","timestamp":"` + todayTS.Add(2*time.Second).Format(time.RFC3339Nano) + `","requestId":"req-1","message":{"id":"msg-1","usage":{"input_tokens":1000,"cache_creation_input_tokens":200,"cache_read_input_tokens":300,"output_tokens":100}}}`,
		// Oversized line must be skipped cleanly without aborting subsequent lines
		oversized,
		// 2 days ago turn: 500 + 250 = 750
		`{"type":"assistant","timestamp":"` + twoDaysAgoTS.Format(time.RFC3339Nano) + `","requestId":"req-2","message":{"id":"msg-2","usage":{"input_tokens":500,"output_tokens":250}}}`,
		// 10 days ago turn: must be excluded from 7d window
		`{"type":"assistant","timestamp":"` + tenDaysAgoTS.Format(time.RFC3339Nano) + `","requestId":"req-old","message":{"id":"msg-old","usage":{"input_tokens":99999,"output_tokens":1}}}`,
	}, "\n") + "\n"
	claudeFile := filepath.Join(claudeProj, "session-a.jsonl")
	if err := os.WriteFile(claudeFile, []byte(claudeLines), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(claudeFile, todayTS, todayTS)

	// 2. Codex rollout JSONL: cumulative total_token_usage with duplicate emission + multi-day
	codexSess := filepath.Join(codexDir, "sessions", "2026", "12", "06")
	if err := os.MkdirAll(codexSess, 0o755); err != nil {
		t.Fatal(err)
	}
	codexLines := strings.Join([]string{
		// Day -2: first cumulative total = 4000
		`{"timestamp":"` + twoDaysAgoTS.Format(time.RFC3339Nano) + `","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":4000},"last_token_usage":{"total_tokens":4000}}}}`,
		// Duplicate emission with same total 4000 -> delta 0
		`{"timestamp":"` + twoDaysAgoTS.Add(time.Second).Format(time.RFC3339Nano) + `","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":4000},"last_token_usage":{"total_tokens":4000}}}}`,
		// Today: total advances to 6500 -> delta 2500 attributed to today
		`{"timestamp":"` + todayTS.Format(time.RFC3339Nano) + `","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":6500},"last_token_usage":{"total_tokens":2500}}}}`,
	}, "\n") + "\n"
	codexFile := filepath.Join(codexSess, "rollout-2026-12-06T14-00-00-abc.jsonl")
	if err := os.WriteFile(codexFile, []byte(codexLines), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(codexFile, todayTS, todayTS)

	// 3. Antigravity DB (multi-day conversation with duplicate reqID in gen_metadata)
	agyDB := filepath.Join(home, ".gemini", "antigravity-cli", "conversations", "conv-1.db")
	createTestAgyDB(t, agyDB,
		map[int]int64{
			0: twoDaysAgoTS.Unix(),
			4: todayTS.Unix(),
		},
		[][]byte{
			// step 0 (2d ago): 1000 + 200 + 0 = 1200
			buildTestAgyGenMeta(1000, 200, 0, "agy-req-1", "0"),
			// duplicate reqID -> skipped
			buildTestAgyGenMeta(1000, 200, 0, "agy-req-1", "0"),
			// step 4 (today): 300 + 150 + 550 = 1000
			buildTestAgyGenMeta(300, 150, 550, "agy-req-2", "4"),
		},
	)
	_ = os.Chtimes(agyDB, todayTS, todayTS)

	// 4. Calico ACP/bridge JSONL (~/.calico/transcripts/custom/sess.jsonl)
	bridgeDir := filepath.Join(calicoDir, "transcripts", "custom")
	if err := os.MkdirAll(bridgeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bridgeLines := strings.Join([]string{
		`{"type":"usage","ts":` + strconvFormatInt64(todayTS.UnixMilli()) + `,"used":900,"input_tokens":800,"output_tokens":100}`,
		`{"type":"usage_update","timestamp":"` + twoDaysAgoTS.Format(time.RFC3339) + `","total_tokens":600}`,
	}, "\n") + "\n"
	bridgeFile := filepath.Join(bridgeDir, "sess-1.jsonl")
	if err := os.WriteFile(bridgeFile, []byte(bridgeLines), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(bridgeFile, todayTS, todayTS)

	curNow := now
	roots := tokenUsageRoots{
		home:            home,
		calicoDir:       calicoDir,
		cacheDir:        cacheDir,
		codexHome:       codexDir,
		claudeConfigDir: claudeDir,
	}
	col := newTokenUsageCollector(func() tokenUsageRoots { return roots }, func() time.Time { return curNow })

	got := col.Refresh(context.Background())
	if got == nil {
		t.Fatal("expected non-nil token usage summary")
	}
	// Expected today: claude 1600 + codex 2500 + agy 1000 + bridge 900 = 6000
	// Expected 2d ago: claude 750 + codex 4000 + agy 1200 + bridge 600 = 6550
	// Expected 7d total: 6000 + 6550 = 12550
	if got.TodayTokens != 6000 {
		t.Fatalf("TodayTokens = %d, want 6000", got.TodayTokens)
	}
	if got.WeekTokens != 12550 {
		t.Fatalf("WeekTokens = %d, want 12550", got.WeekTokens)
	}

	// Verify persisted disk cache has zero raw file paths (PII/path guardrail).
	diskBytes, err := os.ReadFile(filepath.Join(cacheDir, "token-usage.json"))
	if err != nil {
		t.Fatalf("expected persisted token-usage.json: %v", err)
	}
	diskStr := string(diskBytes)
	for _, forbidden := range []string{home, "session-a.jsonl", "rollout-", "conv-1.db", "sess-1.jsonl"} {
		if strings.Contains(diskStr, forbidden) {
			t.Fatalf("token-usage.json leaked raw path fragment %q", forbidden)
		}
	}

	// Restart recovery: a brand-new collector loads disk cache immediately (0ms).
	col2 := newTokenUsageCollector(func() tokenUsageRoots { return roots }, func() time.Time { return curNow })
	cached := col2.Cached(curNow)
	if cached == nil || cached.TodayTokens != 6000 || cached.WeekTokens != 12550 {
		t.Fatalf("cold restart Cached() = %+v, want today=6000 week=12550", cached)
	}

	// Midnight rollover: advancing 1 day drops yesterday from TodayTokens while preserving 7d total.
	nextDay := curNow.AddDate(0, 0, 1)
	rolled := col2.Cached(nextDay)
	if rolled == nil || rolled.TodayTokens != 0 || rolled.WeekTokens != 12550 {
		t.Fatalf("next-day Cached() = %+v, want today=0 week=12550", rolled)
	}

	// Incremental update: appending a new turn to bridge file updates totals without rescanning unchanged files.
	f, err := os.OpenFile(bridgeFile, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"type":"usage","ts":` + strconvFormatInt64(todayTS.Add(time.Minute).UnixMilli()) + `,"used":1000,"input_tokens":900,"output_tokens":100}` + "\n")
	_ = f.Close()
	_ = os.Chtimes(bridgeFile, todayTS.Add(time.Minute), todayTS.Add(time.Minute))

	updated := col.Refresh(context.Background())
	if updated == nil || updated.TodayTokens != 7000 || updated.WeekTokens != 13550 {
		t.Fatalf("after incremental append: got %+v, want today=7000 week=13550", updated)
	}
}

func strconvFormatInt64(v int64) string {
	return json.Number(strings.TrimSpace(string(mustMarshalJSON(v)))).String()
}

func mustMarshalJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func TestUsagePluginDiscoveryGenericAndSafe(t *testing.T) {
	home := t.TempDir()
	calicoDir := filepath.Join(home, ".calico")
	pluginsDir := filepath.Join(calicoDir, "plugins")

	writePlugin := func(id string, mf LocalPluginManifest, disabled bool) {
		t.Helper()
		dir := filepath.Join(pluginsDir, id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(mf)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		if disabled {
			mb, _ := json.Marshal(LocalPluginMeta{Managed: true, Disabled: true})
			if err := os.WriteFile(filepath.Join(dir, ".meta.json"), mb, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	// 1. Empty plugins dir -> nil
	pm := newLocalPluginManager(calicoDir, home, nil, nil, nil)
	if link := pm.DiscoverUsageLink(false, nil); link != nil {
		t.Fatalf("expected nil link with no plugins, got %+v", link)
	}

	// 2. Unrelated web-UI plugin -> nil (must never hijack footer)
	writePlugin("git-viewer", LocalPluginManifest{
		ID:          "git-viewer",
		Name:        "Git Viewer",
		Description: "Browse local git repositories and commits in a web UI.",
		Kind:        "service",
		Version:     "1.0.0",
		WebURL:      "http://127.0.0.1:8123/",
	}, false)
	pm.mu.Lock()
	pm.probeCache["git-viewer"] = cachedPluginProbe{at: time.Now(), state: "connected", enabled: true}
	pm.mu.Unlock()
	if link := pm.DiscoverUsageLink(false, nil); link != nil {
		t.Fatalf("unrelated web plugin must not match, got %+v", link)
	}

	// Names, descriptions and generic tags do not opt in to the quota footer.
	board := LocalPluginManifest{
		ID:          "usage-board",
		Name:        "Usage Board",
		Subtitle:    "Local token usage & leaderboard",
		Description: "用量统计 · Read-only local dashboard for daily token stats.",
		Kind:        "service",
		Version:     "1.0.0",
		Keywords:    []string{"analytics", "leaderboard"},
		WebURL:      "http://127.0.0.1:8234/",
	}
	writePlugin("usage-board", board, false)
	pm.mu.Lock()
	pm.probeCache["usage-board"] = cachedPluginProbe{at: time.Now(), state: "connected", enabled: true}
	pm.mu.Unlock()
	if link := pm.DiscoverUsageLink(false, nil); link != nil {
		t.Fatalf("usage plugin without footer opt-in must not match, got %+v", link)
	}

	board.Keywords = []string{"quota_footer"}
	writePlugin("usage-board", board, false)
	pm.mu.Lock()
	pm.probeCache["usage-board"] = cachedPluginProbe{at: time.Now(), state: "disabled", enabled: false}
	pm.mu.Unlock()
	if link := pm.DiscoverUsageLink(false, nil); link != nil {
		t.Fatalf("stopped service plugin must not return link, got %+v", link)
	}

	// 4. Same service plugin when running -> dynamically returns its own display name + proxy route
	pm.mu.Lock()
	pm.probeCache["usage-board"] = cachedPluginProbe{at: time.Now(), state: "connected", enabled: true}
	pm.mu.Unlock()
	link := pm.DiscoverUsageLink(false, nil)
	if link == nil || link.PluginID != "usage-board" || link.Name != "Usage Board" || link.URL != "/plugins/usage-board/" {
		t.Fatalf("unexpected declared usage link: %+v", link)
	}

	// A declared service retains priority over a declared provider.
	insights := LocalPluginManifest{
		ID:          "token-insights",
		Name:        "Token Insights",
		Description: "Personal analytics page.",
		Kind:        "provider",
		Version:     "1.0.0",
		Keywords:    []string{"quota-footer", "analytics"},
		WebURL:      "https://stats.example.com/overview",
	}
	writePlugin("token-insights", insights, false)
	link2 := pm.DiscoverUsageLink(false, nil)
	if link2 == nil || link2.PluginID != "usage-board" {
		t.Fatalf("declared service should win priority, got %+v", link2)
	}

	writePlugin("usage-board", board, true)
	link3 := pm.DiscoverUsageLink(false, nil)
	if link3 == nil || link3.PluginID != "token-insights" || link3.Name != "Token Insights" || link3.URL != "https://stats.example.com/overview" {
		t.Fatalf("expected declared HTTPS provider when service is disabled, got %+v", link3)
	}

	// 7. Non-loopback http:// URL must be rejected
	if href := quotaUsageLinkHref("bad-http", "http://example.com/stats"); href != "" {
		t.Fatalf("non-loopback http URL must be rejected, got %q", href)
	}
}

func TestQuotaAPITokenUsageOmittedWhenEmptyAndAggregatedMultiMachine(t *testing.T) {
	// 1. Empty transcripts & no plugins: token_usage and usage_link must be omitted from JSON
	emptyHome := t.TempDir()
	emptyDir := filepath.Join(emptyHome, ".calico")
	qmEmpty := newQuotaManager(emptyHome, emptyDir)
	qmEmpty.detect = func() []string { return nil }
	sEmpty := &Server{home: emptyHome, quotaDir: emptyDir, quota: qmEmpty}

	rec := httptest.NewRecorder()
	sEmpty.getQuota(rec, httptest.NewRequest(http.MethodGet, "/api/quota?sync=1", nil))
	if rec.Code != 200 {
		t.Fatalf("GET /api/quota status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), `"token_usage"`) || strings.Contains(rec.Body.String(), `"usage_link"`) {
		t.Fatalf("empty data must omit token_usage and usage_link, got: %s", rec.Body.String())
	}

	// 2. Local transcripts + running usage plugin + remote node with token_usage -> aggregated cleanly
	home := t.TempDir()
	calicoDir := filepath.Join(home, ".calico")
	now := time.Date(2026, 12, 6, 16, 0, 0, 0, time.UTC)

	bridgeDir := filepath.Join(calicoDir, "transcripts", "acp")
	if err := os.MkdirAll(bridgeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bFile := filepath.Join(bridgeDir, "s1.jsonl")
	bContent := `{"type":"usage","ts":` + strconvFormatInt64(now.Add(-10*time.Minute).UnixMilli()) + `,"used":500000}` + "\n" +
		`{"type":"usage","ts":` + strconvFormatInt64(now.AddDate(0, 0, -3).UnixMilli()) + `,"used":1500000}` + "\n"
	if err := os.WriteFile(bFile, []byte(bContent), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(bFile, now, now)

	// Install a generic usage plugin
	plgDir := filepath.Join(calicoDir, "plugins", "local-stats")
	if err := os.MkdirAll(plgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	plgJSON, _ := json.Marshal(LocalPluginManifest{
		ID:          "local-stats",
		Name:        "Stats Deck",
		Description: "Local token usage stats.",
		Kind:        "service",
		Version:     "1.0.0",
		Keywords:    []string{"token-usage"},
		WebURL:      "http://127.0.0.1:9191/",
	})
	if err := os.WriteFile(filepath.Join(plgDir, "plugin.json"), plgJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	pm := newLocalPluginManager(calicoDir, home, nil, nil, nil)
	pm.mu.Lock()
	pm.probeCache["local-stats"] = cachedPluginProbe{at: now, state: "connected", enabled: true}
	pm.mu.Unlock()

	qm := newQuotaManager(home, calicoDir)
	qm.now = func() time.Time { return now }
	qm.detect = func() []string { return nil }
	qm.pluginMgr = pm

	// Single-machine sync fetch
	snap := qm.Get(context.Background(), true)
	if snap.TokenUsage == nil || snap.TokenUsage.TodayTokens != 500000 || snap.TokenUsage.WeekTokens != 2000000 {
		t.Fatalf("unexpected local TokenUsage: %+v", snap.TokenUsage)
	}
	if snap.UsageLink == nil || snap.UsageLink.Name != "Stats Deck" || snap.UsageLink.URL != "/plugins/local-stats/" {
		t.Fatalf("unexpected local UsageLink: %+v", snap.UsageLink)
	}

	// Non-blocking GET on warm cache must return immediately with cached values
	warm := qm.Get(context.Background(), false)
	if warm.TokenUsage == nil || warm.TokenUsage.TodayTokens != 500000 || warm.UsageLink == nil {
		t.Fatalf("warm Get() lost token_usage or usage_link: %+v", warm)
	}

	// Verify non-blocking cold Get returns immediately, populates asynchronously, and notifies subscribers.
	coldHome := t.TempDir()
	coldDir := filepath.Join(coldHome, ".calico")
	coldBridgeDir := filepath.Join(coldDir, "transcripts", "acp")
	if err := os.MkdirAll(coldBridgeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	coldFile := filepath.Join(coldBridgeDir, "cold.jsonl")
	if err := os.WriteFile(coldFile, []byte(`{"type":"usage","ts":`+strconvFormatInt64(now.Add(-5*time.Minute).UnixMilli())+`,"used":123456}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(coldFile, now, now)

	qmCold := newQuotaManager(coldHome, coldDir)
	qmCold.now = func() time.Time { return now }
	qmCold.detect = func() []string { return nil }
	// Seed a fresh quota snapshot so Get(false) takes the 0ms non-stale path and triggers async token scan.
	qmCold.mu.Lock()
	qmCold.loaded = true
	qmCold.fetchedAt = now
	qmCold.snapshot = QuotaSnapshot{UpdatedAt: now.UTC().Format(time.RFC3339), Agents: []AgentQuota{}}
	qmCold.mu.Unlock()

	subCh, unsub := qmCold.subscribe()
	defer unsub()

	start := time.Now()
	_ = qmCold.Get(context.Background(), false)
	if dur := time.Since(start); dur > 500*time.Millisecond {
		t.Fatalf("non-blocking Get took too long: %s", dur)
	}
	select {
	case <-subCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for async token usage notification")
	}
	cachedAfter, ok := qmCold.CachedSnapshot()
	if !ok || cachedAfter.TokenUsage == nil || cachedAfter.TokenUsage.TodayTokens != 123456 || cachedAfter.TokenUsage.WeekTokens != 123456 {
		t.Fatalf("CachedSnapshot after async scan = %+v (ok=%v), want today=123456 week=123456", cachedAfter.TokenUsage, ok)
	}

	// Verify remote node merge logic directly
	merged := mergeQuotaTokenUsage(
		snap.TokenUsage,
		&QuotaTokenUsage{TodayTokens: 300000, WeekTokens: 1000000},
	)
	if merged == nil || merged.TodayTokens != 800000 || merged.WeekTokens != 3000000 {
		t.Fatalf("merged multi-machine TokenUsage = %+v, want today=800000 week=3000000", merged)
	}
}

func TestWebQuotaTokenFooterContracts(t *testing.T) {
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const cssSrc = fs.readFileSync("web/quota.css", "utf8");
const jsSrc = fs.readFileSync("web/quota.js", "utf8");
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const goTokSrc = fs.readFileSync("internal/calico/token_usage.go", "utf8");

// 1. Static HTML / CSS / Open-source cleanliness contracts
assert.ok(htmlSrc.includes('id="qp-usage-row"') && htmlSrc.includes('id="qp-usage-summary"') && htmlSrc.includes('id="qp-usage-link"'), "web/index.html must include quota footer usage row & link");

assert.ok(cssSrc.includes(".qp-usage-row") && cssSrc.includes(".qp-usage-link") && cssSrc.includes("font-variant-numeric: tabular-nums"), "quota.css must style usage footer row with tabular-nums");
assert.ok(cssSrc.includes(".qp-usage-link:focus-visible") && cssSrc.includes("min-block-size: 24px"), "usage link must have :focus-visible ring and >=24px target size");
assert.ok(cssSrc.includes("forced-colors: active") && cssSrc.includes("color: LinkText"), "usage link must support forced-colors mode");
assert.ok(cssSrc.includes("prefers-contrast: more"), "usage footer must reinforce contrast for prefers-contrast: more");

// Bilingual parity for new i18n keys
for (const k of ["quota.usageBoth", "quota.usageToday", "quota.usageWeek", "quota.usageLinkTitle"]) {
  assert.strictEqual(i18nSrc.split('"' + k + '":').length - 1, 2, "i18n.js must define both zh and en for " + k);
}

// Open-source guardrail: no hardcoded loopback/private URLs in token footer sources
for (const [name, src] of [["token_usage.go", goTokSrc], ["web/quota.js", jsSrc], ["web/quota.css", cssSrc]]) {
  assert.ok(!/https?:\/\/(?:127\.0\.0\.1|localhost|10\.\d+\.\d+\.\d+|192\.168\.)/i.test(src), name + " must never hardcode local or private plugin URLs");
}

// 2. Runtime VM tests for web/quota.js
function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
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
    removeAttribute(k) { attrs.delete(k); },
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
const doc = {
  querySelector: (sel) => getEl(sel),
  querySelectorAll: () => [],
  createElement: (t) => makeEl(t),
  body: { append() {} },
  addEventListener() {},
};
let lang = "zh";
const dict = {
  zh: {
    "quota.usageBoth": "今天 {today} · 近 7 天 {week} tok",
    "quota.usageToday": "今天 {today} tok",
    "quota.usageWeek": "近 7 天 {week} tok",
    "quota.usageLinkTitle": "打开 {name}",
  },
  en: {
    "quota.usageBoth": "Today {today} · 7d {week} tok",
    "quota.usageToday": "Today {today} tok",
    "quota.usageWeek": "7d {week} tok",
    "quota.usageLinkTitle": "Open {name}",
  },
};
const ctx = {
  console, Math, Date, JSON, Set, Map, Array, Object, Number, String, Boolean, URL, Promise,
  setInterval: () => 1, clearInterval() {}, setTimeout: () => 1, clearTimeout() {},
  CSS: { supports: () => true },
  matchMedia: () => ({ matches: false }),
  document: doc,
};
ctx.window = {
  innerWidth: 1440, innerHeight: 900,
  addEventListener() {},
  CalicoI18n: {
    t(key, vars, fb) {
      const tpl = (dict[lang] && dict[lang][key]) || fb || key;
      return !vars ? tpl : tpl.replace(/\{([a-zA-Z0-9_]+)\}/g, (m, k) => (vars[k] !== undefined ? String(vars[k]) : m));
    },
  },
};
vm.createContext(ctx);
vm.runInContext(jsSrc, ctx);
const Q = ctx.window.__calicoQuota;

// Compact formatter edge cases
assert.strictEqual(Q.formatCompactTokens(0), "");
assert.strictEqual(Q.formatCompactTokens(-100), "");
assert.strictEqual(Q.formatCompactTokens(420), "420");
assert.strictEqual(Q.formatCompactTokens(999.6), "1K");
assert.strictEqual(Q.formatCompactTokens(1000), "1K");
assert.strictEqual(Q.formatCompactTokens(12400), "12.4K");
assert.strictEqual(Q.formatCompactTokens(84000), "84K");
assert.strictEqual(Q.formatCompactTokens(999600), "1M");
assert.strictEqual(Q.formatCompactTokens(12400000), "12.4M");
assert.strictEqual(Q.formatCompactTokens(84000000), "84M");
assert.strictEqual(Q.formatCompactTokens(1250000000), "1.3B");

// Bilingual summary formatting & graceful zero omission
assert.strictEqual(Q.formatTokenUsageSummary({ today_tokens: 12400000, week_tokens: 84000000 }), "今天 12.4M · 近 7 天 84M tok");
assert.strictEqual(Q.formatTokenUsageSummary({ today_tokens: 0, week_tokens: 84000000 }), "近 7 天 84M tok");
assert.strictEqual(Q.formatTokenUsageSummary({ today_tokens: 12400000, week_tokens: 0 }), "今天 12.4M tok");
assert.strictEqual(Q.formatTokenUsageSummary({ today_tokens: 0, week_tokens: 0 }), "");
assert.strictEqual(Q.formatTokenUsageSummary(null), "");
lang = "en";
assert.strictEqual(Q.formatTokenUsageSummary({ today_tokens: 12400000, week_tokens: 84000000 }), "Today 12.4M · 7d 84M tok");
assert.strictEqual(Q.formatTokenUsageSummary({ today_tokens: 0, week_tokens: 84000000 }), "7d 84M tok");
lang = "zh";

// Usage link URL safety allowlist
assert.strictEqual(Q.isSafeUsageLinkURL("/plugins/my-stats/"), true);
assert.strictEqual(Q.isSafeUsageLinkURL("https://usage.example.com/"), true);
assert.strictEqual(Q.isSafeUsageLinkURL("http://example.com/"), false);
assert.strictEqual(Q.isSafeUsageLinkURL("javascript:alert(1)"), false);
assert.strictEqual(Q.isSafeUsageLinkURL("/plugins/../etc/"), false);

// DOM rendering across all 4 states
Q.init({ api: async () => ({ updated_at: "2026-12-06T10:00:00Z", agents: [] }), toast() {} });
const baseAgent = { kind: "codex", name: "Codex", plan: "Plus", status: "ok", pools: [{ group: "", windows: [{ id: "5h", label: "5 小时窗口", remaining_pct: 75 }] }] };

// State 1: no token_usage and no usage_link -> footer row completely hidden
Q.onEvent({ updated_at: "2026-12-06T10:00:00Z", agents: [baseAgent] });
Q.open(getEl("#nav-quota"));
assert.strictEqual(getEl("#qp-usage-row").hidden, true);
assert.strictEqual(getEl("#qp-usage-summary").hidden, true);
assert.strictEqual(getEl("#qp-usage-link").hidden, true);

// State 2: token_usage only (no plugin) -> summary visible, link hidden, zero tokens inside engine cards
Q.onEvent({
  updated_at: "2026-12-06T10:00:00Z",
  agents: [baseAgent],
  token_usage: { today_tokens: 12400000, week_tokens: 84000000 },
});
assert.strictEqual(getEl("#qp-usage-row").hidden, false);
assert.strictEqual(getEl("#qp-usage-summary").hidden, false);
assert.strictEqual(getEl("#qp-usage-summary").textContent, "今天 12.4M · 近 7 天 84M tok");
assert.strictEqual(getEl("#qp-usage-link").hidden, true);
assert.ok(!getEl("#qp-body").innerHTML.includes("12.4M") && !getEl("#qp-body").innerHTML.includes("84M"), "engine cards must have ZERO token numbers");

// State 3: token_usage + valid plugin link -> both visible with dynamic plugin name
Q.onEvent({
  updated_at: "2026-12-06T10:00:00Z",
  agents: [baseAgent],
  token_usage: { today_tokens: 12400000, week_tokens: 84000000 },
  usage_link: { plugin_id: "stats-board", name: "My Usage Board", url: "/plugins/stats-board/" },
});
assert.strictEqual(getEl("#qp-usage-row").hidden, false);
assert.strictEqual(getEl("#qp-usage-link").hidden, false);
assert.strictEqual(getEl("#qp-usage-link").getAttribute("href"), "/plugins/stats-board/");
assert.strictEqual(getEl("#qp-usage-link-name").textContent, "My Usage Board");
assert.strictEqual(getEl("#qp-usage-link").title, "打开 My Usage Board");

// Language toggle immediately updates summary & link title
lang = "en";
Q.onLangChange();
assert.strictEqual(getEl("#qp-usage-summary").textContent, "Today 12.4M · 7d 84M tok");
assert.strictEqual(getEl("#qp-usage-link").title, "Open My Usage Board");
lang = "zh";
Q.onLangChange();

// State 4: unsafe plugin URL is rejected cleanly
Q.onEvent({
  updated_at: "2026-12-06T10:00:00Z",
  agents: [baseAgent],
  token_usage: { today_tokens: 0, week_tokens: 84000000 },
  usage_link: { plugin_id: "evil", name: "Bad", url: "javascript:alert(1)" },
});
assert.strictEqual(getEl("#qp-usage-row").hidden, false);
assert.strictEqual(getEl("#qp-usage-summary").textContent, "近 7 天 84M tok");
assert.strictEqual(getEl("#qp-usage-link").hidden, true);

// State 5: multi-machine SSE local merge preserves remote machine token usage
Q.onEvent({
  updated_at: "2026-12-06T10:00:00Z",
  agents: [baseAgent],
  token_usage: { today_tokens: 10000000, week_tokens: 50000000 },
  machines: [
    { machine: "", name: "hub", local: true, online: true, agents: [baseAgent], token_usage: { today_tokens: 6000000, week_tokens: 30000000 } },
    { machine: "mac", name: "Mac", local: false, online: true, agents: [baseAgent], token_usage: { today_tokens: 4000000, week_tokens: 20000000 } },
  ],
});
assert.strictEqual(getEl("#qp-usage-summary").textContent, "今天 10M · 近 7 天 50M tok");
// Local SSE update arrives (no machines field): local updates from 6M->8M, remote 4M preserved -> 12M!
Q.onEvent({
  updated_at: "2026-12-06T10:01:00Z",
  agents: [baseAgent],
  token_usage: { today_tokens: 8000000, week_tokens: 32000000 },
  usage_link: { plugin_id: "stats-board", name: "Stats Deck", url: "/plugins/stats-board/" },
});
assert.strictEqual(getEl("#qp-usage-summary").textContent, "今天 12M · 近 7 天 52M tok");
assert.strictEqual(getEl("#qp-usage-link").hidden, false);
assert.strictEqual(getEl("#qp-usage-link-name").textContent, "Stats Deck");
`
	if out, err := runNodeTest(t, filepath.Join("..", ".."), script); err != nil {
		t.Fatalf("quota token footer contracts failed: %v\n%s", err, out)
	}
}

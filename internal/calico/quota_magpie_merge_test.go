package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Keep every package test hermetic: full quota refreshes must never reach a
// real Magpie discovered from the developer's Claude Code or Codex config.
func init() { quotaMagpieAutoDiscover = false }

// magpieRotatedKey is a second Magpie-issued key: same gateway, new credential.
const magpieRotatedKey = "sk-magpie-key-fedcba9876543210fedcba9876543210fedcba9876543210"

func magpieTestAccount(kind string, remaining int) AgentQuota {
	return AgentQuota{
		Kind: kind, Name: "Claude · Ultra", Status: "ok", Source: "magpie",
		UpdatedAt: "2026-12-16T06:37:27Z",
		Pools:     []QuotaPool{{Windows: []QuotaWindow{{ID: "5h", Label: "5 小时", RemainingPct: remaining}}}},
	}
}

func magpieRemaining(t *testing.T, m MagpieQuota) int {
	t.Helper()
	if len(m.Accounts) == 0 || len(m.Accounts[0].Pools) == 0 {
		t.Fatalf("magpie %q has no account pools: %+v", m.SourceID, m)
	}
	return m.Accounts[0].Pools[0].Windows[0].RemainingPct
}

func TestMagpieManualRefreshIsolationOrderingAndRetention(t *testing.T) {
	dataDir := t.TempDir()
	var nowMu sync.Mutex
	cur := time.Date(2026, 12, 16, 7, 0, 0, 0, time.UTC)
	now := func() time.Time { nowMu.Lock(); defer nowMu.Unlock(); return cur }
	advance := func(d time.Duration) { nowMu.Lock(); cur = cur.Add(d); nowMu.Unlock() }

	qm := newQuotaManager(t.TempDir(), dataDir)
	qm.now = now
	qm.detect = func() []string { return []string{"codex"} }
	var codexCalls atomic.Int32
	qm.collectors = map[string]quotaCollectorFunc{"codex": func(context.Context) AgentQuota {
		codexCalls.Add(1)
		return AgentQuota{Kind: "codex", Name: "Codex", Status: "ok", Pools: []QuotaPool{{Windows: []QuotaWindow{{ID: "5h", RemainingPct: 50}}}}}
	}}
	qm.magpieList = func() []magpieSource {
		return []magpieSource{{id: "magpie", name: "Magpie", key: magpieFakeKey, claudeGateway: true}}
	}

	var (
		stubMu          sync.Mutex
		getPct, postPct = 80, 60
		postFail        bool
		getGate         chan struct{}
		gets, posts     atomic.Int32
		getEntered      = make(chan struct{}, 1)
	)
	qm.magpieRead = func(ctx context.Context, src magpieSource, refresh bool) (MagpieQuota, bool) {
		stubMu.Lock()
		pct, gate, fail := getPct, getGate, postFail
		if refresh {
			pct, gate = postPct, nil
			posts.Add(1)
		} else {
			gets.Add(1)
		}
		stubMu.Unlock()
		if gate != nil {
			getEntered <- struct{}{}
			<-gate
		}
		q := MagpieQuota{SourceID: src.id, Name: src.name, InstanceID: "inst", ViewID: magpieViewID("inst", src.key),
			FetchedAt: now().Format(time.RFC3339Nano), ClaudeGateway: true, Accounts: []AgentQuota{}}
		if refresh && fail {
			q.Error = "Magpie 响应超时"
			return q, true
		}
		q.Accounts = []AgentQuota{magpieTestAccount("claude-1", pct)}
		return q, true
	}
	ctx := context.Background()

	// 1. A normal refresh only GETs the cached cards and keeps Magpie out of agents.
	snap := qm.Get(ctx, true)
	if len(snap.Agents) != 1 || snap.Agents[0].Kind != "codex" || len(snap.Magpies) != 1 {
		t.Fatalf("magpie must sit beside agents, got agents=%+v magpies=%+v", snap.Agents, snap.Magpies)
	}
	if magpieRemaining(t, snap.Magpies[0]) != 80 || posts.Load() != 0 || gets.Load() != 1 || !snap.Magpies[0].ClaudeGateway {
		t.Fatalf("normal refresh: magpie=%+v gets=%d posts=%d", snap.Magpies[0], gets.Load(), posts.Load())
	}
	globalUpdated := snap.UpdatedAt

	// 2. A manual Magpie refresh touches only that source and notifies SSE.
	sub, unsub := qm.subscribe()
	defer unsub()
	advance(10 * time.Second)
	m, ok := qm.RefreshMagpie(ctx, "magpie")
	if !ok || magpieRemaining(t, m) != 60 || m.RefreshCooldownSec != 30 || posts.Load() != 1 || codexCalls.Load() != 1 {
		t.Fatalf("manual refresh: ok=%v magpie=%+v posts=%d codex=%d", ok, m, posts.Load(), codexCalls.Load())
	}
	select {
	case <-sub:
	case <-time.After(time.Second):
		t.Fatal("manual Magpie refresh did not notify subscribers")
	}
	snap = qm.Get(ctx, false)
	if snap.UpdatedAt != globalUpdated || snap.RefreshCooldownSec != 0 || snap.Refreshing ||
		snap.Magpies[0].RefreshCooldownSec != 30 || magpieRemaining(t, snap.Magpies[0]) != 60 {
		t.Fatalf("manual refresh leaked into global state: %+v", snap)
	}

	// 3. Its own 30s cooldown blocks a second POST.
	advance(10 * time.Second)
	if m, _ = qm.RefreshMagpie(ctx, "magpie"); posts.Load() != 1 || m.RefreshCooldownSec != 20 || magpieRemaining(t, m) != 60 {
		t.Fatalf("cooldown: posts=%d magpie=%+v", posts.Load(), m)
	}

	// 4. A full-refresh GET that started before a manual refresh never lands after it.
	advance(25 * time.Second)
	gate := make(chan struct{})
	stubMu.Lock()
	getPct, postPct, getGate = 99, 11, gate
	stubMu.Unlock()
	fullDone := make(chan struct{})
	go func() { qm.Refresh(ctx); close(fullDone) }()
	<-getEntered
	stubMu.Lock()
	getGate = nil
	stubMu.Unlock()
	if m, _ = qm.RefreshMagpie(ctx, "magpie"); magpieRemaining(t, m) != 11 {
		t.Fatalf("manual refresh during full refresh: %+v", m)
	}
	close(gate)
	<-fullDone
	snap = qm.Get(ctx, false)
	if magpieRemaining(t, snap.Magpies[0]) != 11 || codexCalls.Load() != 2 || snap.UpdatedAt == globalUpdated {
		t.Fatalf("older GET overwrote manual refresh: magpie=%+v codex=%d", snap.Magpies[0], codexCalls.Load())
	}

	// 5. A failed refresh keeps the last numbers, marked stale with a hint.
	advance(31 * time.Second)
	stubMu.Lock()
	postFail = true
	stubMu.Unlock()
	if m, _ = qm.RefreshMagpie(ctx, "magpie"); m.Error == "" || !m.Stale || magpieRemaining(t, m) != 11 || !m.ClaudeGateway {
		t.Fatalf("failed refresh should keep old cards: %+v", m)
	}
	if _, ok := qm.RefreshMagpie(ctx, "missing"); ok {
		t.Fatal("refresh of an unknown source must report not found")
	}

	// 6. The disk cache reloads Magpie for SSE. A passed Magpie reset schedules a
	// re-read but never marks the agent snapshot stale: routing and fallback read it.
	qm2 := newQuotaManager(t.TempDir(), dataDir)
	qm2.now = now
	cached, ok := qm2.CachedSnapshot()
	if !ok || len(cached.Magpies) != 1 || magpieRemaining(t, cached.Magpies[0]) != 11 || !cached.Magpies[0].Stale || cached.Stale {
		t.Fatalf("disk reload: ok=%v snap=%+v", ok, cached)
	}
	fetched, _ := time.Parse(time.RFC3339, cached.UpdatedAt)
	reset := fetched.Add(20 * time.Second).Format(time.RFC3339)
	qm.mu.Lock()
	qm.magpies[0].Accounts[0].Pools[0].Windows[0].ResetsAt = &reset
	stale := qm.isStaleLocked(now())
	qm.mu.Unlock()
	snap = qm.Get(ctx, false)
	if stale || snap.Stale || !snap.Refreshing {
		t.Fatalf("a passed Magpie reset should re-read without marking agents stale: stale=%v snap=%+v", stale, snap)
	}
	for i := 0; i < 500 && qm.Get(ctx, false).Refreshing; i++ {
		time.Sleep(time.Millisecond) // let that re-read finish before the temp dirs go
	}
}

func TestMagpieWorkerSettledOwnDebounce(t *testing.T) {
	var nowMu sync.Mutex
	cur := time.Date(2026, 12, 16, 7, 0, 0, 0, time.UTC)
	now := func() time.Time { nowMu.Lock(); defer nowMu.Unlock(); return cur }
	advance := func(d time.Duration) { nowMu.Lock(); cur = cur.Add(d); nowMu.Unlock() }

	qm := newQuotaManager(t.TempDir(), t.TempDir())
	qm.now = now
	qm.claudeConfigDir, qm.codexHome = t.TempDir(), t.TempDir()
	stub := func(kind string) quotaCollectorFunc {
		return func(context.Context) AgentQuota { return AgentQuota{Kind: kind, Name: kind, Status: "degraded"} }
	}
	qm.collectors = map[string]quotaCollectorFunc{"agy": stub("agy"), "codex": stub("codex"), "claude": stub("claude"), "cursor": stub("cursor")}
	qm.magpieList = func() []magpieSource { return []magpieSource{{id: "magpie", name: "Magpie"}} }
	var gets, posts atomic.Int32
	qm.magpieRead = func(_ context.Context, src magpieSource, refresh bool) (MagpieQuota, bool) {
		if refresh {
			posts.Add(1)
		}
		gets.Add(1)
		return MagpieQuota{SourceID: src.id, Accounts: []AgentQuota{magpieTestAccount("claude-1", 70)}}, true
	}
	settle := func(kind string, want int32) {
		t.Helper()
		qm.OnWorkerSettled(kind)
		for i := 0; i < 100 && gets.Load() < want; i++ {
			time.Sleep(5 * time.Millisecond)
		}
		time.Sleep(20 * time.Millisecond)
		if got := gets.Load(); got != want {
			t.Fatalf("after %s settled: magpie reads=%d, want %d", kind, got, want)
		}
	}

	settle("codex", 1)
	advance(time.Minute)
	settle("claude", 1) // Claude's local fast path does not bypass the Magpie debounce.
	advance(5 * time.Minute)
	settle("cursor", 1) // Not served by Magpie.
	settle("agy", 2)
	if posts.Load() != 0 {
		t.Fatalf("worker-triggered reads must never POST, got %d", posts.Load())
	}
	if snap, ok := qm.CachedSnapshot(); !ok || len(snap.Magpies) != 1 || magpieRemaining(t, snap.Magpies[0]) != 70 {
		t.Fatalf("worker read not cached: ok=%v snap=%+v", ok, snap)
	}
}

// Accounts are identified by Magpie, not by Calico: a kind is a per-source
// ordinal, so no reading may ever be moved from one account to another.
func TestMagpieReconcileKeepsAccountsApart(t *testing.T) {
	now := time.Date(2026, 12, 16, 7, 0, 0, 0, time.UTC)
	src := magpieSource{id: "magpie", name: "Magpie", key: magpieFakeKey, claudeGateway: true}
	prev := MagpieQuota{
		SourceID: "magpie", Name: "Magpie", InstanceID: "inst", ViewID: magpieViewID("inst", src.key),
		FetchedAt: "2026-12-16T06:59:00Z", ClaudeGateway: true,
		Accounts: []AgentQuota{magpieTestAccount("claude", 80), magpieTestAccount("claude-2", 12)},
	}
	read := func(s magpieSource, q MagpieQuota) MagpieQuota {
		t.Helper()
		got, keep := reconcileMagpie(prev, true, magpieRead{src: s, quota: q, ok: true, ticket: 1}, now)
		if !keep {
			t.Fatalf("reconcile dropped a configured source: %+v", q)
		}
		return got
	}

	// A returned card list is authoritative: an account Magpie could not read
	// keeps its own empty reading even when a same-kind account existed before.
	unread := AgentQuota{Kind: "claude", Name: "Claude", Status: "error", Source: "magpie", Stale: true, Note: "Magpie 暂未读到该账号额度"}
	got := read(src, MagpieQuota{FetchedAt: "2026-12-16T07:00:00Z", Accounts: []AgentQuota{unread, magpieTestAccount("claude-2", 55)}})
	if len(got.Accounts) != 2 || got.Accounts[0].Status != "error" || len(got.Accounts[0].Pools) != 0 ||
		got.Accounts[1].Pools[0].Windows[0].RemainingPct != 55 {
		t.Fatalf("a read account must not borrow another account's numbers: %+v", got.Accounts)
	}

	// A source-level network failure carries no cards: keep the last numbers, stale.
	got = read(src, MagpieQuota{Error: string(errMagpieUnreachable), Accounts: []AgentQuota{}})
	if !got.Stale || got.Error != string(errMagpieUnreachable) || len(got.Accounts) != 2 ||
		got.Accounts[0].Pools[0].Windows[0].RemainingPct != 80 || got.FetchedAt != prev.FetchedAt {
		t.Fatalf("network failure should keep the previous cards: %+v", got)
	}

	// Rejected credentials, or the same key rotated behind the same instance,
	// must never keep showing what the earlier permissions could see.
	rotated := src
	rotated.key = magpieRotatedKey
	for name, got := range map[string]MagpieQuota{
		"auth":    read(src, MagpieQuota{Error: string(errMagpieAuth), Accounts: []AgentQuota{}}),
		"rotated": read(rotated, MagpieQuota{Error: string(errMagpieUnreachable), Accounts: []AgentQuota{}}),
	} {
		if len(got.Accounts) != 0 || got.Error == "" || got.FetchedAt == prev.FetchedAt {
			t.Fatalf("%s: previous permissions leaked into the error card: %+v", name, got)
		}
	}
}

// A manual refresh POST may outlive its own 30s cooldown, so overlapping
// requests must share one POST instead of racing two whose answers can land
// out of order.
func TestMagpieRefreshSingleflightPerSource(t *testing.T) {
	qm := newQuotaManager(t.TempDir(), t.TempDir())
	qm.now = func() time.Time { return time.Date(2026, 12, 16, 7, 0, 0, 0, time.UTC) }
	qm.cooldown = 0 // only the singleflight may keep the second POST away
	var entered atomic.Int32
	qm.magpieList = func() []magpieSource {
		entered.Add(1)
		return []magpieSource{{id: "a", name: "A"}, {id: "b", name: "B"}}
	}
	var posts atomic.Int32
	release := make(chan struct{})
	posting := make(chan string, 4)
	qm.magpieRead = func(_ context.Context, src magpieSource, refresh bool) (MagpieQuota, bool) {
		pct := 10
		if refresh {
			posts.Add(1)
			posting <- src.id
			<-release
			pct = 70
		}
		return MagpieQuota{SourceID: src.id, Name: src.name, FetchedAt: qm.now().Format(time.RFC3339Nano),
			Accounts: []AgentQuota{magpieTestAccount("claude-1", pct)}}, true
	}

	ctx := context.Background()
	results := make(chan MagpieQuota, 2)
	go func() { m, _ := qm.RefreshMagpie(ctx, "a"); results <- m }()
	if id := <-posting; id != "a" { // the first POST is in flight
		t.Fatalf("unexpected first POST for %q", id)
	}
	calls := entered.Load()
	go func() { m, _ := qm.RefreshMagpie(ctx, "a"); results <- m }()
	for i := 0; i < 200 && entered.Load() == calls; i++ {
		time.Sleep(time.Millisecond) // the second caller has reached RefreshMagpie
	}
	time.Sleep(5 * time.Millisecond)
	if n := posts.Load(); n != 1 {
		t.Fatalf("overlapping refreshes of one source must share one POST, got %d", n)
	}
	// Another source refreshes on its own, in parallel.
	go func() { m, _ := qm.RefreshMagpie(ctx, "b"); results <- m }()
	if id := <-posting; id != "b" {
		t.Fatalf("a second source must not wait behind the first: %q", id)
	}
	close(release)
	for i := 0; i < 3; i++ {
		if m := <-results; magpieRemaining(t, m) != 70 {
			t.Fatalf("every caller should see the refreshed numbers: %+v", m)
		}
	}
	if n := posts.Load(); n != 2 {
		t.Fatalf("POSTs = %d, want one per source", n)
	}
}

func TestMergeMagpieQuotasDedupesOnlyIdenticalViews(t *testing.T) {
	mk := func(machine, inst, view, fetched, errMsg string) MagpieQuota {
		return MagpieQuota{SourceID: "magpie", Machine: machine, InstanceID: inst, ViewID: view, FetchedAt: fetched, Error: errMsg}
	}
	local := []MagpieQuota{
		mk("", "i1", "v1", "2026-12-16T07:00:00.5Z", ""),
		mk("", "i2", "v2", "2026-12-16T07:00:09Z", "Magpie 响应超时"),
		mk("", "i3", "", "2026-12-16T07:00:00Z", ""),
		mk("", "i4", "v4", "2026-12-16T07:00:00Z", ""),
	}
	remote := []MagpieQuota{
		mk("r", "i1", "v1", "2026-12-16T07:00:00.9Z", ""), // same view, newer: wins
		mk("r", "i2", "v2", "2026-12-16T07:00:01Z", ""),   // healthy beats newer failure
		mk("r", "i3", "", "2026-12-16T07:00:05Z", ""),     // no view id: never merged
		mk("r", "i4", "v4-other", "2026-12-16T07:00:05Z", ""),
	}
	got := mergeMagpieQuotas(local, remote)
	want := []string{"r/i1", "r/i2", "/i3", "/i4", "r/i3", "r/i4"}
	if len(got) != len(want) {
		t.Fatalf("merged %d entries, want %d: %+v", len(got), len(want), got)
	}
	for i, m := range got {
		if m.Machine+"/"+m.InstanceID != want[i] {
			t.Fatalf("entry %d = %s/%s, want %s", i, m.Machine, m.InstanceID, want[i])
		}
	}
}

func TestMagpieQuotaHTTPMachinesAndRefreshRoute(t *testing.T) {
	var remoteQuery atomic.Value
	remoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/quota" && r.Method == http.MethodGet:
			writeJSON(w, http.StatusOK, QuotaSnapshot{Agents: []AgentQuota{}, Magpies: []MagpieQuota{
				{SourceID: "magpie", InstanceID: "inst", ViewID: "view", Name: "Magpie", FetchedAt: "2026-12-16T07:00:05.5Z",
					Accounts: []AgentQuota{magpieTestAccount("claude-1", 40)}},
				{SourceID: "magpie-codex", Name: "Magpie · Codex", FetchedAt: "2026-12-16T07:00:05Z",
					Accounts: []AgentQuota{magpieTestAccount("claude-2", 90)}},
			}})
		case r.URL.Path == "/api/quota/magpie/refresh" && r.Method == http.MethodPost:
			remoteQuery.Store(r.URL.RawQuery)
			if r.URL.Query().Get("source") != "magpie" {
				writeJSON(w, http.StatusNotFound, map[string]any{"error": "未找到该 Magpie 来源"})
				return
			}
			writeJSON(w, http.StatusOK, MagpieQuota{SourceID: "magpie", Name: "Magpie", RefreshCooldownSec: 30,
				FetchedAt: "2026-12-16T07:00:06Z", Accounts: []AgentQuota{magpieTestAccount("claude-1", 33)}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer remoteSrv.Close()
	remoteURL, _ := url.Parse(remoteSrv.URL)

	home, dataDir := t.TempDir(), t.TempDir()
	herdr := newHerdr(filepath.Join(home, "missing.sock"), "hub-host", home)
	herdr.attach(&Machine{ID: "remote-mac", Name: "MacBook", Online: true,
		client: &http.Client{Transport: &rewriteHostTransport{target: remoteURL, base: remoteSrv.Client().Transport}}})
	herdr.attach(&Machine{ID: "sleep-laptop", Name: "Offline", Online: false})
	s := &Server{herdr: herdr, token: "test-secret-token", home: home, quotaDir: dataDir}
	qm := newQuotaManager(home, dataDir)
	qm.now = func() time.Time { return time.Date(2026, 12, 16, 7, 0, 0, 0, time.UTC) }
	qm.detect = func() []string { return []string{"codex"} }
	qm.collectors = map[string]quotaCollectorFunc{"codex": func(context.Context) AgentQuota {
		return AgentQuota{Kind: "codex", Name: "Codex", Status: "ok", Pools: []QuotaPool{{Windows: []QuotaWindow{{ID: "5h", RemainingPct: 50}}}}}
	}}
	qm.magpieList = func() []magpieSource { return []magpieSource{{id: "magpie", name: "Magpie", claudeGateway: true}} }
	qm.magpieRead = func(_ context.Context, src magpieSource, refresh bool) (MagpieQuota, bool) {
		pct := 80
		if refresh {
			pct = 60
		}
		return MagpieQuota{SourceID: src.id, Name: src.name, InstanceID: "inst", ViewID: "view",
			FetchedAt: qm.now().Format(time.RFC3339Nano), Accounts: []AgentQuota{magpieTestAccount("claude-1", pct)}}, true
	}
	s.quota = qm
	routes := s.Routes()
	do := func(method, target string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		if auth {
			req.Header.Set("Authorization", "Bearer test-secret-token")
		}
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)
		return rec
	}

	// machine=all keeps raw per-machine sources and a deduped flat top level.
	rec := do(http.MethodGet, "/api/quota?machine=all&sync=1", true)
	var all QuotaSnapshot
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &all) != nil || len(all.Machines) != 2 {
		t.Fatalf("GET machine=all: %d %s", rec.Code, rec.Body.String())
	}
	if lm := all.Machines[0].Magpies; len(lm) != 1 || lm[0].Machine != "" || magpieRemaining(t, lm[0]) != 80 {
		t.Fatalf("local machine magpies: %+v", lm)
	}
	if rm := all.Machines[1].Magpies; len(rm) != 2 || rm[0].Machine != "remote-mac" || rm[1].Machine != "remote-mac" {
		t.Fatalf("remote machine magpies must carry its ID: %+v", rm)
	}
	if len(all.Magpies) != 2 || all.Magpies[0].Machine != "remote-mac" || magpieRemaining(t, all.Magpies[0]) != 40 ||
		all.Magpies[1].SourceID != "magpie-codex" || all.Magpies[0].Accounts[0].Display == nil {
		t.Fatalf("top-level magpies should dedupe the same view to the newer copy: %+v", all.Magpies)
	}
	if len(all.Agents) != 1 || all.Agents[0].Kind != "codex" {
		t.Fatalf("magpie accounts leaked into agents: %+v", all.Agents)
	}

	// Local and remote manual refresh each return one MagpieQuota.
	var mq MagpieQuota
	rec = do(http.MethodPost, "/api/quota/magpie/refresh?source=magpie", true)
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &mq) != nil || mq.Machine != "" ||
		mq.RefreshCooldownSec != 30 || magpieRemaining(t, mq) != 60 {
		t.Fatalf("local magpie refresh: %d %s", rec.Code, rec.Body.String())
	}
	// The remote answer is passed through as the node wrote it: the caller asked
	// about one machine and already knows which, so it carries no machine field.
	rec = do(http.MethodPost, "/api/quota/magpie/refresh?source=magpie&machine=remote-mac", true)
	mq = MagpieQuota{}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &mq) != nil || mq.Machine != "" || magpieRemaining(t, mq) != 33 {
		t.Fatalf("remote magpie refresh: %d %s", rec.Code, rec.Body.String())
	}
	if q, _ := remoteQuery.Load().(string); q != "source=magpie" {
		t.Fatalf("node received query %q, want only the source", q)
	}

	for _, tc := range []struct {
		target string
		auth   bool
		code   int
	}{
		{"/api/quota/magpie/refresh?source=magpie", false, http.StatusUnauthorized},
		{"/api/quota/magpie/refresh", true, http.StatusBadRequest},
		{"/api/quota/magpie/refresh?source=magpie&machine=all", true, http.StatusBadRequest},
		{"/api/quota/magpie/refresh?source=missing", true, http.StatusNotFound},
		{"/api/quota/magpie/refresh?source=missing&machine=remote-mac", true, http.StatusNotFound},
		{"/api/quota/magpie/refresh?source=magpie&machine=sleep-laptop", true, http.StatusServiceUnavailable},
	} {
		if rec := do(http.MethodPost, tc.target, tc.auth); rec.Code != tc.code {
			t.Fatalf("POST %s auth=%v: got %d %s, want %d", tc.target, tc.auth, rec.Code, rec.Body.String(), tc.code)
		}
	}
}

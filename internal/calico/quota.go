package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Account-level subscription quota collection & caching.
//
// Design guardrails:
//   - Zero model token consumption: never invokes inference endpoints or creates
//     agent conversations.
//   - Zero mutation of user agent configs (~/.claude/settings.json, ~/.codex/config.toml).
//   - Zero scraping of private OAuth APIs or credential/PII leakage (emails,
//     account IDs, org IDs, tokens, and local paths are never persisted or emitted).
//   - Zero idle polling: refreshes only on demand (GET /api/quota when stale > 3m),
//     explicit manual refresh (POST /api/quota/refresh with 30s cooldown), or
//     debounced workerSettled events.

const (
	quotaCacheTTL             = 3 * time.Minute
	quotaRefreshCooldown      = 30 * time.Second
	quotaWorkerDebounce       = 5 * time.Minute
	quotaAgyFailureBackoff    = 30 * time.Minute
	quotaCLITimeout           = 40 * time.Second // legacy alias; agy/codex use graded timeouts below
	quotaAgyTimeout           = 40 * time.Second
	quotaCodexTimeout         = 35 * time.Second
	quotaStatusTimeout        = 8 * time.Second
	quotaCursorTimeout        = 5 * time.Second
	quotaAllRefreshTimeout    = 75 * time.Second
	quotaWorkerRefreshTimeout = 65 * time.Second
	quotaRetryTimeout         = 20 * time.Second
	quotaRetryBackoff         = 500 * time.Millisecond
	quotaRemoteFetchTimeout   = 8 * time.Second
	quotaRemoteRefreshTimeout = 60 * time.Second
	quotaCursorConsoleURL     = "https://cursor.com/settings"
	quotaRecentWorkerWindow   = 7 * 24 * time.Hour
	quotaRecentWorkerMaxItems = 64
)

var quotaAgentOrder = []string{"agy", "codex", "claude", "cursor"}

// QuotaSnapshot is the normalized, PII-free response returned by GET /api/quota,
// POST /api/quota/refresh, and pushed over /api/events ("event: quota").
// When queried with ?machine=all on a hub, Machines contains one grouped entry
// per online machine (local hub first, followed by connected remote nodes).
type QuotaSnapshot struct {
	UpdatedAt          string             `json:"updated_at,omitempty"`
	Stale              bool               `json:"stale,omitempty"`
	Refreshing         bool               `json:"refreshing,omitempty"`
	RefreshCooldownSec int                `json:"refresh_cooldown_sec,omitempty"`
	Agents             []AgentQuota       `json:"agents"`
	Machines           []MachineQuota     `json:"machines,omitempty"`
	TokenUsage         *QuotaTokenUsage   `json:"token_usage,omitempty"`
	UsageLink          *QuotaUsageLink    `json:"usage_link,omitempty"`
	RecentWorkerUsage  []QuotaWorkerUsage `json:"recent_worker_usage,omitempty"`
	Magpies            []MagpieQuota      `json:"magpies,omitempty"`
}

// QuotaWorkerUsage summarizes recent worker dispatch frequency for a single
// (machine, kind, quota_kind, model) tuple within the trailing 7-day window.
// Display points to the resolved window used to prioritize frequently used
// pools when the active router engine exposes no rolling quota of its own.
type QuotaWorkerUsage struct {
	Kind       string              `json:"kind"`
	QuotaKind  string              `json:"quota_kind,omitempty"`
	Model      string              `json:"model,omitempty"`
	Machine    string              `json:"machine,omitempty"`
	Count      int                 `json:"count"`
	LastUsedAt string              `json:"last_used_at,omitempty"`
	Display    *quotaWorkerDisplay `json:"display,omitempty"`
}

// MachineQuota groups one machine's subscription quota snapshot so multi-machine
// views never overwrite agents across hosts.
type MachineQuota struct {
	Machine            string           `json:"machine"`
	Name               string           `json:"name"`
	Local              bool             `json:"local,omitempty"`
	Online             bool             `json:"online"`
	UpdatedAt          string           `json:"updated_at,omitempty"`
	Stale              bool             `json:"stale,omitempty"`
	Refreshing         bool             `json:"refreshing,omitempty"`
	RefreshCooldownSec int              `json:"refresh_cooldown_sec,omitempty"`
	Error              string           `json:"error,omitempty"`
	Agents             []AgentQuota     `json:"agents"`
	TokenUsage         *QuotaTokenUsage `json:"token_usage,omitempty"`
	Magpies            []MagpieQuota    `json:"magpies,omitempty"`
}

// AgentQuota describes one installed agent's normalized subscription quota state.
type AgentQuota struct {
	Kind       string             `json:"kind"`
	Name       string             `json:"name"`
	Plan       string             `json:"plan,omitempty"`
	Status     string             `json:"status"` // "ok" | "degraded" | "optin" | "external" | "error"
	Source     string             `json:"source,omitempty"`
	UpdatedAt  string             `json:"updated_at,omitempty"`
	Stale      bool               `json:"stale,omitempty"`
	Note       string             `json:"note,omitempty"`
	LinkText   string             `json:"link_text,omitempty"`
	LinkURL    string             `json:"link_url,omitempty"`
	AgentKinds []string           `json:"agent_kinds,omitempty"`
	Pools      []QuotaPool        `json:"pools,omitempty"`
	Display    *quotaAgentDisplay `json:"display,omitempty"`

	timedOut    bool // internal marker: collection hit timeout (drives 1x retry & stale cache note)
	fromBackoff bool // internal marker: served from failure backoff cooldown without spawning a probe
}

// QuotaPool groups related rolling windows (e.g. Antigravity Gemini vs Claude/GPT).
type QuotaPool struct {
	Group       string        `json:"group,omitempty"`
	Models      []string      `json:"models,omitempty"`
	CompactFull bool          `json:"compact_full,omitempty"`
	Windows     []QuotaWindow `json:"windows"`
}

// QuotaWindow is one rolling quota window normalized to remaining percentage (0..100).
type QuotaWindow struct {
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	Model        string   `json:"model,omitempty"`
	Models       []string `json:"models,omitempty"`
	RemainingPct int      `json:"remaining_pct"`
	ResetsAt     *string  `json:"resets_at,omitempty"`
	DurationMins int      `json:"duration_mins,omitempty"`
	Enforcing    bool     `json:"enforcing,omitempty"`
	Over         bool     `json:"over,omitempty"`
}

type quotaCollectorFunc func(ctx context.Context) AgentQuota

type quotaFlight struct {
	done chan struct{}
}

type quotaManager struct {
	mu                   sync.Mutex
	home                 string
	calicoDir            string
	cacheDir             string
	codexHome            string
	claudeConfigDir      string
	pluginMgr            *LocalPluginManager
	lazyPluginMu         sync.Mutex
	lazyPluginDir        string
	lazyPluginMgr        *LocalPluginManager
	tokenUsage           *tokenUsageCollector
	now                  func() time.Time
	detect               func() []string
	collectors           map[string]quotaCollectorFunc
	pluginCollect        func(ctx context.Context, forceRefresh bool) []pluginQuotaProbeResult
	pluginCollectOne     func(ctx context.Context, kind string, forceRefresh bool) (pluginQuotaProbeResult, bool)
	ttl                  time.Duration
	cooldown             time.Duration
	workerDebounce       time.Duration
	agyFailureBackoff    time.Duration
	agyTimeout           time.Duration
	codexTimeout         time.Duration
	allRefreshTimeout    time.Duration
	workerRefreshTimeout time.Duration
	retryTimeout         time.Duration
	retryBackoff         time.Duration
	magpieTransport      http.RoundTripper // nil: production Magpie client transport
	magpieList           func() []magpieSource
	magpieRead           func(ctx context.Context, src magpieSource, refresh bool) (MagpieQuota, bool)

	loaded            bool
	snapshot          QuotaSnapshot
	fetchedAt         time.Time
	lastManualAt      time.Time
	lastWorkerRefresh map[string]time.Time
	agyBackoffUntil   time.Time
	agyBackoffCredSig string
	agyBackoffResult  AgentQuota
	inFlight          *quotaFlight
	agentFlights      map[string]*quotaFlight
	subs              map[chan struct{}]struct{}

	// Magpie sources are cached apart from agents and the global refresh clock.
	magpies          []MagpieQuota
	magpieManualAt   map[string]time.Time
	magpieFloor      map[string]uint64       // reads with a ticket <= floor are superseded
	magpieFlights    map[string]*quotaFlight // at most one upstream refresh per source
	magpieSeq        uint64
	lastMagpieWorker time.Time

	// Magpie model catalogs by source id (magpie_engines.go).
	catalogMu sync.Mutex
	catalogs  map[string]*magpieCatalog
}

func newQuotaManager(home, dataDir string) *quotaManager {
	cacheDir := ""
	if dataDir != "" {
		cacheDir = filepath.Join(dataDir, "cache")
	}
	qm := &quotaManager{
		home:                 home,
		calicoDir:            dataDir,
		cacheDir:             cacheDir,
		codexHome:            envOr("CODEX_HOME", filepath.Join(home, ".codex")),
		claudeConfigDir:      envOr("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude")),
		now:                  time.Now,
		ttl:                  quotaCacheTTL,
		cooldown:             quotaRefreshCooldown,
		workerDebounce:       quotaWorkerDebounce,
		agyFailureBackoff:    quotaAgyFailureBackoff,
		agyTimeout:           quotaAgyTimeout,
		codexTimeout:         quotaCodexTimeout,
		allRefreshTimeout:    quotaAllRefreshTimeout,
		workerRefreshTimeout: quotaWorkerRefreshTimeout,
		retryTimeout:         quotaRetryTimeout,
		retryBackoff:         quotaRetryBackoff,
		snapshot:             QuotaSnapshot{Agents: []AgentQuota{}},
		lastWorkerRefresh:    map[string]time.Time{},
		agentFlights:         map[string]*quotaFlight{},
		subs:                 map[chan struct{}]struct{}{},
		magpieManualAt:       map[string]time.Time{},
		magpieFloor:          map[string]uint64{},
		magpieFlights:        map[string]*quotaFlight{},
	}
	qm.detect = func() []string {
		return detectQuotaAgents(qm.home)
	}
	qm.collectors = map[string]quotaCollectorFunc{
		"agy":    qm.collectAgy,
		"codex":  qm.collectCodex,
		"claude": qm.collectClaude,
		"cursor": qm.collectCursor,
	}
	qm.tokenUsage = newTokenUsageCollector(qm.tokenUsageRoots, qm.nowTime)
	return qm
}

func (qm *quotaManager) nowTime() time.Time {
	qm.mu.Lock()
	fn := qm.now
	qm.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return time.Now()
}

func (qm *quotaManager) tokenUsageRoots() tokenUsageRoots {
	qm.mu.Lock()
	r := tokenUsageRoots{
		home:            qm.home,
		calicoDir:       qm.calicoDir,
		cacheDir:        qm.cacheDir,
		codexHome:       qm.codexHome,
		claudeConfigDir: qm.claudeConfigDir,
	}
	qm.mu.Unlock()
	return r
}

func (qm *quotaManager) notifyAsync() {
	if qm == nil {
		return
	}
	qm.mu.Lock()
	qm.notifyLocked()
	qm.mu.Unlock()
}

func (qm *quotaManager) discoverUsageLink(triggerProbe bool) *QuotaUsageLink {
	mgr := qm.effectivePluginManager()
	if mgr == nil {
		return nil
	}
	return mgr.DiscoverUsageLink(triggerProbe, qm.notifyAsync)
}

func (qm *quotaManager) attachUsage(snap *QuotaSnapshot, now time.Time, triggerAsync bool) {
	if qm == nil || snap == nil {
		return
	}
	if triggerAsync {
		snap.TokenUsage = qm.tokenUsage.GetNonBlocking(now, qm.notifyAsync)
	} else {
		snap.TokenUsage = qm.tokenUsage.Cached(now)
	}
	snap.UsageLink = qm.discoverUsageLink(triggerAsync)
}

func (qm *quotaManager) getAgyTimeout() time.Duration {
	if qm != nil && qm.agyTimeout > 0 {
		return qm.agyTimeout
	}
	return quotaAgyTimeout
}

func (qm *quotaManager) getAgyFailureBackoff() time.Duration {
	if qm != nil && qm.agyFailureBackoff > 0 {
		return qm.agyFailureBackoff
	}
	return quotaAgyFailureBackoff
}

func (qm *quotaManager) getCodexTimeout() time.Duration {
	if qm != nil && qm.codexTimeout > 0 {
		return qm.codexTimeout
	}
	return quotaCodexTimeout
}

func (qm *quotaManager) getAllRefreshTimeout() time.Duration {
	if qm != nil && qm.allRefreshTimeout > 0 {
		return qm.allRefreshTimeout
	}
	return quotaAllRefreshTimeout
}

func (qm *quotaManager) getWorkerRefreshTimeout() time.Duration {
	if qm != nil && qm.workerRefreshTimeout > 0 {
		return qm.workerRefreshTimeout
	}
	return quotaWorkerRefreshTimeout
}

func (qm *quotaManager) getRetryTimeout() time.Duration {
	if qm != nil && qm.retryTimeout > 0 {
		return qm.retryTimeout
	}
	return quotaRetryTimeout
}

func (qm *quotaManager) getRetryBackoff() time.Duration {
	if qm != nil && qm.retryBackoff >= 0 {
		return qm.retryBackoff
	}
	return quotaRetryBackoff
}

func (qm *quotaManager) effectivePluginManager() *LocalPluginManager {
	if qm == nil {
		return nil
	}
	if qm.pluginMgr != nil {
		return qm.pluginMgr
	}
	if strings.TrimSpace(qm.calicoDir) == "" {
		return nil
	}
	if !isDir(filepath.Join(qm.calicoDir, "plugins")) {
		return nil
	}
	qm.lazyPluginMu.Lock()
	defer qm.lazyPluginMu.Unlock()
	if qm.lazyPluginMgr != nil && qm.lazyPluginDir == qm.calicoDir {
		return qm.lazyPluginMgr
	}
	ss, _ := openSecretStore(qm.calicoDir)
	qm.lazyPluginDir = qm.calicoDir
	qm.lazyPluginMgr = newLocalPluginManager(qm.calicoDir, qm.home, ss, nil, nil)
	return qm.lazyPluginMgr
}

func (qm *quotaManager) collectPlugins(ctx context.Context, forceRefresh bool) []pluginQuotaProbeResult {
	if qm == nil {
		return nil
	}
	if qm.pluginCollect != nil {
		return qm.pluginCollect(ctx, forceRefresh)
	}
	mgr := qm.effectivePluginManager()
	if mgr == nil {
		return nil
	}
	return mgr.CollectPluginQuotas(ctx, forceRefresh, qm.now())
}

func (qm *quotaManager) collectPluginOne(ctx context.Context, kind string, forceRefresh bool) (pluginQuotaProbeResult, bool) {
	if qm == nil {
		return pluginQuotaProbeResult{}, false
	}
	if qm.pluginCollectOne != nil {
		return qm.pluginCollectOne(ctx, kind, forceRefresh)
	}
	mgr := qm.effectivePluginManager()
	if mgr == nil {
		return pluginQuotaProbeResult{}, false
	}
	return mgr.CollectPluginQuotaByKind(ctx, kind, forceRefresh, qm.now())
}

func detectQuotaAgents(home string) []string {
	var out []string
	for _, k := range quotaAgentOrder {
		if findBin(binForKind(k), home) != "" {
			out = append(out, k)
		}
	}
	return out
}

// quotaMgr is nil for an isolated hub or node: it never probes real agents,
// plugins or Magpie, and every caller already treats nil as an empty snapshot.
func (s *Server) quotaMgr() *quotaManager {
	if s == nil || s.isolated {
		return nil
	}
	s.quotaOnce.Do(func() {
		if s.quota == nil {
			dir := s.quotaDir
			if dir == "" {
				dir = s.calicoDataDir()
			}
			s.quota = newQuotaManager(s.home, dir)
			if pm := s.sup.localPlugins(); pm != nil {
				s.quota.pluginMgr = pm
			}
		}
	})
	return s.quota
}

// ---------------------------------------------------------------- HTTP & SSE hooks

// The sidebar and dispatch picker can each request one model on a quota read.
func quotaDisplayModels(r *http.Request) []string {
	requested := r.URL.Query()["model"]
	var models []string
	for _, raw := range requested[:min(len(requested), 2)] {
		model := strings.TrimSpace(raw)
		if model != "" && !slices.Contains(models, model) {
			models = append(models, model)
		}
	}
	return models
}

func (s *Server) getQuota(w http.ResponseWriter, r *http.Request) {
	qm := s.quotaMgr()
	if qm == nil {
		writeJSON(w, 200, QuotaSnapshot{Agents: []AgentQuota{}})
		return
	}
	syncMode := r.URL.Query().Get("sync") == "1"
	models := quotaDisplayModels(r)
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("machine")), "all") {
		snap := s.collectAllMachinesQuota(r.Context(), false, syncMode, models)
		writeJSON(w, 200, snap)
		return
	}
	snap := qm.Get(r.Context(), syncMode)
	s.attachRecentWorkerUsage(&snap, qm.nowTime(), models...)
	writeJSON(w, 200, snap)
}

func (s *Server) refreshQuota(w http.ResponseWriter, r *http.Request) {
	qm := s.quotaMgr()
	if qm == nil {
		writeJSON(w, 200, QuotaSnapshot{Agents: []AgentQuota{}})
		return
	}
	models := quotaDisplayModels(r)
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("machine")), "all") {
		snap := s.collectAllMachinesQuota(r.Context(), true, true, models)
		writeJSON(w, 200, snap)
		return
	}
	snap := qm.Refresh(r.Context())
	s.attachRecentWorkerUsage(&snap, qm.nowTime(), models...)
	writeJSON(w, 200, snap)
}

func quotaMachineDisplayName(m Machine) string {
	if a := strings.TrimSpace(m.Alias); a != "" {
		return a
	}
	if n := strings.TrimSpace(m.Name); n != "" {
		return n
	}
	if strings.TrimSpace(m.ID) != "" {
		return strings.TrimSpace(m.ID)
	}
	return "local"
}

func nonNilAgentQuotas(in []AgentQuota) []AgentQuota {
	if in == nil {
		return []AgentQuota{}
	}
	return in
}

func (s *Server) collectAllMachinesQuota(ctx context.Context, refresh, syncMode bool, models []string) QuotaSnapshot {
	qm := s.quotaMgr()
	var localMachine Machine
	var remotes []Machine
	if s.herdr != nil {
		for _, m := range s.herdr.Machines() {
			if m.Local {
				localMachine = m
			} else if m.Online {
				remotes = append(remotes, m)
			}
		}
	}
	if localMachine.Name == "" && !localMachine.Local {
		localMachine = Machine{ID: "", Name: "local", Local: true, Online: true}
	}

	outMachines := make([]MachineQuota, 1+len(remotes))
	var localSnap QuotaSnapshot
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		if refresh {
			localSnap = qm.Refresh(ctx)
		} else {
			localSnap = qm.Get(ctx, syncMode)
		}
		outMachines[0] = MachineQuota{
			Machine:            "",
			Name:               quotaMachineDisplayName(localMachine),
			Local:              true,
			Online:             true,
			UpdatedAt:          localSnap.UpdatedAt,
			Stale:              localSnap.Stale,
			Refreshing:         localSnap.Refreshing,
			RefreshCooldownSec: localSnap.RefreshCooldownSec,
			Agents:             nonNilAgentQuotas(localSnap.Agents),
			TokenUsage:         cloneQuotaTokenUsage(localSnap.TokenUsage),
			Magpies:            localSnap.Magpies,
		}
	}()

	for i, rm := range remotes {
		wg.Add(1)
		go func(idx int, m Machine) {
			defer wg.Done()
			outMachines[idx] = s.fetchRemoteMachineQuota(ctx, m, refresh, syncMode)
		}(i+1, rm)
	}
	wg.Wait()

	mergedUpdated := localSnap.UpdatedAt
	anyStale := localSnap.Stale
	anyRefreshing := localSnap.Refreshing
	tokenUsageParts := make([]*QuotaTokenUsage, 0, len(outMachines))
	tokenUsageParts = append(tokenUsageParts, outMachines[0].TokenUsage)
	magpieParts := make([][]MagpieQuota, 0, len(outMachines))
	for _, mq := range outMachines {
		magpieParts = append(magpieParts, mq.Magpies)
	}
	for _, mq := range outMachines[1:] {
		if mq.Stale {
			anyStale = true
		}
		if mq.Refreshing {
			anyRefreshing = true
		}
		if mergedUpdated == "" && mq.UpdatedAt != "" {
			mergedUpdated = mq.UpdatedAt
		}
		if mq.Online && mq.TokenUsage != nil {
			tokenUsageParts = append(tokenUsageParts, mq.TokenUsage)
		}
	}

	snap := QuotaSnapshot{
		UpdatedAt:          mergedUpdated,
		Stale:              anyStale,
		Refreshing:         anyRefreshing,
		RefreshCooldownSec: localSnap.RefreshCooldownSec,
		Agents:             nonNilAgentQuotas(localSnap.Agents),
		Machines:           outMachines,
		TokenUsage:         mergeQuotaTokenUsage(tokenUsageParts...),
		UsageLink:          cloneQuotaUsageLink(localSnap.UsageLink),
		Magpies:            mergeMagpieQuotas(magpieParts...),
	}
	s.attachRecentWorkerUsage(&snap, qm.nowTime(), models...)
	return snap
}

func (s *Server) fetchRemoteMachineQuota(ctx context.Context, m Machine, refresh, syncMode bool) MachineQuota {
	base := MachineQuota{
		Machine: m.ID,
		Name:    quotaMachineDisplayName(m),
		Local:   false,
		Online:  m.Online,
		Agents:  []AgentQuota{},
	}
	if s.herdr == nil {
		base.Error = "远端节点连接不可用"
		return base
	}
	client, err := s.herdr.Client(m.ID)
	if err != nil {
		base.Online = false
		base.Error = "节点离线"
		return base
	}

	timeout := quotaRemoteFetchTimeout
	method := http.MethodGet
	endpoint := "http://node/api/quota"
	if refresh {
		timeout = quotaRemoteRefreshTimeout
		method = http.MethodPost
		endpoint = "http://node/api/quota/refresh"
	} else if syncMode {
		timeout = quotaRemoteRefreshTimeout
		endpoint = "http://node/api/quota?sync=1"
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(rctx, method, endpoint, nil)
	if err != nil {
		base.Error = "构建节点请求失败"
		return base
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		dur := time.Since(start).Round(time.Millisecond)
		timedOut := errors.Is(rctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)
		log.Printf("quota remote machine=%s refresh=%v dur=%s timed_out=%v err=%v", m.ID, refresh, dur, timedOut, err)
		if timedOut {
			base.Error = "节点额度查询超时"
		} else {
			base.Error = "节点额度查询失败"
		}
		return base
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		base.Error = fmt.Sprintf("节点返回 HTTP %d", resp.StatusCode)
		return base
	}
	var snap QuotaSnapshot
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&snap); err != nil {
		base.Error = "解析节点额度响应失败"
		return base
	}
	base.UpdatedAt = snap.UpdatedAt
	base.Stale = snap.Stale
	base.Refreshing = snap.Refreshing
	base.RefreshCooldownSec = snap.RefreshCooldownSec
	base.Agents = nonNilAgentQuotas(snap.Agents)
	base.TokenUsage = cloneQuotaTokenUsage(snap.TokenUsage)
	base.Magpies = stampMagpieMachine(snap.Magpies, m.ID)
	return base
}

func (s *Server) onWorkerSettledQuota(kind string) {
	if s == nil || s.quota == nil {
		return
	}
	s.quota.OnWorkerSettled(kind)
}

func (s *Server) notifyQuotaWorkerUsage() {
	if s == nil || s.quota == nil {
		return
	}
	s.quota.notifyAsync()
}

func workerRecentUsageTime(w *Worker) time.Time {
	if w == nil {
		return time.Time{}
	}
	last := w.CreatedAt
	if w.ReportAt.After(last) {
		last = w.ReportAt
	}
	if w.EndedAt.After(last) {
		last = w.EndedAt
	}
	if w.IdleSince != nil && w.IdleSince.After(last) {
		last = *w.IdleSince
	}
	return last
}

// collectRecentWorkerUsage aggregates persisted workers active within the
// trailing 7-day window by (machine, kind, quota_kind, model) for fallback
// quota ring prioritization.
func (s *Server) collectRecentWorkerUsage(now time.Time) []QuotaWorkerUsage {
	if s == nil || s.sup == nil {
		return nil
	}
	sp := s.sup
	type rawSample struct {
		rawKind string
		model   string
		machine string
		lastAt  time.Time
	}

	sp.mu.Lock()
	if sp.st == nil || len(sp.st.Workers) == 0 {
		sp.mu.Unlock()
		return nil
	}
	if now.IsZero() {
		now = sp.now()
	}
	cutoff := now.Add(-quotaRecentWorkerWindow)
	overrides := cloneEngineOverrides(sp.st.Settings.EngineOverrides)
	samples := make([]rawSample, 0, len(sp.st.Workers))
	for _, w := range sp.st.Workers {
		if w == nil || w.StartupFailed {
			continue
		}
		rawKind := strings.TrimSpace(w.Kind)
		if rawKind == "" || strings.EqualFold(rawKind, "shell") {
			continue
		}
		lastAt := workerRecentUsageTime(w)
		if lastAt.IsZero() || lastAt.Before(cutoff) {
			continue
		}
		model, _, _ := resolveWorkerEffectiveRun(w)
		samples = append(samples, rawSample{
			rawKind: rawKind,
			model:   strings.TrimSpace(model),
			machine: strings.TrimSpace(w.Machine),
			lastAt:  lastAt,
		})
	}
	sp.mu.Unlock()

	if len(samples) == 0 {
		return nil
	}

	type aggKey struct {
		machine   string
		kind      string
		quotaKind string
		modelLow  string
	}
	type aggVal struct {
		kind      string
		quotaKind string
		model     string
		machine   string
		count     int
		lastAt    time.Time
	}

	qkCache := map[string]string{}
	resolveLocalQuotaKind := func(rawKind string) string {
		key := strings.ToLower(strings.TrimSpace(rawKind))
		if qk, ok := qkCache[key]; ok {
			return qk
		}
		qk := s.resolveRouterQuotaKind(rawKind, overrides)
		qkCache[key] = qk
		return qk
	}

	byKey := make(map[aggKey]*aggVal, len(samples))
	for _, sm := range samples {
		kind := normalizeQuotaKind(sm.rawKind)
		if kind == "" {
			continue
		}
		quotaKind := ""
		if sm.machine == "" {
			if qk := resolveLocalQuotaKind(sm.rawKind); qk != "" && qk != kind {
				quotaKind = qk
			}
		}
		k := aggKey{
			machine:   sm.machine,
			kind:      kind,
			quotaKind: quotaKind,
			modelLow:  strings.ToLower(sm.model),
		}
		cur := byKey[k]
		if cur == nil {
			byKey[k] = &aggVal{
				kind:      kind,
				quotaKind: quotaKind,
				model:     sm.model,
				machine:   sm.machine,
				count:     1,
				lastAt:    sm.lastAt,
			}
			continue
		}
		cur.count++
		if sm.lastAt.After(cur.lastAt) {
			cur.lastAt = sm.lastAt
			if sm.model != "" {
				cur.model = sm.model
			}
		}
	}

	if len(byKey) == 0 {
		return nil
	}
	vals := make([]*aggVal, 0, len(byKey))
	for _, v := range byKey {
		vals = append(vals, v)
	}
	sort.Slice(vals, func(i, j int) bool {
		a, b := vals[i], vals[j]
		if a.count != b.count {
			return a.count > b.count
		}
		if !a.lastAt.Equal(b.lastAt) {
			return a.lastAt.After(b.lastAt)
		}
		aLocal, bLocal := a.machine == "", b.machine == ""
		if aLocal != bLocal {
			return aLocal
		}
		if a.machine != b.machine {
			return a.machine < b.machine
		}
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		if a.quotaKind != b.quotaKind {
			return a.quotaKind < b.quotaKind
		}
		return a.model < b.model
	})
	if len(vals) > quotaRecentWorkerMaxItems {
		vals = vals[:quotaRecentWorkerMaxItems]
	}
	out := make([]QuotaWorkerUsage, len(vals))
	for i, v := range vals {
		out[i] = QuotaWorkerUsage{
			Kind:       v.kind,
			QuotaKind:  v.quotaKind,
			Model:      v.model,
			Machine:    v.machine,
			Count:      v.count,
			LastUsedAt: v.lastAt.UTC().Format(time.RFC3339),
		}
	}
	return out
}

func (s *Server) attachRecentWorkerUsage(snap *QuotaSnapshot, now time.Time, models ...string) {
	if s == nil || snap == nil {
		return
	}
	snap.RecentWorkerUsage = s.collectRecentWorkerUsage(now)
	projectQuotaDisplay(snap, now, models)
	projectMagpieDisplay(snap, now, models)
}

// subscribe returns a channel notified whenever the cached quota snapshot changes.
func (qm *quotaManager) subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	qm.mu.Lock()
	if qm.subs == nil {
		qm.subs = map[chan struct{}]struct{}{}
	}
	qm.subs[ch] = struct{}{}
	qm.mu.Unlock()
	return ch, func() {
		qm.mu.Lock()
		delete(qm.subs, ch)
		qm.mu.Unlock()
	}
}

func (qm *quotaManager) notifyLocked() {
	for ch := range qm.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// CachedSnapshot returns the currently cached snapshot without triggering any
// refresh or subprocesses (used by SSE streamState so idle connections never poll).
func (qm *quotaManager) CachedSnapshot() (QuotaSnapshot, bool) {
	qm.mu.Lock()
	qm.ensureLoadedLocked()
	now := qm.now()
	hasBase := qm.snapshot.UpdatedAt != "" || len(qm.snapshot.Agents) > 0 || len(qm.magpies) > 0
	var snap QuotaSnapshot
	if hasBase {
		snap = qm.viewLocked(now)
	}
	qm.mu.Unlock()

	qm.attachUsage(&snap, now, false)
	if !hasBase && snap.TokenUsage == nil && snap.UsageLink == nil {
		return QuotaSnapshot{}, false
	}
	if snap.Agents == nil {
		snap.Agents = []AgentQuota{}
	}
	return snap, true
}

func resolveQuotaKindFromAgents(agents []AgentQuota, agentKind string) string {
	target := normalizeQuotaKind(agentKind)
	if target == "" || len(agents) == 0 {
		return ""
	}
	fallbackAssoc := ""
	for _, ag := range agents {
		if len(ag.AgentKinds) == 0 {
			continue
		}
		for _, ak := range ag.AgentKinds {
			if normalizeQuotaKind(ak) == target {
				qk := normalizeQuotaKind(ag.Kind)
				if qk == "" {
					continue
				}
				if ag.Status == "ok" && len(ag.Pools) > 0 {
					return qk
				}
				if fallbackAssoc == "" {
					fallbackAssoc = qk
				}
			}
		}
	}
	if fallbackAssoc != "" {
		return fallbackAssoc
	}
	for _, ag := range agents {
		if normalizeQuotaKind(ag.Kind) == target {
			return target
		}
	}
	return ""
}

func cachedQuotaKindFromFile(path, agentKind string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var snap QuotaSnapshot
	if json.Unmarshal(b, &snap) != nil {
		return ""
	}
	return resolveQuotaKindFromAgents(snap.Agents, agentKind)
}

// CachedQuotaKindForAgent resolves the cached /api/quota agent kind backing
// agentKind from memory or the persisted quota cache without spawning probes.
func (qm *quotaManager) CachedQuotaKindForAgent(agentKind string) string {
	if qm == nil {
		return ""
	}
	qm.mu.Lock()
	defer qm.mu.Unlock()
	qm.ensureLoadedLocked()
	return resolveQuotaKindFromAgents(qm.snapshot.Agents, agentKind)
}

const maxQuotaAgentKinds = 16

// mergeQuotaAgentKinds normalizes, deduplicates, sorts, and caps associated
// agent kinds for a quota entry while excluding quotaKind itself.
func mergeQuotaAgentKinds(quotaKind string, lists ...[]string) []string {
	self := normalizeQuotaKind(quotaKind)
	seen := map[string]bool{}
	var out []string
	for _, list := range lists {
		for _, raw := range list {
			k := normalizeQuotaKind(raw)
			if k == "" || k == self || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	if len(out) > maxQuotaAgentKinds {
		out = out[:maxQuotaAgentKinds]
	}
	return out
}

// declaredAgentKindsByQuotaKind maps explicit plugin-declared quota_kind values
// to the standalone/override agent kinds that rely on them, so shared gateway
// plugins surface agent_kinds even when the bridge plugin has no status_cmd.
func (qm *quotaManager) declaredAgentKindsByQuotaKind() map[string][]string {
	if qm == nil || strings.TrimSpace(qm.calicoDir) == "" {
		return nil
	}
	cat := DiscoverAgentPlugins(qm.calicoDir)
	if len(cat.Plugins) == 0 {
		return nil
	}
	out := map[string][]string{}
	for _, spec := range cat.Plugins {
		if spec == nil || spec.QuotaKind == "" {
			continue
		}
		qk := normalizeQuotaKind(spec.QuotaKind)
		ak := normalizeQuotaKind(spec.ID)
		if qk == "" || ak == "" || qk == ak {
			continue
		}
		out[qk] = append(out[qk], ak)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Get returns the current cached snapshot immediately (0ms non-blocking).
// When the cache is missing or stale (> 3m or past a window reset), it starts a
// background singleflight refresh unless syncMode is true.
func (qm *quotaManager) Get(ctx context.Context, syncMode bool) QuotaSnapshot {
	qm.mu.Lock()
	qm.ensureLoadedLocked()
	now := qm.now()
	stale := qm.isStaleLocked(now)
	// A Magpie window reset only schedules a re-read; it never reports the
	// agent snapshot itself as stale.
	if !stale && !qm.magpieResetDueLocked(now) {
		snap := qm.viewLocked(now)
		qm.mu.Unlock()
		qm.attachUsage(&snap, now, true)
		return snap
	}
	if syncMode {
		qm.mu.Unlock()
		return qm.runAllSingleflight(ctx)
	}
	if qm.inFlight == nil {
		fl := &quotaFlight{done: make(chan struct{})}
		qm.inFlight = fl
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), qm.getAllRefreshTimeout())
			defer cancel()
			qm.executeAllRefresh(bgCtx, fl)
		}()
	}
	snap := qm.viewLocked(now)
	snap.Refreshing = true // Stale already mirrors isStaleLocked for this now
	qm.mu.Unlock()
	qm.attachUsage(&snap, now, false)
	return snap
}

// Refresh forces a singleflight refresh subject to the 30s manual cooldown.
// Within cooldown, returns the current cached snapshot with refresh_cooldown_sec
// without spawning subprocesses.
func (qm *quotaManager) Refresh(ctx context.Context) QuotaSnapshot {
	qm.mu.Lock()
	qm.ensureLoadedLocked()
	now := qm.now()
	if rem := qm.cooldownRemainingLocked(now); rem > 0 && qm.fetchedAt.After(time.Time{}) {
		snap := qm.viewLocked(now)
		snap.RefreshCooldownSec = rem
		qm.mu.Unlock()
		qm.attachUsage(&snap, now, true)
		return snap
	}
	qm.lastManualAt = now
	qm.mu.Unlock()

	snap := qm.runAllSingleflight(ctx)
	qm.mu.Lock()
	snap.RefreshCooldownSec = qm.cooldownRemainingLocked(qm.now())
	qm.mu.Unlock()
	return snap
}

// OnWorkerSettled refreshes quota for the settled worker kind without blocking
// the caller. Codex and Claude try 0ms local reads first; Antigravity and local
// plugins are debounced to at least quotaWorkerDebounce (5m) between automatic probes.
func (qm *quotaManager) OnWorkerSettled(kind string) {
	k := normalizeQuotaKind(kind)
	if k == "" {
		return
	}
	qm.tokenUsage.TriggerAsync(qm.nowTime(), qm.notifyAsync)
	if k == "claude" || k == "codex" || k == "agy" {
		qm.onWorkerSettledMagpies()
	}
	qm.mu.Lock()
	qm.ensureLoadedLocked()
	now := qm.now()
	_, isBuiltin := qm.collectors[k]
	if !isBuiltin && qm.pluginCollectOne == nil && qm.effectivePluginManager() == nil {
		qm.mu.Unlock()
		return
	}
	// Fast 0ms local path for codex/claude, or debounced CLI/plugin probe for agy/codex/plugins.
	lastAuto := qm.lastWorkerRefresh[k]
	canProbeCLI := now.Sub(lastAuto) >= qm.workerDebounce
	if (k == "agy" || !isBuiltin) && !canProbeCLI {
		qm.mu.Unlock()
		return
	}
	if qm.agentFlights[k] != nil || qm.inFlight != nil {
		qm.mu.Unlock()
		return
	}
	fl := &quotaFlight{done: make(chan struct{})}
	qm.agentFlights[k] = fl
	if canProbeCLI {
		qm.lastWorkerRefresh[k] = now
	}
	qm.mu.Unlock()

	go func() {
		defer func() {
			qm.mu.Lock()
			if qm.agentFlights[k] == fl {
				delete(qm.agentFlights, k)
			}
			close(fl.done)
			qm.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), qm.getWorkerRefreshTimeout())
		defer cancel()
		if !isBuiltin {
			start := time.Now()
			pr, ok := qm.collectPluginOne(ctx, k, true)
			attempts := 1
			if ok && pr.TimedOut && pr.ProbeFailed && !pr.HasQuota && ctx.Err() == nil {
				if qm.sleepRetryBackoff(ctx) {
					attempts = 2
					rctx, rcancel := context.WithTimeout(ctx, qm.getRetryTimeout())
					pr, ok = qm.collectPluginOne(rctx, k, true)
					rcancel()
				}
			}
			if !ok || !pr.HasQuota {
				return
			}
			keptCache := qm.mergeAgentResult(pr.Quota.Kind, pr.Quota)
			log.Printf("quota collect trigger=worker kind=%s status=%s source=%s dur=%s attempts=%d timed_out=%v kept_cache=%v",
				pr.Quota.Kind, pr.Quota.Status, pr.Quota.Source, time.Since(start).Round(time.Millisecond), attempts, pr.TimedOut, keptCache)
			return
		}
		var (
			res      AgentQuota
			dur      time.Duration
			attempts int
			timedOut bool
		)
		switch k {
		case "codex":
			if local, ok := qm.collectCodexRolloutOnly(); ok {
				res, attempts = local, 1
			} else if canProbeCLI {
				res, dur, attempts, timedOut = qm.runCollectorWithRetry(ctx, k, qm.collectors[k])
			} else {
				return
			}
		case "claude":
			if local, ok := qm.collectClaudeLocalOnly(); ok {
				res, attempts = local, 1
			} else if canProbeCLI {
				res, dur, attempts, timedOut = qm.runCollectorWithRetry(ctx, k, qm.collectors[k])
			} else {
				return
			}
		default:
			res, dur, attempts, timedOut = qm.runCollectorWithRetry(ctx, k, qm.collectors[k])
		}
		if res.Kind == "" {
			return
		}
		keptCache := qm.mergeAgentResult(k, res)
		log.Printf("quota collect trigger=worker kind=%s status=%s source=%s dur=%s attempts=%d timed_out=%v kept_cache=%v",
			k, res.Status, res.Source, dur.Round(time.Millisecond), attempts, timedOut, keptCache)
	}()
}

func (qm *quotaManager) runAllSingleflight(ctx context.Context) QuotaSnapshot {
	qm.mu.Lock()
	qm.ensureLoadedLocked()
	if fl := qm.inFlight; fl != nil {
		qm.mu.Unlock()
		select {
		case <-fl.done:
		case <-ctx.Done():
		}
		qm.mu.Lock()
		now := qm.now()
		snap := qm.viewLocked(now)
		qm.mu.Unlock()
		qm.attachUsage(&snap, now, false)
		return snap
	}
	fl := &quotaFlight{done: make(chan struct{})}
	qm.inFlight = fl
	qm.mu.Unlock()

	// Run with a bounded context decoupled from short client disconnects so
	// singleflight completes cleanly, while still respecting caller cancellation.
	runCtx, cancel := context.WithTimeout(context.Background(), qm.getAllRefreshTimeout())
	done := make(chan struct{})
	go func() {
		defer cancel()
		defer close(done)
		qm.executeAllRefresh(runCtx, fl)
	}()

	select {
	case <-done:
	case <-ctx.Done():
	}

	qm.mu.Lock()
	now := qm.now()
	snap := qm.viewLocked(now)
	qm.mu.Unlock()
	qm.attachUsage(&snap, now, false)
	return snap
}

func isQuotaTimeoutResult(ag AgentQuota) bool {
	if ag.timedOut {
		return true
	}
	if ag.Status != "error" {
		return false
	}
	low := strings.ToLower(ag.Note)
	return strings.Contains(low, "timeout") || strings.Contains(low, "timed out") ||
		strings.Contains(low, "deadline") || strings.Contains(ag.Note, "超时")
}

func (qm *quotaManager) sleepRetryBackoff(ctx context.Context) bool {
	delay := qm.getRetryBackoff()
	if delay <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (qm *quotaManager) runCollectorWithRetry(ctx context.Context, kind string, collect quotaCollectorFunc) (AgentQuota, time.Duration, int, bool) {
	start := time.Now()
	res := collect(ctx)
	attempts := 1
	timedOut := isQuotaTimeoutResult(res)
	if res.Status == "error" && timedOut && !res.fromBackoff && ctx.Err() == nil {
		log.Printf("quota collect retry kind=%s attempt=1 dur=%s timed_out=true", kind, time.Since(start).Round(time.Millisecond))
		if qm.sleepRetryBackoff(ctx) {
			attempts = 2
			rctx, cancel := context.WithTimeout(ctx, qm.getRetryTimeout())
			retryRes := collect(rctx)
			cancel()
			if retryRes.Kind != "" {
				res = retryRes
			}
			timedOut = isQuotaTimeoutResult(res)
		}
	}
	return res, time.Since(start), attempts, timedOut
}

func (qm *quotaManager) executeAllRefresh(ctx context.Context, fl *quotaFlight) {
	defer func() {
		qm.mu.Lock()
		if qm.inFlight == fl {
			qm.inFlight = nil
		}
		close(fl.done)
		qm.mu.Unlock()
	}()

	installed := qm.detect()

	type collectOutcome struct {
		agent    AgentQuota
		dur      time.Duration
		attempts int
		timedOut bool
	}
	outcomes := make([]collectOutcome, len(installed))
	var pluginResults []pluginQuotaProbeResult
	var magpieReads []magpieRead

	var wg sync.WaitGroup
	for i, k := range installed {
		fn, ok := qm.collectors[k]
		if !ok {
			continue
		}
		wg.Add(1)
		go func(idx int, kind string, collect quotaCollectorFunc) {
			defer wg.Done()
			ag, dur, attempts, timedOut := qm.runCollectorWithRetry(ctx, kind, collect)
			outcomes[idx] = collectOutcome{agent: ag, dur: dur, attempts: attempts, timedOut: timedOut}
		}(i, k, fn)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		pluginResults = qm.collectPlugins(ctx, true)
		// Perform 1 short retry for timed-out local plugin probes.
		for i := range pluginResults {
			pr := pluginResults[i]
			if !pr.TimedOut || !pr.ProbeFailed || pr.HasQuota || ctx.Err() != nil {
				continue
			}
			log.Printf("quota collect retry kind=%s source=plugin attempt=1 dur=%s timed_out=true", pr.Kind, pr.Duration.Round(time.Millisecond))
			if !qm.sleepRetryBackoff(ctx) {
				break
			}
			rctx, cancel := context.WithTimeout(ctx, qm.getRetryTimeout())
			retried, ok := qm.collectPluginOne(rctx, pr.Kind, true)
			cancel()
			if ok {
				retried.Duration += pr.Duration
				pluginResults[i] = retried
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		magpieReads = qm.readMagpies(ctx)
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		if qm.tokenUsage != nil {
			tctx, tcancel := context.WithTimeout(ctx, qm.tokenUsage.effectiveScanTimeout())
			defer tcancel()
			_ = qm.tokenUsage.Refresh(tctx)
		}
	}()
	wg.Wait()

	now := qm.now().UTC()
	qm.mu.Lock()
	prevByKind := make(map[string]AgentQuota, len(qm.snapshot.Agents))
	for _, a := range qm.snapshot.Agents {
		prevByKind[a.Kind] = a
	}

	type pendingEntry struct {
		cur      AgentQuota
		dur      time.Duration
		attempts int
		timedOut bool
	}
	byKind := make(map[string]int, len(outcomes)+len(pluginResults))
	pending := make([]pendingEntry, 0, len(outcomes)+len(pluginResults))

	for _, oc := range outcomes {
		if oc.agent.Kind == "" {
			continue
		}
		byKind[oc.agent.Kind] = len(pending)
		pending = append(pending, pendingEntry{
			cur:      oc.agent,
			dur:      oc.dur,
			attempts: oc.attempts,
			timedOut: oc.timedOut,
		})
	}

	for _, pr := range pluginResults {
		if pr.HasQuota && pr.Quota.Kind != "" {
			if idx, exists := byKind[pr.Quota.Kind]; exists {
				// Allow a plugin returning live numeric quota to enrich a degraded/optin/external/error built-in entry,
				// while always preserving associated agent_kinds across plugins sharing the same quota kind.
				existing := pending[idx].cur
				mergedKinds := mergeQuotaAgentKinds(pr.Quota.Kind, existing.AgentKinds, pr.Quota.AgentKinds)
				if (existing.Status != "ok" || len(existing.Pools) == 0) && pr.Quota.Status == "ok" && len(pr.Quota.Pools) > 0 {
					next := pr.Quota
					next.AgentKinds = mergedKinds
					pending[idx] = pendingEntry{cur: next, dur: pr.Duration, attempts: 1, timedOut: pr.TimedOut}
				} else {
					pending[idx].cur.AgentKinds = mergedKinds
				}
				continue
			}
			byKind[pr.Quota.Kind] = len(pending)
			pending = append(pending, pendingEntry{cur: pr.Quota, dur: pr.Duration, attempts: 1, timedOut: pr.TimedOut})
			continue
		}
		if pr.ProbeFailed && pr.Kind != "" {
			if _, exists := byKind[pr.Kind]; exists {
				continue
			}
			if prev, hadPrev := prevByKind[pr.Kind]; hadPrev && prev.Source == "plugin" && prev.Status == "ok" && len(prev.Pools) > 0 {
				errNote := orStr(pr.ErrNote, "读取插件额度超时")
				byKind[pr.Kind] = len(pending)
				pending = append(pending, pendingEntry{
					cur: AgentQuota{
						Kind:       pr.Kind,
						Name:       orStr(prev.Name, pr.Name),
						Status:     "error",
						Source:     "plugin",
						UpdatedAt:  now.Format(time.RFC3339),
						Note:       errNote,
						AgentKinds: slices.Clone(prev.AgentKinds),
						timedOut:   pr.TimedOut,
					},
					dur:      pr.Duration,
					attempts: 1,
					timedOut: pr.TimedOut,
				})
			}
		}
	}

	declaredKinds := qm.declaredAgentKindsByQuotaKind()
	merged := make([]AgentQuota, 0, len(pending))
	for _, pe := range pending {
		if extra := declaredKinds[pe.cur.Kind]; len(extra) > 0 {
			pe.cur.AgentKinds = mergeQuotaAgentKinds(pe.cur.Kind, pe.cur.AgentKinds, extra)
		}
		reconciled, keptCache := reconcileQuotaAgent(prevByKind[pe.cur.Kind], pe.cur, now)
		if extra := declaredKinds[reconciled.Kind]; len(extra) > 0 {
			reconciled.AgentKinds = mergeQuotaAgentKinds(reconciled.Kind, reconciled.AgentKinds, extra)
		}
		merged = append(merged, reconciled)
		log.Printf("quota collect trigger=all kind=%s status=%s source=%s dur=%s attempts=%d timed_out=%v kept_cache=%v",
			reconciled.Kind, reconciled.Status, reconciled.Source, pe.dur.Round(time.Millisecond), pe.attempts, pe.timedOut, keptCache)
	}
	sortAgentQuotas(merged)
	qm.applyMagpieReadsLocked(magpieReads, now)

	qm.snapshot = QuotaSnapshot{
		UpdatedAt: now.Format(time.RFC3339),
		Agents:    merged,
	}
	qm.fetchedAt = now
	qm.saveDiskLocked()
	qm.notifyLocked()
	qm.mu.Unlock()
}

func (qm *quotaManager) mergeAgentResult(kind string, cur AgentQuota) bool {
	if cur.Kind == "" {
		return false
	}
	now := qm.now().UTC()
	qm.mu.Lock()
	defer qm.mu.Unlock()
	qm.ensureLoadedLocked()
	idx := -1
	for i, a := range qm.snapshot.Agents {
		if a.Kind == kind {
			idx = i
			break
		}
	}
	var prev AgentQuota
	if idx >= 0 {
		prev = qm.snapshot.Agents[idx]
	}
	declaredKinds := qm.declaredAgentKindsByQuotaKind()
	if cur.Source == "plugin" && prev.Source == "plugin" {
		cur.AgentKinds = mergeQuotaAgentKinds(cur.Kind, prev.AgentKinds, cur.AgentKinds, declaredKinds[cur.Kind])
	} else if len(cur.AgentKinds) > 0 || len(declaredKinds[cur.Kind]) > 0 {
		cur.AgentKinds = mergeQuotaAgentKinds(cur.Kind, cur.AgentKinds, declaredKinds[cur.Kind])
	}
	next, keptCache := reconcileQuotaAgent(prev, cur, now)
	if idx >= 0 {
		qm.snapshot.Agents[idx] = next
	} else {
		qm.snapshot.Agents = append(qm.snapshot.Agents, next)
		sortAgentQuotas(qm.snapshot.Agents)
	}
	qm.snapshot.UpdatedAt = now.Format(time.RFC3339)
	qm.fetchedAt = now
	qm.saveDiskLocked()
	qm.notifyLocked()
	return keptCache
}

// reconcileQuotaAgent preserves previous valid pools on transient errors so a
// CLI or plugin timeout never wipes known quota numbers, while explicitly
// flagging the preserved cache as stale.
func reconcileQuotaAgent(prev, cur AgentQuota, now time.Time) (AgentQuota, bool) {
	if cur.UpdatedAt == "" {
		cur.UpdatedAt = now.Format(time.RFC3339)
	}
	if cur.Status == "error" && prev.Status == "ok" && len(prev.Pools) > 0 {
		kept := cloneAgentQuota(prev)
		kept.Stale = true
		if kept.Note == "" {
			if isQuotaTimeoutResult(cur) {
				kept.Note = "最近刷新超时，保留上次缓存"
			} else {
				kept.Note = "最近刷新失败，保留上次缓存"
			}
		}
		return kept, true
	}
	if cur.Status == "ok" {
		cur.Stale = false
	}
	return cur, false
}

func sortAgentQuotas(agents []AgentQuota) {
	sort.SliceStable(agents, func(i, j int) bool {
		ri, rj := quotaKindRank(agents[i].Kind), quotaKindRank(agents[j].Kind)
		if ri != rj {
			return ri < rj
		}
		return agents[i].Kind < agents[j].Kind
	})
}

func quotaKindRank(kind string) int {
	for i, k := range quotaAgentOrder {
		if k == kind {
			return i
		}
	}
	return len(quotaAgentOrder) + 1
}

func normalizeQuotaKind(kind string) string {
	low := strings.ToLower(strings.TrimSpace(kind))
	switch low {
	case "agy", "antigravity":
		return "agy"
	case "codex":
		return "codex"
	case "claude":
		return "claude"
	case "cursor", "cursor-agent":
		return "cursor"
	default:
		if low != "" && pluginIDRe.MatchString(low) && !pluginReservedID[low] {
			return low
		}
		return ""
	}
}

func (qm *quotaManager) isStaleLocked(now time.Time) bool {
	if qm.fetchedAt.IsZero() {
		return true
	}
	if now.Sub(qm.fetchedAt) >= qm.ttl {
		return true
	}
	// If any window's reset timestamp has passed since we last fetched, treat as stale.
	return quotaWindowResetSince(qm.snapshot.Agents, qm.fetchedAt, now)
}

// magpieResetDueLocked reports whether a Magpie window has reset since the last
// read, so the cached cards are worth re-reading. It is deliberately kept out of
// isStaleLocked: display-only Magpie sources must never mark the agent snapshot
// stale, which routing and fallback read.
func (qm *quotaManager) magpieResetDueLocked(now time.Time) bool {
	if qm.fetchedAt.IsZero() {
		return false
	}
	for _, m := range qm.magpies {
		if quotaWindowResetSince(m.Accounts, qm.fetchedAt, now) {
			return true
		}
	}
	return false
}

func quotaWindowResetSince(agents []AgentQuota, since, now time.Time) bool {
	for _, a := range agents {
		for _, p := range a.Pools {
			for _, w := range p.Windows {
				if w.ResetsAt == nil || *w.ResetsAt == "" {
					continue
				}
				if rt, err := time.Parse(time.RFC3339, *w.ResetsAt); err == nil {
					if !rt.After(now) && rt.After(since) {
						return true
					}
				}
			}
		}
	}
	return false
}

func (qm *quotaManager) cooldownRemainingLocked(now time.Time) int {
	if qm.lastManualAt.IsZero() || qm.cooldown <= 0 {
		return 0
	}
	elapsed := now.Sub(qm.lastManualAt)
	if elapsed >= qm.cooldown {
		return 0
	}
	rem := int(math.Ceil((qm.cooldown - elapsed).Seconds()))
	if rem < 0 {
		return 0
	}
	return rem
}

func (qm *quotaManager) viewLocked(now time.Time) QuotaSnapshot {
	agents := make([]AgentQuota, len(qm.snapshot.Agents))
	for i, a := range qm.snapshot.Agents {
		agents[i] = cloneAgentQuota(a)
	}
	return QuotaSnapshot{
		UpdatedAt:          qm.snapshot.UpdatedAt,
		Stale:              qm.isStaleLocked(now),
		Refreshing:         qm.inFlight != nil,
		RefreshCooldownSec: qm.cooldownRemainingLocked(now),
		Agents:             agents,
		Magpies:            qm.magpieViewLocked(now),
	}
}

func cloneAgentQuota(a AgentQuota) AgentQuota {
	out := a
	if len(a.AgentKinds) > 0 {
		out.AgentKinds = slices.Clone(a.AgentKinds)
	}
	if len(a.Pools) > 0 {
		out.Pools = make([]QuotaPool, len(a.Pools))
		for i, p := range a.Pools {
			cp := p
			if len(p.Models) > 0 {
				cp.Models = slices.Clone(p.Models)
			}
			if len(p.Windows) > 0 {
				cp.Windows = make([]QuotaWindow, len(p.Windows))
				for j, w := range p.Windows {
					cw := w
					if len(w.Models) > 0 {
						cw.Models = slices.Clone(w.Models)
					}
					if w.ResetsAt != nil {
						s := *w.ResetsAt
						cw.ResetsAt = &s
					}
					cp.Windows[j] = cw
				}
			}
			out.Pools[i] = cp
		}
	}
	return out
}

// ---------------------------------------------------------------- disk cache

func (qm *quotaManager) cacheFile() string {
	if qm.cacheDir == "" {
		return ""
	}
	return filepath.Join(qm.cacheDir, "quota.json")
}

func (qm *quotaManager) ensureLoadedLocked() {
	if qm.loaded {
		return
	}
	qm.loaded = true
	fp := qm.cacheFile()
	if fp == "" {
		return
	}
	b, err := os.ReadFile(fp)
	if err != nil {
		return
	}
	var snap QuotaSnapshot
	if json.Unmarshal(b, &snap) != nil {
		return
	}
	if snap.Agents == nil {
		snap.Agents = []AgentQuota{}
	}
	qm.magpies, snap.Magpies = snap.Magpies, nil
	qm.snapshot = snap
	if snap.UpdatedAt != "" {
		if t, err := time.Parse(time.RFC3339, snap.UpdatedAt); err == nil {
			qm.fetchedAt = t
		}
	}
}

func (qm *quotaManager) saveDiskLocked() {
	fp := qm.cacheFile()
	if fp == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(fp), 0o700); err != nil {
		return
	}
	disk := QuotaSnapshot{
		UpdatedAt: qm.snapshot.UpdatedAt,
		Agents:    qm.snapshot.Agents,
		Magpies:   qm.magpies,
	}
	if disk.Agents == nil {
		disk.Agents = []AgentQuota{}
	}
	b, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(fp), ".quota-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return
	}
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, fp); err != nil {
		os.Remove(tmpName)
	}
}

// ---------------------------------------------------------------- Antigravity collector

type agyCredState struct {
	hasCreds      bool
	hasOAuthToken bool
	hasAPIKeyEnv  bool
	fingerprint   string
}

func fileHasNonSpaceContent(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, _ := f.Read(buf)
	return len(bytes.TrimSpace(buf[:n])) > 0
}

// agyCredentialState performs a read-only check of local Antigravity CLI
// credential files and API key/ADC env vars without logging or retaining any
// secret contents. The returned fingerprint tracks file mtime/size and env
// presence so failure backoff invalidates immediately when credentials change.
func agyCredentialState(home string) agyCredState {
	var st agyCredState
	var fp strings.Builder
	if strings.TrimSpace(home) != "" {
		paths := []string{
			filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token"),
			filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token-unified"),
			filepath.Join(home, ".gemini", "antigravity", "antigravity-oauth-token"),
			filepath.Join(home, ".gemini", "antigravity", "antigravity-oauth-token-unified"),
		}
		for i, p := range paths {
			fi, err := os.Stat(p)
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			fp.WriteString(strconv.Itoa(i))
			fp.WriteByte(':')
			fp.WriteString(strconv.FormatInt(fi.ModTime().UnixNano(), 10))
			fp.WriteByte(':')
			fp.WriteString(strconv.FormatInt(fi.Size(), 10))
			fp.WriteByte(';')
			if fi.Size() > 0 && fileHasNonSpaceContent(p) {
				st.hasOAuthToken = true
			}
		}
	}
	hasGeminiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY")) != ""
	hasGoogleKey := strings.TrimSpace(os.Getenv("GOOGLE_API_KEY")) != ""
	hasADC := strings.TrimSpace(os.Getenv("AGY_ADC_AUTH")) != ""
	st.hasAPIKeyEnv = hasGeminiKey || hasGoogleKey
	st.hasCreds = st.hasOAuthToken || st.hasAPIKeyEnv || hasADC
	fp.WriteString("env:")
	if hasGeminiKey {
		fp.WriteByte('1')
	} else {
		fp.WriteByte('0')
	}
	if hasGoogleKey {
		fp.WriteByte('1')
	} else {
		fp.WriteByte('0')
	}
	if hasADC {
		fp.WriteByte('1')
	} else {
		fp.WriteByte('0')
	}
	st.fingerprint = fp.String()
	return st
}

// agyHeadlessEnv returns a subprocess environment that prevents agy probes
// from opening a desktop browser (/usr/bin/open on macOS or xdg-open on Linux)
// when OAuth credentials are missing, expired, or rejected upstream.
func agyHeadlessEnv(base []string) []string {
	out := make([]string, 0, len(base)+6)
	hasSSHConn := false
	hasSSHClient := false
	hasSSHTTY := false
	for _, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch k {
		case "NO_OPEN_BROWSER", "NO_BROWSER", "BROWSER", "DISPLAY", "WAYLAND_DISPLAY":
			continue
		case "SSH_CONNECTION":
			if strings.TrimSpace(v) != "" {
				hasSSHConn = true
			} else {
				continue
			}
		case "SSH_CLIENT":
			if strings.TrimSpace(v) != "" {
				hasSSHClient = true
			} else {
				continue
			}
		case "SSH_TTY":
			if strings.TrimSpace(v) != "" {
				hasSSHTTY = true
			} else {
				continue
			}
		}
		out = append(out, kv)
	}
	out = append(out,
		"NO_OPEN_BROWSER=1",
		"NO_BROWSER=1",
		"BROWSER=false",
	)
	if !hasSSHConn {
		out = append(out, "SSH_CONNECTION=127.0.0.1 1 127.0.0.1 22")
	}
	if !hasSSHClient {
		out = append(out, "SSH_CLIENT=127.0.0.1 1 22")
	}
	if !hasSSHTTY {
		out = append(out, "SSH_TTY=/dev/null")
	}
	return out
}

type agyAuthPromptWatcher struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	cancel    context.CancelFunc
	triggered bool
}

func newAgyAuthPromptWatcher(cancel context.CancelFunc) *agyAuthPromptWatcher {
	return &agyAuthPromptWatcher{cancel: cancel}
}

func (w *agyAuthPromptWatcher) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	already := w.triggered
	var low string
	if !already {
		low = strings.ToLower(w.buf.String())
	}
	if !already && isAgyAuthPromptText(low) {
		w.triggered = true
		cancel := w.cancel
		w.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return n, err
	}
	w.mu.Unlock()
	return n, err
}

func (w *agyAuthPromptWatcher) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func (w *agyAuthPromptWatcher) Triggered() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.triggered
}

func isAgyAuthPromptText(low string) bool {
	return strings.Contains(low, "authentication required") ||
		strings.Contains(low, "visit the url to log in") ||
		strings.Contains(low, "opening your browser to sign in") ||
		strings.Contains(low, "please sign in to view available models")
}

func agyUnauthenticatedQuota(updatedAt string) AgentQuota {
	return AgentQuota{
		Kind:      "agy",
		Name:      "Antigravity",
		Status:    "degraded",
		Source:    "cli",
		Plan:      "未登录",
		UpdatedAt: updatedAt,
		Note:      "本机 Antigravity 尚未登录（请在终端运行 agy）",
	}
}

func isAgyUnauthenticatedQuota(ag AgentQuota) bool {
	return ag.Status == "degraded" && (ag.Plan == "未登录" || strings.Contains(ag.Note, "尚未登录"))
}

func (qm *quotaManager) checkAgyBackoff(credSig string, now time.Time) (AgentQuota, bool) {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	if qm.agyBackoffUntil.IsZero() {
		return AgentQuota{}, false
	}
	if credSig != qm.agyBackoffCredSig {
		qm.agyBackoffUntil = time.Time{}
		qm.agyBackoffCredSig = ""
		qm.agyBackoffResult = AgentQuota{}
		return AgentQuota{}, false
	}
	if !now.Before(qm.agyBackoffUntil) {
		return AgentQuota{}, false
	}
	cached := cloneAgentQuota(qm.agyBackoffResult)
	cached.UpdatedAt = now.UTC().Format(time.RFC3339)
	cached.fromBackoff = true
	cached.timedOut = false
	return cached, true
}

func (qm *quotaManager) recordAgyBackoff(credSig string, res AgentQuota, now time.Time) {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	qm.agyBackoffUntil = now.Add(qm.getAgyFailureBackoff())
	qm.agyBackoffCredSig = credSig
	qm.agyBackoffResult = cloneAgentQuota(res)
}

func (qm *quotaManager) clearAgyBackoff() {
	qm.mu.Lock()
	defer qm.mu.Unlock()
	qm.agyBackoffUntil = time.Time{}
	qm.agyBackoffCredSig = ""
	qm.agyBackoffResult = AgentQuota{}
}

func (qm *quotaManager) collectAgy(ctx context.Context) AgentQuota {
	now := qm.now()
	nowStr := now.UTC().Format(time.RFC3339)
	bin := findBin("agy", qm.home)
	if bin == "" {
		return AgentQuota{}
	}
	cred := agyCredentialState(qm.home)
	if !cred.hasCreds {
		res := agyUnauthenticatedQuota(nowStr)
		qm.recordAgyBackoff(cred.fingerprint, res, now)
		return res
	}
	if cached, ok := qm.checkAgyBackoff(cred.fingerprint, now); ok {
		return cached
	}

	cctx, cancel := context.WithTimeout(ctx, qm.getAgyTimeout())
	defer cancel()
	// `agy usage --json` is non-interactive: signed out it exits 1 with
	// "Please sign in…" instead of opening a browser sign-in like `-p /usage`.
	cmd := exec.CommandContext(cctx, bin, "usage", "--json")
	if d := darwinSafeSubprocessDir(qm.home); d != "" {
		cmd.Dir = d
	}
	cmd.Env = agyHeadlessEnv(os.Environ())
	cmd.WaitDelay = 500 * time.Millisecond
	var stdout bytes.Buffer
	stderrWatcher := newAgyAuthPromptWatcher(cancel)
	cmd.Stdout = &stdout
	cmd.Stderr = stderrWatcher
	err := cmd.Run()
	stderrStr := stderrWatcher.String()
	if stderrWatcher.Triggered() {
		res := agyUnauthenticatedQuota(nowStr)
		qm.recordAgyBackoff(cred.fingerprint, res, qm.now())
		return res
	}
	if errors.Is(cctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		lowErr := strings.ToLower(stderrStr + "\n" + stdout.String())
		if strings.Contains(lowErr, "authentication required") || strings.Contains(lowErr, "not signed in") ||
			strings.Contains(lowErr, "not logged in") || strings.Contains(lowErr, "please sign in") ||
			strings.Contains(lowErr, "visit the url to log in") {
			res := agyUnauthenticatedQuota(nowStr)
			qm.recordAgyBackoff(cred.fingerprint, res, qm.now())
			return res
		}
		res := AgentQuota{
			Kind: "agy", Name: "Antigravity", Status: "error", Source: "cli",
			UpdatedAt: nowStr, Note: "读取额度超时", timedOut: true,
		}
		qm.recordAgyBackoff(cred.fingerprint, res, qm.now())
		return res
	}
	exitCode := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			exitCode = ee.ExitCode()
		} else {
			return AgentQuota{
				Kind: "agy", Name: "Antigravity", Status: "error", Source: "cli",
				UpdatedAt: nowStr, Note: "读取额度超时或命令不可用",
			}
		}
	}
	res := parseAgyUsageOutput(stdout.Bytes(), stderrStr, exitCode, nowStr)
	if isAgyUnauthenticatedQuota(res) || res.timedOut {
		qm.recordAgyBackoff(cred.fingerprint, res, qm.now())
	} else if res.Status == "ok" || (res.Status == "degraded" && res.Plan == "API Key 模式") {
		qm.clearAgyBackoff()
	}
	return res
}

func parseAgyUsageOutput(stdout []byte, stderr string, exitCode int, updatedAt string) AgentQuota {
	base := AgentQuota{
		Kind:      "agy",
		Name:      "Antigravity",
		Source:    "cli",
		UpdatedAt: updatedAt,
	}
	combinedLow := strings.ToLower(stderr + "\n" + string(stdout))
	if exitCode == 2 || strings.Contains(combinedLow, "api key") || strings.Contains(combinedLow, "api_key") {
		base.Status = "degraded"
		base.Plan = "API Key 模式"
		base.Note = "当前走 API Key 计费，无订阅周期窗口"
		return base
	}
	if strings.Contains(combinedLow, "not logged in") || strings.Contains(combinedLow, "not signed in") ||
		strings.Contains(combinedLow, "please sign in") || strings.Contains(combinedLow, "authentication required") ||
		strings.Contains(combinedLow, "unauthenticated") {
		base.Status = "degraded"
		base.Plan = "未登录"
		base.Note = "本机 Antigravity 尚未登录（请在终端运行 agy）"
		return base
	}
	if exitCode != 0 && len(bytes.TrimSpace(stdout)) == 0 {
		base.Status = "error"
		base.Note = "无法读取本机 Antigravity 额度状态"
		return base
	}

	var env struct {
		Status   string `json:"status"`
		Response string `json:"response"`
		Command  *struct {
			Name string `json:"name"`
			Data *struct {
				Groups []struct {
					Name    string   `json:"name"`
					Models  []string `json:"models"`
					Buckets []struct {
						ID                string   `json:"id"`
						Name              string   `json:"name"`
						Window            string   `json:"window"`
						RemainingFraction *float64 `json:"remaining_fraction"`
						ResetTime         string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if !decodeJSONFlexible(stdout, &env) {
		if strings.Contains(combinedLow, "not logged in") || strings.Contains(combinedLow, "unauthenticated") {
			base.Status = "degraded"
			base.Plan = "未登录"
			base.Note = "本机 Antigravity 尚未登录"
			return base
		}
		base.Status = "error"
		base.Note = "解析 Antigravity 额度输出失败"
		return base
	}

	var pools []QuotaPool
	if env.Command != nil && env.Command.Data != nil && len(env.Command.Data.Groups) > 0 {
		for _, g := range env.Command.Data.Groups {
			var wins []QuotaWindow
			for _, b := range g.Buckets {
				if b.RemainingFraction == nil {
					continue
				}
				id, lbl := normalizeAgyWindow(b.Window, b.ID, b.Name)
				pct := clampPct(int(math.Round(*b.RemainingFraction * 100)))
				wins = append(wins, QuotaWindow{
					ID:           id,
					Label:        lbl,
					RemainingPct: pct,
					ResetsAt:     normalizeResetISO(b.ResetTime),
					DurationMins: fixedQuotaWindowMinutes(id),
				})
			}
			if len(wins) == 0 {
				continue
			}
			sortQuotaWindows(wins)
			pools = append(pools, QuotaPool{
				Group:   shortenAgyGroup(g.Name),
				Models:  cleanQuotaModels(g.Models),
				Windows: wins,
			})
		}
	} else if strings.TrimSpace(env.Response) != "" {
		pools = parseAgyUsageTSV(env.Response)
	}

	if len(pools) == 0 {
		if strings.EqualFold(env.Status, "ERROR") || exitCode != 0 {
			base.Status = "error"
			base.Note = "上游额度接口返回异常"
			return base
		}
		base.Status = "degraded"
		base.Note = "暂无可用订阅窗口数据"
		return base
	}

	markCompactFullPools(pools)
	base.Status = "ok"
	base.Pools = pools
	return base
}

func parseAgyUsageTSV(resp string) []QuotaPool {
	order := []string{}
	byGroup := map[string][]QuotaWindow{}
	for _, raw := range strings.Split(resp, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		group := shortenAgyGroup(parts[0])
		id, lbl := normalizeAgyWindow("", "", parts[1])
		pctStr := strings.TrimSuffix(strings.TrimSpace(parts[2]), "%")
		pctFloat, err := strconv.ParseFloat(pctStr, 64)
		if err != nil {
			continue
		}
		var reset *string
		if len(parts) >= 4 {
			reset = normalizeResetISO(parts[3])
		}
		if _, exists := byGroup[group]; !exists {
			order = append(order, group)
		}
		byGroup[group] = append(byGroup[group], QuotaWindow{
			ID:           id,
			Label:        lbl,
			RemainingPct: clampPct(int(math.Round(pctFloat))),
			ResetsAt:     reset,
			DurationMins: fixedQuotaWindowMinutes(id),
		})
	}
	pools := make([]QuotaPool, 0, len(order))
	for _, g := range order {
		wins := byGroup[g]
		sortQuotaWindows(wins)
		pools = append(pools, QuotaPool{Group: g, Windows: wins})
	}
	return pools
}

func shortenAgyGroup(name string) string {
	t := strings.TrimSpace(name)
	low := strings.ToLower(t)
	switch {
	case low == "gemini models" || low == "gemini":
		return "Gemini"
	case strings.Contains(low, "claude") && strings.Contains(low, "gpt"):
		return "Claude / GPT"
	default:
		return t
	}
}

func normalizeAgyWindow(win, id, name string) (string, string) {
	w := strings.ToLower(strings.TrimSpace(win))
	lowID := strings.ToLower(strings.TrimSpace(id))
	lowName := strings.ToLower(strings.TrimSpace(name))
	switch {
	case w == "5h" || strings.Contains(lowID, "5h") || strings.Contains(lowName, "five hour") || strings.Contains(lowName, "5-hour"):
		return "5h", "5 小时"
	case w == "weekly" || strings.Contains(lowID, "weekly") || strings.Contains(lowName, "weekly"):
		return "weekly", "周额度"
	case w != "":
		return w, w
	case id != "":
		return id, orStr(strings.TrimSpace(name), id)
	default:
		return "window", orStr(strings.TrimSpace(name), "周期额度")
	}
}

func fixedQuotaWindowMinutes(window string) int {
	switch window {
	case "5h":
		return 5 * 60
	case "weekly":
		return 7 * 24 * 60
	default:
		return 0
	}
}

func markCompactFullPools(pools []QuotaPool) {
	if len(pools) <= 1 {
		return
	}
	for i := 1; i < len(pools); i++ {
		allFullUnused := len(pools[i].Windows) > 0
		for _, w := range pools[i].Windows {
			if w.RemainingPct < 100 || w.ResetsAt != nil {
				allFullUnused = false
				break
			}
		}
		if allFullUnused {
			pools[i].CompactFull = true
		}
	}
}

// ---------------------------------------------------------------- Codex collector

type codexRateWindowRaw struct {
	UsedPercent        *float64 `json:"usedPercent"`
	UsedPercentSnake   *float64 `json:"used_percent"`
	WindowDurationMins int      `json:"windowDurationMins"`
	WindowDurationSnk  int      `json:"window_duration_mins"`
	ResetsAt           int64    `json:"resetsAt"`
	ResetsAtSnake      int64    `json:"resets_at"`
}

func (w *codexRateWindowRaw) usedPct() (float64, bool) {
	if w == nil {
		return 0, false
	}
	if w.UsedPercent != nil {
		return *w.UsedPercent, true
	}
	if w.UsedPercentSnake != nil {
		return *w.UsedPercentSnake, true
	}
	return 0, false
}

func (w *codexRateWindowRaw) durationMins() int {
	if w == nil {
		return 0
	}
	if w.WindowDurationMins > 0 {
		return w.WindowDurationMins
	}
	return w.WindowDurationSnk
}

func (w *codexRateWindowRaw) resetsUnix() int64 {
	if w == nil {
		return 0
	}
	if w.ResetsAt > 0 {
		return w.ResetsAt
	}
	return w.ResetsAtSnake
}

type codexRateLimitsRaw struct {
	LimitID              string              `json:"limitId"`
	LimitIDSnake         string              `json:"limit_id"`
	LimitName            string              `json:"limitName"`
	LimitNameSnake       string              `json:"limit_name"`
	NormalModelSlug      string              `json:"normalModelSlug"`
	NormalModelSlugSnake string              `json:"normal_model_slug"`
	Primary              *codexRateWindowRaw `json:"primary"`
	Secondary            *codexRateWindowRaw `json:"secondary"`
	Credits              *struct {
		HasCredits bool `json:"hasCredits"`
		Unlimited  bool `json:"unlimited"`
	} `json:"credits"`
	PlanType      string `json:"planType"`
	PlanTypeSnake string `json:"plan_type"`
}

func (r *codexRateLimitsRaw) plan() string {
	if r == nil {
		return ""
	}
	return formatPlanName(orStr(r.PlanType, r.PlanTypeSnake))
}

func (r *codexRateLimitsRaw) limitID() string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(orStr(r.LimitID, r.LimitIDSnake))
}

func (r *codexRateLimitsRaw) limitName() string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(orStr(r.LimitName, r.LimitNameSnake))
}

func (r *codexRateLimitsRaw) modelSlug() string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(orStr(r.NormalModelSlug, r.NormalModelSlugSnake))
}

func (qm *quotaManager) collectCodex(ctx context.Context) AgentQuota {
	nowStr := qm.now().UTC().Format(time.RFC3339)
	bin := findBin("codex", qm.home)
	if bin == "" {
		return AgentQuota{}
	}
	if codexUsesCustomProviderSettings(qm.codexHome) {
		return AgentQuota{
			Kind: "codex", Name: "Codex", Plan: "API / 网关模式", Status: "degraded",
			Source: "config", UpdatedAt: nowStr, Note: "当前走 API 通道，无订阅周期窗口",
		}
	}
	cctx, cancel := context.WithTimeout(ctx, qm.getCodexTimeout())
	defer cancel()

	raw, err := fetchCodexAppServerRateLimits(cctx, bin)
	timedOut := errors.Is(cctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)
	if err == nil && len(raw) > 0 {
		ag := parseCodexAppServerRateLimits(raw, nowStr)
		if ag.Status == "ok" {
			return ag
		}
		// If app-server returned null windows, try 0ms rollout JSONL fallback before degrading.
		if local, ok := qm.collectCodexRolloutOnly(); ok {
			return local
		}
		return ag
	}
	// app-server failed or timed out: try 0ms local rollout JSONL fallback.
	if local, ok := qm.collectCodexRolloutOnly(); ok {
		return local
	}
	note := "读取 Codex 额度超时或服务不可用"
	if timedOut {
		note = "读取 Codex 额度超时"
	}
	return AgentQuota{
		Kind: "codex", Name: "Codex", Status: "error", Source: "app-server",
		UpdatedAt: nowStr, Note: note, timedOut: timedOut,
	}
}

func (qm *quotaManager) collectCodexRolloutOnly() (AgentQuota, bool) {
	if codexUsesCustomProviderSettings(qm.codexHome) {
		return AgentQuota{}, false
	}
	rl, modTime, ok := readCodexRolloutRateLimits(qm.codexHome)
	if !ok || rl == nil {
		return AgentQuota{}, false
	}
	updatedAt := qm.now().UTC().Format(time.RFC3339)
	if !modTime.IsZero() {
		updatedAt = modTime.UTC().Format(time.RFC3339)
	}
	ag := buildCodexAgentQuota(rl, "session", updatedAt)
	if ag.Status != "ok" {
		return AgentQuota{}, false
	}
	return ag, true
}

// codexUsesCustomProviderSettings inspects OPENAI_BASE_URL, CODEX_HOME/config.toml,
// and CODEX_HOME/auth.json read-only to check whether Codex CLI is routed to a
// custom provider / API gateway rather than OpenAI's ChatGPT subscription backend
// (never mutates user config or exposes secrets).
func codexUsesCustomProviderSettings(codexHome string) bool {
	if base := strings.TrimSpace(os.Getenv("OPENAI_BASE_URL")); base != "" && !isOfficialCodexChatGPTBaseURL(base) {
		return true
	}
	if codexHome == "" {
		return false
	}
	if b, err := os.ReadFile(filepath.Join(codexHome, "config.toml")); err == nil {
		if codexConfigUsesCustomProvider(string(b)) {
			return true
		}
	}
	return codexAuthModeIsAPIKey(codexHome)
}

func isOfficialCodexChatGPTBaseURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "chatgpt.com" || host == "www.chatgpt.com" || host == "chat.openai.com"
}

func codexAuthModeIsAPIKey(codexHome string) bool {
	b, err := os.ReadFile(filepath.Join(codexHome, "auth.json"))
	if err != nil {
		return false
	}
	var auth struct {
		AuthMode string `json:"auth_mode"`
	}
	if json.Unmarshal(b, &auth) != nil {
		return false
	}
	mode := strings.ToLower(strings.TrimSpace(auth.AuthMode))
	return mode == "apikey" || mode == "api_key"
}

func codexConfigUsesCustomProvider(raw string) bool {
	type profileCfg struct{ provider, baseURL, authMethod string }
	var (
		activeProfile string
		top           profileCfg
		profiles      = map[string]*profileCfg{}
		openaiBaseURL string
		openaiNoAuth  bool
		openaiToken   bool
		section       []string
		inArrayTable  bool
	)
	applyProfile := func(p *profileCfg, key, val string) {
		switch key {
		case "model_provider":
			p.provider = unquoteTOMLValue(val)
		case "openai_base_url":
			p.baseURL = unquoteTOMLValue(val)
		case "preferred_auth_method":
			p.authMethod = unquoteTOMLValue(val)
		}
	}

	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(stripTOMLComment(rawLine))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[[") && strings.HasSuffix(line, "]]") {
			section, inArrayTable = nil, true
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section, inArrayTable = parseTOMLTablePath(line[1:len(line)-1]), false
			continue
		}
		if inArrayTable {
			continue
		}
		kRaw, vRaw, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		kParts := parseTOMLTablePath(kRaw)
		if len(kParts) == 0 {
			continue
		}
		full := append(slices.Clone(section), kParts...)
		switch {
		case len(full) == 1 && full[0] == "profile":
			activeProfile = unquoteTOMLValue(vRaw)
		case len(full) == 1:
			applyProfile(&top, full[0], vRaw)
		case len(full) == 3 && full[0] == "profiles":
			p := profiles[full[1]]
			if p == nil {
				p = &profileCfg{}
				profiles[full[1]] = p
			}
			applyProfile(p, full[2], vRaw)
		case len(full) == 3 && full[0] == "model_providers" && strings.EqualFold(full[1], "openai"):
			switch full[2] {
			case "base_url":
				openaiBaseURL = unquoteTOMLValue(vRaw)
			case "requires_openai_auth":
				openaiNoAuth = strings.EqualFold(strings.TrimSpace(vRaw), "false")
			case "experimental_bearer_token":
				openaiToken = unquoteTOMLValue(vRaw) != ""
			}
		}
	}

	eff := top
	if p := profiles[activeProfile]; activeProfile != "" && p != nil {
		eff.provider = orStr(p.provider, eff.provider)
		eff.baseURL = orStr(p.baseURL, eff.baseURL)
		eff.authMethod = orStr(p.authMethod, eff.authMethod)
	}
	if m := strings.ToLower(strings.TrimSpace(eff.authMethod)); m == "apikey" || m == "api_key" {
		return true
	}
	if strings.TrimSpace(eff.baseURL) != "" && !isOfficialCodexChatGPTBaseURL(eff.baseURL) {
		return true
	}
	if p := strings.ToLower(strings.TrimSpace(eff.provider)); p != "" && p != "openai" {
		return true
	}
	return openaiNoAuth || openaiToken || (strings.TrimSpace(openaiBaseURL) != "" && !isOfficialCodexChatGPTBaseURL(openaiBaseURL))
}

func stripTOMLComment(line string) string {
	var inSingle, inDouble, escaped bool
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case inDouble:
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
		case inSingle:
			if c == '\'' {
				inSingle = false
			}
		default:
			if c == '"' {
				inDouble = true
			} else if c == '\'' {
				inSingle = true
			} else if c == '#' {
				return line[:i]
			}
		}
	}
	return line
}

func parseTOMLTablePath(raw string) []string {
	var parts []string
	var cur strings.Builder
	var inSingle, inDouble, escaped bool
	flush := func() {
		if s := unquoteTOMLValue(cur.String()); s != "" {
			parts = append(parts, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case inDouble:
			cur.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
		case inSingle:
			cur.WriteByte(c)
			if c == '\'' {
				inSingle = false
			}
		default:
			if c == '.' {
				flush()
				continue
			}
			if c == '"' {
				inDouble = true
			} else if c == '\'' {
				inSingle = true
			}
			cur.WriteByte(c)
		}
	}
	flush()
	return parts
}

func unquoteTOMLValue(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return strings.TrimSpace(u)
		}
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

// fetchCodexAppServerRateLimits queries a short-lived `codex app-server --listen stdio://`
// for `account/rateLimits/read` (with excludeResetCreditDetails: true).
func fetchCodexAppServerRateLimits(ctx context.Context, bin string) (json.RawMessage, error) {
	return codexAppServerCall(ctx, bin, false, "account/rateLimits/read", map[string]any{"excludeResetCreditDetails": true})
}

func parseCodexAppServerRateLimits(resultRaw []byte, updatedAt string) AgentQuota {
	var env struct {
		RateLimits          *codexRateLimitsRaw            `json:"rateLimits"`
		RateLimitsByLimitID map[string]*codexRateLimitsRaw `json:"rateLimitsByLimitId"`
	}
	if json.Unmarshal(resultRaw, &env) != nil {
		return AgentQuota{
			Kind: "codex", Name: "Codex", Status: "error", Source: "app-server",
			UpdatedAt: updatedAt, Note: "解析 Codex 额度响应失败",
		}
	}
	rl := env.RateLimits
	primaryKey := ""
	if rl != nil {
		primaryKey = rl.limitID()
	}
	if rl == nil || (rl.Primary == nil && rl.Secondary == nil) {
		for _, k := range sortedMapKeys(env.RateLimitsByLimitID) {
			cand := env.RateLimitsByLimitID[k]
			if cand != nil && (cand.Primary != nil || cand.Secondary != nil) {
				rl = cand
				primaryKey = orStr(cand.limitID(), k)
				break
			}
		}
	}
	ag := buildCodexAgentQuota(rl, "app-server", updatedAt)
	if ag.Status != "ok" || len(env.RateLimitsByLimitID) == 0 {
		return ag
	}
	seenKeys := map[string]bool{}
	if primaryKey != "" {
		seenKeys[strings.ToLower(primaryKey)] = true
	} else {
		seenKeys["codex"] = true
	}
	for _, k := range sortedMapKeys(env.RateLimitsByLimitID) {
		cand := env.RateLimitsByLimitID[k]
		if cand == nil {
			continue
		}
		cid := orStr(cand.limitID(), k)
		if seenKeys[strings.ToLower(cid)] || seenKeys[strings.ToLower(k)] {
			continue
		}
		wins := codexWindowsFromRaw(cand)
		if len(wins) == 0 {
			continue
		}
		seenKeys[strings.ToLower(cid)] = true
		seenKeys[strings.ToLower(k)] = true
		group := orStr(cand.limitName(), orStr(cand.modelSlug(), cid))
		if strings.EqualFold(group, "codex") && len(ag.Pools) > 0 && ag.Pools[0].Group == "" {
			continue
		}
		ag.Pools = append(ag.Pools, QuotaPool{
			Group:   group,
			Models:  cleanQuotaModels([]string{cand.modelSlug()}),
			Windows: wins,
		})
	}
	return ag
}

func codexWindowsFromRaw(rl *codexRateLimitsRaw) []QuotaWindow {
	if rl == nil {
		return nil
	}
	var wins []QuotaWindow
	addWin := func(rw *codexRateWindowRaw, fallbackID, fallbackLabel string) {
		used, ok := rw.usedPct()
		if !ok {
			return
		}
		mins := max(0, rw.durationMins())
		id, label := codexWindowLabel(mins, fallbackID, fallbackLabel)
		var resets *string
		if ts := rw.resetsUnix(); ts > 0 {
			s := time.Unix(ts, 0).UTC().Format(time.RFC3339)
			resets = &s
		}
		wins = append(wins, QuotaWindow{
			ID:           id,
			Label:        label,
			RemainingPct: clampPct(100 - int(math.Round(used))),
			ResetsAt:     resets,
			DurationMins: mins,
		})
	}
	addWin(rl.Primary, "primary", "主窗口")
	addWin(rl.Secondary, "secondary", "周额度")
	sortQuotaWindows(wins)
	return wins
}

func buildCodexAgentQuota(rl *codexRateLimitsRaw, source, updatedAt string) AgentQuota {
	base := AgentQuota{
		Kind:      "codex",
		Name:      "Codex",
		Source:    source,
		UpdatedAt: updatedAt,
	}
	if rl == nil {
		base.Status = "degraded"
		base.Plan = "API 模式"
		base.Note = "当前走 API 计费，无订阅周期窗口"
		return base
	}
	base.Plan = rl.plan()
	wins := codexWindowsFromRaw(rl)

	if len(wins) == 0 {
		base.Status = "degraded"
		if rl.Credits != nil && rl.Credits.Unlimited {
			base.Plan = orStr(base.Plan, "无限额度")
			base.Note = "当前套餐无周期窗口限制"
		} else {
			base.Plan = orStr(base.Plan, "API 模式")
			base.Note = "当前走 API 计费，无订阅周期窗口"
		}
		return base
	}

	base.Status = "ok"
	base.Pools = []QuotaPool{{
		Group:   "",
		Models:  cleanQuotaModels([]string{rl.modelSlug()}),
		Windows: wins,
	}}
	return base
}

func codexWindowLabel(mins int, fallbackID, fallbackLabel string) (string, string) {
	switch {
	case mins <= 0:
		return fallbackID, fallbackLabel
	case mins >= 240 && mins <= 360:
		return "5h", "5 小时窗口"
	case mins >= 9000 && mins <= 11520:
		return "weekly", "周额度"
	case mins >= 40000 && mins <= 46080:
		return "30d", "30 天窗口"
	case mins < 60:
		return fmt.Sprintf("%dm", mins), fmt.Sprintf("%d 分钟窗口", mins)
	case mins < 1440:
		h := int(math.Round(float64(mins) / 60))
		return fmt.Sprintf("%dh", h), fmt.Sprintf("%d 小时窗口", h)
	default:
		d := int(math.Round(float64(mins) / 1440))
		return fmt.Sprintf("%dd", d), fmt.Sprintf("%d 天窗口", d)
	}
}

// readCodexRolloutRateLimits performs a 0ms local read of the newest
// ~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl files looking for
// token_count.rate_limits, traversing dates newest-first and stopping as soon
// as the newest 5 non-empty rollout files have been collected.
func readCodexRolloutRateLimits(codexHome string) (*codexRateLimitsRaw, time.Time, bool) {
	if codexHome == "" {
		return nil, time.Time{}, false
	}
	type cand struct {
		path string
		mod  time.Time
		size int64
	}
	const maxCandidates = 5
	var files []cand
	walkCodexRolloutsRecent(codexHome, time.Time{}, func(p string, d os.DirEntry) bool {
		if fi, err := d.Info(); err == nil && fi.Size() > 0 {
			files = append(files, cand{path: p, mod: fi.ModTime(), size: fi.Size()})
			if len(files) >= maxCandidates {
				return false
			}
		}
		return true
	})
	if len(files) == 0 {
		return nil, time.Time{}, false
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	for _, f := range files {
		if rl, ts, ok := parseCodexRolloutFileRateLimits(f.path, f.size, f.mod); ok {
			return rl, ts, true
		}
	}
	return nil, time.Time{}, false
}

func parseCodexRolloutFileRateLimits(path string, size int64, mod time.Time) (*codexRateLimitsRaw, time.Time, bool) {
	f, err := tccPermGuard.open(path)
	if err != nil {
		return nil, time.Time{}, false
	}
	defer f.Close()
	const tail = 512 << 10
	if size > tail {
		_, _ = f.Seek(size-tail, io.SeekStart)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, time.Time{}, false
	}
	lines := bytes.Split(data, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 || !bytes.Contains(line, []byte(`"token_count"`)) || !bytes.Contains(line, []byte(`"rate_limits"`)) {
			continue
		}
		var ev struct {
			Timestamp string `json:"timestamp"`
			Payload   struct {
				Type       string              `json:"type"`
				RateLimits *codexRateLimitsRaw `json:"rate_limits"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &ev) != nil || ev.Payload.Type != "token_count" || ev.Payload.RateLimits == nil {
			continue
		}
		rl := ev.Payload.RateLimits
		if rl.Primary == nil && rl.Secondary == nil {
			continue
		}
		ts := mod
		if ev.Timestamp != "" {
			if parsed, err := time.Parse(time.RFC3339Nano, ev.Timestamp); err == nil {
				ts = parsed
			}
		}
		return rl, ts, true
	}
	return nil, time.Time{}, false
}

// ---------------------------------------------------------------- Claude Code collector

func (qm *quotaManager) collectClaude(ctx context.Context) AgentQuota {
	now := qm.now().UTC()
	nowStr := now.Format(time.RFC3339)
	bin := findBin("claude", qm.home)
	if bin == "" {
		return AgentQuota{}
	}

	// 1. Check optional read-only statusLine cache file (written if the user opted in).
	if ag, ok := qm.readClaudeStatuslineCache(now); ok {
		return ag
	}

	// 2. Non-invasive read-only auth check (`claude auth status`, discarding all PII).
	cctx, cancel := context.WithTimeout(ctx, quotaStatusTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "auth", "status")
	if d := darwinSafeSubprocessDir(qm.home); d != "" {
		cmd.Dir = d
	}
	cmd.WaitDelay = 500 * time.Millisecond
	out, err := cmd.Output()
	hasCustomAPI := claudeUsesCustomAPISettings(qm.claudeConfigDir)
	limitNote := scanClaudeRecentRateLimitNote(qm.claudeConfigDir, now)

	if err != nil && len(bytes.TrimSpace(out)) == 0 {
		if limitNote != "" {
			return AgentQuota{
				Kind: "claude", Name: "Claude Code", Plan: "订阅态", Status: "degraded",
				Source: "session", UpdatedAt: nowStr, Note: limitNote,
			}
		}
		if hasCustomAPI {
			return AgentQuota{
				Kind: "claude", Name: "Claude Code", Plan: "API / 网关模式", Status: "degraded",
				Source: "auth-status", UpdatedAt: nowStr, Note: "当前走 API 通道，无订阅周期窗口",
			}
		}
		return AgentQuota{
			Kind: "claude", Name: "Claude Code", Status: "optin", Source: "auth-status",
			UpdatedAt: nowStr, Note: "按对话被动同步 · 未开启状态行采集",
		}
	}
	return parseClaudeAuthStatus(out, hasCustomAPI, limitNote, nowStr)
}

func (qm *quotaManager) collectClaudeLocalOnly() (AgentQuota, bool) {
	now := qm.now().UTC()
	if ag, ok := qm.readClaudeStatuslineCache(now); ok {
		return ag, true
	}
	if note := scanClaudeRecentRateLimitNote(qm.claudeConfigDir, now); note != "" {
		return AgentQuota{
			Kind: "claude", Name: "Claude Code", Plan: "订阅态", Status: "degraded",
			Source: "session", UpdatedAt: now.Format(time.RFC3339), Note: note,
		}, true
	}
	return AgentQuota{}, false
}

// readClaudeStatuslineCache reads an optional local JSON cache written by a
// user-enabled Claude Code statusLine hook without modifying ~/.claude/settings.json.
func (qm *quotaManager) readClaudeStatuslineCache(now time.Time) (AgentQuota, bool) {
	if qm.cacheDir == "" {
		return AgentQuota{}, false
	}
	fp := filepath.Join(qm.cacheDir, "claude-statusline.json")
	b, err := os.ReadFile(fp)
	if err != nil {
		return AgentQuota{}, false
	}
	return parseClaudeStatuslineJSON(b, now)
}

func parseClaudeStatuslineJSON(raw []byte, now time.Time) (AgentQuota, bool) {
	var st struct {
		Plan       string `json:"plan"`
		UpdatedAt  string `json:"updated_at"`
		RateLimits *struct {
			FiveHour *struct {
				UsedPercentage *float64 `json:"used_percentage"`
				ResetsAt       int64    `json:"resets_at"`
			} `json:"five_hour"`
			SevenDay *struct {
				UsedPercentage *float64 `json:"used_percentage"`
				ResetsAt       int64    `json:"resets_at"`
			} `json:"seven_day"`
		} `json:"rate_limits"`
	}
	if json.Unmarshal(raw, &st) != nil || st.RateLimits == nil {
		return AgentQuota{}, false
	}
	var wins []QuotaWindow
	if fh := st.RateLimits.FiveHour; fh != nil && fh.UsedPercentage != nil {
		var resets *string
		if fh.ResetsAt > 0 {
			s := time.Unix(fh.ResetsAt, 0).UTC().Format(time.RFC3339)
			resets = &s
		}
		wins = append(wins, QuotaWindow{
			ID:           "5h",
			Label:        "5 小时窗口",
			RemainingPct: clampPct(100 - int(math.Round(*fh.UsedPercentage))),
			ResetsAt:     resets,
			DurationMins: fixedQuotaWindowMinutes("5h"),
		})
	}
	if sd := st.RateLimits.SevenDay; sd != nil && sd.UsedPercentage != nil {
		var resets *string
		if sd.ResetsAt > 0 {
			s := time.Unix(sd.ResetsAt, 0).UTC().Format(time.RFC3339)
			resets = &s
		}
		wins = append(wins, QuotaWindow{
			ID:           "weekly",
			Label:        "7 天窗口",
			RemainingPct: clampPct(100 - int(math.Round(*sd.UsedPercentage))),
			ResetsAt:     resets,
			DurationMins: fixedQuotaWindowMinutes("weekly"),
		})
	}
	if len(wins) == 0 {
		return AgentQuota{}, false
	}
	updatedAt := st.UpdatedAt
	if updatedAt == "" {
		updatedAt = now.UTC().Format(time.RFC3339)
	}
	plan := formatPlanName(st.Plan)
	if plan != "" {
		plan += " · 状态行同步"
	} else {
		plan = "状态行同步"
	}
	return AgentQuota{
		Kind:      "claude",
		Name:      "Claude Code",
		Plan:      plan,
		Status:    "ok",
		Source:    "statusline",
		UpdatedAt: updatedAt,
		Pools:     []QuotaPool{{Group: "", Windows: wins}},
	}, true
}

func parseClaudeAuthStatus(raw []byte, hasCustomAPI bool, limitNote, updatedAt string) AgentQuota {
	base := AgentQuota{
		Kind:      "claude",
		Name:      "Claude Code",
		Source:    "auth-status",
		UpdatedAt: updatedAt,
	}
	var st struct {
		LoggedIn         bool   `json:"loggedIn"`
		AuthMethod       string `json:"authMethod"`
		APIProvider      string `json:"apiProvider"`
		SubscriptionType string `json:"subscriptionType"`
	}
	if !decodeJSONFlexible(raw, &st) {
		low := strings.ToLower(string(raw))
		if strings.Contains(low, "not logged in") || strings.Contains(low, "logged out") {
			base.Status = "degraded"
			base.Plan = "未登录"
			base.Note = "本机 Claude Code 尚未登录"
			return base
		}
		if hasCustomAPI {
			base.Status = "degraded"
			base.Plan = "API / 网关模式"
			base.Note = "当前走 API 通道，无订阅周期窗口"
			return base
		}
		base.Status = "optin"
		base.Plan = "订阅态"
		base.Note = orStr(limitNote, "按对话被动同步 · 未开启状态行采集")
		return base
	}

	if hasCustomAPI || (st.APIProvider != "" && !strings.EqualFold(st.APIProvider, "firstParty")) ||
		strings.Contains(strings.ToLower(st.AuthMethod), "api_key") {
		base.Status = "degraded"
		base.Plan = "API / 网关模式"
		base.Note = "当前走 API 通道，无订阅周期窗口"
		return base
	}
	if !st.LoggedIn {
		base.Status = "degraded"
		base.Plan = "未登录"
		base.Note = "本机 Claude Code 尚未登录"
		return base
	}

	plan := formatPlanName(st.SubscriptionType)
	if plan == "" {
		plan = "订阅态"
	}
	base.Plan = plan
	if limitNote != "" {
		base.Status = "degraded"
		base.Source = "session"
		base.Note = limitNote
		return base
	}
	base.Status = "optin"
	base.Note = "按对话被动同步 · 未开启状态行采集"
	return base
}

// claudeUsesCustomAPISettings inspects ~/.claude/settings.json read-only to check
// whether a custom gateway or API key env override is configured (never exposes values).
func claudeUsesCustomAPISettings(configDir string) bool {
	if os.Getenv("ANTHROPIC_BASE_URL") != "" || os.Getenv("ANTHROPIC_API_KEY") != "" {
		return true
	}
	if configDir == "" {
		return false
	}
	b, err := os.ReadFile(filepath.Join(configDir, "settings.json"))
	if err != nil {
		return false
	}
	var cfg struct {
		Env map[string]string `json:"env"`
	}
	if json.Unmarshal(b, &cfg) != nil {
		return false
	}
	return strings.TrimSpace(cfg.Env["ANTHROPIC_BASE_URL"]) != "" ||
		strings.TrimSpace(cfg.Env["ANTHROPIC_API_KEY"]) != ""
}

var claudeLimitHitRe = regexp.MustCompile(`(?i)(you'?ve hit your (?:usage |session |weekly )?limit[^"\n]{0,60}|usage limit reached[^"\n]{0,60}|rate limit[^"\n]{0,40}resets [^"\n]{0,32})`)

// scanClaudeRecentRateLimitNote scans the tails of the most recent local Claude
// session transcripts (within 5h) to detect an explicit rate-limit hit without
// modifying any files or hitting network endpoints. Project directories are
// ordered by mtime descending with early stopping so large historical archives
// never trigger a full directory tree walk.
func scanClaudeRecentRateLimitNote(configDir string, now time.Time) string {
	if configDir == "" {
		return ""
	}
	projectsDir := filepath.Join(configDir, "projects")
	if tccPermGuard.isDenied(projectsDir) {
		return ""
	}
	cutoff := now.Add(-5 * time.Hour)
	staleCutoff := now.Add(-48 * time.Hour)
	deadline := time.Now().Add(claudeFallbackScanBudget)
	type cand struct {
		path string
		mod  time.Time
		size int64
	}
	const (
		maxRecentFiles = 3
		maxStaleDirs   = 16
	)
	var files []cand
	staleChecked := 0
	for _, dir := range claudeProjectSubdirsSorted(projectsDir, time.Time{}) {
		if time.Now().After(deadline) {
			break
		}
		if !dir.mod.IsZero() && dir.mod.Before(cutoff) {
			if len(files) >= maxRecentFiles {
				break
			}
			if dir.mod.Before(staleCutoff) {
				staleChecked++
				if staleChecked > maxStaleDirs {
					break
				}
			}
		}
		entries, err := tccPermGuard.readDir(dir.path)
		if err != nil {
			continue
		}
		for i, d := range entries {
			if i&31 == 31 && time.Now().After(deadline) {
				break
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
				continue
			}
			if fi, e := d.Info(); e == nil && fi.Size() > 0 && fi.ModTime().After(cutoff) {
				files = append(files, cand{path: filepath.Join(dir.path, d.Name()), mod: fi.ModTime(), size: fi.Size()})
			}
		}
	}
	if len(files) == 0 {
		return ""
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	limit := min(len(files), maxRecentFiles)
	for _, f := range files[:limit] {
		if note := extractClaudeLimitFromTranscript(f.path, f.size); note != "" {
			return note
		}
	}
	return ""
}

func extractClaudeLimitFromTranscript(path string, size int64) string {
	f, err := tccPermGuard.open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	const tail = 64 << 10
	if size > tail {
		_, _ = f.Seek(size-tail, io.SeekStart)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	lines := bytes.Split(data, []byte{'\n'})
	// Only check the last few events; if the user already resumed successfully after a limit hit, ignore stale hits.
	checked := 0
	for i := len(lines) - 1; i >= 0 && checked < 10; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		checked++
		var ev struct {
			Type      string `json:"type"`
			IsAPIWait bool   `json:"isApiErrorMessage"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		// A normal non-error assistant message after the hit means quota recovered.
		if ev.Type == "assistant" && !ev.IsAPIWait && !bytes.Contains(bytes.ToLower(ev.Message.Content), []byte("limit")) {
			return ""
		}
		if m := claudeLimitHitRe.FindString(string(ev.Message.Content)); m != "" {
			clean := strings.TrimSpace(strings.ReplaceAll(m, `\n`, " "))
			if len([]rune(clean)) > 80 {
				clean = string([]rune(clean)[:80]) + "…"
			}
			return "近期会话触及限额：" + clean
		}
	}
	return ""
}

// ---------------------------------------------------------------- Cursor collector

func (qm *quotaManager) collectCursor(ctx context.Context) AgentQuota {
	nowStr := qm.now().UTC().Format(time.RFC3339)
	bin := findBin("cursor-agent", qm.home)
	if bin == "" {
		return AgentQuota{}
	}
	cctx, cancel := context.WithTimeout(ctx, quotaCursorTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "status")
	if d := darwinSafeSubprocessDir(qm.home); d != "" {
		cmd.Dir = d
	}
	cmd.Env = append(cursorEnv(os.Environ()), "NO_COLOR=1")
	cmd.WaitDelay = 500 * time.Millisecond
	out, err := cmd.CombinedOutput()
	return parseCursorStatusOutput(string(out), err == nil, nowStr)
}

func parseCursorStatusOutput(raw string, ok bool, updatedAt string) AgentQuota {
	clean := strings.ToLower(stripANSI(raw))
	plan := "CLI 已安装"
	switch {
	case strings.Contains(clean, "not logged in") || strings.Contains(clean, "logged out") || strings.Contains(clean, "please login"):
		plan = "未登录"
	case ok && (strings.Contains(clean, "logged in") || strings.Contains(clean, "authenticated") || strings.Contains(clean, "active")):
		plan = "CLI 已登录"
	}
	return AgentQuota{
		Kind:      "cursor",
		Name:      "Cursor",
		Plan:      plan,
		Status:    "external",
		Source:    "status",
		UpdatedAt: updatedAt,
		Note:      "CLI 未开放实时额度接口",
		LinkText:  "控制台 ↗",
		LinkURL:   quotaCursorConsoleURL,
	}
}

// ---------------------------------------------------------------- shared helpers

func clampPct(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func normalizeResetISO(raw string) *string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil
		}
	}
	if t.Unix() <= 0 {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}

func sortQuotaWindows(wins []QuotaWindow) {
	rank := func(id string) int {
		switch id {
		case "5h", "primary":
			return 0
		case "weekly", "7d", "secondary":
			return 1
		case "30d", "monthly":
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(wins, func(i, j int) bool {
		return rank(wins[i].ID) < rank(wins[j].ID)
	})
}

func formatPlanName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	switch strings.ToLower(s) {
	case "free":
		return "Free"
	case "plus":
		return "Plus"
	case "pro":
		return "Pro"
	case "max":
		return "Max"
	case "ultra":
		return "Ultra"
	case "team":
		return "Team"
	case "enterprise":
		return "Enterprise"
	case "edu":
		return "Edu"
	default:
		if len(s) > 24 {
			s = s[:24]
		}
		return s
	}
}

func decodeJSONFlexible(raw []byte, dst any) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	if json.Unmarshal(trimmed, dst) == nil {
		return true
	}
	if idx := bytes.IndexByte(trimmed, '{'); idx > 0 {
		if json.Unmarshal(trimmed[idx:], dst) == nil {
			return true
		}
	}
	lines := bytes.Split(trimmed, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		l := bytes.TrimSpace(lines[i])
		if bytes.HasPrefix(l, []byte{'{'}) && json.Unmarshal(l, dst) == nil {
			return true
		}
	}
	return false
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func cleanQuotaModels(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, m := range raw {
		t := strings.TrimSpace(m)
		if t == "" {
			continue
		}
		low := strings.ToLower(t)
		if seen[low] {
			continue
		}
		seen[low] = true
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

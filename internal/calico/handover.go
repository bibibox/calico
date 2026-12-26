package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Manual handover guard errors, mapped to HTTP status codes by the API layer.
var (
	ErrHandoverRouterDown  = errors.New("calico router is not running")
	ErrHandoverInProgress  = errors.New("a handover is already in progress")
	ErrHandoverRouterBusy  = errors.New("calico is still answering; wait for the turn to finish")
	ErrHandoverHubUpdating = errors.New("hub is updating")
)

// Calico's own session grows with every event it handles. Before it fills up,
// Calico hands over: it writes what matters into memory/, then the hub
// starts it again in a fresh session that begins by reading it. The
// old session stays readable from the handover line in chat.

// What a session reads up front from memory/. upFrontBudget covers the up-front
// files (instructions.md, notes/index.md, tasks/index.md) and is the number
// every prompt and the memory page judge against (24 KB fits ~7K tokens of
// 3-byte UTF-8 Chinese); messages.md is written by the hub and shown separately.
const upFrontBudget = 24 << 10

const (
	// defaultRotatePct is the default context-usage percentage that triggers
	// automatic handover when Settings.RotatePct is unset (0).
	defaultRotatePct = 75

	// defaultRotateMaxTokens is the default anti-rot / tail-latency soft
	// ceiling on automatic router handover (272K tokens, aligned with Codex's
	// standard 272K context budget). It keeps large-window models (512K / 1M)
	// out of severe tail-latency / 600K+ context-rot zones while leaving smaller
	// windows (e.g. 200K * 75% = 150K) unchanged.
	// Override via Settings.RotateMaxTokens (0 = default, -1 = disable, >0 = custom)
	// or env CALICO_ROTATE_MAX_TOKENS ("0"/"-1"/"off" = disable, >0 = custom).
	defaultRotateMaxTokens = 272000
	rotateMaxTokensEnv     = "CALICO_ROTATE_MAX_TOKENS"

	// Auto-compact safety margin constants. Vendor/CLI auto-compaction fires
	// in-turn well before 100% of AutoCompactWindow (observed at 91-94% on
	// Claude Code), so Calico keeps at least 18% and >=50K tokens (~one full
	// multi-tool turn) of headroom below AutoCompactWindow, clamping small
	// windows (<167K) to a monotonic 70% proportional floor so the ceiling
	// never turns negative or tiny.
	autoCompactSafePct       = 82
	autoCompactSafeMargin    = 50000
	autoCompactSmallFloorPct = 70

	// defaultFallbackContextWindow is the conservative context window assumed
	// when a transcript or engine omits its window size (matching context.go
	// and router_context_window.go).
	defaultFallbackContextWindow = 200000

	// Quality-first long-absence idle rotation thresholds.
	// Short/medium prompt-cache expiries (5m / 10m / 30m / 1h) never trigger
	// silent session rotation just to save prefill tokens; only a genuine
	// cross-period absence (>= 3h idle, outside active human interaction and
	// with no unresolved approval/decision cards) on an already heavy context
	// (>= 80% of the active handover threshold — i.e. 60% of the model's
	// context window at the default 75% rotate_pct) qualifies for lightweight
	// pre-wake rotation.
	routerIdleLongAbsenceTTL    = 3 * time.Hour
	routerIdleLongAbsenceCapPct = 80

	// routerIdleActiveHumanProtectWindow blocks unflushed silent rotation while
	// the human has been actively conversing within this window.
	routerIdleActiveHumanProtectWindow = 30 * time.Minute
	// Minimum context growth above a freshly sampled startup baseline before
	// long-idle rotation triggers (effectiveMin = max(floor, baseline+30K, baseline*1.5)).
	routerIdleBaselineMinGrowthTokens = 30000
)

// idleColdCachePolicy defines the idle duration and context-size thresholds
// for lightweight pre-wake rotation of an idle router session after long absence.
type idleColdCachePolicy struct {
	ttl       time.Duration
	minTokens int
}

func parseTruthyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// claudeEnvCacheTTL resolves an explicit prompt-cache TTL override from
// Claude Code settings.json env or process environment. Returns 0 when no
// explicit TTL setting is present.
func claudeEnvCacheTTL(cfg claudeSettings) time.Duration {
	for _, k := range []string{"DISABLE_PROMPT_CACHING", "DISABLE_PROMPT_CACHING_1H", "ENABLE_PROMPT_CACHING_5M"} {
		if parseTruthyEnv(cfg.env(k)) {
			return 5 * time.Minute
		}
	}
	if parseTruthyEnv(cfg.env("ENABLE_PROMPT_CACHING_1H")) {
		return time.Hour
	}
	for _, k := range []string{"CLAUDE_CODE_PROMPT_CACHE_TTL", "ANTHROPIC_PROMPT_CACHE_TTL"} {
		raw := strings.ToLower(strings.TrimSpace(cfg.env(k)))
		if raw == "" {
			continue
		}
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
	}
	return 0
}

// idleColdCacheMinTTLForKind returns the shortest possible idle duration before
// reading transcript metadata, avoiding disk I/O during active or short-idle sessions.
func idleColdCacheMinTTLForKind(kind string) time.Duration {
	return routerIdleLongAbsenceTTL
}

func clampIdleRotateTTL(ttl time.Duration) time.Duration {
	if ttl < routerIdleLongAbsenceTTL {
		return routerIdleLongAbsenceTTL
	}
	return ttl
}

// effectiveIdleColdCacheMinTokens computes the adaptive context-size threshold
// for long-idle lightweight rotation from the policy floor and the session's
// first observed non-zero startup baseline:
//
//	effectiveMin = max(floorMin, baselineTokens + 30000, baselineTokens * 3 / 2)
//
// When baselineTokens <= 0 (e.g. after a Hub restart adopts an existing
// session without observing its first turn), it falls back cleanly to floorMin.
func effectiveIdleColdCacheMinTokens(floorMin, baselineTokens int) int {
	eff := floorMin
	if baselineTokens > 0 {
		if byGrowth := baselineTokens + routerIdleBaselineMinGrowthTokens; byGrowth > eff {
			eff = byGrowth
		}
		if byRatio := baselineTokens * 3 / 2; byRatio > eff {
			eff = byRatio
		}
	}
	return eff
}

// safeAutoCompactTokens returns a safe handover ceiling below a model/CLI's
// declared AutoCompactWindow so Calico hands over cleanly before in-turn
// vendor auto-compaction can preempt a turn:
//
//	safe = max(ceil(AutoCompactWindow * 70%), min(ceil(AutoCompactWindow * 82%), AutoCompactWindow - 50K))
func safeAutoCompactTokens(autoCompactWindow int) int {
	if autoCompactWindow <= 0 {
		return 0
	}
	byPct := int((int64(autoCompactWindow)*autoCompactSafePct + 99) / 100)
	byMargin := autoCompactWindow - autoCompactSafeMargin
	safe := byPct
	if byMargin < safe {
		safe = byMargin
	}
	floor := int((int64(autoCompactWindow)*autoCompactSmallFloorPct + 99) / 100)
	if safe < floor {
		safe = floor
	}
	return safe
}

func envRotateMaxTokens() int {
	raw, ok := os.LookupEnv(rotateMaxTokensEnv)
	if !ok {
		return defaultRotateMaxTokens
	}
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return defaultRotateMaxTokens
	}
	switch s {
	case "0", "-1", "off", "none", "false", "disabled", "unlimited":
		return 0
	}
	if n := parseContextWindowInt(s); n > 0 {
		return n
	}
	return defaultRotateMaxTokens
}

func resolveRotateMaxTokens(configured int) int {
	if configured < 0 {
		return 0
	}
	if validContextWindowTokens(configured) {
		return configured
	}
	return envRotateMaxTokens()
}

// effectiveIdleRotateFloorTokens returns the dynamic context-size floor for
// >= 3h long-absence lightweight rotation, scaled to 80% of the active
// handover threshold (effectiveRouterRotateTokens), or 0 when disabled.
func effectiveIdleRotateFloorTokens(u ctxUsage, rotatePct int) int {
	return effectiveIdleRotateFloorTokensWithCap(u, rotatePct, envRotateMaxTokens())
}

func effectiveIdleRotateFloorTokensWithCap(u ctxUsage, rotatePct, maxTokens int) int {
	capTokens := effectiveRouterRotateTokensWithCap(u, rotatePct, maxTokens)
	if capTokens <= 0 {
		return 0
	}
	return int((int64(capTokens)*routerIdleLongAbsenceCapPct + 99) / 100)
}

// idleColdCachePolicyForSession resolves the quality-first long-absence idle
// rotation policy (minimum idle duration and dynamic context-size floor) for a
// router session.
//
// Short/medium prompt-cache TTL expiries (5m, 10m, 30m, 1h) never trigger
// silent rotation. Every engine enforces at least routerIdleLongAbsenceTTL (3h)
// and a dynamic floor scaled to 80% of effectiveRouterRotateTokens(u, rotatePct)
// (falling back to 200K × rotatePct × 80% when the model window is unknown).
// If a plugin manifest, engine override, transcript, or Claude env explicitly
// declares a cache TTL longer than 3h, that longer TTL is preserved.
func idleColdCachePolicyForSession(kind string, u ctxUsage, rotatePct int, claudeCfg claudeSettings, declaredTTL time.Duration) idleColdCachePolicy {
	return idleColdCachePolicyForSessionWithCap(kind, u, rotatePct, envRotateMaxTokens(), claudeCfg, declaredTTL)
}

func idleColdCachePolicyForSessionWithCap(kind string, u ctxUsage, rotatePct, maxTokens int, claudeCfg claudeSettings, declaredTTL time.Duration) idleColdCachePolicy {
	minTokens := effectiveIdleRotateFloorTokensWithCap(u, rotatePct, maxTokens)
	if declaredTTL > 0 {
		return idleColdCachePolicy{
			ttl:       clampIdleRotateTTL(declaredTTL),
			minTokens: minTokens,
		}
	}
	if normalizeRouterLiveKind(strings.ToLower(strings.TrimSpace(kind))) == "claude" {
		ttl := u.CacheTTL
		if ttl <= 0 {
			ttl = claudeEnvCacheTTL(claudeCfg)
		}
		return idleColdCachePolicy{
			ttl:       clampIdleRotateTTL(ttl),
			minTokens: minTokens,
		}
	}
	return idleColdCachePolicy{
		ttl:       routerIdleLongAbsenceTTL,
		minTokens: minTokens,
	}
}

// effectiveRouterRotateTokens returns the exact minimum u.Used token count at
// which automatic handover triggers, scaled to the model's context window ×
// rotatePct%, bounded by safe headroom below any AutoCompactWindow, and
// capped by the active anti-rot soft ceiling (default 272K, overridable via
// CALICO_ROTATE_MAX_TOKENS or Settings.RotateMaxTokens), or 0 when automatic
// rotation is disabled (rotatePct <= 0).
func effectiveRouterRotateTokens(u ctxUsage, rotatePct int) int {
	return effectiveRouterRotateTokensWithCap(u, rotatePct, envRotateMaxTokens())
}

func effectiveRouterRotateTokensWithCap(u ctxUsage, rotatePct, maxTokens int) int {
	if rotatePct <= 0 {
		return 0
	}
	var capTokens int
	if u.Window > 0 {
		// Smallest integer used such that used*100/u.Window >= rotatePct,
		// matching ctxUsage.Pct() integer-division semantics.
		capTokens = int((int64(u.Window)*int64(rotatePct) + 99) / 100)
	} else if u.AutoCompactWindow > 0 {
		capTokens = safeAutoCompactTokens(u.AutoCompactWindow)
	} else {
		capTokens = int((int64(defaultFallbackContextWindow)*int64(rotatePct) + 99) / 100)
	}
	if u.AutoCompactWindow > 0 {
		if safeCompact := safeAutoCompactTokens(u.AutoCompactWindow); safeCompact > 0 && safeCompact < capTokens {
			capTokens = safeCompact
		}
	}
	if maxTokens > 0 && capTokens > maxTokens {
		capTokens = maxTokens
	}
	return capTokens
}

// shouldRotateForSize reports whether a router context usage warrants automatic
// handover under min(Window * rotatePct%, safeAutoCompactTokens(AutoCompactWindow),
// maxTokens) (or safe unknown-window fallback). rotatePct <= 0 disables
// automatic rotation completely.
func shouldRotateForSize(u ctxUsage, rotatePct int) (bool, string) {
	return shouldRotateForSizeWithCap(u, rotatePct, envRotateMaxTokens())
}

func shouldRotateForSizeWithCap(u ctxUsage, rotatePct, maxTokens int) (bool, string) {
	capTokens := effectiveRouterRotateTokensWithCap(u, rotatePct, maxTokens)
	if capTokens <= 0 || u.Used <= 0 || u.Used < capTokens {
		return false, ""
	}
	if u.Window > 0 && u.Pct() >= rotatePct {
		return true, "pct"
	}
	return true, "tokens"
}

// shouldRotateIdleColdCache reports whether an idle router session has crossed
// the long-absence idle threshold while holding a heavy context (using the
// dynamic policy floor without a sampled startup baseline).
func shouldRotateIdleColdCache(kind string, u ctxUsage, rotatePct int, idleDur time.Duration, claudeCfg claudeSettings, declaredTTL time.Duration) bool {
	return shouldRotateIdleColdCacheWithBaseline(kind, u, rotatePct, idleDur, claudeCfg, declaredTTL, 0)
}

// shouldRotateIdleColdCacheWithBaseline reports whether an idle router session
// has crossed the long-absence idle threshold (>= 3h) and holds a heavy context
// (>= dynamic policy floor and grown substantially beyond its startup baseline).
func shouldRotateIdleColdCacheWithBaseline(kind string, u ctxUsage, rotatePct int, idleDur time.Duration, claudeCfg claudeSettings, declaredTTL time.Duration, baselineTokens int) bool {
	return shouldRotateIdleColdCacheWithCap(kind, u, rotatePct, envRotateMaxTokens(), idleDur, claudeCfg, declaredTTL, baselineTokens)
}

func shouldRotateIdleColdCacheWithCap(kind string, u ctxUsage, rotatePct, maxTokens int, idleDur time.Duration, claudeCfg claudeSettings, declaredTTL time.Duration, baselineTokens int) bool {
	if rotatePct <= 0 {
		return false
	}
	p := idleColdCachePolicyForSessionWithCap(kind, u, rotatePct, maxTokens, claudeCfg, declaredTTL)
	if p.minTokens <= 0 {
		return false
	}
	minTokens := effectiveIdleColdCacheMinTokens(p.minTokens, baselineTokens)
	return idleDur >= p.ttl && u.Used >= minTokens
}

func (sp *Super) resetRouterBaselineLocked(arm bool) {
	if sp == nil {
		return
	}
	sp.routerBaselineTokens = 0
	sp.routerBaselineKey = ""
	sp.routerBaselineArmed = arm
}

func routerBaselineIdentity(sess, pane string) string {
	if s := strings.TrimSpace(sess); s != "" {
		return "s:" + s
	}
	if p := strings.TrimSpace(pane); p != "" {
		return "p:" + p
	}
	return ""
}

// observeRouterBaselineLocked samples the first non-zero context usage of a
// freshly launched/rotated router session as its startup baseline. Sessions
// adopted across a Hub restart keep routerBaselineTokens==0 (falling back to
// policy floorMin) unless the underlying session ID visibly rotates later.
func (sp *Super) observeRouterBaselineLocked(sess, pane string, used int, ended bool) {
	if sp == nil || sp.routerLaunching || sp.handover != nil || sp.dream != nil || ended {
		return
	}
	key := routerBaselineIdentity(sess, pane)
	if prev := sp.routerBaselineKey; prev != "" && key != "" && prev != key {
		sameKind := (strings.HasPrefix(prev, "s:") && strings.HasPrefix(key, "s:")) ||
			(strings.HasPrefix(prev, "p:") && strings.HasPrefix(key, "p:"))
		if sameKind {
			sp.routerBaselineTokens = 0
			sp.routerBaselineKey = ""
			sp.routerBaselineArmed = true
		} else if strings.HasPrefix(prev, "p:") && strings.HasPrefix(key, "s:") {
			// Session ID became known for the same pane: upgrade identity without resetting.
			sp.routerBaselineKey = key
		}
	}
	if used <= 0 {
		return
	}
	if sp.routerBaselineArmed {
		sp.routerBaselineTokens = used
		sp.routerBaselineKey = key
		sp.routerBaselineArmed = false
		return
	}
	if sp.routerBaselineKey == "" && key != "" {
		sp.routerBaselineKey = key
	}
}

const activeHandoverKVKey = "active_handover"

type activeHandoverMarker struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind,omitempty"`
	Session string    `json:"session,omitempty"`
	Pane    string    `json:"pane,omitempty"`
	Pct     int       `json:"pct,omitempty"`
	Worked  bool      `json:"worked,omitempty"`
}

type handover struct {
	at      time.Time
	kind    string
	session string
	pane    string
	pct     int
	worked  bool // the router picked up the flush prompt
}

func (sp *Super) setActiveHandover(h *handover) {
	if sp == nil || sp.db == nil || h == nil {
		return
	}
	m := activeHandoverMarker{
		At:      h.at,
		Kind:    h.kind,
		Session: strings.TrimSpace(h.session),
		Pane:    strings.TrimSpace(h.pane),
		Pct:     h.pct,
		Worked:  h.worked,
	}
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	sp.mu.Lock()
	sp.setRouterKVLocked(activeHandoverKVKey, string(b))
	sp.mu.Unlock()
	sp.flush()
}

func (sp *Super) loadActiveHandover() (activeHandoverMarker, bool) {
	if sp == nil || sp.db == nil {
		return activeHandoverMarker{}, false
	}
	var raw string
	if sp.db.QueryRow(`SELECT v FROM kv WHERE k=?`, activeHandoverKVKey).Scan(&raw) != nil || strings.TrimSpace(raw) == "" {
		return activeHandoverMarker{}, false
	}
	var m activeHandoverMarker
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return activeHandoverMarker{}, false
	}
	if m.Session == "" && m.Pane == "" {
		return activeHandoverMarker{}, false
	}
	if m.At.IsZero() {
		m.At = time.Now()
	}
	return m, true
}

func (h *handover) matchesPaneOrSession(pane, kind, session string) bool {
	if h == nil {
		return false
	}
	pane = strings.TrimSpace(pane)
	session = strings.TrimSpace(session)
	if session != "" && strings.TrimSpace(h.session) != "" && session == strings.TrimSpace(h.session) {
		if kind == "" || h.kind == "" || canonicalSessionKind(normalizeRouterLiveKind(kind)) == canonicalSessionKind(normalizeRouterLiveKind(h.kind)) {
			return true
		}
	}
	if pane != "" && strings.TrimSpace(h.pane) != "" && pane == strings.TrimSpace(h.pane) {
		if session == "" || strings.TrimSpace(h.session) == "" || session == strings.TrimSpace(h.session) {
			return true
		}
	}
	return false
}

func (sp *Super) handingOver() bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.handoverBusyLocked()
}

func (sp *Super) handoverBusyLocked() bool {
	return sp.handover != nil || sp.handoverStarting
}

func (sp *Super) routerHandoverBlockedLocked() bool {
	return sp.routerDeliveryBlockedLocked() || len(sp.routerPendingAck) > 0 || sp.routerLaunching || sp.routerRetrying
}

func (sp *Super) routerStaleForPaneLocked(a liveAgent) bool {
	return a.Status == "working" && a.Pane != "" && sp.routerStaleWorking && sp.routerWorkingPane == a.Pane
}

func (sp *Super) handoverGuardLocked(a liveAgent, alive bool) error {
	switch {
	case sp.handoverBusyLocked(), sp.dream != nil:
		return ErrHandoverInProgress
	case sp.hubUpdating:
		return ErrHandoverHubUpdating
	case !alive || isRouterDeadStatus(a.Status) || sp.routerHeldLocked():
		return ErrHandoverRouterDown
	case sp.routerHandoverBlockedLocked() || !routerAtIdleBoundary(a.Status, sp.routerStaleForPaneLocked(a)):
		return ErrHandoverRouterBusy
	}
	return nil
}

// Reserve the in-memory handover before its first side effect and release
// the reservation only after the caller has saved the active marker.
func (sp *Super) sendHandoverPrompt(ctx context.Context, a liveAgent, usage ctxUsage) (func(), error) {
	sp.mu.Lock()
	// A delivery can start after the live snapshot. Check its reservation and
	// ACK queue under the same lock that reserves the handover.
	if err := sp.handoverGuardLocked(a, true); err != nil {
		sp.mu.Unlock()
		return nil, err
	}
	stale := sp.routerStaleForPaneLocked(a)
	sp.handoverStarting = true
	sp.mu.Unlock()
	release := func() {
		sp.mu.Lock()
		sp.handoverStarting = false
		sp.notifyPendingUpdateWakeLocked()
		sp.mu.Unlock()
	}
	if !sp.agentReadyForDelivery(ctx, routerName, a, stale) {
		release()
		return nil, ErrHandoverRouterBusy
	}
	if err := sp.writeRouterFiles(); err != nil {
		log.Printf("router files: %v", err)
	}
	sp.verifyInstructionsGuard(true)
	sp.snapshotMemoryHistory(ctx, "handover: pre")
	prompt := sp.handoverPrompt(usage)
	err := sp.s.herdr.Prompt(ctx, firstNonEmpty(a.Pane, routerName), prompt)
	if stale && isAgentBlockedWorkingErr(err) {
		err = sp.s.herdr.PromptPaneDirect(ctx, a.Pane, prompt)
	}
	if err != nil {
		release()
		var he *HerdrError
		if errors.As(err, &he) && (he.Code == "agent_blocked" || he.Code == "agent_not_ready") {
			return nil, ErrHandoverRouterBusy
		}
		return nil, err
	}
	return release, nil
}

// rotateAtLocked is the usage (percent) that triggers a handover; 0 = never.
func (sp *Super) rotateAtLocked() int {
	switch p := sp.st.Settings.RotatePct; {
	case p < 0:
		return 0
	case p == 0:
		return defaultRotatePct
	default:
		return p
	}
}

// rotateMaxTokensLocked returns the effective anti-rot soft token ceiling for
// automatic handover (0 = disabled). Explicit Settings.RotateMaxTokens takes
// precedence (>0 sets a custom ceiling, <0 disables); 0 falls back to
// CALICO_ROTATE_MAX_TOKENS or defaultRotateMaxTokens (272K).
func (sp *Super) rotateMaxTokensLocked() int {
	if sp == nil || sp.st == nil {
		return envRotateMaxTokens()
	}
	return resolveRotateMaxTokens(sp.st.Settings.RotateMaxTokens)
}

// claudeWindow returns the effective context window for native Claude Code
// sessions. Its logs omit the window size: explicit --settings / settings.json
// env (CLAUDE_CODE_MAX_CONTEXT_TOKENS, falling back to CLAUDE_CODE_AUTO_COMPACT_WINDOW)
// takes priority; otherwise 1M for a "[1m]" model and 200k for the rest.
func (s *Server) claudeWindow(args []string) int {
	return s.claudeWindowSpec(args).effectiveWindow()
}

// normalizeRouterLiveKind canonicalizes a live router agent kind reported by
// Herdr or settings into the transcript/history canonical kind.
func normalizeRouterLiveKind(kind string) string {
	switch kind {
	case "antigravity":
		return "agy"
	case "cursor-agent":
		return "cursor"
	case "oh-my-pi":
		return "omp"
	default:
		return kind
	}
}

// isACPBridgeRouterKind reports whether kind runs through Calico's ACP bridge
// transcript pipeline (`calico _bridge <kind>`): either a built-in bridge kind
// (such as Cursor) or a local standalone ACP plugin. Native engines and local
// standalone TUI plugins return false.
func isACPBridgeRouterKind(s *Server, kind string) bool {
	if isBridgeKind(kind) {
		return true
	}
	if kind == "" || kind == "claude" || kind == "codex" || kind == "agy" || kind == "antigravity" {
		return false
	}
	if s != nil {
		if p := s.localStandalonePlugin(kind); p != nil {
			return p.Protocol == "acp"
		}
	}
	return true
}

// routerWindowLocked returns the fallback context window for the configured
// router when its transcript omits an explicit window size. Plugin/override
// declarations, per-model windows, and native Claude settings are resolved
// cleanly without bleeding ~/.claude/settings.json onto unrelated engines.
func (sp *Super) routerWindowLocked() int {
	eff := sp.effectiveRouterSettingsLocked()
	activeKind := sp.routerActiveAgentKindLocked(false, "", eff)
	activeModel := sp.routerActiveModelLocked(false, eff)
	args := sp.routerArgsLocked()
	var configured contextWindowSpec
	if sp.s != nil {
		configured = sp.s.resolveConfiguredRouterWindow(activeKind, activeModel, eff.EngineOverrides, eff.AskPermissions)
	}
	return sp.routerFallbackWindow(activeKind, activeModel, args, configured).effectiveWindow()
}

func (sp *Super) checkHandover(ctx context.Context, live map[string]liveAgent, queued bool) {
	sp.checkHandoverAt(ctx, live, queued, sp.now())
}

func (sp *Super) checkHandoverAt(ctx context.Context, live map[string]liveAgent, queued bool, now time.Time) {
	if sp.maybeExecutePendingEngineSwitch(ctx, live, now) {
		return
	}
	a, alive := live[routerName]
	sp.mu.Lock()
	h := sp.handover
	if sp.handoverStarting {
		sp.mu.Unlock()
		return
	}
	if !alive || sp.dream != nil {
		sp.routerUsage = ctxUsage{}
		sp.mu.Unlock()
		return
	}
	at := sp.rotateAtLocked()
	maxTokens := sp.rotateMaxTokensLocked()
	paused := sp.st.Settings.Paused
	hubUpdating := sp.isHubUpdatingLocked()
	launched, asked := sp.routerLaunchAt, sp.routerAskedAt
	eff := sp.effectiveRouterSettingsLocked()
	pending := sp.routerPendingLocked(a.Kind, eff)
	launching, retrying := sp.routerLaunching, sp.routerRetrying
	pendingAck := len(sp.routerPendingAck) > 0
	nudgeInFlight := sp.routerNudgeInFlight != nil
	typing := now.Before(sp.webTypingUntil)
	retryAfter := sp.pendingHandoverRetryAfter
	engineFailed := sp.routerEngineFailedLocked()
	stale := sp.routerStaleForPaneLocked(a)
	sp.mu.Unlock()

	u, kind, sess := sp.refreshRouterUsage(ctx, a, now)

	idle := routerAtIdleBoundary(a.Status, stale)
	if h != nil {
		// If a newer canonical router has already replaced the handover pane/session
		// (for example across a hub restart right after handover), retire the stale
		// handover marker without restarting the healthy canonical router.
		if !h.matchesPaneOrSession(a.Pane, kind, sess) &&
			((h.pane != "" && a.Pane != "" && a.Pane != h.pane) || (h.session != "" && sess != "" && sess != h.session)) &&
			!sp.isEndedRouterSession(kind, sess) {
			sp.retireSupersededHandover(ctx, h, a, now)
			return
		}
		var persistWorked *handover
		sp.mu.Lock()
		if a.Status == "working" && !h.worked {
			h.worked = true
			cp := *h
			persistWorked = &cp
		}
		worked := h.worked
		sp.mu.Unlock()
		if persistWorked != nil {
			sp.setActiveHandover(persistWorked)
		}
		wait := now.Sub(h.at)
		if (worked && idle && wait > 5*time.Second) || (!worked && idle && wait > 90*time.Second) || wait > 5*time.Minute {
			sp.finishHandover(ctx, h)
		}
		return
	}
	// Automatically and silently apply pending router settings (e.g. model switch)
	// in the first safe idle window without requiring a manual banner click.
	if pending && !paused && !hubUpdating && idle && !queued && asked.IsZero() && !pendingAck && !launching && !retrying && !nudgeInFlight && !typing &&
		(retryAfter.IsZero() || !now.Before(retryAfter)) && sp.s != nil && sp.s.herdr != nil {
		// A broken engine cannot write the handover; restart directly, which
		// re-queues the blocked messages onto the new engine.
		if sess != "" && !engineFailed {
			release, err := sp.sendHandoverPrompt(ctx, a, u)
			if err != nil {
				log.Printf("pending auto-handover prompt: %v", err)
				sp.mu.Lock()
				sp.pendingHandoverRetryAfter = now.Add(30 * time.Second)
				sp.mu.Unlock()
				return
			}
			defer release()
			hNew := &handover{at: now, kind: kind, session: sess, pane: a.Pane, pct: u.Pct()}
			sp.mu.Lock()
			sp.handover = hNew
			sp.routerIdleSince = time.Time{}
			sp.pendingHandoverRetryAfter = time.Time{}
			sp.addMaintEventLocked("Calico 新模型配置已保存，正在无感交接记忆并切换新会话", "")
			sp.mu.Unlock()
			sp.setActiveHandover(hNew)
			return
		}
		sp.mu.Lock()
		sp.pendingHandoverRetryAfter = now.Add(30 * time.Second)
		sp.mu.Unlock()
		if err := sp.RestartRouter(ctx); err != nil {
			log.Printf("pending auto-restart: %v", err)
		} else {
			sp.mu.Lock()
			sp.pendingHandoverRetryAfter = time.Time{}
			sp.mu.Unlock()
		}
		return
	}
	// Only between conversations: the last batch answered, and not right after
	// a (re)start. Background events (worker/timer/system) remain safely queued
	// in SQLite and are delivered once the new router comes up, preventing
	// continuous background traffic from starving automatic handover. Below the
	// hard AutoCompactWindow red line (e.g. the 272K soft cap), queued human
	// messages still take priority; at or above the hard red line, handover
	// preempts even human messages so in-turn auto-compaction cannot drop memory.
	rotate, reason := shouldRotateForSizeWithCap(u, at, maxTokens)
	if !rotate || paused || hubUpdating || !idle || !asked.IsZero() || nudgeInFlight || now.Before(retryAfter) || (!launched.IsZero() && now.Sub(launched) < 5*time.Minute) || sess == "" {
		return
	}
	if queued && !atHardAutoCompactRedLine(u) {
		sp.mu.Lock()
		humanQueued := sp.hasQueuedHumanTriggerLocked()
		sp.mu.Unlock()
		if humanQueued {
			return
		}
	}
	release, err := sp.sendHandoverPrompt(ctx, a, u)
	if err != nil {
		log.Printf("handover prompt: %v", err)
		sp.mu.Lock()
		sp.pendingHandoverRetryAfter = now.Add(30 * time.Second)
		sp.mu.Unlock()
		return
	}
	defer release()
	hNew := &handover{at: now, kind: kind, session: sess, pane: a.Pane, pct: u.Pct()}
	sp.mu.Lock()
	sp.handover = hNew
	sp.routerIdleSince = time.Time{}
	notice := fmt.Sprintf("Calico 的上下文用了 %d%%，正在把要记住的事写进记忆，马上换一个新会话", u.Pct())
	if reason == "tokens" && u.Window <= 0 {
		notice = fmt.Sprintf("Calico 的上下文已达 %dK tokens，正在把要记住的事写进记忆，马上换一个新会话", (u.Used+500)/1000)
	} else if reason == "tokens" && u.Pct() < at {
		notice = fmt.Sprintf("Calico 的上下文已达 %dK tokens（%d%%），正在把要记住的事写进记忆，马上换一个新会话", (u.Used+500)/1000, u.Pct())
	}
	sp.addMaintEventLocked(notice, "")
	sp.mu.Unlock()
	sp.setActiveHandover(hNew)
}

// hasQueuedHumanTriggerLocked reports whether any trigger currently queued for
// the router is a human/priority trigger (chat message or immediate action).
// Caller holds sp.mu.
func (sp *Super) hasQueuedHumanTriggerLocked() bool {
	if sp == nil || sp.st == nil {
		return false
	}
	for _, t := range sp.st.Triggers {
		if t == nil || t.Status != "queued" || !isPriorityTrigger(t) {
			continue
		}
		if len(t.Targets) == 0 {
			return true
		}
		for _, target := range t.Targets {
			if target == routerName {
				return true
			}
		}
	}
	return false
}

// atHardAutoCompactRedLine reports whether context usage has reached or crossed
// the safe handover ceiling below AutoCompactWindow (falling back to Window
// when the engine does not report an explicit AutoCompactWindow, e.g. agy).
// Above this hard red line, automatic handover preempts even queued human
// messages so vendor in-turn auto-compaction cannot silently drop memory.
func atHardAutoCompactRedLine(u ctxUsage) bool {
	if u.Used <= 0 {
		return false
	}
	bound := u.AutoCompactWindow
	if bound <= 0 {
		bound = u.Window
	}
	if bound <= 0 {
		return false
	}
	safe := safeAutoCompactTokens(bound)
	return safe > 0 && u.Used >= safe
}

// refreshRouterUsage samples the live router's context usage from its
// transcript, updates baseline and SSE state, and returns (usage, kind, sess).
func (sp *Super) refreshRouterUsage(ctx context.Context, a liveAgent, now time.Time) (ctxUsage, string, string) {
	if sp == nil || sp.s == nil {
		return ctxUsage{}, "", ""
	}
	kind := normalizeRouterLiveKind(a.Kind)
	win := sp.resolveRouterWindow(ctx, a, now)
	u, sess := sp.routerContextUsageWithSpec(a, win)
	endedSess := sess != "" && sp.isEndedRouterSession(kind, sess)
	sp.mu.Lock()
	sp.observeRouterBaselineLocked(sess, a.Pane, u.Used, endedSess)
	usageChanged := sp.routerUsage != u
	sp.routerUsage = u
	if usageChanged {
		sp.broadcastSSELocked()
	}
	sp.mu.Unlock()
	return u, kind, sess
}

// shouldDeferForHandoverLocked reports whether an idle router has crossed its
// automatic size-rotation threshold so queued deliveries stay in SQLite for
// checkHandoverAt on the same tick. When deferHuman is true, usage has reached
// the hard AutoCompactWindow red line so even human messages defer to handover.
// Caller holds sp.mu.
func (sp *Super) shouldDeferForHandoverLocked(now time.Time) (deferBg, deferHuman bool) {
	if sp == nil || sp.st == nil {
		return false, false
	}
	// A turn that ended within the settle debounce still counts as asked: past
	// the red line, wait for it to settle rather than start another turn.
	settling := now.Sub(sp.routerAskedAt) < routerSettleDebounce && atHardAutoCompactRedLine(sp.routerUsage)
	if sp.st.Settings.Paused || sp.isHubUpdatingLocked() || sp.handoverBusyLocked() || sp.dream != nil ||
		(!sp.routerAskedAt.IsZero() && !settling) || len(sp.routerPendingAck) > 0 || sp.routerLaunching || sp.routerRetrying ||
		sp.routerNudgeInFlight != nil {
		return false, false
	}
	if !sp.routerLaunchAt.IsZero() && now.Sub(sp.routerLaunchAt) < 5*time.Minute {
		return false, false
	}
	ok, _ := shouldRotateForSizeWithCap(sp.routerUsage, sp.rotateAtLocked(), sp.rotateMaxTokensLocked())
	if !ok {
		return false, false
	}
	// A handover that just failed to start must not hold the human's messages.
	return true, atHardAutoCompactRedLine(sp.routerUsage) && !now.Before(sp.pendingHandoverRetryAfter)
}

// shouldDeferBackgroundForHandover reports whether an idle router has already
// crossed its automatic size-rotation threshold so non-human background events
// stay queued for checkHandoverAt on the same tick instead of starting another
// turn and starving handover under sustained traffic.
func (sp *Super) shouldDeferBackgroundForHandover(now time.Time) bool {
	if sp == nil || sp.st == nil {
		return false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	deferBg, _ := sp.shouldDeferForHandoverLocked(now)
	return deferBg
}

// shouldDeferDeliveryForHandover reports whether an idle router should defer
// the current queued batch for checkHandoverAt on the same tick. Background-only
// batches defer whenever automatic rotation is due; batches containing human
// messages defer only when usage has reached the hard AutoCompactWindow red line.
func (sp *Super) shouldDeferDeliveryForHandover(hasHuman bool, now time.Time) bool {
	if sp == nil || sp.st == nil {
		return false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	deferBg, deferHuman := sp.shouldDeferForHandoverLocked(now)
	if !deferBg {
		return false
	}
	return !hasHuman || deferHuman
}

func (sp *Super) queuedTriggerEntryIDsLocked() map[string]bool {
	if sp == nil || sp.st == nil {
		return nil
	}
	var out map[string]bool
	for _, t := range sp.st.Triggers {
		if t == nil || t.Entry == "" {
			continue
		}
		if t.Status == "queued" || sp.routerDelivering[t.ID] {
			if out == nil {
				out = map[string]bool{}
			}
			out[t.Entry] = true
		}
	}
	return out
}

func (sp *Super) queuedRouterTriggerIDsLocked() map[string]bool {
	if sp == nil || sp.st == nil {
		return nil
	}
	var out map[string]bool
	for _, t := range sp.st.Triggers {
		if t == nil || t.ID == "" {
			continue
		}
		if t.Status == "queued" || sp.routerDelivering[t.ID] {
			if out == nil {
				out = map[string]bool{}
			}
			out[t.ID] = true
		}
	}
	return out
}

// hasRecentHumanInteractionLocked reports whether a prior human message
// (excluding entries belonging to triggers currently queued/delivering to wake
// the router) occurred within window of now. Caller holds sp.mu.
func (sp *Super) hasRecentHumanInteractionLocked(now time.Time, window time.Duration) bool {
	if sp == nil || sp.st == nil || window <= 0 {
		return false
	}
	if now.IsZero() {
		now = sp.now()
	}
	cutoff := now.Add(-window)
	exclude := sp.queuedTriggerEntryIDsLocked()
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e == nil {
			continue
		}
		if !e.At.IsZero() && e.At.Before(cutoff) {
			return false
		}
		if e.Role != "user" {
			continue
		}
		if e.ID != "" && exclude[e.ID] {
			continue
		}
		if !e.At.IsZero() {
			return true
		}
	}
	if sp.db != nil && len(sp.st.Entries) >= 600 {
		if oldest := sp.st.Entries[0]; oldest != nil && !oldest.At.IsZero() && !oldest.At.Before(cutoff) {
			rows, err := sp.db.Query(`SELECT data FROM entries WHERE at >= ? ORDER BY n DESC LIMIT 100`, cutoff.Unix())
			if err == nil {
				defer rows.Close()
				for rows.Next() {
					var raw string
					if rows.Scan(&raw) != nil {
						continue
					}
					var e Entry
					if json.Unmarshal([]byte(raw), &e) != nil || e.Role != "user" || e.At.IsZero() || e.At.Before(cutoff) {
						continue
					}
					if e.ID != "" && exclude[e.ID] {
						continue
					}
					return true
				}
			}
		}
	}
	return false
}

// hasUnresolvedPendingApprovalLocked reports whether there is an open approval
// token (pending or activated-not-yet-used), a queued trigger carrying an
// approval token, or an unanswered --opt decision card awaiting confirmation.
// Caller holds sp.mu.
func (sp *Super) hasUnresolvedPendingApprovalLocked(now time.Time) bool {
	if sp == nil || sp.st == nil {
		return false
	}
	if now.IsZero() {
		now = sp.now()
	}
	sp.ensureApprovalTokensLoadedLocked()
	for _, rec := range sp.approvalTokens {
		if rec == nil {
			continue
		}
		if rec.Status != approvalStatusPending && rec.Status != approvalStatusActive && rec.Status != approvalStatusInFlight {
			continue
		}
		if !rec.ExpiresAt.IsZero() && !rec.ExpiresAt.After(now) {
			continue
		}
		return true
	}
	for _, t := range sp.st.Triggers {
		if t != nil && t.Status == "queued" && strings.TrimSpace(t.ApprovalToken) != "" {
			return true
		}
	}
	for _, p := range sp.pendingLocked(now) {
		if len(p.Options) > 0 {
			return true
		}
	}
	return false
}

// maybeRotateIdleColdRouter checks whether an idle router about to be woken
// has crossed a genuine cross-period long absence (>= 3h idle, see
// idleColdCachePolicyForSession) while holding a heavy context (>= 80% of the
// model's active handover threshold) outside the active-conversation protection
// window (no recent human turn within 30m and no unresolved pending approval /
// open --opt card). Short and medium idle pauses (5m / 10m / 30m / 1h prompt-
// cache expiries) never trigger silent rotation. When true, it performs a
// lightweight session rotation (refreshing memory/messages.md, archiving the
// previous session as unflushed, recording a one-shot startup pointer +
// deterministic <=8KB bidirectional conversation snapshot, and restarting fresh
// without sending an expensive cold-cache flush prompt to the old session) and
// returns true so queued triggers wait for the fresh router session.
func (sp *Super) maybeRotateIdleColdRouter(ctx context.Context, live map[string]liveAgent, routerStale bool, now time.Time) bool {
	a, alive := live[routerName]
	if !alive || a.Kind == "" || a.LaunchPending {
		return false
	}
	idle := a.Status == "idle" || a.Status == "done" || routerStale
	if !idle {
		return false
	}
	kind := normalizeRouterLiveKind(a.Kind)
	sp.mu.Lock()
	routerKind := sp.st.Settings.RouterKind
	at := sp.rotateAtLocked()
	maxTokens := sp.rotateMaxTokensLocked()
	if at <= 0 || sp.st.Settings.Paused || sp.isHubUpdatingLocked() || sp.handover != nil || sp.dream != nil ||
		sp.routerLaunching || sp.routerRetrying || !sp.routerAskedAt.IsZero() || len(sp.routerPendingAck) > 0 || sp.routerNudgeInFlight != nil {
		sp.mu.Unlock()
		return false
	}
	if sp.hasRecentHumanInteractionLocked(now, routerIdleActiveHumanProtectWindow) || sp.hasUnresolvedPendingApprovalLocked(now) {
		sp.mu.Unlock()
		return false
	}
	idleSince := sp.routerIdleSince
	launched := sp.routerLaunchAt
	if idleSince.IsZero() {
		sp.mu.Unlock()
		return false
	}
	idleDur := now.Sub(idleSince)
	sp.mu.Unlock()

	declaredTTL := time.Duration(0)
	if sp.s != nil {
		declaredTTL = sp.s.routerDeclaredCacheTTL(firstNonEmpty(routerKind, a.Kind))
	}
	minTTL := idleColdCacheMinTTLForKind(kind)
	if declaredTTL > 0 {
		minTTL = clampIdleRotateTTL(declaredTTL)
	}
	if idleDur < minTTL || (!launched.IsZero() && now.Sub(launched) < minTTL) {
		return false
	}

	win := sp.resolveRouterWindow(ctx, a, now)
	u, sess, trPath := sp.routerContextUsageWithPathSpec(a, win)
	var claudeCfg claudeSettings
	if declaredTTL <= 0 && kind == "claude" && u.CacheTTL <= 0 && sp.s != nil {
		claudeCfg = sp.s.readClaudeSettings()
	}
	endedSess := sess != "" && sp.isEndedRouterSession(kind, sess)
	policy := idleColdCachePolicyForSessionWithCap(kind, u, at, maxTokens, claudeCfg, declaredTTL)
	sp.mu.Lock()
	sp.observeRouterBaselineLocked(sess, a.Pane, u.Used, endedSess)
	baseline := sp.routerBaselineTokens
	effectiveMin := effectiveIdleColdCacheMinTokens(policy.minTokens, baseline)
	sp.routerUsage = u
	if (!launched.IsZero() && now.Sub(launched) < policy.ttl) ||
		!shouldRotateIdleColdCacheWithCap(kind, u, at, maxTokens, idleDur, claudeCfg, declaredTTL, baseline) ||
		sp.hasRecentHumanInteractionLocked(now, routerIdleActiveHumanProtectWindow) ||
		sp.hasUnresolvedPendingApprovalLocked(now) ||
		sp.st.Settings.Paused || sp.isHubUpdatingLocked() || sp.handover != nil || sp.dream != nil || sp.routerLaunching {
		sp.mu.Unlock()
		return false
	}
	sp.mu.Unlock()

	prevPtr := sp.rotateRouterUnflushed(&routerUnflushedPrev{Kind: kind, Session: sess, Transcript: trPath, Reason: "idle_cold_cache"},
		sess != "", "Calico · 长时间空闲轻量轮换（"+now.Format("01-02 15:04")+"）", now)
	ref := prevPtr.HistoryRef
	if err := sp.restartRouter(ctx, true, false); err != nil {
		if prevPtr != nil {
			sp.mu.Lock()
			if sp.routerPrevUnflushed == prevPtr {
				sp.routerPrevUnflushed = nil
			}
			sp.mu.Unlock()
		}
		log.Printf("idle long-absence rotate restart: %v", err)
		return false
	}
	sp.mu.Lock()
	sp.routerUsage = ctxUsage{}
	sp.routerIdleSince = time.Time{}
	sp.changedLocked()
	sp.mu.Unlock()
	log.Printf("router long-idle rotate: kind=%s idle=%s ttl=%s declared=%s cache_ttl=%s used=%d baseline=%d floor=%d min=%d (%d%%) session=%s ref=%s", kind, idleDur.Round(time.Second), policy.ttl, declaredTTL, u.CacheTTL, u.Used, baseline, policy.minTokens, effectiveMin, u.Pct(), sess, ref)
	return true
}

// rotateRouterUnflushed is the lightweight rotation shared by the long-idle
// rotation and an unrecoverable lost session: refresh messages.md and the
// task index, archive prev's session (when archive) as unflushed so the dream
// reviews it first, and leave the next fresh session a one-shot pointer to it.
func (sp *Super) rotateRouterUnflushed(prev *routerUnflushedPrev, archive bool, title string, now time.Time) *routerUnflushedPrev {
	sp.writeMessages()
	sp.refreshTasksIndex()
	if archive && prev.Session != "" && sp.s != nil {
		e := &Ended{
			Kind:      prev.Kind,
			Cwd:       sp.routerDir(),
			Name:      routerName,
			Session:   prev.Session,
			Reason:    prev.Reason,
			Unflushed: true,
			Ended:     now,
			Title:     title,
		}
		sp.s.remember(e)
		prev.HistoryRef = "h:" + e.ID
	}
	sp.mu.Lock()
	sp.routerPrevUnflushed = prev
	sp.mu.Unlock()
	return prev
}

// routerContextUsage reads the router transcript usage and backfills the
// session id for kinds whose live agent does not report one.
func (sp *Super) routerContextUsage(a liveAgent, window int) (u ctxUsage, sess string) {
	u, sess, _ = sp.routerContextUsageWithPathSpec(a, contextWindowSpec{ContextWindow: window})
	return u, sess
}

func (sp *Super) routerContextUsageWithSpec(a liveAgent, win contextWindowSpec) (u ctxUsage, sess string) {
	u, sess, _ = sp.routerContextUsageWithPathSpec(a, win)
	return u, sess
}

// routerContextUsageWithPath reads the router transcript usage, backfills the
// session id when omitted, and returns the resolved transcript file path.
func (sp *Super) routerContextUsageWithPath(a liveAgent, window int) (u ctxUsage, sess, trPath string) {
	return sp.routerContextUsageWithPathSpec(a, contextWindowSpec{ContextWindow: window})
}

func (sp *Super) routerContextUsageWithPathSpec(a liveAgent, win contextWindowSpec) (u ctxUsage, sess, trPath string) {
	u, sess, trPath, _ = sp.routerContextUsageWithMetaSpec(a, win)
	return u, sess, trPath
}

func (sp *Super) routerContextUsageWithMetaSpec(a liveAgent, win contextWindowSpec) (u ctxUsage, sess, trPath, trFormat string) {
	kind := normalizeRouterLiveKind(a.Kind)
	sess = a.Session
	bridgeOrACP := isACPBridgeRouterKind(sp.s, kind)
	if sess != "" || kind == "agy" || kind == "codex" || bridgeOrACP {
		if path, format := sp.s.findTranscript(kind, "id", sess, a.Pane, sp.routerDir()); path != "" {
			trPath = path
			trFormat = format
			u = contextUsage(path, format, win.effectiveWindow())
			ac := win.effectiveAutoCompact()
			if ac <= 0 && validContextWindowTokens(win.AutoCompactWindow) && (u.Window <= 0 || win.AutoCompactWindow <= u.Window) {
				ac = win.AutoCompactWindow
			}
			if ac > 0 && (u.Window <= 0 || ac <= u.Window) {
				u.AutoCompactWindow = ac
			}
			if sess == "" {
				switch kind {
				case "codex":
					sess = codexSessionID(path)
				case "agy":
					sess = filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
				default:
					if bridgeOrACP || isACPUsageFormat(format) {
						sess = strings.TrimSuffix(filepath.Base(path), ".jsonl")
					}
				}
			}
		}
	}
	return u, sess, trPath, trFormat
}

// handoverPrompt is the memory-flush instruction delivered to the router.
func (sp *Super) handoverPrompt(u ctxUsage) string {
	maxTokens := envRotateMaxTokens()
	if sp != nil {
		sp.mu.Lock()
		maxTokens = sp.rotateMaxTokensLocked()
		sp.mu.Unlock()
	}
	sizeDesc := fmt.Sprintf("%d%% full", u.Pct())
	if u.Window <= 0 && u.Used > 0 {
		sizeDesc = fmt.Sprintf("about %dK tokens", (u.Used+500)/1000)
	} else if u.Used > 0 && ((maxTokens > 0 && u.Used >= maxTokens) || (u.AutoCompactWindow > 0 && u.Used >= safeAutoCompactTokens(u.AutoCompactWindow))) {
		sizeDesc = fmt.Sprintf("%d%% full (about %dK tokens)", u.Pct(), (u.Used+500)/1000)
	}
	memRef := "memory/"
	if mdir := sp.resolvedMemDir(); mdir != "" {
		memRef = filepath.ToSlash(mdir) + "/"
	}
	return fmt.Sprintf(`[calico] Handover. Context is %s; restarting fresh once you finish. Persist unsaved standing rules/prefs (`+"`instructions.md`"+`), decisions, facts, and task states into %s (follow ROUTER.md rules, incl. conservative tasks/done/ archival — when in doubt, keep open).%s%s
Files only: update memory and stop; do not reply to the human or touch workers.`, sizeDesc, memRef, func() string {
		if sp.legacyMemory() {
			return "\n" + migrateNote
		}
		return ""
	}(), func() string {
		if fat := sp.handoverFatTasksNote(); fat != "" {
			return "\n" + fat
		}
		return ""
	}())
}

// isRouterDeadStatus reports whether a live agent status already indicates a
// dead/errored process that cannot process a memory-flush handover prompt.
func isRouterDeadStatus(status string) bool {
	switch status {
	case "gone", "stopped", "error", "failed":
		return true
	default:
		return false
	}
}

func routerAtIdleBoundary(status string, stale bool) bool {
	return status == "idle" || status == "done" || (status == "working" && stale)
}

// RequestHandover starts a memory handover at the human's explicit request,
// bypassing the automatic rotate threshold and the launch/queue timing guards.
// The router must be at an idle boundary with no outstanding deliveries.
// It returns the measured context percentage.
func (sp *Super) RequestHandover(ctx context.Context) (int, error) {
	live, _, _ := sp.routerTickSnapshot(ctx)
	a, alive := live[routerName]
	sp.mu.Lock()
	err := sp.handoverGuardLocked(a, alive)
	sp.mu.Unlock()
	if err != nil {
		return 0, err
	}
	win := sp.resolveRouterWindow(ctx, a, sp.now())
	u, sess := sp.routerContextUsageWithSpec(a, win)
	kind := normalizeRouterLiveKind(a.Kind)
	release, err := sp.sendHandoverPrompt(ctx, a, u)
	if err != nil {
		log.Printf("manual handover prompt: %v", err)
		return 0, fmt.Errorf("deliver handover prompt: %w", err)
	}
	defer release()
	hNew := &handover{at: sp.now(), kind: kind, session: sess, pane: a.Pane, pct: u.Pct()}
	sp.mu.Lock()
	sp.handover = hNew
	// The old router was verified idle and has accepted handover: mark its
	// already-delivered turn triggers handled and clear active turn state so
	// finishHandover -> RestartRouter never re-queues or re-delivers them.
	if len(sp.routerTurnTriggers) > 0 {
		sp.markRouterTriggersHandledLocked(sp.routerTurnTriggers, sp.now())
	}
	sp.clearRouterActiveTurnLocked()
	sp.clearActiveTurnCheckpointLocked()
	sp.addMaintEventLocked(fmt.Sprintf("Calico 的上下文用了 %d%%，正在把要记住的事写进记忆，马上换一个新会话", u.Pct()), "")
	sp.mu.Unlock()
	sp.setActiveHandover(hNew)
	sp.flush()
	return u.Pct(), nil
}

// retireSupersededHandover archives an obsolete handover marker when a newer
// canonical router is already running (e.g. after a hub restart mid-handover),
// closes only the old handover pane if it still lingers, and leaves the newer
// canonical router untouched.
func (sp *Super) retireSupersededHandover(ctx context.Context, h *handover, canonical liveAgent, now time.Time) {
	if sp == nil || h == nil {
		return
	}
	if h.session != "" && sp.s != nil && !sp.isEndedRouterSession(h.kind, h.session) {
		endedAt := now
		if endedAt.IsZero() {
			endedAt = time.Now()
		}
		hAt := h.at
		if hAt.IsZero() {
			hAt = endedAt
		}
		sp.s.remember(&Ended{
			Kind:    h.kind,
			Cwd:     sp.routerDir(),
			Name:    routerName,
			Session: h.session,
			Ended:   endedAt,
			Title:   "Calico · 交接前的会话（" + hAt.Format("01-02 15:04") + "）",
		})
	}
	if h.pane != "" && h.pane != canonical.Pane {
		sp.closeRouterPaneOnly(ctx, h.pane, canonical.Pane)
	}
	if canonical.Pane != "" && sp.s != nil && sp.s.herdr != nil {
		sp.s.herdr.Remember(canonical.Pane, routerName)
	}
	sp.mu.Lock()
	if sp.handover == h || (sp.handover != nil && sp.handover.matchesPaneOrSession(h.pane, h.kind, h.session)) {
		sp.handover = nil
	}
	sp.setRouterKVLocked(activeHandoverKVKey, "")
	sp.routerUsage = ctxUsage{}
	sp.routerPrevUnflushed = nil
	sp.resetRouterBaselineLocked(false)
	if canonical.Pane != "" {
		sp.observeCanonicalRouterLocked(canonical, now)
	}
	sp.notifyPendingUpdateWakeLocked()
	sp.mu.Unlock()
	sp.flush()
	log.Printf("handover: retired superseded handover pane=%s session=%s in favor of canonical pane=%s session=%s", h.pane, h.session, canonical.Pane, canonical.Session)
}

func (sp *Super) finishHandover(ctx context.Context, h *handover) {
	sp.refreshTasksIndex()
	sp.snapshotMemoryHistory(ctx, "handover: post")
	audit := sp.auditMemoryBudget()
	log.Printf("handover memory audit: %s", audit.dreamStatsLine())

	var histRef string
	if h != nil && h.session != "" && sp.s != nil {
		e := &Ended{
			Kind: h.kind, Cwd: sp.routerDir(), Name: routerName, Session: h.session, Ended: time.Now(),
			Title: "Calico · 交接前的会话（" + h.at.Format("01-02 15:04") + "）",
		}
		sp.s.remember(e)
		if e.ID != "" {
			histRef = "h:" + e.ID
		}
	}
	if h != nil && h.pane != "" {
		sp.closeRouterPaneOnly(ctx, h.pane, "")
	}
	msg := "Calico 换了一个新会话，记忆已交接，点此翻看之前的对话"
	if audit.HasViolations() {
		if warn := audit.handoverWarningZH(); warn != "" {
			msg += "（" + warn + "）"
		}
	}
	sp.mu.Lock()
	if sp.hasReadyPendingUpdateLocked() {
		sp.resetRouterForRestartLocked(false)
	} else {
		sp.mu.Unlock()
		if err := sp.RestartRouter(ctx); err != nil {
			log.Printf("handover restart: %v", err)
		}
		sp.mu.Lock()
	}
	sp.setRouterKVLocked(activeHandoverKVKey, "")
	sp.handover = nil
	sp.routerUsage = ctxUsage{}
	sp.routerPrevUnflushed = nil
	sp.resetRouterBaselineLocked(true)
	sp.addMaintEventLocked(msg, histRef)
	sp.notifyPendingUpdateWakeLocked()
	sp.mu.Unlock()
	sp.flush()
}

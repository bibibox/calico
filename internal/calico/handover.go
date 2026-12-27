package calico

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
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

	// Opportunistic soft-watermark idle pre-rotation thresholds (two-tier):
	//   - Tier 1 (>= 78% of capTokens): waits >= max(5m, activeCacheTTL) so a
	//     warm 5m or 1h prompt cache is never discarded while substantial
	//     headroom (15-22%) remains.
	//   - Tier 2 (>= 85% of capTokens): hard rotation is imminent (<= 15% left),
	//     so a genuine 2m (120s) quiet gap (no running turn, no queued triggers,
	//     no typing, no human message in the last 2m) pre-rotates silently while
	//     the 5m prompt cache is still warm, avoiding daytime 97%+ blocking hard
	//     cuts without interrupting active back-and-forth conversation.
	// Both tiers stay bounded below dormancy (<30m above expiry) so waking
	// hosts never burn cold prefills, and share a 15m minimum cooldown.
	routerSoftRotatePct            = 78
	routerSoftIdlePreRotateDur     = 5 * time.Minute
	routerSoftHighRotatePct        = 85
	routerSoftHighIdlePreRotateDur = 2 * time.Minute
	routerSoftIdlePreRotateMaxDur  = 30 * time.Minute
	routerSoftPreRotateCooldown    = 15 * time.Minute

	handoverPromptHeader = "[calico] Handover."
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

// effectiveSoftRouterRotateTokensWithCap returns the 78% soft watermark below
// effectiveRouterRotateTokensWithCap used for opportunistic idle pre-rotation
// and the subtle meter hint, or 0 when automatic rotation is disabled.
func effectiveSoftRouterRotateTokensWithCap(u ctxUsage, rotatePct, maxTokens int) int {
	capTokens := effectiveRouterRotateTokensWithCap(u, rotatePct, maxTokens)
	if capTokens <= 0 {
		return 0
	}
	return int((int64(capTokens)*routerSoftRotatePct + 99) / 100)
}

func shouldSoftPreRotateForSizeWithCap(u ctxUsage, rotatePct, maxTokens int) bool {
	softCap := effectiveSoftRouterRotateTokensWithCap(u, rotatePct, maxTokens)
	return softCap > 0 && u.Used > 0 && u.Used >= softCap
}

// effectiveSoftHighRouterRotateTokensWithCap returns the 85% high-watermark
// imminent-cut threshold below effectiveRouterRotateTokensWithCap, or 0 when
// automatic rotation is disabled.
func effectiveSoftHighRouterRotateTokensWithCap(u ctxUsage, rotatePct, maxTokens int) int {
	capTokens := effectiveRouterRotateTokensWithCap(u, rotatePct, maxTokens)
	if capTokens <= 0 {
		return 0
	}
	return int((int64(capTokens)*routerSoftHighRotatePct + 99) / 100)
}

// softPreRotateIdleWindowWithCap resolves the (minIdle, maxIdle) quiet window
// for opportunistic soft-watermark idle pre-rotation:
//   - < 78% of capTokens: disabled (ok=false).
//   - 78%..84.99% (Tier 1): minIdle = max(5m, activeCacheTTL), maxIdle = max(30m, minIdle+25m).
//   - >= 85% (Tier 2, imminent hard cut): minIdle = 2m, maxIdle = 30m so daytime
//     quiet seams pre-rotate while the 5m prompt cache is still warm.
func softPreRotateIdleWindowWithCap(u ctxUsage, rotatePct, maxTokens int, activeCacheTTL time.Duration) (minIdle, maxIdle time.Duration, ok bool) {
	if !shouldSoftPreRotateForSizeWithCap(u, rotatePct, maxTokens) {
		return 0, 0, false
	}
	highCap := effectiveSoftHighRouterRotateTokensWithCap(u, rotatePct, maxTokens)
	if highCap > 0 && u.Used >= highCap {
		return routerSoftHighIdlePreRotateDur, routerSoftIdlePreRotateMaxDur, true
	}
	minIdle = routerSoftIdlePreRotateDur
	if activeCacheTTL > minIdle {
		minIdle = activeCacheTTL
	}
	maxIdle = routerSoftIdlePreRotateMaxDur
	if minMax := minIdle + 25*time.Minute; minMax > maxIdle {
		maxIdle = minMax
	}
	return minIdle, maxIdle, true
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
	At             time.Time `json:"at"`
	Kind           string    `json:"kind,omitempty"`
	Session        string    `json:"session,omitempty"`
	Pane           string    `json:"pane,omitempty"`
	Pct            int       `json:"pct,omitempty"`
	Worked         bool      `json:"worked,omitempty"`
	PreUserCnt     int       `json:"pre_user_cnt,omitempty"`
	PreHandoffHash string    `json:"pre_handoff_hash,omitempty"`
	Silent         bool      `json:"silent,omitempty"`
}

func (m activeHandoverMarker) toHandover() *handover {
	return &handover{
		at:             m.At,
		kind:           m.Kind,
		session:        m.Session,
		pane:           m.Pane,
		pct:            m.Pct,
		worked:         m.Worked,
		preUserCnt:     m.PreUserCnt,
		preHandoffHash: strings.TrimSpace(m.PreHandoffHash),
		silent:         m.Silent,
	}
}

type handover struct {
	at             time.Time
	kind           string
	session        string
	pane           string
	pct            int
	worked         bool // the router picked up the flush prompt
	preUserCnt     int  // transcript user message count captured before sending handover prompt
	preHandoffHash string
	silent         bool // true for silent soft-watermark idle pre-rotation
}

func (sp *Super) setActiveHandover(h *handover) {
	if sp == nil || sp.db == nil || h == nil {
		return
	}
	m := activeHandoverMarker{
		At:             h.at,
		Kind:           h.kind,
		Session:        strings.TrimSpace(h.session),
		Pane:           strings.TrimSpace(h.pane),
		Pct:            h.pct,
		Worked:         h.worked,
		PreUserCnt:     h.preUserCnt,
		PreHandoffHash: strings.TrimSpace(h.preHandoffHash),
		Silent:         h.silent,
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

// loadActiveHandover is the persisted marker, held in memory with the other
// Router records (loadState): every tick asks. Call it without sp.mu.
func (sp *Super) loadActiveHandover() (activeHandoverMarker, bool) {
	if sp == nil || sp.db == nil {
		return activeHandoverMarker{}, false
	}
	sp.mu.Lock()
	raw := ""
	if sp.st != nil {
		raw = sp.st.routerKV[activeHandoverKVKey]
	}
	sp.mu.Unlock()
	if strings.TrimSpace(raw) == "" {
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

func handoffFileHashHex(path string) string {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	hasher := sha256.New()
	// Include exact file size plus a bounded stream (<= 1 MiB) so oversized
	// files (>64 KiB) never collapse to "" and bypass stale-file detection.
	fmt.Fprintf(hasher, "%d:", fi.Size())
	if _, err := io.Copy(hasher, io.LimitReader(f, 1<<20)); err != nil {
		return ""
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

type handoverTranscriptState struct {
	hasLog          bool // local structured transcript was loaded
	explicitTurnEnd bool // transcript format emits explicit turn-end events
	pickedUp        bool // handover prompt has entered the transcript
	cleanDone       bool // genuine terminal turn-end event observed with zero running tools and clean tail
	ended           bool // the log ends on a turn's end, though not cleanly on this one's (a background task's notice came in)
	hasRunningTool  bool // at least one foreground tool call in this handover turn is still running
	hasTerminalErr  bool // latest substantive message in this turn is a terminal API/assistant error
}

func transcriptFormatHasExplicitTurnEnd(format string) bool {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "claude", "codex", "agy", "cursor-transcript":
		return true
	default:
		return false
	}
}

func findHandoverTurnInMsgs(msgs []*Message, userCount int, h *handover) (int, bool) {
	if h == nil || len(msgs) == 0 {
		return -1, false
	}
	lastUserIdx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i] != nil && msgs[i].Kind == "user" {
			lastUserIdx = i
			break
		}
	}
	if lastUserIdx < 0 {
		return -1, false
	}
	if h.preUserCnt > 0 {
		if userCount <= h.preUserCnt {
			return -1, false
		}
		return lastUserIdx, true
	}
	u := msgs[lastUserIdx]
	hasTag := strings.Contains(u.Text, handoverPromptHeader)
	startedInWin := u.StartedAt > 0 && !h.at.IsZero() && u.StartedAt >= h.at.Add(-5*time.Second).UnixMilli()
	tagInWin := hasTag && (u.StartedAt == 0 || h.at.IsZero() || u.StartedAt >= h.at.Add(-5*time.Second).UnixMilli())
	if !tagInWin && !startedInWin {
		return -1, false
	}
	return lastUserIdx, true
}

// inspectHandoverLocalTranscript checks the router's local structured JSONL
// transcript to detect:
//   - pickedUp: whether the handover prompt has entered the transcript (avoids
//     the 90s blind wait when a fast flush finishes between 1.5s status polls),
//   - cleanDone: whether the transcript proves a genuine terminal turn-end
//     event (end_turn / result / task_complete / turn_ended / final Agy reply)
//     for THIS handover turn with ZERO running tools and ZERO tail errors,
//   - hasRunningTool / explicitTurnEnd: prevents premature kills during
//     tool_use or long-tool idle gaps (>5s) while memory/ writes are in flight.
func (sp *Super) inspectHandoverLocalTranscript(h *handover, kind, sess, pane string) handoverTranscriptState {
	if sp == nil || sp.s == nil || h == nil || !isHubLocalPane(pane) {
		return handoverTranscriptState{}
	}
	rk := firstNonEmpty(kind, h.kind)
	rs := firstNonEmpty(strings.TrimSpace(sess), strings.TrimSpace(h.session))
	snap := sp.loadRouterTranscriptSnapshot(sp.s, rk, rs, pane, sp.routerDir())
	if !snap.ok || len(snap.msgs) == 0 {
		return handoverTranscriptState{}
	}
	msgs, userCount, trFormat, turnEndClean := snap.msgs, snap.userCount, snap.format, snap.turnEndClean
	explicitTurnEnd := transcriptFormatHasExplicitTurnEnd(trFormat) ||
		(isACPFormat(strings.ToLower(strings.TrimSpace(trFormat))) && snap.sawExplicitTurnEnd)
	st := handoverTranscriptState{
		hasLog:          true,
		explicitTurnEnd: explicitTurnEnd,
		ended:           snap.turnEnded,
	}
	lastUserIdx, pickedUp := findHandoverTurnInMsgs(msgs, userCount, h)
	if !pickedUp {
		return st
	}
	st.pickedUp = true
	// Scan foreground messages in this handover turn for running tools or
	// terminal assistant/API errors.
	var lastSubstantive *Message
	for i := lastUserIdx + 1; i < len(msgs); i++ {
		m := msgs[i]
		if m == nil || m.background {
			continue
		}
		if runningForegroundTool(m) {
			st.hasRunningTool = true
		}
		if m.Kind != "thought" {
			lastSubstantive = m
		}
	}
	if lastSubstantive != nil && lastSubstantive.Kind == "assistant" {
		if lastSubstantive.Error || routerTranscriptAssistantLooksError(strings.TrimSpace(lastSubstantive.Text)) {
			st.hasTerminalErr = true
		}
	}
	if !turnEndClean || st.hasRunningTool || st.hasTerminalErr {
		return st
	}
	if lastSubstantive != nil {
		if lastSubstantive.Kind == "tool" && (lastSubstantive.Error || strings.EqualFold(strings.TrimSpace(lastSubstantive.Status), "error")) {
			return st
		}
		if lastSubstantive.Kind == "assistant" {
			if lastSubstantive.Phase == "interim" {
				return st
			}
			if s := strings.ToLower(strings.TrimSpace(lastSubstantive.Status)); s != "" && s != "done" {
				return st
			}
		}
	}
	st.cleanDone = true
	return st
}

// extractHandoverReplyFromTranscript extracts the final non-interim, non-error
// assistant plain-text response from the local structured transcript of the
// handover turn. Returns "" if no local transcript exists, the handover prompt
// was never picked up, a tool is still running, the turn ended in an error, or
// the reply contains only an empty/ack boilerplate.
func (sp *Super) extractHandoverReplyFromTranscript(h *handover) string {
	if sp == nil || sp.s == nil || h == nil {
		return ""
	}
	pane := strings.TrimSpace(h.pane)
	sess := strings.TrimSpace(h.session)
	if pane != "" && !isHubLocalPane(pane) {
		return ""
	}
	if pane == "" && sess == "" {
		return ""
	}
	snap := sp.loadRouterTranscriptSnapshot(sp.s, h.kind, sess, pane, sp.routerDir())
	if !snap.ok || len(snap.msgs) == 0 {
		return ""
	}
	lastUserIdx, pickedUp := findHandoverTurnInMsgs(snap.msgs, snap.userCount, h)
	if !pickedUp {
		return ""
	}
	explicitTurnEnd := transcriptFormatHasExplicitTurnEnd(snap.format) ||
		(isACPFormat(strings.ToLower(strings.TrimSpace(snap.format))) && snap.sawExplicitTurnEnd)
	if explicitTurnEnd && !snap.turnEnded {
		return ""
	}
	// What follows a background task's notice in this turn reads as that
	// task's: taken only for want of anything else, and only as a handoff.
	turn := snap.msgs[lastUserIdx+1:]
	if !explicitTurnEnd || snap.turnEndClean {
		if body := handoverReplyIn(turn, false); body != "" {
			return body
		}
	}
	if !slices.ContainsFunc(turn, func(m *Message) bool { return m != nil && m.background }) {
		return ""
	}
	return handoverReplyIn(turn, true)
}

// handoverReplyIn is the handoff in a handover turn's messages, or "" when its
// last word is no finished answer.
func handoverReplyIn(msgs []*Message, background bool) string {
	afterToolIdx := -1
	var lastSubstantive *Message
	for i, m := range msgs {
		if m == nil || m.background && !background {
			continue
		}
		if m.Kind == "tool" || m.Kind == "ask" {
			if runningForegroundTool(m) {
				return ""
			}
			afterToolIdx = i
		}
		if m.Kind != "thought" {
			lastSubstantive = m
		}
	}
	if lastSubstantive == nil || lastSubstantive.Kind != "assistant" {
		return ""
	}
	if lastSubstantive.Error || lastSubstantive.Phase == "interim" || routerTranscriptAssistantLooksError(strings.TrimSpace(lastSubstantive.Text)) {
		return ""
	}
	if st := strings.ToLower(strings.TrimSpace(lastSubstantive.Status)); st != "" && st != "done" {
		return ""
	}
	var parts []string
	for _, m := range msgs[afterToolIdx+1:] {
		if m == nil || m.background && !background || m.Kind != "assistant" {
			continue
		}
		if m.Error || m.Phase == "interim" {
			continue
		}
		if st := strings.ToLower(strings.TrimSpace(m.Status)); st != "" && st != "done" {
			continue
		}
		txt := strings.TrimSpace(m.Text)
		if txt == "" || routerTranscriptAssistantLooksError(txt) {
			continue
		}
		parts = append(parts, txt)
	}
	if len(parts) == 0 {
		return ""
	}
	text := strings.Join(parts, "\n\n")
	if background && !slices.ContainsFunc(strings.Split(text, "\n"), func(ln string) bool {
		prio, isH2 := handoffSectionPriority(ln)
		return isH2 && prio > 0
	}) {
		return ""
	}
	return extractHandoffBodyFromReply(text)
}

// Reserve the in-memory handover before its first side effect and release
// the reservation only after the caller has saved the active marker.
func (sp *Super) sendHandoverPrompt(ctx context.Context, a liveAgent, usage ctxUsage) (func(), int, string, error) {
	return sp.sendHandoverPromptWithSoftGuard(ctx, a, usage, 0, time.Time{})
}

// sendHandoverPromptWithSoftGuard reserves the handover and delivers the
// handover prompt. When softIdleMin > 0 (silent soft pre-rotation), it
// atomically verifies zero queued triggers, no active typing, and no recent
// human message under sp.mu both at reservation time and immediately before
// prompting, so concurrent human activity cancels cleanly without interrupting.
func (sp *Super) sendHandoverPromptWithSoftGuard(ctx context.Context, a liveAgent, usage ctxUsage, softIdleMin time.Duration, softNow time.Time) (func(), int, string, error) {
	softBlockedLocked := func() bool {
		if softIdleMin <= 0 {
			return false
		}
		now := softNow
		if now.IsZero() {
			now = sp.now()
		}
		return sp.hasQueuedRouterTriggerLocked() ||
			now.Before(sp.webTypingUntil) ||
			sp.hasRecentHumanInteractionLocked(now, softIdleMin)
	}
	sp.mu.Lock()
	// A delivery can start after the live snapshot. Check its reservation and
	// ACK queue under the same lock that reserves the handover.
	if err := sp.handoverGuardLocked(a, true); err != nil {
		sp.mu.Unlock()
		return nil, 0, "", err
	}
	if softBlockedLocked() {
		sp.mu.Unlock()
		return nil, 0, "", ErrHandoverRouterBusy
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
		return nil, 0, "", ErrHandoverRouterBusy
	}
	if err := sp.writeRouterFiles(); err != nil {
		log.Printf("router files: %v", err)
	}
	sp.verifyInstructionsGuard(true)
	sp.snapshotMemoryHistoryAsync("handover: pre")

	preUserCnt := 0
	if sp.s != nil && isHubLocalPane(a.Pane) {
		snap := sp.readRouterTranscriptSnapBounded(ctx, sp.s, normalizeRouterLiveKind(a.Kind), a.Session, a.Pane, sp.routerDir())
		if snap.hasTranscript {
			preUserCnt = snap.userCount
		}
	}
	preHandoffHash := ""
	if strings.TrimSpace(sp.dir) != "" {
		preHandoffHash = handoffFileHashHex(filepath.Join(sp.memDir(), handoffRelPath))
	}

	if softIdleMin > 0 {
		sp.mu.Lock()
		blocked := softBlockedLocked()
		sp.mu.Unlock()
		if blocked {
			release()
			return nil, 0, "", ErrHandoverRouterBusy
		}
	}

	prompt := sp.handoverPrompt(usage)
	err := sp.s.herdr.Prompt(ctx, firstNonEmpty(a.Pane, routerName), prompt)
	if stale && isAgentBlockedWorkingErr(err) {
		err = sp.s.herdr.PromptPaneDirect(ctx, a.Pane, prompt)
	}
	if err != nil {
		release()
		var he *HerdrError
		if errors.As(err, &he) && (he.Code == "agent_blocked" || he.Code == "agent_not_ready") {
			return nil, 0, "", ErrHandoverRouterBusy
		}
		return nil, 0, "", err
	}
	return release, preUserCnt, preHandoffHash, nil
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
	idleSince := sp.routerIdleSince
	lastSoftRotateAt := sp.routerLastSoftPreRotateAt
	routerKindSetting := sp.st.Settings.RouterKind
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
		ts := sp.inspectHandoverLocalTranscript(h, kind, sess, a.Pane)
		var persistWorked *handover
		sp.mu.Lock()
		if (a.Status == "working" || ts.pickedUp) && !h.worked {
			h.worked = true
			cp := *h
			persistWorked = &cp
		}
		worked := h.worked
		sp.mu.Unlock()
		if persistWorked != nil {
			sp.setActiveHandover(persistWorked)
		}
		// Never let the legacy wait>5s heuristic override an unfinished
		// tool_use/thinking gap when the local structured transcript proves
		// this handover turn is still running without a terminal end_turn.
		transcriptStillRunning := ts.pickedUp && !ts.cleanDone && !ts.hasTerminalErr && (ts.hasRunningTool || ts.explicitTurnEnd && !ts.ended)
		wait := now.Sub(h.at)
		shouldFinish := false
		switch {
		case wait > 5*time.Minute:
			shouldFinish = true
		case ts.cleanDone && idle:
			shouldFinish = true
		case transcriptStillRunning:
			shouldFinish = false
		case worked && idle && wait > 5*time.Second:
			shouldFinish = true
		case !worked && idle && wait > 90*time.Second:
			shouldFinish = true
		}
		if shouldFinish {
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
			release, preUserCnt, preHandoffHash, err := sp.sendHandoverPrompt(ctx, a, u)
			if err != nil {
				log.Printf("pending auto-handover prompt: %v", err)
				sp.mu.Lock()
				sp.pendingHandoverRetryAfter = now.Add(30 * time.Second)
				sp.mu.Unlock()
				return
			}
			defer release()
			hNew := &handover{at: now, kind: kind, session: sess, pane: a.Pane, pct: u.Pct(), preUserCnt: preUserCnt, preHandoffHash: preHandoffHash}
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
	if !rotate {
		// Two-tier opportunistic soft-watermark idle pre-rotation:
		//   - Tier 1 (>= 78%): waits >= max(5m, activeCacheTTL) so warm caches
		//     are never discarded early while 15-22% headroom remains.
		//   - Tier 2 (>= 85%): hard rotation is imminent, so a genuine 2m quiet
		//     gap pre-rotates silently while the 5m cache is still warm.
		// Always requires >= 15m cooldown, zero queued triggers, no active
		// typing, and no human interaction within the tier's quiet window.
		if !shouldSoftPreRotateForSizeWithCap(u, at, maxTokens) || paused || hubUpdating || !idle || queued ||
			!asked.IsZero() || pendingAck || launching || retrying || nudgeInFlight || typing || now.Before(retryAfter) || sess == "" ||
			(!launched.IsZero() && now.Sub(launched) < routerSoftPreRotateCooldown) ||
			(!lastSoftRotateAt.IsZero() && now.Sub(lastSoftRotateAt) < routerSoftPreRotateCooldown) ||
			idleSince.IsZero() {
			return
		}
		activeCacheTTL := u.CacheTTL
		if sp.s != nil {
			if declaredTTL := sp.s.routerDeclaredCacheTTL(firstNonEmpty(routerKindSetting, a.Kind)); declaredTTL > activeCacheTTL {
				activeCacheTTL = declaredTTL
			}
			if kind == "claude" {
				if envTTL := claudeEnvCacheTTL(sp.s.readClaudeSettings()); envTTL > activeCacheTTL {
					activeCacheTTL = envTTL
				}
			}
		}
		softIdleMin, softIdleMax, softOK := softPreRotateIdleWindowWithCap(u, at, maxTokens, activeCacheTTL)
		if !softOK {
			return
		}
		idleDur := now.Sub(idleSince)
		if idleDur < softIdleMin || idleDur >= softIdleMax {
			return
		}
		sp.mu.Lock()
		activeHuman := sp.hasRecentHumanInteractionLocked(now, softIdleMin)
		anyQueued := sp.hasQueuedRouterTriggerLocked()
		typingNow := now.Before(sp.webTypingUntil)
		sp.mu.Unlock()
		if activeHuman || anyQueued || typingNow {
			return
		}
		release, preUserCnt, preHandoffHash, err := sp.sendHandoverPromptWithSoftGuard(ctx, a, u, softIdleMin, now)
		if err != nil {
			if !errors.Is(err, ErrHandoverRouterBusy) {
				log.Printf("soft idle pre-rotate prompt: %v", err)
			}
			sp.mu.Lock()
			sp.pendingHandoverRetryAfter = now.Add(30 * time.Second)
			sp.mu.Unlock()
			return
		}
		defer release()
		hNew := &handover{
			at:             now,
			kind:           kind,
			session:        sess,
			pane:           a.Pane,
			pct:            u.Pct(),
			preUserCnt:     preUserCnt,
			preHandoffHash: preHandoffHash,
			silent:         true,
		}
		sp.mu.Lock()
		sp.handover = hNew
		sp.routerIdleSince = time.Time{}
		sp.routerLastSoftPreRotateAt = now
		sp.mu.Unlock()
		sp.setActiveHandover(hNew)
		log.Printf("handover: soft idle pre-rotate started kind=%s used=%d (%d%%) idle=%s min_idle=%s session=%s", kind, u.Used, u.Pct(), idleDur.Round(time.Second), softIdleMin, sess)
		return
	}
	if paused || hubUpdating || !idle || !asked.IsZero() || nudgeInFlight || now.Before(retryAfter) || (!launched.IsZero() && now.Sub(launched) < 5*time.Minute) || sess == "" {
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
	release, preUserCnt, preHandoffHash, err := sp.sendHandoverPrompt(ctx, a, u)
	if err != nil {
		log.Printf("handover prompt: %v", err)
		sp.mu.Lock()
		sp.pendingHandoverRetryAfter = now.Add(30 * time.Second)
		sp.mu.Unlock()
		return
	}
	defer release()
	hNew := &handover{at: now, kind: kind, session: sess, pane: a.Pane, pct: u.Pct(), preUserCnt: preUserCnt, preHandoffHash: preHandoffHash}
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

// hasQueuedRouterTriggerLocked reports whether any trigger (human or background)
// is currently queued for the router. Caller holds sp.mu.
func (sp *Super) hasQueuedRouterTriggerLocked() bool {
	if sp == nil || sp.st == nil {
		return false
	}
	for _, t := range sp.st.Triggers {
		if t == nil || t.Status != "queued" {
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

// shouldDeferMidTurnForHandoverLocked reports how a busy/working router under
// high context pressure should handle incoming mid-turn triggers:
//   - deferNonMain: defer background / immediate non-chat:main events once
//     usage has reached the active rotation ceiling (or hard red line),
//   - deferMainHuman: defer direct chat:main human interruptions ONLY when
//     usage has reached the hard AutoCompactWindow/window blowup red line so
//     urgent human interruptions stay pass-through below the red line.
//
// Caller holds sp.mu.
func (sp *Super) shouldDeferMidTurnForHandoverLocked(now time.Time) (deferNonMain, deferMainHuman bool) {
	if sp == nil || sp.st == nil {
		return false, false
	}
	if sp.st.Settings.Paused || sp.isHubUpdatingLocked() || sp.handoverBusyLocked() || sp.dream != nil || sp.routerLaunching {
		return false, false
	}
	if atHardAutoCompactRedLine(sp.routerUsage) {
		return true, true
	}
	ok, _ := shouldRotateForSizeWithCap(sp.routerUsage, sp.rotateAtLocked(), sp.rotateMaxTokensLocked())
	return ok, false
}

func (sp *Super) shouldDeferMidTurnForHandover(now time.Time) (deferNonMain, deferMainHuman bool) {
	if sp == nil || sp.st == nil {
		return false, false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.shouldDeferMidTurnForHandoverLocked(now)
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
	sp.setLastHandoverSessionLocked("")
	sp.mu.Unlock()
	sp.clearStaleHandoffFile()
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
	return fmt.Sprintf(`%s %s; rotating. Save unsaved %s (`+"`instructions.md`"+` standing rules/prefs, `+"`notes/`"+`, `+"`tasks/`"+`, ROUTER.md `+"`tasks/done/`"+`: when in doubt, keep open).
Plain-text delta (Hub saves; terse, no repeats; workers/cards/chat auto-inject): ## Decided (vetoes/rules), ## Open (gotchas), ## Active (special triggers; skip routine). Omit empty; no `+"`reply`"+`/workers.%s%s`, handoverPromptHeader, sizeDesc, memRef, func() string {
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
	release, preUserCnt, preHandoffHash, err := sp.sendHandoverPrompt(ctx, a, u)
	if err != nil {
		log.Printf("manual handover prompt: %v", err)
		return 0, fmt.Errorf("deliver handover prompt: %w", err)
	}
	defer release()
	hNew := &handover{at: sp.now(), kind: kind, session: sess, pane: a.Pane, pct: u.Pct(), preUserCnt: preUserCnt, preHandoffHash: preHandoffHash}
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
	now := sp.now()
	if now.IsZero() {
		now = time.Now()
	}
	sp.refreshTasksIndex()
	handoffBytes := sp.finalizeHandoffFile(h, now)
	sp.snapshotMemoryHistoryAsync("handover: post")
	audit := sp.auditMemoryBudget()
	log.Printf("handover memory audit: %s", audit.dreamStatsLine())

	var histRef string
	var oldPane string
	var prevSess string
	silent := false
	if h != nil {
		oldPane = h.pane
		prevSess = strings.TrimSpace(h.session)
		silent = h.silent
		if h.session != "" && sp.s != nil {
			title := "Calico · 交接前的会话（" + h.at.Format("01-02 15:04") + "）"
			if silent {
				title = "Calico · 空闲预切前的会话（" + h.at.Format("01-02 15:04") + "）"
			}
			e := &Ended{
				Kind: h.kind, Cwd: sp.routerDir(), Name: routerName, Session: h.session, Ended: now,
				Title: title,
			}
			sp.s.remember(e)
			if e.ID != "" {
				histRef = "h:" + e.ID
			}
		}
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
		sp.mu.Unlock()
		if oldPane != "" {
			sp.closeRouterPaneOnly(ctx, oldPane, "")
		}
		sp.mu.Lock()
	} else {
		sp.mu.Unlock()
		if err := sp.restartRouterOverlapped(ctx, oldPane, silent); err != nil {
			log.Printf("handover restart: %v", err)
		}
		sp.mu.Lock()
	}
	sp.setRouterKVLocked(activeHandoverKVKey, "")
	sp.handover = nil
	sp.setLastHandoverSessionLocked(prevSess)
	sp.routerUsage = ctxUsage{}
	sp.routerPrevUnflushed = nil
	sp.resetRouterBaselineLocked(true)
	if !silent {
		sp.addMaintEventLocked(msg, histRef)
	}
	sp.notifyPendingUpdateWakeLocked()
	sp.mu.Unlock()
	sp.flush()
	sp.wakeRouterLoop()
	if h != nil && !h.at.IsZero() {
		log.Printf("handover_perf: elapsed_ms=%d silent=%v handoff_bytes=%d session=%s", now.Sub(h.at).Milliseconds(), silent, handoffBytes, prevSess)
	}
}

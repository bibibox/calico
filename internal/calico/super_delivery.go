package calico

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"time"
)

// ---------------------------------------------------------------- trigger delivery & debounce

// isStandaloneCustomKind reports whether rawKind names a non-built-in
// standalone agent plugin (e.g. a derived custom TUI plugin with detect_as="codex").
func isStandaloneCustomKind(rawKind string) bool {
	k := strings.ToLower(strings.TrimSpace(rawKind))
	if k == "" {
		return false
	}
	_, builtin := kinds[k]
	return !builtin
}

// isCustomCodexTargetLocked reports whether target (router or worker) runs
// Codex through a custom TUI plugin or built-in engine command override rather
// than Herdr's native `agent.start --kind codex` path. Caller holds sp.mu.
func (sp *Super) isCustomCodexTargetLocked(target string, a liveAgent) (custom bool, needLocalOverrideCheck bool) {
	if sp == nil {
		return false, false
	}
	if sp.s != nil && sp.s.isCustomCommandPane(a.Pane) {
		return true, false
	}
	if target == routerName {
		rk := strings.ToLower(strings.TrimSpace(sp.effectiveRouterSettingsLocked().RouterKind))
		if isStandaloneCustomKind(rk) {
			return true, false
		}
		if kinds[rk] == "codex" {
			if ov, ok := sp.st.Settings.EngineOverrides["codex"]; ok && strings.TrimSpace(ov.Command) != "" {
				return true, false
			}
			return false, true
		}
		return false, false
	}
	if w := sp.st.Workers[target]; w != nil {
		if sp.s != nil && sp.s.isCustomCommandPane(w.PaneID) {
			return true, false
		}
		if isStandaloneCustomKind(w.Kind) {
			return true, false
		}
		if kinds[strings.ToLower(strings.TrimSpace(w.Kind))] == "codex" {
			if ov, ok := sp.st.Settings.EngineOverrides["codex"]; ok && strings.TrimSpace(ov.Command) != "" {
				return true, false
			}
			if w.Machine == "" && machineOf(firstNonEmpty(a.Pane, w.PaneID)) == "" {
				return false, true
			}
		}
	}
	return false, false
}

func (sp *Super) isCustomCodexTarget(target string, a liveAgent) bool {
	if sp == nil {
		return false
	}
	sp.mu.Lock()
	custom, checkLocal := sp.isCustomCodexTargetLocked(target, a)
	sp.mu.Unlock()
	if custom {
		return true
	}
	if checkLocal && sp.s != nil && sp.s.localBuiltinOverridePlugin("codex") != nil {
		return true
	}
	return false
}

// agentReadyForAckLocked is the lock-only readiness check for worker ACKs.
func (sp *Super) agentReadyForAckLocked(target string, a liveAgent) bool {
	if a.Kind == "" || a.Status == "blocked" || a.LaunchPending {
		return false
	}
	if a.Ready {
		return true
	}
	if a.Status == "unknown" || a.Status == "starting" || a.Status == "" {
		return false
	}
	if a.Kind != "codex" {
		return true
	}
	if a.Status == "done" {
		return true
	}
	custom, checkLocal := sp.isCustomCodexTargetLocked(target, a)
	if custom {
		return true
	}
	if checkLocal && sp.s != nil && sp.s.localBuiltinOverridePlugin("codex") != nil {
		return true
	}
	return false
}

// nativePaneUnready performs an uncached live detection-screen check so
// neither the 3s status-probe cache nor a mid-turn dialog allows prompt text +
// Enter to be pasted into an interactive confirmation prompt, or into a CLI
// that is still starting.
func (sp *Super) nativePaneUnready(ctx context.Context, pane string) bool {
	if sp == nil || sp.s == nil || sp.s.herdr == nil || strings.TrimSpace(pane) == "" {
		return false
	}
	rctx, rcancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	rr, err := sp.s.herdr.Read(rctx, pane, "detection", "text", 0)
	rcancel()
	if err != nil || strings.TrimSpace(rr.Text) == "" {
		return false
	}
	if screenAsks(rr.Text) {
		sp.s.herdr.invalidateScreenProbe(pane)
		return true
	}
	return screenHasStartupFooter(rr.Text)
}

// agentReadyForDelivery reports whether a live agent pane can safely receive a
// queued prompt on this tick. For custom Codex TUI plugins / overrides launched
// via shell input (HERDR_AGENT=codex), Herdr reports launch_pending=false and
// agent_status=idle|done with interactive_ready=false; once the detection
// screen is verified free of dialogs, auth walls, and boot banners, delivery
// proceeds reliably without stalling on interactive_ready.
func (sp *Super) agentReadyForDelivery(ctx context.Context, target string, a liveAgent, stale bool) bool {
	if a.Kind == "" || a.Status == "blocked" || a.LaunchPending {
		return false
	}
	if a.Ready {
		if isNativeBypassCheckedKind(a.Kind) && sp.nativePaneUnready(ctx, a.Pane) {
			return false
		}
		return true
	}
	if a.Status == "unknown" || a.Status == "starting" || a.Status == "" {
		return false
	}
	if a.Kind != "codex" {
		if isNativeBypassCheckedKind(a.Kind) && sp.nativePaneUnready(ctx, a.Pane) {
			return false
		}
		return true
	}
	isCustom := sp.isCustomCodexTarget(target, a)
	if isCustom && sp.s != nil && sp.s.herdr != nil && a.Pane != "" {
		sp.s.herdr.MarkCustomCommand(a.Pane)
	}
	if isCustom && a.Status == "working" {
		return true
	}
	if target != routerName && a.Status == "working" {
		if _, stale := sp.workerStalePane(target); stale {
			return !sp.nativePaneUnready(ctx, a.Pane)
		}
	}
	if !routerAtIdleBoundary(a.Status, stale) {
		return false
	}
	// Check live detection screen when Herdr leaves interactive_ready=false so
	// we never paste into a trust/approval dialog, auth wall, or booting TUI.
	var screen string
	var hasScreen bool
	if a.Pane != "" && sp.s != nil && sp.s.herdr != nil {
		rctx, rcancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		rr, rerr := sp.s.herdr.Read(rctx, a.Pane, "detection", "text", 0)
		rcancel()
		if rerr == nil && strings.TrimSpace(rr.Text) != "" {
			screen = rr.Text
			hasScreen = true
		}
	}
	if hasScreen {
		if screenAsks(screen) {
			sp.s.herdr.invalidateScreenProbe(a.Pane)
			return false
		}
		var authOpts cliAuthDetectOptions
		if target == routerName {
			authOpts = sp.routerScreenOptions(ctx, a.Pane, screen)
		} else {
			sp.mu.Lock()
			w := cloneWorker(sp.st.Workers[target])
			sp.mu.Unlock()
			authOpts = sp.workerAuthDetectOptions(w)
		}
		if _, isAuth := detectCLIAuthWallEx(screen, authOpts); isAuth {
			return false
		}
		if screenLooksCodexBooting(screen) {
			return false
		}
	}
	if isCustom || a.Status == "done" {
		return true
	}
	// Native Codex idle (including stale "working") with interactive_ready=false:
	// require positive screen confirmation of the live interactive composer.
	return hasScreen && screenLooksCodexReady(screen)
}

// fromHuman keeps chat messages and immediate actions eligible to interrupt a turn.
func fromHuman(list []*Trigger) []*Trigger {
	var out []*Trigger
	for _, t := range list {
		if isPriorityTrigger(t) {
			out = append(out, t)
		}
	}
	return out
}

func isPriorityTrigger(t *Trigger) bool {
	return t != nil && (t.Source == "chat" || t.Immediate)
}

func isMainHumanTrigger(t *Trigger) bool {
	return t != nil && t.Source == "chat" && (t.Thread == "" || t.Thread == mainThread)
}

func mainHumanTriggers(list []*Trigger) []*Trigger {
	var out []*Trigger
	for _, t := range list {
		if isMainHumanTrigger(t) {
			out = append(out, t)
		}
	}
	return out
}

const (
	routerTriggerPrioHumanMain  = 0
	routerTriggerPrioHumanOther = 1
	routerTriggerPrioNormal     = 2
	routerTriggerPrioLow        = 3

	routerLowPrioDeferMaxAge = 3 * time.Minute
	maxDeliverBatchSize      = 20

	// Dual-track & typing-aware router coalescing windows:
	// - Option picks: 0ms immediate dispatch
	// - Web human: ~1s quiet window, auto-extended while typing/uploading (cap 7s)
	// - External channel human (Feishu, bridges): 1.8s quiet window (cap 4.5s)
	// - Non-human events (worker/timer/watchdog/peer/webhook): 3.5s quiet window (cap 6s)
	routerDebounceBackground       = 3500 * time.Millisecond
	routerDebounceBackgroundMax    = 6 * time.Second
	routerDebounceExternalHuman    = 1800 * time.Millisecond
	routerDebounceExternalHumanMax = 4500 * time.Millisecond
	routerDebounceWebHuman         = 1000 * time.Millisecond
	routerDebounceWebHumanMax      = 7 * time.Second
	routerTypingTTL                = 2200 * time.Millisecond
)

type routerDeliveryTrack int

const (
	routerTrackOptionPick routerDeliveryTrack = iota
	routerTrackWebHuman
	routerTrackExternalHuman
	routerTrackBackground
)

func routerTriggerTrack(t *Trigger) routerDeliveryTrack {
	if t != nil && t.Immediate {
		return routerTrackOptionPick
	}
	if t == nil || t.Source != "chat" {
		return routerTrackBackground
	}
	if strings.HasPrefix(t.Text, "[The human picked option \"") {
		return routerTrackOptionPick
	}
	if t.Channel != "" || cleanSourceLabel(t.SourceLabel) != "" || (t.From != "" && t.From != "you" && t.From != "human") {
		return routerTrackExternalHuman
	}
	return routerTrackWebHuman
}

// routerDeliveryWait returns how long the router should hold a queued batch to
// coalesce bursts before waking up, or 0 when ready to deliver immediately.
func routerDeliveryWait(list []*Trigger, typingUntil, now time.Time) time.Duration {
	if len(list) == 0 {
		return 0
	}
	var (
		hasWeb, hasExt, hasBg bool
		webFirst, webLast     time.Time
		extFirst, extLast     time.Time
		bgFirst, bgLast       time.Time
	)
	updateBounds := func(ts time.Time, has *bool, first, last *time.Time) {
		if ts.IsZero() {
			return
		}
		if !*has {
			*has = true
			*first, *last = ts, ts
			return
		}
		if ts.Before(*first) {
			*first = ts
		}
		if ts.After(*last) {
			*last = ts
		}
	}
	for _, t := range list {
		if t == nil {
			continue
		}
		switch routerTriggerTrack(t) {
		case routerTrackOptionPick:
			return 0
		case routerTrackWebHuman:
			updateBounds(t.At, &hasWeb, &webFirst, &webLast)
		case routerTrackExternalHuman:
			updateBounds(t.At, &hasExt, &extFirst, &extLast)
		default:
			updateBounds(t.At, &hasBg, &bgFirst, &bgLast)
		}
	}
	windowWait := func(first, last time.Time, quiet, maxWait time.Duration, activeUntil time.Time) time.Duration {
		capAt := first.Add(maxWait)
		if !now.Before(capAt) {
			return 0
		}
		due := last.Add(quiet)
		if !activeUntil.IsZero() && activeUntil.After(due) {
			due = activeUntil
		}
		if due.After(capAt) {
			due = capAt
		}
		if !now.Before(due) {
			return 0
		}
		return due.Sub(now)
	}
	if hasWeb || hasExt {
		best := time.Duration(-1)
		if hasWeb {
			best = windowWait(webFirst, webLast, routerDebounceWebHuman, routerDebounceWebHumanMax, typingUntil)
		}
		if hasExt {
			w := windowWait(extFirst, extLast, routerDebounceExternalHuman, routerDebounceExternalHumanMax, time.Time{})
			if best < 0 || w < best {
				best = w
			}
		}
		if best < 0 {
			return 0
		}
		return best
	}
	if hasBg {
		return windowWait(bgFirst, bgLast, routerDebounceBackground, routerDebounceBackgroundMax, time.Time{})
	}
	return 0
}

func (sp *Super) routerDebounceRemaining(list []*Trigger, now time.Time) time.Duration {
	if sp == nil || len(list) == 0 {
		return 0
	}
	sp.mu.Lock()
	disabled := sp.routerDebounceDisabled
	typingUntil := sp.webTypingUntil
	sp.mu.Unlock()
	if disabled {
		return 0
	}
	return routerDeliveryWait(list, typingUntil, now)
}

func (sp *Super) wakeRouterLoop() {
	if sp == nil || sp.routerWakeCh == nil {
		return
	}
	select {
	case sp.routerWakeCh <- struct{}{}:
	default:
	}
}

func (sp *Super) scheduleRouterDebounceWakeLocked(wait time.Duration, now time.Time) {
	if sp == nil || sp.routerWakeCh == nil || sp.routerDebounceDisabled {
		return
	}
	if wait <= 0 {
		sp.wakeRouterLoop()
		return
	}
	due := now.Add(wait)
	if sp.routerDebounceTimer != nil && !sp.routerDebounceDueAt.IsZero() && !due.Before(sp.routerDebounceDueAt) {
		return
	}
	if sp.routerDebounceTimer != nil {
		sp.routerDebounceTimer.Stop()
	}
	sp.routerDebounceDueAt = due
	sp.routerDebounceTimer = time.AfterFunc(wait, sp.wakeRouterLoop)
}

func (sp *Super) stopRouterDebounceTimer() {
	if sp == nil {
		return
	}
	sp.mu.Lock()
	if sp.routerDebounceTimer != nil {
		sp.routerDebounceTimer.Stop()
		sp.routerDebounceTimer = nil
	}
	if sp.chatDeleteHoldTimer != nil {
		sp.chatDeleteHoldTimer.Stop()
		sp.chatDeleteHoldTimer = nil
	}
	sp.routerDebounceDueAt = time.Time{}
	sp.mu.Unlock()
}

func (sp *Super) hasQueuedWebHumanLocked() bool {
	if sp == nil || sp.st == nil {
		return false
	}
	now := sp.now()
	for _, t := range sp.st.Triggers {
		if t != nil && t.Status == "queued" && routerTriggerTrack(t) == routerTrackWebHuman && !sp.isChatDeleteHeldLocked(t, now) {
			return true
		}
	}
	return false
}

// SetWebTyping updates the browser's active typing/uploading signal used to
// extend the Web human coalescing window (up to routerDebounceWebHumanMax).
// Clearing active while a Web human message is queued immediately pokes the
// router loop so dispatch happens without waiting for the next periodic tick.
func (sp *Super) SetWebTyping(active bool) {
	sp.setWebTypingAt(active, sp.now())
}

func (sp *Super) setWebTypingAt(active bool, now time.Time) {
	if sp == nil {
		return
	}
	sp.mu.Lock()
	wasActive := now.Before(sp.webTypingUntil)
	if active {
		sp.webTypingUntil = now.Add(routerTypingTTL)
		sp.mu.Unlock()
		return
	}
	sp.webTypingUntil = time.Time{}
	shouldWake := wasActive && sp.hasQueuedWebHumanLocked()
	sp.mu.Unlock()
	if shouldWake {
		sp.wakeRouterLoop()
	}
}

func isWorkerTurnFinishedTrigger(t *Trigger) bool {
	if t == nil || t.Source != "worker" {
		return false
	}
	kind := t.Meta[triggerMetaKind]
	if len(t.Meta) == 0 {
		kind, _ = legacyWorkerTriggerDetails(t, workerTriggerName(t))
	}
	return kind == workerTriggerTurn
}

func routerTriggerPriority(t *Trigger) int {
	if t == nil {
		return routerTriggerPrioLow
	}
	if t.Source == "chat" {
		if t.Thread == "" || t.Thread == mainThread {
			return routerTriggerPrioHumanMain
		}
		return routerTriggerPrioHumanOther
	}
	if t.Immediate {
		return routerTriggerPrioHumanOther
	}
	if t.Action == "candidate" || t.Source == "timer" || isWorkerTurnFinishedTrigger(t) {
		return routerTriggerPrioLow
	}
	return routerTriggerPrioNormal
}

// routerBatchForDelivery orders queued router triggers by priority (human chat:main
// first, then other human chat, then urgent/actionable events such as worker reports,
// BLOCKED, exits and system notices, and finally low-priority background pings) before
// applying the batch size cap. Whenever the router is being woken, ready low-priority
// events already sitting in the queue are piggybacked into the same batch rather than
// deferred into an artificial extra LLM turn; aged low-priority pings (>=
// routerLowPrioDeferMaxAge) sort ahead of fresh low-priority pings so burst truncation
// never starves them.
func routerBatchForDelivery(list []*Trigger, now time.Time, maxBatch int) []*Trigger {
	if len(list) == 0 {
		return nil
	}
	out := make([]*Trigger, 0, len(list))
	for _, t := range list {
		if t == nil {
			continue
		}
		out = append(out, t)
	}
	effPrio := func(t *Trigger) int {
		p := routerTriggerPriority(t)
		if p == routerTriggerPrioLow && !t.At.IsZero() && now.Sub(t.At) >= routerLowPrioDeferMaxAge {
			return routerTriggerPrioNormal
		}
		return p
	}
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := effPrio(out[i]), effPrio(out[j])
		if pi != pj {
			return pi < pj
		}
		return out[i].At.Before(out[j].At)
	})
	if maxBatch > 0 && len(out) > maxBatch {
		out = out[:maxBatch]
	}
	return out
}

func (sp *Super) rerouteToRouter(target string, list []*Trigger, ref workerRef) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	w := sp.st.Workers[target]
	if sp.st.Settings.Paused || (ref.generation != 0 && sp.workerForRefLocked(ref) == nil) ||
		(ref.generation == 0 && w != nil) {
		return
	}
	// Known workers can be starting, reconnecting, or rolling back a close.
	// Reconciliation must confirm the worker has ended before falling back.
	if w != nil && (!w.Ended || w.Stopped || w.Hibernating || !workerCanRestorePane(w) || sp.isQuarantinedWorkerLocked(w)) {
		return
	}
	changed := false
	for _, t := range list {
		if t.Status == "queued" && contains(t.Targets, target) {
			t.Targets = replace(t.Targets, target, routerName)
			changed = true
		}
	}
	if changed {
		sp.changedLocked()
	}
}

func replace(list []string, from, to string) []string {
	out := []string{}
	for _, x := range list {
		if x == from {
			x = to
		}
		if !contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

const (
	defaultDeliverSpillRunes      = 2000
	timerDeliverSpillRunes        = 4000
	routerInlineDeliverSpillRunes = 8000
	workerBriefDeliverSpillRunes  = 12000
	// workerBriefFooterHeading is the plain heading that starts the local
	// collaboration notes appended after the task body of every Worker's
	// first brief. It is the stable anchor for the oversized-brief spill
	// logic and for the web drawer's prompt cleaner / agy transcript pairing.
	workerBriefFooterHeading = "Local collaboration notes"
	// workerBriefFooterMarker is the blank-line anchor immediately before
	// the footer heading.
	workerBriefFooterMarker = "\n\n" + workerBriefFooterHeading
)

// deliverSpillLimit returns the per-trigger inline rune budget before spilling
// behind `calico show <id>`:
//   - Worker initial briefs: 12000 runes.
//   - High-locality router events (human chat, substantive worker reports/turns,
//     and worker BLOCKED dialogs — never candidate webhooks): 8000 runes so
//     detailed requirements, plans, and worker summaries arrive inline in one
//     shot without forcing an extra `calico show` round-trip.
//   - Scheduled timer events (non-candidate): 4000 runes so routine check
//     digests arrive complete without premature truncation.
//   - Low-locality / noisy events (candidate webhooks, external webhooks,
//     routine system pings, worker follow-ups): 2000 runes to keep router
//     context compact while avoiding premature truncation of normal alerts.
func deliverSpillLimit(target string, t *Trigger) int {
	if t == nil {
		return defaultDeliverSpillRunes
	}
	if target != routerName && t.Source == "system" {
		return workerBriefDeliverSpillRunes
	}
	if target == routerName && t.Action != "candidate" {
		switch {
		case t.Source == "chat", t.Source == "worker":
			return routerInlineDeliverSpillRunes
		case t.Source == "timer":
			return timerDeliverSpillRunes
		case t.Source == "system":
			if t.Meta[triggerMetaKind] == workerTriggerBlocked || (len(t.Meta) == 0 && strings.Contains(t.Text, "is BLOCKED")) {
				return routerInlineDeliverSpillRunes
			}
		}
	}
	return defaultDeliverSpillRunes
}

// workerBriefFooterIndex locates the trailing collaboration notes footer
// appended by workerBrief. Matching from the end and validating the footer's
// structure prevents an embedded mention inside the task body from shadowing
// the real footer and bypassing the 6000-rune spill cap.
func workerBriefFooterIndex(text string) int {
	idx := strings.LastIndex(text, workerBriefFooterMarker)
	if idx <= 0 {
		return -1
	}
	foot := text[idx:]
	if !strings.HasPrefix(foot, workerBriefFooterMarker+" for worker ") {
		return -1
	}
	if strings.Contains(foot[2:], "\n\n") || !strings.Contains(foot, "\n- ") || strings.Count(strings.TrimRight(foot[2:], "\n"), "\n") > 4 {
		return -1
	}
	return idx
}

func formatTriggerBody(target string, t *Trigger, bin string) string {
	bin = orStr(strings.TrimSpace(bin), "calico")
	text := strings.TrimSpace(strings.ToValidUTF8(t.Text, "\ufffd"))
	limit := deliverSpillLimit(target, t)
	isWorkerSystem := target != routerName && t.Source == "system"
	body := text
	runes := []rune(text)
	if len(runes) > limit {
		spillNote := fmt.Sprintf(" … [spilled; run `%s show %s`]", bin, t.ID)
		// For oversized worker initial briefs (>12000 runes), spill only the task body and
		// preserve the trailing collaboration footer so the worker never loses its
		// report/BLOCKED instructions.
		if isWorkerSystem {
			if idx := workerBriefFooterIndex(text); idx > 0 {
				head := []rune(text[:idx])
				foot := text[idx:]
				headLimit := limit - len([]rune(foot))
				if headLimit < 400 {
					headLimit = 400
				}
				if len(head) > headLimit {
					body = string(head[:headLimit]) + spillNote + foot
				} else if !strings.Contains(foot, "BLOCKED:") {
					body = string(runes[:limit]) + spillNote
				}
			} else {
				body = string(runes[:limit]) + spillNote
			}
		} else {
			body = string(runes[:limit]) + spillNote
		}
	}
	var prefix []string
	if sc := cleanSourceContext(t.SourceContext); sc != "" {
		prefix = append(prefix, "Quoted context:\n"+sc)
	}
	if qBlock := formatTriggerExternalQuote(t); qBlock != "" {
		prefix = append(prefix, qBlock)
	}
	if len(prefix) > 0 {
		head := strings.Join(prefix, "\n\n")
		if body == "" {
			return head
		}
		return head + "\n\n" + body
	}
	return body
}

type routerWorkerCounts struct {
	Known   bool
	Working int
	Idle    int
	Blocked int
	Errored int
	Unknown int
}

func isActiveWorkingWorker(w *Worker) bool {
	if w == nil || w.Name == routerName || w.Ended || w.Stopped || w.Hibernating {
		return false
	}
	switch w.Status {
	case workerStatusGone, workerStatusFailed:
		return false
	case workerStatusWorking, workerStatusStarting, workerStatusWaiting, workerStatusRetrying:
		return true
	case workerStatusIdle, workerStatusDone, workerStatusBlocked, workerStatusError:
		return false
	default:
		return (w.Status == "" || w.Status == "shell") && isWorkerAgentKind(w.Kind)
	}
}

type routerEngineWorkerCount struct {
	Kind    string
	Working int
}

// routerMeter holds live per-turn telemetry attached as cold numbers to the
// Router's dynamic "[calico] ..." event batch header (never the static prompt
// prefix, so prompt caching stays intact). Missing or unsampled fields are
// omitted rather than fabricated.
type routerMeter struct {
	Usage         ctxUsage
	RotateCap     int  // effective automatic-handover token cap; 0 = disabled/fallback to Usage.Window
	RotatingSoon  bool // true when usage crossed the 78% soft watermark below RotateCap
	Workers       routerWorkerCounts
	WorkersByKind []routerEngineWorkerCount // sorted active-working counts per engine kind
	Turn          int                       // 1-based turn in the current router session; 0 = unknown/omitted
}

func (sp *Super) snapshotRouterMeterLocked(fresh bool) routerMeter {
	if sp == nil {
		return routerMeter{}
	}
	var m routerMeter
	if !fresh {
		m.Usage = sp.routerUsage
		if m.Usage.Used > 0 && sp.st != nil {
			rotateAt := sp.rotateAtLocked()
			maxTokens := sp.rotateMaxTokensLocked()
			m.RotateCap = effectiveRouterRotateTokensWithCap(m.Usage, rotateAt, maxTokens)
			if m.RotateCap > 0 {
				m.RotatingSoon = shouldSoftPreRotateForSizeWithCap(m.Usage, rotateAt, maxTokens)
			}
		}
	}
	if sp.st != nil {
		m.Workers.Known = true
		byKind := map[string]int{}
		countWorking := func(w *Worker) {
			m.Workers.Working++
			if k := canonicalEngineKind(w.Kind); k != "" {
				byKind[k]++
			}
		}
		for _, w := range sp.st.Workers {
			if w == nil || w.Name == routerName || w.Ended || w.Stopped || w.Hibernating || sp.isQuarantinedWorkerLocked(w) {
				continue
			}
			switch w.Status {
			case workerStatusGone, workerStatusFailed:
				continue
			case workerStatusWorking, workerStatusStarting, workerStatusWaiting, workerStatusRetrying:
				countWorking(w)
			case workerStatusIdle, workerStatusDone:
				m.Workers.Idle++
			case workerStatusBlocked:
				m.Workers.Blocked++
			case workerStatusError:
				m.Workers.Errored++
			default:
				if (w.Status == "" || w.Status == "shell") && isWorkerAgentKind(w.Kind) {
					countWorking(w)
				} else {
					m.Workers.Unknown++
				}
			}
		}
		if len(byKind) > 0 {
			m.WorkersByKind = make([]routerEngineWorkerCount, 0, len(byKind))
			for k, n := range byKind {
				m.WorkersByKind = append(m.WorkersByKind, routerEngineWorkerCount{Kind: k, Working: n})
			}
			sort.Slice(m.WorkersByKind, func(i, j int) bool {
				if m.WorkersByKind[i].Working != m.WorkersByKind[j].Working {
					return m.WorkersByKind[i].Working > m.WorkersByKind[j].Working
				}
				return m.WorkersByKind[i].Kind < m.WorkersByKind[j].Kind
			})
		}
	}
	return m
}

func formatMeterTokens(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%dk", (n+500)/1000)
	}
	return fmt.Sprintf("%d", n)
}

func formatRouterMeter(m routerMeter) string {
	var parts []string
	if m.Usage.Used > 0 {
		denom := m.RotateCap
		if denom <= 0 {
			denom = m.Usage.Window
		}
		if denom > 0 {
			pct := int(int64(m.Usage.Used) * 100 / int64(denom))
			parts = append(parts, fmt.Sprintf("ctx %d%% (%s/%s)", pct, formatMeterTokens(m.Usage.Used), formatMeterTokens(denom)))
		} else {
			parts = append(parts, fmt.Sprintf("ctx %s", formatMeterTokens(m.Usage.Used)))
		}
	}
	if m.Workers.Known {
		var ws []string
		if m.Workers.Working > 0 {
			workingStr := fmt.Sprintf("%d working", m.Workers.Working)
			if len(m.WorkersByKind) > 0 {
				var kindParts []string
				for _, ek := range m.WorkersByKind {
					if ek.Kind != "" && ek.Working > 0 {
						kindParts = append(kindParts, fmt.Sprintf("%s:%d", ek.Kind, ek.Working))
					}
				}
				if len(kindParts) > 0 {
					workingStr += " (" + strings.Join(kindParts, " ") + ")"
				}
			}
			ws = append(ws, workingStr)
		}
		if m.Workers.Idle > 0 {
			ws = append(ws, fmt.Sprintf("%d idle", m.Workers.Idle))
		}
		if m.Workers.Blocked > 0 {
			ws = append(ws, fmt.Sprintf("%d blocked", m.Workers.Blocked))
		}
		if m.Workers.Errored > 0 {
			ws = append(ws, fmt.Sprintf("%d errored", m.Workers.Errored))
		}
		if m.Workers.Unknown > 0 {
			ws = append(ws, fmt.Sprintf("%d unknown", m.Workers.Unknown))
		}
		if len(ws) == 0 {
			parts = append(parts, "workers 0")
		} else {
			parts = append(parts, "workers "+strings.Join(ws, ", "))
		}
	}
	if m.Turn > 0 {
		parts = append(parts, fmt.Sprintf("turn %d", m.Turn))
	}
	if m.RotatingSoon {
		parts = append(parts, "rotating soon")
	}
	return strings.Join(parts, " · ")
}

func formatDeliverPrompt(target string, fresh bool, sessionPreamble string, words int, bin string, list []*Trigger) string {
	return formatDeliverPromptWithMode(target, fresh, sessionPreamble, words, bin, list, routerMeter{}, false)
}

func formatDeliverPromptWithMeter(target string, fresh bool, sessionPreamble string, words int, bin string, list []*Trigger, meter routerMeter) string {
	return formatDeliverPromptWithMode(target, fresh, sessionPreamble, words, bin, list, meter, false)
}

func formatDeliverPromptWithMode(target string, fresh bool, sessionPreamble string, words int, bin string, list []*Trigger, meter routerMeter, midTurn bool) string {
	return formatDeliverPromptWithHints(target, fresh, sessionPreamble, words, bin, list, meter, midTurn, nil)
}

func formatDeliverPromptWithHints(target string, fresh bool, sessionPreamble string, words int, bin string, list []*Trigger, meter routerMeter, midTurn bool, reuseHints map[int]routerReuseCandidate) string {
	bin = orStr(strings.TrimSpace(bin), "calico")
	// Worker agents receive a plain, task-first prompt: the spawn brief is
	// the task itself followed by local collaboration notes, and later
	// follow-ups use a light [calico] header. The Router keeps the historical
	// "[calico] N new event(s)" batch envelope (or "[calico] N mid-turn event(s)"
	// when injected mid-turn), optionally carrying a thin cold-number meter on
	// the dynamic header line.
	if target != routerName {
		return formatWorkerDeliverPrompt(target, bin, list)
	}
	var b strings.Builder
	if fresh {
		b.WriteString(sessionPreamble)
		b.WriteString("\n")
	}
	if midTurn && !fresh {
		if len(list) == 1 {
			b.WriteString("[calico] 1 mid-turn event")
		} else {
			fmt.Fprintf(&b, "[calico] %d mid-turn events (batched)", len(list))
		}
	} else if len(list) == 1 {
		b.WriteString("[calico] 1 new event")
	} else {
		fmt.Fprintf(&b, "[calico] %d new events (batched)", len(list))
	}
	if line := formatRouterMeter(meter); line != "" {
		b.WriteString(" · ")
		b.WriteString(line)
	}
	b.WriteByte('\n')
	for i, t := range list {
		fmt.Fprintf(&b, "\n#%s · %s · %s", t.ID, t.Thread, t.Source)
		if t.From != "" {
			fmt.Fprintf(&b, " · from %s", t.From)
		}
		if id := t.Meta[triggerMetaWorkerID]; id != "" {
			fmt.Fprintf(&b, " · %s", workerShortID(id))
		}
		if lbl := cleanSourceLabel(t.SourceLabel); lbl != "" {
			fmt.Fprintf(&b, " · via %s", lbl)
		}
		if tp := cleanTopic(t.Topic); tp != "" {
			fmt.Fprintf(&b, " · [topic: %s]", tp)
		}
		if t.Entry != "" {
			fmt.Fprintf(&b, " · entry %s", t.Entry)
		}
		if t.Action == "candidate" {
			b.WriteString(" · candidate")
		}
		if state := t.Meta[triggerMetaOneShotState]; state != "" {
			fmt.Fprintf(&b, " · oneshot(%s)", state)
		}
		fmt.Fprintf(&b, " · %s\n", t.At.Format("15:04"))
		if tok := strings.TrimSpace(t.ApprovalToken); tok != "" {
			if scope := formatApprovalScopeSummary(t.Meta[triggerMetaApprovalAction], t.Meta[triggerMetaApprovalTarget], t.Meta[triggerMetaApprovalPayload]); scope != "" {
				fmt.Fprintf(&b, "  [approval_token: %s (%s) — valid for one confirmed external send via --confirm=%s or --approval-token %s]\n", tok, scope, tok, tok)
			} else {
				fmt.Fprintf(&b, "  [approval_token: %s — valid for one confirmed external send via --confirm=%s or --approval-token %s]\n", tok, tok, tok)
			}
		}
		if len(timerIDsForTrigger(t)) > 0 {
			fmt.Fprintf(&b, "  [if replying to this scheduled check, include `--re %s`]\n", t.ID)
		}
		text := formatTriggerBody(target, t, bin)
		b.WriteString(indent(text, "  "))
		b.WriteString("\n")
		if cand, ok := reuseHints[i]; ok {
			if line := formatRouterReuseCandidate(cand); line != "" {
				b.WriteString("  ")
				b.WriteString(line)
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}

// oneShotReportStateLocked says what became of the worker whose report t is,
// when it needs no stop: "auto-hibernating" (about to, by itself), "hibernated",
// or "" for one that stays.
func (sp *Super) oneShotReportStateLocked(t *Trigger) string {
	if t.Source != "worker" || t.Meta[triggerMetaKind] != workerTriggerReport || isBlockedWorkerReportTrigger(t) {
		return ""
	}
	w, done := sp.workerForTriggerLocked(t), t.Meta[triggerMetaReportDone] == "1"
	if w == nil || !done && !w.OneShot || w.Stopped || w.Keep {
		return ""
	}
	switch w.Status {
	case workerStatusBlocked, workerStatusError, workerStatusFailed:
		return ""
	}
	switch {
	case w.Ended && !w.Hibernating:
		return "hibernated"
	case w.Hibernating || sp.workerOneShotRetireArmedLocked(w.Name):
		return "auto-hibernating"
	case done && sp.workerReportDoneActiveLocked(w) && (t.At.IsZero() || w.ReportAt.Sub(t.At).Abs() <= 5*time.Second):
		return "auto-hibernating" // still writing its closing words
	}
	return ""
}

func isBlockedWorkerReportTrigger(t *Trigger) bool {
	if t == nil {
		return false
	}
	if summary := strings.TrimSpace(t.Meta[triggerMetaSummary]); summary != "" && isBlockedWorkerReport(summary) {
		return true
	}
	body := strings.TrimSpace(t.Text)
	if strings.HasPrefix(body, "report from ") {
		if idx := strings.IndexByte(body, '\n'); idx >= 0 {
			body = body[idx+1:]
		}
	}
	return isBlockedWorkerReport(body)
}

// isWorkerInitialBrief reports whether a worker-directed trigger is the
// spawn-time first task brief. That brief is ingested as
// source=system/from=calico with the worker name as target and ref; no other
// worker-directed trigger shares the pair (send follow-ups are source
// "router", the stall watchdog is source "system" from "watchdog").
func isWorkerInitialBrief(t *Trigger) bool {
	return t != nil && t.Source == "system" && t.From == routerName
}

// formatWorkerDeliverPrompt renders prompts destined for a Worker agent
// without bracketed "[calico]" control headers or "#id · thread · source · from"
// metadata lines that tripped model safety classifiers as injected instructions.
// The lone initial brief is delivered verbatim (task body first, collaboration
// footer last); later follow-ups use a plain natural heading carrying only ref id.
func formatWorkerDeliverPrompt(target, bin string, list []*Trigger) string {
	if len(list) == 1 && isWorkerInitialBrief(list[0]) {
		return formatTriggerBody(target, list[0], bin)
	}
	var b strings.Builder
	if len(list) == 1 {
		t := list[0]
		fmt.Fprintf(&b, "Follow-up (ref #%s):\n%s\n", t.ID, formatTriggerBody(target, t, bin))
		return b.String()
	}
	fmt.Fprintf(&b, "Follow-ups (%d):\n", len(list))
	for _, t := range list {
		fmt.Fprintf(&b, "\nRef #%s:\n%s\n", t.ID, formatTriggerBody(target, t, bin))
	}
	return b.String()
}

const (
	defaultDeliveryBaselineTimeout      = 750 * time.Millisecond
	defaultDeliveryPromptTimeout        = 10 * time.Second
	defaultDeliveryBaselineWarnInterval = 30 * time.Second
)

func (sp *Super) deliveryBaselineBudget() time.Duration {
	if sp != nil && sp.deliveryBaselineTimeout > 0 {
		return sp.deliveryBaselineTimeout
	}
	return defaultDeliveryBaselineTimeout
}

func (sp *Super) deliveryPromptBudget() time.Duration {
	if sp != nil && sp.deliveryPromptTimeout > 0 {
		return sp.deliveryPromptTimeout
	}
	return defaultDeliveryPromptTimeout
}

func (sp *Super) deliveryBaselineWarnWindow() time.Duration {
	if sp != nil && sp.deliveryBaselineWarnInterval > 0 {
		return sp.deliveryBaselineWarnInterval
	}
	return defaultDeliveryBaselineWarnInterval
}

func (sp *Super) tryStartBaselineRead(key string) bool {
	if sp == nil {
		return false
	}
	sp.baselineMu.Lock()
	if sp.baselineInFlight == nil {
		sp.baselineInFlight = map[string]bool{}
	}
	if sp.baselineInFlight[key] {
		sp.baselineMu.Unlock()
		return false
	}
	sp.baselineInFlight[key] = true
	sp.baselineMu.Unlock()
	return true
}

func (sp *Super) finishBaselineRead(key string) {
	if sp == nil {
		return
	}
	sp.baselineMu.Lock()
	delete(sp.baselineInFlight, key)
	sp.baselineMu.Unlock()
}

func (sp *Super) warnDeliveryBaselineTimeout(key, target string, budget time.Duration, reason string) bool {
	if sp == nil {
		return false
	}
	now := sp.now()
	win := sp.deliveryBaselineWarnWindow()
	sp.baselineMu.Lock()
	if sp.baselineWarnAt == nil {
		sp.baselineWarnAt = map[string]time.Time{}
	}
	last := sp.baselineWarnAt[key]
	emit := last.IsZero() || now.Sub(last) >= win
	if emit {
		sp.baselineWarnAt[key] = now
	}
	sp.baselineMu.Unlock()
	if emit {
		log.Printf("deliver to %s: pre-delivery baseline skipped (%s, budget=%v); degrading to empty baseline", target, reason, budget)
	}
	return emit
}

func (sp *Super) readRouterTranscriptSnapBounded(ctx context.Context, srv *Server, kind, sess, pane, routerDir string) routerTranscriptSnap {
	if sp == nil || srv == nil {
		return routerTranscriptSnap{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return routerTranscriptSnap{}
	}
	budget := sp.deliveryBaselineBudget()
	key := "router:" + firstNonEmpty(pane, sess, routerName)
	if !sp.tryStartBaselineRead(key) {
		sp.warnDeliveryBaselineTimeout(key, routerName, budget, "previous baseline read still in flight")
		return routerTranscriptSnap{}
	}
	bctx, bcancel := context.WithTimeout(ctx, budget)
	defer bcancel()
	resCh := make(chan routerTranscriptSnap, 1)
	go func() {
		finished := false
		defer func() {
			if !finished {
				sp.finishBaselineRead(key)
			}
		}()
		snap := sp.readRouterTranscriptSnap(srv, kind, sess, pane, routerDir)
		finished = true
		sp.finishBaselineRead(key)
		resCh <- snap
	}()
	select {
	case snap := <-resCh:
		return snap
	case <-bctx.Done():
		sp.warnDeliveryBaselineTimeout(key, routerName, budget, bctx.Err().Error())
		return routerTranscriptSnap{}
	}
}

func (sp *Super) captureLocalWorkerBaselineBounded(ctx context.Context, w *Worker) workerTurnBaseline {
	if sp == nil || w == nil {
		return workerTurnBaseline{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return workerTurnBaseline{}
	}
	budget := sp.deliveryBaselineBudget()
	key := "worker:" + firstNonEmpty(w.Name, w.PaneID)
	if !sp.tryStartBaselineRead(key) {
		sp.warnDeliveryBaselineTimeout(key, w.Name, budget, "previous baseline read still in flight")
		return workerTurnBaseline{}
	}
	bctx, bcancel := context.WithTimeout(ctx, budget)
	defer bcancel()
	resCh := make(chan workerTurnBaseline, 1)
	go func() {
		finished := false
		defer func() {
			if !finished {
				sp.finishBaselineRead(key)
			}
		}()
		base := sp.captureLocalWorkerBaseline(bctx, w)
		finished = true
		sp.finishBaselineRead(key)
		resCh <- base
	}()
	select {
	case base := <-resCh:
		return base
	case <-bctx.Done():
		sp.warnDeliveryBaselineTimeout(key, w.Name, budget, bctx.Err().Error())
		return workerTurnBaseline{}
	}
}

// deliveryPromptContext returns a context for herdr.Prompt with an independent
// guaranteed budget (at least defaultDeliveryPromptTimeout) so slow earlier
// tick stages or baseline reads never starve prompt delivery. Explicit
// context.Canceled (such as Hub shutdown) still cancels promptly.
func (sp *Super) deliveryPromptContext(ctx context.Context) (context.Context, context.CancelFunc) {
	budget := sp.deliveryPromptBudget()
	if ctx == nil {
		return context.WithTimeout(context.Background(), budget)
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return context.WithTimeout(ctx, budget)
	}
	if dl, ok := ctx.Deadline(); !ok || time.Until(dl) >= budget {
		return context.WithTimeout(ctx, budget)
	}
	base := context.WithoutCancel(ctx)
	if ctx.Err() != nil {
		return context.WithTimeout(base, budget)
	}
	pctx, pcancel := context.WithTimeout(base, budget)
	stop := context.AfterFunc(ctx, func() {
		if errors.Is(ctx.Err(), context.Canceled) {
			pcancel()
		}
	})
	return pctx, func() {
		stop()
		pcancel()
	}
}

// deliver submits pending triggers for one session as a single prompt.
func (sp *Super) deliver(ctx context.Context, target string, list []*Trigger) {
	sp.deliverWithLive(ctx, target, list, nil, false)
}

func (sp *Super) deliverWithLive(ctx context.Context, target string, list []*Trigger, routerLive *liveAgent, routerStale bool) {
	var ref workerRef
	if target != routerName {
		sp.mu.Lock()
		ref = sp.workerRefLocked(sp.st.Workers[target])
		sp.mu.Unlock()
	}
	sp.deliverToSnapshot(ctx, target, list, routerLive, routerStale, ref)
}

func (sp *Super) deliverToSnapshot(ctx context.Context, target string, list []*Trigger, live *liveAgent, routerStale bool, ref workerRef) {
	if target == routerName {
		list = routerBatchForDelivery(list, sp.now(), maxDeliverBatchSize)
	} else {
		list = append([]*Trigger(nil), list...)
		sort.SliceStable(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })
		if len(list) > maxDeliverBatchSize {
			list = list[:maxDeliverBatchSize]
		}
	}
	if len(list) == 0 {
		return
	}
	sp.mu.Lock()
	if sp.hubUpdating || (target == routerName && sp.routerDeliveryBlockedLocked()) {
		sp.mu.Unlock()
		return
	}
	var targetWorker *Worker
	var prevBase workerTurnBaseline
	if target != routerName {
		w := sp.activeWorkerForRefLocked(ref)
		if !sp.workerDeliveryCurrentLocked(target, ref, w) {
			sp.mu.Unlock()
			return
		}
		targetWorker = cloneWorker(w)
		prevBase = sp.workerBaseline[target]
	}
	filtered := make([]*Trigger, 0, len(list))
	seenID := make(map[string]bool, len(list))
	for _, t := range list {
		if t == nil {
			continue
		}
		if t.ID != "" {
			if seenID[t.ID] {
				continue
			}
			seenID[t.ID] = true
		}
		if t.Status != "" && t.Status != "queued" {
			continue
		}
		if len(t.Targets) > 0 && !contains(t.Targets, target) {
			continue
		}
		if target != routerName && (!workerTargetMatches(t, targetWorker) || sp.workerQueueDelivering[queueTarget{t, target}] > 0) {
			continue // another run's, or on its way from the tick or from send --interrupt
		}
		if target == routerName && sp.isChatDeleteHeldLocked(t, sp.now()) {
			continue
		}
		if target == routerName && t.ID != "" {
			if sp.routerDelivering[t.ID] || sp.isRouterTriggerHandledLocked(t.ID) {
				continue
			}
		}
		filtered = append(filtered, t)
	}
	list = filtered
	if len(list) == 0 {
		sp.mu.Unlock()
		return
	}
	sp.hubDeliveries++
	defer sp.finishHubDelivery()
	fresh := target == routerName && sp.routerFresh
	words := sp.st.Settings.ReplyChars
	promptList := list
	var routerPane, routerKind, routerSession, routerDir string
	var wasMidTurn bool
	var freshRouterTurnBoundary bool
	var deliverAfterEntryNum int64
	var reservedRouterIDs []string
	var meter routerMeter
	var reuseHints map[int]routerReuseCandidate
	if target == routerName {
		if n := len(sp.st.Entries); n > 0 && sp.st.Entries[n-1] != nil {
			deliverAfterEntryNum = idNum(sp.st.Entries[n-1].ID)
		}
		if sp.routerDelivering == nil {
			sp.routerDelivering = map[string]bool{}
		}
		promptList = make([]*Trigger, len(list))
		for i, t := range list {
			if t.ID != "" {
				sp.routerDelivering[t.ID] = true
				reservedRouterIDs = append(reservedRouterIDs, t.ID)
			}
			cp := *t
			if cleanTopic(cp.Topic) == "" {
				if tp := sp.workerTopicForTriggerLocked(&cp); tp != "" {
					cp.Topic = tp
				}
			}
			if state := sp.oneShotReportStateLocked(&cp); state != "" {
				cp.Meta = cloneStringMap(cp.Meta)
				cp.Meta[triggerMetaOneShotState] = state
			}
			if tok := strings.TrimSpace(cp.ApprovalToken); tok != "" && (cp.Meta == nil || cp.Meta[triggerMetaApprovalAction] == "") {
				if rec := sp.lookupApprovalTokenLocked(tok); rec != nil {
					cp.Meta = cloneStringMap(cp.Meta)
					setApprovalMetaOnTrigger(&cp, rec.Action, rec.Target, rec.PayloadSHA256)
				}
			}
			promptList[i] = &cp
		}
		routerDir = sp.routerDir()
		routerKind = sp.effectiveRouterSettingsLocked().RouterKind
		routerPane = sp.routerWorkingPane
		if live != nil {
			if live.Pane != "" {
				routerPane = live.Pane
			}
			if live.Kind != "" {
				routerKind = live.Kind
			}
			routerSession = live.Session
			wasMidTurn = (live.Status == "working" || sp.routerNudgeGraceActiveLocked()) && !routerStale
			freshRouterTurnBoundary = !wasMidTurn && routerAtIdleBoundary(live.Status, routerStale)
		}
		routerKind = normalizeRouterLiveKind(routerKind)
		meter = sp.snapshotRouterMeterLocked(fresh)
		reuseHints = sp.snapshotRouterReuseCandidatesLocked(promptList, sp.now())
	} else {
		if sp.workerQueueDelivering == nil {
			sp.workerQueueDelivering = make(map[queueTarget]int)
		}
		promptList = make([]*Trigger, 0, len(list))
		for _, t := range list {
			cp := *t
			sp.workerQueueDelivering[queueTarget{t, target}]++
			cp.Targets = slices.Clone(t.Targets)
			promptList = append(promptList, &cp)
		}
		// Keep reservations through the prompt RPC, even if a stop changes the batch.
		defer func(reserved []*Trigger) {
			sp.mu.Lock()
			defer sp.mu.Unlock()
			for _, t := range reserved {
				key := queueTarget{t, target}
				if sp.workerQueueDelivering[key]--; sp.workerQueueDelivering[key] == 0 {
					delete(sp.workerQueueDelivering, key)
				}
			}
		}(slices.Clone(list))
	}
	sp.mu.Unlock()
	if len(reservedRouterIDs) > 0 {
		defer func() {
			sp.mu.Lock()
			for _, id := range reservedRouterIDs {
				delete(sp.routerDelivering, id)
			}
			if len(sp.routerDelivering) == 0 {
				sp.notifyPendingUpdateWakeLocked()
			}
			sp.mu.Unlock()
		}()
	}

	preRouterUserCnt := 0
	if target == routerName {
		sp.resolveRouterReuseCandidateMachines(reuseHints)
		snap := sp.readRouterTranscriptSnapBounded(ctx, sp.s, routerKind, routerSession, routerPane, routerDir)
		preRouterUserCnt = snap.userCount
		if fresh {
			meter.Turn = 1
		} else if snap.hasTranscript && snap.userCountExact {
			meter.Turn = snap.userCount + 1
		}
	}
	var preBase workerTurnBaseline
	if targetWorker != nil {
		preBase = sp.captureLocalWorkerBaselineBounded(ctx, targetWorker)
		if preBase.lastTurnID == "" && prevBase.lastTurnID != "" {
			preBase.lastTurnID = prevBase.lastTurnID
		}
		if preBase.lastAssistantAt == 0 && prevBase.lastAssistantAt > 0 {
			preBase.lastAssistantAt = prevBase.lastAssistantAt
		}
		if preBase.lastActivityAt == 0 && prevBase.lastActivityAt > 0 {
			preBase.lastActivityAt = prevBase.lastActivityAt
		}
		if preBase.msgCount == 0 && prevBase.msgCount > 0 {
			preBase.msgCount = prevBase.msgCount
		}
		if preBase.rawAssistantCount == 0 && prevBase.rawAssistantCount > 0 {
			preBase.rawAssistantCount = prevBase.rawAssistantCount
		}
	}

	preamble := ""
	if fresh {
		preamble = sp.sessionStart()
	}
	bin := sp.binForTarget(target)
	prompt := formatDeliverPromptWithHints(target, fresh, preamble, words, bin, promptList, meter, wasMidTurn, reuseHints)

	var (
		preInstructionsGuard    *instructionsGuardSnapshot
		preInstructionsGuardGen uint64
	)
	if target == routerName {
		// Before starting a fresh turn or letting a mid-turn human message disarm
		// an active pure-external guard, verify & restore any prior external tamper.
		var prevGuard *instructionsGuardSnapshot
		sp.mu.Lock()
		preInstructionsGuardGen = sp.instructionsGuardGen
		if (sp.routerAskedAt.IsZero() || (freshRouterTurnBoundary && len(sp.routerPendingAck) == 0) || !isPureExternalUntrustedBatch(list)) && sp.routerInstructionsGuard != nil {
			prevGuard = sp.takeInstructionsGuardLocked()
		}
		sp.mu.Unlock()
		sp.enforceInstructionsGuard(prevGuard)
		if isPureExternalUntrustedBatch(list) {
			preInstructionsGuard = sp.captureInstructionsGuardSnapshot(list, sp.now())
		}
	}

	routerDelivery := routerDeliveryAttempt{
		PaneID: strings.TrimSpace(routerPane), Kind: routerKind, Session: strings.TrimSpace(routerSession),
		PreUserCnt: preRouterUserCnt, Triggers: reservedRouterIDs, DeliverAfter: deliverAfterEntryNum,
	}
	if len(reservedRouterIDs) > 0 {
		routerDelivery.At = sp.now()
		sp.mu.Lock()
		routerDelivery.NewTurn = freshRouterTurnBoundary && len(sp.routerPendingAck) == 0
		attempt := routerDelivery
		sp.routerInterruptedDelivery = &attempt
		sp.saveActiveTurnCheckpointLocked()
		sp.mu.Unlock()
		if err := sp.flushErr(); err != nil {
			// Prompt has not been sent. Leave the triggers queued and clear the
			// preparation in memory so the next flush can persist the queue.
			sp.mu.Lock()
			sp.routerInterruptedDelivery = nil
			sp.saveActiveTurnCheckpointLocked()
			sp.mu.Unlock()
			return
		}
	}

	pctx, pcancel := sp.deliveryPromptContext(ctx)
	defer pcancel()

	promptTarget := target
	if live != nil {
		promptTarget = firstNonEmpty(live.Pane, target)
	}
	if target != routerName {
		sp.mu.Lock()
		current := sp.workerDeliveryCurrentLocked(target, ref, sp.activeWorkerForRefLocked(ref))
		sp.mu.Unlock()
		if !current {
			return
		}
		promptTarget = firstNonEmpty(ref.paneID, promptTarget)
	}
	dialogPane := routerPane
	dialogKind := routerKind
	if target != routerName {
		dialogPane = ref.paneID
		if dialogPane == "" && live != nil {
			dialogPane = live.Pane
		}
		if live != nil && live.Kind != "" {
			dialogKind = live.Kind
		} else if targetWorker != nil {
			dialogKind = targetWorker.Kind
		}
	}
	var err error
	if isNativeBypassCheckedKind(dialogKind) && dialogPane != "" && sp.nativePaneUnready(pctx, dialogPane) {
		err = &HerdrError{Code: "agent_blocked", Message: "agent is showing a question or still starting"}
	} else {
		err = sp.s.herdr.Prompt(pctx, promptTarget, prompt)
	}
	var he *HerdrError
	directRouterPrompt := false
	if err != nil && target == routerName && errors.As(err, &he) && isAgentBlockedWorkingErr(he) {
		if pane, stale := sp.routerStalePane(); stale && pane != "" {
			directRouterPrompt = true
			directPrompt := prompt
			if wasMidTurn {
				directPrompt = formatDeliverPromptWithHints(target, fresh, preamble, words, bin, promptList, meter, false, reuseHints)
			}
			if err2 := sp.s.herdr.PromptPaneDirect(pctx, pane, directPrompt); err2 == nil {
				log.Printf("deliver to %s: recovered from stale working status on %s via direct dispatch", target, pane)
				prompt = directPrompt
				routerPane = pane
				wasMidTurn = false
				freshRouterTurnBoundary = true
				err = nil
			} else {
				err = err2
			}
		}
	} else if err != nil && target != routerName && errors.As(err, &he) && (isAgentBlockedWorkingErr(he) || he.Code == "agent_not_ready") {
		if pane, stale := sp.workerStalePane(target); stale && pane != "" && (pane == ref.paneID || ref.paneID == "") && sp.workerRefCurrent(ref) {
			if err2 := sp.s.herdr.PromptPaneDirect(pctx, pane, prompt); err2 == nil {
				log.Printf("deliver to %s: recovered from stale working status on %s via direct dispatch", target, pane)
				err = nil
			} else {
				err = err2
			}
		}
	}
	if target == routerName {
		// Keep the reservation through the post-send SQLite commit. An
		// interrupted commit leaves the recorded attempt for recovery.
		defer func() {
			if sp.flushErr() == nil && err == nil && slices.ContainsFunc(list, isPriorityTrigger) {
				sp.tickStats.priorityDeliveries.Add(1)
			}
		}()
	}
	if err != nil {
		if target == routerName {
			sp.mu.Lock()
			// A transport failure can occur after Prompt was accepted.
			// Leave its attempt for reconciliation on the next tick.
			if !directRouterPrompt && errors.As(err, &he) {
				sp.routerInterruptedDelivery = nil
				sp.saveActiveTurnCheckpointLocked()
			}
			sp.mu.Unlock()
		}
		if !errors.As(err, &he) || (he.Code != "agent_blocked" && he.Code != "agent_not_ready") {
			log.Printf("deliver to %s: %v", target, err)
		}
		return
	}
	consumeHandoffAfterUnlock := false
	defer func() {
		if consumeHandoffAfterUnlock {
			sp.consumeHandoffFile()
		}
	}()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if target == routerName {
		now := sp.now()
		routerDelivery.At = now
		routerDelivery.PaneID = strings.TrimSpace(routerPane)
		routerDelivery.NewTurn = freshRouterTurnBoundary && len(sp.routerPendingAck) == 0
		if fresh {
			sp.clearRouterFreshLocked()
			consumeHandoffAfterUnlock = true
		}
		startNewTurn := sp.recordRouterDeliveryLocked(list, &routerDelivery, sp.messageHistoryLocked())
		sp.updateInstructionsGuardLocked(list, startNewTurn, preInstructionsGuard, preInstructionsGuardGen)
		deliveredIDs := routerDelivery.Triggers
		sp.recordRouterPromptLocked(prompt)
		sp.routerAckSeq++
		sp.routerPendingAck = append(sp.routerPendingAck, pendingRouterDelivery{
			Seq:         sp.routerAckSeq,
			DeliveredAt: now,
			PaneID:      routerPane,
			Kind:        routerKind,
			Session:     routerSession,
			Prompt:      prompt,
			TriggerIDs:  append([]string(nil), deliveredIDs...),
			PreUserCnt:  preRouterUserCnt,
			WasMidTurn:  wasMidTurn,
		})
		log.Printf("router delivered: triggers=%v pane=%s mid_turn=%v pre_user=%d", deliveredIDs, routerPane, wasMidTurn, preRouterUserCnt)
	}
	if target != routerName {
		w := sp.activeWorkerForRefLocked(ref)
		if w == nil && ref.generation != 0 {
			// This prompt was accepted before its completion could be recorded.
			// Consume its queue targets on the same binding, even if Stop
			// overlaps the RPC and later rolls back.
			if sp.workerForBindingLocked(ref) != nil {
				for _, t := range list {
					if t.Status == "queued" && contains(t.Targets, target) {
						if t.Source == "timer" {
							sp.markTimerRunDispatchedLocked(t, target, firstLine(t.Text), sp.now())
						}
						removeTriggerTarget(t, target)
					}
				}
				sp.changedLocked()
			}
			return
		}
		if !sp.workerDeliveryCurrentLocked(target, ref, w) {
			return
		}
		// A concurrent stop or startup failure may have cancelled queued work
		// while the prompt RPC was in flight. Keep that terminal state.
		list = slices.DeleteFunc(list, func(t *Trigger) bool { return t.Status == "ignored" })
		if len(list) == 0 {
			return
		}
		now := sp.now()
		if w != nil && !sp.transitionWorkerPromptLocked(w, workerTransitionPromptDelivered, now) {
			return
		}
		sp.initWorkerRetryMapsLocked()
		if w == nil {
			sp.workerPromptAt[target], sp.workerTurnAt[target] = now, now
		}
		preBase.deliveredAt = now
		preBase.resumed = false
		sp.workerBaseline[target] = preBase
		deliveredIDs := make([]string, 0, len(list))
		for _, t := range list {
			if t != nil && t.ID != "" {
				deliveredIDs = append(deliveredIDs, t.ID)
				if t.Source == "timer" {
					sp.markTimerRunDispatchedLocked(t, target, firstLine(t.Text), now)
				}
			}
		}
		sp.recordWorkerPromptLocked(target, prompt)
		sp.workerPendingAck[target] = pendingWorkerDelivery{
			deliveredAt: now,
			prompt:      prompt,
			paneID:      ref.paneID,
			preUserCnt:  preBase.userCount,
			triggerIDs:  deliveredIDs,
		}
	}
	for _, t := range list {
		removeTriggerTarget(t, target)
	}
	if target == routerName {
		sp.routerInterruptedDelivery = nil
		sp.saveActiveTurnCheckpointLocked()
	}
	sp.changedLocked()
}

func (sp *Super) workerDeliveryCurrentLocked(target string, ref workerRef, w *Worker) bool {
	if ref.generation == 0 {
		// Explicit timer targets may address a live agent outside Workers.
		return sp.st.Workers[target] == nil
	}
	return w != nil
}

func (sp *Super) routerDeliveryBlockedLocked() bool {
	restoring := sp.routerRestoredTurn != nil && (!sp.routerRestoredTurn.hotRestart || len(sp.routerPendingAck) > 0)
	return sp.handoverBusyLocked() || sp.routerOverlappedClosings > 0 || sp.dream != nil || restoring ||
		sp.routerInterruptedDelivery != nil || sp.routerNudgeInFlight != nil || len(sp.routerDelivering) > 0
}

func (sp *Super) clearRouterFreshLocked() {
	sp.routerFresh = false
	sp.routerPrevUnflushed = nil
	sp.setLastHandoverSessionLocked("")
	sp.resetRouterBaselineLocked(true)
	if c := sp.routerCanonicalLocked(); c != nil && c.Fresh {
		next := *c
		next.Fresh = false
		sp.setRouterCanonicalLocked(&next)
	}
}

func (sp *Super) recordRouterDeliveryLocked(list []*Trigger, delivery *routerDeliveryAttempt, history messageHistory) bool {
	sp.cancelRouterRetryLocked()
	sp.routerStaleWorking = false
	sp.routerIdleScreen = screenMark{}
	sp.routerIdleSince = time.Time{}
	sp.routerWorkingSince = delivery.At
	deliveredIDs := delivery.Triggers
	hasChat := false
	for _, t := range list {
		if t.Source == "chat" {
			hasChat = true
			break
		}
	}
	if hasChat {
		sp.routerSilentAck = nil
		sp.clearMissedForTriggersWithHistoryLocked(deliveredIDs, history)
	}
	sp.routerRestoredTurn = nil
	startNewTurn := sp.routerAskedAt.IsZero() || delivery.NewTurn
	if startNewTurn {
		sp.routerAskedAt = delivery.At // a message mid-turn keeps the turn's start
		sp.routerAskedChat = hasChat
		sp.routerTurnTriggers = nil
		sp.routerTurnDeliverAfter = make(map[string]int64, len(deliveredIDs))
		sp.routerTurnPane = delivery.PaneID
		sp.routerTurnSession = delivery.Session
		sp.routerTurnPreUserCnt = delivery.PreUserCnt
		sp.resetRouterWatchdogLocked()
	} else {
		sp.routerAskedChat = sp.routerAskedChat || hasChat
		sp.routerTurnPane = firstNonEmpty(delivery.PaneID, sp.routerTurnPane)
		sp.routerTurnSession = firstNonEmpty(delivery.Session, sp.routerTurnSession)
		if sp.routerTurnDeliverAfter == nil {
			sp.routerTurnDeliverAfter = make(map[string]int64, len(deliveredIDs))
		}
	}
	sp.routerTurnTriggers = append(sp.routerTurnTriggers, deliveredIDs...)
	if len(sp.routerTurnTriggers) > 40 {
		sp.routerTurnTriggers = append([]string(nil), sp.routerTurnTriggers[len(sp.routerTurnTriggers)-40:]...)
	}
	for _, id := range deliveredIDs {
		sp.routerTurnDeliverAfter[id] = delivery.DeliverAfter
	}
	return startNewTurn
}

func removeTriggerTarget(t *Trigger, target string) {
	t.Targets = remove(t.Targets, target)
	if len(t.Targets) == 0 {
		t.Status = "delivered"
	}
}

func remove(list []string, v string) []string {
	out := list[:0:0]
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

func indent(s, p string) string {
	return p + strings.ReplaceAll(s, "\n", "\n"+p)
}

package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// ---------------------------------------------------------------- router

func (sp *Super) routerDir() string { return filepath.Join(sp.dir, "router") }

// startRouterAgent starts the router's agent as plan has it in a new pane, on
// session if any. name is routerName, or a temporary one while the router it
// replaces is still closing. Claude Code gets Calico's status line: its report
// of the window is what resolveRouterWindow goes by.
func (sp *Super) startRouterAgent(ctx context.Context, name, rkind string, plan routerLaunchPlan, session string) (paneID, wsID string, err error) {
	ctx = withoutAutoMemory(ctx)
	argv := plan.argv(rkind, session)
	if p := sp.s.localStandalonePlugin(rkind); p != nil && p.Protocol == "tui" {
		if err := sp.s.agentMissing("", p.ID); err != nil {
			return "", "", err
		}
		ov := applyTUIPluginEnv(p.toLaunchOverride(), p, plan.run[0], plan.run[1], !plan.config.AskPermissions)
		return sp.s.startCustomCommandAgentWithPrompt(ctx, "", p.ID, ov, name, sp.routerDir(), routerLabel, argv, "")
	}
	paneID, wsID, _, err = sp.s.startAgentWithAnchor(ctx, "", rkind, name, sp.routerDir(), routerLabel, argv, "", startAgentAnchor{statusLine: true})
	return paneID, wsID, err
}

func (sp *Super) ensureRouter(ctx context.Context) {
	sp.ensureRouterOpts(ctx, false)
}

func (sp *Super) ensureRouterOpts(ctx context.Context, silent bool) {
	sp.ensureRouterLaunch(ctx, silent, nil, nil, false, false)
}

func (sp *Super) ensureRouterLaunch(ctx context.Context, silent bool, closeDone <-chan struct{}, closeClean *atomic.Bool, skipStaleClose, ownsBarrier bool) bool {
	if sp.s == nil || sp.s.herdr == nil {
		return false
	}
	sp.mu.Lock()
	if sp.routerLaunching || sp.hubUpdating || sp.routerNetRebuildPendingLocked() || time.Since(sp.routerLaunchAt) < 45*time.Second {
		sp.mu.Unlock()
		return false
	}
	// Do not auto-respawn every 45s while paused on an underlying CLI auth
	// failure: wait for explicit retry, engine switch, or a fresh message.
	if sp.routerErr != nil && sp.routerErr.Code == "auth" {
		sp.mu.Unlock()
		return false
	}
	sp.routerLaunching, sp.routerLaunchAt = true, time.Now()
	launchName := routerName
	if closeDone != nil {
		// Launch under a unique temporary name while the previous router
		// workspace is still closing in Herdr so agent.start / agent.rename
		// never collide with "calico" (agent_name_taken), then atomically
		// rename to routerName after closeDone completes.
		sp.routerLaunchSeq++
		launchName = fmt.Sprintf("%s-next-%d", routerName, sp.routerLaunchSeq)
	}
	eff := sp.effectiveRouterSettingsLocked()
	kind := eff.RouterKind
	plan := sp.routerLaunchPlanFor(eff)
	var lost *routerCanonicalState
	if !ownsBarrier { // else it replaces the router that is still closing
		lost = sp.lostRouterLocked()
	}
	sp.setRouterRun(plan.run)
	sp.setRouterLaunch(plan.config)
	sp.changedLocked()
	sp.mu.Unlock()

	go func() {
		defer sp.finishRouterLaunchWithBarrier(ownsBarrier)
		waitOldClosed := func() {
			if closeDone == nil {
				return
			}
			select {
			case <-closeDone:
			case <-time.After(10 * time.Second):
				log.Printf("router overlapped close wait timed out")
			}
		}
		rkind := kinds[kind]
		if rkind == "" {
			rkind = kind
		}
		resume, abort := sp.planRouterWake(context.Background(), lost, rkind)
		if abort {
			return
		}
		if !skipStaleClose {
			sp.closeStaleRouterWorkspaces(context.Background())
			sp.s.herdr.ForgetName(routerName)
		}
		if err := sp.writeRouterFiles(); err != nil {
			log.Printf("router files: %v", err)
		}
		if closeDone != nil && closeClean != nil {
			select {
			case <-closeDone:
				if closeClean.Load() {
					// Previous router workspaces already finished closing cleanly
					// before launch started; boot directly under canonical
					// routerName so no post-start agent.rename is needed.
					launchName = routerName
				}
			default:
			}
		}
		var paneID, wsID string
		var err error
		if resume != "" {
			var failed bool
			if paneID, failed, err = sp.tryResumeRouter(lost, rkind, plan, resume); failed {
				// Spent: a router that showed up meanwhile wins, else start fresh.
				if resume, abort = sp.planRouterWake(context.Background(), lost, rkind); abort {
					return
				}
			}
		}
		lctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if resume == "" {
			sp.routerReadsFresh()
			paneID, wsID, err = sp.startRouterAgent(lctx, launchName, rkind, plan, "")
		}
		// Single-writer barrier: NEVER rename or expose the fresh router for
		// Turn-1 delivery before the previous router workspace has fully closed.
		waitOldClosed()
		cleanupLeakedWorkspace := func() {
			if wsID != "" {
				cctx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
				if cerr := sp.s.herdr.Call(cctx, "workspace.close", map[string]any{"workspace_id": wsID}, nil); cerr != nil && !isHerdrNotFoundErr(cerr) {
					log.Printf("router launch cleanup workspace %s: %v", wsID, cerr)
				}
				ccancel()
			} else if paneID != "" {
				sp.closeRouterWorkspaces(context.Background(), paneID)
			}
			if paneID != "" {
				sp.s.herdr.ForgetPane(paneID)
			}
			if launchName != "" {
				sp.s.herdr.ForgetName(launchName)
			}
		}
		var authErr *CLIAuthRequiredError
		var he *HerdrError
		if errors.As(err, &authErr) {
			cleanupLeakedWorkspace()
			sp.mu.Lock()
			sp.recordRouterCLIAuthLocked(kind, authErr.Reason)
			sp.mu.Unlock()
			log.Printf("router launch paused: underlying %s CLI not signed in (rule=%s)", kind, firstNonEmpty(authErr.Rule, classifyCLIAuthRule(authErr.Reason)))
			return
		}
		routerAuthPending := false
		if err != nil && errors.As(err, &he) && he.Code == "agent_not_ready" && paneID != "" {
			rctx, rcancel := context.WithTimeout(context.Background(), 3*time.Second)
			rr, rerr := sp.s.herdr.Read(rctx, paneID, "detection", "text", 0)
			rcancel()
			if rerr == nil {
				if wall, ok := detectCLIAuthWallEx(rr.Text, sp.routerScreenOptions(lctx, paneID, rr.Text)); ok {
					if sp.confirmAuthWall(routerName, paneID, wall, sp.now()) {
						cleanupLeakedWorkspace()
						sp.mu.Lock()
						sp.recordRouterCLIAuthLocked(kind, wall.Reason)
						sp.mu.Unlock()
						log.Printf("router launch paused on agent_not_ready auth wall (%s, rule=%s)", kind, firstNonEmpty(wall.Rule, classifyCLIAuthRule(wall.Reason)))
						return
					}
					routerAuthPending = true
				} else {
					sp.clearAuthWallPending(routerName)
				}
			}
		}
		he = nil
		if err != nil && !(errors.As(err, &he) && he.Code == "agent_not_ready") {
			cleanupLeakedWorkspace()
			sp.mu.Lock()
			if isHerdrUnavailableErr(err) {
				// Transient herdr restart: retry soon instead of burning the full 45s cooldown.
				sp.routerLaunchAt = time.Now().Add(-40 * time.Second)
				sp.herdrWasDown = true
				sp.mu.Unlock()
				log.Printf("router launch deferred while herdr unavailable: %v", err)
				return
			}
			msg := "Calico 启动失败：" + err.Error()
			if strings.Contains(err.Error(), "没装") {
				msg += "。装上它，或在 自动化 → 设置 → Calico 自己 里换一个 agent"
			}
			sp.routerErr = classifyRouterError(kind, msg, 0)
			sp.addEntryLocked("event", mainThread, msg, routerName, "error")
			sp.mu.Unlock()
			return
		}
		if paneID != "" && launchName != routerName {
			if rerr := sp.renameLaunchedRouterToCanonical(lctx, paneID, wsID, launchName); rerr != nil {
				cleanupLeakedWorkspace()
				sp.mu.Lock()
				if isHerdrUnavailableErr(rerr) {
					sp.routerLaunchAt = time.Now().Add(-40 * time.Second)
					sp.herdrWasDown = true
					sp.mu.Unlock()
					log.Printf("router canonical rename deferred while herdr unavailable: %v", rerr)
					return
				}
				msg := "Calico 启动失败：" + rerr.Error()
				sp.routerErr = classifyRouterError(kind, msg, 0)
				sp.addEntryLocked("event", mainThread, msg, routerName, "error")
				sp.mu.Unlock()
				return
			}
		}
		explicitSess := resume
		var launchWin contextWindowSpec
		var launchWinFromProc bool
		var started time.Time
		if paneID != "" && sp.s != nil {
			started, _ = sp.s.startedAt(paneID) // not under sp.mu: it may take it
			if explicitSess == "" {
				explicitSess = sp.s.boundSessionFor(rkind, paneID)
			}
			he = nil
			if err == nil || (errors.As(err, &he) && he.Code == "agent_not_ready") {
				launchWin, launchWinFromProc = sp.resolveLaunchedRouterWindow(lctx, paneID, rkind, eff)
			}
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if paneID == "" || sp.routerTurnPane != paneID { // else a message went in meanwhile (routerResumeSettle): its turn is on
			sp.resetRouterTurnStateLocked()
			sp.routerLastPrompts = nil
		}
		// A resumed session keeps its context: no Session start, no startup baseline.
		sp.resetRouterBaselineLocked(resume == "")
		sp.routerErr = nil
		sp.routerNeedsNetRebuild = false
		sp.routerFresh = resume == ""
		if !routerAuthPending {
			delete(sp.authWallPending, routerName)
		}
		sp.routerWasAlive = true
		if paneID != "" {
			now := sp.now()
			persistedWin := launchWin
			if err != nil && !launchWinFromProc {
				persistedWin = contextWindowSpec{}
			}
			sp.recordCanonicalRouterLaunchWithWindowLocked(paneID, rkind, explicitSess, persistedWin, started, now)
			if resume != "" {
				sp.markRouterResumedLocked(now)
			}
			if launchWinFromProc && launchWin.effectiveWindow() > 0 {
				sp.routerWindowProbe = &routerWindowProbeCache{
					paneID:  paneID,
					session: explicitSess,
					at:      now,
					found:   true,
					spec:    launchWin,
				}
			}
			if !eff.AskPermissions {
				if sp.bypassVerified == nil {
					sp.bypassVerified = map[string]bool{}
				}
				sp.bypassVerified[paneID] = true
				delete(sp.bypassVerifiedPID, paneID)
				if sp.bypassCheckedAt == nil {
					sp.bypassCheckedAt = map[string]time.Time{}
				}
				sp.bypassCheckedAt[paneID] = now
			}
		}
		if resume != "" {
			sp.addEntryLocked("event", mainThread, "Calico 已恢复上次的会话（"+kind+"）", routerName, "info")
			log.Printf("router resumed lost session (%s, session=%s, pane=%s)", kind, resume, paneID)
		} else if !silent {
			sp.addEntryLocked("event", mainThread, "Calico 已唤醒（"+kind+"）", routerName, "info")
		} else {
			sp.changedLocked()
			log.Printf("router woken silently (%s, pane=%s)", kind, paneID)
		}
	}()
	return true
}

const (
	defaultRouterRenamePollInterval         = 150 * time.Millisecond
	defaultRouterRenameLaunchPendingTimeout = 65 * time.Second
	maxRouterRenameNameTakenAttempts        = 6
)

func (sp *Super) routerRenameTimings() (pollInterval, launchPendingTimeout time.Duration) {
	pollInterval = defaultRouterRenamePollInterval
	launchPendingTimeout = defaultRouterRenameLaunchPendingTimeout
	if sp == nil {
		return pollInterval, launchPendingTimeout
	}
	sp.mu.Lock()
	if sp.routerRenamePoll > 0 {
		pollInterval = sp.routerRenamePoll
	}
	if sp.routerRenamePendingMax > 0 {
		launchPendingTimeout = sp.routerRenamePendingMax
	}
	sp.mu.Unlock()
	return pollInterval, launchPendingTimeout
}

// waitRouterLaunchPendingCleared polls read-only agent.get while Herdr reports
// launch_pending=true on paneID so renameLaunchedRouterToCanonical waits for
// startup to settle before issuing agent.rename. Non-availability RPC errors
// fall through to agent.rename so Herdr returns the authoritative error.
func (sp *Super) waitRouterLaunchPendingCleared(ctx context.Context, paneID string, deadline time.Time, pollInterval time.Duration) error {
	for {
		var info struct {
			Agent struct {
				LaunchPending bool `json:"launch_pending"`
			} `json:"agent"`
		}
		gctx, gcancel := context.WithTimeout(ctx, 5*time.Second)
		err := sp.s.herdr.Call(gctx, "agent.get", map[string]any{"target": paneID}, &info)
		gcancel()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if isHerdrUnavailableErr(err) {
				return err
			}
			return nil
		}
		if !info.Agent.LaunchPending || !time.Now().Before(deadline) {
			return nil
		}
		wait := pollInterval
		if rem := time.Until(deadline); rem < wait {
			wait = rem
		}
		if wait <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
}

// renameLaunchedRouterToCanonical atomically promotes a freshly launched
// temporary router pane (calico-next-<n>) to the canonical routerName once
// old router workspace teardown has finished. If Herdr still marks startup as
// pending (launch_pending / agent_launch_pending), it waits cleanly for startup
// to settle before retrying. On transient agent_name_taken (e.g. a lingering
// stale router workspace), it closes other local router workspaces (never wsID)
// and retries briefly before failing.
func (sp *Super) renameLaunchedRouterToCanonical(ctx context.Context, paneID, wsID, tempName string) error {
	if sp == nil || sp.s == nil || sp.s.herdr == nil || paneID == "" {
		return nil
	}
	pollInterval, launchPendingTimeout := sp.routerRenameTimings()
	launchPendingDeadline := time.Now().Add(launchPendingTimeout)

	if err := sp.waitRouterLaunchPendingCleared(ctx, paneID, launchPendingDeadline, pollInterval); err != nil {
		return err
	}

	nameTakenAttempts := 0
	for {
		rctx, rcancel := context.WithTimeout(ctx, 5*time.Second)
		err := sp.s.herdr.Call(rctx, "agent.rename", map[string]any{"target": paneID, "name": routerName}, nil)
		rcancel()
		if err == nil {
			sp.s.herdr.ForgetName(tempName)
			sp.s.herdr.Remember(paneID, routerName)
			sp.s.setObservedPaneName(paneID, routerName)
			return nil
		}
		var he *HerdrError
		if !errors.As(err, &he) {
			return err
		}
		switch he.Code {
		case "agent_launch_pending":
			if !time.Now().Before(launchPendingDeadline) {
				return err
			}
			wait := pollInterval
			if rem := time.Until(launchPendingDeadline); rem < wait {
				wait = rem
			}
			if wait > 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(wait):
				}
			}
			if werr := sp.waitRouterLaunchPendingCleared(ctx, paneID, launchPendingDeadline, pollInterval); werr != nil {
				return werr
			}
		case "agent_name_taken":
			if nameTakenAttempts >= maxRouterRenameNameTakenAttempts-1 {
				return err
			}
			if nameTakenAttempts == 0 || nameTakenAttempts == 2 {
				cctx, ccancel := context.WithTimeout(context.Background(), 4*time.Second)
				if wss, werr := sp.s.herdr.workspacesOnMachine(cctx, ""); werr == nil {
					for _, ws := range wss {
						if _, m := split(ws.ID); ws.Label == routerLabel && m == "" && ws.ID != wsID {
							_ = sp.s.herdr.Call(cctx, "workspace.close", map[string]any{"workspace_id": ws.ID}, nil)
						}
					}
				}
				ccancel()
			}
			nameTakenAttempts++
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(pollInterval):
			}
		default:
			return err
		}
	}
}

func (sp *Super) finishRouterLaunch() {
	sp.finishRouterLaunchWithBarrier(false)
}

func (sp *Super) finishRouterLaunchWithBarrier(ownsBarrier bool) {
	var queuedRestart bool
	var queuedSilent bool
	sp.mu.Lock()
	sp.routerLaunching = false
	if ownsBarrier && sp.routerOverlappedClosings > 0 {
		sp.routerOverlappedClosings--
	}
	if sp.routerRestartQueued && !sp.hubUpdating {
		queuedRestart = true
		queuedSilent = sp.routerRestartQueuedSilent
		sp.routerRestartQueued = false
		sp.routerRestartQueuedSilent = false
		// Hold the single-writer barrier continuously across handoff to the
		// queued restart so no Turn-1 delivery slips through in between.
		sp.routerOverlappedClosings++
	}
	sp.notifyPendingUpdateWakeLocked()
	sp.mu.Unlock()
	if queuedRestart {
		go func(silent bool) {
			defer func() {
				sp.mu.Lock()
				if sp.routerOverlappedClosings > 0 {
					sp.routerOverlappedClosings--
				}
				sp.notifyPendingUpdateWakeLocked()
				sp.mu.Unlock()
				sp.wakeRouterLoop()
			}()
			rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer rcancel()
			if err := sp.restartRouter(rctx, silent, false); err != nil {
				log.Printf("queued router restart: %v", err)
			}
		}(queuedSilent)
		return
	}
	sp.wakeRouterLoop()
}

func (sp *Super) routerIsOverlappedClosing() bool {
	if sp == nil {
		return false
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.routerOverlappedClosings > 0
}

// recordRouterCLIAuthLocked records an underlying CLI sign-in block, posts a
// single deduplicated plain-language notice in chat:main, and keeps queued
// messages intact until the user signs in and retries or switches engines.
func (sp *Super) recordRouterCLIAuthLocked(kind, detail string) {
	sp.blockRouterTurnLocked(detail)
	sp.routerErr = newCLIAuthRouterError(sp.routerAuthKindLocked(kind), detail)
	sp.noteRouterCLIAuthLocked()
}

func (sp *Super) routerAuthKindLocked(kind string) string {
	eff := sp.effectiveRouterSettingsLocked()
	if kind == "" {
		kind = eff.RouterKind
	}
	if expected := sp.routerExpectedLiveKindLocked(kind, eff); expected != "" {
		if _, isBuiltin := kinds[expected]; isBuiltin {
			kind = expected
		}
	}
	return kind
}

// blockRouterTurnLocked ends the router's turn with its messages kept for its
// next process (resetRouterForRestartLocked).
func (sp *Super) blockRouterTurnLocked(detail string) {
	ids := slices.Clone(sp.routerTurnTriggers)
	for _, ack := range sp.routerPendingAck {
		ids = append(ids, ack.TriggerIDs...)
	}
	if len(ids) > 0 {
		sp.recordBlockedTriggersLocked(ids)
		sp.settleRunningTimerTriggersLocked(ids, timerRunStatusFailed, firstLine(detail), sp.now())
	}
	sp.resetRouterTurnStateLocked()
	sp.routerLastPrompts = nil
	delete(sp.authWallPending, routerName)
}

// noteRouterCLIAuthLocked says so in the main chat, once in a while.
func (sp *Super) noteRouterCLIAuthLocked() {
	text := formatRouterCLIAuthNotice(sp.routerErr.Kind)
	dup := false
	for i := len(sp.st.Entries) - 1; i >= 0 && i >= len(sp.st.Entries)-6; i-- {
		if e := sp.st.Entries[i]; e.Role == "event" && e.Ref == routerName && e.Tone == "error" && e.Text == text && time.Since(e.At) < 10*time.Minute {
			dup = true
			break
		}
	}
	if !dup {
		e := sp.addEntryLocked("event", mainThread, text, routerName, "error")
		sp.pinEntryChannelLocked(e, sp.resolveTriggersIMChannelLocked(sp.routerBlockedTriggersLocked()))
		return
	}
	sp.changedLocked()
}

// clearRouterErrLocked: the router's process gives way to another. One held
// leaves it its turn; one waiting to try its turn again, the human's messages
// not answered yet and workers' reports, but no timer to run twice.
func (sp *Super) clearRouterErrLocked() {
	switch {
	case sp.routerHeldLocked():
		sp.blockRouterTurnLocked("")
	case sp.routerRetrying:
		ids := slices.Clone(sp.routerTurnTriggers)
		_, unanswered := sp.classifyChatTriggersLocked(ids, time.Time{}, sp.routerTurnDeliverAfter)
		keep := triggerIDSlice(unanswered)
		for _, id := range ids {
			if t := sp.st.trigger(id); t != nil && t.Source == "worker" {
				keep = append(keep, id)
			}
		}
		sp.recordBlockedTriggersLocked(keep)
		sp.settleRunningTimerTriggersLocked(ids, timerRunStatusFailed, "", sp.now())
		sp.resetRouterTurnStateLocked()
	}
	sp.routerErr = nil
}

// requeueBlockedLocked gives the messages of a turn cut off (blockRouterTurnLocked)
// to the router again.
func (sp *Super) requeueBlockedLocked() {
	sp.requeueTriggersForRouterLocked(sp.routerBlockedTriggersLocked())
	sp.clearBlockedTriggersLocked()
}

// holdRouterAuth: the router's screen reads as its CLI's sign-in page. It may
// be no such thing, so its process stays, its turn with it unless over (the
// turn ended there, or only waited to be tried again or for another engine). Nothing goes into it (routerHeld) till that page is gone,
// be it a dialog the human answered or a sign-in done there, or till the human
// has it started again (RetryRouter). A handover or a dream ends its session
// anyway: then it is closed.
func (sp *Super) holdRouterAuth(ctx context.Context, pane, kind string, wall cliAuthWall, over bool) {
	sp.mu.Lock()
	if sp.handoverBusyLocked() || sp.dream != nil {
		sp.mu.Unlock()
		sp.handleRouterAuthWall(ctx, pane, kind, wall)
		return
	}
	if over = over || sp.routerRetrying || sp.pendingEngineSwitch != nil; over {
		sp.blockRouterTurnLocked(wall.Reason)
	}
	e := newCLIAuthRouterError(sp.routerAuthKindLocked(kind), wall.Reason)
	e.Held, e.pane, e.over = true, pane, over
	sp.routerErr = e
	sp.noteRouterCLIAuthLocked()
	sp.mu.Unlock()
	sp.flush()
	log.Printf("router held at a sign-in page of the underlying %s CLI (waiting=%v, rule=%s)", kind, wall.Waiting, firstNonEmpty(wall.Rule, classifyCLIAuthRule(wall.Reason)))
}

func (sp *Super) routerHeldLocked() bool { return sp.routerErr != nil && sp.routerErr.Held }

// routerHeld: the router is still held (holdRouterAuth). It is let go once its
// screen no longer reads so, or its process is gone, and to routerSettled once
// its turn ended all the same. A turn that stopped at the page, nothing said, goes in again. New router settings start
// it again, and so does, at rest there with no menu up, a message from the
// human, as it would a router that is gone: they may have signed in elsewhere.
func (sp *Super) routerHeld(ctx context.Context, live map[string]liveAgent) bool {
	sp.mu.Lock()
	e := sp.routerErr
	sp.mu.Unlock()
	if e == nil || !e.Held {
		return false
	}
	a, alive := live[routerName]
	same, rest := alive && a.Pane == e.pane, routerAtIdleBoundary(a.Status, false)
	if same {
		source, lines := "detection", 0
		if rest { // as its turn's end was read (routerSettled)
			source, lines = "recent_unwrapped", 60
		}
		rr, err := sp.s.herdr.Read(ctx, a.Pane, source, "text", lines)
		if err != nil {
			return true
		}
		if _, ok := detectCLIAuthWallEx(rr.Text, sp.routerScreenOptions(ctx, a.Pane, rr.Text)); ok {
			sp.mu.Lock()
			held := sp.routerErr == e
			ended := held && rest && !e.over && !sp.routerAskedAt.IsZero()
			retry := held && !ended && !sp.st.Settings.Paused &&
				(e.asked && rest && !screenAsks(rr.Text) || sp.routerPendingLocked(a.Kind, sp.effectiveRouterSettingsLocked()))
			if ended {
				sp.routerErr = nil
				sp.changedLocked()
			}
			sp.mu.Unlock()
			if retry {
				sp.RetryRouter(ctx)
			}
			return !ended
		}
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.routerErr != e {
		return false
	}
	if !alive {
		gone := *e
		gone.Held = false
		sp.routerErr = &gone
	} else {
		cut := !same || rest && !sp.hasCalicoReplySinceLocked(sp.routerAskedAt)
		if cut {
			sp.blockRouterTurnLocked("")
		}
		if e.over || cut {
			sp.requeueBlockedLocked()
		}
		sp.routerErr = nil
		sp.addSilentEntryLocked("event", mainThread, "Calico 停在的登录页已经消失，接着运行了", routerName, "info")
	}
	sp.changedLocked()
	log.Printf("router no longer held at a sign-in page (alive=%v)", alive)
	return false
}

// freshMessageForAuthLocked: the human wrote to a router stopped at a sign-in.
// One that is gone may start again, with what it had not answered; one held is
// up to routerHeld.
func (sp *Super) freshMessageForAuthLocked() {
	e := sp.routerErr
	switch {
	case e == nil || e.Code != "auth" || sp.routerLaunching || time.Since(e.At) < 10*time.Second:
	case e.Held:
		e.asked = true
	default:
		sp.requeueBlockedLocked()
		sp.routerErr = nil
		sp.routerLaunchAt = time.Time{}
	}
}

// handleRouterAuthWall stops a live router pane that is sitting on an
// interactive CLI sign-in prompt or OAuth browser redirect so it never hangs
// indefinitely or loops on watchdog Esc interrupts.
func (sp *Super) handleRouterAuthWall(ctx context.Context, pane, kind string, wall cliAuthWall) {
	if sp == nil {
		return
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	sp.closeRouterWorkspaces(closeCtx, pane)
	cancel()
	sp.mu.Lock()
	if kind == "" {
		kind = sp.effectiveRouterSettingsLocked().RouterKind
	}
	sp.recordRouterCLIAuthLocked(kind, wall.Reason)
	sp.mu.Unlock()
	sp.flush()
	log.Printf("router stopped on underlying %s CLI sign-in wall (waiting=%v, rule=%s)", kind, wall.Waiting, firstNonEmpty(wall.Rule, classifyCLIAuthRule(wall.Reason)))
}

func (sp *Super) stopChannelTyping() {
	if sp == nil || sp.integrations == nil {
		return
	}
	sp.integrations.StopTyping()
}

func (sp *Super) clearRouterActiveTurnLocked() {
	sp.routerAskedAt = time.Time{}
	sp.routerAskedChat = false
	sp.routerTurnTriggers = nil
	sp.routerTurnDeliverAfter = nil
	sp.routerRestoredTurn = nil
	sp.routerTurnPane = ""
	sp.routerTurnSession = ""
	sp.routerTurnPreUserCnt = 0
	sp.routerInstructionsGuard = nil
	sp.stopChannelTyping()
}

// resetRouterTurnStateLocked clears ephemeral per-session turn and stale-working
// tracking whenever the router session is closed, rotated, or freshly launched.
func (sp *Super) resetRouterTurnStateLocked() {
	sp.clearRouterActiveTurnLocked()
	sp.routerPendingAck = nil
	sp.routerNudged = false
	sp.routerNudgeInFlight = nil
	sp.routerRetries = 0
	sp.cancelRouterRetryLocked()
	sp.clearActiveTurnCheckpointLocked()
	sp.routerWorkingSince = time.Time{}
	sp.routerWorkingPane = ""
	sp.routerIdleScreen = screenMark{}
	sp.routerIdleCheckedAt = time.Time{}
	sp.routerStaleWorking = false
	sp.routerIdleSince = time.Time{}
	sp.routerNeedsBypassRelaunch = false
	sp.routerBypassPane = ""
	sp.routerBypassSession = ""
	delete(sp.authWallPending, routerName)
	sp.resetRouterWatchdogLocked()
}

const routerCanonicalKVKey = "router_canonical"

// routerCanonicalState tracks the active canonical router pane and session
// across Hub restarts and handovers so self-healing recovery never resurrects
// an obsolete generation into a duplicate router pane, and resolved session
// context windows survive Hub restarts.
type routerCanonicalState struct {
	PaneID            string    `json:"pane_id,omitempty"`
	Kind              string    `json:"kind,omitempty"`
	Session           string    `json:"session,omitempty"`
	ContextWindow     int       `json:"context_window,omitempty"`
	AutoCompactWindow int       `json:"auto_compact_window,omitempty"`
	Generation        uint64    `json:"generation,omitempty"`
	UpdatedAt         time.Time `json:"updated_at,omitempty"`
	// LaunchedAt: when this run's process was started; a status-line report
	// from before it is an earlier run's (see routerReportedWindow).
	LaunchedAt time.Time `json:"launched_at,omitempty"`
	// NoResume: the session ended on purpose (restart, handover, rotation,
	// dream, engine switch) or could not be resumed; a wake starts fresh.
	NoResume bool `json:"no_resume,omitempty"`
	// ResumeAt: when the session was last resumed after being lost, until a
	// live router confirms it (see routerResumeConfirmAfter).
	ResumeAt time.Time `json:"resume_at,omitempty"`
	// Fresh: the session still owes its sessionStart (first delivery), so a
	// Hub restart with a new PID keeps sending it.
	Fresh bool `json:"fresh,omitempty"`
	// FormerPanes: this run's pane IDs from before its pane was moved to
	// another workspace. Its process keeps the one it was started with
	// (HERDR_PANE_ID).
	FormerPanes []string `json:"former_panes,omitempty"`
}

func (sp *Super) routerCanonicalLocked() *routerCanonicalState {
	if sp == nil {
		return nil
	}
	if !sp.routerCanonicalLoaded && sp.st != nil {
		sp.routerCanonicalLoaded = true
		var st routerCanonicalState
		if json.Unmarshal([]byte(sp.st.routerKV[routerCanonicalKVKey]), &st) == nil &&
			(st.PaneID != "" || st.Session != "") {
			st.Kind = canonicalSessionKind(normalizeRouterLiveKind(st.Kind))
			sp.routerCanonical = &st
		}
	}
	return sp.routerCanonical
}

func (sp *Super) setRouterCanonicalLocked(st *routerCanonicalState) {
	if sp == nil {
		return
	}
	sp.routerCanonicalLoaded = true
	if st == nil || (strings.TrimSpace(st.PaneID) == "" && strings.TrimSpace(st.Session) == "") {
		sp.routerCanonical = nil
		sp.setRouterKVLocked(routerCanonicalKVKey, "")
		return
	}
	cp := *st
	cp.PaneID = strings.TrimSpace(cp.PaneID)
	cp.Kind = canonicalSessionKind(normalizeRouterLiveKind(cp.Kind))
	cp.Session = strings.TrimSpace(cp.Session)
	sp.routerCanonical = &cp
	if b, err := json.Marshal(&cp); err == nil {
		sp.setRouterKVLocked(routerCanonicalKVKey, string(b))
	}
}

func (sp *Super) recordCanonicalRouterLaunchLocked(paneID, kind, session string, now time.Time) {
	sp.recordCanonicalRouterLaunchWithWindowLocked(paneID, kind, session, contextWindowSpec{}, time.Time{}, now)
}

// recordCanonicalRouterLaunchWithWindowLocked records a launched router run;
// started is when its process was started (Server.startedAt), zero for now.
func (sp *Super) recordCanonicalRouterLaunchWithWindowLocked(paneID, kind, session string, win contextWindowSpec, started, now time.Time) {
	if sp == nil {
		return
	}
	paneID = strings.TrimSpace(paneID)
	session = strings.TrimSpace(session)
	if paneID == "" && session == "" {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	if started.IsZero() {
		started = now
	}
	win = sanitizeContextWindowSpec(win.ContextWindow, win.AutoCompactWindow)
	var gen uint64
	if prev := sp.routerCanonicalLocked(); prev != nil {
		gen = prev.Generation
	}
	sp.routerWindowProbe = nil
	sp.setRouterCanonicalLocked(&routerCanonicalState{
		PaneID:            paneID,
		Kind:              kind,
		Session:           session,
		ContextWindow:     win.ContextWindow,
		AutoCompactWindow: win.AutoCompactWindow,
		Generation:        gen + 1,
		UpdatedAt:         now,
		LaunchedAt:        started,
		Fresh:             sp.routerFresh,
	})
}

func (sp *Super) setRouterCanonicalWindowLocked(pane, kind, session string, win contextWindowSpec, now time.Time) {
	if sp == nil {
		return
	}
	win = sanitizeContextWindowSpec(win.ContextWindow, win.AutoCompactWindow)
	if win.effectiveWindow() <= 0 {
		return
	}
	pane = strings.TrimSpace(pane)
	session = strings.TrimSpace(session)
	if pane == "" && session == "" {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	normKind := canonicalSessionKind(normalizeRouterLiveKind(kind))
	cur := sp.routerCanonicalLocked()
	if cur == nil {
		sp.setRouterCanonicalLocked(&routerCanonicalState{
			PaneID:            pane,
			Kind:              normKind,
			Session:           session,
			ContextWindow:     win.ContextWindow,
			AutoCompactWindow: win.AutoCompactWindow,
			Generation:        1,
			UpdatedAt:         now,
		})
		return
	}
	matched := (cur.PaneID != "" && pane != "" && cur.PaneID == pane) ||
		(cur.Session != "" && session != "" && cur.Session == session)
	if !matched {
		return
	}
	if cur.ContextWindow == win.ContextWindow && cur.AutoCompactWindow == win.AutoCompactWindow {
		return
	}
	next := *cur
	if pane != "" && next.PaneID == "" {
		next.PaneID = pane
	}
	if session != "" && next.Session == "" {
		next.Session = session
	}
	if normKind != "" && next.Kind == "" {
		next.Kind = normKind
	}
	next.ContextWindow = win.ContextWindow
	next.AutoCompactWindow = win.AutoCompactWindow
	next.UpdatedAt = now
	sp.setRouterCanonicalLocked(&next)
}

func (sp *Super) observeCanonicalRouterLocked(a liveAgent, now time.Time) {
	if sp == nil || strings.TrimSpace(a.Pane) == "" {
		return
	}
	pane := strings.TrimSpace(a.Pane)
	kind := canonicalSessionKind(normalizeRouterLiveKind(a.Kind))
	sess := strings.TrimSpace(a.Session)
	cur := sp.routerCanonicalLocked()
	if cur == nil {
		sp.setRouterCanonicalLocked(&routerCanonicalState{
			PaneID:     pane,
			Kind:       kind,
			Session:    sess,
			Generation: 1,
			UpdatedAt:  now,
		})
		return
	}
	if cur.PaneID == pane {
		confirmed := !cur.ResumeAt.IsZero() && now.Sub(cur.ResumeAt) >= routerResumeConfirmAfter
		if (sess != "" && cur.Session != sess) || (kind != "" && cur.Kind != kind) || confirmed {
			next := *cur
			if kind != "" {
				next.Kind = kind
			}
			if sess != "" {
				next.Session = sess
			}
			if confirmed {
				next.ResumeAt = time.Time{}
			}
			next.UpdatedAt = now
			sp.setRouterCanonicalLocked(&next)
		}
		return
	}
	if sess != "" && cur.Session != "" && cur.Session == sess {
		// Same canonical session restored under a new pane ID after herdr restart.
		next := *cur
		next.PaneID = pane
		next.FormerPanes = append(slices.Clone(cur.FormerPanes), cur.PaneID)
		if kind != "" {
			next.Kind = kind
		}
		next.UpdatedAt = now
		sp.setRouterCanonicalLocked(&next)
	}
}

// isEndedRouterSession reports whether (kind, session) was already archived as
// a retired local router session (e.g. completed handover, idle rotation,
// fallback switch, or dream). Must be called WITHOUT holding sp.mu.
func (sp *Super) isEndedRouterSession(kind, session string) bool {
	if sp == nil {
		return false
	}
	session = strings.TrimSpace(session)
	if session == "" {
		return false
	}
	kind = canonicalSessionKind(normalizeRouterLiveKind(kind))
	matches := func(e *Ended) bool {
		if e == nil || e.Name != routerName || e.Machine != "" || strings.TrimSpace(e.Session) != session {
			return false
		}
		if kind != "" && e.Kind != "" && canonicalSessionKind(normalizeRouterLiveKind(e.Kind)) != kind {
			return false
		}
		return true
	}
	if sp.db != nil {
		var raw string
		if sp.db.QueryRow(`SELECT v FROM kv WHERE k='ended_sessions'`).Scan(&raw) == nil && strings.TrimSpace(raw) != "" {
			var list []*Ended
			if json.Unmarshal([]byte(raw), &list) == nil {
				for _, e := range list {
					if matches(e) {
						return true
					}
				}
			}
		}
	}
	rdir := ""
	if sp.dir != "" {
		rdir = sp.routerDir()
	}
	history.Lock()
	defer history.Unlock()
	if sp.s != nil {
		sp.s.loadHistory()
	}
	for _, e := range history.list {
		if !matches(e) {
			continue
		}
		if rdir != "" && e.Cwd != "" && !sameCleanPath(e.Cwd, rdir) {
			continue
		}
		return true
	}
	return false
}

func (sp *Super) workspaceOfPane(ctx context.Context, paneID string) string {
	paneID = strings.TrimSpace(paneID)
	if paneID == "" {
		return ""
	}
	if sp != nil && sp.s != nil && sp.s.herdr != nil {
		var p Pane
		if err := sp.s.herdr.Call(ctx, "pane.get", map[string]any{"pane_id": paneID}, &struct {
			Pane *Pane `json:"pane"`
		}{&p}); err == nil && strings.TrimSpace(p.WorkspaceID) != "" {
			return strings.TrimSpace(p.WorkspaceID)
		}
	}
	local, machine := split(paneID)
	if ws, _, ok := strings.Cut(local, ":"); ok && ws != "" {
		return join(ws, machine)
	}
	return ""
}

func (sp *Super) clearRouterBypassState(paneID string) {
	if sp == nil {
		return
	}
	paneID = strings.TrimSpace(paneID)
	sp.mu.Lock()
	if paneID != "" {
		delete(sp.bypassVerified, paneID)
		delete(sp.bypassVerifiedPID, paneID)
		delete(sp.bypassCheckedAt, paneID)
	}
	if paneID == "" || sp.routerBypassPane == "" || sp.routerBypassPane == paneID {
		sp.routerNeedsBypassRelaunch = false
		sp.routerBypassPane = ""
		sp.routerBypassSession = ""
	}
	sp.mu.Unlock()
}

// closeRouterPaneOnly closes ONLY obsoletePane's workspace without closing
// keepPane or unrelated router workspaces, and cleans up stale state bound to
// obsoletePane.
func (sp *Super) closeRouterPaneOnly(ctx context.Context, obsoletePane, keepPane string) {
	if sp == nil {
		return
	}
	obsoletePane = strings.TrimSpace(obsoletePane)
	keepPane = strings.TrimSpace(keepPane)
	if obsoletePane == "" || obsoletePane == keepPane {
		return
	}
	if sp.s != nil && sp.s.herdr != nil {
		closeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		obsWS := sp.workspaceOfPane(closeCtx, obsoletePane)
		keepWS := ""
		if keepPane != "" {
			keepWS = sp.workspaceOfPane(closeCtx, keepPane)
		}
		if obsWS != "" && (keepWS == "" || obsWS != keepWS) {
			sp.s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": obsWS}, nil)
		}
		sp.s.herdr.ForgetPane(obsoletePane)
	}
	sp.clearRouterBypassState(obsoletePane)
}

func (sp *Super) liveLocalRouterAgents(ctx context.Context) ([]liveAgent, bool) {
	if sp == nil || sp.s == nil || sp.s.herdr == nil {
		return nil, false
	}
	_, candidates, ok := sp.routerTickSnapshot(ctx)
	return candidates, ok
}

// checkRouterSessionObsolete verifies before any router self-heal/resurrection
// whether (oldPane, kind, sessionID) has already completed handover, is part
// of an active/persisted handover, or has been superseded by a newer canonical
// router. Must be called WITHOUT holding sp.mu.
func (sp *Super) checkRouterSessionObsolete(ctx context.Context, oldPane, kind, sessionID string) (obsolete bool, reason string, keepPane string) {
	if sp == nil {
		return false, "", ""
	}
	oldPane = strings.TrimSpace(oldPane)
	sessionID = strings.TrimSpace(sessionID)
	canonKind := canonicalSessionKind(normalizeRouterLiveKind(kind))

	sp.mu.Lock()
	var hCopy *handover
	if sp.handover != nil {
		cp := *sp.handover
		hCopy = &cp
	}
	var canonCopy *routerCanonicalState
	if c := sp.routerCanonicalLocked(); c != nil {
		cp := *c
		canonCopy = &cp
	}
	verified := make(map[string]bool, len(sp.bypassVerified))
	for k, v := range sp.bypassVerified {
		verified[k] = v
	}
	sp.mu.Unlock()

	if hCopy == nil {
		if hm, ok := sp.loadActiveHandover(); ok {
			hCopy = hm.toHandover()
		}
	}

	liveRouters, liveOK := sp.liveLocalRouterAgents(ctx)
	findBestKeep := func() string {
		var best string
		bestScore := -1
		for _, a := range liveRouters {
			if a.Pane == "" || a.Pane == oldPane {
				continue
			}
			if a.Session != "" && sp.isEndedRouterSession(a.Kind, a.Session) {
				continue
			}
			if hCopy != nil && hCopy.matchesPaneOrSession(a.Pane, a.Kind, a.Session) {
				continue
			}
			score := 1
			if canonCopy != nil {
				if canonCopy.PaneID != "" && a.Pane == canonCopy.PaneID {
					score += 200
				}
				if canonCopy.Session != "" && a.Session != "" && a.Session == canonCopy.Session {
					score += 150
				}
			}
			if verified[a.Pane] {
				score += 50
			}
			if a.Ready {
				score += 10
			}
			if score > bestScore {
				bestScore = score
				best = a.Pane
			}
		}
		return best
	}

	// 1. Session already archived as a completed handover / rotated router.
	if sessionID != "" && sp.isEndedRouterSession(canonKind, sessionID) {
		return true, "session_ended_handover", findBestKeep()
	}

	// 2. Session or pane matches an in-flight or persisted handover across Hub restart.
	if hCopy != nil && hCopy.matchesPaneOrSession(oldPane, canonKind, sessionID) {
		return true, "handover_in_progress", findBestKeep()
	}

	// 3. Superseded by persisted/in-memory canonical router state.
	if canonCopy != nil {
		if canonCopy.Session != "" && sessionID != "" && canonCopy.Session != sessionID {
			return true, "superseded_by_canonical_session", findBestKeep()
		}
		if canonCopy.PaneID != "" && oldPane != "" && canonCopy.PaneID != oldPane {
			for _, a := range liveRouters {
				if a.Pane == canonCopy.PaneID && (a.Session == "" || !sp.isEndedRouterSession(a.Kind, a.Session)) {
					return true, "superseded_by_canonical_pane", canonCopy.PaneID
				}
			}
		}
	}

	// 4. Fresh live herdr verification guards against TOCTOU races and dual routers.
	if liveOK {
		var oldLive *liveAgent
		for i := range liveRouters {
			if liveRouters[i].Pane == oldPane {
				cp := liveRouters[i]
				oldLive = &cp
				break
			}
		}
		if oldLive == nil {
			return true, "pane_no_longer_live", findBestKeep()
		}
		liveSess := strings.TrimSpace(oldLive.Session)
		if liveSess != "" && sp.isEndedRouterSession(firstNonEmpty(oldLive.Kind, canonKind), liveSess) {
			return true, "session_ended_handover", findBestKeep()
		}
		if sessionID != "" && liveSess != "" && liveSess != sessionID {
			return true, "session_changed", oldPane
		}
		if keep := findBestKeep(); keep != "" {
			for _, a := range liveRouters {
				if a.Pane != keep {
					continue
				}
				if (canonCopy != nil && (a.Pane == canonCopy.PaneID || (canonCopy.Session != "" && a.Session == canonCopy.Session))) ||
					(a.Session != "" && sessionID != "" && a.Session != sessionID) ||
					verified[a.Pane] {
					return true, "superseded_by_live_canonical", keep
				}
			}
		}
	}

	return false, "", ""
}

func (sp *Super) closeRouterWorkspaces(ctx context.Context, paneID string) {
	if sp.s == nil || sp.s.herdr == nil {
		return
	}
	if paneID != "" {
		var p Pane
		if err := sp.s.herdr.Call(ctx, "pane.get", map[string]any{"pane_id": paneID}, &struct {
			Pane *Pane `json:"pane"`
		}{&p}); err == nil && p.WorkspaceID != "" {
			sp.s.herdr.Call(ctx, "workspace.close", map[string]any{"workspace_id": p.WorkspaceID}, nil)
		}
	}
	sp.closeWorkspaces(ctx, routerLabel)
	sp.s.herdr.ForgetName(routerName)
}

// closeStaleRouterWorkspaces removes router workspaces whose agent has exited,
// so a crashed router does not leave an orphan shell behind.
func (sp *Super) closeStaleRouterWorkspaces(ctx context.Context) {
	wss, err := sp.s.herdr.workspacesOnMachine(ctx, "")
	if err != nil {
		return
	}
	for _, ws := range wss {
		if _, m := split(ws.ID); ws.Label == routerLabel && m == "" {
			sp.s.herdr.Call(ctx, "workspace.close", map[string]any{"workspace_id": ws.ID}, nil)
		}
	}
}

func (sp *Super) RestartRouter(ctx context.Context) error {
	return sp.restartRouter(ctx, false, false)
}

// RetryRouter starts the router again on the conversation it had: a new
// process reads a sign-in made since. What its turn left unanswered goes to it
// again.
func (sp *Super) RetryRouter(ctx context.Context) error {
	return sp.restartRouter(ctx, false, true)
}

func (sp *Super) restartRouter(ctx context.Context, silent, resume bool) error {
	var routerPane string
	if live, _, ok := sp.routerTickSnapshot(ctx); ok {
		if a, ok := live[routerName]; ok {
			routerPane = a.Pane
		}
	}
	if !resume {
		return sp.restartRouterOverlapped(ctx, routerPane, silent)
	}
	// One conversation never runs twice: its old process is gone before the new one opens it.
	sp.verifyInstructionsGuard(true)
	sp.mu.Lock()
	sp.blockRouterTurnLocked("") // before a tick finds it gone, its turn cut off
	sp.mu.Unlock()
	sp.closeRouterWorkspaces(ctx, routerPane)
	sp.mu.Lock()
	sp.resetRouterForRestartLocked(true)
	sp.mu.Unlock()
	sp.flush()
	sp.ensureRouterOpts(ctx, silent)
	return nil
}

// restartRouterOverlapped overlaps closing the pre-captured old router
// workspace(s) with cold-starting the fresh empty CLI process. A strict
// single-writer barrier (closeDone waited inside ensureRouterLaunch before
// clearing routerLaunching / recording canonical router) guarantees Turn 1 is
// never delivered until the old router has completely closed and memory/
// writes are finished.
func (sp *Super) restartRouterOverlapped(ctx context.Context, oldPane string, silent bool) error {
	sp.verifyInstructionsGuard(true)
	oldPane = strings.TrimSpace(oldPane)
	var oldWSIDs []string
	seenWS := map[string]bool{}
	addWS := func(wsID string) {
		wsID = strings.TrimSpace(wsID)
		if wsID == "" || seenWS[wsID] {
			return
		}
		seenWS[wsID] = true
		oldWSIDs = append(oldWSIDs, wsID)
	}
	listedOldWS := true
	if sp.s != nil && sp.s.herdr != nil {
		snapCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		if oldPane != "" {
			addWS(sp.workspaceOfPane(snapCtx, oldPane))
		}
		if wss, err := sp.s.herdr.workspacesOnMachine(snapCtx, ""); err == nil {
			for _, ws := range wss {
				if _, m := split(ws.ID); ws.Label == routerLabel && m == "" {
					addWS(ws.ID)
				}
			}
		} else {
			listedOldWS = false
		}
		cancel()
		if oldPane != "" {
			sp.s.herdr.ForgetPane(oldPane)
		}
		sp.s.herdr.ForgetName(routerName)
	}
	if oldPane != "" {
		sp.clearRouterBypassState(oldPane)
	}

	sp.mu.Lock()
	if sp.routerHeldLocked() { // before a tick finds it gone, its turn cut off
		sp.blockRouterTurnLocked("")
	}
	sp.resetRouterForRestartLocked(false)
	sp.routerOverlappedClosings++
	sp.mu.Unlock()
	sp.flush()

	var closeDone chan struct{}
	var closeClean atomic.Bool
	if len(oldWSIDs) > 0 && sp.s != nil && sp.s.herdr != nil {
		closeDone = make(chan struct{})
		go func(ids []string, listedAll bool) {
			defer close(closeDone)
			cctx, ccancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer ccancel()
			allOK := listedAll
			for _, wsID := range ids {
				if err := sp.s.herdr.Call(cctx, "workspace.close", map[string]any{"workspace_id": wsID}, nil); err != nil && !isHerdrNotFoundErr(err) {
					allOK = false
				}
			}
			if allOK {
				closeClean.Store(true)
			}
		}(oldWSIDs, listedOldWS)
	}

	started := sp.ensureRouterLaunch(ctx, silent, closeDone, &closeClean, true, true)
	if !started {
		if closeDone != nil {
			select {
			case <-closeDone:
			case <-time.After(10 * time.Second):
				log.Printf("router overlapped close wait timed out (deferred restart)")
			}
		}
		retryNow := false
		sp.mu.Lock()
		if sp.routerOverlappedClosings > 0 {
			sp.routerOverlappedClosings--
		}
		if !sp.hubUpdating && sp.s != nil && sp.s.herdr != nil {
			if sp.routerLaunching {
				if !sp.routerRestartQueued {
					sp.routerRestartQueued = true
					sp.routerRestartQueuedSilent = silent
				} else if !silent {
					sp.routerRestartQueuedSilent = false
				}
			} else if sp.routerErr == nil || sp.routerErr.Code != "auth" {
				retryNow = true
			}
		}
		sp.notifyPendingUpdateWakeLocked()
		sp.mu.Unlock()
		if retryNow {
			return sp.restartRouter(ctx, silent, false)
		}
		sp.wakeRouterLoop()
	}
	return nil
}

func (sp *Super) resetRouterForRestartLocked(resume bool) {
	blocked := slices.Clone(sp.routerBlockedTriggersLocked())
	blockedSet := make(map[string]bool, len(blocked))
	for _, bid := range blocked {
		blockedSet[bid] = true
	}
	var interruptedIDs []string
	if !sp.routerAskedAt.IsZero() || sp.routerRetrying || len(sp.routerPendingAck) > 0 {
		for _, id := range sp.routerTurnTriggers {
			if id != "" && !blockedSet[id] {
				interruptedIDs = append(interruptedIDs, id)
			}
		}
		for _, ack := range sp.routerPendingAck {
			for _, id := range ack.TriggerIDs {
				if id != "" && !blockedSet[id] {
					interruptedIDs = append(interruptedIDs, id)
				}
			}
		}
	}
	interruptedAsked := sp.routerAskedAt
	interruptedDA := cloneDeliverAfter(sp.routerTurnDeliverAfter)
	sp.resetRouterTurnStateLocked()
	sp.resetRouterBaselineLocked(true)
	if c := sp.routerCanonicalLocked(); resume && c != nil && c.Session != "" {
		sp.markRouterResumedLocked(time.Time{}) // it was not lost: another try is no repeat of one that failed
	} else {
		sp.retireRouterResumeLocked()
	}
	sp.routerLaunchAt = time.Time{}
	sp.routerErr = nil
	sp.routerNeedsNetRebuild = false
	sp.routerWindowProbe = nil
	if len(blocked) > 0 {
		sp.requeueTriggersForRouterLocked(blocked)
		sp.clearBlockedTriggersLocked()
	}
	if len(interruptedIDs) > 0 {
		now := sp.now()
		sp.markMissedChatTriggersLocked(interruptedIDs, interruptedAsked, interruptedDA, "interrupted", now)
		sp.settleRunningTimerTriggersLocked(interruptedIDs, timerRunStatusFailed, "", now)
	}
	sp.changedLocked()
}

// followLocked is the soonest one-off timer Calico set itself ("in 30m",
// "at …"): a follow-up. Routines like a weekday check and reminders are not one.
func (sp *Super) followLocked() *followView {
	var f *followView
	for _, t := range sp.st.Timers {
		if t.Enabled && t.Owner != "you" && t.Kind != timerKindReminder && (strings.HasPrefix(t.Spec, "in ") || strings.HasPrefix(t.Spec, "at ")) && t.NextRun.After(time.Now()) {
			if f == nil || t.NextRun.Before(f.Next) {
				f = &followView{Next: t.NextRun, NextText: clip(firstLine(t.Text), 80)}
			}
		}
	}
	return f
}

// routerReadFile keeps a copy of the ROUTER.md the running Calico read.
const routerReadFile = ".router-read.md"

// routerDocChanged: ROUTER.md was just written (a new build, new settings).
// The running Calico read it when its session began; if it now says
// something else, have it read it again.
func (sp *Super) routerDocChanged(dir string, doc []byte) {
	read, err := os.ReadFile(filepath.Join(dir, routerReadFile))
	if err != nil || bytes.Equal(read, doc) {
		return // no session has read it yet, or nothing changed
	}
	os.WriteFile(filepath.Join(dir, routerReadFile), doc, 0o600)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if t := sp.rereadTrig; t != nil && t.Status == "queued" {
		return // already asked
	}
	sp.rereadTrig = sp.ingestLocked("system", mainThread, "calico", "ROUTER.md changed (a new Calico build or new settings). Re-read it now and work by it from here on. Nothing to tell the human.", "", "", "")
}

// routerReadsFresh: a new session is starting and reads ROUTER.md as it is.
func (sp *Super) routerReadsFresh() {
	dir := sp.routerDir()
	if b, err := os.ReadFile(filepath.Join(dir, "ROUTER.md")); err == nil {
		os.WriteFile(filepath.Join(dir, routerReadFile), b, 0o600)
	}
	sp.mu.Lock()
	if t := sp.rereadTrig; t != nil && t.Status == "queued" {
		t.Status = "ignored" // it reads them anyway
	}
	sp.rereadTrig = nil
	sp.mu.Unlock()
}

const routerMasterFile = "ROUTER.md"

// routerInstructionMirrors lists the engine-specific instruction filenames
// auto-discovered by supported router CLIs in the router working directory.
// Each is maintained as a relative symlink -> "ROUTER.md" (with a plain-copy
// fallback when the underlying filesystem disallows symlinks).
var routerInstructionMirrors = []string{"CLAUDE.md", "AGENTS.md", "GEMINI.md"}

// symlinkRouterMirrorFn is overridden in unit tests to exercise restricted
// filesystems where os.Symlink is unsupported or denied.
var symlinkRouterMirrorFn = os.Symlink

// routerInstructionFile returns the primary engine-native project instruction
// filename auto-loaded by routerKind.
func routerInstructionFile(kind string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	if canon, ok := kinds[k]; ok {
		k = canon
	}
	switch k {
	case "", "claude":
		return "CLAUDE.md"
	case "agy", "antigravity", "gemini", "gemini-cli":
		return "GEMINI.md"
	default:
		// codex, cursor, doubao, pi, omp, and generic ACP/TUI plugins read
		// AGENTS.md; ROUTER.md is the single regular-file source of truth.
		return "AGENTS.md"
	}
}

func writeRouterMasterFile(dir string, doc []byte) error {
	dst := filepath.Join(dir, routerMasterFile)
	if fi, err := os.Lstat(dst); err == nil && (fi.Mode()&os.ModeSymlink != 0 || fi.IsDir()) {
		if err := os.RemoveAll(dst); err != nil {
			return err
		}
	}
	if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, doc) {
		return nil
	}
	tmp, err := os.CreateTemp(dir, ".router-md-*.tmp")
	if err != nil {
		return os.WriteFile(dst, doc, 0o600)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(doc); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return os.WriteFile(dst, doc, 0o600)
	}
	return nil
}

// syncRouterInstructionMirror ensures dir/<mirrorName> is a relative symlink to
// "ROUTER.md". If it already points to "ROUTER.md", it skips without touching
// the inode; if it is a legacy duplicate file or wrong symlink, it replaces it
// with os.Symlink("ROUTER.md", dst), falling back to a plain file copy only
// when symlinks fail on the host filesystem.
func syncRouterInstructionMirror(dir, mirrorName string, doc []byte) error {
	dst := filepath.Join(dir, mirrorName)
	if fi, err := os.Lstat(dst); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			if target, rerr := os.Readlink(dst); rerr == nil && target == routerMasterFile {
				return nil
			}
		}
		if err := os.RemoveAll(dst); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := symlinkRouterMirrorFn(routerMasterFile, dst); err == nil {
		return nil
	}
	// Fallback for filesystems where symlinks are disabled/unsupported.
	_ = os.Remove(dst)
	return os.WriteFile(dst, doc, 0o600)
}

func (sp *Super) writeRouterFiles() error {
	dir := sp.routerDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	sp.mu.Lock()
	st := sp.st.Settings
	sp.mu.Unlock()
	replyGuide := "concise, expand on demand"
	if st.ReplyChars > 0 {
		replyGuide = fmt.Sprintf("concise (~%dch), expand on demand", st.ReplyChars)
	}
	wkind := st.WorkerKind
	wcwd := sp.s.tilde(st.WorkerCwd)
	bin := sp.cliBin()
	permsMode := "bypass"
	if st.AskPermissions {
		permsMode = "ask-before-tool"
	}
	defaultsParts := []string{"kind " + wkind, "cwd " + wcwd}
	if m := strings.TrimSpace(st.WorkerMachine); m != "" {
		defaultsParts = append(defaultsParts, "machine "+m)
	}
	if m := strings.TrimSpace(st.WorkerModel); m != "" {
		defaultsParts = append(defaultsParts, "model "+m)
	}
	if e := sp.resolveEffortForEngine(st.WorkerKind, st.WorkerModel, st.WorkerEffort, st.EngineDefaultEfforts); e != "" {
		defaultsParts = append(defaultsParts, "effort "+e)
	}
	defaultsParts = append(defaultsParts, "permissions "+permsMode)
	wdefaults := strings.Join(defaultsParts, ", ")
	layout := "  " + strings.ReplaceAll(memoryLayout, "\n", "\n  ")
	doc := strings.NewReplacer(
		"{{LAYOUT}}", layout,
		"{{MEMDIR}}", sp.routerMemDisplayDir(),
		"{{BIN}}", bin,
		"{{REPLY_GUIDE}}", replyGuide,
		"{{WKIND}}", wkind,
		"{{WDEFAULTS}}", wdefaults,
		"{{PERMS}}", permsMode,
		"{{BUDGET}}", fmt.Sprint(upFrontBudget>>10),
	).Replace(routerDoc)
	docBytes := []byte(doc)
	if err := writeRouterMasterFile(dir, docBytes); err != nil {
		return err
	}
	for _, mirror := range routerInstructionMirrors {
		if err := syncRouterInstructionMirror(dir, mirror, docBytes); err != nil {
			return err
		}
	}
	sp.routerDocChanged(dir, docBytes)
	cleanupLegacyRouterGuardFiles(dir)
	// Claude Code asks before every shell command when AskPermissions is enabled;
	// pre-allow calico CLI, memory/ housekeeping, and read-only peeks without
	// adding artificial deny hard-locks that diverge from other router engines.
	// Note: DISABLE_AUTO_COMPACT=1 is injected strictly per-process via Herdr's
	// CreateWorkspaceWithEnv (claudeWorkspaceEnvForAgent) and custom-command
	// launch env (applyManagedClaudeRouterEnv) so it never leaks from
	// router/.claude/settings.json into Dream sessions that share router/.
	perms, _ := json.MarshalIndent(map[string]any{
		"permissions": map[string]any{
			"allow": calicoAllow(sp.bin, append(memoryRules(dir),
				// Read-only peeks at a worker's terminal.
				"Bash(herdr agent read:*)", "Bash(herdr agent list:*)", "Bash(herdr agent get:*)", "Bash(herdr pane read:*)")...),
		},
	}, "", "  ")
	os.MkdirAll(filepath.Join(dir, ".claude"), 0o700)
	if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), perms, 0o600); err != nil {
		return err
	}
	sp.ensureMemory()
	return nil
}

const (
	legacyRouterAgySettingsFile    = ".agy-router-settings.json"
	legacyRouterClaudeGuardRelPath = ".claude/router-guard.json"
)

func dedupCleanPaths(paths ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		p = filepath.Clean(p)
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
		if res, err := filepath.EvalSymlinks(p); err == nil {
			res = filepath.Clean(res)
			if res != "" && !seen[res] {
				seen[res] = true
				out = append(out, res)
			}
		}
	}
	return out
}

// cleanupLegacyRouterGuardFiles removes obsolete engine-layer router hard-lock
// files written by earlier builds so upgraded installations never stay pinned
// to stale path/tool restrictions.
func cleanupLegacyRouterGuardFiles(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	for _, rel := range []string{legacyRouterAgySettingsFile, legacyRouterClaudeGuardRelPath} {
		if err := os.Remove(filepath.Join(dir, rel)); err != nil && !os.IsNotExist(err) {
			log.Printf("remove legacy router guard file %s: %v", rel, err)
		}
	}
}

// routerErrChromePrefix matches optional leading terminal chrome (whitespace,
// bullets, prompt glyphs, box-drawing characters, and bracket wrappers) without
// crossing ASCII letters or Unicode/CJK characters — unlike RE2's ASCII-only \W
// which skips across Chinese prose.
const routerErrChromePrefix = `[\s●⏺✦•○❯›>│┃|├└╰⎿╭╮┌┐┘─━═·*✗✘✕✖\-—–\[\(]*`

// contextLimitBannerPattern matches Claude Code's banner for a full context
// ("Context limit reached · /compact to continue").
const contextLimitBannerPattern = `context\s+limit\s+reached\s*(?:[·∙.]|$)`

var contextLimitBannerRe = regexp.MustCompile(`(?i)` + contextLimitBannerPattern)

// agentHardNonQuotaErrPattern matches explicit CLI/API/auth/region/gRPC/HTTP
// crash markers that are unambiguous errors regardless of surrounding quota
// discussion phrasing.
const agentHardNonQuotaErrPattern = `\bapi error:\s*\d{3}\b|^` + routerErrChromePrefix + `(?:⚠|■)?\s*api error\s*[:：]|(?:please\s+)?(?:run|type|use)\s+/login\b|login\s+(?:reached\s+its\s+time\s+limit|timed?\s*out|expired)\b|invalid api key|not\s+signed\s+in|not\s+logged\s+in|not\s+authenticated|\bunauthenticated\b|authentication\s+(?:required|failed|timed?\s*out)|please\s+(?:sign|log)\s*in|select\s+login\s+method|launch\s+the\s+cli\s+without\s+arguments\s+to\s+sign\s+in|failed_precondition|user\s+location\s+is\s+not\s+supported(?:\s+for\s+the\s+api\s+use)?|location\s+is\s+not\s+supported|region\s+is\s+not\s+supported|unsupported\s+region|not\s+available\s+in\s+your\s+(?:country|region)|country,\s*region,\s*or\s*territory\s+not\s+supported|\bresource_exhausted\b|\b402\s+payment\s+required\b|\b429\s+too\s+many\s+requests\b|overloaded|unauthori[sz]ed|unexpected status \d{3}|rpc error\s+-32000\b|has no llm config\b|no provider is configured\b|` + contextLimitBannerPattern + `|未登录|登录(?:超时|已?过期|已?失效|态已?(?:失效|过期)|状态已?(?:失效|过期))|请重新登录|当前(?:网络出口落在了该引擎不支持的)?地区不支持|所在地区不支持`

// agentQuotaErrPattern matches explicit quota, credit, and rate-limit
// exhaustion banners while avoiding bare status nouns ("weekly limit",
// "usage limit", "credit balance") without exhaustion predicates.
const agentQuotaErrPattern = `quota\s+(?:has\s+been\s+)?(?:reached|exceeded|exhausted)|quota\s+limit\s+(?:reached|exceeded|exhausted|hit)|exceeded\s+your(?:\s+[\w-]+){0,3}\s+quota|\binsufficient[_\s-]+quota\b|(?:usage|spending|billing|daily|weekly|monthly|5[\s-]*hour)\s+limit\s+(?:reached|exceeded|exhausted|hit)|limit\s+reached|(?:hit|reached)\s+your(?:\s+[\w-]+){0,5}\s+limit|rate.?limit(?:ed|\s*(?:reached|exceeded)|_error)\b|credit\s+balance(?:\s+is)?\s+(?:too\s+low|exhausted|depleted|insufficient|empty|zero|0)\b|insufficient\s+(?:balance|credits?)|out\s+of\s+credits?|额度已?(?:用完|耗尽|满|不足|达到上限)|配额(?:不足|已?用完|已?耗尽|已?满)|余额不足`

// agentQuotaSubjectPattern matches the words a CLI or provider puts before the
// exhausted quota itself ("You've", "Claude AI", "Opus weekly", "您的账户").
const agentQuotaSubjectPattern = `(?:(?:you(?:['’](?:ve|re))?|are|have|has|your|the|current|third[\s-]*party|individual|account|plan|agent|api|model|session|daily|weekly|monthly|gemini|claude|gpt(?:-[\w.-]+)?|codex|openai|anthropic|google|opus|sonnet|haiku|fable|flash|spark|ai|pro|ultra|max|plus|team|enterprise|\d+(?:\.\d+)?)\s+){0,5}(?:当前|本|您的?|你的?)?(?:账户|账号|套餐|模型)?的?`

// Match non-quota diagnostics at the start of the line after TUI chrome.
var agentHardNonQuotaErrRe = regexp.MustCompile(`(?i)^(?:` + agentHardNonQuotaErrPattern + `)`)

// Match quota banners at the start of the line too: prose summarizing a
// worker's exhausted quota ("worker-a 的额度已用完") is no error of the router.
var agentQuotaErrRe = regexp.MustCompile(`(?i)^` + routerErrChromePrefix + agentQuotaSubjectPattern + `(?:` + agentQuotaErrPattern + `)`)

// agentQuotaMentionRe finds them anywhere, for a line that begins as an error
// does ("Request failed: rate limit exceeded", workerSummaryLeadRe).
var agentQuotaMentionRe = regexp.MustCompile(`(?i)(?:` + agentQuotaErrPattern + `)`)

// agentErrPrefixRe matches explicit CLI error prefixes at the start of a line
// without matching key=value zero/null fields (such as "error=null" or "error=0").
var agentErrPrefixRe = regexp.MustCompile(`(?i)^` + routerErrChromePrefix + `(⚠|■|error(?:\s*[:：\]\)]|\s*[-—–]\s|\s+\d{3}\b|\s+(?:code|id|status|message|details?)\s*[:：]|\s+(?:occurred|failed|connecting|calling|executing|processing|sending|reading|loading|starting|fetching|generating|streaming|from|during|while|in)\b)|agent\s+executor\s+error\b|rpc\s+error\b|grpc\s+error\b)`)

// agentWarnRe matches non-fatal CLI warnings (such as "⚠ Warning",
// model-fallback notices, and Codex's "⚠ weekly limit: 15% left · /status"
// remaining-quota status) so a silent router turn does not mistake a soft
// warning for a fatal API error.
var agentWarnRe = regexp.MustCompile(`(?i)^` + routerErrChromePrefix + `⚠(?:[\s:：\-—–·•|│\[\(【（]*(?:warn(?:ing)?\b|警告)|.*(?:is no longer available\.?\s+using\b|falling back to\b)|\s*(?:[\w.-]+\s+){1,3}limit\s*:\s*\d+(?:\.\d+)?%\s+left\b)`)

// agentWarnHardAPIErrRe matches explicit HTTP/API/RPC crash headers that must
// still be caught even when prefixed by "⚠ Warning" (e.g. "⚠ Warning: API Error: 529 overloaded"
// or a "└ unexpected status 429 ..." continuation), while preventing broad prose
// in agentFatalErrRe from overriding non-fatal warnings.
var agentWarnHardAPIErrRe = regexp.MustCompile(`(?i)(?:\bapi error:\s*\d{3}\b|^` + routerErrChromePrefix + `(?:⚠|■)?\s*api error\s*[:：]|unexpected status\s+\d{3}\b|rpc error\s+-32000\b|\bresource_exhausted\b|\b402\s+payment\s+required\b)`)

// routerThinkingLineRe matches CLI thinking/reasoning chrome lines that must
// never be read as fatal agent errors even when discussing quotas or limits.
var routerThinkingLineRe = regexp.MustCompile(`^(?:○\s*Thought\b|[✻✶✳✢·]\s*Thinking\b)`)

// routerQuotaProseVetoRe matches English/Chinese availability, remaining, or
// percentage-status wording on an unprefixed line so normal quota analysis
// prose ("Gemini weekly limit at 67% remaining", "Claude quota reached; Gemini
// remains available") never triggers a fatal router error.
var routerQuotaProseVetoRe = regexp.MustCompile(`(?i)(?:\b(?:remaining|remains?\s+available|available|left|approaching|healthy|plenty)\b|\bat\s+[1-9]\d*(?:\.\d+)?%|\b[1-9]\d*(?:\.\d+)?%\s*(?:remaining|left|available|used|free)\b|(?:仍|还|依然)可用|剩余)`)

// routerAssistantFatalLeadRe matches fatal CLI error banners that appear right
// after an assistant bullet (e.g. "● Gemini quota reached." or "● Please run /login ..."),
// distinguishing them from normal assistant narrative prose ("● Checked status: ...").
// A quota banner ends there or goes on with its reset ("● 5-hour limit reached ∙
// resets 3pm"); a sentence that goes on ("● 当前模型额度已满，所以…") is a reply.
var routerAssistantFatalLeadRe = regexp.MustCompile(`(?i)^(?:(?:(?:third[\s-]*party|gemini|claude|gpt|openai|model|account|plan|individual)\s+)?quota\s+(?:reached|exceeded|exhausted)\b|` +
	agentQuotaSubjectPattern + `(?:` + agentQuotaErrPattern + `)\s*(?:[.!。！]?$|[.。]\s|[∙·|]))`)

// isAgentErrLine reports whether a single terminal line looks like a fatal
// agent/API error rather than normal output, thinking chrome, tool JSON stdout,
// quota-status discussion prose, or a non-fatal CLI warning.
func isAgentErrLine(line string) bool {
	l := strings.TrimSpace(line)
	if l == "" {
		return false
	}
	if routerThinkingLineRe.MatchString(l) {
		return false
	}
	if looksLikeToolJSONLine(stripToolOutputPrefix(l)) {
		return false
	}
	if agentWarnRe.MatchString(l) {
		return agentWarnHardAPIErrRe.MatchString(l)
	}
	body := trimWorkerErrorLine(l)
	if agentHardNonQuotaErrRe.MatchString(body) || cliAuthUnindentedErrCodeRe.MatchString(body) ||
		agentErrPrefixRe.MatchString(l) || matchCLIAuthBannerLine(l) != "" {
		return true
	}
	if !agentQuotaErrRe.MatchString(l) && !(workerSummaryLeadRe.MatchString(body) && agentQuotaMentionRe.MatchString(body)) {
		return false
	}
	if workerHardQuotaNegEnRe.MatchString(l) ||
		(workerHardQuotaNegZhRe.MatchString(l) && !workerHardQuotaExplicitZhRe.MatchString(l)) ||
		routerQuotaProseVetoRe.MatchString(l) {
		return false
	}
	return true
}

func hasRouterAssistantBullet(trimmed string) bool {
	if trimmed == "" || isToolCallHeaderLine(trimmed) {
		return false
	}
	for _, p := range []string{"●", "⏺", "✦", "•"} {
		if strings.HasPrefix(trimmed, p) {
			return true
		}
	}
	return false
}

func isRouterNormalAssistantLine(trimmed string) bool {
	if !hasRouterAssistantBullet(trimmed) {
		return false
	}
	body := trimWorkerErrorLine(trimmed)
	if body == "" {
		return false
	}
	if agentHardNonQuotaErrRe.MatchString(body) || cliAuthUnindentedErrCodeRe.MatchString(body) ||
		agentErrPrefixRe.MatchString(body) || matchCLIAuthBannerLine(trimmed) != "" {
		return false
	}
	if (workerSummaryLeadRe.MatchString(body) || routerAssistantFatalLeadRe.MatchString(body)) &&
		!workerHardQuotaNegEnRe.MatchString(body) &&
		!(workerHardQuotaNegZhRe.MatchString(body) && !workerHardQuotaExplicitZhRe.MatchString(body)) &&
		!routerQuotaProseVetoRe.MatchString(body) {
		return false
	}
	return true
}

func isRouterPromptChromeLine(trimmed string) bool {
	for _, p := range []string{"❯", "›", "─", "✻", "○", "●", "⏺", "✦", "•"} {
		if strings.HasPrefix(trimmed, p) {
			return true
		}
	}
	return codexFooterStopRe.MatchString(trimmed)
}

func isWarnContinuation(s string) bool {
	for _, p := range []string{"└", "├", "│", "⎿", "╰", "┃"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// routerScreenError scans the router's recent screen output after our last
// prompt (and after the last normal assistant reply block) and returns the
// first fatal agent/API error block, skipping tool output, code/diff lines,
// thinking chrome, and non-fatal CLI warnings with their continuation lines.
func routerScreenError(screen string) string {
	return routerScreenErrorEx(screen, nil)
}

func (sp *Super) routerScreenError(screen string, extraPrompts ...string) string {
	return routerScreenErrorEx(screen, sp.routerDeliveredPrompts(extraPrompts...))
}

func routerScreenErrorEx(screen string, deliveredPrompts []string) string {
	lines := strings.Split(strings.ReplaceAll(screen, "\r\n", "\n"), "\n")
	boundary := analyzeCalicoInputBoundary(lines, cliAuthDetectOptions{IgnoreSpans: deliveredPrompts, AnchorAfterRouterPrompt: true})
	return routerScreenErrorWithBoundary(lines, boundary)
}

// inspectRouterScreen runs one unified input-boundary and tool-block analysis
// on screen and feeds that shared classification into both CLI auth-wall
// detection and router screen-error detection, avoiding duplicate normalization
// and guaranteeing identical boundaries across both detectors.
func inspectRouterScreen(screen string, deliveredPrompts []string) (cliAuthWall, bool, string) {
	return inspectRouterScreenWithOptions(screen, cliAuthDetectOptions{IgnoreSpans: deliveredPrompts, AnchorAfterRouterPrompt: true})
}

func inspectRouterScreenWithOptions(screen string, opts cliAuthDetectOptions) (cliAuthWall, bool, string) {
	rawLines := strings.Split(strings.ReplaceAll(screen, "\r\n", "\n"), "\n")
	boundary := analyzeCalicoInputBoundary(rawLines, opts)
	if wall, ok := detectCLIAuthWallWithBoundary(rawLines, boundary, boundary.scanStart); ok {
		return wall, true, ""
	}
	return cliAuthWall{}, false, routerScreenErrorWithBoundary(rawLines, boundary)
}

func (sp *Super) inspectRouterScreen(ctx context.Context, pane, screen string, extraPrompts ...string) (cliAuthWall, bool, string) {
	return inspectRouterScreenWithOptions(screen, sp.routerScreenOptions(ctx, pane, screen, extraPrompts...))
}

func routerScreenErrorWithBoundary(lines []string, boundary calicoInputBoundary) string {
	// Only look at what the agent printed after our prompt, never at the event text itself.
	start := boundary.scanStart
	// Prefer scanning only the tail after the last normal assistant reply block
	// so stale errors from earlier on screen or wrapped prose inside a completed
	// assistant reply cannot trigger false fatal/quota errors.
	lastReply := -1
	for i := start; i < len(lines); i++ {
		if boundary.ignored(i) {
			continue
		}
		trimmed := strings.TrimSpace(lines[i])
		if isRouterNormalAssistantLine(trimmed) {
			lastReply = i
		}
	}
	if lastReply >= start {
		tailStart := lastReply + 1
		for j := lastReply + 1; j < len(lines); j++ {
			raw := lines[j]
			next := strings.TrimSpace(raw)
			if next == "" || boundary.ignored(j) {
				break
			}
			// Only absorb indented wrapped continuation lines belonging to the
			// assistant reply paragraph; stop immediately on chrome, tool output,
			// or explicit CLI/API error lines.
			if raw == strings.TrimLeft(raw, " \t") {
				break
			}
			if isRouterPromptChromeLine(next) || isToolCallHeaderLine(next) || isToolOutputLine(next) ||
				hasExplicitErrorPrefix(next) || strings.HasPrefix(next, "⎿") ||
				agentHardNonQuotaErrRe.MatchString(next) || agentErrPrefixRe.MatchString(next) {
				break
			}
			tailStart = j + 1
		}
		start = tailStart
	}
	formatErrBlock := func(idx int, first string, inBox bool) string {
		// Messages wrap in the terminal: keep following lines of the same block.
		msg := first
		for j := idx + 1; j < len(lines) && j <= idx+3; j++ {
			rawNext := lines[j]
			next := strings.TrimSpace(rawNext)
			if inBox {
				if rawNext != strings.TrimLeft(rawNext, " \t") {
					break
				}
				inner, ok := unwrapTUIBoxLine(next)
				if !ok {
					break
				}
				next = inner
			}
			if next == "" || boundary.ignored(j) || isRouterPromptChromeLine(next) ||
				hasExplicitErrorPrefix(next) || strings.HasPrefix(next, "Error ID") {
				break
			}
			msg += " " + next
		}
		if r := []rune(msg); len(r) > 240 {
			msg = string(r[:240]) + "…"
		}
		return msg
	}
	for i := start; i < len(lines); i++ {
		if boundary.ignored(i) {
			continue
		}
		raw := lines[i]
		isIndented := raw != strings.TrimLeft(raw, " \t")
		l := strings.TrimSpace(raw)
		if l == "" {
			continue
		}
		inBox := false
		if !isIndented {
			if inner, ok := unwrapTUIBoxLine(l); ok {
				if inner == "" {
					continue
				}
				if hasExplicitErrorPrefix(inner) || isCLIAuthVerifyHeaderLine(inner) || isAgentErrLine(inner) {
					l = inner
					inBox = true
				}
			}
		}
		if isCalicoRelayOrMetaLine(l) || isToolCallHeaderLine(l) || isDetectorSourceOrGrepLine(l) ||
			isToolOutputLine(l) || isCodeOrDiffLine(l) || routerThinkingLineRe.MatchString(l) {
			continue
		}
		if agentWarnRe.MatchString(l) && !agentWarnHardAPIErrRe.MatchString(l) {
			for i+1 < len(lines) {
				next := strings.TrimSpace(lines[i+1])
				if boundary.relayLines[i+1] || !isWarnContinuation(next) {
					break
				}
				if agentWarnHardAPIErrRe.MatchString(next) {
					return formatErrBlock(i+1, next, false)
				}
				i++
			}
			continue
		}
		if !isAgentErrLine(l) {
			continue
		}
		return formatErrBlock(i, l, inBox)
	}
	return ""
}

// routerTranscriptAssistantLooksError reports whether a plain assistant reply
// text in a structured transcript actually starts with a fatal API/auth/quota
// error banner (for CLIs that log crash text without setting Error=true).
func routerTranscriptAssistantLooksError(text string) bool {
	lead := firstLine(strings.TrimSpace(text))
	if lead == "" {
		return false
	}
	return matchCLIAuthBannerLine(lead) != "" || isAgentErrLine(lead)
}

func transcriptTailCleanAfterUser(msgs []*Message, lastUserIdx int) bool {
	if lastUserIdx < 0 || len(msgs)-1 <= lastUserIdx {
		return false
	}
	last := msgs[len(msgs)-1]
	if last == nil || last.Kind != "assistant" {
		return false
	}
	if last.Error || last.Phase == "interim" {
		return false
	}
	if st := strings.ToLower(strings.TrimSpace(last.Status)); st != "" && st != "done" {
		return false
	}
	text := strings.TrimSpace(last.Text)
	if text == "" {
		return false
	}
	if routerTranscriptAssistantLooksError(text) {
		return false
	}
	return true
}

// routerTurnCleanInLocalTranscript reports whether the router's local
// structured JSONL transcript already proves the current turn finished cleanly
// with a normal non-error assistant reply. When true, routerSettled trusts the
// structured transcript instead of fragile PTY screen scraping; when false
// (missing/remote transcript, turn not recorded, or missing/abnormal tail),
// routerSettled falls back to PTY inspection.
func (sp *Super) routerTurnCleanInLocalTranscript(kind, sess, pane, routerDir string, preUserCnt int, turnTriggers []string) bool {
	if sp == nil || sp.s == nil || !isHubLocalPane(pane) {
		return false
	}
	msgs, userCount, _, ok := sp.loadRouterTranscriptDetailed(sp.s, kind, sess, pane, routerDir)
	if !ok || len(msgs) == 0 {
		return false
	}
	lastUserIdx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i] != nil && msgs[i].Kind == "user" {
			lastUserIdx = i
			break
		}
	}
	if lastUserIdx < 0 {
		return false
	}
	// The transcript must have the prompt delivered last: an earlier turn, or an
	// earlier message of this one, ending well says nothing about it.
	n := len(turnTriggers)
	if n == 0 || (preUserCnt > 0 && userCount <= preUserCnt) || !userMsgMatchesAnyTrigger(msgs[lastUserIdx].Text, turnTriggers[n-1:]) {
		return false
	}
	return transcriptTailCleanAfterUser(msgs, lastUserIdx)
}

// routerSettleDebounce is how long a turn just prompted may look idle before
// routerSettled takes it as finished.
const routerSettleDebounce = 4 * time.Second

// routerSettled runs once after the router finishes a turn that we prompted.
// If it went quiet without a `calico reply` and its screen shows an error
// (bad credentials, region block, quota…), surface that in the chat instead of
// leaving the human staring at silence.
func (sp *Super) routerSettled(ctx context.Context, pane string) {
	sp.mu.Lock()
	asked := sp.routerAskedAt
	// Escape from the watchdog can briefly make an interrupted turn look idle.
	if asked.IsZero() || time.Since(asked) < routerSettleDebounce || len(sp.routerPendingAck) > 0 || sp.routerInterruptedDelivery != nil || sp.routerNudgeInFlight != nil || sp.handoverBusyLocked() || sp.hubUpdating {
		sp.mu.Unlock()
		return
	}
	sp.hubDeliveries++
	defer sp.finishHubDelivery()
	defer sp.flush()
	defer sp.stopChannelTyping()
	wasChat := sp.routerAskedChat
	turnTriggers := append([]string(nil), sp.routerTurnTriggers...)
	deliverAfter := cloneDeliverAfter(sp.routerTurnDeliverAfter)
	restoredTurn := sp.routerRestoredTurn
	routerDir := sp.routerDir()
	effKind := sp.effectiveRouterSettingsLocked().RouterKind
	turnSession := sp.routerTurnSession
	preUserCnt := sp.routerTurnPreUserCnt
	_, unansweredChat := sp.classifyChatTriggersLocked(turnTriggers, asked, deliverAfter)
	unansweredIDs := triggerIDSlice(unansweredChat)
	hadAnyReply := sp.hasCalicoReplySinceLocked(asked)
	sp.routerAskedAt = time.Time{}
	sp.routerAskedChat = false
	sp.routerRestoredTurn = nil
	if hadAnyReply && len(unansweredIDs) == 0 {
		now := sp.now()
		sp.markRouterTriggersHandledLocked(turnTriggers, now)
		sp.settleRunningTimerTriggersLocked(turnTriggers, timerRunStatusSilent, "", now)
		sp.routerRetries = 0
		sp.cancelRouterRetryLocked()
		sp.routerErr = nil // a real reply means the router recovered
		sp.routerNeedsNetRebuild = false
		sp.routerIdleSince = now
		sp.routerTurnTriggers = nil
		sp.routerTurnDeliverAfter = nil
		sp.routerTurnPane = ""
		sp.routerTurnSession = ""
		sp.routerTurnPreUserCnt = 0
		sp.clearBlockedTriggersLocked()
		sp.clearActiveTurnCheckpointLocked()
		guard := sp.takeInstructionsGuardLocked()
		sp.notifyPendingUpdateWakeLocked()
		sp.mu.Unlock()
		sp.enforceInstructionsGuard(guard)
		return
	}
	if hadAnyReply && len(unansweredIDs) > 0 {
		unansweredSet := make(map[string]bool, len(unansweredIDs))
		for _, id := range unansweredIDs {
			unansweredSet[id] = true
		}
		handledPartial := make([]string, 0, len(turnTriggers))
		for _, id := range turnTriggers {
			if !unansweredSet[id] {
				handledPartial = append(handledPartial, id)
			}
		}
		sp.markRouterTriggersHandledLocked(handledPartial, sp.now())
		sp.routerTurnTriggers = append([]string(nil), unansweredIDs...)
		// Leave the checkpoint intact until the remaining messages have an
		// outcome. Screen reads and retry backoff can cross a Hub restart.
	}
	sp.mu.Unlock()

	var (
		wall    cliAuthWall
		hasWall bool
		msg     string
	)
	if !sp.routerTurnCleanInLocalTranscript(effKind, turnSession, pane, routerDir, preUserCnt, turnTriggers) {
		rr, err := sp.s.herdr.Read(ctx, pane, "recent_unwrapped", "text", 60)
		if err != nil {
			if isHerdrNotFoundErr(err) || restoredTurn != nil {
				reason := "interrupted"
				if restoredTurn != nil {
					reason = "restart"
				}
				var guard *instructionsGuardSnapshot
				sp.mu.Lock()
				if sp.routerAskedAt.IsZero() {
					now := sp.now()
					if len(unansweredIDs) > 0 {
						sp.markMissedChatTriggersLocked(unansweredIDs, asked, deliverAfter, reason, now)
					}
					sp.settleRunningTimerTriggersLocked(turnTriggers, timerRunStatusFailed, "", now)
					sp.routerTurnTriggers = nil
					sp.routerTurnDeliverAfter = nil
					guard = sp.takeInstructionsGuardLocked()
					sp.clearActiveTurnCheckpointLocked()
					sp.notifyPendingUpdateWakeLocked()
				}
				sp.mu.Unlock()
				sp.enforceInstructionsGuard(guard)
			} else {
				sp.verifyInstructionsGuard(true)
			}
			return
		}
		wall, hasWall, msg = sp.inspectRouterScreen(ctx, pane, rr.Text)
	}
	if hasWall {
		sp.verifyInstructionsGuard(true)
		sp.mu.Lock()
		curKind := sp.effectiveRouterSettingsLocked().RouterKind
		sp.mu.Unlock()
		sp.holdRouterAuth(ctx, pane, curKind, wall, true)
		return
	}
	if msg != "" {
		// Deterministic quota / usage-limit / credit exhaustion never recovers
		// from short backoff retries: skip all 3 retries immediately and either
		// auto-switch to the configured fallback or present one-click switch
		// options synced across Web UI and Feishu.
		quotaMismatch := false
		if exhausted, reset := classifyRouterQuotaError(msg); exhausted {
			sp.mu.Lock()
			curKind, curModel := sp.activeRouterTargetLocked()
			sp.mu.Unlock()
			if sp.confirmRouterQuotaErrorMatchesActivePool(curKind, curModel, msg) {
				sp.verifyInstructionsGuard(true)
				sp.handleRouterQuotaExhausted(ctx, pane, msg, reset)
				return
			}
			quotaMismatch = true
			log.Printf("router quota error mismatch with active pool (%s/%s), downgrading to backoff retry: %s", curKind, curModel, msg)
		}
		class := classifyRouterTurnError(msg)
		if quotaMismatch && class == routerErrPermanent {
			class = routerErrServerTransient
		}
		// Zero-LLM automatic cold-switch safety net when a single heavy turn
		// hits context_length_exceeded (especially important with native CLI
		// auto-compact disabled on the managed router). Guarded by a 2m
		// anti-loop cooldown so an inherently oversized single message degrades
		// cleanly to the permanent error notice instead of restarting forever.
		if class == routerErrPermanent && routerContextErrRe.MatchString(msg) {
			overflowTriggers := turnTriggers
			if hadAnyReply {
				overflowTriggers = unansweredIDs
			}
			if sp.tryAutoColdSwitchOnContextOverflow(ctx, pane, msg, overflowTriggers) {
				return
			}
		}
		errCode := classifyRouterErrorCode(msg)
		sp.mu.Lock()
		if class != routerErrPermanent {
			waits := sp.routerRetryScheduleForLocked(class, errCode)
			if n := sp.routerRetries; n < len(waits) {
				sp.routerRetries++
				wait := waits[n]
				needsRebuild := class == routerErrServerTransient && errCode == "network" && sp.routerRetries >= 2
				if needsRebuild {
					sp.routerNeedsNetRebuild = true
					sp.routerTurnPane = firstNonEmpty(sp.routerTurnPane, pane)
					sp.routerTurnSession = firstNonEmpty(sp.routerTurnSession, strings.TrimSpace(turnSession))
				}
				log.Printf("router %s error (%d/%d, rebuild=%v), retrying silently in %s: %s", class.logLabel(), sp.routerRetries, len(waits), needsRebuild, wait, msg)
				retryChat := len(unansweredIDs) > 0 || (wasChat && len(turnTriggers) == 0)
				sp.scheduleRouterRetryLocked(wait, retryChat)
				guard := sp.peekInstructionsGuardLocked()
				sp.mu.Unlock()
				sp.enforceInstructionsGuard(guard)
				return
			}
		}
		attempts := sp.routerRetries
		if class == routerErrPermanent {
			attempts = 0
		}
		sp.routerRetries = 0
		sp.cancelRouterRetryLocked()
		log.Printf("router %s error surfaced (retries=%d): %s", class.logLabel(), attempts, msg)
		classifiedErr := classifyRouterError(sp.effectiveRouterSettingsLocked().RouterKind, msg, attempts)
		isRegion := class == routerErrRegionTransient || isRegionRestrictedError(msg)
		isNetErr := classifiedErr != nil && classifiedErr.Code == "network"
		if isNetErr {
			sp.routerNeedsNetRebuild = true
		}
		if (isRegion || isNetErr) && len(sp.routerTurnTriggers) > 0 {
			sp.recordBlockedTriggersLocked(sp.routerTurnTriggers)
		}
		if classifiedErr != nil && classifiedErr.Code == "auth" && len(sp.routerTurnTriggers) > 0 {
			sp.recordBlockedTriggersLocked(sp.routerTurnTriggers)
		} else if len(unansweredIDs) > 0 {
			// Server-side failures keep only the unanswered human messages for an
			// engine switch; background events are not replayed on another engine.
			if class == routerErrServerTransient {
				sp.recordBlockedTriggersLocked(unansweredIDs)
			}
			missReason := "error"
			if isRegion {
				missReason = "region"
			}
			sp.markMissedChatTriggersLocked(unansweredIDs, asked, deliverAfter, missReason, sp.now())
		}
		failedTimerIDs := make([]string, 0, len(turnTriggers)+len(sp.routerTurnTriggers))
		failedTimerIDs = append(failedTimerIDs, turnTriggers...)
		failedTimerIDs = append(failedTimerIDs, sp.routerTurnTriggers...)
		sp.settleRunningTimerTriggersLocked(failedTimerIDs, timerRunStatusFailed, firstLine(msg), sp.now())
		sp.routerTurnTriggers = nil
		sp.routerTurnDeliverAfter = nil
		sp.routerTurnPane = ""
		sp.routerTurnSession = ""
		sp.routerTurnPreUserCnt = 0
		guard := sp.takeInstructionsGuardLocked()
		sp.clearActiveTurnCheckpointLocked()
		text := formatRouterErrorNotice(msg, class, attempts)
		if errEntry := sp.recordRouterErrorNoticeLocked(text, classifiedErr); errEntry != nil {
			sp.pinEntryChannelLocked(errEntry, sp.resolveTriggersIMChannelLocked(turnTriggers, unansweredIDs))
		}
		sp.mu.Unlock()
		sp.enforceInstructionsGuard(guard)
		return
	}
	restoredDropped := false
	if restoredTurn != nil && len(unansweredIDs) > 0 {
		snap := sp.readRouterTranscriptSnap(sp.s, effKind, turnSession, pane, routerDir)
		consumed := false
		if snap.hasTranscript {
			for _, u := range snap.recentUsers {
				if userMsgMatchesAnyTrigger(u.text, unansweredIDs) {
					consumed = true
					break
				}
			}
		}
		if !consumed {
			restoredDropped = true
		}
	}
	sp.mu.Lock()
	now := sp.now()
	sp.routerRetries = 0 // a quiet turn, no error: it is working again
	sp.cancelRouterRetryLocked()
	sp.routerErr = nil
	sp.routerNeedsNetRebuild = false
	sp.routerIdleSince = now
	sp.clearBlockedTriggersLocked()
	var guard *instructionsGuardSnapshot
	if sp.routerAskedAt.IsZero() {
		guard = sp.takeInstructionsGuardLocked()
		sp.routerTurnTriggers = nil
		sp.routerTurnDeliverAfter = nil
		sp.routerTurnPane = ""
		sp.routerTurnSession = ""
		sp.routerTurnPreUserCnt = 0
		sp.clearActiveTurnCheckpointLocked()
		if restoredDropped {
			sp.markMissedChatTriggersLocked(unansweredIDs, asked, deliverAfter, "restart", now)
			sp.settleRunningTimerTriggersLocked(turnTriggers, timerRunStatusFailed, "", now)
		} else {
			sp.markRouterTriggersHandledLocked(turnTriggers, now)
			sp.settleRunningTimerTriggersLocked(turnTriggers, timerRunStatusSilent, "", now)
			checkIDs := unansweredIDs
			if len(checkIDs) == 0 && len(turnTriggers) > 0 {
				checkIDs = turnTriggers
			}
			ackEntries := sp.markSilentAckTriggersLocked(checkIDs, asked, deliverAfter)
			if len(ackEntries) > 0 {
				for _, eid := range ackEntries {
					sp.clearMissedEntryLocked(eid)
				}
			}
			if len(ackEntries) > 0 || (wasChat && len(turnTriggers) == 0 && !sp.hasCalicoReplySinceLocked(asked)) {
				sp.routerSilentAckSeq++
				sp.routerSilentAck = &routerSilentAckState{
					Seq:     sp.routerSilentAckSeq,
					Entries: ackEntries,
					At:      now,
				}
				sp.changedLocked()
			}
		}
	}
	sp.notifyPendingUpdateWakeLocked()
	sp.mu.Unlock()
	sp.enforceInstructionsGuard(guard)
}

type routerErrorClass int

const (
	routerErrServerTransient routerErrorClass = iota // upstream 5xx / 429 burst / overload / network / timeout
	routerErrQuickTransient                          // local executor state glitch / canceled / aborted / interrupted
	routerErrRegionTransient                         // region-restricted 400 (proxy node drift): 1 short silent retry, then fallback card
	routerErrPermanent                               // deterministic auth / model / bad-request / not-installed
)

func (c routerErrorClass) logLabel() string {
	switch c {
	case routerErrQuickTransient:
		return "transient-cancel"
	case routerErrRegionTransient:
		return "transient-region"
	case routerErrPermanent:
		return "permanent"
	default:
		return "transient-api"
	}
}

var (
	// routerPermanentErrRe matches deterministic non-transient failures (auth,
	// invalid model, invalid request, context limit, region restriction, missing
	// CLI binary) that cannot self-heal via blind backoff retries.
	routerPermanentErrRe = regexp.MustCompile(`(?i)(` +
		`api error:\s*(?:400|401|403|404|422)\b|` +
		`unexpected status\s*(?:400|401|403|404|422)\b|` +
		`(?:http(?:\s+error)?\s+|status(?:\s+code)?[\s:=]+)(?:400|401|403|404|422)\b|` +
		`\b(?:401\s+unauthorized|403\s+forbidden)\b|` +
		`invalid api key|no api key|missing api key|api key is invalid|credentials or api key are invalid|` +
		`(?:please\s+)?(?:run|type|use)\s+/login\b|login\s+(?:reached\s+its\s+time\s+limit|timed?\s*out|expired|failed|required)\b|run ['"]?(?:claude\s+auth\s+login|codex\s+login|(?:cursor-)?agent\s+login)['"]?|cursor login|` +
		`not logged in|not signed in|not authenticated|authentication (?:required|failed|timed?\s*out)|` +
		`\bunauthori[sz]ed\b|\bunauthenticated\b|\bpermission[_\s]+denied\b|` +
		`token(?:\s+has)?\s+expired|auth_unavailable|\breauth\b|` +
		`invalid model|unsupported model|unknown model|model not found|no models?\s+(?:available|configured)|` +
		`invalid_request_error|failed_precondition|` +
		`context[_\s]+length[_\s]+exceeded|context\s+limit\s+reached|maximum\s+context\s+length|prompt\s+is\s+too\s+long|input\s+is\s+too\s+long|too\s+many\s+tokens|request\s+too\s+large|` +
		`region\s+is\s+not\s+supported|unsupported\s+region|not\s+available\s+in\s+your\s+(?:country|region)|country,\s*region,\s*or\s*territory\s+not\s+supported|` +
		`executable\s+file\s+not\s+found|command\s+not\s+found|failed\s+to\s+initialize\s+session\s+services|` +
		`登录(?:超时|已?过期|已?失效|态已?(?:失效|过期)|状态已?(?:失效|过期))|未登录|请重新登录|凭[据证]失效|鉴权失败|认证失败|账号被禁用|账号异常|触发风控|内容审核|登录二维码已过期|模型不可用|不支持的模型|上下文超限` +
		`)`)

	// routerServerBackoffErrRe matches upstream rate-limit, overload, 5xx,
	// and network/timeout failures that should use standard slow backoff rather
	// than fast local-cancel retries. Status codes require HTTP/API/reason context
	// so step indices (e.g. "at index 503") are never mistaken for HTTP 503.
	routerServerBackoffErrRe = regexp.MustCompile(`(?i)(` +
		`api error:\s*(?:429|500|502|503|504|529)\b|` +
		`unexpected status\s*(?:429|500|502|503|504|529)\b|` +
		`(?:http(?:\s+error)?\s+|status(?:\s+code)?[\s:=]+)(?:429|500|502|503|504|529)\b|` +
		`\b(?:429\s+too\s+many\s+requests|500\s+internal\s+server\s+error|502\s+bad\s+gateway|503\s+service\s+unavailable|504\s+gateway\s+timeout|529\s+overloaded)\b|` +
		`rate.?limit(?:ed|_error|\s+exceeded|\s+reached)?\b|too\s+many\s+requests|retry-after|` +
		`overloaded(?:_error)?\b|service[\s_-]+unavailable|\btemporarily\s+unavailable\b|bad[\s_-]+gateway|gateway[\s_-]+timeout|internal\s+server\s+error|` +
		networkTransportErrPattern + `|\btimed?\s*out\b|` +
		`upstream\s+stream\s+error|stream\s+error|server\s+error\s+mid-response|the\s+response\s+above\s+may\s+be\s+incomplete|api\s+error:\s*server\s+error\b|` +
		`请求频率过高|触发限流|频率限制` +
		`)`)

	// routerQuickTransientErrRe matches local cancellation / executor state
	// glitches (not upstream rate-limit or outage) that usually self-heal
	// within a few seconds.
	routerQuickTransientErrRe = regexp.MustCompile(`(?i)(` +
		`cortex_step_status_cancell?ed|step_status_cancell?ed|` +
		`expected\s+pending(?:\s+\w+){0,3}\s+step|` +
		`agent\s+executor\s+error|executor\s+error|` +
		`invalid\s+step\s+state|unexpected\s+step\s+status|step\s+already\s+completed|step\s+not\s+pending|` +
		`(?:context|operation|request|turn|step|stream|execution|task)\s+cancell?ed|` +
		`(?:code|status)\s*[:=]\s*cancell?ed|\bstatus\s+[a-z0-9_]*cancell?ed\b|\bcancell?ed\b|` +
		`(?:request|operation|stream|turn|execution)\s+aborted|\berr_aborted\b|\babort\s*error\b|` +
		`(?:turn|execution|step)\s+interrupted|` +
		`操作被取消|请求已取消|执行被中断|已取消` +
		`)`)

	routerModelErrRe   = regexp.MustCompile(`(?i)(invalid model|unsupported model|unknown model|model not found|no models?\s+(?:available|configured)|模型不可用|不支持的模型)`)
	routerContextErrRe = regexp.MustCompile(`(?i)(context[_\s]+length[_\s]+exceeded|context\s+limit\s+reached|maximum\s+context\s+length|prompt\s+is\s+too\s+long|input\s+is\s+too\s+long|too\s+many\s+tokens|request\s+too\s+large|上下文超限)`)
	routerRegionErrRe  = workerRegionRestrictedRe
)

// classifyRouterTurnError distinguishes region-restricted 400 drift (1 short
// silent retry), deterministic non-transient failures, upstream
// rate-limit/outage/network backoff errors, and local transient
// cancellation/executor glitches.
func classifyRouterTurnError(msg string) routerErrorClass {
	s := strings.TrimSpace(msg)
	if s == "" {
		return routerErrServerTransient
	}
	if isRegionRestrictedError(s) {
		return routerErrRegionTransient
	}
	if routerPermanentErrRe.MatchString(s) || isCLIAuthNotSignedIn(s) {
		return routerErrPermanent
	}
	if routerServerBackoffErrRe.MatchString(s) {
		return routerErrServerTransient
	}
	if routerQuickTransientErrRe.MatchString(s) {
		return routerErrQuickTransient
	}
	return routerErrServerTransient
}

const routerContextOverflowCooldown = 2 * time.Minute

// tryAutoColdSwitchOnContextOverflow rescues a router session that hit a
// deterministic context-length overflow (e.g. a single massive turn crossing
// the model window after native CLI auto-compaction is disabled) by archiving
// the overflowed session as Unflushed (0 LLM flush), re-queueing the turn's
// triggers, and overlapping old-close + fresh cold-start. Returns false (letting
// routerSettled surface the permanent notice) when within the 2m anti-loop
// cooldown or while paused/updating/handing-over/dreaming.
func (sp *Super) tryAutoColdSwitchOnContextOverflow(ctx context.Context, pane, rawErr string, turnTriggers []string) bool {
	if sp == nil || sp.st == nil {
		return false
	}
	now := sp.now()
	if now.IsZero() {
		now = time.Now()
	}
	sp.mu.Lock()
	if sp.st.Settings.Paused || sp.isHubUpdatingLocked() || sp.handoverBusyLocked() || sp.dream != nil || sp.routerLaunching {
		sp.mu.Unlock()
		return false
	}
	if !sp.routerLastContextColdSwitchAt.IsZero() && now.Sub(sp.routerLastContextColdSwitchAt) < routerContextOverflowCooldown {
		sp.mu.Unlock()
		return false
	}
	sp.routerLastContextColdSwitchAt = now
	requeueIDs := slices.Clone(sp.routerBlockedTriggersLocked())
	seen := make(map[string]bool, len(requeueIDs)+len(turnTriggers)+len(sp.routerTurnTriggers))
	for _, id := range requeueIDs {
		seen[id] = true
	}
	for _, id := range append(slices.Clone(turnTriggers), sp.routerTurnTriggers...) {
		if id != "" && !seen[id] {
			seen[id] = true
			requeueIDs = append(requeueIDs, id)
		}
	}
	sp.routerRetries = 0
	sp.cancelRouterRetryLocked()
	guard := sp.takeInstructionsGuardLocked()
	sp.mu.Unlock()
	sp.enforceInstructionsGuard(guard)

	log.Printf("router context overflow auto cold-switch: pane=%s requeue=%d rawErr=%q", pane, len(requeueIDs), clip(oneLine(rawErr), 200))

	histRef := sp.archiveRouterSessionBeforeSwitchWithReason(
		ctx,
		routerUnflushedReasonContextOverflow,
		"Calico · 上下文超限冷切前的会话（"+now.Format("01-02 15:04")+"）",
	)

	sp.mu.Lock()
	sp.routerErr = nil
	sp.routerNeedsNetRebuild = false
	sp.requeueTriggersForRouterLocked(requeueIDs)
	sp.clearBlockedTriggersLocked()
	sp.clearActiveTurnCheckpointLocked()
	sp.routerTurnTriggers = nil
	sp.routerTurnDeliverAfter = nil
	sp.routerTurnPane = ""
	sp.routerTurnSession = ""
	sp.routerTurnPreUserCnt = 0
	notice := "Calico 当前会话上下文超出模型限制，已自动零整理冷切至新会话并继续处理刚才的消息"
	sp.addSilentEntryLocked("event", mainThread, notice, histRef, "info")
	sp.notifyPendingUpdateWakeLocked()
	sp.mu.Unlock()
	sp.flush()

	if err := sp.restartRouterOverlapped(ctx, pane, true); err != nil {
		log.Printf("router context overflow cold-switch restart: %v", err)
	}
	return true
}

// formatRouterErrorNotice builds a single concise, human-readable main-chat
// notice without leaking raw CLI internals, stack traces, or truncated error dumps.
func formatRouterErrorNotice(rawMsg string, class routerErrorClass, retries int) string {
	code := classifyRouterErrorCode(rawMsg)
	if class == routerErrRegionTransient || code == "region" || routerRegionErrRe.MatchString(rawMsg) {
		if retries > 0 {
			return fmt.Sprintf("当前网络出口落在了该引擎不支持的地区（常见为代理节点波动），自动重试 %d 次后仍未恢复；可点击下方「重试」或「切换其他引擎」（排队消息不会丢）", retries)
		}
		return "当前网络出口落在了该引擎不支持的地区（常见为代理节点波动）；可切换代理后点「重试」，或「切换其他引擎」（排队消息不会丢）"
	}
	if class == routerErrPermanent {
		switch {
		case code == "not_installed":
			return "Calico 当前配置的引擎未安装或不可用，请在 自动化 → 设置 里更换引擎"
		case routerModelErrRe.MatchString(rawMsg):
			return "Calico 当前配置的模型不可用，请在 自动化 → 设置 里更换模型或引擎"
		case routerContextErrRe.MatchString(rawMsg):
			return "Calico 当前会话上下文超出模型限制，可以发起交接或重启会话后再试"
		case code == "auth":
			return "Calico 当前引擎登录态或鉴权失效，请重新登录后再试，或在 自动化 → 设置 里更换引擎"
		default:
			return "Calico 当前请求被模型服务拒绝，请稍后再试，或在 自动化 → 设置 里切换模型或引擎"
		}
	}
	if retries <= 0 {
		retries = 1
	}
	if class == routerErrQuickTransient {
		return fmt.Sprintf("Calico 刚才连续遇到执行中断，自动重试 %d 次后仍未恢复；可以再发一次消息，或在 自动化 → 设置 里换一个引擎", retries)
	}
	switch code {
	case "rate":
		return fmt.Sprintf("Calico 触发了模型频率限制，自动重试 %d 次后仍未恢复；可以稍后再试，或在 自动化 → 设置 里换一个引擎", retries)
	case "network":
		return fmt.Sprintf("Calico 连接模型服务超时或网络异常，自动重试 %d 次后仍未恢复；请检查网络或代理后再试", retries)
	default:
		return fmt.Sprintf("Calico 刚才遇到模型服务异常，自动重试 %d 次后仍未恢复；可以稍后再试，或在 自动化 → 设置 里换一个引擎", retries)
	}
}

// routerRetryWait: how long to wait before each retry of a turn that ended
// on an upstream API / rate-limit transient error.
var routerRetryWait = []time.Duration{20 * time.Second, time.Minute, 3 * time.Minute}

// routerNetworkRetryWait: faster network-switch-friendly backoff delays
// (10s -> 25s -> 60s) for code == "network" failures, covering VPN/Wi-Fi
// transitions without a 4m20s stall.
var routerNetworkRetryWait = []time.Duration{10 * time.Second, 25 * time.Second, 60 * time.Second}

// routerQuickRetryWait: short retry delays for transient local cancellation or
// executor state glitches that are not upstream rate-limits or outages.
var routerQuickRetryWait = []time.Duration{2 * time.Second, 5 * time.Second}

// routerRegionRetryWait: a single short retry (2.5s) for region-restricted 400
// errors caused by transient proxy node drift.
var routerRegionRetryWait = []time.Duration{2500 * time.Millisecond}

// routerRetryMark starts the retry prompt; the error scan reads from there.
// The prompt deliberately omits raw error text so wrapped terminal lines never
// self-trigger routerScreenError.
const (
	routerRetryMark   = "[calico] Your last turn stopped"
	routerRetryPrompt = routerRetryMark + " after a temporary interruption. Carry on with what you were doing; the events you had are still yours to handle."
)

func (sp *Super) routerRetryScheduleLocked(class routerErrorClass) []time.Duration {
	return sp.routerRetryScheduleForLocked(class, "")
}

func (sp *Super) routerRetryScheduleForLocked(class routerErrorClass, errCode string) []time.Duration {
	switch class {
	case routerErrQuickTransient:
		if sp != nil && len(sp.routerQuickRetryWaits) > 0 {
			return sp.routerQuickRetryWaits
		}
		return routerQuickRetryWait
	case routerErrRegionTransient:
		if sp != nil && len(sp.routerRegionRetryWaits) > 0 {
			return sp.routerRegionRetryWaits
		}
		return routerRegionRetryWait
	}
	if errCode == "network" {
		if sp != nil && len(sp.routerNetworkRetryWaits) > 0 {
			return sp.routerNetworkRetryWaits
		}
		if sp != nil && len(sp.routerRetryWaits) > 0 {
			return sp.routerRetryWaits
		}
		return routerNetworkRetryWait
	}
	if sp != nil && len(sp.routerRetryWaits) > 0 {
		return sp.routerRetryWaits
	}
	return routerRetryWait
}

func (sp *Super) cancelRouterRetryLocked() {
	if sp == nil {
		return
	}
	sp.routerRetryGen++
	if sp.routerRetryTimer != nil {
		sp.routerRetryTimer.Stop()
		sp.routerRetryTimer = nil
	}
	wasRetrying := sp.routerRetrying
	sp.routerRetrying = false
	sp.routerRetryWasChat = false
	sp.routerRetryNextAt = time.Time{}
	if wasRetrying {
		sp.broadcastSSELocked()
	}
}

func (sp *Super) cancelRouterRetry() {
	if sp == nil {
		return
	}
	sp.mu.Lock()
	sp.cancelRouterRetryLocked()
	sp.mu.Unlock()
}

func (sp *Super) scheduleRouterRetryLocked(wait time.Duration, wasChat bool) {
	if wait < 0 {
		wait = 0
	}
	sp.routerRetryGen++
	gen := sp.routerRetryGen
	if sp.routerRetryTimer != nil {
		sp.routerRetryTimer.Stop()
	}
	sp.routerRetrying = true
	sp.routerRetryWasChat = wasChat
	sp.routerRetryNextAt = time.Now().Add(wait)
	sp.routerRetryTimer = time.AfterFunc(wait, func() {
		sp.runRouterRetry(gen, wasChat)
	})
	sp.broadcastSSELocked()
}

func (sp *Super) recordRouterErrorNoticeLocked(text string, errView *RouterErrorView) *Entry {
	sp.routerErr = errView
	for i := len(sp.st.Entries) - 1; i >= 0 && i >= len(sp.st.Entries)-6; i-- {
		if e := sp.st.Entries[i]; e.Role == "event" && e.Ref == routerName && e.Tone == "error" && e.Text == text && time.Since(e.At) < 10*time.Minute {
			sp.changedLocked()
			sp.notifyPendingUpdateWakeLocked()
			return nil
		}
	}
	errEntry := sp.addEntryLocked("event", mainThread, text, routerName, "error")
	sp.notifyPendingUpdateWakeLocked()
	return errEntry
}

// routerNetRebuildPendingLocked: the router may be gone because rebuilding it
// after a network error failed, and a retry is due to do so again and carry its
// turn on. A message from the human does not wait for that.
func (sp *Super) routerNetRebuildPendingLocked() bool {
	return sp.routerRetrying && sp.routerNeedsNetRebuild && sp.routerRetries >= 2 && !sp.hasQueuedRouterChatLocked()
}

func (sp *Super) surfaceRouterNetRebuildExhaustedLocked(rebuildErr error) {
	attempts := sp.routerRetries
	sp.routerRetries = 0
	sp.cancelRouterRetryLocked()
	sp.routerNeedsNetRebuild = true
	detail := "network rebuild failed"
	if rebuildErr != nil && strings.TrimSpace(rebuildErr.Error()) != "" {
		detail = strings.TrimSpace(rebuildErr.Error())
	}
	classifiedErr := classifyRouterError(sp.effectiveRouterSettingsLocked().RouterKind, detail, attempts)
	classifiedErr.Code = "network"
	ids := append([]string(nil), sp.routerTurnTriggers...)
	if len(ids) > 0 {
		da := cloneDeliverAfter(sp.routerTurnDeliverAfter)
		sp.recordBlockedTriggersLocked(ids)
		now := sp.now()
		sp.markMissedChatTriggersLocked(ids, time.Time{}, da, "error", now)
		sp.settleRunningTimerTriggersLocked(ids, timerRunStatusFailed, firstLine(detail), now)
	}
	sp.routerTurnTriggers = nil
	sp.routerTurnDeliverAfter = nil
	sp.routerTurnPreUserCnt = 0
	sp.clearActiveTurnCheckpointLocked()
	if e := sp.recordRouterErrorNoticeLocked(formatRouterErrorNotice("network error: "+detail, routerErrServerTransient, attempts), classifiedErr); e != nil {
		sp.pinEntryChannelLocked(e, sp.resolveTriggersIMChannelLocked(ids))
	}
}

// runRouterRetry nudges Calico to carry on after a transient error, unless
// another turn, reply, restart, or switch has already superseded it.
func (sp *Super) runRouterRetry(gen uint64, wasChat bool) {
	sp.mu.Lock()
	if sp.routerRetryGen != gen {
		sp.mu.Unlock()
		return
	}
	sp.routerRetryTimer = nil
	if sp.hubUpdating {
		sp.mu.Unlock()
		return // cutover snapshots this retry, or re-arms it if cutover fails
	}
	sp.routerRetryNextAt = time.Time{}
	needsRebuild := sp.routerNeedsNetRebuild && sp.routerRetries >= 2
	rebuildPane := sp.routerTurnPane
	rebuildSession := sp.routerTurnSession
	busy := !sp.routerAskedAt.IsZero() || sp.routerLaunching || sp.hasQueuedRouterChatLocked()
	if busy {
		sp.routerRetrying = false
		sp.routerRetryWasChat = false
		sp.broadcastSSELocked()
		sp.notifyPendingUpdateWakeLocked()
		sp.mu.Unlock()
		return
	}
	srv := sp.s
	sp.hubDeliveries++
	sp.mu.Unlock()
	defer sp.finishHubDelivery()

	if srv == nil || srv.herdr == nil {
		sp.mu.Lock()
		if sp.routerRetryGen == gen {
			sp.routerRetrying = false
			sp.routerRetryWasChat = false
			if sp.routerAskedAt.IsZero() && len(sp.routerTurnTriggers) > 0 {
				ids := append([]string(nil), sp.routerTurnTriggers...)
				da := cloneDeliverAfter(sp.routerTurnDeliverAfter)
				sp.routerTurnTriggers = nil
				sp.routerTurnDeliverAfter = nil
				sp.clearActiveTurnCheckpointLocked()
				now := sp.now()
				sp.markMissedChatTriggersLocked(ids, time.Time{}, da, "error", now)
				sp.settleRunningTimerTriggersLocked(ids, timerRunStatusFailed, "", now)
			}
			sp.broadcastSSELocked()
			sp.notifyPendingUpdateWakeLocked()
		}
		sp.mu.Unlock()
		sp.flush()
		return
	}
	timeout := 30 * time.Second
	if needsRebuild {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	promptTarget := routerName
	if needsRebuild {
		rebuilt, retired, keepPane, rebuildErr := sp.relaunchRouterLossless(ctx, rebuildPane, "", rebuildSession, "network-retry", true)
		sp.mu.Lock()
		superseded := sp.routerRetryGen != gen || !sp.routerAskedAt.IsZero()
		if !superseded && sp.hubUpdating && !(rebuilt && sp.routerFresh) {
			sp.routerRetryNextAt = time.Now() // for the cutover, as above
			sp.mu.Unlock()
			return
		}
		var authErr *CLIAuthRequiredError
		if superseded || (!rebuilt && (retired || keepPane != "" || errors.As(rebuildErr, &authErr) || sp.handover != nil || sp.dream != nil)) {
			if sp.routerRetryGen == gen {
				sp.cancelRouterRetryLocked()
				if !superseded && (retired || keepPane != "") {
					sp.routerNeedsNetRebuild = false
				}
				sp.notifyPendingUpdateWakeLocked()
			}
			sp.mu.Unlock()
			return
		}
		if !rebuilt {
			waits := sp.routerRetryScheduleForLocked(routerErrServerTransient, "network")
			if n := sp.routerRetries; n < len(waits) {
				sp.routerRetries++
				sp.routerNeedsNetRebuild = true
				log.Printf("router network-retry lossless rebuild failed (%d/%d), retrying silently in %s: %v", sp.routerRetries, len(waits), waits[n], rebuildErr)
				sp.scheduleRouterRetryLocked(waits[n], wasChat)
				sp.mu.Unlock()
				return
			}
			sp.surfaceRouterNetRebuildExhaustedLocked(rebuildErr)
			sp.mu.Unlock()
			sp.flush()
			return
		}
		if sp.routerFresh { // no session to resume: the turn goes to the new one again
			sp.blockRouterTurnLocked("")
			sp.requeueBlockedLocked()
			sp.notifyPendingUpdateWakeLocked()
			sp.mu.Unlock()
			sp.flush()
			return
		}
		sp.mu.Unlock()
		if keepPane != "" {
			promptTarget = keepPane
		}
	}
	if err := srv.herdr.Prompt(ctx, promptTarget, routerRetryPrompt); err != nil {
		log.Printf("router retry: %v", err)
		sp.mu.Lock()
		if sp.routerRetryGen == gen {
			sp.routerRetrying = false
			sp.routerRetryWasChat = false
			if sp.routerAskedAt.IsZero() && len(sp.routerTurnTriggers) > 0 {
				ids := append([]string(nil), sp.routerTurnTriggers...)
				da := cloneDeliverAfter(sp.routerTurnDeliverAfter)
				sp.routerTurnTriggers = nil
				sp.routerTurnDeliverAfter = nil
				sp.clearActiveTurnCheckpointLocked()
				now := sp.now()
				sp.markMissedChatTriggersLocked(ids, time.Time{}, da, "error", now)
				sp.settleRunningTimerTriggersLocked(ids, timerRunStatusFailed, "", now)
			}
			sp.broadcastSSELocked()
			sp.notifyPendingUpdateWakeLocked()
		}
		sp.mu.Unlock()
		sp.flush()
		return
	}
	sp.mu.Lock()
	if sp.routerRetryGen == gen {
		sp.routerRetrying = false
		sp.routerRetryWasChat = false
		sp.recordRouterPromptLocked(routerRetryPrompt)
		if sp.routerAskedAt.IsZero() {
			sp.routerAskedAt = time.Now() // so this turn is checked like any other
			sp.routerAskedChat = wasChat
		}
		sp.broadcastSSELocked()
	}
	sp.mu.Unlock()
}

// calicoAllow is the Claude Code permission rule set for calling the calico
// CLI, by its absolute path and by name.
func calicoAllow(bin string, extra ...string) []string {
	rules := []string{"Bash(calico:*)", "Bash(calico *)", "Read(~/.calico/uploads/**)"}
	// Claude matches the resolved path too; home is often a symlink.
	if up, err := filepath.EvalSymlinks(filepath.Join(calicoDir(), "uploads")); err == nil {
		rules = append(rules, "Read(/"+up+"/**)")
	}
	if bin != "" && bin != "calico" {
		rules = append(rules, "Bash("+bin+":*)", "Bash("+bin+" *)")
	}
	return append(rules, extra...)
}

// localStandalonePluginFor resolves a local standalone engine plugin manifest
// for kind when kind is not a built-in engine.
func (sp *Super) localStandalonePluginFor(kind string) *AgentPluginSpec {
	if sp == nil || strings.TrimSpace(kind) == "" {
		return nil
	}
	norm := normalizeKindToken(kind)
	if norm == "" {
		return nil
	}
	if _, isBuiltin := kinds[norm]; isBuiltin {
		return nil
	}
	if sp.s != nil {
		return sp.s.localStandalonePlugin(norm)
	}
	if sp.dir != "" {
		for _, p := range DiscoverAgentPlugins(sp.dir).Plugins {
			if !p.BuiltinOverride && p.ID == norm {
				return p
			}
		}
	}
	return nil
}

// resolveEffortForEngine resolves the effective thinking effort across both
// built-in engines and local standalone plugins using:
// explicitEffort > Settings.EngineDefaultEfforts[kind] > manifest default,
// strictly returning "" when a plugin declares supports_effort=false.
func (sp *Super) resolveEffortForEngine(kind, model, explicitEffort string, configured map[string]string) string {
	if p := sp.localStandalonePluginFor(kind); p != nil {
		return resolvePluginEffort(kind, model, explicitEffort, p.supportsEffort(), p.DefaultEffort, configured)
	}
	return resolveEngineEffort(kind, model, explicitEffort, configured)
}

func (sp *Super) routerArgsLocked() []string {
	return sp.routerArgsFor(sp.effectiveRouterSettingsLocked())
}

// relaunchRouterWithFlags losslessly relaunches a live router pane whose
// process argv drifted from the configured bypass/model flags (for example
// after herdr restarts and restores a bare `agy --conversation <id>` pane).
// Before resurrecting oldPane/sessionID, it verifies that the session has not
// completed handover or been superseded by a newer canonical router.
func (sp *Super) relaunchRouterWithFlags(ctx context.Context, oldPane, canonKind, sessionID string) bool {
	relaunched, _, _ := sp.relaunchRouterWithFlagsResult(ctx, oldPane, canonKind, sessionID)
	return relaunched
}

func (sp *Super) relaunchRouterWithFlagsResult(ctx context.Context, oldPane, canonKind, sessionID string) (relaunched bool, retired bool, keepPane string) {
	relaunched, retired, keepPane, _ = sp.relaunchRouterLossless(ctx, oldPane, canonKind, sessionID, "bypass", false)
	return relaunched, retired, keepPane
}

func (sp *Super) relaunchRouterLossless(ctx context.Context, oldPane, canonKind, sessionID, logTag string, network bool) (relaunched bool, retired bool, keepPane string, retErr error) {
	if sp == nil || sp.s == nil || sp.s.herdr == nil || (!network && oldPane == "") {
		return false, false, "", nil
	}
	oldPane, sessionID = strings.TrimSpace(oldPane), strings.TrimSpace(sessionID)
	if network {
		snapCtx, snapCancel := context.WithTimeout(ctx, 3*time.Second)
		if live, _, ok := sp.routerTickSnapshot(snapCtx); ok {
			if ra, alive := live[routerName]; alive {
				oldPane = firstNonEmpty(strings.TrimSpace(ra.Pane), oldPane)
				sessionID = firstNonEmpty(strings.TrimSpace(ra.Session), sessionID)
			}
		}
		snapCancel()
	}
	now := sp.now()
	sp.mu.Lock()
	if sp.routerLaunching || sp.handover != nil || sp.dream != nil || sp.isHubUpdatingLocked() {
		sp.mu.Unlock()
		return false, false, "", nil
	}
	if sp.bypassRelaunchAt == nil {
		sp.bypassRelaunchAt = map[string]time.Time{}
	}
	prevRelaunchAt := sp.bypassRelaunchAt[routerName]
	if !network && !prevRelaunchAt.IsZero() && now.Sub(prevRelaunchAt) < 45*time.Second {
		sp.mu.Unlock()
		return false, false, "", nil
	}
	eff := sp.effectiveRouterSettingsLocked()
	rkind := kinds[eff.RouterKind]
	if rkind == "" {
		rkind = firstNonEmpty(canonKind, eff.RouterKind)
	}
	if !network && !isNativeBypassCheckedKind(rkind) {
		sp.mu.Unlock()
		return false, false, "", nil
	}
	if network {
		c := sp.routerCanonicalLocked()
		if c != nil && c.Kind != "" && c.Kind != canonicalSessionKind(rkind) {
			sessionID = "" // another engine's, chosen meanwhile
		} else if sessionID == "" {
			if c != nil {
				sessionID = strings.TrimSpace(c.Session)
			}
			if sessionID == "" {
				sessionID = strings.TrimSpace(sp.routerTurnSession)
			}
		}
	}
	sp.routerLaunching = true
	if !network {
		sp.bypassRelaunchAt[routerName] = now
		sp.routerNeedsBypassRelaunch = false
		sp.routerBypassPane = ""
		sp.routerBypassSession = ""
	}
	plan := sp.routerLaunchPlanFor(eff)
	sp.mu.Unlock()

	defer sp.finishRouterLaunch()

	obsolete, reason, keep := sp.checkRouterSessionObsolete(ctx, oldPane, rkind, sessionID)
	skipCloseOld := obsolete && network && reason == "pane_no_longer_live" && keep == ""
	if obsolete && !skipCloseOld {
		log.Printf("router %s self-heal skipped (obsolete=%s): pane=%s kind=%s session=%s keep=%s", logTag, reason, oldPane, rkind, sessionID, keep)
		retiredOld := false
		switch reason {
		case "pane_no_longer_live":
			if oldPane != "" && oldPane != keep {
				sp.s.herdr.ForgetPane(oldPane)
			}
			sp.clearRouterBypassState(oldPane)
			retiredOld = true
		case "session_changed":
			sp.clearRouterBypassState(oldPane)
		case "handover_in_progress":
			// Handover is still finishing or waiting to retire cleanly; clear stale
			// bypass self-heal flags without killing a pane that may still be flushing
			// memory unless a newer canonical router already replaced it.
			if keep != "" && keep != oldPane {
				sp.closeRouterPaneOnly(ctx, oldPane, keep)
				retiredOld = true
			} else {
				sp.clearRouterBypassState(oldPane)
			}
		default:
			if oldPane != "" && oldPane != keep {
				sp.closeRouterPaneOnly(ctx, oldPane, keep)
				retiredOld = true
			} else {
				sp.clearRouterBypassState(oldPane)
			}
		}
		if keep != "" {
			sp.s.herdr.Remember(keep, routerName)
		}
		if !network {
			sp.mu.Lock()
			if sp.bypassRelaunchAt != nil && sp.bypassRelaunchAt[routerName].Equal(now) {
				if prevRelaunchAt.IsZero() {
					delete(sp.bypassRelaunchAt, routerName)
				} else {
					sp.bypassRelaunchAt[routerName] = prevRelaunchAt
				}
			}
			sp.mu.Unlock()
		}
		return false, retiredOld, keep, nil
	}

	sp.mu.Lock()
	if sp.handover != nil || sp.dream != nil || sp.isHubUpdatingLocked() {
		sp.mu.Unlock()
		return false, false, "", nil
	}
	sp.mu.Unlock()

	if err := sp.s.agentMissing("", rkind); err != nil {
		log.Printf("router %s relaunch skipped (kind=%s): %v", logTag, rkind, err)
		return false, false, "", err
	}
	if err := sp.writeRouterFiles(); err != nil {
		log.Printf("router %s relaunch: writeRouterFiles: %v", logTag, err)
	}
	if !skipCloseOld {
		closeCtx, closeCancel := context.WithTimeout(ctx, 8*time.Second)
		if oldPane != "" {
			sp.closeRouterPaneOnly(closeCtx, oldPane, "")
			if network {
				sp.s.herdr.ForgetName(routerName)
			}
		} else {
			sp.closeRouterWorkspaces(closeCtx, "")
		}
		closeCancel()
	}

	resumed := sessionID != ""
	lctx, lcancel := context.WithTimeout(ctx, 90*time.Second)
	paneID, wsID, err := sp.startRouterAgent(lctx, routerName, rkind, plan, sessionID)
	lcancel()

	var he *HerdrError
	if err != nil && !(errors.As(err, &he) && he.Code == "agent_not_ready") {
		var authErr *CLIAuthRequiredError
		if network && errors.As(err, &authErr) {
			sp.closeRouterWorkspaces(context.Background(), paneID)
			sp.mu.Lock()
			sp.recordRouterCLIAuthLocked(eff.RouterKind, authErr.Reason)
			sp.mu.Unlock()
			log.Printf("router %s lossless rebuild paused on CLI auth wall (%s)", logTag, eff.RouterKind)
			return false, false, "", err
		}
		if wsID != "" {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = sp.s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": wsID}, nil)
			closeCancel()
		}
		if paneID != "" {
			sp.s.herdr.ForgetPane(paneID)
		}
		log.Printf("router %s relaunch failed (kind=%s session=%s): %v", logTag, rkind, sessionID, err)
		if !network {
			sp.mu.Lock()
			sp.routerNeedsBypassRelaunch = true
			sp.routerBypassPane = oldPane
			sp.routerBypassSession = sessionID
			sp.mu.Unlock()
		}
		return false, false, "", err
	}

	var launchWin contextWindowSpec
	var launchWinFromProc bool
	var started time.Time
	if paneID != "" {
		started, _ = sp.s.startedAt(paneID) // not under sp.mu: it may take it
		if sessionID == "" {
			sessionID = strings.TrimSpace(sp.s.boundSessionFor(rkind, paneID))
		}
		launchWin, launchWinFromProc = sp.resolveLaunchedRouterWindow(ctx, paneID, rkind, eff)
	}

	sp.mu.Lock()
	sp.setRouterRun(plan.run)
	sp.setRouterLaunch(plan.config)
	sp.routerWasAlive = true
	if network {
		sp.routerStaleWorking = false
		sp.routerIdleScreen = screenMark{}
		sp.routerNeedsNetRebuild = false
	}
	if !resumed {
		sp.routerFresh = true
		sp.resetRouterBaselineLocked(true)
	}
	if sp.bypassVerified == nil {
		sp.bypassVerified = map[string]bool{}
	}
	delete(sp.bypassVerified, oldPane)
	delete(sp.bypassVerifiedPID, oldPane)
	delete(sp.bypassCheckedAt, oldPane)
	if paneID != "" {
		sp.bypassVerified[paneID] = true
		delete(sp.bypassVerifiedPID, paneID)
		nowLaunch := sp.now()
		if sp.bypassCheckedAt == nil {
			sp.bypassCheckedAt = map[string]time.Time{}
		}
		sp.bypassCheckedAt[paneID] = nowLaunch
		if network && eff.AskPermissions {
			delete(sp.bypassVerified, paneID)
			delete(sp.bypassCheckedAt, paneID)
		}
		sp.recordCanonicalRouterLaunchWithWindowLocked(paneID, rkind, sessionID, launchWin, started, nowLaunch)
		if launchWinFromProc && launchWin.effectiveWindow() > 0 {
			sp.routerWindowProbe = &routerWindowProbeCache{
				paneID:  paneID,
				session: sessionID,
				at:      nowLaunch,
				found:   true,
				spec:    launchWin,
			}
		}
		if network {
			if sp.routerTurnPane == "" || sp.routerTurnPane == oldPane {
				sp.routerTurnPane = paneID
			}
			if sessionID != "" {
				sp.routerTurnSession = sessionID
			}
		}
	}
	if network {
		sp.changedLocked()
	}
	sp.mu.Unlock()
	log.Printf("router %s relaunch succeeded: kind=%s pane=%s->%s resumed=%v", logTag, rkind, oldPane, paneID, resumed)
	return true, false, paneID, nil
}

// The model and effort the router was launched with, kept across hub restarts.
func (sp *Super) setRouterRun(run [2]string) {
	sp.routerRun = &run
	if sp.db != nil {
		b, _ := json.Marshal(run)
		sp.setRouterKVLocked("router_run", string(b))
	}
}

func (sp *Super) routerRunLocked() *[2]string {
	if sp.routerRun == nil && sp.st != nil {
		var run [2]string
		if json.Unmarshal([]byte(sp.st.routerKV["router_run"]), &run) == nil {
			sp.routerRun = &run
		}
	}
	return sp.routerRun
}

// routerLaunchConfig captures every setting that requires a fresh Calico router
// session to take effect.
type routerLaunchConfig struct {
	Kind           string   `json:"kind"`
	Model          string   `json:"model,omitempty"`
	Effort         string   `json:"effort,omitempty"`
	Args           []string `json:"args,omitempty"`
	AskPermissions bool     `json:"ask_permissions,omitempty"`
	OverrideCmd    string   `json:"override_cmd,omitempty"`
}

func routerLaunchOf(st Settings) routerLaunchConfig {
	k := kinds[st.RouterKind]
	if k == "" {
		k = st.RouterKind
	}
	args := make([]string, 0, len(st.RouterArgs))
	for _, a := range st.RouterArgs {
		if t := strings.TrimSpace(a); t != "" {
			args = append(args, t)
		}
	}
	ovCmd := ""
	if !isBridgeKind(k) {
		if ov, ok := st.EngineOverrides[k]; ok {
			ovCmd = strings.TrimSpace(ov.Command)
		}
	}
	return routerLaunchConfig{
		Kind:           k,
		Model:          strings.TrimSpace(st.RouterModel),
		Effort:         resolveEngineEffort(st.RouterKind, st.RouterModel, st.RouterEffort, st.EngineDefaultEfforts),
		Args:           args,
		AskPermissions: st.AskPermissions,
		OverrideCmd:    ovCmd,
	}
}

func (sp *Super) routerLaunchConfigFor(st Settings) routerLaunchConfig {
	cfg := routerLaunchOf(st)
	if sp != nil {
		cfg.Effort = sp.resolveEffortForEngine(st.RouterKind, st.RouterModel, st.RouterEffort, st.EngineDefaultEfforts)
	}
	return cfg
}

func routerLaunchEqual(a, b routerLaunchConfig) bool {
	if a.Kind != b.Kind || a.Model != b.Model || a.Effort != b.Effort || a.AskPermissions != b.AskPermissions || a.OverrideCmd != b.OverrideCmd {
		return false
	}
	return slices.Equal(a.Args, b.Args)
}

func (sp *Super) setRouterLaunch(cfg routerLaunchConfig) {
	cp := cfg
	sp.routerLaunch = &cp
	if sp.db != nil {
		b, _ := json.Marshal(cp)
		sp.setRouterKVLocked("router_launch", string(b))
	}
}

func (sp *Super) routerLaunchLocked() *routerLaunchConfig {
	if sp.routerLaunch == nil && sp.st != nil {
		var cfg routerLaunchConfig
		if json.Unmarshal([]byte(sp.st.routerKV["router_launch"]), &cfg) == nil && cfg.Kind != "" {
			sp.routerLaunch = &cfg
		}
	}
	return sp.routerLaunch
}

func normalizeKindToken(raw string) string {
	k := strings.ToLower(strings.TrimSpace(raw))
	if canon, ok := kinds[k]; ok {
		return canon
	}
	return k
}

// routerExpectedLiveKindLocked resolves the canonical Herdr agent kind expected
// on the live router pane for wantKind. Standalone TUI plugins reuse their
// launch detection rule (detect_as, falling back to the plugin ID) so a pane
// reported as the underlying native engine matches when config is in sync while
// mismatched pane types still report pending=true.
func (sp *Super) routerExpectedLiveKindLocked(wantKind string, st Settings) string {
	wantNorm := normalizeKindToken(wantKind)
	if wantNorm == "" {
		return ""
	}
	if _, isBuiltin := kinds[wantNorm]; isBuiltin {
		if ov, ok := st.EngineOverrides[wantNorm]; ok && strings.TrimSpace(ov.Command) != "" {
			if det := customCommandDetectKind(ov, wantNorm); det != "" && !strings.EqualFold(det, "none") {
				return normalizeKindToken(det)
			}
		} else if sp != nil && sp.s != nil && (sp.s.dataDir != "" || sp.dir != "" || sp.s.home != "") {
			if p := sp.s.localBuiltinOverridePlugin(wantNorm); p != nil {
				if det := customCommandDetectKind(p.toLaunchOverride(), wantNorm); det != "" && !strings.EqualFold(det, "none") {
					return normalizeKindToken(det)
				}
			}
		}
		return wantNorm
	}
	var spec *AgentPluginSpec
	if sp != nil {
		if sp.s != nil {
			spec = sp.s.localStandalonePlugin(wantNorm)
		} else if sp.dir != "" {
			for _, p := range DiscoverAgentPlugins(sp.dir).Plugins {
				if !p.BuiltinOverride && p.ID == wantNorm {
					spec = p
					break
				}
			}
		}
	}
	if spec != nil && spec.Protocol == "tui" {
		if det := customCommandDetectKind(spec.toLaunchOverride(), spec.ID); det != "" && !strings.EqualFold(det, "none") {
			return normalizeKindToken(det)
		}
	}
	return wantNorm
}

func (sp *Super) routerPendingLocked(liveKind string, st Settings) bool {
	want := sp.routerLaunchConfigFor(st)
	if launch := sp.routerLaunchLocked(); launch != nil {
		if !routerLaunchEqual(*launch, want) {
			return true
		}
	} else if run := sp.routerRunLocked(); run != nil {
		if *run != [2]string{want.Model, want.Effort} {
			return true
		}
	}
	liveNorm := normalizeKindToken(liveKind)
	wantNorm := normalizeKindToken(want.Kind)
	if liveNorm == "" || wantNorm == "" || liveNorm == wantNorm {
		return false
	}
	expected := sp.routerExpectedLiveKindLocked(wantNorm, st)
	return expected != "" && liveNorm != expected
}

// routerActiveAgentKindLocked resolves the logical router agent kind currently
// running (or configured to launch when asleep). For live panes launched from a
// standalone TUI plugin declaring detect_as, this recovers the launched plugin
// ID while preserving Herdr's detected kind on routerView.Kind.
func (sp *Super) routerActiveAgentKindLocked(alive bool, liveKind string, eff Settings) string {
	effNorm := normalizeKindToken(eff.RouterKind)
	if !alive {
		return effNorm
	}
	liveNorm := normalizeKindToken(liveKind)
	if launch := sp.routerLaunchLocked(); launch != nil && strings.TrimSpace(launch.Kind) != "" {
		launchNorm := normalizeKindToken(launch.Kind)
		if liveNorm == "" || liveNorm == launchNorm {
			return launchNorm
		}
		if expected := sp.routerExpectedLiveKindLocked(launchNorm, eff); expected != "" && liveNorm == expected {
			return launchNorm
		}
	} else if effNorm != "" {
		if liveNorm == "" || liveNorm == effNorm {
			return effNorm
		}
		if expected := sp.routerExpectedLiveKindLocked(effNorm, eff); expected != "" && liveNorm == expected {
			return effNorm
		}
	}
	return firstNonEmpty(liveNorm, effNorm)
}

// resolveRouterQuotaKind resolves the /api/quota agent kind backing agentKind.
// Precedence:
//  1. Explicit quota_kind on EngineLaunchOverride or matching plugin manifest/agent spec.
//  2. Observed quota.kind from an enabled plugin's in-memory probe cache.
//  3. Cached quota snapshot mapping (including persisted cache/quota.json agent_kinds).
//  4. Normalized agentKind itself (preserving honest unknown degradation when untracked).
func (s *Server) resolveRouterQuotaKind(agentKind string, overrides map[string]EngineLaunchOverride) string {
	norm := normalizeKindToken(agentKind)
	if norm == "" {
		return ""
	}
	hasLocalDir := s != nil && (s.dataDir != "" || s.home != "" || (s.sup != nil && s.sup.dir != ""))
	if _, isBuiltin := kinds[norm]; isBuiltin {
		if ov, ok := overrides[norm]; ok && strings.TrimSpace(ov.Command) != "" {
			if qk := normalizeQuotaKind(ov.QuotaKind); qk != "" {
				return qk
			}
		}
		if hasLocalDir {
			if p := s.localBuiltinOverridePlugin(norm); p != nil {
				if qk := normalizeQuotaKind(p.QuotaKind); qk != "" {
					return qk
				}
			}
		}
	} else if hasLocalDir {
		if p := s.localStandalonePlugin(norm); p != nil {
			if qk := normalizeQuotaKind(p.QuotaKind); qk != "" {
				return qk
			}
		}
	}

	if s != nil {
		var supPlugins *LocalPluginManager
		if s.sup != nil {
			supPlugins = s.sup.plugins
		}
		if supPlugins != nil {
			if qk := supPlugins.CachedQuotaKindForAgent(norm); qk != "" {
				return qk
			}
		}
		if s.quota != nil && s.quota.pluginMgr != nil && s.quota.pluginMgr != supPlugins {
			if qk := s.quota.pluginMgr.CachedQuotaKindForAgent(norm); qk != "" {
				return qk
			}
		}
		if s.quota != nil {
			if qk := s.quota.CachedQuotaKindForAgent(norm); qk != "" {
				return qk
			}
		} else if cacheRoot := firstNonEmpty(s.quotaDir, s.dataDir, func() string {
			if s.sup != nil {
				return s.sup.dir
			}
			return ""
		}()); cacheRoot != "" {
			if qk := cachedQuotaKindFromFile(filepath.Join(cacheRoot, "cache", "quota.json"), norm); qk != "" {
				return qk
			}
		}
	}
	return normalizeQuotaKind(norm)
}

// ---------------------------------------------------------------- router micro-status

const routerActivityRetrying = "retrying"

func (sp *Super) hasQueuedRouterChatLocked() bool {
	now := sp.now()
	for _, t := range sp.st.Triggers {
		if t.Status == "queued" && t.Source == "chat" && !sp.isChatDeleteHeldLocked(t, now) && (len(t.Targets) == 0 || slices.Contains(t.Targets, routerName)) {
			return true
		}
	}
	return false
}

type pendingRouterDelivery struct {
	Seq             uint64    `json:"seq"`
	DeliveredAt     time.Time `json:"delivered_at"`
	PaneID          string    `json:"pane_id"`
	Kind            string    `json:"kind"`
	Session         string    `json:"session"`
	Prompt          string    `json:"prompt"`
	TriggerIDs      []string  `json:"trigger_ids"`
	PreUserCnt      int       `json:"pre_user_cnt"`
	WasMidTurn      bool      `json:"was_mid_turn"`
	MidTurnSettled  bool      `json:"mid_turn_settled"`
	ObservedWorking bool      `json:"observed_working"`
	EnterSent       bool      `json:"enter_sent"`
	Attempts        int       `json:"attempts"`
}

const (
	defaultRouterAckDelay    = 5 * time.Second
	maxRouterDeliveryRetries = 2
)

func (sp *Super) routerAckWait() time.Duration {
	if sp != nil && sp.routerAckDelay > 0 {
		return sp.routerAckDelay
	}
	return defaultRouterAckDelay
}

type routerUserMsg struct {
	seq       int
	text      string
	startedAt int64
}

type routerTranscriptSnap struct {
	hasTranscript  bool
	userCount      int
	userCountExact bool
	recentUsers    []routerUserMsg
}

func (sp *Super) loadRouterTranscript(srv *Server, kind, sess, pane, routerDir string) ([]*Message, int, bool) {
	msgs, userCount, _, ok := sp.loadRouterTranscriptDetailed(srv, kind, sess, pane, routerDir)
	return msgs, userCount, ok
}

func (sp *Super) loadRouterTranscriptDetailed(srv *Server, kind, sess, pane, routerDir string) ([]*Message, int, bool, bool) {
	snap := sp.loadRouterTranscriptSnapshot(srv, kind, sess, pane, routerDir)
	return snap.msgs, snap.userCount, snap.exact, snap.ok
}

type routerTranscriptSnapshot struct {
	msgs               []*Message
	userCount          int
	exact              bool
	format             string
	turnEndClean       bool
	turnEnded          bool // as transcript.turnEnded
	sawExplicitTurnEnd bool
	ok                 bool
}

func (sp *Super) loadRouterTranscriptSnapshot(srv *Server, kind, sess, pane, routerDir string) routerTranscriptSnapshot {
	if sp == nil || srv == nil {
		return routerTranscriptSnapshot{}
	}
	kind = normalizeRouterLiveKind(kind)
	path, format := srv.findTranscript(kind, "id", sess, pane, routerDir)
	if path == "" && sess != "" {
		path, format = srv.findTranscript(kind, "", "", pane, routerDir)
	}
	if path == "" {
		return routerTranscriptSnapshot{}
	}
	sp.transcriptsMu.Lock()
	defer sp.transcriptsMu.Unlock()
	if sp.transcripts == nil {
		sp.transcripts = map[string]*transcript{}
	}
	ck := "router-act|" + path + "|" + format
	tr := sp.transcripts[ck]
	if tr == nil {
		tr = newTranscript(path, format)
		tr.openTail()
		for k := range sp.transcripts {
			if strings.HasPrefix(k, "router-act|") && k != ck {
				delete(sp.transcripts, k)
			}
		}
		sp.transcripts[ck] = tr
	} else {
		tr.update()
	}
	view := tr.view()
	out := make([]*Message, len(view))
	for i, m := range view {
		if m != nil {
			cp := *m
			out[i] = &cp
		}
	}
	exact := (tr.format == "cursor-store" && tr.storeMod != 0) ||
		(tr.format != "cursor-store" && tr.began == 0 && !tr.partial)
	turnEndClean := tr.turnEndClean && tr.turnEndUserCount > 0 && tr.turnEndUserCount == tr.userCount
	return routerTranscriptSnapshot{
		msgs:               out,
		userCount:          tr.userCount,
		exact:              exact,
		format:             tr.format,
		turnEndClean:       turnEndClean,
		turnEnded:          tr.turnEnded || turnEndClean,
		sawExplicitTurnEnd: tr.sawExplicitTurnEnd,
		ok:                 true,
	}
}

func (sp *Super) readRouterTranscriptSnap(srv *Server, kind, sess, pane, routerDir string) routerTranscriptSnap {
	msgs, userCount, exact, ok := sp.loadRouterTranscriptDetailed(srv, kind, sess, pane, routerDir)
	if !ok {
		return routerTranscriptSnap{}
	}
	inView := 0
	for _, m := range msgs {
		if m != nil && m.Kind == "user" {
			inView++
		}
	}
	recent := make([]routerUserMsg, 0, inView)
	seq := userCount - inView
	for _, m := range msgs {
		if m != nil && m.Kind == "user" {
			seq++
			recent = append(recent, routerUserMsg{seq: seq, text: m.Text, startedAt: m.StartedAt})
		}
	}
	return routerTranscriptSnap{
		hasTranscript:  true,
		userCount:      userCount,
		userCountExact: exact,
		recentUsers:    recent,
	}
}

var calicoTriggerTagRe = regexp.MustCompile(`#t\d+\b`)

func isTriggerIDChar(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '-'
}

func hasTriggerIDMarker(text, triggerID string) bool {
	tid := strings.TrimPrefix(strings.TrimSpace(triggerID), "#")
	if tid == "" || text == "" {
		return false
	}
	needle := "#" + tid
	for off := 0; off < len(text); {
		idx := strings.Index(text[off:], needle)
		if idx < 0 {
			return false
		}
		end := off + idx + len(needle)
		if end == len(text) || !isTriggerIDChar(text[end]) {
			return true
		}
		off = end
	}
	return false
}

func userMsgMatchesAnyTrigger(text string, triggerIDs []string) bool {
	for _, tid := range triggerIDs {
		if hasTriggerIDMarker(text, tid) {
			return true
		}
	}
	return false
}

func looksLikeOtherCalicoBatch(text string, wantIDs []string) bool {
	if !calicoTriggerTagRe.MatchString(text) {
		return false
	}
	return !userMsgMatchesAnyTrigger(text, wantIDs)
}

func (sp *Super) routerHasCalicoReplySinceLocked(since time.Time) bool {
	if since.IsZero() {
		return false
	}
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e.At.Before(since) {
			break
		}
		if e.Role == "calico" && len(e.SwitchOptions) == 0 && e.Tone != "peer-note" && e.Tone != "quota-switch" {
			return true
		}
	}
	return false
}

// verifyRouterPendingAck verifies that prompts delivered to the router were
// actually consumed into a turn. It returns true when it took a recovery action
// (sent Enter, re-delivered, handed off to error handling, or requeued) so the
// same tick skips overlapping router deliveries.
func (sp *Super) verifyRouterPendingAck(ctx context.Context, live map[string]liveAgent, routerStale bool, now time.Time) bool {
	if sp == nil || sp.s == nil || sp.s.herdr == nil {
		return false
	}
	sp.mu.Lock()
	if len(sp.routerPendingAck) == 0 || sp.st.Settings.Paused || sp.handoverBusyLocked() || sp.dream != nil || sp.hubUpdating {
		sp.mu.Unlock()
		return false
	}
	a, alive := live[routerName]
	if !alive {
		sp.mu.Unlock()
		return false
	}
	pending := append([]pendingRouterDelivery(nil), sp.routerPendingAck...)
	routerDir := sp.routerDir()
	effKind := sp.effectiveRouterSettingsLocked().RouterKind
	restoring := sp.routerRestoredTurn != nil && sp.routerRestoredTurn.hotRestart
	sp.hubDeliveries++
	sp.mu.Unlock()
	defer sp.finishHubDelivery()
	if !sp.agentReadyForDelivery(ctx, routerName, a, routerStale) {
		return false
	}

	pane := firstNonEmpty(a.Pane, pending[0].PaneID)
	kind := normalizeRouterLiveKind(firstNonEmpty(a.Kind, pending[0].Kind, effKind))
	sess := firstNonEmpty(a.Session, pending[0].Session)
	snap := sp.readRouterTranscriptSnapBounded(ctx, sp.s, kind, sess, pane, routerDir)

	confirmed := make([]string, len(pending))
	claimedSeq := map[int]bool{}
	maxClaimedSeq := 0
	if snap.hasTranscript {
		for i, ack := range pending {
			if len(ack.TriggerIDs) == 0 {
				continue
			}
			minMs := ack.DeliveredAt.Add(-5 * time.Second).UnixMilli()
			for _, u := range snap.recentUsers {
				if u.seq <= ack.PreUserCnt && (u.startedAt == 0 || u.startedAt < minMs) {
					continue
				}
				if userMsgMatchesAnyTrigger(u.text, ack.TriggerIDs) {
					confirmed[i] = "transcript-id"
					claimedSeq[u.seq] = true
					if u.seq > maxClaimedSeq {
						maxClaimedSeq = u.seq
					}
					break
				}
			}
		}
		for i, ack := range pending {
			if confirmed[i] != "" || snap.userCount <= ack.PreUserCnt {
				continue
			}
			matched := false
			for _, u := range snap.recentUsers {
				if u.seq <= ack.PreUserCnt || claimedSeq[u.seq] {
					continue
				}
				if len(ack.TriggerIDs) > 0 && looksLikeOtherCalicoBatch(u.text, ack.TriggerIDs) {
					continue
				}
				claimedSeq[u.seq] = true
				if u.seq > maxClaimedSeq {
					maxClaimedSeq = u.seq
				}
				matched = true
				break
			}
			if !matched && len(snap.recentUsers) == 0 {
				matched = true
				if snap.userCount > maxClaimedSeq {
					maxClaimedSeq = snap.userCount
				}
			}
			if matched {
				confirmed[i] = "transcript-count"
			}
		}
	}

	routerWorking := a.Status == "working" && !routerStale
	routerIdle := routerAtIdleBoundary(a.Status, routerStale)

	var due *pendingRouterDelivery
	sp.mu.Lock()
	askPermissions := sp.st.Settings.AskPermissions
	confirmedBySeq := map[uint64]string{}
	for i, ack := range pending {
		reason := confirmed[i]
		txBacked := snap.hasTranscript || ack.PreUserCnt > 0
		if reason == "" {
			if !txBacked && sp.routerHasCalicoReplySinceLocked(ack.DeliveredAt) {
				reason = "calico-reply"
			} else if !txBacked && routerWorking && (!ack.WasMidTurn || ack.MidTurnSettled) {
				reason = "working"
			}
		}
		if reason != "" {
			confirmedBySeq[ack.Seq] = reason
			log.Printf("router delivery acked (%s): triggers=%v pane=%s mid_turn=%v attempt=%d elapsed=%s",
				reason, ack.TriggerIDs, firstNonEmpty(pane, ack.PaneID), ack.WasMidTurn, ack.Attempts, now.Sub(ack.DeliveredAt).Round(time.Millisecond))
		}
	}
	kept := sp.routerPendingAck[:0]
	for _, cur := range sp.routerPendingAck {
		if _, ok := confirmedBySeq[cur.Seq]; ok {
			continue
		}
		if maxClaimedSeq > 0 && cur.PreUserCnt < maxClaimedSeq {
			cur.PreUserCnt = maxClaimedSeq
		}
		if routerWorking {
			if !cur.WasMidTurn || cur.MidTurnSettled {
				cur.ObservedWorking = true
			} else {
				// Still finishing the turn that was already active on mid-turn send;
				// defer the idle ack timer until that turn completes.
				cur.DeliveredAt = now
			}
		} else if routerIdle && cur.WasMidTurn {
			cur.MidTurnSettled = true
		}
		kept = append(kept, cur)
	}
	if len(kept) == 0 {
		sp.clearRouterPendingAcksLocked()
	} else {
		sp.routerPendingAck = kept
		if routerIdle {
			wait := sp.routerAckWait()
			for i := range sp.routerPendingAck {
				if now.Sub(sp.routerPendingAck[i].DeliveredAt) >= wait {
					cp := sp.routerPendingAck[i]
					due = &cp
					break
				}
				if restoring {
					break // let the oldest unfinished delivery settle first
				}
			}
		}
	}
	sp.mu.Unlock()

	if due == nil {
		return false
	}
	checkPane := firstNonEmpty(pane, due.PaneID)
	if checkPane == "" {
		return false
	}
	rr, err := sp.s.herdr.Read(ctx, checkPane, "detection", "text", 0)
	if err != nil {
		return false
	}
	wall, hasWall, screenErr := sp.inspectRouterScreen(ctx, checkPane, rr.Text, due.Prompt)
	if hasWall {
		log.Printf("router delivery ack: auth wall on %s (rule=%s); hand off to router error path (triggers=%v)", checkPane, firstNonEmpty(wall.Rule, classifyCLIAuthRule(wall.Reason)), due.TriggerIDs)
		sp.mu.Lock()
		sp.clearRouterPendingAcksLocked()
		sp.mu.Unlock()
		return true
	}
	if screenErr != "" {
		log.Printf("router delivery ack: screen error on %s; hand off to router error path (triggers=%v)", checkPane, due.TriggerIDs)
		sp.mu.Lock()
		sp.clearRouterPendingAcksLocked()
		sp.mu.Unlock()
		return true
	}
	if screenAsks(rr.Text) {
		log.Printf("router delivery ack deferred (dialog): triggers=%v pane=%s mid_turn=%v attempt=%d elapsed=%s",
			due.TriggerIDs, checkPane, due.WasMidTurn, due.Attempts, now.Sub(due.DeliveredAt).Round(time.Millisecond))
		sp.s.herdr.invalidateScreenProbe(checkPane)
		if !askPermissions {
			sp.trustOwnDir(ctx, checkPane)
		}
		return true
	}
	if screenLooksActivelyWorking(rr.Text) {
		dueTxBacked := snap.hasTranscript || due.PreUserCnt > 0
		if !dueTxBacked {
			log.Printf("router delivery acked (screen-active): triggers=%v pane=%s mid_turn=%v attempt=%d elapsed=%s",
				due.TriggerIDs, checkPane, due.WasMidTurn, due.Attempts, now.Sub(due.DeliveredAt).Round(time.Millisecond))
			sp.mu.Lock()
			sp.removeRouterPendingAckLocked(due.Seq)
			sp.mu.Unlock()
			return false
		}
		log.Printf("router delivery ack deferred (screen-active, awaiting transcript): triggers=%v pane=%s mid_turn=%v attempt=%d elapsed=%s",
			due.TriggerIDs, checkPane, due.WasMidTurn, due.Attempts, now.Sub(due.DeliveredAt).Round(time.Millisecond))
		return true
	}
	if screenHasUnsentPrompt(rr.Text, due.Prompt) && !due.EnterSent {
		if e := sp.s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": checkPane, "keys": []string{"enter"}}, nil); e == nil {
			sentAt := time.Now()
			log.Printf("router delivery send-enter: triggers=%v pane=%s mid_turn=%v attempt=%d elapsed=%s",
				due.TriggerIDs, checkPane, due.WasMidTurn, due.Attempts, now.Sub(due.DeliveredAt).Round(time.Millisecond))
			sp.mu.Lock()
			if idx := sp.findRouterPendingAckLocked(due.Seq); idx >= 0 {
				sp.routerPendingAck[idx].EnterSent = true
				sp.routerPendingAck[idx].DeliveredAt = sentAt
				sp.routerPendingAck[idx].MidTurnSettled = true
			}
			sp.mu.Unlock()
			return true
		}
	}
	if due.Attempts < maxRouterDeliveryRetries {
		e := sp.s.herdr.Prompt(ctx, routerName, due.Prompt)
		if e != nil && routerStale && isAgentBlockedWorkingErr(e) {
			e = sp.s.herdr.PromptPaneDirect(ctx, checkPane, due.Prompt)
		}
		if e == nil {
			retryAt := time.Now()
			log.Printf("router delivery retry: triggers=%v pane=%s mid_turn=%v attempt=%d/%d elapsed=%s",
				due.TriggerIDs, checkPane, due.WasMidTurn, due.Attempts+1, maxRouterDeliveryRetries, now.Sub(due.DeliveredAt).Round(time.Millisecond))
			sp.mu.Lock()
			if idx := sp.findRouterPendingAckLocked(due.Seq); idx >= 0 {
				cur := &sp.routerPendingAck[idx]
				cur.Attempts++
				cur.EnterSent = false
				cur.DeliveredAt = retryAt
				cur.MidTurnSettled = true
				cur.ObservedWorking = false
				cur.PaneID = checkPane
				if cur.Kind == "" {
					cur.Kind = kind
				}
				if cur.Session == "" {
					cur.Session = sess
				}
			}
			sp.routerStaleWorking = false
			sp.routerIdleScreen = screenMark{}
			sp.mu.Unlock()
			return true
		}
		var he *HerdrError
		if errors.As(e, &he) && (he.Code == "agent_blocked" || he.Code == "agent_not_ready") {
			log.Printf("router delivery retry deferred (%s): triggers=%v pane=%s attempt=%d/%d", he.Code, due.TriggerIDs, checkPane, due.Attempts+1, maxRouterDeliveryRetries)
			return false
		}
		log.Printf("router delivery retry failed: triggers=%v pane=%s attempt=%d/%d err=%v", due.TriggerIDs, checkPane, due.Attempts+1, maxRouterDeliveryRetries, e)
		sp.mu.Lock()
		if idx := sp.findRouterPendingAckLocked(due.Seq); idx >= 0 {
			sp.routerPendingAck[idx].Attempts++
			sp.routerPendingAck[idx].EnterSent = false
			sp.routerPendingAck[idx].DeliveredAt = time.Now()
		}
		sp.mu.Unlock()
		return true
	}

	// Retries exhausted: restore queued triggers and surface an explicit alert in chat:main.
	sp.mu.Lock()
	if !sp.removeRouterPendingAckLocked(due.Seq) {
		sp.mu.Unlock()
		return false
	}
	requeued := sp.requeueTriggersForRouterLocked(due.TriggerIDs)
	sp.settleRunningTimerTriggersLocked(due.TriggerIDs, timerRunStatusFailed, "", now)
	if len(due.TriggerIDs) > 0 && len(sp.routerTurnTriggers) > 0 {
		dropSet := map[string]bool{}
		for _, id := range due.TriggerIDs {
			dropSet[id] = true
			delete(sp.routerTurnDeliverAfter, id)
		}
		rem := sp.routerTurnTriggers[:0]
		for _, id := range sp.routerTurnTriggers {
			if !dropSet[id] {
				rem = append(rem, id)
			}
		}
		sp.routerTurnTriggers = rem
		if len(rem) > 0 {
			hasChat := false
			for _, id := range rem {
				if t := sp.findTriggerLocked(id); t != nil && t.Source == "chat" {
					hasChat = true
					break
				}
			}
			sp.routerAskedChat = hasChat
		}
	}
	if len(sp.routerPendingAck) == 0 && len(sp.routerTurnTriggers) == 0 {
		sp.clearRouterActiveTurnLocked()
	}
	// A consumed batch can share this turn with the requeued batch. Keep its
	// turn open so routerSettled records the outcome and releases recovery.
	sp.saveActiveTurnCheckpointLocked()
	log.Printf("router delivery requeued: triggers=%v requeued=%d pane=%s mid_turn=%v attempts=%d elapsed=%s",
		due.TriggerIDs, requeued, checkPane, due.WasMidTurn, due.Attempts, now.Sub(due.DeliveredAt).Round(time.Millisecond))
	text := fmt.Sprintf("Calico 投递消息后连续 %d 次未被终端消费，已将消息放回队列等待重投；可以在终端里检查 Calico 会话，或在 自动化 → 设置 里重启/切换引擎", due.Attempts)
	dup := false
	for i := len(sp.st.Entries) - 1; i >= 0 && i >= len(sp.st.Entries)-6; i-- {
		if e := sp.st.Entries[i]; e.Role == "event" && e.Ref == routerName && e.Tone == "error" && e.Text == text && time.Since(e.At) < 10*time.Minute {
			dup = true
			break
		}
	}
	if !dup {
		e := sp.addEntryLocked("event", mainThread, text, routerName, "error")
		sp.pinEntryChannelLocked(e, sp.resolveTriggersIMChannelLocked(due.TriggerIDs))
	}
	sp.mu.Unlock()
	sp.flush()
	return true
}

func (sp *Super) findRouterPendingAckLocked(seq uint64) int {
	for i := range sp.routerPendingAck {
		if sp.routerPendingAck[i].Seq == seq {
			return i
		}
	}
	return -1
}

func (sp *Super) isTriggerPendingRouterAckLocked(tid string) bool {
	tid = strings.TrimPrefix(strings.TrimSpace(tid), "#")
	if sp == nil || tid == "" {
		return false
	}
	for _, ack := range sp.routerPendingAck {
		for _, id := range ack.TriggerIDs {
			if strings.TrimPrefix(strings.TrimSpace(id), "#") == tid {
				return true
			}
		}
	}
	return false
}

func (sp *Super) removeRouterPendingAckLocked(seq uint64) bool {
	idx := sp.findRouterPendingAckLocked(seq)
	if idx < 0 {
		return false
	}
	sp.routerPendingAck = append(sp.routerPendingAck[:idx], sp.routerPendingAck[idx+1:]...)
	if len(sp.routerPendingAck) == 0 {
		sp.clearRouterPendingAcksLocked()
	}
	return true
}

func (sp *Super) clearRouterPendingAcksLocked() {
	sp.routerPendingAck = nil
	if sp.routerRestoredTurn != nil && sp.routerRestoredTurn.hotRestart {
		sp.routerRestoredTurn = nil
	}
	sp.notifyPendingUpdateWakeLocked()
}

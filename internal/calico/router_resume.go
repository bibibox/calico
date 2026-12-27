package calico

import (
	"context"
	"errors"
	"log"
	"time"
)

// Router session recovery. A canonical router session lost without an
// intentional restart (machine shutdown, herdr gone) is reopened natively on
// the next wake. When it cannot be, it takes the lightweight rotation the
// long-idle path uses: archived unflushed for the dream, and the fresh
// session's first prompt says it was cut off before any handover.

const (
	// routerResumeConfirmAfter: a resumed router seen alive this long has its
	// session back. Lost again before that, the resume counts as failed.
	routerResumeConfirmAfter = 30 * time.Second
	routerInterruptedReason  = "interrupted"
)

// retireRouterResumeLocked marks the canonical session as ended on purpose so
// no wake resumes it. Caller holds sp.mu.
func (sp *Super) retireRouterResumeLocked() {
	if c := sp.routerCanonicalLocked(); c != nil && (!c.NoResume || !c.ResumeAt.IsZero()) {
		next := *c
		next.NoResume, next.ResumeAt = true, time.Time{}
		sp.setRouterCanonicalLocked(&next)
	}
}

// markRouterResumedLocked stamps the just-recorded canonical launch as a
// resume awaiting confirmation. Caller holds sp.mu.
func (sp *Super) markRouterResumedLocked(now time.Time) {
	if c := sp.routerCanonicalLocked(); c != nil {
		next := *c
		next.ResumeAt = now
		sp.setRouterCanonicalLocked(&next)
	}
}

// lostRouterLocked is the canonical session a wake should recover, or nil
// when there is none or it ended on purpose. Caller holds sp.mu.
func (sp *Super) lostRouterLocked() *routerCanonicalState {
	c := sp.routerCanonicalLocked()
	if c == nil || c.NoResume || sp.handover != nil {
		return nil
	}
	cp := *c
	return &cp
}

// routerSessionUsed: something was said in lost's session, in its terminal
// maybe, as Calico has given it nothing yet (Fresh).
func (sp *Super) routerSessionUsed(lost *routerCanonicalState) bool {
	if sp.s == nil || lost.Session == "" {
		return false
	}
	path, format := sp.s.findTranscript(lost.Kind, "id", lost.Session, "", "")
	if path == "" {
		return false
	}
	tr := newTranscript(path, format)
	tr.openTail()
	return tr.userCount > 0
}

// planRouterWake decides how a woken router treats lost: the session to
// resume natively, or "" to start fresh (after archiving lost when it cannot
// be resumed). abort means herdr could not be checked or a router pane showed
// up meanwhile: nothing is touched, and the next tick decides (adopting that
// router). Called without sp.mu.
func (sp *Super) planRouterWake(ctx context.Context, lost *routerCanonicalState, rkind string) (resume string, abort bool) {
	if lost == nil {
		return "", false
	}
	lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	live, ok := sp.liveLocalRouterAgents(lctx)
	cancel()
	if !ok || len(live) > 0 {
		sp.mu.Lock()
		sp.routerLaunchAt = time.Time{}
		sp.mu.Unlock()
		return "", true
	}
	sess := lost.Session
	if sess != "" && sp.isEndedRouterSession(lost.Kind, sess) {
		return "", false // its handover, rotation or dream already archived it
	}
	if lost.Fresh && !sp.routerSessionUsed(lost) {
		return "", false // never given anything: nothing to resume or file, and its handoff notes are the next one's
	}
	sameKind := lost.Kind == "" || lost.Kind == canonicalSessionKind(rkind)
	// An unconfirmed earlier resume was lost again: never retry the same ID.
	if sess != "" && sameKind && lost.ResumeAt.IsZero() && len(resumeArgs(rkind, sess)) > 0 {
		return sess, false
	}
	sp.archiveLostRouter(lost)
	return "", false
}

// tryResumeRouter launches the router as planned on lost's session. failed
// reports that the CLI quit back to the shell, unable to reopen it: only its
// pane is closed and the attempt is spent, so the caller plans the wake again
// (a router that showed up meanwhile wins, else lost is archived for a fresh
// launch). Anything else goes to the usual launch handling. A start that
// failed before the CLI ran (sign-in, herdr down, no pane) leaves the session
// resumable; one that failed after spends the attempt too.
func (sp *Super) tryResumeRouter(lost *routerCanonicalState, rkind string, plan routerLaunchPlan, session string) (paneID string, failed bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	paneID, _, err = sp.startRouterAgent(ctx, routerName, rkind, plan, session)
	var authErr *CLIAuthRequiredError
	if paneID == "" || errors.As(err, &authErr) || isHerdrUnavailableErr(err) {
		return paneID, false, err
	}
	time.Sleep(routerResumeSettle)
	if !sp.paneBackAtShell(ctx, paneID) {
		var he *HerdrError
		if err != nil && !(errors.As(err, &he) && he.Code == "agent_not_ready") {
			sp.spendRouterResume(lost)
		}
		return paneID, false, err
	}
	log.Printf("router resume failed (kind=%s session=%s pane=%s): %v", rkind, lost.Session, paneID, err)
	sp.closeRouterPaneOnly(context.Background(), paneID, "")
	sp.spendRouterResume(lost)
	return "", true, nil
}

// routerResumeSettle is how long a resumed CLI gets to come up, or to quit:
// herdr answers its start before it runs, its pane still a bare shell. One that
// quits later is lost again before routerResumeConfirmAfter.
var routerResumeSettle = 3 * time.Second

// spendRouterResume records that lost's one resume attempt is used up.
func (sp *Super) spendRouterResume(lost *routerCanonicalState) {
	now := sp.now()
	sp.mu.Lock()
	sp.markRouterResumedLocked(now)
	sp.mu.Unlock()
	lost.ResumeAt = now
}

// paneBackAtShell reports whether only a bare shell runs in pane's
// foreground: the launched CLI quit. A shell running a command (sh -c …) or a
// failed probe counts as no.
func (sp *Super) paneBackAtShell(ctx context.Context, pane string) bool {
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	pi, err := sp.s.herdr.ProcessInfo(pctx, pane)
	if err != nil || len(pi.ForegroundProcesses) == 0 {
		return false
	}
	for _, p := range pi.ForegroundProcesses {
		argv := processArgv(p)
		if len(argv) == 0 {
			argv = []string{p.Name}
		}
		if !shellNamesSet[paneCommandName(argv[0])] || paneShellRunsCommand(argv[1:]) {
			return false
		}
	}
	return true
}

// archiveLostRouter gives up on resuming lost: the lightweight rotation, a
// main-chat note linking the old history when its record exists, and no
// further resume of it.
func (sp *Super) archiveLostRouter(lost *routerCanonicalState) {
	now := sp.now()
	tr := ""
	if lost.Session != "" && sp.s != nil {
		tr, _ = sp.s.findTranscript(lost.Kind, "id", lost.Session, "", sp.routerDir())
	}
	prev := sp.rotateRouterUnflushed(&routerUnflushedPrev{Kind: lost.Kind, Session: lost.Session, Transcript: tr, Reason: routerInterruptedReason},
		tr != "", "Calico · 意外中断的会话（"+now.Format("01-02 15:04")+"）", now)
	text := "Calico 上次的会话意外中断，未能恢复"
	if prev.HistoryRef != "" {
		text += "，点此翻看中断前的对话"
	}
	sp.mu.Lock()
	sp.retireRouterResumeLocked()
	sp.addSilentEntryLocked("event", mainThread, text, prev.HistoryRef, "info")
	sp.mu.Unlock()
	log.Printf("router lost session not resumable (kind=%s session=%s ref=%s)", lost.Kind, lost.Session, prev.HistoryRef)
}

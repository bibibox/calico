package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bibibox/calico/internal/text"
)

// Dreaming: while Calico sleeps (nightly, or on demand) a separate session
// reviews what happened since the last dream (the chat with the human and
// Calico's own session logs), tidies memory/, and performs safe environment
// and resource hygiene (silently cleaning provably safe leftovers while only
// inventorying anything risky for the human). Calico then wakes up in a fresh
// session.

const (
	dreamName                      = "calico-dream"
	dreamLabel                     = "calico · dream"
	activeDreamKVKey               = "active_dream"
	lastDreamOutcomeKVKey          = "last_dream_outcome"
	dreamRecoveryRetryKVKey        = "dream_recovery_retry"
	dreamNightlyWindow             = 3 * time.Hour
	dreamNightlyMaxRecoveryRetries = 1
)

var (
	dreamLaunchTimeout        = 4 * time.Minute
	dreamPromptTimeout        = 90 * time.Second
	dreamPromptFirstTimeout   = 60 * time.Second
	dreamPromptPoll           = 2 * time.Second
	dreamStaleWorkingSettle   = 6 * time.Second
	dreamRelaunchAfterWorking = 20 * time.Second
	dreamRelaunchStaticMin    = 10 * time.Second
	dreamNightlyRetryWaits    = []time.Duration{5 * time.Minute, 15 * time.Minute}
	dreamMaxLaunchAttempts    = 2

	routerStaleLaunchGrace   = 2 * time.Minute
	routerStaleQuietAfter    = 5 * time.Minute
	routerStaleObserveWindow = 20 * time.Second
	routerStaleReadInterval  = 5 * time.Second
	routerStaleScreenSettle  = 15 * time.Second
	routerStaleLongQuiet     = 15 * time.Minute
	routerStaleLongSettle    = 15 * time.Minute
)

var (
	activeInterruptRe = regexp.MustCompile(`(?i)\b(esc|ctrl\+c)\s+to\s+(interrupt|cancel)\b`)
	// A Braille spinner frame stands alone ("⠋") or leads a status line
	// ("⠋ Thinking…"); several Braille cells with only spaces are static art
	// such as Codex's startup logo.
	brailleSpinnerRe     = regexp.MustCompile(`^[\x{2801}-\x{28ff}](?:$|[\s\x{2800}-\x{28ff}]*[^\s\x{2800}-\x{28ff}])`)
	activeGlyphSpinnerRe = regexp.MustCompile(`^[✻✽✢✶✳✺✹✸✷◐◓◑◒◔◕]`)
	completedSummaryRe   = regexp.MustCompile(`(?i)\bfor\s+\d+\s*[hms]\b`)
	activeWorkingVerbRe  = regexp.MustCompile(`(?i)\b(working|thinking|pondering|running|interrupting|connecting|loading|compacting|searching|reading|writing|editing|executing|fetching)\b`)
	agyQueuedFooterRe    = regexp.MustCompile(`(?i)^press up to edit queued messages(?:\s|$)`)
	agyQueuedFollowUpRe  = regexp.MustCompile(`(?i)^▸\s+\S.*\(alt\+m to send immediately\)\s*$`)
	tuiStartupFooterRe   = regexp.MustCompile(`(?i)^(?:[\x{2801}-\x{28ff}✻✽✢✶✳✺✹✸✷◐◓◑◒◔◕•·*]\s+)?waiting\s+for\s+startup(?:\s*(?:\.{1,3}|…)|\s+[·•|—-]\s*(?:esc|ctrl\+c)\s+(?:to\s+)?cancel\b|\s*$)`)
	idlePromptLineRe     = regexp.MustCompile(`(?i)^\s*[❯›>](?:\s*$|\s+(?:try\s+|ask\s+|type\s+|message\s+|what\s+|describe\s+|enter\s+|resend\s+|auto mode:))`)
	idleFooterLineRe     = regexp.MustCompile(`(?i)\?\s*for shortcuts\b|\bshift\+tab to cycle\b|⏎\s*send\b|\bbypass permissions on\b|\baccept edits on\b|\bplan mode on\b|\bauto mode on\b|\b\d{1,3}%\s+context\s+left\b|[·•|]\s*\d{1,3}%\s+left\b`)
	codexPromptLineRe    = regexp.MustCompile(`^\s*›(?:\s*$|\s+\S)`)
	codexNumberedItemRe  = regexp.MustCompile(`^\s*›\s*\d+[.)]\s`)
	codexBootOnlyLineRe  = regexp.MustCompile(`(?i)^(?:booting|starting|loading|initializing|connecting|launching)\b`)
)

func bottomNonEmptyLines(screen string, n int) []string {
	raw := strings.Split(screen, "\n")
	out := make([]string, 0, n)
	for i := len(raw) - 1; i >= 0 && len(out) < n; i-- {
		line := strings.ReplaceAll(raw[i], "\u00a0", " ")
		l := strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "│┃|"))
		if l == "" || strings.Trim(l, "─━═╭╮╰╯┌┐└┘╌┄┈ ") == "" {
			continue
		}
		out = append(out, l)
	}
	return out
}

// hasWorkingSpinnerTitle reports whether a terminal title starts with an
// animated working spinner (e.g. Braille frames left behind in OSC title).
// Static idle glyphs such as Claude's "✳" are intentionally excluded.
func hasWorkingSpinnerTitle(title string) bool {
	for _, r := range strings.TrimSpace(title) {
		if (r >= 0x2801 && r <= 0x28ff) || (r >= 0x25d0 && r <= 0x25d5) {
			return true
		}
		return false
	}
	return false
}

// screenHasQueuedFollowUpWorking reports whether bottom-up lines (from
// bottomNonEmptyLines) show an active queued message cue strictly anchored
// to a real interactive prompt: either "Press up to edit queued messages" in
// the footer below the prompt, or a contiguous "▸ ... (alt+m to send
// immediately)" row directly above the prompt (when no explicit idle footer is
// shown below it). This catches Antigravity's queued-message layout even when
// a long step list pushes the braille spinner out of the bottom scan window.
func screenHasQueuedFollowUpWorking(lines []string) bool {
	promptIdx := slices.IndexFunc(lines[:min(len(lines), 8)], idlePromptLineRe.MatchString)
	if promptIdx < 0 {
		return false
	}
	below := lines[:promptIdx]
	if slices.ContainsFunc(below, agyQueuedFooterRe.MatchString) {
		return true
	}
	if slices.ContainsFunc(below, idleFooterLineRe.MatchString) {
		return false
	}
	for _, l := range lines[promptIdx+1:] {
		if agyQueuedFollowUpRe.MatchString(l) {
			return true
		}
		if !strings.HasPrefix(l, "▸") {
			break
		}
	}
	return false
}

// screenHasQueuedFollowUp reports whether screen displays an active queued
// message cue strictly anchored to a real interactive prompt (and no
// interactive approval/question dialog). Unlike the broader
// screenLooksActivelyWorking, it never matches finished prose above an idle
// prompt + shortcut footer, making it safe for done/idle veto paths.
func screenHasQueuedFollowUp(screen string) bool {
	return screenHasQueuedFollowUpWorking(bottomNonEmptyLines(screen, 12)) && !screenAsks(screen)
}

// screenLooksActivelyWorking reports whether the bottom area of a detection
// screen displays a live working/interrupt cue (as opposed to finished output,
// a static completed-turn summary such as "✻ Worked for 12s", or an active
// interactive approval/question dialog whose footer says "Esc to cancel").
func screenLooksActivelyWorking(screen string) bool {
	lines := bottomNonEmptyLines(screen, 12)
	// A bridge prints its reply right above a bare prompt, with no footer, so
	// a bullet up there is the reply's own ("* took (12s)"), not a status line.
	bareBottom := len(lines) > 0 && (lines[0] == "❯" || lines[0] == "›" || lines[0] == ">")
	matched := false
	for _, l := range lines {
		if activeInterruptRe.MatchString(l) || brailleSpinnerRe.MatchString(l) {
			matched = true
			break
		}
		if activeGlyphSpinnerRe.MatchString(l) {
			if completedSummaryRe.MatchString(l) &&
				!strings.Contains(l, "…") &&
				!strings.Contains(l, "...") &&
				!strings.Contains(l, "↓") {
				continue
			}
			matched = true
			break
		}
		if !bareBottom && (strings.HasPrefix(l, "•") || strings.HasPrefix(l, "·") || strings.HasPrefix(l, "*")) {
			if _, meta, _ := splitCounters(l); meta != "" {
				matched = true
				break
			}
			if activeWorkingVerbRe.MatchString(l) && (strings.Contains(l, "…") || strings.Contains(l, "...")) {
				matched = true
				break
			}
		}
	}
	if !matched && !screenHasQueuedFollowUpWorking(lines) {
		return false
	}
	return !screenAsks(screen)
}

// screenHasStartupFooter reports whether the pane's bottom status bar
// displays a cold-start waiting hint (e.g. "Waiting for startup  · esc cancel").
// Scanning stops at the first composer prompt line so conversation prose or
// quoted examples above an active prompt are never mistaken for a booting bar.
func screenHasStartupFooter(screen string) bool {
	for _, l := range bottomNonEmptyLines(screen, 4) {
		if idlePromptLineRe.MatchString(l) || (codexPromptLineRe.MatchString(l) && !codexNumberedItemRe.MatchString(l)) {
			return false
		}
		if tuiStartupFooterRe.MatchString(l) {
			return true
		}
	}
	return false
}

// screenLooksIdle reports whether a pane's screen positively shows an idle
// prompt or shortcut footer with no dialog, no active working cue, no
// background-task footer, no startup footer, and no bare shell prompt.
func screenLooksIdle(screen string) bool {
	if strings.TrimSpace(screen) == "" {
		return false
	}
	if screenAsks(screen) || screenLooksActivelyWorking(screen) || hasBackground(screen) || screenLooksLikeBareShell(screen) || screenHasStartupFooter(screen) {
		return false
	}
	for _, l := range bottomNonEmptyLines(screen, 8) {
		if idlePromptLineRe.MatchString(l) || idleFooterLineRe.MatchString(l) {
			return true
		}
	}
	return false
}

// screenLooksCodexReady reports whether a detection screen positively displays
// a live, idle Codex interactive composer/footer (no dialog, no auth wall, no
// active working spinner, no bare shell prompt).
func screenLooksCodexReady(screen string) bool {
	if strings.TrimSpace(screen) == "" {
		return false
	}
	if screenAsks(screen) || screenLooksActivelyWorking(screen) || hasBackground(screen) || screenLooksLikeBareShell(screen) || screenHasStartupFooter(screen) {
		return false
	}
	if _, authWall := detectCLIAuthWall(screen); authWall {
		return false
	}
	for _, l := range bottomNonEmptyLines(screen, 8) {
		if idleFooterLineRe.MatchString(l) || idlePromptLineRe.MatchString(l) {
			return true
		}
		if codexPromptLineRe.MatchString(l) && !codexNumberedItemRe.MatchString(l) {
			return true
		}
	}
	return false
}

// screenLooksCodexBooting reports whether a Codex detection screen still shows
// startup/booting output (or a bare shell) without any interactive TUI composer.
func screenLooksCodexBooting(screen string) bool {
	if strings.TrimSpace(screen) == "" || screenLooksCodexReady(screen) {
		return false
	}
	if screenLooksLikeBareShell(screen) || screenHasStartupFooter(screen) {
		return true
	}
	lines := bottomNonEmptyLines(screen, 6)
	if len(lines) == 0 {
		return false
	}
	for _, l := range lines {
		if codexBootOnlyLineRe.MatchString(l) {
			return true
		}
	}
	return false
}

func isAgentBlockedWorkingErr(err error) bool {
	var he *HerdrError
	if !errors.As(err, &he) || he.Code != "agent_blocked" {
		return false
	}
	return strings.Contains(strings.ToLower(he.Message), "working")
}

func isDreamRetryableStartErr(err error) bool {
	if err == nil {
		return false
	}
	if isHerdrUnavailableErr(err) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var he *HerdrError
	if errors.As(err, &he) {
		switch he.Code {
		case "agent_not_ready", "agent_not_found":
			return true
		case "agent_blocked":
			return isAgentBlockedWorkingErr(he)
		}
	}
	return false
}

func friendlyDreamStartError(err error) string {
	if err == nil {
		return "整理记忆暂时没能开始，Calico 已先恢复日常对话，稍后可手动再试"
	}
	var he *HerdrError
	if errors.As(err, &he) {
		low := strings.ToLower(he.Message)
		switch he.Code {
		case "agent_blocked":
			if strings.Contains(low, "working") {
				return "整理记忆暂时没能开始：会话状态一直显示忙碌，多次等待并重建会话后仍未恢复空闲，Calico 已先恢复日常对话，稍后可手动再试"
			}
			return "整理记忆暂时没能开始：整理会话停在了一个需要确认的界面，无法自动继续，Calico 已先恢复日常对话"
		case "agent_not_ready", "agent_not_found":
			return "整理记忆暂时没能开始：整理会话启动超时，重试后仍未就绪，Calico 已先恢复日常对话，稍后可手动再试"
		case "machine_offline":
			return "整理记忆暂时没能开始：运行环境暂时离线，Calico 已先恢复日常对话"
		}
	}
	if isHerdrUnavailableErr(err) {
		return "整理记忆暂时没能开始：本地终端服务暂时不可用，Calico 已先恢复日常对话，稍后可手动再试"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "整理记忆暂时没能开始：等待整理会话就绪超时，Calico 已先恢复日常对话，稍后可手动再试"
	}
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		return "整理记忆暂时没能开始，Calico 已先恢复日常对话，稍后可手动再试"
	}
	return "整理记忆暂时没能开始：" + msg
}

func (sp *Super) lastCalicoReplyAtLocked() time.Time {
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		if sp.st.Entries[i].Role == "calico" {
			return sp.st.Entries[i].At
		}
	}
	return time.Time{}
}

func (sp *Super) routerStalePane() (string, bool) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.routerWorkingPane, sp.routerStaleWorking
}

// detectRouterStaleWorking distinguishes a genuinely busy router turn from a
// false "working" status (e.g. a leftover spinner glyph in the terminal title
// after an earlier session switch or finished turn).
func (sp *Super) detectRouterStaleWorking(ctx context.Context, live map[string]liveAgent, now time.Time) bool {
	a, alive := live[routerName]
	if !alive || a.Status != "working" || a.Pane == "" {
		sp.mu.Lock()
		sp.routerWorkingSince = time.Time{}
		sp.routerWorkingPane = ""
		sp.routerIdleScreen = screenMark{}
		sp.routerIdleCheckedAt = time.Time{}
		sp.routerStaleWorking = false
		sp.mu.Unlock()
		return false
	}
	sp.mu.Lock()
	if sp.handoverBusyLocked() || sp.dream != nil {
		sp.routerIdleScreen = screenMark{}
		sp.routerStaleWorking = false
		sp.mu.Unlock()
		return false
	}
	if sp.routerWorkingSince.IsZero() || sp.routerWorkingPane != a.Pane {
		sp.routerWorkingSince = now
		sp.routerWorkingPane = a.Pane
		sp.routerIdleScreen = screenMark{}
		sp.routerIdleCheckedAt = time.Time{}
		sp.routerStaleWorking = false
	}
	if !sp.routerLaunchAt.IsZero() && now.Sub(sp.routerLaunchAt) < routerStaleLaunchGrace {
		sp.routerIdleScreen = screenMark{}
		sp.routerStaleWorking = false
		sp.mu.Unlock()
		return false
	}
	lastReplyAt := sp.lastCalicoReplyAtLocked()
	recentTurn := !sp.routerAskedAt.IsZero() && now.Sub(sp.routerAskedAt) < routerStaleQuietAfter
	recentReply := !lastReplyAt.IsZero() && now.Sub(lastReplyAt) < routerStaleQuietAfter
	if recentTurn || recentReply || now.Sub(sp.routerWorkingSince) < routerStaleObserveWindow {
		sp.routerIdleScreen = screenMark{}
		sp.routerStaleWorking = false
		sp.mu.Unlock()
		return false
	}
	if !sp.routerIdleCheckedAt.IsZero() && now.Sub(sp.routerIdleCheckedAt) < routerStaleReadInterval {
		stale := sp.routerStaleWorking
		sp.mu.Unlock()
		return stale
	}
	sp.routerIdleCheckedAt = now
	longQuiet := (sp.routerAskedAt.IsZero() || now.Sub(sp.routerAskedAt) >= routerStaleLongQuiet) &&
		(lastReplyAt.IsZero() || now.Sub(lastReplyAt) >= routerStaleLongQuiet) &&
		(sp.routerLaunchAt.IsZero() || now.Sub(sp.routerLaunchAt) >= routerStaleLongQuiet)
	workingSince := sp.routerWorkingSince
	sp.mu.Unlock()

	if sp.s == nil || sp.s.herdr == nil {
		return false
	}
	res, err := sp.s.herdr.Read(ctx, a.Pane, "detection", "text", 0)
	if err != nil {
		sp.mu.Lock()
		stale := sp.routerStaleWorking
		sp.mu.Unlock()
		return stale
	}
	if screenAsks(res.Text) || screenLooksActivelyWorking(res.Text) || hasBackground(res.Text) {
		sp.mu.Lock()
		sp.routerIdleScreen = screenMark{}
		sp.routerStaleWorking = false
		sp.mu.Unlock()
		return false
	}
	idlePrompt := screenLooksIdle(res.Text)
	spinnerTitleFallback := !idlePrompt && longQuiet && hasWorkingSpinnerTitle(a.TerminalTitle)
	if !idlePrompt && !spinnerTitleFallback {
		sp.mu.Lock()
		sp.routerIdleScreen = screenMark{}
		sp.routerStaleWorking = false
		sp.mu.Unlock()
		return false
	}
	h := progressHash(res.Text)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.routerWorkingPane != a.Pane {
		return false
	}
	if sp.routerIdleScreen.hash != h {
		sp.routerIdleScreen = screenMark{hash: h, since: now}
		sp.routerStaleWorking = false
		return false
	}
	needSettle := routerStaleScreenSettle
	if !idlePrompt {
		needSettle = routerStaleLongSettle
	}
	if now.Sub(sp.routerIdleScreen.since) >= needSettle {
		if !sp.routerStaleWorking {
			log.Printf("router: stale working detected on %s (title=%q, idle_prompt=%v, static=%s, working_since=%s)",
				a.Pane, a.TerminalTitle, idlePrompt, now.Sub(sp.routerIdleScreen.since).Round(time.Second), now.Sub(workingSince).Round(time.Second))
		}
		sp.routerStaleWorking = true
	}
	return sp.routerStaleWorking
}

type activeDreamMarker struct {
	At     time.Time `json:"at"`
	Reason string    `json:"reason,omitempty"`
}

type dreamRecoveryRetry struct {
	Day   string `json:"day"`
	Count int    `json:"count"`
}

type dreamFileStamp struct {
	modTime time.Time
	size    int64
}

type dreamRun struct {
	at        time.Time
	started   bool // the dream session is up and has its prompt
	worked    bool
	idleAt    time.Time
	missingAt time.Time
	reason    string
	window    int // its model's context window in tokens (dreamWindowLocked)
	pane      string
	baseline  map[string]dreamFileStamp
	blockedAt time.Time
	told      bool
}

// observe takes one status sample of a prompted Dream session and says
// whether the session is over and whether it did its work: idle a few seconds after working, gone after working, gone
// 15 seconds without ever working, or idle two minutes without ever working.
func (d *dreamRun) observe(alive bool, status string, now time.Time) (done, ok bool) {
	if alive {
		d.missingAt = time.Time{}
	} else if !d.worked && d.missingAt.IsZero() {
		d.missingAt = now
	}
	switch {
	case alive && status == "working":
		d.worked, d.idleAt = true, time.Time{}
	case alive && (status == "idle" || status == "done") && d.idleAt.IsZero():
		d.idleAt = now
	}
	idle := !d.idleAt.IsZero()
	switch {
	case d.worked && idle && now.Sub(d.idleAt) > 6*time.Second:
		return true, true
	case !alive && d.worked,
		!alive && !d.worked && !d.missingAt.IsZero() && now.Sub(d.missingAt) > 15*time.Second,
		!d.worked && idle && now.Sub(d.idleAt) > 2*time.Minute:
		return true, d.worked
	}
	return false, d.worked
}

// dreamSession is the Dream's agent session, which Calico launches in a
// workspace of its own, prompts once and watches to its end.
type dreamSession struct {
	kind, name, label, dir string
	args                   []string // launch flags
}

func (sp *Super) personalDreamSession(kind string, args []string) dreamSession {
	return dreamSession{kind: kind, name: dreamName, label: dreamLabel, dir: sp.routerDir(), args: args}
}

func (sp *Super) dreaming() bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.dream != nil
}

func (sp *Super) lastDream() time.Time {
	if sp.db == nil {
		return time.Time{}
	}
	var raw string
	if sp.db.QueryRow(`SELECT v FROM kv WHERE k='last_dream'`).Scan(&raw) == nil {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			return t
		}
	}
	return time.Time{}
}

func (sp *Super) setLastDream(t time.Time) {
	if sp.db == nil {
		return
	}
	sp.db.Exec(`INSERT INTO kv(k,v) VALUES('last_dream',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, t.Format(time.RFC3339))
}

func (sp *Super) setLastDreamOutcome(outcome string) {
	if sp.db == nil || outcome == "" {
		return
	}
	sp.db.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, lastDreamOutcomeKVKey, outcome)
}

func (sp *Super) setActiveDream(at time.Time, reason string) {
	if sp.db == nil {
		return
	}
	b, err := json.Marshal(activeDreamMarker{At: at, Reason: reason})
	if err != nil {
		return
	}
	sp.db.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, activeDreamKVKey, string(b))
}

func (sp *Super) clearActiveDream() {
	if sp.db == nil {
		return
	}
	sp.db.Exec(`DELETE FROM kv WHERE k=?`, activeDreamKVKey)
}

func (sp *Super) loadActiveDream() (activeDreamMarker, bool) {
	if sp.db == nil {
		return activeDreamMarker{}, false
	}
	var raw string
	if sp.db.QueryRow(`SELECT v FROM kv WHERE k=?`, activeDreamKVKey).Scan(&raw) != nil || strings.TrimSpace(raw) == "" {
		return activeDreamMarker{}, false
	}
	var m activeDreamMarker
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return activeDreamMarker{}, true
	}
	return m, true
}

func (sp *Super) loadDreamRecoveryRetries(day string) int {
	if sp.db == nil || day == "" {
		return 0
	}
	var raw string
	if sp.db.QueryRow(`SELECT v FROM kv WHERE k=?`, dreamRecoveryRetryKVKey).Scan(&raw) != nil || strings.TrimSpace(raw) == "" {
		return 0
	}
	var rec dreamRecoveryRetry
	if err := json.Unmarshal([]byte(raw), &rec); err != nil || rec.Day != day || rec.Count < 0 {
		return 0
	}
	return rec.Count
}

func (sp *Super) saveDreamRecoveryRetries(day string, count int) {
	if sp.db == nil || day == "" {
		return
	}
	b, err := json.Marshal(dreamRecoveryRetry{Day: day, Count: count})
	if err != nil {
		return
	}
	sp.db.Exec(`INSERT INTO kv(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, dreamRecoveryRetryKVKey, string(b))
}

func (sp *Super) clearDreamRecoveryRetries() {
	if sp.db == nil {
		return
	}
	sp.db.Exec(`DELETE FROM kv WHERE k=?`, dreamRecoveryRetryKVKey)
}

// recoverActiveDream cleans up any orphan dream workspace left behind if the
// hub restarted mid-dream and clears the SQLite active_dream marker. If a
// nightly dream is interrupted within its 3-hour window, it allows at most one
// persisted automatic retry for the day before advancing the nightly watermark
// to stop crash loops.
func (sp *Super) recoverActiveDream(ctx context.Context) {
	if sp.WorkerRecoveryBlocked() {
		sp.mu.Lock()
		sp.activeDreamPending = false
		sp.mu.Unlock()
		return
	}
	marker, ok := sp.loadActiveDream()
	if !ok {
		sp.mu.Lock()
		sp.activeDreamPending = false
		sp.mu.Unlock()
		return
	}
	sp.mu.Lock()
	if sp.dream != nil {
		sp.activeDreamPending = false
		sp.mu.Unlock()
		return
	}
	sp.mu.Unlock()

	closed := 0
	if sp.s != nil && sp.s.herdr != nil {
		wss, err := sp.s.herdr.workspacesOnMachine(ctx, "")
		if err != nil {
			// Keep the marker until herdr responds so orphan workspaces are not leaked.
			sp.mu.Lock()
			sp.activeDreamPending = true
			sp.mu.Unlock()
			return
		}
		for _, ws := range wss {
			if _, m := split(ws.ID); ws.Label == dreamLabel && m == "" {
				if sp.s.herdr.Call(ctx, "workspace.close", map[string]any{"workspace_id": ws.ID}, nil) == nil {
					closed++
				}
			}
		}
	}
	if ctx.Err() != nil {
		sp.mu.Lock()
		sp.activeDreamPending = true
		sp.mu.Unlock()
		return
	}

	now := sp.now()
	sp.clearActiveDream()
	retryingNightly := false
	if marker.Reason == "nightly" {
		sp.mu.Lock()
		winStart, winEnd, enabled := sp.nightlyDreamWindowLocked(now)
		sp.mu.Unlock()
		inWindow := false
		day := ""
		if enabled && !marker.At.IsZero() &&
			!now.Before(winStart) && !now.After(winEnd) &&
			!marker.At.Before(winStart) && now.Sub(marker.At) <= dreamNightlyWindow {
			inWindow = true
			day = winStart.Format("2006-01-02")
		}
		if inWindow {
			if retries := sp.loadDreamRecoveryRetries(day); retries < dreamNightlyMaxRecoveryRetries {
				sp.saveDreamRecoveryRetries(day, retries+1)
				retryingNightly = true
			}
		}
		if !retryingNightly {
			wm := now
			if !marker.At.IsZero() && now.Sub(marker.At) > dreamNightlyWindow {
				wm = marker.At
			}
			if sp.lastDream().Before(wm) {
				sp.setLastDream(wm)
			}
		}
	}
	sp.setLastDreamOutcome("recovered")
	sp.recordDreamRun(now, "recovered", "")
	sp.mu.Lock()
	sp.activeDreamPending = false
	if closed > 0 {
		sp.routerLaunchAt = time.Time{}
		msg := "Hub 重启后已自动清理上次未完成的整理记忆工作区"
		if retryingNightly {
			msg = "Hub 重启后已自动清理上次未完成的整理记忆工作区，窗口内将自动补跑一次"
		}
		sp.addMaintEventLocked(msg, "")
	}
	sp.mu.Unlock()
	log.Printf("dream: recovered active_dream marker after hub restart (closed=%d, reason=%s, retry=%v)", closed, marker.Reason, retryingNightly)
}

// dreamAtLocked parses the nightly time ("04:00" by default; "off" disables).
func (sp *Super) dreamAtLocked() (h, m int, ok bool) {
	v := sp.st.Settings.DreamAt
	if v == "" {
		v = "04:00"
	}
	if v == "off" {
		return 0, 0, false
	}
	if _, err := fmt.Sscanf(v, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 4, 0, true
	}
	return h, m, true
}

// nextDream is when the nightly dream is due next (zero when off).
func (sp *Super) nextDream(now time.Time) time.Time {
	sp.mu.Lock()
	t, end, ok := sp.nightlyDreamWindowLocked(now)
	sp.mu.Unlock()
	if !ok {
		return time.Time{}
	}
	if !sp.lastDream().Before(t) || now.After(end) {
		t = t.AddDate(0, 0, 1)
	}
	return t
}

// somethingHappenedLocked: was there any conversation since t?
func (sp *Super) somethingHappenedLocked(t time.Time) bool {
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e.At.Before(t) {
			return false
		}
		if e.Role == "user" || e.Role == "calico" {
			return true
		}
	}
	return false
}

// nightlyDreamWindowLocked returns today's 3-hour nightly dream window
// [start, end], or yesterday's while it still runs past midnight; one that had
// begun when its time was set is the next day's (ok=false when dreaming is
// disabled).
func (sp *Super) nightlyDreamWindowLocked(now time.Time) (start, end time.Time, ok bool) {
	h, m, enabled := sp.dreamAtLocked()
	if !enabled {
		return time.Time{}, time.Time{}, false
	}
	start = time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	if last := start.AddDate(0, 0, -1); !now.After(last.Add(dreamNightlyWindow)) {
		start = last
	}
	if !start.After(sp.st.Settings.DreamSetAt) {
		start = start.AddDate(0, 0, 1)
	}
	return start, start.Add(dreamNightlyWindow), true
}

// scheduleNightlyDreamRetryLocked defers the next nightly dream attempt with
// bounded backoff while still inside today's nightly window.
func (sp *Super) scheduleNightlyDreamRetryLocked(now time.Time) (scheduled bool, attempt, max int, wait time.Duration) {
	if len(dreamNightlyRetryWaits) == 0 {
		return false, 0, 0, 0
	}
	winStart, winEnd, ok := sp.nightlyDreamWindowLocked(now)
	if !ok || now.Before(winStart) {
		return false, 0, len(dreamNightlyRetryWaits), 0
	}
	today := winStart.Format("2006-01-02")
	if sp.dreamRetryDay != today {
		sp.dreamRetryDay = today
		sp.dreamNightlyRetries = 0
	}
	max = len(dreamNightlyRetryWaits)
	if sp.dreamNightlyRetries >= max {
		return false, sp.dreamNightlyRetries, max, 0
	}
	wait = dreamNightlyRetryWaits[sp.dreamNightlyRetries]
	if !now.Add(wait).Before(winEnd) {
		return false, sp.dreamNightlyRetries, max, 0
	}
	sp.dreamNightlyRetries++
	sp.dreamRetryAfter = now.Add(wait)
	return true, sp.dreamNightlyRetries, max, wait
}

func (sp *Super) resetNightlyDreamRetryLocked() {
	sp.dreamRetryAfter = time.Time{}
	sp.dreamNightlyRetries = 0
	sp.dreamRetryDay = ""
}

func formatDreamRetryWait(d time.Duration) string {
	if d >= time.Minute {
		mins := int((d + 30*time.Second) / time.Minute)
		if mins < 1 {
			mins = 1
		}
		return fmt.Sprintf("%d 分钟", mins)
	}
	secs := int((d + 500*time.Millisecond) / time.Second)
	if secs < 1 {
		secs = 1
	}
	return fmt.Sprintf("%d 秒", secs)
}

func (sp *Super) snapshotDreamJournals() map[string]dreamFileStamp {
	dir := filepath.Join(sp.routerDir(), "dreams")
	entries, err := os.ReadDir(dir)
	snap := make(map[string]dreamFileStamp)
	if err != nil {
		return snap
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			continue
		}
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			snap[e.Name()] = dreamFileStamp{modTime: info.ModTime(), size: info.Size()}
		}
	}
	return snap
}

func isNonEmptyDreamJournal(path string) (os.FileInfo, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, false
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(b)) == "" {
		return nil, false
	}
	return info, true
}

// findDreamJournal verifies that this run produced or updated a non-empty
// dreams/*.md journal file. It checks the expected timestamped path first and,
// when a pre-run baseline snapshot exists, also accepts any newly created or
// modified dreams/*.md file written during the run.
func (sp *Super) findDreamJournal(at time.Time, baseline map[string]dreamFileStamp) (string, bool) {
	if sp == nil {
		return "", false
	}
	dreamsDir := filepath.Join(sp.routerDir(), "dreams")
	changed := func(name string, info os.FileInfo) bool {
		if baseline == nil {
			return true
		}
		prev, existed := baseline[name]
		if !existed {
			return true
		}
		return !info.ModTime().Equal(prev.modTime) || info.Size() != prev.size
	}
	if !at.IsZero() {
		expectedName := journalName(at) + ".md"
		expectedPath := filepath.Join(dreamsDir, expectedName)
		if info, ok := isNonEmptyDreamJournal(expectedPath); ok && changed(expectedName, info) {
			return expectedPath, true
		}
	}
	if baseline == nil {
		return "", false
	}
	entries, err := os.ReadDir(dreamsDir)
	if err != nil {
		return "", false
	}
	var bestPath string
	var bestMod time.Time
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(name), ".md") {
			continue
		}
		p := filepath.Join(dreamsDir, name)
		info, ok := isNonEmptyDreamJournal(p)
		if !ok || !changed(name, info) {
			continue
		}
		if bestPath == "" || info.ModTime().After(bestMod) || (info.ModTime().Equal(bestMod) && name > filepath.Base(bestPath)) {
			bestPath = p
			bestMod = info.ModTime()
		}
	}
	return bestPath, bestPath != ""
}

func (sp *Super) inspectDreamPaneError(ctx context.Context, pane string) (msg string, isAuthWall bool) {
	if sp == nil || sp.s == nil || sp.s.herdr == nil || pane == "" {
		return "", false
	}
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rr, err := sp.s.herdr.Read(readCtx, pane, "recent_unwrapped", "text", 40)
	if err != nil {
		return "", false
	}
	wall, hasWall, stopMsg := inspectWorkerScreen(rr.Text, "", cliAuthDetectOptions{})
	if hasWall {
		return clip(trimWorkerErrorLine(wall.Reason), 200), true
	}
	if stopMsg != "" {
		return classifyWorkerAPIError(stopMsg).Message, false
	}
	return "", false
}

// isDreamNonRetryableError reports whether an incomplete dream hit a permanent
// error (auth wall, invalid key/model, context limit, content block, or hard
// quota exhaustion) that should not consume nightly backoff retries.
func isDreamNonRetryableError(msg string, isAuthWall bool) bool {
	if isAuthWall {
		return true
	}
	clean := strings.TrimSpace(msg)
	if clean == "" {
		return false
	}
	if isRegionRestrictedError(clean) || isTransientNotFoundError(clean) {
		return false
	}
	return isWorkerContentBlockedError(clean) || workerNonRetryableRe.MatchString(clean) || isQuotaExhaustedError(clean)
}

// checkDream runs every tick: drives a dream in progress, or starts the nightly one.
func (sp *Super) checkDream(ctx context.Context, live map[string]liveAgent, queued, routerStale bool) {
	sp.mu.Lock()
	if sp.workerRecoveryBlocked {
		sp.mu.Unlock()
		return
	}
	d := sp.dream
	pendingRecovery := sp.activeDreamPending
	sp.mu.Unlock()
	if pendingRecovery && d == nil {
		sp.recoverActiveDream(ctx)
		sp.mu.Lock()
		stillPending := sp.activeDreamPending
		sp.mu.Unlock()
		if stillPending {
			return
		}
	}
	if d != nil {
		sp.driveDream(ctx, d, live)
		return
	}
	now := sp.now()
	next := sp.nextDream(now)
	if next.IsZero() || now.Before(next) || now.After(next.Add(dreamNightlyWindow)) {
		return
	}
	a, alive := live[routerName]
	sp.mu.Lock()
	if !sp.dreamRetryAfter.IsZero() && now.Before(sp.dreamRetryAfter) {
		sp.mu.Unlock()
		return
	}
	routerBusy := alive && a.Status != "idle" && a.Status != "done" && !(a.Status == "working" && routerStale)
	askedBusy := (!sp.routerAskedAt.IsZero() && !routerStale) || sp.routerRetrying || sp.routerNudgeInFlight != nil
	busy := sp.handoverBusyLocked() || sp.routerOverlappedClosings > 0 || sp.isHubUpdatingLocked() || sp.st.Settings.Paused || queued || askedBusy || routerBusy
	happened := sp.somethingHappenedLocked(sp.lastDream())
	sp.mu.Unlock()
	if busy {
		return
	}
	if !happened {
		sp.setLastDream(now) // a quiet day: nothing to dream about
		sp.setLastDreamOutcome("skipped")
		sp.recordDreamRun(now, "skipped", "")
		return
	}
	if alive && a.Status == "working" && routerStale {
		log.Printf("dream: router %s appears stale-working (title=%q); proceeding with nightly dream", a.Pane, a.TerminalTitle)
	}
	sp.StartDream(ctx, "nightly")
}

// StartDream puts Calico to sleep and starts the dream session.
func (sp *Super) StartDream(ctx context.Context, reason string) error {
	sp.mu.Lock()
	if sp.isHubUpdatingLocked() {
		sp.mu.Unlock()
		return errors.New("Hub 正在更新重启，请稍后再整理记忆")
	}
	if sp.dream != nil || sp.handoverBusyLocked() {
		sp.mu.Unlock()
		return errors.New("Calico 正在整理记忆")
	}
	at := sp.now()
	d := &dreamRun{at: at, reason: reason, window: sp.dreamWindowLocked()} // now: a tick clears routerUsage while it dreams
	sp.dream = d
	kind := sp.st.Settings.RouterKind
	args := sp.dreamArgsLocked()
	var entry *Entry
	if reason != "nightly" {
		entry = sp.addMaintEventLocked("Calico 睡一会儿，回顾最近的对话、整理记忆（做梦）", "")
	}
	sp.mu.Unlock()
	sp.setActiveDream(at, reason)

	go func() {
		bg, cancel := context.WithTimeout(context.Background(), dreamLaunchTimeout)
		defer cancel()
		var preDreamRef string
		fail := func(err error) {
			log.Printf("dream (%s): %v", reason, err)
			sp.closeDreamWorkspaces(context.Background())
			sp.clearActiveDream()
			nowFail := sp.now()
			retryScheduled := false
			sp.mu.Lock()
			if sp.dream == d {
				sp.dream = nil
			}
			sp.routerLaunchAt = time.Time{}
			sp.resetRouterTurnStateLocked()
			sp.resetRouterBaselineLocked(true)
			skipEnsureRouter := sp.isHubUpdatingLocked() || sp.hasReadyPendingUpdateLocked()
			if reason == "nightly" && isDreamRetryableStartErr(err) {
				if okRetry, attempt, max, wait := sp.scheduleNightlyDreamRetryLocked(nowFail); okRetry {
					retryScheduled = true
					log.Printf("dream: nightly start deferred (%d/%d), retrying in %s", attempt, max, wait)
				}
			}
			if !retryScheduled {
				if reason == "nightly" {
					sp.resetNightlyDreamRetryLocked()
				}
				sp.addSilentEntryLocked("event", mainThread, friendlyDreamStartError(err), "", "error")
			}
			sp.mu.Unlock()
			if !retryScheduled {
				if reason == "nightly" {
					// Always advance nightly watermark on final failure to avoid a retry spin.
					sp.setLastDream(nowFail)
				}
				sp.setLastDreamOutcome("failed")
				sp.recordDreamRun(nowFail, "failed", friendlyDreamStartError(err))
			}
			if !skipEnsureRouter {
				sp.ensureRouter(context.Background())
			}
			sp.notifyPendingUpdateWake()
		}
		// Calico's current session ends here; its log is part of what gets reviewed.
		var routerPane string
		if live, ok := sp.liveAgents(bg); ok {
			if a, ok := live[routerName]; ok {
				routerPane = a.Pane
				if a.Session != "" {
					k := normalizeRouterLiveKind(a.Kind)
					endedAt := sp.now()
					e := &Ended{Kind: k, Cwd: sp.routerDir(), Name: routerName, Session: a.Session, Ended: endedAt,
						Title: "Calico · 做梦前的会话（" + endedAt.Format("01-02 15:04") + "）"}
					sp.s.remember(e)
					preDreamRef = "h:" + e.ID
					if entry != nil {
						sp.mu.Lock()
						entry.Ref = preDreamRef
						sp.changedLocked()
						sp.mu.Unlock()
					}
				}
			}
		}
		sp.mu.Lock()
		if sp.routerHeldLocked() || sp.routerRetrying { // before a tick finds it gone
			sp.clearRouterErrLocked()
			sp.requeueBlockedLocked()
		}
		sp.mu.Unlock()
		sp.closeRouterWorkspaces(bg, routerPane)
		sp.closeDreamWorkspaces(bg)
		sp.mu.Lock()
		// Capture any pending pure-external guard BEFORE resetRouterTurnStateLocked()
		// clears it, and enforce with ignoreDreaming=true because sp.dream is already set.
		preDreamGuard := sp.takeInstructionsGuardLocked()
		sp.resetRouterTurnStateLocked()
		sp.resetRouterBaselineLocked(true)
		sp.retireRouterResumeLocked()
		sp.mu.Unlock()
		if err := sp.writeRouterFiles(); err != nil {
			log.Printf("router files: %v", err)
		}
		sp.enforceInstructionsGuardWithOptions(preDreamGuard, true)
		sp.snapshotMemoryHistory(bg, "dream: pre")
		if err := sp.writeDreamInput(); err != nil {
			fail(err)
			return
		}
		os.MkdirAll(filepath.Join(sp.routerDir(), "dreams"), 0o700)
		baseline := sp.snapshotDreamJournals()
		sp.mu.Lock()
		if sp.dream == d {
			d.baseline = baseline
		}
		sp.mu.Unlock()
		dreamKind := kinds[kind]
		if dreamKind == "" {
			dreamKind = kind
		}
		migrate := ""
		if sp.legacyMemory() {
			migrate = "\nFirst: " + migrateNote + "\n"
		}
		sp.mu.Lock()
		askPerms := sp.st.Settings.AskPermissions
		sp.mu.Unlock()
		prompt := sp.buildDreamPrompt(journalName(at), sp.cliBin(), upFrontBudget>>10, migrate, askPerms)
		paneID, err := sp.launchAndPromptDream(bg, sp.personalDreamSession(dreamKind, args), prompt)
		if err != nil {
			fail(err)
			return
		}
		sp.mu.Lock()
		if sp.dream == d {
			d.started = true
			if paneID != "" {
				d.pane = paneID
			}
		}
		if reason == "nightly" {
			// Clear the backoff gate once the run starts, but preserve today's retry
			// counter until finishDream confirms actual journal completion.
			sp.dreamRetryAfter = time.Time{}
			if entry == nil {
				sp.addMaintEventLocked("Calico 睡一会儿，回顾最近的对话、整理记忆（做梦）", preDreamRef)
			}
		}
		sp.mu.Unlock()
	}()
	return nil
}

func (sp *Super) launchAndPromptDream(ctx context.Context, ds dreamSession, prompt string) (string, error) {
	if sp.s == nil || sp.s.herdr == nil {
		return "", errors.New("herdr unavailable")
	}
	attempts := dreamMaxLaunchAttempts
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if ctx.Err() != nil {
			if lastErr != nil {
				return "", lastErr
			}
			return "", ctx.Err()
		}
		if attempt > 0 {
			log.Printf("%s: relaunching clean session (attempt %d/%d, prev=%v)", ds.name, attempt+1, attempts, lastErr)
		}
		sp.closeAgentWorkspaces(ctx, ds.label, ds.name)
		paneID, _, err := sp.s.startAgent(withoutAutoMemory(ctx), "", ds.kind, ds.name, ds.dir, ds.label, ds.args)
		if err != nil {
			var he *HerdrError
			if !(errors.As(err, &he) && he.Code == "agent_not_ready") {
				lastErr = err
				if isDreamRetryableStartErr(err) && attempt+1 < attempts {
					continue
				}
				return "", err
			}
		}
		timeout := dreamPromptTimeout
		if attempt+1 < attempts && dreamPromptFirstTimeout > 0 && dreamPromptFirstTimeout < timeout {
			timeout = dreamPromptFirstTimeout
		}
		err, relaunch := sp.promptDreamSession(ctx, ds, paneID, prompt, timeout, attempt+1 < attempts)
		if err == nil {
			if paneID == "" {
				paneID = sp.s.herdr.paneOfName(ctx, ds.name)
			}
			return paneID, nil
		}
		lastErr = err
		if !relaunch || attempt+1 >= attempts {
			return "", err
		}
	}
	return "", lastErr
}

func (sp *Super) promptDreamSession(ctx context.Context, ds dreamSession, paneID, prompt string, timeout time.Duration, canRelaunch bool) (error, bool) {
	deadline := time.Now().Add(timeout)
	poll := dreamPromptPoll
	if poll <= 0 {
		poll = 2 * time.Second
	}
	var (
		workingSince time.Time
		lastHash     string
		hashSince    time.Time
		lastErr      error
	)
	for {
		err := sp.s.herdr.Prompt(ctx, ds.name, prompt)
		if err == nil {
			return nil, false
		}
		lastErr = err
		var he *HerdrError
		if !errors.As(err, &he) {
			return err, isHerdrUnavailableErr(err) && canRelaunch
		}
		now := time.Now()
		pane := paneID
		if pane == "" {
			pane = sp.s.herdr.paneOfName(ctx, ds.name)
		}
		switch he.Code {
		case "agent_not_ready", "agent_not_found":
			workingSince = time.Time{}
			lastHash = ""
			hashSince = time.Time{}
			if pane != "" && sp.answerTrust(ctx, pane, ds.dir) {
				log.Printf("%s: trusted its directory %s", ds.name, ds.dir)
			}
		case "agent_blocked":
			if isAgentBlockedWorkingErr(he) {
				if workingSince.IsZero() {
					workingSince = now
				}
				if pane != "" {
					if rr, rerr := sp.s.herdr.Read(ctx, pane, "detection", "text", 0); rerr == nil {
						h := progressHash(rr.Text)
						if h != lastHash {
							lastHash = h
							hashSince = now
						}
						if screenLooksIdle(rr.Text) && now.Sub(hashSince) >= dreamStaleWorkingSettle {
							if derr := sp.s.herdr.PromptPaneDirect(ctx, pane, prompt); derr == nil {
								log.Printf("%s: recovered from stale working status on %s via direct dispatch", ds.name, pane)
								return nil, false
							} else {
								lastErr = derr
							}
						}
						if canRelaunch && now.Sub(workingSince) >= dreamRelaunchAfterWorking && now.Sub(hashSince) >= dreamRelaunchStaticMin {
							return lastErr, true
						}
					} else if canRelaunch && now.Sub(workingSince) >= dreamRelaunchAfterWorking {
						return lastErr, true
					}
				} else if canRelaunch && now.Sub(workingSince) >= dreamRelaunchAfterWorking {
					return lastErr, true
				}
			} else {
				workingSince = time.Time{}
				lastHash = ""
				hashSince = time.Time{}
				if pane != "" && sp.answerTrust(ctx, pane, ds.dir) {
					log.Printf("%s: trusted its directory %s on %s", ds.name, ds.dir, pane)
				}
			}
		default:
			return err, false
		}
		if now.After(deadline) || ctx.Err() != nil {
			return lastErr, canRelaunch && isDreamRetryableStartErr(lastErr)
		}
		select {
		case <-ctx.Done():
			return lastErr, false
		case <-time.After(poll):
		}
	}
}

func (sp *Super) driveDream(ctx context.Context, d *dreamRun, live map[string]liveAgent) {
	now := sp.now()
	sp.mu.Lock()
	started := d.started
	sp.mu.Unlock()
	if !started {
		if now.Sub(d.at) > 5*time.Minute { // the launcher goroutine is stuck
			sp.finishDream(ctx, d, false)
		}
		return
	}
	a, alive := live[dreamName]
	if alive && a.Status == "blocked" {
		if a.Pane != "" && sp.s != nil && sp.s.herdr != nil {
			sp.trustOwnDir(ctx, a.Pane)
		}
		sp.mu.Lock()
		if d.blockedAt.IsZero() {
			d.blockedAt = now
		} else if !d.told && now.Sub(d.blockedAt) > time.Minute {
			d.told = true
			sp.addSilentEntryLocked("event", mainThread, "Calico 整理记忆时停在一个确认上，点这里看看", dreamName, "blocked")
		}
		sp.mu.Unlock()
	} else {
		sp.mu.Lock()
		d.blockedAt = time.Time{}
		sp.mu.Unlock()
	}
	sp.mu.Lock()
	if alive && a.Pane != "" {
		d.pane = a.Pane // finishDream reads its screen when no journal came of it
	}
	done, ok := d.observe(alive, a.Status, now)
	sp.mu.Unlock()
	if done || now.Sub(d.at) > 25*time.Minute {
		sp.finishDream(ctx, d, ok)
	}
}

func appendDreamVolumeStats(journalPath, statsLine string) {
	if journalPath == "" || strings.TrimSpace(statsLine) == "" {
		return
	}
	b, err := os.ReadFile(journalPath)
	if err != nil {
		return
	}
	content := string(b)
	for _, raw := range strings.Split(content, "\n") {
		l := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), ">-*• "))
		if isDreamStatsLine(l) {
			return
		}
	}
	if len(content) > 0 && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += statsLine + "\n"
	_ = os.WriteFile(journalPath, []byte(content), 0o600)
}

func (sp *Super) finishDream(ctx context.Context, d *dreamRun, ok bool) {
	var (
		reason   string
		at       time.Time
		pane     string
		baseline map[string]dreamFileStamp
	)
	if d != nil {
		reason = d.reason
		at = d.at
		sp.mu.Lock()
		pane = d.pane
		baseline = d.baseline
		sp.mu.Unlock()
	}

	var (
		journalPath string
		hasJournal  bool
	)
	if ok {
		journalPath, hasJournal = sp.findDreamJournal(at, baseline)
	}

	var (
		paneErrMsg   string
		paneAuthWall bool
		failReason   string
	)
	if !ok || !hasJournal {
		if pane == "" && sp.s != nil && sp.s.herdr != nil {
			pane = sp.s.herdr.paneOfName(ctx, dreamName)
		}
		paneErrMsg, paneAuthWall = sp.inspectDreamPaneError(ctx, pane)
		if ok && !hasJournal {
			ok = false
			if paneErrMsg != "" {
				failReason = paneErrMsg + " (no dream journal produced)"
			} else {
				failReason = "no dream journal produced"
			}
		} else if paneErrMsg != "" {
			failReason = paneErrMsg
		} else {
			failReason = "dream session ended without completing"
		}
	}

	sp.closeDreamWorkspaces(ctx)
	sp.clearActiveDream()
	sp.refreshTasksIndex()
	snapLabel := "dream: post"
	if !ok {
		snapLabel = "dream: post (failed)"
	}
	sp.snapshotMemoryHistory(ctx, snapLabel)
	audit := sp.auditMemoryBudget()
	statsLine := audit.dreamStatsLine()
	log.Printf("dream memory audit (ok=%v): %s", ok, statsLine)

	doneAt := sp.now()
	summary := ""
	retryScheduled := false
	var (
		retryAttempt int
		retryMax     int
		retryWait    time.Duration
	)
	if ok {
		sp.setLastDream(doneAt)
		sp.clearDreamRecoveryRetries()
		sp.setLastDreamOutcome("ok")
		summary = dreamSummary(journalPath)
		expectedRun := ""
		if !at.IsZero() {
			expectedRun = journalName(at)
		}
		actualRun := strings.TrimSuffix(filepath.Base(journalPath), ".md")
		if expectedRun != "" {
			if err := sp.ingestDreamSkillUpdates(expectedRun); err != nil {
				log.Printf("dream skill updates: %v", err)
			}
		}
		if actualRun != "" && actualRun != expectedRun {
			if err := sp.ingestDreamSkillUpdates(actualRun); err != nil {
				log.Printf("dream skill updates: %v", err)
			}
		}
		appendDreamVolumeStats(journalPath, statsLine)
		sp.recordDreamRun(doneAt, "ok", summary)
	}

	retryableFail := !ok && !isDreamNonRetryableError(paneErrMsg, paneAuthWall)

	sp.mu.Lock()
	sp.dream = nil
	sp.routerLaunchAt = time.Time{}
	if ok {
		sp.resetNightlyDreamRetryLocked()
		sp.routerPrevUnflushed = nil
		sp.setLastHandoverSessionLocked("")
	} else if reason == "nightly" {
		if retryableFail {
			retryScheduled, retryAttempt, retryMax, retryWait = sp.scheduleNightlyDreamRetryLocked(doneAt)
		}
		if !retryScheduled {
			sp.resetNightlyDreamRetryLocked()
		}
	}
	sp.resetRouterTurnStateLocked()
	sp.resetRouterBaselineLocked(true)
	skipEnsureRouter := sp.isHubUpdatingLocked() || sp.hasReadyPendingUpdateLocked()
	// Dreaming is strictly silent: never emit proactive "calico" messages or
	// push Feishu/Lark/webhook notifications that could wake the human. Any
	// proposals and anomalies stay in the dream's files for daytime routines.
	switch {
	case !ok && retryScheduled:
		sp.addSilentEntryLocked("event", mainThread,
			fmt.Sprintf("这次整理记忆未完成，Calico 先醒过来了，约 %s 后自动补跑（%d/%d）", formatDreamRetryWait(retryWait), retryAttempt, retryMax),
			"", "info")
	case !ok:
		sp.addSilentEntryLocked("event", mainThread, "这次整理记忆没有完成，Calico 先醒过来了", "", "error")
	case summary != "":
		sp.addMaintEventLocked("Calico 醒了。整理记忆："+summary, "")
	default:
		sp.addMaintEventLocked("Calico 醒了，记忆整理好了", "")
	}
	sp.mu.Unlock()

	if !ok {
		if retryScheduled {
			log.Printf("dream (%s): incomplete (%s); deferred retry %d/%d in %s", reason, failReason, retryAttempt, retryMax, retryWait)
		} else {
			if reason == "nightly" {
				// Advance nightly watermark on final failure so the 3-hour window does not spin.
				sp.setLastDream(doneAt)
			}
			sp.setLastDreamOutcome("failed")
			sp.recordDreamRun(doneAt, "failed", failReason)
			log.Printf("dream (%s): failed (%s); no further automatic retries today (retryable=%v)", reason, failReason, retryableFail)
		}
	}
	if reason == "nightly" && !retryScheduled {
		sp.maybeRunNightlyDBMaintenance(sp.now())
	}
	if !skipEnsureRouter {
		sp.ensureRouter(ctx)
	}
	sp.notifyPendingUpdateWake()
}

// journalName names one dream's journal: one file per run, so the hub reads
// this run's summary, never an earlier one's from the same day.
func journalName(at time.Time) string { return at.Format("2006-01-02-1504") }

func trimDreamPrefix(line, prefix string) (string, bool) {
	if s, ok := strings.CutPrefix(line, prefix); ok {
		return strings.TrimRight(strings.TrimSpace(s), "。."), true
	}
	if len(line) >= len(prefix) && strings.EqualFold(line[:len(prefix)], prefix) {
		return strings.TrimRight(strings.TrimSpace(line[len(prefix):]), "。."), true
	}
	return "", false
}

// Legacy skill lines are ignored when displaying a journal or finding alerts.
func legacyDreamSkillLine(line string) (string, bool) {
	i := strings.IndexAny(line, ":：")
	if i < 0 {
		return "", false
	}
	label := strings.ToLower(strings.TrimSpace(strings.Trim(line[:i], "*")))
	switch label {
	case "可做成 skill", "可改进 skill", "已落地 skill", "skill candidates", "skills to fix", "skills resolved", "resolved skills":
		return strings.TrimSpace(strings.TrimLeft(line[i:], ":：*")), true
	}
	return "", false
}

// dreamSummary is the journal's first line of prose.
func dreamSummary(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "#") {
			continue
		}
		l = strings.TrimSpace(strings.TrimLeft(l, ">-* "))
		if _, legacySkill := legacyDreamSkillLine(l); l == "" || legacySkill || isDreamStatsLine(l) {
			continue
		}
		if r := []rune(l); len(r) > 160 {
			l = string(r[:160]) + "…"
		}
		return l
	}
	return ""
}

func (sp *Super) ingestDreamSkillUpdates(run string) error {
	const maxBytes = 64 << 10
	path := filepath.Join(sp.routerDir(), "dreams", run+".skills.json")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return errors.New("expected a regular skill updates file of at most 64 KiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > maxBytes {
		return errors.New("skill updates exceed 64 KiB")
	}
	return sp.applyDreamSkillUpdates(raw, "dreams/"+run+".md", sp.now())
}

func (sp *Super) closeDreamWorkspaces(ctx context.Context) {
	sp.closeAgentWorkspaces(ctx, dreamLabel, dreamName)
}

// closeAgentWorkspaces closes the local workspaces labeled label and forgets
// the pane of name, a session Calico runs in a workspace of its own.
func (sp *Super) closeAgentWorkspaces(ctx context.Context, label, name string) {
	if sp.s == nil || sp.s.herdr == nil {
		return
	}
	sp.closeWorkspaces(ctx, label)
	sp.s.herdr.ForgetName(name)
}

func (sp *Super) closeWorkspaces(ctx context.Context, label string) {
	if sp.s == nil || sp.s.herdr == nil {
		return
	}
	wss, err := sp.s.herdr.workspacesOnMachine(ctx, "")
	if err != nil {
		return
	}
	for _, ws := range wss {
		if _, m := split(ws.ID); ws.Label == label && m == "" {
			sp.s.herdr.Call(ctx, "workspace.close", map[string]any{"workspace_id": ws.ID}, nil)
		}
	}
}

// How much of a run's chat and events the Dream reads. Events have a cap of
// their own, so a noisy day never pushes the conversation out.
const (
	dreamChatMaxLines  = 1600
	dreamEventMaxLines = 300
)

// dreamSessionLogBudget is how many bytes of Calico's session logs the Dream
// reads, by its model's context window in tokens (0 unknown).
func dreamSessionLogBudget(window int) int {
	switch {
	case window >= 900_000:
		return 640 << 10
	case window >= 500_000:
		return 576 << 10
	case window >= 350_000:
		return 384 << 10
	}
	return 240 << 10
}

// dreamWindowLocked is the context window of the model the Dream runs on: as
// measured when the router runs that model too, otherwise as declared.
func (sp *Super) dreamWindowLocked() int {
	st, eff := sp.st.Settings, sp.effectiveRouterSettingsLocked()
	kind, model := eff.RouterKind, eff.RouterModel
	if workerLendsDreamModel(st) {
		kind, model = st.RouterKind, st.WorkerModel
	}
	if kind == eff.RouterKind && model == eff.RouterModel && validContextWindowTokens(sp.routerUsage.Window) {
		return sp.routerUsage.Window
	}
	configured := sp.s.resolveConfiguredRouterWindow(kind, model, st.EngineOverrides, st.AskPermissions)
	return sp.routerFallbackWindow(kind, model, sp.dreamRunLocked(), configured).effectiveWindow()
}

type dreamLine struct {
	head, text   string
	event, isErr bool
	repeats      int // earlier events of the same text folded into it
}

// keepDreamLines renders the newest lines within the chat and event caps,
// oldest first, an event repeated in a row once with its count, and says how
// many events it left out.
func keepDreamLines(lines []dreamLine) (kept []string, omitted int) {
	var out []dreamLine
	chat, events, last := 0, 0, -1 // last: the event kept last, in out
	for _, l := range slices.Backward(lines) {
		switch {
		case !l.event:
			if chat++; chat <= dreamChatMaxLines {
				out = append(out, l)
			}
		case last >= 0 && !l.isErr && !out[last].isErr && l.text == out[last].text:
			out[last].repeats++
		case events < dreamEventMaxLines:
			events++
			last = len(out)
			out = append(out, l)
		default:
			omitted, last = omitted+1, -1
		}
	}
	for _, l := range slices.Backward(out) {
		s := l.head + l.text
		if l.repeats > 0 {
			s += fmt.Sprintf(" (×%d)", l.repeats+1)
		}
		kept = append(kept, s)
	}
	return kept, omitted
}

// dreamUserText is what a router session was handed, without the memory and
// conversation Calico inlines at a session's start.
func dreamUserText(raw string) string {
	s := stripInlinedMemory(raw)
	lines := strings.Split(s, "\n")
	if strings.HasPrefix(strings.TrimSpace(s), "[calico] Session start.") {
		i := slices.IndexFunc(lines, isCalicoEventBatchHeader)
		if i < 0 {
			return ""
		}
		lines = lines[i:]
	}
	return strings.TrimSpace(strings.Join(filterNoisyPickupLines(lines, false), "\n"))
}

// onlyTimerEvents: every event in the batch text is a timer's.
func onlyTimerEvents(text string) bool {
	found := false
	for _, ln := range strings.Split(text, "\n") {
		if _, ok := triggerIDFromEventHeader(ln); !ok {
			continue
		}
		if f := strings.Split(ln, " · "); len(f) < 3 || strings.TrimSpace(f[2]) != "timer" {
			return false
		}
		found = true
	}
	return found
}

// Shell commands that only read, and those of calico and git by their verbs.
var (
	shellReadCmds    = strings.Fields("cat head tail grep rg ls wc jq cut tr echo printf date cd pwd sleep true test stat")
	calicoReadVerbs  = strings.Fields("list show search quota engines")
	calicoListGroups = strings.Fields("session timer topic queue pin") // reads under ls, list and show
	gitReadVerbs     = strings.Fields("status log diff show")
	toDevNullRe      = regexp.MustCompile(`(?:[12&]?>\s*/dev/null|2>&1)`)
)

// shellOnlyReads reports whether every command in cmd is a known read. What it
// can't tell (a substitution, a redirect, cut text) is not.
func shellOnlyReads(cmd string) bool {
	cmd = strings.TrimSpace(toDevNullRe.ReplaceAllString(cmd, ""))
	if cmd == "" || strings.HasSuffix(cmd, "…") || strings.ContainsAny(cmd, "<>`") || strings.Contains(cmd, "$(") {
		return false
	}
	for _, part := range strings.FieldsFunc(cmd, func(r rune) bool { return strings.ContainsRune(";|&\n", r) }) {
		f := append(strings.Fields(part), "", "", "")
		switch name, verb := path.Base(f[0]), f[1]; {
		case f[0] == "", slices.Contains(shellReadCmds, name):
		case name == "calico" && (slices.Contains(calicoReadVerbs, verb) ||
			slices.Contains(calicoListGroups, verb) && slices.Contains([]string{"ls", "list", "show"}, f[2])):
		case name == "git" && slices.Contains(gitReadVerbs, verb):
		default:
			return false
		}
	}
	return true
}

// dreamToolActs reports whether a tool call may have changed something. Only
// known reads count as not; a tool it doesn't know, or a failure, does.
func dreamToolActs(m *Message) bool {
	if m.Error {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(m.Name)) {
	case "read", "read_file", "view_file", "glob", "grep", "grep_search",
		"find_by_name", "list_dir", "ls", "view_file_outline", "view_code_item":
		return false
	case "bash", "shell", "run_command", "exec_command", "terminal":
	default:
		if m.Category != "command" {
			return true
		}
	}
	return !shellOnlyReads(orStr(m.Detail, m.Input)) // Detail: the whole of a long or many-line command
}

// formatDreamSession renders a router session's messages for the Dream,
// leaving out the turns in which a timer came and nothing was done.
func formatDreamSession(msgs []*Message) string {
	var b strings.Builder
	idle := 0
	for i := 0; i < len(msgs); {
		end := i + 1
		for end < len(msgs) && msgs[end].Kind != "user" {
			end++
		}
		turn := msgs[i:end]
		i = end
		if turn[0].Kind == "user" {
			in := dreamUserText(turn[0].Text)
			if onlyTimerEvents(in) && !slices.ContainsFunc(turn[1:], func(m *Message) bool {
				return m.Error || m.Kind == "tool" && dreamToolActs(m)
			}) {
				idle++
				continue
			}
			if in != "" {
				fmt.Fprintf(&b, "IN: %s\n\n", clip(in, 1500))
			}
		}
		for _, m := range turn {
			switch m.Kind {
			case "assistant":
				fmt.Fprintf(&b, "CALICO: %s\n\n", clip(m.Text, 1500))
			case "tool":
				fmt.Fprintf(&b, "TOOL %s: %s → %s\n\n", m.Name, clip(oneLine(m.Input), 300), clip(oneLine(m.Output), 300))
			}
		}
	}
	if idle > 0 {
		fmt.Fprintf(&b, "(%d no-op timer turns omitted.)\n\n", idle)
	}
	return b.String()
}

// writeDreamInput condenses what happened since the last dream into dream/input.md.
func (sp *Super) writeDreamInput() error {
	since := sp.lastDream()
	var b strings.Builder
	fmt.Fprintf(&b, "# What happened since the last dream (%s)\n\n", func() string {
		if since.IsZero() {
			return "never"
		}
		return since.Format("2006-01-02 15:04")
	}())

	b.WriteString("## Chat with the human and Calico's event log\n\n")
	sp.mu.Lock()
	skillItems := sp.loadDreamSkillStoreLocked().Items
	window := 0
	if sp.dream != nil {
		window = sp.dream.window
	}
	var lines []dreamLine
	var applauded []*Entry
	var downvoted []*Entry
	downvotedSeen := map[string]bool{}
	entryByID := make(map[string]*Entry, len(sp.st.Entries))
	for _, e := range sp.st.Entries {
		if e != nil && e.ID != "" {
			entryByID[e.ID] = e
		}
	}
	correctionsByTarget := map[string][]*Entry{}
	for _, e := range sp.st.Entries {
		if e == nil || e.At.Before(since) || skipsAutoContext(e.Kind) {
			continue
		}
		who := map[string]string{"user": "human", "calico": "Calico"}[e.Role]
		if who == "" {
			who = "event"
		}
		var feedbackTags strings.Builder
		if e.Role == "calico" {
			if claps := e.clapCount(); claps > 0 {
				fmt.Fprintf(&feedbackTags, " [claps:%d]", claps)
				cp := *e
				applauded = append(applauded, &cp)
			}
			if e.isDownvoted() {
				feedbackTags.WriteString(" [downvoted]")
				if !downvotedSeen[e.ID] {
					downvotedSeen[e.ID] = true
					cp := *e
					downvoted = append(downvoted, &cp)
				}
			}
		}
		if e.Role == "user" && e.Re != nil {
			if targetID := strings.TrimSpace(e.Re.Entry); targetID != "" {
				cp := *e
				correctionsByTarget[targetID] = append(correctionsByTarget[targetID], &cp)
				if target := entryByID[targetID]; target != nil && target.Role == "calico" && target.isDownvoted() && !downvotedSeen[target.ID] {
					downvotedSeen[target.ID] = true
					tcp := *target
					downvoted = append(downvoted, &tcp)
				}
			}
		}
		lines = append(lines, dreamLine{
			head:  fmt.Sprintf("- %s %s%s: ", e.At.Format("01-02 15:04"), who, feedbackTags.String()),
			text:  clipRunesPreserveLines(oneLine(e.Text), recentMessageMaxRunes),
			event: who == "event", isErr: e.Tone == "error",
		})
	}
	sp.mu.Unlock()
	keptLines, omittedEvents := keepDreamLines(lines)
	if omittedEvents > 0 {
		fmt.Fprintf(&b, "(%d older routine events omitted; human/Calico chat preserved.)\n", omittedEvents)
	}
	b.WriteString(strings.Join(keptLines, "\n"))
	if len(applauded) > 0 {
		sort.SliceStable(applauded, func(i, j int) bool {
			if ci, cj := applauded[i].clapCount(), applauded[j].clapCount(); ci != cj {
				return ci > cj
			}
			return applauded[i].At.After(applauded[j].At)
		})
		if len(applauded) > 8 {
			applauded = applauded[:8]
		}
		b.WriteString("\n\n### Replies the human applauded (positive feedback signal)\n\n")
		for _, e := range applauded {
			fmt.Fprintf(&b, "- [claps:%d] %s: %s\n", e.clapCount(), e.At.Format("01-02 15:04"), clip(oneLine(e.Text), 240))
		}
	}
	if len(downvoted) > 0 {
		sort.SliceStable(downvoted, func(i, j int) bool {
			if !downvoted[i].At.Equal(downvoted[j].At) {
				return downvoted[i].At.After(downvoted[j].At)
			}
			return idNum(downvoted[i].ID) > idNum(downvoted[j].ID)
		})
		if len(downvoted) > 8 {
			downvoted = downvoted[:8]
		}
		b.WriteString("\n\n### Replies the human downvoted (negative feedback / correction signal)\n\n")
		for _, e := range downvoted {
			fmt.Fprintf(&b, "- [downvoted] %s: %s\n", e.At.Format("01-02 15:04"), clip(oneLine(e.Text), 240))
			notes := correctionsByTarget[e.ID]
			if len(notes) > 3 {
				notes = notes[len(notes)-3:]
			}
			for _, u := range notes {
				fmt.Fprintf(&b, "  - human correction (%s): %s\n", u.At.Format("01-02 15:04"), clip(oneLine(u.Text), 240))
			}
		}
	}
	if len(skillItems) > 0 {
		b.WriteString("\n\n## Dream skill queue\n\n")
		for _, it := range skillItems {
			fmt.Fprintf(&b, "- %q [%s] %s\n", it.Key, it.Status, clip(oneLine(it.Raw), 240))
		}
	}
	sp.writeDreamNoteMetadata(&b)
	b.WriteString("\n\n## Calico's own sessions (its reasoning and the commands it ran)\n")

	history.Lock()
	sp.s.loadHistory()
	var sess []*Ended
	for _, h := range history.list {
		if h.Name == routerName && h.Ended.After(since) {
			sess = append(sess, h)
		}
	}
	history.Unlock()
	sort.Slice(sess, func(i, j int) bool { return sess[i].Ended.Before(sess[j].Ended) })
	var parts []dreamSessionPart
	for _, h := range sess {
		path, format := sp.s.findTranscript(h.Kind, "id", h.Session, "", "")
		if path == "" {
			continue
		}
		tr := newTranscript(path, format)
		tr.update()
		var p strings.Builder
		tag := ""
		if h.Unflushed {
			tag = " [unflushed — rotated without memory handover]"
		}
		fmt.Fprintf(&p, "\n### %s (ended %s)%s\n\n", h.Title, h.Ended.Format("01-02 15:04"), tag)
		p.WriteString(formatDreamSession(tr.msgs))
		parts = append(parts, dreamSessionPart{text: p.String(), unflushed: h.Unflushed})
	}
	kept, omitted := selectDreamSessionParts(parts, dreamSessionLogBudget(window))
	if omitted > 0 {
		fmt.Fprintf(&b, "\n(%d older sessions left out for length.)\n", omitted)
	}
	for _, p := range kept {
		b.WriteString(p)
	}
	if len(parts) == 0 {
		b.WriteString("\n(no session logs found)\n")
	}
	dir := filepath.Join(sp.routerDir(), "dream")
	os.MkdirAll(dir, 0o700)
	return os.WriteFile(filepath.Join(dir, "input.md"), []byte(b.String()), 0o600)
}

type dreamSessionPart struct {
	text      string
	unflushed bool
}

// selectDreamSessionParts chooses chronological session logs within budget,
// prioritizing unflushed sessions (lightweight idle rotations that skipped
// memory handover) before filling remaining capacity with newest flushed logs.
func selectDreamSessionParts(parts []dreamSessionPart, budget int) (kept []string, omitted int) {
	if len(parts) == 0 {
		return nil, 0
	}
	selected := make([]bool, len(parts))
	total := 0
	keptCount := 0
	for i := len(parts) - 1; i >= 0; i-- {
		if !parts[i].unflushed {
			continue
		}
		n := len(parts[i].text)
		if total+n > budget && keptCount > 0 {
			continue
		}
		selected[i] = true
		if n > budget {
			total += budget
		} else {
			total += n
		}
		keptCount++
	}
	for i := len(parts) - 1; i >= 0; i-- {
		if selected[i] || parts[i].unflushed {
			continue
		}
		n := len(parts[i].text)
		if total+n > budget && keptCount > 0 {
			break
		}
		selected[i] = true
		if n > budget {
			total += budget
		} else {
			total += n
		}
		keptCount++
	}
	kept = make([]string, 0, keptCount)
	for i, p := range parts {
		if !selected[i] {
			continue
		}
		txt := p.text
		if len(txt) > budget {
			txt = "…(start cut)…\n" + txt[len(txt)-budget:]
		}
		kept = append(kept, txt)
	}
	return kept, len(parts) - len(kept)
}

func oneLine(s string) string { return text.OneLine(s) }

func renderDreamPrompt(date, bin string, budgetKB int, migrate string, askPermissions bool) string {
	bin = orStr(strings.TrimSpace(bin), "calico")
	hygienePerms := "Permissions: bypass. Perform non-interactive safe cleanup and inventory anything needing confirmation."
	if askPermissions {
		hygienePerms = "Permissions: ask-before-tool (unattended). Use read-only inventory for environment hygiene."
	}
	return strings.NewReplacer(
		"{{DATE}}", date,
		"{{BIN}}", bin,
		"{{BUDGET}}", fmt.Sprint(budgetKB),
		"{{MIGRATE}}", migrate,
		"{{HYGIENE_PERMS}}", hygienePerms,
	).Replace(dreamPrompt)
}

// dreamNotesRule and dreamSplitRule are how the Dream keeps its notes active
// and archives what went cold.
const (
	dreamNotesRule = "Keep only top-level active notes in `notes/index.md`. Use note paths, sizes, and modification times as clues. Check their index links and recent context to identify cold notes for `notes/archive/`. Keep uncertain, new, and active notes"
	dreamSplitRule = "Split notes over 16 KB to at most 12 KB with an end link to archive history. Preserve unique history verbatim"
)

const dreamPrompt = `Scheduled offline memory-maintenance session. Stay strictly silent and work within this session. Write findings to disk. Use ROUTER.md for memory layout and deduping instructions.md.

Read ` + "`dream/input.md`" + ` (chat, feedback, note metadata, skill queue, and logs), ` + "`memory/`" + `, recent ` + "`dreams/`" + `, and ` + "`{{BIN}} list`" + ` for live agents and timers.
{{MIGRATE}}
## Tidy memory
Write self-contained skills, notes, tasks, and rules for fresh sessions. Keep up-front memory below ~{{BUDGET}} KB. Leave ` + "`tasks/index.md`" + ` and ` + "`messages.md`" + ` to the Hub.
1. Move tasks to ` + "`tasks/done/`" + ` with a closing line on clear closure evidence. Keep open tasks with running or hibernated workers awaiting sign-off, read-only triage or proposals, unresolved pending cards, or enabled timers. When in doubt, keep open and suggest closure in the journal. Slim open tasks over 4 KB to at most 3 KB of key state and pointers. Use ` + "`notes/archive/<topic>-history.md`" + ` for logs and ` + "`notes/<topic>.md`" + ` or ` + "`okr.md`" + ` for plans.
2. Keep one short rule per bullet in ` + "`instructions.md`" + `. Preserve explicit rules. Deduplicate against active timers with notes, current skills, and ROUTER.md. Retire stale inferred rules and move detail to notes.
3. Use repeated human preferences and [claps:N]/[downvoted] feedback for short "(inferred)" rules in instructions or notes. Record recurring mechanical errors in the journal under ` + "`## Code Guardrail TODOs`" + ` with the pattern and a code or CLI guardrail.
4. Put reusable facts in topic notes and agent quirks in ` + "`notes/agents.md`" + `. ` + dreamNotesRule + `, including ` + "`agents.md`" + ` and ` + "`skills.md`" + `. ` + dreamSplitRule + ` and prune orphan archives when permitted.
5. In ` + "`okr.md`" + `, move completed goals after 3 days to ` + "`okr-done.md`" + `. Preserve unconfirmed objectives as written. Log stalled goals after 7 days.
6. Check ` + "`notes/skills.md`" + ` if present and inspect installed skills. Replace covered notes with pointers. Propose reusable skills for repeated how-tos or workarounds and precise fixes for installed skills. Write ` + "`dreams/{{DATE}}.skills.json`" + ` as a JSON object up to 64 KiB, e.g. {"create:release-check":"Check artifacts before publishing","fix:calendar-sync":null}. Use a short string for a proposal and null for an exact queue key verified landed. Reuse the key for the same proposal. Give distinct fixes distinct keys and name the skill in the proposal. Use {} when there are no updates. Keep proposals in JSON for the daytime decision card.

Use ` + "`{{BIN}} topic`" + ` to preview and tidy. Keep one readable topic per task, merge synonyms, and split catch-alls by independent task.

## Environment & resource hygiene
{{HYGIENE_PERMS}}
- Safe silent cleanup requires clear evidence and zero data-loss risk. Verify inactivity with ` + "`{{BIN}} list`" + `. Remove clean temporary worktrees merged into the default branch with all commits pushed. Check ` + "`git status --porcelain`" + ` and keep primary checkouts. Run ` + "`git worktree prune`" + `. Remove scratch ` + "`/tmp/calico-*`" + ` paths older than 7 days after checking active cwd and process references. Remove orphan sockets after checking live holders.
- Inventory dirty/unmerged worktrees, high disk use, files over 1 GB, orphan processes, idle compute, and uncertain cases. Preserve user source code, databases, configs, credentials, and active worker workspaces.
- Record hygiene in ` + "`dreams/{{DATE}}.md`" + `. Start a line with ` + "`Attention:`" + ` only for anomalies needing human decision; daytime checks surface only marked lines.

## Write ` + "`dreams/{{DATE}}.md`" + ` and stop
Start with a short sentence in the human's language. Keep the journal under 30 lines with changes, archived notes, patterns, hygiene, and any Code Guardrail TODOs.`

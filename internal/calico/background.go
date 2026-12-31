package calico

import (
	"context"
	"regexp"
	"strings"
	"time"
)

// An agent that has stopped may still have work going: Antigravity sets a
// timer or subagent and ends its turn, Claude leaves a shell or agent running
// in the background, Codex keeps a background terminal running. herdr calls
// that done or idle; the agent's footer says "1 task(s)", "1 background task",
// "1 timer running", etc. A personal session keeps its foreground status and
// is flagged as having background work; the Super holds its own agents
// working on it (Herdr.screenStatus, super_worker_runtime).

var bgFooter = regexp.MustCompile(
	`(?i)(\b[1-9]\d*\s+(?:background\s+(?:task|shell|job|agent|subagent|timer|terminal|command|monitor)s?\b|task\(s\)|timer\(s\)|subagent\(s\)|agent\(s\)|(?:tasks?|jobs?|shells?|agents?|subagents?|timers?|terminals?|commands?|monitors?)\s+(?:still\s+)?running\b|active\s+timers?\b|local\s+agents?\b|running\s+(?:tasks?|jobs?|shells?|agents?|subagents?|timers?|terminals?|commands?|monitors?)\b)` +
		`|\bbackground\s+(?:task|shell|job|agent|subagent|timer|terminal|command|monitor)s?\s+(?:still\s+)?running\b|\btimer\s+(?:running|active|pending)\b)`,
)

const claudeBgUnit = `\d+\s+(?:shells?|monitors?)`
const claudeBgCounts = `(?:` + claudeBgUnit + `\s*,\s*)*[1-9]\d*\s+(?:shells?|monitors?)(?:\s*,\s*` + claudeBgUnit + `)*(?:\s+(?:still\s+)?running)?`

// Claude Code prints these counts in one footer segment, sometimes without a
// running label or a manage hint. At least one count must be positive.
var claudeBgShellFooterRe = regexp.MustCompile(
	`(?i)(?:^|[·•|])\s*(?:status\s*:\s*)?` + claudeBgCounts + `\s*(?:$|[·•|]|↓\s*to\s+manage\b)`,
)

// Antigravity CLI renders active subagent counts in its bottom status line as
// "1 subagent · /agents" / "2 subagents · /agents" (without "background",
// "(s)", or "running"). Below a real interactive prompt, a ·/•-delimited
// positive subagent count is unambiguous; without a real prompt boundary
// (including Markdown blockquotes like "> Summary:"), require the paired
// "/agents" hint so prose or markdown tables never trigger false positives.
var (
	agyBgSubagentFooterRe     = regexp.MustCompile(`(?i)(?:^|[·•])\s*[1-9]\d*\s+subagents?\s*(?:$|[·•])`)
	agyBgSubagentPromptlessRe = regexp.MustCompile(`(?i)(?:^|[·•])\s*[1-9]\d*\s+subagents?\s*[·•]\s*/agents\b`)
	// agyActiveAgentTrayRe matches Antigravity's live subagent row rendered in
	// the active-items tray strictly below a real interactive prompt (e.g.
	// "● Agent(worker: Swarm Worker (ui-author))  Editing files · 10m59s").
	// The row disappears as soon as the subagent completes.
	agyActiveAgentTrayRe = regexp.MustCompile(`^●\s+Agent\(`)
	// agySwarmTrayRe matches Antigravity's swarm tray row (including truncated
	// long titles like "● Swarm(Very long title…") strictly below a real prompt
	// solely to mark the footer boundary (sawFooter=true). It NEVER triggers
	// hasBackground by itself because the row remains visible with "Done" until
	// dismissed via alt+x.
	agySwarmTrayRe = regexp.MustCompile(`^●\s+Swarm\(`)
)

const (
	// bgPromptScanLines scans enough non-empty bottom lines to reach a real
	// interactive prompt even when Antigravity renders 4+ concurrent
	// active-items tray rows ("● Agent(...)" / "● Swarm(...)") below ">".
	bgPromptScanLines     = 10
	bgPromptlessScanLines = 5
)

var bgPromptLineRe = regexp.MustCompile(`^[❯›>](?:\s|$)`)

// bgAbovePromptStatusRe matches an explicit status-bar line immediately above
// a footerless bare prompt (e.g. "status: 1 timer running\n> " or
// "1 background task running · ↓ to view\n❯ "), while rejecting ordinary
// assistant/summary prose above an idle prompt (e.g. "Summary: 1 background
// task running on another host").
var bgAbovePromptStatusRe = regexp.MustCompile(
	`(?i)^(?:(?:status\s*:\s*)|(?:[⏵·•✻✽]\s*)*)(?:[1-9]\d*\s+(?:background\s+(?:task|shell|job|agent|subagent|timer|terminal|command|monitor)s?(?:\s+(?:still\s+)?running)?|task\(s\)|timer\(s\)|subagent\(s\)|agent\(s\)|(?:tasks?|jobs?|shells?|agents?|subagents?|timers?|terminals?|commands?|monitors?)\s+(?:still\s+)?running|active\s+timers?|local\s+agents?|running\s+(?:tasks?|jobs?|shells?|agents?|subagents?|timers?|terminals?|commands?|monitors?))|background\s+(?:task|shell|job|agent|subagent|timer|terminal|command|monitor)s?\s+(?:still\s+)?running|timer\s+(?:running|active|pending)|` + claudeBgCounts + `)(?:\s*(?:[·•|]|↓\s*to\s+manage\b).*)?$`,
)

func looksLikePromptlessBgStatus(line string) bool {
	if bgAbovePromptStatusRe.MatchString(line) || agyBgSubagentPromptlessRe.MatchString(line) {
		return true
	}
	for _, seg := range strings.FieldsFunc(line, func(r rune) bool { return r == '·' || r == '•' }) {
		if bgAbovePromptStatusRe.MatchString(strings.TrimSpace(seg)) {
			return true
		}
	}
	return false
}

func matchBottomFooter(screen string, allowAgyTray bool, match func(line string, aboveOrPromptless, hasRealPrompt bool) bool) bool {
	lines := bottomNonEmptyLines(screen, bgPromptScanLines)
	hasRealPrompt := false
	hasPrompt := false
	for i, l := range lines {
		if bgPromptLineRe.MatchString(l) {
			if idlePromptLineRe.MatchString(l) {
				hasRealPrompt = true
				hasPrompt = true
			} else if i < bgPromptlessScanLines {
				hasPrompt = true
			}
			break
		}
	}
	if !hasRealPrompt && len(lines) > bgPromptlessScanLines {
		lines = lines[:bgPromptlessScanLines]
	}
	sawFooter := false
	abovePrompt := false
	for _, l := range lines {
		if bgPromptLineRe.MatchString(l) {
			if sawFooter || abovePrompt {
				break
			}
			abovePrompt = true
			continue
		}
		if strings.HasPrefix(l, "●") || strings.HasPrefix(l, "⏺") {
			if abovePrompt {
				break
			}
			if hasRealPrompt {
				if allowAgyTray && agyActiveAgentTrayRe.MatchString(l) {
					return true
				}
				if agyActiveAgentTrayRe.MatchString(l) || agySwarmTrayRe.MatchString(l) {
					sawFooter = true
				}
			}
			continue
		}
		if abovePrompt {
			if bgAbovePromptStatusRe.MatchString(l) && match(l, true, hasRealPrompt) {
				return true
			}
			break
		}
		sawFooter = true
		if !hasPrompt && !looksLikePromptlessBgStatus(l) {
			continue
		}
		if match(l, !hasPrompt, hasRealPrompt) {
			return true
		}
	}
	return false
}

func matchesAgySubagentFooter(line string, promptless bool) bool {
	if promptless {
		return agyBgSubagentPromptlessRe.MatchString(line)
	}
	return agyBgSubagentFooterRe.MatchString(line)
}

// hasBackground looks at the bottom status area of a screen (skipping box
// borders and assistant prose above the prompt when a footer is present) to
// detect running background tasks, shells, subagents, or timers.
func hasBackground(screen string) bool {
	return matchBottomFooter(screen, true, func(l string, aboveOrPromptless, hasRealPrompt bool) bool {
		return bgFooter.MatchString(l) ||
			matchesClaudeBackgroundCounts(l, aboveOrPromptless) ||
			matchesAgySubagentFooter(l, aboveOrPromptless || !hasRealPrompt)
	})
}

// hasClaudeBackgroundShell recognizes Claude Code's shell and monitor counts.
func hasClaudeBackgroundShell(screen string) bool {
	return matchBottomFooter(screen, false, func(l string, aboveOrPromptless, _ bool) bool {
		return matchesClaudeBackgroundCounts(l, aboveOrPromptless)
	})
}

func matchesClaudeBackgroundCounts(line string, abovePrompt bool) bool {
	if !claudeBgShellFooterRe.MatchString(line) {
		return false
	}
	// A bare count above the input can be stale command output. Claude
	// puts count-only segments below the input or next to a manage hint.
	return !abovePrompt || bgFooter.MatchString(line) ||
		strings.HasPrefix(strings.ToLower(line), "status:") || strings.Contains(line, "↓ to manage")
}

// background says whether a stopped agent has background work.
func (h *Herdr) background(pane, status string) bool {
	return (status == workerStatusDone || status == workerStatusIdle) && h.freshProbe(pane, false).bg
}

// freshProbe is pane's last screen probe (probeScreenStatus, shared with the
// status fixes). One older than a few seconds is redone off the caller's path,
// so the state stream never waits on a screen read. busy: its agent works now,
// so what is read tells its mode, and is no answer to whether it asks.
func (h *Herdr) freshProbe(pane string, busy bool) askCheck {
	h.mu.Lock()
	c := h.asks[pane]
	stale := time.Since(c.at) > 4*time.Second && !h.probing[pane]
	if stale {
		if h.probing == nil {
			h.probing = map[string]bool{}
		}
		h.probing[pane] = true
	}
	h.mu.Unlock()
	if stale {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			h.probeScreenStatus(ctx, pane)
			h.mu.Lock()
			if c, ok := h.asks[pane]; ok && busy {
				c.busy = true
				h.asks[pane] = c
			}
			delete(h.probing, pane)
			h.mu.Unlock()
		}()
	}
	return c
}

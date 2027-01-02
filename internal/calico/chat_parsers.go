package calico

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	// Large log records. Use the copying defaults: a transcript keeps
	// messages long after the read buffer is gone.
	logjson "github.com/segmentio/encoding/json"
)

// noise filters harness-injected text that isn't part of the human conversation.
func noise(s string) bool {
	s = strings.TrimSpace(s)
	return s == "" || strings.HasPrefix(s, "<") || strings.HasPrefix(s, "# AGENTS.md") ||
		strings.HasPrefix(s, "Caveat: ")
}

// pastedContentRe matches the <pasted_content> envelope Claude Code writes
// around text delivered through bracketed paste into its PTY — the mechanism
// Calico's herdr uses for worker task briefs and later `calico send`
// follow-ups. The closing tag repeats the id attribute in real transcripts
// (e.g. </pasted_content id="25c2">), so the tag tail is matched loosely.
var pastedContentRe = regexp.MustCompile(`(?s)<pasted_content\b[^>]*>(.*?)</pasted_content\b[^>]*>`)

// unwrapPastedContent strips Claude Code's <pasted_content> wrapper and
// returns the pasted body. Every envelope in s is unwrapped (multiple pastes
// concatenate), while text outside the envelopes is preserved; strings without
// the marker are returned unchanged. Other harness XML such as
// <system-reminder> or <command-name> is never touched, so noise() still
// filters those. An unclosed/malformed envelope is left intact (the safe
// pre-fix behavior: noise() drops it).
func unwrapPastedContent(s string) string {
	if !strings.Contains(s, "<pasted_content") {
		return s
	}
	return strings.TrimSpace(pastedContentRe.ReplaceAllString(s, "$1"))
}

var claudeImageMarkRe = regexp.MustCompile(`^\s*\[Image #\d+\]\s*`)

// dropImageMarks drops the "[Image #N]" Claude Code opens a message's text
// with for each of its n images; one the user wrote past them stays.
func dropImageMarks(s string, n int) string {
	for ; n > 0; n-- {
		s = claudeImageMarkRe.ReplaceAllString(s, "")
	}
	return s
}

// Keep later blocks when a field has the wrong type. The fast decoder stops
// there, while encoding/json fills the rest and rejects syntax errors as a whole.
func decodeLogBlocks[T any](raw json.RawMessage, blocks *[]T) {
	if err := logjson.Unmarshal(raw, blocks); err != nil {
		*blocks = nil
		_ = json.Unmarshal(raw, blocks)
	}
}

// textOf flattens string-or-blocks content into plain text.
func textOf(raw json.RawMessage) string {
	var s string
	if len(raw) > 0 && raw[0] != '[' && logjson.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	decodeLogBlocks(raw, &blocks)
	var b strings.Builder
	for _, bl := range blocks {
		if bl.Text != "" {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(bl.Text)
		} else if bl.Type == "image" {
			b.WriteString("[image]")
		}
	}
	return b.String()
}

// isClaudeCompactContinuation reports whether text is the auto-compact
// continuation summary Claude Code injects as a synthetic role=user message
// when a conversation runs out of context.
func isClaudeCompactContinuation(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" {
		return false
	}
	const prefix = "this session is being continued from a previous conversation that ran out of context"
	return strings.HasPrefix(strings.ToLower(t), prefix)
}

var (
	systemRetryWorkerRe   = regexp.MustCompile(`(?i)^(?:\[calico\]\s+)?retrying after a temporary model interruption\s*[—–-]{1,2}\s*please continue your previous task from where you left off\.?$`)
	systemRetryRouterRe   = regexp.MustCompile(`(?i)^\[calico\]\s+your last turn stopped after a temporary interruption\.\s+carry on with what you were doing;\s+the events you had are still yours to handle\.?$`)
	systemRetryWatchdogRe = regexp.MustCompile(`(?i)^\[calico\]\s+your last turn stopped:\s+(?:nothing on your screen changed for \d+\s+min,\s+so calico interrupted it\.\s+carry on with what you were doing;\s+the events you had are still yours to handle\.(?:\s+a command that hangs is a job for a worker:\s+hand it over\.?)?|(?:interrupted by human after \d+m without progress\.|screen unchanged for \d+m;\s+interrupted\.)\s+resume your pending events\.?)$`)
)

// isSystemRetryPrompt reports whether text is a Hub-injected automatic retry or
// resume prompt (worker model-interruption retry, router temporary-interruption
// retry, or router inactivity watchdog interrupt). Tight full-string anchoring
// avoids false positives on genuine human messages that quote or discuss retries.
func isSystemRetryPrompt(s string) bool {
	norm := strings.Join(strings.Fields(s), " ")
	if norm == "" {
		return false
	}
	return systemRetryWorkerRe.MatchString(norm) ||
		systemRetryRouterRe.MatchString(norm) ||
		systemRetryWatchdogRe.MatchString(norm)
}

func isClaudeBackgroundOrigin(kind string) bool {
	switch kind {
	case "task-notification", "monitor-event":
		return true
	}
	return false
}

func isClaudeBackgroundEnvelope(text string) bool {
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "<system-reminder>"))
	return strings.HasPrefix(text, "<task-notification>") || strings.HasPrefix(text, "<monitor-event>")
}

// startClaudeBackgroundTurn: a background task's notice (text) delivered starts a turn of the agent's own.
// It is taken in (taskNotice) unless it is the delivery of one already taken in as it was enqueued: the
// enqueue of the same text it was sent with (sent: when, Unix ms; 0 when it does not say, then the oldest
// such enqueue not delivered yet). changed says it settled a call.
func (t *transcript) startClaudeBackgroundTurn(tsMs int64, text string, sent int64) (changed bool) {
	t.finishRunningThoughts(tsMs)
	t.lastID = ""
	t.backgroundTurn, t.turnEnded = true, false
	key := strings.TrimSpace(text)
	if q := t.enqueued[key]; len(q) > 0 {
		i := 0
		if sent != 0 {
			i = slices.Index(q, sent)
		}
		if i >= 0 {
			if len(q) == 1 {
				delete(t.enqueued, key)
			} else {
				t.enqueued[key] = slices.Delete(q, i, i+1)
			}
			return false
		}
	}
	return t.taskNotice(text, orZero(sent, tsMs))
}

// enqueueNotice takes in a task notice when it is enqueued (it may never be delivered), its text kept to
// know its delivery; a message of mine enqueued is none, however it reads.
func (t *transcript) enqueueNotice(text string, at int64) (changed bool) {
	if !isClaudeBackgroundEnvelope(text) {
		return false
	}
	if t.enqueued == nil {
		t.enqueued = map[string][]int64{}
	}
	key := strings.TrimSpace(text)
	t.enqueued[key] = append(t.enqueued[key], at)
	return t.taskNotice(text, at)
}

// queuedMsg is a message of mine sent while the agent was busy, waiting in Claude Code's queue.
type queuedMsg struct {
	Text string `json:"text"`
	At   int64  `json:"at"` // when it was enqueued, Unix ms
	// It has a pasted image, whose path its text no longer names.
	Image bool `json:"image,omitempty"`
}

var slashCommandRe = regexp.MustCompile(`^/[\w-]+(?:\s|$)`)

// queueLine follows my messages through Claude Code's queue. An enqueue adds one; a remove (the agent took
// it mid-turn) and a popAll (one line for each, taken back into the input box) name the one that left. A
// dequeue names none: the user line it becomes says which (dequeued). Notices, other sessions' messages
// and slash commands are none of mine to wait for. changed says the queue is another.
func (t *transcript) queueLine(op, text string, at int64) (changed bool) {
	text = unwrapPastedContent(text)
	if body, ok := calicoBody(text); ok {
		text = body
	}
	marks := strings.Count(text, "[Image #")
	text = strings.TrimSpace(dropImageMarks(text, marks))
	switch op {
	case "enqueue":
		if marks == 0 && (noise(text) || slashCommandRe.MatchString(text)) { // one with an image is no notice, whatever its text
			return false
		}
		t.queued = append(t.queued, queuedMsg{Text: text, At: at, Image: marks > 0})
		return true
	case "remove", "popAll":
		if i := slices.IndexFunc(t.queued, func(q queuedMsg) bool { return q.Text == text }); i >= 0 {
			if op == "popAll" {
				t.popped = append(t.popped, t.queued[i])
			}
			t.queued = slices.Delete(t.queued, i, i+1)
			return true
		}
		if op == "popAll" && (text != "" || marks > 0) { // one not shown as waiting (a slash command) comes back all the same
			t.popped = append(t.popped, queuedMsg{Text: text, At: at, Image: marks > 0})
		}
	}
	return false
}

// dequeued: a message of mine (text) opened a turn, so the queued ones it carries have left the queue, and
// any before them (first in, first out). When it carries none, the queue is an ended run's leftover: while
// messages wait, theirs is the next turn.
func (t *transcript) dequeued(text string) {
	if len(t.queued) == 0 || strings.HasPrefix(text, "[Request interrupted") {
		return
	}
	if i := slices.IndexFunc(t.queued, func(q queuedMsg) bool {
		return q.Text == strings.TrimSpace(text) || q.Text == "" && strings.HasPrefix(text, "[image")
	}); i >= 0 {
		t.queued = slices.Delete(t.queued, 0, i+1)
		return
	}
	n := len(t.queued) // several may go as one
	t.queued = slices.DeleteFunc(t.queued, func(q queuedMsg) bool { return q.Text != "" && strings.Contains(text, q.Text) })
	if len(t.queued) == n {
		t.queued = nil
	}
}

// taskNotice takes in a background task's notice, sent at. It is the task's state change (onTask, by its
// task id): failed, stopped, or finished, unless a sub-agent says it waits on background work of its own
// (its run over, it is not). It settles the call it names, the one that started the run it ends (a
// sub-agent's launch, or the SendMessage that resumed it). changed says it settled one.
func (t *transcript) taskNotice(text string, at int64) (changed bool) {
	tags := map[string]string{}
	for _, m := range claudeNoticeRe.FindAllStringSubmatch(text, -1) {
		if _, ok := tags[m[1]]; !ok {
			tags[m[1]] = strings.TrimSpace(m[2])
		}
	}
	if tags["status"] == "" {
		return false
	}
	status := "done" // completed, or a finish not named otherwise
	switch tags["status"] {
	case "failed":
		status = "error"
	case "killed", "stopped":
		status = "stopped"
	default:
		if strings.Contains(tags["summary"], claudeAgentWaiting) {
			status = "running"
		}
	}
	if t.onTask != nil && tags["task-id"] != "" {
		t.onTask(taskEvent{id: tags["task-id"], status: status, at: at, summary: tags["summary"], run: tags["tool-use-id"], notice: true})
	}
	m := t.tools[tags["tool-use-id"]]
	if m == nil || m.Subagent == nil || m.Status != "running" || status == "running" {
		return false
	}
	switch status {
	case "error":
		m.Status, m.Error = "error", true
	case "stopped":
		m.Status = "interrupted"
	default:
		m.Status = "done"
	}
	m.outAt = t.lineAt
	if at > 0 && m.StartedAt > 0 && at >= m.StartedAt {
		m.DurationMs = at - m.StartedAt
	}
	return true
}

var claudeNoticeRe = regexp.MustCompile(`<(task-id|tool-use-id|status|summary)>([^<]*)</`)

// claudeAgentWaiting is how Claude Code's notice says a sub-agent's run ended with background work of its own
// still going (`Agent "…" is waiting on its own background work`), where a finished one says `… finished`.
const claudeAgentWaiting = "is waiting on its own background work"

// claudeSubagentDir is where Claude Code keeps the sub-agents of the session logged at path.
func claudeSubagentDir(path string) string { return strings.TrimSuffix(path, ".jsonl") + "/subagents" }

// isClaudeSubagentLog: path is a sub-agent's own log (subagents/agent-<id>.jsonl), whose lines are sidechain.
func isClaudeSubagentLog(path string) bool {
	return filepath.Base(filepath.Dir(path)) == "subagents" && strings.HasPrefix(filepath.Base(path), "agent-")
}

// claudeAgentResult is what a tool's result says of a sub-agent: an Agent call's that it was only launched
// to run on its own (launched, with its id), a SendMessage's that it resumed one (resumed).
func claudeAgentResult(raw json.RawMessage) (launched bool, id, resumed string) {
	var r struct {
		Status  string `json:"status"`
		AgentID string `json:"agentId"`
		Resumed string `json:"resumedAgentId"`
	}
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &r) != nil {
		return false, "", ""
	}
	return r.Status == "async_launched", r.AgentID, r.Resumed
}

// forkDirective is what a forked sub-agent was asked: its directive past the boilerplate it opens with.
func forkDirective(s string) string {
	_, rest, ok := strings.Cut(s, "</fork-boilerplate>")
	if !ok {
		return s
	}
	rest = strings.TrimSpace(rest)
	return strings.TrimSpace(strings.TrimPrefix(rest, "Your directive:"))
}

// refused notes that a safety classifier stopped the agent's reply, which goes on: by the same model, or by the one
// named. Claude Code may try the same one, then hand over: one note, of the last.
func (t *transcript) refused(tsMs int64, model string) bool {
	t.finishRunningThoughts(tsMs)
	if n := len(t.msgs); model != "" && n > 0 && t.msgs[n-1].Kind == "refusal" {
		t.msgs[n-1].Name, t.msgs[n-1].StartedAt = model, tsMs // what the first try was writing is over too (said)
	} else {
		t.add(&Message{Kind: "refusal", Name: model, StartedAt: tsMs})
	}
	return true
}

// isNarration tells a thinking block that sums up what the agent said between its calls from one of what it thought:
// the server tags the first "narration" in the signature's header. A signature it cannot read, or an older one, is a thought's.
func isNarration(signature string) bool {
	sig, _ := base64.StdEncoding.DecodeString(signature)
	for _, envelope := range pbBytes(sig, 2) {
		for _, header := range pbBytes(envelope, 1) {
			for _, kind := range pbBytes(header, 8) {
				if string(kind) == "narration" {
					return true
				}
			}
		}
	}
	return false
}

func (t *transcript) claudeLine(line []byte) bool {
	var e struct {
		Type            string `json:"type"`
		Timestamp       string `json:"timestamp"`
		Tag             string `json:"tag"`
		Subtype         string `json:"subtype"`
		Direction       string `json:"direction"` // system model_refusal_fallback: "retry" hands over to FallbackModel
		FallbackModel   string `json:"fallbackModel"`
		RefusalRetry    bool   `json:"refusalRetry"` // a meta line: the model is told its reply was stopped, and tries again
		CompactMetadata *struct {
			PreTokens int `json:"preTokens"`
		} `json:"compactMetadata"`
		IsMeta            bool            `json:"isMeta"`
		IsCompactSummary  bool            `json:"isCompactSummary"`
		IsAPIErrorMessage bool            `json:"isApiErrorMessage"`
		IsError           bool            `json:"is_error"`
		Sidechain         bool            `json:"isSidechain"`
		ParentUUID        *string         `json:"parentUuid"`
		Operation         string          `json:"operation"` // queue-operation: enqueue, remove…
		Queued            json.RawMessage `json:"content"`   // queue-operation: what it queues
		SentAtMs          int64           `json:"sentAtMs"`  // a queued message delivered: when it was enqueued
		ToolUseResult     json.RawMessage `json:"toolUseResult"`
		Message           struct {
			ID         string          `json:"id"`
			Content    json.RawMessage `json:"content"`
			StopReason string          `json:"stop_reason"`
			Usage      *claudeUsage    `json:"usage"`
		} `json:"message"`
		Origin *struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
			Body string `json:"body"`
		} `json:"origin"`
		Attachment *struct {
			Type        string          `json:"type"`
			Prompt      json.RawMessage `json:"prompt"`
			CommandMode string          `json:"commandMode"`
			Origin      *struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			} `json:"origin"`
			TaskID string `json:"taskId"` // task_status: a background task's state as Claude Code reports it
			Status string `json:"status"`
		} `json:"attachment"`
	}
	if logjson.Unmarshal(line, &e) != nil || e.Sidechain && !t.sidechain {
		return false
	}
	if t.sidechain && e.Type == "assistant" && e.ParentUUID == nil { // a fork opens with its parent's call that made it
		return false
	}
	if e.Type == "queue-operation" { // a notice only enqueued, perhaps never delivered: taken in, no turn
		text, at := textOf(e.Queued), parseTimestampMs(e.Timestamp)
		changed := t.queueLine(e.Operation, text, at)
		if e.Operation == "enqueue" {
			return t.enqueueNotice(text, at) || changed
		}
		return changed
	}
	if e.Type == "assistant" && e.Message.Usage != nil {
		e.Message.Usage.applyTo(&t.usage)
	}
	tsMs := parseTimestampMs(e.Timestamp)
	// What the human typed while the agent was busy is logged as a queued
	// command once the agent takes it, not as a user line.
	if a := e.Attachment; e.Type == "attachment" && a != nil && a.Type == "task_status" {
		st := map[string]string{"running": "running", "completed": "done", "failed": "error", "killed": "stopped", "stopped": "stopped"}[a.Status]
		if t.onTask != nil && a.TaskID != "" && st != "" { // as a notice naming no call: one from before the latest resume is that run's
			t.onTask(taskEvent{id: a.TaskID, status: st, at: tsMs, notice: true})
		}
		return false
	}
	if a := e.Attachment; e.Type == "attachment" && a != nil && a.Type == "queued_command" {
		kind := ""
		if a.Origin != nil {
			kind = a.Origin.Kind
		}
		text, imgs := promptText(a.Prompt)
		if isClaudeBackgroundOrigin(kind) || isClaudeBackgroundOrigin(a.CommandMode) ||
			(kind == "" && isClaudeBackgroundEnvelope(text)) {
			return t.startClaudeBackgroundTurn(tsMs, text, tsMs) // a queued command bears its enqueue's time
		}
		// Bracketed-paste delivery (Calico briefs and calico send follow-ups)
		// is logged wrapped in <pasted_content>; unwrap before calicoBody/noise
		// or noise() drops the whole message as an XML tag.
		text = unwrapPastedContent(text)
		if body, ok := calicoBody(text); ok {
			text, kind = body, "human"
		}
		if kind != "human" || strings.TrimSpace(text) == "" || noise(text) {
			return false
		}
		t.finishRunningThoughts(tsMs)
		t.add(&Message{Kind: "user", Text: strings.TrimSpace(dropImageMarks(text, imgs)), StartedAt: tsMs})
		t.lastID = ""
		return true
	}
	if e.Type == "user" && ((e.Origin != nil && isClaudeBackgroundOrigin(e.Origin.Kind)) ||
		(e.IsMeta && isClaudeBackgroundEnvelope(textOf(e.Message.Content)))) {
		return t.startClaudeBackgroundTurn(tsMs, textOf(e.Message.Content), e.SentAtMs)
	}
	if e.IsMeta && e.RefusalRetry {
		return t.refused(tsMs, "")
	}
	if e.Subtype == "model_refusal_fallback" && e.Direction == "retry" {
		return t.refused(tsMs, e.FallbackModel)
	}
	if e.Type == "system" && strings.EqualFold(strings.TrimSpace(e.Subtype), "turn_duration") {
		t.turnEnded = true
		if t.backgroundTurn {
			return false
		}
		if !t.hasRunningToolInCurrentTurn() && !t.currentTurnTailIsError() {
			t.turnEndUserCount = t.userCount
			t.turnEndClean = true
		} else {
			t.turnEndClean = false
		}
		return false
	}
	if e.Type == "system" { // around a compaction's summary: its size before, and after it that no one was there
		if e.CompactMetadata != nil {
			t.preTokens = e.CompactMetadata.PreTokens
		}
		if e.Subtype == "compact_boundary" { // its summary may have been written well before
			t.noteCompaction(tsMs)
		}
		if n := len(t.msgs); e.Tag == "compacted_while_away" && n > 0 && t.msgs[n-1].Kind == "compaction" {
			t.msgs[n-1].Idle = true
			return true
		}
		return false
	}
	if e.Type == "result" {
		t.turnEnded = true
		if t.backgroundTurn {
			return false
		}
		subLow := strings.ToLower(strings.TrimSpace(e.Subtype))
		if !e.IsError && !strings.HasPrefix(subLow, "error") && !t.hasRunningToolInCurrentTurn() && !t.currentTurnTailIsError() {
			t.turnEndUserCount = t.userCount
			t.turnEndClean = true
		} else {
			t.turnEndClean = false
		}
		return false
	}

	if len(e.Message.Content) == 0 {
		if e.Type == "assistant" {
			t.noteRawAssistant(tsMs)
		}
		return false
	}
	if e.IsMeta && !e.IsCompactSummary {
		// A message Calico delivered through the peer inbox is logged as meta; it is the human's.
		if e.Type != "user" || e.Origin == nil || e.Origin.Kind != "peer" || e.Origin.Name != "Calico" {
			if t.sidechain && e.Type == "user" && e.Origin != nil && (e.Origin.Kind == "coordinator" || e.Origin.Kind == "peer") {
				t.askedAt = t.lineAt
			}
			if e.Type == "user" && len(t.queued) > 0 { // a prompt of its own schedule, queued as mine are
				return t.queueLine("remove", textOf(e.Message.Content), 0)
			}
			return false
		}
		body := stripPeerHead(e.Origin.Body)
		if body == "" {
			return false
		}
		t.finishRunningThoughts(tsMs)
		t.dequeued(body)
		t.add(&Message{Kind: "user", Text: body, StartedAt: tsMs})
		t.lastID = ""
		return true
	}
	switch e.Type {
	case "user":
		var s string
		if e.Message.Content[0] != '[' && logjson.Unmarshal(e.Message.Content, &s) == nil {
			s = unwrapPastedContent(s)
			isCompact := e.IsCompactSummary || isClaudeCompactContinuation(s)
			if !isCompact {
				if body, ok := calicoBody(s); ok {
					s = body // a message Calico delivered through the peer inbox
				}
				if noise(s) {
					return false
				}
			} else if strings.TrimSpace(s) == "" {
				return false
			}
			t.finishRunningThoughts(tsMs)
			kind := "user"
			if isCompact {
				kind = "compaction"
				s = strings.TrimSpace(s)
			} else {
				t.dequeued(s)
			}
			t.add(&Message{Kind: kind, Text: s, StartedAt: tsMs})
			t.lastID = ""
			return true
		}
		var blocks []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			ToolUseID string          `json:"tool_use_id"`
			Content   json.RawMessage `json:"content"`
			IsError   bool            `json:"is_error"`
			Source    imageSource     `json:"source"`
		}
		decodeLogBlocks(e.Message.Content, &blocks)
		changed := false
		var text []string
		imgs := 0
		for _, b := range blocks {
			switch b.Type {
			case "tool_result":
				if b.IsError && t.planFailed(b.ToolUseID) {
					changed = true
				}
				if m := t.wraps[b.ToolUseID]; m != nil { // the end-of-turn box, once the app took it: a refused one leaves nothing
					delete(t.wraps, b.ToolUseID)
					if !b.IsError && !strings.HasPrefix(strings.TrimSpace(textOf(b.Content)), wrapRefused) {
						t.wrapUp(m)
						changed = true
					}
					continue
				}
				if m := t.tools[b.ToolUseID]; m != nil {
					output := textOf(b.Content)
					attachToolOutput(m, output, b.IsError)
					m.outAt = t.lineAt
					if m.Kind == "ask" {
						m.claudeAnswers(e.ToolUseResult)
					}
					if len(m.PlanSteps) > 0 {
						t.planTaken(m, b.IsError)
					}
					launched, id, resumed := claudeAgentResult(e.ToolUseResult)
					if t.onTask != nil && !b.IsError && (launched && id != "" || resumed != "") {
						t.onTask(taskEvent{id: orStr(resumed, id), status: "running", at: tsMs, run: b.ToolUseID})
					}
					if u, ok := t.bgUses[b.ToolUseID]; ok {
						delete(t.bgUses, b.ToolUseID)
						t.backgroundResult(u, output, e.ToolUseResult, b.IsError, tsMs)
					}
					if m.Subagent != nil && !b.IsError && launched { // only launched: it runs on
						m.Status, m.Subagent.Background = "running", true
						m.Subagent.launchAt = t.lineAt
						changed = true
						continue
					}
					// The patch Claude Code keeps with an edit's result knows the file around it: its count,
					// MultiEdit's and replace_all's included, is the one to keep.
					if len(blocks) == 1 && !b.IsError && m.Category == "edit" {
						if a, d, ok := claudePatchLines(e.ToolUseResult); ok {
							m.DiffStat = diffStatOf(a, d)
						}
					}
					if tsMs > 0 && m.StartedAt > 0 && tsMs >= m.StartedAt {
						m.DurationMs = tsMs - m.StartedAt
					}
					changed = true
				}
			case "text":
				bt := unwrapPastedContent(b.Text)
				if t.sidechain {
					bt = forkDirective(bt)
				}
				if !noise(bt) {
					text = append(text, bt)
				}
			case "image":
				text = append(text, imageToken(b.Source))
				imgs++
			}
		}
		if len(text) > 0 {
			joined := strings.Join(text, "\n")
			isCompact := e.IsCompactSummary || isClaudeCompactContinuation(joined)
			t.finishRunningThoughts(tsMs)
			kind := "user"
			if isCompact {
				kind = "compaction"
				joined = strings.TrimSpace(joined)
			} else {
				joined = dropImageMarks(joined, imgs)
				t.dequeued(joined)
			}
			t.add(&Message{Kind: kind, Text: joined, StartedAt: tsMs})
			t.lastID = ""
			changed = true
		}
		return changed
	case "assistant":
		t.noteRawAssistant(tsMs)
		if e.Message.ID != t.lastID {
			t.idAt = t.lineAt
		}
		var blocks []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			Thinking  string          `json:"thinking"`
			Signature string          `json:"signature"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
		}
		decodeLogBlocks(e.Message.Content, &blocks)
		changed := false
		sawToolUse := false
		for bi, b := range blocks {
			switch b.Type {
			case "thinking":
				th := strings.TrimSpace(orStr(b.Thinking, b.Text))
				if th == "" {
					continue
				}
				if isNarration(b.Signature) {
					t.add(&Message{Kind: "assistant", Text: th, Phase: "interim", StartedAt: tsMs})
					changed = true
					continue
				}
				if n := len(t.msgs); n > 0 && e.Message.ID != "" && t.lastID == e.Message.ID && t.msgs[n-1].Kind == "thought" {
					prev := t.msgs[n-1]
					if !prev.Truncated {
						prev.Text, prev.Truncated = clipThought(prev.Text+"\n\n"+th, maxThought)
						prev.Summary = thoughtSummary(prev.Text)
					}
					if tsMs > 0 && prev.StartedAt > 0 && tsMs > prev.StartedAt {
						prev.DurationMs = tsMs - prev.StartedAt
					}
				} else {
					sid := ""
					if e.Message.ID != "" {
						sid = fmt.Sprintf("thought:%s:%d", e.Message.ID, bi)
					}
					body, truncated := clipThought(th, maxThought)
					t.add(&Message{
						Kind:      "thought",
						Text:      body,
						Summary:   thoughtSummary(body),
						StepID:    sid,
						Status:    "done",
						StartedAt: tsMs,
						Truncated: truncated,
					})
				}
				changed = true
			case "text":
				if strings.TrimSpace(b.Text) == "" {
					continue
				}
				if e.IsAPIErrorMessage {
					t.interruptTailThoughts(tsMs)
				} else {
					t.finishRunningThoughts(tsMs)
				}
				// Claude Code streams one API message as several entries; merge them, but no reply into a narration, nor
				// into the message before, when all this one had said yet was a thought left empty.
				if n := len(t.msgs); n > 0 && t.lastID == e.Message.ID && t.msgs[n-1].at >= t.idAt && t.msgs[n-1].Kind == "assistant" && t.msgs[n-1].Error == e.IsAPIErrorMessage && t.msgs[n-1].Phase != "interim" {
					t.msgs[n-1].Text += "\n\n" + b.Text
				} else {
					t.add(&Message{Kind: "assistant", Text: b.Text, Error: e.IsAPIErrorMessage, StartedAt: tsMs})
				}
				// It stopped here: a reply, whatever wakes it later in the same turn (a background task's
				// notice, a hook, its own schedule). A note before a tool call stops for tool_use.
				if n := len(t.msgs); e.Message.StopReason == "end_turn" && n > 0 && t.msgs[n-1].Kind == "assistant" { // none kept before a side chat's first question
					t.msgs[n-1].Phase = "final"
				}
				changed = true
			case "tool_use":
				sawToolUse = true
				t.finishRunningThoughts(tsMs)
				if m := askOf(b.Name, b.Input); m != nil {
					m.StartedAt = tsMs
					switch m.Name {
					case "AskUserQuestion":
						t.tools[b.ID] = m // its result is the answer
					case "wrap_up", "recap":
						if t.wraps == nil {
							t.wraps = map[string]*Message{}
						}
						t.wraps[b.ID] = m
						continue
					}
					t.add(m)
					changed = true
					continue
				}
				t.markTurnAssistantsInterim()
				m := buildToolMessage(b.Name, b.Input)
				if b.Name == planTool {
					t.takePlan(m, b.Input)
				}
				if b.ID != "" {
					m.StepID = "tool:" + b.ID
				}
				if t.onTask != nil {
					t.noteBackgroundUse(b.ID, b.Name, b.Input, tsMs)
				}
				m.Status = "running"
				m.StartedAt = tsMs
				t.tools[b.ID] = m
				t.add(m)
				changed = true
			}
		}
		stopLow := strings.ToLower(strings.TrimSpace(e.Message.StopReason))
		switch {
		case sawToolUse || stopLow == "tool_use":
			t.turnEndClean, t.turnEnded = false, false
		case e.IsAPIErrorMessage:
			t.turnEndClean = false
		case stopLow == "end_turn" || stopLow == "stop_sequence":
			t.turnEnded = true
			if !t.backgroundTurn && !t.hasRunningToolInCurrentTurn() && !t.currentTurnTailIsError() {
				t.turnEndUserCount = t.userCount
				t.turnEndClean = true
			}
		}
		t.lastID = e.Message.ID
		return changed
	}
	return false
}

func isCodexAsyncAskName(name string) bool {
	return name == "request_user_input_async" || name == "message_user:request_user_input_async"
}

func isAsyncAskAcceptedAck(out string) bool {
	var ack struct {
		Accepted bool            `json:"accepted"`
		Answers  json.RawMessage `json:"answers"`
		Answer   json.RawMessage `json:"answer"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &ack) != nil {
		return false
	}
	return ack.Accepted && len(ack.Answers) == 0 && len(ack.Answer) == 0
}

func (t *transcript) codexLine(line []byte) bool {
	var e struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Payload   struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Phase   string          `json:"phase"`
			Message string          `json:"message"`
			Content json.RawMessage `json:"content"`
			Summary []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"summary"`
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			Input     json.RawMessage `json:"input"`
			Action    json.RawMessage `json:"action"`
			CallID    string          `json:"call_id"`
			Output    json.RawMessage `json:"output"`
			Error     json.RawMessage `json:"error"`  // task_complete: what the turn failed on
			Item      json.RawMessage `json:"item"`   // item_completed: a FileChange's patch
			Author    string          `json:"author"` // agent_message: the agent it is from
		} `json:"payload"`
	}
	if logjson.Unmarshal(line, &e) != nil {
		return false
	}
	tsMs := parseTimestampMs(e.Timestamp)
	p := e.Payload
	if e.Type == "compacted" {
		t.noteCompaction(tsMs)
		return false
	}
	if e.Type == "event_msg" {
		switch p.Type {
		case "task_started":
			t.turnAsks = nil
		case "task_complete", "turn_complete", "agent_turn_complete":
			// A failed turn may say so only here, with no error event before.
			msg := codexTurnError(p.Error)
			t.turnEndUserCount, t.turnEndClean = t.userCount, msg == ""
			return t.codexFailure(msg, tsMs)
		case "item_completed":
			return t.codexFileChange(p.Item, tsMs) || t.noteSentAt(p.Item, tsMs)
		case "turn_aborted":
			t.turnEndClean = false
			// ponytail: one in a turn of the chat's an answer to another question closed shows so in the live
			// view alone, not in pages back; have awaitsOutput wait on it if that is ever missed.
			stopped := false
			for _, m := range t.turnAsks {
				if m.Output == "" && m.StartedAt > t.saidAt {
					m.Status, stopped = "interrupted", true
				}
			}
			return stopped
		case "error":
			t.turnEndClean = false
			msg := strings.TrimSpace(p.Message)
			low := strings.ToLower(msg)
			if strings.HasPrefix(low, "reconnecting") || strings.HasPrefix(low, "retrying") {
				return false
			}
			if extracted, ok := extractCodexJSONError(msg); ok {
				return t.codexFailure(extracted, tsMs)
			}
			if workerQuotaRe.MatchString(msg) {
				return t.codexFailure(p.Message, tsMs)
			}
		}
		return false
	}
	if e.Type != "response_item" {
		return false
	}
	switch p.Type {
	case "reasoning":
		t.noteRawAssistant(tsMs)
		var parts []string
		for _, s := range p.Summary {
			if txt := strings.TrimSpace(s.Text); txt != "" {
				parts = append(parts, txt)
			}
		}
		if len(parts) == 0 && len(p.Content) > 0 {
			if txt := strings.TrimSpace(textOf(p.Content)); txt != "" {
				parts = append(parts, txt)
			}
		}
		if len(parts) == 0 {
			return false
		}
		body, truncated := clipThought(strings.Join(parts, "\n\n"), maxThought)
		t.add(&Message{
			Kind:      "thought",
			Text:      body,
			Summary:   thoughtSummary(body),
			Status:    "done",
			StartedAt: tsMs,
			Truncated: truncated,
		})
		return true
	case "message":
		if p.Role != "user" && p.Role != "assistant" {
			return false
		}
		if p.Role == "assistant" {
			t.noteRawAssistant(tsMs)
		}
		var blocks []struct {
			Text string `json:"text"`
		}
		decodeLogBlocks(p.Content, &blocks)
		var parts []string
		var replies []askReply
		for _, b := range blocks {
			if p.Role == "user" {
				if shown, to, ok := codexReplyDisplay(b.Text); ok {
					b.Text, replies = shown, to // an answer to its questions, not the protocol text
				}
			}
			if p.Role == "assistant" || !noise(b.Text) {
				if strings.TrimSpace(b.Text) != "" {
					parts = append(parts, b.Text)
				}
			}
		}
		if len(parts) == 0 {
			return false
		}
		if len(parts) > 1 { // more than the answers: it reads whole
			replies = nil
		}
		text := strings.Join(parts, "\n\n")
		phase := ""
		if p.Role == "assistant" {
			if text = stripCodexMemCitation(text); text == "" {
				return false
			}
			// Codex tags assistant prose as commentary (mid-turn) or final_answer;
			// older rollouts omit it and keep the order-based inference.
			switch p.Phase {
			case "commentary":
				phase = "interim"
			case "final_answer":
				phase = "final"
			}
		}
		t.finishRunningThoughts(tsMs)
		t.add(&Message{Kind: p.Role, Text: text, Phase: phase, StartedAt: tsMs, Replies: replies})
		return true
	case "function_call", "custom_tool_call", "local_shell_call":
		t.noteRawAssistant(tsMs)
		args := p.Arguments
		if len(args) == 0 {
			args = p.Input
		}
		if len(args) == 0 {
			args = p.Action
		}
		toolName := p.Name
		if toolName == "" {
			if p.Type == "local_shell_call" {
				toolName = "local_shell_call"
			} else {
				toolName = "shell"
			}
		}
		t.finishRunningThoughts(tsMs)
		if p.Type == "function_call" {
			if m := askOf(toolName, args); m != nil {
				if p.CallID != "" {
					m.StepID = codexAskStep(p.CallID)
					if isCodexAsyncAskName(m.Name) {
						t.turnAsks = append(t.turnAsks, m)
					}
					t.tools[p.CallID] = m
				}
				m.StartedAt = tsMs
				t.add(m)
				return true
			}
		}
		t.markTurnAssistantsInterim()
		m := buildToolMessage(toolName, args)
		if p.CallID != "" {
			m.StepID = "tool:" + p.CallID
		}
		m.Status = "running"
		m.StartedAt = tsMs
		t.tools[p.CallID] = m
		t.add(m)
		return true
	case "function_call_output", "custom_tool_call_output":
		if m := t.tools[p.CallID]; m != nil {
			out := textOf(p.Output)
			if m.Kind == "ask" && isCodexAsyncAskName(m.Name) && isAsyncAskAcceptedAck(out) {
				return false
			}
			if m.Kind == "ask" {
				out = codexAnswersDisplay(m, out)
			}
			isErr := strings.Contains(out, "Process exited with code ") && !strings.Contains(out, "Process exited with code 0")
			attachToolOutput(m, out, isErr)
			m.outAt = t.lineAt
			if task := codexSpawnedTask(m, out); task != "" { // spawned: it runs on till its final answer comes
				m.Status, m.Subagent.ID, m.Subagent.Background = "running", task, true
				m.Subagent.launchAt = t.lineAt
				return true
			}
			if tsMs > 0 && m.StartedAt > 0 && tsMs >= m.StartedAt {
				m.DurationMs = tsMs - m.StartedAt
			}
			return true
		}
	case "agent_message":
		return t.codexChildAnswered(p.Author, p.Content, tsMs)
	}
	return false
}

// noteSentAt takes when I sent the message just read from raw, its item, which Codex logs right after it. One that
// opens like what Codex puts in itself (noise) was left out then: sent from here, it is mine.
func (t *transcript) noteSentAt(raw json.RawMessage, tsMs int64) bool {
	var it struct {
		Type     string          `json:"type"`
		ClientID string          `json:"client_id"`
		Content  json.RawMessage `json:"content"`
	}
	if logjson.Unmarshal(raw, &it) != nil || it.Type != "UserMessage" {
		return false
	}
	at := codexSentAt(it.ClientID)
	if at == 0 {
		return false
	}
	if text := strings.TrimSpace(textOf(it.Content)); text != "" && noise(text) && codexOwnWords(text) {
		t.finishRunningThoughts(tsMs)
		t.add(&Message{Kind: "user", Text: text, StartedAt: tsMs})
	}
	n := len(t.msgs)
	if n == 0 || t.msgs[n-1].Kind != "user" {
		return false
	}
	m := t.msgs[n-1]
	if m.SentAt = at; m.Replies == nil {
		t.saidAt = at
	}
	return true
}

// codexSpawnedTask is the task path (/root/<name>) of the child a spawn_agent call started, as its
// output names it; "" for any other call or output.
func codexSpawnedTask(m *Message, out string) string {
	if m.Subagent == nil || m.Name != "spawn_agent" {
		return ""
	}
	var r struct {
		Task string `json:"task_name"`
	}
	if json.Unmarshal([]byte(out), &r) != nil {
		return ""
	}
	return r.Task
}

// codexChildAnswered settles the spawn of the child author once its final answer comes in.
func (t *transcript) codexChildAnswered(author string, content json.RawMessage, tsMs int64) bool {
	if author == "" || !strings.HasPrefix(textOf(content), "Message Type: FINAL_ANSWER") {
		return false
	}
	for _, m := range t.tools {
		if m.Subagent != nil && m.Subagent.ID == author && m.Status == "running" {
			m.Status, m.outAt = "done", t.lineAt
			if tsMs > 0 && m.StartedAt > 0 && tsMs >= m.StartedAt {
				m.DurationMs = tsMs - m.StartedAt
			}
			return true
		}
	}
	return false
}

// codexTurnError is the message of the error a Codex turn ended on
// (task_complete's error), "" when it ended cleanly.
func codexTurnError(raw json.RawMessage) string {
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &e) != nil || strings.TrimSpace(e.Message) == "" {
		return ""
	}
	return e.Message // as written, its spaces kept
}

// codexFailure shows the error a Codex turn stopped on, in full. An error
// event and the turn's end can both carry one failure: it shows once, while
// a different error shows too.
func (t *transcript) codexFailure(msg string, tsMs int64) bool {
	if strings.TrimSpace(msg) == "" {
		return false
	}
	text := "⚠ " + msg
	if n := len(t.msgs); n > 0 {
		if last := t.msgs[n-1]; last.Kind == "assistant" && last.Error && last.TurnID == t.curTurnID() && strings.TrimSpace(last.Text) == strings.TrimSpace(text) {
			return false
		}
	}
	t.finishRunningThoughts(tsMs)
	t.add(&Message{Kind: "assistant", Text: text, Error: true, StartedAt: tsMs})
	return true
}

var codexMemCitationRe = regexp.MustCompile(`(?s)^<oai-mem-citation>\s*<citation_entries>.*?</citation_entries>\s*(?:<rollout_ids>.*?</rollout_ids>\s*)?</oai-mem-citation>$`)

// stripCodexMemCitation drops the memory-citation block Codex appends to the
// end of assistant replies. Only the last opening tag is considered, so the
// body may still mention the tag; incomplete or non-trailing blocks are kept.
func stripCodexMemCitation(text string) string {
	body := strings.TrimRight(text, " \t\r\n")
	i := strings.LastIndex(body, "<oai-mem-citation>")
	if i < 0 || !codexMemCitationRe.MatchString(body[i:]) {
		return text
	}
	return strings.TrimRight(body[:i], " \t\r\n")
}

var agyRequestRe = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)

// agyLine parses Antigravity CLI's brain/<id>/.system_generated/logs/transcript.jsonl.
func (t *transcript) agyLine(line []byte) bool {
	var e struct {
		Type      string `json:"type"`
		Source    string `json:"source"`
		Status    string `json:"status"`
		CreatedAt string `json:"created_at"`
		Content   string `json:"content"`
		Error     string `json:"error"`
		Thinking  string `json:"thinking"`
		Thought   string `json:"thought"`
		ToolCalls []struct {
			Name string          `json:"name"`
			Args json.RawMessage `json:"args"`
		} `json:"tool_calls"`
	}
	if json.Unmarshal(line, &e) != nil {
		return false
	}
	tsMs := parseTimestampMs(e.CreatedAt)
	switch e.Type {
	case "USER_INPUT":
		text := e.Content
		if m := agyRequestRe.FindStringSubmatch(text); m != nil {
			text = m[1]
		} else if noise(text) {
			return false
		}
		if strings.TrimSpace(text) == "" {
			return false
		}
		t.finishRunningThoughts(tsMs)
		t.add(&Message{Kind: "user", Text: text, StartedAt: tsMs})
		return true
	case "SYSTEM_MESSAGE": // in a sub-agent's own log, what its maker tells it reads as what I say does in mine
		if t.maker == nil {
			maker := agyTranscriptMeta(t.path).maker
			t.maker = &maker
		}
		m := agyMessageRe.FindStringSubmatch(e.Content)
		if m == nil || m[1] != *t.maker || strings.HasPrefix(m[2], "[swarm] new board message") {
			return false
		}
		t.finishRunningThoughts(tsMs)
		t.add(&Message{Kind: "user", Text: m[2], StartedAt: tsMs})
		return true
	case "PLANNER_RESPONSE":
		t.noteRawAssistant(tsMs)
		changed := false
		th := strings.TrimSpace(orStr(e.Thinking, e.Thought))
		if th != "" {
			body, truncated := clipThought(th, maxThought)
			t.add(&Message{
				Kind:      "thought",
				Text:      body,
				Summary:   thoughtSummary(body),
				Status:    "done",
				StartedAt: tsMs,
				Truncated: truncated,
			})
			changed = true
		}
		if strings.TrimSpace(e.Content) != "" {
			phase := ""
			if len(e.ToolCalls) > 0 {
				phase = "interim"
			}
			msg := &Message{Kind: "assistant", Text: e.Content, Phase: phase, StartedAt: tsMs}
			if strings.EqualFold(strings.TrimSpace(e.Status), "CANCELED") {
				msg.Status = "canceled"
			}
			t.add(msg)
			changed = true
		}
		if len(e.ToolCalls) > 0 {
			t.turnEndClean = false
			t.markTurnAssistantsInterim()
		} else if len(t.pending) == 0 && strings.TrimSpace(e.Content) != "" && !strings.EqualFold(strings.TrimSpace(e.Status), "CANCELED") {
			t.turnEndUserCount = t.userCount
			t.turnEndClean = true
		}
		for i, c := range e.ToolCalls {
			m := buildToolMessage(c.Name, c.Args)
			m.StepID = fmt.Sprintf("tool:%d:%d", t.lineAt, i)
			m.Status = "running"
			m.StartedAt = tsMs
			t.add(m)
			t.pending = append(t.pending, m)
			changed = true
		}
		return changed
	case "GENERIC":
		if len(t.pending) == 0 {
			return false
		}
		m := t.pending[0]
		t.pending = t.pending[1:]
		startMs, endMs := agyTimingFromContent(e.Content)
		if startMs > 0 {
			// Backfill duration on a preceding thought in the same turn when it
			// started at PLANNER_RESPONSE.created_at and has no duration yet.
			for i := len(t.msgs) - 1; i >= 0; i-- {
				prev := t.msgs[i]
				if prev.TurnID != m.TurnID || prev.Kind == "user" || prev.Kind == "compaction" || prev.Kind == "retry" {
					break
				}
				if prev.Kind == "thought" && prev.StartedAt > 0 && prev.DurationMs == 0 && startMs > prev.StartedAt {
					if d := startMs - prev.StartedAt; d < 10*60*1000 {
						prev.DurationMs = d
					}
					break
				}
			}
			m.StartedAt = startMs
			if len(m.PlanSteps) > 0 {
				m.PlanSteps = slices.Clone(m.PlanSteps)
				t.datePlan(m, m.planWas)
			}
		}
		m.planWas = nil
		if endMs > 0 && m.StartedAt > 0 && endMs >= m.StartedAt {
			m.DurationMs = endMs - m.StartedAt
		} else if tsMs > 0 && m.StartedAt > 0 && tsMs >= m.StartedAt {
			m.DurationMs = tsMs - m.StartedAt
		}
		isErr := strings.Contains(e.Content, "exited with code") && !strings.Contains(e.Content, "exited with code 0")
		attachToolOutput(m, agyOutput(e.Content), isErr)
		m.outAt = t.lineAt
		return true
	case "ERROR_MESSAGE":
		msg := orStr(strings.TrimSpace(e.Content), strings.TrimSpace(e.Error))
		if msg == "" {
			return false
		}
		t.finishRunningThoughts(tsMs)
		t.add(&Message{Kind: "assistant", Text: "⚠ " + msg, Error: true, StartedAt: tsMs})
		return true
	}
	return false
}

func agyToolSummary(raw json.RawMessage) string {
	return buildToolMessage("", raw).Input
}

// agyTimingFromContent extracts Created At / Completed At timestamps from
// Antigravity's tool result header before agyOutput strips them for display.
func agyTimingFromContent(s string) (startMs, endMs int64) {
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(l, "Created At:") {
			if ms := parseTimestampMs(strings.TrimPrefix(l, "Created At:")); ms > 0 {
				startMs = ms
			}
		} else if strings.HasPrefix(l, "Completed At:") {
			if ms := parseTimestampMs(strings.TrimPrefix(l, "Completed At:")); ms > 0 {
				endMs = ms
			}
		} else if startMs > 0 && endMs > 0 {
			break
		}
	}
	return startMs, endMs
}

// agyOutput drops agy's timing preamble from a tool result.
func agyOutput(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := lines[:0]
	for _, l := range lines {
		if strings.HasPrefix(l, "Created At:") || strings.HasPrefix(l, "Completed At:") {
			continue
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// acpLine parses one incremental event line persisted by `calico _bridge <kind>`.
func (t *transcript) acpLine(line []byte) bool {
	var e acpLogEntry
	if json.Unmarshal(line, &e) != nil {
		return false
	}
	switch e.Type {
	case "user":
		if e.Text == "" {
			return false
		}
		if e.ID != "" && len(t.msgs) > 0 && t.lastID == "u:"+e.ID && (t.msgs[len(t.msgs)-1].Kind == "user" || t.msgs[len(t.msgs)-1].Kind == "retry") {
			prev := t.msgs[len(t.msgs)-1]
			prev.Text += e.Text
			if isSystemRetryPrompt(prev.Text) {
				if prev.Kind == "user" && t.userCount > 0 {
					t.userCount--
				}
				prev.Kind = "retry"
				prev.Text = strings.TrimSpace(prev.Text)
			} else if prev.Kind == "retry" { // mine after all: a turn of its own starts at its line, as add starts one
				prev.Kind = "user"
				prev.TurnID = fmt.Sprintf("turn-%d", prev.at)
				t.turnID = prev.TurnID
				t.userCount++
			}
			return true
		}
		if strings.TrimSpace(e.Text) == "" {
			return false
		}
		t.finishRunningThoughts(e.TS)
		t.add(&Message{Kind: "user", Text: e.Text, StartedAt: e.TS})
		if e.ID != "" {
			t.lastID = "u:" + e.ID
		} else {
			t.lastID = ""
		}
		return true
	case "thought_chunk", "thought":
		t.noteRawAssistant(e.TS)
		if e.Text == "" {
			return false
		}
		thKey := "th:" + e.ID
		if len(t.msgs) > 0 && t.lastID == thKey && t.msgs[len(t.msgs)-1].Kind == "thought" {
			prev := t.msgs[len(t.msgs)-1]
			if !prev.Truncated {
				prev.Text, prev.Truncated = clipThoughtRaw(prev.Text+e.Text, maxThought)
				prev.Summary = thoughtSummary(prev.Text)
			}
			if e.TS > 0 && prev.StartedAt > 0 && e.TS >= prev.StartedAt {
				prev.DurationMs = e.TS - prev.StartedAt
			}
			if e.Type == "thought" {
				prev.Status = "done"
			}
			return true
		}
		if strings.TrimSpace(e.Text) == "" {
			return false
		}
		status := "running"
		if e.Type == "thought" {
			status = "done"
		}
		sid := fmt.Sprintf("thought:%d", t.lineAt)
		if e.ID != "" {
			sid = fmt.Sprintf("thought:%s:%d", e.ID, t.lineAt)
		}
		body, truncated := clipThoughtRaw(strings.TrimLeft(e.Text, "\r\n"), maxThought)
		t.add(&Message{
			Kind:      "thought",
			Text:      body,
			Summary:   thoughtSummary(body),
			StepID:    sid,
			Status:    status,
			StartedAt: e.TS,
			Truncated: truncated,
		})
		t.lastID = thKey
		return true
	case "assistant_chunk", "assistant":
		t.noteRawAssistant(e.TS)
		if e.Text == "" {
			return false
		}
		t.finishRunningThoughts(e.TS)
		if e.ID != "" && len(t.msgs) > 0 && t.lastID == e.ID && t.msgs[len(t.msgs)-1].Kind == "assistant" {
			t.msgs[len(t.msgs)-1].Text += e.Text
			return true
		}
		t.add(&Message{Kind: "assistant", Text: e.Text, StartedAt: e.TS})
		t.lastID = e.ID
		return true
	case "tool":
		t.noteRawAssistant(e.TS)
		t.finishRunningThoughts(e.TS)
		t.markTurnAssistantsInterim()
		stLow := strings.ToLower(strings.TrimSpace(e.Status))
		starts := !e.Error && (stLow == "in_progress" || stLow == "pending" || stLow == "running")
		var m *Message
		if e.ID != "" {
			m = t.tools[e.ID]
		}
		title := strings.TrimSpace(e.Title)
		// Some ACP providers reuse a fixed tool_call_id. In a later turn it is
		// another call if the last one ended, or if this begins one (with a title);
		// else it is the late word of a call whose end was not told.
		if m != nil && m.TurnID != t.curTurnID() {
			ended := m.Status != "running" && !m.endAssumed
			if ended && (title != "" || starts) || title != "" && (starts || stLow == "") {
				m = nil
			}
		}
		known := m != nil
		if m == nil {
			m = &Message{
				Kind:      "tool",
				Status:    "running",
				StartedAt: e.TS,
			}
			if e.ID != "" {
				m.StepID = fmt.Sprintf("tool:%s:%d", e.ID, t.lineAt) // the id alone may come again
				t.tools[e.ID] = m
			}
			t.add(m)
			t.lastID = ""
		} else if starts && m.Status != "running" {
			// Reused within the turn (in_progress -> completed -> in_progress):
			// drop what the last call left, so a later update without a status
			// cannot turn it "done" by a stale Output. One only taken as ended
			// goes on with what it has.
			if !m.endAssumed || title != "" {
				m.Output, m.Diff, m.DiffStat, m.Detail = "", "", nil, ""
				m.StartedAt, m.DurationMs = e.TS, 0
			}
			m.Error, m.Status = false, "running"
			if m.TurnID == t.curTurnID() {
				t.turnEndClean = false
			}
		}
		m.outAt, m.endAssumed = t.lineAt, false
		if title != "" && (m.Name == "" || title != doubaoPlaceholderTool) {
			m.Name = title
		}
		if m.Name == "" {
			m.Name = orStr(strings.TrimSpace(e.Kind), "Tool")
		}
		if cat := orStr(acpKindCategory(e.Kind), toolCategory(m.Name, m.Subagent)); cat != "" {
			m.Category = cat
		} else if m.Category == "other" { // add's fallback, from before the call had its name
			m.Category = toolFallbackCategory(m.Name)
		}
		if m.StartedAt == 0 {
			m.StartedAt = e.TS
		}
		old := m.PlanSteps
		if isPlanToolName(m.Name) && m.readPlan(unwrapArgValue(e.Input)) {
			if len(old) > 0 {
				m.stampPlan(old, e.TS)
			} else {
				t.notePlan(m)
			}
		} else if strings.TrimSpace(e.Input) != "" || len(e.Locations) > 0 {
			sum, det := acpToolSummary(m.Name, m.Category, e.Input, e.Locations)
			if sum != "" {
				m.Input = sum
				m.Summary = sum
			} else if isCodeModeBoilerplate(e.Input) && m.Summary == "" {
				m.Input = ""
				m.Summary = ""
			}
			if det != "" && m.Detail == "" {
				m.Detail = det
			}
		} else if m.Summary == "" {
			if sem := semanticACPTitleTarget(m.Name, m.Category); sem != "" {
				m.Summary = clip(sem, maxInput)
				if m.Input == "" {
					m.Input = m.Summary
				}
			}
		} else if isCodeModeBoilerplate(m.Summary) {
			if sem := semanticACPTitleTarget(m.Name, m.Category); sem != "" {
				m.Input = clip(sem, maxInput)
				m.Summary = m.Input
			}
		}
		if out := strings.TrimSpace(e.Output); out != "" {
			m.Output = clip(out, maxOutput)
		}
		if d := strings.TrimSpace(e.Diff); d != "" {
			m.Diff = clip(d, maxDiff)
			m.DiffStat = diffStatFromUnified(m.Diff)
		}
		if e.Error || stLow == "failed" || stLow == "error" {
			if !known || m.TurnID != t.turnID { // its call may begin in an earlier chunk
				t.planFailed(e.ID)
			}
			m.Error = true
			m.Status = "error"
		} else if stLow == "completed" || stLow == "done" {
			m.Error = false
			m.Status = "done"
		} else if !starts && m.Output != "" {
			m.Status = "done"
		}
		if len(m.PlanSteps) > 0 && (m.Error || m.Status == "done") {
			t.planTaken(m, m.Error)
		}
		if e.TS > 0 && e.TS >= m.StartedAt {
			m.DurationMs = e.TS - m.StartedAt
		}
		return true
	case "turn_end", "result":
		wasClean, settled := t.turnEndClean, false
		t.sawExplicitTurnEnd = true
		stLow := strings.ToLower(strings.TrimSpace(e.Status))
		cleanEnd := !e.Error && stLow != "error" && stLow != "failed" && stLow != "refusal" && stLow != "cancelled" && stLow != "canceled"
		if cleanEnd {
			settled = t.finishRunningToolsInCurrentTurn()
		}
		if cleanEnd && !t.currentTurnTailIsError() {
			t.turnEndUserCount = t.userCount
			t.turnEndClean = true
		} else {
			t.turnEndClean = false
		}
		return settled || wasClean != t.turnEndClean && len(t.msgs) > 0 && t.msgs[len(t.msgs)-1].Kind == "assistant"
	case "error":
		t.turnEndClean = false
		if strings.TrimSpace(e.Text) == "" {
			return false
		}
		t.finishRunningThoughts(e.TS)
		t.add(&Message{Kind: "assistant", Text: "⚠ " + strings.TrimSpace(e.Text), StartedAt: e.TS})
		t.lastID = ""
		return true
	}
	return false
}

// cursorTranscriptLine parses Cursor's native JSONL transcripts under
// ~/.cursor/projects/<slug>/agent-transcripts/<id>/<id>.jsonl.
func (t *transcript) cursorTranscriptLine(line []byte) bool {
	var e struct {
		Role    string `json:"role"`
		Type    string `json:"type"`
		Status  string `json:"status"`
		Error   string `json:"error"`
		Message struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &e) != nil {
		return false
	}
	if e.Type == "turn_ended" {
		if strings.EqualFold(e.Status, "error") {
			t.turnEndClean = false
			if strings.TrimSpace(e.Error) != "" {
				t.finishRunningThoughts(0)
				t.add(&Message{Kind: "assistant", Text: "⚠ " + strings.TrimSpace(e.Error), Error: true})
				return true
			}
			return false
		}
		t.turnEndUserCount = t.userCount
		t.turnEndClean = true
		return false
	}
	switch e.Role {
	case "user":
		txt := cleanCursorUserText(cursorBlobContentText(e.Message.Content))
		if txt == "" || noise(txt) {
			return false
		}
		t.finishRunningThoughts(0)
		t.add(&Message{Kind: "user", Text: txt})
		t.lastID = ""
		return true
	case "assistant":
		t.noteRawAssistant(0)
		var s string
		if json.Unmarshal(e.Message.Content, &s) == nil {
			if strings.TrimSpace(s) == "" {
				return false
			}
			t.finishRunningThoughts(0)
			t.add(&Message{Kind: "assistant", Text: s})
			return true
		}
		var blocks []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		}
		if json.Unmarshal(e.Message.Content, &blocks) != nil {
			return false
		}
		changed := false
		for i, b := range blocks {
			switch b.Type {
			case "text":
				if strings.TrimSpace(b.Text) == "" {
					continue
				}
				t.finishRunningThoughts(0)
				t.add(&Message{Kind: "assistant", Text: b.Text})
				changed = true
			case "tool_use":
				t.finishRunningThoughts(0)
				t.markTurnAssistantsInterim()
				m := buildToolMessage(b.Name, b.Input)
				m.StepID = fmt.Sprintf("tool:%d:%d", t.lineAt, i)
				// Cursor's agent-transcripts JSONL records tool invocations
				// without separate tool_result entries, so mark them done.
				m.Status = "done"
				t.add(m)
				changed = true
			}
		}
		return changed
	}
	return false
}

package calico

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A side chat asks about a session beside it: a fork of the whole conversation
// so far, the finished steps of a turn under way included, whose first message
// says that history is reference only. It is kept with its source (ForkOrigin.Side,
// the question it opened with), out of every list; the page shows it in the
// source's side panel, from its first question on. It never takes over the source's permission mode: Claude
// Code asks before each change, Codex has its reviewer answer what it asks (sideChatArgs).

const (
	sideChatOpen  = "[Calico side chat]" // no tag: the parsers drop a message that opens with one (noise)
	sideChatClose = "[/Calico side chat]"
	sideChatRules = sideChatOpen + `
以上是主会话的历史，只作参考。主会话仍在独立运行，可能同时在改同一批文件。
- 只回答下面的问题，不要继续主会话里的任务、计划或没做完的操作。
- 可以读文件和搜索；除非我在这里明确要求，不要修改文件、git 状态或配置。
- 不要使用或联系主会话的子 Agent。
- 用提问所用的语言回答。
` + sideChatClose + "\n\n"
)

const sideCodexPermission = "auto-review"

// sideChatArgs are the permission flags a side chat always starts with, however it is reopened.
func sideChatArgs(kind string) []string {
	mode := "default"
	if kind == "codex" {
		mode = sideCodexPermission
	}
	args, _ := launchPermissionArgs(kind, mode)
	return args
}

// leavesAskingRe: an answer to one request, or to a plan, that also takes
// Claude Code to a permission mode which asks less, by its label. A side
// chat's requests, told by its hook or read off its screen, are shown without
// them. It names the modes: the choices of a question are the model's words.
var leavesAskingRe = regexp.MustCompile(`(?i)^Yes, (?:.*\band )?(?:(?:switch to |use )?(?:auto mode|auto \(no |accept edits|bypass permissions|don['’]t ask \(auto-deny)|auto-accept edits)`)

// startSideChat is the page's side command {text}: a side chat on the personal
// session here in t's pane (forkSource), opened with text. It answers as the
// launch does, once the chat runs and has its question; one that does not open
// waits in history with it as its draft.
func (s *Server) startSideChat(w http.ResponseWriter, r *http.Request, t commandTarget, input json.RawMessage) {
	var in struct{ Text string }
	if json.Unmarshal(input, &in) != nil || strings.TrimSpace(in.Text) == "" {
		badCommand(w, "a side chat opens with a question")
		return
	}
	src, err := s.forkSource(r.Context(), cmp.Or(t.ID, t.PaneID))
	if err != nil {
		unavailableCommand(w)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute)
	defer cancel()
	id, err := s.forkNow(ctx, src)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	o := &ForkOrigin{Kind: src.kind, Session: src.session, Cwd: src.cwd, Title: src.title, At: time.Now(), Side: sideChatTitle(in.Text)}
	for end := time.Now().Add(2 * time.Second); o.Start == 0 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		path, format := s.findTranscript(src.kind, "id", id, "", src.cwd)
		o.Start, _ = newTranscript(path, format).size()
	}
	s.recordForkOrigin(src.kind, id, "", o)
	e := &Ended{Kind: src.kind, Cwd: src.cwd, Title: sideChatTitle(in.Text), Reason: "fork", CalicoBorn: true, Session: id, Draft: in.Text, Ended: time.Now()}
	if t.ID != "" {
		e.LaunchBackend = src.kind
	}
	if src.run != nil {
		e.Model, e.Effort = src.run[0], src.run[1]
	}
	s.remember(e)
	log.Printf("side chat on %s %s: %s", src.kind, src.session, id)
	body, _ := json.Marshal(map[string]any{"kind": src.kind, "cwd": src.cwd, "args": resumeArgs(src.kind, id),
		"model": e.Model, "effort": e.Effort, "prompt": strings.TrimSpace(in.Text)})
	r = r.Clone(ctx)
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	s.launchAgent(w, r)
}

// sideChatTitle is a question's first line that is no quote, else its first.
func sideChatTitle(text string) string {
	first := ""
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		quote := strings.HasPrefix(line, ">")
		if line = strings.TrimSpace(strings.TrimLeft(line, "> ")); line == "" {
			continue
		}
		if !quote {
			return clip(line, 200)
		}
		if first == "" {
			first = clip(line, 200)
		}
	}
	return first
}

// sideChatText is text as a message to session: a side chat's first question,
// whenever and however it goes in, comes with the rules.
func (s *Server) sideChatText(kind, session, text string) string {
	o := s.sideChatOrigin(kind, session, "")
	if o == nil {
		return text
	}
	path, format := s.findTranscript(kind, "id", session, "", o.Cwd)
	tr := newTranscript(path, format)
	if tr.openTail(); tr.userCount > 0 || tr.began > 0 {
		return text
	}
	return sideChatRules + text
}

// paneSession is the session pane's binding names, "" for none.
func (s *Server) paneSession(pane string) (kind, native string) {
	if p := s.personalByID(pane); p != nil {
		return p.Kind, p.Session
	}
	b := &s.bindings
	b.mu.Lock()
	defer b.mu.Unlock()
	if e := b.m[pane]; e != nil {
		return e.kind, e.native
	}
	return "", ""
}

func sideAsideMsg(why error) string {
	return strings.ReplaceAll(why.Error(), "分叉出的会话", "侧边对话") + "。它已经留在侧边对话里，可以再打开"
}

// sideChatOrigin is where session, on machine, is a side chat, nil for any other.
func (s *Server) sideChatOrigin(kind, session, machine string) *ForkOrigin {
	if machine == "" {
		if o := s.forkOriginOf(kind, session); o != nil && o.Side != "" {
			return o
		}
	}
	return nil
}

// sideChatStart is where a side chat's own part starts in its log: what it was
// forked with is for its agent, never shown. ok is false for any other
// session's log.
func sideChatStart(path, format string) (start int64, ok bool) {
	id := ""
	switch format {
	case "claude":
		id = claudeSessionID(path)
	case "codex":
		id = codexSessionID(path)
	}
	forkOrigins.Lock()
	defer forkOrigins.Unlock()
	if o := forkOrigins.bySession[sessionExcludeKey(format, id)]; o != nil && o.Side != "" {
		return o.Start, true
	}
	return 0, false
}

// forkNow forks src as it stands, a turn under way cut after its last finished
// step, and returns the fork's session.
func (s *Server) forkNow(ctx context.Context, src *forkSrc) (string, error) {
	if src.kind == "codex" {
		// No turn named: Codex keeps what the running one has written and marks it interrupted, in the fork alone.
		// A thread the daemon has loaded takes no settings from the resume that follows, so they go here too.
		return s.forkCodex(ctx, map[string]any{"threadId": src.session, "cwd": src.cwd, "excludeTurns": true,
			"sandbox": "workspace-write", "approvalPolicy": "on-request", "approvalsReviewer": "auto_review"})
	}
	chain, err := claudeForkTip(src.path)
	if err != nil {
		return "", err
	}
	id := newUUIDv4()
	if _, err := writeClaudeFork(src.path, chain, src.session, id); err != nil {
		if errors.Is(err, errForkTools) {
			return "", err
		}
		return "", fmt.Errorf("写分叉记录失败：%w", err)
	}
	return id, nil
}

// claudeForkTip is a Claude Code log's branch as it stands: up to its last
// entry, less what the turn under way still waits for (a tool call with no
// result yet, and all that hangs off it) or has only thought so far.
func claudeForkTip(path string) ([]claudeForkEntry, error) {
	type node struct {
		id    string
		calls []string
		idle  bool // an answer of thinking alone
	}
	entries, results := map[string]claudeForkEntry{}, map[string]bool{}
	var log []node
	turn := 0 // where in log the last turn starts
	if _, err := forkEachLine(path, "claude", func(off int64, line []byte, added []*Message, _ *transcript) bool {
		var e struct {
			Type      string  `json:"type"`
			UUID      string  `json:"uuid"`
			Parent    *string `json:"parentUuid"`
			Logical   string  `json:"logicalParentUuid"`
			Source    string  `json:"sourceToolAssistantUUID"`
			Sidechain bool    `json:"isSidechain"`
			Message   struct {
				ID      string          `json:"id"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil || e.Sidechain || e.UUID == "" {
			return true
		}
		if slices.ContainsFunc(added, func(m *Message) bool { return m.Kind == "user" }) {
			turn = len(log)
		}
		entries[e.UUID] = claudeForkEntry{off: off, n: len(line), typ: e.Type, parent: deref(e.Parent), logical: e.Logical, msg: e.Message.ID, src: e.Source}
		var blocks []struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			ToolUseID string `json:"tool_use_id"`
		}
		json.Unmarshal(e.Message.Content, &blocks)
		n := node{id: e.UUID, idle: e.Type == "assistant"}
		for _, b := range blocks {
			switch b.Type {
			case "tool_use":
				n.calls, n.idle = append(n.calls, b.ID), false
			case "tool_result":
				results[b.ToolUseID] = true
			case "text":
				n.idle = false
			}
		}
		log = append(log, n)
		return true
	}); err != nil {
		return nil, err
	}
	leaf, waits := "", map[string]bool{}
	for i, n := range log {
		e := entries[n.id]
		if waits[firstNonEmpty(e.parent, e.logical)] || i >= turn && slices.ContainsFunc(n.calls, func(c string) bool { return !results[c] }) {
			waits[n.id] = true
		} else if !n.idle {
			leaf = n.id
		}
	}
	if leaf == "" {
		return nil, errors.New("这个会话还没有内容，先发一条消息")
	}
	maps.DeleteFunc(entries, func(id string, _ claudeForkEntry) bool { return waits[id] })
	return claudeForkChain(entries, leaf)
}

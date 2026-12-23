package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// A side chat asks about a session beside it: a fork of the whole conversation
// so far, the finished steps of a turn under way included, whose first message
// says that history is reference only. It is kept with its source (ForkOrigin.Side,
// the question it opened with), out of every list; the page shows it in the
// source's side panel. It never takes over the source's permission mode: Claude
// Code asks before each change, Codex starts read-only (sideChatArgs).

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

// sideChatArgs are the permission flags a side chat always starts with, however it is reopened.
func sideChatArgs(kind string) []string {
	if kind == "codex" {
		return []string{"--sandbox", "read-only", "--ask-for-approval", "on-request"}
	}
	return []string{"--permission-mode", "default"}
}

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
	src, err := s.forkSource(r.Context(), t.PaneID)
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
	s.recordForkOrigin(src.kind, id, "", &ForkOrigin{Kind: src.kind, Session: src.session, Cwd: src.cwd, Title: src.title, At: time.Now(), Side: sideChatTitle(in.Text)})
	e := &Ended{Kind: src.kind, Cwd: src.cwd, Title: sideChatTitle(in.Text), Reason: "fork", CalicoBorn: true, Session: id, Draft: in.Text, Ended: time.Now()}
	if src.run != nil {
		e.Model, e.Effort = src.run[0], src.run[1]
	}
	s.remember(e)
	log.Printf("side chat on %s %s: %s", src.kind, src.session, id)
	body, _ := json.Marshal(map[string]any{"kind": src.kind, "cwd": src.cwd, "args": resumeArgs(src.kind, id),
		"model": e.Model, "effort": e.Effort, "prompt": sideChatRules + strings.TrimSpace(in.Text)})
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

// sideChatOrigin is where session, on machine, is a side chat, nil for any other.
func (s *Server) sideChatOrigin(kind, session, machine string) *ForkOrigin {
	if machine == "" {
		if o := s.forkOriginOf(kind, session); o != nil && o.Side != "" {
			return o
		}
	}
	return nil
}

var sideChatStarts sync.Map // a side chat's log → where its own part starts, once written

// sideChatStart is where a side chat's own part starts in its log, at its first
// question: what it was forked with is for its agent, never shown. -1 until
// that is written; ok is false for any other session's log.
func sideChatStart(path, format string) (start int64, ok bool) {
	id := ""
	switch format {
	case "claude":
		id = claudeSessionID(path)
	case "codex":
		id = codexSessionID(path)
	}
	forkOrigins.Lock()
	o := forkOrigins.bySession[sessionExcludeKey(format, id)]
	forkOrigins.Unlock()
	if o == nil || o.Side == "" {
		return 0, false
	}
	if v, ok := sideChatStarts.Load(path); ok {
		return v.(int64), true
	}
	f, _, err := openLog(path)
	if err != nil {
		return -1, true
	}
	defer f.Close()
	// The first message that opens as one: not a word of it in what was handed over, which Claude Code's log marks.
	opens := []byte(sideChatOpen + `\n`)
	if format == "codex" {
		opens = slices.Concat([]byte(`"`), opens)
	}
	for r := bufio.NewReaderSize(f, 1<<20); ; {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return -1, true
		}
		if bytes.Contains(line, opens) && !bytes.Contains(line, []byte(`"forkedFrom":`)) {
			break
		}
		start += int64(len(line))
	}
	if format == "codex" { // offsets count the history it continues
		if b, err := codexHistoryBase(path); err == nil {
			start += b.size()
		}
	}
	sideChatStarts.Store(path, start)
	return start, true
}

// forkNow forks src as it stands, a turn under way cut after its last finished
// step, and returns the fork's session.
func (s *Server) forkNow(ctx context.Context, src *forkSrc) (string, error) {
	if src.kind == "codex" {
		// No turn named: Codex keeps what the running one has written and marks it interrupted, in the fork alone.
		// A thread the daemon has loaded takes no settings from the resume that follows, so they go here too.
		return s.forkCodex(ctx, map[string]any{"threadId": src.session, "cwd": src.cwd, "excludeTurns": true, "sandbox": "read-only", "approvalPolicy": "on-request"})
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

package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A session goes by the name its agent keeps, so the agent's own lists show
// the same one and Calico keeps none beside it: Codex has it with the thread,
// Claude Code as the last custom-title line of the session's log, what the
// Agent SDK's renameSession appends too. A fork is named as it is made
// (forkSession); the page renames a personal session of this Hub's here,
// running (renamePane, renamePersonal) or ended (renameHistory).

const maxTitleRunes = 60

// askCodex makes one request about a thread, loaded anywhere or not: of the
// shared daemon when it connects, else of a short-lived stdio app-server.
func (s *Server) askCodex(ctx context.Context, method string, params, out any) error {
	if sock := s.codexDaemonSock(); sock != "" {
		if c, _ := dialCodex(ctx, sock); c != nil {
			defer c.close()
			return c.call(method, params, out)
		}
	}
	raw, err := codexAppServerCall(ctx, findBin("codex", s.home), true, method, params)
	if err != nil || out == nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (s *Server) nameCodexThread(ctx context.Context, id, name string) error {
	return s.askCodex(ctx, "thread/name/set", map[string]any{"threadId": id, "name": name}, nil)
}

// claudeTitleLine names Claude Code session title, as a line of its log.
func claudeTitleLine(session, title string) []byte {
	return append(jsonNoEscape(struct {
		Type    string `json:"type"`
		Title   string `json:"customTitle"`
		Session string `json:"sessionId"`
	}{"custom-title", title, session}), '\n')
}

// forkTitleRe is a name forkTitle gave: what it was made from.
var forkTitleRe = regexp.MustCompile(`^(.*)（分叉(?: \d+)?）$`)

// forkTitle names a fork of a session that goes by from: "from（分叉）", then
// "from（分叉 2）" and on past the names taken. A fork's own forks are numbered
// along with it.
func forkTitle(from string, taken map[string]bool) string {
	if m := forkTitleRe.FindStringSubmatch(from); m != nil {
		from = m[1]
	}
	from = cmp.Or(from, "会话")
	for n := 1; ; n++ {
		mark := "（分叉）"
		if n > 1 {
			mark = fmt.Sprintf("（分叉 %d）", n)
		}
		if t := clipWorkerSummaryRunes(from, maxTitleRunes-1-utf8.RuneCountInString(mark)) + mark; !taken[t] {
			return t
		}
	}
}

// readTitle is the name a rename asks for, or "" once it answered why not. One
// that cleanTitle would drop or cut is refused: the page would show the
// session untitled, or by another name than the one typed.
func readTitle(w http.ResponseWriter, input json.RawMessage) string {
	var in struct{ Title string }
	if json.Unmarshal(input, &in) != nil {
		badCommand(w, "bad rename request")
		return ""
	}
	title, why := strings.Join(strings.Fields(in.Title), " "), ""
	switch shown := cleanTitle(title); {
	case title == "":
		why = "名字不能为空"
	case utf8.RuneCountInString(title) > maxTitleRunes:
		why = fmt.Sprintf("名字最多 %d 个字", maxTitleRunes)
	case strings.ContainsFunc(title, unicode.IsControl):
		why = "名字里有不能用的字符"
	case shown == "":
		why = "「" + title + "」会被当成没有名字，请换一个"
	case shown != title:
		why = "名字要以文字或数字开头"
	}
	if why != "" {
		badCommand(w, why)
		return ""
	}
	return title
}

// renamePane renames the session kind's agent runs in pane.
func (s *Server) renamePane(w http.ResponseWriter, r *http.Request, pane, kind, session string, input json.RawMessage) {
	title := readTitle(w, input)
	if title == "" {
		return
	}
	var err error
	if kind == "codex" {
		err = s.nameCodexThread(r.Context(), session, title)
	} else {
		done, ok := s.holdSend(w, pane)
		if !ok {
			return
		}
		err = s.renameClaude(r.Context(), pane, title)
		done()
	}
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	retitlePane(pane, title)
	s.wakeState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// renameWait is how long a running Claude Code gets to show its new name.
var renameWait = 5 * time.Second

// renameClaude has the Claude Code in pane, which reads its log only as it
// starts, rename its session by its own /rename: that runs at once, beside a
// turn under way. It is typed into an empty input box seen on screen only: it
// would answer a dialog, change a setting on a panel, join a draft, a shell
// mode's command too. A request its hook told of (agentAskOf) is about to show
// as a dialog.
func (s *Server) renameClaude(ctx context.Context, pane, title string) error {
	if s.agentAskOf(pane) != nil {
		return errors.New("这个会话在等你确认，处理后再改名")
	}
	switch typed, seen, err := s.inputBox(ctx, pane); {
	case err != nil || !seen:
		return errors.New("终端没有停在输入框上（开着对话框、面板或 shell 模式，或读不到屏幕），处理后再改名")
	case typed != "":
		return errors.New("终端输入框里还有没发送的文字：「" + clip(typed, 200) + "」，发送或清空后再改名")
	}
	if err := (terminalDriver{s, pane}).Send(ctx, "/rename "+title); err != nil {
		return err
	}
	for end := time.Now().Add(renameWait); ; time.Sleep(100 * time.Millisecond) {
		if a, err := s.agentIn(ctx, pane); err == nil && cleanTitle(a.TerminalTitle) == title {
			return nil
		}
		if time.Now().After(end) {
			return errors.New("新名字已经发给终端，但没能确认它生效，请到终端核对")
		}
	}
}

// renamePersonal renames p's thread. Its first message no longer titles it.
func (s *Server) renamePersonal(w http.ResponseWriter, r *http.Request, p personalRun, input json.RawMessage) {
	title := readTitle(w, input)
	if title == "" {
		return
	}
	err := s.nameCodexThread(r.Context(), p.Session, title)
	if err == nil {
		err = s.updatePersonal(p, func(v *personalRun) { v.Label, v.TitleOnSend = title, false })
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.wakeState()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// renameHistory renames an ended session, which nothing may be running: a
// Claude Code would go on under the old name and write it again as it exits.
func (s *Server) renameHistory(w http.ResponseWriter, r *http.Request, t commandTarget, input json.RawMessage) {
	h := s.restingEnded(w, t, func(a *sessionActions) bool { return a.Rename })
	if h == nil {
		return
	}
	title := readTitle(w, input)
	if title == "" {
		return
	}
	var err error
	if h.Kind == "codex" {
		err = s.nameCodexThread(r.Context(), h.Session, title)
	} else {
		for _, reg := range s.claudeRegs() {
			if reg.SessionID == h.Session {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "这个会话正在别处运行，请在那边用 /rename 改名"})
				return
			}
		}
		path, format, e := s.historyTranscript(h.Kind, h.Session, h.Cwd)
		if e != nil {
			writeHistoryErr(w, e)
			return
		}
		if src := (&forkSrc{kind: h.Kind, path: path}); format != h.Kind || !s.nativeLog(src) || src.session != h.Session {
			rejectCommand(w)
			return
		}
		err = appendClaudeTitle(path, h.Session, title)
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.retitleEnded(h.key(), title)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// appendClaudeTitle adds title to the log at path in one write, on a line of
// its own though the last one was cut off.
func appendClaudeTitle(path, session, title string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	line, last := claudeTitleLine(session, title), []byte{'\n'}
	if fi.Size() > 0 {
		if _, err := f.ReadAt(last, fi.Size()-1); err != nil {
			return err
		}
	}
	if last[0] != '\n' {
		line = append([]byte{'\n'}, line...)
	}
	_, err = f.Write(line)
	return err
}

// retitlePane shows a local pane's new title until its next read (titlesFor).
func retitlePane(pane, title string) {
	titles.Lock()
	defer titles.Unlock()
	c := titles.by[""]
	if c == nil {
		return
	}
	if ps, ok := c.m[pane]; ok {
		ps.Title = title
		c.m = maps.Clone(c.m) // readers hold the old one
		c.m[pane] = ps
	}
}

// retitleEnded titles session k's history entry. The label a past launch gave
// it would show over the title, and its first message no longer titles it.
func (s *Server) retitleEnded(k sessionKey, title string) {
	history.Lock()
	defer history.Unlock()
	s.loadHistory()
	list := slices.Clone(history.list)
	for i, e := range list {
		if e.key() == k {
			c := *e
			c.Title, c.Label, c.TitleOnSend = title, "", false
			list[i] = &c
		}
	}
	history.list = list
	s.saveHistory()
}

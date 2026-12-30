package calico

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"unicode/utf8"
)

// A session goes by the name its agent keeps, so the agent's own lists show
// the same one and Calico keeps none beside it: Codex has it with the thread,
// Claude Code as the last custom-title line of the session's log, what the
// Agent SDK's renameSession appends too. A fork is named as it is made
// (forkSession).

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

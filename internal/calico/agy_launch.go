package calico

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
)

// Separate prompt arguments from session flags. With only a flattened
// cmdline, no words after a prompt flag can identify the conversation.
func agyLaunchID(p PaneProcess) string {
	args := processArgv(p)
	start := 0
	for i := 0; i < len(args); i++ {
		name, _, inline := strings.Cut(args[i], "=")
		switch name {
		case "--":
			return agyConversationArg(args[start:i])
		case "-i", "--prompt-interactive", "-p", "--print", "--prompt":
			if id := agyConversationArg(args[start:i]); id != "" || len(p.Argv) == 0 {
				return id
			}
			if !inline && i+1 < len(args) {
				i++
			}
			start = i + 1
		}
	}
	return agyConversationArg(args[start:])
}

// AGY draws its composer between two rules followed by one status line.
// A menu (trust, file completion, etc.) changes that layout. A populated
// box can wrap or show a compact paste marker instead of the original text.
func agyInputBox(screen, pasted string) (empty, ok bool) {
	lines := trimBlank(strings.Split(screen, "\n"))
	n := len(lines)
	if n < 4 || !isRuleLine(lines[n-2]) || isHintLine(lines[n-1]) {
		return false, false
	}
	for i := n - 4; i >= 0; i-- {
		if !isRuleLine(lines[i]) {
			continue
		}
		first := strings.TrimSpace(lines[i+1])
		if i == n-4 && (first == ">" || strings.HasPrefix(first, "> Auto mode:") && strings.HasSuffix(first, "(shift+tab to cycle)")) {
			return true, strings.HasPrefix(strings.TrimSpace(lines[n-1]), "? for shortcuts")
		}
		if strings.HasPrefix(first, "> ") {
			// A numbered task looks like a menu with the first option
			// selected. Exempt only our own text, allowing for wrapping.
			if screenAsks(screen) {
				body := strings.TrimPrefix(strings.Join(lines[i+1:n-2], "\n"), "> ")
				if strings.Join(strings.Fields(body), "") != strings.Join(strings.Fields(pasted), "") {
					return false, false
				}
			}
			return false, true
		}
	}
	return false, false
}

// Require the native interactive process itself in the foreground, never
// the shell or a wrapper. A resumed session must still be the one requested.
func (s *Server) agyInputPID(ctx context.Context, pane, native string) int {
	// Use herdr's own status. fixStatus can mark a pasted numbered list
	// blocked; agyInputBox checks the actual screen against our paste.
	var info struct {
		Agent agentDetail `json:"agent"`
	}
	raw, err := s.herdr.local.conn.call(ctx, "agent.get", map[string]any{"target": pane})
	if err != nil || json.Unmarshal(raw, &info) != nil {
		return 0
	}
	a := info.Agent
	if deref(a.Agent) != "agy" || a.Status == "working" || a.Status == "blocked" {
		return 0
	}
	if native != "" && a.Session != nil && sessionID(a.Session.Kind, a.Session.Value) != native {
		return 0
	}
	pi, err := s.herdr.ProcessInfo(ctx, pane)
	if err != nil || pi.ForegroundGroupID <= 0 || pi.ForegroundGroupID == pi.ShellPID {
		return 0
	}
	for _, p := range pi.ForegroundProcesses {
		if p.PID == pi.ForegroundGroupID && p.Name == "agy" && len(p.Argv) != 0 &&
			paneCommandName(p.Argv[0]) == "agy" && agyLaunchID(p) == native {
			return p.PID
		}
	}
	return 0
}

// agyStartupPrompt can reach the interactive CLI before herdr marks it
// ready. False leaves delivery to agent.prompt. Once pasted, never retry.
func (s *Server) agyStartupPrompt(ctx context.Context, pane, task string, run *agentRun) (bool, error) {
	if !isHubLocalPane(pane) || task == "" || terminalCommand(task) || len(task) > 64<<10 ||
		strings.IndexFunc(task, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }) >= 0 {
		return false, nil
	}
	wait, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	native := run.resumed.session
	run.id.attach(pane)
	var pid int
	for {
		rr, err := s.herdr.Read(wait, pane, "visible", "text", 0)
		if err != nil {
			return false, nil
		}
		if empty, ok := agyInputBox(rr.Text, ""); ok {
			if !empty {
				return true, errors.New("AGY 输入框里已有未发送的文字")
			}
			if _, auth := detectCLIAuthWall(rr.Text); auth || !screenLooksIdle(rr.Text) {
				return false, nil
			}
			// The box may appear before agent.get names the CLI.
			if pid = s.agyInputPID(wait, pane, native); pid != 0 {
				break
			}
		}
		select {
		case <-wait.Done():
			return false, nil
		case <-time.After(60 * time.Millisecond):
		}
	}
	if !s.writesAlone(run.id, pane) {
		return true, errors.New("这个会话已不在这个窗口里运行")
	}
	opSending(ctx)
	if err := s.herdr.pastePrompt(ctx, pane, task); err != nil {
		return true, err
	}
	// A slow redraw can still show the empty box. Wait only for that
	// transition, never through a menu or a change of process or binding.
	check, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	for {
		after, err := s.herdr.Read(check, pane, "visible", "text", 0)
		empty, ok := agyInputBox(after.Text, task)
		if err != nil || !ok || !s.writesAlone(run.id, pane) || s.agyInputPID(check, pane, native) != pid {
			return true, errors.New("消息已粘贴，但未能确认 AGY 仍在等待提交，请检查终端")
		}
		if !empty {
			return true, s.paneKeys(ctx, pane, "enter")
		}
		select {
		case <-check.Done():
			return true, errors.New("未能确认 AGY 收到粘贴的消息，请检查终端")
		case <-time.After(60 * time.Millisecond):
		}
	}
}

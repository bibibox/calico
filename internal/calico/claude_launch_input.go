package calico

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// Keep the whole first message within one pipe write (Linux PIPE_BUF).
// Longer messages still use Herdr's normal prompt delivery.
const claudeStdinLimit = 4096

// Claude attaches pasted image paths as images. On stdin the same paths
// arrive as plain text, so leave attachments and pasted paths to the TUI.
func claudeStdinPrompt(text string) bool {
	if len(text) > claudeStdinLimit || strings.Contains(text, "附件：\n") {
		return false
	}
	for _, word := range strings.Fields(text) {
		if isRasterImagePath(strings.Trim(word, "\"'`<>[]()，。")) {
			return false
		}
	}
	return true
}

// Both an ordinary and a prepared launch must have the same hooks, MCP
// tools, model gateway and permissions before any first input is delivered.
func (s *Server) nativeClaudeLaunch(ctx context.Context, args []string, cwd string, env map[string]string, born, statusLine bool, in *claudeLaunchInput) ([]string, map[string]string, error) {
	var tools []string
	var err error
	if born { // a personal session: no router, worker or takeover
		if tools, err = s.claudeToolArgs(args); err != nil {
			return nil, nil, err
		}
	}
	if in != nil {
		ctx, env = claudeToolsEnv(ctx, env, tools, in.dir)
	}
	args, err = s.claudeSettingsArgs(ctx, args, cwd, (born || statusLine) && !s.node)
	return append(args, tools...), env, err
}

// Claude Code reads an initial message on stdin and continues on the
// controlling terminal. A private FIFO keeps that message off the shell's
// command line, history and the agent's argv. The Hub writes only after the
// expected session is in the foreground. The small script carries the same
// flags as agent.start, which cannot express a redirection.
type claudeLaunchInput struct {
	dir, session   string
	reader, writer *os.File
	until          time.Time
	expire         *time.Timer
}

// The placeholder reader lets the writer open without waiting for the
// shell. While the writer is open the shell can in turn open stdin without
// blocking.
func newClaudeLaunchInput() *claudeLaunchInput {
	dir, err := os.MkdirTemp("", claudeLaunchPrefix)
	if err != nil {
		return nil
	}
	in := &claudeLaunchInput{dir: dir}
	path := filepath.Join(dir, "prompt")
	if !filepath.IsAbs(dir) || strings.ContainsAny(dir, "\r\n") || syscall.Mkfifo(path, 0600) != nil {
		os.Remove(dir)
		return nil
	}
	in.reader, err = os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err == nil {
		in.writer, err = os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
	}
	if err != nil {
		in.close()
		os.Remove(dir)
		return nil
	}
	return in
}

func (in *claudeLaunchInput) unlink() {
	os.Remove(filepath.Join(in.dir, "prompt"))
	os.Remove(filepath.Join(in.dir, "run"))
}

func (in *claudeLaunchInput) close() {
	if in.expire != nil {
		in.expire.Stop()
	} else {
		in.unlink() // failed before Claude opened stdin
	}
	in.reader.Close()
	in.writer.Close()
	// SessionStart still needs the directory to meet the MCP server.
	// It removes it; cover a startup that never reaches the hook too.
	time.AfterFunc(time.Minute, func() { os.RemoveAll(in.dir) })
}

func (in *claudeLaunchInput) start(ctx context.Context, s *Server, pane, name string, args []string) error {
	script, prompt := filepath.Join(in.dir, "run"), shellQuote(filepath.Join(in.dir, "prompt"))
	shell, cmd, stdin := "/bin/sh", "export HERDR_AGENT=claude\n", " < "+prompt
	if runtime.GOOS == "darwin" {
		// Claude never gets to the end of a named FIFO there and hangs with
		// the message read, so cat hands it on through an anonymous pipe. The
		// FIFO is open before Claude shows, as unlink needs. A write can't
		// tell that Claude has exited then: claudeInputWarning does.
		// -p and +o posix: bash as /bin/sh would be, whatever the user exports.
		shell, stdin = "/bin/bash -p", ""
		cmd = "set +o posix\n" + cmd + "exec 3< " + prompt + " || exit\nexec < <(exec /bin/cat <&3) 3<&-\n"
	}
	cmd += "exec claude"
	for _, arg := range args {
		cmd += " " + shellQuote(arg)
	}
	cmd += stdin + "\n"
	if err := os.WriteFile(script, []byte(cmd), 0600); err != nil {
		return err
	}
	// As for a custom command, give this new workspace's shell a moment
	// to initialize. Only the path goes through the PTY; never replay it.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(150 * time.Millisecond):
	}
	// Claude stops reading stdin after about three seconds, even though
	// the descriptor stays open. Start the budget before it can launch.
	in.until = time.Now().Add(2 * time.Second)
	if err := s.herdr.Call(ctx, "pane.send_input", map[string]any{
		"pane_id": pane, "text": shell + " " + shellQuote(script), "keys": []string{"Enter"},
	}, nil); err != nil {
		return err
	}
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); {
		if a, err := s.agentIn(ctx, pane); err == nil && deref(a.Agent) == "claude" {
			// Claude has stdin open. Drop both names before EOF so
			// SessionStart can remove the directory even if the Hub exits.
			in.unlink()
			// If identifying its session takes too long, let it boot
			// with no input. SessionStart can then report the ID.
			in.expire = time.AfterFunc(time.Until(in.until), func() { in.writer.Close() })
			return s.herdr.Call(ctx, "agent.rename", map[string]any{"target": pane, "name": name}, nil)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return errors.New("没能确认新窗口里已启动 Claude Code，消息没有发送")
}

func (in *claudeLaunchInput) ready() bool {
	if !in.expire.Stop() || !time.Now().Before(in.until) {
		in.writer.Close()
		return false
	}
	return true
}

func (in *claudeLaunchInput) send(ctx context.Context, text string) error {
	// From here on the only reader must be Claude. It may have exited.
	in.reader.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	// One nonblocking write. Darwin's kqueue does not support Go
	// deadlines on a FIFO.
	opSending(ctx)
	n, err := syscall.Write(int(in.writer.Fd()), []byte(text))
	if err == nil && n != len(text) {
		err = io.ErrShortWrite
	}
	in.writer.Close() // EOF starts the turn
	opSent(ctx, err)
	return err
}

// The trust and sign-in dialogs can appear only after EOF. Claude already
// holds the input and will submit it once the person agrees. Never paste
// it again or restore a second copy to the composer.
func (s *Server) claudeInputWarning(ctx context.Context, pane string, since time.Time) string {
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		s.seen.mu.Lock()
		submitted := !s.seen.prompted[pane].Before(since)
		s.seen.mu.Unlock()
		if submitted {
			return "" // UserPromptSubmit confirmed this turn
		}
		rr, err := s.herdr.Read(wait, pane, "visible", "text", 0)
		if err == nil {
			if _, alert, _ := classifyStartupLog(rr.Text); alert == "prompt" || alert == "auth" {
				return "Claude Code 正在等你确认或登录，消息已交给它，请勿重复发送"
			}
		}
		select {
		case <-wait.Done():
			return "消息已交给 Claude Code，尚未确认提交，请检查终端，勿重复发送"
		case <-time.After(80 * time.Millisecond):
		}
	}
}

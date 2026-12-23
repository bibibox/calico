package calico

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// An idle Claude Code or Codex draws its input box between two rules:
//
//	──────────
//	❯ what is typed so far        (Codex: "› ")
//	  more lines
//	──────────
//
// Dim text in it is not input: Claude Code's next-line suggestion, or a
// placeholder. A prompt Calico pastes in lands after whatever is typed there,
// and the chat view never shows that box.

// The cursor (reverse video) on the first character of a suggestion: dim, or
// in the grey some themes of Claude Code draw it in.
var cursorOnDimRe = regexp.MustCompile("\x1b\\[7m([^\x1b])\x1b\\[0m\x1b\\[(?:2|90|38;5;(?:8|23[2-9]|24\\d|25[0-5])|38;2;(\\d+);(\\d+);(\\d+))m")

// cursorOnDim redraws such a first character dim, as the rest then counts too.
func cursorOnDim(line string) string {
	m := cursorOnDimRe.FindStringSubmatchIndex(line)
	if m == nil {
		return line
	}
	if m[4] >= 0 && (line[m[4]:m[5]] != line[m[6]:m[7]] || line[m[6]:m[7]] != line[m[8]:m[9]]) {
		return line // another colour: text typed, the cursor moved to its start
	}
	return line[:m[0]] + "\x1b[2m" + line[m[2]:m[3]] + line[m[1]:]
}

// promptBox returns what is typed into the input box on screen and the dim
// text its first line shows. ok is false when no input box is on screen (a
// dialog or menu, a shell).
func promptBox(screen string) (typed, dim string, ok bool) {
	lines := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	start := -1
	for i := 1; i < len(lines); i++ {
		p := stripANSI(lines[i])
		if (strings.HasPrefix(p, "❯\u00a0") || strings.HasPrefix(p, "› ")) && isRuleLine(stripANSI(lines[i-1])) {
			start = i
		}
	}
	if start < 0 {
		return "", "", false
	}
	var typedLines []string
	for i := start; i < len(lines) && !isRuleLine(stripANSI(lines[i])); i++ {
		line := lines[i]
		if i == start {
			j := strings.IndexAny(line, "❯›")
			_, n := utf8.DecodeRuneInString(line[j:])
			line = cursorOnDim(line[j+n:])
		}
		t, d := splitDim(line)
		typedLines = append(typedLines, strings.TrimSpace(t))
		if i == start {
			dim = strings.TrimSpace(d)
		}
	}
	return strings.TrimSpace(strings.Join(typedLines, "\n")), dim, true
}

func isRuleLine(plain string) bool {
	t := strings.TrimSpace(plain)
	return utf8.RuneCountInString(t) >= 10 && strings.Trim(t, "─") == ""
}

// splitDim splits a line's text by whether it is drawn dim (SGR 2).
func splitDim(line string) (normal, dim string) {
	var n, d strings.Builder
	faint, last := false, 0
	add := func(s string) {
		if faint {
			d.WriteString(s)
		} else {
			n.WriteString(s)
		}
	}
	for _, m := range ansiEscapeRe.FindAllStringIndex(line, -1) {
		add(line[last:m[0]])
		last = m[1]
		esc := line[m[0]:m[1]]
		if !strings.HasPrefix(esc, "\x1b[") || !strings.HasSuffix(esc, "m") {
			continue
		}
		ps := strings.Split(esc[2:len(esc)-1], ";")
		for i := 0; i < len(ps); i++ {
			switch ps[i] {
			case "", "0", "22":
				faint = false
			case "2":
				faint = true
			case "38", "48", "58": // a color: 5;n or 2;r;g;b, not dim
				if i+1 < len(ps) && ps[i+1] == "5" {
					i += 2
				} else if i+1 < len(ps) && ps[i+1] == "2" {
					i += 4
				}
			}
		}
	}
	add(line[last:])
	return n.String(), d.String()
}

// paneInput is what is typed into the input box of the Claude Code or Codex
// in pane, which a prompt sent now would be appended to; "" when the box is
// empty or another agent's (they draw their screens their own way).
// It fails when a dialog stands in for the box, whatever herdr says of the
// agent: it can call Codex's rate-limit model switch idle and ready, or still
// working (agent.get and pane.read are not one snapshot), and the prompt's
// Enter would pick the dialog's highlighted choice. An unreadable screen may
// be showing one, so that fails too.
func (s *Server) paneInput(ctx context.Context, pane string) (string, error) {
	var info struct {
		Agent agentDetail `json:"agent"`
	}
	if s.herdr.Call(ctx, "agent.get", map[string]any{"target": pane}, &info) != nil {
		return "", nil
	}
	if k := deref(info.Agent.Agent); k != "claude" && k != "codex" {
		return "", nil
	}
	rr, err := s.herdr.Read(ctx, pane, "visible", "ansi", 0)
	if err != nil {
		return "", err
	}
	typed, _, ok := promptBox(rr.Text)
	if !ok && screenAsks(stripANSI(rr.Text)) {
		return "", &HerdrError{Code: "agent_blocked", Message: "agent is showing a question"}
	}
	return typed, nil
}

var clearInputSettle = 200 * time.Millisecond

// clearInput empties pane's input box a line at a time (Ctrl+C or Esc would
// interrupt a running turn), checking the screen after each pass.
func (s *Server) clearInput(ctx context.Context, pane string) error {
	for i := 0; ; i++ {
		if typed, err := s.paneInput(ctx, pane); err != nil || typed == "" {
			return err
		}
		if i == 20 {
			return errors.New("没能清空终端输入框，消息没有发送")
		}
		if err := s.herdr.Call(ctx, "pane.send_keys", map[string]any{"pane_id": pane, "keys": []string{"ctrl+e", "ctrl+u", "backspace"}}, nil); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(clearInputSettle):
		}
	}
}

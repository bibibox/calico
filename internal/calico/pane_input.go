package calico

import (
	"context"
	"errors"
	"regexp"
	"strconv"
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
// The upper one has the name of a Claude Code session given one (isBoxTop).
// In shell mode both draw "!" for the "❯", and Enter runs what is there.
// Dim text in it is not input: Claude Code's next-line suggestion, or a
// placeholder; some themes of Claude Code draw it grey instead. A prompt Calico
// pastes in lands after whatever is typed there, and the chat view never shows
// that box.

// The cursor (reverse video) on a first character, and how what follows is
// drawn: the character is part of it.
var cursorFirstRe = regexp.MustCompile("\x1b\\[7m([^\x1b])\x1b\\[0m(\x1b\\[[0-9;]+m)")

// boxLineRe: the first line of an input box; Codex's empty one in shell mode
// ends at the "!".
var boxLineRe = regexp.MustCompile("^(❯\u00a0|› |!(\u00a0| |$))")

// promptBox returns what is typed into the input box on screen and the dim
// text its first line shows. Shell mode's "!" counts as typed: a box with that
// alone is not empty. ok is false when no input box is on screen (a dialog or
// menu, a shell), or a dialog over it has its keys (overBox).
func promptBox(screen string) (typed, dim string, ok bool) {
	if over, ok := overBox(stripANSI(screen)); ok && screenAsks(over) {
		return "", "", false
	}
	lines := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	start := -1
	for i := 1; i < len(lines); i++ {
		if boxLineRe.MatchString(stripANSI(lines[i])) && isBoxTop(stripANSI(lines[i-1])) {
			start = i
		}
	}
	if start < 0 {
		return "", "", false
	}
	var typedLines []string
	first := stripANSI(lines[start])
	claude := !strings.HasPrefix(first, "›")
	for i := start; i < len(lines) && !isRuleLine(stripANSI(lines[i])); i++ {
		line := lines[i]
		if i == start {
			j := strings.IndexAny(line, "❯›!")
			_, n := utf8.DecodeRuneInString(line[j:])
			line = cursorFirstRe.ReplaceAllString(line[j+n:], "$2$1")
		}
		t, d := splitDim(line, claude)
		typedLines = append(typedLines, strings.TrimSpace(t))
		if i == start {
			dim = strings.TrimSpace(d)
		}
	}
	typed = strings.TrimSpace(strings.Join(typedLines, "\n"))
	if strings.HasPrefix(first, "!") {
		typed = strings.TrimSpace("! " + typed)
	}
	return typed, dim, true
}

// typedNote tells the person of typed, found in the input box (promptBox).
func typedNote(typed string) string {
	if strings.HasPrefix(typed, "!") {
		return "终端停在 shell 模式，直接发送会被当成命令执行。输入框里现在是：「" + clip(typed, 200) + "」"
	}
	return "终端输入框里已经有还没发送的文字：「" + clip(typed, 200) + "」"
}

func isRuleLine(plain string) bool {
	t := strings.TrimSpace(plain)
	return utf8.RuneCountInString(t) >= 10 && strings.Trim(t, "─") == ""
}

// boxNameRe: "──────── its name ─", less of the rule the longer the name, down
// to none.
var boxNameRe = regexp.MustCompile(`^─* \S.* ─+ *$`)

// isBoxTop: plain may be the rule over an input box, which Claude Code writes a
// named session's name in.
func isBoxTop(plain string) bool { return isRuleLine(plain) || boxNameRe.MatchString(plain) }

// splitDim splits a line's text by whether it is drawn dim (SGR 2) or, where
// grey says it counts, grey.
func splitDim(line string, grey bool) (normal, dim string) {
	var n, d strings.Builder
	faint, inGrey, last := false, false, 0
	add := func(s string) {
		if faint || grey && inGrey {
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
			case "", "0":
				faint, inGrey = false, false
			case "22":
				faint = false
			case "2":
				faint = true
			case "39":
				inGrey = false
			case "90":
				inGrey = true
			case "38", "48", "58": // a color: 5;n or 2;r;g;b, whose 2 is not dim
				from, n := i, 0
				if i+1 < len(ps) && ps[i+1] == "5" {
					n = 2
				} else if i+1 < len(ps) && ps[i+1] == "2" {
					n = 4
				}
				if i += n; ps[from] == "38" {
					inGrey = i < len(ps) && isGrey(ps[from+1:i+1])
				}
			}
		}
	}
	add(line[last:])
	return n.String(), d.String()
}

// isGrey: color, as SGR 38 names it, is a grey, neither black nor white.
func isGrey(color []string) bool {
	switch {
	case len(color) == 2:
		n, err := strconv.Atoi(color[1])
		return err == nil && (n == 8 || n >= 232 && n <= 255)
	case len(color) == 4:
		return color[1] == color[2] && color[2] == color[3] && color[1] != "0" && color[1] != "255"
	}
	return false
}

// boxScreen is what pane shows or, scrolled back to where no input box is in
// sight, its bottom. Only then: "recent" leaves out rows of a dialog with
// blank ones under it.
func (s *Server) boxScreen(ctx context.Context, pane string) (string, error) {
	rr, err := s.herdr.Read(ctx, pane, "visible", "ansi", 0)
	if _, _, ok := promptBox(rr.Text); err != nil || ok {
		return rr.Text, err
	}
	var at struct {
		Pane struct {
			Scroll struct {
				Back int `json:"offset_from_bottom"`
			} `json:"scroll"`
		} `json:"pane"`
	}
	if s.herdr.Call(ctx, "pane.get", map[string]any{"pane_id": pane}, &at) == nil && at.Pane.Scroll.Back > 0 {
		rr, err = s.herdr.Read(ctx, pane, "recent", "ansi", strings.Count(rr.Text, "\n")+1)
	}
	return rr.Text, err
}

// axBoxRe: the input line of Claude Code's screen reader mode, which draws no
// box; in shell mode it has no "$".
var axBoxRe = regexp.MustCompile("(?m)^\\$(\u00a0|$)")

// paneInput is what is typed into the input box of the Claude Code or Codex
// in pane, which a prompt sent now would be appended to; "" when the box is
// empty or another agent's (they draw their screens their own way).
// It fails when a dialog stands in for the box, whatever herdr says of the
// agent: it can call Codex's rate-limit model switch idle and ready, or still
// working (agent.get and pane.read are not one snapshot), and the prompt's
// Enter would pick the dialog's highlighted choice. An unreadable screen may
// be showing one, so that fails too. So does a Claude Code with anything else
// there (a settings panel, the transcript, its list of agents), but not one
// still starting, which herdr calls unknown. Codex often draws its box with no
// rules, unseen here.
func (s *Server) paneInput(ctx context.Context, pane string) (string, error) {
	var info struct {
		Agent agentDetail `json:"agent"`
	}
	if s.herdr.Call(ctx, "agent.get", map[string]any{"target": pane}, &info) != nil {
		return "", nil
	}
	kind := deref(info.Agent.Agent)
	if kind != "claude" && kind != "codex" {
		return "", nil
	}
	screen, err := s.boxScreen(ctx, pane)
	if err != nil {
		return "", err
	}
	typed, _, ok := promptBox(screen)
	switch plain := stripANSI(screen); {
	case ok:
		return typed, nil
	case screenAsks(plain):
		return "", &HerdrError{Code: "agent_blocked", Message: "agent is showing a question"}
	case kind == "claude" && info.Agent.Status != "unknown" && !axBoxRe.MatchString(plain):
		return "", &HerdrError{Code: "agent_blocked", Message: "agent is not at its input box"}
	}
	return "", nil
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

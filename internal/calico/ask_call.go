package calico

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// askCall is what a dialog asks leave for, a command to run or files to edit,
// laid out for a card: as its agent put it to Calico (agentAsk), whole, or as
// its terminal shows it (screenCall), wrapped, joined to the prose around it
// and, once long, only a part (Cut).
type askCall struct {
	Kind   string `json:"kind"`             // askCommand, …; "" when only the end of a long dialog shows
	What   string `json:"what,omitempty"`   // the file's name, of askWrite and askEdit; the tool's, of askTool
	Ask    string `json:"ask"`              // the dialog's own question
	Reason string `json:"reason,omitempty"` // why, in the agent's words
	Detail string `json:"detail"`           // the command, or the edit
	Note   string `json:"note,omitempty"`   // what else the dialog says, its warnings, a line each
	Cut    bool   `json:"cut,omitempty"`    // Detail may not be all of it, to the letter: not to be allowed on its word (answerDialog)
	Over   bool   `json:"over,omitempty"`   // askWrite: in place of a file there
	shown  string // all the screen shows of it, for key
}

const (
	askCommand = "command"
	askWrite   = "write" // a file whole, new or in place of what it holds
	askEdit    = "edit"
	askTool    = "tool" // any other: Detail is what it is given
)

// fingerprint sets a's ID, its menu's (approvalID), which takes in its last
// lines only, and with a call its Key, which takes in that as shown too, the
// time left on it aside.
func (a *Approval) fingerprint() {
	if a.ID = approvalID(*a); a.Call != nil {
		h := sha256.Sum256([]byte(a.Call.shown))
		a.Key = a.ID + "/" + hex.EncodeToString(h[:8])
	}
}

// key is the dialog a on the screen, for the ledger.
func (a *Approval) key() string { return cmp.Or(a.Key, a.ID) }

// ---------------------------------------------------------------- the screen

var (
	codexAskRe  = regexp.MustCompile(`^\s*Would you like to (run the following command|make the following edits)\?$`)
	codexCutRe  = regexp.MustCompile(`^  \[… \d+ lines\]`)
	claudeAskRe = regexp.MustCompile(`^ Do you want to (proceed|create .+|make this edit to .+|overwrite .+)\?$`)
	// Claude Code draws these from the first column, where no text of a dialog starts.
	claudeTopRe   = regexp.MustCompile(`^─{12,}$`)
	claudeSplitRe = regexp.MustCompile(`^╌{12,}$`)
	claudeGutter  = regexp.MustCompile(`^ │ ?`)
	claudeRowRe   = regexp.MustCompile(`^\s*\d+(?: |$)`)
)

// screenCall is the call the dialog on screen asks leave for, first being its
// menu's first choice; nil for a dialog of any other kind, and for one whose
// parts can't be told apart for sure: its card shows the terminal's text.
func screenCall(screen, first string) *askCall {
	lines := strings.Split(screen, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \r")
	}
	menu := len(lines) - 1
	for ; menu >= 0; menu-- {
		if m := numberedRe.FindStringSubmatch(lines[menu]); m != nil && m[2] == "1" {
			break
		}
	}
	for menu > 0 && lines[menu-1] == "" {
		menu--
	}
	if menu <= 0 {
		return nil
	}
	lines = lines[:menu]
	var c *askCall
	switch first {
	case "Yes, proceed (y)":
		c = codexScreenCall(lines)
	case "Yes":
		c = claudeScreenCall(lines)
	}
	if c != nil {
		if c.Kind == askCommand && (strings.Contains(c.Detail, "\n") || strings.HasSuffix(c.Detail, `\`)) { // where it breaks, and what spaces end a line, no screen tells
			c.Cut = true
		}
		c.shown = strings.Join([]string{c.Kind, c.Ask, c.Reason, c.Detail, countdownRe.ReplaceAllString(c.Note, "")}, "\x00\n")
	}
	return c
}

// The choices of the dialogs screenCall reads, in the terms of Choice.
var screenChoices = []struct {
	re          *regexp.Regexp
	act, covers string
}{
	{regexp.MustCompile(`^Yes(?:, proceed \(y\))?$`), askAllow, ""},
	{regexp.MustCompile("^Yes, and don['’]t ask again for commands that start with `(.+)` \\(p\\)$"), askAlways, forPrefix},
	{regexp.MustCompile(`^Yes, and don['’]t ask again for these files \(a\)$`), askAlways, forFiles},
	{regexp.MustCompile(`^Yes, and don['’]t ask again for: (.+)$`), askAlways, forRule},
	{regexp.MustCompile(`^Yes, and switch to auto mode · auto mode handles these prompts for you$`), askAlways, forAuto},
	{regexp.MustCompile(`^Yes, and switch to accept edits \(auto-approve file edits and common file commands\) for this session \(shift\+tab\)$`), askAlways, forEdits},
	{regexp.MustCompile(`^No(?:, and tell (?:Codex|Claude) what to do differently \(esc\))?$`), askRefuse, ""},
}

// screenChoice is c with what its label says it does.
func screenChoice(c Choice) Choice {
	for _, p := range screenChoices {
		if m := p.re.FindStringSubmatch(c.Label); m != nil {
			if c.Act, c.For = p.act, p.covers; len(m) > 1 {
				c.What = m[1]
			}
			break
		}
	}
	return c
}

// codexScreenCall reads Codex's dialog, all indented by two: its question;
// "Environment: …"; "Reason: …"; then "$ " and the command, its end left out
// when long, or the files an edit goes to.
func codexScreenCall(lines []string) *askCall {
	top := slices.IndexFunc(lines, codexAskRe.MatchString)
	if top < 0 {
		return nil
	}
	c := &askCall{Kind: askCommand, Ask: strings.TrimSpace(lines[top])}
	if slices.ContainsFunc(lines[top+1:], codexAskRe.MatchString) { // a command, or the reply above, holds another: all of it, as it is
		c.Kind, c.Detail, c.Cut = "", unindent(trimBlank(lines[top+1:]), 2), true
		return c
	}
	lines = trimBlank(lines[top+1:])
	last := "  $ "
	if strings.Contains(c.Ask, "edits") {
		c.Kind, last = askEdit, "  Destination: "
	}
	at := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, last) })
	if at < 0 {
		return nil
	}
	head, body := lines[:at], slices.Clone(lines[at:])
	why := slices.IndexFunc(head, func(l string) bool { return l == "  Reason:" || strings.HasPrefix(l, "  Reason: ") })
	if why < 0 {
		why = len(head)
	} else { // all of it down to the command, whatever its lines look like
		c.Reason = strings.TrimSpace(strings.TrimPrefix(paragraphs(head[why:]), "Reason:"))
	}
	var notes []string
	for _, p := range strings.Split(paragraphs(head[:why]), "\n") {
		if p != "" && p != "Environment: local" && p != "Description: Apply proposed file edits" {
			notes = append(notes, p)
		}
	}
	c.Note = strings.Join(notes, "\n")
	if c.Kind == askEdit {
		var files []string
		for _, l := range body {
			if f, ok := strings.CutPrefix(l, last); ok {
				files = append(files, f)
			} else if n := len(files) - 1; l != "" { // wrapped
				files[n] += "\n" + strings.TrimPrefix(l, "  ")
			}
		}
		c.Detail, c.Cut = strings.Join(files, "\n"), true // whose changes the dialog leaves out
		return c
	}
	if n := len(body) - 1; codexCutRe.MatchString(body[n]) {
		c.Cut, body = true, body[:n]
	}
	body[0] = "  " + strings.TrimPrefix(body[0], last)
	c.Detail = strings.TrimRight(unindent(body, 2), "\n")
	return c
}

// claudeScreenCall reads Claude Code's dialog, a rule over it and a dashed
// line on each side of the call: "Bash command" and what it is for, or the
// kind of edit and its file; the command, each line after a "│" once it takes
// several, or the edit's rows; its warnings and its question. One taller than
// the pane shows only its end.
func claudeScreenCall(lines []string) *askCall {
	last := len(lines) - 1
	m := claudeAskRe.FindStringSubmatch(lines[last])
	if m == nil {
		return nil
	}
	c := &askCall{Kind: askEdit, Ask: strings.TrimSpace(lines[last])}
	if verb, file, _ := strings.Cut(m[1], " "); verb == "proceed" {
		c.Kind = askCommand
	} else if verb == "make" {
		c.What = strings.TrimPrefix(file, "this edit to ")
	} else {
		c.Kind, c.What, c.Over = askWrite, file, verb == "overwrite"
	}
	top, splits := -1, []int(nil)
	for i := last - 1; i >= 0 && top < 0; i-- {
		switch {
		case claudeTopRe.MatchString(lines[i]):
			top = i
		case claudeSplitRe.MatchString(lines[i]):
			splits = slices.Insert(splits, 0, i)
		}
	}
	var body []string
	switch {
	case top >= 0 && len(splits) == 2:
		head := trimBlank(lines[top+1 : splits[0]])
		if len(head) == 0 {
			return nil
		}
		switch title := strings.TrimSpace(head[0]); {
		case c.Kind == askCommand && title == "Bash command":
			c.Reason = strings.ReplaceAll(paragraphs(head[1:]), "\n", " ")
		case c.Kind != askCommand && (title == "Create file" || title == "Edit file" || title == "Overwrite file"):
			body = append(slices.Clone(head[1:]), "")
		default:
			return nil
		}
		body = append(body, lines[splits[0]+1:splits[1]]...)
	case top < 0 && len(splits) == 1:
		body, c.Cut = lines[:splits[0]], true
	default:
		return nil
	}
	if body = trimBlank(slices.Clone(body)); len(body) == 0 {
		return nil
	}
	switch gutters := !slices.ContainsFunc(body, func(l string) bool { return !claudeGutter.MatchString(l) }); {
	case c.Kind != askCommand && c.Cut && !claudeRowRe.MatchString(body[0]),
		c.Kind == askCommand && !gutters && (c.Cut || len(body) > 1):
		return nil
	case gutters && c.Kind == askCommand:
		for i, l := range body {
			body[i] = claudeGutter.ReplaceAllString(l, "")
		}
		c.Detail = strings.Join(body, "\n")
		if c.Cut { // its head is out of sight: it may be another tool's
			c.Kind = ""
		}
	default:
		margin := len(body[0])
		for _, l := range body {
			if l != "" {
				margin = min(margin, leadingSpaces(l))
			}
		}
		c.Detail = unindent(body, margin)
	}
	notes := slices.Clone(lines[splits[len(splits)-1]+1 : last])
	for i, l := range notes { // each warning is one of its own
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "│") || strings.HasPrefix(t, "⚠") {
			notes[i] = "\n" + strings.TrimSpace(strings.TrimPrefix(t, "│"))
		}
	}
	c.Note = paragraphs(strings.Split(strings.Join(notes, "\n"), "\n"))
	return c
}

// paragraphs is what lines say, each paragraph a line: joined where the
// terminal wrapped it, where Chinese takes no space.
func paragraphs(lines []string) string {
	var ps []string
	p := ""
	for _, l := range append(slices.Clone(lines), "") {
		l = strings.TrimSpace(l)
		if l == "" {
			if p != "" {
				ps = append(ps, p)
			}
			p = ""
			continue
		}
		last, _ := utf8.DecodeLastRuneInString(p)
		first, _ := utf8.DecodeRuneInString(l)
		if p != "" && cells(string(last)) == 1 && cells(string(first)) == 1 {
			p += " "
		}
		p += l
	}
	return strings.Join(ps, "\n")
}

// unindent takes up to n leading spaces off each line.
func unindent(lines []string, n int) string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l[min(n, leadingSpaces(l)):]
	}
	return strings.Join(out, "\n")
}

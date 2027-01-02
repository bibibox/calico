package calico

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ---------------------------------------------------------------- locating

type agentDetail struct {
	Name    *string `json:"name"`
	Agent   *string `json:"agent"`
	Status  string  `json:"agent_status"`
	Cwd     *string `json:"cwd"`
	Session *struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	} `json:"agent_session"`
	TerminalTitle string `json:"terminal_title_stripped"`
}

var claimed = struct {
	sync.Mutex
	m map[string]string // transcript path → pane
}{m: map[string]string{}}

func (s *Server) transcriptCacheKey(key, pane string, a agentDetail) (ck, kind, sessKind, value string) {
	if pane != "" {
		if nm := deref(a.Name); nm != "" {
			s.observePaneName(pane, nm)
		}
	}
	kind = s.resolveTranscriptKind(deref(a.Agent))
	if a.Session != nil {
		sessKind, value = a.Session.Kind, a.Session.Value
	}
	var epoch int64
	if pane != "" {
		if t, ok := s.startedAt(pane); ok {
			epoch = t.UnixNano()
		}
	}
	ck = fmt.Sprintf("%s|%s|%d|%s|%s:%s", key, pane, epoch, kind, sessKind, value)
	if kind == "codex" && value == "" && pane != "" {
		if thread := s.noteCodexTitle(pane, deref(a.Cwd), a.TerminalTitle); thread != "" {
			ck += "|" + thread // /new is another transcript
		}
	}
	return ck, kind, sessKind, value
}

// transcriptFor resolves (and caches) the transcript for the agent in a pane.
func (s *Server) transcriptFor(key, pane string, a agentDetail, cache map[string]*transcript) *transcript {
	ck, kind, sessKind, value := s.transcriptCacheKey(key, pane, a)
	if tr := cache[ck]; tr != nil {
		return tr
	}
	path, format := s.findTranscript(kind, sessKind, value, pane, deref(a.Cwd))
	if path == "" {
		return nil
	}
	tr := newTranscript(path, format)
	cache[ck] = tr
	return tr
}

func (s *Server) findTranscript(kind, sessKind, value, pane, cwd string) (path, format string) {
	kind = s.resolveTranscriptKind(kind)
	format = kind
	if kind == windowsCodexKind {
		format = "codex"
	}
	isBuiltInNative := kind == "claude" || kind == "codex" || kind == "agy"
	if !isBuiltInNative && !isBridgeKind(kind) {
		format = "acp"
	}
	if sessKind == "path" {
		if isFile(value) {
			if pane != "" {
				claimTranscript(value, pane)
			}
			return value, format
		}
		return "", ""
	}
	if strings.ContainsAny(value, "/*?[") {
		return "", ""
	}
	switch kind {
	case "claude":
		root := s.claudeConfigDir()
		if value != "" {
			if p := findClaudeSessionByID(root, value, cwd); p != "" {
				if pane != "" {
					claimTranscript(p, pane)
				}
				return p, "claude"
			}
			return "", ""
		}
		if p := s.guessClaude(root, pane, cwd); p != "" {
			return p, "claude"
		}
	case "codex":
		root := envOr("CODEX_HOME", filepath.Join(s.home, ".codex"))
		if value != "" {
			if p := findCodexRolloutByID(root, value); p != "" {
				if pane != "" {
					claimTranscript(p, pane)
				}
				return p, "codex"
			}
			return "", ""
		}
		if p := s.guessCodex(root, pane, cwd); p != "" {
			return p, "codex"
		}
	case "agy":
		brain := filepath.Join(s.agyCLIHome(), "brain")
		if value != "" {
			if p := s.agyTranscriptByID(brain, value); p != "" {
				if pane != "" {
					claimTranscript(p, pane)
				}
				return p, "agy"
			}
			// Explicit conversation ID was requested but not found on disk:
			// never fall through to guessing an unrelated conversation.
			return "", ""
		}
		return s.guessAgy(brain, pane, cwd), "agy"
	default:
		if kind == "" {
			return "", ""
		}
		dir := s.bridgeTranscriptDir(kind)
		if value != "" {
			if p := filepath.Join(dir, value+".jsonl"); isFile(p) {
				return p, format
			}
		}
		if pane != "" {
			local, _ := split(pane)
			if meta, ok := readACPPaneMeta(dir, local); ok {
				if meta.Path != "" && isFile(meta.Path) {
					return meta.Path, format
				}
				if meta.SessionID != "" {
					if p := filepath.Join(dir, meta.SessionID+".jsonl"); isFile(p) {
						return p, format
					}
				}
			}
		}
	}
	return "", ""
}

func isFile(p string) bool { fi, err := os.Stat(p); return err == nil && fi.Mode().IsRegular() }

// ---------------------------------------------------------------- approvals

type Choice struct {
	Label   string   `json:"label"`
	Keys    []string `json:"keys,omitempty"`
	Text    string   `json:"text,omitempty"`
	Desc    string   `json:"desc,omitempty"` // a line under the option that explains it
	Current bool     `json:"current,omitempty"`
	// What it does, when known, in terms no agent owns, for pages to word in
	// their language: Act, and of askAlways what it covers (For), named by
	// What. Without an Act, Label is all there is to say.
	Act  string `json:"act,omitempty"`
	For  string `json:"for,omitempty"`
	What string `json:"what,omitempty"`
}

// What a choice does.
const (
	askAllow  = "allow"
	askAlways = "always" // allow, and don't ask again for what For and What say
	askRefuse = "refuse"
	askType   = "type" // its row is an input box: answered with text (takesText), never picked

	forRule    = "rule"    // what What, a rule, matches
	forPrefix  = "prefix"  // commands that start with What
	forCommand = "command" // this command, in this session
	forFiles   = "files"   // these files
	forEdits   = "edits"   // file edits and common file commands, in this session
	forAuto    = "auto"    // anything: the agent's own auto mode decides
)

type Approval struct {
	// ID fingerprints the dialog's content (approvalID); an answer carries it
	// so it is refused once the dialog on screen has changed. Key, with a Call,
	// takes in all the screen shows, and an answer carries it instead.
	ID       string   `json:"id"`
	Key      string   `json:"key,omitempty"`
	Kind     string   `json:"kind,omitempty"` // blockedKindQuota: the CLI's own menu at a spent quota; else ""
	Title    string   `json:"title"`
	Question string   `json:"question"`
	Choices  []Choice `json:"choices"`
	// Freeform: the prompt takes typed text (POST /api/panes/{id}/text, enter),
	// or one of its choices does (askType).
	Freeform bool `json:"freeform,omitempty"`
	SignIn   bool `json:"sign_in,omitempty"` // it is the CLI's own sign-in page (signInMenu)
	// InSession: only the card in its session answers it (waitingDialog).
	InSession bool   `json:"in_session,omitempty"`
	Hint      string `json:"hint,omitempty"`
	Screen    string `json:"screen"`
	// Call is the command or edit it asks leave for, laid out (ask_call.go);
	// nil for any other dialog. The rest above stays the screen's word.
	Call *askCall `json:"call,omitempty"`
	// Interaction is its showing (interactions.go): an answer carries its ID
	// so it lands on this one, once, never on another alike that came after.
	Interaction *Interaction `json:"interaction,omitempty"`
	question    bool         // a question to answer: Claude's box, or one a Codex turn waits on (questionDialog)
	asked       time.Time    // when it came, if told
	after       int          // lines of other text below the menu
	cursors     int          // choices marked with a selection cursor glyph
	idleBelow   bool         // an idle input prompt or shortcut footer appears below the menu
}

var (
	numberedRe                 = regexp.MustCompile(`^\s*([❯›>▸●➜→]\s*)?(\d)[.)]\s+(.{1,220}?)\s*$`)
	cursorRe                   = regexp.MustCompile(`^\s*[❯›>▸●➜→]\s+(.{1,220}?)\s*$`)
	hintRe                     = regexp.MustCompile(`(?i)((enter|esc|tab)\b|↑|↓|←|→).*(confirm|cancel|select|navigate|continue|back|skip|close|review|amend|dismiss|submit|interrupt|send|next)`)
	freeformSubmitHintRe       = regexp.MustCompile(`(?i)\benter\s+(?:to\s+(?:submit(?:\s+(?:answer|all))?|next)|send)\b`)
	codexFreeformPlaceholderRe = regexp.MustCompile(`(?i)^\s*(?:[❯›>▸●➜→]\s*)?(?:add\s+notes|type\s+your\s+answer(?:\s*\(optional\))?|select\s+an\s+option\s+to\s+add\s+notes)\s*$`)
	pressEnterOnlyHintRe       = regexp.MustCompile(`(?i)^\s*press\s+enter\s+to\s+(?:continue|proceed|restart|retry)\b`)
	pressEnterMultiKeyRe       = regexp.MustCompile(`(?i)(?:\bconfirm\b|\bselect\b|\bnavigate\b|\bcancel\b|\bnumber\b|\besc\b|\btab\b|↑|↓)`)
	blockArtOnlyRe             = regexp.MustCompile(`^[\s.*░▒▓█▀▄\x{2580}-\x{259F}╔╗╚╝═║╭╮╰╯┌┐└┘─━│┃]+$`)
	blockArtGlyphRe            = regexp.MustCompile(`[░▒▓█▀▄\x{2580}-\x{259F}╔╗╚╝]|(?:[.*]\s*){4,}`)
	questionTitleRe            = regexp.MustCompile(`^\s*Ask(?: · \S|\s{2,}\S.*\sSubmit\s*$)`) // one question; more, as tabs
	questionBarRe              = regexp.MustCompile(`(?m)^( *)│(?: |$)`)                       // Claude draws one left of a question longer than a line
	typeRowRe                  = regexp.MustCompile(`^(?:\[ \] )?Type something(?: else|\.)?$`)
	checkRowRe                 = regexp.MustCompile(`^\s*(?:❯\s*)?(\d)\. \[[ ✔]\] `)
	checkDoneRe                = regexp.MustCompile(`^(\s*)(❯?)(\s+)(Next|Submit)\s*$`)
	idleBelowRe                = regexp.MustCompile(`(?i)^\s*[❯›>]\s*$`)
	frameRe                    = regexp.MustCompile(`^[\s│┃|╭╮╰╯─━═▔┌┐└┘╌┄┈]*$`)
	ruleRe                     = regexp.MustCompile(`[─━═▔]{12,}`) // ▔ tops Claude Code's own panels
	switchRowRe                = regexp.MustCompile(`^\s+\S.*\s{2,}(?:on|off)$`)
	countdownRe                = regexp.MustCompile(`(?m)^[ \t]*(?:⚠\s*)?Claude\s+Code\s+will\s+automatically\s+\w+\s+this\s+request\s+in\s(?:.*\S.*(?:\n|$))*`)
	titledRuleEdgeRe           = regexp.MustCompile(`^\s*[╭┌├]?[─━═]{1,}\s*(.+?)\s*[─━═]{1,}[╮┐┤]?\s*$`)
	titledRuleLeftRe           = regexp.MustCompile(`^\s*[╭┌├]?[─━═]{12,}\s+(\S.*)$`)
	titledRuleRightRe          = regexp.MustCompile(`^\s*([^\s●⏺•○⎿❯›>$#/*\-][^(\[="'{}\n]{0,48}?)\s+[─━═]{12,}[╮┐┤]?\s*$`)
	approvalTabLineRe          = regexp.MustCompile(`^\s*(?:(?:←\s*)?[☐☒]\s|←\s*✔\s|✔\s+Submit(?:\s|$)|✔\s+.*[☐☒✔]\s)`)
	approvalToolLeadRe         = regexp.MustCompile(`^\s*[●⏺]\s+(?:[A-Z][A-Za-z0-9 _.-]{0,40}\(|(?:Stop\s+Task|Monitor|Read|Explored|Edited|Wrote|Created|Deleted|Ran|Searched|Listed|Updated|Called|Fetched|Checked|Bash|Task|Agent|Skill|Grep|Glob|Edit|Write|WebFetch|WebSearch|NotebookEdit|TodoWrite|Subagent)\b)`)
	approvalToolSummaryRe      = regexp.MustCompile(`(?i)^\s*(?:[●⏺•]\s+)?(?:Read|Explored|Edited|Wrote|Created|Deleted|Ran|Searched|Listed|Updated|Checked|Fetched)\s+\d+\s+(?:files?|commands?|matches?|patterns?|lines?|tools?|tasks?|searches?)\b`)
	approvalToolExpandRe       = regexp.MustCompile(`(?i)\(ctrl\+o\s+to\s+expand\)\s*$`)
	approvalToolResultRe       = regexp.MustCompile(`^\s*⎿`)
)

type ruleMark struct {
	idx   int
	title string
}

func countRuleChars(s string) int {
	n := 0
	for _, r := range s {
		if r == '─' || r == '━' || r == '═' {
			n++
		}
	}
	return n
}

func parseTitledRule(l string) (string, bool) {
	if countRuleChars(l) < 12 {
		return "", false
	}
	if m := titledRuleEdgeRe.FindStringSubmatch(l); m != nil {
		title := strings.TrimSpace(strings.Trim(m[1], "─━═╭╮╰╯┌┐└┘├┤│┃ "))
		if title != "" && cells(title) <= 80 {
			return title, true
		}
	}
	if m := titledRuleLeftRe.FindStringSubmatch(l); m != nil {
		title := strings.TrimSpace(strings.Trim(m[1], "─━═╭╮╰╯┌┐└┘├┤│┃ "))
		if title != "" && cells(title) <= 80 {
			return title, true
		}
	}
	if m := titledRuleRightRe.FindStringSubmatch(l); m != nil {
		title := strings.TrimSpace(strings.Trim(m[1], "─━═╭╮╰╯┌┐└┘├┤│┃ "))
		if title != "" && cells(title) <= 60 {
			return title, true
		}
	}
	return "", false
}

func leadingSpaces(s string) int {
	return len(s) - len(strings.TrimLeft(s, " "))
}

func isApprovalToolOutputLine(l string) bool {
	return approvalToolResultRe.MatchString(l) ||
		approvalToolLeadRe.MatchString(l) ||
		approvalToolSummaryRe.MatchString(l) ||
		approvalToolExpandRe.MatchString(l)
}

func dialogQuestion(lines []string, rules []ruleMark, limit int, allowRuleAtLimit bool) string {
	if limit < 0 {
		limit = 0
	}
	if limit > len(lines) {
		limit = len(lines)
	}
	floor := limit - 18
	if floor < 0 {
		floor = 0
	}
	from := floor
	ruleTitle := ""
	for i := len(rules) - 1; i >= 0; i-- {
		r := rules[i]
		if allowRuleAtLimit {
			if r.idx > limit {
				continue
			}
		} else {
			if r.idx >= limit {
				continue
			}
			if r.title == "" && len(stripBlockArtLines(lines[r.idx:limit])) == 0 {
				continue
			}
		}
		if r.idx >= floor {
			from = r.idx
			ruleTitle = r.title
		}
		break
	}
	foundTab := false
	for i := limit - 1; i >= from; i-- {
		if approvalTabLineRe.MatchString(lines[i]) {
			tabStart := i
			for tabStart > from && approvalTabLineRe.MatchString(lines[tabStart-1]) {
				tabStart--
			}
			if tabStart > from {
				from = tabStart
				ruleTitle = ""
			}
			foundTab = true
			break
		}
	}
	if !foundTab {
		for i := limit - 1; i >= from; i-- {
			if isApprovalToolOutputLine(lines[i]) {
				cut := i + 1
				if approvalToolResultRe.MatchString(lines[i]) {
					resInd := leadingSpaces(lines[i])
					for cut < limit && strings.TrimSpace(lines[cut]) != "" &&
						!approvalTabLineRe.MatchString(lines[cut]) &&
						!strings.HasSuffix(strings.TrimSpace(lines[cut]), "?") &&
						!strings.HasSuffix(strings.TrimSpace(lines[cut]), "？") &&
						leadingSpaces(lines[cut]) > resInd &&
						len(stripBlockArtLines(lines[cut+1:limit])) > 0 {
						cut++
					}
				}
				if len(stripBlockArtLines(lines[cut:limit])) > 0 {
					from = cut
					ruleTitle = ""
				}
				break
			}
		}
	}
	body := stripBlockArtLines(lines[from:limit])
	if ruleTitle != "" {
		if len(body) == 0 {
			return ruleTitle
		}
		if !strings.EqualFold(strings.TrimSpace(body[0]), ruleTitle) && !approvalTabLineRe.MatchString(body[0]) {
			minInd := -1
			for _, l := range body {
				if strings.TrimSpace(l) == "" {
					continue
				}
				ind := leadingSpaces(l)
				if minInd < 0 || ind < minInd {
					minInd = ind
				}
			}
			if minInd < 0 {
				minInd = 0
			}
			body = append([]string{strings.Repeat(" ", minInd) + ruleTitle, ""}, body...)
		}
	}
	return strings.Join(body, "\n")
}

// isIdleBelowLine reports whether l is a bare idle input prompt or a known
// agent idle/mode footer (unified with dream.go's idleFooterLineRe so numbered
// lists above mode bars like "bypass permissions on" are never misread as
// interactive approval menus).
func isIdleBelowLine(l string) bool {
	return idleBelowRe.MatchString(l) || idleFooterLineRe.MatchString(l)
}

func isPressEnterOnlyHint(s string) bool {
	t := strings.TrimSpace(s)
	return t != "" && pressEnterOnlyHintRe.MatchString(t) && !pressEnterMultiKeyRe.MatchString(t)
}

func isHintLine(l string) bool {
	t := strings.TrimSpace(l)
	if t == "" || liveHint.MatchString(l) || brailleSpinnerRe.MatchString(t) || activeGlyphSpinnerRe.MatchString(t) {
		return false
	}
	return hintRe.MatchString(l)
}

func isCodexFreeformPlaceholder(l string) bool {
	return codexFreeformPlaceholderRe.MatchString(l)
}

func isFreeformApproval(a Approval) bool {
	return a.Freeform &&
		a.Hint != "" &&
		!a.idleBelow &&
		a.after <= maxBelowMenu &&
		strings.TrimSpace(a.Question) != "" &&
		freeformSubmitHintRe.MatchString(a.Hint)
}

func isPureBlockArtLine(s string) bool {
	t := strings.TrimSpace(s)
	return t != "" && blockArtOnlyRe.MatchString(t) && blockArtGlyphRe.MatchString(t)
}

func isSingleEnterContinueChoice(a Approval) bool {
	return len(a.Choices) == 1 &&
		a.cursors == 0 &&
		len(a.Choices[0].Keys) == 1 &&
		a.Choices[0].Keys[0] == "enter" &&
		isPressEnterOnlyHint(a.Hint)
}

func stripBlockArtLines(ls []string) []string {
	out := make([]string, 0, len(ls))
	for _, l := range ls {
		if isPureBlockArtLine(l) {
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			continue
		}
		out = append(out, l)
	}
	return trimBlank(out)
}

// moveKeys builds the arrow+Enter keystrokes from cur to target idx.
func moveKeys(cur, idx int) []string {
	var keys []string
	for d := cur; d < idx; d++ {
		keys = append(keys, "down")
	}
	for d := cur; d > idx; d-- {
		keys = append(keys, "up")
	}
	return append(keys, "enter")
}

// parseApproval turns the bottom of a blocked agent's screen into a question
// and a set of choices. Menus with a cursor ("❯ 1. Yes" / "› 1. Trust and
// continue" / "❯ Yes") answer by moving the cursor and pressing Enter (Codex's
// numbered Folder access menu does not confirm on a bare digit); cursorless
// numbered menus answer with the digit. Dialogs with choices carry their id.
func parseApproval(screen string) Approval {
	a := parseDialog(screen)
	if len(a.Choices) > 0 {
		a.fingerprint()
	}
	return a
}

// overBox is the dialog Claude Code draws right on top of its input box, if one
// is up: an offer of its own ("Teach auto mode about your environment?")
// between two rules, all of it indented, its keys on the last line. The box
// under it stays in sight but takes no keys: they go to the offer. Without one
// it is screen as it came. The conversation above is left out: its words are
// none of the offer's (bypassCommandChoice).
func overBox(screen string) (over string, ok bool) {
	lines := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	rule := func(l string) bool { return !strings.HasPrefix(l, "  ") && isBoxTop(l) } // not one quoted
	box := len(lines) - 1
	for box > 2 && !(strings.HasPrefix(lines[box], "❯") && rule(lines[box-1])) {
		box--
	}
	if box <= 2 || !isHintLine(lines[box-2]) {
		return screen, false
	}
	for top := box - 2; top >= 0; top-- {
		if rule(lines[top]) {
			return strings.Join(lines[top:box-1], "\n"), true
		}
		if l := lines[top]; strings.TrimSpace(l) != "" && !strings.HasPrefix(l, "  ") {
			break
		}
	}
	return screen, false
}

// parseDialog is parseApproval without the id, for callers that only test
// whether the screen asks.
func parseDialog(screen string) Approval {
	screen, _ = overBox(screen)
	// Blank and frame lines become paragraph breaks (""), so the card can
	// reflow the dialog's text; a long rule marks where the dialog begins.
	var lines []string
	var rules []ruleMark
	width := 0
	for _, l := range strings.Split(screen, "\n") {
		width = max(width, cells(strings.TrimRight(l, " ")))
		l = strings.TrimRight(strings.Trim(strings.TrimRight(l, " "), "│┃"), " ")
		if frameRe.MatchString(l) {
			if ruleRe.MatchString(l) {
				rules = append(rules, ruleMark{idx: len(lines)})
			}
			if len(lines) > 0 && lines[len(lines)-1] != "" {
				lines = append(lines, "")
			}
			continue
		}
		if title, ok := parseTitledRule(l); ok {
			rules = append(rules, ruleMark{idx: len(lines), title: title})
			if len(lines) > 0 && lines[len(lines)-1] != "" {
				lines = append(lines, "")
			}
			continue
		}
		lines = append(lines, l)
	}
	a := Approval{Screen: strings.Join(tailSlice(lines, 18), "\n")}

	// A form of on/off rows sets its button apart ("Continue"): one menu.
	for i := len(lines) - 2; i > 0; i-- {
		if lines[i] == "" && switchRowRe.MatchString(lines[i-1]) && strings.HasPrefix(lines[i+1], "  ") && !isHintLine(lines[i+1]) {
			lines = slices.Delete(lines, i, i+1)
			break
		}
	}

	// Claude's question with several answers ends its numbered rows with an
	// unnumbered one that hands them in: the next number, so one menu whichever
	// row the cursor is on. Older versions number one more below it ("4. Chat
	// about this"), which moves up by one.
	for i, n := 0, byte(0); i < len(lines); i++ {
		if m := checkRowRe.FindStringSubmatch(lines[i]); m != nil {
			n = m[1][0]
			continue
		}
		m := checkDoneRe.FindStringSubmatch(lines[i])
		if m == nil || n == 0 || n > '7' {
			continue
		}
		lines[i] = m[1] + m[2] + " " + string(n+1) + ". " + m[4]
		for j := i + 1; j < min(i+4, len(lines)); j++ {
			if at := numberedRe.FindStringSubmatchIndex(lines[j]); at != nil && lines[j][at[4]] == n+1 {
				lines[j] = lines[j][:at[4]] + string(n+2) + lines[j][at[5]:]
				break
			}
		}
		n = 0
	}

	// Find the menu block: the last run of numbered or cursor-style options.
	// Skip Codex's freeform/notes placeholder lines ("› Add notes",
	// "› Type your answer (optional)", etc.) so they don't hijack `end` as a
	// 1-item cursor menu while still marking the dialog as freeform-capable.
	end, hintIdx, freeformIdx := -1, -1, -1
	var hintLines []string
	for i := len(lines) - 1; i >= 0; i-- {
		if isCodexFreeformPlaceholder(lines[i]) {
			a.Freeform = true
			freeformIdx = i
			continue
		}
		if numberedRe.MatchString(lines[i]) || cursorRe.MatchString(lines[i]) {
			end = i
			break
		}
		if isHintLine(lines[i]) || isPressEnterOnlyHint(lines[i]) {
			if hintIdx < 0 {
				hintLines = append(hintLines, strings.TrimSpace(lines[i]))
				hintIdx = i
			} else {
				// Merge multi-line wrapped key-hint footers when contiguous
				// (separated only by blank lines).
				contiguous := true
				for k := i + 1; k < hintIdx; k++ {
					if strings.TrimSpace(lines[k]) != "" {
						contiguous = false
						break
					}
				}
				if contiguous {
					hintLines = append(hintLines, strings.TrimSpace(lines[i]))
					hintIdx = i
				}
			}
		}
	}
	if len(hintLines) > 0 {
		for l, r := 0, len(hintLines)-1; l < r; l, r = l+1, r-1 {
			hintLines[l], hintLines[r] = hintLines[r], hintLines[l]
		}
		a.Hint = strings.Join(hintLines, " ")
	}
	if end < 0 {
		if hintIdx >= 0 && isPressEnterOnlyHint(a.Hint) {
			for _, l := range lines[hintIdx+1:] {
				if isIdleBelowLine(l) {
					a.idleBelow = true
				}
				if strings.TrimSpace(l) != "" && !isHintLine(l) && !isPressEnterOnlyHint(l) {
					a.after++
				}
			}
			if !a.idleBelow && a.after <= maxBelowMenu {
				a.Freeform = false
				a.Question = dialogQuestion(lines, rules, hintIdx, false)
				a.Choices = []Choice{{Label: "Continue (Enter)", Keys: []string{"enter"}, Current: true}}
				return a
			}
		}
		if hintIdx >= 0 && freeformSubmitHintRe.MatchString(a.Hint) {
			bodyLimit := hintIdx
			if freeformIdx >= 0 && freeformIdx < bodyLimit {
				bodyLimit = freeformIdx
			} else {
				// Strip a bare freeform cursor line ("› ") directly above the submit footer.
				j := bodyLimit - 1
				for j >= 0 && strings.TrimSpace(lines[j]) == "" {
					j--
				}
				if j >= 0 && idleBelowRe.MatchString(lines[j]) {
					bodyLimit = j
				}
			}
			for _, l := range lines[bodyLimit:hintIdx] {
				if idleFooterLineRe.MatchString(l) {
					a.idleBelow = true
				}
				if strings.TrimSpace(l) != "" && !isHintLine(l) && !isPressEnterOnlyHint(l) &&
					!isCodexFreeformPlaceholder(l) && !idleBelowRe.MatchString(l) {
					a.after++
				}
			}
			for _, l := range lines[hintIdx+1:] {
				if isIdleBelowLine(l) {
					a.idleBelow = true
				}
				if strings.TrimSpace(l) != "" && !isHintLine(l) && !isPressEnterOnlyHint(l) && !isCodexFreeformPlaceholder(l) {
					a.after++
				}
			}
			if !a.idleBelow && a.after <= maxBelowMenu {
				if q := dialogQuestion(lines, rules, bodyLimit, false); strings.TrimSpace(q) != "" {
					a.Freeform = true
					a.Question = q
					return a
				}
			}
		}
		a.Freeform = false
		a.Question = strings.Join(tailSlice(stripBlockArtLines(lines), 6), "\n")
		return a
	}
	start := end
	numbered := numberedRe.MatchString(lines[end])
	// A narrow pane wraps long options onto deeper-indented lines (or hard-wraps
	// at column 0 when an option carries a long command/path prefix).
	wrapped := func(l string) bool {
		return strings.TrimSpace(l) != "" && len(l)-len(strings.TrimLeft(l, " ")) >= 4 && !numberedRe.MatchString(l) && !isCodexFreeformPlaceholder(l)
	}
	softWrapped := func(l string) bool {
		t := strings.TrimSpace(l)
		return t != "" && !numberedRe.MatchString(l) && !cursorRe.MatchString(l) && !isHintLine(l) && !isPressEnterOnlyHint(l) && !isIdleBelowLine(l) && !isCodexFreeformPlaceholder(l)
	}
	digit := func(l string) int {
		if m := numberedRe.FindStringSubmatch(l); m != nil {
			return int(m[2][0] - '0')
		}
		return -1
	}
	first := digit(lines[end]) // the lowest option number found so far
	for start > 0 {
		prev := lines[start-1]
		if numbered && numberedRe.MatchString(prev) {
			if d := digit(prev); d >= 0 && d == first-1 {
				first = d
				start--
				continue
			}
			break
		}
		if numbered && first > 1 && wrapped(prev) {
			start--
			continue
		}
		// Hard-wrapped or 2-space-indented continuation lines between numbered
		// options (e.g. `2. Yes, and always allow ...` wrapping onto the next
		// line before `3. Yes, and always allow ...`).
		if numbered && first > 1 && softWrapped(prev) {
			j := start - 1
			for steps := 0; steps < 4 && j > 0 && softWrapped(lines[j]); steps++ {
				j--
			}
			if d := digit(lines[j]); d >= 0 && d == first-1 {
				start--
				continue
			}
		}
		// Claude's question box sets its last options apart with a rule
		// ("4. Type something." ── "5. Chat about this"): one menu if the
		// numbers carry on across the break.
		if numbered && prev == "" && start >= 2 {
			j := start - 2
			for j > 0 && wrapped(lines[j]) {
				j--
			}
			if d := digit(lines[j]); d >= 0 && d == first-1 {
				start--
				continue
			}
		}
		// cursor menus: siblings are indented plain lines next to the ❯ line
		if !numbered && strings.TrimSpace(prev) != "" && (cursorRe.MatchString(prev) || strings.HasPrefix(prev, "  ")) &&
			len(strings.TrimSpace(prev)) <= 90 && !strings.HasSuffix(strings.TrimSpace(prev), "?") && !strings.HasSuffix(strings.TrimSpace(prev), "？") {
			start--
			continue
		}
		break
	}
	for numbered && start < end && !numberedRe.MatchString(lines[start]) {
		start++
	}
	// Trailing wrapped continuation lines of the final numbered option
	// (e.g. a wrapped path + "(Persist to settings.json)" below option 3, or
	// indented description lines in a scrolled Codex option window where first > 1).
	if numbered && (first == 1 || end > start) {
		for steps := 0; steps < 3 && end+1 < len(lines); steps++ {
			next := lines[end+1]
			if !softWrapped(next) {
				break
			}
			prevLine := lines[end]
			indented := len(next)-len(strings.TrimLeft(next, " ")) >= 2
			hardWrap := first == 1 && width >= 40 && cells(strings.TrimRight(prevLine, " ")) >= width-16
			if !indented && !hardWrap {
				break
			}
			end++
		}
	}
	// Cursor menus may continue below the ❯ line.
	for !numbered && end+1 < len(lines) && strings.HasPrefix(lines[end+1], "  ") && strings.TrimSpace(lines[end+1]) != "" &&
		!isHintLine(lines[end+1]) && !isIdleBelowLine(lines[end+1]) && !isCodexFreeformPlaceholder(lines[end+1]) {
		end++
	}
	for _, l := range lines[end+1:] {
		if isIdleBelowLine(l) {
			a.idleBelow = true
		}
		if strings.TrimSpace(l) != "" && !isHintLine(l) && !isPressEnterOnlyHint(l) && !isCodexFreeformPlaceholder(l) {
			a.after++
		}
	}

	from := max(0, start-18) // the dialog's top, at a rule or about here
	for _, r := range rules {
		if r.idx <= start {
			from = r.idx
		}
	}
	question := slices.ContainsFunc(lines[from:start], func(l string) bool { return approvalTabLineRe.MatchString(l) || questionTitleRe.MatchString(l) })

	cur := -1
	opts := lines[start : end+1]
	for i, l := range opts {
		if cursorRe.MatchString(l) {
			cur = i
		}
	}
	for i, l := range opts {
		if numbered {
			m := numberedRe.FindStringSubmatch(l)
			if m == nil {
				if n := len(a.Choices); n > 0 && (wrapped(l) || softWrapped(l)) {
					// The terminal wraps a line only when the next word does
					// not fit; a line that would have fit explains the option.
					c, t := &a.Choices[n-1], strings.TrimSpace(l)
					above, next, gap, room := strings.TrimRight(opts[i-1], " "), strings.Fields(t)[0], " ", width
					if question { // its box ends two columns early, and Chinese wraps at any character, with no space there
						room -= 2
						wide := func(r rune) bool { return cells(string(r)) == 2 }
						last, _ := utf8.DecodeLastRuneInString(above)
						_, size := utf8.DecodeRuneInString(next)
						switch at := strings.IndexFunc(next, wide); {
						case at > 0:
							next = next[:at]
						case at == 0 && wide(last):
							next, gap = next[:size], ""
						case at == 0:
							next = next[:size]
						}
					}
					switch {
					case c.Desc != "":
						c.Desc += gap + t
					case wrapped(l) && cells(above)+len(gap)+cells(next) <= room:
						c.Desc = t
					default:
						c.Label += gap + t
					}
				}
				continue
			}
			if m[1] != "" {
				a.cursors++
			}
			a.Choices = append(a.Choices, Choice{Label: m[3], Text: m[2], Current: m[1] != ""})
			continue
		}
		if cursorRe.MatchString(l) {
			a.cursors++
		}
		label := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "❯›>▸●➜→"))
		if label == "" {
			continue
		}
		var keys []string
		if cur >= 0 {
			keys = moveKeys(cur, i)
		} else {
			keys = []string{"enter"}
		}
		a.Choices = append(a.Choices, Choice{Label: label, Keys: keys, Current: i == cur})
	}
	if numbered {
		curChoice := -1
		for i, c := range a.Choices {
			if c.Current {
				curChoice = i
				break
			}
		}
		if curChoice >= 0 {
			for i := range a.Choices {
				a.Choices[i].Keys = moveKeys(curChoice, i)
			}
		}
	}
	// A cursorless screen ending in a pure single-key "Press Enter to continue"
	// hint (such as Claude Code's startup "Security notes:" disclaimer with
	// static numbered notes) must NOT split prose items into digit choices that
	// the terminal ignores; keep the prose as Question and expose one Enter action.
	if a.cursors == 0 && !a.idleBelow && a.after <= maxBelowMenu && isPressEnterOnlyHint(a.Hint) {
		bodyEnd := end + 1
		if hintIdx > end {
			bodyEnd = hintIdx
		}
		a.Question = dialogQuestion(lines, rules, bodyEnd, false)
		a.Choices = []Choice{{Label: "Continue (Enter)", Keys: []string{"enter"}, Current: true}}
		return a
	}
	if len(a.Choices) < 2 || len(a.Choices) > 9 {
		a.Choices = nil
		if !a.idleBelow && a.after <= maxBelowMenu && freeformSubmitHintRe.MatchString(a.Hint) {
			if !numbered {
				if q := dialogQuestion(lines, rules, start, true); strings.TrimSpace(q) != "" {
					a.Freeform = true
					a.Question = q
					return a
				}
			} else if a.Freeform {
				bodyLimit := hintIdx
				if freeformIdx >= 0 && (bodyLimit < 0 || freeformIdx < bodyLimit) {
					bodyLimit = freeformIdx
				}
				if bodyLimit < 0 {
					bodyLimit = end + 1
				}
				if q := dialogQuestion(lines, rules, bodyLimit, false); strings.TrimSpace(q) != "" {
					a.Question = q
					return a
				}
			}
		}
		a.Freeform = false
	}
	a.Question = dialogQuestion(lines, rules, start, true)
	if a.question = question; question {
		a.Question = questionBarRe.ReplaceAllString(a.Question, "$1")
	}
	for i := len(a.Choices) - 1; question && i >= 0; i-- { // text typed there takes its place, so this is the row empty
		if typeRowRe.MatchString(a.Choices[i].Label) {
			a.Choices[i].Act, a.Freeform = askType, true
			break
		}
	}
	a.SignIn = signInMenu(&a)
	if numbered && len(a.Choices) > 0 {
		a.Call = screenCall(screen, a.Choices[0].Label)
		if a.Call != nil {
			for i, c := range a.Choices {
				a.Choices[i] = screenChoice(c)
			}
		}
	}
	return a
}

// approvalID fingerprints the dialog's content: its question and each option's
// number, label and description (where a command or path often sits). The
// cursor, keys and the rest of the screen stay out, so moving the cursor keeps
// the id, and so does the time left before Claude Code answers it itself. It is not an instance id: the same dialog shown again gets the same one.
func approvalID(a Approval) string {
	h := sha256.New()
	h.Write([]byte(a.Title + "\x00" + countdownRe.ReplaceAllString(a.Question, "")))
	for _, c := range a.Choices {
		// Label and Desc joined: a wrapped line may land in either.
		h.Write([]byte("\x00" + c.Text + "\x00" + strings.TrimSpace(c.Label+" "+c.Desc)))
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// cells: how many terminal columns s takes (CJK and full-width take two).
func cells(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x1100 && (r <= 0x115f || (r >= 0x2e80 && r <= 0xa4cf) || (r >= 0xac00 && r <= 0xd7a3) ||
			(r >= 0xf900 && r <= 0xfaff) || (r >= 0xfe30 && r <= 0xfe4f) || (r >= 0xff00 && r <= 0xff60) || (r >= 0xffe0 && r <= 0xffe6)) {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func trimBlank(ls []string) []string {
	for len(ls) > 0 && strings.TrimSpace(ls[0]) == "" {
		ls = ls[1:]
	}
	for len(ls) > 0 && strings.TrimSpace(ls[len(ls)-1]) == "" {
		ls = ls[:len(ls)-1]
	}
	return ls
}

func tailSlice(ls []string, n int) []string {
	if len(ls) > n {
		return ls[len(ls)-n:]
	}
	return ls
}

func tailLines(s string, n int) string {
	var keep []string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimRight(l, " \t")
		if strings.TrimSpace(strings.Trim(l, "─━═│╭╮╰╯")) == "" {
			continue
		}
		keep = append(keep, l)
	}
	return strings.Join(tailSlice(keep, n), "\n")
}

// activityLine is what a working agent says it is doing ("Thinking…",
// "Running tests…"): the bottom of its screen without the input box, the
// key hints and the spinner, which mean nothing outside the terminal. The
// status line's own counters ("42s · ↓ 1.8k tokens") come back as meta, and
// whether they say the model thinks now ("thinking with high effort").
var (
	liveHint      = regexp.MustCompile(`\s*[(（][^()（）]*(esc to (interrupt|cancel)|ctrl\+c)[^()（）]*[)）]`)
	liveParen     = regexp.MustCompile(`\s*[(（]([^()（）]*)[)）]\s*$`)
	liveKey       = regexp.MustCompile(`(?i)\besc\b|ctrl\+|to (interrupt|cancel|expand)`)
	liveDigit     = regexp.MustCompile(`\d`)
	liveBgTerm    = regexp.MustCompile(`\s*·\s*\d+ background terminals? running\b.*$`) // after Codex's counters
	livePhaseWord = regexp.MustCompile(`(?i)^(reasoning|compacting|waiting|streaming|working|running|planning|paused|retrying|evaluating)$|\b(thinking|thought)\b`)
	liveThinks    = regexp.MustCompile(`(?i)\b(thinking|reasoning)\b`)
	liveChrome    = regexp.MustCompile(`(?i)esc to (interrupt|cancel)|shift\+tab|for shortcuts|auto mode|bypass permissions|accept edits|plan mode|ctrl\+[a-z] to |^[❯>›]( |$)|^[⏵▸►»⏎]|⏎ send`)
	liveBullet    = regexp.MustCompile(`^[✻✽✢✶✳✺✹✸✷·*•◐◓◑◒◔◕○●⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏⣾⣽⣻⢿⡿⣟⣯⣷]+\s*`)
	liveSpinner   = regexp.MustCompile(`^[✻✽✢✶✳✺✹✸✷·*◐◓◑◒◔◕⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏⣾⣽⣻⢿⡿⣟⣯⣷]`) // animated: a status line
)

func activityLine(screen string) (text, meta string, thinks bool) {
	var keep []string
	status, statusMeta := "", ""
	for _, l := range strings.Split(screen, "\n") {
		if isBoxTop(l) {
			continue
		}
		l = strings.TrimSpace(strings.Trim(strings.TrimSpace(l), "│┃|"))
		hinted := liveHint.MatchString(l)
		m, th := "", false
		if liveSpinner.MatchString(l) || hinted {
			l, m, th = splitCounters(liveBgTerm.ReplaceAllString(l, ""))
		}
		l = strings.TrimSpace(liveHint.ReplaceAllString(l, ""))
		if l == "" || strings.Trim(l, "─━═╭╮╰╯ ") == "" || liveChrome.MatchString(l) {
			continue
		}
		spun := liveSpinner.MatchString(l)
		l = strings.TrimSpace(liveBullet.ReplaceAllString(l, ""))
		if hinted || spun {
			status, statusMeta, thinks = l, m, th // the agent's own status line wins
		}
		keep = append(keep, l)
	}
	if status != "" {
		return status, statusMeta, thinks
	}
	return strings.Join(tailSlice(keep, 2), "\n"), "", false
}

// splitCounters takes a status line's closing parenthetical apart:
// "Thinking… (42s · ↓ 1.8k tokens · esc to interrupt)" is "Thinking…" with
// "42s · ↓ 1.8k tokens"; key hints and phase words like "thinking with high
// effort" are stripped when paired with numeric counters so the footer format never
// jumps between single-line parenthetical and split left/right layouts. thinks:
// they say the model thinks now.
func splitCounters(l string) (text, meta string, thinks bool) {
	m := liveParen.FindStringSubmatchIndex(l)
	if m == nil {
		return l, "", false
	}
	var counters []string
	hasPhaseWord := false
	for _, p := range strings.FieldsFunc(l[m[2]:m[3]], func(r rune) bool { return r == '·' || r == '•' }) {
		p = strings.TrimSpace(p)
		switch {
		case p == "" || liveKey.MatchString(p):
		case liveDigit.MatchString(p):
			counters = append(counters, p)
		case livePhaseWord.MatchString(p):
			hasPhaseWord = true
			thinks = thinks || liveThinks.MatchString(p)
		default:
			return l, "", false // words, not counters: leave the line as it is
		}
	}
	if len(counters) == 0 && hasPhaseWord {
		return l, "", thinks
	}
	return strings.TrimSpace(l[:m[0]]), strings.Join(counters, " · "), thinks
}

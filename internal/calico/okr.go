package calico

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Read-only parser for optional memory/okr.md (and archive memory/okr-done.md).
// Supports standard Markdown checkboxes (- [x] / - [~] / - [ ]) as well as
// backtick-wrapped checkboxes (- `[x]` / - `[~]` / - `[ ]`) grouped under
// ## Objectives, plus fallback ## Section + trigger bullets for plain plan notes.

const okrMaxReadBytes = 256 << 10

type notebookPlan struct {
	ID            string `json:"id"`
	Objective     string `json:"objective,omitempty"`
	Title         string `json:"title"`
	Detail        string `json:"detail,omitempty"`
	Trigger       string `json:"trigger,omitempty"`
	TriggerDetail string `json:"trigger_detail,omitempty"`
	Status        string `json:"status"` // "todo" | "doing" | "done"
	State         string `json:"state"`  // "ready" | "confirm" | "waiting" | "doing" | "done"
	Line          int    `json:"line,omitempty"`
	FilePath      string `json:"file_path,omitempty"`
}

type notebookOKRObj struct {
	ID    string         `json:"id"`
	Title string         `json:"title"`
	Line  int            `json:"line,omitempty"`
	Items []notebookPlan `json:"items"`
}

type notebookOKRCounts struct {
	Todo  int `json:"todo"`
	Doing int `json:"doing"`
	Done  int `json:"done"`
	Ready int `json:"ready"`
	Total int `json:"total"`
}

type notebookOKR struct {
	Exists       bool              `json:"exists"`
	Path         string            `json:"path,omitempty"`
	FilePath     string            `json:"file_path,omitempty"`
	DoneExists   bool              `json:"done_exists,omitempty"`
	DonePath     string            `json:"done_path,omitempty"`
	DoneFilePath string            `json:"done_file_path,omitempty"`
	UpdatedAt    time.Time         `json:"updated_at,omitempty"`
	Title        string            `json:"title,omitempty"`
	Summary      string            `json:"summary,omitempty"`
	Objectives   []notebookOKRObj  `json:"objectives,omitempty"`
	Counts       notebookOKRCounts `json:"counts"`
}

var (
	okrCheckLineRe  = regexp.MustCompile(`^\s*[-*+]\s+` + "`?" + `\[([ xX~/])\]` + "`?" + `\s+(.+)$`)
	okrBoldLeadRe   = regexp.MustCompile(`^\*\*(.+?)\*\*(?:\s*[:：—–-]\s*(.*)|\s+(.*))?$`)
	okrTriggerRe    = regexp.MustCompile(`(?i)(?:^|[\s（(，,;；])(?:触发\s*[=＝:：]|trigger\s*[=＝:：]|when\s*[:：]|after\s*[:：])\s*(.+)$`)
	okrBulletMetaRe = regexp.MustCompile(`^\s*[-*+]\s+(?:\*{1,2})?(触发|trigger|原因|why|说明|note|状态|status)(?:\*{1,2})?\s*[=＝:：]\s*(.+)$`)
)

func okrRuneClip(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return strings.TrimRight(s[:i], " \t，,、;；:：-—–") + "…"
		}
		n++
	}
	return s
}

func splitOKRTitleDetail(raw string) (title, detail string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	if m := okrBoldLeadRe.FindStringSubmatch(raw); len(m) == 4 {
		t := stripMarkdownInline(m[1])
		rest := strings.TrimSpace(m[2])
		if rest == "" {
			rest = strings.TrimSpace(m[3])
		}
		d := stripMarkdownInline(rest)
		if t != "" {
			return okrRuneClip(t, 72), okrRuneClip(d, 160)
		}
	}
	// Find first separator outside inline code spans and URL schemes.
	inCode := false
	runes := []rune(raw)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == '`' {
			inCode = !inCode
			continue
		}
		if inCode {
			continue
		}
		if r == '：' {
			t := stripMarkdownInline(string(runes[:i]))
			d := stripMarkdownInline(string(runes[i+1:]))
			if t != "" {
				return okrRuneClip(t, 72), okrRuneClip(d, 160)
			}
		}
		if r == ':' && i+1 < len(runes) && runes[i+1] == ' ' {
			t := stripMarkdownInline(string(runes[:i]))
			d := stripMarkdownInline(string(runes[i+2:]))
			if t != "" {
				return okrRuneClip(t, 72), okrRuneClip(d, 160)
			}
		}
		if (r == '—' || r == '–') && i > 0 && runes[i-1] == ' ' {
			t := stripMarkdownInline(string(runes[:i]))
			d := stripMarkdownInline(string(runes[i+1:]))
			if t != "" {
				return okrRuneClip(t, 72), okrRuneClip(d, 160)
			}
		}
	}
	return okrRuneClip(stripMarkdownInline(raw), 72), ""
}

func extractOKRTrigger(detail string) (shortTrigger, fullTrigger string) {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return "", ""
	}
	m := okrTriggerRe.FindStringSubmatch(detail)
	if len(m) < 2 {
		return "", ""
	}
	full := strings.TrimSpace(strings.TrimRight(m[1], "。."))
	if full == "" {
		return "", ""
	}
	return shortenOKRTrigger(full), okrRuneClip(full, 140)
}

func shortenOKRTrigger(full string) string {
	s := strings.TrimSpace(full)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	if okrLooksReady(low) {
		// Preserve concise ready phrase if it starts with a short label, otherwise use standard short cue.
		if strings.HasPrefix(s, "条件已就绪") || strings.HasPrefix(s, "已就绪") {
			return "条件已就绪"
		}
		if strings.HasPrefix(low, "ready") {
			return "Ready"
		}
	}
	// Trim trailing parenthetical explanation or secondary clauses for compact single-line display.
	for _, sep := range []string{"（", "(", "；", ";", "。", ". "} {
		if idx := strings.Index(s, sep); idx > 0 {
			cand := strings.TrimSpace(s[:idx])
			if utf8.RuneCountInString(cand) >= 2 {
				s = cand
				break
			}
		}
	}
	return okrRuneClip(s, 18)
}

func okrLooksReady(low string) bool {
	if low == "" {
		return false
	}
	for _, neg := range []string{"未就绪", "尚未就绪", "还没就绪", "不就绪", "not ready", "isn't ready", "isnt ready"} {
		if strings.Contains(low, neg) {
			return false
		}
	}
	for _, kw := range []string{"条件已就绪", "已就绪", "可启动", "可开干", "trigger met", "now met", "ready to start", "ready"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func okrLooksConfirm(low string) bool {
	if low == "" {
		return false
	}
	for _, kw := range []string{"待确认", "待拍板", "确认后", "拍板", "need confirm", "needs confirm", "to confirm", "awaiting confirmation", "need decision", "tbd"} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

func classifyOKRPlanState(status, triggerDetail, detail string) string {
	switch status {
	case "done":
		return "done"
	case "doing":
		return "doing"
	}
	probe := strings.ToLower(strings.TrimSpace(triggerDetail))
	if probe == "" {
		probe = strings.ToLower(strings.TrimSpace(detail))
	}
	if okrLooksReady(probe) {
		return "ready"
	}
	if okrLooksConfirm(probe) {
		return "confirm"
	}
	return "waiting"
}

func parseOKRMarkdown(raw, filePath string) (title, summary string, objectives []notebookOKRObj, plans []notebookPlan, counts notebookOKRCounts) {
	text := strings.TrimPrefix(raw, "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")

	type rawSection struct {
		title   string
		line    int
		items   []notebookPlan
		trigger string
		detail  string
	}
	var sections []*rawSection
	var cur *rawSection
	inFence := false
	seenHeading := false
	itemSeq := 0

	ensureSection := func(hTitle string, lineNum int) *rawSection {
		s := &rawSection{title: hTitle, line: lineNum}
		sections = append(sections, s)
		cur = s
		return s
	}

	for idx, l := range lines {
		lineNum := idx + 1
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || t == "" || strings.HasPrefix(t, "<!--") || memRuleOnlyRe.MatchString(t) {
			continue
		}
		if strings.HasPrefix(t, "# ") && !seenHeading && title == "" {
			title = okrRuneClip(stripMarkdownInline(strings.TrimSpace(strings.TrimPrefix(t, "# "))), 80)
			continue
		}
		if strings.HasPrefix(t, ">") && !seenHeading && summary == "" {
			q := stripMarkdownInline(strings.TrimSpace(strings.TrimLeft(t, "> ")))
			if q != "" {
				summary = okrRuneClip(q, 140)
			}
			continue
		}
		if strings.HasPrefix(t, "## ") || strings.HasPrefix(t, "### ") {
			h := stripMarkdownInline(strings.TrimLeft(t, "# "))
			if h != "" {
				seenHeading = true
				ensureSection(okrRuneClip(h, 72), lineNum)
			}
			continue
		}

		if m := okrCheckLineRe.FindStringSubmatch(l); len(m) == 3 {
			if cur == nil {
				ensureSection("", lineNum)
			}
			mark := strings.ToLower(m[1])
			status := "todo"
			switch mark {
			case "x":
				status = "done"
			case "~", "/":
				status = "doing"
			default:
				status = "todo"
			}
			itemTitle, itemDetail := splitOKRTitleDetail(m[2])
			if itemTitle == "" {
				continue
			}
			trigShort, trigFull := extractOKRTrigger(itemDetail)
			if trigShort == "" {
				trigShort, trigFull = extractOKRTrigger(itemTitle)
			}
			state := classifyOKRPlanState(status, trigFull, itemDetail)
			if status == "todo" && state == "ready" && trigShort == "" {
				trigShort = "条件已就绪"
			}
			itemSeq++
			cur.items = append(cur.items, notebookPlan{
				ID:            fmt.Sprintf("okr-%d", itemSeq),
				Objective:     cur.title,
				Title:         itemTitle,
				Detail:        itemDetail,
				Trigger:       trigShort,
				TriggerDetail: trigFull,
				Status:        status,
				State:         state,
				Line:          lineNum,
				FilePath:      filePath,
			})
			continue
		}

		// Fallback for plain plan sections (`## Plan Title` + `- 触发：...` without checkboxes).
		if cur != nil && cur.title != "" && len(cur.items) == 0 {
			if m := okrBulletMetaRe.FindStringSubmatch(l); len(m) == 3 {
				k := strings.ToLower(strings.TrimSpace(m[1]))
				val := stripMarkdownInline(m[2])
				if val == "" {
					continue
				}
				switch k {
				case "触发", "trigger":
					if cur.trigger == "" {
						cur.trigger = val
					}
				case "原因", "why", "说明", "note", "状态", "status":
					if cur.detail == "" {
						cur.detail = val
					}
				}
			}
		}
	}

	var readyPlans, todoPlans, doingPlans, donePlans []notebookPlan
	objSeq := 0
	for _, sec := range sections {
		items := sec.items
		if len(items) == 0 && sec.title != "" && sec.trigger != "" {
			itemSeq++
			trigFull := okrRuneClip(sec.trigger, 140)
			trigShort := shortenOKRTrigger(trigFull)
			st := classifyOKRPlanState("todo", trigFull, sec.detail)
			items = []notebookPlan{{
				ID:            fmt.Sprintf("okr-%d", itemSeq),
				Title:         sec.title,
				Detail:        okrRuneClip(sec.detail, 160),
				Trigger:       trigShort,
				TriggerDetail: trigFull,
				Status:        "todo",
				State:         st,
				Line:          sec.line,
				FilePath:      filePath,
			}}
		}
		if len(items) == 0 {
			continue
		}
		// Order items within each objective: [~] doing -> [ ] ready -> [ ] confirm/waiting -> [x] done,
		// preserving original document order within each bucket.
		var objDoing, objReady, objTodo, objDone []notebookPlan
		for _, it := range items {
			counts.Total++
			switch it.Status {
			case "done":
				counts.Done++
				objDone = append(objDone, it)
				donePlans = append(donePlans, it)
			case "doing":
				counts.Doing++
				objDoing = append(objDoing, it)
				doingPlans = append(doingPlans, it)
			default:
				counts.Todo++
				if it.State == "ready" {
					counts.Ready++
					objReady = append(objReady, it)
					readyPlans = append(readyPlans, it)
				} else {
					objTodo = append(objTodo, it)
					todoPlans = append(todoPlans, it)
				}
			}
		}
		ordered := make([]notebookPlan, 0, len(items))
		ordered = append(ordered, objDoing...)
		ordered = append(ordered, objReady...)
		ordered = append(ordered, objTodo...)
		ordered = append(ordered, objDone...)
		objSeq++
		objectives = append(objectives, notebookOKRObj{
			ID:    fmt.Sprintf("obj-%d", objSeq),
			Title: sec.title,
			Line:  sec.line,
			Items: ordered,
		})
	}

	plans = make([]notebookPlan, 0, len(doingPlans)+len(readyPlans)+len(todoPlans)+len(donePlans))
	plans = append(plans, doingPlans...)
	plans = append(plans, readyPlans...)
	plans = append(plans, todoPlans...)
	plans = append(plans, donePlans...)
	return title, summary, objectives, plans, counts
}

func (s *Server) readNotebookOKR(memDir string) ([]notebookPlan, *notebookOKR) {
	okr := &notebookOKR{
		Path:     "okr.md",
		DonePath: "okr-done.md",
	}
	if memDir == "" {
		return []notebookPlan{}, okr
	}
	donePath := filepath.Join(memDir, "okr-done.md")
	if pathWithinDir(memDir, donePath) {
		if fi, err := os.Stat(donePath); err == nil && !fi.IsDir() {
			okr.DoneExists = true
			absDone := donePath
			if abs, err := filepath.Abs(donePath); err == nil {
				absDone = abs
			}
			okr.DoneFilePath = s.tilde(filepath.ToSlash(absDone))
		}
	}

	okrPath := filepath.Join(memDir, "okr.md")
	if !pathWithinDir(memDir, okrPath) {
		return []notebookPlan{}, okr
	}
	fi, err := os.Stat(okrPath)
	if err != nil || fi.IsDir() {
		return []notebookPlan{}, okr
	}
	f, err := os.Open(okrPath)
	if err != nil {
		return []notebookPlan{}, okr
	}
	rawBytes, readErr := io.ReadAll(io.LimitReader(f, okrMaxReadBytes))
	f.Close()
	if readErr != nil {
		return []notebookPlan{}, okr
	}

	absOKR := okrPath
	if abs, err := filepath.Abs(okrPath); err == nil {
		absOKR = abs
	}
	dispPath := s.tilde(filepath.ToSlash(absOKR))
	title, summary, objectives, plans, counts := parseOKRMarkdown(string(rawBytes), dispPath)

	okr.Exists = true
	okr.FilePath = dispPath
	okr.UpdatedAt = fi.ModTime()
	okr.Title = title
	okr.Summary = summary
	okr.Objectives = objectives
	okr.Counts = counts
	if plans == nil {
		plans = []notebookPlan{}
	}
	return plans, okr
}

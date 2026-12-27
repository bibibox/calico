package calico

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Read-only notebook aggregation for the top-right floating white-paper card.
// Directly reads existing memory/tasks/*.md, today's deliverables from chat
// entries (--file or mentioned file paths), and upcoming enabled timers with
// zero extra state machine.

type notebookTaskWorker struct {
	Name   string `json:"name"`
	Label  string `json:"label,omitempty"`
	Status string `json:"status,omitempty"`
}

type notebookTaskPhase struct {
	Text   string `json:"text"`
	Status string `json:"status"` // done | doing | todo
}

type notebookTask struct {
	ID                 string               `json:"id"`
	Kind               string               `json:"kind,omitempty"` // task | ad_hoc
	AdHoc              bool                 `json:"ad_hoc,omitempty"`
	Title              string               `json:"title"`
	Note               string               `json:"note,omitempty"`
	Tone               string               `json:"tone"` // active | attn | idle
	Worker             string               `json:"worker,omitempty"`
	Workers            []notebookTaskWorker `json:"workers,omitempty"`
	Phases             []notebookTaskPhase  `json:"phases,omitempty"`
	ProgressDone       int                  `json:"progress_done,omitempty"`
	ProgressInProgress int                  `json:"progress_in_progress,omitempty"`
	ProgressTotal      int                  `json:"progress_total,omitempty"`
	EntryID            string               `json:"entry_id,omitempty"`
	Topic              string               `json:"topic,omitempty"`
	Path               string               `json:"path,omitempty"`
	FilePath           string               `json:"file_path,omitempty"`
	UpdatedAt          time.Time            `json:"updated_at,omitempty"`
}

type notebookArtifact struct {
	Path    string    `json:"path"`
	Name    string    `json:"name"`
	Title   string    `json:"title"`
	Ext     string    `json:"ext"`
	EntryID string    `json:"entry_id,omitempty"`
	At      time.Time `json:"at,omitempty"`
}

type notebookTimer struct {
	ID      string    `json:"id"`
	Spec    string    `json:"spec"`
	Text    string    `json:"text"`
	NextRun time.Time `json:"next_run"`
	Target  string    `json:"target,omitempty"`
	Owner   string    `json:"owner,omitempty"`
}

type notebookView struct {
	Date         string             `json:"date"`
	Tasks        []notebookTask     `json:"tasks"`
	Plans        []notebookPlan     `json:"plans"`
	OKR          *notebookOKR       `json:"okr,omitempty"`
	Artifacts    []notebookArtifact `json:"artifacts"`
	Timers       []notebookTimer    `json:"timers"`
	PinnedTopics []string           `json:"pinned_topics"`
}

var (
	nbFilePathRe      = regexp.MustCompile(`(?:^|[\s（(【\[「『"'` + "`" + `,:;：；、])((?:~/|/[A-Za-z0-9._-]+/)[A-Za-z0-9._/@+\-\x{4e00}-\x{9fff}]+\.(?:html?|csv|tsv|md|markdown|mdx|pdf|json|ya?ml|txt|svg|png|jpe?g|webp|xlsx|docx|py|go|tsx?|jsx?|sql|sh))(?::\d+(?:-\d+)?)?`)
	nbHTMLTitleRe     = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	nbCheckPrefix     = regexp.MustCompile(`^\s*(?:[-*+]\s*` + "`?" + `\[[ xX~/]\]` + "`?" + `\s*|[-*+•>]\s*|\d+[.)]\s+)`)
	nbCheckedLine     = regexp.MustCompile(`^\s*[-*+]\s*` + "`?" + `\[[xX]\]` + "`?" + `\s*`)
	nbFieldLineRe     = regexp.MustCompile(`^\s*(?:\*{1,2}|_{1,2})?([A-Za-z][A-Za-z0-9 _/-]{0,24}|[\p{Han}]{1,8})(?:\*{1,2}|_{1,2})?\s*[:：]\s*(.*)$`)
	nbWordBoundRe     = regexp.MustCompile(`[^\p{L}\p{N}_-]+`)
	nbURLStripRe      = regexp.MustCompile(`https?://\S+`)
	nbInlineTopicRe   = regexp.MustCompile("(?i)(?:话题|topic)\\s*(?:[:：]\\s*)?(?:`([^`\\n]+)`|「([^」\\n]+)」|“([^”\\n]+)”|\"([^\"\\n]+)\")")
	nbInlineZhTopicRe = regexp.MustCompile(`话题\s*[:：]\s*([^，,。；;）)\n]+)`)
	nbInlineStripper  = strings.NewReplacer("**", "", "__", "", "`", "", "~~", "")
)

func isCalicoInternalArtifactPath(p, dataDir string) bool {
	p = strings.TrimSpace(p)
	dataDir = strings.TrimSpace(dataDir)
	if p == "" || dataDir == "" {
		return false
	}
	lowP := strings.ToLower(filepath.ToSlash(filepath.Clean(p)))
	lowDir := strings.ToLower(strings.TrimRight(filepath.ToSlash(filepath.Clean(dataDir)), "/"))
	if lowDir == "" {
		return false
	}
	for _, sub := range []string{"/uploads/", "/images/", "/router/memory/", "/router/dreams/"} {
		if strings.HasPrefix(lowP, lowDir+sub) {
			return true
		}
	}
	return false
}

func isIgnoredNotebookArtifact(p string) bool {
	low := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"))
	if low == "" || strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		return true
	}
	if strings.Contains(low, "/.calico/uploads/") || strings.Contains(low, "/.calico/images/") ||
		strings.Contains(low, "/.calico/router/memory/") || strings.Contains(low, "/.calico/router/dreams/") {
		return true
	}
	if isCalicoInternalArtifactPath(p, calicoDir()) {
		return true
	}
	if strings.HasPrefix(low, "/api/") || strings.HasPrefix(low, "/hooks/") {
		return true
	}
	return false
}

func trimLeadingDecorEmoji(s string) string {
	s = strings.TrimSpace(s)
	for s != "" {
		r, sz := utf8.DecodeRuneInString(s)
		if r == utf8.RuneError {
			break
		}
		isDecor := (r >= 0x1F300 && r <= 0x1FAFF) || // pictographs, transport, symbols, supplemental
			(r >= 0x2600 && r <= 0x27BF) || // misc symbols & dingbats (✅ ⚠️ ✨ etc.)
			(r >= 0x23E9 && r <= 0x23FA) || // media/clock symbols (⏳ ⏩ etc.)
			r == 0x25B6 || r == 0x25C0 || r == 0x2139 || // play / info
			r == 0xFE0F || r == 0xFE0E || r == 0x200D // variation selectors & ZWJ
		if !isDecor && !unicode.IsSpace(r) {
			break
		}
		s = s[sz:]
	}
	return strings.TrimSpace(s)
}

func stripMarkdownInline(s string) string {
	if strings.Contains(s, "](") {
		s = pendingLinkRe.ReplaceAllString(s, "$1")
	}
	s = nbInlineStripper.Replace(s)
	return trimLeadingDecorEmoji(oneLine(s))
}

func isTaskMetaFieldKey(k string) bool {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "thread", "topic", "worker", "workers", "timer", "timers", "session", "branch", "worktree", "repo", "path", "id", "created", "updated", "owner", "machine", "线程", "话题", "定时器", "分支", "仓库", "路径":
		return true
	}
	return false
}

func taskFieldRank(k string) int {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "status", "stage", "phase", "current", "状态", "阶段", "当前", "当前阶段", "当前状态", "现状", "进展", "当前进展", "进行中", "进度":
		return 1
	case "next", "next step", "next steps", "下一步", "下步", "后续", "待办", "待处理", "blocked", "阻塞", "卡点":
		return 2
	case "goal", "objective", "purpose", "目标", "目的", "摘要", "summary", "说明", "背景":
		return 3
	case "done", "已完成", "完成":
		return 4
	}
	return 0
}

const maxNotebookTaskPhases = 4

type parsedTaskMarkdown struct {
	Title              string
	Note               string
	TopicHint          string
	EntryRefs          []string
	TriggerRefs        []string
	Phases             []notebookTaskPhase
	ProgressDone       int
	ProgressInProgress int
	ProgressTotal      int
}

func containsASCIIFold(s, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 || len(s) < n {
		return false
	}
	for i := 0; i <= len(s)-n; i++ {
		matched := true
		for j := 0; j < n; j++ {
			c := s[i+j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func isDigitsRef(tok string, prefix byte) bool {
	if len(tok) < 2 || tok[0] != prefix {
		return false
	}
	for i := 1; i < len(tok); i++ {
		if tok[i] < '0' || tok[i] > '9' {
			return false
		}
	}
	return true
}

func isWordTokenRune(r rune) bool {
	if r < utf8.RuneSelf {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
	}
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}

// forEachWordToken yields each non-empty token separated by nbWordBoundRe
// ([^\p{L}\p{N}_-]+) without invoking the regexp engine or allocating slices.
func forEachWordToken(s string, fn func(tok string) bool) {
	i := 0
	for i < len(s) {
		for i < len(s) {
			b := s[i]
			if b < utf8.RuneSelf {
				if isWordTokenRune(rune(b)) {
					break
				}
				i++
				continue
			}
			r, sz := utf8.DecodeRuneInString(s[i:])
			if isWordTokenRune(r) {
				break
			}
			i += sz
		}
		if i >= len(s) {
			break
		}
		start := i
		for i < len(s) {
			b := s[i]
			if b < utf8.RuneSelf {
				if !isWordTokenRune(rune(b)) {
					break
				}
				i++
				continue
			}
			r, sz := utf8.DecodeRuneInString(s[i:])
			if !isWordTokenRune(r) {
				break
			}
			i += sz
		}
		if !fn(s[start:i]) {
			return
		}
	}
}

func collectWordTokens(s string, dst map[string]struct{}) {
	forEachWordToken(s, func(tok string) bool {
		dst[tok] = struct{}{}
		return true
	})
}

func isNotebookInactiveWorker(wk *Worker) bool {
	return wk == nil || wk.Ended || wk.Stopped || wk.Status == "gone" || wk.Status == "stopped"
}

func extractTaskInlineTopic(line string) string {
	if !strings.Contains(line, "话题") && !containsASCIIFold(line, "topic") {
		return ""
	}
	if m := nbInlineTopicRe.FindStringSubmatch(line); len(m) == 5 {
		for i := 1; i < len(m); i++ {
			if tp := cleanTopic(stripMarkdownInline(m[i])); tp != "" {
				return tp
			}
		}
	}
	if m := nbInlineZhTopicRe.FindStringSubmatch(line); len(m) == 2 {
		if tp := cleanTopic(stripMarkdownInline(m[1])); tp != "" {
			return tp
		}
	}
	return ""
}

func parseTaskMarkdownDetail(stem, raw string) parsedTaskMarkdown {
	text := strings.TrimPrefix(raw, "\uFEFF")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	inFence := false
	bestRank := 99
	bestNote := ""
	pendingRank := 0
	sectionRank := 0
	fallbackDoing := ""
	fallbackUnchecked := ""
	fallbackAny := ""
	seenEntryRef := map[string]bool{}
	seenTriggerRef := map[string]bool{}
	var out parsedTaskMarkdown

	consider := func(rank int, val string) {
		val = stripMarkdownInline(val)
		if val == "" {
			return
		}
		if rank < bestRank {
			bestRank = rank
			bestNote = val
		}
	}

	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || trimmed == "" || strings.HasPrefix(trimmed, "---") {
			continue
		}
		refLine := trimmed
		if strings.Contains(trimmed, "http://") || strings.Contains(trimmed, "https://") {
			refLine = nbURLStripRe.ReplaceAllString(trimmed, " ")
		}
		forEachWordToken(refLine, func(tok string) bool {
			if isDigitsRef(tok, 'e') && !seenEntryRef[tok] {
				seenEntryRef[tok] = true
				out.EntryRefs = append(out.EntryRefs, tok)
			} else if isDigitsRef(tok, 't') && !seenTriggerRef[tok] {
				seenTriggerRef[tok] = true
				out.TriggerRefs = append(out.TriggerRefs, tok)
			}
			return true
		})
		if out.TopicHint == "" {
			if tp := extractTaskInlineTopic(trimmed); tp != "" {
				out.TopicHint = tp
			}
		}
		if strings.HasPrefix(trimmed, "#") {
			pendingRank = 0
			h := stripMarkdownInline(strings.TrimLeft(trimmed, "# "))
			if out.Title == "" && h != "" {
				out.Title = clip(h, 64)
				sectionRank = 0
			} else if h != "" {
				sectionRank = taskFieldRank(h)
			} else {
				sectionRank = 0
			}
			continue
		}

		// Track okr.md-compatible checkboxes (- [x] / - [~] / - [/] / - [ ], incl. backtick-wrapped).
		if strings.ContainsRune(l, '[') {
			if cm := okrCheckLineRe.FindStringSubmatch(l); len(cm) == 3 {
				pendingRank = 0
				out.ProgressTotal++
				mark := strings.ToLower(cm[1])
				itemText := stripMarkdownInline(cm[2])
				phaseStatus := "todo"
				switch mark {
				case "x":
					out.ProgressDone++
					phaseStatus = "done"
				case "~", "/":
					out.ProgressInProgress++
					phaseStatus = "doing"
					if itemText != "" {
						if sectionRank > 0 {
							consider(sectionRank, itemText)
							sectionRank = 0
						}
						if fallbackDoing == "" {
							fallbackDoing = itemText
						}
						if fallbackUnchecked == "" {
							fallbackUnchecked = itemText
						}
					}
				default:
					if itemText != "" {
						if sectionRank > 0 {
							consider(sectionRank, itemText)
							sectionRank = 0
						}
						if fallbackUnchecked == "" {
							fallbackUnchecked = itemText
						}
					}
				}
				if itemText != "" && len(out.Phases) < maxNotebookTaskPhases {
					out.Phases = append(out.Phases, notebookTaskPhase{
						Text:   clip(itemText, 72),
						Status: phaseStatus,
					})
				}
				if itemText != "" && fallbackAny == "" {
					fallbackAny = itemText
				}
				continue
			}
		}

		// Indented continuation under an empty labeled field like "- **Goal**:\n  1. ..."
		isIndented := strings.HasPrefix(l, "  ") || strings.HasPrefix(l, "\t")
		if isIndented && pendingRank > 0 {
			val := nbCheckPrefix.ReplaceAllString(trimmed, "")
			consider(pendingRank, val)
			pendingRank = 0
			continue
		}
		pendingRank = 0

		isChecked := strings.ContainsRune(l, '[') && nbCheckedLine.MatchString(l)
		unbulleted := trimmed
		if b0 := trimmed[0]; b0 == '-' || b0 == '*' || b0 == '+' || b0 == '>' || (b0 >= '0' && b0 <= '9') || strings.HasPrefix(trimmed, "•") {
			unbulleted = nbCheckPrefix.ReplaceAllString(trimmed, "")
		}
		if strings.ContainsAny(unbulleted, ":：") {
			if m := nbFieldLineRe.FindStringSubmatch(unbulleted); len(m) == 3 {
				key, val := m[1], strings.TrimSpace(m[2])
				if isTaskMetaFieldKey(key) {
					lowKey := strings.ToLower(strings.TrimSpace(key))
					if out.TopicHint == "" && (lowKey == "topic" || lowKey == "话题") && val != "" {
						if cut, _, ok := strings.Cut(val, " · "); ok {
							val = cut
						}
						if tp := cleanTopic(stripMarkdownInline(val)); tp != "" {
							out.TopicHint = tp
						}
					}
					continue
				}
				if rk := taskFieldRank(key); rk > 0 {
					if val != "" {
						consider(rk, val)
					} else {
						pendingRank = rk
					}
					continue
				}
			}
		}

		if sectionRank == 0 && fallbackUnchecked != "" && fallbackAny != "" {
			continue
		}
		clean := stripMarkdownInline(unbulleted)
		if clean == "" {
			continue
		}
		if sectionRank > 0 && !isChecked {
			consider(sectionRank, clean)
			sectionRank = 0
		}
		if !isChecked && fallbackUnchecked == "" {
			fallbackUnchecked = clean
		}
		if fallbackAny == "" {
			fallbackAny = clean
		}
	}

	if bestNote != "" {
		out.Note = clip(bestNote, 140)
	} else if fallbackDoing != "" {
		out.Note = clip(fallbackDoing, 140)
	} else if fallbackUnchecked != "" {
		out.Note = clip(fallbackUnchecked, 140)
	} else if fallbackAny != "" {
		out.Note = clip(fallbackAny, 140)
	}

	if out.Title == "" {
		t := strings.ReplaceAll(stem, "-", " ")
		t = strings.ReplaceAll(t, "_", " ")
		t = strings.TrimSpace(t)
		if t == "" {
			t = stem
		}
		out.Title = t
	}
	return out
}

func parseTaskMarkdown(stem, raw string) (title, note string) {
	p := parseTaskMarkdownDetail(stem, raw)
	return p.Title, p.Note
}

func notebookWorkerPriority(status string) int {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "blocked", "error":
		return 0
	case "working", "starting", "waiting", "retrying":
		return 1
	default:
		return 2
	}
}

func peekArtifactTitle(localPath, ext, fallbackName string) string {
	ext = strings.ToLower(ext)
	if localPath != "" && (ext == "html" || ext == "htm" || ext == "md" || ext == "markdown") {
		if f, err := os.Open(localPath); err == nil {
			buf, _ := io.ReadAll(io.LimitReader(f, 4096))
			f.Close()
			s := string(buf)
			if ext == "html" || ext == "htm" {
				if m := nbHTMLTitleRe.FindStringSubmatch(s); len(m) == 2 {
					t := strings.TrimSpace(oneLine(html.UnescapeString(m[1])))
					if t != "" {
						return clip(t, 64)
					}
				}
			} else {
				for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
					t := strings.TrimSpace(line)
					if strings.HasPrefix(t, "#") {
						h := stripMarkdownInline(strings.TrimLeft(t, "# "))
						if h != "" {
							return clip(h, 64)
						}
					}
				}
			}
		}
	}
	return fallbackName
}

func textMentionsToken(haystack, token string) bool {
	if haystack == "" || token == "" {
		return false
	}
	found := false
	forEachWordToken(haystack, func(part string) bool {
		if part == token {
			found = true
			return false
		}
		return true
	})
	return found
}

// memoryTasksDirSig returns a lightweight fingerprint of memory/tasks/*.md
// combining the visible task file count with a short hash of the latest mtime
// and per-file (name, mtime, size) metadata so /api/super snapshots notice
// background task file creations, edits, splits, or removals.
func memoryTasksDirSig(memDir string) string {
	if strings.TrimSpace(memDir) == "" {
		return ""
	}
	tasksDir := filepath.Join(memDir, "tasks")
	entries, err := os.ReadDir(tasksDir)
	if err != nil || len(entries) == 0 {
		return ""
	}
	h := sha256.New()
	count := 0
	var latestMod int64
	for _, de := range entries {
		name := de.Name()
		if de.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".md") || isTasksIndexName(name) {
			continue
		}
		fi, err := de.Info()
		if err != nil {
			continue
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			full := filepath.Join(tasksDir, name)
			if !pathWithinDir(tasksDir, full) {
				continue
			}
			fi, err = os.Stat(full)
			if err != nil || fi.IsDir() {
				continue
			}
		}
		count++
		modNano := fi.ModTime().UnixNano()
		if modNano > latestMod {
			latestMod = modNano
		}
		_, _ = io.WriteString(h, name)
		_, _ = io.WriteString(h, "\x00")
		_, _ = io.WriteString(h, strconv.FormatInt(modNano, 10))
		_, _ = io.WriteString(h, "\x00")
		_, _ = io.WriteString(h, strconv.FormatInt(fi.Size(), 10))
		_, _ = io.WriteString(h, "\n")
	}
	if count == 0 {
		return ""
	}
	_, _ = io.WriteString(h, strconv.Itoa(count))
	_, _ = io.WriteString(h, ":")
	_, _ = io.WriteString(h, strconv.FormatInt(latestMod, 10))
	sum := h.Sum(nil)
	return fmt.Sprintf("%d:%s", count, hex.EncodeToString(sum[:6]))
}

func notebookRefIDNum(id string) int {
	if len(id) < 2 {
		return 0
	}
	n, err := strconv.Atoi(id[1:])
	if err != nil {
		return 0
	}
	return n
}

func notebookWorkerActivityTime(wk *Worker) time.Time {
	if wk == nil {
		return time.Time{}
	}
	best := wk.CreatedAt
	if wk.ReportAt.After(best) {
		best = wk.ReportAt
	}
	if wk.EndedAt.After(best) {
		best = wk.EndedAt
	}
	return best
}

type notebookTaskFile struct {
	path   string
	base   string
	stem   string
	mod    time.Time
	text   string
	parsed parsedTaskMarkdown
}

func readNotebookTaskFiles(memDir string) []notebookTaskFile {
	if memDir == "" {
		return nil
	}
	tasksDir := filepath.Join(memDir, "tasks")
	matches, _ := filepath.Glob(filepath.Join(tasksDir, "*.md"))
	var tasks []notebookTaskFile
	for _, p := range matches {
		base := filepath.Base(p)
		if isTasksIndexName(base) || !pathWithinDir(tasksDir, p) {
			continue
		}
		fi, err := os.Stat(p)
		if err != nil || fi.IsDir() {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		stem, txt := strings.TrimSuffix(base, ".md"), string(b)
		tasks = append(tasks, notebookTaskFile{p, base, stem, fi.ModTime(), txt, parseTaskMarkdownDetail(stem, txt)})
	}
	sort.SliceStable(tasks, func(i, j int) bool { return tasks[i].mod.After(tasks[j].mod) })
	return tasks
}

func (s *Server) superNotebook(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	memDirHint := ""
	if s.sup != nil {
		memDirHint = s.sup.memDir()
	}

	rawTasks := readNotebookTaskFiles(memDirHint)
	var taskEntryRefs, taskTriggerRefs []string
	taskTokens := make([]map[string]struct{}, len(rawTasks))
	allTaskTokens := make(map[string]struct{}, len(rawTasks)*64)
	for i, task := range rawTasks {
		taskEntryRefs = append(taskEntryRefs, task.parsed.EntryRefs...)
		taskTriggerRefs = append(taskTriggerRefs, task.parsed.TriggerRefs...)
		toks := make(map[string]struct{}, 64)
		collectWordTokens(task.text, toks)
		collectWordTokens(task.stem, toks)
		taskTokens[i] = toks
		for tok := range toks {
			allTaskTokens[tok] = struct{}{}
		}
	}

	entries, pending, workers, timers, pinnedTopics, memDir, history := s.sup.notebookSnapshot(r.Context(), now, taskEntryRefs, taskTriggerRefs, allTaskTokens)

	sort.Slice(workers, func(i, j int) bool {
		if !workers[i].CreatedAt.Equal(workers[j].CreatedAt) {
			return workers[i].CreatedAt.After(workers[j].CreatedAt)
		}
		if workers[i].Name != workers[j].Name {
			return workers[i].Name < workers[j].Name
		}
		return workers[i].PaneID < workers[j].PaneID
	})
	activeWorkers := make([]*Worker, 0, len(workers))
	inactiveWorkers := make([]*Worker, 0, len(workers))
	for _, wk := range workers {
		if wk == nil {
			continue
		}
		if isNotebookInactiveWorker(wk) {
			inactiveWorkers = append(inactiveWorkers, wk)
			continue
		}
		activeWorkers = append(activeWorkers, wk)
	}
	type rankedWorker struct {
		rank int
		wk   *Worker
	}
	inactiveByName := make(map[string]rankedWorker, len(inactiveWorkers))
	for idx, wk := range inactiveWorkers {
		inactiveByName[wk.Name] = rankedWorker{rank: idx, wk: wk}
	}

	isMainEntry := func(e *Entry) bool {
		return e != nil && (e.Thread == "" || e.Thread == mainThread)
	}
	type resolvedWorkerTopicVal struct {
		topic string
		entry string
	}
	resolvedWorkerTopics := make(map[string]resolvedWorkerTopicVal, len(workers))
	resolveWorkerTopic := func(wk *Worker) (string, string) {
		if wk == nil {
			return "", ""
		}
		if cached, ok := resolvedWorkerTopics[wk.Name]; ok {
			return cached.topic, cached.entry
		}
		res := resolvedWorkerTopicVal{entry: strings.TrimSpace(wk.OriginEntry)}
		if tp := cleanTopic(wk.Topic); tp != "" {
			res.topic = tp
			resolvedWorkerTopics[wk.Name] = res
			return res.topic, res.entry
		}
		if res.entry != "" {
			if e := history.entry(res.entry); isMainEntry(e) {
				if tp := history.topic(e); tp != "" {
					res.topic = tp
					resolvedWorkerTopics[wk.Name] = res
					return res.topic, res.entry
				}
			}
		}
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i]
			if !isMainEntry(e) {
				continue
			}
			if (e.Ref == wk.Name && workerMatchesEvent(wk, e.WorkerID, e.At, history.entry)) ||
				(e.Re != nil && e.Re.Worker == wk.Name && workerMatchesEvent(wk, e.Re.WorkerID, quotedWorkerEventAt(e.Re, e.At, history.entry), history.entry)) {
				if tp := history.topic(e); tp != "" {
					res.topic = tp
					res.entry = e.ID
					resolvedWorkerTopics[wk.Name] = res
					return res.topic, res.entry
				}
			}
		}
		resolvedWorkerTopics[wk.Name] = res
		return res.topic, res.entry
	}

	// 1. Tasks from memory/tasks/*.md (newest modified first), supplemented with
	// any live workers not referenced by an open task card.
	var taskItems []notebookTask
	coveredWorkers := make(map[string]bool, len(activeWorkers))
	for i, rf := range rawTasks {
		base, stem, parsed := rf.base, rf.stem, rf.parsed
		rfTokens := taskTokens[i]
		title, note := parsed.Title, parsed.Note
		tone := "idle"
		matchedWorker := ""
		matchedEntry := ""
		activeTopic := ""
		activeOriginEntry := ""
		var taskWorkers []string
		var taskWorkerObjs []notebookTaskWorker
		for _, wk := range activeWorkers {
			if _, ok := rfTokens[wk.Name]; ok {
				if wkTp := cleanTopic(wk.Topic); wkTp != "" && parsed.TopicHint != "" && topicsConflict(wkTp, parsed.TopicHint) {
					continue
				}
				coveredWorkers[wk.Name] = true
				taskWorkers = append(taskWorkers, wk.Name)
				taskWorkerObjs = append(taskWorkerObjs, notebookTaskWorker{
					Name:   wk.Name,
					Label:  clip(stripMarkdownInline(oneLine(wk.Label)), 48),
					Status: wk.Status,
				})
				if activeTopic == "" {
					tp, orig := resolveWorkerTopic(wk)
					if tp != "" {
						activeTopic = tp
					}
					if activeOriginEntry == "" && orig != "" {
						activeOriginEntry = orig
					}
				}
				isUrgentWorker := wk.Status == "blocked" || wk.Status == "error"
				if matchedWorker == "" || (tone != "attn" && isUrgentWorker) {
					matchedWorker = wk.Name
				}
				if isUrgentWorker {
					tone = "attn"
				} else if tone != "attn" {
					tone = "active"
				}
			}
		}
		if len(taskWorkerObjs) > 1 {
			sort.SliceStable(taskWorkerObjs, func(i, j int) bool {
				return notebookWorkerPriority(taskWorkerObjs[i].Status) < notebookWorkerPriority(taskWorkerObjs[j].Status)
			})
		}
		entryRefSet := make(map[string]bool, len(parsed.EntryRefs))
		for _, eid := range parsed.EntryRefs {
			entryRefSet[eid] = true
		}
		pendingTopic := ""
		taskGuardTopic := activeTopic
		if taskGuardTopic == "" {
			taskGuardTopic = parsed.TopicHint
		}
		for _, p := range pending {
			hitWorker := false
			for _, wn := range taskWorkers {
				if strings.Contains(p.Summary, wn) {
					hitWorker = true
					break
				}
			}
			if hitWorker || entryRefSet[p.ID] || (title != "" && len([]rune(title)) >= 3 && strings.Contains(p.Summary, title)) {
				candPendingTopic := cleanTopic(p.Topic)
				if candPendingTopic == "" {
					if pe := history.entry(p.ID); isMainEntry(pe) {
						candPendingTopic = history.topic(pe)
					}
				}
				if taskGuardTopic != "" && topicsConflict(candPendingTopic, taskGuardTopic) {
					continue
				}
				tone = "attn"
				matchedEntry = p.ID
				pendingTopic = candPendingTopic
				break
			}
		}

		// Resolve stable topic/entry attribution from ended/stopped workers and
		// referenced entries/triggers without ever marking stopped workers active.
		histWkTopic, histWkEntry := "", ""
		var histWkAt time.Time
		considerInactive := func(wk *Worker) {
			if wkTp := cleanTopic(wk.Topic); wkTp != "" && parsed.TopicHint != "" && topicsConflict(wkTp, parsed.TopicHint) {
				return
			}
			tp, orig := resolveWorkerTopic(wk)
			at := notebookWorkerActivityTime(wk)
			if tp != "" && (histWkTopic == "" || at.After(histWkAt)) {
				histWkTopic = tp
				histWkEntry = orig
				histWkAt = at
			} else if histWkTopic == "" && histWkEntry == "" && orig != "" {
				histWkEntry = orig
				histWkAt = at
			}
		}
		if len(inactiveWorkers) <= len(rfTokens) {
			for _, wk := range inactiveWorkers {
				if _, ok := rfTokens[wk.Name]; ok {
					considerInactive(wk)
				}
			}
		} else {
			var matched []rankedWorker
			for tok := range rfTokens {
				if rw, ok := inactiveByName[tok]; ok {
					matched = append(matched, rw)
				}
			}
			if len(matched) > 1 {
				sort.Slice(matched, func(a, b int) bool { return matched[a].rank < matched[b].rank })
			}
			for _, rw := range matched {
				considerInactive(rw.wk)
			}
		}

		candEntryIDs := make([]string, 0, len(parsed.EntryRefs)+len(parsed.TriggerRefs))
		seenCandEntry := make(map[string]bool, len(parsed.EntryRefs)+len(parsed.TriggerRefs))
		addCandEntry := func(eid string) {
			eid = strings.TrimSpace(eid)
			if eid == "" || seenCandEntry[eid] {
				return
			}
			seenCandEntry[eid] = true
			candEntryIDs = append(candEntryIDs, eid)
		}
		for _, eid := range parsed.EntryRefs {
			addCandEntry(eid)
		}
		trigTopic := ""
		var trigAt time.Time
		for _, tid := range parsed.TriggerRefs {
			tr := history.trigger(tid)
			if tr == nil || (tr.Thread != "" && tr.Thread != mainThread) {
				continue
			}
			if tr.Entry != "" {
				addCandEntry(tr.Entry)
			}
			if tp := cleanTopic(tr.Topic); tp != "" && (trigTopic == "" || tr.At.After(trigAt)) {
				trigTopic = tp
				trigAt = tr.At
			}
		}

		refTopic, refTopicEntry, refAnyEntry := "", "", ""
		var refTopicAt, refAnyAt time.Time
		for _, eid := range candEntryIDs {
			e := history.entry(eid)
			if !isMainEntry(e) {
				continue
			}
			if refAnyEntry == "" || e.At.After(refAnyAt) || (e.At.Equal(refAnyAt) && notebookRefIDNum(e.ID) > notebookRefIDNum(refAnyEntry)) {
				refAnyEntry = e.ID
				refAnyAt = e.At
			}
			if tp := history.topic(e); tp != "" {
				if refTopic == "" || e.At.After(refTopicAt) || (e.At.Equal(refTopicAt) && notebookRefIDNum(e.ID) > notebookRefIDNum(refTopicEntry)) {
					refTopic = tp
					refTopicEntry = e.ID
					refTopicAt = e.At
				}
			}
		}
		if trigTopic != "" && (refTopic == "" || trigAt.After(refTopicAt)) {
			refTopic = trigTopic
			refTopicEntry = ""
			refTopicAt = trigAt
		}

		matchedTopic := activeTopic
		if matchedTopic == "" {
			matchedTopic = pendingTopic
		}
		if matchedTopic == "" {
			switch {
			case histWkTopic != "" && refTopic != "":
				if refTopicAt.After(histWkAt) {
					matchedTopic = refTopic
				} else {
					matchedTopic = histWkTopic
				}
			case histWkTopic != "":
				matchedTopic = histWkTopic
			case refTopic != "":
				matchedTopic = refTopic
			default:
				matchedTopic = parsed.TopicHint
			}
		}
		if matchedEntry == "" {
			pickCompatibleEntry := func(eid string) string {
				e := history.entry(strings.TrimSpace(eid))
				if !isMainEntry(e) {
					return ""
				}
				if matchedTopic != "" && topicsConflict(history.topic(e), matchedTopic) {
					return ""
				}
				return e.ID
			}
			for _, cand := range []string{refTopicEntry, activeOriginEntry, histWkEntry, refAnyEntry} {
				if okID := pickCompatibleEntry(cand); okID != "" {
					matchedEntry = okID
					break
				}
			}
		}

		taskFilePath := rf.path
		if abs, err := filepath.Abs(rf.path); err == nil {
			taskFilePath = abs
		}
		taskItems = append(taskItems, notebookTask{
			ID:                 stem,
			Kind:               "task",
			Title:              title,
			Note:               note,
			Tone:               tone,
			Worker:             matchedWorker,
			Workers:            taskWorkerObjs,
			Phases:             parsed.Phases,
			ProgressDone:       parsed.ProgressDone,
			ProgressInProgress: parsed.ProgressInProgress,
			ProgressTotal:      parsed.ProgressTotal,
			EntryID:            matchedEntry,
			Topic:              matchedTopic,
			Path:               "tasks/" + base,
			FilePath:           s.tilde(filepath.ToSlash(taskFilePath)),
			UpdatedAt:          rf.mod,
		})
	}
	for _, wk := range activeWorkers {
		if coveredWorkers[wk.Name] {
			continue
		}
		title := strings.TrimSpace(wk.Name)
		if l := strings.TrimSpace(oneLine(wk.Label)); l != "" {
			title = clip(stripMarkdownInline(l), 56)
		} else if g := strings.TrimSpace(oneLine(wk.Task)); g != "" {
			title = clip(stripMarkdownInline(g), 56)
		}
		note := strings.TrimSpace(oneLine(wk.Note))
		if note == "" {
			note = strings.TrimSpace(oneLine(wk.LastReport))
		}
		if note == "" && title != wk.Name {
			note = wk.Name
		}
		tone := "active"
		switch wk.Status {
		case "blocked", "error":
			tone = "attn"
		case "idle", "waiting", "done":
			tone = "idle"
		}
		adHocTopic, _ := resolveWorkerTopic(wk)
		wkExplicitTopic := cleanTopic(wk.Topic)
		matchedEntry := ""
		for _, p := range pending {
			if strings.Contains(p.Summary, wk.Name) {
				pTopic := cleanTopic(p.Topic)
				if pTopic == "" {
					if pe := history.entry(p.ID); isMainEntry(pe) {
						pTopic = history.topic(pe)
					}
				}
				guardTopic := wkExplicitTopic
				if guardTopic == "" {
					guardTopic = adHocTopic
				}
				if guardTopic != "" && topicsConflict(pTopic, guardTopic) {
					continue
				}
				tone = "attn"
				matchedEntry = p.ID
				break
			}
		}
		adHocUpdated := wk.CreatedAt
		if wk.ReportAt.After(adHocUpdated) {
			adHocUpdated = wk.ReportAt
		}
		taskItems = append(taskItems, notebookTask{
			ID:        "w:" + wk.Name,
			Kind:      "ad_hoc",
			AdHoc:     true,
			Title:     title,
			Note:      clip(stripMarkdownInline(note), 140),
			Tone:      tone,
			Worker:    wk.Name,
			Workers:   []notebookTaskWorker{{Name: wk.Name, Label: clip(stripMarkdownInline(oneLine(wk.Label)), 48), Status: wk.Status}},
			EntryID:   matchedEntry,
			Topic:     adHocTopic,
			UpdatedAt: adHocUpdated,
		})
	}
	if taskItems == nil {
		taskItems = []notebookTask{}
	}

	// 2. Today's artifacts from explicit Entry.Files and file paths mentioned in today's Calico replies.
	var artifacts []notebookArtifact
	seenPath := map[string]bool{}
	addArtifact := func(rawPath string, e *Entry, attached bool) {
		p := strings.TrimSpace(rawPath)
		internal := isIgnoredNotebookArtifact(p) || isCalicoInternalArtifactPath(p, s.calicoDataDir())
		// An image a reply attached is kept as a copy in uploads/ (persistReplyImageFiles).
		if p == "" || internal && !(attached && isReplySnapshotImagePath(p)) {
			return
		}
		expanded := s.expand(p)
		disp := p
		if expanded != "" && !strings.HasPrefix(p, "~/") {
			disp = s.tilde(expanded)
		}
		normKey := strings.ToLower(disp)
		if seenPath[normKey] {
			return
		}
		seenPath[normKey] = true
		name := path.Base(strings.ReplaceAll(disp, "\\", "/"))
		if internal {
			name = uploadPrefixRe.ReplaceAllString(name, "")
		}
		ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
		if ext == "" {
			return
		}
		title := peekArtifactTitle(expanded, ext, name)
		artifacts = append(artifacts, notebookArtifact{
			Path:    disp,
			Name:    name,
			Title:   title,
			Ext:     ext,
			EntryID: e.ID,
			At:      e.At,
		})
	}

	const maxNotebookArtifacts = 20
	nowY, nowM, nowD := now.Local().Date()
	for i := len(entries) - 1; i >= 0 && len(artifacts) < maxNotebookArtifacts; i-- {
		e := entries[i]
		if e == nil || (e.Thread != "" && e.Thread != mainThread) || e.At.IsZero() {
			continue
		}
		ey, em, ed := e.At.Local().Date()
		if ey != nowY || em != nowM || ed != nowD {
			continue
		}
		if e.Role != "calico" && !(e.Role == "event" && e.Tone == "done") {
			continue
		}
		copies := map[string]bool{} // of attached images, by name: the text may name the originals
		for _, fp := range e.Files {
			if isReplySnapshotImagePath(fp) {
				copies[uploadPrefixRe.ReplaceAllString(path.Base(fp), "")] = true
			}
			addArtifact(fp, e, true)
			if len(artifacts) >= maxNotebookArtifacts {
				break
			}
		}
		if len(artifacts) >= maxNotebookArtifacts {
			break
		}
		if strings.Contains(e.Text, "/") && strings.Contains(e.Text, ".") {
			for _, m := range nbFilePathRe.FindAllStringSubmatch(e.Text, -1) {
				if len(m) < 2 || copies[uploadName(path.Base(m[1]))] {
					continue
				}
				addArtifact(m[1], e, false)
				if len(artifacts) >= maxNotebookArtifacts {
					break
				}
			}
		}
	}
	if artifacts == nil {
		artifacts = []notebookArtifact{}
	}

	// 3. Upcoming enabled timers (sorted by NextRun asc), excluding card-linked
	//    reminders: a todo's shows on its row, an option card's in the timer list.
	var timerItems []notebookTimer
	const maxNotebookTimers = 20
	for _, tm := range timers {
		if tm == nil || !tm.Enabled || tm.NextRun.IsZero() || strings.TrimSpace(tm.For) != "" {
			continue
		}
		timerItems = append(timerItems, notebookTimer{
			ID:      tm.ID,
			Spec:    tm.Spec,
			Text:    clip(oneLine(tm.Text), 96),
			NextRun: tm.NextRun,
			Target:  tm.Target,
			Owner:   tm.Owner,
		})
		if len(timerItems) >= maxNotebookTimers {
			break
		}
	}
	if timerItems == nil {
		timerItems = []notebookTimer{}
	}

	plans, okr := s.readNotebookOKR(memDir)

	if pinnedTopics == nil {
		pinnedTopics = []string{}
	}

	writeJSONETag(w, r, notebookView{
		Date:         now.Format("2006-01-02"),
		Tasks:        taskItems,
		Plans:        plans,
		OKR:          okr,
		Artifacts:    artifacts,
		Timers:       timerItems,
		PinnedTopics: pinnedTopics,
	})
}

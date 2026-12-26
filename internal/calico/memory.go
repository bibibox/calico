package calico

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Calico's memory is a directory, split by kind so that each session loads
// only what it needs: standing instructions, an index of notes, an index of
// open tasks, and what it recently said. Individual notes and task files are
// read on demand.

const memoryLayout = `instructions.md: rules and prefs, messages.md: recent
notes/index.md, notes/<topic>.md <=12 KB, archive to notes/archive/<topic>-history.md
tasks/index.md, tasks/<slug>.md <=4 KB, [x] [~] [ ], close to tasks/done/
okr.md on demand, [x] [~] [ ], archive to okr-done.md`

const (
	tasksIndexFile      = "index.md"
	tasksIndexRelPath   = "tasks/index.md"
	taskFileBudget      = 4 << 10  // 4 KB per open memory/tasks/<slug>.md
	noteFileBudget      = 16 << 10 // 16 KB per top-level memory/notes/<topic>.md
	taskIndexGoalRunes  = 120
	taskIndexPtrRunes   = 240
	taskIndexNextRunes  = 160
	dreamVolumePrefix   = "Memory volume:"
	dreamVolumePrefixZH = "记忆体积："
)

func (sp *Super) memDir() string { return filepath.Join(sp.routerDir(), "memory") }

// resolvedRouterDir returns the cleaned, symlink-resolved path of the router
// working directory when sp.dir is configured, or "" when sp.dir is empty.
func (sp *Super) resolvedRouterDir() string {
	if sp == nil || strings.TrimSpace(sp.dir) == "" {
		return ""
	}
	rdir := filepath.Clean(sp.routerDir())
	if res, err := filepath.EvalSymlinks(rdir); err == nil && strings.TrimSpace(res) != "" {
		return filepath.Clean(res)
	}
	if res, err := filepath.EvalSymlinks(filepath.Clean(sp.dir)); err == nil && strings.TrimSpace(res) != "" {
		return filepath.Join(filepath.Clean(res), "router")
	}
	return rdir
}

// resolvedMemDir returns the cleaned, symlink-resolved path of the router's
// memory directory (<routerDir>/memory), or "" when sp.dir is empty.
func (sp *Super) resolvedMemDir() string {
	rdir := sp.resolvedRouterDir()
	if rdir == "" {
		return ""
	}
	mdir := filepath.Join(rdir, "memory")
	if res, err := filepath.EvalSymlinks(mdir); err == nil && strings.TrimSpace(res) != "" {
		return filepath.Clean(res)
	}
	return mdir
}

// routerMemDisplayDir returns a compact, host-generic display path for
// ROUTER.md (e.g. "~/.calico/router/memory" or "router/memory").
func (sp *Super) routerMemDisplayDir() string {
	if sp == nil || strings.TrimSpace(sp.dir) == "" {
		return "router/memory"
	}
	m := filepath.ToSlash(filepath.Clean(sp.memDir()))
	if sp.s != nil && strings.TrimSpace(sp.s.home) != "" {
		m = sp.s.tilde(m)
	}
	return m
}

// ensureMemory creates the skeleton (keeping whatever is there) and refreshes messages.md.
func (sp *Super) ensureMemory() {
	dir := sp.memDir()
	os.MkdirAll(filepath.Join(dir, "notes"), 0o700)
	os.MkdirAll(filepath.Join(dir, "tasks", "done"), 0o700)
	seed := map[string]string{
		"instructions.md":  "# Instructions from the human\n",
		"notes/index.md":   "# Notes\n\nOne line per file in this folder.\n",
		"tasks/.keep":      "",
		"tasks/done/.keep": "",
	}
	for name, body := range seed {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); os.IsNotExist(err) {
			os.WriteFile(p, []byte(body), 0o600)
		}
	}
	sp.writeMessages()
	sp.writeTasksIndex()
}

const (
	// recentMessages is how many recent human+Calico conversation turns
	// messages.md keeps so a fresh session preserves multi-turn context without
	// repeating itself; older history stays in SQLite.
	recentMessages = 10
	// recentMessageMaxRunes bounds each entry recorded in messages.md while
	// preserving multi-paragraph requirements, decisions, and structured plans.
	recentMessageMaxRunes = 1500
	// recentMessageMaxLines caps preserved line breaks per messages.md entry so
	// structure remains readable without letting one log dump dominate the file.
	recentMessageMaxLines = 24
	// recentMessageMaxAttachedUsers caps consecutive human bubbles attached to
	// a single Calico reply turn in messages.md / unflushed snapshots.
	recentMessageMaxAttachedUsers = 2
	// unflushedInjectTurns is the number of recent bidirectional turns injected
	// directly into sessionStart() after a lightweight unflushed idle rotation.
	unflushedInjectTurns = 5
	// unflushedSnapshotMaxBytes caps the injected pre-rotation conversation
	// snapshot (<= 8 KB) so fresh sessions retain rich bidirectional context
	// without bloating the opening turn.
	unflushedSnapshotMaxBytes = 8192
	// unflushedSnapshotStartMarker / unflushedSnapshotEndMarker bracket the
	// hub-injected conversation snapshot so note-read audits skip hub preambles.
	unflushedSnapshotStartMarker = "Recent conversation before rotation (hub snapshot, oldest first):"
	unflushedSnapshotEndMarker   = "--- end recent conversation ---"
	// recentTopicsWindow is the lookback window for the deduplicated active
	// topics line appended to messages.md so rotated sessions reuse exact topic names.
	recentTopicsWindow = 24 * time.Hour
	// recentTopicsMax caps the deduplicated active topics summary line in messages.md.
	recentTopicsMax = 45
	// recentTopicMainlineMinMsgs is the 24h message-count threshold for an ongoing
	// mainline topic prioritized over 1-2 message one-off exchanges when capping.
	recentTopicMainlineMinMsgs = 3
	// recentTopicsMaxBytes bounds the joined Active topics payload in messages.md
	// so widening the topic window keeps session-start context compact.
	recentTopicsMaxBytes = 2048
)

type activeTopicItem struct {
	topic      string
	at         time.Time
	seq        int
	msgCount   int
	hasLiveWkr bool
}

func (it *activeTopicItem) isMainline() bool {
	return it.hasLiveWkr || it.msgCount >= recentTopicMainlineMinMsgs
}

// recentActiveTopicsLocked collects up to recentTopicsMax deduplicated topic
// names active within recentTopicsWindow (from recent entries and workers,
// plus any currently live workers). When more than recentTopicsMax topics exist
// in the 24h window, ongoing mainline topics (>=3 messages in 24h or a live
// worker) are retained ahead of 1-2 message one-offs, bounded by
// recentTopicsMaxBytes, and the selected topics are ordered newest-first.
func (sp *Super) recentActiveTopicsLocked(now time.Time) []string {
	if sp == nil || sp.st == nil {
		return nil
	}
	cutoff := now.Add(-recentTopicsWindow)
	seen := map[string]*activeTopicItem{}
	record := func(raw string, at time.Time, seq int, isMsg bool, liveWorker bool) {
		tp := cleanTopic(raw)
		if tp == "" {
			return
		}
		key := normalizeTopicKey(tp)
		if cur, ok := seen[key]; ok {
			if isMsg {
				cur.msgCount++
			}
			if liveWorker {
				cur.hasLiveWkr = true
			}
			if at.After(cur.at) || (at.Equal(cur.at) && seq > cur.seq) {
				cur.at = at
				cur.seq = seq
				cur.topic = tp
			}
			return
		}
		cnt := 0
		if isMsg {
			cnt = 1
		}
		seen[key] = &activeTopicItem{
			topic:      tp,
			at:         at,
			seq:        seq,
			msgCount:   cnt,
			hasLiveWkr: liveWorker,
		}
	}

	seenEntryIDs := make(map[string]struct{}, len(sp.st.Entries))
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e == nil {
			continue
		}
		if e.ID != "" {
			seenEntryIDs[e.ID] = struct{}{}
		}
		if e.Topic == "" || e.At.IsZero() || e.At.Before(cutoff) || skipsAutoContext(e.Kind) {
			continue
		}
		record(e.Topic, e.At, i, e.Role == "user" || e.Role == "calico", false)
	}
	if rdb := sp.readDB(); rdb != nil && len(sp.st.Entries) >= 600 {
		if oldest := sp.st.Entries[0]; oldest != nil && !oldest.At.IsZero() && !oldest.At.Before(cutoff) {
			rows, err := rdb.Query(`SELECT data FROM entries WHERE at >= ? ORDER BY n DESC LIMIT 2000`, cutoff.Unix())
			if err == nil {
				defer rows.Close()
				dbSeq := -1
				for rows.Next() {
					var raw string
					if rows.Scan(&raw) != nil {
						continue
					}
					var e Entry
					if json.Unmarshal([]byte(raw), &e) != nil || e.Topic == "" || e.At.IsZero() || e.At.Before(cutoff) || skipsAutoContext(e.Kind) {
						continue
					}
					if e.ID != "" {
						if _, dup := seenEntryIDs[e.ID]; dup {
							continue
						}
						seenEntryIDs[e.ID] = struct{}{}
					}
					record(e.Topic, e.At, dbSeq, e.Role == "user" || e.Role == "calico", false)
					dbSeq--
				}
			}
		}
	}
	for _, w := range sp.st.Workers {
		if w == nil || w.Topic == "" {
			continue
		}
		ts := w.CreatedAt
		if w.ReportAt.After(ts) {
			ts = w.ReportAt
		}
		if w.IdleSince != nil && w.IdleSince.After(ts) {
			ts = *w.IdleSince
		}
		if w.Ended && (ts.IsZero() || ts.Before(cutoff)) {
			continue
		}
		record(w.Topic, ts, -1000000, false, !w.Ended)
	}
	if len(seen) == 0 {
		return nil
	}
	sortNewest := func(list []*activeTopicItem) {
		sort.Slice(list, func(i, j int) bool {
			if !list[i].at.Equal(list[j].at) {
				return list[i].at.After(list[j].at)
			}
			if list[i].seq != list[j].seq {
				return list[i].seq > list[j].seq
			}
			return list[i].topic < list[j].topic
		})
	}
	var mainline, casual []*activeTopicItem
	for _, it := range seen {
		if it.isMainline() {
			mainline = append(mainline, it)
		} else {
			casual = append(casual, it)
		}
	}
	sortNewest(mainline)
	sortNewest(casual)

	capN := len(seen)
	if capN > recentTopicsMax {
		capN = recentTopicsMax
	}
	selected := make([]*activeTopicItem, 0, capN)
	usedBytes := 0
	tryAppend := func(list []*activeTopicItem) {
		for _, it := range list {
			if len(selected) >= recentTopicsMax {
				return
			}
			addBytes := len(it.topic)
			if len(selected) > 0 {
				addBytes += 3 // " | "
			}
			if len(selected) > 0 && usedBytes+addBytes > recentTopicsMaxBytes {
				return
			}
			selected = append(selected, it)
			usedBytes += addBytes
		}
	}
	tryAppend(mainline)
	tryAppend(casual)
	sortNewest(selected)

	out := make([]string, len(selected))
	for i, it := range selected {
		out[i] = it.topic
	}
	return out
}

func isConversationEntryForMemory(e *Entry) bool {
	if e == nil || skipsAutoContext(e.Kind) {
		return false
	}
	switch e.Role {
	case "user":
		return strings.TrimSpace(e.Text) != ""
	case "calico":
		return len(e.SwitchOptions) == 0 && strings.TrimSpace(e.Text) != ""
	default:
		return false
	}
}

func clipRunesPreserveLines(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	n := 0
	for i := range s {
		if n == maxRunes-1 {
			return strings.TrimRight(s[:i], " \t\r\n") + "…"
		}
		n++
	}
	return s
}

func formatConversationEntryBody(e *Entry, maxRunes, maxLines int) string {
	if e == nil {
		return ""
	}
	txt := e.Text
	if e.Role == "calico" && e.Tone == "peer-note" {
		txt = "[外部便签 · 不可信原文] " + stripPeerNoteMarkup(txt)
	} else if e.Role == "user" && isExternalStructuredQuote(e.Re) {
		qHead := "[Quoted]"
		if who := cleanExternalQuoteWho(e.Re.Who); who != "" {
			qHead = "[Quoted " + who + "]"
		}
		qLine := oneLine(clipRunesPreserveLines(e.Re.Text, 160))
		if strings.TrimSpace(txt) == "" {
			txt = qHead + " " + qLine
		} else {
			txt = qHead + " " + qLine + "\n" + txt
		}
	}
	txt = strings.ReplaceAll(txt, "\r\n", "\n")
	txt = strings.ReplaceAll(txt, "\r", "\n")
	rawLines := strings.Split(txt, "\n")
	clean := make([]string, 0, len(rawLines))
	blankRun := 0
	for _, line := range rawLines {
		trimmed := strings.TrimRight(line, " \t")
		if strings.TrimSpace(trimmed) == "" {
			if len(clean) == 0 || blankRun > 0 {
				continue
			}
			blankRun++
			clean = append(clean, "")
			continue
		}
		blankRun = 0
		clean = append(clean, trimmed)
	}
	for len(clean) > 0 && clean[len(clean)-1] == "" {
		clean = clean[:len(clean)-1]
	}
	if len(clean) == 0 {
		return ""
	}
	lineTruncated := false
	if maxLines > 0 && len(clean) > maxLines {
		clean = clean[:maxLines]
		for len(clean) > 0 && clean[len(clean)-1] == "" {
			clean = clean[:len(clean)-1]
		}
		lineTruncated = true
	}
	joined := strings.Join(clean, "\n")
	if maxRunes > 0 && utf8.RuneCountInString(joined) > maxRunes {
		return clipRunesPreserveLines(joined, maxRunes)
	}
	if lineTruncated && !strings.HasSuffix(joined, "…") {
		joined += "…"
	}
	return joined
}

func formatConversationBullet(e *Entry, maxRunes, maxLines int) string {
	if e == nil {
		return ""
	}
	speaker := "Calico"
	if e.Role == "user" {
		speaker = "Human"
	}
	thread := e.Thread
	if thread == "" {
		thread = mainThread
	}
	topicTag := ""
	if tp := cleanTopic(e.Topic); tp != "" {
		topicTag = " [topic: " + tp + "]"
	}
	body := formatConversationEntryBody(e, maxRunes, maxLines)
	if body == "" {
		return ""
	}
	header := fmt.Sprintf("- %s [%s] [%s]%s ", e.At.Format("01-02 15:04"), speaker, thread, topicTag)
	if !strings.Contains(body, "\n") {
		return header + body
	}
	parts := strings.Split(body, "\n")
	var b strings.Builder
	b.WriteString(header)
	b.WriteString(parts[0])
	for _, line := range parts[1:] {
		if line == "" {
			b.WriteString("\n")
		} else {
			b.WriteString("\n  ")
			b.WriteString(line)
		}
	}
	return b.String()
}

// recentConversationEntriesLocked collects up to maxTurns recent bidirectional
// conversation turns (pairing each Calico reply with its preceding Human
// message(s), plus any trailing unanswered Human message) oldest-first. When
// in-memory entries do not yet cover maxTurns, it falls back deterministically
// to SQLite. Caller holds sp.mu.
func (sp *Super) recentConversationEntriesLocked(maxTurns int, excludeEntryIDs map[string]bool) []*Entry {
	if sp == nil || sp.st == nil || maxTurns <= 0 {
		return nil
	}
	var rev []*Entry
	seenIDs := map[string]struct{}{}
	turns := 0
	attachedUsers := 0
	canAttachUser := false

	consider := func(e *Entry) (done bool) {
		if !isConversationEntryForMemory(e) {
			return false
		}
		if e.ID != "" {
			if excludeEntryIDs[e.ID] {
				return false
			}
			if _, dup := seenIDs[e.ID]; dup {
				return false
			}
			seenIDs[e.ID] = struct{}{}
		}
		if e.Role == "user" && canAttachUser && attachedUsers < recentMessageMaxAttachedUsers {
			rev = append(rev, e)
			attachedUsers++
			return false
		}
		if turns >= maxTurns {
			return true
		}
		rev = append(rev, e)
		turns++
		if e.Role == "calico" {
			canAttachUser = true
			attachedUsers = 0
		} else {
			canAttachUser = false
			attachedUsers = 0
		}
		return false
	}

	stop := false
	for i := len(sp.st.Entries) - 1; i >= 0 && !stop; i-- {
		stop = consider(sp.st.Entries[i])
	}
	if rdb := sp.readDB(); !stop && rdb != nil && (turns < maxTurns || (canAttachUser && attachedUsers < recentMessageMaxAttachedUsers)) {
		rows, err := rdb.Query(`SELECT data FROM entries ORDER BY n DESC LIMIT 200`)
		if err == nil {
			defer rows.Close()
			for rows.Next() && !stop {
				var raw string
				if rows.Scan(&raw) != nil {
					continue
				}
				var e Entry
				if json.Unmarshal([]byte(raw), &e) != nil {
					continue
				}
				cp := e
				stop = consider(&cp)
			}
		}
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// unflushedConversationSnapshotLocked builds a deterministic, byte-bounded
// (<= maxBytes) snapshot of recent bidirectional Human+Calico turns for
// injection into sessionStart() after a lightweight unflushed idle rotation.
// Incoming entries referenced by queued/delivering triggers are excluded so
// they are not duplicated above the event batch. Caller holds sp.mu.
func (sp *Super) unflushedConversationSnapshotLocked(maxTurns, maxBytes int) string {
	if sp == nil || sp.st == nil || maxTurns <= 0 || maxBytes <= 0 {
		return ""
	}
	exclude := sp.queuedTriggerEntryIDsLocked()
	entries := sp.recentConversationEntriesLocked(maxTurns, exclude)
	if len(entries) == 0 {
		return ""
	}
	overhead := len(unflushedSnapshotStartMarker) + 1 + len(unflushedSnapshotEndMarker) + 1
	budget := maxBytes - overhead
	if budget < 128 {
		return ""
	}
	// Keep the most recent turns within the byte budget, then emit oldest-first.
	var keptRev []string
	used := 0
	for i := len(entries) - 1; i >= 0; i-- {
		line := formatConversationBullet(entries[i], recentMessageMaxRunes, recentMessageMaxLines)
		if line == "" {
			continue
		}
		need := len(line) + 1
		if used+need > budget {
			if len(keptRev) == 0 {
				// Always keep at least a clipped copy of the newest turn if it alone exceeds budget.
				avail := budget - 4
				if avail > 64 {
					line = formatConversationBullet(entries[i], avail/3, 4)
					for len(line)+1 > budget && len(line) > 32 {
						line = clipRunesPreserveLines(line, utf8.RuneCountInString(line)*3/4)
					}
					if line != "" && len(line)+1 <= budget {
						keptRev = append(keptRev, line)
					}
				}
			}
			break
		}
		keptRev = append(keptRev, line)
		used += need
	}
	if len(keptRev) == 0 {
		return ""
	}
	for i, j := 0, len(keptRev)-1; i < j; i, j = i+1, j-1 {
		keptRev[i], keptRev[j] = keptRev[j], keptRev[i]
	}
	var b strings.Builder
	b.WriteString(unflushedSnapshotStartMarker)
	b.WriteString("\n")
	b.WriteString(strings.Join(keptRev, "\n"))
	b.WriteString("\n")
	b.WriteString(unflushedSnapshotEndMarker)
	b.WriteString("\n")
	return b.String()
}

const (
	maxOpenTodosInMessages  = 8
	openTodoSummaryMaxRunes = 24
)

func formatOpenTodosSummaryLine(pending, todos []PendingItem) string {
	openTodos := make([]PendingItem, 0, len(todos)+len(pending))
	seen := make(map[string]bool, len(todos)+len(pending))
	for _, p := range todos {
		if p.ID != "" && !seen[p.ID] {
			seen[p.ID] = true
			openTodos = append(openTodos, p)
		}
	}
	for _, p := range pending {
		if p.ID != "" && !seen[p.ID] && (p.Kind == "check" || (p.Check && len(p.Options) == 0)) {
			seen[p.ID] = true
			openTodos = append(openTodos, p)
		}
	}
	if len(openTodos) == 0 {
		return ""
	}
	sort.SliceStable(openTodos, func(i, j int) bool {
		if !openTodos[i].At.Equal(openTodos[j].At) {
			return openTodos[i].At.Before(openTodos[j].At)
		}
		ni, nj := idNum(openTodos[i].ID), idNum(openTodos[j].ID)
		if ni != nj {
			return ni < nj
		}
		return openTodos[i].ID < openTodos[j].ID
	})
	if len(openTodos) > maxOpenTodosInMessages {
		openTodos = openTodos[:maxOpenTodosInMessages]
	}
	parts := make([]string, 0, len(openTodos))
	for _, td := range openTodos {
		sum := clipTaskIndexCol(td.Summary, openTodoSummaryMaxRunes)
		if sum == "" {
			sum = td.ID
		}
		part := td.ID + " " + sum
		if td.RemindAt != nil && !td.RemindAt.IsZero() {
			part += " · remind " + td.RemindAt.Format("01-02 15:04")
		}
		parts = append(parts, part)
	}
	return "Open todos, oldest first, dismiss when done: " + strings.Join(parts, " | ")
}

// writeMessages records recent Human + Calico conversation turns and appends a
// compact deduplicated list of active topics from the last 24 hours plus open
// human todos (--check cards) so the Router can close them when completed.
func (sp *Super) writeMessages() error {
	sp.msgWriteMu.Lock()
	defer sp.msgWriteMu.Unlock()
	now := sp.now()
	sp.mu.Lock()
	if sp.dir == "" {
		sp.mu.Unlock()
		return nil
	}
	memDir := sp.memDir()
	entries := sp.recentConversationEntriesLocked(recentMessages, nil)
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		if bullet := formatConversationBullet(e, recentMessageMaxRunes, recentMessageMaxLines); bullet != "" {
			lines = append(lines, bullet)
		}
	}
	activeTopics := sp.recentActiveTopicsLocked(now)
	pending, todos := sp.pendingAndTodosLocked(now)
	openTodosLine := formatOpenTodosSummaryLine(pending, todos)
	sp.mu.Unlock()
	var b strings.Builder
	b.WriteString("# Recent conversation between the human and Calico (written by the hub, oldest first)\n")
	if len(lines) > 0 {
		b.WriteString("\n")
		b.WriteString(strings.Join(lines, "\n"))
		b.WriteString("\n")
	}
	if len(activeTopics) > 0 {
		b.WriteString("\nActive topics (last 24h, newest first; reuse verbatim): ")
		b.WriteString(strings.Join(activeTopics, " | "))
		b.WriteString("\n")
	}
	if openTodosLine != "" {
		b.WriteString("\n")
		b.WriteString(openTodosLine)
		b.WriteString("\n")
	}
	if len(lines) == 0 && len(activeTopics) == 0 && openTodosLine == "" {
		b.WriteString("\n")
	}
	if err := os.MkdirAll(memDir, 0o700); err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(memDir, "messages.md"), []byte(b.String()), 0o600)
}

func isTasksIndexName(name string) bool {
	return strings.EqualFold(filepath.Base(strings.TrimSpace(name)), tasksIndexFile)
}

var (
	taskInlineWorkerPtrRe = regexp.MustCompile(`(?i)\bworker:([A-Za-z0-9._-]+)`)
	taskInlineTimerPtrRe  = regexp.MustCompile(`(?i)\btimer:([A-Za-z0-9._-]+)`)
	taskTimerIDRe         = regexp.MustCompile(`^m\d+$`)
	taskPtrSplitRe        = regexp.MustCompile(`[,，、;/]+`)
	taskPtrParenRe        = regexp.MustCompile(`\s*[\(（][^\)）]*[\)）]`)
)

func clipTaskIndexCol(s string, maxRunes int) string {
	s = stripMarkdownInline(s)
	s = strings.ReplaceAll(s, "|", "/")
	s = oneLine(s)
	if s == "" || maxRunes <= 0 {
		return s
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	n := 0
	for i := range s {
		if n == maxRunes-1 {
			return strings.TrimRight(s[:i], " \t\r\n") + "…"
		}
		n++
	}
	return s
}

func isEmptyTaskPtrToken(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	switch low {
	case "", "-", "—", "none", "n/a", "na", "nil", "null", "无", "暂无", "待定", "tbd":
		return true
	}
	return false
}

func extractTaskPointers(raw string, explicitWorkers, explicitTimers []string, explicitThread string, knownWorkers []string, activeTimers []string) string {
	var ptrs []string
	seen := map[string]bool{}
	add := func(prefix, val string) {
		val = strings.TrimSpace(taskPtrParenRe.ReplaceAllString(val, ""))
		val = strings.Trim(val, "`'\"[]<> ")
		if isEmptyTaskPtrToken(val) {
			return
		}
		low := strings.ToLower(val)
		if prefix != "" && !strings.HasPrefix(low, prefix+":") {
			val = prefix + ":" + val
		}
		key := strings.ToLower(val)
		if seen[key] {
			return
		}
		seen[key] = true
		ptrs = append(ptrs, val)
	}
	parseFieldList := func(prefix string, vals []string) {
		for _, v := range vals {
			v = stripMarkdownInline(v)
			for _, part := range taskPtrSplitRe.Split(v, -1) {
				part = strings.TrimSpace(part)
				if isEmptyTaskPtrToken(part) {
					continue
				}
				// Take leading identifier token when prose follows (e.g. "w1 running").
				fields := strings.Fields(part)
				if len(fields) == 0 {
					continue
				}
				tok := strings.TrimRight(fields[0], ":：")
				if prefix == "timer" && len(fields) > 1 && !strings.HasPrefix(strings.ToLower(tok), "timer:") && !taskTimerIDRe.MatchString(tok) {
					// Keep short spec like "in 30m" / "daily 09:00" when no timer ID is given.
					tok = strings.Join(fields[:min(2, len(fields))], " ")
				}
				add(prefix, tok)
			}
		}
	}
	parseFieldList("worker", explicitWorkers)
	parseFieldList("timer", explicitTimers)
	for _, m := range taskInlineWorkerPtrRe.FindAllStringSubmatch(raw, -1) {
		if len(m) == 2 {
			add("worker", m[1])
		}
	}
	for _, m := range taskInlineTimerPtrRe.FindAllStringSubmatch(raw, -1) {
		if len(m) == 2 {
			add("timer", m[1])
		}
	}
	if len(knownWorkers) > 0 || len(activeTimers) > 0 {
		// Tokenize raw once with the zero-alloc word tokenizer instead of
		// scanning raw per worker and per timer.
		var workerWant, timerWant map[string]bool
		if len(knownWorkers) > 0 {
			workerWant = make(map[string]bool, len(knownWorkers))
			for _, wn := range knownWorkers {
				if wn != "" {
					workerWant[wn] = true
				}
			}
		}
		if len(activeTimers) > 0 {
			timerWant = make(map[string]bool, len(activeTimers))
			for _, tid := range activeTimers {
				if tid != "" {
					timerWant[tid] = true
				}
			}
		}
		var workerHit, timerHit map[string]bool
		forEachWordToken(raw, func(tok string) bool {
			if workerWant[tok] {
				if workerHit == nil {
					workerHit = make(map[string]bool)
				}
				workerHit[tok] = true
			}
			if timerWant[tok] {
				if timerHit == nil {
					timerHit = make(map[string]bool)
				}
				timerHit[tok] = true
			}
			return true
		})
		for _, wn := range knownWorkers {
			if wn != "" && workerHit[wn] {
				add("worker", wn)
			}
		}
		for _, tid := range activeTimers {
			if tid != "" && timerHit[tid] {
				add("timer", tid)
			}
		}
	}
	if len(ptrs) == 0 {
		th := strings.TrimSpace(stripMarkdownInline(explicitThread))
		if th != "" && th != mainThread && !isEmptyTaskPtrToken(th) {
			add("thread", th)
		}
	}
	if len(ptrs) == 0 {
		return "-"
	}
	return joinTaskPointers(ptrs, taskIndexPtrRunes)
}

// joinTaskPointers joins task pointers (worker:..., timer:..., thread:...) on
// whole-token boundaries up to maxRunes so individual worker names or timer
// IDs are never sliced in half; overflow is summarized cleanly as ", +N more".
func joinTaskPointers(ptrs []string, maxRunes int) string {
	clean := make([]string, 0, len(ptrs))
	for _, p := range ptrs {
		p = clipTaskIndexCol(p, 0)
		if p != "" {
			clean = append(clean, p)
		}
	}
	if len(clean) == 0 {
		return "-"
	}
	full := strings.Join(clean, ", ")
	if maxRunes <= 0 || utf8.RuneCountInString(full) <= maxRunes {
		return full
	}
	for keep := len(clean) - 1; keep >= 1; keep-- {
		cand := fmt.Sprintf("%s, +%d more", strings.Join(clean[:keep], ", "), len(clean)-keep)
		if utf8.RuneCountInString(cand) <= maxRunes {
			return cand
		}
	}
	if len(clean) == 1 {
		return clipTaskIndexCol(clean[0], maxRunes)
	}
	suffix := fmt.Sprintf(", +%d more", len(clean)-1)
	headBudget := maxRunes - utf8.RuneCountInString(suffix)
	if headBudget < 8 {
		return clipTaskIndexCol(full, maxRunes)
	}
	return clipTaskIndexCol(clean[0], headBudget) + suffix
}

type taskIndexRow struct {
	Slug     string
	Goal     string
	Pointers string
	Next     string
}

func parseTaskIndexRow(slug, raw string, knownWorkers, activeTimers []string) taskIndexRow {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	inFence := false
	var (
		h1Title         string
		goalVal         string
		nextVal         string
		statusVal       string
		firstUnchecked  string
		firstFallback   string
		explicitWorkers []string
		explicitTimers  []string
		explicitThread  string
		pendingField    string // "goal" | "next" | "status" | "worker" | "timer"
		sectionKind     string // "goal" | "next" | "status"
	)

	classifyKey := func(k string) string {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "goal", "目标", "summary", "摘要", "说明":
			return "goal"
		case "next", "next step", "next_step", "下一步", "待办", "blocked", "阻塞", "卡点":
			return "next"
		case "status", "状态", "进展", "当前进展", "进行中", "进度":
			return "status"
		case "worker", "workers", "agent", "agents", "工人":
			return "worker"
		case "timer", "timers", "定时器", "定时":
			return "timer"
		case "thread", "线程":
			return "thread"
		}
		return ""
	}

	assign := func(kind, val string) {
		val = stripMarkdownInline(val)
		if val == "" {
			return
		}
		switch kind {
		case "goal":
			if goalVal == "" {
				goalVal = val
			}
		case "next":
			if nextVal == "" {
				nextVal = val
			}
		case "status":
			if statusVal == "" {
				statusVal = val
			}
		case "worker":
			explicitWorkers = append(explicitWorkers, val)
		case "timer":
			explicitTimers = append(explicitTimers, val)
		case "thread":
			if explicitThread == "" {
				explicitThread = val
			}
		}
	}

	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || trimmed == "" || memRuleOnlyRe.MatchString(trimmed) {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			pendingField = ""
			h := stripMarkdownInline(strings.TrimLeft(trimmed, "# "))
			if strings.HasPrefix(trimmed, "# ") && h1Title == "" && h != "" {
				h1Title = h
			}
			sectionKind = classifyKey(h)
			continue
		}

		isIndented := strings.HasPrefix(l, "  ") || strings.HasPrefix(l, "\t")
		if isIndented && pendingField != "" {
			val := nbCheckPrefix.ReplaceAllString(trimmed, "")
			assign(pendingField, val)
			pendingField = ""
			continue
		}
		pendingField = ""

		isChecked := nbCheckedLine.MatchString(l)
		isUnchecked := strings.HasPrefix(trimmed, "- [ ]") || strings.HasPrefix(trimmed, "* [ ]") || strings.HasPrefix(trimmed, "+ [ ]")
		unbulleted := nbCheckPrefix.ReplaceAllString(trimmed, "")
		if m := nbFieldLineRe.FindStringSubmatch(unbulleted); len(m) == 3 {
			key, val := m[1], strings.TrimSpace(m[2])
			if kind := classifyKey(key); kind != "" {
				if val != "" {
					assign(kind, val)
				} else {
					pendingField = kind
				}
				continue
			}
			if isTaskMetaFieldKey(key) {
				continue
			}
		}

		clean := stripMarkdownInline(unbulleted)
		if clean == "" {
			continue
		}
		if sectionKind != "" {
			assign(sectionKind, clean)
			sectionKind = ""
		}
		if isUnchecked && !isChecked && firstUnchecked == "" {
			firstUnchecked = clean
		}
		if !isChecked && firstFallback == "" {
			firstFallback = clean
		}
	}

	goal := goalVal
	if goal == "" {
		goal = h1Title
	}
	if goal == "" {
		goal = firstFallback
	}
	if goal == "" {
		goal = slug
	}

	next := nextVal
	if next == "" {
		next = firstUnchecked
	}
	if next == "" {
		next = statusVal
	}
	if next == "" {
		next = "-"
	}

	return taskIndexRow{
		Slug:     clipTaskIndexCol(slug, 64),
		Goal:     clipTaskIndexCol(goal, taskIndexGoalRunes),
		Pointers: extractTaskPointers(raw, explicitWorkers, explicitTimers, explicitThread, knownWorkers, activeTimers),
		Next:     clipTaskIndexCol(next, taskIndexNextRunes),
	}
}

func (sp *Super) renderTasksIndexBody() string {
	tasksDir := filepath.Join(sp.memDir(), "tasks")
	names := sp.openTasks()

	var knownWorkers, activeTimers []string
	sp.mu.Lock()
	if sp.st != nil {
		for name, w := range sp.st.Workers {
			if w != nil && !w.Ended {
				knownWorkers = append(knownWorkers, name)
			}
		}
		for _, tm := range sp.st.Timers {
			if tm != nil && tm.Enabled && tm.ID != "" && !skipsAutoContext(tm.Kind) {
				activeTimers = append(activeTimers, tm.ID)
			}
		}
	}
	sp.mu.Unlock()
	sort.Strings(knownWorkers)
	sort.Strings(activeTimers)

	var b strings.Builder
	b.WriteString("# Open tasks index (written by the hub; open memory/tasks/<slug>.md on demand)\n")
	if len(names) == 0 {
		b.WriteString("\n(no open tasks)\n")
		return b.String()
	}
	b.WriteString("# Format: slug | Goal | Pointers | Next\n\n")
	for _, name := range names {
		slug := strings.TrimSuffix(name, ".md")
		rawBytes, err := os.ReadFile(filepath.Join(tasksDir, name))
		if err != nil {
			continue
		}
		row := parseTaskIndexRow(slug, string(rawBytes), knownWorkers, activeTimers)
		fmt.Fprintf(&b, "- %s | %s | %s | %s\n", row.Slug, row.Goal, row.Pointers, row.Next)
	}
	return b.String()
}

// writeTasksIndex atomically regenerates memory/tasks/index.md from open
// memory/tasks/<slug>.md files (skipping the write when content is unchanged so
// file mtime and HTTP ETags stay stable).
func (sp *Super) writeTasksIndex() {
	sp.writeTasksIndexInternal(true)
}

// refreshTasksIndex regenerates memory/tasks/index.md only when memory/tasks/
// already exists on disk, avoiding creating stray directories in bare unit tests.
func (sp *Super) refreshTasksIndex() {
	sp.writeTasksIndexInternal(false)
}

func (sp *Super) writeTasksIndexInternal(createDir bool) {
	if sp == nil {
		return
	}
	sp.taskIndexWriteMu.Lock()
	defer sp.taskIndexWriteMu.Unlock()
	sp.mu.Lock()
	dir := sp.dir
	sp.mu.Unlock()
	if dir == "" {
		return
	}
	tasksDir := filepath.Join(sp.memDir(), "tasks")
	if !createDir {
		if fi, err := os.Stat(tasksDir); err != nil || !fi.IsDir() {
			return
		}
	} else {
		if err := os.MkdirAll(tasksDir, 0o700); err != nil {
			return
		}
	}
	body := []byte(sp.renderTasksIndexBody())
	dst := filepath.Join(tasksDir, tasksIndexFile)
	if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, body) {
		return
	}
	tmp, err := os.CreateTemp(tasksDir, "index-*.tmp")
	if err != nil {
		_ = os.WriteFile(dst, body, 0o600)
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	_ = tmp.Chmod(0o600)
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		_ = os.WriteFile(dst, body, 0o600)
	}
}

// openTasks lists memory/tasks/*.md (excluding hub-maintained index.md and done/).
func (sp *Super) openTasks() []string {
	m, _ := filepath.Glob(filepath.Join(sp.memDir(), "tasks", "*.md"))
	out := []string{}
	for _, p := range m {
		base := filepath.Base(p)
		if isTasksIndexName(base) {
			continue
		}
		out = append(out, base)
	}
	sort.Strings(out)
	return out
}

// upFrontSize is what every session reads up front (excluding messages.md), in bytes:
// instructions.md, notes/index.md, tasks/index.md (and legacy memory.md until migrated).
// Individual memory/tasks/<slug>.md files are loaded on demand and audited per-file.
func (sp *Super) upFrontSize() int64 {
	var n int64
	add := func(p string) {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			n += fi.Size()
		}
	}
	dir := sp.memDir()
	add(filepath.Join(dir, "instructions.md"))
	add(filepath.Join(dir, "notes", "index.md"))
	add(filepath.Join(dir, "tasks", tasksIndexFile))
	add(filepath.Join(sp.routerDir(), "memory.md")) // the old single file, until migrated
	return n
}

type memFileStat struct {
	Path  string
	Kind  string // "up_front" | "task" | "note"
	Bytes int64
	Limit int64
}

type memoryBudgetReport struct {
	UpFrontBytes  int64
	UpFrontLimit  int64
	MessagesBytes int64
	OpenTasks     int
	UpFrontFiles  []memFileStat
	Oversized     []memFileStat
}

func (r memoryBudgetReport) HasViolations() bool {
	return r.UpFrontBytes > r.UpFrontLimit || len(r.Oversized) > 0
}

func formatMemoryKB(n int64) string {
	return fmt.Sprintf("%.1f KB", float64(n)/1024.0)
}

func (r memoryBudgetReport) formatUpFrontBreakdown() string {
	if len(r.UpFrontFiles) == 0 {
		return ""
	}
	parts := make([]string, 0, len(r.UpFrontFiles))
	for _, f := range r.UpFrontFiles {
		parts = append(parts, fmt.Sprintf("%s (%s)", f.Path, formatMemoryKB(f.Bytes)))
	}
	return strings.Join(parts, ", ")
}

func (r memoryBudgetReport) formatOversized() string {
	if len(r.Oversized) == 0 {
		return ""
	}
	parts := make([]string, 0, len(r.Oversized))
	for _, f := range r.Oversized {
		parts = append(parts, fmt.Sprintf("%s (%s > %s)", f.Path, formatMemoryKB(f.Bytes), formatMemoryKB(f.Limit)))
	}
	return strings.Join(parts, ", ")
}

func (r memoryBudgetReport) dreamStatsLine() string {
	var b strings.Builder
	fmt.Fprintf(&b, "- %s up-front %s / %s", dreamVolumePrefix, formatMemoryKB(r.UpFrontBytes), formatMemoryKB(r.UpFrontLimit))
	if r.UpFrontBytes > r.UpFrontLimit {
		b.WriteString(" (over budget)")
	}
	if bd := r.formatUpFrontBreakdown(); bd != "" {
		fmt.Fprintf(&b, " [%s]", bd)
	}
	fmt.Fprintf(&b, "; messages %s; open tasks %d", formatMemoryKB(r.MessagesBytes), r.OpenTasks)
	if len(r.Oversized) > 0 {
		fmt.Fprintf(&b, "; oversized: %s", r.formatOversized())
	}
	b.WriteString(".")
	return b.String()
}

func (r memoryBudgetReport) handoverWarningZH() string {
	var parts []string
	if r.UpFrontBytes > r.UpFrontLimit {
		parts = append(parts, fmt.Sprintf("前置记忆 %s 超过 %s 上限", formatMemoryKB(r.UpFrontBytes), formatMemoryKB(r.UpFrontLimit)))
	}
	if len(r.Oversized) > 0 {
		names := make([]string, 0, len(r.Oversized))
		for _, f := range r.Oversized {
			names = append(names, fmt.Sprintf("%s %s", f.Path, formatMemoryKB(f.Bytes)))
		}
		parts = append(parts, "超标文件："+strings.Join(names, "、"))
	}
	return strings.Join(parts, "；")
}

func isDreamStatsLine(l string) bool {
	for _, p := range []string{dreamVolumePrefix, dreamVolumePrefixZH} {
		if _, ok := trimDreamPrefix(l, p); ok {
			return true
		}
	}
	return false
}

// auditMemoryBudget computes up-front memory usage against upFrontBudget
// and checks every open task (>taskFileBudget) and top-level topic note (>noteFileBudget).
func (sp *Super) auditMemoryBudget() memoryBudgetReport {
	rep := memoryBudgetReport{
		UpFrontLimit:  upFrontBudget,
		MessagesBytes: sp.messagesSize(),
	}
	dir := sp.memDir()
	addUpFront := func(rel, abs string) {
		if fi, err := os.Stat(abs); err == nil && !fi.IsDir() {
			rep.UpFrontBytes += fi.Size()
			rep.UpFrontFiles = append(rep.UpFrontFiles, memFileStat{
				Path:  rel,
				Kind:  "up_front",
				Bytes: fi.Size(),
				Limit: upFrontBudget,
			})
		}
	}
	addUpFront("instructions.md", filepath.Join(dir, "instructions.md"))
	addUpFront("notes/index.md", filepath.Join(dir, "notes", "index.md"))
	addUpFront(tasksIndexRelPath, filepath.Join(dir, "tasks", tasksIndexFile))
	addUpFront("memory.md", filepath.Join(sp.routerDir(), "memory.md"))
	sort.Slice(rep.UpFrontFiles, func(i, j int) bool {
		if rep.UpFrontFiles[i].Bytes != rep.UpFrontFiles[j].Bytes {
			return rep.UpFrontFiles[i].Bytes > rep.UpFrontFiles[j].Bytes
		}
		return rep.UpFrontFiles[i].Path < rep.UpFrontFiles[j].Path
	})

	tasks := sp.openTasks()
	rep.OpenTasks = len(tasks)
	for _, name := range tasks {
		p := filepath.Join(dir, "tasks", name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > taskFileBudget {
			rep.Oversized = append(rep.Oversized, memFileStat{
				Path:  "tasks/" + name,
				Kind:  "task",
				Bytes: fi.Size(),
				Limit: taskFileBudget,
			})
		}
	}

	if noteMatches, _ := filepath.Glob(filepath.Join(dir, "notes", "*.md")); len(noteMatches) > 0 {
		for _, p := range noteMatches {
			base := filepath.Base(p)
			if strings.EqualFold(base, "index.md") {
				continue
			}
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > noteFileBudget {
				rep.Oversized = append(rep.Oversized, memFileStat{
					Path:  "notes/" + base,
					Kind:  "note",
					Bytes: fi.Size(),
					Limit: noteFileBudget,
				})
			}
		}
	}

	sort.Slice(rep.Oversized, func(i, j int) bool {
		if rep.Oversized[i].Bytes != rep.Oversized[j].Bytes {
			return rep.Oversized[i].Bytes > rep.Oversized[j].Bytes
		}
		return rep.Oversized[i].Path < rep.Oversized[j].Path
	})
	return rep
}

// writeDreamNoteMetadata inventories top-level topic notes without opening them.
func (sp *Super) writeDreamNoteMetadata(b *strings.Builder) {
	writeNoteMetadata(b, filepath.Join(sp.memDir(), "notes"), "\n\n## Topic note metadata\n\n")
}

// writeNoteMetadata lists the top-level topic notes in dir by path, size and
// modification time under header, without opening them; nothing for none.
func writeNoteMetadata(b *strings.Builder, dir, header string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	wroteHeader := false
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || strings.HasPrefix(name, ".") ||
			!strings.EqualFold(filepath.Ext(name), ".md") || strings.EqualFold(name, "index.md") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if !wroteHeader {
			b.WriteString(header)
			wroteHeader = true
		}
		fmt.Fprintf(b, "- %q | %d bytes | modified %s\n", "notes/"+name, info.Size(), info.ModTime().UTC().Format(time.RFC3339Nano))
	}
}

// messagesSize is the size of memory/messages.md (written automatically by the hub).
func (sp *Super) messagesSize() int64 {
	if fi, err := os.Stat(filepath.Join(sp.memDir(), "messages.md")); err == nil {
		return fi.Size()
	}
	return 0
}

// loadedSize is everything a session reads up front (upFrontSize + messages.md), in bytes.
func (sp *Super) loadedSize() int64 {
	return sp.upFrontSize() + sp.messagesSize()
}

func (sp *Super) legacyMemory() bool {
	return isFile(filepath.Join(sp.routerDir(), "memory.md"))
}

const migrateNote = "Legacy memory.md/memory-archive.md found: migrate contents into memory/ (per ROUTER.md), then delete those two files."

const (
	routerUnflushedReasonIdleCold    = "idle_cold_cache"
	routerUnflushedReasonQuotaSwitch = "quota_switch"
)

// routerUnflushedPrev records a previous router session replaced without a
// memory-flush handover (a lightweight long-idle rotation, a lost session that
// could not be resumed, or a 0-quota cold switch) so the replacement session's
// first prompt can carry one-shot pickup context and direct pointers to its
// archived transcript/history.
type routerUnflushedPrev struct {
	Kind       string
	Session    string
	Format     string
	HistoryRef string
	Transcript string
	Reason     string // Ended.Reason: idle_cold_cache, quota_switch or routerInterruptedReason
}

func (p *routerUnflushedPrev) hasRef() bool {
	return p != nil && (p.HistoryRef != "" || p.Session != "" || p.Transcript != "")
}

func (p *routerUnflushedPrev) startNote(memPrefix string) string {
	return p.startNoteWithExcerpt(memPrefix, true)
}

func (p *routerUnflushedPrev) startNoteWithExcerpt(memPrefix string, hasExcerpt bool) string {
	if p == nil {
		return ""
	}
	if strings.TrimSpace(memPrefix) == "" {
		memPrefix = "memory"
	}
	msgPath := memPrefix + "/messages.md"
	lead := "Previous session was rotated lightly after long idle without a memory flush"
	interrupted := p.Reason == routerInterruptedReason
	if interrupted {
		lead = "Previous session was cut off unexpectedly (shutdown or crash) and could not be resumed, so it never handed over to memory"
	}
	var refs []string
	if p.HistoryRef != "" {
		refs = append(refs, "history "+p.HistoryRef)
	}
	if p.Session != "" {
		refs = append(refs, "session "+p.Session)
	}
	if p.Transcript != "" {
		refs = append(refs, "transcript: "+p.Transcript)
	} else if p.Kind != "" {
		refs = append(refs, "kind "+p.Kind)
	}
	if p.Reason == routerUnflushedReasonQuotaSwitch {
		if len(refs) == 0 && !hasExcerpt {
			return ""
		}
		refPart := ""
		extraRead := ""
		if len(refs) > 0 {
			refPart = " (" + strings.Join(refs, ", ") + ")"
			if p.Transcript != "" {
				extraRead = "read the tail of that transcript"
			} else {
				extraRead = "check that session's history"
			}
		}
		if hasExcerpt {
			if extraRead != "" {
				return fmt.Sprintf("Previous session cold-switched due to quota exhaustion without a memory handover%s. First skim the pre-switch unflushed context below (%s if deeper context is needed); if any unsaved decisions, rules, facts, or task updates are missing from %s/, record them into %s/ while or after handling the events below.\n", refPart, extraRead, memPrefix, memPrefix)
			}
			return fmt.Sprintf("Previous session cold-switched due to quota exhaustion without a memory handover. First skim the pre-switch unflushed context below; if any unsaved decisions, rules, facts, or task updates are missing from %s/, record them into %s/ while or after handling the events below.\n", memPrefix, memPrefix)
		}
		return fmt.Sprintf("Previous session cold-switched due to quota exhaustion without a memory handover%s. If recent context is missing from %s/messages.md, %s and record any unsaved decisions, rules, facts, or task updates into %s/ while or after handling the events below.\n", refPart, memPrefix, extraRead, memPrefix)
	}
	switch {
	case p.Transcript != "":
		return fmt.Sprintf("%s (%s). If the incoming message references recent details missing from %s, read the tail of that transcript first.\n", lead, strings.Join(refs, ", "), msgPath)
	case interrupted:
		return fmt.Sprintf("%s; its transcript is not available, so recent details may be missing from %s.\n", lead, msgPath)
	case len(refs) == 0:
		return ""
	}
	return fmt.Sprintf("%s (%s). If the incoming message references recent details missing from %s, check that session's history first.\n", lead, strings.Join(refs, ", "), msgPath)
}

// sessionStart is the preamble of a fresh session's first prompt.
func (sp *Super) sessionStart() string {
	sp.refreshTasksIndex()
	rep := sp.auditMemoryBudget()

	sp.mu.Lock()
	var prevUnflushed *routerUnflushedPrev
	var prevSnapshot string
	var excludeTrigIDs map[string]bool
	if sp.routerPrevUnflushed != nil {
		cp := *sp.routerPrevUnflushed
		prevUnflushed = &cp
		if cp.Reason == routerUnflushedReasonQuotaSwitch {
			excludeTrigIDs = sp.queuedRouterTriggerIDsLocked()
		} else {
			prevSnapshot = sp.unflushedConversationSnapshotLocked(unflushedInjectTurns, unflushedSnapshotMaxBytes)
		}
	}
	sp.mu.Unlock()

	var prevExcerpt string
	if prevUnflushed != nil {
		if prevUnflushed.Reason == routerUnflushedReasonQuotaSwitch {
			prevExcerpt = sp.coldSwitchTranscriptTail(prevUnflushed, excludeTrigIDs, coldSwitchTailMaxMessages, coldSwitchTailMaxBytes)
			if prevExcerpt == "" {
				sp.mu.Lock()
				prevExcerpt = sp.unflushedConversationSnapshotLocked(unflushedInjectTurns, unflushedSnapshotMaxBytes)
				sp.mu.Unlock()
			}
		} else {
			prevExcerpt = prevSnapshot
		}
	}

	rdir := sp.resolvedRouterDir()
	mdir := sp.resolvedMemDir()
	routerDocPath := routerMasterFile
	memPrefix := "memory"
	if rdir != "" {
		routerDocPath = filepath.ToSlash(filepath.Join(rdir, routerMasterFile))
	}
	if mdir != "" {
		memPrefix = filepath.ToSlash(mdir)
	}

	inlineMem, unreadPaths := buildSessionStartInlineMemory(mdir, memPrefix, sessionStartInlineMaxFileBytes, sessionStartInlineMaxTotalBytes)

	var b strings.Builder
	fmt.Fprintf(&b, "[calico] Session start. If ROUTER.md is not already loaded in your project instructions, read %s; then read %s/instructions.md, %s/notes/index.md, %s/tasks/index.md, %s/messages.md (skip any file already inlined below). Open individual %s/tasks/<slug>.md files only on demand. Then handle the events below.\n",
		routerDocPath, memPrefix, memPrefix, memPrefix, memPrefix, memPrefix)
	legacy := sp.legacyMemory()
	if legacy {
		legacyPath := "memory.md"
		if rdir != "" {
			legacyPath = filepath.ToSlash(filepath.Join(rdir, "memory.md"))
		}
		fmt.Fprintf(&b, "Also read %s. %s Do that once these events are handled.\n", legacyPath, migrateNote)
	}
	if rep.OpenTasks > 0 {
		fmt.Fprintf(&b, "%d open task(s) indexed.\n", rep.OpenTasks)
	} else {
		b.WriteString("There are no open tasks.\n")
	}
	if inlineMem != "" {
		if len(unreadPaths) > 0 {
			fmt.Fprintf(&b, "Not inlined (read on demand): %s.\n", strings.Join(unreadPaths, ", "))
		}
		b.WriteString(inlineMem)
	}
	if note := prevUnflushed.startNoteWithExcerpt(memPrefix, prevExcerpt != ""); note != "" {
		b.WriteString(note)
	}
	b.WriteString(prevExcerpt)
	return b.String()
}

// memFiles lists the memory directory for the web UI (relative paths).
func (sp *Super) memFiles() []*memFile {
	var out []*memFile
	root := sp.memDir()
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		if f := readMemFile(p); f != nil {
			rel, _ := filepath.Rel(root, p)
			f.Name = filepath.ToSlash(rel)
			out = append(out, f)
		}
		return nil
	})
	for _, name := range []string{"memory.md", "memory-archive.md"} {
		if f := readMemFile(filepath.Join(sp.routerDir(), name)); f != nil {
			f.Name, f.Legacy = name, true
			out = append(out, f)
		}
	}
	return out
}

// memoryRules lets Calico (and its unattended dream session) keep memory/ and
// run read-only lookups without asking: by relative and absolute/resolved path.
func memoryRules(dir string) []string {
	paths := []string{"memory/**", "dreams/**", "memory.md", "memory-archive.md"}
	r := appendMemoryFileRules(nil, paths...)
	r = append(r, "Read(dream/**)")
	dirs := dedupCleanPaths(dir)
	for _, d := range dirs {
		abs := "/" + strings.TrimPrefix(d, "/") // Claude Code writes absolute paths as //path
		for _, p := range paths {
			r = appendMemoryFileRules(r, "/"+abs+"/"+p)
		}
		r = append(r, "Read(/"+abs+"/dream/**)")
	}
	bases := append([]string{""}, dirs...)
	for i, base := range bases {
		if i > 0 {
			base += "/"
		}
		r = append(r, "Bash(mkdir -p "+base+"memory:*)", "Bash(mv "+base+"memory:*)", "Bash(rm "+base+"memory.md:*)", "Bash(rm "+base+"memory-archive.md:*)")
	}
	for _, c := range []string{"ls", "find", "du", "df", "wc", "cat", "head", "tail", "sort", "grep", "stat", "echo", "date"} {
		r = append(r, "Bash("+c+":*)")
	}
	// Read-only git inspection for memory/dream inventory when AskPermissions is enabled.
	r = append(r, "Bash(git status:*)", "Bash(git worktree list:*)", "Bash(git branch:*)")
	return r
}

// appendMemoryFileRules appends Read, Edit and Write rules for each Claude
// permission path in paths to r.
func appendMemoryFileRules(r []string, paths ...string) []string {
	for _, p := range paths {
		r = append(r, "Read("+p+")", "Edit("+p+")", "Write("+p+")")
	}
	return r
}

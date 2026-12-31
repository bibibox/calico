package calico

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	logjson "github.com/segmentio/encoding/json"
)

func thoughtSummary(text string) string {
	line := firstMeaningfulLine(text)
	if line == "" {
		return ""
	}
	line = strings.ReplaceAll(line, "**", "")
	line = strings.ReplaceAll(line, "__", "")
	line = strings.ReplaceAll(line, "`", "")
	line = strings.TrimSpace(line)
	runes := []rune(line)
	if len(runes) > 84 {
		return strings.TrimSpace(string(runes[:84])) + "…"
	}
	return line
}

func toolCategory(name string, sub *SubagentCall) string {
	if sub != nil {
		return "subagent"
	}
	low := strings.ToLower(strings.TrimSpace(name))
	switch low {
	case "invoke_subagent", "agent", "task", "spawn_agent", "swarm", "define_subagent", "manage_subagents":
		return "subagent"
	case "read_file", "read", "fs.read", "view_file", "view_file_outline", "view_code_item", "list_dir", "cat":
		return "read"
	case "grep_search", "grep", "glob", "find_by_name", "workspace.search", "search", "ripgrep", "rg":
		return "search"
	case "edit_file", "edit", "multiedit", "multi_edit", "write_file", "write", "write_to_file",
		"replace_file_content", "multi_replace_file_content", "fs.patch", "fs.write", "apply_patch", "notebookedit":
		return "edit"
	case "run_command", "bash", "local_shell_call", "exec_command", "shell", "terminal.exec", "execute",
		"command_status", "send_command_input":
		return "command"
	case "search_web", "websearch", "webfetch", "read_url_content", "fetch":
		return "web"
	case "update_steps", "todowrite", "todo_write", "update_plan":
		return ""
	}
	if strings.Contains(low, "read") || strings.Contains(low, "view_file") {
		return "read"
	}
	if strings.Contains(low, "grep") || strings.Contains(low, "search") || strings.Contains(low, "find") || strings.Contains(low, "glob") {
		return "search"
	}
	if strings.Contains(low, "edit") || strings.Contains(low, "patch") || strings.Contains(low, "write") || strings.Contains(low, "replace") {
		return "edit"
	}
	if strings.Contains(low, "bash") || strings.Contains(low, "shell") || strings.Contains(low, "exec") || strings.Contains(low, "command") || strings.Contains(low, "terminal") {
		return "command"
	}
	return ""
}

// toolFallbackCategory names what toolCategory leaves open, so every tool call carries a category of the
// hub's and no client guesses one: a plan, then the names the client used to know, else other.
func toolFallbackCategory(name string) string {
	low := strings.ToLower(strings.TrimSpace(name))
	switch {
	case isPlanToolName(name):
		return "plan"
	case low == "open_file":
		return "read"
	case low == "codebase_search":
		return "search"
	case low == "send_message":
		return "subagent"
	case strings.Contains(low, "web"):
		return "web"
	}
	return "other"
}

func acpKindCategory(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "read":
		return "read"
	case "search":
		return "search"
	case "edit", "delete", "move", "write":
		return "edit"
	case "execute", "command", "shell":
		return "command"
	case "fetch", "web":
		return "web"
	}
	return ""
}

func diffStatFromUnified(diff string) *DiffStat {
	if strings.TrimSpace(diff) == "" {
		return nil
	}
	var add, del int
	for _, l := range strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(l, "+++") || strings.HasPrefix(l, "---") || strings.HasPrefix(l, "@@") {
			continue
		}
		if strings.HasPrefix(l, "+") {
			add++
		} else if strings.HasPrefix(l, "-") {
			del++
		}
	}
	if add == 0 && del == 0 {
		return nil
	}
	return &DiffStat{Added: add, Removed: del}
}

func buildUnifiedDiff(oldText, newText string, limit int) (string, *DiffStat) {
	oldNorm := strings.ReplaceAll(oldText, "\r\n", "\n")
	newNorm := strings.ReplaceAll(newText, "\r\n", "\n")
	if oldNorm == newNorm {
		return "", nil
	}
	var oldLines, newLines []string
	if oldNorm != "" {
		oldLines = strings.Split(oldNorm, "\n")
	}
	if newNorm != "" {
		newLines = strings.Split(newNorm, "\n")
	}
	pref := 0
	for pref < len(oldLines) && pref < len(newLines) && oldLines[pref] == newLines[pref] {
		pref++
	}
	suff := 0
	for suff < len(oldLines)-pref && suff < len(newLines)-pref &&
		oldLines[len(oldLines)-1-suff] == newLines[len(newLines)-1-suff] {
		suff++
	}
	delSlice := oldLines[pref : len(oldLines)-suff]
	addSlice := newLines[pref : len(newLines)-suff]
	if len(delSlice) == 0 && len(addSlice) == 0 {
		return "", nil
	}
	ctxBefore := min(2, pref)
	ctxAfter := min(2, suff)
	oldStart := pref - ctxBefore + 1
	newStart := pref - ctxBefore + 1
	oldCount := ctxBefore + len(delSlice) + ctxAfter
	newCount := ctxBefore + len(addSlice) + ctxAfter
	var b strings.Builder
	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@", oldStart, oldCount, newStart, newCount)
	for i := pref - ctxBefore; i < pref; i++ {
		b.WriteString("\n ")
		b.WriteString(oldLines[i])
	}
	for _, l := range delSlice {
		b.WriteString("\n-")
		b.WriteString(l)
	}
	for _, l := range addSlice {
		b.WriteString("\n+")
		b.WriteString(l)
	}
	for i := len(oldLines) - suff; i < len(oldLines)-suff+ctxAfter; i++ {
		b.WriteString("\n ")
		b.WriteString(oldLines[i])
	}
	if limit <= 0 {
		limit = maxDiff
	}
	return clip(b.String(), limit), &DiffStat{Added: len(addSlice), Removed: len(delSlice)}
}

func parseApplyPatchDiff(patch string, limit int) (target, diff string, stat *DiffStat) {
	norm := strings.ReplaceAll(patch, "\r\n", "\n")
	var files []string
	var lines []string
	var add, del int
	for _, l := range strings.Split(norm, "\n") {
		switch {
		case strings.HasPrefix(l, "*** Update File: "):
			f := strings.TrimSpace(strings.TrimPrefix(l, "*** Update File: "))
			if f != "" {
				files = append(files, f)
				lines = append(lines, "@@ "+f+" @@")
			}
		case strings.HasPrefix(l, "*** Add File: "):
			f := strings.TrimSpace(strings.TrimPrefix(l, "*** Add File: "))
			if f != "" {
				files = append(files, f)
				lines = append(lines, "@@ +"+f+" @@")
			}
		case strings.HasPrefix(l, "*** Delete File: "):
			f := strings.TrimSpace(strings.TrimPrefix(l, "*** Delete File: "))
			if f != "" {
				files = append(files, f)
				lines = append(lines, "@@ -"+f+" @@")
			}
		case strings.HasPrefix(l, "@@"):
			lines = append(lines, l)
		case strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++"):
			add++
			lines = append(lines, l)
		case strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---"):
			del++
			lines = append(lines, l)
		case strings.HasPrefix(l, " "):
			lines = append(lines, l)
		}
	}
	if len(files) > 0 {
		target = strings.Join(files, ", ")
	}
	if add > 0 || del > 0 {
		stat = &DiffStat{Added: add, Removed: del}
	}
	if len(lines) > 0 {
		if limit <= 0 {
			limit = maxDiff
		}
		diff = clip(strings.Join(lines, "\n"), limit)
	}
	return target, diff, stat
}

func extractToolDiff(name string, m map[string]any, plain string) (target, diff string, stat *DiffStat) {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "apply_patch" {
		rawPatch := plain
		if rawPatch == "" && m != nil {
			rawPatch = argString(m, "patch", "input", "content", "diff")
		}
		if rawPatch != "" {
			return parseApplyPatchDiff(rawPatch, maxDiff)
		}
		return "", "", nil
	}
	if m == nil {
		return "", "", nil
	}
	switch low {
	case "edit_file", "edit", "replace_file_content", "fs.patch":
		oldStr := argString(m, "Target", "old_string", "oldString", "TargetContent", "oldText", "old_text")
		newStr := argString(m, "Replacement", "new_string", "newString", "ReplacementContent", "newText", "new_text")
		if oldStr != "" || newStr != "" {
			d, st := buildUnifiedDiff(oldStr, newStr, maxDiff)
			return "", d, st
		}
	case "write_file", "write", "write_to_file", "fs.write":
		content := argString(m, "Content", "content", "CodeContent")
		if content != "" {
			lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
			d, st := buildUnifiedDiff("", content, maxDiff)
			if st == nil && len(lines) > 0 {
				st = &DiffStat{Added: len(lines)}
			}
			return "", d, st
		}
	}
	return "", "", nil
}

var (
	subagentIDRe = regexp.MustCompile(`"(?:conversationId|agentId|conversation_id|agent_id)"\s*:\s*"([^"]+)"`)
	uuidPrefixRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// unwrapArgValue decodes Antigravity's JSON-encoded string parameter values
// (e.g. "\"ls -la\"" → "ls -la", "[{...}]" → []any{...}).
func unwrapArgValue(v any) any {
	s, ok := v.(string)
	if !ok || len(s) < 2 {
		return v
	}
	trimmed := strings.TrimSpace(s)
	if len(trimmed) < 2 {
		return v
	}
	if trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		var inner string
		if json.Unmarshal([]byte(trimmed), &inner) == nil {
			return inner
		}
	}
	if (trimmed[0] == '[' && trimmed[len(trimmed)-1] == ']') || (trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}') {
		var inner any
		if json.Unmarshal([]byte(trimmed), &inner) == nil {
			return inner
		}
	}
	return v
}

func parseToolArgs(raw json.RawMessage) (map[string]any, string) {
	if len(raw) == 0 {
		return nil, ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			if json.Unmarshal([]byte(s), &m) != nil {
				return nil, strings.TrimSpace(s)
			}
		} else {
			return nil, ""
		}
	}
	if m == nil {
		return nil, ""
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = unwrapArgValue(v)
	}
	return out, ""
}

func lookupArg(m map[string]any, keys ...string) (any, bool) {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			return v, true
		}
	}
	for _, k := range keys {
		for mk, mv := range m {
			if strings.EqualFold(mk, k) {
				return mv, true
			}
		}
	}
	return nil, false
}

func scalarString(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case []any:
		parts := make([]string, 0, len(x))
		for _, p := range x {
			if s := scalarString(p); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ", ")
	}
	return ""
}

func argString(m map[string]any, keys ...string) string {
	v, ok := lookupArg(m, keys...)
	if !ok {
		return ""
	}
	return scalarString(v)
}

func shortRef(s string) string {
	s = strings.TrimSpace(s)
	if uuidPrefixRe.MatchString(s) {
		return s[:8]
	}
	return s
}

func firstMeaningfulLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		l = strings.TrimLeft(l, "#>-*• ")
		l = strings.TrimSpace(l)
		if l != "" {
			return oneLine(l)
		}
	}
	return ""
}

func hasExecDirectivePrefix(s string) bool {
	s = strings.TrimSpace(s)
	low := strings.ToLower(s)
	return strings.HasPrefix(low, "// @exec") ||
		strings.HasPrefix(low, "//@exec") ||
		strings.HasPrefix(low, "/* @exec") ||
		strings.HasPrefix(low, "/*@exec") ||
		strings.HasPrefix(low, "# @exec") ||
		strings.HasPrefix(low, "#@exec")
}

// firstCodeIntentLine skips leading execution control directives (e.g.
// `// @exec: {"yield_time_ms": ...}`, `/* @exec ... */`, `# @exec: ...`) and
// comment headers to extract the first concrete intent line from a code snippet.
func firstCodeIntentLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	inBlock := false
	for _, raw := range strings.Split(s, "\n") {
		l := strings.TrimSpace(raw)
		if l == "" {
			continue
		}
		if inBlock {
			if idx := strings.Index(l, "*/"); idx >= 0 {
				inBlock = false
				l = strings.TrimSpace(l[idx+2:])
				if l == "" {
					continue
				}
			} else {
				continue
			}
		}
		if strings.HasPrefix(l, "/*") {
			if idx := strings.Index(l, "*/"); idx >= 0 {
				l = strings.TrimSpace(l[idx+2:])
				if l == "" {
					continue
				}
			} else {
				inBlock = true
				continue
			}
		}
		low := strings.ToLower(l)
		if strings.HasPrefix(low, "//") || strings.HasPrefix(low, "# @") || strings.HasPrefix(low, "#@") {
			continue
		}
		return oneLine(l)
	}
	return ""
}

func stripCodeKeyPrefix(s string) (body string, hadPrefix bool) {
	trimmed := strings.TrimSpace(s)
	low := strings.ToLower(trimmed)
	for _, p := range []string{"code:", "script:"} {
		if strings.HasPrefix(low, p) {
			return strings.TrimSpace(trimmed[len(p):]), true
		}
	}
	return trimmed, false
}

// isCodeModeBoilerplate detects Code Mode tool inputs wrapped in execution
// directives (`// @exec: ...`) or JS/TS orchestration scaffolding (`code: const ...`).
func isCodeModeBoilerplate(inp string) bool {
	trimmed := strings.TrimSpace(inp)
	if trimmed == "" {
		return false
	}
	if hasExecDirectivePrefix(trimmed) {
		return true
	}
	body, hadCodePrefix := stripCodeKeyPrefix(trimmed)
	if body == "" {
		return hadCodePrefix
	}
	if hasExecDirectivePrefix(body) {
		return true
	}
	low := strings.ToLower(body)
	for _, p := range []string{"const ", "let ", "var ", "async ", "await ", "import ", "function "} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	if hadCodePrefix && (strings.HasPrefix(low, "//") || strings.HasPrefix(low, "/*")) {
		return true
	}
	return false
}

// semanticACPTitleTarget extracts a clean target phrase from a descriptive ACP
// tool title (e.g. "Read: SKILL.md (+2)" -> "SKILL.md (+2)"), returning "" for
// generic/placeholder titles that add no target detail beyond the step verb.
func semanticACPTitleTarget(title, category string) string {
	t := strings.TrimSpace(title)
	if t == "" || t == doubaoPlaceholderTool {
		return ""
	}
	low := strings.ToLower(t)
	switch low {
	case "tool", "code", "exec", "execute", "command", "bash", "shell",
		"read", "read_file", "edit", "edit_file", "write", "write_file",
		"search", "grep", "glob", "fetch", "web":
		return ""
	}
	// Strip redundant verb prefix already conveyed by the timeline step category.
	if idx := strings.Index(t, ":"); idx > 0 && idx < 16 {
		prefix := strings.ToLower(strings.TrimSpace(t[:idx]))
		rest := strings.TrimSpace(t[idx+1:])
		if rest != "" {
			strip := false
			switch category {
			case "read":
				strip = prefix == "read" || prefix == "view" || prefix == "cat"
			case "search":
				strip = prefix == "search" || prefix == "grep" || prefix == "glob" || prefix == "find"
			case "edit":
				strip = prefix == "edit" || prefix == "write" || prefix == "patch" || prefix == "delete" || prefix == "move"
			case "command":
				strip = prefix == "bash" || prefix == "shell" || prefix == "run" || prefix == "exec" || prefix == "execute" || prefix == "command"
			case "web":
				strip = prefix == "web" || prefix == "fetch" || prefix == "websearch" || prefix == "webfetch"
			}
			if strip {
				return rest
			}
		}
	}
	return t
}

func acpToolSummary(title, category, input string, locs []string) (summary, detail string) {
	var paths []string
	for _, p := range locs {
		if p = strings.TrimSpace(p); p != "" {
			paths = append(paths, p)
		}
	}
	inp := strings.TrimSpace(input)
	if inp == "" {
		if len(paths) > 0 {
			return clip(strings.Join(paths, ", "), maxInput), ""
		}
		if sem := semanticACPTitleTarget(title, category); sem != "" {
			return clip(sem, maxInput), ""
		}
		return "", ""
	}
	if isCodeModeBoilerplate(inp) {
		body, _ := stripCodeKeyPrefix(inp)
		intent := firstCodeIntentLine(body)
		if sem := semanticACPTitleTarget(title, category); sem != "" {
			if intent != "" && intent != sem {
				detail = clip(body, maxDetail)
			}
			return clip(sem, maxInput), detail
		}
		if len(paths) > 0 {
			if intent != "" {
				detail = clip(body, maxDetail)
			}
			return clip(strings.Join(paths, ", "), maxInput), detail
		}
		if intent != "" {
			if intent != body {
				detail = clip(body, maxDetail)
			}
			return clip(intent, maxInput), detail
		}
		return "", ""
	}
	return clip(inp, maxInput), ""
}

func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}

func isLongParamKey(k string) bool {
	switch strings.ToLower(k) {
	case "prompt", "message", "brief", "systemprompt", "system_prompt", "description", "content", "replacement", "target", "script", "text", "body":
		return true
	}
	return false
}

// formatToolDetail renders structured tool parameters as clean readable lines
// (scalar metadata first, multi-line prose fields last) instead of raw escaped JSON.
func formatToolDetail(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		if strings.EqualFold(k, "toolSummary") {
			continue
		}
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		li, lj := isLongParamKey(keys[i]), isLongParamKey(keys[j])
		if li != lj {
			return !li
		}
		return strings.ToLower(keys[i]) < strings.ToLower(keys[j])
	})
	var b strings.Builder
	for _, k := range keys {
		v := m[k]
		if v == nil {
			continue
		}
		var val string
		var multiline bool
		switch x := v.(type) {
		case string:
			val = strings.TrimSpace(x)
			multiline = strings.Contains(val, "\n") || len(val) > 100
		case float64, bool:
			val = scalarString(x)
		default:
			if jb, err := json.MarshalIndent(x, "", "  "); err == nil {
				val = string(jb)
				multiline = strings.Contains(val, "\n")
			}
		}
		if val == "" {
			continue
		}
		if b.Len() > 0 {
			if multiline {
				b.WriteString("\n\n")
			} else {
				b.WriteString("\n")
			}
		}
		if multiline {
			b.WriteString(k)
			b.WriteString(":\n")
			b.WriteString(val)
		} else {
			b.WriteString(k)
			b.WriteString(": ")
			b.WriteString(val)
		}
		if b.Len() >= maxDetail {
			break
		}
	}
	return clip(b.String(), maxDetail)
}

func subagentOf(name string, m map[string]any) (*SubagentCall, string) {
	lower := strings.ToLower(strings.TrimSpace(name))
	var typ, role, prompt, model string
	switch lower {
	case "invoke_subagent":
		typ = argString(m, "TypeName", "type_name", "subagent_type", "type")
		role = argString(m, "Role", "role", "description", "name")
		prompt = argString(m, "Prompt", "prompt", "message", "brief")
		model = argString(m, "Model", "model")
	case "agent", "task":
		typ = argString(m, "subagent_type", "TypeName", "type")
		role = argString(m, "description", "name", "Role", "role")
		prompt = argString(m, "prompt", "Prompt", "message")
		model = argString(m, "model", "Model")
	case "spawn_agent":
		typ = argString(m, "agent_type", "subagent_type", "type")
		role = argString(m, "task_name", "nickname", "role", "name", "description")
		prompt = argString(m, "message", "prompt", "Prompt")
		if codexSealed(prompt) { // Codex v2 hands the task over encrypted: nothing to show
			prompt = ""
		}
		model = argString(m, "model")
	case "swarm":
		if !strings.EqualFold(argString(m, "action"), "add") {
			return nil, ""
		}
		typ = "swarm"
		role = argString(m, "name")
		prompt = argString(m, "brief", "prompt")
		model = argString(m, "model")
	default:
		return nil, ""
	}
	if strings.EqualFold(model, "inherit") {
		model = ""
	}
	if typ == "" && role == "" && prompt == "" {
		return nil, ""
	}
	sub := &SubagentCall{
		Type:   clip(typ, 64),
		Role:   clip(role, 120),
		Prompt: clip(prompt, maxDetail),
		Model:  clip(model, 64),
	}
	summary := firstMeaningfulLine(prompt)
	if summary == "" {
		summary = joinNonEmpty(" · ", role, typ)
	}
	return sub, clip(summary, 180)
}

// codexSealed: s is a Fernet token, how Codex v2 passes text between agents, not text to show.
func codexSealed(s string) bool {
	return strings.HasPrefix(s, "gAAAAA") && !strings.ContainsAny(s, " \n")
}

// readPlan accepts both the native tool arguments and ACP's JSON array.
func (m *Message) readPlan(input any) bool {
	if args, ok := input.(map[string]any); ok {
		input, _ = lookupArg(args, "steps", "todos", "plan", "items")
	}
	items, _ := input.([]any)
	var steps []planStep
	var active string
	for _, item := range items {
		step, _ := item.(map[string]any)
		title := argString(step, "title", "content", "step", "activeForm")
		if title == "" {
			continue
		}
		status := strings.ToLower(argString(step, "status"))
		if active == "" && (status == "in_progress" || status == "active" || status == "running") {
			active = argString(step, "activeForm")
		}
		steps = append(steps, planStep{Content: title, Status: status})
	}
	if len(steps) == 0 {
		return false
	}
	m.setPlan(steps, active)
	return true
}

// setPlan normalizes statuses and keeps the summary and detail older clients read.
func (m *Message) setPlan(steps []planStep, active string) {
	done := 0
	lines := make([]string, len(steps))
	for i := range steps {
		s := &steps[i]
		var mark string
		switch strings.ToLower(strings.TrimSpace(s.Status)) {
		case "done", "completed":
			s.Status, mark = "completed", "[x]"
			done++
		case "in_progress", "inprogress", "running", "active":
			s.Status, mark = "in_progress", "[>]"
			if active == "" {
				active = s.Content
			}
		case "skipped", "cancelled", "canceled":
			s.Status, mark = "skipped", "[-]"
		case "failed", "error":
			s.Status, mark = "failed", "[!]"
		default:
			s.Status, mark = "pending", "[ ]"
		}
		lines[i] = mark + " " + s.Content
	}
	head := fmt.Sprintf("%d/%d", done, len(steps))
	if active != "" {
		head += " · " + active
	} else if done == len(steps) {
		head += " · 全部完成"
	}
	m.PlanSteps = steps
	m.Input, m.Detail = clip(head, maxInput), clip(strings.Join(lines, "\n"), maxDetail)
	m.Summary = m.Input
}

func buildToolMessage(name string, raw json.RawMessage) *Message {
	msg := &Message{Kind: "tool", Name: name}
	m, plain := parseToolArgs(raw)
	if isPlanToolName(name) && name != planTool { // Claude's incremental calls go through takePlan
		var input any = m
		if m == nil {
			input = unwrapArgValue(orStr(plain, string(raw)))
		}
		if msg.readPlan(input) {
			return msg
		}
	}
	if tTarget, tDiff, tStat := extractToolDiff(name, m, plain); tDiff != "" || tStat != nil || tTarget != "" {
		msg.Diff = tDiff
		msg.DiffStat = tStat
		if tTarget != "" && m == nil {
			msg.Input = clip(tTarget, maxInput)
			msg.Summary = msg.Input
			msg.Category = toolCategory(name, nil)
			return msg
		}
	}
	if m == nil {
		cleanPlain := plain
		if hasExecDirectivePrefix(plain) {
			cleanPlain = firstCodeIntentLine(plain)
			if cleanPlain != plain && plain != "" {
				msg.Detail = clip(plain, maxDetail)
			}
		}
		msg.Input = clip(cleanPlain, maxInput)
		msg.Summary = msg.Input
		msg.Category = toolCategory(name, nil)
		return msg
	}
	if sub, summary := subagentOf(name, m); sub != nil {
		msg.Input = summary
		msg.Summary = summary
		msg.Subagent = sub
		msg.Category = "subagent"
		return msg
	}
	msg.Category = toolCategory(name, nil)
	if msg.Category == "command" {
		msg.Label = clip(firstMeaningfulLine(orStr(argString(m, "description"), argString(m, "toolSummary"))), maxInput) // Claude's, agy's
	}
	if strings.EqualFold(name, "SendMessage") {
		msg.To = argString(m, "to", "recipient")
	}
	msg.sent = agentMail(name, m)

	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "generate_image":
		imgName := argString(m, "ImageName", "image_name", "name")
		ratio := argString(m, "AspectRatio", "aspect_ratio")
		prompt := firstMeaningfulLine(argString(m, "Prompt", "prompt"))
		head := imgName
		if ratio != "" {
			if head != "" {
				head += " (" + ratio + ")"
			} else {
				head = ratio
			}
		}
		msg.Input = clip(joinNonEmpty(" · ", head, prompt), maxInput)
		msg.Detail = formatToolDetail(m)
		return msg
	case "send_message":
		rcpt := shortRef(argString(m, "Recipient", "recipient", "to", "target"))
		body := firstMeaningfulLine(argString(m, "Message", "message", "content", "text"))
		if rcpt != "" {
			rcpt = "→ " + rcpt
		}
		msg.Input = clip(joinNonEmpty(" · ", rcpt, body), maxInput)
		msg.Detail = formatToolDetail(m)
		return msg
	case "define_subagent":
		n := argString(m, "Name", "name")
		desc := firstMeaningfulLine(argString(m, "Description", "description"))
		msg.Input = clip(joinNonEmpty(" · ", n, desc), maxInput)
		msg.Detail = formatToolDetail(m)
		return msg
	case "manage_subagents":
		act := argString(m, "Action", "action")
		var ids []string
		if rawIDs, ok := lookupArg(m, "ConversationIds", "conversation_ids", "ids"); ok {
			if arr, ok := rawIDs.([]any); ok {
				for _, x := range arr {
					if s := shortRef(scalarString(x)); s != "" {
						ids = append(ids, s)
					}
				}
			}
		}
		msg.Input = clip(joinNonEmpty(" · ", act, strings.Join(ids, ", ")), maxInput)
		if len(m) > 1 {
			msg.Detail = formatToolDetail(m)
		}
		return msg
	case "manage_task":
		act := argString(m, "Action", "action")
		tid := shortRef(argString(m, "TaskId", "task_id"))
		inp := firstMeaningfulLine(argString(m, "Input", "input"))
		msg.Input = clip(joinNonEmpty(" · ", act, tid, inp), maxInput)
		if inp != "" || len(m) > 2 {
			msg.Detail = formatToolDetail(m)
		}
		return msg
	case "schedule":
		cron := argString(m, "CronExpression", "cron_expression")
		dur := argString(m, "DurationSeconds", "duration_seconds")
		prompt := firstMeaningfulLine(argString(m, "Prompt", "prompt"))
		when := cron
		if when == "" && dur != "" {
			when = "in " + dur + "s"
		}
		msg.Input = clip(joinNonEmpty(" · ", when, prompt), maxInput)
		msg.Detail = formatToolDetail(m)
		return msg
	case "ask_question":
		if rawQs, ok := lookupArg(m, "questions"); ok {
			if arr, ok := rawQs.([]any); ok && len(arr) > 0 {
				if q0, ok := arr[0].(map[string]any); ok {
					if q := firstMeaningfulLine(argString(q0, "question")); q != "" {
						msg.Input = clip(q, maxInput)
						msg.Detail = formatToolDetail(m)
						return msg
					}
				}
			}
		}
	case "search_web":
		q := argString(m, "query", "Query")
		dom := argString(m, "domain", "Domain")
		if dom != "" && q != "" {
			q += " (" + dom + ")"
		}
		if q != "" {
			msg.Input = clip(q, maxInput)
			return msg
		}
	case "swarm":
		act := argString(m, "action")
		nm := argString(m, "name", "title")
		mod := argString(m, "model")
		msg.Input = clip(joinNonEmpty(" · ", act, nm, mod), maxInput)
		if len(m) > 2 || argString(m, "brief") != "" {
			msg.Detail = formatToolDetail(m)
		}
		return msg
	}

	// Tier 1: concrete command / path / search target / URL.
	for _, k := range []string{"command", "cmd", "CommandLine", "file_path", "path", "Path", "AbsolutePath", "TargetFile", "pattern", "Query", "query", "url", "Url"} {
		v, ok := m[k]
		if !ok {
			continue
		}
		var s string
		switch x := v.(type) {
		case string:
			s = strings.TrimSpace(x)
		case []any:
			parts := make([]string, 0, len(x))
			for _, p := range x {
				if ps, ok := p.(string); ok {
					parts = append(parts, ps)
				}
			}
			s = strings.Join(parts, " ")
		}
		if s == "" {
			continue
		}
		msg.Input = clip(s, maxInput)
		if (k == "command" || k == "cmd" || k == "CommandLine") && (len(s) > maxInput || strings.Contains(s, "\n")) {
			msg.Detail = clip(s, maxDetail)
		}
		return msg
	}

	// Tier 2: human-readable descriptive parameter (case-insensitive).
	for _, k := range []string{"toolSummary", "description", "title", "summary", "message", "prompt", "brief", "text", "task", "question", "action", "name"} {
		if v := argString(m, k); v != "" {
			msg.Input = clip(firstMeaningfulLine(v), maxInput)
			if len(m) > 1 || strings.Contains(v, "\n") || len(v) > maxInput {
				msg.Detail = formatToolDetail(m)
			}
			return msg
		}
	}

	// Fallback: synthesize a compact key: value preview instead of dumping raw JSON.
	keys := make([]string, 0, len(m))
	for k := range m {
		if strings.EqualFold(k, "toolSummary") {
			continue
		}
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		li, lj := isLongParamKey(keys[i]), isLongParamKey(keys[j])
		if li != lj {
			return !li
		}
		return strings.ToLower(keys[i]) < strings.ToLower(keys[j])
	})
	var parts []string
	for _, k := range keys {
		rawVal := scalarString(m[k])
		isCodeKey := strings.EqualFold(k, "code") || strings.EqualFold(k, "script")
		var val string
		if isCodeKey || hasExecDirectivePrefix(rawVal) {
			val = firstCodeIntentLine(rawVal)
		} else {
			val = shortRef(firstMeaningfulLine(rawVal))
		}
		if val == "" {
			continue
		}
		if len(keys) == 1 && isCodeKey {
			parts = append(parts, clip(val, 80))
		} else {
			parts = append(parts, k+": "+clip(val, 60))
		}
		if len(parts) >= 3 {
			break
		}
	}
	if len(parts) > 0 {
		msg.Input = clip(strings.Join(parts, " · "), maxInput)
		msg.Detail = formatToolDetail(m)
		return msg
	}
	msg.Detail = formatToolDetail(m)
	return msg
}

func attachToolOutput(m *Message, output string, isErr bool) {
	if m == nil {
		return
	}
	m.Output = clip(output, maxOutput)
	m.Error = isErr
	if isErr {
		m.Status = "error"
	} else {
		m.Status = "done"
	}
	if m.Subagent != nil && m.Subagent.ID == "" {
		if match := subagentIDRe.FindStringSubmatch(output); match != nil {
			m.Subagent.ID = match[1]
		}
	}
}

func toolSummary(name string, raw json.RawMessage) string {
	return buildToolMessage(name, raw).Input
}

// codexFileChange reads a patch Codex applied (FileChange; in code mode an exec runs it, with no edit
// call of its own to show): each file it touched is an edit step, its lines counted from the patch.
// One an apply_patch call already shows is left to that call.
func (t *transcript) codexFileChange(raw json.RawMessage, tsMs int64) bool {
	var it struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		Status  string `json:"status"`
		Changes map[string]struct {
			Type        string `json:"type"`
			UnifiedDiff string `json:"unified_diff"`
			Content     string `json:"content"`
			MovePath    string `json:"move_path"`
		} `json:"changes"`
	}
	if logjson.Unmarshal(raw, &it) != nil || it.Type != "FileChange" || it.Status != "completed" || len(it.Changes) == 0 {
		return false
	}
	if m := t.tools[it.ID]; m != nil && m.DiffStat != nil {
		// A page starting after this call can still emit one message per file.
		if t.pageAt != nil {
			for range it.Changes {
				t.pageAt = append(t.pageAt, t.lineAt)
			}
		}
		return false
	}
	paths := make([]string, 0, len(it.Changes))
	for p := range it.Changes {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	t.noteRawAssistant(tsMs)
	t.markTurnAssistantsInterim()
	for _, p := range paths {
		c := it.Changes[p]
		m := &Message{Kind: "tool", Name: "apply_patch", Category: "edit", Status: "done", StartedAt: tsMs}
		m.Input = clip(orStr(c.MovePath, p), maxInput)
		m.Summary = m.Input
		switch c.Type {
		case "add":
			m.DiffStat = diffStatOf(textLineCount(c.Content), 0)
		case "delete":
			m.DiffStat = diffStatOf(0, textLineCount(c.Content))
		default:
			m.Diff = clipRaw(c.UnifiedDiff, maxDiff)
			m.DiffStat = diffStatOf(diffHunkLines(c.UnifiedDiff))
		}
		t.add(m)
	}
	return true
}

// claudePatchLines counts the lines of the patch Claude Code keeps with an edit's result.
func claudePatchLines(raw json.RawMessage) (added, removed int, ok bool) {
	var res struct {
		StructuredPatch []struct {
			Lines []string `json:"lines"`
		} `json:"structuredPatch"`
	}
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &res) != nil || len(res.StructuredPatch) == 0 {
		return 0, 0, false
	}
	for _, h := range res.StructuredPatch {
		for _, l := range h.Lines {
			switch {
			case strings.HasPrefix(l, "+"):
				added++
			case strings.HasPrefix(l, "-"):
				removed++
			}
		}
	}
	return added, removed, true
}

// diffHunkLines counts a unified diff's added and removed lines inside its hunks, where a removed
// "--x" line reads "---x" and is no file header.
func diffHunkLines(diff string) (added, removed int) {
	in := false
	for _, l := range strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "@@"):
			in = true
		case !in:
		case strings.HasPrefix(l, "+"):
			added++
		case strings.HasPrefix(l, "-"):
			removed++
		}
	}
	return added, removed
}

// textLineCount counts a file's lines: a trailing newline is no extra line.
func textLineCount(s string) int {
	s = strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func diffStatOf(added, removed int) *DiffStat {
	if added+removed == 0 {
		return nil
	}
	return &DiffStat{Added: added, Removed: removed}
}

package calico

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// What fills a session's context, read when asked from what its agent keeps on
// this computer: no model call, no process, nothing over the network.
// Antigravity counts the parts itself. Claude Code and Codex log the fixed
// parts of what they send (the system prompt, tools, skills, memory files), so
// those are estimated from their text and the conversation is what remains of
// the total the agent reports.

// contextPart is one part of the context: a known one by its id
// (contextPartOrder), any other by the agent's own name for it.
type contextPart struct {
	Name   string        `json:"name"`
	Tokens int           `json:"tokens"`
	Items  []contextPart `json:"items,omitempty"` // what it is made of, the largest first
}

type contextParts struct {
	Used      int           `json:"used"`
	Window    int           `json:"window,omitempty"`
	Estimated bool          `json:"estimated,omitempty"` // the parts; the total is the agent's own
	NoTools   bool          `json:"no_tools,omitempty"`  // the log doesn't have the tools (a forked Codex session): they count as messages
	Parts     []contextPart `json:"parts"`               // in contextPartOrder; none: only the total is known
}

// paneContext: GET /api/panes/{id}/context, what fills the context of the agent in a pane.
func (s *Server) paneContext(w http.ResponseWriter, r *http.Request) {
	tr, ok := s.paneTranscript(w, r)
	if !ok {
		return
	}
	out := contextParts{}
	if tr != nil {
		switch tr.format {
		case "agy":
			out = agyContextParts(agyMeter(tr.path))
		case "claude", "codex":
			scan := scanContextLog(tr)
			total := ctxReport{Used: scan.usage.Used, Window: scan.usage.Window, CompactedAt: scan.compactedAt}
			if sl := s.statusLineFor(r.PathValue("id"), tr); sl != nil {
				total = sl.report(total, time.Now())
			}
			out = scan.parts(total.Used, max(total.Window, total.Capacity))
		}
	}
	if out.Parts == nil {
		out.Parts = []contextPart{}
	}
	writeJSON(w, 200, out)
}

// agyPartNames are Antigravity's names for the parts, by the ids they go under.
var agyPartNames = map[string]string{
	"Chat Messages": "messages", "System Prompt": "system", "Tools": "tools", "Mcp Tools": "mcp",
	"Skills": "skills", "Rules": "rules", "Subagents": "agents", "Plugins": "plugins",
}

// agyContextParts reads the parts off Antigravity's context meter: field 3
// holds one 3.1 for each, 1 = its name, 4 = its tokens, 5 = what it is made of
// (1 = name, 3 = tokens). Its messages come one by one under names that say
// nothing ("10: GENERIC"), so they stay one part.
func agyContextParts(meter []byte) contextParts {
	out := contextParts{Used: pbVarint(meter, 1), Window: pbVarint(meter, 4)}
	for _, list := range pbBytes(meter, 3) {
		for _, b := range pbBytes(list, 1) {
			p := contextPart{Name: pbText(b, 1), Tokens: pbVarint(b, 4)}
			if id := agyPartNames[p.Name]; id != "" {
				p.Name = id
			}
			if items := pbBytes(b, 5); len(items) > 1 && p.Name != "messages" {
				for _, it := range items {
					p.Items = append(p.Items, contextPart{Name: pbText(it, 1), Tokens: pbVarint(it, 3)})
				}
			}
			out.Parts = append(out.Parts, p)
		}
	}
	sortContextParts(out.Parts)
	return out
}

func pbText(b []byte, num int) string {
	if v := pbBytes(b, num); len(v) > 0 {
		return string(v[0])
	}
	return ""
}

// contextPartOrder keeps a part in its place, and so by its neighbors,
// whatever its size: its color (.ctx-breakdown in 12h-session-head.css) is
// picked to be told from theirs.
var contextPartOrder = []string{"messages", "tools", "system", "skills", "files", "rules", "mcp", "memory", "permissions", "agents", "plugins"}

// sortContextParts puts the known parts in their order, any other after them,
// and the largest first in each.
func sortContextParts(parts []contextPart) {
	place := func(p contextPart) int {
		if i := slices.Index(contextPartOrder, p.Name); i >= 0 {
			return i
		}
		return len(contextPartOrder)
	}
	slices.SortStableFunc(parts, func(a, b contextPart) int { return cmp.Compare(place(a), place(b)) })
	for _, p := range parts {
		slices.SortStableFunc(p.Items, func(a, b contextPart) int { return cmp.Compare(b.Tokens, a.Tokens) })
	}
}

// contextScan is what a Claude Code or Codex log says of the context its next
// request carries.
type contextScan struct {
	usage       ctxUsage
	compactedAt int64
	fixed       map[string][]contextPart // a part's id: what it is made of
	hasTools    bool
	toolsUpdate bool   // Codex: the next tools logged change the ones there are
	prompt      string // Codex: the system prompt, logged again as a message
}

// scanContextLog reads the whole history tr shows, a fork's from its source on,
// parsing only the lines that can matter: 35 MB takes about 0.1s.
func scanContextLog(tr *transcript) *contextScan {
	c := &contextScan{fixed: map[string][]contextPart{}}
	base, ok := tr.history()
	if !ok {
		return c
	}
	f, _, err := openLog(tr.path)
	if err != nil {
		return c
	}
	defer f.Close()
	var src io.Reader = f
	if base != nil {
		h := &histFile{base: base, leaf: f}
		defer h.Close()
		src = h
	}
	line, marks := c.claudeLine, []string{`"usage"`, `"api-request-shape"`, `"compact_boundary"`, `"skill_listing"`, `"instructions"`, `"agent_listing_delta"`, `"mcp_instructions_delta"`}
	if tr.format == "codex" {
		line, marks = c.codexLine, []string{`"token_count"`, `"session_meta"`, `"compacted"`, `"additional_tools"`, `"developer"`, `# AGENTS.md`}
	}
	r := bufio.NewReaderSize(src, 1<<20)
	for {
		b, err := r.ReadBytes('\n')
		if err != nil { // the end, or a line still being written
			return c
		}
		if slices.ContainsFunc(marks, func(m string) bool { return bytes.Contains(b, []byte(m)) }) {
			line(b)
		}
	}
}

func (c *contextScan) claudeLine(line []byte) {
	var e struct {
		Type       string          `json:"type"`
		Subtype    string          `json:"subtype"`
		Timestamp  string          `json:"timestamp"`
		Sidechain  bool            `json:"isSidechain"`
		Shape      json.RawMessage `json:"shape"`
		Attachment json.RawMessage `json:"attachment"`
	}
	if json.Unmarshal(line, &e) != nil || e.Sidechain {
		return
	}
	switch {
	case e.Type == "assistant":
		c.usage.applyLine("claude", line)
	case e.Type == "system" && e.Subtype == "compact_boundary":
		// What was listed in the conversation went with it, and is listed again after; the memory files stay.
		c.usage, c.compactedAt = ctxUsage{}, parseTimestampMs(e.Timestamp)
		for _, id := range []string{"skills", "agents", "mcp_notes"} {
			delete(c.fixed, id)
		}
	case e.Type == "api-request-shape": // what a request carries ahead of the conversation, logged when it changes
		var s struct {
			System []struct {
				Text string `json:"text"`
			} `json:"system"`
			Tools []json.RawMessage `json:"tools"`
		}
		if json.Unmarshal(e.Shape, &s) != nil {
			return
		}
		n := 0
		for _, t := range s.System {
			n += estimateTokens(t.Text)
		}
		c.fixed["system"] = []contextPart{{Tokens: n}}
		c.setTools(s.Tools, false)
	case e.Type == "attachment":
		c.claudeAttachment(e.Attachment)
	}
}

func (c *contextScan) claudeAttachment(raw json.RawMessage) {
	var a struct {
		Type    string `json:"type"`
		Initial bool   `json:"isInitial"`
	}
	if json.Unmarshal(raw, &a) != nil {
		return
	}
	switch a.Type {
	case "skill_listing":
		var v struct {
			Content string `json:"content"`
		}
		if json.Unmarshal(raw, &v) != nil {
			return
		}
		if a.Initial {
			delete(c.fixed, "skills")
		}
		c.fixed["skills"] = append(c.fixed["skills"], listedParts(v.Content)...)
	case "instructions":
		var v struct {
			Changed bool `json:"changed"` // only what changed since, as on a resume; else all of them
			Files   []struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			} `json:"files"`
			Removed []string `json:"removed"`
		}
		if json.Unmarshal(raw, &v) != nil {
			return
		}
		files := []contextPart{}
		for _, f := range v.Files {
			files = append(files, contextPart{Name: f.Path, Tokens: estimateTokens(f.Content)})
		}
		if !v.Changed {
			delete(c.fixed, "files")
		}
		c.updateParts("files", files, v.Removed)
	case "agent_listing_delta":
		var v struct {
			Added   []string `json:"addedTypes"`
			Lines   []string `json:"addedLines"`
			Removed []string `json:"removedTypes"`
		}
		if json.Unmarshal(raw, &v) != nil {
			return
		}
		if a.Initial {
			delete(c.fixed, "agents")
		}
		c.updateParts("agents", namedParts(v.Added, v.Lines), v.Removed)
	case "mcp_instructions_delta":
		var v struct {
			Added   []string `json:"addedNames"`
			Blocks  []string `json:"addedBlocks"`
			Removed []string `json:"removedNames"`
		}
		if json.Unmarshal(raw, &v) == nil {
			c.updateParts("mcp_notes", namedParts(v.Added, v.Blocks), v.Removed)
		}
	}
}

// namedParts are the entries of a list logged as names and their texts.
func namedParts(names, texts []string) (out []contextPart) {
	for i, name := range names {
		if i < len(texts) {
			out = append(out, contextPart{Name: name, Tokens: estimateTokens(texts[i])})
		}
	}
	return out
}

// updateParts folds a change into the list part id is made of: a name given again replaces its last.
func (c *contextScan) updateParts(id string, changed []contextPart, removed []string) {
	c.fixed[id] = append(slices.DeleteFunc(c.fixed[id], func(p contextPart) bool {
		return slices.Contains(removed, p.Name) || slices.ContainsFunc(changed, func(q contextPart) bool { return q.Name == p.Name })
	}), changed...)
}

// setTools takes the tools a request carries, or with update those that change
// in them: an MCP server's apart from the agent's own. Codex groups its own in
// namespaces.
func (c *contextScan) setTools(raw []json.RawMessage, update bool) {
	got := map[string][]contextPart{}
	var add func(raw json.RawMessage, space string)
	add = func(raw json.RawMessage, space string) {
		var t struct {
			Type  string            `json:"type"`
			Name  string            `json:"name"`
			Tools []json.RawMessage `json:"tools"`
		}
		if json.Unmarshal(raw, &t) != nil {
			return
		}
		if len(t.Tools) > 0 {
			for _, sub := range t.Tools {
				add(sub, t.Name)
			}
			return
		}
		id, name := "tools", cmp.Or(t.Name, t.Type)
		full, mcp := strings.CutPrefix(name, "mcp__")
		if server, ok := strings.CutPrefix(space, "mcp__"); ok {
			full, mcp = server+"__"+name, true
		}
		if mcp {
			id, name = "mcp", strings.Replace(full, "__", " · ", 1)
		}
		got[id] = append(got[id], contextPart{Name: name, Tokens: estimateTokens(string(raw))})
	}
	for _, t := range raw {
		add(t, "")
	}
	if update {
		c.updateParts("tools", got["tools"], nil)
		c.updateParts("mcp", got["mcp"], nil)
		return
	}
	c.hasTools, c.fixed["tools"], c.fixed["mcp"] = true, got["tools"], got["mcp"]
}

func (c *contextScan) codexLine(line []byte) {
	var e struct {
		Type      string          `json:"type"`
		Timestamp string          `json:"timestamp"`
		Payload   json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(line, &e) != nil {
		return
	}
	switch e.Type {
	case "event_msg":
		c.usage.applyLine("codex", line)
	case "session_meta":
		var m struct {
			Base struct {
				Text string `json:"text"`
			} `json:"base_instructions"`
		}
		if c.prompt == "" && json.Unmarshal(e.Payload, &m) == nil && m.Base.Text != "" { // a fork's log has its parent's too, after its own
			c.prompt = m.Base.Text
			c.fixed["system"] = []contextPart{{Tokens: estimateTokens(c.prompt)}}
		}
	case "compacted": // the conversation starts over from this history, the fixed parts in it
		var p struct {
			History []json.RawMessage `json:"replacement_history"`
		}
		if json.Unmarshal(e.Payload, &p) != nil {
			return
		}
		c.usage, c.compactedAt = ctxUsage{}, parseTimestampMs(e.Timestamp)
		c.fixed = map[string][]contextPart{"system": c.fixed["system"], "tools": c.fixed["tools"], "mcp": c.fixed["mcp"]}
		for _, it := range p.History {
			c.codexItem(it)
		}
	case "response_item":
		c.codexItem(e.Payload)
	}
}

func (c *contextScan) codexItem(raw json.RawMessage) {
	var it struct {
		Type    string            `json:"type"`
		Role    string            `json:"role"`
		Tools   []json.RawMessage `json:"tools"`
		Content json.RawMessage   `json:"content"`
	}
	if json.Unmarshal(raw, &it) != nil {
		return
	}
	if it.Type == "additional_tools" {
		c.setTools(it.Tools, c.toolsUpdate)
		c.toolsUpdate = false
		return
	}
	var content []struct {
		Text string `json:"text"`
	}
	if it.Type != "message" || it.Role != "developer" && it.Role != "user" || json.Unmarshal(it.Content, &content) != nil {
		return
	}
	for _, t := range content {
		text := strings.TrimSpace(t.Text)
		add := func(id string, parts ...contextPart) { c.fixed[id] = append(c.fixed[id], parts...) }
		if it.Role == "user" {
			if strings.HasPrefix(text, "# AGENTS.md") {
				add("files", contextPart{Name: "AGENTS.md", Tokens: estimateTokens(text)})
			}
			continue
		}
		switch {
		case strings.HasPrefix(text, "This is an incremental tools update."):
			c.toolsUpdate = true
		case strings.HasPrefix(text, "<skills_instructions>"):
			add("skills", listedParts(text)...)
		case strings.HasPrefix(text, "<permissions instructions>"):
			add("permissions", contextPart{Tokens: estimateTokens(text)})
		case strings.HasPrefix(text, "## Memory"):
			add("memory", contextPart{Tokens: estimateTokens(text)})
		}
	}
}

// parts is the context by part: the fixed ones as estimated, scaled down
// should they pass the total, and the conversation as the rest of it.
func (c *contextScan) parts(used, window int) contextParts {
	out := contextParts{Used: used, Window: window}
	if used <= 0 || len(c.fixed["system"]) == 0 {
		return out
	}
	out.Estimated, out.NoTools = true, !c.hasTools
	sum, fixed := 0, maps.Clone(c.fixed)
	delete(fixed, "mcp_notes")
	if notes := c.fixed["mcp_notes"]; len(notes) > 0 { // how to use the MCP servers' tools goes with them
		all := contextPart{}
		for _, it := range notes {
			all.Tokens += it.Tokens
		}
		fixed["mcp"] = append(slices.Clone(fixed["mcp"]), all)
	}
	for id, items := range fixed {
		p := contextPart{Name: id}
		for _, it := range items {
			p.Tokens += it.Tokens
		}
		if p.Tokens == 0 {
			continue
		}
		if len(items) > 1 || items[0].Name != "" {
			p.Items = items
		}
		sum += p.Tokens
		out.Parts = append(out.Parts, p)
	}
	if sum > used {
		scaled := 0
		for i := range out.Parts {
			p := &out.Parts[i]
			p.Tokens = p.Tokens * used / sum
			scaled += p.Tokens
			for j := range p.Items {
				p.Items[j].Tokens = p.Items[j].Tokens * used / sum
			}
		}
		sum = scaled
	}
	out.Parts = append(out.Parts, contextPart{Name: "messages", Tokens: used - sum})
	sortContextParts(out.Parts)
	return out
}

var listedNameRe = regexp.MustCompile(`^- ([\w./-]+(?::[\w./-]+)*)(?:: | \(|$)`)

// listedParts splits a list of skills ("- name: description", a description
// may run over several lines) into its entries; what precedes the first has no name.
func listedParts(text string) (out []contextPart) {
	name, from := "", 0
	flush := func(to int) {
		if n := estimateTokens(text[from:to]); n > 0 {
			out = append(out, contextPart{Name: name, Tokens: n})
		}
	}
	for at := 0; at < len(text); {
		end := len(text)
		if i := strings.IndexByte(text[at:], '\n'); i >= 0 {
			end = at + i + 1
		}
		if m := listedNameRe.FindStringSubmatch(strings.TrimRight(text[at:end], "\n")); m != nil {
			flush(at)
			name, from = m[1], at
		}
		at = end
	}
	flush(len(text))
	return out
}

// estimateTokens: 4 ASCII characters a token, 1.5 of any other. Against what
// Claude and Codex counted themselves, it came within about a fifth for a
// part and 11% for a whole first request.
func estimateTokens(s string) int {
	ascii, other := 0, 0
	for _, r := range s {
		if r < 0x80 {
			ascii++
		} else {
			other++
		}
	}
	return (ascii*3 + other*8 + 11) / 12
}

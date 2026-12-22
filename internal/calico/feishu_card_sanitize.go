package calico

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// bareIPv6URLRe matches a bare URL whose host is a bracketed IPv6 literal,
// e.g. http://[2001:db8:1234:5678::abcd]:8443 (RFC 3849 documentation
// prefix) or https://[2001:db8::1]:8443/path?x=1. It deliberately requires
// the bracketed-IPv6 host form, so ordinary IPv4 URLs and Markdown links
// such as [项目文档](https://docs.example.com/calico/) are never touched.
var bareIPv6URLRe = regexp.MustCompile(
	`[A-Za-z][A-Za-z0-9+.-]*://\[[0-9a-fA-F]{1,4}(?::[0-9a-fA-F]{0,4})+(?:%[^\]\s]+)?\](?::[0-9]{1,5})?(?:/[^\s，。；、）)】\]"'<>]*)?`,
)

// bareIPv6HostRe matches a bare bracketed IPv6 endpoint without a scheme,
// e.g. [2001:db8:1234:5678::abcd]:8443. At least one colon inside the
// brackets is required so ordinary bracketed words like [note] are safe.
var bareIPv6HostRe = regexp.MustCompile(
	`\[[0-9a-fA-F]{1,4}(?::[0-9a-fA-F]{0,4})+\](?::[0-9]{1,5})?`,
)

var (
	feishuFenceOpenRe         = regexp.MustCompile("^( {0,3})(`{3,}|~{3,})(.*)$")
	feishuATXHeadingRe        = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(.+?)(?:[ \t]+#+[ \t]*)?$`)
	feishuHRRuleRe            = regexp.MustCompile(`^ {0,3}(?:[-*_](?:\s*[-*_]){2,}|={3,})\s*$`)
	feishuTaskItemRe          = regexp.MustCompile(`^([ \t]*)[-*+•][ \t]+\[([ xX])\][ \t]+(.*)$`)
	feishuQuoteLineRe         = regexp.MustCompile(`^ {0,3}>\s?(.*)$`)
	feishuCalloutHeadRe       = regexp.MustCompile(`(?i)^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\](?:\s+(.*))?$`)
	feishuMetricsSepRe        = regexp.MustCompile(`^\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?$`)
	feishuMetricsBulletRe     = regexp.MustCompile(`^[-*•]\s+`)
	feishuMetricsColonRe      = regexp.MustCompile(`^([^:：]+?)\s*[:：]\s*(.+)$`)
	feishuStepItemRe          = regexp.MustCompile(`^(?:(?:[-*•]|\d+[.)])\s+)?\[([xX~*! ])\]\s+(.+)$`)
	feishuHTMLCardTitleAttrRe = regexp.MustCompile(`(?i)^title=(?:"([^"]*)"|'([^']*)'|(\S+))$`)
	feishuSVGTitleRe          = regexp.MustCompile(`(?is)<title\b[^>]*>(.*?)</title>`)
	feishuAriaLabelRe         = regexp.MustCompile(`(?i)\baria-label\s*=\s*(?:"([^"]+)"|'([^']+)')`)
	feishuHTMLHeadingRe       = regexp.MustCompile(`(?is)<h[12]\b[^>]*>(.*?)</h[12]>`)
	feishuMermaidTitleRe      = regexp.MustCompile(`(?i)^\s*(?:accTitle\s*:\s*|title\s+)(.+)$`)
	feishuTableSepRowRe       = regexp.MustCompile(`^\s*\|?\s*:?-{2,}:?\s*(?:\|\s*:?-{2,}:?\s*)+\|?\s*$`)

	feishuDetailsInlineRe = regexp.MustCompile(`(?i)^\s*<details(?:\s+[^>]*)?>\s*(?:<summary(?:\s+[^>]*)?>([\s\S]*?)</summary>)?\s*([\s\S]*?)</details>\s*$`)
	feishuDetailsOpenRe   = regexp.MustCompile(`(?i)^\s*<details(?:\s+[^>]*)?>(?:\s*<summary(?:\s+[^>]*)?>([\s\S]*?)</summary>(?:\s*(.*))?)?\s*$`)
	feishuDetailsCloseRe  = regexp.MustCompile(`(?i)^\s*</details>\s*$`)
	feishuSummaryLineRe   = regexp.MustCompile(`(?i)^\s*<summary(?:\s+[^>]*)?>([\s\S]*?)</summary>\s*$`)

	feishuHTMLCommentRe    = regexp.MustCompile(`<!--[\s\S]*?-->`)
	feishuStyleScriptRe    = regexp.MustCompile(`(?is)<(style|script)\b[^>]*>[\s\S]*?</(?:style|script)>`)
	feishuStyleOpenRe      = regexp.MustCompile(`(?i)^\s*<(style|script)\b[^>]*>`)
	feishuKbdRe            = regexp.MustCompile(`(?i)<kbd\b[^>]*>([^<\n]{1,64})</kbd>`)
	feishuInlineLinkTagRe  = regexp.MustCompile(`(?i)<a\b[^>]*\bhref\s*=\s*(?:"(https?://[^"]+)"|'(https?://[^']+)')[^>]*>([\s\S]*?)</a>`)
	feishuStrongTagRe      = regexp.MustCompile(`(?is)<(?:strong|b)\b[^>]*>([\s\S]*?)</(?:strong|b)>`)
	feishuEmTagRe          = regexp.MustCompile(`(?is)<(?:em|i)\b[^>]*>([\s\S]*?)</(?:em|i)>`)
	feishuDelTagRe         = regexp.MustCompile(`(?is)<(?:del|s)\b[^>]*>([\s\S]*?)</(?:del|s)>`)
	feishuCodeTagRe        = regexp.MustCompile(`(?is)<code\b[^>]*>([\s\S]*?)</code>`)
	feishuMarkTagRe        = regexp.MustCompile(`(?is)<mark\b[^>]*>([\s\S]*?)</mark>`)
	feishuLiOpenTagRe      = regexp.MustCompile(`(?i)<li\b[^>]*>`)
	feishuBlockHTMLTagRe   = regexp.MustCompile(`(?i)</?(?:div|p|section|article|aside|nav|header|footer|main|figure|figcaption|ul|ol|li|dl|dt|dd|table|thead|tbody|tfoot|tr|caption|h[1-6]|pre|blockquote|center)\b[^>]*>`)
	feishuInlineHTMLTagRe  = regexp.MustCompile(`(?i)</?(?:span|th|td|colgroup|col|small|big|sup|sub|u|ins|abbr|cite|dfn|time|details|summary|iframe|svg|canvas|video|audio|img|input|button|form|label|select|option|textarea|style|script)\b[^>]*>`)
	feishuMDImageRe        = regexp.MustCompile(`!\[([^\]\n]*)\]\(([^)\n]+)\)`)
	feishuImageKeyRe       = regexp.MustCompile(`^img_[A-Za-z0-9_-]{4,128}$`)
	feishuInlineParenTexRe = regexp.MustCompile(`\\\(([^\n]+?)\\\)`)
	feishuAnyHTMLTagRe     = regexp.MustCompile(`<[^>]+>`)
	feishuListPrefixRe     = regexp.MustCompile(`^(?:[-*+•]\s|\d+[.)]\s|>)`)
	feishuFeishuOpenTagRe  = regexp.MustCompile(`(?i)<(font|text_tag)\b[^>]*>`)
	feishuFeishuCloseTagRe = regexp.MustCompile(`(?i)</(font|text_tag)\s*>`)
)

type feishuCalloutStyle struct {
	color string
	label string
}

var feishuCalloutStyles = map[string]feishuCalloutStyle{
	"NOTE":      {color: "blue", label: "说明"},
	"TIP":       {color: "green", label: "提示"},
	"IMPORTANT": {color: "purple", label: "重要"},
	"WARNING":   {color: "orange", label: "注意"},
	"CAUTION":   {color: "red", label: "风险"},
}

var feishuStatusTagColors = map[string]string{
	"ok":     "green",
	"warn":   "orange",
	"danger": "red",
	"info":   "blue",
}

const (
	feishuDetailsMaxBodyRunes = 600
	feishuImagePlaceholder    = "<font color='grey'>[图片 · 请在 Calico 查看]</font>"
)

// sanitizeFeishuCardText prepares notification/reply text for a Feishu Card
// JSON 2.0 markdown element:
//  1. Strips naked bracketed IPv6 endpoints (defense-in-depth against leaking
//     internal peer addresses).
//  2. Downgrades Calico Web-UI-only rich blocks and unsupported Markdown/HTML
//     syntax (fenced metrics/steps/svg/mermaid/html-card, GitHub callouts,
//     inline [!ok|warn|danger|info:label] status badges, <details>/<summary>,
//     GFM task checkboxes, ATX headings, <kbd>, ==mark==, LaTeX math,
//     non-img_key Markdown images, raw HTML tags) into clean, idiomatic Feishu
//     Card 2.0 markdown so no raw markup leaks into chats.
//
// Ordinary text, standard Markdown links/tables/code blocks, IPv4 URLs, and
// native Feishu tags (<font>, <text_tag>, <at>, <link>, <br>, <hr>) are
// preserved. The transformation is idempotent.
func sanitizeFeishuCardText(s string) string {
	if s == "" {
		return s
	}
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)

	removedIPv6 := false
	if bareIPv6URLRe.MatchString(s) {
		s = bareIPv6URLRe.ReplaceAllString(s, "")
		removedIPv6 = true
	}
	if bareIPv6HostRe.MatchString(s) {
		s = bareIPv6HostRe.ReplaceAllString(s, "")
		removedIPv6 = true
	}

	s = formatFeishuCardMarkdown(s, removedIPv6, 0)
	return strings.TrimSpace(s)
}

func formatFeishuCardMarkdown(s string, removedIPv6 bool, depth int) string {
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))

	for i := 0; i < len(lines); i++ {
		line := lines[i]

		// 1. Fenced blocks (``` or ~~~).
		if m := feishuFenceOpenRe.FindStringSubmatch(line); m != nil {
			fenceIndent := len(m[1])
			fenceStr := m[2]
			fenceCh := fenceStr[0]
			fenceLen := len(fenceStr)
			info := m[3]
			if !(fenceCh == '`' && strings.ContainsRune(info, '`')) {
				bodyLines := []string{}
				j := i + 1
				for j < len(lines) {
					if isFeishuFenceClose(lines[j], fenceCh, fenceLen) {
						break
					}
					bodyLines = append(bodyLines, stripLeadingSpaces(lines[j], fenceIndent))
					j++
				}
				converted := convertFeishuFencedBlock(info, bodyLines, removedIPv6)
				out = append(out, converted...)
				i = j
				continue
			}
		}

		// 2. Drop multi-line <style>...</style> or <script>...</script> blocks.
		if sm := feishuStyleOpenRe.FindStringSubmatch(line); sm != nil {
			closeTag := "</" + strings.ToLower(sm[1]) + ">"
			if !strings.Contains(strings.ToLower(line), closeTag) {
				j := i + 1
				for j < len(lines) && !strings.Contains(strings.ToLower(lines[j]), closeTag) {
					j++
				}
				i = j
				continue
			}
		}

		// 3. Display math blocks ($$...$$ or \[...\]).
		if mathLines, nextIdx, ok := consumeFeishuMathBlock(lines, i); ok {
			out = append(out, mathLines...)
			i = nextIdx
			continue
		}

		// 4. Collapsible <details>...</details> blocks (inline & multi-line).
		if depth < 4 {
			if m := feishuDetailsInlineRe.FindStringSubmatch(line); m != nil {
				out = append(out, renderFeishuDetailsBlock(m[1], m[2], removedIPv6, depth)...)
				continue
			}
			if m := feishuDetailsOpenRe.FindStringSubmatch(line); m != nil && !strings.Contains(strings.ToLower(m[2]), "</details>") {
				if closeIdx := findMatchingDetailsClose(lines, i); closeIdx > i {
					innerLines := lines[i+1 : closeIdx]
					summary := ""
					var bodyLines []string
					if strings.Contains(strings.ToLower(line), "<summary") {
						summary = m[1]
						if lead := strings.TrimSpace(m[2]); lead != "" {
							bodyLines = append(bodyLines, lead)
						}
						bodyLines = append(bodyLines, innerLines...)
					} else {
						bodyStart := 0
						for bodyStart < len(innerLines) && strings.TrimSpace(innerLines[bodyStart]) == "" {
							bodyStart++
						}
						if bodyStart < len(innerLines) {
							if sm := feishuSummaryLineRe.FindStringSubmatch(innerLines[bodyStart]); sm != nil {
								summary = sm[1]
								bodyStart++
							}
						}
						bodyLines = innerLines[bodyStart:]
					}
					out = append(out, renderFeishuDetailsBlock(summary, strings.Join(bodyLines, "\n"), removedIPv6, depth)...)
					i = closeIdx
					continue
				}
			}
		}

		// 5. Blockquotes & GitHub/Calico callouts (> [!NOTE|TIP|IMPORTANT|WARNING|CAUTION]).
		if m := feishuQuoteLineRe.FindStringSubmatch(line); m != nil {
			qLines := []string{m[1]}
			for i+1 < len(lines) {
				nm := feishuQuoteLineRe.FindStringSubmatch(lines[i+1])
				if nm == nil {
					break
				}
				qLines = append(qLines, nm[1])
				i++
			}
			out = append(out, renderFeishuQuoteBlock(qLines, removedIPv6, depth)...)
			continue
		}

		// 6. Standard GFM tables (natively supported in Feishu Card 2.0 markdown).
		if strings.Contains(line, "|") && i+1 < len(lines) && feishuTableSepRowRe.MatchString(lines[i+1]) {
			out = append(out, sanitizeFeishuInline(line, removedIPv6))
			out = append(out, strings.TrimSpace(lines[i+1]))
			i += 2
			for i < len(lines) && strings.Contains(lines[i], "|") && strings.TrimSpace(lines[i]) != "" {
				out = append(out, sanitizeFeishuInline(lines[i], removedIPv6))
				i++
			}
			i--
			continue
		}

		// 7. Horizontal rules.
		if feishuHRRuleRe.MatchString(line) {
			out = append(out, "---")
			continue
		}

		// 8. ATX headings (# ~ ######) -> bold text (Feishu Card 2.0 style guide).
		if m := feishuATXHeadingRe.FindStringSubmatch(line); m != nil {
			head := strings.TrimSpace(sanitizeFeishuInline(m[1], removedIPv6))
			if head != "" {
				head = stripOuterBold(head)
				out = append(out, "**"+head+"**")
			}
			continue
		}

		// 9. GFM task list items (- [x] / - [ ]).
		if m := feishuTaskItemRe.FindStringSubmatch(line); m != nil {
			indent := strings.ReplaceAll(m[1], "\t", "    ")
			body := strings.TrimSpace(sanitizeFeishuInline(m[3], removedIPv6))
			if m[2] == "x" || m[2] == "X" {
				out = append(out, indent+"- <font color='green'>✓</font> "+body)
			} else {
				out = append(out, indent+"- <font color='grey'>○</font> "+body)
			}
			continue
		}

		// 10. Regular line.
		cleaned := sanitizeFeishuInline(line, removedIPv6)
		// If the original line had content that was entirely stripped (e.g. a
		// bare HTML wrapper tag like <div> or <!-- comment -->), avoid adding
		// spurious blank lines when the previous line is already blank.
		if cleaned == "" && strings.TrimSpace(line) != "" {
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			continue
		}
		out = append(out, cleaned)
	}

	return collapseFeishuExcessBlankLines(out)
}

func isFeishuFenceClose(line string, fenceCh byte, minLen int) bool {
	s := stripLeadingSpaces(line, 3)
	if len(s) < minLen {
		return false
	}
	n := 0
	for n < len(s) && s[n] == fenceCh {
		n++
	}
	if n < minLen {
		return false
	}
	return strings.TrimSpace(s[n:]) == ""
}

func stripLeadingSpaces(s string, max int) string {
	n := 0
	for n < max && n < len(s) && s[n] == ' ' {
		n++
	}
	return s[n:]
}

func parseFenceInfoTokens(info string) (tag string, tokens []string) {
	fields := strings.Fields(strings.TrimSpace(info))
	if len(fields) == 0 {
		return "", nil
	}
	first := strings.ToLower(fields[0])
	if idx := strings.IndexAny(first, "{:"); idx >= 0 {
		first = first[:idx]
	}
	first = strings.TrimPrefix(first, "language-")
	return first, fields
}

func parseFeishuHTMLCardInfo(info string) (title string, ok bool) {
	first, tokens := parseFenceInfoTokens(info)
	if first == "" {
		return "", false
	}
	var rest []string
	switch first {
	case "html-card":
		rest = tokens[1:]
	case "html", "htm":
		matched := false
		for i := 1; i < len(tokens); i++ {
			low := strings.ToLower(tokens[i])
			if !matched && (low == "preview" || low == "card") {
				matched = true
			} else {
				rest = append(rest, tokens[i])
			}
		}
		if !matched {
			return "", false
		}
	default:
		return "", false
	}
	raw := strings.TrimSpace(strings.Join(rest, " "))
	if m := feishuHTMLCardTitleAttrRe.FindStringSubmatch(raw); m != nil {
		for _, g := range m[1:] {
			if g != "" {
				return strings.TrimSpace(g), true
			}
		}
		return "", true
	}
	return raw, true
}

func convertFeishuFencedBlock(info string, bodyLines []string, removedIPv6 bool) []string {
	tag, _ := parseFenceInfoTokens(info)
	rawBody := strings.TrimSpace(strings.Join(bodyLines, "\n"))

	switch tag {
	case "metrics":
		if rendered := renderFeishuMetricsBlock(bodyLines, removedIPv6); len(rendered) > 0 {
			return rendered
		}
		return fallbackCleanLines(bodyLines, removedIPv6)
	case "steps":
		if rendered := renderFeishuStepsBlock(bodyLines, removedIPv6); len(rendered) > 0 {
			return rendered
		}
		return fallbackCleanLines(bodyLines, removedIPv6)
	case "svg":
		return []string{renderFeishuSVGPlaceholder(rawBody)}
	case "mermaid":
		return []string{renderFeishuMermaidPlaceholder(bodyLines)}
	}

	if cardTitle, isHTMLCard := parseFeishuHTMLCardInfo(info); isHTMLCard {
		return []string{renderFeishuHTMLCardPlaceholder(cardTitle, rawBody)}
	}

	// Ordinary code block: keep body verbatim, normalize fence to backticks.
	fenceLen := 3
	for _, bl := range bodyLines {
		run := maxBacktickRun(bl)
		if run >= fenceLen {
			fenceLen = run + 1
		}
	}
	fence := strings.Repeat("`", fenceLen)
	openLine := fence
	if trimmedInfo := strings.TrimSpace(info); trimmedInfo != "" {
		openLine += trimmedInfo
	}
	res := make([]string, 0, len(bodyLines)+2)
	res = append(res, openLine)
	res = append(res, bodyLines...)
	res = append(res, fence)
	return res
}

func maxBacktickRun(s string) int {
	best, cur := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] == '`' {
			cur++
			if cur > best {
				best = cur
			}
		} else {
			cur = 0
		}
	}
	return best
}

func fallbackCleanLines(bodyLines []string, removedIPv6 bool) []string {
	var out []string
	for _, ln := range bodyLines {
		if c := strings.TrimSpace(sanitizeFeishuInline(ln, removedIPv6)); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func splitUnescapedPipes(s string) []string {
	var parts []string
	var cur strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && s[i+1] == '|' {
			cur.WriteByte('|')
			i++
			continue
		}
		if s[i] == '|' {
			parts = append(parts, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(s[i])
	}
	parts = append(parts, strings.TrimSpace(cur.String()))
	return parts
}

func classifyFeishuMetricDeltaColor(delta string) string {
	d := strings.TrimSpace(delta)
	if d == "" {
		return ""
	}
	r, _ := utf8.DecodeRuneInString(d)
	switch r {
	case '+', '↑', '▲', '↗':
		return "green"
	case '-', '−', '↓', '▼', '↘':
		return "red"
	default:
		return "grey"
	}
}

func parseFeishuMetricTone(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "ok":
		return "green"
	case "warn":
		return "orange"
	case "danger":
		return "red"
	default:
		return ""
	}
}

func renderFeishuMetricsBlock(bodyLines []string, removedIPv6 bool) []string {
	var out []string
	for _, rawLine := range bodyLines {
		line := strings.TrimSpace(rawLine)
		line = feishuMetricsBulletRe.ReplaceAllString(line, "")
		if line == "" || feishuMetricsSepRe.MatchString(line) {
			continue
		}
		var label, value, delta, explicitColor string
		if strings.Contains(line, "|") {
			trimmed := strings.TrimPrefix(strings.TrimSuffix(line, "|"), "|")
			parts := splitUnescapedPipes(trimmed)
			if len(parts) < 2 {
				continue
			}
			label = strings.TrimRight(strings.TrimSpace(parts[0]), ":：")
			value = strings.TrimSpace(parts[1])
			tail := parts[2:]
			if len(parts) >= 4 {
				if c := parseFeishuMetricTone(tail[len(tail)-1]); c != "" {
					explicitColor = c
					tail = tail[:len(tail)-1]
				}
			}
			var extras []string
			for _, p := range tail {
				if p != "" {
					extras = append(extras, p)
				}
			}
			delta = strings.Join(extras, " · ")
		} else if cm := feishuMetricsColonRe.FindStringSubmatch(line); cm != nil {
			label = strings.TrimRight(strings.TrimSpace(cm[1]), ":：")
			value = strings.TrimSpace(cm[2])
		} else {
			continue
		}
		label = strings.TrimSpace(sanitizeFeishuInline(label, removedIPv6))
		value = stripOuterBold(strings.TrimSpace(sanitizeFeishuInline(value, removedIPv6)))
		delta = strings.TrimSpace(sanitizeFeishuInline(delta, removedIPv6))
		if label == "" || value == "" {
			continue
		}
		if delta == "" {
			out = append(out, fmt.Sprintf("- %s：**%s**", label, value))
			continue
		}
		autoColor := classifyFeishuMetricDeltaColor(delta)
		if explicitColor != "" {
			if autoColor == "grey" {
				out = append(out, fmt.Sprintf("- %s：**%s** <font color='%s'>· %s</font>", label, value, explicitColor, delta))
			} else {
				out = append(out, fmt.Sprintf("- %s：**%s** <font color='%s'>%s</font>", label, value, explicitColor, delta))
			}
			continue
		}
		if autoColor == "grey" {
			out = append(out, fmt.Sprintf("- %s：**%s** <font color='grey'>· %s</font>", label, value, delta))
		} else {
			out = append(out, fmt.Sprintf("- %s：**%s** <font color='%s'>%s</font>", label, value, autoColor, delta))
		}
	}
	return out
}

func renderFeishuStepsBlock(bodyLines []string, removedIPv6 bool) []string {
	var out []string
	for _, rawLine := range bodyLines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		m := feishuStepItemRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		sig := m[1]
		parts := splitUnescapedPipes(strings.TrimSpace(m[2]))
		title := strings.TrimSpace(sanitizeFeishuInline(parts[0], removedIPv6))
		if title == "" {
			continue
		}
		var notes []string
		for _, p := range parts[1:] {
			if c := strings.TrimSpace(sanitizeFeishuInline(p, removedIPv6)); c != "" {
				notes = append(notes, c)
			}
		}
		note := strings.Join(notes, " · ")

		var badge, titleFmt string
		switch sig {
		case "x", "X":
			badge = "<font color='green'>✓</font>"
			titleFmt = "**" + stripOuterBold(title) + "**"
		case "~", "*":
			badge = "<font color='blue'>▶</font>"
			titleFmt = "**" + stripOuterBold(title) + "**"
		case "!":
			badge = "<font color='red'>✗</font>"
			titleFmt = "**" + stripOuterBold(title) + "**"
		default:
			badge = "<font color='grey'>○</font>"
			titleFmt = title
		}
		if note != "" {
			out = append(out, fmt.Sprintf("%s %s <font color='grey'>· %s</font>", badge, titleFmt, note))
		} else {
			out = append(out, fmt.Sprintf("%s %s", badge, titleFmt))
		}
	}
	return out
}

func renderFeishuSVGPlaceholder(rawBody string) string {
	title := ""
	if m := feishuSVGTitleRe.FindStringSubmatch(rawBody); m != nil {
		title = cleanFeishuPlainTitle(m[1])
	} else if m := feishuAriaLabelRe.FindStringSubmatch(rawBody); m != nil {
		for _, g := range m[1:] {
			if g != "" {
				title = cleanFeishuPlainTitle(g)
				break
			}
		}
	}
	if title != "" {
		return fmt.Sprintf("> <font color='grey'>[SVG 图表：%s · 请在 Calico 查看完整图示]</font>", title)
	}
	return "> <font color='grey'>[SVG 图表 · 请在 Calico 查看完整图示]</font>"
}

func renderFeishuHTMLCardPlaceholder(fenceTitle, rawBody string) string {
	title := cleanFeishuPlainTitle(fenceTitle)
	if title == "" {
		if m := feishuSVGTitleRe.FindStringSubmatch(rawBody); m != nil {
			title = cleanFeishuPlainTitle(m[1])
		} else if m := feishuHTMLHeadingRe.FindStringSubmatch(rawBody); m != nil {
			title = cleanFeishuPlainTitle(m[1])
		}
	}
	if title != "" {
		return fmt.Sprintf("> <font color='grey'>[HTML 卡片：%s · 请在 Calico 查看交互视图]</font>", title)
	}
	return "> <font color='grey'>[HTML 卡片 · 请在 Calico 查看交互视图]</font>"
}

func renderFeishuMermaidPlaceholder(bodyLines []string) string {
	kindLabel := "Mermaid 图表"
	title := ""
	for _, ln := range bodyLines {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, "%%") {
			continue
		}
		low := strings.ToLower(t)
		if kindLabel == "Mermaid 图表" {
			switch {
			case strings.HasPrefix(low, "graph "), strings.HasPrefix(low, "flowchart"):
				kindLabel = "流程图"
			case strings.HasPrefix(low, "sequencediagram"):
				kindLabel = "时序图"
			case strings.HasPrefix(low, "statediagram"):
				kindLabel = "状态图"
			case strings.HasPrefix(low, "gantt"):
				kindLabel = "甘特图"
			case strings.HasPrefix(low, "pie"):
				kindLabel = "饼图"
			case strings.HasPrefix(low, "erdiagram"):
				kindLabel = "ER 图"
			case strings.HasPrefix(low, "classdiagram"):
				kindLabel = "类图"
			case strings.HasPrefix(low, "mindmap"):
				kindLabel = "思维导图"
			case strings.HasPrefix(low, "timeline"):
				kindLabel = "时间线"
			}
		}
		if title == "" {
			if m := feishuMermaidTitleRe.FindStringSubmatch(t); m != nil {
				title = cleanFeishuPlainTitle(m[1])
			}
		}
	}
	if title != "" {
		return fmt.Sprintf("> <font color='grey'>[%s：%s · 请在 Calico 查看完整图表]</font>", kindLabel, title)
	}
	return fmt.Sprintf("> <font color='grey'>[%s · 请在 Calico 查看完整图表]</font>", kindLabel)
}

func cleanFeishuPlainTitle(raw string) string {
	s := feishuAnyHTMLTagRe.ReplaceAllString(raw, "")
	s = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(s)
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimSpace(strings.TrimLeft(s, "#"))
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > 48 {
		s = clip(s, 48)
	}
	return s
}

func looksLikeFeishuLatexMath(expr string) bool {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return false
	}
	return strings.ContainsAny(expr, `\^_=+-*/<>±×÷∑∫√∞≈≠≤≥`)
}

func consumeFeishuMathBlock(lines []string, start int) (out []string, endIdx int, ok bool) {
	trimmed := strings.TrimSpace(lines[start])
	var openTok, closeTok string
	var requireHeuristic bool
	switch {
	case strings.HasPrefix(trimmed, "$$"):
		openTok, closeTok = "$$", "$$"
	case strings.HasPrefix(trimmed, `\[`):
		openTok, closeTok, requireHeuristic = `\[`, `\]`, true
	default:
		return nil, start, false
	}

	// Single-line display math: $$expr$$ or \[expr\]
	if len(trimmed) > len(openTok)+len(closeTok) && strings.HasSuffix(trimmed, closeTok) {
		inner := strings.TrimSpace(trimmed[len(openTok) : len(trimmed)-len(closeTok)])
		if inner != "" && !strings.Contains(inner, openTok) && (!requireHeuristic || looksLikeFeishuLatexMath(inner)) {
			return []string{"`" + inner + "`"}, start, true
		}
	}

	// Multi-line display math.
	afterOpen := strings.TrimSpace(trimmed[len(openTok):])
	if strings.Contains(afterOpen, openTok) {
		return nil, start, false
	}
	for j := start + 1; j < len(lines); j++ {
		rt := strings.TrimRight(lines[j], " \t")
		if strings.HasSuffix(rt, closeTok) {
			beforeClose := strings.TrimSpace(rt[:len(rt)-len(closeTok)])
			var parts []string
			if afterOpen != "" {
				parts = append(parts, afterOpen)
			}
			for k := start + 1; k < j; k++ {
				parts = append(parts, lines[k])
			}
			if beforeClose != "" {
				parts = append(parts, beforeClose)
			}
			expr := strings.TrimSpace(strings.Join(parts, "\n"))
			if expr == "" || (requireHeuristic && !looksLikeFeishuLatexMath(expr)) {
				return nil, start, false
			}
			if !strings.Contains(expr, "\n") {
				return []string{"`" + expr + "`"}, j, true
			}
			res := []string{"```text"}
			res = append(res, strings.Split(expr, "\n")...)
			res = append(res, "```")
			return res, j, true
		}
	}
	return nil, start, false
}

func findMatchingDetailsClose(lines []string, openIdx int) int {
	nest := 1
	inFence := false
	var fenceCh byte
	fenceLen := 0
	for j := openIdx + 1; j < len(lines); j++ {
		ln := lines[j]
		if !inFence {
			if fm := feishuFenceOpenRe.FindStringSubmatch(ln); fm != nil {
				ch := fm[2][0]
				if !(ch == '`' && strings.ContainsRune(fm[3], '`')) {
					inFence = true
					fenceCh = ch
					fenceLen = len(fm[2])
					continue
				}
			}
		} else {
			if isFeishuFenceClose(ln, fenceCh, fenceLen) {
				inFence = false
			}
			continue
		}
		if feishuDetailsInlineRe.MatchString(ln) {
			continue
		}
		if feishuDetailsOpenRe.MatchString(ln) {
			nest++
		} else if feishuDetailsCloseRe.MatchString(ln) {
			nest--
			if nest == 0 {
				return j
			}
		}
	}
	return -1
}

func renderFeishuDetailsBlock(rawSummary, rawBody string, removedIPv6 bool, depth int) []string {
	summary := cleanFeishuPlainTitle(sanitizeFeishuInline(rawSummary, removedIPv6))
	body := strings.TrimSpace(formatFeishuCardMarkdown(rawBody, removedIPv6, depth+1))
	if utf8.RuneCountInString(body) > feishuDetailsMaxBodyRunes {
		body = clipFeishuCardMarkdown(body, feishuDetailsMaxBodyRunes) + "\n<font color='grey'>（其余内容请在 Calico 展开查看）</font>"
	}
	var out []string
	if summary != "" {
		out = append(out, "**▸ "+stripOuterBold(summary)+"**")
	}
	if body != "" {
		out = append(out, strings.Split(body, "\n")...)
	}
	return out
}

func renderFeishuQuoteBlock(qLines []string, removedIPv6 bool, depth int) []string {
	if len(qLines) == 0 {
		return nil
	}
	first := strings.TrimSpace(qLines[0])
	if cm := feishuCalloutHeadRe.FindStringSubmatch(first); cm != nil {
		kind := strings.ToUpper(cm[1])
		style, ok := feishuCalloutStyles[kind]
		if !ok {
			style = feishuCalloutStyles["NOTE"]
		}
		head := fmt.Sprintf("> <text_tag color='%s'>%s</text_tag>", style.color, style.label)
		if extra := strings.TrimSpace(sanitizeFeishuInline(cm[2], removedIPv6)); extra != "" {
			head += " **" + stripOuterBold(extra) + "**"
		}
		out := []string{head}
		if len(qLines) > 1 {
			body := strings.TrimSpace(formatFeishuCardMarkdown(strings.Join(qLines[1:], "\n"), removedIPv6, depth+1))
			if body != "" {
				for _, bl := range strings.Split(body, "\n") {
					if strings.TrimSpace(bl) == "" {
						out = append(out, ">")
					} else {
						out = append(out, "> "+bl)
					}
				}
			}
		}
		return out
	}

	body := strings.TrimSpace(formatFeishuCardMarkdown(strings.Join(qLines, "\n"), removedIPv6, depth+1))
	if body == "" {
		return nil
	}
	out := make([]string, 0, len(qLines))
	for _, bl := range strings.Split(body, "\n") {
		if strings.TrimSpace(bl) == "" {
			out = append(out, ">")
		} else {
			out = append(out, "> "+bl)
		}
	}
	return out
}

func stripOuterBold(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 4 && strings.HasPrefix(s, "**") && strings.HasSuffix(s, "**") {
		inner := s[2 : len(s)-2]
		if !strings.Contains(inner, "**") {
			return strings.TrimSpace(inner)
		}
	}
	return s
}

func sanitizeFeishuInline(line string, removedIPv6 bool) string {
	if line == "" {
		return ""
	}
	// Preserve leading indentation (for nested lists, etc.).
	indentEnd := 0
	for indentEnd < len(line) && (line[indentEnd] == ' ' || line[indentEnd] == '\t') {
		indentEnd++
	}
	indent := line[:indentEnd]
	rest := line[indentEnd:]
	if rest == "" {
		return ""
	}

	cleaned := strings.TrimSpace(rewriteFeishuInlineText(rest, func(seg string) string {
		return sanitizeFeishuInlineSegment(seg, removedIPv6)
	}))
	if indent != "" && feishuListPrefixRe.MatchString(cleaned) {
		return strings.ReplaceAll(indent, "\t", "    ") + cleaned
	}
	return cleaned
}

// Apply rewrite only outside matched inline backtick code spans.
func rewriteFeishuInlineText(rest string, rewrite func(string) string) string {
	if !strings.ContainsRune(rest, '`') {
		return rewrite(rest)
	}
	var b strings.Builder
	segStart := 0
	for i := 0; i < len(rest); {
		if rest[i] == '`' {
			ticks := 1
			for i+ticks < len(rest) && rest[i+ticks] == '`' {
				ticks++
			}
			delim := rest[i : i+ticks]
			closeIdx := findInlineCodeClose(rest, i+ticks, delim)
			if closeIdx >= 0 {
				if i > segStart {
					b.WriteString(rewrite(rest[segStart:i]))
				}
				b.WriteString(rest[i : closeIdx+ticks])
				i = closeIdx + ticks
				segStart = i
				continue
			}
			i += ticks
			continue
		}
		i++
	}
	if segStart < len(rest) {
		b.WriteString(rewrite(rest[segStart:]))
	}
	return b.String()
}

func findInlineCodeClose(s string, from int, delim string) int {
	n := len(delim)
	for pos := from; pos+n <= len(s); {
		idx := strings.Index(s[pos:], delim)
		if idx < 0 {
			return -1
		}
		abs := pos + idx
		// Must be an exact-length run of backticks (not preceded or followed by '`').
		beforeOK := abs == 0 || s[abs-1] != '`'
		afterOK := abs+n == len(s) || s[abs+n] != '`'
		if beforeOK && afterOK {
			return abs
		}
		pos = abs + 1
	}
	return -1
}

func sanitizeFeishuInlineSegment(seg string, removedIPv6 bool) string {
	if seg == "" {
		return ""
	}
	// 1. Strip HTML comments and inline <style>/<script>.
	if strings.Contains(seg, "<!--") {
		seg = feishuHTMLCommentRe.ReplaceAllString(seg, "")
	}
	if strings.Contains(seg, "<") {
		seg = feishuStyleScriptRe.ReplaceAllString(seg, "")
		// 2. <kbd>Key</kbd> -> `Key`.
		seg = feishuKbdRe.ReplaceAllStringFunc(seg, func(m string) string {
			sub := feishuKbdRe.FindStringSubmatch(m)
			if len(sub) != 2 {
				return m
			}
			inner := strings.TrimSpace(sub[1])
			if inner == "" {
				return ""
			}
			return "`" + inner + "`"
		})
		// 3. Common HTML formatting tags -> native Feishu Card 2.0 markdown.
		seg = feishuInlineLinkTagRe.ReplaceAllStringFunc(seg, func(m string) string {
			sub := feishuInlineLinkTagRe.FindStringSubmatch(m)
			if len(sub) != 4 {
				return m
			}
			href := sub[1]
			if href == "" {
				href = sub[2]
			}
			label := strings.TrimSpace(feishuAnyHTMLTagRe.ReplaceAllString(sub[3], ""))
			if label == "" {
				label = href
			}
			return fmt.Sprintf("[%s](%s)", label, href)
		})
		seg = feishuStrongTagRe.ReplaceAllString(seg, "**$1**")
		seg = feishuEmTagRe.ReplaceAllString(seg, "*$1*")
		seg = feishuDelTagRe.ReplaceAllString(seg, "~~$1~~")
		seg = feishuCodeTagRe.ReplaceAllString(seg, "`$1`")
		seg = feishuMarkTagRe.ReplaceAllString(seg, "**$1**")
		seg = feishuLiOpenTagRe.ReplaceAllString(seg, "- ")
		seg = feishuBlockHTMLTagRe.ReplaceAllString(seg, " ")
		seg = feishuInlineHTMLTagRe.ReplaceAllString(seg, "")
	}

	// 4a. Inline semantic status micro-badges [!ok|warn|danger|info:label] -> native Feishu <text_tag>.
	if strings.Contains(seg, "[!") {
		seg = replaceFeishuInlineStatus(seg)
	}

	// 4b. ==highlight== -> **highlight**.
	if strings.Contains(seg, "==") {
		seg = replaceFeishuInlineMark(seg)
	}

	// 5. Inline LaTeX \(...\) and unambiguous $...$.
	if strings.Contains(seg, `\(`) {
		seg = feishuInlineParenTexRe.ReplaceAllStringFunc(seg, func(m string) string {
			sub := feishuInlineParenTexRe.FindStringSubmatch(m)
			if len(sub) != 2 || !looksLikeFeishuLatexMath(sub[1]) {
				return m
			}
			return "`" + strings.TrimSpace(sub[1]) + "`"
		})
	}
	if strings.Contains(seg, "$") {
		seg = replaceFeishuInlineDollarMath(seg)
	}

	// 6. Markdown images ![alt](target): keep only Feishu img_key images.
	if strings.Contains(seg, "![") {
		seg = feishuMDImageRe.ReplaceAllStringFunc(seg, func(m string) string {
			sub := feishuMDImageRe.FindStringSubmatch(m)
			if len(sub) != 3 {
				return m
			}
			alt := strings.TrimSpace(sub[1])
			target := strings.TrimSpace(sub[2])
			// Strip optional title after URL: ![alt](url "title").
			if sp := strings.IndexAny(target, " \t"); sp > 0 {
				target = target[:sp]
			}
			target = strings.Trim(target, "<>")
			if feishuImageKeyRe.MatchString(target) {
				return m
			}
			if strings.HasPrefix(strings.ToLower(target), "http://") || strings.HasPrefix(strings.ToLower(target), "https://") {
				if alt != "" {
					return fmt.Sprintf("[图片：%s](%s)", alt, target)
				}
				return fmt.Sprintf("[查看图片](%s)", target)
			}
			if alt != "" {
				return fmt.Sprintf("<font color='grey'>[图片：%s · 请在 Calico 查看]</font>", alt)
			}
			return feishuImagePlaceholder
		})
	}

	// 7. Tidy empty wrapper pairs & leftover spacing (from IPv6 removal, HTML tags, or empty CJK wrappers).
	seg = stripEmptyFeishuWrappers(seg, removedIPv6)
	seg = strings.NewReplacer(
		"（ ", "（", " ）", "）",
		"【 ", "【", " 】", "】",
		" ，", "，", " 。", "。", " ：", "：", " ；", "；", " 、", "、",
	).Replace(seg)
	for strings.Contains(seg, "  ") {
		seg = strings.ReplaceAll(seg, "  ", " ")
	}
	return seg
}

func replaceFeishuInlineStatus(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if i+2 < len(s) && s[i] == '[' && s[i+1] == '!' {
			bs := 0
			for k := i - 1; k >= 0 && s[k] == '\\'; k-- {
				bs++
			}
			if (bs&1) == 1 || (i > 0 && s[i-1] == '!') {
				b.WriteByte(s[i])
				i++
				continue
			}
			colon := -1
			for j := i + 2; j < len(s) && j <= i+9; j++ {
				ch := s[j]
				if ch == ':' {
					colon = j
					break
				}
				if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')) {
					break
				}
			}
			if colon > i+2 {
				tier := strings.ToLower(s[i+2 : colon])
				if color, ok := feishuStatusTagColors[tier]; ok {
					closeIdx := strings.IndexAny(s[colon+1:], "[]\n")
					if closeIdx > 0 && s[colon+1+closeIdx] == ']' {
						label := stripOuterBold(strings.TrimSpace(s[colon+1 : colon+1+closeIdx]))
						if label != "" && utf8.RuneCountInString(label) <= 48 {
							safeLabel := strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(label)
							b.WriteString("<text_tag color='")
							b.WriteString(color)
							b.WriteString("'>")
							b.WriteString(safeLabel)
							b.WriteString("</text_tag>")
							i = colon + 1 + closeIdx + 1
							continue
						}
					}
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func isMarkBoundaryWord(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '='
}

func replaceFeishuInlineMark(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if i+1 < len(s) && s[i] == '=' && s[i+1] == '=' {
			// Check left boundary: must not be preceded by [A-Za-z0-9_=].
			if i > 0 {
				prev, _ := utf8.DecodeLastRuneInString(s[:i])
				if isMarkBoundaryWord(prev) {
					b.WriteByte(s[i])
					i++
					continue
				}
			}
			// Char immediately after opening == must not be '=' or whitespace.
			if i+2 >= len(s) {
				b.WriteString(s[i:])
				break
			}
			firstInner, _ := utf8.DecodeRuneInString(s[i+2:])
			if firstInner == '=' || unicode.IsSpace(firstInner) {
				b.WriteByte(s[i])
				i++
				continue
			}
			// Find closing == on the same line.
			closeRel := -1
			for search := i + 2; search+1 < len(s); {
				idx := strings.Index(s[search:], "==")
				if idx < 0 {
					break
				}
				abs := search + idx
				lastInner, _ := utf8.DecodeLastRuneInString(s[i+2 : abs])
				rightOK := true
				if abs+2 < len(s) {
					nextR, _ := utf8.DecodeRuneInString(s[abs+2:])
					if isMarkBoundaryWord(nextR) {
						rightOK = false
					}
				}
				if lastInner != '=' && !unicode.IsSpace(lastInner) && rightOK {
					closeRel = abs
					break
				}
				search = abs + 1
			}
			if closeRel > i+2 {
				inner := s[i+2 : closeRel]
				b.WriteString("**")
				b.WriteString(stripOuterBold(inner))
				b.WriteString("**")
				i = closeRel + 2
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func replaceFeishuInlineDollarMath(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '$' && (i == 0 || s[i-1] != '\\') {
			// Skip $$ (display math handled at block level).
			if i+1 < len(s) && s[i+1] == '$' {
				b.WriteString("$$")
				i += 2
				continue
			}
			if i+1 < len(s) && !unicode.IsSpace(rune(s[i+1])) {
				closeIdx := -1
				for j := i + 1; j < len(s); j++ {
					if s[j] == '$' && s[j-1] != '\\' {
						closeIdx = j
						break
					}
				}
				if closeIdx > i+1 {
					inner := s[i+1 : closeIdx]
					lastR, _ := utf8.DecodeLastRuneInString(inner)
					// Require explicit TeX/math operators (\, ^, _) so currency like
					// "$50 - $100" is never mistaken for LaTeX math.
					if !unicode.IsSpace(lastR) && strings.ContainsAny(inner, `\^_`) {
						b.WriteByte('`')
						b.WriteString(inner)
						b.WriteByte('`')
						i = closeIdx + 1
						continue
					}
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func isASCIIIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func stripEmptyFeishuWrappers(s string, removedIPv6 bool) string {
	// Always remove empty full-width CJK wrappers.
	for _, pair := range [][2]string{{"（", "）"}, {"【", "】"}} {
		s = removeEmptyWrapperPair(s, pair[0], pair[1], true)
	}
	// Remove ASCII () / [] only when safe (not code syntax like foo() or []string)
	// or when an IPv6 endpoint was actually stripped from this message.
	for _, pair := range [][2]string{{"(", ")"}, {"[", "]"}} {
		s = removeEmptyWrapperPair(s, pair[0], pair[1], removedIPv6)
	}
	return s
}

func removeEmptyWrapperPair(s, open, close string, aggressive bool) string {
	start := 0
	for {
		rel := strings.Index(s[start:], open)
		if rel < 0 {
			break
		}
		oi := start + rel
		rest := s[oi+len(open):]
		ci := strings.Index(rest, close)
		if ci < 0 {
			break
		}
		inner := strings.TrimSpace(rest[:ci])
		// Empty alt text is part of a valid Markdown image, ![](img_key).
		if inner != "" || (open == "[" && oi > 0 && s[oi-1] == '!' && strings.HasPrefix(rest[ci:], "](")) {
			start = oi + len(open)
			continue
		}
		if !aggressive {
			beforeIdent := oi > 0 && isASCIIIdentByte(s[oi-1])
			afterPos := oi + len(open) + ci + len(close)
			afterIdent := afterPos < len(s) && isASCIIIdentByte(s[afterPos])
			if beforeIdent || afterIdent {
				start = afterPos
				continue
			}
		}
		s = s[:oi] + rest[ci+len(close):]
		start = 0
	}
	return s
}

func collapseFeishuExcessBlankLines(lines []string) string {
	out := make([]string, 0, len(lines))
	inFence := false
	var fenceCh byte
	fenceLen := 0
	blankRun := 0
	for _, ln := range lines {
		if !inFence {
			if fm := feishuFenceOpenRe.FindStringSubmatch(ln); fm != nil {
				ch := fm[2][0]
				if !(ch == '`' && strings.ContainsRune(fm[3], '`')) {
					inFence = true
					fenceCh = ch
					fenceLen = len(fm[2])
					blankRun = 0
					out = append(out, ln)
					continue
				}
			}
		} else {
			if isFeishuFenceClose(ln, fenceCh, fenceLen) {
				inFence = false
			}
			out = append(out, ln)
			continue
		}

		if strings.TrimSpace(ln) == "" {
			blankRun++
			if blankRun <= 1 {
				out = append(out, "")
			}
			continue
		}
		blankRun = 0
		out = append(out, ln)
	}
	return strings.Join(out, "\n")
}

// clipFeishuCardMarkdown clips Feishu Card 2.0 markdown to at most maxRunes
// without leaving an unclosed <font>/<text_tag> tag, truncated <... markup, or
// an unclosed fenced code block that could break Feishu card rendering.
func clipFeishuCardMarkdown(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	r := []rune(s)
	head := string(r[:maxRunes-1])

	// Avoid ending mid-tag (e.g. "<font color='gre").
	if lt := strings.LastIndexByte(head, '<'); lt >= 0 {
		gt := strings.LastIndexByte(head, '>')
		if lt > gt && len(head)-lt <= 80 {
			if lt+1 == len(head) || head[lt+1] == '/' || (head[lt+1] >= 'a' && head[lt+1] <= 'z') || (head[lt+1] >= 'A' && head[lt+1] <= 'Z') {
				head = head[:lt]
			}
		}
	}
	head = strings.TrimRight(head, " \t\n")

	// Track unclosed fenced code block and unclosed <font>/<text_tag> tags.
	inFence := false
	var fenceCh byte
	fenceLen := 0
	var openTags []string
	for _, ln := range strings.Split(head, "\n") {
		if !inFence {
			if fm := feishuFenceOpenRe.FindStringSubmatch(ln); fm != nil {
				ch := fm[2][0]
				if !(ch == '`' && strings.ContainsRune(fm[3], '`')) {
					inFence = true
					fenceCh = ch
					fenceLen = len(fm[2])
					continue
				}
			}
			openTags = trackFeishuTagsInLine(ln, openTags)
		} else if isFeishuFenceClose(ln, fenceCh, fenceLen) {
			inFence = false
		}
	}

	var b strings.Builder
	b.WriteString(head)
	if inFence {
		b.WriteString("\n")
		b.WriteString(strings.Repeat(string(fenceCh), fenceLen))
		b.WriteString("\n…")
		return b.String()
	}
	for i := len(openTags) - 1; i >= 0; i-- {
		b.WriteString("</")
		b.WriteString(openTags[i])
		b.WriteByte('>')
	}
	b.WriteString("…")
	return b.String()
}

func trackFeishuTagsInLine(ln string, stack []string) []string {
	type tagEv struct {
		pos   int
		name  string
		close bool
	}
	var evs []tagEv
	for _, loc := range feishuFeishuOpenTagRe.FindAllStringSubmatchIndex(ln, -1) {
		evs = append(evs, tagEv{pos: loc[0], name: strings.ToLower(ln[loc[2]:loc[3]]), close: false})
	}
	for _, loc := range feishuFeishuCloseTagRe.FindAllStringSubmatchIndex(ln, -1) {
		evs = append(evs, tagEv{pos: loc[0], name: strings.ToLower(ln[loc[2]:loc[3]]), close: true})
	}
	// Simple insertion sort by position (typically 0-4 events per line).
	for i := 1; i < len(evs); i++ {
		for j := i; j > 0 && evs[j].pos < evs[j-1].pos; j-- {
			evs[j], evs[j-1] = evs[j-1], evs[j]
		}
	}
	for _, ev := range evs {
		if !ev.close {
			stack = append(stack, ev.name)
			continue
		}
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i] == ev.name {
				stack = append(stack[:i], stack[i+1:]...)
				break
			}
		}
	}
	return stack
}

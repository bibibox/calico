package calico

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// feishuCardMaxBodyRunes caps a single card body markdown element while
	// staying comfortably below Feishu Card JSON 2.0's 30 KB payload limit
	// even when a full numbered option list is appended below.
	feishuCardMaxBodyRunes = 6000
	// feishuCardBodyTailRunes preserves trailing approval context/questions
	// when an extra-long body exceeds feishuCardMaxBodyRunes.
	feishuCardBodyTailRunes = 1200
	// feishuOptionLongDisplayWidth (~14 CJK chars / 28 ASCII chars) is the
	// threshold where Feishu mobile single-line buttons start ellipsizing.
	feishuOptionLongDisplayWidth = 28
	// feishuOptionCompactBtnWidth caps numbered button labels so full-width
	// mobile buttons keep the index and leading context readable on one line.
	feishuOptionCompactBtnWidth = 30
	// feishuInlineReplyInputName is the Card JSON 2.0 input component identifier
	// used for both standalone input_value and form_value callback extraction.
	feishuInlineReplyInputName = "inline_reply"
	// feishuInlineReplyMaxRunes matches Feishu Card 2.0 input's max_length ceiling.
	feishuInlineReplyMaxRunes = 1000
	// feishuInlineReplyPlaceholder hints at direct single-line reply submission.
	feishuInlineReplyPlaceholder = "补充一句…（回车发送）"
)

type feishuEntryCardOptions struct {
	mentionOpenID    string
	delegateEnabled  bool
	delegateLabel    string
	externalApproval bool
}

func resolveFeishuDelegateLabel(customLabel string) string {
	if clean := SanitizeDelegateDecisionLabel(customLabel); clean != "" {
		return clean
	}
	return defaultDelegateDecisionLabelZH
}

func shouldShowFeishuDelegateButton(e *Entry, opts []string, cardOpts feishuEntryCardOptions) bool {
	if !cardOpts.delegateEnabled {
		return false
	}
	if e == nil || strings.TrimSpace(e.ID) == "" {
		return false
	}
	if e.Role != "" && e.Role != "calico" {
		return false
	}
	if len(opts) < 2 {
		return false
	}
	if len(e.SwitchOptions) > 0 || e.Tone == "quota-switch" || e.Tone == "peer-note" {
		return false
	}
	if cardOpts.externalApproval || entryHasExplicitExternalApproval(e) {
		return false
	}
	for _, opt := range opts {
		if isDelegateDecisionOptionMatch(opt, cardOpts.delegateLabel) {
			return false
		}
	}
	return true
}

func shouldShowFeishuInlineReplyInput(e *Entry, opts []string) bool {
	if e == nil || strings.TrimSpace(e.ID) == "" {
		return false
	}
	if len(opts) == 0 && !e.Check {
		return false
	}
	if len(e.SwitchOptions) > 0 || e.Tone == "quota-switch" {
		return false
	}
	return true
}

func buildFeishuDelegateButton(entryID, label string) map[string]any {
	return map[string]any{
		"tag":   "button",
		"type":  "text",
		"size":  "small",
		"width": "default",
		"text":  map[string]string{"tag": "plain_text", "content": label},
		"behaviors": []any{
			map[string]any{
				"type": "callback",
				"value": map[string]string{
					"action":   "delegate",
					"entry_id": entryID,
				},
			},
		},
	}
}

func buildFeishuInlineReplyInput(entryID string) map[string]any {
	return map[string]any{
		"tag":         "input",
		"name":        feishuInlineReplyInputName,
		"width":       "fill",
		"input_type":  "text",
		"max_length":  feishuInlineReplyMaxRunes,
		"placeholder": map[string]string{"tag": "plain_text", "content": feishuInlineReplyPlaceholder},
		"behaviors": []any{
			map[string]any{
				"type": "callback",
				"value": map[string]string{
					"action":   "inline_reply",
					"entry_id": entryID,
				},
			},
		},
	}
}

// ---------------------------------------------------------------- card builders (JSON 2.0)

func marshalJSONNoEscapeHTML(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func marshalCardJSON(card map[string]any) (string, error) {
	return marshalJSONNoEscapeHTML(card)
}

var feishuMentionOpenIDRe = regexp.MustCompile(`^ou_[A-Za-z0-9_-]{1,125}$`)

func sanitizeFeishuMentionOpenID(openID string) string {
	openID = strings.TrimSpace(openID)
	if !feishuMentionOpenIDRe.MatchString(openID) {
		return ""
	}
	return openID
}

func sanitizeFeishuTextMentionName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(name))
	lastSpace := false
	for _, r := range name {
		switch r {
		case '<', '>':
			continue
		case '\r', '\n', '\t':
			if !lastSpace && b.Len() > 0 {
				b.WriteByte(' ')
				lastSpace = true
			}
		default:
			if r < 0x20 || r == 0x7f {
				continue
			}
			b.WriteRune(r)
			lastSpace = r == ' '
		}
	}
	return strings.TrimSpace(b.String())
}

func feishuTextMentionTag(openID, name string) string {
	id := sanitizeFeishuMentionOpenID(openID)
	if id == "" {
		return ""
	}
	return fmt.Sprintf(`<at user_id="%s">%s</at>`, id, sanitizeFeishuTextMentionName(name))
}

func prependFeishuTextMention(text, openID, name string) string {
	if strings.Contains(strings.ToLower(text), "<at user_id=") {
		return text
	}
	tag := feishuTextMentionTag(openID, name)
	if tag == "" {
		return text
	}
	if text == "" {
		return tag
	}
	return tag + " " + text
}

func firstValidFeishuOpenID(ids []string) string {
	for _, id := range ids {
		if clean := sanitizeFeishuMentionOpenID(id); clean != "" {
			return clean
		}
	}
	return ""
}

func feishuMentionTag(openID string) string {
	id := sanitizeFeishuMentionOpenID(openID)
	if id == "" {
		return ""
	}
	return "<at id=" + id + "></at>"
}

func prependFeishuMention(content, mentionTag string) string {
	if mentionTag == "" || strings.Contains(content, mentionTag) {
		return content
	}
	if content == "" {
		return mentionTag
	}
	return mentionTag + "\n" + content
}

func entryNeedsFeishuMention(e *Entry, opts []string) bool {
	if e == nil {
		return false
	}
	if e.suppressFeishuMention && e.Tone != "blocked" && e.Tone != "error" {
		return false
	}
	return len(opts) > 0 || e.Check || e.Tone == "blocked" || e.Tone == "error"
}

func noticeNeedsFeishuMention(n notice) bool {
	if n.suppressMention && n.tone != "blocked" && n.tone != "error" {
		return false
	}
	return len(cleanOptions(n.options)) > 0 || n.check || n.tone == "blocked" || n.tone == "error"
}

func noticesNeedFeishuMention(ns []notice) bool {
	for _, n := range ns {
		if noticeNeedsFeishuMention(n) {
			return true
		}
	}
	return false
}

func buildFeishuNoticesCard(ns []notice, link, mentionOpenID string) string {
	raw := larkCard(ns, link)
	if !noticesNeedFeishuMention(ns) {
		return raw
	}
	mentionTag := feishuMentionTag(mentionOpenID)
	if mentionTag == "" {
		return raw
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return raw
	}
	body, _ := doc["body"].(map[string]any)
	els, _ := body["elements"].([]any)
	for _, el := range els {
		m, ok := el.(map[string]any)
		if !ok || m["tag"] != "markdown" || m["text_size"] == "notation" {
			continue
		}
		content, _ := m["content"].(string)
		m["content"] = prependFeishuMention(content, mentionTag)
		updated, err := marshalCardJSON(doc)
		if err != nil {
			return raw
		}
		return updated
	}
	return raw
}

func buildFeishuEntryCard(e *Entry, link string, resolvedSummary string) map[string]any {
	return buildFeishuEntryCardWithOptions(e, link, resolvedSummary, feishuEntryCardOptions{delegateEnabled: true})
}

func buildFeishuEntryCardWithMention(e *Entry, link, resolvedSummary, mentionOpenID string) map[string]any {
	return buildFeishuEntryCardWithOptions(e, link, resolvedSummary, feishuEntryCardOptions{
		mentionOpenID:   mentionOpenID,
		delegateEnabled: true,
	})
}

func buildFeishuEntryCardWithOptions(e *Entry, link, resolvedSummary string, cardOpts feishuEntryCardOptions) map[string]any {
	if len(e.feishuImageKeys) > 0 {
		cp := *e
		cp.Text = feishuCardImageText(e)
		e = &cp
	}
	// IM limits the escaped request to 30 KB. Reserve space for its envelope.
	// Rebuild after clipping so images cut from Markdown get their own element.
	for limit := feishuCardMaxBodyRunes; ; limit /= 2 {
		card := buildFeishuEntryCardAtSize(e, link, resolvedSummary, cardOpts, limit)
		if len(e.feishuImageKeys) == 0 || limit <= 256 {
			return card
		}
		raw, _ := marshalCardJSON(card)
		quoted, _ := json.Marshal(raw)
		if len(quoted) <= 30*1024-256 {
			return card
		}
	}
}

func buildFeishuEntryCardAtSize(e *Entry, link, resolvedSummary string, cardOpts feishuEntryCardOptions, limit int) map[string]any {
	link = larkJumpURL(link)
	opts := cleanOptions(e.Options)
	needsAction := len(opts) > 0 || e.Check || e.Tone == "blocked"

	title, color := "Calico", "default"
	switch {
	case resolvedSummary != "":
		title, color = "已处理", "grey"
	case needsAction:
		title, color = "需要你", "orange"
	case e.Tone == "error":
		title, color = "出错了", "red"
	}

	mentionTag := ""
	if resolvedSummary == "" && entryNeedsFeishuMention(e, opts) {
		mentionTag = feishuMentionTag(cardOpts.mentionOpenID)
	}

	var els []any
	bodyText := clipFeishuCardBody(sanitizeFeishuCardText(e.Text), limit, link != "")
	if mentionTag != "" {
		bodyText = prependFeishuMention(bodyText, mentionTag)
	}
	if e.Re != nil {
		bodyText = "<font color='grey'>↩ " + larkEscape(e.Re.line()) + "</font>\n" + bodyText
	}
	els = append(els, map[string]any{"tag": "markdown", "content": bodyText})
	els = appendFeishuCardImages(els, bodyText, e.feishuImageKeys)

	if resolvedSummary != "" {
		els = append(els, map[string]any{
			"tag":     "markdown",
			"content": "<font color='grey'>✓ " + larkEscape(resolvedSummary) + "</font>",
		})
	} else if len(opts) > 0 {
		longOpts := hasLongFeishuOptions(opts)
		if longOpts {
			els = append(els, map[string]any{
				"tag":     "markdown",
				"content": formatFeishuOptionsMarkdown(opts),
			})
		}
		for i, opt := range opts {
			btnType := "default"
			if i == 0 {
				btnType = "primary"
			}
			els = append(els, map[string]any{
				"tag":   "button",
				"type":  btnType,
				"width": "fill",
				"text":  map[string]string{"tag": "plain_text", "content": formatFeishuOptionButtonLabel(i, opt, longOpts)},
				"behaviors": []any{
					map[string]any{
						"type": "callback",
						"value": map[string]string{
							"action":   "pick_opt",
							"entry_id": e.ID,
							"opt_idx":  strconv.Itoa(i),
						},
					},
				},
			})
		}
		if shouldShowFeishuDelegateButton(e, opts, cardOpts) {
			els = append(els, buildFeishuDelegateButton(e.ID, resolveFeishuDelegateLabel(cardOpts.delegateLabel)))
		}
		if shouldShowFeishuInlineReplyInput(e, opts) {
			els = append(els, buildFeishuInlineReplyInput(e.ID))
		}
	} else if e.Check {
		els = append(els, map[string]any{
			"tag":   "button",
			"type":  "primary",
			"width": "default",
			"text":  map[string]string{"tag": "plain_text", "content": "已处理"},
			"behaviors": []any{
				map[string]any{
					"type": "callback",
					"value": map[string]string{
						"action":   "ack",
						"entry_id": e.ID,
					},
				},
			},
		})
		if shouldShowFeishuInlineReplyInput(e, opts) {
			els = append(els, buildFeishuInlineReplyInput(e.ID))
		}
	}

	if link != "" {
		els = append(els, map[string]any{
			"tag":   "button",
			"type":  "default",
			"width": "default",
			"text":  map[string]string{"tag": "plain_text", "content": "打开 Calico"},
			"behaviors": []any{
				map[string]string{"type": "open_url", "default_url": link},
			},
		})
	}

	entryNotice := notice{
		tone:        e.Tone,
		text:        e.Text,
		topic:       e.Topic,
		workerLabel: e.feishuWorkerLabel,
		re:          e.Re,
		options:     opts,
		check:       e.Check,
	}
	summary := cardSummary([]notice{entryNotice})
	headerTitle, headerSubtitle := feishuCardHeaderFields([]notice{entryNotice}, title, color)
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"update_multi": true,
			"summary":      map[string]string{"content": clip(summary, 60)},
		},
		"header": buildFeishuCardHeader(headerTitle, color, headerSubtitle),
		"body":   map[string]any{"elements": els},
	}
}

func buildFeishuTestCard(link string) map[string]any {
	link = larkJumpURL(link)
	els := []any{
		map[string]any{
			"tag":     "markdown",
			"content": "飞书主动长连接验证成功！之后可以直接在这里私信或在群里 @Calico 派活，Calico 的选项按钮也会直接推送到这里。",
		},
		map[string]any{
			"tag":   "button",
			"type":  "primary",
			"width": "default",
			"text":  map[string]string{"tag": "plain_text", "content": "点我验证按钮回调"},
			"behaviors": []any{
				map[string]any{
					"type":  "callback",
					"value": map[string]string{"action": "test_ping"},
				},
			},
		},
	}
	if link != "" {
		els = append(els, map[string]any{
			"tag":   "button",
			"type":  "default",
			"width": "default",
			"text":  map[string]string{"tag": "plain_text", "content": "打开 Calico"},
			"behaviors": []any{
				map[string]string{"type": "open_url", "default_url": link},
			},
		})
	}
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"update_multi": true,
			"summary":      map[string]string{"content": "Calico 飞书长连接验证卡片"},
		},
		"header": map[string]any{
			"title":    map[string]string{"tag": "plain_text", "content": "Calico · 连通验证"},
			"template": "green",
		},
		"body": map[string]any{"elements": els},
	}
}

func buildFeishuNoticeCard(title, template, markdownBody, link string) map[string]any {
	link = larkJumpURL(link)
	els := []any{
		map[string]any{"tag": "markdown", "content": clipFeishuCardBody(sanitizeFeishuCardText(markdownBody), feishuCardMaxBodyRunes, link != "")},
	}
	if link != "" {
		els = append(els, map[string]any{
			"tag":   "button",
			"type":  "default",
			"width": "default",
			"text":  map[string]string{"tag": "plain_text", "content": "打开 Calico"},
			"behaviors": []any{
				map[string]string{"type": "open_url", "default_url": link},
			},
		})
	}
	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"update_multi": true,
			"summary":      map[string]string{"content": clip(title, 60)},
		},
		"header": map[string]any{
			"title":    map[string]string{"tag": "plain_text", "content": title},
			"template": template,
		},
		"body": map[string]any{"elements": els},
	}
}

func feishuRuneDisplayWidth(r rune) int {
	if r < 0x80 {
		return 1
	}
	switch {
	case r >= 0x1100 && r <= 0x115f,
		r >= 0x2e80 && r <= 0xa4cf,
		r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff,
		r >= 0xfe10 && r <= 0xfe19,
		r >= 0xfe30 && r <= 0xfe6f,
		r >= 0xff01 && r <= 0xff60,
		r >= 0xffe0 && r <= 0xffe6,
		r >= 0x1f300 && r <= 0x1faff,
		r >= 0x20000 && r <= 0x3fffd:
		return 2
	default:
		return 1
	}
}

func feishuDisplayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += feishuRuneDisplayWidth(r)
	}
	return w
}

func clipFeishuDisplayWidth(s string, maxWidth int) string {
	s = strings.TrimSpace(s)
	if maxWidth <= 0 || feishuDisplayWidth(s) <= maxWidth {
		return s
	}
	if maxWidth <= 1 {
		return "…"
	}
	var b strings.Builder
	w := 0
	for _, r := range s {
		rw := feishuRuneDisplayWidth(r)
		if w+rw > maxWidth-1 {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	return strings.TrimRight(b.String(), " \t") + "…"
}

func hasLongFeishuOptions(opts []string) bool {
	for _, opt := range opts {
		if feishuDisplayWidth(opt) > feishuOptionLongDisplayWidth {
			return true
		}
	}
	return false
}

func stripMatchingFeishuOptionIndex(idx int, opt string) string {
	num := strconv.Itoa(idx + 1)
	if !strings.HasPrefix(opt, num) {
		return opt
	}
	rest := opt[len(num):]
	if rest == "" {
		return opt
	}
	r, size := utf8.DecodeRuneInString(rest)
	switch r {
	case '.', '、', ')', '）', ':', '：':
		after := rest[size:]
		if r == '.' && len(after) > 0 && after[0] >= '0' && after[0] <= '9' {
			// Preserve decimals/versions such as "1.5x rollout".
			return opt
		}
		if trimmed := strings.TrimSpace(after); trimmed != "" {
			return trimmed
		}
	}
	return opt
}

func formatFeishuOptionButtonLabel(idx int, opt string, numbered bool) string {
	if !numbered {
		return opt
	}
	prefix := fmt.Sprintf("%d. ", idx+1)
	body := stripMatchingFeishuOptionIndex(idx, opt)
	avail := feishuOptionCompactBtnWidth - feishuDisplayWidth(prefix)
	if avail < 6 {
		avail = 6
	}
	return prefix + clipFeishuDisplayWidth(body, avail)
}

func formatFeishuOptionsMarkdown(opts []string) string {
	var b strings.Builder
	b.WriteString("**选项说明**")
	for i, opt := range opts {
		clean := bareIPv6URLRe.ReplaceAllString(opt, "")
		clean = bareIPv6HostRe.ReplaceAllString(clean, "")
		clean = strings.TrimSpace(clean)
		if clean == "" {
			clean = opt
		}
		fmt.Fprintf(&b, "\n**%d.** %s", i+1, larkEscape(clean))
	}
	return b.String()
}

// clipFeishuCardBody keeps short/medium card bodies verbatim up to maxRunes,
// and for extra-long bodies preserves both the leading context and trailing
// summary/approval question with a clear omission marker in between.
func clipFeishuCardBody(s string, maxRunes int, hasLink bool) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	notice := "<font color='grey'>…… 已省略中间部分内容 ……</font>"
	if hasLink {
		notice = "<font color='grey'>…… 已省略中间部分内容，点下方「打开 Calico」查看完整全文 ……</font>"
	}
	noticeRunes := utf8.RuneCountInString(notice) + 4
	tailBudget := min(feishuCardBodyTailRunes, maxRunes/4)
	headBudget := maxRunes - tailBudget - noticeRunes
	if tailBudget < 80 || headBudget < 160 {
		return clipFeishuCardMarkdown(s, maxRunes)
	}

	head := trimTrailingFeishuClipEllipsis(clipFeishuCardMarkdown(s, headBudget))
	tail := extractFeishuCardMarkdownTail(s, tailBudget)
	if tail == "" {
		return clipFeishuCardMarkdown(s, maxRunes)
	}
	return head + "\n\n" + notice + "\n\n" + tail
}

func trimTrailingFeishuClipEllipsis(s string) string {
	if strings.HasSuffix(s, "\n…") {
		return strings.TrimSuffix(s, "\n…")
	}
	return strings.TrimSuffix(s, "…")
}

func extractFeishuCardMarkdownTail(s string, maxRunes int) string {
	totalRunes := utf8.RuneCountInString(s)
	if maxRunes <= 0 || totalRunes <= maxRunes {
		return strings.TrimSpace(s)
	}
	startRune := totalRunes - maxRunes
	byteStart := 0
	for i := 0; i < startRune && byteStart < len(s); i++ {
		_, size := utf8.DecodeRuneInString(s[byteStart:])
		byteStart += size
	}

	tailStart := byteStart
	alignedToLine := false
	if nl := strings.IndexByte(s[byteStart:], '\n'); nl >= 0 {
		cand := byteStart + nl + 1
		for cand < len(s) && s[cand] == '\n' {
			cand++
		}
		if cand < len(s) && utf8.RuneCountInString(s[cand:]) >= maxRunes/3 {
			tailStart = cand
			alignedToLine = true
		}
	}
	if !alignedToLine {
		lookbackStart := max(0, tailStart-80)
		before := s[lookbackStart:tailStart]
		if lt := strings.LastIndexByte(before, '<'); lt >= 0 && lt > strings.LastIndexByte(before, '>') {
			seg := s[tailStart:]
			limit := min(len(seg), 80)
			if gt := strings.IndexByte(seg[:limit], '>'); gt >= 0 {
				tailStart += gt + 1
			}
		}
	}

	inFence := false
	var fenceCh byte
	fenceLen := 0
	openFenceLine := ""
	for _, ln := range strings.Split(s[:tailStart], "\n") {
		if !inFence {
			if fm := feishuFenceOpenRe.FindStringSubmatch(ln); fm != nil {
				ch := fm[2][0]
				if !(ch == '`' && strings.ContainsRune(fm[3], '`')) {
					inFence = true
					fenceCh = ch
					fenceLen = len(fm[2])
					openFenceLine = strings.TrimSpace(ln)
					continue
				}
			}
		} else if isFeishuFenceClose(ln, fenceCh, fenceLen) {
			inFence = false
			openFenceLine = ""
		}
	}

	tail := strings.TrimLeft(s[tailStart:], "\n")
	if inFence && tail != "" {
		firstLine, rest, hasNL := strings.Cut(tail, "\n")
		if isFeishuFenceClose(firstLine, fenceCh, fenceLen) {
			if hasNL {
				tail = strings.TrimLeft(rest, "\n")
			} else {
				tail = ""
			}
		} else {
			tail = openFenceLine + "\n" + tail
		}
	}
	if strings.TrimSpace(tail) == "" {
		return ""
	}
	return balanceFeishuTailMarkdown(tail)
}

func balanceFeishuTailMarkdown(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	inFence := false
	var fenceCh byte
	fenceLen := 0
	var stack []string

	for _, ln := range lines {
		if !inFence {
			if fm := feishuFenceOpenRe.FindStringSubmatch(ln); fm != nil {
				ch := fm[2][0]
				if !(ch == '`' && strings.ContainsRune(fm[3], '`')) {
					inFence = true
					fenceCh = ch
					fenceLen = len(fm[2])
					out = append(out, ln)
					continue
				}
			}
			var cleaned string
			cleaned, stack = balanceFeishuTagsInLine(ln, stack)
			out = append(out, cleaned)
		} else {
			if isFeishuFenceClose(ln, fenceCh, fenceLen) {
				inFence = false
			}
			out = append(out, ln)
		}
	}

	res := strings.TrimSpace(strings.Join(out, "\n"))
	if res == "" {
		return ""
	}
	if inFence {
		res += "\n" + strings.Repeat(string(fenceCh), fenceLen)
		return res
	}
	var suffix strings.Builder
	for i := len(stack) - 1; i >= 0; i-- {
		suffix.WriteString("</")
		suffix.WriteString(stack[i])
		suffix.WriteByte('>')
	}
	return res + suffix.String()
}

func balanceFeishuTagsInLine(ln string, stack []string) (string, []string) {
	type tagEv struct {
		start int
		end   int
		name  string
		close bool
	}
	var evs []tagEv
	for _, loc := range feishuFeishuOpenTagRe.FindAllStringSubmatchIndex(ln, -1) {
		evs = append(evs, tagEv{start: loc[0], end: loc[1], name: strings.ToLower(ln[loc[2]:loc[3]]), close: false})
	}
	for _, loc := range feishuFeishuCloseTagRe.FindAllStringSubmatchIndex(ln, -1) {
		evs = append(evs, tagEv{start: loc[0], end: loc[1], name: strings.ToLower(ln[loc[2]:loc[3]]), close: true})
	}
	if len(evs) == 0 {
		return ln, stack
	}
	for i := 1; i < len(evs); i++ {
		for j := i; j > 0 && evs[j].start < evs[j-1].start; j-- {
			evs[j], evs[j-1] = evs[j-1], evs[j]
		}
	}
	var b strings.Builder
	b.Grow(len(ln))
	pos := 0
	for _, ev := range evs {
		if ev.start < pos {
			continue
		}
		b.WriteString(ln[pos:ev.start])
		if !ev.close {
			stack = append(stack, ev.name)
			b.WriteString(ln[ev.start:ev.end])
		} else {
			matched := -1
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i] == ev.name {
					matched = i
					break
				}
			}
			if matched >= 0 {
				stack = append(stack[:matched], stack[matched+1:]...)
				b.WriteString(ln[ev.start:ev.end])
			}
		}
		pos = ev.end
	}
	b.WriteString(ln[pos:])
	return b.String(), stack
}

// larkJumpURL adds Feishu's official external-browser query parameters before
// any #fragment so both mobile (iOS/Android) and desktop Feishu open Calico in
// the system default browser (reusing the 1-year login cookie) instead of
// Feishu's ephemeral built-in WebView.
func larkJumpURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return raw
	}
	if u.Path == "" {
		u.Path = "/"
	}
	q := u.Query()
	var extra []string
	if !q.Has("lk_mobile_jump_to_browser") {
		extra = append(extra, "lk_mobile_jump_to_browser=true")
	}
	if !q.Has("lk_jump_to_browser") {
		extra = append(extra, "lk_jump_to_browser=true")
	}
	if len(extra) > 0 {
		if u.RawQuery != "" {
			u.RawQuery += "&" + strings.Join(extra, "&")
		} else {
			u.RawQuery = strings.Join(extra, "&")
		}
	}
	return u.String()
}

const (
	feishuCardTopicMaxRunes    = 36
	feishuCardSubtitleMaxRunes = 38
)

var (
	feishuSubAtTagRe        = regexp.MustCompile(`(?i)<at\b[^>]*>.*?</at>|<at\b[^>]*/?>`)
	feishuSubFontTagRe      = regexp.MustCompile(`(?i)</?(?:font|text_tag|link|number_tag|person|local_datetime)\b[^>]*>`)
	feishuSubBrTagRe        = regexp.MustCompile(`(?i)<br\s*/?>`)
	feishuSubMDImageRe      = regexp.MustCompile(`!\[([^\]\n]*)\]\([^)\s\n]+\)`)
	feishuSubMDLinkRe       = regexp.MustCompile(`\[([^\]\n]+)\]\([^)\s\n]+\)`)
	feishuSubInlineCodeRe   = regexp.MustCompile("`([^`\n]+)`")
	feishuSubBoldStarRe     = regexp.MustCompile(`\*\*([^*\n]+?)\*\*`)
	feishuSubBoldUnderRe    = regexp.MustCompile(`__([^_\n]+?)__`)
	feishuSubStrikeRe       = regexp.MustCompile(`~~([^~\n]+?)~~`)
	feishuSubItalicStarRe   = regexp.MustCompile(`\*([^*\s\n](?:[^*\n]*?[^*\s\n])?)\*`)
	feishuSubItalicUnderRe  = regexp.MustCompile(`(^|[^A-Za-z0-9_])_([^_\s\n](?:[^_\n]*?[^_\s\n])?)_($|[^A-Za-z0-9_])`)
	feishuSubLineHeadingRe  = regexp.MustCompile(`^\s*#{1,6}\s+`)
	feishuSubLineQuoteRe    = regexp.MustCompile(`^\s*>\s*`)
	feishuSubLineTaskRe     = regexp.MustCompile(`^\s*[-*+•]\s+\[[ xX]\]\s+`)
	feishuSubLineBulletRe   = regexp.MustCompile(`^\s*[-*+•]\s+`)
	feishuSubLineNumberRe   = regexp.MustCompile(`^\s*\d+[.)]\s+`)
	feishuSubDividerRe      = regexp.MustCompile(`^\s*(?:[-*_=\s]{3,}|\|[\s:|-]+\|)\s*$`)
	feishuSubBareURLRe      = regexp.MustCompile(`(?i)https?://[^\s，。；、）)】\]"'<>]+`)
	feishuSubWinPathRe      = regexp.MustCompile(`[A-Za-z]:\\[^\s，。；、）)】\]"'<>]+`)
	feishuSubHomePathRe     = regexp.MustCompile(`~/[A-Za-z0-9._/@:+~-]+`)
	feishuSubAbsPathRe      = regexp.MustCompile(`(^|[^A-Za-z0-9_.:/-])((?:/(?:Users|home|data\d*|tmp|var|etc|opt|usr|root|private|mnt|srv|workspace|proc)/[A-Za-z0-9._/@:+-]+)|(?:/[A-Za-z0-9._-]+){3,}(?::\d+(?:[-:]\d+)?)?(?:#L\d+(?:-L?\d+)?)?)`)
	feishuSubRelFilePathRe  = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_.:/-])((?:/?[A-Za-z0-9._-]+(?:/[A-Za-z0-9._-]+)+)\.(?:go|js|jsx|ts|tsx|mjs|cjs|py|rs|java|kt|c|cc|cpp|h|hpp|rb|php|sh|bash|zsh|sql|json|jsonl|ya?ml|toml|ini|conf|cfg|env|md|txt|log|css|scss|html|xml|svg|csv|db|sqlite|lock)(?::\d+(?:[-:]\d+)?)?(?:#L\d+(?:-L?\d+)?)?)`)
	feishuSubTriggerHashRe  = regexp.MustCompile(`(?i)#t\d+(?:/#?t\d+)*`)
	feishuSubBareIDRe       = regexp.MustCompile(`(^|[^A-Za-z0-9_])(?:[te]\d{3,}|(?:ou|oc|om|on|cli|evt)_[A-Za-z0-9_-]{4,}|chat:[A-Za-z0-9_-]+|peer(?:-req)?:[A-Za-z0-9_:-]+)($|[^A-Za-z0-9_])`)
	feishuSubUUIDRe         = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	feishuSubCommitSHARe    = regexp.MustCompile(`(?i)\b(?:commit|sha|rev)\s+[0-9a-f]{7,40}\b`)
	feishuSubLongHexRe      = regexp.MustCompile(`\b[0-9a-fA-F]{12,40}\b`)
	feishuSubParenSHARe     = regexp.MustCompile(`(?i)([（(])\s*([0-9a-f]{7,40})\s*([）)])`)
	feishuSubEmptyPtrWrapRe = regexp.MustCompile(`(?i)(?:（|\()\s*(?:详见|见|路径|文件|位于|参考|提交|分支|see|in|at|from|commit|ref)?[\s:：,，、;；·/-]*(?:）|\))`)
	feishuSubEmptyBracketRe = regexp.MustCompile(`(?:【[\s:：,，、;；·/-]*】|\[[\s:：,，、;；·/-]*\]|「\s*」)`)
	feishuSubMultiPunctRe   = regexp.MustCompile(`([，,、；;])\s*[，,、；;]+`)
)

var genericWorkerSlugs = map[string]bool{
	"worker": true, "router": true, "calico": true, "agent": true,
	"claude": true, "codex": true, "cursor": true, "doubao": true,
	"antigravity": true, "agy": true, "pi": true, "omp": true,
}

// boundCJKSuffixes are single CJK characters that usually form a compound noun
// with the preceding topic (e.g. "登录" + "态") rather than starting a new clause.
const boundCJKSuffixes = "态率数量性化中里内外上下前后时页端器层口点项组表库池链键值码权费额度期制型版号名称词语句段文图片卡"

func collapseSingleLine(s string) string {
	if s == "" {
		return ""
	}
	s = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func clipSubtitleRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" || maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	r := []rune(s)
	head := strings.TrimRight(string(r[:maxRunes-1]), " \t·•-—/:：,，;；、")
	if head == "" {
		head = strings.TrimSpace(string(r[:maxRunes-1]))
	}
	return head + "…"
}

func looksLikeHexHash(s string) bool {
	hasDigit := false
	hasHexLetter := false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F'):
			hasHexLetter = true
		default:
			return false
		}
	}
	return (hasDigit && hasHexLetter) || len(s) >= 16
}

func stripFeishuSubtitleMarkdown(s string) string {
	if s == "" {
		return ""
	}
	s = sanitizeFeishuCardText(s)
	s = feishuSubAtTagRe.ReplaceAllString(s, " ")
	s = feishuSubFontTagRe.ReplaceAllString(s, "")
	s = feishuSubBrTagRe.ReplaceAllString(s, "\n")
	s = feishuSubMDImageRe.ReplaceAllString(s, "$1")
	s = feishuSubMDLinkRe.ReplaceAllString(s, "$1")
	s = feishuSubInlineCodeRe.ReplaceAllString(s, "$1")
	s = feishuSubBoldStarRe.ReplaceAllString(s, "$1")
	s = feishuSubBoldUnderRe.ReplaceAllString(s, "$1")
	s = feishuSubStrikeRe.ReplaceAllString(s, "$1")
	s = feishuSubItalicStarRe.ReplaceAllString(s, "$1")
	for range 2 {
		s = feishuSubItalicUnderRe.ReplaceAllString(s, "$1$2$3")
	}
	s = strings.NewReplacer("**", "", "~~", "", "`", "").Replace(s)
	return s
}

func stripFeishuSubtitleNoise(s string) string {
	if s == "" {
		return ""
	}
	s = feishuSubBareURLRe.ReplaceAllString(s, " ")
	s = feishuSubWinPathRe.ReplaceAllString(s, " ")
	s = feishuSubHomePathRe.ReplaceAllString(s, " ")
	for range 2 {
		s = feishuSubAbsPathRe.ReplaceAllString(s, "$1")
		s = feishuSubRelFilePathRe.ReplaceAllString(s, "$1")
	}
	s = feishuSubTriggerHashRe.ReplaceAllString(s, " ")
	s = feishuSubUUIDRe.ReplaceAllString(s, " ")
	s = feishuSubCommitSHARe.ReplaceAllString(s, " ")
	s = feishuSubParenSHARe.ReplaceAllStringFunc(s, func(m string) string {
		sub := feishuSubParenSHARe.FindStringSubmatch(m)
		if len(sub) == 4 && looksLikeHexHash(sub[2]) {
			return ""
		}
		return m
	})
	s = feishuSubLongHexRe.ReplaceAllStringFunc(s, func(m string) string {
		if looksLikeHexHash(m) {
			return ""
		}
		return m
	})
	for range 2 {
		s = feishuSubBareIDRe.ReplaceAllString(s, "$1$2")
	}
	s = strings.ReplaceAll(s, "📎", " ")
	for range 3 {
		prev := s
		s = feishuSubEmptyPtrWrapRe.ReplaceAllString(s, "")
		s = feishuSubEmptyBracketRe.ReplaceAllString(s, "")
		if s == prev {
			break
		}
	}
	s = feishuSubMultiPunctRe.ReplaceAllString(s, "$1")
	s = strings.NewReplacer(
		"（ ", "（", " ）", "）",
		"( ", "(", " )", ")",
		"【 ", "【", " 】", "】",
		" ，", "，", " 。", "。", " ：", "：", " ；", "；", " 、", "、",
		" ？", "？", " ！", "！",
	).Replace(s)
	s = collapseSingleLine(s)
	s = strings.TrimLeft(s, " \t·•-—/:：,，;；、|。.")
	s = strings.TrimRight(s, " \t·•-—/:：,，;；、|")
	return strings.TrimSpace(s)
}

func sanitizeFeishuCardSubtitle(raw string) string {
	s := collapseSingleLine(stripFeishuSubtitleMarkdown(raw))
	if s == "" {
		return ""
	}
	return clipSubtitleRunes(s, feishuCardSubtitleMaxRunes)
}

func isReadableWorkerLabel(label, workerName string) bool {
	s := collapseSingleLine(sanitizeFeishuCardText(label))
	if s == "" {
		return false
	}
	if workerName != "" && strings.EqualFold(s, strings.TrimSpace(workerName)) {
		return false
	}
	if feishuSubBareURLRe.MatchString(s) || feishuSubWinPathRe.MatchString(s) ||
		feishuSubHomePathRe.MatchString(s) || feishuSubAbsPathRe.MatchString(s) ||
		feishuSubRelFilePathRe.MatchString(s) || feishuSubUUIDRe.MatchString(s) ||
		feishuSubTriggerHashRe.MatchString(s) {
		return false
	}
	if stripFeishuSubtitleNoise(stripFeishuSubtitleMarkdown(s)) == "" {
		return false
	}
	hasCJKOrNonASCII := false
	hasSpace := false
	asciiLetters := 0
	hasSlugSep := false
	hasDigit := false
	var firstRune rune
	for i, r := range s {
		if i == 0 {
			firstRune = r
		}
		switch {
		case unicode.Is(unicode.Han, r) || (r > 127 && unicode.IsLetter(r)):
			hasCJKOrNonASCII = true
		case r == ' ':
			hasSpace = true
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			asciiLetters++
		case r >= '0' && r <= '9':
			hasDigit = true
		case r == '-' || r == '_' || r == '/' || r == '\\':
			hasSlugSep = true
		}
	}
	if hasCJKOrNonASCII {
		return true
	}
	if genericWorkerSlugs[strings.ToLower(s)] {
		return false
	}
	if hasSpace && asciiLetters >= 2 && !strings.ContainsAny(s, "/\\") {
		return true
	}
	if !hasSlugSep && !hasDigit && asciiLetters >= 3 && unicode.IsUpper(firstRune) {
		return true
	}
	return false
}

func firstVisibleBodyLine(raw string) string {
	if raw == "" {
		return ""
	}
	s := sanitizeFeishuCardText(raw)
	s = feishuSubBrTagRe.ReplaceAllString(s, "\n")
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") || feishuSubDividerRe.MatchString(trimmed) {
			continue
		}
		for range 4 {
			prev := trimmed
			trimmed = feishuSubLineHeadingRe.ReplaceAllString(trimmed, "")
			trimmed = feishuSubLineQuoteRe.ReplaceAllString(trimmed, "")
			trimmed = feishuSubLineTaskRe.ReplaceAllString(trimmed, "")
			trimmed = feishuSubLineBulletRe.ReplaceAllString(trimmed, "")
			trimmed = feishuSubLineNumberRe.ReplaceAllString(trimmed, "")
			trimmed = strings.TrimSpace(trimmed)
			if trimmed == prev {
				break
			}
		}
		cleaned := collapseSingleLine(stripFeishuSubtitleMarkdown(trimmed))
		if cleaned != "" {
			return cleaned
		}
	}
	return ""
}

func normalizeDedupKey(s string) string {
	return strings.ToLower(strings.Trim(strings.TrimSpace(s), " \t。！？?!.：:,，;；·-—「」\"'"))
}

func allInformativeRunesInTopic(ctx, topic string) bool {
	topicRunes := map[rune]bool{}
	for _, r := range strings.ToLower(topic) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			topicRunes[r] = true
		}
	}
	hasInformative := false
	for _, r := range strings.ToLower(ctx) {
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) {
			continue
		}
		hasInformative = true
		if !topicRunes[r] {
			return false
		}
	}
	return hasInformative
}

func hasFoldRunePrefix(s, prefix string) (rest string, ok bool) {
	sr := []rune(s)
	pr := []rune(prefix)
	if len(sr) < len(pr) || len(pr) == 0 {
		return s, false
	}
	if !strings.EqualFold(string(sr[:len(pr)]), prefix) {
		return s, false
	}
	return string(sr[len(pr):]), true
}

func isASCIIAlphaNum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func dedupContextAgainstTopic(ctx, topic string) string {
	ctx = strings.TrimSpace(ctx)
	topic = strings.TrimSpace(topic)
	if ctx == "" {
		return ""
	}
	if topic == "" {
		return ctx
	}
	ctxNorm := normalizeDedupKey(ctx)
	topicNorm := normalizeDedupKey(topic)
	if ctxNorm == "" || ctxNorm == topicNorm || strings.Contains(topicNorm, ctxNorm) || allInformativeRunesInTopic(ctxNorm, topicNorm) {
		return ""
	}
	if rawRest, ok := hasFoldRunePrefix(ctx, topic); ok {
		trimmedRest := strings.TrimLeft(rawRest, " \t：:·—-,，、/|.。")
		hadSep := len(trimmedRest) < len(rawRest)
		if trimmedRest == "" {
			return ""
		}
		stripOK := false
		if hadSep {
			stripOK = true
		} else {
			topicRunes := []rune(topic)
			lastTopic := topicRunes[len(topicRunes)-1]
			firstRest, _ := utf8.DecodeRuneInString(trimmedRest)
			if isASCIIAlphaNum(lastTopic) {
				stripOK = !isASCIIAlphaNum(firstRest)
			} else if len(topicRunes) >= 3 && utf8.RuneCountInString(trimmedRest) >= 2 && !strings.ContainsRune(boundCJKSuffixes, firstRest) {
				stripOK = true
			}
		}
		if stripOK {
			restNorm := normalizeDedupKey(trimmedRest)
			if restNorm == "" || restNorm == topicNorm || strings.Contains(topicNorm, restNorm) || allInformativeRunesInTopic(restNorm, topicNorm) {
				return ""
			}
			return trimmedRest
		}
	}
	return ctx
}

func textDuplicatesSubtitle(target, cand string) bool {
	targetNorm := normalizeDedupKey(target)
	candNorm := normalizeDedupKey(cand)
	if targetNorm == "" || candNorm == "" {
		return false
	}
	if targetNorm == candNorm {
		return true
	}
	if rest, ok := hasFoldRunePrefix(targetNorm, candNorm); ok {
		if rest == "" {
			return true
		}
		candRunes := []rune(candNorm)
		lastCand := candRunes[len(candRunes)-1]
		firstRest, _ := utf8.DecodeRuneInString(rest)
		if !(isASCIIAlphaNum(lastCand) && isASCIIAlphaNum(firstRest)) {
			return true
		}
	}
	return false
}

func feishuSubtitleDuplicatesBody(cand string, n notice) bool {
	if cand == "" {
		return true
	}
	if line := firstVisibleBodyLine(n.text); textDuplicatesSubtitle(line, cand) {
		return true
	}
	if n.re != nil {
		qt := strings.TrimSpace(n.re.Text)
		if n.re.Who == "你选择了" {
			qt = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(qt, "「"), "」"))
		}
		if line := firstVisibleBodyLine(qt); textDuplicatesSubtitle(line, cand) {
			return true
		}
	}
	return false
}

// feishuSingleNoticeContext returns optional single-line metadata for one
// notice card header. It only emits a human-readable Worker label that is
// distinct from both the header topic and the card's rendered body/quote; it
// never copies excerpts from the message body or inline quote into
// header.subtitle (chat-list and mobile push previews use config.summary).
func feishuSingleNoticeContext(n notice, topic string) string {
	workerName := ""
	if n.re != nil {
		workerName = n.re.Worker
	}
	wl := cleanWorkerLabel(n.workerLabel)
	if !isReadableWorkerLabel(wl, workerName) {
		return ""
	}
	cand := stripFeishuSubtitleNoise(stripFeishuSubtitleMarkdown(wl))
	if cand = dedupContextAgainstTopic(cand, topic); cand == "" {
		return ""
	}
	if feishuSubtitleDuplicatesBody(cand, n) {
		return ""
	}
	return cand
}

func feishuCombineTopicAndContext(topic, ctx string, maxRunes int, preserveCtx bool) string {
	topic = collapseSingleLine(stripFeishuSubtitleMarkdown(topic))
	ctx = collapseSingleLine(ctx)
	if topic == "" {
		return clipSubtitleRunes(ctx, maxRunes)
	}
	if ctx == "" {
		return clipSubtitleRunes(topic, maxRunes)
	}
	const sep = " · "
	tRunes := utf8.RuneCountInString(topic)
	cRunes := utf8.RuneCountInString(ctx)
	if tRunes+3+cRunes <= maxRunes {
		return topic + sep + ctx
	}
	if preserveCtx {
		availTopic := maxRunes - 3 - cRunes
		if availTopic < 4 {
			return clipSubtitleRunes(ctx, maxRunes)
		}
		return clipSubtitleRunes(topic, availTopic) + sep + ctx
	}
	availCtx := maxRunes - 3 - tRunes
	if availCtx >= 6 {
		return topic + sep + clipSubtitleRunes(ctx, availCtx)
	}
	ctxBudget := min(cRunes, 16)
	availTopic := maxRunes - 3 - ctxBudget
	if availTopic < 6 {
		return clipSubtitleRunes(topic, maxRunes)
	}
	return clipSubtitleRunes(topic, availTopic) + sep + clipSubtitleRunes(ctx, maxRunes-3-availTopic)
}

func feishuBatchSummary(ns []notice) string {
	actionCount := 0
	errorCount := 0
	for _, n := range ns {
		switch {
		case n.needsYou():
			actionCount++
		case n.tone == "error":
			errorCount++
		}
	}
	switch {
	case actionCount > 0:
		return fmt.Sprintf("待你拍板（%d 项）", actionCount)
	case errorCount > 0:
		return fmt.Sprintf("出错（%d 项）", errorCount)
	default:
		return fmt.Sprintf("%d 条进展", len(ns))
	}
}

func feishuCardUniqueTopics(ns []notice) (uniqueTopics []string, hasUntagged bool) {
	seenTopics := map[string]bool{}
	for _, n := range ns {
		tp := feishuCardTopic(n.topic)
		if tp == "" {
			hasUntagged = true
			continue
		}
		k := strings.ToLower(tp)
		if !seenTopics[k] {
			seenTopics[k] = true
			uniqueTopics = append(uniqueTopics, tp)
		}
	}
	return uniqueTopics, hasUntagged
}

func feishuBatchTopicTitle(uniqueTopics []string, hasUntagged bool, maxRunes int) string {
	if len(uniqueTopics) == 0 {
		return ""
	}
	cleanTopics := make([]string, 0, len(uniqueTopics))
	for _, tp := range uniqueTopics {
		if c := collapseSingleLine(stripFeishuSubtitleMarkdown(tp)); c != "" {
			cleanTopics = append(cleanTopics, c)
		}
	}
	if len(cleanTopics) == 0 {
		return ""
	}
	if len(cleanTopics) == 1 {
		if !hasUntagged {
			return clipSubtitleRunes(cleanTopics[0], maxRunes)
		}
		const suffix = " 等"
		avail := maxRunes - utf8.RuneCountInString(suffix)
		return clipSubtitleRunes(cleanTopics[0], avail) + suffix
	}
	if len(cleanTopics) == 2 {
		cand := cleanTopics[0] + " · " + cleanTopics[1]
		if hasUntagged {
			cand += " 等"
		}
		if utf8.RuneCountInString(cand) <= maxRunes {
			return cand
		}
		suffix := " 等 2 个话题"
		avail := maxRunes - utf8.RuneCountInString(suffix)
		return clipSubtitleRunes(cleanTopics[0], avail) + suffix
	}
	suffix := fmt.Sprintf(" 等 %d 个话题", len(cleanTopics))
	twoJoined := cleanTopics[0] + " · " + cleanTopics[1] + suffix
	if utf8.RuneCountInString(twoJoined) <= maxRunes {
		return twoJoined
	}
	avail := maxRunes - utf8.RuneCountInString(suffix)
	return clipSubtitleRunes(cleanTopics[0], avail) + suffix
}

func trimCalicoStatusPrefix(s string) string {
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "Calico · "); ok {
		return strings.TrimSpace(rest)
	}
	return s
}

func feishuBatchTopicWithSuffix(uniqueTopics []string, hasUntagged bool, suffixLabel string, maxRunes int) string {
	if len(uniqueTopics) == 0 {
		return clipSubtitleRunes(suffixLabel, maxRunes)
	}
	cleanTopics := make([]string, 0, len(uniqueTopics))
	for _, tp := range uniqueTopics {
		if c := collapseSingleLine(stripFeishuSubtitleMarkdown(tp)); c != "" {
			cleanTopics = append(cleanTopics, c)
		}
	}
	if len(cleanTopics) == 0 {
		return clipSubtitleRunes(suffixLabel, maxRunes)
	}
	if len(cleanTopics) == 1 {
		prefix := cleanTopics[0]
		if hasUntagged {
			suffix := "等 · " + suffixLabel
			avail := maxRunes - utf8.RuneCountInString(suffix)
			if avail < 4 {
				return clipSubtitleRunes(suffixLabel, maxRunes)
			}
			return clipSubtitleRunes(prefix, avail) + suffix
		}
		return feishuCombineTopicAndContext(prefix, suffixLabel, maxRunes, true)
	}
	if len(cleanTopics) == 2 {
		joined := cleanTopics[0] + "、" + cleanTopics[1]
		if hasUntagged {
			joined += "等"
		}
		cand := joined + " · " + suffixLabel
		if utf8.RuneCountInString(cand) <= maxRunes {
			return cand
		}
	}
	suffix := fmt.Sprintf("等 %d 个话题 · %s", len(cleanTopics), suffixLabel)
	avail := maxRunes - utf8.RuneCountInString(suffix)
	if avail < 4 {
		return clipSubtitleRunes(suffixLabel, maxRunes)
	}
	return clipSubtitleRunes(cleanTopics[0], avail) + suffix
}

// feishuCardHeaderFields computes the Feishu Card 2.0 header title & subtitle:
//   - Normal default cards promote the short topic (or concise multi-topic join)
//     to header.title (falling back to "Calico" only when untagged).
//   - Actionable / error / resolved cards drop the redundant "Calico · " prefix
//     and synthesize "话题 · 需要你" / "话题 · 出错了" / "话题 · 已处理" (or compact
//     multi-topic equivalents) in header.title, falling back to "需要你" / "出错了" /
//     "已处理" when untagged.
//   - header.subtitle only carries additive metadata not rendered in the card
//     body: a readable Worker label (deduplicated against topic and body/quote)
//     on single-notice cards, or a compact count summary on multi-notice batches.
//     Single cards without distinct metadata omit header.subtitle cleanly while
//     config.summary.content continues to provide chat-list and push previews.
func feishuCardHeaderFields(ns []notice, statusTitle, template string) (title, subtitle string) {
	if template != "default" {
		statusTitle = trimCalicoStatusPrefix(statusTitle)
	}
	if strings.TrimSpace(statusTitle) == "" {
		statusTitle = "Calico"
	}
	if len(ns) == 0 {
		return statusTitle, ""
	}
	uniqueTopics, hasUntagged := feishuCardUniqueTopics(ns)

	if template == "default" {
		if len(ns) == 1 {
			tp := ""
			if len(uniqueTopics) == 1 {
				tp = collapseSingleLine(stripFeishuSubtitleMarkdown(uniqueTopics[0]))
			}
			ctx := feishuSingleNoticeContext(ns[0], tp)
			if tp != "" {
				return clipSubtitleRunes(tp, feishuCardTopicMaxRunes), clipSubtitleRunes(ctx, feishuCardSubtitleMaxRunes)
			}
			return statusTitle, clipSubtitleRunes(ctx, feishuCardSubtitleMaxRunes)
		}
		batchSub := feishuBatchSummary(ns)
		if batchTitle := feishuBatchTopicTitle(uniqueTopics, hasUntagged, feishuCardTopicMaxRunes); batchTitle != "" {
			return batchTitle, batchSub
		}
		return statusTitle, batchSub
	}

	if len(ns) == 1 {
		tpClean := ""
		if len(uniqueTopics) == 1 {
			tpClean = collapseSingleLine(stripFeishuSubtitleMarkdown(uniqueTopics[0]))
		}
		ctx := feishuSingleNoticeContext(ns[0], tpClean)
		return feishuCombineTopicAndContext(tpClean, statusTitle, feishuCardTopicMaxRunes, true),
			clipSubtitleRunes(ctx, feishuCardSubtitleMaxRunes)
	}
	batchSub := feishuBatchSummary(ns)
	return feishuBatchTopicWithSuffix(uniqueTopics, hasUntagged, statusTitle, feishuCardTopicMaxRunes),
		clipSubtitleRunes(batchSub, feishuCardSubtitleMaxRunes)
}

// feishuCardTopic cleans and bounds a topic title for Feishu card headers
// (single line, IPv6-sanitized, rune-capped with an ellipsis). Returns "" when
// blank so untagged cards omit the topic cleanly.
func feishuCardTopic(raw string) string {
	s := cleanTopic(sanitizeFeishuCardText(raw))
	if s == "" {
		return ""
	}
	return clipSubtitleRunes(s, feishuCardTopicMaxRunes)
}

// buildFeishuCardHeader builds a Feishu Card JSON 2.0 header, adding a single-
// line plain_text subtitle only when subtitle is non-empty after sanitization.
func buildFeishuCardHeader(title, template, subtitle string) map[string]any {
	if strings.TrimSpace(title) == "" {
		title = "Calico"
	}
	h := map[string]any{
		"title":    map[string]string{"tag": "plain_text", "content": title},
		"template": template,
	}
	if sub := sanitizeFeishuCardSubtitle(subtitle); sub != "" {
		h["subtitle"] = map[string]string{"tag": "plain_text", "content": sub}
	}
	return h
}

// larkCard is a Feishu card (JSON 2.0): the header says how much it matters
// (orange when it needs you, as on the page), the body is Calico's own
// Markdown, and a button opens Calico.
func larkCard(ns []notice, link string) string {
	link = larkJumpURL(link)
	title, color := "Calico", "default" // plain white: colour only when it needs you
	for _, n := range ns {
		switch {
		case n.needsYou():
			title, color = "需要你", "orange"
		case n.tone == "error" && color != "orange":
			title, color = "出错了", "red"
		}
	}
	uniqueTopics, hasUntagged := feishuCardUniqueTopics(ns)
	headerTitle, headerSubtitle := feishuCardHeaderFields(ns, title, color)
	mixedBatchTopics := len(ns) > 1 && (len(uniqueTopics) > 1 || (len(uniqueTopics) == 1 && hasUntagged))

	var els []any
	for i, n := range ns {
		if i > 0 {
			els = append(els, map[string]any{"tag": "hr"})
		}
		t := clipFeishuCardMarkdown(sanitizeFeishuCardText(n.text), 1500)
		if n.re != nil {
			t = "<font color='grey'>↩ " + larkEscape(n.re.line()) + "</font>\n" + t
		}
		itemLabel := ""
		if len(ns) > 1 && ((n.tone != "" && n.tone != "calico") || n.needsYou()) {
			itemLabel = "**" + n.label() + "**"
		}
		itemTopic := ""
		if mixedBatchTopics {
			if tp := feishuCardTopic(n.topic); tp != "" {
				itemTopic = "<font color='grey'>" + larkEscape(tp) + "</font>"
			}
		}
		switch {
		case itemLabel != "" && itemTopic != "":
			t = itemLabel + " · " + itemTopic + "\n" + t
		case itemLabel != "":
			t = itemLabel + "\n" + t
		case itemTopic != "":
			t = itemTopic + "\n" + t
		}
		if len(n.options) > 0 {
			var qs []string
			for _, o := range n.options {
				qs = append(qs, "「"+larkEscape(o)+"」")
			}
			t += "\n<font color='grey'>可选：" + strings.Join(qs, " · ") + "</font>"
		}
		els = append(els, map[string]any{"tag": "markdown", "content": t})
	}
	if link != "" {
		els = append(els, map[string]any{
			"tag": "button", "type": "default", "width": "default",
			"text":      map[string]string{"tag": "plain_text", "content": "打开 Calico"},
			"behaviors": []any{map[string]string{"type": "open_url", "default_url": link}},
		})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.Encode(map[string]any{
		"schema": "2.0",
		"config": map[string]any{"summary": map[string]string{"content": clip(cardSummary(ns), 60)}},
		"header": buildFeishuCardHeader(headerTitle, color, headerSubtitle),
		"body":   map[string]any{"elements": els},
	})
	return strings.TrimSuffix(buf.String(), "\n")
}

// larkEscape keeps quoted text from being read as card Markdown.
var larkEscape = strings.NewReplacer("<", "&lt;", ">", "&gt;", "*", "\\*", "`", "'", "[", "\\[", "_", "\\_").Replace

// cardSummary is what the chat list shows for the card: the first line of
// what matters most (needs you, then an error, else the latest), without
// the Markdown marks the list would show as they are.
var mdMarks = strings.NewReplacer("**", "", "__", "", "`", "")

func cardSummary(ns []notice) string {
	if len(ns) == 0 {
		return "Calico"
	}
	pick := ns[len(ns)-1]
	for _, n := range ns {
		if n.tone == "error" {
			pick = n
		}
	}
	for _, n := range ns {
		if n.needsYou() {
			pick = n
		}
	}
	for _, l := range strings.Split(sanitizeFeishuCardText(pick.text), "\n") {
		trim := strings.TrimSpace(l)
		if trim == "" || strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") || feishuSubDividerRe.MatchString(trim) {
			continue
		}
		l = feishuSubAtTagRe.ReplaceAllString(l, " ")
		l = feishuSubFontTagRe.ReplaceAllString(l, "")
		l = feishuSubBrTagRe.ReplaceAllString(l, " ")
		l = feishuSubMDImageRe.ReplaceAllString(l, "$1")
		l = mdMarks.Replace(l)
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#>-*•▸ "))
		if l != "" {
			return collapseSingleLine(l)
		}
	}
	return pick.label()
}

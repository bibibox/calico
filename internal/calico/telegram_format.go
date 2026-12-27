package calico

import (
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	telegramCallbackDataMaxBytes = 64
	telegramButtonLabelMaxRunes  = 60
	telegramSafeHTMLMaxRunes     = 3950
)

type telegramInlineKeyboardButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

type telegramInlineKeyboardMarkup struct {
	InlineKeyboard [][]telegramInlineKeyboardButton `json:"inline_keyboard"`
}

type telegramFormattedChunk struct {
	html        string
	plain       string
	replyMarkup *telegramInlineKeyboardMarkup
	entryID     string
}

type telegramNoticePiece struct {
	html        string
	plain       string
	replyMarkup *telegramInlineKeyboardMarkup
	entryID     string
}

var (
	tgCodeLangRe = regexp.MustCompile(`^[A-Za-z0-9_+.-]{1,32}$`)
	tgHeadingRe  = regexp.MustCompile(`^#{1,6}[ \t]+(.+?)(?:[ \t]+#+)?[ \t]*$`)
)

// buildTelegramOptionsMarkup builds a one-button-per-row InlineKeyboard for
// Calico --opt quick choices, enforcing Telegram's 64-byte callback_data limit.
func buildTelegramOptionsMarkup(entryID string, options []string) *telegramInlineKeyboardMarkup {
	eid := strings.TrimSpace(entryID)
	opts := cleanOptions(options)
	if eid == "" || len(opts) == 0 {
		return nil
	}
	rows := make([][]telegramInlineKeyboardButton, 0, len(opts))
	for i, opt := range opts {
		idx := i + 1
		cbData := fmt.Sprintf("opt:%s:%d", eid, idx)
		if len(cbData) > telegramCallbackDataMaxBytes {
			return nil
		}
		label := fmt.Sprintf("%d. %s", idx, clip(opt, telegramButtonLabelMaxRunes))
		rows = append(rows, []telegramInlineKeyboardButton{{
			Text:         label,
			CallbackData: cbData,
		}})
	}
	if len(rows) == 0 {
		return nil
	}
	return &telegramInlineKeyboardMarkup{InlineKeyboard: rows}
}

// parseTelegramOptionCallbackData parses callback_data of the form
// "opt:<entryID>:<1-based-index>".
func parseTelegramOptionCallbackData(data string) (entryID string, index int, ok bool) {
	s := strings.TrimSpace(data)
	if !strings.HasPrefix(s, "opt:") {
		return "", 0, false
	}
	rest := strings.TrimPrefix(s, "opt:")
	sep := strings.LastIndexByte(rest, ':')
	if sep <= 0 || sep == len(rest)-1 {
		return "", 0, false
	}
	eid := strings.TrimSpace(rest[:sep])
	idxStr := strings.TrimSpace(rest[sep+1:])
	idx, err := strconv.Atoi(idxStr)
	if err != nil || idx < 1 || eid == "" || strings.ContainsAny(eid, " \t\r\n:") {
		return "", 0, false
	}
	return eid, idx, true
}

// markdownToTelegramHTML converts common Markdown (fenced code blocks, inline
// code, headings, bold, italic, and http/https links) into strictly balanced,
// HTML-escaped Telegram Bot API HTML safe for parse_mode="HTML".
func markdownToTelegramHTML(md string) string {
	if md == "" {
		return ""
	}
	src := strings.ReplaceAll(md, "\r\n", "\n")
	lines := strings.Split(src, "\n")

	var out strings.Builder
	var normalLines []string

	flushNormal := func() {
		if len(normalLines) == 0 {
			return
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		for i, line := range normalLines {
			if i > 0 {
				out.WriteByte('\n')
			}
			out.WriteString(renderTelegramMarkdownLine(line))
		}
		normalLines = normalLines[:0]
	}

	inFence := false
	fenceLen := 0
	fenceLang := ""
	var fenceLines []string

	flushFence := func() {
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		code := html.EscapeString(strings.Join(fenceLines, "\n"))
		if fenceLang != "" {
			out.WriteString(`<pre><code class="language-`)
			out.WriteString(html.EscapeString(fenceLang))
			out.WriteString(`">`)
		} else {
			out.WriteString("<pre><code>")
		}
		out.WriteString(code)
		out.WriteString("</code></pre>")
		fenceLines = fenceLines[:0]
		fenceLang = ""
		fenceLen = 0
		inFence = false
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if n, lang, isOpen := parseBacktickFenceOpen(trimmed); isOpen {
				flushNormal()
				inFence = true
				fenceLen = n
				fenceLang = lang
				continue
			}
			normalLines = append(normalLines, line)
		} else {
			if isBacktickFenceClose(trimmed, fenceLen) {
				flushFence()
				continue
			}
			fenceLines = append(fenceLines, line)
		}
	}
	if inFence {
		// Unclosed fence: close cleanly so Telegram HTML tags are always balanced.
		flushFence()
	} else {
		flushNormal()
	}
	return out.String()
}

func parseBacktickFenceOpen(trimmed string) (count int, lang string, ok bool) {
	if len(trimmed) < 3 || trimmed[0] != '`' {
		return 0, "", false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == '`' {
		n++
	}
	if n < 3 {
		return 0, "", false
	}
	rest := strings.TrimSpace(trimmed[n:])
	// Inline triple-backtick span on a single line (e.g. ```foo```) is NOT a block fence.
	if strings.ContainsRune(rest, '`') {
		return 0, "", false
	}
	if rest != "" {
		fields := strings.Fields(rest)
		if len(fields) > 0 && tgCodeLangRe.MatchString(fields[0]) {
			lang = fields[0]
		}
	}
	return n, lang, true
}

func isBacktickFenceClose(trimmed string, minTicks int) bool {
	if len(trimmed) < minTicks || trimmed[0] != '`' {
		return false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == '`' {
		n++
	}
	return n >= minTicks && strings.TrimSpace(trimmed[n:]) == ""
}

func renderTelegramMarkdownLine(line string) string {
	if m := tgHeadingRe.FindStringSubmatch(line); len(m) == 2 {
		inner := strings.TrimSpace(m[1])
		// Avoid redundant <b><b>...</b></b> when heading text is already wrapped in **...**.
		if len(inner) > 4 && strings.HasPrefix(inner, "**") && strings.HasSuffix(inner, "**") &&
			!strings.Contains(inner[2:len(inner)-2], "**") {
			inner = inner[2 : len(inner)-2]
		}
		return "<b>" + renderTelegramInlineMarkdown(inner, true) + "</b>"
	}
	return renderTelegramInlineMarkdown(line, false)
}

func renderTelegramInlineMarkdown(s string, inBold bool) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s) + 16)
	i := 0
	n := len(s)
	for i < n {
		// 1. Inline code (`...` or ``...``)
		if s[i] == '`' {
			ticks := 0
			for i+ticks < n && s[i+ticks] == '`' {
				ticks++
			}
			closePos := findClosingBackticks(s, i+ticks, ticks)
			if closePos >= 0 {
				code := s[i+ticks : closePos]
				if len(code) >= 2 && code[0] == ' ' && code[len(code)-1] == ' ' && strings.TrimSpace(code) != "" {
					code = code[1 : len(code)-1]
				}
				b.WriteString("<code>")
				b.WriteString(html.EscapeString(code))
				b.WriteString("</code>")
				i = closePos + ticks
				continue
			}
			b.WriteString(s[i : i+ticks])
			i += ticks
			continue
		}

		// 2. Markdown link [label](url)
		if s[i] == '[' {
			if label, rawURL, endPos, ok := parseInlineMarkdownLink(s, i); ok {
				if safeURL := sanitizeTelegramExternalLink(rawURL); safeURL != "" {
					b.WriteString(`<a href="`)
					b.WriteString(html.EscapeString(safeURL))
					b.WriteString(`">`)
					b.WriteString(renderTelegramInlineMarkdown(label, inBold))
					b.WriteString("</a>")
					i = endPos
					continue
				}
			}
		}

		// 3. Bold (**text**)
		if i+1 < n && s[i] == '*' && s[i+1] == '*' {
			if closePos := findClosingDoubleStar(s, i+2); closePos > i+2 {
				inner := s[i+2 : closePos]
				if !inBold {
					b.WriteString("<b>")
					b.WriteString(renderTelegramInlineMarkdown(inner, true))
					b.WriteString("</b>")
				} else {
					b.WriteString(renderTelegramInlineMarkdown(inner, true))
				}
				i = closePos + 2
				continue
			}
		}

		// 4. Italic (*text*) - strict boundary checks so bullets and math ("2 * 3 * 4") stay untouched.
		if s[i] == '*' && (i+1 >= n || s[i+1] != '*') {
			if closePos := findClosingSingleStar(s, i); closePos > i+1 {
				inner := s[i+1 : closePos]
				b.WriteString("<i>")
				b.WriteString(renderTelegramInlineMarkdown(inner, inBold))
				b.WriteString("</i>")
				i = closePos + 1
				continue
			}
		}

		// Plain text rune (HTML-escaped).
		r, size := utf8.DecodeRuneInString(s[i:])
		switch r {
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '&':
			b.WriteString("&amp;")
		case '"':
			b.WriteString("&#34;")
		default:
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}

func findClosingBackticks(s string, start, ticks int) int {
	n := len(s)
	for j := start; j < n; {
		if s[j] != '`' {
			j++
			continue
		}
		k := j
		for k < n && s[k] == '`' {
			k++
		}
		if k-j == ticks {
			return j
		}
		j = k
	}
	return -1
}

func parseInlineMarkdownLink(s string, start int) (label, rawURL string, endPos int, ok bool) {
	n := len(s)
	if start >= n || s[start] != '[' {
		return "", "", 0, false
	}
	depth := 1
	closeBracket := -1
	for j := start + 1; j < n; j++ {
		if s[j] == '`' {
			ticks := 0
			for j+ticks < n && s[j+ticks] == '`' {
				ticks++
			}
			if cp := findClosingBackticks(s, j+ticks, ticks); cp >= 0 {
				j = cp + ticks - 1
				continue
			}
		}
		if s[j] == '[' {
			depth++
		} else if s[j] == ']' {
			depth--
			if depth == 0 {
				closeBracket = j
				break
			}
		}
	}
	if closeBracket < 0 || closeBracket+1 >= n || s[closeBracket+1] != '(' {
		return "", "", 0, false
	}
	label = s[start+1 : closeBracket]
	if strings.TrimSpace(label) == "" {
		return "", "", 0, false
	}
	pDepth := 1
	closeParen := -1
	for j := closeBracket + 2; j < n; j++ {
		if s[j] == '(' {
			pDepth++
		} else if s[j] == ')' {
			pDepth--
			if pDepth == 0 {
				closeParen = j
				break
			}
		} else if s[j] == ' ' || s[j] == '\t' || s[j] == '\n' {
			return "", "", 0, false
		}
	}
	if closeParen < 0 {
		return "", "", 0, false
	}
	rawURL = strings.TrimSpace(s[closeBracket+2 : closeParen])
	if rawURL == "" {
		return "", "", 0, false
	}
	return label, rawURL, closeParen + 1, true
}

func findClosingDoubleStar(s string, start int) int {
	n := len(s)
	if start >= n {
		return -1
	}
	firstR, _ := utf8.DecodeRuneInString(s[start:])
	if unicode.IsSpace(firstR) {
		return -1
	}
	for j := start; j+1 < n; {
		if s[j] == '`' {
			ticks := 0
			for j+ticks < n && s[j+ticks] == '`' {
				ticks++
			}
			if cp := findClosingBackticks(s, j+ticks, ticks); cp >= 0 {
				j = cp + ticks
				continue
			}
		}
		if s[j] == '*' && s[j+1] == '*' {
			prevR, _ := utf8.DecodeLastRuneInString(s[start:j])
			if !unicode.IsSpace(prevR) {
				return j
			}
			j += 2
			continue
		}
		j++
	}
	return -1
}

func findClosingSingleStar(s string, openIdx int) int {
	n := len(s)
	start := openIdx + 1
	if start >= n {
		return -1
	}
	firstR, _ := utf8.DecodeRuneInString(s[start:])
	if unicode.IsSpace(firstR) || firstR == '*' {
		return -1
	}
	for j := start; j < n; {
		if s[j] == '`' {
			ticks := 0
			for j+ticks < n && s[j+ticks] == '`' {
				ticks++
			}
			if cp := findClosingBackticks(s, j+ticks, ticks); cp >= 0 {
				j = cp + ticks
				continue
			}
		}
		if s[j] == '*' {
			if j+1 < n && s[j+1] == '*' {
				j += 2
				continue
			}
			prevR, _ := utf8.DecodeLastRuneInString(s[start:j])
			if !unicode.IsSpace(prevR) {
				return j
			}
		}
		j++
	}
	return -1
}

// splitMarkdownBlocksForTelegram splits Markdown text into chunks of at most
// maxRunes runes without breaking fenced code blocks across chunks, so each
// chunk renders to valid, self-contained, balanced Telegram HTML.
func splitMarkdownBlocksForTelegram(text string, maxRunes int) []string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return nil
	}
	if maxRunes < 120 {
		maxRunes = 120
	}
	if utf8.RuneCountInString(text) <= maxRunes {
		return []string{text}
	}

	type mdSegment struct {
		isCode bool
		lang   string
		text   string
	}

	lines := strings.Split(text, "\n")
	var segs []mdSegment
	var textBuf []string
	var codeBuf []string
	inFence := false
	fenceLen := 0
	fenceLang := ""

	flushText := func() {
		if len(textBuf) == 0 {
			return
		}
		t := strings.TrimSpace(strings.Join(textBuf, "\n"))
		if t != "" {
			segs = append(segs, mdSegment{isCode: false, text: t})
		}
		textBuf = textBuf[:0]
	}
	flushCode := func() {
		segs = append(segs, mdSegment{
			isCode: true,
			lang:   fenceLang,
			text:   strings.Join(codeBuf, "\n"),
		})
		codeBuf = codeBuf[:0]
		inFence = false
		fenceLen = 0
		fenceLang = ""
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if n, lang, isOpen := parseBacktickFenceOpen(trimmed); isOpen {
				flushText()
				inFence = true
				fenceLen = n
				fenceLang = lang
				continue
			}
			textBuf = append(textBuf, line)
		} else {
			if isBacktickFenceClose(trimmed, fenceLen) {
				flushCode()
				continue
			}
			codeBuf = append(codeBuf, line)
		}
	}
	if inFence {
		flushCode()
	} else {
		flushText()
	}

	wrapFence := func(lang, code string) string {
		if lang != "" {
			return "```" + lang + "\n" + code + "\n```"
		}
		return "```\n" + code + "\n```"
	}

	var atomicParts []string
	for _, seg := range segs {
		if !seg.isCode {
			atomicParts = append(atomicParts, splitTextByRunes(seg.text, maxRunes)...)
			continue
		}
		full := wrapFence(seg.lang, seg.text)
		if utf8.RuneCountInString(full) <= maxRunes {
			atomicParts = append(atomicParts, full)
			continue
		}
		overhead := len(seg.lang) + 10
		innerLimit := maxRunes - overhead
		if innerLimit < 80 {
			innerLimit = 80
		}
		for _, sub := range splitTextByRunes(seg.text, innerLimit) {
			atomicParts = append(atomicParts, wrapFence(seg.lang, sub))
		}
	}

	var chunks []string
	var cur strings.Builder
	curRunes := 0
	flushChunk := func() {
		if curRunes == 0 {
			return
		}
		chunks = append(chunks, cur.String())
		cur.Reset()
		curRunes = 0
	}
	for _, p := range atomicParts {
		pr := utf8.RuneCountInString(p)
		sep := 0
		if curRunes > 0 {
			sep = 2
		}
		if curRunes > 0 && curRunes+sep+pr > maxRunes {
			flushChunk()
		}
		if curRunes > 0 {
			cur.WriteString("\n\n")
			curRunes += 2
		}
		cur.WriteString(p)
		curRunes += pr
	}
	flushChunk()
	return chunks
}

// formatTelegramEntryChunks converts a single Calico Entry into clean,
// minimalist Telegram HTML + plain chunks with optional native InlineKeyboard
// buttons for --opt decision options.
func formatTelegramEntryChunks(e *Entry, maxRunes int) []telegramFormattedChunk {
	if e == nil {
		return nil
	}
	n := notice{
		tone:    e.Tone,
		text:    e.Text,
		options: cleanOptions(e.Options),
		check:   e.Check,
		entryID: e.ID,
	}
	if strings.TrimSpace(n.text) == "" && len(n.options) == 0 {
		return nil
	}
	return formatTelegramNoticeChunks([]notice{n}, maxRunes)
}

// formatTelegramNoticeChunks formats notices into minimalist HTML and
// plain-text chunks strictly bounded by maxRunes, preserving valid balanced
// HTML tags in every chunk and attaching native InlineKeyboard buttons for
// --opt options without cross-merging distinct interactive cards.
func formatTelegramNoticeChunks(ns []notice, maxRunes int) []telegramFormattedChunk {
	if maxRunes < 200 {
		maxRunes = 200
	}

	var pieces []telegramNoticePiece
	for _, n := range ns {
		pieces = append(pieces, splitSingleNoticeForTelegram(n, maxRunes-80)...)
	}
	if len(pieces) == 0 {
		return nil
	}

	var chunks []telegramFormattedChunk
	var curHTML, curPlain strings.Builder
	var curMarkup *telegramInlineKeyboardMarkup
	var curEntryID string
	curRunes := 0

	flush := func() {
		if curRunes == 0 {
			return
		}
		chunks = append(chunks, telegramFormattedChunk{
			html:        curHTML.String(),
			plain:       curPlain.String(),
			replyMarkup: curMarkup,
			entryID:     curEntryID,
		})
		curHTML.Reset()
		curPlain.Reset()
		curMarkup = nil
		curEntryID = ""
		curRunes = 0
	}

	for _, p := range pieces {
		pRunes := max(utf8.RuneCountInString(p.plain), utf8.RuneCountInString(p.html))
		sepRunes := 0
		if curRunes > 0 {
			sepRunes = 2
		}
		if curRunes > 0 && (curMarkup != nil || p.replyMarkup != nil || curRunes+sepRunes+pRunes > maxRunes || curRunes+sepRunes+pRunes > telegramSafeHTMLMaxRunes) {
			flush()
		}
		if curRunes > 0 {
			curHTML.WriteString("\n\n")
			curPlain.WriteString("\n\n")
			curRunes += 2
		}
		curHTML.WriteString(p.html)
		curPlain.WriteString(p.plain)
		curRunes += pRunes
		curEntryID = p.entryID
		if p.replyMarkup != nil {
			curMarkup = p.replyMarkup
		}
	}
	flush()

	if len(chunks) > 1 {
		total := len(chunks)
		for i := range chunks {
			prefix := fmt.Sprintf("(%d/%d)\n", i+1, total)
			chunks[i].plain = prefix + chunks[i].plain
			chunks[i].html = "<i>" + html.EscapeString(fmt.Sprintf("(%d/%d)", i+1, total)) + "</i>\n" + chunks[i].html
		}
	}
	return chunks
}

func splitSingleNoticeForTelegram(n notice, maxBodyRunes int) []telegramNoticePiece {
	if maxBodyRunes < 120 {
		maxBodyRunes = 120
	}
	var optsPlain, optsHTML string
	var markup *telegramInlineKeyboardMarkup
	if opts := cleanOptions(n.options); len(opts) > 0 { // numbered as on the buttons
		for i, o := range opts {
			opts[i] = fmt.Sprintf("%d. %s", i+1, o)
		}
		markup = buildTelegramOptionsMarkup(n.entryID, n.options)
		hint := "（回复序号即可拍板）"
		if markup != nil {
			hint = "（点击下方按钮或回复序号即可拍板）"
		}
		optsPlain = strings.Join(opts, "\n") + "\n" + hint
		optsHTML = html.EscapeString(optsPlain)
	}

	body := strings.TrimSpace(n.text)
	if body == "" && optsPlain == "" {
		return nil
	}
	overhead := utf8.RuneCountInString(optsPlain) + 4
	bodyLimit := maxBodyRunes - overhead
	if bodyLimit < 120 {
		bodyLimit = 120
	}
	parts := splitMarkdownBlocksForTelegram(body, bodyLimit)
	if len(parts) == 0 {
		parts = []string{""}
	}

	var boundedParts []string
	for _, part := range parts {
		if part == "" {
			boundedParts = append(boundedParts, "")
			continue
		}
		htmlCheck := markdownToTelegramHTML(part)
		if utf8.RuneCountInString(htmlCheck) <= telegramSafeHTMLMaxRunes-overhead {
			boundedParts = append(boundedParts, part)
			continue
		}
		subLimit := max(120, bodyLimit/2)
		boundedParts = append(boundedParts, splitMarkdownBlocksForTelegram(part, subLimit)...)
	}

	out := make([]telegramNoticePiece, 0, len(boundedParts))
	for i, part := range boundedParts {
		var pHTML, pPlain strings.Builder
		if part != "" {
			pHTML.WriteString(markdownToTelegramHTML(part))
			pPlain.WriteString(part)
		}
		var pieceMarkup *telegramInlineKeyboardMarkup
		if i == len(boundedParts)-1 && optsPlain != "" {
			if pPlain.Len() > 0 {
				pHTML.WriteString("\n\n")
				pPlain.WriteString("\n\n")
			}
			pHTML.WriteString(optsHTML)
			pPlain.WriteString(optsPlain)
			pieceMarkup = markup
		}
		if pPlain.Len() > 0 {
			out = append(out, telegramNoticePiece{
				html:        pHTML.String(),
				plain:       pPlain.String(),
				replyMarkup: pieceMarkup,
				entryID:     strings.TrimSpace(n.entryID),
			})
		}
	}
	return out
}

package web

import (
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

type cssDecl struct {
	file     string
	selector string
	prop     string
	val      string
	line     int
}

// stripCSSComments preserves newlines so reported line numbers stay exact while
// ignoring /* ... */ comments outside quoted strings.
func stripCSSComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	inStr := byte(0)
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inStr != 0 {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(src) {
				i++
				b.WriteByte(src[i])
			} else if c == inStr {
				inStr = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inStr = c
			b.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			b.WriteString("  ")
			i += 2
			for i < len(src) {
				if src[i] == '*' && i+1 < len(src) && src[i+1] == '/' {
					b.WriteString("  ")
					i++
					break
				}
				if src[i] == '\n' {
					b.WriteByte('\n')
				} else {
					b.WriteByte(' ')
				}
				i++
			}
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func normalizeCSSWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func shouldSkipCSSAtRule(header string) bool {
	low := strings.ToLower(strings.TrimSpace(header))
	for _, prefix := range []string{"@keyframes", "@-webkit-keyframes", "@property", "@font-face"} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	return false
}

// parseCSSDecls walks nested CSS blocks (including @media, @supports, and
// @starting-style) and returns declarations with their normalized enclosing selector.
func parseCSSDecls(file, src string) []cssDecl {
	clean := stripCSSComments(src)
	var out []cssDecl

	var walk func(parentSel, block string, startLine int)
	walk = func(parentSel, block string, startLine int) {
		var buf strings.Builder
		bufStartLine := startLine
		bufHasToken := false
		line := startLine
		inStr := byte(0)

		emitDecl := func(raw string, declLine int) {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" || strings.HasPrefix(trimmed, "@") {
				return
			}
			colon := strings.IndexByte(trimmed, ':')
			if colon <= 0 {
				return
			}
			prop := strings.ToLower(strings.TrimSpace(trimmed[:colon]))
			val := normalizeCSSWhitespace(trimmed[colon+1:])
			if prop == "" || val == "" {
				return
			}
			out = append(out, cssDecl{
				file:     file,
				selector: parentSel,
				prop:     prop,
				val:      val,
				line:     declLine,
			})
		}

		for i := 0; i < len(block); i++ {
			c := block[i]
			if inStr != 0 {
				buf.WriteByte(c)
				if c == '\n' {
					line++
				} else if c == '\\' && i+1 < len(block) {
					i++
					buf.WriteByte(block[i])
					if block[i] == '\n' {
						line++
					}
				} else if c == inStr {
					inStr = 0
				}
				continue
			}
			if c == '"' || c == '\'' {
				if !bufHasToken {
					bufStartLine = line
					bufHasToken = true
				}
				inStr = c
				buf.WriteByte(c)
				continue
			}
			switch c {
			case '\n':
				buf.WriteByte(c)
				line++
			case ';':
				emitDecl(buf.String(), bufStartLine)
				buf.Reset()
				bufHasToken = false
			case '{':
				header := normalizeCSSWhitespace(buf.String())
				buf.Reset()
				bufHasToken = false

				innerStart := i + 1
				innerLine := line
				depth := 1
				subStr := byte(0)
				j := innerStart
				for ; j < len(block) && depth > 0; j++ {
					ch := block[j]
					if subStr != 0 {
						if ch == '\n' {
							line++
						} else if ch == '\\' && j+1 < len(block) {
							j++
							if block[j] == '\n' {
								line++
							}
						} else if ch == subStr {
							subStr = 0
						}
						continue
					}
					switch ch {
					case '"', '\'':
						subStr = ch
					case '\n':
						line++
					case '{':
						depth++
					case '}':
						depth--
					}
				}
				innerEnd := j - 1
				if depth != 0 {
					innerEnd = len(block)
				}
				i = innerEnd

				if strings.HasPrefix(header, "@") {
					if !shouldSkipCSSAtRule(header) {
						walk(parentSel, block[innerStart:innerEnd], innerLine)
					}
				} else {
					nextSel := header
					if parentSel != "" && header != "" {
						nextSel = parentSel + " " + header
					}
					walk(nextSel, block[innerStart:innerEnd], innerLine)
				}
			default:
				if !bufHasToken && c != ' ' && c != '\t' && c != '\r' {
					bufStartLine = line
					bufHasToken = true
				}
				buf.WriteByte(c)
			}
		}
		emitDecl(buf.String(), bufStartLine)
	}

	walk("", clean, 1)
	return out
}

// selectorTargetsHidden reports whether a normalized CSS selector matches elements
// carrying the [hidden] attribute directly (ignoring :not([hidden]) and :has(...)).
func selectorTargetsHidden(sel string) bool {
	if !strings.Contains(sel, "[hidden]") {
		return false
	}
	stripped := stripFunctionalPseudo(sel, ":not(")
	stripped = stripFunctionalPseudo(stripped, ":has(")
	return strings.Contains(stripped, "[hidden]")
}

func stripFunctionalPseudo(sel, prefix string) string {
	var b strings.Builder
	b.Grow(len(sel))
	for i := 0; i < len(sel); {
		if strings.HasPrefix(sel[i:], prefix) {
			depth := 1
			j := i + len(prefix)
			for ; j < len(sel) && depth > 0; j++ {
				switch sel[j] {
				case '(':
					depth++
				case ')':
					depth--
				}
			}
			i = j
			continue
		}
		b.WriteByte(sel[i])
		i++
	}
	return b.String()
}

var (
	reZIntVal   = regexp.MustCompile(`^(-?\d+)(?:\s*!important)?$`)
	reZTokenRef = regexp.MustCompile(`var\(\s*(--z-[a-z0-9-]+)`)
	reDispNone  = regexp.MustCompile(`(?i)^none\s*!important$`)
)

func allGuardedCSSFiles() []string {
	files := make([]string, 0, len(AppCSSFiles)+2)
	files = append(files, AppCSSFiles...)
	files = append(files, "quota.css", "share-card.css")
	return files
}

func checkCSSZIndexTokens(sources map[string]string, fileOrder []string) []string {
	var errs []string

	// 1. Parse :root --z-* ladder in css/00-tokens-layout.css and verify strict ascending order.
	rootDecls := parseCSSDecls("css/00-tokens-layout.css", sources["css/00-tokens-layout.css"])
	defined := make(map[string]int)
	var definedOrder []string
	prevVal := 0
	prevName := ""
	for _, d := range rootDecls {
		if d.selector != ":root" || !strings.HasPrefix(d.prop, "--z-") {
			continue
		}
		val, err := strconv.Atoi(d.val)
		if err != nil || val < 10 {
			errs = append(errs, fmt.Sprintf("css/00-tokens-layout.css:%d: %s must be an integer >= 10, got %q", d.line, d.prop, d.val))
			continue
		}
		if _, dup := defined[d.prop]; dup {
			errs = append(errs, fmt.Sprintf("css/00-tokens-layout.css:%d: duplicate token %s", d.line, d.prop))
			continue
		}
		if val <= prevVal {
			errs = append(errs, fmt.Sprintf("css/00-tokens-layout.css:%d: --z-* ladder not strictly ascending (%s=%d before %s=%d)", d.line, prevName, prevVal, d.prop, val))
		}
		defined[d.prop] = val
		definedOrder = append(definedOrder, d.prop)
		prevVal = val
		prevName = d.prop
	}
	if len(defined) == 0 {
		errs = append(errs, "css/00-tokens-layout.css: :root must define --z-* overlay stacking tokens")
	}

	// Test-locked exception: worker_todo_click_test.go asserts `.wd-dock-wrap { ... z-index: 14; }`.
	type zAllowKey struct {
		file     string
		selector string
		val      int
	}
	allowedRawHighZ := map[zAllowKey]bool{
		{file: "css/02-drawers-files-lightbox.css", selector: ".wd-dock-wrap", val: 14}: false,
	}

	used := make(map[string]bool)
	for _, file := range fileOrder {
		for _, d := range parseCSSDecls(file, sources[file]) {
			for _, m := range reZTokenRef.FindAllStringSubmatch(d.val, -1) {
				tok := m[1]
				used[tok] = true
				if _, ok := defined[tok]; !ok {
					errs = append(errs, fmt.Sprintf("%s:%d: undefined token reference %s in %s { %s: %s }", d.file, d.line, tok, d.selector, d.prop, d.val))
				}
			}
			if d.prop != "z-index" {
				continue
			}
			m := reZIntVal.FindStringSubmatch(d.val)
			if m == nil {
				continue
			}
			n, err := strconv.Atoi(m[1])
			if err != nil || n < 10 {
				continue
			}
			key := zAllowKey{file: d.file, selector: d.selector, val: n}
			if _, ok := allowedRawHighZ[key]; ok {
				allowedRawHighZ[key] = true
				continue
			}
			errs = append(errs, fmt.Sprintf("%s:%d: un-tokenized overlay z-index %d in %q; use a --z-* token from css/00-tokens-layout.css", d.file, d.line, n, d.selector))
		}
	}

	for _, tok := range definedOrder {
		if !used[tok] {
			errs = append(errs, fmt.Sprintf("css/00-tokens-layout.css: unused --z-* token %s", tok))
		}
	}
	for key, seen := range allowedRawHighZ {
		if !seen {
			errs = append(errs, fmt.Sprintf("stale raw high z-index allowlist entry: %s %q (z-index: %d)", key.file, key.selector, key.val))
		}
	}
	sort.Strings(errs)
	return errs
}

func checkCSSRedundantHiddenImportant(sources map[string]string, fileOrder []string) []string {
	var errs []string

	type hiddenAllowKey struct {
		file     string
		selector string
	}
	allowedHiddenImportant := map[hiddenAllowKey]bool{
		// Single global [hidden] rule (exempts transition/content-visibility overlays).
		{file: "css/00-tokens-layout.css", selector: "[hidden]:not(.super-search, .ss-panel, .side-drawer)"}: false,
		// Test-locked by internal/calico/notes_okr_plan_test.go.
		{file: "css/05-notebook-sidecard.css", selector: ".np-sec[hidden], .np-ref[hidden]"}: false,
	}

	for _, file := range fileOrder {
		for _, d := range parseCSSDecls(file, sources[file]) {
			if d.prop != "display" || !reDispNone.MatchString(d.val) {
				continue
			}
			if !selectorTargetsHidden(d.selector) {
				continue
			}
			key := hiddenAllowKey{file: d.file, selector: d.selector}
			if _, ok := allowedHiddenImportant[key]; ok {
				allowedHiddenImportant[key] = true
				continue
			}
			errs = append(errs, fmt.Sprintf("%s:%d: redundant %q { display: none !important; }; global [hidden] rule in css/00-tokens-layout.css already covers it", d.file, d.line, d.selector))
		}
	}

	for key, seen := range allowedHiddenImportant {
		if !seen {
			errs = append(errs, fmt.Sprintf("missing expected [hidden] allowlist rule: %s %q", key.file, key.selector))
		}
	}
	sort.Strings(errs)
	return errs
}

func loadGuardedCSSSources(t *testing.T) (map[string]string, []string) {
	t.Helper()
	files := allGuardedCSSFiles()
	sources := make(map[string]string, len(files))
	for _, rel := range files {
		raw, err := fs.ReadFile(rawFS, rel)
		if err != nil {
			t.Fatalf("read embedded web/%s: %v", rel, err)
		}
		sources[rel] = string(raw)
	}
	return sources, files
}

func TestCSSZIndexTokenLadder(t *testing.T) {
	t.Parallel()
	sources, files := loadGuardedCSSSources(t)
	if errs := checkCSSZIndexTokens(sources, files); len(errs) > 0 {
		t.Fatalf("CSS --z-* token guard violations (%d):\n  %s", len(errs), strings.Join(errs, "\n  "))
	}
}

func TestCSSNoRedundantHiddenImportant(t *testing.T) {
	t.Parallel()
	sources, files := loadGuardedCSSSources(t)
	if errs := checkCSSRedundantHiddenImportant(sources, files); len(errs) > 0 {
		t.Fatalf("CSS redundant [hidden] !important violations (%d):\n  %s", len(errs), strings.Join(errs, "\n  "))
	}
}

// A fold in a chat: closed, nothing of it takes room; open, the wheel goes on past its end.
func TestCSSFolds(t *testing.T) {
	t.Parallel()
	got := map[string]string{}
	sources, files := loadGuardedCSSSources(t)
	for _, file := range files {
		for _, d := range parseCSSDecls(file, sources[file]) {
			got[normalizeCSSWhitespace(d.selector)+" "+d.prop] = d.val
		}
	}
	for decl, want := range map[string]string{
		"details.md-fold:not([open]) > :not(summary) display":                                                 "none",
		"details.md-fold:not([open])::details-content display":                                                "none",
		".compact-sep-body overscroll-behavior":                                                               "auto",
		".cot-box overscroll-behavior":                                                                        "auto",
		".msg.user.is-task-fold.is-startup-open > .wd-task-fold-shell .wd-task-fold-body overscroll-behavior": "auto",
	} {
		if got[decl] != want {
			t.Errorf("%s = %q, want %q", decl, got[decl], want)
		}
	}
}

// Messages and their headings all follow the text size setting: only these rules size them, none in fixed pixels.
// Where messages are another size (a phone, a split, a side page, a file read full screen), --msg-size is what changes.
func TestCSSMessageSizes(t *testing.T) {
	t.Parallel()
	parens := regexp.MustCompile(`\([^()]*\)`)
	message := regexp.MustCompile(`\.msg(\.(assistant|user|is-interim))*( h[234]| :is)?(,|$)`) // any of a list, :is(h2, h3) as :is
	got := map[string]string{}
	sources, files := loadGuardedCSSSources(t)
	for _, file := range files {
		for _, d := range parseCSSDecls(file, sources[file]) {
			sel := d.selector
			for parens.MatchString(sel) {
				sel = parens.ReplaceAllString(sel, "")
			}
			if d.prop == "--msg-size" || d.prop == "font-size" && message.MatchString(sel) {
				got[d.file+" "+d.selector+" "+d.prop] = d.val
			}
		}
	}
	checkCSSDecls(t, got, map[string]string{
		"css/01-conversation-composer.css .msg --msg-size":                                                   "var(--msg-fs, 15px)",
		"css/01-conversation-composer.css .msg font-size":                                                    "var(--msg-size)",
		"css/02-drawers-files-lightbox.css .rv-md --msg-size":                                                "var(--msg-fs, 15.5px)",
		"css/03-responsive-views-pickers.css .msg --msg-size":                                                "var(--msg-fs-m, 15.5px)",
		"css/11-side-chat.css html[data-side-page] .msg --msg-size":                                          "var(--msg-fs, 15px)",
		"css/12g-split.css .app.has-split:not(.sp-compact) :is(#thread, #x-thread) .msg --msg-size":          "var(--msg-fs, 15px)",
		"css/08-worker-timeline-cot.css .turn > .msg.assistant.is-interim font-size":                         "calc(var(--msg-size) - 1px)",
		"css/01-conversation-composer.css .msg.assistant h2, .msg.assistant h3, .msg.assistant h4 font-size": "calc(1em + 2px)",
		"css/01-conversation-composer.css .msg.assistant h4 font-size":                                       "calc(1em + 1px)",
	})
}

// checkCSSDecls: got holds the declarations wanted and no others.
func checkCSSDecls(t *testing.T, got, want map[string]string) {
	t.Helper()
	for decl := range want {
		if _, ok := got[decl]; !ok {
			t.Errorf("%s: gone, want %q", decl, want[decl])
		}
	}
	for decl, val := range got {
		if val != want[decl] {
			t.Errorf("%s: %q, want %q", decl, val, want[decl])
		}
	}
}

// On a phone the buttons under interim prose wait for a touch on it; those under my messages and the replies stay. The
// chat's last ones sit clear of the composer, which would cover them; what shows below the chat has room for them already.
func TestCSSPhoneMessageActions(t *testing.T) {
	t.Parallel()
	got := map[string]string{}
	sources, _ := loadGuardedCSSSources(t)
	for _, d := range parseCSSDecls("css/13-phone.css", sources["css/13-phone.css"]) {
		if strings.Contains(d.selector, ".msg-acts") && !strings.Contains(d.selector, "#v-calico") && !strings.Contains(d.selector, ".split-quote") {
			got[d.selector+" "+d.prop] = d.val
		}
	}
	checkCSSDecls(t, got, map[string]string{
		":is(#detail.chat-mode, #v-ext) .turn > :not(.is-interim) + .msg-acts opacity":                                                                        "1",
		":is(#detail.chat-mode, #v-ext) .turn > :not(.is-interim) + .msg-acts pointer-events":                                                                 "auto",
		":is(#thread, #x-thread):not(:has(~ :is(.working-row, .pane-echo, .run-line):not([hidden]))) > .turn:last-child > .msg-acts:last-child margin-bottom": "-11px",
		".turn > .msg-acts button width": "32px",
	})
}

// No frosted glass: what shows over something else has a background that reads by itself.
func TestCSSNoBackdropBlur(t *testing.T) {
	t.Parallel()
	value := regexp.MustCompile(`(?i)backdrop-filter\s*:\s*([^;}]*)`)
	var files []string
	for _, pattern := range []string{"*.css", "css/*.css"} {
		found, err := fs.Glob(rawFS, pattern)
		if err != nil || len(found) == 0 {
			t.Fatalf("no web/%s (%v)", pattern, err)
		}
		files = append(files, found...)
	}
	for _, file := range files {
		raw, err := fs.ReadFile(rawFS, file)
		if err != nil {
			t.Fatal(err)
		}
		src := stripCSSComments(string(raw))
		for _, m := range value.FindAllStringSubmatchIndex(src, -1) {
			if val := strings.TrimSpace(src[m[2]:m[3]]); val != "none" {
				t.Errorf("%s:%d: backdrop-filter: %s", file, 1+strings.Count(src[:m[0]], "\n"), val)
			}
		}
	}
}

// The keyboard focus ring is one color. css/09-calico.css gives it to the outline of what has the focus; a ring drawn as a
// box-shadow, or on another element, has to ask for it, and only what is listed here is something else.
func TestCSSFocusRing(t *testing.T) {
	t.Parallel()
	forced := regexp.MustCompile(`@media[^{}]*forced-colors: active[^{}]*\{([^{}]*\{[^{}]*\})*[^{}]*\}`) // the system's colors there
	parens := regexp.MustCompile(`:[a-z-]+\([^()]*\)`)
	elsewhere := regexp.MustCompile(`:focus-visible[^\s,]*(::|[ >+~])`) // a pseudo-element or another element after it
	rules, err := fs.ReadFile(rawFS, "css/09-calico.css")
	if err != nil {
		t.Fatal(err)
	}
	src := normalizeCSSWhitespace(stripCSSComments(string(rules)))
	for _, want := range []string{
		":root { --focus-ring: var(--float-act); }",
		":where(:focus-visible:not(html, body, iframe, embed, object)) { outline: 2px solid var(--focus-ring); }",
		"@media (forced-colors: none) { :focus-visible { outline-color: var(--focus-ring) !important; } }",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("css/09-calico.css: gone: %s", want)
		}
	}

	got := map[string]string{}
	for _, pattern := range []string{"*.css", "css/*.css"} {
		files, err := fs.Glob(rawFS, pattern)
		if err != nil || len(files) == 0 {
			t.Fatalf("no web/%s (%v)", pattern, err)
		}
		for _, file := range files {
			raw, err := fs.ReadFile(rawFS, file)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range parseCSSDecls(file, forced.ReplaceAllString(stripCSSComments(string(raw)), "")) {
				sel := stripFunctionalPseudo(d.selector, ":not(")
				for parens.MatchString(sel) { // :is(), :has() and such, from the inside out
					sel = parens.ReplaceAllStringFunc(sel, func(part string) string {
						if !strings.Contains(part, ":focus-visible") {
							return ""
						}
						if strings.HasPrefix(part, ":has(") || elsewhere.MatchString(part) {
							return ":focus-visible::"
						}
						return ":focus-visible"
					})
				}
				ring := d.prop == "box-shadow" && strings.Contains(sel, ":focus-visible") ||
					(d.prop == "outline" || d.prop == "outline-color") && elsewhere.MatchString(sel)
				if ring && d.val != "none" && d.val != "0" && !strings.Contains(d.val, "var(--focus-ring)") {
					got[d.file+" "+d.selector+" "+d.prop] = d.val
				}
			}
		}
	}
	checkCSSDecls(t, got, map[string]string{
		// The lightbox is dark in both themes.
		"css/02-drawers-files-lightbox.css .lb-btn:focus-visible, .lb-nav:focus-visible box-shadow": "0 0 0 2px rgba(255, 255, 255, .55)",
		// Not rings: a state's own look, the same when pointed at.
		`css/01-conversation-composer.css .msg-acts button.grounding-btn.is-confirming:is(:hover, :focus-visible), .grounding-meta > button.grounding-btn.is-confirming:is(:hover, :focus-visible) box-shadow`: "inset 0 0 0 1px color-mix(in oklab, var(--calico-attn, var(--attn)) 52%, var(--calico-line-2, var(--line-2)))",
		`css/02-drawers-files-lightbox.css :is(.msg, .mem-body, .fv-md, .rv-md, .cm-cite) a.worker-link[data-worker-status="waiting"]:is(:hover, :focus-visible) > code.code-link::before box-shadow`:          "inset 0 0 0 1.35px var(--fg)",
	})
}

// Still while a run is on: its mark in the header, which has the timeline's classes, its step's at the start of the row and
// on the timeline, and the plan's paw. The row's needs a content of its own: with reduced motion the rule it covers is gone.
func TestCSSRunMotion(t *testing.T) {
	t.Parallel()
	got := map[string]string{}
	sources, _ := loadGuardedCSSSources(t)
	for _, d := range parseCSSDecls("css/09-calico.css", sources["css/09-calico.css"]) {
		if (d.prop == "animation" || d.prop == "content") && (strings.Contains(d.selector, ".tl-spin") || strings.Contains(d.selector, ".tl-node-live")) {
			got[d.selector+" "+d.prop] = d.val
		}
	}
	checkCSSDecls(t, got, map[string]string{
		".tl-cap-ico > .tl-spin::after animation": "none",
		".tl-cap-ico > .tl-spin::after content":   `""`,
		".tl-node-live::after animation":          "none",
	})
	for _, pattern := range []string{"css/*.css", "js/*.js"} {
		files, err := fs.Glob(rawFS, pattern)
		if err != nil || len(files) == 0 {
			t.Fatalf("no web/%s (%v)", pattern, err)
		}
		for _, file := range files {
			raw, err := fs.ReadFile(rawFS, file)
			if err != nil {
				t.Fatal(err)
			}
			for _, gone := range []string{"session-spin", "plan-press"} {
				if strings.Contains(string(raw), gone) {
					t.Errorf("%s: %s is back", file, gone)
				}
			}
		}
	}
}

func TestCSSStaticGuardsCatchRegressions(t *testing.T) {
	t.Parallel()

	baseSources := map[string]string{
		"css/00-tokens-layout.css": `
:root {
  --z-jump: 10;
  --z-modal: 60;
}
[hidden]:not(.super-search, .ss-panel, .side-drawer) { display: none !important; }
.jump { z-index: var(--z-jump); }
.local { z-index: 4; }
.freeze { z-index: auto; }
/* z-index: 999; .commented[hidden] { display: none !important; } */
`,
		"css/02-drawers-files-lightbox.css": `
.wd-dock-wrap { z-index: 14; }
.sd-back.is-file-nav:not([hidden]) { display: inline-flex !important; }
.side-drawer[hidden] { display: none; }
`,
		"css/05-notebook-sidecard.css": `
.np-sec[hidden], .np-ref[hidden] { display: none !important; }
.modal { z-index: var(--z-modal); }
`,
	}
	order := []string{
		"css/00-tokens-layout.css",
		"css/02-drawers-files-lightbox.css",
		"css/05-notebook-sidecard.css",
	}

	if errs := checkCSSZIndexTokens(baseSources, order); len(errs) > 0 {
		t.Fatalf("clean synthetic fixture failed z-index guard: %v", errs)
	}
	if errs := checkCSSRedundantHiddenImportant(baseSources, order); len(errs) > 0 {
		t.Fatalf("clean synthetic fixture failed [hidden] guard: %v", errs)
	}

	// Regression 1: raw high z-index inside nested @media + undefined --z-* ref.
	badZ := make(map[string]string, len(baseSources))
	for k, v := range baseSources {
		badZ[k] = v
	}
	badZ["css/05-notebook-sidecard.css"] += `
@media (max-width: 760px) {
  .rogue-sheet { z-index: 55; }
  .bad-ref { z-index: var(--z-missing); }
}
`
	zErrs := strings.Join(checkCSSZIndexTokens(badZ, order), "\n")
	if !strings.Contains(zErrs, "un-tokenized overlay z-index 55") || !strings.Contains(zErrs, "undefined token reference --z-missing") {
		t.Fatalf("expected z-index guard to catch raw 55 and --z-missing, got:\n%s", zErrs)
	}

	// Regression 2: redundant .foo[hidden] { display: none !important; } inside @media.
	badHidden := make(map[string]string, len(baseSources))
	for k, v := range baseSources {
		badHidden[k] = v
	}
	badHidden["css/05-notebook-sidecard.css"] += `
@media (max-width: 760px) {
  .rogue-chip[hidden] {
    display: none !important;
  }
}
`
	hErrs := strings.Join(checkCSSRedundantHiddenImportant(badHidden, order), "\n")
	if !strings.Contains(hErrs, `redundant ".rogue-chip[hidden]"`) {
		t.Fatalf("expected [hidden] guard to catch .rogue-chip[hidden], got:\n%s", hErrs)
	}
}

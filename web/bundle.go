package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"sort"
	"sync"
	"time"
)

// AppJSHeader and AppJSFooter wrap the modular web/js/*.js files inside the
// single strict-mode IIFE closure so all hoisted functions and shared lexical
// state keep their exact evaluation order without global pollution or TDZ bugs.
const (
	AppJSHeader         = "/* Calico — web console + super-agent for herdr. No build step, no framework. */\n(() => {\n  \"use strict\";\n"
	AppJSFooter         = "})();\n"
	AppPanelsJSHeader   = "/* Calico — lazy automation/memory/settings panels. No build step, no framework. */\nwindow.__calicoRegisterPanels = function(__H) {\n  \"use strict\";\n"
	AppPanelsJSFooter   = "  return __panelsExport;\n};\n"
	AppWorkerJSHeader   = "/* Calico — lazy worker live task drawer. No build step, no framework. */\nwindow.__calicoRegisterWorker = function(__H) {\n  \"use strict\";\n"
	AppWorkerJSFooter   = "  return __workerExport;\n};\n"
	AppViewerJSHeader   = "/* Calico — lazy file viewer & image lightbox. No build step, no framework. */\nwindow.__calicoRegisterViewer = function(__H) {\n  \"use strict\";\n"
	AppViewerJSFooter   = "  return __viewerExport;\n};\n"
	AppProjectsJSHeader = "/* Calico — lazy project home. No build step, no framework. */\nwindow.__calicoRegisterProjects = function(__H) {\n  \"use strict\";\n"
	AppProjectsJSFooter = "  return __projectsExport;\n};\n"
	AppTodayJSHeader    = "/* Calico — lazy Today page. No build step, no framework. */\nwindow.__calicoRegisterToday = function(__H) {\n  \"use strict\";\n"
	AppTodayJSFooter    = "  return __todayExport;\n};\n"
)

// AppJSFiles is the deterministic load order for the modular browser runtime
// assembled into /app.js. Every file is standalone-valid JS (passes `node --check`).
var AppJSFiles = []string{
	"js/00-core-api-pickers.js",
	"js/00a-session-store.js",
	"js/00b-session-commands.js",
	"js/00c-ask-user.js",
	"js/01-auth-state-notify.js",
	"js/01b-notify-triage.js",
	"js/02-sidebar-routing.js",
	"js/02a-sidebar-purr.js",
	"js/03-calico-header.js",
	"js/04-calico-chat.js",
	"js/04b-calico-chat-receipts.js",
	"js/04c-calico-chat-threads.js",
	"js/04d-calico-chat-paging.js",
	"js/05a-calico-search-timeline.js",
	"js/05a-calico-search.js",
	"js/05b-calico-chat-render.js",
	"js/05c-calico-chat-motion.js",
	"js/05d-message-actions.js",
	"js/05e-send-button.js",
	"js/06-calico-onboarding.js",
	"js/06-super-render.js",
	"js/06-super-scroll.js",
	"js/06-calico-asks-compose.js",
	"js/06a-pending-queue.js",
	"js/06b-turn-nav.js",
	"js/07a-automation.js",
	"js/07c-local-plugins.js",
	"js/07d-project-cats.js",
	"js/07d-projects.js",
	"js/07e-project-sessions.js",
	"js/11-chat-feed.js",
	"js/11a-ext-history.js",
	"js/07h-project-shared.js",
	"js/07f-project-sidebar.js",
	"js/07g-project-launch.js",
	"js/07h-project-stub.js",
	"js/07l-project-review-dialog.js",
	"js/07m-project-review-send.js",
	"js/11b-prefs-ui.js",
	"js/11c-devices-updates.js",
	"js/11d-global-pending.js",
	"js/12-agent-view.js",
	"js/12b-agent-chat-stream.js",
	"js/12k-chat-pages.js",
	"js/12c-agent-thread-render.js",
	"js/12i-agent-graph.js",
	"js/12d-session-card.js",
	"js/12e-side-chat.js",
	"js/12f-turn-dock.js",
	"js/12g-split.js",
	"js/12h-session-head.js",
	"js/12j-send-queue.js",
	"js/12a-stream-pacer.js",
	"js/13-worker-timeline.js",
	"js/14-files-lightbox.js",
	"js/15-drawer-shell-sidebar-dock.js",
	"js/16-notebook.js",
	"js/16a-notebook-pins.js",
	"js/16b-notebook-links.js",
	"js/17a-notebook-threads.js",
	"js/17-topic-view.js",
	"js/17b-today-stub.js",
	"js/18a-worker-drawer-stub.js",
	"js/19-markdown-visuals.js",
	"js/19a-markdown-stream.js",
	"js/19b-reply-notes.js",
	"js/20-input-menus-boot.js",
}

// Project details load only on #/projects/<id>. The project tree and inbox stay in app.js.
var AppProjectsJSFiles = []string{
	"js/07p-projects-bridge.js",
	"js/07h-project-activity.js",
	"js/07j-project-links.js",
	"js/07k-project-outputs.js",
	"js/07p-projects-export.js",
}

// AppPanelsJSFiles is the deterministic load order for the on-demand lazy
// panels bundle assembled into /app-panels.js (automation tabs, memory editor,
// integrations, settings & devices). Excluded from first-screen /app.js.
var AppPanelsJSFiles = []string{
	"js/07p-panels-bridge.js",
	"js/07b-integrations.js",
	"js/07d-local-plugins-panel.js",
	"js/09-memory.js",
	"js/10-inbox-timers-settings.js",
	"js/11p-prefs-panel.js",
	"js/11p-devices-panel.js",
	"js/10p-panels-export.js",
}

// AppWorkerJSFiles is the deterministic load order for the on-demand lazy
// worker-drawer bundle assembled into /app-worker.js. Excluded from /app.js.
var AppWorkerJSFiles = []string{
	"js/18p-worker-bridge.js",
	"js/18-worker-drawer.js",
	"js/18p-worker-export.js",
}

// AppViewerJSFiles is the deterministic load order for the on-demand lazy
// file-viewer and fullscreen image lightbox bundle assembled into /app-viewer.js.
// Excluded from first-screen /app.js.
var AppViewerJSFiles = []string{
	"js/14p-viewer-bridge.js",
	"js/14p-file-lightbox.js",
	"js/19p-rich-visuals.js",
	"js/07l-project-review-frame.js",
	"js/07l-project-review-view.js",
	"js/07l-project-review.js",
	"js/07n-html-notes.js",
	"js/14p-viewer-export.js",
}

// AppTodayJSFiles is the load order for the lazy Today page assembled into
// /app-today.js. Excluded from /app.js.
var AppTodayJSFiles = []string{
	"js/17p-today-bridge.js",
	"js/17b-today-view.js",
	"js/17p-today-export.js",
}

// AppCSSFiles is the deterministic cascade order for the modular stylesheets
// assembled into /app.css.
var AppCSSFiles = []string{
	"css/00-tokens-layout.css",
	"css/01-conversation-composer.css",
	"css/02-drawers-files-lightbox.css",
	"css/03-responsive-views-pickers.css",
	"css/04-integrations.css",
	"css/05-notebook-sidecard.css",
	"css/06-rich-rendering-motion.css",
	"css/07-header-onboarding-sidebar.css",
	"css/08-worker-timeline-cot.css",
	"css/09-calico.css",
	"css/10-projects.css",
	"css/10-project-cats.css",
	"css/07l-project-review.css",
	"css/07n-html-notes.css",
	"css/11-side-chat.css",
	"css/11d-global-pending.css",
	"css/12-topic-view.css",
	"css/12g-split.css",
	"css/12h-session-head.css",
	"css/12i-agent-graph.css",
	"css/12j-send-queue.css",
	"css/13-phone.css",
}

// assembleJS concatenates files from fsys between header and footer, each as each makes it (nil: verbatim).
func assembleJS(fsys fs.FS, header string, files []string, footer string, each func([]byte) []byte) ([]byte, error) {
	if each == nil {
		each = func(src []byte) []byte { return src }
	}
	var buf bytes.Buffer
	buf.Write(each([]byte(header)))
	for _, name := range files {
		part, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		buf.Write(each(part))
	}
	buf.WriteString(footer)
	return buf.Bytes(), nil
}

// The bundles as written, comments and markers kept, for source-level checks.
func AssembleAppJS(fsys fs.FS) ([]byte, error) {
	return assembleJS(fsys, AppJSHeader, AppJSFiles, AppJSFooter, nil)
}

func AssembleAppPanelsJS(fsys fs.FS) ([]byte, error) {
	return assembleJS(fsys, AppPanelsJSHeader, AppPanelsJSFiles, AppPanelsJSFooter, nil)
}

func AssembleAppWorkerJS(fsys fs.FS) ([]byte, error) {
	return assembleJS(fsys, AppWorkerJSHeader, AppWorkerJSFiles, AppWorkerJSFooter, nil)
}

func AssembleAppViewerJS(fsys fs.FS) ([]byte, error) {
	return assembleJS(fsys, AppViewerJSHeader, AppViewerJSFiles, AppViewerJSFooter, nil)
}

func AssembleAppProjectsJS(fsys fs.FS) ([]byte, error) {
	return assembleJS(fsys, AppProjectsJSHeader, AppProjectsJSFiles, AppProjectsJSFooter, nil)
}

func AssembleAppTodayJS(fsys fs.FS) ([]byte, error) {
	return assembleJS(fsys, AppTodayJSHeader, AppTodayJSFiles, AppTodayJSFooter, nil)
}

// assembleServedJS is a bundle as served: without its comments and redundant whitespace, and without the Chinese
// that i18n.js, there before any of them, has as well.
func assembleServedJS(fsys fs.FS, header string, files []string, footer string) ([]byte, error) {
	dict, err := fs.ReadFile(fsys, "i18n.js")
	if err != nil {
		return nil, err
	}
	zh := zhKeys(dict)
	return assembleJS(fsys, header, files, footer, func(src []byte) []byte { return dropTxFallbacks(stripJSCommentLines(src), zh) })
}

var (
	zhEntry = regexp.MustCompile(`(?m)^\s+"([^"\\]+)":\s*"`)
	// tx("key", "中文") or tx("key", "中文", vars), stripped.
	txFallback = regexp.MustCompile(`(^|[^\w$.])tx\("([^"\\]+)","(?:[^"\\\n]|\\.)*"([,)])`)
	htmlTag    = regexp.MustCompile(`<[a-z](?:[^>"]|"[^"]*")*>`)
	i18nAttr   = regexp.MustCompile(` data-i18n-(title|aria|placeholder)="([^"]*)"`)
	i18nLabel  = regexp.MustCompile(`(<(?:span|button|div|p|label|h[1-6])\b[^<>]* data-i18n="([^"]+)"[^<>]*>)[^<>]+</`)
)

// zhKeys are the keys of i18n.js's Chinese dictionary, which English falls back on too.
func zhKeys(i18n []byte) map[string]bool {
	dict, _, _ := bytes.Cut(i18n, []byte(i18nEnOpen))
	keys := map[string]bool{}
	for _, m := range zhEntry.FindAllSubmatch(dict, -1) {
		keys[string(m[1])] = true
	}
	return keys
}

// dropTxFallbacks takes out of tx calls the text for a key the dictionary has: it is never used.
func dropTxFallbacks(src []byte, zh map[string]bool) []byte {
	// The pattern starts with a boundary. Skip directly to each literal prefix
	// before asking the regexp to check the boundary and the rest of the call.
	var out []byte
	last := 0
	for pos := 0; pos < len(src); {
		n := bytes.Index(src[pos:], []byte(`tx("`))
		if n < 0 {
			break
		}
		start := max(0, pos+n-1)
		m := txFallback.FindSubmatchIndex(src[start:])
		if m == nil {
			break
		}
		pos = start + m[1] + 1 // a following call still needs a boundary byte
		if !zh[string(src[start+m[4]:start+m[5]])] {
			continue
		}
		out = append(out, src[last:start+m[5]+1]...) // through the quoted key
		last = start + m[6]
		if src[last] == ',' {
			out = append(out, `,""`...)
		}
	}
	if out == nil {
		return src
	}
	return append(out, src[last:]...)
}

// dropI18nAttrs leaves plain text labels, titles and placeholders to i18n.js,
// which sets them before the page shows. Keep nested markup and unknown keys.
func dropI18nAttrs(html []byte, zh map[string]bool) []byte {
	html = i18nLabel.ReplaceAllFunc(html, func(label []byte) []byte {
		m := i18nLabel.FindSubmatch(label)
		if zh[string(m[2])] {
			return append(slices.Clip(m[1]), '<', '/')
		}
		return label
	})
	return htmlTag.ReplaceAllFunc(html, func(tag []byte) []byte {
		for _, m := range i18nAttr.FindAllSubmatch(tag, -1) {
			if !zh[string(m[2])] {
				continue
			}
			name := string(m[1])
			if name == "aria" {
				name = "aria-label"
			}
			if i := bytes.Index(tag, []byte(" "+name+`="`)); i >= 0 {
				value := i + len(name) + 3
				if end := bytes.IndexByte(tag[value:], '"'); end >= 0 {
					tag = slices.Concat(tag[:i], tag[value+end+1:])
				}
			}
		}
		return tag
	})
}

// stripJSCommentLines removes JS line comments (standalone and trailing), safe
// block comments (preserving ASI newlines for multiline block comments and token
// separation for inline block comments), leading indentation, trailing spaces,
// blank lines, and unambiguous horizontal spaces adjacent to `, ; ( [ { ) ] }`.
// It tracks single/double-quoted strings (including backslash continuations),
// template literals with nested `${...}` expressions, and regex literals
// `/.../flags` (including character classes and regex-vs-division context) so
// literal content and URLs like http:// or https:// are never altered.
func stripJSCommentLines(src []byte) []byte {
	n := len(src)
	out := make([]byte, 0, n)

	// tmplStack tracks nested `${ ... }` brace depths inside template literals.
	// When len(tmplStack) > 0 and top == 0, we are inside template body text.
	// When top > 0, we are inside a `${ ... }` JS expression with `top` open `{`.
	var tmplStack []int
	// parenStack tracks whether each open `(` belongs to an if/while/for/with (1)
	// or switch/catch (2) header so `/` after `)` is recognized as regex (kind 1)
	// and `{` after `)` is recognized as a control-flow block (kind 1 or 2).
	var parenStack []byte
	var braceStack []bool
	inBlock := false
	blockHasNewline := false
	var inStr byte // '\'' or '"' for strings (including backslash-continued lines)
	exprAllowed := true
	afterDot := false
	var lastKwParen byte
	afterCtrlBlockHead := false
	justClosedCtrlBlock := false
	lastSemiSafeDrop := false
	canStartSemiDrop := false
	stmtStart := true
	inFuncDecl := false
	lineStart := true
	var identBuf [16]byte

	inTemplateBody := func() bool {
		return len(tmplStack) > 0 && tmplStack[len(tmplStack)-1] == 0
	}
	isIdentStart := func(c byte) bool {
		return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '$' || c >= 0x80
	}
	isIdentPart := func(c byte) bool {
		return isIdentStart(c) || (c >= '0' && c <= '9')
	}
	isRegexKeyword := func(word []byte) bool {
		switch string(word) {
		case "return", "typeof", "void", "delete", "in", "instanceof", "new",
			"throw", "case", "of", "yield", "await", "else", "do",
			"export", "default", "extends":
			return true
		}
		return false
	}
	condParenKind := func(word []byte) byte {
		switch string(word) {
		case "if", "while", "for", "with":
			return 1
		case "switch", "catch":
			return 2
		}
		return 0
	}
	isDirectCtrlBlockKw := func(word []byte) bool {
		switch string(word) {
		case "else", "try", "finally", "do", "catch":
			return true
		}
		return false
	}
	isJSPunct := func(c byte) bool {
		switch c {
		case ',', ';', '(', ')', '[', ']', '{', '}', ':', '?', '=', '+', '-', '*', '/', '%', '&', '|', '^', '~', '!', '<', '>':
			return true
		}
		return false
	}
	canDropJSSpace := func(prev, next byte) bool {
		if (prev == '"' || prev == '\'') && isIdentStart(next) {
			return true
		}
		if isIdentPart(prev) && (next == '"' || next == '\'') {
			return true
		}
		if !isJSPunct(prev) && !isJSPunct(next) {
			return false
		}
		if isIdentPart(prev) && isIdentPart(next) {
			return false
		}
		switch prev {
		case '+':
			if next == '+' || next == '=' {
				return false
			}
		case '-':
			if next == '-' || next == '=' || next == '>' {
				return false
			}
		case '/':
			if next == '/' || next == '*' || next == '=' {
				return false
			}
		case '*':
			if next == '*' || next == '=' || next == '/' {
				return false
			}
		case '=':
			if next == '=' || next == '>' {
				return false
			}
		case '!':
			if next == '=' {
				return false
			}
		case '<':
			if next == '<' || next == '=' || next == '!' {
				return false
			}
		case '>':
			if next == '>' || next == '=' {
				return false
			}
		case '&':
			if next == '&' || next == '=' {
				return false
			}
		case '|':
			if next == '|' || next == '=' {
				return false
			}
		case '?':
			if next == '?' || next == '.' {
				return false
			}
		case '%', '^':
			if next == '=' {
				return false
			}
		case '#', '@':
			return false
		}
		if next == '#' || next == '@' {
			return false
		}
		if isIdentPart(prev) && next == '/' && exprAllowed {
			return false
		}
		return true
	}
	trimTrailingHSpace := func() {
		for len(out) > 0 && (out[len(out)-1] == ' ' || out[len(out)-1] == '\t' || out[len(out)-1] == '\r') {
			out = out[:len(out)-1]
		}
	}
	emitSafeNewline := func() {
		if lineStart {
			return
		}
		trimTrailingHSpace()
		if len(out) > 0 {
			last := out[len(out)-1]
			prev2 := byte(0)
			if len(out) >= 2 {
				prev2 = out[len(out)-2]
			}
			canElide := justClosedCtrlBlock || last == '\n' || last == ';' || last == '{' || last == ',' || last == '(' || last == '[' || last == ':' || last == '=' || last == '?' ||
				(last == '&' && prev2 == '&') || (last == '|' && prev2 == '|') || (last == '>' && prev2 == '=')
			if !canElide {
				out = append(out, '\n')
			}
		}
		justClosedCtrlBlock = false
		lineStart = true
	}

	i := 0
	for i < n {
		c := src[i]
		if inBlock {
			if c == '\n' || c == '\r' {
				blockHasNewline = true
			}
			if c == '*' && i+1 < n && src[i+1] == '/' {
				inBlock = false
				i += 2
				if blockHasNewline {
					// Per ECMAScript spec, a multiline block comment acts as a
					// LineTerminator for ASI; preserve a single newline.
					if !lineStart {
						trimTrailingHSpace()
						if len(out) > 0 && out[len(out)-1] != '\n' {
							out = append(out, '\n')
						}
						lineStart = true
					}
				} else if !lineStart && len(out) > 0 {
					last := out[len(out)-1]
					if last != ' ' && last != '\t' && last != '\n' {
						out = append(out, ' ')
					}
				}
				continue
			}
			i++
			continue
		}
		if inStr != 0 {
			out = append(out, c)
			if c == '\\' && i+1 < n {
				// Handle CRLF line continuation (\r\n) as one escaped newline.
				if src[i+1] == '\r' && i+2 < n && src[i+2] == '\n' {
					out = append(out, '\r', '\n')
					i += 3
				} else {
					out = append(out, src[i+1])
					i += 2
				}
				continue
			}
			if c == inStr || c == '\n' {
				inStr = 0
				exprAllowed = false
				afterDot = false
				lastKwParen = 0
				afterCtrlBlockHead = false
				justClosedCtrlBlock = false
				canStartSemiDrop = true
				lastSemiSafeDrop = false
				stmtStart = false
				inFuncDecl = false
			}
			i++
			continue
		}
		if inTemplateBody() {
			if c == '\\' && i+1 < n {
				out = append(out, c, src[i+1])
				i += 2
				continue
			}
			if c == '`' {
				out = append(out, c)
				tmplStack = tmplStack[:len(tmplStack)-1]
				exprAllowed = false
				afterDot = false
				lastKwParen = 0
				afterCtrlBlockHead = false
				justClosedCtrlBlock = false
				canStartSemiDrop = true
				lastSemiSafeDrop = false
				stmtStart = false
				inFuncDecl = false
				lineStart = false
				i++
				continue
			}
			if c == '$' && i+1 < n && src[i+1] == '{' {
				out = append(out, '$', '{')
				tmplStack[len(tmplStack)-1] = 1
				exprAllowed = true
				afterDot = false
				lastKwParen = 0
				afterCtrlBlockHead = false
				justClosedCtrlBlock = false
				canStartSemiDrop = false
				lastSemiSafeDrop = false
				stmtStart = false
				inFuncDecl = false
				lineStart = false
				i += 2
				continue
			}
			out = append(out, c)
			i++
			continue
		}

		// Normal JS code state.
		if c == '\r' {
			i++
			continue
		}
		if c == '\n' {
			emitSafeNewline()
			i++
			continue
		}
		if c == ' ' || c == '\t' {
			if lineStart {
				i++
				continue
			}
			if len(out) > 0 && (out[len(out)-1] == ' ' || out[len(out)-1] == '\t') {
				i++
				continue
			}
			if len(out) > 0 {
				p := i + 1
				for p < n && (src[p] == ' ' || src[p] == '\t') {
					p++
				}
				if p < n && src[p] != '\n' && src[p] != '\r' {
					prev := out[len(out)-1]
					next := src[p]
					isBlockStart := next == '/' && p+1 < n && src[p+1] == '*'
					if !isBlockStart && canDropJSSpace(prev, next) {
						i = p
						continue
					}
				}
			}
			out = append(out, ' ')
			i++
			continue
		}
		if c == '/' && i+1 < n {
			nxt := src[i+1]
			if nxt == '/' {
				for i < n && src[i] != '\n' {
					i++
				}
				if i < n && src[i] == '\n' {
					emitSafeNewline()
					i++
				}
				continue
			}
			if nxt == '*' {
				inBlock = true
				blockHasNewline = false
				i += 2
				continue
			}
			if exprAllowed {
				// Scan single-line regex literal /.../[flags].
				lineStart = false
				out = append(out, '/')
				i++
				inClass := false
				for i < n && src[i] != '\n' {
					rc := src[i]
					out = append(out, rc)
					if rc == '\\' && i+1 < n && src[i+1] != '\n' {
						out = append(out, src[i+1])
						i += 2
						continue
					}
					if rc == '[' {
						inClass = true
					} else if rc == ']' {
						inClass = false
					} else if rc == '/' && !inClass {
						i++
						break
					}
					i++
				}
				for i < n && isIdentPart(src[i]) {
					out = append(out, src[i])
					i++
				}
				exprAllowed = false
				afterDot = false
				lastKwParen = 0
				afterCtrlBlockHead = false
				justClosedCtrlBlock = false
				canStartSemiDrop = true
				lastSemiSafeDrop = false
				stmtStart = false
				inFuncDecl = false
				continue
			}
		}

		if lineStart && len(out) >= 2 && out[len(out)-1] == '\n' {
			prev := out[len(out)-2]
			prev2 := byte(0)
			if len(out) >= 3 {
				prev2 = out[len(out)-3]
			}
			if c == ':' || c == '}' || c == ')' || c == ']' || c == ',' || c == ';' ||
				(c == '.' && prev != '.' && !(prev >= '0' && prev <= '9') && (i+1 >= n || src[i+1] != '.')) ||
				(c == '?' && i+1 < n && (src[i+1] == ' ' || src[i+1] == '\t' || src[i+1] == '.') && prev != '?') ||
				(c == '&' && i+1 < n && src[i+1] == '&' && (i+2 >= n || src[i+2] != '=') && prev != '&') ||
				(c == '|' && i+1 < n && src[i+1] == '|' && (i+2 >= n || src[i+2] != '=') && prev != '|') ||
				(prev == '+' && prev2 != '+' && c != '+' && c != '=') ||
				(prev == '-' && prev2 != '-' && c != '-' && c != '=') ||
				prev == '*' || prev == '%' || prev == '^' || prev == '<' {
				out = out[:len(out)-1]
			}
		}
		lineStart = false
		justClosedCtrlBlock = false
		if c == '\'' || c == '"' {
			inStr = c
			out = append(out, c)
			afterDot = false
			lastKwParen = 0
			afterCtrlBlockHead = false
			canStartSemiDrop = false
			lastSemiSafeDrop = false
			stmtStart = false
			inFuncDecl = false
			i++
			continue
		}
		if c == '`' {
			tmplStack = append(tmplStack, 0)
			out = append(out, c)
			afterDot = false
			lastKwParen = 0
			afterCtrlBlockHead = false
			canStartSemiDrop = false
			lastSemiSafeDrop = false
			stmtStart = false
			inFuncDecl = false
			i++
			continue
		}
		if c == '{' {
			if len(tmplStack) > 0 && tmplStack[len(tmplStack)-1] > 0 {
				tmplStack[len(tmplStack)-1]++
			}
			isBlock := afterCtrlBlockHead
			braceStack = append(braceStack, isBlock)
			afterCtrlBlockHead = false
			exprAllowed = true
			afterDot = false
			lastKwParen = 0
			canStartSemiDrop = false
			lastSemiSafeDrop = false
			stmtStart = isBlock
			inFuncDecl = false
			out = append(out, c)
			i++
			continue
		}
		if c == '}' {
			if lastSemiSafeDrop && len(out) > 0 && out[len(out)-1] == ';' {
				out = out[:len(out)-1]
			}
			out = append(out, c)
			exprAllowed = true
			afterDot = false
			lastKwParen = 0
			afterCtrlBlockHead = false
			canStartSemiDrop = true
			lastSemiSafeDrop = false
			inFuncDecl = false
			if len(tmplStack) > 0 && tmplStack[len(tmplStack)-1] > 0 {
				tmplStack[len(tmplStack)-1]--
				if tmplStack[len(tmplStack)-1] > 0 && len(braceStack) > 0 {
					justClosedCtrlBlock = braceStack[len(braceStack)-1]
					braceStack = braceStack[:len(braceStack)-1]
				}
			} else if len(braceStack) > 0 {
				justClosedCtrlBlock = braceStack[len(braceStack)-1]
				braceStack = braceStack[:len(braceStack)-1]
			}
			stmtStart = justClosedCtrlBlock
			i++
			continue
		}
		lastSemiSafeDrop = false
		if c == '(' {
			if inFuncDecl {
				parenStack = append(parenStack, 2)
				inFuncDecl = false
			} else {
				parenStack = append(parenStack, lastKwParen)
			}
			lastKwParen = 0
			afterCtrlBlockHead = false
			canStartSemiDrop = false
			stmtStart = false
			exprAllowed = true
			afterDot = false
			out = append(out, c)
			i++
			continue
		}
		if c == ')' {
			var pKind byte
			if len(parenStack) > 0 {
				pKind = parenStack[len(parenStack)-1]
				parenStack = parenStack[:len(parenStack)-1]
			}
			exprAllowed = pKind == 1
			afterCtrlBlockHead = pKind != 0
			canStartSemiDrop = pKind == 0
			stmtStart = false
			inFuncDecl = false
			afterDot = false
			lastKwParen = 0
			out = append(out, c)
			i++
			continue
		}
		if isIdentStart(c) {
			start := i
			for i < n && isIdentPart(src[i]) {
				i++
			}
			word := src[start:i]
			foldedBool := false
			if !afterDot && exprAllowed && (len(word) == 4 && string(word) == "true" || len(word) == 5 && string(word) == "false") {
				var prevNS byte
				for k := len(out) - 1; k >= 0; k-- {
					if b := out[k]; b != ' ' && b != '\t' && b != '\n' && b != '\r' {
						prevNS = b
						break
					}
				}
				p := i
				for p < n && (src[p] == ' ' || src[p] == '\t' || src[p] == '\n' || src[p] == '\r') {
					p++
				}
				var next, next2 byte
				if p < n {
					next = src[p]
					if p+1 < n {
						next2 = src[p+1]
					}
				}
				safeBool := next != '.' && next != '[' && next != '(' && next != '`' && next != '*' &&
					!(next == '?' && next2 == '.') &&
					!(next == '=' && next2 != '=') &&
					!(next == '/' && (next2 == '*' || next2 == '/')) &&
					!(next == ':' && (prevNS == '{' || prevNS == ',' || prevNS == ';' || prevNS == '}' || prevNS == 0)) &&
					!((prevNS == '{' || prevNS == '}' || prevNS == ';' || prevNS == 0) && (next == ';' || next == '}' || next == '=' || next == '(' || next == ':'))
				if safeBool {
					if len(out) >= 2 && out[len(out)-1] == ' ' && out[len(out)-2] != '<' && canDropJSSpace(out[len(out)-2], '!') {
						out = out[:len(out)-1]
					}
					if len(word) == 4 {
						out = append(out, '!', '0')
					} else {
						out = append(out, '!', '1')
					}
					foldedBool = true
				}
			}
			if !foldedBool {
				out = append(out, word...)
			}
			if afterDot {
				exprAllowed = false
				lastKwParen = 0
				afterCtrlBlockHead = false
				canStartSemiDrop = true
				stmtStart = false
				inFuncDecl = false
				afterDot = false
			} else {
				wlen := len(word)
				if wlen <= len(identBuf) {
					copy(identBuf[:wlen], word)
					wstr := string(identBuf[:wlen])
					exprAllowed = isRegexKeyword(identBuf[:wlen])
					// Preserve `for await (...)` header flag across `await`.
					if !(lastKwParen == 1 && wstr == "await") {
						lastKwParen = condParenKind(identBuf[:wlen])
					}
					afterCtrlBlockHead = isDirectCtrlBlockKw(identBuf[:wlen])
					canStartSemiDrop = !afterCtrlBlockHead
					if inFuncDecl {
						// Function name identifier; keep inFuncDecl until `(`.
						stmtStart = false
					} else if stmtStart && wstr == "function" {
						inFuncDecl = true
						stmtStart = false
					} else if stmtStart && wstr == "async" {
						// Keep stmtStart across `async function ...`.
					} else {
						stmtStart = false
					}
				} else {
					exprAllowed = false
					lastKwParen = 0
					afterCtrlBlockHead = false
					canStartSemiDrop = true
					stmtStart = false
					// Keep inFuncDecl if it's a long function name (>16 chars).
				}
			}
			continue
		}
		if (c >= '0' && c <= '9') || c == ']' {
			out = append(out, c)
			exprAllowed = false
			afterDot = false
			lastKwParen = 0
			afterCtrlBlockHead = false
			canStartSemiDrop = true
			stmtStart = false
			inFuncDecl = false
			i++
			continue
		}
		if c == '.' {
			if i+2 < n && src[i+1] == '.' && src[i+2] == '.' {
				out = append(out, '.', '.', '.')
				exprAllowed = true
				afterDot = false
				lastKwParen = 0
				afterCtrlBlockHead = false
				canStartSemiDrop = false
				stmtStart = false
				inFuncDecl = false
				i += 3
				continue
			}
			out = append(out, c)
			exprAllowed = false
			afterDot = true
			lastKwParen = 0
			afterCtrlBlockHead = false
			canStartSemiDrop = false
			stmtStart = false
			inFuncDecl = false
			i++
			continue
		}
		if c == '?' && i+1 < n && src[i+1] == '.' && (i+2 >= n || src[i+2] < '0' || src[i+2] > '9') {
			out = append(out, '?', '.')
			exprAllowed = false
			afterDot = true
			lastKwParen = 0
			afterCtrlBlockHead = false
			canStartSemiDrop = false
			stmtStart = false
			inFuncDecl = false
			i += 2
			continue
		}
		if c == '#' {
			out = append(out, c)
			exprAllowed = false
			afterDot = true
			lastKwParen = 0
			afterCtrlBlockHead = false
			canStartSemiDrop = false
			stmtStart = false
			inFuncDecl = false
			i++
			continue
		}
		if (c == '+' && i+1 < n && src[i+1] == '+') || (c == '-' && i+1 < n && src[i+1] == '-') {
			out = append(out, c, c)
			// Preserve exprAllowed: postfix x++ keeps false, prefix ++x keeps true.
			afterDot = false
			lastKwParen = 0
			afterCtrlBlockHead = false
			canStartSemiDrop = true
			stmtStart = false
			inFuncDecl = false
			i += 2
			continue
		}
		out = append(out, c)
		afterDot = false
		lastKwParen = 0
		afterCtrlBlockHead = false
		if c == ';' {
			lastSemiSafeDrop = canStartSemiDrop
			canStartSemiDrop = false
			stmtStart = true
			inFuncDecl = false
		} else {
			canStartSemiDrop = false
			stmtStart = false
			if !(inFuncDecl && c == '*') {
				inFuncDecl = false
			}
		}
		// Punctuators/operators after which a regex literal can start.
		switch c {
		case '[', ',', ';', ':', '?', '=', '!', '&', '|', '^', '~', '+', '-', '*', '%', '<', '>', '/':
			exprAllowed = true
		}
		i++
	}
	trimTrailingHSpace()
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return out
}

// AssembleAppCSS concatenates AppCSSFiles from fsys in cascade order verbatim,
// preserving comments and formatting for source-level checks.
func AssembleAppCSS(fsys fs.FS) ([]byte, error) {
	var buf bytes.Buffer
	for _, name := range AppCSSFiles {
		part, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		buf.Write(part)
	}
	return buf.Bytes(), nil
}

// AssembleServedAppCSS concatenates AppCSSFiles from fsys in cascade order
// while safely stripping CSS block comments and redundant whitespace for HTTP
// serving without altering strings, unquoted url(...) values, descendant
// combinators, media query operators, or calc(...) operator spacing.
func AssembleServedAppCSS(fsys fs.FS) ([]byte, error) {
	var buf bytes.Buffer
	for _, name := range AppCSSFiles {
		part, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		stripped := stripServedCSS(part)
		if len(stripped) == 0 {
			continue
		}
		if buf.Len() > 0 && isCSSWordByte(buf.Bytes()[buf.Len()-1]) && isCSSWordByte(stripped[0]) {
			buf.WriteByte(' ')
		}
		buf.Write(stripped)
	}
	return buf.Bytes(), nil
}

func isCSSWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') ||
		b == '_' || b == '-' || b == '%' || b >= 0x80
}

// stripServedCSS removes CSS /* ... */ comments, blank lines, and redundant
// whitespace outside quoted strings and unquoted url(...) values while keeping
// spaces required by calc()/min()/max()/clamp() operators (`+`, `-`, `*`, `/`),
// media-query keywords (`and (`), descendant pseudo-selectors (`.a :is(...)`),
// and custom property space values (`--x: ;`).
func stripServedCSS(src []byte) []byte {
	n := len(src)
	out := make([]byte, 0, n)
	var inStr byte
	pendingSpace := false

	endsWithURLOpen := func() bool {
		if len(out) < 4 {
			return false
		}
		k := len(out)
		if out[k-1] != '(' ||
			(out[k-2] != 'l' && out[k-2] != 'L') ||
			(out[k-3] != 'r' && out[k-3] != 'R') ||
			(out[k-4] != 'u' && out[k-4] != 'U') {
			return false
		}
		if k > 4 && isCSSWordByte(out[k-5]) {
			return false
		}
		return true
	}

	i := 0
	for i < n {
		c := src[i]
		if inStr != 0 {
			out = append(out, c)
			if c == '\\' && i+1 < n {
				out = append(out, src[i+1])
				i += 2
				continue
			}
			if c == inStr {
				inStr = 0
			}
			i++
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '*' {
			prevWord := len(out) > 0 && isCSSWordByte(out[len(out)-1])
			i += 2
			for i < n {
				if src[i] == '*' && i+1 < n && src[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
			if prevWord && i < n && isCSSWordByte(src[i]) {
				pendingSpace = true
			}
			continue
		}
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' {
			pendingSpace = true
			i++
			continue
		}
		// Drop trailing ';' immediately before '}'.
		if c == '}' && len(out) > 0 && out[len(out)-1] == ';' {
			out = out[:len(out)-1]
			pendingSpace = false
		}
		if pendingSpace && len(out) > 0 {
			prev := out[len(out)-1]
			if prev == ':' && (c == ';' || c == '}') {
				// Preserve CSS custom property space values such as `--flag: ;`.
				out = append(out, ' ')
			} else {
				// Never strip space before `:` (descendant pseudo-selectors like
				// `.a :hover` / `#v-calico :is(...)`), around `+ - * /` (calc()),
				// or before `(` / after `)` (`and (`, `translateX(1px) scale(2)`).
				omit := prev == '{' || prev == '}' || prev == ';' || prev == ',' || prev == '>' || prev == '~' || prev == ':' || prev == '(' ||
					c == '{' || c == '}' || c == ';' || c == ',' || c == '>' || c == '~' || c == ')' || c == '!'
				if !omit {
					out = append(out, ' ')
				}
			}
		}
		pendingSpace = false
		if c == '\'' || c == '"' {
			inStr = c
		}
		out = append(out, c)
		i++

		// Preserve unquoted url(...) values verbatim (only trimming outer spaces).
		if c == '(' && endsWithURLOpen() {
			p := i
			for p < n && (src[p] == ' ' || src[p] == '\t' || src[p] == '\n' || src[p] == '\r' || src[p] == '\f') {
				p++
			}
			if p < n && src[p] != '\'' && src[p] != '"' {
				i = p
				urlStart := len(out)
				for i < n {
					uc := src[i]
					if uc == '\\' && i+1 < n {
						out = append(out, uc, src[i+1])
						i += 2
						continue
					}
					if uc == ')' {
						for len(out) > urlStart && (out[len(out)-1] == ' ' || out[len(out)-1] == '\t' || out[len(out)-1] == '\n' || out[len(out)-1] == '\r' || out[len(out)-1] == '\f') {
							out = out[:len(out)-1]
						}
						out = append(out, ')')
						i++
						break
					}
					out = append(out, uc)
					i++
				}
			}
		}
	}
	return out
}

// stripServedHTML removes HTML comments (<!-- ... -->), blank lines, leading
// indentation, and trailing spaces while preserving <script>, <style>, <pre>,
// and <textarea> inner content and quoted tag attributes verbatim.
func stripServedHTML(src []byte) []byte {
	n := len(src)
	out := make([]byte, 0, n)
	rawTag := ""
	inTag := false
	var attrQuote byte
	lineStart := true

	matchTagName := func(pos int, tag string) bool {
		if pos+len(tag) > n {
			return false
		}
		for k := 0; k < len(tag); k++ {
			b := src[pos+k]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != tag[k] {
				return false
			}
		}
		if pos+len(tag) == n {
			return true
		}
		sep := src[pos+len(tag)]
		return sep == '>' || sep == ' ' || sep == '\t' || sep == '\n' || sep == '\r' || sep == '/'
	}

	i := 0
	for i < n {
		if rawTag != "" {
			if src[i] == '<' && i+2 < n && src[i+1] == '/' && matchTagName(i+2, rawTag) {
				for i < n && src[i] != '>' {
					out = append(out, src[i])
					i++
				}
				if i < n {
					out = append(out, '>')
					i++
				}
				rawTag = ""
				lineStart = false
				continue
			}
			out = append(out, src[i])
			i++
			continue
		}

		c := src[i]
		if attrQuote != 0 {
			out = append(out, c)
			if c == attrQuote {
				attrQuote = 0
			}
			i++
			continue
		}
		if inTag {
			if c == '\'' || c == '"' {
				attrQuote = c
				out = append(out, c)
				lineStart = false
				i++
				continue
			}
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
				for i < n && (src[i] == ' ' || src[i] == '\t' || src[i] == '\n' || src[i] == '\r') {
					i++
				}
				if i < n && src[i] != '>' && len(out) > 0 && out[len(out)-1] != ' ' && out[len(out)-1] != '<' {
					out = append(out, ' ')
				}
				lineStart = false
				continue
			}
			if c == '>' {
				inTag = false
				out = append(out, c)
				lineStart = false
				i++
				continue
			}
		} else if c == '<' && i+4 <= n && src[i+1] == '!' && src[i+2] == '-' && src[i+3] == '-' {
			if end := bytes.Index(src[i+4:], []byte("-->")); end >= 0 {
				i = i + 4 + end + 3
				continue
			}
		}

		if c == '\r' {
			i++
			continue
		}
		if c == '\n' {
			if !lineStart {
				for len(out) > 0 && (out[len(out)-1] == ' ' || out[len(out)-1] == '\t') {
					out = out[:len(out)-1]
				}
				if len(out) > 0 && out[len(out)-1] != '\n' {
					out = append(out, '\n')
				}
				lineStart = true
			}
			i++
			continue
		}
		if (c == ' ' || c == '\t') && lineStart {
			i++
			continue
		}

		lineStart = false
		if !inTag && c == '<' {
			matchedRaw := ""
			for _, tag := range []string{"script", "style", "pre", "textarea"} {
				if matchTagName(i+1, tag) {
					matchedRaw = tag
					break
				}
			}
			if matchedRaw != "" {
				var q byte
				selfClosing := false
				for i < n {
					tc := src[i]
					out = append(out, tc)
					i++
					if q != 0 {
						if tc == q {
							q = 0
						}
						continue
					}
					if tc == '\'' || tc == '"' {
						q = tc
						continue
					}
					if tc == '>' {
						if len(out) >= 2 && out[len(out)-2] == '/' {
							selfClosing = true
						}
						break
					}
				}
				if !selfClosing {
					rawTag = matchedRaw
				}
				continue
			}
			if i+1 < n && ((src[i+1] >= 'a' && src[i+1] <= 'z') || (src[i+1] >= 'A' && src[i+1] <= 'Z') || src[i+1] == '/') {
				inTag = true
			}
		}
		out = append(out, c)
		i++
	}
	for len(out) > 0 && (out[len(out)-1] == ' ' || out[len(out)-1] == '\t') {
		out = out[:len(out)-1]
	}
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return out
}

// AppJS returns the assembled embedded /app.js bytes.
func AppJS() []byte {
	b, err := AssembleAppJS(rawFS)
	if err != nil {
		panic("web: assemble embedded app.js: " + err.Error())
	}
	return b
}

// AppPanelsJS returns the assembled embedded /app-panels.js bytes.
func AppPanelsJS() []byte {
	b, err := AssembleAppPanelsJS(rawFS)
	if err != nil {
		panic("web: assemble embedded app-panels.js: " + err.Error())
	}
	return b
}

// AppWorkerJS returns the assembled embedded /app-worker.js bytes.
func AppWorkerJS() []byte {
	b, err := AssembleAppWorkerJS(rawFS)
	if err != nil {
		panic("web: assemble embedded app-worker.js: " + err.Error())
	}
	return b
}

// AppViewerJS returns the assembled embedded /app-viewer.js bytes.
func AppViewerJS() []byte {
	b, err := AssembleAppViewerJS(rawFS)
	if err != nil {
		panic("web: assemble embedded app-viewer.js: " + err.Error())
	}
	return b
}

// AppProjectsJS returns the assembled embedded /app-projects.js bytes.
func AppProjectsJS() []byte {
	b, err := AssembleAppProjectsJS(rawFS)
	if err != nil {
		panic("web: assemble embedded app-projects.js: " + err.Error())
	}
	return b
}

// AppTodayJS returns the assembled embedded /app-today.js bytes.
func AppTodayJS() []byte {
	b, err := AssembleAppTodayJS(rawFS)
	if err != nil {
		panic("web: assemble embedded app-today.js: " + err.Error())
	}
	return b
}

// AppCSS returns the assembled embedded /app.css bytes.
func AppCSS() []byte {
	b, err := AssembleAppCSS(rawFS)
	if err != nil {
		panic("web: assemble embedded app.css: " + err.Error())
	}
	return b
}

// Use the same ordered bundles for assembly, cache versioning and directory entries.
var scriptBundles = []struct {
	name, header string
	files        []string
	footer       string
}{
	{"app.js", AppJSHeader, AppJSFiles, AppJSFooter},
	{"app-panels.js", AppPanelsJSHeader, AppPanelsJSFiles, AppPanelsJSFooter},
	{"app-worker.js", AppWorkerJSHeader, AppWorkerJSFiles, AppWorkerJSFooter},
	{"app-viewer.js", AppViewerJSHeader, AppViewerJSFiles, AppViewerJSFooter},
	{"app-today.js", AppTodayJSHeader, AppTodayJSFiles, AppTodayJSFooter},
	{"app-projects.js", AppProjectsJSHeader, AppProjectsJSFiles, AppProjectsJSFooter},
}

func scriptNames() []string {
	names := make([]string, len(scriptBundles))
	for i, js := range scriptBundles {
		names[i] = js.name
	}
	return names
}

// The index names the versions of both direct and on-demand assets.
// Only those whose contents changed need downloading after an upgrade.
var versionedIndexAssets = append([]string{
	"icon.svg",
	"calico-nap.svg",
	"manifest.webmanifest",
	"app.css",
	"quota.css",
	"today.css",
	"share-card.css",
	"i18n.js",
	"i18n-en.js",
	"cache.js",
	"quota.js",
	"sse-worker.js",
	"share-card.js",
	"vendor/cm-composer.js",
	"vendor/xterm.css",
	"vendor/xterm.js",
	"vendor/katex/katex.min.css",
	"vendor/katex/katex.min.js",
}, scriptNames()...)

// AssetContentHash returns the deterministic 16-hex SHA-256 prefix matching
// Server.static()'s ETag token.
func AssetContentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// Each key uses the assembled source, before minification. This keeps upgrades
// from invalidating unrelated files and avoids compiling lazy scripts for the
// index. The build-wide key remains valid for clients using a shared version.
type AssetVersions struct {
	Build string
	files map[string]string
}

func (v AssetVersions) For(name string) string { return v.files[name] }

func Versions(fsys fs.FS) AssetVersions {
	if b, ok := fsys.(*BundleFS); ok {
		return b.versions()
	}
	return assetVersions(fsys)
}

func AssetBuildHash(fsys fs.FS) string { return Versions(fsys).Build }

func assetVersions(fsys fs.FS) AssetVersions {
	v := AssetVersions{files: make(map[string]string, len(versionedIndexAssets))}
	h := sha256.New()
	for _, asset := range versionedIndexAssets {
		data, err := fs.ReadFile(fsys, asset)
		if err != nil {
			continue
		}
		key := AssetContentHash(data)
		v.files[asset] = key
		io.WriteString(h, asset)
		io.WriteString(h, key)
	}
	if len(v.files) > 0 {
		v.Build = hex.EncodeToString(h.Sum(nil)[:4])
	}
	return v
}

// BundleFS wraps an embedded web filesystem and exposes virtual app.js,
// app.css, stripped static assets (i18n.js, quota.js, cache.js, quota.css),
// and content-hashed index.html files assembled lazily in memory.
type strippedAsset struct {
	once  sync.Once
	bytes []byte
	err   error
}

type BundleFS struct {
	raw embed.FS

	versions func() AssetVersions

	scripts map[string]func() ([]byte, error)

	cssOnce  sync.Once
	cssBytes []byte
	cssErr   error

	htmlOnce  sync.Once
	htmlBytes []byte
	htmlErr   error

	i18nJS       strippedAsset
	i18nEnJS     strippedAsset
	quotaJS      strippedAsset
	cacheJS      strippedAsset
	quotaCSS     strippedAsset
	todayCSS     strippedAsset
	shareCardJS  strippedAsset
	shareCardCSS strippedAsset
}

var (
	_ fs.FS         = (*BundleFS)(nil)
	_ fs.ReadFileFS = (*BundleFS)(nil)
	_ fs.StatFS     = (*BundleFS)(nil)
	_ fs.ReadDirFS  = (*BundleFS)(nil)
)

func newBundleFS(raw embed.FS) *BundleFS {
	b := &BundleFS{raw: raw, scripts: make(map[string]func() ([]byte, error), len(scriptBundles))}
	b.versions = sync.OnceValue(func() AssetVersions { return assetVersions(b) })
	for _, js := range scriptBundles {
		b.scripts[js.name] = sync.OnceValues(func() ([]byte, error) {
			return assembleServedJS(raw, js.header, js.files, js.footer)
		})
	}
	return b
}

func (b *BundleFS) buildVersionedIndexHTML() ([]byte, error) {
	raw, err := b.raw.ReadFile("index.html")
	if err != nil {
		return nil, err
	}
	dict, err := b.raw.ReadFile("i18n.js")
	if err != nil {
		return nil, err
	}
	out := migrateBrowserKeys(dropI18nAttrs(stripServedHTML(raw), zhKeys(dict)))
	versions := b.versions()
	table, err := json.Marshal(versions.files)
	if err != nil {
		return nil, err
	}
	out = bytes.Replace(out, []byte("data-assets='{}'"), []byte("data-assets='"+string(table)+"'"), 1)
	for _, asset := range versionedIndexAssets {
		h := versions.For(asset)
		if h == "" {
			continue
		}
		for _, attr := range []string{`href="/`, `src="/`} {
			oldTok := []byte(attr + asset + `"`)
			newTok := []byte(attr + asset + "?v=" + h + `"`)
			out = bytes.ReplaceAll(out, oldTok, newTok)
		}
	}
	return out, nil
}

// i18nEnOpen is where i18n.js's Chinese dictionary ends and the English one begins.
const i18nEnOpen = "\n    en: {\n"

// splitI18n takes the English dictionary out of i18n.js: half of it, which only
// pages in English load, as i18n-en.js. Chinese stays, English falls back on it.
func splitI18n(src []byte) (core, en []byte) {
	const end = "\n  };\n"
	head, rest, ok := bytes.Cut(src, []byte(i18nEnOpen))
	dicts, tail, ok2 := bytes.Cut(rest, []byte(end))
	if !ok || !ok2 {
		return src, nil
	}
	return slices.Concat(head, []byte(end), tail), slices.Concat([]byte("CalicoI18n.addEn({"+i18nEnOpen), dicts, []byte("\n});\n"))
}

func (b *BundleFS) loadStrippedAsset(slot *strippedAsset, name string, strip func([]byte) []byte) ([]byte, bool, error) {
	slot.once.Do(func() {
		raw, err := b.raw.ReadFile(name)
		if err != nil {
			slot.err = err
			return
		}
		slot.bytes = strip(raw)
	})
	return slot.bytes, true, slot.err
}

func (b *BundleFS) loadVirtual(name string) ([]byte, bool, error) {
	if build := b.scripts[name]; build != nil {
		buf, err := build()
		return buf, true, err
	}
	switch name {
	case "app.css":
		b.cssOnce.Do(func() {
			b.cssBytes, b.cssErr = AssembleServedAppCSS(b.raw)
		})
		return b.cssBytes, true, b.cssErr
	case "index.html":
		b.htmlOnce.Do(func() {
			b.htmlBytes, b.htmlErr = b.buildVersionedIndexHTML()
		})
		return b.htmlBytes, true, b.htmlErr
	case "i18n.js":
		return b.loadStrippedAsset(&b.i18nJS, name, func(src []byte) []byte {
			core, _ := splitI18n(src)
			return stripJSCommentLines(core)
		})
	case "i18n-en.js":
		return b.loadStrippedAsset(&b.i18nEnJS, "i18n.js", func(src []byte) []byte {
			_, en := splitI18n(src)
			return stripJSCommentLines(en)
		})
	case "quota.js":
		return b.loadStrippedAsset(&b.quotaJS, name, stripJSCommentLines)
	case "cache.js":
		return b.loadStrippedAsset(&b.cacheJS, name, stripJSCommentLines)
	case "quota.css":
		return b.loadStrippedAsset(&b.quotaCSS, name, stripServedCSS)
	case "today.css":
		return b.loadStrippedAsset(&b.todayCSS, name, stripServedCSS)
	case "share-card.js":
		return b.loadStrippedAsset(&b.shareCardJS, name, stripJSCommentLines)
	case "share-card.css":
		return b.loadStrippedAsset(&b.shareCardCSS, name, stripServedCSS)
	default:
		return nil, false, nil
	}
}

func (b *BundleFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if name == "." {
		entries, err := b.ReadDir(".")
		if err != nil {
			return nil, err
		}
		info, err := fs.Stat(b.raw, ".")
		if err != nil {
			return nil, err
		}
		return &bundleRootDir{info: info, entries: entries}, nil
	}
	if data, ok, err := b.loadVirtual(name); ok {
		if err != nil {
			return nil, &fs.PathError{Op: "open", Path: name, Err: err}
		}
		return &bundleFile{
			Reader: bytes.NewReader(data),
			info:   bundleFileInfo{name: name, size: int64(len(data))},
		}, nil
	}
	return b.raw.Open(name)
}

func (b *BundleFS) ReadFile(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrInvalid}
	}
	if data, ok, err := b.loadVirtual(name); ok {
		if err != nil {
			return nil, &fs.PathError{Op: "read", Path: name, Err: err}
		}
		// Return a copy so callers cannot mutate the cached bundle slice.
		out := make([]byte, len(data))
		copy(out, data)
		return out, nil
	}
	return b.raw.ReadFile(name)
}

func (b *BundleFS) Stat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrInvalid}
	}
	if data, ok, err := b.loadVirtual(name); ok {
		if err != nil {
			return nil, &fs.PathError{Op: "stat", Path: name, Err: err}
		}
		return bundleFileInfo{name: name, size: int64(len(data))}, nil
	}
	return fs.Stat(b.raw, name)
}

func (b *BundleFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	entries, err := b.raw.ReadDir(name)
	if err != nil {
		return nil, err
	}
	if name != "." {
		return entries, nil
	}
	merged := make([]fs.DirEntry, 0, len(entries)+len(scriptBundles)+2)
	has := map[string]bool{}
	for _, e := range entries {
		if data, ok, err := b.loadVirtual(e.Name()); ok {
			if err != nil {
				return nil, err
			}
			merged = append(merged, bundleFileInfo{name: e.Name(), size: int64(len(data))})
			has[e.Name()] = true
			continue
		}
		merged = append(merged, e)
		has[e.Name()] = true
	}
	for _, virt := range append(scriptNames(), "app.css", "i18n-en.js") {
		if has[virt] {
			continue
		}
		data, _, err := b.loadVirtual(virt)
		if err != nil {
			return nil, err
		}
		merged = append(merged, bundleFileInfo{name: virt, size: int64(len(data))})
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].Name() < merged[j].Name() })
	return merged, nil
}

// bundleFile satisfies fs.File, io.ReadSeeker, and io.ReaderAt so
// http.FileServerFS supports Range requests (206 Partial Content) natively.
type bundleFile struct {
	*bytes.Reader
	info bundleFileInfo
}

var (
	_ fs.File       = (*bundleFile)(nil)
	_ io.ReadSeeker = (*bundleFile)(nil)
	_ io.ReaderAt   = (*bundleFile)(nil)
)

func (f *bundleFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *bundleFile) Close() error               { return nil }

type bundleFileInfo struct {
	name string
	size int64
}

func (fi bundleFileInfo) Name() string               { return fi.name }
func (fi bundleFileInfo) Size() int64                { return fi.size }
func (fi bundleFileInfo) Mode() fs.FileMode          { return 0444 }
func (fi bundleFileInfo) ModTime() time.Time         { return time.Time{} }
func (fi bundleFileInfo) IsDir() bool                { return false }
func (fi bundleFileInfo) Sys() any                   { return nil }
func (fi bundleFileInfo) Type() fs.FileMode          { return 0 }
func (fi bundleFileInfo) Info() (fs.FileInfo, error) { return fi, nil }

type bundleRootDir struct {
	info    fs.FileInfo
	entries []fs.DirEntry
	offset  int
}

var _ fs.ReadDirFile = (*bundleRootDir)(nil)

func (d *bundleRootDir) Stat() (fs.FileInfo, error) { return d.info, nil }
func (d *bundleRootDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: ".", Err: errors.New("is a directory")}
}
func (d *bundleRootDir) Close() error { return nil }
func (d *bundleRootDir) ReadDir(n int) ([]fs.DirEntry, error) {
	rem := len(d.entries) - d.offset
	if n <= 0 {
		out := make([]fs.DirEntry, rem)
		copy(out, d.entries[d.offset:])
		d.offset = len(d.entries)
		return out, nil
	}
	if rem == 0 {
		return nil, io.EOF
	}
	if n > rem {
		n = rem
	}
	out := make([]fs.DirEntry, n)
	copy(out, d.entries[d.offset:d.offset+n])
	d.offset += n
	return out, nil
}

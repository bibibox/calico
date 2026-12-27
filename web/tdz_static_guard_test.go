package web

import (
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

type jsTokKind uint8

const (
	jsTokIdent jsTokKind = iota
	jsTokNumber
	jsTokString
	jsTokRegex
	jsTokPunct
)

type jsToken struct {
	kind          jsTokKind
	val           string
	file          string
	fileIdx       int
	line          int
	newlineBefore bool
}

type jsModuleSource struct {
	name string
	src  []byte
}

type jsLexDecl struct {
	name      string
	kind      string // "let", "const", "class"
	file      string
	fileIdx   int
	line      int
	declStart int
	declEnd   int
}

type jsDuplicateDecl struct {
	name     string
	kind     string
	file     string
	line     int
	prevKind string
	prevFile string
	prevLine int
}

type jsForwardRef struct {
	refFile     string
	refFileIdx  int
	refLine     int
	refTok      int
	name        string
	declKind    string
	declFile    string
	declFileIdx int
	declLine    int
	eager       bool
}

type jsTopCall struct {
	fnName  string
	file    string
	fileIdx int
	line    int
	tokIdx  int
}

type jsFuncRef struct {
	name    string
	tokIdx  int
	line    int
	file    string
	fileIdx int
}

type jsCallableMeta struct {
	name    string
	file    string
	fileIdx int
	line    int
	isAsync bool
	declIdx int
}

type jsCallableSummary struct {
	directRefs  []jsFuncRef
	directCalls map[string]struct{}
}

type jsBootCallHazard struct {
	callFile string
	callLine int
	callFn   string
	path     []string
	refFile  string
	refLine  int
	symbol   string
	declKind string
	declFile string
	declLine int
}

type jsBundleAnalysis struct {
	tokens             []jsToken
	topLex             map[string]jsLexDecl
	topVar             map[string]jsLexDecl
	topCallables       map[string]jsCallableMeta
	duplicates         []jsDuplicateDecl
	topEagerFwdRefs    []jsForwardRef
	topEagerCalls      []jsTopCall
	crossFileFwdRefs   []jsForwardRef
	freeRefs           map[string]string // names nothing in the bundle binds -> where first used
	callableSummaries  map[string]*jsCallableSummary
	bootCallHazards    []jsBootCallHazard
	bootCallSitesCount int
}

var jsRegexAllowedKeywords = map[string]bool{
	"return": true, "typeof": true, "void": true, "delete": true,
	"in": true, "instanceof": true, "new": true, "throw": true,
	"case": true, "of": true, "yield": true, "await": true,
	"else": true, "do": true,
}

var jsControlHeaderKeywords = map[string]bool{
	"if": true, "while": true, "for": true, "with": true,
}

func isJSIdentStart(src []byte, i int) (int, bool) {
	c := src[i]
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '$' {
		return 1, true
	}
	if c >= 0x80 {
		r, sz := utf8.DecodeRune(src[i:])
		if r != utf8.RuneError && (unicode.IsLetter(r) || r == '_' || r == '$') {
			return sz, true
		}
	}
	return 0, false
}

func isJSIdentPart(src []byte, i int) (int, bool) {
	c := src[i]
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '$' {
		return 1, true
	}
	if c >= 0x80 {
		r, sz := utf8.DecodeRune(src[i:])
		if r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) || unicode.Is(unicode.Pc, r)) {
			return sz, true
		}
	}
	return 0, false
}

func tokenizeJSModule(file string, fileIdx int, src []byte) ([]jsToken, error) {
	tokens := make([]jsToken, 0, len(src)/6)
	n := len(src)
	i := 0
	line := 1
	var tmplStack []int   // 0 = template body text; >0 = brace depth inside ${ ... }
	var parenStack []bool // true when '(' belongs to if/while/for/with header
	exprAllowed := true
	newlineBefore := false

	for i < n {
		if len(tmplStack) > 0 && tmplStack[len(tmplStack)-1] == 0 {
			startLine := line
			for i < n {
				c := src[i]
				if c == '\\' {
					if i+1 < n && src[i+1] == '\n' {
						line++
					}
					i += 2
					continue
				}
				if c == '`' {
					tmplStack = tmplStack[:len(tmplStack)-1]
					i++
					tokens = append(tokens, jsToken{
						kind: jsTokString, val: "`...`", file: file, fileIdx: fileIdx,
						line: startLine, newlineBefore: newlineBefore,
					})
					newlineBefore = false
					exprAllowed = false
					break
				}
				if c == '$' && i+1 < n && src[i+1] == '{' {
					tmplStack[len(tmplStack)-1] = 1
					i += 2
					tokens = append(tokens, jsToken{
						kind: jsTokPunct, val: "${", file: file, fileIdx: fileIdx,
						line: line, newlineBefore: newlineBefore,
					})
					newlineBefore = false
					exprAllowed = true
					break
				}
				if c == '\n' {
					line++
				}
				i++
			}
			continue
		}

		c := src[i]
		if c == ' ' || c == '\t' || c == '\r' {
			i++
			continue
		}
		if c == '\n' {
			line++
			newlineBefore = true
			i++
			continue
		}

		// Line comment
		if c == '/' && i+1 < n && src[i+1] == '/' {
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			continue
		}
		// Block comment
		if c == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			for i < n && !(src[i] == '*' && i+1 < n && src[i+1] == '/') {
				if src[i] == '\n' {
					line++
					newlineBefore = true
				}
				i++
			}
			if i+1 < n {
				i += 2
			}
			continue
		}

		// String literal
		if c == '\'' || c == '"' {
			quote := c
			startLine := line
			i++
			for i < n {
				if src[i] == '\\' {
					if i+1 < n && src[i+1] == '\r' && i+2 < n && src[i+2] == '\n' {
						line++
						i += 3
						continue
					}
					if i+1 < n && src[i+1] == '\n' {
						line++
					}
					i += 2
					continue
				}
				if src[i] == quote {
					i++
					break
				}
				if src[i] == '\n' {
					line++
					i++
					break
				}
				i++
			}
			tokens = append(tokens, jsToken{
				kind: jsTokString, val: string([]byte{quote, quote}), file: file, fileIdx: fileIdx,
				line: startLine, newlineBefore: newlineBefore,
			})
			newlineBefore = false
			exprAllowed = false
			continue
		}

		// Template literal start
		if c == '`' {
			tmplStack = append(tmplStack, 0)
			i++
			continue
		}

		// Regex literal
		if c == '/' && exprAllowed {
			startLine := line
			i++
			inClass := false
			for i < n && src[i] != '\n' {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == '[' {
					inClass = true
				} else if src[i] == ']' {
					inClass = false
				} else if src[i] == '/' && !inClass {
					i++
					break
				}
				i++
			}
			for i < n {
				if sz, ok := isJSIdentPart(src, i); ok {
					i += sz
				} else {
					break
				}
			}
			tokens = append(tokens, jsToken{
				kind: jsTokRegex, val: "/re/", file: file, fileIdx: fileIdx,
				line: startLine, newlineBefore: newlineBefore,
			})
			newlineBefore = false
			exprAllowed = false
			continue
		}

		// Number literal
		if (c >= '0' && c <= '9') || (c == '.' && i+1 < n && src[i+1] >= '0' && src[i+1] <= '9') {
			start := i
			for i < n {
				if src[i] == '.' {
					i++
					continue
				}
				if (src[i] == 'e' || src[i] == 'E') && i+1 < n && (src[i+1] == '+' || src[i+1] == '-') {
					i += 2
					continue
				}
				if sz, ok := isJSIdentPart(src, i); ok {
					i += sz
				} else {
					break
				}
			}
			tokens = append(tokens, jsToken{
				kind: jsTokNumber, val: string(src[start:i]), file: file, fileIdx: fileIdx,
				line: line, newlineBefore: newlineBefore,
			})
			newlineBefore = false
			exprAllowed = false
			continue
		}

		// Identifier / keyword
		if sz, ok := isJSIdentStart(src, i); ok {
			start := i
			i += sz
			for i < n {
				if psz, pok := isJSIdentPart(src, i); pok {
					i += psz
				} else {
					break
				}
			}
			val := string(src[start:i])
			isProp := len(tokens) > 0 && (tokens[len(tokens)-1].val == "." || tokens[len(tokens)-1].val == "?.")
			tokens = append(tokens, jsToken{
				kind: jsTokIdent, val: val, file: file, fileIdx: fileIdx,
				line: line, newlineBefore: newlineBefore,
			})
			newlineBefore = false
			exprAllowed = !isProp && jsRegexAllowedKeywords[val]
			continue
		}

		// Braces with template interpolation tracking
		if c == '{' {
			if len(tmplStack) > 0 && tmplStack[len(tmplStack)-1] > 0 {
				tmplStack[len(tmplStack)-1]++
			}
			tokens = append(tokens, jsToken{
				kind: jsTokPunct, val: "{", file: file, fileIdx: fileIdx,
				line: line, newlineBefore: newlineBefore,
			})
			newlineBefore = false
			exprAllowed = true
			i++
			continue
		}
		if c == '}' {
			if len(tmplStack) > 0 && tmplStack[len(tmplStack)-1] > 0 {
				tmplStack[len(tmplStack)-1]--
				if tmplStack[len(tmplStack)-1] == 0 {
					tokens = append(tokens, jsToken{
						kind: jsTokPunct, val: "}$", file: file, fileIdx: fileIdx,
						line: line, newlineBefore: newlineBefore,
					})
					newlineBefore = false
					i++
					continue
				}
			}
			tokens = append(tokens, jsToken{
				kind: jsTokPunct, val: "}", file: file, fileIdx: fileIdx,
				line: line, newlineBefore: newlineBefore,
			})
			newlineBefore = false
			exprAllowed = true
			i++
			continue
		}

		// Parentheses with control-statement header tracking
		if c == '(' {
			isCtrl := false
			if len(tokens) > 0 && tokens[len(tokens)-1].kind == jsTokIdent && jsControlHeaderKeywords[tokens[len(tokens)-1].val] {
				if len(tokens) < 2 || (tokens[len(tokens)-2].val != "." && tokens[len(tokens)-2].val != "?.") {
					isCtrl = true
				}
			}
			parenStack = append(parenStack, isCtrl)
			tokens = append(tokens, jsToken{
				kind: jsTokPunct, val: "(", file: file, fileIdx: fileIdx,
				line: line, newlineBefore: newlineBefore,
			})
			newlineBefore = false
			exprAllowed = true
			i++
			continue
		}
		if c == ')' {
			wasCtrl := false
			if len(parenStack) > 0 {
				wasCtrl = parenStack[len(parenStack)-1]
				parenStack = parenStack[:len(parenStack)-1]
			}
			tokens = append(tokens, jsToken{
				kind: jsTokPunct, val: ")", file: file, fileIdx: fileIdx,
				line: line, newlineBefore: newlineBefore,
			})
			newlineBefore = false
			exprAllowed = wasCtrl
			i++
			continue
		}

		// Multi-character punctuators
		p := string(c)
		if i+2 < n {
			three := string(src[i : i+3])
			switch three {
			case "...", "===", "!==", ">>>", "??=", "&&=", "||=", "**=":
				p = three
			}
		}
		if len(p) == 1 && i+1 < n {
			two := string(src[i : i+2])
			switch two {
			case "?.", "=>", "==", "!=", "<=", ">=", "&&", "||", "??",
				"++", "--", "+=", "-=", "*=", "/=", "%=", "**", "<<", ">>":
				p = two
			}
		}
		tokens = append(tokens, jsToken{
			kind: jsTokPunct, val: p, file: file, fileIdx: fileIdx,
			line: line, newlineBefore: newlineBefore,
		})
		newlineBefore = false
		i += len(p)
		switch p {
		case "]", "++", "--", ".", "?.":
			exprAllowed = false
		default:
			exprAllowed = true
		}
	}

	// Self-verify delimiter balance for every module so lexer bugs fail loudly.
	bd, pd, sd := 0, 0, 0
	for _, t := range tokens {
		switch t.val {
		case "{", "${":
			bd++
		case "}", "}$":
			bd--
		case "(":
			pd++
		case ")":
			pd--
		case "[":
			sd++
		case "]":
			sd--
		}
	}
	if bd != 0 || pd != 0 || sd != 0 || len(tmplStack) != 0 {
		return nil, fmt.Errorf("%s: unbalanced delimiters after lexing (brace=%d paren=%d bracket=%d tmpl=%d)", file, bd, pd, sd, len(tmplStack))
	}
	return tokens, nil
}

type jsBoundName struct {
	name   string
	tokIdx int
	line   int
}

type jsTokRange struct {
	start int
	end   int
}

type jsWalkCtx struct {
	inTopLevel     bool
	activeCallable string
	inDeferred     bool
	seenAwait      bool
}

type jsAnalyzer struct {
	toks              []jsToken
	matchClose        []int
	topLex            map[string]jsLexDecl
	topVar            map[string]jsLexDecl
	topCallables      map[string]jsCallableMeta
	topArrowInitStart map[int]string // initializer start tokIdx -> top-level const/let callable name
	duplicates        []jsDuplicateDecl
	topEagerFwdRefs   []jsForwardRef
	topEagerCalls     []jsTopCall
	crossFileFwdRefs  []jsForwardRef
	freeRefs          map[string]string
	callableSummaries map[string]*jsCallableSummary
}

func analyzeJSBundle(modules []jsModuleSource) (*jsBundleAnalysis, error) {
	a := &jsAnalyzer{
		topLex:            make(map[string]jsLexDecl),
		topVar:            make(map[string]jsLexDecl),
		topCallables:      make(map[string]jsCallableMeta),
		topArrowInitStart: make(map[int]string),
		callableSummaries: make(map[string]*jsCallableSummary),
		freeRefs:          make(map[string]string),
	}
	for fi, mod := range modules {
		toks, err := tokenizeJSModule(mod.name, fi, mod.src)
		if err != nil {
			return nil, err
		}
		a.toks = append(a.toks, toks...)
	}

	// Precompute matching closer indices in O(N).
	a.matchClose = make([]int, len(a.toks))
	for i := range a.matchClose {
		a.matchClose[i] = -1
	}
	var stack []int
	for i, t := range a.toks {
		switch t.val {
		case "(", "[", "{", "${":
			stack = append(stack, i)
		case ")", "]", "}", "}$":
			if len(stack) > 0 {
				openIdx := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				a.matchClose[openIdx] = i
			}
		}
	}

	a.collectTopLevelDecls()
	a.walkRange(0, len(a.toks), nil, jsWalkCtx{inTopLevel: true})
	hazards := a.computeBootCallHazards()

	return &jsBundleAnalysis{
		tokens:             a.toks,
		topLex:             a.topLex,
		topVar:             a.topVar,
		topCallables:       a.topCallables,
		duplicates:         a.duplicates,
		topEagerFwdRefs:    a.topEagerFwdRefs,
		topEagerCalls:      a.topEagerCalls,
		crossFileFwdRefs:   a.crossFileFwdRefs,
		freeRefs:           a.freeRefs,
		callableSummaries:  a.callableSummaries,
		bootCallHazards:    hazards,
		bootCallSitesCount: len(a.topEagerCalls),
	}, nil
}

func (a *jsAnalyzer) findMatch(idx int) int {
	if idx >= 0 && idx < len(a.matchClose) && a.matchClose[idx] >= 0 {
		return a.matchClose[idx]
	}
	return len(a.toks) - 1
}

func (a *jsAnalyzer) parsePattern(idx, limit int) (names []jsBoundName, defaultRanges []jsTokRange, nextIdx int) {
	if idx >= limit {
		return nil, nil, idx
	}
	t := a.toks[idx]
	if t.kind == jsTokIdent {
		return []jsBoundName{{name: t.val, tokIdx: idx, line: t.line}}, nil, idx + 1
	}
	if t.val == "{" {
		closeIdx := a.findMatch(idx)
		if closeIdx >= limit {
			closeIdx = limit - 1
		}
		i := idx + 1
		for i < closeIdx {
			if a.toks[i].val == "," {
				i++
				continue
			}
			if a.toks[i].val == "..." {
				i++
				subNames, subDefs, nxt := a.parsePattern(i, closeIdx)
				names = append(names, subNames...)
				defaultRanges = append(defaultRanges, subDefs...)
				if nxt <= i {
					i++
				} else {
					i = nxt
				}
				continue
			}
			if a.toks[i].val == "[" {
				c := a.findMatch(i)
				if c > i && c < closeIdx {
					defaultRanges = append(defaultRanges, jsTokRange{start: i + 1, end: c})
					i = c + 1
				} else {
					i++
				}
				if i < closeIdx && a.toks[i].val == ":" {
					i++
					subNames, subDefs, nxt := a.parsePattern(i, closeIdx)
					names = append(names, subNames...)
					defaultRanges = append(defaultRanges, subDefs...)
					if nxt <= i {
						i++
					} else {
						i = nxt
					}
				}
			} else if i+1 < closeIdx && a.toks[i+1].val == ":" {
				i += 2
				subNames, subDefs, nxt := a.parsePattern(i, closeIdx)
				names = append(names, subNames...)
				defaultRanges = append(defaultRanges, subDefs...)
				if nxt <= i {
					i++
				} else {
					i = nxt
				}
			} else if a.toks[i].kind == jsTokIdent {
				names = append(names, jsBoundName{name: a.toks[i].val, tokIdx: i, line: a.toks[i].line})
				i++
			} else {
				i++
			}
			if i < closeIdx && a.toks[i].val == "=" {
				exprStart := i + 1
				i = a.findExprEnd(exprStart, true, closeIdx)
				defaultRanges = append(defaultRanges, jsTokRange{start: exprStart, end: i})
			}
		}
		return names, defaultRanges, closeIdx + 1
	}
	if t.val == "[" {
		closeIdx := a.findMatch(idx)
		if closeIdx >= limit {
			closeIdx = limit - 1
		}
		i := idx + 1
		for i < closeIdx {
			if a.toks[i].val == "," {
				i++
				continue
			}
			if a.toks[i].val == "..." {
				i++
			}
			subNames, subDefs, nxt := a.parsePattern(i, closeIdx)
			names = append(names, subNames...)
			defaultRanges = append(defaultRanges, subDefs...)
			if nxt <= i {
				i++
			} else {
				i = nxt
			}
			if i < closeIdx && a.toks[i].val == "=" {
				exprStart := i + 1
				i = a.findExprEnd(exprStart, true, closeIdx)
				defaultRanges = append(defaultRanges, jsTokRange{start: exprStart, end: i})
			}
		}
		return names, defaultRanges, closeIdx + 1
	}
	return nil, nil, idx
}

func (a *jsAnalyzer) parseParamList(openParenIdx int) (names []jsBoundName, defaultRanges []jsTokRange, closeIdx int) {
	closeIdx = a.findMatch(openParenIdx)
	i := openParenIdx + 1
	for i < closeIdx {
		if a.toks[i].val == "," {
			i++
			continue
		}
		if a.toks[i].val == "..." {
			i++
		}
		subNames, subDefs, nxt := a.parsePattern(i, closeIdx)
		names = append(names, subNames...)
		defaultRanges = append(defaultRanges, subDefs...)
		if nxt <= i {
			i++
		} else {
			i = nxt
		}
		if i < closeIdx && a.toks[i].val == "=" {
			exprStart := i + 1
			i = a.findExprEnd(exprStart, true, closeIdx)
			defaultRanges = append(defaultRanges, jsTokRange{start: exprStart, end: i})
		}
		if i < closeIdx && a.toks[i].val != "," {
			i++
		}
	}
	return names, defaultRanges, closeIdx
}

func prevContinuesExpr(t jsToken) bool {
	if t.kind == jsTokPunct {
		switch t.val {
		case "}", "}$", ")", "]", "++", "--":
			return false
		default:
			return true
		}
	}
	if t.kind == jsTokIdent {
		switch t.val {
		case "return", "throw", "typeof", "void", "delete", "new", "in", "instanceof", "await", "yield", "of", "else", "case":
			return true
		}
	}
	return false
}

func curContinuesExpr(t jsToken) bool {
	if t.kind == jsTokPunct {
		switch t.val {
		case "?.", ".", "(", "[", "+", "-", "*", "/", "%", "**", "?", ":",
			"&&", "||", "??", "===", "!==", "==", "!=", "<", ">", "<=", ">=",
			"=", "+=", "-=", "*=", "/=", "??=", "&&=", "||=", "=>":
			return true
		}
	}
	if t.kind == jsTokIdent {
		return t.val == "in" || t.val == "instanceof"
	}
	return false
}

func (a *jsAnalyzer) findExprEnd(start int, stopAtComma bool, limit int) int {
	i := start
	bd, pd, sd := 0, 0, 0
	ternDepth := 0
	for i < limit {
		t := a.toks[i]
		v := t.val
		if bd == 0 && pd == 0 && sd == 0 {
			if v == ";" || v == ")" || v == "]" || v == "}" || v == "}$" {
				return i
			}
			if stopAtComma && v == "," {
				return i
			}
			if v == "?" {
				ternDepth++
				i++
				continue
			}
			if v == ":" {
				if ternDepth > 0 {
					ternDepth--
					i++
					continue
				}
				return i
			}
			if i > start && t.newlineBefore {
				if !prevContinuesExpr(a.toks[i-1]) && !curContinuesExpr(t) {
					return i
				}
			}
		}
		switch v {
		case "{", "${":
			bd++
		case "}", "}$":
			bd--
		case "(":
			pd++
		case ")":
			pd--
		case "[":
			sd++
		case "]":
			sd--
		}
		i++
	}
	return limit
}

func (a *jsAnalyzer) isArrowParamParen(openIdx int) bool {
	closeIdx := a.findMatch(openIdx)
	return closeIdx+1 < len(a.toks) && a.toks[closeIdx+1].val == "=>" && !a.toks[closeIdx+1].newlineBefore
}

func (a *jsAnalyzer) isObjectLiteralBrace(idx int) bool {
	if idx <= 0 {
		return false
	}
	prev := a.toks[idx-1]
	if prev.kind == jsTokPunct {
		switch prev.val {
		case "=", "(", "[", ",", ":", "?", "&&", "||", "??", "!", "+", "-", "*", "/", "%",
			"==", "===", "!=", "!==", "<", ">", "<=", ">=", "+=", "-=", "??=", "&&=", "||=", "...":
			return true
		case "=>", ")", "{", "}", ";":
			return false
		}
	}
	if prev.kind == jsTokIdent {
		switch prev.val {
		case "return", "throw", "yield", "await", "case", "of", "in":
			return true
		}
	}
	return false
}

func (a *jsAnalyzer) recordTopLex(d jsLexDecl) {
	if prev, ok := a.topLex[d.name]; ok {
		a.duplicates = append(a.duplicates, jsDuplicateDecl{
			name: d.name, kind: d.kind, file: d.file, line: d.line,
			prevKind: prev.kind, prevFile: prev.file, prevLine: prev.line,
		})
		return
	}
	if prev, ok := a.topVar[d.name]; ok {
		a.duplicates = append(a.duplicates, jsDuplicateDecl{
			name: d.name, kind: d.kind, file: d.file, line: d.line,
			prevKind: prev.kind, prevFile: prev.file, prevLine: prev.line,
		})
		return
	}
	if prev, ok := a.topCallables[d.name]; ok {
		a.duplicates = append(a.duplicates, jsDuplicateDecl{
			name: d.name, kind: d.kind, file: d.file, line: d.line,
			prevKind: "function", prevFile: prev.file, prevLine: prev.line,
		})
		return
	}
	a.topLex[d.name] = d
}

func (a *jsAnalyzer) collectTopLevelDecls() {
	n := len(a.toks)
	bd, pd, sd := 0, 0, 0
	for i := 0; i < n; i++ {
		t := a.toks[i]
		if bd == 0 && pd == 0 && sd == 0 && t.kind == jsTokIdent {
			switch t.val {
			case "let", "const", "var":
				kind := t.val
				declStart := i
				j := i + 1
				type declarator struct {
					bound     []jsBoundName
					initStart int
				}
				var decls []declarator
				for j < n {
					bound, _, nxt := a.parsePattern(j, n)
					if nxt <= j {
						j++
					} else {
						j = nxt
					}
					initStart := -1
					if j < n && a.toks[j].val == "=" {
						initStart = j + 1
						j = a.findExprEnd(j+1, true, n)
					}
					decls = append(decls, declarator{bound: bound, initStart: initStart})
					if j < n && a.toks[j].val == "," {
						j++
						continue
					}
					break
				}
				declEnd := j - 1
				if j < n && a.toks[j].val == ";" {
					declEnd = j
				}
				for _, dc := range decls {
					for _, b := range dc.bound {
						entry := jsLexDecl{
							name: b.name, kind: kind, file: t.file, fileIdx: t.fileIdx,
							line: b.line, declStart: declStart, declEnd: declEnd,
						}
						if kind == "var" {
							if prev, ok := a.topLex[b.name]; ok {
								a.duplicates = append(a.duplicates, jsDuplicateDecl{
									name: b.name, kind: "var", file: t.file, line: b.line,
									prevKind: prev.kind, prevFile: prev.file, prevLine: prev.line,
								})
							}
							if _, exists := a.topVar[b.name]; !exists {
								a.topVar[b.name] = entry
							}
						} else {
							a.recordTopLex(entry)
						}
					}
					// If a single binding is initialized directly to an arrow/function
					// expression (e.g. `const helper = () => ...`), also index it in
					// topCallables so transitive boot-call checks follow through it.
					if len(dc.bound) == 1 && dc.initStart >= 0 && dc.initStart < n {
						initTok := a.toks[dc.initStart]
						k := dc.initStart
						isAsync := false
						if initTok.kind == jsTokIdent && initTok.val == "async" && k+1 < n && !a.toks[k+1].newlineBefore {
							isAsync = true
							k++
						}
						isCallableInit := false
						if k < n && a.toks[k].val == "(" && a.isArrowParamParen(k) {
							isCallableInit = true
						} else if k+1 < n && a.toks[k].kind == jsTokIdent && a.toks[k+1].val == "=>" && !a.toks[k+1].newlineBefore {
							isCallableInit = true
						} else if k < n && a.toks[k].kind == jsTokIdent && a.toks[k].val == "function" {
							isCallableInit = true
						}
						if isCallableInit {
							name := dc.bound[0].name
							a.topArrowInitStart[k] = name
							if _, exists := a.topCallables[name]; !exists {
								a.topCallables[name] = jsCallableMeta{
									name: name, file: t.file, fileIdx: t.fileIdx,
									line: dc.bound[0].line, isAsync: isAsync, declIdx: k,
								}
							}
						}
					}
				}

			case "class":
				if i+1 < n && a.toks[i+1].kind == jsTokIdent {
					name := a.toks[i+1].val
					bIdx := i + 2
					for bIdx < n && a.toks[bIdx].val != "{" {
						bIdx++
					}
					closeIdx := i + 1
					if bIdx < n {
						closeIdx = a.findMatch(bIdx)
					}
					a.recordTopLex(jsLexDecl{
						name: name, kind: "class", file: t.file, fileIdx: t.fileIdx,
						line: a.toks[i+1].line, declStart: i, declEnd: closeIdx,
					})
				}

			case "function":
				isAsync := i > 0 && a.toks[i-1].kind == jsTokIdent && a.toks[i-1].val == "async" && !t.newlineBefore
				k := i + 1
				if k < n && a.toks[k].val == "*" {
					k++
				}
				if k+1 < n && a.toks[k].kind == jsTokIdent && a.toks[k+1].val == "(" {
					name := a.toks[k].val
					if prev, ok := a.topLex[name]; ok {
						a.duplicates = append(a.duplicates, jsDuplicateDecl{
							name: name, kind: "function", file: t.file, line: a.toks[k].line,
							prevKind: prev.kind, prevFile: prev.file, prevLine: prev.line,
						})
					}
					a.topCallables[name] = jsCallableMeta{
						name: name, file: t.file, fileIdx: t.fileIdx,
						line: a.toks[k].line, isAsync: isAsync, declIdx: i,
					}
				}
			}
		}

		switch t.val {
		case "{", "${":
			bd++
		case "}", "}$":
			bd--
		case "(":
			pd++
		case ")":
			pd--
		case "[":
			sd++
		case "]":
			sd--
		}
	}
}

func (a *jsAnalyzer) collectLocalBlockBindings(start, end int, includeVarDeep bool) map[string]struct{} {
	locals := make(map[string]struct{})
	for i := start; i < end; i++ {
		t := a.toks[i]
		if t.val == "{" || t.val == "${" {
			if !includeVarDeep {
				c := a.findMatch(i)
				if c > i {
					i = c
				}
				continue
			}
		}
		if t.val == "(" || t.val == "[" {
			c := a.findMatch(i)
			if c > i {
				i = c
			}
			continue
		}
		isProp := i > start && (a.toks[i-1].val == "." || a.toks[i-1].val == "?.")
		if isProp || t.kind != jsTokIdent {
			continue
		}
		switch t.val {
		case "let", "const", "var":
			if t.val == "var" && !includeVarDeep {
				continue
			}
			j := i + 1
			for j < end {
				bound, _, nxt := a.parsePattern(j, end)
				for _, b := range bound {
					locals[b.name] = struct{}{}
				}
				if nxt <= j {
					j++
				} else {
					j = nxt
				}
				if j < end && a.toks[j].val == "=" {
					j = a.findExprEnd(j+1, true, end)
				}
				if j < end && a.toks[j].val == "," {
					j++
					continue
				}
				break
			}
			if j-1 > i {
				i = j - 1
			}
		case "function":
			k := i + 1
			if k < end && a.toks[k].val == "*" {
				k++
			}
			if k < end && a.toks[k].kind == jsTokIdent {
				locals[a.toks[k].val] = struct{}{}
				k++
			}
			if k < end && a.toks[k].val == "(" {
				pc := a.findMatch(k)
				if pc+1 < end && a.toks[pc+1].val == "{" {
					bc := a.findMatch(pc + 1)
					if bc > i {
						i = bc
					}
				}
			}
		case "class":
			if i+1 < end && a.toks[i+1].kind == jsTokIdent {
				locals[a.toks[i+1].val] = struct{}{}
			}
		}
	}
	return locals
}

func (a *jsAnalyzer) isTopLevel(name string) bool {
	_, lex := a.topLex[name]
	_, v := a.topVar[name]
	_, fn := a.topCallables[name]
	return lex || v || fn
}

func (a *jsAnalyzer) ensureCallableSummary(name string) *jsCallableSummary {
	s, ok := a.callableSummaries[name]
	if !ok {
		s = &jsCallableSummary{directCalls: make(map[string]struct{})}
		a.callableSummaries[name] = s
	}
	return s
}

func isShadowed(scopes []map[string]struct{}, name string) bool {
	for i := len(scopes) - 1; i >= 0; i-- {
		if _, ok := scopes[i][name]; ok {
			return true
		}
	}
	return false
}

func (a *jsAnalyzer) walkRange(start, end int, scopes []map[string]struct{}, ctx jsWalkCtx) {
	if start >= end {
		return
	}
	ternStack := []int{0}
	i := start
	for i < end {
		t := a.toks[i]

		// Async top-level callable yields at its first synchronous `await`.
		if t.kind == jsTokIdent && t.val == "await" && ctx.activeCallable != "" && !ctx.inDeferred {
			if meta, ok := a.topCallables[ctx.activeCallable]; ok && meta.isAsync {
				ctx.seenAwait = true
			}
			i++
			continue
		}

		isProp := i > start && (a.toks[i-1].val == "." || a.toks[i-1].val == "?.")

		// 1. Variable declaration: let / const / var
		if t.kind == jsTokIdent && !isProp && (t.val == "let" || t.val == "const" || t.val == "var") {
			j := i + 1
			for j < end {
				_, defRanges, nxt := a.parsePattern(j, end)
				for _, dr := range defRanges {
					a.walkRange(dr.start, dr.end, scopes, ctx)
				}
				if nxt <= j {
					j++
				} else {
					j = nxt
				}
				if j < end && a.toks[j].val == "=" {
					initEnd := a.findExprEnd(j+1, true, end)
					a.walkRange(j+1, initEnd, scopes, ctx)
					if initEnd > j {
						j = initEnd
					} else {
						j++
					}
				}
				if j < end && a.toks[j].val == "," {
					j++
					continue
				}
				break
			}
			if j <= i {
				i++
			} else {
				i = j
			}
			continue
		}

		// 2. Function declaration / expression
		if t.kind == jsTokIdent && !isProp && t.val == "function" {
			k := i + 1
			if k < end && a.toks[k].val == "*" {
				k++
			}
			fnName := ""
			if k < end && a.toks[k].kind == jsTokIdent {
				fnName = a.toks[k].val
				k++
			}
			if k < end && a.toks[k].val == "(" {
				params, defRanges, pClose := a.parseParamList(k)
				bodyOpen := pClose + 1
				if bodyOpen < end && a.toks[bodyOpen].val == "{" {
					bodyClose := a.findMatch(bodyOpen)
					if bodyClose >= end {
						bodyClose = end - 1
					}
					topCallableName := ""
					if ctx.inTopLevel {
						if fnName != "" {
							if meta, ok := a.topCallables[fnName]; ok && meta.declIdx == i {
								topCallableName = fnName
							}
						}
						if topCallableName == "" {
							if mapped, ok := a.topArrowInitStart[i]; ok {
								topCallableName = mapped
							}
						}
					}
					isIIFE := (bodyClose+1 < len(a.toks) && a.toks[bodyClose+1].val == "(") ||
						(i > start && a.toks[i-1].val == "(" && bodyClose+2 < len(a.toks) && a.toks[bodyClose+1].val == ")" && a.toks[bodyClose+2].val == "(")

					fnScope := a.collectLocalBlockBindings(bodyOpen+1, bodyClose, true)
					if fnName != "" && topCallableName == "" {
						fnScope[fnName] = struct{}{}
					}
					for _, p := range params {
						fnScope[p.name] = struct{}{}
					}

					var subCtx jsWalkCtx
					switch {
					case topCallableName != "":
						a.ensureCallableSummary(topCallableName)
						subCtx = jsWalkCtx{inTopLevel: false, activeCallable: topCallableName, inDeferred: false}
					case isIIFE:
						subCtx = ctx
					default:
						subCtx = jsWalkCtx{inTopLevel: false, activeCallable: ctx.activeCallable, inDeferred: true, seenAwait: ctx.seenAwait}
					}

					nextScopes := append(scopes, fnScope)
					for _, dr := range defRanges {
						a.walkRange(dr.start, dr.end, nextScopes, subCtx)
					}
					a.walkRange(bodyOpen+1, bodyClose, nextScopes, subCtx)
					i = bodyClose + 1
					continue
				}
			}
		}

		// 3. Class declaration / expression
		if t.kind == jsTokIdent && !isProp && t.val == "class" {
			k := i + 1
			clsName := ""
			if k < end && a.toks[k].kind == jsTokIdent && a.toks[k].val != "extends" {
				clsName = a.toks[k].val
				k++
			}
			if k < end && a.toks[k].kind == jsTokIdent && a.toks[k].val == "extends" {
				extStart := k + 1
				for k < end && a.toks[k].val != "{" {
					k++
				}
				a.walkRange(extStart, k, scopes, ctx)
			}
			if k < end && a.toks[k].val == "{" {
				closeIdx := a.findMatch(k)
				if closeIdx >= end {
					closeIdx = end - 1
				}
				clsScope := make(map[string]struct{})
				if clsName != "" && !ctx.inTopLevel {
					clsScope[clsName] = struct{}{}
				}
				clsScopes := append(scopes, clsScope)
				m := k + 1
				for m < closeIdx {
					if a.toks[m].val == "(" {
						params, defRanges, pClose := a.parseParamList(m)
						if pClose+1 < closeIdx && a.toks[pClose+1].val == "{" {
							bOpen := pClose + 1
							bClose := a.findMatch(bOpen)
							if bClose >= closeIdx {
								bClose = closeIdx - 1
							}
							mScope := a.collectLocalBlockBindings(bOpen+1, bClose, true)
							for _, p := range params {
								mScope[p.name] = struct{}{}
							}
							mCtx := jsWalkCtx{inTopLevel: false, activeCallable: ctx.activeCallable, inDeferred: true, seenAwait: ctx.seenAwait}
							mScopes := append(clsScopes, mScope)
							for _, dr := range defRanges {
								a.walkRange(dr.start, dr.end, mScopes, mCtx)
							}
							a.walkRange(bOpen+1, bClose, mScopes, mCtx)
							m = bClose + 1
							continue
						}
					}
					m++
				}
				i = closeIdx + 1
				continue
			}
		}

		// 4. Parenthesized arrow function: (params) => ...
		if t.val == "(" && a.isArrowParamParen(i) {
			params, defRanges, pClose := a.parseParamList(i)
			bodyStart := pClose + 2
			isAsyncArrow := i > start && a.toks[i-1].kind == jsTokIdent && a.toks[i-1].val == "async" && !t.newlineBefore
			isBlock := bodyStart < end && a.toks[bodyStart].val == "{"
			var bodyEnd int
			if isBlock {
				bodyEnd = a.findMatch(bodyStart)
				if bodyEnd >= end {
					bodyEnd = end - 1
				}
			} else {
				bodyEnd = a.findExprEnd(bodyStart, true, end)
			}
			afterBody := bodyEnd
			if isBlock {
				afterBody = bodyEnd + 1
			}
			isIIFE := i > start && a.toks[i-1].val == "(" && afterBody+1 < len(a.toks) && a.toks[afterBody].val == ")" && a.toks[afterBody+1].val == "("

			topCallableName := ""
			if ctx.inTopLevel {
				if mapped, ok := a.topArrowInitStart[i]; ok {
					topCallableName = mapped
				}
			}

			aScope := make(map[string]struct{})
			if isBlock {
				aScope = a.collectLocalBlockBindings(bodyStart+1, bodyEnd, true)
			}
			for _, p := range params {
				aScope[p.name] = struct{}{}
			}

			var subCtx jsWalkCtx
			switch {
			case topCallableName != "":
				a.ensureCallableSummary(topCallableName)
				subCtx = jsWalkCtx{inTopLevel: false, activeCallable: topCallableName, inDeferred: false}
			case isIIFE && !isAsyncArrow:
				subCtx = ctx
			default:
				subCtx = jsWalkCtx{inTopLevel: false, activeCallable: ctx.activeCallable, inDeferred: true, seenAwait: ctx.seenAwait}
			}

			nextScopes := append(scopes, aScope)
			for _, dr := range defRanges {
				a.walkRange(dr.start, dr.end, nextScopes, subCtx)
			}
			if isBlock {
				a.walkRange(bodyStart+1, bodyEnd, nextScopes, subCtx)
				i = bodyEnd + 1
			} else {
				a.walkRange(bodyStart, bodyEnd, nextScopes, subCtx)
				if bodyEnd > i {
					i = bodyEnd
				} else {
					i++
				}
			}
			continue
		}

		// 5. Single-param arrow function: ident => ...
		if t.kind == jsTokIdent && !isProp && i+1 < end && a.toks[i+1].val == "=>" && !a.toks[i+1].newlineBefore {
			bodyStart := i + 2
			isBlock := bodyStart < end && a.toks[bodyStart].val == "{"
			var bodyEnd int
			if isBlock {
				bodyEnd = a.findMatch(bodyStart)
				if bodyEnd >= end {
					bodyEnd = end - 1
				}
			} else {
				bodyEnd = a.findExprEnd(bodyStart, true, end)
			}
			topCallableName := ""
			if ctx.inTopLevel {
				if mapped, ok := a.topArrowInitStart[i]; ok {
					topCallableName = mapped
				}
			}

			aScope := map[string]struct{}{t.val: {}}
			if isBlock {
				for k := range a.collectLocalBlockBindings(bodyStart+1, bodyEnd, true) {
					aScope[k] = struct{}{}
				}
			}
			var subCtx jsWalkCtx
			if topCallableName != "" {
				a.ensureCallableSummary(topCallableName)
				subCtx = jsWalkCtx{inTopLevel: false, activeCallable: topCallableName, inDeferred: false}
			} else {
				subCtx = jsWalkCtx{inTopLevel: false, activeCallable: ctx.activeCallable, inDeferred: true, seenAwait: ctx.seenAwait}
			}

			nextScopes := append(scopes, aScope)
			if isBlock {
				a.walkRange(bodyStart+1, bodyEnd, nextScopes, subCtx)
				i = bodyEnd + 1
			} else {
				a.walkRange(bodyStart, bodyEnd, nextScopes, subCtx)
				if bodyEnd > i {
					i = bodyEnd
				} else {
					i++
				}
			}
			continue
		}

		// 6. for (...) { ... } — header let/const scopes over both header and body
		if t.kind == jsTokIdent && !isProp && t.val == "for" {
			k := i + 1
			if k < end && a.toks[k].kind == jsTokIdent && a.toks[k].val == "await" {
				k++
			}
			if k < end && a.toks[k].val == "(" {
				pClose := a.findMatch(k)
				if pClose >= end {
					pClose = end - 1
				}
				loopScope := make(map[string]struct{})
				if k+1 < pClose && (a.toks[k+1].val == "let" || a.toks[k+1].val == "const") {
					j := k + 2
					for j < pClose {
						bound, _, nxt := a.parsePattern(j, pClose)
						for _, b := range bound {
							loopScope[b.name] = struct{}{}
						}
						if nxt <= j {
							j++
						} else {
							j = nxt
						}
						if j < pClose && a.toks[j].val == "=" {
							j = a.findExprEnd(j+1, true, pClose)
						}
						if j < pClose && a.toks[j].val == "," {
							j++
							continue
						}
						break
					}
				}
				loopScopes := append(scopes, loopScope)
				a.walkRange(k+1, pClose, loopScopes, ctx)
				if pClose+1 < end && a.toks[pClose+1].val == "{" {
					bClose := a.findMatch(pClose + 1)
					if bClose >= end {
						bClose = end - 1
					}
					blkScope := a.collectLocalBlockBindings(pClose+2, bClose, false)
					a.walkRange(pClose+2, bClose, append(loopScopes, blkScope), ctx)
					i = bClose + 1
					continue
				}
				sEnd := a.findExprEnd(pClose+1, false, end)
				if sEnd > pClose+1 {
					a.walkRange(pClose+1, sEnd, loopScopes, ctx)
					i = sEnd
				} else {
					i = pClose + 1
				}
				continue
			}
		}

		// 7. catch (err) { ... }
		if t.kind == jsTokIdent && !isProp && t.val == "catch" {
			k := i + 1
			catchScope := make(map[string]struct{})
			if k < end && a.toks[k].val == "(" {
				params, _, pClose := a.parseParamList(k)
				for _, p := range params {
					catchScope[p.name] = struct{}{}
				}
				k = pClose + 1
			}
			if k < end && a.toks[k].val == "{" {
				bClose := a.findMatch(k)
				if bClose >= end {
					bClose = end - 1
				}
				for name := range a.collectLocalBlockBindings(k+1, bClose, false) {
					catchScope[name] = struct{}{}
				}
				a.walkRange(k+1, bClose, append(scopes, catchScope), ctx)
				i = bClose + 1
				continue
			}
		}

		// 8. Object literal vs statement block `{ ... }`
		if t.val == "{" {
			closeIdx := a.findMatch(i)
			if closeIdx >= end {
				closeIdx = end - 1
			}
			if a.isObjectLiteralBrace(i) {
				m := i + 1
				for m < closeIdx {
					if a.toks[m].val == "," {
						m++
						continue
					}
					if a.toks[m].val == "..." {
						valEnd := a.findExprEnd(m+1, true, closeIdx)
						a.walkRange(m+1, valEnd, scopes, ctx)
						if valEnd > m {
							m = valEnd
						} else {
							m++
						}
						continue
					}
					k := m
					if a.toks[k].kind == jsTokIdent && (a.toks[k].val == "async" || a.toks[k].val == "get" || a.toks[k].val == "set") &&
						k+1 < closeIdx && a.toks[k+1].val != ":" && a.toks[k+1].val != "," && a.toks[k+1].val != "}" && a.toks[k+1].val != "(" {
						k++
					}
					if k < closeIdx && a.toks[k].val == "*" {
						k++
					}
					if k < closeIdx && a.toks[k].val == "[" {
						c := a.findMatch(k)
						if c > k && c < closeIdx {
							a.walkRange(k+1, c, scopes, ctx)
							k = c + 1
						} else {
							m++
							continue
						}
					} else if k+1 < closeIdx && a.toks[k+1].val == ":" {
						valEnd := a.findExprEnd(k+2, true, closeIdx)
						a.walkRange(k+2, valEnd, scopes, ctx)
						if valEnd > k+1 {
							m = valEnd
						} else {
							m = k + 2
						}
						continue
					} else if k+1 < closeIdx && a.toks[k+1].val == "(" {
						k++
					} else {
						// Shorthand property `{ foo }` -> `foo` IS a reference.
						valEnd := a.findExprEnd(m, true, closeIdx)
						if valEnd > m {
							a.walkRange(m, valEnd, scopes, ctx)
							m = valEnd
						} else {
							m++
						}
						continue
					}
					if k < closeIdx && a.toks[k].val == ":" {
						valEnd := a.findExprEnd(k+1, true, closeIdx)
						a.walkRange(k+1, valEnd, scopes, ctx)
						if valEnd > k {
							m = valEnd
						} else {
							m = k + 1
						}
					} else if k < closeIdx && a.toks[k].val == "(" {
						params, defRanges, pClose := a.parseParamList(k)
						bOpen := pClose + 1
						if bOpen < closeIdx && a.toks[bOpen].val == "{" {
							bClose := a.findMatch(bOpen)
							if bClose >= closeIdx {
								bClose = closeIdx - 1
							}
							mScope := a.collectLocalBlockBindings(bOpen+1, bClose, true)
							for _, p := range params {
								mScope[p.name] = struct{}{}
							}
							mCtx := jsWalkCtx{inTopLevel: false, activeCallable: ctx.activeCallable, inDeferred: true, seenAwait: ctx.seenAwait}
							mScopes := append(scopes, mScope)
							for _, dr := range defRanges {
								a.walkRange(dr.start, dr.end, mScopes, mCtx)
							}
							a.walkRange(bOpen+1, bClose, mScopes, mCtx)
							m = bClose + 1
						} else if pClose+1 > m {
							m = pClose + 1
						} else {
							m++
						}
					} else {
						m++
					}
				}
				i = closeIdx + 1
				continue
			}

			blkScope := a.collectLocalBlockBindings(i+1, closeIdx, false)
			a.walkRange(i+1, closeIdx, append(scopes, blkScope), ctx)
			i = closeIdx + 1
			continue
		}

		// Track ternary nesting depth for label disambiguation.
		switch t.val {
		case "(", "[", "${":
			ternStack = append(ternStack, 0)
		case ")", "]", "}$":
			if len(ternStack) > 1 {
				ternStack = ternStack[:len(ternStack)-1]
			}
		case "?":
			ternStack[len(ternStack)-1]++
		case ":":
			if ternStack[len(ternStack)-1] > 0 {
				ternStack[len(ternStack)-1]--
			}
		}

		// 9. Identifier reference check
		if t.kind == jsTokIdent && !isProp {
			isLabel := i+1 < end && a.toks[i+1].val == ":" && ternStack[len(ternStack)-1] == 0 &&
				(i == start || a.toks[i-1].val == ";" || a.toks[i-1].val == "{" || a.toks[i-1].val == "}" || t.newlineBefore)
			if !isLabel && !isShadowed(scopes, t.val) {
				if decl, ok := a.topLex[t.val]; ok {
					if t.fileIdx < decl.fileIdx {
						a.crossFileFwdRefs = append(a.crossFileFwdRefs, jsForwardRef{
							refFile: t.file, refFileIdx: t.fileIdx, refLine: t.line, refTok: i,
							name: t.val, declKind: decl.kind, declFile: decl.file, declFileIdx: decl.fileIdx, declLine: decl.line,
							eager: ctx.inTopLevel,
						})
					}
					if ctx.inTopLevel && i <= decl.declEnd {
						a.topEagerFwdRefs = append(a.topEagerFwdRefs, jsForwardRef{
							refFile: t.file, refFileIdx: t.fileIdx, refLine: t.line, refTok: i,
							name: t.val, declKind: decl.kind, declFile: decl.file, declFileIdx: decl.fileIdx, declLine: decl.line,
							eager: true,
						})
					}
					if ctx.activeCallable != "" && !ctx.inDeferred && !ctx.seenAwait {
						s := a.ensureCallableSummary(ctx.activeCallable)
						s.directRefs = append(s.directRefs, jsFuncRef{
							name: t.val, tokIdx: i, line: t.line, file: t.file, fileIdx: t.fileIdx,
						})
					}
				}
				if !a.isTopLevel(t.val) {
					if _, seen := a.freeRefs[t.val]; !seen {
						a.freeRefs[t.val] = fmt.Sprintf("%s:%d", t.file, t.line)
					}
				}
				if _, isCallable := a.topCallables[t.val]; isCallable {
					isCall := (i+1 < end && a.toks[i+1].val == "(") ||
						(i+2 < end && a.toks[i+1].val == "?." && a.toks[i+2].val == "(")
					if isCall {
						if ctx.inTopLevel {
							a.topEagerCalls = append(a.topEagerCalls, jsTopCall{
								fnName: t.val, file: t.file, fileIdx: t.fileIdx, line: t.line, tokIdx: i,
							})
						} else if ctx.activeCallable != "" && !ctx.inDeferred && !ctx.seenAwait {
							s := a.ensureCallableSummary(ctx.activeCallable)
							s.directCalls[t.val] = struct{}{}
						}
					}
				}
			}
		}

		i++
	}
}

func (a *jsAnalyzer) computeBootCallHazards() []jsBootCallHazard {
	var hazards []jsBootCallHazard
	seen := make(map[string]struct{})
	for _, call := range a.topEagerCalls {
		visited := map[string]bool{call.fnName: true}
		type node struct {
			fn   string
			path []string
		}
		queue := []node{{fn: call.fnName, path: []string{call.fnName}}}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			sum := a.callableSummaries[cur.fn]
			if sum == nil {
				continue
			}
			for _, ref := range sum.directRefs {
				decl, ok := a.topLex[ref.name]
				if !ok || decl.declEnd < call.tokIdx {
					continue
				}
				dedupKey := fmt.Sprintf("%s:%d|%s|%s", call.file, call.line, call.fnName, ref.name)
				if _, dup := seen[dedupKey]; dup {
					continue
				}
				seen[dedupKey] = struct{}{}
				pathCopy := append([]string(nil), cur.path...)
				hazards = append(hazards, jsBootCallHazard{
					callFile: call.file,
					callLine: call.line,
					callFn:   call.fnName,
					path:     pathCopy,
					refFile:  ref.file,
					refLine:  ref.line,
					symbol:   ref.name,
					declKind: decl.kind,
					declFile: decl.file,
					declLine: decl.line,
				})
			}
			nextNames := make([]string, 0, len(sum.directCalls))
			for nextFn := range sum.directCalls {
				if !visited[nextFn] {
					visited[nextFn] = true
					nextNames = append(nextNames, nextFn)
				}
			}
			sort.Strings(nextNames)
			for _, nextFn := range nextNames {
				nextPath := append(append([]string(nil), cur.path...), nextFn)
				queue = append(queue, node{fn: nextFn, path: nextPath})
			}
		}
	}
	return hazards
}

func loadAppJSAnalysis(t *testing.T) *jsBundleAnalysis {
	t.Helper()
	return analyzeJSFiles(t, AppJSFiles)
}

func analyzeJSFiles(t *testing.T, files []string) *jsBundleAnalysis {
	t.Helper()
	modules := make([]jsModuleSource, 0, len(files))
	for _, rel := range files {
		data, err := fs.ReadFile(rawFS, rel)
		if err != nil {
			t.Fatalf("fs.ReadFile(rawFS, %q): %v", rel, err)
		}
		modules = append(modules, jsModuleSource{name: rel, src: data})
	}
	analysis, err := analyzeJSBundle(modules)
	if err != nil {
		t.Fatalf("analyzeJSBundle(%s, …): %v", files[0], err)
	}
	return analysis
}

// knownBootCallSitesWithLateRefs lists the ONLY synchronous top-level boot
// call sites whose static transitive call graph mentions later-declared
// let/const bindings behind runtime-false boot guards (e.g. view !== "calico"
// or empty initial worker lists). Introducing ANY new top-level boot call that
// reaches a late let/const/class fails TestAppJSStaticTDZGuard immediately.
var knownBootCallSitesWithLateRefs = map[string]bool{
	"js/01-auth-state-notify.js|syncAnimPowerState":          true,
	"js/15-drawer-shell-sidebar-dock.js|setSideCollapsed":    true,
	"js/15-drawer-shell-sidebar-dock.js|syncSideOverlayMode": true,
}

// knownAuditedBootCallLateSymbols locks the exact transitive late let/const
// set for the two focused boot call sites (including setSideCollapsed, the
// exact #t16694 white-screen call site). Any newly added late let/const
// reachable from either call site (such as moving NOTES_WIDE_MIN down or
// turning currentColW back into a late const arrow) fails immediately.
var knownAuditedBootCallLateSymbols = map[string]map[string]bool{
	"js/01-auth-state-notify.js|syncAnimPowerState": {
		"SUPER_ANIM_MAX_KEYS":  true,
		"_agentByNameCache":    true,
		"_chatEntriesCache":    true,
		"_workerLookupCache":   true,
		"anchorWin":            true,
		"entryIdNum":           true,
		"isActiveWorker":       true,
		"older":                true,
		"promotedPendingKeys":  true,
		"stickyRenderedQuotes": true,
		"superAnimatedKeys":    true,
		"workerBusy":           true,
		"workerStatus":         true,
	},
	"js/15-drawer-shell-sidebar-dock.js|setSideCollapsed": {
		"_calicoShiftCur": true,
		"_lastCalicoTopH": true,
		"_lastThreadW":    true,
		"htmlCardFrames":  true,
		"notesPane":       true,
		"setThreadW":      true,
		"setWorkerW":      true,
		"tdDrawer":        true,
		"tdWidenBtn":      true,
		"wdDrawer":        true,
		"wdMpWiden":       true,
		"wdMpWidenLabel":  true,
		"wdWidenBtn":      true,
	},
}

// knownCrossFileLexicalForwardRefs is the frozen baseline of deferred
// cross-file forward references (`refFile -> declFile : symbol`) where an
// earlier module in AppJSFiles references a top-level let/const/class declared
// in a later module.
//
// Policy:
//   - Direct top-level eager forward references: 0 allowed (always fail).
//   - New cross-file forward references not listed here: forbidden (fail).
//   - Removing entries over time as modules are cleaned up: encouraged.
var knownCrossFileLexicalForwardRefs = map[string]bool{
	"js/00-core-api-pickers.js -> js/00a-session-store.js : localState":                          true,
	"js/00-core-api-pickers.js -> js/00a-session-store.js : state":                               true,
	"js/00-core-api-pickers.js -> js/01-auth-state-notify.js : sup":                              true,
	"js/00-core-api-pickers.js -> js/01-auth-state-notify.js : view":                             true,
	"js/00-core-api-pickers.js -> js/03-calico-header.js : superSig":                             true,
	"js/00-core-api-pickers.js -> js/04-calico-chat.js : stickyRenderedQuotes":                   true,
	"js/00-core-api-pickers.js -> js/04d-calico-chat-paging.js : _lastRenderedSuperEntries":      true,
	"js/00-core-api-pickers.js -> js/04d-calico-chat-paging.js : older":                          true,
	"js/00-core-api-pickers.js -> js/04d-calico-chat-paging.js : olderMore":                      true,
	"js/00-core-api-pickers.js -> js/05b-calico-chat-render.js : superBodyKey":                   true,
	"js/00-core-api-pickers.js -> js/07b-integrations.js : intModal":                             true,
	"js/00-core-api-pickers.js -> js/07b-integrations.js : intModalDraft":                        true,
	"js/00-core-api-pickers.js -> js/07b-integrations.js : intModalKind":                         true,
	"js/00-core-api-pickers.js -> js/11c-devices-updates.js : updateFlow":                        true,
	"js/01-auth-state-notify.js -> js/02-sidebar-routing.js : booted":                            true,
	"js/01-auth-state-notify.js -> js/02-sidebar-routing.js : isCalicoOwned":                     true,
	"js/01-auth-state-notify.js -> js/02-sidebar-routing.js : scrollByRoute":                     true,
	"js/01-auth-state-notify.js -> js/04-calico-chat.js : activeThreadRoot":                      true,
	"js/01-auth-state-notify.js -> js/04-calico-chat.js : isHiddenSuperEntry":                    true,
	"js/01-auth-state-notify.js -> js/04-calico-chat.js : isSubstantiveUnread":                   true,
	"js/01-auth-state-notify.js -> js/04b-calico-chat-receipts.js : setInlineDraft":              true,
	"js/01-auth-state-notify.js -> js/04d-calico-chat-paging.js : ANCHOR_WIN_MAX":                true,
	"js/01-auth-state-notify.js -> js/04d-calico-chat-paging.js : ANCHOR_WIN_TRIM_TARGET":        true,
	"js/01-auth-state-notify.js -> js/04d-calico-chat-paging.js : anchorWin":                     true,
	"js/01-auth-state-notify.js -> js/04d-calico-chat-paging.js : canLoadOlder":                  true,
	"js/01-auth-state-notify.js -> js/04d-calico-chat-paging.js : older":                         true,
	"js/01-auth-state-notify.js -> js/04d-calico-chat-paging.js : olderBusy":                     true,
	"js/01-auth-state-notify.js -> js/04d-calico-chat-paging.js : olderMore":                     true,
	"js/01-auth-state-notify.js -> js/05c-calico-chat-motion.js : superWorkingTurnActive":        true,
	"js/01-auth-state-notify.js -> js/06-calico-asks-compose.js : replyTo":                       true,
	"js/01-auth-state-notify.js -> js/06-calico-asks-compose.js : setReply":                      true,
	"js/01-auth-state-notify.js -> js/07a-automation.js : autoTab":                               true,
	"js/01-auth-state-notify.js -> js/07a-automation.js : autoTimer":                             true,
	"js/01-auth-state-notify.js -> js/07a-automation.js : intPayload":                            true,
	"js/01-auth-state-notify.js -> js/07b-integrations.js : intModal":                            true,
	"js/01-auth-state-notify.js -> js/07b-integrations.js : intModalDraft":                       true,
	"js/01-auth-state-notify.js -> js/07b-integrations.js : intModalKind":                        true,
	"js/01-auth-state-notify.js -> js/11a-ext-history.js : extTimer":                             true,
	"js/01-auth-state-notify.js -> js/11b-prefs-ui.js : prefs":                                   true,
	"js/01-auth-state-notify.js -> js/11c-devices-updates.js : devTimer":                         true,
	"js/01-auth-state-notify.js -> js/12-agent-view.js : stream":                                 true,
	"js/01-auth-state-notify.js -> js/16-notebook.js : thPopList":                                true,
	"js/01-auth-state-notify.js -> js/17-thread-drawer.js : tdDrawer":                            true,
	"js/01-auth-state-notify.js -> js/18a-worker-drawer-stub.js : wdStream":                      true,
	"js/01-auth-state-notify.js -> js/20-input-menus-boot.js : plainLine":                        true,
	"js/02-sidebar-routing.js -> js/03-calico-header.js : chpOpen":                               true,
	"js/02-sidebar-routing.js -> js/04-calico-chat.js : activeThreadAnchor":                      true,
	"js/02-sidebar-routing.js -> js/04-calico-chat.js : activeThreadRoot":                        true,
	"js/02-sidebar-routing.js -> js/04-calico-chat.js : pendingOpenThread":                       true,
	"js/02-sidebar-routing.js -> js/04-calico-chat.js : pendingOpenWorker":                       true,
	"js/02-sidebar-routing.js -> js/04-calico-chat.js : routerQueued":                            true,
	"js/02-sidebar-routing.js -> js/04b-calico-chat-receipts.js : openInlineDecisionId":          true,
	"js/02-sidebar-routing.js -> js/04d-calico-chat-paging.js : anchorWin":                       true,
	"js/02-sidebar-routing.js -> js/04d-calico-chat-paging.js : dismissedLocal":                  true,
	"js/02-sidebar-routing.js -> js/04d-calico-chat-paging.js : flashEntry":                      true,
	"js/02-sidebar-routing.js -> js/04d-calico-chat-paging.js : olderShowRow":                    true,
	"js/02-sidebar-routing.js -> js/04d-calico-chat-paging.js : pickedReplyOpts":                 true,
	"js/02-sidebar-routing.js -> js/05a-calico-search.js : closeSuperSearchFn":                   true,
	"js/02-sidebar-routing.js -> js/05a-calico-search.js : superSearchOpen":                      true,
	"js/02-sidebar-routing.js -> js/05b-calico-chat-render.js : superBodyKey":                    true,
	"js/02-sidebar-routing.js -> js/05c-calico-chat-motion.js : isDesktopThreadSideBySide":       true,
	"js/02-sidebar-routing.js -> js/06-calico-asks-compose.js : isSuperComposerEmpty":            true,
	"js/02-sidebar-routing.js -> js/06-calico-asks-compose.js : replyTo":                         true,
	"js/02-sidebar-routing.js -> js/06-calico-asks-compose.js : setReply":                        true,
	"js/02-sidebar-routing.js -> js/07a-automation.js : autoTab":                                 true,
	"js/02-sidebar-routing.js -> js/07a-automation.js : autoTimer":                               true,
	"js/02-sidebar-routing.js -> js/11a-ext-history.js : extCur":                                 true,
	"js/02-sidebar-routing.js -> js/11a-ext-history.js : hist":                                   true,
	"js/02-sidebar-routing.js -> js/11a-ext-history.js : liveRevealTarget":                       true,
	"js/02-sidebar-routing.js -> js/11a-ext-history.js : workerHist":                             true,
	"js/02-sidebar-routing.js -> js/11b-prefs-ui.js : prefsTab":                                  true,
	"js/02-sidebar-routing.js -> js/11c-devices-updates.js : devTimer":                           true,
	"js/02-sidebar-routing.js -> js/12-agent-view.js : curMode":                                  true,
	"js/02-sidebar-routing.js -> js/12-agent-view.js : detailPeekMode":                           true,
	"js/02-sidebar-routing.js -> js/12-agent-view.js : term":                                     true,
	"js/02-sidebar-routing.js -> js/12b-agent-chat-stream.js : SKELETON":                         true,
	"js/02-sidebar-routing.js -> js/12b-agent-chat-stream.js : scroller":                         true,
	"js/02-sidebar-routing.js -> js/12b-agent-chat-stream.js : threadCache":                      true,
	"js/02-sidebar-routing.js -> js/15-drawer-shell-sidebar-dock.js : activeWorkerKey":           true,
	"js/02-sidebar-routing.js -> js/15-drawer-shell-sidebar-dock.js : isDesktopDrawerViewport":   true,
	"js/02-sidebar-routing.js -> js/15-drawer-shell-sidebar-dock.js : isLayoutGliding":           true,
	"js/02-sidebar-routing.js -> js/16-notebook.js : _lastCalicoTopH":                            true,
	"js/03-calico-header.js -> js/05a-calico-search.js : closeSuperSearchFn":                     true,
	"js/03-calico-header.js -> js/05a-calico-search.js : superSearchOpen":                        true,
	"js/03-calico-header.js -> js/06-calico-onboarding.js : onb":                                 true,
	"js/03-calico-header.js -> js/07a-automation.js : autoCache":                                 true,
	"js/03-calico-header.js -> js/11c-devices-updates.js : updateFlow":                           true,
	"js/03-calico-header.js -> js/11c-devices-updates.js : versionInfo":                          true,
	"js/04-calico-chat.js -> js/04c-calico-chat-threads.js : WORKER_TOPIC_PREFIX_RE":             true,
	"js/04-calico-chat.js -> js/17-thread-drawer.js : escRegex":                                  true,
	"js/04b-calico-chat-receipts.js -> js/04d-calico-chat-paging.js : dismissedLocal":            true,
	"js/04b-calico-chat-receipts.js -> js/04d-calico-chat-paging.js : pickedReplyOpts":           true,
	"js/04b-calico-chat-receipts.js -> js/06-calico-asks-compose.js : replyTo":                   true,
	"js/04b-calico-chat-receipts.js -> js/14-files-lightbox.js : ARCHIVE_EXT":                    true,
	"js/04b-calico-chat-receipts.js -> js/14-files-lightbox.js : AUDIO_EXT":                      true,
	"js/04b-calico-chat-receipts.js -> js/14-files-lightbox.js : CODE_EXT":                       true,
	"js/04b-calico-chat-receipts.js -> js/14-files-lightbox.js : DOC_EXT":                        true,
	"js/04b-calico-chat-receipts.js -> js/14-files-lightbox.js : IMG_EXT":                        true,
	"js/04b-calico-chat-receipts.js -> js/14-files-lightbox.js : SHEET_EXT":                      true,
	"js/04b-calico-chat-receipts.js -> js/14-files-lightbox.js : VIDEO_EXT":                      true,
	"js/04b-calico-chat-receipts.js -> js/14-files-lightbox.js : decodedThumbs":                  true,
	"js/04b-calico-chat-receipts.js -> js/14-files-lightbox.js : fvCur":                          true,
	"js/04b-calico-chat-receipts.js -> js/14-files-lightbox.js : thumbDims":                      true,
	"js/04b-calico-chat-receipts.js -> js/14-files-lightbox.js : thumbImgAttrs":                  true,
	"js/04b-calico-chat-receipts.js -> js/14-files-lightbox.js : thumbs":                         true,
	"js/04b-calico-chat-receipts.js -> js/19-markdown-visuals.js : ICON_RV_DRAWER":               true,
	"js/04b-calico-chat-receipts.js -> js/19-markdown-visuals.js : ICON_RV_NEWWIN":               true,
	"js/04b-calico-chat-receipts.js -> js/20-input-menus-boot.js : plainLine":                    true,
	"js/04b-calico-chat-receipts.js -> js/20-input-menus-boot.js : shortFileName":                true,
	"js/04c-calico-chat-threads.js -> js/04d-calico-chat-paging.js : dismissedLocal":             true,
	"js/04c-calico-chat-threads.js -> js/11a-ext-history.js : hist":                              true,
	"js/04c-calico-chat-threads.js -> js/17-thread-drawer.js : THREAD_IGNORED_WORKERS":           true,
	"js/04c-calico-chat-threads.js -> js/17-thread-drawer.js : escRegex":                         true,
	"js/04c-calico-chat-threads.js -> js/20-input-menus-boot.js : plainLine":                     true,
	"js/04d-calico-chat-paging.js -> js/05a-calico-search.js : superSearchOpen":                  true,
	"js/05a-calico-search.js -> js/20-input-menus-boot.js : isTabletTouchLockEligible":           true,
	"js/05a-calico-search.js -> js/20-input-menus-boot.js : lastBaseH":                           true,
	"js/05b-calico-chat-render.js -> js/14-files-lightbox.js : focusActBtn":                      true,
	"js/05b-calico-chat-render.js -> js/14-files-lightbox.js : pinActBtn":                        true,
	"js/06-calico-asks-compose.js -> js/11a-ext-history.js : ext":                                true,
	"js/06-calico-asks-compose.js -> js/11a-ext-history.js : extCur":                             true,
	"js/06-calico-asks-compose.js -> js/11a-ext-history.js : hist":                               true,
	"js/06-calico-asks-compose.js -> js/11b-prefs-ui.js : prefs":                                 true,
	"js/06-calico-asks-compose.js -> js/14-files-lightbox.js : thumbs":                           true,
	"js/06-calico-asks-compose.js -> js/15-drawer-shell-sidebar-dock.js : activeWorkerKey":       true,
	"js/06-calico-asks-compose.js -> js/20-input-menus-boot.js : fileChipSeq":                    true,
	"js/06-calico-asks-compose.js -> js/20-input-menus-boot.js : fileErrHint":                    true,
	"js/06-calico-asks-compose.js -> js/20-input-menus-boot.js : guessMime":                      true,
	"js/06-calico-asks-compose.js -> js/20-input-menus-boot.js : isImageFile":                    true,
	"js/06-calico-asks-compose.js -> js/20-input-menus-boot.js : isSyntheticClipImg":             true,
	"js/06-calico-asks-compose.js -> js/20-input-menus-boot.js : isUnpreviewableImage":           true,
	"js/06-calico-asks-compose.js -> js/20-input-menus-boot.js : plainLine":                      true,
	"js/06-calico-asks-compose.js -> js/20-input-menus-boot.js : shortFileName":                  true,
	"js/06-calico-asks-compose.js -> js/20-input-menus-boot.js : swapExtForMime":                 true,
	"js/06-calico-onboarding.js -> js/07a-automation.js : autoCache":                             true,
	"js/06-calico-onboarding.js -> js/07a-automation.js : autoTab":                               true,
	"js/06-calico-onboarding.js -> js/07a-automation.js : intPayload":                            true,
	"js/06-calico-onboarding.js -> js/10-inbox-timers-settings.js : recommendedBase":             true,
	"js/06-calico-onboarding.js -> js/11c-devices-updates.js : devAddr":                          true,
	"js/06-calico-onboarding.js -> js/11c-devices-updates.js : devPayload":                       true,
	"js/06-calico-onboarding.js -> js/11c-devices-updates.js : pairing":                          true,
	"js/06-super-render.js -> js/06-calico-asks-compose.js : replyTo":                            true,
	"js/06-super-render.js -> js/11a-ext-history.js : routerHist":                                true,
	"js/06-super-render.js -> js/11a-ext-history.js : workerHist":                                true,
	"js/06-super-render.js -> js/14-files-lightbox.js : VIDEO_EXT":                               true,
	"js/06-super-render.js -> js/14-files-lightbox.js : fvCur":                                   true,
	"js/06-super-render.js -> js/14-files-lightbox.js : mineActs":                                true,
	"js/06-super-render.js -> js/14-files-lightbox.js : msgActs":                                 true,
	"js/06-super-render.js -> js/17-thread-drawer.js : tdDraftRoot":                              true,
	"js/06-super-render.js -> js/20-input-menus-boot.js : plainLine":                             true,
	"js/06-super-scroll.js -> js/14-files-lightbox.js : thumbDims":                               true,
	"js/06-super-scroll.js -> js/15-drawer-shell-sidebar-dock.js : isLayoutGliding":              true,
	"js/06-super-scroll.js -> js/16-notebook.js : thPopList":                                     true,
	"js/06a-pending-queue.js -> js/20-input-menus-boot.js : plainLine":                           true,
	"js/07a-automation.js -> js/09-memory.js : memData":                                          true,
	"js/07a-automation.js -> js/09-memory.js : memDoneState":                                     true,
	"js/07a-automation.js -> js/09-memory.js : memEditing":                                       true,
	"js/07a-automation.js -> js/09-memory.js : memFileCache":                                     true,
	"js/07a-automation.js -> js/09-memory.js : memPreSearchOpen":                                 true,
	"js/07a-automation.js -> js/09-memory.js : memQuery":                                         true,
	"js/07a-automation.js -> js/09-memory.js : memSearchRemote":                                  true,
	"js/07a-automation.js -> js/10-inbox-timers-settings.js : ENGINE_OVERRIDE_ROWS":              true,
	"js/07a-automation.js -> js/10-inbox-timers-settings.js : recommendedBase":                   true,
	"js/07a-automation.js -> js/10-inbox-timers-settings.js : recommendedFoldOpen":               true,
	"js/07b-integrations.js -> js/14-files-lightbox.js : supportsTopLayerExit":                   true,
	"js/09-memory.js -> js/10-inbox-timers-settings.js : pad2":                                   true,
	"js/10-inbox-timers-settings.js -> js/14-files-lightbox.js : supportsTopLayerExit":           true,
	"js/11a-ext-history.js -> js/12b-agent-chat-stream.js : nearBottom":                          true,
	"js/11a-ext-history.js -> js/12b-agent-chat-stream.js : stick":                               true,
	"js/11a-ext-history.js -> js/18a-worker-drawer-stub.js : wdThreadEl":                         true,
	"js/11b-prefs-ui.js -> js/12-agent-view.js : mode":                                           true,
	"js/12-agent-view.js -> js/15-drawer-shell-sidebar-dock.js : activeWorkerKey":                true,
	"js/12-agent-view.js -> js/18a-worker-drawer-stub.js : wdTerm":                               true,
	"js/12b-agent-chat-stream.js -> js/13-worker-timeline.js : lastLive":                         true,
	"js/12b-agent-chat-stream.js -> js/15-drawer-shell-sidebar-dock.js : wdPaneId":               true,
	"js/12c-agent-thread-render.js -> js/15-drawer-shell-sidebar-dock.js : activeWorkerKey":      true,
	"js/12c-agent-thread-render.js -> js/20-input-menus-boot.js : lastVH":                        true,
	"js/12c-agent-thread-render.js -> js/20-input-menus-boot.js : linkUserFiles":                 true,
	"js/12c-agent-thread-render.js -> js/20-input-menus-boot.js : setVHProp":                     true,
	"js/13-worker-timeline.js -> js/15-drawer-shell-sidebar-dock.js : activeWorkerKey":           true,
	"js/13-worker-timeline.js -> js/15-drawer-shell-sidebar-dock.js : isDesktopDrawerViewport":   true,
	"js/13-worker-timeline.js -> js/15-drawer-shell-sidebar-dock.js : wdPaneId":                  true,
	"js/13-worker-timeline.js -> js/18a-worker-drawer-stub.js : wdLastLive":                      true,
	"js/13-worker-timeline.js -> js/20-input-menus-boot.js : sendKeys":                           true,
	"js/13-worker-timeline.js -> js/20-input-menus-boot.js : sendText":                           true,
	"js/14-files-lightbox.js -> js/15-drawer-shell-sidebar-dock.js : drawerHistoryGen":           true,
	"js/14-files-lightbox.js -> js/15-drawer-shell-sidebar-dock.js : drawerReturnStack":          true,
	"js/14-files-lightbox.js -> js/15-drawer-shell-sidebar-dock.js : isDrawerHistorySyncEnabled": true,
	"js/14-files-lightbox.js -> js/15-drawer-shell-sidebar-dock.js : isLayoutGliding":            true,
	"js/14-files-lightbox.js -> js/15-drawer-shell-sidebar-dock.js : wdPaneId":                   true,
	"js/14-files-lightbox.js -> js/15-drawer-shell-sidebar-dock.js : wdWorkerName":               true,
	"js/14-files-lightbox.js -> js/16-notebook.js : notebookData":                                true,
	"js/14-files-lightbox.js -> js/18a-worker-drawer-stub.js : wdMoreState":                      true,
	"js/14-files-lightbox.js -> js/20-input-menus-boot.js : fmtSize":                             true,
	"js/15-drawer-shell-sidebar-dock.js -> js/16-notebook.js : _calicoShiftCur":                  true,
	"js/15-drawer-shell-sidebar-dock.js -> js/16-notebook.js : notesPane":                        true,
	"js/15-drawer-shell-sidebar-dock.js -> js/16-notebook.js : notesScrim":                       true,
	"js/15-drawer-shell-sidebar-dock.js -> js/16-notebook.js : npBodyEl":                         true,
	"js/15-drawer-shell-sidebar-dock.js -> js/16-notebook.js : sidePanePref":                     true,
	"js/15-drawer-shell-sidebar-dock.js -> js/17-thread-drawer.js : setThreadW":                  true,
	"js/15-drawer-shell-sidebar-dock.js -> js/17-thread-drawer.js : tdBodyEl":                    true,
	"js/15-drawer-shell-sidebar-dock.js -> js/17-thread-drawer.js : tdDrawer":                    true,
	"js/15-drawer-shell-sidebar-dock.js -> js/18a-worker-drawer-stub.js : wdDrawer":              true,
	"js/15-drawer-shell-sidebar-dock.js -> js/18a-worker-drawer-stub.js : wdThreadEl":            true,
	"js/15-drawer-shell-sidebar-dock.js -> js/19-markdown-visuals.js : _pendingHtmlCardHeights":  true,
	"js/15-drawer-shell-sidebar-dock.js -> js/19-markdown-visuals.js : _rvStagePending":          true,
	"js/15-drawer-shell-sidebar-dock.js -> js/19-markdown-visuals.js : _rvStageRAF":              true,
	"js/15-drawer-shell-sidebar-dock.js -> js/20-input-menus-boot.js : rootVHSyncTimer":          true,
	"js/16-notebook.js -> js/17-thread-drawer.js : tdDrawer":                                     true,
	"js/16-notebook.js -> js/18a-worker-drawer-stub.js : wdDrawer":                               true,
	"js/17-thread-drawer.js -> js/20-input-menus-boot.js : plainLine":                            true,
	"js/17-thread-drawer.js -> js/20-input-menus-boot.js : rootVHSyncTimer":                      true,
}

func TestAppJSStaticTDZGuard(t *testing.T) {
	t.Parallel()
	analysis := loadAppJSAnalysis(t)

	t.Run("NoTopLevelLexicalDuplicates", func(t *testing.T) {
		if len(analysis.duplicates) > 0 {
			var sb strings.Builder
			fmt.Fprintf(&sb, "found %d duplicate top-level lexical binding(s) across AppJSFiles:\n", len(analysis.duplicates))
			for _, d := range analysis.duplicates {
				fmt.Fprintf(&sb, "  - %s %s at %s:%d collides with %s at %s:%d\n",
					d.kind, d.name, d.file, d.line, d.prevKind, d.prevFile, d.prevLine)
			}
			t.Fatal(sb.String())
		}
	})

	t.Run("NoTopLevelEagerForwardRefs", func(t *testing.T) {
		if len(analysis.topEagerFwdRefs) > 0 {
			var sb strings.Builder
			fmt.Fprintf(&sb, "found %d top-level eager TDZ forward reference(s) (will throw ReferenceError at boot):\n", len(analysis.topEagerFwdRefs))
			for _, r := range analysis.topEagerFwdRefs {
				fmt.Fprintf(&sb, "  - %s:%d references %s %s before its declaration at %s:%d\n",
					r.refFile, r.refLine, r.declKind, r.name, r.declFile, r.declLine)
			}
			sb.WriteString("Fix: move the declaration earlier in AppJSFiles or convert stateless helpers to hoisted `function` declarations.")
			t.Fatal(sb.String())
		}
	})

	t.Run("BootSyncCallTransitiveTDZGuard", func(t *testing.T) {
		var violations []string
		for _, h := range analysis.bootCallHazards {
			siteKey := h.callFile + "|" + h.callFn
			if !knownBootCallSitesWithLateRefs[siteKey] {
				violations = append(violations, fmt.Sprintf(
					"NEW boot-time sync call hazard [%s:%d] %s -> uses %s %s (at %s:%d, declared later at %s:%d)",
					h.callFile, h.callLine, strings.Join(h.path, " -> "),
					h.declKind, h.symbol, h.refFile, h.refLine, h.declFile, h.declLine,
				))
				continue
			}
			if audited, hasStrictList := knownAuditedBootCallLateSymbols[siteKey]; hasStrictList {
				if !audited[h.symbol] {
					violations = append(violations, fmt.Sprintf(
						"NEW late lexical ref reachable from audited boot call [%s:%d] %s -> uses %s %s (at %s:%d, declared later at %s:%d)",
						h.callFile, h.callLine, strings.Join(h.path, " -> "),
						h.declKind, h.symbol, h.refFile, h.refLine, h.declFile, h.declLine,
					))
				}
			} else if len(h.path) == 1 {
				// Even for syncSideOverlayMode, direct (1-hop) late let/const refs are forbidden.
				violations = append(violations, fmt.Sprintf(
					"DIRECT (1-hop) late lexical ref inside boot call [%s:%d] %s -> uses %s %s (at %s:%d, declared later at %s:%d)",
					h.callFile, h.callLine, h.callFn,
					h.declKind, h.symbol, h.refFile, h.refLine, h.declFile, h.declLine,
				))
			}
		}
		if len(violations) > 0 {
			sort.Strings(violations)
			t.Fatalf("boot-time transitive TDZ guard failed (%d violation(s)):\n  - %s\nFix: hoist the referenced let/const before the boot call site or convert helper const arrows to hoisted `function` declarations (prevents #t16694-class boot white screens).",
				len(violations), strings.Join(violations, "\n  - "))
		}
	})

	t.Run("CrossFileLexicalForwardRefBaseline", func(t *testing.T) {
		found := make(map[string]jsForwardRef)
		for _, r := range analysis.crossFileFwdRefs {
			key := fmt.Sprintf("%s -> %s : %s", r.refFile, r.declFile, r.name)
			if _, exists := found[key]; !exists {
				found[key] = r
			}
		}

		var unexpected []string
		for key, r := range found {
			if !knownCrossFileLexicalForwardRefs[key] {
				unexpected = append(unexpected, fmt.Sprintf(
					"%s  (first ref %s:%d -> %s at %s:%d)",
					key, r.refFile, r.refLine, r.declKind, r.declFile, r.declLine,
				))
			}
		}
		if len(unexpected) > 0 {
			sort.Strings(unexpected)
			t.Fatalf("detected %d NEW cross-file top-level let/const/class forward reference(s) in AppJSFiles order:\n  - %s\nFix: declare shared state/helpers in an earlier module in web/bundle.go, or use a hoisted `function` declaration instead of a late `const` arrow.",
				len(unexpected), strings.Join(unexpected, "\n  - "))
		}

		// Report shrink opportunities so cleanup refactors can tighten the baseline.
		var unusedKeys []string
		for key := range knownCrossFileLexicalForwardRefs {
			if _, ok := found[key]; !ok {
				unusedKeys = append(unusedKeys, key)
			}
		}
		if len(unusedKeys) > 0 {
			sort.Strings(unusedKeys)
			t.Logf("TDZ baseline shrinkable: %d previously-known cross-file forward ref(s) are no longer present:\n  - %s", len(unusedKeys), strings.Join(unusedKeys, "\n  - "))
		}
	})
}

// A lazy bundle reaches the page only through what its host gives it: every page name it uses has to be in its bridge
// and its host (else a ReferenceError the day that path runs), and all it reads or sets of the page's changing state
// (__S) in the host's getters and setters. Nor does the page use a name that only a lazy file declares.
func TestLazyBundlesGetWhatTheyUse(t *testing.T) {
	t.Parallel()
	page := loadAppJSAnalysis(t)
	boot, err := fs.ReadFile(rawFS, "js/20-input-menus-boot.js")
	if err != nil {
		t.Fatal(err)
	}
	names := regexp.MustCompile(`[\w$]+`)
	for host, files := range map[string][]string{
		"buildAppPanelsHost": AppPanelsJSFiles, "buildAppThreadHost": AppThreadJSFiles,
		"buildAppWorkerHost": AppWorkerJSFiles, "buildAppViewerHost": AppViewerJSFiles,
	} {
		_, body, _ := strings.Cut(string(boot), "  function "+host+"() {\n")
		body, _, _ = strings.Cut(body, "\n  }\n")
		fns, state, ok := strings.Cut(body, "\n      s: {\n")
		if !ok {
			t.Fatalf("%s not found", host)
		}
		given := map[string]bool{}
		for _, n := range names.FindAllString(strings.SplitN(fns, "fn: {", 2)[1], -1) {
			given[n] = true
		}
		lazy := analyzeJSFiles(t, files)
		for name, at := range lazy.freeRefs {
			if _, isPage := page.topLex[name]; isPage || page.topVar[name].name != "" || page.topCallables[name].name != "" {
				t.Errorf("%s uses the page's %s without having it in %s and its host", at, name, files[0])
			}
		}
		for name, at := range page.freeRefs {
			if _, isLazy := lazy.topLex[name]; isLazy || lazy.topVar[name].name != "" || lazy.topCallables[name].name != "" {
				t.Errorf("%s uses %s, which only %s's bundle has", at, name, files[0])
			}
		}
		src, err := fs.ReadFile(rawFS, files[0])
		if err != nil {
			t.Fatal(err)
		}
		_, bridge, _ := strings.Cut(string(src), "const {")
		bridge, _, _ = strings.Cut(bridge, "}")
		for _, n := range names.FindAllString(bridge, -1) {
			if !given[n] {
				t.Errorf("%s takes %s, which %s does not give", files[0], n, host)
			}
		}
		for i, tok := range lazy.tokens {
			if tok.val != "__S" || i+3 >= len(lazy.tokens) || lazy.tokens[i+1].val != "." {
				continue
			}
			n, next := lazy.tokens[i+2].val, lazy.tokens[i+3].val
			sets := strings.HasSuffix(next, "=") && next != "==" && next != "===" && next != "!=" && next != "!==" && next != "<=" && next != ">="
			if sets = sets || next == "++" || next == "--"; !strings.Contains(state, "get "+n+"()") || (sets && !strings.Contains(state, "set "+n+"(")) {
				t.Errorf("%s:%d uses __S.%s, which %s does not give (set: %v)", tok.file, tok.line, n, host, sets)
			}
		}
	}
}

func TestTDZStaticGuardSelfTests(t *testing.T) {
	t.Parallel()

	t.Run("CatchesDirectCrossFileEagerTDZ", func(t *testing.T) {
		a, err := analyzeJSBundle([]jsModuleSource{
			{name: "js/00-early.js", src: []byte("const x = lateVal + 1;\n")},
			{name: "js/01-late.js", src: []byte("const lateVal = 42;\n")},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(a.topEagerFwdRefs) != 1 || a.topEagerFwdRefs[0].name != "lateVal" {
			t.Fatalf("expected 1 eager TDZ ref to lateVal, got %+v", a.topEagerFwdRefs)
		}
		if len(a.crossFileFwdRefs) != 1 || a.crossFileFwdRefs[0].name != "lateVal" {
			t.Fatalf("expected 1 cross-file forward ref to lateVal, got %+v", a.crossFileFwdRefs)
		}
	})

	t.Run("CatchesSameFileEagerAndTypeofTDZ", func(t *testing.T) {
		a, err := analyzeJSBundle([]jsModuleSource{
			{name: "js/00-same.js", src: []byte("const t = typeof later;\nconst selfRef = selfRef + 1;\nlet later = 1;\n")},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		got := map[string]bool{}
		for _, r := range a.topEagerFwdRefs {
			got[r.name] = true
		}
		if !got["later"] || !got["selfRef"] {
			t.Fatalf("expected eager TDZ for both 'later' (via typeof) and 'selfRef', got %+v", a.topEagerFwdRefs)
		}
	})

	t.Run("CatchesTransitiveBootCallTDZLikeT16694", func(t *testing.T) {
		a, err := analyzeJSBundle([]jsModuleSource{
			{name: "js/15-dock.js", src: []byte(`
				function setSideCollapsed() { return computeShift(); }
				setSideCollapsed();
			`)},
			{name: "js/16-notes.js", src: []byte(`
				const NOTES_WIDE_MIN = 1360;
				const currentColW = () => 800;
				function computeShift() { return currentColW() + NOTES_WIDE_MIN; }
			`)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		got := map[string]bool{}
		for _, h := range a.bootCallHazards {
			got[h.symbol] = true
		}
		if !got["NOTES_WIDE_MIN"] || !got["currentColW"] {
			t.Fatalf("expected #t16694-style boot call hazards for NOTES_WIDE_MIN and currentColW, got %+v", a.bootCallHazards)
		}
	})

	t.Run("CatchesDeferredCrossFileForwardRefWithoutFalseEager", func(t *testing.T) {
		a, err := analyzeJSBundle([]jsModuleSource{
			{name: "js/00-early.js", src: []byte(`
				function handler() { return lateState; }
				const arrow = () => lateState;
				addEventListener("click", () => lateState);
			`)},
			{name: "js/01-late.js", src: []byte("let lateState = 0;\n")},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(a.topEagerFwdRefs) != 0 {
			t.Fatalf("deferred refs must not be classified as top-level eager TDZ: %+v", a.topEagerFwdRefs)
		}
		if len(a.crossFileFwdRefs) != 3 {
			t.Fatalf("expected 3 cross-file forward refs to lateState, got %d (%+v)", len(a.crossFileFwdRefs), a.crossFileFwdRefs)
		}
	})

	t.Run("CatchesDuplicateTopLevelLexicalBinding", func(t *testing.T) {
		a, err := analyzeJSBundle([]jsModuleSource{
			{name: "js/00-a.js", src: []byte("const shared = 1;\n")},
			{name: "js/01-b.js", src: []byte("let shared = 2;\n")},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(a.duplicates) != 1 || a.duplicates[0].name != "shared" {
			t.Fatalf("expected 1 duplicate declaration for 'shared', got %+v", a.duplicates)
		}
	})

	t.Run("IgnoresShadowingPropsKeysStringsCommentsRegexAndHoistedDecls", func(t *testing.T) {
		a, err := analyzeJSBundle([]jsModuleSource{
			{name: "js/00-early.js", src: []byte(`
				// lateConst in line comment
				/* lateConst in block comment */
				const s = "lateConst" + 'lateConst' + ` + "`plain lateConst`" + `;
				const re = /lateConst/g;
				const obj = { lateConst: 1 };
				const prop = obj.lateConst + obj?.lateConst;
				function f(lateConst) { return lateConst; }
				const g = (lateConst) => lateConst;
				const h = lateConst => lateConst;
				function shadowBlock() {
					const lateConst = 1;
					return lateConst;
				}
				for (const lateConst of [1, 2]) { void lateConst; }
				try {} catch (lateConst) { void lateConst; }
				const okHoisted = hoistedFn() + hoistedVar;
			`)},
			{name: "js/01-late.js", src: []byte(`
				const lateConst = 99;
				var hoistedVar = 1;
				function hoistedFn() { return 2; }
			`)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(a.topEagerFwdRefs) != 0 || len(a.crossFileFwdRefs) != 0 {
			t.Fatalf("expected zero false positives, got eager=%+v cross=%+v", a.topEagerFwdRefs, a.crossFileFwdRefs)
		}
	})

	t.Run("CatchesTemplateInterpolationAndComputedKeyTDZ", func(t *testing.T) {
		a, err := analyzeJSBundle([]jsModuleSource{
			{name: "js/00-early.js", src: []byte("const s = `val=${lateConst}`;\nconst o = { [lateConst]: 1 };\n")},
			{name: "js/01-late.js", src: []byte("const lateConst = 'k';\n")},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(a.topEagerFwdRefs) != 2 {
			t.Fatalf("expected 2 eager TDZ refs (template expr + computed key), got %+v", a.topEagerFwdRefs)
		}
	})

	t.Run("CatchesTransitiveBootCallThroughConstArrow", func(t *testing.T) {
		a, err := analyzeJSBundle([]jsModuleSource{
			{name: "js/00-early.js", src: []byte(`
				const readThreshold = () => lateLimit;
				function bootInit() { return readThreshold(); }
				bootInit();
			`)},
			{name: "js/01-late.js", src: []byte("const lateLimit = 100;\n")},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		found := false
		for _, h := range a.bootCallHazards {
			if h.callFn == "bootInit" && h.symbol == "lateLimit" {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected transitive boot call hazard through const arrow to lateLimit, got %+v", a.bootCallHazards)
		}
	})
}

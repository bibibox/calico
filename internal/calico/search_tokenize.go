package calico

import (
	"strings"
	"unicode"
)

// Deterministic, pure-Go indexing/query tokenizer shared by every search
// source. FTS5's unicode61 tokenizer only understands "letter/digit runs", so
// this layer adds the pieces it cannot: CJK bigrams (with unigrams kept for
// single-character runs), identifier/path splitting, camel-case subtokens and
// full-width normalization. The output is a space-separated token stream that
// FTS5 can index verbatim; query construction mirrors it as adjacency phrases.

// asciiFold maps full-width ASCII forms and the ideographic space to their
// plain equivalents while preserving case (camel boundaries need it).
func asciiFold(r rune) rune {
	switch {
	case r >= 0xFF01 && r <= 0xFF5E:
		return r - 0xFEE0
	case r == 0x3000:
		return ' '
	}
	return r
}

func isCJKRune(r rune) bool {
	switch {
	case r >= 0x2E80 && r <= 0x2EFF: // CJK radicals
		return true
	case r >= 0x3040 && r <= 0x30FF: // hiragana/katakana
		return true
	case r >= 0x31F0 && r <= 0x31FF: // katakana Phonetic Extensions
		return true
	case r >= 0x3400 && r <= 0x4DBF: // CJK Extension A
		return true
	case r >= 0x4E00 && r <= 0x9FFF: // CJK Unified Ideographs
		return true
	case r >= 0xF900 && r <= 0xFAFF: // CJK Compatibility Ideographs
		return true
	case r >= 0x20000 && r <= 0x2FA1F: // CJK Extensions B-F
		return true
	case r == 0x3005 || r == 0x3007: // 々 〇
		return true
	}
	return false
}

// isSearchWordRune keeps letters, digits and the identifier/path punctuation
// the product search treats as part of a word. Everything else separates words.
func isSearchWordRune(r rune) bool {
	if r < 128 {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return true
		}
		switch r {
		case '_', '-', '.', '/', ':', '~', '+', '@', '#', '%':
			return true
		}
		return false
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

func isLatinSeparator(r rune) bool {
	switch r {
	case '_', '-', '.', '/', ':', '~', '+', '@', '#', '%':
		return true
	}
	return false
}

// camelSplit lowercases a run and splits it at camel/acronym/digit boundaries:
// getUserByID -> get user by id, HTTPServer -> http server, task02 -> task 02.
func camelSplit(s string) []string {
	rs := []rune(s)
	if len(rs) == 0 {
		return nil
	}
	var out []string
	start := 0
	for i := 1; i < len(rs); i++ {
		prev, cur := rs[i-1], rs[i]
		boundary := false
		if unicode.IsLower(prev) && unicode.IsUpper(cur) {
			boundary = true
		} else if unicode.IsUpper(prev) && unicode.IsUpper(cur) && i+1 < len(rs) && unicode.IsLower(rs[i+1]) {
			boundary = true
		} else if unicode.IsDigit(prev) != unicode.IsDigit(cur) {
			boundary = true
		}
		if boundary {
			if i > start {
				out = append(out, strings.ToLower(string(rs[start:i])))
			}
			start = i
		}
	}
	out = append(out, strings.ToLower(string(rs[start:])))
	res := out[:0]
	for _, p := range out {
		if p != "" {
			res = append(res, p)
		}
	}
	if len(res) == 0 {
		return []string{strings.ToLower(s)}
	}
	return res
}

// latinParts splits an identifier-like run on _ - . / : ~ + @ # % and then at
// camel boundaries, returning lowercase subtokens.
func latinParts(word string) []string {
	var segs []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			segs = append(segs, string(cur))
			cur = cur[:0]
		}
	}
	for _, r := range word {
		if isLatinSeparator(r) {
			flush()
			continue
		}
		cur = append(cur, r)
	}
	flush()
	var out []string
	for _, seg := range segs {
		out = append(out, camelSplit(seg)...)
	}
	// A run made only of separators (e.g. "/", "---") contributes no word.
	return out
}

// cjkIndexTokens returns the indexed token stream for one contiguous CJK run:
// the sliding 2-gram sequence first (so phrase queries stay adjacent), then the
// individual characters so a single-character query still has a unigram.
func cjkIndexTokens(run []rune) []string {
	if len(run) == 1 {
		return []string{string(run)}
	}
	out := make([]string, 0, len(run)*2)
	for i := 0; i+1 < len(run); i++ {
		out = append(out, string(run[i:i+2]))
	}
	for _, r := range run {
		out = append(out, string(r))
	}
	return out
}

// searchIndexText converts raw text into the deterministic token stream stored
// in the FTS5 columns. The same rune classification is used for queries, so
// tokens line up exactly.
func searchIndexText(s string) string {
	if s == "" {
		return ""
	}
	rs := []rune(s)
	out := make([]string, 0, len(rs))
	for i := 0; i < len(rs); {
		r := asciiFold(rs[i])
		if isCJKRune(r) {
			j := i
			var run []rune
			for j < len(rs) {
				rr := asciiFold(rs[j])
				if !isCJKRune(rr) {
					break
				}
				run = append(run, rr)
				j++
			}
			out = append(out, cjkIndexTokens(run)...)
			i = j
			continue
		}
		if isSearchWordRune(r) {
			j := i
			var raw []rune
			for j < len(rs) {
				rr := asciiFold(rs[j])
				if isCJKRune(rr) || !isSearchWordRune(rr) {
					break
				}
				raw = append(raw, rr)
				j++
			}
			parts := latinParts(string(raw))
			if len(parts) == 0 {
				// Pure separator run: nothing indexable.
				i = j
				continue
			}
			out = append(out, strings.ToLower(string(raw)))
			if len(parts) > 1 {
				out = append(out, parts...)
			}
			i = j
			continue
		}
		i++
	}
	return strings.Join(out, " ")
}

// ftsGroup is one ANDed query component. tokens are joined into an FTS5
// adjacency phrase ("预印 印本 本抽 抽样"), or ANDed loosely in the fallback.
type ftsGroup struct {
	tokens []string
	cjk    bool
	prefix bool
}

func queryGroups(field string) []ftsGroup {
	rs := []rune(field)
	var groups []ftsGroup
	for i := 0; i < len(rs); {
		r := asciiFold(rs[i])
		if isCJKRune(r) {
			j := i
			var run []rune
			for j < len(rs) {
				rr := asciiFold(rs[j])
				if !isCJKRune(rr) {
					break
				}
				run = append(run, rr)
				j++
			}
			if len(run) == 1 {
				groups = append(groups, ftsGroup{tokens: []string{string(run)}, cjk: true})
			} else {
				toks := make([]string, 0, len(run)-1)
				for k := 0; k+1 < len(run); k++ {
					toks = append(toks, string(run[k:k+2]))
				}
				groups = append(groups, ftsGroup{tokens: toks, cjk: true})
			}
			i = j
			continue
		}
		if isSearchWordRune(r) {
			j := i
			var raw []rune
			for j < len(rs) {
				rr := asciiFold(rs[j])
				if isCJKRune(rr) || !isSearchWordRune(rr) {
					break
				}
				raw = append(raw, rr)
				j++
			}
			parts := latinParts(string(raw))
			if len(parts) == 0 {
				// Skip empty groups produced by separator-only query words.
				i = j
				continue
			}
			groups = append(groups, ftsGroup{tokens: parts})
			i = j
			continue
		}
		i++
	}
	return groups
}

// buildFTSQuery returns the FTS5 MATCH expression plus the parsed groups (the
// latter lets callers retry with the looser bigram fallback).
func buildFTSQuery(q string) (string, []ftsGroup) {
	fields := strings.Fields(q)
	var groups []ftsGroup
	for _, f := range fields {
		prefix := strings.HasSuffix(f, "*")
		if prefix {
			f = strings.TrimRight(f, "*")
		}
		if f == "" {
			continue
		}
		gs := queryGroups(f)
		if len(gs) == 0 {
			continue
		}
		if prefix {
			gs[len(gs)-1].prefix = true
		}
		groups = append(groups, gs...)
	}
	return ftsQueryString(groups), groups
}

// escapeFTSToken escapes embedded double quotes per SQLite FTS5 string syntax
// so enclosing any token in double quotes keeps FTS5 operators (AND, OR, NOT,
// NEAR, parentheses, punctuation) completely inert.
func escapeFTSToken(tok string) string {
	return strings.ReplaceAll(tok, `"`, `""`)
}

func quoteFTSToken(tok string) string {
	return `"` + escapeFTSToken(tok) + `"`
}

func quoteFTSPhrase(tokens []string, prefix bool) string {
	if len(tokens) == 0 {
		return ""
	}
	if !prefix || len(tokens) == 1 {
		escaped := make([]string, len(tokens))
		for i, t := range tokens {
			escaped[i] = escapeFTSToken(t)
		}
		ph := `"` + strings.Join(escaped, " ") + `"`
		if prefix {
			ph += "*"
		}
		return ph
	}
	head := make([]string, len(tokens)-1)
	for i, t := range tokens[:len(tokens)-1] {
		head[i] = escapeFTSToken(t)
	}
	tail := escapeFTSToken(tokens[len(tokens)-1])
	return `"` + strings.Join(head, " ") + `" + "` + tail + `"*`
}

func ftsQueryString(groups []ftsGroup) string {
	parts := make([]string, 0, len(groups))
	for _, g := range groups {
		if ph := quoteFTSPhrase(g.tokens, g.prefix); ph != "" {
			parts = append(parts, ph)
		}
	}
	return strings.Join(parts, " ")
}

// ftsFallback is one loosened MATCH expression. loose reports the maximally
// permissive tier (one surviving bigram per phrase), which callers rank by
// relevance rather than by recency.
type ftsFallback struct {
	query string
	loose bool
}

// ftsFallbackQueries loosens multi-token CJK phrases into quoted bigrams and is
// used only when the strict adjacency query returns zero hits. Two tiers: first
// every bigram must survive (AND), then any surviving bigram may match (OR).
// Quoting each token keeps punctuation and FTS5 operators inert, and joining
// parenthesized groups with explicit AND prevents SQLite FTS5 syntax errors.
func ftsFallbackQueries(groups []ftsGroup) []ftsFallback {
	andParts := make([]string, 0, len(groups))
	orParts := make([]string, 0, len(groups))
	loosened := false
	for _, g := range groups {
		if len(g.tokens) == 0 {
			continue
		}
		if g.cjk && len(g.tokens) > 1 {
			quoted := make([]string, len(g.tokens))
			for i, t := range g.tokens {
				quoted[i] = quoteFTSToken(t)
			}
			andParts = append(andParts, "("+strings.Join(quoted, " AND ")+")")
			orParts = append(orParts, "("+strings.Join(quoted, " OR ")+")")
			loosened = true
			continue
		}
		ph := quoteFTSPhrase(g.tokens, g.prefix)
		andParts = append(andParts, ph)
		orParts = append(orParts, ph)
	}
	if !loosened {
		return nil
	}
	return []ftsFallback{
		{query: strings.Join(andParts, " AND "), loose: false},
		{query: strings.Join(orParts, " AND "), loose: true},
	}
}

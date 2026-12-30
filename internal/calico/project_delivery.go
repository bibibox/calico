package calico

import (
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A session's deliveries are the files its final replies hand to the user: a
// Markdown link to a local file, or a path standing alone (in backticks or
// bare) where the reply says it made or saved something. Code blocks, code
// references, source files, URLs, temporary and internal files, links a reply
// only cites, and paths a user message brought in are left out, and so is a
// file the session delivered before that a reply only lists again. Nothing is
// read from disk.

// projectDelivery is a file a final reply delivers. Path is clean, absolute or
// ~/; Title is the link text or the file name; At is the reply's Unix ms, 0
// when unknown; Prev is the latest earlier reply's that delivered it too, 0
// for none. Pending is private to snapshot capture; alone and ref are transient.
type projectDelivery struct {
	Path, Title string
	At          int64
	Prev        int64 `json:",omitempty"`
	Pending     int64 `json:",omitempty"` // delivery time awaiting a local snapshot, zero once processed
	alone       bool  // projectDeliveryScan: its link is all its line holds, past a list marker
	ref         int64 // Unix ms of the last reply since At that only listed it again
}

// latestBefore is the latest of times before at, 0 for none. skip, the time a
// reply only listed the file again, is none of them.
func latestBefore(at, skip int64, times ...int64) int64 {
	var out int64
	for _, t := range times {
		if t < at && t != skip && t > out {
			out = t
		}
	}
	return out
}

// pdExts are the kinds of file a reply delivers: documents, tables, slides,
// pictures, media and archives, not source code.
const (
	pdExts      = `html?|md|markdown|pdf|csv|tsv|txt|rtf|docx?|xlsx?|pptx?|key|numbers|pages|ipynb|png|jpe?g|gif|webp|svg|heic|mp4|mov|webm|mp3|wav|m4a|zip`
	pdPathChars = `[\p{L}\p{N}\p{M}._+@%~/-]`
)

var (
	pdLinkRe = regexp.MustCompile(`!?\[([^\]\n]*)\]\(\s*(<[^<>\n]+>|(?:\\.|[^()\s\\]|\([^()\s]*\))+)(?:\s+(?:"[^"\n]*"|'[^'\n]*'))?\s*\)`)
	pdCodeRe = regexp.MustCompile("`([^`\n]+)`")
	// A bare path ends at a known extension, with a line suffix kept so it is
	// refused as a code reference, and a sentence's full stop left out.
	pdBareRe     = regexp.MustCompile(`((?i:file://(?:localhost)?)?~?/` + pdPathChars + `*?\.(?i:` + pdExts + `)(?::\d+(?:[-:]\d+)?|#L\d+)?)\.?(?:[^\w./~@%+-]|$)`)
	pdExtRe      = regexp.MustCompile(`\.(?i:` + pdExts + `)$`)
	pdLineRe     = regexp.MustCompile(`:\d+(?:[-:]\d+)?$`)
	pdEscRe      = regexp.MustCompile(`\\([ [:punct:]])`)
	pdTokenRe    = regexp.MustCompile(`(?:file:/|~)?/` + pdPathChars + `*`)
	pdItemRe     = regexp.MustCompile(`^(?:[-*+]\s|\d+[.)]\s|\|)`)
	pdAloneRe    = regexp.MustCompile(`^(?:(?:[-*+]|\d+[.)])\s+)?` + pdLinkRe.String() + `$`)
	pdLeadRe     = regexp.MustCompile(`^#|[:：]\**$`)
	pdWorktreeRe = regexp.MustCompile(`/\.[^/]+/worktrees/`)
	pdCueWords   = []string{
		"生成", "产出", "产物", "输出", "导出", "保存", "另存", "存到", "存放", "写入", "写到", "写好",
		"交付", "创建", "新建", "放在", "放到", "位于", "路径", "打开", "预览",
		"saved", "wrote", "written", "created", "generated", "exported", "output", "deliverable", "located at", "available at",
	}
	pdCiteWords   = []string{"依据", "参考", "参见", "based on", "see also"}
	pdScratchDirs = []string{"/tmp/", "/var/tmp/", "/var/folders/", "/private/", "/dev/", "/proc/"}
)

// projectDeliveries lists the files the final replies in msgs deliver, oldest
// first, each once where it was last delivered. A path a user message named
// before the assistant delivered it is the user's own input echoed back. A
// delivered file's link standing alone on a later reply's line, under the same
// title, only lists it again: it is noted as ref, and keeps its time. One
// delivered again keeps the time of its delivery before as Prev.
func projectDeliveries(msgs []*Message) []projectDelivery {
	return projectDeliveriesIn(msgs, "")
}

func projectDeliveriesIn(msgs []*Message, cwd string) []projectDelivery {
	var all []projectDelivery
	given, last := map[string]bool{}, map[string]int{} // last: a path's latest delivery in all
	for _, m := range msgs {
		switch {
		case m == nil:
		case m.Kind == "user":
			for _, d := range projectDeliveryScanIn(m.Text, false, cwd) {
				if _, sent := last[d.Path]; !sent {
					given[d.Path] = true
				}
			}
		case isForkReply(m):
			for _, d := range projectDeliveryScanIn(m.Text, true, cwd) {
				i, sent := last[d.Path]
				switch {
				case given[d.Path]:
				case sent && d.alone && d.Title == all[i].Title:
					all[i].ref = m.StartedAt
				default:
					if sent {
						d.Prev = latestBefore(m.StartedAt, 0, all[i].At, all[i].Prev)
					}
					d.At, d.alone, last[d.Path] = m.StartedAt, false, len(all)
					all = append(all, d)
				}
			}
		}
	}
	var out []projectDelivery
	for i, d := range all {
		if last[d.Path] == i {
			out = append(out, d)
		}
	}
	return out
}

// projectDeliveryScan lists the files text names outside code blocks: each
// Markdown link, and a path standing alone in backticks or bare. In a reply
// such a path counts only on a line that says what was made, or under a
// lead-in, heading or table header that does.
func projectDeliveryScan(text string, reply bool) []projectDelivery {
	return projectDeliveryScanIn(text, reply, "")
}

func projectDeliveryScanIn(text string, reply bool, cwd string) []projectDelivery {
	var out []projectDelivery
	fence, lead, alone := "", false, false
	add := func(raw, title string) {
		p := projectDeliveryFile(raw)
		if p == "" {
			return
		}
		title = stripMarkdownInline(title)
		if title == "" || strings.HasPrefix(title, "/") || strings.HasPrefix(title, "~/") {
			title = path.Base(p)
		}
		out = append(out, projectDelivery{Path: p, Title: title, alone: alone})
	}
	for line := range strings.Lines(text) {
		t := strings.TrimSpace(line)
		switch {
		case fence != "":
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
			continue
		case strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~"):
			fence = t[:3]
			continue
		case t == "":
			continue
		}
		said := pdSays(t, pdCueWords)
		cue := !reply || said || lead
		alone = pdAloneRe.MatchString(t)
		// A reply's line that cites its sources and says nothing was made
		// delivers none of its links.
		cite := !cue && pdSays(pdLinkRe.ReplaceAllString(t, " "), pdCiteWords)
		if !pdItemRe.MatchString(t) {
			lead = said && pdLeadRe.MatchString(t)
		} else if t[0] == '|' && said {
			lead = true
		}
		rest := pdLinkRe.ReplaceAllStringFunc(t, func(s string) string {
			if !cite {
				m := pdLinkRe.FindStringSubmatch(s)
				raw := strings.TrimSuffix(strings.TrimPrefix(m[2], "<"), ">")
				// Only an explicit Markdown target is relative to the session's own directory.
				if strings.HasPrefix(raw, "./") && (strings.HasPrefix(cwd, "/") || strings.HasPrefix(cwd, "~/")) {
					// Encoded traversal must not expand the set of deliverable paths.
					rel, err := url.PathUnescape(raw[2:])
					if err != nil || strings.HasPrefix(rel, "/") || slices.Contains(strings.Split(rel, "/"), "..") {
						return " "
					}
					raw = strings.TrimSuffix(cwd, "/") + "/" + raw[2:]
				}
				add(raw, m[1])
			}
			return " "
		})
		rest = pdCodeRe.ReplaceAllStringFunc(rest, func(s string) string {
			if cue {
				add(s[1:len(s)-1], "")
			}
			return " "
		})
		if !cue {
			continue
		}
		// A path starts a token: after a space, an opening mark or other
		// punctuation, not inside a URL, a host:path or a longer word.
		for _, m := range pdBareRe.FindAllStringSubmatchIndex(rest, -1) {
			r, _ := utf8.DecodeLastRuneInString(rest[:m[2]])
			if m[2] == 0 || unicode.IsSpace(r) || strings.ContainsRune(`"'(<[*|>`, r) ||
				r >= utf8.RuneSelf && !unicode.IsLetter(r) && !unicode.IsNumber(r) {
				add(rest[m[2]:m[3]], "")
			}
		}
	}
	return out
}

// pdSays reports whether line, its paths aside, has one of words: a file was
// made or where it is (pdCueWords), or what a reply drew on (pdCiteWords).
func pdSays(line string, words []string) bool {
	low := strings.ToLower(pdTokenRe.ReplaceAllString(line, " "))
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(low, w) })
}

// projectDeliveryFile is the clean absolute or ~/ path of the deliverable file
// a link target, code span or bare token names on its machine, or "" for
// anything else: a URL (//host/ too), a relative path, a code reference to a
// line, a source file, or a temporary, cached or hidden one.
func projectDeliveryFile(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	s = pdEscRe.ReplaceAllString(s, "$1")
	if len(s) > 7 && strings.EqualFold(s[:7], "file://") {
		s = s[7:]
		if len(s) > 9 && strings.EqualFold(s[:9], "localhost") {
			s = s[9:]
		}
	}
	s = strings.TrimPrefix(s, "sandbox:") // Codex may name a local file as ChatGPT names one in its sandbox
	s, frag, _ := strings.Cut(s, "#")
	s, _, _ = strings.Cut(s, "?")
	if pdLineRe.MatchString(s) || len(frag) > 1 && frag[0] == 'L' && frag[1] >= '0' && frag[1] <= '9' {
		return ""
	}
	low := strings.ToLower(s)
	if strings.Contains(low, "%2f") || strings.Contains(low, "%5c") || strings.Contains(low, "%00") {
		return ""
	}
	if u, err := url.PathUnescape(s); err == nil {
		s = u
	}
	if strings.ContainsFunc(s, func(r rune) bool { return r == '\\' || unicode.IsControl(r) }) {
		return ""
	}
	if !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "~/") || strings.HasPrefix(s, "//") {
		return ""
	}
	s = path.Clean(s)
	low = strings.ToLower(s)
	switch {
	case !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "~/"),
		!pdExtRe.MatchString(s),
		isIgnoredNotebookArtifact(s),
		slices.ContainsFunc(pdScratchDirs, func(d string) bool { return strings.HasPrefix(low, d) }),
		strings.Contains(low, "/library/caches/"),
		strings.Contains(pdWorktreeRe.ReplaceAllString(s, "/"), "/."):
		return ""
	}
	return s
}

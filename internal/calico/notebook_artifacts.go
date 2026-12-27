package calico

import (
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Artifacts are what Calico's messages, worker reports and task files hand
// over: attached or named local files and, where links are asked for, links
// with a title of their own or to a document, a merge request, a design and
// the like. The notebook lists today's files, or with ?artifacts=recent what
// topics at work and the last week brought. A topic's view lists what its
// messages and task files did, not the reports, which are none of its rows.

const (
	maxNotebookArtifacts     = 20
	maxTopicArtifacts        = 12
	topicArtifactEntries     = 200 // a topic's latest messages searched
	notebookArtifactsKept    = 7 * 24 * time.Hour
	notebookArtifactsRecent  = "recent"
	notebookArtifactKindFile = "file"
	notebookArtifactKindLink = "link"
)

type notebookArtifact struct {
	Kind    string    `json:"kind"` // file | link
	Path    string    `json:"path,omitempty"`
	URL     string    `json:"url,omitempty"`
	Name    string    `json:"name"` // a link's is its host
	Title   string    `json:"title"`
	Ext     string    `json:"ext"` // a link's is what it opens: doc, sheet, pr, ...
	EntryID string    `json:"entry_id,omitempty"`
	Topic   string    `json:"topic,omitempty"`
	RootID  string    `json:"root_id,omitempty"`
	At      time.Time `json:"at,omitempty"`

	local  string // a file's path on this machine
	named  bool   // the link's own title
	active bool   // its topic is at work
}

// artifactCollector gathers artifacts from the newest mention to the oldest:
// each is listed once, as it was last mentioned.
type artifactCollector struct {
	s     *Server
	links bool
	items []notebookArtifact
	index map[string]int
}

func (c *artifactCollector) add(key string, a notebookArtifact) {
	i, listed := c.index[key]
	if !listed {
		if c.index == nil {
			c.index = map[string]int{}
		}
		c.index[key] = len(c.items)
		c.items = append(c.items, a)
		return
	}
	had := &c.items[i]
	had.active = had.active || a.active
	if a.named && !had.named {
		had.Title, had.named = a.Title, true
	}
	if had.Topic == "" && had.RootID == "" {
		had.Topic, had.RootID = a.Topic, a.RootID
	}
}

// message gathers what e attaches and names; from says where it comes from.
func (c *artifactCollector) message(e *Entry, from notebookArtifact) {
	from.EntryID, from.At = e.ID, e.At
	copies := map[string]bool{} // of attached images, by name: the text may name the originals
	for _, fp := range e.Files {
		if isReplySnapshotImagePath(fp) {
			copies[uploadPrefixRe.ReplaceAllString(path.Base(fp), "")] = true
		}
		c.file(fp, true, from)
	}
	c.text(e.Text, e.SourceURL, copies, from)
}

// text gathers what Markdown names, but not its own source.
func (c *artifactCollector) text(text, source string, copies map[string]bool, from notebookArtifact) {
	if c.links {
		text = withoutFences(text)
		sourceKey := artifactURLKey(source)
		link := func(raw, title string) {
			if key := artifactURLKey(raw); key != "" && key != sourceKey {
				c.link(raw, title, key, from)
			}
		}
		rest := pdLinkRe.ReplaceAllStringFunc(text, func(s string) string {
			if m := pdLinkRe.FindStringSubmatch(s); s[0] != '!' && artifactURLRe.MatchString(strings.Trim(m[2], "<>")) {
				link(strings.Trim(m[2], "<>"), m[1])
				return " "
			} else if s[0] == '!' {
				return " "
			}
			return s
		})
		for _, raw := range artifactURLRe.FindAllString(rest, -1) {
			link(trimURLPunct(raw), "")
		}
		text = nbURLStripRe.ReplaceAllString(rest, " ") // a URL's path is no file
	}
	for _, m := range nbFilePathRe.FindAllStringSubmatch(text, -1) {
		if !copies[uploadName(path.Base(m[1]))] {
			c.file(m[1], false, from)
		}
	}
}

func (c *artifactCollector) file(raw string, attached bool, from notebookArtifact) {
	p := strings.TrimSpace(raw)
	local := c.s.expand(p)
	internal := isIgnoredNotebookArtifact(p) || isCalicoInternalArtifactPath(p, c.s.calicoDataDir()) || isCalicoInternalArtifactPath(local, c.s.calicoDataDir())
	// An image a reply attached is kept as a copy in uploads/ (persistReplyImageFiles).
	if p == "" || internal && !(attached && isReplySnapshotImagePath(p)) {
		return
	}
	a := from
	a.Kind, a.Path, a.local = notebookArtifactKindFile, p, local
	if local != "" && !strings.HasPrefix(p, "~/") {
		a.Path = c.s.tilde(local)
	}
	a.Name = path.Base(strings.ReplaceAll(a.Path, "\\", "/"))
	if internal {
		a.Name = uploadPrefixRe.ReplaceAllString(a.Name, "")
	}
	if a.Ext = strings.ToLower(strings.TrimPrefix(path.Ext(a.Name), ".")); a.Ext != "" {
		c.add("file:"+strings.ToLower(a.Path), a)
	}
}

func (c *artifactCollector) link(raw, title, key string, from notebookArtifact) {
	u, _ := url.Parse(raw) // artifactURLKey parsed it
	at := strings.ToLower(u.Hostname() + u.Path)
	a := from
	a.Kind, a.URL, a.Name, a.Ext = notebookArtifactKindLink, raw, strings.TrimPrefix(strings.ToLower(u.Hostname()), "www."), "link"
	for _, kind := range artifactLinkKinds {
		if kind.re.MatchString(at) {
			a.Ext = kind.ext
			break
		}
	}
	title = stripMarkdownInline(title)
	if a.named = !genericLinkTitleRe.MatchString(title); a.named {
		a.Title = clipRunes(title, 64)
	} else if artifactDocRe.MatchString(at) {
		a.Title = clipRunes(artifactURLTitle(u, a.Name, a.Ext), 64)
	} else {
		return
	}
	c.add("link:"+key, a)
}

// list returns the newest limit artifacts, those of topics at work first when
// not all fit.
func (c *artifactCollector) list(limit int) []notebookArtifact {
	newestFirst := func(a, b notebookArtifact) int { return b.At.Compare(a.At) }
	slices.SortStableFunc(c.items, newestFirst)
	if len(c.items) > limit {
		slices.SortStableFunc(c.items, func(a, b notebookArtifact) int { return boolToInt(b.active) - boolToInt(a.active) })
		c.items = c.items[:limit]
		slices.SortStableFunc(c.items, newestFirst)
	}
	for i := range c.items {
		if a := &c.items[i]; a.Kind == notebookArtifactKindFile {
			a.Title = peekArtifactTitle(a.local, a.Ext, a.Name)
		}
	}
	return append([]notebookArtifact{}, c.items...)
}

func withoutFences(text string) string {
	var b strings.Builder
	fence := ""
	for line := range strings.Lines(text) {
		t := strings.TrimSpace(line)
		switch {
		case fence != "":
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
		case strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~"):
			fence = t[:3]
		default:
			b.WriteString(line)
		}
	}
	return b.String()
}

var (
	artifactURLRe = regexp.MustCompile("(?i)https?://[^\\s<>'\"`\\]}，。；：！？、）】》」』”’]+")
	// Hosts and paths of pictures, scripts, badges and the like.
	artifactNoiseRe = regexp.MustCompile(`^(localhost|127\.0\.0\.1|0\.0\.0\.0|::1|[^/]+\.local|(img\.)?shields\.io|gravatar\.com|(avatars|user-images|camo)\.githubusercontent\.com|(i\.)?imgur\.com|i\.redd\.it|pbs\.twimg\.com|images\.unsplash\.com|cdn\.jsdelivr\.net|unpkg\.com|fonts\.(googleapis|gstatic)\.com|(media\.)?giphy\.com|tenor\.com)(/|$)` +
		`|/(images?|imgs?|avatars?|emojis?|stickers|thumbnails)/|/favicon` +
		`|\.(png|jpe?g|gif|webp|svg|ico|bmp|avif|tiff|mp4|mov|webm|mkv|avi|mp3|wav|ogg|m4a|woff2?|ttf|eot|css|[mc]?js|map)$`)
	artifactDocRe = regexp.MustCompile(`/(docx?|docs|documents?|wiki|spaces|pages|(spread)?sheets?|slides|presentation|base|bitable|tables|pulls?|merge_requests|mr|issues?|design|board|whiteboard|canvas|mindnotes|notes?|notebook|file|blob|discussions)/` +
		`|^((docs|wiki|confluence)\.[^/]+|([^/]+\.)?((drive|sheets|slides)\.google\.com|notion\.(so|site)|figma\.com|miro\.com|excalidraw\.com|coda\.io|airtable\.com|linear\.app|hackmd\.io|quip\.com|overleaf\.com|arxiv\.org|atlassian\.net))/.`)
	artifactLinkKinds = []struct {
		ext string
		re  *regexp.Regexp
	}{
		{"sheet", regexp.MustCompile(`/(spread)?sheets?/|^sheets\.google\.com/`)},
		{"slide", regexp.MustCompile(`/(slides|presentation)/|^slides\.google\.com/`)},
		{"base", regexp.MustCompile(`/(base|bitable)/|^airtable\.com/`)},
		{"wiki", regexp.MustCompile(`/(wiki|spaces)/|^(wiki|confluence)\.`)},
		{"pr", regexp.MustCompile(`/(pulls?|merge_requests|mr)/`)},
		{"issue", regexp.MustCompile(`/issues?/|^linear\.app/`)},
		{"design", regexp.MustCompile(`/(design|board|whiteboard)/|^([^/]+\.)?figma\.com/|^(miro|excalidraw)\.com/`)},
		{"doc", regexp.MustCompile(`/(docx?|docs|document|notes|mindnotes)/|^docs\.google\.com/|^([^/]+\.)?notion\.(so|site)/|^hackmd\.io/`)},
	}
	opaqueSegmentRe    = regexp.MustCompile(`^\w{16,}$`)
	artifactTrackingRe = regexp.MustCompile(`(?i)^(utm_.*|from|from_source|source|ref|ref_src|fbclid|gclid|yclid|mc_[ce]id|spm|scm|share_token|share_id|doc_from|open_in_browser|from_web|fromscene|pre_pathname|si)$`)
	genericLinkTitleRe = regexp.MustCompile(`(?i)^(https?://.*|link|url|here|click here|open|view|source|docs?|链接|这里|点击查看|查看|打开|原文|来源|文档链接)?$`)
)

// artifactURLKey is what links to one page share: no fragment, no tracking
// parameters. It is empty for one that leads to no page worth listing.
func artifactURLKey(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !artifactURLRe.MatchString(raw) || artifactNoiseRe.MatchString(strings.ToLower(u.Hostname()+u.Path)) {
		return ""
	}
	q := u.Query()
	for name := range q {
		if artifactTrackingRe.MatchString(name) {
			q.Del(name)
		}
	}
	return strings.ToLower(u.Host) + strings.TrimRight(u.Path, "/") + "?" + q.Encode()
}

// trimURLPunct drops the punctuation of the sentence around a bare URL.
func trimURLPunct(raw string) string {
	for {
		s := strings.TrimRight(raw, ".,;:!?*_")
		if strings.HasSuffix(s, ")") && strings.Count(s, "(") < strings.Count(s, ")") {
			s = s[:len(s)-1]
		}
		if s == raw {
			return s
		}
		raw = s
	}
}

// artifactURLTitle names a page by its URL: repo #42 for a merge request or an
// issue, else its last readable path segment, else host · WIKI.
func artifactURLTitle(u *url.URL, host, ext string) string {
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	for len(segs) > 0 && slices.Contains([]string{"edit", "view", "preview"}, segs[len(segs)-1]) {
		segs = segs[:len(segs)-1]
	}
	if len(segs) == 0 {
		return host
	}
	last := segs[len(segs)-1]
	if _, err := strconv.Atoi(last); err == nil && (ext == "pr" || ext == "issue") {
		repo := slices.DeleteFunc(segs[:max(len(segs)-2, 0)], func(seg string) bool { return seg == "-" })
		if len(repo) > 0 {
			return repo[len(repo)-1] + " #" + last
		}
	}
	token := opaqueSegmentRe.MatchString(last) && strings.ContainsFunc(last, unicode.IsDigit) && strings.ContainsFunc(last, unicode.IsLetter)
	if len(last) < 3 || token {
		return host + " · " + strings.ToUpper(ext)
	}
	return last
}

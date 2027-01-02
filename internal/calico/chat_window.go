package calico

import (
	"cmp"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

// A window holds the turns in [Start, End), or part of a very long one. Earlier and Later are
// cursors for before (exclusive) and after (inclusive), zero at either edge.
// Start itself can be zero: a user line at the start of a log.
type turnWindow struct {
	Window    bool       `json:"window"`
	Grouped   bool       `json:"grouped"`
	Log       string     `json:"log"`
	Messages  []*Message `json:"messages"`
	Start     int64      `json:"start"`
	End       int64      `json:"end"`
	Earlier   int64      `json:"earlier"`
	Later     int64      `json:"later"`
	Continued bool       `json:"continued,omitempty"`
}

// Split only after grouping. A thousand adjacent tools can be one message.
// Start at the top so a new line at the end leaves earlier cuts in place.
type windowCut struct {
	at  int64
	pos int
}

func (t *indexedTurn) windowCuts() []windowCut {
	ms := t.shown
	cuts := []windowCut{{t.at, 0}}
	last := t.at
	for i, m := range ms {
		// groupTurn moves a wrap-up box past its work. If its line
		// precedes a cut, keep the whole run and box on the same page.
		for len(cuts) > 1 && m.at < cuts[len(cuts)-1].at {
			cuts = cuts[:len(cuts)-1]
		}
		if i-cuts[len(cuts)-1].pos >= turnPageMsgs && last < m.at && !turnBox(m) &&
			(m.Block == "" || m.Block != ms[i-1].Block) {
			cuts = append(cuts, windowCut{m.at, i})
		}
		last = max(last, m.at)
	}
	return cuts
}

func (t *indexedTurn) lastWindowPart() (msgs []*Message, earlier int64) {
	if len(t.shown) > maxTailTurnMessages {
		if cuts := t.windowCuts(); len(cuts) > 1 {
			c := cuts[len(cuts)-1]
			return t.shown[c.pos:], c.at
		}
	}
	return t.shown, 0
}

// A second tool can fold a run and bring the turn back under the size
// limit. Start new reads whole again, but still honor a previous cut.
func (t *indexedTurn) cutsFrom(dir string, at int64) []windowCut {
	whole := len(t.shown) <= maxTailTurnMessages
	if whole && (at <= t.at || len(t.shown) <= turnPageMsgs) {
		return nil
	}
	cuts := t.windowCuts()
	j, exact := slices.BinarySearchFunc(cuts, at, func(c windowCut, at int64) int { return cmp.Compare(c.at, at) })
	if !exact && (whole || dir == "after") {
		return nil
	}
	if j > 0 && (dir == "before" || !exact) {
		j--
	}
	return cuts[j:]
}

func writeLogChanged(w http.ResponseWriter, r *http.Request) {
	log.Printf("%s: log_changed", r.URL.Path)
	writeJSON(w, http.StatusConflict, map[string]any{"code": "log_changed", "error": "会话记录已更换，请重新打开会话"})
}

// window=1 uses one offset, never the unbounded legacy from=.
func windowQuery(q url.Values) (dir string, at, stop int64, ok bool) {
	for _, key := range []string{"at", "before", "after"} {
		if q.Has(key) {
			if dir != "" || len(q[key]) != 1 {
				return
			}
			dir = key
		}
	}
	if dir == "" || q.Has("from") {
		return
	}
	at, err := strconv.ParseInt(q.Get(dir), 10, 64)
	if err != nil || at < 0 {
		return
	}
	if q.Has("stop") {
		stop, err = strconv.ParseInt(q.Get("stop"), 10, 64)
		if err != nil || stop < 0 || dir == "before" || len(q["stop"]) != 1 {
			return
		}
	}
	return dir, at, stop, true
}

// A session without a turn index keeps its ordinary earlier page.
func (s *Server) writeTurnWindow(w http.ResponseWriter, r *http.Request, path, format string) bool {
	q := r.URL.Query()
	dir, at, stop, ok := windowQuery(q)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "expected one of at, before or after"})
		return true
	}
	rd := s.overviewReaderOf(path, format)
	if rd == nil {
		if q.Get("log") != "" {
			writeLogChanged(w, r)
			return true
		}
		return false
	}
	page, ok := rd.window(dir, at, stop, q.Get("log"))
	if !ok {
		writeLogChanged(w, r)
		return true
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	writeJSONETag(w, r, page)
	return true
}

// A seek (at) includes the turn containing that line, even a repeat
// folded into an earlier line. A live tail can start inside a very long
// turn. Only the part of that turn before the tail belongs on this page.
func (r *overviewReader) window(dir string, at, stop int64, token string) (turnWindow, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.readOn()
	if !r.acceptsLog(token) {
		return turnWindow{}, false
	}
	p := turnWindow{Window: true, Grouped: true, Log: r.logToken}
	if stop > 0 && at >= stop {
		p.Start, p.End, p.Later = stop, stop, stop
		p.Messages = []*Message{}
		return p, true
	}
	if dir == "before" {
		stop = at
	}
	// A page ending before the last closed turn cannot include any of
	// the open turn, even if it folds into that last one. Skip grouping it.
	turns := r.idx.turns
	if len(turns) == 0 || stop == 0 || stop > turns[len(turns)-1].at {
		turns = r.idx.all()
	}
	i, exact := slices.BinarySearchFunc(turns, at, func(t *indexedTurn, at int64) int { return cmp.Compare(t.at, at) })
	if !exact && dir == "at" && i > 0 && at < r.t.offset {
		i--
	}
	k := i
	if dir == "before" || dir == "after" && !exact {
		k--
	}
	if k >= 0 && k < len(turns) && (stop == 0 || turns[k].at < stop) {
		if cuts := turns[k].cutsFrom(dir, at); len(cuts) > 0 {
			var end int64
			if k+1 < len(turns) {
				end = turns[k+1].at
			}
			return r.partWindow(p, turns[k], k > 0, cuts, stop, end)
		}
	}
	if !exact && dir == "after" {
		return turnWindow{}, false
	}
	// An oversized turn travels alone. A page next to it never has to
	// carry it too, even if that page is a few messages short.
	lo, hi, n := i, i, 0
	take := func(t *indexedTurn, limit int) bool {
		if lo < hi && n+len(t.shown) > limit {
			return false
		}
		n += len(t.shown)
		return true
	}
	// A seek paints just the target and its context. Continuous scrolling
	// uses the usual larger page to amortize the round trip in both directions.
	if dir == "before" {
		for lo > 0 && take(turns[lo-1], earlierPage) {
			lo--
		}
	} else if i < len(turns) && (stop == 0 || turns[i].at < stop) {
		hi, n = i+1, len(turns[i].shown)
		limit := earlierPage
		if dir == "at" { // reserve the target, then a little context above it
			limit = turnPageMsgs
			above := min(limit, n+turnTailMsgs)
			for lo > 0 && take(turns[lo-1], above) {
				lo--
			}
		}
		for hi < len(turns) && (stop == 0 || turns[hi].at < stop) && take(turns[hi], limit) {
			hi++
		}
	}
	p.Messages = make([]*Message, 0, n)
	if lo < hi {
		p.Start = turns[lo].at
		if lo > 0 {
			p.Earlier = p.Start
		}
	}
	var end int64
	if hi < len(turns) {
		end = turns[hi].at
	}
	p.End = end
	if stop > 0 && (end == 0 || end > stop) {
		p.End = stop
	}
	p.Later = p.End
	for j := lo; j < hi; j++ {
		t := turns[j]
		if j+1 == hi && p.End != end {
			t = r.groupLines(t, p.End, end)
			if t == nil {
				return turnWindow{}, false
			}
		}
		p.Messages = append(p.Messages, t.shown...)
	}
	cloneTurnMessages(p.Messages)
	return p, true
}

// A cursor within a long turn names a cut. A seek or the live boundary
// may fall anywhere inside a part, even midway through a collapsed run.
func (r *overviewReader) partWindow(p turnWindow, t *indexedTurn, earlier bool, cuts []windowCut, stop, end int64) (turnWindow, bool) {
	c := cuts[0]
	p.Start, p.End, p.Continued = c.at, end, c.pos > 0
	if earlier || p.Continued {
		p.Earlier = p.Start
	}
	ms := t.shown
	if len(cuts) > 1 {
		p.End = cuts[1].at
		ms = ms[:cuts[1].pos]
	}
	if stop > 0 && (p.End == 0 || stop < p.End) {
		p.End = stop
		g := r.groupLines(t, stop, end)
		if g == nil || len(g.shown) < c.pos {
			return turnWindow{}, false
		}
		ms = g.shown
	}
	p.Later = p.End
	p.Messages = slices.Clone(ms[c.pos:])
	cloneTurnMessages(p.Messages)
	return p, true
}

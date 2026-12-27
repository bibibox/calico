package calico

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"log"
	"maps"
	"net/http"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// GET /api/super/today?date=YYYY-MM-DD is one local day of the main chat, for
// the Today page: its conversations, grouped as the notebook groups them, with
// those closed or delivered that day apart, and the patrols that found nothing.
// The current day also has what waits on the human, as the pending bar and the
// notebook show it, and the timers still to run. It only reads.

type todayView struct {
	Date     string `json:"date"`
	IsToday  bool   `json:"is_today"`
	PrevDate string `json:"prev_date"`
	NextDate string `json:"next_date,omitempty"` // none from the current day on
	// EndsAt is when the current day is over, as the Hub's clock goes: time to ask again.
	EndsAt *time.Time `json:"ends_at,omitempty"`
	// Needs is what waits on the human now (todayNeeds).
	Needs           []PendingItem `json:"needs"`
	Recent          []todayRow    `json:"recent"`
	Done            []todayRow    `json:"done"`
	RemainingTimers []todayTimer  `json:"remaining_timers"`
	Quiet           []todayQuiet  `json:"quiet"`
	Stats           todayStats    `json:"stats"`
}

// todayRow is a conversation that moved that day, or a row the Hub itself
// posted for the human (Event).
type todayRow struct {
	Topic string `json:"topic,omitempty"`
	Title string `json:"title"`
	// RootID opens the conversation; without one, LatestID in the main chat is
	// all there is.
	RootID    string          `json:"root_id,omitempty"`
	LatestID  string          `json:"latest_id"`
	LatestAt  time.Time       `json:"latest_at"`
	Time      string          `json:"time"` // LatestAt as the Hub's clock read
	Summary   string          `json:"summary,omitempty"`
	ErrorKind string          `json:"error_kind,omitempty"` // what its failed worker ran into (todayErrorKind)
	Status    string          `json:"status"`               // attn | running | unread | active | done
	Unread    bool            `json:"unread,omitempty"`
	Closed    bool            `json:"closed,omitempty"`
	Event     string          `json:"event,omitempty"` // reminder | error | blocked: Title is the event's stored text
	Artifacts []todayArtifact `json:"artifacts,omitempty"`
}

type todayArtifact struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"` // its link's text, when that says more than Name
	Ext     string `json:"ext,omitempty"`
	EntryID string `json:"entry_id"`
}

type todayTimer struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind,omitempty"` // reminder
	Time    string    `json:"time"`
	NextRun time.Time `json:"next_run"`
	Title   string    `json:"title"`
	Spec    string    `json:"spec"`
	Topic   string    `json:"topic,omitempty"`
}

type todayQuiet struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind,omitempty"` // an official routine's
	Title      string    `json:"title"`
	Topic      string    `json:"topic,omitempty"`
	Time       string    `json:"time"`
	FiredAt    time.Time `json:"fired_at"`
	ReasonKind string    `json:"reason_kind,omitempty"` // check_cmd | silent_run | no_signals | dream_skipped
	Reason     string    `json:"reason,omitempty"`      // what the run itself said, without a kind
}

type todayStats struct {
	OpenPendingCount  int  `json:"open_pending_count"` // what the pending bar counts, all in Needs
	ActiveWorkerCount int  `json:"active_worker_count"`
	WrappedUp         bool `json:"wrapped_up"` // something got done and nothing more is due today
}

const (
	todayArtifactsPerRow = 6
	todaySummaryRunes    = 110
	todayTitleRunes      = 80
)

func (s *Server) superToday(w http.ResponseWriter, r *http.Request) {
	if s.sup == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "super unavailable"})
		return
	}
	now := s.sup.now()
	day, _ := time.Parse(time.DateOnly, now.Format(time.DateOnly))
	if raw := strings.TrimSpace(r.URL.Query().Get("date")); raw != "" {
		var err error
		if day, err = time.Parse(time.DateOnly, raw); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "date must be YYYY-MM-DD"})
			return
		}
	}
	v, err := s.today(r.Context(), day, now)
	if err != nil {
		log.Printf("today: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not read the day"})
		return
	}
	writeJSONETag(w, r, v)
}

// localDayStart is when the calendar day starts in loc. Clocks can skip
// midnight or strike it twice, so it looks for the first minute of that date.
func localDayStart(day time.Time, loc *time.Location) time.Time {
	date := day.Format(time.DateOnly)
	before := time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, loc).Add(-24 * time.Hour)
	at := func(min int) time.Time { return before.Add(time.Duration(min) * time.Minute) }
	return at(sort.Search(24*60, func(min int) bool { return at(min).Format(time.DateOnly) >= date }))
}

func (s *Server) today(ctx context.Context, day, now time.Time) (todayView, error) {
	sp, loc := s.sup, now.Location()
	start, end := localDayStart(day, loc), localDayStart(day.AddDate(0, 0, 1), loc)
	inDay := func(t time.Time) bool { return !t.Before(start) && t.Before(end) }
	v := todayView{
		Date: day.Format(time.DateOnly), IsToday: inDay(now), PrevDate: day.AddDate(0, 0, -1).Format(time.DateOnly),
		Needs: []PendingItem{}, Recent: []todayRow{}, Done: []todayRow{}, RemainingTimers: []todayTimer{}, Quiet: []todayQuiet{},
	}
	if !now.Before(end) {
		v.NextDate = day.AddDate(0, 0, 1).Format(time.DateOnly)
	}
	var asks []PendingItem
	if v.IsToday {
		v.EndsAt = &end
		asks = s.paneAsks(ctx)
	}

	sp.mu.Lock()
	if sp.st == nil {
		sp.mu.Unlock()
		return v, nil
	}
	st, cached := sp.snapshotMessagesLocked()
	revision := sp.topicRevisionLocked()
	meta := maps.Clone(sp.st.TopicMeta)
	v.Quiet = append(v.Quiet, todayQuietRuns(sp.st, inDay, loc)...)
	// What live workers do counts for the current day alone.
	activity, failure, onPane := map[string]string{}, map[string]string{}, map[string]string{}
	if v.IsToday {
		v.RemainingTimers = append(v.RemainingTimers, todayTimers(sp.st.Timers, now, end)...)
		for _, w := range sp.st.Workers {
			if w != nil && !w.Ended && !w.Stopped && !w.Hibernating {
				activity[w.Name] = sp.workerDisplayStatusLocked(w, "", now).status
				failure[w.Name] = w.LastError
				if w.PaneID != "" {
					onPane[w.PaneID] = w.Name
				}
			}
		}
	}
	sp.mu.Unlock()
	closedTopics := normalizeClosedTopics(st.ClosedTopics)

	needsID, needsTopic := map[string]bool{}, map[string]bool{}
	if v.IsToday {
		needs, todos, bar := s.todayNeeds(ctx, st, cached, revision, asks, onPane, activity, now)
		v.Needs = append(append(v.Needs, needs...), todos...)
		v.Stats.OpenPendingCount = bar
		for _, p := range needs { // a to-do leaves its topic alone, as in the notebook
			needsID[p.ID] = true
			if key := normalizeTopicKey(p.Topic); key != "" {
				needsTopic[key] = true
			}
		}
	}

	h := indexHistory(st, cached)
	inDayID := map[string]bool{}
	var msgs, events []*Entry
	take := func(e *Entry) {
		if !entryInThread(e, mainThread) || !inDay(e.At) || inDayID[e.ID] {
			return
		}
		inDayID[e.ID] = true
		if held := h.entries[e.ID]; held != nil {
			e = held // newer than its row
		}
		if h.entries[e.ID] = e; e.Role == "event" {
			events = append(events, e)
		} else {
			msgs = append(msgs, e)
		}
	}
	for _, e := range st.Entries {
		take(e)
	}
	rdb := sp.readDB()
	if rdb != nil {
		if err := loadEntryRows(rdb, `SELECT data, source_label, source_url, source_handoff FROM entries WHERE at >= ? AND at < ?`,
			take, start.Unix(), end.Unix()); err != nil {
			return v, err
		}
	}
	// A reply that quotes nothing still belongs to the message it answers.
	unquoted := map[string]bool{}
	for i, e := range msgs {
		if e.Re == nil && e.TurnOrigin != "" {
			linked := *e
			linked.Re = &Quote{Entry: e.TurnOrigin}
			msgs[i], h.entries[e.ID], unquoted[e.ID] = &linked, &linked, true
		}
	}
	var closing []string // the last messages of topics closed that day, maybe older
	for key, id := range closedTopics {
		if id != "" && inDay(meta[key].ClosedAt) {
			closing = append(closing, id)
		}
	}
	entries, err := h.withOrigins(ctx, rdb, st, msgs, closing)
	if err != nil {
		return v, err
	}

	var waiting map[string]WaitingTimerView
	if v.IsToday {
		waiting = activeWaitingTimersByTopic(st)
	}
	// As in calicoReplyAnswersChatTrigger, a later reply tied to no message
	// answers what was said before it, but for another topic's.
	answered := func(u *Entry, topic string) bool {
		return u.SilentAck || slices.ContainsFunc(msgs, func(c *Entry) bool {
			return isCalicoChatReplyEntry(c) && c.Re == nil && compareEntryID(c.ID, u.ID) > 0 && !topicsConflict(c.Topic, topic)
		})
	}
	owed := false // a message of the human's still waits for its answer
	for _, g := range buildTopicGroups(entries, st.Workers) {
		row := todayRow{Topic: g.Topic, Title: g.Title, RootID: g.RootID}
		var said, all []*Entry
		quoted := false
		for _, id := range g.EntryIDs {
			e := h.entries[id]
			all = append(all, e)
			quoted = quoted || e.Re != nil && !unquoted[id]
			if inDayID[id] {
				said = append(said, e)
			}
		}
		attn, running := needsTopic[normalizeTopicKey(g.Topic)] || slices.ContainsFunc(g.EntryIDs, func(id string) bool { return needsID[id] }), false
		for _, name := range g.Workers {
			if !g.WorkerLinks[name].Owns {
				continue
			}
			active, stuck := todayWorker(activity[name])
			if active {
				g.ActiveWorkers = append(g.ActiveWorkers, name)
			}
			attn, running = attn || stuck, running || active
			if activity[name] == workerStatusError {
				row.ErrorKind = todayErrorKind(failure[name])
			}
		}
		_, g.HasWaitingTimer = waiting[normalizeTopicKey(g.Topic)]
		closedID, _ := lookupClosedTopicEntryID(closedTopics, g.Topic, g.RootID)
		about := meta[cleanClosedTopicKey(cmp.Or(g.Topic, g.RootID))]
		// A topic closed before its time was kept closed with its last message.
		row.Closed = isTopicClosed(g, closedTopics) && (inDay(about.ClosedAt) || about.ClosedAt.IsZero() && inDayID[closedID])
		if len(said) == 0 && !row.Closed ||
			g.Topic == "" && g.TotalCount == 1 && said != nil && said[0].Role == "user" && todayPoint(said[0].Text) == "" {
			continue
		}
		if g.Topic != "" {
			row.RootID = g.EntryIDs[0] // the chain's first may be of another topic
		} else if len(all) > 1 && !quoted {
			row.RootID = "" // a conversation only here
		}
		if len(said) == 0 {
			said = all
		}
		last := said[len(said)-1]
		row.LatestID, row.LatestAt = last.ID, last.At
		if row.Closed && about.ClosedAt.After(last.At) {
			row.LatestAt = about.ClosedAt.In(loc)
		}
		row.Summary = todaySummary(g, said)
		if about.Summary != "" && about.UpdatedAt.Before(end) {
			row.Summary = about.Summary
		}
		row.Artifacts = s.todayArtifacts(said)
		if g.Topic == "" && g.Title != "📎" && cleanSearchReplySnippet(&Entry{Text: g.Title}) == "" { // code or a picture alone
			row.Title = ""
			if len(row.Artifacts) > 0 {
				row.Title = row.Artifacts[0].Name
			}
			if row.Title = cmp.Or(row.Title, row.Summary, last.ID); row.Title == row.Summary {
				row.Summary = ""
			}
		}
		row.Unread = v.IsToday && !row.Closed && topicUnread(&g, st)
		asked := !row.Closed && last.Role == "user" && todayPoint(userEntryQuotePreview(last)) != "" && !answered(last, g.Topic)
		owed = owed || asked
		switch {
		case row.Closed, len(row.Artifacts) > 0 && !attn && !running && !asked:
			row.Status = "done"
		case attn:
			row.Status = "attn"
		case running:
			row.Status = "running"
		}
		v.add(row, loc)
	}
	for _, e := range events {
		// Of the Hub's own rows, those that count as unread like a reply; not
		// how dreaming went.
		c := classifyMain(e)
		if !c.CountsAsUnread || c.Kind != entryKindReminder && strings.Contains(e.Text, "整理记忆") {
			continue
		}
		event := e.Tone
		if c.Kind == entryKindReminder {
			event = "reminder"
		}
		read := idNum(st.LastReadEntryID)
		v.add(todayRow{
			Title: clipRunes(oneLine(pendingLinkRe.ReplaceAllString(e.Text, "$1")), 240), Event: event,
			LatestID: e.ID, LatestAt: e.At,
			Unread: v.IsToday && read > 0 && idNum(e.ID) > read && !readAheadHas(st.readAhead, e.ID),
		}, loc)
	}
	for _, rows := range [][]todayRow{v.Recent, v.Done} {
		slices.SortFunc(rows, func(a, b todayRow) int {
			return cmp.Or(b.LatestAt.Compare(a.LatestAt), compareEntryID(b.LatestID, a.LatestID))
		})
	}

	for _, status := range activity {
		if active, _ := todayWorker(status); active {
			v.Stats.ActiveWorkerCount++
		}
	}
	dueToday := func(p PendingItem) bool { return p.RemindAt != nil && p.RemindAt.Before(end) }
	v.Stats.WrappedUp = v.IsToday && len(v.Done) > 0 && !owed && v.Stats.OpenPendingCount+v.Stats.ActiveWorkerCount+len(v.RemainingTimers) == 0 &&
		!slices.ContainsFunc(v.Needs, dueToday) && !slices.ContainsFunc(v.Recent, func(r todayRow) bool { return r.Status != "active" })
	return v, nil
}

// todayWorker reads a worker's status as the notebook does for its topic
// (projectTopicsWithBusy).
func todayWorker(status string) (active, stuck bool) {
	switch status {
	case workerStatusBlocked, workerStatusError:
		return true, true
	case workerStatusWorking, workerStatusStarting, workerStatusWaiting, workerStatusRetrying:
		return true, false
	}
	return false, false
}

// add puts row among what is done or what else happened, its status filled in.
func (v *todayView) add(row todayRow, loc *time.Location) {
	row.Time = row.LatestAt.In(loc).Format("15:04")
	switch {
	case row.Status == "done":
		v.Done = append(v.Done, row)
		return
	case row.Status != "":
	case row.Unread:
		row.Status = "unread"
	default:
		row.Status = "active"
	}
	v.Recent = append(v.Recent, row)
}

// withOrigins is msgs, the entries named by ids and every message those go back
// to, oldest first: what they answer, and what their workers were sent for. As
// in loadEntryLinks, going back ends at a message that names its topic.
func (h historySnapshot) withOrigins(ctx context.Context, db *sql.DB, st *State, msgs []*Entry, ids []string) ([]*Entry, error) {
	roots := slices.Clone(ids)
	for _, e := range msgs {
		if roots = append(roots, e.ID); e.Re != nil {
			roots = append(roots, e.Re.Entry)
		}
	}
	if err := h.loadEntryLinks(ctx, db, st, roots); err != nil {
		return nil, err
	}
	next := slices.Clone(msgs)
	for _, id := range ids {
		next = append(next, h.entries[id])
	}
	seen, own := map[string]bool{}, len(next)
	var out []*Entry
	for i := 0; i < len(next); i++ {
		e := next[i]
		if !entryInThread(e, mainThread) || seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		out = append(out, e)
		if e.Re == nil || i >= own && e.Topic != "" {
			continue
		}
		next = append(next, h.entries[e.Re.Entry])
		if w := st.Workers[e.Re.Worker]; w != nil {
			next = append(next, h.entries[w.OriginEntry])
		}
	}
	slices.SortFunc(out, func(a, b *Entry) int { return compareEntryID(a.ID, b.ID) })
	return out, nil
}

// todayNeeds is what waits on the human: what the pending bar shows, bar of
// them in all, and the older decisions the notebook still marks on their
// topics, in the bar's order (todoQueue); apart, the notebook's to-dos.
func (s *Server) todayNeeds(ctx context.Context, st *State, cached map[string]*Entry, revision topicRevision, asks []PendingItem, onPane, activity map[string]string, now time.Time) (needs, todos []PendingItem, bar int) {
	sp := s.sup
	asks = slices.Clone(asks) // the state snapshot's
	h := indexHistory(st, cached)
	roots := pendingHistoryRoots(st)
	for _, p := range asks {
		if w := st.Workers[onPane[p.PaneID]]; w != nil {
			roots = append(roots, w.OriginEntry)
		}
	}
	// As in GET /api/super, a failed read leaves the working set to go by.
	_ = h.loadEntryLinks(ctx, sp.readDB(), st, roots)
	history := h.reader(st.Workers)
	for i, p := range asks {
		if p.Ask != nil { // the page has the dialog itself in its state
			p.Summary, p.Ask = clipRunes(oneLine(cmp.Or(p.Ask.Question, p.Ask.Title)), todaySummaryRunes), nil
		}
		if w := st.Workers[onPane[p.PaneID]]; w != nil {
			p.Topic = cmp.Or(cleanTopic(w.Topic), history.topic(h.entries[w.OriginEntry]))
		}
		asks[i] = p
	}
	var open []PendingItem
	open, todos, _ = pendingAndTodosForThread(st, mainThread, now, pendingMaxAge, history.entry)
	bar = len(asks) + len(open)
	sig := memoryTasksDirSig(sp.memDir())
	groups, week := sp.topicGroupsAndPending7d(ctx, st, revision, h, now, sp.topicTaskRefs(sig), sig)
	week = slices.DeleteFunc(slices.Clone(week), func(p PendingItem) bool {
		return p.Kind != "opt" || st.Dismissed[p.ID] || slices.ContainsFunc(open, func(o PendingItem) bool { return o.ID == p.ID })
	})
	topics, threads := projectTopicsWithBusy(groups, now, st, week, topicBusyMap{}, activity, nil)
	for _, p := range week {
		if slices.ContainsFunc(slices.Concat(topics, threads), func(g SuperTopicView) bool { return slices.Contains(g.PendingIDs, p.ID) }) {
			open = append(open, p)
		}
	}
	return todoQueue(asks, open), todos, bar
}

// todayArtifacts are the files a day's replies handed over, newest first: the
// attached ones, then those the text says it made (projectDeliveryScan).
func (s *Server) todayArtifacts(said []*Entry) []todayArtifact {
	var out []todayArtifact
	seen := map[string]bool{}
	for _, e := range slices.Backward(said) {
		if e.Role != "calico" {
			continue
		}
		add := func(p, title string) {
			p = s.tilde(s.expand(p))
			name := path.Base(strings.ReplaceAll(p, "\\", "/"))
			if isReplySnapshotImagePath(p) {
				name = uploadPrefixRe.ReplaceAllString(name, "") // a picture is attached as a copy
			}
			if title == name {
				title = ""
			}
			// The text may name the file an attached copy was made of.
			if len(out) < todayArtifactsPerRow && !seen[p] && !seen[e.ID+uploadName(name)] {
				seen[p], seen[e.ID+uploadName(name)] = true, true
				out = append(out, todayArtifact{Path: p, Name: name, Title: title, Ext: strings.ToLower(strings.TrimPrefix(path.Ext(name), ".")), EntryID: e.ID})
			}
		}
		for _, p := range e.Files {
			if !isIgnoredNotebookArtifact(p) && !isCalicoInternalArtifactPath(p, s.calicoDataDir()) || isReplySnapshotImagePath(p) {
				add(p, "")
			}
		}
		for _, d := range projectDeliveryScan(e.Text, true) {
			if !isCalicoInternalArtifactPath(d.Path, s.calicoDataDir()) {
				add(d.Path, d.Title)
			}
		}
	}
	return out
}

// todayTimers are the timers still to run before end, soonest first; a card's
// reminder shows on the card.
func todayTimers(timers []*Timer, now, end time.Time) []todayTimer {
	var due []*Timer
	for _, t := range timers {
		if t != nil && t.Enabled && t.For == "" && !t.NextRun.Before(now) && t.NextRun.Before(end) {
			due = append(due, t)
		}
	}
	var out []todayTimer
	for _, t := range sortedTimers(due) {
		next := t.NextRun.In(now.Location())
		out = append(out, todayTimer{
			ID: t.ID, Kind: t.Kind, Time: next.Format("15:04"), NextRun: next,
			Title: cmp.Or(clipRunes(stripMarkdownInline(t.Text), todayTitleRunes), t.Topic), Spec: t.Spec, Topic: cleanTopic(t.Topic),
		})
	}
	return out
}

// todayQuietRuns are the day's timer runs with nothing to tell, newest first:
// silent ones, and an official routine's skipped ones. A custom timer's skipped
// run was called off, and a card's reminder ends silently with its card.
func todayQuietRuns(st *State, inDay func(time.Time) bool, loc *time.Location) []todayQuiet {
	var out []todayQuiet
	take := func(t *Timer, q todayQuiet) {
		for _, r := range t.Runs {
			skipped := r.Status == timerRunStatusSkipped && q.Kind != ""
			if r.EntryID != "" || !skipped && r.Status != timerRunStatusSilent || !inDay(r.FiredAt) {
				continue
			}
			q.FiredAt = r.FiredAt.In(loc)
			q.Time, q.ReasonKind, q.Reason = q.FiredAt.Format("15:04"), "", ""
			switch {
			case strings.Contains(r.Summary, "check_cmd"):
				q.ReasonKind = "check_cmd"
			case skipped && q.Kind == routineDream:
				q.ReasonKind = "dream_skipped"
			case skipped:
				q.ReasonKind = "no_signals"
			default:
				if q.Reason = todayGist(r.Summary, todayTitleRunes); q.Reason == "" {
					q.ReasonKind = "silent_run"
				}
			}
			out = append(out, q)
		}
	}
	for _, t := range st.Timers {
		if t != nil && t.For == "" {
			topic := cleanTopic(t.Topic)
			take(t, todayQuiet{ID: t.ID, Title: cmp.Or(todayGist(t.Text, todayTitleRunes), topic, t.ID), Topic: topic})
		}
	}
	for _, def := range builtinTimerRegistry {
		if t := st.BuiltinTimers[def.Kind]; t != nil {
			take(t, todayQuiet{ID: builtinTimerID(def.Kind), Kind: def.Kind, Title: def.Label})
		}
	}
	slices.SortStableFunc(out, func(a, b todayQuiet) int { return b.FiredAt.Compare(a.FiredAt) })
	return out
}

// todaySigLocked changes with what only GET /api/super/today shows: timers,
// their runs, and topics' summaries and closing times. Caller holds sp.mu.
func (sp *Super) todaySigLocked() string {
	var b []byte
	put := func(fields ...string) {
		for _, f := range fields {
			b = append(append(b, f...), 0)
		}
	}
	at := func(t time.Time) { b = append(strconv.AppendInt(b, t.UnixMilli(), 36), 0) }
	timer := func(t *Timer) {
		if t == nil {
			return
		}
		put(t.ID, t.Kind, t.Text, t.Topic, t.Spec, t.For, strconv.FormatBool(t.Enabled))
		at(t.NextRun)
		for i := range t.Runs {
			r := &t.Runs[i]
			at(r.FiredAt)
			put(r.Status, r.EntryID, r.Summary)
		}
	}
	for _, t := range sp.st.Timers {
		timer(t)
	}
	for _, def := range builtinTimerRegistry {
		timer(sp.st.BuiltinTimers[def.Kind])
	}
	for _, key := range slices.Sorted(maps.Keys(sp.st.TopicMeta)) {
		m := sp.st.TopicMeta[key]
		put(key, m.Summary)
		at(m.ClosedAt)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:6])
}

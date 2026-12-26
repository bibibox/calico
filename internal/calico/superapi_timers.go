package calico

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Scheduled timer APIs (`GET/POST /api/super/timers`, `PATCH /api/super/timers/{id}`, `POST /api/super/timers/{id}/delete`, `POST /api/super/timers/{id}/run`).

func (s *Server) superTimers(w http.ResponseWriter, r *http.Request) {
	sp := s.sup
	now := sp.now()
	sp.mu.Lock()
	sorted := sortedTimers(sp.st.Timers)
	all := make([]*Timer, len(sorted))
	for i, t := range sorted {
		all[i] = cloneTimer(t)
	}
	builtinTimers := sp.builtinTimersSnapshotLocked(now)
	routineRuns := sp.routineRunsSnapshotLocked()
	sp.mu.Unlock()

	q := r.URL.Query()
	endedOnly := q.Get("ended_only") == "1" || q.Get("ended_only") == "true"
	rawEndedLimit := strings.TrimSpace(q.Get("ended_limit"))
	if !endedOnly && rawEndedLimit == "" {
		writeJSONETag(w, r, map[string]any{
			"timers":         all,
			"builtin_timers": builtinTimers,
			"routine_runs":   routineRuns,
		})
		return
	}

	active := make([]*Timer, 0, len(all))
	ended := make([]*Timer, 0, len(all))
	for _, t := range all {
		if t.Enabled {
			active = append(active, t)
		} else {
			ended = append(ended, t)
		}
	}
	endedLimit := 40
	if rawEndedLimit != "" {
		if n, err := strconv.Atoi(rawEndedLimit); err == nil && n >= 0 {
			endedLimit = n
		}
	}
	if endedLimit > 200 {
		endedLimit = 200
	}
	endedOffset, _ := strconv.Atoi(strings.TrimSpace(q.Get("ended_offset")))
	if endedOffset < 0 {
		endedOffset = 0
	}
	if endedOffset > len(ended) {
		endedOffset = len(ended)
	}
	endedEnd := endedOffset + endedLimit
	if endedEnd > len(ended) {
		endedEnd = len(ended)
	}
	endedSlice := ended[endedOffset:endedEnd]
	hasMore := endedEnd < len(ended)

	if endedOnly {
		writeJSONETag(w, r, map[string]any{
			"ended":          endedSlice,
			"active_count":   len(active),
			"ended_count":    len(ended),
			"ended_offset":   endedOffset,
			"ended_limit":    endedLimit,
			"ended_has_more": hasMore,
		})
		return
	}
	combined := make([]*Timer, 0, len(active)+len(endedSlice))
	combined = append(combined, active...)
	combined = append(combined, endedSlice...)
	writeJSONETag(w, r, map[string]any{
		"timers":         combined,
		"builtin_timers": builtinTimers,
		"active_count":   len(active),
		"ended_count":    len(ended),
		"ended_has_more": hasMore,
		"routine_runs":   routineRuns,
	})
}

func sortedTimers(ts []*Timer) []*Timer {
	out := slices.Clone(ts)
	endAt := func(t *Timer) time.Time {
		if t.LastRun != nil && !t.LastRun.IsZero() {
			return *t.LastRun
		}
		return t.NextRun
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Enabled != b.Enabled {
			return a.Enabled
		}
		if a.Enabled {
			if a.NextRun.IsZero() != b.NextRun.IsZero() {
				return !a.NextRun.IsZero()
			}
			if !a.NextRun.Equal(b.NextRun) {
				return a.NextRun.Before(b.NextRun)
			}
			return idNum(a.ID) < idNum(b.ID)
		}
		ta, tb := endAt(a), endAt(b)
		if ta.IsZero() != tb.IsZero() {
			return !ta.IsZero()
		}
		if !ta.Equal(tb) {
			return ta.After(tb)
		}
		return idNum(a.ID) > idNum(b.ID)
	})
	return out
}

func (s *Server) superAddTimer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Spec   string `json:"spec"`
		Text   string `json:"text"`
		Thread string `json:"thread"`
		Target string `json:"target"`
		Topic  string `json:"topic"`
		Owner  string `json:"owner"`
		Kind   string `json:"kind"` // "" or reminder (no target)
		// A reminder's whole session link token, kept apart from text.
		SessionLink string `json:"session_link"`
		// CheckCmd: a local pre-check run before waking Calico (timer_check.go).
		CheckCmd string `json:"check_cmd"`
		// For: the open --check/--opt card this timer reminds about.
		For string `json:"for"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Kind != "" && (body.Kind != timerKindReminder || body.Target != "") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "kind must be reminder, with no target"})
		return
	}
	link := strings.TrimSpace(body.SessionLink)
	if link != "" && (body.Kind != timerKindReminder || sessionRefTokenRe.FindString(link) != link) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "session_link must be one session link on a reminder"})
		return
	}
	checkCmd := strings.TrimSpace(body.CheckCmd)
	if checkCmd != "" {
		if !s.checkTimerCheckCmd(w, r, checkCmd) {
			return
		}
		if body.Kind == timerKindReminder {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": errReminderCheckCmd})
			return
		}
	}
	rawFor := strings.TrimSpace(body.For)
	if rawFor != "" && body.Kind == timerKindReminder {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": errReminderFor})
		return
	}
	topic, err := normalizeTopicInput(body.Topic)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	sp := s.sup
	next, err := parseSpec(body.Spec, sp.now())
	if err != nil || strings.TrimSpace(body.Text) == "" {
		msg := "text is required"
		if err != nil {
			msg = err.Error()
		}
		writeJSON(w, 400, map[string]any{"error": msg})
		return
	}
	if body.Thread == "" {
		body.Thread = mainThread
	}
	if body.Kind == timerKindReminder {
		body.Owner = "you" // a reminder is the human's: never captures Calico's active topic
	}
	sp.mu.Lock()
	target, targetID, err := sp.timerTargetLocked(body.Target)
	if err != nil {
		sp.mu.Unlock()
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	var forAnchor string
	if rawFor != "" {
		if forAnchor = sp.liveAnchorLocked(rawFor); forAnchor == "" {
			sp.mu.Unlock()
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": errTimerForClosed})
			return
		}
	}
	if topic == "" && (body.Owner == "" || isRouterCreatedBy(body.Owner)) {
		topic = sp.captureActiveTurnTopicLocked(body.Thread)
	}
	t := &Timer{ID: sp.st.nextID("m"), Spec: strings.TrimSpace(body.Spec), Thread: body.Thread, Target: target, TargetID: targetID,
		Topic: topic, Text: body.Text, SessionLink: link, CheckCmd: checkCmd, For: forAnchor, NextRun: next, Enabled: true, Owner: body.Owner, Kind: body.Kind}
	sp.st.Timers = append(sp.st.Timers, t)
	if isActiveOneShotTimer(t) && normalizeThreadID(t.Thread) == mainThread && t.Topic != "" {
		sp.reviveClosedTopicLocked(t.Topic, "", "", true)
	}
	sp.changedLocked()
	view := cloneTimer(t)
	sp.mu.Unlock()
	writeJSON(w, 200, view)
}

const (
	errReminderCheckCmd = "check_cmd is for timers that wake Calico, not reminders"
	errReminderFor      = "for is for timers that wake Calico, not reminders"
	errTimerForClosed   = "for must reference an open --check or --opt card"
)

// checkTimerCheckCmd reports whether r may set check_cmd, a shell command the
// Hub runs: only its own computer's CLI may. It answers the request if not.
func (s *Server) checkTimerCheckCmd(w http.ResponseWriter, r *http.Request, cmd string) bool {
	if !s.localCLIMaster(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"code":  "local_cli_required",
			"error": "check_cmd requires the local Hub token (local CLI only)",
		})
		return false
	}
	if len(cmd) > timerCheckCmdMaxBytes {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": fmt.Sprintf("check_cmd exceeds %d bytes", timerCheckCmdMaxBytes),
		})
		return false
	}
	return true
}

// timerTargetLocked resolves a timer's target: a worker ID means that run only.
func (sp *Super) timerTargetLocked(ref string) (name, id string, err error) {
	if !workerIDRe.MatchString(ref) {
		return ref, "", nil
	}
	wk := sp.lookupWorkerLocked(ref)
	if wk == nil {
		return "", "", errors.New(ref + " is not a current worker run")
	}
	return wk.Name, wk.ID, nil
}

// superUpdateTimer changes the fields sent, keeping the timer's ID and run
// history. A new spec starts an ended timer again.
func (s *Server) superUpdateTimer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if isBuiltinTimerID(id) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "cannot update built-in timer"})
		return
	}
	var body timerUpdate
	if !decode(w, r, &body) {
		return
	}
	fail := func(msg string) { writeJSON(w, http.StatusBadRequest, map[string]any{"error": msg}) }
	for _, f := range []*string{body.Spec, body.Text, body.Thread, body.Target, body.CheckCmd, body.For} {
		if f != nil {
			*f = strings.TrimSpace(*f)
		}
	}
	if body == (timerUpdate{}) {
		fail("at least one field to update is required")
		return
	}
	if body.CheckCmd != nil && !s.checkTimerCheckCmd(w, r, *body.CheckCmd) {
		return
	}
	if body.Text != nil && *body.Text == "" {
		fail("text cannot be empty")
		return
	}
	var next time.Time
	if body.Spec != nil {
		var err error
		if next, err = parseSpec(*body.Spec, time.Now()); err != nil {
			fail(err.Error())
			return
		}
	}
	if body.Topic != nil {
		topic, err := normalizeTopicInput(*body.Topic)
		if err != nil {
			fail(err.Error())
			return
		}
		body.Topic = &topic
	}
	code, res := s.sup.updateTimer(id, body, next, s.localCLIMaster(r))
	writeJSON(w, code, res)
}

type timerUpdate struct {
	Spec     *string `json:"spec"`
	Text     *string `json:"text"`
	Thread   *string `json:"thread"`
	Target   *string `json:"target"`
	Topic    *string `json:"topic"`
	CheckCmd *string `json:"check_cmd"`
	For      *string `json:"for"`
}

// updateTimer applies u, whose spec next runs at next, and returns the answer.
func (sp *Super) updateTimer(id string, u timerUpdate, next time.Time, localCLI bool) (int, any) {
	fail := func(code int, msg string) (int, any) { return code, map[string]any{"error": msg} }
	sp.mu.Lock()
	defer sp.mu.Unlock()
	t := sp.findTimerLocked(id)
	switch {
	case t == nil:
		return fail(http.StatusNotFound, "no timer "+id)
	case t.CheckCmd != "" && !localCLI:
		// When its command runs and who gets the output stay with that CLI too.
		return http.StatusForbidden, map[string]any{"code": "local_cli_required", "error": "this timer has a check_cmd: only the local CLI may change it"}
	case sp.timerCheckInFlight[id]:
		return fail(http.StatusConflict, "timer "+id+" is running its check_cmd; retry in a moment")
	case t.Kind == timerKindReminder && (u.CheckCmd != nil && *u.CheckCmd != "" || u.Target != nil && *u.Target != ""):
		return fail(http.StatusBadRequest, "a reminder is for you: it takes no check_cmd or target")
	case t.Kind == timerKindReminder && u.For != nil && *u.For != "":
		return fail(http.StatusBadRequest, errReminderFor)
	}
	forID := t.For
	if u.For != nil {
		forID = *u.For
	}
	if forID != "" && (u.For != nil || u.Spec != nil) {
		// A closed card voids its reminder, so rescheduling one would never fire.
		anchor := sp.liveAnchorLocked(forID)
		switch {
		case anchor == "" && u.For != nil:
			return fail(http.StatusBadRequest, errTimerForClosed)
		case anchor == "":
			return fail(http.StatusConflict, "timer "+id+" is linked to "+forID+", which is closed; add a new timer instead")
		}
		forID = anchor
	}
	if u.Target != nil {
		name, runID, err := sp.timerTargetLocked(*u.Target)
		if err != nil {
			return fail(http.StatusBadRequest, err.Error())
		}
		t.Target, t.TargetID = name, runID
	}
	if u.Spec != nil {
		t.Spec, t.NextRun, t.Enabled = *u.Spec, next, true
	}
	if u.Text != nil {
		t.Text = *u.Text
	}
	if u.Thread != nil {
		t.Thread = orStr(*u.Thread, mainThread)
	}
	if u.Topic != nil {
		t.Topic = *u.Topic
	}
	if u.CheckCmd != nil {
		t.CheckCmd = *u.CheckCmd
	}
	t.For = forID
	if isActiveOneShotTimer(t) && normalizeThreadID(t.Thread) == mainThread && t.Topic != "" {
		sp.reviveClosedTopicLocked(t.Topic, "", "", true)
	}
	sp.changedLocked()
	return http.StatusOK, cloneTimer(t)
}

func (s *Server) superDeleteTimer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if isBuiltinTimerID(id) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "cannot delete built-in timer"})
		return
	}
	sp := s.sup
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for i, t := range sp.st.Timers {
		if t.ID == id {
			sp.st.Timers = append(sp.st.Timers[:i], sp.st.Timers[i+1:]...)
			sp.deletedTimers = append(sp.deletedTimers, id)
			sp.changedLocked()
			writeJSON(w, 200, map[string]any{"ok": true})
			return
		}
	}
	writeJSON(w, 404, map[string]any{"error": "no timer " + id})
}

func (s *Server) superRunTimer(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimSpace(r.PathValue("id"))
	kind, ok := resolveBuiltinRoutineKind(rawID)
	if !ok {
		if rawID == routineDream || rawID == builtinTimerID(routineDream) || rawID == "routine:"+routineDream {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "use POST /api/super/dream to run nightly dream"})
			return
		}
		s.sup.mu.Lock()
		known := s.sup.findTimerLocked(rawID) != nil
		s.sup.mu.Unlock()
		if known {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "manual run is only supported for built-in routines (morning_brief, weekly_review, stale_follow, proactive_checkin)"})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"error": fmt.Sprintf("unknown built-in routine %q", rawID)})
		return
	}

	var body struct {
		Force bool `json:"force"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
			return
		}
	}
	if q := strings.TrimSpace(r.URL.Query().Get("force")); q == "1" || strings.EqualFold(q, "true") {
		body.Force = true
	}

	res, err := s.sup.RunBuiltinRoutine(kind, body.Force)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

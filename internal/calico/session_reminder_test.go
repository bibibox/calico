package calico

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func sessionReminderItems(t *testing.T, call func(string, string, any) *httptest.ResponseRecorder) []sessionReminderView {
	t.Helper()
	rec := call("GET", "/api/super/session-reminder", nil)
	var got struct {
		Items []sessionReminderView `json:"items"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Items == nil {
		t.Fatalf("GET session-reminder: %d %s", rec.Code, rec.Body)
	}
	return got.Items
}

func TestSessionReminderAPI(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.loadSessionReminders()
	for _, bad := range []map[string]any{
		{"kind": "claude", "session": "abc", "mode": "daily"},
		{"kind": "Not A Kind", "session": "abc", "mode": "once"},
	} {
		if rec := call("POST", "/api/super/session-reminder", bad); rec.Code != 400 {
			t.Fatalf("%v must be rejected, got %d", bad, rec.Code)
		}
	}
	set := map[string]any{"kind": "claude", "session": "sess-1", "machine": "", "cwd": "~/ai/calico", "title": "记忆方案", "mode": "once"}
	if rec := call("POST", "/api/super/session-reminder", set); rec.Code != 200 {
		t.Fatalf("set: %d %s", rec.Code, rec.Body)
	}
	set["mode"] = "always"
	call("POST", "/api/super/session-reminder", set)
	want := sessionReminderView{Kind: "claude", Session: "sess-1", Cwd: "~/ai/calico", Title: "记忆方案", Mode: "always"}
	if items := sessionReminderItems(t, call); len(items) != 1 || items[0] != want {
		t.Fatalf("one reminder, mode replaced: %+v", items)
	}
	set["mode"] = ""
	call("POST", "/api/super/session-reminder", set)
	if items := sessionReminderItems(t, call); len(items) != 0 {
		t.Fatalf("empty mode turns it off: %+v", items)
	}
}

// One reminder a round, and none for what ended before it was set, a gap
// between tool calls, a round the human stopped or one shown on a page.
func TestSessionReminderRounds(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)
	sp.loadSessionReminders()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }
	const sess2 = "019b2c3d-4e5f-7a8b-9c0d-1e2f3a4b5c6d"
	k := newSessionKey("claude", "sess-1", "")
	k2 := newSessionKey("codex", sess2, "mini")
	for _, set := range []map[string]any{
		{"kind": "claude", "session": "sess-1", "title": "记忆[方案]", "mode": "always"},
		{"kind": "codex", "session": sess2, "machine": "mini", "mode": "once"},
	} {
		if rec := call("POST", "/api/super/session-reminder", set); rec.Code != 200 {
			t.Fatalf("set %v: %d %s", set, rec.Code, rec.Body)
		}
	}

	pass := func(obs map[sessionKey]sessionObs) {
		now = now.Add(3 * time.Second)
		sp.mu.Lock()
		save := sp.observeSessionRemindersLocked(obs, nil, now)
		sp.mu.Unlock()
		save()
	}
	one := func(phase string, n int) {
		for range n {
			pass(map[sessionKey]sessionObs{k: {phase: phase, pane: "p1"}})
		}
	}
	posted := func() (texts []string) {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		for _, e := range sp.st.Entries {
			if e.Kind == entryKindReminder {
				texts = append(texts, e.Text)
			}
		}
		return texts
	}
	expect := func(step string, n int) {
		t.Helper()
		if got := posted(); len(got) != n {
			t.Fatalf("%s: want %d reminders, got %q", step, n, got)
		}
	}

	pass(map[sessionKey]sessionObs{k: {phase: sessionPhaseDone, end: now.Add(-time.Hour)}})
	one(sessionPhaseDone, 3)
	expect("already finished when set", 0)

	one(sessionPhaseWork, 1)
	one(sessionPhaseDone, 1)
	one(sessionPhaseWork, 1) // a gap between tool calls
	one(sessionPhaseDone, 2)
	expect("not settled yet", 0)
	one(sessionPhaseDone, 3)
	expect("round ended", 1)
	if got := posted()[0]; got != "提醒：已完成 [记忆 方案](#s1)" {
		t.Fatalf("reminder text: %q", got)
	}

	one(sessionPhaseWork, 2)
	sp.s.seen.noteStop("p1", now)
	one(sessionPhaseDone, 3)
	expect("stopped from a page", 1)

	call("POST", "/api/super/seen", map[string]any{"client_id": "c1", "view": map[string]any{"kind": "claude", "session": "sess-1"}})
	one(sessionPhaseWork, 1)
	one(sessionPhaseConfirm, 3)
	expect("shown on a page", 1)
	call("POST", "/api/super/seen", map[string]any{"client_id": "c1"})

	end := now.Add(time.Second)
	for range 3 { // a round too quick to see working, dated by its end
		pass(map[sessionKey]sessionObs{k: {phase: sessionPhaseDone, end: end}})
	}
	expect("quick round", 2)
	one(sessionPhaseWork, 1)
	one(sessionPhaseError, 3)
	expect("failure", 3)
	if got := posted()[2]; got != "提醒：执行失败 [记忆 方案](#s1)" {
		t.Fatalf("failure text: %q", got)
	}

	one(sessionPhaseWork, 1)
	pass(nil)
	pass(nil) // gone a while, then back at rest
	end = now
	for range 3 {
		pass(map[sessionKey]sessionObs{k: {phase: sessionPhaseDone, end: end}})
	}
	expect("back after being gone", 3)

	// Looked at after its round ended, then left: a quick next round, done
	// on both passes but with a new end, still settles and speaks.
	call("POST", "/api/super/seen", map[string]any{"client_id": "c1", "view": map[string]any{"kind": "claude", "session": "sess-1"}})
	for range 2 {
		pass(map[sessionKey]sessionObs{k: {phase: sessionPhaseDone, end: end}})
	}
	call("POST", "/api/super/seen", map[string]any{"client_id": "c1"})
	end = now.Add(time.Second)
	pass(map[sessionKey]sessionObs{k: {phase: sessionPhaseDone, end: end}})
	expect("a new end settles first", 3)
	for range 2 {
		pass(map[sessionKey]sessionObs{k: {phase: sessionPhaseDone, end: end}})
	}
	expect("a new end is its own round", 4)

	// once, ended while shown on a page: quiet, and spent.
	call("POST", "/api/super/seen", map[string]any{"client_id": "c2", "view": map[string]any{"kind": "codex", "session": sess2, "machine": "mini"}})
	pass(map[sessionKey]sessionObs{k2: {phase: sessionPhaseWork}})
	for range 3 {
		pass(map[sessionKey]sessionObs{k2: {phase: sessionPhaseDone}})
	}
	expect("once shown on a page", 4)
	one(sessionPhaseWork, 1)
	if items := sessionReminderItems(t, call); len(items) != 1 || items[0].Session != "sess-1" {
		t.Fatalf("once is spent, always stays: %+v", items)
	}

	// Kept across a restart, mid-round.
	sp2 := &Super{db: db, st: sp.st}
	sp2.loadSessionReminders()
	if l := sp2.reminders.list; len(l) != 1 || l[0].key() != k || !l[0].Armed || l[0].Ref != "s1" {
		t.Fatalf("reloaded: %+v", l)
	}
}

func TestSessionReminderObs(t *testing.T) {
	t.Parallel()
	s := &Server{herdr: newHerdr("", "local", t.TempDir())}
	takeIn(s, "p1", workerStatusDone)
	if o := s.paneObs(AgentView{PaneID: "p1", Status: workerStatusIdle}); o.phase != sessionPhaseDone || o.end.IsZero() {
		t.Fatalf("a read finish is dated by its end: %+v", o)
	}
	for status, want := range map[string]string{
		workerStatusWaiting: sessionPhaseWork, workerStatusBlocked: sessionPhaseConfirm,
		workerStatusError: sessionPhaseError, workerStatusStarting: "",
	} {
		if o := s.paneObs(AgentView{PaneID: "p2", Status: status}); o.phase != want {
			t.Fatalf("pane %s: %+v", status, o)
		}
	}
	failed := s.paneObs(AgentView{PaneID: "p3", Status: workerStatusError, Seen: true})
	if failed.phase != sessionPhaseError || !failed.seen {
		t.Fatalf("an error already seen still ends its round: %+v", failed)
	}
	// Its own foreground decides, whatever the row shows of background work.
	if o := s.paneObs(AgentView{PaneID: "p4", Status: workerStatusWorking, Foreground: workerStatusDone, Background: true}); o.phase != sessionPhaseDone {
		t.Fatalf("a reply done with background work running: %+v", o)
	}
	ended := time.Now()
	for _, c := range []struct {
		e    External
		want string
	}{
		{External{Live: true, Status: workerStatusBlocked}, sessionPhaseConfirm},
		{External{Live: true, Status: workerStatusWorking}, sessionPhaseWork},
		{External{Live: true, Status: workerStatusIdle, Ended: ended}, sessionPhaseDone},
		{External{Ended: ended}, sessionPhaseDone},
	} {
		if o := externalObs(&c.e); o.phase != c.want || (c.want == sessionPhaseDone && !o.end.Equal(ended)) {
			t.Fatalf("external %+v: %+v", c.e, o)
		}
	}

	// A Codex App turn its log says was stopped, and a failure already looked
	// at, post nothing; once is spent, always stays.
	sp, _, call := newPendingTestEnv(t)
	sp.loadSessionReminders()
	const sess3 = "019b2c3d-4e5f-7a8b-9c0d-1e2f3a4b5c6e"
	const sess4 = "019b2c3d-4e5f-7a8b-9c0d-1e2f3a4b5c6f"
	for _, set := range []map[string]any{
		{"kind": "codex", "session": sess3, "mode": "once"},
		{"kind": "codex", "session": sess4, "mode": "always"},
		{"kind": "claude", "session": "sess-5", "mode": "once"},
	} {
		if rec := call("POST", "/api/super/session-reminder", set); rec.Code != 200 {
			t.Fatalf("set %v: %d %s", set, rec.Code, rec.Body)
		}
	}
	k3, k4, k5 := newSessionKey("codex", sess3, ""), newSessionKey("codex", sess4, ""), newSessionKey("claude", "sess-5", "")
	now := sp.now()
	stopped := externalObs(&External{Ended: now, Aborted: true})
	work := sessionObs{phase: sessionPhaseWork}
	for i := range 4 {
		obs := map[sessionKey]sessionObs{k3: stopped, k4: stopped, k5: failed}
		if i == 0 {
			obs = map[sessionKey]sessionObs{k3: work, k4: work, k5: work}
		}
		sp.mu.Lock()
		save := sp.observeSessionRemindersLocked(obs, nil, now.Add(time.Duration(i)*3*time.Second))
		sp.mu.Unlock()
		save()
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, e := range sp.st.Entries {
		if e.Kind == entryKindReminder {
			t.Fatalf("a stopped or seen round posts nothing: %q", e.Text)
		}
	}
	if l := sp.reminders.list; len(l) != 1 || l[0].Session != sess4 || l[0].Mode != sessionReminderAlways || l[0].Armed {
		t.Fatalf("once is spent, always stays: %+v", l)
	}
}

// A session in a pane speaks the moment it rests, on the state that shows it,
// and a round a feed message saw between two lists still counts; the pane pass
// and the pass outside herdr each leave the other's sessions alone.
func TestSessionReminderPanePass(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.loadSessionReminders()
	for _, sess := range []string{"sess-pane", "sess-out"} {
		if rec := call("POST", "/api/super/session-reminder", map[string]any{"kind": "claude", "session": sess, "title": sess, "mode": "always"}); rec.Code != 200 {
			t.Fatalf("set %s: %d %s", sess, rec.Code, rec.Body)
		}
	}
	pane := func(status string, worked map[string]bool) {
		sp.s.watchSessionReminders(PaneState{OK: true, Agents: []AgentView{
			{PaneID: "p1", Kind: "claude", Session: "sess-pane", IsAgent: true, Status: status},
		}}, worked)
	}
	expect := func(step string, n int) {
		t.Helper()
		sp.mu.Lock()
		defer sp.mu.Unlock()
		var texts []string
		for _, e := range sp.st.Entries {
			if e.Kind == entryKindReminder {
				texts = append(texts, e.Text)
			}
		}
		if len(texts) != n || n > 0 && !strings.HasPrefix(texts[n-1], "提醒：已完成 [sess-pane]") {
			t.Fatalf("%s: want %d reminders, got %q", step, n, texts)
		}
	}
	misses := func(sess string) int {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		for _, r := range sp.reminders.list {
			if r.Session == sess {
				return r.misses
			}
		}
		return -1
	}

	pane(workerStatusWorking, nil)
	pane(workerStatusDone, nil)
	expect("done, no settling", 1)
	pane(workerStatusIdle, nil)
	expect("the same rest", 1)
	pane(workerStatusIdle, map[string]bool{"p1": true})
	expect("a round between two lists", 2)
	if m := misses("sess-out"); m != 0 {
		t.Fatalf("pane passes must leave a session outside herdr alone: misses=%d", m)
	}
	for range 2 { // watchExternalReminders' pass, with no such session listed
		sp.mu.Lock()
		save := sp.observeSessionRemindersLocked(nil, func(k sessionKey) bool { return sp.reminders.inPane[k] }, sp.now())
		sp.mu.Unlock()
		save()
	}
	if p, o := misses("sess-pane"), misses("sess-out"); p != 0 || o != 2 {
		t.Fatalf("the pass outside herdr counts only its own: pane=%d out=%d", p, o)
	}
}

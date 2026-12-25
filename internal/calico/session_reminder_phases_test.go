package calico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExternalObsPhases(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		e       External
		want    string
		aborted bool
	}{
		{External{Live: true, Status: workerStatusError}, sessionPhaseError, false},
		{External{Live: true, Status: workerStatusDone}, sessionPhaseDone, false},
		{External{Live: true, Status: workerStatusRetrying}, sessionPhaseWork, false},
		{External{Live: true, Status: workerStatusUnknown}, "", false},
		{External{Status: workerStatusUnknown}, "", false},
		{External{Live: true, Status: workerStatusIdle, Aborted: true}, sessionPhaseDone, true},
	} {
		if o := externalObs(&c.e); o.phase != c.want || o.aborted != c.aborted {
			t.Errorf("%+v: got %+v, want %q aborted=%v", c.e, o, c.want, c.aborted)
		}
	}
}

// A local Codex CLI says no status: its rollout tells working, done or stopped.
func TestExternalObsCodexCLI(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	ended := time.Now().Add(-time.Minute).UTC().Truncate(time.Millisecond)
	ts := ended.Format(time.RFC3339Nano)
	e := External{Kind: "codex", Live: true, path: path}
	for _, c := range []struct {
		log, want string
		end       time.Time
		aborted   bool
	}{
		{`{"timestamp":"` + ts + `","type":"session_meta"}`, "", time.Time{}, false},
		{`{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"task_started"}}`, sessionPhaseWork, time.Time{}, false},
		{`{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"task_complete"}}`, sessionPhaseDone, ended, false},
		{`{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"turn_aborted"}}`, sessionPhaseDone, ended, true},
	} {
		if err := os.WriteFile(path, []byte(c.log+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if o := externalObs(&e); o.phase != c.want || !o.end.Equal(c.end) || o.aborted != c.aborted {
			t.Errorf("%s: got %+v, want %q end=%v aborted=%v", c.log, o, c.want, c.end, c.aborted)
		}
	}
	if e.Status != "" || !e.Ended.IsZero() {
		t.Errorf("the listed session must stay as it is: %+v", e)
	}
}

func TestQuestionDialog(t *testing.T) {
	t.Parallel()
	question := strings.Join([]string{
		" ☐ Scope  ✔ Submit",
		"",
		"  Which files should we include in the patch?",
		"",
		"  ❯ 1. Changed files only",
		"    2. All tracked files",
		"    3. Type something.",
		"───────────────────────────────────────────",
		"    4. Chat about this",
		"Enter to select · ↑/↓ to navigate · Esc to cancel",
	}, "\n")
	approval := strings.Join([]string{
		" Bash command",
		"",
		"   rm -rf build",
		"",
		" Do you want to proceed?",
		" ❯ 1. Yes",
		"   2. Yes, and don't ask again for rm commands in /tmp",
		"   3. No, and tell Claude what to do differently (esc)",
	}, "\n")
	for screen, want := range map[string]bool{question: true, approval: false} {
		a, ok := screenAsk(screen)
		if !ok || questionDialog(&a) != want {
			t.Errorf("asks=%v question=%v, want %v:\n%s", ok, questionDialog(&a), want, screen)
		}
	}
	if questionDialog(nil) {
		t.Error("no dialog is no question")
	}
}

// Fixed words per phase; a round seen ending on a page, or stopped, stays
// quiet and still spends once, and a stopped round sets nothing off later.
func TestSessionReminderPhases(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.loadSessionReminders()
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }
	const codex = "019b2c3d-4e5f-7a8b-9c0d-1e2f3a4b5c6d"
	if rec := call("POST", "/api/super/session-reminder", map[string]any{"kind": "codex", "session": "019b2c3d", "mode": "once"}); rec.Code != 400 {
		t.Fatalf("a partial Codex id must be rejected, got %d", rec.Code)
	}
	set := func(kind, session, mode string) {
		t.Helper()
		if rec := call("POST", "/api/super/session-reminder", map[string]any{"kind": kind, "session": session, "title": "方案", "mode": mode}); rec.Code != 200 {
			t.Fatalf("set %s: %d %s", session, rec.Code, rec.Body)
		}
	}
	set("claude", "sess-1", "always")
	k := newSessionKey("claude", "sess-1", "")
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
	pass := func(k sessionKey, o sessionObs) {
		now = now.Add(3 * time.Second)
		sp.mu.Lock()
		save := sp.observeSessionRemindersLocked(map[sessionKey]sessionObs{k: o}, nil, now)
		sp.mu.Unlock()
		save()
	}
	round := func(k sessionKey, end sessionObs) {
		pass(k, sessionObs{phase: sessionPhaseWork})
		for range 3 {
			pass(k, end)
		}
	}
	for _, c := range []struct{ phase, want string }{
		{sessionPhaseDone, "提醒：已完成 [方案](#s"},
		{sessionPhaseAsk, "提醒：等你回复 [方案](#s"},
		{sessionPhaseConfirm, "提醒：等你审批 [方案](#s"},
		{sessionPhaseError, "提醒：执行失败 [方案](#s"},
	} {
		round(k, sessionObs{phase: c.phase})
		if got := posted(); !strings.HasPrefix(got[len(got)-1], c.want) {
			t.Fatalf("%s: got %q, want %q…", c.phase, got[len(got)-1], c.want)
		}
	}
	n := len(posted())

	// Seen on a page as it ended, then left during the settle: quiet, once spent.
	set("claude", "sess-2", "once")
	k2 := newSessionKey("claude", "sess-2", "")
	done := sessionObs{phase: sessionPhaseDone}
	pass(k2, sessionObs{phase: sessionPhaseWork})
	call("POST", "/api/super/seen", map[string]any{"client_id": "pg", "view": map[string]any{"kind": "claude", "session": "sess-2"}})
	pass(k2, done)
	call("POST", "/api/super/seen", map[string]any{"client_id": "pg", "clear_view": true})
	pass(k2, done)
	pass(k2, done)

	// Stopped (aborted): quiet, once spent; the same end once its flag is
	// gone sets nothing off later.
	set("codex", codex, "once")
	ended := now
	round(newSessionKey("codex", codex, ""), sessionObs{phase: sessionPhaseDone, end: ended, aborted: true})
	round(k, sessionObs{phase: sessionPhaseDone, end: ended, aborted: true})
	for range 3 {
		pass(k, sessionObs{phase: sessionPhaseDone, end: ended})
	}
	if got := posted(); len(got) != n {
		t.Fatalf("watched or stopped rounds must stay quiet: %q", got[n:])
	}
	if items := sessionReminderItems(t, call); len(items) != 1 || items[0].Session != "sess-1" {
		t.Fatalf("once must be spent by a watched or stopped round: %+v", items)
	}
}

// A page leaving your sight clears only its own view, not the hub-wide Seen.
func TestSuperSeenClearView(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	call("POST", "/api/super/seen", map[string]any{"url": "http://calico.test", "client_id": "pg", "view": map[string]any{"kind": "claude", "session": "s"}})
	sp.mu.Lock()
	sp.seenAt = time.Time{}
	sp.mu.Unlock()
	if rec := call("POST", "/api/super/seen", map[string]any{"client_id": "pg", "clear_view": true}); rec.Code != 200 {
		t.Fatalf("clear_view: %d", rec.Code)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if _, ok := sp.reminders.views["pg"]; ok || !sp.seenAt.IsZero() {
		t.Fatalf("views=%v seenAt=%v", sp.reminders.views, sp.seenAt)
	}
}

// A blocked pane rests on the human only while the to-do queue holds its
// dialog: with the menu gone it stays armed and quiet; an unread one is an approval.
func TestSessionReminderBlockedTodo(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.loadSessionReminders()
	for _, s := range []string{"sess-a", "sess-q"} {
		if rec := call("POST", "/api/super/session-reminder", map[string]any{"kind": "claude", "session": s, "title": s, "mode": "once"}); rec.Code != 200 {
			t.Fatalf("set %s: %d %s", s, rec.Code, rec.Body)
		}
	}
	agents := func(status string) []AgentView {
		return []AgentView{
			{PaneID: "pa", Kind: "claude", Session: "sess-a", IsAgent: true, Status: status},
			{PaneID: "pq", Kind: "claude", Session: "sess-q", IsAgent: true, Status: status},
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
	sp.s.watchSessionReminders(PaneState{Agents: agents(workerStatusWorking)}, nil)
	sp.s.watchSessionReminders(PaneState{Agents: agents(workerStatusBlocked)}, nil)
	if got := posted(); len(got) != 0 {
		t.Fatalf("blocked with no dialog in the queue must stay quiet: %q", got)
	}
	question := parseApproval(" ☐ Scope  ✔ Submit\n\n  Which files?\n\n  ❯ 1. Changed\n    2. All\n\nEnter to select · Esc to cancel")
	sp.s.watchSessionReminders(PaneState{Agents: agents(workerStatusBlocked), Todo: []PendingItem{
		{Kind: "ask", PaneID: "pa"},
		{Kind: "ask", PaneID: "pq", Ask: &question},
	}}, nil)
	got := strings.Join(posted(), "\n")
	if !strings.Contains(got, "等你审批 [sess-a]") || !strings.Contains(got, "等你回复 [sess-q]") {
		t.Fatalf("still armed, the queued dialogs must speak: %q", got)
	}
}

// A question a Codex turn waits on comes by its daemon, maybe before any list
// saw the session at work: it speaks all the same, once.
func TestSessionReminderCodexWaits(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.loadSessionReminders()
	if rec := call("POST", "/api/super/session-reminder", map[string]any{"kind": "codex", "session": codexTestThread, "title": "cx", "mode": "always"}); rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	v := AgentView{PaneID: "w1:p1", Kind: "codex", Session: codexTestThread, IsAgent: true, Status: workerStatusDone}
	sp.s.watchSessionReminders(PaneState{Agents: []AgentView{v}}, nil)
	sp.mu.Lock()
	sp.reminders.list[0].Since = time.Now().Add(-time.Second)
	sp.mu.Unlock()
	v.Status, v.Questions = workerStatusBlocked, newCodexAsk("w1:p1", "call_1", []codexAskedQuestion{{Question: "继续？"}}).qs
	for range 3 {
		sp.s.watchSessionReminders(PaneState{Agents: []AgentView{v}, Todo: []PendingItem{{Kind: "ask", PaneID: "w1:p1", Ask: waitingDialog(&v)}}}, nil)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	n := 0
	for _, e := range sp.st.Entries {
		if e.Kind == entryKindReminder && strings.Contains(e.Text, "等你回复 [cx]") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d reminders", n)
	}
}

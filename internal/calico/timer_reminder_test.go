package calico

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A reminder added through the API posts an unread row to the main chat and
// queues it for the notify channels when due: no trigger wakes Calico, the run
// links the row, and a one-off reminder ends.
func TestReminderTimerPostsUnreadRowWithoutWakingCalico(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)

	for _, bad := range []map[string]any{
		{"spec": "in 30m", "text": "x", "target": "wk-a", "kind": "reminder"},
		{"spec": "in 30m", "text": "x", "kind": "dream"},
	} {
		if rec := call("POST", "/api/super/timers", bad); rec.Code != 400 {
			t.Fatalf("%v must be rejected, got %d %s", bad, rec.Code, rec.Body)
		}
	}
	rec := call("POST", "/api/super/timers", map[string]any{"spec": "in 30m", "text": "回到 [记忆方案](#s3) 继续", "kind": "reminder"})
	var made Timer
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &made) != nil || made.Kind != timerKindReminder || made.Owner != "you" {
		t.Fatalf("add reminder: %d %s", rec.Code, rec.Body)
	}

	sp.mu.Lock()
	defer sp.mu.Unlock()
	sp.st.Settings.NotifyWebhook = "http://127.0.0.1:9/hook" // only queued here, never sent
	tm := sp.findTimerLocked(made.ID)
	if tm == nil || sp.followLocked() != nil {
		t.Fatalf("reminder stored %v, and is never a Calico follow-up", tm)
	}
	due := tm.NextRun
	triggers := len(sp.st.Triggers)
	sp.fireDueTimersLocked(due)

	if len(sp.st.Triggers) != triggers {
		t.Fatalf("a reminder must not ingest a trigger for Calico: %d -> %d", triggers, len(sp.st.Triggers))
	}
	if tm.Enabled || tm.FireCount != 1 || len(tm.Runs) != 1 {
		t.Fatalf("one-off reminder should fire once and end: enabled=%v fire_count=%d runs=%+v", tm.Enabled, tm.FireCount, tm.Runs)
	}
	run := tm.Runs[0]
	if run.Status != timerRunStatusReminded || run.TriggerID != "" || run.EndedAt == nil || run.EntryID == "" {
		t.Fatalf("unexpected reminder run: %+v", run)
	}
	e := sp.findEntryLocked(run.EntryID)
	if e == nil || e.Role != "event" || e.Thread != mainThread || e.Kind != entryKindReminder || e.Tone != "info" || e.Text != "提醒：回到 [记忆方案](#s3) 继续" {
		t.Fatalf("unexpected reminder row: %+v", e)
	}
	if v := classifyMain(e); v.Hidden || !v.CountsAsUnread {
		t.Fatalf("reminder row must be visible and unread: %+v", v)
	}
	if n := len(sp.notifyBuf); n != 1 || sp.notifyBuf[0].entryID != e.ID || sp.notifyBuf[0].text != e.Text {
		t.Fatalf("reminder must be queued for the notify channels: %+v", sp.notifyBuf)
	}
}

// A reminder keeps its session link apart from its text and posts both when
// due; only a reminder takes one, and only a whole link.
func TestReminderSessionLinkJoinsTextWhenDue(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	const link = "[记忆方案](#/s/claude/abc-1@mac-mini?cwd=~/ai/calico)"
	for _, bad := range []map[string]any{
		{"spec": "in 30m", "text": "x", "session_link": link},
		{"spec": "in 30m", "text": "x", "kind": "reminder", "session_link": link + " 继续"},
	} {
		if rec := call("POST", "/api/super/timers", bad); rec.Code != 400 {
			t.Fatalf("%v must be rejected, got %d %s", bad, rec.Code, rec.Body)
		}
	}
	rec := call("POST", "/api/super/timers", map[string]any{"spec": "in 30m", "text": "回去看看", "kind": "reminder", "session_link": link, "owner": "calico"})
	var made Timer
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &made) != nil || made.Text != "回去看看" || made.SessionLink != link || made.Owner != "you" {
		t.Fatalf("add reminder: %d %s", rec.Code, rec.Body)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	tm := sp.findTimerLocked(made.ID)
	sp.fireDueTimersLocked(tm.NextRun)
	if e := sp.findEntryLocked(tm.Runs[0].EntryID); e == nil || e.Text != "提醒：回去看看 "+link || !countsAsUnread(e) {
		t.Fatalf("unexpected reminder row: %+v", e)
	}
}

// Reminders are for the human alone: Dream input, active topics, the morning
// brief and the task index leave out reminder rows and timers.
func TestAutoContextSkipsReminders(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.Local)
	mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "ship.md"), "# Ship\n- check m900 and m901\n", now.Add(-time.Hour))
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries,
		&Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Text: "看看排期", Topic: "排期", At: now.Add(-time.Hour)},
		&Entry{ID: sp.st.nextID("e"), Role: "event", Thread: mainThread, Text: "提醒：回到记忆方案", Topic: "记忆方案", Tone: "info", Kind: entryKindReminder, At: now.Add(-time.Minute)},
	)
	sp.st.Timers = append(sp.st.Timers,
		&Timer{ID: "m900", Spec: "in 1h", Text: "普通定时", NextRun: now.Add(time.Hour), Enabled: true},
		&Timer{ID: "m901", Kind: timerKindReminder, Spec: "in 1h", Text: "提醒定时", NextRun: now.Add(time.Hour), Enabled: true},
	)
	topics := sp.recentActiveTopicsLocked(now)
	sp.mu.Unlock()

	if !slices.Equal(topics, []string{"排期"}) {
		t.Fatalf("active topics = %v", topics)
	}
	if err := sp.writeDreamInput(); err != nil {
		t.Fatal(err)
	}
	dream, _ := os.ReadFile(filepath.Join(sp.routerDir(), "dream", "input.md"))
	if !strings.Contains(string(dream), "看看排期") || strings.Contains(string(dream), "回到记忆方案") {
		t.Fatalf("dream input:\n%s", dream)
	}
	brief := strings.Join(sp.evalMorningBriefGate(now, time.Time{}).Summary, "\n")
	if !strings.Contains(brief, "普通定时") || strings.Contains(brief, "提醒定时") {
		t.Fatalf("morning brief:\n%s", brief)
	}
	if idx := sp.renderTasksIndexBody(); !strings.Contains(idx, "timer:m900") || strings.Contains(idx, "timer:m901") {
		t.Fatalf("task index:\n%s", idx)
	}
}

package calico

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// postCard posts a reply and returns its entry and reminder timer IDs.
func postCard(t *testing.T, call func(string, string, any) *httptest.ResponseRecorder, body map[string]any) (entry, timerID string) {
	t.Helper()
	rec := call("POST", "/api/super/reply", body)
	var res struct {
		Entry   string `json:"entry"`
		TimerID string `json:"timer_id"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &res) != nil || res.Entry == "" {
		t.Fatalf("reply %v = %d %s", body, rec.Code, rec.Body)
	}
	return res.Entry, res.TimerID
}

func timerCopy(t *testing.T, sp *Super, id string) *Timer {
	t.Helper()
	sp.mu.Lock()
	defer sp.mu.Unlock()
	tm := sp.findTimerLocked(id)
	if tm == nil {
		t.Fatalf("no timer %q", id)
	}
	return cloneTimer(tm)
}

// scrollOut pushes every current entry out of the in-memory window.
func scrollOut(t *testing.T, sp *Super, id string) {
	t.Helper()
	sp.mu.Lock()
	for i := range 620 {
		sp.addEntryLocked("event", mainThread, fmt.Sprintf("bg-%d", i), "wk", "done")
	}
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if slices.ContainsFunc(sp.st.Entries, func(e *Entry) bool { return e.ID == id }) {
		t.Fatalf("%s is still in the window", id)
	}
}

// Answering a card that scrolled out of memory voids its reminder and keeps the
// answer, also when Calico dismisses the card as its follow-up.
func TestAnsweringOffWindowCardKeepsTheAnswer(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		card, answer map[string]any
		state, text  string
	}{
		"option pick": {
			card:   map[string]any{"text": "Deploy?", "options": []string{"Deploy", "Hold"}, "remind": "in 72h"},
			answer: map[string]any{"text": "Deploy", "silent": true, "pick": true},
			state:  "picked", text: "Deploy",
		},
		"quoted reply": {
			card:   map[string]any{"text": "Book the train", "check": true, "remind": "in 72h"},
			answer: map[string]any{"text": "Booked already"},
			state:  "custom", text: "Booked already",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sp, _, call := newPendingTestEnv(t)
			id, timerID := postCard(t, call, tc.card)
			scrollOut(t, sp, id)
			tc.answer["re"] = id
			if rec := call("POST", "/api/super/say", tc.answer); rec.Code != http.StatusOK {
				t.Fatalf("answer = %d %s", rec.Code, rec.Body)
			}
			if timerCopy(t, sp, timerID).Enabled {
				t.Fatal("the answered card's reminder is still set")
			}
			if rec := call("POST", "/api/super/dismiss", map[string]any{"id": id}); rec.Code != http.StatusOK {
				t.Fatalf("dismiss = %d %s", rec.Code, rec.Body)
			}
			sp.mu.Lock()
			defer sp.mu.Unlock()
			for from, e := range map[string]*Entry{"memory": sp.entryByIDCachedLocked(id), "database": loadEntryByID(sp.db, id)} {
				if e == nil || e.Pick == nil || e.Pick.State != tc.state || e.Pick.Text != tc.text {
					t.Fatalf("the answer in %s became %+v, want %s %q", from, e.Pick, tc.state, tc.text)
				}
			}
		})
	}
}

// A card that replaces another takes over its reminder at once, so deleting the
// old message loses nothing; a reminder of its own replaces the old one.
func TestReplacingACardMovesOrReplacesItsReminder(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	first, firstTimer := postCard(t, call, map[string]any{"text": "Chase the contract", "check": true, "remind": "daily 09:00"})
	second, none := postCard(t, call, map[string]any{"text": "Chase the contract again", "check": true, "supersedes": []string{first}})
	if tm := timerCopy(t, sp, firstTimer); none != "" || !tm.Enabled || tm.For != second {
		t.Fatalf("after the card was replaced the reminder is %+v, want it on %s", tm, second)
	}
	sp.mu.Lock()
	err := sp.removeChatEntriesLocked([]string{first})
	sp.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if snap := getSuperSnapshot(t, call); len(snap.Todos) != 1 || snap.Todos[0].ID != second || snap.Todos[0].RemindAt == nil {
		t.Fatalf("deleting the old message lost the reminder: %+v", snap.Todos)
	}

	third, thirdTimer := postCard(t, call, map[string]any{"text": "Chase it in January", "check": true, "supersedes": []string{second}, "remind": "in 200h"})
	if old, cur := timerCopy(t, sp, firstTimer), timerCopy(t, sp, thirdTimer); old.Enabled || !cur.Enabled || cur.For != third {
		t.Fatalf("a new date should leave one reminder: old %+v, new %+v", old, cur)
	}

	// A plain reply that closes the card leaves nothing to remind about.
	postCard(t, call, map[string]any{"text": "The contract is signed", "supersedes": []string{third}})
	if tm := timerCopy(t, sp, thirdTimer); tm.Enabled {
		t.Fatalf("a card closed by a plain reply kept its reminder: %+v", tm)
	}
}

// Picking one of two identical cards closes the other, and its reminder with it.
func TestPickingADuplicateVoidsBothReminders(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	id, timerID := postCard(t, call, map[string]any{"text": "Ship?", "options": []string{"Ship", "Wait"}, "remind": "in 5h"})
	// A copy that writing the second card did not sweep.
	sp.mu.Lock()
	dup := sp.addEntryLocked("calico", mainThread, "Ship?", "", "")
	dup.Options = []string{"Ship", "Wait"}
	sp.trackPendingLocked(dup.ID)
	dupID := dup.ID
	sp.mu.Unlock()
	if rec := call("POST", "/api/super/say", map[string]any{"text": "Ship", "re": dupID, "silent": true, "pick": true}); rec.Code != http.StatusOK {
		t.Fatalf("pick = %d %s", rec.Code, rec.Body)
	}
	sp.mu.Lock()
	swept := sp.findEntryLocked(id).Pick
	sp.mu.Unlock()
	if swept == nil || swept.State != PickStateSuperseded {
		t.Fatalf("the duplicate was not swept: %+v", swept)
	}
	if tm := timerCopy(t, sp, timerID); tm.Enabled || tm.For != dupID {
		t.Fatalf("the swept duplicate's reminder is %+v, want it off and on %s, as stored", tm, dupID)
	}
}

// Expired option cards give up their tracking slots before any open todo does.
func TestTrackingCapKeepsTodosOverExpiredOptions(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Now()
	sp.nowFn = func() time.Time { return now }
	todo, _ := postCard(t, call, map[string]any{"text": "Renew the passport", "check": true})
	sp.mu.Lock()
	defer sp.mu.Unlock()
	add := func(at time.Time) string {
		e := sp.addEntryLocked("calico", mainThread, "Pick one", "", "")
		e.Options, e.At = []string{"A", "B"}, at
		sp.trackPendingLocked(e.ID)
		return e.ID
	}
	for range maxTrackedPending - 1 {
		add(now.Add(-48 * time.Hour))
	}
	live := add(now)
	if !slices.Equal(sp.st.PendingIDs, []string{todo, live}) {
		t.Fatalf("tracked %d cards, want only the todo and the live option card: %v", len(sp.st.PendingIDs), sp.st.PendingIDs)
	}
}

// A database whose old version stopped tracking a todo after 24h tracks it again.
func TestLoadTracksOpenTodosTheOldVersionDropped(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)
	open, _ := postCard(t, call, map[string]any{"text": "Return the library book", "check": true})
	done, _ := postCard(t, call, map[string]any{"text": "Water the plants", "check": true})
	opt, _ := postCard(t, call, map[string]any{"text": "Tea or coffee?", "options": []string{"Tea", "Coffee"}})
	if rec := call("POST", "/api/super/dismiss", map[string]any{"id": done}); rec.Code != http.StatusOK {
		t.Fatalf("dismiss = %d %s", rec.Code, rec.Body)
	}
	sp.mu.Lock()
	for _, id := range []string{open, done, opt} {
		sp.findEntryLocked(id).At = time.Now().Add(-72 * time.Hour)
	}
	sp.st.PendingIDs = nil // as the old version left it
	sp.changedLocked()
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	st, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.PendingIDs, []string{open}) {
		t.Fatalf("tracked after loading = %v, want [%s]", st.PendingIDs, open)
	}
}

// A topic that is only waiting for its scheduled todo is not reported as stalled.
func TestStaleFollowSkipsTopicsWithAScheduledTodo(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Now()
	sp.nowFn = func() time.Time { return now }
	id, timerID := postCard(t, call, map[string]any{"text": "Wait on the vendor", "topic": "Vendor Contract", "check": true, "remind": "in 96h"})
	sp.mu.Lock()
	sp.findEntryLocked(id).At = now.Add(-30 * time.Hour)
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	if sig := sp.evalStaleFollowGate(now); sig.Fired {
		t.Fatalf("a topic with a scheduled todo fired stale_follow: %+v", sig)
	}
	sp.mu.Lock()
	sp.findTimerLocked(timerID).Enabled = false
	sp.mu.Unlock()
	if sig := sp.evalStaleFollowGate(now); !sig.Fired {
		t.Fatal("without the reminder the silent topic should be reported")
	}
}

// storeReceded gives a card the state older versions stored when the human
// typed something unquoted: out of the pending bar, never answered.
func storeReceded(sp *Super, id string) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	e := sp.findEntryLocked(id)
	e.Pick = &DecisionPick{State: PickStateReceded, At: time.Now()}
	sp.untrackPendingLocked(id)
	sp.persistEntryMutationLocked(e)
}

// Nobody answered a receded card, so its --remind still fires. Answering the card voids it.
func TestRecededCardKeepsItsReminder(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Now().Truncate(time.Second)
	sp.nowFn = func() time.Time { return now }

	rec := call("POST", "/api/super/reply", map[string]any{
		"text": "Deploy tonight?", "options": []string{"Deploy", "Hold"}, "remind": "in 2h",
	})
	var made struct {
		Entry   string `json:"entry"`
		TimerID string `json:"timer_id"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &made) != nil || made.TimerID == "" {
		t.Fatalf("reply --opt --remind = %d %s", rec.Code, rec.Body)
	}
	timer := func() *Timer {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return cloneTimer(sp.findTimerLocked(made.TimerID))
	}
	if rec := call("POST", "/api/super/say", map[string]any{"text": "what is the weather like"}); rec.Code != http.StatusOK {
		t.Fatalf("say = %d %s", rec.Code, rec.Body)
	}
	sp.mu.Lock()
	pick := sp.findEntryLocked(made.Entry).Pick
	sp.mu.Unlock()
	if pick != nil || !timer().Enabled {
		t.Fatalf("an unquoted message touched the card or its reminder, got pick %+v", pick)
	}
	storeReceded(sp, made.Entry)
	// Closing any other card voids the reminders of closed cards.
	rec = call("POST", "/api/super/reply", map[string]any{"text": "Water the plants", "check": true})
	var other struct {
		Entry string `json:"entry"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &other) != nil {
		t.Fatalf("reply --check = %d %s", rec.Code, rec.Body)
	}
	if rec := call("POST", "/api/super/dismiss", map[string]any{"id": other.Entry}); rec.Code != http.StatusOK {
		t.Fatalf("dismiss = %d %s", rec.Code, rec.Body)
	}
	if !timer().Enabled {
		t.Fatal("a receded card's reminder was voided, though nobody answered the card")
	}

	if rec := call("POST", "/api/super/say", map[string]any{"text": "Hold", "re": made.Entry}); rec.Code != http.StatusOK {
		t.Fatalf("answer = %d %s", rec.Code, rec.Body)
	}
	if timer().Enabled {
		t.Fatal("an answered card's reminder is still set")
	}
	// Rescheduling a voided reminder would never fire, so it is refused.
	if rec := call("PATCH", "/api/super/timers/"+made.TimerID, map[string]any{"spec": "in 1h"}); rec.Code != http.StatusConflict {
		t.Fatalf("reschedule a closed card's reminder = %d %s, want 409", rec.Code, rec.Body)
	}
	if rec := call("PATCH", "/api/super/timers/"+made.TimerID, map[string]any{"spec": "in 1h", "for": ""}); rec.Code != http.StatusOK || !timer().Enabled || timer().For != "" {
		t.Fatalf("unlink and reschedule = %d %s", rec.Code, rec.Body)
	}
}

// A reminder timer posts to the human itself and wakes no one, so it cannot
// follow a card; a rejected link leaves the timer as it was.
func TestTimerForRejectsRemindersAndChangesNothing(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	rec := call("POST", "/api/super/reply", map[string]any{"text": "Renew the certificate", "check": true})
	var card struct {
		Entry string `json:"entry"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &card) != nil {
		t.Fatalf("reply --check = %d %s", rec.Code, rec.Body)
	}
	if rec := call("POST", "/api/super/timers", map[string]any{"spec": "in 1h", "text": "stretch", "kind": timerKindReminder, "for": card.Entry}); rec.Code != http.StatusBadRequest {
		t.Fatalf("a reminder with for = %d %s, want 400", rec.Code, rec.Body)
	}
	rec = call("POST", "/api/super/timers", map[string]any{"spec": "in 1h", "text": "stretch", "kind": timerKindReminder})
	var tm Timer
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &tm) != nil {
		t.Fatalf("add reminder = %d %s", rec.Code, rec.Body)
	}
	if rec := call("PATCH", "/api/super/timers/"+tm.ID, map[string]any{"for": card.Entry, "text": "changed"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("link a reminder = %d %s, want 400", rec.Code, rec.Body)
	}
	if rec := call("PATCH", "/api/super/timers/"+tm.ID, map[string]any{"for": "e999999", "text": "changed", "spec": "in 3h"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("link to a missing card = %d %s, want 400", rec.Code, rec.Body)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if got := sp.findTimerLocked(tm.ID); got.Text != "stretch" || got.Spec != "in 1h" || got.For != "" {
		t.Fatalf("a rejected update changed the timer: %+v", got)
	}
	if slices.ContainsFunc(sp.st.Timers, func(x *Timer) bool { return x.For != "" }) {
		t.Fatal("a rejected link was stored")
	}
}

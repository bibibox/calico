package calico

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func getSuperSnapshot(t *testing.T, call func(string, string, any) *httptest.ResponseRecorder) superView {
	t.Helper()
	rec := call("GET", "/api/super", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super = %d: %s", rec.Code, rec.Body.String())
	}
	var snap superView
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode superView: %v", err)
	}
	return snap
}

func getNotebookSnapshot(t *testing.T, call func(string, string, any) *httptest.ResponseRecorder) notebookView {
	t.Helper()
	rec := call("GET", "/api/super/notebook", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/notebook = %d: %s", rec.Code, rec.Body.String())
	}
	var nb notebookView
	if err := json.Unmarshal(rec.Body.Bytes(), &nb); err != nil {
		t.Fatalf("decode notebookView: %v", err)
	}
	return nb
}

func assertDisjointPendingAndTodos(t *testing.T, snap superView) {
	t.Helper()
	pendSet := map[string]bool{}
	for _, p := range snap.Pending {
		pendSet[p.ID] = true
	}
	for _, td := range snap.Todos {
		if pendSet[td.ID] {
			t.Fatalf("I3 violated: entry %s appeared in both pending and todos", td.ID)
		}
		if len(td.Options) > 0 || td.Kind == "opt" {
			t.Fatalf("--opt card %s must never appear in todos: %+v", td.ID, td)
		}
	}
}

// TestCheckTodoHotToColdAndOptExpiry verifies I1 & I3: an unscheduled --check
// card starts in hot pending, moves to notebook todos after 24h+1s without
// expiring, while --opt cards continue expiring at 24h.
func TestCheckTodoHotToColdAndOptExpiry(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	rec := call("POST", "/api/super/reply", map[string]any{
		"text":  "Wire rent to landlord",
		"check": true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("reply --check = %d: %s", rec.Code, rec.Body.String())
	}
	var chkResp struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &chkResp); err != nil {
		t.Fatal(err)
	}

	optRec := call("POST", "/api/super/reply", map[string]any{
		"text":    "Ship release today?",
		"options": []string{"Ship now", "Wait"},
	})
	if optRec.Code != http.StatusOK {
		t.Fatalf("reply --opt = %d: %s", optRec.Code, optRec.Body.String())
	}
	var optResp struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(optRec.Body.Bytes(), &optResp); err != nil {
		t.Fatal(err)
	}

	// At t0: both cards are in pending; todos is empty.
	snap0 := getSuperSnapshot(t, call)
	assertDisjointPendingAndTodos(t, snap0)
	if len(snap0.Pending) != 2 || snap0.Pending[0].ID != optResp.Entry || snap0.Pending[1].ID != chkResp.Entry {
		t.Fatalf("t0 pending = %+v, want [opt:%s, check:%s]", snap0.Pending, optResp.Entry, chkResp.Entry)
	}
	if len(snap0.Todos) != 0 {
		t.Fatalf("t0 todos = %+v, want empty", snap0.Todos)
	}

	// Advance clock by 24h + 1s: --opt fades out, --check moves to todos.
	now = now.Add(24*time.Hour + time.Second)
	snap1 := getSuperSnapshot(t, call)
	assertDisjointPendingAndTodos(t, snap1)
	if len(snap1.Pending) != 0 {
		t.Fatalf("t0+24h+1s pending = %+v, want empty", snap1.Pending)
	}
	if len(snap1.Todos) != 1 || snap1.Todos[0].ID != chkResp.Entry || snap1.Todos[0].RemindAt != nil {
		t.Fatalf("t0+24h+1s todos = %+v, want [%s with nil remind_at]", snap1.Todos, chkResp.Entry)
	}
}

// TestCheckRemindParksInTodosAndExcludesFromNotebookTimers verifies I4,
// sorting (unscheduled oldest-first, then scheduled earliest-first), and
// deduplication from notebook's standalone timers list.
func TestCheckRemindParksInTodosAndExcludesFromNotebookTimers(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	// 1. Standalone timer (no For) MUST remain in notebook timers.
	tmRec := call("POST", "/api/super/timers", map[string]any{
		"spec": "at 2026-12-26 08:00",
		"text": "Weekly metrics digest",
	})
	if tmRec.Code != http.StatusOK {
		t.Fatalf("add standalone timer = %d: %s", tmRec.Code, tmRec.Body.String())
	}

	// 2. Scheduled --check --remind (T+3d) -> parked directly in todos, NOT in pending or notebook timers.
	remLater := call("POST", "/api/super/reply", map[string]any{
		"text":   "Follow up with Alice on contract",
		"topic":  "Vendor Contract",
		"check":  true,
		"remind": "at 2026-12-27 10:00",
	})
	if remLater.Code != http.StatusOK {
		t.Fatalf("reply --check --remind (T+3d) = %d: %s", remLater.Code, remLater.Body.String())
	}
	var laterResp struct {
		Entry   string `json:"entry"`
		TimerID string `json:"timer_id"`
	}
	if err := json.Unmarshal(remLater.Body.Bytes(), &laterResp); err != nil {
		t.Fatal(err)
	}
	if laterResp.TimerID == "" {
		t.Fatalf("expected non-empty timer_id in reply response: %s", remLater.Body.String())
	}

	// 3. Earlier scheduled --check --remind (T+1d).
	remSooner := call("POST", "/api/super/reply", map[string]any{
		"text":   "Submit expense report",
		"check":  true,
		"remind": "at 2026-12-25 09:00",
	})
	if remSooner.Code != http.StatusOK {
		t.Fatalf("reply --check --remind (T+1d) = %d: %s", remSooner.Code, remSooner.Body.String())
	}
	var soonerResp struct {
		Entry   string `json:"entry"`
		TimerID string `json:"timer_id"`
	}
	if err := json.Unmarshal(remSooner.Body.Bytes(), &soonerResp); err != nil {
		t.Fatal(err)
	}

	// 4. Two cold unscheduled --check cards (72h and 30h old) for sort order check.
	sp.mu.Lock()
	coldOlder := sp.addEntryReplyLocked("calico", mainThread, "Renew passport", "", "", nil, nil, true)
	coldOlder.At = now.Add(-72 * time.Hour)
	coldNewer := sp.addEntryReplyLocked("calico", mainThread, "Pay utility bill", "", "", nil, nil, true)
	coldNewer.At = now.Add(-30 * time.Hour)
	sp.changedLocked()
	sp.mu.Unlock()

	snap := getSuperSnapshot(t, call)
	assertDisjointPendingAndTodos(t, snap)
	if len(snap.Pending) != 0 {
		t.Fatalf("scheduled/cold --check cards must not occupy hot pending bar: %+v", snap.Pending)
	}
	wantOrder := []string{coldOlder.ID, coldNewer.ID, soonerResp.Entry, laterResp.Entry}
	gotOrder := make([]string, len(snap.Todos))
	for i, td := range snap.Todos {
		gotOrder[i] = td.ID
	}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("todos order = %v, want %v (unscheduled oldest-first, then scheduled earliest-first)", gotOrder, wantOrder)
	}
	if snap.Todos[2].RemindAt == nil || snap.Todos[2].RemindAt.Format("2006-01-02 15:04") != "2026-12-25 09:00" {
		t.Fatalf("sooner todo remind_at = %v, want 2026-12-25 09:00", snap.Todos[2].RemindAt)
	}
	if snap.Todos[3].RemindAt == nil || snap.Todos[3].RemindAt.Format("2006-01-02 15:04") != "2026-12-27 10:00" {
		t.Fatalf("later todo remind_at = %v, want 2026-12-27 10:00", snap.Todos[3].RemindAt)
	}

	// Linked timer inherited the card's topic and summary.
	sp.mu.Lock()
	linkedTm := sp.findTimerLocked(laterResp.TimerID)
	sp.mu.Unlock()
	if linkedTm == nil || linkedTm.For != laterResp.Entry || linkedTm.Topic != "Vendor Contract" {
		t.Fatalf("linked timer = %+v, want For=%s Topic=%q", linkedTm, laterResp.Entry, "Vendor Contract")
	}

	// Notebook timers excludes linked timers (For != "") while keeping standalone timer.
	nb := getNotebookSnapshot(t, call)
	if len(nb.Timers) != 1 || nb.Timers[0].Text != "Weekly metrics digest" {
		t.Fatalf("notebook timers = %+v, want only standalone timer", nb.Timers)
	}
}

// TestCheckTodoSurvivesRestartAndBeyond600Window verifies I1 across restarts
// and >72h / >10d retention beyond the 600-entry RAM window.
func TestCheckTodoSurvivesRestartAndBeyond600Window(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)
	t0 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return t0 }

	r1 := call("POST", "/api/super/reply", map[string]any{
		"text":   "Renew domain registration",
		"check":  true,
		"remind": "at 2026-12-28 09:00",
	})
	if r1.Code != http.StatusOK {
		t.Fatalf("reply 1 = %d: %s", r1.Code, r1.Body.String())
	}
	var resp1 struct {
		Entry   string `json:"entry"`
		TimerID string `json:"timer_id"`
	}
	_ = json.Unmarshal(r1.Body.Bytes(), &resp1)

	r2 := call("POST", "/api/super/reply", map[string]any{
		"text":  "Archive quarterly tax receipts",
		"check": true,
	})
	if r2.Code != http.StatusOK {
		t.Fatalf("reply 2 = %d: %s", r2.Code, r2.Body.String())
	}
	var resp2 struct {
		Entry string `json:"entry"`
	}
	_ = json.Unmarshal(r2.Body.Bytes(), &resp2)

	// Push 620 newer entries so both --check cards roll strictly out of RAM.
	sp.mu.Lock()
	for i := 0; i < 620; i++ {
		e := sp.addEntryLocked("event", mainThread, fmt.Sprintf("bg-event-%d", i), "wk", "done")
		e.At = t0.Add(time.Duration(i+1) * time.Minute)
	}
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	// Simulate Hub restart 14 days later.
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	if !slices.Contains(reloaded.PendingIDs, resp1.Entry) || !slices.Contains(reloaded.PendingIDs, resp2.Entry) {
		t.Fatalf("loadState dropped open --check IDs: got %v, want %s and %s", reloaded.PendingIDs, resp1.Entry, resp2.Entry)
	}
	laterNow := t0.Add(14 * 24 * time.Hour) // 2026-12-24 09:00 UTC (before 12-28 remind)
	srv2 := &Server{token: "test-tok", home: sp.dir, web: fstest.MapFS{}}
	sp2 := &Super{s: srv2, db: db, dir: sp.dir, st: reloaded, subs: map[chan struct{}]bool{}, nowFn: func() time.Time { return laterNow }}
	srv2.sup = sp2
	mux2 := http.NewServeMux()
	srv2.superRoutes(mux2)
	call2 := func(method, path string, body any) *httptest.ResponseRecorder {
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux2.ServeHTTP(rec, req)
		return rec
	}

	snap := getSuperSnapshot(t, call2)
	assertDisjointPendingAndTodos(t, snap)
	if len(snap.Pending) != 0 {
		t.Fatalf("after 14d restart pending = %+v, want empty", snap.Pending)
	}
	if len(snap.Todos) != 2 || snap.Todos[0].ID != resp2.Entry || snap.Todos[1].ID != resp1.Entry {
		t.Fatalf("after 14d restart todos = %+v, want [%s, %s]", snap.Todos, resp2.Entry, resp1.Entry)
	}
	if snap.Todos[1].RemindAt == nil || snap.Todos[1].RemindAt.Format("2006-01-02 15:04") != "2026-12-28 09:00" {
		t.Fatalf("after restart scheduled todo lost remind_at: %+v", snap.Todos[1])
	}
}

// TestCheckDismissAndReplyVoidLinkedTimersNoGhostWake verifies I2 across
// dismiss, quoted reply, and defensive fireDueTimersLocked voiding.
func TestCheckDismissAndReplyVoidLinkedTimersNoGhostWake(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	// Card A: dismissed before reminder due time.
	rA := call("POST", "/api/super/reply", map[string]any{
		"text":   "Send invoice to client",
		"check":  true,
		"remind": "at 2026-12-27 09:00",
	})
	var respA struct {
		Entry   string `json:"entry"`
		TimerID string `json:"timer_id"`
	}
	_ = json.Unmarshal(rA.Body.Bytes(), &respA)

	// Card B: closed by quoted human reply before reminder due time.
	rB := call("POST", "/api/super/reply", map[string]any{
		"text":   "Confirm venue booking",
		"check":  true,
		"remind": "at 2026-12-27 10:00",
	})
	var respB struct {
		Entry   string `json:"entry"`
		TimerID string `json:"timer_id"`
	}
	_ = json.Unmarshal(rB.Body.Bytes(), &respB)

	// Card C: direct state dismissal bypassing Dismiss() to test defensive fireDueTimersLocked voiding.
	rC := call("POST", "/api/super/reply", map[string]any{
		"text":   "Check backup integrity",
		"check":  true,
		"remind": "at 2026-12-27 11:00",
	})
	var respC struct {
		Entry   string `json:"entry"`
		TimerID string `json:"timer_id"`
	}
	_ = json.Unmarshal(rC.Body.Bytes(), &respC)

	// Dismiss Card A via HTTP API.
	if rec := call("POST", "/api/super/dismiss", map[string]any{"id": respA.Entry}); rec.Code != http.StatusOK {
		t.Fatalf("dismiss A = %d: %s", rec.Code, rec.Body.String())
	}
	// Close Card B via quoted reply (triggers SSE broadcast).
	subCh := make(chan struct{}, 1)
	sp.mu.Lock()
	sp.subs[subCh] = true
	sp.mu.Unlock()
	if rec := call("POST", "/api/super/say", map[string]any{"text": "Booked already", "re": respB.Entry}); rec.Code != http.StatusOK {
		t.Fatalf("quoted reply B = %d: %s", rec.Code, rec.Body.String())
	}
	select {
	case <-subCh:
	default:
		t.Fatal("expected SSE broadcast on quoted reply closing todo")
	}

	// Verify Timers A and B are immediately disabled with silent runs.
	sp.mu.Lock()
	tmA := sp.findTimerLocked(respA.TimerID)
	tmB := sp.findTimerLocked(respB.TimerID)
	if tmA == nil || tmA.Enabled || len(tmA.Runs) == 0 || tmA.Runs[0].Status != timerRunStatusSilent {
		t.Fatalf("timer A after dismiss = %+v, want Enabled=false & Runs[0].Status=silent", tmA)
	}
	if tmB == nil || tmB.Enabled || len(tmB.Runs) == 0 || tmB.Runs[0].Status != timerRunStatusSilent {
		t.Fatalf("timer B after quoted reply = %+v, want Enabled=false & Runs[0].Status=silent", tmB)
	}
	// Mutate Card C directly without canceling timer C to exercise fireDueTimersLocked guard.
	sp.st.Dismissed[respC.Entry] = true
	trigsBefore := len(sp.st.Triggers)
	sp.mu.Unlock()

	// Advance past all 3 due times and fire due timers.
	fireAt := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	sp.mu.Lock()
	dueChecks := sp.fireDueTimersLocked(fireAt)
	trigsAfter := len(sp.st.Triggers)
	tmC := sp.findTimerLocked(respC.TimerID)
	sp.mu.Unlock()

	if len(dueChecks) != 0 {
		t.Fatalf("unexpected dueChecks: %+v", dueChecks)
	}
	if trigsAfter != trigsBefore {
		t.Fatalf("ghost trigger emitted for closed cards: before=%d after=%d", trigsBefore, trigsAfter)
	}
	if tmC == nil || tmC.Enabled || len(tmC.Runs) == 0 || tmC.Runs[0].Status != timerRunStatusSilent {
		t.Fatalf("timer C after due fire = %+v, want Enabled=false & Runs[0].Status=silent", tmC)
	}

	// Notebook timers never included any of them, and todos is now empty.
	nb := getNotebookSnapshot(t, call)
	if len(nb.Timers) != 0 {
		t.Fatalf("notebook timers = %+v, want empty", nb.Timers)
	}
	snap := getSuperSnapshot(t, call)
	if len(snap.Todos) != 0 {
		t.Fatalf("todos after closing all = %+v, want empty", snap.Todos)
	}
}

// TestCheckSupersedesChainRewritesTimerForAndFormatsPrefix verifies multi-hop
// liveAnchor resolution, [for eID] prefix injection, and cycle/hop-cap safety.
func TestCheckSupersedesChainRewritesTimerForAndFormatsPrefix(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	r1 := call("POST", "/api/super/reply", map[string]any{
		"text":   "Send updated budget",
		"check":  true,
		"remind": "at 2026-12-26 09:00",
	})
	var resp1 struct {
		Entry   string `json:"entry"`
		TimerID string `json:"timer_id"`
	}
	_ = json.Unmarshal(r1.Body.Bytes(), &resp1)

	// Supersede e1 -> e2 -> e3.
	r2 := call("POST", "/api/super/reply", map[string]any{
		"text":       "Send revised Q1 budget",
		"check":      true,
		"supersedes": []string{resp1.Entry},
	})
	var resp2 struct {
		Entry string `json:"entry"`
	}
	_ = json.Unmarshal(r2.Body.Bytes(), &resp2)

	r3 := call("POST", "/api/super/reply", map[string]any{
		"text":       "Send final Q1 budget",
		"check":      true,
		"supersedes": []string{resp2.Entry},
	})
	var resp3 struct {
		Entry string `json:"entry"`
	}
	_ = json.Unmarshal(r3.Body.Bytes(), &resp3)

	// Before due time: e3 inherits the future reminder and sits in todos.
	snap := getSuperSnapshot(t, call)
	assertDisjointPendingAndTodos(t, snap)
	if len(snap.Todos) != 1 || snap.Todos[0].ID != resp3.Entry || snap.Todos[0].RemindAt == nil {
		t.Fatalf("todos after 2-hop supersede = %+v, want [%s with remind_at]", snap.Todos, resp3.Entry)
	}

	// At due time: trigger starts with [for e3] and timer.For is rewritten to e3.
	fireAt := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	sp.mu.Lock()
	sp.fireDueTimersLocked(fireAt)
	tm := sp.findTimerLocked(resp1.TimerID)
	var lastTrig *Trigger
	if len(sp.st.Triggers) > 0 {
		lastTrig = sp.st.Triggers[len(sp.st.Triggers)-1]
	}
	sp.mu.Unlock()

	if tm == nil || tm.For != resp3.Entry {
		t.Fatalf("timer.For = %q, want rewritten %q", tm.For, resp3.Entry)
	}
	wantPrefix := "[for " + resp3.Entry + "] "
	if lastTrig == nil || !strings.HasPrefix(lastTrig.Text, wantPrefix) ||
		!strings.Contains(lastTrig.Text, "reply --check --supersedes "+resp3.Entry) ||
		!strings.Contains(lastTrig.Text, "dismiss "+resp3.Entry) {
		t.Fatalf("fired trigger text = %+v, want prefix %q with re-issue/dismiss guidance", lastTrig, wantPrefix)
	}

	// Cycle safety & >8 hop cap in liveAnchor.
	stCycle := &State{Entries: []*Entry{
		{ID: "e90", Role: "calico", Check: true, Pick: &DecisionPick{State: PickStateSuperseded, By: "e91"}},
		{ID: "e91", Role: "calico", Check: true, Pick: &DecisionPick{State: PickStateSuperseded, By: "e90"}},
	}}
	lookupCycle := func(id string) *Entry {
		for _, e := range stCycle.Entries {
			if e.ID == id {
				return e
			}
		}
		return nil
	}
	if got := liveAnchor(stCycle, "e90", lookupCycle, nil); got != "" {
		t.Fatalf("cyclic superseded chain returned %q, want empty", got)
	}
	// 9 hops (> 8 cap) returns "".
	stDeep := &State{}
	for i := 1; i <= 10; i++ {
		e := &Entry{ID: fmt.Sprintf("e%d", i), Role: "calico", Check: true}
		if i < 10 {
			e.Pick = &DecisionPick{State: PickStateSuperseded, By: fmt.Sprintf("e%d", i+1)}
		}
		stDeep.Entries = append(stDeep.Entries, e)
	}
	lookupDeep := func(id string) *Entry {
		for _, e := range stDeep.Entries {
			if e.ID == id {
				return e
			}
		}
		return nil
	}
	if got := liveAnchor(stDeep, "e1", lookupDeep, nil); got != "" {
		t.Fatalf("9-hop chain should exceed 8-hop cap, got %q", got)
	}
	if got := liveAnchor(stDeep, "e2", lookupDeep, nil); got != "e10" {
		t.Fatalf("8-hop chain from e2 = %q, want e10", got)
	}
}

// TestTimerAPIPostPatchForValidation verifies POST/PATCH /api/super/timers
// validates that `for` references an open --check or --opt card.
func TestTimerAPIPostPatchForValidation(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	rOpen := call("POST", "/api/super/reply", map[string]any{"text": "Call insurance agent", "check": true})
	var openResp struct{ Entry string }
	_ = json.Unmarshal(rOpen.Body.Bytes(), &openResp)

	rClosed := call("POST", "/api/super/reply", map[string]any{"text": "Already done task", "check": true})
	var closedResp struct{ Entry string }
	_ = json.Unmarshal(rClosed.Body.Bytes(), &closedResp)
	call("POST", "/api/super/dismiss", map[string]any{"id": closedResp.Entry})

	// POST with closed card -> 400.
	badPost := call("POST", "/api/super/timers", map[string]any{
		"spec": "in 2h",
		"text": "Follow up",
		"for":  closedResp.Entry,
	})
	if badPost.Code != http.StatusBadRequest {
		t.Fatalf("POST timer with closed for = %d, want 400", badPost.Code)
	}

	// POST with open card -> 200 and stores For.
	okPost := call("POST", "/api/super/timers", map[string]any{
		"spec": "in 2h",
		"text": "Call insurance agent",
		"for":  openResp.Entry,
	})
	if okPost.Code != http.StatusOK {
		t.Fatalf("POST timer with open for = %d: %s", okPost.Code, okPost.Body.String())
	}
	var tm Timer
	_ = json.Unmarshal(okPost.Body.Bytes(), &tm)
	if tm.For != openResp.Entry {
		t.Fatalf("created timer.For = %q, want %q", tm.For, openResp.Entry)
	}

	// PATCH to closed card -> 400.
	badPatch := call("PATCH", "/api/super/timers/"+tm.ID, map[string]any{"for": closedResp.Entry})
	if badPatch.Code != http.StatusBadRequest {
		t.Fatalf("PATCH timer with closed for = %d, want 400", badPatch.Code)
	}

	// PATCH to empty clears link.
	clearPatch := call("PATCH", "/api/super/timers/"+tm.ID, map[string]any{"for": ""})
	if clearPatch.Code != http.StatusOK {
		t.Fatalf("PATCH clear for = %d: %s", clearPatch.Code, clearPatch.Body.String())
	}
	var tmAfter Timer
	_ = json.Unmarshal(clearPatch.Body.Bytes(), &tmAfter)
	if tmAfter.For != "" {
		t.Fatalf("cleared timer.For = %q, want empty", tmAfter.For)
	}
}

// TestMessagesMDOpenTodosLineAndInlineSlicing verifies messages.md omits the
// Open todos line when empty, lists up to 8 oldest open todos with 24-rune
// clipped summaries + remind timestamps, and survives sliceMessagesTailByEntry.
func TestMessagesMDOpenTodosLineAndInlineSlicing(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	if err := sp.writeMessages(); err != nil {
		t.Fatal(err)
	}
	msgPath := filepath.Join(sp.memDir(), "messages.md")
	b0, err := os.ReadFile(msgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b0), "Open todos") {
		t.Fatalf("messages.md must omit Open todos line when 0 open todos:\n%s", string(b0))
	}

	// Create 10 open --check cards (oldest first, including scheduled and long summaries).
	var ids []string
	for i := 1; i <= 10; i++ {
		payload := map[string]any{
			"text":  fmt.Sprintf("Todo item #%02d with a deliberately long description past twenty four runes", i),
			"check": true,
		}
		if i == 2 {
			payload["remind"] = "at 2026-12-26 09:00"
		}
		rec := call("POST", "/api/super/reply", payload)
		if rec.Code != http.StatusOK {
			t.Fatalf("reply %d = %d: %s", i, rec.Code, rec.Body.String())
		}
		var r struct{ Entry string }
		_ = json.Unmarshal(rec.Body.Bytes(), &r)
		ids = append(ids, r.Entry)
		now = now.Add(time.Minute)
	}

	if err := sp.writeMessages(); err != nil {
		t.Fatal(err)
	}
	b1, err := os.ReadFile(msgPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(b1)
	if !strings.Contains(content, "Open todos, oldest first, dismiss when done: ") {
		t.Fatalf("messages.md missing Open todos line:\n%s", content)
	}
	if !strings.Contains(content, ids[1]+" ") || !strings.Contains(content, "· remind 12-26 09:00") {
		t.Fatalf("messages.md missing remind timestamp for %s:\n%s", ids[1], content)
	}
	// Oldest 8 included, 9th & 10th truncated.
	for i := 0; i < 8; i++ {
		if !strings.Contains(content, ids[i]+" ") {
			t.Fatalf("oldest todo %s missing from messages.md:\n%s", ids[i], content)
		}
	}
	for i := 8; i < 10; i++ {
		if strings.Contains(content, ids[i]+" ") {
			t.Fatalf("overflow todo %s leaked past 8-item cap in messages.md:\n%s", ids[i], content)
		}
	}

	// Verify sliceMessagesTailByEntry preserves both Active topics and Open todos lines.
	longRaw := "# Recent conversation\n\n" +
		strings.Repeat("- [12-20 10:00] Human: filler message line for truncation test\n", 40) +
		"\nActive topics (last 24h, newest first; reuse verbatim): Release Prep\n" +
		"\nOpen todos, oldest first, dismiss when done: e12 Wire rent | e15 Submit report · remind 12-26 09:00\n"
	sliced, ok := sliceMessagesTailByEntry([]byte(longRaw), "memory/messages.md", 600)
	if !ok {
		t.Fatal("sliceMessagesTailByEntry returned ok=false")
	}
	if !strings.Contains(sliced, "Active topics (last 24h") || !strings.Contains(sliced, "Open todos, oldest first") {
		t.Fatalf("sliceMessagesTailByEntry dropped footer lines:\n%s", sliced)
	}
}

// TestCLIReplyRemindAndTimerLsFor verifies CLI validation, --help output, and
// timer ls display of `for eID`.
func TestCLIReplyRemindAndTimerLsFor(t *testing.T) {
	t.Parallel()

	// --remind without --check or --opt MUST error.
	if _, err := parseReply([]string{"--remind", "in 2h", "Plain FYI"}, nil, true); err == nil {
		t.Fatal("parseReply --remind without --check/--opt must return error")
	}

	// --check --remind succeeds.
	body, err := parseReply([]string{"--check", "--remind", "at 2026-12-26 09:00", "Submit expense report"}, nil, true)
	if err != nil {
		t.Fatalf("parseReply --check --remind err = %v", err)
	}
	if body["check"] != true || body["remind"] != "at 2026-12-26 09:00" {
		t.Fatalf("parseReply body = %+v", body)
	}

	// --opt --remind succeeds.
	optBody, err := parseReply([]string{"--opt", "Yes", "--opt", "No", "--remind", "in 4h", "Confirm deploy?"}, nil, true)
	if err != nil {
		t.Fatalf("parseReply --opt --remind err = %v", err)
	}
	if optBody["remind"] != "in 4h" {
		t.Fatalf("parseReply --opt --remind body = %+v", optBody)
	}

	// reply --help documents --remind.
	var helpBuf bytes.Buffer
	if _, _, err := parseReplyWithWarnAndOutput([]string{"--help"}, nil, true, &helpBuf); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("reply --help err = %v, want flag.ErrHelp", err)
	}
	if !strings.Contains(helpBuf.String(), "-remind") || !strings.Contains(helpBuf.String(), "auto-voids once the card closes") {
		t.Fatalf("reply --help missing --remind description:\n%s", helpBuf.String())
	}

	// timer ls displays `for e42`.
	var outBuf, errBuf bytes.Buffer
	mockCall := func(method, path string, body any) ([]byte, error) {
		return json.Marshal(map[string]any{
			"timers": []*Timer{
				{
					ID:      "m7",
					Spec:    "at 2026-12-26 09:00",
					Text:    "Submit expense report",
					Topic:   "Expenses",
					For:     "e42",
					Enabled: true,
					NextRun: time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC),
				},
			},
		})
	}
	if err := runTimerCLI([]string{"ls"}, mockCall, &outBuf, &errBuf); err != nil {
		t.Fatalf("timer ls err = %v", err)
	}
	if !strings.Contains(outBuf.String(), "for e42") {
		t.Fatalf("timer ls output missing `for e42`:\n%s", outBuf.String())
	}
}

// TestStaleFollowTodoStandingKeyAndScheduledSkip verifies stale_follow adds
// >=72h unscheduled todos (>7d too) with a standing key and skips scheduled ones.
func TestStaleFollowTodoStandingKeyAndScheduledSkip(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Date(2026, 12, 24, 17, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	// Scheduled --check aged 5 days with future reminder must NOT fire stale_follow.
	rSched := call("POST", "/api/super/reply", map[string]any{
		"text":   "Waiting on contract reply",
		"check":  true,
		"remind": "at 2026-12-29 10:00",
	})
	var schedResp struct{ Entry string }
	_ = json.Unmarshal(rSched.Body.Bytes(), &schedResp)
	sp.mu.Lock()
	if e := sp.findEntryLocked(schedResp.Entry); e != nil {
		e.At = now.Add(-5 * 24 * time.Hour)
	}
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	if sig := sp.evalStaleFollowGate(now); sig.Fired {
		t.Fatalf("scheduled todo must not trigger stale_follow: %+v", sig)
	}

	// Unscheduled --check aged 10 days (>7d) fires stale_follow with standing key todo:<id>.
	rOld := call("POST", "/api/super/reply", map[string]any{
		"text":  "Reconcile annual membership",
		"check": true,
	})
	var oldResp struct{ Entry string }
	_ = json.Unmarshal(rOld.Body.Bytes(), &oldResp)
	sp.mu.Lock()
	if e := sp.findEntryLocked(oldResp.Entry); e != nil {
		e.At = now.Add(-10 * 24 * time.Hour)
	}
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	sig := sp.evalStaleFollowGate(now)
	if !sig.Fired || !slices.Contains(sig.StandingKeys, "todo:"+oldResp.Entry) {
		t.Fatalf("expected stale_follow standing key todo:%s, got %+v", oldResp.Entry, sig)
	}
}

// TestStandaloneAndLinkedTodoTopicsDeduplication verifies that:
//   - Pure standalone untagged --check cards (hot <24h, aged >24h, or scheduled
//     with --remind) are never synthesized into snap.Topics.
//   - Linked todo reminders (Timer.For != "") never falsely flag a topic with
//     HasWaitingTimer, while standalone waiting timers (For == "") still do.
//   - Named topics with hot --check or --opt cards remain in snap.Topics.
func TestStandaloneAndLinkedTodoTopicsDeduplication(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	// 1. Standalone untagged hot --check (<24h, unscheduled -> pending bar only).
	rHotSolo := call("POST", "/api/super/reply", map[string]any{
		"text":  "Pick up dry cleaning tonight",
		"check": true,
	})
	var hotSolo struct{ Entry string }
	_ = json.Unmarshal(rHotSolo.Body.Bytes(), &hotSolo)

	// 2. Standalone untagged scheduled --check (--remind -> notebook To do only).
	rSchedSolo := call("POST", "/api/super/reply", map[string]any{
		"text":   "Renew office domain registration",
		"check":  true,
		"remind": "at 2026-12-30 14:00",
	})
	var schedSolo struct{ Entry string }
	_ = json.Unmarshal(rSchedSolo.Body.Bytes(), &schedSolo)

	// 3. Standalone untagged aged --check (>24h -> notebook To do only).
	sp.mu.Lock()
	agedSolo := sp.addEntryReplyLocked("calico", mainThread, "Wire monthly rent to landlord", "", "", nil, nil, true)
	agedSolo.At = now.Add(-72 * time.Hour)
	sp.changedLocked()
	sp.mu.Unlock()

	// 4. Named topic with scheduled --check --remind (linked timer For != "" must NOT set HasWaitingTimer).
	rTopicTodo := call("POST", "/api/super/reply", map[string]any{
		"text":   "Wait on Alice contract reply",
		"topic":  "Vendor Contract",
		"check":  true,
		"remind": "at 2026-12-28 10:00",
	})
	var topicTodo struct{ Entry string }
	_ = json.Unmarshal(rTopicTodo.Body.Bytes(), &topicTodo)

	// 5. Named topic with standalone waiting timer (For == "" MUST still set HasWaitingTimer).
	call("POST", "/api/super/reply", map[string]any{
		"text":  "Canary rollout started",
		"topic": "Canary Watch",
	})
	call("POST", "/api/super/timers", map[string]any{
		"spec":  "at 2026-12-25 10:00",
		"text":  "Verify canary metrics",
		"topic": "Canary Watch",
	})

	// 6. Named topic with hot <24h --check (stays in snap.Topics and snap.Pending).
	rTopicHot := call("POST", "/api/super/reply", map[string]any{
		"text":  "Send draft reply to customer",
		"topic": "Release Check",
		"check": true,
	})
	var topicHot struct{ Entry string }
	_ = json.Unmarshal(rTopicHot.Body.Bytes(), &topicHot)

	snap := getSuperSnapshot(t, call)
	assertDisjointPendingAndTodos(t, snap)

	// Standalone untagged --check cards must live strictly in Pending / Todos and NEVER in Topics.
	topicByRoot := map[string]SuperTopicView{}
	topicByName := map[string]SuperTopicView{}
	for _, tp := range snap.Topics {
		topicByRoot[tp.RootID] = tp
		if tp.Topic != "" {
			topicByName[tp.Topic] = tp
		}
	}
	for _, id := range []string{hotSolo.Entry, schedSolo.Entry, agedSolo.ID} {
		if tp, leaked := topicByRoot[id]; leaked {
			t.Fatalf("standalone untagged --check %s leaked into snap.Topics: %+v", id, tp)
		}
	}
	// Linked reminder on Vendor Contract must NOT trigger HasWaitingTimer.
	if vc, ok := topicByName["Vendor Contract"]; ok && vc.HasWaitingTimer {
		t.Fatalf("linked todo reminder must not set HasWaitingTimer on Vendor Contract: %+v", vc)
	}
	// Standalone waiting timer on Canary Watch MUST still set HasWaitingTimer.
	if cw, ok := topicByName["Canary Watch"]; !ok || !cw.HasWaitingTimer {
		t.Fatalf("standalone waiting timer must keep HasWaitingTimer on Canary Watch: got %+v (ok=%v)", cw, ok)
	}
	// Named hot --check topic remains in snap.Topics.
	if rc, ok := topicByName["Release Check"]; !ok || rc.PendingKind != "check" || !slices.Contains(rc.PendingIDs, topicHot.Entry) {
		t.Fatalf("named hot --check topic Release Check missing or wrong pending state: %+v (ok=%v)", rc, ok)
	}
}

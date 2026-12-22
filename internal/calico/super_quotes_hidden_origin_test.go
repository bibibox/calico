package calico

import (
	"path/filepath"
	"testing"
	"time"
)

// newHiddenOriginQuoteEnv builds a Super like production: a human message, the
// worker's visible spawn row, and the worker itself carrying OriginEntry.
func newHiddenOriginQuoteEnv(t *testing.T) (*Super, *Worker, time.Time) {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	now := time.Now()
	sp := &Super{
		db:   db,
		dir:  dir,
		st:   defaultState(dir),
		subs: map[chan struct{}]bool{},
	}
	w := &Worker{Name: "img-fix", Kind: "claude", Thread: mainThread, OriginEntry: "e-human", Status: "working"}
	sp.st.Workers[w.Name] = w
	sp.st.Entries = append(sp.st.Entries,
		&Entry{ID: "e-human", Role: "user", Thread: mainThread, Text: "帮我修一下图片上传的 bug", At: now.Add(-9 * time.Minute)},
		// A visible spawn row is present: the legacy hidden-event detector used
		// to fall back to this row and lose the human origin.
		&Entry{ID: "e-spawn", Role: "event", Thread: mainThread, Ref: w.Name, Tone: "spawn", Text: "派出 img-fix（claude）：修图", At: now.Add(-8 * time.Minute)},
	)
	return sp, w, now
}

// TestHiddenWorkerEventWriteLinksEntryAndDerefsToHumanOrigin covers the real
// production path: the hidden "finished a turn" event is written together with
// its worker trigger, the trigger records t.Entry, and `calico reply --re t<id>`
// dereferences through the worker's OriginEntry even though a visible spawn row
// exists on the same thread.
func TestHiddenWorkerEventWriteLinksEntryAndDerefsToHumanOrigin(t *testing.T) {
	t.Parallel()
	sp, w, _ := newHiddenOriginQuoteEnv(t)

	sp.mu.Lock()
	trig := sp.ingestWorkerTurnLocked(w, "修好了")
	if trig == nil {
		sp.mu.Unlock()
		t.Fatal("ingestWorkerEventLocked returned nil trigger")
	}
	trig.Status = "delivered"
	entryID := trig.Entry
	trigID := trig.ID
	sp.mu.Unlock()

	if entryID == "" {
		t.Fatal("hidden worker event trigger did not record t.Entry")
	}
	hidden := sp.findEntryLocked(entryID)
	if hidden == nil {
		t.Fatalf("t.Entry %q does not resolve to an entry", entryID)
	}
	if isVisibleTimelineEvent(hidden) {
		t.Fatalf("entry %q should be hidden chatter, got visible", entryID)
	}

	if got := sp.hiddenWorkerEventNameLocked(trigID); got != "img-fix" {
		t.Fatalf("hiddenWorkerEventNameLocked(%s) = %q, want img-fix", trigID, got)
	}

	// Both the direct entry id and the trigger id must dereference to the human
	// message that spawned the worker.
	for _, re := range []string{trigID, entryID} {
		q, _, warn := sp.resolveReplyQuoteLocked(re, "")
		if q == nil || warn != "" {
			t.Fatalf("resolveReplyQuoteLocked(%s) = (%+v, %q), want human-origin quote", re, q, warn)
		}
		if q.Entry != "e-human" || q.Who != "你" || q.Text != "帮我修一下图片上传的 bug" {
			t.Fatalf("resolveReplyQuoteLocked(%s) = %+v, want Entry=e-human human message", re, q)
		}
	}

	reply, warn := sp.Reply(mainThread, "这条说明挂在人类原消息下", trigID, nil)
	if warn != "" || reply.Re == nil || reply.Re.Entry != "e-human" {
		t.Fatalf("Reply(%s) = %+v warn=%q, want Entry=e-human human-origin quote", trigID, reply.Re, warn)
	}
}

// TestLegacyChatterTriggerSemanticallyHiddenDespiteVisibleSpawn covers triggers
// written before t.Entry backfill: a pure "finished a turn" trigger with no
// entry link must still be recognized as hidden by its semantics instead of
// anchoring on the worker's visible spawn row.
func TestLegacyChatterTriggerSemanticallyHiddenDespiteVisibleSpawn(t *testing.T) {
	t.Parallel()
	sp, _, now := newHiddenOriginQuoteEnv(t)
	legacy := &Trigger{
		ID: "t-legacy", Source: "worker", Thread: mainThread, From: "img-fix", Ref: "img-fix",
		Text: "worker img-fix finished a turn. Last message:\n修好了", At: now.Add(-time.Minute), Status: "delivered",
	}
	sp.st.Triggers = append(sp.st.Triggers, legacy)

	if got := sp.hiddenWorkerEventNameLocked(legacy.ID); got != "img-fix" {
		t.Fatalf("hiddenWorkerEventNameLocked(%s) = %q, want img-fix", legacy.ID, got)
	}
	q, _, warn := sp.resolveReplyQuoteLocked(legacy.ID, "")
	if q == nil || warn != "" || q.Entry != "e-human" {
		t.Fatalf("resolveReplyQuoteLocked(%s) = (%+v, %q), want Entry=e-human", legacy.ID, q, warn)
	}

	// A report is visible and must keep its own quote rather than dereferencing.
	if !workerTriggerSemanticallyHidden(legacy, "img-fix") {
		t.Fatal("finished-turn trigger should be semantically hidden")
	}
	report := &Trigger{ID: "t-report", Source: "worker", Thread: mainThread, From: "img-fix", Ref: "img-fix",
		Text: "report from img-fix:\n修好了"}
	if workerTriggerSemanticallyHidden(report, "img-fix") {
		t.Fatal("report trigger must not be semantically hidden")
	}
}

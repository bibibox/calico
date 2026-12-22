package calico

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	"modernc.org/sqlite"
)

func TestEmitHumanProcessExitReopen(t *testing.T) {
	const (
		childDB  = "CALICO_TEST_HUMAN_RECEIPT_DB"
		childCut = "CALICO_TEST_HUMAN_RECEIPT_CUT"
		exitCode = 43
	)
	ev := HumanEvent{
		Source: "test-channel", DedupKey: "receipt-1", Text: "Please check the report",
		origin: &FeishuOriginRecord{ChatID: "test-chat", MessageID: "test-message"},
	}
	if path := os.Getenv(childDB); path != "" {
		sqlite.MustRegisterScalarFunction("test_exit_human_receipt", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			os.Exit(exitCode)
			return nil, nil
		})
		sp, sink := openHumanReceiptTest(t, path)
		ev.OnEntry = func(id string) {
			if os.Getenv(childCut) != "after" {
				t.Fatalf("entry %s published before the transaction's crash point", id)
			}
			os.Exit(exitCode)
		}
		if err := sink.EmitHuman(t.Context(), ev); err != nil {
			t.Fatal(err)
		}
		t.Fatalf("did not exit at the receipt boundary (seq %d)", sp.st.Seq)
	}
	for _, cut := range []string{"before", "after"} {
		t.Run(cut, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "receipt.db")
			sp, _ := openHumanReceiptTest(t, path)
			if cut == "before" {
				if _, err := sp.db.Exec("CREATE TRIGGER crash_human BEFORE INSERT ON kv WHEN NEW.k='seq' BEGIN SELECT test_exit_human_receipt(); END"); err != nil {
					t.Fatal(err)
				}
			}
			if err := sp.db.Close(); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEmitHumanProcessExitReopen$")
			cmd.Env = append(os.Environ(), childDB+"="+path, childCut+"="+cut)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != exitCode {
				t.Fatalf("child exit = %v, want %d\n%s", err, exitCode, out)
			}
			reopened, sink := openHumanReceiptTest(t, path)
			if cut == "before" {
				assertHumanReceiptCount(t, reopened.db, 0)
				if _, err := reopened.db.Exec("DROP TRIGGER crash_human"); err != nil {
					t.Fatal(err)
				}
			} else {
				assertHumanReceiptCount(t, reopened.db, 1)
			}
			for range 2 {
				if err := sink.EmitHuman(t.Context(), ev); err != nil {
					t.Fatal(err)
				}
			}
			assertHumanReceiptCount(t, reopened.db, 1)
			if len(reopened.st.Entries) != 1 || len(reopened.st.Triggers) != 1 {
				t.Fatalf("replay produced %d entries and %d triggers", len(reopened.st.Entries), len(reopened.st.Triggers))
			}
			entry, trigger := reopened.st.Entries[0], reopened.st.Triggers[0]
			thread := reopened.st.Threads[mainThread]
			if trigger.Entry != entry.ID || trigger.Status != "queued" || thread == nil ||
				len(thread.Triggers) != 1 || thread.Triggers[0] != trigger.ID || reopened.st.LastReadEntryID != entry.ID ||
				idNum(trigger.ID) != int64(reopened.st.Seq) {
				t.Fatalf("reopened entry, queue and thread disagree: entry=%+v trigger=%+v thread=%+v", entry, trigger, thread)
			}
		})
	}
}

func openHumanReceiptTest(t *testing.T, path string) (*Super, *managerSink) {
	t.Helper()
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := loadState(db, filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	sp := &Super{db: db, st: st, subs: map[chan struct{}]bool{}}
	return sp, &managerSink{mgr: newIntegrationManager(sp, db, nil), kind: "test-channel"}
}

func assertHumanReceiptCount(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	var dedup, entries, triggers, threads, origins, docs int
	err := db.QueryRow("SELECT (SELECT count(*) FROM integration_dedup), (SELECT count(*) FROM entries),"+
		" (SELECT count(*) FROM triggers), (SELECT count(*) FROM threads), (SELECT count(*) FROM feishu_origins),"+
		" (SELECT count(*) FROM search_docs WHERE kind='entry')").Scan(&dedup, &entries, &triggers, &threads, &origins, &docs)
	if err != nil || dedup != want || entries != want || triggers != want || threads != want || origins != want || docs != want {
		t.Fatalf("receipt rows dedup=%d entries=%d triggers=%d threads=%d origins=%d search=%d, want %d each (err %v)",
			dedup, entries, triggers, threads, origins, docs, want, err)
	}
}

func TestEmitHumanConcurrentRetryAcrossFlush(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "receipt.db")
	sp, sink := openHumanReceiptTest(t, path)
	// Abort after writing the receipt, entry, trigger and origin. A single
	// token keeps the test sensitive to failed writes consuming rate capacity.
	sink.mgr.humanBurst = 1
	sp.st.readAhead = []string{"e1", "e9"} // e1 becomes the receipt's entry
	if _, err := sp.db.Exec("CREATE TRIGGER fail_human BEFORE INSERT ON threads BEGIN SELECT RAISE(ABORT, 'test write failure'); END"); err != nil {
		t.Fatal(err)
	}
	changed, unsubscribe := sp.subscribe()
	defer unsubscribe()
	var callbacks atomic.Int32
	ev := HumanEvent{
		DedupKey: "concurrent-1", Text: "Please review this",
		origin:  &FeishuOriginRecord{ChatID: "test-chat", MessageID: "test-message"},
		OnEntry: func(string) { callbacks.Add(1) },
	}
	if err := sink.EmitHuman(t.Context(), ev); err == nil {
		t.Fatal("failed SQLite write returned success")
	}
	if sp.st.Seq != 0 || sp.st.LastReadEntryID != "" || len(sp.st.readAhead) != 2 || len(sp.st.Entries) != 0 || len(sp.st.Triggers) != 0 || callbacks.Load() != 0 {
		t.Fatalf("failed write published state: seq=%d cursor=%q entries=%d triggers=%d callbacks=%d",
			sp.st.Seq, sp.st.LastReadEntryID, len(sp.st.Entries), len(sp.st.Triggers), callbacks.Load())
	}
	select {
	case <-changed:
		t.Fatal("failed write broadcast an SSE update")
	default:
	}
	assertHumanReceiptCount(t, sp.db, 0)
	if _, err := sp.db.Exec("DROP TRIGGER fail_human"); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			<-start
			if i%4 == 0 {
				if err := sp.flushErr(); err != nil {
					t.Error(err)
				}
			} else if err := sink.EmitHuman(t.Context(), ev); err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()
	if callbacks.Load() != 1 {
		t.Fatalf("successful receipt callbacks = %d, want 1", callbacks.Load())
	}
	assertHumanReceiptCount(t, sp.db, 1)
	if len(sp.st.Entries) != 1 || len(sp.st.Triggers) != 1 || sp.st.LastReadEntryID != sp.st.Entries[0].ID {
		t.Fatal("replayed receipt was duplicated or lost its read marker")
	}
	var read string
	if err := sp.db.QueryRow("SELECT v FROM kv WHERE k=?", readAheadKV).Scan(&read); err != nil || read != `["e9"]` || !slices.Equal(sp.st.readAhead, []string{"e9"}) {
		t.Fatalf("read-ahead = %v, kv %s (err %v); want [e9]", sp.st.readAhead, read, err)
	}
}

func TestFeishuPickRollbackCanRetry(t *testing.T) {
	t.Parallel()
	_, sp, fa, _, sink := setupFeishuTestHarness(t)
	sp.mu.Lock()
	card := sp.addEntryReplyLocked("calico", mainThread, "Apply this option?", "", "", nil, []string{"Apply", "Skip"}, false)
	sp.saveDreamSkillStoreLocked(dreamSkillStore{Items: []DreamSkillSuggestion{{
		Key: "create:receipt-test", Status: dreamSkillStatusSurfaced, SurfacedEntry: card.ID,
	}}})
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	if err := saveIntegrationMessage(sp.db, IntegrationMessage{
		EntryID: card.ID, Kind: feishuKind, ChatID: "test-chat", ExternalID: "test-card",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.db.Exec("CREATE TRIGGER fail_pick BEFORE INSERT ON triggers BEGIN SELECT RAISE(ABORT, 'test write failure'); END"); err != nil {
		t.Fatal(err)
	}
	callback := &larkcallback.CardActionTriggerEvent{
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "test-chat", OpenMessageID: "test-card"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": card.ID, "opt_idx": 0}},
		},
	}
	assertSkillStatus := func(want string) {
		t.Helper()
		st, _, _, err := loadStateWithKV(sp.db, sp.dir)
		if err != nil {
			t.Fatal(err)
		}
		reopened := &Super{st: st}
		for _, instance := range []*Super{sp, reopened} {
			instance.mu.Lock()
			items := instance.loadDreamSkillStoreLocked().Items
			instance.mu.Unlock()
			if len(items) != 1 || items[0].Status != want {
				t.Fatalf("dream skill status: got %+v, want %s", items, want)
			}
		}
	}
	resp, err := fa.handleCardAction(t.Context(), callback, sink)
	if err != nil || resp.Toast == nil || resp.Toast.Type != "error" {
		t.Fatalf("failed card choice response = %+v, err = %v", resp, err)
	}
	rec, err := getIntegrationMessage(sp.db, card.ID, feishuKind)
	if err != nil || rec == nil || rec.Resolved || loadEntryByID(sp.db, card.ID).Pick != nil ||
		card.Pick != nil || len(sp.st.Triggers) != 0 || sp.LastReadEntryID() != "" {
		t.Fatalf("failed card choice committed state: record=%+v pick=%+v queued=%d err=%v", rec, card.Pick, len(sp.st.Triggers), err)
	}
	assertSkillStatus(dreamSkillStatusSurfaced)
	if _, err := sp.db.Exec("DROP TRIGGER fail_pick"); err != nil {
		t.Fatal(err)
	}
	resp, err = fa.handleCardAction(t.Context(), callback, sink)
	if err != nil || resp.Toast == nil || resp.Toast.Type != "success" {
		t.Fatalf("retry card choice response = %+v, err = %v", resp, err)
	}
	rec, err = getIntegrationMessage(sp.db, card.ID, feishuKind)
	if err != nil || rec == nil || !rec.Resolved || card.Pick == nil || card.Pick.Text != "Apply" ||
		len(sp.st.Triggers) != 1 || sp.LastReadEntryID() != card.ID {
		t.Fatalf("retry card choice did not commit: record=%+v pick=%+v queued=%d err=%v", rec, card.Pick, len(sp.st.Triggers), err)
	}
	assertSkillStatus(dreamSkillStatusResolved)
}

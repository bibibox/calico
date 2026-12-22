package calico

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReplySupersedesCLIParsingAndHelp(t *testing.T) {
	t.Parallel()

	t.Run("comma-separated flag", func(t *testing.T) {
		t.Parallel()
		body, _, err := parseReplyWithWarn([]string{"--supersedes", "e12,e34", "--opt", "Ship", "Updated choice"}, strings.NewReader(""), true)
		if err != nil {
			t.Fatalf("parseReplyWithWarn: %v", err)
		}
		got, _ := body["supersedes"].([]string)
		want := []string{"e12", "e34"}
		if !slices.Equal(got, want) {
			t.Fatalf("supersedes = %#v, want %#v", got, want)
		}
	})

	t.Run("repeatable hash-prefixed and deduplicated after positional text", func(t *testing.T) {
		t.Parallel()
		body, _, err := parseReplyWithWarn([]string{"Replacement update", "--supersedes", "#e12", "--supersedes", " e34 , #e12 "}, strings.NewReader(""), true)
		if err != nil {
			t.Fatalf("parseReplyWithWarn: %v", err)
		}
		got, _ := body["supersedes"].([]string)
		want := []string{"e12", "e34"}
		if !slices.Equal(got, want) {
			t.Fatalf("supersedes = %#v, want %#v", got, want)
		}
	})

	t.Run("empty list omitted", func(t *testing.T) {
		t.Parallel()
		body, _, err := parseReplyWithWarn([]string{"--supersedes", " , # , ", "Plain update"}, strings.NewReader(""), true)
		if err != nil {
			t.Fatalf("parseReplyWithWarn: %v", err)
		}
		if _, ok := body["supersedes"]; ok {
			t.Fatalf("expected empty supersedes to be omitted, got %#v", body["supersedes"])
		}
	})

	t.Run("help includes supersedes flag", func(t *testing.T) {
		t.Parallel()
		var out bytes.Buffer
		_, _, err := parseReplyWithWarnAndOutput([]string{"--help"}, strings.NewReader(""), true, &out)
		if err == nil {
			t.Fatal("expected flag.ErrHelp")
		}
		if !strings.Contains(out.String(), "-supersedes") {
			t.Fatalf("reply --help missing -supersedes:\n%s", out.String())
		}
	})
}

func TestReplySupersedesExplicitEndToEndAndPersistence(t *testing.T) {
	t.Parallel()
	sp, mux, dir := newDupOptHarness(t)

	postJSON := func(path string, payload map[string]any) (int, map[string]any) {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer test-tok")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s response (%d): %v (%s)", path, rec.Code, err, rec.Body.String())
		}
		return rec.Code, out
	}

	// Seed a variety of cards:
	// 1) oldOpt1: >2h old (outside 30m auto-supersede window), different topic & options, with approval token.
	// 2) oldOpt2: open option card.
	// 3) oldCheck: open standalone --check card.
	// 4) unrelatedOpt: must remain pending.
	// 5) alreadyPicked: already answered by human; must never be overwritten.
	// 6) plainMsg: normal non-pending Calico update; must never be marked superseded/dismissed.
	// 7) otherThreadOpt: open card in another thread; must stay isolated.
	// 8) offWindowOpt: open card persisted only in SQLite + PendingIDs (rolled off memory window).
	oldOpt1, _, err := sp.postReplyWithGrounding(mainThread, "Approve outbound comment?", "", "", []string{"Send", "Skip"}, false, nil, SourceMeta{}, false, "Topic A", nil, approvalScope{
		action: "forge_comment", target: "acme/repo#1", label: "forge_comment",
	})
	if err != nil {
		t.Fatalf("create oldOpt1: %v", err)
	}
	oldOpt2, _ := sp.ReplyWithTopic(mainThread, "Pick rollout step?", "", []string{"Step 1", "Step 2"}, false, nil, SourceMeta{}, false, "Topic B")
	oldCheck, _ := sp.ReplyWithTopic(mainThread, "Review checklist before deploy", "", nil, true, nil, SourceMeta{}, false, "Topic C")
	unrelatedOpt, _ := sp.ReplyWithTopic(mainThread, "Unrelated decision", "", []string{"Alpha", "Beta"}, false, nil, SourceMeta{}, false, "Topic D")
	alreadyPicked, _ := sp.ReplyWithTopic(mainThread, "Already decided", "", []string{"Yes", "No"}, false, nil, SourceMeta{}, false, "Topic E")
	plainMsg, _ := sp.Reply(mainThread, "Plain status note", "", nil)
	otherThreadOpt, _ := sp.Reply("thread:worker-1", "Worker thread card", "", []string{"Continue", "Stop"})
	offWindowOpt, _ := sp.ReplyWithTopic(mainThread, "Older off-window decision", "", []string{"Keep", "Drop"}, false, nil, SourceMeta{}, false, "Topic F")

	// Backdate oldOpt1 past the 30-minute automatic dedup window (still within 24h Needs you window),
	// mark alreadyPicked as picked, and flush so offWindowOpt exists in SQLite before evicting it from memory.
	sp.mu.Lock()
	oldOpt1.At = time.Now().Add(-3 * time.Hour)
	alreadyPicked.Pick = &DecisionPick{State: "picked", Text: "Yes", At: time.Now()}
	sp.untrackPendingLocked(alreadyPicked.ID)
	sp.mu.Unlock()
	sp.flush()

	sp.mu.Lock()
	sp.st.Entries = slices.DeleteFunc(sp.st.Entries, func(e *Entry) bool {
		return e != nil && e.ID == offWindowOpt.ID
	})
	delete(sp.entryCache, offWindowOpt.ID)
	sp.mu.Unlock()

	// Verify pre-conditions: Needs you includes oldOpt1, oldOpt2, oldCheck, unrelatedOpt, offWindowOpt.
	beforePending := dupPendingIDs(sp)
	for _, wantID := range []string{oldOpt1.ID, oldOpt2.ID, oldCheck.ID, unrelatedOpt.ID, offWindowOpt.ID} {
		if !slices.Contains(beforePending, wantID) {
			t.Fatalf("expected %s in pending before supersede, got %v", wantID, beforePending)
		}
	}

	// Post replacement reply explicitly superseding old cards (including comma-separated & # prefix,
	// plus non-targets that must be safely ignored).
	code, resp := postJSON("/api/super/reply", map[string]any{
		"text":    "Consolidated plan ready; please confirm the updated approach.",
		"topic":   "Topic Z",
		"options": []string{"Proceed with consolidated plan", "Hold off"},
		"supersedes": []string{
			"#" + oldOpt1.ID + "," + oldOpt2.ID,
			oldCheck.ID,
			offWindowOpt.ID,
			alreadyPicked.ID,
			plainMsg.ID,
			otherThreadOpt.ID,
			"e999999",
		},
	})
	if code != http.StatusOK {
		t.Fatalf("POST /api/super/reply HTTP %d: %+v", code, resp)
	}
	newID, _ := resp["entry"].(string)
	if newID == "" {
		t.Fatalf("missing new entry id in response: %+v", resp)
	}
	rawSup, _ := resp["superseded"].([]any)
	var gotSup []string
	for _, v := range rawSup {
		if s, ok := v.(string); ok {
			gotSup = append(gotSup, s)
		}
	}
	wantSup := []string{oldOpt1.ID, oldOpt2.ID, oldCheck.ID, offWindowOpt.ID}
	if !slices.Equal(gotSup, wantSup) {
		t.Fatalf("response superseded = %v, want %v", gotSup, wantSup)
	}

	// Verify Needs you: superseded cards disappeared; unrelatedOpt + newID remain.
	afterPending := dupPendingIDs(sp)
	for _, closedID := range wantSup {
		if slices.Contains(afterPending, closedID) {
			t.Fatalf("superseded card %s still in pending: %v", closedID, afterPending)
		}
	}
	for _, liveID := range []string{unrelatedOpt.ID, newID} {
		if !slices.Contains(afterPending, liveID) {
			t.Fatalf("expected %s to remain pending, got %v", liveID, afterPending)
		}
	}

	// Verify Pick metadata, Dismissed flag, approval revocation, and non-target safety.
	for _, closedID := range []string{oldOpt1.ID, oldOpt2.ID, oldCheck.ID} {
		e := dupEntry(sp, closedID)
		if e == nil || e.Pick == nil || e.Pick.State != PickStateSuperseded || e.Pick.By != newID {
			t.Fatalf("entry %s Pick = %+v, want superseded by %s", closedID, e.Pick, newID)
		}
	}
	sp.mu.Lock()
	for _, closedID := range wantSup {
		if !sp.st.Dismissed[closedID] {
			t.Fatalf("expected sp.st.Dismissed[%s] = true", closedID)
		}
	}
	if sp.st.Dismissed[plainMsg.ID] {
		t.Fatalf("plain message %s must not be marked dismissed", plainMsg.ID)
	}
	if e := sp.findEntryLocked(plainMsg.ID); e.Pick != nil {
		t.Fatalf("plain message %s Pick = %+v, want nil", plainMsg.ID, e.Pick)
	}
	if e := sp.findEntryLocked(alreadyPicked.ID); e.Pick == nil || e.Pick.State != "picked" {
		t.Fatalf("alreadyPicked %s Pick = %+v, want picked", alreadyPicked.ID, e.Pick)
	}
	if e := sp.findEntryLocked(otherThreadOpt.ID); e.Pick != nil || sp.st.Dismissed[otherThreadOpt.ID] {
		t.Fatalf("other-thread card %s must remain open, got Pick=%+v dismissed=%v", otherThreadOpt.ID, e.Pick, sp.st.Dismissed[otherThreadOpt.ID])
	}
	sp.mu.Unlock()

	// Approval bound to oldOpt1 must have been revoked when superseded.
	sp.mu.Lock()
	rec := sp.findApprovalByEntryLocked(oldOpt1.ID)
	sp.mu.Unlock()
	if rec == nil || rec.Status != approvalStatusRevoked {
		t.Fatalf("oldOpt1 approval record = %+v, want status %q", rec, approvalStatusRevoked)
	}

	// Chain compression + plain-text closure reply superseding newID:
	// oldOpt1.Pick.By must compress straight to closureID, and newID disappears from Needs you.
	code2, resp2 := postJSON("/api/super/reply", map[string]any{
		"text":       "Worker finished the task; no further decision needed.",
		"supersedes": []string{newID},
	})
	if code2 != http.StatusOK {
		t.Fatalf("closure reply HTTP %d: %+v", code2, resp2)
	}
	closureID, _ := resp2["entry"].(string)
	if e := dupEntry(sp, newID); e == nil || e.Pick == nil || e.Pick.State != PickStateSuperseded || e.Pick.By != closureID {
		t.Fatalf("newID Pick = %+v, want superseded by %s", e.Pick, closureID)
	}
	if e := dupEntry(sp, oldOpt1.ID); e == nil || e.Pick == nil || e.Pick.By != closureID {
		t.Fatalf("chain compression: oldOpt1 Pick.By = %+v, want %s", e.Pick, closureID)
	}
	if pendingNow := dupPendingIDs(sp); !slices.Equal(pendingNow, []string{unrelatedOpt.ID}) {
		t.Fatalf("pending after closure supersede = %v, want [%s]", pendingNow, unrelatedOpt.ID)
	}

	// Persistence across reload/restart: reopen fresh State from SQLite and verify
	// none of the superseded cards resurrect in Needs you.
	reloaded, err := loadState(sp.db, dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	reloadedPending, _ := pendingForThread(reloaded, mainThread, time.Now(), pendingMaxAge, func(id string) *Entry {
		return loadEntryByID(sp.db, id)
	})
	var reloadedPendingIDs []string
	for _, p := range reloadedPending {
		reloadedPendingIDs = append(reloadedPendingIDs, p.ID)
	}
	if !slices.Equal(reloadedPendingIDs, []string{unrelatedOpt.ID}) {
		t.Fatalf("reloaded pending = %v, want [%s]", reloadedPendingIDs, unrelatedOpt.ID)
	}
	if offReloaded := loadEntryByID(sp.db, offWindowOpt.ID); offReloaded == nil || offReloaded.Pick == nil || offReloaded.Pick.State != PickStateSuperseded || offReloaded.Pick.By != newID {
		t.Fatalf("reloaded off-window entry Pick = %+v, want superseded by %s", offReloaded, newID)
	}
}

func TestDismissCLICommaHashAndReloadPersistence(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "router-dismiss-e2e")
	call, _ := makeTestHubCaller(t, hub.srv, hub.token)

	c1, _ := hub.sup.Reply(mainThread, "Pending card 1", "", []string{"A", "B"})
	c2, _ := hub.sup.Reply(mainThread, "Pending card 2", "", []string{"C", "D"})
	c3, _ := hub.sup.Reply(mainThread, "Pending check 3", "", nil)
	hub.sup.mu.Lock()
	c3.Check = true
	hub.sup.trackPendingLocked(c3.ID)
	hub.sup.mu.Unlock()
	keep, _ := hub.sup.Reply(mainThread, "Keep pending", "", []string{"Keep", "Skip"})
	hub.sup.flush()

	// Help text mentions space- or comma-separated IDs.
	var out, errOut bytes.Buffer
	if err := runDismissCLI([]string{"--help"}, call, &out, &errOut); err != nil {
		t.Fatalf("dismiss --help: %v", err)
	}
	if !strings.Contains(out.String(), "e123,e456") {
		t.Fatalf("dismiss --help missing comma-separated usage hint:\n%s", out.String())
	}

	// Single #-prefixed ID via `calico dismiss #e...`.
	out.Reset()
	if err := runDismissCLI([]string{"#" + c1.ID}, call, &out, &errOut); err != nil {
		t.Fatalf("dismiss #%s: %v", c1.ID, err)
	}
	if !strings.Contains(out.String(), "dismissed reminder: "+c1.ID) {
		t.Fatalf("unexpected single dismiss output: %q", out.String())
	}

	// Multiple comma-separated + #-prefixed IDs via `calico dismiss e2,#e3`.
	out.Reset()
	if err := runDismissCLI([]string{c2.ID + ",#" + c3.ID}, call, &out, &errOut); err != nil {
		t.Fatalf("dismiss %s,#%s: %v", c2.ID, c3.ID, err)
	}
	if !strings.Contains(out.String(), c2.ID) || !strings.Contains(out.String(), c3.ID) {
		t.Fatalf("unexpected batch dismiss output: %q", out.String())
	}

	// Verify via GET /api/super/pins that only `keep` remains in pending.
	b, err := call(http.MethodGet, "/api/super/pins", nil)
	if err != nil {
		t.Fatalf("GET /api/super/pins: %v", err)
	}
	var view superPinsView
	if err := json.Unmarshal(b, &view); err != nil {
		t.Fatalf("decode pins: %v", err)
	}
	if len(view.Pending) != 1 || view.Pending[0].ID != keep.ID {
		t.Fatalf("pending after dismiss = %+v, want only [%s]", view.Pending, keep.ID)
	}

	// Reload from SQLite and verify dismissed cards never reappear.
	reloaded, err := loadState(hub.sup.db, hub.sup.dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	reloadedPending, _ := pendingForThread(reloaded, mainThread, time.Now(), pendingMaxAge, func(id string) *Entry {
		return loadEntryByID(hub.sup.db, id)
	})
	if len(reloadedPending) != 1 || reloadedPending[0].ID != keep.ID {
		t.Fatalf("reloaded pending = %+v, want only [%s]", reloadedPending, keep.ID)
	}
	for _, id := range []string{c1.ID, c2.ID, c3.ID} {
		if !reloaded.Dismissed[id] {
			t.Fatalf("reloaded.Dismissed[%s] = false, want true", id)
		}
		e := loadEntryByID(hub.sup.db, id)
		if e == nil || e.Pick == nil || e.Pick.State != "dismissed" {
			t.Fatalf("reloaded entry %s Pick = %+v, want dismissed", id, e)
		}
	}
}

func TestRouterDocExplicitSupersedeAndDismissContract(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatalf("read ROUTER.md: %v", err)
	}
	checkRouterDocBudget(t, b)
	doc := string(b)
	for _, want := range []string{"--supersedes", "dismiss"} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ROUTER.md missing explicit card cleanup hint %q:\n%s", want, doc)
		}
	}
	activeMirror := routerInstructionFile(sp.st.Settings.RouterKind)
	mb, err := os.ReadFile(filepath.Join(sp.routerDir(), activeMirror))
	if err != nil {
		t.Fatalf("read %s: %v", activeMirror, err)
	}
	if string(mb) != doc {
		t.Fatalf("%s diverged from ROUTER.md", activeMirror)
	}
}

func TestAuto30MinAnd24hLimitsUnchanged(t *testing.T) {
	t.Parallel()
	if pendingMaxAge != 24*time.Hour {
		t.Fatalf("pendingMaxAge = %v, want 24h", pendingMaxAge)
	}
	if dupOptScanAge != 30*time.Minute {
		t.Fatalf("dupOptScanAge = %v, want 30m", dupOptScanAge)
	}
	sp, _, _ := newDupOptHarness(t)
	old, _ := sp.Reply(mainThread, "Earlier ask", "", []string{"Deploy now", "Wait"})
	sp.mu.Lock()
	old.At = time.Now().Add(-45 * time.Minute)
	sp.mu.Unlock()
	// Without --supersedes, an identical-option card past 30m must NOT auto-supersede.
	newer, _ := sp.Reply(mainThread, "Newer ask", "", []string{"Deploy now", "Wait"})
	if e := dupEntry(sp, old.ID); e.Pick != nil {
		t.Fatalf("old card past 30m auto-superseded without --supersedes: %+v", e.Pick)
	}
	pending := dupPendingIDs(sp)
	if !slices.Contains(pending, old.ID) || !slices.Contains(pending, newer.ID) {
		t.Fatalf("expected both %s and %s pending, got %v", old.ID, newer.ID, pending)
	}
}

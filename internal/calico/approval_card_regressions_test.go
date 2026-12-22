package calico

// Deterministic regressions from upstream's approval card state-machine
// property tests (the rapid-driven suite itself is not ported: it needs a new
// test dependency).

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// TestApprovalCardStateMachineRegressions locks in deterministic regressions for
// all 4 outbound approval/pending card state-machine defects and the 4-step
// approval-token bypass chain uncovered by rapid state-machine testing.
func TestApprovalCardStateMachineRegressions(t *testing.T) {
	t.Parallel()

	newEnv := func(t *testing.T) (*Super, *sql.DB, func(string, string, any) (int, []byte)) {
		t.Helper()
		dir := t.TempDir()
		db, err := openDB(filepath.Join(dir, "herd.db"))
		if err != nil {
			t.Fatalf("openDB: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		st, err := loadState(db, dir)
		if err != nil {
			t.Fatalf("loadState: %v", err)
		}
		const tok = "regression-owner-tok"
		srv := &Server{token: tok, home: dir, web: fstest.MapFS{}}
		sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
		srv.sup = sp
		t.Cleanup(sp.stopRouterDebounceTimer)
		mux := http.NewServeMux()
		srv.superRoutes(mux)
		call := func(method, path string, payload any) (int, []byte) {
			t.Helper()
			var body *bytes.Reader
			if payload != nil {
				raw, err := json.Marshal(payload)
				if err != nil {
					t.Fatalf("marshal %s %s: %v", method, path, err)
				}
				body = bytes.NewReader(raw)
			} else {
				body = bytes.NewReader(nil)
			}
			req := httptest.NewRequest(method, path, body)
			req.Header.Set("Authorization", "Bearer "+tok)
			if payload != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			return rec.Code, rec.Body.Bytes()
		}
		return sp, db, call
	}

	mustPostReply := func(t *testing.T, call func(string, string, any) (int, []byte), payload map[string]any) string {
		t.Helper()
		code, raw := call(http.MethodPost, "/api/super/reply", payload)
		if code != http.StatusOK {
			t.Fatalf("POST /api/super/reply failed: HTTP %d %s", code, raw)
		}
		var out struct {
			OK    bool   `json:"ok"`
			Entry string `json:"entry"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || !out.OK || out.Entry == "" {
			t.Fatalf("decode reply response: err=%v body=%s", err, raw)
		}
		return out.Entry
	}

	assertTokenStatus := func(t *testing.T, sp *Super, db *sql.DB, entryID, wantStatus string) string {
		t.Helper()
		memRec, ok := sp.approvalStatusForEntry(entryID)
		if !ok || memRec.Token == "" {
			t.Fatalf("entry %s missing approval token", entryID)
		}
		if memRec.Status != wantStatus {
			t.Fatalf("entry %s mem token status=%q, want %q", entryID, memRec.Status, wantStatus)
		}
		row := db.QueryRow(`SELECT `+approvalTokenSelectCols+` FROM approval_tokens WHERE token = ?`, memRec.Token)
		dbRec, err := scanApprovalTokenRowErr(row)
		if err != nil {
			t.Fatalf("entry %s sqlite approval_tokens lookup: %v", entryID, err)
		}
		if dbRec.Status != wantStatus {
			t.Fatalf("entry %s sqlite token status=%q, want %q", entryID, dbRec.Status, wantStatus)
		}
		return memRec.Token
	}

	t.Run("bug1_silent_pick_terminal_guard_rejects_resolved_cards_and_keeps_receded_and_dedup", func(t *testing.T) {
		t.Parallel()
		sp, db, call := newEnv(t)

		// (a) Dismissed card rejects silent pick with 409, zero trigger, token stays revoked.
		dismissedID := mustPostReply(t, call, map[string]any{
			"text":            "Draft A ready to send?",
			"options":         []string{"Confirm send", "Cancel"},
			"approval_action": approvalActionFeishuReply,
			"approval_target": "chat:a",
		})
		if code, raw := call(http.MethodPost, "/api/super/dismiss", map[string]any{"id": dismissedID}); code != http.StatusOK {
			t.Fatalf("dismiss A: HTTP %d %s", code, raw)
		}
		assertTokenStatus(t, sp, db, dismissedID, approvalStatusRevoked)
		sp.mu.Lock()
		trigBefore := len(sp.st.Triggers)
		sp.mu.Unlock()
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":   dismissedID,
			"pick": true,
			"text": "Confirm send",
		}); code != http.StatusConflict || !strings.Contains(string(raw), `"code":"card_already_resolved"`) {
			t.Fatalf("silent pick on dismissed card: HTTP %d %s, want 409 card_already_resolved", code, raw)
		}
		sp.mu.Lock()
		eA := cloneEntry(sp.findEntryLocked(dismissedID))
		trigAfter := len(sp.st.Triggers)
		sp.mu.Unlock()
		if eA.Pick == nil || eA.Pick.State != "dismissed" {
			t.Fatalf("dismissed card Pick mutated: %+v", eA.Pick)
		}
		if trigAfter != trigBefore {
			t.Fatalf("dismissed card silent pick dispatched %d extra triggers", trigAfter-trigBefore)
		}
		assertTokenStatus(t, sp, db, dismissedID, approvalStatusRevoked)

		// (b) Superseded card rejects silent pick with 409.
		oldID := mustPostReply(t, call, map[string]any{
			"text":            "Draft B v1?",
			"options":         []string{"Confirm send", "Cancel"},
			"approval_action": approvalActionForgeComment,
			"approval_target": "pr:b",
		})
		newID := mustPostReply(t, call, map[string]any{
			"text":            "Draft B v2?",
			"options":         []string{"Confirm send", "Cancel"},
			"supersedes":      []string{oldID},
			"approval_action": approvalActionForgeComment,
			"approval_target": "pr:b",
		})
		sp.mu.Lock()
		trigBefore = len(sp.st.Triggers)
		sp.mu.Unlock()
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":   oldID,
			"pick": true,
			"text": "Confirm send",
		}); code != http.StatusConflict {
			t.Fatalf("silent pick on superseded card: HTTP %d %s, want 409", code, raw)
		}
		sp.mu.Lock()
		eOld := cloneEntry(sp.findEntryLocked(oldID))
		trigAfter = len(sp.st.Triggers)
		sp.mu.Unlock()
		if eOld.Pick == nil || eOld.Pick.State != PickStateSuperseded || eOld.Pick.By != newID {
			t.Fatalf("superseded card Pick mutated: %+v", eOld.Pick)
		}
		if trigAfter != trigBefore {
			t.Fatalf("superseded card silent pick dispatched %d extra triggers", trigAfter-trigBefore)
		}
		assertTokenStatus(t, sp, db, oldID, approvalStatusRevoked)
		assertTokenStatus(t, sp, db, newID, approvalStatusPending)

		// (c) Already-picked card rejects second pick with 409 (both decline->approve
		// and approve->decline), while exact client_msg_id retry still returns 200 duplicate.
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":            newID,
			"pick":          true,
			"text":          "Cancel",
			"client_msg_id": "pick-cancel-1",
		}); code != http.StatusOK {
			t.Fatalf("first pick Cancel: HTTP %d %s", code, raw)
		}
		assertTokenStatus(t, sp, db, newID, approvalStatusRevoked)
		// Legitimate same client_msg_id retry stays idempotent 200.
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":            newID,
			"pick":          true,
			"text":          "Cancel",
			"client_msg_id": "pick-cancel-1",
		}); code != http.StatusOK || !strings.Contains(string(raw), `"duplicate":true`) {
			t.Fatalf("client_msg_id retry: HTTP %d %s, want 200 duplicate:true", code, raw)
		}
		sp.mu.Lock()
		trigBefore = len(sp.st.Triggers)
		sp.mu.Unlock()
		// Different pick on already-picked card MUST return 409 without overwriting Pick.
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":   newID,
			"pick": true,
			"text": "Confirm send",
		}); code != http.StatusConflict {
			t.Fatalf("second pick on already-picked card: HTTP %d %s, want 409", code, raw)
		}
		sp.mu.Lock()
		eNew := cloneEntry(sp.findEntryLocked(newID))
		trigAfter = len(sp.st.Triggers)
		sp.mu.Unlock()
		if eNew.Pick == nil || eNew.Pick.State != "picked" || eNew.Pick.Text != "Cancel" {
			t.Fatalf("picked card overwritten: %+v", eNew.Pick)
		}
		if trigAfter != trigBefore {
			t.Fatalf("second pick dispatched %d extra triggers", trigAfter-trigBefore)
		}
		assertTokenStatus(t, sp, db, newID, approvalStatusRevoked)

		// Approve first, then attempt to overwrite with Cancel -> 409, token stays active (I5).
		approvedID := mustPostReply(t, call, map[string]any{
			"text":            "Draft C ready?",
			"options":         []string{"Confirm send", "Cancel"},
			"approval_action": approvalActionForgeComment,
			"approval_target": "pr:42",
		})
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":   approvedID,
			"pick": true,
			"text": "Confirm send",
		}); code != http.StatusOK {
			t.Fatalf("approve C: HTTP %d %s", code, raw)
		}
		assertTokenStatus(t, sp, db, approvedID, approvalStatusActive)
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":   approvedID,
			"pick": true,
			"text": "Cancel",
		}); code != http.StatusConflict {
			t.Fatalf("re-pick Cancel on active card: HTTP %d %s, want 409", code, raw)
		}
		assertTokenStatus(t, sp, db, approvedID, approvalStatusActive)

		// (d) Receded (non-terminal) card MUST still accept late silent pick and activate token.
		recededID := mustPostReply(t, call, map[string]any{
			"text":            "Draft D ready?",
			"options":         []string{"Confirm send", "Cancel"},
			"approval_action": approvalActionFeishuReply,
			"approval_target": "chat:d",
		})
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"text": "quick unrelated note",
		}); code != http.StatusOK {
			t.Fatalf("unquoted note to recede D: HTTP %d %s", code, raw)
		}
		sp.mu.Lock()
		eRec := cloneEntry(sp.findEntryLocked(recededID))
		sp.mu.Unlock()
		if eRec.Pick == nil || eRec.Pick.State != PickStateReceded {
			t.Fatalf("expected D receded, got %+v", eRec.Pick)
		}
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":   recededID,
			"pick": true,
			"text": "Confirm send",
		}); code != http.StatusOK {
			t.Fatalf("late pick on receded card: HTTP %d %s, want 200", code, raw)
		}
		assertTokenStatus(t, sp, db, recededID, approvalStatusActive)
	})

	t.Run("bug2_quoted_text_reply_revokes_token_and_blocks_4step_bypass_chain", func(t *testing.T) {
		t.Parallel()
		sp, db, call := newEnv(t)

		payloadSHA := testSHA256Hex("outbound-draft-body")
		// Step 1: Create scoped approval card (token = pending).
		cardID := mustPostReply(t, call, map[string]any{
			"text":                    "Approve sending draft?",
			"options":                 []string{"Confirm send", "Cancel"},
			"approval_action":         approvalActionFeishuReply,
			"approval_target":         "chat:bypass",
			"approval_payload_sha256": payloadSHA,
		})
		tok := assertTokenStatus(t, sp, db, cardID, approvalStatusPending)

		// Step 2: Human closes card via quoted plain-text reply (pick: false).
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":   cardID,
			"pick": false,
			"text": "Hold off, revise the numbers first",
		}); code != http.StatusOK {
			t.Fatalf("quoted reply: HTTP %d %s", code, raw)
		}
		// Token MUST immediately transition to revoked in both memory and SQLite.
		assertTokenStatus(t, sp, db, cardID, approvalStatusRevoked)
		sp.mu.Lock()
		eAfterQuote := cloneEntry(sp.findEntryLocked(cardID))
		isDismissed := sp.st.Dismissed[cardID]
		trigBefore := len(sp.st.Triggers)
		sp.mu.Unlock()
		if eAfterQuote.Pick == nil || eAfterQuote.Pick.State != "custom" || !isDismissed {
			t.Fatalf("card after quoted reply: Pick=%+v dismissed=%v", eAfterQuote.Pick, isDismissed)
		}

		// Step 3: Replayed silent pick against the custom-closed card MUST be rejected (409).
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":   cardID,
			"pick": true,
			"text": "Confirm send",
		}); code != http.StatusConflict {
			t.Fatalf("bypass step 3 silent pick: HTTP %d %s, want 409", code, raw)
		}
		sp.mu.Lock()
		trigAfter := len(sp.st.Triggers)
		sp.mu.Unlock()
		if trigAfter != trigBefore {
			t.Fatalf("bypass step 3 dispatched %d extra triggers", trigAfter-trigBefore)
		}
		assertTokenStatus(t, sp, db, cardID, approvalStatusRevoked)

		// Step 4: Consuming the token via strict API AND legacy path MUST fail.
		if code, raw := call(http.MethodPost, "/api/super/approvals/consume", map[string]any{
			"token":          tok,
			"action":         approvalActionFeishuReply,
			"target":         "chat:bypass",
			"payload_sha256": payloadSHA,
		}); code != http.StatusForbidden {
			t.Fatalf("bypass step 4 strict consume: HTTP %d %s, want 403", code, raw)
		}
		if err := sp.consumeApprovalToken(tok, approvalActionFeishuReply, "chat:bypass"); err == nil {
			t.Fatal("bypass step 4 legacy consumeApprovalToken unexpectedly succeeded")
		}

		// Reload from SQLite and verify durability.
		sp.flush()
		reloaded, err := loadState(db, sp.dir)
		if err != nil {
			t.Fatalf("loadState: %v", err)
		}
		if !reloaded.Dismissed[cardID] || slices.Contains(reloaded.PendingIDs, cardID) {
			t.Fatalf("reloaded state mismatch: dismissed=%v pending=%v", reloaded.Dismissed[cardID], reloaded.PendingIDs)
		}
		dbEntry := loadEntryByID(db, cardID)
		if dbEntry == nil || dbEntry.Pick == nil || dbEntry.Pick.State != "custom" {
			t.Fatalf("reloaded entry Pick=%+v, want custom", dbEntry)
		}

		// Also verify quoting a receded approval card (receded -> custom) revokes its pending token.
		recededID := mustPostReply(t, call, map[string]any{
			"text":            "Approve receded draft?",
			"options":         []string{"Confirm receded", "Cancel receded"},
			"approval_action": approvalActionFeishuReply,
			"approval_target": "chat:receded-quote",
		})
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"text": "side remark to recede card",
		}); code != http.StatusOK {
			t.Fatalf("recede card: HTTP %d %s", code, raw)
		}
		assertTokenStatus(t, sp, db, recededID, approvalStatusPending)
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":   recededID,
			"pick": false,
			"text": "Do not send, cancel via text",
		}); code != http.StatusOK {
			t.Fatalf("quote receded card: HTTP %d %s", code, raw)
		}
		assertTokenStatus(t, sp, db, recededID, approvalStatusRevoked)
	})

	t.Run("bug3_reply_chain_ancestor_closure_revokes_approvals_and_persists_pick", func(t *testing.T) {
		t.Parallel()
		sp, db, call := newEnv(t)

		// (a) Single named-topic ancestor approval card closed via descendant FYI quote:
		//   namedApv (topic: release-note) <- namedNote (FYI, re=namedApv) <- human reply
		namedApvID := mustPostReply(t, call, map[string]any{
			"text":            "Approve sending release note?",
			"topic":           "release-note",
			"options":         []string{"Confirm release", "Cancel release"},
			"approval_action": approvalActionFeishuReply,
			"approval_target": "chat:release",
		})
		namedNoteID := mustPostReply(t, call, map[string]any{
			"text":  "Extra context about the release note.",
			"topic": "release-note",
			"re":    namedApvID,
		})
		namedTok := assertTokenStatus(t, sp, db, namedApvID, approvalStatusPending)

		namedReplyText := "Hold release note until tomorrow"
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":   namedNoteID,
			"pick": false,
			"text": namedReplyText,
		}); code != http.StatusOK {
			t.Fatalf("reply quoting namedNoteID: HTTP %d %s", code, raw)
		}
		assertTokenStatus(t, sp, db, namedApvID, approvalStatusRevoked)
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":   namedApvID,
			"pick": true,
			"text": "Confirm release",
		}); code != http.StatusConflict {
			t.Fatalf("silent pick on named chain-closed card: HTTP %d %s, want 409", code, raw)
		}
		if code, raw := call(http.MethodPost, "/api/super/approvals/consume", map[string]any{
			"token":  namedTok,
			"action": approvalActionFeishuReply,
			"target": "chat:release",
		}); code != http.StatusForbidden {
			t.Fatalf("consume named chain-closed token: HTTP %d %s, want 403", code, raw)
		}

		// (b) Multi-ancestor chain (untagged so both stay open until the reply):
		//   grandApv (approval) <- midApv (approval, re=grandApv) <- noteFYI (FYI, re=midApv) <- human reply
		grandID := mustPostReply(t, call, map[string]any{
			"text":            "Step 1: approve sending summary?",
			"options":         []string{"Confirm summary", "Cancel summary"},
			"approval_action": approvalActionFeishuReply,
			"approval_target": "chat:grand",
		})
		midID := mustPostReply(t, call, map[string]any{
			"text":            "Step 2: approve posting comment?",
			"re":              grandID,
			"options":         []string{"Confirm comment", "Cancel comment"},
			"approval_action": approvalActionForgeComment,
			"approval_target": "pr:mid",
		})
		noteID := mustPostReply(t, call, map[string]any{
			"text": "Extra context about both drafts.",
			"re":   midID,
		})
		// (c) Conflicting-topic ancestor card must stay open & pending.
		otherTopicID := mustPostReply(t, call, map[string]any{
			"text":            "Unrelated topic approval?",
			"topic":           "billing",
			"options":         []string{"Approve billing", "Cancel billing"},
			"approval_action": approvalActionForgeComment,
			"approval_target": "pr:billing",
		})
		conflictNoteID := mustPostReply(t, call, map[string]any{
			"text":  "Note on different topic referencing billing",
			"topic": "release-note",
			"re":    otherTopicID,
		})

		grandTok := assertTokenStatus(t, sp, db, grandID, approvalStatusPending)
		midTok := assertTokenStatus(t, sp, db, midID, approvalStatusPending)
		assertTokenStatus(t, sp, db, otherTopicID, approvalStatusPending)

		// Human replies quoting noteID -> closes both ancestor approval cards & revokes both tokens.
		replyText := "Wait until tomorrow, do not send yet"
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":   noteID,
			"pick": false,
			"text": replyText,
		}); code != http.StatusOK {
			t.Fatalf("reply quoting noteID: HTTP %d %s", code, raw)
		}

		for _, tc := range []struct {
			id, tok, action, target string
		}{
			{grandID, grandTok, approvalActionFeishuReply, "chat:grand"},
			{midID, midTok, approvalActionForgeComment, "pr:mid"},
		} {
			assertTokenStatus(t, sp, db, tc.id, approvalStatusRevoked)
			sp.mu.Lock()
			e := cloneEntry(sp.findEntryLocked(tc.id))
			dismissed := sp.st.Dismissed[tc.id]
			inPending := slices.Contains(sp.st.PendingIDs, tc.id)
			sp.mu.Unlock()
			if !dismissed || inPending {
				t.Fatalf("ancestor %s: dismissed=%v inPending=%v, want true/false", tc.id, dismissed, inPending)
			}
			if e.Pick == nil || e.Pick.State != "custom" || e.Pick.Text != replyText {
				t.Fatalf("ancestor %s Pick=%+v, want custom %q", tc.id, e.Pick, replyText)
			}
			// Silent pick against chain-closed ancestor MUST return 409.
			if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
				"re":   tc.id,
				"pick": true,
				"text": e.Options[0],
			}); code != http.StatusConflict {
				t.Fatalf("silent pick on chain-closed %s: HTTP %d %s, want 409", tc.id, code, raw)
			}
			// Token consume MUST fail.
			if code, raw := call(http.MethodPost, "/api/super/approvals/consume", map[string]any{
				"token":  tc.tok,
				"action": tc.action,
				"target": tc.target,
			}); code != http.StatusForbidden {
				t.Fatalf("consume on chain-closed %s: HTTP %d %s, want 403", tc.id, code, raw)
			}
		}

		// SQLite reload confirms Pick, Dismissed, PendingIDs, and revoked tokens persist.
		sp.flush()
		reloaded, err := loadState(db, sp.dir)
		if err != nil {
			t.Fatalf("loadState: %v", err)
		}
		for _, tc := range []struct {
			id, wantText string
		}{
			{namedApvID, namedReplyText},
			{grandID, replyText},
			{midID, replyText},
		} {
			if !reloaded.Dismissed[tc.id] || slices.Contains(reloaded.PendingIDs, tc.id) {
				t.Fatalf("reloaded ancestor %s state invalid: dismissed=%v pending=%v", tc.id, reloaded.Dismissed[tc.id], reloaded.PendingIDs)
			}
			dbE := loadEntryByID(db, tc.id)
			if dbE == nil || dbE.Pick == nil || dbE.Pick.State != "custom" || dbE.Pick.Text != tc.wantText {
				t.Fatalf("reloaded ancestor %s Pick=%+v, want custom %q", tc.id, dbE, tc.wantText)
			}
		}

		// Conflicting-topic reply along conflictNoteID must NOT close otherTopicID or revoke its token.
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":    conflictNoteID,
			"topic": "release-note",
			"text":  "release-note only comment",
		}); code != http.StatusOK {
			t.Fatalf("conflicting-topic reply: HTTP %d %s", code, raw)
		}
		assertTokenStatus(t, sp, db, otherTopicID, approvalStatusPending)
	})

	t.Run("bug4_dismiss_and_dismiss_all_skip_picked_cards_and_preserve_i5", func(t *testing.T) {
		t.Parallel()
		sp, db, call := newEnv(t)

		// Wire fake outbound adapter to assert zero duplicate SyncResolved on picked cards.
		sec, err := openSecretStore(sp.dir)
		if err != nil {
			t.Fatalf("openSecretStore: %v", err)
		}
		mgr := newIntegrationManager(sp, db, sec)
		adapter := &fakeSyncResolvedAdapter{kind: feishuKind, ch: make(chan fakeSyncResolvedCall, 8)}
		mgr.Register(adapter)
		sp.mu.Lock()
		sp.integrations = mgr
		sp.mu.Unlock()

		pickedID := mustPostReply(t, call, map[string]any{
			"text":            "Send external reply A?",
			"options":         []string{"Confirm send A", "Cancel A"},
			"approval_action": approvalActionFeishuReply,
			"approval_target": "chat:picked",
		})
		openID := mustPostReply(t, call, map[string]any{
			"text":            "Send external reply B?",
			"options":         []string{"Confirm send B", "Cancel B"},
			"approval_action": approvalActionFeishuReply,
			"approval_target": "chat:open",
		})
		for i, id := range []string{pickedID, openID} {
			if err := saveIntegrationMessage(db, IntegrationMessage{
				EntryID:    id,
				Kind:       feishuKind,
				ChatID:     "oc_bug4",
				ExternalID: fmt.Sprintf("om_bug4_%d", i),
				CreatedAt:  time.Now().Unix(),
			}); err != nil {
				t.Fatalf("saveIntegrationMessage: %v", err)
			}
		}

		// Human picks Confirm send A on pickedID -> activates token.
		if code, raw := call(http.MethodPost, "/api/super/say", map[string]any{
			"re":   pickedID,
			"pick": true,
			"text": "Confirm send A",
		}); code != http.StatusOK {
			t.Fatalf("pick pickedID: HTTP %d %s", code, raw)
		}
		// Drain the single legitimate SyncResolved from the pick itself.
		select {
		case got := <-adapter.ch:
			if got.receipt.ExternalID != "om_bug4_0" {
				t.Fatalf("unexpected initial SyncResolved receipt: %+v", got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for initial SyncResolved on pick")
		}
		pickedTok := assertTokenStatus(t, sp, db, pickedID, approvalStatusActive)

		// Attach a surfaced dream skill suggestion bound to pickedID (sentinel) to
		// prove Dismiss/DismissAll do NOT invoke resolveDreamSkillsForEntryLocked on
		// already-picked cards.
		sp.mu.Lock()
		store := sp.loadDreamSkillStoreLocked()
		store.Items = append(store.Items, DreamSkillSuggestion{
			Key:           "fix:sentinel-picked",
			Status:        dreamSkillStatusSurfaced,
			SurfacedEntry: pickedID,
		})
		sp.saveDreamSkillStoreLocked(store)
		sp.mu.Unlock()

		// 1) Explicit single Dismiss on already-picked card must be a complete no-op.
		if code, raw := call(http.MethodPost, "/api/super/dismiss", map[string]any{"id": pickedID}); code != http.StatusOK {
			t.Fatalf("dismiss pickedID: HTTP %d %s", code, raw)
		}
		sp.mu.Lock()
		if sp.st.Dismissed[pickedID] {
			sp.mu.Unlock()
			t.Fatal("Dismiss marked already-picked card Dismissed=true")
		}
		if e := sp.findEntryLocked(pickedID); e == nil || e.Pick == nil || e.Pick.State != "picked" {
			sp.mu.Unlock()
			t.Fatalf("Dismiss mutated picked card Pick: %+v", e)
		}
		if it := sp.loadDreamSkillStoreLocked().Items[0]; it.Status != dreamSkillStatusSurfaced {
			sp.mu.Unlock()
			t.Fatalf("Dismiss unexpectedly triggered resolveDreamSkillsForEntryLocked on picked card: %+v", it)
		}
		sp.mu.Unlock()
		assertTokenStatus(t, sp, db, pickedID, approvalStatusActive)

		// 2) Explicit DismissAll hitting [pickedID, openID] must ONLY dismiss openID.
		code, raw := call(http.MethodPost, "/api/super/dismiss-all", map[string]any{
			"thread": mainThread,
			"ids":    []string{pickedID, openID},
		})
		if code != http.StatusOK {
			t.Fatalf("dismiss-all mixed: HTTP %d %s", code, raw)
		}
		var batchResp struct {
			OK        bool     `json:"ok"`
			Dismissed []string `json:"dismissed"`
			Count     int      `json:"count"`
		}
		if err := json.Unmarshal(raw, &batchResp); err != nil {
			t.Fatalf("decode dismiss-all: %v", err)
		}
		if !batchResp.OK || batchResp.Count != 1 || !slices.Equal(batchResp.Dismissed, []string{openID}) {
			t.Fatalf("dismiss-all([picked, open]) = %+v, want count=1 dismissed=[%s]", batchResp, openID)
		}
		// Only openID should receive SyncResolved.
		select {
		case got := <-adapter.ch:
			if got.receipt.ExternalID != "om_bug4_1" {
				t.Fatalf("unexpected SyncResolved external ID=%q, want om_bug4_1", got.receipt.ExternalID)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for SyncResolved on openID")
		}

		// 3) Explicit DismissAll hitting ONLY [pickedID] must return count=0, empty dismissed.
		code2, raw2 := call(http.MethodPost, "/api/super/dismiss-all", map[string]any{
			"thread": mainThread,
			"ids":    []string{pickedID},
		})
		if code2 != http.StatusOK {
			t.Fatalf("dismiss-all picked only: HTTP %d %s", code2, raw2)
		}
		var batchResp2 struct {
			OK        bool     `json:"ok"`
			Dismissed []string `json:"dismissed"`
			Count     int      `json:"count"`
		}
		if err := json.Unmarshal(raw2, &batchResp2); err != nil {
			t.Fatalf("decode dismiss-all 2: %v", err)
		}
		if !batchResp2.OK || batchResp2.Count != 0 || len(batchResp2.Dismissed) != 0 {
			t.Fatalf("dismiss-all([picked]) = %+v, want count=0 dismissed=[]", batchResp2)
		}

		// Confirm zero stray SyncResolved arrived for pickedID and sentinel dream skill untouched.
		select {
		case extra := <-adapter.ch:
			t.Fatalf("unexpected duplicate SyncResolved for picked card: %+v", extra)
		case <-time.After(100 * time.Millisecond):
		}
		sp.mu.Lock()
		if sp.st.Dismissed[pickedID] {
			sp.mu.Unlock()
			t.Fatal("DismissAll marked already-picked card Dismissed=true")
		}
		if it := sp.loadDreamSkillStoreLocked().Items[0]; it.Status != dreamSkillStatusSurfaced {
			sp.mu.Unlock()
			t.Fatalf("DismissAll unexpectedly triggered resolveDreamSkillsForEntryLocked on picked card: %+v", it)
		}
		sp.mu.Unlock()

		// I5: pickedID's active approval token remains consumable once and rejects replay.
		assertTokenStatus(t, sp, db, pickedID, approvalStatusActive)
		assertTokenStatus(t, sp, db, openID, approvalStatusRevoked)
		if code, raw := call(http.MethodPost, "/api/super/approvals/consume", map[string]any{
			"token":  pickedTok,
			"action": approvalActionFeishuReply,
			"target": "chat:picked",
		}); code != http.StatusOK {
			t.Fatalf("I5: consume active token after Dismiss/DismissAll failed: HTTP %d %s", code, raw)
		}
		assertTokenStatus(t, sp, db, pickedID, approvalStatusUsed)
		if code, raw := call(http.MethodPost, "/api/super/approvals/consume", map[string]any{
			"token":  pickedTok,
			"action": approvalActionFeishuReply,
			"target": "chat:picked",
		}); code != http.StatusConflict {
			t.Fatalf("I3: replay used token: HTTP %d %s, want 409", code, raw)
		}

		// Reload from SQLite and verify pickedID is still not Dismissed.
		sp.flush()
		reloaded, err := loadState(db, sp.dir)
		if err != nil {
			t.Fatalf("loadState: %v", err)
		}
		if reloaded.Dismissed[pickedID] {
			t.Fatal("SQLite reload has pickedID marked Dismissed=true")
		}
		if !reloaded.Dismissed[openID] {
			t.Fatal("SQLite reload missing openID Dismissed=true")
		}
	})
}

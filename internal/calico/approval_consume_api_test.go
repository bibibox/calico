package calico

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testSHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func postApprovalConsumeRaw(t *testing.T, url, bearer string, body any) (*http.Response, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal consume body: %v", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(http.MethodPost, url+"/api/super/approvals/consume", rd)
	if err != nil {
		t.Fatalf("new consume request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do consume request: %v", err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read consume response: %v", err)
	}
	return resp, out
}

func createReplyApprovalCard(t *testing.T, hub *testAPIHub, payload map[string]any) (string, approvalToken) {
	t.Helper()
	r, raw := hub.doOwner("POST", "/api/super/reply", payload)
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/super/reply status=%d body=%s", r.StatusCode, raw)
	}
	var out struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Entry == "" {
		t.Fatalf("decode reply entry: err=%v raw=%s", err, raw)
	}
	rec, ok := hub.sup.approvalStatusForEntry(out.Entry)
	if !ok || rec.Token == "" {
		t.Fatalf("expected issued approval token for entry %s", out.Entry)
	}
	return out.Entry, rec
}

func activateReplyApprovalCard(t *testing.T, hub *testAPIHub, entryID, optionLabel string) approvalToken {
	t.Helper()
	r, raw := hub.doOwner("POST", "/api/super/say", map[string]any{
		"text": optionLabel,
		"re":   entryID,
		"pick": true,
	})
	if r.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/super/say pick status=%d body=%s", r.StatusCode, raw)
	}
	rec, ok := hub.sup.approvalStatusForEntry(entryID)
	if !ok {
		t.Fatalf("approval record missing for entry %s", entryID)
	}
	return rec
}

func TestApprovalActionAndPayloadValidation(t *testing.T) {
	t.Parallel()

	actionCases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"", "", true},
		{"any", "", false},
		{"external", "", false},
		{"feishu_reply", "feishu_reply", true},
		{"feishu-reply", "feishu_reply", true},
		{"feishu", "feishu_reply", true},
		{"forge_comment", "forge_comment", true},
		{"forge-comment", "forge_comment", true},
		{"peer_send", "", false},
		{"peer-send", "", false},
		{"plugin:notifier:send", "plugin:notifier:send", true},
		{"plugin:chat_bot-1:reply_thread", "plugin:chat_bot-1:reply_thread", true},
		{"PLUGIN:Messenger:Post", "plugin:messenger:post", true},
		{"plugin:", "", false},
		{"plugin:onlyid", "", false},
		{"plugin:onlyid:", "", false},
		{"plugin::verb", "", false},
		{"plugin:a:b:c", "", false},
		{"plugin:-bad:send", "", false},
		{"plugin:bad:-send", "", false},
		{"plugin:bad:send!", "", false},
		{"plugin:has space:send", "", false},
		{"arbitrary_unknown", "", false},
	}
	for _, tc := range actionCases {
		got, ok := normalizeApprovalAction(tc.in)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("normalizeApprovalAction(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}

	goodSHA := testSHA256Hex("approved message body")
	shaCases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"", "", true},
		{"   ", "", true},
		{goodSHA, goodSHA, true},
		{"  " + goodSHA + "  ", goodSHA, true},
		{strings.ToUpper(goodSHA), "", false},
		{goodSHA[:63], "", false},
		{goodSHA + "0", "", false},
		{strings.Repeat("g", 64), "", false},
		{"not-a-sha256", "", false},
	}
	for _, tc := range shaCases {
		got, ok := normalizeApprovalPayloadSHA256(tc.in)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("normalizeApprovalPayloadSHA256(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}

	hub := newTestAPIHub(t, "approval-val")
	if r, b := hub.doOwner("POST", "/api/super/reply", map[string]any{
		"text":            "Draft",
		"options":         []string{"Send", "Cancel"},
		"approval_action": "plugin:bad:extra:part",
	}); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid approval_action expected 400, got %d %s", r.StatusCode, b)
	}
	if r, b := hub.doOwner("POST", "/api/super/reply", map[string]any{
		"text":                    "Draft",
		"options":                 []string{"Send", "Cancel"},
		"approval_action":         "plugin:notifier:send",
		"approval_payload_sha256": strings.ToUpper(goodSHA),
	}); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("uppercase approval_payload_sha256 expected 400, got %d %s", r.StatusCode, b)
	}
	if r, b := hub.doOwner("POST", "/api/super/reply", map[string]any{
		"text":                    "Draft",
		"options":                 []string{"Send", "Cancel"},
		"approval_action":         "plugin:notifier:send",
		"approval_payload_sha256": "short",
	}); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("short approval_payload_sha256 expected 400, got %d %s", r.StatusCode, b)
	}
}

func TestApprovalsConsumeAuthAndErrorStates(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "approval-auth")

	// 1) Missing or wrong Hub Bearer token must return 401.
	if r, b := postApprovalConsumeRaw(t, hub.http.URL, "", map[string]any{
		"token":  "apv_missing_auth",
		"action": "feishu_reply",
	}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated consume expected 401, got %d %s", r.StatusCode, b)
	}
	if r, b := postApprovalConsumeRaw(t, hub.http.URL, "wrong-bearer-token", map[string]any{
		"token":  "apv_wrong_auth",
		"action": "feishu_reply",
	}); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong-token consume expected 401, got %d %s", r.StatusCode, b)
	}

	// 2) Missing required fields -> 400 invalid_request.
	if r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"action": "feishu_reply",
	}); r.StatusCode != http.StatusBadRequest || !strings.Contains(string(b), `"code":"invalid_request"`) {
		t.Fatalf("missing token expected 400 invalid_request, got %d %s", r.StatusCode, b)
	}
	if r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token": "apv_no_action",
	}); r.StatusCode != http.StatusBadRequest || !strings.Contains(string(b), `"code":"invalid_request"`) {
		t.Fatalf("missing action expected 400 invalid_request, got %d %s", r.StatusCode, b)
	}

	// 3) Unknown token -> 403 not_found.
	if r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":  "apv_does_not_exist",
		"action": "plugin:notifier:send",
	}); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), `"code":"not_found"`) {
		t.Fatalf("unknown token expected 403 not_found, got %d %s", r.StatusCode, b)
	}

	// 4) Pending token (human has not clicked yet) -> 403 pending.
	entryPending, pendRec := createReplyApprovalCard(t, hub, map[string]any{
		"text":            "Approve plugin message?",
		"options":         []string{"Send now", "Cancel"},
		"approval_action": "plugin:notifier:send",
		"approval_target": "room:general",
	})
	if r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":  pendRec.Token,
		"action": "plugin:notifier:send",
		"target": "room:general",
	}); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), `"code":"pending"`) {
		t.Fatalf("pending token expected 403 pending, got %d %s", r.StatusCode, b)
	}

	// 5) Declined option revokes the pending token -> 403 revoked.
	revRec := activateReplyApprovalCard(t, hub, entryPending, "Cancel")
	if revRec.Status != approvalStatusRevoked {
		t.Fatalf("declined option status = %q, want revoked", revRec.Status)
	}
	if r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":  revRec.Token,
		"action": "plugin:notifier:send",
		"target": "room:general",
	}); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), `"code":"revoked"`) {
		t.Fatalf("revoked token expected 403 revoked, got %d %s", r.StatusCode, b)
	}

	// 6) Expired active token -> 403 expired.
	entryExp, _ := createReplyApprovalCard(t, hub, map[string]any{
		"text":            "Approve expiring plugin message?",
		"options":         []string{"Approve", "Cancel"},
		"approval_action": "plugin:notifier:send",
	})
	expRec := activateReplyApprovalCard(t, hub, entryExp, "Approve")
	if expRec.Status != approvalStatusActive {
		t.Fatalf("expected active token, got %+v", expRec)
	}
	hub.sup.mu.Lock()
	hub.sup.nowFn = func() time.Time { return time.Now().Add(3 * time.Hour) }
	hub.sup.mu.Unlock()
	defer func() {
		hub.sup.mu.Lock()
		hub.sup.nowFn = nil
		hub.sup.mu.Unlock()
	}()
	if r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":  expRec.Token,
		"action": "plugin:notifier:send",
	}); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), `"code":"expired"`) {
		t.Fatalf("expired token expected 403 expired, got %d %s", r.StatusCode, b)
	}
}

func TestApprovalsConsumeLifecycleBindingsAndReplay(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "approval-life")

	digest := testSHA256Hex("hello channel:42")
	wrongDigest := testSHA256Hex("tampered payload")

	entryID, pendRec := createReplyApprovalCard(t, hub, map[string]any{
		"text":                    "Draft message for channel:42",
		"options":                 []string{"Send", "Cancel"},
		"approval_action":         "plugin:messenger:send",
		"approval_target":         "channel:42",
		"approval_payload_sha256": digest,
		"approval_options":        []string{"1"},
	})
	if pendRec.PayloadSHA256 != digest || pendRec.Action != "plugin:messenger:send" || pendRec.Target != "channel:42" {
		t.Fatalf("unexpected pending record binding: %+v", pendRec)
	}

	// Activate via human pick.
	actRec := activateReplyApprovalCard(t, hub, entryID, "Send")
	if actRec.Status != approvalStatusActive || actRec.PayloadSHA256 != digest {
		t.Fatalf("expected active token preserving payload_sha256, got %+v", actRec)
	}

	// Drop in-memory cache so consumption proves SQLite persistence of payload_sha256.
	hub.sup.mu.Lock()
	hub.sup.approvalTokens = nil
	hub.sup.approvalLoaded = false
	hub.sup.mu.Unlock()

	// Mismatched action -> 403 action_mismatch (must not consume token).
	if r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":          actRec.Token,
		"action":         "feishu_reply",
		"target":         "channel:42",
		"payload_sha256": digest,
	}); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), `"code":"action_mismatch"`) {
		t.Fatalf("mismatched action expected 403 action_mismatch, got %d %s", r.StatusCode, b)
	}

	// Missing or mismatched target -> 403 target_mismatch (must not consume token).
	if r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":          actRec.Token,
		"action":         "plugin:messenger:send",
		"payload_sha256": digest,
	}); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), `"code":"target_mismatch"`) {
		t.Fatalf("missing bound target expected 403 target_mismatch, got %d %s", r.StatusCode, b)
	}
	if r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":          actRec.Token,
		"action":         "plugin:messenger:send",
		"target":         "Channel:42",
		"payload_sha256": digest,
	}); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), `"code":"target_mismatch"`) {
		t.Fatalf("case-mismatched target expected 403 target_mismatch, got %d %s", r.StatusCode, b)
	}

	// Missing, wrong, or uppercase payload_sha256 -> 403 payload_mismatch (must not consume token).
	if r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":  actRec.Token,
		"action": "plugin:messenger:send",
		"target": "channel:42",
	}); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), `"code":"payload_mismatch"`) {
		t.Fatalf("missing bound payload_sha256 expected 403 payload_mismatch, got %d %s", r.StatusCode, b)
	}
	if r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":          actRec.Token,
		"action":         "plugin:messenger:send",
		"target":         "channel:42",
		"payload_sha256": wrongDigest,
	}); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), `"code":"payload_mismatch"`) {
		t.Fatalf("wrong payload_sha256 expected 403 payload_mismatch, got %d %s", r.StatusCode, b)
	}
	if r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":          actRec.Token,
		"action":         "plugin:messenger:send",
		"target":         "channel:42",
		"payload_sha256": strings.ToUpper(digest),
	}); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), `"code":"payload_mismatch"`) {
		t.Fatalf("uppercase payload_sha256 expected 403 payload_mismatch, got %d %s", r.StatusCode, b)
	}

	// Payload-bound token must also be rejected by legacy non-payload validation path.
	if err := hub.sup.validateApprovalToken(actRec.Token, "plugin:messenger:send", "channel:42"); approvalErrCode(err) != "approval_payload_mismatch" {
		t.Fatalf("legacy validateApprovalToken must reject payload-bound token, got err=%v", err)
	}

	// Exact match succeeds with 200 and full structured receipt.
	rOK, bOK := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":          actRec.Token,
		"action":         "plugin:messenger:send",
		"target":         "channel:42",
		"payload_sha256": digest,
	})
	if rOK.StatusCode != http.StatusOK {
		t.Fatalf("valid consume expected 200, got %d %s", rOK.StatusCode, bOK)
	}
	var receipt struct {
		OK            bool   `json:"ok"`
		Token         string `json:"token"`
		Action        string `json:"action"`
		Target        string `json:"target"`
		PayloadSHA256 string `json:"payload_sha256"`
		ConsumedAt    string `json:"consumed_at"`
	}
	if err := json.Unmarshal(bOK, &receipt); err != nil {
		t.Fatalf("decode consume receipt: %v raw=%s", err, bOK)
	}
	if !receipt.OK || receipt.Token != actRec.Token || receipt.Action != "plugin:messenger:send" ||
		receipt.Target != "channel:42" || receipt.PayloadSHA256 != digest {
		t.Fatalf("unexpected consume receipt: %+v", receipt)
	}
	if _, err := time.Parse(time.RFC3339, receipt.ConsumedAt); err != nil {
		t.Fatalf("consumed_at not valid RFC3339: %q err=%v", receipt.ConsumedAt, err)
	}

	// Replay attempt must fail with 409 already_used.
	if rReplay, bReplay := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":          actRec.Token,
		"action":         "plugin:messenger:send",
		"target":         "channel:42",
		"payload_sha256": digest,
	}); rReplay.StatusCode != http.StatusConflict || !strings.Contains(string(bReplay), `"code":"already_used"`) {
		t.Fatalf("replay consume expected 409 already_used, got %d %s", rReplay.StatusCode, bReplay)
	}

	// Verify DB row directly.
	var dbStatus, dbUsedAction, dbUsedTarget, dbPayloadSHA string
	var dbUsedAt int64
	if err := hub.sup.db.QueryRow(
		`SELECT status, used_at, used_action, used_target, payload_sha256 FROM approval_tokens WHERE token = ?`,
		actRec.Token,
	).Scan(&dbStatus, &dbUsedAt, &dbUsedAction, &dbUsedTarget, &dbPayloadSHA); err != nil {
		t.Fatalf("query consumed token from sqlite: %v", err)
	}
	if dbStatus != approvalStatusUsed || dbUsedAt <= 0 || dbUsedAction != "plugin:messenger:send" ||
		dbUsedTarget != "channel:42" || dbPayloadSHA != digest {
		t.Fatalf("unexpected DB state: status=%q used_at=%d action=%q target=%q sha=%q",
			dbStatus, dbUsedAt, dbUsedAction, dbUsedTarget, dbPayloadSHA)
	}

	// Ordinary --opt local decision card (no approval_action) must NOT mint any approval token.
	rPlain, bPlain := hub.doOwner("POST", "/api/super/reply", map[string]any{
		"text":    "Continue refactoring?",
		"options": []string{"Continue", "Stop"},
	})
	if rPlain.StatusCode != http.StatusOK {
		t.Fatalf("ordinary --opt reply: %d %s", rPlain.StatusCode, bPlain)
	}
	var plainOut struct {
		Entry           string `json:"entry"`
		ApprovalPending bool   `json:"approval_pending"`
	}
	if err := json.Unmarshal(bPlain, &plainOut); err != nil || plainOut.Entry == "" || plainOut.ApprovalPending {
		t.Fatalf("ordinary --opt card must not set approval_pending: %s", bPlain)
	}
	if rec, ok := hub.sup.approvalStatusForEntry(plainOut.Entry); ok {
		t.Fatalf("ordinary --opt card must not mint an approval token, got %+v", rec)
	}
	// Pre-upgrade active empty-action token still rejects strict plugin consume with action_mismatch.
	legacyEmptyTok := newApprovalTokenString()
	now := hub.sup.now()
	hub.sup.mu.Lock()
	legacyRec := &approvalToken{
		Token:       legacyEmptyTok,
		EntryID:     plainOut.Entry,
		Thread:      mainThread,
		Action:      "",
		Status:      approvalStatusActive,
		CreatedAt:   now.Add(-10 * time.Minute),
		ActivatedAt: now.Add(-5 * time.Minute),
		ExpiresAt:   now.Add(time.Hour),
	}
	if err := hub.sup.persistApprovalTokenLocked(legacyRec); err != nil {
		hub.sup.mu.Unlock()
		t.Fatalf("persist legacy empty token: %v", err)
	}
	hub.sup.approvalTokens[legacyEmptyTok] = legacyRec
	hub.sup.mu.Unlock()
	if r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":  legacyEmptyTok,
		"action": "feishu_reply",
	}); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), `"code":"action_mismatch"`) {
		t.Fatalf("empty-action token must reject strict consume with action_mismatch, got %d %s", r.StatusCode, b)
	}

	// Action-only scoped token (no target/payload bound) succeeds with empty target & payload_sha256.
	actionOnlyEntry, _ := createReplyApprovalCard(t, hub, map[string]any{
		"text":            "Approve feishu reply draft?",
		"options":         []string{"Confirm", "Cancel"},
		"approval_action": "feishu_reply",
	})
	actionOnlyAct := activateReplyApprovalCard(t, hub, actionOnlyEntry, "Confirm")
	for _, tc := range []struct{ field, value, code string }{
		{"target", "channel:42", "target_mismatch"},
		{"payload_sha256", digest, "payload_mismatch"},
		{"payload_sha256", "invalid-hex", "payload_mismatch"},
	} {
		r, body := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
			"token": actionOnlyAct.Token, "action": actionOnlyAct.Action, tc.field: tc.value,
		})
		if r.StatusCode != http.StatusForbidden || !strings.Contains(string(body), `"code":"`+tc.code+`"`) {
			t.Fatalf("unbound token with %s expected 403 %s, got %d %s", tc.field, tc.code, r.StatusCode, body)
		}
	}
	rAO, bAO := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
		"token":  actionOnlyAct.Token,
		"action": "feishu_reply",
	})
	if rAO.StatusCode != http.StatusOK {
		t.Fatalf("action-only consume expected 200, got %d %s", rAO.StatusCode, bAO)
	}
	var aoRaw map[string]any
	if err := json.Unmarshal(bAO, &aoRaw); err != nil {
		t.Fatalf("decode action-only receipt: %v", err)
	}
	if aoRaw["ok"] != true || aoRaw["action"] != "feishu_reply" || aoRaw["target"] != "" || aoRaw["payload_sha256"] != "" {
		t.Fatalf("unexpected action-only receipt: %+v", aoRaw)
	}
}

func TestApprovalsConsumeConcurrency(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "approval-race")

	digest := testSHA256Hex("concurrent outbound payload")
	entryID, _ := createReplyApprovalCard(t, hub, map[string]any{
		"text":                    "Approve concurrent test send?",
		"options":                 []string{"Approve", "Cancel"},
		"approval_action":         "plugin:notifier:dispatch",
		"approval_target":         "topic:alerts",
		"approval_payload_sha256": digest,
	})
	actRec := activateReplyApprovalCard(t, hub, entryID, "Approve")

	const workers = 10
	start := make(chan struct{})
	var wg sync.WaitGroup
	var okCount, usedCount atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r, b := hub.doOwner("POST", "/api/super/approvals/consume", map[string]any{
				"token":          actRec.Token,
				"action":         "plugin:notifier:dispatch",
				"target":         "topic:alerts",
				"payload_sha256": digest,
			})
			switch {
			case r.StatusCode == http.StatusOK && strings.Contains(string(b), `"ok":true`):
				okCount.Add(1)
			case r.StatusCode == http.StatusConflict && strings.Contains(string(b), `"code":"already_used"`):
				usedCount.Add(1)
			default:
				t.Errorf("unexpected concurrent response status=%d body=%s", r.StatusCode, b)
			}
		}()
	}
	close(start)
	wg.Wait()

	if okCount.Load() != 1 || usedCount.Load() != workers-1 {
		t.Fatalf("concurrent consume counts: ok=%d already_used=%d, want 1/%d", okCount.Load(), usedCount.Load(), workers-1)
	}
}

func TestApprovalTokensLegacyMigrationPayloadSHA256(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy.db")

	// Seed a legacy SQLite DB whose approval_tokens table predates payload_sha256.
	rawDB, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	legacyDDL := `
	CREATE TABLE approval_tokens (
		token           TEXT PRIMARY KEY,
		entry_id        TEXT NOT NULL,
		thread          TEXT NOT NULL DEFAULT '',
		action          TEXT NOT NULL DEFAULT '',
		target          TEXT NOT NULL DEFAULT '',
		options_json    TEXT NOT NULL DEFAULT '[]',
		approve_opts    TEXT NOT NULL DEFAULT '[]',
		status          TEXT NOT NULL,
		picked_option   TEXT NOT NULL DEFAULT '',
		trigger_id      TEXT NOT NULL DEFAULT '',
		created_at      INTEGER NOT NULL,
		activated_at    INTEGER NOT NULL DEFAULT 0,
		expires_at      INTEGER NOT NULL,
		used_at         INTEGER NOT NULL DEFAULT 0,
		used_action     TEXT NOT NULL DEFAULT '',
		used_target     TEXT NOT NULL DEFAULT ''
	);`
	if _, err := rawDB.Exec(legacyDDL); err != nil {
		rawDB.Close()
		t.Fatalf("create legacy approval_tokens: %v", err)
	}
	now := time.Now().Unix()
	if _, err := rawDB.Exec(`
		INSERT INTO approval_tokens(
			token, entry_id, thread, action, target, options_json, approve_opts,
			status, picked_option, trigger_id, created_at, activated_at, expires_at
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, "apv_legacy_active", "e_leg_1", mainThread, "feishu_reply", "chat_1:msg_1",
		`["Send","Cancel"]`, `["Send"]`, approvalStatusActive, "Send", "t_leg_1",
		now-60, now-30, now+3600); err != nil {
		rawDB.Close()
		t.Fatalf("seed legacy token: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close legacy sqlite: %v", err)
	}

	// Open through openDB -> migrateDB must add payload_sha256 losslessly.
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB on legacy db: %v", err)
	}
	defer db.Close()

	hasCol, err := tableHasColumn(db, "approval_tokens", "payload_sha256")
	if err != nil || !hasCol {
		t.Fatalf("expected payload_sha256 column after migration: has=%v err=%v", hasCol, err)
	}
	// Re-running migrateDB must be completely idempotent.
	if err := migrateDB(db); err != nil {
		t.Fatalf("second migrateDB must be idempotent, got: %v", err)
	}

	sp := &Super{db: db}
	rec := sp.lookupApprovalTokenLocked("apv_legacy_active")
	if rec == nil || rec.PayloadSHA256 != "" || rec.Action != "feishu_reply" || rec.Target != "chat_1:msg_1" {
		t.Fatalf("migrated legacy record mismatch: %+v", rec)
	}

	// Legacy token (empty payload_sha256) can be consumed atomically without payload_sha256.
	res, err := sp.consumeApprovalTokenStrict("apv_legacy_active", "feishu_reply", "chat_1:msg_1", "")
	if err != nil {
		t.Fatalf("consume migrated legacy token: %v", err)
	}
	if res.Token != "apv_legacy_active" || res.PayloadSHA256 != "" {
		t.Fatalf("unexpected migrated consume result: %+v", res)
	}

	// New token with payload_sha256 persists cleanly in the migrated DB.
	newSHA := testSHA256Hex("post-migration body")
	newRec := &approvalToken{
		Token:         "apv_post_mig",
		EntryID:       "e_new_1",
		Thread:        mainThread,
		Action:        "plugin:bridge:send",
		Target:        "room:99",
		PayloadSHA256: newSHA,
		Status:        approvalStatusActive,
		CreatedAt:     time.Unix(now, 0),
		ActivatedAt:   time.Unix(now, 0),
		ExpiresAt:     time.Unix(now+3600, 0),
	}
	sp.mu.Lock()
	sp.persistApprovalTokenLocked(newRec)
	sp.approvalTokens = nil
	sp.approvalLoaded = false
	sp.mu.Unlock()

	resNew, err := sp.consumeApprovalTokenStrict("apv_post_mig", "plugin:bridge:send", "room:99", newSHA)
	if err != nil || resNew.PayloadSHA256 != newSHA {
		t.Fatalf("consume post-migration payload-bound token: res=%+v err=%v", resNew, err)
	}
}

func TestApprovalCLIAndReplyPayloadFlags(t *testing.T) {
	t.Parallel()

	if cliCommands["approval"] == nil {
		t.Fatalf("expected 'approval' command registered in cliCommands")
	}
	if !strings.Contains(serveUsageHeader, "calico approval consume ") || !strings.Contains(serveUsageHeader, "|approval") {
		t.Fatalf("serveUsageHeader missing approval command:\n%s", serveUsageHeader)
	}

	// Reply CLI flags: --approval-action plugin:<id>:<verb> + --approval-payload-sha256.
	goodSHA := testSHA256Hex("cli reply payload")
	rBody, err := parseReply([]string{
		"Approve this message?",
		"--opt", "Send",
		"--opt", "Cancel",
		"--approval-action", "plugin:notifier:send",
		"--approval-target", "room:7",
		"--approval-payload-sha256", goodSHA,
		"--approve-opt", "1",
	}, nil, true)
	if err != nil {
		t.Fatalf("parseReply valid plugin approval flags: %v", err)
	}
	if rBody["approval_action"] != "plugin:notifier:send" ||
		rBody["approval_target"] != "room:7" ||
		rBody["approval_payload_sha256"] != goodSHA {
		t.Fatalf("unexpected parseReply body: %+v", rBody)
	}

	if _, err := parseReply([]string{
		"Approve?", "--opt", "Send",
		"--approval-payload-sha256", "not-64-hex",
	}, nil, true); err == nil {
		t.Fatalf("parseReply must reject invalid --approval-payload-sha256")
	}
	if _, err := parseReply([]string{
		"Approve?", "--opt", "Send",
		"--approval-action", "invalid_scope",
	}, nil, true); err == nil {
		t.Fatalf("parseReply must reject invalid --approval-action")
	}

	// Help output for calico approval and calico approval consume must not call Hub.
	called := false
	var helpBuf bytes.Buffer
	if err := runApprovalCLI([]string{"--help"}, func(method, path string, body any) ([]byte, error) {
		called = true
		return nil, nil
	}, &helpBuf); err != nil {
		t.Fatalf("runApprovalCLI(--help) err = %v", err)
	}
	if called || !strings.Contains(helpBuf.String(), "calico approval <command>") || !strings.Contains(helpBuf.String(), "consume --token") {
		t.Fatalf("unexpected approval help output (called=%v):\n%s", called, helpBuf.String())
	}

	helpBuf.Reset()
	if err := runApprovalCLI([]string{"consume", "--help"}, func(method, path string, body any) ([]byte, error) {
		called = true
		return nil, nil
	}, &helpBuf); err != nil {
		t.Fatalf("runApprovalCLI(consume --help) err = %v", err)
	}
	if called || !strings.Contains(helpBuf.String(), "/api/super/approvals/consume") || !strings.Contains(helpBuf.String(), "-payload-sha256") {
		t.Fatalf("unexpected approval consume help output (called=%v):\n%s", called, helpBuf.String())
	}

	if _, err := parseApprovalConsume([]string{"--help"}, io.Discard); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseApprovalConsume(--help) err = %v, want flag.ErrHelp", err)
	}
	if _, err := parseApprovalConsume([]string{"--action", "plugin:a:b"}, io.Discard); err == nil {
		t.Fatalf("parseApprovalConsume missing --token must fail")
	}
	if _, err := parseApprovalConsume([]string{"--token", "apv_1"}, io.Discard); err == nil {
		t.Fatalf("parseApprovalConsume missing --action must fail")
	}
	if _, err := parseApprovalConsume([]string{"--token", "apv_1", "--action", "plugin:a:b", "--payload-sha256", strings.ToUpper(goodSHA)}, io.Discard); err == nil {
		t.Fatalf("parseApprovalConsume uppercase --payload-sha256 must fail")
	}
	if _, err := parseApprovalConsume([]string{"--token", "apv_1", "--action", "plugin:a:b", "extra"}, io.Discard); err == nil {
		t.Fatalf("parseApprovalConsume unexpected positional arg must fail")
	}

	// End-to-end CLI consume against real test Hub.
	hub := newTestAPIHub(t, "approval-cli")
	entryID, _ := createReplyApprovalCard(t, hub, map[string]any{
		"text":                    "Approve CLI consume test?",
		"options":                 []string{"Yes", "No"},
		"approval_action":         "plugin:cli_tester:send",
		"approval_target":         "dest:1",
		"approval_payload_sha256": goodSHA,
	})
	actRec := activateReplyApprovalCard(t, hub, entryID, "Yes")

	hubCall := func(method, path string, body any) ([]byte, error) {
		r, raw := hub.doOwner(method, path, body)
		if r.StatusCode >= 300 {
			var e struct {
				Code  string `json:"code"`
				Error string `json:"error"`
			}
			if json.Unmarshal(raw, &e) == nil && e.Code != "" {
				return nil, errors.New(e.Code + ": " + e.Error)
			}
			return nil, errors.New(strings.TrimSpace(string(raw)))
		}
		return raw, nil
	}

	var out bytes.Buffer
	err = runApprovalCLI([]string{
		"consume",
		"--token", actRec.Token,
		"--action", "plugin:cli_tester:send",
		"--target", "dest:1",
		"--payload-sha256", goodSHA,
	}, hubCall, &out)
	if err != nil {
		t.Fatalf("runApprovalCLI consume failed: %v", err)
	}
	if !strings.Contains(out.String(), `"ok":true`) || !strings.Contains(out.String(), actRec.Token) {
		t.Fatalf("unexpected CLI consume stdout: %s", out.String())
	}

	// Second CLI consume must surface already_used error.
	err = runApprovalCLI([]string{
		"consume",
		"--token", actRec.Token,
		"--action", "plugin:cli_tester:send",
		"--target", "dest:1",
		"--payload-sha256", goodSHA,
	}, hubCall, &out)
	if err == nil || !strings.Contains(err.Error(), "already_used") {
		t.Fatalf("second CLI consume expected already_used error, got: %v", err)
	}
}

func TestApprovalCLIEndToEndWithHubConfig(t *testing.T) {
	hub := newTestAPIHub(t, "approval-cli-e2e")
	t.Setenv("CALICO_HOME", hub.dir)
	if err := os.WriteFile(filepath.Join(hub.dir, "addr"), []byte(hub.http.URL+"\n"), 0o600); err != nil {
		t.Fatalf("write addr: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hub.dir, "token"), []byte(hub.token+"\n"), 0o600); err != nil {
		t.Fatalf("write token: %v", err)
	}

	digest := testSHA256Hex("e2e cli payload")
	entryID, _ := createReplyApprovalCard(t, hub, map[string]any{
		"text":                    "Approve E2E CLI send?",
		"options":                 []string{"Approve", "Cancel"},
		"approval_action":         "plugin:webhook:post",
		"approval_target":         "hook:primary",
		"approval_payload_sha256": digest,
	})
	actRec := activateReplyApprovalCard(t, hub, entryID, "Approve")

	var out bytes.Buffer
	err := runApprovalCLI([]string{
		"consume",
		"--token", actRec.Token,
		"--action", "plugin:webhook:post",
		"--target", "hook:primary",
		"--payload-sha256", digest,
	}, cliCallWithErrorCode, &out)
	if err != nil {
		t.Fatalf("E2E cliCallWithErrorCode consume failed: %v", err)
	}
	if !strings.Contains(out.String(), `"ok":true`) || !strings.Contains(out.String(), `"payload_sha256":"`+digest+`"`) {
		t.Fatalf("unexpected E2E CLI output: %s", out.String())
	}

	// Second call over real HTTP client must surface structured already_used error.
	err = runApprovalCLI([]string{
		"consume",
		"--token", actRec.Token,
		"--action", "plugin:webhook:post",
		"--target", "hook:primary",
		"--payload-sha256", digest,
	}, cliCallWithErrorCode, &out)
	if err == nil || !strings.Contains(err.Error(), "already_used:") {
		t.Fatalf("second E2E CLI consume expected already_used error, got: %v", err)
	}
}

func TestApprovalCLIRejectsInvalidReceipts(t *testing.T) {
	const childEnv = "CALICO_TEST_APPROVAL_CLI"
	if os.Getenv(childEnv) == "1" {
		runCLI("approval", flag.Args())
		return
	}
	t.Parallel()
	const token = "apv_receipt"
	const action = "plugin:mail:send"
	const target = "inbox"
	digest := testSHA256Hex("draft")
	valid := `{"ok":true,"token":"` + token + `","action":"` + action + `","target":"` + target + `","payload_sha256":"` + digest + `"}`
	for _, tc := range []struct {
		name       string
		status     int
		body, want string
	}{
		{"html", http.StatusOK, "<html>Sign in</html>", "invalid JSON"},
		{"empty", http.StatusNoContent, "", "HTTP status 204"},
		{"created", http.StatusCreated, valid, "HTTP status 201"},
		{"redirect", http.StatusTemporaryRedirect, "", "HTTP status 307"},
		{"false", http.StatusOK, strings.Replace(valid, `"ok":true`, `"ok":false`, 1), "did not confirm success"},
		{"false_with_code", http.StatusOK, `{"ok":false,"code":"pending","error":"approval is pending"}`, "pending: approval is pending"},
		{"token", http.StatusOK, strings.Replace(valid, token, "apv_other", 1), "does not match the request"},
		{"action", http.StatusOK, strings.Replace(valid, action, "plugin:mail:delete", 1), "does not match the request"},
		{"target", http.StatusOK, strings.Replace(valid, target, "archive", 1), "does not match the request"},
		{"digest", http.StatusOK, strings.Replace(valid, digest, "", 1), "does not match the request"},
		{"hub_error", http.StatusForbidden, `{"code":"payload_mismatch","error":"digest differs"}`, "payload_mismatch: digest differs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/receipt" {
					io.WriteString(w, valid)
					return
				}
				if tc.status == http.StatusTemporaryRedirect {
					w.Header().Set("Location", "/receipt")
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer hub.Close()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "addr"), []byte(hub.URL), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "token"), []byte("owner-token"), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestApprovalCLIRejectsInvalidReceipts$", "--",
				"consume", "--token", token, "--action", action, "--target", target, "--payload-sha256", digest)
			cmd.Env = append(os.Environ(), childEnv+"=1", "CALICO_HOME="+dir)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(out), tc.want) {
				t.Fatalf("consume exit: %v, output %q, want exit 1 and %q", err, out, tc.want)
			}
		})
	}
}

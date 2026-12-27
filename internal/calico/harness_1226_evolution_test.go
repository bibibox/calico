package calico

import (
	"bytes"
	"context"
	"encoding/json"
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

func TestTestMainIsolatesHostCalicoEnv(t *testing.T) {
	const verifyChildEnv = "GO_TEST_VERIFY_HOST_ENV_SCRUB"
	if os.Getenv(verifyChildEnv) == "1" {
		for _, k := range []string{
			"CALICO_SOCKET",
			"CALICO_URL",
			"CALICO_TOKEN",
			"CALICO_AUTH_TOKEN",
			"CALICO_WORKER",
			"CALICO_ADDR",
			"CALICO_UI",
			"CALICO_NAME",
			"CALICO_CUSTOM_HOST_FLAG",
			"HERDR_PANE_ID",
			"HERDR_ENV",
			"HERDR_TAB_ID",
			"HERDR_WORKSPACE_ID",
			"HERDR_CONFIG_PATH",
		} {
			if v, ok := os.LookupEnv(k); ok {
				t.Fatalf("TestMain failed to scrub host env %s=%q", k, v)
			}
		}
		// Top-level opt-in switch must survive without bypassing host env isolation.
		if got := os.Getenv("CALICO_TEST_WINDOWS_CODEX"); got != "1" {
			t.Fatalf("CALICO_TEST_WINDOWS_CODEX = %q, want 1 preserved", got)
		}
		dirtyHome := os.Getenv("GO_TEST_DIRTY_CALICO_HOME")
		gotHome := os.Getenv("CALICO_HOME")
		if gotHome == "" || gotHome == dirtyHome {
			t.Fatalf("CALICO_HOME = %q, want fresh isolated temp dir distinct from %q", gotHome, dirtyHome)
		}
		wantSock := filepath.Join(gotHome, "herdr.sock")
		if gotSock := os.Getenv("HERDR_SOCKET_PATH"); gotSock != wantSock {
			t.Fatalf("HERDR_SOCKET_PATH = %q, want isolated %q", gotSock, wantSock)
		}
		if gotClientSock := os.Getenv("HERDR_CLIENT_SOCKET_PATH"); gotClientSock != wantSock {
			t.Fatalf("HERDR_CLIENT_SOCKET_PATH = %q, want isolated %q", gotClientSock, wantSock)
		}
		if base, tok, err := cliTarget(); err == nil {
			t.Fatalf("cliTarget() succeeded against leaked hub (%q, tok=%q), want error", base, tok)
		}
		if err := cliReply([]string{"Ready."}); err == nil {
			t.Fatal("cliReply(\"Ready.\") unexpectedly succeeded instead of failing closed in isolated TestMain")
		}
		return
	}

	// Verify current test process is already isolated with explicit isolated herdr socket paths.
	if got := os.Getenv(calicoTestEnvIsolatedFlag); got != "1" {
		t.Fatalf("%s = %q, want 1", calicoTestEnvIsolatedFlag, got)
	}
	curHome := os.Getenv("CALICO_HOME")
	if curHome == "" {
		t.Fatal("TestMain must bind CALICO_HOME to an isolated empty temp dir")
	}
	wantCurSock := filepath.Join(curHome, "herdr.sock")
	if got := os.Getenv("HERDR_SOCKET_PATH"); got != wantCurSock {
		t.Fatalf("current HERDR_SOCKET_PATH = %q, want %q", got, wantCurSock)
	}
	if got := os.Getenv("HERDR_CLIENT_SOCKET_PATH"); got != wantCurSock {
		t.Fatalf("current HERDR_CLIENT_SOCKET_PATH = %q, want %q", got, wantCurSock)
	}

	// Simulate running bare `go test` from inside a live Calico worker with a
	// reachable host Hub in CALICO_HOME (containing token+addr), live CALICO_*/HERDR_* vars,
	// AND a top-level opt-in switch (CALICO_TEST_WINDOWS_CODEX=1) that must NOT bypass isolation.
	var hostHubHits atomic.Int32
	fakeHostHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hostHubHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"entry":"e_leak"}`))
	}))
	defer fakeHostHub.Close()

	dirtyHubDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirtyHubDir, "token"), []byte("live-host-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirtyHubDir, "addr"), []byte(fakeHostHub.URL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTestMainIsolatesHostCalicoEnv$", "-test.v")
	env := make([]string, 0, len(os.Environ())+18)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "CALICO_") || strings.HasPrefix(kv, "HERDR_") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		verifyChildEnv+"=1",
		"GO_TEST_DIRTY_CALICO_HOME="+dirtyHubDir,
		"CALICO_TEST_WINDOWS_CODEX=1",
		"CALICO_HOME="+dirtyHubDir,
		"CALICO_SOCKET=/tmp/live-host.sock",
		"CALICO_URL="+fakeHostHub.URL,
		"CALICO_TOKEN=live-host-token",
		"CALICO_WORKER=live-worker",
		"CALICO_ADDR=:7788",
		"CALICO_CUSTOM_HOST_FLAG=1",
		"HERDR_SOCKET_PATH=/tmp/live-herdr.sock",
		"HERDR_CLIENT_SOCKET_PATH=/tmp/live-herdr-client.sock",
		"HERDR_PANE_ID=w1:p1",
	)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("isolated TestMain subprocess failed: %v\n%s", err, string(out))
	}
	if got := hostHubHits.Load(); got != 0 {
		t.Fatalf("host hub received %d leaked request(s), want 0", got)
	}
}

func TestHarness1226ApprovalDualTrackAndScopeExposure(t *testing.T) {
	t.Parallel()

	t.Run("ordinary opt card mints no pseudo token and injects nothing to router", func(t *testing.T) {
		t.Parallel()
		hub := newTestAPIHub(t, "apv-plain-opt")

		r, raw := hub.doOwner(http.MethodPost, "/api/super/reply", map[string]any{
			"text":    "本地重构分三步走，是否直接开始？",
			"options": []string{"三项全做", "先做前两项", "暂不动"},
		})
		if r.StatusCode != http.StatusOK {
			t.Fatalf("POST /api/super/reply: %d %s", r.StatusCode, raw)
		}
		var repOut struct {
			Entry           string `json:"entry"`
			ApprovalPending bool   `json:"approval_pending"`
		}
		if err := json.Unmarshal(raw, &repOut); err != nil || repOut.Entry == "" {
			t.Fatalf("decode reply: %v %s", err, raw)
		}
		if repOut.ApprovalPending {
			t.Fatalf("ordinary --opt card must NOT report approval_pending=true: %s", raw)
		}
		if rec, ok := hub.sup.approvalStatusForEntry(repOut.Entry); ok {
			t.Fatalf("ordinary --opt card must NOT mint an approval token, got %+v", rec)
		}
		var dbCount int
		if err := hub.sup.db.QueryRow(`SELECT COUNT(*) FROM approval_tokens WHERE entry_id = ?`, repOut.Entry).Scan(&dbCount); err != nil {
			t.Fatal(err)
		}
		if dbCount != 0 {
			t.Fatalf("expected 0 approval_tokens rows for ordinary --opt card, got %d", dbCount)
		}

		// Picking option 1 attaches NO approval_token to trigger or router prompt.
		rPick, pickRaw := hub.doOwner(http.MethodPost, "/api/super/say", map[string]any{
			"re":   repOut.Entry,
			"pick": true,
			"text": "三项全做",
		})
		if rPick.StatusCode != http.StatusOK {
			t.Fatalf("pick ordinary --opt card: %d %s", rPick.StatusCode, pickRaw)
		}
		var pickOut struct {
			Trigger string `json:"trigger"`
		}
		_ = json.Unmarshal(pickRaw, &pickOut)
		hub.sup.mu.Lock()
		trig := cloneTrigger(hub.sup.findTriggerLocked(pickOut.Trigger))
		hub.sup.mu.Unlock()
		if trig == nil || trig.ApprovalToken != "" {
			t.Fatalf("ordinary --opt pick trigger must have empty ApprovalToken, got %+v", trig)
		}
		delivered := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{trig})
		if strings.Contains(delivered, "[approval_token:") || strings.Contains(delivered, approvalTokenPrefix) {
			t.Fatalf("ordinary --opt router delivery must NOT inject approval_token:\n%s", delivered)
		}
		if shownEntry, ok := hub.sup.Show(repOut.Entry); !ok || strings.Contains(shownEntry, "approval:") {
			t.Fatalf("ordinary --opt show entry should not show approval scope:\n%s", shownEntry)
		}

		// Pre-upgrade pending empty-action token on an old --opt card must revoke instead of activating on pick.
		hub.sup.mu.Lock()
		oldEntry := hub.sup.addEntryLocked("calico", mainThread, "legacy pending card", "", "")
		oldEntry.Options = []string{"继续", "取消"}
		oldTok := newApprovalTokenString()
		oldRec := &approvalToken{
			Token:     oldTok,
			EntryID:   oldEntry.ID,
			Thread:    mainThread,
			Action:    "",
			Options:   []string{"继续", "取消"},
			Status:    approvalStatusPending,
			CreatedAt: hub.sup.now().Add(-5 * time.Minute),
			ExpiresAt: hub.sup.now().Add(time.Hour),
		}
		if err := hub.sup.persistApprovalTokenLocked(oldRec); err != nil {
			hub.sup.mu.Unlock()
			t.Fatal(err)
		}
		hub.sup.approvalTokens[oldTok] = oldRec
		tok, ok := hub.sup.activateApprovalOnPickLocked(oldEntry.ID, "继续", "t-old", hub.sup.now())
		hub.sup.mu.Unlock()
		if ok || tok != "" {
			t.Fatalf("pre-upgrade pending empty-action token must NOT activate: ok=%v tok=%q", ok, tok)
		}
		if st, _ := hub.sup.approvalStatusForEntry(oldEntry.ID); st.Status != approvalStatusRevoked {
			t.Fatalf("pre-upgrade pending empty-action token status = %q, want revoked", st.Status)
		}
	})

	t.Run("fail-closed on wildcard actions (any/external) and partial approval flags without action", func(t *testing.T) {
		t.Parallel()
		hub := newTestAPIHub(t, "apv-fail-closed")
		goodDigest := testSHA256Hex("partial approval payload")

		badPayloads := []struct {
			name    string
			payload map[string]any
			wantSub string
		}{
			{
				name: "wildcard action any rejected",
				payload: map[string]any{
					"text":            "确认发送？",
					"options":         []string{"确认", "取消"},
					"approval_action": "any",
				},
				wantSub: "invalid approval_action",
			},
			{
				name: "wildcard action external rejected",
				payload: map[string]any{
					"text":            "确认发送？",
					"options":         []string{"确认", "取消"},
					"approval_action": "external",
				},
				wantSub: "invalid approval_action",
			},
			{
				name: "approval_target without approval_action rejected",
				payload: map[string]any{
					"text":            "确认发送？",
					"options":         []string{"确认", "取消"},
					"approval_target": "room:42",
				},
				wantSub: "--approval-action",
			},
			{
				name: "approval_payload_sha256 without approval_action rejected",
				payload: map[string]any{
					"text":                    "确认发送？",
					"options":                 []string{"确认", "取消"},
					"approval_payload_sha256": goodDigest,
				},
				wantSub: "--approval-action",
			},
			{
				name: "approval_options without approval_action rejected",
				payload: map[string]any{
					"text":             "确认发送？",
					"options":          []string{"确认", "取消"},
					"approval_options": []string{"1"},
				},
				wantSub: "--approval-action",
			},
		}

		for _, tc := range badPayloads {
			r, raw := hub.doOwner(http.MethodPost, "/api/super/reply", tc.payload)
			if r.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), tc.wantSub) {
				t.Fatalf("%s: HTTP %d %s, want 400 containing %q", tc.name, r.StatusCode, raw, tc.wantSub)
			}
		}

		// Zero entries or tokens may be created for any rejected request.
		hub.sup.mu.Lock()
		gotEntries := len(hub.sup.st.Entries)
		hub.sup.mu.Unlock()
		if gotEntries != 0 {
			t.Fatalf("rejected invalid approval replies created %d entries, want 0", gotEntries)
		}
		var dbCount int
		if err := hub.sup.db.QueryRow(`SELECT COUNT(*) FROM approval_tokens`).Scan(&dbCount); err != nil {
			t.Fatal(err)
		}
		if dbCount != 0 {
			t.Fatalf("rejected invalid approval replies created %d tokens, want 0", dbCount)
		}

		// CLI parseReply also fails closed before reaching Hub.
		for _, args := range [][]string{
			{"--opt", "Send", "--opt", "Cancel", "--approval-action", "any", "Draft"},
			{"--opt", "Send", "--opt", "Cancel", "--approval-action", "external", "Draft"},
			{"--opt", "Send", "--opt", "Cancel", "--approval-target", "room:42", "Draft"},
			{"--opt", "Send", "--opt", "Cancel", "--approval-payload-sha256", goodDigest, "Draft"},
			{"--opt", "Send", "--opt", "Cancel", "--approve-opt", "1", "Draft"},
		} {
			if _, err := parseReply(args, nil, true); err == nil {
				t.Fatalf("parseReply(%v) succeeded, want error", args)
			}
		}
	})

	t.Run("scoped approval card exposes scope in trigger prompt, show entry/trigger, and show apv_*", func(t *testing.T) {
		t.Parallel()
		hub := newTestAPIHub(t, "apv-scope-show")
		h := hub.srv.Routes()
		ownerAuth := "Bearer " + hub.token
		code, _ := hub.srv.auths.newCode("machine")
		_, machineToken, err := hub.srv.auths.redeem(code, "machine", "node-1", "linux")
		if err != nil {
			t.Fatal(err)
		}
		machineAuth := "Bearer " + machineToken

		digest := testSHA256Hex("hello outbound world")
		entryID, pendRec := createReplyApprovalCard(t, hub, map[string]any{
			"text":                    "确认向外部通道发送通知？",
			"options":                 []string{"确认发送", "取消"},
			"approval_action":         "plugin:mailer:send",
			"approval_target":         "room:42",
			"approval_payload_sha256": digest,
			"approval_options":        []string{"1"},
		})

		// While pending: show <entry> reveals scope/status but NEVER leaks unactivated token string.
		pendingEntryShow, ok := hub.sup.Show(entryID)
		if !ok {
			t.Fatalf("Show(%s) failed", entryID)
		}
		for _, want := range []string{
			"approval: status=pending",
			"action=plugin:mailer:send",
			"target=room:42",
			"payload_sha256=" + digest,
		} {
			if !strings.Contains(pendingEntryShow, want) {
				t.Fatalf("pending Show(%s) missing %q:\n%s", entryID, want, pendingEntryShow)
			}
		}
		if strings.Contains(pendingEntryShow, pendRec.Token) {
			t.Fatalf("pending Show(%s) leaked unactivated token:\n%s", entryID, pendingEntryShow)
		}

		// Activate via owner pick.
		actRec := activateReplyApprovalCard(t, hub, entryID, "确认发送")
		if actRec.Status != approvalStatusActive || actRec.TriggerID == "" {
			t.Fatalf("expected active approval token with trigger_id, got %+v", actRec)
		}

		// Router delivery prompt line surfaces action, target, and payload_sha256 alongside token.
		hub.sup.mu.Lock()
		trig := cloneTrigger(hub.sup.findTriggerLocked(actRec.TriggerID))
		hub.sup.mu.Unlock()
		delivered := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{trig})
		for _, want := range []string{
			"[approval_token: " + actRec.Token + " (action=plugin:mailer:send target=room:42 payload_sha256=" + digest + ")",
			"--confirm=" + actRec.Token,
			"--approval-token " + actRec.Token,
		} {
			if !strings.Contains(delivered, want) {
				t.Fatalf("delivered router prompt missing %q:\n%s", want, delivered)
			}
		}

		// show <trigger> surfaces scope for owner and redacts token for paired machine.
		trigShowOwner := doJSONReq(t, h, http.MethodGet, "/api/super/show/"+actRec.TriggerID, nil, ownerAuth)
		if trigShowOwner.Code != http.StatusOK ||
			!strings.Contains(trigShowOwner.Body.String(), "approval_token: "+actRec.Token+" (action=plugin:mailer:send target=room:42 payload_sha256="+digest+")") {
			t.Fatalf("owner show trigger missing scope: HTTP %d\n%s", trigShowOwner.Code, trigShowOwner.Body.String())
		}
		trigShowNode := doJSONReq(t, h, http.MethodGet, "/api/super/show/"+actRec.TriggerID, nil, machineAuth)
		if trigShowNode.Code != http.StatusOK || strings.Contains(trigShowNode.Body.String(), actRec.Token) {
			t.Fatalf("paired machine show trigger leaked token: HTTP %d\n%s", trigShowNode.Code, trigShowNode.Body.String())
		}

		// show <entry> after activation shows active status, scope, expires, and token only for owner.
		entryShowOwner := doJSONReq(t, h, http.MethodGet, "/api/super/show/"+entryID, nil, ownerAuth)
		for _, want := range []string{
			"approval: status=active",
			"action=plugin:mailer:send",
			"target=room:42",
			"payload_sha256=" + digest,
			"token=" + actRec.Token,
			"expires=",
		} {
			if !strings.Contains(entryShowOwner.Body.String(), want) {
				t.Fatalf("owner show entry missing %q:\n%s", want, entryShowOwner.Body.String())
			}
		}
		entryShowNode := doJSONReq(t, h, http.MethodGet, "/api/super/show/"+entryID, nil, machineAuth)
		if entryShowNode.Code != http.StatusOK || strings.Contains(entryShowNode.Body.String(), actRec.Token) {
			t.Fatalf("paired machine show entry leaked token: HTTP %d\n%s", entryShowNode.Code, entryShowNode.Body.String())
		}

		// show apv_<token>: read-only lookup works from RAM and after cache clear (SQLite fallback).
		checkShowApv := func(label string) {
			t.Helper()
			rApv := doJSONReq(t, h, http.MethodGet, "/api/super/show/"+actRec.Token, nil, ownerAuth)
			if rApv.Code != http.StatusOK {
				t.Fatalf("%s GET /api/super/show/%s = %d %s", label, actRec.Token, rApv.Code, rApv.Body.String())
			}
			body := rApv.Body.String()
			for _, want := range []string{
				"approval " + actRec.Token,
				"status: active",
				"action: plugin:mailer:send",
				"target: room:42",
				"payload_sha256: " + digest,
				"entry_id: " + entryID,
				"trigger_id: " + actRec.TriggerID,
				"expires: ",
			} {
				if !strings.Contains(body, want) {
					t.Fatalf("%s show apv_* missing %q:\n%s", label, want, body)
				}
			}
		}
		checkShowApv("ram")
		hub.sup.mu.Lock()
		hub.sup.approvalTokens = map[string]*approvalToken{}
		hub.sup.mu.Unlock()
		checkShowApv("sqlite")

		// Paired machine cannot read apv_* details directly (owner check runs BEFORE ?context= / ?screen= / storage lookup);
		// unknown apv_* returns 404 for owner and 403 owner_required for paired machine; --context returns 400 for owner.
		for _, nodePath := range []string{
			"/api/super/show/" + actRec.Token,
			"/api/super/show/" + actRec.Token + "?context=1",
			"/api/super/show/" + actRec.Token + "?context=bad",
			"/api/super/show/" + actRec.Token + "?same_topic=1",
			"/api/super/show/apv_00000000000000000000000000000000?context=1",
		} {
			if rNodeApv := doJSONReq(t, h, http.MethodGet, nodePath, nil, machineAuth); rNodeApv.Code != http.StatusForbidden || !strings.Contains(rNodeApv.Body.String(), `"code":"owner_required"`) {
				t.Fatalf("paired machine GET %s = %d %s, want 403 owner_required", nodePath, rNodeApv.Code, rNodeApv.Body.String())
			}
		}
		if rMissing := doJSONReq(t, h, http.MethodGet, "/api/super/show/apv_00000000000000000000000000000000", nil, ownerAuth); rMissing.Code != http.StatusNotFound {
			t.Fatalf("unknown apv_* = %d, want 404", rMissing.Code)
		}
		if rBadCtx := doJSONReq(t, h, http.MethodGet, "/api/super/show/"+actRec.Token+"?context=1", nil, ownerAuth); rBadCtx.Code != http.StatusBadRequest {
			t.Fatalf("show apv_* --context = %d, want 400", rBadCtx.Code)
		}

		// After consuming, show apv_<token> reflects status=used.
		if rCons, bCons := hub.doOwner(http.MethodPost, "/api/super/approvals/consume", map[string]any{
			"token":          actRec.Token,
			"action":         "plugin:mailer:send",
			"target":         "room:42",
			"payload_sha256": digest,
		}); rCons.StatusCode != http.StatusOK {
			t.Fatalf("consume failed: %d %s", rCons.StatusCode, bCons)
		}
		rUsed := doJSONReq(t, h, http.MethodGet, "/api/super/show/"+actRec.Token, nil, ownerAuth)
		if rUsed.Code != http.StatusOK || !strings.Contains(rUsed.Body.String(), "status: used") {
			t.Fatalf("used show apv_* unexpected: %d\n%s", rUsed.Code, rUsed.Body.String())
		}
	})

	t.Run("built-in and plugin consumers align on rejecting empty action with 2h hot-upgrade transition", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
		hub := newTestAPIHub(t, "apv-transition")
		sp := hub.sup
		var clkMu sync.Mutex
		curNow := t0
		sp.mu.Lock()
		sp.nowFn = func() time.Time { clkMu.Lock(); defer clkMu.Unlock(); return curNow }
		sp.approvalLegacyCutoff = t0
		sp.mu.Unlock()
		setNow := func(ts time.Time) { clkMu.Lock(); curNow = ts; clkMu.Unlock() }

		seedActiveEmpty := func(tok string, activatedAt, expiresAt time.Time) {
			t.Helper()
			sp.mu.Lock()
			defer sp.mu.Unlock()
			sp.ensureApprovalTokensLoadedLocked()
			rec := &approvalToken{
				Token:       tok,
				EntryID:     "e_seed_" + tok,
				Thread:      mainThread,
				Action:      "",
				Status:      approvalStatusActive,
				CreatedAt:   activatedAt.Add(-time.Minute),
				ActivatedAt: activatedAt,
				ExpiresAt:   expiresAt,
			}
			if err := sp.persistApprovalTokenLocked(rec); err != nil {
				t.Fatalf("persist seed %s: %v", tok, err)
			}
			sp.approvalTokens[tok] = rec
		}

		// 1) Pre-upgrade active empty-action token (activated 10m before upgrade, expires in 1h50m <= 2h):
		//    - Plugin strict consume STILL rejects with action_mismatch.
		//    - Built-in feishu_reply/forge_comment smoothly accepts during <=2h transition window.
		legacyTok := "apv_legacy_active_within_2h"
		seedActiveEmpty(legacyTok, t0.Add(-10*time.Minute), t0.Add(110*time.Minute))
		if _, err := sp.consumeApprovalTokenStrict(legacyTok, approvalActionFeishuReply, "", ""); approvalErrCode(err) != "action_mismatch" {
			t.Fatalf("plugin strict consume must reject legacy empty-action token, got err=%v", err)
		}
		if err := sp.consumeApprovalToken(legacyTok, approvalActionFeishuReply, "oc_1:om_1"); err != nil {
			t.Fatalf("built-in consume must accept pre-upgrade legacy empty-action token within 2h window, got %v", err)
		}

		// 2) Post-upgrade empty-action token (activated at/after cutoff): rejected by built-in too!
		postUpgradeTok := "apv_post_upgrade_empty_action"
		seedActiveEmpty(postUpgradeTok, t0.Add(1*time.Second), t0.Add(approvalActiveTTL))
		if err := sp.validateApprovalToken(postUpgradeTok, approvalActionFeishuReply, "oc_1:om_1"); approvalErrCode(err) != "approval_scope_mismatch" {
			t.Fatalf("post-upgrade empty-action token must be rejected with approval_scope_mismatch, got err=%v", err)
		}

		// 3) Empty-action token with forged >2h TTL: rejected!
		longTTLToc := "apv_legacy_forged_long_ttl"
		seedActiveEmpty(longTTLToc, t0.Add(-5*time.Minute), t0.Add(5*time.Hour))
		if err := sp.validateApprovalToken(longTTLToc, approvalActionForgeComment, "github:o/r#1"); approvalErrCode(err) != "approval_scope_mismatch" {
			t.Fatalf("empty-action token with >2h TTL must be rejected, got err=%v", err)
		}

		// 4) Pre-upgrade empty-action token after 2h expiration: rejected as approval_expired.
		expLegacyTok := "apv_legacy_expired"
		seedActiveEmpty(expLegacyTok, t0.Add(-30*time.Minute), t0.Add(90*time.Minute))
		setNow(t0.Add(91 * time.Minute))
		if err := sp.validateApprovalToken(expLegacyTok, approvalActionForgeComment, "github:o/r#1"); approvalErrCode(err) != "approval_expired" {
			t.Fatalf("expired legacy empty-action token must fail with approval_expired, got err=%v", err)
		}
	})
}

func TestHarness1226WaitingDebounceAndParallelPostReport(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("waiting baseline advancement and 4s confirmation debounce", func(t *testing.T) {
		t.Parallel()

		type stepExpect struct {
			name             string
			resumeWorking    bool
			bgReturnsOnBeat2 bool
			turn2Reply       string
			wantTriggers     int
			wantContains     string
			wantNotContains  string
			wantFinalStatus  string
		}
		cases := []stepExpect{
			{
				name:            "sub-second resume within 4s window suppresses false finished-a-turn and delivers real turn 2 reply",
				resumeWorking:   true,
				turn2Reply:      "All integration tests passed on turn 2.",
				wantTriggers:    1,
				wantContains:    "All integration tests passed on turn 2.",
				wantNotContains: "Waiting for background task",
				wantFinalStatus: workerStatusDone,
			},
			{
				name:            "genuine stall past 4s wakes router without replaying stale waiting text",
				resumeWorking:   false,
				wantTriggers:    1,
				wantContains:    "background work finished; worker is now idle\nIts last message before that:\nWaiting for background task",
				wantNotContains: "Last message:\n    Waiting for background task",
				wantFinalStatus: workerStatusDone,
			},
			{
				name:            "new transcript reply emitted silently while waiting clears wakes after 4s with new text",
				resumeWorking:   false,
				turn2Reply:      "Background build failed with exit 2.",
				wantTriggers:    1,
				wantContains:    "Background build failed with exit 2.",
				wantNotContains: "Waiting for background task",
				wantFinalStatus: workerStatusDone,
			},
			{
				name:             "background activity returning on beat 2 stays quietly waiting",
				bgReturnsOnBeat2: true,
				wantTriggers:     0,
				wantFinalStatus:  workerStatusWaiting,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				t0 := time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)
				var clkMu sync.Mutex
				curNow := t0
				setNow := func(ts time.Time) { clkMu.Lock(); curNow = ts; clkMu.Unlock() }

				sessID := "sess-wait-" + strings.ReplaceAll(tc.name[:12], " ", "-")
				srv, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
					{name: "wk-wait", paneID: "w1:p1", wsID: "w1", kind: "claude", status: "working", session: sessID, cwd: "/tmp/work", screen: "Running..."},
				})
				sp.nowFn = func() time.Time { clkMu.Lock(); defer clkMu.Unlock(); return curNow }
				sp.workerBgRecheckInterval = 5 * time.Second
				sp.workerWaitingConfirmDelay = 4 * time.Second

				// Seed a real local Claude JSONL transcript under srv.claudeConfigDir() so
				// lockWorkerTranscript + workerBaseline track Turn 1 through the real path.
				txPath := filepath.Join(srv.claudeConfigDir(), "projects", "proj-wait", sessID+".jsonl")
				writeTranscript := func(lines ...string) {
					t.Helper()
					writeJSONLLines(t, txPath, lines)
				}
				u1 := claudeUserTextLine(t0.Add(-30*time.Second), "run tests in background")
				a1 := claudeAssistantTextLine(t0.Add(-5*time.Second), "m1", "Waiting for background task to finish.")
				writeTranscript(u1, a1)

				sp.mu.Lock()
				sp.st.Workers["wk-wait"] = &Worker{
					Name: "wk-wait", Kind: "claude", Cwd: "/tmp/work", Task: "run tests",
					Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Session: sessID,
					CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: workerStatusWorking,
				}
				sp.mu.Unlock()

				// 1) Turn 1 ends while background task is active -> enters waiting and advances workerBaseline.
				mock.setPane("wk-wait", "done", "Waiting for background task to finish.\n❯ \n  ⏵⏵ bypass permissions on · 1 background task · ↓ to manage")
				sp.tick(ctx)
				sp.mu.Lock()
				if sp.st.Workers["wk-wait"].Status != workerStatusWaiting || len(sp.st.Triggers) != 0 {
					sp.mu.Unlock()
					t.Fatalf("initial bg wait failed: status=%q triggers=%d", sp.st.Workers["wk-wait"].Status, len(sp.st.Triggers))
				}
				if sp.workerBaseline["wk-wait"].lastAssistantAt == 0 {
					sp.mu.Unlock()
					t.Fatal("entering waiting must advance workerBaseline past Turn 1 waiting text")
				}
				sp.mu.Unlock()

				// 2) At +5s, background footer clears -> Beat 1 holds silently in waiting (0 triggers).
				setNow(t0.Add(5 * time.Second))
				mock.setPane("wk-wait", "done", "❯ \n  ⏵⏵ bypass permissions on (shift+tab to cycle)")
				if tc.turn2Reply != "" && !tc.resumeWorking {
					a2 := claudeAssistantTextLine(t0.Add(4*time.Second), "m2", tc.turn2Reply)
					writeTranscript(u1, a1, a2)
				}
				sp.tick(ctx)
				sp.mu.Lock()
				if sp.st.Workers["wk-wait"].Status != workerStatusWaiting || len(sp.st.Triggers) != 0 {
					sp.mu.Unlock()
					t.Fatalf("beat 1 after bg clear must stay waiting with 0 triggers: status=%q triggers=%+v", sp.st.Workers["wk-wait"].Status, sp.st.Triggers)
				}
				if sp.workerWaitingClearAt["wk-wait"].IsZero() {
					sp.mu.Unlock()
					t.Fatal("beat 1 must record workerWaitingClearAt")
				}
				sp.mu.Unlock()

				// 3) Mid-window (+7s < +9s): still silent.
				if tc.resumeWorking {
					// Agent resumes working within 4s window -> cancels confirmation cleanly, 0 false triggers!
					setNow(t0.Add(6 * time.Second))
					mock.setPane("wk-wait", "working", "Processing test results...")
					sp.tick(ctx)
					sp.mu.Lock()
					if sp.st.Workers["wk-wait"].Status != workerStatusWorking || !sp.workerWaitingClearAt["wk-wait"].IsZero() || len(sp.st.Triggers) != 0 {
						sp.mu.Unlock()
						t.Fatalf("sub-second resume must cancel confirmation silently: status=%q clearAt=%v triggers=%d",
							sp.st.Workers["wk-wait"].Status, sp.workerWaitingClearAt["wk-wait"], len(sp.st.Triggers))
					}
					sp.mu.Unlock()

					// Turn 2 finishes later with genuine new reply.
					setNow(t0.Add(15 * time.Second))
					a2 := claudeAssistantTextLine(t0.Add(14*time.Second), "m2", tc.turn2Reply)
					writeTranscript(u1, a1, a2)
					mock.setPane("wk-wait", "done", tc.turn2Reply+"\n❯ \n  ⏵⏵ bypass permissions on (shift+tab to cycle)")
					sp.tick(ctx)
				} else {
					setNow(t0.Add(7 * time.Second))
					sp.tick(ctx)
					sp.mu.Lock()
					if sp.st.Workers["wk-wait"].Status != workerStatusWaiting || len(sp.st.Triggers) != 0 {
						sp.mu.Unlock()
						t.Fatalf("before 4s confirmation elapses must remain waiting: status=%q triggers=%d", sp.st.Workers["wk-wait"].Status, len(sp.st.Triggers))
					}
					sp.mu.Unlock()

					// Beat 2 at +9s (>= 4s after Beat 1).
					setNow(t0.Add(9 * time.Second))
					if tc.bgReturnsOnBeat2 {
						mock.setPane("wk-wait", "done", "❯ \n  ⏵⏵ bypass permissions on · 1 background task · ↓ to manage")
					}
					sp.tick(ctx)
				}

				sp.mu.Lock()
				defer sp.mu.Unlock()
				w := sp.st.Workers["wk-wait"]
				if w.Status != tc.wantFinalStatus {
					t.Fatalf("final status = %q, want %q", w.Status, tc.wantFinalStatus)
				}
				if errs := sp.checkWorkerStatusInvariantsLocked(w); len(errs) != 0 {
					t.Fatalf("FSM invariant violations: %v", errs)
				}
				if len(sp.st.Triggers) != tc.wantTriggers {
					t.Fatalf("triggers count = %d, want %d: %+v", len(sp.st.Triggers), tc.wantTriggers, sp.st.Triggers)
				}
				if tc.wantContains != "" && !strings.Contains(sp.st.Triggers[0].Text, tc.wantContains) {
					t.Fatalf("trigger missing %q:\n%s", tc.wantContains, sp.st.Triggers[0].Text)
				}
				if tc.wantNotContains != "" && strings.Contains(sp.st.Triggers[0].Text, tc.wantNotContains) {
					t.Fatalf("trigger replayed forbidden stale text %q:\n%s", tc.wantNotContains, sp.st.Triggers[0].Text)
				}
			})
		}
	})

	t.Run("transcriptHasPostReportWork distinguishes same-batch parallel cleanup from true post-report work", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 26, 15, 30, 0, 0, time.UTC)
		turnAt := t0.Add(-time.Minute)

		cases := []struct {
			name string
			msgs []*Message
			want bool
		}{
			{
				name: "same-batch parallel report --done + git status at identical ms does not kill oneshot",
				msgs: []*Message{
					{Kind: "user", Text: "audit repo", StartedAt: turnAt.UnixMilli()},
					{Kind: "tool", Name: "Bash", Category: "command", Input: `calico report --done "Audit complete"`, StartedAt: t0.UnixMilli(), DurationMs: 140},
					{Kind: "tool", Name: "Bash", Category: "command", Input: "git status", StartedAt: t0.UnixMilli(), DurationMs: 60},
					{Kind: "assistant", Text: "Done.", StartedAt: t0.Add(500 * time.Millisecond).UnixMilli()},
				},
				want: false,
			},
			{
				name: "same-batch parallel report --done + tmp cleanup within 150ms dispatch jitter does not kill oneshot",
				msgs: []*Message{
					{Kind: "user", Text: "audit repo", StartedAt: turnAt.UnixMilli()},
					{Kind: "tool", Name: "Bash", Category: "command", Input: `calico report --done "Shipped"`, StartedAt: t0.Add(-100 * time.Millisecond).UnixMilli(), DurationMs: 160},
					{Kind: "tool", Name: "Bash", Category: "command", Input: "rm -f /tmp/scratch.out", StartedAt: t0.Add(50 * time.Millisecond).UnixMilli(), DurationMs: 40},
				},
				want: false,
			},
			{
				name: "parallel sibling started while report still executing does not kill oneshot",
				msgs: []*Message{
					{Kind: "user", Text: "audit repo", StartedAt: turnAt.UnixMilli()},
					{Kind: "tool", Name: "Bash", Category: "command", Input: `calico report --done "Shipped"`, StartedAt: t0.Add(-200 * time.Millisecond).UnixMilli(), DurationMs: 700},
					{Kind: "tool", Name: "Bash", Category: "command", Input: "git diff --stat", StartedAt: t0.Add(200 * time.Millisecond).UnixMilli(), DurationMs: 90},
				},
				want: false,
			},
			{
				name: "parallel sibling running >5s past report MUST wake",
				msgs: []*Message{
					{Kind: "user", Text: "run suite", StartedAt: turnAt.UnixMilli()},
					{Kind: "tool", Name: "Bash", Category: "command", Input: `calico report "starting tests"`, StartedAt: t0.UnixMilli(), DurationMs: 120},
					{Kind: "tool", Name: "Bash", Category: "command", Input: "go test ./...", StartedAt: t0.UnixMilli(), DurationMs: 12000},
				},
				want: true,
			},
			{
				name: "parallel sibling still running (Status=running) MUST wake",
				msgs: []*Message{
					{Kind: "user", Text: "run suite", StartedAt: turnAt.UnixMilli()},
					{Kind: "tool", Name: "Bash", Category: "command", Input: `calico report "starting tests"`, StartedAt: t0.UnixMilli(), DurationMs: 120},
					{Kind: "tool", Name: "Bash", Category: "command", Input: "go test ./...", Status: "running", StartedAt: t0.UnixMilli(), DurationMs: 0},
				},
				want: true,
			},
			{
				name: "parallel sibling edit tool within 250ms skew MUST wake",
				msgs: []*Message{
					{Kind: "user", Text: "fix bug", StartedAt: turnAt.UnixMilli()},
					{Kind: "tool", Name: "Bash", Category: "command", Input: `calico report --done "Fixed"`, StartedAt: t0.UnixMilli(), DurationMs: 120},
					{Kind: "tool", Name: "Edit", Category: "edit", Input: "server.go", StartedAt: t0.UnixMilli(), DurationMs: 50},
				},
				want: true,
			},
			{
				name: "parallel sibling Write tool (inferred edit category) within 250ms skew MUST wake",
				msgs: []*Message{
					{Kind: "user", Text: "write file", StartedAt: turnAt.UnixMilli()},
					{Kind: "tool", Name: "Bash", Category: "command", Input: `calico report --done "Done"`, StartedAt: t0.UnixMilli(), DurationMs: 120},
					{Kind: "tool", Name: "Write", Input: "out.go", StartedAt: t0.Add(40 * time.Millisecond).UnixMilli(), DurationMs: 40},
				},
				want: true,
			},
			{
				name: "parallel sibling write category tool within 250ms skew MUST wake",
				msgs: []*Message{
					{Kind: "user", Text: "write file", StartedAt: turnAt.UnixMilli()},
					{Kind: "tool", Name: "Bash", Category: "command", Input: `calico report --done "Done"`, StartedAt: t0.UnixMilli(), DurationMs: 120},
					{Kind: "tool", Name: "custom_writer", Category: "write", Input: "out.txt", StartedAt: t0.UnixMilli(), DurationMs: 30},
				},
				want: true,
			},
			{
				name: "parallel sibling errored command (Error=true) within 250ms skew MUST wake",
				msgs: []*Message{
					{Kind: "user", Text: "cleanup", StartedAt: turnAt.UnixMilli()},
					{Kind: "tool", Name: "Bash", Category: "command", Input: `calico report --done "Done"`, StartedAt: t0.UnixMilli(), DurationMs: 120},
					{Kind: "tool", Name: "Bash", Category: "command", Input: "git status", Error: true, StartedAt: t0.UnixMilli(), DurationMs: 40},
				},
				want: true,
			},
			{
				name: "parallel sibling failed command (Status=error) within 250ms skew MUST wake",
				msgs: []*Message{
					{Kind: "user", Text: "cleanup", StartedAt: turnAt.UnixMilli()},
					{Kind: "tool", Name: "Bash", Category: "command", Input: `calico report --done "Done"`, StartedAt: t0.UnixMilli(), DurationMs: 120},
					{Kind: "tool", Name: "Bash", Category: "command", Input: "rm -f /tmp/x", Status: "error", StartedAt: t0.Add(50 * time.Millisecond).UnixMilli(), DurationMs: 30},
				},
				want: true,
			},
			{
				name: "genuine sequential post-report tool after report finishes MUST wake",
				msgs: []*Message{
					{Kind: "user", Text: "phase 1 then 2", StartedAt: turnAt.UnixMilli()},
					{Kind: "tool", Name: "Bash", Category: "command", Input: `calico report "phase 1 done"`, StartedAt: t0.UnixMilli(), DurationMs: 120},
					{Kind: "tool", Name: "Edit", Category: "edit", Input: "server.go", StartedAt: t0.Add(450 * time.Millisecond).UnixMilli(), DurationMs: 80},
				},
				want: true,
			},
			{
				name: "genuine post-report ask right after report MUST wake",
				msgs: []*Message{
					{Kind: "user", Text: "check", StartedAt: turnAt.UnixMilli()},
					{Kind: "tool", Name: "Bash", Category: "command", Input: `calico report "ready"`, StartedAt: t0.UnixMilli(), DurationMs: 100},
					{Kind: "ask", Text: "Continue with step 2?", StartedAt: t0.Add(50 * time.Millisecond).UnixMilli()},
				},
				want: true,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := transcriptHasPostReportWork(tc.msgs, t0, turnAt); got != tc.want {
					t.Fatalf("transcriptHasPostReportWork() = %v, want %v", got, tc.want)
				}
			})
		}

		// End-to-end: oneshot worker running same-batch parallel `calico report --done` + `git status`
		// must suppress duplicate finished-a-turn and arm oneshot auto-retirement instead of killing it.
		t.Run("end-to-end same-batch parallel report --done + git status preserves oneshot auto-retire", func(t *testing.T) {
			t.Parallel()
			now := time.Date(2026, 12, 26, 15, 45, 0, 0, time.UTC)
			sid := "sess-oneshot-par"
			srv, sp, mock := newWorkerErrTestEnv(t, []workerErrMockPane{
				{name: "wk-par-os", paneID: "w9:p1", wsID: "w9", kind: "claude", status: "working", session: sid, cwd: "/tmp/proj", screen: "Reporting..."},
			})
			sp.nowFn = func() time.Time { return now }
			sp.workerOneShotGrace = 2 * time.Second
			t.Cleanup(sp.cancelAllWorkerOneShotRetires)

			sp.mu.Lock()
			sp.st.Workers["wk-par-os"] = &Worker{
				Name: "wk-par-os", Kind: "claude", Cwd: "/tmp/proj", Task: "audit repo",
				Thread: mainThread, PaneID: "w9:p1", WorkspaceID: "w9", Session: sid,
				OneShot: true, CreatedBy: routerName, CreatedAt: now.Add(-time.Minute), Status: workerStatusWorking,
			}
			sp.initWorkerRetryMapsLocked()
			sp.workerTurnAt["wk-par-os"] = now.Add(-30 * time.Second)
			sp.mu.Unlock()

			trPath := filepath.Join(srv.claudeConfigDir(), "projects", "proj-par-os", sid+".jsonl")
			writeJSONLLines(t, trPath, []string{
				claudeUserTextLine(now.Add(-30*time.Second), "audit repo"),
				claudeToolUseLine(now, "m1", "tu1", "Bash", map[string]any{"command": `calico report --done "Audit clean"`}),
				claudeToolUseLine(now, "m1", "tu2", "Bash", map[string]any{"command": "git status"}),
				claudeToolResultLine(now.Add(100*time.Millisecond), "tu1", `{"ok": true}`),
				claudeToolResultLine(now.Add(110*time.Millisecond), "tu2", "nothing to commit"),
				claudeAssistantTextLine(now.Add(300*time.Millisecond), "m2", "Audit clean and reported."),
			})

			if err := sp.Report("wk-par-os", "Audit clean"); err != nil {
				t.Fatalf("Report: %v", err)
			}
			mock.setPane("wk-par-os", "done", "Audit clean and reported.\n❯ ")
			sp.tick(ctx)

			sp.mu.Lock()
			defer sp.mu.Unlock()
			if len(sp.st.Triggers) != 1 || countFinishedTurnTriggers(sp.st.Triggers) != 0 {
				t.Fatalf("same-batch parallel git status must NOT emit duplicate finished-a-turn, got %+v", sp.st.Triggers)
			}
			if !sp.workerOneShotRetireArmedLocked("wk-par-os") {
				t.Fatal("same-batch parallel git status must NOT cancel oneshot auto-retirement")
			}
		})
	})
}

func TestHarness1226ReadOnlyCLISymmetry(t *testing.T) {
	t.Parallel()

	t.Run("show --context supports role=event anchor and e<N> falls back to same-number t<N>", func(t *testing.T) {
		t.Parallel()
		hub := newTestAPIHub(t, "cli-ro-show")
		sp := hub.sup
		h := hub.srv.Routes()
		ownerAuth := "Bearer " + hub.token
		now := sp.now()

		sp.mu.Lock()
		u1 := sp.addEntryLocked("user", mainThread, "先跑回归", "", "")
		u1.Topic = "部署核查"
		u1.At = now.Add(-10 * time.Minute)
		c1 := sp.addEntryLocked("calico", mainThread, "已派 worker 核查", "", "")
		c1.Topic = "部署核查"
		c1.At = now.Add(-9 * time.Minute)
		ev := sp.addEntryLocked("event", mainThread, "wk-audit 上报：核查通过", "wk-audit", "info")
		ev.Topic = "部署核查"
		ev.At = now.Add(-8 * time.Minute)
		u2 := sp.addEntryLocked("user", mainThread, "好的收尾", "", "")
		u2.Topic = "部署核查"
		u2.At = now.Add(-7 * time.Minute)
		c2 := sp.addEntryLocked("calico", mainThread, "全部完成", "", "")
		c2.Topic = "部署核查"
		c2.At = now.Add(-6 * time.Minute)

		// Create a trigger t<N> whose numeric suffix has no matching e<N>.
		trig := &Trigger{
			ID:     sp.st.nextID("t"),
			Source: "worker",
			Thread: mainThread,
			From:   "wk-audit",
			Text:   "report from wk-audit:\nAll green",
			At:     now.Add(-5 * time.Minute),
			Action: "respond",
			Status: "delivered",
			Entry:  c1.ID,
		}
		sp.st.Triggers = append(sp.st.Triggers, trig)
		sp.mu.Unlock()

		// 1) show <event-id> --context 1 (and --same-topic) succeeds with event anchor + conversation neighbors.
		rEvCtx := doJSONReq(t, h, http.MethodGet, "/api/super/show/"+ev.ID+"?context=1&same_topic=1", nil, ownerAuth)
		if rEvCtx.Code != http.StatusOK {
			t.Fatalf("GET event context = %d %s", rEvCtx.Code, rEvCtx.Body.String())
		}
		evBody := rEvCtx.Body.String()
		for _, want := range []string{">>> [" + ev.ID + "]", "role: event", "已派 worker 核查", "好的收尾"} {
			if !strings.Contains(evBody, want) {
				t.Fatalf("event context output missing %q:\n%s", want, evBody)
			}
		}

		// 2) show e<N> when e<N> is absent but t<N> exists returns HTTP 200 with clear fallback note + trigger content.
		mistypedEntryID := "e" + strings.TrimPrefix(trig.ID, "t")
		rFallback := doJSONReq(t, h, http.MethodGet, "/api/super/show/"+mistypedEntryID, nil, ownerAuth)
		if rFallback.Code != http.StatusOK {
			t.Fatalf("GET %s fallback to %s = %d %s", mistypedEntryID, trig.ID, rFallback.Code, rFallback.Body.String())
		}
		fbBody := rFallback.Body.String()
		for _, want := range []string{
			"(note: entry " + mistypedEntryID + " not found; showing trigger " + trig.ID + ")",
			"trigger " + trig.ID,
			"All green",
		} {
			if !strings.Contains(fbBody, want) {
				t.Fatalf("e<N>->t<N> fallback missing %q:\n%s", want, fbBody)
			}
		}

		// 3) show e<N> --context 1 also falls back cleanly via entry-backed trigger t<N>.
		rFbCtx := doJSONReq(t, h, http.MethodGet, "/api/super/show/"+mistypedEntryID+"?context=1", nil, ownerAuth)
		if rFbCtx.Code != http.StatusOK || !strings.Contains(rFbCtx.Body.String(), "using trigger "+trig.ID) || !strings.Contains(rFbCtx.Body.String(), ">>> ["+c1.ID+"]") {
			t.Fatalf("e<N> --context fallback failed: %d\n%s", rFbCtx.Code, rFbCtx.Body.String())
		}

		// 4) Truly nonexistent e999999 still returns 404.
		if r404 := doJSONReq(t, h, http.MethodGet, "/api/super/show/e999999", nil, ownerAuth); r404.Code != http.StatusNotFound {
			t.Fatalf("unknown e999999 = %d, want 404", r404.Code)
		}
	})

	t.Run("list --limit N caps sections and preserves default contract", func(t *testing.T) {
		t.Parallel()
		// CLI parser validation.
		for _, tc := range []struct {
			args []string
			want string
		}{
			{nil, "/api/super/list"},
			{[]string{"--limit", "5"}, "/api/super/list?limit=5"},
			{[]string{"--active", "--limit", "3"}, "/api/super/list?active=1&limit=3"},
			{[]string{"--all", "--limit=10"}, "/api/super/list?all=1&limit=10"},
		} {
			got, err := parseListPath(tc.args, io.Discard, io.Discard)
			if err != nil || got != tc.want {
				t.Fatalf("parseListPath(%v) = (%q, %v), want (%q, nil)", tc.args, got, err, tc.want)
			}
		}
		for _, bad := range [][]string{{"--limit", "0"}, {"--limit", "-2"}} {
			if _, err := parseListPath(bad, io.Discard, io.Discard); err == nil {
				t.Fatalf("parseListPath(%v) succeeded, want error", bad)
			}
		}

		hub := newTestAPIHub(t, "cli-ro-list")
		sp := hub.sup
		h := hub.srv.Routes()
		ownerAuth := "Bearer " + hub.token
		now := sp.now()
		sp.mu.Lock()
		for _, name := range []string{"wk-a", "wk-b", "wk-c", "wk-d"} {
			sp.st.Workers[name] = &Worker{
				Name: name, Kind: "claude", Status: workerStatusWorking, Thread: mainThread,
				Task: "task " + name, CreatedAt: now,
			}
		}
		for i, tid := range []string{"chat:main", "chat:t2", "chat:t3"} {
			sp.st.Threads[tid] = &Thread{ID: tid, LastAt: now.Add(-time.Duration(i) * time.Minute), Subscribers: []string{routerName}}
		}
		for _, mid := range []string{"m1", "m2", "m3"} {
			sp.st.Timers = append(sp.st.Timers, &Timer{
				ID: mid, Spec: "every 1h", Enabled: true, NextRun: now.Add(time.Hour), Text: "check " + mid,
			})
		}
		sp.mu.Unlock()

		rLim := doJSONReq(t, h, http.MethodGet, "/api/super/list?limit=2", nil, ownerAuth)
		if rLim.Code != http.StatusOK {
			t.Fatalf("GET /api/super/list?limit=2 = %d %s", rLim.Code, rLim.Body.String())
		}
		body := rLim.Body.String()
		if !strings.Contains(body, "wk-a") || !strings.Contains(body, "wk-b") || strings.Contains(body, "wk-c") {
			t.Fatalf("limit=2 did not cap workers cleanly:\n%s", body)
		}
		if !strings.Contains(body, "… (2 more)") || !strings.Contains(body, "… (1 more)") {
			t.Fatalf("limit=2 missing truncation hint:\n%s", body)
		}
		if rBad := doJSONReq(t, h, http.MethodGet, "/api/super/list?limit=0", nil, ownerAuth); rBad.Code != http.StatusBadRequest {
			t.Fatalf("GET /api/super/list?limit=0 = %d, want 400", rBad.Code)
		}
	})

	t.Run("show --source full maps to recent-unwrapped", func(t *testing.T) {
		t.Parallel()
		if src, ok := normalizeShowScreenSource("full"); !ok || src != "recent_unwrapped" {
			t.Fatalf("normalizeShowScreenSource(full) = (%q, %v), want (recent_unwrapped, true)", src, ok)
		}
		if src, ok := normalizeShowScreenSource("FULL"); !ok || src != "recent_unwrapped" {
			t.Fatalf("normalizeShowScreenSource(FULL) = (%q, %v), want (recent_unwrapped, true)", src, ok)
		}
		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"wk-1", "--source", "full"}, "/api/super/show/wk-1?screen=1&source=recent_unwrapped"},
			{[]string{"--screen", "wk-1", "--source=full", "--lines", "120"}, "/api/super/show/wk-1?lines=120&screen=1&source=recent_unwrapped"},
			{[]string{"--with-screen", "wk-1", "--source", "full"}, "/api/super/show/wk-1?fold=1&source=recent_unwrapped&with_screen=1"},
		} {
			got, err := parseShow(tc.args)
			if err != nil || got != tc.want {
				t.Fatalf("parseShow(%v) = (%q, %v), want (%q, nil)", tc.args, got, err, tc.want)
			}
		}
	})

	t.Run("timer show <id> delegates to show endpoint", func(t *testing.T) {
		t.Parallel()
		var gotMethod, gotPath string
		fakeCall := func(method, path string, body any) ([]byte, error) {
			gotMethod, gotPath = method, path
			return []byte("timer m12 (enabled)\nspec: every 1h  target: router  thread: chat:main\n"), nil
		}
		var out, errOut bytes.Buffer
		if err := runTimerCLI([]string{"show", "m12"}, fakeCall, &out, &errOut); err != nil {
			t.Fatalf("runTimerCLI(show m12) failed: %v", err)
		}
		if gotMethod != "GET" || gotPath != "/api/super/show/m12?fold=1" {
			t.Fatalf("timer show called %s %s, want GET /api/super/show/m12?fold=1", gotMethod, gotPath)
		}
		if !strings.Contains(out.String(), "timer m12 (enabled)") {
			t.Fatalf("timer show output unexpected: %q", out.String())
		}

		// Help and missing-arg handling.
		out.Reset()
		if err := runTimerCLI([]string{"show", "--help"}, fakeCall, &out, &errOut); err != nil || !strings.Contains(out.String(), "usage: calico timer show <id>") {
			t.Fatalf("timer show --help: err=%v out=%q", err, out.String())
		}
		if err := runTimerCLI([]string{"show"}, fakeCall, &out, &errOut); err == nil || !strings.Contains(err.Error(), "usage: calico timer show <id>") {
			t.Fatalf("timer show (no id) err=%v, want usage error", err)
		}
	})
}

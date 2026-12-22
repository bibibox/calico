package calico

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

func TestApprovalTwoPhaseLeaseUnitLifecycleAndReload(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "lease-unit")
	sp := hub.sup

	entryID, _ := createReplyApprovalCard(t, hub, map[string]any{
		"text":            "Approve forge comment?",
		"options":         []string{"Confirm", "Cancel"},
		"approval_action": approvalActionForgeComment,
		"approval_target": "mockforge:org/repo#12",
	})
	actRec := activateReplyApprovalCard(t, hub, entryID, "Confirm")

	// 1) Acquire lease transitions active -> in_flight in memory and SQLite.
	lease1, err := sp.acquireApprovalLease(actRec.Token, approvalActionForgeComment, "mockforge:org/repo#12")
	if err != nil || lease1 == nil {
		t.Fatalf("acquireApprovalLease failed: lease=%+v err=%v", lease1, err)
	}
	if rec, ok := sp.approvalStatusForEntry(entryID); !ok || rec.Status != approvalStatusInFlight {
		t.Fatalf("expected in_flight status in memory, got %+v (ok=%v)", rec, ok)
	}
	var dbStatus string
	if err := sp.db.QueryRow(`SELECT status FROM approval_tokens WHERE token = ?`, actRec.Token).Scan(&dbStatus); err != nil || dbStatus != approvalStatusInFlight {
		t.Fatalf("expected in_flight in SQLite, got status=%q err=%v", dbStatus, err)
	}

	// Unresolved approval check treats in_flight as active/unresolved.
	sp.mu.Lock()
	unresolved := sp.hasUnresolvedPendingApprovalLocked(sp.now())
	// Drop memory cache to confirm SQLite reload preserves in_flight.
	sp.approvalTokens = nil
	sp.approvalLoaded = false
	sp.mu.Unlock()
	if !unresolved {
		t.Fatalf("hasUnresolvedPendingApprovalLocked must return true for in_flight token")
	}

	// 2) Concurrent validate / acquire / strict consume while in_flight all return 409 conflict.
	if err := sp.validateApprovalToken(actRec.Token, approvalActionForgeComment, "mockforge:org/repo#12"); approvalHTTPStatus(err) != http.StatusConflict || approvalErrCode(err) != "approval_in_flight" {
		t.Fatalf("validate while in_flight = (%d, %q, %v), want 409 approval_in_flight", approvalHTTPStatus(err), approvalErrCode(err), err)
	}
	if _, err := sp.acquireApprovalLease(actRec.Token, approvalActionForgeComment, "mockforge:org/repo#12"); approvalHTTPStatus(err) != http.StatusConflict || approvalErrCode(err) != "approval_in_flight" {
		t.Fatalf("second acquire while in_flight = (%d, %q, %v), want 409 approval_in_flight", approvalHTTPStatus(err), approvalErrCode(err), err)
	}
	if r, b := hub.doOwner(http.MethodPost, "/api/super/approvals/consume", map[string]any{
		"token":  actRec.Token,
		"action": approvalActionForgeComment,
		"target": "mockforge:org/repo#12",
	}); r.StatusCode != http.StatusConflict || !strings.Contains(string(b), `"code":"in_flight"`) {
		t.Fatalf("strict consume while in_flight = %d %s, want 409 in_flight", r.StatusCode, b)
	}

	// 3) Release rolls in_flight back to active in both memory and SQLite (and is idempotent).
	if err := lease1.Release(); err != nil {
		t.Fatalf("lease1.Release failed: %v", err)
	}
	if err := lease1.Release(); err != nil {
		t.Fatalf("second lease1.Release should be no-op, got: %v", err)
	}
	if rec, ok := sp.approvalStatusForEntry(entryID); !ok || rec.Status != approvalStatusActive {
		t.Fatalf("expected active after Release, got %+v", rec)
	}
	if err := sp.db.QueryRow(`SELECT status FROM approval_tokens WHERE token = ?`, actRec.Token).Scan(&dbStatus); err != nil || dbStatus != approvalStatusActive {
		t.Fatalf("expected active in SQLite after Release, got status=%q err=%v", dbStatus, err)
	}

	// 4) Re-acquire succeeds, then Commit finalizes to used even if clock passed expires_at mid-flight.
	lease2, err := sp.acquireApprovalLease(actRec.Token, approvalActionForgeComment, "mockforge:org/repo#12")
	if err != nil {
		t.Fatalf("re-acquire after Release failed: %v", err)
	}
	sp.mu.Lock()
	sp.nowFn = func() time.Time { return time.Now().Add(4 * time.Hour) }
	sp.mu.Unlock()
	defer func() {
		sp.mu.Lock()
		sp.nowFn = nil
		sp.mu.Unlock()
	}()
	if err := lease2.Commit(); err != nil {
		t.Fatalf("lease2.Commit failed: %v", err)
	}
	// Release after Commit must be a no-op and never revert used -> active.
	if err := lease2.Release(); err != nil {
		t.Fatalf("lease2.Release after Commit failed: %v", err)
	}
	if rec, ok := sp.approvalStatusForEntry(entryID); !ok || rec.Status != approvalStatusUsed || rec.UsedAt.IsZero() {
		t.Fatalf("expected used after Commit, got %+v", rec)
	}
	if err := sp.db.QueryRow(`SELECT status FROM approval_tokens WHERE token = ?`, actRec.Token).Scan(&dbStatus); err != nil || dbStatus != approvalStatusUsed {
		t.Fatalf("expected used in SQLite after Commit, got status=%q err=%v", dbStatus, err)
	}
}

func TestApprovalTwoPhaseLeaseForgeRollbackConcurrencyAndPayload(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "lease-forge")

	var (
		mu         sync.Mutex
		failNext   bool
		enterCh    chan struct{}
		releaseCh  chan struct{}
		postBodies []string
	)
	prov := &stubForgeCommenter{
		stubForgeProvider: stubForgeProvider{name: "mockforge"},
		onComment: func(target ForgeCommentTarget, body string) (ForgeCommentResult, error) {
			mu.Lock()
			ech, rch := enterCh, releaseCh
			shouldFail := failNext
			mu.Unlock()
			if ech != nil {
				select {
				case ech <- struct{}{}:
				default:
				}
			}
			if rch != nil {
				<-rch
			}
			if shouldFail {
				return ForgeCommentResult{}, errors.New("upstream 502 temporary outage")
			}
			mu.Lock()
			postBodies = append(postBodies, body)
			mu.Unlock()
			return ForgeCommentResult{Provider: "mockforge", Repo: target.Repo, Number: target.Number, CommentID: "c-ok"}, nil
		},
	}
	hub.sup.integrations.Register(newGitForgeAdapter(hub.sup, hub.sup.integrations, prov))
	en := true
	if _, err := hub.sup.integrations.Save("mockforge", SaveRequest{
		Enabled: &en,
		Config:  json.RawMessage(`{"handle_mode":"advise"}`),
	}); err != nil {
		t.Fatalf("enable mockforge: %v", err)
	}

	// 1) Action+target default card: network error rolls token back to active, concurrent caller gets 409 in_flight.
	entry1, _ := createReplyApprovalCard(t, hub, map[string]any{
		"text":            "Post PR #10 comment?",
		"options":         []string{"Post", "Cancel"},
		"approval_action": approvalActionForgeComment,
		"approval_target": "mockforge:org/app#10",
	})
	tok1 := activateReplyApprovalCard(t, hub, entry1, "Post").Token

	mu.Lock()
	failNext = true
	enterCh = make(chan struct{}, 1)
	releaseCh = make(chan struct{})
	mu.Unlock()

	type httpRes struct {
		code int
		body string
	}
	res1Ch := make(chan httpRes, 1)
	go func() {
		r, b := hub.doOwner(http.MethodPost, "/api/super/integrations/mockforge/comment", map[string]any{
			"thread":  "mockforge:org/app#10",
			"body":    "first attempt",
			"confirm": tok1,
		})
		res1Ch <- httpRes{code: r.StatusCode, body: string(b)}
	}()

	// Wait until goroutine 1 is inside PostComment (token MUST be in_flight).
	<-enterCh

	// Concurrent second send MUST fail immediately with 409 approval_in_flight without double-sending.
	rDup, bDup := hub.doOwner(http.MethodPost, "/api/super/integrations/mockforge/comment", map[string]any{
		"thread":  "mockforge:org/app#10",
		"body":    "concurrent duplicate",
		"confirm": tok1,
	})
	if rDup.StatusCode != http.StatusConflict || !strings.Contains(string(bDup), `"code":"approval_in_flight"`) {
		t.Fatalf("concurrent forge comment expected 409 approval_in_flight, got %d %s", rDup.StatusCode, bDup)
	}

	// Release goroutine 1 to fail -> token MUST roll back to active!
	close(releaseCh)
	res1 := <-res1Ch
	if res1.code == http.StatusOK {
		t.Fatalf("expected failed first attempt, got 200 %s", res1.body)
	}
	if rec, _ := hub.sup.approvalStatusForEntry(entry1); rec.Status != approvalStatusActive {
		t.Fatalf("failed forge comment must roll back token to active, got %+v", rec)
	}

	// Retry with the SAME token after outage clears -> succeeds (200) and marks used!
	mu.Lock()
	failNext = false
	enterCh = nil
	releaseCh = nil
	mu.Unlock()
	rRetry, bRetry := hub.doOwner(http.MethodPost, "/api/super/integrations/mockforge/comment", map[string]any{
		"thread":  "mockforge:org/app#10",
		"body":    "retry after outage",
		"confirm": tok1,
	})
	if rRetry.StatusCode != http.StatusOK {
		t.Fatalf("retry with rolled-back token expected 200, got %d %s", rRetry.StatusCode, bRetry)
	}
	if rec, _ := hub.sup.approvalStatusForEntry(entry1); rec.Status != approvalStatusUsed {
		t.Fatalf("expected used after successful retry, got %+v", rec)
	}
	if rReplay, bReplay := hub.doOwner(http.MethodPost, "/api/super/integrations/mockforge/comment", map[string]any{
		"thread":  "mockforge:org/app#10",
		"body":    "replay",
		"confirm": tok1,
	}); rReplay.StatusCode != http.StatusForbidden || !strings.Contains(string(bReplay), `"code":"approval_used"`) {
		t.Fatalf("replay expected 403 approval_used, got %d %s", rReplay.StatusCode, bReplay)
	}

	// 2) Explicit approval_payload_sha256 enforces byte-level verification without burning on mismatch.
	approvedBody := "Verified PR #10 LGTM"
	entrySHA, _ := createReplyApprovalCard(t, hub, map[string]any{
		"text":                    "Approve exact comment?",
		"options":                 []string{"Post", "Cancel"},
		"approval_action":         approvalActionForgeComment,
		"approval_target":         "mockforge:org/app#10",
		"approval_payload_sha256": sha256HexString(approvedBody),
	})
	tokSHA := activateReplyApprovalCard(t, hub, entrySHA, "Post").Token

	if rBad, bBad := hub.doOwner(http.MethodPost, "/api/super/integrations/mockforge/comment", map[string]any{
		"thread":  "mockforge:org/app#10",
		"body":    "Tampered body",
		"confirm": tokSHA,
	}); rBad.StatusCode != http.StatusForbidden || !strings.Contains(string(bBad), `"code":"approval_payload_mismatch"`) {
		t.Fatalf("tampered payload expected 403 approval_payload_mismatch, got %d %s", rBad.StatusCode, bBad)
	}
	if rec, _ := hub.sup.approvalStatusForEntry(entrySHA); rec.Status != approvalStatusActive {
		t.Fatalf("payload mismatch must preserve active token, got %+v", rec)
	}
	if rGood, bGood := hub.doOwner(http.MethodPost, "/api/super/integrations/mockforge/comment", map[string]any{
		"thread":  "mockforge:org/app#10",
		"body":    approvedBody,
		"confirm": tokSHA,
	}); rGood.StatusCode != http.StatusOK {
		t.Fatalf("exact payload match expected 200, got %d %s", rGood.StatusCode, bGood)
	}
	if rec, _ := hub.sup.approvalStatusForEntry(entrySHA); rec.Status != approvalStatusUsed {
		t.Fatalf("expected used after exact payload post, got %+v", rec)
	}

	mu.Lock()
	gotPosts := append([]string(nil), postBodies...)
	mu.Unlock()
	if len(gotPosts) != 2 || gotPosts[0] != "retry after outage" || gotPosts[1] != approvedBody {
		t.Fatalf("unexpected posted comments: %v", gotPosts)
	}
}

func TestApprovalTwoPhaseLeaseFeishuRollbackConcurrency(t *testing.T) {
	t.Run("feishu_reply_rollback_and_in_flight_guard", func(t *testing.T) {
		t.Setenv(autoApproveFeishuChatsEnv, "")

		var (
			mu         sync.Mutex
			failAPI    = true
			enterCh    = make(chan struct{}, 1)
			releaseCh  = make(chan struct{})
			replyCalls atomic.Int32
		)
		feishuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
				_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t-test-token","expire":7200}`))
			case strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/") && strings.HasSuffix(r.URL.Path, "/reply"):
				replyCalls.Add(1)
				mu.Lock()
				ech, rch, shouldFail := enterCh, releaseCh, failAPI
				mu.Unlock()
				if ech != nil {
					select {
					case ech <- struct{}{}:
					default:
					}
				}
				if rch != nil {
					<-rch
				}
				if shouldFail {
					_, _ = w.Write([]byte(`{"code":99991400,"msg":"transient feishu rate limit"}`))
					return
				}
				_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"message_id":"om_sent_ok"}}`))
			default:
				_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
			}
		}))
		defer feishuSrv.Close()

		dir := t.TempDir()
		s := &Server{token: "tok-feishu-lease", home: dir}
		sp, err := newSuper(s, dir)
		if err != nil {
			t.Fatalf("newSuper: %v", err)
		}
		defer func() {
			sp.feishuOnboard.Close()
			_ = sp.db.Close()
		}()
		s.sup = sp
		sp.feishu.baseURLOverride = feishuSrv.URL
		sp.feishu.httpClient = feishuSrv.Client()
		cfgJSON, _ := json.Marshal(FeishuConfig{
			Region:          "cn",
			AppID:           "cli_test_02",
			AllowOpenIDs:    []string{"ou_owner_test"},
			FeedbackChatIDs: []string{"oc_fb_1"},
		})
		en := true
		if _, err := sp.integrations.Save(feishuKind, SaveRequest{
			Enabled: &en,
			Config:  cfgJSON,
			Secrets: map[string]string{"app_id": "cli_test_02", "app_secret": "sec_test_2"},
		}); err != nil {
			t.Fatalf("save feishu: %v", err)
		}
		sp.feishu.mu.Lock()
		sp.feishu.activeCfg = parseFeishuConfig(cfgJSON)
		sp.feishu.mu.Unlock()

		mux := http.NewServeMux()
		s.superRoutes(mux)

		// Issue & activate scoped token for oc_fb_1:om_in_1.
		e, _ := sp.ReplyWithTopic(mainThread, "Feishu draft", "", []string{"Send", "Cancel"}, false, nil, SourceMeta{}, false, "")
		sp.mu.Lock()
		rec := sp.findApprovalByEntryLocked(e.ID)
		rec.Action = approvalActionFeishuReply
		rec.Target = "oc_fb_1:om_in_1"
		_ = sp.persistApprovalTokenLocked(rec)
		tok, ok := sp.activateApprovalOnPickLocked(e.ID, "Send", "t_pick_fs", sp.now())
		sp.mu.Unlock()
		if !ok || tok == "" {
			t.Fatalf("failed to activate feishu approval token")
		}

		// Launch request 1 -> blocks inside mock Feishu API (token is in_flight).
		res1Ch := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			rec1 := httptest.NewRecorder()
			mux.ServeHTTP(rec1, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply",
				`{"chat_id":"oc_fb_1","reply_to_message_id":"om_in_1","text":"已处理","confirm":"`+tok+`"}`, s.token))
			res1Ch <- rec1
		}()
		<-enterCh

		// Concurrent duplicate MUST get 409 approval_in_flight without hitting Feishu API.
		recDup := httptest.NewRecorder()
		mux.ServeHTTP(recDup, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply",
			`{"chat_id":"oc_fb_1","reply_to_message_id":"om_in_1","text":"已处理","confirm":"`+tok+`"}`, s.token))
		if recDup.Code != http.StatusConflict || !strings.Contains(recDup.Body.String(), `"code":"approval_in_flight"`) {
			t.Fatalf("concurrent feishu reply = %d %s, want 409 approval_in_flight", recDup.Code, recDup.Body.String())
		}

		// Release request 1 with Feishu API failure -> 502 and token rolls back to active!
		close(releaseCh)
		rec1 := <-res1Ch
		if rec1.Code != http.StatusBadGateway {
			t.Fatalf("failed feishu reply = %d %s, want 502", rec1.Code, rec1.Body.String())
		}
		if st, _ := sp.approvalStatusForEntry(e.ID); st.Status != approvalStatusActive {
			t.Fatalf("failed feishu reply must roll back token to active, got %+v", st)
		}

		// Retry after Feishu recovers -> 200 OK and token becomes used!
		mu.Lock()
		failAPI = false
		enterCh = nil
		releaseCh = nil
		mu.Unlock()
		recOK := httptest.NewRecorder()
		mux.ServeHTTP(recOK, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply",
			`{"chat_id":"oc_fb_1","reply_to_message_id":"om_in_1","text":"已处理","confirm":"`+tok+`"}`, s.token))
		if recOK.Code != http.StatusOK {
			t.Fatalf("retry feishu reply = %d %s, want 200", recOK.Code, recOK.Body.String())
		}
		if st, _ := sp.approvalStatusForEntry(e.ID); st.Status != approvalStatusUsed {
			t.Fatalf("expected used after successful feishu retry, got %+v", st)
		}
		if replyCalls.Load() != 2 {
			t.Fatalf("expected exactly 2 Feishu HTTP calls (1 failed + 1 succeeded, 0 concurrent dup), got %d", replyCalls.Load())
		}
	})

	// (Upstream's peer_send leg is not ported: Calico has no Peer.)
	t.Run("plugin_action_target_consume", func(t *testing.T) {
		t.Parallel()
		hub := newTestAPIHub(t, "lease-plugin")

		// Plugin action+target default (no payload_sha256) vs explicit payload_sha256.
		entryPlugDefault, _ := createReplyApprovalCard(t, hub, map[string]any{
			"text":            "Approve plugin default send?",
			"options":         []string{"Approve", "Cancel"},
			"approval_action": "plugin:mailer:send",
			"approval_target": "user@example.com",
		})
		tokPlugDefault := activateReplyApprovalCard(t, hub, entryPlugDefault, "Approve").Token
		if r, b := hub.doOwner(http.MethodPost, "/api/super/approvals/consume", map[string]any{
			"token":  tokPlugDefault,
			"action": "plugin:mailer:send",
			"target": "user@example.com",
		}); r.StatusCode != http.StatusOK || !strings.Contains(string(b), `"ok":true`) {
			t.Fatalf("plugin default action+target consume = %d %s, want 200", r.StatusCode, b)
		}
	})
}

func TestShowTimerBatchAndWithScreen(t *testing.T) {
	t.Parallel()
	localSock, localCalls := startMockPaneReadSocket(t, "show-batch", "TAIL LINE 1\nTAIL LINE 2")

	root := t.TempDir()
	db, err := openDB(filepath.Join(root, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := loadState(db, root)
	if err != nil {
		t.Fatal(err)
	}
	herdr := newHerdr(localSock, "hub-box", root)
	srv := &Server{
		herdr: herdr,
		token: "tok-show-v0416",
		home:  root,
		web:   fstest.MapFS{"index.html": {Data: []byte("ok")}, "app.js": {Data: []byte("")}, "app.css": {Data: []byte("")}},
	}
	sp := &Super{
		s:    srv,
		db:   db,
		dir:  root,
		st:   st,
		subs: map[chan struct{}]bool{},
	}
	srv.sup = sp
	srv.auths = newAuth(db, srv.token)

	base := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	lastRun := base.Add(-24 * time.Hour)
	sp.mu.Lock()
	sp.st.Workers["wk-live"] = &Worker{
		Name: "wk-live", Kind: "codex", Cwd: root, Status: workerStatusWorking,
		PaneID: "w1:p1", Thread: mainThread, Task: "Run tests", CreatedAt: base,
	}
	sp.st.Workers["wk-ended"] = &Worker{
		Name: "wk-ended", Kind: "claude", Cwd: root, Status: workerStatusGone,
		Ended: true, EndedAt: base, Thread: mainThread, Task: "Done task", CreatedAt: base,
	}
	entry := sp.addEntryLocked("calico", mainThread, "Summary entry body", "", "")
	sp.st.Timers = append(sp.st.Timers,
		&Timer{
			ID: "m1", Spec: "daily 09:00", Thread: mainThread, Target: "", Topic: "Daily Check",
			Owner: "router", Text: "Check build pipeline and report blockers",
			NextRun: base.Add(24 * time.Hour), LastRun: &lastRun, Enabled: true, FireCount: 3,
			Runs: []TimerRun{
				{TriggerID: "t99", FiredAt: lastRun, Status: timerRunStatusReplied, EntryID: entry.ID, Summary: "All green"},
			},
		},
		&Timer{
			ID: "m2", Spec: "in 10m", Thread: mainThread, Text: "One-shot reminder",
			NextRun: base, Enabled: false,
		},
	)
	sp.st.BuiltinTimers[routineMorningBrief] = &Timer{
		ID: builtinTimerID(routineMorningBrief), Builtin: true, Kind: routineMorningBrief,
		Spec: "weekdays 09:00", Thread: mainThread, Text: "Morning brief",
		NextRun: base.Add(24 * time.Hour), Enabled: true, LastOutcome: "replied",
	}
	sp.mu.Unlock()

	handler := srv.Routes()
	doGET := func(path, bearer string) *http.Response {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Result()
	}

	// 1) show m1, #m1, m2, builtin:morning_brief
	resM1 := doGET("/api/super/show/m1", srv.token)
	bM1, _ := io.ReadAll(resM1.Body)
	if resM1.StatusCode != http.StatusOK {
		t.Fatalf("show m1 status=%d body=%s", resM1.StatusCode, bM1)
	}
	for _, want := range []string{
		"timer m1 (enabled)",
		"spec: daily 09:00  target: router  thread: chat:main",
		"topic: Daily Check",
		"fire_count: 3",
		"Check build pipeline and report blockers",
		"recent runs:",
		"trigger=t99 entry=" + entry.ID,
		"All green",
	} {
		if !strings.Contains(string(bM1), want) {
			t.Fatalf("show m1 missing %q:\n%s", want, bM1)
		}
	}
	resHashM1 := doGET("/api/super/show/%23m1", srv.token)
	if resHashM1.StatusCode != http.StatusOK {
		t.Fatalf("show #m1 status=%d, want 200", resHashM1.StatusCode)
	}
	resM2 := doGET("/api/super/show/m2", srv.token)
	bM2, _ := io.ReadAll(resM2.Body)
	if resM2.StatusCode != http.StatusOK || !strings.Contains(string(bM2), "timer m2 (disabled)") {
		t.Fatalf("show m2 = %d %s", resM2.StatusCode, bM2)
	}
	resBuiltin := doGET("/api/super/show/builtin%3Amorning_brief", srv.token)
	bBuiltin, _ := io.ReadAll(resBuiltin.Body)
	if resBuiltin.StatusCode != http.StatusOK || !strings.Contains(string(bBuiltin), "timer builtin:morning_brief (enabled)") {
		t.Fatalf("show builtin:morning_brief = %d %s", resBuiltin.StatusCode, bBuiltin)
	}

	// 2) --with-screen on live worker, ended worker, non-worker, and non-owner machine guard.
	resWS := doGET("/api/super/show/wk-live?with_screen=1", srv.token)
	bWS, _ := io.ReadAll(resWS.Body)
	if resWS.StatusCode != http.StatusOK ||
		!strings.Contains(string(bWS), "worker wk-live (codex)") ||
		!strings.Contains(string(bWS), "screen (visible, 40 lines):\nTAIL LINE 1\nTAIL LINE 2\n") {
		t.Fatalf("show --with-screen wk-live = %d:\n%s", resWS.StatusCode, bWS)
	}
	calls := localCalls()
	if len(calls) != 1 || calls[0].Source != "visible" || calls[0].Lines != defaultShowWithScreenLines {
		t.Fatalf("with_screen default pane.read = %+v, want visible/%d", calls, defaultShowWithScreenLines)
	}

	resWSCustom := doGET("/api/super/show/wk-live?with_screen=1&source=recent-unwrapped&lines=15", srv.token)
	bWSCustom, _ := io.ReadAll(resWSCustom.Body)
	if resWSCustom.StatusCode != http.StatusOK || !strings.Contains(string(bWSCustom), "screen (recent_unwrapped, 15 lines):") {
		t.Fatalf("show --with-screen custom = %d:\n%s", resWSCustom.StatusCode, bWSCustom)
	}

	resWSEnded := doGET("/api/super/show/wk-ended?with_screen=1", srv.token)
	bWSEnded, _ := io.ReadAll(resWSEnded.Body)
	if resWSEnded.StatusCode != http.StatusOK || !strings.Contains(string(bWSEnded), "worker wk-ended") || !strings.Contains(string(bWSEnded), "screen: unavailable") {
		t.Fatalf("show --with-screen ended worker = %d:\n%s", resWSEnded.StatusCode, bWSEnded)
	}

	resWSEntry := doGET("/api/super/show/"+entry.ID+"?with_screen=1", srv.token)
	bWSEntry, _ := io.ReadAll(resWSEntry.Body)
	if resWSEntry.StatusCode != http.StatusOK || !strings.Contains(string(bWSEntry), "Summary entry body") || strings.Contains(string(bWSEntry), "screen:") {
		t.Fatalf("show --with-screen entry = %d:\n%s", resWSEntry.StatusCode, bWSEntry)
	}

	// Paired machine node cannot use ?with_screen=1 (owner_required).
	code, _ := srv.auths.newCode("machine")
	_, machineTok, err := srv.auths.redeem(code, "machine", "node-1", "linux")
	if err != nil {
		t.Fatal(err)
	}
	resNode := doGET("/api/super/show/wk-live?with_screen=1", machineTok)
	bNode, _ := io.ReadAll(resNode.Body)
	if resNode.StatusCode != http.StatusForbidden || !strings.Contains(string(bNode), `"code":"owner_required"`) {
		t.Fatalf("machine node with_screen = %d %s, want 403 owner_required", resNode.StatusCode, bNode)
	}

	// 3) CLI parseShowTargets & runShowCLI multi-ID + --with-screen + partial failure.
	if _, err := parseShowTargets([]string{"--screen", "--with-screen", "wk-live"}, io.Discard); err == nil {
		t.Fatalf("expected mutual-exclusion error for --screen + --with-screen")
	}
	reqs, err := parseShowTargets([]string{"wk-live", entry.ID, "m1", "--with-screen", "--lines", "25"}, io.Discard)
	if err != nil || len(reqs) != 3 {
		t.Fatalf("parseShowTargets multi = (%+v, %v)", reqs, err)
	}
	if reqs[0].Path != "/api/super/show/wk-live?lines=25&with_screen=1" || reqs[2].Path != "/api/super/show/m1?lines=25&with_screen=1" {
		t.Fatalf("unexpected multi show paths: %+v", reqs)
	}

	apiCall := func(method, path string, body any) ([]byte, error) {
		r := doGET(path, srv.token)
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode >= 300 {
			return nil, errors.New(strings.TrimSpace(string(b)))
		}
		return b, nil
	}

	var multiOut, multiErr bytes.Buffer
	if err := runShowCLI([]string{"--with-screen", "wk-live", entry.ID, "m1"}, apiCall, &multiOut, &multiErr); err != nil {
		t.Fatalf("runShowCLI multi failed: %v", err)
	}
	gotMulti := multiOut.String()
	idxW := strings.Index(gotMulti, "=== wk-live ===\n")
	idxE := strings.Index(gotMulti, "=== "+entry.ID+" ===\n")
	idxM := strings.Index(gotMulti, "=== m1 ===\n")
	if idxW < 0 || idxE <= idxW || idxM <= idxE {
		t.Fatalf("multi show output missing ordered headers:\n%s", gotMulti)
	}
	if !strings.Contains(gotMulti, "TAIL LINE 1") || !strings.Contains(gotMulti, "timer m1 (enabled)") {
		t.Fatalf("multi show missing screen or timer details:\n%s", gotMulti)
	}

	// Partial failure still renders successful items and reports failed ID.
	var partOut, partErr bytes.Buffer
	err = runShowCLI([]string{"wk-live", "does-not-exist", "m1"}, apiCall, &partOut, &partErr)
	if err == nil || !strings.Contains(err.Error(), "1 of 3") || !strings.Contains(err.Error(), "does-not-exist") {
		t.Fatalf("partial failure err = %v, want 1 of 3 with missing ID", err)
	}
	if !strings.Contains(partOut.String(), "=== wk-live ===") || !strings.Contains(partOut.String(), "=== does-not-exist ===\nerror:") || !strings.Contains(partOut.String(), "=== m1 ===") {
		t.Fatalf("partial failure stdout missing sections:\n%s", partOut.String())
	}
}

func TestBatchStopCLIConcurrencyAndAPI(t *testing.T) {
	t.Parallel()

	// 1) parseStopTargets deduplicates preserving order and supports --force anywhere.
	ws, force, err := parseStopTargets([]string{"wk-1", "wk-2", "wk-1", "--force", "wk-3"}, io.Discard)
	if err != nil || !force || strings.Join(ws, ",") != "wk-1,wk-2,wk-3" {
		t.Fatalf("parseStopTargets = (%v, %v, %v)", ws, force, err)
	}
	bMulti, err := parseStop([]string{"wk-a", "wk-b", "--force"})
	if err != nil || bMulti["force"] != true {
		t.Fatalf("parseStop multi = (%v, %v)", bMulti, err)
	}

	// 2) runStopCLI executes multi-worker stops concurrently and reports per-worker results in order.
	var inFlight, maxInFlight atomic.Int32
	arrived := make(chan struct{}, 3)
	gate := make(chan struct{})
	mockCall := func(method, path string, body any) ([]byte, error) {
		if method != http.MethodPost || path != "/api/super/stop" {
			return nil, errors.New("unexpected route")
		}
		m, _ := body.(map[string]any)
		w, _ := m["worker"].(string)
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		arrived <- struct{}{}
		<-gate
		inFlight.Add(-1)
		if w == "wk-bad" {
			return nil, errors.New("unknown worker wk-bad")
		}
		return []byte(`{"ok":true}`), nil
	}
	go func() {
		// Wait until all 3 goroutines are simultaneously in flight, proving concurrency!
		for i := 0; i < 3; i++ {
			<-arrived
		}
		close(gate)
	}()

	var out, errOut bytes.Buffer
	err = runStopCLI([]string{"--force", "wk-1", "wk-bad", "wk-2"}, mockCall, &out, &errOut)
	if maxInFlight.Load() < 3 {
		t.Fatalf("expected all 3 workers stopped concurrently, maxInFlight=%d", maxInFlight.Load())
	}
	if err == nil || !strings.Contains(err.Error(), "1 of 3") || !strings.Contains(err.Error(), "wk-bad") {
		t.Fatalf("partial batch stop err = %v", err)
	}
	var parsed struct {
		OK      bool     `json:"ok"`
		Stopped []string `json:"stopped"`
		Failed  []string `json:"failed"`
	}
	if jerr := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &parsed); jerr != nil {
		t.Fatalf("decode batch stop stdout: %v raw=%s", jerr, out.String())
	}
	if parsed.OK || strings.Join(parsed.Stopped, ",") != "wk-1,wk-2" || strings.Join(parsed.Failed, ",") != "wk-bad" {
		t.Fatalf("unexpected batch stop summary: %+v", parsed)
	}

	// 3) Server POST /api/super/stop with {"workers": [...]} stops multiple workers concurrently.
	hub := newTestAPIHub(t, "stop-batch-api")
	hub.sup.mu.Lock()
	hub.sup.st.Workers["w-a"] = &Worker{Name: "w-a", Kind: "claude", Status: workerStatusIdle, Thread: mainThread, Ended: true, Stopped: true}
	hub.sup.st.Workers["w-b"] = &Worker{Name: "w-b", Kind: "codex", Status: workerStatusIdle, Thread: mainThread, Ended: true, Stopped: true}
	hub.sup.mu.Unlock()

	rAll, bAll := hub.doOwner(http.MethodPost, "/api/super/stop", map[string]any{
		"workers": []string{"w-a", "w-b"},
		"force":   true,
	})
	if rAll.StatusCode != http.StatusOK || !strings.Contains(string(bAll), `"ok":true`) {
		t.Fatalf("batch superStop all ok = %d %s", rAll.StatusCode, bAll)
	}
	rPart, bPart := hub.doOwner(http.MethodPost, "/api/super/stop", map[string]any{
		"workers": []string{"w-a", "w-missing"},
		"force":   true,
	})
	if rPart.StatusCode != http.StatusMultiStatus || !strings.Contains(string(bPart), `"ok":false`) || !strings.Contains(string(bPart), `"w-missing"`) {
		t.Fatalf("batch superStop partial = %d %s, want 207", rPart.StatusCode, bPart)
	}
}

func TestCLIShellTrapsHelpExitZeroAndRouterDocAlignment(t *testing.T) {
	t.Parallel()

	// 1) timer / feishu / forge / show / stop --help must return nil (Exit 0) without calling Hub.
	noHub := func(method, path string, body any) ([]byte, error) {
		t.Fatalf("unexpected Hub call during --help: %s %s", method, path)
		return nil, nil
	}
	for _, helpArg := range []string{"--help", "-h", "help"} {
		var out, errOut bytes.Buffer
		if err := runTimerCLI([]string{helpArg}, noHub, &out, &errOut); err != nil || !strings.Contains(out.String(), "usage: calico timer") {
			t.Fatalf("timer %s: err=%v out=%q", helpArg, err, out.String())
		}
		out.Reset()
		if err := runFeishuCLI([]string{helpArg}, nil, true, noHub, &out, &errOut); err != nil || !strings.Contains(out.String(), "usage: calico feishu") {
			t.Fatalf("feishu %s: err=%v out=%q", helpArg, err, out.String())
		}
		out.Reset()
		if err := runForgeCLI([]string{helpArg}, nil, true, noHub, &out, &errOut); err != nil || !strings.Contains(out.String(), "usage: calico forge") {
			t.Fatalf("forge %s: err=%v out=%q", helpArg, err, out.String())
		}
	}
	// Subcommand --help also returns nil (Exit 0).
	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"timer ls --help", func() error { return runTimerCLI([]string{"ls", "--help"}, noHub, io.Discard, io.Discard) }},
		{"timer rm --help", func() error { return runTimerCLI([]string{"rm", "--help"}, noHub, io.Discard, io.Discard) }},
		{"timer run --help", func() error { return runTimerCLI([]string{"run", "--help"}, noHub, io.Discard, io.Discard) }},
		{"feishu reply --help", func() error {
			return runFeishuCLI([]string{"reply", "--help"}, nil, true, noHub, io.Discard, io.Discard)
		}},
		{"forge comment --help", func() error {
			return runForgeCLI([]string{"comment", "--help"}, nil, true, noHub, io.Discard, io.Discard)
		}},
		{"show --help", func() error { return runShowCLI([]string{"--help"}, noHub, io.Discard, io.Discard) }},
		{"stop --help", func() error { return runStopCLI([]string{"--help"}, noHub, io.Discard, io.Discard) }},
	} {
		if err := tc.run(); err != nil && !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("%s returned error: %v", tc.name, err)
		}
	}

	// 2) super_delivery.go timer prompt emits shell-safe `--re t123` (never bare `--re #t123`).
	trig := &Trigger{
		ID:     "t456",
		Source: "timer",
		Thread: mainThread,
		From:   "timer",
		Ref:    "m1",
		Text:   "Scheduled check",
		At:     time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC),
	}
	delivered := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{trig})
	if !strings.Contains(delivered, "`--re t456`") || strings.Contains(delivered, "--re #t456") {
		t.Fatalf("timer deliver prompt must use shell-safe --re t456 without bare #:\n%s", delivered)
	}

	// 3) Outbound Feishu & Forge prompt templates avoid double-quoted positional examples.
	fsPrompt := formatFeishuGroupFeedbackWithOptions("calico", "Alice", "oc_1", "om_1", "bug", "", false)
	if !strings.Contains(fsPrompt, "--confirm=<approval_token> - <<'EOF'") {
		t.Fatalf("feishu prompt should recommend single-quoted heredoc:\n%s", fsPrompt)
	}
	fgPrompt := formatForgeAdviseGuardrail("只读调研建议", "github:org/repo#1", "calico")
	if !strings.Contains(fgPrompt, "--confirm=<approval_token> - <<'EOF'") {
		t.Fatalf("forge prompt should recommend single-quoted heredoc:\n%s", fgPrompt)
	}

	// 4) ROUTER.md aligns plugin:<id>:<verb>, action+target default, optional payload_sha256,
	//    multi show/--with-screen/m<id>, batch stop, and stays <= 4864 bytes with no double-quoted backtick traps.
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "/usr/local/bin/calico"
	sp.mu.Lock()
	sp.st.Settings.WorkerKind = "codex"
	sp.st.Settings.WorkerCwd = sp.s.home
	sp.st.Settings.WorkerMachine = "macbook"
	sp.st.Settings.WorkerModel = "o4-mini"
	sp.st.Settings.WorkerEffort = "high"
	sp.mu.Unlock()
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	rb, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	checkRouterDocBudget(t, rb)
	doc := string(rb)
	for _, want := range []string{
		"feishu_reply|forge_comment|plugin:<id>:<verb>",
		"`action+target`",
		"`payload_sha256`",
		"`approval consume`",
		"`stop W...`",
		"`show ID`",
		"`--with-screen`",
		"`m<id>`",
		"- <<'EOF'",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ROUTER.md missing %q:\n%s", want, doc)
		}
	}
	// Ensure ROUTER.md has no double-quoted shell trap inside CLI inline-code snippets
	// (e.g., no backtick or $ inside "..." within a command example, and spawn uses heredoc).
	if strings.Contains(doc, `"brief"`) {
		t.Fatalf("ROUTER.md spawn example must use single-quoted heredoc instead of double-quoted \"brief\":\n%s", doc)
	}
	inlineCodeRe := regexp.MustCompile("`[^`\n]+`")
	quotedArgRe := regexp.MustCompile(`"[^"\n]+"`)
	for _, span := range inlineCodeRe.FindAllString(doc, -1) {
		for _, q := range quotedArgRe.FindAllString(span, -1) {
			if strings.ContainsAny(q, "`$") {
				t.Fatalf("ROUTER.md CLI snippet %s contains shell-expanding double-quoted arg %s", span, q)
			}
		}
	}
}

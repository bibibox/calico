package calico

import (
	"context"
	"strings"
	"testing"
	"time"
)

func waitForRouterPrompts(t *testing.T, mock *workerErrMockHerdr, want int, timeout time.Duration) []struct{ target, text string } {
	t.Helper()
	deadline := time.Now().Add(timeout * busyMachine)
	for time.Now().Before(deadline) {
		mock.mu.Lock()
		got := append([]struct{ target, text string }(nil), mock.prompts...)
		mock.mu.Unlock()
		if len(got) >= want {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	mock.mu.Lock()
	got := append([]struct{ target, text string }(nil), mock.prompts...)
	mock.mu.Unlock()
	t.Fatalf("timed out waiting for %d router prompts, got %d: %+v", want, len(got), got)
	return nil
}

func waitForRouterRetryIdle(t *testing.T, sp *Super, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout * busyMachine)
	for time.Now().Before(deadline) {
		sp.mu.Lock()
		retrying := sp.routerRetrying
		sp.mu.Unlock()
		if !retrying {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for routerRetrying to clear")
}

func TestRouterErrorClassification(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		msg  string
		want routerErrorClass
	}{
		{
			name: "cortex step status canceled executor error",
			msg:  "⚠ agent executor error: expected pending tool step at index 14, got status CORTEX_STEP_STATUS_CANCELED",
			want: routerErrQuickTransient,
		},
		{
			name: "executor step index 503 must not be mistaken for HTTP 503",
			msg:  "⚠ agent executor error: expected pending tool step at index 503, got status CORTEX_STEP_STATUS_CANCELED",
			want: routerErrQuickTransient,
		},
		{
			name: "executor step index 429 must not be mistaken for HTTP 429",
			msg:  "agent executor error: expected pending tool step at index 429, got status CORTEX_STEP_STATUS_CANCELED",
			want: routerErrQuickTransient,
		},
		{
			name: "grpc canceled error",
			msg:  "⚠ rpc error: code = Canceled desc = context canceled",
			want: routerErrQuickTransient,
		},
		{
			name: "stream aborted error",
			msg:  "⚠ Error: stream aborted (ERR_ABORTED)",
			want: routerErrQuickTransient,
		},
		{
			name: "chinese canceled error",
			msg:  "⚠ 请求已取消",
			want: routerErrQuickTransient,
		},
		{
			name: "upstream 503 stays slow backoff",
			msg:  "API Error: 503 Service Unavailable",
			want: routerErrServerTransient,
		},
		{
			name: "upstream 529 overloaded stays slow backoff",
			msg:  "⎿  API Error: 529 overloaded",
			want: routerErrServerTransient,
		},
		{
			name: "upstream 429 rate limit stays slow backoff",
			msg:  "HTTP 429 Too Many Requests, retry-after: 30",
			want: routerErrServerTransient,
		},
		{
			name: "context deadline exceeded stays slow backoff",
			msg:  "⚠ Error: context deadline exceeded",
			want: routerErrServerTransient,
		},
		{
			name: "upstream 503 mentioning canceled stays slow backoff",
			msg:  "API Error: 503 Service Unavailable: request canceled by upstream",
			want: routerErrServerTransient,
		},
		{
			name: "401 unauthorized is permanent",
			msg:  "API Error: 401 Unauthorized: token expired",
			want: routerErrPermanent,
		},
		{
			name: "401 mentioning canceled stays permanent",
			msg:  "401 Unauthorized: request canceled",
			want: routerErrPermanent,
		},
		{
			name: "invalid api key is permanent",
			msg:  "⚠ Error: invalid api key",
			want: routerErrPermanent,
		},
		{
			name: "invalid model is permanent",
			msg:  `⚠ Error: invalid model "missing-model"`,
			want: routerErrPermanent,
		},
		{
			name: "context length exceeded is permanent",
			msg:  "API Error: 400 invalid_request_error: maximum context length exceeded",
			want: routerErrPermanent,
		},
		{
			name: "region unsupported gets single short silent retry",
			msg:  "⚠ Error: region is not supported for this account",
			want: routerErrRegionTransient,
		},
		{
			name: "FAILED_PRECONDITION user location not supported gets single short silent retry",
			msg:  `API Error: 400 {"error":{"code":400,"message":"User location is not supported for the API use.","status":"FAILED_PRECONDITION"}}`,
			want: routerErrRegionTransient,
		},
		{
			name: "generic FAILED_PRECONDITION without region stays permanent",
			msg:  "⚠ FAILED_PRECONDITION: request precondition not met",
			want: routerErrPermanent,
		},
		{
			name: "chinese login expired is permanent",
			msg:  "⚠ 登录已失效，请重新登录",
			want: routerErrPermanent,
		},
		{
			name: "account verification required single-line is permanent",
			msg:  "Verification required. Please complete verification in your browser to continue.",
			want: routerErrPermanent,
		},
		{
			name: "account verification required multi-line is permanent",
			msg:  "Verification Required\nVerify account: https://accounts.google.com/signin/continue?sarp=1",
			want: routerErrPermanent,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := classifyRouterTurnError(tc.msg); got != tc.want {
				t.Fatalf("classifyRouterTurnError(%q) = %v, want %v", tc.msg, got, tc.want)
			}
		})
	}

	// Bare agent executor error line (even without leading ⚠) is captured by routerScreenError.
	screen := strings.Join([]string{
		"Reply with `calico reply`.",
		"agent executor error: expected pending tool step at index 19,",
		"got status CORTEX_STEP_STATUS_CANCELED",
		"",
		"❯ ",
	}, "\n")
	got := routerScreenError(screen)
	if !strings.Contains(got, "expected pending tool step") || !strings.Contains(got, "CORTEX_STEP_STATUS_CANCELED") {
		t.Fatalf("routerScreenError missed bare executor error: %q", got)
	}
	if classifyRouterTurnError(got) != routerErrQuickTransient {
		t.Fatalf("classified %q as %v, want quick transient", got, classifyRouterTurnError(got))
	}
}

func TestRouterRetryQuickTransientShortBackoffAndSilentSelfHeal(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("default schedule uses 2s quick retry vs 20s server backoff with zero chat noise", func(t *testing.T) {
		t.Parallel()

		cancelScreen := strings.Join([]string{
			"Reply with `calico reply`.",
			"⚠ agent executor error: expected pending tool step at index 14, got status CORTEX_STEP_STATUS_CANCELED",
			"",
			"❯ ",
		}, "\n")
		srvQuick, spQuick, _, _ := newQuotaFallbackTestEnv(t, cancelScreen)
		t.Cleanup(spQuick.cancelRouterRetry)
		spQuick.mu.Lock()
		spQuick.routerAskedAt = time.Now().Add(-10 * time.Second)
		spQuick.routerAskedChat = true
		spQuick.dirty = false
		spQuick.notifyBuf = nil
		spQuick.mu.Unlock()

		beforeQuick := time.Now()
		spQuick.routerSettled(ctx, "w1:p1")

		spQuick.mu.Lock()
		qRetries := spQuick.routerRetries
		qRetrying := spQuick.routerRetrying
		qNext := spQuick.routerRetryNextAt
		qEntries := len(spQuick.st.Entries)
		qDirty := spQuick.dirty
		qNotify := len(spQuick.notifyBuf)
		qErr := spQuick.routerErr
		spQuick.mu.Unlock()

		if qRetries != 1 || !qRetrying || qErr != nil {
			t.Fatalf("quick transient state: retries=%d retrying=%v err=%+v, want 1/true/nil", qRetries, qRetrying, qErr)
		}
		qDelay := qNext.Sub(beforeQuick)
		if qDelay < 1500*time.Millisecond || qDelay > 5500*time.Millisecond {
			t.Fatalf("quick transient retry delay = %v, want ~2s (within 2s-5s short window)", qDelay)
		}
		if qEntries != 0 || qDirty || qNotify != 0 {
			t.Fatalf("first transient retry must be silent: entries=%d dirty=%v notify=%d", qEntries, qDirty, qNotify)
		}

		// Ephemeral status bar reflects retrying on human chat turns without persisting entries.
		viewChat := srvQuick.superState(ctx)
		if viewChat.Router.Status != "working" || viewChat.Router.TurnKind != "chat" || viewChat.Router.Activity != routerActivityRetrying {
			t.Fatalf("chat retrying view = status:%q turn_kind:%q activity:%q, want working/chat/retrying",
				viewChat.Router.Status, viewChat.Router.TurnKind, viewChat.Router.Activity)
		}

		// Background turn retrying must stay calm (no chat micro-status banner).
		spQuick.mu.Lock()
		spQuick.routerRetryWasChat = false
		spQuick.mu.Unlock()
		viewBg := srvQuick.superState(ctx)
		if viewBg.Router.Status != "working" || viewBg.Router.TurnKind != "background" || viewBg.Router.Activity != "" {
			t.Fatalf("background retrying view = status:%q turn_kind:%q activity:%q, want working/background/empty",
				viewBg.Router.Status, viewBg.Router.TurnKind, viewBg.Router.Activity)
		}

		// Contrast with upstream 503 outage: keeps 20s slow backoff, still silent in chat:main.
		screen503 := "Reply with `calico reply`.\nAPI Error: 503 Service Unavailable\n❯ \n"
		_, spSlow, _, _ := newQuotaFallbackTestEnv(t, screen503)
		t.Cleanup(spSlow.cancelRouterRetry)
		spSlow.mu.Lock()
		spSlow.routerAskedAt = time.Now().Add(-10 * time.Second)
		spSlow.mu.Unlock()

		beforeSlow := time.Now()
		spSlow.routerSettled(ctx, "w1:p1")

		spSlow.mu.Lock()
		sDelay := spSlow.routerRetryNextAt.Sub(beforeSlow)
		sEntries := len(spSlow.st.Entries)
		spSlow.mu.Unlock()

		if sDelay < 18*time.Second || sDelay > 23*time.Second {
			t.Fatalf("503 server backoff delay = %v, want ~20s", sDelay)
		}
		if sEntries != 0 {
			t.Fatalf("503 first retry must not persist raw error noise, got %d entries", sEntries)
		}
	})

	t.Run("end-to-end silent self-heal fires clean prompt and leaves zero noise entries", func(t *testing.T) {
		t.Parallel()
		cancelScreen := strings.Join([]string{
			"Reply with `calico reply`.",
			"⚠ agent executor error: expected pending tool step at index 8, got status CORTEX_STEP_STATUS_CANCELED",
			"❯ ",
		}, "\n")
		_, sp, mock, _ := newQuotaFallbackTestEnv(t, cancelScreen)
		t.Cleanup(sp.cancelRouterRetry)
		sp.routerQuickRetryWaits = []time.Duration{20 * time.Millisecond, 40 * time.Millisecond}

		sp.mu.Lock()
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.routerAskedChat = true
		sp.mu.Unlock()

		sp.routerSettled(ctx, "w1:p1")

		prompts := waitForRouterPrompts(t, mock, 1, 2*time.Second)
		if !strings.HasPrefix(prompts[0].text, routerRetryMark) {
			t.Fatalf("retry prompt missing anchor: %q", prompts[0].text)
		}
		if strings.Contains(prompts[0].text, "CORTEX_STEP_STATUS_CANCELED") || strings.Contains(prompts[0].text, "agent executor error") {
			t.Fatalf("retry prompt must not echo raw CLI error text: %q", prompts[0].text)
		}

		// Retry preserves chat turn ownership and clears retrying flag once delivered.
		sp.mu.Lock()
		askedAfter := sp.routerAskedAt
		askedChat := sp.routerAskedChat
		retryingAfter := sp.routerRetrying
		sp.mu.Unlock()
		if askedAfter.IsZero() || !askedChat || retryingAfter {
			t.Fatalf("post-retry state: askedZero=%v askedChat=%v retrying=%v, want false/true/false", askedAfter.IsZero(), askedChat, retryingAfter)
		}

		// Router recovers and replies normally: zero error/retry noise lines ever persisted.
		mock.setPane(routerName, "idle", "Reply with `calico reply`.\n● Done.\n❯ \n")
		sp.Reply(mainThread, "已经查完，结果正常。", "", nil)

		sp.mu.Lock()
		retries := sp.routerRetries
		rErr := sp.routerErr
		entries := append([]*Entry(nil), sp.st.Entries...)
		sp.mu.Unlock()

		if retries != 0 || rErr != nil {
			t.Fatalf("after recovery: retries=%d err=%+v, want 0/nil", retries, rErr)
		}
		if len(entries) != 1 || entries[0].Role != "calico" || entries[0].Text != "已经查完，结果正常。" {
			t.Fatalf("expected only Calico's real reply with zero retry noise, got %+v", entries)
		}
	})
}

func TestRouterRetryConsecutiveFailuresEmitSingleHumanReadableNotice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("quick transient exhausted after 2 silent retries emits 1 clean human notice", func(t *testing.T) {
		t.Parallel()
		cancelScreen := strings.Join([]string{
			"Reply with `calico reply`.",
			"⚠ agent executor error: expected pending tool step at index 42, got status CORTEX_STEP_STATUS_CANCELED",
			"❯ ",
		}, "\n")
		_, sp, mock, _ := newQuotaFallbackTestEnv(t, cancelScreen)
		t.Cleanup(sp.cancelRouterRetry)
		sp.routerQuickRetryWaits = []time.Duration{15 * time.Millisecond, 25 * time.Millisecond}

		// Attempt 1 fails -> silent retry #1.
		sp.mu.Lock()
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()
		sp.routerSettled(ctx, "w1:p1")
		waitForRouterPrompts(t, mock, 1, 2*time.Second)
		waitForRouterRetryIdle(t, sp, 2*time.Second)

		sp.mu.Lock()
		if len(sp.st.Entries) != 0 || sp.routerRetries != 1 {
			sp.mu.Unlock()
			t.Fatalf("after failure #1: entries=%d retries=%d, want 0/1", len(sp.st.Entries), sp.routerRetries)
		}
		// Simulate retry #1 finishing 10s later with the same executor error -> silent retry #2.
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()
		sp.routerSettled(ctx, "w1:p1")
		waitForRouterPrompts(t, mock, 2, 2*time.Second)
		waitForRouterRetryIdle(t, sp, 2*time.Second)

		sp.mu.Lock()
		if len(sp.st.Entries) != 0 || sp.routerRetries != 2 {
			sp.mu.Unlock()
			t.Fatalf("after failure #2: entries=%d retries=%d, want 0/2", len(sp.st.Entries), sp.routerRetries)
		}
		// Simulate retry #2 ALSO failing -> retries exhausted -> 1 clean human-readable notice.
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()
		sp.routerSettled(ctx, "w1:p1")

		sp.mu.Lock()
		entries := append([]*Entry(nil), sp.st.Entries...)
		retries := sp.routerRetries
		retrying := sp.routerRetrying
		rErr := sp.routerErr
		sp.mu.Unlock()

		if retries != 0 || retrying {
			t.Fatalf("after exhaustion: retries=%d retrying=%v, want 0/false", retries, retrying)
		}
		if len(entries) != 1 {
			t.Fatalf("expected exactly 1 notice entry after consecutive failures, got %d: %+v", len(entries), entries)
		}
		e := entries[0]
		if e.Role != "event" || e.Ref != routerName || e.Tone != "error" {
			t.Fatalf("notice metadata = role:%q ref:%q tone:%q, want event/%s/error", e.Role, e.Ref, e.Tone, routerName)
		}
		if !strings.Contains(e.Text, "执行中断") || !strings.Contains(e.Text, "自动重试 2 次") {
			t.Fatalf("expected concise human-readable notice, got %q", e.Text)
		}
		for _, leaked := range []string{"CORTEX_STEP_STATUS_CANCELED", "expected pending tool step", "agent executor error", "⚠", "index 42"} {
			if strings.Contains(e.Text, leaked) {
				t.Fatalf("main chat notice leaked raw internal error %q: %q", leaked, e.Text)
			}
		}
		if rErr == nil || rErr.Retries != 2 || !strings.Contains(rErr.Detail, "CORTEX_STEP_STATUS_CANCELED") {
			t.Fatalf("routerErr diagnostic view = %+v, want retries=2 and raw detail preserved", rErr)
		}

		// Duplicate consecutive exhaustion within 10 minutes must not spam a second row.
		sp.mu.Lock()
		sp.routerRetries = 2
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()
		sp.routerSettled(ctx, "w1:p1")

		sp.mu.Lock()
		afterDup := len(sp.st.Entries)
		sp.mu.Unlock()
		if afterDup != 1 {
			t.Fatalf("duplicate notice within 10m should be deduplicated, got %d entries", afterDup)
		}
	})

	t.Run("server 503 exhausted after 3 silent retries emits 1 clean notice without raw HTTP dump", func(t *testing.T) {
		t.Parallel()
		screen503 := "Reply with `calico reply`.\nAPI Error: 503 Service Unavailable\n❯ \n"
		_, sp, mock, _ := newQuotaFallbackTestEnv(t, screen503)
		t.Cleanup(sp.cancelRouterRetry)
		sp.routerRetryWaits = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond, 10 * time.Millisecond}

		for attempt := 1; attempt <= 3; attempt++ {
			sp.mu.Lock()
			sp.routerAskedAt = time.Now().Add(-10 * time.Second)
			sp.mu.Unlock()
			sp.routerSettled(ctx, "w1:p1")
			waitForRouterPrompts(t, mock, attempt, 2*time.Second)
			waitForRouterRetryIdle(t, sp, 2*time.Second)

			sp.mu.Lock()
			nEntries := len(sp.st.Entries)
			sp.mu.Unlock()
			if nEntries != 0 {
				t.Fatalf("retry #%d must stay silent, got %d entries", attempt, nEntries)
			}
		}

		// Final failure after 3 retries.
		sp.mu.Lock()
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.mu.Unlock()
		sp.routerSettled(ctx, "w1:p1")

		sp.mu.Lock()
		entries := append([]*Entry(nil), sp.st.Entries...)
		rErr := sp.routerErr
		sp.mu.Unlock()

		if len(entries) != 1 {
			t.Fatalf("expected 1 notice after 3 failed retries, got %d: %+v", len(entries), entries)
		}
		if !strings.Contains(entries[0].Text, "模型服务异常") || !strings.Contains(entries[0].Text, "自动重试 3 次") {
			t.Fatalf("unexpected 503 exhausted copy: %q", entries[0].Text)
		}
		for _, leaked := range []string{"API Error", "503", "Service Unavailable"} {
			if strings.Contains(entries[0].Text, leaked) {
				t.Fatalf("503 notice leaked raw string %q: %q", leaked, entries[0].Text)
			}
		}
		if rErr == nil || rErr.Retries != 3 {
			t.Fatalf("routerErr = %+v, want retries=3", rErr)
		}
	})
}

func TestRouterErrorPermanentSkipsRetriesWithPlainNotice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cases := []struct {
		name               string
		screenLine         string
		wantContain        string
		wantCode           string
		forbid             []string
		contextCooldownHit bool
	}{
		{
			name:        "auth 401 skips retries",
			screenLine:  "API Error: 401 Unauthorized: token expired",
			wantContain: "登录态或鉴权失效",
			wantCode:    "auth",
			forbid:      []string{"401", "Unauthorized", "token expired", "API Error"},
		},
		{
			name:        "invalid model skips retries",
			screenLine:  `⚠ Error: invalid model "nonexistent-v9"`,
			wantContain: "模型不可用",
			wantCode:    "unknown",
			forbid:      []string{"invalid model", "nonexistent-v9", "⚠"},
		},
		{
			name:               "context length exceeded during cold-switch cooldown skips retries",
			screenLine:         "API Error: 400 invalid_request_error: context length exceeded",
			wantContain:        "上下文超出模型限制",
			wantCode:           "unknown",
			forbid:             []string{"400", "invalid_request_error", "context length exceeded"},
			contextCooldownHit: true,
		},
		{
			name:               "Claude Code's full context is no quota error",
			screenLine:         "⎿  Context limit reached · /compact to continue",
			wantContain:        "上下文超出模型限制",
			wantCode:           "unknown",
			forbid:             []string{"Context limit", "/compact", "额度"},
			contextCooldownHit: true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			screen := "Reply with `calico reply`.\n" + tc.screenLine + "\n❯ \n"
			_, sp, mock, _ := newQuotaFallbackTestEnv(t, screen)
			t.Cleanup(sp.cancelRouterRetry)

			sp.mu.Lock()
			sp.routerAskedAt = time.Now().Add(-10 * time.Second)
			if tc.contextCooldownHit {
				sp.routerLastContextColdSwitchAt = time.Now()
			}
			sp.mu.Unlock()

			sp.routerSettled(ctx, "w1:p1")

			sp.mu.Lock()
			retries := sp.routerRetries
			retrying := sp.routerRetrying
			entries := append([]*Entry(nil), sp.st.Entries...)
			rErr := sp.routerErr
			sp.mu.Unlock()

			mock.mu.Lock()
			promptCount := len(mock.prompts)
			mock.mu.Unlock()

			if retries != 0 || retrying || promptCount != 0 {
				t.Fatalf("permanent error must skip retries: retries=%d retrying=%v prompts=%d", retries, retrying, promptCount)
			}
			if len(entries) != 1 || entries[0].Tone != "error" || entries[0].Ref != routerName {
				t.Fatalf("expected 1 router error entry, got %+v", entries)
			}
			if !strings.Contains(entries[0].Text, tc.wantContain) {
				t.Fatalf("entry text = %q, want substring %q", entries[0].Text, tc.wantContain)
			}
			for _, bad := range tc.forbid {
				if strings.Contains(entries[0].Text, bad) {
					t.Fatalf("permanent notice leaked raw string %q: %q", bad, entries[0].Text)
				}
			}
			if rErr == nil || rErr.Code != tc.wantCode || rErr.Retries != 0 {
				t.Fatalf("routerErr = %+v, want code=%q retries=0", rErr, tc.wantCode)
			}
		})
	}
}

func TestRouterRetryCancelledOnNewHumanMessageAndHoldsBackgroundTriggers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cancelScreen := "Reply with `calico reply`.\n⚠ agent executor error: expected pending tool step at index 3, got status CORTEX_STEP_STATUS_CANCELED\n❯ \n"
	_, sp, mock, _ := newQuotaFallbackTestEnv(t, cancelScreen)
	t.Cleanup(sp.cancelRouterRetry)
	sp.routerQuickRetryWaits = []time.Duration{time.Hour}

	// Trigger silent retry wait.
	sp.mu.Lock()
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.mu.Unlock()
	sp.routerSettled(ctx, "w1:p1")
	sp.mu.Lock()
	gen, wasChat, timer := sp.routerRetryGen, sp.routerRetryWasChat, sp.routerRetryTimer
	sp.mu.Unlock()
	if timer == nil {
		t.Fatal("transient error did not schedule a Router retry")
	}

	// Queue a background trigger while retrying -> tick must hold it during backoff.
	bgTrig := sp.Ingest("timer", mainThread, "tm1", "routine check", "", routerName, "")
	sp.tick(ctx)
	sp.mu.Lock()
	bgStatus := bgTrig.Status
	sp.mu.Unlock()
	if bgStatus != "queued" {
		t.Fatalf("background trigger must wait during router retry backoff, got status=%q", bgStatus)
	}

	// Human sends a fresh message -> delivered immediately and cancels pending retry timer.
	humanTrig := sp.Ingest("chat", mainThread, "you", "直接看这个报错", "", routerName, "")
	sp.tick(ctx)

	sp.mu.Lock()
	hStatus := humanTrig.Status
	retryingAfterHuman := sp.routerRetrying
	sp.mu.Unlock()
	if hStatus != "delivered" || retryingAfterHuman {
		t.Fatalf("human message must deliver immediately and cancel retry: status=%q retrying=%v", hStatus, retryingAfterHuman)
	}

	if timer.Stop() {
		t.Fatal("the human delivery left the old retry timer armed")
	}
	// Exercise the stale callback even if it was dispatched before cancellation.
	sp.runRouterRetry(gen, wasChat)
	mock.mu.Lock()
	prompts := append([]struct{ target, text string }(nil), mock.prompts...)
	mock.mu.Unlock()
	for _, p := range prompts {
		if strings.Contains(p.text, routerRetryMark) {
			t.Fatalf("cancelled retry timer still fired stale retry prompt: %+v", prompts)
		}
	}
}

func TestRouterRetryAndErrorNoticeI18nContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

assert.ok(appSrc.includes('retrying: { key: "calico.banner.act.retrying"'), "app.js must map retrying activity");

const win = {
  navigator: { language: "en-US", languages: ["en-US"] },
  localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  document: { documentElement: { lang: "", dataset: {}, setAttribute() {}, getAttribute: () => null }, querySelectorAll: () => [], querySelector: () => null, getElementById: () => null },
  addEventListener() {},
  dispatchEvent() {},
  console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error,
};
win.window = win;
win.globalThis = win;
vm.runInNewContext(i18nSrc, win, { filename: "web/i18n.js" });

const I = win.CalicoI18n;
assert.strictEqual(I.D.zh["calico.banner.act.retrying"], "{name} 正在重试…");
assert.strictEqual(I.D.en["calico.banner.act.retrying"], "{name} is retrying…");

const samples = [
  ["Calico 刚才连续遇到执行中断，自动重试 2 次后仍未恢复；可以再发一次消息，或在 自动化 → 设置 里换一个引擎", "2 automatic retries"],
  ["Calico 触发了模型频率限制，自动重试 3 次后仍未恢复；可以稍后再试，或在 自动化 → 设置 里换一个引擎", "rate limit"],
  ["Calico 连接模型服务超时或网络异常，自动重试 3 次后仍未恢复；请检查网络或代理后再试", "network or proxy"],
  ["Calico 刚才遇到模型服务异常，自动重试 3 次后仍未恢复；可以稍后再试，或在 自动化 → 设置 里换一个引擎", "model service error"],
  ["Calico 当前引擎登录态或鉴权失效，请重新登录后再试，或在 自动化 → 设置 里更换引擎", "credentials expired"],
  ["Calico 当前配置的模型不可用，请在 自动化 → 设置 里更换模型或引擎", "model is unavailable"],
  ["Calico 当前会话上下文超出模型限制，可以发起交接或重启会话后再试", "context exceeded"],
  ["当前网络出口落在了该引擎不支持的地区（常见为代理节点波动），自动重试 1 次后仍未恢复；可点击下方「重试」或「切换其他引擎」（排队消息不会丢）", "unsupported by this engine"],
  ["Calico 上次的会话意外中断，未能恢复", "could not be resumed"],
  ["Calico 上次的会话意外中断，未能恢复，点此翻看中断前的对话", "before the interruption"],
];
for (const [zh, wantEn] of samples) {
  const en = I.localizeEventText(zh, "en");
  assert.ok(en.includes(wantEn), "expected English translation to include " + wantEn + ", got: " + en);
  assert.strictEqual(I.localizeEventText(zh, "zh"), zh, "zh text must stay unchanged");
}

// A nickname follows only known hub templates; params and ordinary text keep "Calico".
I.setAssistantName("小可能");
const nick = (s) => I.localizeEventText(s, "zh");
for (const [zh] of samples) {
  if (zh.startsWith("Calico ")) assert.strictEqual(nick(zh), "小可能" + zh.slice("Calico ".length));
}
assert.strictEqual(nick("Calico 投递消息后连续 3 次未被终端消费，已将消息放回队列等待重投；可以在终端里检查 Calico 会话，或在 自动化 → 设置 里重启/切换引擎"),
  "小可能投递消息后连续 3 次未被终端消费，已将消息放回队列等待重投；可以在终端里检查小可能会话，或在 自动化 → 设置 里重启/切换引擎");
assert.strictEqual(nick("Calico 启动失败：Calico binary missing"), "小可能启动失败：Calico binary missing");
assert.strictEqual(nick("Calico 醒了。整理记忆：Calico 当前版本 v2.0"), "小可能醒了。整理记忆：Calico 当前版本 v2.0");
for (const s of ["Calico 当前版本 v2.0", "Calico 刚才的 PR", "Calicocontext menu", "Calico context menu", "Calico 醒了吗"]) {
  assert.strictEqual(nick(s), s, "ordinary text must stay literal: " + s);
}
assert.ok(I.localizeEventText(samples[0][0], "en").startsWith("小可能 hit repeated"));
I.setAssistantName("");
assert.strictEqual(nick(samples[0][0]), samples[0][0]);

// Region-400 plain-language notice card & onboarding fail card bilingual parity.
for (const key of [
  "calico.head.regionBlocked",
  "calico.regionNotice.title",
  "calico.regionNotice.step",
  "calico.regionNotice.retry",
  "calico.regionNotice.retryBusy",
  "calico.regionNotice.retryDone",
  "calico.regionNotice.switchEngine",
  "calico.onb.failBadge.region",
  "calico.onb.failTitle.region",
  "calico.onb.failHuman.region",
  "calico.onb.hint.region",
]) {
  assert.ok(I.D.zh[key], "missing zh key: " + key);
  assert.ok(I.D.en[key], "missing en key: " + key);
}
assert.ok(I.D.zh["calico.regionNotice.title"].includes("当前网络出口落在了该引擎不支持的地区（常见为代理节点波动）"));
assert.ok(appSrc.includes("function renderRouterOutageNotice("));
`
	out, err := runNodeTest(t, "../..", script)
	if err != nil {
		t.Fatalf("node i18n contract failed: %v\n%s", err, out)
	}
}

func TestRouterRegion400SilentRetryFallbackAndCardUI(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	if len(routerRegionRetryWait) != 1 || routerRegionRetryWait[0] < 2*time.Second || routerRegionRetryWait[0] > 3*time.Second {
		t.Fatalf("routerRegionRetryWait = %v, want single 2-3s delay", routerRegionRetryWait)
	}

	regionScreen := strings.Join([]string{
		"Reply with `calico reply`.",
		`API Error: 400 {"error":{"code":400,"message":"User location is not supported for the API use.","status":"FAILED_PRECONDITION"}}`,
		"❯ ",
	}, "\n")

	t.Run("first hit retries once silently after 2-3s; persistent failure preserves triggers and sets code=region", func(t *testing.T) {
		t.Parallel()
		_, sp, mock, _ := newQuotaFallbackTestEnv(t, regionScreen)
		t.Cleanup(sp.cancelRouterRetry)

		// Default schedule check: 1st hit schedules 2.5s silent retry with zero chat entries.
		trig := sp.Ingest("chat", mainThread, "you", "帮我查一下今天的构建", "", routerName, "e-user-1")
		sp.mu.Lock()
		trig.Status = "delivered"
		trig.Targets = nil
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{trig.ID}
		sp.dirty = false
		sp.mu.Unlock()

		before := time.Now()
		sp.routerSettled(ctx, "w1:p1")

		sp.mu.Lock()
		retries1 := sp.routerRetries
		retrying1 := sp.routerRetrying
		next1 := sp.routerRetryNextAt
		entries1 := len(sp.st.Entries)
		err1 := sp.routerErr
		sp.mu.Unlock()

		if retries1 != 1 || !retrying1 || err1 != nil || entries1 != 0 {
			t.Fatalf("1st region hit state: retries=%d retrying=%v err=%+v entries=%d, want 1/true/nil/0", retries1, retrying1, err1, entries1)
		}
		delay := next1.Sub(before)
		if delay < 2*time.Second || delay > 3500*time.Millisecond {
			t.Fatalf("1st region retry delay = %v, want ~2.5s", delay)
		}

		// Simulate the single short retry firing and hitting region 400 again -> surfaces plain-language card + preserves triggers.
		sp.cancelRouterRetry()
		sp.mu.Lock()
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.routerAskedChat = true
		sp.routerRetries = 1
		sp.routerTurnTriggers = []string{trig.ID}
		sp.mu.Unlock()

		sp.routerSettled(ctx, "w1:p1")

		sp.mu.Lock()
		rErr := sp.routerErr
		entries := append([]*Entry(nil), sp.st.Entries...)
		blocked := append([]string(nil), sp.routerBlockedTriggersLocked()...)
		sp.mu.Unlock()

		if rErr == nil || rErr.Code != "region" || rErr.Retries != 1 {
			t.Fatalf("after exhausted region retry: routerErr = %+v, want code=region retries=1", rErr)
		}
		if len(entries) != 1 || !strings.Contains(entries[0].Text, "当前网络出口落在了该引擎不支持的地区（常见为代理节点波动）") {
			t.Fatalf("unexpected region notice entry: %+v", entries)
		}
		if len(blocked) != 1 || blocked[0] != trig.ID {
			t.Fatalf("blocked triggers = %v, want [%s] preserved for retry/switch", blocked, trig.ID)
		}
		_ = mock
	})

	t.Run("node VM renders plain-language region notice card with retry and switch buttons", func(t *testing.T) {
		t.Parallel()
		requireNode(t)
		script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

function makeClassList() {
  const set = new Set();
  return { add: (...cs) => cs.forEach((c) => c && set.add(c)), remove: (...cs) => cs.forEach((c) => set.delete(c)), toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; }, contains: (c) => set.has(c) };
}
function makeEl(id = "") {
  const attrs = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "", hidden: false, disabled: false, checked: false,
    className: "", title: "", dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    style: { setProperty() {}, getPropertyValue: () => "", removeProperty() {} }, _qs: {},
    addEventListener() {}, removeEventListener() {},
    setAttribute(k, v) { attrs.set(k, String(v)); }, getAttribute(k) { return attrs.get(k) ?? null; },
    removeAttribute(k) { attrs.delete(k); }, hasAttribute(k) { return attrs.has(k); }, toggleAttribute() {},
    closest() { return null; }, contains() { return false; },
    querySelector(sel) { if (!el._qs[sel]) el._qs[sel] = makeEl(id + ":" + sel); return el._qs[sel]; },
    querySelectorAll: () => [], focus() {}, blur() {}, click() {}, scrollIntoView() {}, after() {}, appendChild(c) { return c; }, append() {}, remove() {},
    getBoundingClientRect: () => ({ top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }),
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
const els = new Map();
const getEl = (s) => { const k = String(s || ""); if (!els.has(k)) { const e = makeEl(k); e.parentElement = makeEl(k + ":p"); els.set(k, e); } return els.get(k); };
const ls = new Map();
const doc = {
  documentElement: makeEl("html"), body: makeEl("body"), hidden: false, title: "", activeElement: null,
  querySelector: (s) => getEl(s), querySelectorAll: () => [], getElementById: (id) => getEl("#" + id),
  addEventListener() {}, removeEventListener() {}, createElement: (t) => { const e = makeEl(); e.tagName = String(t).toUpperCase(); return e; },
};
const sandbox = {
  console, setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  Promise, URL, URLSearchParams, Map, Set, WeakMap, Date, Math, JSON, RegExp, Error, Object, Array, Number, String, Boolean, Proxy,
  Intl, Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  navigator: { language: "zh-CN", languages: ["zh-CN"], platform: "Linux", userAgent: "Mozilla/5.0", maxTouchPoints: 0, clipboard: { writeText: async () => {}, readText: async () => "" } },
  localStorage: { getItem: (k) => (ls.has(k) ? ls.get(k) : null), setItem: (k, v) => ls.set(k, String(v)), removeItem: (k) => ls.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  location: { hash: "#/calico", href: "http://127.0.0.1:7788/#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "" },
  history: { state: null, replaceState() {}, pushState() {}, back() {} },
  fetch: async () => {
    const obj = { ok: true, agents: [], shells: [], machines: [], router: { status: "idle", alive: true }, workers: [], entries: [], pending: [], models: [], efforts: [] };
    return { ok: true, status: 200, headers: { get: () => null }, text: async () => JSON.stringify(obj), json: async () => obj };
  },
  document: doc,
  crypto: { randomUUID: () => "region-test-uuid" },
  CustomEvent: class CustomEvent { constructor(t, i) { this.type = t; this.detail = i?.detail; } },
  Event: class Event { constructor(t) { this.type = t; } },
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
  performance: { now: () => Date.now() },
  CSS: { escape: (s) => String(s), supports: () => true },
  ResizeObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: { permission: "denied" },
};
sandbox.window = sandbox; sandbox.self = sandbox; sandbox.globalThis = sandbox;
const vmCtx = vm.createContext(sandbox);
vm.runInContext(i18nSrc, vmCtx);
const instrumented = appSrc.replace(
  /\n\}\)\(\);\s*$/,
  "\n  globalThis.__regionTest = { renderRouterOutageNotice, routerOutageError, routerOutageHead, chpHeadState, resolveSuperBusy, appendSuperTailItems, onbRenderFail, onb, setSup: (s) => { sup = normSup(s); } };\n})();\n"
);
vm.runInContext(instrumented, vmCtx);
const T = sandbox.__regionTest;
const I18N = sandbox.CalicoI18n;

// Router remains alive/idle after a 400 region failure: card must still render!
const liveRegionRouter = {
  alive: true,
  status: "idle",
  kind: "antigravity",
  error: {
    code: "region",
    kind: "antigravity",
    detail: "FAILED_PRECONDITION: User location is not supported for the API use.",
    retries: 1,
    at: "2026-12-05T14:00:00Z",
  },
};

I18N.setLang("zh");
T.setSup({ router: liveRegionRouter, entries: [{ id: "e1", role: "user", text: "你好", at: "2026-12-05T14:00:00Z" }], workers: [] });
const zhCard = T.renderRouterOutageNotice(liveRegionRouter);
assert.ok(zhCard.includes("router-region-note"), "zh region card class");
assert.ok(zhCard.includes("当前网络出口落在了该引擎不支持的地区（常见为代理节点波动）"), "zh plain-language region title");
assert.ok(zhCard.includes('data-act="region-retry"') && zhCard.includes(">重试<"), "zh retry action");
assert.ok(zhCard.includes('data-act="open-engine-pop"') && zhCard.includes("切换其他引擎"), "zh switch engine action");
assert.strictEqual(T.chpHeadState(liveRegionRouter).human, "地区受限");
assert.strictEqual(T.resolveSuperBusy(liveRegionRouter, [{ id: "e1", role: "user", text: "你好" }], { immediate: true }), null);

I18N.setLang("en");
const enCard = T.renderRouterOutageNotice(liveRegionRouter);
assert.ok(enCard.includes("unsupported by this engine") && enCard.includes("proxy node drift"), "en plain-language region title");
assert.ok(enCard.includes('data-act="region-retry"') && enCard.includes(">Retry<"), "en retry action");
assert.ok(enCard.includes('data-act="open-engine-pop"') && enCard.includes("Switch engine"), "en switch engine action");
assert.strictEqual(T.chpHeadState(liveRegionRouter).human, "Region restricted");

// Its network gone, all retries spent: the same calm card in place of the raw errors above it, until it works again.
I18N.setLang("zh");
const offline = { ...liveRegionRouter, error: { ...liveRegionRouter.error, code: "network", detail: "Post https://x: dial tcp: i/o timeout" } };
const netCard = T.renderRouterOutageNotice(offline);
assert.ok(netCard.includes("网络连接中断，自动重试后仍未恢复") && netCard.includes(">重试连接<") && !netCard.includes("dial tcp"));
assert.strictEqual(T.chpHeadState(offline).human, "网络异常");
assert.strictEqual(T.routerOutageHead(offline).human, "网络异常");
assert.strictEqual(T.routerOutageHead({ status: "asleep", error: { code: "auth" } }).human, "底层引擎待登录");
assert.strictEqual(T.resolveSuperBusy(offline, [{ id: "e1", role: "user", text: "你好" }], { immediate: true }), null);
const row = (key, tone, ref) => ({ key, role: "event", tone, ref });
const tail = (r) => {
  const items = [row("a", "error", "calico"), row("b", "error", "w1"), row("c", "error", "calico"), row("d", "error", "calico")];
  T.appendSuperTailItems(items, { r, allEntries: [], routerAuthErr: null, routerOutageErr: T.routerOutageError(r) });
  return items.map((it) => it.key).join();
};
assert.strictEqual(tail(offline), "a,b,__router_outage__");
assert.strictEqual(tail({ ...offline, status: "working" }), "a,b,c,d");
assert.strictEqual(tail({ alive: true, status: "idle" }), "a,b,c,d");
`
		out, err := runNodeTest(t, "../..", script)
		if err != nil {
			t.Fatalf("node region UI test failed: %v\n%s", err, out)
		}
	})
}

func TestRouterCodexRemainingLimitNoticeIsNotAnError(t *testing.T) {
	t.Parallel()
	const reply = "Reply with `calico reply`.\n• Re-read ROUTER.md; nothing else to do.\n\n"
	const footer = "\n\n› Ask Codex to do anything\n\n  gpt-5.4 · 85% left · ~/router\n"
	for _, notice := range []string{" ⚠ weekly limit: 15% left · /status", "⚠ 5h limit: 13% left · /status"} {
		if got := routerScreenError(reply + notice + footer); got != "" {
			t.Fatalf("remaining-limit notice %q read as error %q", notice, got)
		}
	}
	// Real failures on the same screen, and other ⚠ lines, are still errors.
	for _, tail := range []string{
		"■ stream error: 503 Service Unavailable",
		"■ You've hit your usage limit. Try again at 5:00 PM.",
		"⚠ stream disconnected before completion",
	} {
		if got := routerScreenError(reply + " ⚠ weekly limit: 14% left · /status\n" + tail + footer); got != tail {
			t.Fatalf("screen error with %q = %q", tail, got)
		}
	}

	_, sp, _, _ := newQuotaFallbackTestEnv(t, reply+" ⚠ weekly limit: 15% left · /status"+footer)
	t.Cleanup(sp.cancelRouterRetry)
	sp.mu.Lock()
	sp.routerAskedAt = time.Now().Add(-10 * time.Second)
	sp.mu.Unlock()
	sp.routerSettled(context.Background(), "w1:p1")
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.routerRetries != 0 || sp.routerRetrying || sp.routerErr != nil || len(sp.st.Entries) != 0 {
		t.Fatalf("quiet Codex turn retried: retries=%d retrying=%v err=%+v entries=%d", sp.routerRetries, sp.routerRetrying, sp.routerErr, len(sp.st.Entries))
	}
}

func TestRouterServerErrorKeepsUnansweredChatForEngineSwitch(t *testing.T) {
	t.Parallel()
	// One exhausted 503 turn carrying a chat message and a background ROUTER.md event.
	failTurn := func(t *testing.T, apiErr string) (*Super, *Entry, *Trigger) {
		_, sp, _, _ := newQuotaFallbackTestEnv(t, "Reply with `calico reply`.\n"+apiErr+"\n❯ \n")
		t.Cleanup(sp.cancelRouterRetry)
		sp.mu.Lock()
		user := sp.addEntryLocked("user", mainThread, "帮我查一下今天的构建", "", "")
		chat := sp.ingestLocked("chat", mainThread, "you", user.Text, "", routerName, user.ID)
		bg := sp.ingestLocked("system", mainThread, routerName, "ROUTER.md changed; re-read it.", "", routerName, "")
		chat.Status, bg.Status = "delivered", "delivered"
		sp.routerAskedAt = time.Now().Add(-10 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{chat.ID, bg.ID}
		sp.routerRetries = len(routerRetryWait)
		sp.mu.Unlock()
		sp.routerSettled(context.Background(), "w1:p1")
		return sp, user, chat
	}

	t.Run("switch requeues only the unanswered message, without a handover", func(t *testing.T) {
		t.Parallel()
		sp, user, chat := failTurn(t, "API Error: 503 Service Unavailable")
		sp.mu.Lock()
		blocked := append([]string(nil), sp.routerBlockedTriggersLocked()...)
		states, _ := sp.computeMsgStatesLocked(routerView{}, false, time.Now())
		failed := sp.routerEngineFailedLocked()
		fb := sp.routerFallbackLocked()
		sp.mu.Unlock()
		if len(blocked) != 1 || blocked[0] != chat.ID {
			t.Fatalf("blocked = %v, want only chat trigger %s", blocked, chat.ID)
		}
		if st := states[user.ID]; st.State != "missed" || st.Reason != "error" || !st.Switch {
			t.Fatalf("user message state = %+v, want missed/error with switch", st)
		}
		if !failed || fb != nil {
			t.Fatalf("engine failed=%v fallback=%+v, want failed and no automatic switch", failed, fb)
		}

		// A Hub restart loses routerErr but keeps the blocked message.
		sp.flush()
		st, err := loadState(sp.db, sp.dir)
		if err != nil {
			t.Fatal(err)
		}
		if reloaded := (&Super{db: sp.db, st: st}); !reloaded.routerEngineFailedLocked() {
			t.Fatal("blocked message lost across Hub restart")
		}

		sp.applyRouterEngineSwitch("claude", "", "", time.Now())
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if chat.Status != "queued" || len(sp.routerBlockedTriggersLocked()) != 0 {
			t.Fatalf("after switch chat=%s blocked=%v, want queued and cleared", chat.Status, sp.routerBlockedTriggersLocked())
		}
		if _, missed := sp.routerMissedEntriesLocked()[user.ID]; missed {
			t.Fatal("requeued message still marked missed")
		}
	})

	t.Run("manual resend is not replayed by a later switch", func(t *testing.T) {
		t.Parallel()
		sp, user, chat := failTurn(t, "API Error: 503 Service Unavailable")
		resent, _, _, err := sp.ResendEntry(user.ID)
		if err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		sp.recordBlockedTriggersLocked([]string{chat.ID}) // settle raced the resend
		sp.mu.Unlock()
		sp.applyRouterEngineSwitch("claude", "", "", time.Now())
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if chat.Status != "delivered" || sp.findTriggerLocked(resent).Status != "queued" {
			t.Fatalf("original=%s resent=%s, want only the resend queued", chat.Status, sp.findTriggerLocked(resent).Status)
		}
	})

	t.Run("permanent error is not blocked for replay", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := failTurn(t, "API Error: 400 invalid_request_error")
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if blocked := sp.routerBlockedTriggersLocked(); len(blocked) != 0 {
			t.Fatalf("blocked = %v, want none for a permanent error", blocked)
		}
	})
}

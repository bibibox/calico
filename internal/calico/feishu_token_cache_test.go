package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFeishuTokenCacheTTLAndInvalidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	cache := newFeishuTokenCache()
	cache.nowFn = func() time.Time { return now }

	keyA := "tenant_access_token:app_secret:cli_app_a:hash_a:"
	keyB := "tenant_access_token:app_secret:cli_app_b:hash_b:"

	if err := cache.Set(ctx, keyA, "t-shared", 10*time.Minute); err != nil {
		t.Fatalf("Set keyA: %v", err)
	}
	if err := cache.Set(ctx, keyB, "t-shared", 10*time.Minute); err != nil {
		t.Fatalf("Set keyB: %v", err)
	}

	// Hit before expiry.
	if got, err := cache.Get(ctx, keyA); err != nil || got != "t-shared" {
		t.Fatalf("Get before expiry = (%q, %v), want (t-shared, nil)", got, err)
	}

	// App-scoped invalidation removes only app A even when token values match.
	if !cache.InvalidateToken("cli_app_a", "t-shared") {
		t.Fatal("expected InvalidateToken(cli_app_a, t-shared) to evict")
	}
	if got, _ := cache.Get(ctx, keyA); got != "" {
		t.Fatalf("keyA after invalidate = %q, want empty", got)
	}
	if got, _ := cache.Get(ctx, keyB); got != "t-shared" {
		t.Fatalf("keyB should remain intact after app A invalidation, got %q", got)
	}

	// Compare-and-delete: a stale token invalidation must NOT clobber a refreshed value.
	if err := cache.Set(ctx, keyA, "t-fresh", 10*time.Minute); err != nil {
		t.Fatalf("Set fresh keyA: %v", err)
	}
	if cache.InvalidateToken("cli_app_a", "t-shared") {
		t.Fatal("stale invalidation should not evict refreshed token")
	}
	if got, _ := cache.Get(ctx, keyA); got != "t-fresh" {
		t.Fatalf("refreshed keyA = %q, want t-fresh", got)
	}

	// Exact TTL boundary matches larkcore localCache semantics (expireTime.After(now)).
	now = now.Add(10 * time.Minute)
	if got, _ := cache.Get(ctx, keyA); got != "" {
		t.Fatalf("Get at exact expiry = %q, want empty", got)
	}

	// Non-positive TTL or empty value clears the entry instead of caching it.
	if err := cache.Set(ctx, keyA, "t-temp", 5*time.Minute); err != nil {
		t.Fatalf("Set temp: %v", err)
	}
	if err := cache.Set(ctx, keyA, "t-temp", 0); err != nil {
		t.Fatalf("Set ttl=0: %v", err)
	}
	if got, _ := cache.Get(ctx, keyA); got != "" {
		t.Fatalf("Get after ttl=0 = %q, want empty", got)
	}

	// Non-SDK key format falls back to value-based invalidation.
	if err := cache.Set(ctx, "custom-key", "t-custom", 5*time.Minute); err != nil {
		t.Fatalf("Set custom-key: %v", err)
	}
	if !cache.InvalidateToken("cli_app_a", "t-custom") {
		t.Fatal("expected value-only fallback invalidation to evict custom-key")
	}
	if got, _ := cache.Get(ctx, "custom-key"); got != "" {
		t.Fatalf("custom-key after invalidate = %q, want empty", got)
	}

	// Clear wipes all remaining keys.
	cache.Clear()
	if got, _ := cache.Get(ctx, keyB); got != "" {
		t.Fatalf("keyB after Clear = %q, want empty", got)
	}
}

func TestFeishuTokenCacheConcurrentAccess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cache := newFeishuTokenCache()

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			appID := fmt.Sprintf("cli_conc_%d", id%4)
			key := fmt.Sprintf("tenant_access_token:app_secret:%s:hash:", appID)
			for i := 0; i < 100; i++ {
				tok := fmt.Sprintf("t-tok-%d-%d", id, i%3)
				_ = cache.Set(ctx, key, tok, time.Minute)
				_, _ = cache.Get(ctx, key)
				if i%5 == 0 {
					cache.InvalidateToken(appID, tok)
				}
				if i%31 == 0 {
					cache.Clear()
				}
			}
		}(g)
	}
	wg.Wait()
}

var feishuTokenTestSeq atomic.Int64

func uniqueFeishuTestAppID(prefix string) string {
	return fmt.Sprintf("%s_%d", prefix, feishuTokenTestSeq.Add(1))
}

type tokenRetryHarness struct {
	srv          *httptest.Server
	fa           *FeishuAdapter
	appID        string
	mu           sync.Mutex
	activeToken  string
	tokenSeq     int
	tokenFetches int
	apiCalls     int
	seenAuths    []string
	failCode     int
	failStatus   int
	alwaysReject bool
	checkPNG     bool
}

func newTokenRetryHarness(t *testing.T, appID string) *tokenRetryHarness {
	t.Helper()
	h := &tokenRetryHarness{
		appID:      appID,
		failCode:   feishuCodeTenantAccessTokenInvalid,
		failStatus: http.StatusBadRequest,
	}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			h.mu.Lock()
			h.tokenFetches++
			h.tokenSeq++
			tok := fmt.Sprintf("t-%s-%d", h.appID, h.tokenSeq)
			h.activeToken = tok
			h.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":                0,
				"msg":                 "ok",
				"tenant_access_token": tok,
				"expire":              7200,
			})
			return
		}

		auth := r.Header.Get("Authorization")
		h.mu.Lock()
		h.apiCalls++
		h.seenAuths = append(h.seenAuths, auth)
		active := h.activeToken
		failCode := h.failCode
		failStatus := h.failStatus
		alwaysReject := h.alwaysReject
		checkPNG := h.checkPNG
		callNum := h.apiCalls
		h.mu.Unlock()

		if alwaysReject || auth != "Bearer "+active {
			if failStatus > 0 {
				w.WriteHeader(failStatus)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": failCode,
				"msg":  "Invalid access token for authorization",
			})
			return
		}

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/im/v1/images":
			if checkPNG {
				f, _, err := r.FormFile("image")
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 234001, "msg": "missing image part"})
					return
				}
				defer f.Close()
				if _, err := png.Decode(f); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 234001, "msg": "invalid png: " + err.Error()})
					return
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"msg":  "ok",
				"data": map[string]any{"image_key": "img_v3_retry_ok"},
			})
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/"):
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "ok"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"msg":  "ok",
				"data": map[string]any{"message_id": "om_msg_" + strconv.Itoa(callNum)},
			})
		}
	}))
	t.Cleanup(h.srv.Close)

	fa := newFeishuAdapter(nil, nil)
	fa.baseURLOverride = h.srv.URL
	fa.httpClient = h.srv.Client()
	cfg := FeishuConfig{
		Region:       "cn",
		AppID:        appID,
		AllowOpenIDs: []string{"ou_owner_test"},
	}
	secret := "sec_token_retry_" + appID
	fa.mu.Lock()
	fa.activeCfg = cfg
	fa.activeSecret = secret
	fa.activeClient = fa.newSDKClient(appID, secret, "cn")
	fa.mu.Unlock()
	h.fa = fa
	return h
}

func (h *tokenRetryHarness) expireActiveToken(code int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.activeToken = "t-invalidated-on-server"
	if code != 0 {
		h.failCode = code
	}
}

func (h *tokenRetryHarness) counts() (tokenFetches, apiCalls int, auths []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.tokenFetches, h.apiCalls, append([]string(nil), h.seenAuths...)
}

func TestFeishuTokenRetryOnPrematureExpiry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("SendNotices recovers on 99991663 and caches refreshed token", func(t *testing.T) {
		t.Parallel()
		appID := uniqueFeishuTestAppID("cli_retry_notices_99991663")
		h := newTokenRetryHarness(t, appID)

		// 1) Initial push populates local token cache with tok-1.
		if err := h.fa.SendNotices(ctx, []notice{{text: "first push"}}, ""); err != nil {
			t.Fatalf("first SendNotices: %v", err)
		}
		toks, apis, _ := h.counts()
		if toks != 1 || apis != 1 {
			t.Fatalf("after first push: tokenFetches=%d apiCalls=%d, want (1, 1)", toks, apis)
		}

		// 2) Server invalidates tok-1 early while local TTL is still valid.
		h.expireActiveToken(feishuCodeTenantAccessTokenInvalid)
		if err := h.fa.SendNotices(ctx, []notice{{text: "second push"}}, ""); err != nil {
			t.Fatalf("second SendNotices should recover after cache eviction: %v", err)
		}
		toks, apis, auths := h.counts()
		if toks != 2 || apis != 3 {
			t.Fatalf("after recovery push: tokenFetches=%d apiCalls=%d, want (2, 3)", toks, apis)
		}
		wantTok1 := fmt.Sprintf("Bearer t-%s-1", appID)
		wantTok2 := fmt.Sprintf("Bearer t-%s-2", appID)
		if auths[1] != wantTok1 || auths[2] != wantTok2 {
			t.Fatalf("retry auth sequence = %v, want [%s, %s]", auths[1:], wantTok1, wantTok2)
		}

		// 3) Third push reuses cached tok-2 without hitting token endpoint again.
		if err := h.fa.SendNotices(ctx, []notice{{text: "third push"}}, ""); err != nil {
			t.Fatalf("third SendNotices: %v", err)
		}
		toks, apis, auths = h.counts()
		if toks != 2 || apis != 4 || auths[3] != wantTok2 {
			t.Fatalf("after third push: tokenFetches=%d apiCalls=%d lastAuth=%q", toks, apis, auths[len(auths)-1])
		}
	})

	t.Run("SyncResolved PATCH recovers on HTTP 401 + 99991663", func(t *testing.T) {
		t.Parallel()
		h := newTokenRetryHarness(t, uniqueFeishuTestAppID("cli_retry_patch_99991663"))
		h.mu.Lock()
		h.failStatus = http.StatusUnauthorized
		h.mu.Unlock()

		receipt, err := h.fa.SendReply(ctx, &Entry{ID: "e_patch_1", Text: "confirm action", Check: true}, "")
		if err != nil {
			t.Fatalf("SendReply: %v", err)
		}

		h.expireActiveToken(feishuCodeTenantAccessTokenInvalid)
		if err := h.fa.SyncResolved(ctx, receipt, "done"); err != nil {
			t.Fatalf("SyncResolved should recover on 99991663: %v", err)
		}
		toks, apis, _ := h.counts()
		if toks != 2 || apis != 3 {
			t.Fatalf("after SyncResolved recovery: tokenFetches=%d apiCalls=%d, want (2, 3)", toks, apis)
		}
	})

	for _, code := range []int{feishuCodeAppAccessTokenInvalid, feishuCodeAccessTokenInvalid} {
		code := code
		t.Run(fmt.Sprintf("SendReply recovers on SDK token error %d", code), func(t *testing.T) {
			t.Parallel()
			h := newTokenRetryHarness(t, uniqueFeishuTestAppID(fmt.Sprintf("cli_retry_code_%d", code)))

			if _, err := h.fa.SendReply(ctx, &Entry{ID: "e_warm", Text: "warm"}, ""); err != nil {
				t.Fatalf("warm SendReply: %v", err)
			}
			h.expireActiveToken(code)
			if _, err := h.fa.SendReply(ctx, &Entry{ID: "e_retry", Text: "retry"}, ""); err != nil {
				t.Fatalf("SendReply on code %d should recover: %v", code, err)
			}
			toks, apis, _ := h.counts()
			if toks != 2 || apis != 3 {
				t.Fatalf("code %d recovery: tokenFetches=%d apiCalls=%d, want (2, 3)", code, toks, apis)
			}
		})
	}

	t.Run("uploadFeishuCardImage replays full image bytes after 99991663 retry", func(t *testing.T) {
		t.Parallel()
		h := newTokenRetryHarness(t, uniqueFeishuTestAppID("cli_retry_image_99991663"))
		h.mu.Lock()
		h.checkPNG = true
		h.mu.Unlock()

		// Warm up token cache with tok-1.
		if _, err := h.fa.SendReply(ctx, &Entry{ID: "e_img_warm", Text: "warm"}, ""); err != nil {
			t.Fatalf("warm SendReply: %v", err)
		}
		imgPath := writeCardPNG(t, t.TempDir(), 42)
		h.expireActiveToken(feishuCodeTenantAccessTokenInvalid)

		key := uploadFeishuCardImage(ctx, h.fa.activeClient, imgPath)
		if key != "img_v3_retry_ok" {
			t.Fatalf("uploadFeishuCardImage = %q, want img_v3_retry_ok", key)
		}
		toks, apis, _ := h.counts()
		if toks != 2 || apis != 3 {
			t.Fatalf("image upload recovery: tokenFetches=%d apiCalls=%d, want (2, 3)", toks, apis)
		}
	})
}

func TestFeishuTokenNonTokenErrorDoesNotClearCacheOrRetry(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cases := []struct {
		name   string
		status int
		code   int
		msg    string
	}{
		{name: "permission denied 99991672", status: http.StatusForbidden, code: 99991672, msg: "no permission"},
		{name: "business rejected 230001", status: http.StatusBadRequest, code: 230001, msg: "invalid param"},
		{name: "message not found 230011", status: http.StatusNotFound, code: 230011, msg: "message not found"},
		{name: "server 500", status: http.StatusInternalServerError, code: 500, msg: "internal error"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			appID := uniqueFeishuTestAppID(fmt.Sprintf("cli_nontoken_%d", tc.code))
			var tokenFetches atomic.Int32
			var msgPosts atomic.Int32
			var failNext atomic.Bool
			var lastAuth atomic.Value

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
					n := tokenFetches.Add(1)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code":                0,
						"msg":                 "ok",
						"tenant_access_token": fmt.Sprintf("t-%s-%d", appID, n),
						"expire":              7200,
					})
					return
				}
				msgPosts.Add(1)
				lastAuth.Store(r.Header.Get("Authorization"))
				if failNext.Load() {
					w.WriteHeader(tc.status)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code": tc.code,
						"msg":  tc.msg,
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"msg":  "ok",
					"data": map[string]any{"message_id": "om_ok"},
				})
			}))
			defer srv.Close()

			fa := newFeishuAdapter(nil, nil)
			fa.baseURLOverride = srv.URL
			fa.httpClient = srv.Client()
			secret := "sec_" + appID
			fa.mu.Lock()
			fa.activeCfg = FeishuConfig{Region: "cn", AppID: appID, AllowOpenIDs: []string{"ou_owner_test"}}
			fa.activeSecret = secret
			fa.activeClient = fa.newSDKClient(appID, secret, "cn")
			fa.mu.Unlock()

			// 1) Warm up token cache.
			if _, err := fa.SendReply(ctx, &Entry{ID: "e_warm", Text: "warm"}, ""); err != nil {
				t.Fatalf("warm SendReply: %v", err)
			}
			if tokenFetches.Load() != 1 || msgPosts.Load() != 1 {
				t.Fatalf("warm counts = (%d, %d), want (1, 1)", tokenFetches.Load(), msgPosts.Load())
			}

			// 2) Return non-token error: must NOT retry and must NOT clear cache.
			failNext.Store(true)
			_, err := fa.SendReply(ctx, &Entry{ID: "e_fail", Text: "fail"}, "")
			if err == nil {
				t.Fatalf("expected error for code %d, got nil", tc.code)
			}
			if tokenFetches.Load() != 1 {
				t.Fatalf("non-token error %d evicted cache: tokenFetches=%d, want 1", tc.code, tokenFetches.Load())
			}
			if msgPosts.Load() != 2 {
				t.Fatalf("non-token error %d retried unexpectedly: msgPosts=%d, want 2", tc.code, msgPosts.Load())
			}

			// 3) Next successful call must still reuse the cached first token.
			failNext.Store(false)
			if _, err := fa.SendReply(ctx, &Entry{ID: "e_after", Text: "after"}, ""); err != nil {
				t.Fatalf("post-error SendReply: %v", err)
			}
			if tokenFetches.Load() != 1 {
				t.Fatalf("token cache should remain warm after non-token error: tokenFetches=%d, want 1", tokenFetches.Load())
			}
			if got, _ := lastAuth.Load().(string); got != fmt.Sprintf("Bearer t-%s-1", appID) {
				t.Fatalf("post-error auth = %q, want cached first token", got)
			}
		})
	}
}

func TestFeishuTokenRetryStillFailsNoInfiniteLoop(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	appID := uniqueFeishuTestAppID("cli_retry_persistent_99991663")
	h := newTokenRetryHarness(t, appID)

	// Warm up cache with tok-1.
	if _, err := h.fa.SendReply(ctx, &Entry{ID: "e_warm", Text: "warm"}, ""); err != nil {
		t.Fatalf("warm SendReply: %v", err)
	}

	// Reject every token with 99991663 (even after refresh).
	h.mu.Lock()
	h.alwaysReject = true
	h.mu.Unlock()

	_, err := h.fa.SendReply(ctx, &Entry{ID: "e_loop_guard", Text: "persist fail"}, "")
	if err == nil {
		t.Fatal("expected error when retry also returns 99991663, got nil")
	}
	if !strings.Contains(err.Error(), "99991663") {
		t.Fatalf("error = %v, want code 99991663", err)
	}

	toks, apis, auths := h.counts()
	// 1 warm + 1 initial fail (tok-1) + 1 retry fail (tok-2) = 3 API calls; 2 token fetches.
	if toks != 2 || apis != 3 {
		t.Fatalf("persistent 99991663: tokenFetches=%d apiCalls=%d, want (2, 3)", toks, apis)
	}
	wantTok1 := fmt.Sprintf("Bearer t-%s-1", appID)
	wantTok2 := fmt.Sprintf("Bearer t-%s-2", appID)
	wantTok3 := fmt.Sprintf("Bearer t-%s-3", appID)
	if auths[1] != wantTok1 || auths[2] != wantTok2 {
		t.Fatalf("unexpected auth sequence on persistent failure: %v", auths)
	}

	// Verify the second bad token was also evicted (not left poisoned in cache):
	// once server accepts freshly minted tokens again, the very next call succeeds
	// immediately by fetching tok-3.
	h.mu.Lock()
	h.alwaysReject = false
	h.mu.Unlock()
	if _, err := h.fa.SendReply(ctx, &Entry{ID: "e_recover", Text: "recovered"}, ""); err != nil {
		t.Fatalf("SendReply after persistent failure recovered: %v", err)
	}
	toks, apis, auths = h.counts()
	if toks != 3 || apis != 4 || auths[3] != wantTok3 {
		t.Fatalf("post-recovery counts=(%d, %d) auth=%q, want (3, 4, %s)", toks, apis, auths[len(auths)-1], wantTok3)
	}
}

func TestFeishuTokenRetryConcurrentRequests(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	appID := uniqueFeishuTestAppID("cli_retry_concurrent_99991663")

	var (
		mu           sync.Mutex
		tokenFetches int
		validGen     = 1
		currentToken = "t-" + appID + "-1"
		retiredToken = ""
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			mu.Lock()
			tokenFetches++
			tok := fmt.Sprintf("t-%s-%d", appID, validGen)
			currentToken = tok
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":                0,
				"msg":                 "ok",
				"tenant_access_token": tok,
				"expire":              7200,
			})
			return
		}
		auth := r.Header.Get("Authorization")
		mu.Lock()
		retired := retiredToken
		cur := currentToken
		mu.Unlock()
		if auth == "Bearer "+retired || auth != "Bearer "+cur {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": feishuCodeTenantAccessTokenInvalid,
				"msg":  "Invalid access token for authorization",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"msg":  "ok",
			"data": map[string]any{"message_id": "om_conc_ok"},
		})
	}))
	defer srv.Close()

	fa := newFeishuAdapter(nil, nil)
	fa.baseURLOverride = srv.URL
	fa.httpClient = srv.Client()
	secret := "sec_" + appID
	fa.mu.Lock()
	fa.activeCfg = FeishuConfig{Region: "cn", AppID: appID, AllowOpenIDs: []string{"ou_owner_test"}}
	fa.activeSecret = secret
	fa.activeClient = fa.newSDKClient(appID, secret, "cn")
	fa.mu.Unlock()

	// Warm up with gen 1 token.
	if _, err := fa.SendReply(ctx, &Entry{ID: "e_warm", Text: "warm"}, ""); err != nil {
		t.Fatalf("warm SendReply: %v", err)
	}

	// Rotate server token to gen 2 so gen 1 returns 99991663.
	mu.Lock()
	retiredToken = currentToken
	validGen = 2
	currentToken = fmt.Sprintf("t-%s-2", appID)
	mu.Unlock()

	const workers = 16
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, err := fa.SendReply(ctx, &Entry{ID: fmt.Sprintf("e_conc_%d", idx), Text: "concurrent push"}, "")
			errs <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Errorf("concurrent SendReply failed: %v", err)
		}
	}

	// After recovery, subsequent calls reuse the cached gen-2 token.
	mu.Lock()
	fetchesBefore := tokenFetches
	mu.Unlock()
	if _, err := fa.SendReply(ctx, &Entry{ID: "e_post_conc", Text: "post concurrent"}, ""); err != nil {
		t.Fatalf("post-concurrent SendReply: %v", err)
	}
	mu.Lock()
	fetchesAfter := tokenFetches
	mu.Unlock()
	if fetchesAfter != fetchesBefore {
		t.Fatalf("expected gen-2 token to remain cached after concurrent wave: fetches %d -> %d", fetchesBefore, fetchesAfter)
	}
}

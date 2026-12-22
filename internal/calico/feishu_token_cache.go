package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
)

// Feishu OpenAPI token-invalid/expired error codes handled by
// github.com/larksuite/oapi-sdk-go/v3 in core/httptransport.go (doRequest).
// The SDK loops at most once (for i := 0; i < 2) on these codes, but never
// evicts the stale token from its local cache before the retry attempt.
const (
	feishuCodeTenantAccessTokenInvalid = 99991663
	feishuCodeAppAccessTokenInvalid    = 99991664
	feishuCodeAccessTokenInvalid       = 99991671

	feishuSDKReqTimeout = 15 * time.Second
)

func isFeishuTokenInvalidCode(code int) bool {
	switch code {
	case feishuCodeTenantAccessTokenInvalid,
		feishuCodeAppAccessTokenInvalid,
		feishuCodeAccessTokenInvalid:
		return true
	default:
		return false
	}
}

type feishuCachedToken struct {
	value     string
	expiresAt time.Time
}

// feishuTokenCache is a concurrency-safe, evictable larkcore.Cache preserving
// the SDK default localCache TTL semantics.
type feishuTokenCache struct {
	mu    sync.RWMutex
	items map[string]feishuCachedToken
	nowFn func() time.Time
}

func newFeishuTokenCache() *feishuTokenCache {
	return &feishuTokenCache{
		items: make(map[string]feishuCachedToken),
	}
}

func (c *feishuTokenCache) now() time.Time {
	if c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func (c *feishuTokenCache) Get(_ context.Context, key string) (string, error) {
	c.mu.RLock()
	entry, ok := c.items[key]
	c.mu.RUnlock()
	if !ok || !entry.expiresAt.After(c.now()) {
		return "", nil
	}
	return entry.value, nil
}

func (c *feishuTokenCache) Set(_ context.Context, key, value string, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if value == "" || ttl <= 0 {
		delete(c.items, key)
		return nil
	}
	if c.items == nil {
		c.items = make(map[string]feishuCachedToken)
	}
	c.items[key] = feishuCachedToken{
		value:     value,
		expiresAt: c.now().Add(ttl),
	}
	return nil
}

// InvalidateToken removes cached entries matching the rejected token value.
// Matching by value prevents a lagging goroutine from clobbering a fresh token
// already stored by another goroutine; scoping to appID keeps multi-app keys
// isolated when using standard SDK cache key formats.
func (c *feishuTokenCache) InvalidateToken(appID, token string) bool {
	if token == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	evicted := false
	appNeedle := ":" + appID + ":"
	appSuffix := ":" + appID
	for k, v := range c.items {
		if v.value != token {
			continue
		}
		if appID != "" && (strings.Contains(k, ":app_secret:") || strings.Contains(k, ":client_assertion:")) {
			if !strings.Contains(k, appNeedle) && !strings.HasSuffix(k, appSuffix) {
				continue
			}
		}
		delete(c.items, k)
		evicted = true
	}
	return evicted
}

// Clear removes all cached tokens.
func (c *feishuTokenCache) Clear() {
	c.mu.Lock()
	clear(c.items)
	c.mu.Unlock()
}

var (
	feishuSDKTokenCacheOnce sync.Once
	feishuSDKTokenCache     = newFeishuTokenCache()
)

// ensureFeishuSDKTokenCache installs our shared clearable cache into larkcore
// exactly once. larkcore.NewCache writes to a package-level tokenManager
// without synchronization, so passing larksdk.WithTokenCache on every NewClient
// call would race with concurrent API requests under -race.
func ensureFeishuSDKTokenCache() *feishuTokenCache {
	feishuSDKTokenCacheOnce.Do(func() {
		larkcore.NewCache(&larkcore.Config{TokenCache: feishuSDKTokenCache})
	})
	return feishuSDKTokenCache
}

// feishuTokenHTTPClient wraps larkcore.HttpClient to evict a stale cached token
// as soon as Feishu rejects an authenticated request with a token-invalid code,
// allowing the SDK's built-in single retry (for i := 0; i < 2) to fetch a fresh
// token and succeed without looping.
type feishuTokenHTTPClient struct {
	base  larkcore.HttpClient
	cache *feishuTokenCache
	appID string
}

func (c *feishuTokenHTTPClient) Do(req *http.Request) (*http.Response, error) {
	base := c.base
	if base == nil {
		base = http.DefaultClient
	}
	resp, err := base.Do(req)
	if err != nil || resp == nil || resp.Body == nil || resp.StatusCode == http.StatusGatewayTimeout {
		return resp, err
	}
	token := feishuBearerToken(req)
	if token == "" || c.cache == nil {
		return resp, nil
	}
	if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		return resp, nil
	}
	body, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	var apiErr struct {
		Code int `json:"code"`
	}
	if json.Unmarshal(body, &apiErr) == nil && isFeishuTokenInvalidCode(apiErr.Code) {
		if c.cache.InvalidateToken(c.appID, token) {
			log.Printf("feishu: cached access token rejected (code=%d), evicted for retry", apiErr.Code)
		}
	}
	return resp, nil
}

func feishuBearerToken(req *http.Request) string {
	if req == nil {
		return ""
	}
	auth := strings.TrimSpace(req.Header.Get("Authorization"))
	const prefix = "Bearer "
	if len(auth) < len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(auth[len(prefix):])
}

package telegram

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bibibox/calico/internal/channel"
	"github.com/bibibox/calico/internal/integration"
	"github.com/bibibox/calico/internal/text"
)

const (
	Kind                        = "telegram"
	telegramDefaultAPIBase      = "https://api.telegram.org"
	telegramMaxMessageRunes     = 3800 // Safe headroom under Telegram's 4096-character limit for HTML tags and chunk headers.
	telegramMaxRetryAttempts    = 3
	telegramMaxRetryAfter       = 15 * time.Second
	telegramDefaultChunkSpacing = 350 * time.Millisecond
	telegramDefaultHealthPeriod = 10 * time.Minute
	telegramDefaultPollTimeout  = 30 // seconds for Bot API getUpdates long-polling
	telegramPollHTTPTimeout     = 45 * time.Second
	telegramAPIHTTPTimeout      = 20 * time.Second
	telegramSetupAPITimeout     = 15 * time.Second
	telegramTypingTimeout       = 5 * time.Second
	telegramTypingInterval      = 4 * time.Second
	telegramTypingMaxTTL        = 3 * time.Minute
	telegramMaxRespBytes        = 8 << 20
	telegramPollLimit           = 20 // updates at a time, so that the longest ones fit in telegramMaxRespBytes
)

var (
	telegramChatIDRe       = regexp.MustCompile(`^(?:-?[0-9]{1,20}|@[A-Za-z][A-Za-z0-9_]{3,63})$`)
	telegramBotTokenPathRe = regexp.MustCompile(`/bot[^/\s]+/`)
	telegramURLUserinfoRe  = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/\s@]+)@`)
)

// Config holds non-sensitive settings for the Telegram Bot channel.
// BotToken (and optional authenticated ProxyURL with credentials) are strictly
// stored in SecretStore (~/.calico/secrets.json, 0600) and never persisted in
// SQLite.
type Config struct {
	ChatID              string  `json:"chat_id"`
	AllowedUserIDs      []int64 `json:"allowed_user_ids,omitempty"`
	MessageThreadID     int64   `json:"message_thread_id,omitempty"`
	ProxyURL            string  `json:"proxy_url,omitempty"`
	Bidirectional       bool    `json:"bidirectional"`
	SyncHubMessages     bool    `json:"sync_hub_messages"`
	DisableNotification bool    `json:"disable_notification,omitempty"`
	DisableLinkPreview  bool    `json:"disable_link_preview"`
	ChatSince           int64   `json:"chat_since,omitempty"` // Unix time ChatID or its topic was set
}

// Cursor persists the getUpdates offset in SQLite's integrations.cursor
// so Hub restarts do not replay previously processed updates.
type Cursor struct {
	BotID        int64 `json:"bot_id,omitempty"` // whose updates are counted: each bot has its own
	NextUpdateID int64 `json:"next_update_id,omitempty"`
}

func defaultTelegramConfig() Config {
	return Config{
		Bidirectional:      true,
		SyncHubMessages:    false,
		DisableLinkPreview: true,
	}
}

func parseTelegramAllowedUserIDs(raw json.RawMessage) ([]int64, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	parseOne := func(s string) (int64, error) {
		s = strings.TrimSpace(s)
		if s == "" {
			return 0, nil
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil || v <= 0 {
			return 0, fmt.Errorf("allowed_user_ids 包含无效用户 ID %q（必须为正整数 Telegram From.ID）", s)
		}
		return v, nil
	}
	seen := make(map[int64]struct{})
	var out []int64
	add := func(id int64) {
		if id <= 0 {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}

	if trimmed[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, errors.New("allowed_user_ids 格式无效，请填写正整数 Telegram 用户 ID 列表")
		}
		for _, item := range items {
			it := bytes.TrimSpace(item)
			if len(it) == 0 || string(it) == "null" {
				continue
			}
			var n int64
			if err := json.Unmarshal(it, &n); err == nil {
				if n <= 0 {
					return nil, fmt.Errorf("allowed_user_ids 包含无效用户 ID %d（必须为正整数）", n)
				}
				add(n)
				continue
			}
			var s string
			if err := json.Unmarshal(it, &s); err == nil {
				id, err := parseOne(s)
				if err != nil {
					return nil, err
				}
				add(id)
				continue
			}
			return nil, errors.New("allowed_user_ids 格式无效，请填写正整数 Telegram 用户 ID")
		}
		return out, nil
	}

	var str string
	if err := json.Unmarshal(trimmed, &str); err == nil {
		fields := strings.FieldsFunc(str, func(r rune) bool {
			return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '，' || r == '；'
		})
		for _, f := range fields {
			id, err := parseOne(f)
			if err != nil {
				return nil, err
			}
			add(id)
		}
		return out, nil
	}

	var single int64
	if err := json.Unmarshal(trimmed, &single); err == nil {
		if single <= 0 {
			return nil, fmt.Errorf("allowed_user_ids 包含无效用户 ID %d（必须为正整数）", single)
		}
		add(single)
		return out, nil
	}
	return nil, errors.New("allowed_user_ids 格式无效，请填写正整数 Telegram 用户 ID")
}

func parseTelegramConfigWithErr(raw json.RawMessage) (Config, error) {
	cfg := defaultTelegramConfig()
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return cfg, nil
	}
	var wire struct {
		ChatID              *string         `json:"chat_id"`
		AllowedUserIDs      json.RawMessage `json:"allowed_user_ids"`
		MessageThreadID     json.RawMessage `json:"message_thread_id"`
		ProxyURL            *string         `json:"proxy_url"`
		Bidirectional       *bool           `json:"bidirectional"`
		SyncHubMessages     *bool           `json:"sync_hub_messages"`
		DisableNotification *bool           `json:"disable_notification"`
		DisableLinkPreview  *bool           `json:"disable_link_preview"`
		ChatSince           int64           `json:"chat_since"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return cfg, err
	}
	cfg.ChatSince = wire.ChatSince
	if wire.ChatID != nil {
		cfg.ChatID = strings.TrimSpace(*wire.ChatID)
	}
	if len(bytes.TrimSpace(wire.AllowedUserIDs)) > 0 {
		ids, err := parseTelegramAllowedUserIDs(wire.AllowedUserIDs)
		if err != nil {
			return cfg, err
		}
		cfg.AllowedUserIDs = ids
	}
	if len(bytes.TrimSpace(wire.MessageThreadID)) > 0 && string(bytes.TrimSpace(wire.MessageThreadID)) != "null" {
		var n int64
		if err := json.Unmarshal(wire.MessageThreadID, &n); err == nil {
			if n < 0 {
				return cfg, errors.New("话题 ID 必须为正整数")
			}
			cfg.MessageThreadID = n
		} else {
			var s string
			if err := json.Unmarshal(wire.MessageThreadID, &s); err != nil {
				return cfg, errors.New("话题 ID 必须为正整数")
			}
			if s = strings.TrimSpace(s); s != "" {
				parsed, perr := strconv.ParseInt(s, 10, 64)
				if perr != nil || parsed <= 0 {
					return cfg, errors.New("话题 ID 必须为正整数")
				}
				cfg.MessageThreadID = parsed
			}
		}
	}
	if wire.ProxyURL != nil {
		cfg.ProxyURL = strings.TrimSpace(*wire.ProxyURL)
	}
	if wire.Bidirectional != nil {
		cfg.Bidirectional = *wire.Bidirectional
	}
	if wire.SyncHubMessages != nil {
		cfg.SyncHubMessages = *wire.SyncHubMessages
	}
	if wire.DisableNotification != nil {
		cfg.DisableNotification = *wire.DisableNotification
	}
	if wire.DisableLinkPreview != nil {
		cfg.DisableLinkPreview = *wire.DisableLinkPreview
	}
	return cfg, nil
}

func parseTelegramConfig(raw json.RawMessage) Config {
	cfg, err := parseTelegramConfigWithErr(raw)
	if err != nil {
		return defaultTelegramConfig()
	}
	return cfg
}

func parseTelegramCursor(raw json.RawMessage) Cursor {
	var cur Cursor
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return cur
	}
	_ = json.Unmarshal(raw, &cur)
	return cur
}

func validateTelegramProxyURL(raw string, allowCredentials bool) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.ContainsAny(s, " \t\r\n\x00") {
		return "", errors.New("代理地址不能包含空格或控制字符")
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" || u.Hostname() == "" {
		return "", errors.New("代理地址格式无效，示例：http://127.0.0.1:7890 或 socks5://127.0.0.1:1080")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", errors.New("代理协议仅支持 http://、https://、socks5:// 或 socks5h://")
	}
	if !allowCredentials && u.User != nil {
		return "", errors.New("带用户名/密码的代理地址请通过凭据字段提交，禁止明文写入非敏感配置")
	}
	return s, nil
}

func maskTelegramProxyURLForDisplay(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return telegramURLUserinfoRe.ReplaceAllString(s, "${1}***@")
	}
	if u.User != nil {
		u.User = nil
	}
	return u.String()
}

func scrubTelegramSecrets(s, token string) string {
	if s == "" {
		return ""
	}
	out := s
	if tok := strings.TrimSpace(token); tok != "" {
		out = strings.ReplaceAll(out, tok, "***")
	}
	out = telegramBotTokenPathRe.ReplaceAllString(out, "/bot***/")
	out = telegramURLUserinfoRe.ReplaceAllString(out, "${1}***@")
	return out
}

// telegramClientPool caches a single reusable *http.Transport and paired
// API / long-poll *http.Client instances for the active proxy configuration.
type telegramClientPool struct {
	proxyURL   string
	transport  *http.Transport
	apiClient  *http.Client
	pollClient *http.Client
}

// Adapter is the channel.Channel of a Telegram bot.
type Adapter struct {
	hub channel.Hub

	mu          sync.RWMutex
	botUsername string

	clientMu   sync.Mutex
	clientPool *telegramClientPool

	typing  channel.Typing
	sending channel.Turn

	// Telegram's address, and the pace of things; tests set others.
	APIBase        string
	PollTimeoutSec int
	PollIdle       time.Duration
	RetryBase      time.Duration
	TypingInterval time.Duration
	Sleep          func(ctx context.Context, d time.Duration) error
}

func New(hub channel.Hub) *Adapter {
	return &Adapter{
		hub:            hub,
		sending:        make(channel.Turn, 1),
		PollTimeoutSec: telegramDefaultPollTimeout,
		PollIdle:       300 * time.Millisecond,
		RetryBase:      500 * time.Millisecond,
		TypingInterval: telegramTypingInterval,
	}
}

func (t *Adapter) Kind() string { return Kind }

func (t *Adapter) sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if t.Sleep != nil {
		return t.Sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (t *Adapter) Meta() integration.Meta {
	return integration.Meta{
		Kind:        Kind,
		Name:        "Telegram 机器人",
		Subtitle:    "双向对话 · 支持群组与代理",
		Description: "在 Telegram 私聊或群里直接给 Calico 派活，回复与选项按钮自动同步，点一下就能拍板；只听允许名单里的人。",
		Order:       12,
	}
}

func (t *Adapter) IsConfigured(cfg integration.Config) bool {
	tc := parseTelegramConfig(cfg.Config)
	if strings.TrimSpace(tc.ChatID) == "" || strings.TrimSpace(cfg.Secrets["bot_token"]) == "" {
		return false
	}
	if tc.Bidirectional && len(tc.AllowedUserIDs) == 0 {
		return false
	}
	return true
}

func (t *Adapter) SecretSet(cfg integration.Config) bool {
	return strings.TrimSpace(cfg.Secrets["bot_token"]) != ""
}

func (t *Adapter) SanitizeConfig(cfg integration.Config) map[string]any {
	tc := parseTelegramConfig(cfg.Config)
	botUser := ""
	if t.SecretSet(cfg) {
		t.mu.RLock()
		botUser = t.botUsername
		t.mu.RUnlock()
	}
	proxyDisplay := maskTelegramProxyURLForDisplay(tc.ProxyURL)
	proxySecretSet := proxyDisplay != "" && telegramProxySecretMatchesHost(cfg.Secrets["proxy_url"], proxyDisplay)
	allowedIDs := tc.AllowedUserIDs
	if allowedIDs == nil {
		allowedIDs = []int64{}
	}
	return map[string]any{
		"chat_id":              tc.ChatID,
		"allowed_user_ids":     allowedIDs,
		"message_thread_id":    tc.MessageThreadID,
		"proxy_url":            proxyDisplay,
		"proxy_secret_set":     proxySecretSet,
		"bidirectional":        tc.Bidirectional,
		"sync_hub_messages":    tc.SyncHubMessages,
		"disable_notification": tc.DisableNotification,
		"disable_link_preview": tc.DisableLinkPreview,
		"bot_username":         botUser,
	}
}

func (t *Adapter) ValidateSave(raw json.RawMessage) (json.RawMessage, error) {
	tc, err := parseTelegramConfigWithErr(raw)
	if err != nil {
		return nil, err
	}
	if tc.ChatID != "" && !telegramChatIDRe.MatchString(tc.ChatID) {
		return nil, errors.New("Chat ID 格式无效，请填写数字 ID（如 123456789 / -1001234567890）或 @channel_name")
	}
	if tc.Bidirectional && tc.ChatID != "" && len(tc.AllowedUserIDs) == 0 {
		return nil, errors.New("双向对话模式必须填写至少一个允许的用户 ID（allowed_user_ids），防止群聊非白名单成员越权")
	}
	if tc.MessageThreadID < 0 {
		return nil, errors.New("话题 ID 必须为正整数")
	}
	if tc.ProxyURL != "" {
		cleanProxy, err := validateTelegramProxyURL(tc.ProxyURL, false)
		if err != nil {
			return nil, err
		}
		tc.ProxyURL = cleanProxy
	}
	prev := parseTelegramConfig(t.hub.Config().Config)
	tc.ChatSince = prev.ChatSince
	if tc.ChatID != prev.ChatID || tc.MessageThreadID != prev.MessageThreadID {
		tc.ChatSince = time.Now().Unix()
	}
	return json.Marshal(tc)
}

// AddressedSince is when the bot was pointed at its present chat: what was
// asked before that, in another one, is not answered here.
func (t *Adapter) AddressedSince() time.Time {
	return time.Unix(parseTelegramConfig(t.hub.Config().Config).ChatSince, 0)
}

func (t *Adapter) ExtraView() map[string]any { return nil }

func (t *Adapter) baseURL() string {
	if strings.TrimSpace(t.APIBase) != "" {
		return strings.TrimRight(strings.TrimSpace(t.APIBase), "/")
	}
	return telegramDefaultAPIBase
}

func telegramProxySecretMatchesHost(secretRaw, cfgProxy string) bool {
	s := strings.TrimSpace(secretRaw)
	c := strings.TrimSpace(cfgProxy)
	if s == "" || c == "" {
		return false
	}
	su, err1 := url.Parse(s)
	cu, err2 := url.Parse(c)
	if err1 != nil || err2 != nil {
		return false
	}
	return strings.EqualFold(su.Scheme, cu.Scheme) && strings.EqualFold(su.Host, cu.Host)
}

func (t *Adapter) effectiveProxyURL(tc Config, secrets map[string]string) (string, error) {
	cfgProxy := strings.TrimSpace(tc.ProxyURL)
	if cfgProxy == "" {
		return "", nil
	}
	if secProxy := strings.TrimSpace(secrets["proxy_url"]); secProxy != "" && telegramProxySecretMatchesHost(secProxy, cfgProxy) {
		return validateTelegramProxyURL(secProxy, true)
	}
	return validateTelegramProxyURL(cfgProxy, false)
}

// getHTTPClient returns a shared, connection-pooled *http.Client for the
// active proxyURL. Both short API calls and long-poll getUpdates share one
// underlying *http.Transport; a new Transport is created only on first use or
// when proxyURL changes (closing idle connections on the superseded pool).
func (t *Adapter) getHTTPClient(proxyRaw string, forPoll bool) (*http.Client, error) {
	normProxy := strings.TrimSpace(proxyRaw)

	t.clientMu.Lock()
	defer t.clientMu.Unlock()

	if t.clientPool != nil && t.clientPool.proxyURL == normProxy {
		if forPoll {
			return t.clientPool.pollClient, nil
		}
		return t.clientPool.apiClient, nil
	}

	tr := http.DefaultTransport.(*http.Transport).Clone()
	if normProxy != "" {
		u, err := url.Parse(normProxy)
		if err != nil {
			return nil, fmt.Errorf("代理地址解析失败：%w", err)
		}
		tr.Proxy = http.ProxyURL(u)
	}
	if t.clientPool != nil && t.clientPool.transport != nil {
		t.clientPool.transport.CloseIdleConnections()
	}
	t.clientPool = &telegramClientPool{
		proxyURL:   normProxy,
		transport:  tr,
		apiClient:  &http.Client{Transport: tr, Timeout: telegramAPIHTTPTimeout, CheckRedirect: channel.RefuseRedirect},
		pollClient: &http.Client{Transport: tr, Timeout: telegramPollHTTPTimeout, CheckRedirect: channel.RefuseRedirect},
	}
	if forPoll {
		return t.clientPool.pollClient, nil
	}
	return t.clientPool.apiClient, nil
}

func (t *Adapter) clientFor(tc Config, secrets map[string]string, forPoll bool) (*http.Client, error) {
	proxyURL, err := t.effectiveProxyURL(tc, secrets)
	if err != nil {
		return nil, err
	}
	return t.getHTTPClient(proxyURL, forPoll)
}

type telegramAPIResponse struct {
	OK          bool            `json:"ok"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Result      json.RawMessage `json:"result"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

type telegramBotInfo struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

type telegramSentMsgResult struct {
	MessageID int64 `json:"message_id"`
}

type telegramUser struct {
	ID       int64  `json:"id"`
	IsBot    bool   `json:"is_bot"`
	Username string `json:"username"`
}

type telegramChat struct {
	ID       int64  `json:"id"`
	Type     string `json:"type"` // "private" | "group" | "supergroup" | "channel"
	Username string `json:"username"`
}

type telegramMessage struct {
	MessageID       int64         `json:"message_id"`
	MessageThreadID int64         `json:"message_thread_id"`
	From            *telegramUser `json:"from"`
	Chat            telegramChat  `json:"chat"`
	Date            int64         `json:"date"`
	Text            string        `json:"text"`
	Caption         string        `json:"caption"`

	ReplyToMessage *telegramMessage `json:"reply_to_message"`
	ForwardOrigin  *struct{}        `json:"forward_origin"`
}

type telegramCallbackQuery struct {
	ID      string           `json:"id"`
	From    *telegramUser    `json:"from"`
	Message *telegramMessage `json:"message"`
	Data    string           `json:"data"`
}

type telegramUpdate struct {
	UpdateID      int64                  `json:"update_id"`
	Message       *telegramMessage       `json:"message"`
	CallbackQuery *telegramCallbackQuery `json:"callback_query"`
}

type telegramHTTPError struct {
	statusCode  int
	errorCode   int
	description string
	retryAfter  time.Duration
}

func (e *telegramHTTPError) Error() string {
	if e.description != "" {
		return fmt.Sprintf("Telegram API 错误 (%d): %s", e.errorCode, e.description)
	}
	return fmt.Sprintf("Telegram HTTP %d", e.statusCode)
}

func (e *telegramHTTPError) isAuthError() bool {
	return e.statusCode == http.StatusUnauthorized || e.errorCode == http.StatusUnauthorized
}

func (e *telegramHTTPError) isConflictError() bool {
	return e.statusCode == http.StatusConflict || e.errorCode == http.StatusConflict
}

func (e *telegramHTTPError) isParseError() bool {
	if e.statusCode != http.StatusBadRequest && e.errorCode != http.StatusBadRequest {
		return false
	}
	desc := strings.ToLower(e.description)
	return strings.Contains(desc, "parse") || strings.Contains(desc, "entities")
}

func (e *telegramHTTPError) isRetryable() bool {
	return e.statusCode == http.StatusTooManyRequests || e.errorCode == http.StatusTooManyRequests || e.statusCode >= 500
}

func (t *Adapter) callAPI(ctx context.Context, client *http.Client, token, method string, payload any) (json.RawMessage, error) {
	endpoint := t.baseURL() + "/bot" + token + "/" + method
	var bodyReader io.Reader
	httpMethod := http.MethodGet
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(b)
		httpMethod = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, httpMethod, endpoint, bodyReader)
	if err != nil {
		return nil, errors.New(scrubTelegramSecrets(err.Error(), token))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New(scrubTelegramSecrets(err.Error(), token))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, telegramMaxRespBytes))
	if err != nil {
		return nil, errors.New(scrubTelegramSecrets(err.Error(), token))
	}
	var apiResp telegramAPIResponse
	if err := json.Unmarshal(raw, &apiResp); err != nil {
		if resp.StatusCode >= 300 {
			return nil, &telegramHTTPError{statusCode: resp.StatusCode, description: text.Clip(scrubTelegramSecrets(string(raw), token), 200)}
		}
		return nil, fmt.Errorf("Telegram 响应解析失败：%w", err)
	}
	if !apiResp.OK || resp.StatusCode >= 300 {
		code := apiResp.ErrorCode
		if code == 0 {
			code = resp.StatusCode
		}
		retryAfter := time.Duration(apiResp.Parameters.RetryAfter) * time.Second
		if retryAfter > telegramMaxRetryAfter {
			retryAfter = telegramMaxRetryAfter
		}
		return nil, &telegramHTTPError{
			statusCode:  resp.StatusCode,
			errorCode:   code,
			description: scrubTelegramSecrets(strings.TrimSpace(apiResp.Description), token),
			retryAfter:  retryAfter,
		}
	}
	return apiResp.Result, nil
}

func (t *Adapter) getMe(ctx context.Context, client *http.Client, token string) (telegramBotInfo, error) {
	raw, err := t.callAPI(ctx, client, token, "getMe", nil)
	if err != nil {
		return telegramBotInfo{}, err
	}
	var info telegramBotInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return telegramBotInfo{}, fmt.Errorf("解析 Telegram getMe 响应失败：%w", err)
	}
	return info, nil
}

func (t *Adapter) deleteWebhook(ctx context.Context, client *http.Client, token string, dropPending bool) error {
	cctx, cancel := context.WithTimeout(ctx, telegramSetupAPITimeout)
	defer cancel()
	_, err := t.callAPI(cctx, client, token, "deleteWebhook", map[string]any{
		"drop_pending_updates": dropPending,
	})
	return err
}

func (t *Adapter) getUpdates(ctx context.Context, client *http.Client, token string, offset int64, timeoutSec int) ([]telegramUpdate, error) {
	body := map[string]any{
		"timeout":         timeoutSec,
		"limit":           telegramPollLimit,
		"allowed_updates": []string{"message", "callback_query"},
	}
	if offset > 0 {
		body["offset"] = offset
	}
	raw, err := t.callAPI(ctx, client, token, "getUpdates", body)
	if err != nil {
		return nil, err
	}
	var updates []telegramUpdate
	if err := json.Unmarshal(raw, &updates); err != nil {
		return nil, fmt.Errorf("解析 Telegram getUpdates 响应失败：%w", err)
	}
	return updates, nil
}

func (t *Adapter) sendChatActionTyping(ctx context.Context, client *http.Client, token string, tc Config) {
	tctx, cancel := context.WithTimeout(ctx, telegramTypingTimeout)
	defer cancel()
	body := map[string]any{
		"chat_id": tc.ChatID,
		"action":  "typing",
	}
	if tc.MessageThreadID > 0 {
		body["message_thread_id"] = tc.MessageThreadID
	}
	_, _ = t.callAPI(tctx, client, token, "sendChatAction", body)
}

func (t *Adapter) startTyping(ctx context.Context, client *http.Client, token string, tc Config) {
	t.typing.Start(ctx, t.TypingInterval, telegramTypingMaxTTL, func(ctx context.Context) {
		t.sendChatActionTyping(ctx, client, token, tc)
	}, nil)
}

func (t *Adapter) StopTyping() { t.typing.Stop() }

func (t *Adapter) sendMessageWithRetry(ctx context.Context, client *http.Client, token string, tc Config, htmlText, plainText string) (string, error) {
	return t.sendMessageWithMarkupAndRetry(ctx, client, token, tc, htmlText, plainText, nil)
}

func (t *Adapter) sendMessageWithMarkupAndRetry(ctx context.Context, client *http.Client, token string, tc Config, htmlText, plainText string, markup *telegramInlineKeyboardMarkup) (string, error) {
	useHTML := strings.TrimSpace(htmlText) != ""
	var lastErr error
	for attempt := 0; attempt < telegramMaxRetryAttempts; attempt++ {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		body := map[string]any{
			"chat_id":              tc.ChatID,
			"disable_notification": tc.DisableNotification,
		}
		if tc.MessageThreadID > 0 {
			body["message_thread_id"] = tc.MessageThreadID
		}
		if tc.DisableLinkPreview {
			body["link_preview_options"] = map[string]any{"is_disabled": true}
		}
		if markup != nil && len(markup.InlineKeyboard) > 0 {
			body["reply_markup"] = markup
		}
		if useHTML {
			body["text"] = htmlText
			body["parse_mode"] = "HTML"
		} else {
			body["text"] = plainText
		}
		resRaw, err := t.callAPI(ctx, client, token, "sendMessage", body)
		if err == nil {
			var res telegramSentMsgResult
			if json.Unmarshal(resRaw, &res) == nil && res.MessageID > 0 {
				return strconv.FormatInt(res.MessageID, 10), nil
			}
			return "tg-sent", nil
		}
		var tgErr *telegramHTTPError
		if errors.As(err, &tgErr) {
			if tgErr.isParseError() && useHTML && strings.TrimSpace(plainText) != "" {
				useHTML = false
				continue
			}
			if tgErr.isAuthError() {
				return "", fmt.Errorf("%w: Telegram Bot Token 无效或已失效，请检查 @BotFather 令牌", integration.ErrAuthFailed)
			}
			if !tgErr.isRetryable() {
				return "", tgErr
			}
			lastErr = tgErr
			wait := tgErr.retryAfter
			if wait <= 0 {
				wait = t.RetryBase * time.Duration(1<<attempt)
			}
			if attempt+1 < telegramMaxRetryAttempts {
				if serr := t.sleep(ctx, wait); serr != nil {
					return "", serr
				}
			}
			continue
		}
		lastErr = err
		if attempt+1 < telegramMaxRetryAttempts {
			wait := t.RetryBase * time.Duration(1<<attempt)
			if serr := t.sleep(ctx, wait); serr != nil {
				return "", serr
			}
		}
	}
	return "", lastErr
}

func (t *Adapter) answerCallbackQuery(ctx context.Context, client *http.Client, token, callbackID, note string) {
	if strings.TrimSpace(callbackID) == "" {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, telegramTypingTimeout)
	defer cancel()
	body := map[string]any{
		"callback_query_id": callbackID,
	}
	if s := strings.TrimSpace(note); s != "" {
		body["text"] = text.Clip(s, 180)
	}
	if _, err := t.callAPI(cctx, client, token, "answerCallbackQuery", body); err != nil {
		log.Printf("telegram answerCallbackQuery: %s", scrubTelegramSecrets(err.Error(), token))
	}
}

func (t *Adapter) clearMessageReplyMarkup(ctx context.Context, client *http.Client, token string, chatID string, messageID int64) {
	if strings.TrimSpace(chatID) == "" || messageID <= 0 {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, telegramTypingTimeout)
	defer cancel()
	body := map[string]any{
		"chat_id":      chatID,
		"message_id":   messageID,
		"reply_markup": telegramInlineKeyboardMarkup{InlineKeyboard: [][]telegramInlineKeyboardButton{}},
	}
	if _, err := t.callAPI(cctx, client, token, "editMessageReplyMarkup", body); err != nil {
		log.Printf("telegram editMessageReplyMarkup: %s", scrubTelegramSecrets(err.Error(), token))
	}
}

// telegramIsAllowedSender strictly validates the sender's numeric Telegram
// From.ID against the configured owner allowlist. Bots, missing senders
// (anonymous admins/channel posts), and any non-whitelisted group member are
// unconditionally rejected.
func telegramIsAllowedSender(tc Config, from *telegramUser, selfBotID int64) bool {
	if from == nil || from.IsBot || from.ID <= 0 {
		return false
	}
	if selfBotID > 0 && from.ID == selfBotID {
		return false
	}
	if len(tc.AllowedUserIDs) == 0 {
		return false
	}
	for _, allowed := range tc.AllowedUserIDs {
		if allowed > 0 && allowed == from.ID {
			return true
		}
	}
	return false
}

// handleCallbackQuery records a tap on an option button and reports whether
// Calico has a new choice to work on.
func (t *Adapter) handleCallbackQuery(ctx context.Context, client *http.Client, token string, liveCfg Config, selfBotID int64, cq *telegramCallbackQuery, in channel.Inbox) bool {
	// A stranger's tap gets no answer: sending one would hold up the polling.
	if cq.Message == nil || !telegramMatchesTargetChat(liveCfg, cq.Message) || !telegramIsAllowedSender(liveCfg, cq.From, selfBotID) {
		return false
	}
	pick := channel.Pick{Problem: "这个按钮无效"}
	if entryID, number, ok := parseTelegramOptionCallbackData(cq.Data); ok {
		tap := channel.Message{
			Key:    "cb:" + cq.ID,
			ID:     strconv.FormatInt(cq.Message.MessageID, 10),
			ChatID: strconv.FormatInt(cq.Message.Chat.ID, 10),
			Group:  !telegramIsPrivate(cq.Message.Chat),
		}
		took, err := in.Took(ctx, tap)
		if took {
			return false
		}
		if err == nil {
			pick, err = in.PickOption(ctx, tap, entryID, number-1)
		} else {
			pick.Open = true
		}
		if err != nil {
			log.Printf("telegram pick: %s", scrubTelegramSecrets(err.Error(), token))
			pick.Problem = "没能记下来，请再点一次"
		}
	}
	t.answerCallbackQuery(ctx, client, token, cq.ID, cmp.Or(pick.Problem, "已选择："+text.Clip(pick.Option, 60)))
	if !pick.Open {
		t.clearMessageReplyMarkup(ctx, client, token, liveCfg.ChatID, cq.Message.MessageID)
	}
	return pick.Problem == ""
}

func telegramIsPrivate(c telegramChat) bool { return c.Type == "private" || c.Type == "" }

// handleMessage passes an allowlisted message to Calico and reports whether
// there was one. After an error the message is still to be handled.
func (t *Adapter) handleMessage(ctx context.Context, client *http.Client, token string, liveCfg Config, selfBotID int64, msg *telegramMessage, in channel.Inbox) (bool, error) {
	// Both the chat (and its topic) and the sender must be allowed.
	if !telegramMatchesTargetChat(liveCfg, msg) || !telegramIsAllowedSender(liveCfg, msg.From, selfBotID) {
		return false, nil
	}
	words := cmp.Or(strings.TrimSpace(msg.Text), strings.TrimSpace(msg.Caption))
	if words == "" || words == "/start" { // Telegram sends /start itself when a chat with the bot opens
		return false, nil
	}
	said := channel.Message{
		Key:    fmt.Sprintf("msg:%d:%d:%d", selfBotID, msg.Chat.ID, msg.MessageID), // each bot counts its own messages
		ID:     strconv.FormatInt(msg.MessageID, 10),
		ChatID: strconv.FormatInt(msg.Chat.ID, 10),
		Group:  !telegramIsPrivate(msg.Chat),
		Text:   words,
	}
	if took, err := in.Took(ctx, said); err != nil || took {
		return false, err
	}
	var answers *channel.Sent
	var answersID int64
	switch {
	case msg.ForwardOrigin != nil:
		said.Text = "[转发的消息]\n" + words // not the sender's own words
	case msg.ReplyToMessage != nil:
		answersID = msg.ReplyToMessage.MessageID
		var err error
		answers, err = t.hub.SentAs(telegramMessagePrefix(token, liveCfg.ChatID) + strconv.FormatInt(answersID, 10))
		if err != nil {
			return false, err
		}
		if answers != nil {
			said.Entry = answers.EntryID
		} else if r := msg.ReplyToMessage; r.From != nil && r.From.ID == selfBotID {
			// An earlier part of a long answer: only the last one is on record.
			said.Quoted = r.Text
		}
	case !said.Group: // in a group, a bare "ok" may be meant for someone else
		if last := t.hub.LastSent(); last != nil {
			// Message IDs go up: one typed before that was sent does not answer it.
			if answersID = telegramMessageID(token, liveCfg.ChatID, last.MessageID); answersID > 0 && answersID < msg.MessageID {
				answers = last
			}
		}
	}
	pick, err := in.Take(ctx, said, answers)
	if err != nil {
		return false, err
	}
	if pick == nil {
		if msg.ReplyToMessage != nil && answers != nil && t.hub.CardClosed(answers.EntryID) {
			t.clearMessageReplyMarkup(ctx, client, token, liveCfg.ChatID, answersID) // answered in words
		}
		return true, nil
	}
	if !pick.Open {
		t.clearMessageReplyMarkup(ctx, client, token, liveCfg.ChatID, answersID)
	}
	if pick.Problem != "" {
		if _, err := t.sendMessageWithRetry(ctx, client, token, liveCfg, "", pick.Problem); err != nil {
			log.Printf("telegram pick reply: %s", scrubTelegramSecrets(err.Error(), token))
		}
		return false, nil
	}
	return true, nil
}

// telegramBotID is the bot's user ID, which its token starts with.
func telegramBotID(token string) int64 {
	head, _, _ := strings.Cut(token, ":")
	id, _ := strconv.ParseInt(head, 10, 64)
	return id
}

// telegramMessagePrefix goes before the ID of a message this bot sent to
// chatID, for another bot or chat numbers its own messages from 1 too.
func telegramMessagePrefix(token, chatID string) string {
	return fmt.Sprintf("%d:%s:", telegramBotID(token), chatID)
}

// telegramMessageID is the message ID in a receipt's external ID, or 0 if it was
// sent by another bot or to another chat.
func telegramMessageID(token, chatID, externalID string) int64 {
	id, ok := strings.CutPrefix(externalID, telegramMessagePrefix(token, chatID))
	if !ok {
		return 0
	}
	n, _ := strconv.ParseInt(id, 10, 64)
	return n
}

func (t *Adapter) saveCursor(cur Cursor) {
	if b, err := json.Marshal(cur); err == nil {
		_ = t.hub.SaveCursor(b)
	}
}

func telegramMatchesTargetChat(tc Config, msg *telegramMessage) bool {
	if msg == nil {
		return false
	}
	wantChat := strings.TrimSpace(tc.ChatID)
	if wantChat == "" {
		return false
	}
	if strings.HasPrefix(wantChat, "@") {
		if msg.Chat.Username == "" || !strings.EqualFold("@"+strings.TrimPrefix(msg.Chat.Username, "@"), wantChat) {
			return false
		}
	} else {
		if strconv.FormatInt(msg.Chat.ID, 10) != wantChat {
			return false
		}
	}
	if tc.MessageThreadID > 0 && msg.MessageThreadID != tc.MessageThreadID {
		return false
	}
	return true
}

// Run verifies the Telegram Bot Token via getMe and, when Bidirectional is
// enabled, runs the getUpdates long-polling loop to route configured-chat
// messages from allowlisted From.ID senders into Calico's chat:main pipeline.
func (t *Adapter) Run(ctx context.Context, cfg integration.Config, in channel.Inbox) error {
	tc := parseTelegramConfig(cfg.Config)
	token := strings.TrimSpace(cfg.Secrets["bot_token"])
	if token == "" || strings.TrimSpace(tc.ChatID) == "" {
		return fmt.Errorf("%w: 请先填写 Telegram Bot Token 和 Chat ID", integration.ErrAuthFailed)
	}
	if tc.Bidirectional && len(tc.AllowedUserIDs) == 0 {
		return fmt.Errorf("%w: 双向对话模式必须配置 allowed_user_ids 白名单", integration.ErrAuthFailed)
	}
	client, err := t.clientFor(tc, cfg.Secrets, false)
	if err != nil {
		return fmt.Errorf("%w: %v", integration.ErrAuthFailed, err)
	}

	verifyBot := func(bidirectional bool) error {
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		info, err := t.getMe(cctx, client, token)
		if err != nil {
			var tgErr *telegramHTTPError
			if errors.As(err, &tgErr) && tgErr.isAuthError() {
				return fmt.Errorf("%w: Bot Token 无效或已被吊销", integration.ErrAuthFailed)
			}
			return err
		}
		t.mu.Lock()
		t.botUsername = strings.TrimPrefix(strings.TrimSpace(info.Username), "@")
		t.mu.Unlock()
		modeLabel := "单向通知就绪"
		if bidirectional {
			modeLabel = "双向对话就绪"
		}
		detail := modeLabel
		if info.Username != "" {
			detail = fmt.Sprintf("@%s · %s", info.Username, modeLabel)
		}
		in.ReportHealth(integration.HealthConnected, detail)
		return nil
	}

	if err := verifyBot(tc.Bidirectional); err != nil {
		return err
	}

	// One-way notify mode: periodic getMe health check only (no getUpdates polling).
	if !tc.Bidirectional {
		ticker := time.NewTicker(telegramDefaultHealthPeriod)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				if err := verifyBot(false); err != nil {
					return err
				}
			}
		}
	}

	// Bidirectional mode: clear any stale webhook so getUpdates does not 409.
	if err := t.deleteWebhook(ctx, client, token, false); err != nil {
		var tgErr *telegramHTTPError
		if errors.As(err, &tgErr) && tgErr.isAuthError() {
			return fmt.Errorf("%w: Bot Token 无效或已被吊销", integration.ErrAuthFailed)
		}
		log.Printf("telegram deleteWebhook: %s", scrubTelegramSecrets(err.Error(), token))
	}

	pollClient, err := t.clientFor(tc, cfg.Secrets, true)
	if err != nil {
		return fmt.Errorf("%w: %v", integration.ErrAuthFailed, err)
	}
	selfBotID := telegramBotID(token)
	cur := parseTelegramCursor(t.hub.Cursor()) // cfg's is from the last save: each reconnect passes it again
	if cur.BotID != selfBotID {
		cur = Cursor{BotID: selfBotID}
	}

	defer func() {
		t.typing.Stop()
		t.typing.Wait()
	}()

	for {
		if ctx.Err() != nil {
			return nil
		}
		updates, err := t.getUpdates(ctx, pollClient, token, cur.NextUpdateID, t.PollTimeoutSec)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			var tgErr *telegramHTTPError
			if errors.As(err, &tgErr) {
				if tgErr.isAuthError() {
					return fmt.Errorf("%w: Bot Token 无效或已被吊销", integration.ErrAuthFailed)
				}
				if tgErr.isConflictError() {
					return errors.New("Telegram getUpdates 冲突（409）：可能存在另一套进程在拉取同一机器人，或机器人已配置 Webhook")
				}
			}
			return err
		}

		// The allowlist may have changed during the poll.
		liveCfg := parseTelegramConfig(t.hub.Config().Config)
		next := cur
		emitted := false
		var failed error
		for _, upd := range updates {
			if emitted {
				if err := t.sleep(ctx, channel.InboundSpacing); err != nil {
					break
				}
			}
			got := false
			if upd.CallbackQuery != nil {
				got = t.handleCallbackQuery(ctx, client, token, liveCfg, selfBotID, upd.CallbackQuery, in)
			} else if upd.Message != nil {
				if got, failed = t.handleMessage(ctx, client, token, liveCfg, selfBotID, upd.Message, in); failed != nil {
					break // the next poll brings it again
				}
			}
			emitted = emitted || got
			next.NextUpdateID = max(next.NextUpdateID, upd.UpdateID+1)
		}
		if next != cur {
			cur = next
			t.saveCursor(cur)
		}
		if failed != nil {
			return fmt.Errorf("保存 Telegram 消息失败：%s", scrubTelegramSecrets(failed.Error(), token))
		}
		if emitted {
			t.startTyping(ctx, client, token, liveCfg)
		}
		if t.PollIdle > 0 {
			if err := t.sleep(ctx, t.PollIdle); err != nil {
				return nil
			}
		}
	}
}

// SyncHubMessages reports whether Calico Hub messages (Web UI, timers, and
// proactive notifications with no specific channel origin) should be pushed to
// Telegram. Defaults to false.
func (t *Adapter) SyncHubMessages() bool {
	return parseTelegramConfig(t.hub.Config().Config).SyncHubMessages
}

// CanInstantSend reports whether Telegram bidirectional chat is enabled and
// configured for immediate urgent system events.
func (t *Adapter) CanInstantSend() bool {
	snap := t.hub.Config()
	if !snap.Enabled || !t.IsConfigured(snap) {
		return false
	}
	return parseTelegramConfig(snap.Config).Bidirectional
}

// Send forwards Calico's words and decision options.
func (t *Adapter) Send(ctx context.Context, cards []channel.Card) (sent channel.Sent, err error) {
	snap, chunks := t.hub.Config(), formatTelegramCards(cards, telegramMaxMessageRunes)
	tc := parseTelegramConfig(snap.Config)
	token := strings.TrimSpace(snap.Secrets["bot_token"])
	client, err := t.clientFor(tc, snap.Secrets, false)
	if err != nil {
		return channel.Sent{}, err
	}
	ctx, done, err := t.sending.Take(ctx)
	if err != nil {
		return channel.Sent{}, err
	}
	defer done()
	if now := t.hub.Config(); !now.Enabled || now.Secrets["bot_token"] != snap.Secrets["bot_token"] || parseTelegramConfig(now.Config).ChatSince != tc.ChatSince {
		return channel.Sent{}, channel.ErrReaddressed
	}
	for i, ch := range chunks {
		t.hub.Remember(channel.Sent{EntryID: ch.entryID, ChatID: tc.ChatID, MessageID: channel.Unsent})
		if i > 0 {
			if err := t.sleep(ctx, telegramDefaultChunkSpacing); err != nil {
				return channel.Sent{}, err
			}
		}
		id, err := t.sendMessageWithMarkupAndRetry(ctx, client, token, tc, ch.html, ch.plain, ch.replyMarkup)
		if err != nil {
			if errors.Is(err, integration.ErrAuthFailed) {
				t.hub.ReportError(integration.CleanAuthError(err))
			}
			return channel.Sent{}, err
		}
		sent = channel.Sent{EntryID: ch.entryID, ChatID: tc.ChatID, MessageID: telegramMessagePrefix(token, tc.ChatID) + id}
		t.hub.Remember(sent)
	}
	return sent, nil
}

// Resolved removes stale inline keyboard
// buttons from the Telegram message when an option card is resolved from Web UI
// or a text reply (best-effort, non-fatal).
func (t *Adapter) Resolved(ctx context.Context, messageID string) error {
	snap := t.hub.Config()
	if !snap.Enabled || !t.IsConfigured(snap) {
		return nil
	}
	tc := parseTelegramConfig(snap.Config)
	token := strings.TrimSpace(snap.Secrets["bot_token"])
	client, err := t.clientFor(tc, snap.Secrets, false)
	if err != nil {
		return nil
	}
	t.clearMessageReplyMarkup(ctx, client, token, tc.ChatID, telegramMessageID(token, tc.ChatID, messageID))
	return nil
}

// Test verifies the Bot Token via getMe and sends a harmless test message to
// the target chat_id (and optional message_thread_id) without polluting chat.
func (t *Adapter) Test(ctx context.Context, cfg integration.Config) integration.TestResult {
	start := time.Now()
	tc, perr := parseTelegramConfigWithErr(cfg.Config)
	if perr != nil {
		return integration.TestResult{OK: false, Message: perr.Error()}
	}
	token := strings.TrimSpace(cfg.Secrets["bot_token"])
	if token == "" {
		return integration.TestResult{OK: false, Message: "请先填写 Telegram Bot Token"}
	}
	if strings.TrimSpace(tc.ChatID) == "" {
		return integration.TestResult{OK: false, Message: "请先填写目标 Chat ID"}
	}
	if tc.Bidirectional && len(tc.AllowedUserIDs) == 0 {
		return integration.TestResult{OK: false, Message: "双向对话模式请先填写允许的用户 ID（allowed_user_ids）"}
	}
	client, err := t.clientFor(tc, cfg.Secrets, false)
	if err != nil {
		return integration.TestResult{OK: false, Message: err.Error()}
	}

	info, err := t.getMe(ctx, client, token)
	if err != nil {
		var tgErr *telegramHTTPError
		if errors.As(err, &tgErr) && tgErr.isAuthError() {
			return integration.TestResult{OK: false, Message: "Bot Token 无效，请核对 @BotFather 生成的令牌"}
		}
		return integration.TestResult{OK: false, Message: "连接 Telegram 失败：" + scrubTelegramSecrets(err.Error(), token)}
	}

	testPlain := "Telegram 通知通路正常。"
	if tc.Bidirectional {
		testPlain = "Telegram 双向对话与通知通路正常。"
	}
	testHTML := html.EscapeString(testPlain)
	if _, err := t.sendMessageWithRetry(ctx, client, token, tc, testHTML, testPlain); err != nil {
		msg := scrubTelegramSecrets(err.Error(), token)
		if strings.Contains(strings.ToLower(msg), "chat not found") || strings.Contains(strings.ToLower(msg), "bot was blocked") {
			msg += "（请确认已向机器人发送 /start 或已将机器人加入目标群组）"
		}
		return integration.TestResult{OK: false, Message: "测试消息发送失败：" + msg}
	}

	lat := time.Since(start).Milliseconds()
	botLabel := info.FirstName
	if info.Username != "" {
		botLabel = "@" + info.Username
	}
	return integration.TestResult{
		OK:        true,
		LatencyMs: lat,
		Message:   fmt.Sprintf("已通过 %s 发送测试提醒（%dms）", botLabel, lat),
		Detail: map[string]any{
			"bot_username": info.Username,
			"chat_id":      tc.ChatID,
		},
	}
}

func sanitizeTelegramExternalLink(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return ""
	}
	return s
}

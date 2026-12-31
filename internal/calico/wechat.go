package calico

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bibibox/calico/internal/integration"
)

const (
	wechatKind                   = "wechat"
	wechatDefaultBaseURL         = "https://ilinkai.weixin.qq.com"
	wechatChannelVersion         = "1.0.2"
	wechatClientVersionHeader    = "1"
	wechatBotTypePersonal        = "3"
	wechatContextWindow          = 24 * time.Hour
	wechatContextWarnThreshold   = 20 * time.Hour
	wechatTypingTicketTTL        = 20 * time.Hour
	wechatTypingStatusOn         = 1
	wechatTypingStatusOff        = 2
	wechatMaxMessageRunes        = 1800
	wechatMaxRetryAttempts       = 3
	wechatPollTimeout            = 45 * time.Second
	wechatSendTimeout            = 15 * time.Second
	wechatTypingTimeout          = 5 * time.Second
	wechatTypingInterval         = 15 * time.Second
	wechatTypingMaxTTL           = 3 * time.Minute
	wechatDefaultChunkSpacing    = 350 * time.Millisecond
	wechatMaxRespBytes           = 2 << 20
	wechatSessionExpiredCode     = -2
	wechatSessionTimeoutCode     = -14
	wechatMaxConsecutiveConflict = 3

	wechatSessionUnbound            = "unbound"
	wechatSessionAwaitingActivation = "awaiting_activation"
	wechatSessionActive             = "active"
	wechatSessionExpiringSoon       = "expiring_soon"
	wechatSessionExpired            = "expired"
)

// WeChatConfig holds non-sensitive settings for the Personal WeChat ClawBot
// (iLink Bot API) channel. Sensitive bot_token and context_token are stored
// exclusively in SecretStore (~/.calico/secrets.json, 0600) and never written
// to SQLite.
type WeChatConfig struct {
	BaseURL         string `json:"base_url,omitempty"`
	ILinkBotID      string `json:"ilink_bot_id,omitempty"`
	ILinkUserID     string `json:"ilink_user_id,omitempty"`
	Bidirectional   bool   `json:"bidirectional"`
	SyncHubMessages bool   `json:"sync_hub_messages"`
	AckOnActivate   bool   `json:"ack_on_activate"`
	UserSince       int64  `json:"user_since,omitempty"` // Unix time ILinkUserID was bound
}

// WeChatCursor persists non-sensitive synchronization and session-window
// metadata in SQLite's integrations.cursor column.
type WeChatCursor struct {
	GetUpdatesBuf    string `json:"get_updates_buf,omitempty"`
	ContextUpdatedAt string `json:"context_updated_at,omitempty"`
	ContextExpired   bool   `json:"context_expired,omitempty"`
}

func defaultWeChatConfig() WeChatConfig {
	return WeChatConfig{
		BaseURL:         wechatDefaultBaseURL,
		Bidirectional:   true,
		SyncHubMessages: false,
		AckOnActivate:   true,
	}
}

func parseWeChatConfig(raw json.RawMessage) WeChatConfig {
	cfg, err := mergeWeChatConfig(defaultWeChatConfig(), raw)
	if err != nil {
		return defaultWeChatConfig()
	}
	return cfg
}

// mergeWeChatConfig overlays the fields raw has on cfg.
func mergeWeChatConfig(cfg WeChatConfig, raw json.RawMessage) (WeChatConfig, error) {
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return cfg, errors.New("微信配置格式无效")
		}
	}
	cfg.BaseURL = orStr(strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"), wechatDefaultBaseURL)
	cfg.ILinkBotID, cfg.ILinkUserID = strings.TrimSpace(cfg.ILinkBotID), strings.TrimSpace(cfg.ILinkUserID)
	return cfg, nil
}

func parseWeChatCursor(raw json.RawMessage) WeChatCursor {
	var cur WeChatCursor
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return cur
	}
	_ = json.Unmarshal(raw, &cur)
	return cur
}

func isOfficialWeChatHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" || strings.HasPrefix(h, ".") || strings.Contains(h, "..") {
		return false
	}
	if h == "ilinkai.weixin.qq.com" {
		return true
	}
	if !strings.HasSuffix(h, ".weixin.qq.com") {
		return false
	}
	prefix := strings.TrimSuffix(h, ".weixin.qq.com")
	if prefix == "" {
		return false
	}
	for _, lbl := range strings.Split(prefix, ".") {
		if len(lbl) == 0 || len(lbl) > 63 || lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return false
		}
		for i := 0; i < len(lbl); i++ {
			c := lbl[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

func isWeChatLoopbackTestHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

// validateWeChatBaseURL strictly restricts outbound iLink requests and persisted
// base URLs to the official WeChat domain allowlist (ilinkai.weixin.qq.com and
// *.weixin.qq.com over HTTPS) to prevent SSRF and bot_token exfiltration.
// When allowLoopbackTest is true (unit tests with an injected loopback test
// server), loopback hosts are also accepted.
func validateWeChatBaseURL(raw string, allowLoopbackTest bool) (string, error) {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if s == "" {
		return wechatDefaultBaseURL, nil
	}
	if strings.ContainsAny(s, " \t\r\n\x00") {
		return "", errors.New("iLink Base URL 不能包含空格或控制字符")
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.Hostname() == "" || u.User != nil {
		return "", errors.New("iLink Base URL 格式无效")
	}
	if u.Path != "" || u.RawPath != "" || u.Opaque != "" {
		return "", errors.New("iLink Base URL 不能包含路径或非标准 URI")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("iLink Base URL 不能包含查询参数或片段")
	}
	scheme := strings.ToLower(u.Scheme)
	host := u.Hostname()
	if allowLoopbackTest && isWeChatLoopbackTestHost(host) {
		if scheme != "http" && scheme != "https" {
			return "", errors.New("iLink Base URL 仅允许 https:// 官方域名")
		}
		return s, nil
	}
	if scheme != "https" {
		return "", errors.New("iLink Base URL 仅允许 https:// 官方域名（ilinkai.weixin.qq.com 或 *.weixin.qq.com）")
	}
	if port := u.Port(); port != "" && port != "443" {
		return "", errors.New("iLink Base URL 仅允许标准 443 端口的官方域名")
	}
	if !isOfficialWeChatHost(host) {
		return "", errors.New("iLink Base URL 仅允许官方域名 ilinkai.weixin.qq.com 或 *.weixin.qq.com")
	}
	return s, nil
}

func randomWeChatUIN() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return base64.StdEncoding.EncodeToString([]byte("1000001"))
	}
	v := binary.BigEndian.Uint32(b[:])
	if v == 0 {
		v = 1
	}
	return base64.StdEncoding.EncodeToString([]byte(strconv.FormatUint(uint64(v), 10)))
}

func randomWeChatClientID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "calico-" + hex.EncodeToString(b[:])
}

func scrubWeChatSecrets(s string, secrets ...string) string {
	out := s
	for _, sec := range secrets {
		sec = strings.TrimSpace(sec)
		if len(sec) >= 4 {
			out = strings.ReplaceAll(out, sec, "***")
		}
	}
	return out
}

// ilinkFlexString unmarshals JSON strings or numbers (iLink message_id may be
// serialized as either a numeric ID or a string).
type ilinkFlexString string

func (f *ilinkFlexString) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*f = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*f = ilinkFlexString(strings.TrimSpace(s))
		return nil
	}
	*f = ilinkFlexString(strings.TrimSpace(string(trimmed)))
	return nil
}

type ilinkBaseInfo struct {
	ChannelVersion string `json:"channel_version"`
}

type ilinkGetUpdatesReq struct {
	GetUpdatesBuf string        `json:"get_updates_buf"`
	BaseInfo      ilinkBaseInfo `json:"base_info"`
}

type ilinkTextItem struct {
	Text string `json:"text"`
}

type ilinkMsgItem struct {
	Type     int            `json:"type"`
	TextItem *ilinkTextItem `json:"text_item,omitempty"`
}

type ilinkInboundMessage struct {
	Seq          int64           `json:"seq,omitempty"`
	MessageID    ilinkFlexString `json:"message_id,omitempty"`
	FromUserID   string          `json:"from_user_id"`
	ToUserID     string          `json:"to_user_id"`
	ContextToken string          `json:"context_token"`
	MessageType  int             `json:"message_type"`
	CreateTimeMs int64           `json:"create_time_ms"`
	ItemList     []ilinkMsgItem  `json:"item_list"`
}

type ilinkGetUpdatesResp struct {
	Ret           int                   `json:"ret"`
	ErrCode       int                   `json:"errcode"`
	ErrMsg        string                `json:"errmsg"`
	Msgs          []ilinkInboundMessage `json:"msgs"`
	GetUpdatesBuf string                `json:"get_updates_buf"`
}

type ilinkSendMsgBody struct {
	FromUserID   string         `json:"from_user_id"`
	ToUserID     string         `json:"to_user_id"`
	ClientID     string         `json:"client_id"`
	MessageType  int            `json:"message_type"`
	MessageState int            `json:"message_state"`
	ItemList     []ilinkMsgItem `json:"item_list"`
	ContextToken string         `json:"context_token"`
}

type ilinkSendMessageReq struct {
	Msg      ilinkSendMsgBody `json:"msg"`
	BaseInfo ilinkBaseInfo    `json:"base_info"`
}

type ilinkSendMessageResp struct {
	Ret     int    `json:"ret"`
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

type ilinkGetConfigReq struct {
	ILinkUserID  string        `json:"ilink_user_id"`
	ContextToken string        `json:"context_token"`
	BaseInfo     ilinkBaseInfo `json:"base_info"`
}

type ilinkGetConfigResp struct {
	Ret          int    `json:"ret"`
	ErrCode      int    `json:"errcode"`
	ErrMsg       string `json:"errmsg"`
	TypingTicket string `json:"typing_ticket"`
}

type ilinkSendTypingReq struct {
	ILinkUserID  string        `json:"ilink_user_id"`
	TypingTicket string        `json:"typing_ticket"`
	Status       int           `json:"status"`
	BaseInfo     ilinkBaseInfo `json:"base_info"`
}

type ilinkSendTypingResp struct {
	Ret     int    `json:"ret"`
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

type ilinkAPIError struct {
	statusCode int
	code       int
	msg        string
}

func (e *ilinkAPIError) Error() string {
	if e.msg != "" {
		return fmt.Sprintf("微信 iLink 接口返回错误 (code=%d): %s", e.code, e.msg)
	}
	if e.code != 0 {
		return fmt.Sprintf("微信 iLink 接口返回错误码 %d", e.code)
	}
	return fmt.Sprintf("微信 iLink HTTP %d", e.statusCode)
}

func (e *ilinkAPIError) isContextExpired() bool {
	return e.code == wechatSessionExpiredCode
}

func (e *ilinkAPIError) isSessionConflict() bool {
	return e.code == wechatSessionTimeoutCode
}

func (e *ilinkAPIError) isAuthError() bool {
	return e.statusCode == http.StatusUnauthorized || e.statusCode == http.StatusForbidden
}

func (e *ilinkAPIError) isRetryable() bool {
	if e.isContextExpired() || e.isSessionConflict() || e.isAuthError() {
		return false
	}
	return e.statusCode == http.StatusTooManyRequests || e.statusCode >= 500
}

type wechatTypingCache struct {
	userID       string
	contextToken string
	ticket       string
	fetchedAt    time.Time
}

// WeChatAdapter implements Integration, IntegrationDescriptor,
// OutboundIntegration, NoticeIntegration, InstantOutboundIntegration, and
// TypingIntegration for Personal WeChat ClawBot (iLink Bot API).
type WeChatAdapter struct {
	sp  *Super
	mgr *IntegrationManager

	cursorMu sync.Mutex

	mu                   sync.RWMutex
	typingCache          wechatTypingCache
	consecutiveConflicts int
	conflictTokenHash    string

	typing  typingLoop
	sending sendTurn

	httpClient *http.Client
	pollClient *http.Client

	// Overridable seams for deterministic unit tests.
	baseURLOverride string
	retryBase       time.Duration
	pollIdleDelay   time.Duration
	typingInterval  time.Duration
	sleepFn         func(ctx context.Context, d time.Duration) error
}

// newWeChatHTTPClient follows no redirect: one could lead past the host
// allowlist, along with the tokens and messages.
func newWeChatHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: refuseRedirect}
}

func newWeChatAdapter(sp *Super, mgr *IntegrationManager) *WeChatAdapter {
	return &WeChatAdapter{
		sp:             sp,
		mgr:            mgr,
		sending:        make(sendTurn, 1),
		httpClient:     newWeChatHTTPClient(wechatSendTimeout),
		pollClient:     newWeChatHTTPClient(wechatPollTimeout),
		retryBase:      500 * time.Millisecond,
		pollIdleDelay:  300 * time.Millisecond,
		typingInterval: wechatTypingInterval,
	}
}

func (w *WeChatAdapter) Kind() string { return wechatKind }

func (w *WeChatAdapter) sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if w.sleepFn != nil {
		return w.sleepFn(ctx, d)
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

func (w *WeChatAdapter) Meta() IntegrationMeta {
	return IntegrationMeta{
		Kind:        wechatKind,
		Name:        "微信 ClawBot",
		Subtitle:    "个人微信双向对话 · 扫码绑定",
		Description: "扫码绑定个人微信，发消息就能派活，回个序号就能拍板。微信只允许在你最后一条消息后的 24 小时内推送。",
		Order:       14,
	}
}

func (w *WeChatAdapter) IsConfigured(cfg IntegrationConfig) bool {
	wc := parseWeChatConfig(cfg.Config)
	return strings.TrimSpace(cfg.Secrets["bot_token"]) != "" && strings.TrimSpace(wc.ILinkUserID) != ""
}

func (w *WeChatAdapter) SecretSet(cfg IntegrationConfig) bool {
	return strings.TrimSpace(cfg.Secrets["bot_token"]) != ""
}

func (w *WeChatAdapter) SanitizeConfig(cfg IntegrationConfig) map[string]any {
	wc := parseWeChatConfig(cfg.Config)
	return map[string]any{
		"base_url":          wc.BaseURL,
		"ilink_bot_id":      maskIdentifier(wc.ILinkBotID),
		"ilink_user_id":     maskIdentifier(wc.ILinkUserID),
		"bidirectional":     wc.Bidirectional,
		"sync_hub_messages": wc.SyncHubMessages,
		"ack_on_activate":   wc.AckOnActivate,
	}
}

// ValidateSave keeps what raw leaves out: the UI only has the bound IDs masked.
func (w *WeChatAdapter) ValidateSave(raw json.RawMessage) (json.RawMessage, error) {
	prev := parseWeChatConfig(w.mgr.ConfigSnapshot(wechatKind).Config)
	wc, err := mergeWeChatConfig(prev, raw)
	if err != nil {
		return nil, err
	}
	var req struct {
		ClearBinding bool `json:"clear_binding"`
	}
	_ = json.Unmarshal(raw, &req)
	if req.ClearBinding {
		wc.ILinkBotID, wc.ILinkUserID = "", ""
		w.resetConsecutiveConflicts()
	}
	if wc.BaseURL, err = validateWeChatBaseURL(wc.BaseURL, w.baseURLOverride != ""); err != nil {
		return nil, err
	}
	wc.UserSince = prev.UserSince
	if wc.ILinkUserID != prev.ILinkUserID {
		wc.UserSince = time.Now().Unix()
	}
	return json.Marshal(wc)
}

// addressedSince is when the present user was bound: what another one asked
// before that is not answered to them.
func (w *WeChatAdapter) addressedSince() time.Time {
	return time.Unix(parseWeChatConfig(w.mgr.ConfigSnapshot(wechatKind).Config).UserSince, 0)
}

func (w *WeChatAdapter) Health() IntegrationHealth {
	return w.mgr.Health(wechatKind)
}

type wechatSessionSnapshot struct {
	Bound        bool
	State        string
	RemainingSec int64
}

func (w *WeChatAdapter) evaluateSession(cfg IntegrationConfig, now time.Time) wechatSessionSnapshot {
	snap := wechatSessionSnapshot{
		Bound: w.IsConfigured(cfg),
		State: wechatSessionUnbound,
	}
	if !snap.Bound {
		return snap
	}
	cur := parseWeChatCursor(cfg.Cursor)

	ctxTok := strings.TrimSpace(cfg.Secrets["context_token"])
	if ctxTok == "" {
		snap.State = wechatSessionAwaitingActivation
		return snap
	}
	var updatedAt time.Time
	if cur.ContextUpdatedAt != "" {
		if parsed, err := time.Parse(time.RFC3339, cur.ContextUpdatedAt); err == nil {
			updatedAt = parsed
		}
	}
	if cur.ContextExpired {
		snap.State = wechatSessionExpired
		return snap
	}
	if !updatedAt.IsZero() {
		age := now.Sub(updatedAt)
		if age < 0 {
			age = 0
		}
		rem := wechatContextWindow - age
		if rem <= 0 {
			snap.State = wechatSessionExpired
			snap.RemainingSec = 0
			return snap
		}
		snap.RemainingSec = int64(rem.Seconds())
		if age >= wechatContextWarnThreshold {
			snap.State = wechatSessionExpiringSoon
			return snap
		}
	}
	snap.State = wechatSessionActive
	return snap
}

func formatWeChatSessionDetail(s wechatSessionSnapshot, bidirectional bool) string {
	modeLabel := "单向通知"
	if bidirectional {
		modeLabel = "双向对话"
	}
	switch s.State {
	case wechatSessionUnbound:
		return "尚未扫码绑定个人微信 ClawBot"
	case wechatSessionAwaitingActivation:
		return "已绑定 · 待激活：请用微信给 ClawBot 发任意消息获取 context_token"
	case wechatSessionExpired:
		return "24h 会话窗口已过期 · 请用微信给 ClawBot 发任意消息续期"
	case wechatSessionExpiringSoon:
		mins := max(1, int(s.RemainingSec/60))
		return fmt.Sprintf("会话即将过期（剩余约 %d 分钟）· 请给 ClawBot 发消息保活", mins)
	default:
		if s.RemainingSec > 0 {
			hrs := max(1, int((s.RemainingSec+1800)/3600))
			return fmt.Sprintf("%s就绪 · 24h 会话窗口剩余约 %d 小时", modeLabel, hrs)
		}
		return modeLabel + "就绪"
	}
}

func (w *WeChatAdapter) ExtraView() map[string]any {
	cfg := w.mgr.ConfigSnapshot(wechatKind)
	wc := parseWeChatConfig(cfg.Config)
	sess := w.evaluateSession(cfg, time.Now())
	return map[string]any{
		"bound":                 sess.Bound,
		"bot_id_masked":         maskIdentifier(wc.ILinkBotID),
		"user_id_masked":        maskIdentifier(wc.ILinkUserID),
		"session_state":         sess.State,
		"context_remaining_sec": sess.RemainingSec,
	}
}

func (w *WeChatAdapter) effectiveBaseURL(wc WeChatConfig) (string, error) {
	if strings.TrimSpace(w.baseURLOverride) != "" {
		return validateWeChatBaseURL(w.baseURLOverride, true)
	}
	return validateWeChatBaseURL(wc.BaseURL, false)
}

func (w *WeChatAdapter) postILinkJSON(ctx context.Context, forPoll bool, baseURL, path, botToken string, reqBody any, respOut any, extraSecrets ...string) error {
	cleanBase, err := validateWeChatBaseURL(baseURL, strings.TrimSpace(w.baseURLOverride) != "")
	if err != nil {
		return err
	}
	b, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	endpoint := cleanBase + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return errors.New(scrubWeChatSecrets(err.Error(), append([]string{botToken}, extraSecrets...)...))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("AuthorizationType", "ilink_bot_token")
	req.Header.Set("Authorization", "Bearer "+botToken)
	req.Header.Set("X-WECHAT-UIN", randomWeChatUIN())
	req.Header.Set("iLink-App-ClientVersion", wechatClientVersionHeader)

	client := w.httpClient
	if forPoll {
		client = w.pollClient
	}
	resp, err := client.Do(req)
	if resp != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		return errors.New(scrubWeChatSecrets(err.Error(), append([]string{botToken}, extraSecrets...)...))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, wechatMaxRespBytes))
	if err != nil {
		return errors.New(scrubWeChatSecrets(err.Error(), append([]string{botToken}, extraSecrets...)...))
	}
	if resp.StatusCode >= 300 {
		return &ilinkAPIError{
			statusCode: resp.StatusCode,
			msg:        clip(scrubWeChatSecrets(string(raw), append([]string{botToken}, extraSecrets...)...), 200),
		}
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if respOut != nil {
		if err := json.Unmarshal(raw, respOut); err != nil {
			return fmt.Errorf("解析微信 iLink 响应失败：%w", err)
		}
	}
	return nil
}

func ilinkResultCode(ret, errcode int) int {
	if errcode != 0 {
		return errcode
	}
	return ret
}

func (w *WeChatAdapter) getUpdates(ctx context.Context, baseURL, botToken, buf string) (ilinkGetUpdatesResp, error) {
	var resp ilinkGetUpdatesResp
	req := ilinkGetUpdatesReq{
		GetUpdatesBuf: buf,
		BaseInfo:      ilinkBaseInfo{ChannelVersion: wechatChannelVersion},
	}
	if err := w.postILinkJSON(ctx, true, baseURL, "/ilink/bot/getupdates", botToken, req, &resp); err != nil {
		return ilinkGetUpdatesResp{}, err
	}
	if code := ilinkResultCode(resp.Ret, resp.ErrCode); code != 0 {
		return resp, &ilinkAPIError{
			statusCode: http.StatusOK,
			code:       code,
			msg:        scrubWeChatSecrets(strings.TrimSpace(resp.ErrMsg), botToken),
		}
	}
	return resp, nil
}

func (w *WeChatAdapter) sendTextMessage(ctx context.Context, baseURL, botToken, toUserID, contextToken, text string) (string, error) {
	clientID := randomWeChatClientID()
	req := ilinkSendMessageReq{
		Msg: ilinkSendMsgBody{
			FromUserID:   "",
			ToUserID:     toUserID,
			ClientID:     clientID,
			MessageType:  2,
			MessageState: 2,
			ItemList: []ilinkMsgItem{
				{
					Type:     1,
					TextItem: &ilinkTextItem{Text: text},
				},
			},
			ContextToken: contextToken,
		},
		BaseInfo: ilinkBaseInfo{ChannelVersion: wechatChannelVersion},
	}
	var lastErr error
	for attempt := 0; attempt < wechatMaxRetryAttempts; attempt++ {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var resp ilinkSendMessageResp
		err := w.postILinkJSON(ctx, false, baseURL, "/ilink/bot/sendmessage", botToken, req, &resp, contextToken)
		if err == nil {
			if code := ilinkResultCode(resp.Ret, resp.ErrCode); code != 0 {
				err = &ilinkAPIError{
					statusCode: http.StatusOK,
					code:       code,
					msg:        scrubWeChatSecrets(strings.TrimSpace(resp.ErrMsg), botToken, contextToken),
				}
			} else {
				return clientID, nil
			}
		}
		var apiErr *ilinkAPIError
		if errors.As(err, &apiErr) {
			if apiErr.isContextExpired() {
				w.markContextExpired()
				return "", apiErr
			}
			if apiErr.isSessionConflict() {
				return "", apiErr
			}
			if apiErr.isAuthError() {
				return "", fmt.Errorf("%w: 微信 ClawBot 凭据失效，请重新扫码绑定", ErrAuthFailed)
			}
			if !apiErr.isRetryable() {
				return "", apiErr
			}
		}
		lastErr = err
		if attempt+1 < wechatMaxRetryAttempts {
			wait := w.retryBase * time.Duration(1<<attempt)
			if serr := w.sleep(ctx, wait); serr != nil {
				return "", serr
			}
		}
	}
	return "", lastErr
}

func (w *WeChatAdapter) getTypingTicket(ctx context.Context, baseURL, botToken, userID, contextToken string) (string, error) {
	now := time.Now()
	w.mu.RLock()
	cached := w.typingCache
	w.mu.RUnlock()
	if cached.ticket != "" && cached.userID == userID && cached.contextToken == contextToken && now.Sub(cached.fetchedAt) < wechatTypingTicketTTL {
		return cached.ticket, nil
	}

	req := ilinkGetConfigReq{
		ILinkUserID:  userID,
		ContextToken: contextToken,
		BaseInfo:     ilinkBaseInfo{ChannelVersion: wechatChannelVersion},
	}
	var resp ilinkGetConfigResp
	if err := w.postILinkJSON(ctx, false, baseURL, "/ilink/bot/getconfig", botToken, req, &resp, contextToken); err != nil {
		return "", err
	}
	if code := ilinkResultCode(resp.Ret, resp.ErrCode); code != 0 {
		return "", &ilinkAPIError{statusCode: http.StatusOK, code: code, msg: scrubWeChatSecrets(strings.TrimSpace(resp.ErrMsg), botToken, contextToken)}
	}
	ticket := strings.TrimSpace(resp.TypingTicket)
	if ticket == "" {
		return "", errors.New("empty typing_ticket")
	}
	w.mu.Lock()
	w.typingCache = wechatTypingCache{
		userID:       userID,
		contextToken: contextToken,
		ticket:       ticket,
		fetchedAt:    now,
	}
	w.mu.Unlock()
	return ticket, nil
}

func (w *WeChatAdapter) sendTyping(ctx context.Context, baseURL, botToken, userID, contextToken string, status int) error {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(contextToken) == "" || strings.TrimSpace(botToken) == "" {
		return nil
	}
	tctx, cancel := context.WithTimeout(ctx, wechatTypingTimeout)
	defer cancel()
	ticket, err := w.getTypingTicket(tctx, baseURL, botToken, userID, contextToken)
	if err != nil || ticket == "" {
		return err
	}
	req := ilinkSendTypingReq{
		ILinkUserID:  userID,
		TypingTicket: ticket,
		Status:       status,
		BaseInfo:     ilinkBaseInfo{ChannelVersion: wechatChannelVersion},
	}
	var resp ilinkSendTypingResp
	if err := w.postILinkJSON(tctx, false, baseURL, "/ilink/bot/sendtyping", botToken, req, &resp, contextToken, ticket); err != nil {
		return err
	}
	if code := ilinkResultCode(resp.Ret, resp.ErrCode); code != 0 {
		w.mu.Lock()
		if w.typingCache.ticket == ticket {
			w.typingCache = wechatTypingCache{}
		}
		w.mu.Unlock()
		return &ilinkAPIError{statusCode: http.StatusOK, code: code, msg: scrubWeChatSecrets(strings.TrimSpace(resp.ErrMsg), botToken, contextToken, ticket)}
	}
	return nil
}

func (w *WeChatAdapter) startTyping(ctx context.Context, baseURL, botToken, userID, contextToken string) {
	w.typing.start(ctx, w.typingInterval, wechatTypingMaxTTL, func(ctx context.Context) {
		_ = w.sendTyping(ctx, baseURL, botToken, userID, contextToken, wechatTypingStatusOn)
	}, func() {
		_ = w.sendTyping(context.Background(), baseURL, botToken, userID, contextToken, wechatTypingStatusOff)
	})
}

func (w *WeChatAdapter) StopTyping() { w.typing.stop() }

func wechatTokenDigest(tok string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(tok)))
	return hex.EncodeToString(sum[:8])
}

func (w *WeChatAdapter) noteConsecutiveConflict(botToken string) int {
	h := wechatTokenDigest(botToken)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conflictTokenHash != h {
		w.conflictTokenHash = h
		w.consecutiveConflicts = 0
	}
	w.consecutiveConflicts++
	return w.consecutiveConflicts
}

func (w *WeChatAdapter) resetConsecutiveConflicts() {
	w.mu.Lock()
	w.consecutiveConflicts = 0
	w.mu.Unlock()
}

// updateCursor changes what is stored, for the poll loop and the senders each
// own a part of it.
func (w *WeChatAdapter) updateCursor(change func(cur *WeChatCursor)) {
	w.cursorMu.Lock()
	defer w.cursorMu.Unlock()
	old := parseWeChatCursor(w.mgr.Cursor(wechatKind))
	cur := old
	change(&cur)
	if cur == old {
		return
	}
	if b, err := json.Marshal(cur); err == nil {
		if err := w.mgr.SaveCursor(wechatKind, b); err != nil {
			log.Printf("wechat save cursor: %v", err)
		}
	}
}

func (w *WeChatAdapter) markContextExpired() {
	w.updateCursor(func(cur *WeChatCursor) { cur.ContextExpired = true })
	wc := parseWeChatConfig(w.mgr.ConfigSnapshot(wechatKind).Config)
	w.mgr.reportHealth(wechatKind, HealthConnected, formatWeChatSessionDetail(wechatSessionSnapshot{Bound: true, State: wechatSessionExpired}, wc.Bidirectional))
}

func isWeChatKeepalivePing(text string) bool {
	s := strings.ToLower(strings.TrimSpace(text))
	switch s {
	case "ping", "/ping", "激活", "保活", "续期", "hi", "hello", "你好", "1", "#":
		return true
	default:
		return false
	}
}

func extractWeChatText(m ilinkInboundMessage) string {
	var parts []string
	for _, it := range m.ItemList {
		if it.Type == 1 && it.TextItem != nil {
			if t := strings.TrimSpace(it.TextItem.Text); t != "" {
				parts = append(parts, t)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func wechatInboundDedupKey(m ilinkInboundMessage, text string) string {
	if id := strings.TrimSpace(string(m.MessageID)); id != "" && id != "0" {
		return "msg:" + id
	}
	if m.Seq > 0 {
		return "seq:" + strconv.FormatInt(m.Seq, 10)
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(m.FromUserID) + "\x00" + strconv.FormatInt(m.CreateTimeMs, 10) + "\x00" + text))
	return "hash:" + hex.EncodeToString(sum[:8])
}

// Run maintains the iLink getupdates long-polling loop. Bound-user messages
// continuously refresh context_token (keeping the 24h session window alive)
// and, when Bidirectional is enabled, enter Calico's chat:main pipeline with
// pending-option quick picking and typing indicators.
func (w *WeChatAdapter) Run(ctx context.Context, cfg IntegrationConfig, sink EventSink) error {
	wc := parseWeChatConfig(cfg.Config)
	botToken := strings.TrimSpace(cfg.Secrets["bot_token"])
	if botToken == "" || wc.ILinkUserID == "" {
		return fmt.Errorf("%w: 尚未扫码绑定个人微信 ClawBot", ErrAuthFailed)
	}
	baseURL, err := w.effectiveBaseURL(wc)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAuthFailed, err)
	}
	pollFrom := parseWeChatCursor(w.mgr.Cursor(wechatKind)).GetUpdatesBuf // cfg's is from the last save: each reconnect passes it again
	defer func() {
		w.typing.stop()
		w.typing.wg.Wait()
	}()

	reportSessionHealth := func() {
		snap := w.mgr.ConfigSnapshot(wechatKind)
		sess := w.evaluateSession(snap, time.Now())
		sink.ReportHealth(HealthConnected, formatWeChatSessionDetail(sess, parseWeChatConfig(snap.Config).Bidirectional))
	}
	reportSessionHealth()

	// Another account can be bound while a batch is handled: nothing of this one
	// may be stored over it.
	replaced := func() bool {
		now := parseWeChatConfig(w.mgr.ConfigSnapshot(wechatKind).Config)
		return ctx.Err() != nil || now.ILinkBotID != wc.ILinkBotID || now.ILinkUserID != wc.ILinkUserID
	}

	for {
		if ctx.Err() != nil {
			return nil
		}
		resp, err := w.getUpdates(ctx, baseURL, botToken, pollFrom)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			var apiErr *ilinkAPIError
			if errors.As(err, &apiErr) {
				if apiErr.isAuthError() {
					return fmt.Errorf("%w: 微信 ClawBot 登录凭据已失效，请重新扫码绑定", ErrAuthFailed)
				}
				if apiErr.isSessionConflict() {
					conflicts := w.noteConsecutiveConflict(botToken)
					conflictMsg := "检测到微信长连接会话冲突或过期（-14）：请确认未与其他客户端实例共用同一 ClawBot 账号，或重新扫码绑定"
					if conflicts >= wechatMaxConsecutiveConflict {
						w.resetConsecutiveConflicts()
						return fmt.Errorf("%w: %s", ErrAuthFailed, conflictMsg)
					}
					return errors.New(conflictMsg)
				}
			}
			return err
		}
		w.resetConsecutiveConflicts()

		prevSnap := w.mgr.ConfigSnapshot(wechatKind)
		prevSess := w.evaluateSession(prevSnap, time.Now())
		liveCfg := parseWeChatConfig(prevSnap.Config)

		var latestToken, latestText string
		emitted := false
		for _, m := range resp.Msgs {
			if replaced() {
				return nil
			}
			from := strings.TrimSpace(m.FromUserID)
			// Only the WeChat user who scanned the code; type 2 is the bot itself.
			if m.MessageType == 2 || from == "" || from != liveCfg.ILinkUserID || from == liveCfg.ILinkBotID {
				continue
			}
			text := extractWeChatText(m)
			ev := HumanEvent{
				Source:    wechatKind,
				DedupKey:  liveCfg.ILinkBotID + ":" + wechatInboundDedupKey(m, text),
				Thread:    mainThread,
				From:      wechatKind,
				Text:      text,
				ChatID:    from,
				MessageID: string(m.MessageID),
				ChatType:  "p2p",
			}
			if took, err := w.mgr.tookHuman(ctx, ev); err != nil {
				return err
			} else if took {
				continue // nor does an old one renew the 24 hours
			}
			if tok := strings.TrimSpace(m.ContextToken); tok != "" {
				latestToken, latestText = tok, text
				if err := w.mgr.secrets.Update(wechatKind, map[string]string{"context_token": tok}); err != nil {
					log.Printf("wechat save context token: %v", err)
				}
				w.updateCursor(func(cur *WeChatCursor) {
					cur.ContextUpdatedAt, cur.ContextExpired = time.Now().UTC().Format(time.RFC3339), false
				})
			}
			if !liveCfg.Bidirectional || text == "" {
				if _, err := dedupInsert(w.mgr.db, ev.Source, ev.DedupKey, time.Now()); err != nil {
					return err
				}
				continue
			}
			if emitted {
				if err := w.sleep(ctx, channelInboundSpacing); err != nil {
					return nil
				}
			}
			got, err := w.handleMessage(ctx, baseURL, botToken, latestToken, ev, m.CreateTimeMs/1000, sink)
			if err != nil {
				// The poll position is not saved yet, so the next poll brings it again.
				return fmt.Errorf("保存微信消息失败：%s", scrubWeChatSecrets(err.Error(), botToken, latestToken))
			}
			emitted = emitted || got
		}
		if replaced() {
			return nil
		}
		if resp.GetUpdatesBuf != "" {
			pollFrom = resp.GetUpdatesBuf
			w.updateCursor(func(cur *WeChatCursor) { cur.GetUpdatesBuf = pollFrom })
		}
		reportSessionHealth()

		if emitted && latestToken != "" {
			w.startTyping(ctx, baseURL, botToken, liveCfg.ILinkUserID, latestToken)
		}
		if latestToken != "" && !liveCfg.Bidirectional && liveCfg.AckOnActivate &&
			(prevSess.State != wechatSessionActive || isWeChatKeepalivePing(latestText)) {
			ackCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, _ = w.sendTextMessage(ackCtx, baseURL, botToken, liveCfg.ILinkUserID, latestToken, "Calico 微信通知会话已激活/续期（有效窗口约 24 小时）。")
			cancel()
		}

		if w.pollIdleDelay > 0 {
			if err := w.sleep(ctx, w.pollIdleDelay); err != nil {
				return nil
			}
		}
	}
}

// handleMessage passes the bound user's message, typed at a Unix time if known,
// to Calico and reports whether there is something new to work on.
func (w *WeChatAdapter) handleMessage(ctx context.Context, baseURL, botToken, contextToken string, ev HumanEvent, typedAt int64, sink EventSink) (bool, error) {
	answers := w.mgr.lastSent(wechatKind)
	if answers != nil && (answers.ChatID != ev.ChatID || typedAt > 0 && typedAt < answers.CreatedAt) {
		answers = nil // that went to another user, or after this was typed
	}
	pick, err := w.mgr.takeTyped(ctx, sink, ev, answers)
	if err != nil || pick == nil {
		return err == nil, err
	}
	if pick.problem != "" {
		if _, err := w.sendTextMessage(ctx, baseURL, botToken, ev.ChatID, contextToken, pick.problem); err != nil {
			log.Printf("wechat pick reply: %s", scrubWeChatSecrets(err.Error(), botToken, contextToken))
		}
		return false, nil
	}
	return true, nil
}

// ShouldInstantSync reports whether Calico's reply should be forwarded
// immediately to personal WeChat (bypassing the 20s notification batch and 75s
// Web-active silence). Strict source-channel affinity ensures replies pinned to
// another channel or unpinned Web UI / timer replies are never hijacked onto
// WeChat.
func (w *WeChatAdapter) ShouldInstantSync(e *Entry, fromChannel bool) bool {
	if e.replyChannel != "" && e.replyChannel != wechatKind {
		return false
	}
	snap := w.mgr.ConfigSnapshot(wechatKind)
	if !snap.Enabled || !w.IsConfigured(snap) {
		return false
	}
	wc := parseWeChatConfig(snap.Config)
	if !wc.Bidirectional {
		return false
	}
	sess := w.evaluateSession(snap, time.Now())
	if sess.State != wechatSessionActive && sess.State != wechatSessionExpiringSoon {
		return false
	}
	if fromChannel || e.replyChannel == wechatKind {
		return true
	}
	return e.replyChannel == "" && e.instantBroadcast && wc.SyncHubMessages
}

// SyncHubMessages reports whether Calico Hub messages (Web UI, timers, and
// proactive notifications with no specific channel origin) should be pushed to
// WeChat. Defaults to false.
func (w *WeChatAdapter) SyncHubMessages() bool {
	return parseWeChatConfig(w.mgr.ConfigSnapshot(wechatKind).Config).SyncHubMessages
}

// CanInstantSend reports whether WeChat bidirectional chat is enabled, bound,
// and has an active 24h context_token for urgent immediate system events.
func (w *WeChatAdapter) CanInstantSend() bool {
	snap := w.mgr.ConfigSnapshot(wechatKind)
	if !snap.Enabled || !w.IsConfigured(snap) {
		return false
	}
	wc := parseWeChatConfig(snap.Config)
	if !wc.Bidirectional {
		return false
	}
	sess := w.evaluateSession(snap, time.Now())
	return sess.State == wechatSessionActive || sess.State == wechatSessionExpiringSoon
}

// SendReply implements OutboundIntegration, immediately forwarding Calico's
// reply and decision options to personal WeChat during active bidirectional
// conversations without duplicating into the 20s notification batch.
func (w *WeChatAdapter) SendReply(ctx context.Context, e *Entry, _ string) (OutboundReceipt, error) {
	if !w.ShouldInstantSync(e, e.replyChannel == wechatKind) {
		return OutboundReceipt{}, nil
	}
	defer w.StopTyping()
	return w.sendChunks(ctx, w.mgr.ConfigSnapshot(wechatKind), formatWeChatEntryChunks(e, wechatMaxMessageRunes))
}

// sendChunks sends chunks in order to the bound user, while WeChat allows it:
// up to 24 hours after their last message. It returns the last one's receipt.
func (w *WeChatAdapter) sendChunks(ctx context.Context, snap IntegrationConfig, chunks []wechatChunk) (receipt OutboundReceipt, err error) {
	switch w.evaluateSession(snap, time.Now()).State {
	case wechatSessionAwaitingActivation:
		return OutboundReceipt{}, errors.New("微信 ClawBot 尚未激活：请先在微信向机器人发送任意消息获取 context_token")
	case wechatSessionExpired:
		w.markContextExpired()
		return OutboundReceipt{}, errors.New("微信 ClawBot 24h 会话窗口已过期：请先在微信向机器人发送任意消息续期")
	}
	wc := parseWeChatConfig(snap.Config)
	baseURL, err := w.effectiveBaseURL(wc)
	if err != nil {
		return OutboundReceipt{}, err
	}
	ctx, done, err := w.sending.take(ctx)
	if err != nil {
		return OutboundReceipt{}, err
	}
	defer done()
	if now := w.mgr.ConfigSnapshot(wechatKind); !now.Enabled || now.Secrets["bot_token"] != snap.Secrets["bot_token"] || parseWeChatConfig(now.Config).UserSince != wc.UserSince {
		return OutboundReceipt{}, errReaddressed
	}
	for i, ch := range chunks {
		w.mgr.rememberSent(wechatKind, ch.entryID, wc.ILinkUserID, unsentMessage)
		if i > 0 {
			if err := w.sleep(ctx, wechatDefaultChunkSpacing); err != nil {
				return OutboundReceipt{}, err
			}
		}
		id, err := w.sendTextMessage(ctx, baseURL, strings.TrimSpace(snap.Secrets["bot_token"]), wc.ILinkUserID, strings.TrimSpace(snap.Secrets["context_token"]), ch.text)
		if err != nil {
			if errors.Is(err, ErrAuthFailed) {
				w.mgr.reportHealthError(wechatKind, integration.CleanAuthError(err))
			}
			return OutboundReceipt{}, err
		}
		receipt = OutboundReceipt{Kind: wechatKind, ChatID: wc.ILinkUserID, ExternalID: id}
		w.mgr.rememberSent(wechatKind, ch.entryID, receipt.ChatID, receipt.ExternalID)
	}
	return receipt, nil
}

// SyncResolved implements OutboundIntegration. Because iLink Bot API has no
// in-place message edit endpoint, resolved Web/other-channel decisions are
// acknowledged silently to avoid extra chat noise in personal WeChat.
func (w *WeChatAdapter) SyncResolved(_ context.Context, _ OutboundReceipt, _ string) error {
	return nil
}

// Test validates binding, context_token activation, and 24h session window,
// then sends a harmless test notification via iLink sendmessage.
func (w *WeChatAdapter) Test(ctx context.Context, cfg IntegrationConfig) TestResult {
	start := time.Now()
	wc := parseWeChatConfig(cfg.Config)
	botToken := strings.TrimSpace(cfg.Secrets["bot_token"])
	if botToken == "" || strings.TrimSpace(wc.ILinkUserID) == "" {
		return TestResult{OK: false, Message: "尚未扫码绑定个人微信 ClawBot，请先点击「生成绑定二维码」完成扫码登录。"}
	}
	sess := w.evaluateSession(cfg, start)
	switch sess.State {
	case wechatSessionAwaitingActivation:
		return TestResult{
			OK:      false,
			Message: "已完成扫码绑定，但尚未获取 context_token：请打开个人微信向该 ClawBot 发送任意一条消息（如「你好」）激活后再测试。",
			Detail:  map[string]any{"session_state": sess.State},
		}
	case wechatSessionExpired:
		return TestResult{
			OK:      false,
			Message: "24 小时会话窗口已过期，微信服务端会拦截主动推送：请打开微信向该 ClawBot 发送任意一条消息续期后再测试。",
			Detail:  map[string]any{"session_state": sess.State},
		}
	}
	ctxTok := strings.TrimSpace(cfg.Secrets["context_token"])
	baseURL, err := w.effectiveBaseURL(wc)
	if err != nil {
		return TestResult{OK: false, Message: err.Error()}
	}
	testText := "Calico · 测试提醒：个人微信 ClawBot 通知通路正常。"
	if wc.Bidirectional {
		testText = "Calico · 测试提醒：个人微信 ClawBot 双向对话与通知通路正常。"
	}
	if _, err := w.sendTextMessage(ctx, baseURL, botToken, wc.ILinkUserID, ctxTok, testText); err != nil {
		var apiErr *ilinkAPIError
		if errors.As(err, &apiErr) && apiErr.isContextExpired() {
			return TestResult{
				OK:      false,
				Message: "微信返回会话已过期（ret: -2）：请打开个人微信向该 ClawBot 发送任意一条消息刷新 context_token 后重试。",
				Detail:  map[string]any{"session_state": wechatSessionExpired},
			}
		}
		if errors.As(err, &apiErr) && apiErr.isSessionConflict() {
			return TestResult{
				OK:      false,
				Message: "微信返回会话冲突或超时（-14）：请确认没有与其他客户端实例共用同一 ClawBot 账号，或重新扫码绑定。",
				Detail:  map[string]any{"session_state": sess.State},
			}
		}
		return TestResult{OK: false, Message: "发送测试消息失败：" + scrubWeChatSecrets(err.Error(), botToken, ctxTok)}
	}
	lat := time.Since(start).Milliseconds()
	hrs := max(1, int((sess.RemainingSec+1800)/3600))
	return TestResult{
		OK:        true,
		LatencyMs: lat,
		Message:   fmt.Sprintf("测试提醒已发送到个人微信（%dms · 24h 会话窗口剩余约 %d 小时）", lat, hrs),
		Detail: map[string]any{
			"session_state":         sess.State,
			"context_remaining_sec": sess.RemainingSec,
		},
	}
}

// CanSendNotices reports whether Personal WeChat ClawBot is enabled and bound.
func (w *WeChatAdapter) CanSendNotices() bool {
	snap := w.mgr.ConfigSnapshot(wechatKind)
	return snap.Enabled && w.IsConfigured(snap)
}

// SendNotices delivers batched Calico notices to personal WeChat via iLink
// sendmessage when an active (<24h) context_token is available.
func (w *WeChatAdapter) SendNotices(ctx context.Context, ns []notice, _ string) error {
	snap := w.mgr.ConfigSnapshot(wechatKind)
	if !snap.Enabled || !w.IsConfigured(snap) {
		return nil
	}
	ns = filterNoticesForChannel(ns, wechatKind, parseWeChatConfig(snap.Config).SyncHubMessages)
	if len(ns) == 0 {
		return nil
	}
	_, err := w.sendChunks(ctx, snap, formatWeChatNoticeChunks(ns, wechatMaxMessageRunes))
	return err
}

type wechatChunk struct {
	text    string
	entryID string // of the last entry in it
}

func formatWeChatEntryChunks(e *Entry, maxRunes int) []wechatChunk {
	if e == nil {
		return nil
	}
	n := notice{
		tone:    e.Tone,
		text:    e.Text,
		options: cleanOptions(e.Options),
		check:   e.Check,
		entryID: e.ID,
	}
	if strings.TrimSpace(n.text) == "" && len(n.options) == 0 {
		return nil
	}
	return formatWeChatNoticeChunks([]notice{n}, maxRunes)
}

func formatWeChatNoticeChunks(ns []notice, maxRunes int) []wechatChunk {
	var chunks []wechatChunk
	var cur wechatChunk
	flush := func() {
		if cur.text != "" {
			chunks = append(chunks, cur)
		}
		cur = wechatChunk{}
	}
	for _, n := range ns {
		text := strings.TrimSpace(n.text)
		opts := cleanOptions(n.options)
		if len(opts) > 0 {
			for i, o := range opts {
				opts[i] = fmt.Sprintf("%d. %s", i+1, o)
			}
			text = strings.TrimSpace(text + "\n\n" + strings.Join(opts, "\n") + "\n（回复序号即可拍板）")
		}
		for _, part := range splitTextByRunes(text, maxRunes-40) {
			if cur.text != "" && utf8.RuneCountInString(cur.text+"\n\n"+part) > maxRunes {
				flush()
			}
			cur = wechatChunk{text: strings.TrimPrefix(cur.text+"\n\n"+part, "\n\n"), entryID: n.entryID}
		}
		if len(opts) > 0 {
			flush() // the numbers of two cards in one message would be ambiguous
		}
	}
	flush()

	if len(chunks) > 1 {
		total := len(chunks)
		for i := range chunks {
			chunks[i].text = fmt.Sprintf("(%d/%d)\n%s", i+1, total, chunks[i].text)
		}
	}
	return chunks
}

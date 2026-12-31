package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	larksdk "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkdispatcher "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/bibibox/calico/internal/integration"
)

const (
	feishuKind                     = "feishu"
	feishuInstantSyncWindow        = 15 * time.Minute
	feishuDefaultPairWindow        = 2 * time.Minute
	feishuMaxTrackedOrigins        = 200
	feishuMaxMemoryOrigins         = 1000
	feishuMaxPersistedOrigins      = 4000
	feishuOriginPruneInterval      = 100
	feishuMaxMemoryGroupThreads    = 1000
	feishuMaxPersistedGroupThreads = 4000
	feishuGroupThreadPruneInterval = 100
	feishuFeedbackThreadTTL        = 24 * time.Hour
	feishuMaxMemoryFeedbackThread  = 500
	feishuSenderCacheTTL           = time.Hour
	feishuMaxSenderCache           = 256
	feishuQuoteMaxRunes            = 1000
	feishuMergeForwardQuoteMaxRune = 2000
	feishuMergeForwardMaxRunes     = 4000
	feishuMergeForwardMaxDepth     = 3
	feishuMergeForwardMaxMessages  = 50
	feishuGroupCtxPageSize         = 10
	feishuGroupCtxMaxMessages      = 8
	feishuGroupCtxMsgMaxRunes      = 240
	feishuGroupCtxTotalMaxRunes    = 1800
	feishuAdjacentFileWindow       = 2 * time.Minute
	feishuAdjacentFileMax          = 3
)

var (
	feishuQuoteFetchTimeout        = 8 * time.Second
	feishuFeedbackMetaFetchTimeout = 5 * time.Second
	feishuGroupCtxFetchTimeout     = 3 * time.Second
	feishuQuoteImageTimeout        = 15 * time.Second
	feishuQuoteTotalTimeout        = 25 * time.Second
	feishuQuoteMaxImageBytes       = int64(20 << 20)
	feishuQuoteMaxImages           = 4
	feishuMergeForwardMaxImages    = 8
	feishuMaxFileBytes             = int64(maxUpload)
	feishuFileTimeout              = 25 * time.Second
	feishuMergeForwardMaxFiles     = 6
	feishuInFlightParentWait       = 20 * time.Second
	feishuParentReorderWindow      = 10 * time.Second
	feishuParentReorderWait        = 600 * time.Millisecond

	// Official Feishu reaction emoji_type codes (case-sensitive, per
	// open.feishu.cn im-v1/message-reaction/emojis-introduce), shared by DM
	// and feedback-group @mentions.
	feishuReactionEmojis = []string{
		"OK",
		"Get",
		"OnIt",
		"SALUTE",
		"Typing",
	}
)

// FeishuConfig holds the non-sensitive settings for Feishu/Lark WebSocket mode.
// AppSecret is strictly stored in SecretStore (~/.calico/secrets.json, 0600)
// and never appears in this struct or SQLite.
type FeishuConfig struct {
	Region                 string   `json:"region"` // "cn" (default) | "intl"
	AppID                  string   `json:"app_id"`
	AllowOpenIDs           []string `json:"allow_open_ids"`
	FeedbackChatIDs        []string `json:"feedback_chat_ids,omitempty"`
	GroupMentionOnly       bool     `json:"group_mention_only"`
	FeedbackThreadFollowUp bool     `json:"feedback_thread_follow_up"`
	InstantChatSync        bool     `json:"instant_chat_sync"`
}

func defaultFeishuConfig() FeishuConfig {
	return FeishuConfig{
		Region:                 "cn",
		GroupMentionOnly:       true,
		FeedbackThreadFollowUp: false,
		InstantChatSync:        true,
	}
}

func splitFeishuIDs(s string, dst []string) []string {
	for _, part := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
	}) {
		part = strings.TrimSpace(part)
		if part != "" && !slices.Contains(dst, part) {
			dst = append(dst, part)
		}
	}
	return dst
}

func parseFeishuIDList(raw json.RawMessage, extra string) []string {
	var ids []string
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && string(trimmed) != "null" {
		var list []string
		if err := json.Unmarshal(trimmed, &list); err == nil {
			for _, item := range list {
				ids = splitFeishuIDs(item, ids)
			}
		} else {
			var single string
			if err := json.Unmarshal(trimmed, &single); err == nil {
				ids = splitFeishuIDs(single, ids)
			}
		}
	}
	if strings.TrimSpace(extra) != "" {
		ids = splitFeishuIDs(extra, ids)
	}
	return ids
}

func parseFeishuConfig(raw json.RawMessage) FeishuConfig {
	cfg := defaultFeishuConfig()
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return cfg
	}
	// Accept both array ([]string) and single comma/newline-separated string forms.
	var wire struct {
		Region                 *string         `json:"region"`
		AppID                  *string         `json:"app_id"`
		AllowOpenIDs           json.RawMessage `json:"allow_open_ids"`
		AllowOpenID            string          `json:"allow_open_id"`
		FeedbackChatIDs        json.RawMessage `json:"feedback_chat_ids"`
		FeedbackChatID         string          `json:"feedback_chat_id"`
		GroupMentionOnly       *bool           `json:"group_mention_only"`
		FeedbackThreadFollowUp *bool           `json:"feedback_thread_follow_up"`
		InstantChatSync        *bool           `json:"instant_chat_sync"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return cfg
	}
	if wire.Region != nil {
		if r := strings.ToLower(strings.TrimSpace(*wire.Region)); r == "intl" || r == "lark" {
			cfg.Region = "intl"
		} else {
			cfg.Region = "cn"
		}
	}
	if wire.AppID != nil {
		cfg.AppID = strings.TrimSpace(*wire.AppID)
	}
	cfg.AllowOpenIDs = parseFeishuIDList(wire.AllowOpenIDs, wire.AllowOpenID)
	cfg.FeedbackChatIDs = parseFeishuIDList(wire.FeedbackChatIDs, wire.FeedbackChatID)
	if wire.GroupMentionOnly != nil {
		cfg.GroupMentionOnly = *wire.GroupMentionOnly
	}
	if wire.FeedbackThreadFollowUp != nil {
		cfg.FeedbackThreadFollowUp = *wire.FeedbackThreadFollowUp
	}
	if wire.InstantChatSync != nil {
		cfg.InstantChatSync = *wire.InstantChatSync
	}
	return cfg
}

func feishuBaseURL(region, override string) string {
	if strings.TrimSpace(override) != "" {
		return strings.TrimRight(override, "/")
	}
	if strings.EqualFold(strings.TrimSpace(region), "intl") {
		return larksdk.LarkBaseUrl
	}
	return larksdk.FeishuBaseUrl
}

type feishuRoute struct {
	at        time.Time
	chatID    string
	chatType  string // "p2p" | "group"
	messageID string
	rootID    string // Feishu root_id (top-most message in a reply/topic chain, if any)
	threadID  string // Feishu thread_id (omt_... topic/thread identifier, if any)
	openID    string
}

type feishuDeliveryTarget struct {
	recvType      string
	recvID        string
	replyMsgID    string
	replyInThread bool
	mentionOpenID string
	chatType      string
	rootID        string
	threadID      string
}

type feishuSentMessage struct {
	messageID string
	chatID    string
	rootID    string
	threadID  string
}

type feishuGroupThreadKey struct {
	appID  string
	chatID string
	kind   string
	refID  string
}

type feishuSenderCache struct {
	name string
	at   time.Time
}

type feishuInboundEntry struct {
	entryID     string
	chatID      string
	attachments []string
	summary     string
}

type feishuFeedbackMsgMeta struct {
	chatID       string
	senderOpenID string
	senderName   string
}

// FeishuFeedbackReplyOptions controls optional behavior of ReplyFeedbackGroup.
type FeishuFeedbackReplyOptions struct {
	NoMention  bool
	BeforeSend func() error // runs after local pre-flight checks, immediately before outbound SDK call (e.g. acquiring two-phase approval lease)
}

// FeishuAdapter implements Integration, OutboundIntegration, and
// IntegrationDescriptor using the official Feishu/Lark WebSocket SDK.
type FeishuAdapter struct {
	sp  *Super
	mgr *IntegrationManager

	// Test-only overrides (never set in production).
	baseURLOverride         string
	httpClient              *http.Client
	maxMemoryOrigins        int
	maxMemoryGroupThreads   int
	maxMemoryFeedbackThread int
	feedbackThreadTTL       time.Duration
	nowFn                   func() time.Time

	mu           sync.RWMutex
	activeCfg    FeishuConfig
	activeSecret string
	activeClient *larksdk.Client
	activeSink   EventSink
	botOpenID    string
	botName      string

	lastInbound             feishuRoute
	lastP2P                 feishuRoute
	lastFeedbackAt          time.Time
	origins                 map[string]feishuRoute // entry_id -> originating Feishu chat/message
	originOrder             []string
	originPersistCount      int
	groupThreads            map[feishuGroupThreadKey]struct{} // participated group threads/roots and outbound bot messages
	groupThreadOrder        []feishuGroupThreadKey
	groupThreadPersistCount int
	feedbackThreads         map[feishuGroupThreadKey]time.Time // active participated threads in feedback groups (bounded + TTL)
	feedbackThreadOrder     []feishuGroupThreadKey
	msgEntries              map[string]feishuInboundEntry // inbound Feishu message_id -> Calico entry & cached metadata
	msgEntryOrder           []string
	inFlightMsgs            map[string]chan struct{}   // inbound Feishu message_id currently being processed
	parentWaiters           map[string][]chan struct{} // parent message_id awaited by out-of-order child
	sentCards               map[string]string          // outbound Feishu message_id -> clean text (fallback for quoted Card 2.0)
	sentCardOrder           []string
	feedbackMsgChats        map[string]feishuFeedbackMsgMeta // inbound feedback message_id -> chat_id & sender metadata (in-memory only; cross-chat guard + auto-mention)
	feedbackMsgOrder        []string
	senderNames             map[string]feishuSenderCache

	pairUntil    time.Time
	pairCaptured string
}

func newFeishuAdapter(sp *Super, mgr *IntegrationManager) *FeishuAdapter {
	fa := &FeishuAdapter{
		sp:               sp,
		mgr:              mgr,
		origins:          map[string]feishuRoute{},
		groupThreads:     map[feishuGroupThreadKey]struct{}{},
		feedbackThreads:  map[feishuGroupThreadKey]time.Time{},
		msgEntries:       map[string]feishuInboundEntry{},
		inFlightMsgs:     map[string]chan struct{}{},
		parentWaiters:    map[string][]chan struct{}{},
		sentCards:        map[string]string{},
		feedbackMsgChats: map[string]feishuFeedbackMsgMeta{},
		senderNames:      map[string]feishuSenderCache{},
	}
	fa.rehydrateOrigins("")
	return fa
}

func (f *FeishuAdapter) Kind() string { return feishuKind }

func (f *FeishuAdapter) cliBin() string {
	if f != nil && f.sp != nil {
		return f.sp.cliBin()
	}
	return "calico"
}

func (f *FeishuAdapter) Meta() IntegrationMeta {
	return IntegrationMeta{
		Kind:        feishuKind,
		Name:        "飞书机器人",
		Subtitle:    "长连接双向对话 · 零公网门槛",
		Description: "在飞书私信或群里 @Calico 直接派活，回复与选项按钮自动同步，点一下就能拍板。",
		Order:       10,
	}
}

func (f *FeishuAdapter) IsConfigured(cfg IntegrationConfig) bool {
	fc := parseFeishuConfig(cfg.Config)
	appID := fc.AppID
	if appID == "" {
		appID = strings.TrimSpace(cfg.Secrets["app_id"])
	}
	secret := strings.TrimSpace(cfg.Secrets["app_secret"])
	return appID != "" && secret != ""
}

func (f *FeishuAdapter) SecretSet(cfg IntegrationConfig) bool {
	return strings.TrimSpace(cfg.Secrets["app_secret"]) != ""
}

func (f *FeishuAdapter) SanitizeConfig(cfg IntegrationConfig) map[string]any {
	fc := parseFeishuConfig(cfg.Config)
	if fc.AppID == "" {
		fc.AppID = strings.TrimSpace(cfg.Secrets["app_id"])
	}
	allowSingle := ""
	if len(fc.AllowOpenIDs) > 0 {
		allowSingle = strings.Join(fc.AllowOpenIDs, ", ")
	}
	feedbackSingle := ""
	if len(fc.FeedbackChatIDs) > 0 {
		feedbackSingle = strings.Join(fc.FeedbackChatIDs, ", ")
	}
	return map[string]any{
		"region":                    fc.Region,
		"app_id":                    fc.AppID,
		"allow_open_ids":            fc.AllowOpenIDs,
		"allow_open_id":             allowSingle,
		"feedback_chat_ids":         fc.FeedbackChatIDs,
		"feedback_chat_id":          feedbackSingle,
		"group_mention_only":        fc.GroupMentionOnly,
		"feedback_thread_follow_up": fc.FeedbackThreadFollowUp,
		"instant_chat_sync":         fc.InstantChatSync,
	}
}

func (f *FeishuAdapter) ValidateSave(raw json.RawMessage) (json.RawMessage, error) {
	fc := parseFeishuConfig(raw)
	b, err := json.Marshal(fc)
	if err != nil {
		return nil, err
	}
	return b, nil
}

func (f *FeishuAdapter) Health() IntegrationHealth {
	if f.mgr != nil {
		return f.mgr.Health(feishuKind)
	}
	return IntegrationHealth{State: HealthUnconfigured}
}

func (f *FeishuAdapter) ownerDisplayName() string {
	f.mu.RLock()
	cfg := f.activeCfg
	var cached string
	if len(cfg.AllowOpenIDs) > 0 && f.senderNames != nil {
		if ent, ok := f.senderNames[cfg.AllowOpenIDs[0]]; ok && strings.TrimSpace(ent.name) != "" {
			cached = ent.name
		}
	}
	f.mu.RUnlock()
	if name := sanitizeFeishuOwnerName(cached); name != "" {
		return name
	}
	return sanitizeFeishuOwnerName(lark.cachedWho())
}

func (f *FeishuAdapter) ExtraView() map[string]any {
	now := time.Now()
	f.mu.RLock()
	active := !f.pairUntil.IsZero() && now.Before(f.pairUntil)
	exp := f.pairUntil
	captured := f.pairCaptured
	botName := f.botName
	f.mu.RUnlock()
	p := map[string]any{"active": active}
	if active {
		p["expires_at"] = exp
		p["remaining_sec"] = int(exp.Sub(now).Seconds())
	}
	if captured != "" {
		p["captured_open_id"] = captured
	}
	out := map[string]any{
		"pairing":         p,
		"onboard_presets": feishuOnboardPresetsView(f.ownerDisplayName()),
	}
	if botName != "" {
		out["bot_name"] = botName
	}
	return out
}

// StartPairing opens a temporary window during which the next private message
// sent to the bot automatically binds the sender's OpenID to the allowlist.
func (f *FeishuAdapter) StartPairing(d time.Duration) (time.Time, error) {
	if d <= 0 {
		d = feishuDefaultPairWindow
	}
	if f.mgr != nil {
		v, ok := f.mgr.View(feishuKind)
		if !ok || !v.Configured {
			return time.Time{}, errors.New("请先填写并保存 App ID 与 App Secret")
		}
		if !v.Enabled {
			return time.Time{}, errors.New("请先开启「飞书机器人」开关并等待长连接在线")
		}
	}
	exp := time.Now().Add(d)
	f.mu.Lock()
	f.pairUntil = exp
	f.pairCaptured = ""
	f.mu.Unlock()
	if f.mgr != nil {
		f.mgr.notifyChanged()
	}
	return exp, nil
}

// StopPairing cancels an active pairing window.
func (f *FeishuAdapter) StopPairing() {
	f.mu.Lock()
	f.pairUntil = time.Time{}
	f.mu.Unlock()
	if f.mgr != nil {
		f.mgr.notifyChanged()
	}
}

func feishuSDKBaseHTTPTimeout() time.Duration {
	if feishuFileTimeout > feishuSDKReqTimeout {
		return feishuFileTimeout
	}
	return feishuSDKReqTimeout
}

func (f *FeishuAdapter) newSDKClient(appID, appSecret, region string) *larksdk.Client {
	tokenCache := ensureFeishuSDKTokenCache()
	baseHTTP := f.httpClient
	if baseHTTP == nil {
		baseHTTP = &http.Client{Timeout: feishuSDKBaseHTTPTimeout()}
	}
	opts := []larksdk.ClientOptionFunc{
		larksdk.WithOpenBaseUrl(feishuBaseURL(region, f.baseURLOverride)),
		larksdk.WithLogger(f.newLogger()),
		larksdk.WithLogLevel(larkcore.LogLevelWarn),
		larksdk.WithReqTimeout(feishuSDKReqTimeout),
		larksdk.WithHttpClient(&feishuTokenHTTPClient{
			base:  baseHTTP,
			cache: tokenCache,
			appID: appID,
		}),
	}
	return larksdk.NewClient(appID, appSecret, opts...)
}

func (f *FeishuAdapter) newLogger() larkcore.Logger {
	return &redactedLarkLogger{secrets: f.secretsStore()}
}

func (f *FeishuAdapter) secretsStore() *SecretStore {
	if f.mgr != nil {
		return f.mgr.secrets
	}
	return nil
}

// redactedLarkLogger ensures the Feishu SDK never prints raw secrets or tokens.
type redactedLarkLogger struct {
	secrets *SecretStore
}

func (l *redactedLarkLogger) scrub(args ...interface{}) string {
	s := fmt.Sprint(args...)
	if l.secrets != nil {
		s = l.secrets.Redact(s)
	}
	return s
}

func (l *redactedLarkLogger) Debug(ctx context.Context, args ...interface{}) {}
func (l *redactedLarkLogger) Info(ctx context.Context, args ...interface{})  {}
func (l *redactedLarkLogger) Warn(ctx context.Context, args ...interface{}) {
	log.Printf("feishu-ws warn: %s", l.scrub(args...))
}
func (l *redactedLarkLogger) Error(ctx context.Context, args ...interface{}) {
	log.Printf("feishu-ws error: %s", l.scrub(args...))
}

// Run establishes a single outbound Feishu WebSocket session and blocks until
// ctx is canceled or the connection ends. Transient drops return a regular
// error (driven by IntegrationManager backoff); permanent auth/config errors
// wrap ErrAuthFailed to trip the circuit breaker immediately.
func (f *FeishuAdapter) Run(ctx context.Context, cfg IntegrationConfig, sink EventSink) error {
	fc := parseFeishuConfig(cfg.Config)
	if fc.AppID == "" {
		fc.AppID = strings.TrimSpace(cfg.Secrets["app_id"])
	}
	secret := strings.TrimSpace(cfg.Secrets["app_secret"])
	if fc.AppID == "" || secret == "" {
		return fmt.Errorf("%w: 请先填写 App ID 和 App Secret", ErrAuthFailed)
	}

	apiClient := f.newSDKClient(fc.AppID, secret, fc.Region)
	f.mu.Lock()
	prevAppID := strings.TrimSpace(f.activeCfg.AppID)
	appSwitched := prevAppID != "" && prevAppID != fc.AppID
	if appSwitched {
		// Switching to a different Feishu app invalidates app-scoped bot identity,
		// p2p chat routes, and cached user display names from the previous app.
		f.botOpenID = ""
		f.botName = ""
		f.lastInbound = feishuRoute{}
		f.lastP2P = feishuRoute{}
		f.origins = map[string]feishuRoute{}
		f.originOrder = nil
		f.groupThreads = map[feishuGroupThreadKey]struct{}{}
		f.groupThreadOrder = nil
		f.feedbackThreads = map[feishuGroupThreadKey]time.Time{}
		f.feedbackThreadOrder = nil
		f.sentCards = map[string]string{}
		f.sentCardOrder = nil
		f.feedbackMsgChats = map[string]feishuFeedbackMsgMeta{}
		f.feedbackMsgOrder = nil
		f.msgEntries = map[string]feishuInboundEntry{}
		f.msgEntryOrder = nil
		f.senderNames = map[string]feishuSenderCache{}
	}
	f.activeCfg = fc
	f.activeSecret = secret
	f.activeClient = apiClient
	f.activeSink = sink
	f.mu.Unlock()
	if appSwitched {
		f.rehydrateOrigins(fc.AppID)
	}

	defer func() {
		f.mu.Lock()
		if f.activeClient == apiClient {
			f.activeClient = nil
			f.activeSink = nil
		}
		f.mu.Unlock()
	}()

	disp := f.buildDispatcher(sink)
	wsOpts := []larkws.ClientOption{
		larkws.WithDomain(feishuBaseURL(fc.Region, f.baseURLOverride)),
		larkws.WithEventHandler(disp),
		larkws.WithAutoReconnect(false),
		larkws.WithLogger(f.newLogger()),
		larkws.WithLogLevel(larkcore.LogLevelWarn),
		larkws.WithOnReady(func() {
			sink.ReportHealth(HealthConnected, "长连接在线")
			go f.refreshBotInfo(ctx, apiClient)
		}),
		larkws.WithOnDisconnected(func() {
			if ctx.Err() == nil {
				sink.ReportHealth(HealthConnecting, "长连接断开，准备重连…")
			}
		}),
	}
	if f.httpClient != nil {
		wsOpts = append(wsOpts, larkws.WithHttpClient(f.httpClient))
	}

	wsClient := larkws.NewClient(fc.AppID, secret, wsOpts...)
	sink.ReportHealth(HealthConnecting, "正在握手飞书长连接…")

	err := wsClient.Start(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	return classifyFeishuWSError(err)
}

func classifyFeishuWSError(err error) error {
	if err == nil {
		return nil
	}
	var ce *larkws.ClientError
	if errors.As(err, &ce) {
		switch ce.Code {
		case larkws.ExceedConnLimit:
			return fmt.Errorf("%w: 该飞书应用的并发长连接数已达上限，请关闭多余实例后重试", ErrAuthFailed)
		case larkws.Forbidden:
			return fmt.Errorf("%w: 飞书拒绝长连接握手（403），请核对应用权限与事件订阅方式（需选择「使用长连接接收事件」）", ErrAuthFailed)
		default:
			msg := strings.TrimSpace(ce.Msg)
			if msg == "" {
				msg = "请核对 App ID、App Secret 与平台区域"
			}
			return fmt.Errorf("%w: 飞书长连接鉴权失败（错误码 %d）：%s", ErrAuthFailed, ce.Code, msg)
		}
	}
	return err
}

func (f *FeishuAdapter) buildDispatcher(sink EventSink) *larkdispatcher.EventDispatcher {
	disp := larkdispatcher.NewEventDispatcher("", "")
	disp.OnP2MessageReceiveV1(func(ctx context.Context, event *larkim.P2MessageReceiveV1) error {
		return f.handleMessageReceive(ctx, event, sink)
	})
	disp.OnP2CardActionTrigger(func(ctx context.Context, event *larkcallback.CardActionTriggerEvent) (*larkcallback.CardActionTriggerResponse, error) {
		return f.handleCardAction(ctx, event, sink)
	})
	// Register no-op handlers for common harmless IM events so the Feishu SDK
	// does not flood logs with "not found handler" errors.
	disp.OnP2MessageReadV1(func(ctx context.Context, event *larkim.P2MessageReadV1) error {
		return nil
	})
	disp.OnP2MessageReactionCreatedV1(func(ctx context.Context, event *larkim.P2MessageReactionCreatedV1) error {
		return nil
	})
	disp.OnP2MessageReactionDeletedV1(func(ctx context.Context, event *larkim.P2MessageReactionDeletedV1) error {
		return nil
	})
	disp.OnP2MessageRecalledV1(func(ctx context.Context, event *larkim.P2MessageRecalledV1) error {
		return nil
	})
	disp.OnP2ChatAccessEventBotP2pChatEnteredV1(func(ctx context.Context, event *larkim.P2ChatAccessEventBotP2pChatEnteredV1) error {
		return nil
	})
	return disp
}

type feishuBotInfo struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Bot  struct {
		AppName string `json:"app_name"`
		OpenID  string `json:"open_id"`
	} `json:"bot"`
}

func (f *FeishuAdapter) fetchBotInfo(ctx context.Context, client *larksdk.Client) (openID, name string, err error) {
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := client.Do(reqCtx, &larkcore.ApiReq{
		HttpMethod:                http.MethodGet,
		ApiPath:                   "/open-apis/bot/v3/info",
		SupportedAccessTokenTypes: []larkcore.AccessTokenType{larkcore.AccessTokenTypeTenant},
	})
	if err != nil {
		return "", "", err
	}
	if resp == nil {
		return "", "", errors.New("empty response from Feishu bot info API")
	}
	var info feishuBotInfo
	if err := json.Unmarshal(resp.RawBody, &info); err != nil {
		return "", "", fmt.Errorf("invalid bot info response (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode >= 400 || info.Code != 0 {
		msg := strings.TrimSpace(info.Msg)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d / code %d", resp.StatusCode, info.Code)
		}
		return "", "", fmt.Errorf("%w: %s", ErrAuthFailed, msg)
	}
	return strings.TrimSpace(info.Bot.OpenID), strings.TrimSpace(info.Bot.AppName), nil
}

func (f *FeishuAdapter) refreshBotInfo(ctx context.Context, client *larksdk.Client) {
	openID, name, err := f.fetchBotInfo(ctx, client)
	if err != nil {
		return
	}
	f.mu.Lock()
	if openID != "" {
		f.botOpenID = openID
	}
	if name != "" {
		f.botName = name
	}
	f.mu.Unlock()
}

// ---------------------------------------------------------------- one-click self-test

// Test verifies credentials against Feishu OpenAPI (bot info) and, when a
// target OpenID is configured, sends a real verification Interactive Card 2.0
// without polluting chat:main or waking the Router.
func (f *FeishuAdapter) Test(ctx context.Context, cfg IntegrationConfig) TestResult {
	fc := parseFeishuConfig(cfg.Config)
	if fc.AppID == "" {
		fc.AppID = strings.TrimSpace(cfg.Secrets["app_id"])
	}
	secret := strings.TrimSpace(cfg.Secrets["app_secret"])
	if fc.AppID == "" || secret == "" {
		return TestResult{
			OK:      false,
			Message: "请先填写 App ID 和 App Secret 再测试连通",
		}
	}

	start := time.Now()
	client := f.newSDKClient(fc.AppID, secret, fc.Region)
	botOpenID, botName, err := f.fetchBotInfo(ctx, client)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return TestResult{
			OK:        false,
			LatencyMs: latency,
			Message:   "凭据校验失败，请核对 App ID、App Secret 与平台区域（" + clip(integration.CleanAuthError(err), 120) + "）",
		}
	}

	detail := map[string]any{
		"bot_name":  botName,
		"card_sent": false,
	}
	if botOpenID != "" {
		f.mu.Lock()
		f.botOpenID = botOpenID
		if botName != "" {
			f.botName = botName
		}
		f.mu.Unlock()
	}

	// If an OpenID is configured, send a real verification interactive card.
	if len(fc.AllowOpenIDs) > 0 {
		card := buildFeishuTestCard(f.jumpLink())
		msgID, sendErr := f.sendCard(ctx, client, "open_id", fc.AllowOpenIDs[0], "", card)
		latency = time.Since(start).Milliseconds()
		if sendErr != nil {
			return TestResult{
				OK:        false,
				LatencyMs: latency,
				Message:   fmt.Sprintf("凭据校验通过（机器人「%s」），但发送验证卡片失败：%s", nonEmpty(botName, "飞书机器人"), clip(sendErr.Error(), 140)),
				Detail:    detail,
			}
		}
		detail["card_sent"] = true
		detail["message_id"] = msgID
		return TestResult{
			OK:        true,
			LatencyMs: latency,
			Message:   fmt.Sprintf("已连通（%dms），验证卡片已发至飞书（机器人「%s」）", latency, nonEmpty(botName, "飞书机器人")),
			Detail:    detail,
		}
	}

	return TestResult{
		OK:        true,
		LatencyMs: latency,
		Message:   fmt.Sprintf("凭据校验通过（机器人「%s」，%dms）；填入本人 OpenID 后即可接收测试验证卡片", nonEmpty(botName, "飞书机器人"), latency),
		Detail:    detail,
	}
}

func (f *FeishuAdapter) jumpLink() string {
	if f.sp == nil {
		return ""
	}
	return f.sp.jumpLink()
}

func (f *FeishuAdapter) resolveCardLink(link string) string {
	link = strings.TrimSpace(link)
	if link != "" && isExternalWebBaseURL(link) {
		return larkJumpURL(link)
	}
	if f != nil && f.sp != nil {
		if resolved := f.jumpLink(); resolved != "" {
			return resolved
		}
		if f.sp.s != nil && f.sp.s.port > 0 {
			return ""
		}
	}
	return larkJumpURL(link)
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

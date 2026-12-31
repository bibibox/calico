package calico

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	larksdk "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/bibibox/calico/internal/integration"
)

// ---------------------------------------------------------------- outbound cards & reverse sync

func (f *FeishuAdapter) knownChatType(chatID string, cfg FeishuConfig) string {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return "p2p"
	}
	if f.isFeedbackChat(cfg, chatID) {
		return "group"
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.lastP2P.chatID == chatID {
		return "p2p"
	}
	if f.lastInbound.chatID == chatID && f.lastInbound.chatType != "" {
		return f.lastInbound.chatType
	}
	for _, r := range f.origins {
		if r.chatID == chatID && r.chatType != "" {
			return r.chatType
		}
	}
	return "p2p"
}

// isFeishuFallbackSafeP2P reports whether r is an explicit plain P2P chat
// (never a group, topic/thread, or unknown chat type) eligible as an unanchored
// fallback delivery target.
func isFeishuFallbackSafeP2P(r feishuRoute) bool {
	return r.chatID != "" && r.chatType == "p2p" && r.threadID == ""
}

// FeishuOriginInput carries optional Feishu source-anchor metadata passed by
// external collectors (e.g. via POST /api/super/say).
type FeishuOriginInput struct {
	Channel   string `json:"channel"`
	ChatID    string `json:"chat_id"`
	ChatType  string `json:"chat_type"`
	MessageID string `json:"message_id"`
	RootID    string `json:"root_id"`
	ThreadID  string `json:"thread_id"`
	OpenID    string `json:"open_id"`
}

func normalizeFeishuChatType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "group", "topic_group", "group_chat":
		return "group"
	case "p2p", "private", "dm":
		return "p2p"
	default:
		return ""
	}
}

// normalizeFeishuOriginInput validates optional external Feishu origin anchor
// metadata. Both chat_id and message_id are required so persisted anchors
// always support message-level replies. When chat_type is omitted and unknown,
// it defaults conservatively to "group" so unverified external chats can never
// become unanchored fallback targets.
func normalizeFeishuOriginInput(in FeishuOriginInput, fa *FeishuAdapter, at time.Time) (feishuRoute, bool) {
	channel := strings.ToLower(strings.TrimSpace(in.Channel))
	switch channel {
	case "", feishuKind, "lark":
	default:
		return feishuRoute{}, false
	}
	chatID := strings.TrimSpace(in.ChatID)
	messageID := strings.TrimSpace(in.MessageID)
	if !feishuSafeIDRe.MatchString(chatID) || !feishuSafeIDRe.MatchString(messageID) {
		return feishuRoute{}, false
	}
	if channel == "" && (!strings.HasPrefix(chatID, "oc_") || !strings.HasPrefix(messageID, "om_")) {
		return feishuRoute{}, false
	}
	rootID := strings.TrimSpace(in.RootID)
	if rootID != "" && !feishuSafeIDRe.MatchString(rootID) {
		rootID = ""
	}
	threadID := strings.TrimSpace(in.ThreadID)
	if threadID != "" && !feishuSafeIDRe.MatchString(threadID) {
		threadID = ""
	}
	openID := sanitizeFeishuMentionOpenID(in.OpenID)
	chatType := normalizeFeishuChatType(in.ChatType)
	if chatType == "" {
		if threadID != "" || rootID != "" {
			chatType = "group"
		} else if fa != nil {
			chatType = fa.exactKnownChatType(chatID)
		}
	}
	if chatType == "" {
		chatType = "group"
	}
	if at.IsZero() {
		at = time.Now()
	}
	return feishuRoute{
		at:        at,
		chatID:    chatID,
		chatType:  chatType,
		messageID: messageID,
		rootID:    rootID,
		threadID:  threadID,
		openID:    openID,
	}, true
}

// exactKnownChatType returns the observed chat type ("p2p" or "group") only
// when chatID has been explicitly seen before; unlike knownChatType it returns
// "" when unknown so external callers never misclassify a group as P2P.
func (f *FeishuAdapter) exactKnownChatType(chatID string) string {
	if f == nil {
		return ""
	}
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return ""
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.isFeedbackChat(f.activeCfg, chatID) {
		return "group"
	}
	if f.lastP2P.chatID == chatID {
		return "p2p"
	}
	if f.lastInbound.chatID == chatID && (f.lastInbound.chatType == "p2p" || f.lastInbound.chatType == "group") {
		return f.lastInbound.chatType
	}
	for _, r := range f.origins {
		if r.chatID == chatID && (r.chatType == "p2p" || r.chatType == "group") {
			return r.chatType
		}
	}
	return ""
}

func (f *FeishuAdapter) recordInboundRoute(r feishuRoute) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.chatID != "" {
		f.lastInbound = r
		if isFeishuFallbackSafeP2P(r) {
			f.lastP2P = r
		}
	}
}

func (f *FeishuAdapter) recordFeedbackEvent(at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if at.After(f.lastFeedbackAt) {
		f.lastFeedbackAt = at
	}
}

func (f *FeishuAdapter) recordFeedbackMessage(messageID, chatID, senderOpenID, senderName string) {
	messageID = strings.TrimSpace(messageID)
	chatID = strings.TrimSpace(chatID)
	if messageID == "" || chatID == "" {
		return
	}
	meta := feishuFeedbackMsgMeta{
		chatID:       chatID,
		senderOpenID: strings.TrimSpace(senderOpenID),
		senderName:   strings.TrimSpace(senderName),
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.feedbackMsgChats == nil {
		f.feedbackMsgChats = map[string]feishuFeedbackMsgMeta{}
	}
	if _, exists := f.feedbackMsgChats[messageID]; !exists {
		f.feedbackMsgOrder = append(f.feedbackMsgOrder, messageID)
		if len(f.feedbackMsgOrder) > feishuMaxTrackedOrigins {
			drop := f.feedbackMsgOrder[0]
			f.feedbackMsgOrder = f.feedbackMsgOrder[1:]
			delete(f.feedbackMsgChats, drop)
		}
	}
	f.feedbackMsgChats[messageID] = meta
}

var feishuSafeIDRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{3,128}$`)

// ReplyFeedbackGroup posts a human-confirmed quote-reply back to a configured
// read-only feedback group message. It strictly enforces:
//  1. chat_id must be in the configured feedback_chat_ids allowlist;
//  2. reply_to_message_id is mandatory (prevents unsolicited group broadcasts);
//  3. never replies to bot/app messages (checked via local sent records first,
//     then verified via Feishu OpenAPI when feedbackMsgChats misses);
//  4. if reply_to_message_id belongs to another chat (from memory or OpenAPI
//     fallback), rejects cross-chat mixup before invoking BeforeSend or reply;
//  5. sends a clean plain-text quote-reply (never exposes private Hub jump links
//     or interactive buttons, and never mutates lastInbound / lastP2P routing);
//  6. unless disabled via NoMention, auto-prefixes an <at user_id="..."> mention
//     for the original feedback sender (recovering & caching metadata via
//     im.v1.message.get after restarts, degrading safely if lookup fails, and
//     never leaking raw open_id to LLM/UI/sentCards).
func (f *FeishuAdapter) ReplyFeedbackGroup(ctx context.Context, chatID, replyToMessageID, text string, opts ...FeishuFeedbackReplyOptions) (OutboundReceipt, error) {
	chatID = strings.TrimSpace(chatID)
	replyToMessageID = strings.TrimSpace(replyToMessageID)
	text = strings.TrimSpace(text)

	if !feishuSafeIDRe.MatchString(chatID) {
		return OutboundReceipt{}, errors.New("缺少有效的飞书群 ID（chat_id）")
	}
	if !feishuSafeIDRe.MatchString(replyToMessageID) {
		return OutboundReceipt{}, errors.New("缺少有效的原消息 ID（reply_to_message_id），受控回群必须显式引用原消息")
	}
	if text == "" {
		return OutboundReceipt{}, errors.New("回复内容不能为空")
	}
	if len([]rune(text)) > 4000 {
		return OutboundReceipt{}, errors.New("回复内容不能超过 4000 字")
	}

	client, cfg, err := f.sdkClientForOutbound()
	if err != nil {
		return OutboundReceipt{}, err
	}
	// Reload latest persisted feedback_chat_ids from IntegrationManager if available
	// so config edits take effect even when WS is reconnecting.
	if f.mgr != nil {
		snap := f.mgr.ConfigSnapshot(feishuKind)
		if !snap.Enabled {
			return OutboundReceipt{}, errors.New("飞书接入当前未启用")
		}
		latestCfg := parseFeishuConfig(snap.Config)
		if len(latestCfg.FeedbackChatIDs) > 0 || len(cfg.FeedbackChatIDs) == 0 {
			cfg.FeedbackChatIDs = latestCfg.FeedbackChatIDs
		}
		if cfg.AppID == "" {
			cfg.AppID = latestCfg.AppID
		}
	}
	if !f.isFeedbackChat(cfg, chatID) {
		return OutboundReceipt{}, errors.New("目标群未配置在只读反馈群（feedback_chat_ids）中，已拒绝外发")
	}

	f.mu.RLock()
	appID := strings.TrimSpace(cfg.AppID)
	if appID == "" {
		appID = strings.TrimSpace(f.activeCfg.AppID)
	}
	botOpenID := strings.TrimSpace(f.botOpenID)
	ownSent := f.isOwnSentMessageLocked(replyToMessageID) || f.hasFeedbackBotMessageLocked(appID, chatID, replyToMessageID)
	meta, hasMeta := f.feedbackMsgChats[replyToMessageID]
	f.mu.RUnlock()

	if ownSent || f.isPersistedOwnFeishuMessage(f.db(), appID, chatID, replyToMessageID) {
		return OutboundReceipt{}, errors.New("目标消息为机器人自身发出的消息，已拒绝外发")
	}
	if hasMeta {
		if meta.chatID != "" && meta.chatID != chatID {
			return OutboundReceipt{}, errors.New("目标消息 ID 与指定群 ID 不匹配，已拒绝外发")
		}
		if botOpenID != "" && meta.senderOpenID != "" && meta.senderOpenID == botOpenID {
			return OutboundReceipt{}, errors.New("目标消息为机器人自身发出的消息，已拒绝外发")
		}
	} else {
		fetched, isBot, isOwnBot, found := f.fetchFeedbackReplyTargetMeta(ctx, client, chatID, replyToMessageID, appID, botOpenID)
		if ctx.Err() != nil {
			return OutboundReceipt{}, ctx.Err()
		}
		if found {
			if fetched.chatID != "" && fetched.chatID != chatID {
				return OutboundReceipt{}, errors.New("目标消息 ID 与指定群 ID 不匹配，已拒绝外发")
			}
			if isBot {
				if isOwnBot {
					return OutboundReceipt{}, errors.New("目标消息为机器人自身发出的消息，已拒绝外发")
				}
				return OutboundReceipt{}, errors.New("目标消息为机器人或应用发出的消息，已拒绝外发")
			}
			meta = fetched
			hasMeta = true
			if meta.chatID == chatID {
				f.recordFeedbackMessage(replyToMessageID, meta.chatID, meta.senderOpenID, meta.senderName)
			}
		}
	}

	var opt FeishuFeedbackReplyOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	outboundText := text
	if hasMeta && !opt.NoMention {
		outboundText = prependFeishuTextMention(outboundText, meta.senderOpenID, meta.senderName)
	}

	contentStr, err := marshalJSONNoEscapeHTML(map[string]string{"text": outboundText})
	if err != nil {
		return OutboundReceipt{}, err
	}
	if opt.BeforeSend != nil {
		if err := opt.BeforeSend(); err != nil {
			return OutboundReceipt{}, err
		}
	}
	sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req := larkim.NewReplyMessageReqBuilder().
		MessageId(replyToMessageID).
		Body(larkim.NewReplyMessageReqBodyBuilder().
			MsgType("text").
			Content(contentStr).
			Build()).
		Build()
	resp, err := client.Im.V1.Message.Reply(sctx, req)
	if err != nil {
		return OutboundReceipt{}, integration.OutboundUnknown(err) // sent or not, no answer says
	}
	if !resp.Success() {
		return OutboundReceipt{}, fmt.Errorf("feishu feedback reply failed: code=%d msg=%s", resp.Code, resp.Msg)
	}
	var sentID, sentRootID, sentThreadID string
	if resp.Data != nil {
		sentID = strings.TrimSpace(deref(resp.Data.MessageId))
		sentRootID = strings.TrimSpace(deref(resp.Data.RootId))
		sentThreadID = strings.TrimSpace(deref(resp.Data.ThreadId))
	}
	if sentID != "" {
		f.recordSentCard(sentID, text)
	}
	f.recordFeedbackThreadParticipation(cfg, chatID, sentThreadID, firstNonEmpty(sentRootID, replyToMessageID), sentID, f.now())
	if f.mgr != nil {
		f.mgr.recordActivity(feishuKind)
	}
	log.Printf("feishu-ws: confirmed feedback reply sent chat=%s reply_to=%s msg=%s", maskIdentifier(chatID), maskIdentifier(replyToMessageID), maskIdentifier(sentID))
	return OutboundReceipt{
		Kind:       feishuKind,
		ChatID:     chatID,
		ExternalID: sentID,
	}, nil
}

func classifyFeishuBotSender(sender *larkim.Sender, appID, botOpenID string) (isBot, isOwnBot bool) {
	if sender == nil {
		return false, false
	}
	st := strings.ToLower(strings.TrimSpace(deref(sender.SenderType)))
	idType := strings.ToLower(strings.TrimSpace(deref(sender.IdType)))
	id := strings.TrimSpace(deref(sender.Id))
	openBotID := strings.TrimSpace(deref(sender.OpenBotId))

	if botOpenID != "" && ((id != "" && id == botOpenID) || (openBotID != "" && openBotID == botOpenID)) {
		return true, true
	}
	if appID != "" && id != "" && id == appID {
		return true, true
	}
	if st == "app" || st == "bot" || idType == "app_id" || openBotID != "" {
		return true, false
	}
	return false, false
}

func (f *FeishuAdapter) fetchFeedbackReplyTargetMeta(ctx context.Context, client *larksdk.Client, targetChatID, replyToMessageID, appID, botOpenID string) (meta feishuFeedbackMsgMeta, isBot, isOwnBot, found bool) {
	if client == nil || strings.TrimSpace(replyToMessageID) == "" {
		return feishuFeedbackMsgMeta{}, false, false, false
	}
	timeout := feishuFeedbackMetaFetchTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	lookupCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	items, err := f.fetchMessageItems(lookupCtx, client, replyToMessageID)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("feishu-ws: fetch feedback target message %s failed (degrading): %v", maskIdentifier(replyToMessageID), err)
		}
		return feishuFeedbackMsgMeta{}, false, false, false
	}
	item := findFeishuMessageItem(items, replyToMessageID)
	if item == nil {
		return feishuFeedbackMsgMeta{}, false, false, false
	}

	msgChatID := strings.TrimSpace(deref(item.ChatId))
	if msgChatID != "" && targetChatID != "" && msgChatID != targetChatID {
		return feishuFeedbackMsgMeta{chatID: msgChatID}, false, false, true
	}
	isBot, isOwnBot = classifyFeishuBotSender(item.Sender, appID, botOpenID)
	if isBot {
		return feishuFeedbackMsgMeta{chatID: msgChatID}, true, isOwnBot, true
	}

	var senderOpenID, senderName string
	if item.Sender != nil {
		id := strings.TrimSpace(deref(item.Sender.Id))
		idType := strings.ToLower(strings.TrimSpace(deref(item.Sender.IdType)))
		if id != "" && (idType == "" || idType == "open_id" || strings.HasPrefix(id, "ou_")) {
			senderOpenID = sanitizeFeishuMentionOpenID(id)
		}
		senderName = strings.TrimSpace(deref(item.Sender.SenderName))
		if senderName == "" && item.Sender.SenderI18nNames != nil {
			for _, cand := range []*string{item.Sender.SenderI18nNames.ZhCn, item.Sender.SenderI18nNames.EnUs, item.Sender.SenderI18nNames.JaJp} {
				if name := strings.TrimSpace(deref(cand)); name != "" {
					senderName = name
					break
				}
			}
		}
		if senderName == "" && senderOpenID != "" {
			senderName = f.resolveSenderName(lookupCtx, client, senderOpenID)
		}
	}
	return feishuFeedbackMsgMeta{
		chatID:       msgChatID,
		senderOpenID: senderOpenID,
		senderName:   senderName,
	}, false, false, true
}

func (f *FeishuAdapter) hasFeedbackBotMessageLocked(appID, chatID, messageID string) bool {
	if len(f.feedbackThreads) == 0 || chatID == "" || messageID == "" {
		return false
	}
	if _, ok := f.feedbackThreads[feishuGroupThreadKey{appID: appID, chatID: chatID, kind: feishuGroupRefBotMsg, refID: messageID}]; ok {
		return true
	}
	if appID != "" {
		if _, ok := f.feedbackThreads[feishuGroupThreadKey{appID: "", chatID: chatID, kind: feishuGroupRefBotMsg, refID: messageID}]; ok {
			return true
		}
		return false
	}
	for k := range f.feedbackThreads {
		if k.chatID == chatID && k.kind == feishuGroupRefBotMsg && k.refID == messageID {
			return true
		}
	}
	return false
}

func (f *FeishuAdapter) memoryOriginCap() int {
	if f != nil && f.maxMemoryOrigins > 0 {
		return f.maxMemoryOrigins
	}
	return feishuMaxMemoryOrigins
}

func (f *FeishuAdapter) now() time.Time {
	if f != nil && f.nowFn != nil {
		return f.nowFn()
	}
	return time.Now()
}

func (f *FeishuAdapter) isOwnSentMessageLocked(messageID string) bool {
	messageID = strings.TrimSpace(messageID)
	if f == nil || messageID == "" || len(f.sentCards) == 0 {
		return false
	}
	_, ok := f.sentCards[messageID]
	return ok
}

func (f *FeishuAdapter) activeFeedbackThreadTTL() time.Duration {
	if f != nil && f.feedbackThreadTTL > 0 {
		return f.feedbackThreadTTL
	}
	return feishuFeedbackThreadTTL
}

func (f *FeishuAdapter) memoryFeedbackThreadCap() int {
	if f != nil && f.maxMemoryFeedbackThread > 0 {
		return f.maxMemoryFeedbackThread
	}
	return feishuMaxMemoryFeedbackThread
}

func (f *FeishuAdapter) promoteFeedbackThreadLocked(key feishuGroupThreadKey) {
	if idx := slices.Index(f.feedbackThreadOrder, key); idx >= 0 && idx < len(f.feedbackThreadOrder)-1 {
		copy(f.feedbackThreadOrder[idx:], f.feedbackThreadOrder[idx+1:])
		f.feedbackThreadOrder[len(f.feedbackThreadOrder)-1] = key
	}
}

func (f *FeishuAdapter) pruneExpiredFeedbackThreadsLocked(now time.Time, ttl time.Duration) {
	if len(f.feedbackThreads) == 0 {
		return
	}
	if ttl <= 0 {
		clear(f.feedbackThreads)
		f.feedbackThreadOrder = f.feedbackThreadOrder[:0]
		return
	}
	kept := f.feedbackThreadOrder[:0]
	for _, k := range f.feedbackThreadOrder {
		ts, ok := f.feedbackThreads[k]
		if !ok || now.Sub(ts) >= ttl {
			delete(f.feedbackThreads, k)
			continue
		}
		kept = append(kept, k)
	}
	f.feedbackThreadOrder = kept
}

func (f *FeishuAdapter) rememberFeedbackThreadLocked(appID, chatID, kind, refID string, at time.Time, memCap int, ttl time.Duration) {
	appID = strings.TrimSpace(appID)
	chatID = strings.TrimSpace(chatID)
	kind = strings.TrimSpace(kind)
	refID = strings.TrimSpace(refID)
	if chatID == "" || kind == "" || refID == "" {
		return
	}
	if memCap <= 0 {
		memCap = feishuMaxMemoryFeedbackThread
	}
	if at.IsZero() {
		at = f.now()
	}
	if f.feedbackThreads == nil {
		f.feedbackThreads = map[feishuGroupThreadKey]time.Time{}
	}
	f.pruneExpiredFeedbackThreadsLocked(at, ttl)
	key := feishuGroupThreadKey{
		appID:  appID,
		chatID: chatID,
		kind:   kind,
		refID:  refID,
	}
	if _, exists := f.feedbackThreads[key]; exists {
		f.feedbackThreads[key] = at
		f.promoteFeedbackThreadLocked(key)
		return
	}
	f.feedbackThreads[key] = at
	f.feedbackThreadOrder = append(f.feedbackThreadOrder, key)
	for len(f.feedbackThreadOrder) > memCap {
		drop := f.feedbackThreadOrder[0]
		f.feedbackThreadOrder = f.feedbackThreadOrder[1:]
		delete(f.feedbackThreads, drop)
	}
}

func (f *FeishuAdapter) findFeedbackThreadKeyLocked(appID, chatID, kind, refID string, now time.Time, ttl time.Duration) (feishuGroupThreadKey, bool) {
	if len(f.feedbackThreads) == 0 || chatID == "" || kind == "" || refID == "" || ttl <= 0 {
		return feishuGroupThreadKey{}, false
	}
	valid := func(ts time.Time, ok bool) bool {
		return ok && now.Sub(ts) < ttl
	}
	exact := feishuGroupThreadKey{appID: appID, chatID: chatID, kind: kind, refID: refID}
	if ts, ok := f.feedbackThreads[exact]; valid(ts, ok) {
		return exact, true
	}
	if appID != "" {
		emptyApp := feishuGroupThreadKey{appID: "", chatID: chatID, kind: kind, refID: refID}
		if ts, ok := f.feedbackThreads[emptyApp]; valid(ts, ok) {
			return emptyApp, true
		}
		return feishuGroupThreadKey{}, false
	}
	for k, ts := range f.feedbackThreads {
		if k.chatID == chatID && k.kind == kind && k.refID == refID && valid(ts, true) {
			return k, true
		}
	}
	return feishuGroupThreadKey{}, false
}

func (f *FeishuAdapter) recordFeedbackThreadParticipation(cfg FeishuConfig, chatID, threadID, rootID, botMsgID string, at time.Time) {
	chatID = strings.TrimSpace(chatID)
	threadID = strings.TrimSpace(threadID)
	rootID = strings.TrimSpace(rootID)
	botMsgID = strings.TrimSpace(botMsgID)
	if chatID == "" {
		return
	}
	type item struct {
		kind  string
		refID string
	}
	var items []item
	if threadID != "" {
		items = append(items, item{kind: feishuGroupRefThread, refID: threadID})
	}
	if rootID != "" {
		items = append(items, item{kind: feishuGroupRefRoot, refID: rootID})
	}
	if botMsgID != "" {
		items = append(items, item{kind: feishuGroupRefBotMsg, refID: botMsgID})
	}
	if len(items) == 0 {
		return
	}
	if at.IsZero() {
		at = f.now()
	}
	memCap := f.memoryFeedbackThreadCap()
	ttl := f.activeFeedbackThreadTTL()
	f.mu.Lock()
	appID := strings.TrimSpace(cfg.AppID)
	if appID == "" {
		appID = strings.TrimSpace(f.activeCfg.AppID)
	}
	for _, it := range items {
		f.rememberFeedbackThreadLocked(appID, chatID, it.kind, it.refID, at, memCap, ttl)
	}
	f.mu.Unlock()
}

func (f *FeishuAdapter) allowFeedbackThreadFollowUp(cfg FeishuConfig, chatID, threadID, rootID, parentID string) bool {
	if !cfg.FeedbackThreadFollowUp {
		return false
	}
	chatID = strings.TrimSpace(chatID)
	threadID = strings.TrimSpace(threadID)
	rootID = strings.TrimSpace(rootID)
	parentID = strings.TrimSpace(parentID)
	if chatID == "" || (threadID == "" && rootID == "" && parentID == "") {
		return false
	}
	now := f.now()
	ttl := f.activeFeedbackThreadTTL()

	type ref struct {
		kind  string
		refID string
	}
	var refs [4]ref
	n := 0
	if threadID != "" {
		refs[n] = ref{feishuGroupRefThread, threadID}
		n++
	}
	if rootID != "" {
		refs[n] = ref{feishuGroupRefRoot, rootID}
		n++
	}
	if parentID != "" {
		refs[n] = ref{feishuGroupRefBotMsg, parentID}
		n++
		if parentID != rootID {
			refs[n] = ref{feishuGroupRefRoot, parentID}
			n++
		}
	}

	f.mu.RLock()
	appID := strings.TrimSpace(cfg.AppID)
	if appID == "" {
		appID = strings.TrimSpace(f.activeCfg.AppID)
	}
	var matched [4]feishuGroupThreadKey
	m := 0
	for _, r := range refs[:n] {
		if k, ok := f.findFeedbackThreadKeyLocked(appID, chatID, r.kind, r.refID, now, ttl); ok {
			matched[m] = k
			m++
		}
	}
	f.mu.RUnlock()
	if m == 0 {
		return false
	}

	// Promote matched keys in LRU order without modifying their timestamps
	// (non-sliding TTL: only explicit @Calico or bot replies refresh expiry).
	f.mu.Lock()
	for _, k := range matched[:m] {
		if ts, ok := f.feedbackThreads[k]; ok && now.Sub(ts) < ttl {
			f.promoteFeedbackThreadLocked(k)
		}
	}
	f.mu.Unlock()
	return true
}

func (f *FeishuAdapter) memoryGroupThreadCap() int {
	if f != nil && f.maxMemoryGroupThreads > 0 {
		return f.maxMemoryGroupThreads
	}
	return feishuMaxMemoryGroupThreads
}

func (f *FeishuAdapter) rememberGroupThreadLocked(appID, chatID, kind, refID string, memCap int) {
	appID = strings.TrimSpace(appID)
	chatID = strings.TrimSpace(chatID)
	kind = strings.TrimSpace(kind)
	refID = strings.TrimSpace(refID)
	if chatID == "" || kind == "" || refID == "" {
		return
	}
	if memCap <= 0 {
		memCap = feishuMaxMemoryGroupThreads
	}
	if f.groupThreads == nil {
		f.groupThreads = map[feishuGroupThreadKey]struct{}{}
	}
	key := feishuGroupThreadKey{
		appID:  appID,
		chatID: chatID,
		kind:   kind,
		refID:  refID,
	}
	if _, exists := f.groupThreads[key]; exists {
		if idx := slices.Index(f.groupThreadOrder, key); idx >= 0 && idx < len(f.groupThreadOrder)-1 {
			copy(f.groupThreadOrder[idx:], f.groupThreadOrder[idx+1:])
			f.groupThreadOrder[len(f.groupThreadOrder)-1] = key
		}
		return
	}
	f.groupThreads[key] = struct{}{}
	f.groupThreadOrder = append(f.groupThreadOrder, key)
	for len(f.groupThreadOrder) > memCap {
		drop := f.groupThreadOrder[0]
		f.groupThreadOrder = f.groupThreadOrder[1:]
		delete(f.groupThreads, drop)
	}
}

func (f *FeishuAdapter) hasGroupThreadKeyInMemoryLocked(appID, chatID, kind, refID string) bool {
	if len(f.groupThreads) == 0 || chatID == "" || kind == "" || refID == "" {
		return false
	}
	if _, ok := f.groupThreads[feishuGroupThreadKey{appID: appID, chatID: chatID, kind: kind, refID: refID}]; ok {
		return true
	}
	if appID != "" {
		if _, ok := f.groupThreads[feishuGroupThreadKey{appID: "", chatID: chatID, kind: kind, refID: refID}]; ok {
			return true
		}
		return false
	}
	for k := range f.groupThreads {
		if k.chatID == chatID && k.kind == kind && k.refID == refID {
			return true
		}
	}
	return false
}

func (f *FeishuAdapter) recordGroupParticipation(cfg FeishuConfig, chatID, threadID, rootID, botMsgID string, at time.Time) {
	chatID = strings.TrimSpace(chatID)
	threadID = strings.TrimSpace(threadID)
	rootID = strings.TrimSpace(rootID)
	botMsgID = strings.TrimSpace(botMsgID)
	if chatID == "" || f.isFeedbackChat(cfg, chatID) {
		return
	}
	type item struct {
		kind  string
		refID string
	}
	var items []item
	if threadID != "" {
		items = append(items, item{kind: feishuGroupRefThread, refID: threadID})
	}
	if rootID != "" {
		items = append(items, item{kind: feishuGroupRefRoot, refID: rootID})
	}
	if botMsgID != "" {
		items = append(items, item{kind: feishuGroupRefBotMsg, refID: botMsgID})
	}
	if len(items) == 0 {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	memCap := f.memoryGroupThreadCap()
	f.mu.Lock()
	appID := strings.TrimSpace(cfg.AppID)
	if appID == "" {
		appID = strings.TrimSpace(f.activeCfg.AppID)
	}
	for _, it := range items {
		f.rememberGroupThreadLocked(appID, chatID, it.kind, it.refID, memCap)
	}
	f.groupThreadPersistCount += len(items)
	shouldPrune := f.groupThreadPersistCount >= feishuGroupThreadPruneInterval
	if shouldPrune {
		f.groupThreadPersistCount = 0
	}
	f.mu.Unlock()

	if db := f.db(); db != nil {
		if appID == "" {
			appID = f.savedAppID(db)
		}
		ts := at.Unix()
		for _, it := range items {
			if err := saveFeishuGroupThread(db, FeishuGroupThreadRecord{
				AppID:     appID,
				ChatID:    chatID,
				Kind:      it.kind,
				RefID:     it.refID,
				UpdatedAt: ts,
			}); err != nil {
				log.Printf("feishu-ws: save group thread (%s/%s): %v", it.kind, maskIdentifier(it.refID), err)
			}
		}
		if shouldPrune {
			if _, err := pruneFeishuGroupThreads(db, feishuMaxPersistedGroupThreads); err != nil {
				log.Printf("feishu-ws: prune group threads: %v", err)
			}
		}
	}
}

func (f *FeishuAdapter) isPersistedOwnFeishuMessage(db *sql.DB, appID, chatID, messageID string) bool {
	if db == nil || f.sp == nil {
		return false
	}
	messageID = strings.TrimSpace(messageID)
	chatID = strings.TrimSpace(chatID)
	if messageID == "" || chatID == "" {
		return false
	}
	rec, err := getIntegrationMessageByExternal(db, feishuKind, messageID)
	if err != nil || rec == nil || strings.TrimSpace(rec.EntryID) == "" {
		return false
	}
	if recChat := strings.TrimSpace(rec.ChatID); recChat != "" && recChat != chatID {
		return false
	}
	f.sp.mu.Lock()
	var isOutbound bool
	var originEntryID string
	if e := f.sp.findEntryLocked(rec.EntryID); e != nil && e.Role != "user" {
		isOutbound = true
		if e.Re != nil {
			originEntryID = strings.TrimSpace(e.Re.Entry)
		}
	}
	f.sp.mu.Unlock()
	if !isOutbound {
		return false
	}
	if appID != "" && originEntryID != "" {
		var originAppID string
		if err := db.QueryRow(`SELECT app_id FROM feishu_origins WHERE entry_id=? LIMIT 1`, originEntryID).Scan(&originAppID); err == nil {
			if originAppID = strings.TrimSpace(originAppID); originAppID != "" && originAppID != appID {
				return false
			}
		}
	}
	return true
}

func (f *FeishuAdapter) allowGroupThreadFollowUp(cfg FeishuConfig, chatID, senderOpenID, threadID, rootID, parentID string) bool {
	if !f.allowSender(cfg, senderOpenID) {
		return false
	}
	chatID = strings.TrimSpace(chatID)
	if chatID == "" || f.isFeedbackChat(cfg, chatID) {
		return false
	}
	threadID = strings.TrimSpace(threadID)
	rootID = strings.TrimSpace(rootID)
	parentID = strings.TrimSpace(parentID)
	if threadID == "" && rootID == "" && parentID == "" {
		return false
	}

	appID := strings.TrimSpace(cfg.AppID)
	f.mu.RLock()
	if appID == "" {
		appID = strings.TrimSpace(f.activeCfg.AppID)
	}
	inMem := (threadID != "" && f.hasGroupThreadKeyInMemoryLocked(appID, chatID, feishuGroupRefThread, threadID)) ||
		(rootID != "" && f.hasGroupThreadKeyInMemoryLocked(appID, chatID, feishuGroupRefRoot, rootID)) ||
		(parentID != "" && f.hasGroupThreadKeyInMemoryLocked(appID, chatID, feishuGroupRefBotMsg, parentID))
	f.mu.RUnlock()
	if inMem {
		return true
	}

	db := f.db()
	if db == nil {
		return false
	}
	if appID == "" {
		appID = f.savedAppID(db)
	}

	warm := func(kind, refID string) bool {
		if kind != "" && refID != "" {
			memCap := f.memoryGroupThreadCap()
			f.mu.Lock()
			f.rememberGroupThreadLocked(appID, chatID, kind, refID, memCap)
			f.mu.Unlock()
		}
		return true
	}

	if threadID != "" {
		if ok, err := hasFeishuGroupThread(db, appID, chatID, feishuGroupRefThread, threadID); err == nil && ok {
			return warm(feishuGroupRefThread, threadID)
		}
	}
	if rootID != "" {
		if ok, err := hasFeishuGroupThread(db, appID, chatID, feishuGroupRefRoot, rootID); err == nil && ok {
			return warm(feishuGroupRefRoot, rootID)
		}
	}
	if parentID != "" {
		if ok, err := hasFeishuGroupThread(db, appID, chatID, feishuGroupRefBotMsg, parentID); err == nil && ok {
			return warm(feishuGroupRefBotMsg, parentID)
		}
	}
	if threadID != "" || rootID != "" {
		if ok, err := hasFeishuGroupOrigin(db, appID, chatID, threadID, rootID); err == nil && ok {
			if threadID != "" {
				warm(feishuGroupRefThread, threadID)
			}
			if rootID != "" {
				warm(feishuGroupRefRoot, rootID)
			}
			return true
		}
	}
	if parentID != "" && f.isPersistedOwnFeishuMessage(db, appID, chatID, parentID) {
		return warm(feishuGroupRefBotMsg, parentID)
	}
	return false
}

func (f *FeishuAdapter) db() *sql.DB {
	if f == nil {
		return nil
	}
	if f.mgr != nil && f.mgr.db != nil {
		return f.mgr.db
	}
	if f.sp != nil {
		return f.sp.db
	}
	return nil
}

// readDB is the read-only pool over the same file, which no write holds up
// (db is one connection); db itself where there is none.
func (f *FeishuAdapter) readDB() *sql.DB {
	if db := f.db(); f == nil || f.sp == nil || f.sp.roDB == nil || db != f.sp.db {
		return db
	}
	return f.sp.roDB
}

func (f *FeishuAdapter) savedAppID(db *sql.DB) string {
	f.mu.RLock()
	id := strings.TrimSpace(f.activeCfg.AppID)
	f.mu.RUnlock()
	if id != "" {
		return id
	}
	if db != nil {
		var rawCfg string
		if db.QueryRow(`SELECT config FROM integrations WHERE kind=? LIMIT 1`, feishuKind).Scan(&rawCfg) == nil {
			if cfg := parseFeishuConfig(json.RawMessage(rawCfg)); cfg.AppID != "" {
				return cfg.AppID
			}
		}
	}
	if f.mgr != nil && f.mgr.secrets != nil {
		if secID := strings.TrimSpace(f.mgr.secrets.Get(feishuKind)["app_id"]); secID != "" {
			return secID
		}
	}
	return ""
}

func feishuRouteFromRecord(rec FeishuOriginRecord) feishuRoute {
	var at time.Time
	if rec.CreatedAt > 0 {
		at = time.Unix(rec.CreatedAt, 0)
	}
	return feishuRoute{
		at:        at,
		chatID:    rec.ChatID,
		chatType:  rec.ChatType,
		messageID: rec.MessageID,
		rootID:    rec.RootID,
		threadID:  rec.ThreadID,
		openID:    rec.OpenID,
	}
}

func (f *FeishuAdapter) rehydrateOrigins(appID string) {
	db := f.db()
	if db == nil {
		return
	}
	appID = strings.TrimSpace(appID)
	if appID == "" {
		appID = f.savedAppID(db)
	}
	if _, err := pruneFeishuOrigins(db, feishuMaxPersistedOrigins); err != nil {
		log.Printf("feishu-ws: prune origins on boot: %v", err)
	}
	memCap := f.memoryOriginCap()
	recs, err := loadFeishuOrigins(db, appID, memCap)
	if err != nil {
		log.Printf("feishu-ws: rehydrate origins: %v", err)
	}
	if _, err := pruneFeishuGroupThreads(db, feishuMaxPersistedGroupThreads); err != nil {
		log.Printf("feishu-ws: prune group threads on boot: %v", err)
	}
	groupThreadCap := f.memoryGroupThreadCap()
	threadRecs, terr := loadFeishuGroupThreads(db, appID, groupThreadCap)
	if terr != nil {
		log.Printf("feishu-ws: rehydrate group threads: %v", terr)
	}
	if len(recs) == 0 && len(threadRecs) == 0 {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.origins == nil {
		f.origins = map[string]feishuRoute{}
	}
	for _, rec := range recs {
		r := feishuRouteFromRecord(rec)
		if _, exists := f.origins[rec.EntryID]; !exists {
			f.originOrder = append(f.originOrder, rec.EntryID)
			if len(f.originOrder) > memCap {
				drop := f.originOrder[0]
				f.originOrder = f.originOrder[1:]
				delete(f.origins, drop)
			}
		}
		f.origins[rec.EntryID] = r
		if r.chatID != "" {
			if f.lastInbound.chatID == "" || !r.at.Before(f.lastInbound.at) {
				f.lastInbound = r
			}
			if isFeishuFallbackSafeP2P(r) && (f.lastP2P.chatID == "" || !r.at.Before(f.lastP2P.at)) {
				f.lastP2P = r
			}
			if r.chatType == "group" {
				f.rememberGroupThreadLocked(rec.AppID, r.chatID, feishuGroupRefThread, r.threadID, groupThreadCap)
				f.rememberGroupThreadLocked(rec.AppID, r.chatID, feishuGroupRefRoot, nonEmpty(r.rootID, r.messageID), groupThreadCap)
			}
		}
	}
	for _, trec := range threadRecs {
		f.rememberGroupThreadLocked(trec.AppID, trec.ChatID, trec.Kind, trec.RefID, groupThreadCap)
	}
}

func (r feishuRoute) originRecord(appID string) FeishuOriginRecord {
	return FeishuOriginRecord{
		AppID: appID, ChatID: r.chatID, ChatType: r.chatType, MessageID: r.messageID,
		RootID: r.rootID, ThreadID: r.threadID, OpenID: r.openID, CreatedAt: r.at.Unix(),
	}
}

func (f *FeishuAdapter) bindEntryOrigin(entryID string, r feishuRoute) {
	f.rememberEntryOrigin(entryID, r, true)
}

func (f *FeishuAdapter) rememberEntryOrigin(entryID string, r feishuRoute, persist bool) {
	entryID = strings.TrimSpace(entryID)
	if entryID == "" || r.chatID == "" {
		return
	}
	if r.at.IsZero() {
		r.at = time.Now()
	}
	f.cacheOrigin(entryID, r)
	f.mu.Lock()
	cfg := f.activeCfg
	appID := strings.TrimSpace(cfg.AppID)
	f.originPersistCount++
	shouldPrune := f.originPersistCount%feishuOriginPruneInterval == 0
	f.mu.Unlock()

	if db := f.db(); db != nil {
		if persist {
			if appID == "" {
				appID = f.savedAppID(db)
			}
			record := r.originRecord(appID)
			record.EntryID = entryID
			if err := saveFeishuOrigin(db, record); err != nil {
				log.Printf("feishu-ws: save origin (%s): %v", entryID, err)
			}
		}
		if shouldPrune {
			if _, err := pruneFeishuOrigins(db, feishuMaxPersistedOrigins); err != nil {
				log.Printf("feishu-ws: prune origins: %v", err)
			}
		}
	}
	if r.chatType == "group" && !f.isFeedbackChat(cfg, r.chatID) {
		f.recordGroupParticipation(cfg, r.chatID, r.threadID, nonEmpty(r.rootID, r.messageID), "", r.at)
	}
}

func (f *FeishuAdapter) lookupFirstOrigin(candidates []string, appID string) (feishuRoute, bool) {
	if f == nil || len(candidates) == 0 {
		return feishuRoute{}, false
	}
	f.mu.RLock()
	curAppID := strings.TrimSpace(appID)
	if curAppID == "" {
		curAppID = strings.TrimSpace(f.activeCfg.AppID)
	}
	for _, eid := range candidates {
		if r, ok := f.origins[eid]; ok && r.chatID != "" {
			f.mu.RUnlock()
			return r, true
		}
	}
	f.mu.RUnlock()

	db := f.readDB()
	if db == nil {
		return feishuRoute{}, false
	}
	for _, eid := range candidates {
		rec, err := getFeishuOrigin(db, eid, curAppID)
		if err != nil || rec == nil || rec.ChatID == "" {
			continue
		}
		r := feishuRouteFromRecord(*rec)
		f.cacheOrigin(eid, r)
		return r, true
	}
	return feishuRoute{}, false
}

func (f *FeishuAdapter) cacheOrigin(eid string, r feishuRoute) {
	memCap := f.memoryOriginCap()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.origins == nil {
		f.origins = map[string]feishuRoute{}
	}
	if _, exists := f.origins[eid]; !exists {
		f.originOrder = append(f.originOrder, eid)
		for len(f.originOrder) > memCap {
			drop := f.originOrder[0]
			f.originOrder = f.originOrder[1:]
			delete(f.origins, drop)
		}
	}
	f.origins[eid] = r
}

// lookupOrigins finds the routes of several entries, those not in memory in
// one read.
func (f *FeishuAdapter) lookupOrigins(ids []string) map[string]feishuRoute {
	out := make(map[string]feishuRoute, len(ids))
	var missing []string
	f.mu.RLock()
	appID := strings.TrimSpace(f.activeCfg.AppID)
	for _, id := range ids {
		if r, ok := f.origins[id]; ok && r.chatID != "" {
			out[id] = r
		} else {
			missing = append(missing, id)
		}
	}
	f.mu.RUnlock()
	db := f.readDB()
	if len(missing) == 0 || db == nil {
		return out
	}
	recs, err := getFeishuOrigins(db, missing, appID)
	if err != nil {
		log.Printf("feishu: read origins: %v", err)
	}
	for id, rec := range recs {
		if rec.ChatID != "" {
			out[id] = feishuRouteFromRecord(rec)
			f.cacheOrigin(id, out[id])
		}
	}
	return out
}

func entryOriginCandidatesNoSuperLock(e *Entry) []string {
	if e == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if e.Re != nil && e.Re.Entry != "" {
		add(e.Re.Entry)
	}
	for _, id := range e.feishuOriginChain {
		add(id)
	}
	return out
}

// resolveOriginForEntry resolves the originating Feishu route for an outbound
// reply entry by walking e.Re (including worker reports via worker.OriginEntry
// and reply chains) against both the in-memory cache and persisted feishu_origins.
// Must NOT be called while holding f.mu (it acquires f.sp.mu briefly).
func (f *FeishuAdapter) resolveOriginForEntry(e *Entry, appID string) (feishuRoute, bool) {
	if f == nil || e == nil {
		return feishuRoute{}, false
	}
	var candidates []string
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			candidates = append(candidates, id)
		}
	}
	if f.sp != nil && e.Re != nil {
		f.sp.mu.Lock()
		chain := f.sp.replyOriginChainLocked(e.Re, "", e.At)
		f.sp.mu.Unlock()
		for _, id := range chain {
			add(id)
		}
	}
	for _, id := range entryOriginCandidatesNoSuperLock(e) {
		add(id)
	}
	if len(candidates) == 0 {
		return feishuRoute{}, false
	}
	return f.lookupFirstOrigin(candidates, appID)
}

func (f *FeishuAdapter) recordSentCard(msgID, text string) {
	msgID = strings.TrimSpace(msgID)
	text = strings.TrimSpace(text)
	if msgID == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sentCards == nil {
		f.sentCards = map[string]string{}
	}
	if _, exists := f.sentCards[msgID]; !exists {
		f.sentCardOrder = append(f.sentCardOrder, msgID)
		if len(f.sentCardOrder) > feishuMaxTrackedOrigins {
			drop := f.sentCardOrder[0]
			f.sentCardOrder = f.sentCardOrder[1:]
			delete(f.sentCards, drop)
		}
		f.sentCards[msgID] = text
	} else if text != "" {
		f.sentCards[msgID] = text
	}
}

// ShouldInstantSync reports whether Calico's reply should be mirrored immediately
// to Feishu (bypassing the 20s notification batch and 75s browser-seen silence).
// Callers holding sp.mu pass reFromFeishu so this method never locks sp.mu.
func (f *FeishuAdapter) ShouldInstantSync(e *Entry, reFromFeishu bool) bool {
	if f == nil || e == nil || f.mgr == nil {
		return false
	}
	if e.replyChannel != "" && e.replyChannel != feishuKind {
		return false
	}
	f.mgr.mu.Lock()
	rec := f.mgr.records[feishuKind]
	f.mgr.mu.Unlock()
	if !rec.Enabled {
		return false
	}
	fc := parseFeishuConfig(rec.Config)
	if !fc.InstantChatSync {
		return false
	}
	if !f.IsConfigured(IntegrationConfig{Kind: feishuKind, Config: rec.Config, Secrets: f.mgr.secrets.Get(feishuKind)}) {
		return false
	}

	if reFromFeishu {
		return true
	}

	if candidates := entryOriginCandidatesNoSuperLock(e); len(candidates) > 0 {
		if _, ok := f.lookupFirstOrigin(candidates, fc.AppID); ok {
			return true
		}
	}

	f.mu.RLock()
	last := f.lastInbound
	f.mu.RUnlock()

	if !last.at.IsZero() && isFeishuFallbackSafeP2P(last) && time.Since(last.at) <= feishuInstantSyncWindow {
		return true
	}
	return false
}

// CanSendFallback reports whether Feishu WS is enabled and configured to take
// over outbound async notifications from legacy lark-cli.
func (f *FeishuAdapter) CanSendFallback() bool {
	if f == nil || f.mgr == nil {
		return false
	}
	f.mgr.mu.Lock()
	rec := f.mgr.records[feishuKind]
	f.mgr.mu.Unlock()
	if !rec.Enabled {
		return false
	}
	cfg := IntegrationConfig{Kind: feishuKind, Config: rec.Config, Secrets: f.mgr.secrets.Get(feishuKind)}
	if !f.IsConfigured(cfg) {
		return false
	}
	fc := parseFeishuConfig(rec.Config)
	f.mu.RLock()
	hasChat := isFeishuFallbackSafeP2P(f.lastInbound) || isFeishuFallbackSafeP2P(f.lastP2P)
	f.mu.RUnlock()
	return len(fc.AllowOpenIDs) > 0 || hasChat
}

func (f *FeishuAdapter) sdkClientForOutbound() (*larksdk.Client, FeishuConfig, error) {
	f.mu.RLock()
	c := f.activeClient
	cfg := f.activeCfg
	f.mu.RUnlock()
	if c != nil {
		return c, cfg, nil
	}
	if f.mgr == nil {
		return nil, cfg, errors.New("feishu integration not initialized")
	}
	f.mgr.mu.Lock()
	rec := f.mgr.records[feishuKind]
	f.mgr.mu.Unlock()
	cfg = parseFeishuConfig(rec.Config)
	sec := f.mgr.secrets.Get(feishuKind)
	if cfg.AppID == "" {
		cfg.AppID = strings.TrimSpace(sec["app_id"])
	}
	secret := strings.TrimSpace(sec["app_secret"])
	if cfg.AppID == "" || secret == "" {
		return nil, cfg, errors.New("feishu credentials not configured")
	}
	return f.newSDKClient(cfg.AppID, secret, cfg.Region), cfg, nil
}

func (f *FeishuAdapter) targetForEntry(e *Entry, cfg FeishuConfig) (recvType, recvID, replyMsgID string) {
	t := f.resolveDeliveryTarget(e, cfg)
	return t.recvType, t.recvID, t.replyMsgID
}

func (f *FeishuAdapter) routeTargetForEntry(e *Entry, cfg FeishuConfig) (recvType, recvID, replyMsgID, mentionOpenID string) {
	t := f.resolveDeliveryTarget(e, cfg)
	return t.recvType, t.recvID, t.replyMsgID, t.mentionOpenID
}

func (f *FeishuAdapter) resolveDeliveryTarget(e *Entry, cfg FeishuConfig) feishuDeliveryTarget {
	var origin feishuRoute
	var hasOrigin bool
	if e != nil {
		origin, hasOrigin = f.resolveOriginForEntry(e, cfg.AppID)
	}

	f.mu.RLock()
	last := f.lastInbound
	lastP2P := f.lastP2P
	f.mu.RUnlock()

	fallbackOpenID := firstValidFeishuOpenID(cfg.AllowOpenIDs)
	pickOpenID := func(primary string) string {
		if id := sanitizeFeishuMentionOpenID(primary); id != "" {
			return id
		}
		return fallbackOpenID
	}

	if hasOrigin && origin.chatID != "" {
		replyID := nonEmpty(origin.messageID, origin.rootID)
		inThread := origin.threadID != ""
		originRootID := nonEmpty(origin.rootID, origin.messageID)
		if (origin.chatType == "group" || inThread) && replyID != "" {
			return feishuDeliveryTarget{
				recvType:      "chat_id",
				recvID:        origin.chatID,
				replyMsgID:    replyID,
				replyInThread: inThread,
				mentionOpenID: pickOpenID(origin.openID),
				chatType:      "group",
				rootID:        originRootID,
				threadID:      origin.threadID,
			}
		}
		return feishuDeliveryTarget{
			recvType:      "chat_id",
			recvID:        origin.chatID,
			mentionOpenID: pickOpenID(origin.openID),
			chatType:      origin.chatType,
			rootID:        originRootID,
			threadID:      origin.threadID,
		}
	}
	// Never route fallback replies or unsolicited notices into a group chat or
	// Feishu topic/thread: group and thread destinations are ONLY valid when
	// explicitly replying to a tracked origin (including via worker OriginEntry).
	if isFeishuFallbackSafeP2P(last) {
		return feishuDeliveryTarget{
			recvType:      "chat_id",
			recvID:        last.chatID,
			mentionOpenID: pickOpenID(last.openID),
			chatType:      "p2p",
		}
	}
	if isFeishuFallbackSafeP2P(lastP2P) {
		return feishuDeliveryTarget{
			recvType:      "chat_id",
			recvID:        lastP2P.chatID,
			mentionOpenID: pickOpenID(lastP2P.openID),
			chatType:      "p2p",
		}
	}
	if len(cfg.AllowOpenIDs) > 0 {
		return feishuDeliveryTarget{
			recvType:      "open_id",
			recvID:        cfg.AllowOpenIDs[0],
			mentionOpenID: pickOpenID(cfg.AllowOpenIDs[0]),
			chatType:      "p2p",
		}
	}
	return feishuDeliveryTarget{}
}

// SendReply mirrors one Calico reply (including --opt buttons and --check) to
// Feishu as an Interactive Card 2.0.
func (f *FeishuAdapter) SendReply(ctx context.Context, e *Entry, link string) (OutboundReceipt, error) {
	if e == nil || (e.replyChannel != "" && e.replyChannel != feishuKind) {
		return OutboundReceipt{}, nil
	}
	cp := *e
	return f.sendReplySnapshot(ctx, &cp, link)
}

// The caller owns the snapshot. Keep uploaded keys across rate-limit retries.
func (f *FeishuAdapter) sendReplySnapshot(ctx context.Context, e *Entry, link string) (OutboundReceipt, error) {
	client, cfg, err := f.sdkClientForOutbound()
	if err != nil {
		return OutboundReceipt{}, err
	}
	target := f.resolveDeliveryTarget(e, cfg)
	if target.recvID == "" {
		return OutboundReceipt{}, errors.New("no target Feishu chat_id or allow_open_id available")
	}
	if !e.suppressFeishuMention && f.sp != nil && e.Re != nil && e.Re.Entry != "" && f.sp.isPeerFYIEntry(e.Re.Entry) {
		e.suppressFeishuMention = true
	}
	if f.sp != nil {
		if cleanTopic(e.Topic) == "" {
			e.Topic = f.sp.effectiveEntryTopicDisplay(e)
		}
		if strings.TrimSpace(e.feishuWorkerLabel) == "" {
			e.feishuWorkerLabel = f.sp.effectiveEntryWorkerLabel(e)
		}
	}
	link = f.resolveCardLink(link)
	if e.feishuImageKeys == nil {
		e.feishuImageKeys = f.uploadCardImages(ctx, client, e)
		// The user may have answered on the web while the files uploaded.
		if len(e.feishuImageKeys) > 0 {
			if resolved, _ := f.checkInteractiveResolved(e.ID); resolved {
				return OutboundReceipt{skippedResolved: true}, nil
			}
		}
	}
	opts := f.entryCardOptions(e, target.mentionOpenID)
	send := func() (feishuSentMessage, error) {
		card := buildFeishuEntryCardWithOptions(e, link, "", opts)
		return f.sendCardWithMeta(ctx, client, target.recvType, target.recvID, target.replyMsgID, target.replyInThread, card)
	}
	sent, err := send()
	// Retry without images only after an explicit size or card validation
	// rejection. A transport failure may have already delivered the card.
	var apiErr *feishuAPIError
	if errors.As(err, &apiErr) && apiErr.statusCode < 500 && (apiErr.code == 230025 || apiErr.code == 230099) &&
		slices.ContainsFunc(e.feishuImageKeys, func(key string) bool { return key != "" }) {
		clear(e.feishuImageKeys)
		sent, err = send()
	}
	if err != nil {
		return OutboundReceipt{}, err
	}
	f.recordSentCard(sent.messageID, e.Text)
	sentChatID := sent.chatID
	if sentChatID == "" && target.recvType == "chat_id" {
		sentChatID = target.recvID
	}
	isGroupSend := target.chatType == "group" || target.replyInThread || target.replyMsgID != "" || sent.threadID != "" || target.threadID != ""
	if isGroupSend && sentChatID != "" && !f.isFeedbackChat(cfg, sentChatID) {
		sentThreadID := firstNonEmpty(sent.threadID, target.threadID)
		sentRootID := firstNonEmpty(sent.rootID, target.rootID, target.replyMsgID, sent.messageID)
		f.recordGroupParticipation(cfg, sentChatID, sentThreadID, sentRootID, sent.messageID, time.Now())
	}
	return OutboundReceipt{
		Kind:       feishuKind,
		ChatID:     target.recvID,
		ExternalID: sent.messageID,
		imageKeys:  e.feishuImageKeys,
	}, nil
}

func (f *FeishuAdapter) entryCardOptions(e *Entry, mentionOpenID string) feishuEntryCardOptions {
	opts := feishuEntryCardOptions{
		mentionOpenID:    mentionOpenID,
		delegateEnabled:  true,
		externalApproval: entryHasExplicitExternalApproval(e),
	}
	if f.sp == nil {
		return opts
	}
	f.sp.mu.Lock()
	if f.sp.st != nil {
		opts.delegateEnabled = f.sp.st.Settings.delegateDecisionEnabled()
		opts.delegateLabel = f.sp.st.Settings.delegateDecisionLabel()
	}
	if !opts.externalApproval && e != nil {
		opts.externalApproval = f.sp.entryHasExternalApprovalLocked(e)
	}
	f.sp.mu.Unlock()
	return opts
}

const (
	feishuCodeRateLimitApp  = 99991400 // Feishu OpenAPI app-level frequency limit
	feishuCodeRateLimitChat = 230020   // Feishu IM single-chat send frequency limit

	feishuNoticeMaxRateLimitRetries = 2
	feishuNoticeRetryBaseDelay      = 200 * time.Millisecond
)

type feishuAPIError struct {
	op         string
	statusCode int
	code       int
	msg        string
}

func (e *feishuAPIError) Error() string {
	if e.code != 0 || e.msg != "" {
		return fmt.Sprintf("feishu %s failed: code=%d msg=%s", e.op, e.code, e.msg)
	}
	return fmt.Sprintf("feishu %s failed: status=%d", e.op, e.statusCode)
}

func apiRespStatusCode(resp *larkcore.ApiResp) int {
	if resp == nil {
		return 0
	}
	return resp.StatusCode
}

// isFeishuRateLimitError reports whether err is a confirmed-not-delivered
// Feishu rate-limit rejection (HTTP 429 or Feishu frequency-limit codes).
// Ambiguous transport/5xx errors return false to avoid sending duplicate cards.
func isFeishuRateLimitError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *feishuAPIError
	if errors.As(err, &apiErr) {
		return apiErr.statusCode == http.StatusTooManyRequests ||
			apiErr.code == feishuCodeRateLimitApp ||
			apiErr.code == feishuCodeRateLimitChat
	}
	return strings.Contains(err.Error(), "StatusCode: 429")
}

func retryOnFeishuRateLimit(ctx context.Context, fn func(attempt int) error) error {
	var err error
	for attempt := 0; attempt <= feishuNoticeMaxRateLimitRetries; attempt++ {
		if attempt > 0 {
			delay := feishuNoticeRetryBaseDelay << (attempt - 1)
			t := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
			}
		}
		err = fn(attempt)
		if err == nil || !isFeishuRateLimitError(err) {
			return err
		}
	}
	return err
}

func isInteractiveNotice(n notice) bool {
	return strings.TrimSpace(n.entryID) != "" && (len(cleanOptions(n.options)) > 0 || n.check)
}

func (sp *Super) isEntryResolvedLocked(e *Entry) bool {
	if sp == nil || e == nil || e.ID == "" {
		return false
	}
	if sp.st != nil && sp.st.Dismissed[e.ID] {
		return true
	}
	return e.Pick != nil && e.Pick.State != PickStateReceded
}

func resolvedSummaryForEntry(e *Entry, dismissed bool) string {
	if e != nil && e.Pick != nil {
		switch e.Pick.State {
		case "picked":
			if t := strings.TrimSpace(e.Pick.Text); t != "" {
				return "已选择：" + clip(oneLine(t), 120)
			}
		case "custom":
			if t := strings.TrimSpace(e.Pick.Text); t != "" {
				return "已补充：" + clip(oneLine(t), 120)
			}
		case PickStateSuperseded:
			return "已被更新的选项提问自动顶替"
		case "dismissed":
			return "已在网页端标记已处理"
		}
	}
	if dismissed {
		return "已在网页端标记已处理"
	}
	return "已在网页端处理"
}

func (f *FeishuAdapter) checkInteractiveResolvedInSuper(entryID string) (bool, string) {
	if f == nil || f.sp == nil || strings.TrimSpace(entryID) == "" {
		return false, ""
	}
	f.sp.mu.Lock()
	defer f.sp.mu.Unlock()
	dismissed := f.sp.st != nil && f.sp.st.Dismissed[entryID]
	e := f.sp.findEntryLocked(entryID)
	if dismissed || (e != nil && f.sp.isEntryResolvedLocked(e)) {
		return true, resolvedSummaryForEntry(e, dismissed)
	}
	return false, ""
}

func (f *FeishuAdapter) checkInteractiveResolved(entryID string) (bool, string) {
	if resolved, summary := f.checkInteractiveResolvedInSuper(entryID); resolved {
		return true, summary
	}
	if db := f.db(); db != nil {
		if rec, err := getIntegrationMessage(db, entryID, feishuKind); err == nil && rec != nil && rec.Resolved {
			return true, "已处理"
		}
	}
	return false, ""
}

// snapshotInteractiveNotice looks up the backing Entry for an interactive
// notice under sp.mu, returning a deep snapshot that explicitly preserves
// feishuOriginChain for route resolution. Returns:
//   - (cp, true, false): entry exists and is still unresolved; send via SendReply
//   - (nil, true, true): entry is already resolved (Pick/Dismiss/Superseded or DB resolved=1); skip
//   - (nil, false, false): entry missing or non-interactive; degrade back to summary card
func (f *FeishuAdapter) snapshotInteractiveNotice(n notice) (cp *Entry, found bool, resolved bool) {
	eid := strings.TrimSpace(n.entryID)
	if f == nil || f.sp == nil || eid == "" {
		return nil, false, false
	}
	f.sp.mu.Lock()
	e := f.sp.findEntryLocked(eid)
	if e == nil || (len(cleanOptions(e.Options)) == 0 && !e.Check) {
		f.sp.mu.Unlock()
		return nil, false, false
	}
	if f.sp.isEntryResolvedLocked(e) {
		f.sp.mu.Unlock()
		return nil, true, true
	}
	snap := cloneEntry(e)
	snap.feishuOriginChain = slices.Clone(e.feishuOriginChain)
	if n.suppressMention {
		snap.suppressFeishuMention = true
	}
	if cleanTopic(snap.Topic) == "" {
		snap.Topic = f.sp.effectiveEntryTopicDisplayLocked(e)
	}
	if cleanTopic(snap.Topic) == "" {
		snap.Topic = cleanTopic(n.topic)
	}
	if strings.TrimSpace(snap.feishuWorkerLabel) == "" {
		snap.feishuWorkerLabel = f.sp.effectiveEntryWorkerLabelLocked(e)
	}
	if strings.TrimSpace(snap.feishuWorkerLabel) == "" {
		snap.feishuWorkerLabel = cleanWorkerLabel(n.workerLabel)
	}
	f.sp.mu.Unlock()

	if db := f.db(); db != nil {
		if rec, err := getIntegrationMessage(db, snap.ID, feishuKind); err == nil && rec != nil && rec.Resolved {
			return nil, true, true
		}
	}
	return snap, true, false
}

func (f *FeishuAdapter) sendInteractiveNotice(ctx context.Context, cp *Entry, link string) error {
	var receipt OutboundReceipt
	err := retryOnFeishuRateLimit(ctx, func(attempt int) error {
		if attempt > 0 {
			if resolved, _ := f.checkInteractiveResolved(cp.ID); resolved {
				receipt = OutboundReceipt{skippedResolved: true}
				return nil
			}
		}
		var sendErr error
		receipt, sendErr = f.sendReplySnapshot(ctx, cp, link)
		return sendErr
	})
	if err != nil {
		return err
	}
	if receipt.skippedResolved {
		return nil
	}
	if f.mgr != nil {
		f.mgr.recordActivity(feishuKind)
	}
	if receipt.ExternalID == "" {
		return fmt.Errorf("feishu interactive card %s sent without message_id", cp.ID)
	}
	patchCard := func(summary string) error {
		if patchErr := retryOnFeishuRateLimit(ctx, func(_ int) error {
			return f.SyncResolved(ctx, receipt, summary)
		}); patchErr != nil {
			return fmt.Errorf("feishu sync resolved card %s: %w", cp.ID, patchErr)
		}
		return nil
	}
	db := f.db()
	if db == nil {
		if resolved, summary := f.checkInteractiveResolvedInSuper(cp.ID); resolved {
			return patchCard(summary)
		}
		return nil
	}

	resolvedNow, summary := f.checkInteractiveResolved(cp.ID)
	if err := saveIntegrationMessage(db, IntegrationMessage{
		EntryID:    cp.ID,
		Kind:       feishuKind,
		ChatID:     receipt.ChatID,
		ExternalID: receipt.ExternalID,
		imageKeys:  receipt.imageKeys,
		Resolved:   resolvedNow,
		CreatedAt:  time.Now().Unix(),
	}); err != nil {
		return fmt.Errorf("save integration message (%s): %w", cp.ID, err)
	}
	if resolvedNow {
		return patchCard(summary)
	}
	if resolvedAfter, summaryAfter := f.checkInteractiveResolvedInSuper(cp.ID); resolvedAfter {
		changed, markErr := markIntegrationMessageResolved(db, cp.ID, feishuKind)
		if markErr != nil {
			return fmt.Errorf("mark integration message resolved (%s): %w", cp.ID, markErr)
		}
		if changed {
			return patchCard(summaryAfter)
		}
	}
	return nil
}

func (f *FeishuAdapter) sendPlainNoticesBatch(ctx context.Context, client *larksdk.Client, cfg FeishuConfig, batch []notice, link string) error {
	if len(batch) == 0 {
		return nil
	}
	recvType, recvID, _, mentionOpenID := f.routeTargetForEntry(nil, cfg)
	if recvID == "" {
		return errors.New("no target Feishu chat_id or allow_open_id available")
	}
	chunk := append([]notice(nil), batch...)
	if f.sp != nil {
		needsLookup := false
		for _, n := range chunk {
			if n.entryID != "" && (cleanTopic(n.topic) == "" || strings.TrimSpace(n.workerLabel) == "" || !n.suppressMention) {
				needsLookup = true
				break
			}
		}
		if needsLookup {
			f.sp.mu.Lock()
			for i := range chunk {
				if chunk[i].entryID == "" {
					continue
				}
				if e := f.sp.findEntryLocked(chunk[i].entryID); e != nil {
					if cleanTopic(chunk[i].topic) == "" {
						chunk[i].topic = f.sp.effectiveEntryTopicDisplayLocked(e)
					}
					if strings.TrimSpace(chunk[i].workerLabel) == "" {
						chunk[i].workerLabel = f.sp.effectiveEntryWorkerLabelLocked(e)
					}
					if e.suppressFeishuMention {
						chunk[i].suppressMention = true
					} else if !chunk[i].suppressMention && e.Re != nil && e.Re.Entry != "" {
						if _, suppress := f.sp.peerReplyMetaLocked("", &Quote{Entry: e.Re.Entry}); suppress {
							chunk[i].suppressMention = true
						}
					}
				}
			}
			f.sp.mu.Unlock()
		}
	}
	raw := buildFeishuNoticesCard(chunk, link, mentionOpenID)
	var msgID string
	err := retryOnFeishuRateLimit(ctx, func(_ int) error {
		var sendErr error
		msgID, sendErr = f.sendRawCard(ctx, client, recvType, recvID, "", raw)
		return sendErr
	})
	if err != nil {
		return err
	}
	if f.mgr != nil {
		f.mgr.recordActivity(feishuKind)
	}
	if msgID != "" {
		f.recordSentCard(msgID, noticesText(chunk))
	}
	if len(chunk) == 1 && chunk[0].entryID != "" {
		if msgID == "" {
			return fmt.Errorf("feishu summary card %s sent without message_id", chunk[0].entryID)
		}
		if db := f.db(); db != nil {
			if err := saveIntegrationMessage(db, IntegrationMessage{
				EntryID:    chunk[0].entryID,
				Kind:       feishuKind,
				ChatID:     recvID,
				ExternalID: msgID,
				Resolved:   true,
				CreatedAt:  time.Now().Unix(),
			}); err != nil {
				return fmt.Errorf("save integration message (%s): %w", chunk[0].entryID, err)
			}
		}
	}
	return nil
}

// SendNotices sends batched asynchronous notifications (when the human is away
// from the web page) using the active Feishu OpenAPI credentials.
//
// Consecutive plain notices (including buttonless blocked/error/progress items)
// stay merged into a single summary card. Whenever an unresolved interactive
// entry (--opt or --check) is encountered, accumulated plain notices are
// flushed first in order, then the interactive entry is sent individually via
// the same delivery path as SendReply with its own integration_messages mapping.
func (f *FeishuAdapter) SendNotices(ctx context.Context, ns []notice, link string) error {
	if len(ns) == 0 {
		return nil
	}
	client, cfg, err := f.sdkClientForOutbound()
	if err != nil {
		return err
	}
	link = f.resolveCardLink(link)

	var (
		plainBuf []notice
		errs     []error
		seenIDs  = make(map[string]struct{}, len(ns))
	)
	flushPlain := func() bool {
		if len(plainBuf) == 0 {
			return false
		}
		batch := plainBuf
		plainBuf = nil
		if err := f.sendPlainNoticesBatch(ctx, client, cfg, batch, link); err != nil {
			errs = append(errs, err)
		}
		return true
	}

	for _, n := range ns {
		n.entryID = strings.TrimSpace(n.entryID)
		if n.entryID != "" {
			if _, dup := seenIDs[n.entryID]; dup {
				continue
			}
			seenIDs[n.entryID] = struct{}{}
		}
		if isInteractiveNotice(n) {
			cp, found, resolved := f.snapshotInteractiveNotice(n)
			if found {
				if resolved {
					continue
				}
				if flushPlain() {
					if resolvedNow, _ := f.checkInteractiveResolved(cp.ID); resolvedNow {
						continue
					}
				}
				if err := f.sendInteractiveNotice(ctx, cp, link); err != nil {
					errs = append(errs, err)
				}
				continue
			}
		}
		plainBuf = append(plainBuf, n)
	}
	flushPlain()
	return errors.Join(errs...)
}

// SyncResolved updates a previously sent Feishu interactive card in place
// (PATCH /im/v1/messages/{message_id}) when resolved on the Web UI.
func (f *FeishuAdapter) SyncResolved(ctx context.Context, receipt OutboundReceipt, summary string) error {
	if receipt.ExternalID == "" {
		return nil
	}
	client, _, err := f.sdkClientForOutbound()
	if err != nil {
		return err
	}
	var entry *Entry
	if db := f.db(); f.sp != nil && db != nil {
		if rec, _ := getIntegrationMessageByExternal(db, feishuKind, receipt.ExternalID); rec != nil {
			f.sp.mu.Lock()
			if e := f.sp.findEntryLocked(rec.EntryID); e != nil {
				cp := cloneEntry(e)
				cp.feishuImageKeys = rec.imageKeys
				if cleanTopic(cp.Topic) == "" {
					cp.Topic = f.sp.effectiveEntryTopicDisplayLocked(e)
				}
				if strings.TrimSpace(cp.feishuWorkerLabel) == "" {
					cp.feishuWorkerLabel = f.sp.effectiveEntryWorkerLabelLocked(e)
				}
				entry = cp
			}
			f.sp.mu.Unlock()
		}
	}
	if summary == "" {
		summary = "已在网页端处理"
	}
	var card map[string]any
	if entry != nil {
		card = buildFeishuEntryCard(entry, f.jumpLink(), summary)
	} else {
		card = buildFeishuNoticeCard("已处理", "grey", "✓ "+summary, f.jumpLink())
	}
	cardJSON, err := marshalCardJSON(card)
	if err != nil {
		return err
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req := larkim.NewPatchMessageReqBuilder().
		MessageId(receipt.ExternalID).
		Body(larkim.NewPatchMessageReqBodyBuilder().Content(cardJSON).Build()).
		Build()
	resp, err := client.Im.V1.Message.Patch(pctx, req)
	if err != nil {
		return err
	}
	if status := apiRespStatusCode(resp.ApiResp); !resp.Success() || status >= 400 {
		return &feishuAPIError{op: "patch card", statusCode: status, code: resp.Code, msg: resp.Msg}
	}
	return nil
}

func (f *FeishuAdapter) sendCard(ctx context.Context, client *larksdk.Client, recvType, recvID, replyMsgID string, card map[string]any) (string, error) {
	return f.sendCardWithThread(ctx, client, recvType, recvID, replyMsgID, false, card)
}

func (f *FeishuAdapter) sendCardWithThread(ctx context.Context, client *larksdk.Client, recvType, recvID, replyMsgID string, replyInThread bool, card map[string]any) (string, error) {
	sent, err := f.sendCardWithMeta(ctx, client, recvType, recvID, replyMsgID, replyInThread, card)
	return sent.messageID, err
}

func (f *FeishuAdapter) sendCardWithMeta(ctx context.Context, client *larksdk.Client, recvType, recvID, replyMsgID string, replyInThread bool, card map[string]any) (feishuSentMessage, error) {
	raw, err := marshalCardJSON(card)
	if err != nil {
		return feishuSentMessage{}, err
	}
	return f.sendRawCardWithMeta(ctx, client, recvType, recvID, replyMsgID, replyInThread, raw)
}

func (f *FeishuAdapter) sendRawCard(ctx context.Context, client *larksdk.Client, recvType, recvID, replyMsgID, cardJSON string) (string, error) {
	return f.sendRawCardWithThread(ctx, client, recvType, recvID, replyMsgID, false, cardJSON)
}

func (f *FeishuAdapter) sendRawCardWithThread(ctx context.Context, client *larksdk.Client, recvType, recvID, replyMsgID string, replyInThread bool, cardJSON string) (string, error) {
	sent, err := f.sendRawCardWithMeta(ctx, client, recvType, recvID, replyMsgID, replyInThread, cardJSON)
	return sent.messageID, err
}

func (f *FeishuAdapter) sendRawCardWithMeta(ctx context.Context, client *larksdk.Client, recvType, recvID, replyMsgID string, replyInThread bool, cardJSON string) (feishuSentMessage, error) {
	sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if replyMsgID != "" {
		doReply := func(inThread bool) (*larkim.ReplyMessageResp, error) {
			body := larkim.NewReplyMessageReqBodyBuilder().
				MsgType("interactive").
				Content(cardJSON)
			if inThread {
				body.ReplyInThread(true)
			}
			req := larkim.NewReplyMessageReqBuilder().
				MessageId(replyMsgID).
				Body(body.Build()).
				Build()
			return client.Im.V1.Message.Reply(sctx, req)
		}
		resp, err := doReply(replyInThread)
		if err != nil {
			return feishuSentMessage{}, err
		}
		// Error 230071: target chat does not support reply_in_thread; degrade cleanly
		// to a regular quote-reply on the same message_id without leaving the chat.
		if !resp.Success() && replyInThread && resp.Code == 230071 {
			resp, err = doReply(false)
			if err != nil {
				return feishuSentMessage{}, err
			}
		}
		if status := apiRespStatusCode(resp.ApiResp); !resp.Success() || status >= 400 {
			return feishuSentMessage{}, &feishuAPIError{
				op:         "reply",
				statusCode: status,
				code:       resp.Code,
				msg:        resp.Msg,
			}
		}
		if resp.Data != nil {
			return feishuSentMessage{
				messageID: strings.TrimSpace(deref(resp.Data.MessageId)),
				chatID:    strings.TrimSpace(deref(resp.Data.ChatId)),
				rootID:    strings.TrimSpace(deref(resp.Data.RootId)),
				threadID:  strings.TrimSpace(deref(resp.Data.ThreadId)),
			}, nil
		}
		return feishuSentMessage{}, nil
	}
	req := larkim.NewCreateMessageReqBuilder().
		ReceiveIdType(recvType).
		Body(larkim.NewCreateMessageReqBodyBuilder().
			ReceiveId(recvID).
			MsgType("interactive").
			Content(cardJSON).
			Build()).
		Build()
	resp, err := client.Im.V1.Message.Create(sctx, req)
	if err != nil {
		return feishuSentMessage{}, err
	}
	if status := apiRespStatusCode(resp.ApiResp); !resp.Success() || status >= 400 {
		return feishuSentMessage{}, &feishuAPIError{
			op:         "send",
			statusCode: status,
			code:       resp.Code,
			msg:        resp.Msg,
		}
	}
	if resp.Data != nil {
		return feishuSentMessage{
			messageID: strings.TrimSpace(deref(resp.Data.MessageId)),
			chatID:    strings.TrimSpace(deref(resp.Data.ChatId)),
			rootID:    strings.TrimSpace(deref(resp.Data.RootId)),
			threadID:  strings.TrimSpace(deref(resp.Data.ThreadId)),
		}, nil
	}
	return feishuSentMessage{}, nil
}

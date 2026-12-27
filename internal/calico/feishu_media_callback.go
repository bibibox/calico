package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	larksdk "github.com/larksuite/oapi-sdk-go/v3"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

type feishuResourceAPIError struct {
	Code int
	Msg  string
}

func (e *feishuResourceAPIError) Error() string {
	return fmt.Sprintf("feishu resource get failed: code=%d msg=%s", e.Code, e.Msg)
}

func shouldFallbackMergeForwardResource(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *feishuResourceAPIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case 234003, // File not in msg
			230011, // message not found / cross-chat inaccessible
			230027, // bot not in original chat
			234008: // no permission to access resource under child message
			return true
		}
		if strings.Contains(strings.ToLower(apiErr.Msg), "not in msg") {
			return true
		}
	}
	return false
}

func (f *FeishuAdapter) downloadImage(ctx context.Context, client *larksdk.Client, messageID, imageKey string) (string, error) {
	return f.downloadImageWithLimit(ctx, client, messageID, imageKey, maxUpload, 20*time.Second)
}

func (f *FeishuAdapter) downloadImageWithLimit(ctx context.Context, client *larksdk.Client, messageID, imageKey string, maxBytes int64, timeout time.Duration) (string, error) {
	return f.downloadResourceWithLimit(ctx, client, messageID, imageKey, "image", "", maxBytes, timeout)
}

func (f *FeishuAdapter) downloadFile(ctx context.Context, client *larksdk.Client, messageID, fileKey, fileName string) (string, error) {
	maxBytes := feishuMaxFileBytes
	if maxBytes <= 0 {
		maxBytes = maxUpload
	}
	timeout := feishuFileTimeout
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	return f.downloadFileWithLimit(ctx, client, messageID, fileKey, fileName, maxBytes, timeout)
}

func (f *FeishuAdapter) downloadFileWithLimit(ctx context.Context, client *larksdk.Client, messageID, fileKey, fileName string, maxBytes int64, timeout time.Duration) (string, error) {
	return f.downloadResourceWithLimit(ctx, client, messageID, fileKey, "file", fileName, maxBytes, timeout)
}

func parseFeishuResourceErrorJSON(raw []byte) (int, string, bool) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc) == 0 {
		return 0, "", false
	}
	for k := range doc {
		switch k {
		case "code", "msg", "data", "error":
		default:
			return 0, "", false
		}
	}
	rawCode, hasCode := doc["code"]
	rawMsg, hasMsg := doc["msg"]
	if !hasCode || !hasMsg {
		return 0, "", false
	}
	var code int
	var msg string
	if err := json.Unmarshal(rawCode, &code); err != nil || code == 0 {
		return 0, "", false
	}
	if err := json.Unmarshal(rawMsg, &msg); err != nil || strings.TrimSpace(msg) == "" {
		return 0, "", false
	}
	return code, msg, true
}

func (f *FeishuAdapter) downloadResourceWithLimit(ctx context.Context, client *larksdk.Client, messageID, fileKey, resourceType, preferredName string, maxBytes int64, timeout time.Duration) (string, error) {
	if client == nil || strings.TrimSpace(messageID) == "" || strings.TrimSpace(fileKey) == "" {
		return "", errors.New("missing client or resource key")
	}
	if resourceType != "file" {
		resourceType = "image"
	}
	if maxBytes <= 0 {
		maxBytes = maxUpload
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req := larkim.NewGetMessageResourceReqBuilder().
		MessageId(messageID).
		FileKey(fileKey).
		Type(resourceType).
		Build()
	resp, err := client.Im.V1.MessageResource.Get(dctx, req)
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", errors.New("empty resource response")
	}
	if !resp.Success() {
		return "", &feishuResourceAPIError{Code: resp.Code, Msg: resp.Msg}
	}
	if resp.ApiResp != nil && strings.Contains(strings.ToLower(resp.ApiResp.Header.Get("Content-Type")), "application/json") {
		if code, msg, isErr := parseFeishuResourceErrorJSON(resp.ApiResp.RawBody); isErr {
			return "", &feishuResourceAPIError{Code: code, Msg: msg}
		}
	}
	name := ""
	if resourceType == "file" {
		name = strings.TrimSpace(preferredName)
		if name == "" {
			name = strings.TrimSpace(resp.FileName)
		}
		if name == "" {
			name = "feishu-file"
		}
	} else {
		name = strings.TrimSpace(resp.FileName)
		if name == "" {
			name = strings.TrimSpace(preferredName)
		}
		if name == "" {
			name = "feishu-image.png"
		}
	}
	return f.saveFeishuResourceStream(resp.File, resourceType, name, maxBytes)
}

func (f *FeishuAdapter) downloadImageByKeyWithLimit(ctx context.Context, client *larksdk.Client, imageKey string, maxBytes int64, timeout time.Duration) (string, error) {
	if client == nil || strings.TrimSpace(imageKey) == "" {
		return "", errors.New("missing client or image key")
	}
	if maxBytes <= 0 {
		maxBytes = maxUpload
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req := larkim.NewGetImageReqBuilder().ImageKey(imageKey).Build()
	resp, err := client.Im.V1.Image.Get(dctx, req)
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", errors.New("empty image response")
	}
	if !resp.Success() {
		return "", &feishuResourceAPIError{Code: resp.Code, Msg: resp.Msg}
	}
	if resp.ApiResp != nil && strings.Contains(strings.ToLower(resp.ApiResp.Header.Get("Content-Type")), "application/json") {
		if code, msg, isErr := parseFeishuResourceErrorJSON(resp.ApiResp.RawBody); isErr {
			return "", &feishuResourceAPIError{Code: code, Msg: msg}
		}
	}
	name := strings.TrimSpace(resp.FileName)
	if name == "" {
		name = "feishu-image.png"
	}
	return f.saveFeishuResourceStream(resp.File, "image", name, maxBytes)
}

func sanitizeFeishuUploadName(rawName, resourceType string) string {
	name := strings.ReplaceAll(strings.TrimSpace(rawName), "\x00", "")
	name = uploadName(name)
	name = strings.TrimRight(name, ".")
	if name == "" || name == "." || name == ".." {
		if resourceType == "file" {
			name = "feishu-file"
		} else {
			name = "feishu-image.png"
		}
	}
	if resourceType == "image" && filepath.Ext(name) == "" {
		name += ".png"
	}
	return name
}

func (f *FeishuAdapter) saveFeishuResourceStream(reader io.Reader, resourceType, rawName string, maxBytes int64) (string, error) {
	if reader == nil {
		return "", errors.New("empty resource body")
	}
	if closer, ok := reader.(io.Closer); ok {
		defer closer.Close()
	}
	baseDir := calicoDir()
	if f.sp != nil && f.sp.dir != "" {
		baseDir = f.sp.dir
	}
	dir := filepath.Join(baseDir, "uploads", time.Now().Format("20060102"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := sanitizeFeishuUploadName(rawName, resourceType)
	cleanDir := filepath.Clean(dir)
	dst := filepath.Clean(filepath.Join(cleanDir, randomToken()[:6]+"-"+name))
	if filepath.Dir(dst) != cleanDir {
		return "", errors.New("invalid upload destination path")
	}
	file, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	limited := io.LimitReader(reader, maxBytes+1)
	n, err := io.Copy(file, limited)
	file.Close()
	if err != nil || n > maxBytes {
		_ = os.Remove(dst)
		if n > maxBytes {
			noun := "image"
			if resourceType == "file" {
				noun = "file"
			}
			if maxBytes >= 1<<20 {
				return "", fmt.Errorf("%s exceeds %dMB limit", noun, maxBytes>>20)
			}
			return "", fmt.Errorf("%s exceeds %d byte limit", noun, maxBytes)
		}
		return "", err
	}
	return dst, nil
}

func pickFeishuReactionEmoji() string {
	if len(feishuReactionEmojis) == 0 {
		return "OK"
	}
	return feishuReactionEmojis[rand.IntN(len(feishuReactionEmojis))]
}

func (f *FeishuAdapter) addReceivedReaction(client *larksdk.Client, messageID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req := larkim.NewCreateMessageReactionReqBuilder().
		MessageId(messageID).
		Body(larkim.NewCreateMessageReactionReqBodyBuilder().
			ReactionType(larkim.NewEmojiBuilder().EmojiType(pickFeishuReactionEmoji()).Build()).
			Build()).
		Build()
	_, _ = client.Im.V1.MessageReaction.Create(ctx, req)
}

// ---------------------------------------------------------------- card callback (<3s)

func (f *FeishuAdapter) handleCardAction(ctx context.Context, event *larkcallback.CardActionTriggerEvent, sink EventSink) (*larkcallback.CardActionTriggerResponse, error) {
	if event == nil || event.Event == nil || event.Event.Action == nil {
		return &larkcallback.CardActionTriggerResponse{}, nil
	}
	opOpenID := ""
	if event.Event.Operator != nil {
		opOpenID = strings.TrimSpace(event.Event.Operator.OpenID)
	}
	f.mu.RLock()
	cfg := f.activeCfg
	f.mu.RUnlock()

	if !f.allowSender(cfg, opOpenID) {
		log.Printf("feishu-ws: rejected card action from non-allowlisted sender %s", maskIdentifier(opOpenID))
		return &larkcallback.CardActionTriggerResponse{
			Toast: &larkcallback.Toast{Type: "warning", Content: "未在 Calico 安全白名单中，已拒绝操作"},
		}, nil
	}

	val := event.Event.Action.Value
	action := valueString(val, "action")
	entryID := valueString(val, "entry_id")
	openChatID := ""
	openMsgID := ""
	if event.Event.Context != nil {
		openChatID = strings.TrimSpace(event.Event.Context.OpenChatID)
		openMsgID = strings.TrimSpace(event.Event.Context.OpenMessageID)
	}

	// Verification card ping: acknowledge immediately without touching chat:main.
	if action == "test_ping" {
		card := buildFeishuNoticeCard("Calico · 连通验证", "green", "✓ 按钮回调校验通过（本次测试不会写入正式对话）。", f.jumpLink())
		return &larkcallback.CardActionTriggerResponse{
			Toast: &larkcallback.Toast{Type: "success", Content: "按钮回调正常 ✓"},
			Card:  &larkcallback.Card{Type: "raw", Data: card},
		}, nil
	}

	if f.sp == nil || entryID == "" {
		return &larkcallback.CardActionTriggerResponse{
			Toast: &larkcallback.Toast{Type: "warning", Content: "未找到关联的 Calico 消息"},
		}, nil
	}

	f.sp.mu.Lock()
	entry := f.sp.findEntryLocked(entryID)
	var entryCopy Entry
	delegateEnabled := true
	delegateLabel := ""
	hasExternalApproval := false
	if f.sp.st != nil {
		delegateEnabled = f.sp.st.Settings.delegateDecisionEnabled()
		delegateLabel = f.sp.st.Settings.delegateDecisionLabel()
	}
	if entry != nil {
		entryCopy = *entry
		if entry.Pick != nil {
			p := *entry.Pick
			entryCopy.Pick = &p
		}
		if cleanTopic(entryCopy.Topic) == "" {
			entryCopy.Topic = f.sp.effectiveEntryTopicDisplayLocked(entry)
		}
		if strings.TrimSpace(entryCopy.feishuWorkerLabel) == "" {
			entryCopy.feishuWorkerLabel = f.sp.effectiveEntryWorkerLabelLocked(entry)
		}
		hasExternalApproval = f.sp.entryHasExternalApprovalLocked(entry)
	}
	alreadyDismissed := f.sp.st.Dismissed[entryID] || (entry != nil && entry.Pick != nil && entry.Pick.State != PickStateReceded)
	f.sp.mu.Unlock()
	if entry == nil {
		return &larkcallback.CardActionTriggerResponse{
			Toast: &larkcallback.Toast{Type: "warning", Content: "该消息已过期或不存在"},
		}, nil
	}

	alreadyResolved := alreadyDismissed
	if db := f.db(); db != nil {
		if rec, _ := getIntegrationMessage(db, entryID, feishuKind); rec != nil {
			alreadyResolved = alreadyResolved || rec.Resolved
			if rec.ExternalID == openMsgID {
				entryCopy.feishuImageKeys = rec.imageKeys
			}
		}
	}
	if alreadyResolved {
		return f.resolvedCardActionResponse(&entryCopy), nil
	}

	claimNonAtomicResolution := func() bool {
		if f.mgr == nil || f.mgr.db == nil {
			return false
		}
		changed, _ := markIntegrationMessageResolved(f.mgr.db, entryID, feishuKind)
		if changed {
			return false
		}
		// If a record exists and is already resolved, another click won; if it
		// was just inserted unresolved by an in-flight SendReply between our
		// first UPDATE and this SELECT, retry the atomic 0->1 flip once.
		if rec, _ := getIntegrationMessage(f.mgr.db, entryID, feishuKind); rec != nil {
			if rec.Resolved {
				return true
			}
			if flipped, _ := markIntegrationMessageResolved(f.mgr.db, entryID, feishuKind); !flipped {
				return true
			}
			return false
		}
		if ok, _ := dedupInsert(f.mgr.db, "feishu_card", entryID, time.Now()); !ok {
			return true
		}
		return false
	}

	var route feishuRoute
	if openChatID != "" {
		chatType := f.knownChatType(openChatID, cfg)
		rootID := ""
		threadID := ""
		msgID := openMsgID
		prevOrigin, hasPrev := f.lookupFirstOrigin([]string{entryCopy.ID}, cfg.AppID)
		if !hasPrev {
			prevOrigin, hasPrev = f.resolveOriginForEntry(&entryCopy, cfg.AppID)
		}
		if hasPrev && prevOrigin.chatID == openChatID {
			if prevOrigin.chatType != "" {
				chatType = prevOrigin.chatType
			}
			rootID = nonEmpty(prevOrigin.rootID, prevOrigin.messageID)
			threadID = prevOrigin.threadID
			if msgID == "" {
				msgID = prevOrigin.messageID
			}
		}
		route = feishuRoute{
			at:        time.Now(),
			chatID:    openChatID,
			chatType:  chatType,
			messageID: msgID,
			rootID:    rootID,
			threadID:  threadID,
			openID:    opOpenID,
		}
		f.recordInboundRoute(route)
	}

	checkConcurrentResolution := func() *larkcallback.CardActionTriggerResponse {
		f.sp.mu.Lock()
		current := cloneEntry(f.sp.findEntryLocked(entryID))
		dismissed := f.sp.st.Dismissed[entryID]
		f.sp.mu.Unlock()
		if current != nil && (dismissed || (current.Pick != nil && current.Pick.State != PickStateReceded)) {
			entryCopy.Pick = current.Pick
			return f.resolvedCardActionResponse(&entryCopy)
		}
		return nil
	}

	switch action {
	case "pick_opt":
		optIdx, ok := valueInt(val, "opt_idx")
		if len(entryCopy.SwitchOptions) > 0 {
			if !ok || optIdx < 0 || optIdx >= len(entryCopy.SwitchOptions) {
				return &larkcallback.CardActionTriggerResponse{
					Toast: &larkcallback.Toast{Type: "warning", Content: "切换选项索引无效"},
				}, nil
			}
			if claimNonAtomicResolution() {
				return f.resolvedCardActionResponse(&entryCopy), nil
			}
			opt, _, err := f.sp.ApplyQuotaSwitchRecovery(ctx, entryID, optIdx)
			if err != nil {
				return &larkcallback.CardActionTriggerResponse{
					Toast: &larkcallback.Toast{Type: "warning", Content: clip(err.Error(), 60)},
				}, nil
			}
			if route.chatID != "" {
				f.bindEntryOrigin(entryID, route)
			}
			if entryCopy.Thread == "" || entryCopy.Thread == mainThread {
				_, _, _ = f.sp.MarkRead(ctx, chatReadReport{EntryID: entryID, Topic: true, AdvanceGlobal: true})
			}
			summary := "已切换：" + opt.Label + "（正在继续处理刚才的消息）"
			card := buildFeishuEntryCard(&entryCopy, f.jumpLink(), summary)
			return &larkcallback.CardActionTriggerResponse{
				Toast: &larkcallback.Toast{Type: "success", Content: clip("已切换："+opt.Label, 50)},
				Card:  &larkcallback.Card{Type: "raw", Data: card},
			}, nil
		}
		opts := cleanOptions(entryCopy.Options)
		if !ok || optIdx < 0 || optIdx >= len(opts) {
			return &larkcallback.CardActionTriggerResponse{
				Toast: &larkcallback.Toast{Type: "warning", Content: "选项索引无效"},
			}, nil
		}
		choice := opts[optIdx]
		dedupID := "card:" + entryID + ":" + strconv.Itoa(optIdx)
		if event.EventV2Base != nil && event.EventV2Base.Header != nil && event.EventV2Base.Header.EventID != "" {
			dedupID = "card:" + entryID
		}
		if sink != nil {
			committed := false
			origin := route.originRecord(cfg.AppID)
			if err := sink.EmitHuman(ctx, HumanEvent{
				Source:     feishuKind,
				DedupKey:   dedupID,
				Thread:     mainThread,
				From:       "feishu",
				Text:       choice,
				ReEntryID:  entryID,
				Pick:       true,
				ChatID:     openChatID,
				MessageID:  openMsgID,
				ChatType:   route.chatType,
				origin:     &origin,
				cardAction: true,
				onPick: func(id string) {
					committed = true
					f.rememberEntryOrigin(id, route, false)
				},
			}); err != nil {
				return &larkcallback.CardActionTriggerResponse{
					Toast: &larkcallback.Toast{Type: "error", Content: "保存选择失败，请重试"},
				}, nil
			}
			if !committed {
				if resp := checkConcurrentResolution(); resp != nil {
					return resp, nil
				}
			}
		} else {
			if claimNonAtomicResolution() {
				return f.resolvedCardActionResponse(&entryCopy), nil
			}
			if route.chatID != "" {
				f.bindEntryOrigin(entryID, route)
			}
		}
		summary := "已选择：" + choice
		card := buildFeishuEntryCard(&entryCopy, f.jumpLink(), summary)
		return &larkcallback.CardActionTriggerResponse{
			Toast: &larkcallback.Toast{Type: "success", Content: clip(summary, 50)},
			Card:  &larkcallback.Card{Type: "raw", Data: card},
		}, nil

	case "delegate":
		// Re-enforce every backend safety guardrail against untrusted callbacks:
		// never allow delegation on external-approval, single-option, --check,
		// quota-switch, peer-note, or disabled-preference cards.
		if hasExternalApproval || entryHasExplicitExternalApproval(&entryCopy) {
			return &larkcallback.CardActionTriggerResponse{
				Toast: &larkcallback.Toast{Type: "warning", Content: "外发审批卡不支持委托，请直接确认或回复"},
			}, nil
		}
		opts := cleanOptions(entryCopy.Options)
		if !delegateEnabled {
			return &larkcallback.CardActionTriggerResponse{
				Toast: &larkcallback.Toast{Type: "warning", Content: "快捷委托已关闭，请直接选择或回复"},
			}, nil
		}
		cardOpts := feishuEntryCardOptions{
			delegateEnabled:  delegateEnabled,
			delegateLabel:    delegateLabel,
			externalApproval: hasExternalApproval,
		}
		if !shouldShowFeishuDelegateButton(&entryCopy, opts, cardOpts) {
			return &larkcallback.CardActionTriggerResponse{
				Toast: &larkcallback.Toast{Type: "warning", Content: "该卡片不支持快捷委托，请直接选择或回复"},
			}, nil
		}
		choice := resolveFeishuDelegateLabel(delegateLabel)
		dedupID := "card:" + entryID + ":delegate"
		if event.EventV2Base != nil && event.EventV2Base.Header != nil && event.EventV2Base.Header.EventID != "" {
			dedupID = "card:" + entryID
		}
		if sink != nil {
			committed := false
			origin := route.originRecord(cfg.AppID)
			if err := sink.EmitHuman(ctx, HumanEvent{
				Source:     feishuKind,
				DedupKey:   dedupID,
				Thread:     mainThread,
				From:       "feishu",
				Text:       choice,
				ReEntryID:  entryID,
				Pick:       true,
				ChatID:     openChatID,
				MessageID:  openMsgID,
				ChatType:   route.chatType,
				origin:     &origin,
				cardAction: true,
				onPick: func(id string) {
					committed = true
					f.rememberEntryOrigin(id, route, false)
				},
			}); err != nil {
				return &larkcallback.CardActionTriggerResponse{
					Toast: &larkcallback.Toast{Type: "error", Content: "提交委托失败，请重试"},
				}, nil
			}
			if !committed {
				if resp := checkConcurrentResolution(); resp != nil {
					return resp, nil
				}
			}
		} else {
			if claimNonAtomicResolution() {
				return f.resolvedCardActionResponse(&entryCopy), nil
			}
			if route.chatID != "" {
				f.bindEntryOrigin(entryID, route)
			}
		}
		summary := "已选择：" + choice
		card := buildFeishuEntryCard(&entryCopy, f.jumpLink(), summary)
		return &larkcallback.CardActionTriggerResponse{
			Toast: &larkcallback.Toast{Type: "success", Content: clip(summary, 50)},
			Card:  &larkcallback.Card{Type: "raw", Data: card},
		}, nil

	case "inline_reply":
		opts := cleanOptions(entryCopy.Options)
		if len(entryCopy.SwitchOptions) > 0 || entryCopy.Tone == "quota-switch" {
			return &larkcallback.CardActionTriggerResponse{
				Toast: &larkcallback.Toast{Type: "warning", Content: "配额切换卡请直接点选切换方案"},
			}, nil
		}
		if !shouldShowFeishuInlineReplyInput(&entryCopy, opts) {
			return &larkcallback.CardActionTriggerResponse{
				Toast: &larkcallback.Toast{Type: "warning", Content: "该消息不支持补充回复"},
			}, nil
		}
		replyText := extractFeishuInlineReplyText(event.Event.Action)
		if replyText == "" {
			return &larkcallback.CardActionTriggerResponse{
				Toast: &larkcallback.Toast{Type: "warning", Content: "请先输入要补充的内容"},
			}, nil
		}
		dedupID := "card:" + entryID + ":inline_reply"
		if event.EventV2Base != nil && event.EventV2Base.Header != nil && event.EventV2Base.Header.EventID != "" {
			dedupID = "card:" + entryID
		}
		if sink != nil {
			committed := false
			origin := route.originRecord(cfg.AppID)
			if err := sink.EmitHuman(ctx, HumanEvent{
				Source:     feishuKind,
				DedupKey:   dedupID,
				Thread:     mainThread,
				From:       "feishu",
				Text:       replyText,
				ReEntryID:  entryID,
				Pick:       false,
				ChatID:     openChatID,
				MessageID:  openMsgID,
				ChatType:   route.chatType,
				origin:     &origin,
				cardAction: true,
				OnEntry: func(id string) {
					committed = true
					f.rememberEntryOrigin(id, route, false)
				},
			}); err != nil {
				return &larkcallback.CardActionTriggerResponse{
					Toast: &larkcallback.Toast{Type: "error", Content: "提交补充回复失败，请重试"},
				}, nil
			}
			if !committed {
				if resp := checkConcurrentResolution(); resp != nil {
					return resp, nil
				}
			}
		} else {
			if claimNonAtomicResolution() {
				return f.resolvedCardActionResponse(&entryCopy), nil
			}
			if route.chatID != "" {
				f.bindEntryOrigin(entryID, route)
			}
		}
		summary := "已补充：" + clip(oneLine(replyText), 120)
		card := buildFeishuEntryCard(&entryCopy, f.jumpLink(), summary)
		return &larkcallback.CardActionTriggerResponse{
			Toast: &larkcallback.Toast{Type: "success", Content: clip("已补充："+oneLine(replyText), 50)},
			Card:  &larkcallback.Card{Type: "raw", Data: card},
		}, nil

	case "ack":
		if claimNonAtomicResolution() {
			return f.resolvedCardActionResponse(&entryCopy), nil
		}
		f.sp.dismissWithoutSync(entryID)
		if entryCopy.Thread == "" || entryCopy.Thread == mainThread {
			_, _, _ = f.sp.MarkRead(ctx, chatReadReport{EntryID: entryID, Topic: true, AdvanceGlobal: true})
		}
		card := buildFeishuEntryCard(&entryCopy, f.jumpLink(), "已标记处理")
		return &larkcallback.CardActionTriggerResponse{
			Toast: &larkcallback.Toast{Type: "success", Content: "已标记处理"},
			Card:  &larkcallback.Card{Type: "raw", Data: card},
		}, nil

	default:
		return &larkcallback.CardActionTriggerResponse{
			Toast: &larkcallback.Toast{Type: "info", Content: "未识别的卡片操作"},
		}, nil
	}
}

func (f *FeishuAdapter) resolvedCardActionResponse(entry *Entry) *larkcallback.CardActionTriggerResponse {
	summary := "已处理"
	if entry.Pick != nil && entry.Pick.Text != "" {
		switch entry.Pick.State {
		case "picked":
			summary = "已选择：" + entry.Pick.Text
		case "custom":
			summary = "已补充：" + clip(oneLine(entry.Pick.Text), 120)
		}
	}
	return &larkcallback.CardActionTriggerResponse{
		Toast: &larkcallback.Toast{Type: "info", Content: "这条消息已经处理过了"},
		Card:  &larkcallback.Card{Type: "raw", Data: buildFeishuEntryCard(entry, f.jumpLink(), summary)},
	}
}

func extractFeishuInlineReplyText(act *larkcallback.CallBackAction) string {
	if act == nil {
		return ""
	}
	if s := strings.TrimSpace(act.InputValue); s != "" {
		return s
	}
	if len(act.FormValue) > 0 {
		if s := valueString(act.FormValue, feishuInlineReplyInputName); s != "" {
			return s
		}
		keys := make([]string, 0, len(act.FormValue))
		for k := range act.FormValue {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if s := valueString(act.FormValue, k); s != "" {
				return s
			}
		}
	}
	return ""
}

func valueString(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	switch v := m[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatInt(int64(v), 10)
	case int:
		return strconv.Itoa(v)
	default:
		return ""
	}
}

func valueInt(m map[string]any, k string) (int, bool) {
	if m == nil {
		return 0, false
	}
	switch v := m[k].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	case int64:
		return int(v), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		return n, err == nil
	default:
		return 0, false
	}
}

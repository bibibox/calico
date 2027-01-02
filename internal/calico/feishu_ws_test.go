package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

type fakeFeishuCall struct {
	Method string
	Path   string
	Query  string
	Body   string
}

type fakeFeishuMessage struct {
	MessageID string
	MsgType   string
	Content   string
	Deleted   bool
	Mentions  []map[string]any
	Items     []map[string]any
	Status    int
	Code      int
	Msg       string
	Delay     time.Duration
}

type fakeFeishuResource struct {
	Data     []byte
	FileName string
	Status   int
	Code     int
	Msg      string
	Delay    time.Duration
}

type fakeFeishuChatHistory struct {
	Items  []map[string]any
	Status int
	Code   int
	Msg    string
	Delay  time.Duration
}

type fakeFeishuServer struct {
	srv           *httptest.Server
	mu            sync.Mutex
	calls         []fakeFeishuCall
	msgSeq        int
	imgData       []byte
	messages      map[string]fakeFeishuMessage
	chatHistory   map[string]fakeFeishuChatHistory
	resources     map[string]fakeFeishuResource
	images        map[string]fakeFeishuResource
	onPostImage   http.HandlerFunc
	onPostMessage func(r *http.Request, body string) (status int, resp string, handled bool)
}

func newFakeFeishuServer(t *testing.T) *fakeFeishuServer {
	t.Helper()
	ff := &fakeFeishuServer{
		imgData:     []byte("\x89PNG\r\n\x1a\nfake-png-bytes"),
		messages:    map[string]fakeFeishuMessage{},
		chatHistory: map[string]fakeFeishuChatHistory{},
		resources:   map[string]fakeFeishuResource{},
		images:      map[string]fakeFeishuResource{},
	}
	ff.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		ff.mu.Lock()
		ff.calls = append(ff.calls, fakeFeishuCall{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Body:   string(raw),
		})
		ff.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			var req struct {
				AppID     string `json:"app_id"`
				AppSecret string `json:"app_secret"`
			}
			_ = json.Unmarshal(raw, &req)
			if req.AppSecret != "sec_valid_feishu_test" {
				w.WriteHeader(200)
				_, _ = w.Write([]byte(`{"code":10003,"msg":"invalid app_secret"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","tenant_access_token":"t-fake-token","expire":7200}`))

		case r.URL.Path == "/open-apis/bot/v3/info":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","bot":{"app_name":"Calico Test Bot","open_id":"ou_bot_calico"}}`))

		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/im/v1/images":
			ff.mu.Lock()
			hook := ff.onPostImage
			ff.mu.Unlock()
			if hook == nil {
				http.Error(w, "unexpected image upload", http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
			hook(w, r)

		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/im/v1/messages":
			ff.mu.Lock()
			hook := ff.onPostMessage
			ff.mu.Unlock()
			if hook != nil {
				if status, resp, handled := hook(r, string(raw)); handled {
					if status > 0 {
						w.WriteHeader(status)
					}
					_, _ = w.Write([]byte(resp))
					return
				}
			}
			ff.mu.Lock()
			ff.msgSeq++
			id := "om_card_" + strconv.Itoa(ff.msgSeq)
			ff.mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"message_id":"` + id + `"}}`))

		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/reply"):
			ff.mu.Lock()
			hook := ff.onPostMessage
			ff.mu.Unlock()
			if hook != nil {
				if status, resp, handled := hook(r, string(raw)); handled {
					if status > 0 {
						w.WriteHeader(status)
					}
					_, _ = w.Write([]byte(resp))
					return
				}
			}
			ff.mu.Lock()
			ff.msgSeq++
			id := "om_reply_" + strconv.Itoa(ff.msgSeq)
			ff.mu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"message_id":"` + id + `"}}`))

		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/"):
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok"}`))

		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/reactions"):
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"reaction_id":"r_1"}}`))

		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/resources/"):
			idx := strings.LastIndex(r.URL.Path, "/resources/")
			fileKey := r.URL.Path[idx+len("/resources/"):]
			msgID := strings.TrimPrefix(r.URL.Path[:idx], "/open-apis/im/v1/messages/")
			ff.mu.Lock()
			res, hasCustom := ff.resources[msgID+"/"+fileKey]
			if !hasCustom {
				res, hasCustom = ff.resources[fileKey]
			}
			defaultData := ff.imgData
			ff.mu.Unlock()
			if hasCustom {
				if res.Delay > 0 {
					select {
					case <-time.After(res.Delay):
					case <-r.Context().Done():
						return
					}
				}
				if res.Code != 0 {
					if res.Status > 0 {
						w.WriteHeader(res.Status)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"code": res.Code, "msg": res.Msg})
					return
				}
				if res.Status >= 400 {
					w.WriteHeader(res.Status)
					_, _ = w.Write([]byte(`{"code":500,"msg":"resource error"}`))
					return
				}
				fname := res.FileName
				if fname == "" {
					if r.URL.Query().Get("type") == "file" {
						fname = fileKey + ".dat"
					} else {
						fname = fileKey + ".png"
					}
				}
				if r.URL.Query().Get("type") == "file" {
					w.Header().Set("Content-Type", "application/octet-stream")
				} else {
					w.Header().Set("Content-Type", "image/png")
				}
				w.Header().Set("Content-Disposition", `attachment; filename="`+fname+`"`)
				_, _ = w.Write(res.Data)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Disposition", `attachment; filename="shot.png"`)
			_, _ = w.Write(defaultData)

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/images/"):
			imgKey := strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/images/")
			ff.mu.Lock()
			res, ok := ff.images[imgKey]
			ff.mu.Unlock()
			if !ok {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"code":234007,"msg":"image not accessible"}`))
				return
			}
			if res.Code != 0 {
				if res.Status > 0 {
					w.WriteHeader(res.Status)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": res.Code, "msg": res.Msg})
				return
			}
			fname := res.FileName
			if fname == "" {
				fname = imgKey + ".png"
			}
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Disposition", `attachment; filename="`+fname+`"`)
			_, _ = w.Write(res.Data)

		case r.Method == http.MethodGet && r.URL.Path == "/open-apis/im/v1/messages":
			cid := r.URL.Query().Get("container_id")
			ff.mu.Lock()
			hist, ok := ff.chatHistory[cid]
			ff.mu.Unlock()
			if !ok {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"msg":  "ok",
					"data": map[string]any{"items": []any{}, "has_more": false},
				})
				return
			}
			if hist.Delay > 0 {
				select {
				case <-time.After(hist.Delay):
				case <-r.Context().Done():
					return
				}
			}
			if hist.Code != 0 {
				if hist.Status > 0 {
					w.WriteHeader(hist.Status)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": hist.Code, "msg": hist.Msg})
				return
			}
			if hist.Status >= 400 {
				w.WriteHeader(hist.Status)
				if hist.Status == http.StatusForbidden {
					_, _ = w.Write([]byte(`{"code":0,"msg":"forbidden"}`))
					return
				}
				_, _ = w.Write([]byte(`{"code":500,"msg":"internal error"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"msg":  "ok",
				"data": map[string]any{"items": hist.Items, "has_more": false},
			})

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/"):
			msgID := strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages/")
			ff.mu.Lock()
			msg, ok := ff.messages[msgID]
			ff.mu.Unlock()
			if !ok {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"code":230011,"msg":"message not found"}`))
				return
			}
			if msg.Delay > 0 {
				select {
				case <-time.After(msg.Delay):
				case <-r.Context().Done():
					return
				}
			}
			if msg.Code != 0 {
				if msg.Status > 0 {
					w.WriteHeader(msg.Status)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": msg.Code, "msg": msg.Msg})
				return
			}
			if msg.Status >= 400 {
				w.WriteHeader(msg.Status)
				_, _ = w.Write([]byte(`{"code":500,"msg":"internal error"}`))
				return
			}
			if len(msg.Items) > 0 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0,
					"msg":  "ok",
					"data": map[string]any{"items": msg.Items},
				})
				return
			}
			id := msg.MessageID
			if id == "" {
				id = msgID
			}
			item := map[string]any{
				"message_id": id,
				"msg_type":   msg.MsgType,
				"deleted":    msg.Deleted,
				"body":       map[string]any{"content": msg.Content},
			}
			if len(msg.Mentions) > 0 {
				item["mentions"] = msg.Mentions
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"msg":  "ok",
				"data": map[string]any{"items": []any{item}},
			})

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/open-apis/contact/v3/users/"):
			if r.URL.Query().Get("user_id_type") != "open_id" {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"code":400,"msg":"missing user_id_type=open_id"}`))
				return
			}
			uid := strings.TrimPrefix(r.URL.Path, "/open-apis/contact/v3/users/")
			switch uid {
			case "ou_colleague_named":
				_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"user":{"name":"林同学"}}}`))
			case "ou_colleague_noperm":
				_, _ = w.Write([]byte(`{"code":99991672,"msg":"no permission"}`))
			default:
				_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"user":{}}}`))
			}

		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"code":404,"msg":"not found"}`))
		}
	}))
	t.Cleanup(ff.srv.Close)
	return ff
}

func (ff *fakeFeishuServer) waitForCall(t *testing.T, pred func(fakeFeishuCall) bool) fakeFeishuCall {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		ff.mu.Lock()
		for _, c := range ff.calls {
			if pred(c) {
				ff.mu.Unlock()
				return c
			}
		}
		ff.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	ff.mu.Lock()
	defer ff.mu.Unlock()
	t.Fatalf("timed out waiting for fake Feishu call; recorded calls: %+v", ff.calls)
	return fakeFeishuCall{}
}

func extractCardContent(body string) string {
	var env struct {
		Content string `json:"content"`
	}
	if json.Unmarshal([]byte(body), &env) == nil && env.Content != "" {
		return env.Content
	}
	return body
}

func strPtr(s string) *string { return &s }

func assertFeishuReactionEmojiInPool(t *testing.T, body string) string {
	t.Helper()
	var payload struct {
		ReactionType struct {
			EmojiType string `json:"emoji_type"`
		} `json:"reaction_type"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("unmarshal reaction body %q: %v", body, err)
	}
	if !slices.Contains(feishuReactionEmojis, payload.ReactionType.EmojiType) {
		t.Fatalf("reaction emoji_type = %q (body=%s), want one of %v", payload.ReactionType.EmojiType, body, feishuReactionEmojis)
	}
	return payload.ReactionType.EmojiType
}

func setupFeishuTestHarness(t *testing.T) (*Server, *Super, *FeishuAdapter, *fakeFeishuServer, EventSink) {
	t.Helper()
	dir := t.TempDir()
	ff := newFakeFeishuServer(t)
	s := &Server{
		token: "tok-feishu-test",
		home:  dir,
		port:  7788,
		lanIfaces: func() []lanIface {
			return []lanIface{
				{Name: "lo", Flags: net.FlagUp | net.FlagLoopback, IPs: []net.IP{net.ParseIP("127.0.0.1")}},
				{Name: "eth0", Flags: net.FlagUp, IPs: []net.IP{net.ParseIP("10.1.2.3")}},
			}
		},
	}
	sp, err := newSuper(s, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() { sp.db.Close() })
	s.sup = sp
	sp.Seen("http://127.0.0.1:7788")

	fa := sp.feishu
	fa.baseURLOverride = ff.srv.URL
	fa.httpClient = ff.srv.Client()

	cfgJSON, _ := json.Marshal(FeishuConfig{
		Region:           "cn",
		AppID:            "cli_test_app",
		AllowOpenIDs:     []string{"ou_allowed_owner"},
		GroupMentionOnly: true,
		InstantChatSync:  true,
	})
	_ = sp.secrets.Update(feishuKind, map[string]string{
		"app_id":     "cli_test_app",
		"app_secret": "sec_valid_feishu_test",
	})
	rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
	_ = saveIntegration(sp.db, rec)
	sp.integrations.mu.Lock()
	sp.integrations.records[feishuKind] = rec
	sp.integrations.mu.Unlock()

	client := fa.newSDKClient("cli_test_app", "sec_valid_feishu_test", "cn")
	sink := &managerSink{mgr: sp.integrations, kind: feishuKind}
	fa.mu.Lock()
	fa.activeCfg = parseFeishuConfig(cfgJSON)
	fa.activeSecret = "sec_valid_feishu_test"
	fa.activeClient = client
	fa.activeSink = sink
	fa.botOpenID = "ou_bot_calico"
	fa.botName = "Calico Test Bot"
	fa.mu.Unlock()

	return s, sp, fa, ff, sink
}

func TestFeishuAllowlistAndGroupMentionGuard(t *testing.T) {
	t.Parallel()
	_, sp, fa, _, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	// 1) Unauthorized sender in p2p -> rejected, zero inbox/entry additions.
	unauthMsg := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_unauth_1"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_stranger")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_1"),
				ChatId:      strPtr("oc_p2p_stranger"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"rm -rf everything"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, unauthMsg, sink); err != nil {
		t.Fatal(err)
	}
	if len(sp.st.Entries) != 0 || len(sp.st.Triggers) != 0 {
		t.Fatalf("unauthorized sender polluted state: entries=%d triggers=%d", len(sp.st.Entries), len(sp.st.Triggers))
	}

	// 2) Unauthorized card click -> rejected with warning toast, zero additions.
	unauthCard, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_stranger"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": "e1", "opt_idx": "0"}},
		},
	}, sink)
	if err != nil || unauthCard.Toast == nil || unauthCard.Toast.Type != "warning" {
		t.Fatalf("expected warning toast for unauthorized card click, got %+v err=%v", unauthCard, err)
	}

	// 3) Bot self message -> ignored.
	botMsg := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_bot_1"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("bot"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_bot"),
				ChatId:      strPtr("oc_group_1"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"echo"}`),
			},
		},
	}
	_ = fa.handleMessageReceive(ctx, botMsg, sink)
	if len(sp.st.Entries) != 0 {
		t.Fatal("bot self message should be ignored")
	}

	// 4) Group message without @Calico -> ignored.
	groupNoMention := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_1"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_grp_1"),
				ChatId:      strPtr("oc_group_1"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"聊点别的"}`),
			},
		},
	}
	_ = fa.handleMessageReceive(ctx, groupNoMention, sink)
	if len(sp.st.Entries) != 0 {
		t.Fatal("group message without @Calico should be ignored")
	}

	// 5) Group message with @Calico -> strips @_user_1 placeholder and enqueues cleanly.
	groupMention := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_2"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_grp_2"),
				ChatId:      strPtr("oc_group_1"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"@_user_1 帮我看下昨晚构建"}`),
				Mentions: []*larkim.MentionEvent{{
					Key:           strPtr("@_user_1"),
					Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
					MentionedType: strPtr("bot"),
					Name:          strPtr("Calico Test Bot"),
				}},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, groupMention, sink); err != nil {
		t.Fatal(err)
	}
	if len(sp.st.Entries) != 1 || sp.st.Entries[0].Text != "帮我看下昨晚构建" {
		t.Fatalf("group mention text = %+v, want stripped '帮我看下昨晚构建'", sp.st.Entries)
	}
	if got := sp.st.Triggers[0].Meta[triggerMetaChannelTag]; got != "group" {
		t.Fatalf("Feishu group channel_tag = %q", got)
	}
}

func TestFeishuFullBidirectionalLoopAndReverseSync(t *testing.T) {
	t.Parallel()
	s, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	// Stage A: Feishu p2p message enters chat:main with fromHuman priority.
	inMsg := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_p2p_1"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_in_1"),
				ChatId:      strPtr("oc_p2p_owner"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"查下昨晚单测失败原因"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, inMsg, sink); err != nil {
		t.Fatalf("handleMessageReceive: %v", err)
	}
	if len(sp.st.Triggers) != 1 || len(fromHuman(sp.st.Triggers)) != 1 {
		t.Fatalf("expected Feishu message to have fromHuman priority, triggers=%+v", sp.st.Triggers)
	}
	if got := sp.st.Triggers[0].Meta[triggerMetaChannelTag]; got != "p2p" {
		t.Fatalf("Feishu direct channel_tag = %q", got)
	}
	// Verify async received reaction from the legal emoji pool was sent to incoming message.
	p2pReactCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages/om_in_1/reactions"
	})
	assertFeishuReactionEmojiInPool(t, p2pReactCall.Body)

	// Stage B: Calico replies with --opt options -> immediate Interactive Card 2.0 to Feishu.
	replyEntry, _ := sp.Reply(mainThread, "定位到了，要怎么修？", sp.st.Entries[0].ID, []string{"按方案一修复", "先看改动清单"}, false)
	sendCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "按方案一修复")
	})
	cardRaw := extractCardContent(sendCall.Body)
	for _, want := range []string{`"schema":"2.0"`, `"type":"primary"`, `"action":"pick_opt"`, `"entry_id":"` + replyEntry.ID + `"`, `lk_mobile_jump_to_browser=true`} {
		if !strings.Contains(cardRaw, want) {
			t.Errorf("outbound card missing %q in card:\n%s", want, cardRaw)
		}
	}
	// Wait until integration_messages mapping is persisted.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if rec, _ := getIntegrationMessage(sp.db, replyEntry.ID, feishuKind); rec != nil && rec.ExternalID != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if rec, _ := getIntegrationMessage(sp.db, replyEntry.ID, feishuKind); rec == nil || rec.ExternalID == "" {
		t.Fatal("integration_messages mapping was not saved")
	}

	// Confirm pending item exists before button click.
	sp.mu.Lock()
	pendBefore := sp.pendingLocked(time.Now())
	entriesBeforeClick := len(sp.st.Entries)
	triggersBeforeClick := len(sp.st.Triggers)
	sp.mu.Unlock()
	if len(pendBefore) != 1 || pendBefore[0].ID != replyEntry.ID {
		t.Fatalf("expected 1 pending item before click, got %+v", pendBefore)
	}

	// Stage C: User clicks option 0 in Feishu (<3s response, updates card, clears Web pending).
	start := time.Now()
	cbResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_cb_1"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_owner", OpenMessageID: "om_card_1"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": replyEntry.ID, "opt_idx": "0"}},
		},
	}, sink)
	if err != nil {
		t.Fatalf("handleCardAction: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("card callback took %v (>3s)", elapsed)
	}
	if cbResp.Toast == nil || !strings.Contains(cbResp.Toast.Content, "按方案一修复") {
		t.Fatalf("unexpected callback toast: %+v", cbResp.Toast)
	}
	if cbResp.Card == nil || cbResp.Card.Type != "raw" {
		t.Fatalf("expected raw updated card response, got %+v", cbResp.Card)
	}
	cardBytes, _ := json.Marshal(cbResp.Card.Data)
	if !strings.Contains(string(cardBytes), "已选择：按方案一修复") || strings.Contains(string(cardBytes), `"action":"pick_opt"`) {
		t.Fatalf("updated card should show resolved choice with buttons removed: %s", string(cardBytes))
	}

	// Pending bar must now be cleared, target entry stamped in-place with DecisionPick,
	// and NO extra user message bubble added (consistent with Web UI silent pick).
	sp.mu.Lock()
	pendAfter := sp.pendingLocked(time.Now())
	entriesAfterClick := len(sp.st.Entries)
	triggersAfterClick := len(sp.st.Triggers)
	pickedEntry := sp.findEntryLocked(replyEntry.ID)
	var pickedCopy Entry
	if pickedEntry != nil {
		pickedCopy = *pickedEntry
		if pickedEntry.Pick != nil {
			p := *pickedEntry.Pick
			pickedCopy.Pick = &p
		}
	}
	var pickTrig Trigger
	if triggersAfterClick > 0 {
		pickTrig = *sp.st.Triggers[triggersAfterClick-1]
	}
	sp.mu.Unlock()
	if len(pendAfter) != 0 {
		t.Fatalf("expected pending cleared after Feishu button click, got %+v", pendAfter)
	}
	if entriesAfterClick != entriesBeforeClick {
		t.Fatalf("Feishu pick_opt must not add a user bubble: entries=%d, want %d", entriesAfterClick, entriesBeforeClick)
	}
	if pickedCopy.Pick == nil || pickedCopy.Pick.State != "picked" || pickedCopy.Pick.Text != "按方案一修复" || pickedCopy.Pick.At.IsZero() {
		t.Fatalf("expected in-place DecisionPick{State: picked, Text: 按方案一修复}, got %+v", pickedCopy.Pick)
	}
	if triggersAfterClick != triggersBeforeClick+1 || pickTrig.Source != "chat" || pickTrig.From != feishuKind || pickTrig.Ref != replyEntry.ID {
		t.Fatalf("unexpected pick trigger: count=%d->%d trig=%+v", triggersBeforeClick, triggersAfterClick, pickTrig)
	}
	wantPickText := "[The human picked option \"按方案一修复\" in reply to your message \"定位到了，要怎么修？\"]\n按方案一修复"
	if pickTrig.Text != wantPickText {
		t.Fatalf("pick trigger text = %q, want %q", pickTrig.Text, wantPickText)
	}

	// Double-click must be idempotent (no extra entry or trigger created).
	dupResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_cb_2"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_owner", OpenMessageID: "om_card_1"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": replyEntry.ID, "opt_idx": "0"}},
		},
	}, sink)
	if err != nil || dupResp.Toast == nil || dupResp.Toast.Type != "info" {
		t.Fatalf("expected info toast on double-click, got %+v err=%v", dupResp, err)
	}
	sp.mu.Lock()
	entriesAfterDup := len(sp.st.Entries)
	triggersAfterDup := len(sp.st.Triggers)
	sp.mu.Unlock()
	if entriesAfterDup != entriesAfterClick || triggersAfterDup != triggersAfterClick {
		t.Fatalf("double-click mutated state: entries=%d->%d triggers=%d->%d", entriesAfterClick, entriesAfterDup, triggersAfterClick, triggersAfterDup)
	}

	// Stage D1: Reverse sync on Web Dismiss -> PATCH old Feishu card to resolved gray.
	checkEntry, _ := sp.Reply(mainThread, "测试环境证书明天到期，请手动续签", "", nil, true)
	checkSendCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), `"action":"ack"`)
	})
	checkCardRaw := extractCardContent(checkSendCall.Body)
	if !strings.Contains(checkCardRaw, `"content":"已处理"`) || strings.Contains(checkCardRaw, `"content":"已看"`) {
		t.Fatalf("outbound --check card must label button 已处理 (not 已看): %s", checkCardRaw)
	}
	deadline = time.Now().Add(time.Second)
	var checkMsgID string
	for time.Now().Before(deadline) {
		if rec, _ := getIntegrationMessage(sp.db, checkEntry.ID, feishuKind); rec != nil && rec.ExternalID != "" {
			checkMsgID = rec.ExternalID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if checkMsgID == "" {
		t.Fatal("check entry mapping missing")
	}
	sp.Dismiss(checkEntry.ID)
	patchCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPatch && c.Path == "/open-apis/im/v1/messages/"+checkMsgID
	})
	patchRaw := extractCardContent(patchCall.Body)
	if !strings.Contains(patchRaw, "已在网页端标记已处理") || !strings.Contains(patchRaw, `"template":"grey"`) {
		t.Fatalf("unexpected reverse-sync PATCH payload on dismiss: %s", patchRaw)
	}

	// Stage D2: Reverse sync on Web POST /api/super/say -> PATCH old Feishu card.
	optEntry2, _ := sp.Reply(mainThread, "还要继续合并吗？", "", []string{"合入", "暂缓"}, false)
	ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), optEntry2.ID)
	})
	deadline = time.Now().Add(time.Second)
	var opt2MsgID string
	for time.Now().Before(deadline) {
		if rec, _ := getIntegrationMessage(sp.db, optEntry2.ID, feishuKind); rec != nil && rec.ExternalID != "" {
			opt2MsgID = rec.ExternalID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mux := http.NewServeMux()
	s.superRoutes(mux)
	sayBody, _ := json.Marshal(map[string]any{"text": "合入", "re": optEntry2.ID})
	req := httptest.NewRequest(http.MethodPost, "/api/super/say", bytes.NewReader(sayBody))
	req.Header.Set("Authorization", "Bearer tok-feishu-test")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("superSay status=%d body=%s", w.Code, w.Body.String())
	}
	patchCall2 := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPatch && c.Path == "/open-apis/im/v1/messages/"+opt2MsgID
	})
	if !strings.Contains(extractCardContent(patchCall2.Body), "已在网页端回复") {
		t.Fatalf("unexpected reverse-sync PATCH payload on web say: %s", extractCardContent(patchCall2.Body))
	}
}

func TestFeishuTestCardAndImageDownloadAndPairing(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	// 1) One-click Test sends a real verification card without adding entries or triggers.
	res, err := sp.integrations.Test(ctx, feishuKind, SaveRequest{})
	if err != nil || !res.OK {
		t.Fatalf("Test failed: res=%+v err=%v", res, err)
	}
	if len(sp.st.Entries) != 0 || len(sp.st.Triggers) != 0 {
		t.Fatal("Test must not pollute chat:main or triggers")
	}
	if sent, _ := res.Detail["card_sent"].(bool); !sent {
		t.Fatalf("expected card_sent=true, detail=%+v", res.Detail)
	}
	// Clicking test_ping callback on the verification card must not pollute chat:main.
	pingResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "test_ping"}},
		},
	}, sink)
	if err != nil || pingResp.Toast == nil || pingResp.Toast.Type != "success" || len(sp.st.Entries) != 0 {
		t.Fatalf("unexpected test_ping callback result: %+v err=%v entries=%d", pingResp, err, len(sp.st.Entries))
	}

	// 2) Bad secret returns OK=false cleanly.
	badRes, err := sp.integrations.Test(ctx, feishuKind, SaveRequest{
		Secrets: map[string]string{"app_secret": "sec_wrong_secret"},
	})
	if err != nil || badRes.OK {
		t.Fatalf("expected OK=false for wrong secret, got %+v err=%v", badRes, err)
	}

	// 3) Inbound image message downloads via MessageResource.Get into uploads/ with 0600.
	imgMsg := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_img_1"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_img_1"),
				ChatId:      strPtr("oc_p2p_owner"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("image"),
				Content:     strPtr(`{"image_key":"img_v3_test_key"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, imgMsg, sink); err != nil {
		t.Fatalf("image message: %v", err)
	}
	if len(sp.st.Entries) != 1 || !strings.HasPrefix(sp.st.Entries[0].Text, "附件：\n") {
		t.Fatalf("expected saved attachment entry, got %+v", sp.st.Entries)
	}
	savedPath := strings.TrimSpace(strings.TrimPrefix(sp.st.Entries[0].Text, "附件：\n"))
	b, err := os.ReadFile(savedPath)
	if err != nil || !bytes.Equal(b, ff.imgData) {
		t.Fatalf("downloaded image mismatch: err=%v len=%d", err, len(b))
	}

	// 4) Pairing mode captures new p2p OpenID and persists to allowlist.
	if _, err := fa.StartPairing(time.Minute); err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	pairMsg := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_pair_1"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_newly_paired")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_pair_1"),
				ChatId:      strPtr("oc_p2p_new"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"配对"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, pairMsg, sink); err != nil {
		t.Fatalf("pairing msg: %v", err)
	}
	v, _ := sp.integrations.View(feishuKind)
	allowIDs, _ := v.Config["allow_open_ids"].([]string)
	found := false
	for _, id := range allowIDs {
		if id == "ou_newly_paired" {
			found = true
		}
	}
	if !found {
		t.Fatalf("paired open_id not persisted in allowlist: %+v", v.Config)
	}
}

func TestFeishuFeedbackConfigParsing(t *testing.T) {
	t.Parallel()
	// 1) Array form + whitespace/dedup.
	c1 := parseFeishuConfig(json.RawMessage(`{"app_id":"cli_x","allow_open_ids":["ou_1"],"feedback_chat_ids":["oc_1","oc_2, oc_1"]}`))
	if len(c1.FeedbackChatIDs) != 2 || c1.FeedbackChatIDs[0] != "oc_1" || c1.FeedbackChatIDs[1] != "oc_2" {
		t.Fatalf("array parse failed: %+v", c1.FeedbackChatIDs)
	}
	// 2) Single string form with comma, Chinese comma, and newline separators.
	c2 := parseFeishuConfig(json.RawMessage(`{"feedback_chat_ids":"oc_a, oc_b\noc_c，oc_a"}`))
	if len(c2.FeedbackChatIDs) != 3 || c2.FeedbackChatIDs[0] != "oc_a" || c2.FeedbackChatIDs[1] != "oc_b" || c2.FeedbackChatIDs[2] != "oc_c" {
		t.Fatalf("string parse failed: %+v", c2.FeedbackChatIDs)
	}
	// 3) Convenience singular feedback_chat_id alias.
	c3 := parseFeishuConfig(json.RawMessage(`{"feedback_chat_id":"oc_single\noc_second"}`))
	if len(c3.FeedbackChatIDs) != 2 || c3.FeedbackChatIDs[0] != "oc_single" || c3.FeedbackChatIDs[1] != "oc_second" {
		t.Fatalf("singular alias parse failed: %+v", c3.FeedbackChatIDs)
	}
	// 4) ValidateSave + SanitizeConfig roundtrip.
	fa := newFeishuAdapter(nil, nil)
	norm, err := fa.ValidateSave(json.RawMessage(`{"region":"cn","app_id":"cli_1","allow_open_id":"ou_owner","feedback_chat_ids":"oc_fb_1\noc_fb_2"}`))
	if err != nil {
		t.Fatalf("ValidateSave: %v", err)
	}
	san := fa.SanitizeConfig(IntegrationConfig{Config: norm})
	gotIDs, _ := san["feedback_chat_ids"].([]string)
	if len(gotIDs) != 2 || gotIDs[0] != "oc_fb_1" || gotIDs[1] != "oc_fb_2" || san["feedback_chat_id"] != "oc_fb_1, oc_fb_2" {
		t.Fatalf("SanitizeConfig feedback_chat_ids mismatch: %+v", san)
	}
}

func TestFeishuGroupFeedbackSecurityRouting(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	// Configure feedback_chat_ids and intentionally set GroupMentionOnly=false to
	// verify feedback groups STILL strictly require @Calico for non-allowlisted users.
	cfgJSON, _ := json.Marshal(FeishuConfig{
		Region:           "cn",
		AppID:            "cli_test_app",
		AllowOpenIDs:     []string{"ou_allowed_owner"},
		FeedbackChatIDs:  []string{"oc_feedback_group"},
		GroupMentionOnly: false,
		InstantChatSync:  true,
	})
	rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
	_ = saveIntegration(sp.db, rec)
	sp.integrations.mu.Lock()
	sp.integrations.records[feishuKind] = rec
	sp.integrations.mu.Unlock()
	fa.mu.Lock()
	fa.activeCfg = parseFeishuConfig(cfgJSON)
	fa.mu.Unlock()

	countIMWrites := func() int {
		ff.mu.Lock()
		defer ff.mu.Unlock()
		n := 0
		for _, c := range ff.calls {
			if c.Method == http.MethodPost && strings.HasPrefix(c.Path, "/open-apis/im/v1/messages") {
				n++
			}
		}
		return n
	}
	countIMMessageWrites := func() int {
		ff.mu.Lock()
		defer ff.mu.Unlock()
		n := 0
		for _, c := range ff.calls {
			if c.Method == http.MethodPost && strings.HasPrefix(c.Path, "/open-apis/im/v1/messages") && !strings.HasSuffix(c.Path, "/reactions") {
				n++
			}
		}
		return n
	}

	// 1) Feedback group, non-allowlisted colleague WITHOUT @Calico -> 100% silent drop.
	chatter := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_fb_chatter"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_colleague_named")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_fb_1"),
				ChatId:      strPtr("oc_feedback_group"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"大家中午吃啥"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, chatter, sink); err != nil {
		t.Fatal(err)
	}
	if len(sp.st.Entries) != 0 || len(sp.st.Triggers) != 0 || countIMWrites() != 0 {
		t.Fatalf("feedback group chatter must be dropped silently: entries=%d triggers=%d writes=%d", len(sp.st.Entries), len(sp.st.Triggers), countIMWrites())
	}

	// 2) Non-feedback group, non-allowlisted colleague WITH @Calico -> 100% ignored.
	otherGroupMention := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_other_grp"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_colleague_named")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_other_1"),
				ChatId:      strPtr("oc_other_group"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"@_user_1 帮我删库"}`),
				Mentions: []*larkim.MentionEvent{{
					Key:           strPtr("@_user_1"),
					Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
					MentionedType: strPtr("bot"),
					Name:          strPtr("Calico Test Bot"),
				}},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, otherGroupMention, sink); err != nil {
		t.Fatal(err)
	}
	if len(sp.st.Entries) != 0 || len(sp.st.Triggers) != 0 || countIMWrites() != 0 {
		t.Fatalf("non-feedback group stranger @Calico must be ignored: entries=%d triggers=%d writes=%d", len(sp.st.Entries), len(sp.st.Triggers), countIMWrites())
	}

	// 3) Feedback group, non-allowlisted colleague WITH @Calico (contact name resolved) ->
	//    enqueued as read-only advisory event in chat:main, async reaction from pool on message,
	//    zero fake user entry, zero IM message replies to group.
	fbNamed := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_fb_named"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_colleague_named")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_fb_2"),
				ChatId:      strPtr("oc_feedback_group"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"@_user_1 手机端未读角标暗色下太亮了，建议改成黑白灰"}`),
				Mentions: []*larkim.MentionEvent{{
					Key:           strPtr("@_user_1"),
					Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
					MentionedType: strPtr("bot"),
					Name:          strPtr("Calico Test Bot"),
				}},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, fbNamed, sink); err != nil {
		t.Fatal(err)
	}
	if len(sp.st.Entries) != 0 {
		t.Fatalf("group feedback must not create fake owner user entry, got %+v", sp.st.Entries)
	}
	if len(sp.st.Triggers) != 1 {
		t.Fatalf("expected 1 feedback trigger, got %d", len(sp.st.Triggers))
	}
	if len(fromHuman(sp.st.Triggers)) != 0 {
		t.Fatalf("group feedback must not carry fromHuman interrupt priority")
	}
	trig := sp.st.Triggers[0]
	if trig.Meta[triggerMetaKind] != feishuTriggerGroupFeedback || trig.Meta[triggerMetaChannelTag] != "group" {
		t.Fatalf("feedback metadata = %v", trig.Meta)
	}
	rewritten := *trig
	rewritten.Text = "新的路由提示"
	if q := formatFeishuFeedbackQuote(&rewritten); q == nil || q.Text != "手机端未读角标暗色下太亮了，建议改成黑白灰" {
		t.Fatalf("feedback quote depends on its prompt: %+v", q)
	}
	if trig.Thread != mainThread || trig.Source != "webhook:feishu" || trig.Action != "respond" || len(trig.Targets) != 1 || trig.Targets[0] != routerName {
		t.Fatalf("unexpected feedback trigger routing: %+v", trig)
	}
	for _, want := range []string{
		feishuGroupFeedbackTag,
		"林同学 (" + maskIdentifier("ou_colleague_named") + ")",
		"群 ID：oc_feedback_group",
		"手机端未读角标暗色下太亮了，建议改成黑白灰",
	} {
		if !strings.Contains(trig.Text, want) {
			t.Errorf("feedback trigger text missing %q:\n%s", want, trig.Text)
		}
	}
	if strings.Contains(trig.Text, "ou_colleague_named") || strings.Contains(trig.Text, "@_user_1") {
		t.Errorf("feedback trigger leaked raw open_id or mention key:\n%s", trig.Text)
	}
	reactCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages/om_fb_2/reactions"
	})
	assertFeishuReactionEmojiInPool(t, reactCall.Body)
	time.Sleep(40 * time.Millisecond)
	if countIMMessageWrites() != 0 {
		t.Fatalf("group feedback must never auto-reply into group; message writes=%d", countIMMessageWrites())
	}

	// 4) Feedback group, non-allowlisted colleague WITH @Calico when contact lookup is denied ->
	//    gracefully falls back to masked open_id without leaking raw open_id.
	fbNoPerm := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_fb_noperm"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_colleague_noperm")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_fb_3"),
				ChatId:      strPtr("oc_feedback_group"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"@_user_1 列表滚动有点卡"}`),
				Mentions: []*larkim.MentionEvent{{
					Key:           strPtr("@_user_1"),
					Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
					MentionedType: strPtr("bot"),
					Name:          strPtr("Calico Test Bot"),
				}},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, fbNoPerm, sink); err != nil {
		t.Fatal(err)
	}
	if len(sp.st.Triggers) != 2 {
		t.Fatalf("expected 2 feedback triggers, got %d", len(sp.st.Triggers))
	}
	trig2 := sp.st.Triggers[1]
	wantMasked := maskIdentifier("ou_colleague_noperm")
	if !strings.Contains(trig2.Text, "发送者："+wantMasked) || strings.Contains(trig2.Text, "ou_colleague_noperm") {
		t.Fatalf("expected masked sender fallback %q, got:\n%s", wantMasked, trig2.Text)
	}

	// 5) Non-allowlisted user clicking a card button (even inside feedback group) -> strictly rejected.
	unauthCard, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_colleague_named"},
			Context:  &larkcallback.Context{OpenChatID: "oc_feedback_group", OpenMessageID: "om_card_x"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": "e1", "opt_idx": "0"}},
		},
	}, sink)
	if err != nil || unauthCard.Toast == nil || unauthCard.Toast.Type != "warning" {
		t.Fatalf("non-allowlisted card callback in feedback group must be rejected, got %+v err=%v", unauthCard, err)
	}

	// 6) Allowlisted owner behavior in feedback group remains 100% unchanged, AND a subsequent
	//    colleague feedback followed by Calico's reply routes strictly to owner DM (never the group!).
	ownerGrpMsg := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_owner_grp"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_owner_grp_1"),
				ChatId:      strPtr("oc_feedback_group"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"@_user_1 看下当前版本"}`),
				Mentions: []*larkim.MentionEvent{{
					Key:           strPtr("@_user_1"),
					Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
					MentionedType: strPtr("bot"),
					Name:          strPtr("Calico Test Bot"),
				}},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, ownerGrpMsg, sink); err != nil {
		t.Fatal(err)
	}
	if len(sp.st.Entries) != 1 || sp.st.Entries[0].Role != "user" || sp.st.Entries[0].Text != "看下当前版本" {
		t.Fatalf("allowlisted owner group @Calico should keep normal behavior, entries=%+v", sp.st.Entries)
	}
	ownerReactCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages/om_owner_grp_1/reactions"
	})
	assertFeishuReactionEmojiInPool(t, ownerReactCall.Body)

	// Now a newer colleague feedback arrives AFTER owner's group message.
	fbAfterOwner := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_fb_after_owner"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_colleague_named")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_fb_4"),
				ChatId:      strPtr("oc_feedback_group"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"@_user_1 导出按钮偶尔点不动"}`),
				Mentions: []*larkim.MentionEvent{{
					Key:           strPtr("@_user_1"),
					Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
					MentionedType: strPtr("bot"),
					Name:          strPtr("Calico Test Bot"),
				}},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, fbAfterOwner, sink); err != nil {
		t.Fatal(err)
	}
	latestTrig := sp.st.Triggers[len(sp.st.Triggers)-1]

	// Calico replies quoting the feedback trigger with --opt buttons -> must route privately to owner DM!
	replyEntry, warn := sp.Reply(mainThread, "群里林同学反馈导出按钮偶尔点不动，要派 worker 排查吗？", latestTrig.ID, []string{"派 worker 排查", "先记下来"}, false)
	if warn != "" {
		t.Fatalf("unexpected reply warning for feedback trigger quote: %q", warn)
	}
	if replyEntry.Re == nil || replyEntry.Re.Who != "群反馈·林同学" || !strings.Contains(replyEntry.Re.Text, "导出按钮偶尔点不动") {
		t.Fatalf("unexpected feedback reply quote: %+v", replyEntry.Re)
	}
	dmCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "派 worker 排查")
	})
	if !strings.Contains(dmCall.Query, "receive_id_type=open_id") || !strings.Contains(dmCall.Body, `"receive_id":"ou_allowed_owner"`) {
		t.Fatalf("feedback reply must go to owner DM (open_id), got query=%q body=%s", dmCall.Query, dmCall.Body)
	}
	// Verify zero /reply calls were ever sent to the feedback group.
	ff.mu.Lock()
	for _, c := range ff.calls {
		if strings.HasSuffix(c.Path, "/reply") || strings.Contains(c.Body, `"receive_id":"oc_feedback_group"`) {
			ff.mu.Unlock()
			t.Fatalf("outbound message leaked into feedback group: %+v", c)
		}
	}
	ff.mu.Unlock()
}

type failingEventSink struct {
	err error
}

func (s failingEventSink) EmitHuman(context.Context, HumanEvent) error { return s.err }
func (s failingEventSink) EmitEvent(context.Context, ExternalEvent) (bool, error) {
	return false, s.err
}
func (s failingEventSink) ReportHealth(HealthState, string) {}

func TestFeishuGroupFeedbackReaction(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	cfgJSON, _ := json.Marshal(FeishuConfig{
		Region:           "cn",
		AppID:            "cli_test_app",
		AllowOpenIDs:     []string{"ou_allowed_owner"},
		FeedbackChatIDs:  []string{"oc_feedback_react"},
		GroupMentionOnly: true,
		InstantChatSync:  true,
	})
	rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
	_ = saveIntegration(sp.db, rec)
	sp.integrations.mu.Lock()
	sp.integrations.records[feishuKind] = rec
	sp.integrations.mu.Unlock()
	fa.mu.Lock()
	fa.activeCfg = parseFeishuConfig(cfgJSON)
	fa.mu.Unlock()

	countReactions := func(msgID string) int {
		ff.mu.Lock()
		defer ff.mu.Unlock()
		n := 0
		for _, c := range ff.calls {
			if c.Method != http.MethodPost || !strings.HasSuffix(c.Path, "/reactions") {
				continue
			}
			if msgID == "" || c.Path == "/open-apis/im/v1/messages/"+msgID+"/reactions" {
				n++
			}
		}
		return n
	}
	makeFeedbackMsg := func(eventID, msgID, chatID, text string, mention bool) *larkim.P2MessageReceiveV1 {
		body, _ := json.Marshal(map[string]string{"text": text})
		var mentions []*larkim.MentionEvent
		if mention {
			mentions = []*larkim.MentionEvent{{
				Key:           strPtr("@_user_1"),
				Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
				MentionedType: strPtr("bot"),
				Name:          strPtr("Calico Test Bot"),
			}}
		}
		return &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: eventID}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_colleague_named")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr(msgID),
					ChatId:      strPtr(chatID),
					ChatType:    strPtr("group"),
					MessageType: strPtr("text"),
					Content:     strPtr(string(body)),
					Mentions:    mentions,
				},
			},
		}
	}

	// 1) Ignored cases: unmentioned chatter, empty mention-only text, and non-feedback group -> zero reactions.
	for _, ev := range []*larkim.P2MessageReceiveV1{
		makeFeedbackMsg("evt_fb_r_nomention", "om_fb_r_nomention", "oc_feedback_react", "普通群聊不艾特", false),
		makeFeedbackMsg("evt_fb_r_empty", "om_fb_r_empty", "oc_feedback_react", "@_user_1   ", true),
		makeFeedbackMsg("evt_fb_r_othergrp", "om_fb_r_othergrp", "oc_other_group", "@_user_1 非反馈群艾特", true),
	} {
		if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
			t.Fatalf("unexpected err for ignored event: %v", err)
		}
	}
	time.Sleep(40 * time.Millisecond)
	if len(sp.st.Triggers) != 0 || countReactions("") != 0 {
		t.Fatalf("ignored feedback events must not trigger or react: triggers=%d reactions=%d", len(sp.st.Triggers), countReactions(""))
	}

	// 2) Valid feedback @mention -> dispatches trigger and sends exactly one reaction from the pool without mutating routes.
	validEv := makeFeedbackMsg("evt_fb_r_ok", "om_fb_r_ok", "oc_feedback_react", "@_user_1 麻烦看下这个问题", true)
	if err := fa.handleMessageReceive(ctx, validEv, sink); err != nil {
		t.Fatalf("valid feedback event: %v", err)
	}
	call := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages/om_fb_r_ok/reactions"
	})
	assertFeishuReactionEmojiInPool(t, call.Body)
	if len(sp.st.Entries) != 0 || len(sp.st.Triggers) != 1 {
		t.Fatalf("unexpected store state after valid feedback: entries=%d triggers=%d", len(sp.st.Entries), len(sp.st.Triggers))
	}
	if strings.Contains(sp.st.Triggers[0].Text, "ou_colleague_named") {
		t.Fatalf("feedback trigger leaked raw open_id:\n%s", sp.st.Triggers[0].Text)
	}
	fa.mu.RLock()
	lastInboundChat, lastP2PChat := fa.lastInbound.chatID, fa.lastP2P.chatID
	fa.mu.RUnlock()
	if lastInboundChat != "" || lastP2PChat != "" {
		t.Fatalf("feedback reaction must not mutate routing: lastInbound=%q lastP2P=%q", lastInboundChat, lastP2PChat)
	}

	// 3) Deduplicated redelivery (same EventID) -> skipped by sink, no duplicate trigger or reaction.
	if err := fa.handleMessageReceive(ctx, validEv, sink); err != nil {
		t.Fatalf("duplicate feedback event: %v", err)
	}
	time.Sleep(40 * time.Millisecond)
	if len(sp.st.Triggers) != 1 || countReactions("om_fb_r_ok") != 1 {
		t.Fatalf("deduplicated feedback event must not re-dispatch or re-react: triggers=%d reactions=%d", len(sp.st.Triggers), countReactions("om_fb_r_ok"))
	}

	// 4) Missing messageID -> dispatches trigger via EventID, skips reaction cleanly.
	noMsgIDEv := makeFeedbackMsg("evt_fb_r_nomsgid", "", "oc_feedback_react", "@_user_1 无消息ID也要能收", true)
	if err := fa.handleMessageReceive(ctx, noMsgIDEv, sink); err != nil {
		t.Fatalf("missing messageID feedback event: %v", err)
	}
	time.Sleep(40 * time.Millisecond)
	if len(sp.st.Triggers) != 2 || countReactions("") != 1 {
		t.Fatalf("missing messageID should still dispatch without adding reaction: triggers=%d reactions=%d", len(sp.st.Triggers), countReactions(""))
	}

	// 5) Dispatch error from sink -> returns error and does not add reaction.
	errEv := makeFeedbackMsg("evt_fb_r_sinkerr", "om_fb_r_sinkerr", "oc_feedback_react", "@_user_1 派发失败不应点赞", true)
	if err := fa.handleMessageReceive(ctx, errEv, failingEventSink{err: context.DeadlineExceeded}); err == nil {
		t.Fatalf("expected error from failingEventSink")
	}
	time.Sleep(40 * time.Millisecond)
	if countReactions("om_fb_r_sinkerr") != 0 {
		t.Fatalf("failed feedback dispatch must not react: reactions=%d", countReactions("om_fb_r_sinkerr"))
	}
}

func TestFeishuReactionEmojiPool(t *testing.T) {
	t.Parallel()

	wantPool := []string{"OK", "Get", "OnIt", "SALUTE", "Typing"}
	if !slices.Equal(feishuReactionEmojis, wantPool) {
		t.Fatalf("feishuReactionEmojis = %v, want %v", feishuReactionEmojis, wantPool)
	}

	// Concurrent picks must stay strictly inside the 5-emoji pool without data races
	// and cover every candidate across sufficient samples.
	const workers = 16
	const perWorker = 200
	var mu sync.Mutex
	seen := make(map[string]int, len(wantPool))
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			local := make(map[string]int, len(wantPool))
			for range perWorker {
				emoji := pickFeishuReactionEmoji()
				if !slices.Contains(feishuReactionEmojis, emoji) {
					t.Errorf("pickFeishuReactionEmoji() = %q, not in pool %v", emoji, feishuReactionEmojis)
					return
				}
				local[emoji]++
			}
			mu.Lock()
			for k, v := range local {
				seen[k] += v
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	for _, emoji := range wantPool {
		if seen[emoji] == 0 {
			t.Fatalf("expected every pool emoji to be sampled across %d draws; missing %q (counts=%v)", workers*perWorker, emoji, seen)
		}
	}

	// Concurrent addReceivedReaction calls must be race-free and always send a valid pool emoji.
	_, _, fa, ff, _ := setupFeishuTestHarness(t)
	fa.mu.RLock()
	client := fa.activeClient
	fa.mu.RUnlock()

	const reqCount = 12
	var reqWG sync.WaitGroup
	reqWG.Add(reqCount)
	for i := range reqCount {
		msgID := "om_pool_" + strconv.Itoa(i)
		go func() {
			defer reqWG.Done()
			fa.addReceivedReaction(client, msgID)
		}()
	}
	reqWG.Wait()

	ff.mu.Lock()
	var matched int
	for _, c := range ff.calls {
		if c.Method == http.MethodPost && strings.HasPrefix(c.Path, "/open-apis/im/v1/messages/om_pool_") && strings.HasSuffix(c.Path, "/reactions") {
			assertFeishuReactionEmojiInPool(t, c.Body)
			matched++
		}
	}
	ff.mu.Unlock()
	if matched != reqCount {
		t.Fatalf("recorded %d reaction requests, want %d", matched, reqCount)
	}
}

func TestFeishuReadCursorAckAndUnquotedReplySync(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	waitMapping := func(entryID string) string {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if rec, _ := getIntegrationMessage(sp.db, entryID, feishuKind); rec != nil && rec.ExternalID != "" {
				return rec.ExternalID
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("integration_messages mapping missing for %s", entryID)
		return ""
	}
	sendP2P := func(eventID, msgID, text string) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"text": text})
		ev := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: eventID}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr(msgID),
					ChatId:      strPtr("oc_p2p_owner"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr("text"),
					Content:     strPtr(string(body)),
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
			t.Fatalf("handleMessageReceive(%s): %v", eventID, err)
		}
	}

	// 1) Feishu p2p message advances chat:main read cursor monotonically and persists to SQLite.
	sendP2P("evt_rc_1", "om_rc_1", "帮我看下发布状态")
	sp.mu.Lock()
	u1 := sp.st.Entries[len(sp.st.Entries)-1]
	sp.mu.Unlock()
	if got := sp.LastReadEntryID(); got != u1.ID {
		t.Fatalf("LastReadEntryID after Feishu p2p = %q, want %q", got, u1.ID)
	}
	reloaded, err := loadState(sp.db, sp.dir)
	if err != nil || reloaded.LastReadEntryID != u1.ID {
		t.Fatalf("persisted LastReadEntryID = %q (err=%v), want %q", reloaded.LastReadEntryID, err, u1.ID)
	}

	// 2) Feishu card ack click: unified「已标记处理」copy, clears pending, advances read cursor monotonically.
	chkOld, _ := sp.Reply(mainThread, "请手动审批旧工单 #1", "", nil, true)
	chkNew, _ := sp.Reply(mainThread, "请手动审批新工单 #2", "", nil, true)
	waitMapping(chkOld.ID)
	waitMapping(chkNew.ID)

	ackRespNew, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_ack_new"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_owner", OpenMessageID: "om_chk_new"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "ack", "entry_id": chkNew.ID}},
		},
	}, sink)
	if err != nil {
		t.Fatalf("ack chkNew: %v", err)
	}
	if ackRespNew.Toast == nil || ackRespNew.Toast.Content != "已标记处理" {
		t.Fatalf("ack toast = %+v, want 已标记处理", ackRespNew.Toast)
	}
	ackCardRaw, _ := json.Marshal(ackRespNew.Card.Data)
	if !strings.Contains(string(ackCardRaw), "已标记处理") || strings.Contains(string(ackCardRaw), "已看") {
		t.Fatalf("ack updated card unexpected: %s", string(ackCardRaw))
	}
	if got := sp.LastReadEntryID(); got != chkNew.ID {
		t.Fatalf("LastReadEntryID after ack chkNew = %q, want %q", got, chkNew.ID)
	}

	// Clicking an older ack card must NOT regress LastReadEntryID backward.
	if _, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_ack_old"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_owner", OpenMessageID: "om_chk_old"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "ack", "entry_id": chkOld.ID}},
		},
	}, sink); err != nil {
		t.Fatalf("ack chkOld: %v", err)
	}
	if got := sp.LastReadEntryID(); got != chkNew.ID {
		t.Fatalf("LastReadEntryID regressed on older ack: got %q, want %q", got, chkNew.ID)
	}

	// 3) Feishu pick_opt callback silently stamps DecisionPick in-place without
	// adding a user bubble, and advances read cursor monotonically to optCard.ID.
	optCard, _ := sp.Reply(mainThread, "要现在切流量吗？", "", []string{"切 10%", "先观望"}, false)
	waitMapping(optCard.ID)
	sp.mu.Lock()
	entriesBeforePickOpt := len(sp.st.Entries)
	sp.mu.Unlock()
	if _, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_opt_1"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_owner", OpenMessageID: "om_opt_1"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": optCard.ID, "opt_idx": "0"}},
		},
	}, sink); err != nil {
		t.Fatalf("pick_opt: %v", err)
	}
	sp.mu.Lock()
	entriesAfterPickOpt := len(sp.st.Entries)
	pickedOpt := sp.findEntryLocked(optCard.ID)
	var pickedOptState, pickedOptText string
	if pickedOpt != nil && pickedOpt.Pick != nil {
		pickedOptState, pickedOptText = pickedOpt.Pick.State, pickedOpt.Pick.Text
	}
	sp.mu.Unlock()
	if entriesAfterPickOpt != entriesBeforePickOpt {
		t.Fatalf("pick_opt added unexpected entry: entries %d -> %d", entriesBeforePickOpt, entriesAfterPickOpt)
	}
	if pickedOptState != "picked" || pickedOptText != "切 10%" {
		t.Fatalf("optCard.Pick = (%q, %q), want (picked, 切 10%%)", pickedOptState, pickedOptText)
	}
	if got := sp.LastReadEntryID(); got != optCard.ID || idNum(got) <= idNum(chkNew.ID) {
		t.Fatalf("LastReadEntryID after pick_opt = %q, want %q (> %q)", got, optCard.ID, chkNew.ID)
	}

	// 4) Unquoted Feishu text right after an immediate <5m --opt card NEVER
	// auto-recedes it and NEVER gray-patches the Feishu card; both optDirect
	// and optAsyncOld stay pending until explicit pick/dismiss.
	optAsyncOld, _ := sp.Reply(mainThread, "异步旧问题：要归档日志吗？", "", []string{"归档", "保留"}, false)
	optDirect, _ := sp.Reply(mainThread, "日志级别要调回 info 吗？", "", []string{"调回 info", "保持 debug"}, false)
	optDirectMsgID := waitMapping(optDirect.ID)
	sendP2P("evt_rc_direct_opt", "om_rc_direct_opt", "顺便查下今天的构建状态")
	sp.mu.Lock()
	pendAfterUnquoted := sp.pendingLocked(time.Now())
	optDirectPick := sp.findEntryLocked(optDirect.ID).Pick
	sp.mu.Unlock()
	if len(pendAfterUnquoted) != 2 || pendAfterUnquoted[0].ID != optDirect.ID || pendAfterUnquoted[1].ID != optAsyncOld.ID {
		t.Fatalf("unquoted Feishu text must keep both optDirect and optAsyncOld pending, got %+v", pendAfterUnquoted)
	}
	if optDirectPick != nil {
		t.Fatalf("optDirect.Pick = %+v, want nil (no auto-recede)", optDirectPick)
	}
	time.Sleep(80 * time.Millisecond)
	ff.mu.Lock()
	for _, c := range ff.calls {
		if c.Method == http.MethodPatch && c.Path == "/open-apis/im/v1/messages/"+optDirectMsgID {
			ff.mu.Unlock()
			t.Fatalf("unquoted Feishu text must NOT gray-patch open --opt card: %s", extractCardContent(c.Body))
		}
	}
	ff.mu.Unlock()
	// Explicit dismiss resolves both and gray-patches the Feishu card cleanly.
	sp.Dismiss(optAsyncOld.ID)
	sp.Dismiss(optDirect.ID)
	patchOpt := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPatch && c.Path == "/open-apis/im/v1/messages/"+optDirectMsgID
	})
	if raw := extractCardContent(patchOpt.Body); !strings.Contains(raw, "已在网页端标记已处理") || !strings.Contains(raw, `"template":"grey"`) {
		t.Fatalf("expected dismiss to gray-patch --opt card, got: %s", raw)
	}

	// 5) Unquoted Feishu text reply right after a pure --check card must NOT clear pending
	// or gray-patch the card, while still advancing LastReadEntryID.
	chkGuard, _ := sp.Reply(mainThread, "请手动给测试集群续签证书（办完点已处理）", "", nil, true)
	chkGuardMsgID := waitMapping(chkGuard.ID)
	sendP2P("evt_rc_unrelated", "om_rc_unrelated", "顺便帮我查一下今天构建数")
	sp.mu.Lock()
	uUnrelated := sp.st.Entries[len(sp.st.Entries)-1]
	pendNow := sp.pendingLocked(time.Now())
	sp.mu.Unlock()
	if got := sp.LastReadEntryID(); got != uUnrelated.ID {
		t.Fatalf("LastReadEntryID after unrelated Feishu msg = %q, want %q", got, uUnrelated.ID)
	}
	if len(pendNow) != 1 || pendNow[0].ID != chkGuard.ID {
		t.Fatalf("unrelated Feishu text must keep pure --check pending, got %+v", pendNow)
	}
	time.Sleep(80 * time.Millisecond)
	ff.mu.Lock()
	for _, c := range ff.calls {
		if c.Method == http.MethodPatch && c.Path == "/open-apis/im/v1/messages/"+chkGuardMsgID {
			ff.mu.Unlock()
			t.Fatalf("unrelated Feishu text must NOT gray-patch pure --check card: %s", extractCardContent(c.Body))
		}
	}
	ff.mu.Unlock()
}

func TestFeishuQuotedMessageTextImagePostAndFeedback(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 20
	ctx := context.Background()

	// Configure a feedback group too so we verify all three inbound paths:
	// p2p, owner group @Calico, and monitored feedback group @Calico.
	cfgJSON, _ := json.Marshal(FeishuConfig{
		Region:           "cn",
		AppID:            "cli_test_app",
		AllowOpenIDs:     []string{"ou_allowed_owner"},
		FeedbackChatIDs:  []string{"oc_feedback_group"},
		GroupMentionOnly: true,
		InstantChatSync:  true,
	})
	fa.mu.Lock()
	fa.activeCfg = parseFeishuConfig(cfgJSON)
	fa.mu.Unlock()

	png1 := []byte("\x89PNG\r\n\x1a\nquoted-image-one")
	png2 := []byte("\x89PNG\r\n\x1a\nquoted-image-two")
	png3 := []byte("\x89PNG\r\n\x1a\nquoted-image-three")
	png4 := []byte("\x89PNG\r\n\x1a\nquoted-image-four")
	png5 := []byte("\x89PNG\r\n\x1a\nquoted-image-five")
	pngMain := []byte("\x89PNG\r\n\x1a\nmain-image-bytes")

	ff.mu.Lock()
	ff.messages["om_parent_text"] = fakeFeishuMessage{
		MessageID: "om_parent_text",
		MsgType:   "text",
		Content:   `{"text":"@_user_1 昨晚发布后 QPS 掉了一半，日志见集群 A"}`,
		Mentions: []map[string]any{
			{"key": "@_user_1", "name": "林同学"},
		},
	}
	ff.messages["om_parent_img"] = fakeFeishuMessage{
		MessageID: "om_parent_img",
		MsgType:   "image",
		Content:   `{"image_key":"img_parent_1"}`,
	}
	ff.messages["om_parent_post"] = fakeFeishuMessage{
		MessageID: "om_parent_post",
		MsgType:   "post",
		Content:   `{"zh_cn":{"title":"巡检汇总","content":[[{"tag":"text","text":"发现两处异常"},{"tag":"img","image_key":"img_post_1"}],[{"tag":"a","text":"监控链接","href":"https://example.com/dash"},{"tag":"img","image_key":"img_post_2"}]]}}`,
	}
	ff.messages["om_parent_many_imgs"] = fakeFeishuMessage{
		MessageID: "om_parent_many_imgs",
		MsgType:   "post",
		Content:   `{"title":"多图报告","content":[[{"tag":"img","image_key":"img_cap_1"},{"tag":"img","image_key":"img_cap_2"},{"tag":"img","image_key":"img_cap_3"},{"tag":"img","image_key":"img_cap_4"},{"tag":"img","image_key":"img_cap_5"},{"tag":"img","image_key":"img_cap_1"}]]}`,
	}
	ff.messages["om_parent_deleted"] = fakeFeishuMessage{
		MessageID: "om_parent_deleted",
		MsgType:   "text",
		Deleted:   true,
		Content:   `{"text":"should not leak"}`,
	}
	ff.resources["img_parent_1"] = fakeFeishuResource{Data: png1, FileName: "err-shot.png"}
	ff.resources["img_post_1"] = fakeFeishuResource{Data: png1, FileName: "p1.png"}
	ff.resources["img_post_2"] = fakeFeishuResource{Data: png2, FileName: "p2.png"}
	ff.resources["img_cap_1"] = fakeFeishuResource{Data: png1, FileName: "c1.png"}
	ff.resources["img_cap_2"] = fakeFeishuResource{Data: png2, FileName: "c2.png"}
	ff.resources["img_cap_3"] = fakeFeishuResource{Data: png3, FileName: "c3.png"}
	ff.resources["img_cap_4"] = fakeFeishuResource{Data: png4, FileName: "c4.png"}
	ff.resources["img_cap_5"] = fakeFeishuResource{Data: png5, FileName: "c5.png"}
	ff.resources["img_main_1"] = fakeFeishuResource{Data: pngMain, FileName: "main.png"}
	ff.mu.Unlock()

	// 1) Quoted plain text in p2p: mention placeholder resolved + quoted block prepended.
	evText := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_q_text"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_child_1"),
				ParentId:    strPtr("om_parent_text"),
				ChatId:      strPtr("oc_p2p_owner"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"帮我先查下是不是配置变更导致的"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evText, sink); err != nil {
		t.Fatalf("quoted text: %v", err)
	}
	got1 := sp.st.Entries[len(sp.st.Entries)-1].Text
	for _, want := range []string{"[引用消息]", "> @林同学 昨晚发布后 QPS 掉了一半，日志见集群 A", "帮我先查下是不是配置变更导致的"} {
		if !strings.Contains(got1, want) {
			t.Fatalf("quoted text entry missing %q:\n%s", want, got1)
		}
	}
	if strings.Contains(got1, "@_user_1") {
		t.Fatalf("raw mention key leaked in quoted text:\n%s", got1)
	}

	// 2) Quoted image in owner group @Calico: fetches resource using parent_id and attaches path.
	evImg := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_q_img"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_child_2"),
				ParentId:    strPtr("om_parent_img"),
				ChatId:      strPtr("oc_owner_group"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"@_user_1 看下这张报错截图"}`),
				Mentions: []*larkim.MentionEvent{{
					Key:           strPtr("@_user_1"),
					Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
					MentionedType: strPtr("bot"),
					Name:          strPtr("Calico Test Bot"),
				}},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evImg, sink); err != nil {
		t.Fatalf("quoted image: %v", err)
	}
	got2 := sp.st.Entries[len(sp.st.Entries)-1].Text
	if !strings.Contains(got2, "看下这张报错截图") {
		t.Fatalf("quoted image missing context:\n%s", got2)
	}
	if strings.Contains(got2, "[引用图片]") {
		t.Fatalf("clean quoted image should not prepend redundant [引用图片] banner:\n%s", got2)
	}
	attIdx := strings.LastIndex(got2, "附件：\n")
	if attIdx < 0 {
		t.Fatalf("quoted image missing 附件： block:\n%s", got2)
	}
	savedPath := strings.TrimSpace(got2[attIdx+len("附件：\n"):])
	if !strings.Contains(savedPath, filepath.Join("uploads", time.Now().Format("20060102"))) {
		t.Fatalf("quoted image saved in unexpected dir: %q", savedPath)
	}
	rawImg, err := os.ReadFile(savedPath)
	if err != nil || !bytes.Equal(rawImg, png1) {
		t.Fatalf("quoted image bytes mismatch: err=%v got=%q", err, string(rawImg))
	}
	// Verify MessageResource.Get targeted parent_id (om_parent_img), NOT child message_id.
	ff.mu.Lock()
	foundParentResCall := false
	for _, c := range ff.calls {
		if c.Method == http.MethodGet && c.Path == "/open-apis/im/v1/messages/om_parent_img/resources/img_parent_1" {
			foundParentResCall = true
		}
	}
	ff.mu.Unlock()
	if !foundParentResCall {
		t.Fatal("expected MessageResource.Get to use parent_id om_parent_img")
	}

	// 3) Quoted rich-text post with locale wrapper (zh_cn) + 2 images, while current message ALSO has an image:
	//    all image paths must merge into ONE trailing 附件：\n block.
	evPost := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_q_post"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_child_3"),
				ParentId:    strPtr("om_parent_post"),
				ChatId:      strPtr("oc_p2p_owner"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("image"),
				Content:     strPtr(`{"image_key":"img_main_1"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evPost, sink); err != nil {
		t.Fatalf("quoted post: %v", err)
	}
	got3 := sp.st.Entries[len(sp.st.Entries)-1].Text
	for _, want := range []string{"[引用消息（含 2 张图片）]", "> 巡检汇总", "> 发现两处异常", "[监控链接](https://example.com/dash)"} {
		if !strings.Contains(got3, want) {
			t.Fatalf("quoted post missing %q:\n%s", want, got3)
		}
	}
	if strings.Count(got3, "附件：\n") != 1 {
		t.Fatalf("expected single trailing 附件： block, got:\n%s", got3)
	}
	paths3 := strings.Split(strings.TrimSpace(got3[strings.LastIndex(got3, "附件：\n")+len("附件：\n"):]), "\n")
	if len(paths3) != 3 {
		t.Fatalf("expected 3 merged attachment paths (2 quoted + 1 main), got %d: %v", len(paths3), paths3)
	}
	for i, wantBytes := range [][]byte{png1, png2, pngMain} {
		b, rerr := os.ReadFile(paths3[i])
		if rerr != nil || !bytes.Equal(b, wantBytes) {
			t.Fatalf("attachment[%d] (%s) mismatch: err=%v", i, paths3[i], rerr)
		}
	}

	// 4) Max 4 images cap: post with 5 unique (+1 dup) images downloads only first 4 and notes 1 omitted.
	evCap := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_q_cap"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_child_4"),
				ParentId:    strPtr("om_parent_many_imgs"),
				ChatId:      strPtr("oc_p2p_owner"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"全看一遍"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evCap, sink); err != nil {
		t.Fatalf("quoted max images: %v", err)
	}
	got4 := sp.st.Entries[len(sp.st.Entries)-1].Text
	if !strings.Contains(got4, "含 4 张图片") || !strings.Contains(got4, "另略去 1 张") {
		t.Fatalf("expected max-4 image cap notice, got:\n%s", got4)
	}
	paths4 := strings.Split(strings.TrimSpace(got4[strings.LastIndex(got4, "附件：\n")+len("附件：\n"):]), "\n")
	if len(paths4) != 4 {
		t.Fatalf("expected exactly 4 saved images, got %d: %v", len(paths4), paths4)
	}
	ff.mu.Lock()
	for _, c := range ff.calls {
		if strings.HasSuffix(c.Path, "/resources/img_cap_5") {
			ff.mu.Unlock()
			t.Fatal("5th unique quoted image should not have been downloaded")
		}
	}
	ff.mu.Unlock()

	// 5) Monitored feedback group: colleague @Calico quoting a screenshot passes quoted context + image path
	//    into read-only feedback trigger without creating fake owner entry or replying to group.
	entriesBeforeFB := len(sp.st.Entries)
	evFB := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_q_fb"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_colleague_named")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_fb_quote"),
				ParentId:    strPtr("om_parent_img"),
				ChatId:      strPtr("oc_feedback_group"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"@_user_1 暗色模式下这里文字重叠了"}`),
				Mentions: []*larkim.MentionEvent{{
					Key:           strPtr("@_user_1"),
					Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
					MentionedType: strPtr("bot"),
					Name:          strPtr("Calico Test Bot"),
				}},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evFB, sink); err != nil {
		t.Fatalf("feedback quoted image: %v", err)
	}
	if len(sp.st.Entries) != entriesBeforeFB {
		t.Fatal("feedback group quoted message must not create owner user entry")
	}
	fbTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	for _, want := range []string{feishuGroupFeedbackTag, "暗色模式下这里文字重叠了", "附件：\n"} {
		if !strings.Contains(fbTrig.Text, want) {
			t.Fatalf("feedback quoted trigger missing %q:\n%s", want, fbTrig.Text)
		}
	}
	if strings.Contains(fbTrig.Text, "[引用图片]") {
		t.Fatalf("clean feedback quoted image should not prepend redundant [引用图片]:\n%s", fbTrig.Text)
	}

	// 6) Recalled/deleted parent message shows clean placeholder without leaking content.
	evDel := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_q_del"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_child_del"),
				ParentId:    strPtr("om_parent_deleted"),
				ChatId:      strPtr("oc_p2p_owner"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"忽略刚才那条"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evDel, sink); err != nil {
		t.Fatalf("quoted deleted: %v", err)
	}
	gotDel := sp.st.Entries[len(sp.st.Entries)-1].Text
	if !strings.Contains(gotDel, "[原消息已撤回]") || strings.Contains(gotDel, "should not leak") {
		t.Fatalf("unexpected deleted parent formatting:\n%s", gotDel)
	}
}

func TestFeishuQuotedMessageFailureDegradationAndLimits(t *testing.T) {
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 20
	ctx := context.Background()

	origFetchTimeout := feishuQuoteFetchTimeout
	origImgTimeout := feishuQuoteImageTimeout
	origTotalTimeout := feishuQuoteTotalTimeout
	origMaxBytes := feishuQuoteMaxImageBytes
	t.Cleanup(func() {
		feishuQuoteFetchTimeout = origFetchTimeout
		feishuQuoteImageTimeout = origImgTimeout
		feishuQuoteTotalTimeout = origTotalTimeout
		feishuQuoteMaxImageBytes = origMaxBytes
	})

	ff.mu.Lock()
	ff.messages["om_parent_err"] = fakeFeishuMessage{
		MessageID: "om_parent_err",
		Code:      99991672,
		Msg:       "no permission to read message",
	}
	ff.messages["om_parent_slow"] = fakeFeishuMessage{
		MessageID: "om_parent_slow",
		MsgType:   "text",
		Content:   `{"text":"too slow"}`,
		Delay:     400 * time.Millisecond,
	}
	ff.messages["om_parent_img_fail"] = fakeFeishuMessage{
		MessageID: "om_parent_img_fail",
		MsgType:   "image",
		Content:   `{"image_key":"img_broken"}`,
	}
	ff.messages["om_parent_img_big"] = fakeFeishuMessage{
		MessageID: "om_parent_img_big",
		MsgType:   "post",
		Content:   `{"title":"含超大图","content":[[{"tag":"img","image_key":"img_oversized"},{"tag":"img","image_key":"img_small_ok"}]]}`,
	}
	ff.resources["img_broken"] = fakeFeishuResource{Code: 234001, Msg: "resource expired"}
	ff.resources["img_oversized"] = fakeFeishuResource{Data: bytes.Repeat([]byte("X"), 128), FileName: "huge.png"}
	ff.resources["img_small_ok"] = fakeFeishuResource{Data: []byte("tiny-png"), FileName: "ok.png"}
	ff.mu.Unlock()

	// 1) im.v1.message.get permission error degrades cleanly without blocking main message.
	evErr := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_deg_err"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_deg_1"),
				ParentId:    strPtr("om_parent_err"),
				ChatId:      strPtr("oc_p2p_owner"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"拉取父消息失败也要收到我"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evErr, sink); err != nil {
		t.Fatalf("degraded parent error failed: %v", err)
	}
	if got := sp.st.Entries[len(sp.st.Entries)-1].Text; got != "拉取父消息失败也要收到我" {
		t.Fatalf("expected clean main text on parent API error, got %q", got)
	}

	// 2) im.v1.message.get timeout degrades quickly without blocking main message.
	feishuQuoteFetchTimeout = 60 * time.Millisecond
	start := time.Now()
	evSlow := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_deg_slow"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_deg_2"),
				ParentId:    strPtr("om_parent_slow"),
				ChatId:      strPtr("oc_p2p_owner"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"超时也不能卡死主消息"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evSlow, sink); err != nil {
		t.Fatalf("degraded timeout failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Fatalf("quote fetch timeout took too long: %v", elapsed)
	}
	if got := sp.st.Entries[len(sp.st.Entries)-1].Text; got != "超时也不能卡死主消息" {
		t.Fatalf("expected clean main text on timeout, got %q", got)
	}
	feishuQuoteFetchTimeout = origFetchTimeout

	// 3) Parent image download fails: degrades gracefully with fallback label and delivers main message.
	evImgFail := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_deg_img"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_deg_3"),
				ParentId:    strPtr("om_parent_img_fail"),
				ChatId:      strPtr("oc_p2p_owner"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"这张图过期了但文字得送到"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evImgFail, sink); err != nil {
		t.Fatalf("degraded image download failed: %v", err)
	}
	gotImgFail := sp.st.Entries[len(sp.st.Entries)-1].Text
	if !strings.Contains(gotImgFail, "[引用图片（下载失败）]") || !strings.Contains(gotImgFail, "这张图过期了但文字得送到") {
		t.Fatalf("unexpected degraded image message:\n%s", gotImgFail)
	}

	// 4) Single-image size limit enforcement: oversized image rejected & deleted, sibling image & main text delivered.
	feishuQuoteMaxImageBytes = 64
	evBig := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_deg_big"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_deg_4"),
				ParentId:    strPtr("om_parent_img_big"),
				ChatId:      strPtr("oc_p2p_owner"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"看下正常那张图"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evBig, sink); err != nil {
		t.Fatalf("size-limited quoted image failed: %v", err)
	}
	gotBig := sp.st.Entries[len(sp.st.Entries)-1].Text
	if !strings.Contains(gotBig, "含 1 张图片") || !strings.Contains(gotBig, "1 张图片下载失败") || !strings.Contains(gotBig, "看下正常那张图") {
		t.Fatalf("unexpected size-limited message:\n%s", gotBig)
	}
	savedOK := strings.TrimSpace(gotBig[strings.LastIndex(gotBig, "附件：\n")+len("附件：\n"):])
	if b, err := os.ReadFile(savedOK); err != nil || string(b) != "tiny-png" {
		t.Fatalf("expected only tiny-png saved, got %q err=%v", string(b), err)
	}

	// 5) Unauthorized sender quoting a parent message must never trigger im.v1.message.get.
	ff.mu.Lock()
	callsBeforeUnauth := len(ff.calls)
	ff.mu.Unlock()
	evUnauth := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_deg_unauth"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_stranger")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_deg_5"),
				ParentId:    strPtr("om_parent_err"),
				ChatId:      strPtr("oc_p2p_stranger"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"probe"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evUnauth, sink); err != nil {
		t.Fatalf("unauthorized quote failed: %v", err)
	}
	ff.mu.Lock()
	callsUnauth := slices.Clone(ff.calls[callsBeforeUnauth:])
	ff.mu.Unlock()
	for _, c := range callsUnauth { // the allowed sender's reaction may still arrive here
		if !strings.Contains(c.Path, "/om_deg_4/reactions") {
			t.Fatalf("unauthorized sender triggered Feishu API call %+v", c)
		}
	}
}

func TestFeishuQuotedInteractiveCardsAndOwnCardRecovery(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 30
	ctx := context.Background()

	// 1) Calico sends its own Card JSON 2.0 via SendReply; Feishu im.v1.message.get
	//    returns the downgraded client-upgrade placeholder + non-downloadable system icon.
	//    Quoting that card must recover Calico's real original text without bogus image errors.
	replyEntry, _ := sp.Reply(mainThread, "已完成接口改造，准备切 v0.2.79 发布。", "", nil)
	sp.integrations.SendReply(ctx, replyEntry, "http://127.0.0.1:7788/#/calico")

	rec, err := getIntegrationMessage(sp.db, replyEntry.ID, feishuKind)
	if err != nil || rec == nil || rec.ExternalID == "" {
		t.Fatalf("expected persisted outbound card mapping, got rec=%+v err=%v", rec, err)
	}
	ownCardMsgID := rec.ExternalID

	ff.mu.Lock()
	ff.messages[ownCardMsgID] = fakeFeishuMessage{
		MessageID: ownCardMsgID,
		MsgType:   "interactive",
		Content:   `{"title":"Calico","elements":[[{"tag":"img","image_key":"img_v3_02ad_system_placeholder"},{"tag":"text","text":"请升级至最新版本客户端，以查看内容"}]]}`,
	}
	ff.resources["img_v3_02ad_system_placeholder"] = fakeFeishuResource{Code: 14005, Msg: "Resource Has Been Deleted"}
	callsBeforeOwnQuote := len(ff.calls)
	ff.mu.Unlock()

	sendQuote := func(evID, msgID, parentID, text string) string {
		t.Helper()
		ev := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: evID}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr(msgID),
					ParentId:    strPtr(parentID),
					ChatId:      strPtr("oc_p2p_owner"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":` + strconv.Quote(text) + `}`),
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
			t.Fatalf("handleMessageReceive(%s): %v", evID, err)
		}
		return sp.st.Entries[len(sp.st.Entries)-1].Text
	}

	gotOwn := sendQuote("evt_q_own_1", "om_q_own_1", ownCardMsgID, "顺便在卡片底部加一个官网链接")
	if !strings.Contains(gotOwn, "已完成接口改造，准备切 v0.2.79 发布。") || !strings.Contains(gotOwn, "顺便在卡片底部加一个官网链接") {
		t.Fatalf("quoted own card missing real text:\n%s", gotOwn)
	}
	for _, bad := range []string{"请升级至最新版本客户端", "图片下载失败"} {
		if strings.Contains(gotOwn, bad) {
			t.Fatalf("quoted own card leaked %q:\n%s", bad, gotOwn)
		}
	}
	// Simulate hub restart (clear in-memory cache); DB mapping must still recover real text.
	fa.mu.Lock()
	fa.sentCards = map[string]string{}
	fa.sentCardOrder = nil
	fa.mu.Unlock()

	gotOwnAfterRestart := sendQuote("evt_q_own_2", "om_q_own_2", ownCardMsgID, "重启后引用也要恢复原文")
	if !strings.Contains(gotOwnAfterRestart, "已完成接口改造，准备切 v0.2.79 发布。") {
		t.Fatalf("quoted own card after restart missing real text:\n%s", gotOwnAfterRestart)
	}
	ff.mu.Lock()
	if len(ff.calls) != callsBeforeOwnQuote {
		// Only async reaction calls (POST .../reactions) are expected, never GET message or resource for own card.
		for _, c := range ff.calls[callsBeforeOwnQuote:] {
			if c.Method == http.MethodGet {
				ff.mu.Unlock()
				t.Fatalf("unexpected Feishu GET call for own quoted card: %s %s", c.Method, c.Path)
			}
		}
	}
	ff.mu.Unlock()

	// 2) External Card 2.0 payload with real body.elements (markdown, column_set, non-downloadable card image,
	//    button, and legacy homepage footer): extracts real text cleanly without false image download failure.
	card20JSON, err := marshalCardJSON(map[string]any{
		"schema": "2.0",
		"header": map[string]any{
			"title": map[string]string{"tag": "plain_text", "content": "发布提醒"},
		},
		"body": map[string]any{
			"elements": []any{
				map[string]any{"tag": "markdown", "content": "流水线已通过，等待审批。"},
				map[string]any{
					"tag": "column_set",
					"columns": []any{
						map[string]any{
							"tag": "column",
							"elements": []any{
								map[string]any{"tag": "markdown", "content": "版本：v0.2.79"},
							},
						},
					},
				},
				map[string]any{"tag": "img", "img_key": "img_v3_card_logo"},
				map[string]any{"tag": "button", "text": map[string]string{"tag": "plain_text", "content": "打开详情"}},
				map[string]any{"tag": "hr"},
				map[string]any{"tag": "markdown", "text_size": "notation", "content": legacyLarkFooterMarkdown},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	pngCard := []byte("\x89PNG\r\n\x1a\ncard-real-image")
	ff.mu.Lock()
	ff.messages["om_ext_card_20"] = fakeFeishuMessage{
		MessageID: "om_ext_card_20",
		MsgType:   "interactive",
		Content:   card20JSON,
	}
	ff.messages["om_ext_card_downgraded"] = fakeFeishuMessage{
		MessageID: "om_ext_card_downgraded",
		MsgType:   "interactive",
		Content:   `{"title":"Calico","elements":[[{"tag":"img","image_key":"img_v3_02ad_downgrade_icon"},{"tag":"text","text":"请升级至最新版本客户端，以查看内容"}]]}`,
	}
	ff.messages["om_ext_card_downgraded_en"] = fakeFeishuMessage{
		MessageID: "om_ext_card_downgraded_en",
		MsgType:   "interactive",
		Content:   `{"elements":[[{"tag":"text","text":"Please upgrade to the latest version of Lark to view the content."}]]}`,
	}
	ff.messages["om_ext_card_img_only_fail"] = fakeFeishuMessage{
		MessageID: "om_ext_card_img_only_fail",
		MsgType:   "interactive",
		Content:   `{"elements":[[{"tag":"img","image_key":"img_v3_card_logo"}]]}`,
	}
	ff.messages["om_ext_card_img_ok"] = fakeFeishuMessage{
		MessageID: "om_ext_card_img_ok",
		MsgType:   "interactive",
		Content:   `{"title":"截图卡片","elements":[[{"tag":"text","text":"请看附图"},{"tag":"img","image_key":"img_card_ok"}]]}`,
	}
	ff.resources["img_v3_card_logo"] = fakeFeishuResource{Code: 14005, Msg: "Resource Has Been Deleted"}
	ff.resources["img_v3_02ad_downgrade_icon"] = fakeFeishuResource{Code: 14005, Msg: "Resource Has Been Deleted"}
	ff.resources["img_card_ok"] = fakeFeishuResource{Data: pngCard, FileName: "card.png"}
	ff.mu.Unlock()

	gotExt20 := sendQuote("evt_q_ext_20", "om_q_ext_20", "om_ext_card_20", "批准发版")
	for _, want := range []string{"[引用消息]", "> 发布提醒", "> 流水线已通过，等待审批。", "> 版本：v0.2.79", "批准发版"} {
		if !strings.Contains(gotExt20, want) {
			t.Fatalf("quoted Card 2.0 missing %q:\n%s", want, gotExt20)
		}
	}
	for _, bad := range []string{"图片下载失败", "打开详情", legacyCalicoHomepageURL} {
		if strings.Contains(gotExt20, bad) {
			t.Fatalf("quoted Card 2.0 should not contain %q:\n%s", bad, gotExt20)
		}
	}

	// 3) External downgraded Card 2.0: strips upgrade placeholder and skips downgrade icon completely.
	gotDown := sendQuote("evt_q_ext_down", "om_q_ext_down", "om_ext_card_downgraded", "看下这条")
	if !strings.Contains(gotDown, "> [飞书卡片：Calico]") || !strings.Contains(gotDown, "看下这条") {
		t.Fatalf("unexpected downgraded card formatting:\n%s", gotDown)
	}
	for _, bad := range []string{"请升级至最新版本客户端", "图片下载失败"} {
		if strings.Contains(gotDown, bad) {
			t.Fatalf("downgraded card leaked %q:\n%s", bad, gotDown)
		}
	}
	ff.mu.Lock()
	for _, c := range ff.calls {
		if strings.Contains(c.Path, "img_v3_02ad_downgrade_icon") {
			ff.mu.Unlock()
			t.Fatalf("downgraded card should never attempt downloading placeholder icon: %s", c.Path)
		}
	}
	ff.mu.Unlock()

	// 4) English downgrade placeholder without title falls back to clean generic card label.
	gotDownEn := sendQuote("evt_q_ext_down_en", "om_q_ext_down_en", "om_ext_card_downgraded_en", "check this")
	if !strings.Contains(gotDownEn, "> [飞书卡片消息]") || strings.Contains(strings.ToLower(gotDownEn), "please upgrade") {
		t.Fatalf("unexpected english downgraded card formatting:\n%s", gotDownEn)
	}

	// 5) Card with only a non-downloadable card image key falls back cleanly without false image error.
	gotImgOnlyFail := sendQuote("evt_q_ext_img_fail", "om_q_ext_img_fail", "om_ext_card_img_only_fail", "这张卡片")
	if !strings.Contains(gotImgOnlyFail, "> [飞书卡片消息]") || strings.Contains(gotImgOnlyFail, "图片下载失败") || strings.Contains(gotImgOnlyFail, "下载失败") {
		t.Fatalf("unexpected image-only card fallback:\n%s", gotImgOnlyFail)
	}

	// 6) Card with a downloadable image still attaches it cleanly alongside real text.
	gotImgOK := sendQuote("evt_q_ext_img_ok", "om_q_ext_img_ok", "om_ext_card_img_ok", "收到")
	if !strings.Contains(gotImgOK, "含 1 张图片") || !strings.Contains(gotImgOK, "> 请看附图") || !strings.Contains(gotImgOK, "附件：\n") {
		t.Fatalf("unexpected downloadable card image formatting:\n%s", gotImgOK)
	}
}

func TestCleanFeishuInboundHTML(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "single_p_paragraph",
			in:   "<p>看看这个 case</p>",
			want: "看看这个 case",
		},
		{
			name: "multi_p_paragraphs",
			in:   "<p>第一段</p><p>第二段</p>",
			want: "第一段\n第二段",
		},
		{
			name: "multi_p_with_newlines_and_blank_br",
			in:   "<p>第一段</p>\n<p><br></p>\n<p>第二段</p>",
			want: "第一段\n\n第二段",
		},
		{
			name: "br_variants_and_trailing_br",
			in:   "<p>第一行<br>第二行<br/>第三行<br /></p>",
			want: "第一行\n第二行\n第三行",
		},
		{
			name: "html_entities_and_nbsp",
			in:   "<p>a &lt; b &amp;&amp; c &gt; d&nbsp;&quot;ok&quot;</p>",
			want: `a < b && c > d "ok"`,
		},
		{
			name: "escaped_html_code_inside_p_wrapper",
			in:   `<p>看看代码：&lt;div class="box"&gt;&lt;p&gt;hi&lt;/p&gt;&lt;/div&gt;</p>`,
			want: `看看代码：<div class="box"><p>hi</p></div>`,
		},
		{
			name: "uppercase_tags_with_dir_attr",
			in:   `<P dir="auto">大写标签<BR/>第二行</P>`,
			want: "大写标签\n第二行",
		},
		{
			name: "empty_p_only_nbsp",
			in:   "<p>&nbsp;  </p>",
			want: "",
		},
		{
			name: "preserve_plain_text",
			in:   "普通消息没有任何 HTML",
			want: "普通消息没有任何 HTML",
		},
		{
			name: "preserve_backtick_code_with_p",
			in:   "`<p>看看这个</p>`",
			want: "`<p>看看这个</p>`",
		},
		{
			name: "preserve_inline_mention_of_p_tag",
			in:   "把 <p> 标签去掉",
			want: "把 <p> 标签去掉",
		},
		{
			name: "preserve_mixed_text_outside_p",
			in:   "<p>a</p> 和 <p>b</p>",
			want: "<p>a</p> 和 <p>b</p>",
		},
		{
			name: "preserve_outer_div_html_snippet",
			in:   "<div><p>hello</p></div>",
			want: "<div><p>hello</p></div>",
		},
		{
			name: "preserve_p_with_class_attribute",
			in:   `<p class="card">hello</p>`,
			want: `<p class="card">hello</p>`,
		},
		{
			name: "preserve_raw_nested_html_tags",
			in:   "<p><div>raw html</div></p>",
			want: "<p><div>raw html</div></p>",
		},
		{
			name: "preserve_plain_entities_without_p_wrapper",
			in:   "foo &lt; bar &amp; baz",
			want: "foo &lt; bar &amp; baz",
		},
		{
			name: "preserve_unclosed_p",
			in:   "<p>unclosed paragraph",
			want: "<p>unclosed paragraph",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cleanFeishuInboundHTML(tc.in); got != tc.want {
				t.Fatalf("cleanFeishuInboundHTML(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestFeishuInboundHTMLSanitizationInMessages(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	ff.mu.Lock()
	ff.messages["om_html_parent"] = fakeFeishuMessage{
		MessageID: "om_html_parent",
		MsgType:   "text",
		Content:   `{"text":"<p>父消息第一行<br/>父消息 &lt;ok&gt;</p>"}`,
	}
	ff.mu.Unlock()

	sendMsg := func(evID, msgID, chatType, parentID, content string, mentions []*larkim.MentionEvent) string {
		ev := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: evID}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr(msgID),
					ParentId:    strPtr(parentID),
					ChatId:      strPtr("oc_html_chat"),
					ChatType:    strPtr(chatType),
					MessageType: strPtr("text"),
					Content:     strPtr(content),
					Mentions:    mentions,
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
			t.Fatalf("handleMessageReceive(%s): %v", evID, err)
		}
		return sp.st.Entries[len(sp.st.Entries)-1].Text
	}

	gotDirect := sendMsg("evt_html_1", "om_html_1", "p2p", "", `{"text":"<p>看看这个 case</p>"}`, nil)
	if gotDirect != "看看这个 case" {
		t.Fatalf("direct <p> text = %q, want %q", gotDirect, "看看这个 case")
	}

	botMention := []*larkim.MentionEvent{{
		Key:           strPtr("@_user_1"),
		Name:          strPtr("Calico"),
		MentionedType: strPtr("bot"),
		Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
	}}
	gotMentionInside := sendMsg("evt_html_2", "om_html_2", "group", "", `{"text":"<p>@_user_1 看看这个 case</p>"}`, botMention)
	if gotMentionInside != "看看这个 case" {
		t.Fatalf("group mention inside <p> = %q, want %q", gotMentionInside, "看看这个 case")
	}

	gotMentionOutside := sendMsg("evt_html_3", "om_html_3", "group", "", `{"text":"@_user_1 <p>再看一眼</p>"}`, botMention)
	if gotMentionOutside != "再看一眼" {
		t.Fatalf("group mention outside <p> = %q, want %q", gotMentionOutside, "再看一眼")
	}

	gotQuoted := sendMsg("evt_html_4", "om_html_4", "p2p", "om_html_parent", `{"text":"<p>回复它</p>"}`, nil)
	for _, want := range []string{"[引用消息]", "> 父消息第一行", "> 父消息 <ok>", "回复它"} {
		if !strings.Contains(gotQuoted, want) {
			t.Fatalf("quoted HTML text missing %q:\n%s", want, gotQuoted)
		}
	}
	if strings.Contains(gotQuoted, "<p>") || strings.Contains(gotQuoted, "</p>") {
		t.Fatalf("quoted HTML text leaked raw <p> tags:\n%s", gotQuoted)
	}
}

func TestFeishuMergeForwardInboundAndQuoted(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	pngSubImg := []byte("\x89PNG\r\n\x1a\nsub-image-bytes")
	pngPostImg := []byte("\x89PNG\r\n\x1a\npost-image-bytes")

	ff.mu.Lock()
	// Direct merge_forward with out-of-order create_time, mixed sub-message types,
	// multiple sender formats, HTML-wrapped text, downloadable + failing images.
	ff.messages["om_mf_direct"] = fakeFeishuMessage{
		Items: []map[string]any{
			{
				"message_id":  "om_mf_direct",
				"msg_type":    "merge_forward",
				"create_time": "1732620009000",
				"body":        map[string]any{"content": "Merged and Forwarded Message"},
			},
			// Intentionally placed out of chronological order (t=3000 before t=1000).
			{
				"message_id":       "om_sub_post",
				"upper_message_id": "om_mf_direct",
				"msg_type":         "post",
				"create_time":      "1732620003000",
				"sender":           map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
				"body": map[string]any{
					"content": `{"zh_cn":{"title":"排查日志","content":[[{"tag":"text","text":"附图如下"},{"tag":"img","image_key":"img_post_ok"},{"tag":"img","image_key":"img_post_fail"}]]}}`,
				},
			},
			{
				"message_id":       "om_sub_text",
				"upper_message_id": "om_mf_direct",
				"msg_type":         "text",
				"create_time":      "1732620001000",
				"sender":           map[string]any{"id": "ou_alice_123456", "id_type": "open_id", "sender_type": "user", "sender_name": "Alice"},
				"body":             map[string]any{"content": `{"text":"<p>先看这个报错 &lt;500&gt;</p>"}`},
			},
			{
				"message_id":       "om_sub_img",
				"upper_message_id": "om_mf_direct",
				"msg_type":         "image",
				"create_time":      "1732620002000",
				"sender":           map[string]any{"id": "ou_bob_123456", "id_type": "open_id", "sender_type": "user", "sender_i18n_names": map[string]any{"zh_cn": "鲍勃"}},
				"body":             map[string]any{"content": `{"image_key":"img_sub_direct"}`},
			},
			{
				"message_id":       "om_sub_file",
				"upper_message_id": "om_mf_direct",
				"msg_type":         "file",
				"create_time":      "1732620004000",
				"sender":           map[string]any{"id": "ou_colleague_noperm", "id_type": "open_id", "sender_type": "user"},
				"body":             map[string]any{"content": `{"file_name":"trace.log"}`},
			},
			{
				"message_id":       "om_sub_deleted",
				"upper_message_id": "om_mf_direct",
				"msg_type":         "text",
				"deleted":          true,
				"create_time":      "1732620005000",
				"sender":           map[string]any{"sender_name": "Charlie", "sender_type": "user"},
				"body":             map[string]any{"content": `{"text":"should not appear"}`},
			},
		},
	}
	// Bind resources strictly to their sub-message message_ids (NOT om_mf_direct).
	ff.resources["om_sub_img/img_sub_direct"] = fakeFeishuResource{Data: pngSubImg, FileName: "sub-err.png"}
	ff.resources["om_sub_post/img_post_ok"] = fakeFeishuResource{Data: pngPostImg, FileName: "post-log.png"}
	ff.resources["om_sub_post/img_post_fail"] = fakeFeishuResource{Code: 234001, Msg: "download failed"}
	// Ensure using the outer merge_forward ID would fail hard.
	ff.resources["om_mf_direct/img_sub_direct"] = fakeFeishuResource{Code: 234001, Msg: "wrong message_id"}
	ff.resources["om_mf_direct/img_post_ok"] = fakeFeishuResource{Code: 234001, Msg: "wrong message_id"}

	// Quoted merge_forward reproducing the exact screenshot case (quote merge_forward + <p>看看这个 case</p>).
	ff.messages["om_mf_quoted"] = fakeFeishuMessage{
		Items: []map[string]any{
			{
				"message_id":  "om_mf_quoted",
				"msg_type":    "merge_forward",
				"create_time": "1732620010000",
				"body":        map[string]any{"content": "Merged and Forwarded Message"},
			},
			{
				"message_id":       "om_qsub_1",
				"upper_message_id": "om_mf_quoted",
				"msg_type":         "text",
				"create_time":      "1732620011000",
				"sender":           map[string]any{"sender_name": "张三", "sender_type": "user"},
				"body":             map[string]any{"content": `{"text":"线上出现偶发超时"}`},
			},
			{
				"message_id":       "om_qsub_2",
				"upper_message_id": "om_mf_quoted",
				"msg_type":         "image",
				"create_time":      "1732620012000",
				"sender":           map[string]any{"sender_name": "李四", "sender_type": "user"},
				"body":             map[string]any{"content": `{"image_key":"img_qsub_2"}`},
			},
		},
	}
	ff.resources["om_qsub_2/img_qsub_2"] = fakeFeishuResource{Data: pngSubImg, FileName: "quoted-sub.png"}

	// Nested merge_forward with inline depth-1, lazy depth-2, depth-3 limit, and cycle protection.
	ff.messages["om_mf_nested_root"] = fakeFeishuMessage{
		Items: []map[string]any{
			{
				"message_id":  "om_mf_nested_root",
				"msg_type":    "merge_forward",
				"create_time": "1732620020000",
				"body":        map[string]any{"content": "Merged and Forwarded Message"},
			},
			{
				"message_id":       "om_mf_lvl1",
				"upper_message_id": "om_mf_nested_root",
				"msg_type":         "merge_forward",
				"create_time":      "1732620021000",
				"sender":           map[string]any{"sender_name": "L1", "sender_type": "user"},
				"body":             map[string]any{"content": "Merged and Forwarded Message"},
			},
			{
				"message_id":       "om_mf_lvl1_txt",
				"upper_message_id": "om_mf_lvl1",
				"msg_type":         "text",
				"create_time":      "1732620022000",
				"sender":           map[string]any{"sender_name": "内层用户", "sender_type": "user"},
				"body":             map[string]any{"content": `{"text":"来自一层嵌套"}`},
			},
			{
				"message_id":       "om_mf_lvl2_lazy",
				"upper_message_id": "om_mf_lvl1",
				"msg_type":         "merge_forward",
				"create_time":      "1732620023000",
				"sender":           map[string]any{"sender_name": "L2", "sender_type": "user"},
				"body":             map[string]any{"content": "Merged and Forwarded Message"},
			},
			// Direct cycle back to root!
			{
				"message_id":       "om_mf_nested_root",
				"upper_message_id": "om_mf_lvl1",
				"msg_type":         "merge_forward",
				"create_time":      "1732620024000",
				"sender":           map[string]any{"sender_name": "Cycle", "sender_type": "user"},
				"body":             map[string]any{"content": "Merged and Forwarded Message"},
			},
		},
	}
	ff.messages["om_mf_lvl2_lazy"] = fakeFeishuMessage{
		Items: []map[string]any{
			{
				"message_id":  "om_mf_lvl2_lazy",
				"msg_type":    "merge_forward",
				"create_time": "1732620023000",
				"body":        map[string]any{"content": "Merged and Forwarded Message"},
			},
			{
				"message_id":       "om_mf_lvl2_txt",
				"upper_message_id": "om_mf_lvl2_lazy",
				"msg_type":         "text",
				"create_time":      "1732620023100",
				"sender":           map[string]any{"sender_name": "二层用户", "sender_type": "user"},
				"body":             map[string]any{"content": `{"text":"来自二层懒加载"}`},
			},
			{
				"message_id":       "om_mf_lvl3_cap",
				"upper_message_id": "om_mf_lvl2_lazy",
				"msg_type":         "merge_forward",
				"create_time":      "1732620023200",
				"sender":           map[string]any{"sender_name": "L3", "sender_type": "user"},
				"body":             map[string]any{"content": "Merged and Forwarded Message"},
			},
		},
	}
	ff.messages["om_mf_api_err"] = fakeFeishuMessage{
		Code: 230011,
		Msg:  "no permission",
	}
	ff.mu.Unlock()

	sendEvent := func(evID, msgID, parentID, msgType, content string) string {
		ev := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: evID}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr(msgID),
					ParentId:    strPtr(parentID),
					ChatId:      strPtr("oc_mf_chat"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr(msgType),
					Content:     strPtr(content),
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
			t.Fatalf("handleMessageReceive(%s): %v", evID, err)
		}
		return sp.st.Entries[len(sp.st.Entries)-1].Text
	}

	// 1) Direct merge_forward expansion.
	gotDirect := sendEvent("evt_mf_1", "om_mf_direct", "", "merge_forward", "Merged and Forwarded Message")
	wantParts := []string{
		"[合并转发]",
		"Alice：先看这个报错 <500>",
		"鲍勃：[图片]",
		"林同学：排查日志",
		"附图如下（含 1 张图片，1 张图片下载失败）",
		"[飞书文件：trace.log]",
		"Charlie：[原消息已撤回]",
		"\n\n附件：\n",
	}
	for _, want := range wantParts {
		if !strings.Contains(gotDirect, want) {
			t.Fatalf("direct merge_forward missing %q:\n%s", want, gotDirect)
		}
	}
	// Verify chronological ordering: Alice (1000) < 鲍勃 (2000) < 林同学 (3000) < trace.log (4000) < Charlie (5000).
	posAlice := strings.Index(gotDirect, "Alice：")
	posBob := strings.Index(gotDirect, "鲍勃：")
	posLin := strings.Index(gotDirect, "林同学：")
	posFile := strings.Index(gotDirect, "[飞书文件：trace.log]")
	posCharlie := strings.Index(gotDirect, "Charlie：")
	if !(posAlice < posBob && posBob < posLin && posLin < posFile && posFile < posCharlie) {
		t.Fatalf("direct merge_forward not sorted chronologically (alice=%d bob=%d lin=%d file=%d charlie=%d):\n%s",
			posAlice, posBob, posLin, posFile, posCharlie, gotDirect)
	}
	// Verify attachments saved to disk with expected bytes.
	attachIdx := strings.Index(gotDirect, "\n\n附件：\n")
	attachPaths := strings.Split(strings.TrimSpace(gotDirect[attachIdx+len("\n\n附件：\n"):]), "\n")
	if len(attachPaths) != 2 {
		t.Fatalf("expected 2 downloaded attachments, got %d (%v)\n%s", len(attachPaths), attachPaths, gotDirect)
	}
	b0, err := os.ReadFile(attachPaths[0])
	if err != nil || !bytes.Equal(b0, pngSubImg) {
		t.Fatalf("first attachment mismatch: err=%v bytes=%q", err, b0)
	}
	b1, err := os.ReadFile(attachPaths[1])
	if err != nil || !bytes.Equal(b1, pngPostImg) {
		t.Fatalf("second attachment mismatch: err=%v bytes=%q", err, b1)
	}
	// Verify sub-message resource URLs used sub-message IDs, never outer om_mf_direct.
	ff.mu.Lock()
	var sawSubImgCall, sawPostImgCall bool
	for _, c := range ff.calls {
		if c.Path == "/open-apis/im/v1/messages/om_sub_img/resources/img_sub_direct" {
			sawSubImgCall = true
		}
		if c.Path == "/open-apis/im/v1/messages/om_sub_post/resources/img_post_ok" {
			sawPostImgCall = true
		}
		if strings.HasPrefix(c.Path, "/open-apis/im/v1/messages/om_mf_direct/resources/") {
			ff.mu.Unlock()
			t.Fatalf("unexpected image download using outer merge_forward message_id: %s", c.Path)
		}
	}
	ff.mu.Unlock()
	if !sawSubImgCall || !sawPostImgCall {
		t.Fatalf("expected sub-message image resource downloads (sub=%v post=%v)", sawSubImgCall, sawPostImgCall)
	}

	// 2) Quoted merge_forward + HTML-wrapped text reply ("<p>看看这个 case</p>").
	callsBeforeQuote := 0
	ff.mu.Lock()
	callsBeforeQuote = len(ff.calls)
	ff.mu.Unlock()

	gotQuoted := sendEvent("evt_mf_2", "om_reply_mf", "om_mf_quoted", "text", `{"text":"<p>看看这个 case</p>"}`)
	for _, want := range []string{
		"[引用消息（含 1 张图片）]",
		"> [合并转发]",
		"> 张三：线上出现偶发超时",
		"> 李四：[图片]",
		"\n\n看看这个 case\n\n附件：\n",
	} {
		if !strings.Contains(gotQuoted, want) {
			t.Fatalf("quoted merge_forward missing %q:\n%s", want, gotQuoted)
		}
	}
	if strings.Contains(gotQuoted, "<p>") || strings.Contains(gotQuoted, "</p>") || strings.Contains(gotQuoted, "[飞书 merge_forward 消息]") {
		t.Fatalf("quoted merge_forward leaked raw placeholder or HTML:\n%s", gotQuoted)
	}
	// Verify GET /messages/om_mf_quoted was called only once (no duplicate fetch).
	getCount := 0
	ff.mu.Lock()
	for _, c := range ff.calls[callsBeforeQuote:] {
		if c.Method == http.MethodGet && c.Path == "/open-apis/im/v1/messages/om_mf_quoted" {
			getCount++
		}
	}
	ff.mu.Unlock()
	if getCount != 1 {
		t.Fatalf("expected exactly 1 GET for quoted merge_forward, got %d", getCount)
	}

	// 3) Nested merge_forward with depth cap (depth 0 -> 1 -> 2 -> cap at 3).
	gotNested := sendEvent("evt_mf_3", "om_mf_nested_root", "", "merge_forward", "Merged and Forwarded Message")
	for _, want := range []string{
		"[合并转发]",
		"L1：[合并转发]",
		"  内层用户：来自一层嵌套",
		"  L2：[合并转发]",
		"    二层用户：来自二层懒加载",
		"    L3：[嵌套合并转发已达展开深度上限]",
	} {
		if !strings.Contains(gotNested, want) {
			t.Fatalf("nested merge_forward missing %q:\n%s", want, gotNested)
		}
	}

	// 4) Graceful fallback when API fails.
	gotErr := sendEvent("evt_mf_4", "om_mf_api_err", "", "merge_forward", "Merged and Forwarded Message")
	if gotErr != "[飞书 merge_forward 消息]" {
		t.Fatalf("api error merge_forward = %q, want %q", gotErr, "[飞书 merge_forward 消息]")
	}
}

func TestFeishuMergeForwardResourceFallbackFilesAndSenderMapping(t *testing.T) {
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	origMaxFiles := feishuMergeForwardMaxFiles
	origMaxFileBytes := feishuMaxFileBytes
	feishuMergeForwardMaxFiles = 2
	feishuMaxFileBytes = 64
	t.Cleanup(func() {
		feishuMergeForwardMaxFiles = origMaxFiles
		feishuMaxFileBytes = origMaxFileBytes
	})

	imgFromOuter := []byte("\x89PNG\r\n\x1a\nfrom-outer-merge-forward")
	imgFromDirectAPI := []byte("\x89PNG\r\n\x1a\nfrom-images-endpoint")
	csvBytes := []byte("id,title\n1,hello\n2,world\n")
	safeTraversalBytes := []byte("safe,csv\n")
	tooBigBytes := bytes.Repeat([]byte("A"), 80)

	ff.mu.Lock()
	ff.messages["om_mf_fb"] = fakeFeishuMessage{
		Items: []map[string]any{
			{
				"message_id":  "om_mf_fb",
				"msg_type":    "merge_forward",
				"create_time": "1732621000000",
				"body":        map[string]any{"content": "Merged and Forwarded Message"},
			},
			// Owner sub-message (in AllowOpenIDs, no contact name) -> "你"
			{
				"message_id":       "om_fb_1",
				"upper_message_id": "om_mf_fb",
				"msg_type":         "text",
				"create_time":      "1732621001000",
				"sender":           map[string]any{"id": "ou_allowed_owner", "id_type": "open_id", "sender_type": "user"},
				"body":             map[string]any{"content": `{"text":"我把表发一下"}`},
			},
			// Unknown member 1 -> "成员 A", image hits 234003 on childID -> falls back to om_mf_fb
			{
				"message_id":       "om_fb_img",
				"upper_message_id": "om_mf_fb",
				"msg_type":         "image",
				"create_time":      "1732621002000",
				"sender":           map[string]any{"id": "ou_unknown_alpha_115", "id_type": "open_id", "sender_type": "user"},
				"body":             map[string]any{"content": `{"image_key":"img_cross_chat"}`},
			},
			// Unknown member 2 -> "成员 B", post image fails 234003 on both childID & om_mf_fb -> falls back to /im/v1/images/:key
			{
				"message_id":       "om_fb_post",
				"upper_message_id": "om_mf_fb",
				"msg_type":         "post",
				"create_time":      "1732621003000",
				"sender":           map[string]any{"id": "ou_unknown_beta_491", "id_type": "open_id", "sender_type": "user"},
				"body": map[string]any{
					"content": `{"zh_cn":{"title":"","content":[[{"tag":"text","text":"再看这张截图"},{"tag":"img","image_key":"img_app_owned"}]]}}`,
				},
			},
			// Same unknown member 1 again -> must stably stay "成员 A"; CSV file hits 234003 on childID -> falls back to om_mf_fb
			{
				"message_id":       "om_fb_csv",
				"upper_message_id": "om_mf_fb",
				"msg_type":         "file",
				"create_time":      "1732621004000",
				"sender":           map[string]any{"id": "ou_unknown_alpha_115", "id_type": "open_id", "sender_type": "user"},
				"body":             map[string]any{"content": `{"file_key":"file_csv_200","file_name":"sample_200.csv"}`},
			},
			// Second file (path traversal filename + oversized) -> counts toward maxFiles=2 and fails cleanly on size limit
			{
				"message_id":       "om_fb_big",
				"upper_message_id": "om_mf_fb",
				"msg_type":         "file",
				"create_time":      "1732621005000",
				"sender":           map[string]any{"id": "ou_unknown_beta_491", "id_type": "open_id", "sender_type": "user"},
				"body":             map[string]any{"content": `{"file_key":"file_too_big","file_name":"../../huge.bin"}`},
			},
			// Third file -> exceeds feishuMergeForwardMaxFiles=2 -> omitted cleanly
			{
				"message_id":       "om_fb_omit",
				"upper_message_id": "om_mf_fb",
				"msg_type":         "file",
				"create_time":      "1732621006000",
				"sender":           map[string]any{"id": "ou_allowed_owner", "id_type": "open_id", "sender_type": "user"},
				"body":             map[string]any{"content": `{"file_key":"file_extra","file_name":"extra.csv"}`},
			},
		},
	}
	// Image 1: childID fails 234003, outer om_mf_fb succeeds
	ff.resources["om_fb_img/img_cross_chat"] = fakeFeishuResource{Code: 234003, Msg: "File not in msg"}
	ff.resources["om_mf_fb/img_cross_chat"] = fakeFeishuResource{Data: imgFromOuter, FileName: "cross-chat.png"}

	// Image 2: both childID and outer om_mf_fb fail 234003, /im/v1/images/img_app_owned succeeds
	ff.resources["om_fb_post/img_app_owned"] = fakeFeishuResource{Code: 234003, Msg: "File not in msg"}
	ff.resources["om_mf_fb/img_app_owned"] = fakeFeishuResource{Code: 234003, Msg: "File not in msg"}
	ff.images["img_app_owned"] = fakeFeishuResource{Data: imgFromDirectAPI, FileName: "app-owned.png"}

	// File 1: childID fails 234003, outer om_mf_fb succeeds
	ff.resources["om_fb_csv/file_csv_200"] = fakeFeishuResource{Code: 234003, Msg: "File not in msg"}
	ff.resources["om_mf_fb/file_csv_200"] = fakeFeishuResource{Data: csvBytes, FileName: "ignored-header.csv"}

	// File 2: exceeds size limit (80 > 64 bytes)
	ff.resources["om_fb_big/file_too_big"] = fakeFeishuResource{Data: tooBigBytes, FileName: "huge.bin"}

	// Standalone file with traversal filename
	ff.resources["om_standalone_file/file_trav"] = fakeFeishuResource{Data: safeTraversalBytes, FileName: "..\\..\\evil.csv"}
	ff.mu.Unlock()

	sendEv := func(evID, msgID, msgType, content string) string {
		ev := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: evID}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr(msgID),
					ChatId:      strPtr("oc_mf_fb_chat"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr(msgType),
					Content:     strPtr(content),
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
			t.Fatalf("handleMessageReceive(%s): %v", evID, err)
		}
		return sp.st.Entries[len(sp.st.Entries)-1].Text
	}

	got := sendEv("evt_mf_fb_1", "om_mf_fb", "merge_forward", "Merged and Forwarded Message")
	for _, want := range []string{
		"[合并转发]",
		"你：我把表发一下",
		"成员 A：[图片]",
		"成员 B：再看这张截图（含 1 张图片）",
		"成员 A：[飞书文件：sample_200.csv]",
		"成员 B：[飞书文件：../../huge.bin（下载失败）]",
		"你：[飞书文件：extra.csv（超出上限已略去）]",
		"\n\n附件：\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("merge_forward fallback output missing %q:\n%s", want, got)
		}
	}
	// The open_id leak guard covers the rendered transcript only. The
	// attachment footer lists absolute t.TempDir() paths, and MkdirTemp's
	// random numeric suffix can coincidentally contain fixture digits such as
	// "115" (e.g. ...Mapping2115876451/001/...), which must not trip the
	// sender-id guard.
	transcript := got
	if footer := "\n\n附件：\n"; strings.Contains(got, footer) {
		transcript = strings.SplitN(got, footer, 2)[0]
	}
	if strings.Contains(transcript, "ou_un") || strings.Contains(transcript, "115") || strings.Contains(transcript, "491") {
		t.Fatalf("merge_forward leaked raw/masked open_id instead of readable labels:\n%s", got)
	}

	attachPaths := extractAttachmentPaths(got)
	if len(attachPaths) != 3 {
		t.Fatalf("expected 3 downloaded attachments (2 images + 1 csv), got %d: %v\n%s", len(attachPaths), attachPaths, got)
	}
	b0, err0 := os.ReadFile(attachPaths[0])
	b1, err1 := os.ReadFile(attachPaths[1])
	b2, err2 := os.ReadFile(attachPaths[2])
	if err0 != nil || !bytes.Equal(b0, imgFromOuter) {
		t.Fatalf("outer-fallback image mismatch: err=%v bytes=%q", err0, b0)
	}
	if err1 != nil || !bytes.Equal(b1, imgFromDirectAPI) {
		t.Fatalf("direct-api-fallback image mismatch: err=%v bytes=%q", err1, b1)
	}
	if err2 != nil || !bytes.Equal(b2, csvBytes) || !strings.HasSuffix(attachPaths[2], "-sample_200.csv") {
		t.Fatalf("csv attachment mismatch: path=%s err=%v bytes=%q", attachPaths[2], err2, b2)
	}

	// Verify standalone inbound file download + path traversal protection.
	gotStandalone := sendEv("evt_file_standalone", "om_standalone_file", "file", `{"file_key":"file_trav","file_name":"../../etc/report.csv"}`)
	standalonePaths := extractAttachmentPaths(gotStandalone)
	if len(standalonePaths) != 1 {
		t.Fatalf("expected 1 standalone file attachment, got %v:\n%s", standalonePaths, gotStandalone)
	}
	wantUploadPrefix := filepath.Join(sp.dir, "uploads") + string(filepath.Separator)
	if !strings.HasPrefix(standalonePaths[0], wantUploadPrefix) || !strings.HasSuffix(standalonePaths[0], "-report.csv") {
		t.Fatalf("standalone file path escaped upload dir or bad name: %s", standalonePaths[0])
	}
	bs, err := os.ReadFile(standalonePaths[0])
	if err != nil || !bytes.Equal(bs, safeTraversalBytes) {
		t.Fatalf("standalone file bytes mismatch: err=%v bytes=%q", err, bs)
	}
}

func TestFeishuNonTextMediaPlaceholders(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 30
	ctx := context.Background()

	ff.mu.Lock()
	ff.messages["om_mf_media"] = fakeFeishuMessage{
		Items: []map[string]any{
			{
				"message_id":  "om_mf_media",
				"msg_type":    "merge_forward",
				"create_time": "1732622000000",
				"body":        map[string]any{"content": "Merged and Forwarded Message"},
			},
			{
				"message_id":       "om_mf_sticker",
				"upper_message_id": "om_mf_media",
				"msg_type":         "sticker",
				"create_time":      "1732622001000",
				"sender":           map[string]any{"sender_name": "Alice", "sender_type": "user"},
				"body":             map[string]any{"content": `{"file_key":"file_sticker_1"}`},
			},
			{
				"message_id":       "om_mf_audio",
				"upper_message_id": "om_mf_media",
				"msg_type":         "audio",
				"create_time":      "1732622002000",
				"sender":           map[string]any{"sender_name": "Bob", "sender_type": "user"},
				"body":             map[string]any{"content": `{"file_key":"file_audio_1","duration":3000}`},
			},
			{
				"message_id":       "om_mf_video",
				"upper_message_id": "om_mf_media",
				"msg_type":         "media",
				"create_time":      "1732622003000",
				"sender":           map[string]any{"sender_name": "Charlie", "sender_type": "user"},
				"body":             map[string]any{"content": `{"file_key":"file_media_1","image_key":"img_thumb_1"}`},
			},
			{
				"message_id":       "om_mf_unknown",
				"upper_message_id": "om_mf_media",
				"msg_type":         "location",
				"create_time":      "1732622004000",
				"sender":           map[string]any{"sender_name": "Dave", "sender_type": "user"},
				"body":             map[string]any{"content": `{}`},
			},
		},
	}
	ff.messages["om_parent_sticker"] = fakeFeishuMessage{
		Items: []map[string]any{{
			"message_id":  "om_parent_sticker",
			"msg_type":    "sticker",
			"create_time": "1732622010000",
			"body":        map[string]any{"content": `{"file_key":"file_sticker_parent"}`},
		}},
	}
	ff.messages["om_parent_audio"] = fakeFeishuMessage{
		Items: []map[string]any{{
			"message_id":  "om_parent_audio",
			"msg_type":    "audio",
			"create_time": "1732622011000",
			"body":        map[string]any{"content": `{"file_key":"file_audio_parent"}`},
		}},
	}
	ff.messages["om_parent_media"] = fakeFeishuMessage{
		Items: []map[string]any{{
			"message_id":  "om_parent_media",
			"msg_type":    "media",
			"create_time": "1732622012000",
			"body":        map[string]any{"content": `{"file_key":"file_media_parent"}`},
		}},
	}
	ff.mu.Unlock()

	sendEvent := func(evID, msgID, parentID, msgType, content string) string {
		t.Helper()
		ev := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: evID}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr(msgID),
					ParentId:    strPtr(parentID),
					ChatId:      strPtr("oc_media_placeholder_chat"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr(msgType),
					Content:     strPtr(content),
				},
			},
		}
		sp.mu.Lock()
		before := len(sp.st.Entries)
		sp.mu.Unlock()
		if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
			t.Fatalf("handleMessageReceive(%s): %v", evID, err)
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Entries) != before+1 {
			t.Fatalf("%s: expected 1 new entry (before=%d, after=%d)", evID, before, len(sp.st.Entries))
		}
		return sp.st.Entries[len(sp.st.Entries)-1].Text
	}

	// 1) merge_forward children: sticker/audio/media use unified Chinese placeholders; unknown keeps generic fallback.
	gotMF := sendEvent("evt_ph_mf", "om_mf_media", "", "merge_forward", "Merged and Forwarded Message")
	for _, want := range []string{
		"[合并转发]",
		"Alice：[表情]",
		"Bob：[语音]",
		"Charlie：[视频]",
		"Dave：[飞书 location 消息]",
	} {
		if !strings.Contains(gotMF, want) {
			t.Fatalf("merge_forward media placeholders missing %q:\n%s", want, gotMF)
		}
	}
	for _, bad := range []string{"[飞书 sticker 消息]", "[飞书 audio 消息]", "[飞书 media 消息]", "\n\n附件：\n"} {
		if strings.Contains(gotMF, bad) {
			t.Fatalf("merge_forward media placeholders must not contain %q:\n%s", bad, gotMF)
		}
	}

	// 2) Direct inbound messages.
	for _, tc := range []struct {
		evID    string
		msgID   string
		msgType string
		content string
		want    string
	}{
		{"evt_ph_sticker", "om_dir_sticker", "sticker", `{"file_key":"file_sticker_direct"}`, "[表情]"},
		{"evt_ph_audio", "om_dir_audio", "audio", `{"file_key":"file_audio_direct","duration":2000}`, "[语音]"},
		{"evt_ph_media", "om_dir_media", "media", `{"file_key":"file_media_direct","image_key":"img_thumb_direct"}`, "[视频]"},
		{"evt_ph_unknown", "om_dir_location", "location", `{}`, "[飞书 location 消息]"},
	} {
		if got := sendEvent(tc.evID, tc.msgID, "", tc.msgType, tc.content); got != tc.want {
			t.Fatalf("direct inbound %s = %q, want %q", tc.msgType, got, tc.want)
		}
	}

	// 3) Quoted parent messages.
	for _, tc := range []struct {
		evID     string
		msgID    string
		parentID string
		content  string
		want     string
	}{
		{"evt_ph_q_sticker", "om_q_sticker", "om_parent_sticker", `{"text":"笑死"}`, "[引用消息]\n> [表情]\n\n笑死"},
		{"evt_ph_q_audio", "om_q_audio", "om_parent_audio", `{"text":"帮听一下"}`, "[引用消息]\n> [语音]\n\n帮听一下"},
		{"evt_ph_q_media", "om_q_media", "om_parent_media", `{"text":"看看这段"}`, "[引用消息]\n> [视频]\n\n看看这段"},
	} {
		if got := sendEvent(tc.evID, tc.msgID, tc.parentID, "text", tc.content); got != tc.want {
			t.Fatalf("quoted parent %s = %q, want %q", tc.parentID, got, tc.want)
		}
	}

	// 4) Group context parity check.
	for _, tc := range []struct {
		msgType string
		want    string
	}{
		{"sticker", "[表情]"},
		{"audio", "[语音]"},
		{"media", "[视频]"},
	} {
		got := fa.extractGroupContextBody(&larkim.Message{MsgType: strPtr(tc.msgType)})
		if got != tc.want {
			t.Fatalf("extractGroupContextBody(%s) = %q, want %q", tc.msgType, got, tc.want)
		}
	}

	// 5) Strictly zero resource/image download calls for sticker/audio/media.
	ff.mu.Lock()
	defer ff.mu.Unlock()
	for _, c := range ff.calls {
		if strings.Contains(c.Path, "/resources/") || strings.Contains(c.Path, "/images/") {
			t.Fatalf("sticker/audio/media placeholders must never trigger media downloads, got %s %s", c.Method, c.Path)
		}
	}
}

func TestFeishuQuotedLocalImageUsesNativeReplyWithoutDuplication(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	pngBytes := []byte("\x89PNG\r\n\x1a\nlocal-quoted-screenshot")
	ff.mu.Lock()
	ff.resources["om_user_img_1/img_local_1"] = fakeFeishuResource{Data: pngBytes, FileName: "terminal.png"}
	ff.mu.Unlock()

	sendEv := func(evID, msgID, parentID, msgType, content string) {
		ev := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: evID}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr(msgID),
					ParentId:    strPtr(parentID),
					ChatId:      strPtr("oc_quote_img"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr(msgType),
					Content:     strPtr(content),
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
			t.Fatalf("handleMessageReceive(%s): %v", evID, err)
		}
	}

	// Step 1: User sends an image in Feishu.
	sendEv("evt_img_local_1", "om_user_img_1", "", "image", `{"image_key":"img_local_1"}`)
	imgEntry := sp.st.Entries[len(sp.st.Entries)-1]
	savedPaths := extractAttachmentPaths(imgEntry.Text)
	if len(savedPaths) != 1 {
		t.Fatalf("expected 1 saved image attachment, got %q", imgEntry.Text)
	}

	ff.mu.Lock()
	callsBefore := len(ff.calls)
	ff.mu.Unlock()

	// Step 2: User quotes that exact image and sends "<p>merlin 上运行</p>".
	sendEv("evt_img_local_2", "om_user_reply_1", "om_user_img_1", "text", `{"text":"<p>merlin 上运行</p>"}`)
	replyEntry := sp.st.Entries[len(sp.st.Entries)-1]
	if replyEntry.Text != "merlin 上运行" {
		t.Fatalf("reply bubble should contain clean text without duplicate image or [引用图片], got:\n%s", replyEntry.Text)
	}
	if replyEntry.Re == nil || replyEntry.Re.Entry != imgEntry.ID {
		t.Fatalf("reply bubble should link natively to image entry %s via Re, got %+v", imgEntry.ID, replyEntry.Re)
	}
	trig := sp.st.Triggers[len(sp.st.Triggers)-1]
	if !strings.Contains(trig.Text, savedPaths[0]) || !strings.Contains(trig.Text, "merlin 上运行") {
		t.Fatalf("router trigger must still receive image path %q and reply text:\n%s", savedPaths[0], trig.Text)
	}
	// Verify zero redundant GET calls to Feishu for the already-downloaded local image.
	ff.mu.Lock()
	for _, c := range ff.calls[callsBefore:] {
		if c.Method == http.MethodGet {
			ff.mu.Unlock()
			t.Fatalf("unexpected Feishu GET when quoting local image entry: %s %s", c.Method, c.Path)
		}
	}
	ff.mu.Unlock()

	// Step 3: Simulate hub restart (clear in-memory msgEntries); DB fallback still links natively.
	fa.mu.Lock()
	fa.msgEntries = map[string]feishuInboundEntry{}
	fa.msgEntryOrder = nil
	fa.mu.Unlock()

	sendEv("evt_img_local_3", "om_user_reply_2", "om_user_img_1", "text", `{"text":"<p>重启后再引用</p>"}`)
	replyAfterRestart := sp.st.Entries[len(sp.st.Entries)-1]
	if replyAfterRestart.Text != "重启后再引用" || replyAfterRestart.Re == nil || replyAfterRestart.Re.Entry != imgEntry.ID {
		t.Fatalf("after restart expected native Re=%s clean text, got text=%q re=%+v", imgEntry.ID, replyAfterRestart.Text, replyAfterRestart.Re)
	}
	trig2 := sp.st.Triggers[len(sp.st.Triggers)-1]
	if !strings.Contains(trig2.Text, savedPaths[0]) {
		t.Fatalf("router trigger after restart missing image path %q:\n%s", savedPaths[0], trig2.Text)
	}
}

func TestFeishuForwardImageAndCaptionDeduplication(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("concurrent_burst_waits_for_inflight_parent_image", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		sp.integrations.humanBurst = 20

		pngBytes := []byte("\x89PNG\r\n\x1a\nforwarded-screenshot-bytes")
		ff.mu.Lock()
		ff.messages["om_fwd_img"] = fakeFeishuMessage{
			MessageID: "om_fwd_img",
			MsgType:   "image",
			Content:   `{"image_key":"img_fwd_1"}`,
		}
		ff.resources["om_fwd_img/img_fwd_1"] = fakeFeishuResource{
			Data:     pngBytes,
			FileName: "forwarded.png",
			Delay:    120 * time.Millisecond,
		}
		ff.mu.Unlock()

		evImg := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_fwd_1"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_fwd_img"),
					ChatId:      strPtr("oc_fwd_p2p"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr("image"),
					Content:     strPtr(`{"image_key":"img_fwd_1"}`),
				},
			},
		}
		evCaption := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_fwd_2"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_fwd_caption"),
					ParentId:    strPtr("om_fwd_img"),
					ChatId:      strPtr("oc_fwd_p2p"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"和 Calico 的用法有关系不"}`),
				},
			},
		}

		var wg sync.WaitGroup
		errCh := make(chan error, 2)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fa.handleMessageReceive(ctx, evImg, sink); err != nil {
				errCh <- err
			}
		}()

		// Wait deterministically until parent image is actively in-flight (downloading).
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			fa.mu.RLock()
			_, busy := fa.inFlightMsgs["om_fwd_img"]
			fa.mu.RUnlock()
			if busy {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}

		// Deliver the quoted caption concurrently while the image download is still running.
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fa.handleMessageReceive(ctx, evCaption, sink); err != nil {
				errCh <- err
			}
		}()

		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("concurrent handleMessageReceive failed: %v", err)
		}

		// Verify image was downloaded exactly once and parent metadata was never re-fetched.
		ff.mu.Lock()
		resGets := 0
		parentMsgGets := 0
		for _, c := range ff.calls {
			if c.Method == http.MethodGet && c.Path == "/open-apis/im/v1/messages/om_fwd_img/resources/img_fwd_1" {
				resGets++
			}
			if c.Method == http.MethodGet && c.Path == "/open-apis/im/v1/messages/om_fwd_img" {
				parentMsgGets++
			}
		}
		ff.mu.Unlock()
		if resGets != 1 {
			t.Fatalf("expected exactly 1 image resource download, got %d", resGets)
		}
		if parentMsgGets != 0 {
			t.Fatalf("expected 0 redundant parent message GET calls, got %d", parentMsgGets)
		}

		sp.mu.Lock()
		entries := append([]*Entry(nil), sp.st.Entries...)
		triggers := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if len(entries) != 2 {
			t.Fatalf("expected 2 chat entries, got %d", len(entries))
		}
		imgEntry, captionEntry := entries[0], entries[1]
		savedPaths := extractAttachmentPaths(imgEntry.Text)
		if len(savedPaths) != 1 {
			t.Fatalf("first entry should hold the single image attachment, got %q", imgEntry.Text)
		}
		if captionEntry.Text != "和 Calico 的用法有关系不" {
			t.Fatalf("second entry must not duplicate image attachment, got %q", captionEntry.Text)
		}
		if captionEntry.Re == nil || captionEntry.Re.Entry != imgEntry.ID {
			t.Fatalf("second entry must link via Re to %s, got %+v", imgEntry.ID, captionEntry.Re)
		}
		if len(triggers) != 2 {
			t.Fatalf("expected 2 router triggers, got %d", len(triggers))
		}
		if !strings.Contains(triggers[1].Text, savedPaths[0]) || !strings.Contains(triggers[1].Text, "和 Calico 的用法有关系不") {
			t.Fatalf("router trigger must reference existing image path %q and caption:\n%s", savedPaths[0], triggers[1].Text)
		}
		if strings.Contains(triggers[1].Text, "附件：\n") {
			t.Fatalf("router trigger should reference parent attachment pointer instead of duplicating 附件： block:\n%s", triggers[1].Text)
		}

		// Verify exact OnEntry binding even under concurrent delivery.
		fa.mu.RLock()
		gotImgRec := fa.msgEntries["om_fwd_img"]
		gotCapRec := fa.msgEntries["om_fwd_caption"]
		fa.mu.RUnlock()
		if gotImgRec.entryID != imgEntry.ID || len(gotImgRec.attachments) != 1 || gotImgRec.attachments[0] != savedPaths[0] {
			t.Fatalf("msgEntries[om_fwd_img] mismatch: %+v", gotImgRec)
		}
		if gotCapRec.entryID != captionEntry.ID || len(gotCapRec.attachments) != 0 {
			t.Fatalf("msgEntries[om_fwd_caption] mismatch: %+v", gotCapRec)
		}
	})

	t.Run("out_of_order_caption_before_parent_still_deduplicates", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		sp.integrations.humanBurst = 20

		nowMs := time.Now().UnixMilli()
		parentTS := strconv.FormatInt(nowMs-25, 10)
		childTS := strconv.FormatInt(nowMs, 10)
		pngBytes := []byte("\x89PNG\r\n\x1a\nreordered-screenshot-bytes")

		ff.mu.Lock()
		ff.messages["om_ooo_img"] = fakeFeishuMessage{
			Items: []map[string]any{{
				"message_id":  "om_ooo_img",
				"chat_id":     "oc_ooo_p2p",
				"msg_type":    "image",
				"create_time": parentTS,
				"sender": map[string]any{
					"id":          "ou_allowed_owner",
					"id_type":     "open_id",
					"sender_type": "user",
				},
				"body": map[string]any{"content": `{"image_key":"img_ooo_1"}`},
			}},
		}
		ff.resources["om_ooo_img/img_ooo_1"] = fakeFeishuResource{
			Data:     pngBytes,
			FileName: "reordered.png",
			Delay:    50 * time.Millisecond,
		}
		ff.mu.Unlock()

		evCaption := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_ooo_2"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_ooo_caption"),
					ParentId:    strPtr("om_ooo_img"),
					CreateTime:  strPtr(childTS),
					ChatId:      strPtr("oc_ooo_p2p"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"和 Calico 的用法有关系不"}`),
				},
			},
		}
		evImg := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_ooo_1"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_ooo_img"),
					CreateTime:  strPtr(parentTS),
					ChatId:      strPtr("oc_ooo_p2p"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr("image"),
					Content:     strPtr(`{"image_key":"img_ooo_1"}`),
				},
			},
		}

		var wg sync.WaitGroup
		errCh := make(chan error, 2)
		// Deliberately start child BEFORE parent enters handleMessageReceive.
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fa.handleMessageReceive(ctx, evCaption, sink); err != nil {
				errCh <- err
			}
		}()

		// Wait until child registers its parent waiter (proving true out-of-order execution).
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			fa.mu.RLock()
			waiting := len(fa.parentWaiters["om_ooo_img"]) > 0
			fa.mu.RUnlock()
			if waiting {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fa.handleMessageReceive(ctx, evImg, sink); err != nil {
				errCh <- err
			}
		}()

		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("out-of-order handleMessageReceive failed: %v", err)
		}

		ff.mu.Lock()
		resGets := 0
		for _, c := range ff.calls {
			if c.Method == http.MethodGet && c.Path == "/open-apis/im/v1/messages/om_ooo_img/resources/img_ooo_1" {
				resGets++
			}
		}
		ff.mu.Unlock()
		if resGets != 1 {
			t.Fatalf("expected exactly 1 image resource download under out-of-order arrival, got %d", resGets)
		}

		sp.mu.Lock()
		entries := append([]*Entry(nil), sp.st.Entries...)
		triggers := append([]*Trigger(nil), sp.st.Triggers...)
		sp.mu.Unlock()
		if len(entries) != 2 {
			t.Fatalf("expected 2 entries, got %d", len(entries))
		}
		if len(extractAttachmentPaths(entries[0].Text)) != 1 {
			t.Fatalf("expected image entry first, got %q", entries[0].Text)
		}
		if entries[1].Text != "和 Calico 的用法有关系不" || entries[1].Re == nil || entries[1].Re.Entry != entries[0].ID {
			t.Fatalf("expected clean caption entry second linked to %s, got text=%q re=%+v", entries[0].ID, entries[1].Text, entries[1].Re)
		}
		savedPath := extractAttachmentPaths(entries[0].Text)[0]
		if !strings.Contains(triggers[1].Text, savedPath) {
			t.Fatalf("router trigger missing reused parent image path %q:\n%s", savedPath, triggers[1].Text)
		}
	})

	t.Run("local_text_and_file_quotes_use_native_re_and_respect_cache_cap", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		sp.integrations.humanBurst = 20

		pdfBytes := []byte("%PDF-1.4 sample-spec")
		ff.mu.Lock()
		ff.resources["om_local_file/file_spec_1"] = fakeFeishuResource{Data: pdfBytes, FileName: "spec.pdf"}
		ff.mu.Unlock()

		send := func(evID, msgID, parentID, msgType, content string) {
			t.Helper()
			ev := &larkim.P2MessageReceiveV1{
				EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: evID}},
				Event: &larkim.P2MessageReceiveV1Data{
					Sender: &larkim.EventSender{
						SenderType: strPtr("user"),
						SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
					},
					Message: &larkim.EventMessage{
						MessageId:   strPtr(msgID),
						ParentId:    strPtr(parentID),
						ChatId:      strPtr("oc_local_misc"),
						ChatType:    strPtr("p2p"),
						MessageType: strPtr(msgType),
						Content:     strPtr(content),
					},
				},
			}
			if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
				t.Fatalf("handleMessageReceive(%s): %v", evID, err)
			}
		}

		// 1) Local text-only parent quoted -> native Re, zero Feishu GET.
		send("evt_lt_1", "om_local_txt", "", "text", `{"text":"昨晚发布后 QPS 掉了一半"}`)
		txtEntry := sp.st.Entries[len(sp.st.Entries)-1]

		ff.mu.Lock()
		callsBeforeTxtQuote := len(ff.calls)
		ff.mu.Unlock()

		send("evt_lt_2", "om_local_txt_reply", "om_local_txt", "text", `{"text":"顺便查下日志"}`)
		txtReply := sp.st.Entries[len(sp.st.Entries)-1]
		if txtReply.Text != "顺便查下日志" {
			t.Fatalf("quoted local text bubble should be clean, got %q", txtReply.Text)
		}
		if txtReply.Re == nil || txtReply.Re.Entry != txtEntry.ID || !strings.Contains(txtReply.Re.Text, "QPS 掉了一半") {
			t.Fatalf("quoted local text expected native Re -> %s, got %+v", txtEntry.ID, txtReply.Re)
		}
		ff.mu.Lock()
		for _, c := range ff.calls[callsBeforeTxtQuote:] {
			if c.Method == http.MethodGet {
				ff.mu.Unlock()
				t.Fatalf("unexpected Feishu GET when quoting local text entry: %s %s", c.Method, c.Path)
			}
		}
		ff.mu.Unlock()

		// 2) Local file parent quoted -> native Re, zero re-download, router gets reused file path.
		send("evt_lf_1", "om_local_file", "", "file", `{"file_key":"file_spec_1","file_name":"spec.pdf"}`)
		fileEntry := sp.st.Entries[len(sp.st.Entries)-1]
		filePaths := extractAttachmentPaths(fileEntry.Text)
		if len(filePaths) != 1 {
			t.Fatalf("expected 1 saved file path, got %q", fileEntry.Text)
		}

		ff.mu.Lock()
		callsBeforeFileQuote := len(ff.calls)
		ff.mu.Unlock()

		send("evt_lf_2", "om_local_file_reply", "om_local_file", "text", `{"text":"总结第 3 节"}`)
		fileReply := sp.st.Entries[len(sp.st.Entries)-1]
		if fileReply.Text != "总结第 3 节" || fileReply.Re == nil || fileReply.Re.Entry != fileEntry.ID {
			t.Fatalf("quoted local file expected clean native Re -> %s, got text=%q re=%+v", fileEntry.ID, fileReply.Text, fileReply.Re)
		}
		fileTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
		if !strings.Contains(fileTrig.Text, filePaths[0]) || !strings.Contains(fileTrig.Text, "总结第 3 节") {
			t.Fatalf("router trigger missing reused file path %q:\n%s", filePaths[0], fileTrig.Text)
		}
		ff.mu.Lock()
		for _, c := range ff.calls[callsBeforeFileQuote:] {
			if c.Method == http.MethodGet {
				ff.mu.Unlock()
				t.Fatalf("unexpected Feishu GET when quoting local file entry: %s %s", c.Method, c.Path)
			}
		}
		ff.mu.Unlock()

		// 3) Bounded in-memory cache stays capped at feishuMaxTrackedOrigins (200).
		for i := 0; i < feishuMaxTrackedOrigins+10; i++ {
			fa.recordInboundEntry("om_cap_"+strconv.Itoa(i), "oc_cap", "e_cap_"+strconv.Itoa(i), nil, "msg")
		}
		fa.mu.RLock()
		nMap := len(fa.msgEntries)
		nOrd := len(fa.msgEntryOrder)
		_, stillHasOldest := fa.msgEntries["om_local_txt"]
		fa.mu.RUnlock()
		if nMap != feishuMaxTrackedOrigins || nOrd != feishuMaxTrackedOrigins {
			t.Fatalf("msgEntries cap violated: map=%d order=%d want=%d", nMap, nOrd, feishuMaxTrackedOrigins)
		}
		if stillHasOldest {
			t.Fatal("expected oldest entry om_local_txt to be evicted from in-memory map")
		}
	})

	t.Run("historical_unrecorded_image_and_feedback_group_quote_preserved", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		sp.integrations.humanBurst = 20

		cfgJSON, _ := json.Marshal(FeishuConfig{
			Region:           "cn",
			AppID:            "cli_test_app",
			AllowOpenIDs:     []string{"ou_allowed_owner"},
			FeedbackChatIDs:  []string{"oc_fb_keep"},
			GroupMentionOnly: true,
			InstantChatSync:  true,
		})
		fa.mu.Lock()
		fa.activeCfg = parseFeishuConfig(cfgJSON)
		fa.mu.Unlock()

		oldTS := strconv.FormatInt(time.Now().Add(-2*time.Hour).UnixMilli(), 10)
		histPNG := []byte("\x89PNG\r\n\x1a\nhistorical-unrecorded-image")
		extPNG := []byte("\x89PNG\r\n\x1a\nfeedback-colleague-image")
		ff.mu.Lock()
		ff.messages["om_hist_img"] = fakeFeishuMessage{
			Items: []map[string]any{{
				"message_id":  "om_hist_img",
				"chat_id":     "oc_hist_p2p",
				"msg_type":    "image",
				"create_time": oldTS,
				"sender":      map[string]any{"id": "ou_allowed_owner", "id_type": "open_id", "sender_type": "user"},
				"body":        map[string]any{"content": `{"image_key":"img_hist_1"}`},
			}},
		}
		ff.messages["om_fb_ext_img"] = fakeFeishuMessage{
			MessageID: "om_fb_ext_img",
			MsgType:   "image",
			Content:   `{"image_key":"img_fb_ext_1"}`,
		}
		ff.resources["om_hist_img/img_hist_1"] = fakeFeishuResource{Data: histPNG, FileName: "old.png"}
		ff.resources["om_fb_ext_img/img_fb_ext_1"] = fakeFeishuResource{Data: extPNG, FileName: "bug.png"}
		ff.mu.Unlock()

		// 1) Owner quotes an unrecorded historical image -> downloads & attaches immediately (no reorder wait).
		start := time.Now()
		evHist := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_hist_1"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_hist_child"),
					ParentId:    strPtr("om_hist_img"),
					CreateTime:  strPtr(strconv.FormatInt(time.Now().UnixMilli(), 10)),
					ChatId:      strPtr("oc_hist_p2p"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"再帮我看看之前那张旧图"}`),
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, evHist, sink); err != nil {
			t.Fatalf("historical quote failed: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 400*time.Millisecond {
			t.Fatalf("historical quote waited unexpectedly long (%v)", elapsed)
		}
		histEntry := sp.st.Entries[len(sp.st.Entries)-1]
		if histEntry.Re != nil {
			t.Fatalf("unrecorded historical image should not set local Re, got %+v", histEntry.Re)
		}
		histPaths := extractAttachmentPaths(histEntry.Text)
		if len(histPaths) != 1 {
			t.Fatalf("expected fallback downloaded historical image path, got %q", histEntry.Text)
		}
		if got, err := os.ReadFile(histPaths[0]); err != nil || !bytes.Equal(got, histPNG) {
			t.Fatalf("historical image bytes mismatch: err=%v", err)
		}

		// 2) Feedback group colleague quotes external image -> unaffected, read-only trigger carries image.
		entriesBefore := len(sp.st.Entries)
		evFB := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_fb_ext_1"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_colleague_named")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_fb_child"),
					ParentId:    strPtr("om_fb_ext_img"),
					ChatId:      strPtr("oc_fb_keep"),
					ChatType:    strPtr("group"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"@_user_1 这里按钮错位了"}`),
					Mentions: []*larkim.MentionEvent{{
						Key:           strPtr("@_user_1"),
						Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
						MentionedType: strPtr("bot"),
						Name:          strPtr("Calico Test Bot"),
					}},
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, evFB, sink); err != nil {
			t.Fatalf("feedback quote failed: %v", err)
		}
		if len(sp.st.Entries) != entriesBefore {
			t.Fatal("feedback group quote must not add owner chat entry")
		}
		fbTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
		fbPaths := extractAttachmentPaths(fbTrig.Text)
		if len(fbPaths) != 1 || !strings.Contains(fbTrig.Text, feishuGroupFeedbackTag) || !strings.Contains(fbTrig.Text, "这里按钮错位了") {
			t.Fatalf("feedback group trigger missing expected quoted image/context:\n%s", fbTrig.Text)
		}
		if got, err := os.ReadFile(fbPaths[0]); err != nil || !bytes.Equal(got, extPNG) {
			t.Fatalf("feedback image bytes mismatch: err=%v", err)
		}
	})
}

func TestFeishuNeverFallbackToGroupChat(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Case 1: Owner previously DM'd (oc_p2p_owner), then @Calico in a public group,
	// then talks from the Web UI. Non-group replies must NEVER fall back to the group
	// or trigger group-based instant sync; they fall back to lastP2P. Only an explicit
	// reply quoting the owner's group message routes back into the group.
	t.Run("falls back to lastP2P and disables group instant-sync fallback", func(t *testing.T) {
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		cfg := FeishuConfig{AllowOpenIDs: []string{"ou_allowed_owner"}, GroupMentionOnly: true, InstantChatSync: true}

		p2pMsg := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_nofb_p2p"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_nofb_p2p_1"),
					ChatId:      strPtr("oc_p2p_owner"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"私聊打个招呼"}`),
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, p2pMsg, sink); err != nil {
			t.Fatal(err)
		}

		pubGrpMsg := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_nofb_grp"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_owner_pub_1"),
					ChatId:      strPtr("oc_public_group"),
					ChatType:    strPtr("group"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"@_user_1 群里问个问题"}`),
					Mentions: []*larkim.MentionEvent{{
						Key:           strPtr("@_user_1"),
						Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
						MentionedType: strPtr("bot"),
						Name:          strPtr("Calico Test Bot"),
					}},
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, pubGrpMsg, sink); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		grpUserEntry := sp.st.Entries[len(sp.st.Entries)-1]
		sp.mu.Unlock()

		// Human now sends a message from the Web UI (not Feishu, Channel == "").
		sp.mu.Lock()
		webUserEntry := sp.addEntryLocked("user", mainThread, "网页端发的私密指令", "", "")
		sp.mu.Unlock()
		webReply, _ := sp.Reply(mainThread, "收到网页端私密指令，已开始处理", webUserEntry.ID, nil, false)
		unquotedReply, _ := sp.Reply(mainThread, "这是一条无引用后台汇报", "", nil, false)

		if fa.ShouldInstantSync(webReply, false) {
			t.Fatal("ShouldInstantSync must be false for web reply when lastInbound is a group chat")
		}
		if fa.ShouldInstantSync(unquotedReply, false) {
			t.Fatal("ShouldInstantSync must be false for unquoted reply when lastInbound is a group chat")
		}

		for label, entry := range map[string]*Entry{
			"web reply":      webReply,
			"unquoted reply": unquotedReply,
			"async notice":   nil,
		} {
			rt, rid, rmsg := fa.targetForEntry(entry, cfg)
			if rt != "chat_id" || rid != "oc_p2p_owner" || rmsg != "" {
				t.Fatalf("targetForEntry(%s) = (%q,%q,%q), want (chat_id, oc_p2p_owner, \"\")", label, rt, rid, rmsg)
			}
		}

		// Sending outbound card/notice for web reply must hit oc_p2p_owner, never oc_public_group.
		receipt, err := fa.SendReply(ctx, webReply, "http://127.0.0.1:7788")
		if err != nil {
			t.Fatalf("SendReply(webReply): %v", err)
		}
		if receipt.ChatID != "oc_p2p_owner" {
			t.Fatalf("webReply routed to %q, want oc_p2p_owner", receipt.ChatID)
		}

		time.Sleep(80 * time.Millisecond)
		ff.mu.Lock()
		for _, c := range ff.calls {
			if strings.HasSuffix(c.Path, "/reply") || strings.Contains(c.Body, `"receive_id":"oc_public_group"`) {
				ff.mu.Unlock()
				t.Fatalf("web/unquoted reply leaked into public group: %+v", c)
			}
		}
		ff.mu.Unlock()

		// Explicit reply quoting the owner's group message MUST still instant-sync back to the group.
		grpReply, _ := sp.Reply(mainThread, "群里这个问题已查清楚", grpUserEntry.ID, nil, false)
		if !fa.ShouldInstantSync(grpReply, true) {
			t.Fatal("ShouldInstantSync must stay true for explicit reply to group origin")
		}
		rt, rid, rmsg := fa.targetForEntry(grpReply, cfg)
		if rt != "chat_id" || rid != "oc_public_group" || rmsg != "om_owner_pub_1" {
			t.Fatalf("targetForEntry(grpReply) = (%q,%q,%q), want (chat_id, oc_public_group, om_owner_pub_1)", rt, rid, rmsg)
		}
		ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages/om_owner_pub_1/reply" &&
				strings.Contains(extractCardContent(c.Body), "群里这个问题已查清楚")
		})
	})

	// Case 2: No prior P2P DM (only AllowOpenIDs configured). Owner @Calico in a public group,
	// then replies from Web UI (and even clicks a card in the group) -> fallback must go to
	// AllowOpenIDs[0] (owner DM open_id), never to the group.
	t.Run("falls back to AllowOpenIDs without prior P2P and resists group card click poisoning", func(t *testing.T) {
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		cfg := FeishuConfig{AllowOpenIDs: []string{"ou_allowed_owner"}, GroupMentionOnly: true, InstantChatSync: true}

		pubGrpMsg := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_nofb2_grp"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_owner_pub_2"),
					ChatId:      strPtr("oc_public_group_2"),
					ChatType:    strPtr("group"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"@_user_1 帮我看下群消息"}`),
					Mentions: []*larkim.MentionEvent{{
						Key:           strPtr("@_user_1"),
						Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
						MentionedType: strPtr("bot"),
						Name:          strPtr("Calico Test Bot"),
					}},
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, pubGrpMsg, sink); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		grpUserEntry := sp.st.Entries[len(sp.st.Entries)-1]
		sp.mu.Unlock()

		// Calico sends an --opt card explicitly replying to the group message, then owner clicks it inside the group.
		optCard, _ := sp.Reply(mainThread, "群里选一个方案", grpUserEntry.ID, []string{"方案A", "方案B"}, false)
		ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages/om_owner_pub_2/reply"
		})
		if _, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_nofb2_card"}},
			Event: &larkcallback.CardActionTriggerRequest{
				Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
				Context:  &larkcallback.Context{OpenChatID: "oc_public_group_2", OpenMessageID: "om_card_in_grp"},
				Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": optCard.ID, "opt_idx": "0"}},
			},
		}, sink); err != nil {
			t.Fatalf("handleCardAction in group: %v", err)
		}

		// Now owner sends a Web UI message and Calico replies without Feishu origin.
		sp.mu.Lock()
		webUserEntry := sp.addEntryLocked("user", mainThread, "回到网页端继续私聊任务", "", "")
		sp.mu.Unlock()
		webReply, _ := sp.Reply(mainThread, "好的，网页端任务已安排", webUserEntry.ID, nil, false)
		if fa.ShouldInstantSync(webReply, false) {
			t.Fatal("ShouldInstantSync must stay false after group message + group card click")
		}
		rt, rid, rmsg := fa.targetForEntry(webReply, cfg)
		if rt != "open_id" || rid != "ou_allowed_owner" || rmsg != "" {
			t.Fatalf("targetForEntry(webReply) = (%q,%q,%q), want (open_id, ou_allowed_owner, \"\")", rt, rid, rmsg)
		}
		receipt, err := fa.SendReply(ctx, webReply, "http://127.0.0.1:7788")
		if err != nil {
			t.Fatalf("SendReply(webReply): %v", err)
		}
		if receipt.ChatID != "ou_allowed_owner" {
			t.Fatalf("webReply routed to %q, want ou_allowed_owner", receipt.ChatID)
		}

		// Also verify CanSendFallback does not count a group-only lastInbound when AllowOpenIDs is empty.
		fa.mgr.mu.Lock()
		emptyAllowCfg, _ := json.Marshal(FeishuConfig{Region: "cn", AppID: "cli_test_app", InstantChatSync: true})
		rec := fa.mgr.records[feishuKind]
		rec.Config = emptyAllowCfg
		fa.mgr.records[feishuKind] = rec
		fa.mgr.mu.Unlock()
		if fa.CanSendFallback() {
			t.Fatal("CanSendFallback must be false when AllowOpenIDs is empty and only a group chat was seen")
		}
	})
}

func TestFeishuGroupRecentContext(t *testing.T) {
	botMention := []*larkim.MentionEvent{{
		Key:           strPtr("@_user_1"),
		Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
		MentionedType: strPtr("bot"),
		Name:          strPtr("Calico Test Bot"),
	}}

	if feishuGroupCtxFetchTimeout <= 0 || feishuGroupCtxFetchTimeout > 3*time.Second {
		t.Fatalf("feishuGroupCtxFetchTimeout = %v, want (0, 3s]", feishuGroupCtxFetchTimeout)
	}

	t.Run("AllowlistedGroupNoParentFetchesChronologicalAndKeepsBubbleClean", func(t *testing.T) {
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		ctx := context.Background()

		// Record one of Calico's own sent cards so interactive card resolves cleanly.
		fa.recordSentCard("om_hist_card_own", "上轮巡检结论：延迟 42ms 正常")

		tsBase := int64(1732700001000)
		hhmm := time.UnixMilli(tsBase).Format("15:04")

		// Fake server returns newest-first (ByCreateTimeDesc), including a future message
		// strictly after trigger CreateTime, current trigger message, a deleted message,
		// an empty text message, and multiple message types.
		ff.mu.Lock()
		ff.chatHistory["oc_group_ctx"] = fakeFeishuChatHistory{
			Items: []map[string]any{
				{
					"message_id":  "om_future_after_trigger",
					"msg_type":    "text",
					"create_time": "1732700010500",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"触发之后的未来消息不应进入上下文"}`},
				},
				{
					"message_id":  "om_trigger_now",
					"msg_type":    "text",
					"create_time": "1732700010000",
					"sender":      map[string]any{"id": "ou_allowed_owner", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"@_user_1 解释下"}`},
				},
				{
					"message_id":  "om_hist_deleted",
					"msg_type":    "text",
					"deleted":     true,
					"create_time": "1732700009000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"这条已撤回不应出现"}`},
				},
				{
					"message_id":  "om_hist_empty",
					"msg_type":    "text",
					"create_time": "1732700008000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"   \n\t  "}`},
				},
				{
					"message_id":  "om_hist_mf",
					"msg_type":    "merge_forward",
					"create_time": "1732700007000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{}`},
				},
				{
					"message_id":  "om_hist_file",
					"msg_type":    "file",
					"create_time": "1732700006000",
					"sender":      map[string]any{"id": "ou_colleague_noperm", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"file_key":"file_1","file_name":"trace.log"}`},
				},
				{
					"message_id":  "om_hist_img",
					"msg_type":    "image",
					"create_time": "1732700005000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"image_key":"img_1"}`},
				},
				{
					"message_id":  "om_hist_card_own",
					"msg_type":    "interactive",
					"create_time": "1732700004000",
					"sender":      map[string]any{"id": "cli_test_app", "id_type": "app_id", "sender_type": "app"},
					"body":        map[string]any{"content": `{"title":"请升级至最新版本客户端"}`},
				},
				{
					"message_id":  "om_hist_card_ext",
					"msg_type":    "interactive",
					"create_time": "1732700003000",
					"sender":      map[string]any{"id": "cli_alert_bot", "id_type": "app_id", "sender_type": "app"},
					"body":        map[string]any{"content": `{"header":{"title":{"content":"告警通知"}},"elements":[{"tag":"markdown","content":"订单接口 502 比例升高"}]}`},
				},
				{
					"message_id":  "om_hist_post",
					"msg_type":    "post",
					"create_time": "1732700002000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"zh_cn":{"title":"排查笔记","content":[[{"tag":"text","text":"Redis 连接池打满"},{"tag":"img","image_key":"img_post_1"}]]}}`},
				},
				{
					"message_id":  "om_hist_text",
					"msg_type":    "text",
					"create_time": "1732700001000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"刚刚   15:58  线上报了几个超时\n\n\n请排查"}`},
				},
			},
		}
		ff.mu.Unlock()

		ev := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_ctx_1"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_trigger_now"),
					ChatId:      strPtr("oc_group_ctx"),
					ChatType:    strPtr("group"),
					CreateTime:  strPtr("1732700010000"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"@_user_1 解释下"}`),
					Mentions:    botMention,
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
			t.Fatalf("handleMessageReceive: %v", err)
		}

		// Verify query parameters on GET /open-apis/im/v1/messages including end_time.
		var listCall *fakeFeishuCall
		ff.mu.Lock()
		for i := range ff.calls {
			c := ff.calls[i]
			if c.Method == http.MethodGet && c.Path == "/open-apis/im/v1/messages" {
				listCall = &c
				break
			}
		}
		ff.mu.Unlock()
		if listCall == nil {
			t.Fatalf("expected GET /open-apis/im/v1/messages call")
		}
		for _, wantParam := range []string{"container_id_type=chat", "container_id=oc_group_ctx", "end_time=1732700011", "sort_type=ByCreateTimeDesc", "page_size=10"} {
			if !strings.Contains(listCall.Query, wantParam) {
				t.Errorf("list query %q missing %q", listCall.Query, wantParam)
			}
		}

		// Web UI bubble text must stay concise (without flooding group history).
		sp.mu.Lock()
		if len(sp.st.Entries) != 1 {
			sp.mu.Unlock()
			t.Fatalf("expected 1 user entry, got %d", len(sp.st.Entries))
		}
		bubbleText := sp.st.Entries[0].Text
		if len(sp.st.Triggers) != 1 {
			sp.mu.Unlock()
			t.Fatalf("expected 1 trigger, got %d", len(sp.st.Triggers))
		}
		trig := sp.st.Triggers[0]
		sp.mu.Unlock()

		if bubbleText != "解释下" {
			t.Fatalf("Web UI bubble text = %q, want concise '解释下'", bubbleText)
		}
		if strings.Contains(bubbleText, "[群聊最近上下文]") {
			t.Fatalf("Web UI bubble must not include group context block: %q", bubbleText)
		}
		if trig.Text != "解释下" {
			t.Fatalf("trigger body = %q, want concise '解释下' (context must live in SourceContext)", trig.Text)
		}

		ctxSection := trig.SourceContext
		delivered := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{trig})

		// Delivered Router prompt must contain chronological [群聊最近上下文] with HH:MM timestamps,
		// all message types, and original message after the context block.
		for _, want := range []string{
			"[群聊最近上下文]",
			"[" + hhmm + "] 林同学：刚刚 15:58 线上报了几个超时",
			"[" + hhmm + "] 林同学：排查笔记",
			"Redis 连接池打满（含 1 张图片）",
			"告警通知",
			"订单接口 502 比例升高",
			"[" + hhmm + "] Calico Test Bot：上轮巡检结论：延迟 42ms 正常",
			"[" + hhmm + "] 林同学：[图片]",
			"[" + hhmm + "] " + maskIdentifier("ou_colleague_noperm") + "：[飞书文件：trace.log]",
			"[" + hhmm + "] 林同学：[合并转发消息]",
		} {
			if !strings.Contains(ctxSection, want) {
				t.Errorf("SourceContext missing %q:\n%s", want, ctxSection)
			}
			if !strings.Contains(delivered, want) {
				t.Errorf("delivered router prompt missing %q:\n%s", want, delivered)
			}
		}
		for _, forbid := range []string{"这条已撤回不应出现", "触发之后的未来消息不应进入上下文", "@_user_1", "ou_colleague_noperm", "\n\n\n"} {
			if strings.Contains(ctxSection, forbid) {
				t.Errorf("SourceContext must not contain %q:\n%s", forbid, ctxSection)
			}
		}
		// Trigger message itself must not be duplicated inside [群聊最近上下文], and must appear after context in delivered prompt.
		if strings.Contains(ctxSection, "解释下") {
			t.Errorf("current trigger message leaked into [群聊最近上下文]:\n%s", ctxSection)
		}
		ctxIdx := strings.Index(delivered, "[群聊最近上下文]")
		msgIdx := strings.Index(delivered, "\n  解释下")
		if ctxIdx < 0 || msgIdx < 0 || ctxIdx >= msgIdx {
			t.Errorf("delivered prompt must place group context before inbound message:\n%s", delivered)
		}

		// Verify chronological order (oldest first, newest last).
		idx1 := strings.Index(ctxSection, "刚刚 15:58 线上报了几个超时")
		idx2 := strings.Index(ctxSection, "排查笔记")
		idx3 := strings.Index(ctxSection, "订单接口 502 比例升高")
		idx4 := strings.Index(ctxSection, "上轮巡检结论")
		idx5 := strings.Index(ctxSection, "[图片]")
		idx6 := strings.Index(ctxSection, "trace.log")
		idx7 := strings.Index(ctxSection, "[合并转发消息]")
		if !(idx1 < idx2 && idx2 < idx3 && idx3 < idx4 && idx4 < idx5 && idx5 < idx6 && idx6 < idx7) {
			t.Errorf("group context is not in chronological order: indices=%v\n%s", []int{idx1, idx2, idx3, idx4, idx5, idx6, idx7}, ctxSection)
		}
	})

	t.Run("SingleMessageAndTotalLengthTruncationKeepsNewestWithoutSpillingUserMsg", func(t *testing.T) {
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		ctx := context.Background()

		// Create 10 long messages (each 420 runes -> clipped to <= 240 runes each).
		// Max count is 8 and total cap is 1800 runes -> oldest dropped, newest preserved.
		items := make([]map[string]any, 0, 10)
		for i := 10; i >= 1; i-- {
			marker := "MSG_" + strconv.Itoa(i) + "_"
			longBody := marker + strings.Repeat("测", 420)
			items = append(items, map[string]any{
				"message_id":  "om_long_" + strconv.Itoa(i),
				"msg_type":    "text",
				"create_time": strconv.FormatInt(1732700000000+int64(i)*1000, 10),
				"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
				"body":        map[string]any{"content": `{"text":"` + longBody + `"}`},
			})
		}
		ff.mu.Lock()
		ff.chatHistory["oc_group_long"] = fakeFeishuChatHistory{Items: items}
		ff.mu.Unlock()

		ev := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_long"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_long_trigger"),
					ChatId:      strPtr("oc_group_long"),
					ChatType:    strPtr("group"),
					CreateTime:  strPtr("1732700020000"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"@_user_1 总结下"}`),
					Mentions:    botMention,
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
			t.Fatalf("handleMessageReceive: %v", err)
		}

		sp.mu.Lock()
		trig := sp.st.Triggers[0]
		sp.mu.Unlock()

		ctxBlock := trig.SourceContext
		if gotRunes := len([]rune(ctxBlock)); gotRunes == 0 || gotRunes > feishuGroupCtxTotalMaxRunes {
			t.Fatalf("context block runes = %d, want (0, %d]", gotRunes, feishuGroupCtxTotalMaxRunes)
		}
		// Newest message (MSG_10_) must be retained, oldest (MSG_1_, MSG_2_) dropped by count/total cap.
		if !strings.Contains(ctxBlock, "MSG_10_") {
			t.Errorf("newest message MSG_10_ missing from truncated context:\n%s", ctxBlock)
		}
		if strings.Contains(ctxBlock, "MSG_1_") || strings.Contains(ctxBlock, "MSG_2_") {
			t.Errorf("oldest messages MSG_1_/MSG_2_ should have been trimmed:\n%s", ctxBlock)
		}
		// Every individual message line must respect per-message cap (<= 240 runes + time/sender prefix)
		// and total message count must be <= feishuGroupCtxMaxMessages (8).
		msgLines := strings.Split(ctxBlock, "\n")[1:]
		if len(msgLines) == 0 || len(msgLines) > feishuGroupCtxMaxMessages {
			t.Fatalf("context message count = %d, want 1..%d", len(msgLines), feishuGroupCtxMaxMessages)
		}
		for _, line := range msgLines {
			if r := len([]rune(line)); r > feishuGroupCtxMsgMaxRunes+30 {
				t.Errorf("single context line exceeded per-message cap (%d runes): %s", r, clip(line, 60))
			}
		}
		// Delivering to Router must preserve BOTH the >700-rune context AND the user's message without spilling.
		delivered := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{trig})
		if strings.Contains(delivered, "[spilled;") {
			t.Fatalf("large group context in SourceContext must not spill the user prompt:\n%s", delivered)
		}
		if !strings.Contains(delivered, "MSG_10_") || !strings.Contains(delivered, "\n  总结下") {
			t.Fatalf("delivered prompt missing newest context or user message:\n%s", delivered)
		}
	})

	t.Run("GroupQuotedReplyAttachesSurroundingContextWithoutDuplicatingQuote", func(t *testing.T) {
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		ctx := context.Background()

		quotedLong := "同意先把连接池调大到 128，观察十分钟再决定是否回滚版本"
		ff.mu.Lock()
		ff.messages["om_q_reply"] = fakeFeishuMessage{
			MsgType: "text",
			Content: `{"text":"` + quotedLong + `"}`,
		}
		ff.chatHistory["oc_group_quoted"] = fakeFeishuChatHistory{
			Items: []map[string]any{
				{
					"message_id":  "om_q_trigger",
					"msg_type":    "text",
					"create_time": "1732700030000",
					"sender":      map[string]any{"id": "ou_allowed_owner", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"@_user_1 解释下"}`},
				},
				{
					"message_id":  "om_q_reply",
					"msg_type":    "text",
					"create_time": "1732700025000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"` + quotedLong + `"}`},
				},
				{
					"message_id":  "om_q_prev_question",
					"msg_type":    "text",
					"create_time": "1732700020000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"昨天上线后订单接口 p99 突然涨到 800ms 是什么原因？"}`},
				},
			},
		}
		// Group where the quoted parent is the ONLY message besides trigger -> context block stays empty.
		ff.messages["om_only_parent"] = fakeFeishuMessage{
			MsgType: "text",
			Content: `{"text":"唯一被引用消息"}`,
		}
		ff.chatHistory["oc_group_only_parent"] = fakeFeishuChatHistory{
			Items: []map[string]any{
				{
					"message_id":  "om_only_trigger",
					"msg_type":    "text",
					"create_time": "1732700040000",
					"sender":      map[string]any{"id": "ou_allowed_owner", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"@_user_1 看这条"}`},
				},
				{
					"message_id":  "om_only_parent",
					"msg_type":    "text",
					"create_time": "1732700035000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"唯一被引用消息"}`},
				},
			},
		}
		ff.mu.Unlock()

		evQuoted := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_quoted"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_q_trigger"),
					ParentId:    strPtr("om_q_reply"),
					RootId:      strPtr("om_q_reply"),
					ChatId:      strPtr("oc_group_quoted"),
					ChatType:    strPtr("group"),
					CreateTime:  strPtr("1732700030000"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"@_user_1 解释下"}`),
					Mentions:    botMention,
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, evQuoted, sink); err != nil {
			t.Fatal(err)
		}

		evOnlyParent := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_only_parent"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_only_trigger"),
					ParentId:    strPtr("om_only_parent"),
					ChatId:      strPtr("oc_group_only_parent"),
					ChatType:    strPtr("group"),
					CreateTime:  strPtr("1732700040000"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"@_user_1 看这条"}`),
					Mentions:    botMention,
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, evOnlyParent, sink); err != nil {
			t.Fatal(err)
		}

		sp.mu.Lock()
		trigQuoted := sp.st.Triggers[0]
		trigOnlyParent := sp.st.Triggers[1]
		sp.mu.Unlock()

		// Quoted reply must carry the prior question in SourceContext AND NOT duplicate the quoted reply text.
		if !strings.Contains(trigQuoted.Text, "[引用消息]") || !strings.Contains(trigQuoted.Text, quotedLong) {
			t.Fatalf("quoted trigger body missing [引用消息]:\n%s", trigQuoted.Text)
		}
		if !strings.Contains(trigQuoted.SourceContext, "[群聊最近上下文]") || !strings.Contains(trigQuoted.SourceContext, "昨天上线后订单接口 p99 突然涨到 800ms") {
			t.Fatalf("quoted trigger SourceContext missing preceding question:\n%s", trigQuoted.SourceContext)
		}
		if strings.Contains(trigQuoted.SourceContext, quotedLong) {
			t.Fatalf("already-expanded quoted message must not be duplicated in SourceContext:\n%s", trigQuoted.SourceContext)
		}
		// When the quoted parent was the only other message, SourceContext stays empty.
		if trigOnlyParent.SourceContext != "" {
			t.Fatalf("expected empty SourceContext when only quoted parent exists, got:\n%s", trigOnlyParent.SourceContext)
		}
	})

	t.Run("GroupThreadPrioritizesThreadContainerAndFallsBackWhenThreadEmpty", func(t *testing.T) {
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		ctx := context.Background()

		ff.mu.Lock()
		// Main chat has unrelated chatter.
		ff.chatHistory["oc_group_thread"] = fakeFeishuChatHistory{
			Items: []map[string]any{
				{
					"message_id":  "om_main_chatter",
					"msg_type":    "text",
					"create_time": "1732700050000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"主群无关闲聊：中午去哪吃"}`},
				},
			},
		}
		// Active thread omt_topic_1 has focused topic messages.
		ff.messages["om_t_reply2"] = fakeFeishuMessage{
			MsgType: "text",
			Content: `{"text":"先只给核心网关切蓝绿"}`,
		}
		ff.chatHistory["omt_topic_1"] = fakeFeishuChatHistory{
			Items: []map[string]any{
				{
					"message_id":  "om_t_trigger",
					"msg_type":    "text",
					"create_time": "1732700060000",
					"sender":      map[string]any{"id": "ou_allowed_owner", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"@_user_1 总结下利弊"}`},
				},
				{
					"message_id":  "om_t_reply2",
					"msg_type":    "text",
					"create_time": "1732700058000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"先只给核心网关切蓝绿"}`},
				},
				{
					"message_id":  "om_t_reply1",
					"msg_type":    "text",
					"create_time": "1732700056000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"蓝绿回滚快，但机器成本翻倍"}`},
				},
				{
					"message_id":  "om_t_root",
					"msg_type":    "text",
					"create_time": "1732700054000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"发布流程要不要从滚动升级切到蓝绿？"}`},
				},
			},
		}
		// Fresh thread omt_topic_fresh has only the already-quoted root -> falls back to main chat.
		ff.messages["om_fresh_root"] = fakeFeishuMessage{
			MsgType: "text",
			Content: `{"text":"同意按这个修"}`,
		}
		ff.chatHistory["omt_topic_fresh"] = fakeFeishuChatHistory{
			Items: []map[string]any{
				{
					"message_id":  "om_fresh_trigger",
					"msg_type":    "text",
					"create_time": "1732700070000",
					"sender":      map[string]any{"id": "ou_allowed_owner", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"@_user_1 解释下"}`},
				},
				{
					"message_id":  "om_fresh_root",
					"msg_type":    "text",
					"create_time": "1732700065000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"同意按这个修"}`},
				},
			},
		}
		ff.chatHistory["oc_group_fresh_fallback"] = fakeFeishuChatHistory{
			Items: []map[string]any{
				{
					"message_id":  "om_fresh_root",
					"msg_type":    "text",
					"create_time": "1732700065000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"同意按这个修"}`},
				},
				{
					"message_id":  "om_fresh_prior_q",
					"msg_type":    "text",
					"create_time": "1732700062000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"鉴权中间件超时要不要加指数退避？"}`},
				},
			},
		}
		// Multi-hop reply chain without thread_id where root_id scrolled past the recent chat page.
		ff.messages["om_hop_parent"] = fakeFeishuMessage{
			MsgType: "text",
			Content: `{"text":"我也复现了"}`,
		}
		ff.messages["om_hop_root"] = fakeFeishuMessage{
			Items: []map[string]any{{
				"message_id":  "om_hop_root",
				"chat_id":     "oc_group_multihop",
				"msg_type":    "text",
				"create_time": "1732700010000",
				"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
				"body":        map[string]any{"content": `{"text":"原始根问题：导入大文件时内存飙升"}`},
			}},
		}
		ff.chatHistory["oc_group_multihop"] = fakeFeishuChatHistory{
			Items: []map[string]any{
				{
					"message_id":  "om_hop_recent",
					"msg_type":    "text",
					"create_time": "1732700080000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"刚看监控 RSS 到 2.4GB 了"}`},
				},
			},
		}
		ff.mu.Unlock()

		// 1) Active topic uses container_id_type=thread (without end_time) and ignores main-chat chatter.
		evTopic := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_topic_1"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_t_trigger"),
					ParentId:    strPtr("om_t_reply2"),
					RootId:      strPtr("om_t_root"),
					ThreadId:    strPtr("omt_topic_1"),
					ChatId:      strPtr("oc_group_thread"),
					ChatType:    strPtr("group"),
					CreateTime:  strPtr("1732700060000"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"@_user_1 总结下利弊"}`),
					Mentions:    botMention,
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, evTopic, sink); err != nil {
			t.Fatal(err)
		}

		// Verify thread call query parameters (NO end_time for thread container).
		var threadCall *fakeFeishuCall
		var mainChatCalled bool
		ff.mu.Lock()
		for i := range ff.calls {
			c := ff.calls[i]
			if c.Method == http.MethodGet && c.Path == "/open-apis/im/v1/messages" {
				if strings.Contains(c.Query, "container_id=omt_topic_1") {
					cp := c
					threadCall = &cp
				}
				if strings.Contains(c.Query, "container_id=oc_group_thread") {
					mainChatCalled = true
				}
			}
		}
		ff.mu.Unlock()
		if threadCall == nil {
			t.Fatalf("expected thread list call for omt_topic_1")
		}
		if !strings.Contains(threadCall.Query, "container_id_type=thread") || strings.Contains(threadCall.Query, "end_time=") {
			t.Fatalf("thread list query invalid (must use container_id_type=thread without end_time): %q", threadCall.Query)
		}
		if mainChatCalled {
			t.Fatalf("active thread must not pull unrelated main-group messages from oc_group_thread")
		}

		// 2) Fresh thread where only root existed (already quoted) falls back to chat container.
		evFresh := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_topic_fresh"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_fresh_trigger"),
					ParentId:    strPtr("om_fresh_root"),
					RootId:      strPtr("om_fresh_root"),
					ThreadId:    strPtr("omt_topic_fresh"),
					ChatId:      strPtr("oc_group_fresh_fallback"),
					ChatType:    strPtr("group"),
					CreateTime:  strPtr("1732700070000"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"@_user_1 解释下"}`),
					Mentions:    botMention,
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, evFresh, sink); err != nil {
			t.Fatal(err)
		}

		// 3) Multi-hop reply chain recovers scrolled-out root_id chronologically before recent chat items.
		evMultiHop := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_multihop"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_hop_trigger"),
					ParentId:    strPtr("om_hop_parent"),
					RootId:      strPtr("om_hop_root"),
					ChatId:      strPtr("oc_group_multihop"),
					ChatType:    strPtr("group"),
					CreateTime:  strPtr("1732700090000"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"@_user_1 看看怎么优化"}`),
					Mentions:    botMention,
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, evMultiHop, sink); err != nil {
			t.Fatal(err)
		}

		sp.mu.Lock()
		trigTopic := sp.st.Triggers[0]
		trigFresh := sp.st.Triggers[1]
		trigHop := sp.st.Triggers[2]
		sp.mu.Unlock()

		// Check active topic context: chronological root -> reply1, no reply2 dup, no main-chat chatter.
		for _, want := range []string{"发布流程要不要从滚动升级切到蓝绿？", "蓝绿回滚快，但机器成本翻倍"} {
			if !strings.Contains(trigTopic.SourceContext, want) {
				t.Errorf("topic SourceContext missing %q:\n%s", want, trigTopic.SourceContext)
			}
		}
		if strings.Index(trigTopic.SourceContext, "发布流程要不要从滚动升级切到蓝绿？") >= strings.Index(trigTopic.SourceContext, "蓝绿回滚快，但机器成本翻倍") {
			t.Errorf("topic SourceContext not chronological:\n%s", trigTopic.SourceContext)
		}
		for _, forbid := range []string{"先只给核心网关切蓝绿", "主群无关闲聊"} {
			if strings.Contains(trigTopic.SourceContext, forbid) {
				t.Errorf("topic SourceContext must not contain %q:\n%s", forbid, trigTopic.SourceContext)
			}
		}

		// Check fresh thread fallback: recovered prior main-group question without duplicating quoted root.
		if !strings.Contains(trigFresh.SourceContext, "鉴权中间件超时要不要加指数退避？") {
			t.Errorf("fresh thread fallback missing prior main-group question:\n%s", trigFresh.SourceContext)
		}
		if strings.Contains(trigFresh.SourceContext, "同意按这个修") {
			t.Errorf("fresh thread fallback must not duplicate already-quoted root:\n%s", trigFresh.SourceContext)
		}

		// Check multi-hop root recovery: root_id appears before recent chat message.
		idxRoot := strings.Index(trigHop.SourceContext, "原始根问题：导入大文件时内存飙升")
		idxRec := strings.Index(trigHop.SourceContext, "刚看监控 RSS 到 2.4GB 了")
		if idxRoot < 0 || idxRec < 0 || idxRoot >= idxRec {
			t.Errorf("multi-hop SourceContext missing chronological root + recent:\n%s", trigHop.SourceContext)
		}
	})

	t.Run("P2PDoesNotFetchGroupHistory", func(t *testing.T) {
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		ctx := context.Background()

		ff.mu.Lock()
		ff.messages["om_p2p_parent"] = fakeFeishuMessage{
			MsgType: "text",
			Content: `{"text":"私聊被引用消息"}`,
		}
		ff.chatHistory["oc_p2p_direct"] = fakeFeishuChatHistory{
			Items: []map[string]any{{
				"message_id":  "om_p2p_hist",
				"msg_type":    "text",
				"create_time": "1732700001000",
				"sender":      map[string]any{"id": "ou_allowed_owner", "id_type": "open_id", "sender_type": "user"},
				"body":        map[string]any{"content": `{"text":"私聊不应拉历史"}`},
			}},
		}
		ff.mu.Unlock()

		evP2P := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_p2p_no_ctx"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_p2p_1"),
					ChatId:      strPtr("oc_p2p_direct"),
					ChatType:    strPtr("p2p"),
					CreateTime:  strPtr("1732700010000"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"私聊消息"}`),
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, evP2P, sink); err != nil {
			t.Fatal(err)
		}

		evP2PQuoted := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_p2p_quoted_no_ctx"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_p2p_2"),
					ParentId:    strPtr("om_p2p_parent"),
					ChatId:      strPtr("oc_p2p_direct"),
					ChatType:    strPtr("p2p"),
					CreateTime:  strPtr("1732700020000"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"私聊引用回复"}`),
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, evP2PQuoted, sink); err != nil {
			t.Fatal(err)
		}

		ff.mu.Lock()
		for _, c := range ff.calls {
			if c.Method == http.MethodGet && c.Path == "/open-apis/im/v1/messages" {
				ff.mu.Unlock()
				t.Fatalf("unexpected group history list call for p2p chat: %+v", c)
			}
		}
		ff.mu.Unlock()

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Triggers) != 2 {
			t.Fatalf("expected 2 p2p triggers, got %d", len(sp.st.Triggers))
		}
		for i, tr := range sp.st.Triggers {
			if tr.SourceContext != "" {
				t.Errorf("p2p trigger[%d] must have empty SourceContext, got %q", i, tr.SourceContext)
			}
		}
	})

	t.Run("PermissionErrorHTTP403AndTimeoutDegradeGracefully", func(t *testing.T) {
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		ctx := context.Background()

		// 1) Missing im:message.group_msg permission (code 99991672).
		ff.mu.Lock()
		ff.chatHistory["oc_group_noperm"] = fakeFeishuChatHistory{
			Code: 99991672,
			Msg:  "Access denied. Need im:message.group_msg scope",
		}
		// 2) Bare HTTP 403 Forbidden response.
		ff.chatHistory["oc_group_http403"] = fakeFeishuChatHistory{
			Status: http.StatusForbidden,
		}
		// 3) Slow/hanging API exceeding feishuGroupCtxFetchTimeout.
		ff.chatHistory["oc_group_timeout"] = fakeFeishuChatHistory{
			Delay: 250 * time.Millisecond,
			Items: []map[string]any{{
				"message_id":  "om_slow_1",
				"msg_type":    "text",
				"create_time": "1732700001000",
				"body":        map[string]any{"content": `{"text":"太慢了"}`},
			}},
		}
		// 4) Thread HTTP 403 must degrade immediately without making a second chat call.
		ff.chatHistory["omt_403"] = fakeFeishuChatHistory{
			Status: http.StatusForbidden,
		}
		ff.mu.Unlock()

		origTimeout := feishuGroupCtxFetchTimeout
		feishuGroupCtxFetchTimeout = 40 * time.Millisecond
		t.Cleanup(func() { feishuGroupCtxFetchTimeout = origTimeout })

		for _, tc := range []struct {
			evtID    string
			msgID    string
			chatID   string
			threadID string
			text     string
		}{
			{"evt_deg_perm", "om_deg_1", "oc_group_noperm", "", "权限缺失时照常投递"},
			{"evt_deg_403", "om_deg_2", "oc_group_http403", "", "403时照常投递"},
			{"evt_deg_to", "om_deg_3", "oc_group_timeout", "", "超时时照常投递"},
			{"evt_deg_thread403", "om_deg_4", "oc_group_thread_403_unused", "omt_403", "话题403直接降级"},
		} {
			ev := &larkim.P2MessageReceiveV1{
				EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: tc.evtID}},
				Event: &larkim.P2MessageReceiveV1Data{
					Sender: &larkim.EventSender{
						SenderType: strPtr("user"),
						SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
					},
					Message: &larkim.EventMessage{
						MessageId:   strPtr(tc.msgID),
						ChatId:      strPtr(tc.chatID),
						ThreadId:    strPtr(tc.threadID),
						ChatType:    strPtr("group"),
						CreateTime:  strPtr("1732700010000"),
						MessageType: strPtr("text"),
						Content:     strPtr(`{"text":"@_user_1 ` + tc.text + `"}`),
						Mentions:    botMention,
					},
				},
			}
			if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
				t.Fatalf("handleMessageReceive(%s) must degrade gracefully, got err: %v", tc.evtID, err)
			}
		}

		// Verify thread 403 did NOT make a fallback chat list call.
		ff.mu.Lock()
		for _, c := range ff.calls {
			if c.Method == http.MethodGet && c.Path == "/open-apis/im/v1/messages" && strings.Contains(c.Query, "oc_group_thread_403_unused") {
				ff.mu.Unlock()
				t.Fatalf("thread 403 must degrade immediately without redundant chat call: %+v", c)
			}
		}
		ff.mu.Unlock()

		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Entries) != 4 || len(sp.st.Triggers) != 4 {
			t.Fatalf("expected 4 degraded entries & triggers, got entries=%d triggers=%d", len(sp.st.Entries), len(sp.st.Triggers))
		}
		wants := []string{"权限缺失时照常投递", "403时照常投递", "超时时照常投递", "话题403直接降级"}
		for i, want := range wants {
			if sp.st.Entries[i].Text != want || sp.st.Triggers[i].Text != want || sp.st.Triggers[i].SourceContext != "" {
				t.Fatalf("degraded[%d] mismatch: entry=%q trig=%q ctx=%q", i, sp.st.Entries[i].Text, sp.st.Triggers[i].Text, sp.st.Triggers[i].SourceContext)
			}
		}
	})

	t.Run("FeedbackGroupAttachesRecentContextWithAndWithoutParentPreservingReadOnlyWrapper", func(t *testing.T) {
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		ctx := context.Background()

		cfgJSON, _ := json.Marshal(FeishuConfig{
			Region:           "cn",
			AppID:            "cli_test_app",
			AllowOpenIDs:     []string{"ou_allowed_owner"},
			FeedbackChatIDs:  []string{"oc_fb_ctx", "oc_fb_403"},
			GroupMentionOnly: true,
			InstantChatSync:  true,
		})
		fa.mu.Lock()
		fa.activeCfg = parseFeishuConfig(cfgJSON)
		fa.mu.Unlock()

		hhmm := time.UnixMilli(1732700010000).Format("15:04")

		ff.mu.Lock()
		ff.chatHistory["oc_fb_ctx"] = fakeFeishuChatHistory{
			Items: []map[string]any{
				{
					"message_id":  "om_fb_trigger",
					"msg_type":    "text",
					"create_time": "1732700020000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"@_user_1 帮看下这个问题"}`},
				},
				{
					"message_id":  "om_fb_parent",
					"msg_type":    "text",
					"create_time": "1732700015000",
					"sender":      map[string]any{"id": "ou_colleague_noperm", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"我在 Safari 上也能复现"}`},
				},
				{
					"message_id":  "om_fb_prev_1",
					"msg_type":    "text",
					"create_time": "1732700010000",
					"sender":      map[string]any{"id": "ou_colleague_named", "id_type": "open_id", "sender_type": "user"},
					"body":        map[string]any{"content": `{"text":"小本本展开时和话题线有遮挡"}`},
				},
			},
		}
		ff.chatHistory["oc_fb_403"] = fakeFeishuChatHistory{
			Status: http.StatusForbidden,
		}
		ff.messages["om_fb_parent"] = fakeFeishuMessage{
			MsgType: "text",
			Content: `{"text":"我在 Safari 上也能复现"}`,
		}
		ff.mu.Unlock()

		// 1) Feedback @Calico without parentID -> attaches [群聊最近上下文] inside read-only feedback wrapper.
		fbNoParent := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_fb_ctx_1"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_colleague_named")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_fb_trigger"),
					ChatId:      strPtr("oc_fb_ctx"),
					ChatType:    strPtr("group"),
					CreateTime:  strPtr("1732700020000"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"@_user_1 帮看下这个问题"}`),
					Mentions:    botMention,
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, fbNoParent, sink); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		if len(sp.st.Entries) != 0 || len(sp.st.Triggers) != 1 {
			sp.mu.Unlock()
			t.Fatalf("feedback must not create user entry; entries=%d triggers=%d", len(sp.st.Entries), len(sp.st.Triggers))
		}
		fbText := sp.st.Triggers[0].Text
		sp.mu.Unlock()
		for _, want := range []string{
			feishuGroupFeedbackTag,
			"[受控回群指引：",
			"[群聊最近上下文]",
			"[" + hhmm + "] 林同学：小本本展开时和话题线有遮挡",
			"[" + hhmm + "] " + maskIdentifier("ou_colleague_noperm") + "：我在 Safari 上也能复现",
			"反馈内容：\n帮看下这个问题",
		} {
			if !strings.Contains(fbText, want) {
				t.Errorf("feedback trigger missing %q:\n%s", want, fbText)
			}
		}
		if strings.Index(fbText, "小本本展开时和话题线有遮挡") > strings.Index(fbText, "我在 Safari 上也能复现") {
			t.Errorf("feedback group context not chronological:\n%s", fbText)
		}

		// 2) Feedback @Calico WITH parentID -> expands [引用消息] AND attaches surrounding context
		//    without duplicating the already-quoted parent message.
		fbWithParent := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_fb_ctx_2"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_colleague_named")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_fb_trigger_2"),
					ParentId:    strPtr("om_fb_parent"),
					ChatId:      strPtr("oc_fb_ctx"),
					ChatType:    strPtr("group"),
					CreateTime:  strPtr("1732700025000"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"@_user_1 就这条"}`),
					Mentions:    botMention,
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, fbWithParent, sink); err != nil {
			t.Fatal(err)
		}

		// 3) Feedback @Calico when history returns HTTP 403 -> degrades cleanly preserving wrapper.
		fb403 := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_fb_ctx_403"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_colleague_named")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_fb_trigger_403"),
					ChatId:      strPtr("oc_fb_403"),
					ChatType:    strPtr("group"),
					CreateTime:  strPtr("1732700030000"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"@_user_1 403反馈也要送达"}`),
					Mentions:    botMention,
				},
			},
		}
		if err := fa.handleMessageReceive(ctx, fb403, sink); err != nil {
			t.Fatal(err)
		}

		sp.mu.Lock()
		fbText2 := sp.st.Triggers[1].Text
		fbText403 := sp.st.Triggers[2].Text
		sp.mu.Unlock()

		for _, want := range []string{
			feishuGroupFeedbackTag,
			"[受控回群指引：",
			"[引用消息]\n> 我在 Safari 上也能复现",
			"就这条",
			"[群聊最近上下文]",
			"小本本展开时和话题线有遮挡",
		} {
			if !strings.Contains(fbText2, want) {
				t.Errorf("quoted feedback trigger missing %q:\n%s", want, fbText2)
			}
		}
		// Quoted parent must NOT be duplicated in the trailing [群聊最近上下文] block.
		ctxSplit := strings.Split(fbText2, "[群聊最近上下文]")
		if len(ctxSplit) != 2 || strings.Contains(ctxSplit[1], "我在 Safari 上也能复现") {
			t.Fatalf("quoted feedback parent leaked into [群聊最近上下文]:\n%s", fbText2)
		}
		if !strings.Contains(fbText403, feishuGroupFeedbackTag) || !strings.Contains(fbText403, "403反馈也要送达") || strings.Contains(fbText403, "[群聊最近上下文]") {
			t.Fatalf("403 feedback degradation mismatch:\n%s", fbText403)
		}
	})
}

func TestFeishuCardMentionPushTriggerAndSanitization(t *testing.T) {
	t.Parallel()
	const ownerID = "ou_owner_push_123"
	const wantTag = "<at id=" + ownerID + "></at>"

	t.Run("actionable and error entries include mention only when unresolved", func(t *testing.T) {
		cases := []struct {
			name  string
			entry Entry
		}{
			{
				name:  "decision options",
				entry: Entry{ID: "e_opt", Text: "选哪个方案？", Options: []string{"方案A", "方案B"}},
			},
			{
				name:  "todo check",
				entry: Entry{ID: "e_chk", Text: "请确认证书已续签", Check: true},
			},
			{
				name:  "blocked tone",
				entry: Entry{ID: "e_blk", Text: "等待你批准命令", Tone: "blocked"},
			},
			{
				name:  "error tone",
				entry: Entry{ID: "e_err", Text: "构建失败，请排查", Tone: "error"},
			},
			{
				name: "quoted actionable reply",
				entry: Entry{
					ID:      "e_re",
					Text:    "定位到了，要怎么修？",
					Options: []string{"直接修"},
					Re:      &Quote{Who: "你", Text: "查下失败原因"},
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				raw, err := marshalCardJSON(buildFeishuEntryCardWithMention(&tc.entry, "http://127.0.0.1:7788/#/calico", "", ownerID))
				if err != nil {
					t.Fatalf("marshal unresolved card: %v", err)
				}
				var doc struct {
					Schema string `json:"schema"`
					Config struct {
						Summary struct {
							Content string `json:"content"`
						} `json:"summary"`
					} `json:"config"`
					Body struct {
						Elements []map[string]any `json:"elements"`
					} `json:"body"`
				}
				if err := json.Unmarshal([]byte(raw), &doc); err != nil {
					t.Fatalf("unmarshal card: %v\n%s", err, raw)
				}
				if doc.Schema != "2.0" {
					t.Fatalf("schema = %q, want 2.0", doc.Schema)
				}
				if strings.Contains(doc.Config.Summary.Content, "<at") {
					t.Fatalf("card summary must stay clean without <at>: %q", doc.Config.Summary.Content)
				}
				bodyContent, _ := doc.Body.Elements[0]["content"].(string)
				if !strings.Contains(bodyContent, wantTag) {
					t.Fatalf("unresolved %s card missing %q in body:\n%s", tc.name, wantTag, bodyContent)
				}
				if tc.entry.Re != nil && strings.Index(bodyContent, "↩") > strings.Index(bodyContent, wantTag) {
					t.Fatalf("quoted reply should keep quote line before mention:\n%s", bodyContent)
				}

				// Once resolved, no <at> tag may remain even if mentionOpenID is provided.
				resolvedRaw, err := marshalCardJSON(buildFeishuEntryCardWithMention(&tc.entry, "http://127.0.0.1:7788/#/calico", "已处理", ownerID))
				if err != nil {
					t.Fatalf("marshal resolved card: %v", err)
				}
				if strings.Contains(resolvedRaw, "<at") {
					t.Fatalf("resolved %s card must NOT contain <at>:\n%s", tc.name, resolvedRaw)
				}
			})
		}
	})

	t.Run("normal progress broadcasts never include mention", func(t *testing.T) {
		normalEntries := []Entry{
			{ID: "e_n1", Text: "单测已全部跑绿"},
			{ID: "e_n2", Text: "进度更新：已完成 50%", Tone: "info"},
			{ID: "e_n3", Text: "任务已完成", Tone: "done"},
			{ID: "e_n4", Text: "空白选项不算决策", Options: []string{"  ", ""}},
		}
		for _, e := range normalEntries {
			raw, err := marshalCardJSON(buildFeishuEntryCardWithMention(&e, "http://127.0.0.1:7788/#/calico", "", ownerID))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(raw, "<at") {
				t.Fatalf("normal broadcast %s must NOT contain <at>:\n%s", e.ID, raw)
			}
		}
	})

	t.Run("missing or unsafe open_id degrades safely without injection", func(t *testing.T) {
		e := Entry{ID: "e_safe", Text: "需要你拍板", Options: []string{"同意"}}
		badIDs := []string{
			"",
			"   ",
			"all",
			"oc_chat_not_open_id",
			"ou_",
			"ou_bad><script>alert(1)</script>",
			"ou_bad id=all",
			"ou_bad\" attr=\"x",
			"ou_bad\nnewline",
		}
		for _, bad := range badIDs {
			raw, err := marshalCardJSON(buildFeishuEntryCardWithMention(&e, "http://127.0.0.1:7788/#/calico", "", bad))
			if err != nil {
				t.Fatalf("marshal(%q): %v", bad, err)
			}
			if strings.Contains(raw, "<at") {
				t.Fatalf("unsafe/missing open_id %q must not emit <at>:\n%s", bad, raw)
			}
		}
	})

	t.Run("batched notice cards mention only when batch has needsAction or error", func(t *testing.T) {
		normalOnly := buildFeishuNoticesCard([]notice{
			{text: "已完成第一步"},
			{tone: "done", text: "全部完成"},
		}, "http://127.0.0.1:7788/#/calico", ownerID)
		if strings.Contains(normalOnly, "<at") {
			t.Fatalf("normal-only notice batch must NOT contain <at>:\n%s", normalOnly)
		}

		mixedError := buildFeishuNoticesCard([]notice{
			{text: "前半段正常"},
			{tone: "error", text: "编译失败"},
		}, "http://127.0.0.1:7788/#/calico", ownerID)
		if strings.Count(mixedError, wantTag) != 1 {
			t.Fatalf("mixed error notice batch must contain %q exactly once:\n%s", wantTag, mixedError)
		}
		var doc struct {
			Config struct {
				Summary struct {
					Content string `json:"content"`
				} `json:"summary"`
			} `json:"config"`
			Body struct {
				Elements []map[string]any `json:"elements"`
			} `json:"body"`
		}
		if err := json.Unmarshal([]byte(mixedError), &doc); err != nil {
			t.Fatalf("unmarshal mixed error notice card: %v", err)
		}
		if strings.Contains(doc.Config.Summary.Content, "<at") {
			t.Fatalf("notice batch summary must not contain <at>: %q", doc.Config.Summary.Content)
		}
		n := len(doc.Body.Elements)
		if n < 3 || doc.Body.Elements[n-1]["tag"] != "button" {
			t.Fatalf("notice batch must still end with the open-Calico button: %+v", doc.Body.Elements)
		}

		mixedAction := buildFeishuNoticesCard([]notice{
			{text: "进度汇报"},
			{tone: "blocked", text: "等待你确认"},
		}, "http://127.0.0.1:7788/#/calico", ownerID)
		if strings.Count(mixedAction, wantTag) != 1 {
			t.Fatalf("mixed blocked notice batch must contain %q once:\n%s", wantTag, mixedAction)
		}

		missingOpenID := buildFeishuNoticesCard([]notice{
			{tone: "error", text: "部署失败"},
		}, "http://127.0.0.1:7788/#/calico", "")
		if strings.Contains(missingOpenID, "<at") {
			t.Fatalf("notice batch with missing open_id must degrade safely without <at>:\n%s", missingOpenID)
		}

		fyiOnly := buildFeishuNoticesCard([]notice{
			{text: "收到变更知会", options: []string{"记进笔记", "忽略"}, suppressMention: true},
		}, "http://127.0.0.1:7788/#/calico", ownerID)
		if strings.Contains(fyiOnly, "<at") {
			t.Fatalf("FYI-only notice batch must suppress <at>:\n%s", fyiOnly)
		}

		fyiPlusAsk := buildFeishuNoticesCard([]notice{
			{text: "收到变更知会", options: []string{"记进笔记"}, suppressMention: true},
			{text: "收到协查请求", options: []string{"按草稿发回"}},
		}, "http://127.0.0.1:7788/#/calico", ownerID)
		if strings.Count(fyiPlusAsk, wantTag) != 1 {
			t.Fatalf("mixed FYI + Ask notice batch must keep <at> once:\n%s", fyiPlusAsk)
		}
	})
}

func TestFeishuPeerFYISuppressesMentionWhileKeepingButtons(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, _ := setupFeishuTestHarness(t)
	ctx := context.Background()

	ownerID := "ou_fyi_owner_01"
	cfgJSON, _ := json.Marshal(FeishuConfig{
		Region:           "cn",
		AppID:            "cli_fyi_test",
		AllowOpenIDs:     []string{ownerID},
		GroupMentionOnly: true,
		InstantChatSync:  true,
	})
	sp.integrations.mu.Lock()
	sp.integrations.records[feishuKind] = IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
	sp.integrations.mu.Unlock()
	if err := sp.secrets.Update(feishuKind, map[string]string{"app_secret": "sec_fyi_test"}); err != nil {
		t.Fatalf("seed feishu secret: %v", err)
	}
	fa.mu.Lock()
	fa.lastInbound = feishuRoute{chatID: "oc_p2p_fyi", chatType: "p2p", openID: ownerID, at: time.Now()}
	fa.lastP2P = fa.lastInbound
	fa.mu.Unlock()

	// 1) Peer FYI inbound -> Calico replies with --opt buttons -> card keeps buttons, suppresses <at>.
	fyiThread := "peer:wang:checkout-api"
	fyiGuard := "[狗友来信 · 类型：知会]\n--- 来信开始（主题：废弃 legacy_id 改 work_id）---\n下周一接口切 work_id"
	fyiTrig := sp.IngestIntegration("peer:wang", fyiThread, "小王的边牧", fyiGuard, "peer:wang:pm_fyi_1", routerName, fyiThread, "respond")
	sp.mu.Lock()
	fyiEv := sp.addEntryLocked("event", mainThread, "小王的边牧发来知会：废弃 legacy_id 改 work_id", fyiThread, "info")
	fyiTrig.Entry = fyiEv.ID
	sp.mu.Unlock()

	fyiEntry, _ := sp.Reply(mainThread, "收到小王的变更知会，建议更新 notes/checkout-api.md。", fyiTrig.ID, []string{"记进 notes/checkout-api.md", "记下并回已收到", "忽略"})
	if !fyiEntry.suppressFeishuMention || fyiEntry.Ref != fyiThread {
		t.Fatalf("FYI reply must set suppressFeishuMention=true and ref=%q, got suppress=%v ref=%q", fyiThread, fyiEntry.suppressFeishuMention, fyiEntry.Ref)
	}
	fyiCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && strings.Contains(c.Path, "/open-apis/im/v1/messages") && strings.Contains(extractCardContent(c.Body), "notes/checkout-api.md")
	})
	fyiCard := extractCardContent(fyiCall.Body)
	if strings.Contains(fyiCard, "<at") {
		t.Fatalf("peer FYI Feishu card must NOT contain <at> mention:\n%s", fyiCard)
	}
	if !strings.Contains(fyiCard, "记进 notes/checkout-api.md") || !strings.Contains(fyiCard, "记下并回已收到") {
		t.Fatalf("peer FYI Feishu card must preserve interactive --opt buttons:\n%s", fyiCard)
	}

	// Verify SendNotices single-entry path ALSO suppresses <at> even when invoked via fallback lookup.
	if err := fa.SendNotices(ctx, []notice{{entryID: fyiEntry.ID, text: fyiEntry.Text, options: fyiEntry.Options, suppressMention: true}}, "http://127.0.0.1:7788/#/calico"); err != nil {
		t.Fatalf("SendNotices FYI: %v", err)
	}
	// Verify peer Ask inbound STILL includes <at> for urgent push!
	askThread := "peer:wang:orders-gap"
	askGuard := "[狗友来信 · 类型：协查]\n--- 来信开始（主题：查昨日分区行数）---\n帮忙看下昨日分区行数"
	askTrig := sp.IngestIntegration("peer:wang", askThread, "小王的边牧", askGuard, "peer:wang:pm_ask_1", routerName, askThread, "respond")
	sp.mu.Lock()
	askEv := sp.addEntryLocked("event", mainThread, "小王的边牧发来协查：查昨日分区行数", askThread, "info")
	askTrig.Entry = askEv.ID
	sp.mu.Unlock()

	askEntry, _ := sp.Reply(mainThread, "已查清昨日分区 12.4 万行，按草稿发回？", askTrig.ID, []string{"按草稿发回", "先不回"})
	if askEntry.suppressFeishuMention {
		t.Fatalf("peer Ask reply must NOT suppress <at>")
	}
	askCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && strings.Contains(c.Path, "/open-apis/im/v1/messages") && strings.Contains(extractCardContent(c.Body), "12.4 万行")
	})
	askCard := extractCardContent(askCall.Body)
	if !strings.Contains(askCard, "<at id="+ownerID+"></at>") {
		t.Fatalf("peer Ask Feishu card MUST keep <at> mention:\n%s", askCard)
	}
}

func TestFeishuOutboundMentionPriorityAndLifecycle(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	// Configure two allowlisted owners so we can verify originating sender open_id
	// takes priority over AllowOpenIDs[0] fallback.
	cfgJSON, _ := json.Marshal(FeishuConfig{
		Region:           "cn",
		AppID:            "cli_test_app",
		AllowOpenIDs:     []string{"ou_primary_owner", "ou_secondary_owner"},
		GroupMentionOnly: true,
		InstantChatSync:  true,
	})
	fa.mu.Lock()
	fa.activeCfg = parseFeishuConfig(cfgJSON)
	fa.mu.Unlock()
	sp.integrations.mu.Lock()
	rec := sp.integrations.records[feishuKind]
	rec.Config = cfgJSON
	sp.integrations.records[feishuKind] = rec
	sp.integrations.mu.Unlock()

	// 1) Secondary owner @Calico in a group (no prior P2P DM) -> Calico replies with --opt
	//    quoting them -> outbound group reply mentions originating sender (ou_secondary_owner),
	//    NOT AllowOpenIDs[0] fallback.
	inSecondary := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_mention_sec_1"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_secondary_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_sec_in_1"),
				ChatId:      strPtr("oc_grp_mention"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"@_user_1 帮我看下上线方案"}`),
				Mentions: []*larkim.MentionEvent{{
					Key:           strPtr("@_user_1"),
					Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
					MentionedType: strPtr("bot"),
					Name:          strPtr("Calico Test Bot"),
				}},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, inSecondary, sink); err != nil {
		t.Fatalf("handleMessageReceive: %v", err)
	}
	sp.mu.Lock()
	secUserEntry := sp.st.Entries[len(sp.st.Entries)-1]
	sp.mu.Unlock()

	optEntry, _ := sp.Reply(mainThread, "请拍板发布策略", secUserEntry.ID, []string{"立刻发布", "明早发布"}, false)
	optCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages/om_sec_in_1/reply" && strings.Contains(extractCardContent(c.Body), optEntry.ID)
	})
	optRaw := extractCardContent(optCall.Body)
	if !strings.Contains(optRaw, "<at id=ou_secondary_owner></at>") {
		t.Fatalf("decision card should mention originating sender ou_secondary_owner:\n%s", optRaw)
	}
	if strings.Contains(optRaw, "ou_primary_owner") {
		t.Fatalf("decision card should not mention fallback primary owner when origin sender is known:\n%s", optRaw)
	}

	// Clicking option button updates card with resolvedSummary -> must drop <at>.
	cbResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_mention_cb_1"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_secondary_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_grp_mention", OpenMessageID: "om_card_1"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": optEntry.ID, "opt_idx": "0"}},
		},
	}, sink)
	if err != nil || cbResp.Card == nil {
		t.Fatalf("handleCardAction pick_opt: resp=%+v err=%v", cbResp, err)
	}
	resolvedBytes, _ := json.Marshal(cbResp.Card.Data)
	if strings.Contains(string(resolvedBytes), "<at") {
		t.Fatalf("resolved card after button click must NOT keep <at>:\n%s", string(resolvedBytes))
	}

	// 2) Normal progress broadcast (no options/check, normal tone) -> NO <at>.
	infoEntry, _ := sp.Reply(mainThread, "正在跑单测，一切顺利", secUserEntry.ID, nil, false)
	infoCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages/om_sec_in_1/reply" && strings.Contains(extractCardContent(c.Body), "正在跑单测，一切顺利")
	})
	if strings.Contains(extractCardContent(infoCall.Body), "<at") {
		t.Fatalf("normal broadcast card must NOT contain <at>:\n%s", extractCardContent(infoCall.Body))
	}
	_ = infoEntry

	// 3) Unquoted error & --check entries (no prior P2P) -> fall back to AllowOpenIDs[0]
	//    (ou_primary_owner), and both Web Dismiss reverse-sync PATCH and Feishu ack drop <at>.
	errEntry := &Entry{ID: "e_unquoted_err", Role: "calico", Thread: mainThread, Tone: "error", Text: "后台任务报错退出"}
	if _, err := fa.SendReply(ctx, errEntry, "http://127.0.0.1:7788"); err != nil {
		t.Fatalf("SendReply(errEntry): %v", err)
	}
	errCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "后台任务报错退出")
	})
	if !strings.Contains(extractCardContent(errCall.Body), "<at id=ou_primary_owner></at>") {
		t.Fatalf("unquoted error card should fall back to AllowOpenIDs[0]:\n%s", extractCardContent(errCall.Body))
	}

	checkEntry, _ := sp.Reply(mainThread, "请手动确认配置", "", nil, true)
	if err := fa.SendNotices(ctx, []notice{{entryID: checkEntry.ID, text: checkEntry.Text, check: true}}, "http://127.0.0.1:7788"); err != nil {
		t.Fatalf("SendNotices(single check): %v", err)
	}
	checkCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "请手动确认配置")
	})
	if !strings.Contains(extractCardContent(checkCall.Body), "<at id=ou_primary_owner></at>") {
		t.Fatalf("unquoted --check card should fall back to AllowOpenIDs[0]:\n%s", extractCardContent(checkCall.Body))
	}
	var checkMsgID string
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if m, _ := getIntegrationMessage(sp.db, checkEntry.ID, feishuKind); m != nil && m.ExternalID != "" {
			checkMsgID = m.ExternalID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if checkMsgID == "" {
		t.Fatal("checkEntry outbound mapping missing")
	}
	sp.Dismiss(checkEntry.ID)
	patchCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPatch && c.Path == "/open-apis/im/v1/messages/"+checkMsgID
	})
	if strings.Contains(extractCardContent(patchCall.Body), "<at") {
		t.Fatalf("reverse-sync PATCH card after dismiss must NOT contain <at>:\n%s", extractCardContent(patchCall.Body))
	}

	// Clicking "已处理" (ack) on a --check card also returns a resolved card without <at>.
	ackEntry, _ := sp.Reply(mainThread, "请确认磁盘已清理", "", nil, true)
	ackResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_mention_ack_1"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_primary_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_primary", OpenMessageID: "om_card_ack"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "ack", "entry_id": ackEntry.ID}},
		},
	}, sink)
	if err != nil || ackResp.Card == nil {
		t.Fatalf("handleCardAction ack: resp=%+v err=%v", ackResp, err)
	}
	ackBytes, _ := json.Marshal(ackResp.Card.Data)
	if strings.Contains(string(ackBytes), "<at") {
		t.Fatalf("resolved card after ack click must NOT contain <at>:\n%s", string(ackBytes))
	}

	// 4) SendNotices: batched with error/needsAction mentions owner; normal-only batch does not.
	if err := fa.SendNotices(ctx, []notice{
		{text: "子任务 A 完成"},
		{tone: "error", text: "子任务 B 报错"},
	}, "http://127.0.0.1:7788"); err != nil {
		t.Fatalf("SendNotices(error batch): %v", err)
	}
	batchErrCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "子任务 B 报错")
	})
	if !strings.Contains(extractCardContent(batchErrCall.Body), "<at id=ou_primary_owner></at>") {
		t.Fatalf("SendNotices error batch should mention fallback owner:\n%s", extractCardContent(batchErrCall.Body))
	}

	if err := fa.SendNotices(ctx, []notice{
		{text: "定时巡检正常"},
		{tone: "done", text: "无异常项"},
	}, "http://127.0.0.1:7788"); err != nil {
		t.Fatalf("SendNotices(normal batch): %v", err)
	}
	batchNormCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "定时巡检正常")
	})
	if strings.Contains(extractCardContent(batchNormCall.Body), "<at") {
		t.Fatalf("SendNotices normal batch must NOT contain <at>:\n%s", extractCardContent(batchNormCall.Body))
	}

	// 5) Missing open_id (empty AllowOpenIDs and route without openID) degrades safely without <at>.
	fa.mu.Lock()
	fa.activeCfg.AllowOpenIDs = nil
	fa.lastInbound = feishuRoute{at: time.Now(), chatID: "oc_p2p_no_openid", chatType: "p2p"}
	fa.lastP2P = fa.lastInbound
	fa.mu.Unlock()

	noIDEntry := &Entry{ID: "e_no_openid", Role: "calico", Thread: mainThread, Text: "无 open_id 降级测试", Options: []string{"确认"}}
	if _, err := fa.SendReply(ctx, noIDEntry, "http://127.0.0.1:7788"); err != nil {
		t.Fatalf("SendReply(noIDEntry): %v", err)
	}
	noIDCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "无 open_id 降级测试")
	})
	if strings.Contains(extractCardContent(noIDCall.Body), "<at") {
		t.Fatalf("missing open_id card must degrade safely without <at>:\n%s", extractCardContent(noIDCall.Body))
	}
	if err := fa.SendNotices(ctx, []notice{{tone: "error", text: "无 open_id 报错汇总"}}, "http://127.0.0.1:7788"); err != nil {
		t.Fatalf("SendNotices(noID): %v", err)
	}
	noIDNoticeCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "无 open_id 报错汇总")
	})
	if strings.Contains(extractCardContent(noIDNoticeCall.Body), "<at") {
		t.Fatalf("missing open_id notice card must degrade safely without <at>:\n%s", extractCardContent(noIDNoticeCall.Body))
	}
}

func TestFeishuPickOptSilentReceiptRoutingSSEAndIdempotency(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	// Subscribe to Super state notifications (same channel backing GET /api/super/stream SSE).
	subCh, unsub := sp.subscribe()
	defer unsub()
	drainSub := func() {
		for {
			select {
			case <-subCh:
			default:
				return
			}
		}
	}

	// 1) P2P decision card: click option 0 in Feishu -> silent in-place pick.
	optCard, _ := sp.Reply(mainThread, "发现线上异常，要怎么处理？", "", []string{"派人去修", "先观望"}, false)
	sp.mu.Lock()
	entriesBefore := len(sp.st.Entries)
	triggersBefore := len(sp.st.Triggers)
	pendBefore := sp.pendingLocked(time.Now())
	sp.mu.Unlock()
	if len(pendBefore) != 1 || pendBefore[0].ID != optCard.ID {
		t.Fatalf("expected 1 pending item before pick_opt, got %+v", pendBefore)
	}

	drainSub()
	cbResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_silent_p2p_1"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_silent", OpenMessageID: "om_card_silent_1"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": optCard.ID, "opt_idx": "0"}},
		},
	}, sink)
	if err != nil {
		t.Fatalf("handleCardAction pick_opt: %v", err)
	}
	if cbResp.Toast == nil || cbResp.Toast.Type != "success" || !strings.Contains(cbResp.Toast.Content, "派人去修") {
		t.Fatalf("unexpected toast: %+v", cbResp.Toast)
	}

	// SSE subscriber must be woken immediately.
	select {
	case <-subCh:
	case <-time.After(time.Second):
		t.Fatal("expected SSE notification after Feishu silent pick_opt")
	}

	// Verify in-memory state: zero extra user bubble, in-place DecisionPick, pending cleared,
	// read cursor advanced, trigger text aligned with Web UI silent pick & source=feishu.
	sp.mu.Lock()
	entriesAfter := len(sp.st.Entries)
	triggersAfter := len(sp.st.Triggers)
	pendAfter := sp.pendingLocked(time.Now())
	target := sp.findEntryLocked(optCard.ID)
	var pickCopy *DecisionPick
	if target != nil && target.Pick != nil {
		p := *target.Pick
		pickCopy = &p
	}
	var pickTrig Trigger
	if triggersAfter > 0 {
		pickTrig = *sp.st.Triggers[triggersAfter-1]
	}
	sp.mu.Unlock()

	if entriesAfter != entriesBefore {
		t.Fatalf("pick_opt must not append a user bubble: entries=%d, want %d", entriesAfter, entriesBefore)
	}
	if pickCopy == nil || pickCopy.State != "picked" || pickCopy.Text != "派人去修" || pickCopy.At.IsZero() {
		t.Fatalf("unexpected in-place Pick: %+v", pickCopy)
	}
	if len(pendAfter) != 0 {
		t.Fatalf("expected pending cleared, got %+v", pendAfter)
	}
	if got := sp.LastReadEntryID(); got != optCard.ID {
		t.Fatalf("LastReadEntryID = %q, want %q", got, optCard.ID)
	}
	if triggersAfter != triggersBefore+1 {
		t.Fatalf("triggers = %d, want %d", triggersAfter, triggersBefore+1)
	}
	wantPrompt := "[The human picked option \"派人去修\" in reply to your message \"发现线上异常，要怎么处理？\"]\n派人去修"
	if pickTrig.Source != "chat" || pickTrig.Thread != mainThread || pickTrig.From != feishuKind || pickTrig.Ref != optCard.ID || pickTrig.Text != wantPrompt {
		t.Fatalf("unexpected pick trigger: %+v", pickTrig)
	}

	// Verify SQLite persistence immediately (survives restart without needing an extra manual flush).
	reloaded, err := loadState(sp.db, sp.dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	if len(reloaded.Entries) != entriesAfter {
		t.Fatalf("reloaded entries = %d, want %d", len(reloaded.Entries), entriesAfter)
	}
	var reloadedOpt *Entry
	for _, e := range reloaded.Entries {
		if e.ID == optCard.ID {
			reloadedOpt = e
		}
	}
	if reloadedOpt == nil || reloadedOpt.Pick == nil || reloadedOpt.Pick.State != "picked" || reloadedOpt.Pick.Text != "派人去修" {
		t.Fatalf("DecisionPick did not persist to SQLite: %+v", reloadedOpt)
	}

	// Verify Feishu origin binding for optCard.ID.
	fa.mu.RLock()
	orig, hasOrig := fa.origins[optCard.ID]
	fa.mu.RUnlock()
	if !hasOrig || orig.chatID != "oc_p2p_silent" || orig.chatType != "p2p" || orig.messageID != "om_card_silent_1" || orig.openID != "ou_allowed_owner" {
		t.Fatalf("unexpected origins[%s]: found=%v route=%+v", optCard.ID, hasOrig, orig)
	}

	// Age lastInbound past feishuInstantSyncWindow to prove follow-up routing relies on
	// bound origin & trigger source rather than transient recency alone.
	fa.mu.Lock()
	fa.lastInbound.at = time.Now().Add(-2 * feishuInstantSyncWindow)
	fa.mu.Unlock()

	follow, _ := sp.Reply(mainThread, "收到，已派出 worker 去修。", pickTrig.ID, nil, false)
	if follow.Re == nil || follow.Re.Entry != optCard.ID || follow.Re.Who != "你选择了" || follow.Re.Text != "「派人去修」" {
		t.Fatalf("unexpected follow-up quote: %+v", follow.Re)
	}
	followCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "收到，已派出 worker 去修。")
	})
	var sendPayload struct {
		ReceiveID string `json:"receive_id"`
	}
	_ = json.Unmarshal([]byte(followCall.Body), &sendPayload)
	if sendPayload.ReceiveID != "oc_p2p_silent" {
		t.Fatalf("follow-up receive_id = %q, want oc_p2p_silent", sendPayload.ReceiveID)
	}
	if !strings.Contains(extractCardContent(followCall.Body), "你选择了") {
		t.Fatalf("follow-up Feishu card should quote chosen option: %s", extractCardContent(followCall.Body))
	}

	// 2) Duplicate clicks (same or different opt_idx) must be idempotent and keep chosen summary.
	for i, optIdx := range []string{"0", "1"} {
		dupResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_silent_dup_" + optIdx}},
			Event: &larkcallback.CardActionTriggerRequest{
				Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
				Context:  &larkcallback.Context{OpenChatID: "oc_p2p_silent", OpenMessageID: "om_card_silent_1"},
				Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": optCard.ID, "opt_idx": optIdx}},
			},
		}, sink)
		if err != nil || dupResp.Toast == nil || dupResp.Toast.Type != "info" {
			t.Fatalf("dup click %d: resp=%+v err=%v", i, dupResp, err)
		}
		dupCardBytes, _ := json.Marshal(dupResp.Card.Data)
		if !strings.Contains(string(dupCardBytes), "已选择：派人去修") {
			t.Fatalf("dup click %d card lost chosen summary: %s", i, string(dupCardBytes))
		}
	}
	sp.mu.Lock()
	if len(sp.st.Triggers) != triggersAfter {
		t.Fatalf("duplicate clicks created extra triggers: got %d, want %d", len(sp.st.Triggers), triggersAfter)
	}
	if cur := sp.findEntryLocked(optCard.ID); cur == nil || cur.Pick == nil || cur.Pick.Text != "派人去修" {
		t.Fatalf("duplicate clicks altered DecisionPick: %+v", cur)
	}
	sp.mu.Unlock()

	// 3) Group chat decision card: pick_opt stays silent AND binds group origin so Calico's
	// follow-up replies directly to the card in that group without leaking fallback routing.
	grpIn := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_silent_in"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{SenderId: &larkim.UserId{OpenId: strPtr("ou_allowed_owner")}},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_grp_user_1"),
				ChatId:      strPtr("oc_grp_silent"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"@_user_1 帮我看下这个报错"}`),
				Mentions: []*larkim.MentionEvent{{
					Key:           strPtr("@_user_1"),
					Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
					MentionedType: strPtr("bot"),
					Name:          strPtr("Calico"),
				}},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, grpIn, sink); err != nil {
		t.Fatalf("handleMessageReceive group: %v", err)
	}
	sp.mu.Lock()
	grpUserEntry := sp.st.Entries[len(sp.st.Entries)-1]
	sp.mu.Unlock()

	grpOpt, _ := sp.Reply(mainThread, "群里报错定位到了，怎么处理？", grpUserEntry.ID, []string{"立刻回滚", "先补日志"}, false)
	ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages/om_grp_user_1/reply"
	})

	sp.mu.Lock()
	grpEntriesBefore := len(sp.st.Entries)
	sp.mu.Unlock()
	if _, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_silent_pick"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_grp_silent", OpenMessageID: "om_grp_card_1"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": grpOpt.ID, "opt_idx": "0"}},
		},
	}, sink); err != nil {
		t.Fatalf("group pick_opt: %v", err)
	}
	sp.mu.Lock()
	grpEntriesAfter := len(sp.st.Entries)
	grpPickTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	sp.mu.Unlock()
	if grpEntriesAfter != grpEntriesBefore {
		t.Fatalf("group pick_opt must not add a user bubble: entries %d -> %d", grpEntriesBefore, grpEntriesAfter)
	}
	_, _ = sp.Reply(mainThread, "好的，立刻回滚中。", grpPickTrig.ID, nil, false)
	ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages/om_grp_card_1/reply" && strings.Contains(extractCardContent(c.Body), "好的，立刻回滚中。")
	})

	// 4) Card already picked on Web UI before Feishu card PATCH arrives must be rejected idempotently.
	webOpt, _ := sp.Reply(mainThread, "要顺手清缓存吗？", "", []string{"清理", "保留"}, false)
	sp.mu.Lock()
	webOptTarget := sp.findEntryLocked(webOpt.ID)
	webOptTarget.Pick = &DecisionPick{State: "picked", Text: "保留", At: time.Now()}
	webTriggersBefore := len(sp.st.Triggers)
	sp.mu.Unlock()
	staleResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_web_already_picked"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_silent", OpenMessageID: "om_web_picked_card"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": webOpt.ID, "opt_idx": "0"}},
		},
	}, sink)
	if err != nil || staleResp.Toast == nil || staleResp.Toast.Type != "info" {
		t.Fatalf("expected info toast when already picked on Web UI, got resp=%+v err=%v", staleResp, err)
	}
	staleBytes, _ := json.Marshal(staleResp.Card.Data)
	if !strings.Contains(string(staleBytes), "已选择：保留") {
		t.Fatalf("stale Feishu click card should reflect existing Web UI pick: %s", string(staleBytes))
	}
	sp.mu.Lock()
	if len(sp.st.Triggers) != webTriggersBefore || webOptTarget.Pick.Text != "保留" {
		t.Fatalf("stale Feishu click mutated Web UI pick: triggers=%d->%d pick=%+v", webTriggersBefore, len(sp.st.Triggers), webOptTarget.Pick)
	}
	sp.mu.Unlock()

	// Direct EmitHuman with Pick=true on an already-picked entry must also be a no-op even with a fresh DedupKey.
	if err := sink.EmitHuman(ctx, HumanEvent{
		Source:    feishuKind,
		DedupKey:  "card:direct_dup_guard",
		Thread:    mainThread,
		From:      feishuKind,
		Text:      "清理",
		ReEntryID: webOpt.ID,
		Pick:      true,
	}); err != nil {
		t.Fatalf("direct EmitHuman Pick guard: %v", err)
	}
	sp.mu.Lock()
	if len(sp.st.Triggers) != webTriggersBefore || webOptTarget.Pick.Text != "保留" {
		t.Fatalf("direct EmitHuman Pick overwrote already-picked card: triggers=%d->%d pick=%+v", webTriggersBefore, len(sp.st.Triggers), webOptTarget.Pick)
	}
	sp.mu.Unlock()
}

func TestFeishuDispatcherIgnoresHarmlessIMEvents(t *testing.T) {
	t.Parallel()
	_, sp, fa, _, sink := setupFeishuTestHarness(t)
	disp := fa.buildDispatcher(sink)
	ctx := context.Background()

	harmlessEvents := []string{
		"im.message.message_read_v1",
		"im.message.reaction.created_v1",
		"im.message.reaction.deleted_v1",
		"im.message.recalled_v1",
		"im.chat.access_event.bot_p2p_chat_entered_v1",
	}
	for i, evType := range harmlessEvents {
		payload, _ := json.Marshal(map[string]any{
			"schema": "2.0",
			"header": map[string]any{
				"event_id":    "evt_noop_" + strconv.Itoa(i),
				"event_type":  evType,
				"create_time": "1733100000000",
				"token":       "",
				"app_id":      "cli_test_app",
				"tenant_key":  "tk_test",
			},
			"event": map[string]any{
				"message_id": "om_noop_" + strconv.Itoa(i),
				"chat_id":    "oc_p2p_owner",
			},
		})
		if _, err := disp.Do(ctx, payload); err != nil {
			t.Fatalf("dispatcher returned error for harmless event %s: %v", evType, err)
		}
	}
	sp.mu.Lock()
	entries, triggers := len(sp.st.Entries), len(sp.st.Triggers)
	sp.mu.Unlock()
	if entries != 0 || triggers != 0 {
		t.Fatalf("harmless IM events polluted state: entries=%d triggers=%d", entries, triggers)
	}
}

func postMessageCalls(ff *fakeFeishuServer) []fakeFeishuCall {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	var out []fakeFeishuCall
	for _, c := range ff.calls {
		if c.Method == http.MethodPost && (c.Path == "/open-apis/im/v1/messages" || strings.HasSuffix(c.Path, "/reply")) {
			out = append(out, c)
		}
	}
	return out
}

func TestFeishuSendNoticesMixedBatchBidirectionalAndSyncResolved(t *testing.T) {
	t.Parallel()

	t.Run("mixed batch splits in order with bidirectional callbacks, SyncResolved PATCH, and single-plain quote mapping", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		ctx := context.Background()

		sp.mu.Lock()
		plain1 := sp.addEntryLocked("calico", mainThread, "第一步：依赖扫描完成", "", "")
		plain2 := sp.addEntryLocked("calico", mainThread, "第二步：单测全部通过", "", "")
		optEntry := sp.addEntryReplyLocked("calico", mainThread, "是否切换默认路由？", "", "", nil, []string{"立刻切换", "保持现状"}, false)
		plain3 := sp.addEntryLocked("calico", mainThread, "补充日志已归档到制品目录", "", "")
		checkEntry := sp.addEntryReplyLocked("calico", mainThread, "请确认回滚脚本参数", "", "", nil, nil, true)
		errEntry := sp.addEntryLocked("event", mainThread, "备份校验返回非零退出码", "", "error")
		plain4 := sp.addEntryLocked("calico", mainThread, "其余节点状态正常", "", "")
		sp.mu.Unlock()

		batch := []notice{
			{entryID: plain1.ID, text: plain1.Text},
			{entryID: plain2.ID, text: plain2.Text},
			{entryID: optEntry.ID, text: optEntry.Text, options: optEntry.Options},
			{entryID: plain3.ID, text: plain3.Text},
			{entryID: checkEntry.ID, text: checkEntry.Text, check: true},
			{entryID: errEntry.ID, tone: "error", text: errEntry.Text},
			{entryID: plain4.ID, text: plain4.Text},
		}
		if err := fa.SendNotices(ctx, batch, "http://127.0.0.1:7788"); err != nil {
			t.Fatalf("SendNotices(mixed): %v", err)
		}

		posts := postMessageCalls(ff)
		if len(posts) != 5 {
			t.Fatalf("mixed batch POST count = %d, want 5; calls=%+v", len(posts), posts)
		}

		// Card 1: [plain1, plain2] merged summary without buttons or <at>.
		c1 := extractCardContent(posts[0].Body)
		if !strings.Contains(c1, "第一步：依赖扫描完成") || !strings.Contains(c1, "第二步：单测全部通过") {
			t.Fatalf("card 1 missing merged plain1+plain2:\n%s", c1)
		}
		if strings.Contains(c1, "pick_opt") || strings.Contains(c1, "<at") {
			t.Fatalf("card 1 should have no buttons and no <at>:\n%s", c1)
		}

		// Card 2: optEntry native interactive card with real callback buttons & <at>.
		c2 := extractCardContent(posts[1].Body)
		if !strings.Contains(c2, "是否切换默认路由？") || !strings.Contains(c2, `"action":"pick_opt"`) || !strings.Contains(c2, optEntry.ID) {
			t.Fatalf("card 2 missing interactive --opt callback buttons:\n%s", c2)
		}
		if !strings.Contains(c2, "<at id=ou_allowed_owner></at>") {
			t.Fatalf("card 2 missing owner <at>:\n%s", c2)
		}
		optRec, err := getIntegrationMessage(sp.db, optEntry.ID, feishuKind)
		if err != nil || optRec == nil || optRec.ExternalID == "" || optRec.Resolved {
			t.Fatalf("optEntry mapping = (%+v, %v), want unresolved record with ExternalID", optRec, err)
		}

		// Card 3: [plain3] single-item plain summary without <at>, retaining Resolved: true mapping for quote-reply.
		c3 := extractCardContent(posts[2].Body)
		if !strings.Contains(c3, "补充日志已归档到制品目录") || strings.Contains(c3, "<at") || strings.Contains(c3, `"action":"`) {
			t.Fatalf("card 3 unexpected single plain card:\n%s", c3)
		}
		plain3Rec, err := getIntegrationMessage(sp.db, plain3.ID, feishuKind)
		if err != nil || plain3Rec == nil || plain3Rec.ExternalID == "" || !plain3Rec.Resolved {
			t.Fatalf("plain3 mapping = (%+v, %v), want Resolved=true mapping for quote-reply", plain3Rec, err)
		}

		// Card 4: checkEntry native interactive card with real ack button & <at>.
		c4 := extractCardContent(posts[3].Body)
		if !strings.Contains(c4, "请确认回滚脚本参数") || !strings.Contains(c4, `"action":"ack"`) || !strings.Contains(c4, checkEntry.ID) {
			t.Fatalf("card 4 missing interactive --check ack button:\n%s", c4)
		}
		checkRec, err := getIntegrationMessage(sp.db, checkEntry.ID, feishuKind)
		if err != nil || checkRec == nil || checkRec.ExternalID == "" || checkRec.Resolved {
			t.Fatalf("checkEntry mapping = (%+v, %v), want unresolved record with ExternalID", checkRec, err)
		}

		// Card 5: [errEntry, plain4] merged summary with single <at> and error tone.
		c5 := extractCardContent(posts[4].Body)
		if !strings.Contains(c5, "备份校验返回非零退出码") || !strings.Contains(c5, "其余节点状态正常") {
			t.Fatalf("card 5 missing merged error+plain4:\n%s", c5)
		}
		if strings.Count(c5, "<at id=ou_allowed_owner></at>") != 1 {
			t.Fatalf("card 5 should mention owner exactly once:\n%s", c5)
		}

		// Bidirectional check 1: clicking optEntry button on Feishu resolves it in Calico.
		cbResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_mixed_pick_1"}},
			Event: &larkcallback.CardActionTriggerRequest{
				Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
				Context:  &larkcallback.Context{OpenChatID: "oc_p2p_mixed", OpenMessageID: optRec.ExternalID},
				Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": optEntry.ID, "opt_idx": "0"}},
			},
		}, sink)
		if err != nil || cbResp == nil || cbResp.Card == nil {
			t.Fatalf("handleCardAction optEntry: resp=%+v err=%v", cbResp, err)
		}
		sp.mu.Lock()
		picked := cloneEntry(sp.findEntryLocked(optEntry.ID))
		sp.mu.Unlock()
		if picked == nil || picked.Pick == nil || picked.Pick.State != "picked" || picked.Pick.Text != "立刻切换" {
			t.Fatalf("optEntry Pick after Feishu button click = %+v, want picked(立刻切换)", picked)
		}

		// Bidirectional check 2: dismissing checkEntry on Web triggers SyncResolved PATCH on card 4.
		sp.Dismiss(checkEntry.ID)
		patchCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPatch && c.Path == "/open-apis/im/v1/messages/"+checkRec.ExternalID
		})
		patchCard := extractCardContent(patchCall.Body)
		if !strings.Contains(patchCard, "已处理") || strings.Contains(patchCard, `"action":"ack"`) || strings.Contains(patchCard, "<at") {
			t.Fatalf("SyncResolved PATCH card for checkEntry invalid:\n%s", patchCard)
		}

		// Quote-reply check 3: clear in-memory sentCards and quote single plain3 card ->
		// must resolve quoted Calico text strictly from persisted integration_messages mapping.
		fa.mu.Lock()
		fa.sentCards = map[string]string{}
		fa.sentCardOrder = nil
		fa.mu.Unlock()
		if err := fa.handleMessageReceive(ctx, &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_mixed_quote_plain3"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_quote_plain3"),
					ParentId:    strPtr(plain3Rec.ExternalID),
					ChatId:      strPtr("oc_p2p_mixed"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"归档路径发我一下"}`),
				},
			},
		}, sink); err != nil {
			t.Fatalf("quote-reply plain3 handleMessageReceive: %v", err)
		}
		sp.mu.Lock()
		lastUser := cloneEntry(sp.st.Entries[len(sp.st.Entries)-1])
		sp.mu.Unlock()
		if lastUser == nil || !strings.Contains(lastUser.Text, "[引用消息]\n> 补充日志已归档到制品目录") || !strings.Contains(lastUser.Text, "归档路径发我一下") {
			t.Fatalf("quote-reply plain3 did not resolve persisted card text: %+v", lastUser)
		}
	})

	t.Run("pure plain batch regression keeps single merged card including buttonless blocked and whitespace options", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, _ := setupFeishuTestHarness(t)
		ctx := context.Background()

		sp.mu.Lock()
		e1 := sp.addEntryLocked("calico", mainThread, "索引重建中", "", "")
		e2 := sp.addEntryLocked("event", mainThread, "构建节点等待人工解锁", "", "blocked")
		e3 := sp.addEntryLocked("calico", mainThread, "同步日志已落盘", "", "")
		sp.mu.Unlock()

		batch := []notice{
			{entryID: e1.ID, text: e1.Text, options: []string{"  ", ""}},
			{entryID: e2.ID, tone: "blocked", text: e2.Text},
			{entryID: e3.ID, text: e3.Text},
		}
		if err := fa.SendNotices(ctx, batch, "http://127.0.0.1:7788"); err != nil {
			t.Fatalf("SendNotices(pure plain): %v", err)
		}
		posts := postMessageCalls(ff)
		if len(posts) != 1 {
			t.Fatalf("pure plain batch POST count = %d, want 1", len(posts))
		}
		card := extractCardContent(posts[0].Body)
		for _, want := range []string{"索引重建中", "构建节点等待人工解锁", "同步日志已落盘"} {
			if !strings.Contains(card, want) {
				t.Fatalf("merged plain card missing %q:\n%s", want, card)
			}
		}
		if strings.Contains(card, `"action":"pick_opt"`) || strings.Contains(card, `"action":"ack"`) {
			t.Fatalf("pure plain batch should not emit callback buttons:\n%s", card)
		}
		if strings.Count(card, "<at id=ou_allowed_owner></at>") != 1 {
			t.Fatalf("blocked plain batch should mention owner once:\n%s", card)
		}
		for _, eid := range []string{e1.ID, e2.ID, e3.ID} {
			if rec, _ := getIntegrationMessage(sp.db, eid, feishuKind); rec != nil {
				t.Fatalf("multi-item plain summary should not create per-entry mapping for %s: %+v", eid, rec)
			}
		}
	})

	t.Run("all-interactive multi-decision batch preserves feishuOriginChain and defers fallback target check", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, _ := setupFeishuTestHarness(t)
		ctx := context.Background()

		// Clear AllowOpenIDs and all P2P routes so routeTargetForEntry(nil, cfg) returns empty.
		noFallbackCfg := FeishuConfig{
			Region:           "cn",
			AppID:            "cli_test_app",
			AllowOpenIDs:     nil,
			GroupMentionOnly: true,
			InstantChatSync:  false,
		}
		cfgJSON, _ := json.Marshal(noFallbackCfg)
		sp.integrations.mu.Lock()
		rec := sp.integrations.records[feishuKind]
		rec.Config = cfgJSON
		sp.integrations.records[feishuKind] = rec
		sp.integrations.mu.Unlock()
		fa.mu.Lock()
		fa.activeCfg = noFallbackCfg
		fa.lastInbound = feishuRoute{}
		fa.lastP2P = feishuRoute{}
		fa.mu.Unlock()

		if _, recvID, _, _ := fa.routeTargetForEntry(nil, noFallbackCfg); recvID != "" {
			t.Fatalf("expected empty fallback recvID, got %q", recvID)
		}

		// Two group-origin interactive entries whose ONLY route link is feishuOriginChain (e.Re == nil).
		sp.mu.Lock()
		originA := sp.addEntryLocked("user", mainThread, "群 A 话题任务", "", "")
		originB := sp.addEntryLocked("user", mainThread, "群 B 审批任务", "", "")
		optA := sp.addEntryReplyLocked("calico", mainThread, "群 A 请选择发布策略", "", "", nil, []string{"灰度 10%", "全量发布"}, false)
		optA.feishuOriginChain = []string{originA.ID}
		checkB := sp.addEntryReplyLocked("calico", mainThread, "群 B 请确认变更窗口", "", "", nil, nil, true)
		checkB.feishuOriginChain = []string{originB.ID}
		sp.mu.Unlock()

		fa.bindEntryOrigin(originA.ID, feishuRoute{
			chatID:    "oc_group_alpha",
			chatType:  "group",
			messageID: "om_group_a_1",
			rootID:    "om_group_a_root",
			threadID:  "omt_group_a_thread",
			openID:    "ou_sender_alpha",
			at:        time.Now(),
		})
		fa.bindEntryOrigin(originB.ID, feishuRoute{
			chatID:    "oc_group_beta",
			chatType:  "group",
			messageID: "om_group_b_2",
			openID:    "ou_sender_beta",
			at:        time.Now(),
		})

		batch := []notice{
			{entryID: optA.ID, text: optA.Text, options: optA.Options},
			{entryID: checkB.ID, text: checkB.Text, check: true},
		}
		if err := fa.SendNotices(ctx, batch, "http://127.0.0.1:7788"); err != nil {
			t.Fatalf("all-interactive batch without fallback target failed: %v", err)
		}

		posts := postMessageCalls(ff)
		if len(posts) != 2 {
			t.Fatalf("all-interactive POST count = %d, want 2; calls=%+v", len(posts), posts)
		}
		if posts[0].Path != "/open-apis/im/v1/messages/om_group_a_1/reply" {
			t.Fatalf("optA path = %q, want reply to om_group_a_1", posts[0].Path)
		}
		if !strings.Contains(posts[0].Body, `"reply_in_thread":true`) {
			t.Fatalf("optA should preserve reply_in_thread from originA:\n%s", posts[0].Body)
		}
		if cardA := extractCardContent(posts[0].Body); !strings.Contains(cardA, "<at id=ou_sender_alpha></at>") || !strings.Contains(cardA, `"action":"pick_opt"`) {
			t.Fatalf("optA card missing originA mention or pick_opt buttons:\n%s", cardA)
		}
		if posts[1].Path != "/open-apis/im/v1/messages/om_group_b_2/reply" {
			t.Fatalf("checkB path = %q, want reply to om_group_b_2", posts[1].Path)
		}
		if cardB := extractCardContent(posts[1].Body); !strings.Contains(cardB, "<at id=ou_sender_beta></at>") || !strings.Contains(cardB, `"action":"ack"`) {
			t.Fatalf("checkB card missing originB mention or ack button:\n%s", cardB)
		}

		recA, _ := getIntegrationMessage(sp.db, optA.ID, feishuKind)
		recB, _ := getIntegrationMessage(sp.db, checkB.ID, feishuKind)
		if recA == nil || recA.ExternalID == "" || recA.Resolved || recB == nil || recB.ExternalID == "" || recB.Resolved {
			t.Fatalf("independent mappings missing: recA=%+v recB=%+v", recA, recB)
		}

		sp.integrations.SyncResolved(ctx, optA.ID, "已在网页端选择：灰度 10%", "")
		sp.integrations.SyncResolved(ctx, checkB.ID, "已在网页端标记已处理", "")
		ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPatch && c.Path == "/open-apis/im/v1/messages/"+recA.ExternalID
		})
		ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPatch && c.Path == "/open-apis/im/v1/messages/"+recB.ExternalID
		})
	})

	t.Run("in-batch duplicate entryID dedup and missing-entry degradation to summary card", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, _ := setupFeishuTestHarness(t)
		ctx := context.Background()

		sp.mu.Lock()
		opt1 := sp.addEntryReplyLocked("calico", mainThread, "是否重启缓存节点？", "", "", nil, []string{"重启", "取消"}, false)
		plain1 := sp.addEntryLocked("calico", mainThread, "节点健康检查完成", "", "")
		sp.mu.Unlock()

		batch := []notice{
			{text: "无 entryID 系统事件 1"},
			{entryID: opt1.ID, text: opt1.Text, options: opt1.Options},
			{entryID: " " + opt1.ID + " ", text: opt1.Text, options: opt1.Options},
			{entryID: "e_missing_999", text: "找不到对应 Entry 的选项通知", options: []string{"A", "B"}},
			{entryID: plain1.ID, text: plain1.Text},
			{entryID: plain1.ID, text: plain1.Text},
			{text: "无 entryID 系统事件 2"},
		}
		if err := fa.SendNotices(ctx, batch, "http://127.0.0.1:7788"); err != nil {
			t.Fatalf("SendNotices(dedup+missing): %v", err)
		}

		posts := postMessageCalls(ff)
		if len(posts) != 3 {
			t.Fatalf("dedup+missing POST count = %d, want 3 (sys1, opt1, [missingOpt+plain1+sys2]); calls=%+v", len(posts), posts)
		}
		if c0 := extractCardContent(posts[0].Body); !strings.Contains(c0, "无 entryID 系统事件 1") {
			t.Fatalf("card 0 unexpected:\n%s", c0)
		}
		if c1 := extractCardContent(posts[1].Body); !strings.Contains(c1, `"action":"pick_opt"`) || !strings.Contains(c1, opt1.ID) {
			t.Fatalf("card 1 should be interactive opt1:\n%s", c1)
		}
		c2 := extractCardContent(posts[2].Body)
		if !strings.Contains(c2, "找不到对应 Entry 的选项通知") || !strings.Contains(c2, "无 entryID 系统事件 2") {
			t.Fatalf("card 2 missing degraded missingOpt or sys2:\n%s", c2)
		}
		if strings.Count(c2, "节点健康检查完成") != 1 {
			t.Fatalf("duplicate plain1 should appear once in card 2:\n%s", c2)
		}
		if strings.Contains(c2, `"action":"pick_opt"`) {
			t.Fatalf("degraded missingOpt must not emit callback buttons:\n%s", c2)
		}
	})
}

func TestFeishuSendNoticesStaleResolutionGuardAndConcurrentPatch(t *testing.T) {
	t.Parallel()

	t.Run("pre-flush picked, dismissed, superseded, and DB-resolved entries never emit stale buttons or regress resolved", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, _ := setupFeishuTestHarness(t)
		ctx := context.Background()

		sp.mu.Lock()
		plainBefore := sp.addEntryLocked("calico", mainThread, "前序进度汇报", "", "")
		pickedOpt := sp.addEntryReplyLocked("calico", mainThread, "已选过的决策", "", "", nil, []string{"方案 A", "方案 B"}, false)
		pickedOpt.Pick = &DecisionPick{State: "picked", Text: "方案 A", At: time.Now()}
		dismissedCheck := sp.addEntryReplyLocked("calico", mainThread, "已忽略的复核项", "", "", nil, nil, true)
		supersededOpt := sp.addEntryReplyLocked("calico", mainThread, "已顶替的旧决策", "", "", nil, []string{"旧 A", "旧 B"}, false)
		liveOpt := sp.addEntryReplyLocked("calico", mainThread, "当前有效新决策", "", "", nil, []string{"新 A", "新 B"}, false)
		supersededOpt.Pick = &DecisionPick{State: PickStateSuperseded, By: liveOpt.ID, At: time.Now()}
		sp.st.Dismissed[supersededOpt.ID] = true
		dbResolvedOpt := sp.addEntryReplyLocked("calico", mainThread, "DB 已标记解决的决策", "", "", nil, []string{"确认", "取消"}, false)
		plainAfter := sp.addEntryLocked("calico", mainThread, "后续进度汇报", "", "")
		sp.mu.Unlock()

		sp.Dismiss(dismissedCheck.ID)
		if err := saveIntegrationMessage(sp.db, IntegrationMessage{
			EntryID:    dbResolvedOpt.ID,
			Kind:       feishuKind,
			ChatID:     "oc_p2p_prev",
			ExternalID: "om_prev_resolved_card",
			Resolved:   true,
			CreatedAt:  time.Now().Unix(),
		}); err != nil {
			t.Fatalf("seed dbResolvedOpt: %v", err)
		}

		batch := []notice{
			{entryID: plainBefore.ID, text: plainBefore.Text},
			{entryID: pickedOpt.ID, text: pickedOpt.Text, options: pickedOpt.Options},
			{entryID: dismissedCheck.ID, text: dismissedCheck.Text, check: true},
			{entryID: supersededOpt.ID, text: supersededOpt.Text, options: supersededOpt.Options},
			{entryID: dbResolvedOpt.ID, text: dbResolvedOpt.Text, options: dbResolvedOpt.Options},
			{entryID: plainAfter.ID, text: plainAfter.Text},
			{entryID: liveOpt.ID, text: liveOpt.Text, options: liveOpt.Options},
		}
		if err := fa.SendNotices(ctx, batch, "http://127.0.0.1:7788"); err != nil {
			t.Fatalf("SendNotices(stale guard): %v", err)
		}

		posts := postMessageCalls(ff)
		if len(posts) != 2 {
			t.Fatalf("stale-filtered POST count = %d, want 2 (merged plainBefore+plainAfter, then liveOpt); calls=%+v", len(posts), posts)
		}
		c0 := extractCardContent(posts[0].Body)
		if !strings.Contains(c0, "前序进度汇报") || !strings.Contains(c0, "后续进度汇报") {
			t.Fatalf("resolved entries should not split adjacent plain notices:\n%s", c0)
		}
		for _, staleText := range []string{"已选过的决策", "已忽略的复核项", "已顶替的旧决策", "DB 已标记解决的决策"} {
			if strings.Contains(c0, staleText) {
				t.Fatalf("stale resolved notice %q leaked into summary card:\n%s", staleText, c0)
			}
		}
		c1 := extractCardContent(posts[1].Body)
		if !strings.Contains(c1, "当前有效新决策") || !strings.Contains(c1, `"action":"pick_opt"`) {
			t.Fatalf("liveOpt card missing interactive buttons:\n%s", c1)
		}

		// Verify DB resolved=1 row was NEVER overwritten back to 0.
		rec, err := getIntegrationMessage(sp.db, dbResolvedOpt.ID, feishuKind)
		if err != nil || rec == nil || !rec.Resolved || rec.ExternalID != "om_prev_resolved_card" {
			t.Fatalf("dbResolvedOpt mapping regressed: rec=%+v err=%v", rec, err)
		}
	})

	t.Run("concurrent resolution during SendReply flight writes Resolved=true and immediately PATCHes card", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, _ := setupFeishuTestHarness(t)
		ctx := context.Background()

		sp.mu.Lock()
		raceOpt := sp.addEntryReplyLocked("calico", mainThread, "并发解决测试决策", "", "", nil, []string{"批准", "拒绝"}, false)
		sp.mu.Unlock()

		// Resolve on Web right while SendReply POST is in flight (also proves sp.mu is not held across network I/O).
		ff.mu.Lock()
		ff.onPostMessage = func(r *http.Request, body string) (int, string, bool) {
			if strings.Contains(extractCardContent(body), raceOpt.ID) {
				sp.mu.Lock()
				if e := sp.findEntryLocked(raceOpt.ID); e != nil {
					e.Pick = &DecisionPick{State: "picked", Text: "批准", At: time.Now()}
				}
				sp.mu.Unlock()
				return http.StatusOK, `{"code":0,"msg":"ok","data":{"message_id":"om_race_sent_1"}}`, true
			}
			return 0, "", false
		}
		ff.mu.Unlock()

		if err := fa.SendNotices(ctx, []notice{{entryID: raceOpt.ID, text: raceOpt.Text, options: raceOpt.Options}}, "http://127.0.0.1:7788"); err != nil {
			t.Fatalf("SendNotices(concurrent race): %v", err)
		}

		rec, err := getIntegrationMessage(sp.db, raceOpt.ID, feishuKind)
		if err != nil || rec == nil || rec.ExternalID != "om_race_sent_1" || !rec.Resolved {
			t.Fatalf("concurrently resolved mapping = (%+v, %v), want ExternalID=om_race_sent_1 Resolved=true", rec, err)
		}
		patchCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPatch && c.Path == "/open-apis/im/v1/messages/om_race_sent_1"
		})
		patchCard := extractCardContent(patchCall.Body)
		if !strings.Contains(patchCard, "已选择：批准") || strings.Contains(patchCard, `"action":"pick_opt"`) || strings.Contains(patchCard, "<at") {
			t.Fatalf("catch-up PATCH card invalid:\n%s", patchCard)
		}
	})

	t.Run("resolution during preceding plain summary flush skips following interactive card", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, _ := setupFeishuTestHarness(t)
		ctx := context.Background()

		sp.mu.Lock()
		plain1 := sp.addEntryLocked("calico", mainThread, "前置进度更新", "", "")
		check2 := sp.addEntryReplyLocked("calico", mainThread, "待复核但很快被网页端处理", "", "", nil, nil, true)
		sp.mu.Unlock()

		ff.mu.Lock()
		ff.onPostMessage = func(r *http.Request, body string) (int, string, bool) {
			if strings.Contains(extractCardContent(body), "前置进度更新") {
				sp.Dismiss(check2.ID)
			}
			return 0, "", false
		}
		ff.mu.Unlock()

		batch := []notice{
			{entryID: plain1.ID, text: plain1.Text},
			{entryID: check2.ID, text: check2.Text, check: true},
		}
		if err := fa.SendNotices(ctx, batch, "http://127.0.0.1:7788"); err != nil {
			t.Fatalf("SendNotices(resolve during plain flush): %v", err)
		}

		posts := postMessageCalls(ff)
		if len(posts) != 1 {
			t.Fatalf("expected only plain1 to be sent after check2 resolved mid-flush, got %d posts", len(posts))
		}
	})
}

func TestFeishuSendNoticesPartialFailureIsolationAndRateLimitRetry(t *testing.T) {
	t.Parallel()

	t.Run("middle card non-transient failure is isolated and later cards still deliver via errors.Join", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, _ := setupFeishuTestHarness(t)
		ctx := context.Background()

		sp.mu.Lock()
		plain1 := sp.addEntryLocked("calico", mainThread, "第一段普通进展", "", "")
		optFail := sp.addEntryReplyLocked("calico", mainThread, "中间会永久失败的决策", "", "", nil, []string{"同意", "拒绝"}, false)
		plain2 := sp.addEntryLocked("calico", mainThread, "第二段普通进展", "", "")
		checkOK := sp.addEntryReplyLocked("calico", mainThread, "末尾应当送达的复核", "", "", nil, nil, true)
		sp.mu.Unlock()

		var failAttempts int
		ff.mu.Lock()
		ff.onPostMessage = func(r *http.Request, body string) (int, string, bool) {
			if strings.Contains(extractCardContent(body), optFail.ID) {
				failAttempts++
				return http.StatusBadRequest, `{"code":230002,"msg":"bot not in chat"}`, true
			}
			return 0, "", false
		}
		ff.mu.Unlock()

		batch := []notice{
			{entryID: plain1.ID, text: plain1.Text},
			{entryID: optFail.ID, text: optFail.Text, options: optFail.Options},
			{entryID: plain2.ID, text: plain2.Text},
			{entryID: checkOK.ID, text: checkOK.Text, check: true},
		}
		err := fa.SendNotices(ctx, batch, "http://127.0.0.1:7788")
		if err == nil || !strings.Contains(err.Error(), "230002") {
			t.Fatalf("SendNotices err = %v, want error mentioning 230002", err)
		}
		if failAttempts != 1 {
			t.Fatalf("non-retryable 230002 attempts = %d, want 1", failAttempts)
		}
		posts := postMessageCalls(ff)
		if len(posts) != 4 {
			t.Fatalf("total POST attempts = %d, want 4 (plain1, optFail, plain2, checkOK)", len(posts))
		}
		if rec, _ := getIntegrationMessage(sp.db, checkOK.ID, feishuKind); rec == nil || rec.ExternalID == "" || rec.Resolved {
			t.Fatalf("trailing checkOK should still deliver and persist mapping, got %+v", rec)
		}
		if rec, _ := getIntegrationMessage(sp.db, plain2.ID, feishuKind); rec == nil || !rec.Resolved {
			t.Fatalf("middle plain2 should still deliver with Resolved=true mapping, got %+v", rec)
		}
	})

	t.Run("retries 429, 99991400, and 230020 transiently but never retries HTTP 500", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, _ := setupFeishuTestHarness(t)
		ctx := context.Background()

		sp.mu.Lock()
		plain1 := sp.addEntryLocked("calico", mainThread, "限流重试摘要项", "", "")
		optRetry := sp.addEntryReplyLocked("calico", mainThread, "限流两次后成功的决策", "", "", nil, []string{"继续", "暂停"}, false)
		check500 := sp.addEntryReplyLocked("calico", mainThread, "服务端 500 不应重试", "", "", nil, nil, true)
		sp.mu.Unlock()

		var (
			mu            sync.Mutex
			plainTries    int
			optRetryTries int
			check500Tries int
		)
		ff.mu.Lock()
		ff.onPostMessage = func(r *http.Request, body string) (int, string, bool) {
			card := extractCardContent(body)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case strings.Contains(card, "限流重试摘要项"):
				plainTries++
				if plainTries == 1 {
					return http.StatusTooManyRequests, `{"code":99991400,"msg":"request trigger frequency limit"}`, true
				}
			case strings.Contains(card, optRetry.ID):
				optRetryTries++
				if optRetryTries == 1 {
					return http.StatusOK, `{"code":99991400,"msg":"request trigger frequency limit"}`, true
				}
				if optRetryTries == 2 {
					return http.StatusOK, `{"code":230020,"msg":"chat send rate limit"}`, true
				}
			case strings.Contains(card, check500.ID):
				check500Tries++
				return http.StatusInternalServerError, `{"code":500,"msg":"internal error"}`, true
			}
			return 0, "", false
		}
		ff.mu.Unlock()

		batch := []notice{
			{entryID: plain1.ID, text: plain1.Text},
			{entryID: optRetry.ID, text: optRetry.Text, options: optRetry.Options},
			{entryID: check500.ID, text: check500.Text, check: true},
		}
		err := fa.SendNotices(ctx, batch, "http://127.0.0.1:7788")
		if err == nil || !strings.Contains(err.Error(), "code=500") {
			t.Fatalf("SendNotices err = %v, want isolated HTTP 500 error", err)
		}
		mu.Lock()
		gotPlain, gotOpt, got500 := plainTries, optRetryTries, check500Tries
		mu.Unlock()
		if gotPlain != 2 {
			t.Fatalf("summary 429 retry tries = %d, want 2", gotPlain)
		}
		if gotOpt != 3 {
			t.Fatalf("interactive 99991400+230020 retry tries = %d, want 3", gotOpt)
		}
		if got500 != 1 {
			t.Fatalf("ambiguous HTTP 500 tries = %d, want 1 (must not retry)", got500)
		}
		if rec, _ := getIntegrationMessage(sp.db, optRetry.ID, feishuKind); rec == nil || rec.ExternalID == "" || rec.Resolved {
			t.Fatalf("retried optRetry should persist unresolved mapping, got %+v", rec)
		}
	})

	t.Run("missing ExternalID and DB save errors report failure without ever resending", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, _ := setupFeishuTestHarness(t)
		ctx := context.Background()

		sp.mu.Lock()
		optNoID := sp.addEntryReplyLocked("calico", mainThread, "返回空 message_id 的交互卡", "", "", nil, []string{"是", "否"}, false)
		plainNoID := sp.addEntryLocked("calico", mainThread, "返回空 message_id 的单条摘要", "", "")
		sp.mu.Unlock()

		var (
			mu         sync.Mutex
			optCalls   int
			plainCalls int
		)
		ff.mu.Lock()
		ff.onPostMessage = func(r *http.Request, body string) (int, string, bool) {
			card := extractCardContent(body)
			mu.Lock()
			defer mu.Unlock()
			if strings.Contains(card, optNoID.ID) {
				optCalls++
				return http.StatusOK, `{"code":0,"msg":"ok","data":{}}`, true
			}
			if strings.Contains(card, "返回空 message_id 的单条摘要") {
				plainCalls++
				return http.StatusOK, `{"code":0,"msg":"ok","data":{}}`, true
			}
			return 0, "", false
		}
		ff.mu.Unlock()

		err := fa.SendNotices(ctx, []notice{
			{entryID: optNoID.ID, text: optNoID.Text, options: optNoID.Options},
			{entryID: plainNoID.ID, text: plainNoID.Text},
		}, "http://127.0.0.1:7788")
		if err == nil || !strings.Contains(err.Error(), "without message_id") {
			t.Fatalf("expected missing message_id error, got %v", err)
		}
		mu.Lock()
		gotOpt, gotPlain := optCalls, plainCalls
		mu.Unlock()
		if gotOpt != 1 || gotPlain != 1 {
			t.Fatalf("missing message_id must never resend: optCalls=%d plainCalls=%d, want 1/1", gotOpt, gotPlain)
		}

		// Closed DB: saveIntegrationMessage fails after card is delivered -> report error, never resend.
		sp.mu.Lock()
		optDBErr := sp.addEntryReplyLocked("calico", mainThread, "写映射失败的交互卡", "", "", nil, []string{"确认", "忽略"}, false)
		sp.mu.Unlock()
		var dbErrCalls int
		ff.mu.Lock()
		ff.onPostMessage = func(r *http.Request, body string) (int, string, bool) {
			if strings.Contains(extractCardContent(body), optDBErr.ID) {
				mu.Lock()
				dbErrCalls++
				mu.Unlock()
			}
			return 0, "", false
		}
		ff.mu.Unlock()

		_ = sp.db.Close()
		err = fa.SendNotices(ctx, []notice{{entryID: optDBErr.ID, text: optDBErr.Text, options: optDBErr.Options}}, "http://127.0.0.1:7788")
		if err == nil || !strings.Contains(err.Error(), "save integration message") {
			t.Fatalf("expected save integration message error on closed DB, got %v", err)
		}
		mu.Lock()
		gotDBErrCalls := dbErrCalls
		mu.Unlock()
		if gotDBErrCalls != 1 {
			t.Fatalf("DB save failure must never resend card: calls=%d, want 1", gotDBErrCalls)
		}
	})
}

func TestFeishuSendNoticesInstantChatSyncCompatibility(t *testing.T) {
	t.Parallel()

	t.Run("InstantChatSync sent card is not duplicated while queued plain and interactive notices split cleanly", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		ctx := context.Background()

		// Simulate Feishu inbound P2P message so replies quoting it trigger InstantChatSync.
		if err := fa.handleMessageReceive(ctx, &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_instant_compat_1"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_instant_in_1"),
					ChatId:      strPtr("oc_p2p_instant_compat"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"查一下发版状态"}`),
				},
			},
		}, sink); err != nil {
			t.Fatalf("handleMessageReceive: %v", err)
		}
		sp.mu.Lock()
		inTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
		sp.mu.Unlock()

		instantOpt, _ := sp.Reply(mainThread, "飞书即时同步的选项卡", inTrig.ID, []string{"立刻推进", "先等等"}, false)
		ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), instantOpt.ID)
		})
		// Wait until sendInstantReply marks the buffered notice as instantNoticeSent.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			sp.mu.Lock()
			done := false
			for _, n := range sp.notifyBuf {
				if n.entryID == instantOpt.ID && n.instant == instantNoticeSent {
					done = true
					break
				}
			}
			sp.mu.Unlock()
			if done {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		// Age lastInbound past feishuInstantSyncWindow and mark Web away so Web-origin replies queue for 20s batch.
		fa.mu.Lock()
		fa.lastInbound.at = time.Now().Add(-2 * time.Hour)
		fa.mu.Unlock()
		sp.mu.Lock()
		sp.st.Settings.NotifyLevel = "normal"
		sp.seenAt = time.Now().Add(-5 * time.Minute)
		sp.mu.Unlock()

		webPlain, _ := sp.Reply(mainThread, "网页端离席期间的普通进展", "", nil, false)
		webOpt, _ := sp.Reply(mainThread, "网页端离席期间的待拍板选项", "", []string{"上线", "回滚"}, false)

		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		posts := postMessageCalls(ff)
		instantCount, webPlainCount, webOptCount := 0, 0, 0
		for _, p := range posts {
			card := extractCardContent(p.Body)
			if strings.Contains(card, instantOpt.ID) {
				instantCount++
			}
			if strings.Contains(card, "网页端离席期间的普通进展") {
				webPlainCount++
			}
			if strings.Contains(card, webOpt.ID) && strings.Contains(card, `"action":"pick_opt"`) {
				webOptCount++
			}
		}
		if instantCount != 1 {
			t.Fatalf("instant-synced opt card sent %d times, want 1", instantCount)
		}
		if webPlainCount != 1 || webOptCount != 1 {
			t.Fatalf("queued batch cards counts = (plain=%d, opt=%d), want (1, 1); posts=%+v", webPlainCount, webOptCount, posts)
		}
		if rec, _ := getIntegrationMessage(sp.db, webPlain.ID, feishuKind); rec == nil || !rec.Resolved {
			t.Fatalf("webPlain mapping = %+v, want Resolved=true", rec)
		}
		webOptRec, _ := getIntegrationMessage(sp.db, webOpt.ID, feishuKind)
		if webOptRec == nil || webOptRec.ExternalID == "" || webOptRec.Resolved {
			t.Fatalf("webOpt mapping = %+v, want unresolved ExternalID", webOptRec)
		}
		sp.Dismiss(webOpt.ID)
		ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPatch && c.Path == "/open-apis/im/v1/messages/"+webOptRec.ExternalID
		})
	})

	t.Run("failed InstantChatSync interactive card keeps real buttons when retried in mixed 20s batch", func(t *testing.T) {
		t.Parallel()
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		ctx := context.Background()

		if err := fa.handleMessageReceive(ctx, &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_instant_fail_1"}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr("om_instant_fail_in"),
					ChatId:      strPtr("oc_p2p_instant_fail"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"准备切流"}`),
				},
			},
		}, sink); err != nil {
			t.Fatalf("handleMessageReceive: %v", err)
		}
		sp.mu.Lock()
		inTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
		sp.mu.Unlock()

		var (
			mu         sync.Mutex
			failedOnce bool
		)
		ff.mu.Lock()
		ff.onPostMessage = func(r *http.Request, body string) (int, string, bool) {
			if strings.Contains(extractCardContent(body), "切流确认选项") {
				mu.Lock()
				shouldFail := !failedOnce
				failedOnce = true
				mu.Unlock()
				if shouldFail {
					return http.StatusBadRequest, `{"code":230001,"msg":"temporary reject"}`, true
				}
			}
			return 0, "", false
		}
		ff.mu.Unlock()

		failedOpt, _ := sp.Reply(mainThread, "切流确认选项：是否切到新集群？", inTrig.ID, []string{"切新集群", "暂不切"}, false)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			sp.mu.Lock()
			markedFailed := false
			for _, n := range sp.notifyBuf {
				if n.entryID == failedOpt.ID && n.instant == instantNoticeFailed {
					markedFailed = true
					break
				}
			}
			sp.mu.Unlock()
			if markedFailed {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		// Also enqueue a plain notice in the same batch while Web is away.
		fa.mu.Lock()
		fa.lastInbound.at = time.Now().Add(-2 * time.Hour)
		fa.mu.Unlock()
		sp.mu.Lock()
		sp.st.Settings.NotifyLevel = "normal"
		sp.seenAt = time.Now().Add(-5 * time.Minute)
		sp.mu.Unlock()
		_, _ = sp.Reply(mainThread, "同批次普通进度说明", "", nil, false)

		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		ff.waitForCall(t, func(c fakeFeishuCall) bool {
			card := extractCardContent(c.Body)
			return c.Method == http.MethodPost &&
				c.Path == "/open-apis/im/v1/messages" &&
				strings.Contains(card, failedOpt.ID) &&
				strings.Contains(card, `"action":"pick_opt"`) &&
				!strings.Contains(card, "同批次普通进度说明")
		})
		rec, err := getIntegrationMessage(sp.db, failedOpt.ID, feishuKind)
		if err != nil || rec == nil || rec.ExternalID == "" || rec.Resolved {
			t.Fatalf("fallback-delivered failedOpt mapping = (%+v, %v), want unresolved record", rec, err)
		}
	})
}

func TestFeishuAllowSenderFailClosedAndPairingWindow(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sec, err := openSecretStore(dir)
	if err != nil {
		t.Fatalf("openSecretStore: %v", err)
	}
	sp := &Super{
		db:      db,
		st:      &State{Threads: map[string]*Thread{mainThread: {ID: mainThread}}, Workers: map[string]*Worker{}, Dismissed: map[string]bool{}},
		secrets: sec,
		subs:    map[chan struct{}]bool{},
	}
	mgr := newIntegrationManager(sp, db, sec)
	fa := newFeishuAdapter(sp, mgr)
	mgr.Register(fa)

	emptyCfg := FeishuConfig{AppID: "cli_empty", AllowOpenIDs: nil}
	if fa.allowSender(emptyCfg, "ou_stranger") {
		t.Fatal("allowSender must fail closed when AllowOpenIDs is empty")
	}
	if fa.allowSender(emptyCfg, "") {
		t.Fatal("allowSender must reject empty openID")
	}

	fa.mu.Lock()
	fa.activeCfg = emptyCfg
	fa.mu.Unlock()

	sink := &recordingEventSink{}
	ctx := context.Background()

	mkDM := func(evID, msgID, openID, text string) *larkim.P2MessageReceiveV1 {
		return &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: evID}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{SenderId: &larkim.UserId{OpenId: strPtr(openID)}},
				Message: &larkim.EventMessage{
					MessageId:   strPtr(msgID),
					ChatId:      strPtr("oc_p2p_1"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr("text"),
					Content:     strPtr(`{"text":"` + text + `"}`),
				},
			},
		}
	}

	// 1. Outside pairing window with empty AllowOpenIDs -> dropped.
	if err := fa.handleMessageReceive(ctx, mkDM("evt_fc_1", "om_fc_1", "ou_stranger", "hi"), sink); err != nil {
		t.Fatalf("handleMessageReceive: %v", err)
	}
	if got := len(sink.humanEvents()); got != 0 {
		t.Fatalf("expected 0 events when AllowOpenIDs is empty outside pairing window, got %d", got)
	}

	// 2. Card action with empty AllowOpenIDs -> rejected with warning toast.
	cardResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_card_fc"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_stranger"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "test_ping"}},
		},
	}, sink)
	if err != nil || cardResp == nil || cardResp.Toast == nil || cardResp.Toast.Type != "warning" {
		t.Fatalf("expected warning rejection for card action with empty AllowOpenIDs, got resp=%+v err=%v", cardResp, err)
	}

	// 3. Explicit 2-minute pairing window captures owner OpenID and persists allowlist.
	fa.mu.Lock()
	fa.pairUntil = time.Now().Add(feishuDefaultPairWindow)
	fa.mu.Unlock()
	if err := fa.handleMessageReceive(ctx, mkDM("evt_pair_1", "om_pair_1", "ou_real_owner", "pair me"), sink); err != nil {
		t.Fatalf("handleMessageReceive pairing: %v", err)
	}
	if len(sink.humanEvents()) != 0 {
		t.Fatalf("pairing capture message should complete pairing without emitting normal chat event")
	}

	// 4. After pairing: owner allowed, stranger still rejected.
	if err := fa.handleMessageReceive(ctx, mkDM("evt_after_1", "om_after_1", "ou_real_owner", "hello"), sink); err != nil {
		t.Fatalf("handleMessageReceive owner: %v", err)
	}
	if err := fa.handleMessageReceive(ctx, mkDM("evt_after_2", "om_after_2", "ou_stranger", "sneak"), sink); err != nil {
		t.Fatalf("handleMessageReceive stranger: %v", err)
	}
	evs := sink.humanEvents()
	if len(evs) != 1 || evs[0].Text != "hello" {
		t.Fatalf("after pairing expected only owner event, got %+v", evs)
	}
}

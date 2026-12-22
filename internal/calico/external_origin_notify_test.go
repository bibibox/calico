package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestFeishuInstantNoticeUsesReceiptBeforeBatchFallback(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		reply    bool
		quiet    bool
		success  bool
		response string
	}{
		{name: "confirmed delivery", success: true, response: `{"code":0,"data":{"message_id":"om_instant"}}`},
		{name: "reply rejected", reply: true, response: `{"code":230001,"msg":"send rejected"}`},
		{name: "quiet plain reply rejected", reply: true, quiet: true, response: `{"code":230001,"msg":"send rejected"}`},
		{name: "pal notice missing message id", response: `{"code":0,"data":{}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, sp, fa, fake, _ := setupFeishuTestHarness(t)
			firstSend := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			t.Cleanup(func() { once.Do(func() { close(release) }) })
			var sends atomic.Int32
			fa.httpClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodPost && req.URL.Path == "/open-apis/im/v1/messages" && sends.Add(1) == 1 {
					close(firstSend)
					select {
					case <-release:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/json"}},
						Body:       io.NopCloser(strings.NewReader(tc.response)),
						Request:    req,
					}, nil
				}
				return fake.srv.Client().Transport.RoundTrip(req)
			})}
			fa.activeClient = fa.newSDKClient(fa.activeCfg.AppID, fa.activeSecret, fa.activeCfg.Region)

			sp.Seen("")
			text := "测试好狗友申请"
			var entry *Entry
			if tc.reply {
				text = "回复飞书测试消息"
				fa.mu.Lock()
				fa.lastInbound = feishuRoute{at: time.Now(), chatID: "oc_test", chatType: "p2p", openID: "ou_allowed_owner"}
				fa.mu.Unlock()
				opts := []string{"查看", "稍后"}
				if tc.quiet {
					sp.st.Settings.NotifyLevel = "quiet"
					opts = nil
				}
				entry, _ = sp.Reply(mainThread, text, "", opts)
			} else {
				entry = sp.notifyEventImmediate(mainThread, text, "peer-req:demo", "blocked", "")
			}
			select {
			case <-firstSend:
			case <-time.After(3 * time.Second):
				t.Fatal("direct send did not start")
			}
			sp.sendNotifications()
			sp.mu.Lock()
			queued := len(sp.notifyBuf) == 1 && sp.notifyBuf[0].instant == instantNoticeSending
			empty := len(sp.notifyBuf) == 0
			sp.mu.Unlock()
			if (tc.quiet && !empty) || (!tc.quiet && !queued) || sends.Load() != 1 {
				t.Fatalf("batch should defer in-flight entry, queued=%v empty=%v sends=%d", queued, empty, sends.Load())
			}
			once.Do(func() { close(release) })
			wantState, wantSends := instantNoticeFailed, int32(2)
			if tc.success {
				wantState, wantSends = instantNoticeSent, 1
			}
			waitUntil(t, 3*time.Second, "direct send receipt", func() bool {
				sp.mu.Lock()
				defer sp.mu.Unlock()
				return len(sp.notifyBuf) == 1 && sp.notifyBuf[0].entryID == entry.ID && sp.notifyBuf[0].instant == wantState
			})
			sp.sendNotifications()
			if n := sends.Load(); n != wantSends {
				t.Fatalf("Feishu calls = %d, want %d", n, wantSends)
			}
			if wantState == instantNoticeFailed {
				fake.waitForCall(t, func(c fakeFeishuCall) bool {
					return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" &&
						strings.Contains(extractCardContent(c.Body), text)
				})
			}
		})
	}
}

// TestExternalOriginNotifyWebActiveExemptionLarkAndQuiet verifies #t24139 on
// the lark-cli notification path across both "normal" and default "quiet"
// notify levels while the Web UI is actively open (<75s Seen, AlwaysNotify=false):
//   - replies originating from external chat channels (Feishu /c or /calico
//     sidecar/bridge messages with source_label / source_url / source_channel,
//     or workers spawned from them) MUST bypass the 75s Web-active suppression;
//   - ordinary Web UI replies (direct, --opt, --check, Web messages quoting an
//     earlier external message, Web workers, timers, generic webhooks, peers,
//     unquoted mixed batches, and stale leftover turns) MUST stay suppressed.
func TestExternalOriginNotifyWebActiveExemptionLarkAndQuiet(t *testing.T) {
	postSay := func(t *testing.T, call func(string, string, any) *httptest.ResponseRecorder, payload map[string]any) (string, string) {
		t.Helper()
		rec := call(http.MethodPost, "/api/super/say", payload)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/super/say status=%d body=%s", rec.Code, rec.Body.String())
		}
		var out struct {
			Entry   string `json:"entry"`
			Trigger string `json:"trigger"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode say response: %v", err)
		}
		return out.Entry, out.Trigger
	}

	drainAndRead := func(t *testing.T, sp *Super, sentPath string) string {
		t.Helper()
		_ = os.Remove(sentPath)
		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()
		b, err := os.ReadFile(sentPath)
		if err != nil {
			return ""
		}
		return string(b)
	}

	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")
	for _, level := range []string{"normal", "quiet"} {
		t.Run("level="+level, func(t *testing.T) {
			sent := filepath.Join(t.TempDir(), "sent")
			var sentMu sync.Mutex
			hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				sentMu.Lock()
				f, err := os.OpenFile(sent, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
				if err == nil {
					_, _ = f.Write(b)
					_, _ = f.WriteString("\n")
					_ = f.Close()
				}
				sentMu.Unlock()
				w.WriteHeader(http.StatusOK)
			}))
			defer hook.Close()

			sp, _, call := newPendingTestEnv(t)
			sp.mu.Lock()
			sp.st.Settings.NotifyWebhook = hook.URL
			sp.st.Settings.NotifyLevel = level
			sp.st.Settings.AlwaysNotify = false
			sp.mu.Unlock()
			// Browser heartbeat marks the Web UI actively open right now (<75s).
			sp.Seen("http://hub:7788")

			// 1) Web active + ordinary Web origin (direct, unquoted, --opt, --check): STILL suppressed.
			eWeb, tWeb := postSay(t, call, map[string]any{"text": "网页端普通提问"})
			deliverRouterTurnForTest(sp, tWeb)

			_, _ = sp.Reply(mainThread, "web-plain-quoted-probe", tWeb, nil, false)
			_, _ = sp.Reply(mainThread, "web-plain-unquoted-probe", "", nil, false)
			_, _ = sp.Reply(mainThread, "web-opt-probe", eWeb, []string{"继续", "暂缓"}, false)
			_, _ = sp.Reply(mainThread, "web-check-probe", eWeb, nil, true)
			if got := drainAndRead(t, sp, sent); got != "" {
				t.Fatalf("level=%s: ordinary Web-origin replies must stay suppressed while Web active, got:\n%s", level, got)
			}

			// 2) Web active + external /c message with source_label + source_url (--re): MUST push.
			eExtURL, tExtURL := postSay(t, call, map[string]any{
				"text":           "/c 帮我看一下今天的服务指标",
				"source_label":   "飞书 · 项目群",
				"source_url":     "https://chat.example.com/c/ops/m/1001",
				"source_handoff": true,
			})
			_, _ = sp.Reply(mainThread, "ext-url-quoted-probe", tExtURL, nil, false)
			if got := drainAndRead(t, sp, sent); !strings.Contains(got, "ext-url-quoted-probe") {
				t.Fatalf("level=%s: external source_url reply (--re) must push while Web active, got:\n%s", level, got)
			}

			// 3) Web active + external /c message unquoted reply (auto-attached Re): MUST push.
			deliverRouterTurnForTest(sp, tExtURL)
			_, _ = sp.Reply(mainThread, "ext-url-unquoted-probe", "", nil, false)
			if got := drainAndRead(t, sp, sent); !strings.Contains(got, "ext-url-unquoted-probe") {
				t.Fatalf("level=%s: unquoted reply during delivered external source_url turn must push, got:\n%s", level, got)
			}

			// 4) Web active + external message with source_label only (no source_url): quoted and unquoted MUST push.
			_, tExtLabel := postSay(t, call, map[string]any{
				"text":         "/calico 查下发版记录",
				"source_label": "Bridge · #release",
			})
			_, _ = sp.Reply(mainThread, "ext-label-quoted-probe", tExtLabel, nil, false)
			if got := drainAndRead(t, sp, sent); !strings.Contains(got, "ext-label-quoted-probe") {
				t.Fatalf("level=%s: external source_label-only reply (--re) must push, got:\n%s", level, got)
			}
			deliverRouterTurnForTest(sp, tExtLabel)
			_, _ = sp.Reply(mainThread, "ext-label-unquoted-probe", "", nil, false)
			if got := drainAndRead(t, sp, sent); !strings.Contains(got, "ext-label-unquoted-probe") {
				t.Fatalf("level=%s: unquoted reply during delivered source_label-only turn must push, got:\n%s", level, got)
			}

			// 5) Web active + external source_channel ("slack" / "feishu") MUST push,
			//    while local/web channel tokens are rejected and stay suppressed.
			_, tExtChan := postSay(t, call, map[string]any{
				"text":           "来自其他外部聊天渠道的消息",
				"source_channel": "slack",
			})
			_, _ = sp.Reply(mainThread, "ext-channel-probe", tExtChan, nil, false)
			if got := drainAndRead(t, sp, sent); !strings.Contains(got, "ext-channel-probe") {
				t.Fatalf("level=%s: external source_channel reply must push while Web active, got:\n%s", level, got)
			}
			_, tWebChan := postSay(t, call, map[string]any{
				"text":           "网页端显式传 web 不应视为外部",
				"source_channel": "web",
			})
			_, _ = sp.Reply(mainThread, "web-channel-ignored-probe", tWebChan, nil, false)
			if got := drainAndRead(t, sp, sent); got != "" {
				t.Fatalf("level=%s: source_channel=web must stay suppressed, got:\n%s", level, got)
			}

			// 6) Web active + worker spawned from external /c origin: worker report reply MUST push.
			deliverRouterTurnForTest(sp, tExtURL)
			wkExt := spawnSyntheticWorker(sp, "worker-ext-"+level, mainThread, routerName, "", "")
			if wkExt.OriginEntry != eExtURL {
				t.Fatalf("worker OriginEntry = %q, want %q", wkExt.OriginEntry, eExtURL)
			}
			if err := sp.Report(wkExt.Name, "外部触发任务已跑完"); err != nil {
				t.Fatalf("Report(wkExt): %v", err)
			}
			sp.mu.Lock()
			repTrigExt := sp.st.Triggers[len(sp.st.Triggers)-1]
			sp.mu.Unlock()
			_, _ = sp.Reply(mainThread, "ext-worker-report-probe", repTrigExt.ID, nil, false)
			if got := drainAndRead(t, sp, sent); !strings.Contains(got, "ext-worker-report-probe") {
				t.Fatalf("level=%s: worker report reply tracing to external origin must push while Web active, got:\n%s", level, got)
			}

			// 7) Web active + Web message quoting an earlier external message (and a worker spawned
			//    from that Web message): MUST stay suppressed (zero false push).
			eWebQuote, tWebQuote := postSay(t, call, map[string]any{
				"text": "我在网页端引用外部消息私下追问",
				"re":   eExtURL,
			})
			deliverRouterTurnForTest(sp, tWebQuote)
			_, _ = sp.Reply(mainThread, "web-quoting-ext-probe", tWebQuote, nil, false)
			_, _ = sp.Reply(mainThread, "web-quoting-ext-unquoted-probe", "", nil, false)
			wkWeb := spawnSyntheticWorker(sp, "worker-web-"+level, mainThread, routerName, "", "")
			if wkWeb.OriginEntry != eWebQuote {
				t.Fatalf("web worker OriginEntry = %q, want %q", wkWeb.OriginEntry, eWebQuote)
			}
			if err := sp.Report(wkWeb.Name, "网页追问任务跑完了"); err != nil {
				t.Fatalf("Report(wkWeb): %v", err)
			}
			sp.mu.Lock()
			repTrigWeb := sp.st.Triggers[len(sp.st.Triggers)-1]
			sp.mu.Unlock()
			_, _ = sp.Reply(mainThread, "web-worker-report-probe", repTrigWeb.ID, nil, false)
			if got := drainAndRead(t, sp, sent); got != "" {
				t.Fatalf("level=%s: Web message quoting external entry (and its worker) must stay suppressed, got:\n%s", level, got)
			}

			// 8) Web active + non-chat triggers (timer, generic webhook, peer): MUST stay suppressed.
			sp.mu.Lock()
			tTimer := sp.ingestLocked("timer", mainThread, "tm1", "定时巡检", "", "", "tm1")
			tHook := sp.ingestLocked("webhook:ci", mainThread, "ci", "CI build passed", "", "", "")
			tPeer := sp.ingestLocked("peer:pal1", "peer:pal1:t1", "pal1", "hi from peer", "", "", "peer:pal1:t1")
			sp.routerTurnTriggers = nil
			sp.mu.Unlock()
			_, _ = sp.Reply(mainThread, "timer-reply-probe", tTimer.ID, nil, false)
			_, _ = sp.Reply(mainThread, "webhook-reply-probe", tHook.ID, nil, false)
			_, _ = sp.Reply("peer:pal1:t1", "peer-reply-probe", tPeer.ID, nil, false)
			if got := drainAndRead(t, sp, sent); got != "" {
				t.Fatalf("level=%s: timer/generic-webhook/peer replies must stay suppressed while Web active, got:\n%s", level, got)
			}

			// 9) Web active + mixed batch [tWeb, tExtLabel]: unquoted reply refuses to guess (suppressed),
			//    explicit --re #tWeb stays suppressed, explicit --re #tExtLabel pushes.
			sp.mu.Lock()
			sp.routerTurnTriggers = []string{tWeb, tExtLabel}
			sp.mu.Unlock()
			_, _ = sp.Reply(mainThread, "mixed-unquoted-probe", "", nil, false)
			_, _ = sp.Reply(mainThread, "mixed-explicit-web-probe", tWeb, nil, false)
			if got := drainAndRead(t, sp, sent); got != "" {
				t.Fatalf("level=%s: mixed-batch unquoted/explicit-web replies must stay suppressed, got:\n%s", level, got)
			}
			_, _ = sp.Reply(mainThread, "mixed-explicit-ext-probe", tExtLabel, nil, false)
			if got := drainAndRead(t, sp, sent); !strings.Contains(got, "mixed-explicit-ext-probe") {
				t.Fatalf("level=%s: mixed-batch explicit --re to external trigger must push, got:\n%s", level, got)
			}

			// 10) Stale leftover external turn (> autoSourceReMaxAge) must not auto-exempt unquoted replies.
			sp.mu.Lock()
			if tr := sp.findTriggerLocked(tExtLabel); tr != nil {
				tr.At = time.Now().Add(-(autoSourceReMaxAge + 10*time.Minute))
			}
			sp.routerTurnTriggers = []string{tExtLabel}
			sp.mu.Unlock()
			_, _ = sp.Reply(mainThread, "stale-turn-unquoted-probe", "", nil, false)
			if got := drainAndRead(t, sp, sent); got != "" {
				t.Fatalf("level=%s: stale leftover external turn must not exempt unquoted reply, got:\n%s", level, got)
			}
		})
	}
}

// TestFeishuWSExternalOriginNotifyMixedBatchAndNoDuplicate exercises the real
// FeishuAdapter + fakeFeishuServer pipeline while the Web UI is active (<75s,
// AlwaysNotify=false):
//   - an external /c trigger injected via /api/super/say (with source_label +
//     source_url and no feishu_origins row) is pushed via FeishuAdapter.SendNotices
//     even while Web is active and NotifyLevel is default "quiet";
//   - a normal Web reply coalesced in the SAME notifyBuf batch is filtered out
//     (zero leakage into the pushed Feishu card);
//   - when InstantChatSync is disabled, Feishu WS inbound messages and silent
//     card option picks still push via SendNotices while Web is active;
//   - when InstantChatSync is enabled, an already instant-sent Feishu WS reply
//     is NOT duplicated by sendNotifications;
//   - a pure Web batch (including --opt) stays completely silent while Web active.
func TestFeishuWSExternalOriginNotifyMixedBatchAndNoDuplicate(t *testing.T) {
	t.Parallel()

	t.Run("mixed batch pushes only external /c reply to Feishu bot in quiet mode", func(t *testing.T) {
		srv, sp, fa, ff, _ := setupFeishuTestHarness(t)
		mux := http.NewServeMux()
		srv.superRoutes(mux)

		// Default quiet level, AlwaysNotify=false, Web actively open right now.
		sp.mu.Lock()
		sp.st.Settings.NotifyLevel = "quiet"
		sp.st.Settings.AlwaysNotify = false
		sp.mu.Unlock()
		sp.Seen("http://127.0.0.1:7788")

		// Age lastInbound so ShouldInstantSync returns false for unanchored /c messages.
		fa.mu.Lock()
		fa.lastInbound = feishuRoute{}
		fa.mu.Unlock()

		postSay := func(payload map[string]any) (string, string) {
			t.Helper()
			b, _ := json.Marshal(payload)
			req := httptest.NewRequest(http.MethodPost, "/api/super/say", bytes.NewReader(b))
			req.Header.Set("Authorization", "Bearer tok-feishu-test")
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("POST /api/super/say status=%d body=%s", w.Code, w.Body.String())
			}
			var out struct {
				Entry   string `json:"entry"`
				Trigger string `json:"trigger"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode say: %v", err)
			}
			return out.Entry, out.Trigger
		}

		// Pure Web replies (including --opt) while Web is active: 0 Feishu calls.
		_, tWeb := postSay(map[string]any{"text": "网页端普通问题"})
		_, _ = sp.Reply(mainThread, "web-only-silent-probe", tWeb, []string{"确认", "取消"}, false)
		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		ff.mu.Lock()
		for _, c := range ff.calls {
			if strings.Contains(c.Path, "/open-apis/im/v1/messages") {
				ff.mu.Unlock()
				t.Fatalf("pure Web batch unexpectedly sent Feishu message while Web active: %+v", c)
			}
		}
		ff.mu.Unlock()

		// Coalesced mixed batch: one Web --opt reply + one external /c plain reply.
		_, tExt := postSay(map[string]any{
			"text":           "/c 帮我查下今天的发布状态",
			"source_label":   "飞书 · 发布群",
			"source_url":     "https://chat.example.com/c/rel/m/2001",
			"source_handoff": true,
		})
		_, _ = sp.Reply(mainThread, "web-mixed-suppressed-probe", tWeb, []string{"好", "不用"}, false)
		_, _ = sp.Reply(mainThread, "feishu-ext-must-push-probe", tExt, nil, false)
		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		call := ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost &&
				c.Path == "/open-apis/im/v1/messages" &&
				strings.Contains(extractCardContent(c.Body), "feishu-ext-must-push-probe")
		})
		card := extractCardContent(call.Body)
		if strings.Contains(card, "web-mixed-suppressed-probe") {
			t.Fatalf("Web-origin reply leaked into mixed-batch Feishu card:\n%s", card)
		}
	})

	t.Run("InstantChatSync disabled pushes Feishu WS inbound and silent pick while Web active", func(t *testing.T) {
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		ctx := context.Background()

		// Turn off InstantChatSync so Feishu replies flow through sendNotifications().
		cfgNoInstant := FeishuConfig{
			Region:           "cn",
			AppID:            "cli_test_app",
			AllowOpenIDs:     []string{"ou_allowed_owner"},
			GroupMentionOnly: true,
			InstantChatSync:  false,
		}
		cfgJSON, _ := json.Marshal(cfgNoInstant)
		sp.integrations.mu.Lock()
		rec := sp.integrations.records[feishuKind]
		rec.Config = cfgJSON
		sp.integrations.records[feishuKind] = rec
		sp.integrations.mu.Unlock()
		fa.mu.Lock()
		fa.activeCfg = cfgNoInstant
		fa.mu.Unlock()

		sp.mu.Lock()
		sp.st.Settings.NotifyLevel = "quiet"
		sp.st.Settings.AlwaysNotify = false
		sp.mu.Unlock()
		sp.Seen("http://127.0.0.1:7788")

		// 1) Direct Feishu P2P message with InstantChatSync=false -> must push via SendNotices.
		if err := fa.handleMessageReceive(ctx, makeFeishuTopicMsg(
			"evt_noinstant_p2p", "om_noinstant_p2p", "oc_noinstant_p2p", "p2p", "", "", "ou_allowed_owner", "/c 查一下状态", false,
		), sink); err != nil {
			t.Fatalf("handleMessageReceive: %v", err)
		}
		sp.mu.Lock()
		inTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
		sp.mu.Unlock()

		_, _ = sp.Reply(mainThread, "feishu-noinstant-reply-probe", inTrig.ID, nil, false)
		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost &&
				c.Path == "/open-apis/im/v1/messages" &&
				strings.Contains(extractCardContent(c.Body), "feishu-noinstant-reply-probe")
		})

		// 2) Feishu silent card pick on a originally Web-created --opt card -> must push via SendNotices.
		sp.mu.Lock()
		webUser := sp.addEntryLocked("user", mainThread, "网页端发起的部署", "", "")
		sp.mu.Unlock()
		webOptCard, _ := sp.Reply(mainThread, "确认开始灰度吗？", webUser.ID, []string{"开始灰度", "取消"}, false)
		// Clear the Web opt card from notifyBuf (suppressed while Web active).
		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		if _, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_noinstant_pick"}},
			Event: &larkcallback.CardActionTriggerRequest{
				Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
				Context:  &larkcallback.Context{OpenChatID: "oc_noinstant_p2p", OpenMessageID: "om_web_opt_card"},
				Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": webOptCard.ID, "opt_idx": "0"}},
			},
		}, sink); err != nil {
			t.Fatalf("handleCardAction: %v", err)
		}
		sp.mu.Lock()
		pickTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
		sp.mu.Unlock()

		_, _ = sp.Reply(mainThread, "feishu-pick-reply-probe", pickTrig.ID, nil, false)
		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost &&
				c.Path == "/open-apis/im/v1/messages" &&
				strings.Contains(extractCardContent(c.Body), "feishu-pick-reply-probe")
		})
	})

	t.Run("InstantChatSync enabled does not double-send via sendNotifications", func(t *testing.T) {
		_, sp, fa, ff, sink := setupFeishuTestHarness(t)
		ctx := context.Background()

		sp.mu.Lock()
		sp.st.Settings.NotifyLevel = "quiet"
		sp.st.Settings.AlwaysNotify = false
		sp.mu.Unlock()
		sp.Seen("http://127.0.0.1:7788")

		if err := fa.handleMessageReceive(ctx, makeFeishuTopicMsg(
			"evt_instant_dedup", "om_instant_dedup", "oc_instant_dedup", "p2p", "", "", "ou_allowed_owner", "发一条飞书消息", false,
		), sink); err != nil {
			t.Fatalf("handleMessageReceive: %v", err)
		}
		sp.mu.Lock()
		inTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
		sp.mu.Unlock()

		_, _ = sp.Reply(mainThread, "instant-single-send-probe", inTrig.ID, nil, false)
		ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost &&
				c.Path == "/open-apis/im/v1/messages" &&
				strings.Contains(extractCardContent(c.Body), "instant-single-send-probe")
		})

		// Running sendNotifications() afterwards while Web is active MUST NOT push a duplicate.
		sp.mu.Lock()
		sp.notifyAt = time.Time{}
		sp.mu.Unlock()
		sp.sendNotifications()

		ff.mu.Lock()
		sendCount := 0
		for _, c := range ff.calls {
			if c.Method == http.MethodPost && strings.Contains(c.Path, "/open-apis/im/v1/messages") && strings.Contains(extractCardContent(c.Body), "instant-single-send-probe") {
				sendCount++
			}
		}
		ff.mu.Unlock()
		if sendCount != 1 {
			t.Fatalf("instant-synced Feishu reply sent %d times after sendNotifications, want 1", sendCount)
		}
	})
}

// TestExternalOriginNotifyWebhookMixedBatchFiltering locks the generic webhook
// channel behavior while Web is active (<75s, AlwaysNotify=false): pure Web
// notices stay suppressed, direct external quotes push, and a mixed batch
// delivers only the external-origin notice text.
func TestExternalOriginNotifyWebhookMixedBatchFiltering(t *testing.T) {
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")

	var mu sync.Mutex
	var bodies []string
	capture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer capture.Close()

	sp := &Super{st: &State{Settings: Settings{
		NotifyWebhook: capture.URL,
		NotifyLevel:   "normal",
		AlwaysNotify:  false,
	}}}
	sp.Seen("http://hub:7788")

	// 1) Pure Web quote stays suppressed.
	sp.queueNotifyLocked("calico", "webhook-web-only-marker", "", &Quote{Who: "你", Text: "web question"}, false)
	sp.sendNotifications()
	mu.Lock()
	if len(bodies) != 0 {
		mu.Unlock()
		t.Fatalf("Web-origin notice unexpectedly posted to webhook: %v", bodies)
	}
	mu.Unlock()

	// 2) Mixed batch: Web notice + external-quote notice -> only external notice goes out.
	sp.notifyAt = time.Time{}
	sp.queueNotifyLocked("calico", "webhook-mixed-web-marker", "", &Quote{Who: "你", Text: "web question"}, false)
	sp.queueNotifyLocked("calico", "webhook-mixed-ext-marker", "", &Quote{
		Who:         "你",
		Text:        "/c check status",
		SourceLabel: "Bridge · #ops",
		SourceURL:   "https://chat.example.com/c/ops/m/42",
	}, false)
	sp.sendNotifications()

	mu.Lock()
	gotBodies := append([]string(nil), bodies...)
	mu.Unlock()
	if len(gotBodies) != 1 {
		t.Fatalf("webhook calls = %d, want 1", len(gotBodies))
	}
	if !strings.Contains(gotBodies[0], "webhook-mixed-ext-marker") {
		t.Fatalf("webhook payload missing external-origin marker:\n%s", gotBodies[0])
	}
	if strings.Contains(gotBodies[0], "webhook-mixed-web-marker") {
		t.Fatalf("webhook payload leaked suppressed Web-origin marker:\n%s", gotBodies[0])
	}
}

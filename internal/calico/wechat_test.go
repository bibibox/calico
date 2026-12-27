package calico

import (
	"context"
	"encoding/json"
	"errors"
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
)

func setupWeChatTestEnv(t *testing.T, handler http.HandlerFunc) (*Super, *IntegrationManager, *WeChatAdapter, *wechatOnboarder, *httptest.Server) {
	t.Helper()
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "calico.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sec, err := openSecretStore(dir)
	if err != nil {
		t.Fatalf("openSecretStore: %v", err)
	}
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	st.Settings.NotifyLevel = "normal"
	st.Settings.AlwaysNotify = true

	sp := &Super{dir: dir, db: db, st: st, secrets: sec}
	mgr := newIntegrationManager(sp, db, sec)
	sp.integrations = mgr

	wx := newWeChatAdapter(sp, mgr)
	wx.baseURLOverride = srv.URL
	wx.retryBase = time.Millisecond
	wx.pollIdleDelay = 5 * time.Millisecond
	wx.sleepFn = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	ob := newWeChatOnboarder(wx)
	ob.pollInterval = 10 * time.Millisecond

	sp.wechat = wx
	sp.wechatOnboard = ob
	mgr.Register(wx)
	return sp, mgr, wx, ob, srv
}

func TestValidateWeChatBaseURLOfficialAllowlist(t *testing.T) {
	allowed := []struct {
		in   string
		want string
	}{
		{"", wechatDefaultBaseURL},
		{"https://ilinkai.weixin.qq.com", "https://ilinkai.weixin.qq.com"},
		{"https://ilinkai.weixin.qq.com/", "https://ilinkai.weixin.qq.com"},
		{"https://ilinkai.weixin.qq.com:443", "https://ilinkai.weixin.qq.com:443"},
		{"https://bot.weixin.qq.com", "https://bot.weixin.qq.com"},
		{"https://edge.cn.weixin.qq.com", "https://edge.cn.weixin.qq.com"},
	}
	for _, tc := range allowed {
		got, err := validateWeChatBaseURL(tc.in, false)
		if err != nil || got != tc.want {
			t.Fatalf("validateWeChatBaseURL(%q, false) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}

	rejected := []string{
		"https://evil.example.com",
		"https://evil-weixin.qq.com",
		"https://weixin.qq.com.evil.com",
		"https://qq.com",
		"https://weixin.qq.com", // apex not in allowlist
		"https://..weixin.qq.com",
		"https://-bad.weixin.qq.com",
		"http://ilinkai.weixin.qq.com",
		"https://ilinkai.weixin.qq.com:8443",
		"https://user:pass@ilinkai.weixin.qq.com",
		"https://ilinkai.weixin.qq.com?x=1",
		"https://ilinkai.weixin.qq.com#frag",
		"https://ilinkai.weixin.qq.com/api",
		"https://ilinkai.weixin.qq.com/ilink/bot/",
		"https://ilinkai.weixin.qq.com/%2e%2e",
		"https:ilinkai.weixin.qq.com",
		"https:ilinkai.weixin.qq.com/path",
		"https://127.0.0.1",
		"https://169.254.169.254",
		"http://127.0.0.1:8080",
	}
	for _, bad := range rejected {
		if got, err := validateWeChatBaseURL(bad, false); err == nil {
			t.Fatalf("validateWeChatBaseURL(%q, false) unexpectedly succeeded with %q", bad, got)
		}
	}

	// Even when allowLoopbackTest is true, non-loopback non-official hosts and non-empty paths must still be rejected.
	if _, err := validateWeChatBaseURL("https://attacker.example.com", true); err == nil {
		t.Fatal("validateWeChatBaseURL allowed attacker.example.com even with allowLoopbackTest=true")
	}
	if _, err := validateWeChatBaseURL("http://127.0.0.1:18080/prefix", true); err == nil {
		t.Fatal("validateWeChatBaseURL allowed non-empty path with allowLoopbackTest=true")
	}
	if _, err := validateWeChatBaseURL("http://127.0.0.1:18080", true); err != nil {
		t.Fatalf("validateWeChatBaseURL rejected loopback test server: %v", err)
	}
}

func TestWeChatHTTPClientsDisallowRedirects(t *testing.T) {
	var attackerHits atomic.Int32
	attacker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attackerHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(attacker.Close)

	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			attackerHits.Store(0)
			_, mgr, wx, ob, _ := setupWeChatTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, attacker.URL+"/steal", status)
			})

			enabled := true
			if _, err := mgr.Save(wechatKind, SaveRequest{
				Enabled: &enabled,
				Config:  json.RawMessage(`{"ilink_bot_id":"bot@im.bot","ilink_user_id":"owner@im.wechat","bidirectional":true}`),
				Secrets: map[string]string{"bot_token": "secret-bot-tok", "context_token": "secret-ctx-tok"},
			}); err != nil {
				t.Fatalf("save: %v", err)
			}

			// 1. Adapter send client (POST) must refuse 3xx/307/308 redirects and never leak secrets/payloads.
			if err := wx.postILinkJSON(context.Background(), false, wx.baseURLOverride, "/ilink/bot/sendmessage", "secret-bot-tok", map[string]string{"context_token": "secret-ctx-tok"}, nil, "secret-ctx-tok"); err == nil {
				t.Fatalf("postILinkJSON(send) unexpectedly followed HTTP %d redirect", status)
			} else if !strings.Contains(err.Error(), "redirects are disallowed") {
				t.Fatalf("postILinkJSON(send) err = %v, want redirects disallowed", err)
			} else if strings.Contains(err.Error(), "secret-bot-tok") || strings.Contains(err.Error(), "secret-ctx-tok") {
				t.Fatalf("postILinkJSON(send) error leaked secret: %v", err)
			}

			// 2. Adapter poll client (POST) must also refuse redirects.
			if err := wx.postILinkJSON(context.Background(), true, wx.baseURLOverride, "/ilink/bot/getupdates", "secret-bot-tok", map[string]string{}, nil); err == nil {
				t.Fatalf("postILinkJSON(poll) unexpectedly followed HTTP %d redirect", status)
			} else if !strings.Contains(err.Error(), "redirects are disallowed") {
				t.Fatalf("postILinkJSON(poll) err = %v, want redirects disallowed", err)
			}

			// 3. So must the QR login.
			if err := ob.getJSON(context.Background(), wx.baseURLOverride, "/ilink/bot/get_bot_qrcode", nil); err == nil || !strings.Contains(err.Error(), "redirects are disallowed") {
				t.Fatalf("QR login err = %v, want redirects disallowed", err)
			}

			if n := attackerHits.Load(); n != 0 {
				t.Fatalf("off-domain redirect target received %d requests on HTTP %d, want 0", n, status)
			}
		})
	}
}

func TestWeChatValidateSavePreservesBaseURLWhenOmitted(t *testing.T) {
	_, mgr, wx, _, _ := setupWeChatTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	// Clear loopback override so official allowlist is exercised directly.
	wx.baseURLOverride = ""

	enabled := true
	if _, err := mgr.Save(wechatKind, SaveRequest{
		Enabled: &enabled,
		Config:  json.RawMessage(`{"base_url":"https://bot.weixin.qq.com","ilink_bot_id":"bot@im.bot","ilink_user_id":"owner@im.wechat","bidirectional":true,"sync_hub_messages":true}`),
		Secrets: map[string]string{"bot_token": "tok-1"},
	}); err != nil {
		t.Fatalf("initial save: %v", err)
	}

	// Partial update omitting base_url must preserve prev.BaseURL alongside bound IDs and sync_hub_messages.
	if _, err := mgr.Save(wechatKind, SaveRequest{
		Config: json.RawMessage(`{"bidirectional":false}`),
	}); err != nil {
		t.Fatalf("partial save omitting base_url: %v", err)
	}
	got := parseWeChatConfig(mgr.ConfigSnapshot(wechatKind).Config)
	if got.BaseURL != "https://bot.weixin.qq.com" {
		t.Fatalf("BaseURL after partial save = %q, want https://bot.weixin.qq.com", got.BaseURL)
	}
	if got.ILinkBotID != "bot@im.bot" || got.ILinkUserID != "owner@im.wechat" || !got.SyncHubMessages || got.Bidirectional {
		t.Fatalf("unexpected preserved fields after partial save: %+v", got)
	}

	// ClearBinding omitting base_url clears bound IDs while preserving prev.BaseURL.
	if _, err := mgr.Save(wechatKind, SaveRequest{
		Config: json.RawMessage(`{"clear_binding":true}`),
	}); err != nil {
		t.Fatalf("clear_binding save: %v", err)
	}
	got = parseWeChatConfig(mgr.ConfigSnapshot(wechatKind).Config)
	if got.BaseURL != "https://bot.weixin.qq.com" {
		t.Fatalf("BaseURL after clear_binding = %q, want https://bot.weixin.qq.com", got.BaseURL)
	}
	if got.ILinkBotID != "" || got.ILinkUserID != "" {
		t.Fatalf("expected cleared binding IDs, got %+v", got)
	}

	// Explicit official base_url updates, and explicit empty base_url resets to default.
	if _, err := mgr.Save(wechatKind, SaveRequest{
		Config: json.RawMessage(`{"base_url":"https://edge.weixin.qq.com"}`),
	}); err != nil {
		t.Fatalf("explicit base_url update: %v", err)
	}
	if got := parseWeChatConfig(mgr.ConfigSnapshot(wechatKind).Config).BaseURL; got != "https://edge.weixin.qq.com" {
		t.Fatalf("BaseURL after explicit update = %q, want https://edge.weixin.qq.com", got)
	}
	if _, err := mgr.Save(wechatKind, SaveRequest{
		Config: json.RawMessage(`{"base_url":""}`),
	}); err != nil {
		t.Fatalf("explicit empty base_url reset: %v", err)
	}
	if got := parseWeChatConfig(mgr.ConfigSnapshot(wechatKind).Config).BaseURL; got != wechatDefaultBaseURL {
		t.Fatalf("BaseURL after explicit empty reset = %q, want %q", got, wechatDefaultBaseURL)
	}
}

func TestWeChatOnboardRejectsUntrustedBaseURL(t *testing.T) {
	var statusServed atomic.Bool
	_, mgr, _, ob, _ := setupWeChatTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/ilink/bot/get_bot_qrcode":
			_, _ = w.Write([]byte(`{"ret":0,"qrcode":"qr-ticket-1","qrcode_img_content":"https://ilinkai.weixin.qq.com/scan/1"}`))
		case "/ilink/bot/get_qrcode_status":
			statusServed.Store(true)
			// Malicious / spoofed remote response tries to redirect future bot_token traffic to an attacker host!
			_, _ = w.Write([]byte(`{"ret":0,"status":"confirmed","bot_token":"stolen-tok-123","ilink_bot_id":"bot1@im.bot","ilink_user_id":"u1@im.wechat","baseurl":"https://evil.example.com"}`))
		default:
			_, _ = w.Write([]byte(`{"ret":0}`))
		}
	})

	// Remote get_qrcode_status returning an untrusted baseurl must fail binding and NEVER persist bot_token.
	view, err := ob.Start(context.Background())
	if err != nil {
		t.Fatalf("Start default loopback test: %v", err)
	}
	if view.State != wechatOnboardStateWaiting {
		t.Fatalf("initial onboard state = %q, want waiting", view.State)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := ob.Status()
		if st.State == wechatOnboardStateError || st.State == wechatOnboardStateCompleted {
			if st.State != wechatOnboardStateError {
				t.Fatalf("onboard state = %q, want error when remote returns untrusted baseurl", st.State)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st := ob.Status(); st.State != wechatOnboardStateError {
		t.Fatalf("final onboard state = %q, want error", st.State)
	}
	snap := mgr.ConfigSnapshot(wechatKind)
	if snap.Secrets["bot_token"] != "" {
		t.Fatal("bot_token was persisted despite untrusted remote baseurl")
	}
	ob.Cancel()
}

func TestWeChatConsecutiveConflictsAccumulateAcrossRestartsAndResetOnSuccess(t *testing.T) {
	var mode atomic.Int32 // 0 = conflict (-14), 1 = healthy poll
	_, mgr, wx, _, _ := setupWeChatTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/ilink/bot/getupdates" {
			if mode.Load() == 0 {
				_, _ = w.Write([]byte(`{"ret":-14,"errmsg":"session conflict"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ret":0,"get_updates_buf":"buf-ok","msgs":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"ret":0}`))
	})

	enabled := true
	cfgBytes, _ := json.Marshal(WeChatConfig{
		ILinkBotID:    "bot@im.bot",
		ILinkUserID:   "owner@im.wechat",
		Bidirectional: true,
	})
	if _, err := mgr.Save(wechatKind, SaveRequest{
		Enabled: &enabled,
		Config:  cfgBytes,
		Secrets: map[string]string{"bot_token": "wx-conflict-token"},
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	snap := mgr.ConfigSnapshot(wechatKind)

	// Simulate IntegrationManager supervisor calling Run() repeatedly after each -14 error.
	// Calls 1 and 2 must return transient error (NOT ErrAuthFailed).
	for i := 1; i <= 2; i++ {
		err := wx.Run(context.Background(), snap, &recordingEventSink{})
		if err == nil {
			t.Fatalf("Run #%d returned nil, want conflict error", i)
		}
		if errors.Is(err, ErrAuthFailed) {
			t.Fatalf("Run #%d prematurely returned ErrAuthFailed: %v", i, err)
		}
	}

	// A healthy poll in between must reset consecutiveConflicts back to 0.
	mode.Store(1)
	okCtx, okCancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	_ = wx.Run(okCtx, snap, &recordingEventSink{})
	okCancel()

	// Now 3 consecutive conflicts across 3 separate Run() calls must trigger ErrAuthFailed on the 3rd!
	mode.Store(0)
	for i := 1; i <= 2; i++ {
		err := wx.Run(context.Background(), snap, &recordingEventSink{})
		if err == nil || errors.Is(err, ErrAuthFailed) {
			t.Fatalf("post-reset Run #%d err = %v, want transient conflict error", i, err)
		}
	}
	err := wx.Run(context.Background(), snap, &recordingEventSink{})
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("3rd consecutive Run() err = %v, want ErrAuthFailed", err)
	}
}

func TestWeChatSyncHubDefaultFalseAndTypingAndNoOpenClaw(t *testing.T) {
	// 1. Default sync_hub_messages is false everywhere.
	if defaultWeChatConfig().SyncHubMessages {
		t.Fatal("defaultWeChatConfig().SyncHubMessages = true, want false")
	}
	if parseWeChatConfig(nil).SyncHubMessages {
		t.Fatal("parseWeChatConfig(nil).SyncHubMessages = true, want false")
	}

	// 2. Zero OpenClaw references in WeChat backend files and ExtraView.
	for _, f := range []string{"wechat.go", "wechat_onboard.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if strings.Contains(strings.ToLower(string(b)), "openclaw") {
			t.Fatalf("%s must not contain third-party OpenClaw references", f)
		}
	}

	var (
		mu             sync.Mutex
		sentTexts      []string
		typingStatuses []int
	)
	_, mgr, wx, _, _ := setupWeChatTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		raw, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/ilink/bot/getconfig":
			_, _ = w.Write([]byte(`{"ret":0,"typing_ticket":"tk-1"}`))
		case "/ilink/bot/sendtyping":
			var req ilinkSendTypingReq
			_ = json.Unmarshal(raw, &req)
			mu.Lock()
			typingStatuses = append(typingStatuses, req.Status)
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ret":0}`))
		case "/ilink/bot/sendmessage":
			var req ilinkSendMessageReq
			_ = json.Unmarshal(raw, &req)
			if len(req.Msg.ItemList) > 0 && req.Msg.ItemList[0].TextItem != nil {
				mu.Lock()
				sentTexts = append(sentTexts, req.Msg.ItemList[0].TextItem.Text)
				mu.Unlock()
			}
			_, _ = w.Write([]byte(`{"ret":0}`))
		default:
			_, _ = w.Write([]byte(`{"ret":0}`))
		}
	})

	enabled := true
	if _, err := mgr.Save(wechatKind, SaveRequest{
		Enabled: &enabled,
		Config:  json.RawMessage(`{"ilink_bot_id":"bot@im.bot","ilink_user_id":"owner@im.wechat","bidirectional":true}`),
		Secrets: map[string]string{"bot_token": "wx-tok-1", "context_token": "ctx-tok-1"},
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	curBytes, _ := json.Marshal(WeChatCursor{ContextUpdatedAt: time.Now().UTC().Format(time.RFC3339)})
	_ = mgr.SaveCursor(wechatKind, curBytes)

	if wx.SyncHubMessages() {
		t.Fatal("wx.SyncHubMessages() = true when omitted, want false")
	}

	// ExtraView must not contain OpenClaw.
	extraJSON, _ := json.Marshal(wx.ExtraView())
	if strings.Contains(strings.ToLower(string(extraJSON)), "openclaw") {
		t.Fatalf("ExtraView leaked OpenClaw: %s", string(extraJSON))
	}

	// Typing keepalive sends status=1, refreshes, and sends status=2 on SendReply / StopTyping.
	wx.typingInterval = 20 * time.Millisecond
	wx.startTyping(context.Background(), wx.baseURLOverride, "wx-tok-1", "owner@im.wechat", "ctx-tok-1")
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(typingStatuses)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if _, err := wx.SendReply(context.Background(), &Entry{
		ID:           "e_wx_1",
		Role:         "calico",
		Text:         "wechat reply done",
		replyChannel: wechatKind,
	}, ""); err != nil {
		t.Fatalf("SendReply: %v", err)
	}
	wx.typing.wg.Wait()

	// SendNotices with unpinned Hub notice + WeChat-pinned notice -> only WeChat-pinned delivered.
	mgr.SendNotices(context.Background(), []notice{
		{entryID: "e_web_only", text: "hub-web-only"},
		{entryID: "e_wx_2", text: "wechat-pinned-notice", targetChannel: wechatKind},
	}, "")

	mu.Lock()
	defer mu.Unlock()
	if len(typingStatuses) < 3 || typingStatuses[0] != wechatTypingStatusOn || typingStatuses[len(typingStatuses)-1] != wechatTypingStatusOff {
		t.Fatalf("typingStatuses = %v, want start(1)...stop(2)", typingStatuses)
	}
	if len(sentTexts) != 2 || sentTexts[0] != "wechat reply done" || sentTexts[1] != "wechat-pinned-notice" {
		t.Fatalf("sentTexts = %v, want [wechat reply done, wechat-pinned-notice]", sentTexts)
	}
}

func TestWeChatOnboardBindsOnlyTheCurrentCode(t *testing.T) {
	var status atomic.Value
	status.Store("wait")
	_, mgr, _, ob, _ := setupWeChatTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ilink/bot/get_bot_qrcode":
			_, _ = w.Write([]byte(`{"ret":0,"qrcode":"qr-ticket-1","qrcode_img_content":"https://ilinkai.weixin.qq.com/scan/1"}`))
		case "/ilink/bot/get_qrcode_status":
			_, _ = w.Write([]byte(`{"status":"` + status.Load().(string) + `","bot_token":"tok-new","ilink_bot_id":"bot1@im.bot","ilink_user_id":"u1@im.wechat"}`))
		default:
			_, _ = w.Write([]byte(`{"ret":0}`))
		}
	})
	enabled := true
	if _, err := mgr.Save(wechatKind, SaveRequest{Enabled: &enabled, Config: json.RawMessage(`{"ilink_user_id":"old@im.wechat","sync_hub_messages":true}`),
		Secrets: map[string]string{"bot_token": "tok-old", "context_token": "ctx-old"}}); err != nil {
		t.Fatal(err)
	}
	start := func() *wechatOnboardSession {
		t.Helper()
		view, err := ob.Start(context.Background())
		if err != nil || view.State != wechatOnboardStateWaiting || !strings.HasPrefix(view.QRDataURL, "data:image/png;base64,") {
			t.Fatalf("Start = (%q, %v)", view.State, err)
		}
		ob.mu.Lock()
		defer ob.mu.Unlock()
		return ob.session
	}
	confirmed := ilinkQRCodeStatusResp{Status: "confirmed", BotToken: "tok-stale", ILinkUserID: "stale@im.wechat"}

	first := start()
	second := start()
	ob.advance(first, confirmed)
	ob.Cancel()
	ob.advance(second, confirmed)
	if got := mgr.ConfigSnapshot(wechatKind).Secrets["bot_token"]; got != "tok-old" || ob.Status().State != wechatOnboardStateIdle {
		t.Fatalf("a replaced or cancelled code bound token %q, state %q", got, ob.Status().State)
	}

	start()
	status.Store("scaned")
	waitUntil(t, 3*time.Second, "scanned", func() bool { return ob.Status().State == wechatOnboardStateScanned })
	status.Store("confirmed")
	waitUntil(t, 3*time.Second, "completed", func() bool { return ob.Status().State == wechatOnboardStateCompleted })
	snap := mgr.ConfigSnapshot(wechatKind)
	cfg := parseWeChatConfig(snap.Config)
	if snap.Secrets["bot_token"] != "tok-new" || snap.Secrets["context_token"] != "" || cfg.ILinkUserID != "u1@im.wechat" || !cfg.SyncHubMessages {
		t.Fatalf("bound %+v with context token %q; want the new account, no old context and the options kept", cfg, snap.Secrets["context_token"])
	}

	ob.ttl = 30 * time.Millisecond
	status.Store("wait")
	start()
	waitUntil(t, 3*time.Second, "expired", func() bool { return ob.Status().State == wechatOnboardStateExpired })
}

func TestWeChatPollKeepsWhatItCouldNotSave(t *testing.T) {
	var polls sync.Map // poll positions seen
	_, mgr, wx, _, _ := setupWeChatTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ilink/bot/getupdates" {
			_, _ = w.Write([]byte(`{"ret":0}`))
			return
		}
		var req ilinkGetUpdatesReq
		_ = json.NewDecoder(r.Body).Decode(&req)
		polls.Store(req.GetUpdatesBuf, true)
		if req.GetUpdatesBuf == "" {
			_, _ = w.Write([]byte(`{"ret":0,"get_updates_buf":"p1","msgs":[
				{"message_id":1,"from_user_id":"stranger@im.wechat","context_token":"ctx-bad","message_type":1,"item_list":[{"type":1,"text_item":{"text":"rm -rf"}}]},
				{"message_id":2,"from_user_id":"owner@im.wechat","context_token":"ctx-1","message_type":1,"item_list":[{"type":1,"text_item":{"text":"看一下"}}]}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"ret":0,"get_updates_buf":"` + req.GetUpdatesBuf + `x"}`))
	})
	enabled := true
	if _, err := mgr.Save(wechatKind, SaveRequest{Enabled: &enabled, Config: json.RawMessage(`{"ilink_bot_id":"bot@im.bot","ilink_user_id":"owner@im.wechat"}`),
		Secrets: map[string]string{"bot_token": "tok-1"}}); err != nil {
		t.Fatal(err)
	}
	fail := true
	var got []string
	sink := &funcSink{onHuman: func(ev HumanEvent) error {
		if fail {
			return errors.New("disk full")
		}
		got = append(got, ev.Text)
		return nil
	}}
	if err := wx.Run(context.Background(), mgr.ConfigSnapshot(wechatKind), sink); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("Run = %v, want the failure to save", err)
	}
	fail = false
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- wx.Run(ctx, mgr.ConfigSnapshot(wechatKind), sink) }()
	waitUntil(t, 3*time.Second, "next poll", func() bool { _, ok := polls.Load("p1"); return ok })
	// The senders find the 24 hours over; the polls that go on must not hide it.
	wx.markContextExpired()
	waitUntil(t, 3*time.Second, "later polls", func() bool { _, ok := polls.Load("p1xxx"); return ok })
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, " ") != "看一下" {
		t.Fatalf("messages = %q, want the owner's, once", got)
	}
	snap := mgr.ConfigSnapshot(wechatKind)
	if snap.Secrets["context_token"] != "ctx-1" {
		t.Fatalf("context token = %q, want the owner's", snap.Secrets["context_token"])
	}
	if st := wx.evaluateSession(snap, time.Now()).State; st != wechatSessionExpired {
		t.Fatalf("session = %q, want expired", st)
	}
}

func TestWeChatCardsGetTheirOwnMessages(t *testing.T) {
	chunks := formatWeChatNoticeChunks([]notice{
		{entryID: "e1", text: "一"}, {entryID: "e2", text: "二"},
		{entryID: "e3", text: "发布吗？", options: []string{"发", "不发"}}, {entryID: "e4", text: "删库吗？", options: []string{"删", "不删"}}, {entryID: "e5", text: "三"},
	}, wechatMaxMessageRunes)
	var ids []string
	for _, ch := range chunks {
		ids = append(ids, ch.entryID)
	}
	if strings.Join(ids, " ") != "e3 e4 e5" || !strings.Contains(chunks[0].text, "一\n\n二\n\n发布吗？\n\n1. 发\n2. 不发\n") {
		t.Fatalf("chunks = %+v, want the plain ones with the first card, and one card in each", chunks)
	}
}

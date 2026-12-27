package calico

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func setupTelegramTestEnv(t *testing.T, handler http.HandlerFunc) (*Super, *IntegrationManager, *TelegramAdapter, *httptest.Server) {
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

	tg := newTelegramAdapter(sp, mgr)
	tg.apiBaseURL = srv.URL
	tg.retryBase = time.Millisecond
	tg.pollTimeoutSec = 0
	tg.pollIdleDelay = 5 * time.Millisecond
	tg.sleepFn = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	sp.telegram = tg
	mgr.Register(tg)
	return sp, mgr, tg, srv
}

func TestTelegramConfigDefaultsAndAllowedUserIDsValidation(t *testing.T) {
	// sync_hub_messages must default to false everywhere.
	def := defaultTelegramConfig()
	if def.SyncHubMessages {
		t.Fatalf("defaultTelegramConfig().SyncHubMessages = true, want false")
	}
	if !def.Bidirectional {
		t.Fatalf("defaultTelegramConfig().Bidirectional = false, want true")
	}
	parsedNil := parseTelegramConfig(nil)
	if parsedNil.SyncHubMessages {
		t.Fatalf("parseTelegramConfig(nil).SyncHubMessages = true, want false")
	}

	_, _, tg, _ := setupTelegramTestEnv(t, func(http.ResponseWriter, *http.Request) {})

	// Bidirectional with chat_id but empty allowed_user_ids must be rejected.
	if _, err := tg.ValidateSave(json.RawMessage(`{"chat_id":"-100123456","bidirectional":true}`)); err == nil {
		t.Fatal("ValidateSave accepted bidirectional config without allowed_user_ids")
	}

	// Non-positive or invalid IDs must be rejected; without its topic, the bot would take in the whole group.
	for _, bad := range []string{
		`{"chat_id":"123","allowed_user_ids":[0]}`,
		`{"chat_id":"123","allowed_user_ids":[-42]}`,
		`{"chat_id":"123","allowed_user_ids":["not-a-number"]}`,
		`{"chat_id":"123","allowed_user_ids":"123,abc"}`,
		`{"chat_id":"123","allowed_user_ids":[1],"message_thread_id":"abc"}`,
		`{"chat_id":"123","allowed_user_ids":[1],"message_thread_id":1.5}`,
		`{"chat_id":"123","allowed_user_ids":[1],"message_thread_id":-3}`,
	} {
		if _, err := tg.ValidateSave(json.RawMessage(bad)); err == nil {
			t.Fatalf("ValidateSave unexpectedly accepted %s", bad)
		}
	}

	// Valid comma-separated or array allowed_user_ids normalize & deduplicate cleanly.
	out, err := tg.ValidateSave(json.RawMessage(`{"chat_id":"-100123456","allowed_user_ids":"111, 222, 111"}`))
	if err != nil {
		t.Fatalf("ValidateSave valid string allowlist: %v", err)
	}
	got := parseTelegramConfig(out)
	if len(got.AllowedUserIDs) != 2 || got.AllowedUserIDs[0] != 111 || got.AllowedUserIDs[1] != 222 {
		t.Fatalf("normalized AllowedUserIDs = %v, want [111 222]", got.AllowedUserIDs)
	}
	if got.SyncHubMessages {
		t.Fatalf("SyncHubMessages = true when omitted, want false")
	}

	// Clearing config (empty chat_id) is allowed even with empty allowed_user_ids.
	if _, err := tg.ValidateSave(json.RawMessage(`{"chat_id":"","allowed_user_ids":[],"bidirectional":true}`)); err != nil {
		t.Fatalf("ValidateSave empty reset failed: %v", err)
	}

	// One-way notify mode does not require allowed_user_ids.
	if _, err := tg.ValidateSave(json.RawMessage(`{"chat_id":"-100123456","bidirectional":false}`)); err != nil {
		t.Fatalf("ValidateSave one-way notify failed: %v", err)
	}

	// IsConfigured enforces allowed_user_ids in bidirectional mode.
	cfgNoAllow := IntegrationConfig{
		Kind:    telegramKind,
		Config:  json.RawMessage(`{"chat_id":"-100123456","bidirectional":true}`),
		Secrets: map[string]string{"bot_token": "123:ABC"},
	}
	if tg.IsConfigured(cfgNoAllow) {
		t.Fatal("IsConfigured returned true for bidirectional config without allowed_user_ids")
	}
	cfgWithAllow := IntegrationConfig{
		Kind:    telegramKind,
		Config:  json.RawMessage(`{"chat_id":"-100123456","allowed_user_ids":[777],"bidirectional":true}`),
		Secrets: map[string]string{"bot_token": "123:ABC"},
	}
	if !tg.IsConfigured(cfgWithAllow) {
		t.Fatal("IsConfigured returned false for valid bidirectional config with allowed_user_ids")
	}
	cfgOneWay := IntegrationConfig{
		Kind:    telegramKind,
		Config:  json.RawMessage(`{"chat_id":"-100123456","bidirectional":false}`),
		Secrets: map[string]string{"bot_token": "123:ABC"},
	}
	if !tg.IsConfigured(cfgOneWay) {
		t.Fatal("IsConfigured returned false for valid one-way config")
	}

	// Run refuses to start bidirectional polling without allowed_user_ids.
	err = tg.Run(context.Background(), cfgNoAllow, nil)
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("Run without allowed_user_ids err = %v, want ErrAuthFailed", err)
	}
}

func TestTelegramGroupChatSenderAllowlistAndNoPairCommand(t *testing.T) {
	const (
		token       = "123456:TEST_SECURITY_TOKEN"
		groupChatID = int64(-10099887766)
		ownerID     = int64(50001)
		intruderID  = int64(99999)
	)

	var (
		mu             sync.Mutex
		servedOnce     bool
		setCmdCalled   bool
		delHookCalled  bool
		sentMessages   []string
		answeredCBs    []map[string]any
		clearedMarkups int
	)

	sp, mgr, tg, _ := setupTelegramTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		method := strings.TrimPrefix(r.URL.Path, "/bot"+token+"/")
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "getMe":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":4242,"is_bot":true,"first_name":"Calico","username":"calico_test_bot"}}`))
		case "deleteWebhook":
			delHookCalled = true
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		case "setMyCommands":
			setCmdCalled = true
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		case "getUpdates":
			if servedOnce {
				_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))
				return
			}
			servedOnce = true
			updates := []telegramUpdate{
				// 1. Intruder in the configured group chat tries /pair -> MUST BE REJECTED.
				{
					UpdateID: 101,
					Message: &telegramMessage{
						MessageID: 1,
						Chat:      telegramChat{ID: groupChatID, Type: "supergroup"},
						From:      &telegramUser{ID: intruderID, Username: "intruder"},
						Text:      "/pair",
					},
				},
				// 2. Intruder in the configured group chat sends normal prompt -> MUST BE REJECTED.
				{
					UpdateID: 102,
					Message: &telegramMessage{
						MessageID: 2,
						Chat:      telegramChat{ID: groupChatID, Type: "supergroup"},
						From:      &telegramUser{ID: intruderID, Username: "intruder"},
						Text:      "delete everything",
					},
				},
				// 3. Anonymous admin (From == nil) in the configured group chat -> MUST BE REJECTED.
				{
					UpdateID: 103,
					Message: &telegramMessage{
						MessageID: 3,
						Chat:      telegramChat{ID: groupChatID, Type: "supergroup"},
						From:      nil,
						Text:      "anonymous command",
					},
				},
				// 4. Intruder taps inline option button in the configured group chat -> MUST BE REJECTED without clearing buttons.
				{
					UpdateID: 104,
					CallbackQuery: &telegramCallbackQuery{
						ID:   "cb-intruder",
						From: &telegramUser{ID: intruderID, Username: "intruder"},
						Message: &telegramMessage{
							MessageID: 55,
							Chat:      telegramChat{ID: groupChatID, Type: "supergroup"},
						},
						Data: "opt:e_opt_1:1",
					},
				},
				// 5. Owner sends "/pair" -> /pair command is removed, so it is NOT intercepted to mint any pairing code; flows as normal text.
				{
					UpdateID: 105,
					Message: &telegramMessage{
						MessageID: 4,
						Chat:      telegramChat{ID: groupChatID, Type: "supergroup"},
						From:      &telegramUser{ID: ownerID, Username: "owner"},
						Text:      "/pair",
					},
				},
				// 6. Owner sends normal chat message -> ACCEPTED.
				{
					UpdateID: 106,
					Message: &telegramMessage{
						MessageID: 5,
						Chat:      telegramChat{ID: groupChatID, Type: "supergroup"},
						From:      &telegramUser{ID: ownerID, Username: "owner"},
						Text:      "owner legitimate message",
					},
				},
				// 7. Owner taps inline option button -> ACCEPTED and buttons cleared.
				{
					UpdateID: 107,
					CallbackQuery: &telegramCallbackQuery{
						ID:   "cb-owner",
						From: &telegramUser{ID: ownerID, Username: "owner"},
						Message: &telegramMessage{
							MessageID: 55,
							Chat:      telegramChat{ID: groupChatID, Type: "supergroup"},
						},
						Data: "opt:e_opt_1:1",
					},
				},
			}
			b, _ := json.Marshal(map[string]any{"ok": true, "result": updates})
			_, _ = w.Write(b)
		case "sendMessage":
			sentMessages = append(sentMessages, string(raw))
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":900}}`))
		case "answerCallbackQuery":
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			answeredCBs = append(answeredCBs, m)
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		case "editMessageReplyMarkup":
			clearedMarkups++
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		}
	})

	// Seed an open decision card for callback testing.
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries, &Entry{
		ID:      "e_opt_1",
		Role:    "calico",
		Thread:  mainThread,
		Text:    "Deploy now?",
		Options: []string{"Ship it", "Hold"},
		At:      time.Now(),
	})
	sp.mu.Unlock()

	cfgBytes, _ := json.Marshal(TelegramConfig{
		ChatID:         strconv.FormatInt(groupChatID, 10),
		AllowedUserIDs: []int64{ownerID},
		Bidirectional:  true,
	})
	enabled := true
	if _, err := mgr.Save(telegramKind, SaveRequest{
		Enabled: &enabled,
		Config:  cfgBytes,
		Secrets: map[string]string{"bot_token": token},
	}); err != nil {
		t.Fatalf("save telegram config: %v", err)
	}

	sink := &recordingEventSink{}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if len(sink.humanEvents()) >= 3 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()

	if err := tg.Run(ctx, mgr.ConfigSnapshot(telegramKind), sink); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}

	evs := sink.humanEvents()
	if len(evs) != 3 {
		t.Fatalf("emitted human events = %d (%+v), want 3 (owner /pair text, owner message, owner callback)", len(evs), evs)
	}
	if evs[0].Text != "/pair" || evs[1].Text != "owner legitimate message" || !evs[2].Pick || evs[2].ReEntryID != "e_opt_1" || evs[2].Text != "Ship it" {
		t.Fatalf("unexpected emitted events: %+v", evs)
	}
	for _, ev := range evs {
		if strings.Contains(ev.Text, "delete everything") || strings.Contains(ev.Text, "anonymous") {
			t.Fatalf("unauthorized sender leaked into EventSink: %+v", ev)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if !delHookCalled {
		t.Fatal("expected deleteWebhook to be called before polling")
	}
	if setCmdCalled {
		t.Fatal("setMyCommands must not be called (legacy Chinese slash menu removed)")
	}
	if len(sentMessages) != 0 {
		t.Fatalf("expected 0 direct bot replies (no /pair code generated), got %v", sentMessages)
	}
	if clearedMarkups != 1 {
		t.Fatalf("editMessageReplyMarkup calls = %d, want 1 (only after owner's tap, never intruder's)", clearedMarkups)
	}
	if len(answeredCBs) != 1 || answeredCBs[0]["callback_query_id"] != "cb-owner" {
		t.Fatalf("answered taps = %+v, want only the owner's", answeredCBs)
	}
}

func TestTelegramSharedHTTPClientPoolReuse(t *testing.T) {
	tg := newTelegramAdapter(nil, nil)

	c1, err := tg.getHTTPClient("", false)
	if err != nil {
		t.Fatalf("getHTTPClient #1: %v", err)
	}
	c2, err := tg.getHTTPClient("", false)
	if err != nil {
		t.Fatalf("getHTTPClient #2: %v", err)
	}
	p1, err := tg.getHTTPClient("", true)
	if err != nil {
		t.Fatalf("getHTTPClient poll #1: %v", err)
	}
	if c1 != c2 {
		t.Fatal("repeated getHTTPClient calls did not reuse the same *http.Client instance")
	}
	if c1.Transport != p1.Transport {
		t.Fatal("API client and poll client did not share the same *http.Transport connection pool")
	}

	// Switching proxy URL rotates to a new pooled transport and reuses it consistently.
	cProxy1, err := tg.getHTTPClient("http://127.0.0.1:7890", false)
	if err != nil {
		t.Fatalf("getHTTPClient proxy #1: %v", err)
	}
	cProxy2, err := tg.getHTTPClient("http://127.0.0.1:7890", false)
	if err != nil {
		t.Fatalf("getHTTPClient proxy #2: %v", err)
	}
	if cProxy1 == c1 || cProxy1.Transport == c1.Transport {
		t.Fatal("changing proxy URL must allocate a new transport pool")
	}
	if cProxy1 != cProxy2 {
		t.Fatal("repeated proxy getHTTPClient calls did not reuse the proxy *http.Client pool")
	}
}

func TestTelegramTypingKeepaliveAndRetryAndSecretScrubbing(t *testing.T) {
	const token = "987654:SUPER_SECRET_TG_TOKEN"
	var typingCount atomic.Int32
	var sendAttempts atomic.Int32

	_, mgr, tg, _ := setupTelegramTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		method := strings.TrimPrefix(r.URL.Path, "/bot"+token+"/")
		switch method {
		case "sendChatAction":
			typingCount.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		case "sendMessage":
			n := sendAttempts.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":1}}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":777}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		}
	})

	cfgBytes, _ := json.Marshal(TelegramConfig{
		ChatID:         "123456789",
		AllowedUserIDs: []int64{123456789},
		Bidirectional:  true,
	})
	enabled := true
	if _, err := mgr.Save(telegramKind, SaveRequest{
		Enabled: &enabled,
		Config:  cfgBytes,
		Secrets: map[string]string{"bot_token": token},
	}); err != nil {
		t.Fatalf("save: %v", err)
	}

	tg.typingInterval = 20 * time.Millisecond
	client, err := tg.getHTTPClient("", false)
	if err != nil {
		t.Fatalf("getHTTPClient: %v", err)
	}
	tg.startTyping(context.Background(), client, token, parseTelegramConfig(cfgBytes))

	deadline := time.Now().Add(500 * time.Millisecond)
	for typingCount.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if typingCount.Load() < 2 {
		t.Fatalf("typingCount = %d, want >= 2 refreshes", typingCount.Load())
	}

	// SendReply stops typing and retries transient 429 cleanly.
	rcpt, err := tg.SendReply(context.Background(), &Entry{
		ID:           "e_tg_1",
		Role:         "calico",
		Text:         "All checks passed.",
		replyChannel: telegramKind,
	}, "")
	if err != nil {
		t.Fatalf("SendReply: %v", err)
	}
	if rcpt.ExternalID != "987654:123456789:777" {
		t.Fatalf("ExternalID = %q, want bot, chat and message", rcpt.ExternalID)
	}
	if sendAttempts.Load() != 2 {
		t.Fatalf("sendAttempts = %d, want 2 (1 retry after 429)", sendAttempts.Load())
	}
	tg.typing.wg.Wait()

	// Secret scrubbing removes raw bot token and proxy userinfo.
	scrubbed := scrubTelegramSecrets("Post https://api.telegram.org/bot"+token+"/sendMessage via http://alice:pw@127.0.0.1:7890", token)
	if strings.Contains(scrubbed, token) || strings.Contains(scrubbed, "alice:pw") {
		t.Fatalf("scrubTelegramSecrets leaked credentials: %s", scrubbed)
	}
}

func TestTelegramSyncHubMessagesOffByDefaultIsolatesHubNotices(t *testing.T) {
	const token = "111222:SYNC_HUB_TOKEN"
	var mu sync.Mutex
	var sent []string

	_, mgr, tg, _ := setupTelegramTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			sent = append(sent, string(raw))
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":10}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	})

	// Omit sync_hub_messages in config JSON -> defaults to false.
	enabled := true
	if _, err := mgr.Save(telegramKind, SaveRequest{
		Enabled: &enabled,
		Config:  json.RawMessage(`{"chat_id":"10001","allowed_user_ids":[10001],"bidirectional":true}`),
		Secrets: map[string]string{"bot_token": token},
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	if tg.SyncHubMessages() {
		t.Fatal("SyncHubMessages() = true when omitted, want false")
	}

	// SendNotices with 1 unpinned Hub notice + 1 Telegram-pinned notice -> only Telegram-pinned delivered.
	mgr.SendNotices(context.Background(), []notice{
		{entryID: "e_web", text: "hub-web-only"},
		{entryID: "e_tg", text: "telegram-pinned-only", targetChannel: telegramKind},
	}, "")

	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 1 || !strings.Contains(sent[0], "telegram-pinned-only") || strings.Contains(sent[0], "hub-web-only") {
		t.Fatalf("sent notices = %v, want only telegram-pinned-only", sent)
	}
}

type recordingEventSink struct {
	mu     sync.Mutex
	humans []HumanEvent
	health IntegrationHealth
}

func (r *recordingEventSink) EmitHuman(_ context.Context, ev HumanEvent) error {
	r.mu.Lock()
	r.humans = append(r.humans, ev)
	r.mu.Unlock()
	return nil
}

func (r *recordingEventSink) EmitEvent(_ context.Context, _ ExternalEvent) (bool, error) {
	return true, nil
}

func (r *recordingEventSink) ReportHealth(state HealthState, detail string) {
	r.mu.Lock()
	r.health = IntegrationHealth{State: state, Detail: detail}
	r.mu.Unlock()
}

func (r *recordingEventSink) humanEvents() []HumanEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]HumanEvent(nil), r.humans...)
}

func enableTelegram(t *testing.T, mgr *IntegrationManager, token string, owner int64) {
	t.Helper()
	cfg, _ := json.Marshal(TelegramConfig{ChatID: strconv.FormatInt(owner, 10), AllowedUserIDs: []int64{owner}, Bidirectional: true})
	enabled := true
	if _, err := mgr.Save(telegramKind, SaveRequest{Enabled: &enabled, Config: cfg, Secrets: map[string]string{"bot_token": token}}); err != nil {
		t.Fatalf("save: %v", err)
	}
}

// fakeBotAPI is a bot whose updates stay until they are confirmed by offset.
type fakeBotAPI struct {
	mu      sync.Mutex
	id      int64
	updates []telegramUpdate
	sent    int64     // messages sent: the first is 901
	texts   []string  // of those
	cleared []float64 // messages whose buttons were removed
	polls   int
	fail    int  // polls to fail
	again   bool // the next poll brings everything again
	refuse  bool // messages are not taken
}

func (f *fakeBotAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	var result any = true
	switch r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:] {
	case "getMe":
		result = telegramBotInfo{ID: f.id, IsBot: true, Username: "calico_test_bot"}
	case "getUpdates":
		f.polls++
		if f.fail > 0 {
			f.fail--
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		offset, _ := body["offset"].(float64)
		if f.again {
			f.again, offset = false, 0
		}
		pending := []telegramUpdate{}
		for _, u := range f.updates {
			if u.UpdateID >= int64(offset) {
				pending = append(pending, u)
			}
		}
		result = pending
	case "sendMessage":
		if f.refuse {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		f.sent++
		text, _ := body["text"].(string)
		f.texts = append(f.texts, text)
		result = telegramSentMsgResult{MessageID: 900 + f.sent}
	case "editMessageReplyMarkup":
		id, _ := body["message_id"].(float64)
		f.cleared = append(f.cleared, id)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
}

func (f *fakeBotAPI) say(updateID, from int64, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updates = append(f.updates, telegramUpdate{UpdateID: updateID, Message: &telegramMessage{
		MessageID: 1000 + updateID, Chat: telegramChat{ID: from, Type: "private"}, From: &telegramUser{ID: from}, Text: text,
	}})
}

type funcSink struct {
	recordingEventSink
	onHuman func(HumanEvent) error
}

func (s *funcSink) EmitHuman(_ context.Context, ev HumanEvent) error { return s.onHuman(ev) }

func TestTelegramKeepsMessagesItCouldNotSave(t *testing.T) {
	const owner = int64(777)
	bot := &fakeBotAPI{id: 1}
	_, mgr, tg, _ := setupTelegramTestEnv(t, bot.ServeHTTP)
	enableTelegram(t, mgr, "1:TOKEN", owner)
	bot.say(10, owner, "/start")
	for i, text := range []string{"one", "two", "three"} {
		bot.say(int64(11+i), owner, text)
	}

	var got []string
	run := func(want int, fail string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return tg.Run(ctx, mgr.ConfigSnapshot(telegramKind), &funcSink{onHuman: func(ev HumanEvent) error {
			if ev.Text == fail {
				return errors.New("disk full")
			}
			if got = append(got, ev.Text); len(got) == want {
				cancel()
			}
			return nil
		}})
	}
	if err := run(0, "two"); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("Run = %v, want the failure to save", err)
	}
	if err := run(3, ""); err != nil {
		t.Fatal(err)
	}
	// Another bot counts its updates from its own start.
	bot.mu.Lock()
	bot.id, bot.updates = 2, nil
	bot.mu.Unlock()
	enableTelegram(t, mgr, "2:TOKEN", owner)
	bot.say(5, owner, "four")
	if err := run(4, ""); err != nil {
		t.Fatal(err)
	}
	if want := "one two three four"; strings.Join(got, " ") != want {
		t.Fatalf("messages = %q, want %q", got, want)
	}
}

// A typed number answers the card this chat shows, never a newer one that only
// the page has.
func TestTelegramTypedPickAnswersTheCardInThatChat(t *testing.T) {
	const owner = int64(777)
	bot := &fakeBotAPI{id: 1}
	sp, mgr, tg, _ := setupTelegramTestEnv(t, bot.ServeHTTP)
	enableTelegram(t, mgr, "1:TOKEN", owner)

	sp.mu.Lock()
	here := sp.addEntryReplyLocked("calico", mainThread, "发布吗？", "", "", nil, []string{"发", "不发"}, false)
	sent := *here
	sp.mu.Unlock()
	sent.replyChannel = telegramKind
	if r := mgr.SendReply(context.Background(), &sent, ""); len(r) != 1 {
		t.Fatalf("receipts = %+v, want one", r)
	}
	sp.mu.Lock()
	page := sp.addEntryReplyLocked("calico", mainThread, "删库吗？", "", "", nil, []string{"删", "不删"}, false)
	page.At = here.At.Add(time.Minute)
	sp.mu.Unlock()

	bot.say(1, owner, "1")
	bot.say(2, owner, "2") // nothing is open there any more: an ordinary message
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- tg.Run(ctx, mgr.ConfigSnapshot(telegramKind), &managerSink{mgr: mgr, kind: telegramKind})
	}()
	waitUntil(t, 3*time.Second, "both messages", func() bool {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		last := sp.st.Entries[len(sp.st.Entries)-1]
		return last.Role == "user" && last.Text == "2"
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if p := sp.findEntryLocked(here.ID).Pick; p == nil || p.Text != "发" {
		t.Fatalf("pick on the chat's card = %+v, want 发", p)
	}
	if p := sp.findEntryLocked(page.ID).Pick; p != nil && p.State == "picked" {
		t.Fatalf("pick on the page's card = %+v, want none", p)
	}
	if len(bot.cleared) != 1 || bot.cleared[0] != 901 {
		t.Fatalf("buttons removed from %v, want message 901", bot.cleared)
	}
}

func TestTelegramRedirectDoesNotLeakTheToken(t *testing.T) {
	var hits atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(elsewhere.Close)
	_, _, tg, _ := setupTelegramTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
	})
	res := tg.Test(context.Background(), IntegrationConfig{
		Config:  json.RawMessage(`{"chat_id":"777","allowed_user_ids":[777]}`),
		Secrets: map[string]string{"bot_token": "1:SECRET_TOKEN"},
	})
	if res.OK || strings.Contains(res.Message, "SECRET_TOKEN") || hits.Load() != 0 {
		t.Fatalf("result = %+v, requests elsewhere = %d; want a refusal without the token", res, hits.Load())
	}
}

// A quota card is answered by switching the engine: the assistant it would
// otherwise go to is the one that ran out.
func TestChannelPickOnQuotaCardSwitchesEngine(t *testing.T) {
	sp, db, _ := newPendingTestEnv(t)
	sp.integrations = newIntegrationManager(sp, db, nil)
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	card := sp.addEntryReplyLocked("calico", mainThread, "额度已用完", "", "quota-switch", nil, []string{"切换到 Codex"}, false)
	card.SwitchOptions = []RouterSwitchOption{{Label: "切换到 Codex", Kind: "codex", Model: "gpt-5.4"}}
	triggers := len(sp.st.Triggers)
	sp.mu.Unlock()
	sink := &recordingEventSink{}

	pick := func(id string, index int) channelPick {
		t.Helper()
		p, err := sp.integrations.pickOption(context.Background(), sink, HumanEvent{Source: telegramKind, DedupKey: id}, card.ID, index)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := pick("a", 7); p.problem == "" || card.Pick != nil {
		t.Fatalf("bad option = %+v, card %+v; want a problem and the card still open", p, card.Pick)
	}
	for range 2 { // the second is the same tap again
		if p := pick("b", 0); p.problem != "" || p.option != "切换到 Codex" {
			t.Fatalf("pick = %+v", p)
		}
	}
	card.Pick.Text = "别的" // chosen elsewhere first
	if p := pick("c", 0); p.problem == "" || p.open {
		t.Fatalf("pick on an answered card = %+v, want a problem and its buttons gone", p)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st.Settings.RouterKind != "codex" || card.Pick == nil || len(sink.humanEvents()) != 0 || len(sp.st.Triggers) != triggers {
		t.Fatalf("engine %q, pick %+v, %d messages; want codex switched without asking the assistant", sp.st.Settings.RouterKind, card.Pick, len(sink.humanEvents()))
	}
}

package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bibibox/calico/internal/channel"
	"github.com/bibibox/calico/internal/channel/channeltest"
	"github.com/bibibox/calico/internal/integration"
)

func setup(t *testing.T, handler http.HandlerFunc) (*channeltest.Hub, *Adapter) {
	t.Helper()
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	t.Setenv("no_proxy", "127.0.0.1,localhost")
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	hub := &channeltest.Hub{}
	tg := New(hub)
	hub.Channel = tg
	tg.APIBase = srv.URL
	tg.RetryBase = time.Millisecond
	tg.PollTimeoutSec = 0
	tg.PollIdle = 5 * time.Millisecond
	tg.Sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	return hub, tg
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

	_, tg := setup(t, func(http.ResponseWriter, *http.Request) {})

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
	cfgNoAllow := integration.Config{
		Kind:    Kind,
		Config:  json.RawMessage(`{"chat_id":"-100123456","bidirectional":true}`),
		Secrets: map[string]string{"bot_token": "123:ABC"},
	}
	if tg.IsConfigured(cfgNoAllow) {
		t.Fatal("IsConfigured returned true for bidirectional config without allowed_user_ids")
	}
	cfgWithAllow := integration.Config{
		Kind:    Kind,
		Config:  json.RawMessage(`{"chat_id":"-100123456","allowed_user_ids":[777],"bidirectional":true}`),
		Secrets: map[string]string{"bot_token": "123:ABC"},
	}
	if !tg.IsConfigured(cfgWithAllow) {
		t.Fatal("IsConfigured returned false for valid bidirectional config with allowed_user_ids")
	}
	cfgOneWay := integration.Config{
		Kind:    Kind,
		Config:  json.RawMessage(`{"chat_id":"-100123456","bidirectional":false}`),
		Secrets: map[string]string{"bot_token": "123:ABC"},
	}
	if !tg.IsConfigured(cfgOneWay) {
		t.Fatal("IsConfigured returned false for valid one-way config")
	}

	// Run refuses to start bidirectional polling without allowed_user_ids.
	err = tg.Run(context.Background(), cfgNoAllow, nil)
	if !errors.Is(err, integration.ErrAuthFailed) {
		t.Fatalf("Run without allowed_user_ids err = %v, want integration.ErrAuthFailed", err)
	}
}

func TestTelegramSharedHTTPClientPoolReuse(t *testing.T) {
	tg := New(nil)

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

	hub, tg := setup(t, func(w http.ResponseWriter, r *http.Request) {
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

	cfgBytes, _ := json.Marshal(Config{
		ChatID:         "123456789",
		AllowedUserIDs: []int64{123456789},
		Bidirectional:  true,
	})
	if err := hub.Save(string(cfgBytes), map[string]string{"bot_token": token}); err != nil {
		t.Fatalf("save: %v", err)
	}

	tg.TypingInterval = 20 * time.Millisecond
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

	// Send retries transient 429 cleanly.
	rcpt, err := tg.Send(context.Background(), []channel.Card{{EntryID: "e_tg_1", Text: "All checks passed."}})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if rcpt.MessageID != "987654:123456789:777" {
		t.Fatalf("MessageID = %q, want bot, chat and message", rcpt.MessageID)
	}
	if sendAttempts.Load() != 2 {
		t.Fatalf("sendAttempts = %d, want 2 (1 retry after 429)", sendAttempts.Load())
	}
	tg.StopTyping()
	tg.typing.Wait()

	// Secret scrubbing removes raw bot token and proxy userinfo.
	scrubbed := scrubTelegramSecrets("Post https://api.telegram.org/bot"+token+"/sendMessage via http://alice:pw@127.0.0.1:7890", token)
	if strings.Contains(scrubbed, token) || strings.Contains(scrubbed, "alice:pw") {
		t.Fatalf("scrubTelegramSecrets leaked credentials: %s", scrubbed)
	}
}

func TestMarkdownToTelegramHTML(t *testing.T) {
	md := strings.Join([]string{
		"## Build Summary",
		"",
		"Status: **passed** with *zero* warnings and `go test ./...`.",
		"See [Release Notes](https://example.com/releases?v=1&x=2) and raw <tag> & \"quotes\".",
		"",
		"```go",
		"if a < b && c > d {",
		"    fmt.Println(\"ok\")",
		"}",
		"```",
	}, "\n")

	got := markdownToTelegramHTML(md)
	for _, want := range []string{
		"<b>Build Summary</b>",
		"<b>passed</b>",
		"<i>zero</i>",
		"<code>go test ./...</code>",
		`<a href="https://example.com/releases?v=1&amp;x=2">Release Notes</a>`,
		"&lt;tag&gt; &amp; &#34;quotes&#34;",
		`<pre><code class="language-go">if a &lt; b &amp;&amp; c &gt; d {`,
		"</code></pre>",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("markdownToTelegramHTML missing %q\ngot:\n%s", want, got)
		}
	}

	// Unclosed code fence must still produce balanced tags.
	unclosed := markdownToTelegramHTML("```python\nprint(1 < 2)")
	if !strings.Contains(unclosed, `<pre><code class="language-python">`) || !strings.HasSuffix(unclosed, "</code></pre>") {
		t.Fatalf("unclosed fence not balanced: %q", unclosed)
	}

	// Unsafe javascript: links must not become <a href=...>.
	unsafe := markdownToTelegramHTML("[click](javascript:alert(1))")
	if strings.Contains(unsafe, "<a href=") {
		t.Fatalf("unsafe javascript link rendered as anchor: %q", unsafe)
	}
}

func TestTelegramOptionsMarkupAndParseFallback(t *testing.T) {
	markup := buildTelegramOptionsMarkup("e42", []string{"Approve", "Cancel"})
	if markup == nil || len(markup.InlineKeyboard) != 2 {
		t.Fatalf("markup = %+v, want 2 rows", markup)
	}
	eid, idx, ok := parseTelegramOptionCallbackData(markup.InlineKeyboard[1][0].CallbackData)
	if !ok || eid != "e42" || idx != 2 {
		t.Fatalf("parseTelegramOptionCallbackData = (%q, %d, %v), want (e42, 2, true)", eid, idx, ok)
	}

	// Verify 400 parse_mode error falls back automatically to plain text.
	const token = "555666:FALLBACK_TOKEN"
	var mu sync.Mutex
	var calls []map[string]any
	hub, tg := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			mu.Lock()
			calls = append(calls, body)
			callNo := len(calls)
			mu.Unlock()
			if callNo == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":321}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	})

	cfgBytes, _ := json.Marshal(Config{
		ChatID:         "10001",
		AllowedUserIDs: []int64{10001},
		Bidirectional:  true,
	})
	if err := hub.Save(string(cfgBytes), map[string]string{"bot_token": token}); err != nil {
		t.Fatalf("save: %v", err)
	}

	rcpt, err := tg.Send(context.Background(), []channel.Card{{EntryID: "e42", Text: "**Ready** to deploy?", Options: []string{"Approve", "Cancel"}}})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if rcpt.MessageID != "555666:10001:321" {
		t.Fatalf("MessageID = %q, want bot, chat and message", rcpt.MessageID)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("sendMessage calls = %d, want 2 (HTML then plain fallback)", len(calls))
	}
	if calls[0]["parse_mode"] != "HTML" {
		t.Fatalf("first call parse_mode = %v, want HTML", calls[0]["parse_mode"])
	}
	if _, hasPM := calls[1]["parse_mode"]; hasPM {
		t.Fatalf("fallback call must omit parse_mode, got %v", calls[1]["parse_mode"])
	}
	if calls[1]["reply_markup"] == nil {
		t.Fatal("fallback call lost inline keyboard reply_markup")
	}
}

package calico

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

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
	_, mgr, tg, _ := setupTelegramTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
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

	enabled := true
	cfgBytes, _ := json.Marshal(TelegramConfig{
		ChatID:         "10001",
		AllowedUserIDs: []int64{10001},
		Bidirectional:  true,
	})
	if _, err := mgr.Save(telegramKind, SaveRequest{
		Enabled: &enabled,
		Config:  cfgBytes,
		Secrets: map[string]string{"bot_token": token},
	}); err != nil {
		t.Fatalf("save: %v", err)
	}

	rcpt, err := tg.SendReply(context.Background(), &Entry{
		ID:           "e42",
		Role:         "calico",
		Text:         "**Ready** to deploy?",
		Options:      []string{"Approve", "Cancel"},
		replyChannel: telegramKind,
		At:           time.Now(),
	}, "")
	if err != nil {
		t.Fatalf("SendReply: %v", err)
	}
	if rcpt.ExternalID != "555666:10001:321" {
		t.Fatalf("ExternalID = %q, want bot, chat and message", rcpt.ExternalID)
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

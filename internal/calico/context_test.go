package calico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestContextUsage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cl := filepath.Join(dir, "c.jsonl")
	os.WriteFile(cl, []byte(`{"type":"assistant","message":{"usage":{"input_tokens":10,"cache_read_input_tokens":1000,"cache_creation_input_tokens":0,"output_tokens":5}}}
{"type":"assistant","isSidechain":true,"message":{"usage":{"input_tokens":99999}}}
{"type":"user","message":{"content":"hi"}}
{"type":"assistant","message":{"usage":{"input_tokens":731,"cache_read_input_tokens":37688,"cache_creation_input_tokens":0,"output_tokens":71}}}
`), 0o600)
	if u := contextUsage(cl, "claude", 0); u.Used != 38490 || u.Window != 200000 || u.Pct() != 19 {
		t.Fatalf("claude: %+v", u)
	}
	cx := filepath.Join(dir, "x.jsonl")
	os.WriteFile(cx, []byte(`{"type":"event_msg","payload":{"type":"token_count","info":null}}
{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":21500,"total_tokens":21619},"model_context_window":475000}}}
`), 0o600)
	if u := contextUsage(cx, "codex", 0); u.Used != 21619 || u.Window != 475000 || u.Pct() != 4 {
		t.Fatalf("codex: %+v", u)
	}

	// ACP bridge transcripts (built-in cursor and standalone local ACP plugins):
	// 1) Token counts without an explicit window use fallbackWindow (default 200k).
	cur := filepath.Join(dir, "cursor.jsonl")
	os.WriteFile(cur, []byte(`{"type":"user","text":"we should inspect usage later"}
{"type":"assistant_chunk","text":"checking usage now"}
{"ts":"2026-11-30T10:00:00Z","type":"usage","input_tokens":12000,"output_tokens":300}
`), 0o600)
	if u := contextUsage(cur, "cursor", 200000); u.Used != 12300 || u.Window != 200000 || u.Pct() != 6 {
		t.Fatalf("cursor token usage: %+v", u)
	}
	if u := contextUsage(cur, "cursor", 1000000); u.Used != 12300 || u.Window != 1000000 || u.Pct() != 1 {
		t.Fatalf("cursor 1m fallback window: %+v", u)
	}

	// 2) Explicit window/size from ACP usage_update is preserved and carried forward
	// across subsequent usage records that omit window.
	acp := filepath.Join(dir, "plugin.jsonl")
	os.WriteFile(acp, []byte(`{"type":"usage","used":53000,"size":1000000}
{"type":"usage","usage":{"inputTokens":600000,"cachedReadTokens":50000,"outputTokens":2000}}
`), 0o600)
	if u := contextUsage(acp, "acp", 200000); u.Used != 652000 || u.Window != 1000000 || u.Pct() != 65 {
		t.Fatalf("acp carry-forward window: %+v", u)
	}

	// 3) Transcript without any usage records stays zero (never guesses from prose).
	plain := filepath.Join(dir, "plain.jsonl")
	os.WriteFile(plain, []byte(`{"type":"user","text":"usage is 99%"}
{"type":"assistant_chunk","text":"ok"}
`), 0o600)
	if u := contextUsage(plain, "cursor", 200000); u.Used != 0 || u.Window != 0 || u.Pct() != 0 {
		t.Fatalf("plain acp transcript must stay zero: %+v", u)
	}

	// 4) Pi and Oh My Pi bridge JSONL transcripts carry forward contextWindow
	// and parse camelCase cacheRead/cacheWrite fields as well as used/window.
	piLog := filepath.Join(dir, "pi.jsonl")
	os.WriteFile(piLog, []byte(`{"type":"usage","used":90000,"window":256000,"input_tokens":8000,"output_tokens":1200}
{"type":"usage","usage":{"inputTokens":12000,"cacheRead":140000,"cacheWrite":2000,"outputTokens":1000}}
`), 0o600)
	if u := contextUsage(piLog, "pi", 200000); u.Used != 155000 || u.Window != 256000 || u.Pct() != 60 {
		t.Fatalf("pi usage carry-forward: %+v", u)
	}
	ompLog := filepath.Join(dir, "omp.jsonl")
	os.WriteFile(ompLog, []byte(`{"type":"usage","used":154000,"window":200000}
`), 0o600)
	if u := contextUsage(ompLog, "omp", 128000); u.Used != 154000 || u.Window != 200000 || u.Pct() != 77 {
		t.Fatalf("omp explicit window usage: %+v", u)
	}
}

func TestClaudeContextUsageCacheTTL(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// 1) Subscription Claude Code logs ephemeral_1h_input_tokens; subsequent
	// pure cache-read turns and 5m sidechain turns must preserve the 1h TTL.
	sub1h := filepath.Join(dir, "sub-1h.jsonl")
	os.WriteFile(sub1h, []byte(`{"type":"assistant","message":{"usage":{"input_tokens":20,"cache_creation_input_tokens":12000,"cache_read_input_tokens":40000,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":12000},"output_tokens":100}}}
{"type":"assistant","isSidechain":true,"message":{"usage":{"input_tokens":50,"cache_creation_input_tokens":500,"cache_creation":{"ephemeral_5m_input_tokens":500,"ephemeral_1h_input_tokens":0},"output_tokens":20}}}
{"type":"assistant","message":{"usage":{"input_tokens":10,"cache_creation_input_tokens":0,"cache_read_input_tokens":52120,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"output_tokens":80}}}
`), 0o600)
	if u := contextUsage(sub1h, "claude", 200000); u.Used != 52210 || u.CacheTTL != time.Hour {
		t.Fatalf("claude 1h transcript = %+v, want Used=52210 CacheTTL=1h", u)
	}

	// 2) API/Bedrock/Vertex 5m cache logs ephemeral_5m_input_tokens only.
	api5m := filepath.Join(dir, "api-5m.jsonl")
	os.WriteFile(api5m, []byte(`{"type":"assistant","message":{"usage":{"input_tokens":100,"cache_creation_input_tokens":8000,"cache_read_input_tokens":45000,"cache_creation":{"ephemeral_5m_input_tokens":8000,"ephemeral_1h_input_tokens":0},"output_tokens":200}}}
`), 0o600)
	if u := contextUsage(api5m, "claude", 200000); u.Used != 53300 || u.CacheTTL != 5*time.Minute {
		t.Fatalf("claude 5m transcript = %+v, want Used=53300 CacheTTL=5m", u)
	}

	// 3) Mixed breakpoints with non-zero 1h tokens classify as 1h.
	mixed := filepath.Join(dir, "mixed.jsonl")
	os.WriteFile(mixed, []byte(`{"type":"assistant","message":{"usage":{"input_tokens":100,"cache_creation_input_tokens":8500,"cache_read_input_tokens":45000,"cache_creation":{"ephemeral_5m_input_tokens":500,"ephemeral_1h_input_tokens":8000},"output_tokens":200}}}
`), 0o600)
	if u := contextUsage(mixed, "claude", 200000); u.CacheTTL != time.Hour {
		t.Fatalf("claude mixed transcript CacheTTL = %v, want 1h", u.CacheTTL)
	}

	// 4) Legacy transcript without cache_creation leaves CacheTTL zero (fallback path).
	legacy := filepath.Join(dir, "legacy.jsonl")
	os.WriteFile(legacy, []byte(`{"type":"assistant","message":{"usage":{"input_tokens":1000,"cache_read_input_tokens":50000,"cache_creation_input_tokens":0,"output_tokens":500}}}
`), 0o600)
	if u := contextUsage(legacy, "claude", 200000); u.Used != 51500 || u.CacheTTL != 0 {
		t.Fatalf("claude legacy transcript = %+v, want Used=51500 CacheTTL=0", u)
	}
}

func TestCalicoBody(t *testing.T) {
	t.Parallel()
	logged := "Another Claude session sent a message:\n" + peerEnvelope("只回复两个字：收到啦") + "\n\nThis came from another Claude session — not the user."
	if b, ok := calicoBody(logged); !ok || b != "只回复两个字：收到啦" {
		t.Fatalf("got %q %v", b, ok)
	}
	if _, ok := calicoBody("hello"); ok {
		t.Fatal("plain text taken as a peer message")
	}
}

func TestReplyLen(t *testing.T) {
	t.Parallel()
	s := Settings{ReplyWords: 100}
	s.migrateReply()
	if s.ReplyChars != 200 || s.ReplyWords != 0 {
		t.Fatalf("migrate = %+v", s)
	}
	s = Settings{}
	s.migrateReply()
	if s.ReplyChars != 0 {
		t.Fatalf("default = %d, want 0 (uncapped)", s.ReplyChars)
	}
	s = Settings{ReplyChars: -10}
	s.migrateReply()
	if s.ReplyChars != 0 {
		t.Fatalf("negative clamp = %d, want 0", s.ReplyChars)
	}
	s = Settings{ReplyChars: 360}
	s.migrateReply()
	if s.ReplyChars != 360 {
		t.Fatalf("explicit value = %d, want 360", s.ReplyChars)
	}
}

func TestWithBypass(t *testing.T) {
	t.Parallel()
	cases := []struct {
		kind string
		ask  bool
		in   []string
		want string
	}{
		{"claude", false, []string{"--model", "opus"}, "--model opus --dangerously-skip-permissions"},
		{"antigravity", false, nil, "--dangerously-skip-permissions"},
		{"codex", false, []string{"-m", "x"}, "-m x --dangerously-bypass-approvals-and-sandbox"},
		{"claude", true, []string{"--model", "opus"}, "--model opus"},
		{"claude", false, []string{"--dangerously-skip-permissions"}, "--dangerously-skip-permissions"},
	}
	for _, c := range cases {
		if got := strings.Join(withBypass(c.in, c.kind, c.ask), " "); got != c.want {
			t.Errorf("withBypass(%v, %s, %v) = %q, want %q", c.in, c.kind, c.ask, got, c.want)
		}
	}
}

func TestCalicoBodyOldHead(t *testing.T) {
	t.Parallel()
	for _, h := range append([]string{peerHead}, oldPeerHeads...) {
		s := "<cross-session-message from-name=\"Calico\">\n" + h + "\n\nBlue\n</cross-session-message>"
		if b, ok := calicoBody(s); !ok || b != "Blue" {
			t.Fatalf("%q -> %q", h[:20], b)
		}
	}
}

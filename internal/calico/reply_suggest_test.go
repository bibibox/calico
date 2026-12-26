package calico

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanSuggestNormalizationQuotesAndCap(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"whitespace_only", "   \n\t\r  ", ""},
		{"controls_and_multiline", "  看下\x00覆盖率\n\t报告\x1b  ", "看下 覆盖率 报告"},
		{"strip_double_quotes", `"Run the benchmark suite"`, "Run the benchmark suite"},
		{"strip_single_quotes", `'Open the preview page'`, "Open the preview page"},
		{"strip_curly_quotes", "\u201c顺便看下热点函数\u201d", "顺便看下热点函数"},
		{"strip_corner_quotes", "\u300c把构建日志贴出来\u300d", "把构建日志贴出来"},
		{"preserve_inner_quotes", `"Check "foo" and "bar""`, `"Check "foo" and "bar""`},
		{"preserve_unpaired_quote", `"Open preview`, `"Open preview`},
		{"plain_short", "顺便看下覆盖率", "顺便看下覆盖率"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := cleanSuggest(tc.in); got != tc.want {
				t.Fatalf("cleanSuggest(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	// Rune cap at maxReplySuggestRunes (80) without appending ellipsis.
	huge := strings.Repeat("测", maxReplySuggestRunes+25)
	capped := cleanSuggest(huge)
	if !utf8.ValidString(capped) {
		t.Fatalf("capped suggest is not valid UTF-8")
	}
	if n := utf8.RuneCountInString(capped); n != maxReplySuggestRunes {
		t.Fatalf("capped rune count = %d, want %d", n, maxReplySuggestRunes)
	}
	if strings.Contains(capped, "…") {
		t.Fatalf("capped suggest must not append ellipsis: %q", capped)
	}
}

func TestParseReplySuggestAndExclusionWarn(t *testing.T) {
	t.Parallel()

	// 1. Plain reply with --suggest parses cleanly (including flag-after-positional reordering).
	body, warn, err := parseReplyWithWarn(
		[]string{"--topic", "Perf check", "--suggest", "  \"看下热点函数\"\n", "-"},
		strings.NewReader("Benchmarks finished with 14% faster decode."),
		false,
	)
	if err != nil {
		t.Fatalf("parseReplyWithWarn plain --suggest err: %v", err)
	}
	if warn != "" {
		t.Fatalf("unexpected warn on plain --suggest: %q", warn)
	}
	if got, _ := body["suggest"].(string); got != "看下热点函数" {
		t.Fatalf("body[suggest] = %q, want %q", got, "看下热点函数")
	}

	// 2. --suggest paired with --opt is dropped with a non-blocking warning.
	bodyOpt, warnOpt, err := parseReplyWithWarn(
		[]string{"--opt", "Ship it", "--opt", "Hold", "--suggest", "Run tests", "-"},
		strings.NewReader("Ready to deploy?"),
		false,
	)
	if err != nil {
		t.Fatalf("parseReplyWithWarn --opt + --suggest must not fail: %v", err)
	}
	if !strings.Contains(warnOpt, "--suggest ignored") {
		t.Fatalf("expected --suggest ignored warning with --opt, got %q", warnOpt)
	}
	if _, exists := bodyOpt["suggest"]; exists {
		t.Fatalf("body[suggest] must be omitted when --opt is set, got %#v", bodyOpt["suggest"])
	}

	// 3. --suggest paired with --check is dropped with a non-blocking warning.
	bodyChk, warnChk, err := parseReplyWithWarn(
		[]string{"--check", "--suggest", "Ping me after review", "-"},
		strings.NewReader("Draft is ready for your manual review."),
		false,
	)
	if err != nil {
		t.Fatalf("parseReplyWithWarn --check + --suggest must not fail: %v", err)
	}
	if !strings.Contains(warnChk, "--suggest ignored") {
		t.Fatalf("expected --suggest ignored warning with --check, got %q", warnChk)
	}
	if _, exists := bodyChk["suggest"]; exists {
		t.Fatalf("body[suggest] must be omitted when --check is set, got %#v", bodyChk["suggest"])
	}
}

func TestSuperReplySuggestRoundTripExclusionAndIsolation(t *testing.T) {
	t.Parallel()

	sp, db, call := newPendingTestEnv(t)

	// 1. Plain reply with suggest persists through SQLite and appears in /api/super,
	//    while NEVER entering Pending or messages.md.
	rec := call("POST", "/api/super/reply", map[string]any{
		"text":    "All 42 unit tests passed.",
		"topic":   "Test suite",
		"suggest": "  “顺便看下覆盖率报告”\n",
	})
	if rec.Code != 200 {
		t.Fatalf("plain reply with suggest status = %d: %s", rec.Code, rec.Body.String())
	}
	var out1 map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out1); err != nil {
		t.Fatal(err)
	}
	if w, _ := out1["warning"].(string); w != "" {
		t.Fatalf("unexpected warning on plain reply: %q", w)
	}

	snapRec := call("GET", "/api/super", nil)
	var snap superView
	if err := json.Unmarshal(snapRec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Entries) != 1 || snap.Entries[0].Suggest != "顺便看下覆盖率报告" {
		t.Fatalf("snapshot entries suggest = %#v", snap.Entries)
	}
	if len(snap.Pending) != 0 {
		t.Fatalf("suggest reply must NOT enter Pending, got %#v", snap.Pending)
	}

	// Verify messages.md does not contain the suggest string.
	if err := sp.writeMessages(); err != nil {
		t.Fatalf("writeMessages: %v", err)
	}
	msgBytes, err := os.ReadFile(filepath.Join(sp.memDir(), "messages.md"))
	if err != nil {
		t.Fatalf("read messages.md: %v", err)
	}
	if strings.Contains(string(msgBytes), "顺便看下覆盖率报告") {
		t.Fatalf("messages.md must not contain suggest text:\n%s", string(msgBytes))
	}

	// 2. Direct API call combining options + suggest suppresses suggest and returns soft warning.
	recOpt := call("POST", "/api/super/reply", map[string]any{
		"text":    "Pick a strategy?",
		"options": []string{"Option A", "Option B"},
		"suggest": "Should be suppressed",
	})
	if recOpt.Code != 200 {
		t.Fatalf("opt+suggest status = %d: %s", recOpt.Code, recOpt.Body.String())
	}
	var outOpt map[string]any
	if err := json.Unmarshal(recOpt.Body.Bytes(), &outOpt); err != nil {
		t.Fatal(err)
	}
	if w, _ := outOpt["warning"].(string); !strings.Contains(w, "--suggest ignored") {
		t.Fatalf("expected soft warning on opt+suggest, got %q", w)
	}

	// 3. Direct API call combining check + suggest suppresses suggest and returns soft warning.
	recChk := call("POST", "/api/super/reply", map[string]any{
		"text":    "Please verify staging credentials manually.",
		"check":   true,
		"suggest": "Should also be suppressed",
	})
	if recChk.Code != 200 {
		t.Fatalf("check+suggest status = %d: %s", recChk.Code, recChk.Body.String())
	}
	var outChk map[string]any
	if err := json.Unmarshal(recChk.Body.Bytes(), &outChk); err != nil {
		t.Fatal(err)
	}
	if w, _ := outChk["warning"].(string); !strings.Contains(w, "--suggest ignored") {
		t.Fatalf("expected soft warning on check+suggest, got %q", w)
	}

	// 4. Reload from SQLite: entry 0 retains Suggest, entries 1 and 2 have empty Suggest.
	sp.flush()
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	if len(reloaded.Entries) != 3 {
		t.Fatalf("reloaded entries = %d, want 3", len(reloaded.Entries))
	}
	if reloaded.Entries[0].Suggest != "顺便看下覆盖率报告" {
		t.Fatalf("reloaded[0].Suggest = %q", reloaded.Entries[0].Suggest)
	}
	if reloaded.Entries[1].Suggest != "" {
		t.Fatalf("reloaded[1].Suggest must be empty (has options), got %q", reloaded.Entries[1].Suggest)
	}
	if reloaded.Entries[2].Suggest != "" {
		t.Fatalf("reloaded[2].Suggest must be empty (has check), got %q", reloaded.Entries[2].Suggest)
	}
}

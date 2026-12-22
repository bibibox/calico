package calico

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestContentBlockClassificationAndSanitization(t *testing.T) {
	t.Parallel()

	blockedCases := []string{
		"Request blocked due to copyright/recitation content. Please modify your input and retry.",
		"Request blocked due to prohibited content guidelines. Please modify your input and retry.",
		"Request blocked due to safety policy.",
		"Output blocked by content filtering policy.",
		"PROHIBITED_CONTENT: Candidate was blocked.",
		`API Error: 400 {"error":{"status":"PROHIBITED_CONTENT","message":"Blocked"}}`,
		"finish_reason: RECITATION",
		"block_reason: SAFETY",
		"Your request violates our usage policy.",
		"内容审核拦截：请求未通过安全检查",
	}
	for _, msg := range blockedCases {
		cls := classifyWorkerAPIError(msg)
		if cls.Retryable || !cls.ContentBlocked {
			t.Errorf("classifyWorkerAPIError(%q) = %+v, want Retryable=false ContentBlocked=true", msg, cls)
		}
	}

	transientCases := []string{
		"API Error: Server error mid-response. The response above may be incomplete.",
		"API Error: Server error",
		"API Error: 500 Internal Server Error",
		"API Error: 502 Bad Gateway",
		"API Error: 529 overloaded_error",
		"upstream stream error: unexpected EOF",
		"429 Too Many Requests",
		"connection reset by peer",
	}
	for _, msg := range transientCases {
		cls := classifyWorkerAPIError(msg)
		if !cls.Retryable || cls.ContentBlocked {
			t.Errorf("classifyWorkerAPIError(%q) = %+v, want Retryable=true ContentBlocked=false", msg, cls)
		}
	}

	// Non-moderation phrases must not false-positive as content blocks.
	for _, benign := range []string{
		"Request blocked by corporate firewall",
		"This module verifies copyright headers and safety invariants.",
		"Internal server error",
	} {
		if isWorkerContentBlockedError(benign) {
			t.Errorf("isWorkerContentBlockedError(%q) = true, want false", benign)
		}
	}

	// Normal assistant prose discussing content blocks must not trigger summary/stop error detection.
	prose := "I added unit tests for Request blocked due to copyright/recitation content and PROHIBITED_CONTENT handling."
	if got := workerSummaryError(prose); got != "" {
		t.Errorf("workerSummaryError(prose) = %q, want empty", got)
	}
	if got := agentStopLine("⏺ "+prose+"\n❯ ", prose); got != "" {
		t.Errorf("agentStopLine(prose) = %q, want empty", got)
	}

	// Sanitizer strips trace/request IDs, URLs, credentials, and control chars.
	raw := "Request blocked due to prohibited content guidelines\n(request_id: req_20261207_abc123) Bearer supersecrettoken123 https://example.com/policy. Please modify your input and retry."
	clean := sanitizeContentBlockReason(raw)
	if !strings.Contains(clean, "Request blocked due to prohibited content guidelines") {
		t.Fatalf("sanitized reason lost core message: %q", clean)
	}
	for _, forbidden := range []string{"req_20261207_abc123", "supersecrettoken123", "https://example.com", "\n"} {
		if strings.Contains(clean, forbidden) {
			t.Errorf("sanitized reason leaked %q: %q", forbidden, clean)
		}
	}
}

func TestReadClaudeTailContentBlockError(t *testing.T) {
	t.Parallel()

	writeLines := func(t *testing.T, lines []string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "session.jsonl")
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("streamCutError formatted with trailing housekeeping records", func(t *testing.T) {
		p := writeLines(t, []string{
			`{"type":"user","timestamp":"2026-12-07T05:10:00Z","message":{"content":"Write a parser"}}`,
			`{"type":"assistant","timestamp":"2026-12-07T05:10:10Z","message":{"id":"m1","content":[{"type":"text","text":"Partial output..."}]}}`,
			`{"type":"assistant","timestamp":"2026-12-07T05:10:15Z","isSidechain":false,"isApiErrorMessage":true,"error":"server_error","streamCutCause":"server_error","message":{"id":"m2","content":[{"type":"text","text":"API Error: Server error mid-response. The response above may be incomplete."}]},"streamCutError":{"message":"{\"error\":{\"message\":\"Request blocked due to copyright/recitation content. Please modify your input and retry.\",\"type\":\"api_error\"},\"type\":\"error\"}","requestId":"REQ123456","formatted":"Request blocked due to copyright/recitation content. Please modify your input and retry."}}`,
			`{"type":"last-prompt","lastPrompt":"Write a parser"}`,
			`{"type":"api-request-route","route":"default"}`,
			`{"type":"cost-state","totalCostUSD":0.12}`,
			`{"type":"system","subtype":"turn_duration","durationMs":15000}`,
		})
		got := readClaudeTailContentBlockError(p)
		want := "Request blocked due to copyright/recitation content. Please modify your input and retry."
		if got != want {
			t.Fatalf("readClaudeTailContentBlockError = %q, want %q", got, want)
		}
		if strings.Contains(got, "REQ123456") {
			t.Fatalf("must not include sibling requestId: %q", got)
		}
	})

	t.Run("streamCutError nested JSON message without formatted field", func(t *testing.T) {
		p := writeLines(t, []string{
			`{"type":"user","message":{"content":"Draft spec"}}`,
			`{"type":"assistant","isApiErrorMessage":true,"error":"server_error","message":{"content":[{"type":"text","text":"API Error: Server error mid-response. The response above may be incomplete."}]},"streamCutError":{"message":"{\"error\":{\"message\":\"Request blocked due to prohibited content guidelines (request_id: abc987). Please modify your input and retry.\",\"type\":\"api_error\"}}"}}`,
		})
		got := readClaudeTailContentBlockError(p)
		if !strings.Contains(got, "Request blocked due to prohibited content guidelines") {
			t.Fatalf("got %q, want prohibited content guidelines reason", got)
		}
		if strings.Contains(got, "abc987") {
			t.Fatalf("request_id not sanitized: %q", got)
		}
	})

	t.Run("streamCutError structured status PROHIBITED_CONTENT and finish_reason RECITATION", func(t *testing.T) {
		p1 := writeLines(t, []string{
			`{"type":"assistant","isApiErrorMessage":true,"message":{"content":[{"type":"text","text":"API Error: Server error mid-response."}]},"streamCutError":{"message":"{\"error\":{\"status\":\"PROHIBITED_CONTENT\",\"message\":\"Candidate blocked\"}}"}}`,
		})
		if got := readClaudeTailContentBlockError(p1); !strings.Contains(got, "PROHIBITED_CONTENT") {
			t.Fatalf("PROHIBITED_CONTENT status = %q, want PROHIBITED_CONTENT", got)
		}

		p2 := writeLines(t, []string{
			`{"type":"assistant","isApiErrorMessage":true,"message":{"content":[{"type":"text","text":"API Error: Server error mid-response."}]},"streamCutError":{"message":"{\"error\":{\"finish_reason\":\"RECITATION\",\"message\":\"Output stopped\"}}"}}`,
		})
		if got := readClaudeTailContentBlockError(p2); !strings.Contains(got, "RECITATION") {
			t.Fatalf("RECITATION finish_reason = %q, want RECITATION", got)
		}
	})

	t.Run("adjacent system api_error fallback when isApiErrorMessage lacks streamCutError", func(t *testing.T) {
		p := writeLines(t, []string{
			`{"type":"user","message":{"content":"Continue"}}`,
			`{"type":"system","subtype":"api_error","error":{"message":"Request blocked due to safety policy."}}`,
			`{"type":"assistant","isApiErrorMessage":true,"error":"server_error","message":{"content":[{"type":"text","text":"API Error: Server error mid-response. The response above may be incomplete."}]}}`,
		})
		got := readClaudeTailContentBlockError(p)
		if got != "Request blocked due to safety policy." {
			t.Fatalf("got %q, want safety policy reason", got)
		}
	})

	t.Run("genuine transient 5xx streamCutError returns empty", func(t *testing.T) {
		p := writeLines(t, []string{
			`{"type":"user","message":{"content":"Run tests"}}`,
			`{"type":"assistant","isApiErrorMessage":true,"error":"server_error","message":{"content":[{"type":"text","text":"API Error: Server error mid-response. The response above may be incomplete."}]},"streamCutError":{"formatted":"Internal server error","message":"500 Internal Server Error"}}`,
		})
		if got := readClaudeTailContentBlockError(p); got != "" {
			t.Fatalf("transient 500 misclassified as content block: %q", got)
		}
	})

	t.Run("URL-only keyword mention does not false-positive", func(t *testing.T) {
		p := writeLines(t, []string{
			`{"type":"assistant","isApiErrorMessage":true,"message":{"content":[{"type":"text","text":"API Error: Server error mid-response."}]},"streamCutError":{"formatted":"Upstream error; see https://docs.example.com/errors/PROHIBITED_CONTENT"}}`,
		})
		if got := readClaudeTailContentBlockError(p); got != "" {
			t.Fatalf("URL-only keyword misclassified as content block: %q", got)
		}
	})

	t.Run("turn boundary isolation prevents older content block bleeding into newer turn", func(t *testing.T) {
		oldBlock := `{"type":"assistant","isApiErrorMessage":true,"error":"server_error","message":{"content":[{"type":"text","text":"API Error: Server error mid-response."}]},"streamCutError":{"formatted":"Request blocked due to copyright/recitation content."}}`

		// 1. Newer turn hit a genuine 500 with streamCutError.
		p1 := writeLines(t, []string{
			oldBlock,
			`{"type":"user","message":{"content":"Try another approach"}}`,
			`{"type":"assistant","isApiErrorMessage":true,"error":"server_error","message":{"content":[{"type":"text","text":"API Error: Server error mid-response."}]},"streamCutError":{"formatted":"502 Bad Gateway"}}`,
		})
		if got := readClaudeTailContentBlockError(p1); got != "" {
			t.Fatalf("stale block leaked past newer 502 turn: %q", got)
		}

		// 2. Newer turn hit an isApiErrorMessage without streamCutError (even without intervening user line).
		p2 := writeLines(t, []string{
			oldBlock,
			`{"type":"assistant","isApiErrorMessage":true,"error":"server_error","message":{"content":[{"type":"text","text":"API Error: Server error mid-response."}]}}`,
		})
		if got := readClaudeTailContentBlockError(p2); got != "" {
			t.Fatalf("stale block leaked across back-to-back isApiErrorMessage records: %q", got)
		}

		// 3. Newer turn succeeded with normal assistant message.
		p3 := writeLines(t, []string{
			oldBlock,
			`{"type":"user","message":{"content":"Rephrased prompt"}}`,
			`{"type":"assistant","message":{"content":[{"type":"text","text":"All done."}]}}`,
		})
		if got := readClaudeTailContentBlockError(p3); got != "" {
			t.Fatalf("stale block leaked past recovered assistant turn: %q", got)
		}

		// 4. Sidechain error record is ignored.
		p4 := writeLines(t, []string{
			`{"type":"assistant","isSidechain":true,"isApiErrorMessage":true,"streamCutError":{"formatted":"Request blocked due to prohibited content guidelines."}}`,
		})
		if got := readClaudeTailContentBlockError(p4); got != "" {
			t.Fatalf("sidechain block should be ignored, got %q", got)
		}
	})

	t.Run("missing corrupted empty and oversized files fall back safely", func(t *testing.T) {
		dir := t.TempDir()

		// Missing file
		if got := readClaudeTailContentBlockError(filepath.Join(dir, "does-not-exist.jsonl")); got != "" {
			t.Fatalf("missing file returned %q", got)
		}
		// Directory path
		if got := readClaudeTailContentBlockError(dir); got != "" {
			t.Fatalf("directory path returned %q", got)
		}
		// Empty file
		emptyPath := filepath.Join(dir, "empty.jsonl")
		if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := readClaudeTailContentBlockError(emptyPath); got != "" {
			t.Fatalf("empty file returned %q", got)
		}
		// Corrupted / non-JSON garbage
		badPath := filepath.Join(dir, "corrupt.jsonl")
		if err := os.WriteFile(badPath, []byte("{not-json\n\x00\xff\xfe\n{\"broken\":"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := readClaudeTailContentBlockError(badPath); got != "" {
			t.Fatalf("corrupted file returned %q", got)
		}

		// Multi-MB file (> 512 KiB history) with normal tail block record: bounded seek still detects it.
		bigPath := filepath.Join(dir, "large-history.jsonl")
		bf, err := os.Create(bigPath)
		if err != nil {
			t.Fatal(err)
		}
		filler := `{"type":"assistant","message":{"content":[{"type":"text","text":"` + strings.Repeat("a", 4000) + `"}]}}` + "\n"
		for i := 0; i < 160; i++ { // ~650 KiB > claudeTailErrorWindow (128 KiB)
			if _, err := bf.WriteString(filler); err != nil {
				bf.Close()
				t.Fatal(err)
			}
		}
		tailRec := `{"type":"assistant","isApiErrorMessage":true,"error":"server_error","message":{"content":[{"type":"text","text":"API Error: Server error mid-response. The response above may be incomplete."}]},"streamCutError":{"formatted":"Request blocked due to copyright/recitation content. Please modify your input and retry."}}` + "\n"
		if _, err := bf.WriteString(tailRec); err != nil {
			bf.Close()
			t.Fatal(err)
		}
		bf.Close()
		if got := readClaudeTailContentBlockError(bigPath); !strings.Contains(got, "copyright/recitation") {
			t.Fatalf("large multi-line file tail read = %q, want copyright/recitation reason", got)
		}

		// Pathological oversized single trailing line (> claudeTailErrorWindow without newline):
		// must safely return "" without OOM or partial-JSON misparsing.
		hugeLinePath := filepath.Join(dir, "huge-single-line.jsonl")
		hugeLine := `{"type":"assistant","isApiErrorMessage":true,"streamCutError":{"formatted":"Request blocked due to prohibited content"},"pad":"` + strings.Repeat("x", claudeTailErrorWindow+65536) + `"}`
		if err := os.WriteFile(hugeLinePath, []byte(hugeLine), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := readClaudeTailContentBlockError(hugeLinePath); got != "" {
			t.Fatalf("oversized single line should safely fall back to empty, got %q", got)
		}
	})
}

func writeClaudeSessionJSONL(t *testing.T, home, projDir, sessID string, lines []string) string {
	t.Helper()
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeProj := filepath.Join(home, ".claude", "projects", claudeProjectSlug(projDir))
	if err := os.MkdirAll(claudeProj, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(claudeProj, sessID+".jsonl")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func makeClaudeStreamCutRecord(t *testing.T, formatted string) string {
	t.Helper()
	rec := map[string]any{
		"type":              "assistant",
		"timestamp":         time.Now().UTC().Format(time.RFC3339Nano),
		"isSidechain":       false,
		"isApiErrorMessage": true,
		"error":             "server_error",
		"streamCutCause":    "server_error",
		"message": map[string]any{
			"id":      "msg-err",
			"role":    "assistant",
			"content": []map[string]any{{"type": "text", "text": workerResendFallbackErrorText}},
		},
		"streamCutError": map[string]any{
			"formatted": formatted,
			"requestId": "REQ-TEST-9999",
		},
	}
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWorkerContentBlockShortCircuitsNormalSettle(t *testing.T) {
	clk := &midRespClock{t: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	midErrScreen := strings.Join([]string{
		"⏺ Drafting implementation...",
		"⎿  " + workerResendFallbackErrorText,
		"❯ ",
	}, "\n")

	_, sp, mock := newMidRespTestEnv(t, []midRespMockPane{
		{
			name:   "wk-block",
			paneID: "p-block",
			wsID:   "ws-block",
			kind:   "claude",
			status: "working",
			screen: midErrScreen,
		},
	}, clk)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(sp.s.home, ".claude"))

	projDir := filepath.Join(sp.s.home, "proj-block")
	sessID := "aaaaaaaa-1111-2222-3333-444444444444"
	realReason := "Request blocked due to copyright/recitation content. Please modify your input and retry."
	writeClaudeSessionJSONL(t, sp.s.home, projDir, sessID, []string{
		`{"type":"user","cwd":"` + projDir + `","timestamp":"` + time.Now().UTC().Format(time.RFC3339) + `","message":{"content":"Generate implementation"}}`,
		makeClaudeStreamCutRecord(t, realReason),
		`{"type":"last-prompt","lastPrompt":"Generate implementation"}`,
	})
	mock.mu.Lock()
	mock.panes[0].cwd = projDir
	mock.panes[0].session = sessID
	mock.mu.Unlock()

	sp.mu.Lock()
	sp.st.Workers["wk-block"] = &Worker{
		Name:        "wk-block",
		PaneID:      "p-block",
		WorkspaceID: "ws-block",
		Kind:        "claude",
		Cwd:         projDir,
		Session:     sessID,
		Thread:      mainThread,
		Status:      "working",
		CreatedAt:   clk.now().Add(-time.Minute),
	}
	sp.mu.Unlock()

	// Pane settles to done after printing the generic mid-response line.
	mock.setPane("wk-block", "done", midErrScreen, midErrScreen, "✳ Claude Code", false)
	sp.tick(context.Background())

	sp.mu.Lock()
	w := sp.st.Workers["wk-block"]
	status, retryCount, lastErr := w.Status, w.RetryCount, w.LastError
	hasTimer := sp.workerRetryTimers["wk-block"] != nil
	var routerTrig string
	for _, trig := range sp.st.Triggers {
		if trig != nil && trig.Source == "worker" && trig.From == "wk-block" {
			routerTrig = trig.Text
			break
		}
	}
	sp.mu.Unlock()

	if status != workerStatusError {
		t.Fatalf("status = %q, want %q (must short-circuit, not retry)", status, workerStatusError)
	}
	if retryCount != 0 || hasTimer {
		t.Fatalf("retryCount=%d hasTimer=%v, want 0/false", retryCount, hasTimer)
	}
	if lastErr != realReason {
		t.Fatalf("LastError = %q, want %q", lastErr, realReason)
	}
	if !strings.Contains(routerTrig, realReason) || !strings.Contains(routerTrig, "fresh worker session") {
		t.Fatalf("router trigger missing real reason or fresh-session hint: %q", routerTrig)
	}
	if len(mock.directTexts()) != 0 {
		t.Fatalf("must not send any retry prompt, got %+v", mock.directTexts())
	}
}

func TestWorkerContentBlockShortCircuitsStaleWorkingAndCwdFallback(t *testing.T) {
	clk := &midRespClock{t: time.Date(2026, 12, 7, 12, 30, 0, 0, time.UTC)}
	midErrScreen := strings.Join([]string{
		"⏺ Checking implementation...",
		"⎿  " + workerResendFallbackErrorText,
		"────────────────────────────────────────────────────────",
		"❯ Resend your message to try again",
	}, "\n")

	s, sp, mock := newMidRespTestEnv(t, []midRespMockPane{
		{
			name:          "wk-stale-block",
			paneID:        "p-stale-block",
			wsID:          "ws-stale-block",
			kind:          "claude",
			status:        "working",
			screen:        midErrScreen,
			terminalTitle: "⠋ Claude Code",
			blockPrompt:   true,
		},
	}, clk)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(sp.s.home, ".claude"))

	projDir := filepath.Join(sp.s.home, "proj-cwd-fallback")
	realReason := "Request blocked due to prohibited content guidelines. Please modify your input and retry."
	// Worker has NO Session ID yet; locate via cwd recent active JSONL fallback.
	writeClaudeSessionJSONL(t, sp.s.home, projDir, "bbbbbbbb-1111-2222-3333-444444444444", []string{
		`{"type":"user","cwd":"` + projDir + `","timestamp":"2026-12-06T01:00:00Z","message":{"content":"Long-running session started earlier"}}`,
		makeClaudeStreamCutRecord(t, realReason),
	})
	mock.mu.Lock()
	mock.panes[0].cwd = projDir
	mock.mu.Unlock()

	sp.mu.Lock()
	sp.st.Workers["wk-stale-block"] = &Worker{
		Name:        "wk-stale-block",
		PaneID:      "p-stale-block",
		WorkspaceID: "ws-stale-block",
		Kind:        "claude",
		Cwd:         projDir,
		Session:     "", // intentionally unknown -> exercises cwd fallback
		Thread:      mainThread,
		Status:      "working",
		CreatedAt:   clk.now().Add(-time.Minute),
	}
	sp.mu.Unlock()

	// Double-tick debounce confirms stale-working error -> short-circuits directly to error.
	sp.tick(context.Background())
	clk.advance(3 * time.Second)
	sp.tick(context.Background())

	sp.mu.Lock()
	w := sp.st.Workers["wk-stale-block"]
	status, retryCount, lastErr := w.Status, w.RetryCount, w.LastError
	hasTimer := sp.workerRetryTimers["wk-stale-block"] != nil
	_, hasStale := sp.workerStaleWorking["wk-stale-block"]
	var routerTrig string
	for _, trig := range sp.st.Triggers {
		if trig != nil && trig.Source == "worker" && trig.From == "wk-stale-block" {
			routerTrig = trig.Text
			break
		}
	}
	sp.mu.Unlock()

	if status != workerStatusError || retryCount != 0 || hasTimer {
		t.Fatalf("after stale confirm status=%q retries=%d hasTimer=%v, want error/0/false", status, retryCount, hasTimer)
	}
	if lastErr != realReason {
		t.Fatalf("LastError = %q, want %q", lastErr, realReason)
	}
	if !hasStale {
		t.Fatalf("workerStaleWorking must be preserved in error state to override herdr stale working")
	}
	if !strings.Contains(routerTrig, realReason) {
		t.Fatalf("expected router trigger with real block reason, got %q", routerTrig)
	}
	stView := s.state(context.Background())
	if len(stView.Agents) != 1 || stView.Agents[0].Status != workerStatusError || stView.Agents[0].LastError != realReason {
		t.Fatalf("/api/state = %+v, want error with real block reason", stView.Agents)
	}
	if len(mock.directTexts()) != 0 {
		t.Fatalf("content block must never dispatch retry text, got %+v", mock.directTexts())
	}
}

func TestWorkerTransientStreamCutAndFallbacksStillRetry(t *testing.T) {
	cases := []struct {
		name      string
		kind      string
		machine   string
		paneID    string
		sessionID string
		setupFile func(t *testing.T, home, projDir string)
	}{
		{
			name:      "genuine 500 streamCutError retries normally",
			kind:      "claude",
			paneID:    "p1",
			sessionID: "cccccccc-1111-2222-3333-444444444444",
			setupFile: func(t *testing.T, home, projDir string) {
				writeClaudeSessionJSONL(t, home, projDir, "cccccccc-1111-2222-3333-444444444444", []string{
					`{"type":"user","cwd":"` + projDir + `","message":{"content":"Run build"}}`,
					makeClaudeStreamCutRecord(t, "Internal server error"),
				})
			},
		},
		{
			name:      "explicit missing session ID never steals sibling cwd session",
			kind:      "claude",
			paneID:    "p1",
			sessionID: "missing-session-id",
			setupFile: func(t *testing.T, home, projDir string) {
				// Another session in the same cwd has a content block, but w.Session is explicit and missing.
				writeClaudeSessionJSONL(t, home, projDir, "other-session-id", []string{
					`{"type":"user","cwd":"` + projDir + `","message":{"content":"Other worker"}}`,
					makeClaudeStreamCutRecord(t, "Request blocked due to prohibited content guidelines."),
				})
			},
		},
		{
			name:      "corrupted JSONL falls back to retry",
			kind:      "claude",
			paneID:    "p1",
			sessionID: "dddddddd-1111-2222-3333-444444444444",
			setupFile: func(t *testing.T, home, projDir string) {
				p := writeClaudeSessionJSONL(t, home, projDir, "dddddddd-1111-2222-3333-444444444444", []string{"x"})
				if err := os.WriteFile(p, []byte("{corrupt\n{{{\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "stale cwd JSONL older than 30m is ignored when session ID unknown",
			kind:      "claude",
			paneID:    "p1",
			sessionID: "",
			setupFile: func(t *testing.T, home, projDir string) {
				p := writeClaudeSessionJSONL(t, home, projDir, "eeeeeeee-1111-2222-3333-444444444444", []string{
					`{"type":"user","cwd":"` + projDir + `","timestamp":"2026-01-01T00:00:00Z","message":{"content":"Old session"}}`,
					makeClaudeStreamCutRecord(t, "Request blocked due to copyright/recitation content."),
				})
				old := time.Now().Add(-2 * time.Hour)
				if err := os.Chtimes(p, old, old); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:      "non-claude worker skips Claude JSONL lookup and retries",
			kind:      "codex",
			paneID:    "p1",
			sessionID: "ffffffff-1111-2222-3333-444444444444",
			setupFile: func(t *testing.T, home, projDir string) {
				writeClaudeSessionJSONL(t, home, projDir, "ffffffff-1111-2222-3333-444444444444", []string{
					makeClaudeStreamCutRecord(t, "Request blocked due to prohibited content guidelines."),
				})
			},
		},
		{
			name:      "remote claude worker skips hub-local JSONL lookup and retries",
			kind:      "claude",
			machine:   "remote-box",
			paneID:    "remote-box:p1",
			sessionID: "99999999-1111-2222-3333-444444444444",
			setupFile: func(t *testing.T, home, projDir string) {
				writeClaudeSessionJSONL(t, home, projDir, "99999999-1111-2222-3333-444444444444", []string{
					makeClaudeStreamCutRecord(t, "Request blocked due to copyright/recitation content."),
				})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clk := &midRespClock{t: time.Date(2026, 12, 7, 13, 0, 0, 0, time.UTC)}
			midErrScreen := "⎿  " + workerResendFallbackErrorText + "\n❯ "
			_, sp, _ := newMidRespTestEnv(t, nil, clk)
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(sp.s.home, ".claude"))

			projDir := filepath.Join(sp.s.home, "proj-transient")
			if tc.setupFile != nil {
				tc.setupFile(t, sp.s.home, projDir)
			}

			w := &Worker{
				Name:      "wk-transient",
				PaneID:    tc.paneID,
				Kind:      tc.kind,
				Machine:   tc.machine,
				Cwd:       projDir,
				Session:   tc.sessionID,
				Thread:    mainThread,
				Status:    "working",
				CreatedAt: clk.now().Add(-time.Minute),
			}
			sp.mu.Lock()
			sp.st.Workers[w.Name] = w
			sp.mu.Unlock()

			errInfo := sp.detectWorkerAPIError(context.Background(), w, midErrScreen)
			if !errInfo.Retryable || errInfo.ContentBlocked {
				t.Fatalf("detectWorkerAPIError = %+v, want Retryable=true ContentBlocked=false", errInfo)
			}

			sp.mu.Lock()
			sp.handleWorkerAPIErrorLocked(w, errInfo, midErrScreen)
			status, retryCount := w.Status, w.RetryCount
			hasTimer := sp.workerRetryTimers[w.Name] != nil
			trigCount := len(sp.st.Triggers)
			sp.mu.Unlock()

			if status != workerStatusRetrying || retryCount != 1 || !hasTimer {
				t.Fatalf("transient stream cut status=%q retries=%d hasTimer=%v, want retrying/1/true", status, retryCount, hasTimer)
			}
			if trigCount != 0 {
				t.Fatalf("transient retry must not wake router yet, got %d triggers", trigCount)
			}
		})
	}
}

func TestWorkerContentBlockLocalTailAndResendFallback(t *testing.T) {
	clk := &midRespClock{t: time.Date(2026, 12, 7, 13, 15, 0, 0, time.UTC)}
	_, sp, _ := newMidRespTestEnv(t, nil, clk)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(sp.s.home, ".claude"))

	projDir := filepath.Join(sp.s.home, "proj-tail-resend")
	sessID := "12345678-1111-2222-3333-444444444444"
	realReason := "Request blocked due to safety policy."
	writeClaudeSessionJSONL(t, sp.s.home, projDir, sessID, []string{
		`{"type":"user","cwd":"` + projDir + `","timestamp":"` + time.Now().UTC().Format(time.RFC3339) + `","message":{"content":"Audit module"}}`,
		makeClaudeStreamCutRecord(t, realReason),
	})

	w := &Worker{
		Name:      "wk-tail",
		PaneID:    "p-tail",
		Kind:      "claude",
		Cwd:       projDir,
		Session:   sessID,
		Thread:    mainThread,
		Status:    "working",
		CreatedAt: clk.now().Add(-time.Minute),
	}
	sp.mu.Lock()
	sp.st.Workers[w.Name] = w
	sp.mu.Unlock()

	// 1. Plain idle screen (no visible error line) -> localWorkerTailAPIError enriches from JSONL tail.
	plainIdle := "────────────────\n❯ \n? for shortcuts"
	gotTail, ok := sp.detectWorkerStaleAPIError(context.Background(), w, plainIdle, "Claude Code")
	if !ok || gotTail.Retryable || !gotTail.ContentBlocked || gotTail.Message != realReason {
		t.Fatalf("local tail enrichment = (%+v, %v), want non-retryable ContentBlocked %q", gotTail, ok, realReason)
	}

	// 2. Resend-only screen with a worker whose transcript hasn't been read by localWorkerTailAPIError (e.g. baseline active) -> resend fallback enriches from JSONL tail.
	sp.mu.Lock()
	sp.initWorkerRetryMapsLocked()
	sp.workerTurnAt[w.Name] = time.Now().Add(time.Hour) // forces localWorkerTailAPIError to skip as older than turnAt
	sp.mu.Unlock()
	resendOnly := "────────────────\n❯ Resend your message to try again\n────────────────"
	gotResend, ok := sp.detectWorkerStaleAPIError(context.Background(), w, resendOnly, "Claude Code")
	if !ok || gotResend.Retryable || !gotResend.ContentBlocked || gotResend.Message != realReason {
		t.Fatalf("resend fallback enrichment = (%+v, %v), want non-retryable ContentBlocked %q", gotResend, ok, realReason)
	}
}

package calico

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
	"unicode/utf8"
)

func TestCleanSourceMetaSecurity(t *testing.T) {
	t.Parallel()

	// Label normalization: whitespace collapse, control-char strip, rune cap.
	if got := cleanSourceLabel("  Bridge\t·\n#ops\x00\x1b  "); got != "Bridge · #ops" {
		t.Fatalf("cleanSourceLabel control/ws = %q, want %q", got, "Bridge · #ops")
	}
	longLabel := strings.Repeat("桥接频道", 30) // 120 CJK runes
	clipped := cleanSourceLabel(longLabel)
	if !utf8.ValidString(clipped) || utf8.RuneCountInString(clipped) != sourceLabelMaxRunes {
		t.Fatalf("clipped label runes=%d valid=%v, want %d", utf8.RuneCountInString(clipped), utf8.ValidString(clipped), sourceLabelMaxRunes)
	}

	// Strict http(s):// + safe native custom app scheme:// allowlist.
	validURLs := []struct {
		in, want string
	}{
		{"https://chat.example.com/channels/ops/messages/42?tab=thread#m9", "https://chat.example.com/channels/ops/messages/42?tab=thread#m9"},
		{"HTTP://Bridge.Example.org:8080/thread/7", "http://Bridge.Example.org:8080/thread/7"},
		{"  https://[::1]:8443/msg/1  ", "https://[::1]:8443/msg/1"},
		{"myapp://client/chat/open?room=ops&msg=42", "myapp://client/chat/open?room=ops&msg=42"},
		{"My-App.v2+beta://open_chat/item?user=a@b.com#top", "my-app.v2+beta://open_chat/item?user=a@b.com#top"},
		{"chatapp:///open/room/42?tab=1", "chatapp:///open/room/42?tab=1"},
	}
	for _, tc := range validURLs {
		if got := cleanSourceURL(tc.in); got != tc.want {
			t.Errorf("cleanSourceURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalidURLs := []string{
		"",
		"   ",
		"javascript:alert(1)",
		"  JaVaScRiPt:alert(document.domain)",
		"javascript://%0aalert(1)",
		"JAVASCRIPT://comment/%0aalert(1)",
		"java\nscript:alert(1)",
		"java\tscript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"data://text/html,<script>alert(1)</script>",
		"vbscript:msgbox(1)",
		"vbscript://msgbox(1)",
		"file:///etc/passwd",
		"file://localhost/etc/passwd",
		"ftp://files.example.com/a",
		"ws://example.com/socket",
		"wss://example.com/socket",
		"mailto:user@example.com",
		"blob:https://example.com/abc",
		"blob://https://example.com/abc",
		"about:blank",
		"about://blank",
		"chrome://settings",
		"chrome-extension://abcdef/popup.html",
		"edge://settings",
		"view-source:https://example.com",
		"view-source://https://example.com",
		"1bad://open?id=1",
		"+bad://open?id=1",
		"-bad://open?id=1",
		"bad_scheme://open?id=1",
		"myapp://",
		"myapp:///",
		"myapp://?id=1",
		"myapp://:8080/no-host",
		"myapp://user:pass@open/chat",
		"myapp://@open/chat",
		"myapp://host\\evil/path",
		"myapp://open space",
		"myapp://open\nline",
		"myapp://open\x00nul",
		"//evil.example.com/path",
		"/relative/path",
		"https://",
		"http://:8080/no-host",
		"https://user:pass@example.com/secret",
		"https://example.com/space here",
		"https://example.com/" + strings.Repeat("a", sourceURLMaxBytes+10),
		"myapp://open/" + strings.Repeat("a", sourceURLMaxBytes+10),
	}
	for _, bad := range invalidURLs {
		if got := cleanSourceURL(bad); got != "" {
			t.Errorf("cleanSourceURL(%q) = %q, want empty", bad, got)
		}
	}

	// Handoff flag must be cleared whenever URL is missing or stripped as unsafe.
	smBad := cleanSourceMeta(SourceMeta{Label: "Webhook · CI", URL: "javascript:alert(1)", Handoff: true})
	if smBad.Label != "Webhook · CI" || smBad.URL != "" || smBad.Handoff {
		t.Fatalf("cleanSourceMeta unsafe URL = %+v", smBad)
	}
	smGood := cleanSourceMeta(SourceMeta{Label: "Bridge · #ops", URL: "https://chat.example.com/m/1", Handoff: true})
	if smGood.Label != "Bridge · #ops" || smGood.URL != "https://chat.example.com/m/1" || !smGood.Handoff {
		t.Fatalf("cleanSourceMeta valid = %+v", smGood)
	}
	smNative := cleanSourceMeta(SourceMeta{Label: "Bridge · #ops", URL: "MyApp://client/chat/open?id=7", Handoff: true})
	if smNative.Label != "Bridge · #ops" || smNative.URL != "myapp://client/chat/open?id=7" || !smNative.Handoff {
		t.Fatalf("cleanSourceMeta native = %+v", smNative)
	}

	// SourceContext normalization: CRLF -> LF, strip unsafe controls while keeping newlines/tabs, cap at 4000 runes.
	if got := cleanSourceContext("   \r\n\t  "); got != "" {
		t.Fatalf("cleanSourceContext blank = %q, want empty", got)
	}
	if got := cleanSourceContext("  Alice:\thello\r\nBob: world\x00\x1b  "); got != "Alice:\thello\nBob: world" {
		t.Fatalf("cleanSourceContext normalized = %q", got)
	}
	exactCtx := strings.Repeat("前", sourceContextMaxRunes)
	if got := cleanSourceContext(exactCtx); got != exactCtx {
		t.Fatalf("cleanSourceContext exact cap altered length=%d", utf8.RuneCountInString(got))
	}
	overCtx := strings.Repeat("语境", sourceContextMaxRunes/2+50)
	clippedCtx := cleanSourceContext(overCtx)
	if !utf8.ValidString(clippedCtx) || utf8.RuneCountInString(clippedCtx) > sourceContextMaxRunes || !strings.HasSuffix(clippedCtx, "…") {
		t.Fatalf("clipped context invalid: runes=%d valid=%v suffix=%q", utf8.RuneCountInString(clippedCtx), utf8.ValidString(clippedCtx), clippedCtx[max(0, len(clippedCtx)-6):])
	}
}

func TestSourceBadgeSQLiteMigrationAndRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "herd.db")

	// 1) Simulate a legacy SQLite DB created before source_label/source_url/source_handoff/claps columns existed.
	legacy, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`
		CREATE TABLE entries (id TEXT PRIMARY KEY, n INTEGER NOT NULL, at INTEGER NOT NULL, thread TEXT NOT NULL, data TEXT NOT NULL);
		CREATE INDEX entries_thread ON entries(thread, n);
	`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	legacyEntry := &Entry{ID: "e1", Role: "user", Thread: mainThread, Text: "legacy message", At: now.Add(-10 * time.Minute)}
	b, _ := json.Marshal(legacyEntry)
	if _, err := legacy.Exec(`INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,?,?,?)`,
		legacyEntry.ID, idNum(legacyEntry.ID), legacyEntry.At.Unix(), legacyEntry.Thread, string(b)); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	// 2) Open via openDB twice to verify lossless & idempotent migration.
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("first openDB: %v", err)
	}
	for _, col := range []string{"source_label", "source_url", "source_handoff"} {
		ok, err := tableHasColumn(db, "entries", col)
		if err != nil || !ok {
			t.Fatalf("entries column %q missing after migration (ok=%v err=%v)", col, ok, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openDB(dbPath)
	if err != nil {
		t.Fatalf("second openDB (idempotency): %v", err)
	}
	defer db.Close()

	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Entries) != 1 || st.Entries[0].SourceLabel != "" || st.Entries[0].SourceURL != "" || st.Entries[0].SourceHandoff {
		t.Fatalf("legacy entry mismatch: %+v", st.Entries)
	}

	// 3) Persist new entries (handoff link, label-only, and unsafe URL) and reload via loadState + history queries.
	st.Seq = 4
	st.Entries = append(st.Entries,
		&Entry{
			ID:            "e2",
			Role:          "user",
			Thread:        mainThread,
			Text:          "deployment alert in ops",
			At:            now.Add(-5 * time.Minute),
			SourceLabel:   "Bridge · #ops",
			SourceURL:     "https://chat.example.com/c/ops/m/2",
			SourceHandoff: true,
		},
		&Entry{
			ID:          "e3",
			Role:        "user",
			Thread:      mainThread,
			Text:        "webhook status only",
			At:          now.Add(-4 * time.Minute),
			SourceLabel: "Webhook · Build",
		},
		&Entry{
			ID:            "e4",
			Role:          "calico",
			Thread:        mainThread,
			Text:          "unsafe link must be stripped on save and load",
			At:            now.Add(-3 * time.Minute),
			SourceLabel:   "Chat · #security",
			SourceURL:     "javascript:alert(1)",
			SourceHandoff: true,
		},
	)
	if err := saveState(db, st, nil); err != nil {
		t.Fatal(err)
	}

	// Verify SQLite columns match cleaned values.
	var colLabel, colURL string
	var colHandoff int
	if err := db.QueryRow(`SELECT source_label, source_url, source_handoff FROM entries WHERE id='e2'`).Scan(&colLabel, &colURL, &colHandoff); err != nil {
		t.Fatal(err)
	}
	if colLabel != "Bridge · #ops" || colURL != "https://chat.example.com/c/ops/m/2" || colHandoff != 1 {
		t.Fatalf("e2 columns = (%q, %q, %d)", colLabel, colURL, colHandoff)
	}
	if err := db.QueryRow(`SELECT source_label, source_url, source_handoff FROM entries WHERE id='e4'`).Scan(&colLabel, &colURL, &colHandoff); err != nil {
		t.Fatal(err)
	}
	if colLabel != "Chat · #security" || colURL != "" || colHandoff != 0 {
		t.Fatalf("e4 unsafe URL columns = (%q, %q, %d), want stripped", colLabel, colURL, colHandoff)
	}

	// Reload through loadState, entryHistory, entryHistoryUntil, and threadEntries.
	reloaded, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Entries) != 4 {
		t.Fatalf("reloaded len=%d, want 4", len(reloaded.Entries))
	}
	if reloaded.Entries[1].SourceLabel != "Bridge · #ops" || reloaded.Entries[1].SourceURL != "https://chat.example.com/c/ops/m/2" || !reloaded.Entries[1].SourceHandoff {
		t.Fatalf("reloaded e2 = %+v", reloaded.Entries[1])
	}
	if reloaded.Entries[2].SourceLabel != "Webhook · Build" || reloaded.Entries[2].SourceURL != "" || reloaded.Entries[2].SourceHandoff {
		t.Fatalf("reloaded e3 = %+v", reloaded.Entries[2])
	}
	if reloaded.Entries[3].SourceLabel != "Chat · #security" || reloaded.Entries[3].SourceURL != "" || reloaded.Entries[3].SourceHandoff {
		t.Fatalf("reloaded e4 = %+v", reloaded.Entries[3])
	}

	hist := entryHistory(db, mainThread, 4, 10)
	if len(hist) != 3 || hist[1].ID != "e2" || hist[1].SourceURL != "https://chat.example.com/c/ops/m/2" || !hist[1].SourceHandoff {
		t.Fatalf("entryHistory mismatch: %+v", hist)
	}
	until, _ := entryHistoryUntil(db, mainThread, 4, 2, 1, 10)
	if len(until) < 2 || until[1].ID != "e2" || until[1].SourceLabel != "Bridge · #ops" {
		t.Fatalf("entryHistoryUntil mismatch: %+v", until)
	}
}

func TestSourceBadgeAPISSEHistorySearch(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	herdr := newHerdr(filepath.Join(dir, "missing-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = func(context.Context) (net.Conn, error) { return nil, errors.New("offline") }
	srv := &Server{
		herdr: herdr,
		token: "test-tok",
		home:  dir,
		web:   fstest.MapFS{},
		auths: newAuth(db, "test-tok"),
	}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	ts := httptest.NewServer(srv.Routes())
	defer ts.Close()

	call := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var rd *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rd = bytes.NewReader(raw)
		} else {
			rd = bytes.NewReader(nil)
		}
		req, err := http.NewRequest(method, ts.URL+path, rd)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer test-tok")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	// 1) POST /api/super/say with valid https source_url + source_handoff.
	code, raw := call("POST", "/api/super/say", map[string]any{
		"text":           "Please check the canary latency spike.",
		"source_label":   "Bridge · #ops",
		"source_url":     "https://chat.example.com/channels/ops/msg/701",
		"source_handoff": true,
	})
	if code != 200 {
		t.Fatalf("say 1 status=%d body=%s", code, raw)
	}
	var say1 struct {
		Entry string `json:"entry"`
	}
	_ = json.Unmarshal(raw, &say1)

	// 2) POST /api/super/say with unsafe javascript: URL -> stripped safely.
	code, raw = call("POST", "/api/super/say", map[string]any{
		"text":           "Alert from webhook without safe link.",
		"source_label":   "Webhook · Monitor",
		"source_url":     "javascript:alert(1)",
		"source_handoff": true,
	})
	if code != 200 {
		t.Fatalf("say 2 status=%d body=%s", code, raw)
	}

	// 3) POST /api/super/say plain message without source metadata.
	code, raw = call("POST", "/api/super/say", map[string]any{
		"text": "Normal direct message from web.",
	})
	if code != 200 {
		t.Fatalf("say 3 status=%d body=%s", code, raw)
	}

	// 4) POST /api/super/reply quoting say1 -> Quote inherits parent source_label/source_url/source_handoff.
	code, raw = call("POST", "/api/super/reply", map[string]any{
		"text": "Canary p99 recovered to 24ms after rolling back build 42.",
		"re":   say1.Entry,
	})
	if code != 200 {
		t.Fatalf("reply 1 status=%d body=%s", code, raw)
	}

	// 5) POST /api/super/reply with its own source_label + source_url (normal web link, non-handoff).
	code, raw = call("POST", "/api/super/reply", map[string]any{
		"text":         "Synced review summary to pull request.",
		"source_label": "Chat · #reviews",
		"source_url":   "https://code.example.com/org/repo/pull/88",
	})
	if code != 200 {
		t.Fatalf("reply 2 status=%d body=%s", code, raw)
	}

	// Verify GET /api/super snapshot.
	code, raw = call("GET", "/api/super", nil)
	if code != 200 {
		t.Fatalf("GET /api/super status=%d", code)
	}
	if strings.Contains(string(raw), "javascript:") {
		t.Fatalf("unsafe javascript: URL leaked in snapshot: %s", raw)
	}
	var snap superView
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Entries) != 5 {
		t.Fatalf("entries len=%d, want 5", len(snap.Entries))
	}
	if snap.Entries[0].SourceLabel != "Bridge · #ops" || snap.Entries[0].SourceURL != "https://chat.example.com/channels/ops/msg/701" || !snap.Entries[0].SourceHandoff {
		t.Fatalf("entry 0 mismatch: %+v", snap.Entries[0])
	}
	if snap.Entries[1].SourceLabel != "Webhook · Monitor" || snap.Entries[1].SourceURL != "" || snap.Entries[1].SourceHandoff {
		t.Fatalf("entry 1 unsafe URL not stripped: %+v", snap.Entries[1])
	}
	if snap.Entries[2].SourceLabel != "" || snap.Entries[2].SourceURL != "" || snap.Entries[2].SourceHandoff {
		t.Fatalf("entry 2 plain message unexpectedly had source fields: %+v", snap.Entries[2])
	}
	if snap.Entries[3].Re == nil || snap.Entries[3].Re.SourceLabel != "Bridge · #ops" || snap.Entries[3].Re.SourceURL != "https://chat.example.com/channels/ops/msg/701" || !snap.Entries[3].Re.SourceHandoff {
		t.Fatalf("entry 3 quote did not inherit parent source meta: %+v", snap.Entries[3].Re)
	}
	if snap.Entries[4].SourceLabel != "Chat · #reviews" || snap.Entries[4].SourceURL != "https://code.example.com/org/repo/pull/88" || snap.Entries[4].SourceHandoff {
		t.Fatalf("entry 4 reply source meta mismatch: %+v", snap.Entries[4])
	}

	// Verify SSE /api/super/events transmits source fields and zero javascript: URLs.
	sseCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sseReq, err := http.NewRequestWithContext(sseCtx, "GET", ts.URL+"/api/super/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseReq.Header.Set("Authorization", "Bearer test-tok")
	sseResp, err := ts.Client().Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	sc := bufio.NewScanner(sseResp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var ssePayload string
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") {
			ssePayload = strings.TrimPrefix(line, "data: ")
			break
		}
	}
	if ssePayload == "" {
		t.Fatalf("SSE did not yield super snapshot payload")
	}
	if !strings.Contains(ssePayload, `"source_label":"Bridge · #ops"`) ||
		!strings.Contains(ssePayload, `"source_url":"https://chat.example.com/channels/ops/msg/701"`) ||
		!strings.Contains(ssePayload, `"source_handoff":true`) ||
		strings.Contains(ssePayload, "javascript:") {
		t.Fatalf("unexpected SSE payload: %s", ssePayload)
	}

	// Verify /api/super/earlier pagination returns persisted source metadata from SQLite.
	lastID := snap.Entries[len(snap.Entries)-1].ID
	code, raw = call("GET", "/api/super/earlier?before="+url.QueryEscape(lastID), nil)
	if code != 200 {
		t.Fatalf("GET /api/super/earlier status=%d body=%s", code, raw)
	}
	var earlier struct {
		Entries []*Entry `json:"entries"`
	}
	if err := json.Unmarshal(raw, &earlier); err != nil {
		t.Fatal(err)
	}
	if len(earlier.Entries) != 4 || earlier.Entries[0].SourceLabel != "Bridge · #ops" || earlier.Entries[0].SourceURL != "https://chat.example.com/channels/ops/msg/701" || !earlier.Entries[0].SourceHandoff {
		t.Fatalf("earlier entries mismatch: %+v", earlier.Entries)
	}

	// Verify /api/super/search matches by source_label and exposes source metadata on SearchHit.
	code, raw = call("GET", "/api/super/search?q="+url.QueryEscape("Bridge #ops"), nil)
	if code != 200 {
		t.Fatalf("GET /api/super/search status=%d body=%s", code, raw)
	}
	var sr SearchResult
	if err := json.Unmarshal(raw, &sr); err != nil {
		t.Fatal(err)
	}
	if sr.Total != 1 || len(sr.Results) != 1 || sr.Results[0].ID != say1.Entry ||
		sr.Results[0].SourceLabel != "Bridge · #ops" ||
		sr.Results[0].SourceURL != "https://chat.example.com/channels/ops/msg/701" ||
		!sr.Results[0].SourceHandoff {
		t.Fatalf("search hit mismatch: %+v", sr)
	}

	// Verify router trigger surfaces source_label via `· via <label>` in formatDeliverPrompt and `via:` in Show,
	// while plain messages without source_label omit `via`.
	sp.mu.Lock()
	var trigWithSrc, trigPlain *Trigger
	for _, tr := range sp.st.Triggers {
		if tr.Ref == say1.Entry {
			trigWithSrc = tr
		} else if tr.Ref == snap.Entries[2].ID {
			trigPlain = tr
		}
	}
	sp.mu.Unlock()
	if trigWithSrc == nil || trigWithSrc.SourceLabel != "Bridge · #ops" {
		t.Fatalf("expected trigger for say1 to carry SourceLabel, got %+v", trigWithSrc)
	}
	promptWithSrc := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{trigWithSrc})
	if !strings.Contains(promptWithSrc, " · from you · via Bridge · #ops · ") {
		t.Fatalf("formatDeliverPrompt missing via source_label header:\n%s", promptWithSrc)
	}
	shown, ok := sp.Show(trigWithSrc.ID)
	if !ok || !strings.Contains(shown, "via: Bridge · #ops\n") {
		t.Fatalf("Show(%s) missing via line (ok=%v):\n%s", trigWithSrc.ID, ok, shown)
	}
	if trigPlain == nil || trigPlain.SourceLabel != "" {
		t.Fatalf("plain trigger unexpectedly carried SourceLabel: %+v", trigPlain)
	}
	promptPlain := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{trigPlain})
	if strings.Contains(promptPlain, " · via ") {
		t.Fatalf("plain trigger should omit via header:\n%s", promptPlain)
	}
}

func TestEmitHumanSourceLabelInTriggerAndRouterDoc(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)

	// Integration EmitHuman propagates sanitized SourceLabel + SourceContext into Trigger + router prompt
	// without polluting the visible user bubble text.
	mgr := newIntegrationManager(sp, sp.db, nil)
	sink := &managerSink{mgr: mgr, kind: "bridge"}
	if err := sink.EmitHuman(context.Background(), HumanEvent{
		From:          "alice",
		Text:          "Summarize the rollout status for the ops room.",
		SourceLabel:   "  Chat\t·\n#ops-room  ",
		SourceURL:     "myapp://client/chat/open?room=ops&msg=1",
		SourceHandoff: true,
		SourceContext: "Bob: Canary p99 spiked to 180ms.\r\nCarol: Rollback build 41 completed.",
	}); err != nil {
		t.Fatalf("EmitHuman: %v", err)
	}
	sp.mu.Lock()
	var lastTrig *Trigger
	if len(sp.st.Triggers) > 0 {
		lastTrig = sp.st.Triggers[len(sp.st.Triggers)-1]
	}
	var lastEntry *Entry
	if len(sp.st.Entries) > 0 {
		lastEntry = sp.st.Entries[len(sp.st.Entries)-1]
	}
	sp.mu.Unlock()
	if lastEntry == nil || lastEntry.Text != "Summarize the rollout status for the ops room." ||
		strings.Contains(lastEntry.Text, "Canary p99") ||
		lastEntry.SourceURL != "myapp://client/chat/open?room=ops&msg=1" {
		t.Fatalf("EmitHuman entry mismatch (context leaked or native URL lost): %+v", lastEntry)
	}
	if lastTrig == nil || lastTrig.SourceLabel != "Chat · #ops-room" ||
		lastTrig.SourceContext != "Bob: Canary p99 spiked to 180ms.\nCarol: Rollback build 41 completed." {
		t.Fatalf("EmitHuman trigger metadata mismatch = %+v", lastTrig)
	}
	prompt := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{lastTrig})
	if !strings.Contains(prompt, " · from alice · via Chat · #ops-room · ") {
		t.Fatalf("EmitHuman router prompt missing via label:\n%s", prompt)
	}
	ctxIdx := strings.Index(prompt, "Quoted context:\n  Bob: Canary p99 spiked to 180ms.\n  Carol: Rollback build 41 completed.")
	msgIdx := strings.Index(prompt, "Summarize the rollout status for the ops room.")
	if ctxIdx < 0 || msgIdx < 0 || ctxIdx >= msgIdx {
		t.Fatalf("EmitHuman router prompt must render Quoted context block before user message:\n%s", prompt)
	}
	shown, ok := sp.Show(lastTrig.ID)
	if !ok || !strings.Contains(shown, "Quoted context:\nBob: Canary p99 spiked to 180ms.\nCarol: Rollback build 41 completed.\n\nSummarize the rollout status for the ops room.") {
		t.Fatalf("Show(%s) missing Quoted context block (ok=%v):\n%s", lastTrig.ID, ok, shown)
	}
}

func TestSourceContextAndNativeSchemeAPI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	herdr := newHerdr(filepath.Join(dir, "missing-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = func(context.Context) (net.Conn, error) { return nil, errors.New("offline") }
	srv := &Server{
		herdr: herdr,
		token: "test-tok",
		home:  dir,
		web:   fstest.MapFS{},
		auths: newAuth(db, "test-tok"),
	}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	ts := httptest.NewServer(srv.Routes())
	defer ts.Close()

	call := func(method, path string, body any) (int, []byte) {
		t.Helper()
		var rd *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rd = bytes.NewReader(raw)
		} else {
			rd = bytes.NewReader(nil)
		}
		req, err := http.NewRequest(method, ts.URL+path, rd)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer test-tok")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	longContext := "Alice: " + strings.Repeat("前文讨论", 300) + "\nBob: 等你拍板是否灰度。"
	code, raw := call("POST", "/api/super/say", map[string]any{
		"text":           "帮我回一下可以先灰度 10%",
		"source_label":   "Bridge · #release",
		"source_url":     "MyApp://client/chat/open?room=release&msg=88",
		"source_handoff": true,
		"source_context": longContext,
	})
	if code != 200 {
		t.Fatalf("say with source_context status=%d body=%s", code, raw)
	}
	var sayCtx struct {
		Entry   string `json:"entry"`
		Trigger string `json:"trigger"`
	}
	_ = json.Unmarshal(raw, &sayCtx)

	// Plain message without source_context keeps 100% identical backward-compatible behavior.
	code, raw = call("POST", "/api/super/say", map[string]any{
		"text": "普通提问不带上下文",
	})
	if code != 200 {
		t.Fatalf("plain say status=%d body=%s", code, raw)
	}
	var sayPlain struct {
		Entry   string `json:"entry"`
		Trigger string `json:"trigger"`
	}
	_ = json.Unmarshal(raw, &sayPlain)

	// Reply quoting native-scheme user entry inherits normalized myapp:// source_url.
	code, raw = call("POST", "/api/super/reply", map[string]any{
		"text": "收到，先灰度 10%，观察半小时无异常再扩量。",
		"re":   sayCtx.Entry,
	})
	if code != 200 {
		t.Fatalf("reply status=%d body=%s", code, raw)
	}

	// GET /api/super snapshot must keep entry.Text clean (zero source_context leak) and preserve native scheme URL.
	code, raw = call("GET", "/api/super", nil)
	if code != 200 {
		t.Fatalf("GET /api/super status=%d", code)
	}
	if strings.Contains(string(raw), "前文讨论") || strings.Contains(string(raw), "source_context") || strings.Contains(string(raw), "[context]") || strings.Contains(string(raw), "Quoted context:") {
		t.Fatalf("source_context leaked into UI snapshot payload: %s", raw)
	}
	var snap superView
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Entries) != 3 {
		t.Fatalf("entries len=%d, want 3", len(snap.Entries))
	}
	if snap.Entries[0].Text != "帮我回一下可以先灰度 10%" ||
		snap.Entries[0].SourceURL != "myapp://client/chat/open?room=release&msg=88" ||
		!snap.Entries[0].SourceHandoff {
		t.Fatalf("entry 0 mismatch: %+v", snap.Entries[0])
	}
	if snap.Entries[2].Re == nil || snap.Entries[2].Re.SourceURL != "myapp://client/chat/open?room=release&msg=88" {
		t.Fatalf("reply quote did not inherit native app source_url: %+v", snap.Entries[2].Re)
	}

	// Verify Trigger delivery prompt renders [context] before the user message WITHOUT spilling/dropping the user message.
	sp.mu.Lock()
	trCtx := sp.st.trigger(sayCtx.Trigger)
	trPlain := sp.st.trigger(sayPlain.Trigger)
	sp.mu.Unlock()
	if trCtx == nil || trCtx.SourceContext != longContext {
		t.Fatalf("trigger missing source_context: %+v", trCtx)
	}
	promptCtx := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{trCtx})
	cPos := strings.Index(promptCtx, "Quoted context:\n  Alice: ")
	mPos := strings.Index(promptCtx, "Bob: 等你拍板是否灰度。\n  \n  帮我回一下可以先灰度 10%")
	if cPos < 0 || mPos < 0 || cPos >= mPos {
		t.Fatalf("formatDeliverPrompt must place Quoted context before complete user message:\n%s", promptCtx)
	}
	if strings.Contains(promptCtx, "[spilled;") {
		t.Fatalf("short user message must NOT be spilled by long source_context:\n%s", promptCtx)
	}
	shownCtx, ok := sp.Show(sayCtx.Trigger)
	if !ok || !strings.Contains(shownCtx, "Quoted context:\n"+longContext+"\n\n帮我回一下可以先灰度 10%") {
		t.Fatalf("Show(%s) missing Quoted context (ok=%v):\n%s", sayCtx.Trigger, ok, shownCtx)
	}

	// Oversized user message (>routerInlineDeliverSpillRunes) paired with source_context still preserves Quoted context and spills only the long user body.
	bigMsg := "正文开头：" + strings.Repeat("详细需求", 2100) + "正文结尾"
	code, raw = call("POST", "/api/super/say", map[string]any{
		"text":           bigMsg,
		"source_context": "Alice: background context line",
	})
	if code != 200 {
		t.Fatalf("big say status=%d body=%s", code, raw)
	}
	var sayBig struct {
		Trigger string `json:"trigger"`
	}
	_ = json.Unmarshal(raw, &sayBig)
	sp.mu.Lock()
	trBig := sp.st.trigger(sayBig.Trigger)
	sp.mu.Unlock()
	promptBig := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{trBig})
	if !strings.Contains(promptBig, "Quoted context:\n  Alice: background context line\n  \n  正文开头：") || !strings.Contains(promptBig, "[spilled; run `calico show "+sayBig.Trigger+"`]") {
		t.Fatalf("oversized user message with context formatted unexpectedly:\n%s", promptBig)
	}
	shownBig, ok := sp.Show(sayBig.Trigger)
	if !ok || !strings.Contains(shownBig, "Quoted context:\nAlice: background context line\n\n"+bigMsg) {
		t.Fatalf("Show(%s) missing full context+message (ok=%v)", sayBig.Trigger, ok)
	}

	// Backward compatibility: plain trigger has zero Quoted context block in prompt or Show.
	promptPlain := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{trPlain})
	if strings.Contains(promptPlain, "[context]") || strings.Contains(promptPlain, "Quoted context:") {
		t.Fatalf("plain trigger prompt unexpectedly contained context label:\n%s", promptPlain)
	}
	shownPlain, ok := sp.Show(sayPlain.Trigger)
	if !ok || strings.Contains(shownPlain, "[context]") || strings.Contains(shownPlain, "Quoted context:") {
		t.Fatalf("plain trigger Show unexpectedly contained context label (ok=%v):\n%s", ok, shownPlain)
	}

	// Persistence round-trip through SQLite preserves both Trigger.SourceContext and Entry native scheme URL.
	sp.flush()
	reloaded, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.trigger(sayCtx.Trigger); got == nil || got.SourceContext != longContext {
		t.Fatalf("reloaded trigger lost SourceContext: %+v", got)
	}
	if len(reloaded.Entries) != 4 || reloaded.Entries[0].SourceURL != "myapp://client/chat/open?room=release&msg=88" {
		t.Fatalf("reloaded entry lost native SourceURL: %+v", reloaded.Entries)
	}
}

func TestParseSayAndReplySourceFlags(t *testing.T) {
	t.Parallel()

	// Flags before and after positional message for `calico say` (including native scheme URL and --source-context).
	sayBody, err := parseSay([]string{
		"hello", "from", "bridge",
		"--source-label", "Bridge · #ops",
		"--source-url", "myapp://client/chat/open?id=1",
		"--source-handoff",
		"--source-context", "Alice: deploy?\r\nBob: waiting",
	}, nil, true)
	if err != nil {
		t.Fatalf("parseSay: %v", err)
	}
	if sayBody["text"] != "hello from bridge" ||
		sayBody["source_label"] != "Bridge · #ops" ||
		sayBody["source_url"] != "myapp://client/chat/open?id=1" ||
		sayBody["source_handoff"] != true ||
		sayBody["source_context"] != "Alice: deploy?\nBob: waiting" {
		t.Fatalf("parseSay body = %#v", sayBody)
	}

	// Piped stdin for `calico say` without --source-context omits source_context cleanly.
	sayStdin, err := parseSay([]string{"--source-label", "Webhook · CI"}, strings.NewReader("build passed"), false)
	if err != nil {
		t.Fatalf("parseSay stdin: %v", err)
	}
	if sayStdin["text"] != "build passed" || sayStdin["source_label"] != "Webhook · CI" {
		t.Fatalf("parseSay stdin body = %#v", sayStdin)
	}
	if _, exists := sayStdin["source_context"]; exists {
		t.Fatalf("parseSay stdin unexpectedly set source_context: %#v", sayStdin)
	}

	// Flags before and after positional text for `calico reply`.
	replyBody, err := parseReply([]string{
		"--re", "e12",
		"Fixed the cache key.",
		"--source-label", "Chat · #eng",
		"--source-url", "https://chat.example.com/c/2",
		"--source-handoff",
	}, nil, true)
	if err != nil {
		t.Fatalf("parseReply: %v", err)
	}
	if replyBody["text"] != "Fixed the cache key." ||
		replyBody["re"] != "e12" ||
		replyBody["source_label"] != "Chat · #eng" ||
		replyBody["source_url"] != "https://chat.example.com/c/2" ||
		replyBody["source_handoff"] != true {
		t.Fatalf("parseReply body = %#v", replyBody)
	}
}

func TestSourceBadgeWebContract(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const webBundle = require("./scripts/web-bundle.cjs");
const appSrc = webBundle.readWebAppJS();
const allAppSrc = webBundle.readWebAllAppJS();
const cssSrc = webBundle.readWebAppCSS();
const cacheSrc = fs.readFileSync("web/cache.js", "utf8");

// 1) Zero TDZ: core source-badge, markdown cleaner & handoff helpers must be hoisted function declarations.
for (const fn of [
  "cleanSourceBadgeLabel",
  "isBlockedSourceScheme",
  "parseSafeSourceUrl",
  "isNativeAppSourceUrl",
  "renderSourceBadgeHtml",
  "resolveEntrySourceTarget",
  "loadCopyOpenUsed",
  "isCopyOpenUsed",
  "markCopyOpenUsed",
  "copyOpenIconHtml",
  "copyOpenBtnMeta",
  "applyCopyOpenBtnState",
  "syncCopyOpenButtons",
  "renderCopyOpenBtnHtml",
  "markdownToChatPlainText",
  "formatCopyOpenPlainText",
  "copyTextForGesture",
  "isIOSWebKit",
  "openViaGestureAnchor",
  "openNativeAppUrl",
  "closePendingHandoff",
  "trackHandoffWindow",
  "openHandoffExternalUrl",
  "openSafeExternalUrl",
]) {
  assert.ok(new RegExp("\\bfunction\\s+" + fn + "\\s*\\(").test(appSrc), "must be hoisted function: " + fn);
}

// Extract helper block cleanly for isolated behavioral tests.
function extractFn(src, name) {
  const idx = src.indexOf("function " + name + "(");
  assert.ok(idx >= 0, "missing function " + name);
  let i = src.indexOf("(", idx);
  let pDepth = 0;
  for (; i < src.length; i++) {
    if (src[i] === "(") pDepth++;
    else if (src[i] === ")") { pDepth--; if (pDepth === 0) { i++; break; } }
  }
  i = src.indexOf("{", i);
  let depth = 0, inStr = "", esc = false;
  for (; i < src.length; i++) {
    const ch = src[i];
    if (esc) { esc = false; continue; }
    if (inStr) {
      if (ch === "\\") { esc = true; continue; }
      if (ch === inStr) inStr = "";
      continue;
    }
    if (ch === '"' || ch === "'" || ch === "` + "`" + `") { inStr = ch; continue; }
    if (ch === "{") depth++;
    else if (ch === "}") { depth--; if (depth === 0) return src.slice(idx, i + 1); }
  }
  throw new Error("unclosed function " + name);
}

const helpersCode = [
  "const esc = (s) => String(s ?? '').replace(/[&<>\"']/g, (c) => ({'&':'&amp;','<':'&lt;','>':'&gt;','\"':'&quot;',\"'\":'&#39;'}[c]));",
  "const tx = (_k, zh, vars) => !vars ? zh : zh.replace(/\\{([a-zA-Z0-9_]+)\\}/g, (_, k) => String(vars[k] ?? ''));",
  "let _isStandalone = false, _isIOS = false;",
  "let _assistantName = 'Calico';",
  "function identityDisplayName() { return _assistantName; }",
  "function isStandaloneMode() { return _isStandalone; }",
  "function isIOSWebKit() { return _isIOS; }",
  "const openedCalls = [];",
  "const fakeListeners = { focus: [], visibilitychange: [], pagehide: [] };",
  "let _docHidden = false, _docVis = 'visible', _docFocused = true;",
  "const timers = [];",
  "const window = { open(url, target, features) { const w = { url, target, features, closed: false, opener: {}, focused: false, focus() { this.focused = true; }, close() { this.closed = true; } }; openedCalls.push(w); return w; }, addEventListener(t, f) { (fakeListeners[t] ||= []).push(f); }, removeEventListener(t, f) { fakeListeners[t] = (fakeListeners[t] || []).filter(x => x !== f); } };",
  "const document = { get hidden() { return _docHidden; }, get visibilityState() { return _docVis; }, hasFocus() { return _docFocused; }, addEventListener(t, f) { (fakeListeners[t] ||= []).push(f); }, removeEventListener(t, f) { fakeListeners[t] = (fakeListeners[t] || []).filter(x => x !== f); }, body: { appendChild(el) { this.last = el; }, }, createElement(tag) { return { tag, style: {}, clicked: false, removed: false, click() { this.clicked = true; openedCalls.push({ anchorHref: this.href, target: this.target, rel: this.rel }); }, remove() { this.removed = true; } }; } };",
  "const location = { href: 'https://calico.example.com/', origin: 'https://calico.example.com' };",
  "function setTimeout(fn, ms) { const rec = { fn, ms, cleared: false }; timers.push(rec); return rec; }",
  "function clearTimeout(rec) { if (rec) rec.cleared = true; }",
  "var _pendingHandoff = null;",
  "var _copyOpenUsedList = null, _copyOpenUsedSet = null, _copyOpenFlashTimers = null;",
  "const _lsMap = new Map(); let _lsThrow = false;",
  "const localStorage = { getItem(k) { if (_lsThrow) throw new Error('SecurityError'); return _lsMap.has(k) ? _lsMap.get(k) : null; }, setItem(k, v) { if (_lsThrow) throw new Error('QuotaExceededError'); _lsMap.set(k, String(v)); } };",
  extractFn(appSrc, "cleanSourceBadgeLabel"),
  extractFn(appSrc, "isBlockedSourceScheme"),
  extractFn(appSrc, "parseSafeSourceUrl"),
  extractFn(appSrc, "isNativeAppSourceUrl"),
  extractFn(appSrc, "srcExtIconHtml"),
  extractFn(appSrc, "renderSourceBadgeHtml"),
  extractFn(appSrc, "resolveEntrySourceTarget"),
  extractFn(appSrc, "resolveCopyOpenTarget"),
  extractFn(appSrc, "loadCopyOpenUsed"),
  extractFn(appSrc, "isCopyOpenUsed"),
  extractFn(appSrc, "markCopyOpenUsed"),
  extractFn(appSrc, "copyOpenIconHtml"),
  extractFn(appSrc, "copyOpenBtnMeta"),
  extractFn(appSrc, "applyCopyOpenBtnState"),
  extractFn(appSrc, "syncCopyOpenButtons"),
  extractFn(appSrc, "renderCopyOpenBtnHtml"),
  extractFn(appSrc, "measureMdIndent"),
  extractFn(appSrc, "stripMdIndent"),
  extractFn(appSrc, "listItemContentIndent"),
  extractFn(appSrc, "markdownToChatPlainText"),
  extractFn(appSrc, "formatCopyOpenPlainText"),
  extractFn(appSrc, "parseSafeExternalUrl"),
  extractFn(appSrc, "openViaGestureAnchor"),
  extractFn(appSrc, "openNativeAppUrl"),
  extractFn(appSrc, "closePendingHandoff"),
  extractFn(appSrc, "trackHandoffWindow"),
  extractFn(appSrc, "notifyExtLinkBlocked"),
  extractFn(appSrc, "openHandoffExternalUrl"),
  extractFn(appSrc, "openSafeExternalUrl"),
  "module.exports = { cleanSourceBadgeLabel, parseSafeSourceUrl, isNativeAppSourceUrl, renderSourceBadgeHtml, resolveEntrySourceTarget, resolveCopyOpenTarget, loadCopyOpenUsed, isCopyOpenUsed, markCopyOpenUsed, copyOpenIconHtml, copyOpenBtnMeta, applyCopyOpenBtnState, syncCopyOpenButtons, renderCopyOpenBtnHtml, markdownToChatPlainText, formatCopyOpenPlainText, setAssistantName(n) { _assistantName = n; }, openNativeAppUrl, openSafeExternalUrl, openHandoffExternalUrl, openedCalls, fakeListeners, timers, lsMap: _lsMap, setLSThrow(v) { _lsThrow = !!v; }, resetCopyOpenUsed() { _copyOpenUsedList = null; _copyOpenUsedSet = null; _lsMap.clear(); }, setEnv(o) { if ('standalone' in o) _isStandalone = o.standalone; if ('ios' in o) _isIOS = o.ios; if ('hidden' in o) _docHidden = o.hidden; if ('vis' in o) _docVis = o.vis; if ('focused' in o) _docFocused = o.focused; } };",
].join("\n");

const sandbox = { module: { exports: {} }, URL, Date, Math, Number, String, Array, Map, Set, WeakMap, Promise, Object, RegExp, JSON };
vm.runInNewContext(helpersCode, sandbox);
const H = sandbox.module.exports;

// 2) Badge rendering & XSS protocol filtering.
assert.strictEqual(H.renderSourceBadgeHtml({ role: "user", text: "hi" }), "", "plain entry must render no badge");
const linked = H.renderSourceBadgeHtml({ source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true });
assert.ok(linked.startsWith('<a class="src-badge is-link"'), "valid https renders link badge");
assert.ok(linked.includes('target="_blank" rel="noopener noreferrer"'), "link badge has noopener noreferrer");
assert.ok(linked.includes('data-source-handoff="1"'), "handoff badge carries data-source-handoff=1");

const badJs = H.renderSourceBadgeHtml({ source_label: "Webhook · Test", source_url: "javascript:alert(1)", source_handoff: true });
assert.ok(badJs.startsWith('<span class="src-badge"'), "javascript: URL must downgrade to non-link span");
assert.ok(!badJs.includes("href=") && !badJs.includes("javascript:"), "no href or javascript: in rendered markup");

// 2b) Native custom app scheme allowlist & dangerous scheme denylist parity.
assert.strictEqual(H.parseSafeSourceUrl("myapp://client/chat/open?room=ops&msg=42"), "myapp://client/chat/open?room=ops&msg=42");
assert.strictEqual(H.parseSafeSourceUrl("My-App.v2+beta://open_chat/item?user=a@b.com#top"), "my-app.v2+beta://open_chat/item?user=a@b.com#top");
assert.strictEqual(H.parseSafeSourceUrl("chatapp:///open/room/42"), "chatapp:///open/room/42");
assert.strictEqual(H.isNativeAppSourceUrl("myapp://client/chat/open?id=1"), true);
assert.strictEqual(H.isNativeAppSourceUrl("https://chat.example.com/m/1"), false);
for (const dangerous of [
  "javascript:alert(1)",
  "javascript://%0aalert(1)",
  "data:text/html,<script>alert(1)</script>",
  "data://text/html,hi",
  "vbscript:msgbox(1)",
  "vbscript://msgbox(1)",
  "file:///etc/passwd",
  "blob:https://example.com/1",
  "blob://https://example.com/1",
  "about:blank",
  "about://blank",
  "chrome://settings",
  "chrome-extension://abc/page.html",
  "edge://settings",
  "view-source:https://example.com",
  "view-source://https://example.com",
  "ftp://files.example.com/a",
  "1bad://open",
  "bad_scheme://open",
  "myapp://",
  "myapp:///",
  "myapp://user:pass@open/chat",
  "myapp://@open/chat",
  "myapp://host\\evil/path",
  "myapp://open space",
  "myapp://open\nline",
  "myapp://open/" + "a".repeat(2050),
]) {
  assert.strictEqual(H.parseSafeSourceUrl(dangerous), "", "must reject unsafe URL: " + dangerous);
  assert.strictEqual(H.openSafeExternalUrl(dangerous), false, "openSafeExternalUrl must reject unsafe URL: " + dangerous);
}

// Native app scheme badge always renders target="_self" + data-source-native="1" (never target="_blank") on every platform.
for (const env of [
  { standalone: false, ios: false },
  { standalone: true, ios: false },
  { standalone: false, ios: true },
  { standalone: true, ios: true },
]) {
  H.setEnv(env);
  for (const handoff of [false, true]) {
    const nb = H.renderSourceBadgeHtml({ source_label: "Bridge · #ops", source_url: "myapp://client/chat/open?id=9", source_handoff: handoff });
    assert.ok(nb.startsWith('<a class="src-badge is-link"'), "native scheme renders clickable badge");
    assert.ok(nb.includes('href="myapp://client/chat/open?id=9"'), "native scheme href preserved");
    assert.ok(nb.includes('target="_self" rel="noreferrer" data-source-native="1"'), "native badge must use target=_self and data-source-native=1");
    assert.ok(!nb.includes('target="_blank"'), "native badge must never use target=_blank");

    const beforeCount = H.openedCalls.length;
    const ok = H.openSafeExternalUrl("myapp://client/chat/open?id=9", { handoff, preferPopup: true, fromButton: true });
    assert.strictEqual(ok, true);
    assert.strictEqual(H.openedCalls.length, beforeCount + 1);
    const call = H.openedCalls.at(-1);
    assert.strictEqual(call.anchorHref, "myapp://client/chat/open?id=9", "native scheme must dispatch via same-window anchor");
    assert.strictEqual(call.target, "_self", "native scheme must never open _blank");
    assert.strictEqual(call.rel, "noreferrer");
    assert.strictEqual(call.features, undefined, "native scheme must never invoke window.open popup");
  }
}
H.setEnv({ standalone: false, ios: false });

// 3) Parent source_url inheritance for Calico replies.
const parentMap = new Map([
  ["e1", { id: "e1", role: "user", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true }],
  ["e2", { id: "e2", role: "user", source_label: "Webhook · Only", source_url: "javascript:alert(1)" }],
]);
const tOwn = H.resolveEntrySourceTarget({ id: "e10", role: "calico", source_label: "Chat · #eng", source_url: "https://chat.example.com/m/10" }, parentMap);
assert.strictEqual(tOwn.url, "https://chat.example.com/m/10");
assert.strictEqual(tOwn.inherited, false);

const tParent = H.resolveEntrySourceTarget({ id: "e11", role: "calico", re: { entry: "e1" } }, parentMap);
assert.strictEqual(tParent.url, "https://chat.example.com/m/1");
assert.strictEqual(tParent.handoff, true);
assert.strictEqual(tParent.inherited, true);

const tTrimmedQuote = H.resolveEntrySourceTarget({ id: "e12", role: "calico", re: { entry: "e999", source_label: "Bridge · #old", source_url: "https://chat.example.com/m/999", source_handoff: true } }, parentMap);
assert.strictEqual(tTrimmedQuote.url, "https://chat.example.com/m/999");
assert.strictEqual(tTrimmedQuote.handoff, true);

assert.strictEqual(H.resolveEntrySourceTarget({ id: "e13", role: "calico", re: { entry: "e2" } }, parentMap), null, "unsafe/empty parent URL must not produce copy-open target");

const btnHtml = H.renderCopyOpenBtnHtml("e11", tParent, "main");
assert.ok(btnHtml.includes('data-copy-open="e11"') && btnHtml.includes('data-source-handoff="1"') && btnHtml.includes("复制并跳转"), "copy-open button markup");
assert.ok(!btnHtml.includes("is-copied") && !btnHtml.includes("disabled"), "unclicked button has no is-copied or disabled");

// 3b) Persistent clicked state in localStorage (200-item LRU cap, private-mode safe, repeat clicks always enabled).
assert.strictEqual(H.isCopyOpenUsed("e11"), false);
H.markCopyOpenUsed("e11");
assert.strictEqual(H.isCopyOpenUsed("e11"), true);
assert.deepStrictEqual(JSON.parse(H.lsMap.get("calico.copyOpenUsed")), ["e11"]);

const usedMainHtml = H.renderCopyOpenBtnHtml("e11", tParent, "main");
assert.ok(usedMainHtml.includes('class="copy-open-btn is-copied"'), "clicked main button gets is-copied class");
assert.ok(usedMainHtml.includes('data-copy-open-used="1"') && usedMainHtml.includes("co-ico-check") && usedMainHtml.includes("已复制"), "clicked main button swaps icon and label");
assert.ok(!usedMainHtml.includes("disabled"), "clicked button must stay enabled for repeat clicks");

const usedDrawerHtml = H.renderCopyOpenBtnHtml("e11", tParent, "drawer");
assert.ok(usedDrawerHtml.includes('class="td-act td-copy-open is-copied"'), "clicked drawer button gets is-copied class");
assert.ok(usedDrawerHtml.includes("co-ico-check") && usedDrawerHtml.includes("已复制"), "clicked drawer button matches main chat state");

// Reload from localStorage (clearing in-memory cache) preserves clicked state.
H.resetCopyOpenUsed();
H.lsMap.set("calico.copyOpenUsed", JSON.stringify(["e11", "e12", "e11"]));
assert.strictEqual(H.isCopyOpenUsed("e11"), true, "persisted entry restored after reload");
assert.strictEqual(H.isCopyOpenUsed("e12"), true);
assert.strictEqual(H.isCopyOpenUsed("e99"), false);

// 200-item LRU cap: evicts oldest entries while keeping most-recently clicked entries.
H.resetCopyOpenUsed();
for (let i = 1; i <= 205; i++) H.markCopyOpenUsed("id-" + i);
const stored200 = JSON.parse(H.lsMap.get("calico.copyOpenUsed"));
assert.strictEqual(stored200.length, 200, "localStorage list must cap at 200 entries");
assert.strictEqual(H.isCopyOpenUsed("id-1"), false, "oldest entries beyond 200 must be evicted");
assert.strictEqual(H.isCopyOpenUsed("id-5"), false);
assert.strictEqual(H.isCopyOpenUsed("id-6"), true);
assert.strictEqual(H.isCopyOpenUsed("id-205"), true);
// Re-clicking an older retained ID promotes it to tail so the next eviction drops id-7 instead of id-6.
H.markCopyOpenUsed("id-6");
H.markCopyOpenUsed("id-206");
assert.strictEqual(H.isCopyOpenUsed("id-6"), true, "re-clicked entry refreshed in LRU order");
assert.strictEqual(H.isCopyOpenUsed("id-7"), false, "least-recently used entry evicted next");

// Private browsing / storage quota errors must not throw and still track in memory.
H.resetCopyOpenUsed();
H.setLSThrow(true);
assert.doesNotThrow(() => H.markCopyOpenUsed("priv-1"));
assert.strictEqual(H.isCopyOpenUsed("priv-1"), true, "in-memory fallback keeps clicked state when localStorage throws");
H.setLSThrow(false);
H.resetCopyOpenUsed();

// Repeat-click flash timer resets cleanly without stacking and updates attributes in place.
const mkFakeBtn = () => {
  const classes = new Set(["copy-open-btn"]);
  const attrs = { "data-copy-open": "e11", "data-source-label": "Bridge · #ops" };
  const lbl = { textContent: "复制并跳转" };
  const ico = { classList: { contains: (c) => c === "co-ico" }, parentNode: { replaceChild(next) { btn._ico = next; } } };
  const btn = {
    dataset: { copyOpen: "e11", sourceLabel: "Bridge · #ops" },
    offsetWidth: 42,
    classList: {
      add(c) { classes.add(c); },
      remove(c) { classes.delete(c); },
      toggle(c, v) { if (v === undefined) { if (classes.has(c)) classes.delete(c); else classes.add(c); } else if (v) classes.add(c); else classes.delete(c); },
      contains(c) { return classes.has(c); },
    },
    setAttribute(k, v) { attrs[k] = String(v); },
    removeAttribute(k) { delete attrs[k]; },
    querySelector(sel) { return sel === ".co-lbl" ? lbl : sel === ".co-ico" ? ico : null; },
    _attrs: attrs,
    _lbl: lbl,
  };
  return btn;
};
const fBtn = mkFakeBtn();
const timerStart = H.timers.length;
H.applyCopyOpenBtnState(fBtn, true, { label: "Bridge · #ops" }, true);
assert.ok(fBtn.classList.contains("is-copied") && fBtn.classList.contains("is-just-copied"));
assert.strictEqual(fBtn._lbl.textContent, "已复制");
assert.strictEqual(fBtn._attrs["data-copy-open-used"], "1");
assert.ok(fBtn._attrs["aria-label"].includes("已复制"), "aria-label must include visible label");
const firstFlash = H.timers[timerStart];
assert.ok(firstFlash && !firstFlash.cleared);
H.applyCopyOpenBtnState(fBtn, true, { label: "Bridge · #ops" }, true);
assert.strictEqual(firstFlash.cleared, true, "repeat click must clear prior flash timer instead of stacking");
const secondFlash = H.timers[H.timers.length - 1];
secondFlash.fn();
assert.ok(fBtn.classList.contains("is-copied") && !fBtn.classList.contains("is-just-copied"), "after flash ends, persistent is-copied remains");

// CSS & i18n contracts for clicked copy-open state.
assert.ok(cssSrc.includes(".msg-acts .copy-open-btn.is-copied"), "CSS must style muted clicked main button");
assert.ok(cssSrc.includes(".td-copy-open.is-copied"), "CSS must style muted clicked drawer button");
assert.ok(cssSrc.includes(".msg-acts .copy-open-btn.is-copied:is(:hover, :focus-visible)"), "hover/focus must restore full contrast on clicked button");
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
assert.ok(i18nSrc.includes('"calico.copyAndOpenDone": "已复制"') && i18nSrc.includes('"calico.copyAndOpenDone": "Copied"'), "i18n must include zh/en clicked labels");

// 4) Handoff auto-reclaim vs normal web link preservation.
H.setEnv({ standalone: false, ios: false, hidden: true, vis: "hidden", focused: false });
const normalRes = H.openSafeExternalUrl("https://code.example.com/org/repo/pull/1", { handoff: false, preserveClipboard: true });
assert.strictEqual(normalRes, true);
const normalWin = H.openedCalls.at(-1);
assert.strictEqual(normalWin.features, "noopener,noreferrer");
assert.strictEqual(normalWin.closed, false, "normal web link must NOT be auto-closed");

const handoffRes = H.openSafeExternalUrl("https://chat.example.com/handoff/1", { handoff: true, preserveClipboard: true, bgReclaimMs: 400 });
assert.strictEqual(handoffRes, true);
const handoffWin = H.openedCalls.at(-1);
assert.ok(handoffWin.features && handoffWin.features.includes("popup"), "desktop handoff uses compact launcher popup");
assert.strictEqual(handoffWin.closed, false);
// Background reclaim timer closes stub window when tab is blurred/hidden.
const reclaimTimer = H.timers.find((x) => !x.cleared && x.ms === 400);
assert.ok(reclaimTimer, "reclaim timer must be scheduled");
reclaimTimer.fn();
assert.strictEqual(handoffWin.closed, true, "handoff stub window must auto-close");

// Return-to-Calico focus/visibility reclaim in macOS PWA standalone mode.
H.setEnv({ standalone: true, ios: false, hidden: false, vis: "visible", focused: true });
H.openSafeExternalUrl("https://chat.example.com/handoff/2", { handoff: true, returnMinMs: 0 });
const pwaWin = H.openedCalls.at(-1);
assert.strictEqual(pwaWin.closed, false);
for (const fn of [...H.fakeListeners.visibilitychange]) fn();
assert.strictEqual(pwaWin.closed, true, "PWA return visibilitychange must immediately close handoff stub");

// iOS/iPadOS Safari & Standalone PWA: handoff Universal Link uses same-window anchor (target=_self, NO _blank)
// to avoid spawning an orphaned blank tab or stuck SFSafariViewController sheet on return.
for (const standalone of [false, true]) {
  H.setEnv({ standalone, ios: true });
  const beforeCount = H.openedCalls.length;
  H.openSafeExternalUrl("https://chat.example.com/universal/3", { handoff: true });
  assert.strictEqual(H.openedCalls.length, beforeCount + 1);
  assert.strictEqual(H.openedCalls.at(-1).anchorHref, "https://chat.example.com/universal/3");
  assert.strictEqual(H.openedCalls.at(-1).target, "_self", "iOS handoff must use same-window _self (standalone=" + standalone + ")");
  assert.strictEqual(H.openedCalls.at(-1).rel, "noreferrer");
}
// iOS source badge with source_handoff omits target="_blank" while non-handoff keeps target="_blank".
H.setEnv({ standalone: true, ios: true });
const iosHandoffBadge = H.renderSourceBadgeHtml({ source_label: "Bridge · #ops", source_url: "https://chat.example.com/u/1", source_handoff: true });
assert.ok(!iosHandoffBadge.includes('target="_blank"'), "iOS handoff badge must omit target=_blank");
assert.ok(iosHandoffBadge.includes('rel="noreferrer"'), "iOS handoff badge keeps rel=noreferrer");
const iosNormalBadge = H.renderSourceBadgeHtml({ source_label: "Docs · Guide", source_url: "https://docs.example.com/a", source_handoff: false });
assert.ok(iosNormalBadge.includes('target="_blank" rel="noopener noreferrer"'), "iOS non-handoff badge keeps target=_blank");
// Non-handoff web link from button in iOS standalone PWA still opens externally with _blank.
H.openSafeExternalUrl("https://docs.example.com/normal", { handoff: false, fromButton: true });
assert.strictEqual(H.openedCalls.at(-1).target, "_blank");
assert.strictEqual(H.openedCalls.at(-1).rel, "noopener noreferrer");
H.setEnv({ standalone: false, ios: false });

// 4b) Copy-and-open Markdown-to-chat plain text cleaner (and regular copy stays raw Markdown).
const BT = String.fromCharCode(96);
const FENCE = BT + BT + BT;
const sampleMd = [
  "---",
  "### **发布结论** ###",
  "",
  "",
  "1. **模型与配置已锁定**：全面使用 **" + BT + "lite-v2" + BT + "（关闭思考）+ 1,800 字截断**。",
  "  - 效果：盲测准确率 **100%**，误判率 *0%*，详见 [**评测文档** (" + BT + "v2" + BT + ")](https://docs.example.com/eval_report_(v2)).",
  "  - 成本：仅为 " + BT + "pro-60b" + BT + " 的 **1/9——跑 5,500 万约 **3 万**（全量约 **6 万**），耗时 ~1.5 天。",
  "  - [x] 已完成 " + BT + "dwd_catalog_df" + BT + " 验收，表达式 2**10 与 2 * 3 * 4 和 snake_case_key 保持原样。",
  "  - [ ] 待确认 __发布时间__ 与 ~~旧方案~~，见 <https://status.example.com/run_42> 与 [https://status.example.com/run_42](https://status.example.com/run_42)。",
  "",
  "> [!NOTE]",
  "> 引用说明：保留转义 \\*星号\\* 与下方代码块。",
  "",
  "| 维度 | 结果 |",
  "| --- | :---: |",
  "| **延迟** | " + BT + "24ms" + BT + " |",
  "",
  FENCE + "python",
  "# keep_code_verbatim",
  "val = a * b + foo_bar",
  FENCE,
  "---",
].join("\n");
const cleanedChat = H.markdownToChatPlainText(sampleMd);
assert.ok(!cleanedChat.replace("2**10", "").includes("**"), "must strip all bold markers (including malformed nested **):\n" + cleanedChat);
assert.ok(!cleanedChat.includes("__"), "must strip __ bold markers:\n" + cleanedChat);
assert.ok(!cleanedChat.includes("~~"), "must strip ~~ strikethrough:\n" + cleanedChat);
assert.ok(!cleanedChat.includes(BT), "must strip inline & fenced backticks:\n" + cleanedChat);
assert.ok(!/^###/m.test(cleanedChat), "must strip heading # prefixes:\n" + cleanedChat);
assert.ok(!/^---$/m.test(cleanedChat), "must strip horizontal rules:\n" + cleanedChat);
assert.ok(!cleanedChat.includes("\n\n\n"), "must collapse excess blank lines:\n" + cleanedChat);
assert.ok(!cleanedChat.includes("[!NOTE]"), "must strip callout tag:\n" + cleanedChat);
assert.ok(cleanedChat.includes("发布结论"), "keeps heading text");
assert.ok(cleanedChat.includes("1. 模型与配置已锁定：全面使用 lite-v2（关闭思考）+ 1,800 字截断。"), "strips nested code inside bold cleanly");
assert.ok(cleanedChat.includes("  • 效果：盲测准确率 100%，误判率 0%，详见 评测文档 (v2) (https://docs.example.com/eval_report_(v2))."), "converts bullets & markdown links with balanced parens");
assert.ok(cleanedChat.includes("  • 成本：仅为 pro-60b 的 1/9——跑 5,500 万约 3 万（全量约 6 万），耗时 ~1.5 天。"), "handles malformed nested bold cleanly");
assert.ok(cleanedChat.includes("  ✓ 已完成 dwd_catalog_df 验收，表达式 2**10 与 2 * 3 * 4 和 snake_case_key 保持原样。"), "preserves snake_case and math expressions");
assert.ok(cleanedChat.includes("  • 待确认 发布时间 与 旧方案，见 https://status.example.com/run_42 与 https://status.example.com/run_42。"), "preserves URL underscores and deduplicates [url](url)");
assert.ok(cleanedChat.includes("引用说明：保留转义 *星号* 与下方代码块。"), "unescapes escaped asterisks without stripping them");
assert.ok(cleanedChat.includes("• 延迟：24ms"), "formats short 2-col KV table cleanly without pipe header:\n" + cleanedChat);
assert.ok(!cleanedChat.includes("维度 | 结果") && !cleanedChat.includes("延迟 | 24ms"), "must not emit raw pipe-joined table rows:\n" + cleanedChat);
assert.ok(cleanedChat.includes("# keep_code_verbatim\nval = a * b + foo_bar"), "preserves fenced code block body verbatim");
assert.strictEqual(H.markdownToChatPlainText("这是 _italic_ 和 2*3*4 与 my_var_name"), "这是 italic 和 2*3*4 与 my_var_name");

// 4b-2) Rich Markdown tables (short 2-col KV, long 2-col comparison, 3+ col short/long, edge cases)
//       plus metrics & steps fenced blocks without raw pipe concatenation.
const short2ColMd = [
  "| 指标 | 数值 |",
  "| --- | ---: |",
  "| **QPS** | 12,400 |",
  "| 成功率： | 99.98% |",
  "| 耗时 | 约 1.5 天 |",
  "| 分支 | " + BT + "fix/copy-plain-table" + BT + " |",
  "| - | 兜底值 |",
  "| 仅首列 | |",
].join("\n");
assert.strictEqual(
  H.markdownToChatPlainText(short2ColMd),
  [
    "• QPS：12,400",
    "• 成功率：99.98%",
    "• 耗时：约 1.5 天",
    "• 分支：fix/copy-plain-table",
    "• 数值：兜底值",
    "• 仅首列",
  ].join("\n"),
  "short 2-col KV table should render as compact bullets without header row or pipes",
);

const long2ColMd = [
  "| 现状问题： | 优化方案： |",
  "| --- | --- |",
  "| 表格点复制后压成难看的 " + BT + "A \\| B" + BT + " 竖线串，手机上没法读。 | 按列数和文本宽度转为清晰的纯文本分段列表，彻底告别竖线拼接。 |",
  "| 支持换行<br>第二行说明 | 保留缩进<br>对齐清晰 |",
].join("\n");
assert.strictEqual(
  H.markdownToChatPlainText(long2ColMd),
  [
    "• 现状问题：表格点复制后压成难看的 A | B 竖线串，手机上没法读。",
    "  优化方案：按列数和文本宽度转为清晰的纯文本分段列表，彻底告别竖线拼接。",
    "• 现状问题：支持换行",
    "  第二行说明",
    "  优化方案：保留缩进",
    "    对齐清晰",
  ].join("\n"),
  "long 2-col comparison table should render as labeled segmented bullets without raw pipe header",
);

const contrast2ColMd = [
  "| 改动前 | 改动后 |",
  "| --- | --- |",
  "| 竖线拼接 | 分段列表 |",
].join("\n");
assert.strictEqual(
  H.markdownToChatPlainText(contrast2ColMd),
  "• 改动前：竖线拼接\n  改动后：分段列表",
  "contrast header 2-col comparison table keeps header labels even for short cells",
);

const short3ColMd = [
  "| 服务 | 状态 | 延迟 |",
  "| --- | --- | ---: |",
  "| API Gateway | 正常 | 18ms |",
  "| Billing | 降级 | |",
  "| 仅主项 | | |",
  "| | 正常 | 12ms |",
].join("\n");
assert.strictEqual(
  H.markdownToChatPlainText(short3ColMd),
  [
    "• API Gateway（状态：正常；延迟：18ms）",
    "• Billing（状态：降级）",
    "• 仅主项",
    "• 状态：正常；延迟：12ms",
  ].join("\n"),
  "short 3-col table should use primary col + labeled non-empty details inline",
);

const long3ColMd = [
  "| 模块 | 改动内容 | 风险与验证 |",
  "| --- | --- | --- |",
  "| " + BT + "web/app.js" + BT + " | 重写表格与围栏的纯文本格式化逻辑，按列数自适应排版。 | 需通过现有 copy-open 与非表格 Markdown 回归测试。 |",
  "| " + BT + "web/i18n.js" + BT + " | 运行 " + BT + "scripts/release.sh" + BT + " 前补齐中英文文案。 | 校验双语文案无误。 |",
].join("\n");
assert.strictEqual(
  H.markdownToChatPlainText(long3ColMd),
  [
    "• web/app.js",
    "  改动内容：重写表格与围栏的纯文本格式化逻辑，按列数自适应排版。",
    "  风险与验证：需通过现有 copy-open 与非表格 Markdown 回归测试。",
    "• web/i18n.js",
    "  改动内容：运行 scripts/release.sh 前补齐中英文文案。",
    "  风险与验证：校验双语文案无误。",
  ].join("\n"),
  "long 3+ col table should expand into indented labeled lines without bare pipes",
);

const headerOnlyTableMd = "| 维度 | 状态 | 延迟 |\n| --- | --- | --- |";
assert.strictEqual(H.markdownToChatPlainText(headerOnlyTableMd), "维度 · 状态 · 延迟", "header-only table avoids bare pipes");

const metricsFenceMd = [
  FENCE + "metrics",
  "Total Records | 1.14M | +5,398",
  "Error Rate | 0 ERROR | 18h clean",
  "P99 Latency | 42 ms | -18.4%",
  "Build Time: 4.8s",
  "- 命中率 | 98.5%",
  FENCE,
].join("\n");
assert.strictEqual(
  H.markdownToChatPlainText(metricsFenceMd),
  [
    "• Total Records：1.14M（+5,398）",
    "• Error Rate：0 ERROR（18h clean）",
    "• P99 Latency：42 ms（-18.4%）",
    "• Build Time：4.8s",
    "• 命中率：98.5%",
  ].join("\n"),
  "metrics fence formats Label | Value | Delta cleanly without raw pipes",
);
assert.strictEqual(
  H.markdownToChatPlainText("~~~metrics\nA：1\nB | 2 | ↑ 10%\n~~~"),
  "• A：1\n• B：2（↑ 10%）",
  "tilde metrics fence and Chinese colon syntax work cleanly",
);
assert.strictEqual(
  H.markdownToChatPlainText(FENCE + "metrics\njust plain text without delimiters\n" + FENCE),
  "just plain text without delimiters",
  "unparseable metrics fence falls back to raw body lines",
);

const stepsFenceMd = [
  FENCE + "steps",
  "[x] Build artifacts | " + BT + "web/app.js:120" + BT + " synced",
  "[~] Verify responsive views | ==mobile + desktop== via <kbd>⌘R</kbd>",
  "[*] Smoke test | check logs | no warnings",
  "[!] Blocked migration | waiting on schema lock",
  "[ ] Publish release | pending approval",
  "- [X] Done without note",
  FENCE,
].join("\n");
assert.strictEqual(
  H.markdownToChatPlainText(stepsFenceMd),
  [
    "✓ Build artifacts：web/app.js:120 synced",
    "• Verify responsive views：mobile + desktop via ⌘R",
    "• Smoke test：check logs · no warnings",
    "! Blocked migration：waiting on schema lock",
    "• Publish release：pending approval",
    "✓ Done without note",
  ].join("\n"),
  "steps fence formats statuses and notes cleanly without raw pipes",
);
assert.strictEqual(
  H.markdownToChatPlainText("~~~steps\nnot a step list\n~~~"),
  "not a step list",
  "unparseable steps fence falls back to raw body lines",
);

const normalCodeWithPipesMd = [
  FENCE + "bash",
  "echo a | grep b",
  "[x] raw | pipe",
  FENCE,
].join("\n");
assert.strictEqual(
  H.markdownToChatPlainText(normalCodeWithPipesMd),
  "echo a | grep b\n[x] raw | pipe",
  "normal code blocks with pipes or brackets must stay verbatim",
);

const inlineLiteralFenceMd = "使用 " + BT.repeat(4) + " " + FENCE + "metrics " + BT.repeat(4) + " 展示指标。";
assert.strictEqual(
  H.markdownToChatPlainText(inlineLiteralFenceMd),
  "使用 " + FENCE + "metrics 展示指标。",
  "inline 4-backtick literal metrics snippet must not trigger metrics fence parsing",
);
assert.ok(
  appSrc.includes("formatTableBlock") && appSrc.includes("formatMetricsFence") && appSrc.includes("formatStepsFence"),
  "web/app.js must format table/metrics/steps blocks as plain text",
);

// Copy-and-open normalizes any trailing "— Calico" signature (inline, single-newline,
// or double-newline) to a standalone "\n\n— Calico" (or "— Calico" when body is empty);
// regular [data-copy] remains raw Markdown (e.text) untouched.
assert.strictEqual(H.formatCopyOpenPlainText(""), "");
assert.strictEqual(H.formatCopyOpenPlainText("   "), "");
assert.strictEqual(H.formatCopyOpenPlainText("**已处理完成**，详见 " + BT + "v2" + BT + "。"), "已处理完成，详见 v2。\n\n— Calico");
assert.strictEqual(H.formatCopyOpenPlainText("已发给 Calico 处理"), "已发给 Calico 处理\n\n— Calico");
assert.strictEqual(H.formatCopyOpenPlainText("好的，马上看。\n\n— Calico"), "好的，马上看。\n\n— Calico");
assert.strictEqual(H.formatCopyOpenPlainText("好的，马上看。\n— Calico"), "好的，马上看。\n\n— Calico");
assert.strictEqual(H.formatCopyOpenPlainText("好的，马上看。 — Calico  "), "好的，马上看。\n\n— Calico");
assert.strictEqual(H.formatCopyOpenPlainText("确实是好事儿啊 — Calico"), "确实是好事儿啊\n\n— Calico");
assert.strictEqual(H.formatCopyOpenPlainText("确实是好事儿啊—Calico"), "确实是好事儿啊\n\n— Calico");
assert.strictEqual(H.formatCopyOpenPlainText("— Calico"), "— Calico");
assert.strictEqual(H.formatCopyOpenPlainText("  —Calico  "), "— Calico");
// A custom nickname signs instead, and either signature form is deduped.
H.setAssistantName("小可能");
assert.strictEqual(H.formatCopyOpenPlainText("好的，马上看。\n\n— Calico"), "好的，马上看。\n\n— 小可能");
assert.strictEqual(H.formatCopyOpenPlainText("好的，马上看。 —小可能"), "好的，马上看。\n\n— 小可能");
assert.strictEqual(H.formatCopyOpenPlainText("已发给 Calico 处理"), "已发给 Calico 处理\n\n— 小可能");
assert.strictEqual(H.formatCopyOpenPlainText("— 小可能"), "— 小可能");
assert.strictEqual(H.formatCopyOpenPlainText("引自 — 鲁迅"), "引自 — 鲁迅\n\n— 小可能");
// Nicknames match literally, even with "—" or Markdown inside.
H.setAssistantName("阿牧—喵");
assert.strictEqual(H.formatCopyOpenPlainText("test\n\n— 阿牧—喵"), "test\n\n— 阿牧—喵");
H.setAssistantName("**阿牧**");
assert.strictEqual(H.formatCopyOpenPlainText("test\n\n— **阿牧**"), "test\n\n— **阿牧**");
assert.strictEqual(H.formatCopyOpenPlainText("test — Calico"), "test\n\n— **阿牧**");
H.setAssistantName("Calico");
assert.ok(appSrc.includes("const plain = entry ? formatCopyOpenPlainText(entry.text) : \"\";"), "copy-open must format plain text with Calico signature via formatCopyOpenPlainText");
assert.ok(appSrc.includes("const ok = await copyText(e.text);") && appSrc.includes("flashCopyButtonOk(b, 1500)"), "regular copy button must keep raw e.text untouched and flash in-place confirmation");

// 4c) Persistent .has-copy-open visibility & CSS contract (desktop + touch + coexists with .has-claps).
assert.ok(appSrc.includes('${copyOpenTarget ? " has-copy-open" : ""}'), "initial Calico render must attach has-copy-open class");
assert.ok(appSrc.includes('${item.copyOpenUrl ? " has-copy-open" : ""}'), "in-place promotion must maintain has-copy-open class");
assert.ok(appSrc.includes("const copyOpenTarget = resolveCopyOpenTarget(e, entryById);"), "main chat Calico render must gate copy-open through resolveCopyOpenTarget");
assert.ok(allAppSrc.includes('const copyOpenTarget = m.role === "calico" ? resolveCopyOpenTarget(m, info.byId) : null;'), "thread drawer Calico render must gate copy-open through resolveCopyOpenTarget");
assert.ok(cssSrc.includes("#v-calico .say.has-copy-open .msg-acts"), "CSS must persistently show .msg-acts for has-copy-open");
assert.ok(cssSrc.includes("#v-calico .say.has-copy-open .msg-acts > .copy-open-btn"), "CSS must keep copy-open-btn visible while sibling actions stay hidden at rest");
assert.ok(cssSrc.includes("#v-calico .say.has-copy-open .msg:not(.show-time) .msg-acts > .copy-open-btn"), "touch @media (hover: none) must keep copy-open-btn persistently visible");
// Desktop .msg-acts transition gate: pure opacity/visibility only, strictly inside
// @media (hover: hover) and (prefers-reduced-motion: no-preference), frozen by .is-scrolling.
{
  const stripCss = cssSrc.replace(/\/\*[\s\S]*?\*\//g, "");
  const rules = [];
  (function walk(str, media) {
    let i = 0;
    while (i < str.length) {
      while (i < str.length && /\s/.test(str[i])) i++;
      if (i >= str.length) break;
      const brace = str.indexOf("{", i);
      const semi = str.indexOf(";", i);
      if (str[i] === "@" && semi >= 0 && (brace < 0 || semi < brace)) { i = semi + 1; continue; }
      if (brace < 0) break;
      const head = str.slice(i, brace).trim().replace(/\s+/g, " ");
      let depth = 1, j = brace + 1;
      while (j < str.length && depth > 0) { if (str[j] === "{") depth++; else if (str[j] === "}") depth--; j++; }
      const inner = str.slice(brace + 1, j - 1);
      if (head.startsWith("@media ")) walk(inner, media ? media + " & " + head : head);
      else if (head.startsWith("@supports ")) walk(inner, media);
      else if (!head.startsWith("@")) rules.push({ media, sel: head, body: inner.trim().replace(/\s+/g, " ") });
      i = j;
    }
  })(stripCss, "");
  const splitTop = (val) => {
    const out = []; let cur = "", p = 0;
    for (const ch of val) { if (ch === "(") p++; else if (ch === ")") p--; if (ch === "," && p === 0) { out.push(cur.trim()); cur = ""; } else cur += ch; }
    if (cur.trim()) out.push(cur.trim());
    return out;
  };
  let desktopFadeRules = 0;
  for (const r of rules) {
    const isMsgActsBar = r.sel.split(",").some((s) => /\.msg-acts(?::[a-z-]+(?:\([^)]*\))?)*\s*$/.test(s.trim()));
    if (!isMsgActsBar || !/\btransition\s*:/.test(r.body)) continue;
    if (r.sel.includes(".is-scrolling") || r.media.includes("hover: none")) continue;
    assert.ok(
      r.media.includes("hover: hover") && r.media.includes("prefers-reduced-motion: no-preference"),
      "desktop .msg-acts transition must be gated to hover: hover + prefers-reduced-motion: no-preference: " + r.media + " :: " + r.sel,
    );
    const props = splitTop(r.body.match(/\btransition\s*:\s*([^;]+)/)[1]).map((part) => part.split(/\s+/)[0]);
    assert.ok(props.length > 0 && props.every((p) => p === "opacity" || p === "visibility"), "desktop .msg-acts transition must only animate opacity/visibility, got " + props.join(", "));
    desktopFadeRules++;
  }
  assert.ok(desktopFadeRules >= 2, "desktop .msg-acts soft fade-in/out rules must exist");
  assert.ok(
    cssSrc.includes("#v-calico .viewer.chatbg.is-scrolling :is(.msg-acts, .msg-acts > *, .re, .re-tail) { transition: none !important; }"),
    ".is-scrolling must freeze .msg-acts transitions",
  );
}

// 4d) Explicit opt-in: show copy-and-open ONLY when entry.copy_open === true and entry.no_copy_open !== true (no frontend body guessing).
assert.ok(!appSrc.includes("bodyHtmlHasWorkerChip"), "frontend must not guess via bodyHtmlHasWorkerChip");
assert.strictEqual(
  H.resolveCopyOpenTarget({ id: "e14", role: "calico", re: { entry: "e1" }, no_copy_open: true }, parentMap),
  null,
  "Calico reply with no_copy_open=true must hide copy-open button (inherited source_url)",
);
assert.strictEqual(
  H.resolveCopyOpenTarget({ id: "e15", role: "calico", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/15", copy_open: true, no_copy_open: true }, parentMap),
  null,
  "Calico reply with both copy_open=true and no_copy_open=true must hide copy-open button",
);
assert.strictEqual(
  H.resolveCopyOpenTarget({ id: "e16", role: "calico", re: { entry: "e1" } }, parentMap),
  null,
  "reply without copy_open must hide copy-open button by default",
);
assert.strictEqual(
  H.resolveCopyOpenTarget({ id: "e17", role: "calico", re: { entry: "e1" }, no_copy_open: false }, parentMap),
  null,
  "no_copy_open=false alone must still hide copy-open button by default",
);
const finalTarget = H.resolveCopyOpenTarget({ id: "e18", role: "calico", re: { entry: "e1" }, copy_open: true }, parentMap);
assert.ok(finalTarget && finalTarget.url === "https://chat.example.com/m/1" && finalTarget.handoff === true, "reply with copy_open=true must show copy-open button");
const nonStrictOptIn = H.resolveCopyOpenTarget({ id: "e19", role: "calico", re: { entry: "e1" }, copy_open: 1 }, parentMap);
assert.strictEqual(nonStrictOptIn, null, "only strict copy_open === true enables copy-open");

// 5) Snapshot cache preserves valid http(s) + native app source metadata, copy_open/no_copy_open, and drops unsafe URLs.
const cacheCtx = { window: {}, localStorage: { getItem: () => null, setItem() {}, removeItem() {} }, location: { origin: "https://calico.example.com" }, TextEncoder, URL };
vm.runInNewContext(cacheSrc, cacheCtx);
const compacted = cacheCtx.window.__calicoCache.compactPayload({
  entries: [
    {
      id: "e1", role: "user", at: "2026-12-01T00:00:00Z", text: "hi",
      source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true,
      re: { entry: "e0", who: "你", text: "prev", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/0", source_handoff: true },
    },
    {
      id: "e2", role: "user", at: "2026-12-01T00:01:00Z", text: "bad",
      source_label: "Webhook", source_url: "javascript://%0aalert(1)", source_handoff: true,
    },
    {
      id: "e3", role: "user", at: "2026-12-01T00:02:00Z", text: "native",
      source_label: "Bridge · #app", source_url: "MyApp://client/chat/open?id=7", source_handoff: true,
      re: { entry: "e0b", who: "你", text: "prev2", source_label: "Bridge · #app", source_url: "myapp://client/chat/open?id=6" },
    },
    {
      id: "e4", role: "user", at: "2026-12-01T00:03:00Z", text: "bad-chrome",
      source_label: "Internal", source_url: "chrome://settings", source_handoff: true,
    },
    {
      id: "e5", role: "calico", at: "2026-12-01T00:04:00Z", text: "收到，正在派人排查。",
      no_copy_open: true,
      re: { entry: "e1", who: "你", text: "hi", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true },
    },
    {
      id: "e6", role: "calico", at: "2026-12-01T00:05:00Z", text: "可直接发群里的草稿。",
      copy_open: true,
      re: { entry: "e1", who: "你", text: "hi", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true },
    },
  ],
}, {});
assert.strictEqual(compacted.sup.entries[0].source_label, "Bridge · #ops");
assert.strictEqual(compacted.sup.entries[0].source_url, "https://chat.example.com/m/1");
assert.strictEqual(compacted.sup.entries[0].source_handoff, true);
assert.strictEqual(compacted.sup.entries[0].re.source_url, "https://chat.example.com/m/0");
assert.strictEqual(compacted.sup.entries[0].re.source_handoff, true);
assert.strictEqual(compacted.sup.entries[1].source_label, "Webhook");
assert.strictEqual(compacted.sup.entries[1].source_url, undefined);
assert.strictEqual(compacted.sup.entries[1].source_handoff, undefined);
assert.strictEqual(compacted.sup.entries[2].source_url, "myapp://client/chat/open?id=7");
assert.strictEqual(compacted.sup.entries[2].source_handoff, true);
assert.strictEqual(compacted.sup.entries[2].re.source_url, "myapp://client/chat/open?id=6");
assert.strictEqual(compacted.sup.entries[3].source_url, undefined);
assert.strictEqual(compacted.sup.entries[3].source_handoff, undefined);
assert.strictEqual(compacted.sup.entries[4].no_copy_open, true, "snapshot cache must preserve no_copy_open=true");
assert.strictEqual(compacted.sup.entries[5].copy_open, true, "snapshot cache must preserve copy_open=true");
assert.strictEqual(compacted.sup.entries[0].copy_open, undefined, "snapshot cache must omit falsy copy_open");
assert.strictEqual(compacted.sup.entries[0].no_copy_open, undefined, "snapshot cache must omit falsy no_copy_open");
console.log("source-badge web contract ok");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node web contract test failed: %v\n%s", err, out)
	}
}

func TestReplyNoCopyOpenCLIApiDBAndRouterDoc(t *testing.T) {
	t.Parallel()

	// 1) CLI parseReply supports --copy-open (opt-in), keeps --no-copy-open compatible, and omits both by default.
	plainBody, err := parseReply([]string{"--re", "t10", "已完成排查，结果如下。"}, nil, true)
	if err != nil {
		t.Fatalf("parseReply plain: %v", err)
	}
	if _, has := plainBody["copy_open"]; has {
		t.Fatalf("plain reply should omit copy_open: %+v", plainBody)
	}
	if _, has := plainBody["no_copy_open"]; has {
		t.Fatalf("plain reply should omit no_copy_open: %+v", plainBody)
	}
	optInBody, err := parseReply([]string{"--re", "t10", "这是可发群的草稿。", "--copy-open"}, nil, true)
	if err != nil {
		t.Fatalf("parseReply --copy-open: %v", err)
	}
	if optInBody["copy_open"] != true || optInBody["re"] != "t10" || optInBody["text"] != "这是可发群的草稿。" {
		t.Fatalf("unexpected --copy-open body: %+v", optInBody)
	}
	if _, has := optInBody["no_copy_open"]; has {
		t.Fatalf("--copy-open reply should omit no_copy_open: %+v", optInBody)
	}
	flagBody, err := parseReply([]string{"--re", "t10", "收到，已派人排查。", "--no-copy-open"}, nil, true)
	if err != nil {
		t.Fatalf("parseReply --no-copy-open: %v", err)
	}
	if flagBody["no_copy_open"] != true || flagBody["re"] != "t10" || flagBody["text"] != "收到，已派人排查。" {
		t.Fatalf("unexpected --no-copy-open body: %+v", flagBody)
	}
	bothBody, err := parseReply([]string{"--re", "t10", "同时传两 flag。", "--copy-open", "--no-copy-open"}, nil, true)
	if err != nil {
		t.Fatalf("parseReply --copy-open --no-copy-open: %v", err)
	}
	if bothBody["no_copy_open"] != true {
		t.Fatalf("expected --no-copy-open to win in CLI body: %+v", bothBody)
	}
	if _, has := bothBody["copy_open"]; has {
		t.Fatalf("expected copy_open omitted when --no-copy-open is set: %+v", bothBody)
	}

	// 2) HTTP POST /api/super/reply persists copy_open / no_copy_open through SQLite flush + reload + GET /api/super.
	sp, db, call := newPendingTestEnv(t)
	sp.bin = "calico"
	sayRec := call("POST", "/api/super/say", map[string]any{
		"text":           "帮我看下日志",
		"source_label":   "Bridge · #ops",
		"source_url":     "https://chat.example.com/m/10",
		"source_handoff": true,
	})
	if sayRec.Code != 200 {
		t.Fatalf("say status = %d: %s", sayRec.Code, sayRec.Body.String())
	}
	var sayOut struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(sayRec.Body.Bytes(), &sayOut); err != nil {
		t.Fatal(err)
	}

	recHide := call("POST", "/api/super/reply", map[string]any{
		"text":         "收到，正在派 worker 排查。",
		"re":           sayOut.Entry,
		"no_copy_open": true,
	})
	if recHide.Code != 200 {
		t.Fatalf("reply hide status = %d: %s", recHide.Code, recHide.Body.String())
	}
	recDefault := call("POST", "/api/super/reply", map[string]any{
		"text": "排查完成，worker 已确认原因如下。",
		"re":   sayOut.Entry,
	})
	if recDefault.Code != 200 {
		t.Fatalf("reply default status = %d: %s", recDefault.Code, recDefault.Body.String())
	}
	recShow := call("POST", "/api/super/reply", map[string]any{
		"text":      "可发外群的最终草稿。",
		"re":        sayOut.Entry,
		"copy_open": true,
	})
	if recShow.Code != 200 {
		t.Fatalf("reply show status = %d: %s", recShow.Code, recShow.Body.String())
	}
	recBoth := call("POST", "/api/super/reply", map[string]any{
		"text":         "同时传 copy_open 和 no_copy_open。",
		"re":           sayOut.Entry,
		"copy_open":    true,
		"no_copy_open": true,
	})
	if recBoth.Code != 200 {
		t.Fatalf("reply both status = %d: %s", recBoth.Code, recBoth.Body.String())
	}

	snapRec := call("GET", "/api/super", nil)
	if snapRec.Code != 200 {
		t.Fatalf("GET /api/super = %d", snapRec.Code)
	}
	var snap superView
	if err := json.Unmarshal(snapRec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Entries) != 5 {
		t.Fatalf("entries len = %d, want 5", len(snap.Entries))
	}
	if !snap.Entries[1].NoCopyOpen || snap.Entries[1].CopyOpen {
		t.Fatalf("expected Entries[1] NoCopyOpen=true CopyOpen=false, got %+v", snap.Entries[1])
	}
	if snap.Entries[2].NoCopyOpen || snap.Entries[2].CopyOpen {
		t.Fatalf("expected Entries[2] default NoCopyOpen=false CopyOpen=false, got %+v", snap.Entries[2])
	}
	if snap.Entries[3].NoCopyOpen || !snap.Entries[3].CopyOpen {
		t.Fatalf("expected Entries[3] opt-in NoCopyOpen=false CopyOpen=true, got %+v", snap.Entries[3])
	}
	if !snap.Entries[4].NoCopyOpen || snap.Entries[4].CopyOpen {
		t.Fatalf("expected Entries[4] both-flags NoCopyOpen=true CopyOpen=false, got %+v", snap.Entries[4])
	}

	sp.flush()
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Entries) != 5 ||
		!reloaded.Entries[1].NoCopyOpen || reloaded.Entries[1].CopyOpen ||
		reloaded.Entries[2].NoCopyOpen || reloaded.Entries[2].CopyOpen ||
		reloaded.Entries[3].NoCopyOpen || !reloaded.Entries[3].CopyOpen ||
		!reloaded.Entries[4].NoCopyOpen || reloaded.Entries[4].CopyOpen {
		t.Fatalf("reloaded entries lost copy_open/no_copy_open fidelity: %+v", reloaded.Entries)
	}
}

func TestWebCopyOpenExplicitNoCopyOpenRuntime(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
assert.ok(!appSrc.includes("bodyHtmlHasWorkerChip"), "web/app.js must not contain bodyHtmlHasWorkerChip heuristic");

const noop = () => {};
const stubEl = () => ({
  hidden: false, className: "", dataset: {}, style: { setProperty: noop },
  classList: { add: noop, remove: noop, toggle: noop, contains: () => false },
  setAttribute: noop, getAttribute: () => "", addEventListener: noop, removeEventListener: noop,
  querySelector: () => stubEl(), querySelectorAll: () => [], append: noop, after: noop,
  closest: () => null, contains: () => false,
  getBoundingClientRect: () => ({ top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 }),
  focus: noop, scrollIntoView: noop, options: [], selectedOptions: [], children: [],
});
const doc = {
  documentElement: stubEl(), body: stubEl(), hidden: false,
  createElement: () => stubEl(), getElementById: () => stubEl(),
  querySelector: () => stubEl(), querySelectorAll: () => [],
  addEventListener: noop, hasFocus: () => false,
};
const ctx = {
  console: { log: noop, info: noop, warn: noop, error: noop },
  document: doc, window: null,
  location: { hash: "", search: "", pathname: "/", origin: "http://127.0.0.1", hostname: "127.0.0.1" },
  history: { state: {}, replaceState: noop, back: noop },
  navigator: { userAgent: "NodeTest" },
  localStorage: { getItem: () => null, setItem: noop },
  matchMedia: () => ({ matches: false, addEventListener: noop }),
  MutationObserver: class { observe() {} },
  EventSource: class { addEventListener() {} close() {} },
  CSS: { escape: (s) => String(s) },
  URL, URLSearchParams, performance: { now: () => 0 },
  requestAnimationFrame: () => 0, setTimeout: () => 0, clearTimeout: noop,
  setInterval: () => 0, clearInterval: noop,
  addEventListener: noop, removeEventListener: noop, dispatchEvent: noop,
  Event, HTMLDialogElement: { prototype: {} },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  innerWidth: 1440, innerHeight: 900,
  fetch: () => Promise.resolve({ ok: true, json: () => Promise.resolve({}) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "expected boot() tail in web/app.js");
const hook = "  window.__copyOpenExplicitTest = { renderCalicoBody, resolveCopyOpenTarget, resolveEntrySourceTarget, setSup: (s) => { sup = s; }, setState: (s) => { state = s; } };\n})();";
vm.runInNewContext(appSrc.replace(marker, hook), ctx, { filename: "web/app.js" });
const T = ctx.__copyOpenExplicitTest;

const inbound = {
  id: "e1",
  role: "user",
  source_label: "Bridge · #ops",
  source_url: "https://chat.example.com/m/1",
  source_handoff: true,
  text: "帮我查一下这个线上问题",
};
const byId = new Map([["e1", inbound]]);
T.setState({ agents: [], shells: [], machines: [] });
T.setSup({
  workers: [
    { name: "fix-alpha", status: "working", pane_id: "w2:p1", ended: false },
    { name: "done-beta", status: "done", pane_id: "", ended: true },
  ],
  entries: [inbound],
});

// 1) Explicit --no-copy-open progress receipt hides copy-and-open.
const progressOptOut = {
  id: "e2",
  role: "calico",
  re: { entry: "e1" },
  no_copy_open: true,
  text: "已派 ` + "`fix-alpha`" + ` 排查，有进展第一时间回报。",
};
assert.ok(T.resolveEntrySourceTarget(progressOptOut, byId), "raw source target still resolves");
assert.strictEqual(T.resolveCopyOpenTarget(progressOptOut, byId), null, "explicit no_copy_open=true must hide copy-open");

// 2) Final deliverable mentioning a worker name (renders a worker chip!) WITHOUT copy_open MUST hide copy-and-open by default.
const finalMentioningWorker = {
  id: "e3",
  role: "calico",
  re: { entry: "e1" },
  text: "[done-beta](#w59) 已跑完排查：根因是缓存未刷新，现已修复。",
};
const finalHtml = T.renderCalicoBody(finalMentioningWorker.text);
assert.ok(finalHtml.includes('<a class="worker-link has-code-link" href="#w59" data-ref="w59"'), "explicit worker link renders a worker chip: " + finalHtml);
assert.strictEqual(T.resolveCopyOpenTarget(finalMentioningWorker, byId), null, "reply without explicit copy_open=true must hide copy-open button");

// 3) Explicit copy_open=true enables copy-and-open; legacy no_copy_open=true always overrides it.
const explicitOptIn = { id: "e4", role: "calico", re: { entry: "e1" }, copy_open: true, text: "ready" };
const target = T.resolveCopyOpenTarget(explicitOptIn, byId);
assert.ok(target && target.url === "https://chat.example.com/m/1" && target.handoff === true, "explicit copy_open=true must show copy-open button");
const overridden = { id: "e5", role: "calico", re: { entry: "e1" }, copy_open: true, no_copy_open: true, text: "ready" };
assert.strictEqual(T.resolveCopyOpenTarget(overridden, byId), null, "no_copy_open=true must override copy_open=true");
const nonStrict = { id: "e6", role: "calico", re: { entry: "e1" }, copy_open: 1, text: "ready" };
assert.strictEqual(T.resolveCopyOpenTarget(nonStrict, byId), null, "only strict copy_open === true enables copy-open");
console.log("copy-open explicit opt-in runtime ok");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node copy-open explicit runtime test failed: %v\n%s", err, out)
	}
}

func deliverRouterTurnForTest(sp *Super, trigIDs ...string) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, id := range trigIDs {
		if tr := sp.findTriggerLocked(id); tr != nil {
			tr.Status = "delivered"
			tr.Targets = nil
		}
	}
	sp.routerTurnTriggers = append([]string(nil), trigIDs...)
}

func TestReplyAutoAttachExternalSource(t *testing.T) {
	t.Parallel()

	// 1) Auto-attach on unquoted chat:main reply (including across an intervening
	//    event entry), native custom app scheme, --no-copy-open preservation, and
	//    SQLite reload fidelity.
	sp, db, call := newPendingTestEnv(t)
	say1Rec := call("POST", "/api/super/say", map[string]any{
		"text":           "Can you draft a short reply for the release channel?",
		"source_label":   "Bridge · #ops",
		"source_url":     "https://chat.example.com/channels/ops/msg/901",
		"source_handoff": true,
	})
	if say1Rec.Code != 200 {
		t.Fatalf("say1 status=%d: %s", say1Rec.Code, say1Rec.Body.String())
	}
	var say1 struct {
		Entry   string `json:"entry"`
		Trigger string `json:"trigger"`
	}
	if err := json.Unmarshal(say1Rec.Body.Bytes(), &say1); err != nil {
		t.Fatal(err)
	}
	deliverRouterTurnForTest(sp, say1.Trigger)

	// Simulate an intervening timeline event (e.g. worker spawn) between user msg and reply.
	sp.mu.Lock()
	sp.addEntryLocked("event", mainThread, "spawned worker-check", "worker-check", "spawn")
	sp.mu.Unlock()

	// Progress receipt without --re and with --no-copy-open: keeps NoCopyOpen=true.
	receiptRec := call("POST", "/api/super/reply", map[string]any{
		"text":         "Got it, checking logs now.",
		"no_copy_open": true,
	})
	if receiptRec.Code != 200 {
		t.Fatalf("receipt status=%d: %s", receiptRec.Code, receiptRec.Body.String())
	}

	// Final reply without --re: auto-links to say1 with full source metadata and NoCopyOpen=false.
	finalRec := call("POST", "/api/super/reply", map[string]any{
		"text": "Checked: canary p99 is back to normal and safe to proceed.",
	})
	if finalRec.Code != 200 {
		t.Fatalf("final status=%d: %s", finalRec.Code, finalRec.Body.String())
	}

	// Reply with its own explicit source_url must not fabricate Re pointing at say1.
	ownSrcRec := call("POST", "/api/super/reply", map[string]any{
		"text":         "Posted summary to issue tracker.",
		"source_label": "Tracker · #42",
		"source_url":   "https://tracker.example.com/issues/42",
	})
	if ownSrcRec.Code != 200 {
		t.Fatalf("ownSrc status=%d: %s", ownSrcRec.Code, ownSrcRec.Body.String())
	}

	// Reply in a non-main thread must not inherit chat:main's external source.
	otherThreadEntry, _ := sp.ReplyWithSource("peer:p1:topic1", "Off-thread reply", "", nil, false, nil, SourceMeta{})
	if otherThreadEntry.Re != nil {
		t.Fatalf("non-main thread reply unexpectedly auto-attached Re: %+v", otherThreadEntry.Re)
	}

	snapRec := call("GET", "/api/super", nil)
	if snapRec.Code != 200 {
		t.Fatalf("GET /api/super = %d", snapRec.Code)
	}
	var snap superView
	if err := json.Unmarshal(snapRec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Entries) != 6 {
		t.Fatalf("entries len=%d, want 6", len(snap.Entries))
	}
	receipt := snap.Entries[2]
	final := snap.Entries[3]
	ownSrc := snap.Entries[4]
	otherThreadSnap := snap.Entries[5]
	if otherThreadSnap.ID != otherThreadEntry.ID || otherThreadSnap.Re != nil {
		t.Fatalf("other-thread entry mismatch: %+v", otherThreadSnap)
	}
	if receipt.Re == nil || receipt.Re.Entry != say1.Entry || receipt.Re.SourceURL != "https://chat.example.com/channels/ops/msg/901" || !receipt.NoCopyOpen {
		t.Fatalf("receipt mismatch: re=%+v no_copy_open=%v", receipt.Re, receipt.NoCopyOpen)
	}
	if final.Re == nil || final.Re.Entry != say1.Entry || final.Re.Who != "你" ||
		final.Re.SourceLabel != "Bridge · #ops" ||
		final.Re.SourceURL != "https://chat.example.com/channels/ops/msg/901" ||
		!final.Re.SourceHandoff || final.NoCopyOpen {
		t.Fatalf("final reply auto-re mismatch: re=%+v no_copy_open=%v", final.Re, final.NoCopyOpen)
	}
	if ownSrc.Re != nil || ownSrc.SourceURL != "https://tracker.example.com/issues/42" {
		t.Fatalf("reply with own source_url should not auto-attach Re: %+v", ownSrc)
	}

	sp.flush()
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	var relFinal *Entry
	for _, e := range reloaded.Entries {
		if e.ID == final.ID {
			relFinal = e
			break
		}
	}
	if relFinal == nil || relFinal.Re == nil || relFinal.Re.Entry != say1.Entry || relFinal.Re.SourceURL != "https://chat.example.com/channels/ops/msg/901" || !relFinal.Re.SourceHandoff {
		t.Fatalf("reloaded final reply lost auto-attached source Re: %+v", relFinal)
	}

	// 2) Explicit --re is NEVER overwritten (earlier plain user message, worker trigger, or unknown ID).
	sp2, _, call2 := newPendingTestEnv(t)
	plainRec := call2("POST", "/api/super/say", map[string]any{"text": "Earlier local web question"})
	var plainOut struct {
		Entry string `json:"entry"`
	}
	_ = json.Unmarshal(plainRec.Body.Bytes(), &plainOut)

	extRec := call2("POST", "/api/super/say", map[string]any{
		"text":           "Latest external message",
		"source_label":   "Bridge · #release",
		"source_url":     "MyApp://client/chat/open?room=release&msg=7",
		"source_handoff": true,
	})
	var extOut struct {
		Entry   string `json:"entry"`
		Trigger string `json:"trigger"`
	}
	_ = json.Unmarshal(extRec.Body.Bytes(), &extOut)
	deliverRouterTurnForTest(sp2, extOut.Trigger)

	// Explicit --re pointing to earlier plain user entry keeps that target (no external URL).
	rePlain, _ := sp2.ReplyWithSource(mainThread, "Answering your earlier web question.", plainOut.Entry, nil, false, nil, SourceMeta{})
	if rePlain.Re == nil || rePlain.Re.Entry != plainOut.Entry || rePlain.Re.SourceURL != "" {
		t.Fatalf("explicit --re to plain entry was overwritten: %+v", rePlain.Re)
	}

	// Explicit --re pointing to a worker trigger keeps the worker quote.
	sp2.mu.Lock()
	sp2.st.Workers["worker-a"] = &Worker{Name: "worker-a", Thread: mainThread, Task: "run audit", CreatedAt: time.Now()}
	wTrig := sp2.ingestLocked("worker", mainThread, "worker-a", "report from worker-a:\nall green", "", "", "worker-a")
	sp2.mu.Unlock()
	reWorker, _ := sp2.ReplyWithSource(mainThread, "worker-a finished cleanly.", wTrig.ID, nil, false, nil, SourceMeta{})
	if reWorker.Re == nil || reWorker.Re.Worker != "worker-a" || reWorker.Re.SourceURL != "" {
		t.Fatalf("explicit --re to worker trigger was overwritten: %+v", reWorker.Re)
	}

	// Explicit unknown --re keeps Re==nil and returns soft warning instead of hijacking to extOut.
	reBogus, warn := sp2.ReplyWithSource(mainThread, "Unknown ref reply.", "e999999", nil, false, nil, SourceMeta{})
	if reBogus.Re != nil || !strings.Contains(warn, "e999999") {
		t.Fatalf("explicit unknown --re should not auto-attach: re=%+v warn=%q", reBogus.Re, warn)
	}

	// Unquoted reply after native-scheme extOut (with queued worker report spawned after extOut) auto-attaches normalized myapp:// URL.
	reNative, _ := sp2.ReplyWithSource(mainThread, "Ready to paste back to release chat.", "", nil, false, nil, SourceMeta{})
	if reNative.Re == nil || reNative.Re.Entry != extOut.Entry || reNative.Re.SourceURL != "myapp://client/chat/open?room=release&msg=7" || !reNative.Re.SourceHandoff {
		t.Fatalf("expected auto-attached native app source_url, got %+v", reNative.Re)
	}

	// 3) Latest human message non-external (newer plain message after older external message,
	//    or unsafe stripped URL, or in-place reply) MUST NOT auto-attach even when delivered.
	sp3, _, call3 := newPendingTestEnv(t)
	_ = call3("POST", "/api/super/say", map[string]any{
		"text":         "Older external message",
		"source_label": "Bridge · #ops",
		"source_url":   "https://chat.example.com/m/old",
	})
	plainNewRec := call3("POST", "/api/super/say", map[string]any{
		"text": "Newer direct web message without source_url",
	})
	var plainNewOut struct {
		Trigger string `json:"trigger"`
	}
	_ = json.Unmarshal(plainNewRec.Body.Bytes(), &plainNewOut)
	deliverRouterTurnForTest(sp3, plainNewOut.Trigger)
	afterPlain, _ := sp3.ReplyWithSource(mainThread, "Direct web answer.", "", nil, false, nil, SourceMeta{})
	if afterPlain.Re != nil {
		t.Fatalf("must not skip newer plain user message to attach older external source: %+v", afterPlain.Re)
	}

	// Unsafe source_url stripped on ingest -> must not auto-attach.
	unsafeRec := call3("POST", "/api/super/say", map[string]any{
		"text":         "Unsafe external link",
		"source_label": "Webhook · Bad",
		"source_url":   "javascript:alert(1)",
	})
	var unsafeOut struct {
		Trigger string `json:"trigger"`
	}
	_ = json.Unmarshal(unsafeRec.Body.Bytes(), &unsafeOut)
	deliverRouterTurnForTest(sp3, unsafeOut.Trigger)
	afterUnsafe, _ := sp3.ReplyWithSource(mainThread, "Answer after unsafe link.", "", nil, false, nil, SourceMeta{})
	if afterUnsafe.Re != nil {
		t.Fatalf("must not auto-attach stripped unsafe source_url: %+v", afterUnsafe.Re)
	}

	// Latest human message with in_place=true -> must not auto-attach.
	sp3.mu.Lock()
	inPlaceUser := sp3.addEntryLocked("user", mainThread, "In-place note", "", "")
	inPlaceUser.InPlace = true
	inPlaceUser.SourceLabel = "Bridge · #ops"
	inPlaceUser.SourceURL = "https://chat.example.com/m/inplace"
	inPlaceTrig := sp3.ingestLocked("chat", mainThread, "you", inPlaceUser.Text, "", "", inPlaceUser.ID)
	sp3.mu.Unlock()
	deliverRouterTurnForTest(sp3, inPlaceTrig.ID)
	afterInPlace, _ := sp3.ReplyWithSource(mainThread, "Answer after in-place entry.", "", nil, false, nil, SourceMeta{})
	if afterInPlace.Re != nil {
		t.Fatalf("must not auto-attach in_place user entry: %+v", afterInPlace.Re)
	}
}

func TestReplyAutoAttachExternalSourceGuardrails(t *testing.T) {
	t.Parallel()

	newExternalEnv := func(t *testing.T) (*Super, string, string) {
		t.Helper()
		sp, _, call := newPendingTestEnv(t)
		rec := call("POST", "/api/super/say", map[string]any{
			"text":           "External request needing a reply",
			"source_label":   "Bridge · #support",
			"source_url":     "https://chat.example.com/m/500",
			"source_handoff": true,
		})
		if rec.Code != 200 {
			t.Fatalf("say status=%d: %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Entry   string `json:"entry"`
			Trigger string `json:"trigger"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		deliverRouterTurnForTest(sp, out.Trigger)
		return sp, out.Entry, out.Trigger
	}

	// 1) Stale external message beyond autoSourceReMaxAge must NOT auto-attach.
	spStale, extID, _ := newExternalEnv(t)
	spStale.mu.Lock()
	spStale.findEntryLocked(extID).At = time.Now().Add(-(autoSourceReMaxAge + 5*time.Minute))
	spStale.mu.Unlock()
	if e, _ := spStale.ReplyWithSource(mainThread, "Later unprompted update.", "", nil, false, nil, SourceMeta{}); e.Re != nil {
		t.Fatalf("stale external message must not auto-attach: %+v", e.Re)
	}

	// 2) Delivered router timer trigger after external message blocks auto-attach,
	//    while queued (undelivered) timer, worker-targeted timer, and silent
	//    ROUTER.md reload triggers do NOT falsely block it.
	spTimer, extID, _ := newExternalEnv(t)
	spTimer.mu.Lock()
	spTimer.st.Timers = append(spTimer.st.Timers, &Timer{ID: "tm-worker", Target: "bg-w", Thread: mainThread})
	workerTmTrig := spTimer.ingestLocked("timer", mainThread, "tm-worker", "ping worker", "", "bg-w", "tm-worker")
	workerTmTrig.Status = "delivered"
	workerTmTrig.Targets = nil
	queuedTmTrig := spTimer.ingestLocked("timer", mainThread, "tm-queued", "daily check", "", "", "tm-queued")
	_ = queuedTmTrig // stays queued
	reloadTrig := spTimer.ingestLocked("system", mainThread, routerName, "ROUTER.md changed", "", "", "")
	reloadTrig.Status = "delivered"
	spTimer.mu.Unlock()
	if e, _ := spTimer.ReplyWithSource(mainThread, "Still answering the human.", "", nil, false, nil, SourceMeta{}); e.Re == nil || e.Re.Entry != extID {
		t.Fatalf("non-conflicting triggers should not block auto-attach, got %+v", e.Re)
	}
	spTimer.mu.Lock()
	queuedTmTrig.Status = "delivered"
	queuedTmTrig.Targets = nil
	spTimer.mu.Unlock()
	if e, _ := spTimer.ReplyWithSource(mainThread, "Scheduled timer summary.", "", nil, false, nil, SourceMeta{}); e.Re != nil {
		t.Fatalf("delivered router timer trigger must block auto-attach: %+v", e.Re)
	}

	// 3) Delivered routine briefing, webhook, and peer triggers block auto-attach.
	for _, tc := range []struct {
		name   string
		source string
		thread string
		from   string
	}{
		{"routine", "system", mainThread, "routine:morning"},
		{"webhook", "webhook:github", mainThread, "octocat"},
		{"peer", "peer:pal1", "peer:pal1:sync", "pal1"},
	} {
		spC, _, _ := newExternalEnv(t)
		spC.mu.Lock()
		tr := spC.ingestLocked(tc.source, tc.thread, tc.from, "non-human event", "", "", tc.from)
		tr.Status = "delivered"
		tr.Targets = nil
		spC.mu.Unlock()
		if e, _ := spC.ReplyWithSource(mainThread, "Non-human reply.", "", nil, false, nil, SourceMeta{}); e.Re != nil {
			t.Fatalf("%s delivered trigger must block auto-attach: %+v", tc.name, e.Re)
		}
	}

	// 4) Delivered worker trigger: pre-existing worker blocks; worker spawned AFTER
	//    the external message and completing within the same external turn still allows
	//    auto-attach, while a worker-only turn (without the external chat trigger) blocks.
	spWorker, extID, extTrig := newExternalEnv(t)
	spWorker.mu.Lock()
	extAt := spWorker.findEntryLocked(extID).At
	spWorker.st.Workers["after-w"] = &Worker{Name: "after-w", Thread: mainThread, CreatedBy: routerName, OriginEntry: extID, CreatedAt: time.Now()}
	afterTr := spWorker.ingestLocked("worker", mainThread, "after-w", "report from after-w:\ndone", "", "", "after-w")
	spWorker.mu.Unlock()
	deliverRouterTurnForTest(spWorker, extTrig, afterTr.ID)
	if e, _ := spWorker.ReplyWithSource(mainThread, "Draft ready from after-w.", "", nil, false, nil, SourceMeta{}); e.Re == nil || e.Re.Entry != extID {
		t.Fatalf("worker spawned for external message in same turn should allow auto-attach, got %+v", e.Re)
	}
	deliverRouterTurnForTest(spWorker, afterTr.ID)
	spWorker.mu.Lock()
	extAutoOnWorkerOnly := spWorker.autoExternalSourceQuoteLocked(time.Now(), "")
	spWorker.mu.Unlock()
	if extAutoOnWorkerOnly != nil {
		t.Fatalf("autoExternalSourceQuoteLocked must not fire on worker-only turn without external chat trigger: %+v", extAutoOnWorkerOnly)
	}
	// Single-worker turn for after-w traces its own OriginEntry (extID), whereas
	// an unrelated worker without OriginEntry never steals extID or its SourceURL.
	if e, _ := spWorker.ReplyWithSource(mainThread, "Later worker-only turn without --re.", "", nil, false, nil, SourceMeta{}); e.Re == nil || e.Re.Entry != extID {
		t.Fatalf("worker-only turn for after-w should trace its own OriginEntry %s, got %+v", extID, e.Re)
	}
	spWorker.mu.Lock()
	spWorker.st.Workers["other-w"] = &Worker{Name: "other-w", Label: "后台巡检", Thread: mainThread, CreatedAt: extAt.Add(-time.Minute)}
	otherTr := spWorker.ingestLocked("worker", mainThread, "other-w", "report from other-w:\ndone", "", "", "other-w")
	spWorker.mu.Unlock()
	deliverRouterTurnForTest(spWorker, otherTr.ID)
	if e, _ := spWorker.ReplyWithSource(mainThread, "Unrelated worker-only turn without --re.", "", nil, false, nil, SourceMeta{}); e.Re == nil || e.Re.Entry != "" || e.Re.SourceURL != "" || e.Re.Worker != "other-w" {
		t.Fatalf("unrelated worker-only turn must record worker label without stealing extID/SourceURL: %+v", e.Re)
	}

	spOldWorker, extID, extTrig := newExternalEnv(t)
	spOldWorker.mu.Lock()
	oldExtAt := spOldWorker.findEntryLocked(extID).At
	spOldWorker.st.Workers["old-w"] = &Worker{Name: "old-w", Thread: mainThread, CreatedAt: oldExtAt.Add(-10 * time.Minute)}
	oldTr := spOldWorker.ingestLocked("worker", mainThread, "old-w", "report from old-w:\ndone", "", "", "old-w")
	spOldWorker.mu.Unlock()
	deliverRouterTurnForTest(spOldWorker, extTrig, oldTr.ID)
	if e, _ := spOldWorker.ReplyWithSource(mainThread, "Unrelated old-w finished.", "", nil, false, nil, SourceMeta{}); e.Re != nil {
		t.Fatalf("pre-existing worker report must block auto-attach: %+v", e.Re)
	}

	// 5) Silent --opt pick on an unrelated earlier card blocks auto-attach, while a
	//    silent --opt pick on a clarifying card that quoted extID still allows it.
	spPick, _, callPick := newPendingTestEnv(t)
	earlierCard, _ := spPick.ReplyWithSource(mainThread, "Earlier unrelated decision?", "", []string{"Approve", "Skip"}, false, nil, SourceMeta{})
	sayExt := callPick("POST", "/api/super/say", map[string]any{
		"text":         "External question needing tone choice",
		"source_label": "Bridge · #ops",
		"source_url":   "https://chat.example.com/m/601",
	})
	var sayExtOut struct {
		Entry   string `json:"entry"`
		Trigger string `json:"trigger"`
	}
	_ = json.Unmarshal(sayExt.Body.Bytes(), &sayExtOut)
	deliverRouterTurnForTest(spPick, sayExtOut.Trigger)

	// Clarifying --opt card replying to sayExt -> picking an option on it keeps auto-attach.
	clarifyCard, _ := spPick.ReplyWithSource(mainThread, "Should the reply be concise or detailed?", "", []string{"Concise", "Detailed"}, false, nil, SourceMeta{})
	if clarifyCard.Re == nil || clarifyCard.Re.Entry != sayExtOut.Entry {
		t.Fatalf("clarifying card should auto-link to sayExt: %+v", clarifyCard.Re)
	}
	pickClarify := callPick("POST", "/api/super/say", map[string]any{
		"text": "Concise",
		"re":   clarifyCard.ID,
		"pick": true,
	})
	if pickClarify.Code != 200 {
		t.Fatalf("pickClarify status=%d: %s", pickClarify.Code, pickClarify.Body.String())
	}
	var pickClarifyOut struct {
		Trigger string `json:"trigger"`
	}
	_ = json.Unmarshal(pickClarify.Body.Bytes(), &pickClarifyOut)
	deliverRouterTurnForTest(spPick, pickClarifyOut.Trigger)
	afterClarify, _ := spPick.ReplyWithSource(mainThread, "Concise final answer ready to paste.", "", nil, false, nil, SourceMeta{})
	if afterClarify.Re == nil || afterClarify.Re.Entry != sayExtOut.Entry {
		t.Fatalf("reply after picking clarifying option on ext chain should auto-attach, got %+v", afterClarify.Re)
	}

	// Now pick an option on the UNRELATED earlierCard -> must block auto-attach!
	pickUnrelated := callPick("POST", "/api/super/say", map[string]any{
		"text": "Approve",
		"re":   earlierCard.ID,
		"pick": true,
	})
	if pickUnrelated.Code != 200 {
		t.Fatalf("pickUnrelated status=%d: %s", pickUnrelated.Code, pickUnrelated.Body.String())
	}
	var pickUnrelatedOut struct {
		Trigger string `json:"trigger"`
	}
	_ = json.Unmarshal(pickUnrelated.Body.Bytes(), &pickUnrelatedOut)
	deliverRouterTurnForTest(spPick, pickUnrelatedOut.Trigger)
	afterUnrelated, _ := spPick.ReplyWithSource(mainThread, "Approved earlier unrelated task.", "", nil, false, nil, SourceMeta{})
	if afterUnrelated.Re != nil {
		t.Fatalf("silent pick on unrelated earlier card must block auto-attach: %+v", afterUnrelated.Re)
	}
}

func TestReplyAutoAttachExternalSourceRaceAndTopicGuards(t *testing.T) {
	t.Parallel()

	// 1) Real-world race: Worker completion turn is in flight (`routerTurnTriggers` holds
	//    only the worker report trigger), and seconds before `calico reply --topic "..."`
	//    runs without `--re`, a new external Feishu group message arrives (queued / not
	//    yet delivered to the active router turn).
	//    Must NOT attach the Feishu message as `re`, must NOT leak its source_url, and
	//    must NOT pollute the Feishu message's Topic.
	t.Run("worker report turn never steals concurrently queued external message or pollutes its topic", func(t *testing.T) {
		t.Parallel()
		sp, _, call := newPendingTestEnv(t)

		// Establish an earlier Web UI topic and a worker belonging to it.
		webSay := call("POST", "/api/super/say", map[string]any{"text": "帮我跑完发版前的全量回归检查"})
		if webSay.Code != 200 {
			t.Fatalf("webSay status=%d: %s", webSay.Code, webSay.Body.String())
		}
		var webOut struct {
			Entry   string `json:"entry"`
			Trigger string `json:"trigger"`
		}
		_ = json.Unmarshal(webSay.Body.Bytes(), &webOut)
		deliverRouterTurnForTest(sp, webOut.Trigger)
		_, _ = sp.ReplyWithTopic(mainThread, "收到，已派 wk-release 跑全量回归。", webOut.Entry, nil, false, nil, SourceMeta{}, false, "版本发版回归")

		sp.mu.Lock()
		sp.st.Workers["wk-release"] = &Worker{
			Name:        "wk-release",
			Thread:      mainThread,
			Kind:        "claude",
			CreatedBy:   routerName,
			CreatedAt:   time.Now().Add(-10 * time.Minute),
			OriginEntry: webOut.Entry,
			Topic:       "版本发版回归",
		}
		sp.mu.Unlock()

		// Worker reports completion and Router begins its report turn.
		if err := sp.Report("wk-release", "全部 42 个测试包全绿，可以继续合入。"); err != nil {
			t.Fatalf("Report(wk-release): %v", err)
		}
		sp.mu.Lock()
		reportTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
		sp.mu.Unlock()
		deliverRouterTurnForTest(sp, reportTrig.ID)

		// Concurrent external Feishu group message arrives into chat:main BEFORE reply executes,
		// still queued (NOT delivered into routerTurnTriggers).
		feishuSay := call("POST", "/api/super/say", map[string]any{
			"text":              "@Calico 顺便帮我看下这个群里的文档权限报错",
			"source_label":      "Feishu · #ops-alerts",
			"source_url":        "https://chat.example.com/c/oc_ops_alerts/m/om_race_1",
			"source_handoff":    true,
			"source_channel":    "feishu",
			"source_chat_id":    "oc_ops_alerts",
			"source_message_id": "om_race_1",
		})
		if feishuSay.Code != 200 {
			t.Fatalf("feishuSay status=%d: %s", feishuSay.Code, feishuSay.Body.String())
		}
		var feishuOut struct {
			Entry   string `json:"entry"`
			Trigger string `json:"trigger"`
		}
		_ = json.Unmarshal(feishuSay.Body.Bytes(), &feishuOut)

		// Router finishes reporting the worker result with --topic and omitted --re.
		// Provenance traces wk-release's own OriginEntry (webOut.Entry) and must
		// never steal the concurrently queued external Feishu message.
		rep, _ := sp.ReplyWithTopic(mainThread, "wk-release 回归全绿，可以合入。", "", nil, false, nil, SourceMeta{}, false, "版本发版回归")
		if rep.Re == nil || rep.Re.Entry != webOut.Entry || rep.Re.SourceURL != "" {
			t.Fatalf("worker report should trace its own OriginEntry %s without stealing external source: %+v", webOut.Entry, rep.Re)
		}
		if rep.SourceURL != "" {
			t.Fatalf("worker report unexpectedly carried SourceURL %q", rep.SourceURL)
		}
		if rep.Topic != "版本发版回归" {
			t.Fatalf("worker report Topic = %q, want 版本发版回归", rep.Topic)
		}
		for _, oid := range rep.feishuOriginChain {
			if oid == feishuOut.Entry {
				t.Fatalf("worker report feishuOriginChain leaked queued Feishu entry %s: %v", feishuOut.Entry, rep.feishuOriginChain)
			}
		}

		sp.mu.Lock()
		feishuEnt := sp.findEntryLocked(feishuOut.Entry)
		sp.mu.Unlock()
		if feishuEnt == nil {
			t.Fatalf("missing Feishu entry %s", feishuOut.Entry)
		}
		if feishuEnt.Topic != "" {
			t.Fatalf("queued Feishu entry Topic was polluted with %q, want empty", feishuEnt.Topic)
		}

		// Also verify cold/empty routerTurnTriggers (e.g. post-restart before delivery)
		// never steals the queued Feishu message or pollutes its Topic either.
		sp.mu.Lock()
		sp.routerTurnTriggers = nil
		sp.mu.Unlock()
		coldRep, _ := sp.ReplyWithTopic(mainThread, "补记一条版本回归结论。", "", nil, false, nil, SourceMeta{}, false, "版本发版回归")
		if coldRep.Re != nil || coldRep.SourceURL != "" {
			t.Fatalf("cold-turn reply stole queued external message: re=%+v url=%q", coldRep.Re, coldRep.SourceURL)
		}
		sp.mu.Lock()
		feishuAfterCold := sp.findEntryLocked(feishuOut.Entry)
		sp.mu.Unlock()
		if feishuAfterCold.Topic != "" {
			t.Fatalf("cold-turn reply polluted queued Feishu entry Topic = %q, want empty", feishuAfterCold.Topic)
		}
	})

	// 2) Same-batch mixed turn: worker report arrived BEFORE the new Feishu message, and
	//    BOTH triggers are batched into routerTurnTriggers together (`[reportTrig, feishuTrig]`).
	//    Unquoted reply reporting the worker's existing topic (or even without --topic)
	//    must NOT attach the Feishu message or backbind the worker's topic onto it.
	t.Run("mixed batch with worker report and new external message never cross-binds", func(t *testing.T) {
		t.Parallel()
		sp, _, call := newPendingTestEnv(t)

		sp.mu.Lock()
		oldEnt := sp.addEntryLocked("calico", mainThread, "已派 wk-audit 核对对账表。", "", "")
		oldEnt.Topic = "数据对账巡检"
		sp.st.Workers["wk-audit"] = &Worker{
			Name:      "wk-audit",
			Thread:    mainThread,
			Kind:      "claude",
			CreatedBy: routerName,
			CreatedAt: time.Now().Add(-15 * time.Minute),
			Topic:     "数据对账巡检",
		}
		sp.mu.Unlock()

		if err := sp.Report("wk-audit", "对账完成，零差异。"); err != nil {
			t.Fatalf("Report(wk-audit): %v", err)
		}
		sp.mu.Lock()
		reportTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
		sp.mu.Unlock()

		feishuSay := call("POST", "/api/super/say", map[string]any{
			"text":           "请问下周例会改到几点？",
			"source_label":   "Feishu · #team-sync",
			"source_url":     "https://chat.example.com/c/oc_team_sync/m/om_batch_2",
			"source_handoff": true,
		})
		if feishuSay.Code != 200 {
			t.Fatalf("feishuSay status=%d: %s", feishuSay.Code, feishuSay.Body.String())
		}
		var feishuOut struct {
			Entry   string `json:"entry"`
			Trigger string `json:"trigger"`
		}
		_ = json.Unmarshal(feishuSay.Body.Bytes(), &feishuOut)

		// Both triggers delivered in the same router batch (worker trigger precedes chat trigger!).
		deliverRouterTurnForTest(sp, reportTrig.ID, feishuOut.Trigger)

		repTopic, _ := sp.ReplyWithTopic(mainThread, "wk-audit 对账完成，零差异。", "", nil, false, nil, SourceMeta{}, false, "数据对账巡检")
		if repTopic.Re != nil || repTopic.SourceURL != "" {
			t.Fatalf("mixed-batch worker topic reply cross-bound external message: re=%+v url=%q", repTopic.Re, repTopic.SourceURL)
		}
		if repTopic.Topic != "数据对账巡检" {
			t.Fatalf("repTopic.Topic = %q, want 数据对账巡检", repTopic.Topic)
		}

		repUntagged, _ := sp.ReplyWithTopic(mainThread, "另一条无话题回复。", "", nil, false, nil, SourceMeta{}, false, "")
		if repUntagged.Re != nil || repUntagged.SourceURL != "" {
			t.Fatalf("mixed-batch unquoted reply without --topic cross-bound external message: re=%+v", repUntagged.Re)
		}

		sp.mu.Lock()
		feishuEnt := sp.findEntryLocked(feishuOut.Entry)
		sp.mu.Unlock()
		if feishuEnt.Topic != "" {
			t.Fatalf("mixed-batch reply polluted Feishu entry Topic = %q, want empty", feishuEnt.Topic)
		}
	})

	// 3) Single delivered external message turn:
	//    - Explicit --topic targeting an unrelated existing topic blocks auto-attach & backbind.
	//    - Omitted --re with no --topic or a new --topic STILL auto-attaches & keeps Copy & open.
	//    - Follow-up from the SAME external source reusing that topic STILL auto-attaches.
	//    - Explicit --re still works deterministically even when targeting an existing topic.
	t.Run("single external turn blocks unrelated existing topic while preserving normal auto-attach", func(t *testing.T) {
		t.Parallel()
		sp, _, call := newPendingTestEnv(t)

		// Seed an unrelated existing Web UI topic.
		sp.mu.Lock()
		webOld := sp.addEntryLocked("calico", mainThread, "架构评审纪要已整理完毕。", "", "")
		webOld.Topic = "架构评审"
		sp.mu.Unlock()

		// Deliver a single Feishu group message into the active router turn.
		feishu1 := call("POST", "/api/super/say", map[string]any{
			"text":           "帮忙查一下支付网关超时日志",
			"source_label":   "Feishu · #payments",
			"source_url":     "https://chat.example.com/c/oc_payments/m/om_pay_1",
			"source_handoff": true,
		})
		if feishu1.Code != 200 {
			t.Fatalf("feishu1 status=%d: %s", feishu1.Code, feishu1.Body.String())
		}
		var f1 struct {
			Entry   string `json:"entry"`
			Trigger string `json:"trigger"`
		}
		_ = json.Unmarshal(feishu1.Body.Bytes(), &f1)
		deliverRouterTurnForTest(sp, f1.Trigger)

		// A) Unquoted reply targeting unrelated existing topic "架构评审" must NOT bind f1 or pollute f1.Topic.
		unrelatedRep, _ := sp.ReplyWithTopic(mainThread, "架构评审这边顺手补一条结论。", "", nil, false, nil, SourceMeta{}, false, "架构评审")
		if unrelatedRep.Re != nil || unrelatedRep.SourceURL != "" {
			t.Fatalf("reply to unrelated existing topic must not auto-attach f1: re=%+v url=%q", unrelatedRep.Re, unrelatedRep.SourceURL)
		}
		sp.mu.Lock()
		f1AfterUnrelated := sp.findEntryLocked(f1.Entry)
		sp.mu.Unlock()
		if f1AfterUnrelated.Topic != "" {
			t.Fatalf("unrelated existing topic reply polluted f1.Topic = %q, want empty", f1AfterUnrelated.Topic)
		}

		// B) Unquoted reply with NO --topic in this single external turn auto-attaches f1 (Copy & open preserved).
		plainRep, _ := sp.ReplyWithTopic(mainThread, "收到，先帮你看支付网关日志。", "", nil, false, nil, SourceMeta{}, true, "")
		if plainRep.Re == nil || plainRep.Re.Entry != f1.Entry || plainRep.Re.SourceURL != "https://chat.example.com/c/oc_payments/m/om_pay_1" || !plainRep.Re.SourceHandoff {
			t.Fatalf("single external turn unquoted reply lost auto-attach: %+v", plainRep.Re)
		}

		// C) Unquoted reply with a BRAND-NEW --topic auto-attaches f1 and backbinds f1.Topic.
		newTopicRep, _ := sp.ReplyWithTopic(mainThread, "查到了，是上游连接池打满导致超时。", "", nil, false, nil, SourceMeta{}, false, "支付网关超时排查")
		if newTopicRep.Re == nil || newTopicRep.Re.Entry != f1.Entry || newTopicRep.Re.SourceURL != "https://chat.example.com/c/oc_payments/m/om_pay_1" || !newTopicRep.Re.SourceHandoff {
			t.Fatalf("single external turn new-topic reply lost auto-attach: %+v", newTopicRep.Re)
		}
		sp.mu.Lock()
		f1Tagged := sp.findEntryLocked(f1.Entry)
		sp.mu.Unlock()
		if f1Tagged.Topic != "支付网关超时排查" {
			t.Fatalf("f1.Topic = %q, want 支付网关超时排查", f1Tagged.Topic)
		}

		// D) Follow-up message from the SAME external source (#payments), unquoted reply reusing
		//    the same topic ("支付网关超时排查") still auto-attaches and backbinds.
		feishu2 := call("POST", "/api/super/say", map[string]any{
			"text":           "扩容后延迟恢复了吗？",
			"source_label":   "Feishu · #payments",
			"source_url":     "https://chat.example.com/c/oc_payments/m/om_pay_2",
			"source_handoff": true,
		})
		var f2 struct {
			Entry   string `json:"entry"`
			Trigger string `json:"trigger"`
		}
		_ = json.Unmarshal(feishu2.Body.Bytes(), &f2)
		deliverRouterTurnForTest(sp, f2.Trigger)

		followRep, _ := sp.ReplyWithTopic(mainThread, "已恢复正常，p99 回到 40ms。", "", nil, false, nil, SourceMeta{}, false, "支付网关超时排查")
		if followRep.Re == nil || followRep.Re.Entry != f2.Entry || followRep.Re.SourceURL != "https://chat.example.com/c/oc_payments/m/om_pay_2" {
			t.Fatalf("same-source follow-up reusing topic lost auto-attach: %+v", followRep.Re)
		}
		sp.mu.Lock()
		f2Tagged := sp.findEntryLocked(f2.Entry)
		sp.mu.Unlock()
		if f2Tagged.Topic != "支付网关超时排查" {
			t.Fatalf("f2.Topic = %q, want 支付网关超时排查", f2Tagged.Topic)
		}

		// E) Once f2 is tagged "支付网关超时排查", an unquoted reply with a DIFFERENT topic must not attach f2.
		diffTopicRep, _ := sp.ReplyWithTopic(mainThread, "另外同步一下发布窗口。", "", nil, false, nil, SourceMeta{}, false, "发布窗口同步")
		if diffTopicRep.Re != nil {
			t.Fatalf("different topic reply should not auto-attach already-tagged f2: %+v", diffTopicRep.Re)
		}

		// F) Explicit --re still binds deterministically even when reusing an existing Web UI topic.
		feishu3 := call("POST", "/api/super/say", map[string]any{
			"text":           "架构评审的结论我也在群里问一句",
			"source_label":   "Feishu · #other-group",
			"source_url":     "https://chat.example.com/c/oc_other/m/om_other_3",
			"source_handoff": true,
		})
		var f3 struct {
			Entry   string `json:"entry"`
			Trigger string `json:"trigger"`
		}
		_ = json.Unmarshal(feishu3.Body.Bytes(), &f3)
		deliverRouterTurnForTest(sp, f3.Trigger)

		explicitRep, _ := sp.ReplyWithTopic(mainThread, "架构评审结论已同步。", f3.Trigger, nil, false, nil, SourceMeta{}, false, "架构评审")
		if explicitRep.Re == nil || explicitRep.Re.Entry != f3.Entry || explicitRep.Re.SourceURL != "https://chat.example.com/c/oc_other/m/om_other_3" {
			t.Fatalf("explicit --re should always bind deterministically: %+v", explicitRep.Re)
		}
	})

	// 4) Non-human-only turns (timer / routine system) never auto-attach an earlier external message.
	t.Run("timer and routine turns never auto-attach external message", func(t *testing.T) {
		t.Parallel()
		sp, _, call := newPendingTestEnv(t)

		feishuSay := call("POST", "/api/super/say", map[string]any{
			"text":         "早安，顺便看下这个群消息",
			"source_label": "Feishu · #general",
			"source_url":   "https://chat.example.com/c/oc_general/m/om_gen_1",
		})
		var fOut struct {
			Entry string `json:"entry"`
		}
		_ = json.Unmarshal(feishuSay.Body.Bytes(), &fOut)

		sp.mu.Lock()
		timerTrig := sp.ingestLocked("timer", mainThread, "tm-daily", "daily digest", "", "", "tm-daily")
		routineTrig := sp.ingestLocked("system", mainThread, "routine:morning", "morning brief", "", "", "")
		sp.mu.Unlock()

		deliverRouterTurnForTest(sp, timerTrig.ID)
		timerRep, _ := sp.ReplyWithTopic(mainThread, "定时巡检摘要：一切正常。", "", nil, false, nil, SourceMeta{}, false, "每日巡检")
		if timerRep.Re != nil {
			t.Fatalf("timer-only turn unexpectedly auto-attached Re: %+v", timerRep.Re)
		}

		deliverRouterTurnForTest(sp, routineTrig.ID)
		routineRep, _ := sp.ReplyWithTopic(mainThread, "早报：今日待办已汇总。", "", nil, false, nil, SourceMeta{}, false, "早报")
		if routineRep.Re != nil {
			t.Fatalf("routine-only turn unexpectedly auto-attached Re: %+v", routineRep.Re)
		}

		sp.mu.Lock()
		fEnt := sp.findEntryLocked(fOut.Entry)
		sp.mu.Unlock()
		if fEnt.Topic != "" {
			t.Fatalf("timer/routine turns polluted external entry Topic = %q, want empty", fEnt.Topic)
		}
	})
}

func TestWebAutoSourceReplyQuoteSuppressionAndNoCopyOpen(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

{
  const file = "web/app.js";
  const src = require("./scripts/web-bundle.cjs").readWebAsset(file);
  assert.ok(
    src.includes('e.role === "calico" && q.entry && q.entry === lastUser && prev === "calico" && prevCalicoInfo?.re?.entry === q.entry'),
    file + " must suppress redundant quote bars on consecutive Calico replies to the latest human message"
  );
}

const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "expected boot() tail in web/app.js");

// Minimal DOM stub capable of capturing innerHTML rendered into #thread.
function makeEl(id = "") {
  const el = {
    id,
    hidden: false,
    className: "",
    dataset: {},
    style: { setProperty: () => {} },
    innerHTML: "",
    textContent: "",
    scrollTop: 0,
    scrollHeight: 0,
    clientHeight: 600,
    children: [],
    options: [],
    selectedOptions: [],
    classList: {
      _s: new Set(),
      add(...xs) { xs.forEach((x) => this._s.add(x)); },
      remove(...xs) { xs.forEach((x) => this._s.delete(x)); },
      toggle(x, f) { if (f === undefined) { this._s.has(x) ? this._s.delete(x) : this._s.add(x); } else if (f) this._s.add(x); else this._s.delete(x); },
      contains(x) { return this._s.has(x); },
    },
    setAttribute() {},
    getAttribute() { return ""; },
    removeAttribute() {},
    addEventListener() {},
    removeEventListener() {},
    querySelector(sel) { return sel === ".re" ? null : makeEl(); },
    querySelectorAll() { return []; },
    append() {},
    after() {},
    closest() { return null; },
    contains() { return false; },
    getBoundingClientRect() { return { top: 0, bottom: 0, left: 0, right: 0, width: 0, height: 0 }; },
    focus() {},
    scrollIntoView() {},
  };
  return el;
}

const els = new Map();
const getEl = (sel) => {
  if (!els.has(sel)) {
    const el = makeEl(sel.replace(/^#/, ""));
    el.parentElement = makeEl("parent-" + el.id);
    els.set(sel, el);
  }
  return els.get(sel);
};
const noop = () => {};
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
  createElement: () => makeEl(),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => getEl(sel),
  querySelectorAll: () => [],
  addEventListener: noop,
  hasFocus: () => false,
};
const ctx = {
  console: { log: noop, info: noop, warn: noop, error: noop },
  document: doc,
  window: null,
  location: { hash: "", search: "", pathname: "/", origin: "http://127.0.0.1", hostname: "127.0.0.1" },
  history: { state: {}, replaceState: noop, back: noop },
  navigator: { userAgent: "NodeTest" },
  localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
  matchMedia: () => ({ matches: false, addEventListener: noop }),
  MutationObserver: class { observe() {} },
  EventSource: class { addEventListener() {} close() {} },
  CSS: { escape: (s) => String(s) },
  URL,
  URLSearchParams,
  performance: { now: () => 0 },
  requestAnimationFrame: () => 0,
  setTimeout: () => 0,
  clearTimeout: noop,
  setInterval: () => 0,
  clearInterval: noop,
  addEventListener: noop,
  removeEventListener: noop,
  dispatchEvent: noop,
  Event,
  HTMLDialogElement: { prototype: {} },
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  innerWidth: 1440,
  innerHeight: 900,
  fetch: () => Promise.resolve({ ok: true, json: () => Promise.resolve({}) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

const hook = "  window.__autoSourceUiTest = { renderSuper, resolveCopyOpenTarget, setSup: (s) => { sup = s; }, setState: (s) => { state = s; } };\n})();";
vm.runInNewContext(appSrc.replace(marker, hook), ctx, { filename: "web/app.js" });
const T = ctx.__autoSourceUiTest;

const t0 = "2026-12-01T10:00:00Z";
const t1 = "2026-12-01T10:00:05Z";
const t2 = "2026-12-01T10:00:10Z";
const t3 = "2026-12-01T10:00:25Z";
const t4 = "2026-12-01T10:00:40Z";

const entries = [
  { id: "e1", role: "user", thread: "chat:main", text: "Earlier local question", at: t0 },
  {
    id: "e2", role: "user", thread: "chat:main", text: "Please draft an update for the ops channel", at: t1,
    source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/2", source_handoff: true,
  },
  { id: "e3", role: "event", thread: "chat:main", ref: "check-ops", tone: "spawn", text: "spawned check-ops", at: t2 },
  {
    id: "e4", role: "calico", thread: "chat:main", text: "Got it, looking into it.", at: t3,
    no_copy_open: true,
    re: { entry: "e2", who: "你", text: "Please draft an update for the ops channel", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/2", source_handoff: true },
  },
  {
    id: "e5", role: "calico", thread: "chat:main", text: "All metrics are green; safe to announce.", at: t4,
    copy_open: true,
    re: { entry: "e2", who: "你", text: "Please draft an update for the ops channel", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/2", source_handoff: true },
  },
  {
    id: "e6", role: "calico", thread: "chat:main", text: "Also answering your earlier question.", at: "2026-12-01T10:00:50Z",
    re: { entry: "e1", who: "你", text: "Earlier local question" },
  },
];

T.setState({ agents: [], shells: [], machines: [] });
T.setSup({ entries, workers: [], pending: [], pins: [], triggers: [], queued: 0, queued_router: 0 });
T.renderSuper({ force: true });

const html = getEl("#super-thread").innerHTML;
assert.ok(html.includes('data-id="e4"') && html.includes('data-id="e5"') && html.includes('data-id="e6"'), "rendered entries missing");

const sliceSay = (id) => {
  const idx = html.indexOf('data-id="' + id + '"');
  assert.ok(idx >= 0, "missing msg " + id);
  const start = html.lastIndexOf('<div class="say', idx);
  assert.ok(start >= 0, "missing .say wrapper for " + id);
  const next = html.indexOf('<div class="say', idx);
  return next >= 0 ? html.slice(start, next) : html.slice(start);
};

const m4 = sliceSay("e4");
const m5 = sliceSay("e5");
const m6 = sliceSay("e6");

assert.ok(!m4.includes('class="re"'), "auto-linked progress receipt right after latest user + event must not render redundant quote bar:\n" + m4);
assert.ok(!m4.includes('data-copy-open="e4"'), "--no-copy-open receipt must not render copy-open button:\n" + m4);

assert.ok(!m5.includes('class="re"'), "consecutive auto-linked final reply to same latest user must not render redundant quote bar:\n" + m5);
assert.ok(m5.includes('class="say cont has-copy-open"'), "consecutive auto-linked final reply must keep cont grouping and has-copy-open:\n" + m5);
assert.ok(m5.includes('data-copy-open="e5"') && m5.includes('data-source-url="https://chat.example.com/m/2"'), "auto-linked final reply must render copy-open button:\n" + m5);
assert.ok(!m5.includes('class="src-badge'), "auto-linked Calico reply must not duplicate user src-badge:\n" + m5);

assert.ok(m6.includes('class="re"') && m6.includes('data-goto="e1"'), "reply quoting an earlier non-latest user message must still render quote bar:\n" + m6);
assert.ok(!m6.includes('data-copy-open="e6"'), "reply to non-external earlier message must not render copy-open button:\n" + m6);

console.log("web auto-source reply quote suppression & no-copy-open ok");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node web auto-source reply test failed: %v\n%s", err, out)
	}
}

func TestSourceBadgeCopyOpenAutoCheckContract(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const bundle = require("./scripts/web-bundle.cjs");
const appSrc = bundle.readWebAppJS();
const threadSrc = bundle.readWebAppThreadJS();
const allAppSrc = bundle.readWebAllAppJS();
const cssSrc = bundle.readWebAppCSS();

for (const [name, src] of [["web/app.js", allAppSrc]]) {
  for (const fn of [
    "isPureCheckEntry",
    "isPendingCheckOnlyEntry",
    "canTransitionDisplay",
    "hideInlineAck",
    "patchCopyOpenCheckRowInPlace",
    "patchThreadDrawerCalicoInPlace",
  ]) {
    assert.match(src, new RegExp("\\bfunction\\s+" + fn + "\\s*\\("), name + ": " + fn + " must be a hoisted function declaration");
    assert.ok(!new RegExp("\\bconst\\s+" + fn + "\\s*=").test(src), name + ": " + fn + " must not be a const arrow");
  }
  assert.ok(src.includes("void dismissPending(entryId, { silent: true, keepalive: true });"), name + ": copy-open must invoke silent keepalive dismissPending");
  assert.ok(src.includes("...(opts.keepalive ? { keepalive: true } : {})"), name + ": api() must forward keepalive option");
}
{
  const name = "web/app.css", css = cssSrc;
  assert.ok(css.includes("#v-calico .say.has-copy-open .msg-acts { margin-bottom: 0; }"), name + ": has-copy-open .msg-acts must not hang below .msg box");
  assert.ok(css.includes("#v-calico .say.has-copy-open .reply-opts:not(.is-done) { margin-bottom: 10px; }"), name + ": coarse touch pointer must separate --opt from copy-open ::after hitbox");
  assert.ok(css.includes(".td-act.td-copy-open { width: auto; min-width: 34px; padding: 0 6px; }"), name + ": mobile thread drawer copy-open must not squish dual icons into 28px");
  assert.ok(css.includes("--co-pri-bg:") && css.includes("--co-pri-border:") && css.includes("--co-pri-fg:"), name + ": light/dark primary copy-open tokens must be defined");
  assert.ok(css.includes(".reply-opts.reply-check-co"), name + ": unified inline copy-open + --check row rule must exist");
  assert.ok(css.includes(".reply-check-co .copy-open-btn.is-check-primary"), name + ": pending copy-open primary capsule rule must exist");
  assert.ok(css.includes(".reply-ack-inline"), name + ": lightweight inline mark-as-done text button rule must exist");
  assert.ok(css.includes("transition-behavior: allow-discrete;"), name + ": discrete display transition must be declared separately");
  assert.ok(css.includes(".reply-ack-inline:where([hidden], [data-closing])"), name + ": closing fallback for browsers without discrete display transition must exist");
  assert.ok(css.includes(".reply-ack-inline { min-block-size: 36px; min-inline-size: 44px;"), name + ": coarse pointer inline ack touch target must be >=36px");
  assert.ok(css.includes(".reply-opts.reply-check-co { gap: 12px; min-block-size: 36px; }"), name + ": coarse pointer inline row must keep safe horizontal gap");
}

// ─── 2. Lightweight DOM + VM Harness ───
const VOID_TAGS = new Set(["IMG", "INPUT", "BR", "HR", "META", "LINK", "PATH", "CIRCLE", "RECT", "ELLIPSE"]);
const unescAttr = (s) => String(s || "").replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
const escAttr = (s) => String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, ">");
const camelToDataAttr = (prop) => "data-" + String(prop).replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());

class TextNode {
  constructor(text) { this.nodeType = 3; this.textContent = String(text ?? ""); this.parentNode = null; }
  get outerHTML() { return this.textContent; }
}

let threadReplaceChildCalls = 0;
let drawerReplaceChildCalls = 0;

class DomNode {
  constructor(tag = "DIV", id = "") {
    this.nodeType = tag === "#fragment" ? 11 : 1;
    this.tagName = String(tag).toUpperCase();
    this.childNodes = [];
    Object.defineProperties(this, {
      parentNode: { value: null, writable: true, configurable: true, enumerable: false },
      _calicoNodes: { value: null, writable: true, configurable: true, enumerable: false },
      _tdNodes: { value: null, writable: true, configurable: true, enumerable: false },
    });
    this[Symbol.for("nodejs.util.inspect.custom")] = () => "<DomNode " + (this.tagName || "") + "#" + (this.id || "") + "." + (this.className || "") + ">";
    this._attrs = new Map();
    this._listeners = new Map();
    this._classes = new Set();
    this.hidden = false;
    this.disabled = false;
    this.checked = false;
    this.open = false;
    this._value = "";
    this.scrollTop = 0;
    this.scrollHeight = 1200;
    this.scrollLeft = 0;
    this.clientWidth = 1000;
    this.clientHeight = 680;
    this.offsetWidth = 1000;
    this.offsetHeight = 680;
    this.offsetParent = {};
    this._styleProps = new Map();
    const self = this;
    this.style = {
      opacity: "", transform: "", transition: "", top: "", overflow: "", cssText: "",
      setProperty(k, v) { self._styleProps.set(k, String(v)); },
      getPropertyValue(k) { return self._styleProps.get(k) || ""; },
      removeProperty(k) { self._styleProps.delete(k); },
    };
    this.classList = {
      add: (...cs) => { for (const c of cs) if (c) self._classes.add(c); self._syncClassAttr(); },
      remove: (...cs) => { for (const c of cs) self._classes.delete(c); self._syncClassAttr(); },
      toggle: (c, f) => {
        const on = f === undefined ? !self._classes.has(c) : !!f;
        if (on) self._classes.add(c); else self._classes.delete(c);
        self._syncClassAttr();
        return on;
      },
      contains: (c) => self._classes.has(c),
      toString: () => [...self._classes].join(" "),
    };
    this.dataset = new Proxy({}, {
      get(_, prop) { return typeof prop === "string" ? self._attrs.get(camelToDataAttr(prop)) : undefined; },
      set(_, prop, val) { self._attrs.set(camelToDataAttr(prop), String(val)); return true; },
      deleteProperty(_, prop) { self._attrs.delete(camelToDataAttr(prop)); return true; },
      has(_, prop) { return typeof prop === "string" && self._attrs.has(camelToDataAttr(prop)); },
    });
    if (id) this.setAttribute("id", id);
    if (this.tagName === "TEMPLATE") this.content = new DomNode("#fragment");
  }
  get isConnected() {
    let cur = this;
    while (cur) { if (cur === rootEl || cur === bodyEl) return true; cur = cur.parentNode; }
    return false;
  }
  get value() { return this._value; }
  set value(v) { this._value = String(v ?? ""); }
  _syncClassAttr() {
    const s = [...this._classes].join(" ");
    if (s) this._attrs.set("class", s); else this._attrs.delete("class");
  }
  get id() { return this._attrs.get("id") || ""; }
  set id(v) { if (v) this._attrs.set("id", String(v)); else this._attrs.delete("id"); }
  get className() { return this._attrs.get("class") || ""; }
  set className(v) { this._classes = new Set(String(v || "").trim().split(/\s+/).filter(Boolean)); this._syncClassAttr(); }
  get title() { return this._attrs.get("title") || ""; }
  set title(v) { this._attrs.set("title", String(v)); }
  get parentElement() { return this.parentNode && this.parentNode.nodeType === 1 ? this.parentNode : null; }
  get children() { return this.childNodes.filter((n) => n.nodeType === 1); }
  get childElementCount() { return this.children.length; }
  get firstChild() { return this.childNodes[0] || null; }
  get firstElementChild() { return this.children[0] || null; }
  get lastElementChild() { const cs = this.children; return cs[cs.length - 1] || null; }
  get nextElementSibling() {
    if (!this.parentNode) return null;
    const cs = this.parentNode.childNodes;
    const i = cs.indexOf(this);
    for (let j = i + 1; j < cs.length; j++) if (cs[j].nodeType === 1) return cs[j];
    return null;
  }
  contains(node) { let cur = node; while (cur) { if (cur === this) return true; cur = cur.parentNode; } return false; }
  setAttribute(k, v) {
    k = String(k); v = String(v);
    if (k === "class") { this.className = v; return; }
    if (k === "hidden") { this.hidden = true; this._attrs.set(k, v); return; }
    if (k === "disabled") { this.disabled = true; this._attrs.set(k, v); return; }
    this._attrs.set(k, v);
  }
  getAttribute(k) { return this._attrs.has(k) ? this._attrs.get(k) : null; }
  hasAttribute(k) { return this._attrs.has(k); }
  removeAttribute(k) {
    if (k === "class") this._classes.clear();
    if (k === "hidden") this.hidden = false;
    if (k === "disabled") this.disabled = false;
    this._attrs.delete(k);
  }
  appendChild(node) {
    if (node.nodeType === 11) { for (const ch of [...node.childNodes]) this.appendChild(ch); return node; }
    if (node.parentNode) node.parentNode.removeChild(node);
    node.parentNode = this;
    this.childNodes.push(node);
    return node;
  }
  append(...nodes) { for (const n of nodes) if (n != null) this.appendChild(typeof n === "string" ? new TextNode(n) : n); }
  insertBefore(node, ref) {
    if (!ref) return this.appendChild(node);
    if (node.nodeType === 11) { for (const ch of [...node.childNodes]) this.insertBefore(ch, ref); return node; }
    if (node.parentNode) node.parentNode.removeChild(node);
    const idx = this.childNodes.indexOf(ref);
    if (idx < 0) return this.appendChild(node);
    node.parentNode = this;
    this.childNodes.splice(idx, 0, node);
    return node;
  }
  removeChild(node) {
    const idx = this.childNodes.indexOf(node);
    if (idx >= 0) { this.childNodes.splice(idx, 1); node.parentNode = null; }
    return node;
  }
  replaceChild(fresh, old) {
    if (this.id === "super-thread") threadReplaceChildCalls++;
    if (this.id === "td-list") drawerReplaceChildCalls++;
    const idx = this.childNodes.indexOf(old);
    if (idx < 0) return old;
    if (fresh.parentNode) fresh.parentNode.removeChild(fresh);
    fresh.parentNode = this;
    old.parentNode = null;
    this.childNodes[idx] = fresh;
    return old;
  }
  remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  get textContent() { return this.childNodes.map((c) => c.textContent).join(""); }
  set textContent(v) { for (const c of this.childNodes) c.parentNode = null; this.childNodes = []; if (v !== "" && v != null) this.appendChild(new TextNode(String(v))); }
  get innerHTML() { return this.childNodes.map((c) => c.outerHTML).join(""); }
  set innerHTML(html) {
    const target = this.tagName === "TEMPLATE" ? this.content : this;
    for (const c of target.childNodes) c.parentNode = null;
    target.childNodes = [];
    parseHtmlInto(target, String(html || ""));
  }
  get outerHTML() {
    const tag = this.tagName.toLowerCase();
    let attrs = "";
    for (const [k, v] of this._attrs) attrs += " " + k + '="' + escAttr(v) + '"';
    if (VOID_TAGS.has(this.tagName)) return "<" + tag + attrs + ">";
    return "<" + tag + attrs + ">" + this.innerHTML + "</" + tag + ">";
  }
  addEventListener(type, fn) { if (!this._listeners.has(type)) this._listeners.set(type, []); this._listeners.get(type).push(fn); }
  removeEventListener(type, fn) { const ls = this._listeners.get(type); if (!ls) return; const i = ls.indexOf(fn); if (i >= 0) ls.splice(i, 1); }
  focus() { doc.activeElement = this; }
  blur() { if (doc.activeElement === this) doc.activeElement = bodyEl; }
  select() { lastSelectedTextarea = this; }
  setSelectionRange() {}
  click() { if (this.tagName === "A") openedUrls.push({ via: "anchor", href: this.href, target: this.target }); }
  getAnimations() { return []; }
  getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 800, width: 800, height: 40 }; }
  matches(sel) { return String(sel).split(",").some((p) => matchSimple(this, p.trim())); }
  closest(sel) { let cur = this; while (cur && cur.nodeType === 1) { if (cur.matches(sel)) return cur; cur = cur.parentElement; } return null; }
  querySelectorAll(sel) {
    const parts = String(sel).split(",").map((s) => s.trim()).filter(Boolean);
    const out = [];
    const walk = (node) => {
      for (const ch of node.childNodes) {
        if (ch.nodeType !== 1) continue;
        if (parts.some((p) => matchComplex(ch, p, this))) out.push(ch);
        walk(ch);
      }
    };
    walk(this);
    return out;
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
}

function parseHtmlInto(parent, html) {
  const stack = [parent];
  const re = /<!--[\s\S]*?-->|<\/([a-zA-Z0-9-]+)\s*>|<([a-zA-Z0-9-]+)((?:\s+[^<>]*?)?)\s*(\/?)>|([^<]+)/g;
  let m;
  while ((m = re.exec(html))) {
    const cur = stack[stack.length - 1];
    if (m[5] !== undefined) cur.appendChild(new TextNode(m[5]));
    else if (m[1]) {
      const closeTag = m[1].toUpperCase();
      for (let i = stack.length - 1; i > 0; i--) { if (stack[i].tagName === closeTag) { stack.length = i; break; } }
    } else if (m[2]) {
      const el = new DomNode(m[2]);
      const attrStr = m[3] || "";
      const are = /([a-zA-Z0-9_:-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>]+)))?/g;
      let am;
      while ((am = are.exec(attrStr))) el.setAttribute(am[1], unescAttr(am[2] ?? am[3] ?? am[4] ?? ""));
      cur.appendChild(el);
      if (!m[4] && !VOID_TAGS.has(el.tagName)) stack.push(el);
    }
  }
}
function matchSimple(el, sel) {
  if (!sel) return false;
  sel = sel.replace(/^:scope\s*/, "");
  if (!sel || sel === "*") return true;
  if (sel.includes(":not(")) {
    const m = sel.match(/^(.*?):not\(([^)]+)\)(.*)$/);
    if (m) return matchSimple(el, (m[1] + m[3]).trim() || "*") && !matchSimple(el, m[2].trim());
  }
  let rest = sel;
  const tagM = rest.match(/^([a-zA-Z][a-zA-Z0-9-]*)/);
  if (tagM) { if (el.tagName !== tagM[1].toUpperCase()) return false; rest = rest.slice(tagM[0].length); }
  const idRe = /#([a-zA-Z0-9_-]+)/g;
  let im;
  while ((im = idRe.exec(rest))) if (el.id !== im[1]) return false;
  rest = rest.replace(idRe, "");
  const attrRe = /\[([a-zA-Z0-9_-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/g;
  let am;
  while ((am = attrRe.exec(rest))) {
    const k = am[1], want = am[2] ?? am[3] ?? am[4];
    if (!el._attrs.has(k)) return false;
    if (want !== undefined && el._attrs.get(k) !== want) return false;
  }
  rest = rest.replace(attrRe, "");
  const clsRe = /\.([a-zA-Z0-9_-]+)/g;
  let cm;
  while ((cm = clsRe.exec(rest))) if (!el._classes.has(cm[1])) return false;
  return true;
}
function matchComplex(el, sel, root) {
  const s = sel.trim();
  if (s.startsWith(":scope >")) return el.parentNode === root && matchSimple(el, s.slice(8).trim());
  const toks = s.split(/\s+/).filter(Boolean);
  if (toks.length === 1) return matchSimple(el, toks[0]);
  if (!matchSimple(el, toks[toks.length - 1])) return false;
  let cur = el.parentElement;
  for (let i = toks.length - 2; i >= 0; i--) {
    if (toks[i] === ">") continue;
    let ok = false;
    while (cur) { if (matchSimple(cur, toks[i])) { ok = true; cur = cur.parentElement; break; } cur = cur.parentElement; }
    if (!ok) return false;
  }
  return true;
}

const byId = new Map();
const bySel = new Map();
const rootEl = new DomNode("HTML");
const bodyEl = new DomNode("BODY");
rootEl.appendChild(bodyEl);
const getEl = (sel) => {
  const m = /^#([a-zA-Z0-9_-]+)$/.exec(sel);
  if (m) {
    const id = m[1];
    if (!byId.has(id)) {
      const tag = id.endsWith("-input") || id === "input" ? "TEXTAREA" : id.endsWith("-composer") || id === "composer" ? "FORM" : "DIV";
      const n = new DomNode(tag, id);
      byId.set(id, n);
      bodyEl.appendChild(n);
    }
    return byId.get(id);
  }
  if (!bySel.has(sel)) bySel.set(sel, new DomNode("DIV"));
  return bySel.get(sel);
};

const appEl = getEl("#app");
const vCalico = getEl("#v-calico");
const scroller = new DomNode("DIV");
scroller.className = "viewer chatbg";
const superThread = getEl("#super-thread");
const superWorking = getEl("#super-working");
const crewEl = getEl("#crew");
const pendingWrap = getEl("#pending-wrap");
const pendingBar = getEl("#pending-bar");
const pendingList = getEl("#pending-list");
pendingWrap.append(pendingList, pendingBar);
const navPending = getEl("#nav-pending");
const railDot = getEl("#rail-calico-dot");
const toastEl = getEl("#toast");
const tdDrawer = getEl("#thread-drawer");
const tdBody = getEl("#td-body");
const tdList = getEl("#td-list");
tdBody.appendChild(tdList);
tdDrawer.appendChild(tdBody);
appEl.appendChild(vCalico);
vCalico.append(crewEl, scroller, pendingWrap, tdDrawer);
scroller.append(superThread, superWorking);

const reDraft = getEl("#re-draft");
reDraft.hidden = true;
const reWho = new DomNode("SPAN"); reWho.className = "re-who";
const reText = new DomNode("SPAN"); reText.className = "re-t";
const reCancel = new DomNode("BUTTON");
reDraft.append(reWho, reText, reCancel);

for (const [formSel, inputSel] of [
  ["#super-composer", "#super-input"],
  ["#composer", "#input"],
  ["#x-composer", "#x-input"],
  ["#td-composer", "#td-input"],
  ["#wd-composer", "#wd-input"],
]) {
  const f = getEl(formSel);
  const ta = getEl(inputSel);
  const sendBtn = new DomNode("BUTTON"); sendBtn.className = "send";
  const filesDiv = new DomNode("DIV"); filesDiv.className = "files";
  const attachBtn = new DomNode("BUTTON"); attachBtn.className = "attach";
  const fileIn = new DomNode("INPUT"); fileIn.setAttribute("type", "file");
  f.append(ta, sendBtn, filesDiv, attachBtn, fileIn);
}
for (const id of ["#super-search", "#calico-menu", "#file-view", "#thread-drawer", "#worker-drawer"]) {
  getEl(id).hidden = true;
}

let lastSelectedTextarea = null;
let execCopyResult = true;
let clipboardWriteResult = true;
let blockPopup = false;
let failDismissApi = false;
const copiedTexts = [];
const openedUrls = [];
const fetchCalls = [];
const storage = new Map();

const docListeners = new Map();
const doc = {
  documentElement: rootEl,
  body: bodyEl,
  hidden: false,
  visibilityState: "visible",
  title: "Calico",
  activeElement: bodyEl,
  hasFocus: () => true,
  execCommand(cmd) {
    if (cmd === "copy" && execCopyResult && lastSelectedTextarea) {
      copiedTexts.push(lastSelectedTextarea.value);
      return true;
    }
    return false;
  },
  createElement: (tag) => new DomNode(tag),
  createDocumentFragment: () => new DomNode("#fragment"),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => {
    if (sel === "dialog[open]") return null;
    if (sel.startsWith("#") && !sel.includes(" ")) return getEl(sel);
    const hit = rootEl.querySelector(sel);
    return hit || getEl(sel);
  },
  querySelectorAll: (sel) => rootEl.querySelectorAll(sel),
  addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
  removeEventListener() {},
  dispatch(type, ev = {}) {
    const e = {
      type, target: ev.target || bodyEl, defaultPrevented: false,
      preventDefault() { this.defaultPrevented = true; },
      stopPropagation() {}, composedPath: () => [ev.target || bodyEl], ...ev,
    };
    for (const fn of [...(docListeners.get(type) || [])]) fn(e);
    return e;
  },
};

const ctx = {
  console, Math, Date, JSON, Set, Map, WeakMap, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean, Symbol,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
  cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: {
    userAgent: "Mozilla/5.0", platform: "MacIntel", language: "zh-CN",
    clipboard: {
      writeText: async (txt) => {
        if (!clipboardWriteResult) throw new Error("NotAllowedError");
        if (!execCopyResult) copiedTexts.push(txt);
      },
    },
  },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, TextDecoder, atob, btoa, AbortController,
  crypto: { randomUUID: () => "copy-open-auto-check-uuid" },
  performance: { now: () => 1000 },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  EventSource: class { addEventListener() {} close() {} },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  },
  sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ toString: () => "" }),
  open(url, target, features) {
    if (blockPopup) return null;
    const w = { url, target, features, closed: false, opener: {}, focus() {}, close() { this.closed = true; } };
    openedUrls.push({ via: "window.open", url, target, features });
    return w;
  },
  addEventListener() {},
  removeEventListener() {},
  dispatchEvent() {},
  fetch: async (url, init = {}) => {
    const body = init.body ? JSON.parse(init.body) : null;
    fetchCalls.push({ url, method: init.method || "GET", body, keepalive: !!init.keepalive });
    if (url === "/api/super/dismiss" && failDismissApi) {
      return { ok: false, status: 500, json: async () => ({ error: "boom" }), text: async () => '{"error":"boom"}' };
    }
    return { ok: true, status: 200, json: async () => ({ ok: true }), text: async () => '{"ok":true}' };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
assert.ok(appSrc.includes(marker), "expected boot() tail in web/app.js");
const exposed = appSrc.replace(
  marker,
  "  globalThis.__test = { setSup: (s) => { sup = normSup(s); }, setState: (st) => { localState = st; state = mergedState(); }, setView: (v) => { view = v; }, renderSuper, renderSide, openThreadDrawer, closeThreadDrawer, activePending, isCopyOpenUsed, isPendingCheckOnlyEntry, hasDismissedLocal: (id) => dismissedLocal.has(id), clearLocal: () => { dismissedLocal.clear(); pickedReplyOpts.clear(); _copyOpenUsedList = null; _copyOpenUsedSet = null; storage.clear(); } };\n})();"
);
vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
topicFixture.install(ctx);
vm.runInNewContext(topicFixture.instrument(exposed), ctx, { filename: "web/app.js" });
vm.runInNewContext(threadSrc, ctx, { filename: "web/app-thread.js" });
const T = ctx.__test;

const flushMicrotasks = async () => { for (let i = 0; i < 6; i++) await Promise.resolve(); };

(async () => {
  const now = Date.now();
  const iso = (d) => new Date(now + d).toISOString();
  T.setState({ agents: [], shells: [], machines: [] });
  T.setView("calico");

  const entries = [
    {
      id: "e1", role: "user", thread: "chat:main", text: "请帮我起草回复发到群里", at: iso(-60000),
      source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true,
    },
    {
      id: "e2", role: "calico", thread: "chat:main", text: "**已排查完成**，服务恢复正常。", at: iso(-50000),
      check: true, copy_open: true,
      re: { entry: "e1", who: "你", text: "请帮我起草回复发到群里", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true },
    },
    {
      id: "e2b", role: "calico", thread: "chat:main", text: "可选回复草稿（不想发时点轻文字标为已处理）。", at: iso(-48000),
      check: true, copy_open: true,
      re: { entry: "e1", who: "你", text: "请帮我起草回复发到群里", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true },
    },
    {
      id: "e_chk", role: "calico", thread: "chat:main", text: "纯 --check 无外部来源待办。", at: iso(-47000),
      check: true,
    },
    {
      id: "e3", role: "calico", thread: "chat:main", text: "已完成旧待办草稿。", at: iso(-45000),
      check: true, copy_open: true,
      re: { entry: "e1", who: "你", text: "请帮我起草回复发到群里", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true },
    },
    {
      id: "e4", role: "calico", thread: "chat:main", text: "已文字回复过的待办草稿。", at: iso(-40000),
      check: true, copy_open: true, pick: { state: "custom", text: "已发", at: iso(-35000) },
      re: { entry: "e1", who: "你", text: "请帮我起草回复发到群里", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true },
    },
    {
      id: "e5", role: "calico", thread: "chat:main", text: "发哪个版本？", at: iso(-30000),
      options: ["直接发出", "先等等"], copy_open: true,
      re: { entry: "e1", who: "你", text: "请帮我起草回复发到群里", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true },
    },
    {
      id: "e6", role: "calico", thread: "chat:main", text: "同时带选项和 check 标记的决策卡", at: iso(-25000),
      options: ["方案 A", "方案 B"], check: true, copy_open: true,
      re: { entry: "e1", who: "你", text: "请帮我起草回复发到群里", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true },
    },
    {
      id: "e7", role: "calico", thread: "chat:main", text: "普通无待办草稿回复。", at: iso(-20000),
      copy_open: true,
      re: { entry: "e1", who: "你", text: "请帮我起草回复发到群里", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true },
    },
    {
      id: "e8", role: "calico", thread: "chat:main", text: "抽屉内未完成待办草稿。", at: iso(-15000),
      check: true, copy_open: true,
      re: { entry: "e1", who: "你", text: "请帮我起草回复发到群里", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true },
    },
    {
      id: "e8b", role: "calico", thread: "chat:main", text: "抽屉内不想发直接标为已处理草稿。", at: iso(-12000),
      check: true, copy_open: true,
      re: { entry: "e1", who: "你", text: "请帮我起草回复发到群里", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true },
    },
    {
      id: "e9", role: "calico", thread: "chat:main", text: "拦截/失败保护待办草稿。", at: iso(-10000),
      check: true, copy_open: true,
      re: { entry: "e1", who: "你", text: "请帮我起草回复发到群里", source_label: "Bridge · #ops", source_url: "https://chat.example.com/m/1", source_handoff: true },
    },
  ];
  const pending = [
    { id: "e2", at: entries[1].at, summary: "已排查完成", check: true },
    { id: "e2b", at: entries[2].at, summary: "可选回复草稿", check: true },
    { id: "e_chk", at: entries[3].at, summary: "纯 check 待办", check: true },
    { id: "e5", at: entries[6].at, summary: "发哪个版本？", options: ["直接发出", "先等等"] },
    { id: "e6", at: entries[7].at, summary: "方案选择", options: ["方案 A", "方案 B"], check: true },
    { id: "e8", at: entries[9].at, summary: "抽屉内未完成待办草稿", check: true },
    { id: "e8b", at: entries[10].at, summary: "抽屉内不想发草稿", check: true },
    { id: "e9", at: entries[11].at, summary: "拦截/失败保护待办草稿", check: true },
  ];

  const dispatchNodeClick = (container, target) => {
    const e = { target, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {} };
    for (const fn of [...(container._listeners.get("click") || [])]) fn(e);
    return e;
  };

  T.setSup({ router: { alive: true, status: "idle" }, entries, pending, pinned: [], workers: [] });
  T.renderSide();
  T.renderSuper({ force: true });

  // Verify predicate directly
  assert.strictEqual(T.isPendingCheckOnlyEntry(entries[1]), true, "e2 pending pure --check");
  assert.strictEqual(T.isPendingCheckOnlyEntry(entries[3]), true, "e_chk pending pure --check without source");
  assert.strictEqual(T.isPendingCheckOnlyEntry(entries[4]), false, "e3 server-settled --check");
  assert.strictEqual(T.isPendingCheckOnlyEntry(entries[5]), false, "e4 quoted-replied --check");
  assert.strictEqual(T.isPendingCheckOnlyEntry(entries[6]), false, "e5 --opt decision card");
  assert.strictEqual(T.isPendingCheckOnlyEntry(entries[7]), false, "e6 --opt + check is still decision card");
  assert.strictEqual(T.isPendingCheckOnlyEntry(entries[8]), false, "e7 plain reply without --check");

  // ─── Scenario 1: Main chat pending --check + copy-open uses unified single-row primary+inline layout & auto-dismisses in place ───
  const msg2 = superThread.querySelector('.msg[data-id="e2"]');
  const say2 = msg2.parentElement;
  const acts2 = msg2.querySelector(".msg-acts");
  const row2 = msg2.querySelector(".reply-check-co");
  const coBtn2 = row2?.querySelector('.copy-open-btn[data-copy-open="e2"]');
  const ackInline2 = row2?.querySelector('.reply-ack-inline[data-ack="e2"]');
  assert.strictEqual(say2.classList.contains("has-copy-open"), true, "e2 keeps has-copy-open class");
  assert.strictEqual(say2.classList.contains("has-co-check"), true, "e2 gets has-co-check class");
  assert.ok(row2 && row2.classList.contains("is-pending"), "e2 renders single-row .reply-check-co.is-pending");
  assert.ok(coBtn2 && coBtn2.classList.contains("is-check-primary"), "e2 left primary button has is-check-primary");
  assert.ok(ackInline2 && ackInline2.textContent === "标为已处理", "e2 right inline text button reads 标为已处理");
  assert.strictEqual(msg2.querySelector(".reply-ack"), null, "e2 must NOT stack legacy .reply-ack capsule");
  assert.strictEqual(acts2.querySelector(".copy-open-btn"), null, "e2 .msg-acts must NOT render duplicate copy-open button");
  assert.strictEqual(navPending.textContent, "8", "nav pending badge starts at 8");

  threadReplaceChildCalls = 0;
  doc.dispatch("click", { target: coBtn2 });
  await flushMicrotasks();

  assert.strictEqual(copiedTexts.length, 1, "e2 copied formatted plain text");
  assert.strictEqual(copiedTexts[0], "已排查完成，服务恢复正常。\n\n— Calico", "copied text normalized cleanly");
  assert.strictEqual(openedUrls.length, 1, "e2 opened external URL synchronously");
  assert.strictEqual(T.isCopyOpenUsed("e2"), true, "e2 marked copy-open used");
  assert.strictEqual(T.hasDismissedLocal("e2"), true, "e2 added to dismissedLocal");
  const dismissCalls1 = fetchCalls.filter((c) => c.url === "/api/super/dismiss");
  assert.strictEqual(dismissCalls1.length, 1, "exactly 1 /api/super/dismiss POST sent for e2");
  assert.deepStrictEqual(dismissCalls1[0].body, { id: "e2" });
  assert.strictEqual(dismissCalls1[0].keepalive, true, "auto-dismiss POST sets keepalive: true");
  assert.strictEqual(navPending.textContent, "7", "nav pending badge decremented immediately");
  assert.strictEqual(threadReplaceChildCalls, 0, "main chat row must NOT rebuild on auto-dismiss");
  assert.strictEqual(superThread.querySelector('.msg[data-id="e2"]'), msg2, "msg2 DOM node reused in place");
  assert.strictEqual(msg2.parentElement, say2, "say2 DOM node reused in place");
  assert.strictEqual(msg2.querySelector(".msg-acts"), acts2, ".msg-acts reused in place");
  assert.strictEqual(msg2.querySelector(".reply-check-co"), row2, ".reply-check-co row reused in place");
  assert.strictEqual(row2.querySelector('.copy-open-btn[data-copy-open="e2"]'), coBtn2, "copy-open button reused in place");
  assert.strictEqual(row2.classList.contains("is-pending"), false, "row2 cleared is-pending");
  assert.strictEqual(row2.classList.contains("is-done"), true, "row2 switched to is-done");
  assert.strictEqual(coBtn2.classList.contains("is-check-primary"), false, "coBtn2 dropped primary weight");
  assert.strictEqual(coBtn2.classList.contains("is-copied"), true, "copy-open button receded to is-copied");
  assert.strictEqual(row2.querySelector('.reply-ack-inline[data-ack="e2"]'), null, "right inline ack button collapsed & removed");
  assert.strictEqual(msg2.querySelector(".reply-ack-done"), null, "e2 must NOT pop a second stacked receipt row");

  // ─── Scenario 1b: Clicking right-side lightweight「标为已处理」dismisses without copying/jumping, recedes pill in place ───
  const msg2b = superThread.querySelector('.msg[data-id="e2b"]');
  const row2b = msg2b.querySelector(".reply-check-co");
  const coBtn2b = row2b.querySelector('.copy-open-btn[data-copy-open="e2b"]');
  const ackInline2b = row2b.querySelector('.reply-ack-inline[data-ack="e2b"]');
  assert.ok(coBtn2b.classList.contains("is-check-primary") && ackInline2b, "e2b starts in primary+inline state");

  threadReplaceChildCalls = 0;
  dispatchNodeClick(superThread, ackInline2b);
  await flushMicrotasks();

  assert.strictEqual(copiedTexts.length, 1, "clicking 标为已处理 must NOT copy");
  assert.strictEqual(openedUrls.length, 1, "clicking 标为已处理 must NOT open URL");
  assert.strictEqual(T.hasDismissedLocal("e2b"), true, "e2b dismissed locally");
  assert.strictEqual(fetchCalls.filter((c) => c.url === "/api/super/dismiss").length, 2, "sent 1 /api/super/dismiss for e2b");
  assert.strictEqual(navPending.textContent, "6", "nav pending badge decremented to 6");
  assert.strictEqual(threadReplaceChildCalls, 0, "e2b row must NOT rebuild when clicking inline ack");
  assert.strictEqual(msg2b.querySelector(".reply-check-co"), row2b, "e2b .reply-check-co reused in place");
  assert.strictEqual(row2b.querySelector('.copy-open-btn[data-copy-open="e2b"]'), coBtn2b, "e2b copy-open button reused in place");
  assert.strictEqual(coBtn2b.classList.contains("is-check-primary"), false, "e2b primary pill receded to resting style");
  assert.strictEqual(coBtn2b.classList.contains("is-copied"), false, "e2b stays uncopied since user did not copy");
  assert.strictEqual(row2b.querySelector(".reply-ack-inline"), null, "e2b right inline ack collapsed & removed");

  // User can still click the receded copy-open button later -> copies & opens with ZERO duplicate dismiss
  doc.dispatch("click", { target: coBtn2b });
  await flushMicrotasks();
  assert.strictEqual(copiedTexts.length, 2, "later click on e2b still copies");
  assert.strictEqual(openedUrls.length, 2, "later click on e2b still opens URL");
  assert.strictEqual(coBtn2b.classList.contains("is-copied"), true, "e2b now flips to is-copied");
  assert.strictEqual(fetchCalls.filter((c) => c.url === "/api/super/dismiss").length, 2, "later click sends 0 duplicate dismiss");

  // ─── Scenario 2: Re-clicking copy-open on now-settled e2 still copies & opens with ZERO duplicate dismiss ───
  doc.dispatch("click", { target: coBtn2 });
  await flushMicrotasks();
  assert.strictEqual(copiedTexts.length, 3, "2nd click on e2 still copies");
  assert.strictEqual(openedUrls.length, 3, "2nd click on e2 still opens URL");
  assert.strictEqual(fetchCalls.filter((c) => c.url === "/api/super/dismiss").length, 2, "2nd click must NOT send duplicate dismiss");

  // ─── Scenario 3: Already server-settled --check + copy-open (e3, e4) -> quiet receded pill, ZERO ack, ZERO dismiss ───
  for (const id of ["e3", "e4"]) {
    const msg = superThread.querySelector('.msg[data-id="' + id + '"]');
    const row = msg.querySelector(".reply-check-co");
    const btn = row?.querySelector('.copy-open-btn[data-copy-open="' + id + '"]');
    assert.ok(row && row.classList.contains("is-done") && btn, id + " renders settled .reply-check-co");
    assert.strictEqual(btn.classList.contains("is-check-primary"), false, id + " must NOT show primary pending style");
    assert.strictEqual(row.querySelector(".reply-ack-inline"), null, id + " must NOT show inline ack");
    assert.strictEqual(msg.querySelector(".msg-acts .copy-open-btn"), null, id + " must NOT duplicate copy-open in .msg-acts");
    doc.dispatch("click", { target: btn });
    await flushMicrotasks();
  }
  assert.strictEqual(copiedTexts.length, 5, "e3 and e4 both copied");
  assert.strictEqual(openedUrls.length, 5, "e3 and e4 both opened");
  assert.strictEqual(fetchCalls.filter((c) => c.url === "/api/super/dismiss").length, 2, "already-settled e3/e4 must NOT send dismiss");

  // ─── Scenario 3b: Pure --check WITHOUT copy-open (e_chk) keeps original 「□ 标为已处理」capsule untouched ───
  const msgChk = superThread.querySelector('.msg[data-id="e_chk"]');
  assert.strictEqual(msgChk.parentElement.classList.contains("has-co-check"), false, "e_chk must NOT get has-co-check");
  assert.strictEqual(msgChk.querySelector(".reply-check-co"), null, "e_chk must NOT use .reply-check-co");
  const legacyAck = msgChk.querySelector('.reply-check .reply-ack[data-ack="e_chk"]');
  assert.ok(legacyAck && legacyAck.querySelector(".reply-ack-box"), "e_chk keeps original hollow-box .reply-ack capsule");
  dispatchNodeClick(superThread, legacyAck);
  await flushMicrotasks();
  assert.strictEqual(fetchCalls.filter((c) => c.url === "/api/super/dismiss").length, 3, "e_chk dismissed via legacy ack");
  assert.ok(msgChk.querySelector(".reply-ack-done"), "e_chk settles into original .reply-ack-done receipt");
  assert.strictEqual(navPending.textContent, "5", "nav pending badge decremented to 5");

  // ─── Scenario 4: --opt decision cards + copy-open (e5, e6) -> keep .decision-wrap + .msg-acts copy-open, NEVER auto-dismiss ───
  for (const id of ["e5", "e6"]) {
    const msg = superThread.querySelector('.msg[data-id="' + id + '"]');
    assert.strictEqual(msg.parentElement.classList.contains("has-co-check"), false, id + " --opt card must NOT get has-co-check");
    assert.strictEqual(msg.querySelector(".reply-check-co"), null, id + " --opt card must NOT use .reply-check-co");
    const btn = msg.querySelector('.msg-acts .copy-open-btn[data-copy-open="' + id + '"]');
    assert.ok(btn && msg.querySelector(".reply-opt"), id + " renders both .msg-acts copy-open and --opt buttons");
    doc.dispatch("click", { target: btn });
    await flushMicrotasks();
    assert.strictEqual(T.hasDismissedLocal(id), false, id + " --opt card must NOT be auto-dismissed");
    assert.ok(msg.querySelector(".reply-opt"), id + " --opt buttons stay intact");
  }
  assert.strictEqual(fetchCalls.filter((c) => c.url === "/api/super/dismiss").length, 3, "--opt clicks must NOT send dismiss");
  assert.strictEqual(navPending.textContent, "5", "pending count unchanged after clicking copy-open on --opt cards");

  // ─── Scenario 5: Plain Calico reply without --check (e7) -> .msg-acts copy-open, ZERO dismiss ───
  const msg7 = superThread.querySelector('.msg[data-id="e7"]');
  assert.strictEqual(msg7.parentElement.classList.contains("has-co-check"), false, "e7 plain reply must NOT get has-co-check");
  const coBtn7 = msg7.querySelector('.msg-acts .copy-open-btn[data-copy-open="e7"]');
  assert.ok(coBtn7, "e7 keeps .msg-acts copy-open button");
  doc.dispatch("click", { target: coBtn7 });
  await flushMicrotasks();
  assert.strictEqual(fetchCalls.filter((c) => c.url === "/api/super/dismiss").length, 3, "plain reply without --check must NOT send dismiss");

  // ─── Scenario 6: Thread drawer pending --check + copy-open uses unified inline row & patches WITHOUT rebuilding <article> ───
  T.openThreadDrawer("e1", "e8", "e8");
  await flushMicrotasks();
  const tdNode8 = tdList.querySelector('.td-node[data-entry-id="e8"]');
  const tdRow8 = tdNode8?.querySelector(".reply-check-co");
  const tdBtn8 = tdRow8?.querySelector('.copy-open-btn[data-copy-open="e8"]');
  const tdAck8 = tdRow8?.querySelector('.reply-ack-inline[data-ack="e8"]');
  assert.ok(tdNode8 && tdRow8 && tdBtn8 && tdBtn8.classList.contains("is-check-primary"), "thread drawer e8 renders unified primary .reply-check-co");
  assert.ok(tdAck8 && tdAck8.textContent === "标为已处理", "thread drawer e8 renders inline 标为已处理");
  assert.strictEqual(tdNode8.querySelector(".td-copy-open"), null, "drawer e8 must NOT duplicate .td-copy-open in header acts");
  assert.strictEqual(tdNode8.querySelector(".reply-ack"), null, "drawer e8 must NOT render legacy .reply-ack capsule");

  // Also verify non-co-check drawer nodes (e5 --opt, e7 plain) keep .td-copy-open in header acts!
  assert.ok(tdList.querySelector('.td-node[data-entry-id="e5"] .td-copy-open'), "drawer e5 --opt card keeps header .td-copy-open");
  assert.ok(tdList.querySelector('.td-node[data-entry-id="e7"] .td-copy-open'), "drawer e7 plain reply keeps header .td-copy-open");

  drawerReplaceChildCalls = 0;
  threadReplaceChildCalls = 0;
  doc.dispatch("click", { target: tdBtn8 });
  await flushMicrotasks();

  const dismissCallsAfterTd = fetchCalls.filter((c) => c.url === "/api/super/dismiss");
  assert.strictEqual(dismissCallsAfterTd.length, 4, "drawer copy-open sent 1 /api/super/dismiss for e8");
  assert.deepStrictEqual(dismissCallsAfterTd[3].body, { id: "e8" });
  assert.strictEqual(dismissCallsAfterTd[3].keepalive, true, "drawer auto-dismiss keeps keepalive: true");
  assert.strictEqual(navPending.textContent, "4", "nav pending badge decremented after drawer auto-dismiss");
  assert.strictEqual(drawerReplaceChildCalls, 0, "thread drawer must patch Calico node in place without rebuilding <article>");
  assert.strictEqual(threadReplaceChildCalls, 0, "main thread must also patch in place");
  assert.strictEqual(tdList.querySelector('.td-node[data-entry-id="e8"]'), tdNode8, "drawer <article> DOM node reused");
  assert.strictEqual(tdNode8.querySelector(".reply-check-co"), tdRow8, "drawer .reply-check-co reused");
  assert.strictEqual(tdRow8.querySelector('.copy-open-btn[data-copy-open="e8"]'), tdBtn8, "drawer copy-open button reused");
  assert.strictEqual(tdBtn8.classList.contains("is-check-primary"), false, "drawer copy-open dropped primary weight");
  assert.strictEqual(tdBtn8.classList.contains("is-copied"), true, "drawer copy-open flipped to is-copied");
  assert.strictEqual(tdRow8.querySelector('.reply-ack-inline[data-ack="e8"]'), null, "drawer e8 inline ack removed");

  // Re-click in drawer -> no duplicate dismiss
  doc.dispatch("click", { target: tdBtn8 });
  await flushMicrotasks();
  assert.strictEqual(fetchCalls.filter((c) => c.url === "/api/super/dismiss").length, 4, "re-click in drawer must NOT send duplicate dismiss");

  // Scenario 6b: Clicking inline「标为已处理」in thread drawer (e8b) dismisses in place without copying
  const tdNode8b = tdList.querySelector('.td-node[data-entry-id="e8b"]');
  const tdRow8b = tdNode8b?.querySelector(".reply-check-co");
  const tdBtn8b = tdRow8b?.querySelector('.copy-open-btn[data-copy-open="e8b"]');
  const tdAck8b = tdRow8b?.querySelector('.reply-ack-inline[data-ack="e8b"]');
  assert.ok(tdNode8b && tdBtn8b?.classList.contains("is-check-primary") && tdAck8b, "drawer e8b starts pending");
  const copiesBefore8b = copiedTexts.length;
  drawerReplaceChildCalls = 0;
  threadReplaceChildCalls = 0;
  dispatchNodeClick(tdList, tdAck8b);
  await flushMicrotasks();
  assert.strictEqual(copiedTexts.length, copiesBefore8b, "drawer inline ack must NOT copy");
  assert.strictEqual(fetchCalls.filter((c) => c.url === "/api/super/dismiss").length, 5, "drawer inline ack sent dismiss for e8b");
  assert.strictEqual(drawerReplaceChildCalls, 0, "drawer inline ack must NOT rebuild <article>");
  assert.strictEqual(threadReplaceChildCalls, 0, "main thread must NOT rebuild on drawer inline ack");
  assert.strictEqual(tdBtn8b.classList.contains("is-check-primary"), false, "drawer e8b primary pill receded");
  assert.strictEqual(tdRow8b.querySelector(".reply-ack-inline"), null, "drawer e8b inline ack removed");
  assert.strictEqual(navPending.textContent, "3", "nav pending badge decremented to 3");
  T.closeThreadDrawer({ rerender: false });

  // ─── Scenario 7: Guardrails (popup blocked / silent network rollback without error toast) ───
  const msg9 = superThread.querySelector('.msg[data-id="e9"]');
  const coBtn9 = msg9.querySelector('.reply-check-co .copy-open-btn[data-copy-open="e9"]');
  blockPopup = true;
  doc.dispatch("click", { target: coBtn9 });
  await flushMicrotasks();
  assert.strictEqual(T.hasDismissedLocal("e9"), false, "blocked popup must NOT auto-dismiss e9");
  assert.strictEqual(fetchCalls.filter((c) => c.url === "/api/super/dismiss").length, 5, "blocked popup sends 0 dismiss");
  assert.strictEqual(coBtn9.classList.contains("is-check-primary"), true, "blocked popup keeps primary state");
  assert.ok(msg9.querySelector('.reply-ack-inline[data-ack="e9"]'), "blocked popup keeps inline ack");
  blockPopup = false;

  // Network failure on silent dismiss -> rolls back pending state cleanly WITHOUT attn error toast
  failDismissApi = true;
  toastEl.textContent = "";
  toastEl.className = "";
  doc.dispatch("click", { target: coBtn9 });
  await flushMicrotasks();
  assert.strictEqual(fetchCalls.filter((c) => c.url === "/api/super/dismiss").length, 6, "attempted dismiss for e9");
  assert.strictEqual(T.hasDismissedLocal("e9"), false, "failed silent dismiss rolled back dismissedLocal");
  assert.strictEqual(coBtn9.classList.contains("is-check-primary"), true, "failed silent dismiss restored primary state");
  assert.ok(msg9.querySelector('.reply-ack-inline[data-ack="e9"]'), "failed silent dismiss restored inline ack button");
  assert.ok(!toastEl.classList.contains("attn"), "silent auto-dismiss failure must not interrupt user with an attn error toast");

  console.log("copy-open auto-check contract ok");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runTopicNodeScript(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("node copy-open auto-check test failed: %v\n%s", err, out)
	}
}

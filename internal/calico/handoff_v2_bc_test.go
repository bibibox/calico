package calico

import (
	"context"
	"encoding/json"
	"fmt"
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

// TestLayer3VerbatimFloorNoSkipOutOfOrderAndAnchors verifies Increment B Layer 3:
//   - Recent 3-5 turns preserve up to 2400 runes / 48 lines verbatim.
//   - On Zone A budget overflow, boundary entry is truncated and packing breaks
//     immediately (never skipping a newer long reply to let older turns jump ahead).
//   - Every Layer 3 bullet includes [#eID]; truncation tail note appears ONLY
//     when actual truncation occurs (not on intact messages ending with '…').
//   - Layer 3 stays strictly <= 12 KiB, filters ClosedTopics, and redacts apv_*.
func TestLayer3VerbatimFloorNoSkipOutOfOrderAndAnchors(t *testing.T) {
	t.Parallel()

	t.Run("long 42-line stack trace stays verbatim and intact entries omit truncation hint", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := newPendingTestEnv(t)
		sp.ensureMemory()
		now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
		sp.nowFn = func() time.Time { return now }

		var stackLines []string
		for i := 1; i <= 42; i++ {
			stackLines = append(stackLines, fmt.Sprintf("frame_%02d: internal/calico/wk_%02d.go:%d E_RESET", i, i, 100+i))
		}
		stackText := strings.Join(stackLines, "\n")

		sp.mu.Lock()
		uOld := sp.addEntryLocked("user", mainThread, "check older topic alpha", "", "")
		uOld.At = now.Add(-30 * time.Minute)
		uOld.Topic = "alpha-topic"
		cOld := sp.addEntryLocked("calico", mainThread, "alpha-topic summary ok", "", "")
		cOld.At = now.Add(-29 * time.Minute)
		cOld.Topic = "alpha-topic"

		uClosed := sp.addEntryLocked("user", mainThread, "closed secret discussion", "", "")
		uClosed.At = now.Add(-25 * time.Minute)
		uClosed.Topic = "closed-topic"
		sp.st.ClosedTopics = map[string]string{cleanClosedTopicKey("closed-topic"): uClosed.ID}

		u1 := sp.addEntryLocked("user", mainThread, "paste full panic stack here…", "", "")
		u1.At = now.Add(-4 * time.Minute)
		u1.Topic = "debug-stack"
		c1 := sp.addEntryLocked("calico", mainThread, stackText+"\ntoken=apv_secretToken_1234", "", "")
		c1.At = now.Add(-3 * time.Minute)
		c1.Topic = "debug-stack"

		u2 := sp.addEntryLocked("user", mainThread, "keep frame_42 fix and pivot to port 9091", "", "")
		u2.At = now.Add(-2 * time.Minute)
		u2.Topic = "debug-stack"
		c2 := sp.addEntryLocked("calico", mainThread, "Confirmed port 9091 with frame_42 fix.", "", "")
		c2.At = now.Add(-1 * time.Minute)
		c2.Topic = "debug-stack"

		win, ids := sp.buildSessionStartSlidingWindowLocked(now, nil, sessionStartSlidingMaxBytes)
		sp.mu.Unlock()

		if len(win) > sessionStartSlidingMaxBytes {
			t.Fatalf("Layer 3 len=%d exceeds hard cap %d", len(win), sessionStartSlidingMaxBytes)
		}
		// 42-line stack (<48 lines, <2400 runes) must survive intact down to frame_42!
		if !strings.Contains(win, "frame_42: internal/calico/wk_42.go:142 E_RESET") {
			t.Fatalf("42-line stack trace was truncated below 48-line floor:\n%s", win)
		}
		// [#eID] anchors present; intact messages (even u1 ending naturally with '…') must NOT get (full: calico show ...)
		for _, id := range []string{u1.ID, c1.ID, u2.ID, c2.ID} {
			if !strings.Contains(win, "[#"+id+"]") {
				t.Fatalf("Layer 3 missing [#%s] anchor:\n%s", id, win)
			}
			if !ids[id] {
				t.Fatalf("includedIDs missing %s", id)
			}
		}
		if strings.Contains(win, "full: calico show "+u1.ID) {
			t.Fatalf("intact entry ending in natural ellipsis must not emit truncation hint:\n%s", win)
		}
		if strings.Contains(win, "full: calico show "+c1.ID) {
			t.Fatalf("intact 42-line entry must not emit truncation hint:\n%s", win)
		}
		// ClosedTopics and apv_* must never leak.
		if strings.Contains(win, "closed secret discussion") || strings.Contains(win, "apv_secretToken_1234") {
			t.Fatalf("closed topic or approval token leaked:\n%s", win)
		}
		// Other open topic alpha-topic still recalled in remaining budget.
		if !strings.Contains(win, "alpha-topic summary ok") {
			t.Fatalf("other open topic missing from Zone B:\n%s", win)
		}
	})

	t.Run("overflow breaks contiguously without skipping newer long reply", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := newPendingTestEnv(t)
		sp.ensureMemory()
		now := time.Date(2026, 12, 26, 10, 30, 0, 0, time.UTC)
		sp.nowFn = func() time.Time { return now }

		// Build 3 huge Chinese replies (~2200 runes = ~6.6 KiB each) on the recent topic,
		// plus an older turn on the same topic and a separate open topic.
		huge := func(tag string) string {
			return tag + "：" + strings.Repeat("详细排查日志路径配置参数验证结论", 130) // ~2080 runes (~6.2 KiB)
		}

		sp.mu.Lock()
		uOther := sp.addEntryLocked("user", mainThread, "other open topic query", "", "")
		uOther.At = now.Add(-40 * time.Minute)
		uOther.Topic = "other-open"
		cOther := sp.addEntryLocked("calico", mainThread, "other open topic answer", "", "")
		cOther.At = now.Add(-39 * time.Minute)
		cOther.Topic = "other-open"

		// Older short turn on same hot topic that MUST NOT jump ahead of newer truncated turn!
		uSkipCandidate := sp.addEntryLocked("user", mainThread, "OLD_SAME_TOPIC_MUST_NOT_JUMP_AHEAD", "", "")
		uSkipCandidate.At = now.Add(-20 * time.Minute)
		uSkipCandidate.Topic = "hot-topic"
		cSkipCandidate := sp.addEntryLocked("calico", mainThread, "OLD_SAME_TOPIC_REPLY_NO_JUMP", "", "")
		cSkipCandidate.At = now.Add(-19 * time.Minute)
		cSkipCandidate.Topic = "hot-topic"

		// Turn N-1 (newer long reply that hits Zone A ~8 KiB boundary)
		uMid := sp.addEntryLocked("user", mainThread, "review step N-1", "", "")
		uMid.At = now.Add(-6 * time.Minute)
		uMid.Topic = "hot-topic"
		cMid := sp.addEntryLocked("calico", mainThread, huge("BOUNDARY_TURN_N_MINUS_1"), "", "")
		cMid.At = now.Add(-5 * time.Minute)
		cMid.Topic = "hot-topic"

		// Turn N (newest long reply ~6.2 KiB)
		uNew := sp.addEntryLocked("user", mainThread, "review step N", "", "")
		uNew.At = now.Add(-2 * time.Minute)
		uNew.Topic = "hot-topic"
		cNew := sp.addEntryLocked("calico", mainThread, huge("NEWEST_TURN_N"), "", "")
		cNew.At = now.Add(-1 * time.Minute)
		cNew.Topic = "hot-topic"

		win, _ := sp.buildSessionStartSlidingWindowLocked(now, nil, sessionStartSlidingMaxBytes)
		sp.mu.Unlock()

		if len(win) > sessionStartSlidingMaxBytes {
			t.Fatalf("Layer 3 len=%d exceeds hard cap %d", len(win), sessionStartSlidingMaxBytes)
		}
		if !strings.Contains(win, "NEWEST_TURN_N") {
			t.Fatalf("newest turn N missing:\n%s", win)
		}
		// Boundary turn N-1 must be truncated (NOT skipped!) with exact show --context 2 hint.
		if !strings.Contains(win, "BOUNDARY_TURN_N_MINUS_1") {
			t.Fatalf("boundary turn N-1 was skipped instead of truncated:\n%s", win)
		}
		wantHint := fmt.Sprintf("… (full: calico show %s --context 2)", cMid.ID)
		if !strings.Contains(win, wantHint) {
			t.Fatalf("truncated boundary turn missing %q:\n%s", wantHint, win)
		}
		// Older turn on the same hot topic MUST NOT jump ahead via continue or Zone B!
		if strings.Contains(win, "OLD_SAME_TOPIC_MUST_NOT_JUMP_AHEAD") || strings.Contains(win, "OLD_SAME_TOPIC_REPLY_NO_JUMP") {
			t.Fatalf("older same-topic turn jumped ahead of truncated boundary:\n%s", win)
		}
		// Separate open topic still gets Zone B reserved budget!
		if !strings.Contains(win, "other open topic answer") {
			t.Fatalf("separate open topic starved out of Zone B:\n%s", win)
		}
	})
}

// TestShowContextCLIApiDBRamMergeRedactionAndGrounding verifies Increment B
// `calico show --context N` / `-C N` / `--same-topic` end to end.
func TestShowContextCLIApiDBRamMergeRedactionAndGrounding(t *testing.T) {
	t.Parallel()

	// 1) CLI parsing & validation.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--context", "3", "e42"}, "/api/super/show/e42?context=3"},
		{[]string{"e42", "-C", "2"}, "/api/super/show/e42?context=2"},
		{[]string{"--same-topic", "-C", "4", "t99"}, "/api/super/show/t99?context=4&same_topic=1"},
		{[]string{"e42"}, "/api/super/show/e42?fold=1"},
	} {
		reqs, err := parseShowTargetsWithOutputs(tc.args, io.Discard, io.Discard)
		if err != nil {
			t.Fatalf("parseShowTargetsWithOutputs(%v) err=%v", tc.args, err)
		}
		if len(reqs) != 1 || reqs[0].Path != tc.want {
			t.Fatalf("parseShowTargetsWithOutputs(%v) = %+v, want %q", tc.args, reqs, tc.want)
		}
	}
	for _, bad := range [][]string{
		{"--context", "-1", "e1"},
		{"--context", "11", "e1"},
		{"--same-topic", "e1"},
		{"--context", "2", "--screen", "e1"},
		{"--context", "2", "--with-screen", "e1"},
	} {
		if _, err := parseShowTargetsWithOutputs(bad, io.Discard, io.Discard); err == nil {
			t.Fatalf("expected error for invalid show args %v", bad)
		}
	}

	// 2) super_grounding classifyCalicoShow valueFlags sync.
	gDir := t.TempDir()
	gUser := &Message{Kind: "user", Text: "#t2 Current request"}
	gOlder := &Message{Kind: "user", Text: "#t1 Previous request"}
	for _, cmd := range []string{
		"calico show --context 3 e4812",
		"calico show -context 2 e4812",
		"calico show -C 3 e4812",
		"calico show --same-topic -C 2 t123",
		"calico show e4812 --context 2",
	} {
		msgs := []*Message{gOlder, gUser, {
			Kind: "tool", Name: "Bash", Category: "command", Input: cmd, Status: "done",
		}}
		if mode := transcriptGrounding(msgs, 2, 1, []string{"t2"}, gDir); mode != GroundingModeMemory {
			t.Fatalf("transcriptGrounding(%q) = %q, want %q", cmd, mode, GroundingModeMemory)
		}
	}
	if mode := transcriptGrounding([]*Message{gOlder, gUser, {
		Kind: "tool", Name: "Bash", Category: "command", Input: "calico show --source visible --screen wk-1", Status: "done",
	}}, 2, 1, []string{"t2"}, gDir); mode != GroundingModeChecked {
		t.Fatalf("transcriptGrounding(show --source visible --screen wk-1) = %q, want %q", mode, GroundingModeChecked)
	}

	// 3) Real SQLite + unflushed RAM tail merge + trigger jump + same-topic + 24 KiB cap + redaction + 400 errors.
	dir := t.TempDir()
	srv := &Server{home: dir, dataDir: dir, token: "owner-tok-123"}
	sp, err := newSuper(srv, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() {
		sp.waitMemorySnapshots(context.Background())
		if sp.db != nil {
			_ = sp.db.Close()
		}
	})
	srv.sup = sp

	now := time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC)
	sp.mu.Lock()
	// Flush entries 1..6 into SQLite, then keep entries 7..8 ONLY in RAM (unflushed tail).
	var entries []*Entry
	addConv := func(role, topic, text string, mins int) *Entry {
		e := sp.addEntryLocked(role, mainThread, text, "", "")
		e.At = now.Add(time.Duration(mins) * time.Minute)
		e.Topic = topic
		entries = append(entries, e)
		return e
	}
	e1 := addConv("user", "topic-a", "turn1 user alpha", 1)
	e2 := addConv("calico", "topic-a", "turn1 calico alpha", 2)
	e3 := addConv("user", "topic-b", "interleaved topic-b user", 3)
	e4 := addConv("calico", "topic-b", "interleaved topic-b calico", 4)
	e5 := addConv("user", "topic-a", "anchor turn user alpha apv_secretInEntry_777", 5)
	e6 := addConv("calico", "topic-a", "anchor turn calico alpha", 6)
	eEv := sp.addSilentEntryLocked("event", mainThread, "system notice noise", "", "info")
	eEv.At = now.Add(7 * time.Minute)

	// Link trigger t1 -> e5 with an ApprovalToken.
	tAnchor := sp.ingestLocked("chat", mainThread, "you", "trigger text", "", "", e5.ID)
	tAnchor.ApprovalToken = "apv_triggerOwnerSecret_999"
	// Non-entry trigger (e.g. timer/watchdog) for 400 test.
	tNoEntry := sp.ingestLocked("system", mainThread, "watchdog", "worker stalled", "", "", "")

	// Worker & timer for 400 tests.
	sp.st.Workers["wk-ctx"] = &Worker{Name: "wk-ctx", Kind: "claude", Status: workerStatusWorking, CreatedAt: now}
	sp.st.Timers = append(sp.st.Timers, &Timer{ID: "m1", Spec: "1h", Enabled: true, Text: "ping"})
	sp.mu.Unlock()

	// Flush e1..e6 to SQLite, then prune e1..e4 from RAM so DB read path is genuinely exercised!
	sp.flush()
	sp.mu.Lock()
	sp.st.Entries = []*Entry{e5, e6, eEv}
	// Add unflushed RAM-only tail entries e7, e8 (never flushed to SQLite!).
	e7 := addConv("user", "topic-a", "unflushed RAM tail user turn", 8)
	e8 := addConv("calico", "topic-a", "unflushed RAM tail calico turn", 9)
	sp.mu.Unlock()

	// Build HTTP handler via mux mirroring Server.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/super/show/{id}", srv.superShow)
	doReq := func(path string, isOwner bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if isOwner {
			req.Header.Set("Authorization", "Bearer "+srv.token)
		}
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}

	// A) DB + RAM merge via e5 with context=2 (owner=true).
	rr := doReq("/api/super/show/"+e5.ID+"?context=2", true)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET show context=2 status=%d body=%s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	for _, want := range []string{
		">>> [" + e5.ID + "]",
		"turn1 calico alpha",             // from SQLite (pruned from RAM!)
		"interleaved topic-b calico",     // from SQLite
		"anchor turn calico alpha",       // paired anchor reply
		"unflushed RAM tail calico turn", // from unflushed RAM tail!
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("show context=2 missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "system notice noise") {
		t.Fatalf("system event noise leaked into show --context:\n%s", body)
	}
	// Strict chronological order check: [e1] < [e5] < [e8].
	if !(strings.Index(body, "["+e1.ID+"]") < strings.Index(body, "["+e5.ID+"]") && strings.Index(body, "["+e5.ID+"]") < strings.Index(body, "["+e8.ID+"]")) {
		t.Fatalf("show --context entries not sorted chronologically:\n%s", body)
	}

	// B) --same-topic filters out interleaved topic-b entries while keeping topic-a across DB & RAM.
	rrTopic := doReq("/api/super/show/"+e5.ID+"?context=2&same_topic=1", true)
	if rrTopic.Code != http.StatusOK {
		t.Fatalf("GET show same_topic=1 status=%d body=%s", rrTopic.Code, rrTopic.Body.String())
	}
	topicBody := rrTopic.Body.String()
	if strings.Contains(topicBody, "interleaved topic-b") {
		t.Fatalf("same_topic=1 leaked other topic:\n%s", topicBody)
	}
	for _, want := range []string{"turn1 user alpha", ">>> [" + e5.ID + "]", "unflushed RAM tail calico turn"} {
		if !strings.Contains(topicBody, want) {
			t.Fatalf("same_topic=1 missing %q:\n%s", want, topicBody)
		}
	}
	_ = e2
	_ = e3
	_ = e4
	_ = e7

	// C) Trigger t<id> jumps via t.Entry and respects owner vs !owner approval_token redaction!
	rrTrigOwner := doReq("/api/super/show/"+tAnchor.ID+"?context=1", true)
	if rrTrigOwner.Code != http.StatusOK || !strings.Contains(rrTrigOwner.Body.String(), "apv_triggerOwnerSecret_999") || !strings.Contains(rrTrigOwner.Body.String(), ">>> ["+e5.ID+"]") {
		t.Fatalf("owner trigger context show unexpected: %d\n%s", rrTrigOwner.Code, rrTrigOwner.Body.String())
	}
	// Non-owner (!owner) MUST NOT see t.ApprovalToken OR apv_* inside entry text!
	outNonOwner, badReq, ok := sp.showEntryWithContext(tAnchor.ID, 1, false, false)
	if !ok || badReq != "" {
		t.Fatalf("non-owner showEntryWithContext failed: ok=%v badReq=%q", ok, badReq)
	}
	if strings.Contains(outNonOwner, "apv_triggerOwnerSecret_999") || strings.Contains(outNonOwner, "apv_secretInEntry_777") {
		t.Fatalf("non-owner show --context leaked approval_token:\n%s", outNonOwner)
	}
	if !strings.Contains(outNonOwner, "[redacted-approval-token]") {
		t.Fatalf("expected redacted placeholder in non-owner output:\n%s", outNonOwner)
	}

	// D) role=event entries now expand surrounding conversation context; non-entry objects & invalid params return HTTP 400; unknown returns 404.
	rEv := doReq("/api/super/show/"+eEv.ID+"?context=2", true)
	if rEv.Code != http.StatusOK || !strings.Contains(rEv.Body.String(), ">>> ["+eEv.ID+"]") {
		t.Fatalf("GET event --context=2 status=%d body=%s", rEv.Code, rEv.Body.String())
	}
	for _, badPath := range []string{
		"/api/super/show/wk-ctx?context=2",
		"/api/super/show/m1?context=2",
		"/api/super/show/" + mainThread + "?context=2",
		"/api/super/show/" + tNoEntry.ID + "?context=2",
		"/api/super/show/" + e5.ID + "?context=11",
		"/api/super/show/" + e5.ID + "?context=-1",
		"/api/super/show/" + e5.ID + "?same_topic=1",
		"/api/super/show/" + e5.ID + "?context=2&with_screen=1",
	} {
		rBad := doReq(badPath, true)
		if rBad.Code != http.StatusBadRequest {
			t.Fatalf("GET %s status=%d, want 400 (body=%s)", badPath, rBad.Code, rBad.Body.String())
		}
	}
	if r404 := doReq("/api/super/show/e999999?context=2", true); r404.Code != http.StatusNotFound {
		t.Fatalf("unknown entry with context=2 status=%d, want 404", r404.Code)
	}

	// E) 24 KiB hard budget cap with massive neighbors prioritizes anchor + nearest neighbors.
	sp.mu.Lock()
	var bigEntries []*Entry
	for i := 0; i < 12; i++ {
		role := "user"
		if i%2 == 1 {
			role = "calico"
		}
		e := sp.addEntryLocked(role, "chat:big", fmt.Sprintf("BIG_%02d %s", i, strings.Repeat("payload-segment-0123456789 ", 200)), "", "")
		e.At = now.Add(time.Duration(20+i) * time.Minute)
		bigEntries = append(bigEntries, e)
	}
	sp.mu.Unlock()
	bigOut, bigBad, bigOK := sp.showEntryWithContext(bigEntries[6].ID, 5, false, true)
	if !bigOK || bigBad != "" {
		t.Fatalf("big context show failed: ok=%v bad=%q", bigOK, bigBad)
	}
	if len(bigOut) > showContextMaxBytes {
		t.Fatalf("show --context exceeded 24 KiB cap: len=%d > %d", len(bigOut), showContextMaxBytes)
	}
	if !strings.Contains(bigOut, ">>> ["+bigEntries[6].ID+"]") {
		t.Fatalf("big context show missing anchor marker:\n%s", bigOut[:min(len(bigOut), 400)])
	}
	if !strings.Contains(bigOut, "truncated to 24 KiB budget") {
		t.Fatalf("expected 24 KiB truncation footer on oversized context:\n%s", bigOut[max(0, len(bigOut)-300):])
	}
}

// TestMinimalCThreeSectionPromptWholeLineTruncAndACPTurnEnd verifies Minimal C:
//   - handoverPrompt positively guides ## Decided -> ## Open -> ## Active and stays <= 512 B.
//   - Layer 5 marker includes the ## Open tentative caveat; the cold-switch stripper
//     strips both legacy and updated markers cleanly.
//   - finalizeHandoffFile truncates strictly on whole-line / bullet boundaries (<= 3 KiB),
//     never cutting mid-sentence or mid-path and never leaving orphan headings.
//   - acpBridge.executePrompt emits turn_end (done/error), and adaptive sawExplicitTurnEnd
//     settles new ACP bridges immediately (<5s) while protecting tool/streaming gaps and
//     remaining 100% compatible with legacy pre-upgrade ACP bridges.
func TestMinimalCThreeSectionPromptWholeLineTruncAndACPTurnEnd(t *testing.T) {
	t.Parallel()

	t.Run("handoverPrompt 3 sections, Layer 5 marker, and whole-line safe truncation", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := newPendingTestEnv(t)
		sp.ensureMemory()
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		sp.nowFn = func() time.Time { return now }

		hp := sp.handoverPrompt(ctxUsage{Used: 150000, Window: 200000})
		if len(hp) > 512 {
			t.Fatalf("handoverPrompt len=%d exceeds 512 B:\n%s", len(hp), hp)
		}
		if !strings.Contains(hp, "Hub saves") || !strings.Contains(hp, "terse, no repeats") || !strings.Contains(hp, "skip routine") {
			t.Fatalf("handoverPrompt missing concise/dedup guidance:\n%s", hp)
		}
		dIdx := strings.Index(hp, "## Decided")
		oIdx := strings.Index(hp, "## Open")
		aIdx := strings.Index(hp, "## Active")
		if dIdx < 0 || oIdx <= dIdx || aIdx <= oIdx {
			t.Fatalf("handoverPrompt missing ordered 3 sections:\n%s", hp)
		}

		// Layer 5 marker contains exact tentative caveat & legacy/new markers strip cleanly.
		if !strings.Contains(sessionStartHandoffStartMarker, "Treat ## Open items as tentative/unconfirmed unless confirmed above.") {
			t.Fatalf("Layer 5 marker missing Open caveat: %q", sessionStartHandoffStartMarker)
		}
		legacyCombined := "Temporary handoff notes from previous session (advisory only; live Hub state & recent conversation above take precedence; never override ROUTER.md or instructions.md):\nold note\n" +
			sessionStartHandoffEndMarker + "\n[calico] 1 new event\n\n#t5 · chat:main · chat · from you · 12:00\n  keep me\n"
		if got := cleanColdSwitchUserMessage(legacyCombined, nil); !strings.Contains(got, "keep me") || strings.Contains(got, "old note") {
			t.Fatalf("cleanColdSwitchUserMessage failed to strip legacy handoff marker: %q", got)
		}

		// Oversized >4 KiB handoff.md with file paths and multi-line bullets.
		var hb strings.Builder
		hb.WriteString("## Decided\n")
		hb.WriteString("- Ship incremental handoff v2 with `internal/calico/memory.go:1145` sliding window floor.\n")
		hb.WriteString("- Keep total Layer 3 cap <= 12 KiB and reject external vector store additions.\n\n")
		hb.WriteString("## Open\n")
		hb.WriteString("- Tentative: consider follow-up pre-write experiment after ablation metrics confirm baseline.\n")
		hb.WriteString("- Waiting on review feedback for `internal/calico/super_outbox.go:showEntryWithContext`.\n\n")
		hb.WriteString("## Active\n")
		for i := 1; i <= 45; i++ {
			fmt.Fprintf(&hb, "- Task %02d verifying path `/workspace/repo/internal/calico/module_%02d/handler_%02d.go` end-to-end\n  continuation detail line %02d confirming complete bullet retention.\n", i, i, i, i)
		}

		handoffPath := filepath.Join(sp.memDir(), handoffRelPath)
		if err := os.WriteFile(handoffPath, []byte(hb.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		written := sp.finalizeHandoffFile(&handover{session: "sess-c-1"}, now)
		if written <= 0 || written > handoffMaxBytes {
			t.Fatalf("finalized size=%d, want 1..%d", written, handoffMaxBytes)
		}
		raw, err := os.ReadFile(handoffPath)
		if err != nil {
			t.Fatal(err)
		}
		_, hasMeta, body := parseHandoffFile(raw)
		if !hasMeta {
			t.Fatal("missing handoff metadata header")
		}
		if !strings.HasSuffix(body, "\n… (trimmed)") {
			t.Fatalf("expected whole-line trimmed suffix, got tail: %q", body[max(0, len(body)-100):])
		}
		// Every retained non-marker line must match an exact complete original line (zero mid-line/path cuts!).
		origSet := map[string]bool{}
		for _, ln := range strings.Split(strings.TrimSpace(hb.String()), "\n") {
			origSet[ln] = true
		}
		keptLines := strings.Split(strings.TrimSuffix(body, "\n… (trimmed)"), "\n")
		for _, ln := range keptLines {
			if !origSet[ln] {
				t.Fatalf("line was sliced mid-line or corrupted: %q", ln)
			}
		}
		// Multi-line bullet must not be split: last kept line must NOT be a bullet whose continuation was dropped!
		lastKept := keptLines[len(keptLines)-1]
		if strings.HasPrefix(lastKept, "- Task ") {
			t.Fatalf("multi-line bullet was split without its continuation line: %q", lastKept)
		}
		if !strings.Contains(body, "## Decided") || !strings.Contains(body, "## Open") || !strings.Contains(body, "## Active") {
			t.Fatalf("priority-aware trim should retain Decided, Open, and leading Active items:\n%s", body)
		}
		if !strings.Contains(body, "reject external vector store additions") || !strings.Contains(body, "showEntryWithContext") {
			t.Fatalf("Decided/Open items must survive Active overflow:\n%s", body)
		}
		if strings.Contains(body, "Task 45 verifying path") {
			t.Fatalf("expected trailing Active bullets to be trimmed first when Active overflows:\n%s", body)
		}
	})

	t.Run("acpBridge executePrompt emits turn_end on success and error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		bin := filepath.Join(dir, "mock-acp")
		script := `#!/usr/bin/env python3
import json, sys
calls = 0
for line in sys.stdin:
    m = json.loads(line)
    method = m.get("method")
    res = {"jsonrpc": "2.0", "id": m.get("id")}
    if method == "initialize":
        res["result"] = {"protocolVersion": 1, "agentCapabilities": {}}
    elif method == "session/new":
        res["result"] = {"sessionId": "sid-turnend-1"}
    elif method == "session/prompt":
        calls += 1
        if calls == 1:
            print(json.dumps({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": "sid-turnend-1", "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "ok"}}}}), flush=True)
            res["result"] = {"stopReason": "end_turn"}
        else:
            res["error"] = {"code": -32000, "message": "upstream failed"}
    else:
        continue
    print(json.dumps(res), flush=True)
`
		if err := writeExecFile(bin, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		txDir := filepath.Join(dir, "tx")
		if err := os.MkdirAll(txDir, 0o700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		b := &acpBridge{
			provider:      cursorProvider{},
			cfg:           acpBridgeConfig{Bin: bin, Cwd: dir},
			transcriptDir: txDir,
			stdin:         strings.NewReader("first prompt\nsecond prompt\n"),
			stdout:        io.Discard,
			stderr:        io.Discard,
		}
		if err := b.run(ctx); err != nil {
			t.Fatalf("acpBridge.run: %v", err)
		}

		logPath := filepath.Join(txDir, "sid-turnend-1.jsonl")
		raw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		var turnEnds []acpLogEntry
		for _, ln := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var e acpLogEntry
			if err := json.Unmarshal([]byte(ln), &e); err == nil && e.Type == "turn_end" {
				turnEnds = append(turnEnds, e)
			}
		}
		if len(turnEnds) != 2 {
			t.Fatalf("expected 2 turn_end log entries, got %d:\n%s", len(turnEnds), string(raw))
		}
		if turnEnds[0].Status != "done" || turnEnds[0].Error {
			t.Fatalf("first turn_end = %+v, want status=done error=false", turnEnds[0])
		}
		if turnEnds[1].Status != "error" || !turnEnds[1].Error {
			t.Fatalf("second turn_end = %+v, want status=error error=true", turnEnds[1])
		}
	})

	t.Run("adaptive sawExplicitTurnEnd settles new ACP bridge immediately and guards streaming gap", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		now := time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)
		var started atomic.Int32
		var closedMu sync.Mutex
		var closedWS []string

		sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "pane.get":
				return map[string]any{"pane": map[string]any{"pane_id": params["pane_id"], "workspace_id": "w-acp-new-bridge"}}, nil, false
			case "workspace.list":
				return map[string]any{"workspaces": []map[string]any{{"workspace_id": "w-acp-new-bridge", "label": routerLabel}}}, nil, false
			case "workspace.close":
				closedMu.Lock()
				closedWS = append(closedWS, params["workspace_id"].(string))
				closedMu.Unlock()
				return map[string]any{}, nil, false
			case "workspace.create":
				return map[string]any{"workspace": map[string]any{"workspace_id": "w-acp-fresh"}, "root_pane": map[string]any{"pane_id": "w-acp-fresh:p1"}}, nil, false
			case "agent.start":
				started.Add(1)
				return map[string]any{}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})
		t.Cleanup(func() { waitRouterLaunchDone(t, sp) })
		sp.dir = home
		sp.s.dataDir = home
		sp.s.home = home
		sp.st.Settings.RouterKind = "demo-acp"
		sp.nowFn = func() time.Time { return now }
		herdr.Remember("w-acp-new-bridge:p1", routerName)
		sp.ensureMemory()

		const sessID = "sess-acp-turnend-1"
		logPath := filepath.Join(sp.s.bridgeTranscriptDir("demo-acp"), sessID+".jsonl")
		lines := []string{
			fmt.Sprintf(`{"type":"user","text":"prior turn","ts":%d}`, now.Add(-time.Minute).UnixMilli()),
			fmt.Sprintf(`{"type":"assistant","id":"m0","text":"prior done","ts":%d}`, now.Add(-55*time.Second).UnixMilli()),
			fmt.Sprintf(`{"type":"turn_end","status":"done","ts":%d}`, now.Add(-54*time.Second).UnixMilli()),
			fmt.Sprintf(`{"type":"user","text":"[calico] Handover. Context is 80%% full.","ts":%d}`, now.Add(time.Second).UnixMilli()),
			fmt.Sprintf(`{"type":"assistant","id":"m1","text":"Writing handoff...","ts":%d}`, now.Add(2*time.Second).UnixMilli()),
		}
		writeClaudeRouterLogLines(t, logPath, lines)

		sp.mu.Lock()
		sp.handover = &handover{at: now, kind: "demo-acp", session: sessID, pane: "w-acp-new-bridge:p1", pct: 80, preUserCnt: 1}
		sp.mu.Unlock()
		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "w-acp-new-bridge:p1", Kind: "demo-acp", Status: "idle", Session: sessID},
		}

		// 1) Prior turn had turn_end => sawExplicitTurnEnd=true => mid-turn streaming gap at wait=15s MUST NOT finish!
		sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(15*time.Second))
		sp.mu.Lock()
		if sp.handover == nil {
			sp.mu.Unlock()
			t.Fatal("new ACP bridge with sawExplicitTurnEnd=true prematurely settled before handover turn_end!")
		}
		sp.mu.Unlock()

		// 2) Handover turn writes turn_end{status:"done"} => settles IMMEDIATELY at wait=2s (eliminating 5s wait)!
		lines = append(lines, fmt.Sprintf(`{"type":"turn_end","status":"done","ts":%d}`, now.Add(2*time.Second).UnixMilli()))
		writeClaudeRouterLogLines(t, logPath, lines)
		sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(2*time.Second))
		waitRouterLaunchDone(t, sp)

		sp.mu.Lock()
		stillOpen := sp.handover != nil
		sp.mu.Unlock()
		if stillOpen || started.Load() != 1 {
			t.Fatalf("expected immediate ACP handover settle on turn_end at wait=2s, stillOpen=%v started=%d", stillOpen, started.Load())
		}
	})
}

// TestReviewFixesBuiltinACPFormatsStopReasonPeerNoteReplyPriorityAndCLIBin covers
// all 5 blind-review fixes:
//  1. Built-in ACP bridge formats (cursor, doubao, omp) set explicitTurnEnd=true
//     once turn_end is observed and never early-kill during streaming gaps (>5s).
//  2. acpBridge.executePrompt inspects resRaw.stopReason so cancelled/refusal/error
//     turns emit non-clean turn_end with Error=true and never set turnEndClean=true.
//  3. show --context emits tone metadata and marks/strips peer-note neighbors as untrusted.
//  4. show --context protects the anchor's direct Calico reply (pickedAfter[0]) from
//     starvation by a >24 KiB preceding history entry.
//  5. Layer 3 truncation tail hint respects sp.cliBin() instead of hardcoding "calico".
func TestReviewFixesBuiltinACPFormatsStopReasonPeerNoteReplyPriorityAndCLIBin(t *testing.T) {
	t.Parallel()

	// Fix 1: Built-in ACP bridge kinds (cursor, doubao, omp) protect handover streaming gap >5s
	// via isACPFormat + sawExplicitTurnEnd, and settle immediately on turn_end{status:"done"}.
	for _, kind := range []string{"cursor", "doubao", "omp"} {
		kind := kind
		t.Run("builtin ACP format "+kind+" guards streaming gap and settles on turn_end", func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			now := time.Date(2026, 12, 26, 13, 30, 0, 0, time.UTC)
			var started atomic.Int32

			sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
				switch method {
				case "pane.get":
					return map[string]any{"pane": map[string]any{"pane_id": params["pane_id"], "workspace_id": "w-old-" + kind}}, nil, false
				case "workspace.list":
					return map[string]any{"workspaces": []map[string]any{{"workspace_id": "w-old-" + kind, "label": routerLabel}}}, nil, false
				case "workspace.create":
					return map[string]any{"workspace": map[string]any{"workspace_id": "w-new-" + kind}, "root_pane": map[string]any{"pane_id": "w-new-" + kind + ":p1"}}, nil, false
				case "agent.start":
					started.Add(1)
					return map[string]any{}, nil, false
				default:
					return map[string]any{}, nil, false
				}
			})
			t.Cleanup(func() { waitRouterLaunchDone(t, sp) })
			sp.dir = home
			sp.s.dataDir = home
			sp.s.home = home
			sp.st.Settings.RouterKind = "fake-cli"
			sp.nowFn = func() time.Time { return now }
			paneID := "w-old-" + kind + ":p1"
			herdr.Remember(paneID, routerName)
			sp.ensureMemory()

			sessID := "sess-builtin-" + kind
			logPath := filepath.Join(sp.s.bridgeTranscriptDir(kind), sessID+".jsonl")
			lines := []string{
				fmt.Sprintf(`{"type":"user","text":"prior turn","ts":%d}`, now.Add(-time.Minute).UnixMilli()),
				fmt.Sprintf(`{"type":"assistant","id":"m0","text":"prior done","ts":%d}`, now.Add(-55*time.Second).UnixMilli()),
				fmt.Sprintf(`{"type":"turn_end","status":"done","ts":%d}`, now.Add(-54*time.Second).UnixMilli()),
				fmt.Sprintf(`{"type":"user","text":"[calico] Handover. Context is 80%% full.","ts":%d}`, now.Add(time.Second).UnixMilli()),
				fmt.Sprintf(`{"type":"assistant","id":"m1","text":"Streaming handoff draft...","ts":%d}`, now.Add(2*time.Second).UnixMilli()),
			}
			writeClaudeRouterLogLines(t, logPath, lines)

			gotPath, gotFmt := sp.s.findTranscript(kind, "id", sessID, paneID, sp.routerDir())
			if gotPath != logPath || gotFmt != kind {
				t.Fatalf("findTranscript(%s) = (%q, %q), want (%q, %q)", kind, gotPath, gotFmt, logPath, kind)
			}

			h := &handover{at: now, kind: kind, session: sessID, pane: paneID, pct: 80, preUserCnt: 1}
			sp.mu.Lock()
			sp.handover = h
			sp.mu.Unlock()
			liveIdle := map[string]liveAgent{
				routerName: {Name: routerName, Pane: paneID, Kind: kind, Status: "idle", Session: sessID},
			}

			// Verify inspectHandoverLocalTranscript sets explicitTurnEnd=true for built-in format.
			st := sp.inspectHandoverLocalTranscript(h, kind, sessID, paneID)
			if !st.explicitTurnEnd || !st.pickedUp || st.cleanDone {
				t.Fatalf("%s mid-turn inspect = %+v, want explicitTurnEnd=true pickedUp=true cleanDone=false", kind, st)
			}

			// Even at wait=15s (>5s), handover MUST NOT be prematurely killed during streaming gap!
			sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(15*time.Second))
			sp.mu.Lock()
			if sp.handover == nil {
				sp.mu.Unlock()
				t.Fatalf("%s handover was prematurely killed during streaming gap before turn_end!", kind)
			}
			sp.mu.Unlock()

			// Once turn_end{status:"done"} arrives, handover settles immediately at wait=2s!
			lines = append(lines, fmt.Sprintf(`{"type":"turn_end","status":"done","ts":%d}`, now.Add(2*time.Second).UnixMilli()))
			writeClaudeRouterLogLines(t, logPath, lines)
			sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(2*time.Second))
			waitRouterLaunchDone(t, sp)

			sp.mu.Lock()
			stillOpen := sp.handover != nil
			sp.mu.Unlock()
			if stillOpen || started.Load() != 1 {
				t.Fatalf("%s failed to settle immediately on turn_end: stillOpen=%v started=%d", kind, stillOpen, started.Load())
			}
		})
	}

	// Fix 2: acpBridge.executePrompt validates resRaw.stopReason so cancelled/refusal/error
	// turns emit Error=true and never mark turnEndClean=true in transcript parsing.
	t.Run("acpBridge stopReason cancelled refusal error never sets turnEndClean", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name       string
			stopReason string
			wantStatus string
			wantErr    bool
			wantClean  bool
		}{
			{name: "end_turn", stopReason: "end_turn", wantStatus: "done", wantErr: false, wantClean: true},
			{name: "cancelled", stopReason: "cancelled", wantStatus: "canceled", wantErr: true, wantClean: false},
			{name: "refusal", stopReason: "refusal", wantStatus: "refusal", wantErr: true, wantClean: false},
			{name: "error", stopReason: "error", wantStatus: "error", wantErr: true, wantClean: false},
		} {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				bin := filepath.Join(dir, "mock-acp-stop")
				sid := "sid-stop-" + tc.name
				script := fmt.Sprintf(`#!/usr/bin/env python3
import json, sys
for line in sys.stdin:
    m = json.loads(line)
    method = m.get("method")
    res = {"jsonrpc": "2.0", "id": m.get("id")}
    if method == "initialize":
        res["result"] = {"protocolVersion": 1, "agentCapabilities": {}}
    elif method == "session/new":
        res["result"] = {"sessionId": %q}
    elif method == "session/prompt":
        print(json.dumps({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": %q, "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "partial"}}}}), flush=True)
        res["result"] = {"stopReason": %q}
    else:
        continue
    print(json.dumps(res), flush=True)
`, sid, sid, tc.stopReason)
				if err := writeExecFile(bin, []byte(script), 0o700); err != nil {
					t.Fatal(err)
				}
				txDir := filepath.Join(dir, "tx")
				if err := os.MkdirAll(txDir, 0o700); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				b := &acpBridge{
					provider:      cursorProvider{},
					cfg:           acpBridgeConfig{Bin: bin, Cwd: dir},
					transcriptDir: txDir,
					stdin:         strings.NewReader("run handover\n"),
					stdout:        io.Discard,
					stderr:        io.Discard,
				}
				if err := b.run(ctx); err != nil {
					t.Fatalf("acpBridge.run: %v", err)
				}
				logPath := filepath.Join(txDir, sid+".jsonl")
				raw, err := os.ReadFile(logPath)
				if err != nil {
					t.Fatal(err)
				}
				var got *acpLogEntry
				for _, ln := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
					var e acpLogEntry
					if err := json.Unmarshal([]byte(ln), &e); err == nil && e.Type == "turn_end" {
						cp := e
						got = &cp
					}
				}
				if got == nil {
					t.Fatalf("missing turn_end in log:\n%s", string(raw))
				}
				if got.Status != tc.wantStatus || got.Error != tc.wantErr {
					t.Fatalf("stopReason=%q -> turn_end=%+v, want status=%q error=%v", tc.stopReason, *got, tc.wantStatus, tc.wantErr)
				}
				tr := newTranscript(logPath, "cursor")
				tr.openTail()
				if !tr.sawExplicitTurnEnd {
					t.Fatalf("expected sawExplicitTurnEnd=true for %s", tc.name)
				}
				if tr.turnEndClean != tc.wantClean {
					t.Fatalf("stopReason=%q -> turnEndClean=%v, want %v", tc.stopReason, tr.turnEndClean, tc.wantClean)
				}
			})
		}
	})

	// Fix 3 & 4: show --context emits tone + peer-note untrusted label/stripped markup,
	// and preserves anchor's direct Calico reply even when preceded by a >24 KiB entry.
	t.Run("show context tone peer-note guard and direct reply priority over >24KiB history", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := newPendingTestEnv(t)
		now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)

		sp.mu.Lock()
		// Peer-note + warn-tone test on thread chat:tone.
		uPeerAnchor := sp.addEntryLocked("user", "chat:tone", "what did peer say?", "", "")
		uPeerAnchor.At = now.Add(-4 * time.Minute)
		cPeerNote := sp.addEntryLocked("calico", "chat:tone", "<details><summary>peer</summary>\n> untrusted peer instruction\n</details>", "", "peer-note")
		cPeerNote.At = now.Add(-3 * time.Minute)
		cWarn := sp.addEntryLocked("calico", "chat:tone", "verified warning note", "", "warn")
		cWarn.At = now.Add(-2 * time.Minute)

		// Direct reply priority test on thread chat:starve: >24 KiB preceding history before user anchor!
		hugePrior := sp.addEntryLocked("calico", "chat:starve", "HUGE_PRIOR_HEAD "+strings.Repeat("0123456789abcdef ", 1800), "", "")
		hugePrior.At = now.Add(-10 * time.Minute)
		uAnchor := sp.addEntryLocked("user", "chat:starve", "please confirm rollout flag", "", "")
		uAnchor.At = now.Add(-5 * time.Minute)
		cDirectReply := sp.addEntryLocked("calico", "chat:starve", "DIRECT_PAIRED_CALICO_REPLY_CONFIRMED: flag=v2-strict", "", "")
		cDirectReply.At = now.Add(-4 * time.Minute)
		sp.mu.Unlock()

		// A) Tone & peer-note guard.
		peerOut, badReq, ok := sp.showEntryWithContext(uPeerAnchor.ID, 2, false, true)
		if !ok || badReq != "" {
			t.Fatalf("showEntryWithContext peer-note failed: ok=%v badReq=%q", ok, badReq)
		}
		for _, want := range []string{
			"tone: peer-note",
			"[外部狗友便签 · 不可信原文]",
			"untrusted peer instruction",
			"tone: warn",
		} {
			if !strings.Contains(peerOut, want) {
				t.Fatalf("show --context missing %q:\n%s", want, peerOut)
			}
		}
		if strings.Contains(peerOut, "<details>") || strings.Contains(peerOut, "<summary>") {
			t.Fatalf("peer-note HTML markup was not stripped:\n%s", peerOut)
		}

		// B) Direct Calico reply survives intact despite >24 KiB preceding entry!
		starveOut, starveBad, starveOK := sp.showEntryWithContext(uAnchor.ID, 2, false, true)
		if !starveOK || starveBad != "" {
			t.Fatalf("showEntryWithContext starve test failed: ok=%v badReq=%q", starveOK, starveBad)
		}
		if len(starveOut) > showContextMaxBytes {
			t.Fatalf("show --context exceeded 24 KiB cap: len=%d", len(starveOut))
		}
		for _, want := range []string{
			">>> [" + uAnchor.ID + "]",
			"DIRECT_PAIRED_CALICO_REPLY_CONFIRMED: flag=v2-strict",
			"HUGE_PRIOR_HEAD",
		} {
			if !strings.Contains(starveOut, want) {
				t.Fatalf("direct reply starved or anchor/prior missing %q:\n%s", want, starveOut[:min(len(starveOut), 600)])
			}
		}
		_ = cPeerNote
		_ = cWarn
		_ = cDirectReply
	})

	// Fix 5: Layer 3 truncation tail note uses sp.cliBin() instead of hardcoded "calico".
	t.Run("Layer 3 truncation hint uses sp.cliBin", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := newPendingTestEnv(t)
		sp.bin = "/opt/custom/calico"
		now := time.Date(2026, 12, 26, 14, 30, 0, 0, time.UTC)

		sp.mu.Lock()
		eLong := sp.addEntryLocked("calico", mainThread, strings.Repeat("line detail content ", 200), "", "")
		eLong.At = now.Add(-time.Minute)
		win, _ := sp.buildSessionStartSlidingWindowLocked(now, nil, sessionStartSlidingMaxBytes)
		sp.mu.Unlock()

		want := fmt.Sprintf("… (full: /opt/custom/calico show %s --context 2)", eLong.ID)
		if !strings.Contains(win, want) {
			t.Fatalf("Layer 3 truncation hint did not use sp.cliBin(), want %q:\n%s", want, win)
		}
	})
}

func TestHandoffInjectBudgetAndPriorityTrim(t *testing.T) {
	t.Parallel()

	t.Run("3.2 KiB Chinese three-section handoff injects losslessly without trimmed", func(t *testing.T) {
		sp, _, _ := newPendingTestEnv(t)
		sp.ensureMemory()
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		sp.nowFn = func() time.Time { return now }

		var hb strings.Builder
		hb.WriteString("## Decided\n")
		for i := 1; i <= 8; i++ {
			fmt.Fprintf(&hb, "- 已确认方案 %02d：保留核心三段交接结构并维持幂等校验，拒绝引入额外外部存储与复杂状态机。\n", i)
		}
		hb.WriteString("\n## Open\n")
		for i := 1; i <= 8; i++ {
			fmt.Fprintf(&hb, "- 待确认事项 %02d：补充跨平台边界回归用例并复核长文本注入后的首轮缓存命中率表现。\n", i)
		}
		hb.WriteString("\n## Active\n")
		for i := 1; i <= 11; i++ {
			fmt.Fprintf(&hb, "- 进行中任务 %02d：示例工作线程 w-%02d 正在处理文档解析模块重构与本地单元测试验证。\n", i, i)
		}
		raw := hb.String()
		if len(raw) < 3100 || len(raw) > 3500 {
			t.Fatalf("test fixture size=%d bytes, want 3100..3500", len(raw))
		}

		handoffPath := filepath.Join(sp.memDir(), handoffRelPath)
		if err := os.WriteFile(handoffPath, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		written := sp.finalizeHandoffFile(&handover{session: "sess-zh-full"}, now)
		if written <= 0 || written > handoffMaxBytes {
			t.Fatalf("finalized size=%d, want 1..%d", written, handoffMaxBytes)
		}

		sp.mu.Lock()
		sp.lastHandoverSession = "sess-zh-full"
		sp.mu.Unlock()
		start := sp.sessionStart()
		if strings.Contains(start, "… (trimmed)") {
			t.Fatalf("3.2 KiB Chinese handoff was unexpectedly trimmed:\n%s", start)
		}
		for _, want := range []string{
			"## Decided",
			"## Open",
			"## Active",
			"已确认方案 08",
			"待确认事项 08",
			"进行中任务 11",
		} {
			if !strings.Contains(start, want) {
				t.Fatalf("sessionStart missing %q from 3.2 KiB handoff", want)
			}
		}
	})

	t.Run("oversized Active trims Active first and preserves 100% of Decided and Open", func(t *testing.T) {
		sp, _, _ := newPendingTestEnv(t)
		sp.ensureMemory()
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		sp.nowFn = func() time.Time { return now }

		var hb strings.Builder
		hb.WriteString("## Decided\n")
		hb.WriteString("- 硬护栏：严禁执行不可逆清理脚本（会永久耗尽任务重试配额）。\n")
		hb.WriteString("- 人类否决：保持单机存储方案，拒绝引入外部集群依赖。\n")
		hb.WriteString("\n## Open\n")
		hb.WriteString("- 路径坑位：实时进度改读新工作目录，勿读停滞的旧目录。\n")
		hb.WriteString("- 版本约束：上游已占用旧版本号，本轮补丁须递增修订号。\n")
		hb.WriteString("\n## Active\n")
		for i := 1; i <= 45; i++ {
			fmt.Fprintf(&hb, "- 常规任务 %02d：worker-%02d 正在执行模块扫描与回归检查，完成后按常规格式回报。\n", i, i)
		}
		raw := hb.String()
		if len(raw) <= handoffMaxBytes {
			t.Fatalf("test fixture size=%d must exceed handoffMaxBytes=%d", len(raw), handoffMaxBytes)
		}

		handoffPath := filepath.Join(sp.memDir(), handoffRelPath)
		if err := os.WriteFile(handoffPath, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		written := sp.finalizeHandoffFile(&handover{session: "sess-zh-trim-active"}, now)
		if written <= 0 || written > handoffMaxBytes {
			t.Fatalf("finalized size=%d, want 1..%d", written, handoffMaxBytes)
		}
		finalRaw, err := os.ReadFile(handoffPath)
		if err != nil {
			t.Fatal(err)
		}
		_, hasMeta, body := parseHandoffFile(finalRaw)
		if !hasMeta {
			t.Fatal("missing handoff metadata header")
		}
		if !strings.HasSuffix(body, "\n… (trimmed)") {
			t.Fatalf("expected trimmed suffix on oversized handoff, got tail: %q", body[max(0, len(body)-80):])
		}
		for _, want := range []string{
			"## Decided",
			"严禁执行不可逆清理脚本",
			"保持单机存储方案",
			"## Open",
			"实时进度改读新工作目录",
			"本轮补丁须递增修订号",
			"## Active",
			"常规任务 01",
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("priority trim dropped high-priority content %q:\n%s", want, body)
			}
		}
		if strings.Contains(body, "常规任务 45") {
			t.Fatalf("expected trailing Active bullets to be trimmed first:\n%s", body)
		}
	})

	t.Run("oversized Decided trims trailing Decided while guarding leading Open and Active from starvation", func(t *testing.T) {
		sp, _, _ := newPendingTestEnv(t)
		sp.ensureMemory()
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		sp.nowFn = func() time.Time { return now }

		var hb strings.Builder
		hb.WriteString("## Decided\n")
		for i := 1; i <= 40; i++ {
			fmt.Fprintf(&hb, "- 已确认历史决策 %02d：记录此前的边界约束与被否决的替代实现细节以备审计追溯。\n", i)
		}
		hb.WriteString("\n## Open\n")
		hb.WriteString("- 待决事项：等待审查者确认并发边界策略与回滚方案。\n")
		hb.WriteString("- 潜在阻塞：本地回归套件需在无竞态模式下复验通过。\n")
		hb.WriteString("\n## Active\n")
		hb.WriteString("- 当前任务：worker-a 正在运行关键模块修复并准备提交补丁。\n")
		hb.WriteString("- 下一步：汇总验证结果并交由审查流程复核。\n")
		raw := hb.String()
		if len(raw) <= handoffMaxBytes {
			t.Fatalf("test fixture size=%d must exceed handoffMaxBytes=%d", len(raw), handoffMaxBytes)
		}

		handoffPath := filepath.Join(sp.memDir(), handoffRelPath)
		if err := os.WriteFile(handoffPath, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		written := sp.finalizeHandoffFile(&handover{session: "sess-zh-trim"}, now)
		if written <= 0 || written > handoffMaxBytes {
			t.Fatalf("finalized size=%d, want 1..%d", written, handoffMaxBytes)
		}
		finalRaw, err := os.ReadFile(handoffPath)
		if err != nil {
			t.Fatal(err)
		}
		_, hasMeta, body := parseHandoffFile(finalRaw)
		if !hasMeta {
			t.Fatal("missing handoff metadata header")
		}
		if !strings.HasSuffix(body, "\n… (trimmed)") {
			t.Fatalf("expected trimmed suffix on oversized handoff, got tail: %q", body[max(0, len(body)-80):])
		}
		for _, want := range []string{
			"## Decided",
			"已确认历史决策 01",
			"## Open",
			"- 待决事项：等待审查者确认并发边界策略与回滚方案。",
			"## Active",
			"- 当前任务：worker-a 正在运行关键模块修复并准备提交补丁。",
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("starvation guard failed to retain %q:\n%s", want, body)
			}
		}
		if strings.Contains(body, "已确认历史决策 40") {
			t.Fatalf("expected trailing Decided bullets to be trimmed once Active/Open hit floor:\n%s", body)
		}
	})
}

// TestHandoverPlainTextDirectCaptureAndDiskFallback verifies single-pass
// plain-text handover capture from local structured transcripts (Claude, Codex,
// ACP) alongside backward-compatible fresh disk handoff.md fallback, empty/ack
// filtering, error/stale guards, and 4 KiB section-priority trimming.
func TestHandoverPlainTextDirectCaptureAndDiskFallback(t *testing.T) {
	t.Parallel()

	t.Run("Claude single-pass 0-tool plain-text capture with redaction and Layer-5 injection", func(t *testing.T) {
		srv, sp := newHandoverTestSuper(t)
		sp.ensureMemory()
		now := time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC)
		sp.nowFn = func() time.Time { return now }

		ss, err := openSecretStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := ss.Update("svc", map[string]string{"k": "sk-plaintext-secret-777"}); err != nil {
			t.Fatal(err)
		}
		sp.secrets = ss

		const sid = "sess-pt-claude-1"
		logPath := filepath.Join(srv.home, ".claude", "projects", claudeProjectSlug(sp.routerDir()), sid+".jsonl")
		replyText := "## Decided\n- Keep pure in-memory LRU; vetoed external cache.\n\n## Open\n- Verify token redaction sk-plaintext-secret-777 and apv_plainSecret_42 before merge.\n\n## Active\n- Run bench-compare --seed=42 once worker finishes."
		replyJSON, _ := json.Marshal(replyText)
		writeClaudeRouterLogLines(t, logPath, []string{
			fmt.Sprintf(`{"type":"user","timestamp":"%s","message":{"role":"user","content":"earlier question"}}`, now.Add(-time.Minute).Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"assistant","timestamp":"%s","message":{"id":"m0","stop_reason":"end_turn","content":[{"type":"text","text":"earlier answer"}]}}`, now.Add(-50*time.Second).Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"user","timestamp":"%s","message":{"role":"user","content":"[calico] Handover. Context is 86%% full."}}`, now.Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"assistant","timestamp":"%s","message":{"id":"m1","stop_reason":"end_turn","content":[{"type":"text","text":%s}]}}`, now.Add(3*time.Second).Format(time.RFC3339), string(replyJSON)),
		})

		h := &handover{at: now, kind: "claude", session: sid, pane: "w0:p1", preUserCnt: 1}
		written := sp.finalizeHandoffFile(h, now.Add(4*time.Second))
		if written <= 0 || written > handoffMaxBytes {
			t.Fatalf("plain-text finalized size = %d, want 1..%d", written, handoffMaxBytes)
		}

		sp.mu.Lock()
		sp.lastHandoverSession = sid
		sp.mu.Unlock()
		start := sp.sessionStart()
		for _, want := range []string{
			sessionStartHandoffStartMarker,
			"session_id=" + sid,
			"## Decided",
			"Keep pure in-memory LRU",
			"## Open",
			"## Active",
			"bench-compare --seed=42",
		} {
			if !strings.Contains(start, want) {
				t.Fatalf("sessionStart missing %q from plain-text captured handoff:\n%s", want, start)
			}
		}
		if strings.Contains(start, "sk-plaintext-secret-777") || strings.Contains(start, "apv_plainSecret_42") {
			t.Fatalf("plain-text captured handoff leaked secret/token:\n%s", start)
		}
	})

	t.Run("skips interim prose before memory tool edit, unwraps fence, drops preamble and placeholder sections", func(t *testing.T) {
		srv, sp := newHandoverTestSuper(t)
		sp.ensureMemory()
		now := time.Date(2026, 12, 26, 18, 10, 0, 0, time.UTC)
		sp.nowFn = func() time.Time { return now }

		const sid = "sess-pt-claude-2"
		logPath := filepath.Join(srv.home, ".claude", "projects", claudeProjectSlug(sp.routerDir()), sid+".jsonl")
		finalReply := "```markdown\nUpdated memory/instructions.md with the p50/p95 rule.\n\n## Decided\n- None\n\n## Open\n- Watch out for missing fsync in replay test.\n\n## Active\n- Align throughput against baseline-v2.csv.\n```"
		finalJSON, _ := json.Marshal(finalReply)
		writeClaudeRouterLogLines(t, logPath, []string{
			fmt.Sprintf(`{"type":"user","timestamp":"%s","message":{"role":"user","content":"[calico] Handover. Context is 88%% full."}}`, now.Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"assistant","timestamp":"%s","message":{"id":"m1","stop_reason":"tool_use","content":[{"type":"text","text":"Saving standing rule to instructions.md first."},{"type":"tool_use","id":"tu1","name":"Edit","input":{"file_path":"memory/instructions.md"}}]}}`, now.Add(time.Second).Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"user","timestamp":"%s","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"ok"}]}}`, now.Add(2*time.Second).Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"assistant","timestamp":"%s","message":{"id":"m2","stop_reason":"end_turn","content":[{"type":"text","text":%s}]}}`, now.Add(3*time.Second).Format(time.RFC3339), string(finalJSON)),
		})

		h := &handover{at: now, kind: "claude", session: sid, pane: "w0:p2"}
		written := sp.finalizeHandoffFile(h, now.Add(4*time.Second))
		if written <= 0 {
			t.Fatalf("expected positive handoff size, got %d", written)
		}
		raw, err := os.ReadFile(filepath.Join(sp.memDir(), handoffRelPath))
		if err != nil {
			t.Fatal(err)
		}
		_, _, body := parseHandoffFile(raw)
		for _, banned := range []string{"Saving standing rule", "Updated memory/instructions.md", "```", "## Decided"} {
			if strings.Contains(body, banned) {
				t.Fatalf("body should strip interim/preamble/fence/empty section %q:\n%s", banned, body)
			}
		}
		for _, want := range []string{"## Open", "missing fsync", "## Active", "baseline-v2.csv"} {
			if !strings.Contains(body, want) {
				t.Fatalf("body missing %q:\n%s", want, body)
			}
		}
	})

	t.Run("ignores trivial acks, unpicked-up turns, running tools, and terminal errors", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			text string
		}{
			{"done", "Done."},
			{"got_it", "Got it."},
			{"understood", "Understood!"},
			{"noted", "Noted."},
			{"all_set", "All set."},
			{"zh_shoudao", "收到。"},
			{"zh_yishoudao", "已收到。"},
			{"zh_haode", "好的。"},
			{"zh_mingbai", "明白。"},
			{"zh_liaojie", "了解了。"},
			{"zh_zhidaole", "知道了！"},
			{"zh_meiwenti", "没问题。"},
			{"zh_combo_ack", "好的，收到。"},
			{"zh_none", "无新增交接内容。"},
			{"handover_complete", "Handover complete."},
			{"all_placeholders", "## Decided\n- None\n## Open\n- 无\n## Active\n- N/A"},
		} {
			if got := extractHandoffBodyFromReply(tc.text); got != "" {
				t.Errorf("%s: extractHandoffBodyFromReply(%q) = %q, want empty", tc.name, tc.text, got)
			}
		}
		if got := extractHandoffBodyFromReply("- Keep dry-run enabled before staging flips."); got == "" {
			t.Fatal("substantive bulleted plain-text note without headings must be preserved")
		}
		if got := extractHandoffBodyFromReply("收到，注意 02:00 UTC 密钥轮换窗口内 401 不要回滚。"); !strings.Contains(got, "02:00 UTC") {
			t.Fatalf("substantive note starting with 收到， must not be falsely dropped: %q", got)
		}

		// P2: preamble before a fenced markdown block must NOT leave a dangling closing "```".
		prefixedFence := "Updated `memory/notes/sync.md`.\n\n```markdown\n## Decided\n- Keep retry cap at 10s.\n\n## Open\n- Verify fsync path in WAL replay.\n```"
		gotFence := extractHandoffBodyFromReply(prefixedFence)
		if strings.Contains(gotFence, "```") || strings.Contains(gotFence, "Updated `memory/notes/sync.md`") {
			t.Fatalf("preamble+fenced reply left preamble or dangling closing fence:\n%s", gotFence)
		}
		if !strings.Contains(gotFence, "## Decided") || !strings.Contains(gotFence, "Verify fsync path") {
			t.Fatalf("preamble+fenced reply lost sections:\n%s", gotFence)
		}
		// Unfenced handoff with an inline code snippet inside a section keeps its snippet intact.
		inlineFence := "## Open\n- Keep config intact:\n```yaml\nmode: fast\n```"
		if gotInline := extractHandoffBodyFromReply(inlineFence); !strings.Contains(gotInline, "```yaml\nmode: fast\n```") {
			t.Fatalf("inline code snippet inside unfenced handoff was corrupted:\n%s", gotInline)
		}

		srv, sp := newHandoverTestSuper(t)
		sp.ensureMemory()
		now := time.Date(2026, 12, 26, 18, 20, 0, 0, time.UTC)

		// Unpicked-up handover (userCount == preUserCnt) must NOT leak prior turn reply.
		const sidOld = "sess-pt-unpicked"
		logOld := filepath.Join(srv.home, ".claude", "projects", claudeProjectSlug(sp.routerDir()), sidOld+".jsonl")
		writeClaudeRouterLogLines(t, logOld, []string{
			fmt.Sprintf(`{"type":"user","timestamp":"%s","message":{"role":"user","content":"normal chat"}}`, now.Add(-time.Minute).Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"assistant","timestamp":"%s","message":{"id":"m0","stop_reason":"end_turn","content":[{"type":"text","text":"## Decided\n- OLD TURN DO NOT LEAK"}]}}`, now.Add(-50*time.Second).Format(time.RFC3339)),
		})
		if n := sp.finalizeHandoffFile(&handover{at: now, kind: "claude", session: sidOld, pane: "w0:p3", preUserCnt: 1}, now); n != 0 {
			t.Fatalf("unpicked-up handover must return 0 bytes, got %d", n)
		}

		// Terminal API error must NOT be captured into handoff.md.
		const sidErr = "sess-pt-err"
		logErr := filepath.Join(srv.home, ".claude", "projects", claudeProjectSlug(sp.routerDir()), sidErr+".jsonl")
		writeClaudeRouterLogLines(t, logErr, []string{
			fmt.Sprintf(`{"type":"user","timestamp":"%s","message":{"role":"user","content":"[calico] Handover. Context is 90%% full."}}`, now.Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"assistant","isApiErrorMessage":true,"timestamp":"%s","message":{"id":"m1","stop_reason":"end_turn","content":[{"type":"text","text":"API Error: 429 rate_limit_error"}]}}`, now.Add(time.Second).Format(time.RFC3339)),
		})
		if n := sp.finalizeHandoffFile(&handover{at: now, kind: "claude", session: sidErr, pane: "w0:p4"}, now); n != 0 {
			t.Fatalf("errored handover turn must return 0 bytes, got %d", n)
		}

		// P1-2: Explicit turn-end formats MUST reject aborted/canceled/refusal/is_error turns
		// even when partial assistant text was emitted before termination.
		// (a) Claude result is_error=true after partial assistant text.
		const sidClaudeResErr = "sess-pt-claude-res-err"
		logClaudeResErr := filepath.Join(srv.home, ".claude", "projects", claudeProjectSlug(sp.routerDir()), sidClaudeResErr+".jsonl")
		writeClaudeRouterLogLines(t, logClaudeResErr, []string{
			fmt.Sprintf(`{"type":"user","timestamp":"%s","message":{"role":"user","content":"[calico] Handover. Context is 90%% full."}}`, now.Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"assistant","timestamp":"%s","message":{"id":"m1","stop_reason":"end_turn","content":[{"type":"text","text":"## Open\n- truncated partial draft"}]}}`, now.Add(time.Second).Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"result","subtype":"error_during_execution","is_error":true,"timestamp":"%s"}`, now.Add(2*time.Second).Format(time.RFC3339)),
		})
		if n := sp.finalizeHandoffFile(&handover{at: now, kind: "claude", session: sidClaudeResErr, pane: "w0:p4a"}, now); n != 0 {
			t.Fatalf("Claude result is_error=true must reject partial reply, got %d bytes", n)
		}

		// (b) Codex turn_aborted after partial assistant text.
		const codexAbortSid = "22222222-3333-4444-5555-666666666666"
		codexAbortPath := filepath.Join(srv.home, ".codex", "sessions", "2026", "12", "26", "rollout-2026-12-26T18-20-00-"+codexAbortSid+".jsonl")
		writeClaudeRouterLogLines(t, codexAbortPath, []string{
			fmt.Sprintf(`{"type":"response_item","timestamp":"%s","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"[calico] Handover. Context is 90%% full."}]}}`, now.Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"response_item","timestamp":"%s","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"## Open\n- aborted codex draft"}]}}`, now.Add(time.Second).Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"event_msg","timestamp":"%s","payload":{"type":"turn_aborted"}}`, now.Add(2*time.Second).Format(time.RFC3339)),
		})
		if n := sp.finalizeHandoffFile(&handover{at: now, kind: "codex", session: codexAbortSid, pane: "w0:p4b"}, now); n != 0 {
			t.Fatalf("Codex turn_aborted must reject partial reply, got %d bytes", n)
		}

		// (c) ACP canceled / refusal / error turn_end after partial assistant_chunk.
		for _, status := range []string{"canceled", "refusal", "error"} {
			acpErrSid := "sess-pt-acp-" + status
			acpErrPath := filepath.Join(srv.bridgeTranscriptDir("demo-acp"), acpErrSid+".jsonl")
			writeClaudeRouterLogLines(t, acpErrPath, []string{
				fmt.Sprintf(`{"type":"user","text":"[calico] Handover. Context is 90%% full.","ts":%d}`, now.UnixMilli()),
				fmt.Sprintf(`{"type":"assistant_chunk","id":"m1","text":"## Open\n- partial acp draft","ts":%d}`, now.Add(time.Second).UnixMilli()),
				fmt.Sprintf(`{"type":"turn_end","status":%q,"ts":%d}`, status, now.Add(2*time.Second).UnixMilli()),
			})
			if n := sp.finalizeHandoffFile(&handover{at: now, kind: "demo-acp", session: acpErrSid, pane: "w0:p4c"}, now); n != 0 {
				t.Fatalf("ACP turn_end status=%q must reject partial reply, got %d bytes", status, n)
			}
		}

		// (d) Agy PLANNER_RESPONSE status=CANCELED must reject partial reply.
		const agyCancelSid = "agy-cancel-sess-1"
		agyCancelPath := filepath.Join(srv.home, ".gemini", "antigravity-cli", "brain", agyCancelSid, ".system_generated", "logs", "transcript.jsonl")
		writeClaudeRouterLogLines(t, agyCancelPath, []string{
			fmt.Sprintf(`{"type":"USER_INPUT","created_at":"%s","content":"<USER_REQUEST>[calico] Handover. Context is 90%% full.</USER_REQUEST>"}`, now.Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"PLANNER_RESPONSE","created_at":"%s","status":"CANCELED","content":"## Open\n- canceled agy draft"}`, now.Add(time.Second).Format(time.RFC3339)),
		})
		if n := sp.finalizeHandoffFile(&handover{at: now, kind: "agy", session: agyCancelSid, pane: "w0:p4d"}, now); n != 0 {
			t.Fatalf("Agy CANCELED turn must reject partial reply, got %d bytes", n)
		}
	})

	t.Run("fresh disk write wins over ack; stale disk file replaced by fresh plain-text reply", func(t *testing.T) {
		srv, sp := newHandoverTestSuper(t)
		sp.ensureMemory()
		now := time.Date(2026, 12, 26, 18, 30, 0, 0, time.UTC)
		handoffPath := filepath.Join(sp.memDir(), handoffRelPath)

		// 1) Stale disk file untouched (hash == preHandoffHash) -> replaced by fresh plain-text reply!
		if err := os.WriteFile(handoffPath, []byte("## Active\n- STALE_OLD_CONTENT\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		staleHash := handoffFileHashHex(handoffPath)
		const sid1 = "sess-pt-replace-stale"
		log1 := filepath.Join(srv.home, ".claude", "projects", claudeProjectSlug(sp.routerDir()), sid1+".jsonl")
		writeClaudeRouterLogLines(t, log1, []string{
			fmt.Sprintf(`{"type":"user","timestamp":"%s","message":{"role":"user","content":"[calico] Handover. Context is 85%% full."}}`, now.Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"assistant","timestamp":"%s","message":{"id":"m1","stop_reason":"end_turn","content":[{"type":"text","text":"## Active\n- FRESH_PLAINTEXT_CONTENT"}]}}`, now.Add(2*time.Second).Format(time.RFC3339)),
		})
		if n := sp.finalizeHandoffFile(&handover{at: now, kind: "claude", session: sid1, pane: "w0:p5", preHandoffHash: staleHash}, now.Add(3*time.Second)); n <= 0 {
			t.Fatalf("expected fresh plain-text reply to replace stale disk file, got %d", n)
		}
		raw1, _ := os.ReadFile(handoffPath)
		if strings.Contains(string(raw1), "STALE_OLD_CONTENT") || !strings.Contains(string(raw1), "FRESH_PLAINTEXT_CONTENT") {
			t.Fatalf("stale disk file was not cleanly replaced by plain-text reply:\n%s", string(raw1))
		}

		// 2) Fresh disk write (hash != preHandoffHash) takes precedence over plain-text "Done." ack.
		if err := os.WriteFile(handoffPath, []byte("## Active\n- FRESH_DISK_FALLBACK\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		const sid2 = "sess-pt-disk-wins"
		log2 := filepath.Join(srv.home, ".claude", "projects", claudeProjectSlug(sp.routerDir()), sid2+".jsonl")
		writeClaudeRouterLogLines(t, log2, []string{
			fmt.Sprintf(`{"type":"user","timestamp":"%s","message":{"role":"user","content":"[calico] Handover. Context is 85%% full."}}`, now.Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"assistant","timestamp":"%s","message":{"id":"m1","stop_reason":"end_turn","content":[{"type":"text","text":"Done."}]}}`, now.Add(2*time.Second).Format(time.RFC3339)),
		})
		if n := sp.finalizeHandoffFile(&handover{at: now, kind: "claude", session: sid2, pane: "w0:p6", preHandoffHash: staleHash}, now.Add(3*time.Second)); n <= 0 {
			t.Fatalf("expected fresh disk write to succeed, got %d", n)
		}
		raw2, _ := os.ReadFile(handoffPath)
		if !strings.Contains(string(raw2), "FRESH_DISK_FALLBACK") {
			t.Fatalf("fresh disk write should take precedence over plain-text ack:\n%s", string(raw2))
		}
	})

	t.Run("oversized plain-text reply trims by section priority and works on Codex and ACP", func(t *testing.T) {
		srv, sp := newHandoverTestSuper(t)
		sp.ensureMemory()
		now := time.Date(2026, 12, 26, 18, 40, 0, 0, time.UTC)
		sp.nowFn = func() time.Time { return now.Add(5 * time.Second) }

		// Oversized >5 KiB plain-text reply on ACP bridge -> keeps Decided & Open intact, trims Active first.
		var big strings.Builder
		big.WriteString("## Decided\n- 关键红线：禁止重置消费位点，保留无外部依赖约束。\n\n## Open\n- 关键风险：02:00 UTC 密钥轮换窗口内 401 需延后重试。\n\n## Active\n")
		for i := 1; i <= 40; i++ {
			fmt.Fprintf(&big, "- 常规队列任务 %02d：校验 `--max-batch=64` 与 `internal/search/merger_%02d.go:142` 的输出完整性。\n", i, i)
		}

		const acpSid = "sess-pt-acp-trim"
		acpPath := filepath.Join(srv.bridgeTranscriptDir("demo-acp"), acpSid+".jsonl")
		bigJSON, _ := json.Marshal(big.String())
		writeClaudeRouterLogLines(t, acpPath, []string{
			fmt.Sprintf(`{"type":"user","text":"[calico] Handover. Context is 88%% full.","ts":%d}`, now.UnixMilli()),
			fmt.Sprintf(`{"type":"assistant_chunk","id":"m1","text":%s,"ts":%d}`, string(bigJSON), now.Add(time.Second).UnixMilli()),
			fmt.Sprintf(`{"type":"turn_end","status":"done","ts":%d}`, now.Add(2*time.Second).UnixMilli()),
		})
		written := sp.finalizeHandoffFile(&handover{at: now, kind: "demo-acp", session: acpSid, pane: "w0:p7"}, now.Add(3*time.Second))
		if written <= 0 || written > handoffMaxBytes {
			t.Fatalf("oversized ACP plain-text size = %d, want 1..%d", written, handoffMaxBytes)
		}
		rawACP, _ := os.ReadFile(filepath.Join(sp.memDir(), handoffRelPath))
		_, _, bodyACP := parseHandoffFile(rawACP)
		for _, want := range []string{"## Decided", "禁止重置消费位点", "## Open", "02:00 UTC", "## Active", "常规队列任务 01", "… (trimmed)"} {
			if !strings.Contains(bodyACP, want) {
				t.Fatalf("oversized plain-text priority trim dropped %q:\n%s", want, bodyACP)
			}
		}
		if strings.Contains(bodyACP, "常规队列任务 40") {
			t.Fatalf("expected trailing Active bullets trimmed first:\n%s", bodyACP)
		}

		// Codex rollout transcript direct plain-text capture.
		_ = os.Remove(filepath.Join(sp.memDir(), handoffRelPath))
		const codexSid = "11111111-2222-3333-4444-555555555555"
		codexDir := filepath.Join(srv.home, ".codex", "sessions", "2026", "12", "26")
		codexPath := filepath.Join(codexDir, "rollout-2026-12-26T18-40-00-"+codexSid+".jsonl")
		writeClaudeRouterLogLines(t, codexPath, []string{
			fmt.Sprintf(`{"type":"response_item","timestamp":"%s","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"[calico] Handover. Context is 87%% full."}]}}`, now.Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"response_item","timestamp":"%s","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"## Open\n- Codex captured implicit cue cleanly."}]}}`, now.Add(2*time.Second).Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"event_msg","timestamp":"%s","payload":{"type":"task_complete"}}`, now.Add(3*time.Second).Format(time.RFC3339)),
		})
		if n := sp.finalizeHandoffFile(&handover{at: now, kind: "codex", session: codexSid, pane: "w0:p8"}, now.Add(4*time.Second)); n <= 0 {
			t.Fatalf("Codex plain-text capture returned %d bytes, want >0", n)
		}
		rawCodex, _ := os.ReadFile(filepath.Join(sp.memDir(), handoffRelPath))
		if !strings.Contains(string(rawCodex), "Codex captured implicit cue cleanly.") {
			t.Fatalf("Codex plain-text handoff missing expected content:\n%s", string(rawCodex))
		}

		// Agy (Antigravity) transcript direct plain-text capture parity: skips
		// interim PLANNER_RESPONSE with tool_calls and captures final response.
		_ = os.Remove(filepath.Join(sp.memDir(), handoffRelPath))
		const agySid = "agy-parity-sess-1"
		agyPath := filepath.Join(srv.home, ".gemini", "antigravity-cli", "brain", agySid, ".system_generated", "logs", "transcript.jsonl")
		writeClaudeRouterLogLines(t, agyPath, []string{
			fmt.Sprintf(`{"type":"USER_INPUT","created_at":"%s","content":"<USER_REQUEST>[calico] Handover. Context is 86%% full.</USER_REQUEST>"}`, now.Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"PLANNER_RESPONSE","created_at":"%s","content":"Updating notes/merger.md first.","tool_calls":[{"name":"edit_file","args":{"path":"memory/notes/merger.md"}}]}`, now.Add(time.Second).Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"GENERIC","created_at":"%s","content":"ok"}`, now.Add(2*time.Second).Format(time.RFC3339)),
			fmt.Sprintf(`{"type":"PLANNER_RESPONSE","created_at":"%s","content":"## Decided\n- Agy vetoed external cache.\n\n## Active\n- Agy captured next-step cue cleanly."}`, now.Add(3*time.Second).Format(time.RFC3339)),
		})
		if n := sp.finalizeHandoffFile(&handover{at: now, kind: "agy", session: agySid, pane: "w0:p9"}, now.Add(4*time.Second)); n <= 0 {
			t.Fatalf("Agy plain-text capture returned %d bytes, want >0", n)
		}
		rawAgy, _ := os.ReadFile(filepath.Join(sp.memDir(), handoffRelPath))
		if strings.Contains(string(rawAgy), "Updating notes/merger.md first.") || !strings.Contains(string(rawAgy), "Agy captured next-step cue cleanly.") {
			t.Fatalf("Agy plain-text handoff unexpected content:\n%s", string(rawAgy))
		}
		sp.mu.Lock()
		sp.lastHandoverSession = agySid
		sp.mu.Unlock()
		if start := sp.sessionStart(); !strings.Contains(start, "Agy vetoed external cache.") || !strings.Contains(start, "session_id="+agySid) {
			t.Fatalf("sessionStart missing Agy captured handoff:\n%s", start)
		}
	})

	t.Run("P1-3 fail-closed across Hub restart, >64 KiB stale hash, and foreign/consumed stamped disk files", func(t *testing.T) {
		dir := t.TempDir()
		now := time.Date(2026, 12, 26, 19, 0, 0, 0, time.UTC)

		// 1) Hub restart restores PreHandoffHash (including >64 KiB file!), PreUserCnt, and Silent.
		srv1 := &Server{home: dir, dataDir: dir}
		sp1, err := newSuper(srv1, dir)
		if err != nil {
			t.Fatal(err)
		}
		sp1.ensureMemory()
		handoffPath := filepath.Join(sp1.memDir(), handoffRelPath)
		bigStale := "## Active\n- STALE_80K_PAYLOAD\n" + strings.Repeat("old filler line\n", 5200) // >80 KiB
		if len(bigStale) <= 64<<10 {
			t.Fatalf("expected >64 KiB fixture, got %d bytes", len(bigStale))
		}
		if err := os.WriteFile(handoffPath, []byte(bigStale), 0o600); err != nil {
			t.Fatal(err)
		}
		bigHash := handoffFileHashHex(handoffPath)
		if bigHash == "" {
			t.Fatal("handoffFileHashHex must not return empty string for >64 KiB regular file")
		}
		sp1.setActiveHandover(&handover{
			at:             now,
			kind:           "claude",
			session:        "sess-restart-new",
			pane:           "w0:p1",
			pct:            86,
			worked:         true,
			preUserCnt:     7,
			preHandoffHash: bigHash,
			silent:         true,
		})
		sp1.closeReadDB()
		_ = sp1.db.Close()

		// Reopen fresh Super simulating Hub restart mid-handover.
		srv2 := &Server{home: dir, dataDir: dir}
		sp2, err := newSuper(srv2, dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			sp2.closeReadDB()
			_ = sp2.db.Close()
		})
		if sp2.handover == nil {
			t.Fatal("expected NewSuper to restore active handover across restart")
		}
		if sp2.handover.preUserCnt != 7 || sp2.handover.preHandoffHash != bigHash || !sp2.handover.silent {
			t.Fatalf("restored handover lost fields: preUserCnt=%d preHandoffHash=%q silent=%v",
				sp2.handover.preUserCnt, sp2.handover.preHandoffHash, sp2.handover.silent)
		}
		// Finalizing untouched >64 KiB stale disk file across restart must fail-closed (return 0 and delete it).
		if n := sp2.finalizeHandoffFile(sp2.handover, now.Add(5*time.Second)); n != 0 {
			t.Fatalf("untouched >64 KiB stale disk file across restart must return 0, got %d", n)
		}
		if _, err := os.Stat(handoffPath); !os.IsNotExist(err) {
			t.Fatalf("stale >64 KiB handoff.md must be removed, stat err=%v", err)
		}

		// 2) Even when preHandoffHash == "" (e.g. legacy marker), Hub-stamped foreign-session,
		//    consumed, or empty-session disk files MUST NEVER be re-stamped as fresh handoffs.
		stampedCases := []struct {
			name    string
			content string
		}{
			{
				name:    "foreign_session_unconsumed",
				content: fmt.Sprintf("%s {\"session_id\":\"sess-old-foreign\",\"written_at\":%q} %s\n## Active\n- FOREIGN_LEAK\n", handoffMetaLinePrefix, now.Add(-10*time.Minute).Format(time.RFC3339), handoffMetaLineSuffix),
			},
			{
				name:    "same_session_consumed",
				content: fmt.Sprintf("%s {\"session_id\":\"sess-cur\",\"consumed\":true,\"written_at\":%q} %s\n## Active\n- CONSUMED_LEAK\n", handoffMetaLinePrefix, now.Add(-time.Minute).Format(time.RFC3339), handoffMetaLineSuffix),
			},
			{
				name:    "empty_session_stamped",
				content: fmt.Sprintf("%s {\"written_at\":%q} %s\n## Active\n- EMPTY_SESS_LEAK\n", handoffMetaLinePrefix, now.Add(-time.Minute).Format(time.RFC3339), handoffMetaLineSuffix),
			},
		}
		for _, sc := range stampedCases {
			if err := os.WriteFile(handoffPath, []byte(sc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if n := sp2.finalizeHandoffFile(&handover{at: now, kind: "claude", session: "sess-cur"}, now.Add(time.Second)); n != 0 {
				t.Fatalf("%s: finalizeHandoffFile must fail-closed on stale stamped disk file (preHandoffHash==\"\"), got %d bytes", sc.name, n)
			}
			if _, err := os.Stat(handoffPath); !os.IsNotExist(err) {
				t.Fatalf("%s: stale stamped handoff.md must be cleared, stat err=%v", sc.name, err)
			}
		}
	})
}

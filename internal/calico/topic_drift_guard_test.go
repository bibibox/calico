package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestReplyReRespectsExplicitTopicAndPreservesContinuation(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Now().UTC().Truncate(time.Second)

	sp.mu.Lock()
	// 1) Untagged user entry: accepts a brand-new --topic cleanly.
	uUntagged := sp.addEntryLocked("user", mainThread, "Please check this alert", "", "")
	// 2) Explicitly tagged user entry (Topic Alpha) + untagged child reply quoting it.
	uAlpha := sp.addEntryLocked("user", mainThread, "Investigate login latency", "", "")
	uAlpha.Topic = "Topic Alpha"
	uAlphaChild := sp.addEntryReLocked("user", mainThread, "Also check timeout config", "", "", &Quote{Entry: uAlpha.ID, Who: "你", Text: uAlpha.Text})
	tChatAlpha := sp.ingestLocked("chat", mainThread, "you", uAlpha.Text, "", "", uAlpha.ID)
	tChatAlpha.Topic = "Topic Alpha"
	tChatAlpha.Status = "delivered"

	// 3) Worker in Topic Alpha (without OriginEntry) + real report trigger and hidden turn trigger.
	sp.st.Workers["wk-alpha"] = &Worker{
		ID:        "w-alpha",
		Name:      "wk-alpha",
		Kind:      "claude",
		Thread:    mainThread,
		Topic:     "Topic Alpha",
		Status:    "done",
		CreatedAt: now.Add(-2 * time.Minute),
	}
	tHiddenWorkerAlpha := sp.ingestLocked("worker", mainThread, "wk-alpha", "worker wk-alpha finished turn", "", "", "wk-alpha")
	tHiddenWorkerAlpha.Status = "delivered"
	tHiddenWorkerAlpha.Meta = map[string]string{
		triggerMetaWorkerID: "w-alpha",
		triggerMetaKind:     workerTriggerTurn,
		triggerMetaSummary:  "finished turn",
	}

	// 4) Timer trigger carrying Topic Alpha.
	tTimerAlpha := sp.ingestLocked("timer", mainThread, "timer", "nightly alpha check", "", "", "m1")
	tTimerAlpha.Topic = "Topic Alpha"
	tTimerAlpha.Status = "delivered"

	// 5) Cold SQLite entry in Topic Cold (evicted outside 600-entry hot window).
	uCold := &Entry{ID: "e9000", Role: "user", Thread: mainThread, Topic: "Topic Cold", Text: "Old cold message", At: now.Add(-3 * time.Hour)}
	if err := upsertEntryData(env.db, uCold); err != nil {
		sp.mu.Unlock()
		t.Fatal(err)
	}
	// Mark Topic Alpha closed to verify a branched reply (--topic Topic Beta) does not revive it.
	sp.st.ClosedTopics = map[string]string{cleanClosedTopicKey("Topic Alpha"): uAlphaChild.ID}
	sp.mu.Unlock()

	if err := sp.Report("wk-alpha", "checked"); err != nil {
		t.Fatalf("Report wk-alpha: %v", err)
	}
	sp.mu.Lock()
	tWorkerAlpha := sp.st.Triggers[len(sp.st.Triggers)-1]
	tWorkerAlpha.Status = "delivered"
	sp.mu.Unlock()

	// A) Untagged entry accepts new --topic with no warning and backbinds source.
	rNew, warnNew := sp.ReplyWithTopic(mainThread, "Created a fresh topic.", uUntagged.ID, nil, false, nil, SourceMeta{}, false, "Fresh Topic")
	if warnNew != "" || rNew.Topic != "Fresh Topic" {
		t.Fatalf("untagged reply = (topic=%q, warn=%q), want (Fresh Topic, empty)", rNew.Topic, warnNew)
	}
	sp.mu.Lock()
	if got := sp.findEntryLocked(uUntagged.ID); got == nil || got.Topic != "Fresh Topic" {
		sp.mu.Unlock()
		t.Fatalf("untagged entry not backbound: %+v", got)
	}
	sp.mu.Unlock()

	// B) Replying to Topic Alpha with explicit --topic Topic Beta respects Topic Beta
	//    with no warning, preserves Re provenance, leaves uAlpha untouched, and does not revive closed Topic Alpha.
	rBranch, warnBranch := sp.ReplyWithTopic(mainThread, "Spinning off Topic Beta.", uAlpha.ID, nil, false, nil, SourceMeta{}, false, "Topic Beta")
	if warnBranch != "" || rBranch.Topic != "Topic Beta" {
		t.Fatalf("branched reply = (topic=%q, warn=%q), want (Topic Beta, empty)", rBranch.Topic, warnBranch)
	}
	if rBranch.Re == nil || rBranch.Re.Entry != uAlpha.ID {
		t.Fatalf("branched reply lost --re provenance: %+v", rBranch.Re)
	}
	sp.mu.Lock()
	if got := sp.findEntryLocked(uAlpha.ID); got == nil || got.Topic != "Topic Alpha" {
		sp.mu.Unlock()
		t.Fatalf("uAlpha topic overwritten: %+v", got)
	}
	if _, stillClosed := sp.st.ClosedTopics[cleanClosedTopicKey("Topic Alpha")]; !stillClosed {
		sp.mu.Unlock()
		t.Fatalf("branched reply in Topic Beta falsely revived closed Topic Alpha")
	}
	sp.mu.Unlock()

	// C) Replying to untagged child of Topic Alpha with explicit --topic Topic Beta respects
	//    Topic Beta on the reply without hijacking the untagged child away from Topic Alpha.
	rChild, warnChild := sp.ReplyWithTopic(mainThread, "Branch off child.", uAlphaChild.ID, nil, false, nil, SourceMeta{}, false, "Topic Beta")
	if warnChild != "" || rChild.Topic != "Topic Beta" {
		t.Fatalf("child branch = (topic=%q, warn=%q), want (Topic Beta, empty)", rChild.Topic, warnChild)
	}
	sp.mu.Lock()
	if got := sp.findEntryLocked(uAlphaChild.ID); got == nil || got.Topic != "" {
		sp.mu.Unlock()
		t.Fatalf("untagged child inheriting Topic Alpha must not be hijacked: %+v", got)
	}
	sp.mu.Unlock()

	// D) Case-variant of the same topic normalizes to canonical casing with NO warning.
	rCase, warnCase := sp.ReplyWithTopic(mainThread, "Same topic lowercase.", uAlpha.ID, nil, false, nil, SourceMeta{}, false, "topic alpha")
	if warnCase != "" || rCase.Topic != "Topic Alpha" {
		t.Fatalf("case-variant reply = (topic=%q, warn=%q), want (Topic Alpha, empty)", rCase.Topic, warnCase)
	}

	// E) Omitting --topic keeps stored Entry.Topic empty and dynamically inherits Topic Alpha.
	rOmit, warnOmit := sp.ReplyWithTopic(mainThread, "No topic flag.", uAlpha.ID, nil, false, nil, SourceMeta{}, false, "")
	if warnOmit != "" || rOmit.Topic != "" {
		t.Fatalf("omitted-topic reply = (topic=%q, warn=%q), want (empty, empty)", rOmit.Topic, warnOmit)
	}
	if eff := sp.effectiveEntryTopicDisplay(rOmit); eff != "Topic Alpha" {
		t.Fatalf("omitted-topic reply effective topic = %q, want Topic Alpha", eff)
	}

	// F) Trigger references (chat, worker report, hidden worker event, timer) and cold SQLite entry:
	//    explicit --topic is respected cleanly (no topic-lock warning); omitting --topic continues
	//    the target's topic whenever a visible quote or timer topic is resolved.
	for _, tc := range []struct {
		name           string
		reID           string
		want           string
		expectReWarn   bool
		checkInherited bool
	}{
		{"chat-trigger", tChatAlpha.ID, "Topic Alpha", false, true},
		{"worker-trigger", "#" + tWorkerAlpha.ID, "Topic Alpha", false, true},
		{"hidden-worker-trigger", tHiddenWorkerAlpha.ID, "Topic Alpha", true, false},
		{"timer-trigger", tTimerAlpha.ID, "Topic Alpha", false, true},
		{"cold-entry", uCold.ID, "Topic Cold", false, true},
	} {
		repExp, warnExp := sp.ReplyWithTopic(mainThread, "Explicit "+tc.name, tc.reID, nil, false, nil, SourceMeta{}, false, "Topic Beta")
		if repExp.Topic != "Topic Beta" {
			t.Fatalf("%s explicit: topic = %q, want Topic Beta (warn=%q)", tc.name, repExp.Topic, warnExp)
		}
		if strings.Contains(warnExp, "already belongs to topic") {
			t.Fatalf("%s explicit: unexpected topic-lock warn=%q", tc.name, warnExp)
		}
		if !tc.expectReWarn && warnExp != "" {
			t.Fatalf("%s explicit: unexpected warn=%q", tc.name, warnExp)
		}
		if tc.checkInherited {
			repCont, warnCont := sp.ReplyWithTopic(mainThread, "Continue "+tc.name, tc.reID, nil, false, nil, SourceMeta{}, false, "")
			if warnCont != "" {
				t.Fatalf("%s continue: unexpected warn=%q", tc.name, warnCont)
			}
			if eff := sp.effectiveEntryTopicDisplay(repCont); eff != tc.want {
				t.Fatalf("%s continue: effective topic = %q, want %q", tc.name, eff, tc.want)
			}
		}
	}

	// G) Unquoted reply (no --re) can still freely start a new topic.
	rStandalone, warnStandalone := sp.ReplyWithTopic(mainThread, "Standalone new topic.", "", nil, false, nil, SourceMeta{}, false, "Topic Beta")
	if warnStandalone != "" || rStandalone.Topic != "Topic Beta" {
		t.Fatalf("standalone reply = (topic=%q, warn=%q), want (Topic Beta, empty)", rStandalone.Topic, warnStandalone)
	}

	// H) HTTP /api/super/reply honors explicit --topic cleanly with no lock warning.
	rec := env.call(http.MethodPost, "/api/super/reply", map[string]any{
		"re":    uAlpha.ID,
		"topic": "Topic Gamma",
		"text":  "HTTP reply check.",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/super/reply = %d: %s", rec.Code, rec.Body)
	}
	var httpResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &httpResp); err != nil {
		t.Fatal(err)
	}
	if httpResp["topic"] != "Topic Gamma" {
		t.Fatalf("HTTP reply topic = %v, want Topic Gamma", httpResp["topic"])
	}
	if w, _ := httpResp["warning"].(string); w != "" {
		t.Fatalf("HTTP reply warning = %q, want empty", w)
	}
}

func newSpawnTopicTestEnv(t *testing.T) (*Super, func(path string, body map[string]any) (int, map[string]any)) {
	t.Helper()
	dir := t.TempDir()
	workDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	localBin := filepath.Join(dir, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeExecFile(filepath.Join(localBin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Settings.WorkerKind = "claude"
	st.Settings.WorkerCwd = workDir

	var mu sync.Mutex
	var wsSeq int
	mockDial := func(ctx context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go func() {
			defer c2.Close()
			rd := bufio.NewReader(c2)
			line, err := rd.ReadBytes('\n')
			if err != nil {
				return
			}
			var req struct {
				ID     string `json:"id"`
				Method string `json:"method"`
			}
			if json.Unmarshal(line, &req) != nil {
				return
			}
			var res any
			mu.Lock()
			switch req.Method {
			case "workspace.create":
				wsSeq++
				res = map[string]any{
					"workspace": map[string]any{"workspace_id": fmt.Sprintf("w%d", wsSeq)},
					"root_pane": map[string]any{"pane_id": fmt.Sprintf("w%d:p1", wsSeq)},
				}
			case "workspace.list":
				res = map[string]any{"workspaces": []any{}}
			case "pane.list":
				res = map[string]any{"panes": []any{}}
			case "agent.list":
				res = map[string]any{"agents": []any{}}
			default:
				res = map[string]any{"ok": true}
			}
			mu.Unlock()
			resp, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
			_, _ = c2.Write(append(resp, '\n'))
		}()
		return c1, nil
	}

	herdr := newHerdr(filepath.Join(dir, "mock-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = mockDial
	srv := &Server{herdr: herdr, token: "test-tok", home: dir, web: fstest.MapFS{}, auths: newAuth(db, "test-tok")}
	sp := &Super{s: srv, db: db, dir: dir, bin: "calico", st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	mux := http.NewServeMux()
	srv.superRoutes(mux)

	postJSON := func(path string, body map[string]any) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	return sp, postJSON
}

func TestSpawnOriginRespectsExplicitTopicAndInheritsWhenOmitted(t *testing.T) {
	t.Parallel()
	sp, postJSON := newSpawnTopicTestEnv(t)

	// Seed: untagged entry, tagged Topic Alpha entry + untagged child + triggers.
	sp.mu.Lock()
	uUntagged := sp.addEntryLocked("user", mainThread, "Untagged task", "", "")
	uAlpha := sp.addEntryLocked("user", mainThread, "Alpha work", "", "")
	uAlpha.Topic = "Topic Alpha"
	uAlphaChild := sp.addEntryReLocked("user", mainThread, "Alpha follow-up", "", "", &Quote{Entry: uAlpha.ID, Who: "你", Text: uAlpha.Text})
	tAlpha := sp.ingestLocked("chat", mainThread, "you", uAlpha.Text, "", "", uAlpha.ID)
	tAlpha.Topic = "Topic Alpha"
	tAlpha.Status = "delivered"
	tTimer := sp.ingestLocked("timer", mainThread, "timer", "Periodic alpha job", "", "", "m9")
	tTimer.Topic = "Topic Alpha"
	tTimer.Status = "delivered"
	sp.st.ClosedTopics = map[string]string{cleanClosedTopicKey("Topic Alpha"): uAlphaChild.ID}
	sp.mu.Unlock()

	// 1) Untagged --origin accepts new --topic with no warning and backbinds source.
	code, resNew := postJSON("/api/super/spawn", map[string]any{
		"name":   "wk-new",
		"origin": uUntagged.ID,
		"topic":  "Fresh Topic",
		"task":   "Handle untagged task",
	})
	if code != http.StatusAccepted || resNew["topic"] != "Fresh Topic" || resNew["warning"] != nil || resNew["origin_entry"] != uUntagged.ID {
		t.Fatalf("untagged spawn = (%d, %+v)", code, resNew)
	}
	sp.mu.Lock()
	if got := sp.findEntryLocked(uUntagged.ID); got == nil || got.Topic != "Fresh Topic" {
		sp.mu.Unlock()
		t.Fatalf("untagged origin not backbound: %+v", got)
	}
	sp.mu.Unlock()

	// 2) Explicit --origin pointing to Topic Alpha (entry, child, chat trigger, timer trigger)
	//    with explicit --topic Topic Beta respects Topic Beta while preserving origin_entry
	//    and never hijacking uAlpha / uAlphaChild or reviving closed Topic Alpha.
	for _, tc := range []struct {
		worker     string
		origin     string
		wantOrigin string
	}{
		{"wk-exp-entry", uAlpha.ID, uAlpha.ID},
		{"wk-exp-child", uAlphaChild.ID, uAlphaChild.ID},
		{"wk-exp-chat-trig", tAlpha.ID, uAlpha.ID},
		{"wk-exp-timer-trig", tTimer.ID, ""},
	} {
		code, res := postJSON("/api/super/spawn", map[string]any{
			"name":   tc.worker,
			"origin": tc.origin,
			"topic":  "Topic Beta",
			"task":   "Work for " + tc.worker,
		})
		if code != http.StatusAccepted {
			t.Fatalf("%s: status=%d body=%+v", tc.worker, code, res)
		}
		if res["topic"] != "Topic Beta" {
			t.Fatalf("%s: topic = %v, want Topic Beta (body=%+v)", tc.worker, res["topic"], res)
		}
		if warn, _ := res["warning"].(string); warn != "" {
			t.Fatalf("%s: unexpected warning = %q", tc.worker, warn)
		}
		gotOrig, _ := res["origin_entry"].(string)
		if gotOrig != tc.wantOrigin {
			t.Fatalf("%s: origin_entry = %q, want %q", tc.worker, gotOrig, tc.wantOrigin)
		}
		sp.mu.Lock()
		w := sp.st.Workers[tc.worker]
		var spawnEv *Entry
		for i := len(sp.st.Entries) - 1; i >= 0; i-- {
			e := sp.st.Entries[i]
			if e != nil && e.Role == "event" && e.Tone == "spawn" && e.Ref == tc.worker {
				spawnEv = e
				break
			}
		}
		sp.mu.Unlock()
		if w == nil || w.Topic != "Topic Beta" || w.OriginEntry != tc.wantOrigin {
			t.Fatalf("%s: worker stored = %+v, want topic=Topic Beta origin=%q", tc.worker, w, tc.wantOrigin)
		}
		if spawnEv == nil || spawnEv.Topic != "Topic Beta" {
			t.Fatalf("%s: spawn event topic = %+v, want Topic Beta", tc.worker, spawnEv)
		}
	}
	sp.mu.Lock()
	if got := sp.findEntryLocked(uAlpha.ID); got == nil || got.Topic != "Topic Alpha" {
		sp.mu.Unlock()
		t.Fatalf("uAlpha topic overwritten: %+v", got)
	}
	if got := sp.findEntryLocked(uAlphaChild.ID); got == nil || got.Topic != "" {
		sp.mu.Unlock()
		t.Fatalf("uAlphaChild hijacked from Topic Alpha: %+v", got)
	}
	if _, stillClosed := sp.st.ClosedTopics[cleanClosedTopicKey("Topic Alpha")]; !stillClosed {
		sp.mu.Unlock()
		t.Fatalf("explicit Topic Beta spawn falsely revived closed Topic Alpha")
	}
	sp.mu.Unlock()

	// 3) Case-only variant of the origin's topic canonicalizes to Topic Alpha without warning.
	code, resCase := postJSON("/api/super/spawn", map[string]any{
		"name":   "wk-case-alpha",
		"origin": uAlpha.ID,
		"topic":  "topic alpha",
		"task":   "Case-normalized continuation",
	})
	if code != http.StatusAccepted || resCase["topic"] != "Topic Alpha" || resCase["warning"] != nil {
		t.Fatalf("case-variant spawn = (%d, %+v)", code, resCase)
	}

	// 4) Omitting --topic with explicit --origin inherits Topic Alpha across all origin kinds.
	for _, tc := range []struct {
		worker string
		origin string
	}{
		{"wk-inh-entry", uAlpha.ID},
		{"wk-inh-child", uAlphaChild.ID},
		{"wk-inh-chat-trig", tAlpha.ID},
		{"wk-inh-timer-trig", tTimer.ID},
	} {
		code, res := postJSON("/api/super/spawn", map[string]any{
			"name":   tc.worker,
			"origin": tc.origin,
			"task":   "Continue work for " + tc.worker,
		})
		if code != http.StatusAccepted || res["topic"] != "Topic Alpha" || res["warning"] != nil {
			t.Fatalf("%s inherit = (%d, %+v), want Topic Alpha with no warning", tc.worker, code, res)
		}
	}

	// 5) Spawn without --origin still freely creates a fresh topic.
	code, resFree := postJSON("/api/super/spawn", map[string]any{
		"name":  "wk-free",
		"topic": "Topic Beta",
		"task":  "Independent new topic work",
	})
	if code != http.StatusAccepted || resFree["topic"] != "Topic Beta" || resFree["warning"] != nil {
		t.Fatalf("independent spawn = (%d, %+v)", code, resFree)
	}
}

func TestParallelMultiTopicSpawnAndReplySharingOneOrigin(t *testing.T) {
	t.Parallel()
	sp, postJSON := newSpawnTopicTestEnv(t)

	// One human mega-prompt spawning four parallel topics simultaneously via the same --origin.
	code, sayRes := postJSON("/api/super/say", map[string]any{
		"text": "Parallel work: 1) Auth Timeout, 2) Export Speed, 3) Cache Key, 4) Mobile Layout",
	})
	if code != http.StatusOK {
		t.Fatalf("say status=%d body=%+v", code, sayRes)
	}
	originEntryID := sayRes["entry"].(string)
	originTrigID := sayRes["trigger"].(string)
	sp.mu.Lock()
	if tr := sp.findTriggerLocked(originTrigID); tr != nil {
		tr.Status = "delivered"
	}
	sp.mu.Unlock()

	specs := []struct {
		worker string
		topic  string
	}{
		{"wk-auth", "Auth Timeout"},
		{"wk-export", "Export Speed"},
		{"wk-cache", "Cache Key"},
		{"wk-mobile", "Mobile Layout"},
	}

	type spawnOutcome struct {
		worker string
		topic  string
		code   int
		body   map[string]any
	}
	outcomes := make([]spawnOutcome, len(specs))
	startCh := make(chan struct{})
	var wg sync.WaitGroup
	for i, spec := range specs {
		wg.Add(1)
		go func(idx int, s struct{ worker, topic string }) {
			defer wg.Done()
			<-startCh
			c, b := postJSON("/api/super/spawn", map[string]any{
				"name":   s.worker,
				"origin": originTrigID,
				"topic":  s.topic,
				"task":   "Implement " + s.topic,
			})
			outcomes[idx] = spawnOutcome{worker: s.worker, topic: s.topic, code: c, body: b}
		}(i, spec)
	}
	close(startCh)
	wg.Wait()

	for _, out := range outcomes {
		if out.code != http.StatusAccepted {
			t.Fatalf("%s: spawn status=%d body=%+v", out.worker, out.code, out.body)
		}
		if out.body["topic"] != out.topic {
			t.Fatalf("%s: spawn topic = %v, want %q (body=%+v)", out.worker, out.body["topic"], out.topic, out.body)
		}
		if out.body["origin_entry"] != originEntryID {
			t.Fatalf("%s: origin_entry = %v, want %q", out.worker, out.body["origin_entry"], originEntryID)
		}
		if warn, _ := out.body["warning"].(string); warn != "" {
			t.Fatalf("%s: unexpected warning = %q", out.worker, warn)
		}
	}

	// Verify the shared origin entry was backbound once to one of the four topics (never corrupted).
	sp.mu.Lock()
	origEnt := sp.findEntryLocked(originEntryID)
	sp.mu.Unlock()
	if origEnt == nil || origEnt.Topic == "" {
		t.Fatalf("shared origin entry was not backbound: %+v", origEnt)
	}
	firstBoundTopic := origEnt.Topic

	// Follow-up spawn omitting --topic with the same --origin inherits the origin's bound topic.
	code, inhRes := postJSON("/api/super/spawn", map[string]any{
		"name":   "wk-followup",
		"origin": originTrigID,
		"task":   "Follow up on first bound topic",
	})
	if code != http.StatusAccepted || inhRes["topic"] != firstBoundTopic || inhRes["origin_entry"] != originEntryID {
		t.Fatalf("omitted-topic follow-up spawn = (%d, %+v), want topic=%q origin=%q", code, inhRes, firstBoundTopic, originEntryID)
	}

	// Per-topic dispatch receipts referencing the same mega-prompt trigger all keep their own topic.
	for _, spec := range specs {
		code, rBody := postJSON("/api/super/reply", map[string]any{
			"re":    originTrigID,
			"topic": spec.topic,
			"text":  "Dispatched " + spec.worker + " for " + spec.topic,
		})
		if code != http.StatusOK || rBody["topic"] != spec.topic || rBody["warning"] != nil {
			t.Fatalf("dispatch reply for %s = (%d, %+v)", spec.topic, code, rBody)
		}
	}

	// Pick a worker whose topic differs from firstBoundTopic: verify its report trigger routes
	// both omitted-topic replies and follow-up spawns to THAT worker's topic (not firstBoundTopic).
	var otherSpec struct{ worker, topic string }
	for _, spec := range specs {
		if spec.topic != firstBoundTopic {
			otherSpec = spec
			break
		}
	}
	if err := sp.Report(otherSpec.worker, "done "+otherSpec.topic); err != nil {
		t.Fatalf("Report(%s): %v", otherSpec.worker, err)
	}
	sp.mu.Lock()
	repTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	repTrig.Status = "delivered"
	sp.mu.Unlock()

	// 1) Reply to otherSpec's report omitting --topic inherits otherSpec.topic (not firstBoundTopic).
	code, repOmit := postJSON("/api/super/reply", map[string]any{
		"re":   repTrig.ID,
		"text": otherSpec.worker + " finished cleanly.",
	})
	if code != http.StatusOK || repOmit["warning"] != nil {
		t.Fatalf("report reply (omit topic) = (%d, %+v)", code, repOmit)
	}
	repOmitID := repOmit["entry"].(string)
	sp.mu.Lock()
	repOmitEntry := sp.findEntryLocked(repOmitID)
	sp.mu.Unlock()
	if eff := sp.effectiveEntryTopicDisplay(repOmitEntry); eff != otherSpec.topic {
		t.Fatalf("report reply effective topic = %q, want %q", eff, otherSpec.topic)
	}

	// 2) Follow-up spawn from otherSpec's report trigger omitting --topic inherits otherSpec.topic
	//    and keeps originEntryID provenance.
	code, childSpawn := postJSON("/api/super/spawn", map[string]any{
		"name":   "wk-verify-other",
		"origin": repTrig.ID,
		"task":   "Verify " + otherSpec.topic,
	})
	if code != http.StatusAccepted || childSpawn["topic"] != otherSpec.topic || childSpawn["origin_entry"] != originEntryID {
		t.Fatalf("follow-up spawn from worker report = (%d, %+v), want topic=%q origin=%q", code, childSpawn, otherSpec.topic, originEntryID)
	}

	// 3) buildTopicGroups keeps all four topics separated, with each worker owned by its own topic
	//    and repOmitEntry grouped into otherSpec.topic rather than firstBoundTopic.
	sp.mu.Lock()
	groups := buildTopicGroups(sp.st.Entries, sp.st.Workers)
	sp.mu.Unlock()
	byTopic := map[string]SuperTopicView{}
	for _, g := range groups {
		byTopic[g.Topic] = g
	}
	for _, spec := range specs {
		g, ok := byTopic[spec.topic]
		if !ok {
			t.Fatalf("buildTopicGroups missing topic %q (got keys=%v)", spec.topic, byTopic)
		}
		if !slices.Contains(g.Workers, spec.worker) {
			t.Fatalf("topic %q missing its worker %q: workers=%v", spec.topic, spec.worker, g.Workers)
		}
		for _, other := range specs {
			if other.worker != spec.worker && g.WorkerLinks[other.worker].Owns {
				t.Fatalf("topic %q must not own sibling worker %q", spec.topic, other.worker)
			}
		}
	}
	if !slices.Contains(byTopic[otherSpec.topic].EntryIDs, repOmitID) {
		t.Fatalf("omitted-topic reply %s to %s report not grouped under %q (entries=%v)",
			repOmitID, otherSpec.worker, otherSpec.topic, byTopic[otherSpec.topic].EntryIDs)
	}
}

func TestSharedOriginWorkerProvenanceQuoteAndClosedSiblingIsolation(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Now().UTC().Truncate(time.Second)

	sp.mu.Lock()
	uShared := sp.addEntryLocked("user", mainThread, "Parallel external ask: Alpha and Beta", "", "")
	uShared.At = now.Add(-10 * time.Minute)
	uShared.Topic = "Topic Alpha"
	uShared.SourceLabel = "Group Ops"
	uShared.SourceURL = "https://example.com/threads/ops-1"

	sp.st.Workers["wk-alpha"] = &Worker{
		ID: "w-alpha", Name: "wk-alpha", Label: "Alpha Fix", Kind: "codex", Thread: mainThread,
		OriginEntry: uShared.ID, Topic: "Topic Alpha", Status: "done", CreatedAt: now.Add(-9 * time.Minute),
	}
	sp.st.Workers["wk-beta"] = &Worker{
		ID: "w-beta", Name: "wk-beta", Label: "Beta Fix", Kind: "codex", Thread: mainThread,
		OriginEntry: uShared.ID, Topic: "Topic Beta", Status: "done", CreatedAt: now.Add(-8 * time.Minute),
	}
	sp.st.Workers["wk-untagged"] = &Worker{
		ID: "w-untagged", Name: "wk-untagged", Label: "Untagged Task", Kind: "codex", Thread: mainThread,
		OriginEntry: uShared.ID, Topic: "", Status: "done", CreatedAt: now.Add(-7 * time.Minute),
	}

	tBeta := sp.ingestLocked("worker", mainThread, "wk-beta", "report from wk-beta:\nbeta done", "", "", "wk-beta")
	tBeta.Topic = "Topic Beta"
	tBeta.Meta = map[string]string{triggerMetaWorkerID: "w-beta", triggerMetaKind: workerTriggerReport}
	tUntagged := sp.ingestLocked("worker", mainThread, "wk-untagged", "report from wk-untagged:\ndone", "", "", "wk-untagged")
	tUntagged.Meta = map[string]string{triggerMetaWorkerID: "w-untagged", triggerMetaKind: workerTriggerReport}

	// Mark sibling Topic Alpha closed; none of wk-beta's replies may revive it.
	sp.st.ClosedTopics = map[string]string{cleanClosedTopicKey("Topic Alpha"): uShared.ID}
	sp.mu.Unlock()

	assertGroupedOnlyInBeta := func(label string, e *Entry) {
		t.Helper()
		if eff := sp.effectiveEntryTopicDisplay(e); eff != "Topic Beta" {
			t.Fatalf("%s: effectiveEntryTopicDisplay = %q, want Topic Beta", label, eff)
		}
		sp.mu.Lock()
		groups := buildTopicGroups(sp.st.Entries, sp.st.Workers)
		_, stillClosed := sp.st.ClosedTopics[cleanClosedTopicKey("Topic Alpha")]
		sp.mu.Unlock()
		if !stillClosed {
			t.Fatalf("%s: closed sibling Topic Alpha was falsely revived", label)
		}
		var alphaGroup, betaGroup *SuperTopicView
		for i := range groups {
			switch groups[i].Topic {
			case "Topic Alpha":
				alphaGroup = &groups[i]
			case "Topic Beta":
				betaGroup = &groups[i]
			}
		}
		if betaGroup == nil || !slices.Contains(betaGroup.EntryIDs, e.ID) {
			t.Fatalf("%s: entry %s missing from Topic Beta group (%+v)", label, e.ID, betaGroup)
		}
		if alphaGroup != nil && slices.Contains(alphaGroup.EntryIDs, e.ID) {
			t.Fatalf("%s: entry %s leaked into Topic Alpha group (%+v)", label, e.ID, alphaGroup.EntryIDs)
		}
	}

	// 1) Single-worker report turn omitting both --re and --topic backfills hq.Worker/hq.WorkerID,
	//    routes reply into Topic Beta, and keeps closed Topic Alpha archived.
	deliverRouterTurnForTest(sp, tBeta.ID)
	eAuto, warn := sp.ReplyWithTopic(mainThread, "Beta auto-provenance done.", "", nil, false, nil, SourceMeta{}, false, "")
	if warn != "" {
		t.Fatalf("auto-provenance unexpected warn: %q", warn)
	}
	if eAuto.Re == nil || eAuto.Re.Entry != uShared.ID || eAuto.Re.Worker != "wk-beta" || eAuto.Re.WorkerID != "w-beta" {
		t.Fatalf("auto-provenance Re = %+v, want Entry=%s Worker=wk-beta WorkerID=w-beta", eAuto.Re, uShared.ID)
	}
	assertGroupedOnlyInBeta("auto-omitted-topic", eAuto)

	// 2) Single-worker report turn omitting --re WITH matching --topic Topic Beta preserves hq
	//    (does not drop quote due to uShared carrying sibling Topic Alpha or external source).
	deliverRouterTurnForTest(sp, tBeta.ID)
	eWithTopic, warn := sp.ReplyWithTopic(mainThread, "Beta with explicit topic.", "", nil, false, nil, SourceMeta{}, false, "Topic Beta")
	if warn != "" {
		t.Fatalf("auto-with-topic unexpected warn: %q", warn)
	}
	if eWithTopic.Topic != "Topic Beta" || eWithTopic.Re == nil || eWithTopic.Re.Entry != uShared.ID || eWithTopic.Re.Worker != "wk-beta" || eWithTopic.Re.WorkerID != "w-beta" {
		t.Fatalf("auto-with-topic = (Topic=%q, Re=%+v), want Topic Beta + Entry=%s Worker=wk-beta", eWithTopic.Topic, eWithTopic.Re, uShared.ID)
	}
	assertGroupedOnlyInBeta("auto-with-topic", eWithTopic)

	// 3) Explicit --worker without --re or --topic (cold turn) also backfills Worker/WorkerID
	//    and keeps closed Topic Alpha archived.
	sp.mu.Lock()
	sp.routerTurnTriggers = nil
	sp.mu.Unlock()
	eExplicitW, warn := sp.ReplyWithTopicWorker(mainThread, "Beta via explicit worker.", "", "wk-beta", nil, false, nil, SourceMeta{}, false, "")
	if warn != "" {
		t.Fatalf("explicit-worker unexpected warn: %q", warn)
	}
	if eExplicitW.Re == nil || eExplicitW.Re.Entry != uShared.ID || eExplicitW.Re.Worker != "wk-beta" || eExplicitW.Re.WorkerID != "w-beta" {
		t.Fatalf("explicit-worker Re = %+v, want Entry=%s Worker=wk-beta WorkerID=w-beta", eExplicitW.Re, uShared.ID)
	}
	assertGroupedOnlyInBeta("explicit-worker", eExplicitW)

	// 4) Negative control: an untagged worker sharing uShared (Topic Alpha) still refuses to
	//    auto-attach uShared when replying to a conflicting topic Topic Gamma.
	deliverRouterTurnForTest(sp, tUntagged.ID)
	eConflict, _ := sp.ReplyWithTopic(mainThread, "Unrelated topic.", "", nil, false, nil, SourceMeta{}, false, "Topic Gamma")
	if eConflict.Re != nil {
		t.Fatalf("untagged worker must not auto-attach conflicting origin quote, got %+v", eConflict.Re)
	}
}

func TestSharedOriginActiveTurnFollowupSpawnPrefersTurnTopic(t *testing.T) {
	t.Parallel()
	sp, postJSON := newSpawnTopicTestEnv(t)

	// Seed shared mega-prompt e1 -> Topic Alpha (first bound, then closed) and Topic Beta.
	code, sayRes := postJSON("/api/super/say", map[string]any{
		"text": "Mega-prompt: Topic Alpha and Topic Beta",
	})
	if code != http.StatusOK {
		t.Fatalf("say status=%d body=%+v", code, sayRes)
	}
	originEntryID := sayRes["entry"].(string)
	originTrigID := sayRes["trigger"].(string)
	sp.mu.Lock()
	if tr := sp.findTriggerLocked(originTrigID); tr != nil {
		tr.Status = "delivered"
	}
	sp.mu.Unlock()

	if c, b := postJSON("/api/super/spawn", map[string]any{
		"name": "wk-alpha", "origin": originTrigID, "topic": "Topic Alpha", "task": "Alpha work",
	}); c != http.StatusAccepted {
		t.Fatalf("spawn wk-alpha = (%d, %+v)", c, b)
	}
	if c, b := postJSON("/api/super/spawn", map[string]any{
		"name": "wk-beta", "origin": originTrigID, "topic": "Topic Beta", "task": "Beta work",
	}); c != http.StatusAccepted {
		t.Fatalf("spawn wk-beta = (%d, %+v)", c, b)
	}

	if err := sp.Report("wk-alpha", "alpha done"); err != nil {
		t.Fatalf("Report(wk-alpha): %v", err)
	}
	sp.mu.Lock()
	tAlphaRep := sp.st.Triggers[len(sp.st.Triggers)-1]
	tAlphaRep.Status = "delivered"
	sp.mu.Unlock()

	if err := sp.Report("wk-beta", "beta done"); err != nil {
		t.Fatalf("Report(wk-beta): %v", err)
	}
	sp.mu.Lock()
	tBetaRep := sp.st.Triggers[len(sp.st.Triggers)-1]
	tBetaRep.Status = "delivered"
	// Archive Topic Alpha so any misattributed spawn into Topic Alpha would falsely revive it.
	sp.st.ClosedTopics = map[string]string{cleanClosedTopicKey("Topic Alpha"): originEntryID}
	sp.mu.Unlock()

	// 1) Active single-worker turn (tBetaRep) omitting both --origin and --topic:
	//    must inherit active turn worker topic (Topic Beta), keep shared origin_entry,
	//    and leave closed Topic Alpha archived.
	deliverRouterTurnForTest(sp, tBetaRep.ID)
	c1, r1 := postJSON("/api/super/spawn", map[string]any{
		"name": "wk-beta-verify",
		"task": "Verify beta result",
	})
	if c1 != http.StatusAccepted || r1["topic"] != "Topic Beta" || r1["origin_entry"] != originEntryID {
		t.Fatalf("active-turn follow-up spawn = (%d, %+v), want topic=Topic Beta origin=%q", c1, r1, originEntryID)
	}
	sp.mu.Lock()
	if _, stillClosed := sp.st.ClosedTopics[cleanClosedTopicKey("Topic Alpha")]; !stillClosed {
		sp.mu.Unlock()
		t.Fatalf("active-turn beta spawn falsely revived closed Topic Alpha")
	}
	sp.mu.Unlock()

	// 2) Ambiguous multi-worker batch (tAlphaRep + tBetaRep sharing originEntryID) omitting
	//    both --origin and --topic: must refuse to guess Topic Alpha from shared originEntryID.
	deliverRouterTurnForTest(sp, tAlphaRep.ID, tBetaRep.ID)
	c2, r2 := postJSON("/api/super/spawn", map[string]any{
		"name": "wk-ambig-batch",
		"task": "Ambiguous follow-up",
	})
	if c2 != http.StatusAccepted {
		t.Fatalf("ambiguous-batch spawn = (%d, %+v)", c2, r2)
	}
	if tp, _ := r2["topic"].(string); tp != "" {
		t.Fatalf("ambiguous multi-topic turn must not guess topic from shared origin, got %q", tp)
	}
	sp.mu.Lock()
	if _, stillClosed := sp.st.ClosedTopics[cleanClosedTopicKey("Topic Alpha")]; !stillClosed {
		sp.mu.Unlock()
		t.Fatalf("ambiguous-batch spawn falsely revived closed Topic Alpha")
	}
	sp.mu.Unlock()

	// 3) Cold fallback (routerTurnTriggers empty, latest delivered trigger is tBetaRep):
	//    still inherits Topic Beta instead of falling back to shared originEntryID's Topic Alpha.
	sp.mu.Lock()
	sp.routerTurnTriggers = nil
	sp.mu.Unlock()
	c3, r3 := postJSON("/api/super/spawn", map[string]any{
		"name": "wk-cold-beta",
		"task": "Cold fallback verify beta",
	})
	if c3 != http.StatusAccepted || r3["topic"] != "Topic Beta" || r3["origin_entry"] != originEntryID {
		t.Fatalf("cold-fallback follow-up spawn = (%d, %+v), want topic=Topic Beta origin=%q", c3, r3, originEntryID)
	}
	sp.mu.Lock()
	if _, stillClosed := sp.st.ClosedTopics[cleanClosedTopicKey("Topic Alpha")]; !stillClosed {
		sp.mu.Unlock()
		t.Fatalf("cold-fallback beta spawn falsely revived closed Topic Alpha")
	}
	sp.mu.Unlock()
}

func TestTopicCLIGuardsOverwriteRequiresForceAndKeepsWebUIUnharmed(t *testing.T) {
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Now().UTC().Truncate(time.Second)

	sp.st.Entries = []*Entry{
		{ID: "e1", Role: "user", Topic: "Topic Alpha", Thread: mainThread, Text: "Alpha root", At: now.Add(-5 * time.Minute)},
		{ID: "e2", Role: "calico", Topic: "", Thread: mainThread, Text: "Alpha untagged reply", Re: &Quote{Entry: "e1"}, At: now.Add(-4 * time.Minute)},
		{ID: "e3", Role: "user", Topic: "", Thread: mainThread, Text: "Standalone untagged", At: now.Add(-3 * time.Minute)},
		{ID: "e4", Role: "user", Topic: "Topic Gamma", Thread: mainThread, Text: "Gamma root", At: now.Add(-2 * time.Minute)},
		{ID: "e5", Role: "user", Topic: "", Thread: mainThread, Text: "Web unnamed thread", At: now.Add(-time.Minute)},
	}
	sp.st.Workers["wk-alpha"] = &Worker{Name: "wk-alpha", Thread: mainThread, Topic: "Topic Alpha", CreatedAt: now.Add(-5 * time.Minute)}
	sp.st.Workers["wk-alpha-orig"] = &Worker{Name: "wk-alpha-orig", Thread: mainThread, OriginEntry: "e1", CreatedAt: now.Add(-4 * time.Minute)}
	sp.st.Workers["wk-free"] = &Worker{Name: "wk-free", Thread: mainThread, CreatedAt: now.Add(-3 * time.Minute)}
	sp.st.Timers = []*Timer{
		{ID: "m6", Thread: mainThread, Topic: "Topic Alpha", NextRun: now.Add(time.Hour), Enabled: true},
		{ID: "m7", Thread: mainThread, Topic: "", NextRun: now.Add(time.Hour), Enabled: true},
	}
	sp.st.PinnedTopics = []string{"Topic Alpha", "PinOnly"}
	sp.st.Seq = 7
	sp.markDirtyLocked()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(env.mux)
	defer server.Close()
	t.Setenv("CALICO_HOME", env.dir)
	for name, value := range map[string]string{"addr": server.URL, "token": "test-tok"} {
		if err := os.WriteFile(filepath.Join(env.dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var out, errOut bytes.Buffer
	run := func(args ...string) error {
		t.Helper()
		out.Reset()
		errOut.Reset()
		return runTopicCLI(args, cliCall, &out, &errOut)
	}

	// 1) CLI `topic set` on completely untagged entry/worker/timer succeeds WITHOUT --force.
	if err := run("set", "Fresh Topic", "--entry", "e3", "--worker", "wk-free", "--timer", "m7"); err != nil {
		t.Fatalf("topic set on untagged items failed: %v", err)
	}
	if loadEntryByID(env.db, "e3").Topic != "Fresh Topic" || sp.st.Workers["wk-free"].Topic != "Fresh Topic" || sp.st.Timers[1].Topic != "Fresh Topic" {
		t.Fatalf("untagged topic set did not persist")
	}

	// 2) CLI `topic set` WITHOUT --force refuses overwriting explicit entry, inherited child entry,
	//    worker (direct or via OriginEntry), timer, and mixed batch (zero partial mutations).
	revBefore := sp.st.ChatRevision
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"explicit-entry", []string{"set", "Topic Beta", "--entry", "e1"}},
		{"inherited-child-entry", []string{"set", "Topic Beta", "--entry", "e2"}},
		{"mixed-batch", []string{"set", "Topic Beta", "--entry", "e5,e1"}},
		{"direct-worker", []string{"set", "Topic Beta", "--worker", "wk-alpha"}},
		{"origin-worker", []string{"set", "Topic Beta", "--worker", "wk-alpha-orig"}},
		{"explicit-timer", []string{"set", "Topic Beta", "--timer", "m6"}},
		{"mv-existing", []string{"mv", "Topic Alpha", "Topic Beta"}},
		{"mv-pin-only", []string{"mv", "PinOnly", "Topic Beta"}},
	} {
		err := run(tc.args...)
		if err == nil {
			t.Fatalf("%s: expected overwrite refusal without --force, succeeded with out=%q", tc.name, out.String())
		}
		if !strings.Contains(err.Error(), "refusing to overwrite existing topic") || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("%s: unexpected error = %v", tc.name, err)
		}
	}
	if sp.st.ChatRevision != revBefore {
		t.Fatalf("refused CLI calls incremented chat revision: %d -> %d", revBefore, sp.st.ChatRevision)
	}
	if loadEntryByID(env.db, "e1").Topic != "Topic Alpha" || loadEntryByID(env.db, "e5").Topic != "" ||
		sp.st.Workers["wk-alpha"].Topic != "Topic Alpha" || sp.st.Timers[0].Topic != "Topic Alpha" ||
		!slices.Contains(sp.st.PinnedTopics, "PinOnly") {
		t.Fatal("refused CLI calls mutated state")
	}

	// 3) CLI `topic set` tagging untagged child e2 with its OWN inherited topic succeeds WITHOUT --force.
	if err := run("set", "Topic Alpha", "--entry", "e2"); err != nil {
		t.Fatalf("topic set matching inherited topic failed: %v", err)
	}
	if loadEntryByID(env.db, "e2").Topic != "Topic Alpha" {
		t.Fatalf("e2 topic = %q, want Topic Alpha", loadEntryByID(env.db, "e2").Topic)
	}

	// 4) CLI `topic set --force` and `topic mv --force` explicitly allow overwriting.
	if err := run("set", "Topic Reassigned", "--entry", "e2", "--force"); err != nil {
		t.Fatalf("topic set --force failed: %v", err)
	}
	if loadEntryByID(env.db, "e2").Topic != "Topic Reassigned" {
		t.Fatalf("e2 topic after --force = %q, want Topic Reassigned", loadEntryByID(env.db, "e2").Topic)
	}
	if err := run("mv", "PinOnly", "PinRenamed", "--force"); err != nil {
		t.Fatalf("topic mv --force pin-only failed: %v", err)
	}
	if !slices.Contains(sp.st.PinnedTopics, "PinRenamed") || slices.Contains(sp.st.PinnedTopics, "PinOnly") {
		t.Fatalf("pins after mv --force = %v", sp.st.PinnedTopics)
	}

	// 5) Web UI HTTP API (/api/super/topics/organize without reject_overwrite) remains 100% unblocked:
	//    rename existing topic, merge existing topic, and name unnamed thread via thread_root.
	renameRec := env.call(http.MethodPost, topicOrganizePath, map[string]any{
		"from":         "Topic Alpha",
		"to":           "Topic Alpha Renamed",
		"reject_merge": true,
	})
	if renameRec.Code != http.StatusOK {
		t.Fatalf("Web UI rename status=%d body=%s", renameRec.Code, renameRec.Body)
	}
	if loadEntryByID(env.db, "e1").Topic != "Topic Alpha Renamed" || sp.st.Workers["wk-alpha"].Topic != "Topic Alpha Renamed" {
		t.Fatal("Web UI rename did not update topic")
	}

	mergeRec := env.call(http.MethodPost, topicOrganizePath, map[string]any{
		"from": "Topic Alpha Renamed",
		"to":   "Topic Gamma",
	})
	if mergeRec.Code != http.StatusOK {
		t.Fatalf("Web UI merge status=%d body=%s", mergeRec.Code, mergeRec.Body)
	}
	if loadEntryByID(env.db, "e1").Topic != "Topic Gamma" {
		t.Fatal("Web UI merge did not update topic")
	}

	nameUnnamedRec := env.call(http.MethodPost, topicOrganizePath, map[string]any{
		"thread_root":  "e5",
		"to":           "Web Named Thread",
		"reject_merge": true,
	})
	if nameUnnamedRec.Code != http.StatusOK {
		t.Fatalf("Web UI unnamed thread naming status=%d body=%s", nameUnnamedRec.Code, nameUnnamedRec.Body)
	}
	if loadEntryByID(env.db, "e5").Topic != "Web Named Thread" {
		t.Fatal("Web UI unnamed thread naming did not persist topic")
	}
}

func TestTopicOrganizeRejectOverwriteCatchesConcurrentBackbindOnStaleReplan(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	cold := &Entry{ID: "e1", Role: "user", Thread: mainThread, Text: "Untagged cold entry", At: time.Now()}
	if err := upsertEntryData(env.db, cold); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := sp.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	sp.searchSyncMu.Lock()
	unlockSearch := sync.OnceFunc(sp.searchSyncMu.Unlock)
	defer unlockSearch()

	started := sp.db.Stats().WaitCount
	type outcome struct {
		result topicOrganizeResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := sp.organizeTopics(ctx, topicOrganizeRequest{
			To:              "Topic Beta",
			Entries:         []string{cold.ID},
			RejectOverwrite: true,
		})
		done <- outcome{result, err}
	}()
	for sp.db.Stats().WaitCount == started {
		select {
		case <-ctx.Done():
			t.Fatal("organizer did not start the history scan")
		case <-time.After(time.Millisecond):
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.db.ExecContext(ctx, "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	// Concurrent reply backbinds cold entry to Topic Alpha AFTER the initial scan saw it untagged.
	sp.mu.Lock()
	bound := sp.bindEntryTopicLocked(cold.ID, "Topic Alpha")
	sp.mu.Unlock()
	if !bound {
		t.Fatal("cold entry was not bound")
	}
	unlockSearch()

	select {
	case got := <-done:
		if got.err == nil || !strings.Contains(got.err.Error(), "refusing to overwrite existing topic") {
			t.Fatalf("stale replan did not reject concurrent overwrite: res=%+v err=%v", got.result, got.err)
		}
		if !got.result.DryRun || got.result.OverwriteCount != 1 {
			t.Fatalf("unexpected conflict result = %+v", got.result)
		}
	case <-ctx.Done():
		t.Fatal("organizer did not finish")
	}
	if got := loadEntryByID(sp.db, cold.ID); got == nil || got.Topic != "Topic Alpha" {
		t.Fatalf("concurrently bound topic was overwritten: %+v", got)
	}
}

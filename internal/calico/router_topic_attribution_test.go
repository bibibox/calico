package calico

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLayer1RouterDocPerTopicPacingAndSpawnAttribution(t *testing.T) {
	t.Parallel()

	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	checkRouterDocBudget(t, b)
	doc := string(b)
	turnStart := strings.Index(doc, "## Turn & Reply\n")
	turnEnd := strings.Index(doc, "\n## Memory ")
	if turnStart < 0 || turnEnd <= turnStart {
		t.Fatalf("missing ## Turn & Reply bounds:\n%s", doc)
	}
	turnSec := strings.TrimSpace(doc[turnStart:turnEnd])
	turnLower := strings.ToLower(turnSec)
	for _, neg := range []string{"never", "don't", "do not", "avoid", "instead of"} {
		if strings.Contains(turnLower, neg) {
			t.Fatalf("Turn & Reply must stay strictly positive (found %q):\n%s", neg, turnSec)
		}
	}
	for _, want := range []string{
		"Per human topic: dispatch+`calico reply` before the next; stop/memory/ after; [spilled; run ...]->show ID.",
		"`spawn [--cwd/machine/name] [--label L] [--topic \"t\"] [--origin t123] [--oneshot] [--resume W] - <<'EOF'`",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ROUTER.md missing %q:\n%s", want, doc)
		}
	}

	// Long binary path + full defaults must stay within the budget too.
	sp.bin = "/usr/local/bin/calico"
	sp.mu.Lock()
	sp.st.Settings.WorkerKind = "codex"
	sp.st.Settings.WorkerCwd = sp.s.home
	sp.st.Settings.WorkerMachine = "macbook"
	sp.st.Settings.WorkerModel = "o4-mini"
	sp.st.Settings.WorkerEffort = "high"
	sp.mu.Unlock()
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles long defaults: %v", err)
	}
	bLong, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	checkRouterDocBudget(t, bLong)
}

func TestLayer2SpawnReAlias(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		args       []string
		wantOrigin string
		wantTopic  string
	}{
		{
			name:       "re before brief",
			args:       []string{"--re", "t123", "--topic", "反馈对账", "Investigate issue"},
			wantOrigin: "t123",
			wantTopic:  "反馈对账",
		},
		{
			name:       "re after brief",
			args:       []string{"Investigate issue", "--re", "e456"},
			wantOrigin: "e456",
		},
		{
			name:       "explicit origin wins over re",
			args:       []string{"--origin", "e10", "--re", "t99", "Investigate issue"},
			wantOrigin: "e10",
		},
		{
			name:       "blank origin falls back to re",
			args:       []string{"--origin", "  ", "--re", "t77", "Investigate issue"},
			wantOrigin: "t77",
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body, err := parseSpawn(tc.args, nil, true)
			if err != nil {
				t.Fatalf("parseSpawn(%v): %v", tc.args, err)
			}
			if got, _ := body["origin"].(string); got != tc.wantOrigin {
				t.Fatalf("origin = %q, want %q (body=%+v)", got, tc.wantOrigin, body)
			}
			if tc.wantTopic != "" {
				if got, _ := body["topic"].(string); got != tc.wantTopic {
					t.Fatalf("topic = %q, want %q", got, tc.wantTopic)
				}
			}
		})
	}
}

func TestLayer2PublishEntryLockedWorkerTopicFallback(t *testing.T) {
	t.Parallel()

	sp, _, _ := newPendingTestEnv(t)
	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries, &Entry{
		ID:     "e10",
		Role:   "user",
		Thread: mainThread,
		Text:   "帮我核对巡检清单",
		Topic:  "清单对账",
		At:     now,
	})
	sp.st.Workers["wk-origin-only"] = &Worker{
		ID:          "w1",
		Name:        "wk-origin-only",
		Thread:      mainThread,
		OriginEntry: "e10",
		Topic:       "",
		CreatedAt:   now.Add(2 * time.Second),
	}
	sp.st.Workers["wk-explicit"] = &Worker{
		ID:          "w2",
		Name:        "wk-explicit",
		Thread:      mainThread,
		OriginEntry: "e10",
		Topic:       "显式话题",
		CreatedAt:   now.Add(2 * time.Second),
	}
	eFallback := sp.addEntryLocked("event", mainThread, "派出 wk-origin-only", "wk-origin-only", "spawn")
	eExplicit := sp.addEntryLocked("event", mainThread, "派出 wk-explicit", "wk-explicit", "spawn")
	sp.mu.Unlock()

	if eFallback.Topic != "清单对账" {
		t.Fatalf("eFallback.Topic = %q, want %q via workerTopicLocked", eFallback.Topic, "清单对账")
	}
	if eExplicit.Topic != "显式话题" {
		t.Fatalf("eExplicit.Topic = %q, want %q", eExplicit.Topic, "显式话题")
	}
}

func TestLayer2ReplyBackfillsMentionedBareWorkers(t *testing.T) {
	t.Parallel()

	sp, _, _ := newPendingTestEnv(t)
	base := time.Date(2026, 12, 22, 15, 2, 30, 0, time.UTC)
	curNow := base
	sp.nowFn = func() time.Time { return curNow }

	sp.mu.Lock()
	u1 := &Entry{ID: "e100", Role: "user", Thread: mainThread, Text: "处理社区反馈和 v0.2.3", Topic: "反馈对账", At: base.Add(-20 * time.Second)}
	u2 := &Entry{ID: "e101", Role: "user", Thread: mainThread, Text: "顺便看巡检清单", Topic: "清单对账", At: base.Add(-10 * time.Second)}
	sp.st.Entries = append(sp.st.Entries, u1, u2)
	sp.st.Triggers = append(sp.st.Triggers,
		&Trigger{ID: "t100", Source: "chat", Thread: mainThread, From: "you", Ref: u1.ID, Entry: u1.ID, Topic: u1.Topic, Text: u1.Text, At: u1.At, Status: "delivered"},
		&Trigger{ID: "t101", Source: "chat", Thread: mainThread, From: "you", Ref: u2.ID, Entry: u2.ID, Topic: u2.Topic, Text: u2.Text, At: u2.At, Status: "delivered"},
	)

	// Bare worker spawned 10s ago with empty Topic & OriginEntry.
	wBare := &Worker{ID: "w-bare", Name: "wk-1", Thread: mainThread, CreatedAt: base}
	// Word-boundary neighbor that must NOT match "wk-1" mention.
	wNeighbor := &Worker{ID: "w-10", Name: "wk-10", Thread: mainThread, CreatedAt: base}
	// Stale bare worker (>90s old) that must NOT be backfilled even when mentioned.
	wOld := &Worker{ID: "w-old", Name: "wk-old", Thread: mainThread, CreatedAt: base.Add(-120 * time.Second)}
	// Conflicting-topic worker with empty OriginEntry: must NOT get OriginEntry from a different topic reply.
	wConflict := &Worker{ID: "w-conf", Name: "wk-other", Thread: mainThread, Topic: "清单对账", CreatedAt: base}
	// Worker with Topic already set and empty OriginEntry: gets ONLY OriginEntry backfilled on same-topic reply.
	wPartial := &Worker{ID: "w-part", Name: "wk-part", Thread: mainThread, Topic: "反馈对账", CreatedAt: base}

	sp.st.Workers[wBare.Name] = wBare
	sp.st.Workers[wNeighbor.Name] = wNeighbor
	sp.st.Workers[wOld.Name] = wOld
	sp.st.Workers[wConflict.Name] = wConflict
	sp.st.Workers[wPartial.Name] = wPartial

	spBareOrig := &Entry{ID: "e110", Role: "event", Tone: "spawn", Thread: mainThread, Ref: "wk-1", WorkerID: "w-bare", Text: "派出 wk-1", At: base}
	spNeighborOrig := &Entry{ID: "e111", Role: "event", Tone: "spawn", Thread: mainThread, Ref: "wk-10", WorkerID: "w-10", Text: "派出 wk-10", At: base}
	spOldOrig := &Entry{ID: "e112", Role: "event", Tone: "spawn", Thread: mainThread, Ref: "wk-old", WorkerID: "w-old", Text: "派出 wk-old", At: base.Add(-120 * time.Second)}
	sp.st.Entries = append(sp.st.Entries, spBareOrig, spNeighborOrig, spOldOrig)
	sp.mu.Unlock()

	curNow = base.Add(15 * time.Second)
	// Reply with --re t100 (inherits Topic from u1 even when --topic is omitted), mentioning wk-1, wk-part, wk-old, wk-other.
	_, _, _, err := sp.postReplyWithGroundingAndSupersedes(
		mainThread,
		"已派wk-1去处理回复，顺便让 `wk-part` 核对版本；注意旧的 wk-old 和另一话题的 wk-other 不用动。",
		"t100", "", nil, false, nil, SourceMeta{}, false, "", nil, nil, approvalScope{},
	)
	if err != nil {
		t.Fatalf("postReply: %v", err)
	}

	sp.mu.Lock()
	gotBareTopic, gotBareOrig := sp.st.Workers["wk-1"].Topic, sp.st.Workers["wk-1"].OriginEntry
	gotNeighborTopic, gotNeighborOrig := sp.st.Workers["wk-10"].Topic, sp.st.Workers["wk-10"].OriginEntry
	gotOldTopic, gotOldOrig := sp.st.Workers["wk-old"].Topic, sp.st.Workers["wk-old"].OriginEntry
	gotConfTopic, gotConfOrig := sp.st.Workers["wk-other"].Topic, sp.st.Workers["wk-other"].OriginEntry
	gotPartTopic, gotPartOrig := sp.st.Workers["wk-part"].Topic, sp.st.Workers["wk-part"].OriginEntry
	var spBareNow, spNeighborNow, spOldNow *Entry
	for _, ent := range sp.st.Entries {
		switch ent.ID {
		case "e110":
			spBareNow = ent
		case "e111":
			spNeighborNow = ent
		case "e112":
			spOldNow = ent
		}
	}
	sp.mu.Unlock()

	if gotBareTopic != "反馈对账" || gotBareOrig != "e100" {
		t.Fatalf("wk-1 = (%q, %q), want (%q, %q)", gotBareTopic, gotBareOrig, "反馈对账", "e100")
	}
	if spBareNow == nil || spBareNow.Topic != "反馈对账" {
		t.Fatalf("spawn entry e110 topic = %v, want 反馈对账", spBareNow)
	}
	if spBareOrig.Topic != "" {
		t.Fatalf("spawn entry e110 must use copy-on-write, original pointer was mutated to %q", spBareOrig.Topic)
	}
	if gotNeighborTopic != "" || gotNeighborOrig != "" || (spNeighborNow != nil && spNeighborNow.Topic != "") {
		t.Fatalf("wk-10 must not match wk-1 mention: worker=(%q,%q) entry=%v", gotNeighborTopic, gotNeighborOrig, spNeighborNow)
	}
	if gotOldTopic != "" || gotOldOrig != "" || (spOldNow != nil && spOldNow.Topic != "") {
		t.Fatalf("stale wk-old (>90s) must not be backfilled: worker=(%q,%q) entry=%v", gotOldTopic, gotOldOrig, spOldNow)
	}
	if gotConfTopic != "清单对账" || gotConfOrig != "" {
		t.Fatalf("conflicting-topic wk-other must not bridge OriginEntry: (%q,%q)", gotConfTopic, gotConfOrig)
	}
	if gotPartTopic != "反馈对账" || gotPartOrig != "e100" {
		t.Fatalf("wk-part partial backfill = (%q,%q), want (反馈对账, e100)", gotPartTopic, gotPartOrig)
	}

	// Verify backfilled fields survive SQLite flush & reload.
	sp.flush()
	reloaded, err := loadState(sp.db, sp.dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	if rw := reloaded.Workers["wk-1"]; rw == nil || rw.Topic != "反馈对账" || rw.OriginEntry != "e100" {
		t.Fatalf("reloaded wk-1 = %+v, want persisted Topic and OriginEntry", rw)
	}
	var foundE110 *Entry
	for _, ent := range reloaded.Entries {
		if ent.ID == "e110" {
			foundE110 = ent
			break
		}
	}
	if foundE110 == nil || foundE110.Topic != "反馈对账" {
		t.Fatalf("reloaded e110 = %+v, want persisted Topic", foundE110)
	}
}

func TestLayer2MidTurnDeliveryHeaderAndParsers(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 22, 15, 0, 0, 0, time.UTC)
	t1 := &Trigger{ID: "t1", Thread: mainThread, Source: "chat", From: "you", Text: "消息A", At: now}
	t2 := &Trigger{ID: "t2", Thread: mainThread, Source: "chat", From: "you", Text: "消息B", At: now.Add(time.Second)}
	meter := routerMeter{Turn: 3}

	newOne := formatDeliverPromptWithMode(routerName, false, "", 200, "calico", []*Trigger{t1}, meter, false)
	if !strings.HasPrefix(newOne, "[calico] 1 new event · ") {
		t.Fatalf("non-mid-turn single header = %q", firstLine(newOne))
	}
	newTwo := formatDeliverPromptWithMode(routerName, false, "", 200, "calico", []*Trigger{t1, t2}, meter, false)
	if !strings.HasPrefix(newTwo, "[calico] 2 new events (batched) · ") {
		t.Fatalf("non-mid-turn batch header = %q", firstLine(newTwo))
	}

	midOne := formatDeliverPromptWithMode(routerName, false, "", 200, "calico", []*Trigger{t1}, meter, true)
	if !strings.HasPrefix(midOne, "[calico] 1 mid-turn event · ") {
		t.Fatalf("mid-turn single header = %q", firstLine(midOne))
	}
	midTwo := formatDeliverPromptWithMode(routerName, false, "", 200, "calico", []*Trigger{t1, t2}, meter, true)
	if !strings.HasPrefix(midTwo, "[calico] 2 mid-turn events (batched) · ") {
		t.Fatalf("mid-turn batch header = %q", firstLine(midTwo))
	}

	// Fresh session preamble must never be labeled mid-turn.
	freshPrompt := formatDeliverPromptWithMode(routerName, true, "[calico] Session start.", 200, "calico", []*Trigger{t1}, meter, true)
	if !strings.Contains(freshPrompt, "[calico] 1 new event") || strings.Contains(freshPrompt, "mid-turn") {
		t.Fatalf("fresh session prompt must stay new event:\n%s", freshPrompt)
	}

	// Fallback parser & external transcript marker recognition must cover mid-turn envelopes.
	for _, hdr := range []string{
		"[calico] 1 new event",
		"[calico] 2 new events (batched)",
		"[calico] 1 mid-turn event",
		"[calico] 1 mid-turn event · ctx 24%",
		"[calico] 3 mid-turn events (batched) · ctx 24%",
	} {
		if !isCalicoEventBatchHeader(hdr) {
			t.Fatalf("isCalicoEventBatchHeader(%q) = false, want true", hdr)
		}
	}
	for _, content := range []string{midOne, midTwo} {
		p := filepath.Join(t.TempDir(), "tx.jsonl")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if !calicoTranscriptMarked(p) {
			t.Fatalf("calicoTranscriptMarked failed for mid-turn transcript:\n%s", content)
		}
	}
}

func TestLayer2ReplyBackfillsDoneAndReReferencedBareWorkerBeforeStop(t *testing.T) {
	t.Parallel()

	sp, _, _ := newPendingTestEnv(t)
	base := time.Date(2026, 12, 22, 16, 24, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return base }

	sp.mu.Lock()
	// Old bare worker that just finished and reported (16:24 incident shape).
	wAudit := &Worker{
		ID:        "w-audit-507",
		Name:      "audit-507-14642",
		Thread:    mainThread,
		Status:    "done",
		CreatedAt: base.Add(-2 * time.Hour),
		ReportAt:  base.Add(-10 * time.Second),
	}
	// Old bare worker that reported recently (done), mentioned in a reply without --re pointing to it.
	wDoneMention := &Worker{
		ID:        "w-done-mention",
		Name:      "audit-report-only",
		Thread:    mainThread,
		Status:    "done",
		CreatedAt: base.Add(-2 * time.Hour),
		ReportAt:  base.Add(-15 * time.Second),
	}
	// Gone bare worker must never be backfilled.
	wGone := &Worker{
		ID:        "w-gone",
		Name:      "gone-old-1",
		Thread:    mainThread,
		Status:    "gone",
		CreatedAt: base.Add(-2 * time.Hour),
		ReportAt:  base.Add(-5 * time.Second),
	}
	// Existing non-empty Topic must never be overwritten even when referenced via --re.
	wTagged := &Worker{
		ID:        "w-tagged",
		Name:      "tagged-old-1",
		Thread:    mainThread,
		Status:    "done",
		Topic:     "其他话题",
		CreatedAt: base.Add(-2 * time.Hour),
		ReportAt:  base.Add(-5 * time.Second),
	}
	sp.st.Workers[wAudit.Name] = wAudit
	sp.st.Workers[wDoneMention.Name] = wDoneMention
	sp.st.Workers[wGone.Name] = wGone
	sp.st.Workers[wTagged.Name] = wTagged

	eUser := &Entry{ID: "e82340", Role: "user", Thread: mainThread, Text: "评估产线升级", Topic: "BP-产线升级评估", At: base.Add(-30 * time.Second)}
	eReport := &Entry{ID: "e82350", Role: "event", Tone: "done", Thread: mainThread, Ref: wAudit.Name, WorkerID: wAudit.ID, Text: "audit-507-14642 完成了一轮", At: base.Add(-10 * time.Second)}
	eTaggedReport := &Entry{ID: "e82351", Role: "event", Tone: "done", Thread: mainThread, Ref: wTagged.Name, WorkerID: wTagged.ID, Text: "tagged-old-1 完成了一轮", At: base.Add(-5 * time.Second)}
	sp.st.Entries = append(sp.st.Entries, eUser, eReport, eTaggedReport)
	sp.st.Triggers = append(sp.st.Triggers,
		&Trigger{ID: "t82355", Source: "worker", Thread: mainThread, From: wAudit.Name, Ref: wAudit.Name, Entry: eReport.ID, Text: eReport.Text, At: eReport.At, Status: "delivered"},
		&Trigger{ID: "t82356", Source: "worker", Thread: mainThread, From: wTagged.Name, Ref: wTagged.Name, Entry: eTaggedReport.ID, Text: eTaggedReport.Text, At: eTaggedReport.At, Status: "delivered"},
		&Trigger{ID: "t82357", Source: "chat", Thread: mainThread, From: "you", Ref: eUser.ID, Entry: eUser.ID, Topic: eUser.Topic, Text: eUser.Text, At: eUser.At, Status: "delivered"},
	)
	sp.mu.Unlock()

	// 1a) Reply with --re pointing to worker trigger t82355 and explicit --topic.
	if _, _, _, err := sp.postReplyWithGroundingAndSupersedes(
		mainThread,
		"已收悉 `audit-507-14642` 的评估结论，旧的 gone-old-1 不再处理。",
		"t82355", "", nil, false, nil, SourceMeta{}, false, "BP-产线升级评估", nil, nil, approvalScope{},
	); err != nil {
		t.Fatalf("postReply t82355: %v", err)
	}

	// 1b) Reply with --re pointing to chat trigger t82357, mentioning recently reported done worker audit-report-only.
	if _, _, _, err := sp.postReplyWithGroundingAndSupersedes(
		mainThread,
		"同时收下 `audit-report-only` 的核对结果。",
		"t82357", "", nil, false, nil, SourceMeta{}, false, "BP-产线升级评估", nil, nil, approvalScope{},
	); err != nil {
		t.Fatalf("postReply t82357: %v", err)
	}

	// 1c) Reply with --re pointing to already-tagged worker trigger t82356 must NOT overwrite its topic.
	if _, _, _, err := sp.postReplyWithGroundingAndSupersedes(
		mainThread,
		"收到 `tagged-old-1` 汇报。",
		"t82356", "", nil, false, nil, SourceMeta{}, false, "BP-产线升级评估", nil, nil, approvalScope{},
	); err != nil {
		t.Fatalf("postReply t82356: %v", err)
	}

	sp.mu.Lock()
	stopAudit := sp.addEntryLocked("event", mainThread, "audit-507-14642 已停止", "audit-507-14642", "info")
	stopDone := sp.addEntryLocked("event", mainThread, "audit-report-only 已停止", "audit-report-only", "info")
	stopGone := sp.addEntryLocked("event", mainThread, "gone-old-1 已停止", "gone-old-1", "info")
	auditTopic := sp.st.Workers["audit-507-14642"].Topic
	doneTopic := sp.st.Workers["audit-report-only"].Topic
	goneTopic := sp.st.Workers["gone-old-1"].Topic
	taggedTopic := sp.st.Workers["tagged-old-1"].Topic
	sp.mu.Unlock()

	if auditTopic != "BP-产线升级评估" {
		t.Fatalf("audit-507-14642.Topic = %q, want BP-产线升级评估", auditTopic)
	}
	if stopAudit.Topic != "BP-产线升级评估" {
		t.Fatalf("stop receipt for audit-507-14642 = %q, want BP-产线升级评估", stopAudit.Topic)
	}
	if doneTopic != "BP-产线升级评估" {
		t.Fatalf("audit-report-only.Topic = %q, want BP-产线升级评估", doneTopic)
	}
	if stopDone.Topic != "BP-产线升级评估" {
		t.Fatalf("stop receipt for audit-report-only = %q, want BP-产线升级评估", stopDone.Topic)
	}
	if goneTopic != "" || stopGone.Topic != "" {
		t.Fatalf("gone worker must not be backfilled: worker=%q stop=%q", goneTopic, stopGone.Topic)
	}
	if taggedTopic != "其他话题" {
		t.Fatalf("existing non-empty Topic was overwritten: got %q, want 其他话题", taggedTopic)
	}
}

// A link names one run, not whichever run has the name now; and the backfill
// leaves the flush cache alone, which a flush reads off sp.mu.
func TestReplyBackfillByRunLinkAndDuringFlush(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	now := time.Now()
	sp.mu.Lock()
	w := &Worker{Name: "build", Thread: mainThread, Status: workerStatusWorking, CreatedAt: now}
	sp.installWorkerGenerationLocked(w)
	sp.st.Workers["build"] = w
	id := workerShortID(w.ID)
	sp.changedLocked()
	if sp.backfillMentionedBareWorkersLocked(mainThread, "earlier [build](#w999999) covered it", "Old Topic", "", "", now) || w.Topic != "" {
		t.Errorf("a link to an older run tagged the new one: topic %q", w.Topic)
	}
	if !sp.backfillMentionedBareWorkersLocked(mainThread, "started [the build]("+"#"+id+")", "New Topic", "", "", now) || w.Topic != "New Topic" {
		t.Errorf("a link to this run must tag it: topic %q", w.Topic)
	}
	sp.mu.Unlock()
	sp.flush()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 40 {
			sp.mu.Lock()
			sp.changedLocked()
			sp.mu.Unlock()
			sp.flush()
		}
	}()
	for i := range 400 {
		sp.mu.Lock()
		w.Topic = ""
		sp.backfillMentionedBareWorkersLocked(mainThread, "build", fmt.Sprintf("Topic %d", i), "", "", now)
		sp.mu.Unlock()
	}
	<-done
	sp.flush()
	st, err := loadState(sp.db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Workers["build"]; got == nil || got.Topic != "Topic 399" {
		t.Fatalf("saved worker = %+v, want the last backfilled topic", got)
	}
}

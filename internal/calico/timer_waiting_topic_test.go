package calico

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestIsOneShotSpecAndActiveWaitingTimer(t *testing.T) {
	t.Parallel()

	cases := []struct {
		spec string
		want bool
	}{
		{"in 30m", true},
		{"  in   2h  ", true},
		{"at 2026-11-18 09:00", true},
		{"every 2h", false},
		{"daily 09:00", false},
		{"weekdays 09:00", false},
		{"weekly mon,thu 09:00", false},
		{"", false},
		{"in", false},
		{"at", false},
		{"unknown 10m", false},
	}
	for _, tc := range cases {
		if got := isOneShotSpec(tc.spec); got != tc.want {
			t.Errorf("isOneShotSpec(%q) = %v, want %v", tc.spec, got, tc.want)
		}
	}

	next := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	if isActiveOneShotTimer(nil) {
		t.Fatal("nil timer must not be active one-shot")
	}
	if !isActiveOneShotTimer(&Timer{Spec: "in 30m", Enabled: true, NextRun: next}) {
		t.Fatal("enabled in-spec timer with non-zero NextRun should be active one-shot")
	}
	if !isActiveOneShotTimer(&Timer{Spec: "at 2026-12-08 12:00", Enabled: true, NextRun: next}) {
		t.Fatal("enabled at-spec timer with non-zero NextRun should be active one-shot")
	}
	if isActiveOneShotTimer(&Timer{Spec: "in 30m", Enabled: false, NextRun: next}) {
		t.Fatal("disabled one-shot timer must not be active")
	}
	if isActiveOneShotTimer(&Timer{Spec: "in 30m", Enabled: true}) {
		t.Fatal("zero NextRun one-shot timer must not be active")
	}
	if isActiveOneShotTimer(&Timer{Spec: "daily 09:00", Enabled: true, NextRun: next}) {
		t.Fatal("recurring timer must not be treated as active one-shot")
	}
}

func TestParseTimerAddTopicFlag(t *testing.T) {
	t.Parallel()

	b1, err := parseTimerAdd([]string{"--topic", "  CI\nPipeline  ", "--to", "w1", "in 45m", "check", "status"})
	if err != nil {
		t.Fatalf("parseTimerAdd flags-first: %v", err)
	}
	if b1["topic"] != "CI Pipeline" || b1["target"] != "w1" || b1["spec"] != "in 45m" || b1["text"] != "check status" {
		t.Fatalf("unexpected flags-first body: %+v", b1)
	}

	b2, err := parseTimerAdd([]string{"in 45m", "check status", "--topic", "Release Cut"})
	if err != nil {
		t.Fatalf("parseTimerAdd trailing --topic: %v", err)
	}
	if b2["topic"] != "Release Cut" || b2["spec"] != "in 45m" || b2["text"] != "check status" {
		t.Fatalf("unexpected trailing body: %+v", b2)
	}

	bBlank, err := parseTimerAdd([]string{"--topic", "  \t\n ", "in 30m", "check status"})
	if err != nil {
		t.Fatalf("parseTimerAdd blank --topic: %v", err)
	}
	if _, exists := bBlank["topic"]; exists {
		t.Fatalf("blank --topic should be omitted, got %+v", bBlank)
	}

	if _, err := parseTimerAdd([]string{"--topic", "2026-12-08", "in 30m", "check status"}); err == nil {
		t.Fatal("date-only --topic should fail")
	}
	if _, err := parseTimerAdd([]string{"--topic", strings.Repeat("a", topicInputMaxRunes+1), "in 30m", "check status"}); err == nil {
		t.Fatal("overlong --topic should fail")
	}
}

func TestSuperAddTimerTopicNormalizationAndSafeInheritance(t *testing.T) {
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
	srv := &Server{token: "test-tok", home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, db: db, dir: dir, bin: "calico", st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	mux := http.NewServeMux()
	srv.superRoutes(mux)

	postTimer := func(body map[string]any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", "/api/super/timers", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// 1) Explicit --topic is normalized; invalid topics return 400.
	code, res := postTimer(map[string]any{
		"spec":  "in 45m",
		"text":  "check pipeline",
		"topic": "  CI\nPipeline  ",
		"owner": routerName,
	})
	if code != 200 || res["topic"] != "CI Pipeline" {
		t.Fatalf("explicit topic = (%d, %+v), want 200 topic='CI Pipeline'", code, res)
	}
	if code, _ := postTimer(map[string]any{"spec": "in 30m", "text": "x", "topic": "2026-12-08"}); code != http.StatusBadRequest {
		t.Fatalf("date-only topic status = %d, want 400", code)
	}
	if code, _ := postTimer(map[string]any{"spec": "in 30m", "text": "x", "topic": strings.Repeat("x", topicInputMaxRunes+2)}); code != http.StatusBadRequest {
		t.Fatalf("overlong topic status = %d, want 400", code)
	}

	// Seed entries and triggers for safe active-turn inheritance tests.
	sp.mu.Lock()
	eA := &Entry{ID: "e1", Role: "user", Thread: mainThread, Topic: "CI Pipeline", Text: "run ci", At: time.Now()}
	eB := &Entry{ID: "e2", Role: "user", Thread: mainThread, Topic: "Release Cut", Text: "cut release", At: time.Now()}
	eUntagged := &Entry{ID: "e3", Role: "user", Thread: mainThread, Text: "misc question", At: time.Now()}
	sp.st.Entries = append(sp.st.Entries, eA, eB, eUntagged)
	sp.st.Workers["wk-ci"] = &Worker{Name: "wk-ci", Thread: mainThread, Topic: "ci   pipeline", OriginEntry: eA.ID, CreatedAt: time.Now()}
	tA := sp.ingestLocked("chat", mainThread, "you", eA.Text, "", "", eA.ID)
	tB := sp.ingestLocked("chat", mainThread, "you", eB.Text, "", "", eB.ID)
	tU := sp.ingestLocked("chat", mainThread, "you", eUntagged.Text, "", "", eUntagged.ID)
	tW := sp.ingestLocked("worker", mainThread, "wk-ci", "report from wk-ci:\nqueued", "", "", "wk-ci")
	tTimer := sp.ingestLocked("timer", mainThread, "m1", "check ci again", "", "", "m1")
	tTimer.Topic = "CI Pipeline"

	// 2) Single-topic turn (and multi-trigger batch mapping to the SAME normalized topic) inherits safely.
	sp.routerTurnTriggers = []string{tA.ID, tW.ID}
	sp.mu.Unlock()
	code, res = postTimer(map[string]any{"spec": "in 30m", "text": "check ci", "owner": routerName})
	if code != 200 || res["topic"] != "CI Pipeline" {
		t.Fatalf("same-topic batch inherit = (%d, %+v), want 'CI Pipeline'", code, res)
	}

	// 3) Chained timer turn inherits the firing timer's topic.
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{tTimer.ID}
	sp.mu.Unlock()
	code, res = postTimer(map[string]any{"spec": "in 20m", "text": "check ci third time", "owner": routerName})
	if code != 200 || res["topic"] != "CI Pipeline" {
		t.Fatalf("timer-turn inherit = (%d, %+v), want 'CI Pipeline'", code, res)
	}

	// 4) Multi-topic batch must skip guessing.
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{tA.ID, tB.ID}
	sp.mu.Unlock()
	code, res = postTimer(map[string]any{"spec": "in 30m", "text": "ambiguous follow-up", "owner": routerName})
	if code != 200 || (res["topic"] != nil && res["topic"] != "") {
		t.Fatalf("multi-topic batch should not guess topic, got (%d, %+v)", code, res)
	}

	// 5) Mixed tagged + untagged batch must skip guessing.
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{tA.ID, tU.ID}
	sp.mu.Unlock()
	code, res = postTimer(map[string]any{"spec": "in 30m", "text": "mixed batch", "owner": routerName})
	if code != 200 || (res["topic"] != nil && res["topic"] != "") {
		t.Fatalf("mixed tagged+untagged batch should not guess topic, got (%d, %+v)", code, res)
	}

	// 6) Non-router owners ("you" from Web UI or "cli") must NOT inherit router turn topic.
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{tA.ID}
	sp.mu.Unlock()
	for _, owner := range []string{"you", "cli"} {
		code, res = postTimer(map[string]any{"spec": "in 30m", "text": "manual timer", "owner": owner})
		if code != 200 || (res["topic"] != nil && res["topic"] != "") {
			t.Fatalf("owner=%q should not auto-inherit router topic, got (%d, %+v)", owner, code, res)
		}
	}

	// 7) No active turn -> empty topic.
	sp.mu.Lock()
	sp.routerTurnTriggers = nil
	sp.mu.Unlock()
	code, res = postTimer(map[string]any{"spec": "in 30m", "text": "idle turn", "owner": routerName})
	if code != 200 || (res["topic"] != nil && res["topic"] != "") {
		t.Fatalf("empty active turn should not set topic, got (%d, %+v)", code, res)
	}
}

func TestTimerFirePropagatesTopicToTriggerAndWakeupReply(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	sp := &Super{
		st:   &State{Threads: map[string]*Thread{}, Workers: map[string]*Worker{}},
		subs: map[chan struct{}]bool{},
		bin:  "calico",
	}
	tm := &Timer{
		ID:      "m1",
		Spec:    "in 30m",
		Thread:  mainThread,
		Topic:   "  CI\nPipeline  ",
		Text:    "Check remote CI status",
		NextRun: now.Add(-time.Minute),
		Enabled: true,
	}
	sp.st.Timers = []*Timer{tm}

	sp.mu.Lock()
	sp.fireDueTimersLocked(now)
	if tm.Enabled {
		sp.mu.Unlock()
		t.Fatal("one-shot timer must be disabled after firing")
	}
	if len(sp.st.Triggers) != 1 {
		sp.mu.Unlock()
		t.Fatalf("expected 1 trigger, got %d", len(sp.st.Triggers))
	}
	trig := sp.st.Triggers[0]
	if trig.Topic != "CI Pipeline" {
		sp.mu.Unlock()
		t.Fatalf("fired Trigger.Topic = %q, want %q", trig.Topic, "CI Pipeline")
	}
	prompt := formatDeliverPrompt(routerName, false, "", 200, sp.bin, []*Trigger{trig})
	if !strings.Contains(prompt, "[topic: CI Pipeline]") {
		sp.mu.Unlock()
		t.Fatalf("delivered timer prompt missing topic tag:\n%s", prompt)
	}
	trig.Status = "delivered"
	sp.routerTurnTriggers = []string{trig.ID}
	sp.mu.Unlock()

	// Wake-up reply referencing --re #<trig.ID> without explicit --topic stays in the same topic.
	eWithRe, _ := sp.ReplyWithTopic(mainThread, "CI passed on all shards.", "#"+trig.ID, nil, false, nil, SourceMeta{}, false, "")
	if eWithRe.Topic != "CI Pipeline" {
		t.Fatalf("wake-up reply with --re topic = %q, want %q", eWithRe.Topic, "CI Pipeline")
	}

	// Wake-up reply omitting both --re and --topic on a pure single-timer turn also stays in the same topic.
	ePure, _ := sp.ReplyWithTopic(mainThread, "Wrapped up cleanly.", "", nil, false, nil, SourceMeta{}, false, "")
	if ePure.Topic != "CI Pipeline" {
		t.Fatalf("pure single-timer reply topic = %q, want %q", ePure.Topic, "CI Pipeline")
	}

	// Mixed batch (timer + another chat trigger) without --re/--topic must NOT guess.
	sp.mu.Lock()
	other := sp.ingestLocked("chat", mainThread, "you", "unrelated", "", "", "e999")
	other.Status = "delivered"
	sp.routerTurnTriggers = []string{trig.ID, other.ID}
	sp.mu.Unlock()
	eMixed, _ := sp.ReplyWithTopic(mainThread, "Mixed batch reply.", "", nil, false, nil, SourceMeta{}, false, "")
	if eMixed.Topic != "" {
		t.Fatalf("mixed batch unquoted reply must not guess topic, got %q", eMixed.Topic)
	}
}

func TestSuperTopicsWaitingTimerCacheAnd24hExemption(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	st := &State{
		Threads: map[string]*Thread{},
		Workers: map[string]*Worker{},
	}
	// Seed an old named topic (>36h old) positioned before the 200-entry tail.
	st.Entries = append(st.Entries,
		&Entry{ID: "e1", Role: "user", Thread: mainThread, Topic: "CI Pipeline", Text: "start ci", At: now.Add(-40 * time.Hour)},
		&Entry{ID: "e2", Role: "calico", Thread: mainThread, Topic: "CI Pipeline", Text: "queued remote job", At: now.Add(-36 * time.Hour), Re: &Quote{Entry: "e1"}},
		&Entry{ID: "e3", Role: "user", Thread: mainThread, Topic: "CI Pipeline", Text: "ok keep watching", At: now.Add(-35 * time.Hour), Re: &Quote{Entry: "e2"}},
	)
	// Push e1..e3 past superTopicsMinTail (200).
	for i := 4; i <= 260; i++ {
		st.Entries = append(st.Entries, &Entry{
			ID:     fmt.Sprintf("e%d", i),
			Role:   "user",
			Thread: mainThread,
			Text:   fmt.Sprintf("filler %d", i),
			At:     now.Add(-time.Duration(265-i) * time.Minute),
		})
	}
	// Also add a wholly in-window named topic at the tail.
	st.Entries = append(st.Entries,
		&Entry{ID: "e261", Role: "user", Thread: mainThread, Topic: "Deploy Check", Text: "deploying", At: now.Add(-2 * time.Minute)},
		&Entry{ID: "e262", Role: "calico", Thread: mainThread, Topic: "Deploy Check", Text: "scheduled follow-up", At: now.Add(-time.Minute), Re: &Quote{Entry: "e261"}},
	)

	sp := &Super{st: st, subs: map[chan struct{}]bool{}, nowFn: func() time.Time { return now }}

	// 1) Without any waiting timer, the 35h-old topic is cut off by the 24h window.
	got := projectFixtureTopics(sp, now, nil, nil)
	if len(got) != 1 || got[0].Topic != "Deploy Check" {
		t.Fatalf("expected only the recent conversation before waiting timer, got %+v", got)
	}
	if sp.topicsCache.builds != 1 {
		t.Fatalf("initial builds = %d, want 1", sp.topicsCache.builds)
	}

	// 2) Recurring, disabled, zero-NextRun, and non-main-thread timers must NOT exempt or rebuild.
	st.Timers = []*Timer{
		{ID: "m1", Spec: "daily 09:00", Thread: mainThread, Topic: "CI Pipeline", NextRun: now.Add(time.Hour), Enabled: true},
		{ID: "m2", Spec: "every 2h", Thread: mainThread, Topic: "CI Pipeline", NextRun: now.Add(time.Hour), Enabled: true},
		{ID: "m3", Spec: "in 30m", Thread: mainThread, Topic: "CI Pipeline", NextRun: now.Add(30 * time.Minute), Enabled: false},
		{ID: "m4", Spec: "in 30m", Thread: mainThread, Topic: "CI Pipeline", NextRun: time.Time{}, Enabled: true},
		{ID: "m5", Spec: "in 30m", Thread: "github:org/repo#1", Topic: "CI Pipeline", NextRun: now.Add(30 * time.Minute), Enabled: true},
	}
	got = projectFixtureTopics(sp, now, nil, nil)
	if len(got) != 1 || got[0].Topic != "Deploy Check" {
		t.Fatalf("non-qualifying timers must not exempt topic, got %+v", got)
	}
	if sp.topicsCache.builds != 1 {
		t.Fatalf("non-qualifying timers unexpectedly rebuilt cache: builds=%d, want 1", sp.topicsCache.builds)
	}

	// 3) Adding active one-shot waiting timers (different casing/whitespace) keeps the graph,
	//    exempts the >24h topic, and picks the earliest NextRun.
	laterRun := now.Add(90 * time.Minute)
	earlierRun := now.Add(25 * time.Minute)
	st.Timers = append(st.Timers,
		&Timer{ID: "m6", Spec: "in 90m", Thread: mainThread, Topic: "  ci\tPIPELINE ", NextRun: laterRun, Enabled: true},
		&Timer{ID: "m7", Spec: "at 2026-12-08 12:25", Thread: mainThread, Topic: "ci pipeline", NextRun: earlierRun, Enabled: true},
		&Timer{ID: "m8", Spec: "in 45m", Thread: mainThread, Topic: "Deploy Check", NextRun: now.Add(45 * time.Minute), Enabled: true},
	)
	got = projectFixtureTopics(sp, now, nil, nil)
	if sp.topicsCache.builds != 1 {
		t.Fatalf("adding active one-shot timer must refresh the projection: builds=%d, want 1", sp.topicsCache.builds)
	}
	if len(got) != 2 || got[1].Topic != "CI Pipeline" || !got[1].HasWaitingTimer || got[1].WaitingTimerNextRun == nil || !got[1].WaitingTimerNextRun.Equal(earlierRun) {
		t.Fatalf("unexpected off-window waiting topic view: %+v", got)
	}

	// Cache hits cleanly on repeated call (even advancing now past 24h — waiting timer is exempt).
	got2 := projectFixtureTopics(sp, now.Add(10*time.Hour), nil, nil)
	if sp.topicsCache.builds != 1 || len(got2) != 2 || !got2[1].HasWaitingTimer {
		t.Fatalf("expected cache hit with waiting timer exemption: builds=%d got=%+v", sp.topicsCache.builds, got2)
	}

	// 4) Updating NextRun preserves the graph and reflects the new timestamp.
	newRun := now.Add(15 * time.Minute)
	st.Timers[len(st.Timers)-2].NextRun = newRun
	got3 := projectFixtureTopics(sp, now, nil, nil)
	if sp.topicsCache.builds != 1 || len(got3) != 2 || got3[1].WaitingTimerNextRun == nil || !got3[1].WaitingTimerNextRun.Equal(newRun) {
		t.Fatalf("updating NextRun must refresh the projection: builds=%d got=%+v", sp.topicsCache.builds, got3)
	}

	// 5) The legacy WaitingTimers field still exposes both topics.
	srv := &Server{sup: sp, token: "tok", home: t.TempDir(), web: fstest.MapFS{}}
	sp.s = srv
	sp.mu.Lock()
	wtView := sp.activeWaitingTimersViewLocked()
	sp.mu.Unlock()
	if len(wtView) != 2 {
		t.Fatalf("activeWaitingTimersViewLocked len = %d, want 2 (%+v)", len(wtView), wtView)
	}
	if normalizeTopicKey(wtView[0].Topic) != "ci pipeline" || !wtView[0].NextRun.Equal(newRun) ||
		normalizeTopicKey(wtView[1].Topic) != "deploy check" {
		t.Fatalf("unexpected activeWaitingTimersViewLocked: %+v", wtView)
	}

	// 6) Disabling the one-shot timers removes the >24h topic (self-cleaning).
	st.Timers[len(st.Timers)-3].Enabled = false
	st.Timers[len(st.Timers)-2].Enabled = false
	got4 := projectFixtureTopics(sp, now, nil, nil)
	if sp.topicsCache.builds != 1 || len(got4) != 1 || got4[0].Topic != "Deploy Check" {
		t.Fatalf("disabling waiting timers must clear >24h topic: builds=%d got=%+v", sp.topicsCache.builds, got4)
	}
}

func TestSuperTopicViewJSONOmitsZeroWaitingTimerNextRun(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	wantNextRun := now.Add(30 * time.Minute)
	st := &State{
		Threads: map[string]*Thread{},
		Workers: map[string]*Worker{},
	}
	// Completed topic within 24h (before cutStart) without any active timer.
	st.Entries = append(st.Entries,
		&Entry{ID: "e1", Role: "user", Thread: mainThread, Topic: "Done Topic", Text: "run check", At: now.Add(-3 * time.Hour)},
		&Entry{ID: "e2", Role: "calico", Thread: mainThread, Topic: "Done Topic", Text: "all green", At: now.Add(-2 * time.Hour), Re: &Quote{Entry: "e1"}},
		&Entry{ID: "e3", Role: "user", Thread: mainThread, Topic: "Done Topic", Text: "great", At: now.Add(-90 * time.Minute), Re: &Quote{Entry: "e2"}},
		// Off-window topic with an active one-shot waiting timer.
		&Entry{ID: "e4", Role: "user", Thread: mainThread, Topic: "Waiting Topic", Text: "kick off job", At: now.Add(-30 * time.Hour)},
		&Entry{ID: "e5", Role: "calico", Thread: mainThread, Topic: "Waiting Topic", Text: "watching", At: now.Add(-29 * time.Hour), Re: &Quote{Entry: "e4"}},
		&Entry{ID: "e6", Role: "user", Thread: mainThread, Topic: "Waiting Topic", Text: "ok", At: now.Add(-28 * time.Hour), Re: &Quote{Entry: "e5"}},
	)
	for i := 7; i <= 80; i++ {
		st.Entries = append(st.Entries, &Entry{
			ID:     fmt.Sprintf("e%d", i),
			Role:   "user",
			Thread: mainThread,
			Text:   fmt.Sprintf("filler %d", i),
			At:     now.Add(-time.Duration(85-i) * time.Minute),
		})
	}
	st.Timers = []*Timer{
		{ID: "m1", Spec: "in 30m", Thread: mainThread, Topic: "Waiting Topic", NextRun: wantNextRun, Enabled: true},
	}

	sp := &Super{st: st, subs: map[chan struct{}]bool{}, nowFn: func() time.Time { return now }}
	got := projectFixtureTopics(sp, now, nil, nil)
	if len(got) != 2 {
		t.Fatalf("expected 2 topics, got %d (%+v)", len(got), got)
	}

	byTopic := map[string]SuperTopicView{}
	for _, tv := range got {
		byTopic[tv.Topic] = tv
	}

	doneView, ok := byTopic["Done Topic"]
	if !ok {
		t.Fatalf("missing Done Topic in %+v", got)
	}
	if doneView.HasWaitingTimer || doneView.WaitingTimerNextRun != nil {
		t.Fatalf("Done Topic must not have waiting timer fields set: %+v", doneView)
	}
	doneJSON, err := json.Marshal(doneView)
	if err != nil {
		t.Fatalf("marshal Done Topic: %v", err)
	}
	if strings.Contains(string(doneJSON), "waiting_timer_next_run") || strings.Contains(string(doneJSON), "has_waiting_timer") || strings.Contains(string(doneJSON), "0001-01-01") {
		t.Fatalf("completed topic JSON must omit waiting timer fields and zero time, got: %s", doneJSON)
	}

	waitView, ok := byTopic["Waiting Topic"]
	if !ok {
		t.Fatalf("missing Waiting Topic in %+v", got)
	}
	if !waitView.HasWaitingTimer || waitView.WaitingTimerNextRun == nil || !waitView.WaitingTimerNextRun.Equal(wantNextRun) {
		t.Fatalf("Waiting Topic missing expected timer fields: %+v", waitView)
	}
	waitJSON, err := json.Marshal(waitView)
	if err != nil {
		t.Fatalf("marshal Waiting Topic: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(waitJSON, &decoded); err != nil {
		t.Fatalf("unmarshal Waiting Topic: %v", err)
	}
	if decoded["has_waiting_timer"] != true {
		t.Fatalf("Waiting Topic JSON has_waiting_timer = %v, want true (%s)", decoded["has_waiting_timer"], waitJSON)
	}
	if decoded["waiting_timer_next_run"] != wantNextRun.Format(time.RFC3339) {
		t.Fatalf("Waiting Topic JSON waiting_timer_next_run = %v, want %s (%s)", decoded["waiting_timer_next_run"], wantNextRun.Format(time.RFC3339), waitJSON)
	}
}

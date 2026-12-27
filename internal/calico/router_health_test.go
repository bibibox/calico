package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestComputeRouterHealthTiersAndRestartGuard(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	hubStart := base.Add(-1 * time.Hour)

	// 1. Idle / asleep / dreaming / handover / staleWorking -> empty Health.
	idle := computeRouterHealth("idle", true, false, false, false, false, false, false, time.Time{}, time.Time{}, time.Time{}, hubStart, 0, 12, base)
	if idle.Health != "" || idle.TurnStartedAt != nil || idle.LastProgressAt != nil || idle.StallMinutes != 12 {
		t.Fatalf("idle health unexpected: %+v", idle)
	}
	stale := computeRouterHealth("working", true, false, false, false, true, false, false, base.Add(-5*time.Minute), base.Add(-5*time.Minute), base.Add(-5*time.Minute), hubStart, 4, 12, base)
	if stale.Health != "" {
		t.Fatalf("staleWorking must not report active health, got %+v", stale)
	}

	// 2. Normal active turn (< 2m, recent screen change) -> "active".
	act := computeRouterHealth("working", true, false, false, false, false, false, false, base.Add(-30*time.Second), base.Add(-30*time.Second), base.Add(-5*time.Second), hubStart, 3, 12, base)
	if act.Health != routerHealthActive || act.TurnStartedAt == nil || act.LastProgressAt == nil {
		t.Fatalf("expected active health, got %+v", act)
	}

	// 3. Long active turn (9m) with fresh screen output stays calm monochrome "active" (never "slow" or "stuck").
	longActive := computeRouterHealth("working", true, false, false, false, false, false, false, base.Add(-9*time.Minute), base.Add(-9*time.Minute), base.Add(-10*time.Second), hubStart, 10, 12, base)
	if longActive.Health != routerHealthActive {
		t.Fatalf("long turn with fresh screen output must remain calm active, got %+v", longActive)
	}

	// 4. Retrying -> "slow".
	retry := computeRouterHealth("working", true, false, false, true, false, false, false, base.Add(-10*time.Second), base.Add(-10*time.Second), base.Add(-10*time.Second), hubStart, 1, 12, base)
	if retry.Health != routerHealthSlow {
		t.Fatalf("retrying turn should be slow, got %+v", retry)
	}

	// 5. Screen silent >= 30% of StallMinutes (12m * 30% = 3m36s) with >= 2 samples -> "slow".
	slowSilent := computeRouterHealth("working", true, false, false, false, false, false, false, base.Add(-4*time.Minute), base.Add(-4*time.Minute), base.Add(-4*time.Minute), hubStart, 2, 12, base)
	if slowSilent.Health != routerHealthSlow {
		t.Fatalf("expected slow at 30%% silence, got %+v", slowSilent)
	}

	// 6. Screen silent >= 60% of StallMinutes (12m * 60% = 7m12s) with >= 2 samples -> "stuck".
	stuckSilent := computeRouterHealth("working", true, false, false, false, false, false, false, base.Add(-8*time.Minute), base.Add(-8*time.Minute), base.Add(-8*time.Minute), hubStart, 3, 12, base)
	if stuckSilent.Health != routerHealthStuck {
		t.Fatalf("expected stuck at 60%% silence, got %+v", stuckSilent)
	}

	// 7. Already nudged + silent >= 30% with >= 2 samples -> "stuck".
	nudgedStuck := computeRouterHealth("working", true, false, false, false, false, true, false, base.Add(-4*time.Minute), base.Add(-4*time.Minute), base.Add(-4*time.Minute), hubStart, 2, 12, base)
	if nudgedStuck.Health != routerHealthStuck || !nudgedStuck.Nudged {
		t.Fatalf("expected stuck after nudge + 30%% silence, got %+v", nudgedStuck)
	}

	// 8. Hub restart anti-false-positive: turn started 8m ago, Hub restarted 10s ago -> stays "active" (never slow/stuck).
	recentHubStart := base.Add(-10 * time.Second)
	postRestart0 := computeRouterHealth("working", true, false, false, false, false, false, false, base.Add(-8*time.Minute), base.Add(-8*time.Minute), time.Time{}, recentHubStart, 0, 12, base)
	if postRestart0.Health != routerHealthActive {
		t.Fatalf("post-restart turn with 0 samples must stay active: %+v", postRestart0)
	}
	if postRestart0.LastProgressAt == nil || !postRestart0.LastProgressAt.Equal(recentHubStart) {
		t.Fatalf("post-restart LastProgressAt should clamp to hubStartAt=%v, got %v", recentHubStart, postRestart0.LastProgressAt)
	}
	postRestart1 := computeRouterHealth("working", true, false, false, false, false, false, false, base.Add(-8*time.Minute), base.Add(-8*time.Minute), base.Add(-8*time.Minute), recentHubStart, 2, 12, base)
	if postRestart1.Health != routerHealthActive {
		t.Fatalf("post-restart silence must be bounded by hubStartAt (10s), got %+v", postRestart1)
	}

	// 9. StallMinutes == 0 (watchdog disabled): never escalates to slow/stuck on silence alone.
	disabled := computeRouterHealth("working", true, false, false, false, false, false, false, base.Add(-20*time.Minute), base.Add(-20*time.Minute), base.Add(-20*time.Minute), hubStart, 5, 0, base)
	if disabled.Health != routerHealthActive {
		t.Fatalf("with StallMinutes=0, expected active (never slow/stuck on silence), got %+v", disabled)
	}
}

func TestTopicRouterBusyMultiTopicNudgeAndNonChatAttribution(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 16, 14, 30, 0, 0, time.UTC)
	askedAt := now.Add(-45 * time.Second)

	makeState := func(includeReplyA bool, triggers []*Trigger, turnIDs []string, overrideAsked time.Time) (*State, []SuperTopicView, routerMessageView) {
		entries := []*Entry{
			{ID: "e1", Role: "user", Thread: mainThread, Topic: "Order Pagination", Text: "check order pagination", At: now.Add(-5 * time.Minute)},
			{ID: "e2", Role: "calico", Thread: mainThread, Topic: "Order Pagination", Text: "spawned worker", Re: &Quote{Entry: "e1"}, At: now.Add(-4 * time.Minute)},
			{ID: "e3", Role: "user", Thread: mainThread, Topic: "Release Notes", Text: "update release notes", At: now.Add(-3 * time.Minute)},
			{ID: "e4", Role: "calico", Thread: mainThread, Topic: "Release Notes", Text: "on it", Re: &Quote{Entry: "e3"}, At: now.Add(-2 * time.Minute)},
			{ID: "e5", Role: "user", Thread: mainThread, Topic: "Order Pagination", Text: "any update on pagination?", Re: &Quote{Entry: "e2"}, At: askedAt.Add(-2 * time.Second)},
			{ID: "e6", Role: "user", Thread: mainThread, Topic: "Release Notes", Text: "add migration note too", Re: &Quote{Entry: "e4"}, At: askedAt.Add(-1 * time.Second)},
		}
		if includeReplyA {
			entries = append(entries, &Entry{
				ID: "e7", Role: "calico", Thread: mainThread, Topic: "Order Pagination",
				Text: "Pagination fix is verified.", Re: &Quote{Entry: "e5"}, At: now.Add(-10 * time.Second),
			})
		}
		st := &State{
			Entries:  entries,
			Triggers: triggers,
			Workers: map[string]*Worker{
				"fix-pagination": {
					Name: "fix-pagination", Topic: "Order Pagination", OriginEntry: "e1",
					Status: workerStatusWorking, CreatedAt: now.Add(-4 * time.Minute),
				},
			},
		}
		groups := buildTopicGroups(st.Entries, st.Workers)
		m := routerMessageView{
			askedAt:      overrideAsked,
			askedChat:    true,
			turnTriggers: turnIDs,
			deliverAfter: map[string]int64{},
		}
		if m.askedAt.IsZero() {
			m.askedAt = askedAt
		}
		for _, id := range turnIDs {
			m.deliverAfter[id] = 6
		}
		return st, groups, m
	}

	byTopic := func(list []SuperTopicView, name string) *SuperTopicView {
		for i := range list {
			if list[i].Topic == name {
				return &list[i]
			}
		}
		return nil
	}

	routerWorking := routerView{Alive: true, Status: "working", TurnKind: "chat", Health: routerHealthActive}

	// Subtest 1: Multi-topic same turn -> both topics busy, then Topic A replies and clears while Topic B stays busy.
	trigs := []*Trigger{
		{ID: "t1", Source: "chat", Thread: mainThread, Entry: "e5", Ref: "e5", Status: "delivered", At: askedAt},
		{ID: "t2", Source: "chat", Thread: mainThread, Entry: "e6", Ref: "e6", Status: "delivered", At: askedAt},
	}
	st1, groups1, m1 := makeState(false, trigs, []string{"t1", "t2"}, time.Time{})
	hist1 := indexHistory(st1, nil).reader(st1.Workers)
	ms1, _ := m1.msgStates(st1, hist1, routerWorking, false, now)
	busy1 := m1.topicRouterBusy(st1, hist1, routerWorking, ms1, false)
	topics1, _ := projectTopicsWithBusy(groups1, now, st1, nil, busy1, nil, nil)
	if tpA := byTopic(topics1, "Order Pagination"); tpA == nil || !tpA.RouterBusy || tpA.RouterBusySince == nil {
		t.Fatalf("expected Order Pagination busy, got %+v", tpA)
	}
	if tpB := byTopic(topics1, "Release Notes"); tpB == nil || !tpB.RouterBusy {
		t.Fatalf("expected Release Notes busy, got %+v", tpB)
	}

	st2, groups2, m2 := makeState(true, trigs, []string{"t1", "t2"}, time.Time{})
	hist2 := indexHistory(st2, nil).reader(st2.Workers)
	ms2, _ := m2.msgStates(st2, hist2, routerWorking, false, now)
	busy2 := m2.topicRouterBusy(st2, hist2, routerWorking, ms2, false)
	topics2, _ := projectTopicsWithBusy(groups2, now, st2, nil, busy2, nil, nil)
	if a := byTopic(topics2, "Order Pagination"); a == nil || a.RouterBusy {
		t.Fatalf("expected Order Pagination cleared after mid-turn reply, got %+v", a)
	}
	if b := byTopic(topics2, "Release Notes"); b == nil || !b.RouterBusy {
		t.Fatalf("expected Release Notes still busy, got %+v", b)
	}

	// Subtest 2: Non-chat worker & topic-timer triggers attribute accurately, while global unattributed timers never attach.
	bgTrigs := []*Trigger{
		{ID: "t_wk", Source: "worker", Thread: mainThread, From: "fix-pagination", Ref: "fix-pagination", Status: "delivered", At: askedAt},
		{ID: "t_tm", Source: "timer", Thread: mainThread, Topic: "Release Notes", Status: "delivered", At: askedAt},
		{ID: "t_global_tm", Source: "timer", Thread: mainThread, Topic: "", Status: "delivered", At: askedAt},
		{ID: "t_sys", Source: "system", Thread: mainThread, From: "calico", Text: "ROUTER.md changed", Status: "delivered", At: askedAt},
	}
	routerBg := routerView{Alive: true, Status: "working", TurnKind: "background", Health: routerHealthActive}
	st3, groups3, m3 := makeState(false, bgTrigs, []string{"t_wk", "t_tm", "t_global_tm", "t_sys"}, time.Time{})
	m3.askedChat = false
	hist3 := indexHistory(st3, nil).reader(st3.Workers)
	ms3, _ := m3.msgStates(st3, hist3, routerBg, false, now)
	busy3 := m3.topicRouterBusy(st3, hist3, routerBg, ms3, false)
	topics3, _ := projectTopicsWithBusy(groups3, now, st3, nil, busy3, nil, nil)
	if a := byTopic(topics3, "Order Pagination"); a == nil || !a.RouterBusy || a.RouterBusySince == nil {
		t.Fatalf("expected Order Pagination busy from worker trigger, got %+v", a)
	}
	if b := byTopic(topics3, "Release Notes"); b == nil || !b.RouterBusy || b.RouterBusySince == nil {
		t.Fatalf("expected Release Notes busy from topic timer trigger, got %+v", b)
	}

	// Subtest 3: After a mid-turn nudge refreshes m.askedAt past reply e7's timestamp,
	// hasTurnReplyFor must honor deliverAfter (afterNum > 0) and NOT re-mark Order Pagination busy.
	stNudged, groupsNudged, mNudged := makeState(true, bgTrigs[:2], []string{"t_wk", "t_tm"}, now)
	mNudged.askedChat = false
	histNudged := indexHistory(stNudged, nil).reader(stNudged.Workers)
	msNudged, _ := mNudged.msgStates(stNudged, histNudged, routerBg, false, now)
	busyNudged := mNudged.topicRouterBusy(stNudged, histNudged, routerBg, msNudged, false)
	topicsNudged, _ := projectTopicsWithBusy(groupsNudged, now, stNudged, nil, busyNudged, nil, nil)
	if a := byTopic(topicsNudged, "Order Pagination"); a == nil || a.RouterBusy {
		t.Fatalf("post-nudge refreshed askedAt must not re-mark already-replied topic busy: %+v", a)
	}
	if b := byTopic(topicsNudged, "Release Notes"); b == nil || !b.RouterBusy {
		t.Fatalf("unanswered Release Notes must stay busy after nudge, got %+v", b)
	}

	// Subtest 4: ONLY global unattributed triggers -> zero topics marked RouterBusy.
	onlyGlobal := []*Trigger{
		{ID: "t_global_tm", Source: "timer", Thread: mainThread, Topic: "", Status: "delivered", At: askedAt},
		{ID: "t_sys", Source: "system", Thread: mainThread, From: "calico", Text: "ROUTER.md changed", Status: "delivered", At: askedAt},
	}
	st4, groups4, m4 := makeState(false, onlyGlobal, []string{"t_global_tm", "t_sys"}, time.Time{})
	m4.askedChat = false
	hist4 := indexHistory(st4, nil).reader(st4.Workers)
	ms4, _ := m4.msgStates(st4, hist4, routerBg, false, now)
	busy4 := m4.topicRouterBusy(st4, hist4, routerBg, ms4, false)
	topics4, _ := projectTopicsWithBusy(groups4, now, st4, nil, busy4, nil, nil)
	for _, tp := range topics4 {
		if tp.RouterBusy {
			t.Fatalf("global unattributed triggers must not mark topic %q busy: %+v", tp.Topic, tp)
		}
	}
}

func TestTopicRouterBusySharedOriginMultiWorkerTurnReplyIsolation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 26, 2, 30, 0, 0, time.UTC)
	askedAt := now.Add(-30 * time.Second)
	routerBg := routerView{Alive: true, Status: "working", TurnKind: "background", Health: routerHealthActive}

	evalBusy := func(extraReplies ...*Entry) map[string]bool {
		entries := []*Entry{
			{ID: "e1", Role: "user", Thread: mainThread, Topic: "Auth Timeout", Text: "Parallel: Auth Timeout and Export Speed", At: now.Add(-10 * time.Minute)},
			{ID: "e2", Role: "calico", Thread: mainThread, Topic: "Auth Timeout", Text: "dispatched wk-auth", Re: &Quote{Entry: "e1"}, At: now.Add(-9 * time.Minute)},
			{ID: "e3", Role: "calico", Thread: mainThread, Topic: "Export Speed", Text: "dispatched wk-export", Re: &Quote{Entry: "e1"}, At: now.Add(-9 * time.Minute)},
		}
		entries = append(entries, extraReplies...)
		st := &State{
			Entries: entries,
			Triggers: []*Trigger{
				{ID: "t_auth", Source: "worker", Thread: mainThread, From: "wk-auth", Ref: "wk-auth", Topic: "Auth Timeout", Status: "delivered", At: askedAt},
				{ID: "t_export", Source: "worker", Thread: mainThread, From: "wk-export", Ref: "wk-export", Topic: "Export Speed", Status: "delivered", At: askedAt},
			},
			Workers: map[string]*Worker{
				"wk-auth":   {Name: "wk-auth", Topic: "Auth Timeout", OriginEntry: "e1", Status: "done", CreatedAt: now.Add(-9 * time.Minute)},
				"wk-export": {Name: "wk-export", Topic: "Export Speed", OriginEntry: "e1", Status: "done", CreatedAt: now.Add(-9 * time.Minute)},
			},
		}
		groups := buildTopicGroups(st.Entries, st.Workers)
		m := routerMessageView{
			askedAt:      askedAt,
			turnTriggers: []string{"t_auth", "t_export"},
			deliverAfter: map[string]int64{"t_auth": 3, "t_export": 3},
		}
		hist := indexHistory(st, nil).reader(st.Workers)
		ms, _ := m.msgStates(st, hist, routerBg, false, now)
		busy := m.topicRouterBusy(st, hist, routerBg, ms, false)
		topics, _ := projectTopicsWithBusy(groups, now, st, nil, busy, nil, nil)
		out := map[string]bool{}
		for _, tp := range topics {
			out[tp.Topic] = tp.RouterBusy
		}
		return out
	}

	// 1) Neither worker replied yet -> both sibling topics sharing e1 are RouterBusy.
	b0 := evalBusy()
	if !b0["Auth Timeout"] || !b0["Export Speed"] {
		t.Fatalf("expected both sibling topics busy initially, got %+v", b0)
	}

	// 2) Reply to Auth Timeout referencing shared origin e1 (explicit topic, no Re.Worker):
	//    clears Auth Timeout ONLY; Export Speed must remain RouterBusy.
	b1 := evalBusy(&Entry{
		ID: "e4", Role: "calico", Thread: mainThread, Topic: "Auth Timeout",
		Text: "Auth timeout fixed.", Re: &Quote{Entry: "e1"}, At: now.Add(-5 * time.Second),
	})
	if b1["Auth Timeout"] || !b1["Export Speed"] {
		t.Fatalf("reply to Auth Timeout via shared e1 must not clear Export Speed: %+v", b1)
	}

	// 3) Reply to wk-auth via Re{Entry: e1, Worker: wk-auth} omitting Topic:
	//    also clears Auth Timeout ONLY; Export Speed must remain RouterBusy.
	b2 := evalBusy(&Entry{
		ID: "e4", Role: "calico", Thread: mainThread,
		Text: "wk-auth finished.", Re: &Quote{Entry: "e1", Worker: "wk-auth"}, At: now.Add(-5 * time.Second),
	})
	if b2["Auth Timeout"] || !b2["Export Speed"] {
		t.Fatalf("untagged reply to wk-auth via shared e1 must not clear Export Speed: %+v", b2)
	}

	// 4) Once Export Speed also receives its reply via shared e1, both clear.
	b3 := evalBusy(
		&Entry{ID: "e4", Role: "calico", Thread: mainThread, Topic: "Auth Timeout", Text: "Auth done.", Re: &Quote{Entry: "e1"}, At: now.Add(-8 * time.Second)},
		&Entry{ID: "e5", Role: "calico", Thread: mainThread, Topic: "Export Speed", Text: "Export done.", Re: &Quote{Entry: "e1"}, At: now.Add(-3 * time.Second)},
	)
	if b3["Auth Timeout"] || b3["Export Speed"] {
		t.Fatalf("expected both sibling topics cleared once both replied, got %+v", b3)
	}
}

func TestStateBroadcasterRouterHealthZeroChurnAndTierTransition(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	sp := &Super{
		st:         &State{Settings: Settings{StallMinutes: 12}},
		hubStartAt: now.Add(-1 * time.Hour),
		workerRuntime: workerRuntime{
			lastScreen: map[string]screenMark{
				routerName: {hash: "h1", since: now.Add(-10 * time.Second)},
			},
		},
		routerRuntime: routerRuntime{
			routerAskedAt:       now.Add(-20 * time.Second),
			routerWorkingSince:  now.Add(-20 * time.Second),
			routerScreenSamples: 2,
		},
	}
	live := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "w1:p1", Status: "working", Kind: "claude", Session: "s1"},
	}

	d1 := computeSuperLiveDigestWithHealth(live, sp.routerHealthDigest(live, now))
	if d1.routerHealth != routerHealthActive {
		t.Fatalf("expected active digest, got %+v", d1)
	}

	// Screen moves 10s later: digest MUST remain identical (zero per-second SSE churn).
	sp.lastScreen[routerName] = screenMark{hash: "h2", since: now.Add(5 * time.Second)}
	sp.routerScreenSamples = 3
	d2 := computeSuperLiveDigestWithHealth(live, sp.routerHealthDigest(live, now.Add(10*time.Second)))
	if d2 != d1 {
		t.Fatalf("digest must stay stable within active tier (no SSE churn): d1=%+v d2=%+v", d1, d2)
	}

	// Silence crosses 30% of StallMinutes (4m) -> digest flips to "slow".
	d3 := computeSuperLiveDigestWithHealth(live, sp.routerHealthDigest(live, now.Add(5*time.Minute)))
	if d3.routerHealth != routerHealthSlow || d3 == d2 {
		t.Fatalf("expected transition to slow digest, got %+v", d3)
	}

	// Silence crosses 60% of StallMinutes (8m) -> digest flips to "stuck".
	d4 := computeSuperLiveDigestWithHealth(live, sp.routerHealthDigest(live, now.Add(9*time.Minute)))
	if d4.routerHealth != routerHealthStuck || d4 == d3 {
		t.Fatalf("expected transition to stuck digest, got %+v", d4)
	}
}

func newMockNudgeHerdr(t *testing.T, routerStatus string, failSendKeys, failPrompt bool) (*Herdr, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var methods []string
	conn := &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				line, err := bufio.NewReader(c2).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string `json:"id"`
					Method string `json:"method"`
				}
				_ = json.Unmarshal(line, &req)
				mu.Lock()
				methods = append(methods, req.Method)
				mu.Unlock()
				var resp map[string]any
				switch req.Method {
				case "agent.list":
					name := routerName
					kind := "claude"
					resp = map[string]any{
						"id": req.ID,
						"result": map[string]any{
							"agents": []map[string]any{{
								"pane_id":      "w1:p1",
								"workspace_id": "w1",
								"name":         name,
								"agent":        kind,
								"agent_status": routerStatus,
								"ready":        true,
							}},
						},
					}
				case "pane.send_keys":
					if failSendKeys {
						resp = map[string]any{"id": req.ID, "error": map[string]any{"code": "send_failed", "message": "pane disconnected"}}
					} else {
						resp = map[string]any{"id": req.ID, "result": map[string]any{"ok": true}}
					}
				case "agent.prompt", "pane.send_text", "pane.paste":
					if failPrompt {
						resp = map[string]any{"id": req.ID, "error": map[string]any{"code": "prompt_failed", "message": "prompt rejected"}}
					} else {
						resp = map[string]any{"id": req.ID, "result": map[string]any{"ok": true}}
					}
				default:
					resp = map[string]any{"id": req.ID, "result": map[string]any{}}
				}
				b, _ := json.Marshal(resp)
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}
	h := newHerdr("unused.sock", "local", t.TempDir())
	h.local.conn = conn
	return h, &methods
}

func TestSuperRouterNudgeGuardsAndSyncErrors(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)

	// 1. Stale working guard -> 409 Conflict (must not nudge a verified-idle pane).
	herdrStale, _ := newMockNudgeHerdr(t, "working", false, false)
	srvStale := &Server{herdr: herdrStale}
	spStale := &Super{
		s:  srvStale,
		st: &State{Settings: Settings{RouterKind: "claude", StallMinutes: 10}, Workers: map[string]*Worker{}},
		routerRuntime: routerRuntime{
			routerAskedAt:      now.Add(-8 * time.Minute),
			routerStaleWorking: true,
		},
		nowFn: func() time.Time { return now },
	}
	srvStale.sup = spStale
	rec1 := httptest.NewRecorder()
	srvStale.superNudgeRouter(rec1, httptest.NewRequest(http.MethodPost, "/api/super/router/nudge", nil))
	if rec1.Code != http.StatusConflict {
		t.Fatalf("staleWorking nudge should return 409, got %d (%s)", rec1.Code, rec1.Body.String())
	}

	// 2. Retrying on idle pane -> cancels routerRetryTimer, skips Esc, prompts directly, returns 200 OK.
	herdrRetry, methodsRetry := newMockNudgeHerdr(t, "idle", false, false)
	srvRetry := &Server{herdr: herdrRetry}
	retryTimer := time.NewTimer(time.Hour)
	defer retryTimer.Stop()
	spRetry := &Super{
		s:  srvRetry,
		st: &State{Settings: Settings{RouterKind: "claude", StallMinutes: 10}, Workers: map[string]*Worker{}},
		routerRuntime: routerRuntime{
			routerAskedAt:    now.Add(-2 * time.Minute),
			routerRetrying:   true,
			routerRetryTimer: retryTimer,
		},
		nowFn: func() time.Time { return now },
	}
	srvRetry.sup = spRetry
	rec2 := httptest.NewRecorder()
	srvRetry.superNudgeRouter(rec2, httptest.NewRequest(http.MethodPost, "/api/super/router/nudge", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("retrying manual nudge should return 200, got %d (%s)", rec2.Code, rec2.Body.String())
	}
	spRetry.mu.Lock()
	stillRetrying := spRetry.routerRetrying || spRetry.routerRetryTimer != nil
	spRetry.mu.Unlock()
	if stillRetrying {
		t.Fatal("manual nudge during retry must cancel routerRetryTimer and clear routerRetrying")
	}
	for _, m := range *methodsRetry {
		if m == "pane.send_keys" {
			t.Fatalf("manual nudge on idle retrying pane must not send Esc: methods=%v", *methodsRetry)
		}
	}

	// 3. Synchronous send_keys failure -> returns 502 Bad Gateway (never fake 202 swallowing error).
	herdrFail, _ := newMockNudgeHerdr(t, "working", true, false)
	srvFail := &Server{herdr: herdrFail}
	spFail := &Super{
		s:  srvFail,
		st: &State{Settings: Settings{RouterKind: "claude", StallMinutes: 10}, Workers: map[string]*Worker{}},
		routerRuntime: routerRuntime{
			routerAskedAt: now.Add(-8 * time.Minute),
		},
		nowFn: func() time.Time { return now },
	}
	srvFail.sup = spFail
	rec3 := httptest.NewRecorder()
	srvFail.superNudgeRouter(rec3, httptest.NewRequest(http.MethodPost, "/api/super/router/nudge", nil))
	if rec3.Code != http.StatusBadGateway {
		t.Fatalf("failed pane.send_keys must surface 502 synchronously, got %d (%s)", rec3.Code, rec3.Body.String())
	}
}

func TestSuperViewRouterHealthJSONAndNudgeConflict(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	sp := &Super{
		st: &State{
			Settings: Settings{RouterKind: "claude", StallMinutes: 10},
			Workers:  map[string]*Worker{},
		},
		hubStartAt: now.Add(-1 * time.Hour),
		nowFn:      func() time.Time { return now },
		workerRuntime: workerRuntime{
			lastScreen: map[string]screenMark{
				routerName: {hash: "abc", since: now.Add(-7 * time.Minute)},
			},
		},
		routerRuntime: routerRuntime{
			routerAskedAt:       now.Add(-7 * time.Minute),
			routerWorkingSince:  now.Add(-7 * time.Minute),
			routerScreenSamples: 4,
		},
	}
	srv := &Server{sup: sp}
	live := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "w1:p1", Status: "working", Kind: "claude"},
	}
	sv := srv.superStateFromLive(context.Background(), live, workerLiveSnapshot{at: now}, superStateOpts{}, nil)
	if sv.Router.Health != routerHealthStuck || sv.Router.StallMinutes != 10 || sv.Router.TurnStartedAt == nil || sv.Router.LastProgressAt == nil {
		t.Fatalf("unexpected router health view: %+v", sv.Router)
	}
	raw, err := json.Marshal(sv.Router)
	if err != nil {
		t.Fatalf("marshal routerView: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal routerView: %v", err)
	}
	for _, key := range []string{"turn_started_at", "last_progress_at", "stall_minutes", "health"} {
		if _, ok := m[key]; !ok {
			t.Fatalf("routerView JSON missing expected key %q: %s", key, string(raw))
		}
	}

	// POST /api/super/router/nudge returns 409 when herdr/router is unavailable.
	req := httptest.NewRequest(http.MethodPost, "/api/super/router/nudge", nil)
	rec := httptest.NewRecorder()
	srv.superNudgeRouter(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when router unavailable, got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestRouterThinkingTopicsScope(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	askedAt := now.Add(-20 * time.Second)
	liveWorking := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "w1:p1", Status: "working", Kind: "claude"},
	}
	liveIdle := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "w1:p1", Status: "idle", Kind: "claude"},
	}
	hasTopic := func(list *[]string, key string) bool {
		if list == nil {
			return false
		}
		want := normalizeTopicKey(key)
		for _, v := range *list {
			if v == want {
				return true
			}
		}
		return false
	}

	newBase := func() (*Server, *Super) {
		srv, sp := newThinkingTimingTestServer(t)
		sp.nowFn = func() time.Time { return now }
		sp.mu.Lock()
		e1 := sp.addEntryLocked("user", mainThread, "排查订单分页", "", "")
		e1.Topic, e1.At = "Order Pagination", now.Add(-10*time.Minute)
		e2 := sp.addEntryReLocked("calico", mainThread, "已收到分页问题", "", "", &Quote{Entry: e1.ID})
		e2.Topic, e2.At = "Order Pagination", now.Add(-9*time.Minute)
		e3 := sp.addEntryLocked("user", mainThread, "整理发布日志", "", "")
		e3.Topic, e3.At = "Release Notes", now.Add(-8*time.Minute)
		e4 := sp.addEntryReLocked("calico", mainThread, "正在整理日志", "", "", &Quote{Entry: e3.ID})
		e4.Topic, e4.At = "Release Notes", now.Add(-7*time.Minute)
		e5 := sp.addEntryLocked("user", mainThread, "核对数据库索引", "", "")
		e5.Topic, e5.At = "DB Indexes", now.Add(-6*time.Minute)
		e6 := sp.addEntryReLocked("calico", mainThread, "索引正常", "", "", &Quote{Entry: e5.ID})
		e6.Topic, e6.At = "DB Indexes", now.Add(-5*time.Minute)
		sp.st.Workers["wk-release"] = &Worker{
			Name: "wk-release", Topic: "Release Notes", OriginEntry: e3.ID,
			Status: workerStatusWorking, CreatedAt: now.Add(-7 * time.Minute),
		}
		sp.mu.Unlock()
		return srv, sp
	}

	t.Run("idle and pure background omit thinking_topics from JSON", func(t *testing.T) {
		t.Parallel()
		srv, sp := newBase()
		vIdle := srv.superStateWithLive(liveIdle)
		if vIdle.Router.ThinkingTopics != nil {
			t.Fatalf("idle router must leave ThinkingTopics nil, got %v", *vIdle.Router.ThinkingTopics)
		}
		rawIdle, _ := json.Marshal(vIdle.Router)
		var mIdle map[string]any
		_ = json.Unmarshal(rawIdle, &mIdle)
		if _, ok := mIdle["thinking_topics"]; ok {
			t.Fatalf("idle router JSON must omit thinking_topics: %s", string(rawIdle))
		}

		sp.mu.Lock()
		tBg := sp.ingestLocked("worker", mainThread, "wk-release", "worker done", "", routerName, "wk-release")
		tBg.Status, tBg.At = "delivered", askedAt
		sp.routerAskedAt = askedAt
		sp.routerAskedChat = false
		sp.routerTurnTriggers = []string{tBg.ID}
		sp.mu.Unlock()

		vBg := srv.superStateWithLive(liveWorking)
		if vBg.Router.TurnKind != "background" || vBg.Router.ThinkingTopics != nil {
			t.Fatalf("pure background turn must keep ThinkingTopics nil, got turn_kind=%q thinking=%v", vBg.Router.TurnKind, vBg.Router.ThinkingTopics)
		}
	})

	t.Run("queued chat and active single/multi-topic batch narrow accurately and clear on reply", func(t *testing.T) {
		t.Parallel()
		srv, sp := newBase()

		// 1) Queued human chat in Order Pagination while idle -> only Order Pagination in thinking_topics.
		sp.mu.Lock()
		uA := sp.addEntryReLocked("user", mainThread, "分页还有个边界 case", "", "", &Quote{Entry: "e2"})
		uA.Topic, uA.At = "Order Pagination", askedAt.Add(-3*time.Second)
		tA := sp.ingestLocked("chat", mainThread, "you", uA.Text, "", "", uA.ID)
		tA.At = uA.At
		sp.mu.Unlock()

		vQueued := srv.superStateWithLive(liveIdle)
		if !vQueued.Router.QueuedChat || !hasTopic(vQueued.Router.ThinkingTopics, "Order Pagination") || !hasTopic(vQueued.Router.ThinkingTopics, "e1") {
			t.Fatalf("queued chat should include Order Pagination + root e1, got %+v", vQueued.Router.ThinkingTopics)
		}
		if hasTopic(vQueued.Router.ThinkingTopics, "Release Notes") || hasTopic(vQueued.Router.ThinkingTopics, "DB Indexes") {
			t.Fatalf("queued chat must not leak unrelated topics: %+v", *vQueued.Router.ThinkingTopics)
		}

		// 2) Deliver batch covering BOTH Order Pagination (chat) and Release Notes (chat), leaving DB Indexes untouched.
		sp.mu.Lock()
		uB := sp.addEntryReLocked("user", mainThread, "顺便补上迁移说明", "", "", &Quote{Entry: "e4"})
		uB.Topic, uB.At = "Release Notes", askedAt.Add(-2*time.Second)
		tB := sp.ingestLocked("chat", mainThread, "you", uB.Text, "", "", uB.ID)
		tB.At = uB.At
		tA.Status, tB.Status = "delivered", "delivered"
		sp.routerAskedAt = askedAt
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tA.ID, tB.ID}
		sp.mu.Unlock()

		vBatch := srv.superStateWithLive(liveWorking)
		if vBatch.Router.TurnKind != "chat" || vBatch.Router.Replied {
			t.Fatalf("expected active chat turn, got %+v", vBatch.Router)
		}
		if !hasTopic(vBatch.Router.ThinkingTopics, "Order Pagination") || !hasTopic(vBatch.Router.ThinkingTopics, "Release Notes") {
			t.Fatalf("multi-topic batch must include both active topics, got %+v", vBatch.Router.ThinkingTopics)
		}
		if hasTopic(vBatch.Router.ThinkingTopics, "DB Indexes") {
			t.Fatalf("unrelated DB Indexes must not appear in ThinkingTopics: %+v", *vBatch.Router.ThinkingTopics)
		}

		// 3) Mid-turn Calico replies ONLY to Order Pagination -> clears Order Pagination immediately, keeps Release Notes!
		sp.mu.Lock()
		rA := sp.addEntryReLocked("calico", mainThread, "分页边界已修。", "", "", &Quote{Entry: uA.ID, Who: "你", Text: uA.Text})
		rA.Topic, rA.At = "Order Pagination", now.Add(-5*time.Second)
		sp.mu.Unlock()

		vMid := srv.superStateWithLive(liveWorking)
		if vMid.Router.Replied || vMid.Router.TurnKind != "chat" {
			t.Fatalf("turn with remaining unanswered Release Notes must stay active chat: %+v", vMid.Router)
		}
		if hasTopic(vMid.Router.ThinkingTopics, "Order Pagination") {
			t.Fatalf("answered Order Pagination must clear immediately from ThinkingTopics: %+v", *vMid.Router.ThinkingTopics)
		}
		if !hasTopic(vMid.Router.ThinkingTopics, "Release Notes") {
			t.Fatalf("unanswered Release Notes must remain in ThinkingTopics: %+v", *vMid.Router.ThinkingTopics)
		}

		// 4) Calico replies to Release Notes -> Replied=true, ThinkingTopics=nil (cleanly omitted).
		sp.mu.Lock()
		rB := sp.addEntryReLocked("calico", mainThread, "迁移说明已补。", "", "", &Quote{Entry: uB.ID, Who: "你", Text: uB.Text})
		rB.Topic, rB.At = "Release Notes", now.Add(-2*time.Second)
		sp.mu.Unlock()

		vDone := srv.superStateWithLive(liveWorking)
		if !vDone.Router.Replied || vDone.Router.ThinkingTopics != nil {
			t.Fatalf("finished turn must set Replied=true and clear ThinkingTopics, got replied=%v thinking=%v", vDone.Router.Replied, vDone.Router.ThinkingTopics)
		}
	})

	t.Run("mixed chat plus piggybacked worker/timer excludes global unattributed events and bg+queued stays isolated", func(t *testing.T) {
		t.Parallel()
		srv, sp := newBase()

		// A) Background worker for Release Notes + queued chat in Order Pagination -> only Order Pagination in ThinkingTopics!
		sp.mu.Lock()
		tWk := sp.ingestLocked("worker", mainThread, "wk-release", "release worker report", "", routerName, "wk-release")
		tWk.Status, tWk.At = "delivered", askedAt
		tGlobal := sp.ingestLocked("timer", mainThread, "timer", "global tick", "", routerName, "")
		tGlobal.Status, tGlobal.At = "delivered", askedAt
		sp.routerAskedAt = askedAt
		sp.routerAskedChat = false
		sp.routerTurnTriggers = []string{tWk.ID, tGlobal.ID}

		uA := sp.addEntryReLocked("user", mainThread, "顺便问一下分页", "", "", &Quote{Entry: "e2"})
		uA.Topic, uA.At = "Order Pagination", askedAt.Add(1*time.Second)
		tA := sp.ingestLocked("chat", mainThread, "you", uA.Text, "", "", uA.ID)
		tA.At = uA.At
		sp.mu.Unlock()

		vBgQueued := srv.superStateWithLive(liveWorking)
		if vBgQueued.Router.TurnKind != "background" || !vBgQueued.Router.QueuedChat {
			t.Fatalf("expected background turn + queued chat, got %+v", vBgQueued.Router)
		}
		if !hasTopic(vBgQueued.Router.ThinkingTopics, "Order Pagination") {
			t.Fatalf("queued Order Pagination must be in ThinkingTopics: %+v", vBgQueued.Router.ThinkingTopics)
		}
		if hasTopic(vBgQueued.Router.ThinkingTopics, "Release Notes") || hasTopic(vBgQueued.Router.ThinkingTopics, "DB Indexes") {
			t.Fatalf("background turn topic Release Notes must NOT leak into queued chat ThinkingTopics: %+v", *vBgQueued.Router.ThinkingTopics)
		}

		// B) Now promote tA into the active chat turn alongside tWk (Release Notes) and tGlobal (no topic).
		sp.mu.Lock()
		tA.Status = "delivered"
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tA.ID, tWk.ID, tGlobal.ID}
		sp.mu.Unlock()

		vMixed := srv.superStateWithLive(liveWorking)
		if vMixed.Router.TurnKind != "chat" {
			t.Fatalf("expected active chat turn, got %+v", vMixed.Router)
		}
		if !hasTopic(vMixed.Router.ThinkingTopics, "Order Pagination") || !hasTopic(vMixed.Router.ThinkingTopics, "Release Notes") {
			t.Fatalf("mixed active chat batch should include both Order Pagination and piggybacked Release Notes, got %+v", vMixed.Router.ThinkingTopics)
		}
		if hasTopic(vMixed.Router.ThinkingTopics, "DB Indexes") {
			t.Fatalf("unrelated DB Indexes must not appear: %+v", *vMixed.Router.ThinkingTopics)
		}
	})

	t.Run("untagged general message, unnamed thread, and legacy unattributed chat turn emit explicit non-nil thinking_topics", func(t *testing.T) {
		t.Parallel()
		srv, sp := newBase()

		// 1) Untagged brand-new main-chat message (no topic, no Re) -> emits its entry ID, never matches Order Pagination.
		sp.mu.Lock()
		uGen := sp.addEntryLocked("user", mainThread, "今天天气怎么样", "", "")
		uGen.At = askedAt.Add(-1 * time.Second)
		tGen := sp.ingestLocked("chat", mainThread, "you", uGen.Text, "", "", uGen.ID)
		tGen.Status, tGen.At = "delivered", askedAt
		sp.routerAskedAt = askedAt
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tGen.ID}
		sp.mu.Unlock()

		vGen := srv.superStateWithLive(liveWorking)
		if vGen.Router.ThinkingTopics == nil || !hasTopic(vGen.Router.ThinkingTopics, uGen.ID) {
			t.Fatalf("untagged general message should emit non-nil ThinkingTopics containing %s, got %+v", uGen.ID, vGen.Router.ThinkingTopics)
		}
		if hasTopic(vGen.Router.ThinkingTopics, "Order Pagination") {
			t.Fatalf("untagged general message must not match Order Pagination: %+v", *vGen.Router.ThinkingTopics)
		}

		// 2) Unnamed reply thread (root -> reply, topic="") -> emits root ID so thread view matches!
		sp.mu.Lock()
		uRoot := sp.addEntryLocked("user", mainThread, "一条无标题线程起点", "", "")
		uRoot.At = now.Add(-3 * time.Minute)
		cRoot := sp.addEntryReLocked("calico", mainThread, "收到", "", "", &Quote{Entry: uRoot.ID})
		cRoot.At = now.Add(-2 * time.Minute)
		uFollow := sp.addEntryReLocked("user", mainThread, "继续追问", "", "", &Quote{Entry: cRoot.ID})
		uFollow.At = askedAt.Add(-500 * time.Millisecond)
		tFollow := sp.ingestLocked("chat", mainThread, "you", uFollow.Text, "", "", uFollow.ID)
		tFollow.Status, tFollow.At = "delivered", askedAt
		sp.routerTurnTriggers = []string{tFollow.ID}
		sp.mu.Unlock()

		vUnnamed := srv.superStateWithLive(liveWorking)
		if !hasTopic(vUnnamed.Router.ThinkingTopics, uRoot.ID) {
			t.Fatalf("unnamed reply thread should emit root ID %s, got %+v", uRoot.ID, vUnnamed.Router.ThinkingTopics)
		}
		if hasTopic(vUnnamed.Router.ThinkingTopics, "Order Pagination") {
			t.Fatalf("unnamed reply thread must not match Order Pagination: %+v", *vUnnamed.Router.ThinkingTopics)
		}

		// 3) Legacy unattributed chat turn (askedChat=true, empty turnTriggers) -> explicit empty JSON array [] (not omitted!).
		sp.mu.Lock()
		sp.routerTurnTriggers = nil
		sp.mu.Unlock()

		vEmpty := srv.superStateWithLive(liveWorking)
		if vEmpty.Router.ThinkingTopics == nil || len(*vEmpty.Router.ThinkingTopics) != 0 {
			t.Fatalf("unattributed active chat turn must emit non-nil empty ThinkingTopics, got %+v", vEmpty.Router.ThinkingTopics)
		}
		rawEmpty, err := json.Marshal(vEmpty.Router)
		if err != nil {
			t.Fatalf("marshal routerView: %v", err)
		}
		var mEmpty map[string]any
		if err := json.Unmarshal(rawEmpty, &mEmpty); err != nil {
			t.Fatalf("unmarshal routerView: %v", err)
		}
		arr, ok := mEmpty["thinking_topics"].([]any)
		if !ok || len(arr) != 0 {
			t.Fatalf("expected JSON \"thinking_topics\":[] for unattributed chat turn, got %s", string(rawEmpty))
		}
	})
}

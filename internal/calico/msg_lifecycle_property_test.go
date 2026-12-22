package calico

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

// Property-based tests for message lifecycle accounting (msg_lifecycle.go),
// duplicate quick-option supersession (dup_opts.go), and smart pending
// resolution (smart_pending.go).

func newMLPropHarness(t *testing.T) (*Server, *Super, *sql.DB, func(method, path string, body any) *httptest.ResponseRecorder) {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{
		token: "test-tok",
		home:  dir,
		web:   fstest.MapFS{},
		auths: newAuth(db, "test-tok"),
	}
	sp := &Super{
		s:    srv,
		db:   db,
		dir:  dir,
		bin:  "calico",
		st:   st,
		subs: map[chan struct{}]bool{},
		deliveryQueue: deliveryQueue{
			sayDedup:               map[string]sayReceipt{},
			routerDebounceDisabled: true,
		},
	}
	srv.sup = sp
	mux := http.NewServeMux()
	srv.superRoutes(mux)

	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatalf("encode %s %s: %v", method, path, err)
			}
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	return srv, sp, db, call
}

// TestOptionSetsDuplicatePropertyAlgebra validates symmetry, reflexivity,
// permutation/whitespace/duplicate-element invariance, and conservative fuzzy
// Jaccard boundaries for dup_opts.go across deterministic random inputs.
func TestOptionSetsDuplicatePropertyAlgebra(t *testing.T) {
	t.Parallel()
	vocab := []string{
		"Approve", "Cancel", "Ship now", "Wait for CI",
		"Merge branch", "Rebase first", "Keep draft", "Retry job",
		"直接合并", "稍后再看", "跳过此步", "立即执行",
	}
	rng := rand.New(rand.NewSource(424242))

	randOpts := func() []string {
		n := rng.Intn(7) // 0..6
		out := make([]string, 0, n)
		for i := 0; i < n; i++ {
			if rng.Intn(10) == 0 {
				out = append(out, "   \t  ")
				continue
			}
			out = append(out, vocab[rng.Intn(len(vocab))])
		}
		return out
	}

	perturb := func(in []string) []string {
		var out []string
		for _, s := range in {
			// Inject random whitespace around and between tokens.
			parts := strings.Fields(s)
			if len(parts) > 0 {
				ws := strings.Repeat(" ", 1+rng.Intn(3))
				if rng.Intn(2) == 0 {
					ws = "\t "
				}
				padded := "  " + strings.Join(parts, ws) + "\t "
				out = append(out, padded)
				// Occasionally duplicate an option label.
				if rng.Intn(3) == 0 {
					out = append(out, s)
				}
			}
		}
		// Shuffle order.
		rng.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
		return out
	}

	for iter := 0; iter < 600; iter++ {
		a := randOpts()
		b := randOpts()
		sa, sb := optLabelSet(a), optLabelSet(b)

		// 1. Reflexivity (for non-empty normalized sets) & empty rejection.
		if len(sa) == 0 {
			if sameOptionSet(a, a) || optionSetsDuplicate(a, a) {
				t.Fatalf("iter=%d: empty normalized set %q must never self-match", iter, a)
			}
		} else {
			if !sameOptionSet(a, a) || !optionSetsDuplicate(a, a) {
				t.Fatalf("iter=%d: non-empty set %q failed reflexivity", iter, a)
			}
		}

		// 2. Symmetry.
		if sameOptionSet(a, b) != sameOptionSet(b, a) {
			t.Fatalf("iter=%d: sameOptionSet not symmetric for %q vs %q", iter, a, b)
		}
		dupAB := optionSetsDuplicate(a, b)
		dupBA := optionSetsDuplicate(b, a)
		if dupAB != dupBA {
			t.Fatalf("iter=%d: optionSetsDuplicate not symmetric for %q vs %q", iter, a, b)
		}

		// 3. Exact equality implies duplicate.
		if sameOptionSet(a, b) && !dupAB {
			t.Fatalf("iter=%d: sameOptionSet true but optionSetsDuplicate false for %q vs %q", iter, a, b)
		}

		// 4. Permutation, duplicate-element, and whitespace invariance.
		aPert := perturb(a)
		if len(sa) > 0 {
			if !sameOptionSet(a, aPert) {
				t.Fatalf("iter=%d: perturbed set %q != original %q", iter, aPert, a)
			}
			if optionSetsDuplicate(aPert, b) != dupAB {
				t.Fatalf("iter=%d: optionSetsDuplicate changed under perturbation: orig=%v pert=%v (a=%q, a'=%q, b=%q)",
					iter, dupAB, optionSetsDuplicate(aPert, b), a, aPert, b)
			}
		}

		// 5. Fuzzy threshold invariant: if duplicate without exact equality,
		//    must satisfy shared >= dupOptMinShared && Jaccard >= dupOptJaccardFloor.
		if dupAB && !sameOptionSet(a, b) {
			shared := 0
			for k := range sa {
				if _, ok := sb[k]; ok {
					shared++
				}
			}
			union := len(sa) + len(sb) - shared
			if shared < dupOptMinShared || float64(shared)/float64(union) < dupOptJaccardFloor {
				t.Fatalf("iter=%d: fuzzy duplicate violated floor (shared=%d union=%d): a=%q b=%q", iter, shared, union, a, b)
			}
		}
	}
}

func mlPropAssertInvariants(
	t *testing.T,
	seed int64,
	step int,
	opDesc string,
	sp *Super,
	humanMsgIDs []string,
	checkCardIDs map[string]bool,
	routerAlive bool,
	routerStatus string,
	now time.Time,
) {
	t.Helper()
	sp.mu.Lock()
	defer sp.mu.Unlock()

	byID := make(map[string]*Entry, len(sp.st.Entries))
	for _, e := range sp.st.Entries {
		if e != nil && e.ID != "" {
			byID[e.ID] = e
		}
	}

	// ---- Invariant 1: No lost human messages (conservation of lifecycle state) ----
	rv := routerView{Alive: routerAlive, Status: routerStatus}
	msgStates, procEntries := sp.computeMsgStatesLocked(rv, sp.routerRetrying, now)

	// processingEntries must exactly match entries with State == "processing".
	for eid, st := range msgStates {
		if st.State == "processing" && !procEntries[eid] {
			t.Fatalf("seed=%d step=%d (%s): msgStates[%s]=processing missing from processingEntries", seed, step, opDesc, eid)
		}
		if st.State != "processing" && procEntries[eid] {
			t.Fatalf("seed=%d step=%d (%s): processingEntries contains non-processing entry %s (%+v)", seed, step, opDesc, eid, st)
		}
	}

	for _, eid := range humanMsgIDs {
		e := byID[eid]
		if e == nil {
			t.Fatalf("seed=%d step=%d (%s): human entry %s vanished from sp.st.Entries", seed, step, opDesc, eid)
		}
		// Collect all chat triggers targeting this entry.
		var trigIDs []string
		for _, tr := range sp.st.Triggers {
			if tr != nil && tr.Source == "chat" && normalizeThreadID(tr.Thread) == mainThread && chatTriggerEntryID(tr) == eid {
				trigIDs = append(trigIDs, tr.ID)
			}
		}
		if len(trigIDs) == 0 {
			t.Fatalf("seed=%d step=%d (%s): human entry %s has zero backing chat triggers", seed, step, opDesc, eid)
		}
		if _, hasLiveState := msgStates[eid]; hasLiveState {
			continue
		}
		if e.SilentAck {
			continue
		}
		answered, _ := sp.classifyChatTriggersLocked(trigIDs, time.Time{}, nil)
		if len(answered) > 0 {
			continue
		}
		t.Fatalf("seed=%d step=%d (%s): LOST MESSAGE! human entry %s is neither queued/processing/missed, nor SilentAck, nor answered (triggers=%v, routerAskedAt=%v, turnTrigs=%v)",
			seed, step, opDesc, eid, trigIDs, sp.routerAskedAt, sp.routerTurnTriggers)
	}

	// ---- Invariant 2: No ghost pending items ----
	pending := sp.pendingForThreadLocked(mainThread, now)
	seenPending := make(map[string]bool, len(pending))
	for i, p := range pending {
		if p.ID == "" {
			t.Fatalf("seed=%d step=%d (%s): pending item at index %d has empty ID", seed, step, opDesc, i)
		}
		if seenPending[p.ID] {
			t.Fatalf("seed=%d step=%d (%s): duplicate pending item ID %s", seed, step, opDesc, p.ID)
		}
		seenPending[p.ID] = true

		e := byID[p.ID]
		if e == nil {
			e = sp.entryByIDCachedLocked(p.ID)
		}
		if e == nil {
			t.Fatalf("seed=%d step=%d (%s): ghost pending item %s has no backing entry", seed, step, opDesc, p.ID)
		}
		if e.Role != "calico" || normalizeThreadID(e.Thread) != mainThread {
			t.Fatalf("seed=%d step=%d (%s): ghost pending item %s has invalid role=%q thread=%q", seed, step, opDesc, p.ID, e.Role, e.Thread)
		}
		if e.Pick != nil {
			t.Fatalf("seed=%d step=%d (%s): ghost pending item %s already has Pick=%+v", seed, step, opDesc, p.ID, e.Pick)
		}
		if sp.st.Dismissed[p.ID] {
			t.Fatalf("seed=%d step=%d (%s): ghost pending item %s is already in Dismissed", seed, step, opDesc, p.ID)
		}
		if len(cleanOptions(e.Options)) == 0 && !e.Check {
			t.Fatalf("seed=%d step=%d (%s): ghost pending item %s has neither options nor check", seed, step, opDesc, p.ID)
		}
		// Ordering monotonicity: (pendingKindRank asc, At desc, idNum desc, ID desc).
		if i > 0 {
			prev := pending[i-1]
			rPrev, rCur := pendingKindRank(prev), pendingKindRank(p)
			if rPrev > rCur {
				t.Fatalf("seed=%d step=%d (%s): pending sort violated rank order: %+v before %+v", seed, step, opDesc, prev, p)
			}
			if rPrev == rCur && prev.At.Before(p.At) {
				t.Fatalf("seed=%d step=%d (%s): pending sort violated timestamp order: %+v before %+v", seed, step, opDesc, prev, p)
			}
		}
	}

	// Closed/resolved entries must never linger in sp.st.PendingIDs (no ghost tracker residue).
	for _, pid := range sp.st.PendingIDs {
		if sp.st.Dismissed[pid] {
			t.Fatalf("seed=%d step=%d (%s): ghost PendingIDs entry %s is already Dismissed", seed, step, opDesc, pid)
		}
		if e := byID[pid]; e != nil && e.Pick != nil {
			t.Fatalf("seed=%d step=%d (%s): ghost PendingIDs entry %s already has Pick=%+v", seed, step, opDesc, pid, e.Pick)
		}
	}

	// Pure --check items must NEVER be receded or superseded or option-picked.
	for cid := range checkCardIDs {
		e := byID[cid]
		if e == nil || e.Pick == nil {
			continue
		}
		if e.Pick.State == PickStateReceded || e.Pick.State == PickStateSuperseded || e.Pick.State == "picked" {
			t.Fatalf("seed=%d step=%d (%s): pure --check entry %s illegally transitioned to Pick.State=%q",
				seed, step, opDesc, cid, e.Pick.State)
		}
	}

	// ---- Invariant 3: Option supersession structure & idempotency ----
	for _, e := range sp.st.Entries {
		if e == nil || e.Pick == nil || e.Pick.State != PickStateSuperseded {
			continue
		}
		if e.Pick.By == "" || e.Pick.By == e.ID {
			t.Fatalf("seed=%d step=%d (%s): superseded entry %s has invalid Pick.By=%q", seed, step, opDesc, e.ID, e.Pick.By)
		}
		if !sp.st.Dismissed[e.ID] {
			t.Fatalf("seed=%d step=%d (%s): superseded entry %s missing Dismissed=true", seed, step, opDesc, e.ID)
		}
		if seenPending[e.ID] {
			t.Fatalf("seed=%d step=%d (%s): superseded entry %s still appears in pending", seed, step, opDesc, e.ID)
		}
		// Chain compression: Pick.By must not point to another superseded card.
		if target := byID[e.Pick.By]; target != nil && target.Pick != nil && target.Pick.State == PickStateSuperseded {
			t.Fatalf("seed=%d step=%d (%s): uncompressed supersession chain %s -> %s -> %s",
				seed, step, opDesc, e.ID, target.ID, target.Pick.By)
		}
	}
}

// TestMsgLifecycleAndPendingPropertyEventStream feeds deterministic randomized
// event streams across multiple seeds into the real msg_lifecycle / dup_opts /
// smart_pending pipelines, asserting zero lost messages, zero ghost pending
// items, and idempotent option deduplication after every transition.
func TestMsgLifecycleAndPendingPropertyEventStream(t *testing.T) {
	t.Parallel()
	seeds := []int64{1001, 2002, 3003, 4004, 5005, 6006, 7007, 8008}

	// Option pools designed to trigger exact duplicates, fuzzy duplicates (3/4),
	// and disjoint sibling cards across multiple topics.
	optionPools := [][]string{
		{"直接合并", "再看看"},
		{"  再看看 ", "直接合并", "直接合并"}, // exact dup (reordered + whitespace + duplicate element)
		{"Approve", "Reject", "Defer"},
		{"Approve", "Reject", "Defer", "Ask team"}, // fuzzy dup (3/4 = 0.75 >= 0.67)
		{"Restart service", "Keep running"},
		{"Deploy staging", "Deploy prod", "Abort"},
	}
	topics := []string{"", "Release", "Auth"}

	for _, seed := range seeds {
		seed := seed
		t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			t.Parallel()
			_, sp, db, call := newMLPropHarness(t)
			rng := rand.New(rand.NewSource(seed))

			var humanMsgIDs []string
			var optCardIDs []string
			checkCardIDs := map[string]bool{}
			routerAlive := true
			routerStatus := "idle"

			postSay := func(payload map[string]any) (entryID, trigID string, dup bool) {
				rec := call(http.MethodPost, "/api/super/say", payload)
				if rec.Code != http.StatusOK {
					t.Fatalf("seed=%d POST /api/super/say(%+v) = %d: %s", seed, payload, rec.Code, rec.Body.String())
				}
				var out struct {
					Entry     string `json:"entry"`
					Trigger   string `json:"trigger"`
					Duplicate bool   `json:"duplicate"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
					t.Fatalf("seed=%d decode say response: %v", seed, err)
				}
				return out.Entry, out.Trigger, out.Duplicate
			}

			for step := 1; step <= 95; step++ {
				op := rng.Intn(100)
				var opDesc string
				now := time.Now()

				switch {
				case op < 20: // Human message (unquoted, quoted, or in-place) + occasional ClientMsgID retry
					payload := map[string]any{
						"text": fmt.Sprintf("human msg seed=%d step=%d", seed, step),
					}
					cid := ""
					if rng.Intn(2) == 0 {
						cid = fmt.Sprintf("cid-%d-%d", seed, step)
						payload["client_msg_id"] = cid
					}
					if rng.Intn(3) == 0 && len(optCardIDs) > 0 {
						// Quote any historical option card (open, receded, already-picked, or
						// already-superseded) to continuously exercise the supersession guards.
						ref := optCardIDs[rng.Intn(len(optCardIDs))]
						if rng.Intn(2) == 0 {
							payload["re"] = ref
						} else {
							payload["reply_to"] = ref
						}
						if rng.Intn(2) == 0 {
							payload["in_place"] = true
						}
					} else if rng.Intn(4) == 0 && len(checkCardIDs) > 0 {
						for id := range checkCardIDs {
							payload["re"] = id
							break
						}
					}
					eid, tid, dup := postSay(payload)
					if dup || eid == "" || tid == "" {
						t.Fatalf("seed=%d step=%d: fresh say returned entry=%q trigger=%q dup=%v", seed, step, eid, tid, dup)
					}
					humanMsgIDs = append(humanMsgIDs, eid)
					// Idempotent ClientMsgID retry check.
					if cid != "" && rng.Intn(2) == 0 {
						eid2, tid2, dup2 := postSay(payload)
						if !dup2 || eid2 != eid || tid2 != tid {
							t.Fatalf("seed=%d step=%d: ClientMsgID retry not idempotent: got (%q,%q,%v) want (%q,%q,true)",
								seed, step, eid2, tid2, dup2, eid, tid)
						}
					}
					opDesc = "user-say:" + eid

				case op < 30 && len(optCardIDs) > 0: // Silent option pick on an open/receded --opt card
					sp.mu.Lock()
					var cand *Entry
					for _, id := range optCardIDs {
						e := sp.findEntryLocked(id)
						if e != nil && len(e.Options) > 0 && (e.Pick == nil || e.Pick.State == PickStateReceded) && !sp.st.Dismissed[e.ID] {
							cand = e
							break
						}
					}
					var pickID, pickOpt string
					if cand != nil {
						pickID = cand.ID
						pickOpt = cand.Options[rng.Intn(len(cand.Options))]
					}
					sp.mu.Unlock()
					if pickID != "" {
						cid := fmt.Sprintf("pick-%d-%d", seed, step)
						eid, tid, _ := postSay(map[string]any{
							"text":          pickOpt,
							"re":            pickID,
							"pick":          true,
							"client_msg_id": cid,
						})
						if eid != pickID || tid == "" {
							t.Fatalf("seed=%d step=%d: silent pick returned entry=%q trigger=%q, want entry=%q", seed, step, eid, tid, pickID)
						}
						// Verify answer-time dedup idempotency: re-running supersedeExactPeersOnPickLocked is a no-op.
						sp.mu.Lock()
						if pe := sp.findEntryLocked(pickID); pe != nil {
							if again := sp.supersedeExactPeersOnPickLocked(pe, time.Now()); len(again) != 0 {
								sp.mu.Unlock()
								t.Fatalf("seed=%d step=%d: supersedeExactPeersOnPickLocked not idempotent, closed %v on 2nd pass", seed, step, again)
							}
						}
						sp.mu.Unlock()
						opDesc = "user-pick:" + pickID
					} else {
						opDesc = "user-pick-none"
					}

				case op < 50: // Calico Reply (plain, --opt, or --check)
					tp := topics[rng.Intn(len(topics))]
					reID := ""
					if len(humanMsgIDs) > 0 && rng.Intn(2) == 0 {
						reID = humanMsgIDs[rng.Intn(len(humanMsgIDs))]
					}
					kindChoice := rng.Intn(3)
					switch kindChoice {
					case 0: // plain reply
						e, _ := sp.ReplyWithTopic(mainThread, fmt.Sprintf("reply plain step=%d", step), reID, nil, false, nil, SourceMeta{}, false, tp)
						opDesc = "calico-reply-plain:" + e.ID
					case 1: // --opt card
						opts := optionPools[rng.Intn(len(optionPools))]
						e, _ := sp.ReplyWithTopic(mainThread, fmt.Sprintf("decide step=%d", step), reID, opts, false, nil, SourceMeta{}, false, tp)
						optCardIDs = append(optCardIDs, e.ID)
						// Write-time dedup idempotency: running supersedeDuplicatesOnWriteLocked again must close 0 cards.
						sp.mu.Lock()
						if again := sp.supersedeDuplicatesOnWriteLocked(e); len(again) != 0 {
							sp.mu.Unlock()
							t.Fatalf("seed=%d step=%d: supersedeDuplicatesOnWriteLocked(%s) not idempotent, closed %v on 2nd pass", seed, step, e.ID, again)
						}
						sp.mu.Unlock()
						opDesc = fmt.Sprintf("calico-reply-opt:%s(tp=%q)", e.ID, tp)
					default: // --check card
						e, _ := sp.ReplyWithTopic(mainThread, fmt.Sprintf("please verify step=%d", step), reID, nil, true, nil, SourceMeta{}, false, tp)
						checkCardIDs[e.ID] = true
						opDesc = fmt.Sprintf("calico-reply-check:%s(tp=%q)", e.ID, tp)
					}

				case op < 62: // Deliver queued router triggers into an active router turn
					sp.mu.Lock()
					var batch []*Trigger
					for _, tr := range sp.st.Triggers {
						if tr != nil && tr.Status == "queued" && tr.Source == "chat" && normalizeThreadID(tr.Thread) == mainThread {
							batch = append(batch, tr)
						}
					}
					if len(batch) > 0 {
						var afterNum int64
						if n := len(sp.st.Entries); n > 0 && sp.st.Entries[n-1] != nil {
							afterNum = idNum(sp.st.Entries[n-1].ID)
						}
						ids := make([]string, 0, len(batch))
						for _, tr := range batch {
							tr.Status = "delivered"
							tr.Targets = remove(tr.Targets, routerName)
							ids = append(ids, tr.ID)
						}
						sp.clearMissedForTriggersLocked(ids)
						if sp.routerAskedAt.IsZero() {
							sp.routerAskedAt = now
							sp.routerAskedChat = true
							sp.routerTurnTriggers = ids
							sp.routerTurnDeliverAfter = make(map[string]int64, len(ids))
							sp.routerTurnPane = "r1:p1"
							sp.routerTurnSession = "rsess-1"
						} else {
							sp.routerTurnTriggers = append(sp.routerTurnTriggers, ids...)
							if sp.routerTurnDeliverAfter == nil {
								sp.routerTurnDeliverAfter = map[string]int64{}
							}
						}
						for _, id := range ids {
							sp.routerTurnDeliverAfter[id] = afterNum
						}
						sp.saveActiveTurnCheckpointLocked()
						routerAlive = true
						routerStatus = "working"
						opDesc = fmt.Sprintf("deliver-router(%d)", len(ids))
					} else {
						opDesc = "deliver-router-empty"
					}
					sp.mu.Unlock()

				case op < 70: // Clean router turn settle (unanswered -> SilentAck)
					sp.mu.Lock()
					if !sp.routerAskedAt.IsZero() && len(sp.routerTurnTriggers) > 0 {
						sp.markSilentAckTriggersLocked(sp.routerTurnTriggers, sp.routerAskedAt, sp.routerTurnDeliverAfter)
						sp.resetRouterTurnStateLocked()
						routerAlive = true
						routerStatus = "idle"
						opDesc = "router-settle-clean"
					} else {
						opDesc = "router-settle-noop"
					}
					sp.mu.Unlock()

				case op < 78: // Router crash or Hub restart checkpoint reconciliation
					sp.mu.Lock()
					if !sp.routerAskedAt.IsZero() && len(sp.routerTurnTriggers) > 0 {
						if rng.Intn(2) == 0 {
							// Unexpected router crash mid-turn.
							sp.reconcileCrashedRouterTurnLocked(false, true, now)
							routerAlive = false
							routerStatus = ""
							opDesc = "router-crash-reconcile"
						} else {
							// Simulated Hub restart: persist checkpoint, reload checkpoint,
							// reconcile against changed pane -> unanswered become missed.
							sp.saveActiveTurnCheckpointLocked()
							sp.mu.Unlock()
							if err := sp.flushErr(); err != nil {
								t.Fatal(err)
							}
							sp.mu.Lock()
							sp.routerRestoredTurn = nil
							sp.routerAskedAt = time.Time{}
							sp.routerAskedChat = false
							sp.routerTurnTriggers = nil
							sp.routerTurnDeliverAfter = nil
							sp.loadActiveTurnCheckpointLocked()
							live := map[string]liveAgent{
								routerName: {Name: routerName, Pane: "r2:p9", Session: "rsess-new", Kind: "claude", Status: "idle"},
							}
							sp.reconcileRestoredRouterTurnLocked(live, true, now)
							routerAlive = true
							routerStatus = "idle"
							opDesc = "hub-restart-checkpoint-reconcile"
						}
					} else {
						opDesc = "router-crash-noop"
					}
					sp.mu.Unlock()

				case op < 86: // ResendEntry on missed OR AskReplyEntry on SilentAck (with idempotency check)
					sp.mu.Lock()
					var missedID, ackedID string
					for eid := range sp.routerMissedEntriesLocked() {
						if sp.findEntryLocked(eid) != nil {
							missedID = eid
							break
						}
					}
					for _, eid := range humanMsgIDs {
						if e := sp.findEntryLocked(eid); e != nil && e.SilentAck {
							ackedID = eid
							break
						}
					}
					sp.mu.Unlock()
					if missedID != "" && rng.Intn(2) == 0 {
						t1, st1, act1, err1 := sp.ResendEntry(missedID)
						if err1 != nil || t1 == "" || (st1 != "queued" && st1 != "processing") {
							t.Fatalf("seed=%d step=%d: ResendEntry(%s) = (%q,%q,%v,%v)", seed, step, missedID, t1, st1, act1, err1)
						}
						// Immediate second ResendEntry MUST be idempotent (alreadyActive=true, same trigger).
						t2, _, act2, err2 := sp.ResendEntry(missedID)
						if err2 != nil || !act2 || t2 != t1 {
							t.Fatalf("seed=%d step=%d: 2nd ResendEntry(%s) not idempotent: got (%q,%v,%v) want (%q,true,nil)",
								seed, step, missedID, t2, act2, err2, t1)
						}
						opDesc = "resend:" + missedID
					} else if ackedID != "" {
						t1, st1, act1, err1 := sp.AskReplyEntry(ackedID)
						if err1 != nil || t1 == "" || (st1 != "queued" && st1 != "processing") {
							t.Fatalf("seed=%d step=%d: AskReplyEntry(%s) = (%q,%q,%v,%v)", seed, step, ackedID, t1, st1, act1, err1)
						}
						// Immediate second AskReplyEntry MUST be idempotent.
						t2, _, act2, err2 := sp.AskReplyEntry(ackedID)
						if err2 != nil || !act2 || t2 != t1 {
							t.Fatalf("seed=%d step=%d: 2nd AskReplyEntry(%s) not idempotent: got (%q,%v,%v) want (%q,true,nil)",
								seed, step, ackedID, t2, act2, err2, t1)
						}
						opDesc = "ask-reply:" + ackedID
					} else {
						opDesc = "resend-or-ask-noop"
					}

				case op < 96: // Dismiss or DismissAll (idempotency verified)
					if rng.Intn(2) == 0 {
						d1 := sp.DismissAll(mainThread, nil)
						d2 := sp.DismissAll(mainThread, nil)
						if len(d2) != 0 {
							t.Fatalf("seed=%d step=%d: DismissAll not idempotent, 2nd call dismissed %v", seed, step, d2)
						}
						sp.mu.Lock()
						rem := sp.pendingForThreadLocked(mainThread, time.Now())
						sp.mu.Unlock()
						if len(rem) != 0 {
							t.Fatalf("seed=%d step=%d: DismissAll left %d ghost pending items: %+v", seed, step, len(rem), rem)
						}
						opDesc = fmt.Sprintf("dismiss-all(%d)", len(d1))
					} else if len(optCardIDs) > 0 {
						target := optCardIDs[rng.Intn(len(optCardIDs))]
						sp.Dismiss(target)
						sp.Dismiss(target) // idempotent repeat
						opDesc = "dismiss:" + target
					} else {
						opDesc = "dismiss-noop"
					}

				default: // Startup duplicate-option reconciliation idempotency + uniqueness
					sp.mu.Lock()
					_ = sp.reconcileDuplicateOptionsLocked(now)
					again := sp.reconcileDuplicateOptionsLocked(now)
					if len(again) != 0 {
						sp.mu.Unlock()
						t.Fatalf("seed=%d step=%d: reconcileDuplicateOptionsLocked not idempotent, 2nd pass closed %v", seed, step, again)
					}
					// After full reconcile, no two open --opt cards in the same (thread, effectiveTopic)
					// within pendingMaxAge may satisfy optionSetsDuplicate.
					pend := sp.pendingForThreadLocked(mainThread, now)
					byID := make(map[string]*Entry, len(sp.st.Entries))
					for _, x := range sp.st.Entries {
						if x != nil && x.ID != "" {
							byID[x.ID] = x
						}
					}
					for i := 0; i < len(pend); i++ {
						if pend[i].Kind != "opt" {
							continue
						}
						ei := byID[pend[i].ID]
						if ei == nil {
							continue
						}
						ti := effectiveEntryTopicInMap(ei, byID, sp.st.Workers)
						for j := i + 1; j < len(pend); j++ {
							if pend[j].Kind != "opt" {
								continue
							}
							ej := byID[pend[j].ID]
							if ej == nil {
								continue
							}
							if effectiveEntryTopicInMap(ej, byID, sp.st.Workers) == ti && optionSetsDuplicate(ei.Options, ej.Options) {
								sp.mu.Unlock()
								t.Fatalf("seed=%d step=%d: duplicate open --opt cards survived reconcileDuplicateOptionsLocked: %s (%v) and %s (%v) topic=%q",
									seed, step, ei.ID, ei.Options, ej.ID, ej.Options, ti)
							}
						}
					}
					sp.mu.Unlock()
					opDesc = "reconcile-dup-opts"
				}

				mlPropAssertInvariants(t, seed, step, opDesc, sp, humanMsgIDs, checkCardIDs, routerAlive, routerStatus, time.Now())
			}

			// Final durability check: flush to SQLite and verify reloaded pending matches live pending (no ghost resurrection!).
			sp.flush()
			reloadedSt, err := loadState(db, sp.dir)
			if err != nil {
				t.Fatalf("seed=%d reload state: %v", seed, err)
			}
			sp2 := &Super{s: sp.s, db: db, dir: sp.dir, st: reloadedSt, subs: map[chan struct{}]bool{}}
			now := time.Now()
			sp.mu.Lock()
			livePend := sp.pendingForThreadLocked(mainThread, now)
			sp.mu.Unlock()
			sp2.mu.Lock()
			reloadPend := sp2.pendingForThreadLocked(mainThread, now)
			sp2.mu.Unlock()
			liveIDs := make([]string, len(livePend))
			for i, p := range livePend {
				liveIDs[i] = p.ID
			}
			reloadIDs := make([]string, len(reloadPend))
			for i, p := range reloadPend {
				reloadIDs[i] = p.ID
			}
			if !slices.Equal(liveIDs, reloadIDs) {
				t.Fatalf("seed=%d: SQLite reload pending mismatch (ghost resurrection or loss): live=%v reloaded=%v", seed, liveIDs, reloadIDs)
			}
		})
	}
}

// TestMsgLifecyclePropertyConcurrentRace hammers message lifecycle, pending
// resolution, and duplicate-option supersession concurrently under -race.
func TestMsgLifecyclePropertyConcurrentRace(t *testing.T) {
	t.Parallel()
	srv, sp, _, call := newMLPropHarness(t)

	// Seed an initial set of option cards and human messages.
	var seedMu sync.Mutex
	var cardIDs []string
	var userIDs []string
	for i := 0; i < 4; i++ {
		e, _ := sp.ReplyWithTopic(mainThread, fmt.Sprintf("seed opt %d", i), "", []string{"Go", "Hold"}, false, nil, SourceMeta{}, false, "RaceTopic")
		cardIDs = append(cardIDs, e.ID)
	}

	var wg sync.WaitGroup
	// Goroutine 1: human messages + picks.
	wg.Add(1)
	go func() {
		defer wg.Done()
		rng := rand.New(rand.NewSource(7001))
		for i := 0; i < 20; i++ {
			payload := map[string]any{
				"text":          fmt.Sprintf("concurrent say %d", i),
				"client_msg_id": fmt.Sprintf("race-cid-%d", i),
			}
			rec := call(http.MethodPost, "/api/super/say", payload)
			if rec.Code == http.StatusOK {
				var out struct {
					Entry string `json:"entry"`
				}
				if json.Unmarshal(rec.Body.Bytes(), &out) == nil && out.Entry != "" {
					seedMu.Lock()
					userIDs = append(userIDs, out.Entry)
					seedMu.Unlock()
				}
			}
			_ = rng.Intn(2)
		}
	}()

	// Goroutine 2: Calico replies with overlapping options & checks.
	wg.Add(1)
	go func() {
		defer wg.Done()
		rng := rand.New(rand.NewSource(7002))
		optsPool := [][]string{{"Go", "Hold"}, {"Ship", "Wait"}, {"Hold", "Go"}}
		for i := 0; i < 20; i++ {
			e, _ := sp.ReplyWithTopic(mainThread, fmt.Sprintf("concurrent opt %d", i), "", optsPool[rng.Intn(len(optsPool))], false, nil, SourceMeta{}, false, "RaceTopic")
			seedMu.Lock()
			cardIDs = append(cardIDs, e.ID)
			seedMu.Unlock()
		}
	}()

	// Goroutine 3: Dismiss / Resend / Snapshot reads.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			if i%7 == 0 {
				sp.DismissAll(mainThread, nil)
			}
			seedMu.Lock()
			uid := ""
			if len(userIDs) > 0 {
				uid = userIDs[i%len(userIDs)]
			}
			seedMu.Unlock()
			if uid != "" {
				_, _, _, _ = sp.ResendEntry(uid)
			}
			_ = srv.superStateWithLive(map[string]liveAgent{})
		}
	}()

	wg.Wait()

	// Post-storm invariants: idempotent reconcile & DismissAll leave zero ghosts.
	sp.mu.Lock()
	_ = sp.reconcileDuplicateOptionsLocked(time.Now())
	if again := sp.reconcileDuplicateOptionsLocked(time.Now()); len(again) != 0 {
		sp.mu.Unlock()
		t.Fatalf("post-storm reconcileDuplicateOptionsLocked not idempotent: %v", again)
	}
	sp.mu.Unlock()

	sp.DismissAll(mainThread, nil)
	if again := sp.DismissAll(mainThread, nil); len(again) != 0 {
		t.Fatalf("post-storm DismissAll not idempotent: %v", again)
	}
	sp.mu.Lock()
	if rem := sp.pendingForThreadLocked(mainThread, time.Now()); len(rem) != 0 {
		sp.mu.Unlock()
		t.Fatalf("post-storm DismissAll left ghost pending: %+v", rem)
	}
	sp.mu.Unlock()
}

// TestMsgLifecyclePropertyRegressions locks in positive regression assertions
// for concrete counterexamples uncovered by the random state-machine property tests.
func TestMsgLifecyclePropertyRegressions(t *testing.T) {
	t.Parallel()
	t.Run("regression_quoting_superseded_card_preserves_live_peer_and_no_self_cycle", func(t *testing.T) {
		t.Parallel()
		_, sp, _, call := newMLPropHarness(t)
		opts := []string{"Ship now", "Wait"}
		c1, _ := sp.Reply(mainThread, "round 1", "", opts)
		c2, _ := sp.Reply(mainThread, "round 2", "", opts)

		// Precondition: c1 is superseded by c2, and c2 is the sole live pending card.
		sp.mu.Lock()
		e1Before := sp.findEntryLocked(c1.ID)
		e2Before := sp.findEntryLocked(c2.ID)
		if e1Before.Pick == nil || e1Before.Pick.State != PickStateSuperseded || e1Before.Pick.By != c2.ID {
			sp.mu.Unlock()
			t.Fatalf("unexpected setup: c1.Pick=%+v", e1Before.Pick)
		}
		if e2Before.Pick != nil {
			sp.mu.Unlock()
			t.Fatalf("unexpected setup: c2 should be open, got Pick=%+v", e2Before.Pick)
		}
		sp.mu.Unlock()

		// User sends a plain quoted reply referencing the already-superseded card c1.
		// Must NOT sweep live peer c2 and must NEVER create a self-cycle c1.Pick.By == c1.ID.
		rec := call(http.MethodPost, "/api/super/say", map[string]any{
			"text": "referencing older superseded card",
			"re":   c1.ID,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/super/say status=%d: %s", rec.Code, rec.Body.String())
		}

		sp.mu.Lock()
		e1After := sp.findEntryLocked(c1.ID)
		e2After := sp.findEntryLocked(c2.ID)
		pendAfter := sp.pendingForThreadLocked(mainThread, time.Now())
		// Direct defense-in-depth check on dup_opts helpers too.
		if swept := sp.supersedeExactPeersOnPickLocked(e1After, time.Now()); len(swept) != 0 {
			sp.mu.Unlock()
			t.Fatalf("supersedeExactPeersOnPickLocked on superseded card swept %v", swept)
		}
		if sp.markSupersededLocked(e2After, e1After.ID, time.Now()) {
			sp.mu.Unlock()
			t.Fatalf("markSupersededLocked allowed superseded card %s to supersede live card %s", e1After.ID, e2After.ID)
		}
		sp.mu.Unlock()

		if e1After.Pick == nil || e1After.Pick.State != PickStateSuperseded || e1After.Pick.By != c2.ID {
			t.Fatalf("c1.Pick mutated or self-cycled: got %+v, want superseded by %s", e1After.Pick, c2.ID)
		}
		if e2After.Pick != nil {
			t.Fatalf("live pending card c2 was destroyed by quoting superseded c1: c2.Pick=%+v", e2After.Pick)
		}
		if len(pendAfter) != 1 || pendAfter[0].ID != c2.ID {
			t.Fatalf("pending = %+v, want solely %s", pendAfter, c2.ID)
		}
	})

	t.Run("regression_quoting_already_picked_card_preserves_newer_open_duplicate", func(t *testing.T) {
		t.Parallel()
		_, sp, _, call := newMLPropHarness(t)
		opts := []string{"Deploy", "Hold"}
		c1, _ := sp.Reply(mainThread, "first deploy check", "", opts)

		// Human picks c1.
		recPick := call(http.MethodPost, "/api/super/say", map[string]any{
			"text": "Deploy",
			"re":   c1.ID,
			"pick": true,
		})
		if recPick.Code != http.StatusOK {
			t.Fatalf("pick status=%d: %s", recPick.Code, recPick.Body.String())
		}

		// Later Calico posts a brand-new decision c2 with the same options.
		c2, _ := sp.Reply(mainThread, "second deploy check", "", opts)

		// Human sends a comment quoting the ALREADY-PICKED c1.
		recComment := call(http.MethodPost, "/api/super/say", map[string]any{
			"text": "by the way, about that earlier deploy",
			"re":   c1.ID,
		})
		if recComment.Code != http.StatusOK {
			t.Fatalf("comment status=%d: %s", recComment.Code, recComment.Body.String())
		}

		sp.mu.Lock()
		e1After := sp.findEntryLocked(c1.ID)
		e2After := sp.findEntryLocked(c2.ID)
		pendAfter := sp.pendingForThreadLocked(mainThread, time.Now())
		sp.mu.Unlock()
		if e1After.Pick == nil || e1After.Pick.State != "picked" || e1After.Pick.Text != "Deploy" {
			t.Fatalf("already-picked c1.Pick mutated: %+v", e1After.Pick)
		}
		if e2After.Pick != nil {
			t.Fatalf("quoting already-picked c1 destroyed newer open pending card c2: Pick=%+v", e2After.Pick)
		}
		if len(pendAfter) != 1 || pendAfter[0].ID != c2.ID {
			t.Fatalf("pending = %+v, want solely %s", pendAfter, c2.ID)
		}
	})
}

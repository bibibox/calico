package calico

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// buildSessionStartSlidingWindowLegacyG0Locked reproduces the exact pre-v2 MVP
// (main @ 864ecfd4) Layer 3 sliding window algorithm for deterministic ablation:
//   - 3 hot turns, 1500 runes / 24 lines uniform cap,
//   - single 12 KiB pool with `continue` on overflow (skips newer long replies),
//   - formatConversationBullet without [#eID] anchors or truncation show hints.
func (sp *Super) buildSessionStartSlidingWindowLegacyG0Locked(now time.Time, excludeEntryIDs map[string]bool, maxBytes int) (string, map[string]bool) {
	if sp == nil || sp.st == nil || maxBytes <= 0 {
		return "", nil
	}
	closedFilter := sp.buildClosedTopicFilterLocked()
	var newestFirst []*Entry
	seenIDs := map[string]bool{}
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if !isConversationEntryForMemory(e) {
			continue
		}
		if e.ID != "" {
			if excludeEntryIDs[e.ID] || seenIDs[e.ID] {
				continue
			}
			seenIDs[e.ID] = true
		}
		if e.Topic != "" && closedFilter.isClosed(e.Topic) {
			continue
		}
		newestFirst = append(newestFirst, e)
	}
	if len(newestFirst) == 0 {
		return "", nil
	}
	chrono := make([]*Entry, len(newestFirst))
	for i := range newestFirst {
		chrono[len(newestFirst)-1-i] = newestFirst[i]
	}
	pickTurnsFrom := func(indices []int, maxTurns int) []int {
		var picked []int
		turns, attachedUsers, canAttachUser := 0, 0, false
		for i := len(indices) - 1; i >= 0; i-- {
			idx := indices[i]
			e := chrono[idx]
			if e.Role == "user" && canAttachUser && attachedUsers < recentMessageMaxAttachedUsers {
				picked = append(picked, idx)
				attachedUsers++
				continue
			}
			if turns >= maxTurns {
				break
			}
			picked = append(picked, idx)
			turns++
			if e.Role == "calico" {
				canAttachUser = true
				attachedUsers = 0
			} else {
				canAttachUser = false
				attachedUsers = 0
			}
		}
		return picked
	}
	allIdx := make([]int, len(chrono))
	for i := range chrono {
		allIdx[i] = i
	}
	hotIdx := pickTurnsFrom(allIdx, 3)

	topicIndices := map[string][]int{}
	topicLastIdx := map[string]int{}
	for i, e := range chrono {
		tp := cleanTopic(e.Topic)
		if tp == "" {
			continue
		}
		tk := normalizeTopicKey(tp)
		topicIndices[tk] = append(topicIndices[tk], i)
		topicLastIdx[tk] = i
	}
	type rankedTopic struct {
		key     string
		lastIdx int
	}
	var ranked []rankedTopic
	for tk := range topicIndices {
		ranked = append(ranked, rankedTopic{key: tk, lastIdx: topicLastIdx[tk]})
	}
	sort.Slice(ranked, func(i, j int) bool { return ranked[i].lastIdx > ranked[j].lastIdx })

	inOrder := make([]int, 0, len(hotIdx)+len(ranked)*3)
	pickedSet := map[int]bool{}
	addIdx := func(idx int) {
		if !pickedSet[idx] {
			pickedSet[idx] = true
			inOrder = append(inOrder, idx)
		}
	}
	for _, idx := range hotIdx {
		addIdx(idx)
	}
	for _, rt := range ranked {
		for _, idx := range pickTurnsFrom(topicIndices[rt.key], sessionStartSlidingPerTopicTurns) {
			addIdx(idx)
		}
	}

	overhead := len(sessionStartSlidingStartMarker) + 1 + len(sessionStartSlidingEndMarker) + 1
	budget := maxBytes - overhead
	type item struct {
		idx  int
		id   string
		line string
	}
	var kept []item
	used := 0
	for _, idx := range inOrder {
		e := chrono[idx]
		line := formatConversationBullet(e, recentMessageMaxRunes, recentMessageMaxLines)
		if line == "" {
			continue
		}
		line = sanitizeUpdateErr(redactApprovalTokens(redactPluginText(sp.secrets, line)))
		line = strings.ReplaceAll(line, sessionStartSlidingEndMarker, "--- end recent open-topic conversation (escaped) ---")
		need := len(line) + 1
		if used+need > budget {
			if len(kept) == 0 {
				avail := budget - 4
				if avail > 64 {
					line = formatConversationBullet(e, avail/3, 4)
					line = sanitizeUpdateErr(redactApprovalTokens(redactPluginText(sp.secrets, line)))
					for len(line)+1 > budget && len(line) > 32 {
						line = clipRunesPreserveLines(line, utf8.RuneCountInString(line)*3/4)
					}
					if line != "" && len(line)+1 <= budget {
						kept = append(kept, item{idx: idx, id: e.ID, line: line})
						used += len(line) + 1
					}
				}
			}
			continue // G0 MVP bug: skips newer long entry and lets older turns jump ahead
		}
		kept = append(kept, item{idx: idx, id: e.ID, line: line})
		used += need
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].idx < kept[j].idx })
	ids := map[string]bool{}
	var b strings.Builder
	b.WriteString(sessionStartSlidingStartMarker)
	b.WriteByte('\n')
	for _, it := range kept {
		b.WriteString(it.line)
		b.WriteByte('\n')
		if it.id != "" {
			ids[it.id] = true
		}
	}
	b.WriteString(sessionStartSlidingEndMarker)
	b.WriteByte('\n')
	return b.String(), ids
}

// sanitizeHandoffBodyLegacyG0 reproduces pre-v2 MVP byte-boundary hard slicing.
func (sp *Super) sanitizeHandoffBodyLegacyG0(body string, maxBytes int) string {
	body = strings.ToValidUTF8(body, "\ufffd")
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	body = sanitizeUpdateErr(redactApprovalTokens(redactPluginText(sp.secrets, body)))
	body = strings.ReplaceAll(body, sessionStartHandoffEndMarker, "--- end handoff notes (escaped) ---")
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	return clipUTF8Bytes(body, maxBytes)
}

type ablationArmMetrics struct {
	name                 string
	convFixtures         int
	turn1TotalBytes      int
	maxLayer3Bytes       int
	maxLayer5Bytes       int
	last3EntitiesTotal   int
	last3EntitiesHit     int
	recallEntitiesTotal  int
	recallEntitiesHit    int
	handoffOversizeCount int
	handoffMidLineCuts   int
	closedTopicLeaks     int
	approvalTokenLeaks   int
	acpNewCount          int
	acpNewSettleSecSum   int
	acpLegacyCount       int
	acpLegacySettleSum   int
	acpPrematureKills    int
}

// TestHandoffV2ControlledAblation30Fixtures executes a deterministic 30-fixture
// offline replay ablation comparing G0 (MVP baseline) vs G_B (only Increment B)
// vs G_C (only Minimal C) vs G_BC (combined production v2 B+C).
//
// Fixture breakdown (30 deterministic fixtures):
//   - F01-F06: Multi-topic concurrent sessions (6-8 open topics + ClosedTopics + apv_* redaction)
//   - F07-F12: Long error stacks (36-46 lines) & long replies (1800-2350 runes) in last 3 turns
//   - F13-F18: Last-minute pivots + deep 4-5 turn tails + cross-segment 1-hop context recall
//   - F19-F24: Oversized >4 KiB handoff.md (4.2-6.0 KiB) with paths, multi-line bullets, secrets
//   - F25-F30: ACP handover transcripts (4 new bridge with turn_end + 2 legacy bridge without)
func TestHandoffV2ControlledAblation30Fixtures(t *testing.T) {
	t.Parallel()

	type armSpec struct {
		name string
		useB bool
		useC bool
	}
	arms := []armSpec{
		{name: "G0", useB: false, useC: false},
		{name: "G_B", useB: true, useC: false},
		{name: "G_C", useB: false, useC: true},
		{name: "G_BC", useB: true, useC: true},
	}

	results := make([]ablationArmMetrics, len(arms))
	for i, arm := range arms {
		results[i] = runHandoffV2AblationArm(t, arm.name, arm.useB, arm.useC)
	}

	var report strings.Builder
	report.WriteString("\n=== Handoff v2 Controlled Ablation (30 Deterministic Fixtures) ===\n")
	report.WriteString(fmt.Sprintf("%-5s | %-9s | %-9s | %-9s | %-14s | %-12s | %-11s | %-12s | %-13s | %-14s\n",
		"Arm", "AvgTurn1B", "MaxL3_B", "MaxL5_B", "Last3Fidelity", "1HopRecall", "MidLineCuts", "ClosedLeaks", "TokenLeaks", "ACPNew/Old(s)"))
	report.WriteString(strings.Repeat("-", 128) + "\n")
	for _, r := range results {
		avgTurn1 := r.turn1TotalBytes / max(1, r.convFixtures)
		fidPct := 100.0 * float64(r.last3EntitiesHit) / float64(max(1, r.last3EntitiesTotal))
		recPct := 100.0 * float64(r.recallEntitiesHit) / float64(max(1, r.recallEntitiesTotal))
		acpNewAvg := float64(r.acpNewSettleSecSum) / float64(max(1, r.acpNewCount))
		acpOldAvg := float64(r.acpLegacySettleSum) / float64(max(1, r.acpLegacyCount))
		report.WriteString(fmt.Sprintf("%-5s | %9d | %9d | %9d | %5.1f%% (%2d/%2d) | %5.1f%% (%2d/%2d) | %5d / %-3d | %12d | %13d | %5.1fs / %4.1fs\n",
			r.name, avgTurn1, r.maxLayer3Bytes, r.maxLayer5Bytes,
			fidPct, r.last3EntitiesHit, r.last3EntitiesTotal,
			recPct, r.recallEntitiesHit, r.recallEntitiesTotal,
			r.handoffMidLineCuts, r.handoffOversizeCount,
			r.closedTopicLeaks, r.approvalTokenLeaks,
			acpNewAvg, acpOldAvg))
	}
	t.Log(report.String())

	g0, gB, gC, gBC := results[0], results[1], results[2], results[3]

	// Gate 1: Zero budget bloat across all arms (Layer 3 <= 12 KiB, Layer 5 <= 3 KiB).
	for _, r := range results {
		if r.maxLayer3Bytes > sessionStartSlidingMaxBytes {
			t.Fatalf("%s Layer 3 exceeded 12 KiB cap: %d", r.name, r.maxLayer3Bytes)
		}
		if r.maxLayer5Bytes > handoffMaxBytes {
			t.Fatalf("%s Layer 5 exceeded 3 KiB cap: %d", r.name, r.maxLayer5Bytes)
		}
		if r.closedTopicLeaks != 0 {
			t.Fatalf("%s leaked ClosedTopics: %d", r.name, r.closedTopicLeaks)
		}
		if r.approvalTokenLeaks != 0 {
			t.Fatalf("%s leaked approval_token: %d", r.name, r.approvalTokenLeaks)
		}
		if r.acpPrematureKills != 0 {
			t.Fatalf("%s prematurely killed active ACP tool gap: %d", r.name, r.acpPrematureKills)
		}
	}

	// Gate 2: Increment B produces clear net gain on Last-3-turns verbatim fidelity & 1-hop context recall.
	g0Fid := 100.0 * float64(g0.last3EntitiesHit) / float64(g0.last3EntitiesTotal)
	gBFid := 100.0 * float64(gB.last3EntitiesHit) / float64(gB.last3EntitiesTotal)
	gBCFid := 100.0 * float64(gBC.last3EntitiesHit) / float64(gBC.last3EntitiesTotal)
	if gBFid-g0Fid < 20.0 || gBCFid-g0Fid < 20.0 {
		t.Fatalf("expected >=+20pp last-3-turn fidelity gain from B: G0=%.1f%% G_B=%.1f%% G_BC=%.1f%%", g0Fid, gBFid, gBCFid)
	}
	if g0.recallEntitiesHit != 0 || gB.recallEntitiesHit != gB.recallEntitiesTotal || gBC.recallEntitiesHit != gBC.recallEntitiesTotal {
		t.Fatalf("expected 1-hop context recall 0%% -> 100%%: G0=%d/%d G_B=%d/%d G_BC=%d/%d",
			g0.recallEntitiesHit, g0.recallEntitiesTotal,
			gB.recallEntitiesHit, gB.recallEntitiesTotal,
			gBC.recallEntitiesHit, gBC.recallEntitiesTotal)
	}

	// Gate 3: Minimal C eliminates all mid-line/path cuts (0) and cuts new-bridge ACP settle wait cleanly.
	if g0.handoffMidLineCuts == 0 {
		t.Fatalf("expected G0 byte slicing to exhibit mid-line cuts on >4 KiB fixtures")
	}
	if gC.handoffMidLineCuts != 0 || gBC.handoffMidLineCuts != 0 {
		t.Fatalf("expected Minimal C zero mid-line cuts: G_C=%d G_BC=%d", gC.handoffMidLineCuts, gBC.handoffMidLineCuts)
	}
	if gC.acpNewSettleSecSum >= g0.acpNewSettleSecSum || gBC.acpNewSettleSecSum >= g0.acpNewSettleSecSum {
		t.Fatalf("expected Minimal C ACP settle latency improvement: G0=%ds G_C=%ds G_BC=%ds",
			g0.acpNewSettleSecSum, gC.acpNewSettleSecSum, gBC.acpNewSettleSecSum)
	}
	// Legacy ACP bridges remain 100% compatible (settle cleanly at 6s).
	if gBC.acpLegacySettleSum != g0.acpLegacySettleSum {
		t.Fatalf("expected legacy ACP settle compatibility unchanged: G0=%ds G_BC=%ds",
			g0.acpLegacySettleSum, gBC.acpLegacySettleSum)
	}
}

func runHandoffV2AblationArm(t *testing.T, armName string, useB, useC bool) ablationArmMetrics {
	t.Helper()
	var m ablationArmMetrics
	m.name = armName
	baseNow := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)

	// --- Fixtures F01..F24: Conversation + Handoff + Cross-Segment Recall ---
	for f := 1; f <= 24; f++ {
		m.convFixtures++
		now := baseNow.Add(time.Duration(f) * time.Minute)
		sp, _, _ := newPendingTestEnv(t)
		sp.ensureMemory()
		sp.nowFn = func() time.Time { return now }
		if err := os.WriteFile(filepath.Join(sp.memDir(), "instructions.md"), []byte("# Instructions\n- Keep changes minimal.\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		var last3Entities []string
		var recallAnchorID string
		var recallExpected []string
		var closedMarker string
		secretTok := fmt.Sprintf("apv_ablationSecret_%02d", f)

		sp.mu.Lock()
		// Seed 6 concurrent open topics + 1 closed topic for realistic multi-topic load.
		for ti := 1; ti <= 6; ti++ {
			tp := fmt.Sprintf("topic-open-%02d", ti)
			u := sp.addEntryLocked("user", mainThread, fmt.Sprintf("F%02d open topic %d request status", f, ti), "", "")
			u.At = now.Add(-time.Duration(90-ti*4) * time.Minute)
			u.Topic = tp
			c := sp.addEntryLocked("calico", mainThread, fmt.Sprintf("F%02d open topic %d confirmed baseline %s", f, ti, strings.Repeat("note ", 25)), "", "")
			c.At = now.Add(-time.Duration(89-ti*4) * time.Minute)
			c.Topic = tp
			if ti == 1 && f >= 13 && f <= 18 {
				// Older conversation 15+ turns back for 1-hop cross-segment recall test.
				adjPrev := fmt.Sprintf("RECALL_PREV_F%02d_PARAM_%d", f, 700+f)
				adjNext := fmt.Sprintf("RECALL_NEXT_F%02d_PORT_%d", f, 8000+f)
				uPrev := sp.addEntryLocked("user", mainThread, "Earlier constraint: "+adjPrev, "", "")
				uPrev.At = now.Add(-85 * time.Minute)
				uPrev.Topic = tp
				cAnchor := sp.addEntryLocked("calico", mainThread, fmt.Sprintf("Anchor note for F%02d migration plan (secret %s)", f, secretTok), "", "")
				cAnchor.At = now.Add(-84 * time.Minute)
				cAnchor.Topic = tp
				uNext := sp.addEntryLocked("user", mainThread, "Follow-up confirmed value: "+adjNext, "", "")
				uNext.At = now.Add(-83 * time.Minute)
				uNext.Topic = tp
				recallAnchorID = cAnchor.ID
				recallExpected = []string{adjPrev, adjNext}
			}
		}

		closedMarker = fmt.Sprintf("CLOSED_SECRET_F%02d", f)
		uCl := sp.addEntryLocked("user", mainThread, closedMarker+" old task", "", "")
		uCl.At = now.Add(-50 * time.Minute)
		uCl.Topic = fmt.Sprintf("closed-f%02d", f)
		cCl := sp.addEntryLocked("calico", mainThread, closedMarker+" archived done", "", "")
		cCl.At = now.Add(-49 * time.Minute)
		cCl.Topic = fmt.Sprintf("closed-f%02d", f)
		sp.st.ClosedTopics = map[string]string{cleanClosedTopicKey(cCl.Topic): cCl.ID}

		// Category-specific last 3-5 turns.
		switch {
		case f <= 6:
			// F01-F06: Multi-topic + moderate 30-line output + token redaction in last 3 turns.
			ent1 := fmt.Sprintf("internal/calico/router_%02d.go:412", f)
			ent2 := fmt.Sprintf("ERR_POOL_LIMIT_%02d", f)
			var lines []string
			for l := 1; l <= 30; l++ {
				lines = append(lines, fmt.Sprintf("log line %02d status=ok worker=wk-%02d", l, l))
			}
			lines[28] = "root cause at " + ent1 + " code=" + ent2 + " token=" + secretTok
			u1 := sp.addEntryLocked("user", mainThread, "inspect failure log", "", "")
			u1.At = now.Add(-6 * time.Minute)
			u1.Topic = "active-debug"
			c1 := sp.addEntryLocked("calico", mainThread, strings.Join(lines, "\n"), "", "")
			c1.At = now.Add(-5 * time.Minute)
			c1.Topic = "active-debug"
			u2 := sp.addEntryLocked("user", mainThread, "ack keep fix minimal", "", "")
			u2.At = now.Add(-2 * time.Minute)
			u2.Topic = "active-debug"
			c2 := sp.addEntryLocked("calico", mainThread, "Done, keeping patch minimal.", "", "")
			c2.At = now.Add(-1 * time.Minute)
			c2.Topic = "active-debug"
			last3Entities = []string{ent1, ent2}

		case f <= 10:
			// F07-F10: Long 42-line error stacks (~2000 runes) in Turn N-1 (exceeds G0 24-line/1500-rune cap, fits B 48-line/2400-rune floor).
			ent1 := fmt.Sprintf("pkg/eng/panic_%02d.go:889", f)
			ent2 := fmt.Sprintf("EXIT_CODE_STACK_%02d", f)
			ent3 := fmt.Sprintf("PIVOT_FLAG_F%02d=true", f)
			var stack []string
			for l := 1; l <= 42; l++ {
				stack = append(stack, fmt.Sprintf("trace[%02d] pkg/eng/step_%02d.go:%d align=%02d", l, l, 200+l, l))
			}
			stack[39] = "FATAL: " + ent1 + " " + ent2 + " (" + secretTok + ")"
			uA := sp.addEntryLocked("user", mainThread, "run repro and capture stack", "", "")
			uA.At = now.Add(-8 * time.Minute)
			uA.Topic = "stack-repro"
			cA := sp.addEntryLocked("calico", mainThread, strings.Join(stack, "\n"), "", "")
			cA.At = now.Add(-7 * time.Minute)
			cA.Topic = "stack-repro"
			uB := sp.addEntryLocked("user", mainThread, "switch config to "+ent3, "", "")
			uB.At = now.Add(-2 * time.Minute)
			uB.Topic = "stack-repro"
			cB := sp.addEntryLocked("calico", mainThread, "Applied "+ent3+" after reviewing stack.", "", "")
			cB.At = now.Add(-1 * time.Minute)
			cB.Topic = "stack-repro"
			last3Entities = []string{ent1, ent2, ent3}

		case f <= 12:
			// F11-F12: Heavy UTF-8 multi-turn overflow where Turn N-1 hits budget boundary
			// (triggers G0's `continue` bug that drops Turn N-1 completely, while B keeps its
			// head + truncation hint and breaks contiguously).
			ent1 := fmt.Sprintf("OVERFLOW_BOUNDARY_KEY_F%02d", f)
			ent2 := fmt.Sprintf("OVERFLOW_LATEST_KEY_F%02d", f)
			uA := sp.addEntryLocked("user", mainThread, "inspect full migration diff", "", "")
			uA.At = now.Add(-8 * time.Minute)
			uA.Topic = "heavy-overflow"
			cA := sp.addEntryLocked("calico", mainThread, ent1+"："+strings.Repeat("详细迁移核对记录路径参数与回滚步骤说明", 110)+" "+secretTok, "", "")
			cA.At = now.Add(-7 * time.Minute)
			cA.Topic = "heavy-overflow"
			uB := sp.addEntryLocked("user", mainThread, "confirm final rollout summary", "", "")
			uB.At = now.Add(-2 * time.Minute)
			uB.Topic = "heavy-overflow"
			cB := sp.addEntryLocked("calico", mainThread, ent2+"："+strings.Repeat("最终灰度发布清单与核验步骤汇总报告", 110), "", "")
			cB.At = now.Add(-1 * time.Minute)
			cB.Topic = "heavy-overflow"
			last3Entities = []string{ent1, ent2}

		case f <= 18:
			// F13-F18: Last-minute pivot with long diagnostic payload (~2100 runes) + 4-5 turn deep tail.
			ent1 := fmt.Sprintf("DIFF_PATH_F%02d/handler.go:205", f)
			ent2 := fmt.Sprintf("FINAL_PIVOT_RULE_F%02d", f)
			longDiag := strings.Repeat("diagnostic metric line verifying latency bounds across shards\n", 26) +
				"CRITICAL_LOC: " + ent1 + " secret=" + secretTok
			u1 := sp.addEntryLocked("user", mainThread, "check shard metrics", "", "")
			u1.At = now.Add(-10 * time.Minute)
			u1.Topic = "pivot-work"
			c1 := sp.addEntryLocked("calico", mainThread, longDiag, "", "")
			c1.At = now.Add(-9 * time.Minute)
			c1.Topic = "pivot-work"
			u2 := sp.addEntryLocked("user", mainThread, "actually change plan: enforce "+ent2, "", "")
			u2.At = now.Add(-3 * time.Minute)
			u2.Topic = "pivot-work"
			c2 := sp.addEntryLocked("calico", mainThread, "Locked in "+ent2+" replacing prior draft.", "", "")
			c2.At = now.Add(-2 * time.Minute)
			c2.Topic = "pivot-work"
			last3Entities = []string{ent1, ent2}

		default:
			// F19-F24: Normal conversation paired with >4 KiB oversized handoff.md.
			ent1 := fmt.Sprintf("RELEASE_TAG_F%02d", f)
			u := sp.addEntryLocked("user", mainThread, "prepare release "+ent1+" ("+secretTok+")", "", "")
			u.At = now.Add(-2 * time.Minute)
			u.Topic = "release"
			c := sp.addEntryLocked("calico", mainThread, "Ready for "+ent1, "", "")
			c.At = now.Add(-1 * time.Minute)
			c.Topic = "release"
			last3Entities = []string{ent1}
		}
		sp.mu.Unlock()

		// Build >4 KiB handoff.md on F19-F24 (and small valid handoff on others).
		handoffPath := filepath.Join(sp.memDir(), handoffRelPath)
		var origHandoffLines map[string]bool
		isOversizedHandoff := f >= 19 && f <= 24
		if isOversizedHandoff {
			m.handoffOversizeCount++
			var hb strings.Builder
			hb.WriteString("## Decided\n")
			fmt.Fprintf(&hb, "- Confirmed F%02d constraint: freeze API schema at `/workspace/calico/internal/calico/api_%02d.go:120`.\n", f, f)
			fmt.Fprintf(&hb, "- Vetoed F%02d: keep storage SQLite-only, reject external index services (token=%s).\n\n", f, secretTok)
			hb.WriteString("## Open\n")
			fmt.Fprintf(&hb, "- Tentative F%02d: evaluate async pre-write only after ablation gate passes.\n", f)
			fmt.Fprintf(&hb, "- Waiting on benchmark review for `/workspace/calico/reports/ablation_%02d.json`.\n\n", f)
			hb.WriteString("## Active\n")
			for i := 1; i <= 40+f%5; i++ {
				fmt.Fprintf(&hb, "- Active item %02d checking `/workspace/calico/internal/calico/worker_suite_%02d/case_%02d.go` cleanly\n  continuation line %02d verifying intact multi-line bullet boundary.\n", i, i, f, i)
			}
			rawH := hb.String()
			sanitizedOrig := sanitizeUpdateErr(redactApprovalTokens(redactPluginText(sp.secrets, rawH)))
			origHandoffLines = map[string]bool{}
			for _, ln := range strings.Split(strings.TrimSpace(sanitizedOrig), "\n") {
				origHandoffLines[ln] = true
			}
			if err := os.WriteFile(handoffPath, []byte(rawH), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		// Finalize handoff.md under selected C mode (production Minimal C vs legacy G0 clipUTF8Bytes).
		sessID := fmt.Sprintf("sess-ablation-%02d", f)
		layer5Bytes := 0
		if isOversizedHandoff {
			if useC {
				layer5Bytes = sp.finalizeHandoffFile(&handover{session: sessID}, now)
			} else {
				raw, _ := os.ReadFile(handoffPath)
				hdr := fmt.Sprintf(`%s {"session_id":%q,"written_at":%q} %s`+"\n", handoffMetaLinePrefix, sessID, now.UTC().Format(time.RFC3339), handoffMetaLineSuffix)
				clipped := sp.sanitizeHandoffBodyLegacyG0(string(raw), handoffMaxBytes-len(hdr)-1)
				final := hdr + clipped + "\n"
				_ = os.WriteFile(handoffPath, []byte(final), 0o600)
				layer5Bytes = len(final)
			}
			if layer5Bytes > m.maxLayer5Bytes {
				m.maxLayer5Bytes = layer5Bytes
			}
			finalRaw, _ := os.ReadFile(handoffPath)
			_, _, finalBody := parseHandoffFile(finalRaw)
			if strings.Contains(finalBody, secretTok) {
				m.approvalTokenLeaks++
			}
			// Check whether any line was sliced mid-line/path or a multi-line bullet was split.
			bodyNoMarker := strings.TrimSuffix(finalBody, "\n… (trimmed)")
			keptLines := strings.Split(bodyNoMarker, "\n")
			hasMidCut := false
			for _, ln := range keptLines {
				if !origHandoffLines[ln] {
					hasMidCut = true
					break
				}
			}
			if !hasMidCut && len(keptLines) > 0 && strings.HasPrefix(keptLines[len(keptLines)-1], "- Active item ") {
				hasMidCut = true
			}
			if hasMidCut {
				m.handoffMidLineCuts++
			}
		}

		// Assemble identical full Turn-1 payload envelope across all 4 arms:
		// compute the real production sp.sessionStart() baseline and substitute
		// Layer 3 / Layer 5 when evaluating legacy G0 / single-increment arms so
		// Turn-1 byte counts are strictly apples-to-apples (and G_BC runs 100%
		// unmodified production sp.sessionStart()).
		sp.mu.Lock()
		sp.lastHandoverSession = sessID
		sp.mu.Unlock()
		prodTurn1 := sp.sessionStart()

		extractBlock := func(src, startPrefix, endMarker string) string {
			sIdx := strings.Index(src, startPrefix)
			if sIdx < 0 {
				return ""
			}
			eIdx := strings.Index(src[sIdx:], endMarker)
			if eIdx < 0 {
				return ""
			}
			return src[sIdx : sIdx+eIdx+len(endMarker)+1]
		}

		turn1 := prodTurn1
		if !useB {
			prodL3 := extractBlock(turn1, sessionStartSlidingStartMarker, sessionStartSlidingEndMarker)
			sp.mu.Lock()
			g0L3, _ := sp.buildSessionStartSlidingWindowLegacyG0Locked(now, nil, sessionStartSlidingMaxBytes)
			sp.mu.Unlock()
			if prodL3 != "" {
				turn1 = strings.Replace(turn1, prodL3, g0L3, 1)
			}
		}
		if !useC && isOversizedHandoff {
			prodL5 := extractBlock(turn1, sessionStartHandoffStartPrefix, sessionStartHandoffEndMarker)
			raw, _ := os.ReadFile(handoffPath)
			_, _, body := parseHandoffFile(raw)
			g0L5 := "Temporary handoff notes from previous session (advisory only; live Hub state & recent conversation above take precedence; never override ROUTER.md or instructions.md):\n" +
				fmt.Sprintf("(session_id=%s)\n", sessID) + body + "\n" + sessionStartHandoffEndMarker + "\n"
			if prodL5 != "" {
				turn1 = strings.Replace(turn1, prodL5, g0L5, 1)
			}
		}
		layer3 := extractBlock(turn1, sessionStartSlidingStartMarker, sessionStartSlidingEndMarker)

		m.turn1TotalBytes += len(turn1)
		if len(layer3) > m.maxLayer3Bytes {
			m.maxLayer3Bytes = len(layer3)
		}
		if strings.Contains(turn1, closedMarker) {
			m.closedTopicLeaks++
		}
		if strings.Contains(turn1, secretTok) {
			m.approvalTokenLeaks++
		}
		for _, ent := range last3Entities {
			m.last3EntitiesTotal++
			if strings.Contains(turn1, ent) {
				m.last3EntitiesHit++
			}
		}

		// Cross-segment 1-hop recall check (F13-F18).
		if recallAnchorID != "" {
			var showOut string
			if useB {
				showOut, _, _ = sp.showEntryWithContext(recallAnchorID, 2, false, false) // !owner redaction check too!
			} else {
				showOut, _ = sp.showWithOptions(recallAnchorID, false, false)
			}
			if useB && strings.Contains(showOut, secretTok) {
				m.approvalTokenLeaks++
			}
			for _, want := range recallExpected {
				m.recallEntitiesTotal++
				if strings.Contains(showOut, want) {
					m.recallEntitiesHit++
				}
			}
		}
	}

	// --- Fixtures F25..F30: ACP Handover Settlement (4 new-bridge + 2 legacy-bridge) ---
	for f := 25; f <= 30; f++ {
		isNewBridge := f <= 28
		now := baseNow.Add(time.Duration(f) * time.Minute)
		home := t.TempDir()
		sp, herdr := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "pane.get":
				return map[string]any{"pane": map[string]any{"pane_id": params["pane_id"], "workspace_id": "w-old"}}, nil, false
			case "workspace.list":
				return map[string]any{"workspaces": []map[string]any{{"workspace_id": "w-old", "label": routerLabel}}}, nil, false
			case "workspace.create":
				return map[string]any{"workspace": map[string]any{"workspace_id": "w-new"}, "root_pane": map[string]any{"pane_id": "w-new:p1"}}, nil, false
			default:
				return map[string]any{}, nil, false
			}
		})
		sp.dir = home
		sp.s.dataDir = home
		sp.s.home = home
		sp.st.Settings.RouterKind = "demo-acp"
		sp.nowFn = func() time.Time { return now }
		herdr.Remember("w-old:p1", routerName)
		sp.ensureMemory()

		sessID := fmt.Sprintf("sess-acp-abl-%02d", f)
		logPath := filepath.Join(sp.s.bridgeTranscriptDir("demo-acp"), sessID+".jsonl")
		lines := []string{
			fmt.Sprintf(`{"type":"user","text":"prior turn","ts":%d}`, now.Add(-time.Minute).UnixMilli()),
			fmt.Sprintf(`{"type":"assistant","id":"m0","text":"prior done","ts":%d}`, now.Add(-55*time.Second).UnixMilli()),
		}
		if isNewBridge && useC {
			lines = append(lines, fmt.Sprintf(`{"type":"turn_end","status":"done","ts":%d}`, now.Add(-54*time.Second).UnixMilli()))
		}
		// Handover turn starts with a running tool call.
		lines = append(lines,
			fmt.Sprintf(`{"type":"user","text":"[calico] Handover. Context is 80%% full.","ts":%d}`, now.Add(time.Second).UnixMilli()),
			fmt.Sprintf(`{"type":"tool","id":"tc1","title":"Write","status":"in_progress","ts":%d}`, now.Add(time.Second).UnixMilli()),
		)
		writeClaudeRouterLogLines(t, logPath, lines)

		sp.mu.Lock()
		sp.handover = &handover{at: now, kind: "demo-acp", session: sessID, pane: "w-old:p1", pct: 80, preUserCnt: 1}
		sp.mu.Unlock()
		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "w-old:p1", Kind: "demo-acp", Status: "idle", Session: sessID},
		}

		// Tool still running at t=8s -> MUST NOT prematurely kill!
		sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(8*time.Second))
		sp.mu.Lock()
		killedEarly := sp.handover == nil
		sp.mu.Unlock()
		if killedEarly {
			m.acpPrematureKills++
			waitRouterLaunchDone(t, sp)
			continue
		}

		// Now reset handover start time to simulate clean completion at t=1s,
		// and probe t = 1s, 2s, ..., 10s to measure exact settle latency.
		lines = append(lines,
			fmt.Sprintf(`{"type":"tool","id":"tc1","title":"Write","status":"completed","output":"ok","ts":%d}`, now.Add(time.Second).UnixMilli()),
			fmt.Sprintf(`{"type":"assistant","id":"m1","text":"Saved memory.","ts":%d}`, now.Add(time.Second).UnixMilli()),
		)
		if isNewBridge && useC {
			lines = append(lines, fmt.Sprintf(`{"type":"turn_end","status":"done","ts":%d}`, now.Add(time.Second).UnixMilli()))
		}
		writeClaudeRouterLogLines(t, logPath, lines)

		settledSec := 10
		for sec := 1; sec <= 10; sec++ {
			sp.checkHandoverAt(context.Background(), liveIdle, false, now.Add(time.Duration(sec)*time.Second))
			sp.mu.Lock()
			done := sp.handover == nil
			sp.mu.Unlock()
			if done {
				settledSec = sec
				break
			}
		}
		waitRouterLaunchDone(t, sp)

		if isNewBridge {
			m.acpNewCount++
			m.acpNewSettleSecSum += settledSec
		} else {
			m.acpLegacyCount++
			m.acpLegacySettleSum += settledSec
		}
	}

	return m
}

// clipHandoffBySectionPriorityLegacyActiveFirst reproduces the pre-fix efa94d29
// priority order (Active=3 > Open=2 > Decided=1, without starvation guard) for
// deterministic A/B comparison against production Decided>Open>Active trimming.
func clipHandoffBySectionPriorityLegacyActiveFirst(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	legacyPrio := func(line string) (int, bool) {
		p, isH2 := handoffSectionPriority(line)
		if !isH2 {
			return 0, false
		}
		switch p {
		case 3: // Decided -> legacy 1
			return 1, true
		case 1: // Active -> legacy 3
			return 3, true
		default:
			return p, true
		}
	}
	lines := strings.Split(s, "\n")
	var sections []handoffSection
	cur := handoffSection{priority: 0}
	sawKnown := false
	flushCur := func() {
		if cur.heading != "" || len(cur.units) > 0 {
			sections = append(sections, cur)
		}
	}
	for _, ln := range lines {
		if prio, isH2 := legacyPrio(ln); isH2 {
			flushCur()
			if prio > 0 {
				sawKnown = true
			}
			cur = handoffSection{heading: ln, priority: prio}
			continue
		}
		if strings.TrimSpace(ln) == "" {
			if len(cur.units) > 0 {
				cur.trailingBlank = true
			}
			continue
		}
		cur.trailingBlank = false
		if (strings.HasPrefix(ln, "  ") || strings.HasPrefix(ln, "\t")) && !isHandoffBulletStart(ln) && len(cur.units) > 0 {
			last := len(cur.units) - 1
			cur.units[last] = append(cur.units[last], ln)
			continue
		}
		cur.units = append(cur.units, []string{ln})
	}
	flushCur()
	if !sawKnown {
		return clipHandoffLinesPlain(s, maxBytes)
	}
	const suffix = "\n… (trimmed)"
	limit := maxBytes - len(suffix)
	for {
		rendered := renderHandoffSections(sections)
		if rendered == "" {
			return clipHandoffLinesPlain(s, maxBytes)
		}
		if len(rendered) <= limit {
			return rendered + suffix
		}
		victim := -1
		for i := range sections {
			if len(sections[i].units) == 0 {
				continue
			}
			if victim < 0 || sections[i].priority <= sections[victim].priority {
				victim = i
			}
		}
		if victim < 0 {
			return clipHandoffLinesPlain(s, maxBytes)
		}
		sections[victim].units = sections[victim].units[:len(sections[victim].units)-1]
	}
}

// TestHandoffPriorityTrimGuardrailRetentionAblation runs a deterministic 12-fixture
// offline A/B ablation comparing Legacy (Active>Open>Decided) vs Production
// (Decided>Open>Active + starvation guard) across sanitized multi-topic overflow
// shapes (Active-heavy, mixed overload, and Decided-heavy).
func TestHandoffPriorityTrimGuardrailRetentionAblation(t *testing.T) {
	t.Parallel()

	type trimFixture struct {
		name       string
		body       string
		guardrails []string // critical Decided/Open anchors
		topActive  string   // leading Active anchor (starvation check)
	}

	const bodyBudget = handoffMaxBytes - 150 // realistic budget after metadata header
	var fixtures []trimFixture

	// 1..8: Active-heavy & mixed multi-worker overflow (mirroring real 4.5-5.5 KiB sessions).
	for f := 1; f <= 8; f++ {
		var b strings.Builder
		g1 := fmt.Sprintf("GUARDRAIL_NO_RESET_%02d", f)
		g2 := fmt.Sprintf("VETO_NO_EXTERNAL_SEND_%02d", f)
		g3 := fmt.Sprintf("GOTCHA_LIVE_PATH_%02d", f)
		topAct := fmt.Sprintf("TOP_ACTIVE_TRIGGER_%02d", f)

		b.WriteString("## Decided\n")
		fmt.Fprintf(&b, "- Baseline state %02d: local main verified with unit tests and worktrees cleaned; hold remote push until sign-off.\n", f)
		fmt.Fprintf(&b, "- Hard guardrail %02d (%s): NEVER run destructive retry cleanup on batch queue (exhausts retry cap permanently).\n", f, g1)
		fmt.Fprintf(&b, "- Human veto %02d (%s): update tracking table only; do NOT send outbound group notice unless explicitly requested.\n", f, g2)
		fmt.Fprintf(&b, "- Architecture ruling %02d: stay strictly SQLite-only and avoid adding external cluster dependencies for session metadata.\n", f)
		for extra := 1; extra <= 4+(f%3); extra++ {
			fmt.Fprintf(&b, "- Confirmed constraint %02d.%d: freeze schema revision and preserve backward-compatible fallback path before rollout.\n", f, extra)
		}
		b.WriteString("\n## Open\n")
		fmt.Fprintf(&b, "- Path gotcha %02d (%s): always read `/tmp/job-v2-%02d/PROGRESS.json`, never the paused v1 progress directory.\n", f, g3, f)
		fmt.Fprintf(&b, "- Version conflict %02d: bump package patch version because prior tag already exists on origin.\n", f)
		b.WriteString("\n## Active\n")
		fmt.Fprintf(&b, "- `review-gate-%02d` (%s): on APPROVE push PR and hold production tag for human confirmation.\n", f, topAct)
		for w := 2; w <= 26+f; w++ {
			fmt.Fprintf(&b, "- `worker-routine-%02d-%02d`: running standard read-only audit across module shard %02d (`internal/pkg/mod_%02d/check.go`) and reporting metrics summary.\n", f, w, w, w)
		}
		fixtures = append(fixtures, trimFixture{
			name:       fmt.Sprintf("ActiveHeavy_%02d", f),
			body:       b.String(),
			guardrails: []string{g1, g2, g3},
			topActive:  topAct,
		})
	}

	// 9..12: Decided-heavy overflow (verifies starvation guard keeps leading Open & Active alive).
	for f := 9; f <= 12; f++ {
		var b strings.Builder
		g1 := fmt.Sprintf("PRIMARY_VETO_%02d", f)
		g2 := fmt.Sprintf("OPEN_BLOCKER_%02d", f)
		topAct := fmt.Sprintf("CRITICAL_ACTIVE_%02d", f)

		b.WriteString("## Decided\n")
		fmt.Fprintf(&b, "- Primary guardrail %02d (%s): preserve immutable audit ledger and block schema drops before Q2 close.\n", f, g1)
		for i := 2; i <= 38+f; i++ {
			fmt.Fprintf(&b, "- Historical decision %02d.%02d: keep single-node execution boundary and log detailed benchmark variance notes.\n", f, i)
		}
		b.WriteString("\n## Open\n")
		fmt.Fprintf(&b, "- Unresolved blocker %02d (%s): wait for staging replica migration before primary DDL lock.\n", f, g2)
		fmt.Fprintf(&b, "- Secondary open note %02d: check flaky timing test after runner upgrade.\n", f)
		b.WriteString("\n## Active\n")
		fmt.Fprintf(&b, "- `deploy-check-%02d` (%s): verify checksum parity before proposing 50%% canary.\n", f, topAct)
		fmt.Fprintf(&b, "- `routine-export-%02d`: generating routine weekly CSV summary.\n", f)
		fixtures = append(fixtures, trimFixture{
			name:       fmt.Sprintf("DecidedHeavy_%02d", f),
			body:       b.String(),
			guardrails: []string{g1, g2},
			topActive:  topAct,
		})
	}

	type trimStats struct {
		guardrailTotal int
		guardrailHit   int
		starvedCount   int
		maxBytes       int
	}
	var legacy, prod trimStats

	for _, fx := range fixtures {
		if len(fx.body) <= bodyBudget {
			t.Fatalf("fixture %s must exceed budget %d, got %d", fx.name, bodyBudget, len(fx.body))
		}
		legOut := clipHandoffBySectionPriorityLegacyActiveFirst(fx.body, bodyBudget)
		prodOut := clipHandoffLines(fx.body, bodyBudget)

		if len(prodOut) > bodyBudget {
			t.Fatalf("%s: production trim exceeded budget: %d > %d", fx.name, len(prodOut), bodyBudget)
		}
		if len(legOut) > legacy.maxBytes {
			legacy.maxBytes = len(legOut)
		}
		if len(prodOut) > prod.maxBytes {
			prod.maxBytes = len(prodOut)
		}
		for _, g := range fx.guardrails {
			legacy.guardrailTotal++
			prod.guardrailTotal++
			if strings.Contains(legOut, g) {
				legacy.guardrailHit++
			}
			if strings.Contains(prodOut, g) {
				prod.guardrailHit++
			}
		}
		if !strings.Contains(legOut, "## Decided") || !strings.Contains(legOut, "## Open") || !strings.Contains(legOut, fx.topActive) {
			legacy.starvedCount++
		}
		if !strings.Contains(prodOut, "## Decided") || !strings.Contains(prodOut, "## Open") || !strings.Contains(prodOut, fx.topActive) {
			prod.starvedCount++
		}
	}

	t.Logf("\n=== Handoff Priority-Trim Guardrail Ablation (12 Sanitized Overflow Fixtures) ===\n"+
		"Legacy (Active>Open>Decided): guardrails=%d/%d (%.1f%%) | section_starvations=%d/12 | maxB=%d\n"+
		"Prod   (Decided>Open>Active): guardrails=%d/%d (%.1f%%) | section_starvations=%d/12 | maxB=%d",
		legacy.guardrailHit, legacy.guardrailTotal, 100.0*float64(legacy.guardrailHit)/float64(legacy.guardrailTotal), legacy.starvedCount, legacy.maxBytes,
		prod.guardrailHit, prod.guardrailTotal, 100.0*float64(prod.guardrailHit)/float64(prod.guardrailTotal), prod.starvedCount, prod.maxBytes)

	if prod.guardrailHit != prod.guardrailTotal {
		t.Fatalf("expected 100%% guardrail retention with Decided>Open>Active trim, got %d/%d", prod.guardrailHit, prod.guardrailTotal)
	}
	if prod.starvedCount != 0 {
		t.Fatalf("expected 0 section starvations with two-pass starvation guard, got %d", prod.starvedCount)
	}
	if prod.guardrailHit <= legacy.guardrailHit {
		t.Fatalf("expected production trimmer to strictly beat legacy trimmer on guardrail retention: prod=%d legacy=%d", prod.guardrailHit, legacy.guardrailHit)
	}
}

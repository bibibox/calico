package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	kvRouterFallbackKey        = "router_fallback"
	kvRouterBlockedTriggersKey = "router_blocked_triggers"
	quotaSwitchMaxOptions      = 3
	quotaModelProbeTimeout     = 2500 * time.Millisecond

	// Bounded one-shot transcript tail extraction for 0-quota cold switches.
	coldSwitchTranscriptReadMaxBytes = 1 << 20   // cap disk read to the trailing 1 MiB of a JSONL log
	coldSwitchTailMaxMessages        = 8         // max recent denoised transcript items (≈ 4 turns)
	coldSwitchTailMaxBytes           = 12 * 1024 // hard byte cap (12 KiB) for the injected tail block
	coldSwitchTailItemMaxRunes       = 1500      // per-item rune cap so one turn never crowds out others
	coldSwitchTailItemMaxLines       = 24        // per-item line cap
	coldSwitchTailStartMarker        = "Pre-switch session tail (unflushed transcript excerpt, oldest first):"
	coldSwitchTailEndMarker          = "--- end pre-switch session tail ---"
)

// routerFallbackState is persisted in SQLite kv['router_fallback'] so an active
// temporary fallback survives Hub restarts, session handovers, and nightly
// dreams without overwriting the user's primary Settings.RouterKind/RouterModel
// and without bouncing back into an exhausted model loop.
type routerFallbackState struct {
	Active         bool      `json:"active"`
	FromKind       string    `json:"from_kind,omitempty"`
	FromModel      string    `json:"from_model,omitempty"`
	ToKind         string    `json:"to_kind,omitempty"`
	ToModel        string    `json:"to_model,omitempty"`
	ActivatedAt    time.Time `json:"activated_at,omitempty"`
	ResetHint      string    `json:"reset_hint,omitempty"`
	AutoSwitchUsed bool      `json:"auto_switch_used,omitempty"`
	ExhaustedKeys  []string  `json:"exhausted_keys,omitempty"`
}

func (f *routerFallbackState) clone() *routerFallbackState {
	if f == nil {
		return nil
	}
	cp := *f
	cp.ExhaustedKeys = slices.Clone(f.ExhaustedKeys)
	return &cp
}

func (f *routerFallbackState) hasExhausted(key string) bool {
	if f == nil || key == "" {
		return false
	}
	return slices.Contains(f.ExhaustedKeys, key)
}

func (f *routerFallbackState) markExhausted(key string) {
	if f == nil || key == "" || slices.Contains(f.ExhaustedKeys, key) {
		return
	}
	f.ExhaustedKeys = append(f.ExhaustedKeys, key)
}

// normalizeRouterWebKind canonicalizes web-facing RouterKind aliases
// ("agy" -> "antigravity", "cursor-agent" -> "cursor", "oh-my-pi" -> "omp").
func normalizeRouterWebKind(kind string) string {
	k := strings.TrimSpace(kind)
	switch k {
	case "agy":
		return "antigravity"
	case "cursor-agent":
		return "cursor"
	case "oh-my-pi":
		return "omp"
	default:
		return k
	}
}

// routerTargetKey returns the canonical comparison key ("canonKind|model") for
// a router engine + model pair so aliases (e.g. antigravity vs agy) never bypass
// same-target or anti-loop checks.
func routerTargetKey(kind, model string) string {
	wk := normalizeRouterWebKind(kind)
	canon := kinds[wk]
	if canon == "" {
		canon = wk
	}
	return strings.ToLower(strings.TrimSpace(canon)) + "|" + strings.ToLower(strings.TrimSpace(model))
}

func sameRouterTarget(kindA, modelA, kindB, modelB string) bool {
	return routerTargetKey(kindA, modelA) == routerTargetKey(kindB, modelB)
}

func (sp *Super) routerFallbackLocked() *routerFallbackState {
	if !sp.routerFallbackLoaded {
		sp.routerFallbackLoaded = true
		var st routerFallbackState
		if json.Unmarshal([]byte(sp.st.routerKV[kvRouterFallbackKey]), &st) == nil &&
			(st.Active || st.AutoSwitchUsed || len(st.ExhaustedKeys) > 0) {
			st.FromKind = normalizeRouterWebKind(st.FromKind)
			st.ToKind = normalizeRouterWebKind(st.ToKind)
			sp.routerFallback = &st
		}
	}
	return sp.routerFallback
}

func (sp *Super) setRouterFallbackLocked(st *routerFallbackState) {
	sp.routerFallbackLoaded = true
	if st == nil || (!st.Active && !st.AutoSwitchUsed && len(st.ExhaustedKeys) == 0) {
		sp.routerFallback = nil
		sp.setRouterKVLocked(kvRouterFallbackKey, "")
		return
	}
	cp := st.clone()
	cp.FromKind = normalizeRouterWebKind(cp.FromKind)
	cp.ToKind = normalizeRouterWebKind(cp.ToKind)
	sp.routerFallback = cp
	if b, err := json.Marshal(cp); err == nil {
		sp.setRouterKVLocked(kvRouterFallbackKey, string(b))
	}
}

func (sp *Super) clearRouterFallbackLocked() bool {
	prev := sp.routerFallbackLocked()
	wasActive := prev != nil && prev.Active
	sp.setRouterFallbackLocked(nil)
	return wasActive
}

// effectiveRouterSettingsLocked returns the router launch settings currently in
// effect: when an automatic quota fallback is active, its runtime kind/model
// override is applied without mutating the user's persisted primary Settings.
func (sp *Super) effectiveRouterSettingsLocked() Settings {
	st := sp.st.Settings
	if fb := sp.routerFallbackLocked(); fb != nil && fb.Active && strings.TrimSpace(fb.ToKind) != "" {
		st.RouterKind = fb.ToKind
		st.RouterModel = fb.ToModel
		st.RouterEffort = fallbackRouterEffort(fb.ToKind, fb.ToModel, st.RouterEffort)
	}
	return st
}

func (sp *Super) routerBlockedTriggersLocked() []string {
	if !sp.routerBlockedLoaded {
		sp.routerBlockedLoaded = true
		var ids []string
		if json.Unmarshal([]byte(sp.st.routerKV[kvRouterBlockedTriggersKey]), &ids) == nil {
			sp.routerBlockedTriggers = ids
		}
	}
	return sp.routerBlockedTriggers
}

func (sp *Super) setRouterBlockedTriggersLocked(ids []string) {
	sp.routerBlockedLoaded = true
	if len(ids) == 0 {
		sp.routerBlockedTriggers = nil
		sp.setRouterKVLocked(kvRouterBlockedTriggersKey, "")
		return
	}
	dedup := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id != "" && !slices.Contains(dedup, id) {
			dedup = append(dedup, id)
		}
	}
	if len(dedup) > 40 {
		dedup = dedup[len(dedup)-40:]
	}
	sp.routerBlockedTriggers = dedup
	if b, err := json.Marshal(dedup); err == nil {
		sp.setRouterKVLocked(kvRouterBlockedTriggersKey, string(b))
	}
}

func (sp *Super) recordBlockedTriggersLocked(ids []string) {
	if len(ids) == 0 {
		return
	}
	cur := append([]string(nil), sp.routerBlockedTriggersLocked()...)
	cur = append(cur, ids...)
	sp.setRouterBlockedTriggersLocked(cur)
}

func (sp *Super) clearBlockedTriggersLocked() {
	sp.setRouterBlockedTriggersLocked(nil)
}

// routerEngineFailedLocked reports whether the active engine is known broken:
// a fatal error, or messages still blocked on its last failure (persisted, so
// it survives Hub restarts). An engine switch then restarts directly instead
// of asking the broken engine for a memory handover.
func (sp *Super) routerEngineFailedLocked() bool {
	if e := sp.routerErr; e != nil && (e.Code == "quota" || e.Code == "auth" || e.Code == "region" || e.Code == "network") {
		return true
	}
	return len(sp.routerBlockedTriggersLocked()) > 0
}

const routerHandledTriggersMax = 512

// markRouterTriggersHandledLocked records trigger IDs that a router session has
// already processed (replied to, settled cleanly, or carried into a handover)
// and prunes them from routerBlockedTriggers so an engine switch or handover
// race never re-queues them into the replacement session. Caller holds sp.mu.
func (sp *Super) markRouterTriggersHandledLocked(ids []string, now time.Time) {
	if sp == nil || len(ids) == 0 {
		return
	}
	if now.IsZero() {
		now = sp.now()
	}
	if sp.routerHandledTriggers == nil {
		sp.routerHandledTriggers = map[string]time.Time{}
	}
	handledSet := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimPrefix(strings.TrimSpace(id), "#")
		if id == "" {
			continue
		}
		sp.routerHandledTriggers[id] = now
		handledSet[id] = true
	}
	if len(handledSet) == 0 {
		return
	}
	if cur := sp.routerBlockedTriggersLocked(); len(cur) > 0 {
		kept := make([]string, 0, len(cur))
		for _, bid := range cur {
			if !handledSet[bid] {
				kept = append(kept, bid)
			}
		}
		if len(kept) != len(cur) {
			sp.setRouterBlockedTriggersLocked(kept)
		}
	}
	if len(sp.routerHandledTriggers) > routerHandledTriggersMax {
		type kv struct {
			id string
			at time.Time
		}
		all := make([]kv, 0, len(sp.routerHandledTriggers))
		for id, at := range sp.routerHandledTriggers {
			all = append(all, kv{id: id, at: at})
		}
		sort.Slice(all, func(i, j int) bool { return all[i].at.Before(all[j].at) })
		drop := len(all) - routerHandledTriggersMax/2
		for i := 0; i < drop; i++ {
			delete(sp.routerHandledTriggers, all[i].id)
		}
	}
}

func (sp *Super) isRouterTriggerHandledLocked(tid string) bool {
	if sp == nil {
		return false
	}
	tid = strings.TrimPrefix(strings.TrimSpace(tid), "#")
	if tid == "" {
		return false
	}
	_, ok := sp.routerHandledTriggers[tid]
	return ok
}

func (sp *Super) isRouterTriggerAlreadyRepliedLocked(t *Trigger) bool {
	if sp == nil || sp.st == nil || t == nil || strings.TrimSpace(t.Entry) == "" {
		return false
	}
	wantEntry := strings.TrimSpace(t.Entry)
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if e == nil || e.Role != "calico" || e.Re == nil {
			continue
		}
		if strings.TrimSpace(e.Re.Entry) == wantEntry || e.Re.Report == wantEntry {
			return true
		}
	}
	return false
}

// requeueTriggersForRouterLocked restores delivered triggers from a blocked
// router turn back to "queued" targeted at routerName so the freshly launched
// replacement model automatically continues handling them without dropping a
// single message or worker report. Already-handled, already-replied, or
// currently delivering triggers are skipped to prevent duplicate delivery
// across engine switches and handovers.
func (sp *Super) requeueTriggersForRouterLocked(ids []string) int {
	if len(ids) == 0 {
		return 0
	}
	n := 0
	seen := map[string]bool{}
	for _, tid := range ids {
		tid = strings.TrimSpace(tid)
		if tid == "" || seen[tid] {
			continue
		}
		seen[tid] = true
		if sp.isRouterTriggerHandledLocked(tid) || sp.routerDelivering[tid] {
			continue
		}
		t := sp.st.trigger(tid)
		if t == nil {
			continue
		}
		// Skip ephemeral ROUTER.md re-read prompts: a fresh router reads it on start.
		if sp.rereadTrig != nil && t.ID == sp.rereadTrig.ID {
			continue
		}
		if t.Source == "system" && strings.HasPrefix(t.Text, "ROUTER.md changed") {
			continue
		}
		if t.Status == "ignored" {
			continue
		}
		if sp.isRouterTriggerAlreadyRepliedLocked(t) {
			continue
		}
		eid := ""
		if t.Source == "chat" {
			eid = chatTriggerEntryID(t)
			// A manual 重送 already queued a newer trigger for this message.
			if latest := sp.latestChatTriggerForEntryLocked(eid); latest != nil && latest.ID != t.ID {
				continue
			}
		}
		t.Status = "queued"
		if !slices.Contains(t.Targets, routerName) {
			t.Targets = append(t.Targets, routerName)
		}
		if eid != "" {
			sp.clearMissedEntryLocked(eid)
		}
		n++
	}
	if n > 0 {
		sp.changedLocked()
	}
	return n
}

// routerEngineDisplayLabel returns the human-readable name for a web or
// canonical router kind (including installed local standalone plugins).
func (sp *Super) routerEngineDisplayLabel(kind string) string {
	wk := normalizeRouterWebKind(kind)
	if canon, ok := kinds[wk]; ok {
		if lbl := agentNames[canon]; lbl != "" {
			return lbl
		}
	}
	if sp != nil && sp.s != nil {
		if p := sp.s.localStandalonePlugin(wk); p != nil {
			if strings.TrimSpace(p.Label) != "" {
				return strings.TrimSpace(p.Label)
			}
			return p.ID
		}
	}
	if wk == "" {
		return "Calico"
	}
	return wk
}

func (sp *Super) formatRouterTargetLabel(kind, model string) string {
	eng := sp.routerEngineDisplayLabel(kind)
	m := strings.TrimSpace(model)
	if m == "" {
		return eng
	}
	return eng + " · " + m
}

func formatResetPhraseZh(reset quotaResetHint) string {
	if strings.TrimSpace(reset.Text) == "" {
		return ""
	}
	if reset.IsClock {
		return "（预计 " + reset.Text + " 重置）"
	}
	return "（预计 " + reset.Text + " 后重置）"
}

// archiveRouterSessionBeforeSwitch snapshots the previous router session into
// history as unflushed, refreshes memory/messages.md + tasks/index.md, and arms
// a one-shot cold-switch pickup pointer on Super so the freshly launched model
// can skim the pre-switch tail without making any LLM call to the exhausted model.
func (sp *Super) archiveRouterSessionBeforeSwitch(ctx context.Context, title string) string {
	return sp.archiveRouterSessionBeforeSwitchWithReason(ctx, routerUnflushedReasonQuotaSwitch, title)
}

func (sp *Super) archiveRouterSessionBeforeSwitchWithReason(ctx context.Context, reason, title string) string {
	if sp == nil {
		return ""
	}
	if strings.TrimSpace(reason) == "" {
		reason = routerUnflushedReasonQuotaSwitch
	}
	sp.writeMessages()
	sp.refreshTasksIndex()

	var kind, sess, trPath, trFormat, pane string
	alive := false
	if sp.s != nil && sp.s.herdr != nil {
		if live, ok := sp.liveAgents(ctx); ok {
			if a, ok := live[routerName]; ok {
				alive = true
				pane = a.Pane
				kind = normalizeRouterLiveKind(a.Kind)
				win := sp.resolveRouterWindow(ctx, a, sp.now())
				_, sess, trPath, trFormat = sp.routerContextUsageWithMetaSpec(a, win)
			}
		}
	}

	// Fall back to persisted/active session metadata if the exhausted pane
	// already exited (e.g. delayed click on a quota recovery card) or omitted
	// its session ID.
	if sess == "" || kind == "" {
		sp.mu.Lock()
		if canon := sp.routerCanonicalLocked(); canon != nil {
			if kind == "" {
				kind = normalizeRouterLiveKind(canon.Kind)
			}
			if sess == "" {
				sess = strings.TrimSpace(canon.Session)
			}
			if pane == "" {
				pane = strings.TrimSpace(canon.PaneID)
			}
		}
		if sess == "" {
			sess = strings.TrimSpace(sp.routerTurnSession)
		}
		if pane == "" {
			pane = strings.TrimSpace(sp.routerTurnPane)
		}
		if kind == "" {
			activeKind, _ := sp.activeRouterTargetLocked()
			kind = normalizeRouterLiveKind(activeKind)
		}
		sp.mu.Unlock()
	}

	if sp.s != nil && trPath == "" && kind != "" {
		if sess != "" {
			trPath, trFormat = sp.s.findTranscript(kind, "id", sess, pane, sp.routerDir())
		} else if alive && pane != "" {
			trPath, trFormat = sp.s.findTranscript(kind, "", "", pane, sp.routerDir())
		}
	}

	histRef := ""
	if sp.s != nil && sess != "" {
		now := sp.now()
		if now.IsZero() {
			now = time.Now()
		}
		e := &Ended{
			Kind:      kind,
			Cwd:       sp.routerDir(),
			Name:      routerName,
			Session:   sess,
			Reason:    reason,
			Unflushed: true,
			Ended:     now,
			Title:     title,
		}
		sp.s.remember(e)
		if e.ID != "" {
			histRef = "h:" + e.ID
		}
	}

	prevPtr := &routerUnflushedPrev{
		Reason:     reason,
		Kind:       kind,
		Session:    sess,
		Format:     trFormat,
		HistoryRef: histRef,
		Transcript: trPath,
	}
	sp.mu.Lock()
	if prevPtr.hasRef() || sp.routerPrevUnflushed == nil {
		sp.routerPrevUnflushed = prevPtr
	}
	sp.setLastHandoverSessionLocked("")
	sp.mu.Unlock()
	sp.clearStaleHandoffFile()
	return histRef
}

func (sp *Super) inferColdSwitchTranscriptFormat(kind, path string) string {
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(path)), "store.db") {
		return "cursor-store"
	}
	k := normalizeRouterLiveKind(strings.TrimSpace(kind))
	if sp != nil && sp.s != nil && k != "" {
		k = sp.s.resolveTranscriptKind(k)
	}
	if k == "" {
		return ""
	}
	if k == windowsCodexKind {
		return "codex"
	}
	if k == "claude" || k == "codex" || k == "agy" || isBridgeKind(k) {
		return k
	}
	return "acp"
}

func readTranscriptTailBounded(path, format string, maxReadBytes int64) []*Message {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(format) == "" {
		return nil
	}
	tr := newTranscript(path, format)
	if tr.format == "cursor-store" {
		tr.loadCursorStore(true)
		return tr.msgs
	}
	fi, err := os.Stat(tr.path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 {
		return nil
	}
	if maxReadBytes > 0 && fi.Size() > maxReadBytes {
		tr.offset = fi.Size() - maxReadBytes
		tr.partial = true
	}
	tr.update()
	return tr.msgs
}

func stripBracketedBlock(s, startMarker, endMarker string) string {
	for {
		si := strings.Index(s, startMarker)
		if si < 0 {
			return s
		}
		afterStart := s[si+len(startMarker):]
		ei := strings.Index(afterStart, endMarker)
		if ei < 0 {
			return strings.TrimRight(s[:si], "\n")
		}
		tail := afterStart[ei+len(endMarker):]
		tail = strings.TrimPrefix(tail, "\n")
		s = s[:si] + tail
	}
}

func isCalicoEventBatchHeader(line string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), "[calico] ")
	if !ok {
		return false
	}
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	if i == 0 || i >= len(rest) {
		return false
	}
	return strings.HasPrefix(rest[i:], " new event") || strings.HasPrefix(rest[i:], " mid-turn event")
}

func triggerIDFromEventHeader(line string) (string, bool) {
	if !strings.HasPrefix(line, "#") {
		return "", false
	}
	sep := strings.Index(line, " · ")
	if sep <= 1 {
		return "", false
	}
	id := strings.TrimSpace(line[1:sep])
	if id == "" || strings.ContainsAny(id, " \t") {
		return "", false
	}
	return id, true
}

func filterNoisyPickupLines(lines []string, dedent bool) []string {
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if strings.Contains(trimmed, "[approval_token:") ||
			strings.Contains(trimmed, "[if replying to this scheduled check,") {
			continue
		}
		if dedent {
			ln = strings.TrimPrefix(ln, "  ")
		}
		out = append(out, strings.TrimRight(ln, " \t"))
	}
	return out
}

var coldSwitchEventEntryRe = regexp.MustCompile(`\s·\sentry\s+([A-Za-z0-9_-]+)\b`)

func entryIDFromEventHeader(line string) string {
	m := coldSwitchEventEntryRe.FindStringSubmatch(line)
	if len(m) != 2 {
		return ""
	}
	return m[1]
}

// stripInlinedMemory drops the blocks Calico inlines at a session's start.
func stripInlinedMemory(raw string) string {
	s := strings.ToValidUTF8(raw, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = stripBracketedBlock(s, sessionStartInlineStartMarker, sessionStartInlineEndMarker)
	s = stripBracketedBlock(s, sessionStartAnchorsStartMarker, sessionStartAnchorsEndMarker)
	s = stripBracketedBlock(s, sessionStartSlidingStartMarker, sessionStartSlidingEndMarker)
	s = stripBracketedBlock(s, unflushedSnapshotStartMarker, unflushedSnapshotEndMarker)
	s = stripBracketedBlock(s, coldSwitchTailStartMarker, coldSwitchTailEndMarker)
	return stripBracketedBlock(s, sessionStartHandoffStartPrefix, sessionStartHandoffEndMarker)
}

func cleanColdSwitchUserMessage(raw string, excludeTriggerIDs map[string]bool) string {
	return cleanColdSwitchUserMessageWithExcludes(raw, excludeTriggerIDs, nil)
}

func cleanColdSwitchUserMessageWithExcludes(raw string, excludeTriggerIDs, excludeEntryIDs map[string]bool) string {
	s := stripInlinedMemory(raw)
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || strings.HasPrefix(trimmed, "[calico] Handover.") || isSystemRetryPrompt(trimmed) {
		return ""
	}
	lines := strings.Split(s, "\n")
	batchIdx := -1
	for i, ln := range lines {
		if isCalicoEventBatchHeader(ln) {
			batchIdx = i
			break
		}
	}
	if batchIdx < 0 {
		if strings.HasPrefix(trimmed, "[calico] Session start.") || strings.HasPrefix(trimmed, "ROUTER.md changed") {
			return ""
		}
		kept := filterNoisyPickupLines(lines, false)
		return strings.TrimSpace(strings.Join(kept, "\n"))
	}
	bodyLines := lines[batchIdx+1:]
	type evBlock struct {
		tid   string
		lines []string
	}
	var blocks []evBlock
	for _, ln := range bodyLines {
		if tid, ok := triggerIDFromEventHeader(ln); ok {
			blocks = append(blocks, evBlock{tid: tid, lines: []string{strings.TrimRight(ln, " \t")}})
			continue
		}
		if len(blocks) > 0 {
			blocks[len(blocks)-1].lines = append(blocks[len(blocks)-1].lines, ln)
		}
	}
	if len(blocks) == 0 {
		kept := filterNoisyPickupLines(bodyLines, true)
		return strings.TrimSpace(strings.Join(kept, "\n"))
	}
	keptBlocks := make([]string, 0, len(blocks))
	for _, blk := range blocks {
		if excludeTriggerIDs[blk.tid] {
			continue
		}
		header := blk.lines[0]
		if len(excludeEntryIDs) > 0 {
			if eid := entryIDFromEventHeader(header); eid != "" && excludeEntryIDs[eid] {
				continue
			}
		}
		filteredBody := filterNoisyPickupLines(blk.lines[1:], true)
		joinedBody := strings.TrimSpace(strings.Join(filteredBody, "\n"))
		if strings.Contains(header, " · system") && strings.Contains(joinedBody, "ROUTER.md changed") {
			continue
		}
		if joinedBody == "" {
			keptBlocks = append(keptBlocks, header)
		} else {
			keptBlocks = append(keptBlocks, header+"\n"+joinedBody)
		}
	}
	return strings.TrimSpace(strings.Join(keptBlocks, "\n"))
}

func cleanColdSwitchAssistantMessage(m *Message) string {
	if m == nil || m.Error {
		return ""
	}
	s := strings.ToValidUTF8(m.Text, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || strings.HasPrefix(trimmed, "⚠") {
		return ""
	}
	if exhausted, _ := classifyRouterQuotaError(trimmed); exhausted && len(trimmed) < 400 {
		return ""
	}
	kept := filterNoisyPickupLines(strings.Split(s, "\n"), false)
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func normalizeClipColdSwitchText(raw string, maxRunes, maxLines int) string {
	raw = strings.ToValidUTF8(raw, "")
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	rawLines := strings.Split(raw, "\n")
	clean := make([]string, 0, len(rawLines))
	blankRun := 0
	for _, line := range rawLines {
		trimmed := strings.TrimRight(line, " \t")
		if strings.TrimSpace(trimmed) == "" {
			if len(clean) == 0 || blankRun > 0 {
				continue
			}
			blankRun++
			clean = append(clean, "")
			continue
		}
		blankRun = 0
		clean = append(clean, trimmed)
	}
	for len(clean) > 0 && clean[len(clean)-1] == "" {
		clean = clean[:len(clean)-1]
	}
	if len(clean) == 0 {
		return ""
	}
	lineTruncated := false
	if maxLines > 0 && len(clean) > maxLines {
		clean = clean[:maxLines]
		for len(clean) > 0 && clean[len(clean)-1] == "" {
			clean = clean[:len(clean)-1]
		}
		lineTruncated = true
	}
	joined := strings.Join(clean, "\n")
	if maxRunes > 0 && utf8.RuneCountInString(joined) > maxRunes {
		return clipRunesPreserveLines(joined, maxRunes)
	}
	if lineTruncated && !strings.HasSuffix(joined, "…") {
		joined += "…"
	}
	return joined
}

func formatColdSwitchBullet(speaker, body string) string {
	if body == "" {
		return ""
	}
	header := "- [" + speaker + "] "
	if !strings.Contains(body, "\n") {
		return header + body
	}
	parts := strings.Split(body, "\n")
	var b strings.Builder
	b.WriteString(header)
	b.WriteString(parts[0])
	for _, line := range parts[1:] {
		if line == "" {
			b.WriteString("\n")
		} else {
			b.WriteString("\n  ")
			b.WriteString(line)
		}
	}
	return b.String()
}

// coldSwitchTranscriptTail extracts a bounded, denoised, secret-redacted tail
// excerpt from the previous session's local transcript for one-shot injection
// into the replacement model's sessionStart() prompt. Returns "" on missing,
// unreadable, or empty transcripts so callers can degrade gracefully.
func (sp *Super) coldSwitchTranscriptTail(prev *routerUnflushedPrev, excludeTriggerIDs map[string]bool, maxMessages, maxBytes int) string {
	return sp.coldSwitchTranscriptTailDedup(prev, excludeTriggerIDs, nil, maxMessages, maxBytes)
}

func (sp *Super) coldSwitchTranscriptTailDedup(prev *routerUnflushedPrev, excludeTriggerIDs, excludeEntryIDs map[string]bool, maxMessages, maxBytes int) string {
	if sp == nil || prev == nil || maxMessages <= 0 || maxBytes <= 0 {
		return ""
	}
	trPath := strings.TrimSpace(prev.Transcript)
	trFormat := strings.TrimSpace(prev.Format)
	if trPath == "" && sp.s != nil && strings.TrimSpace(prev.Session) != "" && strings.TrimSpace(prev.Kind) != "" {
		trPath, trFormat = sp.s.findTranscript(prev.Kind, "id", strings.TrimSpace(prev.Session), "", sp.routerDir())
	}
	if trPath == "" {
		return ""
	}
	if trFormat == "" {
		trFormat = sp.inferColdSwitchTranscriptFormat(prev.Kind, trPath)
	}
	if trFormat == "" {
		return ""
	}
	msgs := readTranscriptTailBounded(trPath, trFormat, coldSwitchTranscriptReadMaxBytes)
	if len(msgs) == 0 {
		return ""
	}
	overhead := len(coldSwitchTailStartMarker) + 1 + len(coldSwitchTailEndMarker) + 1
	budget := maxBytes - overhead
	if budget < 128 {
		return ""
	}
	var keptRev []string
	used := 0
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m == nil {
			continue
		}
		var speaker, cleaned string
		switch m.Kind {
		case "user":
			speaker = "Event"
			cleaned = cleanColdSwitchUserMessageWithExcludes(m.Text, excludeTriggerIDs, excludeEntryIDs)
		case "assistant":
			speaker = "Calico"
			cleaned = cleanColdSwitchAssistantMessage(m)
		default:
			continue
		}
		if cleaned == "" {
			continue
		}
		cleaned = sanitizeUpdateErr(redactPluginText(sp.secrets, cleaned))
		body := normalizeClipColdSwitchText(cleaned, coldSwitchTailItemMaxRunes, coldSwitchTailItemMaxLines)
		bullet := formatColdSwitchBullet(speaker, body)
		if bullet == "" {
			continue
		}
		need := len(bullet) + 1
		if used+need > budget {
			if len(keptRev) == 0 {
				prefixLen := len("- [" + speaker + "] ")
				avail := budget - prefixLen - 4
				if avail > 32 {
					maxR := min(avail, coldSwitchTailItemMaxRunes)
					clipped := normalizeClipColdSwitchText(cleaned, maxR, 4)
					bullet = formatColdSwitchBullet(speaker, clipped)
					for len(bullet)+1 > budget {
						curR := utf8.RuneCountInString(clipped)
						if curR <= 16 {
							break
						}
						nextR := curR * 3 / 4
						if nextR >= curR {
							nextR = curR - 1
						}
						clipped = clipRunesPreserveLines(clipped, nextR)
						bullet = formatColdSwitchBullet(speaker, clipped)
					}
					if clipped != "" && len(bullet)+1 <= budget {
						keptRev = append(keptRev, bullet)
					}
				}
			}
			break
		}
		keptRev = append(keptRev, bullet)
		used += need
		if len(keptRev) >= maxMessages {
			break
		}
	}
	if len(keptRev) == 0 {
		return ""
	}
	for i, j := 0, len(keptRev)-1; i < j; i, j = i+1, j-1 {
		keptRev[i], keptRev[j] = keptRev[j], keptRev[i]
	}
	var b strings.Builder
	b.WriteString(coldSwitchTailStartMarker)
	b.WriteByte('\n')
	b.WriteString(strings.Join(keptRev, "\n"))
	b.WriteByte('\n')
	b.WriteString(coldSwitchTailEndMarker)
	b.WriteByte('\n')
	return b.String()
}

// activeRouterTargetLocked returns the live running router (kind, model) when
// available (via routerLaunchLocked or legacy routerRunLocked), falling back to
// effectiveRouterSettingsLocked when no launch/run state has been recorded yet.
// Preferring the live running target prevents pending settings edits from
// mislabeling a healthy not-yet-launched model as quota-exhausted.
func (sp *Super) activeRouterTargetLocked() (kind, model string) {
	eff := sp.effectiveRouterSettingsLocked()
	kind = normalizeRouterWebKind(eff.RouterKind)
	model = strings.TrimSpace(eff.RouterModel)
	if launch := sp.routerLaunchLocked(); launch != nil && strings.TrimSpace(launch.Kind) != "" {
		kind = normalizeRouterWebKind(launch.Kind)
		model = strings.TrimSpace(launch.Model)
	} else if run := sp.routerRunLocked(); run != nil {
		model = strings.TrimSpace(run[0])
	}
	return kind, model
}

// handleRouterQuotaExhausted runs immediately (skipping all 3 backoff retries)
// when routerSettled detects deterministic quota/usage/credit exhaustion.
//   - If a valid, installed, non-looping fallback engine/model is configured, it
//     activates the temporary runtime fallback override, re-queues the blocked
//     turn triggers, archives context, notifies chat:main + channels, and
//     restarts the router into the fallback model.
//   - Otherwise (unconfigured, invalid/uninstalled, same as current, or the
//     fallback itself exhausted), it persists the blocked triggers and posts an
//     actionable recovery card with 2–3 one-click switch options (synced across
//     Web UI and Feishu).
func (sp *Super) handleRouterQuotaExhausted(ctx context.Context, pane, rawErr string, reset quotaResetHint) {
	now := sp.now()
	sp.mu.Lock()
	curKind, curModel := sp.activeRouterTargetLocked()
	curKey := routerTargetKey(curKind, curModel)

	primaryKind := normalizeRouterWebKind(sp.st.Settings.RouterKind)
	primaryModel := strings.TrimSpace(sp.st.Settings.RouterModel)
	fbKind := normalizeRouterWebKind(sp.st.Settings.RouterFallbackKind)
	fbModel := strings.TrimSpace(sp.st.Settings.RouterFallbackModel)

	prevFB := sp.routerFallbackLocked().clone()
	wasFallbackActive := prevFB != nil && prevFB.Active
	autoAlreadyUsed := prevFB != nil && prevFB.AutoSwitchUsed

	blocked := slices.Clone(sp.routerTurnTriggers)
	if len(sp.routerBlockedTriggersLocked()) > 0 {
		blocked = append(slices.Clone(sp.routerBlockedTriggersLocked()), blocked...)
	}
	sp.routerRetries = 0
	sp.cancelRouterRetryLocked()
	sp.mu.Unlock()

	log.Printf("router quota exhausted (%s/%s, reset=%q): rawErr=%q", curKind, curModel, reset.Text, clip(oneLine(rawErr), 240))

	var qSnap QuotaSnapshot
	hasQuota := false
	if sp != nil && sp.s != nil && sp.s.quota != nil {
		qSnap, hasQuota = sp.s.quota.CachedSnapshot()
	}

	exhaustedSet := map[string]bool{curKey: true}
	if prevFB != nil {
		for _, k := range prevFB.ExhaustedKeys {
			exhaustedSet[k] = true
		}
	}
	defaultModelHint := func(canonKind string) string {
		m, _ := sp.cachedDefaultModelForKind(ctx, canonKind)
		if m == "" && canonKind == "agy" {
			return defaultAgyRouterModel
		}
		return m
	}
	exhaustedPools, exhaustedBases := deriveExhaustedQuotaSets(exhaustedSet, qSnap, hasQuota, defaultModelHint, now)

	canAutoSwitch := false
	resolvedFBKind := ""
	if fbKind != "" && !autoAlreadyUsed && !wasFallbackActive {
		fbKey := routerTargetKey(fbKind, fbModel)
		curCanon := canonicalQuotaPoolKind(curKind)
		fbCanon := canonicalQuotaPoolKind(fbKind)
		fbEffModel := fbModel
		fbEffLabel := ""
		if fbEffModel == "" {
			fbEffModel, fbEffLabel = sp.cachedDefaultModelForKind(ctx, fbKind)
			if fbEffModel == "" && fbCanon == "agy" {
				fbEffModel = defaultAgyRouterModel
			}
		}
		fbBase := normalizeModelBaseKey(firstNonEmpty(fbEffModel, fbEffLabel))
		fbPoolKey, fbPct, _ := resolveModelQuotaPool(qSnap, hasQuota, fbCanon, fbEffModel, fbEffLabel, now)
		samePoolBlocked := (fbBase != "" && exhaustedBases[fbCanon+"|"+fbBase]) ||
			(fbPoolKey != "" && exhaustedPools[fbPoolKey]) ||
			(fbCanon == curCanon && sameQuotaPool(qSnap, hasQuota, curCanon, curModel, "", fbEffModel, fbEffLabel, now)) ||
			fbPct == 0
		if !sameRouterTarget(curKind, curModel, fbKind, fbModel) && !exhaustedSet[fbKey] && !samePoolBlocked {
			if sp.s == nil {
				resolvedFBKind = fbKind
				canAutoSwitch = true
			} else if _, rwk, installed := sp.s.isRouterEngineInstalled(fbKind); installed {
				resolvedFBKind = rwk
				canAutoSwitch = true
			}
		}
	}

	if canAutoSwitch {
		sp.executeAutoQuotaFallback(ctx, curKind, curModel, curKey, resolvedFBKind, fbModel, reset, prevFB, blocked, now)
		return
	}

	sp.postQuotaSwitchRecoveryCard(ctx, curKind, curModel, curKey, primaryKind, primaryModel, wasFallbackActive, rawErr, reset, prevFB, exhaustedSet, blocked, now)
}

func (sp *Super) executeAutoQuotaFallback(
	ctx context.Context,
	fromKind, fromModel, fromKey, toKind, toModel string,
	reset quotaResetHint,
	prevFB *routerFallbackState,
	blocked []string,
	now time.Time,
) {
	histRef := sp.archiveRouterSessionBeforeSwitch(ctx, "Calico · 切至备用前的会话（"+now.Format("01-02 15:04")+"）")

	nextFB := prevFB.clone()
	if nextFB == nil {
		nextFB = &routerFallbackState{}
	}
	nextFB.Active = true
	nextFB.FromKind = fromKind
	nextFB.FromModel = fromModel
	nextFB.ToKind = toKind
	nextFB.ToModel = toModel
	nextFB.ActivatedAt = now
	nextFB.ResetHint = reset.Text
	nextFB.AutoSwitchUsed = true
	nextFB.markExhausted(fromKey)

	fromLabel := sp.formatRouterTargetLabel(fromKind, fromModel)
	toLabel := sp.formatRouterTargetLabel(toKind, toModel)
	resetPart := formatResetPhraseZh(reset)
	noticeText := fmt.Sprintf(
		"原模型（%s）额度已满%s，已自动切至备用 %s 并继续处理刚才的消息（原主模型偏好未改，随时可在顶栏切回）",
		fromLabel, resetPart, toLabel,
	)

	sp.mu.Lock()
	sp.setRouterFallbackLocked(nextFB)
	sp.routerErr = nil
	sp.requeueTriggersForRouterLocked(blocked)
	sp.clearBlockedTriggersLocked()
	sp.clearActiveTurnCheckpointLocked()
	superseded := sp.resolveOpenSwitchCardsLocked("已自动切至备用 "+toLabel, now)

	// Record a visible light notification event (ref != routerName so it is
	// never filtered out as wakeup chatter) and mirror to configured channels.
	e := sp.addEntryLocked("event", mainThread, noticeText, histRef, "info")
	if sp.queueNotifyWithOriginLocked("event", noticeText, "info", nil, false, false) {
		n := &sp.notifyBuf[len(sp.notifyBuf)-1]
		n.entryID = e.ID
		n.suppressMention = true
	}
	sp.pinEntryChannelLocked(e, sp.resolveTriggersIMChannelLocked(blocked))
	instant, broadcast := sp.instantEventLocked(e)
	queuedInstant := instant && sp.reserveInstantNoticeLocked(e.ID)
	seenURL := sp.seenURL
	eCopy := *e
	eCopy.suppressFeishuMention = true
	eCopy.instantBroadcast = broadcast
	mgr := sp.integrations
	sp.mu.Unlock()

	if err := sp.writeRouterFiles(); err != nil {
		log.Printf("router fallback writeRouterFiles: %v", err)
	}
	if err := sp.RestartRouter(ctx); err != nil {
		log.Printf("router fallback restart: %v", err)
	}
	if instant {
		link := sp.resolveJumpLink(seenURL, "")
		go sp.sendInstantReply(&eCopy, link, queuedInstant)
	}
	if mgr != nil && len(superseded) > 0 {
		for _, sid := range superseded {
			sid := sid
			go mgr.SyncResolved(context.Background(), sid, "已自动切至备用 "+toLabel, "")
		}
	}
}

func (sp *Super) postQuotaSwitchRecoveryCard(
	ctx context.Context,
	curKind, curModel, curKey, primaryKind, primaryModel string,
	wasFallbackActive bool,
	rawErr string,
	reset quotaResetHint,
	prevFB *routerFallbackState,
	exhaustedSet map[string]bool,
	blocked []string,
	now time.Time,
) {
	switchOpts := sp.buildQuotaSwitchOptions(ctx, curKind, curModel, exhaustedSet, rawErr)
	optLabels := make([]string, len(switchOpts))
	for i, o := range switchOpts {
		optLabels[i] = o.Label
	}

	curLabel := sp.formatRouterTargetLabel(curKind, curModel)
	resetPart := formatResetPhraseZh(reset)

	var text string
	switch {
	case wasFallbackActive && len(switchOpts) > 0:
		text = fmt.Sprintf("备用模型（%s）额度也已满%s，已停止自动切换。点下方按钮换一个模型并继续处理刚才的消息：", curLabel, resetPart)
	case wasFallbackActive:
		text = fmt.Sprintf("备用模型（%s）额度也已满%s，已停止自动切换；本机暂未检测到其他可用模型，请等待重置或在 自动化 → 设置 中更换引擎。", curLabel, resetPart)
	case len(switchOpts) > 0:
		text = fmt.Sprintf("当前模型（%s）额度已满%s，已跳过重试以免空等。点下方按钮直接切换并继续处理刚才的消息：", curLabel, resetPart)
	default:
		text = fmt.Sprintf("当前模型（%s）额度已满%s，已跳过重试；本机暂未检测到其他可用模型，请等待重置或在 自动化 → 设置 中更换引擎。", curLabel, resetPart)
	}

	nextFB := prevFB.clone()
	if nextFB == nil {
		nextFB = &routerFallbackState{}
	}
	nextFB.markExhausted(curKey)
	if wasFallbackActive {
		nextFB.AutoSwitchUsed = true
	}

	sp.mu.Lock()
	sp.setRouterFallbackLocked(nextFB)
	sp.recordBlockedTriggersLocked(blocked)
	sp.markMissedChatTriggersLocked(blocked, time.Time{}, cloneDeliverAfter(sp.routerTurnDeliverAfter), "quota", now)
	sp.settleRunningTimerTriggersLocked(blocked, timerRunStatusFailed, firstLine(rawErr), now)
	sp.routerTurnTriggers = nil
	sp.routerTurnDeliverAfter = nil
	sp.clearActiveTurnCheckpointLocked()
	sp.routerErr = classifyRouterError(curKind, rawErr, 0)

	// Avoid flooding if an identical unresolved recovery card was just posted
	// for the exact same exhausted target with the exact same options.
	var reuseID string
	for i := len(sp.st.Entries) - 1; i >= 0 && i >= len(sp.st.Entries)-6; i-- {
		prev := sp.st.Entries[i]
		if prev == nil || prev.Role != "calico" || prev.Tone != "quota-switch" {
			continue
		}
		if prev.Pick != nil || sp.st.Dismissed[prev.ID] {
			continue
		}
		if prev.Text == text && slices.Equal(prev.Options, optLabels) && now.Sub(prev.At) < 2*time.Minute {
			reuseID = prev.ID
			break
		}
	}
	if reuseID != "" {
		sp.mu.Unlock()
		sp.flush()
		return
	}

	var superseded []string
	var e *Entry
	if len(switchOpts) > 0 {
		e = sp.addEntryReplyLocked("calico", mainThread, text, routerName, "quota-switch", nil, optLabels, false)
		e.SwitchOptions = switchOpts
		superseded = sp.supersedeOpenSwitchCardsLocked(e.ID, now)
	} else {
		e = sp.addEntryLocked("event", mainThread, text, routerName, "error")
	}
	sp.pinEntryChannelLocked(e, sp.resolveTriggersIMChannelLocked(blocked))

	instant, broadcast := sp.instantEventLocked(e)
	queuedInstant := instant && sp.reserveInstantNoticeLocked(e.ID)
	seenURL := sp.seenURL
	eCopy := *e
	eCopy.Options = slices.Clone(e.Options)
	eCopy.SwitchOptions = slices.Clone(e.SwitchOptions)
	eCopy.instantBroadcast = broadcast
	mgr := sp.integrations
	sp.mu.Unlock()

	if instant {
		link := sp.resolveJumpLink(seenURL, "")
		go sp.sendInstantReply(&eCopy, link, queuedInstant)
	}
	if mgr != nil && len(superseded) > 0 {
		for _, sid := range superseded {
			sid := sid
			go mgr.SyncResolved(context.Background(), sid, "已被更新的切换选项顶替", "")
		}
	}
	_ = primaryKind
	_ = primaryModel
}

// supersedeOpenSwitchCardsLocked marks older unresolved quota-switch cards as
// superseded by newEntryID so the chat stays tidy. Caller holds sp.mu.
func (sp *Super) supersedeOpenSwitchCardsLocked(newEntryID string, now time.Time) []string {
	var ids []string
	for _, prev := range sp.st.Entries {
		if prev == nil || prev.ID == newEntryID || prev.Role != "calico" || len(prev.SwitchOptions) == 0 {
			continue
		}
		if prev.Pick != nil && prev.Pick.State != PickStateReceded {
			continue
		}
		if sp.st.Dismissed[prev.ID] {
			continue
		}
		prev.Pick = &DecisionPick{State: PickStateSuperseded, By: newEntryID, At: now}
		sp.untrackPendingLocked(prev.ID)
		sp.persistEntryMutationLocked(prev)
		ids = append(ids, prev.ID)
	}
	if len(ids) > 0 {
		sp.changedLocked()
	}
	return ids
}

// resolveOpenSwitchCardsLocked collapses any open quota-switch cards when the
// user resolves the outage (via topbar, settings, auto-fallback, or recovery).
// Caller holds sp.mu.
func (sp *Super) resolveOpenSwitchCardsLocked(summary string, now time.Time) []string {
	var ids []string
	for _, prev := range sp.st.Entries {
		if prev == nil || prev.Role != "calico" || len(prev.SwitchOptions) == 0 {
			continue
		}
		if prev.Pick != nil && prev.Pick.State != PickStateReceded {
			continue
		}
		if sp.st.Dismissed[prev.ID] {
			continue
		}
		prev.Pick = &DecisionPick{State: "picked", Text: summary, At: now}
		sp.untrackPendingLocked(prev.ID)
		sp.persistEntryMutationLocked(prev)
		ids = append(ids, prev.ID)
	}
	if len(ids) > 0 {
		sp.changedLocked()
	}
	return ids
}

// ApplyQuotaSwitchRecovery executes one-click recovery from a quota-switch
// entry (invoked by POST /api/super/router/recover, Feishu card callback
// pick_opt, or legacy pick). It switches the router to the chosen option,
// re-queues any blocked turn triggers, marks the card resolved, and restarts
// the router immediately.
func (sp *Super) ApplyQuotaSwitchRecovery(ctx context.Context, entryID string, optIdx int) (*RouterSwitchOption, int, error) {
	if sp == nil {
		return nil, 0, errors.New("super not initialized")
	}
	entryID = strings.TrimSpace(entryID)
	if entryID == "" {
		return nil, 0, errors.New("entry_id is required")
	}

	sp.mu.Lock()
	entry := sp.findEntryLocked(entryID)
	if entry == nil || len(entry.SwitchOptions) == 0 {
		sp.mu.Unlock()
		return nil, 0, errors.New("quota switch options not found")
	}
	if optIdx < 0 || optIdx >= len(entry.SwitchOptions) {
		sp.mu.Unlock()
		return nil, 0, errors.New("invalid switch option index")
	}
	opt := entry.SwitchOptions[optIdx]
	alreadyResolved := entry.Pick != nil && entry.Pick.State != PickStateReceded
	sp.mu.Unlock()

	if alreadyResolved {
		return &opt, 0, nil
	}

	webKind := normalizeRouterWebKind(opt.Kind)
	if sp.s != nil {
		_, rwk, installed := sp.s.isRouterEngineInstalled(webKind)
		if !installed {
			return nil, 0, fmt.Errorf("engine %s is not installed on this machine", webKind)
		}
		webKind = rwk
	}

	now := sp.now()
	histRef := sp.archiveRouterSessionBeforeSwitch(ctx, "Calico · 切换模型前的会话（"+now.Format("01-02 15:04")+"）")
	_ = histRef

	sp.mu.Lock()
	// Re-check idempotency under lock against concurrent double-clicks.
	entry = sp.findEntryLocked(entryID)
	if entry == nil || len(entry.SwitchOptions) == 0 || optIdx >= len(entry.SwitchOptions) {
		sp.mu.Unlock()
		return nil, 0, errors.New("quota switch options not found")
	}
	if entry.Pick != nil && entry.Pick.State != PickStateReceded {
		sp.mu.Unlock()
		return &opt, 0, nil
	}

	prev := sp.st.Settings
	ns := prev
	ns.RouterKind = webKind
	model := strings.TrimSpace(opt.Model)
	if !modelNameRe.MatchString(model) {
		model = ""
	}
	effort := strings.TrimSpace(opt.Effort)
	if !modelNameRe.MatchString(effort) {
		effort = ""
	}
	ns.RouterModel = model
	if effort == "" {
		ns.RouterEffort = fallbackRouterEffort(webKind, model, prev.RouterEffort)
	} else {
		ns.RouterEffort = effectiveEffort(webKind, model, effort)
	}
	sp.st.Settings = ns
	sp.clearRouterFallbackLocked()
	sp.clearRouterErrLocked()
	sp.routerRetries = 0
	sp.cancelRouterRetryLocked()

	entry.Pick = &DecisionPick{State: "picked", Text: opt.Label, At: now}
	sp.untrackPendingLocked(entry.ID)
	sp.persistEntryMutationLocked(entry)
	otherResolved := sp.resolveOpenSwitchCardsLocked(opt.Label, now)
	allResolved := append([]string{entry.ID}, otherResolved...)

	blocked := slices.Clone(sp.routerBlockedTriggersLocked())
	if len(sp.routerTurnTriggers) > 0 {
		blocked = append(blocked, sp.routerTurnTriggers...)
	}
	requeued := sp.requeueTriggersForRouterLocked(blocked)
	sp.clearBlockedTriggersLocked()
	sp.changedLocked()
	mgr := sp.integrations
	sp.mu.Unlock()

	if err := sp.writeRouterFiles(); err != nil {
		log.Printf("quota recovery writeRouterFiles: %v", err)
	}
	if err := sp.RestartRouter(ctx); err != nil {
		log.Printf("quota recovery restart: %v", err)
	}
	if mgr != nil {
		summary := "已切换：" + opt.Label
		for _, rid := range allResolved {
			rid := rid
			go mgr.SyncResolved(context.Background(), rid, summary, "")
		}
	}
	opt.Kind = webKind
	opt.Model = model
	opt.Effort = ns.RouterEffort
	return &opt, requeued, nil
}

// RestorePrimaryRouter clears any active temporary fallback override and
// switches the router back to the user's persisted primary engine & model.
func (sp *Super) RestorePrimaryRouter(ctx context.Context) (kind, model string, mode string, err error) {
	if sp == nil {
		return "", "", "", errors.New("super not initialized")
	}
	sp.mu.Lock()
	primaryKind := normalizeRouterWebKind(sp.st.Settings.RouterKind)
	primaryModel := strings.TrimSpace(sp.st.Settings.RouterModel)
	fb := sp.routerFallbackLocked()
	wasActive := fb != nil && fb.Active
	sp.mu.Unlock()

	if sp.s != nil {
		_, rwk, installed := sp.s.isRouterEngineInstalled(primaryKind)
		if !installed {
			return "", "", "", fmt.Errorf("primary engine %s is not installed on this machine", primaryKind)
		}
		primaryKind = rwk
	}

	if !wasActive {
		return primaryKind, primaryModel, "noop", nil
	}

	preflightErr := sp.handoverPreflight(ctx)
	switch {
	case errors.Is(preflightErr, ErrHandoverInProgress),
		errors.Is(preflightErr, ErrHandoverRouterBusy),
		errors.Is(preflightErr, ErrHandoverHubUpdating):
		return "", "", "", preflightErr
	}

	now := time.Now()
	sp.mu.Lock()
	sp.clearRouterFallbackLocked()
	sp.clearRouterErrLocked()
	sp.routerRetries = 0
	sp.cancelRouterRetryLocked()
	resolved := sp.resolveOpenSwitchCardsLocked("已切回主模型 "+sp.formatRouterTargetLabel(primaryKind, primaryModel), now)
	blocked := slices.Clone(sp.routerBlockedTriggersLocked())
	sp.requeueTriggersForRouterLocked(blocked)
	sp.clearBlockedTriggersLocked()
	sp.changedLocked()
	mgr := sp.integrations
	sp.mu.Unlock()
	sp.flush()

	go func() {
		if err := sp.writeRouterFiles(); err != nil {
			log.Printf("restore primary writeRouterFiles: %v", err)
		}
	}()
	if mgr != nil && len(resolved) > 0 {
		sum := "已切回主模型 " + sp.formatRouterTargetLabel(primaryKind, primaryModel)
		for _, rid := range resolved {
			rid := rid
			go mgr.SyncResolved(context.Background(), rid, sum, "")
		}
	}

	if errors.Is(preflightErr, ErrHandoverRouterDown) {
		if err := sp.RestartRouter(ctx); err != nil {
			log.Printf("restore primary restart: %v", err)
		}
		return primaryKind, primaryModel, "restart", nil
	}
	if _, err := sp.RequestHandover(ctx); err != nil {
		if errors.Is(err, ErrHandoverRouterDown) {
			_ = sp.RestartRouter(ctx)
			return primaryKind, primaryModel, "restart", nil
		}
		return primaryKind, primaryModel, "", err
	}
	return primaryKind, primaryModel, "handover", nil
}

// ------------------------------------------------ one-click candidate ranking

type rankedSwitchCandidate struct {
	opt          RouterSwitchOption
	sameEngine   bool
	baseKey      string
	remainingPct int // -1 = unknown, 0..100 = cached quota remaining
	score        int
	order        int
}

// buildQuotaSwitchOptions builds 2–3 ranked one-click switch choices from the
// local machine's available models and installed router engines:
//  1. Prefer same-engine models from a healthy, distinct quota pool (excluding
//     any exhausted model, same-base thinking variant, or shared exhausted pool).
//  2. Follow with other installed router-capable engines (skipping any already
//     exhausted target/pool, and evaluating multi-pool engines via their default
//     model sub-pool or max valid sub-pool remaining quota).
func (sp *Super) buildQuotaSwitchOptions(ctx context.Context, curKind, curModel string, exhaustedSet map[string]bool, rawErr string) []RouterSwitchOption {
	curKind = normalizeRouterWebKind(curKind)
	curModel = strings.TrimSpace(curModel)
	curCanon := canonicalQuotaPoolKind(curKind)
	now := time.Now()
	if sp != nil {
		now = sp.now()
	}

	var qSnap QuotaSnapshot
	hasQuota := false
	if sp != nil && sp.s != nil && sp.s.quota != nil {
		qSnap, hasQuota = sp.s.quota.CachedSnapshot()
	}

	defaultModelHint := func(canonKind string) string {
		m, _ := sp.cachedDefaultModelForKind(ctx, canonKind)
		if m == "" && canonKind == "agy" {
			return defaultAgyRouterModel
		}
		return m
	}
	exhaustedPools, exhaustedBases := deriveExhaustedQuotaSets(exhaustedSet, qSnap, hasQuota, defaultModelHint, now)

	// 1) Same-engine alternative models.
	sameCands := sp.rankSameEngineCandidates(ctx, curKind, curCanon, curModel, exhaustedSet, exhaustedPools, exhaustedBases, rawErr, qSnap, hasQuota, now)

	// 2) Other installed router engines.
	var otherCands []rankedSwitchCandidate
	if sp != nil && sp.s != nil {
		for idx, eng := range sp.s.installedRouterEngines() {
			ek := normalizeRouterWebKind(eng.Kind)
			if ek == "" || ek == curKind {
				continue
			}
			eCanon := canonicalQuotaPoolKind(ek)
			// Skip if default target for this engine was already exhausted.
			if exhaustedSet[routerTargetKey(ek, "")] {
				continue
			}
			defModel, defLabel := sp.cachedDefaultModelForKind(ctx, ek)
			if defModel != "" && exhaustedSet[routerTargetKey(ek, defModel)] {
				continue
			}
			if defBase := normalizeModelBaseKey(firstNonEmpty(defModel, defLabel)); defBase != "" && exhaustedBases[eCanon+"|"+defBase] {
				continue
			}
			poolKey, pct, _ := resolveModelQuotaPool(qSnap, hasQuota, eCanon, defModel, defLabel, now)
			if poolKey != "" && exhaustedPools[poolKey] {
				continue
			}
			if hasQuota && pct < 0 {
				// Multi-pool engine without a matched default sub-pool: use the
				// maximum valid remaining percentage across its sub-pools so an
				// unrelated 0% sub-pool does not hide an otherwise healthy engine.
				pct = maxActivePoolRemainingPct(qSnap, eCanon, now)
			}
			if pct == 0 {
				continue
			}
			lbl := strings.TrimSpace(eng.Label)
			if lbl == "" {
				lbl = sp.routerEngineDisplayLabel(ek)
			}
			score := 100 - idx*5
			if pct > 0 {
				score += 50 + pct/2
			}
			otherCands = append(otherCands, rankedSwitchCandidate{
				opt: RouterSwitchOption{
					Label: "切到 " + lbl,
					Kind:  ek,
					Model: "",
				},
				sameEngine:   false,
				remainingPct: pct,
				score:        score,
				order:        idx,
			})
		}
	}
	sort.SliceStable(otherCands, func(i, j int) bool {
		if otherCands[i].score != otherCands[j].score {
			return otherCands[i].score > otherCands[j].score
		}
		return otherCands[i].order < otherCands[j].order
	})

	// Assemble 2–3 balanced choices:
	// - Always put the best same-engine option first (if any).
	// - If other installed engines exist, include at least 1–2 of them for true
	//   provider diversity; fill remaining slots up to 3 from same-engine options.
	var picked []RouterSwitchOption
	seenKey := map[string]bool{}
	add := func(opt RouterSwitchOption) bool {
		k := routerTargetKey(opt.Kind, opt.Model)
		if seenKey[k] || exhaustedSet[k] {
			return false
		}
		seenKey[k] = true
		picked = append(picked, opt)
		return len(picked) >= quotaSwitchMaxOptions
	}

	if len(sameCands) > 0 && len(otherCands) > 0 {
		// Slot 1: best same-engine alternative.
		add(sameCands[0].opt)
		// If only 1 other engine exists and ≥2 same-engine options exist, put
		// the 2nd same-engine option before or alongside the other engine.
		if len(otherCands) >= 2 {
			// Best balance: 1 same-engine + 2 other installed engines (or if
			// same-engine #1 has strong remaining quota and #2 does too, still
			// give 1 same-engine + 2 other engines for max resilience).
			for _, oc := range otherCands {
				if add(oc.opt) {
					break
				}
			}
			for _, sc := range sameCands[1:] {
				if len(picked) >= quotaSwitchMaxOptions {
					break
				}
				add(sc.opt)
			}
		} else {
			// 1 other engine: pick up to 2 same-engine + 1 other engine.
			if len(sameCands) > 1 {
				add(sameCands[1].opt)
			}
			add(otherCands[0].opt)
		}
	} else if len(sameCands) > 0 {
		for _, sc := range sameCands {
			if add(sc.opt) {
				break
			}
		}
	} else {
		for _, oc := range otherCands {
			if add(oc.opt) {
				break
			}
		}
	}
	return picked
}

func (sp *Super) rankSameEngineCandidates(
	ctx context.Context,
	curKind, curCanon, curModel string,
	exhaustedSet, exhaustedPools, exhaustedBases map[string]bool,
	rawErr string,
	qSnap QuotaSnapshot,
	hasQuota bool,
	now time.Time,
) []rankedSwitchCandidate {
	info := sp.quickModelsForKind(ctx, curKind)
	errLow := strings.ToLower(rawErr)
	hintGemini := (strings.Contains(errLow, "gemini") && strings.Contains(errLow, "switch to")) || (curCanon == "agy" && strings.Contains(errLow, "third-party"))
	hintClaude := strings.Contains(errLow, "claude") && strings.Contains(errLow, "switch to")

	localPools := map[string]bool{}
	for k, v := range exhaustedPools {
		if v {
			localPools[k] = true
		}
	}
	localBases := map[string]bool{}
	for k, v := range exhaustedBases {
		if v {
			localBases[k] = true
		}
	}
	if curBase := normalizeModelBaseKey(curModel); curBase != "" {
		localBases[curCanon+"|"+curBase] = true
	}
	if curPool, _, _ := resolveModelQuotaPool(qSnap, hasQuota, curCanon, curModel, "", now); curPool != "" {
		localPools[curPool] = true
	}
	if exhaustedSet[routerTargetKey(curKind, "")] && info != nil && strings.TrimSpace(info.Default) != "" {
		if db := normalizeModelBaseKey(info.Default); db != "" {
			localBases[curCanon+"|"+db] = true
		}
		if dp, _, _ := resolveModelQuotaPool(qSnap, hasQuota, curCanon, info.Default, "", now); dp != "" {
			localPools[dp] = true
		}
	}

	var rawOut []rankedSwitchCandidate
	seen := map[string]bool{}
	consider := func(m ModelOpt, idx int) {
		id := strings.TrimSpace(m.ID)
		if id == "" || strings.EqualFold(id, curModel) {
			return
		}
		k := routerTargetKey(curKind, id)
		if seen[k] || exhaustedSet[k] {
			return
		}
		seen[k] = true

		baseKey := normalizeModelBaseKey(firstNonEmpty(id, m.Label))
		if baseKey != "" && localBases[curCanon+"|"+baseKey] {
			return
		}
		poolKey, pct, _ := resolveModelQuotaPool(qSnap, hasQuota, curCanon, id, m.Label, now)
		if poolKey != "" && localPools[poolKey] {
			return
		}
		if pct == 0 {
			return
		}
		score := 100 - idx*2
		if pct > 0 {
			score += 120 + pct
		}
		idLow := strings.ToLower(id + " " + m.Label)
		if hintGemini {
			if strings.Contains(idLow, "gemini") {
				score += 150
			} else if strings.Contains(idLow, "claude") || strings.Contains(idLow, "gpt") || strings.Contains(idLow, "opus") || strings.Contains(idLow, "sonnet") {
				score -= 80
			}
		}
		if hintClaude && strings.Contains(idLow, "claude") {
			score += 100
		}
		if info != nil && info.Default != "" && strings.EqualFold(id, info.Default) {
			score += 60
		}
		if curCanon == "agy" && strings.EqualFold(id, defaultAgyRouterModel) {
			score += 45
		}
		if curCanon == "claude" && (strings.Contains(idLow, "sonnet") || strings.Contains(idLow, "haiku")) {
			score += 35
		}
		if strings.Contains(idLow, "flash") || strings.Contains(idLow, "medium") || strings.Contains(idLow, "mini") {
			score += 15
		}
		disp := strings.TrimSpace(m.Label)
		if disp == "" {
			disp = id
		}
		rawOut = append(rawOut, rankedSwitchCandidate{
			opt: RouterSwitchOption{
				Label: "切到 " + disp,
				Kind:  curKind,
				Model: id,
			},
			sameEngine:   true,
			baseKey:      baseKey,
			remainingPct: pct,
			score:        score,
			order:        idx,
		})
	}

	if info != nil {
		for i, m := range info.Models {
			consider(m, i)
		}
		if info.Default != "" {
			consider(ModelOpt{ID: info.Default}, len(info.Models))
		}
	}

	// Sort before deduplicating by baseModel so the highest-ranked representative
	// (e.g. default/medium over high/xhigh) is always kept for each base model.
	sort.SliceStable(rawOut, func(i, j int) bool {
		if rawOut[i].score != rawOut[j].score {
			return rawOut[i].score > rawOut[j].score
		}
		return rawOut[i].order < rawOut[j].order
	})
	out := make([]rankedSwitchCandidate, 0, len(rawOut))
	seenBase := map[string]bool{}
	for _, cand := range rawOut {
		if cand.baseKey != "" {
			if seenBase[cand.baseKey] {
				continue
			}
			seenBase[cand.baseKey] = true
		}
		out = append(out, cand)
	}

	// If the router was pinned to a non-default model and the catalog yielded no
	// alternative, only offer switching to the engine's default model ("") when
	// that default model does not share an exhausted pool/base and is not 0%.
	if len(out) == 0 && curModel != "" && !exhaustedSet[routerTargetKey(curKind, "")] {
		defModel := ""
		defLabel := ""
		if info != nil && strings.TrimSpace(info.Default) != "" {
			defModel = strings.TrimSpace(info.Default)
			for _, m := range info.Models {
				if strings.EqualFold(strings.TrimSpace(m.ID), defModel) {
					defLabel = m.Label
					break
				}
			}
		} else if curCanon == "agy" {
			defModel = defaultAgyRouterModel
		}
		defBase := normalizeModelBaseKey(firstNonEmpty(defModel, defLabel))
		defPool, defPct, _ := resolveModelQuotaPool(qSnap, hasQuota, curCanon, defModel, defLabel, now)
		defExhausted := (defModel != "" && (strings.EqualFold(defModel, curModel) || exhaustedSet[routerTargetKey(curKind, defModel)])) ||
			(defBase != "" && localBases[curCanon+"|"+defBase]) ||
			(defPool != "" && localPools[defPool]) ||
			defPct == 0
		if !defExhausted {
			eng := sp.routerEngineDisplayLabel(curKind)
			out = append(out, rankedSwitchCandidate{
				opt: RouterSwitchOption{
					Label: "切到 " + eng + " 默认模型",
					Kind:  curKind,
					Model: "",
				},
				sameEngine:   true,
				baseKey:      defBase,
				remainingPct: defPct,
				score:        50,
				order:        0,
			})
		}
	}

	return out
}

func (sp *Super) cachedDefaultModelForKind(ctx context.Context, webKind string) (modelID, modelLabel string) {
	wk := normalizeRouterWebKind(webKind)
	canon := kinds[wk]
	var plugin *AgentPluginSpec
	if canon == "" {
		if sp != nil && sp.s != nil {
			plugin = sp.s.localStandalonePlugin(wk)
		}
		if plugin != nil {
			canon = plugin.ID
		} else {
			canon = wk
		}
	}
	var info *ModelInfo
	if sp != nil && sp.quotaModelProbe != nil {
		info = sp.quotaModelProbe(ctx, canon)
	} else if canon != "" {
		cacheKey := canon
		if plugin != nil {
			cacheKey = "plugin:" + plugin.fingerprint()
		}
		modelCache.Lock()
		info = modelCache.m[cacheKey].info
		modelCache.Unlock()
	}
	if info == nil {
		return "", ""
	}
	def := strings.TrimSpace(info.Default)
	if def == "" {
		return "", ""
	}
	for _, m := range info.Models {
		if strings.EqualFold(strings.TrimSpace(m.ID), def) {
			return def, strings.TrimSpace(m.Label)
		}
	}
	return def, ""
}

func (sp *Super) quickModelsForKind(ctx context.Context, webKind string) *ModelInfo {
	wk := normalizeRouterWebKind(webKind)
	canon := kinds[wk]
	var plugin *AgentPluginSpec
	if canon == "" {
		if sp != nil && sp.s != nil {
			plugin = sp.s.localStandalonePlugin(wk)
		}
		if plugin != nil {
			canon = plugin.ID
		} else {
			canon = wk
		}
	}
	if sp != nil && sp.quotaModelProbe != nil {
		return sp.quotaModelProbe(ctx, canon)
	}
	if sp == nil || sp.s == nil || canon == "" {
		return nil
	}
	cacheKey := canon
	if plugin != nil {
		cacheKey = "plugin:" + plugin.fingerprint()
	}
	modelCache.Lock()
	mk := modelCache.m[cacheKey]
	modelCache.Unlock()
	if mk.info != nil && len(mk.info.Models) > 0 {
		return mk.info
	}
	pctx, cancel := context.WithTimeout(ctx, quotaModelProbeTimeout)
	defer cancel()
	info := sp.s.probeModels(pctx, canon, plugin)
	if info != nil && len(info.Models) > 0 {
		modelCache.Lock()
		modelCache.m[cacheKey] = modelMark{at: time.Now(), info: info}
		modelCache.Unlock()
	}
	return info
}

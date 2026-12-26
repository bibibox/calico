package calico

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// Official Built-in Routine Scheduling, Pure-Go Zero-Token Gates & Prompts.
// Registry metadata, settings normalization, migration, and run persistence live
// in timer_runs.go under the unified Timer model.

type routineSignal struct {
	Fired        bool
	Summary      []string
	StandingKeys []string
}

// BuiltinRoutineRunResult describes the outcome of a manual built-in routine run.
type BuiltinRoutineRunResult struct {
	OK        bool     `json:"ok"`
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Status    string   `json:"status"`
	Skipped   bool     `json:"skipped,omitempty"`
	Forced    bool     `json:"forced,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	TriggerID string   `json:"trigger_id,omitempty"`
	Signals   []string `json:"signals,omitempty"`
}

func resolveBuiltinRoutineKind(raw string) (string, bool) {
	id := strings.TrimSpace(raw)
	if kind, ok := strings.CutPrefix(id, builtinTimerIDPrefix); ok {
		id = kind
	} else if kind, ok := strings.CutPrefix(id, "routine:"); ok {
		id = kind
	}
	def := builtinTimerByKind(id)
	if def == nil || !def.IsRoutine {
		return "", false
	}
	return def.Kind, true
}

func routineDueAt(kind string, cfg *RoutineConfig, now time.Time) bool {
	if cfg == nil || !cfg.Enabled {
		return false
	}
	switch kind {
	case routineMorningBrief, routineStaleFollow:
	case routineWeeklyReview:
		if wd, ok := weekdayNames[normalizeRoutineDay(cfg.Day, defaultWeeklyReviewDay)]; !ok || now.Weekday() != wd {
			return false
		}
	default:
		return false
	}
	h, m, ok := parseRoutineClock(cfg.At)
	if !ok {
		return false
	}
	sched := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
	return !now.Before(sched) && now.Before(sched.Add(routineCatchupWindow))
}

func proactiveInWindow(cfg *RoutineConfig, now time.Time) bool {
	start, end, ok := proactiveWindowBounds(cfg, now)
	return ok && !now.Before(start) && !now.After(end)
}

func proactiveDueAt(cfg *RoutineConfig, prev routineState, now time.Time) bool {
	if !proactiveInWindow(cfg, now) || prev.At.IsZero() {
		return false
	}
	interval := time.Duration(normalizeProactiveInterval(cfg.IntervalHours)) * time.Hour
	return !now.Before(prev.At) && now.Sub(prev.At) >= interval
}

func routineTriggeredRun(trig *Trigger, now time.Time) *TimerRun {
	if trig == nil {
		return nil
	}
	run := TimerRun{TriggerID: trig.ID, FiredAt: now, Status: timerRunStatusRunning}
	if trig.Status == "ignored" {
		end := now
		run.EndedAt, run.Status = &end, timerRunStatusSilent
	}
	return &run
}

func skippedTimerRun(now time.Time) *TimerRun {
	end := now
	return &TimerRun{FiredAt: now, EndedAt: &end, Status: timerRunStatusSkipped}
}

func (sp *Super) recordRoutineEval(kind, today, outcome string, now time.Time, run *TimerRun, setTriggered bool, standingKeys []string, updateStanding bool) {
	sp.mu.Lock()
	sp.recordBuiltinEvalLocked(kind, today, outcome, now, run, setTriggered, standingKeys, updateStanding)
	sp.mu.Unlock()
	sp.flush()
}

// checkRoutines runs on every Super tick: fast no-op unless an enabled built-in
// routine enters its local-time window and has not yet been evaluated.
func (sp *Super) checkRoutines(ctx context.Context, live map[string]liveAgent, queued bool) {
	sp.checkRoutinesAt(ctx, sp.now(), live, queued)
}

func (sp *Super) checkRoutinesAt(_ context.Context, now time.Time, _ map[string]liveAgent, _ bool) {
	sp.mu.Lock()
	if sp.workerRecoveryBlocked || sp.dream != nil || sp.handover != nil || sp.isHubUpdatingLocked() || sp.st.Settings.Paused {
		sp.mu.Unlock()
		return
	}
	morningCfg, weeklyCfg, staleCfg, proactiveCfg := sp.st.Settings.effectiveRoutines()
	sp.mu.Unlock()

	today := now.Format("2006-01-02")
	evalDaily := func(kind string, prev routineState) routineSignal {
		switch kind {
		case routineMorningBrief:
			var prevTriggered time.Time
			if prev.Outcome == "triggered" {
				prevTriggered = prev.At
			}
			return sp.evalMorningBriefGate(now, prevTriggered)
		case routineWeeklyReview:
			return sp.evalWeeklyReviewGate(now)
		case routineStaleFollow:
			return sp.evalStaleFollowGate(now)
		}
		return routineSignal{}
	}

	// Merge morning_brief + weekly_review into one combined trigger when both
	// share the same clock on the same day and both pure-Go gates fire.
	mergedHandled := false
	if routineDueAt(routineMorningBrief, morningCfg, now) && routineDueAt(routineWeeklyReview, weeklyCfg, now) && morningCfg.At == weeklyCfg.At {
		mPrev, wPrev := sp.loadRoutineState(routineMorningBrief), sp.loadRoutineState(routineWeeklyReview)
		if mPrev.Date != today && wPrev.Date != today {
			mergedHandled = true
			mSig, wSig := evalDaily(routineMorningBrief, mPrev), evalDaily(routineWeeklyReview, wPrev)
			switch {
			case mSig.Fired && wSig.Fired:
				prompt := buildCombinedMorningWeeklyPrompt(sp.cliBin(), now, mSig.Summary, wSig.Summary)
				sp.mu.Lock()
				already := sp.ensureBuiltinTimerLocked(routineMorningBrief).LastDate == today ||
					sp.ensureBuiltinTimerLocked(routineWeeklyReview).LastDate == today
				if !already {
					trig := sp.ingestLocked("system", mainThread, "routine:"+routineMorningWeekly, prompt, "routine:"+routineMorningWeekly+":"+today, "", "routine:"+routineMorningWeekly)
					run := routineTriggeredRun(trig, now)
					sp.recordBuiltinEvalLocked(routineMorningBrief, today, "triggered", now, run, false, nil, false)
					sp.recordBuiltinEvalLocked(routineWeeklyReview, today, "triggered", now, run, false, nil, false)
				}
				sp.mu.Unlock()
				if !already {
					sp.flush()
				}
			case mSig.Fired:
				sp.recordRoutineEval(routineWeeklyReview, today, "skipped", now, skippedTimerRun(now), false, nil, false)
				sp.fireSingleRoutine(routineMorningBrief, today, now, mSig.Summary, nil, false)
			case wSig.Fired:
				sp.recordRoutineEval(routineMorningBrief, today, "skipped", now, skippedTimerRun(now), false, nil, false)
				sp.fireSingleRoutine(routineWeeklyReview, today, now, wSig.Summary, nil, false)
			default:
				sp.recordRoutineEval(routineMorningBrief, today, "skipped", now, skippedTimerRun(now), false, nil, false)
				sp.recordRoutineEval(routineWeeklyReview, today, "skipped", now, skippedTimerRun(now), false, nil, false)
			}
		}
	}

	for _, it := range []struct {
		kind string
		cfg  *RoutineConfig
	}{
		{routineMorningBrief, morningCfg},
		{routineWeeklyReview, weeklyCfg},
		{routineStaleFollow, staleCfg},
	} {
		if (mergedHandled && it.kind != routineStaleFollow) || !routineDueAt(it.kind, it.cfg, now) {
			continue
		}
		prev := sp.loadRoutineState(it.kind)
		if prev.Date == today {
			continue
		}
		sig := evalDaily(it.kind, prev)
		if it.kind == routineStaleFollow {
			if !sig.Fired || !hasUnseenStandingKey(sig.StandingKeys, prev.StandingKeys) {
				nextStanding := intersectStandingKeys(prev.StandingKeys, sig.StandingKeys)
				sp.recordRoutineEval(it.kind, today, "skipped", now, skippedTimerRun(now), false, nextStanding, true)
			} else {
				sp.fireSingleRoutine(it.kind, today, now, sig.Summary, sig.StandingKeys, true)
			}
			continue
		}
		if !sig.Fired {
			sp.recordRoutineEval(it.kind, today, "skipped", now, skippedTimerRun(now), false, nil, false)
		} else {
			sp.fireSingleRoutine(it.kind, today, now, sig.Summary, nil, false)
		}
	}

	if proactiveInWindow(proactiveCfg, now) {
		prev := sp.loadRoutineState(routineProactiveCheckin)
		if prev.At.IsZero() {
			// Anchor cooldown baseline on first in-window observation so newly
			// enabled proactive check-ins wait one full interval before firing.
			sp.recordRoutineEval(routineProactiveCheckin, today, "baseline", now, nil, false, prev.StandingKeys, true)
		} else if proactiveDueAt(proactiveCfg, prev, now) {
			if sig, nextStanding := sp.evalProactiveCheckinGate(now, proactiveCfg, prev); !sig.Fired {
				sp.recordRoutineEval(routineProactiveCheckin, today, "skipped", now, skippedTimerRun(now), false, nextStanding, true)
			} else {
				sp.fireProactiveRoutine(today, now, proactiveCfg, sig.Summary, nextStanding)
			}
		}
	}

	sp.checkDreamSkillsAt(now, morningCfg)
}

func (sp *Super) enqueueRoutineTriggerLocked(kind, prompt, dedupKey string, now time.Time) (*Trigger, *TimerRun) {
	trig := sp.ingestLocked("system", mainThread, "routine:"+kind, prompt, dedupKey, "", "routine:"+kind)
	return trig, routineTriggeredRun(trig, now)
}

func (sp *Super) fireSingleRoutine(kind, today string, now time.Time, signals, standingKeys []string, updateStanding bool) {
	prompt := buildRoutinePrompt(sp.cliBin(), kind, now, signals)
	sp.mu.Lock()
	if sp.ensureBuiltinTimerLocked(kind).LastDate == today {
		sp.mu.Unlock()
		return
	}
	_, run := sp.enqueueRoutineTriggerLocked(kind, prompt, "routine:"+kind+":"+today, now)
	sp.recordBuiltinEvalLocked(kind, today, "triggered", now, run, false, standingKeys, updateStanding)
	sp.mu.Unlock()
	sp.flush()
}

func (sp *Super) fireProactiveRoutine(today string, now time.Time, cfg *RoutineConfig, signals, standingKeys []string) {
	prompt := buildProactiveCheckinPrompt(sp.cliBin(), now, cfg.Prompt, signals)
	sp.mu.Lock()
	if !proactiveDueAt(cfg, builtinTimerToRoutineState(sp.st.BuiltinTimers[routineProactiveCheckin]), now) {
		sp.mu.Unlock()
		return
	}
	key := "routine:" + routineProactiveCheckin + ":" + now.Format("2006-01-02T15:04")
	_, run := sp.enqueueRoutineTriggerLocked(routineProactiveCheckin, prompt, key, now)
	sp.recordBuiltinEvalLocked(routineProactiveCheckin, today, "triggered", now, run, true, standingKeys, true)
	sp.mu.Unlock()
	sp.flush()
}

// RunBuiltinRoutine manually evaluates and fires an official built-in routine
// immediately, bypassing schedule windows, same-day dedup, and standingKeys
// suppression while leaving today's scheduled state intact.
func (sp *Super) RunBuiltinRoutine(kind string, force bool) (BuiltinRoutineRunResult, error) {
	return sp.runBuiltinRoutineAt(kind, sp.now(), force)
}

func (sp *Super) runBuiltinRoutineAt(kind string, now time.Time, force bool) (BuiltinRoutineRunResult, error) {
	resolved, ok := resolveBuiltinRoutineKind(kind)
	if !ok {
		return BuiltinRoutineRunResult{}, fmt.Errorf("unsupported built-in routine %q", kind)
	}
	var (
		sig          routineSignal
		proactiveCfg *RoutineConfig
	)
	switch resolved {
	case routineMorningBrief:
		prev := sp.loadRoutineState(routineMorningBrief)
		var prevTriggered time.Time
		if prev.Outcome == "triggered" {
			prevTriggered = prev.At
		}
		sig = sp.evalMorningBriefGate(now, prevTriggered)
	case routineWeeklyReview:
		sig = sp.evalWeeklyReviewGate(now)
	case routineStaleFollow:
		sig = sp.evalStaleFollowGate(now)
	case routineProactiveCheckin:
		sp.mu.Lock()
		proactiveCfg = sp.st.Settings.effectiveRoutine(routineProactiveCheckin)
		sp.mu.Unlock()
		sig, _ = sp.evalProactiveCheckinGate(now, proactiveCfg, routineState{})
	}
	if !sig.Fired && !force {
		return BuiltinRoutineRunResult{
			OK:      true,
			ID:      builtinTimerID(resolved),
			Kind:    resolved,
			Status:  timerRunStatusSkipped,
			Skipped: true,
			Reason:  "no_signals",
		}, nil
	}
	var prompt string
	if resolved == routineProactiveCheckin {
		var custom string
		if proactiveCfg != nil {
			custom = proactiveCfg.Prompt
		}
		prompt = buildProactiveCheckinPrompt(sp.cliBin(), now, custom, sig.Summary)
	} else {
		prompt = buildRoutinePrompt(sp.cliBin(), resolved, now, sig.Summary)
	}
	sp.mu.Lock()
	trig, run := sp.enqueueRoutineTriggerLocked(resolved, prompt, "", now)
	sp.recordBuiltinManualRunLocked(resolved, run)
	sp.mu.Unlock()
	sp.flush()

	res := BuiltinRoutineRunResult{
		OK:      true,
		ID:      builtinTimerID(resolved),
		Kind:    resolved,
		Status:  "triggered",
		Forced:  force,
		Signals: sig.Summary,
	}
	if trig != nil {
		res.TriggerID = trig.ID
	}
	return res, nil
}

// ---------------------------------------------------------------- pure-Go zero-token gates

type datedFile struct {
	Name string
	Mod  time.Time
}

func listNonEmptyMarkdown(dir string) []datedFile {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []datedFile
	for _, de := range entries {
		name := de.Name()
		if de.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".md") {
			continue
		}
		if fi, err := de.Info(); err == nil && fi.Size() > 0 {
			if b, err := os.ReadFile(filepath.Join(dir, name)); err == nil && strings.TrimSpace(string(b)) != "" {
				out = append(out, datedFile{Name: name, Mod: fi.ModTime()})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func listOpenTaskMarkdown(dir string) []datedFile {
	return slices.DeleteFunc(listNonEmptyMarkdown(dir), func(f datedFile) bool { return isTasksIndexName(f.Name) })
}

func datedFileNames(files []datedFile) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Name
	}
	return out
}

func filterRecentDoneFiles(files []datedFile, cutoff time.Time, strictAfter bool) []datedFile {
	var out []datedFile
	for _, f := range files {
		if (strictAfter && f.Mod.After(cutoff)) || (!strictAfter && !f.Mod.Before(cutoff)) {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mod.After(out[j].Mod) })
	return out
}

func filterStaleOpenFiles(files []datedFile, cutoff time.Time) []datedFile {
	var out []datedFile
	for _, f := range files {
		if !f.Mod.After(cutoff) {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mod.Before(out[j].Mod) })
	return out
}

func formatStaleFileParts(files []datedFile, now time.Time) []string {
	parts := make([]string, len(files))
	for i, f := range files {
		parts[i] = fmt.Sprintf("%s（%s未更新）", f.Name, formatAgeZH(now.Sub(f.Mod)))
	}
	return parts
}

type windowActivity struct {
	workerNotes    []string
	userMsgs       int
	calicoMsgs     int
	workerEvents   int
	workerTriggers int
	collabTriggers int
}

func (sp *Super) collectWindowActivityLocked(since, prevTriggeredAt time.Time, includeActiveWorkers, strictAfter bool) windowActivity {
	inWindow := func(t time.Time) bool {
		if t.IsZero() {
			return false
		}
		if strictAfter {
			return t.After(since)
		}
		return !t.Before(since)
	}
	var act windowActivity
	names := make([]string, 0, len(sp.st.Workers))
	for name := range sp.st.Workers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if w := sp.st.Workers[name]; w != nil && ((includeActiveWorkers && !w.Ended) || inWindow(w.CreatedAt) || inWindow(w.ReportAt)) {
			lbl := w.Name
			if w.Label != "" {
				lbl = fmt.Sprintf("%s(%s)", w.Label, w.Name)
			}
			act.workerNotes = append(act.workerNotes, fmt.Sprintf("%s[%s]", lbl, w.Status))
		}
	}
	sawUserAfterPrev := false
	if !prevTriggeredAt.IsZero() {
		for i := len(sp.st.Entries) - 1; i >= 0 && !sp.st.Entries[i].At.Before(prevTriggeredAt); i-- {
			if sp.st.Entries[i].Role == "user" {
				sawUserAfterPrev = true
				break
			}
		}
	}
	for i := len(sp.st.Entries) - 1; i >= 0; i-- {
		e := sp.st.Entries[i]
		if !inWindow(e.At) {
			break
		}
		if skipsAutoContext(e.Kind) {
			continue
		}
		switch e.Role {
		case "user":
			act.userMsgs++
		case "calico":
			if !sawUserAfterPrev && !prevTriggeredAt.IsZero() && !e.At.Before(prevTriggeredAt) && e.At.Sub(prevTriggeredAt) < 5*time.Minute {
				continue
			}
			act.calicoMsgs++
		case "event":
			if e.Tone == "done" || e.Tone == "error" || e.Tone == "blocked" || e.Tone == "spawn" {
				act.workerEvents++
			}
		}
	}
	for i := len(sp.st.Triggers) - 1; i >= 0; i-- {
		t := sp.st.Triggers[i]
		if !inWindow(t.At) {
			if strictAfter && t.Source == "system" {
				continue
			}
			break
		}
		if t.Source == "worker" {
			act.workerTriggers++
		} else if isProactiveCollabSource(t.Source) {
			act.collabTriggers++
		}
	}
	return act
}

func formatWorkerActivityLine(notesPrefix, eventsPrefix string, act windowActivity) string {
	if len(act.workerNotes) > 0 {
		return notesPrefix + joinClipNames(act.workerNotes, 6)
	}
	if n := max(act.workerEvents, act.workerTriggers); n > 0 {
		return fmt.Sprintf("%s %d 条 worker 完工/汇报/异常事件", eventsPrefix, n)
	}
	return ""
}

func parseDreamJournalTime(name string, fallback time.Time, loc *time.Location) time.Time {
	base := strings.TrimSuffix(name, ".md")
	for _, layout := range []string{"2006-01-02-1504", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, base, loc); err == nil {
			return t
		}
	}
	return fallback
}

func isDreamAttentionLabel(s string) bool {
	k := strings.ToLower(strings.Trim(s, " \t*_`"))
	return k == "attention" || k == "待关注"
}

// dreamAttentionLines extracts up to 3 explicit Attention: / 待关注： items
// (inline line prefix or Attention / 待关注 section/block) from a dream journal.
func dreamAttentionLines(content string) []string {
	var hits []string
	var inFence, inSection, inBlock bool
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence, inBlock = !inFence, false
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(line, "#") {
			inSection, inBlock = isDreamAttentionLabel(strings.Trim(strings.TrimLeft(line, "#"), " \t*_`:：")), false
			continue
		}
		l := strings.TrimSpace(strings.TrimLeft(line, ">-*• "))
		if l == "" || isDreamStatsLine(l) {
			inBlock = inBlock && l != ""
			continue
		}
		if i := strings.IndexAny(l, ":："); i > 0 && isDreamAttentionLabel(l[:i]) {
			if inBlock = strings.Trim(l[i:], " \t:：*_`") == ""; inBlock {
				continue
			}
		} else if !inSection && !inBlock {
			continue
		}
		if hits = append(hits, clip(oneLine(l), 140)); len(hits) >= 3 {
			break
		}
	}
	return hits
}

func (sp *Super) latestDreamAttention(since time.Time, loc *time.Location) (string, []string) {
	dreamsDir := filepath.Join(sp.routerDir(), "dreams")
	entries, err := os.ReadDir(dreamsDir)
	if err != nil {
		return "", nil
	}
	var bestName, bestPath string
	var bestAt time.Time
	for _, de := range entries {
		if de.IsDir() || strings.HasPrefix(de.Name(), ".") || !strings.HasSuffix(de.Name(), ".md") {
			continue
		}
		if fi, err := de.Info(); err == nil && fi.Size() > 0 {
			at := parseDreamJournalTime(de.Name(), fi.ModTime(), loc)
			if bestName == "" || at.After(bestAt) || (at.Equal(bestAt) && de.Name() > bestName) {
				bestName, bestPath, bestAt = de.Name(), filepath.Join(dreamsDir, de.Name()), at
			}
		}
	}
	if bestName == "" || bestAt.Before(since) {
		return "", nil
	}
	b, err := os.ReadFile(bestPath)
	if err != nil {
		return "", nil
	}
	if hits := dreamAttentionLines(string(b)); len(hits) > 0 {
		return bestName, hits
	}
	return "", nil
}

func joinClipNames(names []string, limit int) string {
	if len(names) <= limit {
		return strings.Join(names, "、")
	}
	return fmt.Sprintf("%s 等 %d 项", strings.Join(names[:limit], "、"), len(names))
}

func formatAgeZH(d time.Duration) string {
	if d < time.Hour {
		return fmt.Sprintf("%d 分钟", max(1, int(d/time.Minute)))
	}
	if d < 48*time.Hour {
		return fmt.Sprintf("%d 小时", int(d/time.Hour))
	}
	return fmt.Sprintf("%d 天", int(d/(24*time.Hour)))
}

func formatPendingSignalLine(items []PendingItem) string {
	ordered := make([]PendingItem, 0, len(items))
	for _, p := range items {
		if p.ID != "" {
			ordered = append(ordered, p)
		}
	}
	if len(ordered) == 0 {
		return ""
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		ai, aj := ordered[i].At, ordered[j].At
		if !ai.Equal(aj) {
			if ai.IsZero() != aj.IsZero() {
				return !ai.IsZero()
			}
			return ai.Before(aj)
		}
		ni, nj := idNum(ordered[i].ID), idNum(ordered[j].ID)
		if ni != nj {
			return ni < nj
		}
		return ordered[i].ID < ordered[j].ID
	})
	cards := make([]string, 0, len(ordered))
	for _, p := range ordered {
		card := p.ID
		if topic := oneLine(p.Topic); topic != "" {
			card += " [" + topic + "]"
		}
		if summary := clip(oneLine(p.Summary), 64); summary != "" {
			card += " " + summary
		}
		cards = append(cards, card)
	}
	return fmt.Sprintf("当前已有独立待拍板/待确认卡片（%d 项：%s）", len(cards), joinClipNames(cards, 12))
}

func dedupStrings(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}

// evalMorningBriefGate checks near-24h signals purely in Go (0 tokens):
// open/done tasks, 24h worker activity, explicit dream Attention: markers, and
// multi-turn chat depth (>= morningBriefPureChatMinUserMsgs).
func (sp *Super) evalMorningBriefGate(now, prevTriggeredAt time.Time) routineSignal {
	since := now.Add(-24 * time.Hour)
	var summary []string

	if openFiles := listOpenTaskMarkdown(filepath.Join(sp.memDir(), "tasks")); len(openFiles) > 0 {
		summary = append(summary, fmt.Sprintf("未关闭任务（%d 项）：%s", len(openFiles), joinClipNames(datedFileNames(openFiles), 6)))
	}
	if done24h := filterRecentDoneFiles(listNonEmptyMarkdown(filepath.Join(sp.memDir(), "tasks", "done")), since, false); len(done24h) > 0 {
		summary = append(summary, fmt.Sprintf("近 24h 完工归档（%d 项）：%s", len(done24h), joinClipNames(datedFileNames(done24h), 6)))
	}

	sp.mu.Lock()
	act := sp.collectWindowActivityLocked(since, prevTriggeredAt, true, false)
	var todayTimers []string
	ny, nm, nd := now.Date()
	for _, tm := range sortedTimers(sp.st.Timers) {
		if tm == nil || tm.Builtin || !tm.Enabled || tm.NextRun.IsZero() || skipsAutoContext(tm.Kind) {
			continue
		}
		nr := tm.NextRun.In(now.Location())
		if ty, tmMonth, td := nr.Date(); ty == ny && tmMonth == nm && td == nd && !nr.Before(now) {
			todayTimers = append(todayTimers, fmt.Sprintf("%s %s", nr.Format("15:04"), clip(oneLine(tm.Text), 32)))
		}
	}
	sp.mu.Unlock()

	if line := formatWorkerActivityLine("近 24h worker 动态：", "近 24h 有", act); line != "" {
		summary = append(summary, line)
	}
	if dreamName, hits := sp.latestDreamAttention(since, now.Location()); dreamName != "" {
		summary = append(summary, fmt.Sprintf("做梦日志 dreams/%s 记录待关注/异常：%s", dreamName, strings.Join(hits, "；")))
	}
	if (len(summary) > 0 && (act.userMsgs > 0 || act.calicoMsgs > 0)) || (len(summary) == 0 && act.userMsgs >= morningBriefPureChatMinUserMsgs) {
		summary = append(summary, fmt.Sprintf("近 24h 主会话活跃（用户 %d 条、Calico %d 条）", act.userMsgs, act.calicoMsgs))
	}
	if len(summary) == 0 {
		return routineSignal{}
	}
	if line := formatPendingSignalLine(sp.pendingWithin7Days(now)); line != "" {
		summary = append(summary, line)
	}
	if len(todayTimers) > 0 {
		summary = append(summary, fmt.Sprintf("今日待触发定时（%d 项）：%s", len(todayTimers), joinClipNames(todayTimers, 5)))
	}
	return routineSignal{Fired: true, Summary: summary}
}

// evalWeeklyReviewGate checks 7d completed tasks and >=3d stale open tasks purely in Go.
func (sp *Super) evalWeeklyReviewGate(now time.Time) routineSignal {
	var summary []string
	if done := filterRecentDoneFiles(listNonEmptyMarkdown(filepath.Join(sp.memDir(), "tasks", "done")), now.Add(-7*24*time.Hour), false); len(done) > 0 {
		summary = append(summary, fmt.Sprintf("近 7 天完工归档（%d 项）：%s", len(done), joinClipNames(datedFileNames(done), 8)))
	}
	if hanging := filterStaleOpenFiles(listOpenTaskMarkdown(filepath.Join(sp.memDir(), "tasks")), now.Add(-3*24*time.Hour)); len(hanging) > 0 {
		summary = append(summary, fmt.Sprintf("挂起超 3 天任务（%d 项）：%s", len(hanging), joinClipNames(formatStaleFileParts(hanging, now), 6)))
	}
	if len(summary) == 0 {
		return routineSignal{}
	}
	if line := formatPendingSignalLine(sp.pendingWithin7Days(now)); line != "" {
		summary = append(summary, line)
	}
	return routineSignal{Fired: true, Summary: summary}
}

// evalStaleFollowGate checks unclosed 24h..7d pending cards, unclosed silent
// recent named topics (24h..14d without active workers/timers), and >=48h stale
// open tasks purely in Go (zero tokens when empty).
func (sp *Super) evalStaleFollowGate(now time.Time) routineSignal {
	var summary, standingKeys []string

	allTopics, _, _, _ := sp.recallSnapshot(context.Background(), now)

	sp.mu.Lock()
	var closedTopics map[string]string
	if sp.st != nil {
		closedTopics = normalizeClosedTopics(sp.st.ClosedTopics)
	}
	sp.mu.Unlock()

	closedByEntry := map[string]bool{}
	closedByTopic := map[string]bool{}
	openTopics := map[string]bool{}
	for _, g := range allTopics {
		tk := cleanClosedTopicKey(g.Topic)
		if !g.Closed {
			if tk != "" {
				openTopics[tk] = true
			}
			continue
		}
		if tk != "" {
			closedByTopic[tk] = true
		}
		if g.RootID != "" {
			closedByEntry[g.RootID] = true
		}
		for _, id := range g.EntryIDs {
			closedByEntry[id] = true
		}
	}

	rawPending := sp.pendingWithin7Days(now)
	var pending []PendingItem
	seenPendingIDs := map[string]bool{}
	stalePendingTopics := map[string]bool{}
	staleCount := 0
	for _, p := range rawPending {
		tk := cleanClosedTopicKey(p.Topic)
		if closedByEntry[p.ID] || (tk != "" && closedByTopic[tk]) {
			continue
		}
		if tk != "" && !openTopics[tk] {
			if archivedID, ok := closedTopics[tk]; ok && (archivedID == "" || idNum(p.ID) <= idNum(archivedID)) {
				continue
			}
		}
		pending = append(pending, p)
		seenPendingIDs[p.ID] = true
		if now.Sub(p.At) >= 24*time.Hour {
			staleCount++
			if p.ID != "" {
				standingKeys = append(standingKeys, "pending:"+p.ID)
			}
			if tk != "" {
				stalePendingTopics[tk] = true
			}
		}
	}
	if staleCount > 0 {
		summary = append(summary, fmt.Sprintf("超 24h 待拍板/待确认（%d 项）", staleCount))
	}
	sp.mu.Lock()
	_, openTodos := sp.pendingAndTodosLocked(now)
	sp.mu.Unlock()
	staleTodoCount := 0
	remindedTopics := map[string]bool{} // their todo has a reminder of its own
	for _, td := range openTodos {
		if td.RemindAt != nil {
			remindedTopics[cleanClosedTopicKey(td.Topic)] = true
		}
		if td.ID == "" || td.RemindAt != nil || seenPendingIDs[td.ID] {
			continue
		}
		if td.At.IsZero() || now.Sub(td.At) < 72*time.Hour {
			continue
		}
		tk := cleanClosedTopicKey(td.Topic)
		if closedByEntry[td.ID] || (tk != "" && closedByTopic[tk]) {
			continue
		}
		staleTodoCount++
		standingKeys = append(standingKeys, "todo:"+td.ID)
	}
	if staleTodoCount > 0 {
		summary = append(summary, fmt.Sprintf("超 72h 未设提醒待办（%d 项）", staleTodoCount))
	}

	type silentTopicCand struct {
		g   SuperTopicView
		age time.Duration
	}
	var silentTopics []silentTopicCand
	for _, g := range allTopics {
		if g.Closed || g.Topic == "" || len(g.ActiveWorkers) > 0 || g.HasWaitingTimer || g.LatestAt.IsZero() {
			continue
		}
		age := now.Sub(g.LatestAt)
		if age < 24*time.Hour || age > superTopicsRecallWindow {
			continue
		}
		tk := cleanClosedTopicKey(g.Topic)
		if stalePendingTopics[tk] {
			if tk != "" {
				standingKeys = append(standingKeys, "topic:"+tk)
			}
			continue
		}
		if tk != "" && remindedTopics[tk] {
			continue
		}
		silentTopics = append(silentTopics, silentTopicCand{g: g, age: age})
	}
	sort.SliceStable(silentTopics, func(i, j int) bool {
		a, b := silentTopics[i].g, silentTopics[j].g
		if a.Pinned != b.Pinned {
			return a.Pinned
		}
		if a.Unread != b.Unread {
			return a.Unread
		}
		if (a.Progress != nil) != (b.Progress != nil) {
			return a.Progress != nil
		}
		if !a.LatestAt.Equal(b.LatestAt) {
			return a.LatestAt.After(b.LatestAt)
		}
		return idNum(a.LatestID) > idNum(b.LatestID)
	})
	if len(silentTopics) > 0 {
		parts := make([]string, 0, len(silentTopics))
		for _, c := range silentTopics {
			ref := firstNonEmpty(c.g.FocusID, c.g.LatestID, c.g.RootID)
			parts = append(parts, fmt.Sprintf("[%s](#%s)（%s未动）", oneLine(c.g.Topic), ref, formatAgeZH(c.age)))
			tk := cleanClosedTopicKey(c.g.Topic)
			if tk == "" {
				tk = ref
			}
			if tk != "" {
				standingKeys = append(standingKeys, "topic:"+tk)
			}
		}
		summary = append(summary, fmt.Sprintf("未结案沉默近期话题（%d 项）：%s", len(silentTopics), joinClipNames(parts, 5)))
	}

	openTasks := listOpenTaskMarkdown(filepath.Join(sp.memDir(), "tasks"))
	staleTasks := filterStaleOpenFiles(openTasks, now.Add(-48*time.Hour))
	if len(staleTasks) > 0 {
		for _, f := range staleTasks {
			standingKeys = append(standingKeys, "task:stale:"+f.Name)
		}
		summary = append(summary, fmt.Sprintf("超 48h 未推进任务（%d 项）：%s", len(staleTasks), joinClipNames(formatStaleFileParts(staleTasks, now), 6)))
	}
	if len(summary) == 0 {
		return routineSignal{}
	}
	if len(openTasks) > len(staleTasks) {
		staleSet := make(map[string]bool, len(staleTasks))
		for _, f := range staleTasks {
			staleSet[f.Name] = true
		}
		var otherNames []string
		for _, f := range openTasks {
			if !staleSet[f.Name] {
				otherNames = append(otherNames, f.Name)
			}
		}
		if len(otherNames) > 0 {
			summary = append(summary, fmt.Sprintf("其他未关任务（%d 项）：%s", len(otherNames), joinClipNames(otherNames, 6)))
		}
	}
	if line := formatPendingSignalLine(pending); line != "" {
		summary = append(summary, line)
	}
	slices.Sort(standingKeys)
	standingKeys = slices.Compact(standingKeys)
	return routineSignal{Fired: true, Summary: summary, StandingKeys: standingKeys}
}

func isProactiveCollabSource(source string) bool {
	s := strings.ToLower(strings.TrimSpace(source))
	switch s {
	case "github", "gitlab", "feishu", "lark", "peer":
		return true
	}
	return strings.HasPrefix(s, "webhook:") || strings.HasPrefix(s, "peer:")
}

func hasUnseenStandingKey(cur, prev []string) bool {
	for _, k := range cur {
		if !slices.Contains(prev, k) {
			return true
		}
	}
	return false
}

func intersectStandingKeys(prev, cur []string) []string {
	var out []string
	for _, k := range prev {
		if slices.Contains(cur, k) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func readFileCapped(path string, maxBytes int64) (string, time.Time, bool) {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() || fi.Size() == 0 {
		return "", time.Time{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", time.Time{}, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil || strings.TrimSpace(string(raw)) == "" {
		return "", time.Time{}, false
	}
	return string(raw), fi.ModTime(), true
}

// evalProactiveCheckinGate evaluates daytime proactive check-in signals purely
// in Go (0 tokens) with strict anti-repeat silence via StandingKeys + LastTriggeredAt.
func (sp *Super) evalProactiveCheckinGate(now time.Time, cfg *RoutineConfig, prev routineState) (routineSignal, []string) {
	interval := time.Duration(normalizeProactiveInterval(cfg.IntervalHours)) * time.Hour
	since := prev.LastTriggeredAt
	if since.IsZero() {
		since = now.Add(-max(interval, 6*time.Hour))
	} else if now.Sub(since) > 24*time.Hour {
		since = now.Add(-24 * time.Hour)
	}

	var standingSummary, standingKeys, deltaSummary []string

	// (1) Inspect memory/okr.md for ready/confirm plans or >48h stale goals.
	okrTodo, okrDoing, okrFlagged := 0, 0, false
	if rawOKR, okrMod, ok := readFileCapped(filepath.Join(sp.memDir(), "okr.md"), okrMaxReadBytes); ok {
		_, _, _, plans, counts := parseOKRMarkdown(rawOKR, "memory/okr.md")
		okrTodo, okrDoing = counts.Todo, counts.Doing
		var readyTitles, confirmTitles []string
		for _, p := range plans {
			if p.Status != "todo" {
				continue
			}
			switch p.State {
			case "ready":
				readyTitles, standingKeys = append(readyTitles, p.Title), append(standingKeys, "okr:ready:"+p.Title)
			case "confirm":
				confirmTitles, standingKeys = append(confirmTitles, p.Title), append(standingKeys, "okr:confirm:"+p.Title)
			}
		}
		if len(readyTitles) > 0 {
			okrFlagged = true
			standingSummary = append(standingSummary, fmt.Sprintf("memory/okr.md 触发条件已就绪（%d 项）：%s", len(readyTitles), joinClipNames(readyTitles, 5)))
		}
		if len(confirmTitles) > 0 {
			okrFlagged = true
			standingSummary = append(standingSummary, fmt.Sprintf("memory/okr.md 待确认计划（%d 项）：%s", len(confirmTitles), joinClipNames(confirmTitles, 5)))
		}
		if (counts.Todo > 0 || counts.Doing > 0) && !okrMod.After(now.Add(-48*time.Hour)) {
			okrFlagged = true
			standingKeys = append(standingKeys, "okr:stale:"+okrMod.UTC().Format(time.RFC3339))
			standingSummary = append(standingSummary, fmt.Sprintf("memory/okr.md 已 %s 未更新（待办 %d 项、进行中 %d 项）", formatAgeZH(now.Sub(okrMod)), counts.Todo, counts.Doing))
		}
	}

	// (2) Inspect memory/tasks/ for >=24h idle tasks and recent completions.
	openFiles := listOpenTaskMarkdown(filepath.Join(sp.memDir(), "tasks"))
	idleTasks := filterStaleOpenFiles(openFiles, now.Add(-24*time.Hour))
	if len(idleTasks) > 0 {
		for _, f := range idleTasks {
			standingKeys = append(standingKeys, "task:idle:"+f.Name)
		}
		standingSummary = append(standingSummary, fmt.Sprintf("闲置超 24h 进行中任务（%d 项）：%s", len(idleTasks), joinClipNames(formatStaleFileParts(idleTasks, now), 6)))
	}
	if recentDone := filterRecentDoneFiles(listNonEmptyMarkdown(filepath.Join(sp.memDir(), "tasks", "done")), since, true); len(recentDone) > 0 {
		deltaSummary = append(deltaSummary, fmt.Sprintf("近期完工归档（%d 项）：%s", len(recentDone), joinClipNames(datedFileNames(recentDone), 6)))
	}

	// (3) Inspect recent worker progress, collaboration triggers, and human chat strictly after since.
	sp.mu.Lock()
	act := sp.collectWindowActivityLocked(since, time.Time{}, false, true)
	sp.mu.Unlock()

	if line := formatWorkerActivityLine("近期 worker 进展：", "近期有", act); line != "" {
		deltaSummary = append(deltaSummary, line)
	}
	if act.collabTriggers > 0 {
		deltaSummary = append(deltaSummary, fmt.Sprintf("近期有 %d 条外部协作/仓库动态", act.collabTriggers))
	}

	slices.Sort(standingKeys)
	standingKeys = slices.Compact(standingKeys)
	if len(deltaSummary) == 0 && !hasUnseenStandingKey(standingKeys, prev.StandingKeys) {
		return routineSignal{}, intersectStandingKeys(prev.StandingKeys, standingKeys)
	}

	summary := make([]string, 0, len(standingSummary)+len(deltaSummary)+4)
	summary = append(summary, standingSummary...)
	summary = append(summary, deltaSummary...)
	if act.userMsgs > 0 {
		summary = append(summary, fmt.Sprintf("近期主会话有 %d 条新讨论上下文", act.userMsgs))
	}
	if !okrFlagged && (okrTodo > 0 || okrDoing > 0) {
		summary = append(summary, fmt.Sprintf("memory/okr.md 当前有 %d 项待办、%d 项进行中", okrTodo, okrDoing))
	}
	if len(idleTasks) == 0 && len(openFiles) > 0 {
		summary = append(summary, fmt.Sprintf("当前进行中任务（%d 项）：%s", len(openFiles), joinClipNames(datedFileNames(openFiles), 6)))
	}
	if line := formatPendingSignalLine(sp.pendingWithin7Days(now)); line != "" {
		summary = append(summary, line)
	}
	return routineSignal{Fired: true, Summary: summary}, standingKeys
}

// ---------------------------------------------------------------- prompt builders

const routinePendingOptRule = "per item, cite open pending cards without duplicating `--opt`; add `--opt` only if none"

func writeRoutineSignals(b *strings.Builder, signals []string) {
	for _, signal := range dedupStrings(signals) {
		fmt.Fprintf(b, "\n- %s", signal)
	}
}

func buildProactiveCheckinPrompt(bin string, now time.Time, customPrompt string, signals []string) string {
	bin = orStr(strings.TrimSpace(bin), "calico")
	var b strings.Builder
	fmt.Fprintf(&b, "[Official Routine · Proactive Check-in] %s\n", now.Format("2006-01-02 15:04"))
	if custom := normalizeRoutinePrompt(customPrompt); custom != "" {
		fmt.Fprintf(&b, "Cross-check memory/okr.md, memory/tasks/*.md, memory/messages.md. Reply once via `%s reply` (per item: cite open pending cards; `--opt` only if none) only for substantive new progress, blockers, or next steps; else silent.\n\nCustom instructions:\n%s", bin, custom)
	} else {
		fmt.Fprintf(&b, "Cross-check memory/okr.md, memory/tasks/*.md, memory/messages.md, recent progress. Reply once via `%s reply` (per item: cite open pending cards; `--opt` only if decision/kickoff helps and none open) only for substantive unraised progress, blockers/stalled items, or concrete next steps; else silent.", bin)
	}
	writeRoutineSignals(&b, signals)
	return b.String()
}

func buildRoutinePrompt(bin, kind string, now time.Time, signals []string) string {
	bin = orStr(strings.TrimSpace(bin), "calico")
	stamp := now.Format("2006-01-02 15:04")
	var b strings.Builder
	switch kind {
	case routineMorningBrief:
		fmt.Fprintf(&b, "[Official Routine · Morning Brief] %s\n", stamp)
		fmt.Fprintf(&b, "Check memory/notes/*.md, memory/tasks/*.md, memory/tasks/done/, memory/messages.md, dreams/ (`Attention:`/`待关注：`), workers, today's timers. Reply once via `%s reply` (omit empty sections); else silent.", bin)
	case routineWeeklyReview:
		fmt.Fprintf(&b, "[Official Routine · Weekly Review] %s\n", stamp)
		fmt.Fprintf(&b, "Review 7d memory/tasks/done/, open memory/tasks/*.md, memory/notes/*.md, dreams/. Reply once via `%s reply` (milestones, >7d stalled tasks: per item cite open pending cards or `--opt` continue/close if none, next priorities); stay silent if nothing substantial.", bin)
	case routineStaleFollow:
		fmt.Fprintf(&b, "[Official Routine · Stale Follow-up] %s\n", stamp)
		fmt.Fprintf(&b, "Check `%s topic ls --live`; close done (`%s topic close`, keep live/timer). Remind like a colleague via `%s reply`: ≤3 items to see now, one `[topic](#eID)` per line (never join with `/`), say plainly why now (reply inline or `%s timer add` to defer); %s (light, single blocker only); stay silent if resolved or no new blocker.", bin, bin, bin, bin, routinePendingOptRule)
	default:
		return ""
	}
	writeRoutineSignals(&b, signals)
	return b.String()
}

func buildCombinedMorningWeeklyPrompt(bin string, now time.Time, morningSignals, weeklySignals []string) string {
	bin = orStr(strings.TrimSpace(bin), "calico")
	merged := make([]string, 0, len(weeklySignals)+len(morningSignals))
	merged = append(merged, weeklySignals...)
	merged = append(merged, morningSignals...)

	var b strings.Builder
	fmt.Fprintf(&b, "[Official Routine · Weekly Review + Morning Brief] %s\n", now.Format("2006-01-02 15:04"))
	fmt.Fprintf(&b, "Send ONE combined weekly + morning brief via `%s reply` (not two messages), checking memory/notes/*.md, tasks/*.md, 7d tasks/done/, memory/messages.md, dreams/, >7d stalled tasks (per item cite open pending cards; `--opt` continue/close if none), priorities, today's timers; else stay silent.", bin)
	writeRoutineSignals(&b, merged)
	return b.String()
}

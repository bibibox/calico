package calico

import (
	"fmt"
	"strings"
	"time"
	"unicode"
)

const (
	// routerReuseCandidateWindow bounds how recently a dormant worker must have
	// ended to be surfaced as an objective same-topic candidate in router events.
	routerReuseCandidateWindow = 2 * time.Hour
	// routerReuseCandidateSummaryRunes caps the single-line trailing report
	// excerpt included in a candidate line.
	routerReuseCandidateSummaryRunes = 80
)

// routerReuseCandidate holds purely objective metadata for the most recent
// dormant, resumable worker on an inbound event's topic.
type routerReuseCandidate struct {
	Name    string
	Label   string
	Kind    string
	Model   string
	Machine string
	Cwd     string
	Age     time.Duration
	Summary string
}

func isTimerTriggerForReuseHint(t *Trigger) bool {
	return t == nil || t.Source == "timer" || len(timerIDsForTrigger(t)) > 0 || isDreamSkillsTrigger(t)
}

func (sp *Super) triggerTopicForReuseHintLocked(t *Trigger) string {
	if sp == nil || t == nil {
		return ""
	}
	if tp := cleanTopic(t.Topic); tp != "" {
		return tp
	}
	if tp := sp.workerTopicForTriggerLocked(t); tp != "" {
		return tp
	}
	if t.Source == "chat" {
		for _, rawID := range []string{t.Entry, t.Ref} {
			id := strings.TrimSpace(rawID)
			if id == "" {
				continue
			}
			if e := sp.findEntryLocked(id); e != nil {
				if tp := sp.effectiveEntryTopicDisplayLocked(e); tp != "" {
					return tp
				}
			}
		}
	}
	return ""
}

func timerRunsMatchWorker(tm *Timer, w *Worker) bool {
	if tm == nil || w == nil || len(tm.Runs) == 0 {
		return false
	}
	for i := range tm.Runs {
		run := &tm.Runs[i]
		if strings.TrimSpace(run.Worker) != w.Name {
			continue
		}
		refAt := run.FiredAt
		if run.EndedAt != nil && !run.EndedAt.IsZero() {
			refAt = *run.EndedAt
		}
		if !refAt.IsZero() && !w.CreatedAt.IsZero() {
			if refAt.Before(w.CreatedAt.Add(-15 * time.Minute)) {
				continue
			}
			if !w.EndedAt.IsZero() && refAt.After(w.EndedAt.Add(time.Minute)) {
				continue
			}
		}
		return true
	}
	return false
}

// isTimerOriginatedWorkerLocked reports whether objective state (CreatedBy or a
// matching TimerRun.Worker dispatch record) attributes w to a scheduled timer.
func (sp *Super) isTimerOriginatedWorkerLocked(w *Worker) bool {
	if sp == nil || sp.st == nil || w == nil {
		return false
	}
	by := strings.ToLower(strings.TrimSpace(w.CreatedBy))
	if by == "timer" || strings.HasPrefix(by, "timer:") {
		return true
	}
	for _, tm := range sp.st.Timers {
		if timerRunsMatchWorker(tm, w) {
			return true
		}
	}
	for _, tm := range sp.st.BuiltinTimers {
		if timerRunsMatchWorker(tm, w) {
			return true
		}
	}
	return false
}

func workerDormantAt(w *Worker) time.Time {
	if w == nil {
		return time.Time{}
	}
	if !w.EndedAt.IsZero() {
		return w.EndedAt
	}
	return endedWorkerRefTime(w)
}

func (sp *Super) isEligibleReuseCandidateLocked(w *Worker, topicKey, excludeWorker string, now time.Time) (time.Time, bool) {
	if sp == nil || w == nil || w.Name == "" || w.Name == routerName || isHubSystemName(w.Name) {
		return time.Time{}, false
	}
	if excludeWorker != "" && w.Name == excludeWorker {
		return time.Time{}, false
	}
	if sp.isQuarantinedWorkerLocked(w) {
		return time.Time{}, false
	}
	if !w.Ended || w.Hibernating || w.StartupFailed || sp.workerStopLocked(w) != nil {
		return time.Time{}, false
	}
	if w.Status == workerStatusFailed || w.Status == workerStatusError {
		return time.Time{}, false
	}
	if w.Stopped {
		if isWorkerAborted(w) {
			return time.Time{}, false
		}
	} else if w.Status != workerStatusDone && w.Status != workerStatusIdle {
		return time.Time{}, false
	}
	if strings.TrimSpace(w.Session) == "" || !isWorkerAgentKind(w.Kind) {
		return time.Time{}, false
	}
	if normalizeTopicKey(sp.workerTopicLocked(w.Name)) != topicKey {
		return time.Time{}, false
	}
	if sp.isTimerOriginatedWorkerLocked(w) {
		return time.Time{}, false
	}
	dormantAt := workerDormantAt(w)
	if dormantAt.IsZero() {
		return time.Time{}, false
	}
	if now.Sub(dormantAt) > routerReuseCandidateWindow {
		return time.Time{}, false
	}
	return dormantAt, true
}

func cleanReuseCandidateText(s string, maxRunes int) string {
	if s == "" {
		return ""
	}
	s = strings.ToValidUTF8(s, "\ufffd")
	s = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	if maxRunes > 0 {
		return clipWorkerSummaryRunes(s, maxRunes)
	}
	return s
}

// snapshotRouterReuseCandidatesLocked selects at most one most-recently-dormant,
// resumable worker per distinct non-timer topic present in list, keyed by the
// index of the last qualifying trigger for that topic. Returns nil when nothing
// matches so callers inject zero extra bytes.
func (sp *Super) snapshotRouterReuseCandidatesLocked(list []*Trigger, now time.Time) map[int]routerReuseCandidate {
	if sp == nil || sp.st == nil || len(list) == 0 || len(sp.st.Workers) == 0 {
		return nil
	}
	type topicSlot struct {
		idx           int
		excludeWorker string
	}
	slots := make(map[string]topicSlot)
	for i, t := range list {
		if t == nil || t.Action == "candidate" || isTimerTriggerForReuseHint(t) {
			continue
		}
		topicKey := normalizeTopicKey(sp.triggerTopicForReuseHintLocked(t))
		if topicKey == "" {
			continue
		}
		exclude := ""
		if t.Source == "worker" || (t.Source == "system" && t.From == "watchdog") {
			exclude = strings.TrimSpace(workerTriggerName(t))
		}
		slots[topicKey] = topicSlot{idx: i, excludeWorker: exclude}
	}
	if len(slots) == 0 {
		return nil
	}
	var out map[int]routerReuseCandidate
	for topicKey, slot := range slots {
		var best *Worker
		var bestAt time.Time
		for _, w := range sp.st.Workers {
			dormantAt, ok := sp.isEligibleReuseCandidateLocked(w, topicKey, slot.excludeWorker, now)
			if !ok {
				continue
			}
			if best == nil || dormantAt.After(bestAt) ||
				(dormantAt.Equal(bestAt) && (w.CreatedAt.After(best.CreatedAt) || (w.CreatedAt.Equal(best.CreatedAt) && w.Name < best.Name))) {
				best = w
				bestAt = dormantAt
			}
		}
		if best == nil {
			continue
		}
		model, _, _ := resolveWorkerEffectiveRun(best)
		cwd := cleanReuseCandidateText(best.Cwd, 0)
		machine := strings.TrimSpace(best.Machine)
		if machine == "" && cwd != "" && sp.s != nil && sp.s.home != "" {
			cwd = sp.s.tilde(cwd)
		}
		lbl := cleanWorkerLabel(best.Label)
		if !isReadableWorkerLabel(lbl, best.Name) {
			lbl = ""
		}
		if lbl == "" && best.ID != "" {
			lbl = best.Name
		}
		age := now.Sub(bestAt)
		if age < 0 {
			age = 0
		}
		if out == nil {
			out = make(map[int]routerReuseCandidate, len(slots))
		}
		out[slot.idx] = routerReuseCandidate{
			Name:    workerCmdRef(best),
			Label:   lbl,
			Kind:    strings.TrimSpace(best.Kind),
			Model:   strings.TrimSpace(model),
			Machine: machine,
			Cwd:     cwd,
			Age:     age,
			Summary: cleanReuseCandidateText(best.LastReport, routerReuseCandidateSummaryRunes),
		}
	}
	return out
}

// resolveRouterReuseCandidateMachines resolves remote machine IDs to compact
// display labels outside Super.mu so Herdr.mu never nests with Super.mu.
func (sp *Super) resolveRouterReuseCandidateMachines(cands map[int]routerReuseCandidate) {
	if sp == nil || len(cands) == 0 || sp.s == nil || sp.s.herdr == nil {
		return
	}
	need := false
	for _, c := range cands {
		if c.Machine != "" {
			need = true
			break
		}
	}
	if !need {
		return
	}
	machines := sp.s.herdr.Machines()
	if len(machines) == 0 {
		return
	}
	labels := make(map[string]string, len(machines))
	for _, m := range machines {
		if id := strings.TrimSpace(m.ID); id != "" {
			if lbl := firstNonEmpty(strings.TrimSpace(m.Alias), strings.TrimSpace(m.Name)); lbl != "" {
				labels[id] = lbl
			}
		}
	}
	for idx, c := range cands {
		if c.Machine == "" {
			continue
		}
		if lbl := labels[c.Machine]; lbl != "" {
			c.Machine = lbl
			cands[idx] = c
		}
	}
}

func formatRouterReuseCandidate(c routerReuseCandidate) string {
	name := strings.TrimSpace(c.Name)
	if name == "" {
		return ""
	}
	head := name
	if lbl := cleanReuseCandidateText(c.Label, workerLabelMaxRunes); lbl != "" {
		head += " (" + lbl + ")"
	}
	parts := []string{head}
	engine := strings.TrimSpace(c.Kind)
	if model := strings.TrimSpace(c.Model); model != "" {
		if engine != "" {
			engine += "/" + model
		} else {
			engine = model
		}
	}
	if machine := strings.TrimSpace(c.Machine); machine != "" {
		if engine != "" {
			engine += " @" + machine
		} else {
			engine = "@" + machine
		}
	}
	if engine != "" {
		parts = append(parts, engine)
	}
	if cwd := cleanReuseCandidateText(c.Cwd, 0); cwd != "" {
		parts = append(parts, cwd)
	}
	parts = append(parts, formatShowAgo(c.Age))
	if sum := cleanReuseCandidateText(c.Summary, routerReuseCandidateSummaryRunes); sum != "" {
		parts = append(parts, "last: "+sum)
	}
	return fmt.Sprintf("[hibernated worker on this topic: %s]", strings.Join(parts, " · "))
}

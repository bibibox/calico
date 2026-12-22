package calico

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Unified Built-in Timer Registry & Timer Run History.
// Official routines (morning_brief, weekly_review, stale_follow,
// proactive_checkin) and nightly Dream share the SQLite timers table and
// TimerRun lifecycle with custom timers, while keeping Settings fields as the
// lossless user configuration surface.

const (
	builtinTimerIDPrefix    = "builtin:"
	routineMorningBrief     = "morning_brief"
	routineWeeklyReview     = "weekly_review"
	routineMorningWeekly    = "morning_weekly"
	routineStaleFollow      = "stale_follow"
	routineProactiveCheckin = "proactive_checkin"
	routineDream            = "dream"

	defaultMorningBriefAt         = "09:00"
	defaultWeeklyReviewDay        = "mon"
	defaultWeeklyReviewAt         = "09:00"
	defaultStaleFollowAt          = "17:30"
	defaultProactiveStartAt       = "09:00"
	defaultProactiveEndAt         = "22:00"
	defaultProactiveIntervalHours = 4
	minProactiveIntervalHours     = 1
	maxProactiveIntervalHours     = 12
	maxProactivePromptRunes       = 2000

	morningBriefPureChatMinUserMsgs = 3
	routineCatchupWindow            = 3 * time.Hour

	// Legacy kv prefix read once during lossless migration into the timers table.
	routineKVPrefix = "routine_state_"
)

// RoutineConfig configures one official optional routine in Settings.
type RoutineConfig struct {
	Enabled       bool   `json:"enabled"`
	At            string `json:"at,omitempty"`             // local "HH:MM" (daily/weekly/weekday routines)
	Day           string `json:"day,omitempty"`            // "mon".."sun" (weekly_review only)
	StartAt       string `json:"start_at,omitempty"`       // local "HH:MM" daytime window start (proactive_checkin only)
	EndAt         string `json:"end_at,omitempty"`         // local "HH:MM" daytime window end (proactive_checkin only)
	IntervalHours int    `json:"interval_hours,omitempty"` // sweep cadence in hours, 1..12 (proactive_checkin only)
	Prompt        string `json:"prompt,omitempty"`         // optional custom check-in focus/copy (proactive_checkin only)
}

// routineState is the legacy kv snapshot format (kept for lossless migration
// from pre-registry databases and as a read-only projection for scheduling/tests).
type routineState struct {
	Date            string     `json:"date"`
	Outcome         string     `json:"outcome,omitempty"`
	At              time.Time  `json:"at,omitempty"`
	LastTriggeredAt time.Time  `json:"last_triggered_at,omitempty"`
	StandingKeys    []string   `json:"standing_keys,omitempty"`
	Runs            []TimerRun `json:"runs,omitempty"`
}

// BuiltinTimerView exposes one official built-in timer in GET /api/super/timers.
type BuiltinTimerView struct {
	ID          string         `json:"id"`
	Kind        string         `json:"kind"`
	Label       string         `json:"label"`
	Builtin     bool           `json:"builtin"`
	Enabled     bool           `json:"enabled"`
	Spec        string         `json:"spec,omitempty"`
	NextRun     *time.Time     `json:"next_run,omitempty"`
	LastRun     *time.Time     `json:"last_run,omitempty"`
	LastOutcome string         `json:"last_outcome,omitempty"`
	FireCount   int            `json:"fire_count,omitempty"`
	Runs        []TimerRun     `json:"runs,omitempty"`
	Config      *RoutineConfig `json:"config,omitempty"`
}

type builtinTimerDef struct {
	Kind      string
	Ref       string // trigger ref ("routine:<kind>" or "dream")
	Label     string
	IsRoutine bool
	Default   func() *RoutineConfig
	Read      func(Settings) *RoutineConfig
	Write     func(*Settings, *RoutineConfig)
	Normalize func(RoutineConfig) *RoutineConfig
	Spec      func(*RoutineConfig) string
}

var builtinTimerRegistry = []builtinTimerDef{
	{
		Kind: routineMorningBrief, Ref: "routine:" + routineMorningBrief, Label: "每日晨报", IsRoutine: true,
		Default: func() *RoutineConfig { return &RoutineConfig{Enabled: true, At: defaultMorningBriefAt} },
		Read:    func(s Settings) *RoutineConfig { return s.MorningBrief },
		Write:   func(s *Settings, c *RoutineConfig) { s.MorningBrief = c },
		Normalize: func(c RoutineConfig) *RoutineConfig {
			return &RoutineConfig{Enabled: c.Enabled, At: normalizeRoutineClock(c.At, defaultMorningBriefAt)}
		},
		Spec: func(c *RoutineConfig) string { return "daily " + c.At },
	},
	{
		Kind: routineWeeklyReview, Ref: "routine:" + routineWeeklyReview, Label: "每周复盘", IsRoutine: true,
		Default: func() *RoutineConfig {
			return &RoutineConfig{Enabled: true, Day: defaultWeeklyReviewDay, At: defaultWeeklyReviewAt}
		},
		Read:  func(s Settings) *RoutineConfig { return s.WeeklyReview },
		Write: func(s *Settings, c *RoutineConfig) { s.WeeklyReview = c },
		Normalize: func(c RoutineConfig) *RoutineConfig {
			return &RoutineConfig{
				Enabled: c.Enabled,
				Day:     normalizeRoutineDay(c.Day, defaultWeeklyReviewDay),
				At:      normalizeRoutineClock(c.At, defaultWeeklyReviewAt),
			}
		},
		Spec: func(c *RoutineConfig) string { return "weekly " + c.Day + " " + c.At },
	},
	{
		Kind: routineStaleFollow, Ref: "routine:" + routineStaleFollow, Label: "滞留事项轻提醒", IsRoutine: true,
		Default: func() *RoutineConfig { return &RoutineConfig{Enabled: true, At: defaultStaleFollowAt} },
		Read:    func(s Settings) *RoutineConfig { return s.StaleFollow },
		Write:   func(s *Settings, c *RoutineConfig) { s.StaleFollow = c },
		Normalize: func(c RoutineConfig) *RoutineConfig {
			return &RoutineConfig{Enabled: c.Enabled, At: normalizeRoutineClock(c.At, defaultStaleFollowAt)}
		},
		Spec: func(c *RoutineConfig) string { return "daily " + c.At },
	},
	{
		Kind: routineProactiveCheckin, Ref: "routine:" + routineProactiveCheckin, Label: "主动参谋", IsRoutine: true,
		Default: func() *RoutineConfig {
			return &RoutineConfig{
				Enabled: true, StartAt: defaultProactiveStartAt, EndAt: defaultProactiveEndAt,
				IntervalHours: defaultProactiveIntervalHours,
			}
		},
		Read:  func(s Settings) *RoutineConfig { return s.ProactiveCheckin },
		Write: func(s *Settings, c *RoutineConfig) { s.ProactiveCheckin = c },
		Normalize: func(c RoutineConfig) *RoutineConfig {
			startAt, endAt := normalizeProactiveWindow(c.StartAt, c.EndAt)
			return &RoutineConfig{
				Enabled: c.Enabled, StartAt: startAt, EndAt: endAt,
				IntervalHours: normalizeProactiveInterval(c.IntervalHours),
				Prompt:        normalizeRoutinePrompt(c.Prompt),
			}
		},
		Spec: func(c *RoutineConfig) string {
			return fmt.Sprintf("window %s-%s every %dh", c.StartAt, c.EndAt, c.IntervalHours)
		},
	},
	{Kind: routineDream, Ref: "dream", Label: "夜间记忆整理"},
}

func builtinTimerID(kind string) string { return builtinTimerIDPrefix + kind }

func builtinTimerByKind(kind string) *builtinTimerDef {
	for i := range builtinTimerRegistry {
		if builtinTimerRegistry[i].Kind == kind {
			return &builtinTimerRegistry[i]
		}
	}
	return nil
}

func builtinTimerByRef(ref string) *builtinTimerDef {
	for i := range builtinTimerRegistry {
		if builtinTimerRegistry[i].Ref == ref {
			return &builtinTimerRegistry[i]
		}
	}
	return nil
}

func builtinTimerKindFromID(id string) (string, bool) {
	if kind, ok := strings.CutPrefix(id, builtinTimerIDPrefix); ok && builtinTimerByKind(kind) != nil {
		return kind, true
	}
	return "", false
}

func isBuiltinTimerID(id string) bool {
	_, ok := builtinTimerKindFromID(id)
	return ok
}

func builtinTimerKindFromTimer(t *Timer) (string, bool) {
	if t == nil {
		return "", false
	}
	if kind, ok := builtinTimerKindFromID(t.ID); ok {
		return kind, true
	}
	if t.Builtin && builtinTimerByKind(t.Kind) != nil {
		return t.Kind, true
	}
	return "", false
}

func builtinTimerIDsForRef(ref string) []string {
	if ref == "routine:"+routineMorningWeekly {
		return []string{builtinTimerID(routineMorningBrief), builtinTimerID(routineWeeklyReview)}
	}
	if def := builtinTimerByRef(ref); def != nil && def.IsRoutine {
		return []string{builtinTimerID(def.Kind)}
	}
	return nil
}

func defaultRoutineConfig(kind string) *RoutineConfig {
	if def := builtinTimerByKind(kind); def != nil && def.Default != nil {
		return def.Default()
	}
	return nil
}

func defaultMorningBriefConfig() *RoutineConfig { return defaultRoutineConfig(routineMorningBrief) }
func defaultWeeklyReviewConfig() *RoutineConfig { return defaultRoutineConfig(routineWeeklyReview) }
func defaultStaleFollowConfig() *RoutineConfig  { return defaultRoutineConfig(routineStaleFollow) }
func defaultProactiveCheckinConfig() *RoutineConfig {
	return defaultRoutineConfig(routineProactiveCheckin)
}

func cloneRoutineConfig(c *RoutineConfig) *RoutineConfig {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

func parseRoutineClock(raw string) (h, m int, ok bool) {
	p0, p1, found := strings.Cut(strings.TrimSpace(raw), ":")
	if !found || p0 == "" || len(p0) > 2 || len(p1) != 2 || strings.Trim(p0+p1, "0123456789") != "" { // digits only: no sign
		return 0, 0, false
	}
	hv, _ := strconv.Atoi(p0)
	mv, _ := strconv.Atoi(p1)
	if hv > 23 || mv > 59 {
		return 0, 0, false
	}
	return hv, mv, true
}

func normalizeRoutineClock(raw, fallback string) string {
	if h, m, ok := parseRoutineClock(raw); ok {
		return fmt.Sprintf("%02d:%02d", h, m)
	}
	return fallback
}

func normalizeRoutineDay(raw, fallback string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if _, ok := weekdayNames[v]; ok {
		return v
	}
	return fallback
}

func normalizeProactiveWindow(startRaw, endRaw string) (string, string) {
	start := normalizeRoutineClock(startRaw, defaultProactiveStartAt)
	end := normalizeRoutineClock(endRaw, defaultProactiveEndAt)
	sh, sm, okS := parseRoutineClock(start)
	eh, em, okE := parseRoutineClock(end)
	if !okS || !okE || sh*60+sm >= eh*60+em {
		return defaultProactiveStartAt, defaultProactiveEndAt
	}
	return start, end
}

func proactiveWindowBounds(cfg *RoutineConfig, now time.Time) (start, end time.Time, ok bool) {
	if cfg == nil || !cfg.Enabled {
		return time.Time{}, time.Time{}, false
	}
	startStr, endStr := normalizeProactiveWindow(cfg.StartAt, cfg.EndAt)
	sh, sm, okS := parseRoutineClock(startStr)
	eh, em, okE := parseRoutineClock(endStr)
	if !okS || !okE {
		return time.Time{}, time.Time{}, false
	}
	start = time.Date(now.Year(), now.Month(), now.Day(), sh, sm, 0, 0, now.Location())
	end = time.Date(now.Year(), now.Month(), now.Day(), eh, em, 0, 0, now.Location())
	return start, end, end.After(start)
}

func normalizeProactiveInterval(hours int) int {
	if hours < minProactiveIntervalHours || hours > maxProactiveIntervalHours {
		return defaultProactiveIntervalHours
	}
	return hours
}

func normalizeRoutinePrompt(raw string) string {
	s := strings.TrimSpace(raw)
	if utf8.RuneCountInString(s) <= maxProactivePromptRunes {
		return s
	}
	for i, n := 0, 0; i < len(s); {
		if n == maxProactivePromptRunes {
			return strings.TrimSpace(s[:i])
		}
		_, sz := utf8.DecodeRuneInString(s[i:])
		i += sz
		n++
	}
	return s
}

func (s Settings) effectiveRoutine(kind string) *RoutineConfig {
	def := builtinTimerByKind(kind)
	if def == nil || def.Normalize == nil {
		return nil
	}
	var in RoutineConfig
	if raw := def.Read(s); raw != nil {
		in = *raw
	}
	return def.Normalize(in)
}

// effectiveRoutines returns freshly allocated, normalized copies of all four
// official routine configs so callers and JSON encoders always see valid defaults.
func (s Settings) effectiveRoutines() (morning, weekly, stale, proactive *RoutineConfig) {
	return s.effectiveRoutine(routineMorningBrief),
		s.effectiveRoutine(routineWeeklyReview),
		s.effectiveRoutine(routineStaleFollow),
		s.effectiveRoutine(routineProactiveCheckin)
}

// normalizeRoutines validates incoming routine configs and preserves previous
// values whenever a field is omitted (nil) by an older client.
func (s *Settings) normalizeRoutines(prev Settings) {
	for i := range builtinTimerRegistry {
		def := &builtinTimerRegistry[i]
		if !def.IsRoutine {
			continue
		}
		if cur := def.Read(*s); cur == nil {
			def.Write(s, cloneRoutineConfig(def.Read(prev)))
		} else {
			def.Write(s, def.Normalize(*cur))
		}
	}
}

func newBuiltinTimer(kind string) *Timer {
	label := kind
	if def := builtinTimerByKind(kind); def != nil {
		label = def.Label
	}
	return &Timer{
		ID: builtinTimerID(kind), Builtin: true, Kind: kind,
		Thread: mainThread, Owner: "system", Text: label,
	}
}

// migrateLegacyBuiltinTimers imports legacy kv["routine_state_<kind>"] and
// kv["last_dream"] rows into st.BuiltinTimers (persisted in SQLite timers) once,
// preserving all run histories and scheduler watermarks losslessly.
func migrateLegacyBuiltinTimers(db *sql.DB, st *State, kv map[string]string, now time.Time, isIgnored func(string) bool) {
	if st == nil {
		return
	}
	if st.BuiltinTimers == nil {
		st.BuiltinTimers = map[string]*Timer{}
	}
	for i := range builtinTimerRegistry {
		def := &builtinTimerRegistry[i]
		if !def.IsRoutine {
			continue
		}
		raw := strings.TrimSpace(kv[routineKVPrefix+def.Kind])
		if raw == "" {
			continue
		}
		if st.BuiltinTimers[def.Kind] == nil {
			var rs routineState
			if json.Unmarshal([]byte(raw), &rs) != nil {
				rs = routineState{Date: raw}
			}
			convergeOrphanTimerRuns(rs.Runs, now, isIgnored)
			tm := newBuiltinTimer(def.Kind)
			tm.LastDate, tm.LastOutcome = rs.Date, rs.Outcome
			tm.StandingKeys = slices.Clone(rs.StandingKeys)
			tm.Runs = cloneTimerRuns(rs.Runs)
			if !rs.At.IsZero() {
				at := rs.At
				tm.LastRun = &at
			}
			if !rs.LastTriggeredAt.IsZero() {
				lt := rs.LastTriggeredAt
				tm.LastTriggeredAt = &lt
			}
			st.BuiltinTimers[def.Kind] = tm
			if db != nil {
				if b, err := json.Marshal(tm); err == nil {
					_, _ = db.Exec(`INSERT INTO timers(id,data) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data`, tm.ID, string(b))
				}
			}
		}
		if db != nil {
			_, _ = db.Exec(`DELETE FROM kv WHERE k = ?`, routineKVPrefix+def.Kind)
		}
	}
	if st.BuiltinTimers[routineDream] == nil {
		if t, err := time.Parse(time.RFC3339, strings.TrimSpace(kv["last_dream"])); err == nil {
			tm := newBuiltinTimer(routineDream)
			at := t
			tm.LastRun, tm.LastDate, tm.LastOutcome = &at, t.Format("2006-01-02"), strings.TrimSpace(kv[lastDreamOutcomeKVKey])
			st.BuiltinTimers[routineDream] = tm
		}
	}
}

func (sp *Super) builtinTimerMetaLocked(def *builtinTimerDef) (enabled bool, spec string, cfg *RoutineConfig) {
	if sp == nil || sp.st == nil || def == nil {
		return false, "", nil
	}
	if def.IsRoutine {
		cfg = sp.st.Settings.effectiveRoutine(def.Kind)
		return cfg.Enabled, def.Spec(cfg), cfg
	}
	if def.Kind == routineDream {
		if h, m, ok := sp.dreamAtLocked(); ok {
			return true, fmt.Sprintf("daily %02d:%02d", h, m), nil
		}
		return false, "off", nil
	}
	return false, "", nil
}

func (sp *Super) ensureBuiltinTimerLocked(kind string) *Timer {
	if sp.st.BuiltinTimers == nil {
		sp.st.BuiltinTimers = map[string]*Timer{}
	}
	tm := sp.st.BuiltinTimers[kind]
	if tm == nil {
		tm = newBuiltinTimer(kind)
		sp.st.BuiltinTimers[kind] = tm
	}
	if def := builtinTimerByKind(kind); def != nil {
		tm.ID, tm.Builtin, tm.Kind = builtinTimerID(kind), true, kind
		tm.Enabled, tm.Spec, _ = sp.builtinTimerMetaLocked(def)
	}
	return tm
}

func builtinTimerToRoutineState(tm *Timer) routineState {
	if tm == nil {
		return routineState{}
	}
	rs := routineState{
		Date: tm.LastDate, Outcome: tm.LastOutcome,
		StandingKeys: slices.Clone(tm.StandingKeys),
		Runs:         cloneTimerRuns(tm.Runs),
	}
	if tm.LastRun != nil {
		rs.At = *tm.LastRun
	}
	if tm.LastTriggeredAt != nil {
		rs.LastTriggeredAt = *tm.LastTriggeredAt
	}
	return rs
}

func (sp *Super) loadRoutineState(kind string) routineState {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if sp.st == nil || sp.st.BuiltinTimers == nil {
		return routineState{}
	}
	return builtinTimerToRoutineState(sp.st.BuiltinTimers[kind])
}

func (sp *Super) recordBuiltinEvalLocked(kind, today, outcome string, now time.Time, run *TimerRun, setTriggered bool, standingKeys []string, updateStanding bool) {
	tm := sp.ensureBuiltinTimerLocked(kind)
	at := now
	tm.LastDate, tm.LastOutcome, tm.LastRun = today, outcome, &at
	if setTriggered {
		lt := now
		tm.LastTriggeredAt = &lt
	}
	if updateStanding {
		tm.StandingKeys = slices.Clone(standingKeys)
	}
	if run != nil {
		if run.Status != timerRunStatusSkipped {
			tm.FireCount++
		}
		tm.Runs = prependTimerRun(tm.Runs, *run)
	}
	sp.changedLocked()
}

// recordBuiltinManualRunLocked appends a manual run entry to the built-in
// timer's run history without disturbing today's scheduled evaluation date,
// cooldown watermark, or standingKeys dedup state.
func (sp *Super) recordBuiltinManualRunLocked(kind string, run *TimerRun) {
	tm := sp.ensureBuiltinTimerLocked(kind)
	if run != nil {
		if run.Status != timerRunStatusSkipped {
			tm.FireCount++
		}
		tm.Runs = prependTimerRun(tm.Runs, *run)
	}
	sp.changedLocked()
}

// recordDreamRun records a nightly or manual Dream execution on builtin:dream
// so Dream shares the same run history model as official routines.
func (sp *Super) recordDreamRun(now time.Time, outcome, summary string) {
	if sp == nil {
		return
	}
	status := timerRunStatusFailed
	switch outcome {
	case "ok":
		status = timerRunStatusReplied
	case "skipped":
		status = timerRunStatusSkipped
	}
	end := now
	run := TimerRun{FiredAt: now, EndedAt: &end, Status: status, Summary: cleanTimerRunSummary(summary)}
	sp.mu.Lock()
	if sp.st == nil {
		sp.mu.Unlock()
		return
	}
	sp.recordBuiltinEvalLocked(routineDream, now.Format("2006-01-02"), outcome, now, &run, status != timerRunStatusSkipped, nil, false)
	sp.mu.Unlock()
	sp.flush()
}

func (sp *Super) builtinTimersSnapshotLocked(now time.Time) []BuiltinTimerView {
	out := make([]BuiltinTimerView, 0, len(builtinTimerRegistry))
	for i := range builtinTimerRegistry {
		def := &builtinTimerRegistry[i]
		view := BuiltinTimerView{ID: builtinTimerID(def.Kind), Kind: def.Kind, Label: def.Label, Builtin: true}
		var tm *Timer
		if sp != nil && sp.st != nil {
			tm = sp.st.BuiltinTimers[def.Kind]
		}
		if tm != nil {
			if tm.LastRun != nil {
				lr := *tm.LastRun
				view.LastRun = &lr
			}
			view.LastOutcome, view.FireCount = tm.LastOutcome, tm.FireCount
			if len(tm.Runs) > 0 {
				view.Runs = cloneTimerRuns(tm.Runs)
			}
		}
		view.Enabled, view.Spec, view.Config = sp.builtinTimerMetaLocked(def)
		if view.Enabled {
			if next := sp.nextBuiltinRunLocked(def, view.Config, tm, now); !next.IsZero() {
				view.NextRun = &next
			}
		}
		out = append(out, view)
	}
	return out
}

func (sp *Super) nextBuiltinRunLocked(def *builtinTimerDef, cfg *RoutineConfig, tm *Timer, now time.Time) time.Time {
	if def.Kind == routineDream {
		if h, m, ok := sp.dreamAtLocked(); ok {
			t := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, now.Location())
			if (tm != nil && tm.LastRun != nil && !tm.LastRun.Before(t)) || now.After(t.Add(routineCatchupWindow)) {
				t = t.AddDate(0, 0, 1)
			}
			return t
		}
		return time.Time{}
	}
	if cfg == nil || !cfg.Enabled {
		return time.Time{}
	}
	if def.Kind == routineProactiveCheckin {
		start, end, ok := proactiveWindowBounds(cfg, now)
		if !ok {
			return time.Time{}
		}
		interval := time.Duration(normalizeProactiveInterval(cfg.IntervalHours)) * time.Hour
		if now.Before(start) {
			if tm != nil && tm.LastRun != nil && !tm.LastRun.IsZero() {
				if cand := tm.LastRun.Add(interval); cand.After(start) {
					if !cand.After(end) {
						return cand.In(now.Location())
					}
					return start.AddDate(0, 0, 1)
				}
			}
			return start
		}
		if !now.After(end) {
			if tm != nil && tm.LastRun != nil && !tm.LastRun.IsZero() {
				cand := tm.LastRun.Add(interval)
				if cand.Before(now) {
					// Cross-day or overdue inside today's window: advance to the next
					// deterministic interval boundary >= now without depending on
					// sub-interval clock jitter so /api/super/timers ETag stays 304-stable.
					anchor := cand
					if anchor.Before(start) {
						anchor = start
					}
					if anchor.Before(now) {
						diff := now.Sub(anchor)
						steps := (diff + interval - 1) / interval
						cand = anchor.Add(steps * interval)
					} else {
						cand = anchor
					}
				}
				if !cand.After(end) {
					return cand.In(now.Location())
				}
			} else {
				return time.Time{}
			}
		}
		return start.AddDate(0, 0, 1)
	}
	next, err := parseSpec(def.Spec(cfg), now)
	if err != nil {
		return time.Time{}
	}
	return next
}

// ---------------------------------------------------------------- unified run lifecycle

// timerIDsForTrigger resolves any scheduled trigger (custom timer or official
// built-in timer) to its owning Timer ID(s) in the unified Timer store.
func timerIDsForTrigger(t *Trigger) []string {
	if t == nil {
		return nil
	}
	ref := strings.TrimSpace(t.Ref)
	if ref == "" {
		ref = strings.TrimSpace(t.From)
	}
	if ref == "" {
		return nil
	}
	if t.Source == "timer" {
		return []string{ref}
	}
	if t.Source == "system" {
		return builtinTimerIDsForRef(ref)
	}
	return nil
}

func routineQuoteLabel(ref string) string {
	ref = strings.TrimSpace(ref)
	if def := builtinTimerByRef(ref); def != nil {
		return def.Label
	}
	switch ref {
	case "routine:" + routineMorningWeekly:
		return "每周复盘 + 每日晨报"
	case "routine:" + routineDreamSkills:
		return "Skill 自进化建议"
	default:
		return "推荐定时"
	}
}

func isDreamSkillsTrigger(t *Trigger) bool {
	return t != nil && t.Source == "system" && (t.Ref == dreamSkillsRef || t.From == dreamSkillsRef)
}

func (sp *Super) findTimerLocked(id string) *Timer {
	if sp == nil || sp.st == nil || id == "" {
		return nil
	}
	if kind, ok := builtinTimerKindFromID(id); ok {
		return sp.st.BuiltinTimers[kind]
	}
	for _, t := range sp.st.Timers {
		if t != nil && t.ID == id {
			return t
		}
	}
	return nil
}

func (sp *Super) isTimerTriggerRunningLocked(trig *Trigger) bool {
	if sp == nil || trig == nil || trig.ID == "" {
		return false
	}
	for _, id := range timerIDsForTrigger(trig) {
		if tm := sp.findTimerLocked(id); tm != nil {
			for i := range tm.Runs {
				if tm.Runs[i].TriggerID == trig.ID && tm.Runs[i].Status == timerRunStatusRunning {
					return true
				}
			}
		}
	}
	return false
}

func (sp *Super) uniqueTimerTurnTriggerLocked(runningOnly bool) *Trigger {
	if sp == nil || sp.st == nil || len(sp.routerTurnTriggers) == 0 {
		return nil
	}
	var only *Trigger
	for _, tid := range sp.routerTurnTriggers {
		if tid = strings.TrimSpace(tid); tid == "" {
			continue
		}
		trig := sp.findTriggerLocked(tid)
		if trig == nil || len(timerIDsForTrigger(trig)) == 0 {
			return nil
		}
		if runningOnly && !sp.isTimerTriggerRunningLocked(trig) {
			continue
		}
		if only != nil && only.ID != trig.ID {
			return nil
		}
		only = trig
	}
	return only
}

func (sp *Super) uniquePureTimerTurnTriggerLocked() *Trigger {
	return sp.uniqueTimerTurnTriggerLocked(false)
}
func (sp *Super) uniqueRunningTimerTurnTriggerLocked() *Trigger {
	return sp.uniqueTimerTurnTriggerLocked(true)
}

func (sp *Super) updateRunsForTriggerLocked(trig *Trigger, fn func(run *TimerRun) bool) {
	if sp == nil || trig == nil || trig.ID == "" {
		return
	}
	changed := false
	for _, id := range timerIDsForTrigger(trig) {
		tm := sp.findTimerLocked(id)
		if tm == nil {
			continue
		}
		for i := range tm.Runs {
			if tm.Runs[i].TriggerID == trig.ID {
				if fn(&tm.Runs[i]) {
					changed = true
				}
				break
			}
		}
	}
	if changed {
		sp.changedLocked()
	}
}

func (sp *Super) markTimerRunRepliedLocked(trig *Trigger, entryID, text string, now time.Time, strong bool) {
	if trig == nil || entryID == "" {
		return
	}
	summary := cleanTimerRunSummary(firstLine(text))
	sp.updateRunsForTriggerLocked(trig, func(run *TimerRun) bool {
		switch run.Status {
		case timerRunStatusRunning, timerRunStatusDispatched:
		case timerRunStatusSilent:
			if !strong {
				return false
			}
		default:
			return false
		}
		end := now
		run.Status, run.EntryID, run.Summary, run.EndedAt = timerRunStatusReplied, entryID, summary, &end
		return true
	})
}

func (sp *Super) attributeTimerReplyLocked(rawReID, effReID, entryID, text string, now time.Time) {
	if sp == nil || entryID == "" {
		return
	}
	if tid := strings.TrimPrefix(strings.TrimSpace(effReID), "#"); tid != "" {
		if trig := sp.findTriggerLocked(tid); trig != nil && len(timerIDsForTrigger(trig)) > 0 {
			sp.markTimerRunRepliedLocked(trig, entryID, text, now, true)
			return
		}
	}
	if strings.TrimSpace(rawReID) != "" {
		return
	}
	if onlyTrig := sp.uniquePureTimerTurnTriggerLocked(); onlyTrig != nil {
		sp.markTimerRunRepliedLocked(onlyTrig, entryID, text, now, false)
	}
}

func (sp *Super) markTimerRunDispatchedLocked(trig *Trigger, workerName, summary string, now time.Time) {
	if trig == nil || strings.TrimSpace(workerName) == "" {
		return
	}
	sum := cleanTimerRunSummary(summary)
	sp.updateRunsForTriggerLocked(trig, func(run *TimerRun) bool {
		if run.Status != timerRunStatusRunning {
			return false
		}
		end := now
		run.Status, run.Worker, run.EndedAt = timerRunStatusDispatched, strings.TrimSpace(workerName), &end
		if sum != "" {
			run.Summary = sum
		}
		return true
	})
}

func (sp *Super) settleRunningTimerTriggersLocked(triggerIDs []string, status, summary string, now time.Time) {
	sp.settleRunningTimerTriggersWithLookupLocked(sp.findTriggerLocked, triggerIDs, status, summary, now)
}

func (sp *Super) settleRunningTimerTriggersWithLookupLocked(trigger func(string) *Trigger, triggerIDs []string, status, summary string, now time.Time) {
	if sp == nil || len(triggerIDs) == 0 {
		return
	}
	sum := cleanTimerRunSummary(summary)
	seen := make(map[string]bool, len(triggerIDs))
	for _, tid := range triggerIDs {
		tid = strings.TrimSpace(tid)
		if tid == "" || seen[tid] {
			continue
		}
		seen[tid] = true
		if trig := trigger(tid); trig != nil {
			sp.settleRunningTimerRunLocked(trig, status, sum, now)
		}
	}
}

func (sp *Super) settleRunningTimerRunLocked(trig *Trigger, status, summary string, now time.Time) {
	if isDreamSkillsTrigger(trig) {
		sp.settleDreamSkillsTriggerLocked(trig.ID, status, now)
		return
	}
	sp.updateRunsForTriggerLocked(trig, func(run *TimerRun) bool {
		if run.Status != timerRunStatusRunning {
			return false
		}
		end := now
		run.Status, run.EndedAt = status, &end
		if summary != "" {
			run.Summary = summary
		}
		return true
	})
}

// ignoreWorkerTriggerLocked closes the run when the trigger loses its final
// recipient. A run that already received a reply or was dispatched keeps it.
func (sp *Super) ignoreWorkerTriggerLocked(trig *Trigger, status, reason string, now time.Time) {
	trig.Status = "ignored"
	sp.settleRunningTimerRunLocked(trig, status, cleanTimerRunSummary(reason), now)
	sp.changedLocked()
}

func (sp *Super) routineRunsSnapshotLocked() map[string][]TimerRun {
	out := make(map[string][]TimerRun, 4)
	if sp == nil || sp.st == nil {
		return out
	}
	for i := range builtinTimerRegistry {
		def := &builtinTimerRegistry[i]
		if !def.IsRoutine {
			continue
		}
		if tm := sp.st.BuiltinTimers[def.Kind]; tm != nil && len(tm.Runs) > 0 {
			out[def.Kind] = cloneTimerRuns(tm.Runs)
		}
	}
	return out
}

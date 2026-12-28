package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustWriteFileWithMod(t *testing.T, path, content string, mod time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if !mod.IsZero() {
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
}

func routineTriggers(sp *Super, from string) []*Trigger {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	var out []*Trigger
	for _, t := range sp.st.Triggers {
		if from == "" || t.From == from {
			out = append(out, t)
		}
	}
	return out
}

func TestRoutinesSettingsAPIAndBackwardsCompat(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)

	// 1) GET /api/super/settings on fresh DB exposes all 4 official routines enabled with defaults,
	//    while zero-value Settings{}.effectiveRoutines() still treats nil pointers as disabled.
	{
		zm, zw, zs, zp := (Settings{}).effectiveRoutines()
		if zm.Enabled || zw.Enabled || zs.Enabled || zp.Enabled {
			t.Fatalf("nil routine pointers must remain disabled in effectiveRoutines(): mb=%+v wr=%+v sf=%+v pc=%+v", zm, zw, zs, zp)
		}
		if zp.IntervalHours != 4 {
			t.Fatalf("nil proactive_checkin fallback interval = %d, want 4", zp.IntervalHours)
		}
	}
	rec := call("GET", "/api/super/settings", nil)
	if rec.Code != 200 {
		t.Fatalf("GET /api/super/settings = %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Settings Settings `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Settings.MorningBrief == nil || !got.Settings.MorningBrief.Enabled || got.Settings.MorningBrief.At != "09:00" || got.Settings.MorningBrief.Day != "" {
		t.Fatalf("default morning_brief = %+v, want enabled 09:00", got.Settings.MorningBrief)
	}
	if got.Settings.WeeklyReview == nil || !got.Settings.WeeklyReview.Enabled || got.Settings.WeeklyReview.Day != "mon" || got.Settings.WeeklyReview.At != "09:00" {
		t.Fatalf("default weekly_review = %+v, want enabled mon 09:00", got.Settings.WeeklyReview)
	}
	if got.Settings.StaleFollow == nil || !got.Settings.StaleFollow.Enabled || got.Settings.StaleFollow.At != "17:30" || got.Settings.StaleFollow.Day != "" {
		t.Fatalf("default stale_follow = %+v, want enabled 17:30", got.Settings.StaleFollow)
	}
	if got.Settings.ProactiveCheckin == nil || !got.Settings.ProactiveCheckin.Enabled ||
		got.Settings.ProactiveCheckin.StartAt != "09:00" || got.Settings.ProactiveCheckin.EndAt != "22:00" ||
		got.Settings.ProactiveCheckin.IntervalHours != 4 || got.Settings.ProactiveCheckin.Prompt != "" {
		t.Fatalf("default proactive_checkin = %+v, want enabled 09:00-22:00 every 4h", got.Settings.ProactiveCheckin)
	}

	// 2) POST /api/super/settings saves and normalizes custom schedules (including malformed fallbacks).
	savePayload := map[string]any{
		"settings": map[string]any{
			"router_kind":   "claude",
			"worker_kind":   "claude",
			"worker_cwd":    "~",
			"notify_level":  "quiet",
			"reply_chars":   200,
			"morning_brief": map[string]any{"enabled": true, "at": "8:05", "day": "sun"},
			"weekly_review": map[string]any{"enabled": true, "day": "FRI", "at": "10:15"},
			"stale_follow":  map[string]any{"enabled": true, "at": "99:99"},
			"proactive_checkin": map[string]any{
				"enabled":        true,
				"start_at":       "8:30",
				"end_at":         "21:45",
				"interval_hours": 2,
				"prompt":         "  Focus on ready OKR items and release blockers.  ",
			},
		},
	}
	rec = call("POST", "/api/super/settings", savePayload)
	if rec.Code != 200 {
		t.Fatalf("POST /api/super/settings = %d: %s", rec.Code, rec.Body.String())
	}
	var saved struct {
		Settings Settings `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.Settings.MorningBrief.Enabled || saved.Settings.MorningBrief.At != "08:05" || saved.Settings.MorningBrief.Day != "" {
		t.Fatalf("saved morning_brief = %+v, want enabled 08:05 (no day)", saved.Settings.MorningBrief)
	}
	if !saved.Settings.WeeklyReview.Enabled || saved.Settings.WeeklyReview.Day != "fri" || saved.Settings.WeeklyReview.At != "10:15" {
		t.Fatalf("saved weekly_review = %+v, want enabled fri 10:15", saved.Settings.WeeklyReview)
	}
	if !saved.Settings.StaleFollow.Enabled || saved.Settings.StaleFollow.At != "17:30" {
		t.Fatalf("saved stale_follow = %+v, want enabled fallback 17:30", saved.Settings.StaleFollow)
	}
	if !saved.Settings.ProactiveCheckin.Enabled || saved.Settings.ProactiveCheckin.StartAt != "08:30" ||
		saved.Settings.ProactiveCheckin.EndAt != "21:45" || saved.Settings.ProactiveCheckin.IntervalHours != 2 ||
		saved.Settings.ProactiveCheckin.Prompt != "Focus on ready OKR items and release blockers." {
		t.Fatalf("saved proactive_checkin = %+v", saved.Settings.ProactiveCheckin)
	}

	// 2b) Inverted daytime window or out-of-range interval falls back safely to defaults.
	invalidWindowPayload := map[string]any{
		"settings": map[string]any{
			"router_kind":  "claude",
			"worker_kind":  "claude",
			"worker_cwd":   "~",
			"notify_level": "quiet",
			"reply_chars":  200,
			"proactive_checkin": map[string]any{
				"enabled":        true,
				"start_at":       "22:00",
				"end_at":         "09:00",
				"interval_hours": 99,
				"prompt":         "Focus on ready OKR items and release blockers.",
			},
		},
	}
	rec = call("POST", "/api/super/settings", invalidWindowPayload)
	if rec.Code != 200 {
		t.Fatalf("invalid window POST = %d: %s", rec.Code, rec.Body.String())
	}
	var afterInvalid struct {
		Settings Settings `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &afterInvalid); err != nil {
		t.Fatal(err)
	}
	if !afterInvalid.Settings.ProactiveCheckin.Enabled ||
		afterInvalid.Settings.ProactiveCheckin.StartAt != "09:00" ||
		afterInvalid.Settings.ProactiveCheckin.EndAt != "22:00" ||
		afterInvalid.Settings.ProactiveCheckin.IntervalHours != 4 {
		t.Fatalf("inverted proactive_checkin = %+v, want fallback 09:00-22:00 every 4h", afterInvalid.Settings.ProactiveCheckin)
	}

	// Restore custom proactive_checkin before legacy client test.
	if rec = call("POST", "/api/super/settings", savePayload); rec.Code != 200 {
		t.Fatalf("restore savePayload = %d", rec.Code)
	}

	// 3) Backwards compatibility: older client omitting routine fields must preserve saved configs.
	legacyPayload := map[string]any{
		"settings": map[string]any{
			"router_kind":  "claude",
			"worker_kind":  "claude",
			"worker_cwd":   "~",
			"notify_level": "normal",
			"reply_chars":  240,
			"dream_at":     "03:30",
		},
	}
	rec = call("POST", "/api/super/settings", legacyPayload)
	if rec.Code != 200 {
		t.Fatalf("legacy POST /api/super/settings = %d: %s", rec.Code, rec.Body.String())
	}
	var afterLegacy struct {
		Settings Settings `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &afterLegacy); err != nil {
		t.Fatal(err)
	}
	if !afterLegacy.Settings.MorningBrief.Enabled || afterLegacy.Settings.MorningBrief.At != "08:05" {
		t.Fatalf("legacy POST clobbered morning_brief: %+v", afterLegacy.Settings.MorningBrief)
	}
	if !afterLegacy.Settings.WeeklyReview.Enabled || afterLegacy.Settings.WeeklyReview.Day != "fri" {
		t.Fatalf("legacy POST clobbered weekly_review: %+v", afterLegacy.Settings.WeeklyReview)
	}
	if !afterLegacy.Settings.StaleFollow.Enabled || afterLegacy.Settings.StaleFollow.At != "17:30" {
		t.Fatalf("legacy POST clobbered stale_follow: %+v", afterLegacy.Settings.StaleFollow)
	}
	if !afterLegacy.Settings.ProactiveCheckin.Enabled || afterLegacy.Settings.ProactiveCheckin.StartAt != "08:30" ||
		afterLegacy.Settings.ProactiveCheckin.EndAt != "21:45" || afterLegacy.Settings.ProactiveCheckin.IntervalHours != 2 ||
		afterLegacy.Settings.ProactiveCheckin.Prompt != "Focus on ready OKR items and release blockers." {
		t.Fatalf("legacy POST clobbered proactive_checkin: %+v", afterLegacy.Settings.ProactiveCheckin)
	}

	// 4) Explicit disable persists across SQLite flush + reload.
	disablePayload := map[string]any{
		"settings": map[string]any{
			"router_kind":       "claude",
			"worker_kind":       "claude",
			"worker_cwd":        "~",
			"notify_level":      "normal",
			"reply_chars":       240,
			"morning_brief":     map[string]any{"enabled": false, "at": "08:05"},
			"proactive_checkin": map[string]any{"enabled": false, "start_at": "08:30", "end_at": "21:45", "interval_hours": 2, "prompt": "Focus on ready OKR items and release blockers."},
		},
	}
	if rec = call("POST", "/api/super/settings", disablePayload); rec.Code != 200 {
		t.Fatalf("disable POST = %d", rec.Code)
	}
	sp.flush()
	reloaded, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	mb, wr, sf, pc := reloaded.Settings.effectiveRoutines()
	if mb.Enabled || mb.At != "08:05" {
		t.Fatalf("reloaded morning_brief = %+v, want disabled 08:05", mb)
	}
	if !wr.Enabled || wr.Day != "fri" || wr.At != "10:15" {
		t.Fatalf("reloaded weekly_review = %+v, want enabled fri 10:15", wr)
	}
	if !sf.Enabled || sf.At != "17:30" {
		t.Fatalf("reloaded stale_follow = %+v, want enabled 17:30", sf)
	}
	if pc.Enabled || pc.StartAt != "08:30" || pc.EndAt != "21:45" || pc.IntervalHours != 2 || pc.Prompt != "Focus on ready OKR items and release blockers." {
		t.Fatalf("reloaded proactive_checkin = %+v, want disabled 08:30-21:45 every 2h", pc)
	}
}

func TestMorningBriefZeroTokenGateSignalsAndDedup(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("CST", 8*3600)
	sp, db, _ := newPendingTestEnv(t)

	// Explicitly disabled: even with open tasks at 09:05, must do nothing.
	sp.mu.Lock()
	sp.st.Settings.MorningBrief = &RoutineConfig{Enabled: false, At: "09:00"}
	sp.st.Settings.WeeklyReview = &RoutineConfig{Enabled: false, Day: "mon", At: "09:00"}
	sp.st.Settings.StaleFollow = &RoutineConfig{Enabled: false, At: "17:30"}
	sp.st.Settings.ProactiveCheckin = &RoutineConfig{Enabled: false, StartAt: "09:00", EndAt: "22:00", IntervalHours: 4}
	sp.mu.Unlock()
	day1 := time.Date(2026, 11, 23, 9, 5, 0, 0, loc)
	taskPath := filepath.Join(sp.memDir(), "tasks", "release-v1.md")
	mustWriteFileWithMod(t, taskPath, "# Release v1\n- finish checks\n", day1.Add(-2*time.Hour))
	sp.checkRoutinesAt(context.Background(), day1, nil, false)
	if ts := routineTriggers(sp, "routine:morning_brief"); len(ts) != 0 {
		t.Fatalf("disabled morning_brief unexpectedly triggered: %+v", ts)
	}

	// Enable morning_brief at 09:00, remove open task -> empty state must silently skip (0 tokens).
	_ = os.Remove(taskPath)
	sp.mu.Lock()
	sp.st.Settings.MorningBrief = &RoutineConfig{Enabled: true, At: "09:00"}
	sp.mu.Unlock()

	// Before scheduled minute (08:59): not evaluated yet.
	sp.checkRoutinesAt(context.Background(), time.Date(2026, 11, 23, 8, 59, 0, 0, loc), nil, false)
	if rs := sp.loadRoutineState(routineMorningBrief); rs.Date != "" {
		t.Fatalf("evaluated before scheduled time: %+v", rs)
	}

	// Past catchup window (12:01 = >3h after 09:00): does not fire.
	sp.checkRoutinesAt(context.Background(), time.Date(2026, 11, 23, 12, 1, 0, 0, loc), nil, false)
	if rs := sp.loadRoutineState(routineMorningBrief); rs.Date != "" {
		t.Fatalf("evaluated past catchup window: %+v", rs)
	}

	// At 09:01 with zero signals: silently skip and record date so it does not re-check today.
	sp.checkRoutinesAt(context.Background(), time.Date(2026, 11, 23, 9, 1, 0, 0, loc), nil, false)
	if ts := routineTriggers(sp, "routine:morning_brief"); len(ts) != 0 {
		t.Fatalf("empty state triggered morning_brief: %+v", ts)
	}
	if rs := sp.loadRoutineState(routineMorningBrief); rs.Date != "2026-11-23" || rs.Outcome != "skipped" {
		t.Fatalf("expected skipped state for 2026-11-23, got %+v", rs)
	}

	// Even if a task is created later on the same day (09:30), same-day dedup holds.
	mustWriteFileWithMod(t, taskPath, "# Release v1\n- open item\n", time.Date(2026, 11, 23, 9, 20, 0, 0, loc))
	sp.checkRoutinesAt(context.Background(), time.Date(2026, 11, 23, 9, 30, 0, 0, loc), nil, false)
	if ts := routineTriggers(sp, "routine:morning_brief"); len(ts) != 0 {
		t.Fatalf("same-day dedup failed after skip: %+v", ts)
	}

	// Day 2 (2026-11-24 09:05): signal (a) open task triggers morning brief once,
	// including today's scheduled custom timer and upgraded 4-part prompt rules.
	day2 := time.Date(2026, 11, 24, 9, 5, 0, 0, loc)
	sp.mu.Lock()
	sp.st.Timers = append(sp.st.Timers, &Timer{
		ID: "tm1", Spec: "daily 14:00", Text: "检查构建与回归进度", Enabled: true,
		NextRun: time.Date(2026, 11, 24, 14, 0, 0, 0, loc),
	})
	sp.mu.Unlock()
	// Defer while dreaming; do not skip or lose the day's run.
	sp.mu.Lock()
	sp.dream = &dreamRun{at: day2.Add(-5 * time.Minute)}
	sp.mu.Unlock()
	sp.checkRoutinesAt(context.Background(), day2, nil, false)
	if ts := routineTriggers(sp, "routine:morning_brief"); len(ts) != 0 {
		t.Fatalf("triggered while dreaming: %+v", ts)
	}
	sp.mu.Lock()
	sp.dream = nil
	sp.mu.Unlock()

	sp.checkRoutinesAt(context.Background(), day2.Add(time.Minute), nil, false)
	ts := routineTriggers(sp, "routine:morning_brief")
	if len(ts) != 1 {
		t.Fatalf("day2 open task triggers = %d, want 1", len(ts))
	}
	for _, want := range []string{
		"release-v1.md", "reply",
		"memory/notes/*.md", "memory/tasks/done/", "memory/messages.md",
		"14:00 检查构建与回归进度",
	} {
		if !strings.Contains(ts[0].Text, want) {
			t.Fatalf("morning brief trigger missing %q:\n%s", want, ts[0].Text)
		}
	}
	if strings.Contains(ts[0].Text, "Anti-duplicate `--opt` rule") {
		t.Fatalf("morning brief should not repeat legacy anti-duplicate --opt chant (covered by shared ROUTER.md pending-card rule):\n%s", ts[0].Text)
	}
	if ts[0].Source != "system" || ts[0].Thread != mainThread || strings.Contains(ts[0].Text, "5 行以内") {
		t.Fatalf("unexpected morning brief trigger: %+v", ts[0])
	}
	// Calling again same day (even after simulated Hub restart with fresh in-memory cache) must NOT double-fire.
	sp.flush()
	st2, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	restarted := &Super{s: sp.s, db: db, dir: sp.dir, st: st2, subs: map[chan struct{}]bool{}}
	restarted.checkRoutinesAt(context.Background(), day2.Add(15*time.Minute), nil, false)
	if got := routineTriggers(restarted, "routine:morning_brief"); len(got) != 1 {
		t.Fatalf("same-day dedup failed after restart: len=%d, want 1", len(got))
	}

	// Day 3 (2026-11-25 09:05): simulate Day 2's own morning brief reply at Day 2 09:06:20,
	// with open task removed and NO user/worker activity -> anti-self-echo must skip (0 tokens).
	_ = os.Remove(taskPath)
	sp.mu.Lock()
	sp.st.Timers = nil
	sp.st.Entries = append(sp.st.Entries, &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
		Text: "早安，昨晚进展汇总…", At: day2.Add(time.Minute + 20*time.Second),
	})
	sp.mu.Unlock()
	day3 := time.Date(2026, 11, 25, 9, 5, 0, 0, loc)
	sp.checkRoutinesAt(context.Background(), day3, nil, false)
	if got := routineTriggers(sp, "routine:morning_brief"); len(got) != 1 {
		t.Fatalf("self-echo caused unwanted morning brief on day3: len=%d", len(got))
	}
	if rs := sp.loadRoutineState(routineMorningBrief); rs.Date != "2026-11-25" || rs.Outcome != "skipped" {
		t.Fatalf("expected day3 skipped, got %+v", rs)
	}

	// Day 4 (2026-11-26 09:05): signal (b) recent 24h worker report triggers morning brief.
	day4 := time.Date(2026, 11, 26, 9, 5, 0, 0, loc)
	sp.mu.Lock()
	sp.st.Workers["nightly-bench"] = &Worker{
		Name: "nightly-bench", Label: "压测回归", Status: "done", Ended: true,
		CreatedAt: day4.Add(-8 * time.Hour), ReportAt: day4.Add(-7 * time.Hour),
	}
	sp.mu.Unlock()
	sp.checkRoutinesAt(context.Background(), day4, nil, false)
	if got := routineTriggers(sp, "routine:morning_brief"); len(got) != 2 {
		t.Fatalf("day4 worker report triggers = %d, want 2", len(got))
	} else if !strings.Contains(got[1].Text, "nightly-bench") {
		t.Fatalf("day4 trigger missing worker hint: %s", got[1].Text)
	}

	// Day 5 (2026-11-27 09:05): ordinary dream summary without explicit Attention: / 待关注：
	// markers stays silently skipped, even when prose mentions error/warning/anomaly words.
	day5 := time.Date(2026, 11, 27, 9, 5, 0, 0, loc)
	sp.mu.Lock()
	sp.st.Workers = map[string]*Worker{}
	sp.mu.Unlock()
	dreamsDir := filepath.Join(sp.routerDir(), "dreams")
	mustWriteFileWithMod(t, filepath.Join(dreamsDir, "2026-11-27-0400.md"),
		"精简了 instructions.md，归档 1 个已完成任务。\n\n- 巡检临时目录一切正常，回顾了昨天的超时报错与磁盘告警记录。\n\n## Code Guardrail TODOs\n- Repeated spawn error on bad flags: validate flags early.\n",
		day5.Add(-5*time.Hour))
	sp.checkRoutinesAt(context.Background(), day5, nil, false)
	if got := routineTriggers(sp, "routine:morning_brief"); len(got) != 2 {
		t.Fatalf("unmarked dream journal falsely triggered morning brief: len=%d", len(got))
	}

	// Day 6 (2026-11-28 09:05): signal (c) dream journal with explicit 待关注： marker triggers.
	day6 := time.Date(2026, 11, 28, 9, 5, 0, 0, loc)
	mustWriteFileWithMod(t, filepath.Join(dreamsDir, "2026-11-28-0400.md"),
		"整理了近期笔记并巡检运行环境。\n\n- 待关注：工作盘剩余空间不足 8%，存在 3 个孤儿临时目录。\n",
		day6.Add(-5*time.Hour))
	sp.checkRoutinesAt(context.Background(), day6, nil, false)
	if got := routineTriggers(sp, "routine:morning_brief"); len(got) != 3 {
		t.Fatalf("marked ZH dream journal did not trigger morning brief: len=%d", len(got))
	} else if !strings.Contains(got[2].Text, "dreams/2026-11-28-0400.md") || !strings.Contains(got[2].Text, "待关注：工作盘剩余空间不足 8%") {
		t.Fatalf("day6 trigger missing dream attention detail: %s", got[2].Text)
	}

	// Day 7 (2026-11-29 09:05): signal (c) dream journal with explicit Attention: marker triggers.
	day7 := time.Date(2026, 11, 29, 9, 5, 0, 0, loc)
	mustWriteFileWithMod(t, filepath.Join(dreamsDir, "2026-11-29-0400.md"),
		"Tidied notes and inspected workspace hygiene.\n\n- Attention: /data volume at 94% with 4 unmerged worktrees.\n",
		day7.Add(-5*time.Hour))
	sp.checkRoutinesAt(context.Background(), day7, nil, false)
	if got := routineTriggers(sp, "routine:morning_brief"); len(got) != 4 {
		t.Fatalf("marked EN dream journal did not trigger morning brief: len=%d", len(got))
	} else if !strings.Contains(got[3].Text, "dreams/2026-11-29-0400.md") || !strings.Contains(got[3].Text, "Attention: /data volume at 94%") {
		t.Fatalf("day7 trigger missing dream attention detail: %s", got[3].Text)
	}
}

func TestDreamAttentionLines(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "plain_summary_with_alarm_prose_stays_silent",
			body: strings.Join([]string{
				"精简了笔记并清理 2 个已合并 worktree。",
				"- 回顾了昨天的报错、超时、告警、磁盘空间不足、风险与 warning/error/failed/TODO ⚠。",
				"- 环境异常：无。",
				"- Anomaly: none.",
				"- Skills to fix: release-check (error handling).",
				"## Code Guardrail TODOs",
				"- Repeated CLI error on invalid flag: validate before dispatch.",
				"- Notes on Attention: nothing urgent here.",
			}, "\n"),
		},
		{
			name: "fenced_and_empty_markers_stay_silent",
			body: strings.Join([]string{
				"Regular nightly summary.",
				"```md",
				"- Attention: example inside code fence",
				"```",
				"~~~",
				"待关注：示例块内文本",
				"~~~",
				"- Attention:",
				"",
				"- Cleaned 1 stale socket.",
				"## Attention",
				"- Memory volume: up-front 4.2 KB / 10.0 KB; open tasks 0.",
			}, "\n"),
		},
		{
			name: "explicit_inline_markers_en_and_zh",
			body: strings.Join([]string{
				"整理了记忆并巡检环境。",
				"- Attention: /data disk is 94% full.",
				"> **待关注：** 有 2 个闲置计算节点待确认释放。",
				"* attention：unmerged worktree needs decision.",
				"- 待关注: 4th item capped out.",
			}, "\n"),
			want: []string{
				"Attention: /data disk is 94% full.",
				"待关注：** 有 2 个闲置计算节点待确认释放。",
				"attention：unmerged worktree needs decision.",
			},
		},
		{
			name: "explicit_section_and_block_markers",
			body: strings.Join([]string{
				"Tidied notes.",
				"## Attention",
				"- /var disk at 92%.",
				"- Memory volume: up-front 3.0 KB / 10.0 KB; open tasks 0.",
				"## Summary",
				"- Routine cleanup finished with 0 errors.",
				"- 待关注：",
				"  - 2 个临时分支未合入。",
				"",
				"- 普通总结行不应触发。",
			}, "\n"),
			want: []string{
				"/var disk at 92%.",
				"2 个临时分支未合入。",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := dreamAttentionLines(tc.body)
			if len(got) != len(tc.want) {
				t.Fatalf("dreamAttentionLines() = %q, want %q", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("hit[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestWeeklyReviewZeroTokenGateAndWeekday(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("CST", 8*3600)
	sp, _, _ := newPendingTestEnv(t)
	sp.mu.Lock()
	sp.st.Settings.WeeklyReview = &RoutineConfig{Enabled: true, Day: "wed", At: "09:30"}
	sp.mu.Unlock()

	// Tuesday 09:35: wrong weekday -> does not evaluate.
	tue := time.Date(2026, 11, 24, 9, 35, 0, 0, loc)
	mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "done", "ship-api.md"), "# Ship API\nDone.\n", tue.Add(-24*time.Hour))
	sp.checkRoutinesAt(context.Background(), tue, nil, false)
	if got := routineTriggers(sp, "routine:weekly_review"); len(got) != 0 {
		t.Fatalf("weekly_review fired on wrong weekday: %+v", got)
	}

	// Wednesday 09:35 with only an old done task (>7d) and a fresh open task (1d): silently skip (0 tokens).
	wed1 := time.Date(2026, 11, 25, 9, 35, 0, 0, loc)
	_ = os.Remove(filepath.Join(sp.memDir(), "tasks", "done", "ship-api.md"))
	mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "done", "ancient.md"), "# Old\nDone.\n", wed1.Add(-10*24*time.Hour))
	mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "fresh.md"), "# Fresh\nIn progress.\n", wed1.Add(-24*time.Hour))
	sp.checkRoutinesAt(context.Background(), wed1, nil, false)
	if got := routineTriggers(sp, "routine:weekly_review"); len(got) != 0 {
		t.Fatalf("weekly_review fired without recent done or >3d hanging task: %+v", got)
	}
	if rs := sp.loadRoutineState(routineWeeklyReview); rs.Date != "2026-11-25" || rs.Outcome != "skipped" {
		t.Fatalf("expected skipped state for wed1, got %+v", rs)
	}

	// Next Wednesday: recent done task (<7d) triggers weekly review!
	wed2 := time.Date(2026, 12, 2, 9, 35, 0, 0, loc)
	mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "done", "ship-search.md"), "# Ship Search\nMerged.\n", wed2.Add(-2*24*time.Hour))
	sp.checkRoutinesAt(context.Background(), wed2, nil, false)
	if got := routineTriggers(sp, "routine:weekly_review"); len(got) != 1 {
		t.Fatalf("wed2 recent done task triggers = %d, want 1", len(got))
	} else {
		for _, want := range []string{"ship-search.md", "memory/notes/*.md", ">7d stalled tasks", "stay silent"} {
			if !strings.Contains(got[0].Text, want) {
				t.Fatalf("weekly_review prompt missing %q:\n%s", want, got[0].Text)
			}
		}
	}

	// Next Wednesday: no recent done, but open task untouched >3 days triggers weekly review!
	wed3 := time.Date(2026, 12, 9, 9, 35, 0, 0, loc)
	_ = os.Remove(filepath.Join(sp.memDir(), "tasks", "done", "ship-search.md"))
	mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "stale-migration.md"), "# Migration\nBlocked.\n", wed3.Add(-5*24*time.Hour))
	sp.checkRoutinesAt(context.Background(), wed3, nil, false)
	if got := routineTriggers(sp, "routine:weekly_review"); len(got) != 2 {
		t.Fatalf("wed3 >3d hanging task triggers = %d, want 2", len(got))
	} else if !strings.Contains(got[1].Text, "stale-migration.md") {
		t.Fatalf("wed3 trigger missing hanging task: %s", got[1].Text)
	}
}

func TestStaleFollowZeroTokenGateAndDailySchedule(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("CST", 8*3600)
	sp, _, _ := newPendingTestEnv(t)
	sp.mu.Lock()
	sp.st.Settings.StaleFollow = &RoutineConfig{Enabled: true, At: "17:30"}
	sp.mu.Unlock()

	// Built-in stale_follow schedule is daily (matching morning_brief), including weekends.
	friEvening := time.Date(2026, 11, 27, 18, 0, 0, 0, loc)
	sp.mu.Lock()
	views := sp.builtinTimersSnapshotLocked(friEvening)
	sp.mu.Unlock()
	var staleView *BuiltinTimerView
	for i := range views {
		if views[i].Kind == routineStaleFollow {
			staleView = &views[i]
			break
		}
	}
	wantSatSlot := time.Date(2026, 11, 28, 17, 30, 0, 0, loc)
	if staleView == nil || staleView.Spec != "daily 17:30" || staleView.NextRun == nil || !staleView.NextRun.Equal(wantSatSlot) {
		t.Fatalf("stale_follow builtin view = %+v, want daily 17:30 next_run=%v", staleView, wantSatSlot)
	}

	// Saturday 17:35 with a stale pending option (>24h): fires normally on weekends too.
	sat := time.Date(2026, 11, 28, 17, 35, 0, 0, loc)
	sp.mu.Lock()
	staleOpt := &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
		Text: "要合并这个 PR 吗？", Options: []string{"合并", "先等等"},
		At: sat.Add(-30 * time.Hour),
	}
	sp.st.Entries = append(sp.st.Entries, staleOpt)
	sp.mu.Unlock()

	sp.checkRoutinesAt(context.Background(), sat, nil, false)
	if got := routineTriggers(sp, "routine:stale_follow"); len(got) != 1 {
		t.Fatalf("sat stale pending triggers = %d, want 1", len(got))
	} else {
		for _, want := range []string{staleOpt.ID, "topic ls --live", "topic close"} {
			if !strings.Contains(got[0].Text, want) {
				t.Fatalf("sat stale_follow trigger missing %q:\n%s", want, got[0].Text)
			}
		}
	}

	// Sunday 17:35 after resolving the stale item (zero stale work): silently skips (0 tokens).
	sun := sat.AddDate(0, 0, 1)
	sp.mu.Lock()
	sp.st.Dismissed[staleOpt.ID] = true
	sp.mu.Unlock()
	sp.checkRoutinesAt(context.Background(), sun, nil, false)
	if got := routineTriggers(sp, "routine:stale_follow"); len(got) != 1 {
		t.Fatalf("sun empty state triggered stale_follow: len=%d, want 1", len(got))
	}
	if rs := sp.loadRoutineState(routineStaleFollow); rs.Date != "2026-11-29" || rs.Outcome != "skipped" {
		t.Fatalf("expected skipped state for sun, got %+v", rs)
	}

	// Monday 17:35: only fresh items (<24h option, <48h task) -> silent skip!
	mon := time.Date(2026, 11, 30, 17, 35, 0, 0, loc)
	sp.mu.Lock()
	freshOpt := &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
		Text: "刚问的选项", Options: []string{"好", "不用"},
		At: mon.Add(-3 * time.Hour),
	}
	sp.st.Entries = append(sp.st.Entries, freshOpt)
	sp.mu.Unlock()
	mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "active-work.md"), "# Active\nMoving.\n", mon.Add(-12*time.Hour))

	sp.checkRoutinesAt(context.Background(), mon, nil, false)
	if got := routineTriggers(sp, "routine:stale_follow"); len(got) != 1 {
		t.Fatalf("stale_follow fired for fresh items: %+v", got)
	}
	if rs := sp.loadRoutineState(routineStaleFollow); rs.Date != "2026-11-30" || rs.Outcome != "skipped" {
		t.Fatalf("expected skipped state for mon, got %+v", rs)
	}

	// Tuesday 17:35: freshOpt is now 27h old (>24h, outside dup_opts.go's 30m window) ->
	// fires with the shared anti-duplicate card rule so it references the existing pending
	// card instead of blindly adding duplicate --opt buttons.
	tue := time.Date(2026, 12, 1, 17, 35, 0, 0, loc)
	sp.checkRoutinesAt(context.Background(), tue, nil, false)
	if got := routineTriggers(sp, "routine:stale_follow"); len(got) != 2 {
		t.Fatalf("tue stale pending triggers = %d, want 2", len(got))
	} else {
		for _, want := range []string{
			freshOpt.ID,
			"topic ls --live",
			"per item, cite open pending cards without duplicating `--opt`",
			"add `--opt` only if none",
			"reply",
			"stay silent if resolved",
		} {
			if !strings.Contains(got[1].Text, want) {
				t.Fatalf("stale_follow trigger missing %q:\n%s", want, got[1].Text)
			}
		}
		if strings.Contains(got[1].Text, `--opt "继续" --opt "延到明天" --opt "关掉"`) {
			t.Fatalf("stale_follow trigger should not hardcode rigid 3-button template:\n%s", got[1].Text)
		}
	}

	// Wednesday 17:35: dismiss pending item, active-work.md is now 60h untouched (>48h) -> fires!
	wed := time.Date(2026, 12, 2, 17, 35, 0, 0, loc)
	sp.mu.Lock()
	sp.st.Dismissed[freshOpt.ID] = true
	sp.mu.Unlock()
	sp.checkRoutinesAt(context.Background(), wed, nil, false)
	if got := routineTriggers(sp, "routine:stale_follow"); len(got) != 3 {
		t.Fatalf("wed >48h stale task triggers = %d, want 3", len(got))
	} else if !strings.Contains(got[2].Text, "active-work.md") {
		t.Fatalf("wed trigger missing stale task name: %s", got[2].Text)
	}
}

func TestFormatPendingSignalLineCapAndOldestFirst(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 17, 35, 0, 0, time.UTC)

	// 1) Unit test formatPendingSignalLine directly with 15 mixed opt/check items
	//    supplied newest-first (matching pendingForThread order): must cap at 12,
	//    keep the 12 oldest cards (earliest At) first without mutating caller slice.
	items := make([]PendingItem, 0, 15)
	for i := 15; i >= 1; i-- {
		kind := "opt"
		if i%3 == 1 {
			kind = "check"
		}
		items = append(items, PendingItem{
			ID:      fmt.Sprintf("e%d", i),
			Kind:    kind,
			Topic:   fmt.Sprintf("Topic %02d", i),
			Summary: fmt.Sprintf("Card %02d", i),
			At:      now.Add(-time.Duration(16-i) * 8 * time.Hour), // e1 oldest (120h), e15 newest (8h)
		})
	}
	firstBefore := items[0].ID
	line := formatPendingSignalLine(items)
	if items[0].ID != firstBefore {
		t.Fatalf("formatPendingSignalLine mutated caller slice: first=%q, want %q", items[0].ID, firstBefore)
	}
	if !strings.Contains(line, "当前已有独立待拍板/待确认卡片（15 项：") || !strings.Contains(line, " 等 15 项）") {
		t.Fatalf("expected 12-item clipped signal line for 15 items, got: %s", line)
	}
	prevPos := -1
	for i := 1; i <= 12; i++ {
		tok := fmt.Sprintf("e%d [Topic %02d]", i, i)
		pos := strings.Index(line, tok)
		if pos < 0 {
			t.Fatalf("oldest card %q missing from clipped line: %s", tok, line)
		}
		if pos <= prevPos {
			t.Fatalf("cards not ordered oldest-first around %q (pos=%d <= prev=%d): %s", tok, pos, prevPos, line)
		}
		prevPos = pos
	}
	for i := 13; i <= 15; i++ {
		tok := fmt.Sprintf("e%d [Topic %02d]", i, i)
		if strings.Contains(line, tok) {
			t.Fatalf("newest overflow card %q should have been clipped: %s", tok, line)
		}
	}

	// 2) End-to-end evalStaleFollowGate with 15 unanswered cards (pendingWithin7Days
	//    returns opt newest-first then check newest-first): oldest 6d check card must
	//    still appear in the top 12 instead of getting clipped by newer opt cards.
	sp, _, _ := newPendingTestEnv(t)
	sp.mu.Lock()
	var created []*Entry
	for i := 1; i <= 15; i++ {
		var opts []string
		check := false
		if i == 1 || i == 2 {
			check = true
		} else {
			opts = []string{"Proceed", "Wait"}
		}
		e := sp.addEntryReplyLocked("calico", mainThread, fmt.Sprintf("Decision #%02d?", i), "", "", nil, opts, check)
		e.Topic = fmt.Sprintf("Track %02d", i)
		e.At = now.Add(-time.Duration(16-i) * 9 * time.Hour) // #01 oldest (135h, check), #15 newest (9h, opt)
		created = append(created, e)
	}
	sp.changedLocked()
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}
	sig := sp.evalStaleFollowGate(now)
	if !sig.Fired {
		t.Fatalf("expected stale_follow to fire with 15 open cards")
	}
	joined := strings.Join(sig.Summary, "\n")
	if !strings.Contains(joined, "当前已有独立待拍板/待确认卡片（15 项：") || !strings.Contains(joined, " 等 15 项）") {
		t.Fatalf("stale_follow summary missing 12-item clipped pending line:\n%s", joined)
	}
	for i := 0; i < 12; i++ {
		want := fmt.Sprintf("%s [Track %02d]", created[i].ID, i+1)
		if !strings.Contains(joined, want) {
			t.Fatalf("oldest card %q clipped out of stale_follow summary:\n%s", want, joined)
		}
	}
	for i := 12; i < 15; i++ {
		unwanted := fmt.Sprintf("%s [Track %02d]", created[i].ID, i+1)
		if strings.Contains(joined, unwanted) {
			t.Fatalf("newest overflow card %q leaked past 12-card cap:\n%s", unwanted, joined)
		}
	}
}

func TestStaleFollowSilentTopicsRecentFirstAndCapped(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Date(2026, 12, 19, 17, 35, 0, 0, time.UTC)
	sp.nowFn = func() time.Time { return now }

	// Seed 7 unclosed silent named topics (all same priority tier): most recently
	// active 5 must appear first (avoiding 8-14d cold topics crowding out fresh 1-2d
	// stalls) and the 2 oldest cold topics must be clipped at 5.
	sp.mu.Lock()
	for i := 1; i <= 7; i++ {
		topic := fmt.Sprintf("Silent %02d", i)
		age := time.Duration(8-i) * 36 * time.Hour // Silent 01 oldest (252h), Silent 07 newest (36h)
		e := &Entry{
			ID: sp.st.nextID("e"), Role: "user", Thread: mainThread,
			Topic: topic, Text: "Paused thread", At: now.Add(-age),
		}
		sp.st.Entries = append(sp.st.Entries, e)
	}
	sp.changedLocked()
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	sig := sp.evalStaleFollowGate(now)
	if !sig.Fired {
		t.Fatal("expected stale_follow to fire for silent topics")
	}
	joined := strings.Join(sig.Summary, "\n")
	if !strings.Contains(joined, "未结案沉默近期话题（7 项）：") || !strings.Contains(joined, " 等 7 项") {
		t.Fatalf("expected 5-item clipped silent topics line, got:\n%s", joined)
	}
	prevPos := -1
	for i := 7; i >= 3; i-- {
		tok := fmt.Sprintf("[Silent %02d](#", i)
		pos := strings.Index(joined, tok)
		if pos < 0 {
			t.Fatalf("recent silent topic %q missing from summary:\n%s", tok, joined)
		}
		if pos <= prevPos {
			t.Fatalf("silent topics not ordered most-recent-first around %q:\n%s", tok, joined)
		}
		prevPos = pos
	}
	for i := 1; i <= 2; i++ {
		tok := fmt.Sprintf("[Silent %02d](#", i)
		if strings.Contains(joined, tok) {
			t.Fatalf("oldest cold silent topic %q leaked past 5-item cap:\n%s", tok, joined)
		}
	}

	// Pinning an older topic elevates it ahead of newer unpinned topics (Pinned > Unread > Progress > LatestAt.After).
	sp.mu.Lock()
	sp.st.PinnedTopics = []string{"Silent 01"}
	sp.changedLocked()
	sp.mu.Unlock()
	sigPinned := sp.evalStaleFollowGate(now)
	joinedPinned := strings.Join(sigPinned.Summary, "\n")
	posPinned := strings.Index(joinedPinned, "[Silent 01](#")
	posNewest := strings.Index(joinedPinned, "[Silent 07](#")
	if posPinned < 0 || posNewest < 0 || posPinned >= posNewest {
		t.Fatalf("pinned topic must rank ahead of newer unpinned topics:\n%s", joinedPinned)
	}
}

func TestStaleFollowStandingKeysAntiRepeatAndShrink(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("CST", 8*3600)
	env := newTopicPinTestEnv(t)
	sp := env.sp
	sp.mu.Lock()
	sp.st.Settings.StaleFollow = &RoutineConfig{Enabled: true, At: "17:30"}
	sp.mu.Unlock()

	day1 := time.Date(2026, 12, 10, 17, 35, 0, 0, loc)
	sp.nowFn = func() time.Time { return day1 }

	// Seed 1 stale >24h pending card, 1 silent topic (>24h), and 1 stale >48h open task.
	taskA := filepath.Join(sp.memDir(), "tasks", "alpha-track.md")
	mustWriteFileWithMod(t, taskA, "# Alpha\nWaiting.\n", day1.Add(-60*time.Hour))
	sp.mu.Lock()
	card1 := &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
		Topic: "Decision Track", Text: "Ship A or B?", Options: []string{"A", "B"},
		At: day1.Add(-30 * time.Hour),
	}
	silent1 := &Entry{
		ID: sp.st.nextID("e"), Role: "user", Thread: mainThread,
		Topic: "API Contract", Text: "Drafted notes", At: day1.Add(-36 * time.Hour),
	}
	sp.st.Entries = append(sp.st.Entries, card1, silent1)
	sp.changedLocked()
	sp.mu.Unlock()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	// 1) Day 1: first evaluation fires and records all standing keys (including
	//    the silent topic shadowed by card1 so dismissing card1 alone does not false-nag).
	sp.checkRoutinesAt(context.Background(), day1, nil, false)
	if got := routineTriggers(sp, "routine:stale_follow"); len(got) != 1 {
		t.Fatalf("day1 stale_follow triggers = %d, want 1", len(got))
	}
	wantKeys1 := []string{"pending:" + card1.ID, "task:stale:alpha-track.md", "topic:api contract", "topic:decision track"}
	if rs := sp.loadRoutineState(routineStaleFollow); rs.Outcome != "triggered" || !slices.Equal(rs.StandingKeys, wantKeys1) {
		t.Fatalf("day1 routine state = %+v, want triggered with keys %v", rs, wantKeys1)
	}

	// 2) Day 2: same items still stale, nothing new -> zero-token auto-skip, keys preserved.
	day2 := day1.AddDate(0, 0, 1)
	sp.nowFn = func() time.Time { return day2 }
	sp.checkRoutinesAt(context.Background(), day2, nil, false)
	if got := routineTriggers(sp, "routine:stale_follow"); len(got) != 1 {
		t.Fatalf("day2 unchanged stale items should skip, got %d triggers", len(got))
	}
	if rs := sp.loadRoutineState(routineStaleFollow); rs.Date != "2026-12-11" || rs.Outcome != "skipped" || !slices.Equal(rs.StandingKeys, wantKeys1) {
		t.Fatalf("day2 routine state = %+v, want skipped preserving keys %v", rs, wantKeys1)
	}

	// 3) Day 3: card1 dismissed & alpha-track removed; Decision Track remains unclosed (already shadowed)
	//    and API Contract remains silent (already seen) -> still zero-token skipped AND
	//    standingKeys shrinks out pending:card1 + task:stale:alpha-track.md via intersectStandingKeys!
	day3 := day1.AddDate(0, 0, 2)
	sp.nowFn = func() time.Time { return day3 }
	sp.mu.Lock()
	sp.st.Dismissed[card1.ID] = true
	sp.changedLocked()
	sp.mu.Unlock()
	_ = os.Remove(taskA)
	sp.checkRoutinesAt(context.Background(), day3, nil, false)
	if got := routineTriggers(sp, "routine:stale_follow"); len(got) != 1 {
		t.Fatalf("day3 partial resolution with no new blocker should skip, got %d triggers", len(got))
	}
	wantKeys3 := []string{"topic:api contract", "topic:decision track"}
	if rs := sp.loadRoutineState(routineStaleFollow); rs.Outcome != "skipped" || !slices.Equal(rs.StandingKeys, wantKeys3) {
		t.Fatalf("day3 routine state = %+v, want skipped shrunk keys %v", rs, wantKeys3)
	}

	// 4) Day 4: a brand-new >48h stale task appears -> unseen key re-fires and updates standingKeys!
	day4 := day1.AddDate(0, 0, 3)
	sp.nowFn = func() time.Time { return day4 }
	taskB := filepath.Join(sp.memDir(), "tasks", "beta-release.md")
	mustWriteFileWithMod(t, taskB, "# Beta\nBlocked.\n", day4.Add(-52*time.Hour))
	sp.checkRoutinesAt(context.Background(), day4, nil, false)
	if got := routineTriggers(sp, "routine:stale_follow"); len(got) != 2 {
		t.Fatalf("day4 new stale item should fire, got %d triggers", len(got))
	} else if !strings.Contains(got[1].Text, "beta-release.md") {
		t.Fatalf("day4 trigger missing new stale task:\n%s", got[1].Text)
	}
	wantKeys4 := []string{"task:stale:beta-release.md", "topic:api contract", "topic:decision track"}
	if rs := sp.loadRoutineState(routineStaleFollow); rs.Outcome != "triggered" || !slices.Equal(rs.StandingKeys, wantKeys4) {
		t.Fatalf("day4 routine state = %+v, want triggered keys %v", rs, wantKeys4)
	}

	// 5) Day 5: close both topics and remove beta-release -> skipped and keys shrink to empty.
	day5 := day1.AddDate(0, 0, 4)
	sp.nowFn = func() time.Time { return day5 }
	if _, err := sp.SetTopicClosed(context.Background(), "API Contract", true); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.SetTopicClosed(context.Background(), "Decision Track", true); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(taskB)
	sp.checkRoutinesAt(context.Background(), day5, nil, false)
	if got := routineTriggers(sp, "routine:stale_follow"); len(got) != 2 {
		t.Fatalf("day5 resolved state should skip, got %d triggers", len(got))
	}
	if rs := sp.loadRoutineState(routineStaleFollow); rs.Outcome != "skipped" || len(rs.StandingKeys) != 0 {
		t.Fatalf("day5 routine state = %+v, want skipped with empty keys", rs)
	}
}

func TestMorningWeeklySameSlotMergeAndDedup(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("CST", 8*3600)

	// 1) Same day & same clock (Mon 09:00), both enabled & both gates fire ->
	//    merged into ONE single routine:morning_weekly trigger, both marked triggered,
	//    restart does not double-fire, and Tuesday's morning anti-self-echo still holds.
	t.Run("both_fire_merged_into_single_trigger", func(t *testing.T) {
		t.Parallel()
		sp, db, _ := newPendingTestEnv(t)
		sp.mu.Lock()
		sp.st.Settings.MorningBrief = &RoutineConfig{Enabled: true, At: "09:00"}
		sp.st.Settings.WeeklyReview = &RoutineConfig{Enabled: true, Day: "mon", At: "09:00"}
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
			Text: "要不要切新方案？", Options: []string{"切", "维持现状"},
			At: time.Date(2026, 11, 22, 20, 0, 0, 0, loc),
		})
		sp.mu.Unlock()

		mon := time.Date(2026, 11, 23, 9, 5, 0, 0, loc)
		openTask := filepath.Join(sp.memDir(), "tasks", "long-track.md")
		doneTask := filepath.Join(sp.memDir(), "tasks", "done", "ship-index.md")
		mustWriteFileWithMod(t, openTask, "# Long Track\nWaiting on milestone 2.\n", mon.Add(-9*24*time.Hour))
		mustWriteFileWithMod(t, doneTask, "# Ship Index\nCompleted.\n", mon.Add(-2*24*time.Hour))

		sp.checkRoutinesAt(context.Background(), mon, nil, false)
		if got := routineTriggers(sp, "routine:morning_brief"); len(got) != 0 {
			t.Fatalf("expected 0 standalone morning_brief triggers when merged, got %d", len(got))
		}
		if got := routineTriggers(sp, "routine:weekly_review"); len(got) != 0 {
			t.Fatalf("expected 0 standalone weekly_review triggers when merged, got %d", len(got))
		}
		merged := routineTriggers(sp, "routine:morning_weekly")
		if len(merged) != 1 {
			t.Fatalf("merged routine:morning_weekly triggers = %d, want 1", len(merged))
		}
		for _, want := range []string{
			"Weekly Review + Morning Brief",
			"long-track.md", "ship-index.md",
			"not two messages",
			"memory/notes/*.md", "memory/messages.md",
		} {
			if !strings.Contains(merged[0].Text, want) {
				t.Fatalf("merged trigger missing %q:\n%s", want, merged[0].Text)
			}
		}
		if rs := sp.loadRoutineState(routineMorningBrief); rs.Date != "2026-11-23" || rs.Outcome != "triggered" {
			t.Fatalf("morning_brief state = %+v, want triggered on 2026-11-23", rs)
		}
		if rs := sp.loadRoutineState(routineWeeklyReview); rs.Date != "2026-11-23" || rs.Outcome != "triggered" {
			t.Fatalf("weekly_review state = %+v, want triggered on 2026-11-23", rs)
		}

		// Simulated Hub restart same morning must NOT fire merged or individual triggers again.
		sp.flush()
		st2, err := loadState(db, sp.dir)
		if err != nil {
			t.Fatal(err)
		}
		restarted := &Super{s: sp.s, db: db, dir: sp.dir, st: st2, subs: map[chan struct{}]bool{}}
		restarted.checkRoutinesAt(context.Background(), mon.Add(20*time.Minute), nil, false)
		if len(routineTriggers(restarted, "")) != 1 {
			t.Fatalf("same-day restart fired extra routine trigger: total=%d", len(routineTriggers(restarted, "")))
		}

		// Tuesday 09:05: clear open/done tasks & add Monday's reply echo -> anti-self-echo must skip.
		_ = os.Remove(openTask)
		_ = os.Remove(doneTask)
		sp.mu.Lock()
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
			Text: "周一综合周报与晨报…", At: mon.Add(30 * time.Second),
		})
		sp.mu.Unlock()
		tue := time.Date(2026, 11, 24, 9, 5, 0, 0, loc)
		sp.checkRoutinesAt(context.Background(), tue, nil, false)
		if got := routineTriggers(sp, "routine:morning_brief"); len(got) != 0 {
			t.Fatalf("tuesday anti-self-echo failed after monday merge: got %d", len(got))
		}
	})

	// 2) Same day & same clock, only morning fires (weekly gate silent) -> standalone morning_brief only.
	t.Run("same_slot_only_morning_fires", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := newPendingTestEnv(t)
		sp.mu.Lock()
		sp.st.Settings.MorningBrief = &RoutineConfig{Enabled: true, At: "09:00"}
		sp.st.Settings.WeeklyReview = &RoutineConfig{Enabled: true, Day: "mon", At: "09:00"}
		sp.mu.Unlock()
		mon := time.Date(2026, 11, 23, 9, 5, 0, 0, loc)
		// Fresh open task (12h old): triggers morning_brief, does NOT trigger weekly_review (<3d, no done).
		mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "fresh-task.md"), "# Fresh\nActive.\n", mon.Add(-12*time.Hour))

		sp.checkRoutinesAt(context.Background(), mon, nil, false)
		if len(routineTriggers(sp, "routine:morning_weekly")) != 0 {
			t.Fatalf("unexpected merged trigger when weekly gate was silent")
		}
		if len(routineTriggers(sp, "routine:morning_brief")) != 1 {
			t.Fatalf("expected 1 morning_brief trigger, got %d", len(routineTriggers(sp, "routine:morning_brief")))
		}
		if rs := sp.loadRoutineState(routineWeeklyReview); rs.Date != "2026-11-23" || rs.Outcome != "skipped" {
			t.Fatalf("expected weekly_review skipped, got %+v", rs)
		}
	})

	// 3) Same day & same clock, only weekly fires (recent 4-day-old done task, no 24h activity) -> standalone weekly_review only.
	t.Run("same_slot_only_weekly_fires", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := newPendingTestEnv(t)
		sp.mu.Lock()
		sp.st.Settings.MorningBrief = &RoutineConfig{Enabled: true, At: "09:00"}
		sp.st.Settings.WeeklyReview = &RoutineConfig{Enabled: true, Day: "mon", At: "09:00"}
		sp.mu.Unlock()
		mon := time.Date(2026, 11, 23, 9, 5, 0, 0, loc)
		mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "done", "midweek-done.md"), "# Done\nShipped.\n", mon.Add(-4*24*time.Hour))

		sp.checkRoutinesAt(context.Background(), mon, nil, false)
		if len(routineTriggers(sp, "routine:morning_weekly")) != 0 {
			t.Fatalf("unexpected merged trigger when morning gate was silent")
		}
		if len(routineTriggers(sp, "routine:weekly_review")) != 1 {
			t.Fatalf("expected 1 weekly_review trigger, got %d", len(routineTriggers(sp, "routine:weekly_review")))
		}
		if rs := sp.loadRoutineState(routineMorningBrief); rs.Date != "2026-11-23" || rs.Outcome != "skipped" {
			t.Fatalf("expected morning_brief skipped, got %+v", rs)
		}
	})

	// 4) Same day & same clock, neither fires -> 0 triggers, both skipped.
	t.Run("same_slot_neither_fires", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := newPendingTestEnv(t)
		sp.mu.Lock()
		sp.st.Settings.MorningBrief = &RoutineConfig{Enabled: true, At: "09:00"}
		sp.st.Settings.WeeklyReview = &RoutineConfig{Enabled: true, Day: "mon", At: "09:00"}
		sp.mu.Unlock()
		mon := time.Date(2026, 11, 23, 9, 5, 0, 0, loc)

		sp.checkRoutinesAt(context.Background(), mon, nil, false)
		if len(routineTriggers(sp, "")) != 0 {
			t.Fatalf("expected 0 triggers when both gates silent, got %d", len(routineTriggers(sp, "")))
		}
		if rs := sp.loadRoutineState(routineMorningBrief); rs.Outcome != "skipped" {
			t.Fatalf("morning_brief state = %+v, want skipped", rs)
		}
		if rs := sp.loadRoutineState(routineWeeklyReview); rs.Outcome != "skipped" {
			t.Fatalf("weekly_review state = %+v, want skipped", rs)
		}
	})

	// 5) Same day with DIFFERENT clocks (08:00 vs 10:00) -> fired independently, NOT merged.
	t.Run("different_clocks_stay_separate", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := newPendingTestEnv(t)
		sp.mu.Lock()
		sp.st.Settings.MorningBrief = &RoutineConfig{Enabled: true, At: "08:00"}
		sp.st.Settings.WeeklyReview = &RoutineConfig{Enabled: true, Day: "mon", At: "10:00"}
		sp.mu.Unlock()
		mon8 := time.Date(2026, 11, 23, 8, 5, 0, 0, loc)
		mon10 := time.Date(2026, 11, 23, 10, 5, 0, 0, loc)
		mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "steady.md"), "# Steady\nHanging.\n", mon8.Add(-5*24*time.Hour))

		sp.checkRoutinesAt(context.Background(), mon8, nil, false)
		sp.checkRoutinesAt(context.Background(), mon10, nil, false)
		if len(routineTriggers(sp, "routine:morning_weekly")) != 0 {
			t.Fatalf("different clocks must not merge")
		}
		if len(routineTriggers(sp, "routine:morning_brief")) != 1 || len(routineTriggers(sp, "routine:weekly_review")) != 1 {
			t.Fatalf("expected 1 morning_brief + 1 weekly_review, got morning=%d weekly=%d",
				len(routineTriggers(sp, "routine:morning_brief")), len(routineTriggers(sp, "routine:weekly_review")))
		}
	})
}

func TestProactiveCheckinWindowGateSilenceAndCustomPrompt(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("CST", 8*3600)
	sp, db, _ := newPendingTestEnv(t)

	okrPath := filepath.Join(sp.memDir(), "okr.md")
	day1 := time.Date(2026, 12, 3, 10, 0, 0, 0, loc)
	mustWriteFileWithMod(t, okrPath, "# Goals\n\n## O1 · Quality\n- `[ ]` **Ship mobile perf fix**：触发＝条件已就绪（索引合入后即可开工）。\n", day1.Add(-1*time.Hour))

	// 1) Explicitly disabled: even inside 09:00-22:00 with a ready OKR item, must do nothing.
	sp.mu.Lock()
	sp.st.Settings.MorningBrief = &RoutineConfig{Enabled: false, At: "09:00"}
	sp.st.Settings.WeeklyReview = &RoutineConfig{Enabled: false, Day: "mon", At: "09:00"}
	sp.st.Settings.StaleFollow = &RoutineConfig{Enabled: false, At: "17:30"}
	sp.st.Settings.ProactiveCheckin = &RoutineConfig{Enabled: false, StartAt: "09:00", EndAt: "22:00", IntervalHours: 4}
	sp.mu.Unlock()
	sp.checkRoutinesAt(context.Background(), day1, nil, false)
	if got := routineTriggers(sp, "routine:proactive_checkin"); len(got) != 0 {
		t.Fatalf("disabled proactive_checkin unexpectedly triggered: %+v", got)
	}

	// 2) Enable proactive_checkin (09:00-22:00, every 3h); outside daytime window must not evaluate.
	sp.mu.Lock()
	sp.st.Settings.ProactiveCheckin = &RoutineConfig{Enabled: true, StartAt: "09:00", EndAt: "22:00", IntervalHours: 3}
	sp.mu.Unlock()

	sp.checkRoutinesAt(context.Background(), time.Date(2026, 12, 3, 8, 59, 0, 0, loc), nil, false)
	sp.checkRoutinesAt(context.Background(), time.Date(2026, 12, 3, 22, 1, 0, 0, loc), nil, false)
	if got := routineTriggers(sp, "routine:proactive_checkin"); len(got) != 0 {
		t.Fatalf("proactive_checkin fired outside daytime window: %+v", got)
	}
	if rs := sp.loadRoutineState(routineProactiveCheckin); !rs.At.IsZero() {
		t.Fatalf("proactive_checkin should not evaluate outside window, got state %+v", rs)
	}

	// 3) First in-window tick anchors cooldown baseline without firing (0 tokens, no spurious runs).
	_ = os.Remove(okrPath)
	t0900 := time.Date(2026, 12, 3, 9, 0, 0, 0, loc)
	if proactiveDueAt(sp.st.Settings.ProactiveCheckin, routineState{}, t0900) {
		t.Fatalf("proactiveDueAt must return false when prev.At is zero")
	}
	sp.checkRoutinesAt(context.Background(), t0900, nil, false)
	if got := routineTriggers(sp, "routine:proactive_checkin"); len(got) != 0 {
		t.Fatalf("first in-window observation triggered proactive_checkin: %+v", got)
	}
	if rs := sp.loadRoutineState(routineProactiveCheckin); rs.Outcome != "baseline" || !rs.At.Equal(t0900) || len(rs.Runs) != 0 {
		t.Fatalf("expected baseline state at 09:00 with 0 runs, got %+v", rs)
	}

	// 4) Within 3h cooldown (11:30): even if ready OKR appears, does not re-evaluate until >=3h elapsed.
	mustWriteFileWithMod(t, okrPath, "# Goals\n\n## O1 · Quality\n- `[ ]` **Ship mobile perf fix**：触发＝条件已就绪。\n", time.Date(2026, 12, 3, 10, 30, 0, 0, loc))
	sp.checkRoutinesAt(context.Background(), time.Date(2026, 12, 3, 11, 30, 0, 0, loc), nil, false)
	if got := routineTriggers(sp, "routine:proactive_checkin"); len(got) != 0 {
		t.Fatalf("proactive_checkin bypassed 3h cooldown: %+v", got)
	}

	// 5) Defer while dreaming without losing the 12:00 sweep.
	t1200 := time.Date(2026, 12, 3, 12, 0, 0, 0, loc)
	sp.mu.Lock()
	sp.dream = &dreamRun{at: t1200.Add(-5 * time.Minute)}
	sp.mu.Unlock()
	sp.checkRoutinesAt(context.Background(), t1200, nil, false)
	if got := routineTriggers(sp, "routine:proactive_checkin"); len(got) != 0 {
		t.Fatalf("proactive_checkin fired while dreaming: %+v", got)
	}
	sp.mu.Lock()
	sp.dream = nil
	sp.mu.Unlock()

	// 6) At 12:00 (3h after 09:00 skip): ready OKR item triggers with generic open-source prompt.
	sp.checkRoutinesAt(context.Background(), t1200, nil, false)
	ts := routineTriggers(sp, "routine:proactive_checkin")
	if len(ts) != 1 {
		t.Fatalf("expected 1 proactive_checkin trigger at 12:00, got %d", len(ts))
	}
	for _, want := range []string{
		"[Official Routine · Proactive Check-in]",
		"Ship mobile perf fix",
		"memory/okr.md",
		"memory/tasks/*.md",
		"memory/messages.md",
		"reply",
		"--opt",
		"else silent",
	} {
		if !strings.Contains(ts[0].Text, want) {
			t.Fatalf("proactive_checkin prompt missing %q:\n%s", want, ts[0].Text)
		}
	}
	for _, forbidden := range []string{"Strict silence rule", "stay strictly silent"} {
		if strings.Contains(ts[0].Text, forbidden) {
			t.Fatalf("proactive_checkin default prompt retained overly strict phrase %q:\n%s", forbidden, ts[0].Text)
		}
	}
	if ts[0].Source != "system" || ts[0].Thread != mainThread || ts[0].From != "routine:proactive_checkin" {
		t.Fatalf("unexpected proactive_checkin trigger metadata: %+v", ts[0])
	}

	// 7) Simulated Hub restart 1h later (13:00) must respect persisted cooldown and NOT double-fire.
	sp.flush()
	st2, err := loadState(db, sp.dir)
	if err != nil {
		t.Fatal(err)
	}
	restarted := &Super{s: sp.s, db: db, dir: sp.dir, st: st2, subs: map[chan struct{}]bool{}}
	restarted.checkRoutinesAt(context.Background(), time.Date(2026, 12, 3, 13, 0, 0, 0, loc), nil, false)
	if got := routineTriggers(restarted, "routine:proactive_checkin"); len(got) != 1 {
		t.Fatalf("cooldown failed after restart: len=%d, want 1", len(got))
	}

	// 8) Strict silence / anti-repeat + anti-self-echo at 15:00:
	//    Calico replied at 12:01, nothing else changed, same OKR item is still ready -> MUST stay silent!
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries, &Entry{
		ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread,
		Text: "主动参谋建议：可以启动移动端性能修复。", At: t1200.Add(time.Minute),
	})
	sp.mu.Unlock()
	t1500 := time.Date(2026, 12, 3, 15, 0, 0, 0, loc)
	sp.checkRoutinesAt(context.Background(), t1500, nil, false)
	if got := routineTriggers(sp, "routine:proactive_checkin"); len(got) != 1 {
		t.Fatalf("anti-repeat / anti-self-echo failed at 15:00: len=%d, want 1", len(got))
	}
	if rs := sp.loadRoutineState(routineProactiveCheckin); rs.Outcome != "skipped" || !rs.At.Equal(t1500) || !rs.LastTriggeredAt.Equal(t1200) {
		t.Fatalf("expected silent skip preserving LastTriggeredAt=12:00, got %+v", rs)
	}

	// 9) At 18:00: a new open task has sat idle >24h -> unseen standing key fires a fresh check-in!
	t1800 := time.Date(2026, 12, 3, 18, 0, 0, 0, loc)
	idleTaskPath := filepath.Join(sp.memDir(), "tasks", "api-cleanup.md")
	mustWriteFileWithMod(t, idleTaskPath, "# API cleanup\n- Remove legacy flags\n", t1800.Add(-30*time.Hour))
	sp.checkRoutinesAt(context.Background(), t1800, nil, false)
	ts = routineTriggers(sp, "routine:proactive_checkin")
	if len(ts) != 2 {
		t.Fatalf("expected 2nd trigger for newly idle task at 18:00, got %d", len(ts))
	}
	if !strings.Contains(ts[1].Text, "api-cleanup.md") {
		t.Fatalf("18:00 trigger missing idle task name:\n%s", ts[1].Text)
	}

	// 10) At 21:00: worker completed at 19:30 + custom prompt + custom interval/window!
	t2100 := time.Date(2026, 12, 3, 21, 0, 0, 0, loc)
	sp.mu.Lock()
	sp.st.Settings.ProactiveCheckin = &RoutineConfig{
		Enabled:       true,
		StartAt:       "10:00",
		EndAt:         "21:30",
		IntervalHours: 2,
		Prompt:        "Prioritize open PR reviews and release readiness checks.",
	}
	sp.st.Workers["release-check"] = &Worker{
		Name: "release-check", Label: "发布回归", Status: "done", Ended: true,
		CreatedAt: t1800.Add(30 * time.Minute), ReportAt: t1800.Add(90 * time.Minute),
	}
	sp.mu.Unlock()
	sp.checkRoutinesAt(context.Background(), t2100, nil, false)
	ts = routineTriggers(sp, "routine:proactive_checkin")
	if len(ts) != 3 {
		t.Fatalf("expected 3rd trigger for recent worker completion at 21:00, got %d", len(ts))
	}
	for _, want := range []string{
		"Custom instructions:",
		"Prioritize open PR reviews and release readiness checks.",
		"release-check",
		"substantive new progress",
		"else silent",
	} {
		if !strings.Contains(ts[2].Text, want) {
			t.Fatalf("custom prompt trigger missing %q:\n%s", want, ts[2].Text)
		}
	}
	// Combined 6 routine templates + handoverPrompt must stay small, about 2.5 KB with the memory path.
	budgetNow := time.Date(2026, 12, 11, 9, 0, 0, 0, loc)
	routineAndHandoverBytes := len(buildProactiveCheckinPrompt("calico", budgetNow, "", nil)) +
		len(buildProactiveCheckinPrompt("calico", budgetNow, "X", nil)) +
		len(buildRoutinePrompt("calico", routineMorningBrief, budgetNow, nil)) +
		len(buildRoutinePrompt("calico", routineWeeklyReview, budgetNow, nil)) +
		len(buildRoutinePrompt("calico", routineStaleFollow, budgetNow, nil)) +
		len(buildCombinedMorningWeeklyPrompt("calico", budgetNow, nil, nil)) +
		len(sp.handoverPrompt(ctxUsage{Used: 120000, Window: 200000})) - len(sp.resolvedMemDir()) // as long as the machine's temporary directory
	if routineAndHandoverBytes > 2480 {
		t.Fatalf("briefing (6 templates) + handoverPrompt = %d B less its path, want <= 2480 B", routineAndHandoverBytes)
	}
	for _, forbidden := range []string{"Strict silence rule", "stay strictly silent"} {
		if strings.Contains(ts[2].Text, forbidden) {
			t.Fatalf("custom prompt retained overly strict phrase %q:\n%s", forbidden, ts[2].Text)
		}
	}

	// 11) Next day 09:30 is outside custom start_at 10:00 -> must NOT fire; 10:00 with external collab trigger fires!
	day2Early := time.Date(2026, 12, 4, 9, 30, 0, 0, loc)
	sp.mu.Lock()
	sp.st.Triggers = append(sp.st.Triggers, &Trigger{
		ID: sp.st.nextID("t"), Source: "github", Thread: "github:org/repo#42",
		From: "reviewer", Text: "PR review requested changes", At: day2Early.Add(-15 * time.Minute),
	})
	sp.mu.Unlock()
	sp.checkRoutinesAt(context.Background(), day2Early, nil, false)
	if got := routineTriggers(sp, "routine:proactive_checkin"); len(got) != 3 {
		t.Fatalf("custom start_at 10:00 violated at 09:30: len=%d, want 3", len(got))
	}
	day2Open := time.Date(2026, 12, 4, 10, 0, 0, 0, loc)
	sp.checkRoutinesAt(context.Background(), day2Open, nil, false)
	if got := routineTriggers(sp, "routine:proactive_checkin"); len(got) != 4 {
		t.Fatalf("expected 4th trigger at custom start_at 10:00 for github collab event, got %d", len(got))
	} else if !strings.Contains(got[3].Text, "外部协作") {
		t.Fatalf("collab trigger missing collaboration signal:\n%s", got[3].Text)
	}
}

func TestBuildProactiveCheckinPromptBalancedCadence(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 7, 14, 0, 0, 0, time.FixedZone("CST", 8*3600))
	signals := []string{
		"近期 worker 进展：api-fix[done]",
		"近期 worker 进展：api-fix[done]",
		"当前进行中任务（1 项）：release-check.md",
	}

	defPrompt := buildProactiveCheckinPrompt("", now, "", signals)
	if strings.Count(defPrompt, "近期 worker 进展：api-fix[done]") != 1 {
		t.Fatalf("duplicate signals were not compacted:\n%s", defPrompt)
	}
	for _, want := range []string{
		"`calico reply`",
		"memory/okr.md",
		"memory/tasks/*.md",
		"memory/messages.md",
		"substantive unraised progress",
		"blockers/stalled items",
		"concrete next steps",
		"else silent",
	} {
		if !strings.Contains(defPrompt, want) {
			t.Fatalf("default proactive prompt missing %q:\n%s", want, defPrompt)
		}
	}
	for _, forbidden := range []string{"Strict silence rule", "stay strictly silent", "ONLY when"} {
		if strings.Contains(defPrompt, forbidden) {
			t.Fatalf("default proactive prompt must not contain overly strict %q:\n%s", forbidden, defPrompt)
		}
	}

	customPrompt := buildProactiveCheckinPrompt("/usr/local/bin/calico", now, "Focus on release blockers and test flakes.", signals)
	for _, want := range []string{
		"Custom instructions:\nFocus on release blockers and test flakes.",
		"`/usr/local/bin/calico reply`",
		"per item: cite open pending cards; `--opt` only if none",
		"substantive new progress",
		"else silent",
	} {
		if !strings.Contains(customPrompt, want) {
			t.Fatalf("custom proactive prompt missing %q:\n%s", want, customPrompt)
		}
	}
	for _, forbidden := range []string{"Strict silence rule", "stay strictly silent", "ONLY when"} {
		if strings.Contains(customPrompt, forbidden) {
			t.Fatalf("custom proactive prompt must not contain overly strict %q:\n%s", forbidden, customPrompt)
		}
	}
}

// TestRoutinesSurface7DayOpenPendingCards verifies P1.3: open pending cards
// older than 24h (e.g. 72h, within the 7-day window) are surfaced in weekly
// review, morning brief (and combined morning+weekly), and proactive check-in
// signals so the router can cite them per item instead of duplicating --opt.
func TestRoutinesSurface7DayOpenPendingCards(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("CST", 8*3600)
	sp, _, _ := newPendingTestEnv(t)
	mon := time.Date(2026, 12, 7, 9, 5, 0, 0, loc)

	// Open task untouched for 4 days (>3d weekly threshold and >24h proactive threshold).
	taskDir := filepath.Join(sp.memDir(), "tasks")
	if err := os.MkdirAll(taskDir, 0o700); err != nil {
		t.Fatal(err)
	}
	taskPath := filepath.Join(taskDir, "migrate-db.md")
	if err := os.WriteFile(taskPath, []byte("# Migrate DB\n- [~] waiting on schema decision\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fourDaysAgo := mon.Add(-96 * time.Hour)
	if err := os.Chtimes(taskPath, fourDaysAgo, fourDaysAgo); err != nil {
		t.Fatal(err)
	}

	// Open pending card created 72h ago (> 24h pendingMaxAge, <= 7d).
	oldCard, warn := sp.Reply(mainThread, "是否切换新数据库 schema？", "", []string{"切换", "暂缓"})
	if warn != "" || oldCard == nil {
		t.Fatalf("Reply oldCard = (%+v, %q)", oldCard, warn)
	}
	sp.mu.Lock()
	oldCard.At = mon.Add(-72 * time.Hour)
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()

	// Weekly review gate must surface the 72h open pending card.
	weeklySig := sp.evalWeeklyReviewGate(mon)
	if !weeklySig.Fired || !strings.Contains(strings.Join(weeklySig.Summary, "\n"), oldCard.ID) {
		t.Fatalf("weekly review gate missed 72h open pending card %s: %+v", oldCard.ID, weeklySig)
	}
	// Morning brief gate (and therefore combined morning+weekly) must surface the 72h open pending card.
	morningSig := sp.evalMorningBriefGate(mon, time.Time{})
	if !morningSig.Fired || !strings.Contains(strings.Join(morningSig.Summary, "\n"), oldCard.ID) {
		t.Fatalf("morning brief gate missed 72h open pending card %s: %+v", oldCard.ID, morningSig)
	}
	// Proactive check-in gate must also surface the 72h open pending card.
	proSig, _ := sp.evalProactiveCheckinGate(mon, defaultProactiveCheckinConfig(), routineState{})
	if !proSig.Fired || !strings.Contains(strings.Join(proSig.Summary, "\n"), oldCard.ID) {
		t.Fatalf("proactive check-in gate missed 72h open pending card %s: %+v", oldCard.ID, proSig)
	}
	// Combined weekly+morning prompt includes the 72h card ID and per-item dedup guidance.
	combined := buildCombinedMorningWeeklyPrompt("calico", mon, morningSig.Summary, weeklySig.Summary)
	for _, want := range []string{oldCard.ID, "per item cite open pending cards", "`--opt` continue/close if none"} {
		if !strings.Contains(combined, want) {
			t.Fatalf("combined morning+weekly prompt missing %q:\n%s", want, combined)
		}
	}
}

func TestMorningBriefPureChatGate(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("CST", 8*3600)
	sp, _, _ := newPendingTestEnv(t)
	now := time.Date(2026, 12, 7, 9, 5, 0, 0, loc)

	// Empty workspace: silent skip.
	if sig := sp.evalMorningBriefGate(now, time.Time{}); sig.Fired {
		t.Fatalf("empty workspace must skip morning brief: %+v", sig)
	}

	// 1 casual greeting + Calico reply: must skip (no wake next morning after "你好").
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries,
		&Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Text: "你好", At: now.Add(-12 * time.Hour)},
		&Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Text: "你好，有什么可以帮你的？", At: now.Add(-12*time.Hour + 5*time.Second)},
	)
	sp.mu.Unlock()
	if sig := sp.evalMorningBriefGate(now, time.Time{}); sig.Fired {
		t.Fatalf("single casual user message must not fire morning brief: %+v", sig)
	}

	// 2 user messages + 2 Calico replies: still below pure-chat threshold (3).
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries,
		&Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Text: "测试一下", At: now.Add(-10 * time.Hour)},
		&Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Text: "收到。", At: now.Add(-10*time.Hour + 5*time.Second)},
	)
	sp.mu.Unlock()
	if sig := sp.evalMorningBriefGate(now, time.Time{}); sig.Fired {
		t.Fatalf("two user messages without substantive work must not fire morning brief: %+v", sig)
	}

	// 3rd user message within 24h: multi-turn conversation fires morning brief.
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries,
		&Entry{ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Text: "帮我看看下周排期", At: now.Add(-8 * time.Hour)},
	)
	sp.mu.Unlock()
	if sig := sp.evalMorningBriefGate(now, time.Time{}); !sig.Fired {
		t.Fatalf("three user messages within 24h should fire morning brief")
	}

	// Clear chat and verify substantive open task fires even with 0 human messages.
	sp.mu.Lock()
	sp.st.Entries = nil
	sp.mu.Unlock()
	mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "ship-v2.md"), "# Ship v2\n- verify release\n", now.Add(-2*time.Hour))
	if sig := sp.evalMorningBriefGate(now, time.Time{}); !sig.Fired {
		t.Fatalf("open task must fire morning brief even with 0 human messages")
	}
}

func TestProactiveCheckinDefaultOnGuardrails(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("CST", 8*3600)
	sp, _, _ := newPendingTestEnv(t)

	// Fresh install defaults: proactive_checkin is enabled with 4h interval (09:00-22:00).
	_, _, _, pc := sp.st.Settings.effectiveRoutines()
	if !pc.Enabled || pc.StartAt != "09:00" || pc.EndAt != "22:00" || pc.IntervalHours != 4 {
		t.Fatalf("default proactive_checkin = %+v, want enabled 09:00-22:00 4h", pc)
	}

	// Disable the other 3 routines here so assertions isolate proactive_checkin cleanly.
	sp.mu.Lock()
	sp.st.Settings.MorningBrief = &RoutineConfig{Enabled: false, At: "09:00"}
	sp.st.Settings.WeeklyReview = &RoutineConfig{Enabled: false, Day: "mon", At: "09:00"}
	sp.st.Settings.StaleFollow = &RoutineConfig{Enabled: false, At: "17:30"}
	sp.mu.Unlock()

	// Guardrail 1: even when a user sends first chat AND a ready OKR exists right at 10:00,
	// first in-window observation anchors baseline and MUST NOT wake immediately.
	t1000 := time.Date(2026, 12, 7, 10, 0, 0, 0, loc)
	okrPath := filepath.Join(sp.memDir(), "okr.md")
	mustWriteFileWithMod(t, okrPath, "# Goals\n\n## O1 · Launch\n- `[ ]` **Ship CLI v2**：触发＝条件已就绪。\n", t1000.Add(-10*time.Minute))
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries, &Entry{
		ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Text: "你好，刚装好 Calico", At: t1000,
	})
	sp.mu.Unlock()

	if proactiveDueAt(pc, routineState{}, t1000) {
		t.Fatalf("proactiveDueAt must return false when prev.At is zero")
	}
	sp.checkRoutinesAt(context.Background(), t1000, nil, false)
	if got := routineTriggers(sp, "routine:proactive_checkin"); len(got) != 0 {
		t.Fatalf("first chat must not immediately trigger proactive_checkin: %+v", got)
	}
	if rs := sp.loadRoutineState(routineProactiveCheckin); rs.Outcome != "baseline" || !rs.At.Equal(t1000) {
		t.Fatalf("expected baseline anchor at 10:00, got %+v", rs)
	}

	// Still inside 4h cooldown at 10:05 and 13:59 -> must NOT trigger.
	sp.checkRoutinesAt(context.Background(), t1000.Add(5*time.Minute), nil, false)
	sp.checkRoutinesAt(context.Background(), t1000.Add(4*time.Hour-time.Minute), nil, false)
	if got := routineTriggers(sp, "routine:proactive_checkin"); len(got) != 0 {
		t.Fatalf("proactive_checkin bypassed 4h baseline cooldown: %+v", got)
	}

	// Guardrail 2: remove OKR so only plain human chat exists -> at 14:00 (4h later) MUST skip (0 tokens).
	_ = os.Remove(okrPath)
	t1400 := t1000.Add(4 * time.Hour)
	sp.mu.Lock()
	for i := 1; i <= 5; i++ {
		sp.st.Entries = append(sp.st.Entries, &Entry{
			ID: sp.st.nextID("e"), Role: "user", Thread: mainThread, Text: "随便聊聊", At: t1000.Add(time.Duration(i) * 20 * time.Minute),
		})
	}
	sp.mu.Unlock()
	sp.checkRoutinesAt(context.Background(), t1400, nil, false)
	if got := routineTriggers(sp, "routine:proactive_checkin"); len(got) != 0 {
		t.Fatalf("pure chat without tasks/okr/workers/collab must not trigger proactive_checkin: %+v", got)
	}
	if rs := sp.loadRoutineState(routineProactiveCheckin); rs.Outcome != "skipped" || !rs.At.Equal(t1400) {
		t.Fatalf("expected skipped state at 14:00 for pure chat, got %+v", rs)
	}

	// Guardrail 3: substantive work signal (worker completion) fires cleanly after next 4h cooldown (18:00).
	t1800 := t1400.Add(4 * time.Hour)
	sp.mu.Lock()
	sp.st.Workers["build-check"] = &Worker{
		Name: "build-check", Label: "回归测试", Status: "done", Ended: true,
		CreatedAt: t1400.Add(30 * time.Minute), ReportAt: t1400.Add(45 * time.Minute),
	}
	sp.mu.Unlock()
	sp.checkRoutinesAt(context.Background(), t1800, nil, false)
	if got := routineTriggers(sp, "routine:proactive_checkin"); len(got) != 1 {
		t.Fatalf("expected 1 trigger at 18:00 for substantive worker signal, got %d", len(got))
	} else if !strings.Contains(got[0].Text, "build-check") {
		t.Fatalf("18:00 trigger missing worker detail:\n%s", got[0].Text)
	}
}

func TestDefaultRoutinesInitAndMigrationV1(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("CST", 8*3600)

	openFreshDB := func(t *testing.T) (*Super, string) {
		t.Helper()
		dir := t.TempDir()
		db, err := openDB(filepath.Join(dir, "herd.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		st, err := initState(db, dir, defaultSettings)
		if err != nil {
			t.Fatal(err)
		}
		srv := &Server{token: "test-tok", home: dir}
		sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
		return sp, dir
	}

	t.Run("fresh_empty_db_enables_all_four_and_empty_gates_skip", func(t *testing.T) {
		t.Parallel()
		sp, _ := openFreshDB(t)
		mb, wr, sf, pc := sp.st.Settings.effectiveRoutines()
		if !mb.Enabled || mb.At != "09:00" {
			t.Fatalf("fresh morning_brief = %+v, want enabled 09:00", mb)
		}
		if !wr.Enabled || wr.Day != "mon" || wr.At != "09:00" {
			t.Fatalf("fresh weekly_review = %+v, want enabled mon 09:00", wr)
		}
		if !sf.Enabled || sf.At != "17:30" {
			t.Fatalf("fresh stale_follow = %+v, want enabled 17:30", sf)
		}
		if !pc.Enabled || pc.StartAt != "09:00" || pc.EndAt != "22:00" || pc.IntervalHours != 4 {
			t.Fatalf("fresh proactive_checkin = %+v, want enabled 09:00-22:00 4h", pc)
		}
		if sp.st.Settings.DreamAt != "" {
			t.Fatalf("fresh dream_at = %q, want empty (default 04:00)", sp.st.Settings.DreamAt)
		}

		// Empty workspace: all 4 pure-Go gates skip 100% (0 tokens, 0 triggers).
		mon0905 := time.Date(2026, 12, 7, 9, 5, 0, 0, loc)
		mon1735 := time.Date(2026, 12, 7, 17, 35, 0, 0, loc)
		if sig := sp.evalMorningBriefGate(mon0905, time.Time{}); sig.Fired {
			t.Fatalf("empty fresh DB fired morning brief gate: %+v", sig)
		}
		if sig := sp.evalWeeklyReviewGate(mon0905); sig.Fired {
			t.Fatalf("empty fresh DB fired weekly review gate: %+v", sig)
		}
		if sig := sp.evalStaleFollowGate(mon1735); sig.Fired {
			t.Fatalf("empty fresh DB fired stale follow gate: %+v", sig)
		}
		if sig, _ := sp.evalProactiveCheckinGate(mon1735, pc, routineState{At: mon0905}); sig.Fired {
			t.Fatalf("empty fresh DB fired proactive check-in gate: %+v", sig)
		}
		sp.checkRoutinesAt(context.Background(), mon0905, nil, false)
		sp.checkRoutinesAt(context.Background(), mon1735, nil, false)
		if got := routineTriggers(sp, ""); len(got) != 0 {
			t.Fatalf("empty fresh DB must fire 0 triggers across all 4 routines, got %d: %+v", len(got), got)
		}
	})

	t.Run("legacy_nil_routines_remain_disabled_without_overwriting_settings", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		db, err := openDB(filepath.Join(dir, "herd.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()

		raw := `{"router_kind":"claude","worker_kind":"codex","worker_cwd":"~","notify_level":"quiet","reply_chars":200}`
		if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES('settings',?)`, raw); err != nil {
			t.Fatal(err)
		}
		st, err := initState(db, dir, func(string) Settings {
			t.Fatal("detector must not run on existing DB")
			return Settings{}
		})
		if err != nil {
			t.Fatal(err)
		}
		lm, lw, ls, lp := st.Settings.effectiveRoutines()
		if lm.Enabled || lw.Enabled || ls.Enabled || lp.Enabled {
			t.Fatalf("omitted legacy routine fields must stay disabled: mb=%+v wr=%+v sf=%+v pc=%+v", lm, lw, ls, lp)
		}
		if st.Settings.WorkerKind != "codex" {
			t.Fatalf("existing unrelated settings altered: %+v", st.Settings)
		}
	})

	t.Run("existing_customized_settings_preserved_losslessly", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		db, err := openDB(filepath.Join(dir, "herd.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()

		raw := `{"router_kind":"claude","worker_kind":"claude","worker_cwd":"~","notify_level":"quiet","reply_chars":200,"dream_at":"03:30","morning_brief":{"enabled":false,"at":"08:30"},"weekly_review":{"enabled":true,"day":"fri","at":"10:15"},"stale_follow":{"enabled":false,"at":"18:00"},"proactive_checkin":{"enabled":true,"start_at":"10:00","end_at":"20:00","interval_hours":3,"prompt":"Only review open PRs"}}`
		if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES('settings',?)`, raw); err != nil {
			t.Fatal(err)
		}

		st, err := initState(db, dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		mb, wr, sf, pc := st.Settings.effectiveRoutines()
		if mb.Enabled || mb.At != "08:30" {
			t.Fatalf("customized disabled morning_brief altered: %+v", mb)
		}
		if !wr.Enabled || wr.Day != "fri" || wr.At != "10:15" {
			t.Fatalf("customized weekly_review altered: %+v", wr)
		}
		if sf.Enabled || sf.At != "18:00" {
			t.Fatalf("customized disabled stale_follow altered: %+v", sf)
		}
		if !pc.Enabled || pc.StartAt != "10:00" || pc.EndAt != "20:00" || pc.IntervalHours != 3 || pc.Prompt != "Only review open PRs" {
			t.Fatalf("customized proactive_checkin altered: %+v", pc)
		}
		if st.Settings.DreamAt != "03:30" {
			t.Fatalf("customized dream_at altered: %q", st.Settings.DreamAt)
		}
	})

	t.Run("legacy_kv_routine_state_and_dream_migrate_losslessly_into_builtin_timers", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		db, err := openDB(filepath.Join(dir, "herd.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()

		now := time.Date(2026, 12, 10, 14, 0, 0, 0, loc)
		at := now.Add(-2 * time.Hour)
		legacyRS := routineState{
			Date:            "2026-12-10",
			Outcome:         "triggered",
			At:              at,
			LastTriggeredAt: at,
			StandingKeys:    []string{"task:idle:a.md"},
			Runs: []TimerRun{
				{TriggerID: "t99", FiredAt: at, EndedAt: &at, Status: timerRunStatusReplied, Summary: "晨报摘要", EntryID: "e50"},
			},
		}
		b, _ := json.Marshal(legacyRS)
		if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES(?,?)`, routineKVPrefix+routineProactiveCheckin, string(b)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES('last_dream',?)`, at.Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES(?,?)`, lastDreamOutcomeKVKey, "ok"); err != nil {
			t.Fatal(err)
		}

		st, err := initState(db, dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		pcTm := st.BuiltinTimers[routineProactiveCheckin]
		if pcTm == nil || pcTm.ID != builtinTimerID(routineProactiveCheckin) || !pcTm.Builtin ||
			pcTm.LastDate != "2026-12-10" || pcTm.LastOutcome != "triggered" ||
			len(pcTm.StandingKeys) != 1 || pcTm.StandingKeys[0] != "task:idle:a.md" ||
			len(pcTm.Runs) != 1 || pcTm.Runs[0].EntryID != "e50" {
			t.Fatalf("proactive_checkin migration mismatch: %+v", pcTm)
		}
		dreamTm := st.BuiltinTimers[routineDream]
		if dreamTm == nil || dreamTm.LastOutcome != "ok" || dreamTm.LastRun == nil {
			t.Fatalf("dream legacy seed mismatch: %+v", dreamTm)
		}
		// Custom timers slice stays unaffected by built-in rows.
		if len(st.Timers) != 0 {
			t.Fatalf("builtin timers must not pollute custom st.Timers: %+v", st.Timers)
		}
		// Reopen DB: migrated row loads cleanly straight from SQLite timers table.
		reloaded, err := loadState(db, dir)
		if err != nil {
			t.Fatal(err)
		}
		if reloaded.BuiltinTimers[routineProactiveCheckin] == nil || len(reloaded.BuiltinTimers[routineProactiveCheckin].Runs) != 1 {
			t.Fatalf("reloaded builtin timer missing runs: %+v", reloaded.BuiltinTimers[routineProactiveCheckin])
		}
	})

	t.Run("builtin_timers_api_includes_dream_and_blocks_delete", func(t *testing.T) {
		t.Parallel()
		sp, _, call := newPendingTestEnv(t)
		now := time.Date(2026, 12, 10, 4, 15, 0, 0, loc)
		sp.recordDreamRun(now, "ok", "整理了 3 篇记忆")

		rec := call("GET", "/api/super/timers", nil)
		if rec.Code != 200 {
			t.Fatalf("GET /api/super/timers = %d: %s", rec.Code, rec.Body.String())
		}
		var out struct {
			Timers        []Timer               `json:"timers"`
			BuiltinTimers []BuiltinTimerView    `json:"builtin_timers"`
			RoutineRuns   map[string][]TimerRun `json:"routine_runs"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.BuiltinTimers) != len(builtinTimerRegistry) {
			t.Fatalf("builtin_timers len = %d, want %d", len(out.BuiltinTimers), len(builtinTimerRegistry))
		}
		var dreamView *BuiltinTimerView
		for i := range out.BuiltinTimers {
			if out.BuiltinTimers[i].Kind == routineDream {
				dreamView = &out.BuiltinTimers[i]
			}
		}
		if dreamView == nil || !dreamView.Enabled || dreamView.Spec != "daily 04:00" ||
			dreamView.LastOutcome != "ok" || len(dreamView.Runs) != 1 || dreamView.Runs[0].Summary != "整理了 3 篇记忆" {
			t.Fatalf("dream builtin_timers entry mismatch: %+v", dreamView)
		}

		delRec := call("POST", "/api/super/timers/"+builtinTimerID(routineMorningBrief)+"/delete", nil)
		if delRec.Code != 400 {
			t.Fatalf("deleting built-in timer should return 400, got %d: %s", delRec.Code, delRec.Body.String())
		}
	})

	t.Run("proactive_checkin_next_run_keeps_timers_etag_stable_in_window", func(t *testing.T) {
		t.Parallel()
		sp, _, _ := newPendingTestEnv(t)
		var clockMu sync.Mutex
		cur := time.Date(2026, 12, 10, 12, 30, 0, 123456, loc)
		setClock := func(ts time.Time) {
			clockMu.Lock()
			cur = ts
			clockMu.Unlock()
		}
		sp.nowFn = func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			out := cur
			cur = cur.Add(25 * time.Millisecond)
			return out
		}
		mux := http.NewServeMux()
		sp.s.superRoutes(mux)

		fetchTimersAndCheckETag := func(label string) *time.Time {
			t.Helper()
			r1 := httptest.NewRequest("GET", "/api/super/timers?ended_limit=0", nil)
			r1.Header.Set("Authorization", "Bearer "+sp.s.token)
			w1 := httptest.NewRecorder()
			mux.ServeHTTP(w1, r1)
			et := w1.Header().Get("ETag")
			if w1.Code != http.StatusOK || et == "" {
				t.Fatalf("%s: expected 200+ETag, got %d etag=%q", label, w1.Code, et)
			}
			var out struct {
				BuiltinTimers []BuiltinTimerView `json:"builtin_timers"`
			}
			if err := json.Unmarshal(w1.Body.Bytes(), &out); err != nil {
				t.Fatalf("%s: unmarshal timers: %v", label, err)
			}
			var nextRun *time.Time
			for _, bt := range out.BuiltinTimers {
				if bt.Kind == routineProactiveCheckin {
					nextRun = bt.NextRun
					break
				}
			}
			r2 := httptest.NewRequest("GET", "/api/super/timers?ended_limit=0", nil)
			r2.Header.Set("Authorization", "Bearer "+sp.s.token)
			r2.Header.Set("If-None-Match", et)
			w2 := httptest.NewRecorder()
			mux.ServeHTTP(w2, r2)
			if w2.Code != http.StatusNotModified {
				t.Fatalf("%s: expected 304 on matching ETag across advancing clock, got %d", label, w2.Code)
			}
			return nextRun
		}

		// Case 1: unanchored proactive_checkin inside [09:00, 22:00] window.
		if nr := fetchTimersAndCheckETag("unanchored_in_window"); nr != nil {
			t.Fatalf("unanchored_in_window: expected nil next_run, got %v", nr)
		}

		// Case 2: overdue same-day proactive_checkin (LastRun 08:00 + 4h = 12:00 < now 12:30)
		// must advance to the next boundary >= now (16:00) while keeping ETag 304 stable.
		sp.mu.Lock()
		lastSameDay := time.Date(2026, 12, 10, 8, 0, 0, 0, loc)
		tm := sp.ensureBuiltinTimerLocked(routineProactiveCheckin)
		tm.LastRun = &lastSameDay
		sp.mu.Unlock()
		wantSameDay := time.Date(2026, 12, 10, 16, 0, 0, 0, loc)
		if nr := fetchTimersAndCheckETag("overdue_in_window"); nr == nil || !nr.Equal(wantSameDay) || nr.Before(time.Date(2026, 12, 10, 12, 30, 0, 0, loc)) {
			t.Fatalf("overdue_in_window: next_run = %v, want %v (>= now)", nr, wantSameDay)
		}

		// Case 3: cross-day proactive_checkin (LastRun yesterday 18:00, now today 12:30)
		// must NOT return yesterday 22:00; advances from today's 09:00 window start to 13:00.
		sp.mu.Lock()
		lastYesterday := time.Date(2026, 12, 9, 18, 0, 0, 0, loc)
		tm.LastRun = &lastYesterday
		sp.mu.Unlock()
		setClock(time.Date(2026, 12, 10, 12, 30, 0, 123456, loc))
		wantCrossDay := time.Date(2026, 12, 10, 13, 0, 0, 0, loc)
		if nr := fetchTimersAndCheckETag("cross_day_in_window"); nr == nil || !nr.Equal(wantCrossDay) {
			t.Fatalf("cross_day_in_window: next_run = %v, want %v", nr, wantCrossDay)
		}

		// Case 4: overdue near end of window (now 21:30, end 22:00, LastRun 08:30 -> next boundary 24:30 > end)
		// rolls over cleanly to tomorrow 09:00 (>= now) with stable ETag.
		sp.mu.Lock()
		lastMorning := time.Date(2026, 12, 10, 8, 30, 0, 0, loc)
		tm.LastRun = &lastMorning
		sp.mu.Unlock()
		setClock(time.Date(2026, 12, 10, 21, 30, 0, 0, loc))
		wantTomorrow := time.Date(2026, 12, 11, 9, 0, 0, 0, loc)
		if nr := fetchTimersAndCheckETag("missed_window_rollover"); nr == nil || !nr.Equal(wantTomorrow) {
			t.Fatalf("missed_window_rollover: next_run = %v, want %v", nr, wantTomorrow)
		}

		// Case 5: concurrent GET /api/super/timers under -race sees zero clock races and >= now.
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				req := httptest.NewRequest("GET", "/api/super/timers?ended_limit=0", nil)
				req.Header.Set("Authorization", "Bearer "+sp.s.token)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Errorf("concurrent GET /api/super/timers = %d", rec.Code)
				}
			}()
		}
		wg.Wait()
	})
}

func TestManualBuiltinRoutineRunAPIAndCLI(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("CST", 8*3600)
	sp, _, _ := newPendingTestEnv(t)
	now := time.Date(2026, 12, 19, 10, 15, 0, 0, loc) // outside 17:30 stale_follow window
	sp.nowFn = func() time.Time { return now }

	auths := newAuth(sp.db, sp.s.token)
	sp.s.auths = auths
	sp.s.sup = sp
	mux := http.NewServeMux()
	sp.s.superRoutes(mux)

	mCode, _ := auths.newCode("machine")
	_, machineToken, err := auths.redeem(mCode, "machine", "mac-node", "darwin")
	if err != nil {
		t.Fatal(err)
	}

	callWithToken := func(token, method, path string, body any) *httptest.ResponseRecorder {
		var rd *bytes.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 1) Auth & pairedDeviceAllowed whitelist: unauthenticated -> 401; machine & owner -> 200.
	if rec := callWithToken("", http.MethodPost, "/api/super/timers/stale_follow/run", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /run = %d, want 401", rec.Code)
	}
	recMachineSkip := callWithToken(machineToken, http.MethodPost, "/api/super/timers/stale_follow/run", nil)
	if recMachineSkip.Code != http.StatusOK {
		t.Fatalf("paired machine POST /run = %d: %s", recMachineSkip.Code, recMachineSkip.Body.String())
	}
	var skipOut BuiltinRoutineRunResult
	if err := json.Unmarshal(recMachineSkip.Body.Bytes(), &skipOut); err != nil {
		t.Fatalf("decode skipOut: %v (%s)", err, recMachineSkip.Body.String())
	}
	if !skipOut.OK || !skipOut.Skipped || skipOut.Status != timerRunStatusSkipped || skipOut.Reason != "no_signals" || skipOut.ID != builtinTimerID(routineStaleFollow) {
		t.Fatalf("zero-signal skip result = %+v", skipOut)
	}
	if got := routineTriggers(sp, "routine:stale_follow"); len(got) != 0 {
		t.Fatalf("zero-signal skipped manual run unexpectedly enqueued trigger: %+v", got)
	}
	if rs := sp.loadRoutineState(routineStaleFollow); rs.Date != "" || len(rs.Runs) != 0 {
		t.Fatalf("zero-signal skipped manual run mutated routine state: %+v", rs)
	}

	// 2) Zero signals with force:true enqueues a real trigger and records a run without dirtying LastDate.
	recForce := callWithToken(sp.s.token, http.MethodPost, "/api/super/timers/routine:morning_brief/run", map[string]any{"force": true})
	if recForce.Code != http.StatusOK {
		t.Fatalf("forced morning_brief POST /run = %d: %s", recForce.Code, recForce.Body.String())
	}
	var forceOut BuiltinRoutineRunResult
	if err := json.Unmarshal(recForce.Body.Bytes(), &forceOut); err != nil {
		t.Fatal(err)
	}
	if !forceOut.OK || forceOut.Skipped || !forceOut.Forced || forceOut.Status != "triggered" || forceOut.TriggerID == "" {
		t.Fatalf("forced run result = %+v", forceOut)
	}
	if rs := sp.loadRoutineState(routineMorningBrief); rs.Date != "" || len(rs.Runs) != 1 || rs.Runs[0].TriggerID != forceOut.TriggerID {
		t.Fatalf("forced manual run state = %+v, want empty LastDate + 1 run %q", rs, forceOut.TriggerID)
	}

	// 3) Invalid / unsupported timer IDs return clear 400/404 errors.
	sp.mu.Lock()
	sp.st.Timers = append(sp.st.Timers, &Timer{ID: "m1", Spec: "in 1h", Text: "custom", Enabled: true, NextRun: now.Add(time.Hour)})
	sp.mu.Unlock()
	for _, tc := range []struct {
		id   string
		want int
	}{
		{"dream", http.StatusBadRequest},
		{"builtin:dream", http.StatusBadRequest},
		{"m1", http.StatusBadRequest},
		{"nonexistent", http.StatusNotFound},
	} {
		rec := callWithToken(sp.s.token, http.MethodPost, "/api/super/timers/"+tc.id+"/run", nil)
		if rec.Code != tc.want {
			t.Fatalf("POST /api/super/timers/%s/run = %d, want %d (%s)", tc.id, rec.Code, tc.want, rec.Body.String())
		}
	}

	// 4) Seed signals for stale_follow, weekly_review, and proactive_checkin; also simulate
	//    stale_follow already ran today AND recorded the exact same standingKeys.
	mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "tasks", "stuck-job.md"), "# Stuck\nNeeds eyes.\n", now.Add(-96*time.Hour))
	mustWriteFileWithMod(t, filepath.Join(sp.memDir(), "okr.md"), "# OKR\n- `[ ]` **Ship Q4**：触发＝条件已就绪。\n", now.Add(-2*time.Hour))
	sp.mu.Lock()
	sp.st.Settings.StaleFollow = &RoutineConfig{Enabled: true, At: "17:30"}
	sp.st.Settings.ProactiveCheckin = &RoutineConfig{Enabled: true, StartAt: "09:00", EndAt: "22:00", IntervalHours: 4, Prompt: "Focus on P0 blockers."}
	sp.recordBuiltinEvalLocked(routineStaleFollow, "2026-12-19", "triggered", now.Add(-time.Hour), nil, false, []string{"task:stale:stuck-job.md"}, true)
	sp.recordBuiltinEvalLocked(routineProactiveCheckin, "2026-12-19", "triggered", now.Add(-time.Hour), nil, true, []string{"okr:ready:Ship Q4", "task:idle:stuck-job.md"}, true)
	sp.mu.Unlock()

	// Manual run must bypass schedule window, LastDate==today, and standingKeys dedup!
	for _, tc := range []struct {
		id       string
		wantKind string
		wantText string
	}{
		{"routine:stale_follow", routineStaleFollow, "stuck-job.md"},
		{"builtin:weekly_review", routineWeeklyReview, "stuck-job.md"},
		{"proactive_checkin", routineProactiveCheckin, "Focus on P0 blockers."},
	} {
		rec := callWithToken(sp.s.token, http.MethodPost, "/api/super/timers/"+tc.id+"/run", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /run %s = %d: %s", tc.id, rec.Code, rec.Body.String())
		}
		var out BuiltinRoutineRunResult
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if !out.OK || out.Skipped || out.Kind != tc.wantKind || out.TriggerID == "" || len(out.Signals) == 0 {
			t.Fatalf("manual run %s result = %+v", tc.id, out)
		}
		trigs := routineTriggers(sp, "routine:"+tc.wantKind)
		if len(trigs) == 0 || trigs[len(trigs)-1].ID != out.TriggerID || !strings.Contains(trigs[len(trigs)-1].Text, tc.wantText) {
			t.Fatalf("manual run %s trigger mismatch: %+v", tc.id, trigs)
		}
	}

	// Verify GET /api/super/timers exposes the recorded manual run history while preserving LastDate/StandingKeys.
	recList := callWithToken(sp.s.token, http.MethodGet, "/api/super/timers", nil)
	if recList.Code != http.StatusOK {
		t.Fatalf("GET /api/super/timers = %d", recList.Code)
	}
	var listResp struct {
		RoutineRuns map[string][]TimerRun `json:"routine_runs"`
	}
	if err := json.Unmarshal(recList.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.RoutineRuns[routineStaleFollow]) != 1 || len(listResp.RoutineRuns[routineProactiveCheckin]) != 1 {
		t.Fatalf("expected recorded runs in routine_runs, got %+v", listResp.RoutineRuns)
	}
	// Reset stale_follow's scheduled date to yesterday and verify a manual run does NOT block today's 17:30 scheduled fire.
	sp.mu.Lock()
	sfTm := sp.ensureBuiltinTimerLocked(routineStaleFollow)
	sfTm.LastDate = "2026-12-18"
	sfTm.StandingKeys = nil
	sp.mu.Unlock()
	if rec := callWithToken(sp.s.token, http.MethodPost, "/api/super/timers/stale_follow/run", nil); rec.Code != http.StatusOK {
		t.Fatalf("second manual stale_follow run = %d: %s", rec.Code, rec.Body.String())
	}
	if rs := sp.loadRoutineState(routineStaleFollow); rs.Date != "2026-12-18" || len(rs.StandingKeys) != 0 {
		t.Fatalf("manual run dirtied scheduled state: %+v", rs)
	}
	slot1735 := time.Date(2026, 12, 19, 17, 35, 0, 0, loc)
	beforeSched := len(routineTriggers(sp, "routine:stale_follow"))
	sp.checkRoutinesAt(context.Background(), slot1735, nil, false)
	if afterSched := len(routineTriggers(sp, "routine:stale_follow")); afterSched != beforeSched+1 {
		t.Fatalf("scheduled 17:30 stale_follow blocked after manual run: before=%d after=%d", beforeSched, afterSched)
	}

	// 5) CLI `calico timer run` end-to-end against the real HTTP mux.
	apiCall := func(method, path string, body any) ([]byte, error) {
		rec := callWithToken(machineToken, method, path, body)
		if rec.Code >= 300 {
			return nil, fmt.Errorf("HTTP %d: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
		}
		return rec.Body.Bytes(), nil
	}
	var outBuf, errBuf bytes.Buffer
	if err := runTimerCLI([]string{"run", "stale_follow"}, apiCall, &outBuf, &errBuf); err != nil {
		t.Fatalf("runTimerCLI stale_follow: %v", err)
	}
	var cliRes BuiltinRoutineRunResult
	if err := json.Unmarshal(outBuf.Bytes(), &cliRes); err != nil {
		t.Fatalf("decode CLI output %q: %v", outBuf.String(), err)
	}
	if !cliRes.OK || cliRes.Kind != routineStaleFollow || cliRes.TriggerID == "" {
		t.Fatalf("CLI stale_follow result = %+v", cliRes)
	}

	outBuf.Reset()
	errBuf.Reset()
	if err := runTimerCLI([]string{"run", "routine:morning_brief", "--force"}, apiCall, &outBuf, &errBuf); err != nil {
		t.Fatalf("runTimerCLI morning_brief --force: %v", err)
	}
	cliRes = BuiltinRoutineRunResult{}
	if err := json.Unmarshal(outBuf.Bytes(), &cliRes); err != nil {
		t.Fatalf("decode forced CLI output %q: %v", outBuf.String(), err)
	}
	if !cliRes.OK || !cliRes.Forced || cliRes.Kind != routineMorningBrief || cliRes.TriggerID == "" {
		t.Fatalf("CLI forced morning_brief result = %+v", cliRes)
	}

	if err := runTimerCLI([]string{"run"}, apiCall, &outBuf, &errBuf); err == nil || !strings.Contains(err.Error(), "usage: calico timer run") {
		t.Fatalf("expected usage error for missing kind, got %v", err)
	}
}

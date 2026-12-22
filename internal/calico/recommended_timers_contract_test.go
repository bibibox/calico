package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestRecommendedTimersMoveContracts pins #t17152: the three official preset
// routines (daily morning brief / weekly review / stale-item nudge) moved
// wholesale from Automation → Settings → 记忆与会话 into Automation → Timers
// as a clear「推荐定时 / Recommended」partition, managed on the same screen
// as custom timers. The backend API, persistence shape and switch/time behavior
// are unchanged (covered by briefing_test.go); this contract pins the frontend
// relocation, the state-preserving full-settings save path and the cleaned-up
// old location. Behavioral VM coverage lives in
// TestAutoTabsPerfAndZeroFlashContractsJS (section 3a/4) and the real
// four-quadrant agent-browser matrix in the audit harness.
func TestRecommendedTimersMoveContracts(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	read := func(rel string) string {
		t.Helper()
		b, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}
	app := read(filepath.Join("web", "app.js")) + "\n" + read(filepath.Join("web", "app-panels.js"))
	css := read(filepath.Join("web", "app.css"))
	i18n := read(filepath.Join("web", "i18n.js"))

	contains := func(haystack, needle, msg string) {
		t.Helper()
		if !strings.Contains(haystack, needle) {
			t.Errorf("missing contract %q: %s", needle, msg)
		}
	}
	notContains := func(haystack, needle, msg string) {
		t.Helper()
		if strings.Contains(haystack, needle) {
			t.Errorf("must not contain %q: %s", needle, msg)
		}
	}

	// ── i18n: partition, collapsible summary, and upgraded copy in both dicts ─
	contains(i18n, `"auto.timersRecTitle": "推荐定时"`, "zh recommended partition title")
	contains(i18n, `"auto.timersRecDesc": "官方预设的四条节奏：到点自动巡盘或汇总，`, "zh recommended partition description")
	contains(i18n, `"auto.timersRecPresets": "{n} 个预设"`, "zh collapsible presets count copy")
	contains(i18n, `"auto.timersRecOnCount": "已开 {on}/{total}"`, "zh collapsible enabled count copy")
	contains(i18n, `"auto.timersRecExpand": "展开"`, "zh collapsible expand hint")
	contains(i18n, `"auto.timersRecCollapse": "收起"`, "zh collapsible collapse hint")
	contains(i18n, `"auto.timersCustomTitle": "自定义定时"`, "zh custom partition title")
	contains(i18n, `"auto.timersRecTitle": "Recommended"`, "en recommended partition title")
	contains(i18n, `"auto.timersRecDesc": "Four built-in rhythms that check in or summarize on schedule`, "en recommended partition description")
	contains(i18n, `"auto.timersRecPresets": "{n} presets"`, "en collapsible presets count copy")
	contains(i18n, `"auto.timersRecOnCount": "{on}/{total} on"`, "en collapsible enabled count copy")
	contains(i18n, `"auto.timersRecExpand": "Expand"`, "en collapsible expand hint")
	contains(i18n, `"auto.timersRecCollapse": "Collapse"`, "en collapsible collapse hint")
	contains(i18n, `"auto.timersCustomTitle": "Custom schedules"`, "en custom partition title")
	contains(i18n, `"set.morningDesc": "大主线进度 + 近 24h 完工、在跑、待拍板与今日节点，无事零打扰"`, "zh upgraded morning brief desc")
	contains(i18n, `"set.weeklyDesc": "汇总本周主线跃迁、超一周搁置债与下周主攻；与晨报同点自动合并为一条"`, "zh upgraded weekly review desc")
	contains(i18n, `"set.proactiveTitle": "主动参谋"`, "zh proactive check-in title")
	contains(i18n, `"set.proactiveTitle": "Proactive Check-in"`, "en proactive check-in title")
	contains(i18n, `"set.morningDesc": "Big-picture tracks plus 24h completions`, "en upgraded morning brief desc")
	contains(i18n, `"set.weeklyDesc": "Weekly track milestones, >7d stalled debt`, "en upgraded weekly review desc")
	contains(i18n, `"set.routinesMovedNoteHtml": "每日晨报、每周复盘、滞留事项轻提醒、主动参谋已统一到 <button type=\"button\" data-go-tab=\"timers\">自动化 → 定时</button> 的「推荐定时」分区。"`, "zh moved-location note with timers jump button")
	contains(i18n, `"set.routinesMovedNoteHtml": "Morning brief, weekly review, stale-item nudge, and proactive check-in now live in <button type=\"button\" data-go-tab=\"timers\">Automation → Timers</button> under “Recommended”."`, "en moved-location note with timers jump button")
	// The memory section description no longer advertises the routines that moved.
	contains(i18n, `"set.memSecDesc": "对话超限时自动交接新会话，夜间自动整理记忆。"`, "zh memory section desc drops routine clause")
	contains(i18n, `"set.memSecDesc": "Auto-rotates sessions near context limits and organizes memory nightly."`, "en memory section desc drops routine clause")
	notContains(i18n, "按需开启官方定时", "old zh memory desc routine clause removed")
	notContains(i18n, "and runs optional routines", "old en memory desc routine clause removed")

	// ── app.js: the Timers tab owns the Recommended renderer & hierarchy (#t17774) ─
	contains(app, "function recommendedRoutinesHTML(routines, opts = {})", "recommended renderer accepts collapsible/open options")
	contains(app, "const hasCustomTimers = active.length > 0;", "hierarchy branches on active custom timers")
	contains(app, "recommendedRoutinesHTML(opts.routines, { collapsible: hasCustomTimers, open: recOpen })", "timersHTML passes collapsible + session open state")
	contains(app, "let recommendedFoldOpen = false;", "per-session fold state remembered across refreshes")
	contains(app, `if (d.id === "tm-rec-fold")`, "toggle capture listener persists recommended fold state on both open and close")
	contains(app, "syncRecommendedSummaryMeta(recRoot);", "switch toggles refresh summary meta badge in place")
	contains(app, `id="tm-recommended" aria-labelledby="tm-rec-title"`, "Recommended section has stable id + heading association")
	contains(app, `class="tm-rec-fold" id="tm-rec-fold"`, "collapsible mode mounts native details fold")
	contains(app, `id="tm-rec-title">${esc(tx("auto.timersRecTitle", "推荐定时"))}`, "section title uses the new i18n key")
	contains(app, `tx("auto.timersRecDesc", "官方预设的四条节奏：到点自动巡盘或汇总，`, "section description uses the new i18n key")
	contains(app, `class="tm-custom-title">${esc(tx("auto.timersCustomTitle", "自定义定时"))}`, "custom timers get a partition heading")
	contains(app, `id="tm-rec-state" role="status" aria-live="polite"`, "inline save-status region for the recommended partition")
	// All original control names/ids plus the 4th Proactive Check-in routine survive cleanly.
	for _, needle := range []string{
		`id="routine-morning-enabled"`, `name="morning_brief_enabled"`, `name="morning_brief_at"`,
		`id="routine-weekly-enabled"`, `name="weekly_review_enabled"`, `name="weekly_review_day"`, `name="weekly_review_at"`,
		`id="routine-stale-enabled"`, `name="stale_follow_enabled"`, `name="stale_follow_at"`,
		`id="routine-proactive-enabled"`, `name="proactive_checkin_enabled"`, `name="proactive_checkin_interval"`,
		`name="proactive_checkin_start"`, `name="proactive_checkin_end"`, `name="proactive_checkin_prompt"`,
		`data-pick="compact"`, `class="set-switch"`, `class="set-routine-row`,
	} {
		contains(app, needle, "recommended markup keeps control hook "+needle)
	}
	// The four routine copy keys are still rendered from the shared dictionaries.
	for _, key := range []string{"set.morningTitle", "set.weeklyTitle", "set.staleTitle", "set.proactiveTitle", "set.morningDesc", "set.weeklyDesc", "set.staleDesc", "set.proactiveDesc", "set.routinesAria"} {
		contains(app, `tx("`+key+`"`, "routine copy key still used: "+key)
	}

	// ── app.js: data loading + routine PATCH ──────────────────
	contains(app, "const RECOMMENDED_ROUTINE_NAMES = new Set([", "delegated change guard set exists")
	contains(app, `loadRecommendedRoutines().catch(() => null)`, "timers load fans out the settings fetch without blocking")
	contains(app, `api("/api/super/settings", { etagKey: "settings" })`, "recommended loader reuses the settings ETag key")
	contains(app, "async function flushRecommendedRoutines()", "recommended auto-saver exists")
	contains(app, `recommendedDraft[routine] = recommendedReadDraft(root)[routine]`, "recommended saver collects the edited routine")
	contains(app, `const res = await patchHubSettings(patch)`, "recommended saver uses settings PATCH")
	contains(app, `if (recRoot && RECOMMENDED_ROUTINE_NAMES.has(e.target.name))`, "delegated change handler routes routine controls")
	contains(app, `e.target.classList.contains("set-switch")`, "switch row is-on class toggled on change")
	contains(app, `el.classList?.contains("set-routine-time") !== true) return;`, "focusout handler targets routine time inputs")
	contains(app, `RECOMMENDED_TIME_FALLBACK[el.name]`, "empty time resets to the per-routine default")

	// ── app.js: old location cleaned, no dead code / old anchors ────────────
	notContains(app, "routinesSettingsHTML", "old routinesSettingsHTML renderer must be removed")
	notContains(app, "${routinesSettingsHTML(s)}", "settingsHTML must no longer embed the routine cards")
	notContains(app, `for (const name of ["morning_brief_enabled", "weekly_review_enabled", "stale_follow_enabled"])`, "old settings switch binding loop removed")
	notContains(app, "const nativeSwitch =", "dead nativeSwitch feature probe removed with the routine bindings")
	notContains(app, `"weekly_review_day", "notify_level"`, "weekly day select removed from the settings immediate-save list")
	// The Settings memory card keeps a single jump note into the Timers tab.
	contains(app, `class="int-set-note set-routines-moved">${tx("set.routinesMovedNoteHtml"`, "settings memory card renders the moved note")
	contains(app, `data-go-tab="timers"`, "moved note button switches to the Timers tab via the existing delegation")
	contains(app, `tx("set.memSecDesc", "对话超限时自动交接新会话，夜间自动整理记忆。")`, "settings header fallback copy updated")
	notContains(app, "夜间自动整理记忆，按需开启官方定时", "old settings header fallback routine clause removed")

	// ── app.css: partition styling + compact collapsible disclosure rules ────
	contains(css, ".tm-rec { margin-bottom: 16px; }", "recommended card spacing")
	contains(css, ".tm-rec-head-row { display: flex;", "recommended header row layout")
	contains(css, ".tm-rec-state.saved { color: var(--ok);", "saved state uses the success token")
	contains(css, ".tm-rec-state.error { color: var(--danger-fg);", "error state uses semantic brick-red danger token")
	contains(css, ".tm-rec.is-collapsible {", "collapsible recommended strip container rule")
	contains(css, ".tm-rec-fold::details-content { interpolate-size: allow-keywords; overflow: clip; contain: layout; }", "smooth GPU/intrinsic disclosure content animation rule")
	contains(css, ".tm-rec-summary::before {", "rotated chevron marker for collapsible summary")
	contains(css, ".tm-custom-title {", "custom partition heading style")
	contains(css, ".set-routines-moved { margin-top: 2px; }", "moved note spacing")
	contains(css, "@media (max-width: 760px) {\n  .tm-rec { padding: 16px; }", "mobile padding rule for the recommended card")
	contains(css, ".tm-rec.is-collapsible { padding: 0; }", "mobile collapsible row resets outer padding")
	// The original routine row/switch/time CSS must remain (now scoped via .set-sec on .tm-rec).
	contains(css, ".set-routine-row {", "routine row styles retained")
	contains(css, `input[type="checkbox"][switch].set-switch:checked { background: var(--accent); }`, "switch checked styling retained")
}

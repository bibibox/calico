package calico

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestQuotaWindowPacingMetadata(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		raw   codexRateWindowRaw
		want  int
		reset bool
	}{
		{name: "five hours", raw: codexRateWindowRaw{WindowDurationMins: 300, ResetsAt: 1800000000}, want: 300, reset: true},
		{name: "exact duration not rounded label", raw: codexRateWindowRaw{WindowDurationMins: 275, ResetsAt: 1800000000}, want: 275, reset: true},
		{name: "weekly snake case", raw: codexRateWindowRaw{WindowDurationSnk: 10080, ResetsAtSnake: 1800000000}, want: 10080, reset: true},
		{name: "short window", raw: codexRateWindowRaw{WindowDurationMins: 15, ResetsAt: 1800000000}, want: 15, reset: true},
		{name: "no reset", raw: codexRateWindowRaw{WindowDurationMins: 1440}, want: 1440},
		{name: "reset without duration", raw: codexRateWindowRaw{ResetsAt: 1800000000}, reset: true},
		{name: "invalid duration", raw: codexRateWindowRaw{WindowDurationSnk: -30}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			used := 95.0
			tc.raw.UsedPercent = &used
			wins := codexWindowsFromRaw(&codexRateLimitsRaw{Primary: &tc.raw})
			win := wins[0]
			if win.DurationMins != tc.want || (win.ResetsAt != nil) != tc.reset || win.RemainingPct != 5 {
				t.Fatalf("unexpected normalized window: %+v", win)
			}
			payload, err := json.Marshal(win)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(payload), `"duration_mins"`) != (tc.want > 0) {
				t.Fatalf("unexpected duration field: %s", payload)
			}
			var decoded QuotaWindow
			if err := json.Unmarshal(payload, &decoded); err != nil || decoded.DurationMins != tc.want {
				t.Fatalf("duration failed to round-trip: %+v, %v", decoded, err)
			}
		})
	}
}

func TestQuotaPacingFixedWindows(t *testing.T) {
	t.Parallel()

	agent, ok := parseClaudeStatuslineJSON([]byte(`{"rate_limits":{"five_hour":{"used_percentage":0,"resets_at":1800000000},"seven_day":{"used_percentage":97}}}`), time.Unix(1799999700, 0))
	if !ok {
		t.Fatal("expected a status line snapshot")
	}
	windows := cloneAgentQuota(agent).Pools[0].Windows
	if len(windows) != 2 || windows[0].DurationMins != 300 || windows[1].DurationMins != 10080 {
		t.Fatalf("unexpected window durations: %+v", windows)
	}
	if fixedQuotaWindowMinutes("unknown") != 0 {
		t.Fatal("unknown windows must not infer a duration")
	}
}

func TestParseAgyUsageOutputPacingDuration(t *testing.T) {
	t.Parallel()
	nowStr := "2026-11-28T09:20:00Z"

	t.Run("structured json populates fixed durations and omits unknown windows", func(t *testing.T) {
		raw := `{
			"status": "SUCCESS",
			"command": {
				"name": "usage",
				"data": {
					"groups": [
						{
							"name": "Gemini Models",
							"buckets": [
								{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.39,"reset_time":"2026-12-03T06:57:06Z"},
								{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":" 5H ","remaining_fraction":0.86,"reset_time":"2026-11-28T11:57:06Z"},
								{"id":"gemini-custom","name":"Monthly Limit","window":"monthly","remaining_fraction":0.50,"reset_time":"2026-12-28T00:00:00Z"}
							]
						},
						{
							"name": "Fallback ID Group",
							"buckets": [
								{"id":"alt-5h","name":"Five Hour Limit Remaining","window":"","remaining_fraction":0.62,"reset_time":"2026-11-28T12:00:00Z"}
							]
						}
					]
				}
			}
		}`
		ag := parseAgyUsageOutput([]byte(raw), "", 0, nowStr)
		if ag.Status != "ok" || len(ag.Pools) != 2 {
			t.Fatalf("unexpected agy result: %+v", ag)
		}
		wins := cloneAgentQuota(ag).Pools[0].Windows
		if len(wins) != 3 {
			t.Fatalf("expected 3 windows, got %+v", wins)
		}
		if wins[0].ID != "5h" || wins[0].DurationMins != 300 {
			t.Fatalf("expected 5h duration 300, got %+v", wins[0])
		}
		if wins[1].ID != "weekly" || wins[1].DurationMins != 10080 {
			t.Fatalf("expected weekly duration 10080, got %+v", wins[1])
		}
		if wins[2].ID != "monthly" || wins[2].DurationMins != 0 {
			t.Fatalf("expected unknown window duration 0, got %+v", wins[2])
		}
		payload, err := json.Marshal(wins[2])
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(payload), `"duration_mins"`) {
			t.Fatalf("unknown window should omit duration_mins: %s", payload)
		}

		altWins := ag.Pools[1].Windows
		if len(altWins) != 1 || altWins[0].ID != "5h" || altWins[0].DurationMins != 300 {
			t.Fatalf("expected normalized id to populate 5h duration 300, got %+v", altWins)
		}
	})

	t.Run("tsv fallback populates fixed durations via normalized window id", func(t *testing.T) {
		raw := `{"status":"SUCCESS","response":"Gemini Models\tWeekly Limit Remaining\t14%\t2026-12-03T06:57:06Z\nGemini Models\tFive Hour Limit Remaining\t72%\t2026-11-28T11:57:06Z\nGemini Models\tMonthly Limit\t55%\t2026-12-28T00:00:00Z\n"}`
		ag := parseAgyUsageOutput([]byte(raw), "", 0, nowStr)
		if ag.Status != "ok" || len(ag.Pools) != 1 || len(ag.Pools[0].Windows) != 3 {
			t.Fatalf("unexpected TSV result: %+v", ag)
		}
		wins := ag.Pools[0].Windows
		if wins[0].ID != "5h" || wins[0].DurationMins != 300 {
			t.Fatalf("expected TSV 5h duration 300, got %+v", wins[0])
		}
		if wins[1].ID != "weekly" || wins[1].DurationMins != 10080 {
			t.Fatalf("expected TSV weekly duration 10080, got %+v", wins[1])
		}
		if wins[2].ID != "window" || wins[2].DurationMins != 0 {
			t.Fatalf("expected TSV unknown window duration 0, got %+v", wins[2])
		}
		payload, err := json.Marshal(wins[2])
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(payload), `"duration_mins"`) {
			t.Fatalf("TSV unknown window should omit duration_mins: %s", payload)
		}
	})
}

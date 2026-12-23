package calico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// rolloutLine is a Codex rollout event as the App writes it.
func rolloutLine(kind string, at time.Time) string {
	return `{"timestamp":"` + at.UTC().Format(time.RFC3339Nano) + `","type":"event_msg","payload":{"type":"` + kind + `"}}` + "\n"
}

func TestLastTurnOpen(t *testing.T) {
	t.Parallel()
	pad := strings.Repeat(`{"type":"event_msg","payload":{"type":"token_count"}}`+"\n", 40000) // ~2 MB
	start := `{"type":"event_msg","payload":{"type":"task_started"}}` + "\n"
	done := `{"type":"event_msg","payload":{"type":"task_complete"}}` + "\n"
	t1, t2 := time.Date(2026, 12, 17, 8, 0, 0, 123456789, time.UTC), time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	settings := rolloutLine("thread_settings_applied", t2.Add(time.Hour))
	// A failed finish, its final text long enough to run the line past a chunk.
	failed := `{"timestamp":"` + t2.Format(time.RFC3339Nano) + `","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":"` +
		strings.Repeat("x", 600<<10) + `","error":{"message":"This content was flagged for possible cybersecurity risk.","codex_error_info":"cyber_policy"}}}` + "\n"
	clean := `{"timestamp":"` + t2.Format(time.RFC3339Nano) + `","type":"event_msg","payload":{"type":"task_complete","turn_id":"t2","last_agent_message":"ok","error":null}}` + "\n"
	const why = "This content was flagged for possible cybersecurity risk."
	// A failed finish whose head falls just before the last chunk, behind a later item.
	short := `{"timestamp":"` + t2.Format(time.RFC3339Nano) + `","type":"event_msg","payload":{"type":"task_complete","error":{"message":"` + why + `"}}}` + "\n"
	item := `{"type":"event_msg","payload":{"type":"item_completed","text":"`
	split := short + item + strings.Repeat("y", (512<<10)+24-len(short)-len(item)-4) + `"}}` + "\n"
	for _, c := range []struct {
		name, log string
		want      bool
		ended     time.Time
		aborted   bool
		failed    string
	}{
		{"start far back", start + pad, true, time.Time{}, false, ""},
		{"ended far back", start + done + pad, false, time.Time{}, false, ""},
		{"new turn after end", start + done + start + pad, true, time.Time{}, false, ""},
		{"nothing", pad, false, time.Time{}, false, ""},
		{"dated end before settings", start + rolloutLine("task_complete", t1) + settings + pad, false, t1, false, ""},
		{"stopped after a finish", rolloutLine("task_complete", t1) + start + rolloutLine("turn_aborted", t2) + settings, false, t2, true, ""},
		{"finished after a stop", rolloutLine("turn_aborted", t1) + start + rolloutLine("task_complete", t2) + settings, false, t2, false, ""},
		{"new turn after a stop", rolloutLine("turn_aborted", t1) + start, true, time.Time{}, false, ""},
		{"failed finish", start + failed + settings, false, t2, false, why},
		{"failed finish far back", start + failed + pad, false, t2, false, why},
		{"new turn after a failure", start + failed + start, true, time.Time{}, false, ""},
		{"clean finish after a failure", start + failed + start + clean, false, t2, false, ""},
		{"stopped after a failure", start + failed + start + rolloutLine("turn_aborted", t2), false, t2, true, ""},
		{"failed finish split by a chunk", split, false, t2, false, why},
	} {
		got, ended, aborted, failed := lastTurnOpen(strings.NewReader(c.log), int64(len(c.log)))
		if got != c.want || !ended.Equal(c.ended) || aborted != c.aborted || failed != c.failed {
			t.Errorf("%s: got %v ended %v aborted %v failed %q, want %v ended %v aborted %v failed %q", c.name, got, ended, aborted, failed, c.want, c.ended, c.aborted, c.failed)
		}
	}
}

// A Codex App thread done 80 minutes ago that took a settings change later
// (the file's time and the index's moved) stays off duty while the change is
// fresh, 20-30 minutes old and past the wait; its next turn's end starts a new
// countdown.
func TestCodexSettingsWriteKeepsOffDuty(t *testing.T) {
	t.Parallel()
	now, m := time.Now(), time.Minute
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	log := rolloutLine("task_started", now.Add(-85*m)) + rolloutLine("task_complete", now.Add(-80*m)) +
		rolloutLine("thread_settings_applied", now.Add(-10*m))
	var sp seenPanes
	check := func(why string, silent time.Duration, wantRunning bool, duty string, away time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now.Add(-silent), now.Add(-silent)); err != nil {
			t.Fatal(err)
		}
		running, ended, _, _ := codexTurn(path, offDutyMin)
		e := &External{ID: "cx-1", Kind: "codex", App: appCodex, Updated: now.Add(-m), Ended: ended} // the index moved a minute ago
		d, a, _ := sp.observeExternal([]*External{e}, now)[0].shown(offDutyMin)
		if running != wantRunning || d != duty || (away.IsZero() != (a == nil)) || (a != nil && !a.Equal(away)) {
			t.Fatalf("%s: running=%v duty=%s away=%v, want %v %s %v", why, running, d, a, wantRunning, duty, away)
		}
	}
	check("settings 10 minutes ago", 10*m, false, "off", time.Time{})
	check("settings 25 minutes ago", 25*m, false, "off", time.Time{})
	check("settings 40 minutes ago", 40*m, false, "off", time.Time{})
	// A computer with a shorter wait than its Hub's still dates the end by the
	// log: by the file's time it would come back on duty there.
	if _, ended, _, _ := codexTurn(path, offDutyMin); ended.Sub(now.Add(-80*m)).Abs() > time.Second {
		t.Fatalf("its last turn ended at %v, want 80 minutes ago", ended)
	}
	log += rolloutLine("task_started", now.Add(-3*m)) + rolloutLine("task_complete", now.Add(-2*m))
	check("a new turn's end", 2*m, false, "on", now.Add(-2*m))
	// An open turn has no end to date: the last write stands in, as before.
	log += rolloutLine("task_started", now.Add(-m))
	check("a turn silent 25 minutes is over", 25*m, false, "on", now.Add(-m))
	check("a turn still open", 0, true, "on", now.Add(-m))
}

func TestDeathReason(t *testing.T) {
	t.Parallel()
	screen := "  ~  codex -m gpt\nfile:///x/codex.js:108\n  throw new Error(\n        ^\nError: Missing optional dependency @openai/codex-darwin-arm64. Reinstall Codex\n    at findCodexExecutable (file:///x)\nNode.js v22.22.0"
	if got := deathReason(screen); got != "Error: Missing optional dependency @openai/codex-darwin-arm64. Reinstall Codex" {
		t.Fatalf("got %q", got)
	}
	if got := deathReason("zsh: command not found: claude"); got != "zsh: command not found: claude" {
		t.Fatalf("got %q", got)
	}
}

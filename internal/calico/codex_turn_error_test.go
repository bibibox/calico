package calico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What a Codex rollout holds for a turn the model refused: progress, then the
// failure only on the turn's end, with no error event of its own.
const (
	codexCyberError = "This content was flagged for possible cybersecurity risk.\n  If this seems wrong, try rephrasing your request."
	codexUserLine   = `{"timestamp":"2026-12-18T09:00:00.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"audit the host"}]}}` + "\n"
	codexStartLine  = `{"timestamp":"2026-12-18T09:00:00.500Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}` + "\n"
	codexNoteLine   = `{"timestamp":"2026-12-18T09:00:02.000Z","type":"response_item","payload":{"type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"Looking at the open ports first."}]}}` + "\n"
	codexFailLine   = `{"timestamp":"2026-12-18T09:00:03.000Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":null,"error":{"message":"This content was flagged for possible cybersecurity risk.\n  If this seems wrong, try rephrasing your request.","codex_error_info":"cyber_policy"}}}` + "\n"
)

func TestCodexTurnErrorTranscript(t *testing.T) {
	t.Parallel()
	failedAt := time.Date(2026, 12, 18, 9, 0, 3, 0, time.UTC).UnixMilli()
	msgs := parse(t, "codex", codexUserLine+codexStartLine+codexNoteLine+codexFailLine)
	if len(msgs) != 3 {
		t.Fatalf("msgs = %+v, want the user line, the progress note and the failure", msgs)
	}
	got := msgs[2]
	if got.Kind != "assistant" || !got.Error || got.Text != "⚠ "+codexCyberError || got.StartedAt != failedAt || got.TurnID != msgs[0].TurnID {
		t.Fatalf("failure = %+v, want an error with the full text at %d", got, failedAt)
	}
	if got := codexTurnError([]byte(`{"message":"  kept as written \n"}`)); got != "  kept as written \n" {
		t.Fatalf("codexTurnError = %q, want its spaces kept", got)
	}
	if msgs[1].Phase != "interim" {
		t.Fatalf("progress note phase = %q, want interim", msgs[1].Phase)
	}
	// A worker that ends on it stops on a policy block, not a finish, and is
	// never retried automatically.
	if msg := workerSummaryError(got.Text); msg == "" {
		t.Fatalf("workerSummaryError(%q) = \"\", want the refusal", got.Text)
	} else if info := classifyWorkerAPIError(msg); !info.ContentBlocked || info.Retryable {
		t.Fatalf("worker classification = %+v, want a non-retryable content block", info)
	}
	if workerSummaryError("The audit noted this content was flagged for possible cybersecurity risk last week.") != "" {
		t.Fatal("prose quoting the refusal must not read as one")
	}

	for _, c := range []struct{ name, log string }{
		{"clean end", `{"timestamp":"2026-12-18T09:00:03Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":"done","error":null}}` + "\n"},
		{"older Codex", `{"timestamp":"2026-12-18T09:00:03Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":"done"}}` + "\n"},
		{"stopped", `{"timestamp":"2026-12-18T09:00:03Z","type":"event_msg","payload":{"type":"turn_aborted","turn_id":"t1","reason":"interrupted"}}` + "\n"},
		{"reconnecting", `{"timestamp":"2026-12-18T09:00:03Z","type":"event_msg","payload":{"type":"error","message":"Reconnecting... 2/5"}}` + "\n"},
	} {
		if msgs := parse(t, "codex", codexUserLine+codexStartLine+codexNoteLine+c.log); len(msgs) != 2 {
			t.Errorf("%s: msgs = %+v, want no failure", c.name, msgs)
		}
	}

	// An error event and the turn's end carrying the same failure show it once,
	// now as an error; a later turn's failure is its own.
	quota := `{"timestamp":"2026-12-18T09:00:02.500Z","type":"event_msg","payload":{"type":"error","message":"exceeded retry limit, last status: 429 Too Many Requests","codex_error_info":{"response_too_many_failed_attempts":{"http_status_code":429}}}}` + "\n"
	end := `{"timestamp":"2026-12-18T09:00:03Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","error":{"message":"exceeded retry limit, last status: 429 Too Many Requests","codex_error_info":{"response_too_many_failed_attempts":{"http_status_code":429}}}}}` + "\n"
	msgs = parse(t, "codex", codexUserLine+codexStartLine+quota+end+strings.Replace(codexUserLine, "audit the host", "again", 1)+codexFailLine)
	if len(msgs) != 4 || !msgs[1].Error || !strings.Contains(msgs[1].Text, "429") || msgs[2].Kind != "user" || !msgs[3].Error || msgs[3].TurnID != msgs[2].TurnID {
		t.Fatalf("msgs = %+v, want each turn's failure once", msgs)
	}
}

// A personal Codex pane whose turn failed shows an error, not a finish, and
// so does a terminal Codex's end; the next turn starts clean.
func TestCodexTurnErrorSessionStatus(t *testing.T) {
	resetTitlesForTest(t)
	sp, _, _ := newPendingTestEnv(t)
	s := sp.s
	s.herdr = newHerdr("", "local", t.TempDir())
	rollout := filepath.Join(t.TempDir(), "rollout-2026-12-18T09-00-00-0193f0a2-1111-7222-8333-444455556666.jsonl")
	log := codexUserLine + codexStartLine + codexNoteLine + codexFailLine
	write := func() {
		t.Helper()
		if err := os.WriteFile(rollout, []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	titles.Lock()
	titles.by[""] = &titleCache{at: time.Now().Add(time.Hour), m: map[string]paneSession{"me:p1": {Session: "0193f0a2-1111-7222-8333-444455556666", rollout: rollout}}}
	titles.Unlock()
	kind, name := "codex", "mine"
	check := func(why, herdrStatus, want string) {
		t.Helper()
		snap := herdrSnapshot{at: time.Now(), panes: []Pane{{ID: "me:p1", WorkspaceID: "me", Agent: &kind, AgentStatus: herdrStatus}},
			agents: []Agent{{Name: &name, PaneID: "me:p1", WorkspaceID: "me", Agent: &kind}}}
		a := s.stateFromSnapshotWithPrune(t.Context(), snap, false).Agents[0]
		if a.Status != want || (want == workerStatusError) != strings.Contains(a.LastError, "cybersecurity risk") {
			t.Fatalf("%s: status=%s last_error=%q, want %s", why, a.Status, a.LastError, want)
		}
		if want == workerStatusError && s.paneObs(a).phase != sessionPhaseError {
			t.Fatalf("%s: reminder phase = %q, want error", why, s.paneObs(a).phase)
		}
	}
	cli := &External{Kind: "codex", Live: true, path: rollout}
	ext := func(why, want string) {
		t.Helper()
		if o := externalObs(cli); o.phase != want || o.end.IsZero() {
			t.Fatalf("%s: terminal Codex phase=%q end=%v, want %s", why, o.phase, o.end, want)
		}
	}

	check("failed turn, herdr done", workerStatusDone, workerStatusError)
	check("failed turn, herdr idle", workerStatusIdle, workerStatusError)
	ext("failed turn", sessionPhaseError)

	// /new in a pane Calico started: its title's new thread, not written yet,
	// rules over the snapshot's older rollout; bound to the failed one, it shows.
	s.herdr.SetBorn("me:p1", true)
	s.codexTitleMu.Lock()
	s.codexTitles = map[string]*codexTitlePane{"me:p1": {prefix: "0193f0b0", retry: time.Now().Add(time.Hour)}}
	s.codexTitleMu.Unlock()
	check("after /new", workerStatusIdle, workerStatusIdle)
	s.codexTitleMu.Lock()
	s.codexTitles["me:p1"].path = rollout
	s.codexTitleMu.Unlock()
	check("bound to the failed thread", workerStatusIdle, workerStatusError)
	s.herdr.SetBorn("me:p1", false)
	// A pane reused by another agent never takes the snapshot's Codex rollout.
	kind = "claude"
	check("reused by Claude", workerStatusIdle, workerStatusIdle)
	kind = "codex"

	log += strings.Replace(codexUserLine, "audit the host", "summarize the README", 1) +
		`{"timestamp":"2026-12-18T09:05:00Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t2"}}` + "\n"
	write()
	check("next turn running", workerStatusWorking, workerStatusWorking)
	if o := externalObs(cli); o.phase != sessionPhaseWork {
		t.Fatalf("next turn running: terminal Codex phase = %q, want work", o.phase)
	}

	log += `{"timestamp":"2026-12-18T09:06:00Z","type":"event_msg","payload":{"type":"task_complete","turn_id":"t2","last_agent_message":"Summary.","error":null}}` + "\n"
	write()
	check("next turn finished", workerStatusDone, workerStatusDone)
	ext("next turn finished", sessionPhaseDone)
}

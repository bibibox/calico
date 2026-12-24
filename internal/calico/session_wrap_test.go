package calico

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const wrapTool = "mcp__ccd_turn__wrap_up"

// The box a log ends on: shown once taken, named as the chat names it even when
// its turn began before what is read, over a background notice, gone with my
// next message; one that only offers a next step is its recap alone.
func TestLastWrap(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	check := func(why string, want *wrapNote) {
		t.Helper()
		if got := lastWrap(p); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %+v, want %+v", why, got, want)
		}
	}
	const blocked = `{"recap":"Built. Not pushed.","ask":"Push it?","blocked":true,"actions":[{"label":"Push"}]}`
	check("no log", nil)
	appendLines(t, p, `{"type":"user","message":{"content":"hi"}}`, `{"type":"user","message":{"content":"go"}}`,
		claudeToolUse("b1", "Bash", `{"command":"make"}`), claudeSaid("b1", strings.Repeat("x", wrapTail), false),
		claudeToolUse("w1", wrapTool, blocked))
	check("not taken yet", nil)
	appendLines(t, p, claudeSaid("w1", wrapRefused+": say it shorter. Call wrap_up again.", true))
	check("refused", nil)
	appendLines(t, p, strings.Replace(claudeToolUse("w2", wrapTool, blocked), `{`, `{"timestamp":"2026-12-24T01:00:00Z",`, 1), claudeSaid("w2", "Shown.", false),
		`{"type":"assistant","message":{"id":"end","stop_reason":"end_turn","content":[{"type":"text","text":"Built."}]}}`)
	tr := newTranscript(p, "claude")
	tr.openView()
	i := slices.IndexFunc(tr.msgs, func(m *Message) bool { return m.Kind == "ask" })
	if i < 0 || tr.msgs[i].TurnID == headTurnID || tr.msgs[i].StartedAt == 0 {
		t.Fatalf("the chat's box: %d of %+v", i, tr.msgs)
	}
	box := &wrapNote{Recap: "Built. Not pushed.", Blocked: true, TurnID: tr.msgs[i].TurnID, StartedAt: tr.msgs[i].StartedAt, Text: "Push it?"}
	check("taken", box)
	if lastWrap(p) != lastWrap(p) {
		t.Fatal("a log that did not change is read again")
	}
	appendLines(t, p, `{"type":"user","origin":{"kind":"task-notification"},"message":{"content":"<task-notification>done</task-notification>"}}`)
	check("a background task's notice is no message of mine", box)
	appendLines(t, p, `{"type":"user","message":{"content":"push"}}`)
	check("answered", nil)
	appendLines(t, p, claudeToolUse("w3", wrapTool, `{"recap":"Pushed.","ask":"Archive?","actions":[{"action":"archive"}]}`), claudeSaid("w3", "Shown.", false))
	check("a next step offered", &wrapNote{Recap: "Pushed."})
}

// Only a personal session this Hub started carries it, and only at rest; its
// status is what it would be without.
func TestSessionWrapOnItsRow(t *testing.T) {
	resetTitlesForTest(t)
	r := newPaneRig(t)
	s := r.h.srv
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(r.h.dir, ".claude"))
	log := filepath.Join(r.h.dir, ".claude", "projects", "p", paneRigNative+".jsonl")
	if err := os.MkdirAll(filepath.Dir(log), 0o755); err != nil {
		t.Fatal(err)
	}
	appendLines(t, log, `{"type":"user","message":{"content":"go"}}`,
		claudeToolUse("w1", wrapTool, `{"recap":"Built.","ask":"Push it?","blocked":true,"actions":[{"label":"Push"}]}`), claudeSaid("w1", "Shown.", false))
	sessions := s.localSessions(t.Context())
	if w := sessions["w1:p1"].wrap; w == nil || w.Recap != "Built." || !w.Blocked {
		t.Fatalf("read %+v", w)
	}
	titles.Lock()
	titles.by[""] = &titleCache{at: time.Now().Add(time.Hour), ok: true, m: sessions}
	titles.Unlock()
	kind, name := "claude", "mine"
	row := func(status string) AgentView {
		t.Helper()
		snap := herdrSnapshot{at: time.Now(), panes: []Pane{{ID: "w1:p1", WorkspaceID: "w1", TerminalID: "t1", Agent: &kind, AgentStatus: status}},
			agents: []Agent{{Name: &name, PaneID: "w1:p1", WorkspaceID: "w1", Agent: &kind}}}
		return s.stateFromSnapshotWithPrune(t.Context(), snap, false).Agents[0]
	}
	for status, shown := range map[string]bool{workerStatusDone: true, workerStatusIdle: true, workerStatusWorking: false, workerStatusBlocked: false} {
		if v := row(status); v.Status != status || (v.Wrap != nil) != shown {
			t.Errorf("%s: status %s, wrap %+v", status, v.Status, v.Wrap)
		}
	}
	r.mu.Lock()
	r.busy = true
	r.mu.Unlock()
	if w := s.localSessions(t.Context())["w1:p1"].wrap; w != nil {
		t.Errorf("read at work: %+v", w)
	}
	r.mu.Lock()
	r.busy = false
	r.mu.Unlock()
	s.herdr.SetBorn("w1:p1", false)
	if w, v := s.localSessions(t.Context())["w1:p1"].wrap, row(workerStatusIdle); w != nil || v.Wrap != nil {
		t.Errorf("not this Hub's: read %+v, shown %+v", w, v.Wrap)
	}
}

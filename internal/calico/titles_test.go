package calico

import "testing"

// A Codex Calico started stays untitled until Codex names its thread, title
// watch or not; other agents and a Codex Calico didn't start keep their titles.
func TestTerminalTopicBornCodex(t *testing.T) {
	h := newHerdr("", "", t.TempDir())
	h.SetBorn("w1:p1", true)
	s := &Server{herdr: h}
	for _, tc := range []struct{ pane, kind, title, want string }{
		{"w1:p1", "codex", "run_with_proxy codex --model test", ""},
		{"w1:p1", "claude", "Fix login", "Fix login"},
		{"w2:p1", "codex", "Fix login | dev", "Fix login"},
	} {
		if got := s.terminalTopic(tc.pane, tc.kind, tc.title); got != tc.want {
			t.Errorf("%s %s %q: topic %q, want %q", tc.pane, tc.kind, tc.title, got, tc.want)
		}
	}
	if got := (&Server{}).terminalTopic("w1:p1", "codex", "Fix login | dev"); got != "Fix login" {
		t.Errorf("without herdr: topic %q", got)
	}
}

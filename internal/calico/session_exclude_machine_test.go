package calico

import "testing"

// Another computer's pane, even under the same bare id, neither claims this
// computer's native sessions nor releases its exclusions.
func TestRemotePaneSessionsStayOffLocalExclusions(t *testing.T) {
	s := &Server{}
	s.rememberPaneSession("w1:p1", "codex", "same")
	s.rememberPaneSession("w1:p1@mac", "codex", "same")
	s.rememberPaneSession("w2:p1@mac", "codex", "same")
	s.rememberPaneSession("w3:p1", "codex", "other")
	if ex := s.collectExcludedSessions("codex", "w1:p1"); ex["same"] || !ex["other"] {
		t.Fatalf("exclusions = %v, want only this computer's other pane", ex)
	}

	s.excludeSession("codex", "kept")
	s.rememberPaneSession("w4:p1@mac", "codex", "kept")
	s.forgetPaneSession("w4:p1@mac")
	if !s.collectExcludedSessions("codex", "w9:p1")["kept"] {
		t.Fatal("a remote bind dropped this computer's exclusion")
	}
	s.rememberPaneSession("w4:p1", "codex", "kept")
	s.forgetPaneSession("w4:p1")
	if s.collectExcludedSessions("codex", "w9:p1")["kept"] {
		t.Fatal("a local bind must still release its exclusion")
	}

	s.rememberAgySession("w5:p1@mac", "agy-remote")
	s.rememberAgySession("w6:p1", "agy-local")
	t.Cleanup(func() { forgetAgySession("w5:p1@mac"); forgetAgySession("w6:p1") })
	if ex := s.collectExcludedSessions("agy", "w1:p1"); ex["agy-remote"] || !ex["agy-local"] {
		t.Fatalf("agy exclusions = %v, want only this computer's other pane", ex)
	}
}

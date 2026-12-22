package calico

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// launchMeta is what this Server holds of one pane's launch, read by its hub-wide id.
type launchMeta struct {
	session, prompt, name     string
	started, launched, custom bool
}

func launchMetaOf(s *Server, pane string) launchMeta {
	_, started := s.startedAt(pane)
	_, _, launched := s.knownLaunchedPane(pane, time.Now())
	return launchMeta{
		session:  s.boundSessionFor("claude", pane),
		prompt:   s.expectedPromptFor(pane, ""),
		name:     s.paneName(pane),
		started:  started,
		launched: launched,
		custom:   s.isCustomCommandPane(pane),
	}
}

// seedLaunch gives pane a launch of its own and returns what it then reads.
func seedLaunch(s *Server, pane string) launchMeta {
	s.markStarted(pane)
	s.rememberPaneKind(pane, "claude")
	s.rememberPaneSession(pane, "claude", "sess "+pane)
	s.rememberPanePrompt(pane, "task "+pane)
	s.setObservedPaneName(pane, "wk "+pane)
	s.markCustomCommandPane(pane)
	return launchMeta{session: "sess " + pane, prompt: "task " + pane, name: "wk " + pane, started: true, launched: true, custom: true}
}

// A launch on another computer starts over that pane only: this computer's
// pane of the same bare id, and a third computer's, keep their launch, claim,
// Antigravity conversation and off-duty clock.
func TestRemoteLaunchKeepsSameIDPanes(t *testing.T) {
	t.Parallel()
	const local, mac, linux = "scope1:p1", "scope1:p1@mac", "scope1:p1@linux"
	s := &Server{}
	want := map[string]launchMeta{}
	for _, p := range []string{local, mac, linux} {
		want[p] = seedLaunch(s, p)
	}
	claim := filepath.Join(t.TempDir(), "local.jsonl")
	claimTranscript(claim, local)
	s.rememberAgySession(local, "agy "+local)
	s.seen.duty = map[string]paneDuty{local: {}, linux: {}}
	t.Cleanup(func() {
		forgetAgySession(local)
		claimed.Lock()
		delete(claimed.m, claim)
		claimed.Unlock()
	})

	s.preparePaneLaunch(context.Background(), "mac", "claude", mac, "wk2", "/tmp", "", []string{"--resume", "mac-2"})
	s.preparePaneLaunch(context.Background(), "linux", "claude", linux, "", "/tmp", "linux task 2", nil)
	want[mac] = launchMeta{session: "mac-2", name: "wk2", started: true, launched: true}
	want[linux] = launchMeta{prompt: "linux task 2", started: true, launched: true}
	for p, w := range want {
		if got := launchMetaOf(s, p); got != w {
			t.Errorf("%s = %+v, want %+v", p, got, w)
		}
	}
	claimed.Lock()
	owner := claimed.m[claim]
	claimed.Unlock()
	if owner != local {
		t.Errorf("this computer's claim went to %q", owner)
	}
	if got := s.boundSessionFor("agy", local); got != "agy "+local {
		t.Errorf("this computer's Antigravity conversation = %q", got)
	}
	if _, ok := s.seen.duty[local]; !ok {
		t.Error("a launch on another computer forgot this one's off-duty clock")
	}
	if _, ok := s.seen.duty[linux]; ok {
		t.Error("the relaunched pane kept its off-duty clock")
	}
}

// What this computer's pane holds, its worker and Antigravity conversation
// included, says nothing of another computer's pane of the same bare id; a
// launch, binding or forgetting here leaves those panes their own.
func TestLocalLaunchKeepsRemotePanes(t *testing.T) {
	t.Parallel()
	const local, mac, linux = "scope2:p1", "scope2:p1@mac", "scope2:p1@linux"
	s := &Server{}
	own := seedLaunch(s, local)
	s.rememberAgySession(local, "agy "+local)
	t.Cleanup(func() { forgetAgySession(local) })
	worker := "worker " + local
	s.sup = &Super{st: &State{Workers: map[string]*Worker{"wk": {Name: "wk", Kind: "claude", PaneID: local, Session: worker, CreatedAt: time.Now()}}}}
	for _, p := range []string{mac, linux} {
		if got := launchMetaOf(s, p); got != (launchMeta{}) {
			t.Errorf("%s reads this computer's pane: %+v", p, got)
		}
		if got := s.boundSessionFor("agy", p); got != "" {
			t.Errorf("%s reads this computer's Antigravity conversation %q", p, got)
		}
	}

	want := map[string]launchMeta{local: own, mac: seedLaunch(s, mac), linux: seedLaunch(s, linux)}
	check := func(step string) {
		t.Helper()
		for p, w := range want {
			if got := launchMetaOf(s, p); got != w {
				t.Errorf("%s: %s = %+v, want %+v", step, p, got, w)
			}
		}
	}
	check("remote launches")

	s.markStarted(local)
	want[local] = launchMeta{session: worker, started: true}
	check("relaunch here")

	s.rememberPaneSession(local, "claude", "local-2")
	s.forgetPaneSession(mac)
	macLeft := want[mac]
	macLeft.session = ""
	want[local], want[mac] = launchMeta{session: "local-2", started: true, launched: true}, macLeft
	check("bind here, forget mac")

	s.forgetPaneSession(local)
	want[local] = launchMeta{session: worker, started: true}
	check("forget here")
}

// A node keeps the hub's explicit session for its own pane by the bare id the
// hub sent.
func TestNodePaneContextBindsLocalPane(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	node := &Server{node: true, home: t.TempDir()}
	node.applyNodePaneContext(nodePaneContext{PaneID: "scope3:p1", Kind: "claude", ExplicitSession: "node-sess", MarkStarted: true})
	if got := node.boundSessionFor("claude", "scope3:p1"); got != "node-sess" {
		t.Fatalf("node pane session = %q", got)
	}
	if _, ok := node.startedAt("scope3:p1"); !ok {
		t.Fatal("node pane not started")
	}
}

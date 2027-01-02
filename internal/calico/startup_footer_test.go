package calico

import (
	"strings"
	"testing"
)

func TestStartupFooterBootDetectionAndNoFalsePositive(t *testing.T) {
	const divider = "────────────────────────────────────────────────────────────────"
	for name, tc := range map[string]struct {
		lines               []string
		footer, idle, ready bool
	}{
		"bar below the prompt box":          {[]string{divider, ">", divider, "Waiting for startup  · esc cancel"}, true, false, false},
		"lowercase, esc to cancel":          {[]string{"CLI v1.0", "waiting for startup · esc to cancel"}, true, false, false},
		"spinner prefix":                    {[]string{divider, "❯", divider, "⠋ Waiting for startup  · esc cancel"}, true, false, false},
		"ellipsis":                          {[]string{divider, "Waiting for startup..."}, true, false, false},
		"above a status line":               {[]string{divider, ">", divider, "Waiting for startup  · esc cancel", "auto · default-model"}, true, false, false},
		"prose above a live prompt":         {[]string{"The subprocess was waiting for startup before accepting commands.", divider, ">", divider, "? for shortcuts        auto · default-model"}, false, true, true},
		"bar quoted above a live prompt":    {[]string{"Waiting for startup  · esc cancel", "That line disappeared.", divider, ">", divider, "? for shortcuts        auto · default-model"}, false, true, true},
		"bar quoted right above the prompt": {[]string{"Waiting for startup  · esc cancel", "❯"}, false, true, true},
		"assistant bullet":                  {[]string{"● Waiting for startup  · esc cancel"}, false, false, false},
		"prose at the bottom":               {[]string{"The worker is waiting for startup before accepting tasks."}, false, false, false},
	} {
		screen := strings.Join(tc.lines, "\n")
		if got := screenHasStartupFooter(screen); got != tc.footer {
			t.Errorf("%s: screenHasStartupFooter = %v, want %v", name, got, tc.footer)
		}
		if got := screenLooksIdle(screen); got != tc.idle {
			t.Errorf("%s: screenLooksIdle = %v, want %v", name, got, tc.idle)
		}
		if got := screenLooksCodexReady(screen); got != tc.ready {
			t.Errorf("%s: screenLooksCodexReady = %v, want %v", name, got, tc.ready)
		}
		if tc.footer && !screenLooksCodexBooting(screen) {
			t.Errorf("%s: screenLooksCodexBooting = false", name)
		}
	}

	// A prompt waits for the bar to go, even when herdr says the pane is ready.
	_, sp, mock, _ := newRouterAckTestEnv(t, "agy", "idle", strings.Join([]string{divider, ">", divider, "Waiting for startup  · esc cancel"}, "\n"), false)
	la := liveAgent{Name: "w", Pane: mock.pane.paneID, Kind: "agy", Status: "idle", Ready: true}
	if sp.agentReadyForDelivery(t.Context(), "w", la, false) {
		t.Error("a CLI still starting must not take a prompt")
	}
	mock.setStatusScreen("idle", strings.Join([]string{"Earlier log: Waiting for startup  · esc cancel", divider, ">", divider, "? for shortcuts"}, "\n"))
	if !sp.agentReadyForDelivery(t.Context(), "w", la, false) {
		t.Error("a live prompt below quoted startup text must take a prompt")
	}
}

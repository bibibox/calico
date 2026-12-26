package calico

import (
	"context"
	"strings"
	"testing"
)

func TestResolveScreenStatusDoneDialogPromotedToBlockedAndBlocksDelivery(t *testing.T) {
	ctx := context.Background()

	dialogScreen := strings.Join([]string{
		"Allow access to this file?",
		"  /etc/hosts",
		"  Reason: outside workspace",
		"",
		"  1. Yes, allow access",
		"  2. Yes, and always allow non-workspace access",
		"  3. No, deny access",
		"",
		"  ↑/↓ Navigate · enter Confirm",
	}, "\n")

	t.Run("resolveScreenStatus promotes done dialog to blocked and agentReadyForDelivery blocks delivery", func(t *testing.T) {
		_, sp, mock, _ := newRouterAckTestEnv(t, "agy", "done", dialogScreen, false)
		sp.st.Settings.AskPermissions = true

		if got := sp.s.herdr.screenStatus(ctx, mock.pane.paneID, "done", "agy"); got != "blocked" {
			t.Fatalf("screenStatus(done, agy, dialog) = %q, want %q", got, "blocked")
		}

		// Even when agent_status is still "done" and interactive_ready is true
		// (e.g. stale 3s probe cache or mid-turn modal), agentReadyForDelivery must return false.
		la := liveAgent{
			Name:   routerName,
			Pane:   mock.pane.paneID,
			Kind:   "agy",
			Status: "done",
			Ready:  true,
		}
		if sp.agentReadyForDelivery(ctx, routerName, la, false) {
			t.Fatal("agentReadyForDelivery must return false when live detection screen shows a dialog")
		}

		// Direct deliverWithLive must also refuse to paste prompt+Enter into an active dialog.
		trig := sp.Ingest("chat", mainThread, "you", "do not paste into dialog", "", "", "")
		sp.deliverWithLive(ctx, routerName, []*Trigger{trig}, &la, false)
		if mock.promptCount() != 0 || trig.Status != "queued" {
			t.Fatalf("pre-send guard must prevent agent.prompt on dialog: prompts=%d status=%q", mock.promptCount(), trig.Status)
		}

		// Full tickRouter under AskPermissions=true keeps trigger queued and never calls agent.prompt.
		sp.tickRouter(ctx)
		if mock.promptCount() != 0 || trig.Status != "queued" {
			t.Fatalf("tickRouter(AskPermissions=true) must not call agent.prompt on done dialog: prompts=%d status=%q",
				mock.promptCount(), trig.Status)
		}
	})

	t.Run("tickRouter promotes done dialog to blocked and auto-approves in bypass mode without calling agent.prompt", func(t *testing.T) {
		_, sp, mock, _ := newRouterAckTestEnv(t, "agy", "done", dialogScreen, false)
		sp.st.Settings.AskPermissions = false
		sp.mu.Lock()
		sp.bypassVerified = map[string]bool{mock.pane.paneID: true}
		sp.mu.Unlock()

		trig := sp.Ingest("chat", mainThread, "you", "queued while dialog active", "", "", "")
		sp.tickRouter(ctx)

		if mock.promptCount() != 0 {
			t.Fatalf("tickRouter must NOT call agent.prompt while done dialog is active, got prompts=%d", mock.promptCount())
		}
		if trig.Status != "queued" {
			t.Fatalf("trigger must remain queued until dialog clears, got status=%q", trig.Status)
		}
		mock.mu.Lock()
		pastes := append([]struct{ pane, text string }(nil), mock.pastes...)
		keys := append([]struct {
			pane string
			keys []string
		}(nil), mock.sentKeys...)
		mock.mu.Unlock()
		if len(pastes) == 0 && len(keys) == 0 {
			t.Fatal("expected bypass mode to auto-approve the Allow access to this file? dialog")
		}
		if len(pastes) > 0 && pastes[0].text != "2" {
			t.Fatalf("bypass auto-approve sent %q, want option \"2\"", pastes[0].text)
		}
		sp.mu.Lock()
		stillVerified := sp.bypassVerified[mock.pane.paneID]
		sp.mu.Unlock()
		if stillVerified {
			t.Fatal("auto-approving dialog in bypass mode must invalidate bypassVerified for the pane")
		}
	})

	t.Run("stale 3s status probe cache cannot leak prompt into newly opened dialog", func(t *testing.T) {
		_, sp, mock, _ := newRouterAckTestEnv(t, "agy", "done", "❯ \n", false)
		sp.st.Settings.AskPermissions = true

		// Warm the 3s probeScreenStatus cache with an idle/clean screen.
		if got := sp.s.herdr.screenStatus(ctx, mock.pane.paneID, "done", "agy"); got != "done" {
			t.Fatalf("clean done screen status = %q, want done", got)
		}
		// Immediately open a confirmation dialog before the 3s cache expires.
		mock.setStatusScreen("done", dialogScreen)
		trig := sp.Ingest("chat", mainThread, "you", "must wait for dialog", "", "", "")
		sp.tickRouter(ctx)

		if mock.promptCount() != 0 || trig.Status != "queued" {
			t.Fatalf("live pre-send dialog check must block delivery despite warm 3s cache: prompts=%d status=%q",
				mock.promptCount(), trig.Status)
		}
		// Cache should also be invalidated so the next tick immediately sees blocked.
		sp.s.herdr.mu.RLock()
		_, cached := sp.s.herdr.asks[mock.pane.paneID]
		sp.s.herdr.mu.RUnlock()
		if cached {
			t.Fatal("expected live dialog detection to invalidate stale probeScreenStatus cache entry")
		}
		if got := sp.s.herdr.screenStatus(ctx, mock.pane.paneID, "done", "agy"); got != "blocked" {
			t.Fatalf("after cache invalidation, screenStatus = %q, want blocked", got)
		}
	})
}

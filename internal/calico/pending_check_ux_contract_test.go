package calico

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestPendingCheckUXContracts pins the #t16866 semantic split of the --check
// affordance: the unclicked card is an explicit action (hollow rounded-square
// icon +「标为已处理 / Mark as done」in a real .reply-ack button), while the
// settled state is a borderless weakened「✓ 已处理 / Done」receipt
// (.reply-ack-done). The bottom pending bar's expanded rows and single-item
// bar expose the same one-click dismiss hook (.pending-done[data-dismiss])
// that calls the unchanged POST /api/super/dismiss contract; pin controls keep
// using .pending-x[data-unpin]. The behavioral VM coverage lives in
// TestUnreadAnchorAndJumpPillJS section 12/12b and the real four-quadrant
// browser matrix in the audit harness.
func TestPendingCheckUXContracts(t *testing.T) {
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
	app := read(filepath.Join("web", "app.js"))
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

	// ── i18n: zh/en copies strictly aligned to the #t16866 decision ─────────
	contains(i18n, `"calico.markHandled": "标为已处理"`, "zh action label")
	contains(i18n, `"calico.handledBtn": "已处理"`, "zh settled label")
	contains(i18n, `"calico.markHandled": "Mark as done"`, "en action label must be Mark as done")
	contains(i18n, `"calico.handledBtn": "Done"`, "en settled label")
	notContains(i18n, `"calico.markHandled": "Mark done"`, "old ambiguous EN action copy removed")

	// ── app.js: hollow-box icon constant (outline rect, never a filled check) ─
	contains(app, "const ICON_CHECK_BOX", "hollow box icon constant exists")
	contains(app, `<rect x="4.5" y="4.5" width="15" height="15" rx="4.5"/>`, "hollow rounded-square glyph")
	contains(app, "const ICON_ACK_DONE", "settled check icon constant exists")

	// ── app.js: the --check branch splits pending action vs settled receipt ──
	checkBranchStart := strings.Index(app, "if (e.check) {")
	if checkBranchStart < 0 {
		t.Fatal("replyOptsMarkup must contain the e.check branch")
	}
	checkBranchEnd := strings.Index(app[checkBranchStart:], "return \"\";")
	if checkBranchEnd < 0 {
		t.Fatal("e.check branch must end with return empty")
	}
	checkBranch := app[checkBranchStart : checkBranchStart+checkBranchEnd]
	contains(checkBranch, `class="reply-ack" data-ack="${esc(e.id)}"`, "pending card keeps .reply-ack[data-ack] hook")
	contains(checkBranch, "${ICON_CHECK_BOX}", "pending card renders hollow box")
	contains(checkBranch, `tx("calico.markHandled", "标为已处理")`, "pending card uses explicit action copy")
	contains(checkBranch, `class="reply-ack-done">${ICON_ACK_DONE}`, "settled card renders .reply-ack-done receipt")
	contains(checkBranch, `tx("calico.handledBtn", "已处理")`, "settled card uses done copy")
	// The pending button line must pair the action copy, not the done copy.
	pendingLine := ""
	for _, line := range strings.Split(checkBranch, "\n") {
		if strings.Contains(line, "class=\"reply-ack\"") {
			pendingLine = line
			break
		}
	}
	if pendingLine == "" {
		t.Fatal("pending .reply-ack template line not found")
	}
	contains(pendingLine, "calico.markHandled", "pending button label key is markHandled")
	notContains(pendingLine, "calico.handledBtn", "pending button must not use handledBtn done copy")
	notContains(app, `<button type="button" class="reply-ack" data-ack="${esc(e.id)}"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg>`,
		"old unclicked button with completed-check glyph + done copy removed")
	// handledBtn is now used exactly once (the settled receipt).
	if n := strings.Count(app, `tx("calico.handledBtn"`); n != 1 {
		t.Errorf("calico.handledBtn usages in app.js = %d, want exactly 1 (settled receipt)", n)
	}

	// ── app.js: bar single-item + expanded rows use .pending-done[data-dismiss]
	contains(app, `class="pending-done" data-dismiss="${esc(activeItem.id)}"`, "single-item bar one-click done")
	contains(app, `class="pending-done" data-dismiss="${esc(p.id)}"`, "expanded row one-click done")
	notContains(app, `class="pending-x" data-dismiss`, "dismiss controls no longer wear the X class")
	// Clean pending bar: legacy pin-only mode, separator & standalone #super-pins-pop retired; Pin lives in #notes-pane 3rd tab.
	notContains(app, `pin-only`, "legacy pin-only mode removed")
	notContains(app, `pinsOnly`, "legacy pinsOnly split removed")
	notContains(app, `pending-list-sep`, "legacy pending/pin separator removed")
	notContains(app, `super-pins-pop`, "deprecated standalone pins popover removed")
	contains(app, `np-pins-list`, "notebook pins tab list exists")
	// The unchanged dismiss wiring: wrap-level delegation stops propagation so
	// the row jump handler never fires, then calls the same API contract.
	contains(app, `const dis = ev.target.closest("[data-dismiss]");`, "dismiss delegation hook")
	contains(app, "ev.preventDefault(); ev.stopPropagation(); dismissPending(dis.dataset.dismiss);", "dismiss click stops propagation and calls dismissPending")
	contains(app, `await api("/api/super/dismiss", { body: { id } });`, "dismiss still posts /api/super/dismiss {id}")

	// ── app.css: pending action is a readable button; settled state recedes ──
	ackBlock := cssBlock(t, css, ".reply-ack")
	contains(ackBlock, "border: 1px solid var(--line-2)", ".reply-ack keeps a visible border")
	contains(ackBlock, "color: var(--fg-2)", ".reply-ack text contrast raised to fg-2")
	contains(ackBlock, "font-weight: 550", ".reply-ack label is medium-weight")
	contains(ackBlock, "background: var(--bg)", ".reply-ack has a solid button surface")
	ackHover := cssBlock(t, css, ".reply-ack:hover")
	contains(ackHover, "background: var(--bg-2)", ".reply-ack hover wash")
	contains(ackHover, "color: var(--fg)", ".reply-ack hover text reaches fg")
	doneBlock := cssBlock(t, css, ".reply-ack-done")
	contains(doneBlock, "border: 0", ".reply-ack-done is borderless")
	contains(doneBlock, "background: transparent", ".reply-ack-done has no button surface")
	contains(doneBlock, "color: var(--fg-3)", ".reply-ack-done recedes to fg-3")

	// ── app.css: .pending-done quiet control with hover/focus reveal ─────────
	pdBlock := cssBlock(t, css, ".pending-done")
	contains(pdBlock, "color: var(--fg-3)", ".pending-done resting color muted")
	contains(pdBlock, "opacity: .62", ".pending-done resting opacity is light but discoverable")
	contains(pdBlock, "cursor: pointer", ".pending-done is a real button")
	contains(css, ".pending-bar:hover .pending-done", "bar hover reveals done control")
	contains(css, ".pending-item:hover .pending-done", "row hover reveals done control")
	contains(css, ".pending-done:focus-visible", "done control has focus-visible styling")
	contains(css, ".pending-more:active, .pending-done:active", "done control has press feedback")
	// Touch / narrow viewports: 40px row target, 36px bar target, stronger ink.
	contains(css, ".pending-item .pending-done { min-width: 40px; min-height: 40px; width: 40px; height: 40px; border-radius: 8px; }",
		"390px mobile row done target >= 40px")
	contains(css, ".pending-done { min-width: 36px; min-height: 36px; width: 36px; height: 36px; border-radius: 8px; }",
		"mobile bar done target >= 36px")
	contains(css, ".pending-done,\n  .pending-item .pending-done { opacity: .92; color: var(--fg-2); }",
		"coarse/narrow devices keep done control clearly visible")
	contains(css, ".pending-jump:focus-visible,\n.pending-done:focus-visible {", "done joins shared focus outline list")
	contains(css, ".pending-jump:focus-visible,\n  .pending-done:focus-visible { outline-color: Highlight; }", "forced-colors focus coverage")
	contains(css, ".pending-chev, .pending-done, .pending-item", "reduced-motion transition coverage includes pending-done")
	// Pending bar focuses strictly on active ask/opt/check items (never mixes pinned/later).
	notContains(css, ".pending-dot.is-later {", "retired .pending-dot.is-later removed")
	notContains(css, ".pending-kind.is-later {", "retired .pending-kind.is-later removed")
	notContains(css, ".pins-pop {", "deprecated standalone pins popover CSS removed")
	contains(css, ".np-pin-row {", "notebook pins row styling present")
}

// cssBlock extracts the first top-level rule body for the exact selector,
// mirroring the small helper used by the Node contract tests.
func cssBlock(t *testing.T, css, selector string) string {
	t.Helper()
	idx := strings.Index(css, selector+" {")
	if idx < 0 {
		// Selector lists / media-wrapped rules still contain "selector {" in
		// the simple single-selector cases we query; give a precise failure.
		t.Fatalf("CSS block for %q not found", selector)
	}
	open := strings.Index(css[idx:], "{")
	rest := css[idx+open+1:]
	close := strings.Index(rest, "}")
	if close < 0 {
		t.Fatalf("CSS block for %q is unterminated", selector)
	}
	return rest[:close]
}

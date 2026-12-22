package calico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRouterDocInlineCiteGuidanceContract(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatalf("read ROUTER.md: %v", err)
	}
	checkRouterDocBudget(t, b)
	doc := string(b)

	turnStart := strings.Index(doc, "## Turn & Reply\n")
	turnEnd := strings.Index(doc, "\n## Memory ")
	if turnStart < 0 || turnEnd <= turnStart {
		t.Fatalf("ROUTER.md missing ## Turn & Reply boundaries:\n%s", doc)
	}
	turnSec := strings.TrimSpace(doc[turnStart:turnEnd])

	for _, want := range []string{
		"briefly anchor who/where/why in sentence 1 + cite for context; weave linked worker names into the body.",
		"Link workers as `[name](#wID)`, sessions as `[title](#sID)`, and timers as `[title](#mID)`.",
		"Inline cites: `[label](#eID)`",
		"≤2/msg",
		"`messages.md`/context",
		"ONLY for non-adjacent/above",
		"cross-day reminders",
		"async wrap-ups",
		"open pending cards",
		"earlier decisions",
		"adjacent: skip recap/cites, lead with conclusion",
		"Cite label: 4-10 char phrase (`Thu freeze rule`, `legacy-flag card`)",
		"skip bare `#ID`, timestamps, or spam",
	} {
		if !strings.Contains(turnSec, want) {
			t.Fatalf("ROUTER.md Turn & Reply missing inline-cite rule %q:\n%s", want, turnSec)
		}
	}

	// Replies can mention names, but commands must still use worker IDs.
	if !strings.Contains(doc, "W: worker ID.") || !strings.Contains(doc, "timer add [--to WORKER]") ||
		strings.Contains(doc[turnEnd:], "worker names") {
		t.Fatalf("ROUTER.md must teach worker IDs for commands:\n%s", doc)
	}
	// Look up a session ID by keyword even without an @ mention.
	if !strings.Contains(doc, "`search \"q\"`, `session list [q]`") {
		t.Fatalf("ROUTER.md must teach finding session IDs:\n%s", doc)
	}

	// Strictly positive framing in Turn & Reply (no prohibition stacking).
	turnLower := strings.ToLower(turnSec)
	for _, neg := range []string{"never", "don't", "do not", "avoid", "instead of"} {
		if strings.Contains(turnLower, neg) {
			t.Fatalf("ROUTER.md Turn & Reply must stay strictly positive (found %q):\n%s", neg, turnSec)
		}
	}

	// Active instruction mirror stays synced.
	activeMirror := routerInstructionFile(sp.st.Settings.RouterKind)
	mb, err := os.ReadFile(filepath.Join(sp.routerDir(), activeMirror))
	if err != nil {
		t.Fatalf("read %s: %v", activeMirror, err)
	}
	if string(mb) != doc {
		t.Fatalf("%s diverged from ROUTER.md", activeMirror)
	}
}

package calico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWriteDreamInputIncludesTopicNoteMetadata(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	at := time.Date(2026, 12, 1, 13, 10, 25, 0, time.UTC)
	dir := sp.memDir()
	for _, name := range []string{"notes/beta.md", "notes/alpha.md", "notes/index.md", "notes/.hidden.md", "notes/archive/old.md", "notes/other.txt"} {
		mustWriteFileWithMod(t, filepath.Join(dir, name), "note body", at)
	}
	if err := os.Symlink(filepath.Join(dir, "notes", "alpha.md"), filepath.Join(dir, "notes", "linked.md")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sp.routerDir(), "dream", "input.md")
	if err := sp.writeDreamInput(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const want = `- "notes/alpha.md" | 9 bytes | modified 2026-12-01T13:10:25Z
- "notes/beta.md" | 9 bytes | modified 2026-12-01T13:10:25Z
`
	_, section, ok := strings.Cut(string(b), "## Topic note metadata\n\n")
	got, _, end := strings.Cut(section, "\n\n##")
	if !ok || !end || got != want {
		t.Fatalf("note metadata = %q, want %q", got, want)
	}
}

func TestDreamPromptSeparatesHumanPreferencesAndCodeGuardrailTODOs(t *testing.T) {
	t.Parallel()

	for _, askPerms := range []bool{false, true} {
		prompt := renderDreamPrompt("2026-12-07-0400", "calico", 10, "", askPerms)
		if strings.Contains(prompt, "{{") || strings.Contains(prompt, "}}") {
			t.Fatalf("unreplaced placeholder in dreamPrompt (askPerms=%v):\n%s", askPerms, prompt)
		}
		for _, want := range []string{
			"note metadata",
			"human preferences",
			"recurring mechanical errors",
			"`## Code Guardrail TODOs`",
			"dreams/2026-12-07-0400.md",
			"code or CLI guardrail",
			"Check their index links and recent context",
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("renderDreamPrompt(askPerms=%v) missing %q", askPerms, want)
			}
		}
	}

	// Verify dreamSummary and appendDreamVolumeStats stay compatible with a
	// dream journal that includes a trailing "## Code Guardrail TODOs" section.
	journalPath := filepath.Join(t.TempDir(), "2026-12-07-0400.md")
	journalBody := strings.Join([]string{
		"Archived 2 cold notes unread for 30 days and logged 1 code guardrail TODO.",
		"Skill candidates: release-audit",
		"",
		"- Archived `notes/old-vendor.md` and `notes/legacy-setup.md` to `notes/archive/`.",
		"",
		"## Code Guardrail TODOs",
		"- Repeated invalid `--flag` usage on worker spawn: validate CLI flags strictly before dispatch.",
	}, "\n")
	if err := os.WriteFile(journalPath, []byte(journalBody), 0o600); err != nil {
		t.Fatal(err)
	}
	appendDreamVolumeStats(journalPath, "- Memory volume: up-front 4.2 KB / 10.0 KB; messages 1.0 KB; open tasks 0.")

	if got := dreamSummary(journalPath); got != "Archived 2 cold notes unread for 30 days and logged 1 code guardrail TODO." {
		t.Fatalf("dreamSummary = %q", got)
	}
	b, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "## Code Guardrail TODOs") || !strings.Contains(string(b), "- Memory volume:") {
		t.Fatalf("journal missing expected sections after appendDreamVolumeStats:\n%s", string(b))
	}
}

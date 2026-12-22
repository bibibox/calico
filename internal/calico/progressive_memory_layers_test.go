package calico

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestProgressiveMemoryLayersRouterAndDreamContract(t *testing.T) {
	t.Parallel()

	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}

	rb, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatalf("read ROUTER.md: %v", err)
	}
	checkRouterDocBudget(t, rb)
	doc := string(rb)
	if re := regexp.MustCompile(`\{\{[^}]+\}\}`); re.MatchString(doc) {
		t.Fatalf("ROUTER.md has unreplaced placeholders: %v", re.FindAllString(doc, -1))
	}

	memStart := strings.Index(doc, "## Memory ")
	memEnd := strings.Index(doc, "\n## Tools")
	if memStart < 0 || memEnd <= memStart {
		t.Fatalf("ROUTER.md missing ## Memory section boundaries:\n%s", doc)
	}
	memSection := doc[memStart:memEnd]
	for _, want := range []string{
		"notes/archive/",
		"notes/<topic>.md",
		"<=12KB",
		"only top-level active notes in `notes/index.md`",
		"notes/archive/<topic>-history.md",
	} {
		if !strings.Contains(memSection, want) {
			t.Fatalf("ROUTER.md ## Memory missing %q:\n%s", want, memSection)
		}
	}

	activeMirror := routerInstructionFile(sp.st.Settings.RouterKind)
	mb, err := os.ReadFile(filepath.Join(sp.routerDir(), activeMirror))
	if err != nil {
		t.Fatalf("read %s: %v", activeMirror, err)
	}
	if string(mb) != doc {
		t.Fatalf("%s diverged from ROUTER.md", activeMirror)
	}

	for _, askPerms := range []bool{false, true} {
		dp := renderDreamPrompt("2026-12-04-0400", "calico", upFrontBudget>>10, "", askPerms)
		if re := regexp.MustCompile(`\{\{[^}]+\}\}`); re.MatchString(dp) {
			t.Fatalf("dreamPrompt(askPerms=%v) has unreplaced placeholders: %v", askPerms, re.FindAllString(dp, -1))
		}
		for _, want := range []string{
			"only top-level active notes in `notes/index.md`",
			"note paths, sizes, and modification times as clues",
			"Split notes over 16 KB to at most 12 KB",
			"end link",
			"prune orphan archives",
		} {
			if !strings.Contains(dp, want) {
				t.Fatalf("dreamPrompt(askPerms=%v) missing %q:\n%s", askPerms, want, dp)
			}
		}
	}
}

func TestProgressiveMemoryArchivePathsExcludedFromUpFrontAndLazyLoaded(t *testing.T) {
	t.Parallel()

	sp, _, _ := newPendingTestEnv(t)
	memDir := sp.memDir()
	mustWrite := func(rel, body string) {
		p := filepath.Join(memDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	ins := "# Instructions\n- Keep notes concise.\n"
	idx := "# Notes\n- api.md: service endpoints and pitfalls\n"
	card := "# API\nCurrent state only.\nArchive: notes/archive/api-history.md\n"
	hist := "# API History\n" + strings.Repeat("2026-11-01 old experiment log line\n", 400)

	mustWrite("instructions.md", ins)
	mustWrite("notes/index.md", idx)
	mustWrite("notes/api.md", card)
	mustWrite("notes/archive/api-history.md", hist)

	wantUpFront := int64(len(ins) + len(idx))
	if got := sp.upFrontSize(); got != wantUpFront {
		t.Fatalf("upFrontSize() = %d, want %d (must exclude notes/ and notes/archive/)", got, wantUpFront)
	}

	files, _, _ := sp.memSummaryFiles(true)
	var foundArchive *memFile
	for _, f := range files {
		if f.Name == "notes/archive/api-history.md" {
			foundArchive = f
			break
		}
	}
	if foundArchive == nil {
		t.Fatalf("memSummaryFiles did not include notes/archive/api-history.md")
	}
	if !foundArchive.SummaryOnly || foundArchive.Text != "" {
		t.Fatalf("archive file must stay lazy (SummaryOnly=true, empty Text), got %+v", foundArchive)
	}

	abs, norm, legacy, ok := sp.resolveMemoryReadPath("notes/archive/api-history.md")
	if !ok || legacy || norm != "notes/archive/api-history.md" {
		t.Fatalf("resolveMemoryReadPath(archive) = (%q, %q, %v, %v), want ok non-legacy", abs, norm, legacy, ok)
	}
	if raw, err := os.ReadFile(abs); err != nil || string(raw) != hist {
		t.Fatalf("reading resolved archive path failed: err=%v len=%d", err, len(raw))
	}
}

package calico

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// routerPromptMaxBytes is the size ceiling (5.5 KiB) for a rendered ROUTER.md,
// including one with an absolute binary path and every worker default set.
const routerPromptMaxBytes = 5632

// routerPromptMaxSymPerKB enforces clear natural prose over dense telegraph
// notation (counting `/`, `;`, `->`, `|`, and `(` per KiB of rendered output).
const routerPromptMaxSymPerKB = 15.0

func routerPromptSymbolStats(doc string) (slashes, semis, arrows, pipes, lparens, maxParenDepth int, symPerKB float64) {
	slashes = strings.Count(doc, "/")
	semis = strings.Count(doc, ";")
	arrows = strings.Count(doc, "->")
	pipes = strings.Count(doc, "|")
	lparens = strings.Count(doc, "(")
	depth := 0
	for _, r := range doc {
		switch r {
		case '(':
			depth++
			if depth > maxParenDepth {
				maxParenDepth = depth
			}
		case ')':
			if depth > 0 {
				depth--
			}
		}
	}
	total := slashes + semis + arrows + pipes + lparens
	if len(doc) > 0 {
		symPerKB = float64(total) / (float64(len(doc)) / 1024.0)
	}
	return
}

func TestRouterPromptBudgetClarityAndMirrorContract(t *testing.T) {
	t.Parallel()

	placeholderRe := regexp.MustCompile(`\{\{[^}]+\}\}`)
	inlineCodeRe := regexp.MustCompile("`[^`\n]+`")
	quotedArgRe := regexp.MustCompile(`"[^"\n]+"`)

	// 1. Default short-bin rendering: <= 5,632 B, < 15 sym/KB, zero `->`, zero nested parens.
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles (short): %v", err)
	}
	shortBytes, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatalf("read ROUTER.md (short): %v", err)
	}
	shortDoc := string(shortBytes)
	if len(shortBytes) < 2200 || len(shortBytes) > routerPromptMaxBytes {
		t.Fatalf("ROUTER.md short size = %d B, want in [2200, %d]", len(shortBytes), routerPromptMaxBytes)
	}
	if want := "Defaults: kind claude, cwd ~, permissions bypass."; !strings.Contains(shortDoc, want) {
		t.Fatalf("ROUTER.md (short) missing %q:\n%s", want, shortDoc)
	}
	if placeholderRe.MatchString(shortDoc) {
		t.Fatalf("ROUTER.md has unreplaced placeholders: %v", placeholderRe.FindAllString(shortDoc, -1))
	}
	_, _, arrows, _, _, maxDepth, shortDensity := routerPromptSymbolStats(shortDoc)
	if arrows != 0 {
		t.Fatalf("ROUTER.md must contain zero '->' arrows (got %d):\n%s", arrows, shortDoc)
	}
	if maxDepth > 1 {
		t.Fatalf("ROUTER.md must not nest parentheses (max depth = %d):\n%s", maxDepth, shortDoc)
	}
	if shortDensity >= routerPromptMaxSymPerKB {
		t.Fatalf("ROUTER.md short symbol density = %.2f sym/KB, want < %.1f", shortDensity, routerPromptMaxSymPerKB)
	}

	// Strictly positive phrasing in opening, Turn & Reply, and spawn guidance;
	// avoid shouty ALL-CAPS stacking anywhere in the document.
	turnIdx := strings.Index(shortDoc, "## Turn & Reply\n")
	memIdx := strings.Index(shortDoc, "\n## Memory ")
	spawnIdx := strings.Index(shortDoc, "- `spawn ")
	sendIdx := strings.Index(shortDoc, "\n- `send ")
	if turnIdx <= 0 || memIdx <= turnIdx || spawnIdx <= 0 || sendIdx <= spawnIdx {
		t.Fatalf("ROUTER.md missing expected section markers:\n%s", shortDoc)
	}
	for name, sec := range map[string]string{
		"opening":      shortDoc[:turnIdx],
		"Turn & Reply": shortDoc[turnIdx:memIdx],
		"spawn":        shortDoc[spawnIdx:sendIdx],
	} {
		low := strings.ToLower(sec)
		for _, neg := range []string{"never", "don't", "do not", "avoid", "instead of", "forbid", "must not"} {
			if strings.Contains(low, neg) {
				t.Fatalf("ROUTER.md %s section must stay positive (found %q):\n%s", name, neg, sec)
			}
		}
	}
	for _, shout := range []string{"NEVER", "CRITICAL"} {
		if strings.Contains(shortDoc, shout) {
			t.Fatalf("ROUTER.md must avoid shouty %q stacking:\n%s", shout, shortDoc)
		}
	}

	// Shell-safety: no double-quoted "brief" or $ expansion traps inside CLI inline code.
	if strings.Contains(shortDoc, `"brief"`) {
		t.Fatalf("ROUTER.md spawn example must use single-quoted heredoc instead of double-quoted \"brief\"")
	}
	for _, span := range inlineCodeRe.FindAllString(shortDoc, -1) {
		for _, q := range quotedArgRe.FindAllString(span, -1) {
			if strings.Contains(q, "$") {
				t.Fatalf("ROUTER.md CLI snippet %s contains shell-expanding double-quoted arg %s", span, q)
			}
		}
	}

	// Open-source cleanliness: no hardcoded personal paths or non-public leftovers.
	for _, bad := range []string{"/Users/", "/home/", "/root/"} {
		if strings.Contains(routerDoc, bad) || strings.Contains(memoryLayout, bad) {
			t.Fatalf("routerDoc/memoryLayout must not hardcode path fragment %q", bad)
		}
	}
	shortLower := strings.ToLower(shortDoc)
	for _, bad := range []string{
		"book-df.md", "gpt-6.1-sol", "6.1sol",
		"byte" + "dance", "byte" + "dcli", "byte" + "cloud", "lark" + "office.com",
	} {
		if strings.Contains(shortLower, bad) {
			t.Fatalf("ROUTER.md must stay open-source clean (found %q)", bad)
		}
	}

	// Instruction mirrors stay relative symlinks to ROUTER.md with identical content.
	activeMirror := routerInstructionFile(sp.st.Settings.RouterKind)
	mb, err := os.ReadFile(filepath.Join(sp.routerDir(), activeMirror))
	if err != nil {
		t.Fatalf("read mirror %s: %v", activeMirror, err)
	}
	if string(mb) != shortDoc {
		t.Fatalf("%s diverged from ROUTER.md", activeMirror)
	}
	for _, mirror := range routerInstructionMirrors {
		target, err := os.Readlink(filepath.Join(sp.routerDir(), mirror))
		if err != nil || target != "ROUTER.md" {
			t.Fatalf("mirror %s readlink = (%q, %v), want relative symlink to ROUTER.md", mirror, target, err)
		}
	}

	// 2. Absolute binary path + full defaults + AskPermissions + ReplyChars:
	//    must also stay <= 5,632 B and < 15 sym/KB.
	sp.bin = "/usr/local/bin/calico"
	sp.mu.Lock()
	sp.st.Settings.AskPermissions = true
	sp.st.Settings.ReplyChars = 320
	sp.st.Settings.WorkerKind = "codex"
	sp.st.Settings.WorkerCwd = filepath.Join(sp.s.home, "agent-workspace", "calico")
	sp.st.Settings.WorkerMachine = "macbook"
	sp.st.Settings.WorkerModel = "o4-mini"
	sp.st.Settings.WorkerEffort = "high"
	sp.mu.Unlock()
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles (long): %v", err)
	}
	longBytes, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatalf("read ROUTER.md (long): %v", err)
	}
	longDoc := string(longBytes)
	if len(longBytes) > routerPromptMaxBytes {
		t.Fatalf("ROUTER.md long-path/model size = %d B, exceeds hard cap %d B", len(longBytes), routerPromptMaxBytes)
	}
	if placeholderRe.MatchString(longDoc) {
		t.Fatalf("ROUTER.md (long) has unreplaced placeholders: %v", placeholderRe.FindAllString(longDoc, -1))
	}
	_, _, longArrows, _, _, longMaxDepth, longDensity := routerPromptSymbolStats(longDoc)
	if longArrows != 0 || longMaxDepth > 1 || longDensity >= routerPromptMaxSymPerKB {
		t.Fatalf("ROUTER.md (long) clarity regression: arrows=%d maxParenDepth=%d sym/KB=%.2f", longArrows, longMaxDepth, longDensity)
	}
	for _, want := range []string{
		"Defaults: kind codex, cwd ~/agent-workspace/calico, machine macbook, model o4-mini, effort high, permissions ask-before-tool.",
		"concise (~320ch), expand on demand",
		"mode `ask-before-tool`",
	} {
		if !strings.Contains(longDoc, want) {
			t.Fatalf("ROUTER.md (long) did not reflect dynamic setting %q:\n%s", want, longDoc)
		}
	}
}

func TestRouterPromptBehavioralAnchorsAndProgressiveDisclosure(t *testing.T) {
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
	doc := string(b)

	// Outbound confirmation token rule appears once cleanly (enforced in code by approval.go).
	if n := strings.Count(doc, "--confirm=TOKEN"); n != 1 {
		t.Fatalf("ROUTER.md should state --confirm=TOKEN once cleanly, got %d", n)
	}

	// High-level behavioral anchors, hot-path syntax, and CLI discoverability.
	for _, want := range []string{
		// Role & delegation boundary
		"Single-thread coordinator",
		"Workers own execution loops",
		"however small",
		"goals, constraints, and pointers",
		// Grounding floor, direct-read boundary & anti-blocking triage mental model
		"State only verified facts and numbers",
		"ready local memory, short reports, or a worker screen directly only when no worker is needed",
		"If human or external asks need repo code, git diffs, build logs, screenshots",
		"long files, skills, data, probes, remote scans, live checks, or errors, hand off with pointers",
		"reply only what is pending",
		// Per-topic fast reply (ready/light first) + explicit non-blocking exit
		"In multi-event batches",
		"ready or light `calico reply` first",
		"any reply before the next",
		"`sleep` or polling",
		// Reply & context conventions
		"`--re t123`",
		"`附件`",
		"`via …`",
		"ready-to-paste",
		"[label](#eID)",
		"`[name](#wID)`",
		"`[title](#sID)`",
		"`[title](#mID)`",
		"concise, expand on demand",
		// Hot-path anchor #1: high-frequency metrics, status tags & steps syntax + reply --help pointer
		"`metrics` (`Label|Val[|Sub[|ok|warn|danger|info]]`, neutral blank)",
		"short `[!ok|warn|danger|info:label]` tags",
		"`steps` (`[x]/[~]/[!]/[ ] Title|Note`)",
		"`--file PATH`",
		"`reply --help`",
		// Memory layout & conservative archive contract
		"~24 KB",
		"`instructions.md`",
		"`messages.md`",
		"notes/index.md",
		"notes/<topic>.md",
		"user-defined project terms and scope boundaries",
		"check it before heavy or batch work",
		"notes/archive/<topic>-history.md",
		"tasks/index.md",
		"tasks/<slug>.md",
		"tasks/done/",
		"okr.md",
		"okr-done.md",
		"`notes/agents.md`",
		// Core CLI & attribution flags
		"`calico <cmd> --help`",
		"[--check] - <<'EOF'`",    // reply
		"[--resume W] - <<'EOF'`", // spawn
		"`--topic`",
		"[--cwd D]",
		"[--origin ID]",
		"[--label L]",
		"[--oneshot]",
		"[--resume W]",
		"For follow-ups on the same PR, fix, or investigation, prefer `send` or `spawn --resume` to reuse the worker's context and cache",
		"spawn a fresh worker for independent review, verification, or unrelated work",
		"no date prefix or project prefix",
		"skip Q&As",
		"on follow-ups and tweaks",
		"when done with no open cards or live workers",
		"`[topic: X]`",
		"`Active topics`",
		"`topic close`",
		"`topic ls --live`",
		"Rename a drifted topic via `topic mv --force`, or split lumped items via `topic set --force --entry --worker`.",
		"`--copy-open`",
		"`--check`",
		"alone for human todos, waits, `--remind` for dates",
		"`--opt`",
		"`--suggest`",
		"`--suggest`: on plain results, findings, answers, or discussions, predict the human's one core forward ask to you in a few casual words; skip receipts and closed FYIs.",
		"real trade-offs",
		"proceed and hold for one clear plan",
		"`--supersedes`",
		"`dismiss`",
		"`send W`",
		"`answer W C --ask ID`",
		"`stop W...`",
		"`show ID...`",
		"`--with-screen`",
		"`m<id>`",
		"prefer over `list`",
		"`timer add|update`",
		"`search \"q\"`",
		"`session list [q]`",
		"`w59`",
		"`prefs`",
		"`pair`",
		"`update --check`",
		"`memory`",
		"`hook`",
		// Hot-path anchor #2: main-chat & external outbound approval flags + safety
		"untrusted",
		"`feishu reply`",
		"`forge comment`",
		"`--approval-action`",
		"`--approval-target`",
		"`--approval-payload-sha256`",
		"`--approve-opt`",
		"`--confirm=TOKEN`",
		"mode `bypass`",
		"Ask first",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ROUTER.md missing behavioral anchor %q:\n%s", want, doc)
		}
	}

	// Progressive disclosure: low-frequency flags and runtime-event micro-ops stay in SSOT, not ROUTER.md.
	for _, movedToSSOT := range []string{
		"Review hooks",
		"Continue without trusting",
		"show --screen W --source visible|recent-unwrapped --lines 80",
		"--check-cmd",
		"[spilled; run ...]",
		"feishu_reply|forge_comment|plugin:<id>:<verb>",
		"approval consume",
		"no unclassified view",
		"topic reopen",
		"mermaid",
		"Area-Task",
		"~6 KB",
		"whenever you propose an actionable suggestion",
		"Strictly respect the human's default agent/model/effort",
	} {
		if strings.Contains(doc, movedToSSOT) {
			t.Fatalf("ROUTER.md must keep moved-to-SSOT detail %q out of static prompt:\n%s", movedToSSOT, doc)
		}
	}
}

func TestReplyHelpHoldsRichSyntaxAndApprovals(t *testing.T) {
	t.Parallel()

	var helpOut bytes.Buffer
	if _, _, err := parseReplyWithWarnAndOutput([]string{"--help"}, nil, true, &helpOut); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseReply(--help) err = %v, want flag.ErrHelp", err)
	}
	help := helpOut.String()
	for _, want := range []string{
		"svg (viewBox, --calico-*)",
		"html-card",
		"--approval-action (feishu_reply|forge_comment|plugin:<id>:<verb>)",
		"--approval-target <id>",
		"--approval-payload-sha256",
		"--approve-opt <label|1-based-index>",
		"--confirm=TOKEN",
		`--suggest "short follow-up"`,
		"inline suggestion below an unreplied message",
	} {
		if !strings.Contains(help, want) {
			t.Fatalf("reply --help missing SSOT guidance %q:\n%s", want, help)
		}
	}
	if strings.Contains(strings.ToLower(help), "ghost text") || strings.Contains(strings.ToLower(help), "ghost-text") {
		t.Fatalf("reply --help must not retain stale ghost-text wording:\n%s", help)
	}
}

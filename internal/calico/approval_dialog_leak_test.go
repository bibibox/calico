package calico

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseApprovalDoesNotLeakPriorToolOutput(t *testing.T) {
	t.Parallel()

	t.Run("ask_user_question_with_top_mid_and_bottom_rules", func(t *testing.T) {
		t.Parallel()
		screen := strings.Join([]string{
			"● Stop Task (task-9f2a)",
			"  ⎿  Stopped background task task-9f2a",
			"",
			"● Monitor (watch build)",
			"  ⎿  Process exited cleanly",
			"",
			"● Read 1 file (ctrl+o to expand)",
			"───────────────────────────────────────────────────────────────────────────────",
			" ☐ Scope  ☐ Confirm  ✔ Submit",
			"",
			"  Which files should we include in the patch?",
			"",
			"  ❯ 1. Changed files only",
			"       Minimal patch set",
			"    2. All tracked files",
			"       Full snapshot",
			"    3. Type something.",
			"───────────────────────────────────────────────────────────────────────────────",
			"    4. Chat about this",
			"───────────────────────────────────────────────────────────────────────────────",
			"Enter to select · ↑/↓ to navigate · Esc to cancel",
		}, "\n")

		if !screenAsks(screen) {
			t.Fatal("screenAsks should detect AskUserQuestion dialog")
		}
		a := parseApproval(screen)
		if len(a.Choices) != 4 {
			t.Fatalf("choices = %d (%+v), want 4", len(a.Choices), a.Choices)
		}
		if a.Choices[0].Label != "Changed files only" || !a.Choices[0].Current || a.Choices[3].Label != "Chat about this" {
			t.Fatalf("unexpected choices: %+v", a.Choices)
		}
		if !strings.Contains(a.Question, "Which files should we include in the patch?") {
			t.Fatalf("Question missing prompt: %q", a.Question)
		}
		for _, leaked := range []string{"Stop Task", "Stopped background task", "Monitor", "Process exited", "Read 1 file"} {
			if strings.Contains(a.Question, leaked) {
				t.Fatalf("Question leaked prior tool output %q:\n%q", leaked, a.Question)
			}
		}
	})

	t.Run("titled_rule_as_upper_boundary", func(t *testing.T) {
		t.Parallel()
		screenWithBody := strings.Join([]string{
			"● Stop Task (task-1)",
			"  ⎿  Stopped",
			"╭─ Confirm deployment ──────────────────────────────────────────╮",
			"│  Target: staging",
			"│  ❯ 1. Yes",
			"│    2. No",
			"╰───────────────────────────────────────────────────────────────╯",
		}, "\n")
		a := parseApproval(screenWithBody)
		if len(a.Choices) != 2 {
			t.Fatalf("choices = %+v, want 2", a.Choices)
		}
		if strings.Contains(a.Question, "Stop Task") || strings.Contains(a.Question, "Stopped") {
			t.Fatalf("Question leaked tool output across titled rule: %q", a.Question)
		}
		if !strings.Contains(a.Question, "Confirm deployment") || !strings.Contains(a.Question, "Target: staging") {
			t.Fatalf("Question should keep titled rule heading and body, got: %q", a.Question)
		}
		if !strings.HasPrefix(a.Question, "  Confirm deployment\n\n  Target: staging") {
			t.Fatalf("titled rule heading should match body indentation, got: %q", a.Question)
		}

		screenTitleOnly := strings.Join([]string{
			"● Stop Task (task-2)",
			"  ⎿  Stopped",
			"╭─ Select an option ────────────────────────────────────────────╮",
			"│ ❯ 1. Option A",
			"│   2. Option B",
			"╰───────────────────────────────────────────────────────────────╯",
		}, "\n")
		a2 := parseApproval(screenTitleOnly)
		if a2.Question != "Select an option" {
			t.Fatalf("title-only titled rule Question = %q, want %q", a2.Question, "Select an option")
		}

		screenTitledTab := strings.Join([]string{
			"● Stop Task (task-3)",
			"  ⎿  Stopped",
			"─────── AskUserQuestion ────────────────────────────────────────",
			" ☐ Scope  ✔ Submit",
			"",
			"Which scope do you prefer?",
			"❯ 1. Local",
			"  2. Global",
			"────────────────────────────────────────────────────────────────",
			"  3. Chat about this",
		}, "\n")
		a3 := parseApproval(screenTitledTab)
		if strings.Contains(a3.Question, "Stop Task") || strings.Contains(a3.Question, "AskUserQuestion") {
			t.Fatalf("titled tab dialog Question should not leak tool output or duplicate chrome title: %q", a3.Question)
		}
		if !strings.Contains(a3.Question, "Which scope do you prefer?") {
			t.Fatalf("titled tab dialog missing question: %q", a3.Question)
		}
	})

	t.Run("no_top_rule_falls_back_to_tab_line", func(t *testing.T) {
		t.Parallel()
		screen := strings.Join([]string{
			"● Stop Task (task-1)",
			"  ⎿  Stopped task-1",
			"● Monitor (watch test)",
			"  ⎿  Exited 0",
			"Read 1 file (ctrl+o to expand)",
			"",
			" ← ☒ Step 1  ☐ Scope  ✔ Submit",
			"",
			"  Which scope should we update?",
			"",
			"  ❯ 1. Local only",
			"    2. Workspace",
			"────────────────────────────────────────────────────────────────",
			"    3. Chat about this",
			"Enter to select · ↑/↓ to navigate · Esc to cancel",
		}, "\n")
		a := parseApproval(screen)
		if len(a.Choices) != 3 {
			t.Fatalf("choices = %+v, want 3", a.Choices)
		}
		if !strings.Contains(a.Question, "Which scope should we update?") {
			t.Fatalf("Question missing prompt: %q", a.Question)
		}
		for _, leaked := range []string{"Stop Task", "Monitor", "Read 1 file", "Exited 0"} {
			if strings.Contains(a.Question, leaked) {
				t.Fatalf("Question leaked %q without top rule:\n%q", leaked, a.Question)
			}
		}
	})

	t.Run("no_top_rule_no_tab_falls_back_after_tool_output", func(t *testing.T) {
		t.Parallel()
		screen := strings.Join([]string{
			"● Stop Task (task-1)",
			"  ⎿  Stopped task-1",
			"     exit status 0",
			"● Monitor (watch)",
			"  ⎿  Done",
			"Read 1 file (ctrl+o to expand)",
			"",
			"  Do you want to proceed with the migration?",
			"",
			"  ❯ 1. Yes",
			"    2. No",
			"────────────────────────────────────────────────────────────────",
			"Enter to confirm · Esc to cancel",
		}, "\n")
		a := parseApproval(screen)
		if len(a.Choices) != 2 {
			t.Fatalf("choices = %+v, want 2", a.Choices)
		}
		if strings.TrimSpace(a.Question) != "Do you want to proceed with the migration?" {
			t.Fatalf("Question = %q, want only migration prompt", a.Question)
		}
	})

	t.Run("preserves_legitimate_checkmarks_bullets_and_enter_notes", func(t *testing.T) {
		t.Parallel()
		checkScreen := strings.Join([]string{
			"Changes ready to commit:",
			"✔ All unit tests passed",
			"✔ Lint clean",
			"Do you want to push?",
			"❯ 1. Yes",
			"  2. No",
		}, "\n")
		a1 := parseApproval(checkScreen)
		if !strings.Contains(a1.Question, "Changes ready to commit:") || !strings.Contains(a1.Question, "All unit tests passed") {
			t.Fatalf("legitimate checkmark prose truncated: %q", a1.Question)
		}

		bulletScreen := strings.Join([]string{
			"Security notice:",
			"● This action removes temporary files",
			"Do you want to continue?",
			"❯ 1. Yes",
			"  2. No",
		}, "\n")
		a2 := parseApproval(bulletScreen)
		if !strings.Contains(a2.Question, "Security notice:") || !strings.Contains(a2.Question, "temporary files") {
			t.Fatalf("legitimate bullet prose truncated: %q", a2.Question)
		}

		blankBeforeRule := strings.Join([]string{
			"● Stop Task (task-1)",
			"",
			"────────────────────────────────────────────────────────────────",
			"❯ 1. Yes",
			"  2. No",
		}, "\n")
		a3 := parseApproval(blankBeforeRule)
		if strings.Contains(a3.Question, "Stop Task") {
			t.Fatalf("rule immediately above choices leaked prior tool output: %q", a3.Question)
		}

		ruleAbovePressEnter := strings.Join([]string{
			"  Security notes:",
			"  1. Review code carefully.",
			"  2. Only run in trusted folders.",
			"────────────────────────────────────────────────────────────────",
			"  Press Enter to continue",
		}, "\n")
		a4 := parseApproval(ruleAbovePressEnter)
		if !strings.Contains(a4.Question, "Security notes:") || !strings.Contains(a4.Question, "Review code carefully.") {
			t.Fatalf("bottom divider above Press Enter wiped prose: %q", a4.Question)
		}
	})
}

func TestReadDialogDoesNotLeakPriorToolOutputJS(t *testing.T) {
	t.Parallel()
	requireNode(t)

	// Also exercise the real end-to-end backend -> frontend handoff.
	fullScreen := strings.Join([]string{
		"● Stop Task (task-9f2a?force=1)",
		"  ⎿  Stopped background task task-9f2a",
		"",
		"● Monitor (watch build)",
		"  ⎿  Done",
		"",
		"Read 1 file (ctrl+o to expand)",
		"───────────────────────────────────────────────────────────────────────────────",
		"  ☐ Scope  ✔ Submit",
		"",
		"  Which files should we include?",
		"",
		"  ❯ 1. Changed files only",
		"    2. All tracked files",
		"───────────────────────────────────────────────────────────────────────────────",
		"    3. Chat about this",
		"───────────────────────────────────────────────────────────────────────────────",
		"Enter to select · ↑/↓ to navigate · Esc to cancel",
	}, "\n")
	parsedApproval := parseApproval(fullScreen)
	e2eQuestionJSON, err := json.Marshal(parsedApproval.Question)
	if err != nil {
		t.Fatal(err)
	}

	root := filepath.Join("..", "..")
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const webBundle = require("./scripts/web-bundle.cjs");
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const webAppSrc = webBundle.readWebAppJS();
const e2eQuestion = ` + string(e2eQuestionJSON) + `;

{
  const label = "web/app.js", appSrc = webAppSrc;
  const ctx = vm.createContext({
    console, Map, Set, Array, Object, String, Number, Boolean, RegExp, JSON, Math,
    navigator: { language: "zh-CN" },
    localStorage: { getItem: () => null, setItem() {}, removeItem() {} },
  });
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  vm.runInContext(i18nSrc, ctx);

  const start = appSrc.indexOf("const CJK =");
  const end = appSrc.indexOf("// Under the router's dialog, where the Hub says", start);
  assert.ok(start > 0 && end > start, label + ": readDialog slice located");
  const slice = appSrc.slice(start, end) + "\nwindow.__readDialog = readDialog;";
  ctx.tx = (k, fb) => fb;
  vm.runInContext(slice, ctx);

  // 1) Column-0 tool output above AskUserQuestion tab line must be truncated before computing base & q.
  const leakedAsk = [
    "● Stop Task (task-9f2a?force=1)",
    "  ⎿  Stopped background task task-9f2a",
    "● Monitor (watch?all=1)",
    "  ⎿  Process exited",
    "Read 1 file (ctrl+o to expand)",
    "",
    "  ☐ Scope  ✔ Submit",
    "",
    "  Select the target scope for this update.",
    "",
    "    ./internal/calico/chat_approval.go",
    "",
    "  Which files should we include?",
  ].join("\n");
  const r1 = ctx.__readDialog(leakedAsk);
  assert.equal(r1.q, "Which files should we include?", label + ": headline must be real AskUserQuestion prompt");
  assert.equal(r1.blocks.length, 2, label + ": should keep prose paragraph and deeper-indented code path");
  assert.equal(r1.blocks[0].code, false, label + ": indented dialog prose must NOT become code block");
  assert.equal(r1.blocks[0].text, "Select the target scope for this update.");
  assert.equal(r1.blocks[1].code, true, label + ": deeper-indented path remains code block");
  assert.equal(r1.blocks[1].text, "./internal/calico/chat_approval.go");
  for (const b of r1.blocks) {
    assert.equal(/Stop Task|Monitor|Read 1 file|Scope/.test(b.text), false, label + ": leaked history/tab in block: " + b.text);
  }

  // 2) Tab bar variants (← ☒ ... ✔ Submit, and tab-only without trailing prose).
  const tabOnlyLeaked = [
    "● Stop Task (id=1?)",
    "  ⎿  Stopped",
    "  ← ☒ Step 1  ✔ Submit",
  ].join("\n");
  const r2 = ctx.__readDialog(tabOnlyLeaked);
  assert.equal(r2.q, "要继续吗？", label + ": tab-only fallback must not promote prior tool output");
  assert.equal(r2.blocks.some((b) => /Stop Task|Stopped/.test(b.text)), false, label + ": tab-only must strip above tab");

  // 3) No tab bar, but column-0 prior tool output precedes an indented confirmation prompt.
  const noTabLeaked = [
    "● Stop Task (id=42?quiet=1)",
    "  ⎿  Stopped task 42",
    "     exit status 0",
    "● Monitor",
    "  ⎿  Done",
    "Read 1 file (ctrl+o to expand)",
    "",
    "  Do you want to proceed with deployment?",
  ].join("\n");
  const r3 = ctx.__readDialog(noTabLeaked);
  assert.equal(r3.q, "Do you want to proceed with deployment?", label + ": no-tab prompt must not promote tool output");
  assert.equal(r3.blocks.length, 0, label + ": no-tab prior tool output stripped cleanly");

  // 4) Unrecognized ● tool line without tab or ⎿ must still never be promoted to title q.
  const unknownToolOnly = [
    "● CustomPluginSync --url=https://example.test/api?ok=1",
  ].join("\n");
  const r4 = ctx.__readDialog(unknownToolOnly);
  assert.equal(r4.q, "要继续吗？", label + ": bullet tool line must never become headline q");

  // 5) Legitimate checkmark prose inside dialog stays intact.
  const legitChecks = [
    "Changes ready to commit:",
    "✔ All unit tests passed",
    "Do you want to push?",
  ].join("\n");
  const r5 = ctx.__readDialog(legitChecks);
  assert.equal(r5.q, "Do you want to push?", label + ": legitimate checkmark dialog headline");
  assert.equal(r5.blocks.some((b) => b.text.includes("Changes ready to commit:")), true, label + ": heading preserved");

  // 6) End-to-end backend parseApproval -> frontend readDialog check.
  const rE2E = ctx.__readDialog(e2eQuestion);
  assert.equal(rE2E.q, "Which files should we include?", label + ": e2e headline");
  assert.equal(rE2E.blocks.length, 0, label + ": e2e blocks clean");
}
console.log("READ_DIALOG_LEAK_REGRESSION_OK");
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("readDialog regression JS test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "READ_DIALOG_LEAK_REGRESSION_OK") {
		t.Fatalf("missing marker:\n%s", string(out))
	}
}

package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

// Real screens from claude 2.1 on herdr 0.8, which reports both as "idle".
const idleClaude = `           Claude Code v2.1.325
 ▐▛███▛█   gateway-model/demo-model[1m]
▝▜██████▀  API Usage Billing
 ▝▝   ▝▝   /…/home/u/.calico/router

  ⎿  SessionStart:startup hook error
  ⎿  Failed with non-blocking status code:
     node:internal/modules/cjs/loader:1433

● 已回复：自我介绍 + hostname（devbox-01），两条测试
  消息内容相同，合并为一条回复。

✻ Worked for 14s · done 5:11 AM

──────────────────────────────────────────────────────
❯ Try "edit <filepath> to..."
──────────────────────────────────────────────────────
  ⏸ manual mode on · ? for shortcuts
`

const trustDialog = ` Accessing workspace:
 /data/home/u/.calico
 Quick safety check: Is this a project you created or
 one you trust? (Like your own code, a well-known
 open source project, or work from your team). If
 not, take a moment to review what's in this folder
 first.
 Claude Code'll be able to read, edit, and execute
 files here.
 Security guide
 ❯ 1. Yes, I trust this folder
   2. No, exit
 Enter to confirm · Esc to cancel
`

const wrappedMenu = `─────────────────────────────────────────────────────
 Read file
 Symlink target: /data/home/u/.calico/up
 loads/20261117/0d224b-number.png

╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌
 Read(/home/u/.calico/uploads/20261117/0d2
 24b-number.png)
╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌
 Do you want to proceed?
 ❯ 1. Yes
   2. Yes, allow reading from
      /home/u/.calico/uploads/20261117 and
      /data/home/u/.calico/uploads/2026
      1117 during this session
   3. No

 Esc to cancel · Tab to amend`

func TestWrappedChoices(t *testing.T) {
	t.Parallel()
	a := parseApproval(wrappedMenu)
	if len(a.Choices) != 3 || !a.Choices[0].Current || !strings.HasPrefix(a.Choices[1].Label, "Yes, allow reading from /home/u") || a.Choices[2].Label != "No" {
		t.Fatalf("choices: %+v", a.Choices)
	}
	if !strings.HasSuffix(a.Question, "Do you want to proceed?") || !strings.Contains(a.Question, "Read file") {
		t.Fatalf("question: %q", a.Question)
	}
}

func TestScreenAsks(t *testing.T) {
	t.Parallel()
	if screenAsks(idleClaude) {
		t.Error("idle prompt taken for a question")
	}
	if !screenAsks(trustDialog) {
		t.Error("trust dialog not seen")
	}
	if !screenAsks(cursorTrust) {
		t.Error("cursor-style trust dialog not seen")
	}
}

const cursorTrust = ` Claude Code'll be able to read, edit, and execute
 files here.
 Security guide
 ❯ No, exit
   Yes, I trust this folder
 Enter to confirm · Esc to cancel
`

const trustFull = `u@host:~/calico-card-test$ claude

──────────────────────────────────────────────────────
 Accessing workspace:

 /data/home/u/calico-card-test

 Quick safety check: Is this a project you created or
 one you trust? (Like your own code, a well-known
 open source project, or work from your team). If
 not, take a moment to review what's in this folder
 first.

 Claude Code'll be able to read, edit, and execute
 files here.

 Security guide

 ❯ No, exit
   Yes, I trust this folder

 Enter to confirm · Esc to cancel
`

func TestApprovalKeepsParagraphs(t *testing.T) {
	t.Parallel()
	a := parseApproval(trustFull)
	if len(a.Choices) != 2 {
		t.Fatalf("choices: %+v", a.Choices)
	}
	if strings.Contains(a.Question, "$ claude") {
		t.Errorf("question starts above the dialog:\n%s", a.Question)
	}
	if !strings.HasPrefix(a.Question, " Accessing workspace:\n\n") || !strings.Contains(a.Question, "\n\n Quick safety check:") {
		t.Errorf("paragraphs lost:\n%q", a.Question)
	}
}

// The router quoted a worker's trust dialog, then went back to its prompt.
const quotedDialog = `> [calico] 1 new event

  #t132 · chat:main · worker · from paper-ref-checker · 20:20
    worker paper-ref-checker is BLOCKED waiting for a human approval/answer in its
  terminal. Screen:
    Accessing workspace:
    /data/home/u/agent-workspace
    Do you trust the contents of this project?
    Antigravity CLI requires permission to read, edit, and execute files here.
    > Yes, I trust this folder
      No, exit
      ↑/↓ Navigate · enter Confirm
                                                     auto · Gemini 4 Carbon ·
  high

  Reply to the human only via ` + "`calico reply`" + `.

○ Thought for 5.8s (I realized I was wrong in telling the user that no prompt was expected)
● Ran (C=/data/home/u/.local/bin/calico; $C reply "说错了") (ctrl+o to expand)

  paper-ref-checker is stuck waiting for you to approve folder access, so it hasn't started
  the check yet.

───────────────────────────────────────────────────────────────────────────────
>
───────────────────────────────────────────────────────────────────────────────
? for shortcuts                                         auto · Claude Opus 5.5 · medium`

// The same dialog, live in an agy pane.
const agyTrust = ` Accessing workspace:
 /data/home/u/agent-workspace
 Do you trust the contents of this project?
 Antigravity CLI requires permission to read, edit, and execute files here.
 > Yes, I trust this folder
   No, exit
   ↑/↓ Navigate · enter Confirm
                                                     auto · Gemini 4 Carbon · high`

func TestScreenAsksQuoted(t *testing.T) {
	t.Parallel()
	if screenAsks(quotedDialog) {
		t.Error("a dialog quoted in the transcript counted as a question")
	}
	if !screenAsks(agyTrust) {
		t.Error("agy's trust dialog not seen")
	}
}

// Claude's AskUserQuestion box: descriptions under the options, and the last
// option set apart by a rule.
const askBox = `───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
 ☐ Color

Which color for the button?

❯ 1. Red
     warm
  2. Blue
     calm
  3. Green
     fresh
  4. Type something.
───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
  5. Chat about this

Enter to select · ↑/↓ to navigate · Esc to cancel`

func TestAskBox(t *testing.T) {
	t.Parallel()
	if !screenAsks(askBox) {
		t.Fatal("not seen as a question")
	}
	a := parseApproval(askBox)
	if len(a.Choices) != 5 || a.Choices[0].Label != "Red" || a.Choices[0].Desc != "warm" || !a.Choices[0].Current ||
		a.Choices[2].Desc != "fresh" || a.Choices[4].Text != "5" || a.Choices[4].Label != "Chat about this" {
		t.Fatalf("choices: %+v", a.Choices)
	}
	if got := strings.Join(a.Choices[0].Keys, ","); got != "enter" {
		t.Fatalf("choice 0 keys: %q", got)
	}
	if got := strings.Join(a.Choices[4].Keys, ","); got != "down,down,down,down,enter" {
		t.Fatalf("choice 4 keys (across descriptions and rule): %q", got)
	}
	if !strings.HasSuffix(a.Question, "Which color for the button?") {
		t.Fatalf("question: %q", a.Question)
	}
}

// Claude Code 2.1.355's question boxes, as its screen showed them: one
// question, with Chinese wrapped by width; one of several, as tabs; one that
// takes several answers, ending in a row without a number.
const (
	askOne = `───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
  Ask · 动效减法

  这一波减掉哪些？
  ❯ 1. 减三个 (Recommended)
       去掉文字流光、展开后的节点呼吸、计划条的爪印按压；主对话工作中那一行的同款流光一并去掉。留下猫眼、当前步骤的转
       圈、页头转圈、三个点，并把两处转圈的周期统一。
    2. 这一波不动动效
       只收三处聚焦环的位置问题，动效以后再说。
    3. Type something else

  ↑/↓ to navigate · enter to select · esc to cancel`
	askTabs = `───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
  Ask  颜色 ✔   大小   Submit

  大小？
  ❯ 1. [✔] 大
           L
    2. [ ] 小
           S
    3. [ ] Type something else
       Next

  ↑/↓ to navigate · ←/→ to switch · space to toggle · esc to cancel`
	// Claude Code 2.1.337's.
	askOldTicks = `────────────────────────────────────────────────────────────────────────────────
←  ☐ 大小  ✔ Submit  →

大小？

❯ 1. [ ] 大
         L
  2. [ ] 小
         S
  3. [ ] Type something
     Submit
────────────────────────────────────────────────────────────────────────────────
  4. Chat about this

Enter to select · ↑/↓ to navigate · Esc to cancel`
)

// The row of a question box that is an input box takes text, not a pick,
// while it is empty; the row that hands several answers in is a choice
// wherever the cursor is.
func TestAskBoxInputRow(t *testing.T) {
	t.Parallel()
	moved := strings.NewReplacer("❯ 1.", "  1.")
	for name, c := range map[string]struct {
		screen string
		rows   string // label=keys, the input row's in brackets
		to     string // takesText's keys, then the one that hands it in; "-" for none taken
	}{
		"before 2.1.355": {askBox, "Red=enter|Blue=down enter|Green=down down enter|<Type something.>|Chat about this=down down down down enter", "down down down+enter"},
		"one":            {askOne, "减三个 (Recommended)=enter|这一波不动动效=down enter|<Type something else>", "down down+enter"},
		"on the row":     {strings.Replace(moved.Replace(askOne), "  3. Type", "❯ 3. Type", 1), "减三个 (Recommended)=up up enter|这一波不动动效=up enter|<Type something else>", "+enter"},
		"typed there":    {strings.Replace(moved.Replace(askOne), "  3. Type something else", "❯ 3. 都留着", 1), "减三个 (Recommended)=up up enter|这一波不动动效=up enter|都留着=enter", "-"},
		"several":        {askTabs, "[✔] 大=enter|[ ] 小=down enter|<[ ] Type something else>|Next=down down down enter", "down down+down"},
		"on Next":        {strings.Replace(moved.Replace(askTabs), "     Next", "❯    Next", 1), "[✔] 大=up up up enter|[ ] 小=up up enter|<[ ] Type something else>|Next=enter", "up+down"},
		"several, old":   {askOldTicks, "[ ] 大=enter|[ ] 小=down enter|<[ ] Type something>|Submit=down down down enter|Chat about this=down down down down enter", "down down+down"},
		"old, on Submit": {strings.Replace(moved.Replace(askOldTicks), "     Submit", "❯    Submit", 1), "[ ] 大=up up up enter|[ ] 小=up up enter|<[ ] Type something>|Submit=enter|Chat about this=down enter", "up+down"},
		"a menu alike":   {"Pick one\n❯ 1. Compact\n  2. Type something else\n\nEnter to confirm · Esc to cancel", "Compact=enter|Type something else=down enter", "-"},
	} {
		a, asks := screenAsk(c.screen)
		var rows []string
		for _, ch := range a.Choices {
			row := ch.Label + "=" + strings.Join(ch.Keys, " ")
			if ch.Act == askType {
				row = "<" + ch.Label + ">"
			}
			rows = append(rows, row)
		}
		keys, done, ok := takesText(a)
		to := "-"
		if ok {
			to = strings.Join(keys, " ") + "+" + done
		}
		if got := strings.Join(rows, "|"); !asks || got != c.rows || to != c.to || a.Freeform != ok {
			t.Errorf("%s: asks %v, rows %q, text after %q, freeform %v; want %q, %q", name, asks, got, to, a.Freeform, c.rows, c.to)
		}
	}
	a, _ := screenAsk(askOne)
	if want := "去掉文字流光、展开后的节点呼吸、计划条的爪印按压；主对话工作中那一行的同款流光一并去掉。留下猫眼、当前步骤的转圈、页头转圈、三个点，并把两处转圈的周期统一。"; a.Choices[0].Desc != want || !questionDialog(&a) {
		t.Errorf("its first option's description = %q, a question %v", a.Choices[0].Desc, questionDialog(&a))
	}
	// A Chinese title longer than its line goes on, two columns before the terminal's edge; words that would have fit explain it.
	for _, c := range []struct{ rows, label, desc string }{
		{"  ❯ 1. 先把这一波要减的动效全部都停掉，观察上两天之后再定\n       要不要继续往下减\n       只收三处聚焦环", "先把这一波要减的动效全部都停掉，观察上两天之后再定要不要继续往下减", "只收三处聚焦环"},
		{"  ❯ 1. 都减\n       API文档说明，这一行写得很长很长很长很长很长很长很长", "都减", "API文档说明，这一行写得很长很长很长很长很长很长很长"},
	} {
		a, _ := screenAsk(strings.Repeat("─", 60) + "\n  Ask · 动效\n\n  减吗？\n" + c.rows + "\n    2. Type something else\n\n  ↑/↓ to navigate · enter to select · esc to cancel")
		if len(a.Choices) != 2 || a.Choices[0].Label != c.label || a.Choices[0].Desc != c.desc {
			t.Errorf("wrapped: %+v, want %q, %q", a.Choices, c.label, c.desc)
		}
	}
	// The bar left of a question longer than a line is none of its words; one of its own stays.
	long := strings.Replace(askOne, "  这一波减掉哪些？", "  │ 同屏有 7 种循环动效（猫眼、转圈、\n  │ 爪印）。\n  │\n  │ │ a │ b │\n  │ 这一波减掉哪些？", 1)
	if a, _ := screenAsk(long); a.Question != "  Ask · 动效减法\n\n  同屏有 7 种循环动效（猫眼、转圈、\n  爪印）。\n\n  │ a │ b\n  这一波减掉哪些？" || len(a.Choices) != 3 {
		t.Errorf("a long question = %q, %d choices", a.Question, len(a.Choices))
	}
	on, _ := screenAsk(strings.Replace(moved.Replace(askTabs), "     Next", "❯    Next", 1))
	if b, _ := screenAsk(askTabs); b.ID != on.ID || !questionDialog(&b) {
		t.Errorf("the cursor on Next makes it another dialog: %s, %s; a question %v", b.ID, on.ID, questionDialog(&b))
	}
}

func TestCodexFolderAccessApproval(t *testing.T) {
	t.Parallel()
	codexFolder := "Folder access\n  /Users/u/agent-workspace/calico\n  Trust this folder? Codex can read, edit, and run files here.\n› 1. Trust and continue\n  2. Back to Agent Command Center\n  enter continue · esc back"
	if !screenAsks(codexFolder) {
		t.Fatal("codex folder access dialog not seen as a question")
	}
	a := parseApproval(codexFolder)
	if len(a.Choices) != 2 || !a.Choices[0].Current || a.Choices[0].Text != "1" {
		t.Fatalf("choices: %+v", a.Choices)
	}
	if got := strings.Join(a.Choices[0].Keys, ","); got != "enter" {
		t.Fatalf("choice 1 keys = %q, want enter (bare '1' does not confirm Codex Folder access)", got)
	}
	if got := strings.Join(a.Choices[1].Keys, ","); got != "down,enter" {
		t.Fatalf("choice 2 keys = %q, want down,enter", got)
	}
}

// Antigravity finished replying with an ordinary Markdown numbered list above
// its empty idle input box; must never be treated as an interactive dialog.
const agyIdleNumberedReply = `○ Thought for 31.7s (MR merged, verifying deployment...) ● Ran 2 commands (+1 · herdr agent read worker-a --source recent-unwrapped --lines 40) ● Explored 1 file (notes.md) ● Edited 1 file (notes.md) (ctrl+o to expand)

  - **keep changes minimal** ... [spilled; run ` + "`calico show t101`" + `]

  #t102 · chat:main · worker · from worker-a · 17:46
    worker worker-a exited (its herdr pane is gone).

  #t103 · chat:main · worker · from worker-a · 17:46
    worker worker-a is back: herdr restored its pane (status unknown).

  Reply with ` + "`calico reply`" + `, usually ≤200 characters.

  已完成：

  1. 发现 worker-a 启动漏掉了主任务说明，已补发完整说明。
  2. 汇报 worker-b 已上线新版本，停掉 worker、归档任务并更新
     相关记录。

───────────────────────────────────────────────────────────────────────────────
> 
───────────────────────────────────────────────────────────────────────────────
? for shortcuts                                         auto · Gemini 4 Neon · medium`

// Claude Code 2.1.355 offers its auto mode setup on top of the input box, which
// stays in sight; herdr 0.9.5 calls the pane done and interactive_ready.
const offerOverBox = `⏺ You can run this command yourself later. Do you want to proceed?

───────────────────────────────────────────────────────────────────────────────
  Teach auto mode about your environment?

  Auto mode works better when it knows your environment. Takes about a minute.

  ❯ 1. Yes
    2. Not now
    3. Don't show again

  enter to confirm · esc to cancel
───────────────────────────────────────────────────────────────────────────────
` + "❯\u00a0" + `
───────────────────────────────────────────────────────────────────────────────

  ⏵⏵ auto mode on (shift+tab to cycle)`

func TestOfferOverInputBox(t *testing.T) {
	t.Parallel()
	for name, screen := range map[string]string{
		"plain":           offerOverBox,
		"trailing blanks": strings.Replace(offerOverBox, "❯\u00a0\n", "❯\n", 1), // the detection read drops them
		"text in the box": strings.Replace(offerOverBox, "❯\u00a0", "❯\u00a0修掉", 1),
		"named session":   strings.Replace(offerOverBox, "─\n❯", " calico ──\n❯", 1),
	} {
		a, ok := screenAsk(screen)
		if !ok || len(a.Choices) != 3 || a.Choices[2].Label != "Don't show again" || strings.Join(a.Choices[2].Keys, " ") != "down down enter" ||
			!strings.HasPrefix(strings.TrimSpace(a.Question), "Teach auto mode about your environment?") {
			t.Errorf("%s: %v %+v", name, ok, a)
		}
		if _, _, box := promptBox(screen); box {
			t.Errorf("%s: the box under it still counts as taking input", name)
		}
		// The words of the reply above are not the offer's: no worker's bypass says yes to it.
		if c, ok := isBypassCommandApprovalDialog(screen); ok {
			t.Errorf("%s: approved by itself: %+v", name, c)
		}
	}
	// The same words in the conversation, or a queue's own hint, the box free below them.
	for name, screen := range map[string]string{
		"quoted":                              strings.Replace(offerOverBox, "esc to cancel\n", "esc to cancel\n\n", 1),
		"quoted with its rule, no blank line": strings.Replace(offerOverBox, "?\n\n─", "?\n\n  ─", 1),
		"a queued list": strings.Repeat("─", 79) + "\n❯ 1. 修甲\n  2. 修乙\n  ⎿  Queued · ctrl+enter to send now\n" +
			offerOverBox[strings.LastIndex(offerOverBox, "─\n❯")-78*len("─"):],
	} {
		if screenAsks(screen) {
			t.Errorf("%s: counts as a dialog", name)
		}
		if typed, _, box := promptBox(strings.Replace(screen, "❯\u00a0", "❯\u00a0修掉", 1)); !box || typed != "修掉" {
			t.Errorf("%s: box %v, typed %q", name, box, typed)
		}
	}
}

func TestScreenAsksFalsePositivesAndRealDialogs(t *testing.T) {
	t.Parallel()
	negatives := map[string]string{
		"agy idle reply with markdown numbered list": agyIdleNumberedReply,
		"plain markdown numbered list at bottom":     "已完成：\n1. 修复第一项\n2. 补齐回归测试\n",
		"markdown blockquote numbered list":          "> 1. 第一条引用\n> 2. 第二条引用\n",
		"claude idle empty prompt after numbered list": `● 已完成两件事：

  1. 更新配置
  2. 跑通测试

──────────────────────────────────────────────────────
❯ 
──────────────────────────────────────────────────────
  ⏸ manual mode on · ? for shortcuts`,
		"codex idle empty prompt after numbered list": `• Done:
  1. Updated installer
  2. Added unit tests

› 

  gpt-5.4 xhigh · 95% left · ~/repo`,
		"quoted dialog right above agy idle prompt": `  worker 卡在了这个弹窗：
  ❯ 1. Yes, I trust this folder
    2. No, exit
  Enter to confirm · Esc to cancel

───────────────────────────────────────────────────────────────────────────────
> 
───────────────────────────────────────────────────────────────────────────────
? for shortcuts                                         auto · Gemini 4 Neon · medium`,
	}
	for name, screen := range negatives {
		if screenAsks(screen) {
			t.Errorf("%s: falsely detected as an interactive dialog", name)
		}
	}

	positives := map[string]string{
		"codex hooks review without hint": `Hooks need review
 1 hook is new or changed.
 Hooks can run outside the sandbox after you trust them.
› 1. Review hooks
  2. Trust all and continue`,
		"codex hooks review with hint": `Hooks need review
 1 hook needs review before it can run.
› 1. Trust all and continue
  2. Continue without trusting (hooks won't run)
  enter continue · esc back`,
		"codex folder trust": "Folder access\n  /home/u/repo\n  Trust this folder? Codex can read, edit, and run files here.\n› 1. Trust and continue\n  2. Back to Agent Command Center\n  enter continue · esc back",
		"codex model picker": `Select Model and Effort
Access legacy models by running codex -m <model_name>

› 1. GPT-6.2-Sol (current)   Latest workhorse model
  2. GPT-6-Astra             Frontier intelligence
  3. GPT-6.1 Terra           Codex model

Press enter to select reasoning effort, or esc to dismiss.`,
		"claude bash approval without hint": "╭────╮\n│ Bash command\n│   git push origin main\n│ Do you want to proceed?\n│ ❯ 1. Yes\n│   2. Yes, and don't ask again\n│   3. No, and tell Claude what to do differently (esc)\n╰────╯",
		"claude wrapped approval":           wrappedMenu,
		"claude trust dialog":               trustDialog,
		"claude cursor trust":               cursorTrust,
		"claude ask box":                    askBox,
		"agy folder trust":                  agyTrust,
		"agy numbered confirm dialog": `Run command?
  rm -rf /tmp/demo
> 1. Allow once
  2. Always allow
  3. Deny
  ↑/↓ Navigate · enter Confirm · esc Cancel
                                                    auto · Gemini 4 Neon · medium`,
		"cursorless numbered dialog with hint": `Choose an option:
  1. Continue
  2. Cancel
  Enter to confirm · Esc to cancel`,
	}
	for name, screen := range positives {
		if !screenAsks(screen) {
			t.Errorf("%s: real dialog was NOT detected", name)
		}
	}
}

func TestTrimScreenBlankTail(t *testing.T) {
	t.Parallel()
	in := "\x1b[0m\x1b[32mline 1\x1b[0m\r\n\r\nline 3\r\n   \r\n\x1b[0m   \r\n"
	want := "\x1b[0m\x1b[32mline 1\x1b[0m\r\n\r\nline 3"
	if got := trimScreenBlankTail(in); got != want {
		t.Fatalf("trimScreenBlankTail = %q, want %q", got, want)
	}
	bgBar := "top\r\n\x1b[48;5;4m          \x1b[0m\r\n   "
	wantBar := "top\r\n\x1b[48;5;4m          \x1b[0m"
	if got := trimScreenBlankTail(bgBar); got != wantBar {
		t.Fatalf("background bar stripped: got %q, want %q", got, wantBar)
	}
	if got := trimScreenBlankTail("  \r\n\x1b[0m "); got != "" {
		t.Fatalf("all-blank = %q, want empty", got)
	}
}

func TestStreamPaneScreenRecentANSI(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	var unwrappedReads atomic.Int32
	var gotSource, gotFormat string
	var gotLines int
	var gotStrip bool

	h := &Herdr{
		local: &Machine{
			ID: "", Name: "test", Local: true, Online: true,
			conn: &herdrConn{dial: func(ctx context.Context) (net.Conn, error) {
				c1, c2 := net.Pipe()
				go func() {
					defer c2.Close()
					sc := bufio.NewScanner(c2)
					for sc.Scan() {
						var req struct {
							ID     string         `json:"id"`
							Method string         `json:"method"`
							Params map[string]any `json:"params"`
						}
						if json.Unmarshal(sc.Bytes(), &req) != nil {
							return
						}
						var resp map[string]any
						switch req.Method {
						case "pane.layout":
							resp = map[string]any{
								"id": req.ID,
								"result": map[string]any{
									"layout": map[string]any{
										"panes": []map[string]any{
											{"pane_id": "w1:p1", "rect": map[string]any{"width": 132, "height": 42}},
										},
									},
								},
							}
						case "pane.read":
							if req.Params["source"] == "recent_unwrapped" {
								unwrappedReads.Add(1)
								logical := "firstsecond"
								if reads.Load() >= 3 {
									logical = "first\r\nsecond\r\nthird"
								}
								revision := 7
								if reads.Load() >= 3 {
									revision = 8
								}
								resp = map[string]any{"id": req.ID, "result": map[string]any{
									"read": map[string]any{"text": logical, "revision": revision},
								}}
								break
							}
							n := reads.Add(1)
							gotSource, _ = req.Params["source"].(string)
							gotFormat, _ = req.Params["format"].(string)
							if lf, ok := req.Params["lines"].(float64); ok {
								gotLines = int(lf)
							}
							gotStrip, _ = req.Params["strip_ansi"].(bool)
							switch n {
							case 1, 2:
								resp = map[string]any{
									"id": req.ID,
									"result": map[string]any{
										"read": map[string]any{
											"text":      "\x1b[32mfirst\x1b[0m\r\nsecond\r\n   \r\n\x1b[0m  ",
											"revision":  7,
											"truncated": true,
										},
									},
								}
							case 3:
								resp = map[string]any{
									"id": req.ID,
									"result": map[string]any{
										"read": map[string]any{
											"text":      "\x1b[32mfirst\x1b[0m\r\nsecond\r\nthird",
											"revision":  8,
											"truncated": false,
										},
									},
								}
							default:
								resp = map[string]any{
									"id":    req.ID,
									"error": map[string]any{"code": "pane_not_found", "message": "closed"},
								}
							}
						}
						b, _ := json.Marshal(resp)
						c2.Write(append(b, '\n'))
					}
				}()
				return c1, nil
			}},
		},
		remote: map[string]*Machine{},
		names:  map[string]string{},
		named:  map[string]string{},
		runs:   map[string][2]string{},
		asks:   map[string]askCheck{},
	}

	srv := &Server{herdr: h, token: "tok", web: fstest.MapFS{}}
	ts := httptest.NewServer(srv.Routes())
	defer ts.Close()

	req, _ := http.NewRequest("GET", ts.URL+"/api/panes/w1:p1/stream?mode=screen", nil)
	req.Header.Set("Authorization", "Bearer tok")
	res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	type sseEvent struct {
		event string
		data  string
	}
	var events []sseEvent
	sc := bufio.NewScanner(res.Body)
	var cur sseEvent
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "event: ") {
			cur.event = strings.TrimPrefix(line, "event: ")
		} else if strings.HasPrefix(line, "data: ") {
			cur.data = strings.TrimPrefix(line, "data: ")
		} else if line == "" && cur.event != "" {
			events = append(events, cur)
			cur = sseEvent{}
		}
	}

	if gotSource != "recent" || gotFormat != "ansi" || gotLines != screenLines || gotStrip {
		t.Fatalf("pane.read params: source=%q format=%q lines=%d strip_ansi=%v", gotSource, gotFormat, gotLines, gotStrip)
	}
	if got := unwrappedReads.Load(); got != 2 {
		t.Fatalf("recent_unwrapped reads = %d, want 2 (idle poll #2 must not re-fetch)", got)
	}
	if len(events) != 3 || events[0].event != "frame" || events[1].event != "frame" || events[2].event != "gone" {
		t.Fatalf("events = %+v, want [frame, frame, gone] (unchanged read #2 must be deduplicated)", events)
	}

	var f1, f2 struct {
		Text      string `json:"text"`
		Cols      int    `json:"cols"`
		Rows      int    `json:"rows"`
		Truncated bool   `json:"truncated"`
		SoftWraps []int  `json:"soft_wraps"`
	}
	json.Unmarshal([]byte(events[0].data), &f1)
	json.Unmarshal([]byte(events[1].data), &f2)
	if f1.Text != "\x1b[32mfirst\x1b[0m\r\nsecond" || f1.Cols != 132 || f1.Rows != 42 || !f1.Truncated || !slices.Equal(f1.SoftWraps, []int{1}) {
		t.Fatalf("frame 1 = %+v", f1)
	}
	if f2.Text != "\x1b[32mfirst\x1b[0m\r\nsecond\r\nthird" || f2.Truncated || len(f2.SoftWraps) != 0 {
		t.Fatalf("frame 2 = %+v", f2)
	}
}

func TestScreenSoftWraps(t *testing.T) {
	for _, tc := range []struct {
		name, physical, logical string
		want                    []int
	}{
		{
			name:     "styled URL followed by a hard line and an indented line",
			physical: "\x1b[36mhttps://login.example/\x1b[0m\r\noauth?scope=openid\r\n&state=synthetic\r\n\r\n  ordinary",
			logical:  "\x1b[36mhttps://login.example/oauth?scope=openid&state=synthetic\x1b[0m\r\n\r\n  ordinary",
			want:     []int{1, 2},
		},
		{
			name:     "wrap preserves content spaces",
			physical: "ends with a space \r\n  and continues",
			logical:  "ends with a space   and continues",
			want:     []int{1},
		},
		{
			name:     "hard lines stay separate even if they could form a URL",
			physical: "https://example/a\r\n  &state=synthetic",
			logical:  "https://example/a\r\n  &state=synthetic",
		},
		{
			name:     "different snapshot does not supply partial wrap data",
			physical: "https://example/a\r\nb\r\noriginal",
			logical:  "https://example/ab\r\nupdated",
		},
		{
			name:     "truncated window with extra leading logical lines",
			physical: "https://example.com/\r\npath/one\r\nplain\r\nhttps://two.example/\r\npart-a\r\npart-b",
			logical:  "scrolled off 1\r\nscrolled off 2\r\nhttps://example.com/path/one\r\nplain\r\nhttps://two.example/part-apart-b",
			want:     []int{1, 4, 5},
		},
		{
			name:     "truncated window starting mid-wrap on row 0",
			physical: "oauth?client_id=abc&\r\nscope=openid&state=xyz\r\ndone",
			logical:  "older\r\nhttps://login.example.com/oauth?client_id=abc&scope=openid&state=xyz\r\ndone",
			want:     []int{1},
		},
		{
			name:     "truncated single-row tail on row 0 followed by wrapped URL",
			physical: "tail-of-scrolled-line\r\nhttps://example.com/\r\nrest",
			logical:  "head-of-scrolled-line-tail-of-scrolled-line\r\nhttps://example.com/rest",
			want:     []int{2},
		},
		{
			name:     "multi-line consecutive wraps across four rows",
			physical: "https://login.example/\r\naaaa\r\nbbbb\r\ncccc\r\nhard\r\nhttps://x/\r\ny\r\nz",
			logical:  "https://login.example/aaaabbbbcccc\r\nhard\r\nhttps://x/yz",
			want:     []int{1, 2, 3, 6, 7},
		},
		{
			name:     "wide CJK characters wrapped completely and mid-wrap truncated",
			physical: "说明https://example.com/\r\ndocs/中文路径\r\n参数=值\r\n正文结束",
			logical:  "前置说明https://example.com/docs/中文路径参数=值\r\n正文结束",
			want:     []int{1, 2},
		},
		{
			name:     "empty physical row inside non-empty logical line rejected",
			physical: "a\r\n\r\nb",
			logical:  "ab",
		},
		{
			name:     "mid-screen mismatch rejected",
			physical: "https://example/a\r\nb\r\nchanged\r\ntail",
			logical:  "https://example/ab\r\noriginal\r\ntail",
		},
		{
			name:     "logical shorter than physical rejected",
			physical: "extra\r\nhttps://example/a\r\nb",
			logical:  "https://example/ab",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := screenSoftWraps(tc.physical, tc.logical); !slices.Equal(got, tc.want) {
				t.Fatalf("wraps = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStreamPaneSoftWrapsIdleAndTransientErrors(t *testing.T) {
	t.Parallel()

	type mockStep struct {
		recent    map[string]any
		unwrapped map[string]any
		unwErr    map[string]any
	}
	type framePayload struct {
		Text      string `json:"text"`
		Revision  uint64 `json:"revision"`
		SoftWraps []int  `json:"soft_wraps"`
	}

	runStream := func(t *testing.T, steps []mockStep) ([]framePayload, int32) {
		t.Helper()
		var recentIdx atomic.Int32
		var unwCount atomic.Int32
		h := &Herdr{
			local: &Machine{
				ID: "", Name: "test", Local: true, Online: true,
				conn: &herdrConn{dial: func(ctx context.Context) (net.Conn, error) {
					c1, c2 := net.Pipe()
					go func() {
						defer c2.Close()
						sc := bufio.NewScanner(c2)
						for sc.Scan() {
							var req struct {
								ID     string         `json:"id"`
								Method string         `json:"method"`
								Params map[string]any `json:"params"`
							}
							if json.Unmarshal(sc.Bytes(), &req) != nil {
								return
							}
							var resp map[string]any
							switch req.Method {
							case "pane.layout":
								resp = map[string]any{
									"id": req.ID,
									"result": map[string]any{
										"layout": map[string]any{
											"panes": []map[string]any{
												{"pane_id": "w1:p1", "rect": map[string]any{"width": 80, "height": 24}},
											},
										},
									},
								}
							case "pane.read":
								if req.Params["source"] == "recent_unwrapped" {
									unwCount.Add(1)
									idx := int(recentIdx.Load()) - 1
									if idx >= 0 && idx < len(steps) {
										st := steps[idx]
										if st.unwErr != nil {
											resp = map[string]any{"id": req.ID, "error": st.unwErr}
										} else {
											resp = map[string]any{"id": req.ID, "result": map[string]any{"read": st.unwrapped}}
										}
									}
									break
								}
								idx := int(recentIdx.Add(1)) - 1
								if idx < len(steps) {
									resp = map[string]any{"id": req.ID, "result": map[string]any{"read": steps[idx].recent}}
								} else {
									resp = map[string]any{"id": req.ID, "error": map[string]any{"code": "pane_not_found", "message": "closed"}}
								}
							}
							b, _ := json.Marshal(resp)
							c2.Write(append(b, '\n'))
						}
					}()
					return c1, nil
				}},
			},
			remote: map[string]*Machine{},
			names:  map[string]string{},
			named:  map[string]string{},
			runs:   map[string][2]string{},
			asks:   map[string]askCheck{},
		}

		srv := &Server{herdr: h, token: "tok", web: fstest.MapFS{}}
		ts := httptest.NewServer(srv.Routes())
		defer ts.Close()

		req, _ := http.NewRequest("GET", ts.URL+"/api/panes/w1:p1/stream?mode=screen", nil)
		req.Header.Set("Authorization", "Bearer tok")
		res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()

		var frames []framePayload
		sc := bufio.NewScanner(res.Body)
		var ev, data string
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "event: ") {
				ev = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				data = strings.TrimPrefix(line, "data: ")
			} else if line == "" && ev != "" {
				if ev == "frame" {
					var f framePayload
					if err := json.Unmarshal([]byte(data), &f); err != nil {
						t.Fatalf("unmarshal frame: %v", err)
					}
					frames = append(frames, f)
				}
				ev, data = "", ""
			}
		}
		return frames, unwCount.Load()
	}

	t.Run("transient error and revision mismatch keep existing wraps", func(t *testing.T) {
		t.Parallel()
		steps := []mockStep{
			{
				recent:    map[string]any{"text": "https://a/\r\nb", "revision": 10},
				unwrapped: map[string]any{"text": "https://a/b", "revision": 10},
			},
			// Idle poll at rev 10: must not re-fetch recent_unwrapped.
			{
				recent:    map[string]any{"text": "https://a/\r\nb", "revision": 10},
				unwrapped: map[string]any{"text": "should-not-be-called", "revision": 10},
			},
			// Revision bumped with same text, transient RPC error: must NOT emit a wrap-clearing frame.
			{
				recent: map[string]any{"text": "https://a/\r\nb", "revision": 11},
				unwErr: map[string]any{"code": "transient", "message": "busy"},
			},
			// Retry at rev 11, revision mismatch: still must NOT clear existing wraps.
			{
				recent:    map[string]any{"text": "https://a/\r\nb", "revision": 11},
				unwrapped: map[string]any{"text": "https://a/\r\nb", "revision": 12},
			},
			// Retry at rev 11 succeeds with confirmed hard break: now emit wrap-cleared frame.
			{
				recent:    map[string]any{"text": "https://a/\r\nb", "revision": 11},
				unwrapped: map[string]any{"text": "https://a/\r\nb", "revision": 11},
			},
			// Subsequent idle poll at rev 11: no more recent_unwrapped calls.
			{
				recent:    map[string]any{"text": "https://a/\r\nb", "revision": 11},
				unwrapped: map[string]any{"text": "should-not-be-called", "revision": 11},
			},
		}
		frames, unwCalls := runStream(t, steps)
		if unwCalls != 4 {
			t.Fatalf("recent_unwrapped calls = %d, want 4 (skipping both idle polls)", unwCalls)
		}
		if len(frames) != 2 {
			t.Fatalf("frames = %+v, want exactly 2 (initial wrap + confirmed clear)", frames)
		}
		if !slices.Equal(frames[0].SoftWraps, []int{1}) {
			t.Fatalf("frame 0 soft_wraps = %v, want [1]", frames[0].SoftWraps)
		}
		if len(frames[1].SoftWraps) != 0 {
			t.Fatalf("frame 1 soft_wraps = %v, want empty", frames[1].SoftWraps)
		}
	})

	t.Run("changed text with revision mismatch retries wraps on settled poll", func(t *testing.T) {
		t.Parallel()
		steps := []mockStep{
			// New text arrives, unwrapped revision races ahead -> emit text, mark wraps unknown.
			{
				recent:    map[string]any{"text": "https://a/\r\nb", "revision": 1},
				unwrapped: map[string]any{"text": "https://a/b", "revision": 2},
			},
			// Same text & revision now settled -> retry succeeds and pushes soft_wraps.
			{
				recent:    map[string]any{"text": "https://a/\r\nb", "revision": 1},
				unwrapped: map[string]any{"text": "https://a/b", "revision": 1},
			},
			// Idle poll -> no extra recent_unwrapped call.
			{
				recent:    map[string]any{"text": "https://a/\r\nb", "revision": 1},
				unwrapped: map[string]any{"text": "should-not-be-called", "revision": 1},
			},
		}
		frames, unwCalls := runStream(t, steps)
		if unwCalls != 2 {
			t.Fatalf("recent_unwrapped calls = %d, want 2", unwCalls)
		}
		if len(frames) != 2 {
			t.Fatalf("frames = %+v, want 2", frames)
		}
		if len(frames[0].SoftWraps) != 0 {
			t.Fatalf("frame 0 soft_wraps = %v, want empty on mismatched rev", frames[0].SoftWraps)
		}
		if !slices.Equal(frames[1].SoftWraps, []int{1}) {
			t.Fatalf("frame 1 soft_wraps = %v, want [1] after settled retry", frames[1].SoftWraps)
		}
	})
}

func TestCodexQuestionFreeformAndMultiLineHints(t *testing.T) {
	t.Parallel()

	t.Run("numbered_options_with_add_notes_placeholder", func(t *testing.T) {
		t.Parallel()
		screen := strings.Join([]string{
			"Question 1/2",
			"Which files should we audit first?",
			"",
			"› 1. Core CLI tools (Recommended)",
			"     Check parameter descriptions and paths",
			"  2. Skill manifests",
			"     Verify trigger rules",
			"  3. Both",
			"",
			"  › Add notes",
			"",
			"tab to add notes · enter to submit answer · esc to interrupt",
		}, "\n")
		if !screenAsks(screen) {
			t.Fatal("Codex numbered question with '› Add notes' was not detected")
		}
		a := parseApproval(screen)
		if !a.Freeform {
			t.Fatalf("expected Freeform=true, got %+v", a)
		}
		if len(a.Choices) != 3 || !a.Choices[0].Current || a.Choices[0].Label != "Core CLI tools (Recommended)" || a.Choices[2].Label != "Both" {
			t.Fatalf("unexpected choices: %+v", a.Choices)
		}
		if a.after != 0 || a.idleBelow {
			t.Fatalf("unexpected after=%d idleBelow=%v", a.after, a.idleBelow)
		}
		if strings.Contains(a.Question, "Add notes") || !strings.Contains(a.Question, "Which files should we audit first?") {
			t.Fatalf("unexpected Question: %q", a.Question)
		}
	})

	t.Run("scrolled_window_first_gt_1_and_wrapped_multiline_footer", func(t *testing.T) {
		t.Parallel()
		screen := strings.Join([]string{
			"Question 1/2 (1 unanswered)",
			"Choose target workspace:",
			"",
			"  2. backend-api",
			"     REST handlers and schema validation",
			"› 3. frontend-web",
			"     UI components and bundle verification",
			"     across desktop and mobile viewports",
			"",
			"  › Select an option to add notes",
			"←/→ to navigate · tab to add notes · enter to submit",
			"answer · esc to interrupt",
		}, "\n")
		if !screenAsks(screen) {
			t.Fatal("Codex scrolled question with wrapped multi-line footer was not detected")
		}
		a := parseApproval(screen)
		if !a.Freeform {
			t.Fatalf("expected Freeform=true, got %+v", a)
		}
		if len(a.Choices) != 2 || a.Choices[0].Text != "2" || a.Choices[1].Text != "3" || !a.Choices[1].Current {
			t.Fatalf("unexpected scrolled choices: %+v", a.Choices)
		}
		if !strings.Contains(a.Choices[1].Desc, "across desktop and mobile viewports") {
			t.Fatalf("final scrolled option must absorb indented continuation lines, got %+v", a.Choices[1])
		}
		if a.after != 0 {
			t.Fatalf("wrapped footer / notes should not inflate a.after, got %d", a.after)
		}
		if !strings.Contains(a.Hint, "enter to submit answer") {
			t.Fatalf("merged multi-line hint missing submit phrase: %q", a.Hint)
		}
	})

	t.Run("pure_freeform_with_type_your_answer_placeholder", func(t *testing.T) {
		t.Parallel()
		screen := strings.Join([]string{
			"Question 1/1",
			"Which repository path has the wrong tool schema?",
			"",
			"› Type your answer (optional)",
			"",
			"enter to submit answer · esc to interrupt",
		}, "\n")
		if !screenAsks(screen) {
			t.Fatal("Codex pure freeform question was not detected")
		}
		a := parseApproval(screen)
		if !a.Freeform || len(a.Choices) != 0 {
			t.Fatalf("want Freeform=true with 0 choices, got %+v", a)
		}
		if !strings.Contains(a.Question, "Which repository path has the wrong tool schema?") || strings.Contains(a.Question, "Type your answer") {
			t.Fatalf("unexpected freeform Question: %q", a.Question)
		}
		if a.Hint == "" || a.idleBelow || a.after != 0 {
			t.Fatalf("unexpected hint/flags: hint=%q idleBelow=%v after=%d", a.Hint, a.idleBelow, a.after)
		}
	})

	t.Run("pure_freeform_submit_all_and_enter_send_and_typed_draft", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			screen string
			wantQ  string
			noLeak string
		}{
			{
				name: "enter_to_submit_all_with_bare_prompt",
				screen: strings.Join([]string{
					"Question 2/2",
					"Any rollout constraints to keep in mind?",
					"",
					"› ",
					"←/→ to navigate · enter to submit all · esc to interrupt",
				}, "\n"),
				wantQ:  "Any rollout constraints to keep in mind?",
				noLeak: "›",
			},
			{
				name: "enter_send_footer",
				screen: strings.Join([]string{
					"Provide the target branch name:",
					"› Type your answer",
					"enter send · esc to interrupt",
				}, "\n"),
				wantQ:  "Provide the target branch name:",
				noLeak: "Type your answer",
			},
			{
				name: "user_partially_typed_draft_in_freeform",
				screen: strings.Join([]string{
					"Question 1/1",
					"Explain the expected behavior:",
					"",
					"› keep existing defaults",
					"enter to submit answer · esc to interrupt",
				}, "\n"),
				wantQ:  "Explain the expected behavior:",
				noLeak: "keep existing defaults",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if !screenAsks(tc.screen) {
					t.Fatalf("%s: expected screenAsks=true", tc.name)
				}
				a := parseApproval(tc.screen)
				if !a.Freeform || len(a.Choices) != 0 {
					t.Fatalf("%s: expected pure freeform approval, got %+v", tc.name, a)
				}
				if !strings.Contains(a.Question, tc.wantQ) {
					t.Fatalf("%s: Question %q missing %q", tc.name, a.Question, tc.wantQ)
				}
				if tc.noLeak != "" && strings.Contains(a.Question, tc.noLeak) {
					t.Fatalf("%s: Question %q leaked %q", tc.name, a.Question, tc.noLeak)
				}
			})
		}
	})

	t.Run("negative_guardrails_no_false_positives", func(t *testing.T) {
		t.Parallel()
		negatives := map[string]string{
			"quoted codex freeform above idle prompt": strings.Join([]string{
				"Worker asked:",
				"Question 1/1",
				"Which path?",
				"› Type your answer",
				"enter to submit answer · esc to interrupt",
				"",
				"› ",
				"  gpt-5.4 · 95% left · ~/repo",
			}, "\n"),
			"markdown list above working esc to interrupt": strings.Join([]string{
				"Summary:",
				"1. Checked parser",
				"2. Checked skill paths",
				"Working... (esc to interrupt)",
			}, "\n"),
			"markdown list above braille spinner esc to interrupt": strings.Join([]string{
				"Plan:",
				"1. Inspect config",
				"2. Run tests",
				"⠋ Thinking… (12s · esc to interrupt)",
			}, "\n"),
			"freeform placeholder without submit footer": strings.Join([]string{
				"Notes section:",
				"› Add notes",
			}, "\n"),
			"submit footer without question body": "enter to submit answer · esc to interrupt\n",
			"idle composer with return-glyph send footer": strings.Join([]string{
				"All checks passed.",
				"› ",
				"  ⏎ send",
			}, "\n"),
		}
		for name, scr := range negatives {
			if screenAsks(scr) {
				t.Errorf("%s: falsely classified as screenAsks=true (approval=%+v)", name, parseApproval(scr))
			}
		}
	})
}

// Claude Code 2.1.354 counts down on a dangerous command's dialog: the same dialog, however long is left. The
// command and the rest of its text still tell it from another.
func TestApprovalIDKeepsThroughCountdown(t *testing.T) {
	t.Parallel()
	screen := func(cmd, left string) string {
		return strings.Join([]string{
			"  ⎿  $ " + cmd,
			"",
			strings.Repeat("─", 100),
			" Bash command",
			" Remove the path named in the target file",
			"",
			strings.Repeat("╌", 100),
			" " + cmd,
			strings.Repeat("╌", 100),
			"",
			" │ Dangerous rm operation on statically-unresolvable target: command substitution output",
			" ⚠ Claude Code will automatically block this request in " + left,
			"",
			" Do you want to proceed?",
			" ❯ 1. Yes",
			"   2. No",
			"",
			" tab to amend · ctrl+x r to report unwanted prompt · esc to cancel",
		}, "\n")
	}
	const why = ", to avoid holding up an unattended session"
	id := func(cmd, left string) string {
		a, ok := screenAsk(screen(cmd, left))
		if !ok || len(a.Choices) != 2 || !strings.Contains(a.Question, "block this request in") {
			t.Fatalf("%s: %v %+v", left, ok, a)
		}
		return a.ID
	}
	first := id(`rm -rf "$(cat ./p)"`, "1:36"+why)
	for _, left := range []string{"1:35" + why, "0:09" + why, "9s" + why, "10:00, to avoid holding up\n   an unattended session"} {
		if id(`rm -rf "$(cat ./p)"`, left) != first {
			t.Errorf("another id with %q left", left)
		}
	}
	if id(`rm -rf "$(cat ./q)"`, "1:36"+why) == first {
		t.Error("another command, the same id")
	}
}

// Claude Code's own panels open under a ▔ rule: the reply above stays out of the card. The form's button, set
// apart from its on/off rows, is one of its options wherever the cursor is.
func TestApprovalPanelForm(t *testing.T) {
	t.Parallel()
	for cur, want := range [][]string{{"enter"}, {"up", "up", "up", "enter"}} {
		rows := []string{"    How you use Claude here     Mixed", "    Also scan shell history     on", "    Also scan your other repos  off", "", "    Continue", ""}
		if cur == 0 {
			rows[0] = "  ❯ How you use Claude here     ‹ Mixed ›"
			rows = append(rows, "  ↑/↓ to navigate · ←/→ to adjust · esc to cancel")
		} else {
			rows[4] = "  ❯ Continue"
			rows = append(rows, "  ↑/↓ to navigate · enter to continue · esc to cancel")
		}
		a, ok := screenAsk(strings.Join(append([]string{
			"  提交是 c04be4c（折叠）和 530a207（时间和按钮）。",
			"",
			"✻ Baked for 33m 12s · done 11:48 AM",
			strings.Repeat("▔", 100),
			"  Teach auto mode about your environment?",
			"",
			"  Claude Code reads this project, your recent Claude sessions, and optionally your shell history and other",
			"  repositories. Claude analyzes this data and customizes auto mode to make better decisions.",
			"",
		}, rows...), "\n"))
		if !ok || len(a.Choices) != 4 || a.Choices[3].Label != "Continue" || !slices.Equal(a.Choices[0].Keys, want) {
			t.Fatalf("cursor %d: %v %+v", cur, ok, a.Choices)
		}
		if !strings.HasPrefix(strings.TrimSpace(a.Question), "Teach auto mode") {
			t.Fatalf("question %q", a.Question)
		}
	}
}

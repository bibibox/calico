# 主对话与 Worker 的协作机制

**Go 程序负责维护会话、状态、事件和消息投递，模型负责理解任务、做决策、调用 CLI 完成协作。**

主助手和 Worker 本质上都是独立运行的普通 Agent，有各自的上下文。Calico 通过提示词和命令行把它们组织起来。主助手在代码里叫 Router，用户在主对话里和它交流。Worker 在实际工作目录里执行任务，向主助手汇报。

下面用一个完整的开发任务来说明。假设你已经和一个自己创建的 Codex 会话讨论了两三个小时的项目记忆方案，回到主对话发出下面这条消息。

> 按照 @项目记忆讨论 的方案，开始第一轮开发。

主助手怎么知道该把这件事交给谁？Worker 怎么知道去哪里看原始讨论？如果工作中途需要你拍板，你点完选项之后，谁负责通知 Worker 继续？

示例中的主助手是 Antigravity，默认 Worker 是 Claude Opus，思考强度为 `xhigh`。英文提示词取自实际模板，部分摘录做了换行，路径有缩写。会话编号、时间和任务内容用于演示，模型选择和权限设置可以不同。

## 一、主助手怎么知道 Calico 有哪些命令？

### 主助手有一份常驻的操作说明书

Calico 启动主助手时，会在专门的工作目录下生成指令文件。示例机器上的目录是这样的。

```text
~/.calico/router/
├── ROUTER.md
├── AGENTS.md  -> ROUTER.md
├── CLAUDE.md  -> ROUTER.md
├── GEMINI.md  -> ROUTER.md
├── memory/
├── dreams/
└── scratch/
```

三个文件都是指向 `ROUTER.md` 的软链接，利用不同 Agent 原生加载项目指令的能力。文件系统不支持软链接时，Calico 会写入同样内容的副本。

[`routerDoc` 模板](../internal/calico/cli.go#L2673)定义了常驻指令。[`writeRouterFiles`](../internal/calico/super_router.go#L1591) 会根据当前设置填入 CLI 路径、回复字数、默认 Worker 类型、工作目录、模型和权限等信息。[测试](../internal/calico/router_prompt_contract_test.go#L16)要求生成的 `ROUTER.md` 全文不超过 5.5 KB（5632 字节）。

常驻指令只保留每一轮都用得上的规则。富文本语法、外发审批参数等细节放在 `calico <命令> --help` 里，用到时再查。

### 第一部分，告诉主助手自己的职责

```text
# Calico router

Single-thread coordinator: own discussion, decisions, `router/memory/`, light
read-only checks, deliverable review.
Workers own execution loops: edits, builds, deep dives, research, scripts,
multi-step checks, however small. Pass goals, constraints, and pointers so they
plan.
State only verified facts and numbers: read ready local memory, short reports, or a
worker screen directly only when no worker is needed. If human or external asks need
repo code, git diffs, build logs, screenshots, ..., hand off with pointers and reply
only what is pending.
```

讨论、决策、维护记忆、简单的只读检查和验收，自己处理。改代码、构建、深入研究、多步检查，再小也交给 Worker。需要读代码、看 diff 或查日志才能回答的问题，同样先派出去，并告诉用户正在处理。

**主助手之所以知道什么时候该派 Worker，最基础的依据就是这段话。**

### 第二部分，告诉它怎么和用户沟通

```text
## Turn & Reply
- In multi-event batches, send ready or light `/Users/dev/.local/bin/calico reply`
  first, finish each topic's dispatch and any reply before the next,
  then `stop` and `memory/`.
- Worker reports arrive as events; end without `sleep` or polling once idle.
- Reply on outcomes, decisions, or blockers, else silent. Match human language,
  one self-contained topic per reply (target, change, result), concise, expand
  on demand. Pass `--re t123`, ...
- Link workers as `[name](#wID)`, sessions as `[title](#sID)`, and timers as `[title](#mID)`.
```

一次收到多个事件时，先发已经能回答的，再逐个话题派发。没有可做的事就结束本轮，Worker 的汇报会作为新事件送达，不用等待或轮询。只汇报结果、需要决策的事情和阻塞，使用 `--re` 关联原始事件。消息太长被截断时，截断处会附上可以取回全文的 `calico show` 命令。

### 第三部分，告诉它有哪些工具

下面保留实际命令格式，省略部分描述。

```text
## Tools (`/Users/dev/.local/bin/calico <cmd> --help`)

- reply [--re ID --topic "t" --opt "c" --suggest "s"] [--check] - <<'EOF'

  `--topic`: ... Rename a drifted topic via `topic mv --force`, or split lumped
  items via `topic set --force --entry --worker`.
  `--copy-open` on drafts only. `--check` alone for human todos, waits,
  `--remind` for dates.
  `--suggest`: on plain results, findings, answers, or discussions, predict the
  human's one core forward ask to you in a few casual words; skip receipts and
  closed FYIs.

- spawn [--cwd D] [--topic "t"] [--origin ID] [--name N] [--label L]
  [--oneshot] [--resume W] - <<'EOF'

  Defaults: kind claude, cwd ~, model opus,
  effort xhigh, permissions bypass.
  For follow-ups on the same PR, fix, or investigation, prefer `send` or
  `spawn --resume` to reuse the worker's context and cache; spawn a fresh worker
  for independent review, verification, or unrelated work.

- send W, answer W C --ask ID, stop W...
- show ID... (--context N, --with-screen, m<id>, prefer over list)
- timer add|update, search "q", session list [q]
- W is a worker ID like w59.

- More: topic, react, subscribe, queue, prefs, pair,
  update --check, memory, hook.
```

| 命令 | 作用 |
|---|---|
| `calico reply` | 回复用户 |
| `calico reply --opt` | 向用户提供选项，24 小时没选就从输入框上方移出 |
| `calico reply --check` | 留一条待用户处理的事项，处理完之前一直保留。前 24 小时显示在输入框上方，之后移到小本本的「待处理」 |
| `calico reply --check --remind "in 2h"` | 同时设好提醒，直接进小本本的「待处理」。到点会叫醒主助手跟进，事项处理后提醒自动作废。`--opt` 也能带 `--remind` |
| `calico reply --suggest "跑一下回归"` | 在回复下方给出一句可能的追问，点击或按 Tab 填进输入框，由用户自己发送。不能和 `--opt`、`--check` 同用 |
| `calico reply --copy-open` | 回复是给外部聊天用的草稿时，显示「复制并打开」按钮，默认不显示 |
| `calico reply --topic "查询计划" --summary "等合入"` | 顺便给话题记一句当前进展，显示在「今日」页 |
| `calico topic update <话题> --summary "..."` | 只更新这句进展，不发消息，传空字符串则清除。`topic close` 也能带 `--summary`，记下收尾时的结论 |
| `calico spawn` | 创建 Worker。`--machine auto` 会选负载最低的机器，不写则按设置里的默认机器 |
| `calico spawn --resume` | 恢复已停止的 Worker。加 `--or-send` 时，如果它还在运行，就把任务直接发给它 |
| `calico send` | 给已有 Worker 追加任务，已停止或休眠的会先恢复会话。`--interrupt` 先打断正在进行的一轮，再立即送达 |
| `calico answer` | 操作 Worker 遇到的交互式确认框 |
| `calico stop` | 停止 Worker |
| `calico subscribe` | 让 Worker 订阅指定线程的后续事件 |
| `calico show` | 查看消息、事件、Worker 等详细信息。`--context 2` 附上消息前后各两轮，`--with-screen --source transcript` 附上本机 Worker 的会话记录。Worker 的初始任务较长时会折叠，加 `--full` 看全文 |
| `calico list` | 查看当前状态。`--active` 只看还在运行的，`--limit N` 限制条数 |
| `calico session list [关键词]` | 查找个人会话的短 ID |
| `calico session show s456` | 按需读取会话正文 |
| `calico timer` | 管理定时任务。`timer show m12` 看详情和最近几次运行 |
| `calico search` | 搜索历史信息 |

`calico reply` 只有主助手能用。Worker 误用时会被拒绝，并提示改用 `calico report`。

命令里的 `W` 用 `spawn`、`list` 或 Worker 事件给出的编号。正文中的 Worker 链接显示名字，会话链接显示标题，点击时都按编号定位。

| 正文写法 | 点击后 | 命令示例 |
|---|---|---|
| `[之前的决定](#e81)` | 定位主对话里的消息 | `calico show e81` |
| `[memory-dev](#w103)` | 打开这次派出的 Worker | `calico show w103` |
| `[项目记忆讨论](#s456)` | 打开对应会话 | `calico session show s456` |

Worker 名字可以复用，单写 `memory-dev` 只显示文字。执行 `spawn --resume w103` 续接会话时，新 Worker 会有自己的编号，原生会话的编号保持不变。

用户说「帮我找一下上次讨论项目记忆的会话」时，主助手可以执行 `calico session list 项目记忆`。找到对应的 `s456` 后，直接回复 `[项目记忆讨论](#s456)` 即可，无需读取正文。用户已经用 `@` 引用时，消息里就有编号，可以省去查找这一步。

`session list` 按标题、名称、目录、引擎和机器匹配关键词，列出最近的 20 条匹配会话。列表不含正文，读取正文需要单独执行 `session show`。Hub 和已配对的机器共用同一套编号。两台机器上即使有同名会话，也会得到不同的编号。

### 第四部分，告诉它遇到各种情况怎么办

```text
## Events

- Worker reports: verify `show` & deliverables; `stop` only non-oneshot
  done workers. Save facts in `notes/`, quirks in `notes/agents.md`.
- `BLOCKED` in mode `bypass`: answer routine prompts via `send`/`answer`
  in `bypass`, leave dialogs to humans in `ask-before-tool`.
- Ask first with `--opt` before spend, deletes, scope, or permission changes.
```

这也解释了为什么主助手知道要检查 Worker 的结果、什么时候停掉 Worker、什么时候应该询问用户。

如果升级或者修改配置导致这份文件的内容变化，Calico 还可以给已有的主会话[投递一条重读提醒](../internal/calico/super_router.go#L1473)。

```text
ROUTER.md changed (a new Calico build or new settings). Re-read it now and work by it from here on. Nothing to tell the human.
```

## 二、主助手第一次启动时会收到什么？

除了常驻的 `ROUTER.md`，Calico 在一个全新主会话第一次投递消息时，还会加上一段[启动提示](../internal/calico/memory.go#L3172)。

假设你在主对话里问了这样一个问题。

> 帮我看看 Calico 最近还有什么任务没完成。

主助手收到的内容大致如下。

```text
[calico] Session start. If ROUTER.md is not already loaded
in your project instructions, read ~/.calico/router/ROUTER.md;
then read ~/.calico/router/memory/instructions.md,
~/.calico/router/memory/notes/index.md,
~/.calico/router/memory/tasks/index.md,
~/.calico/router/memory/messages.md.

Open individual ~/.calico/router/memory/tasks/<slug>.md
files only on demand. Then handle the events below.

3 open task(s) indexed.

[calico] 1 new event · workers 0 · turn 1

#t100 · chat:main · chat · from you · entry e80 · 10:00
  帮我看看 Calico 最近还有什么任务没完成。
```

**第一部分是启动说明，只在新会话首次投递时出现。** 它要求主助手先获取已有的长期记忆。如果引擎已经加载了项目指令，就不用再读一次 `ROUTER.md`。

| 文件 | 用途 |
|---|---|
| `instructions.md` | 用户习惯和长期指令 |
| `notes/index.md` | 已有知识索引 |
| `tasks/index.md` | 未完成任务索引，具体任务文件按需打开 |
| `messages.md` | 最近的对话记录，末尾附近期话题和未处理的待办 |

这些是 Calico 已有的主助手记忆。这里举例用的项目记忆是另一份设计方案，后来没有采用，原因见[项目](projects.md)第二节。

主对话里已经有消息时，启动提示不再让它去读 `messages.md`，而是直接附上下面几段。

| 内容 | 上限 | 说明 |
|---|---|---|
| 上面的记忆文件 | | 不太大的会直接附上全文，省去读取 |
| Hub 当前状态 | 3.5 KB | 运行中和刚结束的 Worker、待确认的卡片和待办、活跃话题，以这里为准 |
| 最近对话 | 12 KB | 最近几轮原文，加上其他未关闭话题的最近两轮 |
| 交接说明 | 4 KB | 换会话时由上一个会话写下，见下一节 |

**第二部分是正常的事件投递。** 后续同一个主会话继续收到消息时，就不用再发送前面的启动说明了。

### 换新会话时怎么交接

主助手的上下文快满时，Calico 会让它先交接，再换一个新会话。空闲时会提前换：用到换会话上限的 78% 且空闲 5 分钟以上（提示词缓存有效期更长时等到缓存过期），或者用到 85% 且空闲 2 分钟以上。

交接时主助手会收到[这样一段话](../internal/calico/handover.go#L1767)。

```text
[calico] Handover. 80% full (about 160K tokens); rotating. Save unsaved
~/.calico/router/memory/ (`instructions.md` standing rules/prefs, `notes/`, `tasks/`,
ROUTER.md `tasks/done/`: when in doubt, keep open).
Plain-text delta (Hub saves; terse, no repeats; workers/cards/chat auto-inject):
## Decided (vetoes/rules), ## Open (gotchas), ## Active (special triggers; skip
routine). Omit empty; no `reply`/workers.
```

长期有用的内容仍然写进记忆文件。只对接下来有用的几句话直接写在回复里，Hub 存成 `memory/handoff.md`，附在新会话的启动提示末尾，用过即删，超过 2 小时也作废。Worker、卡片和最近对话由 Hub 直接附上，不用它再写一遍。

新会话的进程和旧会话的关闭同时进行。旧会话完全关闭之前，新会话不会收到任何消息，所以不会有两个主助手同时写记忆。交接期间到达的消息会排队，由新会话处理。

主助手、Dream 和 Worker 用 Claude Code 时，它自带的自动记忆是关闭的，避免和这里的记忆各记一份。你自己打开的 Claude Code 会话不受影响。

## 三、正常聊天时，主助手收到什么？

假设你继续问项目记忆的事。

> 你觉得项目记忆应该怎么设计？

主助手这一轮收到的内容很短。

```text
[calico] 1 new event · ctx 24% (24k/100k) · workers 0 · turn 2

#t101 · chat:main · chat · from you · entry e81 · 10:02
  你觉得项目记忆应该怎么设计？
```

没有重新发送常驻指令，没有重新发送长期记忆，也没有会话引用说明。

| 字段 | 含义 |
|---|---|
| `ctx 24% (24k/100k)` | 当前上下文用量，相对于会话轮换阈值或上下文窗口 |
| `workers 0` | 当前 Worker 状态统计 |
| `turn 2` | 当前主会话的轮次 |
| `t101` | 本次投递事件的 ID |
| `e81` | 用户消息的 ID |
| `chat:main` | 所属线程 |
| `chat` | 事件来源 |
| `from you` | 发送者 |

主助手根据自己的上下文和 `ROUTER.md` 决定直接回复，可能执行下面的命令。

```bash
calico reply --re t101 --topic "项目记忆" \
  "建议先让 Dream 独立整理项目记忆，主对话默认不加载。"
```

然后这条回复就出现在你的网页上。

这里有两个不同的编号。`e81` 标识聊天记录中的一条消息，`t101` 标识 Calico 把这件事交给模型处理的事件。回复时可以用 `--re t101` 指向事件。

Go 程序把消息记成[待投递的事件](../internal/calico/super.go#L2656)，[拼好提示词](../internal/calico/super_delivery.go#L881)，再[通过 herdr 投递给对应的 Agent](../internal/calico/super_delivery.go#L1511)。Agent 在 Shell 里执行 `calico reply` 时，[CLI 会把回复发回 Hub](../internal/calico/cli.go#L621)。

## 四、引用其他会话时，提示词有什么变化？

回到开头的例子。假设之前你在一个普通 Codex 会话里讨论了项目记忆，然后回到主对话。

> 按照 @项目记忆讨论 的方案，开始第一轮开发。

### 1. 主助手收到的完整消息

```text
[calico] 1 new event · ctx 26% (26k/100k) · workers 0 · turn 3

#t102 · chat:main · chat · from you · entry e82 · 10:05
  [Referenced sessions: s456 项目记忆讨论. Read only if needed with `calico session show <id>`. For execution, pass `--session-ref <id>` per session to spawn/send without reading first. For reminders, don't read.]
  按照 [项目记忆讨论](#s456) 的方案，开始第一轮开发。
```

其中新增的英文提示词就是 [`formatSessionRefsHint`](../internal/calico/session_refs.go#L458) 生成的实际原文。它告诉主助手该如何使用引用。

> 引用的会话为 s456 项目记忆讨论。只有需要时才使用 `calico session show <id>` 读取。对于执行类任务，通过 `--session-ref <id>` 将每个引用传给 spawn/send，不要提前阅读。提醒类任务无需阅读。

同一个 Hub 上，Calico 按机器、Agent 类型和完整的原生会话 ID 确定会话。多次引用同一会话都用 `s456`。旧消息里的长链接和 `e82:1` 仍可用，后者指消息 `e82` 的第一个会话引用。

[发送消息](../internal/calico/superapi_chat.go#L358)时只附上定位信息，不加载会话正文。提示放在前面，长需求不容易把它挤到截断区。[重发同一条消息](../internal/calico/msg_lifecycle.go#L1065)时也会重建提示。

### 2. 主助手自己判断应该怎么处理

| 你的消息 | 主助手的预期行为 |
|---|---|
| 明天提醒我继续 @项目记忆讨论 | 直接创建定时提醒，不读取 |
| @项目记忆讨论 最后决定了什么？ | 自己执行读取命令 |
| 你觉得 @方案A 和 @方案B 哪个更好？ | 自己读取两个会话，比较后回答 |
| 按照 @项目记忆讨论 开始开发 | 直接派发 Worker，传递引用 |

这里没有额外的分类模型，也没有 Go 代码判断你的话属于哪种意图。**发送消息时不加载会话正文由代码保证。收到消息之后要不要读、由谁读，交给主助手根据提示词判断。**

### 3. 如果主助手决定自己读取

它会执行下面的命令。

```bash
calico session show s456
```

可能得到下面这样的结果。示例省略了中间几条消息。

```text
session s456 · 项目记忆讨论 · codex · ~/ai/calico
visible messages 21-30 of 30 on this page, oldest first (tool calls and thinking omitted)

[user]
项目记忆默认不要影响主会话。

[assistant]
可以将 Dream 写入和主会话读取分开控制。

[user]
可以，先把这个方案更新到文档里。

[assistant]
已经更新 docs/project-memory.md。

...

older: calico session show s456 --skip 10
```

这时候原始会话内容才真正进入主助手上下文。如果最后的结论引用了前面的详细讨论，可以直接复制 `older` 后面的命令继续往前读。

[读取逻辑](../internal/calico/session_refs.go#L476)会根据引用找到会话所在的机器。本机复用网页的 [`transcriptPage`](../internal/calico/history.go#L862)，远程调用对应机器的 `/api/transcript`。常规路径找不到时，会按会话类型和完整会话 ID 精确匹配网页发现的外部会话，复用它的文件位置和格式，例如 Cursor CLI 的 `store.db` 和 Cursor IDE 的会话记录。

### 4. 如果主助手决定交给 Worker

沿用「开始第一轮开发」这个例子，它可能执行下面的命令。

```bash
calico spawn \
  --cwd ~/ai/calico \
  --name memory-dev \
  --label "实现项目记忆" \
  --topic "项目记忆" \
  --session-ref s456 \
  "按照用户之前确认的项目记忆方案，完成第一轮开发。
   尽量控制改动粒度，完成后验证。"
```

主助手只需要知道任务目标和引用编号。这一步不用先阅读原始会话。需要两个会话就传 `--session-ref s456 --session-ref s457`。继续交给已有 Worker 时，`calico send` 也支持同一个参数。

`--session-ref` 让 Hub 把读取命令附在任务里。已接入同一 Hub 的客户端和 Worker 知道编号就可以直接读取会话，无需先在主对话里引用，也无需单独授权。

## 五、Worker 是怎么知道 Calico 命令的？

**Calico 不会把主助手那份 `ROUTER.md` 发给 Worker。**

Worker 在实际工作目录里启动，比如 `~/ai/calico`，正常加载对应引擎支持的项目指令，例如 `AGENTS.md`、`CLAUDE.md`。Calico 对 Worker 的协作要求主要写在[第一条任务消息末尾](../internal/calico/super_workers.go#L1299)。

### Worker 首次收到的提示词

沿用前面的例子，本机 Claude Worker 收到的第一条消息如下。

```text
按照用户之前确认的项目记忆方案，完成第一轮开发。
   尽量控制改动粒度，完成后验证。

[Referenced sessions, read only what you need:
- 项目记忆讨论: `calico session show s456`]

Local collaboration notes for worker "memory-dev" (thread chat:main):
- Default scope: local edits and local verification; perform git push,
  production deploys/restarts, external messages, or standalone
  summary files only when explicitly requested in the task above.
- Required when done or awaiting confirmation (including read-only
  findings/proposals): run `/Users/dev/.local/bin/calico report`
  with a brief summary of your result.
- If you are blocked on a user decision or missing access, note it
  via `/Users/dev/.local/bin/calico report` prefixed with
  BLOCKED: and your suggested option.
```

这条消息分成三个部分。

1. **任务目标**由主助手编写。
2. **引用资料**由 Calico 根据 `--session-ref` 自动生成。
3. **协作要求**由 Calico 固定追加，说明默认工作范围、怎么汇报、遇到阻塞怎么办。

本机和远程 Worker 使用同一条命令 `calico session show s456`。Hub 负责定位会话所在的机器。

如果没有传递会话引用，中间整段 `Referenced sessions` 都不会出现。即使有引用，Worker 也只拿到读取命令，自己执行后才会获得原始内容。

### 所以 Worker 实际上知道多少命令？

| 命令 | 主助手 | Worker |
|---|---|---|
| `reply` | 常驻提示词 | 默认不介绍 |
| `spawn` | 常驻提示词 | 默认不介绍 |
| `send` | 常驻提示词 | 默认不介绍 |
| `answer` | 常驻提示词 | 默认不介绍 |
| `stop` | 常驻提示词 | 默认不介绍 |
| `report` | 接收回报 | 首次任务明确介绍 |
| `session list` | 常驻提示词 | 默认不介绍 |
| `session show` | 列表返回结果或用户引用时介绍 | 获得引用时介绍 |
| `timer` | 常驻提示词 | 默认不介绍 |

Worker 仍然可以自己通过 CLI 帮助发现其他命令。提示词没有介绍某条命令，并不代表权限上禁止调用它。

这些命令都是普通的 Shell 命令。Calico 还会给[原生 Claude Worker](../internal/calico/agent_launch.go#L138) 添加对应的 `--allowedTools` 配置，预先允许它调用 Calico CLI。Hub 仍会校验登录或设备配对身份。

Worker 直接执行 [`calico report`](../internal/calico/cli.go#L1087) 时，CLI 会带上环境变量 `HERDR_PANE_ID`。[Hub 根据所在窗格识别 Worker](../internal/calico/super_workers.go#L1329)，所以通常不用每次手动填写 `--worker w103`。

## 六、Worker 开始工作之后，状态怎么流转？

这里需要区分两个东西。

- **程序维护的状态**，例如 Worker 正在工作、等待、阻塞、已完成。
- **投递给模型的事件**，例如 Worker 发来了报告、遇到了需要确认的操作。

并非每次状态变化都会产生一条提示词。下面画的是一次任务可能经过的过程，省略了部分中间状态和重试分支。

```text
用户发送消息
      │
      ▼
主助手收到 chat 事件
      │
      ├── 自己处理 ──────────────────► reply
      │
      ▼
    spawn
      │
      ▼
 Worker starting
      │
      ▼
 Worker working
      │
      ├── 遇到确认框 ──► blocked ──► 主助手收到事件
      │                                  │
      │                           answer / 询问用户
      │                                  │
      │◄─────────────────────────────────┘
      │
      ├── 主动 report ─────────────► 主助手收到事件
      │                                  │
      ├── 一轮结束但没 report ─────► 主助手收到末条输出
      │                                  │
      └── 异常、重试失败 ──────────► 主助手收到异常事件
                                         │
                                  检查 / send / reply
```

例如，你让主助手补一句「这次先不要动 Dream」。[`send` 返回 `queued`](../internal/calico/superapi_workers.go#L443) 表示这句话已经排队。等所有目标都收到消息，事件才会变成 [`delivered`](../internal/calico/super_delivery.go#L1746)。至于 Worker 有没有按这句话改完代码，还要看后续回报和实际交付结果。

### 场景一：Worker 正在开发

主助手执行 `spawn` 后，[接口](../internal/calico/superapi_workers.go#L44)可能返回下面这样的结果。

```json
{
  "id": "w103",
  "name": "memory-dev",
  "kind": "claude",
  "status": "started",
  "thread": "chat:main",
  "cwd": "/Users/dev/ai/calico",
  "label": "实现项目记忆",
  "topic": "项目记忆",
  "origin_entry": "e82"
}
```

主助手由此知道 Worker 已启动，可以选择先给你一条简短的回复。

```bash
calico reply --re t102 "已派出 [memory-dev](#w103)。"
```

如果 8 秒内还没等到启动结果，接口也可能先返回 `starting`。即使返回了 `started`，第一条任务也可能还在排队，比如 Worker 正停在启动确认框上。

接下来 Worker 执行了 30 次工具调用，读了 20 个文件，运行了 5 次测试。

**这些过程不会逐条投递给主助手。**

如果这时你又发来一条消息，主助手可能看到下面的事件。

```text
[calico] 1 new event · ctx 27% (27k/100k) · workers 1 working (claude:1) · turn 4

#t104 · chat:main · chat · from you · entry e85 · 10:08
  对了，这次先不要动 Dream。
```

它知道有一个 Worker 正在运行，可以把补充要求发过去。

```bash
calico send w103 "补充要求，这次先不要动 Dream。"
```

Worker 接下来收到的[提示词](../internal/calico/super_delivery.go#L1017)非常简单。

```text
Follow-up (ref #t105):
补充要求，这次先不要动 Dream。
```

不会再发送整套协作说明，也不会重新加载已有会话引用。如果需要补充另一份原始讨论，主助手可以在这次 `send` 时再传一次 `--session-ref`。

消息排队超过 3 分钟还没送达，Calico 会提醒主助手一次，由它决定用 `send --interrupt` 立即送达、用 `queue cancel` 撤回，还是继续等。

Worker 休眠后的 2 小时内，同一话题再来事件时，Calico 会在事件末尾附一行，主助手据此判断要不要用 `send` 接着让它做。

```text
[hibernated worker on this topic: w103 (实现项目记忆) · claude/opus · ~/ai/calico · 14m ago · last: 项目记忆开关已实现，默认关闭。]
```

### 场景二：Worker 主动询问用户决策

假设 Worker 开发过程中发现需要确认一个产品决策。根据第一次收到的协作说明，它可以主动汇报阻塞。

```bash
calico report \
  "BLOCKED: 项目记忆开关应该全局生效还是按项目生效？
   建议第一轮先做全局开关。"
```

这条报告会作为一条 Worker 事件投递给主助手。

```text
[calico] 1 new event · ctx 28% (28k/100k) · workers 1 idle · turn 5

#t106 · chat:main · worker · from memory-dev · w103 · [topic: 项目记忆] · entry e86 · 10:12
  report from memory-dev:
  BLOCKED: 项目记忆开关应该全局生效还是按项目生效？
  建议第一轮先做全局开关。
```

主助手根据常驻指令，决定向你提供选项。

```bash
calico reply \
  --re t106 \
  --topic "项目记忆" \
  --opt "全局开关" \
  --opt "按项目开关" \
  "项目记忆开关准备怎么设置？建议第一轮先做全局开关。"
```

这时候网页就会出现选择卡片。假设你点击「全局开关」，主助手又会收到[一条用户选择事件](../internal/calico/superapi_chat.go#L318)。

```text
[calico] 1 new event · workers 1 idle · turn 6

#t107 · chat:main · chat · from you · entry e87 · 10:13
  [The human picked option "全局开关" in reply to your message "项目记忆开关准备怎么设置？建议第一轮先做全局开关。"]
  全局开关
```

主助手再把决定告诉原来的 Worker。

```bash
calico send w103 "用户已确认，第一轮采用全局开关，继续开发。"
```

这里有两个容易忽略的细节。

第一，用户点击选项后，主助手会同时看到用户选了什么、当时问的是什么。由主助手把决定交给 Worker 继续执行。

第二，`report "BLOCKED: ..."` 中的 `BLOCKED:` 主要是给主助手理解的语义标记。[记录回报的代码](../internal/calico/worker_transitions.go#L271)没有根据这个字符串直接把 Worker 强制切换到 `blocked` 状态。所以这个例子里，正文可以写着 `BLOCKED:`，事件头里仍然显示 `workers 1 idle`。

### 场景三：Worker 真的卡在了终端确认框

例如 Claude Code 弹出了权限确认框，Worker 本身无法继续运行。这种情况下，Calico 会通过运行状态和终端画面检测到阻塞，主动[构造一条事件](../internal/calico/super_worker_runtime.go#L1243)。

下面以确认卡片已展示给用户为例。

```text
[calico] 1 new event · ctx 29% (29k/100k) · workers 1 blocked · turn 7

#t109 · chat:main · worker · from memory-dev · w103 · [topic: 项目记忆] · entry e89 · 10:15
  worker memory-dev is BLOCKED on a dialog (human sees card). Answer routine prompts via `calico answer w103 <choice> --ask <确认框编号>`; else leave for human.
  Screen:
  Allow this action?
  Choices:
    1. Yes
    2. No
```

主助手就知道使用 `calico answer` 可以操作这个确认框。编号让答复只对这一个确认框有效；如果它已经处理完、换成了别的，命令会拒绝并给出新的内容。具体由谁回答，还要看当前权限设置和确认框的内容。

**一种是 Worker 主动汇报，另一种是 Calico 从运行环境检测出来。** 前者通常用 `send` 给 Worker 补充信息。后者需要通过 [`answer`](../internal/calico/superapi_workers.go#L679) 或用户在界面上的操作来处理实际的终端对话框。

### 场景四：Worker 正常完成任务

Worker 根据自己的协作提示词汇报结果。

```bash
calico report \
  "项目记忆开关已实现，默认关闭。
   本轮修改 4 个文件，相关测试通过，等待 Review。"
```

主助手收到的事件里包含这段报告。

```text
[calico] 1 new event · ctx 30% (30k/100k) · workers 1 idle · turn 8

#t110 · chat:main · worker · from memory-dev · w103 · [topic: 项目记忆] · entry e90 · 10:28
  report from memory-dev:
  项目记忆开关已实现，默认关闭。
  本轮修改 4 个文件，相关测试通过，等待 Review。
```

如果 Worker 是用 `--oneshot` 派出的，或者汇报时用了 `report --done`，事件头里还会多一个标记，说明它接下来的去向，主助手就知道不用再去 `stop`。

```text
#t110 · chat:main · worker · from memory-dev · w103 · [topic: 项目记忆] · entry e90 · oneshot(auto-hibernating) · 10:28
```

`auto-hibernating` 表示它会自动休眠，`hibernated` 表示已经休眠。汇报内容是阻塞，或者 Worker 出错、被停止、设为保留时，不带这个标记。

然后主助手根据自己的职责决定下一步。它可以先查看 Worker 的情况。

```bash
calico show w103
```

也可以检查实际代码和测试结果，发现问题后交给同一个 Worker 返修。

```bash
calico send w103 "发现一个问题，关闭开关后仍然会加载索引，请修正。"
```

确认完成后，再通过 `calico reply` 向你交付结果。

**Worker 的报告和主助手对你的回复，是两个独立的动作。** 主助手有机会检查、质疑、要求返修，也可以判断当前结果是否值得打扰你。

### 场景五：Worker 忘记调用 report

如果 Worker 已经结束一轮工作，写出了最终答复，但没有主动调用 `calico report`，Calico 可以从会话记录里提取它的最后输出。

同样是刚才那轮开发，主助手这次可能收到下面这条消息。

```text
[calico] 1 new event · workers 1 idle · turn 8

#t110 · chat:main · worker · from memory-dev · w103 · [topic: 项目记忆] · entry e90 · 10:28
  worker memory-dev finished a turn. Last message:
  已完成项目记忆开关的实现，默认状态为关闭。
  测试全部通过。
```

如果这一轮已经有了有效的结束报告，程序会尝试抑制重复的 `finished a turn` 通知。

如果异常结束且没有输出，Calico 也可能发出下面的提示。

```text
worker memory-dev settled with empty output and no report
(...). Inspect via `calico show w103`.
```

[一轮结束时的判断](../internal/calico/super_worker_runtime.go#L1467)还会区分有没有新输出、汇报后是否继续做了工作、空输出是否异常。正常没有新内容时，Calico 可以不再唤醒主助手。

## 七、这些提示词对上下文的影响有多大？

### 1. 多个事件合并投递

例如三个 Worker 差不多同时完成工作，主助手可能收到一条合并消息。

```text
[calico] 3 new events (batched) · ctx 35% (35k/100k) · workers 3 idle · turn 9

#t120 · chat:main · worker · from backend · w104 · entry e95 · 10:35
  report from backend:
  后端接口已完成。

#t121 · chat:main · worker · from frontend · w105 · entry e96 · 10:35
  report from frontend:
  网页开关已完成。

#t122 · chat:main · worker · from reviewer · w106 · entry e97 · 10:35
  report from reviewer:
  发现一个缓存失效问题。
```

主助手可以一起处理这些事件。每条事件仍然有自己的编号，可以针对其中一条查看详情或回复。

事件头里的 [Worker 统计](../internal/calico/super_delivery.go#L740)是投递时的快照。`starting`、`working`、`waiting`、`retrying` 合并显示为 `working`，`idle` 和 `done` 合并显示为 `idle`，`blocked` 单独统计。`working` 后面的括号按引擎列出数量。休眠、已停止或已结束的 Worker 不计入这里的活跃统计。

### 2. 限制直接投递的内容长度

| 内容 | 直接投递上限 |
|---|---:|
| 主助手收到的用户消息、Worker 回报、阻塞事件 | 8000 字符 |
| 主助手收到的定时事件 | 4000 字符 |
| Worker 初始任务 | 12000 字符 |
| 普通低优先级事件、Worker 后续消息 | 2000 字符 |
| 主动读取引用会话 | 每次正文最多 12000 字符 |

前四项是[每条事件的正文预算](../internal/calico/super_delivery.go#L607)，按 Unicode 字符计算。一批消息中每条事件分别计算。超过直接投递上限时，Calico 会附加类似下面的说明。

```text
… [spilled; run `calico show t123`]
```

模型可以自行决定是否需要进一步读取。对于特别长的 Worker 初始任务，Calico 还会[保留末尾的协作说明](../internal/calico/super_delivery.go#L648)，避免把怎么汇报结果、怎么报告阻塞一起截掉。

最后一项是 [`calico session show` 自己的输出预算](../internal/calico/session_refs.go)。默认返回最近 10 条可见的用户或助手文字消息，单次最多 40 条，省略工具调用和思考内容。这里数的是消息条数，一问一答通常算两条。需要更早的内容时，按输出末尾的 `older` 命令继续读。

`calico show t123` 用来补读一条被截断的事件。`calico session show s456` 用来读取指定会话。连续读多次，内容会继续占用执行命令的那个 Agent 的上下文。

## 八、总结一下现在的架构

理解 Calico 最重要的是分清下面三个层次。

| 层次 | 职责 | 谁决定 |
|---|---|---|
| 常驻提示词 | 主助手的职责、工具、行为原则 | Calico 提供，模型理解 |
| 动态提示词 | 用户消息、Worker 回报、引用资料、确认请求 | Calico 根据事件构造 |
| 状态管理 | 启动、运行、阻塞、重试、休眠、投递和恢复 | Go 程序维护 |

落实到[会话引用](agent-session-references.md)功能上，整个协作过程可以画成这样。

```text
                    主助手
             ┌─────────────────────┐
             │ ROUTER.md           │  常驻协作规则
             │ 已有长期记忆        │
             │ 用户消息与事件      │
             │ @ 会话引用指针      │  有引用才出现
             └──────────┬──────────┘
                        │
                   spawn / send
                        │
                        ▼
             ┌─────────────────────┐
             │ Worker              │
             │ 项目自己的指令      │
             │ 主助手的任务目标    │
             │ 引用读取命令        │  交给它的资料，按需读
             │ report 协作说明     │
             └──────────┬──────────┘
                        │
                      report
                        │
                        ▼
                      主助手
```

**这里最值得保留的设计，是主助手和 Worker 的上下文天然隔离，同时允许通过明确引用共享原始资料。**

假设一个项目方案讨论消耗了 10 万 token，Worker 为了开发又消耗了 20 万 token，主助手完全可以只看到最初的任务要求、一个引用指针和最后几百字的结果汇报。Worker 阅读过的原始材料、执行过的每条命令和完整工具输出，都不会因此自动回传给主助手。

这也是后续项目记忆可以沿用的原则。主助手只在需要时获取有价值的信息，尽量让具体任务的上下文留在实际执行任务的 Agent 里面。

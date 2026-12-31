# Calico <img src="web/calico-nap.svg" width="76" alt="三花睡猫">

Calico 把你电脑上的 Claude Code、Codex、Antigravity 等编程助手集中到一个网页里管理。它运行在你自己的机器上，数据保存在本地。

<p align="center"><img src="docs/send-cat-fish.gif" width="480" alt="在 Calico 里发送消息：小鱼从发送按钮跃起，猫接住它，盯着任务跑完，留下一根鱼骨"></p>

- **主对话**：把事情交给主助手，由它拆解、派活和跟进，需要你决定时再来问你。
- **独立会话**：直接和某个 Agent 讨论，在主对话里用 `@` 引用，交给主助手继续推进。Agent 忙的时候，新消息会排队，等这一轮结束再逐条发送，也可以插入当前这一轮。会话中可以换模型和权限模式，也可以选中文字“在侧边问”，不打断正在做的事。
- **项目**：按工作目录归组会话，查看产物、链接和提交记录。
- **多台电脑**：一个 Hub 可以接入多台 macOS、Linux 或 WSL2 电脑，也可以在手机浏览器里访问。

Calico 基于 [Collie](https://github.com/lihuanyu0w0/collie) v0.4.13（原作者 lihuanyu0w0）独立演进。

## 安装

支持 macOS 和 Linux（arm64、amd64），Windows 请在 WSL2 中使用。先在终端安装并登录至少一个编程助手的 CLI，然后运行：

```sh
curl -fsSL https://bibibox.github.io/calico/install.sh | sh -s -- hub
```

安装脚本会校验 SHA-256，把程序放到 `~/.local/bin`，注册用户后台服务，并检查 [herdr](https://herdr.dev/)，缺失或过旧时自动安装。它还会为已有的 Claude Code 和 Antigravity 补装 herdr 集成，设置 `CALICO_NO_INTEGRATION=1` 可以跳过。

安装后打开 [本机 Hub](http://127.0.0.1:7789/)。首次登录的令牌在 `~/.calico/token`，它相当于密码，请勿外传。

### 接入其他电脑和手机

Hub 默认只监听本机。要让其他设备连接，用可信网络里的本机 IP 重新运行安装命令：

```sh
curl -fsSL https://bibibox.github.io/calico/install.sh | sh -s -- hub --addr 192.168.1.10:7789
```

然后在「设备」页扫码连接手机，或生成命令接入另一台电脑。连接默认是未加密的 HTTP，跨网络访问请使用 VPN 或 HTTPS 反向代理。

### 更新

可以在「设备」页更新或打开自动更新，也可以在终端运行：

```sh
calico update --check   # 只检查新版本
calico update           # 更新本机
calico update --all     # 更新在线的其他电脑和 Hub
```

没有 systemd 用户服务的 Linux 请用 `calico update --all`，`calico update` 在这种环境里不会重启 Hub。安装包和校验文件见 [Releases](https://github.com/bibibox/calico/releases)。

## 从源码构建

需要 Go 1.25+。

<!-- AI Agent Install Protocol 个人本地构建默认执行 go build -o ./calico . 与 ./calico version，不自动下载发布包，也不启动任何服务。 -->

```sh
go build -o ./calico .
./calico version
```

运行 `sh docs/install.sh hub` 可以把源码版安装为后台服务，脚本见 [docs/install.sh](docs/install.sh)。源码版的版本号是 `dev` 或 `dev-<commit>`，不接收正式版更新。两种安装共用后台服务和数据目录，请不要在同一个系统用户下混用。在 macOS 和有 systemd 用户服务的 Linux 上，已安装的源码版可以在干净的 checkout 上用 `scripts/update.sh` 更新。

## 参与开发

欢迎提交 Issue 和 PR。运行测试需要 Node.js 和 Python 3：

```sh
scripts/test.sh                   # go vet 和全部 Go 测试，主测试包分 8 个进程并行，适合 16 核以上的机器
go vet ./... && go test ./...     # 核数少时用这个，内容相同
```

改动前请先看 [项目约定](AGENTS.md)。设计文档：

- [独立 Agent 会话与主助手](docs/agent-session-references.md)
- [主对话与 Worker 的协作机制](docs/router-worker-collaboration.md)
- [项目](docs/projects.md)
- [本地引擎插件](docs/agent-plugins.md)、[插件消息操作](docs/plugin-message-actions.md)、[Windows Codex](docs/windows-codex.md)

安全问题请按 [SECURITY.md](SECURITY.md) 私下报告，不要公开提 Issue。

维护者发布时，先运行 `scripts/release.sh v0.1.0 --dry`（换成新版本号）核对 `dist/`，再在已推送到 main 的干净 checkout 上去掉 `--dry`。要发布的提交须先通过 Linux 和 macOS 测试。推送只跑 Linux，macOS 每晚跑一次，发版前用 `gh workflow run test.yml --ref main` 手动触发。脚本会创建草稿、核对附件，发布后把版本标签打在对应的源码提交上。

## 命令行与集成

```text
calico search <关键词>        只读检索，不改动任何内容
calico session list [关键词]  查找个人会话，获取短 ID
calico session show s456     读取该会话最近的消息
calico reply [--re ID]       把回复发给用户，不会自动执行
```

回复内容也可以从 stdin 读入，例如
```sh
./calico reply --re e42 - <<'EOF'
收到，稍后处理
EOF
```

### 飞书机器人头像

在集成页一键创建飞书机器人时，头像默认需要手动处理。点「保存所选头像」下载图片，创建后到飞书开放平台上传。如需自动设置，把 `web/avatars/` 下的头像原样放到一个专用的公开 HTTPS 目录，再为 Calico 服务设置 `CALICO_FEISHU_AVATAR_BASE_URL` 指向该目录，创建时飞书会自动带上选中的头像。该目录只放这些头像，不要填 Hub 的访问地址。

### Magpie 额度

每台机器独立读取自己的 Magpie 额度。普通刷新只同步 Magpie 已有的读数，点击某个来源名称旁的云朵图标才会让该网关向上游重新查询。Magpie 的读数不参与 Agent 路由或额度告警。

默认从 Claude Code 的 `settings.json` 和 Codex 当前使用的 `model_provider` 发现本机回环地址，确认服务是 Magpie 后读取额度。额外的网关可以写入该机的 `~/.calico/magpie.json`（设置了 `CALICO_HOME` 时放在该目录下）。例如，保留自动发现，同时添加一个本地转发端口和一个远程网关。

```json
{
  "discover": true,
  "sources": [
    {"name": "Devbox", "url": "http://127.0.0.1:13425"},
    {"name": "Remote", "url": "https://magpie.example.org", "key_env": "MAGPIE_KEY"}
  ]
}
```

非回环地址必须使用 HTTPS。`key_env` 填 Calico 服务进程可读取的环境变量名，变量缺失或为空时跳过该来源。省略 `key_env` 时，优先复用自动发现的同地址凭据，否则匿名读取。将 `discover` 设为 `false` 可只使用手动配置的来源。修改后通过普通刷新重新读取配置。

自动发现的来源默认叫 Magpie，同时发现两个时分别叫 Magpie · Claude Code 和 Magpie · Codex。可以用 `"aliases": {"http://127.0.0.1:3425": "VPS"}` 按地址给它们改名。别名只作用于已自动发现的来源，不会新增来源，如果同一地址已写在 `sources` 中，则以 `sources` 中的名称为准。来源重名时，面板会依次追加机器名、Claude Code / Codex、端口或短 ID 加以区分。

---

## 许可

[MIT](LICENSE)，保留上游原作者的版权声明。第三方组件的许可见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。

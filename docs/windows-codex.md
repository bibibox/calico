# Windows Codex workers from WSL2

Calico itself and Herdr still run in WSL2. A separate worker kind,
`windows-codex`, runs a **native Windows Codex app-server**. The regular
`codex` kind continues to use the Linux Codex CLI and Linux configuration.
There is no Windows installer for Calico and no replacement of the Linux CLI.

## Requirements and discovery

- WSL2 with Windows interop and `wslpath` available; Windows desktop app access
  requires the signed-in, unlocked Windows desktop session.
- Herdr 0.9.5 or later and a recent Linux Codex CLI supporting `--remote
  unix://PATH`.
- A runnable Windows `codex.exe` with `computer_use` enabled in its feature
  list. The Windows ChatGPT/Codex desktop app can provide this binary under
  `%LOCALAPPDATA%\OpenAI\Codex\bin\<versioned directory>\codex.exe`.
  Calico discovers that directory through PowerShell, then tries a native
  `codex.exe` on Windows PATH. It checks `--version`, `features list`, and
  app-server stdio support, and
  does not try to execute or change the protected Store package.
- If auto-discovery does not find your installation, set
  `CALICO_WINDOWS_CODEX` in the WSL Calico and Herdr process environment to
  the absolute executable path (either `/mnt/c/.../codex.exe` or a Windows
  path such as `C:\Tools\codex.exe`). This selects the executable, not a
  shell command. It does not install anything.
- For desktop actions, configure Computer Use and sign in on the Windows side
  first. See [Computer Use setup and permissions](https://learn.chatgpt.com/docs/computer-use).
  A feature flag alone does not prove that a particular app is authorized.

When a WSL node reports `windows-codex` in its installed agents, select
**Windows Codex** in the launcher, or use:

```sh
calico spawn --kind windows-codex --machine YOUR_WSL_NODE \
    --cwd /mnt/c/Users/YOUR_WINDOWS_USER/project \
    --name windows-task 'Describe your task here'
```

Use a path visible to both WSL and Windows. `wslpath -w` maps `/mnt/c/...`
into a drive path and WSL-native directories into a UNC path. A first-time
folder-trust or login dialog is surfaced as a blocked agent, not approved
by Calico. Linux and Windows have separate Codex configuration and history.

## How it works

A direct `codex.exe` launch in a Linux PTY generally fails because the native
Windows console API does not recognize the Linux PTY. The bridge instead:

1. discovers the native Windows executable on the machine where the worker
   will run;
2. starts a dedicated Windows `codex.exe app-server --listen stdio://` process;
3. translates JSON-line stdio to WebSocket messages over a per-pane private
   Unix socket in WSL;
4. starts the official Linux Codex TUI as a remote client of that socket;
5. reports the native thread and turn lifecycle to Herdr, and links only the
   exact Windows rollout reported for this worker to Calico's transcript
   directory. No cwd/time-based match against unrelated Windows sessions.

This keeps interactive prompts and approvals in the official TUI protocol.
It does not expose a TCP WebSocket, reuse or restart a running desktop daemon,
change Windows computer-use permissions, or inject a bypass flag. In
particular, `windows-codex` intentionally does not honor Calico's generic
worker auto-bypass option. Fresh sessions request approval; resumed sessions
retain their saved policy (Codex rejects permission overrides for remote resume).
Native application permissions and workspace policy still apply. The remote TUI
does not offer an automatic CLI upgrade on startup. The bridge closes its own app-server process on pane exit.

Desktop Computer Use on Windows uses the active foreground desktop, cannot
run on a locked session and may interfere with other foreground work. Choose
it explicitly, scope tasks narrowly, and review app-access prompts. Calico
checks the CLI feature flag, not whether a given account or managed workspace
can use a specific desktop app. Compatibility of cross-platform TUI features
(such as Windows-specific skill path rendering) depends on the upstream Codex
client and server versions.

## Testing

Normal tests use fake processes and do not start Windows Codex. The following
opt-in test exercises the real Windows app-server, WSL path mapping, and
stdio/WebSocket bridge and checks that the configured Computer Use MCP server
advertises tools. It creates an ephemeral read-only thread but sends no model
prompt and performs no desktop actions:

```sh
go test ./...
CALICO_TEST_WINDOWS_CODEX=1 go test ./internal/calico -run '^TestWindowsCodexLive$' -v
```

To verify the complete runtime, use an isolated Calico hub/node data directory
and separate named Herdr sessions; start a `windows-codex` worker in an empty
test directory and send a text-only smoke-test prompt. Do not test foreground
clicks or typing while another desktop task is running.

# Local Engine Plugins & Command Overrides

Calico supports a unified local engine registry under `~/.calico/agents/*.json`.
Each JSON file registers either:

1. **A standalone local ACP v1 stdio engine** (`"protocol": "acp"`), driven by Calico's built-in ACP bridge (`calico _bridge <id>`), or
2. **A built-in engine command override or custom TUI engine** (`"protocol": "tui"`), launched inside a Herdr pane with `HERDR_AGENT=<detect_as>` so Herdr recognizes wrapper binaries and applies the matching screen manifest.

Built-in engine command overrides (`claude`, `codex`, `agy`) can also be configured directly in **Automation → Settings → Local engines & command overrides** without hand-editing JSON files.

For the built-in icons used by local service plugins, sidebar entries and chat buttons in `plugin.json`, see [Message actions for local plugins](plugin-message-actions.md#declare-an-action).

---

## 1. Local ACP v1 Engine (`protocol: "acp"`)

Create `~/.calico/agents/custom-acp.json`:

```json
{
  "id": "custom-acp",
  "label": "Custom ACP",
  "protocol": "acp",
  "icon": "spark",
  "command": "/path/to/custom-acp-cli",
  "args": [],
  "env": {
    "CUSTOM_ACP_BASE_URL": "http://127.0.0.1:9100"
  },
  "models_command": ["--models", "--json"],
  "models": [
    { "id": "default-model", "label": "Default Model" }
  ],
  "default_model": "default-model",
  "model_env": "CUSTOM_ACP_MODEL"
}
```

Key fields:

| Field | Description |
| --- | --- |
| `id` | Required. Lowercase ASCII identifier (`^[a-z0-9][a-z0-9_-]{0,31}$`). Appears in the New launcher, header engine switcher, composer target picker, and CLI `calico spawn --kind <id>`. |
| `label` | Display name shown in the Web UI (defaults to `id`). |
| `protocol` | `"acp"` for ACP v1 stdio engines (default for custom IDs), or `"tui"` for terminal engines / overrides. |
| `command` | Single executable name (resolved via `PATH`, `~/.local/bin`, etc.) or absolute / `~/` path. |
| `args` | Optional static arguments passed to `command`. |
| `env` | Optional environment variables merged into the child process environment (never exposed over HTTP APIs). |
| `models` | Optional static model list (strings or `{ "id", "label", "note", "efforts" }` objects). |
| `models_command` | Optional dynamic model query. If the first entry starts with `-` (e.g. `["--models", "--json"]`), Calico invokes `<command> --models --json`; otherwise it invokes `models_command[0]` with `models_command[1:]`. Supports JSON arrays of strings, arrays of objects (`id`/`key`, `label`/`display_name`/`name`, `compatible`), or `{ "models": [...] }`. |
| `default_model` | Default model ID used when the user leaves model selection on default. |
| `model_env` | Optional environment variable name set to the chosen model (or `default_model`), for ACP servers that read model selection from the environment rather than `session/new`. Calico also negotiates ACP v1.4 `session/set_config_option` (falling back to `session/config/set`) for model and reasoning effort config options, `session/resume` / `session/load` for session resume, and `session/close` on graceful shutdown, ignoring `-32601` when unsupported. |
| `model_flag` / `effort_flag` / `cwd_flag` / `bypass_args` | Optional CLI flags passed when launching the ACP child process. |

---

## 2. Built-in Engine Command Override (`protocol: "tui"`)

To launch a built-in engine through a custom wrapper script (such as a version manager, proxy launcher, or custom provider wrapper), either set the override in **Settings → Local engines & command overrides**, or drop a file matching the canonical kind into `~/.calico/agents/codex.json`:

```json
{
  "id": "codex",
  "protocol": "tui",
  "command": "my-codex-launcher",
  "args": ["--profile", "team"],
  "env": {
    "MY_GATEWAY_URL": "https://gateway.example.com"
  },
  "detect_as": "codex"
}
```

When a command override is active, Calico launches the command inside a fresh Herdr pane with `HERDR_AGENT=<detect_as>` (supported by Herdr v0.9.5+), keeping folder trust, session resume, transcript streaming, and model lists working seamlessly. Set `"detect_as": "none"` to omit the `HERDR_AGENT` hint.

---

## 3. Multi-Machine Fleet Discovery

Each machine reads its own `~/.calico/agents/*.json`. When connected to a hub over the yamux node tunnel:

- The hub proxies `GET /api/agent-plugins?machine=<id>` and `GET /api/models?kind=<plugin>&machine=<id>` to that machine.
- Selecting a machine in the New launcher or composer automatically displays the plugins registered on that machine.
- `calico spawn --kind <id> --machine <name> ...` routes plugin launches transparently to the target machine without copying local environment variables across machines.

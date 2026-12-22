# Security Policy

## Official Sources & Anti-Impersonation

To protect against impersonation sites and trojanized downloads, obtain Calico **only** from these official sources:

- **Release installer**: `https://bibibox.github.io/calico/install.sh`
- **Prebuilt binaries & checksums**: `https://github.com/bibibox/calico/releases`
- **Source code**: `https://github.com/bibibox/calico`. Build and install from a checkout with `sh docs/install.sh`. Source builds stay on the development channel.

> **Warning**: Calico does **not** distribute a native Windows `.exe` installer, does **not** have any third-party mirror, download portal, or alternate domain, and does **not** require a native desktop app. On Windows, run the official Linux binary inside **WSL2** or connect via Chrome / Edge to your hub URL.

## Verifying Downloads

Every GitHub Release ships four prebuilt binaries (`calico-darwin-arm64`, `calico-darwin-amd64`, `calico-linux-amd64`, `calico-linux-arm64`) alongside `checksums.txt`. When downloading release binaries, the official installer and `calico update` check the SHA-256 digest before installing. A digest from the same release detects corruption but does not independently authenticate the publisher. To verify manually:

```sh
curl -fsSLO https://github.com/bibibox/calico/releases/latest/download/checksums.txt
shasum -a 256 -c --ignore-missing checksums.txt
```

## Security Model & Network Scope

- **Self-hosted & zero telemetry**: Calico runs locally on your own machines with an embedded SQLite database and embedded Web UI—no external CDN and no third-party cloud relay.
- **Installer effects**: The Hub installer sets up a user service and checks herdr. It may install or upgrade herdr from `https://herdr.dev/install.sh` and add missing Claude Code or Antigravity integrations. Set `CALICO_NO_INTEGRATION=1` to skip automatic integration changes or `CALICO_NO_HERDR=1` to manage herdr yourself. Installing the Codex hook requires explicit opt-in.
- **Network exposure**: The default Hub listens on `127.0.0.1:7789`. Use a trusted network for LAN access. Use a VPN or HTTPS reverse proxy for access across networks. Treat tokens, login URLs and pairing codes as secrets.

## Reporting a Vulnerability

Please do **not** open a public GitHub issue for suspected security vulnerabilities.

Instead, report privately via [GitHub Security Advisories](https://github.com/bibibox/calico/security/advisories/new) with reproduction steps, affected component, and impact assessment. We will acknowledge reports promptly and coordinate a fix before public disclosure.

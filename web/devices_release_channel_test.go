package web

import "testing"

// Devices page: install/update commands use the public release installer in
// both languages, and dev builds (dev, dev-<sha>) get no update controls.
func TestDevicesReleaseInstallAndDevBuilds(t *testing.T) {
	t.Parallel()

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

const i18nSrc = fs.readFileSync("i18n.js", "utf8");
const src = fs.readFileSync("js/11c-devices-updates.js", "utf8") + fs.readFileSync("js/11p-devices-panel.js", "utf8").replaceAll("__S.", "");
const RELEASE = "curl -fsSL https://bibibox.github.io/calico/install.sh | sh -s --";
const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const copyAttr = (cmd) => 'data-copy="' + esc(cmd) + '"';

async function render(lang, payload) {
  const body = { innerHTML: "", addEventListener() {}, querySelector: () => null, querySelectorAll: () => [] };
  const ctx = vm.createContext({
    store: { get: (_k, d) => d, set() {} },
    document: { hidden: false, activeElement: null, addEventListener() {} },
    $: (sel) => (sel === "#devices-body" ? body : null),
    setInterval: () => 0, clearInterval() {}, setTimeout: () => 0, clearTimeout() {},
    esc, isLoginVisible: () => false, view: "devices", pickOpen: null, hubs: [], remote: new Map(),
    devHomeDisplay: (h) => h || "",
    api: async (path, opts) => {
      if (path === "/api/devices") return payload;
      if (path === "/api/pair/new") return { code: opts.body.kind === "machine" ? "MACH0001" : "BROW0001", expires: new Date(Date.now() + 600000).toISOString() };
      if (path.startsWith("/api/pair/status")) return { state: "active" };
      throw new Error("unexpected " + path);
    },
  });
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });
  ctx.CalicoI18n.setLang(lang, { persist: false });
  ctx.tx = (key, zh, vars) => ctx.CalicoI18n.t(key, vars, zh);
  vm.runInContext(src, ctx, { filename: "11c-devices-updates.js" });
  vm.runInContext("versionInfo.latest = " + JSON.stringify(payload.latest), ctx);
  await ctx.newCode("machine");
  await ctx.loadDevices();
  return body.innerHTML;
}

(async () => {
  // Dev Hub: release pairing command (IPv6 still shell-quoted), no auto-update
  // switch or version check, release nodes stay updatable, dev nodes don't.
  const devHtml = await render("zh", {
    hub: { name: "box", version: "dev-abc1234", herdr: true },
    addresses: ["http://[fd00::1]:7788"],
    latest: "v0.4.4",
    devices: [
      { id: "rel", kind: "machine", name: "mac", online: true, version: "v0.4.3" },
      { id: "src", kind: "machine", name: "lab", online: true, version: "dev" },
      { id: "old", kind: "machine", name: "legacy", online: true, version: "v0.0.1" },
    ],
  });
  const nodeArgs = "node --hub 'http://[fd00::1]:7788' --code MACH0001";
  assert.ok(devHtml.includes(copyAttr(RELEASE + " " + nodeArgs)), "dev Hub pairs nodes with the release installer");
  assert.ok(devHtml.includes(copyAttr("calico " + nodeArgs)), "installed nodes keep calico node");
  assert.ok(devHtml.includes("下载最新正式版"), "zh pairing intro describes the release download");
  assert.ok(!/docs\/install\.sh|源码根目录/.test(devHtml), "no source-checkout instructions remain");
  assert.ok(!devHtml.includes('data-act="toggle-auto-update"'), "dev Hub hides the auto-update switch");
  assert.ok(!devHtml.includes("data-ver-recheck") && !devHtml.includes('data-update=""'), "dev Hub has no version check or self-update");
  assert.ok(devHtml.includes('title="开发版，不参与自动更新和网页更新">dev-abc1234<'), "dev Hub version is marked as a dev build");
  assert.ok(devHtml.includes('data-update="rel"') && devHtml.includes(copyAttr(RELEASE + " node")), "release node keeps web update and manual command");
  assert.ok(!devHtml.includes('data-update="src"') && devHtml.includes('title="开发版，不参与自动更新和网页更新">dev<'), "dev node is marked and not updatable");
  assert.ok(!devHtml.includes('data-update="old"') && devHtml.includes('title="开发版，不参与自动更新和网页更新">v0.0.1<'), "historical v0.0.1 source build is treated as dev");

  // Release Hub, English: switch, Hub update row, and the same commands.
  const relHtml = await render("en", {
    hub: { name: "box", version: "v0.4.3", herdr: true },
    addresses: ["http://10.0.0.5:7788"],
    latest: "v0.4.4",
    devices: [],
  });
  assert.ok(relHtml.includes('data-act="toggle-auto-update"'), "release Hub shows the auto-update switch");
  assert.ok(relHtml.includes('data-update=""') && relHtml.includes(copyAttr(RELEASE + " hub")), "release Hub offers web update and manual hub command");
  assert.ok(relHtml.includes(copyAttr(RELEASE + " node --hub http://10.0.0.5:7788 --code MACH0001")), "en pairing command is the same release one-liner");
  assert.ok(relHtml.includes("download the latest stable release") && relHtml.includes("run this on this machine"), "en copy describes the release install");
  assert.ok(!/docs\/install\.sh|checkout|Go 1\.25/.test(relHtml), "no source-checkout instructions remain in en");
})().catch((err) => { console.error(err); process.exit(1); });
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("devices release channel: %v\n%s", err, out)
	}
}

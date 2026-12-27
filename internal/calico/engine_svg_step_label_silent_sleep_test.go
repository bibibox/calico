package calico

import (
	"path/filepath"
	"testing"
)

func TestEngineBrandSVGGlyphsAndUnifiedHelper(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	script := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert");
const { readWebAppJS, readWebAppCSS } = require(path.resolve("scripts/web-bundle.cjs"));

const appSrc = readWebAppJS(path.resolve("."));
const cssSrc = readWebAppCSS(path.resolve("."));
const htmlSrc = fs.readFileSync(path.resolve("web/index.html"), "utf8");
const i18nSrc = fs.readFileSync(path.resolve("web/i18n.js"), "utf8");

// 1) CSS contracts for balanced engine SVGs, restrained sidebar glyph weight, and icon containers
{
  const name = "web/app.css", css = cssSrc;
  for (const tok of [
    "svg.eng-fill { fill: currentColor; stroke: none; }",
    ".item .glyph { width: 26px; height: 22px; display: grid; place-items: center; color: var(--fg-3); transition: color .14s ease, opacity .14s ease; }",
    ".item .glyph svg { width: 15px; height: 15px; display: block; opacity: .88; transition: opacity .14s ease; }",
    ".item:hover .glyph, .item.active .glyph { color: var(--fg-2); }",
    ".item:hover .glyph svg, .item.active .glyph svg { opacity: 1; }",
    ".side.is-plan-a #recent-list .glyph svg { width: 14px; height: 14px; }",
    ".pl-icon svg, .pl-icon img { display: block; width: 18px; height: 18px; }",
    ".pick .pi svg, .pick-pop .pi svg { width: 15px; height: 15px; display: block; }",
    ".chp-eng-ico { display: inline-flex; align-items: center; justify-content: center; flex: none; width: 13px; height: 13px; color: currentColor; }",
    ".engine-ico { display: inline-flex; align-items: center; justify-content: center; flex: none; width: 15px; height: 15px; color: var(--fg-2); }",
  ]) {
    assert.ok(css.includes(tok), name + " missing " + tok);
  }
}

// 2) The new-session picker draws its agent icons from engineGlyph (Magpie engines Claude Code's, plugins from pluginGlyph), never inline SVGs
{
  const name = "web/index.html", html = htmlSrc;
  const dlg = html.match(/<dialog[^>]*id="proj-launch"[^>]*><\/dialog>/);
  assert.ok(dlg, name + " must keep #proj-launch empty for 07g to fill");
  assert.ok(appSrc.includes("const ncGlyph = (kind, machine) => (kind in NC_KINDS ? engineGlyph(kind) : ncEngine(machine, kind) ? engineGlyph(\"claude\") : pluginGlyph("), "web/app.js picker icons must come from engineGlyph / pluginGlyph");
  assert.ok(appSrc.includes('<span class="pl-icon">${ncGlyph(a.kind, projLn.machine)}</span>'), "web/app.js picker cards must use ncGlyph");
}

// 3) Bilingual i18n keys for worker.todoStepRatio
{
  const name = "web/i18n.js", src = i18nSrc;
  assert.ok(src.includes('"worker.todoStepRatio": "第{step}/{total}步"'), name + " missing ZH worker.todoStepRatio");
  assert.ok(src.includes('"worker.todoStepRatio": "Step {step}/{total}"'), name + " missing EN worker.todoStepRatio");
}

// 4) JS wiring in web/app.js
{
  const name = "web/app.js", src = appSrc;
  for (const tok of [
    "function engineGlyph(kind)",
    "iconOf: engineGlyph,",
    '<span class="engine-ico" aria-hidden="true">${engineGlyph(kind)}</span>',
    "glyphHtml: engineGlyph(kind),",
    "glyphHtml: engineGlyph(e.kind),",
    "glyphHtml: engineGlyph(h.kind),",
    ">${engineGlyph(e.kind)}</span>",
    ">${engineGlyph(h.kind)}</span>",
    'const optIcon = (o) => o.dataset.glyph ?',
    '<span class="pi" aria-hidden="true">${engineGlyph(o.dataset.glyph)}</span>',
  ]) {
    assert.ok(src.includes(tok), name + " missing " + tok);
  }
}

// 5) Runtime VM verification of engineGlyph, aliases, plugin fallback, and chpEngineDropdownHtml
const glyphStart = appSrc.indexOf("const svgF = ");
const glyphEnd = appSrc.indexOf("function standalonePluginsFor(");
assert.ok(glyphStart > 0 && glyphEnd > glyphStart, "GLYPHS + engineGlyph slice found");
const ddStart = appSrc.indexOf("// @@ENGINE_DROPDOWN_START@@");
const ddEnd = appSrc.indexOf("// @@ENGINE_DROPDOWN_END@@");
assert.ok(ddStart > 0 && ddEnd > ddStart, "chpEngineDropdownHtml slice found");

const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const env = vm.runInNewContext(
  "(function(esc){\nconst ICON_SRC = \"/icon.svg\";\n" +
    appSrc.slice(glyphStart, glyphEnd) + "\n" +
    appSrc.slice(ddStart, ddEnd) + "\n" +
    "return { GLYPHS, KIND_GLYPH_ALIAS, engineGlyph, pluginById, chpEngineDropdownHtml };\n" +
  "})"
)(esc);

// Airy open-line filled brand glyphs (radial starburst / hollow interlocking knot)
for (const k of ["claude", "codex"]) {
  const svg = env.engineGlyph(k);
  assert.ok(svg.startsWith('<svg class="eng-fill" viewBox="-1.5 -1.5 27 27" fill-rule="evenodd" aria-hidden="true" focusable="false">'), k + " must use eng-fill brand SVG wrapper");
  assert.ok(svg.includes("<path ") && svg.endsWith("</svg>"), k + " must contain valid path markup");
}
// Fine-stroke hollow glyphs (including Antigravity arch, Doubao folded ribbon, and Cursor isometric cube)
for (const k of ["agy", "doubao", "cursor", "pi", "omp", "agent", "plugin", "code", "spark", "shell"]) {
  const svg = env.engineGlyph(k);
  assert.ok(svg.startsWith('<svg viewBox="0 0 24 24" aria-hidden="true" focusable="false">'), k + " must use 24x24 fine-stroke SVG wrapper");
  assert.ok(!svg.includes("eng-fill"), k + " must stay light hollow stroke rather than heavy solid fill");
  assert.ok(svg.includes("<path ") || svg.includes("<rect ") || svg.includes("<circle "), k + " must contain valid vector markup");
}
// Aliases & case/whitespace normalization
assert.equal(env.engineGlyph("antigravity"), env.engineGlyph("agy"), "antigravity alias");
assert.equal(env.engineGlyph("  Antigravity "), env.engineGlyph("agy"), "trimmed/case-insensitive alias");
assert.equal(env.engineGlyph("cursor-agent"), env.engineGlyph("cursor"), "cursor-agent alias");
assert.equal(env.engineGlyph("oh-my-pi"), env.engineGlyph("omp"), "oh-my-pi alias");
assert.equal(env.engineGlyph("openai"), env.engineGlyph("codex"), "openai alias");
assert.equal(env.engineGlyph("unknown-engine"), env.GLYPHS.agent, "unknown falls back to agent glyph");

// Custom plugin lookup via pluginById
env.pluginById.set("my-cli", { id: "my-cli", icon: "spark" });
assert.equal(env.engineGlyph("my-cli"), env.GLYPHS.spark, "registered plugin resolves custom icon");
env.pluginById.set("plain-cli", { id: "plain-cli", icon: "" });
assert.equal(env.engineGlyph("plain-cli"), env.GLYPHS.plugin, "plugin without icon resolves plugin glyph");
env.pluginById.set("plain-term", { id: "plain-term", icon: "terminal" });
assert.equal(env.engineGlyph("plain-term"), env.GLYPHS.shell, "generic plugin with terminal icon keeps shell glyph");

// Explicit brand icon on plugin overrides generic fallback
env.pluginById.set("custom-wrapper-a", { id: "custom-wrapper-a", icon: "claude" });
assert.equal(env.engineGlyph("custom-wrapper-a"), env.GLYPHS.claude, "explicit claude icon on plugin");
env.pluginById.set("custom-wrapper-b", { id: "custom-wrapper-b", icon: "codex" });
assert.equal(env.engineGlyph("custom-wrapper-b"), env.GLYPHS.codex, "explicit codex icon on plugin");
env.pluginById.set("custom-wrapper-c", { id: "custom-wrapper-c", icon: "antigravity" });
assert.equal(env.engineGlyph("custom-wrapper-c"), env.GLYPHS.agy, "explicit antigravity alias icon on plugin");

// Explicit non-generic custom icon still takes precedence over ID inference
env.pluginById.set("claude-spark", { id: "claude-spark", icon: "spark" });
assert.equal(env.engineGlyph("claude-spark"), env.GLYPHS.spark, "explicit spark icon wins over name inference");
env.pluginById.set("claude-chat", { id: "claude-chat", icon: "chat" });
assert.equal(env.engineGlyph("claude-chat"), env.GLYPHS.plugin, "explicit UI icon (chat) is not overridden by brand name inference");

// Generic icon (terminal/cpu/empty) falls back to detect_as then word-boundary ID inference
env.pluginById.set("alt-runner", { id: "alt-runner", icon: "terminal", detect_as: "codex" });
assert.equal(env.engineGlyph("alt-runner"), env.GLYPHS.codex, "detect_as resolves brand icon over generic terminal icon");
env.pluginById.set("claude-custom", { id: "claude-custom", icon: "terminal" });
assert.equal(env.engineGlyph("claude-custom"), env.GLYPHS.claude, "claude-custom with terminal icon infers claude glyph");
env.pluginById.set("codex-custom", { id: "codex-custom", icon: "cpu" });
assert.equal(env.engineGlyph("codex-custom"), env.GLYPHS.codex, "codex-custom with cpu icon infers codex glyph");

// Cold-start (before pluginById loads) word-boundary inference
assert.equal(env.engineGlyph("custom-claude"), env.GLYPHS.claude, "custom-claude cold-start infers claude");
assert.equal(env.engineGlyph("custom-codex"), env.GLYPHS.codex, "custom-codex cold-start infers codex");
assert.equal(env.engineGlyph("windows-codex-custom"), env.GLYPHS["windows-codex"], "windows-codex-custom infers windows-codex");
assert.equal(env.engineGlyph("my_gemini_cli"), env.GLYPHS.gemini, "my_gemini_cli infers gemini");

// Non-boundary / false-positive names must NOT match brand icons
for (const neg of ["myclaudex", "codexample", "my-api-cli", "pipeline-bot"]) {
  assert.equal(env.engineGlyph(neg), env.GLYPHS.agent, neg + " must not false-match a brand icon");
}

// pluginIconSVG handles brand icons, spark/code/agent/bot/shell, detect_as inference, and preserves explicit UI icons
const pIconStart = appSrc.indexOf("function pluginIconSVG(");
const pIconEnd = appSrc.indexOf("function pluginIsEnabledForPage(", pIconStart);
assert.ok(pIconStart > 0 && pIconEnd > pIconStart, "pluginIconSVG slice found");
const pEnv = vm.runInNewContext(
  "(function(esc, INT_ICONS){\nconst ICON_SRC = \"/icon.svg\";\n" +
    appSrc.slice(glyphStart, glyphEnd) + "\n" +
    appSrc.slice(pIconStart, pIconEnd) + "\n" +
    "return { GLYPHS, pluginIconSVG };\n" +
  "})"
)(esc, { gitforge: "<git/>", plug: "<plug/>", cpu: "<cpu/>", terminal: "<term/>", chat: "<chat/>" });
assert.equal(pEnv.pluginIconSVG({ id: "claude-spark", kind: "bridge", icon: "spark" }), pEnv.GLYPHS.spark, "pluginIconSVG renders spark glyph instead of cpu");
assert.equal(pEnv.pluginIconSVG({ id: "my-code", kind: "bridge", icon: "code" }), pEnv.GLYPHS.code, "pluginIconSVG renders code glyph");
assert.equal(pEnv.pluginIconSVG({ id: "my-bot", kind: "bridge", icon: "bot" }), pEnv.GLYPHS.agent, "pluginIconSVG renders agent glyph for bot");
assert.equal(pEnv.pluginIconSVG({ id: "claude-custom", kind: "bridge", icon: "terminal" }), pEnv.GLYPHS.claude, "pluginIconSVG infers claude for bridge with terminal icon");
assert.equal(pEnv.pluginIconSVG({ id: "alt-runner", kind: "bridge", icon: "cpu", detect_as: "codex" }), pEnv.GLYPHS.codex, "pluginIconSVG infers codex from detect_as");
assert.equal(pEnv.pluginIconSVG({ id: "claude-chat", kind: "bridge", icon: "chat" }), "<chat/>", "pluginIconSVG preserves explicit UI icon chat");
assert.equal(pEnv.pluginIconSVG({ id: "claude-custom", kind: "bridge", icon: "terminal" }, "terminal"), "<term/>", "explicit iconOverride wins over inference");

// Header engine dropdown & single-engine static pill embed icons cleanly
const ddHtml = env.chpEngineDropdownHtml({
  engines: [
    { kind: "claude", label: "Claude" },
    { kind: "antigravity", label: "Antigravity" },
  ],
  cur: "claude",
  open: true,
  triggerName: "Claude",
  iconOf: env.engineGlyph,
});
assert.ok(ddHtml.includes('<span class="chp-eng-ico" aria-hidden="true">' + env.engineGlyph("claude") + '</span>'), "trigger & current option include claude brand SVG");
assert.ok(ddHtml.includes('<span class="chp-eng-ico" aria-hidden="true">' + env.engineGlyph("agy") + '</span>'), "antigravity option resolves agy brand SVG");

const staticHtml = env.chpEngineDropdownHtml({
  engines: [{ kind: "codex", label: "Codex" }],
  cur: "codex",
  staticText: "引擎 · Codex",
  iconOf: env.engineGlyph,
});
assert.ok(staticHtml.includes('class="pop-id-engine chp-engine-static"'), "single-engine static pill class");
assert.ok(staticHtml.includes('<span class="chp-eng-ico" aria-hidden="true">' + env.engineGlyph("codex") + '</span>引擎 · Codex'), "single-engine static pill embeds codex SVG");
`
	if out, err := runNodeTest(t, root, script); err != nil {
		t.Fatalf("engine brand SVG & unified helper test failed: %v\n%s", err, string(out))
	}
}

func TestSilentAutoHibernationFrontendAndQuoteFilter(t *testing.T) {
	t.Parallel()

	// 1) Quote visibility drops legacy auto-hibernation DB rows (no stored kind).
	legacySleepEntries := []*Entry{
		{ID: "e1", Role: "event", Ref: "mem-1", Tone: "info", Text: "已自动休眠 mem-1（为释放本机内存，记录已保留，随时可继续）"},
		{ID: "e2", Role: "event", Ref: "idle-1", Tone: "info", Text: "已自动休眠 idle-1（长时间闲置，记录已保留，随时可继续）"},
		{ID: "e3", Role: "event", Ref: "fault-1", Tone: "info", Text: "已自动休眠 fault-1（未能正常启动，已自动清理）"},
	}
	for _, e := range legacySleepEntries {
		if isVisibleTimelineEvent(e) {
			t.Fatalf("isVisibleTimelineEvent(%q) = true, want false for legacy auto-hibernation chatter", e.Text)
		}
	}
	// Raw worker report events are also hidden from main chat (aligned with frontend isHiddenSuperEntry).
	if isVisibleTimelineEvent(&Entry{ID: "e4r", Role: "event", Ref: "wk-1", Tone: "done", Text: "wk-1 回报：修复完成"}) {
		t.Fatalf("isVisibleTimelineEvent(worker report) = true, want false")
	}
	// Spawn bars and non-sleep router/system events must remain visible.
	visibleEntries := []*Entry{
		{ID: "e4", Role: "event", Ref: "wk-1", Tone: "spawn", Text: "派出 wk-1（codex）：修复完成"},
		{ID: "e5", Role: "event", Ref: "", Tone: "info", Text: "已自动休眠 测试系统消息"},
		{ID: "e6", Role: "event", Ref: routerName, Tone: "error", Text: "Calico 出错了：API Error"},
	}
	for _, e := range visibleEntries {
		if !isVisibleTimelineEvent(e) {
			t.Fatalf("isVisibleTimelineEvent(%q) = false, want true", e.Text)
		}
	}

	// 2) The Hub keeps legacy auto-hibernation rows and raw worker reports off
	// chat:main and out of unread, while dispatch bars, Calico replies and
	// router errors stay visible.
	for _, e := range append(legacySleepEntries, &Entry{ID: "e4", Role: "event", Ref: "wk-1", Tone: "done", Text: "wk-1 回报：已完成验收"}) {
		if !hiddenOnMainTimeline(e) || countsAsUnread(e) {
			t.Fatalf("%q must stay off the main timeline and out of unread", e.Text)
		}
	}
	for _, e := range []*Entry{
		{ID: "e4s", Role: "event", Ref: "wk-1", Tone: "spawn", Text: "已派发任务 · 验收检查"},
		{ID: "e5", Role: "calico", Ref: routerName, Text: "已自动休眠 mem-1 不是系统事件而是回复文本"},
		{ID: "e6", Role: "event", Ref: routerName, Tone: "error", Text: "Calico 出错了：401"},
	} {
		if hiddenOnMainTimeline(e) {
			t.Fatalf("%q must stay visible", e.Text)
		}
	}
}

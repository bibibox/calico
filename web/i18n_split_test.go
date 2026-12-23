package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The served scripts in node: a page in Chinese loads no English; one in English loads it ahead of the next script;
// one switched to English loads it then, shows it once it is here, and not if switched back meanwhile.
func TestI18nLoadsEnglishWhenShown(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var files []string
	for _, name := range []string{"i18n.js", "i18n-en.js"} {
		b, err := FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, filepath.Join(dir, name))
		if err := os.WriteFile(files[len(files)-1], b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runNodeScriptOutput(t, "", `
const vm = require("node:vm"), assert = require("node:assert/strict");
const [core, en] = process.argv.slice(1).map((f) => require("node:fs").readFileSync(f, "utf8"));
function page(pref) {
  const written = [], added = [], stored = new Map(pref ? [["calico.lang", JSON.stringify(pref)]] : []);
  const ctx = vm.createContext({
    localStorage: { getItem: (k) => stored.get(k) ?? null, setItem: (k, v) => stored.set(k, v) }, navigator: { language: "zh-CN" },
    document: {
      currentScript: { src: "http://hub/i18n.js?v=1" }, documentElement: { dataset: {} }, querySelectorAll: () => [], write: (s) => written.push(s),
      createElement: () => ({ remove() {} }), head: { appendChild: (s) => added.push(s) },
    },
  });
  ctx.window = ctx;
  vm.runInContext(core, ctx);
  return { I: ctx.CalicoI18n, written, added, stored, land: async (s) => { vm.runInContext(en, ctx); s.onload(); await 0; await 0; } };
}
(async () => {
  let p = page("zh");
  assert.deepEqual([p.written, p.added, p.I.t("common.cancel")], [[], [], "取消"]);

  let changes = 0;
  p.I.onChange(() => changes++);
  p.I.setLang("en");
  assert.equal(p.added[0].src, "http://hub/i18n-en.js?v=1");
  assert.deepEqual([p.I.getLang(), p.I.getPref(), changes], ["zh", "en", 0], "Chinese until English is here");
  await p.land(p.added[0]);
  assert.deepEqual([p.I.getLang(), p.I.t("common.cancel"), changes], ["en", "Cancel", 1]);
  p.I.setLang("zh");
  p.I.setLang("en");
  assert.deepEqual([p.I.getLang(), p.added.length], ["en", 1], "loaded once");

  p = page("zh");
  p.I.setLang("en");
  p.I.setLang("zh");
  await p.land(p.added[0]);
  assert.equal(p.I.getLang(), "zh", "switched back meanwhile");

  p = page("zh");
  p.I.setLang("en");
  p.added[0].onerror();
  await 0; await 0;
  assert.equal(p.I.t("common.cancel"), "取消");
  p.I.setLang("en");
  assert.equal(p.added.length, 2, "a failed load is tried again");

  p = page("en");
  assert.deepEqual([p.written, p.added], [['<script src="http://hub/i18n-en.js?v=1"></script>'], []]);
  await p.land({ onload() {} });
  assert.equal(p.I.t("common.cancel"), "Cancel");

  p = page("en"); // its first load failed
  changes = 0;
  p.I.onChange(() => changes++);
  assert.equal(p.I.t("common.cancel"), "取消");
  p.I.setLang("en");
  await p.land(p.added[0]);
  assert.deepEqual([p.I.t("common.cancel"), changes], ["Cancel", 1], "drawn again once English is here");
  console.log("ok");
})().catch((e) => { console.log(e.message); process.exit(1); });
`, files...)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("i18n: %v\n%s", err, out)
	}
}

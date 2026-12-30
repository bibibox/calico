package web

import (
	"os"
	"path/filepath"
	"testing"
)

// A file a reply names alone links only once its session's directory is seen to hold it, and opens on the machine
// asked; anything else stays plain code. A message asks once a name however often it is redrawn, the next one afresh.
func TestBareFileNamesLinkOnceSeen(t *testing.T) {
	t.Parallel()
	tmpJS := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(tmpJS, AppJS(), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
const assert = require("node:assert/strict");
const src = require("node:fs").readFileSync(process.argv[1], "utf8");
const start = src.indexOf("  const BARE_FILE_RE ="), end = src.indexOf("  function isPureHttpUrl(");
assert.ok(start > 0 && end > start, "missing the bare file block");
const extRe = src.match(/const KNOWN_INLINE_EXT_RE = .*;/)[0];

let asked = [], offline = false, seen;
const files = new Set(["desk /work/plan.html", "desk /work/说明.md"]);
class IntersectionObserver {
  constructor(cb) { this.els = new Set(); seen = () => cb([...this.els].map((target) => ({ target, isIntersecting: true })), this); }
  observe(el) { this.els.add(el); }
  unobserve(el) { this.els.delete(el); }
}
const { linkBareFiles } = new Function("IntersectionObserver", "esc", "EXACT_QS", "fileReadRoute", "authFetch", "normalizeLocalPath", "renderInlineFilePathLink", "reconcileThreadScrollPinFor",
  extRe + "\n" + src.slice(start, end) + "\nreturn { linkBareFiles };")(
  IntersectionObserver, (s) => s, "&exact=1", (path, machine, q) => ({ hub: null, url: machine + " " + path + q }),
  async (url, init) => {
    assert.equal(init.method, "HEAD");
    if (offline) return { ok: false, status: 503 };
    asked.push(url.replace(/&exact=1$/, ""));
    return { ok: files.has(asked.at(-1)) };
  },
  (name, base) => base.replace(/_$/, "") + name,
  (path, label, chip, attrs, shown, output) => "LINK " + output.machine + " " + path + (output.fileOnly && attrs.includes("data-output-open") ? "" : " inexact"), () => {});

// A message as drawn: draw() puts new nodes in it, as the stream does.
const message = (over = {}) => {
  const th = { _threadCwd: "/work", _threadMachine: "desk", ...over }, msg = {};
  const at = (name) => (s) => (s === ".thread" ? th : s === ".msg" ? msg : name.startsWith("in-pre") ? {} : null);
  let codes;
  return {
    async draw(...names) {
      codes = names.map((name) => ({ textContent: name, outerHTML: name, isConnected: true, closest: at(name) }));
      linkBareFiles({ querySelectorAll: () => codes });
      const atOnce = codes.map((c) => c.outerHTML);
      seen();
      await new Promise((r) => setTimeout(r));
      return { atOnce, then: codes.map((c) => c.outerHTML) };
    },
  };
};
const count = async (fn) => { asked = []; const r = await fn(); return [r, asked.length]; };

(async () => {
  const plan = "LINK desk /work/plan.html";
  const a = message(), others = ["in-pre.md", "web/app.js", "--help.md", "Array.map", "go build"];
  let [r, n] = await count(() => a.draw("plan.html", "说明.md", "gone.png", "plan.html", ...others));
  assert.deepEqual(r.atOnce[0], "plan.html", "nothing links before it is seen to be there");
  assert.deepEqual(r.then, [plan, "LINK desk /work/说明.md", "gone.png", plan, ...others]);
  assert.deepEqual(asked, ["desk /work/plan.html", "desk /work/说明.md", "desk /work/gone.png"], "each file once, and only file names");

  [r, n] = await count(async () => { for (let i = 0; i < 20; i++) r = await a.draw("plan.html", "gone.png"); return r; });
  assert.equal(n, 0, "a message redrawn (streaming) asks nothing twice, a miss neither");
  assert.deepEqual(r.atOnce, [plan, "gone.png"]);

  files.add("desk /work/gone.png");
  files.delete("desk /work/plan.html");
  assert.deepEqual((await message().draw("gone.png", "plan.html")).then, ["LINK desk /work/gone.png", "plan.html"], "the next message sees what was written and deleted since");

  const b = message();
  offline = true;
  assert.deepEqual((await b.draw("gone.png")).then, ["gone.png"]);
  offline = false;
  assert.deepEqual((await b.draw("gone.png")).then, ["LINK desk /work/gone.png"], "no answer is no miss");

  assert.deepEqual((await message({ _threadMachine: "" }).draw("gone.png")).then, ["gone.png"], "another machine's file is not this one's");
  [, n] = await count(() => message({ _threadCwd: "" }).draw("gone.png"));
  assert.equal(n, 0, "no session directory: nothing to look in");
  [, n] = await count(() => message({ _threadMachine: undefined }).draw("gone.png"));
  assert.equal(n, 0);
  assert.match(src, /function hydrateRichContent\([^]*?\n    linkBareFiles\(root\);[^]*?\n  }/, "every drawn message is looked at");
})().catch((err) => { console.error(err); process.exitCode = 1; });
`
	if out, err := runNodeScript(t, ".", script, tmpJS); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

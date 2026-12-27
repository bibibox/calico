package web

import (
	"strings"
	"testing"
)

// Automation's page, its panels failing to load after the Hub's answer came: the next read asks for the whole answer
// again. "Not modified" would leave the page with nothing to draw for good.
func TestAutomationRecoversFromFailedPanels(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const apiEtags = new Map(), asked = [], drawn = [], body = { innerHTML: "", contains: () => false };
let autoTab, view = "auto", autoLoadSeq = 0, inboxLoadSeq = 0, inboxRenderLimit = 20, pickOpen = null, pendingFocusTimerId = "", autoCache = {}, down = true;
const $ = () => body, tx = (k, zh) => zh, esc = (s) => s, lazyFailText = (e, other) => other, filteredInboxTriggers = (l) => l;
const isAppPanelsLoaded = () => !down, ensureAppPanelsLoaded = () => Promise.reject(new Error("down"));
const api = async (path, { etagKey }) => { asked.push(apiEtags.has(etagKey)); if (apiEtags.has(etagKey)) return { _notModified: true }; apiEtags.set(etagKey, "v1"); return { triggers: [{ id: "t1" }], threads: [] }; };
const computeInboxSig = (l) => { drawn.push(l.length); throw Object.assign(new Error(), { aborted: true }); };
` + projJSCut(t, "07a-automation.js", "  async function loadAuto(", "\n  }\n") + "\n  }\n" + `
(async () => {
  autoTab = "inbox";
  await loadAuto();
  assert.match(body.innerHTML, /面板组件加载失败，请重试/);
  down = false;
  await loadAuto();
  assert.deepEqual([asked, drawn], [[false, false], [1]]);
  process.stdout.write("ok");
})();
`
	if out, err := runNodeScript(t, "", script); err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("automation: %v\n%s", err, out)
	}
}

package web

import "testing"

// A signed delta is good or bad news only when it is a number or money: "-race 全绿" and "- 备注" are words.
func TestClassifyMetricDeltaNumeric(t *testing.T) {
	t.Parallel()
	script := cutJS(t, "19-markdown-visuals.js", "  function classifyMetricDelta(", "  function metricValVisualUnits(") + `
const assert = require("node:assert/strict");
const want = {
  "": ["", "  ", "-race 全绿", "--dry-run", "- 备注", "− 备注", "+flag", "+ 备注", "normal text"],
  "is-neg": ["-12%", "−3.5s", "-$5", "- 4", "−¥50", "↓ 3", "▼ 2", "↘ 1.5%", "↓ drop"],
  "is-pos": ["+9.85 KiB", "+ 12%", "+$5", "+€2", "↑ 12%", "▲ 3", "↗ 0.5%", "↑ good"],
};
for (const [cls, deltas] of Object.entries(want)) for (const d of deltas) assert.equal(classifyMetricDelta(d), cls, d);
`
	if out, err := runNodeScript(t, ".", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

package web

import "testing"

func TestSidebarPurr(t *testing.T) {
	t.Parallel()
	b, err := rawFS.ReadFile("js/02a-sidebar-purr.js")
	if err != nil {
		t.Fatal(err)
	}
	out, err := runNodeScript(t, "", `
const assert = require("node:assert/strict");
let Purr, notify, markup, play, watched;
const customElements = { define(name, ctor) { assert.equal(name, "calico-purr"); Purr = ctor; } };
const document = { createElement: () => ({ set innerHTML(html) { this.content = { cloneNode: () => html }; } }) };
class HTMLElement {
  attachShadow() {
    assert(!this.shadowRoot, "a reconnected row keeps its existing SVG");
    const style = { setProperty(k, v) { assert.equal(k, "--purr-play"); play = v; } };
    return this.shadowRoot = { append(html) { markup = html; }, querySelector: () => ({ style }) };
  }
}
class IntersectionObserver {
  constructor(fn) { notify = fn; }
  observe(el) { watched = el; }
  unobserve(el) { assert.equal(el, watched); watched = null; }
}
`+string(b)+`
const target = new Purr();
target.connectedCallback();
const bars = [...markup.matchAll(/<rect [^>]+>/g)].map(m => Object.fromEntries([...m[0].matchAll(/(\w+)="([^"]+)"/g)].map(a => a.slice(1))));
assert.deepEqual(bars.map(b => +b.height), [4, 9, 15, 9, 4], "five bars visible before the first observer callback");
for (const [i, b] of bars.entries()) {
  assert.equal(+b.x, 1 + i * 3.85);
  assert.equal(+b.width, 2.62);
  assert.equal(+b.y + b.height / 2, 10);
  assert.equal(b.style, "--i:" + i);
}
assert.match(markup, /transform-origin: center; transform-box: fill-box/);
assert.match(markup, /var\(--i\) \* \.13s/);
assert.equal(watched, target);
notify([{ target, isIntersecting: false }]);
assert.equal(play, "paused");
notify([{ target, isIntersecting: true }]);
assert.equal(play, "", "let the page's background pause take precedence");
target.disconnectedCallback();
assert.equal(watched, null);
target.connectedCallback();
assert.equal(watched, target);
`)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

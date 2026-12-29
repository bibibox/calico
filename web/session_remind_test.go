package web

import (
	"strings"
	"testing"
)

// Session reminders on the web, run in node against stubs: the seen report names the session in front of
// you (at once on a change, cleared when the page is left, the old throttle otherwise), the header bell's
// menu sets / switches / cancels once and always against the Hub, a late read never undoes a write, a
// failed write reads again, the timer form keeps a session link apart from its text, and a reminder in
// the main chat is a bell row with the time after it.
func TestSessionRemindBehavior(t *testing.T) {
	t.Parallel()
	read := func(name string) string {
		t.Helper()
		b, err := rawFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	cut := func(name, from, to string) string {
		t.Helper()
		src := read(name)
		i := strings.Index(src, from)
		if i < 0 {
			t.Fatalf("%s: %q not found", name, from)
		}
		j := strings.Index(src[i:], to)
		if j < 0 {
			t.Fatalf("%s: %q not found after %q", name, to, from)
		}
		return src[i : i+j]
	}
	code := strings.Join([]string{
		cut("js/11a-ext-history.js", "const SESSION_REF_TARGET_RE", "\n"),
		cut("js/20-input-menus-boot.js", "function sessionCiteTarget(", "\n  // Sidebar sessions"),
		cut("js/01-auth-state-notify.js", "// Tell the hub a page of Calico is in front of you", "\n  // Optimistic pin toggles"),
		cut("js/11a-ext-history.js", "// ── session reminders", "\n  function renderExtHead("),
		cut("js/10-inbox-timers-settings.js", "const TIMER_REMIND", "\n"),
		cut("js/10-inbox-timers-settings.js", "function timerPostBody(", "\n  // pre: { link }"),
		cut("js/06-super-render.js", "function buildSuperEventItem(", "\n  function appendSuperTailItems("),
	}, "\n")
	script := "(async () => {\n" + sessRemindStubs + code + "\n" + sessRemindChecks +
		"\n})().then(() => process.stdout.write(\"ok\"), (e) => { process.stdout.write(\"FAIL \" + (e && e.stack || e)); process.exitCode = 1; });\n"
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "ok") {
		t.Fatalf("session reminder checks failed: %v\n%s", err, out)
	}

	html, css, i18n := read("index.html"), read("css/01-conversation-composer.css"), read("i18n.js")
	for _, want := range []string{`id="d-remind" aria-controls="remind-menu" aria-expanded="false"`, `id="x-remind" aria-controls="remind-menu" aria-expanded="false"`, `id="remind-menu" popover="auto" role="group"`, `id="tm-link-field" hidden`} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.html is missing %s", want)
		}
	}
	if !strings.Contains(css, "padding-left: calc(7px + var(--say-av, 26px) + var(--say-gap, 12px));") {
		t.Fatal("a reminder's bell must start where the assistant's text does")
	}
	for _, k := range []string{`"remind.once":`, `"remind.always":`, `"remind.timer":`, `"remind.defaultText":`, `"timer.link":`} {
		if strings.Count(i18n, k) != 2 {
			t.Fatalf("i18n.js: %s must be in zh and en", k)
		}
	}
}

const sessRemindStubs = `
const assert = (c, m) => { if (!c) throw new Error("FAIL: " + m); };
const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const tx = (k, zh, vars) => String(zh).replace(/\{(\w+)\}/g, (m, n) => (vars && vars[n] != null ? String(vars[n]) : m));
const tick = () => new Promise((r) => setImmediate(r));
const defer = () => { const d = {}; d.p = new Promise((a, b) => { d.res = a; d.rej = b; }); return d; };
let now = 1e6;
Date.now = () => now;
const RP = "/api/super/session-reminder";
let hubItems = [];
const calls = [];
let reply = (path, opts) => Promise.resolve(path === RP && !opts.body ? { items: hubItems } : { ok: true });
const api = (path, opts = {}) => { calls.push({ path, body: opts.body, local: opts.local }); return reply(path, opts); };
const seens = () => calls.filter((c) => c.path === "/api/super/seen");
const on = {};
const addEventListener = (t, f) => { (on[t] ||= []).push(f); };
const document = { hidden: false, focused: true, hasFocus() { return this.focused; }, activeElement: null, addEventListener };
const location = { origin: "http://hub" };
const fire = (t) => (on[t] || []).forEach((f) => f());
const setInterval = () => 0, innerWidth = 1200;
let booted = true, cachePreAuth = false, splitPassive = false;
const isLoginVisible = () => false;
const UUID_FULL_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i, tilde = (p) => p;
let view = "calico", current = "";
const panes = { p1: { kind: "claude", session: "s-1", machine: "", cwd: "~/a", title: "Alpha" }, p2: { kind: "codex", session: "c2", machine: "" } };
const find = (id) => panes[id] || null;
const paneRemindSrc = (v) => (v ? { src: v, title: v.title } : null);
const extRemindSrc = () => null;
let sides = 0;
const renderSide = () => { sides++; };
const toasts = [];
const toast = (m, k) => toasts.push([m, k]);
const clipCiteLabel = (s) => s, ensureAppPanelsLoaded = async () => true, openTimerModal = () => {};
const insertCiteTokenIntoValue = (v, a, b, label, target) => ({ token: "[" + label + "](" + target + ")" });
function fakeBtn() {
  const cls = new Set(), attrs = {};
  return { hidden: true, title: "", isConnected: true, classList: { toggle(c, f) { if (f) cls.add(c); else cls.delete(c); }, contains: (c) => cls.has(c) },
    setAttribute(k, v) { attrs[k] = String(v); }, getAttribute: (k) => attrs[k] ?? null,
    getBoundingClientRect: () => ({ right: 500, bottom: 40 }), focus() {} };
}
const menu = { innerHTML: "", pop: false, on: {}, style: {}, offsetWidth: 200,
  matches(s) { return s === ":popover-open" && this.pop; },
  showPopover() { this.pop = true; }, hidePopover() { this.pop = false; this.on.beforetoggle({ newState: "closed" }); },
  addEventListener(t, f) { this.on[t] = f; }, querySelector() { return null; }, querySelectorAll() { return []; }, contains() { return false; } };
const dBtn = fakeBtn();
const $ = (s) => ({ "#remind-menu": menu, "#d-remind": dBtn }[s] || null);
const pick = (m) => menu.on.click({ target: { closest: () => ({ dataset: { remind: m } }) } });
const hhmm = () => "09:05", locEv = (t) => t, curLang = () => "zh";
const refPillsHtml = (t) => esc(t).replace(/\[([^\]]+)\]\((#s\d+)\)/g, '<a class="cite-pill is-session" href="$2">@$1</a>');
`

const sessRemindChecks = `
const p1 = panes.p1, ref1 = { kind: "claude", session: "s-1", machine: "", cwd: "~/a", title: "Alpha" };

// Seen: this page's id always rides along; the session in front of you goes at once, then the old throttle.
fire("focus");
await tick();
assert(seens().length === 1 && !seens()[0].body.view && seens()[0].body.client_id && seens()[0].body.url === "http://hub", "the main chat sends a plain seen with its page id");
const cid = seens()[0].body.client_id;
view = "pane"; current = "p1";
now += 1000;
syncRemindBell(dBtn, paneRemindSrc(find("p1")));
assert(!dBtn.hidden, "the bell shows on the human's own session");
assert(seens().length === 2 && JSON.stringify(seens()[1].body.view) === JSON.stringify(ref1) && seens()[1].body.client_id === cid, "opening a session reports it at once, inside the throttle");
fire("focus");
syncSeenView();
assert(seens().length === 2, "the same view inside 20s sends nothing more");
document.focused = false;
fire("blur");
assert(seens().length === 3 && !seens()[2].body.view && seens()[2].body.client_id === cid, "leaving the page clears its view");
fire("blur");
fire("visibilitychange");
assert(seens().length === 3, "nothing more while away");
document.focused = true;
fire("focus");
assert(seens().length === 4 && seens()[3].body.view?.session === "s-1", "coming back reports the view at once");
now += 21000;
fire("focus");
assert(seens().length === 5 && seens()[4].body.view?.session === "s-1", "the throttled refresh keeps the view");
current = "p2";
syncSeenView();
assert(seens().length === 6 && !seens()[5].body.view, "moving to a session the Hub can't read (short Codex id) clears the view");
splitPassive = true;
current = "p1";
syncSeenView();
assert(seens().length === 6, "an inactive split column does not suppress completion reminders");
splitPassive = false;
syncSeenView();
assert(seens().length === 7 && seens()[6].body.view.session === "s-1", "activating the column reports it");

// Reminders: read from the Hub, shown on the bell and the sidebar.
current = "p1";
hubItems = [{ ...ref1, mode: "always" }];
await loadSessionReminders();
assert(sessRemindMode(p1) === "always" && sides > 0, "a read lands and repaints the sidebar");
assert(dBtn.classList.contains("on") && dBtn.title === "每次好了都会叫你", "the bell is lit with its mode");
assert(remindBellHTML(p1).includes('class="item-bell" data-mode="always"') && remindBellHTML(panes.p2) === "", "sidebar bell only where one is set");

// Menu: toggle buttons for once / always, then 定时提醒…; picking sets, picking again cancels, the other switches.
openRemindMenu(dBtn, paneRemindSrc(p1));
assert(menu.pop && dBtn.getAttribute("aria-expanded") === "true", "the bell opens the menu");
assert(menu.innerHTML.includes('aria-pressed="true" data-remind="always"') && menu.innerHTML.includes('aria-pressed="false" data-remind="once"') && menu.innerHTML.includes('<button type="button" data-remind="timer">'), "menu shows the current mode");
assert(!/role="menu|aria-checked/.test(menu.innerHTML), "plain buttons in a group, no ARIA menu roles");
calls.length = 0;
pick("once");
await tick();
assert(!menu.pop && dBtn.getAttribute("aria-expanded") === "false", "picking closes the menu");
assert(calls.length === 1 && calls[0].path === RP && calls[0].local && JSON.stringify(calls[0].body) === JSON.stringify({ ...ref1, mode: "once" }), "switching posts the session and its mode");
assert(sessRemindMode(p1) === "once" && dBtn.title === "好了会叫你", "switched at once");
openRemindMenu(dBtn, paneRemindSrc(p1));
pick("once");
await tick();
assert(calls.at(-1).body.mode === "" && sessRemindMode(p1) === "" && !dBtn.classList.contains("on"), "picking the current one cancels");
openRemindMenu(dBtn, paneRemindSrc(p1));
menu.hidePopover(); // light dismiss on pointerdown, then the bell's click
openRemindMenu(dBtn, paneRemindSrc(p1));
assert(!menu.pop, "the click that dismissed the menu doesn't reopen it");
now += 1000;

// A read answering after a write never undoes it; a failed write says so and reads the Hub again.
let d = defer();
reply = (path, opts) => (opts.body ? Promise.resolve({ ok: true }) : d.p);
const lp = loadSessionReminders();
await setSessionRemind(ref1, "always");
d.res({ items: [] });
await lp;
assert(sessRemindMode(p1) === "always", "a stale read is dropped");
hubItems = [{ ...ref1, mode: "always" }];
reply = (path, opts) => (opts.body ? Promise.reject(new Error("down")) : Promise.resolve({ items: hubItems }));
calls.length = 0;
await setSessionRemind(ref1, "once");
await tick(); await tick();
assert(toasts.at(-1)?.[1] === "attn" && calls.at(-1).path === RP && !calls.at(-1).body && sessRemindMode(p1) === "always", "a failed write reads the Hub again");

// A reminder posted in the main chat reads them again, once per new entry.
calls.length = 0;
syncRemindersFromEntries([{ id: "e8", role: "event", kind: "reminder" }, { id: "e9", role: "calico" }]);
syncRemindersFromEntries([{ id: "e8", role: "event", kind: "reminder" }]);
assert(calls.filter((c) => c.path === RP).length === 1, "one read per new reminder entry");

// Timer form: a reminder keeps the link apart; another target gets it after the text.
const link = "[Alpha](#s12)";
const a = timerPostBody("in 1h", "", TIMER_REMIND, link);
assert(a.text === "回来看看这个会话" && a.session_link === link && a.kind === "reminder" && a.target === "" && a.owner === "you", "empty text is the default line, the link goes apart");
const b = timerPostBody("in 1h", "ping", "", link);
assert(b.text === "ping " + link && !("session_link" in b) && b.kind === "", "a non-reminder target folds the link into its text");
assert(!("session_link" in timerPostBody("in 1h", "ping", TIMER_REMIND, "")), "no link, no session_link");

// The main chat: a bell, no dot, no 提醒： prefix, pills kept, the time after the words.
const it = buildSuperEventItem({ id: "e9", role: "event", kind: "reminder", text: "提醒：回来看看这个会话 [Alpha](#s12)", at: "2026-12-18T01:05:00Z" }, "k9", null, new Map());
const html = it.render();
assert(html.startsWith('<div class="event is-reminder" data-id="e9">') && html.includes('class="ev-bell"') && !html.includes('class="dot'), "a bell instead of the dot");
assert(!html.includes("提醒：") && html.includes('href="#s12"') && html.indexOf("cite-pill") < html.indexOf('class="when"'), "prefix dropped, link kept, time last");
`

package web

import (
	"strings"
	"testing"
)

// 07g-project-launch.js in node against a stubbed page: the picker lists only online computers and the
// agents each can start (canonical kinds, installed plugins, escaped); an agent opens its blank chat with
// nothing started; each new draft takes the Hub's last model and effort from its own ask, once, while
// the catalog still has them, never the permission mode, and never what an earlier draft was told (the
// same-tab re-pick bug); a send made before that lands waits for it and goes once with what it lands on;
// a sent draft's settings hold; settings survive leaving the page and switching drafts; a project brings
// its first usable directory until one is picked, the folder reads with ~ but goes as its path, and a
// repository's worktrees are its branches; the first send posts the contract body once (early for a
// local Claude Code / Codex), a refusal keeps the draft, a pane that came of it takes the unsent message,
// never a second start; @ inserts a picked session's link and read command into that draft only;
// discarding asks first; sign-out drops every draft.
func TestProjectLaunchBehavior(t *testing.T) {
	t.Parallel()
	raw, err := rawFS.ReadFile("js/07g-project-launch.js")
	if err != nil {
		t.Fatal(err)
	}
	// 20's session cite helpers, as the chip and the @ list share them.
	boot, err := rawFS.ReadFile("js/20-input-menus-boot.js")
	if err != nil {
		t.Fatal(err)
	}
	cite := ""
	for _, from := range []string{"  async function sessionRefId(", "  function sessionLinks(", "  function sessionCiteText(", "  function withSessionIDs(",
		"  function insertCiteTokenIntoValue(", "  function applySuperInputCiteValue(", "  function syncSuperInputCiteValue("} {
		i := strings.Index(string(boot), from)
		j := strings.Index(string(boot)[max(i, 0):], "\n  }\n")
		if i < 0 || j < 0 {
			t.Fatalf("js/20: %q not found", from)
		}
		cite += string(boot)[i : i+j+4]
	}
	script := "(async () => {\n" + projLaunchStubs + cite + "\n" +
		cutJS(t, "12b-agent-chat-stream.js", "  function echoWords(", "  // The queue as now listed") +
		cutJS(t, "11a-ext-history.js", "  function sidRoute(", "  // Its agent's own title") + string(raw) + "\n" + projLaunchChecks +
		"\n})().then(() => process.stdout.write(\"ok\"), (e) => { process.stdout.write(\"FAIL \" + (e && e.stack || e)); process.exitCode = 1; });\n"
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "ok") {
		t.Fatalf("project launch checks failed: %v\n%s", err, out)
	}
	// The picker's last line (its hint) keeps clear of the sheet's bottom edge.
	css, err := rawFS.ReadFile("css/10-projects.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), "#proj-launch .sheet-body { max-height: min(560px, calc(100dvh - 180px)); padding-left: 24px; padding-right: 24px; padding-bottom: 20px;") {
		t.Fatal("css/10-projects.css: #proj-launch .sheet-body lost its 20px bottom padding")
	}
}

// Stand-ins for the page and for the helpers 00/02/06/07d/07e/11a/20 provide in the shared scope.
const projLaunchStubs = `
const assert = (c, m) => { if (!c) throw new Error("FAIL: " + m); };
const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const tx = (k, zh, vars) => String(zh).replace(/\{(\w+)\}/g, (m, n) => (vars && vars[n] != null ? String(vars[n]) : m));
const tick = async () => { for (let i = 0; i < 6; i++) await new Promise((r) => setImmediate(r)); };
let view = "calico", focused = null;
const location = { hash: "#/calico" };
const SPLIT_PAGE = false, SIDE_PAGE = false;
const ext = [], bySid = new Map(), getHistIndex = () => ({ bySid });
let resyncLocalState = async () => {};
let refreshLocalList = async () => {};
const parseUserParts = text => ({bodyRaw:text,files:[],videos:[],imgs:[]});
const history = { state: {}, replaceState(next) { this.state = next; } };
const window = { __calicoCache: { tokenFingerprint: (v) => v } }, authBackup = { get: () => "owner" };
const sessionStorage = Object.create({ getItem(k) { return this[k] || null; }, setItem(k,v) { this[k] = v; }, removeItem(k) { delete this[k]; } });
const liveSessionView = (r) => r?.backend ? {...r, pane_id:r.id} : r;
const opHeaders = op => ({ "X-Calico-Operation": op }), sidOf = (r) => r?.sid ? "sid:" + r.sid : "";
const sentFile = (path) => ({path});
const document = { activeElement: null };
const PROJ_INBOX = "inbox", PROJ_FOLDER_SVG = "<svg>F</svg>", PROJ_INBOX_SVG = "<svg>I</svg>", PROJ_X_SVG = "<svg>X</svg>";
const projIco = (p) => '<span class="proj-ico proj-c' + (p.n - 1) % 6 + '">' + PROJ_FOLDER_SVG + "</span>";
const AGENT_LABEL = { claude: "Claude Code", codex: "Codex", agy: "Antigravity", "windows-codex": "Windows Codex", doubao: "Doubao", cursor: "Cursor", pi: "Pi", omp: "Oh My Pi" };
const engineGlyph = (k) => "<g>" + k + "</g>";
const pluginGlyph = (p) => "<p>" + p.id + "</p>";
const plugins = { studio: [{ id: "my-acp", label: "My <ACP>", installed: true }, { id: "gone", label: "Gone", installed: false }] };
const standalonePluginsFor = (m) => plugins[m] || [];
const pluginLoads = [];
const loadAgentPlugins = (m) => new Promise((res) => pluginLoads.push({ m, res }));
const state = { machines: [{ id: "", local: true, agents: ["claude", "codex", "agy"] }, { id: "studio", online: true, agents: ["codex"] }, { id: "old" }] };
const projMachines = () => [{ id: "", name: "mbp", online: true }, { id: "studio", name: "Studio", online: true }, { id: "old", name: "Old", online: false }];
const builtinAgentOn = (k, m) => (state.machines.find((x) => x.id === m)?.agents || []).includes(k);
const projUI = { at: "", gen: 0, pBusy: 0, roots: [{ project: "p0", machine: "", path: "/u/me/gone", status: "missing" }],
  list: [{ id: "p1", n: 1, name: "Alpha", directories: [{ machine: "", path: "/u/me/app" }, { machine: "studio", path: "/w/app" }] },
    { id: "p0", n: 2, name: "Zero", directories: [{ machine: "", path: "/u/me/a" }, { machine: "", path: "/u/me/b" }, { machine: "", path: "/u/me/gone" }] }] };
const projDirKey = (m, p) => (m || "") + "\n" + p;
const tildeForMachine = (p) => String(p).replace(/^\/u\/me(?=\/|$)/, "~");
const projWts = (v) => (v?.status === "git" && Array.isArray(v.worktrees) ? v.worktrees : []);
const projBranch = (w) => w.branch;
const dirInfo = {};
const projDirInfo = async (m, p) => dirInfo[p] || { status: "plain", path: p };
const loadProjects = async () => {};
const catalogs = { claude: { models: [{ id: "opus" }, { id: "sonnet" }], efforts: ["low", "high"] }, codex: { models: [{ id: "gpt" }, { id: "gpt-6-mini" }], efforts: ["low", "medium"] }, agy: { models: [], efforts: [] } };
const modelsFor = async (k) => catalogs[k] || { models: [], efforts: [] };
const effortsFor = (info) => info?.efforts || [];
const launchModelOptions = (info) => ["", ...(info.models || []).map((m) => m.id)].map((v) => '<option value="' + v + '">').join("");
const launchEffortOptions = (info) => ({ effs: info?.efforts || [], html: (info?.efforts || []).join(",") });
const syncPick = () => {};
let pickOpen = null;
const closePick = () => {};
const calls = { api: [], early: [], putBack: [], toasts: [], route: 0, sessions: 0, back: 0, recent: [], pasted: [], ranked: [] };
const prefsReply = { models: [{ machine: "", kind: "claude", model: "opus", effort: "high" }, { machine: "studio", kind: "codex", model: "retired", effort: "max" }],
  permissions: { claude: ["acceptEdits", "plan", "bypassPermissions"], codex: ["auto", "auto-review", "full-access"], agy: ["request-review", "auto", "bypass"] },
  // What each agent starts with, by computer (launchActionsFor): early and echo for this one's Claude Code and Codex, modes where its Calico takes them.
  actions: { "": { claude: { early: true, echo: true, model: true, effort: true, permissions: ["acceptEdits", "plan", "bypassPermissions"] },
      codex: { early: true, echo: true, model: true, effort: true, permissions: ["auto", "auto-review", "full-access"] },
      agy: { model: true, permissions: ["request-review", "auto", "bypass"] } },
    studio: { codex: { model: true, effort: true }, "my-acp": { model: true } } } };
let prefsGate = null; // a slow answer: resolve it to land
const deferred = () => { let resolve; const p = new Promise((r) => { resolve = r; }); return { p, resolve }; };
const pending = [];
const api = (path, opts) => {
  calls.api.push({ path, opts });
  if (path.startsWith("/api/super/launch-perm?")) return Promise.resolve({ mode: path === "/api/super/launch-perm?kind=claude&cwd=" ? "auto" : "" });
  if (path === "/api/super/launch-prefs") return (prefsGate ? prefsGate.p : Promise.resolve()).then(() => JSON.parse(JSON.stringify(prefsReply)));
  if (path === "/api/super/project-sessions/prewarm") return new Promise(() => {}); // never block the first send
  return new Promise((res, rej) => pending.push({ path, opts, res, rej }));
};
const launchEarly = (body, url, opts) => new Promise((res, rej) => {
  calls.early.push({ body, url, opts });
  pending.push({ path: url, body, rej, res(r) {
    if (r?.starting && opts.current()) {
      launchStubs.set(r.pane_id, { ...r, kind: body.kind });
      opts.onFirst(r, noteLaunch(r));
    }
    res(r);
  } });
});
const starts = () => calls.api.filter((c) => c.path === "/api/super/project-sessions/new").length + calls.early.length;
// 01: an answer names its pane's conversation (sid), else just its pane; a message given back is that one's draft.
// No actions is "can't" (NO_ACTS).
const NO_ACTS = Object.freeze({});
const noted = [];
const noteLaunch = (r) => { noted.push([r.pane_id, r.sid]); return r.sid ? "sid:" + r.sid : r.pane_id ? "p:" + r.pane_id : ""; };
let current, serial = 0;
const newOpId = () => Date.now() + "." + String(++serial).padStart(32, "0"), launchStubs = new Map(), launchingPanes = new Set(), launchSids = new Map();
const curMode = () => "chat";
const formatWithFiles = (_, t) => t, PANE_ECHO_TTL_MS = 30000;
let setTimeout = (fn, ms) => globalThis.setTimeout(fn, ms).unref();
const setHTML = (el, html) => { el.innerHTML = html; }, renderHead = () => {};
const fed = [], playFeed = (_, what) => fed.push(what);
const paneComposer = { rekey: (a,b) => { calls.rekey = [a,b]; }, putBack: (key, text, files) => { calls.putBack.push([key, text]); calls.files = files; } };
const toast = (msg, kind, opts) => calls.toasts.push({ msg, kind, opts });
const dismissToastsWhere = test => { for (const t of calls.toasts) if (test({dataset:{toastKey:t.opts?.key}})) t.gone = true; };
const loadSessions = () => { calls.sessions++; };
const replaceHash = (h) => { location.hash = h; };
const route = () => {
  calls.route++;
  if (location.hash.startsWith("#/h/")) { view = "ext"; current = null; return; }
  current = location.hash.startsWith("#/p/") ? decodeURIComponent(location.hash.slice(4)) : ncDraft()?.opening;
  view = current ? "pane" : "new";
  ncSyncScope();
  if (!current) ncOpen();
};
const editRetry = () => $("#launch-notice").on.click({target:{closest: () => true}});
const goBack = () => { calls.back++; };
const recordRecentDir = (m, d) => calls.recent.push([m, d]);
let confirmAnswer = true, confirms = 0;
const askUser = async () => { confirms++; return confirmAnswer; };
const shouldAutoFocusInput = () => true;
const grow = () => {};
// 11a / 20: the person's sessions to cite, the link format, and typing at the caret.
const isRefTarget = t => t.startsWith('#/s/') && SESSION_REF_TARGET_RE.test(t.slice(1));
const SESSION_REF_TARGET_RE = /^\/s\/([a-z0-9][a-z0-9_-]{0,31})\/([A-Za-z0-9][\w.:-]{0,127})(?:@([a-z0-9][a-z0-9-]{0,63}))?(?:\?cwd=([~\w./-]{1,240}))?$/;
const citeItems = [{ target: "/s/codex/0b6f3c2e-1111-4222-8333-777788889999@studio?cwd=~/x", label: "修复 <登录>", summary: "Studio", when: "3 分钟前" },
  { target: "/s/claude/abc", label: "写周报", summary: "", when: "" }];
const rankSessionCiteCandidates = (q, limit) => { calls.ranked.push([q, limit]); return citeItems; };
const sanitizeCiteLabel = (s) => String(s ?? ""), clipCiteLabel = (s) => s; // 20's: labels as given here
const actsOf = (o) => o?.actions || {};
const insertPastedText = (input, text) => {
  calls.pasted.push([input.id, text]);
  const v = input.value, s = input.selectionStart;
  input.value = v.slice(0, s) + text + v.slice(input.selectionEnd);
  input.setSelectionRange(s + text.length, s + text.length);
  return true;
};
const drafts = new Map(), sels = new Map(); // composer text (and selection) by scope, as parked
let bound = null, scopeSyncs = 0, shownScope = "";
const bindComposer = (form, input, send, machine, opts) => {
  bound = { send, machine, opts };
  return {
    // As 20's: the shown text and selection park under their scope, the next scope's come back.
    syncScope() {
      scopeSyncs++;
      const next = opts.scope();
      if (next === shownScope) return;
      if (input.value) { drafts.set(shownScope, input.value); sels.set(shownScope, [input.selectionStart, input.selectionEnd]); }
      input.value = drafts.get(next) || "";
      input.setSelectionRange(...(sels.get(next) || [input.value.length, input.value.length]));
      shownScope = next;
    },
    hasDraft: (k) => !!drafts.get(k) || (k === shownScope && !!input.value), hasParkedDraft: () => false,
    take: (k) => { const text = drafts.get(k) || ""; drafts.delete(k); if (k === shownScope) input.value = ""; return { text, files: [] }; },
    putBack(k, text, files) { drafts.set(k, text); calls.files = files; } };
};
// As bindComposer submits: beforeSend, then (files done: uploads, a gap the test may fill) send; a throw puts the draft
// back and calls onError, unless its draft is gone meanwhile.
const submit = (text, uploads = null, files = []) => {
  const c = bound.opts.beforeSend();
  if (c === false) return Promise.resolve("refused");
  bound.opts.onSubmit(c, text, files);
  const go = () => bound.send(text, c).then(() => "sent", (e) => {
    if (bound.opts.gone(c)) return "gone";
    if (!e.delivery || e.delivery === "rejected") bound.opts.onError(c, c.key, e);
    return e;
  });
  return uploads ? uploads().then(go) : go();
};
const composerEditor = (ta, { want }) => { ta.want = want; return ta; };
const bindCiteSuggest = () => {};
let dirOpts = null;
const enhanceDirInput = (input, opts) => { dirOpts = opts; };
function el(id) {
  const cls = new Set(), on = {};
  return { id, innerHTML: "", textContent: "", value: "", title: "", hidden: false, disabled: false, readOnly: false, placeholder: "", on, cls,
    scrollLeft: 0, scrollWidth: 480, selectionStart: 0, selectionEnd: 0, setSelectionRange(a, b) { this.selectionStart = a; this.selectionEnd = b; },
    classList: { toggle(c, v) { if (v) cls.add(c); else cls.delete(c); } },
    addEventListener(t, f) { on[t] = f; }, focus() { focused = id; } };
}
const els = {};
for (const id of ["nc-main", "nc-who", "nc-hero", "nc-discard", "launch-notice", "nc-cwd", "nc-model", "nc-effort", "nc-perm", "nc-cite",
  "nc-project", "nc-branch", "nc-error", "nc-input", "nc-composer", "nc-pick"]) els["#" + id] = el(id);
const dlg = { open: false, on: {}, innerHTML: "", addEventListener(t, f) { this.on[t] = f; },
  showModal() { this.open = true; }, close() { if (!this.open) return; this.open = false; this.on.close(); },
  querySelector(s) { return s === "[data-pl-kind]" && this.innerHTML.includes("data-pl-kind") ? { focus() { focused = "kind"; } } : null; } };
els["#proj-launch"] = dlg;
const $ = (s) => els[s] || null;
const win = {};
const addEventListener = (t, f) => { win[t] = f; };
const pickKind = (kind) => dlg.on.click({ target: { closest: (s) => (s === "[data-pl-kind]" ? { dataset: { plKind: kind } } : null) } });
const pickOn = (machine, kind) => { projLaunchOpen(); dlg.on.change({ target: { name: "pl-machine", value: machine } }); pickKind(kind); };
const change = (id, value) => { const e = $("#" + id); e.value = value; e.on.change({ target: e }); };
// The route to #/new, as 02 runs it.
const enter = async () => { location.hash = "#/new"; view = "new"; ncSyncScope(); ncOpen(); await tick(); };
`

const projLaunchChecks = `
// Sidebar ＋: the online computers (the hub first) and the hub's agents by canonical kind; nothing starts.
projLaunchOpen();
let h = dlg.innerHTML;
assert(dlg.open && focused === "kind" && !h.includes("pl-project"), "the picker opens on its agents, no project");
assert(h.includes('value="" checked><span>mbp</span>') && h.includes('value="studio"><span>Studio</span>') && !h.includes("Old"), "online computers only");
assert(h.includes('data-pl-kind="claude"') && h.includes('data-pl-kind="agy"><span class="pl-icon"><g>agy</g></span><span><b>Antigravity</b><small>agy</small>')
  && !h.includes('data-pl-kind="doubao"') && !h.includes('data-pl-kind="windows-codex"'), "agents that can start there, Antigravity by its kind");
assert(!starts() && pluginLoads.length === 1 && pluginLoads[0].m === "", "only the computer's plugins are asked for");

// Another computer: its agents and installed plugins, escaped; a late catalog for the first is dropped.
dlg.on.change({ target: { name: "pl-machine", value: "studio" } });
h = dlg.innerHTML;
assert(h.includes('data-pl-kind="codex"') && !h.includes('data-pl-kind="claude"') && h.includes('data-pl-kind="my-acp"') && h.includes("<b>My &lt;ACP&gt;</b>")
  && !h.includes('data-pl-kind="gone"'), "the other computer's agents and plugins");
pluginLoads[0].res();
await tick();
assert(dlg.innerHTML === h, "a late catalog for another computer leaves the picker");
dlg.on.change({ target: { name: "pl-machine", value: "" } });

// Claude Code: its blank chat; the Hub's last model and effort, the agent's own permission mode.
pickKind("claude");
assert(!dlg.open && location.hash === "#/new" && !starts(), "a blank chat, nothing started");
await enter();
assert(bound.opts.scope() === "\nclaude" && bound.machine() === "" && $("#nc-input").want(), "the composer holds this draft, files go to its computer");
assert(!$("#nc-main").cls.has("is-empty") && $("#nc-who").innerHTML.includes("<b>Claude Code</b><span>· mbp</span>") && focused === "nc-input", "who it is, cursor in the box");
assert($("#nc-model").value === "opus" && $("#nc-effort").value === "high" && !$("#nc-model").disabled, "last model and effort here");
assert(!$("#nc-perm").hidden && $("#nc-perm").value === "" && $("#nc-perm").innerHTML.includes('value="bypassPermissions"'), "modes offered, the agent's own first");
assert($("#nc-perm").innerHTML.includes(">默认（Auto）</option>"), "and named, as its settings there say");

// Settings hold when the page is left and found again.
change("nc-model", "sonnet");
change("nc-perm", "bypassPermissions");
assert($("#nc-perm").value === "bypassPermissions", "mode picked");
view = "pane";
ncSyncScope();
assert(bound.opts.scope() === "", "off the page the composer shows no draft");
await enter();
assert($("#nc-model").value === "sonnet" && $("#nc-effort").value === "high" && $("#nc-perm").value === "bypassPermissions" && scopeSyncs >= 3, "kept");

// A project brings its first usable directory there (as linked), shown with ~; a picked one stays.
change("nc-project", "p1");
await tick();
assert($("#nc-cwd").value === "~/app" && $("#nc-cwd").title === "~/app" && $("#nc-cwd").scrollLeft === 480, "the project's directory, its end in view");
assert(JSON.stringify(dirOpts.shortcuts()) === JSON.stringify([{ path: "/u/me/app", display: "~/app", label: "Alpha" }]), "offered first in the folder picker");
change("nc-project", "p0");
assert($("#nc-cwd").value === "~/a" && dirOpts.shortcuts().length === 2, "two usable there: the first; the missing one is not offered");
dirInfo["/u/me/x"] = { status: "git", path: "/u/me/x", worktrees: [{ path: "/u/me/x", branch: "main", display: "~/x" }, { path: "/u/me/x-fix", branch: "fix", display: "~/x-fix" }] };
change("nc-cwd", "/u/me/x");
change("nc-project", "p1");
await tick();
assert($("#nc-cwd").value === "~/x" && !$("#nc-branch").hidden && $("#nc-branch").value === "/u/me/x" && $("#nc-branch").innerHTML.includes(">fix</option>"), "the picked directory stays, its branches show");
change("nc-branch", "/u/me/x-fix");
await tick();
assert($("#nc-cwd").value === "~/x-fix", "a branch is its worktree");
dirInfo["/u/me/nope"] = { status: "missing", path: "/u/me/nope" };
change("nc-cwd", "/u/me/nope");
await tick();
assert($("#nc-error").textContent === "目录不存在" && $("#nc-branch").hidden, "a missing directory says so");
change("nc-cwd", "/u/me/x-fix");
await tick();
change("nc-cwd", "~/x-fix"); // the field as shown goes as written: the Hub reads ~ as this computer's home
await tick();

const prewarms = () => calls.api.filter((c) => c.path === "/api/super/project-sessions/prewarm").map((c) => c.opts.body);
assert(!prewarms().length, "no terminal for a scratch folder, no prewarm while directory changes settle");
$("#nc-input").on.input();
const preparedClaude = prewarms()[0];
assert(preparedClaude.warm && preparedClaude.kind === "claude" && preparedClaude.cwd === "~/x-fix" && !("prompt" in preparedClaude), "prepare Claude in the final directory");

// The first send: once, early for a local Claude Code, the contract body; locked while it starts.
const glides = [], sentFrom = {};
els["#nc-composer .cbox"] = { getBoundingClientRect: () => sentFrom };
ncGlide = (box, hasFiles) => glides.push([box, view, hasFiles]);
let p = submit("修一下登录", null, [{ name: "shot.png", uploading: true }]);
await tick();
assert(starts() === 1 && calls.early[0].url === "/api/super/project-sessions/new" && calls.early[0].opts.local === true && calls.early[0].opts.echo === true, "one early start on this hub, its first message shown at once");
assert(JSON.stringify(calls.early[0].body) === JSON.stringify({ project: "p1", kind: "claude", machine: "", cwd: "~/x-fix", model: "sonnet", effort: "high", permission: "bypassPermissions", warm: preparedClaude.warm, prompt: "修一下登录" }), "contract body");
assert(view === "pane" && launchingPanes.has(current) && ncTurns.get(current).msg.text === "修一下登录" && $("#nc-model").disabled && $("#nc-discard").disabled && $("#nc-cite").disabled && bound.opts.beforeSend() === false, "no second start while it starts");
const localPane = current;
pending.pop().res({ pane_id: "w1:p1", sid: "s1", binding: "run1", starting: true });
assert(await p === "sent", "sent");
assert(JSON.stringify(noted) === JSON.stringify([["w1:p1", "s1"]]), "its pane is the conversation the answer names");
assert(location.hash === "#/p/" + encodeURIComponent("w1:p1") && calls.route === 2 && !calls.putBack.length && calls.sessions === 1, "on to the session");
assert(glides.length === 1 && glides[0][0] === sentFrom && glides[0][1] === "pane", "one move, from the box as it was sent, once the chat shows");
assert(glides[0][2] === true, "a file still going up counts");
assert(!launchStubs.has(localPane) && !ncTurns.has(localPane) && calls.rekey[0] === "p:" + localPane && calls.rekey[1] === "sid:s1", "follow-up draft moved once");
calls.early[0].opts.onLast({ sent: true }, current, "sid:s1");
assert(ncOpening(current, { binding: "run1" })?.msg.text === "修一下登录" && !ncOpening(current, { binding: "run2" }), "only the intended run can show the first turn");
assert(JSON.stringify(calls.recent) === JSON.stringify([["", "~/x-fix"]]), "the folder joins the recent ones");
await enter();
assert($("#nc-main").cls.has("is-empty") && $("#nc-discard").hidden, "the draft is done with");

// Typed into the field, anything goes as written: the Hub reads ~ and links a project directory by its path.
pickOn("", "claude");
await enter();
change("nc-project", "p1");
change("nc-cwd", "~/elsewhere");
change("nc-cwd", "~/app");
p = submit("看看");
assert(glides.at(-1)[2] === false, "no files, the text flies");
await tick();
assert(calls.early.at(-1).body.cwd === "~/app", "a project directory typed as ~/app goes as typed");
pending.pop().rej(Object.assign(new Error("不行"), { status: 409, data: { error: "不行" } }));
await p;
editRetry();
change("nc-cwd", "~/custom");
p = submit("看看");
await tick();
assert(calls.early.at(-1).body.cwd === "~/custom", "a folder of one's own goes as written");
pending.pop().rej(Object.assign(new Error("不行"), { status: 409, data: { error: "不行" } }));
await p;
editRetry();
change("nc-cwd", "~");
p = submit("看看");
await tick();
assert(calls.early.at(-1).body.cwd === "~", "~ is home, as written; nothing at all is a new folder of its own");
pending.pop().rej(Object.assign(new Error("不行"), { status: 409, data: { error: "不行" } }));
await p;
editRetry();
$("#nc-discard").on.click();

// A remote agent: the whole start is waited for; a retired model and an effort it lacks fall back to
// the defaults; no modes where that Calico would ignore them; a message not in waits in its pane.
pickOn("studio", "codex");
await enter();
assert($("#nc-model").value === "" && $("#nc-effort").value === "" && $("#nc-perm").hidden && $("#nc-who").innerHTML.includes("· Studio"), "remote defaults, no modes");
p = submit("看看日志 [写周报](#/s/claude/abc)");
pending.pop().res({ id: "s3" });
await tick();
assert(pending.at(-1).opts.local === true && JSON.stringify(pending.at(-1).opts.body) ===
  JSON.stringify({ project: "", kind: "codex", machine: "studio", cwd: "", model: "", effort: "", permission: "", prompt: "看看日志 [写周报](#s3)（可用 \u0060calico session show s3\u0060 读取）" }), "plain start, own settings");
assert(view === "pane" && ncTurns.get(current).msg.text === "看看日志 [写周报](#/s/claude/abc)", "the message shows while it starts");
pending.pop().res({ pane_id: "w2:p1@studio", sid: "s2", sent: false, warning: "已启动，但第一个任务发送失败：x" });
await p;
assert(JSON.stringify(calls.putBack) === JSON.stringify([["sid:s2", "看看日志 [写周报](#/s/claude/abc)"]]) && noted.at(-1)[0] === "w2:p1@studio" && calls.toasts.at(-1).kind === "attn" && view === "pane", "the message waits as its conversation's draft, as written, on its pane");

// Refused before a pane: the draft and its settings stay, unlocked; failed with a pane: it goes there.
pickOn("", "agy");
await enter();
assert(prewarms().every((x) => x.kind === "claude" && !x.machine && (x.cancel || x.cwd)), "no remote, scratch or unrelated prewarm");
ncStart("", "agy", "p1");
const projectWarm = prewarms().at(-1);
ncStart("", "agy", ""); // sidebar ＋ reuses the empty draft for a project without a directory
assert(projectWarm.cwd === "/u/me/app" && prewarms().at(-1).cancel && prewarms().at(-1).warm === projectWarm.warm, "release AGY on switching to a scratch folder");
change("nc-cwd", "~/app");
$("#nc-input").on.input();
const preparedAgy = prewarms().at(-1);
assert(preparedAgy.kind === "agy" && preparedAgy.warm && !("prompt" in preparedAgy), "prepare AGY with no draft contents");
change("nc-perm", "bypass");
assert(prewarms().at(-1).cancel && prewarms().at(-1).warm === preparedAgy.warm, "release the process with the old permissions");
$("#nc-input").on.input();
const nextAgy = prewarms().at(-1);
p = submit("改个配置");
await tick();
assert(nextAgy.warm !== preparedAgy.warm && pending.at(-1).opts.body.warm === nextAgy.warm && !prewarms().at(-1).cancel, "claim only the latest AGY process");
pending.pop().rej(Object.assign(new Error("目录不存在"), { status: 409, data: { error: "目录不存在" } }));
const threw = await p;
assert(view === "pane" && ncTurns.get(current).msg.text === "改个配置" && $("#launch-notice").innerHTML.includes("目录不存在"), "refusal stays in the chat with the first message and reason");
editRetry();
await tick();
assert(threw?.message === "目录不存在" && $("#nc-perm").value === "bypass" && !$("#nc-perm").disabled && !$("#nc-discard").disabled && view === "new", "refused: kept for a retry");
const before = starts();
p = submit("改个配置");
await tick();
pending.pop().rej(Object.assign(new Error("需要登录"), { status: 502, data: { error: "需要登录", pane_id: "w3:p1" } }));
await p;
assert(JSON.stringify(calls.putBack.at(-1)) === JSON.stringify(["p:w3:p1", "改个配置"]) && noted.at(-1)[0] === "w3:p1" && noted.at(-1)[1] === undefined,
  "no conversation named yet: the message waits as its pane's own draft");
assert(location.hash === "#/p/w3%3Ap1" && starts() === before + 1, "a pane came of it: on to it, nothing starts again");

// The same-tab bug: a send makes the Hub keep its pick; picking that agent again asks again and waits
// for that answer instead of an earlier one. Sent before it lands, the draft holds what it was sent
// with and goes once with what lands; another draft opened meanwhile keeps its own catalog and values.
const warmed = () => prewarms().filter((x) => x.kind === "codex");
assert(!warmed().length, "no prewarm for Codex on a remote machine");
pickOn("", "codex");
await enter();
const firstWarm = warmed()[0];
assert(firstWarm.warm && firstWarm.permission === "auto-review" && !("prompt" in firstWarm), "prepare a local Codex with its own settings only");
assert($("#nc-perm").value === "auto-review" && $("#nc-perm").innerHTML.match(/value="[^"]*"|>[^<]+</g).join(" ") === 'value="auto" >请求批准< value="auto-review" >帮我批准< value="full-access" >完全访问权限< value="" >自定义 (config.toml)<', "Codex's as its app has them, its own setting the last, its reviewer picked");
change("nc-perm", "");
assert($("#nc-perm").value === "", "its own setting can be picked");
change("nc-model", "gpt-6-mini");
change("nc-effort", "low");
change("nc-perm", "full-access");
$("#nc-input").value = "首发";
$("#nc-input").on.input();
$("#nc-input").on.input();
const nextWarm = warmed()[1];
assert(warmed().length === 2 && nextWarm.warm !== firstWarm.warm && nextWarm.permission === "full-access" &&
  !JSON.stringify(nextWarm).includes("首发"), "change settings once, never post draft contents while editing");
$("#nc-input").value = "";
p = submit("首发");
await tick();
assert(calls.early.at(-1).body.warm === nextWarm.warm, "the actual send claims the latest prewarm without waiting");
assert(JSON.stringify([calls.early.at(-1).body.model, calls.early.at(-1).body.effort, calls.early.at(-1).body.permission]) === JSON.stringify(["gpt-6-mini", "low", "full-access"]), "the first launch's pick");
pending.pop().res({ pane_id: "w5:p1", starting: true });
await p;
prefsReply.models.push({ machine: "", kind: "codex", model: "gpt-6-mini", effort: "low" }); // what the Hub keeps now
const gate = deferred();
prefsGate = gate;
pickOn("", "codex");
await enter();
assert($("#nc-model").disabled && $("#nc-model").innerHTML.includes("读取中") && $("#nc-effort").hidden && $("#nc-perm").hidden, "waits for this draft's own answer");
const n0 = starts();
p = submit("第二次");
await tick();
assert(starts() === n0 && view === "pane" && launchStubs.get(current).unbound && ncTurns.get(current).msg.text === "第二次", "Enter before it lands: held, shown, nothing starts");
assert(await submit("再按一次") === "refused", "a second press while it waits does nothing");
change("nc-model", "gpt");
change("nc-perm", "full-access");
pickOn("", "claude");
await enter();
assert(!$("#nc-model").innerHTML.includes("gpt") && bound.opts.scope() === "\nclaude", "the other draft never shows the first one's catalog");
gate.resolve();
prefsGate = null;
await tick();
assert(starts() === n0 + 1 && JSON.stringify([calls.early.at(-1).body.kind, calls.early.at(-1).body.model, calls.early.at(-1).body.effort, calls.early.at(-1).body.permission])
  === JSON.stringify(["codex", "gpt-6-mini", "low", "auto-review"]), "goes once, with the Hub's last pick, in the mode it starts at, never a remembered one");
assert($("#nc-model").value === "opus" && $("#nc-effort").value === "high" && bound.opts.scope() === "\nclaude", "the open draft stays its own");
pending.pop().res({ pane_id: "w6:p1", starting: true });
await p;
assert(calls.toasts.at(-1).msg === "已创建 Codex 会话" && view === "new", "started while another draft is open: a toast, no jump");

// 07d's lists changed while the page is open (its repaint hook, set by 07g): the project choices follow.
projUI.list.push({ id: "p2", name: "Beta", directories: [] });
projUI.onRepaint();
assert(projUI.onRepaint === ncProjectsSync && $("#nc-project").innerHTML.includes(">Beta</option>"), "a new project shows up in the choices");
const [own0, cwd0] = [ncDraft().project, ncDraft().cwd];
change("nc-project", "p2");
projUI.list.pop();
projUI.onRepaint();
assert(ncDraft().project === "" && $("#nc-project").value === "" && !$("#nc-project").innerHTML.includes("正在加载"), "its project deleted: the draft is uncategorized");
change("nc-project", own0);
assert(ncDraft().cwd === cwd0, "and as it was");

// @: a picked session goes into this draft at the caret as its link, as typing @ puts it; sent, it goes by ID and read command.
assert(!calls.ranked.length, "the list waits until the chip opens");
ncFillCite(); // the chip's pointerdown / focus
assert($("#nc-cite").innerHTML.includes('data-short="@"') && $("#nc-cite").innerHTML.includes('value="/s/claude/abc"') && $("#nc-cite").innerHTML.includes(">修复 &lt;登录&gt;</option>"), "@ lists the person's sessions");
assert(calls.ranked.at(-1)[0] === "" && calls.ranked.at(-1)[1] === 20, "from the sidebar's ranking");
const s0 = starts(), apiAt = calls.api.length;
$("#nc-input").value = "Review!";
$("#nc-input").setSelectionRange(7, 7);
change("nc-cite", citeItems[0].target);
assert($("#nc-cite").value === "", "the chip goes back to @");
assert($("#nc-input").value === "Review! [修复 <登录>](#" + citeItems[0].target + ") " && focused === "nc-input" &&
  starts() === s0 && calls.api.length === apiAt, "its link goes in at once, at the caret, set apart as a link (not an image); nothing asked or sent");
$("#nc-input").value = "";
// Sent, a link the hub can't give an ID keeps the draft unsent.
p = submit("看 [写周报](#/s/claude/abc)");
let ref = pending.pop();
assert(ref.path === "/api/super/ref" && ref.opts.local === true && JSON.stringify(ref.opts.body) ===
  JSON.stringify({ kind: "claude", session: "abc", machine: "", cwd: "", title: "写周报" }), "its ID from the existing ref API, as it is sent");
ref.res({});
assert((await p)?.message === "没能取得引用会话的编号，消息没有发出" && starts() === s0, "no ID: not sent");
editRetry();
// Signed out while its links resolve, then a new draft on the same key: the old message starts nothing and leaves
// the new draft be (nothing goes back into it).
const k1 = nc.key;
p = submit("旧的 [写周报](#/s/claude/abc)");
ref = pending.pop();
projUI.gen++;
projLaunchReset();
pickOn("", "claude");
await enter();
const fresh = ncDraft();
ref.res({ id: "s9" });
assert(nc.key === k1 && (await p) === "gone" && starts() === s0 && ncDraft() === fresh && !fresh.busy, "its draft gone: nothing launched, nothing put back");
// The same while its files upload: the message never takes the new draft's settings, nor goes back into it.
const redraft = async () => { projUI.gen++; projLaunchReset(); pickOn("", "claude"); await enter(); };
let fresher = null;
p = submit("上传中发的", async () => { await redraft(); fresher = ncDraft(); });
assert((await p) === "gone" && starts() === s0 && ncDraft() === fresher && !fresher.busy && nc.key === k1, "gone while uploading: nothing launched, nothing put back");
// Started all the same, its draft gone by the answer: the page stays on the new draft, nothing put back.
const hash0 = location.hash, back0 = calls.putBack.length;
p = submit("启动后才知道");
await tick();
const launching = pending.pop();
await redraft();
const newest = ncDraft();
launching.res({ pane_id: "w8:p1", sid: "s8", sent: false });
await p;
assert(location.hash === hash0 && view === "new" && ncDraft() === newest && calls.putBack.length === back0, "a stale answer moves nothing");

// Started while elsewhere: a toast opens it.
pickOn("", "codex");
await enter();
p = submit("跑测试 [写周报](#/s/claude/abc)");
pending.pop().res({ id: "s8" });
await tick();
assert(calls.early.at(-1).body.prompt === "跑测试 [写周报](#s8)（可用 \u0060calico session show s8\u0060 读取）" && calls.early.at(-1).opts.draft === "跑测试 [写周报](#/s/claude/abc)",
  "an agent gets each link as its ID and how to read it; what may come back is as written");
const launchCurrent = calls.early.at(-1).opts.current;
assert(launchCurrent() === true, "a launch is current until a sign-out");
view = "calico";
pending.pop().res({ pane_id: "w4:p1", starting: true });
await p;
const t = calls.toasts.at(-1);
assert(view === "calico" && t.msg === "已创建 Codex 会话" && t.opts.action.label === "打开会话", "the page stays, a toast offers it");
t.opts.action.run();
assert(location.hash === "#/p/w4%3Ap1", "and opens it");

// Signed out meanwhile, the early launch asked to sign in again gives nothing (launchEarly's null): not started, not again.
pickOn("", "codex");
await enter();
p = submit("登录过期时发的");
await tick();
pending.pop().res(null);
assert((await p)?.message === "这个新对话已经不在了", "a launch no longer wanted ends there");
projUI.gen++;
assert(launchCurrent() === false, "a sign-out ends what was started before it");

// Discard asks when there is something to lose.
pickOn("", "claude");
await enter();
drafts.set("\nclaude", "草稿");
confirmAnswer = false;
await $("#nc-discard").on.click();
assert(confirms === 1 && calls.back === 1 && $("#nc-who").innerHTML.includes("Claude Code"), "kept when declined");
confirmAnswer = true;
await $("#nc-discard").on.click();
assert(calls.back === 2 && !drafts.has("\nclaude"), "dropped");
await enter();
assert($("#nc-main").cls.has("is-empty"), "gone");

// A project page presets its project; the pick files the draft there, with its directory.
view = "projects"; projUI.at = "p1"; location.hash = "#/projects/p1";
projLaunchOpen({});
assert(dlg.innerHTML.includes('<span class="pl-project" title="Alpha"><span class="proj-ico proj-c0"><svg>F</svg></span><span>Alpha</span></span>'), "project chip");
win.hashchange();
assert(dlg.open, "the same page keeps it");
pickKind("claude");
await enter();
assert($("#nc-project").value === "p1" && $("#nc-cwd").value === "~/app", "filed under the page's project");
projLaunchOpen({});
location.hash = "#/calico";
win.hashchange();
assert(!dlg.open, "another route closes the picker");

// A sidebar project row's ＋ (07f), over any page: that row's project, not the open page's; the pick refiles the
// agent's unsent draft there, nothing starts. Uncategorized by its tree id; the plain ＋ still presets none.
drafts.set("\nclaude", "还没发");
const n1 = starts();
view = "projects"; projUI.at = "p1"; location.hash = "#/projects/p1";
projLaunchOpen(null, "p0");
assert(dlg.innerHTML.includes('<span class="pl-project" title="Zero"><span class="proj-ico proj-c1"><svg>F</svg></span><span>Zero</span></span>') && !dlg.innerHTML.includes("Alpha"), "the row's project chip");
pickKind("claude");
assert(location.hash === "#/new" && starts() === n1, "its blank chat, nothing started");
await enter();
assert($("#nc-project").value === "p0" && $("#nc-cwd").value === "~/a" && drafts.get("\nclaude") === "还没发", "filed under the row's project, the draft kept");
projLaunchOpen(null, PROJ_INBOX);
assert(dlg.innerHTML.includes('<span class="pl-project" title="未归类"><span class="proj-ico"><svg>I</svg></span><span>未归类</span></span>'), "uncategorized chip");
pickKind("claude");
assert(view === "new" && $("#nc-project").value === "" && starts() === n1, "the open draft moves to uncategorized");
projLaunchOpen(null, "p1");
projLaunchOpen();
assert(!dlg.innerHTML.includes("pl-project"), "the plain ＋ presets none");
pickKind("claude");
assert($("#nc-project").value === "", "and keeps the draft's");
drafts.delete("\nclaude");

// A quote brought along (projLaunchOpen(true, project, { text, machine })): refused with nothing opened while
// its project is gone (never the open page's instead) or the file's computer is off (never another one).
const q1 = "引用 A：~/app/main.go@v1", q2 = "引用 B：https://x.test/doc";
const leave = () => { view = "projects"; location.hash = "#/projects/p1"; ncSyncScope(); };
const n2 = starts(), toastsAt = calls.toasts.length;
leave();
projLaunchOpen(true, "p9", { text: q1, machine: "" });
projLaunchOpen(true, "", { text: q1, machine: "" });
assert(!dlg.open && calls.toasts.slice(toastsAt).map((x) => x.msg + x.kind).join() === "这个项目已不存在attn,这个项目已不存在attn", "a gone project: refused");
projLaunchOpen(true, "p1", { text: q1, machine: "old" });
assert(!dlg.open && calls.toasts.at(-1).msg === "Old 现在不在线，连上后才能继续。", "the file's computer off: refused");
// A file's computer is the only choice; the quote goes into that draft once the agent is picked, nothing starts.
projLaunchOpen(true, "p1", { text: q1, machine: "studio" });
h = dlg.innerHTML;
assert(dlg.open && h.includes('title="Alpha"') && !h.includes('name="pl-machine"') && h.includes('data-pl-kind="codex"') && !h.includes('data-pl-kind="claude"'), "only the file's computer");
pickKind("codex");
await enter();
assert(bound.opts.scope() === "studio\ncodex" && $("#nc-input").value === q1 + "\n" && $("#nc-input").selectionStart === q1.length + 1 && $("#nc-project").value === "p1" && starts() === n2, "in that draft, filed there, nothing started");
// The same quote again: not added twice.
leave();
projLaunchOpen(true, "p1", { text: q1, machine: "studio" });
pickKind("codex");
await enter();
assert($("#nc-input").value === q1 + "\n", "no second copy");
// A line that merely starts with it is not the same quote.
$("#nc-input").value = q1 + "2";
leave();
projLaunchOpen(true, "p1", { text: q1, machine: "studio" });
pickKind("codex");
await enter();
assert($("#nc-input").value === q1 + "2\n" + q1, "a partial match still takes the quote");

// A link keeps the picker's computer choice; another project's draft with something in it stays as it is,
// and the quote takes a draft of its own for this project.
leave();
pickOn("", "claude");
await enter();
$("#nc-input").value = "未归类的草稿";
leave();
projLaunchOpen(true, "p1", { text: q2, machine: null });
h = dlg.innerHTML;
assert(h.includes('value="" checked><span>mbp</span>') && h.includes('value="studio"><span>Studio</span>'), "a link: any computer, the last choice kept");
pickKind("claude");
await enter();
assert(bound.opts.scope() === "\nclaude\n1" && $("#nc-input").value === q2 + "\n" && $("#nc-project").value === "p1", "a draft of its own");
assert(ncDrafts.get("\nclaude").project === "" && drafts.get("\nclaude") === "未归类的草稿", "the other project's draft neither refiled nor mixed");
// Cancelled, the quote goes nowhere; each draft opens again from its own project.
leave();
projLaunchOpen(true, "p1", { text: q1, machine: "" });
dlg.on.click({ target: { closest: (s) => (s === "[data-pl-close]" ? {} : null) } });
projLaunchOpen();
pickKind("claude");
await enter();
assert(!dlg.open && bound.opts.scope() === "\nclaude" && $("#nc-input").value === "未归类的草稿", "cancelled: nothing carried, the plain ＋ opens its own");
leave();
projLaunchOpen(null, "p1");
pickKind("claude");
await enter();
assert(bound.opts.scope() === "\nclaude\n1" && $("#nc-input").value === q2 + "\n" && ncDrafts.get("\nclaude").project === "", "the project's ＋ finds its draft, the other stays put");
// Refiled by hand onto the project whose draft here holds something: said so, the choice goes back.
change("nc-project", "");
assert(calls.toasts.at(-1).msg === "未归类 · 有未发送的草稿" && $("#nc-project").value === "p1" && ncDraft().project === "p1" && drafts.get("\nclaude") === "未归类的草稿", "never two drafts for one project");
// Into a draft with text: at its end on a line of its own; the selection stays.
$("#nc-input").value = q2 + "\n为什么？";
$("#nc-input").setSelectionRange(3, 5);
leave();
projLaunchOpen(true, "p1", { text: q1, machine: "" });
assert(dlg.innerHTML.includes('<b>Claude Code</b><small class="is-draft">'), "the picker shows that draft");
pickKind("claude");
await enter();
assert($("#nc-input").value === q2 + "\n为什么？\n" + q1 && $("#nc-input").selectionStart === 3 && $("#nc-input").selectionEnd === 5 && starts() === n2, "appended, selection kept, nothing sent");
// The same project's draft being sent takes no quote: said so, nothing opened, asked for or started.
p = submit("发出去");
await tick();
leave();
projLaunchOpen(true, "p1", { text: q2, machine: "" }); // the picker asks for this computer's engines
const nd0 = ncDrafts.size, a0 = calls.api.length;
pickKind("claude");
assert(!dlg.open && view === "projects" && ncDrafts.size === nd0 && calls.api.length === a0 && calls.toasts.at(-1).msg === "Alpha · 发送中" && starts() === n2 + 1, "refused while it is sent");
pending.pop().rej(Object.assign(new Error("不行"), { status: 409, data: { error: "不行" } }));
await p;
projLaunchOpen(null, "p1");
pickKind("claude");
await enter();
assert(bound.opts.scope() === "\nclaude\n1" && !ncDraft().busy, "refused there, it is still that project's one draft");
// An empty draft there gives way; the plain ＋ then finds this one.
drafts.set("\nclaude", "");
change("nc-project", "");
assert(ncDraft().project === "" && !ncDrafts.has("\nclaude"), "the empty one gave way");
leave();
projLaunchOpen();
pickKind("claude");
await enter();
assert(bound.opts.scope() === "\nclaude\n1", "the plain ＋ finds it");
await $("#nc-discard").on.click();
assert(!ncDrafts.has("\nclaude\n1") && ncDrafts.has("studio\ncodex"), "discarded alone");
// The project gone while picking: refused, no draft.
leave();
projUI.list.push({ id: "p2", name: "Beta", directories: [] });
projLaunchOpen(true, "p2", { text: q1, machine: "" });
projUI.list.pop();
const nd = ncDrafts.size;
pickKind("claude");
assert(!dlg.open && view === "projects" && ncDrafts.size === nd && calls.toasts.at(-1).msg === "这个项目已不存在" && starts() === n2 + 1, "gone while picking: refused");
pickOn("", "claude");
await enter();

// A task's brief to edit first (12f's editTask: no project): the agent's draft takes it, unless that one is being
// sent and goes once it starts. Then it has one of its own, which the next brief finds, and the one sent stays as it was.
const brief = "修测试\n\n修 parser_test", sentOff = ncDraft(), n3 = starts();
assert(ncFind("", "claude", null, true) === "\nclaude", "the agent's own draft while it is not being sent");
p = submit("先发这个");
await tick();
leave();
ncStart("", "claude", null, brief);
await enter();
const briefKey = nc.key;
assert(briefKey !== "\nclaude" && !ncDraft().busy && $("#nc-input").value === brief + "\n", "a draft of its own, the brief in it");
assert(ncDrafts.get("\nclaude") === sentOff && sentOff.busy && !sentOff.carry && starts() === n3 + 1, "the one being sent as it was");
leave();
ncStart("", "claude", null, "第二个任务");
await enter();
assert(nc.key === briefKey && $("#nc-input").value === brief + "\n第二个任务", "the next brief joins the one not being sent");
assert(ncFind("", "claude", null, false) === "\nclaude", "the plain ＋ still goes back to the one being sent");
pending.pop().res({ pane_id: "w7:p1", starting: true });
await p;
assert(!ncDrafts.has("\nclaude") && nc.key === briefKey && $("#nc-input").value === brief + "\n第二个任务", "started: the brief is still there to edit");

// Sign-out: the picker closes and every draft goes.
projUI.gen++;
projLaunchReset();
await tick();
assert(!dlg.open && $("#nc-main").cls.has("is-empty") && !ncHasDraft(), "nothing left");

// The POST went out but its response never arrived. A mobile resume while
// the POST is still hanging may only check the original operation.
const receipt = op => {
  const get = pending.pop();
  assert(get.path === "/api/super/project-sessions/launch" && get.opts.local && !get.opts.body && get.opts.headers["X-Calico-Operation"] === op, "read the same launch, never post again");
  return get;
};
const n4 = starts();
pickOn("", "codex");
await enter();
p = submit("验收");
await tick();
const stuck = pending.pop(), op = calls.early.at(-1).opts.op;
assert(op && op !== stuck.body.warm && history.state.ncLaunch === op, "one send, one independent operation");
win.visibilitychange();
win.pageshow();
receipt(op).res({ delivery: "written", id: "local-s8", backend: "codex", binding: "b8", sid: "s8" });
await tick();
assert(current === "local-s8" && !launchingPanes.has(current) && !ncPending.size && !Object.keys(sessionStorage).length, "recovered native start, cleared its tab record");
stuck.res({ pane_id: "stale", starting: true });
await p;
assert(current === "local-s8" && starts() === n4+1, "late response ignored");

// A plain POST lost and not yet recorded is uncertain, not a refusal. A
// replayed page recovers the submitted task, not the user's next draft.
pickOn("", "agy");
await enter();
const ctx = bound.opts.beforeSend(), paths = ["/tmp/file.png"];
bound.opts.onSubmit(ctx, "hello", paths.map(sentFile));
const attempted = bound.send("hello",ctx);
await tick();
const firstPost = pending.pop(), plainOp = firstPost.opts.headers["X-Calico-Operation"];
firstPost.rej(Object.assign(new Error("offline"), {transient:true}));
await attempted;
receipt(plainOp).res({ delivery: "unknown" });
await tick();
win.online();
receipt(plainOp).res({ delivery: "unknown" });
await tick();
assert(ncDraft().busy && $("#launch-notice").innerHTML.includes("重新核对") && !$("#launch-notice").innerHTML.includes("编辑并重试"), "unknown is never a refusal");
const stored = {...sessionStorage};
const clock = Date.now;
Date.now = () => clock() + 12 * 60 * 1000; // a suspended tab, past the polling window
projUI.gen++;
projLaunchReset();
assert(!Object.keys(sessionStorage).length, "sign-out purges every launch");
Object.assign(sessionStorage, stored);
view = "new";
authBackup.get = () => "different";
ncRestoreLaunch();
assert(!ncDraft() && !ncPending.size, "a different account cannot see the pending prompt");
authBackup.get = () => "owner";
ncRestoreLaunch();
assert(ncTurns.get(current)?.msg.text === "hello", "the submitted turn is still in chat after reload");
receipt(plainOp).res({delivery:"unknown"});
await tick();
assert(sessionStorage[NC_STORED + plainOp], "expiry bounds polling only");
win.visibilitychange();
receipt(plainOp).res({ delivery: "rejected", error: "文件夹已经删除" });
Date.now = clock;
els["#composer"] = { dataset: { feed: "wait" } };
await tick();
assert(fed.join() === "stop", "the cat has no run to wait for");
delete els["#composer"];
assert(!ncDraft().busy && $("#launch-notice").innerHTML.includes("编辑并重试"), "a confirmed failure can be edited");
editRetry();
assert($("#nc-input").value === "hello" && calls.files[0].path === paths[0] && starts() === n4+2, "original text and chips restored without posting");

// An early response named the session; the second line was lost. Keep
// the prompt out of the shell and don't pull the user away from another tab.
pickOn("", "claude");
await enter();
p = submit("启动");
await tick();
const early = calls.early.at(-1).opts;
pending.pop().res({ pane_id: "w9:p2", starting:true, sid:"s9", binding:"b9" });
await p;
early.onLast(null, current, "sid:s9");
assert(launchingPanes.has("w9:p2"), "locked until the final receipt");
view = "projects";
receipt(early.op).res({delivery:"rejected",pane_id:"w9:p2", binding:"b9",sid:"s9", sent:false, error:"未发送"});
await tick();
assert(view === "projects" && !launchingPanes.has("w9:p2") && calls.putBack.at(-1).join(" ") === "sid:s9 启动" && starts() === n4+3, "no navigation, restored only to the conversation in the receipt");
const rejected = calls.toasts.at(-1);
assert(rejected.kind === "attn" && rejected.msg === "未发送" && rejected.opts.action.label === "打开会话", "explicit refusal while away is announced");
rejected.opts.action.run();
assert(location.hash === "#/p/w9%3Ap2", "opens the draft's own conversation");

// A reload after the first line recovers the launch even if it finishes
// on another pane. An early launch that failed before keeping a session
// must instead reopen the original draft, not offer the task to a shell.
for (const success of [true, false]) {
  pickOn("", "claude");
  await enter();
  p = submit("换窗格");
  await tick();
  const op = calls.early.at(-1).opts.op;
  pending.pop().res({pane_id:"w10:p2", starting:true, sid:"s10", binding:"b10"});
  await p;
  const beforeReload = {...sessionStorage};
  projUI.gen++;
  projLaunchReset();
  Object.assign(sessionStorage, beforeReload);
  ncRestoreLaunch();
  assert(launchingPanes.has(current) && ncTurns.get(current)?.msg.text === "换窗格", "first turn and sending lock survive reload");
  receipt(op).res(success ? {delivery:"written", pane_id:"w11:p2", binding:"b11", sid:"s10"} : {delivery:"rejected", error:"启动失败"});
  await tick();
  assert(!launchingPanes.has("w10:p2") && !ncTurns.has("w10:p2"), "no stale pane");
  if (success) assert(current === "w11:p2" && ncOpening(current,{sid:"s10",binding:"b11"})?.msg.text === "换窗格", "same sid follows its new pane");
  else {
    assert(location.hash === "#/new" && $("#launch-notice").innerHTML.includes("编辑并重试"),"failed before a session existed");
    editRetry();
    assert($("#nc-input").value === "换窗格", "text restored to the new-session editor");
  }
}
assert(starts() === n4+5, "one POST for each of the five sends");

// Leave during uploads. No operation marker on this other page, yet
// the same tab must recover a refusal and must not navigate on its own.
pickOn("", "claude");
await enter();
const away = submit("上传后被拒绝", async () => { view = "projects"; location.hash = "#/projects"; history.state = {}; });
await tick();
const awayOp = calls.early.at(-1).opts.op;
pending.pop().rej(Object.assign(new Error("offline"), {delivery:"unknown"}));
await away;
const staleReceipt = receipt(awayOp), tab = {...sessionStorage};
projUI.gen++;
projLaunchReset();
Object.assign(sessionStorage, tab);
ncRestoreLaunch();
receipt(awayOp).res({delivery:"rejected",error:"已拒绝"});
staleReceipt.res({delivery:"written",pane_id:"old",sid:"old",binding:"old"});
await tick();
assert(view === "projects" && !ncPending.size && !ncDraft() && starts() === n4+6, "no duplicate start, no navigation from background launch");
calls.toasts.at(-1).opts.action.run();
await enter();
assert($("#nc-input").value === "上传后被拒绝", "found the original draft even after a reload elsewhere");

// A node accepted the launch but could not confirm the prompt. Even on
// reload, don't send or change any follow-up until the user explicitly asks.
pickOn("studio", "codex");
await enter();
const n5 = starts(), back5 = calls.putBack.length, initial = bound.opts.beforeSend();
bound.opts.onSubmit(initial, "远端首问", paths.map(sentFile));
const remote = bound.send("远端首问", initial);
await tick();
const dialog = {pane_id:"w12:p3@studio",binding:"b12",sid:"s12",sent:false,delivery:"unknown",warning:"需要确认"};
pending.pop().res(dialog);
await remote;
const remoteOp = history.state.ncLaunch, awaiting = {...sessionStorage};
assert(calls.putBack.length === back5 && !launchingPanes.has(current) && awaiting[NC_STORED + remoteOp], "uncertain launch unlocks the agent without losing its first prompt");
projUI.gen++;
projLaunchReset();
Object.assign(sessionStorage, awaiting);
ncRestoreLaunch();
assert(ncTurns.get(current).msg.text === "远端首问" && !launchingPanes.has(current), "a reloaded uncertain prompt keeps its echo, not a send lock");
receipt(remoteOp).res(dialog);
await tick();
assert(calls.putBack.length === back5 && $("#launch-notice").innerHTML.includes("放回草稿"), "no implicit draft changes");
$("#launch-notice").on.click({target:{closest:()=>({dataset:{launch:"draft"}})}});
assert(calls.putBack.at(-1).join(" ") === "sid:s12 远端首问" && calls.files[0].path === paths[0] && !ncPending.size && !Object.keys(sessionStorage).length, "return the exact chips to this session on request");

// Restart after dispatch, with only the session in history. A missing
// receipt must offer the original prompt there, even after the polling TTL.
pickOn("", "agy");
await enter();
const historical = bound.opts.beforeSend();
bound.opts.onSubmit(historical, "历史首问", paths.map(sentFile));
const interrupted = bound.send("历史首问", historical);
await tick();
const req = pending.pop(), oldOp = req.opts.headers["X-Calico-Operation"];
req.rej(new Error("offline"));
await interrupted;
state.agents = [{pane_id:"closed",sid:"s13",binding:"old"}];
resyncLocalState = async () => { await Promise.resolve(); state.agents = []; };
refreshLocalList = async () => bySid.set("sid:s13",{id:"h13"});
Date.now = () => clock() + 12 * 60 * 1000;
receipt(oldOp).res({delivery:"unknown",sid:"s13"});
await tick();
Date.now = clock;
const offer = calls.toasts.at(-1).opts.action;
assert(offer.label === "放回草稿" && location.hash === "#/h/h13" && sessionStorage[NC_STORED + oldOp] && calls.putBack.length === back5+1, "offer, no implicit retry or lost draft in history");
resyncLocalState = async () => {};
offer.run();
offer.run();
assert(calls.putBack.at(-1).join(" ") === "sid:s13 历史首问" && calls.files[0].path === paths[0] && calls.putBack.length === back5+2 && starts() === n5+2 && !ncPending.size, "only one restore, no second launch");

// A mobile tab may resume beyond the normal polling window while the
// launch is still running. Fire the actual timer it arms, without a wake event.
pickOn("", "agy");
await enter();
const n6 = starts(), suspended = submit("休眠后");
await tick();
const sleeping = pending.pop(), sleepOp = sleeping.opts.headers["X-Calico-Operation"];
sleeping.rej(new Error("offline"));
await suspended;
Date.now = () => clock() + 12 * 60 * 1000;
const realTimer = setTimeout, running = {pane_id:"w40:p1",sid:"s40",binding:"b40"};
let next;
setTimeout = (fn, ms) => { next = {fn, ms}; };
const accepted = {...running, delivery:"accepted", starting:true};
const storedLaunch = () => JSON.parse(sessionStorage[NC_STORED + sleepOp]);
const poll = () => {
  assert(next?.ms === 10000, "still accepted, check again at lower frequency");
  const timer = next;
  next = null;
  timer.fn();
  return receipt(sleepOp);
};
const acceptedAgain = async () => {
  receipt(sleepOp).res(accepted);
  await tick();
  const o = ncPending.get(sleepOp).o;
  assert(launchingPanes.has(running.pane_id) && !o.unknown && !o.late && !storedLaunch().unknown, "accepted restores the send lock even across reloads");
  assert(!$("#launch-notice").innerHTML.includes("放回草稿"), "no resend while starting");
};
await acceptedAgain();
for (const away of [false,true]) {
  if (away) view = "projects";
  poll().rej(new Error("offline"));
  await tick();
  assert(launchingPanes.has(running.pane_id) && !storedLaunch().unknown, "a single failure after expiry keeps the lock");
  poll().rej(new Error("offline"));
  await tick();
  assert(!launchingPanes.has(running.pane_id) && storedLaunch().unknown, "two failed reads retain the pending draft");
  const offer = calls.toasts.at(-1), saved = {...sessionStorage};
  if (away) assert(offer.opts.key === "nc:" + sleepOp && !offer.gone, "restore offered while away");
  else {
    assert($("#launch-notice").innerHTML.includes("放回草稿"), "restore offered here");
    win.online();
    receipt(sleepOp).res({...accepted,sid:"other"});
    await tick();
    assert(!launchingPanes.has(current) && storedLaunch().unknown, "another SID cannot re-lock the conversation");
  }
  win.online();
  await acceptedAgain();
  if (away) {
    assert(offer.gone, "accepted dismisses the pending toast");
    offer.opts.action.run();
    assert(ncPending.has(sleepOp), "a stale action cannot restore a prompt still starting");
    projUI.gen++;
    projLaunchReset();
    Object.assign(sessionStorage, saved);
    view = "pane";
    current = running.pane_id;
    ncRestoreLaunch();
    assert(!launchingPanes.has(current), "an uncertain saved send awaits its receipt");
    await acceptedAgain();
  }
}
setTimeout = realTimer;
poll().res({...running, delivery:"written", sent:true});
await tick();
Date.now = clock;
assert(!ncPending.size && !launchingPanes.has(running.pane_id) && starts() === n6+1, "final receipt unlocked without another POST");

// Even if polling has expired and the SID is not indexed yet, a final
// receipt is conclusive. Follow a late history entry when available.
for (const delivery of ["written", "confirmed", "held", "rejected"]) {
  pickOn("", "agy");
  await enter();
  const send = submit("核对历史");
  await tick();
  const post = pending.pop(), op = post.opts.headers["X-Calico-Operation"], sid = "s-" + delivery;
  post.rej(new Error("offline"));
  await send;
  refreshLocalList = async field => {
    assert(field === "hist", "load local history");
    if (delivery === "written") {
      state.agents = [{pane_id:"closed",sid,binding:"old"}];
      bySid.set("sid:" + sid, {id:"late"});
    }
  };
  Date.now = () => clock() + 12 * 60 * 1000;
  receipt(op).res({delivery, sid, error:delivery === "rejected" ? "拒绝" : ""});
  await tick();
  Date.now = clock;
  assert(!ncPending.size && !sessionStorage[NC_STORED + op], "conclusive receipt cleared");
  if (delivery === "written") {
    assert(location.hash === "#/h/late", "a SID-only receipt follows the ended session despite stale server state");
    assert(sidRoute({sid}) === "#/p/closed", "other navigation still prefers live sessions");
    state.agents = [];
  }
  else if (delivery === "rejected") {
    editRetry();
    assert($("#nc-input").value === "核对历史", "a refusal without a route restores the draft");
  } else assert(!ncDraft() && calls.toasts.at(-1).msg === "首条消息已提交，暂时找不到会话记录", "no resend offered for a conclusive receipt without a route");
}

// A transcript can beat the second NDJSON line. Only the same run's
// first user message counts and an in-flight launch keeps its lock.
for (const before of [true, false]) {
  pickOn("", "claude");
  await enter();
  const start = submit("第一问");
  await tick();
  const opts = calls.early.at(-1).opts, row = {pane_id:"w30:p1",sid:"s30",binding:"b30",starting:true};
  pending.pop().res(row);
  await start;
  const unknown = () => opts.onLast({...row,delivery:"unknown",sent:false});
  const msg = {kind:"user",first:true,text:"第一问"};
  if (!before) unknown();
  ncReadFirst(current,{...row,binding:"other"},[msg]);
  ncReadFirst(current,row,[{...msg,text:"另一问"},{...msg,first:false}]);
  assert(ncPending.has(opts.op), "neither a recycled pane nor a matching follow-up confirms delivery");
  ncReadFirst(current,row,[msg]);
  if (before) {
    assert(ncPending.has(opts.op) && launchingPanes.has(current), "do not unlock a launch still in flight");
    unknown();
  }
  assert(!ncPending.has(opts.op) && !launchingPanes.has(current) && !sessionStorage[NC_STORED + opts.op], "the transcript settled the uncertainty across reloads");
}

// The original pane is gone. A receipt with only a SID can match the
// same conversation on another pane, but no other SID or later turn.
const sidOp = newOpId(), row = {sid:"s41", binding:"new", pane_id:"w41:p1"};
state.agents = [row];
ncResume(sidOp, {settings:{kind:"agy"},draft:"换窗",paths:[],pane:"old",sid:row.sid,binding:"old"});
receipt(sidOp).res({delivery:"unknown",sid:row.sid});
await tick();
const visible = calls.toasts.at(-1);
assert(visible.opts.key === "nc:" + sidOp && !ncPending.get(sidOp).pane, "by SID only");
const line = {kind:"user",text:"换窗",first:true};
ncReadFirst(row.pane_id,{...row,sid:"elsewhere"},[line]);
ncReadFirst(row.pane_id,row,[{...line,first:false}]);
assert(ncPending.has(sidOp) && !visible.gone, "another conversation or a follow-up is no proof");
ncReadFirst(row.pane_id,row,[line]);
assert(!ncPending.has(sidOp) && visible.gone && !sessionStorage[NC_STORED+sidOp], "remove the obsolete restore offer along with the record");
`

// The folder picker (00): ~ is only this computer's home once that is known, so a shown path names one place;
// browsing only looks, and the field takes a folder when one is picked, Enter as the footer would once browsed.
func TestDirPickHomeAndBrowse(t *testing.T) {
	t.Parallel()
	script := `
const vm = require("vm"), fs = require("fs");
const core = fs.readFileSync("js/00-core-api-pickers.js", "utf8");
const cut = (from) => { const i = core.indexOf(from), j = core.indexOf("\n  }\n", i) + 4; if (i < 0) throw new Error(from); return core.slice(i, j); };
const tildeLine = core.slice(core.indexOf("  const tilde = "), core.indexOf("\n", core.indexOf("  const tilde = ")));
const el = () => ({ setAttribute() {}, append() {}, addEventListener() {} });
const c = vm.createContext({ Event, setTimeout, clearTimeout, URLSearchParams, state: { machines: [{ id: "", home: "/Users/me" }, { id: "far" }] },
  document: { createElement: el, activeElement: null }, tx: (k, zh) => zh, DIR_FOLDER_SVG: "", narrow: () => false,
  dirPop: { hidden: true, classList: { contains: () => false } }, dirBack: {}, dpSheetInput: {},
  renderDirPop() {}, cancelOverlayAnimTrack() {}, syncOverlayLayer() {}, recordRecentDir() {},
  api: async (url) => ({ exists: true, browse_display: new URLSearchParams(url.split("?")[1]).get("path"), dirs: [] }) });
vm.runInContext(tildeLine + "\n" + cut("  function tildeForMachine(") + "let dirCtx = null;\n" + cut("  function dirCommitPath(") +
  cut("  async function loadDirPop(") + cut("  function commitDirChoice(") + cut("  function closeDirPick(") + cut("  function enhanceDirInput(") +
  "\nglobalThis.t = tildeForMachine; globalThis.enhance = enhanceDirInput; globalThis.openAt = (x) => { dirCtx = x; };" +
  "globalThis.browse = (p) => loadDirPop(p, { syncInput: true });", c);
const eq = (a, b, why) => { if (a !== b) throw new Error(why + ": " + a); };
eq(c.t("/Users/me/app", ""), "~/app", "under this home");
eq(c.t("/Users/me", ""), "~", "this home");
eq(c.t("/Users/Shared/app", ""), "/Users/Shared/app", "another user's folder, whole");
eq(c.t("/Users/meow/app", ""), "/Users/meow/app", "a home's name is no prefix of another's");
eq(c.t("/Users/x/app", "far"), "~/app", "a home not known yet: the old guess");
(async () => {
  const on = {}, heard = [];
  const input = { value: "", parentNode: { insertBefore() {} }, addEventListener: (k, f) => { on[k] = f; }, focus() {},
    dispatchEvent: (e) => heard.push(e.type + ":" + input.value) };
  const enter = () => on.keydown({ key: "Enter", keyCode: 13, preventDefault() {}, stopPropagation() {} });
  c.enhance(input, {});
  const open = () => c.openAt({ input, btn: input._dir.btn, opts: input._dir.opts, reqSeq: 0, data: null });
  open();
  enter();
  eq(input.value + "|" + heard.join(","), "|", "Enter with nothing browsed: the field stays as it was, empty");
  open();
  await c.browse("~/src");
  eq(input.value + "|" + heard.join(","), "|", "browsing only looks");
  enter();
  eq(input.value + "|" + heard.join(","), "~/src|input:~/src,change:~/src", "Enter picks the browsed folder, once");
  process.stdout.write("ok");
})().catch((e) => { process.stdout.write("FAIL " + (e && e.message || e)); process.exitCode = 1; });
`
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("dir picker: %v\n%s", err, out)
	}
}

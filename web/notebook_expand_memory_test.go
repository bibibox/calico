package web

import (
	"os"
	"strings"
	"testing"
)

func TestWebNotebookExpandMemory(t *testing.T) {
	t.Parallel()

	appJS := string(AppJS())
	for _, marker := range []string{
		`store.get("notesExpanded", false) === true`,
		`store.set("notesExpanded", want)`,
		`store.get("notesInactiveThreadsOpen", false) === true`,
		`store.set("notesInactiveThreadsOpen", inactiveThreadsOpen)`,
	} {
		if !strings.Contains(appJS, marker) {
			t.Fatalf("AppJS missing expected notebook expand persistence marker %q", marker)
		}
	}

	tmpDir := t.TempDir()
	coreBytes, err := os.ReadFile("js/00-core-api-pickers.js")
	if err != nil {
		t.Fatalf("read 00-core-api-pickers.js: %v", err)
	}
	nbBytes, err := os.ReadFile("js/16-notebook.js")
	if err != nil {
		t.Fatalf("read 16-notebook.js: %v", err)
	}
	thBytes, err := os.ReadFile("js/17a-notebook-threads.js")
	if err != nil {
		t.Fatalf("read 17a-notebook-threads.js: %v", err)
	}

	storeStart := strings.Index(string(coreBytes), "const store = {")
	storeEnd := strings.Index(string(coreBytes), "};")
	if storeStart < 0 || storeEnd < storeStart {
		t.Fatalf("could not locate store helper in 00-core-api-pickers.js")
	}
	storeSrc := string(coreBytes)[storeStart : storeEnd+2]

	nbSrc := string(nbBytes)
	nbInitLine := extractLine(t, nbSrc, `let threadsExpanded = store.get("notesExpanded"`)
	nbVarLine := extractLine(t, nbSrc, `var notesExpanded = threadsExpanded`)
	fnStart := strings.Index(nbSrc, "function setNotesExpanded(next) {")
	fnEnd := strings.Index(nbSrc, "function toggleNotebookRefFold(key) {")
	if fnStart < 0 || fnEnd <= fnStart {
		t.Fatalf("could not locate setNotesExpanded in 16-notebook.js")
	}
	setNotesExpandedSrc := nbSrc[fnStart:fnEnd]

	thSrc := string(thBytes)
	thInitLine := extractLine(t, thSrc, `let inactiveThreadsOpen = store.get("notesInactiveThreadsOpen"`)
	toggleStart := strings.Index(thSrc, `const toggleBtn = e.target.closest("[data-th-inactive-toggle]");`)
	toggleEnd := strings.Index(thSrc, `const wkSubBtn = e.target.closest("[data-th-worker]");`)
	if toggleStart < 0 || toggleEnd <= toggleStart {
		t.Fatalf("could not locate inactive threads toggle handler in 17a-notebook-threads.js")
	}
	toggleBlockSrc := thSrc[toggleStart:toggleEnd]

	script := `
const assert = require("node:assert/strict");
const vm = require("node:vm");

function makeStorage(backing) {
  return {
    getItem(k) { return backing.has(k) ? backing.get(k) : null; },
    setItem(k, v) { backing.set(k, String(v)); },
    removeItem(k) { backing.delete(k); },
  };
}

function makeThrowingStorage() {
  const boom = () => { throw new Error("SecurityError: storage disabled"); };
  return { getItem: boom, setItem: boom, removeItem: boom };
}

function boot(localStorage, opts = {}) {
  const syncCalls = [];
  const pinRenders = [];
  const notesRefExpanded = new Set();
  const ctx = {
    localStorage,
    notesRefExpanded,
    isNotesDrawerMode: () => !!opts.drawerMode,
    syncNotebookExpanded: () => syncCalls.push(ctx.getState()),
    renderNotebookPins: () => pinRenders.push(ctx.getState()),
    runNotebookTransition: (fn) => fn(),
    scheduleNotebookScrollEdge: () => {}, activeThreadRoot: "", renderNotebookSaved: () => {},
    console,
  };
  vm.createContext(ctx);
  vm.runInContext(` + "`" + storeSrc + "\n" + nbInitLine + "\n" + nbVarLine + "\n" + thInitLine + "\n" + setNotesExpandedSrc + `
    function getState() {
      return JSON.stringify({ notesExpanded, threadsExpanded, inactiveThreadsOpen });
    }
    function toggleInactive(sec, toggleBtn, body) {
      const e = {
        preventDefault() {},
        stopPropagation() {},
        target: {
          closest(sel) {
            return sel === "[data-th-inactive-toggle]" ? toggleBtn : null;
          },
        },
      };
      const fake = (() => {
        ` + toggleBlockSrc + `
      })();
      return fake;
    }
  ` + "`" + `, ctx);
  return {
    ctx,
    getState: () => JSON.parse(ctx.getState()),
    syncCalls,
    pinRenders,
    notesRefExpanded,
  };
}

function makeFakeToggleEls() {
  const classes = new Set();
  const bodyAttrs = new Map();
  const btnAttrs = new Map();
  const body = {
    inert: true,
    setAttribute: (k, v) => bodyAttrs.set(k, v),
    getAttribute: (k) => bodyAttrs.get(k),
  };
  const sec = {
    classList: {
      toggle: (cls, force) => { if (force) classes.add(cls); else classes.delete(cls); },
      contains: (cls) => classes.has(cls),
    },
    querySelector: (sel) => (sel === ".np-th-inactive-body" ? body : null),
  };
  const toggleBtn = {
    closest: (sel) => (sel === ".np-th-sec-inactive" ? sec : null),
    setAttribute: (k, v) => btnAttrs.set(k, v),
    getAttribute: (k) => btnAttrs.get(k),
  };
  return { sec, toggleBtn, body, classes, bodyAttrs, btnAttrs };
}

// 1. Empty storage defaults to collapsed.
const backing = new Map();
const s1 = boot(makeStorage(backing));
assert.deepEqual(s1.getState(), {
  notesExpanded: false,
  threadsExpanded: false,
  inactiveThreadsOpen: false,
});

// 2. Expanding notebook and inactive threads persists both keys.
s1.ctx.setNotesExpanded(true);
assert.equal(backing.get("calico.notesExpanded"), "true");
const els1 = makeFakeToggleEls();
s1.ctx.toggleInactive(els1.sec, els1.toggleBtn, els1.body);
assert.equal(backing.get("calico.notesInactiveThreadsOpen"), "true");
assert.equal(els1.classes.has("is-open"), true);
assert.equal(els1.body.inert, false);
assert.equal(els1.btnAttrs.get("aria-expanded"), "true");

// 3. Reloading restores both states immediately without extra clicks.
const s2 = boot(makeStorage(backing));
assert.deepEqual(s2.getState(), {
  notesExpanded: true,
  threadsExpanded: true,
  inactiveThreadsOpen: true,
});

// 4. Narrow drawer mode must not overwrite saved wide-mode preference.
const sDrawer = boot(makeStorage(backing), { drawerMode: true });
sDrawer.ctx.setNotesExpanded(false);
assert.equal(backing.get("calico.notesExpanded"), "true");

// 5. Collapsing in wide mode persists false and clears temp ref expansion.
s2.notesRefExpanded.add("plans");
s2.ctx.setNotesExpanded(false);
assert.equal(backing.get("calico.notesExpanded"), "false");
assert.equal(s2.notesRefExpanded.size, 0);
const els2 = makeFakeToggleEls();
els2.classes.add("is-open");
s2.ctx.toggleInactive(els2.sec, els2.toggleBtn, els2.body);
assert.equal(backing.get("calico.notesInactiveThreadsOpen"), "false");
assert.equal(els2.classes.has("is-open"), false);
assert.equal(els2.body.inert, true);

const s3 = boot(makeStorage(backing));
assert.deepEqual(s3.getState(), {
  notesExpanded: false,
  threadsExpanded: false,
  inactiveThreadsOpen: false,
});

// 6. Corrupt JSON falls back cleanly to false.
const corrupt = new Map([
  ["calico.notesExpanded", "{not-json"],
  ["calico.notesInactiveThreadsOpen", "\"yes\""],
]);
const sCorrupt = boot(makeStorage(corrupt));
assert.deepEqual(sCorrupt.getState(), {
  notesExpanded: false,
  threadsExpanded: false,
  inactiveThreadsOpen: false,
});

// 7. Disabled / throwing localStorage (private browsing) degrades gracefully without throwing.
const sThrow = boot(makeThrowingStorage());
assert.deepEqual(sThrow.getState(), {
  notesExpanded: false,
  threadsExpanded: false,
  inactiveThreadsOpen: false,
});
assert.doesNotThrow(() => sThrow.ctx.setNotesExpanded(true));
assert.equal(sThrow.getState().notesExpanded, true);
const elsThrow = makeFakeToggleEls();
assert.doesNotThrow(() => sThrow.ctx.toggleInactive(elsThrow.sec, elsThrow.toggleBtn, elsThrow.body));
assert.equal(sThrow.getState().inactiveThreadsOpen, true);

console.log("notebook_expand_memory_ok");
`

	out, err := runNodeScript(t, tmpDir, script)
	if err != nil {
		t.Fatalf("node test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "notebook_expand_memory_ok") {
		t.Fatalf("unexpected node output: %s", string(out))
	}
}

func extractLine(t *testing.T, src, needle string) string {
	t.Helper()
	for _, line := range strings.Split(src, "\n") {
		if strings.Contains(line, needle) {
			return line
		}
	}
	t.Fatalf("line containing %q not found", needle)
	return ""
}

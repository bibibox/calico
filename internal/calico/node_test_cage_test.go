package calico

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestNodeCageCircularFakeDOMAssertionFailureSafe verifies that when an
// assertion fails against an unguarded, cyclic fake-DOM tree (enumerable
// parentNode/parentElement + DOM getters + NO util.inspect.custom), the
// preloaded guard and Node memory cage abort cleanly in milliseconds with tiny
// heap usage instead of triggering Node's exponential util.inspect OOM blowup.
func TestNodeCageCircularFakeDOMAssertionFailureSafe(t *testing.T) {
	t.Parallel()
	requireNode(t)

	// 1. In-process assertion failure matrix (strict/loose equal, deepEqual,
	//    direct AssertionError, and exponential 2^30 DAG) finishes in <1s with tiny heap.
	inProcScript := `
const assert = require("assert");
const assertStrict = require("assert/strict");
const util = require("util");

function makeExplosiveDom(rows, cols) {
  function makeEl(id, cls) {
    // Deliberately enumerable parentNode/parentElement + getters + NO inspect.custom!
    const el = {
      id, tagName: "DIV", _className: cls || "", children: [],
      parentElement: null, parentNode: null,
      get childNodes() { return el.children; },
      get firstChild() { return el.children[0] || null; },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      appendChild(c) { c.parentElement = el; c.parentNode = el; el.children.push(c); }
    };
    return el;
  }
  const root = makeEl("root", "container");
  for (let i = 0; i < rows; i++) {
    const row = makeEl("row" + i, "mine");
    for (let j = 0; j < cols; j++) row.appendChild(makeEl("c" + i + "_" + j, "leaf"));
    root.appendChild(row);
  }
  return root;
}

const t0 = Date.now();
const root = makeExplosiveDom(40, 6);

const cases = [
  ["strictEqual_no_msg", () => assertStrict.equal(root.children[0], null)],
  ["strictEqual_with_msg", () => assertStrict.equal(root.children[0], null, "expected null slot")],
  ["looseEqual_with_msg", () => assert.equal(root.children[0], null, "loose expected null")],
  ["strictDeepEqual", () => assertStrict.deepEqual(root, { ok: true }, "deep mismatch")],
  ["looseDeepEqual", () => assert.deepEqual(root, { ok: true }, "loose deep mismatch")],
  ["directAssertionError", () => { throw new assertStrict.AssertionError({ actual: root.children[0], expected: null, operator: "strictEqual" }); }],
];

let dag = { leaf: 1 };
for (let i = 0; i < 30; i++) dag = { left: dag, right: dag, level: i };
cases.push(["expDAG", () => assertStrict.equal(dag, null, "dag mismatch")]);

for (const [name, fn] of cases) {
  let caught = null;
  try {
    fn();
  } catch (err) {
    caught = err;
  }
  assertStrict.ok(caught instanceof assertStrict.AssertionError, name + " must throw AssertionError");
  assertStrict.equal(caught.code, "ERR_ASSERTION", name + " error code");
  assertStrict.ok(caught.message.length < 4096, name + " message must stay bounded, got " + caught.message.length);
}

// Clamped explicit util.inspect with depth:null & getters:true stays bounded too.
const inspected = util.inspect(root.children[0], { depth: null, getters: true, maxArrayLength: Infinity });
assertStrict.ok(inspected.length < 64 * 1024, "clamped util.inspect too large: " + inspected.length);

const elapsedMs = Date.now() - t0;
const heapMB = Math.round(process.memoryUsage().heapUsed / (1024 * 1024));
console.log("SAFE_MATRIX_OK elapsedMs=" + elapsedMs + " heapMB=" + heapMB);
`
	start := time.Now()
	out, err := runNodeScript(t, inProcScript)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("circular fake-DOM guard matrix failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "SAFE_MATRIX_OK") {
		t.Fatalf("missing SAFE_MATRIX_OK marker: %s", string(out))
	}
	if elapsed > 5*time.Second {
		t.Fatalf("circular fake-DOM guard matrix took %v, want <5s", elapsed)
	}
	if idx := strings.Index(string(out), "heapMB="); idx >= 0 {
		fields := strings.Fields(string(out)[idx+len("heapMB="):])
		if len(fields) > 0 {
			if heapMB, perr := strconv.Atoi(fields[0]); perr == nil && heapMB > 128 {
				t.Fatalf("heap usage too high (%d MiB), want <=128 MiB", heapMB)
			}
		}
	}

	// 2. Uncaught failing assertion on circular fake-DOM exits cleanly with a
	//    compact AssertionError (NOT V8 OOM / SIGABRT / timeout).
	uncaughtFailScript := `
const assert = require("assert/strict");
function makeEl(id) {
  const el = {
    id, tagName: "DIV", _className: "silent-ack-slot", children: [],
    parentElement: null, parentNode: null,
    get childNodes() { return el.children; },
    get firstChild() { return el.children[0] || null; },
    get firstElementChild() { return el.children[0] || null; },
    get lastElementChild() { return el.children[el.children.length - 1] || null; },
    get nextElementSibling() {
      const p = el.parentElement;
      if (!p) return null;
      const idx = p.children.indexOf(el);
      return idx >= 0 ? (p.children[idx + 1] || null) : null;
    },
    appendChild(c) { c.parentElement = el; c.parentNode = el; el.children.push(c); }
  };
  return el;
}
const root = makeEl("root");
for (let i = 0; i < 24; i++) {
  const row = makeEl("row" + i);
  for (let j = 0; j < 5; j++) row.appendChild(makeEl("leaf" + i + "_" + j));
  root.appendChild(row);
}
assert.equal(root.children[0], null, "synthetic circular dom failure");
`
	failStart := time.Now()
	failOut, failErr := runNodeTestWithTimeout(t, 10*time.Second, "", uncaughtFailScript)
	failElapsed := time.Since(failStart)
	if failErr == nil {
		t.Fatalf("expected synthetic circular DOM assertion to fail, but it passed")
	}
	failStr := string(failOut)
	if failElapsed > 5*time.Second {
		t.Fatalf("uncaught circular DOM failure took %v, want <5s", failElapsed)
	}
	if strings.Contains(failStr, "FATAL ERROR") || strings.Contains(failStr, "JavaScript heap out of memory") {
		t.Fatalf("node hit V8 OOM instead of safe AssertionError:\n%s", failStr)
	}
	if !strings.Contains(failStr, "synthetic circular dom failure") || !strings.Contains(failStr, "<DomNode DIV#row0") {
		t.Fatalf("expected concise AssertionError with DomNode summary, got:\n%s", failStr)
	}
	if len(failOut) > 8*1024 {
		t.Fatalf("failure output too large (%d bytes), expected compact bounded output", len(failOut))
	}
}

// TestAllNodeTestsUseHardCage ensures no test file in internal/calico or web
// bypasses the shared nodetest cage by calling exec.Command("node", ...) directly.
func TestAllNodeTestsUseHardCage(t *testing.T) {
	t.Parallel()
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	reRawNodeExec := regexp.MustCompile(`exec\.Command(?:Context)?\([^)]*(?:"node"|\bnodeBin\b|\bnode\b)`)
	var offenders []string
	for _, relDir := range []string{filepath.Join("internal", "calico"), "web"} {
		dir := filepath.Join(repoRoot, relDir)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			for i, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "//") {
					continue
				}
				if reRawNodeExec.MatchString(line) {
					offenders = append(offenders, filepath.Join(relDir, e.Name())+":"+strconv.Itoa(i+1)+": "+strings.TrimSpace(line))
				}
			}
		}
	}
	if len(offenders) > 0 {
		t.Fatalf("found raw uncaged node exec.Command calls (use runNodeTest/runNodeScript/nodetest instead):\n%s", strings.Join(offenders, "\n"))
	}
}

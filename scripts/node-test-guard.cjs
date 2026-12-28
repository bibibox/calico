"use strict";

// Preloaded test safety guard (--require scripts/node-test-guard.cjs).
//
// In Node.js (especially v22+), failing assertions construct AssertionError
// diffs using internal util.inspect with { depth: 1000, maxArrayLength: Infinity,
// customInspect: false, getters: true }. On fake-DOM test nodes with cyclic
// parentNode/parentElement links and getters (childNodes, firstChild,
// nextElementSibling, ...), that causes an exponential traversal that can
// consume hundreds of GiB of RAM and livelock swapless hosts.
//
// This guard applies defense-in-depth at process startup:
// 1. Bounds util.inspect.defaultOptions and clamps explicit util.inspect options.
// 2. Intercepts assert / assert/strict failure formatting and AssertionError
//    construction so actual/expected values are compacted into cycle-free,
//    getter-free bounded snapshots before Node generates diffs.
// 3. Preserves exact pass/fail semantics, AssertionError instanceof/code, and
//    clean stack traces for all normal tests.
// 4. Installs a wall-clock hard timeout (default 3 min, as nodetest.DefaultTimeout; override via
//    CALICO_NODE_TEST_TIMEOUT_MS) that prints a diagnostic and exits with 124
//    (unref'd so normal early exits are unaffected).

const GUARD_FLAG = Symbol.for("calico.nodeTestGuardInstalled");
if (!globalThis[GUARD_FLAG]) {
  Object.defineProperty(globalThis, GUARD_FLAG, {
    value: true,
    enumerable: false,
    configurable: false,
  });

  // 0. Wall-clock hard timeout failsafe: even if the parent test runner is
  //    killed with SIGKILL (bypassing process-group cleanup), an
  //    event-loop-stuck node child exits(124) via the main-thread timer, and
  //    a synchronous CPU infinite loop is terminated by an unref'd watchdog
  //    worker thread via SIGKILL.
  const DEFAULT_TIMEOUT_MS = 180000;
  const MAX_TIMEOUT_MS = 2147483647; // 2^31 - 1 (Node timer signed int32 max)
  function parseGuardTimeoutMs(raw) {
    if (raw === undefined || raw === null || String(raw).trim() === "") {
      return DEFAULT_TIMEOUT_MS;
    }
    const parsed = Number(raw);
    if (!Number.isFinite(parsed) || parsed < 1) {
      return DEFAULT_TIMEOUT_MS;
    }
    return Math.min(Math.floor(parsed), MAX_TIMEOUT_MS);
  }
  const guardTimeoutMs = parseGuardTimeoutMs(process.env.CALICO_NODE_TEST_TIMEOUT_MS);
  const guardTimer = setTimeout(() => {
    try {
      process.stderr.write(
        `[node-test-guard] wall-clock timeout exceeded (${guardTimeoutMs}ms); forcing exit(124)\n`
      );
    } catch {
      // Best-effort diagnostic before forced exit.
    }
    process.exit(124);
  }, guardTimeoutMs);
  if (typeof guardTimer.unref === "function") {
    guardTimer.unref();
  }

  try {
    const { Worker, isMainThread } = require("worker_threads");
    if (isMainThread) {
      const watchdogDelayMs = Math.min(guardTimeoutMs + 100, MAX_TIMEOUT_MS);
      const watchdogCode = `
const fs = require("fs");
const { workerData } = require("worker_threads");
setTimeout(() => {
  try {
    fs.writeSync(2, "[node-test-guard] wall-clock timeout exceeded (" + workerData.limitMs + "ms); watchdog killing pid " + process.pid + "\\n");
  } catch {}
  try {
    process.kill(process.pid, "SIGKILL");
  } catch {
    process.exit(124);
  }
}, workerData.delayMs);
`;
      const watchdog = new Worker(watchdogCode, {
        eval: true,
        execArgv: [],
        workerData: { limitMs: guardTimeoutMs, delayMs: watchdogDelayMs },
      });
      watchdog.on("error", () => {});
      if (typeof watchdog.unref === "function") {
        watchdog.unref();
      }
    }
  } catch {
    // Worker threads unavailable; main-thread timer remains active.
  }

  const util = require("util");
  const assertMod = require("assert");
  const assertStrict = require("assert/strict");

  const CUSTOM_INSPECT = util.inspect.custom || Symbol.for("nodejs.util.inspect.custom");

  // 1. Bound util.inspect.defaultOptions globally (affects console.error,
  //    uncaughtException formatting, and any direct util.inspect calls).
  const DEFAULT_DEPTH = 3;
  const DEFAULT_MAX_ARRAY = 20;
  const DEFAULT_MAX_STRING = 500;
  const DEFAULT_BREAK_LEN = 120;

  Object.assign(util.inspect.defaultOptions, {
    depth: DEFAULT_DEPTH,
    maxArrayLength: DEFAULT_MAX_ARRAY,
    maxStringLength: DEFAULT_MAX_STRING,
    breakLength: DEFAULT_BREAK_LEN,
    getters: false,
  });

  // Clamp explicit util.inspect(val, opts) calls against unbounded depth/getters.
  const origInspect = util.inspect;
  function clampedInspectOpts(opts) {
    if (opts == null) return undefined;
    if (typeof opts === "boolean") {
      return {
        showHidden: opts,
        depth: DEFAULT_DEPTH,
        maxArrayLength: DEFAULT_MAX_ARRAY,
        maxStringLength: DEFAULT_MAX_STRING,
        breakLength: DEFAULT_BREAK_LEN,
        getters: false,
      };
    }
    if (typeof opts !== "object") return opts;
    const out = Object.assign({}, opts);
    if (out.depth === null || out.depth === undefined || out.depth > 4) {
      out.depth = 4;
    }
    if (out.maxArrayLength === null || out.maxArrayLength === undefined || out.maxArrayLength > 30) {
      out.maxArrayLength = 30;
    }
    if (out.maxStringLength === null || out.maxStringLength === undefined || out.maxStringLength > 2000) {
      out.maxStringLength = 2000;
    }
    if (out.getters) {
      out.getters = false;
    }
    return out;
  }

  function safeInspect(value, opts, depthArg, colorArg) {
    if (typeof opts === "boolean") {
      const d = typeof depthArg === "number" && depthArg >= 0 ? Math.min(depthArg, 4) : DEFAULT_DEPTH;
      return origInspect(value, {
        showHidden: opts,
        depth: d,
        colors: Boolean(colorArg),
        maxArrayLength: DEFAULT_MAX_ARRAY,
        maxStringLength: DEFAULT_MAX_STRING,
        breakLength: DEFAULT_BREAK_LEN,
        getters: false,
      });
    }
    return origInspect(value, clampedInspectOpts(opts));
  }

  Object.defineProperties(safeInspect, {
    custom: { value: origInspect.custom, writable: true, enumerable: true, configurable: true },
    colors: { value: origInspect.colors, writable: true, enumerable: true, configurable: true },
    styles: { value: origInspect.styles, writable: true, enumerable: true, configurable: true },
    defaultOptions: {
      get() { return origInspect.defaultOptions; },
      set(v) { origInspect.defaultOptions = v; },
      enumerable: false,
      configurable: false,
    },
  });
  util.inspect = safeInspect;

  // 2. Bounded, DAG-visited, getter-free snapshotter for AssertionError values.
  const CYCLIC_DOM_KEYS = new Set([
    "parentNode",
    "parentElement",
    "ownerDocument",
    "defaultView",
    "window",
    "self",
    "globalThis",
    "document",
    "previousSibling",
    "nextSibling",
    "previousElementSibling",
    "nextElementSibling",
    "firstChild",
    "lastChild",
    "firstElementChild",
    "lastElementChild",
    "childNodes",
    "offsetParent",
  ]);

  const MAX_SNAPSHOT_DEPTH = 3;
  const MAX_SNAPSHOT_KEYS = 20;
  const MAX_SNAPSHOT_ARRAY = 20;
  const MAX_SNAPSHOT_NODES = 80;
  const MAX_SNAPSHOT_STR = 600;

  function hasOwn(obj, key) {
    return Object.prototype.hasOwnProperty.call(obj, key);
  }

  function truncateStr(s, limit) {
    if (s.length <= limit) return s;
    return s.slice(0, limit) + `... [truncated ${s.length - limit} chars]`;
  }

  function readSafeOwnData(obj, key) {
    try {
      const d = Object.getOwnPropertyDescriptor(obj, key);
      if (!d || d.get || d.set) return undefined;
      return d.value;
    } catch {
      return undefined;
    }
  }

  function looksLikeDomNode(obj) {
    if (typeof obj !== "object" || obj === null) return false;
    const tag = readSafeOwnData(obj, "tagName");
    if (typeof tag === "string" && tag.length > 0 && tag.length <= 40) return true;
    const nt = readSafeOwnData(obj, "nodeType");
    if (typeof nt === "number" && nt >= 1 && nt <= 12) return true;
    if (hasOwn(obj, "parentNode") || hasOwn(obj, "parentElement")) return true;
    return false;
  }

  function summarizeDomNode(obj) {
    // Prefer explicit util.inspect.custom if defined on the node/prototype.
    try {
      const fn = obj[CUSTOM_INSPECT];
      if (typeof fn === "function") {
        const res = fn.call(obj, 1, { depth: 1, getters: false }, safeInspect);
        if (typeof res === "string" && res.length > 0) {
          return truncateStr(res, 300);
        }
      }
    } catch {
      // Fall through to structural summary.
    }
    const tag = readSafeOwnData(obj, "tagName");
    const nt = readSafeOwnData(obj, "nodeType");
    const id = readSafeOwnData(obj, "id");
    const cls = readSafeOwnData(obj, "_className") ?? readSafeOwnData(obj, "className");
    const children = readSafeOwnData(obj, "children") ?? readSafeOwnData(obj, "childNodes");
    const childLen = Array.isArray(children) ? children.length : undefined;

    if (nt === 3) {
      const txt = readSafeOwnData(obj, "textContent") ?? readSafeOwnData(obj, "_textOnly") ?? "";
      return `<TextNode ${JSON.stringify(truncateStr(String(txt), 60))}>`;
    }
    let label = typeof tag === "string" && tag ? tag : (nt ? `nodeType=${nt}` : "Node");
    if (typeof id === "string" && id) label += "#" + truncateStr(id, 40);
    if (typeof cls === "string" && cls.trim()) {
      label += "." + truncateStr(cls.trim().replace(/\s+/g, "."), 60);
    }
    if (childLen !== undefined) label += ` children=${childLen}`;
    return `<DomNode ${label}>`;
  }

  function safeSnapshot(val) {
    const visited = new WeakSet();
    let budget = MAX_SNAPSHOT_NODES;

    function visit(v, depth) {
      if (v === null || v === undefined) return v;
      const t = typeof v;
      if (t === "string") return truncateStr(v, MAX_SNAPSHOT_STR);
      if (t === "number" || t === "boolean" || t === "bigint" || t === "symbol") return v;
      if (t === "function") return `[Function: ${v.name || "anonymous"}]`;

      if (v instanceof Date) {
        return Number.isNaN(v.getTime()) ? "Invalid Date" : v.toISOString();
      }
      if (v instanceof RegExp) return String(v);
      if (v instanceof Error) {
        return `${v.name || "Error"}: ${truncateStr(String(v.message || ""), MAX_SNAPSHOT_STR)}`;
      }
      if (Buffer.isBuffer(v)) {
        return `<Buffer length=${v.length}>`;
      }

      if (looksLikeDomNode(v)) {
        return summarizeDomNode(v);
      }

      if (visited.has(v)) return "[Circular/Ref]";
      if (budget <= 0) return "[Truncated: node budget exceeded]";
      if (depth >= MAX_SNAPSHOT_DEPTH) {
        if (Array.isArray(v)) return `[Array(${v.length})]`;
        if (v instanceof Map) return `[Map(${v.size})]`;
        if (v instanceof Set) return `[Set(${v.size})]`;
        const ctor = v.constructor && v.constructor.name ? v.constructor.name : "Object";
        return `[${ctor}]`;
      }

      visited.add(v);
      budget--;

      // Respect explicit custom inspect on non-DOM objects as well.
      try {
        if (hasOwn(v, CUSTOM_INSPECT) && typeof v[CUSTOM_INSPECT] === "function") {
          const custom = v[CUSTOM_INSPECT](1, { depth: 1, getters: false }, safeInspect);
          if (typeof custom === "string") return truncateStr(custom, 300);
        }
      } catch {
        // Ignore faulty custom inspect and fall through to bounded walk.
      }

      if (Array.isArray(v)) {
        const len = v.length;
        const cap = Math.min(len, MAX_SNAPSHOT_ARRAY);
        const arr = new Array(cap);
        for (let i = 0; i < cap; i++) {
          arr[i] = visit(v[i], depth + 1);
        }
        if (len > cap) arr.push(`... ${len - cap} more items`);
        return arr;
      }

      if (v instanceof Set) {
        const items = [];
        let n = 0;
        for (const item of v) {
          if (n++ >= MAX_SNAPSHOT_ARRAY) {
            items.push(`... ${v.size - MAX_SNAPSHOT_ARRAY} more items`);
            break;
          }
          items.push(visit(item, depth + 1));
        }
        return { __set__: items };
      }

      if (v instanceof Map) {
        const out = Object.create(null);
        let n = 0;
        for (const [mk, mv] of v) {
          if (n++ >= MAX_SNAPSHOT_KEYS) {
            out["..."] = `${v.size - MAX_SNAPSHOT_KEYS} more entries`;
            break;
          }
          out[truncateStr(String(mk), 80)] = visit(mv, depth + 1);
        }
        return out;
      }

      let keys;
      try {
        keys = Object.keys(v);
      } catch {
        return "[Uninspectable Object]";
      }
      const out = {};
      const cap = Math.min(keys.length, MAX_SNAPSHOT_KEYS);
      for (let i = 0; i < cap; i++) {
        const k = keys[i];
        if (CYCLIC_DOM_KEYS.has(k)) {
          const raw = readSafeOwnData(v, k);
          if (raw == null) out[k] = raw;
          else if (looksLikeDomNode(raw)) out[k] = summarizeDomNode(raw);
          else out[k] = "[Ref]";
          continue;
        }
        let desc;
        try {
          desc = Object.getOwnPropertyDescriptor(v, k);
        } catch {
          out[k] = "[Unreadable]";
          continue;
        }
        if (!desc) continue;
        if (desc.get || desc.set) {
          out[k] = "[Getter]";
        } else {
          out[k] = visit(desc.value, depth + 1);
        }
      }
      if (keys.length > cap) {
        out["..."] = `${keys.length - cap} more keys`;
      }
      return out;
    }

    return visit(val, 0);
  }

  function isSimplePrimitive(v) {
    if (v === null || v === undefined) return true;
    const t = typeof v;
    if (t === "string") return v.length <= 2000;
    return t === "number" || t === "boolean" || t === "bigint" || t === "symbol";
  }

  // 3. Patch AssertionError & assert / assert/strict failure paths so Node's
  //    internal createErrDiff NEVER walks raw cyclic/DOM graphs.
  const OrigAssertionError = assertMod.AssertionError;

  class SafeAssertionError extends OrigAssertionError {
    constructor(options) {
      if (options && typeof options === "object") {
        const sanitized = Object.assign({}, options);
        if (hasOwn(sanitized, "actual") && !isSimplePrimitive(sanitized.actual)) {
          sanitized.actual = safeSnapshot(sanitized.actual);
        }
        if (hasOwn(sanitized, "expected") && !isSimplePrimitive(sanitized.expected)) {
          sanitized.expected = safeSnapshot(sanitized.expected);
        }
        super(sanitized);
      } else {
        super(options);
      }
    }
    static [Symbol.hasInstance](instance) {
      return instance instanceof OrigAssertionError;
    }
  }

  function throwSafeAssertion(actual, expected, message, operator, stackStartFn) {
    if (message instanceof Error) {
      throw message;
    }
    const opts = {
      actual: isSimplePrimitive(actual) ? actual : safeSnapshot(actual),
      expected: isSimplePrimitive(expected) ? expected : safeSnapshot(expected),
      operator,
      stackStartFn,
    };
    if (message !== undefined) {
      opts.message = message;
    }
    throw new SafeAssertionError(opts);
  }

  // Detect whether a value contains DOM-like nodes, cycles, getters, or large
  // subtrees where loose assert.deepEqual would be unsafe to hand to native diff.
  function isSmallPlainGraph(root) {
    if (isSimplePrimitive(root)) return true;
    const seen = new WeakSet();
    let nodes = 0;
    function walk(v, depth) {
      if (v === null || v === undefined || typeof v !== "object") return true;
      if (v instanceof Date || v instanceof RegExp) return true;
      if (looksLikeDomNode(v)) return false;
      if (seen.has(v)) return false;
      if (++nodes > 60 || depth > 5) return false;
      seen.add(v);
      if (Array.isArray(v)) {
        if (v.length > 30) return false;
        for (let i = 0; i < v.length; i++) {
          if (!walk(v[i], depth + 1)) return false;
        }
        return true;
      }
      const proto = Object.getPrototypeOf(v);
      if (proto !== Object.prototype && proto !== null) return false;
      const keys = Object.keys(v);
      if (keys.length > 30) return false;
      for (let i = 0; i < keys.length; i++) {
        const d = Object.getOwnPropertyDescriptor(v, keys[i]);
        if (!d || d.get || d.set) return false;
        if (!walk(d.value, depth + 1)) return false;
      }
      return true;
    }
    return walk(root, 0);
  }

  // Cycle-safe loose structural comparison fallback for legacy assert.deepEqual
  // on cyclic/complex graphs (strict mode always uses util.isDeepStrictEqual).
  function isLooseDeepEqualSafe(a, b, memo) {
    if (a == b) return true; // eslint-disable-line eqeqeq
    if (a === null || b === null || typeof a !== "object" || typeof b !== "object") {
      return false;
    }
    if (a instanceof Date || b instanceof Date) {
      return a instanceof Date && b instanceof Date && Object.is(a.getTime(), b.getTime());
    }
    if (a instanceof RegExp || b instanceof RegExp) {
      return a instanceof RegExp && b instanceof RegExp && a.source === b.source && a.flags === b.flags;
    }
    if (a instanceof Set || b instanceof Set) {
      if (!(a instanceof Set && b instanceof Set) || a.size !== b.size) return false;
      for (const v of a) {
        if (!b.has(v)) return false;
      }
      return true;
    }
    if (a instanceof Map || b instanceof Map) {
      if (!(a instanceof Map && b instanceof Map) || a.size !== b.size) return false;
      for (const [k, v] of a) {
        if (!b.has(k) || !isLooseDeepEqualSafe(v, b.get(k), memo)) return false;
      }
      return true;
    }
    if (!memo) memo = new WeakMap();
    let mapped = memo.get(a);
    if (mapped) {
      if (mapped.has(b)) return true;
    } else {
      mapped = new WeakSet();
      memo.set(a, mapped);
    }
    mapped.add(b);

    if (Array.isArray(a) !== Array.isArray(b)) return false;
    if (Array.isArray(a)) {
      if (a.length !== b.length) return false;
      for (let i = 0; i < a.length; i++) {
        if (!isLooseDeepEqualSafe(a[i], b[i], memo)) return false;
      }
      return true;
    }
    const ka = Object.keys(a);
    const kb = Object.keys(b);
    if (ka.length !== kb.length) return false;
    for (let i = 0; i < ka.length; i++) {
      const k = ka[i];
      if (!hasOwn(b, k)) return false;
      if (!isLooseDeepEqualSafe(a[k], b[k], memo)) return false;
    }
    return true;
  }

  function patchAssertTarget(target, strictMode) {
    const orig = {
      equal: target.equal,
      notEqual: target.notEqual,
      strictEqual: target.strictEqual,
      notStrictEqual: target.notStrictEqual,
      deepEqual: target.deepEqual,
      notDeepEqual: target.notDeepEqual,
      deepStrictEqual: target.deepStrictEqual,
      notDeepStrictEqual: target.notDeepStrictEqual,
      ifError: target.ifError,
      fail: target.fail,
    };

    target.AssertionError = SafeAssertionError;

    target.strictEqual = function strictEqual(actual, expected, message) {
      if (Object.is(actual, expected)) return;
      if (isSimplePrimitive(actual) && isSimplePrimitive(expected)) {
        return orig.strictEqual.call(this, actual, expected, message);
      }
      throwSafeAssertion(actual, expected, message, "strictEqual", strictEqual);
    };

    target.notStrictEqual = function notStrictEqual(actual, expected, message) {
      if (!Object.is(actual, expected)) return;
      if (isSimplePrimitive(actual) && isSimplePrimitive(expected)) {
        return orig.notStrictEqual.call(this, actual, expected, message);
      }
      throwSafeAssertion(actual, expected, message, "notStrictEqual", notStrictEqual);
    };

    if (strictMode) {
      target.equal = target.strictEqual;
      target.notEqual = target.notStrictEqual;
    } else {
      target.equal = function equal(actual, expected, message) {
        if (actual == expected) return; // eslint-disable-line eqeqeq
        if (isSimplePrimitive(actual) && isSimplePrimitive(expected)) {
          return orig.equal.call(this, actual, expected, message);
        }
        throwSafeAssertion(actual, expected, message, "==", equal);
      };

      target.notEqual = function notEqual(actual, expected, message) {
        if (actual != expected) return; // eslint-disable-line eqeqeq
        if (isSimplePrimitive(actual) && isSimplePrimitive(expected)) {
          return orig.notEqual.call(this, actual, expected, message);
        }
        throwSafeAssertion(actual, expected, message, "!=", notEqual);
      };
    }

    target.deepStrictEqual = function deepStrictEqual(actual, expected, message) {
      if (util.isDeepStrictEqual(actual, expected)) return;
      if (isSmallPlainGraph(actual) && isSmallPlainGraph(expected)) {
        return orig.deepStrictEqual.call(this, actual, expected, message);
      }
      throwSafeAssertion(actual, expected, message, "deepStrictEqual", deepStrictEqual);
    };

    target.notDeepStrictEqual = function notDeepStrictEqual(actual, expected, message) {
      if (!util.isDeepStrictEqual(actual, expected)) return;
      if (isSmallPlainGraph(actual) && isSmallPlainGraph(expected)) {
        return orig.notDeepStrictEqual.call(this, actual, expected, message);
      }
      throwSafeAssertion(actual, expected, message, "notDeepStrictEqual", notDeepStrictEqual);
    };

    if (strictMode) {
      target.deepEqual = target.deepStrictEqual;
      target.notDeepEqual = target.notDeepStrictEqual;
    } else {
      target.deepEqual = function deepEqual(actual, expected, message) {
        if (util.isDeepStrictEqual(actual, expected)) return;
        if (isSmallPlainGraph(actual) && isSmallPlainGraph(expected)) {
          return orig.deepEqual.call(this, actual, expected, message);
        }
        if (isLooseDeepEqualSafe(actual, expected)) return;
        throwSafeAssertion(actual, expected, message, "deepEqual", deepEqual);
      };

      target.notDeepEqual = function notDeepEqual(actual, expected, message) {
        if (isSmallPlainGraph(actual) && isSmallPlainGraph(expected)) {
          return orig.notDeepEqual.call(this, actual, expected, message);
        }
        if (!util.isDeepStrictEqual(actual, expected) && !isLooseDeepEqualSafe(actual, expected)) {
          return;
        }
        throwSafeAssertion(actual, expected, message, "notDeepEqual", notDeepEqual);
      };
    }

    target.ifError = function ifError(err) {
      if (err === null || err === undefined) return;
      if (err instanceof Error || isSimplePrimitive(err)) {
        return orig.ifError.call(this, err);
      }
      throwSafeAssertion(err, null, "ifError got unwanted exception: " + safeInspect(err), "ifError", ifError);
    };

    target.fail = function fail(message) {
      if (arguments.length === 0 || typeof message === "string" || message instanceof Error) {
        return orig.fail.apply(this, arguments);
      }
      throwSafeAssertion(message, undefined, safeInspect(message), "fail", fail);
    };
  }

  patchAssertTarget(assertMod, false);
  patchAssertTarget(assertStrict, true);
}

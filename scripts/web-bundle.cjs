"use strict";

// Shared zero-dependency reader for modular web/js/*.js and web/css/*.css
// sources. Reads AppJSFiles / AppCSSFiles directly from web/bundle.go so the
// Go runtime and Node test helpers share one source of truth.
const fs = require("fs");
const path = require("path");

const APP_JS_HEADER =
  "/* Calico — web console + super-agent for herdr. No build step, no framework. */\n(() => {\n  \"use strict\";\n";
const APP_JS_FOOTER = "})();\n";
const APP_PANELS_JS_HEADER =
  "/* Calico — lazy automation/memory/settings panels. No build step, no framework. */\nwindow.__calicoRegisterPanels = function(__H) {\n  \"use strict\";\n";
const APP_PANELS_JS_FOOTER = "  return __panelsExport;\n};\n";
const APP_WORKER_JS_HEADER =
  "/* Calico — lazy worker live task drawer. No build step, no framework. */\nwindow.__calicoRegisterWorker = function(__H) {\n  \"use strict\";\n";
const APP_WORKER_JS_FOOTER = "  return __workerExport;\n};\n";
const APP_VIEWER_JS_HEADER =
  "/* Calico — lazy file viewer & image lightbox. No build step, no framework. */\nwindow.__calicoRegisterViewer = function(__H) {\n  \"use strict\";\n";
const APP_VIEWER_JS_FOOTER = "  return __viewerExport;\n};\n";
const APP_PROJECTS_JS_HEADER =
  "/* Calico — lazy project home. No build step, no framework. */\nwindow.__calicoRegisterProjects = function(__H) {\n  \"use strict\";\n";
const APP_PROJECTS_JS_FOOTER = "  return __projectsExport;\n};\n";

const APP_TODAY_JS_HEADER =
  "/* Calico — lazy Today page. No build step, no framework. */\nwindow.__calicoRegisterToday = function(__H) {\n  \"use strict\";\n";
const APP_TODAY_JS_FOOTER = "  return __todayExport;\n};\n";

function readBundleManifest(rootDir, varName) {
  const bundlePath = path.join(rootDir, "web", "bundle.go");
  const src = fs.readFileSync(bundlePath, "utf8");
  const re = new RegExp(`^var\\s+${varName}\\s*=\\s*\\[\\]string\\{([\\s\\S]*?)\\n\\}`, "m");
  const match = src.match(re);
  if (!match) {
    throw new Error(`web-bundle.cjs: failed to parse ${varName} from ${bundlePath}`);
  }
  const files = [];
  for (const rawLine of match[1].split("\n")) {
    const line = rawLine.replace(/\/\/.*$/, "");
    const m = line.match(/"([^"]+)"/);
    if (m) files.push(m[1]);
  }
  if (files.length === 0) {
    throw new Error(`web-bundle.cjs: empty ${varName} in ${bundlePath}`);
  }
  return files;
}

function readWebAppJS(rootDir = ".") {
  const parts = readBundleManifest(rootDir, "AppJSFiles").map((rel) =>
    fs.readFileSync(path.join(rootDir, "web", rel), "utf8")
  );
  return APP_JS_HEADER + parts.join("") + APP_JS_FOOTER;
}

function readWebAppPanelsJS(rootDir = ".") {
  const parts = readBundleManifest(rootDir, "AppPanelsJSFiles").map((rel) =>
    fs.readFileSync(path.join(rootDir, "web", rel), "utf8")
  );
  return APP_PANELS_JS_HEADER + parts.join("") + APP_PANELS_JS_FOOTER;
}

function readWebAppWorkerJS(rootDir = ".") {
  const parts = readBundleManifest(rootDir, "AppWorkerJSFiles").map((rel) =>
    fs.readFileSync(path.join(rootDir, "web", rel), "utf8")
  );
  return APP_WORKER_JS_HEADER + parts.join("") + APP_WORKER_JS_FOOTER;
}

// VM tests can expose private viewer state at registration, inside its actual closure.
function readWebAppViewerJS(rootDir = ".", probe = "") {
  const parts = readBundleManifest(rootDir, "AppViewerJSFiles").map((rel) =>
    fs.readFileSync(path.join(rootDir, "web", rel), "utf8")
  );
  return APP_VIEWER_JS_HEADER + parts.join("") + probe + APP_VIEWER_JS_FOOTER;
}

function readWebAppProjectsJS(rootDir = ".") {
  const parts = readBundleManifest(rootDir, "AppProjectsJSFiles").map((rel) =>
    fs.readFileSync(path.join(rootDir, "web", rel), "utf8")
  );
  return APP_PROJECTS_JS_HEADER + parts.join("") + APP_PROJECTS_JS_FOOTER;
}

function readWebAppTodayJS(rootDir = ".") {
  const parts = readBundleManifest(rootDir, "AppTodayJSFiles").map((rel) =>
    fs.readFileSync(path.join(rootDir, "web", rel), "utf8")
  );
  return APP_TODAY_JS_HEADER + parts.join("") + APP_TODAY_JS_FOOTER;
}

function readWebAllAppJS(rootDir = ".") {
  return (
    readWebAppJS(rootDir) +
    "\n" +
    readWebAppPanelsJS(rootDir) +
    "\n" +
    readWebAppWorkerJS(rootDir) +
    "\n" +
    readWebAppViewerJS(rootDir) +
    "\n" +
    readWebAppProjectsJS(rootDir) +
    "\n" +
    readWebAppTodayJS(rootDir)
  );
}

// The page as one closure with its worker drawer, file viewer and devices panel inside, in place of the stubs that load them: for
// tests that reach into them.
function readWebInlinedAppJS(rootDir = ".") {
  const read = (rel) => fs.readFileSync(path.join(rootDir, "web", rel), "utf8");
  const lazyOf = {
    "js/11c-devices-updates.js": "js/11p-devices-panel.js", "js/14-files-lightbox.js": "js/14p-file-lightbox.js", "js/18a-worker-drawer-stub.js": "js/18-worker-drawer.js",
  };
  const parts = readBundleManifest(rootDir, "AppJSFiles").map((rel) => {
    if (!lazyOf[rel]) return read(rel);
    const lazy = read(lazyOf[rel]).replace(/\b__S\./g, "");
    const own = new Set([...lazy.matchAll(/^  (?:async function|function|const|let) ([\w$]+)/gm)].map((m) => m[1]));
    return read(rel).replace(/^  function ([\w$]+)\(.*\) \{(?:.*\}|[^]*?\n  \})\n/gm, (src, name) => (own.has(name) ? "" : src)) + lazy;
  });
  return APP_JS_HEADER + parts.join("") + APP_JS_FOOTER;
}

function readWebAppCSS(rootDir = ".") {
  return readBundleManifest(rootDir, "AppCSSFiles")
    .map((rel) => fs.readFileSync(path.join(rootDir, "web", rel), "utf8"))
    .join("");
}

function readWebAsset(filePath) {
  const norm = String(filePath).replace(/\\/g, "/");
  if (norm === "web/app.js" || norm.endsWith("/web/app.js")) {
    return readWebAppJS(path.resolve(path.dirname(filePath), ".."));
  }
  if (norm === "web/app-panels.js" || norm.endsWith("/web/app-panels.js")) {
    return readWebAppPanelsJS(path.resolve(path.dirname(filePath), ".."));
  }
  if (norm === "web/app-worker.js" || norm.endsWith("/web/app-worker.js")) {
    return readWebAppWorkerJS(path.resolve(path.dirname(filePath), ".."));
  }
  if (norm === "web/app-viewer.js" || norm.endsWith("/web/app-viewer.js")) {
    return readWebAppViewerJS(path.resolve(path.dirname(filePath), ".."));
  }
  if (norm === "web/app-projects.js" || norm.endsWith("/web/app-projects.js")) {
    return readWebAppProjectsJS(path.resolve(path.dirname(filePath), ".."));
  }
  if (norm === "web/app-today.js" || norm.endsWith("/web/app-today.js")) {
    return readWebAppTodayJS(path.resolve(path.dirname(filePath), ".."));
  }
  if (norm === "web/app.css" || norm.endsWith("/web/app.css")) {
    return readWebAppCSS(path.resolve(path.dirname(filePath), ".."));
  }
  return fs.readFileSync(filePath, "utf8");
}

module.exports = {
  APP_JS_HEADER,
  APP_JS_FOOTER,
  APP_PANELS_JS_HEADER,
  APP_PANELS_JS_FOOTER,
  APP_WORKER_JS_HEADER,
  APP_WORKER_JS_FOOTER,
  APP_VIEWER_JS_HEADER,
  APP_VIEWER_JS_FOOTER,
  APP_PROJECTS_JS_HEADER,
  APP_PROJECTS_JS_FOOTER,
  APP_TODAY_JS_HEADER,
  APP_TODAY_JS_FOOTER,
  readBundleManifest,
  readWebAppJS,
  readWebAppPanelsJS,
  readWebAppWorkerJS,
  readWebAppViewerJS,
  readWebAppProjectsJS,
  readWebAppTodayJS,
  readWebAllAppJS,
  readWebInlinedAppJS,
  readWebAppCSS,
  readWebAsset,
};

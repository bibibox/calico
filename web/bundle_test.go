package web

import (
	"bytes"
	"compress/gzip"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
)

// Test the page for eager loads without matching file names in the version table.
func indexWithoutAssetTable(html []byte) string {
	return regexp.MustCompile(` data-assets='[^']*'`).ReplaceAllString(string(html), "")
}

func TestAssetVersionsAreIndependent(t *testing.T) {
	t.Parallel()
	files := fstest.MapFS{
		"app.js":          {Data: []byte("boot()")},
		"app.css":         {Data: []byte(".side {display: grid}")},
		"app-projects.js": {Data: []byte("projects()")},
	}
	before := Versions(files)
	files["app.css"].Data = []byte(".side {display: flex}")
	after := Versions(files)
	if before.Build == after.Build || before.For("app.css") == after.For("app.css") {
		t.Fatal("a stylesheet update must invalidate the page and its CSS")
	}
	for _, name := range []string{"app.js", "app-projects.js"} {
		if before.For(name) == "" || before.For(name) != after.For(name) {
			t.Errorf("stylesheet update invalidated %s", name)
		}
	}
}

func TestBundleFSCompliance(t *testing.T) {
	t.Parallel()
	if err := fstest.TestFS(FS, "index.html", "app.js", "app-panels.js", "app-worker.js", "app-viewer.js", "app-projects.js", "app-today.js", "app.css", "i18n.js", "cache.js", "quota.js", "quota.css", "share-card.js", "share-card.css", AppJSFiles[0], AppPanelsJSFiles[0], AppWorkerJSFiles[0], AppViewerJSFiles[0], AppProjectsJSFiles[0], AppCSSFiles[0]); err != nil {
		t.Fatalf("fstest.TestFS(web.FS): %v", err)
	}
}

func TestBundleManifestMatchesEmbeddedDirs(t *testing.T) {
	t.Parallel()
	checkDir := func(dir, ext string, manifest []string) {
		t.Helper()
		entries, err := fs.ReadDir(rawFS, dir)
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", dir, err)
		}
		var disk []string
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ext) {
				continue
			}
			disk = append(disk, dir+"/"+e.Name())
		}
		sort.Strings(disk)
		sortedManifest := append([]string(nil), manifest...)
		sort.Strings(sortedManifest)
		if !reflect.DeepEqual(disk, sortedManifest) {
			t.Fatalf("%s manifest mismatch:\n  manifest=%v\n  embedded=%v", dir, manifest, disk)
		}
	}
	allJSManifest := slices.Concat(AppJSFiles, AppPanelsJSFiles, AppWorkerJSFiles, AppViewerJSFiles, AppTodayJSFiles, AppProjectsJSFiles)
	checkDir("js", ".js", allJSManifest)
	checkDir("css", ".css", AppCSSFiles)

	// Guard against accidentally reintroducing monolith source files in web/.
	for _, legacy := range []string{"app.js", "app-panels.js", "app-worker.js", "app-viewer.js", "app-projects.js", "app-today.js", "app.css"} {
		if _, err := os.Stat(legacy); err == nil {
			t.Fatalf("monolith web/%s must not exist on disk; edit web/js/*.js or web/css/*.css instead", legacy)
		}
	}
}

func TestBundleModulesValidJSAndSyncWithNodeHelper(t *testing.T) {
	t.Parallel()
	// 1. Every individual web/js/*.js module must pass `node --check` and strict parse.
	for _, rel := range slices.Concat(AppJSFiles, AppPanelsJSFiles, AppWorkerJSFiles, AppViewerJSFiles, AppTodayJSFiles, AppProjectsJSFiles) {
		if out, err := runNodeCheck(t, "", rel); err != nil {
			t.Fatalf("node --check web/%s failed: %v\n%s", rel, err, string(out))
		}
	}
	// 2. Assembled bundles must match scripts/web-bundle.cjs byte-for-byte.
	repoRoot := filepath.Join("..")
	checkSync := func(fnName string, want []byte) {
		t.Helper()
		script := `const b = require(process.argv[1]); process.stdout.write(b[process.argv[2]](process.argv[3]));`
		got, err := runNodeScriptOutput(t, "", script, filepath.Join(repoRoot, "scripts", "web-bundle.cjs"), fnName, repoRoot)
		if err != nil {
			t.Fatalf("scripts/web-bundle.cjs %s failed: %v", fnName, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("scripts/web-bundle.cjs %s mismatch vs web.FS (%d vs %d bytes)", fnName, len(got), len(want))
		}
	}
	checkSync("readWebAppJS", AppJS())
	checkSync("readWebAppPanelsJS", AppPanelsJS())
	checkSync("readWebAppWorkerJS", AppWorkerJS())
	checkSync("readWebAppViewerJS", AppViewerJS())
	checkSync("readWebAppProjectsJS", AppProjectsJS())
	checkSync("readWebAppTodayJS", AppTodayJS())
	checkSync("readWebAppCSS", AppCSS())

	// 3. Served virtual app.js and lazy bundles (stripped) must be smaller than source and pass `node --check`.
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"app.js", AppJS()},
		{"app-panels.js", AppPanelsJS()},
		{"app-worker.js", AppWorkerJS()},
		{"app-viewer.js", AppViewerJS()},
		{"app-projects.js", AppProjectsJS()},
		{"app-today.js", AppTodayJS()},
	} {
		servedJS, err := FS.ReadFile(tc.name)
		if err != nil {
			t.Fatalf("FS.ReadFile(%s): %v", tc.name, err)
		}
		if len(servedJS) >= len(tc.raw) {
			t.Fatalf("served %s (%d B) should be smaller than source (%d B)", tc.name, len(servedJS), len(tc.raw))
		}
		tmpJS := filepath.Join(t.TempDir(), "served-"+tc.name)
		if err := os.WriteFile(tmpJS, servedJS, 0o600); err != nil {
			t.Fatalf("write served-%s: %v", tc.name, err)
		}
		if out, err := runNodeCheck(t, "", tmpJS); err != nil {
			t.Fatalf("node --check served %s failed: %v\n%s", tc.name, err, string(out))
		}
	}

	// 4. Served virtual app.css (stripped) must be smaller than source AppCSS() while keeping AppCSS() verbatim.
	servedCSS, err := FS.ReadFile("app.css")
	if err != nil {
		t.Fatalf("FS.ReadFile(app.css): %v", err)
	}
	if len(servedCSS) >= len(AppCSS()) {
		t.Fatalf("served app.css (%d B) should be smaller than source AppCSS() (%d B)", len(servedCSS), len(AppCSS()))
	}
	directServedCSS, err := AssembleServedAppCSS(rawFS)
	if err != nil {
		t.Fatalf("AssembleServedAppCSS(rawFS): %v", err)
	}
	if !bytes.Equal(servedCSS, directServedCSS) {
		t.Fatalf("FS.ReadFile(app.css) mismatch vs AssembleServedAppCSS(rawFS)")
	}

	// 5. Served virtual index.html must be smaller than raw index.html and preserve raw-text tags verbatim.
	rawHTML, err := rawFS.ReadFile("index.html")
	if err != nil {
		t.Fatalf("rawFS.ReadFile(index.html): %v", err)
	}
	servedHTML, err := FS.ReadFile("index.html")
	if err != nil {
		t.Fatalf("FS.ReadFile(index.html): %v", err)
	}
	if len(servedHTML) >= len(rawHTML) {
		t.Fatalf("served index.html (%d B) should be smaller than raw index.html (%d B)", len(servedHTML), len(rawHTML))
	}
	if bytes.Contains(servedHTML, []byte("<!--")) {
		t.Fatalf("served index.html should strip HTML comments")
	}
	for _, tag := range []string{"script", "style", "pre", "textarea"} {
		blockRe := regexp.MustCompile(`(?is)<` + tag + `\b[^>]*>(.*?)</` + tag + `>`)
		rawBlocks := blockRe.FindAllSubmatch(rawHTML, -1)
		srvBlocks := blockRe.FindAllSubmatch(servedHTML, -1)
		if len(rawBlocks) != len(srvBlocks) {
			t.Fatalf("served index.html <%s> count = %d, want %d", tag, len(srvBlocks), len(rawBlocks))
		}
		for idx := range rawBlocks {
			if !bytes.Equal(rawBlocks[idx][1], srvBlocks[idx][1]) {
				t.Fatalf("served index.html altered <%s>[%d] inline content", tag, idx)
			}
		}
	}
}

func TestStripJSCommentLinesEdgeCases(t *testing.T) {
	t.Parallel()

	sample := strings.Join([]string{
		"  // standalone comment line",
		"  /* standalone",
		"     multiline block comment */",
		"  const urls = [",
		`    "https://example.com/a//b/*not-comment*/", // double-quoted URL`,
		`    'http://127.0.0.1:7788/x//y/*keep*/', /* trailing block */`,
		`    "escaped \" // still string /* still */",`,
		`    'it\'s // ok /* ok */',`,
		"    \"multi \\\n      indented // keep\",",
		"    \"crlf \\\r\n      indented // keep-crlf\",",
		"  ];",
		"  /* leading inline */ const leadVal = (a, /* mid */ b) => a + b;",
		"  const tpl = `line1 // keep",
		"    indented /* keep */ https://example.org",
		"    \\`escaped\\` \\${notExpr}",
		"    ${ (() => {",
		"      const x = 1; // comment inside template expr",
		"      /* block inside expr */",
		"      return `nested ${x + 2 /* inline */} // keep-nested`;",
		"    })() }`;",
		"  function regexAndDiv(s, obj, a, b, c) {",
		"    const r1 = /https?:\\/\\/example\\.com\\/\\*foo\\*\\//gi; // regex with URL & /*",
		"    const r2 = /[/'\"`*]/g; // char class with slash and quotes",
		"    const r3 = /[\\]/]+/g; // escaped bracket in char class",
		"    let hit = false;",
		"    if (a > 0 && (a + b) / 2 > 0) hit = /https?:\\/\\//.test(s); // cond div + regex",
		"    while (false) /never\\/\\//.test(s);",
		"    const d1 = a / b / c; // chained division",
		"    const d2 = obj.return / 2; // keyword property division",
		"    const d3 = obj?.in / 2; // optional chain keyword property division",
		"    let n = 10;",
		"    const d4 = n++ / 2; // postfix ++ division",
		"    const d5 = [8][0] / 2; // bracket division",
		"    const sum = a+/*no-merge*/+b;",
		"    const sub = a - -b;",
		"    const tern = a > 0 ? .5 : 1;",
		"    const contLogic = a > 0",
		"      && b > 0",
		"      || c > 0",
		"      ? a",
		"      : b;",
		"    const arrowNl = (x) =>",
		"      x + 1;",
		"    const cmpHtml = a < !b;",
		"    let dec = 3; const decCmp = dec-- > 0;",
		"    const retRe = (() => { return /ab\\/c/.test('ab/c'); })();",
		"    return { r1: r1.test(s), r2: r2.test('/'), r3: r3.test(']/'), hit, d1, d2, d3, d4, d5, sum, sub, tern, contLogic, arrow: arrowNl(4), cmpHtml, decCmp, retRe };",
		"  }",
		"  function asiMultilineBlock() {",
		"    return /*",
		"      multiline block triggers ASI",
		"    */ 99;",
		"  }",
		"  function inlineReturn() {",
		"    return/*inline*/7;",
		"  }",
		"  function emptyStmtAndCtrl(a) {",
		"    if (a) ;",
		"    if (a) {",
		"      return \"ok\";",
		"    } else {",
		"      return 'no';",
		"    }",
		"  }",
		"  class Priv {",
		"    #return = 6;",
		"    half() { return this.#return / 2; /* private field division */ }",
		"    true() { return true; }",
		"  }",
		"  function boolFoldingEdgeCases(a, b) {",
		"    const obj = { true: 1, false: 2, ok: true, no: false };",
		"    const ternary = a ? true : false;",
		"    const ltBool = a < true;",
		"    const proto = true.toString() + ':' + false['toString']();",
		"    const pow = true ** 2;",
		"    let sw = 0;",
		"    switch (b) { case true: sw = 1; break; case false: sw = 2; break; }",
		"    return { k1: obj.true, k2: obj?.false, ok: obj.ok, no: obj.no, ternary, ltBool, proto, pow, sw, m: new Priv().true(), arr: [true, false], not: !true, eq: a === false };",
		"  }",
	}, "\n")

	stripped := stripJSCommentLines([]byte(sample))
	outStr := string(stripped)

	// Stripped output must remove all real comments and leading code indentation.
	for _, gone := range []string{
		"standalone comment line",
		"multiline block comment",
		"double-quoted URL",
		"trailing block",
		"comment inside template expr",
		"block inside expr",
		"cond div + regex",
		"chained division",
		"keyword property division",
		"optional chain keyword property division",
		"postfix ++ division",
		"bracket division",
		"no-merge",
		"multiline block triggers ASI",
		"private field division",
	} {
		if strings.Contains(outStr, gone) {
			t.Fatalf("stripped JS still contains comment %q:\n%s", gone, outStr)
		}
	}

	// Stripped output must preserve URLs, literal comments, regexes, and multiline string/template indentation.
	for _, keep := range []string{
		`"https://example.com/a//b/*not-comment*/"`,
		`'http://127.0.0.1:7788/x//y/*keep*/'`,
		"\"multi \\\n      indented // keep\"",
		"\"crlf \\\r\n      indented // keep-crlf\"",
		"    indented /* keep */ https://example.org",
		"// keep-nested",
		`/https?:\/\/example\.com\/\*foo\*\//gi`,
		`/[/'` + "\"`*]/g",
		`/[\]/]+/g`,
		"return 7",
		"a+ +b;",
		"{true:1,false:2,ok:!0,no:!1}",
		"true.toString()",
		"false['toString']()",
		"true**2",
		"obj.true",
		"obj?.false",
		"return!0",
		"case!0:",
		"case!1:",
	} {
		if !strings.Contains(outStr, keep) {
			t.Fatalf("stripped JS lost literal/token %q:\n%s", keep, outStr)
		}
	}

	// Verify both original and stripped JS pass `node --check` and produce byte-identical runtime JSON.
	tmpDir := t.TempDir()
	origPath := filepath.Join(tmpDir, "orig.js")
	strippedPath := filepath.Join(tmpDir, "stripped.js")
	if err := os.WriteFile(origPath, []byte(sample), 0o600); err != nil {
		t.Fatalf("write orig.js: %v", err)
	}
	if err := os.WriteFile(strippedPath, stripped, 0o600); err != nil {
		t.Fatalf("write stripped.js: %v", err)
	}
	if out, err := runNodeCheck(t, "", strippedPath); err != nil {
		t.Fatalf("node --check stripped JS failed: %v\n%s\n--- stripped ---\n%s", err, string(out), outStr)
	}

	evalDriver := `
const fs = require("fs");
const vm = require("vm");
function run(file) {
  const code = fs.readFileSync(file, "utf8") + "\nJSON.stringify({ urls, tpl, lead: leadVal(3, 4), res: regexAndDiv('https://example.com/*foo*/', { return: 8, in: 6 }, 12, 4, 2), asi: asiMultilineBlock() === undefined, inline: inlineReturn(), priv: new Priv().half(), bools: boolFoldingEdgeCases(0, true) });";
  return vm.runInNewContext(code, {}, { filename: file });
}
const a = run(process.argv[1]);
const b = run(process.argv[2]);
if (a !== b) {
  console.error("MISMATCH:\norig:    " + a + "\nstripped:" + b);
  process.exit(1);
}
process.stdout.write(b);
`
	evalOut, err := runNodeScriptOutput(t, "", evalDriver, origPath, strippedPath)
	if err != nil {
		t.Fatalf("runtime equivalence check failed: %v\n%s", err, string(evalOut))
	}
	if !strings.Contains(string(evalOut), `"asi":true`) || !strings.Contains(string(evalOut), `"inline":7`) || !strings.Contains(string(evalOut), `"priv":3`) {
		t.Fatalf("unexpected runtime evaluation payload: %s", string(evalOut))
	}
}

func TestStripServedCSSEdgeCases(t *testing.T) {
	t.Parallel()

	src := `
/* Top banner comment
   spanning multiple lines */
:root {
  --empty: ;
  --col: 720px;
}

.card > .body {
  width: calc((100% - var(--col)) / 2 + 12px);
  margin: calc(10px /* inline comment */ + 20px) clamp(8px, 2vw + 4px, 24px);
  border: 1px/*token-sep*/solid var(--line);
  content: "/* keep comment */  two  spaces \"quoted\"";
  background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg'%3E/*keep*/%3C/svg%3E");
  mask-image: url( /assets/icon.svg );
}

.a/*no-descendant*/.b,
#v-calico :is(.re-topic, .re-who) {
  transform: translateX(10px) scale(0.95);
}

@media screen and (min-width: 760px) and (hover: hover) {
  @supports not (selector(:has(*))) {
    .a + .b { color: red !important; }
  }
}
`
	got := string(stripServedCSS([]byte(src)))

	for _, gone := range []string{"Top banner comment", "inline comment", "token-sep", "no-descendant"} {
		if strings.Contains(got, gone) {
			t.Fatalf("stripped CSS still contains comment %q:\n%s", gone, got)
		}
	}

	for _, want := range []string{
		"--empty: ;",
		"width:calc((100% - var(--col)) / 2 + 12px);",
		"margin:calc(10px + 20px) clamp(8px,2vw + 4px,24px);",
		"border:1px solid var(--line);",
		`content:"/* keep comment */  two  spaces \"quoted\"";`,
		`background-image:url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg'%3E/*keep*/%3C/svg%3E");`,
		"mask-image:url(/assets/icon.svg)}",
		".a.b,#v-calico :is(.re-topic,.re-who){transform:translateX(10px) scale(0.95)}",
		"@media screen and (min-width:760px) and (hover:hover){@supports not (selector(:has(*))){.a + .b{color:red!important}}}",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("stripped CSS missing expected fragment %q\ngot:\n%s", want, got)
		}
	}
}

func TestStripServedHTMLEdgeCases(t *testing.T) {
	t.Parallel()

	src := strings.Join([]string{
		"<!doctype html>",
		"<html>",
		"  <!-- top comment -->",
		"  <head>",
		"    <style>",
		"      /* keep inline style indent & comment */",
		"      body { margin: 0; }",
		"    </style>",
		"    <script>",
		"      // keep inline script comment & indent",
		"      const x = \"<!-- not an HTML comment -->\";",
		"    </script>",
		"  </head>",
		"  <body>",
		"    <!-- multiline",
		"         comment -->",
		`    <div title="a > b" data-note="<!-- keep attr -->">`,
		"      <span>1 < 2</span><!-- inline comment --><span>3</span>",
		"      <pre>",
		"        keep pre indentation",
		"",
		"        and blank lines",
		"      </pre>",
		"      <textarea>  keep textarea  </textarea>",
		"    </div>",
		"  </body>",
		"</html>",
	}, "\n")

	got := string(stripServedHTML([]byte(src)))

	for _, gone := range []string{"top comment", "multiline\n", "inline comment"} {
		if strings.Contains(got, gone) {
			t.Fatalf("stripped HTML still contains comment %q:\n%s", gone, got)
		}
	}

	for _, want := range []string{
		"      /* keep inline style indent & comment */\n      body { margin: 0; }\n",
		"      // keep inline script comment & indent\n      const x = \"<!-- not an HTML comment -->\";\n",
		`<div title="a > b" data-note="<!-- keep attr -->">`,
		"<span>1 < 2</span><span>3</span>",
		"<pre>\n        keep pre indentation\n\n        and blank lines\n      </pre>",
		"<textarea>  keep textarea  </textarea>",
		"\n<body>\n<div",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("stripped HTML missing expected fragment %q\ngot:\n%s", want, got)
		}
	}
}

func gzipLen(data []byte) int {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(data)
	_ = zw.Close()
	return buf.Len()
}

func TestServedExtraAssetsStrippedAndEquivalent(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	jsAssets := []string{"i18n.js", "quota.js", "cache.js", "share-card.js"}
	var totalRaw, totalServed, totalRawGz, totalServedGz int
	for _, name := range jsAssets {
		raw, err := rawFS.ReadFile(name)
		if err != nil {
			t.Fatalf("rawFS.ReadFile(%s): %v", name, err)
		}
		served, err := FS.ReadFile(name)
		if err != nil {
			t.Fatalf("FS.ReadFile(%s): %v", name, err)
		}
		if len(served) >= len(raw) {
			t.Fatalf("served %s (%d B) must be smaller than raw (%d B)", name, len(served), len(raw))
		}
		fi, err := fs.Stat(FS, name)
		if err != nil || fi.Size() != int64(len(served)) {
			t.Fatalf("Stat(%s) size=%d err=%v, want %d", name, fi.Size(), err, len(served))
		}
		outPath := filepath.Join(tmpDir, "served-"+name)
		if err := os.WriteFile(outPath, served, 0o600); err != nil {
			t.Fatalf("write %s: %v", outPath, err)
		}
		if out, err := runNodeCheck(t, "", outPath); err != nil {
			t.Fatalf("node --check served %s failed: %v\n%s", name, err, string(out))
		}
		rawGz, srvGz := gzipLen(raw), gzipLen(served)
		totalRaw += len(raw)
		totalServed += len(served)
		totalRawGz += rawGz
		totalServedGz += srvGz
		t.Logf("asset %-10s raw=%dB -> %dB (-%.1f%%) | gz=%dB -> %dB (-%.1f%%)",
			name, len(raw), len(served), float64(len(raw)-len(served))*100/float64(len(raw)),
			rawGz, srvGz, float64(rawGz-srvGz)*100/float64(rawGz))
	}

	// Verify stripped i18n.js produces 100% byte-identical translation dictionaries and runtime behavior.
	rawI18nPath := filepath.Join(tmpDir, "raw-i18n.js")
	rawI18n, _ := rawFS.ReadFile("i18n.js")
	if err := os.WriteFile(rawI18nPath, rawI18n, 0o600); err != nil {
		t.Fatalf("write raw-i18n.js: %v", err)
	}
	i18nEquivDriver := `
const fs = require("fs");
const vm = require("vm");
function loadDict(file) {
  const ctx = {
    window: null,
    document: { documentElement: { lang: "", dataset: {}, setAttribute() {} }, querySelectorAll: () => [] },
    localStorage: { getItem: () => null, setItem() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"] },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.runInNewContext(fs.readFileSync(file, "utf8"), ctx, { filename: file });
  const I = ctx.CalicoI18n;
  if (!I || !I.D || !I.D.zh || !I.D.en) throw new Error("missing CalicoI18n in " + file);
  return JSON.stringify({ zh: I.D.zh, en: I.D.en, sampleZh: I.t("common.cancel"), sampleEn: I.D.en["common.cancel"] });
}
const a = loadDict(process.argv[1]);
const b = loadDict(process.argv[2]);
if (a !== b) {
  console.error("i18n mismatch");
  process.exit(1);
}
process.stdout.write("OK:" + a.length);
`
	// English, served apart, loads on top.
	en, err := FS.ReadFile("i18n-en.js")
	if err != nil {
		t.Fatal(err)
	}
	core, _ := FS.ReadFile("i18n.js")
	if bytes.Contains(core, []byte(`"common.cancel":"Cancel"`)) || !bytes.Contains(en, []byte(`"common.cancel":"Cancel"`)) {
		t.Fatal("the English dictionary belongs in i18n-en.js alone")
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "both.js"), slices.Concat(core, en), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runNodeScriptOutput(t, "", i18nEquivDriver, rawI18nPath, filepath.Join(tmpDir, "both.js")); err != nil {
		t.Fatalf("i18n.js runtime equivalence failed: %v\n%s", err, string(out))
	}

	// Verify stripped quota.css and share-card.css are smaller, comment-free, and preserve key rules.
	for _, cssName := range []string{"quota.css", "share-card.css"} {
		rawCSS, err := rawFS.ReadFile(cssName)
		if err != nil {
			t.Fatalf("rawFS.ReadFile(%s): %v", cssName, err)
		}
		srvCSS, err := FS.ReadFile(cssName)
		if err != nil {
			t.Fatalf("FS.ReadFile(%s): %v", cssName, err)
		}
		if len(srvCSS) >= len(rawCSS) {
			t.Fatalf("served %s (%d B) must be smaller than raw (%d B)", cssName, len(srvCSS), len(rawCSS))
		}
		fi, err := fs.Stat(FS, cssName)
		if err != nil || fi.Size() != int64(len(srvCSS)) {
			t.Fatalf("Stat(%s) size=%d err=%v, want %d", cssName, fi.Size(), err, len(srvCSS))
		}
		if bytes.Contains(srvCSS, []byte("/*")) {
			t.Fatalf("served %s must strip CSS block comments", cssName)
		}
		rawGz, srvGz := gzipLen(rawCSS), gzipLen(srvCSS)
		totalRaw += len(rawCSS)
		totalServed += len(srvCSS)
		totalRawGz += rawGz
		totalServedGz += srvGz
		t.Logf("asset %-14s raw=%dB -> %dB (-%.1f%%) | gz=%dB -> %dB (-%.1f%%)",
			cssName, len(rawCSS), len(srvCSS), float64(len(rawCSS)-len(srvCSS))*100/float64(len(rawCSS)),
			rawGz, srvGz, float64(rawGz-srvGz)*100/float64(rawGz))
	}
	t.Logf("TOTAL 6 assets   raw=%dB -> %dB (-%.1f%%) | gz=%dB -> %dB (-%.1f%%)",
		totalRaw, totalServed, float64(totalRaw-totalServed)*100/float64(totalRaw),
		totalRawGz, totalServedGz, float64(totalRawGz-totalServedGz)*100/float64(totalRawGz))
}

// Calico's first-screen measure, the same as TestSubtleLayeredDatesUIAndBoundaries: the served gzip of the
// page and the scripts it runs before first paint. What loads later never counts here: the app-*.js bundles
// (drawers, viewer, settings, devices, project details), quota.js, and i18n-en.js, which pages in English add.
var firstScreenFiles = []string{"index.html", "i18n.js", "cache.js", "app.js"}

// The same ceiling applies to both best compression and the default wire encoding.
const firstScreenGzipBudgetKiB = 752

func TestFirstScreenGzipBudget(t *testing.T) {
	t.Parallel()
	gzLen := func(b []byte, level int) int {
		var buf bytes.Buffer
		zw, err := gzip.NewWriterLevel(&buf, level)
		if err != nil {
			t.Fatalf("NewWriterLevel(%d): %v", level, err)
		}
		if _, err := zw.Write(b); err != nil {
			t.Fatalf("gzip write: %v", err)
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("gzip close: %v", err)
		}
		return buf.Len()
	}
	var totalBest, totalDef int
	for _, name := range firstScreenFiles {
		b, err := ReadServed(FS, name)
		if err != nil {
			t.Fatalf("ReadServed(%s): %v", name, err)
		}
		best, def := gzLen(b, gzip.BestCompression), gzLen(b, gzip.DefaultCompression)
		totalBest += best
		totalDef += def
		t.Logf("first %-22s raw=%7d B | gzBest=%7.2f KiB | gzDef=%7.2f KiB", name, len(b), float64(best)/1024, float64(def)/1024)
	}
	for _, lazy := range []string{"app-panels.js", "app-worker.js", "app-viewer.js", "app-projects.js", "app-today.js", "quota.js"} {
		b, err := ReadServed(FS, lazy)
		if err != nil {
			t.Fatalf("ReadServed(%s): %v", lazy, err)
		}
		t.Logf("lazy   %-22s raw=%7d B | gzBest=%7.2f KiB", lazy, len(b), float64(gzLen(b, gzip.BestCompression))/1024)
	}
	t.Logf("FIRST SCREEN TOTAL: gzBest=%.2f KiB (headroom vs %d: %.2f KiB) | gzDef=%.2f KiB",
		float64(totalBest)/1024, firstScreenGzipBudgetKiB, firstScreenGzipBudgetKiB-float64(totalBest)/1024, float64(totalDef)/1024)
	if totalBest > firstScreenGzipBudgetKiB*1024 {
		t.Fatalf("first-screen served gzip (BestCompression) = %.2f KiB, want <= %d KiB", float64(totalBest)/1024, firstScreenGzipBudgetKiB)
	}
}

func TestTxFallbackBoundaries(t *testing.T) {
	t.Parallel()
	const src = `tx("k","a\"b");ctx("k","a");$tx("k","a");obj.tx("k","a")
 tx("k","a"),tx("k","b");tx("k", "c");tx("k","d",{v:tx("k","e")})
tx("k","f",tx("k","g"))`
	// The first match consumes its final comma. An adjacent nested tx has no
	// remaining boundary byte, as in the original non-overlapping regexp scan.
	const want = `tx("k");ctx("k","a");$tx("k","a");obj.tx("k","a")
 tx("k"),tx("k");tx("k", "c");tx("k","",{v:tx("k")})
tx("k","",tx("k","g"))`
	if got := string(dropTxFallbacks([]byte(src), map[string]bool{"k": true})); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// The served scripts and page leave out Chinese that i18n.js has under the same key: what tx gives and what the page
// shows stay the same in both languages. Anything else in quotes is left alone.
func TestServedFilesLeaveTextToTheDictionary(t *testing.T) {
	t.Parallel()
	dict, err := rawFS.ReadFile("i18n.js")
	if err != nil {
		t.Fatal(err)
	}
	zh := zhKeys(dict)
	if len(zh) < 3000 || zh["Weekly"] || zh["周额度"] {
		t.Fatalf("%d keys, the Chinese dictionary's alone wanted", len(zh))
	}
	const hint = `<div class="muted" data-i18n="ext.resumeOnSend" hidden>发送时自动恢复原会话</div>`
	const keep = `<span data-i18n="no.such.key">说明</span><button data-i18n="common.retry"><b>重试</b></button>`
	if got := string(dropI18nAttrs([]byte(hint+keep), zh)); got != strings.Replace(hint, "发送时自动恢复原会话", "", 1)+keep {
		t.Fatalf("static labels: %s", got)
	}
	src := `out.push(tx("common.retry", "重试"), tx("side.unreadCount", "{n} 条未读", { n: 6 }), tx("common.retry", "另一种写法"));
out.push(tx("no.such.key", "自己的 \"文案\""), obj.tx("common.retry", "重试"), 'tx("no.such.key","重试")', tx("no.such.key", "{n} 个", { n: tx("common.retry", "重试") }));
`
	served := string(dropTxFallbacks(stripJSCommentLines([]byte(src)), zh))
	want := `out.push(tx("common.retry"),tx("side.unreadCount","",{n:6}),tx("common.retry"));out.push(tx("no.such.key","自己的 \"文案\""),obj.tx("common.retry","重试"),'tx("no.such.key","重试")',tx("no.such.key","{n} 个",{n:tx("common.retry")}));` + "\n"
	if served != want {
		t.Fatalf("got  %swant %s", served, want)
	}
	raw, _ := rawFS.ReadFile("index.html")
	page, _ := FS.ReadFile("index.html")
	core, _ := FS.ReadFile("i18n.js")
	en, _ := FS.ReadFile("i18n-en.js")
	app, _ := FS.ReadFile("app.js")
	if left := txFallback.FindAllSubmatch(app, -1); len(left) > 0 {
		for _, m := range left {
			if zh[string(m[2])] && string(m[3]) == ")" {
				t.Fatalf("app.js still carries the text of %s", m[2])
			}
		}
	}
	dir := t.TempDir()
	for name, b := range map[string][]byte{"i18n.js": slices.Concat(core, en), "raw.js": stripJSCommentLines([]byte(src)), "served.js": []byte(served), "raw.html": stripServedHTML(raw), "served.html": page} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := `
const assert = require("node:assert/strict"), fs = require("node:fs"), vm = require("node:vm"), path = require("node:path");
const read = (f) => fs.readFileSync(path.join(process.argv[1], f), "utf8");
// Every element of the page that names a key, with what it shows once the dictionary is applied.
const elements = (html) => [...html.replace(/<(script|style)\b[^]*?<\/\1>/g, "").matchAll(/<([a-z][\w-]*)((?:[^>"]|"[^"]*")*)>/g)].filter((m) => m[2].includes(" data-i18n")).map((m) => {
  const at = new Map([...m[2].matchAll(/ ([\w-]+)(?:="([^"]*)")?/g)].map((a) => [a[1], a[2] ?? ""]));
  return { at, dataset: {}, tagName: m[1].toUpperCase(), getAttribute: (k) => at.get(k) ?? null, setAttribute: (k, v) => at.set(k, v), set title(v) { at.set("title", v); }, querySelector: () => null, childNodes: [], insertBefore() {}, prepend() {} };
});
for (const lang of ["zh", "en"]) {
  const run = (file) => {
    const ctx = vm.createContext({ document: { write() {}, documentElement: { lang: "", dataset: {}, setAttribute() {} }, querySelectorAll: () => [] }, localStorage: { getItem: () => null, setItem() {} }, navigator: { language: lang, languages: [lang] } });
    ctx.window = ctx.globalThis = ctx;
    vm.runInContext(read("i18n.js"), ctx);
    ctx.CalicoI18n.setLang(lang, { persist: false });
    ctx.out = [];
    vm.runInContext('const tx=(k,zh,v)=>window.CalicoI18n.t(k,v,zh);const obj={tx:(k,zh)=>k+zh};' + read(file), ctx);
    return { out: ctx.out, i18n: ctx.CalicoI18n };
  };
  const a = run("raw.js"), b = run("served.js");
  assert.deepEqual([...b.out], [...a.out], lang);
  const page = (file) => {
    const all = elements(read(file)), attrs = (n) => ["title", "aria-label", "placeholder"].map((k) => n.at.get(k) ?? null);
    for (const [d, k] of [["data-i18n-title", "title"], ["data-i18n-aria", "aria-label"], ["data-i18n-placeholder", "placeholder"]]) for (const n of all) if (n.at.has(d)) n.at.set(k, a.i18n.t(n.at.get(d)));
    return all.map(attrs);
  };
  const before = page("raw.html"), after = page("served.html");
  assert.ok(before.length > 200);
  assert.deepEqual(after, before, "page in " + lang);
}
process.stdout.write("ok");
`
	if out, err := runNodeScript(t, "", script, dir); err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("served text: %v\n%s", err, out)
	}
	if bytes.Contains(raw, []byte("<template")) {
		t.Fatal("i18n.js does not reach into a <template>: keep its titles in dropI18nAttrs")
	}
}

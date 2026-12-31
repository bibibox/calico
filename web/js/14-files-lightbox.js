  const HL_MAX_BYTES = 200 * 1024, HL_MAX_LINES = 5000;
  const LANG_LABELS = {
    go: "Go", py: "Python", js: "JavaScript", ts: "TypeScript", jsx: "JSX", tsx: "TSX",
    sql: "SQL", json: "JSON", yaml: "YAML", sh: "Shell", html: "HTML", xml: "XML",
    css: "CSS", md: "Markdown", diff: "Diff", rust: "Rust", java: "Java",
    c: "C", cpp: "C++", toml: "TOML", dockerfile: "Dockerfile", makefile: "Makefile",
  };
  const EXT_LANG = {
    go: "go", py: "py", pyi: "py", pyw: "py",
    js: "js", mjs: "js", cjs: "js", ts: "ts", mts: "ts", cts: "ts", jsx: "jsx", tsx: "tsx",
    sql: "sql", json: "json", jsonl: "json", jsonc: "json", webmanifest: "json",
    yaml: "yaml", yml: "yaml", sh: "sh", bash: "sh", zsh: "sh",
    html: "html", htm: "html", vue: "html", svelte: "html",
    xml: "xml", svg: "xml", plist: "xml", xhtml: "xml",
    css: "css", scss: "css", less: "css", md: "md", markdown: "md", mdx: "md",
    diff: "diff", patch: "diff", rs: "rust", java: "java", kt: "java", kts: "java",
    c: "c", h: "c", cc: "cpp", cpp: "cpp", cxx: "cpp", hpp: "cpp", hh: "cpp", proto: "cpp",
    toml: "toml", ini: "toml", cfg: "toml", conf: "toml",
    dockerfile: "dockerfile", mk: "makefile",
  };
  const FENCE_LANG = {
    ...EXT_LANG,
    golang: "go", gomod: "go", python: "py", python3: "py",
    javascript: "js", node: "js", typescript: "ts",
    mysql: "sql", postgres: "sql", postgresql: "sql", sqlite: "sql", hive: "sql", sparksql: "sql", plsql: "sql",
    json5: "json", shell: "sh", console: "sh", env: "sh",
    rust: "rust", kotlin: "java", "c++": "cpp", protobuf: "cpp",
    docker: "dockerfile", makefile: "makefile", make: "makefile",
  };
  function detectCodeLang(raw, byPath = false) {
    if (!raw) return null;
    let id = "";
    if (byPath) {
      const name = String(raw).split("/").pop() || "", low = name.toLowerCase();
      if (low === "dockerfile" || low.startsWith("dockerfile.") || low === "containerfile") id = "dockerfile";
      else if (low === "makefile" || low === "gnumakefile" || low === "justfile") id = "makefile";
      else if (low === "go.mod" || low === "go.sum") id = "go";
      else if (/^\.(?:bashrc|bash_profile|zshrc|profile|env)(?:\..+)?$/.test(low) || low === ".gitignore" || low === ".dockerignore") id = "sh";
      else if (low.includes(".")) id = EXT_LANG[low.split(".").pop()] || "";
    } else {
      const tag = String(raw).trim().split(/[\s{:]/)[0].toLowerCase().replace(/^language-/, "");
      id = FENCE_LANG[tag] || "";
    }
    return id && LANG_LABELS[id] ? { id, label: LANG_LABELS[id] } : null;
  }
  const wset = (s) => new Set(s.trim().split(/\s+/));
  function wordCls(kw, ty, cn, { ci = false, pascal = true, calls = true } = {}) {
    const kS = wset(kw), tS = ty ? wset(ty) : null, cS = cn ? wset(cn) : null;
    return (tok, src, idx) => {
      const w = ci ? tok.toLowerCase() : tok;
      if (kS.has(w)) return "k";
      if (cS?.has(w)) return "n";
      if (tS?.has(w)) return "ty";
      if (calls) {
        let j = idx + tok.length;
        while (j < src.length && (src[j] === " " || src[j] === "\t")) j++;
        if (src[j] === "(") return "fn";
      }
      if (pascal && /^[A-Z][A-Za-z0-9_]*$/.test(tok)) return "ty";
      return "";
    };
  }
  function compileRules(rules, flags = "gm") {
    return { re: new RegExp(rules.map((r) => "(" + r.pat + ")").join("|"), flags), rules };
  }
  function scanCompiled(src, { re, rules }) {
    let out = "", pos = 0;
    for (const m of src.matchAll(re)) {
      if (m.index > pos) out += esc(src.slice(pos, m.index));
      const tok = m[0];
      if (!tok) continue;
      let g = 0;
      while (g < rules.length && m[g + 1] === undefined) g++;
      const r = rules[g];
      if (r?.html) {
        out += r.html(tok, src, m.index);
      } else {
        const cls = typeof r?.cls === "function" ? r.cls(tok, src, m.index) : r?.cls;
        out += cls ? `<span class="hl-${cls}">${esc(tok)}</span>` : esc(tok);
      }
      pos = m.index + tok.length;
    }
    if (pos < src.length) out += esc(src.slice(pos));
    return out;
  }
  const P_CL = "//[^\\n]*", P_CB = "\\/\\*[\\s\\S]*?(?:\\*\\/|$)", P_HASH = "#[^\\n]*";
  const P_DQ = '"(?:\\\\[\\s\\S]|[^"\\\\\\n])*"?', P_SQ = "'(?:\\\\[\\s\\S]|[^'\\\\\\n])*'?", P_TPL = "`(?:\\\\[\\s\\S]|[^`\\\\])*`?";
  const P_NUM = "-?\\b(?:0[xX][0-9a-fA-F_]+|0[bBoO][0-9_]+|\\d[\\d_]*(?:\\.[\\d_]+)?(?:[eE][+-]?\\d+)?i?)\\b";
  const P_ID = "[A-Za-z_$][\\w$]*";
  const leadHash = (t) => (t[0] === "#" ? `<span class="hl-c">${esc(t)}</span>` : esc(t[0]) + `<span class="hl-c">${esc(t.slice(1))}</span>`);
  const TAG_SUB = compileRules([
    { pat: "^<\\/?[A-Za-z][\\w:-]*", cls: "ty" },
    { pat: "\\/?>|<\\?[\\w:-]*|\\?>", cls: "ty" },
    { pat: '"[^"]*"|\'[^\']*\'', cls: "s" },
    { pat: "[\\w:-]+(?=\\s*=)", cls: "pr" },
    { pat: "[\\w:-]+", cls: "pr" },
  ]);
  const hlTag = (t) => scanCompiled(t, TAG_SUB);
  const GRAMMARS = {};
  function getGrammar(id) {
    if (GRAMMARS[id]) return GRAMMARS[id];
    let rules = null, flags = "gm";
    const jsWords = wordCls(
      "as async await break case catch class const continue debugger default delete do else enum export extends finally for from function get if implements import in instanceof interface keyof let namespace new of private protected public readonly return satisfies set static super switch throw try type typeof var void while yield",
      "any bigint boolean never number object string symbol unknown Promise Map Set Array Record Partial Omit Pick Readonly",
      "true false null undefined NaN Infinity this"
    );
    switch (id) {
      case "go":
        rules = [
          { pat: P_CL, cls: "c" }, { pat: P_CB, cls: "c" },
          { pat: "`[^`]*`?", cls: "s" }, { pat: P_DQ, cls: "s" }, { pat: P_SQ, cls: "s" },
          { pat: P_NUM, cls: "n" },
          { pat: P_ID, cls: wordCls(
            "break case chan const continue default defer else fallthrough for func go goto if import interface map package range return select struct switch type var module require replace exclude",
            "any bool byte comparable complex64 complex128 error float32 float64 int int8 int16 int32 int64 rune string uint uint8 uint16 uint32 uint64 uintptr",
            "true false nil iota"
          ) },
        ];
        break;
      case "py":
        rules = [
          { pat: P_HASH, cls: "c" },
          { pat: '(?:[fFrRbBuU]{1,2})?(?:"""[\\s\\S]*?(?:"""|$)|\'\'\'[\\s\\S]*?(?:\'\'\'|$))', cls: "s" },
          { pat: "(?:[fFrRbBuU]{1,2})?(?:" + P_DQ + "|" + P_SQ + ")", cls: "s" },
          { pat: "@[A-Za-z_][\\w.]*", cls: "m" },
          { pat: P_NUM, cls: "n" },
          { pat: "[A-Za-z_][\\w]*", cls: wordCls(
            "and as assert async await break case class continue def del elif else except finally for from global if import in is lambda match nonlocal not or pass raise return try while with yield",
            "bool bytes callable dict float frozenset int list object set slice str tuple type Exception ValueError TypeError KeyError RuntimeError OSError",
            "True False None self cls"
          ) },
        ];
        break;
      case "js": case "ts": case "jsx": case "tsx":
        rules = [
          { pat: P_CL, cls: "c" }, { pat: P_CB, cls: "c" },
          { pat: P_TPL, cls: "s" }, { pat: P_DQ, cls: "s" }, { pat: P_SQ, cls: "s" },
          ...(id === "jsx" || id === "tsx" ? [{ pat: "<\\/?[A-Za-z][\\w.]*(?=\\s|\\/|\\>)", cls: "ty" }] : []),
          { pat: "@[A-Za-z_$][\\w$.]*", cls: "m" },
          { pat: P_NUM, cls: "n" },
          { pat: P_ID, cls: jsWords },
        ];
        break;
      case "sql":
        rules = [
          { pat: "--[^\\n]*", cls: "c" }, { pat: P_CB, cls: "c" },
          { pat: "'(?:''|\\\\[\\s\\S]|[^'])*'?", cls: "s" }, { pat: P_DQ, cls: "pr" }, { pat: "`[^`]*`?", cls: "pr" },
          { pat: "\\$\\d+|:[A-Za-z_]\\w*", cls: "m" },
          { pat: P_NUM, cls: "n" },
          { pat: "[A-Za-z_]\\w*", cls: wordCls(
            "select from where and or not in exists is as join left right inner outer full cross lateral on using group by order asc desc nulls first last having limit offset union all except intersect insert into values update set delete create alter drop replace truncate table view index database schema temp temporary if case when then else end with recursive distinct over partition rows range between preceding following unbounded current row primary key foreign references default unique check constraint begin commit rollback pragma explain analyze unnest",
            "int integer bigint smallint tinyint text varchar char nvarchar boolean bool date time timestamp timestamptz datetime float double real decimal numeric json jsonb blob bytea uuid serial array map struct string",
            "null true false",
            { ci: true, pascal: false, calls: true }
          ) },
        ];
        break;
      case "json":
        rules = [
          { pat: P_CL, cls: "c" }, { pat: P_CB, cls: "c" },
          { pat: P_DQ, cls: (tok, src, idx) => {
            let j = idx + tok.length;
            while (j < src.length && (src[j] === " " || src[j] === "\t" || src[j] === "\n" || src[j] === "\r")) j++;
            return src[j] === ":" ? "pr" : "s";
          } },
          { pat: "\\b(?:true|false|null)\\b", cls: "n" },
          { pat: "-?\\b\\d+(?:\\.\\d+)?(?:[eE][+-]?\\d+)?\\b", cls: "n" },
        ];
        break;
      case "yaml":
        rules = [
          { pat: "(?:^|[ \\t])#[^\\n]*", html: leadHash },
          { pat: "^[ \\t]*(?:-[ \\t]+)?[A-Za-z0-9_.\\-]+(?=\\s*:(?:\\s|$))", html: (t) => {
            const m = /^([ \t]*(?:-[ \t]+)?)(.*)$/.exec(t);
            return esc(m[1]) + `<span class="hl-pr">${esc(m[2])}</span>`;
          } },
          { pat: P_DQ, cls: "s" }, { pat: "'(?:''|[^'\\n])*'?", cls: "s" },
          { pat: "[&*][\\w-]+|![\\w/-]+", cls: "m" },
          { pat: "\\b(?:true|false|null|yes|no|on|off)\\b", cls: "n" },
          { pat: "-?\\b\\d+(?:\\.\\d+)?\\b", cls: "n" },
        ];
        break;
      case "sh":
        rules = [
          { pat: "^#![^\\n]*", cls: "m" },
          { pat: "(?:^|[ \\t;&|()])#[^\\n]*", html: leadHash },
          { pat: '"(?:\\\\[\\s\\S]|[^"\\\\])*"?', cls: "s" }, { pat: "'[^']*'", cls: "s" },
          { pat: "\\$(?:\\{[^}\\n]+\\}|\\([^)\\n]*\\)|[A-Za-z_]\\w*|[0-9?!@#$*_-])", cls: "m" },
          { pat: "(?:^|[ \\t])--?[A-Za-z0-9][\\w-]*", html: (t) => (t[0] === "-" ? `<span class="hl-pr">${esc(t)}</span>` : esc(t[0]) + `<span class="hl-pr">${esc(t.slice(1))}</span>`) },
          { pat: "\\b(?:if|then|else|elif|fi|for|in|do|done|while|until|case|esac|function|select|return|exit|break|continue|export|local|readonly|declare|typeset|set|unset|shift|source|trap|exec|eval)\\b", cls: "k" },
          { pat: "\\b(?:echo|printf|cd|pwd|test|read|kill|wait|true|false)\\b", cls: "fn" },
          { pat: "-?\\b\\d+\\b", cls: "n" },
        ];
        break;
      case "html": case "xml":
        rules = [
          { pat: "<!--[\\s\\S]*?(?:-->|$)", cls: "c" },
          { pat: "<![^>]*>", cls: "m" },
          ...(id === "html" ? [
            { pat: "<script\\b[^>]*>[\\s\\S]*?<\\/script>", html: (t) => {
              const m = /^(<script\b[^>]*>)([\s\S]*)(<\/script>)$/i.exec(t);
              return m ? hlTag(m[1]) + highlightCode(m[2], "js") + hlTag(m[3]) : esc(t);
            } },
            { pat: "<style\\b[^>]*>[\\s\\S]*?<\\/style>", html: (t) => {
              const m = /^(<style\b[^>]*>)([\s\S]*)(<\/style>)$/i.exec(t);
              return m ? hlTag(m[1]) + highlightCode(m[2], "css") + hlTag(m[3]) : esc(t);
            } },
          ] : []),
          { pat: "<\\/?[A-Za-z?][\\w:-]*(?:\\s+(?:\"[^\"]*\"|'[^']*'|[^\"'<>])*)?\\s*[\\/?]?>", html: hlTag },
          { pat: "&[A-Za-z0-9#]+;", cls: "n" },
        ];
        break;
      case "css":
        rules = [
          { pat: P_CB, cls: "c" }, { pat: P_CL, cls: "c" },
          { pat: P_DQ, cls: "s" }, { pat: P_SQ, cls: "s" },
          { pat: "@[\\w-]+", cls: "k" },
          { pat: "--[\\w-]+", cls: "m" },
          { pat: "#[0-9a-fA-F]{3,8}\\b", cls: "n" },
          { pat: "[a-zA-Z-]+(?=\\s*:)", cls: "pr" },
          { pat: "-?\\b\\d+(?:\\.\\d+)?(?:px|em|rem|dvh|svh|vh|vw|%|s|ms|deg|fr|ch)?\\b", cls: "n" },
          { pat: "\\b(?:var|calc|min|max|clamp|color-mix|light-dark|linear-gradient|radial-gradient|url|rgb|rgba|hsl|hsla)(?=\\()", cls: "fn" },
        ];
        break;
      case "diff":
        rules = [
          { pat: "^(?:diff |index |--- |\\+\\+\\+ )[^\\n]*", cls: "m" },
          { pat: "^@@[^\\n]*", cls: "fn" },
          { pat: "^\\+[^\\n]*", cls: "add" },
          { pat: "^-[^\\n]*", cls: "del" },
        ];
        break;
      case "md":
        rules = [
          { pat: "^#{1,6}\\s[^\\n]*", cls: "fn" },
          { pat: "```[\\s\\S]*?(?:```|$)", cls: "s" },
          { pat: "`[^`\\n]+`", cls: "s" },
          { pat: "\\*\\*[^*\\n]+\\*\\*", cls: "k" },
          { pat: "\\[[^\\]\\n]+\\]\\([^)\\n]+\\)", cls: "ty" },
          { pat: "^>\\s[^\\n]*", cls: "c" },
        ];
        break;
      case "rust":
        rules = [
          { pat: P_CL, cls: "c" }, { pat: P_CB, cls: "c" },
          { pat: "#!?\\[[^\\]\\n]*\\]", cls: "m" },
          { pat: 'r#*"[\\s\\S]*?"#*', cls: "s" }, { pat: P_DQ, cls: "s" },
          { pat: "'(?:\\\\.|[^'\\\\\\n])'", cls: "s" },
          { pat: "'[a-zA-Z_]\\w*\\b", cls: "m" },
          { pat: "\\b[a-z_]\\w*!", cls: "m" },
          { pat: P_NUM, cls: "n" },
          { pat: "[A-Za-z_]\\w*", cls: wordCls(
            "as async await break const continue crate dyn else enum extern fn for if impl in let loop match mod move mut pub ref return self Self static struct super trait type unsafe use where while",
            "bool char f32 f64 i8 i16 i32 i64 i128 isize str u8 u16 u32 u64 u128 usize String Vec Option Result Box Rc Arc Cow",
            "true false None Some Ok Err"
          ) },
        ];
        break;
      case "java":
        rules = [
          { pat: P_CL, cls: "c" }, { pat: P_CB, cls: "c" },
          { pat: P_DQ, cls: "s" }, { pat: P_SQ, cls: "s" },
          { pat: "@[A-Za-z_][\\w.]*", cls: "m" },
          { pat: P_NUM, cls: "n" },
          { pat: P_ID, cls: wordCls(
            "abstract assert break case catch class const continue default do else enum extends final finally for fun goto if implements import in instanceof interface internal native new object open override package private protected public record return sealed static strictfp super suspend switch synchronized throw throws transient try val var volatile when while yield",
            "boolean byte char double float int long short void String List Map Set Optional Object Integer Long Double Boolean",
            "true false null this"
          ) },
        ];
        break;
      case "c": case "cpp":
        rules = [
          { pat: P_CL, cls: "c" }, { pat: P_CB, cls: "c" },
          { pat: "^[ \\t]*#[ \\t]*[a-zA-Z_]\\w*[^\\n]*", cls: "m" },
          { pat: P_DQ, cls: "s" }, { pat: P_SQ, cls: "s" },
          { pat: P_NUM, cls: "n" },
          { pat: "[A-Za-z_]\\w*", cls: wordCls(
            "alignas alignof auto break case catch class co_await co_return co_yield constexpr consteval constinit const const_cast continue decltype default delete do dynamic_cast else enum explicit export extern final for friend goto if inline mutable namespace new noexcept operator override private protected public register reinterpret_cast requires return sizeof static static_assert static_cast struct switch template thread_local throw try typedef typeid typename union using virtual volatile while message service rpc repeated optional required",
            "bool char char8_t char16_t char32_t double float int long short signed size_t ssize_t int8_t int16_t int32_t int64_t uint8_t uint16_t uint32_t uint64_t uintptr_t ptrdiff_t void wchar_t string vector map unordered_map set unique_ptr shared_ptr bytes",
            "true false nullptr NULL this"
          ) },
        ];
        break;
      case "toml":
        rules = [
          { pat: P_HASH, cls: "c" },
          { pat: "^[ \\t]*\\[\\[?[^\\]\\n]+\\]\\]?", cls: "ty" },
          { pat: '"""[\\s\\S]*?(?:"""|$)|\'\'\'[\\s\\S]*?(?:\'\'\'|$)', cls: "s" },
          { pat: P_DQ, cls: "s" }, { pat: "'[^'\\n]*'?", cls: "s" },
          { pat: "^[ \\t]*[A-Za-z0-9_.-]+(?=\\s*=)", cls: "pr" },
          { pat: "\\b(?:true|false)\\b|\\b\\d{4}-\\d{2}-\\d{2}(?:[T ]\\d{2}:\\d{2}:\\d{2}(?:\\.\\d+)?(?:Z|[+-]\\d{2}:\\d{2})?)?\\b", cls: "n" },
          { pat: P_NUM, cls: "n" },
        ];
        break;
      case "dockerfile":
        rules = [
          { pat: P_HASH, cls: "c" },
          { pat: "^[ \\t]*(?:FROM|RUN|CMD|LABEL|EXPOSE|ENV|ADD|COPY|ENTRYPOINT|VOLUME|USER|WORKDIR|ARG|ONBUILD|STOPSIGNAL|HEALTHCHECK|SHELL|AS)\\b", cls: "k" },
          { pat: P_DQ, cls: "s" }, { pat: P_SQ, cls: "s" },
          { pat: "\\$(?:\\{[^}\\n]+\\}|[A-Za-z_]\\w*)", cls: "m" },
          { pat: "(?:^|[ \\t])--[A-Za-z0-9][\\w=-]*", html: (t) => (t[0] === "-" ? `<span class="hl-pr">${esc(t)}</span>` : esc(t[0]) + `<span class="hl-pr">${esc(t.slice(1))}</span>`) },
          { pat: P_NUM, cls: "n" },
        ];
        flags = "gim";
        break;
      case "makefile":
        rules = [
          { pat: P_HASH, cls: "c" },
          { pat: "^[A-Za-z0-9_.\\-/]+(?=\\s*:[^=])", cls: "fn" },
          { pat: "^[ \\t]*(?:include|-include|ifeq|ifneq|ifdef|ifndef|else|endif|export|unexport|override|define|endef|\\.PHONY|\\.DEFAULT_GOAL)\\b", cls: "k" },
          { pat: "^[ \\t]*[A-Za-z_]\\w*(?=\\s*[:+?]?=)", cls: "pr" },
          { pat: "\\$(?:\\([^)\\n]+\\)|\\{[^}\\n]+\\}|[@<^?*+%|])", cls: "m" },
          { pat: P_DQ, cls: "s" }, { pat: P_SQ, cls: "s" },
        ];
        break;
    }
    return rules ? (GRAMMARS[id] = compileRules(rules, flags)) : null;
  }
  function highlightCode(code, langId) {
    if (!langId || code.length > HL_MAX_BYTES) return esc(code);
    const g = getGrammar(langId);
    return g ? scanCompiled(code, g) : esc(code);
  }

  // ───────────────────────────── file viewer
  // A file an agent mentions opens here, read-only, from the computer it is on.
  const IMG_EXT = /\.(png|jpe?g|gif|webp|svg|bmp|ico)$/i;
  const VIDEO_EXT = /\.(mp4|mov|webm|m4v)$/i;
  const AUDIO_EXT = /\.(mp3|wav|m4a|ogg|flac|aac|opus)$/i;
  const ARCHIVE_EXT = /\.(zip|tar|gz|tgz|bz2|xz|7z|rar|zst)$/i;
  const SHEET_EXT = /\.(csv|tsv|xlsx?|ods|json|ya?ml|toml|xml)$/i;
  const CODE_EXT = /\.(js|mjs|cjs|ts|tsx|jsx|go|py|rs|java|kt|c|cc|cpp|h|hpp|sh|bash|zsh|sql|css|scss|ini|env|rb|php|swift|dart|vue|svelte|diff|patch|log)$/i;
  const DOC_EXT = /\.(pdf|docx?|pptx?|rtf|txt|md|markdown|mdx|epub)$/i;
  const MD_EXT = /\.(md|markdown|mdx)$/i;
  const HTML_EXT = /\.html?$/i;
  const HTML_SANDBOX_ATTR = "allow-scripts allow-forms allow-popups allow-modals allow-downloads";
  const CSV_MAX_PARSE_ROWS = 5000;
  const CSV_PAGE_SIZE = 100;
  function ambiguousSubdirError(body) {
    const candidates = body && Array.isArray(body.candidates)
      ? body.candidates.map((c) => String(c == null ? "" : c)).filter(Boolean)
      : [];
    if (candidates.length > 1) {
      return Object.assign(
        new Error(tx("file.subdirAmbiguous", "多个子目录中都存在该相对路径，无法自动确定，请改用包含仓库目录的完整路径：{paths}", { paths: candidates.join("、") })),
        { candidates }
      );
    }
    return null;
  }
  function filePathHeader(res, header = "X-Calico-Resolved-Path") {
    const v = res.headers.get(header);
    if (!v) return "";
    try { return decodeURIComponent(v); } catch { return v; }
  }
  // openFile(..., { onlyMachine }) reads exactly that machine + path: no other
  // machine, no subdir guess, no hub-side fallback, no path-keyed cache.
  const EXACT_QS = "&exact=1";
  const htmlFileURL = (path, machine = "", relQS = "") => `/api/file?path=${encodeURIComponent(path)}${machine ? "&machine=" + encodeURIComponent(machine) : ""}&as=html${relQS}`;
  const videoFileURL = (path, machine = "", relQS = "") => `/api/file?path=${encodeURIComponent(path)}${machine ? "&machine=" + encodeURIComponent(machine) : ""}&as=video${relQS}`;
  async function probeVideoFile(path, tries = fileTries(), relQS = "") {
    for (const m of tries) {
      const q = videoFileURL(path, m, relQS);
      const r = routeReq(q);
      const res = await authFetch(r.url, {
        method: "HEAD",
        headers: r.hub ? { Authorization: "Bearer " + r.hub.token } : {},
        credentials: r.hub ? "omit" : "same-origin",
      }, !!r.hub);
      if (res.status === 401 && !r.hub) { showLogin(); throw new Error("unauthorized"); }
      if (res.status === 404) continue;
      const tooBig = res.status === 413;
      if (!res.ok && !tooBig) { let e = {}; try { e = await res.json(); } catch {} throw new Error(e.error || tx("file.cantOpen", "打不开这个文件")); }
      const size = +res.headers.get("X-File-Size") || (tooBig ? 0 : +res.headers.get("Content-Length")) || 0;
      return {
        kind: "video",
        tooBig,
        size,
        downloadable: !r.hub || (!tooBig && size <= FILE_DL_MAX),
        path: filePathHeader(res, "X-File-Path") || path,
        resolvedPath: filePathHeader(res),
        machine: m,
      };
    }
    return null;
  }
  async function bindVideoSource(video, path, machine = "", onFail = null, exact = false) {
    if (!video || !path) return;
    const q = videoFileURL(path, machine, exact ? EXACT_QS : "");
    const r = routeReq(q);
    if (!r.hub) {
      video.dataset.videoMachine = machine || "";
      video.src = q + "#t=0.001";
      return;
    }
    const cacheKey = exact ? machine + "\n" + path : path;
    const cached = videoBlobs.get(cacheKey);
    if (cached) {
      video.src = cached + "#t=0.001";
      return;
    }
    try {
      const res = await authFetch(r.url, {
        headers: r.hub ? { Authorization: "Bearer " + r.hub.token } : {},
        credentials: r.hub ? "omit" : "same-origin",
      }, !!r.hub);
      if (res.status === 401 && !r.hub) { showLogin(); return; }
      if (!res.ok) throw new Error("video-fetch-failed");
      const blob = await res.blob();
      const u = URL.createObjectURL(blob);
      if (videoBlobs.size >= 12) {
        const oldestKey = videoBlobs.keys().next().value;
        if (oldestKey !== undefined) {
          const oldUrl = videoBlobs.get(oldestKey);
          videoBlobs.delete(oldestKey);
          try { URL.revokeObjectURL(oldUrl); } catch {}
        }
      }
      videoBlobs.set(cacheKey, u);
      video.src = u + "#t=0.001";
    } catch {
      onFail?.();
    }
  }
  // Use the reader for formatted documents and linked hubs, which need a Bearer header.
  function replyOutputHref(path, machine, fileOnly = false) {
    if (fileOnly || machine.includes("!") || !(HTML_EXT.test(path) || IMG_EXT.test(path))) return wideFileHash(path, machine, true) + "&inline=1";
    return fileReadRoute(path, machine, (HTML_EXT.test(path) ? "&as=html" : "&as=image&inline=1") + EXACT_QS).url;
  }
  const fileLinkAttrs = (rawPath, escapedPath, titleText, extraCls = "", output) => {
    const html = HTML_EXT.test(rawPath), image = IMG_EXT.test(rawPath);
    const cls = (html ? " html-link" : image ? " img-link" : "") + (extraCls ? " " + extraCls : "");
    const direct = output && (output.fileOnly || image || reviewableFile(rawPath));
    const href = direct ? replyOutputHref(rawPath, output.machine, output.fileOnly) : html ? htmlFileURL(rawPath) : "#";
    if (html) titleText = esc(tx("file.previewHtmlTip", "预览 HTML：{path}", { path: rawPath }));
    if (image) titleText = esc(tx("file.viewImgTip", "查看大图 {name}", { name: rawPath }));
    return `class="fpath${cls}" href="${esc(href)}" data-path="${escapedPath}" title="${titleText}"`
      + (direct && !output.fileOnly ? ` data-output-open data-output-at="${output.at}"` : "")
      + (direct ? ` data-output-machine="${esc(output.machine)}"` : "");
  };
  const GENERIC_PATH_FILE_RE = /^(?:(?:readme|changelog)(?:\.[a-z0-9-]+)?|summary|design|plan|skill|spec|prd|rfc|notes|todo|agents|claude|gemini|router|overview|architecture)\.(?:md|mdx|txt)$|^(?:index\.[a-z0-9]{1,8}|prototype\.html?|main\.(?:go|py|rs|ts|tsx|js|jsx|c|cc|cpp)|(?:lib|mod)\.rs|__init__\.py|package\.json|tsconfig\.json|go\.mod|cargo\.toml|pyproject\.toml|(?:config|settings)\.(?:json|ya?ml|toml))$/i;
  function compactFilePathParts(rawPath) {
    const p = String(rawPath || "").trim();
    if (!p) return { compact: false, dir: "", name: p };
    const isHome = p.startsWith("~/");
    const isRoot = p.startsWith("/");
    if (!isHome && !isRoot) return { compact: false, dir: "", name: p };
    const body = isHome ? p.slice(2) : p.slice(1);
    const segs = body.split("/").filter(Boolean);
    if (segs.length < 2) return { compact: false, dir: "", name: p };
    const dirCount = segs.length - 1;
    if (dirCount < 3 && p.length <= 28) return { compact: false, dir: "", name: p };
    const name = segs[segs.length - 1];
    const parent = segs[segs.length - 2];
    const showParent = !!parent && GENERIC_PATH_FILE_RE.test(name);
    return { compact: true, dir: showParent ? parent : "", name };
  }
  function renderCompactPathInner(parts) {
    if (!parts.dir) return `<span class="fpath-name">${esc(parts.name)}</span>`;
    return `<span class="fpath-name">${esc(parts.name)}</span><span class="fpath-sep" aria-hidden="true">·</span><span class="fpath-dir">${esc(parts.dir)}</span>`;
  }
  function renderInlineFilePathLink(rawPath, escapedLabel, asCodeChip = false, extraAttrs = "", displayPath = "", output) {
    const ep = esc(rawPath);
    const parts = compactFilePathParts(displayPath || rawPath);
    const cls = parts.compact ? " is-compact-path" : "";
    const code = parts.compact || asCodeChip;
    const attrs = fileLinkAttrs(rawPath, ep, ep, code ? "has-code-link" + cls : "", output);
    const label = parts.compact ? renderCompactPathInner(parts) : escapedLabel;
    return `<a ${attrs}${extraAttrs}>${code ? `<code class="code-link${cls}">${label}</code>` : label}</a>`;
  }
  // RFC 4180 CSV/TSV parser with row cap.
  function parseDelimitedTable(rawText, delimiter = ",", maxRows = CSV_MAX_PARSE_ROWS) {
    let text = String(rawText ?? "");
    if (text.charCodeAt(0) === 0xfeff) text = text.slice(1);
    const len = text.length;
    if (!len) return { headers: [], rows: [], colCount: 0, capped: false };
    const allRows = [];
    let row = [];
    let field = "";
    let inQuotes = false;
    let atFieldStart = true;
    let capped = false;
    let i = 0;
    const pushRow = () => {
      row.push(field);
      field = "";
      allRows.push(row);
      row = [];
      atFieldStart = true;
    };
    while (i < len) {
      const ch = text[i];
      if (inQuotes) {
        if (ch === '"') {
          if (i + 1 < len && text[i + 1] === '"') {
            field += '"';
            i += 2;
          } else {
            inQuotes = false;
            i++;
          }
        } else if (ch === "\r") {
          field += "\n";
          i += (i + 1 < len && text[i + 1] === "\n") ? 2 : 1;
        } else {
          field += ch;
          i++;
        }
        continue;
      }
      if (atFieldStart && ch === '"') {
        inQuotes = true;
        atFieldStart = false;
        i++;
        continue;
      }
      if (ch === delimiter) {
        row.push(field);
        field = "";
        atFieldStart = true;
        i++;
        continue;
      }
      if (ch === "\r" || ch === "\n") {
        pushRow();
        i += (ch === "\r" && i + 1 < len && text[i + 1] === "\n") ? 2 : 1;
        if (allRows.length >= maxRows + 1) {
          if (i < len && text.slice(i).trim() !== "") capped = true;
          break;
        }
        continue;
      }
      field += ch;
      atFieldStart = false;
      i++;
    }
    if (!capped && (!atFieldStart || row.length > 0)) {
      pushRow();
    }
    if (!allRows.length) return { headers: [], rows: [], colCount: 0, capped: false };
    let colCount = 0;
    for (let r = 0; r < allRows.length; r++) {
      if (allRows[r].length > colCount) colCount = allRows[r].length;
    }
    const rawHead = allRows[0];
    const headers = [];
    for (let c = 0; c < colCount; c++) {
      const h = (rawHead[c] ?? "").trim();
      headers.push(h || tx("file.colN", "列 {n}", { n: c + 1 }));
    }
    const rows = allRows.slice(1).map((r) => {
      if (r.length === colCount) return r;
      const padded = r.slice();
      while (padded.length < colCount) padded.push("");
      return padded;
    });
    return { headers, rows, colCount, capped };
  }
  // Only a machine tag selects a linked hub. A literal "!peer" in a file name stays in the path.
  function fileReadRoute(path, machine, query) {
    // Keys may overlap ("peer", "peer2"). Match the full suffix, even during a cold start.
    const at = (machine || "").lastIndexOf("!");
    const hub = at < 0 ? null : hubs.find((h) => h.key === machine.slice(at + 1));
    if (at >= 0 && !hub) throw new Error(tx("file.cantOpen", "打不开这个文件"));
    const target = hub ? machine.slice(0, at) : machine;
    return { hub, url: (hub?.url || "") + "/api/file?path=" + encodeURIComponent(path)
      + (target ? "&machine=" + encodeURIComponent(target) : "") + query };
  }
  async function fetchHtmlFile(path, tries = fileTries(), relQS = "", opts = null) {
    const maxAutoBytes = opts && opts.maxAutoBytes > 0 ? opts.maxAutoBytes : 0;
    for (const m of tries) {
      const r = fileReadRoute(path, m, "&as=html" + relQS);
      const res = await authFetch(r.url, { headers: r.hub ? { Authorization: "Bearer " + r.hub.token } : {}, credentials: r.hub ? "omit" : "same-origin" }, !!r.hub);
      if (res.status === 401 && !r.hub) { showLogin(); throw new Error("unauthorized"); }
      if (res.status === 404) {
        let body = null;
        try { body = await res.json(); } catch {}
        const amb = ambiguousSubdirError(body);
        if (amb) throw amb;
        continue;
      }
      if (!res.ok) { let e = {}; try { e = await res.json(); } catch {} throw new Error(e.error || tx("file.cantOpenHtml", "打不开这个 HTML 文件")); }
      const hdrSize = +res.headers?.get?.("X-File-Size") || 0;
      const displayPath = filePathHeader(res, "X-File-Path") || path;
      const resolvedPath = filePathHeader(res);
      if (maxAutoBytes > 0 && hdrSize > maxAutoBytes) {
        try { res.body?.cancel?.(); } catch {}
        return {
          kind: "html",
          size: hdrSize,
          path: displayPath,
          resolvedPath,
          deferred: true,
          machine: m,
        };
      }
      const htmlText = await res.text();
      return {
        kind: "html",
        size: hdrSize || (typeof Blob === "function" ? new Blob([htmlText]).size : htmlText.length),
        path: displayPath,
        resolvedPath,
        htmlText,
        machine: m,
      };
    }
    return null;
  }
  const IMG_TYPE = { svg: "image/svg+xml", jpg: "image/jpeg", jpeg: "image/jpeg", ico: "image/x-icon" };
  const imgMime = (p) => {
    const ext = String(p || "").split(".").pop().toLowerCase();
    return IMG_TYPE[ext] || "image/" + ext;
  };
  const NON_FILE_SCHEME_RE = /^(?:https?|mailto|tel|javascript|vbscript|data|blob|about|ftps?|ssh|wss?|sms|geo|calico):/i;
  function dirnameLocalPath(filePath) {
    let s = String(filePath || "").trim();
    if (!s) return "";
    if (s === "/" || s === "~") return s;
    s = s.replace(/\/+$/, "");
    if (!s) return "/";
    const idx = s.lastIndexOf("/");
    if (idx < 0) return "";
    if (idx === 0) return "/";
    return s.slice(0, idx);
  }
  function parseLocalLinkTarget(rawHref, opts = {}) {
    const allowRelative = !!opts.allowRelative;
    const allowSpaces = !!opts.allowSpaces;
    let s = String(rawHref || "").trim();
    if (!s || /[\x00-\x1f\x7f\\]/.test(s)) return null;
    if (s.startsWith("<")) {
      const end = s.indexOf(">");
      if (end <= 1) return null;
      s = s.slice(1, end).trim();
    } else if (!allowSpaces) {
      const ws = s.search(/\s/);
      if (ws > 0) {
        const tail = s.slice(ws).trim();
        if ((tail.startsWith('"') && tail.endsWith('"')) || (tail.startsWith("'") && tail.endsWith("'"))) {
          s = s.slice(0, ws);
        } else {
          return null;
        }
      }
    }
    if (!s || s.startsWith("#")) return null;
    // Codex may name a file on this machine the way ChatGPT names one in its sandbox: sandbox:/tmp/a.md.
    s = s.replace(/^sandbox:(?=~?\/(?!\/))/, "");
    let fromFileScheme = false;
    if (/^file:\/\//i.test(s)) {
      fromFileScheme = true;
      const rest = s.slice(7);
      if (/^localhost\//i.test(rest)) s = rest.slice(9);
      else if (rest.startsWith("/") || rest.startsWith("~/")) s = rest;
      else return null;
    } else if (NON_FILE_SCHEME_RE.test(s)) {
      return null;
    } else if (/^[A-Za-z][A-Za-z0-9+.-]*:/.test(s)) {
      const colon = s.indexOf(":");
      const before = s.slice(0, colon);
      const after = s.slice(colon + 1);
      if (!((before.includes(".") || before.includes("/")) && /^\d+(?:[-:]\d+)?$/.test(after))) {
        return null;
      }
    }
    let line = "";
    const hashIdx = s.indexOf("#");
    if (hashIdx >= 0) {
      const frag = s.slice(hashIdx + 1);
      const lm = frag.match(/^L(\d+(?:-L?\d+)?)$/i);
      if (lm) line = lm[1];
      s = s.slice(0, hashIdx);
    }
    const qIdx = s.indexOf("?");
    if (qIdx >= 0) s = s.slice(0, qIdx);
    if (!line) {
      const lm = s.match(/:(\d+(?:[-:]\d+)?)$/);
      if (lm) {
        line = lm[1];
        s = s.slice(0, -lm[0].length);
      }
    }
    if (!s || s.endsWith("/")) return null;
    const decSegs = [];
    for (const seg of s.split("/")) {
      if (/%00|%2f|%5c/i.test(seg)) return null;
      let d = seg;
      try { d = decodeURIComponent(seg); } catch {}
      if (/[\x00-\x1f\x7f\/\\]/.test(d)) return null;
      decSegs.push(d);
    }
    const decoded = decSegs.join("/");
    if (!decoded || decoded === "." || decoded === ".." || decoded === "~" || decoded === "/") return null;
    const isAbs = decoded.startsWith("/") || decoded.startsWith("~/");
    if (!isAbs && (!allowRelative || fromFileScheme)) return null;
    return { path: decoded, line, isAbs };
  }
  function normalizeLocalPath(rawPath, baseFilePath = "") {
    const raw = String(rawPath || "").trim();
    if (!raw || /[\x00-\x1f\x7f\\]/.test(raw)) return null;
    let root = "";
    let stack = [];
    let rest = "";
    if (raw.startsWith("~/")) {
      root = "~";
      rest = raw.slice(2);
    } else if (raw.startsWith("/")) {
      root = "/";
      rest = raw.slice(1);
    } else {
      const baseDir = dirnameLocalPath(baseFilePath);
      if (!baseDir) return null;
      if (baseDir === "~") {
        root = "~";
      } else if (baseDir.startsWith("~/")) {
        root = "~";
        stack = baseDir.slice(2).split("/").filter(Boolean);
      } else if (baseDir === "/") {
        root = "/";
      } else if (baseDir.startsWith("/")) {
        root = "/";
        stack = baseDir.slice(1).split("/").filter(Boolean);
      } else {
        return null;
      }
      rest = raw;
    }
    for (const seg of rest.split("/")) {
      if (!seg || seg === ".") continue;
      if (seg === "..") {
        if (!stack.length) return null;
        stack.pop();
      } else {
        stack.push(seg);
      }
    }
    if (!stack.length) return null;
    return root === "~" ? "~/" + stack.join("/") : "/" + stack.join("/");
  }
  function fileContextCwd(originEl = null) {
    if (originEl?.closest?.("#worker-drawer")) {
      if (wdMoreState?.rawCwd) return wdMoreState.rawCwd;
      const archHistId = activeArchiveHistId();
      if (archHistId) {
        const h = (hist || []).find((x) => x.id === archHistId);
        if (h?.cwd) return h.cwd;
        return "";
      }
      const w = wdWorkerName ? (sup.workers || []).find((x) => x.name === wdWorkerName) : null;
      const a = wdPaneId ? find(wdPaneId) : null;
      if (a?.cwd) return a.cwd;
      if (w?.cwd) return w.cwd;
    }
    return fileContextSession()?.cwd || "";
  }
  function buildFileOpenCandidates(rawPath, opts = {}) {
    const out = [];
    const seen = new Set();
    const push = (p) => {
      if (p && !seen.has(p)) { seen.add(p); out.push(p); }
    };
    const basePath = String(opts.basePath || "").trim();
    const cwd = String(opts.cwd || "").trim().replace(/\/+$/, "");
    const rawRel = String(opts.rawRelPath || "").trim();
    const input = String(rawPath || "").trim();
    if (!input) return out;
    if (input.startsWith("/") || input.startsWith("~/")) {
      push(normalizeLocalPath(input, ""));
    } else if (basePath) {
      push(normalizeLocalPath(input, basePath));
    } else if (cwd && (cwd.startsWith("/") || cwd.startsWith("~/"))) {
      push(normalizeLocalPath(input, cwd + "/_"));
    }
    const rel = rawRel || (!input.startsWith("/") && !input.startsWith("~/") ? input : "");
    const isBareRel = rel && !rel.startsWith("/") && !rel.startsWith("~/") && !rel.startsWith("./") && !rel.startsWith("../") && !rel.split("/").includes("..");
    if (isBareRel) {
      if (cwd && (cwd.startsWith("/") || cwd.startsWith("~/"))) {
        push(normalizeLocalPath(rel, cwd + "/_"));
      }
      if (rel.includes("/") && basePath) {
        const baseDir = dirnameLocalPath(basePath);
        const isTilde = baseDir.startsWith("~/");
        const isAbs = baseDir.startsWith("/");
        if (isTilde || isAbs) {
          const segs = (isTilde ? baseDir.slice(2) : baseDir.slice(1)).split("/").filter(Boolean);
          const minDepth = isTilde ? 1 : 2;
          for (let step = 1; step <= 3 && segs.length - step >= minDepth; step++) {
            const parentDir = (isTilde ? "~/" : "/") + segs.slice(0, segs.length - step).join("/");
            push(normalizeLocalPath(rel, parentDir + "/_"));
          }
        }
      }
      if (rel.includes("/") || !basePath) {
        push(normalizeLocalPath("~/" + rel, ""));
      }
    } else if (!out.length && !basePath && !input.startsWith("../") && !input.split("/").includes("..")) {
      const trimmed = input.replace(/^\.\//, "");
      if (trimmed && !trimmed.startsWith("/")) push(normalizeLocalPath("~/" + trimmed, ""));
    }
    return out.slice(0, 6);
  }
  function fileContextSession() {
    // A transcript can outlive its list entry. Keep its last confirmed source only on this open thread.
    if (view === "pane") {
      const last = $("#thread")?._replySession;
      return find(current) || (last?.page === current ? last.row : null);
    }
    if (view === "ext") {
      const id = extCur || "";
      if (id.startsWith("s:")) return sessionRefOf(id);
      const last = $("#x-thread")?._replySession;
      const row = id.startsWith("h:") ? hist.find((h) => h.id === id.slice(2)) : ext.find((x) => x.id === id);
      return row || (last?.page === id ? last.row : null);
    }
  }
  function fileContextMachine() { return fileContextSession()?.machine; }
  function thumbRequestWidth() {
    if (typeof window !== "undefined" && (window.devicePixelRatio || 1) >= 1.5 && (window.innerWidth || 0) > 760) {
      return 720;
    }
    return 640;
  }
  async function fetchFile(path, machine, relQS = "", opts = null) {
    const isImg = IMG_EXT.test(path);
    const thumbW = isImg && opts && Number(opts.thumbW) > 0 ? Math.round(Number(opts.thumbW)) : 0;
    const r = fileReadRoute(path, machine, (isImg ? "&as=image" : "") + (thumbW ? "&w=" + thumbW : "") + relQS);
    const res = await authFetch(r.url, { headers: r.hub ? { Authorization: "Bearer " + r.hub.token } : {}, credentials: r.hub ? "omit" : "same-origin" }, !!r.hub);
    if (res.status === 401 && !r.hub) { showLogin(); throw new Error("unauthorized"); }
    if (res.status === 404) {
      let body = null;
      try { body = await res.json(); } catch {}
      const amb = ambiguousSubdirError(body);
      if (amb) throw amb;
      return null;
    }
    if (!res.ok) { let e = {}; try { e = await res.json(); } catch {} throw new Error(e.error || tx("file.cantOpen", "打不开这个文件")); }
    const isThumb = res.headers.get("X-File-Thumb") === "1";
    const thumbMime = isThumb ? (res.headers.get("X-Thumb-Mime") || "") : "";
    const origW = +res.headers.get("X-Image-Width") || 0;
    const origH = +res.headers.get("X-Image-Height") || 0;
    return { kind: res.headers.get("X-File-Kind"), size: +res.headers.get("X-File-Size") || 0,
      path: filePathHeader(res, "X-File-Path") || path,
      resolvedPath: filePathHeader(res),
      isThumb, thumbMime, origW, origH,
      blob: await res.blob(), machine };
  }
  // Where the message came from first, then the hub, then every other computer.
  const fileTries = (preferMachine = null) => {
    const ms = (state.machines || []).filter((m) => !m.hub && (m.local || m.online)).map((m) => m.local ? "" : m.id);
    const head = preferMachine !== null && preferMachine !== undefined ? [preferMachine] : [];
    return [...new Set([...head, fileContextMachine() ?? "", "", ...ms])];
  };
  async function findFile(path, tries = fileTries(), relQS = "", opts = null) {
    for (const m of tries) { const f = await fetchFile(path, m, relQS, opts); if (f) return f; }
    return null;
  }
  let fileUrl = "", wideFileUrl = "", fileSeq = 0, wideSeq = 0;
  let fvCur = null, rvCur = null;
  let fileNavStack = [], fvLastReqPath = "", fvLastMachine = "";
  const FILE_DL_MAX = 100 * (1 << 20), FILE_COPY_MAX = 20 * (1 << 20);
  const wideFileHash = (path, machine = "", exact = false) => {
    const q = new URLSearchParams({ path });
    if (machine) q.set("machine", machine);
    if (exact) q.set("exact", "1");
    return "#/file?" + q.toString();
  };
  const baseFileName = (raw) => {
    const s = String(raw || "").split(/[?#]/)[0].replace(/\/+$/, "");
    const n = s.split("/").pop() || "";
    try { return decodeURIComponent(n) || "download"; } catch { return n || "download"; }
  };
  function triggerBlobDownload(blob, fileName) {
    const u = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = u;
    a.download = fileName;
    a.style.display = "none";
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(u), 60000);
  }
  function openSandboxedHtmlWindow(titleText, htmlText, existingWin = null) {
    const win = existingWin || window.open("", "_blank");
    if (!win || win.closed) return false;
    try { win.opener = null; } catch {}
    try {
      const d = win.document;
      d.open();
      d.write(`<!doctype html><meta charset="utf-8"><title>${esc(titleText || tx("file.htmlPreviewTitle", "HTML 预览"))}</title><style>html,body,iframe{margin:0;width:100%;height:100%;border:0;display:block}</style><iframe sandbox="${HTML_SANDBOX_ATTR}" referrerpolicy="no-referrer"></iframe>`);
      d.close();
      const frame = d.querySelector("iframe");
      if (frame) frame.srcdoc = htmlText;
      return true;
    } catch {
      try { win.close(); } catch {}
      return false;
    }
  }
  // The viewer itself is /app-viewer.js (14p-file-lightbox.js), loaded as the first file or image opens.
  function openFile(...a) {
    cancelPendingLazyWorkerOpen();
    cancelPendingLazyLightbox();
    return runLazyViewerAction("openFile", a, "file");
  }
  function openWideFile(...a) {
    const body = $("#rv-body");
    const q = new URLSearchParams(a[0]), path = q.get("path"), inline = q.get("inline") === "1";
    const reader = $("#v-file");
    reader?.classList.toggle("file-only", inline);
    reader?.classList.toggle("media-only", inline && (HTML_EXT.test(path) || IMG_EXT.test(path)));
    if (!mountAppViewerIfRegistered() && body) body.innerHTML = `<p class="fv-note muted">${esc(tx("common.reading", "读取中…"))}</p>`;
    return runLazyViewerAction("openWideFile", a, "file", (msg) => {
      if (!body) return;
      body.innerHTML = `<div class="fv-err"><p class="fv-note">${esc(msg)}</p><button type="button" class="btn small">${esc(tx("common.retry", "重试"))}</button></div>`;
      body.querySelector("button")?.addEventListener("click", () => openWideFile(...a));
    });
  }
  function openSandboxedHtmlRemote(...a) { return runLazyViewerAction("openSandboxedHtmlRemote", a); }
  function openLightbox(...a) { return runLazyViewerAction("openLightbox", a, "lightbox"); }
  function openLightboxFromTrigger(...a) { return runLazyViewerAction("openLightboxFromTrigger", a, "lightbox"); }
  function fetchFullTextForCopy(cur) { return ensureAppViewerLoaded().then((v) => v.fetchFullTextForCopy(cur)); }
  // Inline image token thumbnails -> lightbox.
  const IMG_TOKEN = new RegExp(String.raw`\[image:(~\/\.(?:calico|${globalThis.__calicoPreviousApp || "calico"})\/images\/[0-9a-f]+\.(?:png|jpe?g|gif|webp|svg))\]\n?`, "gi");
  const thumbs = new Map();    // path -> object URL, kept so redraws don't refetch
  const thumbMeta = new Map(); // path -> { size, machine, path }
  const thumbDims = new Map(); // path -> { w, h } natural dimensions to keep 0px layout stability on redraws
  const decodedThumbs = new Set(); // path or URL already decoded -> zero fade delay on redraws
  const observedGalleries = new WeakSet();
  const pendingGalleryRelayout = new Set();
  let galleryRO = null, galleryRelayoutRAF = 0, cachedCalicoGalleryW = 0;

  function galleryItemAspect(key, fw = 0, fh = 0) {
    const d = key ? thumbDims.get(key) : null;
    const w = d?.w > 0 ? d.w : fw, h = d?.h > 0 ? d.h : fh, raw = w > 0 && h > 0 ? w / h : 0;
    if (!(raw > 0) || !Number.isFinite(raw)) return { ar: 4 / 3, raw: 4 / 3, clamped: false, known: false };
    // >= 1/2.25 keeps 390x844 (0.462), 9:19.5 (0.461), 9:20 (0.450) 100% uncropped.
    const ar = Math.max(0.445, Math.min(3.2, raw));
    return { ar, raw, clamped: ar !== raw, known: true };
  }
  function estimateGalleryWidth(kind = "file") {
    const vw = (typeof window !== "undefined" && window.innerWidth > 0) ? window.innerWidth : 1440;
    if (kind === "mine") return vw <= 760 ? Math.max(220, Math.min(340, Math.round(vw * 0.86))) : Math.min(560, Math.max(360, Math.round(vw * 0.42)));
    if (vw <= 760) return Math.max(240, vw - 32);
    if (cachedCalicoGalleryW >= 320 && cachedCalicoGalleryW <= 740) return cachedCalicoGalleryW;
    return Math.min(740, Math.max(480, Math.round(Math.min(880, Math.max(780, 480 + vw * 0.208333)) - 44)));
  }
  function layoutJustifiedRows(aspectItems, containerW) {
    const n = Array.isArray(aspectItems) ? aspectItems.length : 0;
    if (!n) return [];
    const gap = 6, cl = (v, lo, hi) => Math.max(lo, Math.min(hi, v));
    const W = Math.max(180, Number(containerW) || 720);
    const ars = aspectItems.map((it) => {
      const r = typeof it === "number" ? it : (it?.ar > 0 ? it.ar : 4 / 3);
      return r > 0 && Number.isFinite(r) ? cl(r, 0.445, 3.2) : 4 / 3;
    });
    const tH = Math.round(cl(W * 0.295, 136, 216)), minH = Math.round(cl(W * 0.20, 96, 140));
    const maxFH = Math.round(cl(W * 0.65, 250, 340)), maxLH = Math.round(cl(W * 0.46, 228, 286));
    const minTW = Math.round(cl(W * 0.095, 58, 70)), maxK = W < 460 ? 3 : 4;
    const pref = [0], dp = new Array(n + 1).fill(Infinity), nxt = new Array(n).fill(n);
    for (let i = 0; i < n; i++) pref.push(pref[i] + ars[i]);
    dp[n] = 0;
    for (let i = n - 1; i >= 0; i--) {
      for (let j = i + 1, mj = Math.min(n, i + maxK); j <= mj; j++) {
        const k = j - i, last = j === n, sR = pref[j] - pref[i], gS = (k - 1) * gap;
        const hF = Math.max(1, W - gS) / sR;
        let mR = Infinity;
        for (let m = i; m < j; m++) if (ars[m] < mR) mR = ars[m];
        let c = 0;
        if (last && hF > maxLH) {
          const fill = Math.min(1, (maxLH * sR + gS) / W), wM = maxLH * mR;
          c = (1 - fill) ** 2 * (i ? 3.2 : 1.2) + (k === 1 && i ? 0.45 : 0);
          if (wM < minTW) c += 24 * ((minTW - wM) / minTW) ** 2 + 5;
        } else {
          const wM = hF * mR;
          c = Math.log(hF / tH) ** 2;
          if (hF < minH) c += 16 * Math.log(minH / hF) ** 2 + 2.5;
          else if (hF > maxFH) c += 16 * Math.log(hF / maxFH) ** 2 + 2.5;
          if (wM < minTW) c += 26 * ((minTW - wM) / minTW) ** 2 + 5.5;
        }
        if (k === 1 && n > 1 && ars[i] < 2.2 && W >= 480) c += 0.35;
        if (c + dp[j] < dp[i]) { dp[i] = c + dp[j]; nxt[i] = j; }
      }
    }
    const rows = [];
    for (let idx = 0, pS = 0, pC = 0; idx < n; ) {
      const j = nxt[idx], indices = [], cols = [];
      let sumR = 0;
      for (let m = idx; m < j; m++) { indices.push(m); sumR += ars[m]; cols.push(`${+(ars[m] * 10).toFixed(3)}fr`); }
      const gapSum = (indices.length - 1) * gap, hF = Math.max(1, W - gapSum) / sumR, last = j === n;
      let capH = last ? maxLH : maxFH;
      if (last && pC && hF > maxLH) capH = Math.min(maxLH, Math.max(tH, Math.round(pS / pC * 1.15)));
      if (!last) { pS += Math.min(capH, hF); pC++; }
      rows.push({ indices, sumR, gapSum, capH, gridCols: cols.join(" "), arStr: String(Number(sumR.toFixed(6))) });
      idx = j;
    }
    return rows;
  }
  function galRowStyleText(r) { return `grid-template-columns:${r.gridCols};--row-ar:${r.arStr};--row-gap:${r.gapSum}px;--row-max-h:${r.capH}px`; }
  function galLayoutSig(rows, aspects) {
    return rows.map((r) => `${r.indices.map((i) => `${i}:${Number(aspects[i].ar.toFixed(3))}${aspects[i].clamped ? "c" : ""}${aspects[i].known ? "" : "p"}`).join(",")}@${r.capH}`).join("|");
  }
  function buildJustifiedRowsHtml(items, renderTileFn, kind = "file", rowTag = "div") {
    const aspects = items.map((it) => galleryItemAspect(it?.thumbKey || it?.path || it?.url || ""));
    const W = estimateGalleryWidth(kind), rows = layoutJustifiedRows(aspects, W);
    const html = rows.map((r) => `<${rowTag} class="gal-row" style="${galRowStyleText(r)}">${r.indices.map((i) => renderTileFn(items[i], i, aspects[i])).join("")}</${rowTag}>`).join("");
    return { html, layoutSig: galLayoutSig(rows, aspects), width: Math.round(W) };
  }
  function galleryHostAndTiles(gal) {
    const isMine = !!gal?.classList?.contains?.("mine-media");
    const host = isMine ? (gal.querySelector?.(".thumbs") || null) : gal;
    const tileSel = isMine ? ".thumb" : ".gal-tile";
    const tiles = host?.querySelectorAll ? [...host.querySelectorAll(tileSel)] : [];
    return { isMine, host, tileSel, tiles };
  }
  function applyJustifiedRowsToDom(gal, info, aspects, rows, sig, W) {
    const { isMine, host, tileSel, tiles } = info;
    if (!host || tiles.length < 2) return false;
    const setRow = (el, r) => {
      el.setAttribute?.("style", galRowStyleText(r));
      if (!el.style) return;
      el.style.gridTemplateColumns = r.gridCols;
      el.style.setProperty?.("--row-ar", r.arStr);
      el.style.setProperty?.("--row-gap", `${r.gapSum}px`);
      el.style.setProperty?.("--row-max-h", `${r.capH}px`);
    };
    for (let i = 0; i < tiles.length; i++) {
      const btn = tiles[i], a = aspects[i];
      btn.style?.setProperty?.("--tile-ar", String(Number(a.ar.toFixed(6))));
      btn.classList?.toggle?.("is-clamped", !!a.clamped);
      if (a.known) btn.removeAttribute?.("data-ar-pending");
      else btn.setAttribute?.("data-ar-pending", "1");
    }
    const oldRows = [...(host.children || [])].filter((ch) => ch?.classList?.contains?.("gal-row"));
    const same = oldRows.length === rows.length && rows.every((r, idx) => {
      const cur = [...(oldRows[idx].querySelectorAll?.(tileSel) || [])];
      return cur.length === r.indices.length && cur.every((el, k) => el === tiles[r.indices[k]]);
    });
    if (same) {
      rows.forEach((r, idx) => setRow(oldRows[idx], r));
    } else if (typeof document !== "undefined" && typeof document.createElement === "function") {
      const firstHidden = !isMine ? (host.querySelector?.(".gal-hidden-item") || null) : null;
      const nextRows = rows.map((r) => {
        const el = document.createElement(isMine ? "span" : "div");
        el.className = "gal-row";
        setRow(el, r);
        for (const i of r.indices) el.appendChild(tiles[i]);
        return el;
      });
      for (const old of oldRows) old.remove?.();
      for (const el of nextRows) {
        if (firstHidden && firstHidden.parentElement === host) host.insertBefore(el, firstHidden);
        else host.appendChild(el);
      }
    }
    if (gal.dataset) { gal.dataset.galLayout = sig; if (W > 0) gal.dataset.galW = String(Math.round(W)); }
    return true;
  }
  function relayoutJustifiedGallery(gal, measuredW = 0) {
    if (!gal || gal.dataset?.justified !== "1") return false;
    const info = galleryHostAndTiles(gal);
    if (!info.host || info.tiles.length < 2) return false;
    const kind = gal.dataset?.galKind || (info.isMine ? "mine" : "file");
    const W = measuredW > 120 ? measuredW : ((info.host.clientWidth || 0) > 120 ? info.host.clientWidth : estimateGalleryWidth(kind));
    const aspects = info.tiles.map((b) => { const im = b.querySelector?.("img"); return galleryItemAspect(b.dataset?.img || b.dataset?.imgUrl || "", im?.naturalWidth || 0, im?.naturalHeight || 0); });
    const rows = layoutJustifiedRows(aspects, W), sig = galLayoutSig(rows, aspects);
    if (gal.dataset?.galLayout === sig) { if (gal.dataset && measuredW > 120) gal.dataset.galW = String(Math.round(W)); return false; }
    return applyJustifiedRowsToDom(gal, info, aspects, rows, sig, W);
  }
  function relayoutJustifiedGalleriesForImage(key, sourceImg = null) {
    if (!key) return;
    const gans = new Set();
    const srcGal = sourceImg?.closest?.('[data-justified="1"]');
    if (srcGal) gans.add(srcGal);
    if (typeof document !== "undefined" && typeof document.querySelectorAll === "function") {
      for (const gal of document.querySelectorAll('[data-justified="1"]')) {
        if (galleryHostAndTiles(gal).tiles.some((t) => (t.dataset?.img || t.dataset?.imgUrl || "") === key)) gans.add(gal);
      }
    }
    for (const gal of gans) withCalicoStreamScrollAnchor(gal, () => relayoutJustifiedGallery(gal));
  }
  function flushGalleryRelayout() {
    galleryRelayoutRAF = 0;
    if (!pendingGalleryRelayout.size) return;
    const batch = [...pendingGalleryRelayout], updates = [];
    pendingGalleryRelayout.clear();
    for (const gal of batch) {
      if (!gal?.isConnected || gal.hidden || gal.dataset?.justified !== "1" || gal.closest?.(".is-layout-parked")) continue;
      const info = galleryHostAndTiles(gal), w = info.host?.clientWidth || 0;
      if (!(w > 120) || info.tiles.length < 2) continue;
      if (!info.isMine && gal.closest?.("#super-thread") && w >= 320 && w <= 740) cachedCalicoGalleryW = Math.round(w);
      const prevW = Number(gal.dataset?.galW || 0);
      if (prevW > 0 && Math.abs(w - prevW) < 12 && !info.tiles.some((t) => t.hasAttribute?.("data-ar-pending"))) continue;
      const aspects = info.tiles.map((b) => { const im = b.querySelector?.("img"); return galleryItemAspect(b.dataset?.img || b.dataset?.imgUrl || "", im?.naturalWidth || 0, im?.naturalHeight || 0); });
      const rows = layoutJustifiedRows(aspects, w), sig = galLayoutSig(rows, aspects);
      if (sig === gal.dataset?.galLayout) { if (gal.dataset) gal.dataset.galW = String(Math.round(w)); continue; }
      updates.push({ gal, info, aspects, rows, sig, w });
    }
    if (!updates.length) return;
    const applyAll = () => {
      for (const u of updates) applyJustifiedRowsToDom(u.gal, u.info, u.aspects, u.rows, u.sig, u.w);
    };
    const superThread = $("#super-thread");
    if (superThread && updates.some((u) => u.gal.closest?.("#super-thread"))) {
      withCalicoStreamScrollAnchor(superThread, applyAll);
    } else {
      applyAll();
    }
  }
  function observeJustifiedGallery(gal) {
    if (!gal || gal.dataset?.justified !== "1") return;
    const host = galleryHostAndTiles(gal).host;
    if (!host) return;
    if (!observedGalleries.has(host)) {
      observedGalleries.add(host);
      if (!galleryRO && typeof ResizeObserver === "function") {
        galleryRO = new ResizeObserver((entries) => {
          for (const e of entries) {
            const g = e.target?.dataset?.justified === "1" ? e.target : e.target?.closest?.('[data-justified="1"]');
            if (g) { pendingGalleryRelayout.add(g); if (!galleryRelayoutRAF && typeof requestAnimationFrame === "function") galleryRelayoutRAF = requestAnimationFrame(flushGalleryRelayout); }
          }
        });
      }
      galleryRO?.observe(host);
    }
    pendingGalleryRelayout.add(gal);
    if (!galleryRelayoutRAF && typeof requestAnimationFrame === "function") galleryRelayoutRAF = requestAnimationFrame(flushGalleryRelayout);
  }
  function ingestEntryFileMeta(entries) {
    if (!Array.isArray(entries)) return;
    for (const e of entries) {
      const list = e?.file_meta;
      if (!Array.isArray(list)) continue;
      for (const m of list) {
        const w = Number(m?.w), h = Number(m?.h);
        if (m?.path && w > 0 && h > 0 && !thumbDims.has(m.path)) {
          thumbDims.set(m.path, { w, h });
        }
      }
    }
  }
  function syncThumbAspect(img, w, h) {
    if (!img || !(w > 0) || !(h > 0)) return;
    const btn = img.parentElement;
    if (!btn?.classList?.contains?.("thumb") && !btn?.classList?.contains?.("md-img-btn")) return;
    if (img.closest?.(".mine-media.is-grid-2, .mine-media.is-grid-3, .file-gallery:not(.is-1), .md-gallery:not(.is-1)")) return;
    if (!img.getAttribute?.("width")) {
      img.width = w;
      img.height = h;
      img.setAttribute?.("width", String(w));
      img.setAttribute?.("height", String(h));
    }
    if (btn.style && typeof btn.style.setProperty === "function") {
      btn.style.setProperty("--thumb-ar", String(Number((w / h).toFixed(6))));
      btn.style.setProperty("--thumb-nat-w", `${w}px`);
    }
  }
  function revealDecodedImg(img, key = "") {
    if (!img) return;
    const p = img.parentElement?.dataset?.img || img.parentElement?.dataset?.imgUrl || "";
    const nw = img.naturalWidth || 0, nh = img.naturalHeight || 0;
    const knownDim = p ? thumbDims.get(p) : null;
    const wasPending = !!img.parentElement?.hasAttribute?.("data-ar-pending");
    let gotNewDim = false;
    if (knownDim && knownDim.w > 0 && knownDim.h > 0) {
      syncThumbAspect(img, knownDim.w, knownDim.h);
    } else if (nw > 0 && nh > 0) {
      if (p) {
        thumbDims.set(p, { w: nw, h: nh });
        invalidateMdCacheForImage(p);
        gotNewDim = true;
      }
      syncThumbAspect(img, nw, nh);
    }
    if (p && (gotNewDim || wasPending)) relayoutJustifiedGalleriesForImage(p, img);
    if (key) decodedThumbs.add(key);
    img.classList?.remove("is-img-loading");
    if (img.closest?.("#super-thread")) compensateCalicoAsyncAnchor(img);
  }
  function watchImgDecode(img, key = "") {
    if (!img) return;
    const done = () => revealDecodedImg(img, key);
    if (img.complete && img.naturalWidth > 0) { done(); return; }
    img.addEventListener?.("load", done, { once: true });
    img.addEventListener?.("error", done, { once: true });
    if (typeof img.decode === "function") {
      img.decode().then(done, done);
    }
  }
  function applyThumbSrc(img, src, key = "") {
    if (!img || !src) return;
    const k = key || src;
    const cached = decodedThumbs.has(k);
    if (!cached) img.classList?.add("is-img-loading");
    else img.classList?.remove("is-img-loading");
    img.src = src;
    if (!cached) watchImgDecode(img, k);
  }
  const thumbLRULimit = () => (typeof matchMedia === "function" && matchMedia("(max-width: 760px)").matches) ? 60 : 120;
  function touchThumbLRU(p) {
    if (!p || !thumbs.has(p)) return;
    const v = thumbs.get(p);
    thumbs.delete(p);
    thumbs.set(p, v);
  }
  function evictThumbsLRU() {
    const max = thumbLRULimit();
    let loadedCount = 0;
    for (const v of thumbs.values()) if (v) loadedCount++;
    if (loadedCount <= max) return;
    const lbOpenSrc = (lightbox?.open && $("#lb-img")?.getAttribute?.("src")) || "";
    const candidates = [];
    const candidatePaths = new Set();
    for (const [p, url] of thumbs.entries()) {
      if (!url) continue;
      if (lbOpenSrc && lbOpenSrc === url) continue;
      if (lbTabProtected.has(url)) continue;
      candidates.push([p, url]);
      candidatePaths.add(p);
    }
    if (!candidates.length) return;

    // Single DOM collection pass for all eviction candidates.
    const btnsByPath = new Map();
    if (typeof document !== "undefined" && typeof document.querySelectorAll === "function") {
      for (const btn of document.querySelectorAll(".thumb[data-img]")) {
        const p = btn.dataset?.img;
        if (!p || !candidatePaths.has(p)) continue;
        let list = btnsByPath.get(p);
        if (!list) { list = []; btnsByPath.set(p, list); }
        list.push(btn);
      }
    }

    // Read phase: measure viewport visibility/positions before mutating any node.
    const vh = (typeof window !== "undefined" && window.innerHeight) || 900;
    const margin = 800;
    const toEvict = [];
    for (const [p, url] of candidates) {
      if (loadedCount - toEvict.length <= max) break;
      const btns = btnsByPath.get(p);
      let near = false;
      if (btns) {
        for (const btn of btns) {
          if (!btn.isConnected) continue;
          if (typeof btn.getBoundingClientRect !== "function") { near = true; break; }
          const r = btn.getBoundingClientRect();
          if ((r.width > 0 || r.height > 0) && r.bottom >= -margin && r.top <= vh + margin) {
            near = true;
            break;
          }
        }
      }
      if (!near) toEvict.push([p, url, btns]);
    }
    if (!toEvict.length) return;

    // Write phase: batch-clear src/attributes, re-observe, and revoke object URLs.
    for (const [p, url, btns] of toEvict) {
      thumbs.delete(p);
      decodedThumbs.delete(p);
      if (btns) {
        for (const btn of btns) {
          const el = btn.querySelector?.("img") || (btn.children ? [...btn.children].find((c) => c?.tagName === "IMG") : null);
          if (el && el.tagName === "IMG" && (el.parentElement == null || el.parentElement.dataset?.img === p)) {
            el.removeAttribute("src");
            if (el.dataset) delete el.dataset.asked;
            el.classList?.remove("is-img-loading");
            observeThumbImg(el);
          }
        }
      }
      invalidateMdCacheForImage(p);
      try { URL.revokeObjectURL(url); } catch {}
    }
  }
  const thumbImgAttrs = (p, extraCls = "") => {
    const src = thumbs.get(p);
    const dim = thumbDims.get(p);
    const clsParts = [];
    if (extraCls) clsParts.push(extraCls);
    if (src && !decodedThumbs.has(p)) clsParts.push("is-img-loading");
    const cls = clsParts.length ? ` class="${clsParts.join(" ")}"` : "";
    return cls + (src ? ` src="${src}"` : "") + (dim ? ` width="${dim.w}" height="${dim.h}"` : "");
  };
  function thumbSingleArAttr(p) {
    const dim = thumbDims.get(p);
    if (!dim || !(dim.w > 0) || !(dim.h > 0)) return "";
    return ` style="--thumb-ar:${Number((dim.w / dim.h).toFixed(6))};--thumb-nat-w:${dim.w}px"`;
  }
  const thumbBtn = (p, opts) => `<button type="button" class="thumb" data-img="${esc(p)}" aria-label="${esc(tx("file.viewImgTip", "查看大图 {name}", { name: p.split("/").pop() || tx("lb.image", "图片") }))}"${opts?.single === false ? "" : thumbSingleArAttr(p)}><img alt="" decoding="async" draggable="false"${thumbImgAttrs(p)}></button>`;
  // Compact thumbnails / file chips for a 1px in-place comment threadlet.
  function renderInPlaceCommentMediaHtml(r) {
    if (!r?.text || typeof parseUserParts !== "function") return "";
    const parts = parseUserParts(r.text);
    if (!parts.hasAttachments) return "";
    const imgs = parts.imgs.slice(0, 6).map((p) => thumbBtn(p, { single: false })).join("");
    const others = [...parts.videos, ...parts.files].slice(0, 4).map((p) => {
      const name = String(p).split("/").pop() || String(p);
      return `<span class="ip-file" title="${esc(name)}"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z"/><path d="M14 3v5h5"/></svg><span class="ip-file-nm">${esc(name)}</span></span>`;
    }).join("");
    if (!imgs && !others) return "";
    return `<div class="ip-media">${imgs ? `<span class="thumbs">${imgs}</span>` : ""}${others}</div>`;
  }
  // What came attached to an answer in place: its message shows nowhere but in the receipt.
  function receiptMediaHtml({ imgs, videos, files }) {
    const pics = imgs.map((p) => thumbBtn(p, { single: false })).join("");
    const chips = [...videos, ...files].map((p) => renderUserFileChipHtml(p)).join("");
    if (!pics && !chips) return "";
    return `<div class="rr-media">${pics ? `<span class="thumbs">${pics}</span>` : ""}${chips ? `<div class="att">${chips}</div>` : ""}</div>`;
  }
  // Pictures the Hub was away for, or behind a gateway's sign-in: asked again soon, then whenever it is back (01's onopen).
  const lostThumbs = new Map(); // path → times left to ask by itself
  function loadLostThumb(p) {
    const imgs = [...document.querySelectorAll(".thumb[data-img] img")].filter((el) => el.parentElement.dataset.img === p);
    if (!imgs.length) return lostThumbs.delete(p);
    for (const el of imgs) el.parentElement.classList.remove("broken");
    loadThumb(imgs[0]);
  }
  function retryLostThumbs() {
    for (const p of [...lostThumbs.keys()]) { lostThumbs.set(p, 2); loadLostThumb(p); }
  }
  async function loadThumb(img) {
    if (cachePreAuth) return;
    const p = img?.parentElement?.dataset?.img;
    if (!p) return;
    if (thumbs.get(p)) {
      touchThumbLRU(p);
      withCalicoStreamScrollAnchor(img, () => {
        applyThumbSrc(img, thumbs.get(p), p);
        const dim = thumbDims.get(p);
        if (dim) syncThumbAspect(img, dim.w, dim.h);
      });
      return;
    }
    if (thumbs.has(p)) return; // on its way; it fills every copy when it lands
    thumbs.set(p, "");
    try {
      const { outputPath: path, outputMachine: machine } = img.parentElement.dataset;
      const f = await findFile(path || p, path ? [machine] : fileTries(), path ? EXACT_QS : "", { thumbW: thumbRequestWidth() });
      if (!f || f.kind !== "image") throw 0;
      const mime = (f.isThumb && f.thumbMime) ? f.thumbMime : imgMime(path || p);
      const u = URL.createObjectURL(new Blob([f.blob], { type: mime }));
      if (f.origW > 0 && f.origH > 0 && !thumbDims.has(p)) {
        thumbDims.set(p, { w: f.origW, h: f.origH });
      }
      thumbs.delete(p);
      thumbs.set(p, u);
      lostThumbs.delete(p);
      clearFileGalleryImgFailed(p);
      thumbMeta.set(p, { size: f.size, machine: f.machine, path: f.path, isThumb: !!f.isThumb, origW: f.origW || 0, origH: f.origH || 0 });
      invalidateMdCacheForImage(p);
      withCalicoStreamScrollAnchor($("#super-thread"), () => {
        let needsGalRelayout = false;
        for (const el of document.querySelectorAll(".thumb[data-img] img")) {
          if (el.parentElement.dataset.img === p) {
            applyThumbSrc(el, u, p);
            el.parentElement.classList.remove("broken");
            if (el.parentElement.hasAttribute?.("data-ar-pending") && thumbDims.has(p)) needsGalRelayout = true;
          }
        }
        if (needsGalRelayout) relayoutJustifiedGalleriesForImage(p);
      });
      evictThumbsLRU();
    } catch (err) {
      thumbs.delete(p);
      const lost = !!(err?.hubLost || err?.gatewayAuth) || err?.name === "TypeError"; // the last: cut off halfway
      const left = lost ? lostThumbs.get(p) ?? 2 : 0;
      if (lost) lostThumbs.set(p, Math.max(0, left - 1));
      else lostThumbs.delete(p);
      if (left) { setTimeout(() => loadLostThumb(p), left > 1 ? 1000 : 3000); return; }
      const affected = new Set();
      if (img.parentElement) affected.add(img.parentElement);
      if (typeof document !== "undefined" && typeof document.querySelectorAll === "function") {
        for (const el of document.querySelectorAll(".thumb[data-img]")) {
          if (el.dataset?.img === p) affected.add(el);
        }
      }
      withCalicoStreamScrollAnchor($("#super-thread"), () => {
        for (const btn of affected) {
          const innerImg = btn.querySelector?.("img");
          innerImg?.classList?.remove("is-img-loading");
          if (!lost && btn.classList?.contains("file-gal-tile")) degradeFileGalleryTile(btn);
          else btn.classList?.add("broken");
        }
      });
      if (calicoInitialAnchor) applyInitialAnchor();
    }
  }
  // Under each Calico message, on hover (and persistently when clapped): clap (monochrome fine-line thumbs-up SVG, zero emoji), copy, quote, focus-thread (when no inline capsule), pin, and when it was said.
  const ICON_CLAP = `<svg class="clap-ico" viewBox="0 0 24 24" aria-hidden="true"><path class="clap-body" d="M15 5.88 14 10h5.83a2 2 0 0 1 1.92 2.56l-2.33 8A2 2 0 0 1 17.5 22H4a2 2 0 0 1-2-2v-8a2 2 0 0 1 2-2h2.76a2 2 0 0 0 1.79-1.11L12 2a3.13 3.13 0 0 1 3 3.88Z"/><path class="clap-seam" d="M7 10v12"/></svg>`;
  const ICON_COPY = `<svg class="ic-copy" viewBox="0 0 24 24" aria-hidden="true"><rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/></svg>`;
  const ICON_COPY_OK = `<svg class="ic-ok" viewBox="0 0 24 24" aria-hidden="true"><path d="m4 12 5 5L20 6"/></svg>`;
  const ICON_DOWNVOTE = `<svg class="dv-ico" viewBox="0 0 24 24" aria-hidden="true"><path class="dv-body" d="M15 18.12 14 14h5.83a2 2 0 0 0 1.92-2.56l-2.33-8A2 2 0 0 0 17.5 2H4a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2.76a2 2 0 0 1 1.79 1.11L12 22a3.13 3.13 0 0 0 3-3.88Z"/><path class="dv-seam" d="M7 14V2"/></svg>`;
  const clapActBtn = (id, claps = 0, extraCls = "") => {
    const n = clampClaps(claps);
    const cls = `${extraCls ? extraCls + " " : ""}clap-btn${n > 0 ? " on" : ""}`;
    return `<button type="button" class="${cls}" data-clap="${esc(id)}" data-claps="${n}" title="${esc(clapTitle(n))}" aria-label="${esc(clapAriaLabel(n))}"><span class="clap-ico-wrap" aria-hidden="true">${ICON_CLAP}</span><span class="clap-n">${n > 0 ? n : ""}</span></button>`;
  };
  function downvoteActBtn(id, downvoted = false) {
    const on = !!downvoted;
    return `<button type="button" class="downvote-btn${on ? " on" : ""}" data-downvote="${esc(id)}" data-downvoted="${on ? "1" : "0"}" aria-pressed="${on}" title="${esc(downvoteTitle(on))}" aria-label="${esc(downvoteAriaLabel())}">${ICON_DOWNVOTE}</button>`;
  }
  function downvoteNoteBtn(id, show = false) {
    return `<button type="button" class="dv-note-btn" data-dv-note="${esc(id)}" title="${esc(tx("downvote.addNoteTitle", "引用这条回复补充说明"))}"${show ? "" : " hidden"}>${esc(tx("downvote.addNote", "补一句"))}</button>`;
  }
  const pinActBtn = (id, on) => `<button type="button" class="pin-btn${on ? " on" : ""}" data-pin="${esc(id)}" aria-pressed="${!!on}" title="${esc(on ? tx("calico.unpin", "取消书签") : tx("calico.pin", "加入书签"))}" aria-label="${esc(on ? tx("calico.unpin", "取消书签") : tx("calico.pin", "加入书签"))}">${ICON_PIN}</button>`;
  const ICON_CITE_INSERT = `<svg class="ic-cite" viewBox="0 0 24 24" aria-hidden="true"><path d="M5 9h14.5M4.5 15H19M10.5 4.5 8 19.5M16 4.5 13.5 19.5"/></svg>`;
  // A deleted message may still be in an earlier page, a quoted reply or a
  // pending touch-scroll batch. Never spill it back into the new live window.
  // Other chat_revision bumps (a topic renamed or merged) keep the topic shown
  // and follow it (reconcileTopicView).
  var pendingTopicRenameAnchor = null;
  function reconcileChatDeletion(s) {
    pendingOlderCommit = null;
    stickyRenderedQuotes.clear();
    _lastRenderedSuperEntries = null;
    const hasDeletes = Array.isArray(s.deleted_entries) && s.deleted_entries.length > 0;
    const contiguous = (sup.chat_revision || 0) + 1 === s.chat_revision && hasDeletes;
    const gone = new Set(s.deleted_entries || []);
    if (typeof committingChatDeleteIds !== "undefined" && committingChatDeleteIds?.size) {
      if (contiguous) {
        for (const id of gone) committingChatDeleteIds.delete(id);
      } else {
        committingChatDeleteIds.clear();
      }
    }
    if (hasDeletes && typeof getLastUnpinnedTopicRoot === "function") {
      const recentRoot = getLastUnpinnedTopicRoot();
      if (recentRoot && (!contiguous || gone.has(recentRoot)) && typeof clearLastUnpinnedTopicIfMatch === "function") {
        clearLastUnpinnedTopicIfMatch({ rootId: recentRoot });
      }
    }
    const topicRows = tdEntries;
    if (!contiguous) {
      tdEntries = [];
      exitAnchorWindowToTail();
      olderMore = null;
    } else {
      const clean = entries => (entries || []).filter(e => !gone.has(e.id)).map(e =>
        gone.has(e.re?.entry) ? { ...e, re: null, in_place: false } : e);
      older = clean(older);
      tdEntries = clean(tdEntries);
      if (anchorWin) {
        anchorWin.entries = clean(anchorWin.entries);
        anchorWin.inPlaceEntries = clean(anchorWin.inPlaceEntries);
        if (!anchorWin.entries.length) exitAnchorWindowToTail();
      }
      invalidateEntryCaches();
    }
    const replySurvived = !!(replyTo && !gone.has(replyTo.entry) && Array.isArray(s.entries) && s.entries.some((e) => e && e.id === replyTo.entry));
    if (replyTo && (gone.has(replyTo.entry) || (!contiguous && !replySurvived))) {
      setReply(null);
    } else if (replyTo && !hasDeletes && typeof syncReplyDraftTopic === "function") {
      syncReplyDraftTopic(s);
    }
    closeSuperSearchFn?.(false);
    hideSearchPanel();
    searchQuery = "";
    searchHits = [];
    searchFlat = [];
    $("#super-search-list")?.replaceChildren();
    // Last: closing the search draws the notebook and the bar, which go by the old snapshot until s is in place.
    const renameHint = pendingTopicRenameAnchor && Date.now() - pendingTopicRenameAnchor.at < 15000 ? pendingTopicRenameAnchor : null;
    reconcileTopicView(s, { hasDeletes, contiguous, gone, hint: renameHint, rows: topicRows });
  }
  function canDeleteChatEntry(e) {
    return /^e\d+$/.test(e.id) && (!e.thread || e.thread === "chat:main");
  }
  const ICON_TRASH = `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 7h16M9 7V4h6v3M6 7l1 13h10l1-13M10 10v7m4-7v7"/></svg>`;
  function chatDeleteError(err) {
    switch (err.status) {
      case 404: return tx("calico.deleteMissing", "消息不存在或不属于主对话");
      case 409: return tx("calico.deleteChanged", "本轮消息已变化，请重新确认");
      case 500: return tx("calico.deleteFailed", "删除失败，请重试");
      default: return err.message;
    }
  }
  async function confirmChatDelete(id) {
    if (document.querySelector(".chat-delete")) return;
    const dialog = document.createElement("dialog");
    dialog.className = "ask-user is-danger chat-delete";
    dialog.setAttribute("aria-labelledby", "chat-delete-title");
    dialog.innerHTML = `<h2 id="chat-delete-title"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 6h18M9 6V3h6v3M5 6l1 14a1 1 0 0 0 1 1h10a1 1 0 0 0 1-1l1-14M10 10v7m4-7v7"/></svg>${esc(tx("calico.deleteTitle", "从主对话删除"))}</h2>
      <label><input type="radio" name="scope" value="message" checked> ${esc(tx("calico.deleteMessage", "删除此消息"))}</label>
      <label hidden><input type="radio" name="scope" value="turn"> <span></span></label>
      <ul></ul><p>${esc(tx("calico.deleteNote", "确认后有 5 秒撤销期，超时后所有设备的主对话将永久删除。尚未投递的消息会暂缓并在超时后取消发送，已派发的任务会继续运行。文件、记忆和原始会话会保留。"))}</p>
      <footer><button type="button" autofocus>${esc(tx("common.cancel", "取消"))}</button>
      <button type="button" class="confirm" disabled>${esc(tx("calico.deleteConfirm", "确认删除"))}</button></footer>`;
    dialog.addEventListener("close", () => dialog.remove(), { once: true });
    dialog.querySelector("footer button").onclick = () => dialog.close();
    document.body.append(dialog);
    dialog.showModal();
    const confirm = dialog.querySelector(".confirm");
    const turn = dialog.querySelector('[value="turn"]');
    const list = dialog.querySelector("ul");
    const remove = body => api("/api/chat/delete", { body });
    try {
      const { ids, items, queued_ids } = await remove({ id, scope: "preview" });
      if (!dialog.open) return;
      const queuedSet = new Set(Array.isArray(queued_ids) ? queued_ids : []);
      if (ids.length > 1) {
        turn.parentElement.hidden = false;
        turn.nextElementSibling.textContent = tx("calico.deleteTurn", "删除本轮对话（{n} 条）", { n: ids.length });
      }
      const preview = () => {
        list.replaceChildren();
        for (const item of items) {
          if (!turn.checked && item.id !== id) continue;
          const li = document.createElement("li");
          const who = item.role === "user" ? tx("common.you", "你") : item.role === "event" ? tx("calico.taskCard", "任务动态") : identityDisplayName();
          li.textContent = who + " · " + (item.text || item.id);
          list.append(li);
        }
      };
      dialog.onchange = preview;
      preview();
      confirm.disabled = false;
      confirm.onclick = async () => {
        const scope = turn.checked ? "turn" : "message";
        const targetIds = turn.checked ? ids.slice() : [id];
        const hasQueued = targetIds.some((eid) => queuedSet.has(eid) || sup.msg_states?.[eid]?.state === "queued");
        if (hasQueued) {
          for (const control of dialog.querySelectorAll("button, input")) control.disabled = true;
          dialog.oncancel = ev => ev.preventDefault();
          try {
            await remove({ id, scope: "hold", ids: targetIds });
          } catch (err) {
            dialog.close();
            toast(chatDeleteError(err), "attn");
            return;
          }
        }
        dialog.close();
        schedulePendingChatDelete({ id, scope, ids: targetIds, held: hasQueued });
      };
    } catch (err) {
      if (dialog.open) { dialog.close(); toast(chatDeleteError(err), "attn"); }
    }
  }
  const CHAT_DELETE_UNDO_MS = 5000;
  let chatDeleteUndoToken = 0;
  function findChatEntryRowEl(id) {
    const box = $("#super-thread");
    if (!box || !id || typeof box.querySelector !== "function") return null;
    const eid = typeof CSS !== "undefined" && typeof CSS.escape === "function" ? CSS.escape(id) : String(id).replace(/"/g, '\\"');
    const el = box.querySelector(`.msg[data-id="${eid}"], .event[data-id="${eid}"]`);
    if (!el) return null;
    return el.closest?.(".say, .mine") || el;
  }
  function captureChatDeleteFoldStates(ids) {
    const snap = new Map();
    if (!Array.isArray(ids) || !ids.length) return snap;
    for (const id of ids) {
      const row = findChatEntryRowEl(id);
      if (!row || typeof row.querySelectorAll !== "function") continue;
      const detailsOpen = [...row.querySelectorAll("details")].map((d) => !!d.open);
      const codeCollapsed = [...row.querySelectorAll(".md-code[data-foldable]")].map((b) => !!b.classList?.contains("is-collapsed"));
      if (detailsOpen.length || codeCollapsed.length) {
        snap.set(id, { detailsOpen, codeCollapsed });
      }
    }
    return snap;
  }
  function restoreChatDeleteFoldStates(snap) {
    if (!snap || !snap.size) return;
    for (const [id, st] of snap.entries()) {
      const row = findChatEntryRowEl(id);
      if (!row || typeof row.querySelectorAll !== "function") continue;
      if (st.detailsOpen?.length) {
        const details = [...row.querySelectorAll("details")];
        for (let i = 0; i < details.length && i < st.detailsOpen.length; i++) {
          details[i].open = !!st.detailsOpen[i];
          if (st.detailsOpen[i]) details[i].setAttribute?.("open", "");
          else details[i].removeAttribute?.("open");
        }
      }
      if (st.codeCollapsed?.length) {
        const blocks = [...row.querySelectorAll(".md-code[data-foldable]")];
        for (let i = 0; i < blocks.length && i < st.codeCollapsed.length; i++) {
          const wantExpanded = !st.codeCollapsed[i];
          if (typeof setCodeBlockExpanded === "function") setCodeBlockExpanded(blocks[i], wantExpanded, false);
          else blocks[i].classList?.toggle("is-collapsed", !wantExpanded);
        }
      }
    }
  }
  function renderChatUndoBar() {
    const bar = $("#chat-undo-bar");
    const msg = $("#chat-undo-msg");
    const btn = $("#chat-undo-btn");
    if (!bar) return;
    const item = pendingChatDelete;
    if (!item) {
      bar.classList?.remove("is-open");
      bar.setAttribute?.("aria-hidden", "true");
      if (btn) btn.tabIndex = -1;
      return;
    }
    const secs = Math.max(1, Math.ceil((item.deadline - Date.now()) / 1000));
    const n = item.ids.length;
    if (msg) {
      msg.textContent = n > 1
        ? tx("calico.deleteUndoCount", "已删除 {n} 条消息 · {s}s", { n, s: secs })
        : tx("calico.deleteUndoSingle", "已删除此消息 · {s}s", { s: secs });
    }
    if (btn) {
      btn.textContent = tx("calico.deleteUndo", "撤销");
      btn.tabIndex = 0;
    }
    bar.setAttribute?.("aria-hidden", "false");
    bar.classList?.add("is-open");
  }
  function hideChatUndoBar() {
    const bar = $("#chat-undo-bar");
    const btn = $("#chat-undo-btn");
    if (!bar) return;
    bar.classList?.remove("is-open");
    bar.setAttribute?.("aria-hidden", "true");
    if (btn) btn.tabIndex = -1;
  }
  function rerenderAfterPendingChatDelete(foldSnap = null) {
    invalidateEntryCaches();
    _lastRenderedSuperEntries = null;
    renderSuper({ force: true, noEnterAnim: true });
    renderPendingBar();
    if (typeof renderPinsUI === "function") renderPinsUI();
    if (foldSnap) restoreChatDeleteFoldStates(foldSnap);
  }
  function chatDeletePayload(item) {
    return item.scope === "turn"
      ? { id: item.id, scope: "turn", ids: item.ids }
      : { id: item.id, scope: "message" };
  }
  function schedulePendingChatDelete({ id, scope, ids, held = false }) {
    if (pendingChatDelete) {
      void flushPendingChatDelete({ immediate: true });
    }
    const cleanIds = Array.isArray(ids) && ids.length ? ids.slice() : [id];
    const idSet = new Set(cleanIds);
    const foldSnap = captureChatDeleteFoldStates(cleanIds);
    for (const eid of cleanIds) markSuperAnimatedKey(eid);
    let prevReplyTo = null;
    if (replyTo && idSet.has(replyTo.entry)) {
      prevReplyTo = { ...replyTo };
      setReply(null);
    }
    const token = ++chatDeleteUndoToken;
    const item = {
      token,
      id,
      scope: scope === "turn" ? "turn" : "message",
      ids: cleanIds,
      idSet,
      held: !!held,
      prevReplyTo,
      foldSnap,
      deadline: Date.now() + CHAT_DELETE_UNDO_MS,
      timer: 0,
      tickTimer: 0,
      committed: false,
    };
    pendingChatDelete = item;
    item.timer = setTimeout(() => {
      void flushPendingChatDelete({ token });
    }, CHAT_DELETE_UNDO_MS);
    item.tickTimer = setInterval(() => {
      if (pendingChatDelete !== item) {
        clearInterval(item.tickTimer);
        return;
      }
      renderChatUndoBar();
    }, 500);
    rerenderAfterPendingChatDelete();
    renderChatUndoBar();
    return item;
  }
  function restoreReplySnapshot(prev) {
    if (!prev?.entry || replyTo) return;
    const hit = findChatEntryById(prev.entry) || {
      id: prev.entry,
      role: prev.who === tx("common.you", "你") ? "user" : "calico",
      text: prev.text || "",
    };
    setReply(hit, {
      focus: false,
      mode: prev.mode,
      ...(prev.excerpt ? { excerptText: prev.text } : {}),
      ...(prev.topic ? { topic: prev.topic } : {}),
    });
  }
  function undoPendingChatDelete() {
    const item = pendingChatDelete;
    if (!item || item.committed) return false;
    clearTimeout(item.timer);
    clearInterval(item.tickTimer);
    pendingChatDelete = null;
    hideChatUndoBar();
    if (item.held) {
      api("/api/chat/delete", { body: { id: item.id, scope: "release", ids: item.ids } }).catch(() => {});
    }
    restoreReplySnapshot(item.prevReplyTo);
    rerenderAfterPendingChatDelete(item.foldSnap);
    return true;
  }
  async function commitChatDeleteItem(item, { keepalive = false } = {}) {
    if (!item || item.committed) return;
    item.committed = true;
    const payload = chatDeletePayload(item);
    if (keepalive) {
      if (typeof fetch === "function") {
        try {
          const r = routeReq("/api/chat/delete", payload);
          const headers = { "Content-Type": "application/json" };
          if (r.hub) headers.Authorization = "Bearer " + r.hub.token;
          fetch(r.url, {
            method: "POST",
            headers,
            body: r.body,
            credentials: r.hub ? "omit" : "same-origin",
            keepalive: true,
          }).catch(() => {});
        } catch {}
      }
      return;
    }
    for (const eid of item.ids) committingChatDeleteIds.add(eid);
    try {
      await api("/api/chat/delete", { body: payload });
      let refreshed = false;
      try {
        applyLiveSuper(await api("/api/super"));
        refreshed = true;
      } catch {}
      if (refreshed) {
        for (const eid of item.ids) committingChatDeleteIds.delete(eid);
      } else {
        setTimeout(() => {
          let changed = false;
          for (const eid of item.ids) {
            if (committingChatDeleteIds.delete(eid)) changed = true;
          }
          if (changed) rerenderAfterPendingChatDelete();
        }, 4000);
      }
    } catch (err) {
      for (const eid of item.ids) committingChatDeleteIds.delete(eid);
      if (err?.status === 404) {
        try { applyLiveSuper(await api("/api/super")); } catch {}
        return;
      }
      if (item.held) {
        api("/api/chat/delete", { body: { id: item.id, scope: "release", ids: item.ids } }).catch(() => {});
      }
      restoreReplySnapshot(item.prevReplyTo);
      rerenderAfterPendingChatDelete(item.foldSnap);
      toast(chatDeleteError(err), "attn");
    }
  }
  function flushPendingChatDelete(opts = {}) {
    const item = pendingChatDelete;
    if (!item) return null;
    if (opts.token && item.token !== opts.token) return null;
    clearTimeout(item.timer);
    clearInterval(item.tickTimer);
    pendingChatDelete = null;
    hideChatUndoBar();
    return commitChatDeleteItem(item, { keepalive: !!opts.keepalive });
  }
  // .msg-acts pieces shared by the main conversation and pane chats (#thread).
  function copyActBtnHtml(attr) {
    const label = esc(tx("common.copy", "复制"));
    return `<button type="button" class="copy-btn" ${attr} title="${label}" aria-label="${label}">${ICON_COPY}${ICON_COPY_OK}</button>`;
  }
  function actTimeHtml(at, title = "") {
    return at ? `<span class="t"${title ? ` title="${esc(title)}"` : ""}>${esc(sepTime(at))}</span>` : "";
  }
  // 1px single speech-bubble line icon (same 24 viewBox / stroke as copy and #).
  const ICON_COMMENT = `<svg class="ic-comment" viewBox="0 0 24 24" aria-hidden="true"><path d="M20.5 14.5a2 2 0 0 1-2 2h-10L4 20.5v-15a2 2 0 0 1 2-2h12.5a2 2 0 0 1 2 2z"/></svg>`;
  const commentActBtn = (id, cmt = null) => {
    const open = !!cmt?.open;
    const draft = !open && !!cmt?.hasDraft;
    const lbl = esc(tx("calico.comment", "评论"));
    return `<button type="button" class="re-btn${open ? " is-active" : ""}${draft ? " has-draft" : ""}" data-re="${esc(id)}" aria-expanded="${open ? "true" : "false"}" title="${lbl}" aria-label="${lbl}">${ICON_COMMENT}</button>`;
  };
  function applyCommentBtnState(btn, cmt = null) {
    if (!btn) return;
    const open = !!cmt?.open;
    const draft = !open && !!cmt?.hasDraft;
    btn.classList?.toggle?.("is-active", open);
    btn.classList?.toggle?.("has-draft", draft);
    const exp = open ? "true" : "false";
    if (btn.getAttribute?.("aria-expanded") !== exp) btn.setAttribute?.("aria-expanded", exp);
    const lbl = tx("calico.comment", "评论");
    if (btn.getAttribute?.("title") !== lbl) {
      btn.setAttribute?.("title", lbl);
      btn.setAttribute?.("aria-label", lbl);
    }
  }
  const msgActs = (e, at, pinned = false, focusRoot = "", claps = 0, copyOpenTarget = null, downvoted = false, dvNote = false, includeGrounding = false, cmt = null) => e.id ? `<div class="msg-acts">
      ${includeGrounding && typeof renderGroundingHintBtnHtml === "function" ? renderGroundingHintBtnHtml(e, "main") : ""}
      ${copyOpenTarget ? renderCopyOpenBtnHtml(e.id, copyOpenTarget, "main") : ""}
      ${clapActBtn(e.id, claps)}
      ${downvoteActBtn(e.id, downvoted)}
      ${downvoteNoteBtn(e.id, downvoted && dvNote)}
      <span class="act-sep" aria-hidden="true"></span>
      ${copyActBtnHtml(`data-copy="${esc(e.id)}"`)}
      ${pinActBtn(e.id, pinned)}
      ${commentActBtn(e.id, cmt)}
      ${msgMoreBtn(e.id, focusRoot)}
      ${actTimeHtml(at)}</div>` : "";
  // Under your own message, at its right edge: when you said it, copy, pin, and the rest.
  const mineActs = (e, at, pinned = false, focusRoot = "") => e.id ? `<div class="msg-acts">${actTimeHtml(at)}
      ${copyActBtnHtml(`data-copy="${esc(e.id)}"`)}
      ${pinActBtn(e.id, pinned)}
      ${msgMoreBtn(e.id, focusRoot)}</div>` : "";
  // What a message's bar leaves out is behind its "···": one menu for them all, which the browser opens and closes.
  // Its items carry what the page's click listeners go by, so those answer them as they do any button.
  const msgMoreBtn = (id, rootId = "") => {
    if (!/^e\d+$/.test(String(id))) return "";
    const lbl = esc(tx("common.more", "更多"));
    return `<button type="button" class="msg-more-btn" data-msg-more="${esc(id)}" data-root="${esc(rootId)}" popovertarget="msg-more-menu" title="${lbl}" aria-label="${lbl}"><svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="5" cy="12" r="1.6"/><circle cx="12" cy="12" r="1.6"/><circle cx="19" cy="12" r="1.6"/></svg></button>`;
  };
  function msgMoreItems(e, rootId) {
    const id = esc(e.id), item = (cls, attrs, icon, label) => `<button type="button" class="tsb-more-item ${cls}" ${attrs}>${icon}<span>${esc(label)}</span></button>`;
    return [
      item("cite-act-btn", `data-cite="${id}"`, ICON_CITE_INSERT, tx("calico.citeInsert", "插入 # 引用")),
      e.role !== "user" && item("share-btn", `data-share="${id}"`, ICON_SHARE, tx("share.btnTitle", "生成分享图")),
      rootId && !isSameActiveTopicTarget(rootId) && item("focus-btn", `data-open-thread="${esc(rootId)}" data-focus-msg="${id}"`, ICON_TOPIC, tx("calico.focusThread", "话题专注")),
      canDeleteChatEntry(e) && `<hr class="tsb-more-sep">${item("delete-chat-btn", `data-delete-chat="${id}" aria-haspopup="dialog"`, ICON_TRASH, tx("calico.deleteMessage", "删除此消息"))}`,
    ].filter(Boolean).join("");
  }
  const msgMoreMenu = $("#msg-more-menu"), isMsgMoreOpen = () => !!msgMoreMenu?.matches?.(":popover-open");
  function closeMsgMore() {
    if (isMsgMoreOpen()) msgMoreMenu.hidePopover?.();
  }
  const placeMsgMore = () => anchorPopover(msgMoreMenu, msgMoreMenu._btn, { align: msgMoreMenu._btn.closest(".mine") ? "end" : "start", transformOrigin: true, useVisualViewport: true });
  document.addEventListener("click", (ev) => {
    const btn = ev.target.closest(".msg-more-btn[data-msg-more]");
    if (!btn) return;
    const e = findChatEntryById(btn.dataset.msgMore);
    if (!e) { ev.preventDefault(); return; }
    if (msgMoreMenu._btn !== btn) closeMsgMore(); // open for another message: this press would only shut it
    msgMoreMenu._btn = btn;
    msgMoreMenu.firstElementChild.innerHTML = msgMoreItems(e, btn.dataset.root);
    msgMoreMenu._msg = btn.closest(".say, .mine")?.querySelector(".msg");
    requestAnimationFrame(placeMsgMore); // shown by now, not painted yet
  });
  msgMoreMenu?.addEventListener("beforetoggle", (ev) => {
    const open = ev.newState === "open", msg = msgMoreMenu._msg;
    if (open) msgMoreMenu._pinned = !msg?.classList.contains("show-time"); // the bar stays while its menu is open
    if (msgMoreMenu._pinned) msg?.classList.toggle("show-time", open);
  });
  msgMoreMenu?.addEventListener("click", (ev) => { if (ev.target.closest("button")) closeMsgMore(); });
  // It goes with its button as the chat scrolls, to follow a reply being written too, until that is out of sight.
  document.addEventListener("scroll", (ev) => {
    if (!isMsgMoreOpen() || !ev.target.contains(msgMoreMenu._btn)) return;
    const b = msgMoreMenu._btn.getBoundingClientRect(), box = (ev.target.getBoundingClientRect ? ev.target : document.documentElement).getBoundingClientRect();
    if (b.top < box.top || b.bottom > box.bottom) closeMsgMore();
    else placeMsgMore();
  }, true);
  // It is the first thing Escape closes. Before iOS 18.3 a tap elsewhere is not the browser's to answer.
  window.addEventListener?.("hashchange", closeMsgMore);
  document.addEventListener("keydown", (ev) => {
    if (ev.key !== "Escape" || ev.isComposing || !isMsgMoreOpen()) return;
    ev.preventDefault();
    ev.stopPropagation();
    closeMsgMore();
  }, true);
  document.addEventListener("pointerdown", (ev) => { if (isMsgMoreOpen() && !ev.target.closest("#msg-more-menu, .msg-more-btn")) closeMsgMore(); }, true);
  if (typeof $ === "function") {
    $("#chat-undo-btn")?.addEventListener?.("click", (ev) => {
      ev.preventDefault();
      undoPendingChatDelete();
    });
  }
  if (typeof window !== "undefined" && typeof window.addEventListener === "function") {
    window.addEventListener("pagehide", () => {
      flushPendingChatDelete({ keepalive: true });
    });
    window.addEventListener("calico:lang", () => {
      if (pendingChatDelete) renderChatUndoBar();
    });
  }
  function copyTextSync(t) {
    // Sync textarea fallback (works on HTTP LAN & inside showModal dialogs).
    const ta = Object.assign(document.createElement("textarea"), { value: t });
    ta.setAttribute("readonly", "");
    ta.style.cssText = "position:fixed;inset-block-start:0;inset-inline-start:0;width:1px;height:1px;padding:0;border:0;opacity:0;pointer-events:none";
    const prevFocus = document.activeElement;
    const host = document.querySelector("dialog[open]") || document.body;
    host.append(ta);
    try {
      ta.focus?.({ preventScroll: true });
      ta.select?.();
      ta.setSelectionRange?.(0, String(t).length);
      return document.execCommand("copy");
    } catch {
      return false;
    } finally {
      ta.remove();
      if (prevFocus && prevFocus !== ta && typeof prevFocus.focus === "function") {
        try { prevFocus.focus({ preventScroll: true }); } catch {}
      }
    }
  }
  function copyTextForGesture(t) {
    const text = String(t ?? ""), syncOk = copyTextSync(text);
    if (navigator.clipboard?.writeText && window.isSecureContext) {
      let p;
      try { p = Promise.resolve(navigator.clipboard.writeText(text)).then(() => true, () => false); } catch { p = Promise.resolve(false); }
      return { syncOk, promise: p.then((ok) => ok || syncOk) };
    }
    return { syncOk, promise: Promise.resolve(syncOk) };
  }
  async function copyText(t) {
    if (navigator.clipboard?.writeText && window.isSecureContext) {
      if (document.activeElement?.tagName === "IFRAME" && copyTextSync(t)) return true;
      try {
        window.focus?.();
        await navigator.clipboard.writeText(t);
        return true;
      } catch {}
    }
    return copyTextSync(t);
  }
  function flashCopyButtonOk(button, ms = 1500) {
    if (!button || typeof button.setAttribute !== "function") return;
    clearTimeout(button._copyOkTimer);
    button.setAttribute("data-copied", "");
    button._copyOkTimer = setTimeout(() => {
      button.removeAttribute("data-copied");
    }, ms);
  }
  // One copy, one toast. A success flashes the button's check state and the shared check toast names what was
  // copied; a failure drops any stale check and speaks only its own message (never a green check).
  function reportCopy(button, ok, okMsg = "", failMsg = "", failKind = "attn") {
    if (ok) {
      flashCopyButtonOk(button, 1500);
      toast(okMsg || tx("common.copied", "已复制"), "ok");
      return;
    }
    if (button && typeof button.removeAttribute === "function") {
      clearTimeout(button._copyOkTimer);
      button.removeAttribute("data-copied");
    }
    toast(failMsg || tx("common.copyFailed", "复制失败"), failKind);
  }
  async function invokeCopy(button, target) {
    const isFv = button?.id === "fv-copy" || target?.id === "fv-code-src" || target?.id === "fv-body";
    const isRv = button?.id === "rv-copy" || target?.id === "rv-code-src" || target?.id === "rv-body";
    const cur = isFv ? fvCur : isRv ? rvCur : null;
    if (cur) {
      const copiedMsg = cur.kind === "html" ? tx("file.copiedHtml", "已复制 HTML 源码") : tx("file.copiedAll", "已复制全文");
      if (cur.truncated) {
        if (cur.size > FILE_COPY_MAX) {
          reportCopy(button, false, "", cur.size > FILE_DL_MAX ? tx("file.dlTooBig", "文件超过 100 MB，无法通过网页直接下载") : tx("file.copyTooLarge", "文件超过 20 MB，请点下载按钮获取完整原件"));
          return;
        }
        try {
          const full = await fetchFullTextForCopy(cur);
          const ok = await copyText(full);
          reportCopy(button, ok, copiedMsg, tx("file.loadedClickAgain", "完整全文已加载，再点一次即可复制"), "");
        } catch (err) {
          reportCopy(button, false, "", err?.message || tx("common.copyFailed", "复制失败"));
        }
        return;
      }
      if (typeof cur.rawText !== "string" || !cur.rawText.length) {
        reportCopy(button, false, "", tx("file.emptyContent", "文件内容为空"), "");
        return;
      }
      const ok = await copyText(cur.rawText);
      reportCopy(button, ok, copiedMsg, tx("file.copyManualFallback", "复制失败，请手动选中或下载原件"));
      return;
    }
    const text = target?.textContent || "";
    if (!text) return;
    reportCopy(button, await copyText(text));
  }
  if ("CommandEvent" in window) {
    document.addEventListener("command", (ev) => {
      if (ev.command === "--copy") invokeCopy(ev.source, ev.target);
    }, true);
    // Safety net: if a dynamic commandfor target isn't in DOM, Chromium skips the command event silently.
    document.addEventListener("click", (ev) => {
      const btn = ev.target?.closest?.('button[command="--copy"]');
      if (!btn) return;
      const forId = btn.getAttribute("commandfor");
      if (forId && document.getElementById(forId)) return;
      invokeCopy(btn, null);
    });
  } else {
    document.addEventListener("click", (ev) => {
      const btn = ev.target?.closest?.('button[command="--copy"]');
      if (!btn) return;
      const forId = btn.getAttribute("commandfor");
      const target = forId ? document.getElementById(forId) : null;
      invokeCopy(btn, target);
    });
  }
  let clapLongPress = null;
  let suppressClapClickId = "";
  let suppressClapClickUntil = 0;
  function cancelClapLongPress(fromUp = false) {
    if (!clapLongPress) return;
    clearTimeout(clapLongPress.timer);
    if (fromUp && clapLongPress.fired) {
      suppressClapClickId = clapLongPress.id;
      suppressClapClickUntil = Date.now() + 120;
    }
    clapLongPress = null;
  }
  document.addEventListener("pointerdown", (ev) => {
    cancelClapLongPress(false);
    suppressClapClickId = "";
    suppressClapClickUntil = 0;
    if (ev.button && ev.button !== 0) return;
    const cb = ev.target?.closest?.(".clap-btn[data-clap]");
    if (!cb) return;
    const id = cb.dataset.clap || "";
    if (!id || effectiveClaps(id) <= 0) return;
    const lp = {
      id,
      fired: false,
      x: ev.clientX || 0,
      y: ev.clientY || 0,
      timer: setTimeout(() => {
        if (clapLongPress !== lp) return;
        lp.fired = true;
        suppressClapClickId = id;
        suppressClapClickUntil = Date.now() + 650;
        try { navigator.vibrate?.(12); } catch {}
        handleClapReset(id);
      }, CLAP_LONG_PRESS_MS),
    };
    clapLongPress = lp;
  });
  document.addEventListener("pointermove", (ev) => {
    if (!clapLongPress || clapLongPress.fired) return;
    const dx = (ev.clientX || 0) - clapLongPress.x;
    const dy = (ev.clientY || 0) - clapLongPress.y;
    if (dx * dx + dy * dy > 100) cancelClapLongPress(false);
  });
  document.addEventListener("pointerup", () => cancelClapLongPress(true));
  document.addEventListener("pointercancel", () => cancelClapLongPress(false));
  document.addEventListener("contextmenu", (ev) => {
    const cb = ev.target?.closest?.(".clap-btn[data-clap]");
    if (!cb) return;
    const id = cb.dataset.clap || "";
    if (!id || effectiveClaps(id) <= 0) return;
    ev.preventDefault();
    cancelClapLongPress();
    handleClapReset(id);
  });
  document.addEventListener("keydown", (ev) => {
    if (ev.key !== "Backspace" && ev.key !== "Delete") return;
    const cb = ev.target?.closest?.(".clap-btn[data-clap]");
    if (!cb) return;
    const id = cb.dataset.clap || "";
    if (!id || effectiveClaps(id) <= 0) return;
    ev.preventDefault();
    handleClapReset(id);
  });
  document.addEventListener("pointerover", (ev) => {
    const nb = ev.target?.closest?.(".dv-note-btn[data-dv-note]");
    if (!nb || nb.hidden) return;
    if (ev.relatedTarget && nb.contains?.(ev.relatedTarget)) return;
    setDownvoteNoteHold(nb.dataset?.dvNote || "", "hover", true);
  });
  document.addEventListener("pointerout", (ev) => {
    const nb = ev.target?.closest?.(".dv-note-btn[data-dv-note]");
    if (!nb) return;
    if (ev.relatedTarget && nb.contains?.(ev.relatedTarget)) return;
    setDownvoteNoteHold(nb.dataset?.dvNote || "", "hover", false);
  });
  document.addEventListener("focusin", (ev) => {
    const nb = ev.target?.closest?.(".dv-note-btn[data-dv-note]");
    if (!nb || nb.hidden) return;
    setDownvoteNoteHold(nb.dataset?.dvNote || "", "focus", true);
  });
  document.addEventListener("focusout", (ev) => {
    const nb = ev.target?.closest?.(".dv-note-btn[data-dv-note]");
    if (!nb) return;
    setDownvoteNoteHold(nb.dataset?.dvNote || "", "focus", false);
  });
  document.addEventListener("click", async (ev) => {
    const cb = ev.target.closest(".clap-btn[data-clap]");
    if (cb) {
      ev.preventDefault();
      const id = cb.dataset.clap || "";
      if (id && suppressClapClickId === id && Date.now() < suppressClapClickUntil) {
        suppressClapClickId = "";
        suppressClapClickUntil = 0;
        return;
      }
      handleClapClick(id, cb);
      return;
    }
    const dvb = ev.target.closest(".downvote-btn[data-downvote]");
    if (dvb) {
      ev.preventDefault();
      handleDownvoteClick(dvb.dataset.downvote || "", dvb);
      return;
    }
    const dvn = ev.target.closest(".dv-note-btn[data-dv-note]");
    if (dvn) {
      ev.preventDefault();
      ev.stopPropagation();
      handleDownvoteNoteClick(dvn.dataset.dvNote || "");
      return;
    }
    const del = ev.target.closest("button[data-delete-chat]");
    if (del) { ev.preventDefault(); confirmChatDelete(del.dataset.deleteChat); return; }
    const pb = ev.target.closest(".pin-btn[data-pin]");
    if (pb) { ev.preventDefault(); togglePin(pb.dataset.pin); return; }
    const coBtn = ev.target.closest("[data-copy-open]");
    if (coBtn) {
      ev.preventDefault();
      const entryId = coBtn.dataset.copyOpen || "";
      const all = chatEntries(), entry = all.find((x) => x?.id === entryId) || findChatEntryById(entryId);
      const byId = new Map();
      for (const x of all) if (x?.id) byId.set(x.id, x);
      const resolved = entry ? resolveEntrySourceTarget(entry, byId) : null;
      const safeHref = resolved?.url || parseSafeSourceUrl(coBtn.dataset.sourceUrl);
      if (!safeHref) return;
      const plain = entry ? formatCopyOpenPlainText(entry.text) : "";
      const copyRes = plain ? copyTextForGesture(plain) : { syncOk: false, promise: Promise.resolve(false) };
      const openOpts = { handoff: resolved ? !!resolved.handoff : coBtn.dataset.sourceHandoff === "1", preferPopup: !isStandaloneMode(), preserveClipboard: true, fromButton: true };
      openSafeExternalUrl(safeHref, openOpts);
      const shouldAutoCheck = isPendingCheckOnlyEntry(entry, all);
      const onCopyOpenDone = (ok) => {
        if (!ok || !entryId) return;
        markCopyOpenUsed(entryId);
        syncCopyOpenButtons(entryId, resolved || { url: safeHref, label: coBtn.dataset.sourceLabel || "", handoff: openOpts.handoff }, true);
        if (shouldAutoCheck && isPendingCheckOnlyEntry(findChatEntryById(entryId) || entry)) {
          void dismissPending(entryId, { silent: true, keepalive: true });
        }
      };
      if (openOpts.blocked) {
        copyRes.promise.then((ok) => toast(ok ? tx("calico.copiedPopupBlocked", "已复制回复，浏览器拦截了外部窗口") : tx("common.extLinkBlocked", "未能打开外部链接，请右键选择在浏览器中打开"), "attn"));
      } else if (copyRes.syncOk) {
        onCopyOpenDone(true);
        toast(tx("calico.copiedAndOpened", "已复制并跳转"), "ok");
      } else {
        copyRes.promise.then((ok) => {
          onCopyOpenDone(ok);
          toast(ok ? tx("calico.copiedAndOpened", "已复制并跳转") : tx("calico.openedCopyFailed", "已打开来源，复制失败"), ok ? "ok" : "attn");
        });
      }
      return;
    }
    const grb = ev.target.closest("[data-grounding-verify]");
    if (grb) {
      ev.preventDefault();
      if (typeof requestGroundingVerify === "function") requestGroundingVerify(grb);
      return;
    }
    const sb = ev.target.closest("[data-share]");
    if (sb) {
      ev.preventDefault();
      openShareCardForEntry(sb.dataset.share || "");
      return;
    }
    const b = ev.target.closest("[data-copy]");
    if (!b) return;
    const e = findChatEntryById(b.dataset.copy);
    if (e) {
      if (!String(e.text || "").trim() && isStructuredExternalQuote(e.re)) {
        reportCopy(b, await copyText(e.re.text));
        return;
      }
      const ok = await copyText(e.text);
      if (!ok) return reportCopy(b, false);
      flashCopyButtonOk(b, 1500);
      toast(tx("common.copied", "已复制"), "ok");
    }
  });
  function findEntryForGrounding(entryId) {
    if (!entryId) return null;
    if (typeof findChatEntryById === "function") {
      const hit = findChatEntryById(entryId);
      if (hit) return hit;
    }
    if (typeof allKnownEntries === "function") {
      const all = allKnownEntries();
      for (let i = all.length - 1; i >= 0; i--) {
        if (all[i]?.id === entryId) return all[i];
      }
    }
    return null;
  }
  function resolveEntryTopicForVerify(entry) {
    if (!entry) return "";
    const direct = typeof cleanTopicText === "function" ? cleanTopicText(entry.topic) : String(entry.topic || "").trim();
    if (direct) return direct;
    if (entry.id && typeof computeReplyThreads === "function" && typeof allKnownEntries === "function") {
      const info = computeReplyThreads(allKnownEntries());
      const rootId = info?.allMsgToRoot?.get(entry.id) || "";
      const th = rootId ? info.allThreads?.get(rootId) : null;
      const thTopic = typeof cleanTopicText === "function" ? cleanTopicText(th?.topic) : String(th?.topic || "").trim();
      if (thTopic) return thTopic;
    }
    return "";
  }
  function refreshGroundingVerifyUi() {
    if (typeof renderSuper === "function") renderSuper();
  }
  function clearGroundingVerifyConfirm(onlyEntryId = "") {
    const prevId = groundingVerifyConfirmId;
    if (!prevId) return false;
    if (onlyEntryId && prevId !== onlyEntryId) return false;
    if (groundingVerifyConfirmTimer) {
      clearTimeout(groundingVerifyConfirmTimer);
      groundingVerifyConfirmTimer = null;
    }
    const prevFallbackEl = groundingVerifyConfirmFallbackEl;
    groundingVerifyConfirmFallbackEl = null;
    groundingVerifyConfirmId = "";
    const wasConfirming = groundingVerifyState.get(prevId) === "confirming";
    if (wasConfirming) groundingVerifyState.delete(prevId);
    if (wasConfirming && typeof syncGroundingVerifyButtons === "function") {
      syncGroundingVerifyButtons(prevId, null, prevFallbackEl);
    }
    return wasConfirming;
  }
  function armGroundingVerifyConfirm(entryId, entry, triggerEl) {
    if (!entryId || !entry) return;
    if (groundingVerifyConfirmId && groundingVerifyConfirmId !== entryId) {
      clearGroundingVerifyConfirm();
    } else if (groundingVerifyConfirmTimer) {
      clearTimeout(groundingVerifyConfirmTimer);
      groundingVerifyConfirmTimer = null;
    }
    groundingVerifyState.set(entryId, "confirming");
    groundingVerifyConfirmId = entryId;
    groundingVerifyConfirmFallbackEl = triggerEl || null;
    groundingVerifyConfirmTimer = setTimeout(() => {
      clearGroundingVerifyConfirm(entryId);
    }, GROUNDING_VERIFY_CONFIRM_MS);
    if (typeof syncGroundingVerifyButtons === "function") {
      syncGroundingVerifyButtons(entryId, entry, triggerEl);
    }
  }
  document.addEventListener("keydown", (ev) => {
    if (ev.key !== "Escape" || !groundingVerifyConfirmId) return;
    const grb = ev.target?.closest?.("[data-grounding-verify]");
    if (grb && String(grb.dataset?.groundingVerify || "").trim() === groundingVerifyConfirmId) {
      ev.preventDefault();
      ev.stopPropagation();
      clearGroundingVerifyConfirm(groundingVerifyConfirmId);
    }
  });
  async function requestGroundingVerify(triggerEl) {
    if (!triggerEl || triggerEl.disabled || triggerEl.getAttribute?.("aria-disabled") === "true") return;
    const entryId = String(triggerEl.dataset?.groundingVerify || "").trim();
    if (!entryId) return;
    const curState = groundingVerifyState.get(entryId);
    if (curState === "sending" || curState === "sent") return;
    const entry = findEntryForGrounding(entryId);
    if (!entry || !resolveEntryGrounding(entry)) return;
    if (curState !== "confirming") {
      armGroundingVerifyConfirm(entryId, entry, triggerEl);
      return;
    }
    if (groundingVerifyConfirmId === entryId) {
      if (groundingVerifyConfirmTimer) {
        clearTimeout(groundingVerifyConfirmTimer);
        groundingVerifyConfirmTimer = null;
      }
      groundingVerifyConfirmFallbackEl = null;
      groundingVerifyConfirmId = "";
    }
    const promptText = tx("grounding.verifyPrompt", "请调工具核对一下上面这条回复里的关键信息，与实况一致就确认，有出入再说明");
    const entryTopic = resolveEntryTopicForVerify(entry);
    const reObj = { entry: entry.id, who: "Calico", text: entry.text || "" };
    const mainSc = view === "calico" ? viewScroller("calico") : null;
    const commitRead = (!anchorWin && isCalicoNearBottom(mainSc)) || computeUnreadInfo().count === 0;
    groundingVerifyState.set(entryId, "sending");
    if (typeof syncGroundingVerifyButtons === "function") syncGroundingVerifyButtons(entryId, entry, triggerEl);
    try {
      await sendSuper(promptText, reObj, false, undefined, {
        replyTo: entry.id,
        topic: entryTopic,
        scrollBottom: true,
        commitRead,
      });
      groundingVerifyState.set(entryId, "sent");
      if (typeof syncGroundingVerifyButtons === "function") syncGroundingVerifyButtons(entryId, entry, triggerEl);
      refreshGroundingVerifyUi();
    } catch (err) {
      groundingVerifyState.delete(entryId);
      if (typeof syncGroundingVerifyButtons === "function") syncGroundingVerifyButtons(entryId, entry, triggerEl);
      refreshGroundingVerifyUi();
      toast(err?.message || tx("grounding.verifyFailed", "核查请求发送失败"), "attn");
    }
  }
  // A reply's quote: opens its topic when it is in one, else goes to the message. In a topic it goes to the message,
  // opening that one's own topic if it is in another.
  document.addEventListener("click", (e) => {
    const agentTh = e.target.closest(".item-th-btn[data-agent-thread]");
    if (agentTh) {
      e.preventDefault();
      openThreadFromAnywhere(agentTh.dataset.agentThread, agentTh.dataset.agentFocus || "");
      return;
    }
    const openTh = e.target.closest("[data-open-thread]");
    if (openTh) {
      e.preventDefault();
      if (activeThreadRoot && openTh.matches(".re")) {
        if (openTh.dataset.goto) {
          const from = openTh.closest(".say, .mine")?.querySelector(".msg[data-id]")?.dataset.id;
          jumpToEntry(openTh.dataset.goto, { recordReturn: from || true, fromTopicQuote: true, ...(e.detail === 0 ? { focus: true } : {}) });
          return;
        }
        if (isSameActiveTopicTarget(openTh.dataset.openThread)) return;
      }
      openThreadDrawer(openTh.dataset.openThread, openTh.dataset.focusMsg || "", openTh.dataset.focusMsg || "");
      return;
    }
    const ref = e.target.closest("a.cite-pill[data-ref], a.worker-link[data-ref]");
    if (ref) {
      e.preventDefault();
      openRef(ref.dataset.ref);
      return;
    }
    const a = e.target.closest("a.cite-pill[data-goto], a.re[data-goto], a.re[data-goto-worker], a.mine-reply-jump[data-goto], a.inplace-reply[data-goto]");
    if (!a) return;
    e.preventDefault();
    const focus = e.detail === 0 && a.matches(":focus-visible");
    if (a.dataset.goto) {
      const originMsg = a.closest?.("#v-calico .msg[data-id]")
        || a.closest?.("#v-calico .mine")?.querySelector?.(".msg[data-id]");
      const originId = originMsg?.dataset?.id || "";
      const isCite = !!a.classList?.contains("cite-pill");
      const isInPlaceReply = !!a.classList?.contains("inplace-reply");
      const opts = {};
      if (focus) opts.focus = true;
      if (isCite || isInPlaceReply || originId) opts.recordReturn = originId || true;
      if (originId && a.classList.contains("is-excerpt")) opts.excerpt = findChatEntryById(originId)?.re?.text;
      if (activeThreadRoot && a.classList.contains("re")) opts.fromTopicQuote = true;
      if (isCite) followCite(a.querySelector(".cite-lbl")?.textContent || "", a.dataset.goto, opts);
      else jumpToEntry(a.dataset.goto, Object.keys(opts).length ? opts : undefined);
    } else if (a.dataset.gotoWorker) {
      jumpToWorkerEvent(a.dataset.gotoWorker, a.dataset.before || "", focus ? { focus: true } : undefined);
    }
  });
  // No hover on a phone: tap a Calico chat message to see when it was said.
  document.addEventListener("click", (e) => {
    if (window.getSelection?.()?.toString?.().trim()) return;
    if (!matchMedia("(hover: none)").matches) return;
    if (e.target.closest("#v-calico .msg-acts button")) return;
    const m = e.target.closest("#v-calico .msg[data-time], #v-calico .say .msg, #v-calico .mine .msg");
    if (m && e.target.closest("a, button, summary, details, input, textarea, label, video, .att-video-card, .reply-inline, .thumb, img, .rv-card, .md-table-card, .md-code, .msg-workers, .decision-wrap, .inplace-receipts, .re")) return;
    const openMsgs = [...document.querySelectorAll("#v-calico .msg.show-time")];
    if (!m && !openMsgs.length) return;
    withCalicoStreamScrollAnchor($("#super-thread"), () => {
      for (const x of openMsgs) if (x !== m) x.classList.remove("show-time");
      m?.classList.toggle("show-time");
    });
  });
  // Viewport-aware thumbnail lazy loading via IntersectionObserver (replaces global MutationObserver).
  // Observe the visible .thumb button (not the inner <img>, which is display:none before src is set).
  const observedThumbImgs = new WeakSet();
  const thumbIOByRoot = new WeakMap();
  let thumbViewportIO = null;
  function getThumbObserver(scrollRoot) {
    if (typeof IntersectionObserver !== "function") return null;
    const onEntries = (entries, io) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        if (cachePreAuth) continue;
        const target = entry.target;
        io.unobserve(target);
        observedThumbImgs.delete(target);
        const img = target.tagName === "IMG" ? target : target.querySelector?.("img");
        if (!img) continue;
        const p = img.parentElement?.dataset?.img || target.dataset?.img || "";
        if (!img.getAttribute("src") && !img.dataset?.asked) {
          if (img.dataset) img.dataset.asked = "1";
          loadThumb(img);
        } else if (p) {
          touchThumbLRU(p);
        }
      }
    };
    if (!scrollRoot) {
      if (!thumbViewportIO) thumbViewportIO = new IntersectionObserver(onEntries, { root: null, rootMargin: "400px 0px" });
      return thumbViewportIO;
    }
    let io = thumbIOByRoot.get(scrollRoot);
    if (!io) {
      try {
        io = new IntersectionObserver(onEntries, { root: scrollRoot, rootMargin: "400px 0px" });
      } catch {
        return getThumbObserver(null);
      }
      thumbIOByRoot.set(scrollRoot, io);
    }
    return io;
  }
  function observeThumbImg(img) {
    if (!img || img.tagName !== "IMG") return;
    if (cachePreAuth) return;
    const btn = img.parentElement;
    const p = btn?.dataset?.img || "";
    if (!p) return;
    if (img.getAttribute("src")) {
      touchThumbLRU(p);
      const dim = thumbDims.get(p);
      if (dim) syncThumbAspect(img, dim.w, dim.h);
      if (img.classList?.contains("is-img-loading")) watchImgDecode(img, p);
      return;
    }
    if (thumbs.get(p)) {
      touchThumbLRU(p);
      withCalicoStreamScrollAnchor(img, () => {
        applyThumbSrc(img, thumbs.get(p), p);
        const dim = thumbDims.get(p);
        if (dim) syncThumbAspect(img, dim.w, dim.h);
      });
      return;
    }
    if (img.dataset?.asked) return;
    if (typeof IntersectionObserver === "function") {
      const target = btn?.classList?.contains("thumb") ? btn : img;
      if (observedThumbImgs.has(target)) return;
      const scrollRoot = target.closest?.(".viewer, .scroller, #fv-body, #rv-scroller, .wd-body") || null;
      const io = getThumbObserver(scrollRoot);
      if (io) {
        observedThumbImgs.add(target);
        io.observe(target);
        return;
      }
    }
    if (img.dataset) img.dataset.asked = "1";
    loadThumb(img);
  }
  function observeThumbs(root) {
    if (!root || root.nodeType !== 1) return;
    if (root.tagName === "IMG") {
      if (root.classList?.contains("is-img-loading")) {
        watchImgDecode(root, root.parentElement?.dataset?.img || root.getAttribute("src") || "");
      }
      if (root.parentElement?.classList?.contains("thumb")) observeThumbImg(root);
      return;
    }
    if (root.childElementCount === 0) return;
    if (root.classList?.contains?.("thumb")) {
      for (const img of root.querySelectorAll?.("img") || []) observeThumbImg(img);
    }
    for (const img of root.querySelectorAll?.(".thumb img") || []) {
      observeThumbImg(img);
    }
    for (const img of root.querySelectorAll?.(".md-img-btn img[src]") || []) {
      const u = img.parentElement?.dataset?.imgUrl || "";
      if (img.complete && img.naturalWidth > 0 && img.naturalHeight > 0) {
        if (u && !thumbDims.has(u)) {
          thumbDims.set(u, { w: img.naturalWidth, h: img.naturalHeight });
          invalidateMdCacheForImage(u);
        }
        syncThumbAspect(img, img.naturalWidth, img.naturalHeight);
      } else if (u) {
        const dim = thumbDims.get(u);
        if (dim) syncThumbAspect(img, dim.w, dim.h);
      }
    }
    for (const img of root.querySelectorAll?.("img.is-img-loading[src]") || []) {
      watchImgDecode(img, img.parentElement?.dataset?.img || img.parentElement?.dataset?.imgUrl || img.getAttribute("src") || "");
    }
    if (root.dataset?.justified === "1") observeJustifiedGallery(root);
    for (const gal of root.querySelectorAll?.('[data-justified="1"]') || []) {
      observeJustifiedGallery(gal);
    }
  }
  document.addEventListener("load", (e) => {
    const img = e.target;
    if (img?.tagName !== "IMG") return;
    const p = img.parentElement?.dataset?.img || img.parentElement?.dataset?.imgUrl || "";
    const nw = img.naturalWidth || 0, nh = img.naturalHeight || 0;
    if (nw > 0 && nh > 0) {
      const isNew = !!(p && !thumbDims.has(p));
      const wasPending = !!img.parentElement?.hasAttribute?.("data-ar-pending");
      if (isNew) {
        thumbDims.set(p, { w: nw, h: nh });
        invalidateMdCacheForImage(p);
      }
      syncThumbAspect(img, nw, nh);
      if (isNew && typeof document.querySelectorAll === "function") {
        for (const el of document.querySelectorAll(".thumb[data-img] img, .md-img-btn[data-img-url] img")) {
          const ep = el.parentElement?.dataset?.img || el.parentElement?.dataset?.imgUrl || "";
          if (el !== img && ep === p) {
            syncThumbAspect(el, nw, nh);
          }
        }
      }
      if (p && (isNew || wasPending)) relayoutJustifiedGalleriesForImage(p, img);
    }
    if (img.classList?.contains("is-img-loading")) {
      revealDecodedImg(img, p || img.getAttribute("src") || "");
    }
  }, true);
  document.addEventListener("error", (e) => {
    const img = e.target;
    if (img?.tagName !== "IMG") return;
    if (img.classList?.contains("is-img-loading")) img.classList.remove("is-img-loading");
    const btn = img.parentElement;
    if (btn?.classList?.contains("file-gal-tile")) {
      const p = btn.dataset?.img || "";
      const badSrc = img.getAttribute?.("src") || "";
      if (p && badSrc && thumbs.get(p) === badSrc) {
        thumbs.delete(p);
        decodedThumbs.delete(p);
        try { URL.revokeObjectURL(badSrc); } catch {}
      }
      const affected = new Set([btn]);
      if (p && typeof document !== "undefined" && typeof document.querySelectorAll === "function") {
        for (const el of document.querySelectorAll(".file-gal-tile[data-img]")) {
          if (el.dataset?.img === p) affected.add(el);
        }
      }
      withCalicoStreamScrollAnchor($("#super-thread"), () => {
        for (const tile of affected) degradeFileGalleryTile(tile);
      });
      if (calicoInitialAnchor) applyInitialAnchor();
    }
  }, true);
  // Viewport-aware lazy video hydration (Safari / Firefox fallback for native loading="lazy")
  // + zero-CLS intrinsic dimension caching + graceful error degradation to unified file cards.
  const observedVideos = new WeakSet();
  const videoIOByRoot = new WeakMap();
  let videoViewportIO = null;
  function hydrateVideoEl(video) {
    if (!video || video.tagName !== "VIDEO") return;
    const p = video.dataset?.videoPath || "";
    if (!p || video.dataset?.videoBound === "1") return;
    const card = video.closest?.(".att-video-card") || null;
    if (failedMediaVideos.has(p)) {
      if (card) degradeVideoCard(card);
      return;
    }
    if (video.dataset) video.dataset.videoBound = "1";
    const ctxMachine = fileContextMachine() || "";
    bindVideoSource(video, p, ctxMachine, () => {
      if (card) degradeVideoCard(card);
    });
  }
  function getVideoObserver(scrollRoot) {
    if (typeof IntersectionObserver !== "function") return null;
    const onEntries = (entries, io) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        if (cachePreAuth) continue;
        const target = entry.target;
        io.unobserve(target);
        observedVideos.delete(target);
        const vid = target.tagName === "VIDEO" ? target : target.querySelector?.("video.att-video-el");
        if (vid) hydrateVideoEl(vid);
      }
    };
    if (!scrollRoot) {
      if (!videoViewportIO) videoViewportIO = new IntersectionObserver(onEntries, { root: null, rootMargin: "400px 0px" });
      return videoViewportIO;
    }
    let io = videoIOByRoot.get(scrollRoot);
    if (!io) {
      try {
        io = new IntersectionObserver(onEntries, { root: scrollRoot, rootMargin: "400px 0px" });
      } catch {
        return getVideoObserver(null);
      }
      videoIOByRoot.set(scrollRoot, io);
    }
    return io;
  }
  function observeVideos(root) {
    if (!root || root.nodeType !== 1 || cachePreAuth) return;
    const vids = root.tagName === "VIDEO" && root.classList?.contains("att-video-el")
      ? [root]
      : [...(root.querySelectorAll?.("video.att-video-el[data-video-path]") || [])];
    for (const vid of vids) {
      if (vid.dataset?.videoBound === "1" || vid.getAttribute?.("src")) continue;
      const card = vid.closest?.(".att-video-card") || vid;
      if (typeof IntersectionObserver === "function") {
        if (observedVideos.has(card)) continue;
        const scrollRoot = card.closest?.(".scroller, #fv-body, #rv-scroller, .wd-body") || null;
        const io = getVideoObserver(scrollRoot);
        if (io) {
          observedVideos.add(card);
          io.observe(card);
          continue;
        }
      }
      hydrateVideoEl(vid);
    }
  }
  document.addEventListener("loadedmetadata", (e) => {
    const vid = e.target;
    if (vid?.tagName !== "VIDEO" || !vid.classList?.contains("att-video-el")) return;
    const p = vid.dataset?.videoPath || "";
    const vw = vid.videoWidth || 0;
    const vh = vid.videoHeight || 0;
    if (vw > 0 && vh > 0 && p) {
      if (videoDims.size >= 200) {
        const oldest = videoDims.keys().next().value;
        if (oldest !== undefined) videoDims.delete(oldest);
      }
      videoDims.set(p, { w: vw, h: vh });
    }
    withCalicoStreamScrollAnchor(vid, () => {
      if (vw > 0 && vh > 0) {
        vid.width = vw;
        vid.height = vh;
      }
      vid.closest?.(".att-video-card")?.classList?.add("is-ready");
    });
  }, true);
  document.addEventListener("error", (e) => {
    const vid = e.target;
    if (vid?.tagName !== "VIDEO" || !vid.classList?.contains("att-video-el")) return;
    const card = vid.closest?.(".att-video-card");
    if (!card) return;
    const p = vid.dataset?.videoPath || card.dataset?.videoCard || "";
    if (p && vid.dataset?.videoMachine && vid.dataset?.videoRetried !== "1") {
      vid.dataset.videoRetried = "1";
      vid.dataset.videoMachine = "";
      vid.src = videoFileURL(p, "") + "#t=0.001";
      return;
    }
    const affected = new Set([card]);
    if (p && typeof document !== "undefined" && typeof document.querySelectorAll === "function") {
      for (const el of document.querySelectorAll(".att-video-card[data-video-card]")) {
        if (el.dataset?.videoCard === p) affected.add(el);
      }
    }
    withCalicoStreamScrollAnchor($("#super-thread"), () => {
      for (const c of affected) degradeVideoCard(c);
    });
    if (calicoInitialAnchor) applyInitialAnchor();
  }, true);

  // ───────────────────────────── rich rendering transient UI state & interactions
  const SUPPORTS_UNTIL_FOUND = typeof HTMLElement === "undefined" || ("onbeforematch" in HTMLElement.prototype);
  const richUiState = new Map(); // "${entryId}|${kind}|${blockIdx}" -> state (boolean | number)
  const RICH_UI_STATE_MAX = 1000;
  function setRichUiState(key, val) {
    if (!key) return;
    if (richUiState.has(key)) richUiState.delete(key);
    else if (richUiState.size >= RICH_UI_STATE_MAX) {
      const oldest = richUiState.keys().next().value;
      if (oldest !== undefined) richUiState.delete(oldest);
    }
    richUiState.set(key, val);
  }
  function getRichHostId(el) {
    const msg = el?.closest?.(".msg[data-id]");
    if (msg?.dataset?.id) return msg.dataset.id;
    const fv = el?.closest?.("#fv-code-src, #rv-code-src");
    if (fv?.id) return fv.id;
    return "";
  }
  function getRichBlockKey(el, kind, selector) {
    if (!el) return "";
    if (el._richKey) return el._richKey;
    const host = el.closest?.(".msg[data-id], #fv-code-src, #rv-code-src");
    if (!host) return "";
    const id = getRichHostId(el);
    if (!id) return "";
    const list = host.querySelectorAll?.(selector) || [];
    let idx = -1;
    for (let i = 0; i < list.length; i++) {
      if (list[i] === el) { idx = i; break; }
    }
    if (idx < 0) return "";
    const k = `${id}|${kind}|${idx}`;
    el._richKey = k;
    return k;
  }
  function setCodeBlockExpanded(block, expanded, persist = true) {
    if (!block) return;
    const pre = block.querySelector?.("pre");
    const savedScrollLeft = pre ? pre.scrollLeft : 0;
    const tail = block.querySelector?.(".code-tail");
    const btn = block.querySelector?.("[data-code-fold]");
    const lbl = btn?.querySelector?.("[data-fold-label]");
    const isHeightFold = block.dataset?.heightFold === "1" || block.getAttribute?.("data-height-fold") === "1";
    const total = Number(block.dataset?.totalLines) || 0;
    const head = Number(block.dataset?.headLines) || 14;
    const remain = Math.max(0, total - head);
    block.classList?.toggle("is-collapsed", !expanded);
    btn?.setAttribute?.("aria-expanded", String(!!expanded));
    if (tail) {
      if (expanded) {
        tail.removeAttribute?.("hidden");
        tail.hidden = false;
      } else if (SUPPORTS_UNTIL_FOUND) {
        tail.setAttribute?.("hidden", "until-found");
      } else {
        tail.setAttribute?.("hidden", "");
        tail.hidden = true;
      }
    }
    if (lbl) {
      lbl.textContent = expanded
        ? tx("md.collapseCode", "收起代码")
        : (isHeightFold
          ? tx("md.expandCodeAll", "展开全部")
          : tx("md.expandCode", "展开剩余 {n} 行", { n: remain }));
    }
    if (pre && savedScrollLeft) pre.scrollLeft = savedScrollLeft;
    if (persist) {
      const k = getRichBlockKey(block, "code", ".md-code[data-foldable]");
      if (k) setRichUiState(k, !!expanded);
    }
  }
  // Only a click animates, never a restored fold, a stream patch or Find in Page. Sample
  // the visible height before cancelling so a second click reverses from the current frame.
  function toggleCodeBlock(block) {
    const body = block.querySelector(".md-code-body");
    const rect = body?.animate && !document.hidden && !prefersReducedMotion() && body.getBoundingClientRect();
    const viewer = rect && block.closest(".viewer")?.getBoundingClientRect();
    // An offscreen fold must settle inside withCalicoStreamScrollAnchor's synchronous restore.
    const visible = rect?.height && (!viewer || (rect.bottom > viewer.top && rect.top < viewer.bottom));
    if (body?._foldMotion) {
      body._foldMotion.cancel();
      body.classList.remove("is-folding");
    }
    // The chevron's transition can end before the clip is removed, with no scroll event afterwards.
    const syncJump = () => syncSessTurnCurSoon(sessCardOf(block.closest(".thread")));
    setCodeBlockExpanded(block, block.classList.contains("is-collapsed"));
    if (!visible) return syncJump();
    const to = body.getBoundingClientRect().height;
    if (rect.height === to) return syncJump();
    body.classList.add("is-folding");
    const motion = body._foldMotion = body.animate({ height: [rect.height + "px", to + "px"] },
      { duration: 200, easing: "cubic-bezier(.22, 1, .36, 1)" });
    motion.onfinish = motion.oncancel = () => {
      if (body._foldMotion !== motion) return;
      body._foldMotion = null;
      body.classList.remove("is-folding");
      syncJump();
    };
  }
  function extractCodeBlockText(block) {
    if (!block) return "";
    const code = block.querySelector?.("pre code");
    if (!code) return "";
    if (block.classList?.contains("is-diff")) {
      const lines = code.querySelectorAll?.(".diff-line") || [];
      if (lines.length) return [...lines].map((n) => n.textContent || "").join("\n");
    }
    const headPart = code.querySelector?.(".code-head-part");
    const tailPart = code.querySelector?.(".code-tail");
    if (headPart && tailPart) {
      return (headPart.textContent || "") + "\n" + (tailPart.textContent || "");
    }
    return code.textContent || "";
  }
  // Colour-only success state; the label stays as-is because the shared check toast already says what was copied.
  function flashMiniBtnDone(btn) {
    if (!btn) return;
    clearTimeout(btn._doneTimer);
    btn.classList?.add("is-done");
    const copyHost = btn.closest?.(".md-code, .md-table-card");
    copyHost?.classList?.add("is-copy-done");
    btn._doneTimer = setTimeout(() => {
      btn.classList?.remove("is-done");
      copyHost?.classList?.remove("is-copy-done");
    }, 1500);
  }
  function extractTableCellText(cell, brSep = " ") {
    if (!cell) return "";
    if (cell.querySelector?.("br") && cell.childNodes?.length) {
      let raw = "";
      const walk = (node) => {
        if (!node) return;
        if (node.nodeType === 3) { raw += node.nodeValue || ""; return; }
        if (node.nodeType === 1) {
          if ((node.tagName || "").toUpperCase() === "BR") { raw += brSep; return; }
          for (const ch of node.childNodes || []) walk(ch);
        }
      };
      for (const ch of cell.childNodes) walk(ch);
      return raw.trim().replace(/[ \t]+/g, " ");
    }
    return (cell.textContent || "").trim().replace(/\s+/g, " ");
  }
  function extractTableRows(table, mode = "tsv") {
    if (!table) return { rows: [], aligns: [] };
    const brSep = mode === "md" ? "<br>" : " ";
    const trs = [...(table.querySelectorAll?.("tr") || [])];
    const aligns = [];
    const rows = trs.map((tr, ri) => {
      const cells = [...(tr.children || [])];
      return cells.map((c, ci) => {
        if (ri === 0) {
          const al = c.style?.textAlign || "";
          aligns[ci] = al === "center" ? ":---:" : al === "right" ? "---:" : "---";
        }
        return extractTableCellText(c, brSep);
      });
    });
    return { rows, aligns };
  }
  function isMobileWrappedTable(card) {
    if (typeof innerWidth !== "number" || innerWidth > 760) return false;
    if (innerWidth <= 520 && card?.classList?.contains?.("has-status-stack")) return true;
    const cols = Number(card?.getAttribute?.("data-cols") || card?.dataset?.cols || 0);
    return cols >= 1 && cols <= 3;
  }
  function isWrappedCodeBlock(block) {
    return !block?.classList?.contains("is-nowrap");
  }
  function syncTablesBatch(cards) {
    if (!cards || !cards.length) return;
    // Strict 2-phase read-then-write prevents O(N) forced synchronous layout thrashing.
    const measured = [];
    for (const card of cards) {
      if (!card || card.isConnected === false) continue;
      const vp = card.querySelector?.("[data-table-vp]");
      const sc = card.querySelector?.(".md-table");
      if (!vp || !sc) continue;
      if (isMobileWrappedTable(card)) {
        measured.push({ vp, scrollable: false, canL: false, canR: false, colW: 0 });
        continue;
      }
      const sw = sc.scrollWidth || 0;
      const cw = sc.clientWidth || 0;
      if (cw > 0) sc._roLastW = Math.round(cw);
      const sl = sc.scrollLeft || 0;
      const maxScroll = sw - cw;
      const scrollable = maxScroll > 2;
      let colW = 0;
      if (scrollable) {
        const firstCell = sc.querySelector?.("thead th:first-child, tbody th:first-child");
        colW = firstCell?.offsetWidth || 0;
      }
      measured.push({ vp, scrollable, canL: scrollable && sl > 4, canR: scrollable && sl < maxScroll - 4, colW });
    }
    for (const m of measured) {
      m.vp.classList?.toggle("is-scrollable", m.scrollable);
      if (m.scrollable && m.colW > 0) {
        m.vp.style?.setProperty?.("--sticky-col-w", m.colW + "px");
      } else if (!m.scrollable) {
        m.vp.style?.removeProperty?.("--sticky-col-w");
      }
      m.vp.classList?.toggle("can-scroll-l", m.canL);
      m.vp.classList?.toggle("can-scroll-r", m.canR);
    }
    reconcileActiveThreadScrollPins();
  }
  function syncTableCard(card) {
    if (card) syncTablesBatch([card]);
  }
  const boundTableScrolls = new WeakSet();
  const observedTableScrolls = new WeakSet();
  let tableRO = null;
  let _tablePending = new Set();
  let _tableBatchRAF = 0;
  function scheduleTableSync(cards) {
    if (!cards || !cards.length) return;
    for (const c of cards) if (c) _tablePending.add(c);
    if (isLayoutGliding() || isAnyMobileSheetAnimating()) return;
    if (_tableBatchRAF) return;
    const flush = () => {
      _tableBatchRAF = 0;
      if (isLayoutGliding() || isAnyMobileSheetAnimating()) return;
      const batch = [..._tablePending];
      _tablePending.clear();
      syncTablesBatch(batch);
    };
    if (typeof requestAnimationFrame === "function") {
      _tableBatchRAF = requestAnimationFrame(flush);
    } else {
      flush();
    }
  }
  function observeTableResize(sc) {
    if (!sc || typeof ResizeObserver !== "function") return;
    if (!tableRO) {
      tableRO = new ResizeObserver((entries) => {
        const cards = [];
        for (const entry of entries) {
          const el = entry.target;
          const w = Math.round(entry.contentRect?.width ?? el?.clientWidth ?? 0);
          if (w <= 0) continue;
          if (el._roLastW === w) continue;
          el._roLastW = w;
          const card = el.closest?.("[data-table-card]");
          if (card) cards.push(card);
        }
        if (cards.length) scheduleTableSync(cards);
      });
    }
    try { tableRO.observe(sc); } catch {}
  }
  function tableContentSig(card, sc, tbl) {
    const tbody = tbl?.tBodies?.[0] || tbl?.querySelector?.("tbody") || null;
    const thead = tbl?.tHead || tbl?.querySelector?.("thead") || null;
    const colsAttr = card.getAttribute?.("data-cols") ?? card.dataset?.cols ?? "";
    const aria = sc.getAttribute?.("aria-label") || "";
    const rowCount = tbody
      ? (tbody.childElementCount ?? tbody.children?.length ?? -1)
      : (tbl?.childElementCount ?? tbl?.children?.length ?? -1);
    const headCols = thead?.firstElementChild?.childElementCount ?? thead?.firstElementChild?.children?.length ?? -1;
    return `${colsAttr}|${aria}|${rowCount}|${headCols}`;
  }
  function hydrateTables(root, opts = null) {
    if (!root || typeof root.querySelectorAll !== "function") return;
    const cards = [];
    if (root.hasAttribute?.("data-table-card") || root.dataset?.tableCard !== undefined) cards.push(root);
    for (const c of root.querySelectorAll("[data-table-card]")) cards.push(c);
    if (!cards.length) return;
    const forceSync = !!opts?.forceSync;
    const toSync = [];
    for (const card of cards) {
      const sc = card.querySelector?.(".md-table");
      if (!sc) continue;
      const mobileWrapped = isMobileWrappedTable(card);
      let newlyBound = false;
      if (!boundTableScrolls.has(sc)) {
        boundTableScrolls.add(sc);
        newlyBound = true;
        sc.addEventListener?.("scroll", () => {
          const vp = card.querySelector?.("[data-table-vp]");
          vp?.classList?.add("is-scroll-ready");
          syncTableCard(card);
          const k = getRichBlockKey(card, "table", "[data-table-card]");
          if (k) setRichUiState(k, sc.scrollLeft || 0);
        }, { passive: true });
      }
      if (!card._richHydrated) {
        card._richHydrated = true;
        newlyBound = true;
        const k = getRichBlockKey(card, "table", "[data-table-card]");
        const saved = k ? richUiState.get(k) : 0;
        if (typeof saved === "number" && saved > 0) sc.scrollLeft = saved;
      }
      if (mobileWrapped) {
        sc._richTableSynced = false;
        continue;
      }
      if (!observedTableScrolls.has(sc)) {
        observedTableScrolls.add(sc);
        observeTableResize(sc);
        newlyBound = true;
      }
      const tbl = sc.querySelector?.("table") || null;
      const contentSig = tableContentSig(card, sc, tbl);
      const contentChanged = !sc._richTableSynced
        || sc._richSyncTable !== tbl
        || sc._richSyncSig !== contentSig
        || sc._richSyncRawHtml !== card._rawOuterHtml;
      if (newlyBound || contentChanged || forceSync) {
        sc._richTableSynced = true;
        sc._richSyncTable = tbl;
        sc._richSyncSig = contentSig;
        sc._richSyncRawHtml = card._rawOuterHtml;
        toSync.push(card);
      }
    }
    if (toSync.length) scheduleTableSync(toSync);
  }
  function syncCodeBlocksBatch(blocks) {
    if (!blocks || !blocks.length) return;
    const measured = [];
    for (const block of blocks) {
      if (!block || block.isConnected === false) continue;
      if (isWrappedCodeBlock(block)) {
        measured.push({ block, scrollable: false, canL: false, canR: false });
        continue;
      }
      const pre = block.querySelector?.(".md-code-body pre");
      if (!pre) continue;
      const preCw = pre.clientWidth || 0;
      if (preCw > 0) pre._roLastW = Math.round(preCw);
      const maxScroll = (pre.scrollWidth || 0) - preCw;
      const scrollable = maxScroll > 2;
      const sl = pre.scrollLeft || 0;
      measured.push({ block, scrollable, canL: scrollable && sl > 4, canR: scrollable && sl < maxScroll - 4 });
    }
    for (const m of measured) {
      m.block.classList?.toggle("is-scrollable", m.scrollable);
      m.block.classList?.toggle("can-scroll-l", m.canL);
      m.block.classList?.toggle("can-scroll-r", m.canR);
    }
    reconcileActiveThreadScrollPins();
  }
  function syncCodeBlockScroll(block) {
    if (block) syncCodeBlocksBatch([block]);
  }
  const boundCodeScrolls = new WeakSet();
  let codeRO = null;
  let _codePending = new Set();
  let _codeBatchRAF = 0;
  function scheduleCodeSync(blocks) {
    if (!blocks || !blocks.length) return;
    for (const b of blocks) if (b) _codePending.add(b);
    if (isLayoutGliding() || isAnyMobileSheetAnimating()) return;
    if (_codeBatchRAF) return;
    const flush = () => {
      _codeBatchRAF = 0;
      if (isLayoutGliding() || isAnyMobileSheetAnimating()) return;
      const batch = [..._codePending];
      _codePending.clear();
      syncCodeBlocksBatch(batch);
    };
    if (typeof requestAnimationFrame === "function") {
      _codeBatchRAF = requestAnimationFrame(flush);
    } else {
      flush();
    }
  }
  function observeCodeResize(pre) {
    if (!pre || typeof ResizeObserver !== "function") return;
    if (!codeRO) {
      codeRO = new ResizeObserver((entries) => {
        const blocks = [];
        for (const entry of entries) {
          const el = entry.target;
          const w = Math.round(entry.contentRect?.width ?? el?.clientWidth ?? 0);
          if (w <= 0) continue;
          if (el._roLastW === w) continue;
          el._roLastW = w;
          const block = el.closest?.("[data-code-block]");
          if (block) blocks.push(block);
        }
        if (blocks.length) scheduleCodeSync(blocks);
      });
    }
    try { codeRO.observe(pre); } catch {}
  }
  function codeBlockContentSig(block, pre, code) {
    const total = block.getAttribute?.("data-total-lines") ?? block.dataset?.totalLines ?? "";
    const openFence = block.getAttribute?.("data-stream-open-fence") || "";
    const collapsed = block.classList?.contains?.("is-collapsed") ? "1" : "0";
    const host = code || pre;
    const childCount = host?.childNodes?.length ?? -1;
    const lc = host?.lastChild || null;
    const lastLen = lc
      ? (typeof lc.length === "number" ? lc.length : (typeof lc.nodeValue === "string" ? lc.nodeValue.length : -1))
      : (childCount <= 0 && typeof host?.textContent === "string" ? host.textContent.length : -1);
    return `${total}|${openFence}|${collapsed}|${childCount}|${lastLen}`;
  }
  const CODE_FOLD_HEIGHT_THRESHOLD = 280;
  const CODE_FOLD_HEIGHT_CHEV = `<svg class="ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M6 9l6 6 6-6"/></svg>`;
  const observedCodeHeights = new WeakSet();
  let codeHeightRO = null;
  let _codeHeightPending = new Set();
  let _codeHeightBatchRAF = 0;
  function ensureHeightFoldButton(block, expanded) {
    let btn = block.querySelector?.("[data-code-fold]");
    if (!btn) {
      btn = document.createElement("button");
      btn.type = "button";
      btn.className = "md-code-fold-btn";
      btn.setAttribute("data-code-fold", "");
      btn.setAttribute("data-height-fold-btn", "1");
      btn.innerHTML = `${CODE_FOLD_HEIGHT_CHEV}<span data-fold-label></span>`;
      const host = block.querySelector?.(".md-code-surface") || block;
      host.appendChild(btn);
    }
    btn.setAttribute?.("aria-expanded", String(!!expanded));
    const lbl = btn.querySelector?.("[data-fold-label]");
    if (lbl) {
      lbl.textContent = expanded
        ? tx("md.collapseCode", "收起代码")
        : tx("md.expandCodeAll", "展开全部");
    }
    return btn;
  }
  function syncCodeHeightFolds(blocks) {
    if (!blocks || !blocks.length) return;
    // Strict 2-phase read-then-write prevents O(N) forced reflow across code blocks.
    const measured = [];
    for (const block of blocks) {
      if (!block || block.isConnected === false) continue;
      if (block.hasAttribute?.("data-stream-open-fence")) continue;
      const body = block.querySelector?.(".md-code-body");
      if (!body) continue;
      const bodyH = body.scrollHeight || 0;
      const cw = body.clientWidth || 0;
      if (cw > 0) body._hroLastW = Math.round(cw);
      measured.push({ block, bodyH });
    }
    if (!measured.length) return;
    let changed = false;
    for (const m of measured) {
      const { block, bodyH } = m;
      const isHeightOnly = block.getAttribute?.("data-height-fold") === "1" || block.dataset?.heightFold === "1";
      const isLineFolded = !isHeightOnly && block.hasAttribute?.("data-foldable");
      const overHeight = bodyH > CODE_FOLD_HEIGHT_THRESHOLD;
      if (isLineFolded) {
        const had = !!block.classList?.contains("is-height-fold");
        if (overHeight && !had) {
          block.classList?.add("is-height-fold");
          changed = true;
        } else if (!overHeight && had) {
          block.classList?.remove("is-height-fold");
          changed = true;
        }
        continue;
      }
      if (overHeight) {
        if (!isHeightOnly) {
          block.setAttribute?.("data-foldable", "1");
          block.setAttribute?.("data-height-fold", "1");
          block.classList?.add("is-height-fold");
          const k = getRichBlockKey(block, "code", ".md-code[data-foldable]");
          const userExpanded = !!(k && richUiState.get(k));
          block.classList?.toggle("is-collapsed", !userExpanded);
          ensureHeightFoldButton(block, userExpanded);
          changed = true;
        }
      } else if (isHeightOnly) {
        block.classList?.remove("is-height-fold", "is-collapsed");
        block.removeAttribute?.("data-height-fold");
        block.removeAttribute?.("data-foldable");
        const dynBtn = block.querySelector?.("[data-height-fold-btn]");
        dynBtn?.remove?.();
        changed = true;
      }
    }
    if (changed) reconcileActiveThreadScrollPins();
  }
  function scheduleCodeHeightSync(blocks) {
    if (!blocks || !blocks.length) return;
    for (const b of blocks) if (b) _codeHeightPending.add(b);
    if (isLayoutGliding() || isAnyMobileSheetAnimating()) return;
    if (_codeHeightBatchRAF) return;
    const flush = () => {
      _codeHeightBatchRAF = 0;
      if (isLayoutGliding() || isAnyMobileSheetAnimating()) return;
      const batch = [..._codeHeightPending];
      _codeHeightPending.clear();
      syncCodeHeightFolds(batch);
    };
    if (typeof requestAnimationFrame === "function") {
      _codeHeightBatchRAF = requestAnimationFrame(flush);
    } else {
      flush();
    }
  }
  function observeCodeHeightResize(block, body) {
    if (!block || !body || observedCodeHeights.has(body) || typeof ResizeObserver !== "function") return;
    observedCodeHeights.add(body);
    if (!codeHeightRO) {
      codeHeightRO = new ResizeObserver((entries) => {
        const blocks = [];
        for (const entry of entries) {
          const el = entry.target;
          const w = Math.round(entry.contentRect?.width ?? el?.clientWidth ?? 0);
          if (w <= 0) continue;
          if (el._hroLastW === w) continue;
          el._hroLastW = w;
          const b = el.closest?.("[data-code-block]");
          if (b) blocks.push(b);
        }
        if (blocks.length) scheduleCodeHeightSync(blocks);
      });
    }
    try { codeHeightRO.observe(body); } catch {}
  }
  function hydrateCodeBlocks(root, opts = null) {
    if (!root || typeof root.querySelectorAll !== "function") return;
    const blocks = [];
    if (root.hasAttribute?.("data-code-block") || root.dataset?.codeBlock !== undefined) blocks.push(root);
    for (const b of root.querySelectorAll("[data-code-block]")) blocks.push(b);
    if (!blocks.length) return;
    const forceSync = !!opts?.forceSync;
    const toSync = [];
    for (const block of blocks) {
      if (block.hasAttribute?.("data-foldable") && !block._richHydrated) {
        block._richHydrated = true;
        const k = getRichBlockKey(block, "code", ".md-code[data-foldable]");
        if (k && richUiState.has(k)) {
          setCodeBlockExpanded(block, !!richUiState.get(k), false);
        } else if (!SUPPORTS_UNTIL_FOUND && block.classList?.contains("is-collapsed")) {
          const tail = block.querySelector?.(".code-tail");
          if (tail) { tail.setAttribute?.("hidden", ""); tail.hidden = true; }
        }
      }
      if (!block.hasAttribute?.("data-stream-open-fence")) {
        const body = block.querySelector?.(".md-code-body");
        if (body) observeCodeHeightResize(block, body);
      }
      const wrapped = isWrappedCodeBlock(block);
      const pre = block.querySelector?.(".md-code-body pre");
      if (wrapped) {
        block.classList?.remove("is-scrollable", "can-scroll-l", "can-scroll-r");
        if (pre) pre._richCodeSynced = false;
      } else if (pre) {
        let newlyBound = false;
        if (!boundCodeScrolls.has(pre)) {
          boundCodeScrolls.add(pre);
          newlyBound = true;
          pre.addEventListener?.("scroll", () => {
            block.classList?.add("is-scroll-ready");
            syncCodeBlockScroll(block);
          }, { passive: true });
          observeCodeResize(pre);
        }
        const code = pre.querySelector?.("code") || null;
        const contentSig = codeBlockContentSig(block, pre, code);
        const contentChanged = !pre._richCodeSynced
          || pre._richSyncCode !== code
          || pre._richSyncSig !== contentSig
          || pre._richSyncRawHtml !== block._rawOuterHtml;
        if (newlyBound || contentChanged || forceSync) {
          pre._richCodeSynced = true;
          pre._richSyncCode = code;
          pre._richSyncSig = contentSig;
          pre._richSyncRawHtml = block._rawOuterHtml;
          toSync.push(block);
        }
      }
    }
    if (toSync.length) scheduleCodeSync(toSync);
  }
  function hydrateDetails(root) {
    if (!root || typeof root.querySelectorAll !== "function") return;
    const dets = [];
    if (root.tagName === "DETAILS" && root.classList?.contains?.("md-fold")) dets.push(root);
    for (const d of root.querySelectorAll("details.md-fold")) dets.push(d);
    for (const det of dets) {
      if (det._richHydrated) continue;
      det._richHydrated = true;
      const k = getRichBlockKey(det, "details", "details.md-fold");
      if (k && richUiState.has(k)) {
        setDetailsOpenProgrammatic(det, !!richUiState.get(k));
      }
    }
  }
  function hydrateRichContent(root, opts = null) {
    if (!root || root.nodeType !== 1) return;
    observeThumbs(root);
    observeVideos(root);
    hydrateCodeBlocks(root, opts);
    hydrateDetails(root);
    hydrateTables(root, opts);
    hydratePendingMath(root);
    observeRichVisuals(root);
    linkBareFiles(root);
    if (!opts?.skipScrollPin) reconcileThreadScrollPinFor(root);
  }
  function hydrateRichNodes(container, nodes) {
    const seen = new Set();
    for (const node of nodes) {
      if (!node || node.nodeType !== 1 || node.isConnected === false || seen.has(node)) continue;
      seen.add(node);
      hydrateRichContent(node, { skipScrollPin: true });
    }
    reconcileThreadScrollPinFor(container);
  }
  function closeRichFloatActs(except = null) {
    if (typeof document === "undefined" || typeof document.querySelectorAll !== "function") return;
    for (const el of document.querySelectorAll(".md-table-card.is-acts-open, .md-code.is-acts-open")) {
      if (el !== except) {
        el.classList.remove("is-acts-open");
        const act = document.activeElement;
        if (act && el.contains?.(act) && typeof act.blur === "function") act.blur();
      }
    }
  }
  // Quote body (already without ">") as chat plain text; fall back to the raw body when cleanup leaves nothing (e.g. "> ===").
  function quoteCopyText(src) {
    return markdownToChatPlainText(src) || src || "";
  }
  document.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape") closeRichFloatActs();
  });
  document.addEventListener("click", async (ev) => {
    const foldBtn = ev.target?.closest?.("[data-code-fold]");
    if (foldBtn) {
      ev.preventDefault();
      const block = foldBtn.closest?.(".md-code[data-foldable]");
      if (block) {
        withCalicoStreamScrollAnchor(block, () => toggleCodeBlock(block));
      }
      return;
    }
    const copyBlockBtn = ev.target?.closest?.("[data-copy-code], [data-copy-quote]");
    if (copyBlockBtn) {
      ev.preventDefault();
      if (ev.detail > 0) copyBlockBtn.blur?.();
      const isQuote = copyBlockBtn.hasAttribute?.("data-copy-quote");
      const txt = isQuote
        ? quoteCopyText(copyBlockBtn.closest?.("blockquote")?.dataset?.quoteSrc)
        : extractCodeBlockText(copyBlockBtn.closest?.("[data-code-block]"));
      const ok = await copyText(txt);
      if (ok) {
        flashMiniBtnDone(copyBlockBtn);
        toast(isQuote ? tx("md.copiedQuoteToast", "已复制引用")
          : copyBlockBtn.closest?.(".tl-err-raw") ? tx("common.copied", "已复制") // an error's raw text, not code
          : tx("md.copiedCodeToast", "已复制代码"), "ok");
      } else {
        toast(tx("common.copyFailed", "复制失败"), "attn");
      }
      return;
    }
    const copyTblBtn = ev.target?.closest?.("[data-copy-table]");
    if (copyTblBtn) {
      ev.preventDefault();
      if (ev.detail > 0) copyTblBtn.blur?.();
      const mode = copyTblBtn.dataset?.copyTable || "tsv";
      const card = copyTblBtn.closest?.("[data-table-card]");
      const table = card?.querySelector?.("table");
      const { rows, aligns } = extractTableRows(table, mode);
      if (!rows.length) return;
      let payload = "";
      if (mode === "md") {
        const [head, ...body] = rows;
        const escCell = (c) => c.replace(/\|/g, "\\|");
        const sep = head.map((_, i) => aligns[i] || "---");
        payload = [head.map(escCell), sep, ...body.map((r) => r.map(escCell))]
          .map((r) => "| " + r.join(" | ") + " |")
          .join("\n");
      } else {
        payload = rows.map((r) => r.map((c) => c.replace(/\t/g, " ")).join("\t")).join("\n");
      }
      const ok = await copyText(payload);
      if (ok) {
        flashMiniBtnDone(copyTblBtn);
        toast(mode === "tsv" ? tx("md.copiedTsvToast", "已复制为表格数据（TSV）") : tx("md.copiedMdToast", "已复制 Markdown 表格"), "ok");
      } else {
        toast(tx("common.copyFailed", "复制失败"), "attn");
      }
      return;
    }
    // Touch/mobile tap on headerless table toggles its floating micro-actions; tapping outside dismisses.
    const floatHost = ev.target?.closest?.(".md-table-card");
    const isTouchLike = typeof matchMedia === "function" && (matchMedia("(hover: none)").matches || matchMedia("(pointer: coarse)").matches);
    if (floatHost && isTouchLike) {
      const sel = typeof window !== "undefined" && typeof window.getSelection === "function" ? String(window.getSelection() || "") : "";
      if (!sel && !ev.target?.closest?.("a, button")) {
        const nextOpen = !floatHost.classList.contains("is-acts-open");
        closeRichFloatActs(nextOpen ? floatHost : null);
        floatHost.classList.toggle("is-acts-open", nextOpen);
      }
      return;
    }
    if (!floatHost) closeRichFloatActs();
  });
  document.addEventListener("beforematch", (ev) => {
    const block = ev.target?.closest?.(".md-code[data-foldable]");
    if (block && block.classList?.contains("is-collapsed")) {
      withCalicoStreamScrollAnchor(block, () => {
        setCodeBlockExpanded(block, true, true);
      });
    }
  });
  document.addEventListener("toggle", (ev) => {
    const det = ev.target;
    if (!det || det.tagName !== "DETAILS") return;
    if (det.open && det.classList?.contains("reply-receipt")) observeThumbs(det);
    if (!det.classList?.contains("md-fold")) return;
    const wasProgrammatic = consumeProgrammaticToggle(det);
    const k = getRichBlockKey(det, "details", "details.md-fold");
    if (k) setRichUiState(k, !!det.open);
    if (det.closest?.("#super-thread")) compensateCalicoAsyncAnchor(det);
    if (det.open) {
      hydrateRichContent(det, { forceSync: true });
      if (!wasProgrammatic && !activeJump) {
        const threadEl = det.closest?.(".thread");
        if (threadEl) scrollExpandedFoldIntoView(threadEl, det, det.querySelector?.("summary") || det);
      }
    }
  }, { capture: true });

  // ───────────────────────────── fullscreen image lightbox
  const lightbox = $("#lightbox");
  const lbTabProtected = new Set();

  const supportsTopLayerExit = () => !!(window.CSS?.supports?.("overlay", "auto") && canTransitionDisplay());
  function collectNotebookImageGallery(clickedPath, listEl = $("#np-files-list")) {
    const targetPath = String(clickedPath || "").trim();
    const seen = new Set();
    const items = [];
    const addPath = (rawPath, alt = "") => {
      const p = String(rawPath || "").trim();
      if (!p || !IMG_EXT.test(p) || seen.has(p)) return;
      seen.add(p);
      items.push(alt ? { path: p, alt } : { path: p });
    };
    const domBtns = listEl?.querySelectorAll?.("[data-np-file]") || [];
    if (domBtns.length) {
      for (const btn of domBtns) {
        const p = btn.dataset?.npFile || btn.getAttribute?.("data-np-file") || "";
        const titleText = btn.querySelector?.(".np-file-title")?.textContent?.trim() || "";
        addPath(p, titleText);
      }
    } else if (Array.isArray(notebookData?.artifacts)) {
      for (const f of notebookData.artifacts) {
        if (!f?.path) continue;
        addPath(f.path, f.title || f.name || "");
      }
    }
    let index = targetPath ? items.findIndex((it) => it.path === targetPath) : -1;
    if (index < 0 && targetPath && IMG_EXT.test(targetPath)) {
      items.push({ path: targetPath });
      index = items.length - 1;
    }
    return { items, index: Math.max(0, index) };
  }
  // A draft's image thumbnail (a composer's chip, an inline reply's) opens full size from the bytes read for it,
  // uploaded or not, among its draft's other images. The chip names its file (f.id), not its place, which a send
  // putting files back shifts. The lightbox shows each from a URL of its own (showLbSlide), so the draft dropping
  // its thumbnail meanwhile leaves it be, and the draft's URL is never the lightbox's to revoke.
  function draftImgButton(f, img) {
    return `<button type="button" class="draft-img" data-draft-img="${esc(f.id)}" aria-label="${esc(tx("file.snapPreview", "预览 {name}", { name: f.name }))}">${img}</button>`;
  }
  function openDraftImages(files, btn) {
    const id = btn.dataset.draftImg;
    const shown = (files || []).filter((f) => f?.isImage && f.thumb && f.blob && !f.thumbFailed);
    const at = shown.findIndex((f) => f.id === id);
    if (at < 0) return;
    openLightbox(shown.map((f) => ({ blob: f.blob, title: f.name })), at);
    // A chip drawn again meanwhile (its upload moved on) leaves the dialog no button to give focus back to: the
    // file's chip now takes it, if it is still up. Its form drawn again too, the page's. As close fires, the focus
    // may still sit in the closed dialog, or on the body; anywhere else it went on its own, and stays.
    const form = btn.closest("form");
    lightbox?.addEventListener("close", () => {
      const at = document.activeElement;
      if (btn.isConnected || (at && at !== document.body && !lightbox.contains(at))) return;
      const next = (form?.isConnected ? form : document).querySelector(`[data-draft-img="${id}"]`);
      if (next && !next.closest("[hidden]")) next.focus({ preventScroll: true });
    }, { once: true });
  }
  function resolveClickedFileTarget(el, rawPath, rawRelAttr = "") {
    const inFv = !!el?.closest?.("#file-view");
    const inRv = view === "file" && !!el?.closest?.("#v-file");
    const basePath = inFv
      ? (fvCur?.path || fvCur?.reqPath || fvLastReqPath || "")
      : (inRv ? (rvCur?.path || rvCur?.reqPath || "") : "");
    const baseMachine = inFv
      ? (fvCur?.machine ?? fvLastMachine ?? "")
      : (inRv ? (rvCur?.machine || "") : undefined);
    const cwd = fileContextCwd(el);
    const raw = String(rawPath || "").trim();
    const rawRel = String(rawRelAttr || "").trim();
    const parsed = parseLocalLinkTarget(raw, { allowRelative: true, allowSpaces: true });
    if (!parsed) {
      return { path: raw, rawRelPath: rawRel, basePath, cwd, machine: baseMachine, inFv, inRv, invalid: true };
    }
    if (parsed.isAbs) {
      const norm = normalizeLocalPath(parsed.path, "");
      if (!norm) {
        return { path: raw, rawRelPath: rawRel, basePath, cwd, machine: baseMachine, inFv, inRv, invalid: true };
      }
      return { path: norm, rawRelPath: rawRel, basePath, cwd, machine: baseMachine, inFv, inRv, invalid: false };
    }
    const norm = basePath
      ? normalizeLocalPath(parsed.path, basePath)
      : (cwd && (cwd.startsWith("/") || cwd.startsWith("~/")) ? normalizeLocalPath(parsed.path, cwd + "/_") : null);
    if (!norm) {
      const hasParentEscape = parsed.path.split("/").includes("..");
      if (basePath || hasParentEscape) {
        return { path: parsed.path, rawRelPath: rawRel || parsed.path, basePath, cwd, machine: baseMachine, inFv, inRv, invalid: true };
      }
      return { path: parsed.path, rawRelPath: rawRel || parsed.path, basePath, cwd, machine: baseMachine, inFv, inRv, invalid: false };
    }
    return { path: norm, rawRelPath: rawRel || parsed.path, basePath, cwd, machine: baseMachine, inFv, inRv, invalid: false };
  }
  function annotateLink(a) {
    const machine = a.dataset.outputMachine;
    if (machine !== undefined) return annotateHtml(a.dataset.path, { onlyMachine: machine });
    const target = resolveClickedFileTarget(a, a.dataset.path || "", a.dataset.rawPath || "");
    return annotateHtml(target.path, buildFileOpenOrigin(a, target));
  }
  function buildFileOpenOrigin(el, resolved) {
    const extra = {};
    if (resolved.rawRelPath) extra.rawRelPath = resolved.rawRelPath;
    if (resolved.basePath) extra.basePath = resolved.basePath;
    if (resolved.cwd) extra.cwd = resolved.cwd;
    if (resolved.machine !== undefined) extra.machine = resolved.machine;
    if (resolved.invalid) extra.invalid = true;
    if (resolved.inFv) {
      return { ...extra, fromFileNav: true, preserveReturnStack: true };
    }
    // A page opens over the notebook, which stays (14p).
    if (el.closest?.("#notes-pane") && drawerShell().isNotesOpen() && !HTML_EXT.test(resolved.path || "")) {
      const ret = captureNotesReturnTo();
      drawerShell().clearNotesOverlay();
      return ret ? { ...extra, returnTo: ret } : (Object.keys(extra).length ? extra : undefined);
    }
    if (el.closest?.("#worker-drawer")) {
      const ret = captureWorkerReturnTo();
      return ret ? { ...extra, returnTo: ret } : { ...extra, preserveReturnStack: true };
    }
    return Object.keys(extra).length ? extra : undefined;
  }
  // Open Lightbox on the capture phase for inline thumbnail buttons so third-party
  // browser extensions calling stopPropagation()/preventDefault() on child <img>
  // nodes or ancestors during bubbling cannot swallow thumbnail clicks.
  document.addEventListener("click", (e) => {
    if (typeof e.button === "number" && e.button !== 0) return;
    const t = e.target?.closest?.(".thumb[data-img]");
    if (t) {
      e.preventDefault();
      openLightboxFromTrigger(t);
      return;
    }
    const mb = e.target?.closest?.(".md-img-btn[data-img-url]");
    if (mb) {
      e.preventDefault();
      openLightboxFromTrigger(mb, { url: mb.dataset.imgUrl, alt: mb.dataset.imgAlt || "" });
      return;
    }
  }, true);
  document.addEventListener("click", (e) => {
    if (e.target?.closest?.(".thumb[data-img], .md-img-btn[data-img-url]")) return;
    const modClick = e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0;
    const trigger = e.target.closest("[data-output-open]");
    if (trigger) {
      if (e.defaultPrevented || (modClick && trigger.tagName === "A")) return;
      e.preventDefault();
      const output = trigger.closest(".reply-output") || trigger;
      const path = output.dataset.outputPath || output.dataset.path;
      if (IMG_EXT.test(path)) openLightboxFromTrigger(output);
      else openFile(path, { ...buildFileOpenOrigin(output, {}), onlyMachine: output.dataset.outputMachine });
      return;
    }
    if (e.target.closest("#fv-max")) {
      openFile(fvCur.path, { onlyMachine: fvCur.machine }); // over the drawer, to come back to
      return;
    }
    const noted = e.target.closest("[data-html-note], #fv-note");
    if (noted) {
      const card = noted.closest(".rv-html-card");
      if (!card) annotateHtml(fvCur.path, { onlyMachine: fvCur.machine });
      else if (card.dataset.outputMachine !== undefined) annotateHtml(card.dataset.outputPath, { onlyMachine: card.dataset.outputMachine });
      else annotateHtml(card.dataset.rvPath);
      return;
    }
    const openBtn = !e.defaultPrevented ? e.target.closest("[data-open-file]") : null;
    if (openBtn) {
      e.preventDefault();
      const fp = openBtn.dataset.openFile || "";
      if (fp) {
        const resolved = resolveClickedFileTarget(openBtn, fp, openBtn.dataset.rawPath || "");
        if (view === "file") {
          if (resolved.invalid) { toast(tx("file.invalidPath", "无效或越界的文件路径，无法打开。"), "attn"); return; }
          location.hash = wideFileHash(resolved.path, rvCur?.machine || "");
          return;
        }
        openFile(resolved.path, buildFileOpenOrigin(openBtn, resolved));
      }
      return;
    }
    const a = e.target.closest("a.fpath");
    if (a) {
      if (a.dataset.outputMachine !== undefined) return; // Single-file reader links navigate via their exact href.
      const resolved = resolveClickedFileTarget(a, a.dataset.path || "", a.dataset.rawPath || "");
      const path = resolved.path;
      if (!resolved.invalid && HTML_EXT.test(path)) {
        const ctxMachine = (view === "file" ? rvCur?.machine : (resolved.machine ?? fileContextMachine())) || "";
        const hub = hubOf(ctxMachine);
        if (modClick) {
          if (!hub) {
            a.href = htmlFileURL(path, ctxMachine);
            a.target = "_blank";
            a.rel = "noopener";
            return;
          }
          e.preventDefault();
          const win = window.open("", "_blank");
          if (win) { try { win.opener = null; } catch {} }
          openSandboxedHtmlRemote(path, win);
          return;
        }
        e.preventDefault();
        if (view === "file") {
          location.hash = wideFileHash(path, rvCur?.machine || "");
          return;
        }
        openFile(path, buildFileOpenOrigin(a, resolved));
        return;
      }
      e.preventDefault();
      if (!resolved.invalid && IMG_EXT.test(path)) {
        openLightboxFromTrigger(a, { path });
        return;
      }
      if (!resolved.invalid && modClick) {
        const ctxMachine = (view === "file" ? rvCur?.machine : (resolved.machine ?? fileContextMachine())) || "";
        const href = wideFileHash(path, ctxMachine);
        const win = window.open(href, "_blank");
        if (win) { try { win.opener = null; } catch {} return; }
      }
      if (view === "file") {
        if (resolved.invalid) { toast(tx("file.invalidPath", "无效或越界的文件路径，无法打开。"), "attn"); return; }
        location.hash = wideFileHash(path, rvCur?.machine || "");
        return;
      }
      openFile(path, buildFileOpenOrigin(a, resolved));
      return;
    }
    const wideImg = e.target.closest(".rv-img img[data-wide-img]");
    if (wideImg) {
      e.preventDefault();
      openLightbox([{ path: wideImg.dataset.wideImg, alt: wideImg.getAttribute("alt") || "" }], 0);
      return;
    }
    const rawImg = e.target.closest(".msg img, .mem-body img, .fv-md img, .rv-md img");
    if (rawImg && !rawImg.closest(".thumb, .md-img-btn, .avatar, a[href], [data-draft-img]")) {
      const u = rawImg.currentSrc || rawImg.getAttribute("src") || "";
      if (u) {
        e.preventDefault();
        openLightboxFromTrigger(rawImg, { url: u, alt: rawImg.getAttribute("alt") || "" });
      }
    }
  });
  function parseSafeExternalUrl(rawUrl) {
    const raw = String(rawUrl || "").trim();
    if (!/^https?:\/\//i.test(raw)) return null;
    let parsed;
    try { parsed = new URL(raw, location.href); } catch { return null; }
    if (parsed.protocol !== "http:" && parsed.protocol !== "https:") return null;
    if (!parsed.hostname) return null;
    return parsed;
  }
  function isIOSWebKit() {
    try {
      const ua = navigator.userAgent || "";
      return /iPad|iPhone|iPod/.test(ua) || ((/Macintosh|MacIntel/i.test(ua) || navigator.platform === "MacIntel") && (navigator.maxTouchPoints || 0) > 1);
    } catch { return false; }
  }
  function isIOSCriOS() {
    try {
      return /CriOS\//i.test(typeof navigator !== "undefined" ? String(navigator.userAgent || "") : "");
    } catch { return false; }
  }
  function isIOSSafari() {
    try {
      const ua = typeof navigator !== "undefined" ? String(navigator.userAgent || "") : "";
      return isIOSWebKit() && !/CriOS\/|FxiOS\/|EdgiOS\//i.test(ua);
    } catch { return isIOSWebKit(); }
  }
  function openViaGestureAnchor(href, opts = null) {
    const host = document.body || document.documentElement;
    if (!host) return false;
    const sameWindow = !!opts?.sameWindow;
    const a = Object.assign(
      document.createElement("a"),
      sameWindow
        ? { href, target: "_self", rel: "noreferrer" }
        : { href, target: "_blank", rel: "noopener noreferrer" },
    );
    a.style.display = "none";
    host.appendChild(a);
    try { a.click(); return true; } catch { return false; } finally { a.remove(); }
  }
  var _pendingHandoff = null;
  function closePendingHandoff(opts = {}) {
    const cur = _pendingHandoff;
    if (!cur) return;
    _pendingHandoff = null;
    clearTimeout(cur.t1);
    clearTimeout(cur.t2);
    try { window.removeEventListener("focus", cur.onRet); } catch {}
    try { document.removeEventListener("visibilitychange", cur.onVis); } catch {}
    try { window.removeEventListener("pagehide", cur.onEnd); } catch {}
    if (cur.win) {
      try { if (!cur.win.closed) { if (opts.close !== false) cur.win.close(); else cur.win.opener = null; } } catch {}
    }
  }
  function trackHandoffWindow(win, opts = {}) {
    if (!win) return;
    closePendingHandoff({ close: true });
    const t0 = Date.now();
    const minMs = typeof opts.returnMinMs === "number" && Number.isFinite(opts.returnMinMs) ? Math.max(0, opts.returnMinMs) : 350;
    const bgMs = typeof opts.bgReclaimMs === "number" && Number.isFinite(opts.bgReclaimMs) ? Math.max(400, opts.bgReclaimMs) : 4000;
    const maxMs = typeof opts.maxLifeMs === "number" && Number.isFinite(opts.maxLifeMs) ? Math.max(bgMs + 1000, opts.maxLifeMs) : 60000;
    const rec = {
      win,
      onRet() { if (_pendingHandoff === rec && Date.now() - t0 >= minMs && document.visibilityState !== "hidden") closePendingHandoff({ close: true }); },
      onVis() { if (_pendingHandoff === rec && document.visibilityState === "visible" && Date.now() - t0 >= minMs) closePendingHandoff({ close: true }); },
      onEnd() { closePendingHandoff({ close: true }); },
      t1: setTimeout(() => {
        if (_pendingHandoff !== rec) return;
        try { if (win.closed) { closePendingHandoff({ close: false }); return; } } catch {}
        if (document.hidden || !(typeof document.hasFocus === "function" && document.hasFocus())) closePendingHandoff({ close: true });
      }, bgMs),
      t2: setTimeout(() => { if (_pendingHandoff === rec) closePendingHandoff({ close: false }); }, maxMs),
    };
    _pendingHandoff = rec;
    try { window.addEventListener("focus", rec.onRet); } catch {}
    try { document.addEventListener("visibilitychange", rec.onVis); } catch {}
    try { window.addEventListener("pagehide", rec.onEnd); } catch {}
  }
  function notifyExtLinkBlocked(href, opts) {
    if (opts) opts.blocked = true;
    if (!opts?.preserveClipboard) {
      Promise.resolve(copyText(href)).then((ok) => toast(ok ? tx("common.extLinkBlockedCopied", "浏览器拦截了外部窗口，已复制链接") : tx("common.extLinkBlocked", "未能打开外部链接，请右键选择在浏览器中打开"), "attn"));
    }
    return true;
  }
  function openNativeAppUrl(rawUrl) {
    const safeHref = parseSafeSourceUrl(rawUrl);
    if (!safeHref || /^https?:\/\//i.test(safeHref)) return false;
    if (openViaGestureAnchor(safeHref, { sameWindow: true })) return true;
    try { window.location.href = safeHref; return true; } catch { return false; }
  }
  function openHandoffExternalUrl(rawUrl, opts = null) {
    if (isNativeAppSourceUrl(rawUrl)) return openNativeAppUrl(rawUrl);
    const parsed = parseSafeExternalUrl(rawUrl);
    if (!parsed) return false;
    const safariHandoff = typeof isIOSSafari === "function"
      ? isIOSSafari()
      : (isIOSWebKit() && !(typeof navigator !== "undefined" && /CriOS\/|FxiOS\/|EdgiOS\//i.test(String(navigator.userAgent || ""))));
    if (safariHandoff) return openViaGestureAnchor(parsed.href, { sameWindow: true });
    closePendingHandoff({ close: true });
    let win = null;
    const preferPopup = typeof opts?.preferPopup === "boolean" ? opts.preferPopup : !isStandaloneMode();
    if (preferPopup) try { win = window.open(parsed.href, "_blank", "popup,width=460,height=320"); } catch {}
    if (!win) try { win = window.open(parsed.href, "_blank"); } catch {}
    if (!win) return notifyExtLinkBlocked(parsed.href, opts);
    try { win.focus?.(); } catch {}
    trackHandoffWindow(win, opts || {});
    return true;
  }
  function openSafeExternalUrl(rawUrl, opts = null) {
    if (isNativeAppSourceUrl(rawUrl)) return openNativeAppUrl(rawUrl);
    const parsed = parseSafeExternalUrl(rawUrl);
    if (!parsed) return false;
    if (opts?.handoff) return openHandoffExternalUrl(parsed.href, opts);
    const standalone = isStandaloneMode();
    if (standalone && isIOSWebKit() && opts?.fromButton) return openViaGestureAnchor(parsed.href);
    let win = null;
    try { win = standalone ? window.open(parsed.href, "_blank") : window.open(parsed.href, "_blank", "noopener,noreferrer"); } catch {}
    if (win) {
      try { win.opener = null; } catch {}
      try { win.focus?.(); } catch {}
      return true;
    }
    return standalone ? notifyExtLinkBlocked(parsed.href, opts) : true;
  }
  function openExternalLinkInStandalone(a, ev) {
    if (!a || !ev || ev.defaultPrevented) return false;
    if (ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) return false;
    if (!isStandaloneMode()) return false;
    if (a.hasAttribute?.("download") || a.getAttribute?.("aria-disabled") === "true") return false;
    if (a.id === "fv-wide" || a.id === "lb-open" || a.id === "lb-dl") return false;
    const rawHref = (a.getAttribute?.("href") || "").trim();
    const parsed = parseSafeExternalUrl(rawHref);
    if (!parsed) return false;
    if (parsed.origin === location.origin && a.getAttribute?.("target") !== "_blank") return false;
    if (window.getSelection?.()?.toString()) return false;
    ev.preventDefault();
    return openSafeExternalUrl(parsed.href);
  }
  document.addEventListener("click", (e) => {
    const a = e.target?.closest?.("a[href]");
    if (!a) return;
    const rawHref = (a.getAttribute?.("href") || "").trim();
    if (a.dataset?.sourceNative === "1" || (a.classList?.contains?.("src-badge") && isNativeAppSourceUrl(rawHref))) {
      if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
      if (window.getSelection?.()?.toString()) return;
      const safeNative = parseSafeSourceUrl(rawHref);
      if (!safeNative || /^https?:\/\//i.test(safeNative)) {
        e.preventDefault();
        return;
      }
      if (a.getAttribute?.("target") !== "_self") a.setAttribute?.("target", "_self");
      return;
    }
    if (a.dataset?.sourceHandoff === "1") {
      if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
      if (window.getSelection?.()?.toString()) return;
      const parsed = parseSafeExternalUrl(rawHref);
      if (!parsed) return;
      if (isIOSSafari()) {
        if (a.getAttribute?.("target") === "_blank") a.removeAttribute?.("target");
        return;
      }
      e.preventDefault();
      openHandoffExternalUrl(parsed.href, { preferPopup: !isStandaloneMode() });
      return;
    }
    openExternalLinkInStandalone(a, e);
  });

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
  const CSV_EXT = /\.(csv|tsv)$/i;
  const TSV_EXT = /\.tsv$/i;
  const HTML_SANDBOX_ATTR = "allow-scripts allow-forms allow-popups allow-modals allow-downloads";
  const CSV_MAX_PARSE_ROWS = 5000;
  const CSV_PAGE_SIZE = 100;
  const CSV_NUM_RE = /^[+-]?(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?%?$/;
  function fileRelContextFromOpts(opts = {}) {
    const cwd = String(opts.cwd || "").trim();
    const rel = String(opts.rawRelPath || "").trim();
    return cwd && rel ? { cwd, rel } : null;
  }
  function fileRelQuerySuffix(relCtx) {
    if (!relCtx || !relCtx.cwd || !relCtx.rel) return "";
    return "&cwd=" + encodeURIComponent(relCtx.cwd) + "&rel=" + encodeURIComponent(relCtx.rel);
  }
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
  const fileLinkAttrs = (rawPath, escapedPath, titleText, extraCls = "") => {
    const ext = extraCls ? ` ${extraCls}` : "";
    return HTML_EXT.test(rawPath)
      ? `class="fpath html-link${ext}" href="${esc(htmlFileURL(rawPath))}" data-path="${escapedPath}" title="${esc(tx("file.previewHtmlTip", "预览 HTML：{path}", { path: rawPath }))}"`
      : IMG_EXT.test(rawPath)
      ? `class="fpath img-link${ext}" href="#" data-path="${escapedPath}" title="${esc(tx("file.viewImgTip", "查看大图 {name}", { name: rawPath }))}"`
      : `class="fpath${ext}" href="#" data-path="${escapedPath}" title="${titleText}"`;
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
  function renderInlineFilePathLink(rawPath, escapedLabel, asCodeChip = false, extraAttrs = "", displayPath = "") {
    const ep = esc(rawPath);
    const parts = compactFilePathParts(displayPath || rawPath);
    if (parts.compact) {
      return `<a ${fileLinkAttrs(rawPath, ep, ep, "has-code-link is-compact-path")}${extraAttrs}><code class="code-link is-compact-path">${renderCompactPathInner(parts)}</code></a>`;
    }
    if (asCodeChip) {
      return `<a ${fileLinkAttrs(rawPath, ep, ep, "has-code-link")}${extraAttrs}><code class="code-link">${escapedLabel}</code></a>`;
    }
    return `<a ${fileLinkAttrs(rawPath, ep, ep)}${extraAttrs}>${escapedLabel}</a>`;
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
  async function fetchHtmlFile(path, tries = fileTries(), relQS = "", opts = null) {
    const maxAutoBytes = opts && opts.maxAutoBytes > 0 ? opts.maxAutoBytes : 0;
    for (const m of tries) {
      const q = `/api/file?path=${encodeURIComponent(path)}${m ? "&machine=" + encodeURIComponent(m) : ""}&as=html${relQS}`;
      const r = routeReq(q);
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
    if (view === "pane") {
      const a = find(current);
      if (a?.cwd) return a.cwd;
    }
    if (view === "ext") {
      const id = extCur || "";
      const x = id.startsWith("h:") ? hist.find((h) => h.id === id.slice(2)) : ext.find((e) => e.id === id);
      if (x?.cwd) return x.cwd;
    }
    return "";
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
  function fileContextMachine() {
    if (view === "pane") return find(current)?.machine;
    if (view === "ext") {
      const id = extCur || "";
      return (id.startsWith("h:") ? hist.find((h) => h.id === id.slice(2)) : sessionRefOf(id) || ext.find((x) => x.id === id))?.machine;
    }
  }
  function thumbRequestWidth() {
    if (typeof window !== "undefined" && (window.devicePixelRatio || 1) >= 1.5 && (window.innerWidth || 0) > 760) {
      return 720;
    }
    return 640;
  }
  async function fetchFile(path, machine, relQS = "", opts = null) {
    const isImg = IMG_EXT.test(path);
    const thumbW = isImg && opts && Number(opts.thumbW) > 0 ? Math.round(Number(opts.thumbW)) : 0;
    const q = `/api/file?path=${encodeURIComponent(path)}${machine ? "&machine=" + encodeURIComponent(machine) : ""}${isImg ? "&as=image" : ""}${thumbW ? "&w=" + thumbW : ""}${relQS}`;
    const r = routeReq(q);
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
  async function findFileCandidates(candidates, tries = fileTries(), relQS = "") {
    for (const m of tries) {
      for (const p of candidates) {
        const f = await fetchFile(p, m, relQS);
        if (f) return { file: f, reqPath: p };
      }
    }
    return null;
  }
  async function fetchHtmlFileCandidates(candidates, tries = fileTries(), relQS = "") {
    for (const m of tries) {
      for (const p of candidates) {
        const hf = await fetchHtmlFile(p, [m], relQS);
        if (hf) return { file: hf, reqPath: p };
      }
    }
    return null;
  }
  async function probeVideoFileCandidates(candidates, tries = fileTries(), relQS = "") {
    for (const m of tries) {
      for (const p of candidates) {
        const vf = await probeVideoFile(p, [m], relQS);
        if (vf) return { file: vf, reqPath: p };
      }
    }
    return null;
  }
  let fileUrl = "", wideFileUrl = "", fileSeq = 0, wideSeq = 0;
  let fvCur = null, rvCur = null;
  let fileNavStack = [], fvLastReqPath = "", fvLastMachine = "";
  const FILE_NAV_MAX = 30;
  function captureFileNavEntry() {
    if (!fvCur) return null;
    const p = fvCur.path || fvCur.reqPath || "";
    if (!p) return null;
    const body = $("#fv-body");
    return {
      path: p,
      reqPath: fvCur.reqPath || p,
      machine: fvCur.machine || "",
      name: cleanAttachName(p),
      scrollTop: body ? Math.max(0, Math.round(body.scrollTop || 0)) : 0,
      scrollLeft: body ? Math.max(0, Math.round(body.scrollLeft || 0)) : 0,
      csvMode: fvCur.isCsv ? (fvCur.viewMode || "table") : "",
      csvPage: fvCur.isCsv ? (fvCur.csvPage || 0) : 0,
    };
  }
  function renderFileErrorHtml(msg, attemptedPath = "", { allowNavBack = false, isWide = false } = {}) {
    const pathHtml = attemptedPath ? `<p class="fv-err-path">${esc(attemptedPath)}</p>` : "";
    let btnHtml = "";
    if (allowNavBack && fileNavStack.length > 0) {
      const prev = fileNavStack[fileNavStack.length - 1];
      const prevName = prev?.name || cleanAttachName(prev?.path || prev?.reqPath || "");
      const lbl = prevName ? tx("file.navBackTo", "返回 {name}", { name: prevName }) : tx("file.navBack", "返回上一个文件");
      btnHtml = `<button type="button" class="fv-err-back" data-fv-nav-back><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M15 18l-6-6 6-6"/></svg><span>${esc(lbl)}</span></button>`;
    } else if (isWide && navCur > 0) {
      const lbl = tx("file.navBack", "返回上一个文件");
      btnHtml = `<button type="button" class="fv-err-back" data-rv-nav-back><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M15 18l-6-6 6-6"/></svg><span>${esc(lbl)}</span></button>`;
    }
    return `<div class="fv-err"><p class="fv-note">${esc(msg)}</p>${pathHtml}${btnHtml}</div>`;
  }
  let fvAnchorSeq = 0, fvAnchorPulseTimer = 0;
  function normalizeMdAnchorText(raw) {
    return String(raw || "")
      .replace(/^\[[ xX~/]\]\s*/, "")
      .replace(/[\u200b-\u200d\ufeff]/g, "")
      .replace(/\s+/g, " ")
      .replace(/[…]+$/, "")
      .trim()
      .toLowerCase();
  }
  function stripMdLineForAnchor(rawLine) {
    let s = String(rawLine || "").trim();
    s = s.replace(/^#{1,6}\s+/, "");
    s = s.replace(/^[-*+•]\s+/, "");
    s = s.replace(/^\d+[.)]\s+/, "");
    s = s.replace(/^`?\[[ xX~/]\]`?\s+/, "");
    s = s.replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1");
    s = s.replace(/\[([^\]]+)\]\([^)]*\)/g, "$1");
    s = s.replace(/`([^`]+)`/g, "$1");
    s = s.replace(/\*\*\*([^*]+)\*\*\*/g, "$1");
    s = s.replace(/\*\*([^*]+)\*\*/g, "$1");
    s = s.replace(/~~([^~]+)~~/g, "$1");
    s = s.replace(/(^|[\s(（])\*([^*\n]+)\*/g, "$1$2");
    return normalizeMdAnchorText(s);
  }
  function findMarkdownAnchorTarget(rootEl, rawText, anchor) {
    if (!rootEl || !anchor || typeof rootEl.querySelectorAll !== "function") return null;
    const normTitle = normalizeMdAnchorText(anchor.title || "");
    const normObj = normalizeMdAnchorText(anchor.objective || "");
    const lineNum = Number(anchor.line) || 0;
    const wantKind = anchor.kind === "heading" ? "heading" : "item";

    let rawNorm = "";
    let rawKind = wantKind;
    let rawOrd = -1;
    if (lineNum > 0 && rawText) {
      const rawLines = String(rawText).replace(/\r\n?/g, "\n").split("\n");
      let inFence = false;
      let hIdx = -1;
      let liIdx = -1;
      for (let i = 0; i < rawLines.length; i++) {
        const l = rawLines[i];
        const t = l.trim();
        if (/^(?:`{3,}|~{3,})/.test(t)) { inFence = !inFence; continue; }
        if (inFence) continue;
        const isH = /^#{1,4}\s+/.test(l);
        const isLi = /^\s*(?:[-*+•]|\d+[.)])\s+/.test(l);
        if (isH) hIdx++;
        if (isLi) liIdx++;
        if (i + 1 === lineNum) {
          rawNorm = stripMdLineForAnchor(l);
          if (isH) { rawKind = "heading"; rawOrd = hIdx; }
          else if (isLi) { rawKind = "item"; rawOrd = liIdx; }
          break;
        }
      }
    }

    const headings = [...(rootEl.querySelectorAll("h1, h2, h3, h4, h5, h6") || [])];
    const items = [...(rootEl.querySelectorAll("li") || [])];
    const allNodes = [...(rootEl.querySelectorAll("h1, h2, h3, h4, h5, h6, li") || [])];
    const objByNode = new Map();
    let curHeadingNorm = "";
    for (const n of allNodes) {
      if (/^H[1-6]$/i.test(n.tagName || "")) curHeadingNorm = normalizeMdAnchorText(n.textContent || "");
      else objByNode.set(n, curHeadingNorm);
    }

    const primaryList = rawKind === "heading" ? headings : items;
    const fallbackList = rawKind === "heading" ? items : headings;

    const matchesText = (elNorm) => {
      if (!elNorm) return false;
      if (rawNorm && (elNorm === rawNorm || elNorm.startsWith(rawNorm) || rawNorm.startsWith(elNorm))) return true;
      if (normTitle && (elNorm === normTitle || elNorm.startsWith(normTitle) || elNorm.includes(normTitle))) return true;
      return false;
    };

    if (rawOrd >= 0 && rawOrd < primaryList.length) {
      const direct = primaryList[rawOrd];
      if (matchesText(normalizeMdAnchorText(direct.textContent || ""))) return direct;
    }

    const pickBest = (list, useOrd) => {
      let best = null, bestScore = 0;
      for (let i = 0; i < list.length; i++) {
        const el = list[i];
        const elNorm = normalizeMdAnchorText(el.textContent || "");
        if (!elNorm) continue;
        let score = 0;
        if (rawNorm && elNorm === rawNorm) score = 120;
        else if (normTitle && elNorm === normTitle) score = 110;
        else if (normTitle && elNorm.startsWith(normTitle)) score = 95;
        else if (rawNorm && rawNorm.length >= 4 && (elNorm.startsWith(rawNorm) || rawNorm.startsWith(elNorm))) score = 85;
        else if (normTitle && normTitle.length >= 2 && elNorm.includes(normTitle)) score = 75;
        else if (rawNorm && rawNorm.length >= 8 && elNorm.includes(rawNorm.slice(0, 24))) score = 65;
        if (score <= 0) continue;
        if (normObj) {
          const hNorm = objByNode.get(el) || "";
          if (hNorm && (hNorm === normObj || hNorm.includes(normObj) || normObj.includes(hNorm))) score += 12;
        }
        if (useOrd && rawOrd >= 0) {
          score += Math.max(0, 8 - Math.abs(i - rawOrd));
        }
        if (score > bestScore) { bestScore = score; best = el; }
      }
      return best;
    };

    return pickBest(primaryList, true) || pickBest(fallbackList, false) || null;
  }
  function scrollIntoViewSettled(target, scroller, behavior) {
    if (!target || typeof target.scrollIntoView !== "function") return Promise.resolve();
    let res;
    try {
      res = target.scrollIntoView({ behavior, block: "center", inline: "nearest" });
    } catch {
      try { res = target.scrollIntoView(); } catch { return Promise.resolve(); }
    }
    if (res && typeof res.then === "function") return res;
    if (behavior !== "smooth" || !scroller || typeof scroller.addEventListener !== "function") {
      return Promise.resolve();
    }
    return new Promise((resolve) => {
      let tid = 0;
      const done = () => {
        clearTimeout(tid);
        scroller.removeEventListener("scrollend", done);
        scroller.removeEventListener("scroll", onScroll);
        resolve();
      };
      const onScroll = () => {
        clearTimeout(tid);
        tid = setTimeout(done, 100);
      };
      scroller.addEventListener("scrollend", done, { once: true });
      scroller.addEventListener("scroll", onScroll, { passive: true });
      tid = setTimeout(done, 110);
    });
  }
  function pulseMarkdownAnchor(rootEl, target) {
    if (!target?.classList) return;
    if (fvAnchorPulseTimer) { clearTimeout(fvAnchorPulseTimer); fvAnchorPulseTimer = 0; }
    for (const prev of rootEl?.querySelectorAll?.(".is-anchor-pulse") || []) {
      prev.classList.remove("is-anchor-pulse");
    }
    void target.offsetWidth;
    target.classList.add("is-anchor-pulse");
    fvAnchorPulseTimer = setTimeout(() => {
      fvAnchorPulseTimer = 0;
      target.classList?.remove("is-anchor-pulse");
    }, 2500);
  }
  function applyFileAnchor(bodyEl, seqId, rawText, anchor) {
    const rootEl = bodyEl?.querySelector?.("#fv-code-src") || bodyEl;
    const target = findMarkdownAnchorTarget(rootEl, rawText, anchor);
    if (!target) return false;
    const anchorId = ++fvAnchorSeq;
    const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
    const behavior = reduced ? "auto" : "smooth";
    const run = async () => {
      if (anchorId !== fvAnchorSeq || seqId !== fileSeq || !target.isConnected) return;
      await scrollIntoViewSettled(target, bodyEl, behavior);
      if (anchorId !== fvAnchorSeq || seqId !== fileSeq || !target.isConnected) return;
      pulseMarkdownAnchor(rootEl, target);
    };
    if (typeof requestAnimationFrame === "function") requestAnimationFrame(() => { run(); });
    else run();
    return true;
  }
  function applyFileScroll(bodyEl, seqId, opts = {}) {
    if (!bodyEl) return;
    if (opts.anchor && !opts.restoringFileNav) {
      if (applyFileAnchor(bodyEl, seqId, fvCur?.rawText || "", opts.anchor)) return;
    }
    const top = opts.restoringFileNav ? Math.max(0, Number(opts.restoreScrollTop) || 0) : 0;
    const left = opts.restoringFileNav ? Math.max(0, Number(opts.restoreScrollLeft) || 0) : 0;
    if (opts.restoringFileNav || !opts.preResetScroll) {
      bodyEl.scrollTop = top;
      bodyEl.scrollLeft = left;
    }
    if (opts.restoringFileNav && (top > 0 || left > 0) && typeof requestAnimationFrame === "function") {
      requestAnimationFrame(() => {
        if (seqId === fileSeq && bodyEl) {
          bodyEl.scrollTop = top;
          bodyEl.scrollLeft = left;
        }
      });
    }
  }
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
  function videoLimitNote(downloadable) {
    return downloadable
      ? tx("file.videoTooBig", "视频超过 100 MB，无法在线预览（可点右上角下载原件）。")
      : tx("file.videoDownloadAtHub", "视频超过 100 MB，请直接打开文件所在的 Hub 下载原件。");
  }
  async function readDownloadBlob(res, limitMessage) {
    if (+res.headers.get("Content-Length") > FILE_DL_MAX || +res.headers.get("X-File-Size") > FILE_DL_MAX) {
      await res.body?.cancel();
      throw new Error(limitMessage);
    }
    if (res.body === null) return new Blob([]);
    const reader = res.body.getReader();
    const chunks = [];
    let size = 0;
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        size += value.byteLength;
        if (size > FILE_DL_MAX) {
          await reader.cancel();
          throw new Error(limitMessage);
        }
        chunks.push(value);
      }
    } finally {
      reader.releaseLock();
    }
    return new Blob(chunks, { type: res.headers.get("Content-Type") || "" });
  }
  async function downloadCurFile(cur) {
    if (!cur?.reqPath) return;
    const fileName = baseFileName(cur.path || cur.reqPath);
    const machine = cur.machine || "";
    const q = `/api/file?path=${encodeURIComponent(cur.reqPath)}${machine ? "&machine=" + encodeURIComponent(machine) : ""}${cur.exact ? EXACT_QS : ""}&download=1`;
    const r = routeReq(q);
    const buffered = !!r.hub;
    const limitMessage = cur.kind === "video" ? videoLimitNote(false) : tx("file.dlTooBig", "文件超过 100 MB，无法通过网页直接下载");
    if ((buffered || cur.kind !== "video") && (cur.size > FILE_DL_MAX || cur.blob?.size > FILE_DL_MAX)) {
      toast(limitMessage, "attn");
      return;
    }
    if (buffered) {
      try {
        const res = await fetch(r.url, {
          headers: r.hub ? { Authorization: "Bearer " + r.hub.token } : {},
          credentials: r.hub ? "omit" : "same-origin",
        });
        const blob = await readDownloadBlob(res, limitMessage);
        if (!res.ok) {
          let e = {};
          try { e = JSON.parse(await blob.text()); } catch {}
          throw new Error(e.error || tx("file.dlFailed", "下载失败"));
        }
        triggerBlobDownload(blob, fileName);
      } catch (err) {
        toast(err.message || tx("file.dlFailed", "下载失败"), "attn");
      }
      return;
    }
    const a = document.createElement("a");
    a.href = q;
    a.download = fileName;
    a.style.display = "none";
    document.body.append(a);
    a.click();
    a.remove();
  }
  async function fetchFullTextForCopy(cur) {
    const q = `/api/file?path=${encodeURIComponent(cur.reqPath)}${cur.machine ? "&machine=" + encodeURIComponent(cur.machine) : ""}${cur.exact ? EXACT_QS : ""}&download=1`;
    const r = routeReq(q);
    const res = await authFetch(r.url, {
      headers: r.hub ? { Authorization: "Bearer " + r.hub.token } : {},
      credentials: r.hub ? "omit" : "same-origin",
    }, !!r.hub);
    if (res.status === 401 && !r.hub) { showLogin(); throw new Error("unauthorized"); }
    if (!res.ok) {
      let e = {};
      try { e = await res.json(); } catch {}
      throw new Error(e.error || tx("file.fetchRawFailed", "拉取完整原文失败"));
    }
    const full = await res.text();
    cur.rawText = full;
    cur.truncated = false;
    return full;
  }
  function syncFileBar(prefix, { langLabel = "", isHtml = false, modeSeg = false, activeMode = "table", copyable = false, copyTitle = tx("file.copyAll", "复制全文"), downloadable = false, wideHref = "" }) {
    const lEl = $("#" + prefix + "-lang"), cWrap = $("#" + prefix + "-copy-wrap"), cBtn = $("#" + prefix + "-copy");
    const dlBtn = $("#" + prefix + "-dl"), wideBtn = prefix === "fv" ? $("#fv-wide") : null;
    const segEl = $("#" + prefix + "-mode-seg");
    const sbTag = prefix === "fv" ? $("#fv-sandbox-tag") : null;
    if (lEl) {
      lEl.hidden = !langLabel;
      lEl.textContent = langLabel;
      lEl.classList.toggle("is-html", !!isHtml);
    }
    if (sbTag) sbTag.hidden = !isHtml;
    if (segEl) {
      segEl.hidden = !modeSeg;
      if (modeSeg) {
        segEl.querySelectorAll("button").forEach((b) => {
          const m = b.dataset[prefix + "Mode"] || "";
          const on = m === activeMode;
          b.classList.toggle("on", on);
          b.setAttribute("aria-pressed", on ? "true" : "false");
        });
      }
    }
    if (dlBtn) dlBtn.hidden = !downloadable;
    if (cWrap) cWrap.hidden = !copyable;
    if (cBtn) {
      cBtn.title = copyTitle;
      cBtn.setAttribute("aria-label", copyTitle);
      cBtn.removeAttribute("data-copied");
    }
    if (wideBtn) {
      wideBtn.hidden = !wideHref;
      if (wideHref) {
        wideBtn.href = wideHref;
        const lbl = isHtml ? tx("file.openHtmlNewTab", "在新标签打开 HTML") : tx("file.openWide", "新标签宽屏阅读");
        wideBtn.title = lbl;
        wideBtn.setAttribute("aria-label", lbl);
      }
    }
  }
  function renderDelimitedStage(prefix, cur, body, cut) {
    const srcId = prefix + "-code-src";
    body.classList.remove("is-code", "is-html", "is-csv");
    if (cur.viewMode === "raw") {
      renderCodeBody(body, cur.reqPath, cur.rawText || "", cut, srcId, prefix === "rv");
      return;
    }
    body.classList.add("is-csv");
    const parsed = cur.csvParsed || (cur.csvParsed = parseDelimitedTable(cur.rawText || "", cur.csvDelimiter || ","));
    const totalRows = parsed.rows.length;
    const totalCols = parsed.colCount;
    const totalPages = Math.max(1, Math.ceil(totalRows / CSV_PAGE_SIZE));
    const page = Math.max(0, Math.min(totalPages - 1, cur.csvPage || 0));
    cur.csvPage = page;
    const start = page * CSV_PAGE_SIZE;
    const end = Math.min(totalRows, start + CSV_PAGE_SIZE);
    const slice = parsed.rows.slice(start, end);
    const kindTag = cur.csvDelimiter === "\t" ? "TSV" : "CSV";
    const moreSign = (parsed.capped || cur.truncated) ? "+" : "";
    const metaInfo = tx("file.csvMeta", "{kind} · {rows}{more} 行 · {cols} 列{range}{capped}", { kind: kindTag, rows: totalRows, more: moreSign, cols: totalCols, range: totalRows > CSV_PAGE_SIZE ? tx("file.csvRange", " · 显示第 {start}–{end} 行", { start: start + 1, end }) : "", capped: parsed.capped ? tx("file.csvCapped", "（已安全限行前 {max} 行）", { max: CSV_MAX_PARSE_ROWS }) : "" });
    const pagerHtml = totalPages > 1
      ? `<div class="csv-pager"><button type="button" data-csv-page="${page - 1}"${page <= 0 ? " disabled" : ""}>${esc(tx("file.prevPage", "上一页"))}</button><span>${esc(tx("file.pageOf", "第 {page} / {total} 页", { page: page + 1, total: totalPages }))}</span><button type="button" data-csv-page="${page + 1}"${page >= totalPages - 1 ? " disabled" : ""}>${esc(tx("file.nextPage", "下一页"))}</button></div>`
      : "";
    if (!totalCols) {
      body.innerHTML = `<div class="csv-stage"><div class="csv-meta-bar"><span class="csv-meta-info">${esc(metaInfo)}</span></div><div class="csv-empty">${esc(tx("file.csvEmpty", "表格为空"))}</div>${cut}</div>`;
      syncElVH(body.querySelector?.(".csv-stage"));
      return;
    }
    const thHtml = `<th class="csv-rn" scope="col">#</th>` + parsed.headers.map((h) => `<th scope="col" title="${esc(h)}">${esc(h)}</th>`).join("");
    const trHtml = slice.length
      ? slice.map((r, ri) => {
          const rn = start + ri + 1;
          const tds = r.map((cell) => {
            const val = cell ?? "";
            const trimmed = val.trim();
            const cls = !trimmed ? " is-empty" : (!val.includes("\n") && CSV_NUM_RE.test(trimmed) ? " is-num" : "");
            return `<td class="${cls.trim()}">${esc(val)}</td>`;
          }).join("");
          return `<tr><th class="csv-rn" scope="row">${rn}</th>${tds}</tr>`;
        }).join("")
      : `<tr><td colspan="${totalCols + 1}" class="csv-empty">${esc(tx("file.csvHeadersOnly", "仅有表头，暂无数据行"))}</td></tr>`;
    body.innerHTML = `<div class="csv-stage"><div class="csv-meta-bar"><span class="csv-meta-info" title="${esc(metaInfo)}">${esc(metaInfo)}</span>${pagerHtml}</div><div class="csv-wrap" tabindex="0" role="region" aria-label="${esc(tx("file.csvRegionAria", "{name} 表格预览", { name: baseFileName(cur.path || cur.reqPath) }))}"><table class="csv-table"><thead><tr>${thHtml}</tr></thead><tbody>${trHtml}</tbody></table></div>${cut}</div>`;
    syncElVH(body.querySelector?.(".csv-stage"));
  }
  function renderCodeBody(body, path, text, cut, srcId, wrapCard = false) {
    const lang = detectCodeLang(path, true);
    const norm = text.replace(/\r\n/g, "\n").replace(/\n$/, "");
    let lines = 1;
    for (let i = 0; i < norm.length && lines <= HL_MAX_LINES + 1; i++) if (norm.charCodeAt(i) === 10) lines++;
    let inner = "";
    if (lang && norm.length <= HL_MAX_BYTES && lines <= HL_MAX_LINES) {
      const nums = Array.from({ length: lines }, (_, i) => i + 1).join("\n");
      body.classList.add("is-code");
      inner = `<div class="fv-code"><div class="fv-ln" aria-hidden="true">${nums}</div><pre class="fv-pre"><code id="${srcId}">${highlightCode(norm, lang.id)}</code></pre></div>`;
    } else if (lang) {
      body.classList.add("is-code");
      inner = `<pre class="fv-pre fv-large" id="${srcId}">${esc(norm)}</pre>`;
    } else if (wrapCard) {
      body.classList.add("is-code");
      inner = `<pre class="fv-pre fv-large" id="${srcId}">${esc(text)}</pre>`;
    } else {
      inner = `<pre class="fv-pre" id="${srcId}">${esc(text)}</pre>`;
    }
    body.innerHTML = wrapCard ? `<div class="rv-code-card">${inner}</div>${cut}` : `${inner}${cut}`;
    return lang;
  }
  async function openFile(path, opts = {}) {
    const rawInput = String(path || "").trim();
    const exact = typeof opts.onlyMachine === "string";
    const candidates = opts.invalid ? [] : buildFileOpenCandidates(rawInput, exact ? {} : opts);
    const primaryPath = candidates[0] || rawInput;
    // cwd/rel context for the backend one-level subdir fallback (Worker
    // drawer clicks under a multi-repo workspace root).
    const relQS = exact ? EXACT_QS : fileRelQuerySuffix(fileRelContextFromOpts(opts));
    if (!opts.invalid && IMG_EXT.test(primaryPath)) { openLightbox([exact ? { path: primaryPath, machine: opts.onlyMachine, exact } : { path: primaryPath }], 0); return; }
    const body = $("#fv-body");
    if (!opts.invalid && fvCur) {
      const sameCur = (fvCur.path && fvCur.path === primaryPath) || (fvCur.reqPath && fvCur.reqPath === primaryPath);
      if (sameCur) {
        if (opts.anchor && !opts.forceReload && fvCur.kind === "text" && MD_EXT.test(fvCur.path || fvCur.reqPath || primaryPath) && body?.querySelector?.("#fv-code-src")) {
          showFilePane(opts);
          applyFileScroll(body, fileSeq, opts);
          return;
        }
        if (opts.fromFileNav) {
          if (body) body.scrollTop = 0;
          return;
        }
      }
    }
    const prevEntry = opts.fromFileNav ? captureFileNavEntry() : null;
    if (opts.fromFileNav) {
      if (prevEntry) {
        fileNavStack.push(prevEntry);
        if (fileNavStack.length > FILE_NAV_MAX) fileNavStack.shift();
        if (isDrawerHistorySyncEnabled()) pushDrawerHistoryDepth(totalDrawerReturnDepth());
      }
    } else if (!opts.restoringFileNav) {
      if (fileNavStack.length && isDrawerHistorySyncEnabled() && !drawerReturnStack.length && currentDrawerHistoryDepth() > 0) {
        drawerHistoryGen++;
      }
      fileNavStack = [];
    }
    const seq = ++fileSeq;
    fvCur = null;
    fvLastReqPath = primaryPath;
    fvLastMachine = exact ? opts.onlyMachine : opts.machine || "";
    body.classList.remove("is-code", "is-html", "is-csv");
    const initMachine = exact ? opts.onlyMachine : opts.machine || fileContextMachine() || "";
    const isHtml = HTML_EXT.test(primaryPath);
    const isVideo = VIDEO_EXT.test(primaryPath);
    const vExt = isVideo ? (cleanAttachName(primaryPath).split(".").pop() || "mp4").toUpperCase() : "";
    syncFileBar("fv", { isHtml, langLabel: isHtml ? "HTML" : vExt, wideHref: opts.invalid ? "" : (isHtml ? htmlFileURL(primaryPath, initMachine, relQS) : wideFileHash(primaryPath, initMachine, exact)) });
    $("#fv-name").textContent = cleanAttachName(primaryPath || rawInput);
    $("#fv-path").textContent = primaryPath || rawInput;
    $("#fv-path").title = primaryPath || rawInput;
    if (opts.invalid || !candidates.length) {
      showFilePane(opts);
      syncFileBar("fv", {});
      body.innerHTML = renderFileErrorHtml(tx("file.invalidPath", "无效或越界的文件路径，无法打开。"), rawInput, { allowNavBack: true });
      return;
    }
    body.innerHTML = `<p class="fv-note muted">${esc(tx("common.reading", "读取中…"))}</p>`;
    showFilePane(opts);
    const tries = exact ? [opts.onlyMachine] : fileTries(opts.machine !== undefined ? opts.machine : null);
    if (isVideo) {
      let hit = null;
      try {
        hit = await probeVideoFileCandidates(candidates, tries, relQS);
      } catch (e) { syncFileBar("fv", {}); body.innerHTML = renderFileErrorHtml(e.message, primaryPath, { allowNavBack: true }); return; }
      if (seq !== fileSeq) return;
      if (!hit) { syncFileBar("fv", {}); body.innerHTML = renderFileErrorHtml(tries.length > 1 ? tx("file.notFoundMany", "在各台电脑上都没找到这个文件。") : tx("file.notFoundOne", "在这台电脑上都没找到这个文件。"), primaryPath, { allowNavBack: true }); return; }
      const vf = hit.file, usedPath = vf.resolvedPath || hit.reqPath;
      const where = (state.machines || []).length > 1 || vf.machine ? machineName(vf.machine) + " · " : "";
      $("#fv-path").textContent = where + vf.path + (vf.size ? " · " + fmtSize(vf.size) : "");
      $("#fv-path").title = vf.path;
      fvCur = { reqPath: usedPath, path: vf.path, machine: vf.machine || "", kind: "video", size: vf.size, rawText: "", truncated: false, exact };
      fvLastReqPath = vf.path || usedPath;
      fvLastMachine = vf.machine || "";
      syncFileBar("fv", { langLabel: vExt, downloadable: vf.downloadable, wideHref: wideFileHash(usedPath, vf.machine || "", exact) });
      if (vf.tooBig) {
        body.innerHTML = `<p class="fv-note">${esc(videoLimitNote(vf.downloadable))}</p>`;
        if (view === "calico") syncActiveFileMarks($("#super-thread"), vf.path || usedPath);
        return;
      }
      body.innerHTML = `<div class="fv-video"><video class="att-video-el" controls playsinline webkit-playsinline preload="metadata" width="640" height="360" aria-label="${esc(tx("file.videoAria", "视频 {name}", { name: cleanAttachName(usedPath) }))}"></video></div>`;
      const vid = body.querySelector("video");
      if (vid) {
        syncElVH(vid);
        const showErr = () => {
          if (seq !== fileSeq) return;
          body.innerHTML = `<p class="fv-note">${esc(tx("file.videoCantPlay", "这段视频暂时无法在浏览器直接播放（可点右上角下载原件）。"))}</p>`;
        };
        vid.addEventListener("error", showErr, { once: true });
        bindVideoSource(vid, usedPath, vf.machine || "", showErr, exact);
      }
      if (view === "calico") syncActiveFileMarks($("#super-thread"), vf.path || usedPath);
      return;
    }
    if (isHtml) {
      let hit = null;
      try {
        hit = await fetchHtmlFileCandidates(candidates, tries, relQS);
      } catch (e) { syncFileBar("fv", {}); body.innerHTML = renderFileErrorHtml(e.message, primaryPath, { allowNavBack: true }); return; }
      if (seq !== fileSeq) return;
      if (!hit) { syncFileBar("fv", {}); body.innerHTML = renderFileErrorHtml(tries.length > 1 ? tx("file.notFoundMany", "在各台电脑上都没找到这个文件。") : tx("file.notFoundOne", "在这台电脑上都没找到这个文件。"), primaryPath, { allowNavBack: true }); return; }
      const hf = hit.file, usedPath = hf.resolvedPath || hf.path || hit.reqPath;
      const where = (state.machines || []).length > 1 || hf.machine ? machineName(hf.machine) + " · " : "";
      $("#fv-path").textContent = where + hf.path + " · " + fmtSize(hf.size);
      $("#fv-path").title = hf.path;
      const canDl = hf.size <= FILE_DL_MAX;
      fvCur = { reqPath: usedPath, path: hf.path, machine: hf.machine || "", kind: "html", size: hf.size, rawText: hf.htmlText, truncated: false, exact };
      fvLastReqPath = hf.path || usedPath;
      fvLastMachine = hf.machine || "";
      syncFileBar("fv", { langLabel: "HTML", isHtml: true, copyable: true, copyTitle: tx("file.copyHtml", "复制 HTML 源码"), downloadable: canDl, wideHref: htmlFileURL(usedPath, hf.machine || "", exact ? EXACT_QS : "") });
      body.classList.add("is-html");
      body.innerHTML = `<iframe class="fv-html-sandbox" sandbox="${HTML_SANDBOX_ATTR}" referrerpolicy="no-referrer" title="${esc(baseFileName(hf.path))}"></iframe>`;
      const frame = body.querySelector("iframe");
      if (frame) {
        syncElVH(frame);
        const t = currentVisualTheme();
        if (frame.style) frame.style.colorScheme = t;
        frame.srcdoc = buildSandboxedCardSrcdoc(hf.htmlText, { frameId: "", token: "", isFragment: false, isDark: t === "dark", measure: false });
      }
      if (view === "calico") syncActiveFileMarks($("#super-thread"), hf.path || usedPath);
      return;
    }
    let hit = null;
    try {
      hit = await findFileCandidates(candidates, tries, relQS);
    } catch (e) { syncFileBar("fv", {}); body.innerHTML = renderFileErrorHtml(e.message, primaryPath, { allowNavBack: true }); return; }
    if (seq !== fileSeq) return;
    if (!hit) { syncFileBar("fv", {}); body.innerHTML = renderFileErrorHtml(tries.length > 1 ? tx("file.notFoundMany", "在各台电脑上都没找到这个文件。") : tx("file.notFoundOne", "在这台电脑上都没找到这个文件。"), primaryPath, { allowNavBack: true }); return; }
    const f = hit.file, usedPath = f.resolvedPath || f.path || hit.reqPath;
    const where = (state.machines || []).length > 1 || f.machine ? machineName(f.machine) + " · " : "";
    $("#fv-path").textContent = where + f.path + " · " + fmtSize(f.size);
    $("#fv-path").title = f.path;
    if (fileUrl) URL.revokeObjectURL(fileUrl), fileUrl = "";
    const canDl = f.size <= FILE_DL_MAX;
    const wHref = wideFileHash(usedPath, f.machine || "", exact);
    fvCur = { reqPath: usedPath, path: f.path, machine: f.machine || "", kind: f.kind, size: f.size, blob: f.blob, rawText: "", truncated: false, exact };
    fvLastReqPath = f.path || usedPath;
    fvLastMachine = f.machine || "";
    if (f.kind === "image") {
      syncFileBar("fv", { downloadable: canDl, wideHref: wHref });
      const ext = usedPath.split(".").pop().toLowerCase();
      fileUrl = URL.createObjectURL(new Blob([f.blob], { type: IMG_TYPE[ext] || "image/" + ext }));
      body.innerHTML = `<div class="fv-img"><img src="${fileUrl}" alt=""></div>`;
      applyFileScroll(body, seq, opts);
      return;
    }
    if (f.kind !== "text") {
      syncFileBar("fv", { downloadable: canDl });
      body.innerHTML = `<p class="fv-note">${esc(tx("file.notText", "这个文件不是文本{tooBig}，没法在这里预览{canDl}。", { tooBig: f.size > 20 << 20 ? tx("file.tooBigClause", "，也太大了") : "", canDl: canDl ? tx("file.canDlClause", "（可点右上角下载原件）") : "" }))}</p>`;
      return;
    }
    const text = await f.blob.text();
    if (seq !== fileSeq) return;
    const truncated = f.size > f.blob.size;
    fvCur.rawText = text;
    fvCur.truncated = truncated;
    const cut = truncated ? `<p class="fv-note muted">${esc(tx("file.truncatedPreview", "文件有 {size}，这里只预览前 1 MB（点右上角下载可获取完整原件）。", { size: fmtSize(f.size) }))}</p>` : "";
    fvCur.cutHtml = cut;
    if (CSV_EXT.test(usedPath)) {
      const isTsv = TSV_EXT.test(usedPath);
      fvCur.isCsv = true;
      fvCur.csvDelimiter = isTsv ? "\t" : ",";
      fvCur.viewMode = opts.restoreCsvMode === "raw" ? "raw" : "table";
      fvCur.csvPage = opts.restoringFileNav ? Math.max(0, Number(opts.restoreCsvPage) || 0) : 0;
      fvCur.csvParsed = null;
      syncFileBar("fv", { langLabel: isTsv ? "TSV" : "CSV", modeSeg: true, activeMode: fvCur.viewMode, copyable: true, copyTitle: tx("file.copyFullRaw", "复制完整原文"), downloadable: canDl, wideHref: wHref });
      renderDelimitedStage("fv", fvCur, body, cut);
      applyFileScroll(body, seq, opts);
      if (view === "calico") syncActiveFileMarks($("#super-thread"), f.path || usedPath);
      return;
    }
    if (MD_EXT.test(usedPath)) {
      syncFileBar("fv", { langLabel: "Markdown", copyable: true, copyTitle: tx("file.copyMd", "复制 Markdown 源码"), downloadable: canDl, wideHref: wHref });
      if (!opts.restoringFileNav && !opts.anchor) { body.scrollTop = 0; body.scrollLeft = 0; }
      body.innerHTML = `<div class="msg assistant fv-md" id="fv-code-src">${md(text, { basePath: f.path || usedPath })}</div>${cut}`;
      hydrateRichContent(body);
      applyFileScroll(body, seq, { ...opts, preResetScroll: !opts.restoringFileNav && !opts.anchor });
      if (view === "calico") syncActiveFileMarks($("#super-thread"), f.path || usedPath);
      return;
    }
    if (!opts.restoringFileNav && !opts.anchor) { body.scrollTop = 0; body.scrollLeft = 0; }
    const lang = renderCodeBody(body, usedPath, text, cut, "fv-code-src", false);
    syncFileBar("fv", { langLabel: lang ? lang.label : "", copyable: true, copyTitle: tx("file.copyAll", "复制全文"), downloadable: canDl, wideHref: wHref });
    applyFileScroll(body, seq, { ...opts, preResetScroll: !opts.restoringFileNav && !opts.anchor });
    if (view === "calico") syncActiveFileMarks($("#super-thread"), f.path || usedPath);
  }
  async function openWideFile(rawQuery, restore = null) {
    const q = new URLSearchParams(String(rawQuery || "").replace(/^\?/, ""));
    const path = (q.get("path") || "").trim();
    const machineHint = (q.get("machine") || "").trim();
    const exact = q.get("exact") === "1", relQS = exact ? EXACT_QS : "";
    const body = $("#rv-body"), sc = $("#rv-scroller"), seq = ++wideSeq;
    rvCur = null;
    body.classList.remove("is-code", "is-html", "is-csv");
    syncFileBar("rv", {});
    if (!path) {
      $("#rv-name").textContent = tx("file.readerTitle", "文件阅读");
      $("#rv-path").textContent = "";
      document.title = tx("file.readerDocTitle", "文件阅读 · Calico");
      body.innerHTML = `<p class="fv-note muted">${esc(tx("file.missingPath", "缺少文件路径参数。"))}</p>`;
      return;
    }
    const candidates = buildFileOpenCandidates(path);
    const primaryPath = candidates[0] || path;
    const name = primaryPath.split("/").pop() || primaryPath;
    $("#rv-name").textContent = name;
    $("#rv-path").textContent = (machineHint ? machineName(machineHint) + " · " : "") + primaryPath;
    document.title = `${name} · Calico`;
    if (!candidates.length) {
      body.innerHTML = renderFileErrorHtml(tx("file.invalidPath", "无效或越界的文件路径，无法打开。"), path, { isWide: true });
      return;
    }
    body.innerHTML = `<p class="fv-note muted">${esc(tx("common.reading", "读取中…"))}</p>`;
    const tries = exact ? [machineHint] : fileTries(machineHint || null);
    if (VIDEO_EXT.test(primaryPath)) {
      let hit = null;
      try {
        hit = await probeVideoFileCandidates(candidates, tries, relQS);
      } catch (e) { body.innerHTML = renderFileErrorHtml(e.message, primaryPath, { isWide: true }); return; }
      if (seq !== wideSeq || view !== "file") return;
      if (!hit) { body.innerHTML = renderFileErrorHtml(tries.length > 1 ? tx("file.notFoundMany", "在各台电脑上都没找到这个文件。") : tx("file.notFoundOne", "在这台电脑上都没找到这个文件。"), primaryPath, { isWide: true }); return; }
      const vf = hit.file, usedPath = vf.resolvedPath || hit.reqPath;
      const where = (state.machines || []).length > 1 || vf.machine ? machineName(vf.machine) + " · " : "";
      $("#rv-path").textContent = where + vf.path + (vf.size ? " · " + fmtSize(vf.size) : "");
      const vExt = (cleanAttachName(usedPath).split(".").pop() || "mp4").toUpperCase();
      rvCur = { reqPath: usedPath, path: vf.path, machine: vf.machine || "", kind: "video", size: vf.size, rawText: "", truncated: false, exact };
      syncFileBar("rv", { langLabel: vExt, downloadable: vf.downloadable });
      if (vf.tooBig) {
        body.innerHTML = `<p class="fv-note">${esc(videoLimitNote(vf.downloadable))}</p>`;
        return;
      }
      body.innerHTML = `<div class="rv-video"><video class="att-video-el" controls playsinline webkit-playsinline preload="metadata" width="640" height="360" aria-label="${esc(tx("file.videoAria", "视频 {name}", { name: cleanAttachName(usedPath) }))}"></video></div>`;
      const vid = body.querySelector("video");
      if (vid) {
        syncElVH(vid);
        const showErr = () => {
          if (seq !== wideSeq || view !== "file") return;
          body.innerHTML = `<p class="fv-note">${esc(tx("file.videoCantPlay", "这段视频暂时无法在浏览器直接播放（可点右上角下载原件）。"))}</p>`;
        };
        vid.addEventListener("error", showErr, { once: true });
        bindVideoSource(vid, usedPath, vf.machine || "", showErr, exact);
      }
      if (restore) restoreSimpleScroll(sc, restore); else sc.scrollTop = 0;
      return;
    }
    if (HTML_EXT.test(primaryPath)) {
      let hit = null;
      try {
        hit = await fetchHtmlFileCandidates(candidates, tries, relQS);
      } catch (e) { body.innerHTML = renderFileErrorHtml(e.message, primaryPath, { isWide: true }); return; }
      if (seq !== wideSeq || view !== "file") return;
      if (!hit) { body.innerHTML = renderFileErrorHtml(tries.length > 1 ? tx("file.notFoundMany", "在各台电脑上都没找到这个文件。") : tx("file.notFoundOne", "在这台电脑上都没找到这个文件。"), primaryPath, { isWide: true }); return; }
      const hf = hit.file, usedPath = hit.reqPath;
      const where = (state.machines || []).length > 1 || hf.machine ? machineName(hf.machine) + " · " : "";
      $("#rv-path").textContent = where + hf.path + " · " + fmtSize(hf.size);
      const canDl = hf.size <= FILE_DL_MAX;
      rvCur = { reqPath: usedPath, path: hf.path, machine: hf.machine || "", kind: "html", size: hf.size, rawText: hf.htmlText, truncated: false, exact };
      syncFileBar("rv", { langLabel: "HTML", isHtml: true, copyable: true, copyTitle: tx("file.copyHtml", "复制 HTML 源码"), downloadable: canDl });
      body.classList.add("is-html");
      body.innerHTML = `<iframe class="fv-html-sandbox" style="min-height:calc(var(--vh) - 120px);border:1px solid var(--line);border-radius:12px;" sandbox="${HTML_SANDBOX_ATTR}" referrerpolicy="no-referrer" title="${esc(name)}"></iframe>`;
      const frame = body.querySelector("iframe");
      if (frame) {
        syncElVH(frame);
        const t = currentVisualTheme();
        if (frame.style) frame.style.colorScheme = t;
        frame.srcdoc = buildSandboxedCardSrcdoc(hf.htmlText, { frameId: "", token: "", isFragment: false, isDark: t === "dark", measure: false });
      }
      return;
    }
    let hit = null;
    try {
      hit = await findFileCandidates(candidates, tries, relQS);
    } catch (e) { body.innerHTML = renderFileErrorHtml(e.message, primaryPath, { isWide: true }); return; }
    if (seq !== wideSeq || view !== "file") return;
    if (!hit) { body.innerHTML = renderFileErrorHtml(tries.length > 1 ? tx("file.notFoundMany", "在各台电脑上都没找到这个文件。") : tx("file.notFoundOne", "在这台电脑上都没找到这个文件。"), primaryPath, { isWide: true }); return; }
    const f = hit.file, usedPath = hit.reqPath;
    const where = (state.machines || []).length > 1 || f.machine ? machineName(f.machine) + " · " : "";
    $("#rv-path").textContent = where + f.path + " · " + fmtSize(f.size);
    if (wideFileUrl) URL.revokeObjectURL(wideFileUrl), wideFileUrl = "";
    const canDl = f.size <= FILE_DL_MAX;
    rvCur = { reqPath: usedPath, path: f.path, machine: f.machine || "", kind: f.kind, size: f.size, blob: f.blob, rawText: "", truncated: false, exact };
    if (f.kind === "image") {
      syncFileBar("rv", { downloadable: canDl });
      const ext = usedPath.split(".").pop().toLowerCase();
      wideFileUrl = URL.createObjectURL(new Blob([f.blob], { type: IMG_TYPE[ext] || "image/" + ext }));
      body.innerHTML = `<div class="rv-img"><img src="${wideFileUrl}" alt="${esc(name)}" data-wide-img="${esc(usedPath)}"></div>`;
      if (restore) restoreSimpleScroll(sc, restore); else sc.scrollTop = 0;
      return;
    }
    if (f.kind !== "text") {
      syncFileBar("rv", { downloadable: canDl });
      body.innerHTML = `<p class="fv-note">${esc(tx("file.notText", "这个文件不是文本{tooBig}，没法在这里预览{canDl}。", { tooBig: f.size > 20 << 20 ? tx("file.tooBigClause", "，也太大了") : "", canDl: canDl ? tx("file.canDlClause", "（可点右上角下载原件）") : "" }))}</p>`;
      return;
    }
    const text = await f.blob.text();
    if (seq !== wideSeq || view !== "file") return;
    const truncated = f.size > f.blob.size;
    rvCur.rawText = text;
    rvCur.truncated = truncated;
    const cut = truncated ? `<p class="fv-note muted">${esc(tx("file.truncatedView", "文件有 {size}，这里只显示前 1 MB（点右上角下载可获取完整原件）。", { size: fmtSize(f.size) }))}</p>` : "";
    rvCur.cutHtml = cut;
    if (CSV_EXT.test(usedPath)) {
      const isTsv = TSV_EXT.test(usedPath);
      rvCur.isCsv = true;
      rvCur.csvDelimiter = isTsv ? "\t" : ",";
      rvCur.viewMode = "table";
      rvCur.csvPage = 0;
      rvCur.csvParsed = null;
      syncFileBar("rv", { langLabel: isTsv ? "TSV" : "CSV", modeSeg: true, activeMode: "table", copyable: true, copyTitle: tx("file.copyFullRaw", "复制完整原文"), downloadable: canDl });
      renderDelimitedStage("rv", rvCur, body, cut);
    } else if (MD_EXT.test(usedPath)) {
      syncFileBar("rv", { langLabel: "Markdown", copyable: true, copyTitle: tx("file.copyMd", "复制 Markdown 源码"), downloadable: canDl });
      body.innerHTML = `<article class="msg assistant rv-md" id="rv-code-src">${md(text, { basePath: f.path || usedPath })}</article>${cut}`;
      hydrateRichContent(body);
    } else {
      const lang = renderCodeBody(body, usedPath, text, cut, "rv-code-src", true);
      syncFileBar("rv", { langLabel: lang ? lang.label : "", copyable: true, copyTitle: tx("file.copyAll", "复制全文"), downloadable: canDl });
    }
    if (restore) restoreSimpleScroll(sc, restore);
    else { markProgrammaticScroll(); sc.scrollTop = sc.scrollLeft = 0; }
  }
  $("#fv-dl")?.addEventListener("click", () => downloadCurFile(fvCur));
  $("#rv-dl")?.addEventListener("click", () => downloadCurFile(rvCur));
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
  $("#fv-wide")?.addEventListener("click", (ev) => {
    if (ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey || ev.button !== 0) return;
    const btn = ev.currentTarget;
    const href = btn?.getAttribute?.("href") || "";
    if (!href) return;
    const isHtml = fvCur ? fvCur.kind === "html" : /(?:[?&])as=html(?:&|$)/.test(href);
    const curMachine = fvCur?.machine || "";
    const isRemoteHub = !!hubOf(curMachine);
    const standalone = isStandaloneMode();
    ev.preventDefault();
    if (isHtml) {
      if ((standalone || isRemoteHub) && typeof fvCur?.rawText === "string") {
        const opened = openSandboxedHtmlWindow(baseFileName(fvCur.path || fvCur.reqPath), fvCur.rawText);
        if (!opened) {
          if (fvCur.reqPath) {
            closeFilePane({ immediate: true });
            location.hash = wideFileHash(fvCur.reqPath, curMachine, fvCur.exact);
          } else {
            toast(tx("common.popupBlocked", "浏览器拦截了新标签页，请允许弹出窗口"), "attn");
          }
        }
        return;
      }
      if (isRemoteHub && fvCur?.reqPath) {
        const win = window.open("", "_blank");
        if (win) { try { win.opener = null; } catch {} }
        openSandboxedHtmlRemote(fvCur.reqPath, win);
        return;
      }
      const win = window.open(href, "_blank");
      if (win) {
        try { win.opener = null; } catch {}
        return;
      }
      if (typeof fvCur?.rawText === "string" && fvCur.reqPath) {
        closeFilePane({ immediate: true });
        location.hash = wideFileHash(fvCur.reqPath, curMachine, fvCur.exact);
      } else {
        toast(tx("common.popupBlocked", "浏览器拦截了新标签页，请允许弹出窗口"), "attn");
      }
      return;
    }
    if (standalone && href.startsWith("#/")) {
      closeFilePane({ immediate: true });
      location.hash = href;
      return;
    }
    const win = window.open(href, "_blank");
    if (win) {
      try { win.opener = null; } catch {}
      return;
    }
    if (href.startsWith("#/")) {
      closeFilePane({ immediate: true });
      location.hash = href;
    } else {
      toast(tx("common.popupBlocked", "浏览器拦截了新标签页，请允许弹出窗口"), "attn");
    }
  });
  function bindDelimitedControls(prefix, getCur, bodySel) {
    $("#" + prefix + "-mode-seg")?.addEventListener("click", (ev) => {
      const btn = ev.target.closest("button");
      const cur = getCur();
      if (!btn || !cur?.isCsv) return;
      const mode = btn.dataset[prefix + "Mode"] === "raw" ? "raw" : "table";
      if (cur.viewMode === mode) return;
      cur.viewMode = mode;
      const body = $(bodySel);
      const isTsv = cur.csvDelimiter === "\t";
      syncFileBar(prefix, {
        langLabel: isTsv ? "TSV" : "CSV",
        modeSeg: true,
        activeMode: mode,
        copyable: true,
        copyTitle: tx("file.copyFullRaw", "复制完整原文"),
        downloadable: cur.size <= FILE_DL_MAX,
        wideHref: prefix === "fv" ? wideFileHash(cur.reqPath, cur.machine || "", cur.exact) : "",
      });
      if (body) renderDelimitedStage(prefix, cur, body, cur.cutHtml || "");
    });
    $(bodySel)?.addEventListener("click", (ev) => {
      const pbtn = ev.target.closest("[data-csv-page]");
      const cur = getCur();
      if (!pbtn || !cur?.isCsv || cur.viewMode !== "table") return;
      const nextPage = parseInt(pbtn.dataset.csvPage, 10);
      if (Number.isNaN(nextPage) || nextPage < 0) return;
      cur.csvPage = nextPage;
      const body = $(bodySel);
      if (body) renderDelimitedStage(prefix, cur, body, cur.cutHtml || "");
    });
  }
  bindDelimitedControls("fv", () => fvCur, "#fv-body");
  bindDelimitedControls("rv", () => rvCur, "#rv-body");
  $("#rv-home")?.addEventListener("click", (ev) => {
    if (ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) return;
    if (navCur > 0) {
      ev.preventDefault();
      goBack();
    }
  });
  $("#rv-body")?.addEventListener("click", (ev) => {
    const backBtn = ev.target.closest?.("[data-rv-nav-back]");
    if (!backBtn) return;
    ev.preventDefault();
    if (navCur > 0) goBack();
  });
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
    const aspects = items.map((it) => galleryItemAspect(it?.path || it?.url || ""));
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
    for (const u of updates) applyJustifiedRowsToDom(u.gal, u.info, u.aspects, u.rows, u.sig, u.w);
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
    const lbOpenSrc = (lightbox?.open && lbImg?.getAttribute?.("src")) || "";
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
      const f = await findFile(p, fileTries(), "", { thumbW: thumbRequestWidth() });
      if (!f || f.kind !== "image") throw 0;
      const mime = (f.isThumb && f.thumbMime) ? f.thumbMime : imgMime(p);
      const u = URL.createObjectURL(new Blob([f.blob], { type: mime }));
      if (f.origW > 0 && f.origH > 0 && !thumbDims.has(p)) {
        thumbDims.set(p, { w: f.origW, h: f.origH });
      }
      thumbs.delete(p);
      thumbs.set(p, u);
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
    } catch {
      thumbs.delete(p);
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
          if (btn.classList?.contains("file-gal-tile")) degradeFileGalleryTile(btn);
          else btn.classList?.add("broken");
        }
      });
      if (calicoInitialAnchor) applyInitialAnchor();
    }
  }
  // Under each Calico message, on hover (and persistently when clapped): clap (monochrome fine-line thumbs-up SVG, zero emoji), copy, quote, focus-thread (when no inline capsule), pin, and when it was said.
  const ICON_CLAP = `<svg class="clap-ico" viewBox="0 0 24 24" aria-hidden="true"><path class="clap-body" d="M15 5.88 14 10h5.83a2 2 0 0 1 1.92 2.56l-2.33 8A2 2 0 0 1 17.5 22H4a2 2 0 0 1-2-2v-8a2 2 0 0 1 2-2h2.76a2 2 0 0 0 1.79-1.11L12 2a3.13 3.13 0 0 1 3 3.88Z"/><path class="clap-seam" d="M7 10v12"/></svg>`;
  const ICON_COPY = `<svg class="ic-copy" viewBox="0 0 24 24" aria-hidden="true"><rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/></svg>`;
  const ICON_COPY_OK = `<svg class="ic-ok" viewBox="0 0 24 24" aria-hidden="true"><path d="M20 6 9 17l-5-5"/></svg>`;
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
  const shareActBtn = (id) => `<button type="button" class="share-btn" data-share="${esc(id)}" title="${esc(tx("share.btnTitle", "生成分享图"))}" aria-label="${esc(tx("share.btnTitle", "生成分享图"))}">${ICON_SHARE}</button>`;
  const focusActBtn = (id, rootId) => rootId ? `<button type="button" class="focus-btn" data-open-thread="${esc(rootId)}" data-focus-msg="${esc(id)}" aria-expanded="false" title="${esc(tx("calico.focusThread", "话题专注"))}" aria-label="${esc(tx("calico.focusThread", "话题专注"))}">${ICON_TOPIC}</button>` : "";
  const ICON_CITE_INSERT = `<svg class="ic-cite" viewBox="0 0 24 24" aria-hidden="true"><path d="M5 9h14.5M4.5 15H19M10.5 4.5 8 19.5M16 4.5 13.5 19.5"/></svg>`;
  const citeActBtn = (id) => {
    if (!id || !/^e\d+$/.test(String(id))) return "";
    const lbl = esc(tx("calico.citeInsert", "插入 # 引用"));
    return `<button type="button" class="cite-act-btn" data-cite="${esc(id)}" title="${lbl}" aria-label="${lbl}">${ICON_CITE_INSERT}</button>`;
  };
  // A deleted message may still be in an earlier page, a quoted reply or a
  // pending touch-scroll batch. Never spill it back into the new live window.
  // Non-deletion chat_revision bumps (e.g. topic rename / merge) keep the open
  // thread drawer alive and re-anchor to the surviving root_id when merged.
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
    const rawHint = typeof pendingTopicRenameAnchor !== "undefined" ? pendingTopicRenameAnchor : null;
    const renameHint = rawHint && (Date.now() - (rawHint.at || 0) < 15000) ? rawHint : null;
    if (rawHint && !renameHint && typeof pendingTopicRenameAnchor !== "undefined") {
      pendingTopicRenameAnchor = null;
    }
    if (activeThreadRoot) {
      if (hasDeletes) {
        if (!contiguous || gone.has(activeThreadRoot)) closeThreadDrawer({ dismissAll: true });
      } else {
        const groups = [...(Array.isArray(s.topics) ? s.topics : []), ...(Array.isArray(s.threads) ? s.threads : [])];
        const normKey = (v) => (typeof normalizeTopicKey === "function" ? normalizeTopicKey(v) : String(v || "").trim().toLowerCase());
        const curAnchor = typeof activeThreadAnchor !== "undefined" ? activeThreadAnchor : "";
        const hintMatchesActive = !!(renameHint && (
          !renameHint.oldRootId ||
          renameHint.oldRootId === activeThreadRoot ||
          renameHint.oldRootId === curAnchor ||
          (renameHint.newRootId && renameHint.newRootId === activeThreadRoot)
        ));
        const activeRenameHint = hintMatchesActive ? renameHint : null;
        const hintRoot = activeRenameHint?.newRootId || "";
        const hintTopicKey = activeRenameHint?.to ? normKey(activeRenameHint.to) : "";
        let nextRoot = "";
        if (hintRoot) {
          const hit = groups.find((g) => g && g.root_id === hintRoot);
          if (hit?.root_id) nextRoot = hit.root_id;
        }
        if (!nextRoot && hintTopicKey) {
          const hit = groups.find((g) => g && normKey(g.topic || "") === hintTopicKey);
          if (hit?.root_id) nextRoot = hit.root_id;
        }
        if (!nextRoot && activeThreadRoot) {
          const hit = groups.find((g) => g && (g.root_id === activeThreadRoot || (Array.isArray(g.entry_ids) && g.entry_ids.includes(activeThreadRoot))));
          if (hit?.root_id) nextRoot = hit.root_id;
        }
        if (!nextRoot && curAnchor) {
          const hit = groups.find((g) => g && (g.root_id === curAnchor || (Array.isArray(g.entry_ids) && g.entry_ids.includes(curAnchor))));
          if (hit?.root_id) nextRoot = hit.root_id;
        }
        if (!nextRoot && Array.isArray(s.entries) && s.entries.some((e) => e && e.id === activeThreadRoot)) {
          nextRoot = activeThreadRoot;
        }
        if (nextRoot) {
          if (activeRenameHint && typeof pendingTopicRenameAnchor !== "undefined") pendingTopicRenameAnchor = null;
          if (typeof reconcileThreadDrawerAfterTopicRevision === "function") {
            reconcileThreadDrawerAfterTopicRevision(nextRoot, "", s.chat_revision || 0);
          } else {
            activeThreadRoot = nextRoot;
          }
        } else if (activeRenameHint && (activeRenameHint.newRootId || activeRenameHint.to)) {
          const reloadTopic = activeRenameHint.to || "";
          const reloadRoot = activeRenameHint.newRootId || activeThreadRoot;
          if (typeof pendingTopicRenameAnchor !== "undefined") pendingTopicRenameAnchor = null;
          if (typeof reconcileThreadDrawerAfterTopicRevision === "function") {
            reconcileThreadDrawerAfterTopicRevision(reloadRoot, reloadTopic, s.chat_revision || 0);
          } else {
            activeThreadRoot = reloadRoot;
          }
        } else {
          closeThreadDrawer({ dismissAll: true });
        }
      }
    } else if (rawHint && typeof pendingTopicRenameAnchor !== "undefined") {
      pendingTopicRenameAnchor = null;
    }
    closeSuperSearchFn?.(false);
    hideSearchPanel();
    searchQuery = "";
    searchHits = [];
    searchFlat = [];
    $("#super-search-list")?.replaceChildren();
  }
  function deleteChatBtn(e) {
    if (!/^e\d+$/.test(e.id) || (e.thread && e.thread !== "chat:main")) return "";
    const title = esc(tx("calico.deleteMessage", "删除此消息"));
    return `<button type="button" class="delete-chat-btn" data-delete-chat="${esc(e.id)}" title="${title}" aria-label="${title}" aria-haspopup="dialog"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 7h16M9 7V4h6v3M6 7l1 13h10l1-13M10 10v7m4-7v7"/></svg></button>`;
  }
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
    if (activeThreadRoot) renderThreadDrawer();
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
      ${commentActBtn(e.id, cmt)}
      ${citeActBtn(e.id)}
      ${shareActBtn(e.id)}
      ${focusActBtn(e.id, focusRoot)}
      ${pinActBtn(e.id, pinned)}
      ${deleteChatBtn(e)}
      ${actTimeHtml(at)}</div>` : "";
  // Under your own message, at its right edge: when you said it, focus-thread, cite, copy, and pin.
  const mineActs = (e, at, pinned = false, focusRoot = "") => e.id ? `<div class="msg-acts">${actTimeHtml(at)}
      ${focusActBtn(e.id, focusRoot)}
      ${citeActBtn(e.id)}
      ${copyActBtnHtml(`data-copy="${esc(e.id)}"`)}
      ${pinActBtn(e.id, pinned)}
      ${deleteChatBtn(e)}</div>` : "";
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
          reportCopy(button, false, "", tx("file.copyTooLarge", "文件超过 20 MB，请点下载按钮获取完整原件"));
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
        const ok = await copyText(e.re.text);
        if (ok) flashCopyButtonOk(b, 1500);
        toast(ok ? tx("common.copied", "已复制") : tx("common.copyFailed", "复制失败"), ok ? "ok" : "attn");
        return;
      }
      const ok = await copyText(e.text);
      if (ok) flashCopyButtonOk(b, 1500);
      toast(ok ? tx("common.copied", "已复制") : tx("common.copyFailed", "复制失败"), ok ? "ok" : "attn");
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
  function refreshGroundingVerifyUi(inDrawer = false) {
    if (typeof renderSuper === "function") renderSuper();
    if (typeof renderThreadDrawer === "function" && activeThreadRoot) renderThreadDrawer();
    if (inDrawer) {
      const tb = $("#td-body");
      if (tb) requestAnimationFrame(() => { tb.scrollTop = tb.scrollHeight; });
    }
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
    const inDrawer = !!triggerEl.closest?.("#thread-drawer");
    const promptText = tx("grounding.verifyPrompt", "请调工具核对一下上面这条回复里的关键信息，与实况一致就确认，有出入再说明");
    const entryTopic = resolveEntryTopicForVerify(entry);
    const reObj = { entry: entry.id, who: "Calico", text: entry.text || "" };
    const mainSc = view === "calico" ? viewScroller("calico") : null;
    const commitRead = (!anchorWin && isCalicoNearBottom(mainSc)) || computeUnreadInfo().count === 0;
    groundingVerifyState.set(entryId, "sending");
    if (typeof syncGroundingVerifyButtons === "function") syncGroundingVerifyButtons(entryId, entry, triggerEl);
    if (typeof renderThreadDrawer === "function" && activeThreadRoot) renderThreadDrawer();
    try {
      await sendSuper(promptText, reObj, false, undefined, {
        replyTo: entry.id,
        topic: entryTopic,
        scrollBottom: !inDrawer,
        commitRead,
      });
      groundingVerifyState.set(entryId, "sent");
      if (typeof syncGroundingVerifyButtons === "function") syncGroundingVerifyButtons(entryId, entry, triggerEl);
      refreshGroundingVerifyUi(inDrawer);
    } catch (err) {
      groundingVerifyState.delete(entryId);
      if (typeof syncGroundingVerifyButtons === "function") syncGroundingVerifyButtons(entryId, entry, triggerEl);
      refreshGroundingVerifyUi(false);
      toast(err?.message || tx("grounding.verifyFailed", "核查请求发送失败"), "attn");
    }
  }
  // A reply's quote: open the reply-thread drawer when part of a chain (or locate in main chat when already open / standalone).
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
      const mainRow = openTh.closest?.("#super-thread .say, #super-thread .mine");
      const mainAnchorId = mainRow
        ? (mainRow.querySelector?.(".msg[data-id]")?.dataset?.id || openTh.dataset.focusMsg || "")
        : "";
      openThreadDrawer(
        openTh.dataset.openThread,
        openTh.dataset.focusMsg || "",
        openTh.dataset.focusMsg || "",
        mainAnchorId ? { mainAnchorId } : undefined,
      );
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
      jumpToEntry(a.dataset.goto, Object.keys(opts).length ? opts : undefined);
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
      const scrollRoot = target.closest?.(".viewer, .scroller, #td-body, #fv-body, #rv-scroller, .wd-body") || null;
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
        const scrollRoot = card.closest?.(".scroller, #td-body, #fv-body, #rv-scroller, .wd-body") || null;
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
    const td = el?.closest?.(".td-node[data-entry-id]");
    if (td?.dataset?.entryId) return td.dataset.entryId;
    const fv = el?.closest?.("#fv-code-src, #rv-code-src");
    if (fv?.id) return fv.id;
    return "";
  }
  function getRichBlockKey(el, kind, selector) {
    if (!el) return "";
    if (el._richKey) return el._richKey;
    const host = el.closest?.(".msg[data-id], .td-node[data-entry-id], #fv-code-src, #rv-code-src");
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
    clearTimeout(block._foldAnimTimer);
    block._foldAnimTimer = 0;
    if (persist && expanded) {
      const reduced = typeof matchMedia === "function" && matchMedia("(prefers-reduced-motion: reduce)").matches;
      if (!reduced) {
        block.classList?.add("is-just-expanded");
        block._foldAnimTimer = setTimeout(() => {
          block._foldAnimTimer = 0;
          block.classList?.remove("is-just-expanded");
        }, 180);
      }
    } else {
      block.classList?.remove("is-just-expanded");
    }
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
        clearTimeout(block._foldAnimTimer);
        block._foldAnimTimer = 0;
        block.classList?.remove("is-height-fold", "is-collapsed", "is-just-expanded");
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
        withCalicoStreamScrollAnchor(block, () => {
          setCodeBlockExpanded(block, block.classList.contains("is-collapsed"), true);
        });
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
  const lightbox = $("#lightbox"), lbStage = $("#lb-stage"), lbImg = $("#lb-img"), lbSvg = $("#lb-svg");
  const lbName = $("#lb-name"), lbCount = $("#lb-count"), lbMeta = $("#lb-meta"), lbStatus = $("#lb-status");
  const lbZoomBtn = $("#lb-zoom"), lbZoomPct = $("#lb-zoom-pct"), lbOpenLink = $("#lb-open"), lbDlLink = $("#lb-dl");
  const lbPrevBtn = $("#lb-prev"), lbNextBtn = $("#lb-next"), lbCloseBtn = $("#lb-close");
  let lbItems = [], lbIdx = 0, lbShown = false, lbSeq = 0, lbTempUrl = "", lbCurMeta = null;
  let lbScale = 1, lbX = 0, lbY = 0, lbSavedScroll = null;
  const lbTabProtected = new Set();

  const supportsTopLayerExit = () => !!(window.CSS?.supports?.("overlay", "auto") && canTransitionDisplay());

  function releaseLbTempUrl() {
    if (!lbTempUrl) return;
    const u = lbTempUrl;
    lbTempUrl = "";
    // Never revoke an ObjectURL currently shared with the `thumbs` cache.
    for (const v of thumbs.values()) if (v === u) return;
    if (lbTabProtected.has(u)) {
      setTimeout(() => { lbTabProtected.delete(u); URL.revokeObjectURL(u); }, 60000);
    } else {
      URL.revokeObjectURL(u);
    }
  }
  const cleanImgName = (raw, fallback = tx("lb.image", "图片")) => {
    const s = String(raw || "").split(/[?#]/)[0].replace(/\/+$/, "");
    const n = s.split("/").pop() || "";
    try { return decodeURIComponent(n) || fallback; } catch { return n || fallback; }
  };
  function updateLbMeta() {
    if (!lbMeta) return;
    const parts = [];
    if (lbCurMeta) {
      const multi = (state.machines || []).length > 1;
      if (multi || lbCurMeta.machine) parts.push(machineName(lbCurMeta.machine));
      if (lbCurMeta.isSvg) parts.push("SVG");
      else if (lbCurMeta.width > 0 && lbCurMeta.height > 0) parts.push(`${lbCurMeta.width} × ${lbCurMeta.height}`);
      if (lbCurMeta.size > 0) parts.push(fmtSize(lbCurMeta.size));
    }
    lbMeta.textContent = parts.join(" · ");
  }
  // openable: whether url may open as a page of its own (a new tab), not only download.
  function setLbReady(ready, url = "", dlName = "", openable = true) {
    if (lbZoomBtn) {
      if (!ready && document.activeElement === lbZoomBtn) lbCloseBtn?.focus({ preventScroll: true });
      lbZoomBtn.disabled = !ready;
    }
    for (const a of [lbOpenLink, lbDlLink]) {
      if (!a) continue;
      if (ready && url && (openable || a !== lbOpenLink)) {
        a.href = url;
        a.removeAttribute("aria-disabled");
        a.tabIndex = 0;
      } else {
        a.href = "#";
        a.setAttribute("aria-disabled", "true");
        a.tabIndex = -1;
      }
    }
    if (lbDlLink) {
      if (ready && dlName) lbDlLink.setAttribute("download", dlName);
      else lbDlLink.removeAttribute("download");
    }
  }
  const lbActiveMedia = () => (lbSvg && !lbSvg.hidden ? lbSvg : lbImg);
  const lbHasMedia = () => !lbImg.hidden || !!(lbSvg && !lbSvg.hidden);
  function clampLbPan() {
    if (lbScale <= 1.005) { lbScale = 1; lbX = 0; lbY = 0; return; }
    const st = lbStage.getBoundingClientRect();
    const media = lbActiveMedia();
    const bw = media?.offsetWidth || 0, bh = media?.offsetHeight || 0;
    const maxX = Math.max(0, (bw * lbScale - st.width) / 2 + 24);
    const maxY = Math.max(0, (bh * lbScale - st.height) / 2 + 24);
    lbX = Math.min(maxX, Math.max(-maxX, lbX));
    lbY = Math.min(maxY, Math.max(-maxY, lbY));
  }
  function applyLbTransform(immediate = false) {
    clampLbPan();
    const zoomed = lbScale > 1.005;
    lightbox.classList.toggle("is-zoomed", zoomed);
    if (immediate) lightbox.classList.add("no-anim");
    const tf = zoomed ? `translate3d(${lbX.toFixed(1)}px, ${lbY.toFixed(1)}px, 0) scale(${lbScale.toFixed(3)})` : "";
    if (lbImg) lbImg.style.transform = lbImg.hidden ? "" : tf;
    if (lbSvg) lbSvg.style.transform = lbSvg.hidden ? "" : tf;
    if (immediate) requestAnimationFrame(() => lightbox.classList.remove("no-anim"));
    if (lbZoomBtn) {
      lbZoomBtn.classList.toggle("zoomed", zoomed);
      lbZoomBtn.setAttribute("aria-pressed", String(zoomed));
      const label = zoomed ? tx("lb.zoomOut", "缩回适屏 (1x)") : tx("lb.zoomIn", "放大查看细节");
      lbZoomBtn.title = label;
      lbZoomBtn.setAttribute("aria-label", label);
    }
    if (lbZoomPct) {
      lbZoomPct.textContent = !zoomed ? "1x" : (Math.abs(lbScale - Math.round(lbScale)) < 0.06 ? `${Math.round(lbScale)}x` : `${lbScale.toFixed(1)}x`);
    }
  }
  function targetLbZoomScale() {
    if (lbSvg && !lbSvg.hidden) return 2;
    const bw = lbImg.offsetWidth || 0, nw = lbImg.naturalWidth || 0;
    if (bw > 0 && nw > 0 && !lbImg.classList.contains("is-svg")) {
      const ratio = nw / bw;
      if (narrow()) return Math.max(2, Math.min(ratio > 1.2 ? ratio : 2.4, 3));
      return ratio >= 1.35 ? Math.min(ratio, 4) : 2;
    }
    return 2;
  }
  function zoomLbTo(nextScale, clientX, clientY, immediate = false) {
    const clamped = Math.min(6, Math.max(1, nextScale));
    if (clamped <= 1.005) {
      lbScale = 1; lbX = 0; lbY = 0;
      applyLbTransform(immediate);
      return;
    }
    if (typeof clientX === "number" && typeof clientY === "number") {
      const r = lbStage.getBoundingClientRect();
      const ox = clientX - (r.left + r.width / 2);
      const oy = clientY - (r.top + r.height / 2);
      const factor = clamped / lbScale;
      lbX = ox - (ox - lbX) * factor;
      lbY = oy - (oy - lbY) * factor;
    }
    lbScale = clamped;
    applyLbTransform(immediate);
  }
  function toggleLbZoom(clientX, clientY) {
    if (!lbHasMedia() || lbZoomBtn?.disabled) return;
    if (lbScale > 1.005) zoomLbTo(1);
    else zoomLbTo(targetLbZoomScale(), clientX, clientY);
  }
  const STREAM_GALLERY_ROOT_SEL = "#super-thread, #td-list, #wd-thread, #thread, #x-thread";
  const GALLERY_MEDIA_SEL = ".thumb[data-img], .md-img-btn[data-img-url], .gal-hidden-item, a.fpath[data-path], img";
  const galleryItemKey = (it) => (it?.path ? "p:" + it.path : (it?.url ? "u:" + it.url : ""));
  const isSameOrDescendant = (ancestor, node) => {
    if (!ancestor || !node) return false;
    if (ancestor === node) return true;
    if (typeof ancestor.contains === "function") return ancestor.contains(node);
    let cur = node.parentElement || node.parentNode;
    while (cur) {
      if (cur === ancestor) return true;
      cur = cur.parentElement || cur.parentNode;
    }
    return false;
  };
  function extractGalleryMediaEl(el) {
    if (!el || el.closest?.(".file-gallery[hidden], .md-gallery[hidden]")) return null;
    if ((el.classList?.contains("thumb") || el.classList?.contains("gal-hidden-item")) && el.dataset?.img) {
      return { item: { path: el.dataset.img, alt: el.dataset.imgAlt || "" }, key: "p:" + el.dataset.img, isLink: false };
    }
    if ((el.classList?.contains("md-img-btn") || el.classList?.contains("gal-hidden-item")) && el.dataset?.imgUrl) {
      return { item: { url: el.dataset.imgUrl, alt: el.dataset.imgAlt || "" }, key: "u:" + el.dataset.imgUrl, isLink: false };
    }
    if (el.matches?.("a.fpath[data-path]")) {
      const p = el.dataset?.path || "";
      if (IMG_EXT.test(p)) return { item: { path: p, alt: "" }, key: "p:" + p, isLink: true };
      return null;
    }
    if (el.tagName === "IMG" && !el.closest?.(".thumb, .md-img-btn, .avatar, .td-av, .hello, a[href], [data-draft-img]")) {
      const u = el.currentSrc || el.getAttribute?.("src") || "";
      if (u) return { item: { url: u, alt: el.getAttribute?.("alt") || "" }, key: "u:" + u, isLink: false };
    }
    return null;
  }
  function collectScopeMediaInto(scope, items, triggerEl, state) {
    if (!scope) return;
    const nodes = [];
    if (scope.matches?.(GALLERY_MEDIA_SEL)) nodes.push(scope);
    for (const n of scope.querySelectorAll?.(GALLERY_MEDIA_SEL) || []) nodes.push(n);
    if (!nodes.length) return;
    const raw = [];
    const visualKeys = new Set();
    for (const el of nodes) {
      const parsed = extractGalleryMediaEl(el);
      if (!parsed || !parsed.key) continue;
      raw.push({ el, ...parsed });
      if (!parsed.isLink) visualKeys.add(parsed.key);
    }
    if (!raw.length) return;
    const seen = new Map();
    let deferredTriggerKey = "";
    for (const entry of raw) {
      const { el, item, key, isLink } = entry;
      const hitTrigger = isSameOrDescendant(el, triggerEl);
      if (isLink && visualKeys.has(key)) {
        if (hitTrigger && state.matchedIdx < 0) {
          if (seen.has(key)) state.matchedIdx = seen.get(key);
          else deferredTriggerKey = key;
        }
        continue;
      }
      if (seen.has(key)) {
        const existingIdx = seen.get(key);
        if (!items[existingIdx].alt && item.alt) items[existingIdx].alt = item.alt;
        if (hitTrigger && state.matchedIdx < 0) state.matchedIdx = existingIdx;
        continue;
      }
      const slotIdx = items.length;
      seen.set(key, slotIdx);
      items.push(item);
      if (state.matchedIdx < 0 && (hitTrigger || (deferredTriggerKey && deferredTriggerKey === key))) {
        state.matchedIdx = slotIdx;
      }
    }
  }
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
  function collectGallery(triggerEl, fallbackItem) {
    const npFilesList = triggerEl?.closest?.("#np-files-list");
    if (npFilesList) {
      const fp = triggerEl.dataset?.npFile || fallbackItem?.path || "";
      return collectNotebookImageGallery(fp, npFilesList);
    }
    const streamRoot = triggerEl?.closest?.(STREAM_GALLERY_ROOT_SEL);
    if (streamRoot) {
      const items = [];
      const state = { matchedIdx: -1 };
      for (const unit of streamRoot.children || []) {
        collectScopeMediaInto(unit, items, triggerEl, state);
      }
      let index = state.matchedIdx;
      if (index < 0 && fallbackItem) {
        const wantKey = galleryItemKey(fallbackItem);
        index = wantKey ? items.findIndex((it) => galleryItemKey(it) === wantKey) : -1;
        if (index < 0) {
          items.push(fallbackItem);
          index = items.length - 1;
        }
      }
      return { items, index: Math.max(0, index) };
    }
    const gal = triggerEl?.closest?.(".file-gallery, .md-gallery");
    if (gal) {
      const items = [];
      const state = { matchedIdx: -1 };
      const seen = new Map();
      for (const el of gal.querySelectorAll?.(".gal-tile, .gal-hidden-item") || []) {
        const item = el.dataset?.img
          ? { path: el.dataset.img, alt: el.dataset.imgAlt || "" }
          : (el.dataset?.imgUrl ? { url: el.dataset.imgUrl, alt: el.dataset.imgAlt || "" } : null);
        const key = galleryItemKey(item);
        if (!key) continue;
        const hitTrigger = isSameOrDescendant(el, triggerEl);
        if (seen.has(key)) {
          if (hitTrigger && state.matchedIdx < 0) state.matchedIdx = seen.get(key);
          continue;
        }
        const slotIdx = items.length;
        seen.set(key, slotIdx);
        items.push(item);
        if (hitTrigger && state.matchedIdx < 0) state.matchedIdx = slotIdx;
      }
      let index = state.matchedIdx;
      if (index < 0 && fallbackItem) {
        const wantKey = galleryItemKey(fallbackItem);
        index = wantKey ? items.findIndex((it) => galleryItemKey(it) === wantKey) : -1;
        if (index < 0) { items.push(fallbackItem); index = items.length - 1; }
      }
      return { items, index: Math.max(0, index) };
    }
    const scope = triggerEl?.closest?.(".rv-md") || triggerEl?.closest?.(".fv-md") || triggerEl?.closest?.(".mem-body") || triggerEl?.closest?.(".td-text") || triggerEl?.closest?.(".mine") || triggerEl?.closest?.(".mine-group") || triggerEl?.closest?.(".msg") || triggerEl?.closest?.(".thumbs");
    if (!scope) return { items: [fallbackItem], index: 0 };
    const items = [];
    const state = { matchedIdx: -1 };
    collectScopeMediaInto(scope, items, triggerEl, state);
    let index = state.matchedIdx;
    if (index < 0 && fallbackItem) {
      const wantKey = galleryItemKey(fallbackItem);
      index = wantKey ? items.findIndex((it) => galleryItemKey(it) === wantKey) : -1;
      if (index < 0) { items.push(fallbackItem); index = items.length - 1; }
    }
    return { items, index: Math.max(0, index) };
  }
  async function showLbSlide(idx) {
    if (!lbItems.length) return;
    if (!Number.isInteger(idx) || idx < 0 || idx >= lbItems.length) return;
    if (lbShown && idx === lbIdx) return;
    lbIdx = idx;
    lbShown = true;
    const item = lbItems[lbIdx], seq = ++lbSeq;
    releaseLbTempUrl();
    lbScale = 1; lbX = 0; lbY = 0;
    applyLbTransform(true);
    const multi = lbItems.length > 1;
    const atStart = lbIdx <= 0;
    const atEnd = lbIdx >= lbItems.length - 1;
    lbPrevBtn.hidden = !multi;
    lbNextBtn.hidden = !multi;
    lbPrevBtn.disabled = !multi || atStart;
    lbNextBtn.disabled = !multi || atEnd;
    lbCount.hidden = !multi;
    if (multi) lbCount.textContent = `${lbIdx + 1} / ${lbItems.length}`;

    const name = item.title || cleanImgName(item.path || item.url, item.alt || tx("lb.image", "图片"));
    lbName.textContent = item.title || (item.alt && !item.path ? item.alt : name);
    lbCurMeta = null;
    updateLbMeta();
    setLbReady(false);
    if (lbSvg) {
      lbSvg.hidden = true;
      lbSvg.innerHTML = "";
      lbSvg.style.transform = "";
    }

    // 0. Inline SVG diagram (e.g. Mermaid / safe SVG fullscreen inspection)
    const clearLbPreview = () => {
      lbImg.classList.remove("is-preview");
      lbImg.style.removeProperty("--lb-nat-w");
      lbImg.style.removeProperty("--lb-ar");
    };
    if ((item.svgNode || item.svgHtml) && lbSvg) {
      clearLbPreview();
      lbImg.hidden = true;
      lbImg.removeAttribute("src");
      lbStatus.hidden = true;
      lbSvg.classList.toggle("is-light-canvas", !!item.lightCanvas);
      if (item.svgNode && typeof document.importNode === "function") {
        lbSvg.replaceChildren(document.importNode(item.svgNode, true));
      } else {
        lbSvg.innerHTML = item.svgHtml;
      }
      const mountedSvg = lbSvg.querySelector?.("svg");
      if (mountedSvg) {
        const natW = parseFloat(mountedSvg.dataset?.rvNatW || "0");
        const minW = parseFloat(mountedSvg.dataset?.rvMinW || "0");
        const maxW = parseFloat(mountedSvg.dataset?.rvMaxW || "0");
        mountedSvg.removeAttribute("height");
        mountedSvg.removeAttribute("width");
        if (mountedSvg.style) {
          if (natW > 0) {
            const capW = Math.max(Math.ceil(maxW > 0 ? maxW : natW), Math.ceil(minW));
            mountedSvg.style.setProperty?.("--rv-vb-w", capW + "px");
            mountedSvg.style.setProperty?.("--rv-min-w", (minW > 0 ? Math.ceil(minW) : 0) + "px");
            mountedSvg.style.width = minW > 0 ? `clamp(${Math.ceil(minW)}px, 100%, ${capW}px)` : `min(100%, ${capW}px)`;
            mountedSvg.style.maxWidth = "none";
          } else {
            mountedSvg.style.width = "100%";
            mountedSvg.style.maxWidth = "100%";
          }
          mountedSvg.style.height = "auto";
        }
      }
      lbSvg.hidden = false;
      lbSvg.classList.toggle("is-scrollable", (lbSvg.scrollWidth || 0) - (lbSvg.clientWidth || 0) > 2);
      const svgRaw = item.svgHtml || (item.svgNode ? item.svgNode.outerHTML : "");
      lbCurMeta = { isSvg: true, width: 0, height: 0, size: svgRaw.length };
      updateLbMeta();
      const svgFile = serializeSvgForExport(svgRaw);
      let blobUrl = "";
      try {
        blobUrl = URL.createObjectURL(new Blob([svgFile], { type: "image/svg+xml;charset=utf-8" }));
        lbTempUrl = blobUrl;
      } catch {}
      setLbReady(true, blobUrl, item.dlName || "diagram.svg");
      return;
    }

    const isSvg = /\.svg(?:$|[?#])/i.test(item.path || item.url || "") || item.blob?.type === "image/svg+xml";
    lbImg.classList.toggle("is-svg", isSvg);
    lbImg.alt = item.alt || name;

    const showErr = (msg) => {
      if (seq !== lbSeq) return;
      clearLbPreview();
      lbImg.hidden = true;
      lbImg.removeAttribute("src");
      lbStatus.className = "lb-status";
      lbStatus.textContent = msg;
      lbStatus.hidden = false;
      setLbReady(false);
    };
    const showUrl = (u, meta) => {
      if (seq !== lbSeq) return;
      lbCurMeta = { ...meta, isSvg, width: 0, height: 0 };
      updateLbMeta();
      lbImg.onload = () => {
        if (seq !== lbSeq) return;
        clearLbPreview();
        lbStatus.hidden = true;
        lbImg.hidden = false;
        if (lbCurMeta) {
          lbCurMeta.width = lbImg.naturalWidth || 0;
          lbCurMeta.height = lbImg.naturalHeight || 0;
          updateLbMeta();
        }
        setLbReady(true, u, name, !item.blob);
      };
      lbImg.onerror = () => showErr(tx("lb.loadErr", "这张图片加载失败了。"));
      lbImg.src = u;
    };

    // 0b. A draft's local bytes (openDraftImages): no fetch, a URL of the lightbox's own (lbTempUrl), which goes
    //     with the slide. Shown only as an image: a page of the page's origin would run what an SVG carries.
    if (item.blob) {
      clearLbPreview();
      lbImg.hidden = true;
      lbStatus.hidden = true;
      lbTempUrl = URL.createObjectURL(item.blob);
      showUrl(lbTempUrl, { size: item.blob.size || 0 });
      return;
    }

    // 1. Direct remote/static URL (e.g. Markdown ![alt](https://...))
    if (!item.path && item.url) {
      clearLbPreview();
      lbImg.hidden = true;
      lbStatus.className = "lb-status loading";
      lbStatus.textContent = tx("lb.loading", "加载图片中…");
      lbStatus.hidden = false;
      showUrl(item.url, {});
      return;
    }

    // 2. Cached in `thumbs`: instant display. If it is already full resolution,
    //    zero refetch; if it was served as a downscaled thumbnail, preview it
    //    immediately while upgrading to the crisp full-resolution original.
    //    The cache is keyed by path only, so exact (onlyMachine) items bypass it.
    const cached = !item.exact && thumbs.get(item.path);
    const cachedMeta = cached ? (thumbMeta.get(item.path) || {}) : null;
    if (cached && !cachedMeta?.isThumb) {
      clearLbPreview();
      lbStatus.hidden = true;
      showUrl(cached, { size: cachedMeta.size || 0, machine: cachedMeta.machine ?? fileContextMachine() ?? "" });
      return;
    }

    // 3. Cross-machine fetch via `findFile` (hub / node / remote hub Bearer).
    const tries = item.exact ? [item.machine || ""] : cachedMeta?.machine ? fileTries(cachedMeta.machine) : fileTries();
    if (cached && cachedMeta?.isThumb) {
      const dim = (cachedMeta.origW > 0 && cachedMeta.origH > 0)
        ? { w: cachedMeta.origW, h: cachedMeta.origH }
        : thumbDims.get(item.path);
      if (dim?.w > 0 && dim?.h > 0) {
        lbImg.style.setProperty("--lb-nat-w", `${dim.w}px`);
        lbImg.style.setProperty("--lb-ar", (dim.w / dim.h).toFixed(6));
        lbImg.classList.add("is-preview");
      } else {
        clearLbPreview();
      }
      lbStatus.hidden = true;
      lbImg.hidden = false;
      lbCurMeta = {
        size: cachedMeta.size || 0,
        machine: cachedMeta.machine ?? fileContextMachine() ?? "",
        isSvg,
        width: cachedMeta.origW || 0,
        height: cachedMeta.origH || 0,
      };
      updateLbMeta();
      lbImg.onload = null;
      lbImg.onerror = null;
      lbImg.src = cached;
    } else {
      clearLbPreview();
      lbImg.hidden = true;
      lbImg.removeAttribute("src");
      lbStatus.className = "lb-status loading";
      lbStatus.textContent = tx("lb.readingOrig", "读取原图中…");
      lbStatus.hidden = false;
    }
    let f = null;
    try {
      f = await findFile(item.path, tries, item.exact ? EXACT_QS : "");
    } catch (err) {
      if (cached && cachedMeta?.isThumb) {
        if (seq === lbSeq) setLbReady(true, cached, name);
        return;
      }
      showErr(err.message || tx("lb.cantOpen", "打不开这张图片。"));
      return;
    }
    if (seq !== lbSeq) return;
    if (!f) {
      if (cached && cachedMeta?.isThumb) {
        setLbReady(true, cached, name);
        return;
      }
      showErr(tries.length > 1 ? tx("lb.notFoundMany", "在各台电脑上都没找到这张图片。") : tx("lb.notFoundOne", "在这台电脑上都没找到这张图片。"));
      return;
    }
    if (f.kind !== "image") {
      showErr(f.size > 20 << 20 ? tx("lb.tooBig", "这张图片有 {size}（超过 20 MB），没法直接预览。", { size: fmtSize(f.size) }) : tx("lb.unsupportedFmt", "这个文件不是受支持的图片格式。"));
      return;
    }
    const blobUrl = URL.createObjectURL(new Blob([f.blob], { type: imgMime(item.path) }));
    clearFileGalleryImgFailed(item.path);
    // Keep downscaled chat thumbnails compact in `thumbs`; hold the full-res
    // lightbox blob in `lbTempUrl` so closing the lightbox releases memory.
    if (!item.exact && !cachedMeta?.isThumb && document.querySelector(`.thumb[data-img="${CSS.escape(item.path)}"]`)) {
      thumbs.delete(item.path);
      thumbs.set(item.path, blobUrl);
      thumbMeta.set(item.path, { size: f.size, machine: f.machine, path: f.path, isThumb: false });
      for (const el of document.querySelectorAll(".thumb[data-img] img")) {
        if (el.parentElement.dataset.img === item.path) {
          applyThumbSrc(el, blobUrl, item.path);
          el.parentElement.classList.remove("broken");
        }
      }
      evictThumbsLRU();
    } else {
      lbTempUrl = blobUrl;
    }
    showUrl(blobUrl, { size: f.size, machine: f.machine });
  }
  const ptrs = new Map();
  let gesture = null;
  function openLightbox(items, index = 0) {
    if (!lightbox || !items?.length) return;
    ptrs.clear();
    gesture = null;
    lightbox.classList.remove("is-dragging");
    const sc = viewScroller(view);
    lbSavedScroll = sc ? { sc, top: sc.scrollTop } : null;
    lbItems = items;
    lbShown = false;
    const clamped = Math.max(0, Math.min(items.length - 1, Number.isFinite(index) ? Math.trunc(index) : 0));
    lightbox.removeAttribute("data-closing");
    if (!lightbox.open) {
      markProgrammaticScroll(150);
      lightbox.showModal();
      if (lbSavedScroll?.sc && lbSavedScroll.sc.scrollTop !== lbSavedScroll.top) {
        lbSavedScroll.sc.scrollTop = lbSavedScroll.top;
      }
    }
    showLbSlide(clamped);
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
  async function closeLightbox() {
    if (!lightbox?.open || lightbox.hasAttribute("data-closing")) return;
    markProgrammaticScroll(180);
    if (!supportsTopLayerExit()) {
      lightbox.setAttribute("data-closing", "");
      const anims = lightbox.getAnimations({ subtree: true });
      if (anims.length) {
        await Promise.race([
          Promise.allSettled(anims.map((a) => a.finished)),
          new Promise((r) => setTimeout(r, 240)),
        ]);
      }
      if (!lightbox.hasAttribute("data-closing")) return;
      lightbox.removeAttribute("data-closing");
    }
    if (lightbox.open) lightbox.close();
  }
  if (lightbox) {
    // Fallback for browsers without native <dialog closedby="any"> support.
    if (!("closedBy" in HTMLDialogElement.prototype)) {
      lightbox.addEventListener("click", (ev) => {
        if (ev.target !== lightbox) return;
        const r = lightbox.getBoundingClientRect();
        const inside = r.top <= ev.clientY && ev.clientY <= r.top + r.height && r.left <= ev.clientX && ev.clientX <= r.left + r.width;
        if (!inside) closeLightbox();
      });
    }
    lightbox.addEventListener("cancel", (ev) => {
      markProgrammaticScroll(180);
      if (!supportsTopLayerExit()) {
        ev.preventDefault();
        closeLightbox();
      }
    });
    lightbox.addEventListener("close", () => {
      ptrs.clear();
      gesture = null;
      lightbox.returnValue = "";
      lightbox.removeAttribute("data-closing");
      lightbox.classList.remove("is-zoomed", "is-dragging", "no-anim");
      if (lbSvg) { lbSvg.hidden = true; lbSvg.classList.remove("is-light-canvas"); lbSvg.innerHTML = ""; lbSvg.style.transform = ""; }
      lbShown = false;
      lbSeq++;
      lbItems = []; // nor a draft's bytes past it
      releaseLbTempUrl();
      lbImg.onload = lbImg.onerror = null;
      lbImg.classList.remove("is-preview");
      lbImg.style.removeProperty("--lb-nat-w");
      lbImg.style.removeProperty("--lb-ar");
      lbImg.removeAttribute("src");
      lbImg.style.transform = "";
      lbImg.hidden = true;
      lbStatus.hidden = true;
      if (lbPrevBtn) lbPrevBtn.disabled = true;
      if (lbNextBtn) lbNextBtn.disabled = true;
      lbScale = 1; lbX = 0; lbY = 0;
      if (lbSavedScroll?.sc && lbSavedScroll.sc.scrollTop !== lbSavedScroll.top) {
        markProgrammaticScroll(120);
        lbSavedScroll.sc.scrollTop = lbSavedScroll.top;
      }
      lbSavedScroll = null;
    });
    lbCloseBtn?.addEventListener("click", () => closeLightbox());
    lbZoomBtn?.addEventListener("click", () => toggleLbZoom());
    lbOpenLink?.addEventListener("click", (ev) => {
      if (lbOpenLink.getAttribute("aria-disabled") === "true") { ev.preventDefault(); return; }
      if (lbTempUrl && lbOpenLink.href === lbTempUrl) lbTabProtected.add(lbTempUrl);
    });
    lbDlLink?.addEventListener("click", (ev) => {
      if (lbDlLink.getAttribute("aria-disabled") === "true") ev.preventDefault();
    });
    lbPrevBtn?.addEventListener("click", () => { if (!lbPrevBtn.disabled && lbIdx > 0) showLbSlide(lbIdx - 1); });
    lbNextBtn?.addEventListener("click", () => { if (!lbNextBtn.disabled && lbIdx < lbItems.length - 1) showLbSlide(lbIdx + 1); });
    document.addEventListener("keydown", (ev) => {
      if (!lightbox.open || lightbox.hasAttribute("data-closing") || ev.metaKey || ev.ctrlKey || ev.altKey) return;
      if (ev.key === "ArrowLeft" && lbItems.length > 1) { ev.preventDefault(); if (lbIdx > 0) showLbSlide(lbIdx - 1); }
      else if (ev.key === "ArrowRight" && lbItems.length > 1) { ev.preventDefault(); if (lbIdx < lbItems.length - 1) showLbSlide(lbIdx + 1); }
      else if (ev.key === "+" || ev.key === "=") { ev.preventDefault(); if (lbHasMedia()) zoomLbTo(lbScale * 1.35); }
      else if (ev.key === "-") { ev.preventDefault(); if (lbHasMedia()) zoomLbTo(lbScale / 1.35); }
      else if (ev.key === "0") { ev.preventDefault(); zoomLbTo(1); }
    });
    lightbox.addEventListener("wheel", (ev) => {
      if (!lbHasMedia() || lbZoomBtn?.disabled) return;
      ev.preventDefault();
      const factor = Math.exp(-ev.deltaY * 0.0022);
      zoomLbTo(lbScale * factor, ev.clientX, ev.clientY, true);
    }, { passive: false });

    // Pointer gestures on stage: backdrop light-dismiss, click-to-zoom, 1-finger pan, 2-finger pinch & 1x swipe.
    const hitLbMedia = (target) => !!(target && (target === lbImg || (lbSvg && !lbSvg.hidden && (target === lbSvg || lbSvg.contains(target)))));
    lbStage.addEventListener("pointerdown", (ev) => {
      if (!lightbox.open || lightbox.hasAttribute("data-closing")) return;
      if (ev.button !== 0 && ev.pointerType === "mouse") return;
      ptrs.set(ev.pointerId, { x: ev.clientX, y: ev.clientY });
      if (ptrs.size === 2) {
        if (gesture?.swiping && lbScale <= 1.005 && lbHasMedia()) {
          const media = lbActiveMedia();
          if (media) media.style.transform = "";
        }
        const [a, b] = [...ptrs.values()];
        gesture = {
          kind: "pinch", moved: true,
          dist: Math.hypot(b.x - a.x, b.y - a.y) || 1,
          scale0: lbScale,
        };
        lightbox.classList.add("is-dragging");
        return;
      }
      if (ptrs.size > 2) return;
      gesture = {
        kind: "single", pointerId: ev.pointerId,
        startX: ev.clientX, startY: ev.clientY,
        panX0: lbX, panY0: lbY,
        target: ev.target, moved: false,
      };
      if (lbScale > 1.005 && hitLbMedia(ev.target)) {
        try { lbStage.setPointerCapture(ev.pointerId); } catch {}
      }
    });
    lbStage.addEventListener("pointermove", (ev) => {
      if (!ptrs.has(ev.pointerId)) return;
      ptrs.set(ev.pointerId, { x: ev.clientX, y: ev.clientY });
      if (ptrs.size === 2 && gesture?.kind === "pinch" && lbHasMedia()) {
        const [a, b] = [...ptrs.values()];
        const dist = Math.hypot(b.x - a.x, b.y - a.y) || 1;
        const midX = (a.x + b.x) / 2, midY = (a.y + b.y) / 2;
        zoomLbTo(gesture.scale0 * (dist / gesture.dist), midX, midY, true);
        return;
      }
      if (!gesture || gesture.kind !== "single" || gesture.pointerId !== ev.pointerId) return;
      const dx = ev.clientX - gesture.startX, dy = ev.clientY - gesture.startY;
      if (!gesture.moved && Math.hypot(dx, dy) > 5) {
        gesture.moved = true;
        if (lbScale > 1.005) {
          lightbox.classList.add("is-dragging");
        } else if (lbItems.length > 1 && Math.abs(dx) > Math.abs(dy)) {
          gesture.swiping = true;
          lightbox.classList.add("is-dragging");
          try { lbStage.setPointerCapture(ev.pointerId); } catch {}
        }
      }
      if (gesture.moved && lbScale > 1.005) {
        lbX = gesture.panX0 + dx;
        lbY = gesture.panY0 + dy;
        applyLbTransform(true);
      } else if (gesture.swiping && lbScale <= 1.005 && lbHasMedia()) {
        const media = lbActiveMedia();
        const atEdge = (dx > 0 && lbIdx <= 0) || (dx < 0 && lbIdx >= lbItems.length - 1);
        const damp = atEdge
          ? Math.max(-48, Math.min(48, dx * 0.25))
          : Math.max(-120, Math.min(120, dx * 0.45));
        if (media) media.style.transform = `translate3d(${damp.toFixed(1)}px, 0, 0)`;
      }
    });
    const endPtr = (ev, cancelled = false) => {
      const tracked = ptrs.has(ev.pointerId) || (gesture?.kind === "single" && gesture.pointerId === ev.pointerId);
      if (!tracked) return;
      const wasPinch = gesture?.kind === "pinch";
      ptrs.delete(ev.pointerId);
      if (ptrs.size === 0) lightbox.classList.remove("is-dragging");
      if (!gesture || cancelled) {
        if (gesture?.swiping && lbScale <= 1.005 && lbHasMedia()) {
          const media = lbActiveMedia();
          if (media) media.style.transform = "";
        }
        if (!ptrs.size || wasPinch) gesture = null;
        return;
      }
      if (wasPinch) {
        if (ptrs.size < 2) {
          gesture = null;
          lightbox.classList.remove("is-dragging");
        }
        return;
      }
      if (gesture.kind === "single" && gesture.pointerId === ev.pointerId) {
        const g = gesture;
        gesture = null;
        const dx = ev.clientX - g.startX, dy = ev.clientY - g.startY;
        if (g.swiping && lbScale <= 1.005 && lbHasMedia()) {
          const media = lbActiveMedia();
          if (media) media.style.transform = "";
        }
        if (!g.moved) {
          if (hitLbMedia(g.target) && lbHasMedia()) {
            toggleLbZoom(ev.clientX, ev.clientY);
          } else if (g.target === lbStage && ev.target === lbStage) {
            closeLightbox();
          }
        } else if (lbScale <= 1.005 && lbItems.length > 1 && Math.abs(dx) > 48 && Math.abs(dx) > Math.abs(dy) * 1.4) {
          const targetIdx = lbIdx + (dx < 0 ? 1 : -1);
          if (targetIdx >= 0 && targetIdx < lbItems.length) showLbSlide(targetIdx);
        }
      }
    };
    lbStage.addEventListener("pointerup", (ev) => endPtr(ev, false));
    lbStage.addEventListener("pointercancel", (ev) => endPtr(ev, true));
    window.addEventListener("pointerup", (ev) => endPtr(ev, false));
    window.addEventListener("pointercancel", (ev) => endPtr(ev, true));
  }

  async function openSandboxedHtmlRemote(path, win) {
    try {
      const tries = fileTries();
      let htmlText = null;
      for (const m of tries) {
        const q = `/api/file?path=${encodeURIComponent(path)}${m ? "&machine=" + encodeURIComponent(m) : ""}&as=html`;
        const r = routeReq(q);
        const res = await authFetch(r.url, { headers: r.hub ? { Authorization: "Bearer " + r.hub.token } : {}, credentials: r.hub ? "omit" : "same-origin" }, !!r.hub);
        if (res.status === 401 && !r.hub) { showLogin(); throw new Error("unauthorized"); }
        if (res.status === 404) continue;
        if (!res.ok) { let d = {}; try { d = await res.json(); } catch {} throw new Error(d.error || tx("file.cantOpen", "打不开这个文件")); }
        htmlText = await res.text();
        break;
      }
      if (htmlText === null) throw new Error(tx("file.notFoundHtml", "没找到这个 HTML 文件"));
      const sb = "allow-scripts allow-forms allow-popups allow-modals allow-downloads";
      if (win && !win.closed) {
        const doc = win.document;
        doc.open();
        doc.write(`<!doctype html><meta charset="utf-8"><title>${esc(path.split("/").pop())}</title><style>html,body,iframe{margin:0;width:100%;height:100%;border:0;display:block}</style><iframe sandbox="${sb}"></iframe>`);
        doc.close();
        const frame = doc.querySelector("iframe");
        if (frame) {
          const t = currentVisualTheme();
          frame.srcdoc = buildSandboxedCardSrcdoc(htmlText, { frameId: "", token: "", isFragment: false, isDark: t === "dark", measure: false });
        }
        return;
      }
      syncFileBar("fv", { langLabel: "HTML" });
      $("#fv-name").textContent = path.split("/").pop();
      $("#fv-path").textContent = path;
      $("#fv-path").title = path;
      const body = $("#fv-body");
      body.classList.remove("is-code");
      body.innerHTML = `<iframe class="fv-html-sandbox" sandbox="${sb}"></iframe>`;
      const fvFrame = body.querySelector("iframe");
      if (fvFrame) {
        syncElVH(fvFrame);
        const t = currentVisualTheme();
        if (fvFrame.style) fvFrame.style.colorScheme = t;
        fvFrame.srcdoc = buildSandboxedCardSrcdoc(htmlText, { frameId: "", token: "", isFragment: false, isDark: t === "dark", measure: false });
      }
      showFilePane();
    } catch (err) {
      if (win && !win.closed) try { win.close(); } catch {}
      toast(err.message, "attn");
    }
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
    if (el.closest?.("#thread-drawer") && activeThreadRoot) {
      return { ...extra, returnTo: captureThreadReturnTo() };
    }
    if (el.closest?.("#notes-pane") && drawerShell().isNotesOpen()) {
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
      const { items, index } = collectGallery(t, { path: t.dataset.img, alt: t.dataset.imgAlt || "" });
      openLightbox(items, index);
      return;
    }
    const mb = e.target?.closest?.(".md-img-btn[data-img-url]");
    if (mb) {
      e.preventDefault();
      const { items, index } = collectGallery(mb, { url: mb.dataset.imgUrl, alt: mb.dataset.imgAlt || "" });
      openLightbox(items, index);
      return;
    }
  }, true);
  document.addEventListener("click", (e) => {
    if (e.target?.closest?.(".thumb[data-img], .md-img-btn[data-img-url]")) return;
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
      const resolved = resolveClickedFileTarget(a, a.dataset.path || "", a.dataset.rawPath || "");
      const path = resolved.path;
      const modClick = e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.button !== 0;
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
        const { items, index } = collectGallery(a, { path });
        openLightbox(items, index);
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
    const rawImg = e.target.closest(".msg img, .td-text img, .mem-body img, .fv-md img, .rv-md img");
    if (rawImg && !rawImg.closest(".thumb, .md-img-btn, .avatar, .td-av, a[href], [data-draft-img]")) {
      const u = rawImg.currentSrc || rawImg.getAttribute("src") || "";
      if (u) {
        e.preventDefault();
        const { items, index } = collectGallery(rawImg, { url: u, alt: rawImg.getAttribute("alt") || "" });
        openLightbox(items, index);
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

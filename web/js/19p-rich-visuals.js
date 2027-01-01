  // Once a diagram or HTML preview enters the viewport. The page keeps the
  // source, window buttons and ordinary image previews usable without this file.
  const RV_MERMAID_SCRIPT = "vendor/mermaid/mermaid.min.js";
  const mermaidSvgCache = new Map();
  const MERMAID_CACHE_MAX = 200;
  const svgSanitizedCache = new Map();
  const SVG_CACHE_MAX = 200;
  const SVG_NS = "http://www.w3.org/2000/svg";
  const XLINK_NS = "http://www.w3.org/1999/xlink";
  const svgSet = (s) => new Set(s.split(" "));
  const SVG_ALLOWED_TAGS = svgSet(
    "svg g defs symbol use title desc style path rect circle ellipse line polyline polygon " +
    "text tspan lineargradient radialgradient stop clippath mask marker pattern " +
    "filter fegaussianblur fedropshadow feoffset femerge femergenode fecolormatrix feblend fecomposite " +
    "a animate animatetransform animatemotion"
  );
  const SVG_SMIL_TAGS = svgSet("animate animatetransform animatemotion");
  const SVG_SMIL_SAFE_ATTRS = svgSet("opacity fill-opacity stroke-opacity stroke-dashoffset transform");
  const SVG_HREF_TAGS = svgSet("a use lineargradient radialgradient pattern filter");
  const SVG_PAINT_URL_ATTRS = svgSet("fill stroke filter clip-path mask marker-start marker-mid marker-end");
  const SVG_ALLOWED_ATTRS = svgSet(
    "id class style lang role tabindex focusable data-svg-scope xmlns xmlns:xlink version baseprofile xml:space " +
    "aria-label aria-labelledby aria-describedby aria-hidden viewbox preserveaspectratio " +
    "x y x1 y1 x2 y2 cx cy r rx ry width height d points pathlength dx dy rotate textlength lengthadjust " +
    "fill fill-opacity fill-rule stroke stroke-width stroke-opacity stroke-linecap stroke-linejoin " +
    "stroke-dasharray stroke-dashoffset stroke-miterlimit opacity color visibility display overflow " +
    "paint-order vector-effect shape-rendering text-rendering color-interpolation color-interpolation-filters " +
    "mix-blend-mode isolation font-family font-size font-weight font-style font-variant font-stretch " +
    "letter-spacing word-spacing text-anchor dominant-baseline alignment-baseline baseline-shift " +
    "text-decoration direction unicode-bidi writing-mode transform transform-origin transform-box " +
    "clip-path clip-rule clippathunits mask maskunits maskcontentunits marker-start marker-mid marker-end " +
    "markerwidth markerheight markerunits refx refy orient gradientunits gradienttransform spreadmethod " +
    "fx fy fr offset stop-color stop-opacity patternunits patterncontentunits patterntransform " +
    "filter filterunits primitiveunits in in2 result stddeviation edgemode flood-color flood-opacity " +
    "mode operator k1 k2 k3 k4 values type slope intercept href xlink:href"
  );
  const SVG_SMIL_ONLY_ATTRS = svgSet(
    "attributename attributetype from to by values dur begin end repeatcount repeatdur " +
    "calcmode keytimes keysplines keypoints additive accumulate path restart min max"
  );
  const SVG_STYLE_PROPS = svgSet(
    "fill fill-opacity fill-rule stroke stroke-width stroke-opacity stroke-linecap stroke-linejoin " +
    "stroke-dasharray stroke-dashoffset stroke-miterlimit opacity color visibility display paint-order " +
    "font font-family font-size font-weight font-style font-variant text-anchor dominant-baseline " +
    "alignment-baseline letter-spacing word-spacing transform transform-box transform-origin translate " +
    "scale rotate vector-effect clip-path clip-rule mask filter marker-start marker-mid marker-end " +
    "rx ry stop-color stop-opacity mix-blend-mode animation animation-name animation-duration " +
    "animation-timing-function animation-delay animation-iteration-count animation-direction " +
    "animation-fill-mode animation-play-state transition transition-property transition-duration " +
    "transition-timing-function transition-delay"
  );
  const SVG_KEYFRAME_PROPS = svgSet("opacity transform translate scale rotate stroke-dashoffset stroke-opacity fill-opacity clip-path");
  const SVG_ANIM_KEYWORDS = svgSet(
    "none normal reverse alternate alternate-reverse forwards backwards both running paused infinite " +
    "linear ease ease-in ease-out ease-in-out step-start step-end inherit initial unset revert"
  );
  const SVG_SAFE_PSEUDOS = svgSet("hover focus focus-visible first-child last-child only-child first-of-type last-of-type");
  const CALICO_EXPORT_VARS = [
    ["--calico-bg", "#ffffff", "#111113"],
    ["--calico-surface", "#f7f7f6", "#151518"],
    ["--calico-surface-2", "#efefed", "#1b1b1f"],
    ["--calico-ink", "#111111", "#ededeb"],
    ["--calico-fg", "#111111", "#ededeb"],
    ["--calico-fg-2", "#55554f", "#a8a8a3"],
    ["--calico-muted", "#8e8e88", "#858580"],
    ["--calico-line", "#e9e9e6", "#26262b"],
    ["--calico-line-2", "#dcdcd8", "#34343b"],
    ["--calico-accent", "#111111", "#dcdcd9"],
    ["--calico-ok", "#15803d", "#58c285"],
    ["--calico-attn", "#9e4908", "#e0a258"],
    ["--calico-danger", "#b42318", "#e38c85"],
    ["--calico-font", CALICO_FONT_SANS, CALICO_FONT_SANS],
    ["--calico-mono", CALICO_FONT_MONO, CALICO_FONT_MONO],
  ];
  function isUnsafeProtocol(raw) {
    const norm = String(raw || "").replace(/[\u0000-\u0020]+/g, "").toLowerCase();
    return /^(?:javascript|vbscript|data|file):/i.test(norm);
  }
  function scopeSvgId(rawId, scopeId) {
    const clean = String(rawId || "").trim();
    if (!/^[A-Za-z_][A-Za-z0-9_.:-]*$/.test(clean)) return "";
    return clean.startsWith(scopeId + "_") ? clean : `${scopeId}_${clean}`;
  }
  function normalizeSvgCss(raw) {
    let s = String(raw || "").replace(/\u0000/g, "").replace(/\r\n?/g, "\n").replace(/\\\n/g, "");
    const stripComments = (str) => str.replace(/\/\*[\s\S]*?(?:\*\/|$)/g, "");
    const decodeEscapes = (str) => str
      .replace(/\\([0-9a-fA-F]{1,6})[ \t\n\f]?/g, (_, hex) => {
        const cp = parseInt(hex, 16);
        if (!Number.isFinite(cp) || cp <= 0 || cp > 0x10ffff || (cp >= 0xd800 && cp <= 0xdfff)) return "";
        try { return String.fromCodePoint(cp); } catch { return ""; }
      })
      .replace(/\\([^\n\f0-9a-fA-F])/g, "$1");
    // An escaped backslash must not leave an escape for the browser to read past the checks.
    return stripComments(decodeEscapes(stripComments(s))).replace(/\\/g, "");
  }
  function parseCssBlocks(css) {
    const blocks = [];
    const s = String(css || "");
    const n = s.length;
    let i = 0;
    while (i < n) {
      while (i < n && /[\s;]/.test(s[i])) i++;
      if (i >= n) break;
      const start = i;
      let q = "";
      while (i < n) {
        const ch = s[i];
        if (q) { if (ch === q) q = ""; i++; continue; }
        if (ch === '"' || ch === "'") { q = ch; i++; continue; }
        if (ch === "{" || ch === ";") break;
        i++;
      }
      if (i >= n) break;
      const prelude = s.slice(start, i).trim();
      if (s[i] === ";") { i++; continue; }
      i++; // consume '{'
      const bodyStart = i;
      let depth = 1;
      q = "";
      while (i < n && depth > 0) {
        const ch = s[i];
        if (q) { if (ch === q) q = ""; i++; continue; }
        if (ch === '"' || ch === "'") { q = ch; i++; continue; }
        if (ch === "{") depth++;
        else if (ch === "}") depth--;
        if (depth > 0) i++;
      }
      if (depth !== 0) break;
      blocks.push({ prelude, body: s.slice(bodyStart, i) });
      i++; // consume '}'
    }
    return blocks;
  }
  function splitCssTopLevel(str, sep) {
    const parts = [];
    let start = 0, depth = 0, q = "";
    for (let i = 0; i < str.length; i++) {
      const ch = str[i];
      if (q) { if (ch === q) q = ""; continue; }
      if (ch === '"' || ch === "'") { q = ch; continue; }
      if (ch === "(") depth++;
      else if (ch === ")" && depth > 0) depth--;
      else if (ch === sep && depth === 0) {
        parts.push(str.slice(start, i));
        start = i + 1;
      }
    }
    parts.push(str.slice(start));
    return parts;
  }
  function sanitizeSvgUrlRefs(val, scopeId) {
    const s = String(val || "");
    if (!/\burl\s*\(/i.test(s)) return s;
    let out = "", pos = 0;
    const re = /\burl\s*\(/gi;
    let m;
    while ((m = re.exec(s))) {
      out += s.slice(pos, m.index);
      const openEnd = m.index + m[0].length;
      const closeIdx = s.indexOf(")", openEnd);
      if (closeIdx < 0) return null;
      const inner = s.slice(openEnd, closeIdx).trim().replace(/^(['"])(.*)\1$/, "$2").trim();
      if (!inner.startsWith("#")) return null;
      const scoped = scopeSvgId(inner.slice(1), scopeId);
      if (!scoped) return null;
      out += `url(#${scoped})`;
      pos = closeIdx + 1;
      re.lastIndex = pos;
    }
    out += s.slice(pos);
    return out;
  }
  function sanitizeSvgAnimValue(prop, val, keyframeMap, state) {
    const items = splitCssTopLevel(val, ",").map((x) => x.trim()).filter(Boolean);
    if (!items.length) return null;
    const outItems = [];
    for (const item of items) {
      if (prop === "animation-name") {
        if (item.toLowerCase() === "none") { outItems.push("none"); continue; }
        const mapped = keyframeMap.get(item);
        if (!mapped) return null;
        state.hasMotion = true;
        outItems.push(mapped);
        continue;
      }
      const toks = item.match(/[A-Za-z_-][A-Za-z0-9_-]*\([^()]*\)|[^\s]+/g) || [];
      if (!toks.length) return null;
      const outToks = [];
      for (const tok of toks) {
        const low = tok.toLowerCase();
        if (/^(?:cubic-bezier\(\s*[0-9.,\s+-]+\)|steps\(\s*\d+(?:\s*,\s*(?:jump-start|jump-end|jump-none|jump-both|start|end))?\s*\)|linear\(\s*[0-9.,%\s+-]+\))$/i.test(tok) || /^[+-]?(?:\d+\.?\d*|\.\d+)(?:m?s)?$/i.test(tok) || SVG_ANIM_KEYWORDS.has(low)) {
          outToks.push(tok);
        } else if (keyframeMap.has(tok)) {
          state.hasMotion = true;
          outToks.push(keyframeMap.get(tok));
        } else {
          return null;
        }
      }
      outItems.push(outToks.join(" "));
    }
    return outItems.join(",");
  }
  function sanitizeSvgDeclarations(rawDecls, scopeId, keyframeMap, isKeyframe, state) {
    const allowed = isKeyframe ? SVG_KEYFRAME_PROPS : SVG_STYLE_PROPS;
    const out = [];
    for (const part of splitCssTopLevel(String(rawDecls || ""), ";")) {
      const idx = part.indexOf(":");
      if (idx <= 0) continue;
      const name = part.slice(0, idx).trim(), custom = !isKeyframe && /^--[\w-]+$/.test(name);
      const prop = custom ? name : name.toLowerCase(); // a custom property's name is case-sensitive
      if (!custom && !allowed.has(prop)) continue;
      let val = part.slice(idx + 1).trim().replace(/\s*!important\s*$/i, "").trim();
      if (!val) continue;
      if (/(?:https?|javascript|vbscript|data|file)\s*:|expression\s*\(|(?:behavior|-moz-binding)\b|(?:image-set|cross-fade|element)\s*\(|@import|[{};<>]/i.test(val)) continue;
      const urlChecked = sanitizeSvgUrlRefs(val, scopeId);
      if (urlChecked === null) continue;
      val = urlChecked;
      if (!isKeyframe && (prop === "animation" || prop === "animation-name")) {
        const animChecked = sanitizeSvgAnimValue(prop, val, keyframeMap, state);
        if (!animChecked) continue;
        val = animChecked;
      }
      out.push(`${prop}:${val}`);
    }
    return out.join(";");
  }
  function sanitizeSvgSelectorList(rawPrelude, scopeId) {
    const out = [];
    for (const rawSel of String(rawPrelude || "").split(",")) {
      let sel = rawSel.trim().replace(/\s+/g, " ");
      if (!sel) continue;
      if (/[\[\]{};@\\"'<>]|::/.test(sel)) continue;
      if (!/^[A-Za-z0-9_\s.*#>:+~()-]+$/.test(sel)) continue;
      if (/(?:^|[\s>+~])(?:html|body|head|script|style)(?=$|[\s>+~.:#])/i.test(sel)) continue;
      let badPseudo = false;
      for (const pm of sel.matchAll(/:([A-Za-z-]+)(\([^)]*\))?/g)) {
        const pn = pm[1].toLowerCase();
        if (SVG_SAFE_PSEUDOS.has(pn) && !pm[2]) continue;
        if ((pn === "nth-child" || pn === "nth-of-type") && pm[2] && /^\(\s*(?:odd|even|[+-]?\d*n(?:\s*[+-]\s*\d+)?|[+-]?\d+)\s*\)$/i.test(pm[2])) continue;
        badPseudo = true;
        break;
      }
      if (badPseudo) continue;
      sel = sel.replace(/#([A-Za-z_][A-Za-z0-9_.:-]*)/g, (_, id) => {
        const scoped = scopeSvgId(id, scopeId);
        return scoped ? `#${scoped}` : `#${id}`;
      });
      if (/^svg(?=$|[\s>+~.:#])/i.test(sel)) {
        sel = `svg[data-svg-scope="${scopeId}"]` + sel.slice(3);
      } else {
        sel = `[data-svg-scope="${scopeId}"] ${sel}`;
      }
      out.push(sel);
    }
    return out.join(",");
  }
  function sanitizeSvgMediaQuery(prelude) {
    const rest = prelude.replace(/^@media\s+/i, "").trim();
    const clauses = rest.split(/\s+and\s+/i).map((c) => c.trim()).filter(Boolean);
    if (!clauses.length || clauses.length > 2) return "";
    const clean = [];
    for (const c of clauses) {
      const m = c.match(/^\(\s*(prefers-reduced-motion\s*:\s*(?:reduce|no-preference)|prefers-color-scheme\s*:\s*(?:dark|light))\s*\)$/i);
      if (!m) return "";
      clean.push(`(${m[1].toLowerCase().replace(/\s*:\s*/, ":")})`);
    }
    return `@media ${clean.join(" and ")}`;
  }
  function collectKeyframesFromCss(css, scopeId, keyframeMap, depth = 0) {
    for (const { prelude, body } of parseCssBlocks(css)) {
      const km = prelude.match(/^@(?:-(?:webkit)-)?keyframes\s+([A-Za-z_][A-Za-z0-9_-]*)$/i);
      if (km) {
        const name = km[1];
        if (!SVG_ANIM_KEYWORDS.has(name.toLowerCase())) {
          keyframeMap.set(name, `${scopeId}_${name}`);
        }
      } else if (depth < 1 && /^@media\b/i.test(prelude) && sanitizeSvgMediaQuery(prelude)) {
        collectKeyframesFromCss(body, scopeId, keyframeMap, depth + 1);
      }
    }
  }
  function sanitizeSvgStyleSheet(rawCss, scopeId, keyframeMap, state, depth = 0) {
    const css = depth === 0 ? normalizeSvgCss(rawCss) : rawCss;
    const out = [];
    for (const { prelude, body } of parseCssBlocks(css)) {
      if (!prelude) continue;
      if (prelude.startsWith("@")) {
        const km = prelude.match(/^@(?:-(?:webkit)-)?keyframes\s+([A-Za-z_][A-Za-z0-9_-]*)$/i);
        if (km) {
          const scopedName = keyframeMap.get(km[1]);
          if (!scopedName) continue;
          const steps = [];
          for (const step of parseCssBlocks(body)) {
            const sel = step.prelude.trim().replace(/\s+/g, " ");
            if (!/^(?:from|to|\d{1,3}(?:\.\d+)?%)(?:\s*,\s*(?:from|to|\d{1,3}(?:\.\d+)?%))*$/i.test(sel)) continue;
            const decls = sanitizeSvgDeclarations(step.body, scopeId, keyframeMap, true, state);
            if (decls) steps.push(`${sel}{${decls}}`);
          }
          if (steps.length) {
            state.hasMotion = true;
            out.push(`@keyframes ${scopedName}{${steps.join("")}}`);
          }
          continue;
        }
        if (depth < 1 && /^@media\b/i.test(prelude)) {
          const mq = sanitizeSvgMediaQuery(prelude);
          if (!mq) continue;
          const inner = sanitizeSvgStyleSheet(body, scopeId, keyframeMap, state, depth + 1);
          if (inner) out.push(`${mq}{${inner}}`);
        }
        continue;
      }
      const sel = sanitizeSvgSelectorList(prelude, scopeId);
      if (!sel) continue;
      const decls = sanitizeSvgDeclarations(body, scopeId, keyframeMap, false, state);
      if (decls) out.push(`${sel}{${decls}}`);
    }
    return out.join("\n");
  }
  function serializeSvgForExport(svgRaw) {
    let out = String(svgRaw || "");
    if (!out.includes("xmlns=")) {
      out = out.replace("<svg", '<svg xmlns="http://www.w3.org/2000/svg"');
    }
    if (!/--calico-/i.test(out)) return out;
    const isDark = currentVisualTheme() === "dark";
    let cs = null;
    try {
      if (typeof getComputedStyle === "function" && document?.documentElement) {
        cs = getComputedStyle(document.documentElement);
      }
    } catch {}
    const decls = [];
    for (const [k, lightDef, darkDef] of CALICO_EXPORT_VARS) {
      const live = cs?.getPropertyValue?.(k)?.trim() || "";
      const val = (live || (isDark ? darkDef : lightDef)).replace(/"/g, "'");
      decls.push(`${k}:${val}`);
    }
    const varsStyle = decls.join(";");
    return out.replace(/<svg\b([^>]*)>/i, (m, attrs) => {
      if (/\bstyle\s*=\s*"([^"]*)"/i.test(attrs)) {
        return `<svg${attrs.replace(/\bstyle\s*=\s*"([^"]*)"/i, (_, existing) => `style="${varsStyle};${existing}"`)}>`;
      }
      if (/\bstyle\s*=\s*'([^']*)'/i.test(attrs)) {
        return `<svg${attrs.replace(/\bstyle\s*=\s*'([^']*)'/i, (_, existing) => `style="${varsStyle};${existing.replace(/"/g, "'")}"`)}>`;
      }
      return `<svg${attrs} style="${varsStyle}">`;
    });
  }
  function svgNeedsLightCanvas(svgEl) {
    const raw = svgEl?.outerHTML || "";
    if (!raw) return false;
    if (/currentColor|prefers-color-scheme|--calico-/i.test(raw)) return false;
    if (/<rect\b[^>]*fill\s*=\s*["']\s*(?:#(?:0[0-9a-f]|1[0-9a-f]|2[0-9a-f])[0-9a-f]{3,5}|#(?:0|1|2)[0-9a-f]{2}|black|rgb\(\s*[0-4]\d)/i.test(raw)) {
      return false;
    }
    if (/(?:stroke|fill)\s*=\s*["']\s*(?:#(?:d|e|f)[0-9a-f]{2,5}|white)/i.test(raw) && !/(?:stroke|fill)\s*=\s*["']\s*(?:#(?:0|1|2|3)[0-9a-f]{2,5}|black)/i.test(raw)) {
      return false;
    }
    return true;
  }
  function sanitizeSvgElement(raw) {
    const src = String(raw || "").trim();
    if (!src || !/<svg[\s>]/i.test(src)) return null;
    if (typeof DOMParser !== "function") return null;
    let xmlSrc = src;
    if (!/<svg\b[^>]*\bxmlns\s*=/i.test(xmlSrc)) {
      xmlSrc = xmlSrc.replace(/<svg\b/i, '<svg xmlns="http://www.w3.org/2000/svg"');
    }
    if (/\bxlink:/i.test(xmlSrc) && !/<svg\b[^>]*\bxmlns:xlink\s*=/i.test(xmlSrc)) {
      xmlSrc = xmlSrc.replace(/<svg\b/i, '<svg xmlns:xlink="http://www.w3.org/1999/xlink"');
    }
    let doc;
    try {
      doc = new DOMParser().parseFromString(xmlSrc, "image/svg+xml");
    } catch {
      return null;
    }
    if (!doc || !doc.documentElement) return null;
    if (doc.getElementsByTagName?.("parsererror")?.length) return null;
    if (doc.getElementsByTagNameNS?.("*", "parsererror")?.length) return null;
    const root = doc.documentElement;
    if ((root.localName || root.tagName || "").toLowerCase() !== "svg") return null;
    if (root.namespaceURI !== undefined && root.namespaceURI !== SVG_NS) return null;

    const scopeId = "s_" + richVisualHash(src).slice(0, 8);
    const keyframeMap = new Map();
    const state = { hasMotion: false, hasSmil: false };
    const isSvgNamespaceNode = (el) => {
      if (el.namespaceURI !== undefined && el.namespaceURI !== SVG_NS) return false;
      const xmlnsAttr = el.getAttribute?.("xmlns");
      if (xmlnsAttr && xmlnsAttr.trim() !== SVG_NS) return false;
      if (el.namespaceURI === undefined && String(el.tagName || "").includes(":")) return false;
      return true;
    };

    const collectStyles = (node) => {
      for (const ch of [...(node.childNodes || [])]) {
        if (ch.nodeType !== 1) continue;
        const tag = (ch.localName || ch.tagName || "").toLowerCase();
        if (!isSvgNamespaceNode(ch) || !SVG_ALLOWED_TAGS.has(tag)) continue;
        if (tag === "style") {
          collectKeyframesFromCss(normalizeSvgCss(ch.textContent || ""), scopeId, keyframeMap);
        } else {
          collectStyles(ch);
        }
      }
    };
    collectStyles(root);

    const sanitizeAttrs = (el, tag, isRoot) => {
      const isSmil = SVG_SMIL_TAGS.has(tag);
      for (const attr of [...(el.attributes || [])]) {
        const name = String(attr.name || "");
        const low = name.toLowerCase();
        const val = String(attr.value || "");
        if (/^on/i.test(low)) { el.removeAttribute(name); continue; }
        if (low === "xmlns") {
          if (val.trim() !== SVG_NS) el.removeAttribute(name);
          continue;
        }
        if (low === "xmlns:xlink") {
          if (val.trim() !== XLINK_NS) el.removeAttribute(name);
          continue;
        }
        if (low.startsWith("xmlns:")) { el.removeAttribute(name); continue; }
        if (!SVG_ALLOWED_ATTRS.has(low) && !(isSmil && SVG_SMIL_ONLY_ATTRS.has(low))) {
          el.removeAttribute(name);
          continue;
        }
        if (low === "id") {
          const scoped = scopeSvgId(val, scopeId);
          if (scoped) el.setAttribute(name, scoped);
          else el.removeAttribute(name);
          continue;
        }
        if (low === "aria-labelledby" || low === "aria-describedby") {
          const ids = val.trim().split(/\s+/).map((id) => scopeSvgId(id, scopeId)).filter(Boolean);
          if (ids.length) el.setAttribute(name, ids.join(" "));
          else el.removeAttribute(name);
          continue;
        }
        if (low === "href" || low === "xlink:href") {
          const trimmed = val.trim();
          if (isRoot || !SVG_HREF_TAGS.has(tag) || isUnsafeProtocol(trimmed)) {
            el.removeAttribute(name);
            continue;
          }
          if (trimmed.startsWith("#")) {
            const scoped = scopeSvgId(trimmed.slice(1), scopeId);
            if (scoped) el.setAttribute(name, "#" + scoped);
            else el.removeAttribute(name);
            continue;
          }
          if (tag === "a" && /^https?:\/\//i.test(trimmed)) {
            el.setAttribute("target", "_blank");
            el.setAttribute("rel", "noopener noreferrer");
            continue;
          }
          el.removeAttribute(name);
          continue;
        }
        if (low === "style") {
          const cleanedStyle = sanitizeSvgDeclarations(normalizeSvgCss(val), scopeId, keyframeMap, false, state);
          if (cleanedStyle) el.setAttribute(name, cleanedStyle);
          else el.removeAttribute(name);
          continue;
        }
        if (SVG_PAINT_URL_ATTRS.has(low)) {
          const normVal = normalizeSvgCss(val).trim();
          if (isUnsafeProtocol(normVal) || /(?:https?|javascript|vbscript|data|file)\s*:/i.test(normVal)) {
            el.removeAttribute(name);
            continue;
          }
          const rewritten = sanitizeSvgUrlRefs(normVal, scopeId);
          if (rewritten === null) el.removeAttribute(name);
          else if (rewritten !== val) el.setAttribute(name, rewritten);
          continue;
        }
        if (isUnsafeProtocol(val) || /(?:javascript|vbscript|data)\s*:/i.test(val.replace(/[\u0000-\u0020]+/g, ""))) {
          el.removeAttribute(name);
        }
      }
    };

    const cleanNode = (node) => {
      for (const ch of [...(node.childNodes || [])]) {
        if (ch.nodeType === 8) { ch.remove?.(); continue; }
        if (ch.nodeType !== 1) continue;
        const tag = (ch.localName || ch.tagName || "").toLowerCase();
        if (!isSvgNamespaceNode(ch) || !SVG_ALLOWED_TAGS.has(tag)) {
          ch.remove?.();
          continue;
        }
        if (SVG_SMIL_TAGS.has(tag)) {
          const targetAttr = (ch.getAttribute?.("attributeName") || "").trim().toLowerCase();
          const triggers = [ch.getAttribute?.("begin"), ch.getAttribute?.("end")].join(" ");
          const vals = [ch.getAttribute?.("to"), ch.getAttribute?.("from"), ch.getAttribute?.("values"), ch.getAttribute?.("by"), ch.getAttribute?.("path")].join(" ");
          const attrOk = tag === "animatemotion"
            ? (!targetAttr || SVG_SMIL_SAFE_ATTRS.has(targetAttr))
            : SVG_SMIL_SAFE_ATTRS.has(targetAttr);
          const triggerBad = /accesskey\s*\(|(?:javascript|vbscript|data|http|https|file)\s*:/i.test(triggers.replace(/[\u0000-\u0020]+/g, ""));
          const valBad = /(?:javascript|vbscript|data|http|https|file)\s*:|url\s*\(/i.test(vals.replace(/[\u0000-\u0020]+/g, ""));
          if (!attrOk || triggerBad || valBad) {
            ch.remove?.();
            continue;
          }
          state.hasMotion = true;
          state.hasSmil = true;
        }
        sanitizeAttrs(ch, tag, false);
        if (tag === "style") {
          const cleanedCss = sanitizeSvgStyleSheet(ch.textContent || "", scopeId, keyframeMap, state, 0);
          if (cleanedCss) ch.textContent = cleanedCss;
          else ch.remove?.();
        } else {
          cleanNode(ch);
        }
      }
    };

    sanitizeAttrs(root, "svg", true);
    cleanNode(root);
    root.setAttribute("xmlns", SVG_NS);
    root.setAttribute("data-svg-scope", scopeId);
    if (!root.getAttribute("viewBox")) {
      const rw = parseFloat(root.getAttribute("width") || "");
      const rh = parseFloat(root.getAttribute("height") || "");
      if (Number.isFinite(rw) && rw > 0 && Number.isFinite(rh) && rh > 0) {
        root.setAttribute("viewBox", `0 0 ${rw} ${rh}`);
      }
    }
    root.removeAttribute("height");
    return { node: root, lightCanvas: svgNeedsLightCanvas(root), animated: state.hasMotion, hasSmil: state.hasSmil, scopeId };
  }
  function extractSvgMinFontSize(svgEl) {
    if (!svgEl || typeof svgEl.querySelectorAll !== "function") return 0;
    const textEls = svgEl.querySelectorAll("text, tspan");
    if (!textEls?.length) return 0;
    let minFs = Infinity;
    let hasText = false;
    for (const el of textEls) {
      if (!(el.textContent || "").trim()) continue;
      hasText = true;
      let cur = el;
      let found = 0;
      while (cur && cur.nodeType === 1) {
        const attrFs = parseFloat(cur.getAttribute?.("font-size") || "");
        if (Number.isFinite(attrFs) && attrFs > 0) { found = attrFs; break; }
        const st = String(cur.getAttribute?.("style") || "");
        const m = st.match(/font-size\s*:\s*([0-9.]+)/i);
        if (m) {
          const parsed = parseFloat(m[1]);
          if (Number.isFinite(parsed) && parsed > 0) { found = parsed; break; }
        }
        if (cur === svgEl) break;
        cur = cur.parentElement || cur.parentNode;
      }
      if (found >= 6 && found < minFs) minFs = found;
    }
    if (!hasText) return 0;
    return Number.isFinite(minFs) ? minFs : 14;
  }
  function computeResponsiveSvgMetrics(svgEl, kind) {
    let vbW = 0, vbH = 0;
    const vb = (svgEl?.getAttribute?.("viewBox") || "").trim().split(/[\s,]+/).map(Number);
    if (vb.length === 4 && Number.isFinite(vb[2]) && vb[2] > 0) {
      vbW = vb[2];
      if (Number.isFinite(vb[3]) && vb[3] > 0) vbH = vb[3];
    }
    if (!vbW) {
      const aw = parseFloat(svgEl?.getAttribute?.("width") || "");
      if (Number.isFinite(aw) && aw > 0) vbW = aw;
    }
    if (!vbW) return { natW: 0, minW: 0, vbH: 0 };
    const natW = Math.ceil(vbW);
    let minScale = 0;
    if (kind === "mermaid") {
      minScale = 0.93;
    } else {
      const minFs = extractSvgMinFontSize(svgEl);
      if (minFs > 0) {
        minScale = Math.min(1, Math.max(0.65, 10.5 / minFs));
      }
    }
    const minW = minScale > 0 ? Math.min(natW, Math.ceil(vbW * minScale)) : 0;
    return { natW, minW, vbH: Math.ceil(vbH) };
  }
  function applyResponsiveSvgSizing(svgEl, kind = "svg") {
    if (!svgEl) return;
    const { natW, minW, vbH } = computeResponsiveSvgMetrics(svgEl, kind);
    svgEl.removeAttribute?.("height");
    svgEl.removeAttribute?.("width");
    const maxW = (kind === "svg" && natW > 0 && vbH > 0)
      ? Math.max(minW, Math.ceil((560 * natW) / vbH))
      : 0;
    if (svgEl.dataset) {
      if (natW > 0) svgEl.dataset.rvNatW = String(natW);
      else delete svgEl.dataset.rvNatW;
      if (minW > 0) svgEl.dataset.rvMinW = String(minW);
      else delete svgEl.dataset.rvMinW;
      if (maxW > 0) svgEl.dataset.rvMaxW = String(maxW);
      else delete svgEl.dataset.rvMaxW;
    }
    if (svgEl.style) {
      if (natW > 0) {
        svgEl.style.setProperty?.("--rv-vb-w", natW + "px");
        svgEl.style.setProperty?.("--rv-min-w", minW + "px");
        if (kind === "svg") {
          if (maxW > 0) {
            svgEl.style.setProperty?.("--rv-max-w", maxW + "px");
            svgEl.style.width = minW > 0 ? `clamp(${minW}px, 100%, ${maxW}px)` : `min(100%, ${maxW}px)`;
          } else {
            svgEl.style.removeProperty?.("--rv-max-w");
            svgEl.style.width = minW > 0 ? `max(${minW}px, 100%)` : "100%";
          }
        } else {
          svgEl.style.removeProperty?.("--rv-max-w");
          svgEl.style.width = minW > 0 ? `clamp(${minW}px, 100%, ${natW}px)` : `min(100%, ${natW}px)`;
        }
        svgEl.style.maxWidth = "none";
      } else {
        svgEl.style.removeProperty?.("--rv-max-w");
        svgEl.style.width = "100%";
        svgEl.style.maxWidth = "100%";
      }
      svgEl.style.height = "auto";
    }
  }
  function syncRichStageScroll(card) {
    if (!card) return;
    const stage = card.querySelector?.(".rv-mermaid-stage, .rv-svg-stage");
    if (!stage) return;
    const clientW = stage.clientWidth || 0;
    const scrollW = stage.scrollWidth || 0;
    const scrollL = stage.scrollLeft || 0;
    const maxScroll = scrollW - clientW;
    const scrollable = maxScroll > 2;
    let effectiveRight = scrollW;
    if (scrollable && clientW > 0) {
      const svg = stage.querySelector?.("svg");
      if (svg && typeof svg.getBBox === "function") {
        try {
          const vb = (svg.getAttribute?.("viewBox") || "").trim().split(/[\s,]+/).map(Number);
          const sr = svg.getBoundingClientRect?.();
          if (vb.length === 4 && vb[2] > 0 && sr && sr.width > 0) {
            const bb = svg.getBBox();
            if (bb && bb.width > 0) {
              const scale = sr.width / vb[2];
              const paintedRight = Math.ceil((bb.x + bb.width - vb[0]) * scale);
              if (paintedRight > 0 && paintedRight < effectiveRight) effectiveRight = paintedRight;
            }
          }
        } catch {}
      }
    }
    const paintedFits = scrollable && scrollL === 0 && clientW > 0 && effectiveRight <= clientW + 2;
    const effectiveScrollable = scrollable && !paintedFits;
    const canScrollR = effectiveScrollable && scrollL < maxScroll - 4 && (scrollL + clientW) < effectiveRight - 4;
    card.classList?.toggle("is-painted-fit", paintedFits);
    card.classList?.toggle("is-scrollable", effectiveScrollable);
    card.classList?.toggle("can-scroll-l", effectiveScrollable && scrollL > 4);
    card.classList?.toggle("can-scroll-r", canScrollR);
    if (effectiveScrollable) {
      stage.setAttribute?.("tabindex", "0");
    } else {
      stage.removeAttribute?.("tabindex");
    }
  }
  const boundRvStageScrolls = new WeakSet();
  let rvStageRO = null;
  let _rvStagePending = new Set();
  let _rvStageRAF = 0;
  function scheduleRichStageSync(card) {
    if (!card) return;
    _rvStagePending.add(card);
    if (isLayoutGliding() || isAnyMobileSheetAnimating()) return;
    if (_rvStageRAF) return;
    const flush = () => {
      _rvStageRAF = 0;
      if (isLayoutGliding() || isAnyMobileSheetAnimating()) return;
      const batch = [..._rvStagePending];
      _rvStagePending.clear();
      for (const c of batch) if (c.isConnected) syncRichStageScroll(c);
    };
    if (typeof requestAnimationFrame === "function") _rvStageRAF = requestAnimationFrame(flush);
    else flush();
  }
  function bindRichStageScroll(card, stage) {
    if (!card || !stage) return;
    if (!boundRvStageScrolls.has(stage)) {
      boundRvStageScrolls.add(stage);
      stage.addEventListener?.("scroll", () => syncRichStageScroll(card), { passive: true });
      if (typeof ResizeObserver === "function") {
        if (!rvStageRO) {
          rvStageRO = new ResizeObserver((entries) => {
            for (const entry of entries) {
              const el = entry.target;
              const w = Math.round(entry.contentRect?.width ?? el?.clientWidth ?? 0);
              if (w <= 0) continue;
              if (el._roLastW === w) continue;
              el._roLastW = w;
              const c = el.closest?.(".rv-card");
              if (c) scheduleRichStageSync(c);
            }
          });
        }
        try { rvStageRO.observe(stage); } catch {}
      }
    }
    scheduleRichStageSync(card);
  }
  const rvMotionObservers = typeof WeakMap === "function" ? new WeakMap() : null;
  let rvDefaultMotionObserver = null;
  let rvReducedMotionMQ = null;
  try {
    rvReducedMotionMQ = typeof matchMedia === "function" ? matchMedia("(prefers-reduced-motion: reduce)") : null;
  } catch {}
  function syncSvgAnimState(card) {
    if (!card || card.dataset?.rvAnimated !== "1") return;
    const userPaused = !!card.classList?.contains("is-anim-paused");
    const offscreen = !!card.classList?.contains("is-offscreen");
    const reduced = prefersReducedMotion();
    const btn = card.querySelector?.("[data-rv-anim-toggle]");
    if (btn) {
      const icoPause = btn.querySelector?.(".ico-pause");
      const icoPlay = btn.querySelector?.(".ico-play");
      if (icoPause) icoPause.hidden = userPaused;
      if (icoPlay) icoPlay.hidden = !userPaused;
      const lbl = userPaused ? tx("rv.playMotion", "播放动效") : tx("rv.pauseMotion", "暂停动效");
      btn.title = lbl;
      btn.setAttribute("aria-label", lbl);
    }
    const svg = card.querySelector?.(".rv-svg-stage svg");
    if (svg) {
      try {
        if (userPaused || offscreen || reduced) svg.pauseAnimations?.();
        else svg.unpauseAnimations?.();
      } catch {}
    }
  }
  function getSvgMotionObserver(card) {
    if (typeof IntersectionObserver !== "function") return null;
    const scroller = card?.closest?.(".viewer, #fv-body, #rv-scroller, .mem-scroll, #v-memory") || null;
    const onEntries = (entries, io) => {
      for (const entry of entries) {
        const el = entry.target;
        if (el.isConnected === false) { io.unobserve(el); continue; }
        el.classList?.toggle("is-offscreen", !entry.isIntersecting);
        syncSvgAnimState(el);
      }
    };
    if (scroller && rvMotionObservers) {
      let obs = rvMotionObservers.get(scroller);
      if (!obs) {
        obs = new IntersectionObserver(onEntries, { root: scroller, rootMargin: "360px 0px" });
        rvMotionObservers.set(scroller, obs);
      }
      return obs;
    }
    if (!rvDefaultMotionObserver) {
      rvDefaultMotionObserver = new IntersectionObserver(onEntries, { rootMargin: "360px 0px" });
    }
    return rvDefaultMotionObserver;
  }
  function observeAnimatedSvg(card) {
    if (!card || card.dataset?.rvAnimated !== "1" || card.dataset.rvMotionWatched === "1") return;
    card.dataset.rvMotionWatched = "1";
    const obs = getSvgMotionObserver(card);
    if (obs) {
      try { obs.observe(card); } catch {}
    }
  }
  const rvRevealObservers = typeof WeakMap === "function" ? new WeakMap() : null;
  let rvDefaultRevealObserver = null;
  const rvRevealCallbacks = typeof WeakMap === "function" ? new WeakMap() : null;
  function getRichRevealObserver(card) {
    if (typeof IntersectionObserver !== "function" || !rvRevealCallbacks) return null;
    const scroller = card?.closest?.(".viewer, #fv-body, #rv-scroller, .mem-scroll, #v-memory") || null;
    const onEntries = (entries, io) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        io.unobserve(entry.target);
        const fn = rvRevealCallbacks.get(entry.target);
        if (fn) {
          rvRevealCallbacks.delete(entry.target);
          fn();
        }
      }
    };
    if (scroller && rvRevealObservers) {
      let obs = rvRevealObservers.get(scroller);
      if (!obs) {
        obs = new IntersectionObserver(onEntries, { root: scroller, rootMargin: "0px", threshold: 0 });
        rvRevealObservers.set(scroller, obs);
      }
      return obs;
    }
    if (!rvDefaultRevealObserver) {
      rvDefaultRevealObserver = new IntersectionObserver(onEntries, { rootMargin: "0px", threshold: 0 });
    }
    return rvDefaultRevealObserver;
  }
  function scheduleRichReveal(card, onReveal) {
    if (!card || !card.isConnected || typeof onReveal !== "function") return;
    if (card.dataset?.rvRevealed === "1" || prefersReducedMotion() || !__S.rvIOSeen || !rvRevealCallbacks || typeof IntersectionObserver !== "function") {
      onReveal();
      return;
    }
    rvRevealCallbacks.set(card, onReveal);
    const obs = getRichRevealObserver(card);
    if (obs) {
      try { obs.observe(card); return; } catch {}
    }
    rvRevealCallbacks.delete(card);
    onReveal();
  }
  function fadeOutAndRemoveEl(el, fallbackMs = 240) {
    if (!el || !el.isConnected) return;
    if (el.dataset?.rvFading === "1") return;
    if (el.dataset) el.dataset.rvFading = "1";
    if (prefersReducedMotion()) {
      el.remove?.();
      return;
    }
    el.classList?.add?.("is-fading");
    let removed = false;
    let onEnd = null;
    const finish = () => {
      if (removed) return;
      removed = true;
      clearTimeout(el._fadeTimer);
      el._fadeTimer = 0;
      if (onEnd) {
        el.removeEventListener?.("transitionend", onEnd);
        onEnd = null;
      }
      el.remove?.();
    };
    if (typeof el.addEventListener === "function") {
      onEnd = (ev) => {
        if (ev && ev.target !== el) return;
        finish();
      };
      el.addEventListener("transitionend", onEnd);
    }
    el._fadeTimer = setTimeout(finish, fallbackMs);
    if (typeof requestAnimationFrame === "function" && typeof el.getAnimations === "function") {
      requestAnimationFrame(() => {
        if (removed || !el.isConnected) return;
        try {
          const anims = el.getAnimations();
          if (!anims || anims.length === 0) finish();
        } catch {}
      });
    }
  }
  function armRichDiagramReveal(card, stage, opts = {}) {
    if (!card || !stage) return;
    const skip = !!(opts.noReveal || card.dataset?.rvRevealed === "1" || prefersReducedMotion());
    if (skip) {
      card.dataset.rvRevealed = "1";
      card.classList.remove("is-rv-pre-reveal", "is-rv-revealing");
      return;
    }
    const runReveal = () => {
      if (!card.isConnected) return;
      card.dataset.rvRevealed = "1";
      card.classList.remove("is-rv-pre-reveal");
      if (prefersReducedMotion()) return;
      card.classList.add("is-rv-revealing");
      const svgEl = stage.querySelector?.("svg");
      let done = false;
      const clean = (ev) => {
        if (ev && svgEl && ev.target !== svgEl) return;
        if (done) return;
        done = true;
        clearTimeout(card._rvRevealTimer);
        card._rvRevealTimer = 0;
        if (svgEl && card._rvRevealOnEnd) {
          svgEl.removeEventListener?.("animationend", card._rvRevealOnEnd);
          card._rvRevealOnEnd = null;
        }
        card.classList.remove("is-rv-revealing");
      };
      if (svgEl && card._rvRevealOnEnd) {
        svgEl.removeEventListener?.("animationend", card._rvRevealOnEnd);
      }
      card._rvRevealOnEnd = clean;
      svgEl?.addEventListener?.("animationend", clean);
      clearTimeout(card._rvRevealTimer);
      card._rvRevealTimer = setTimeout(clean, 280);
    };
    if (__S.rvIOSeen && rvRevealCallbacks && typeof IntersectionObserver === "function") {
      card.classList.add("is-rv-pre-reveal");
      scheduleRichReveal(card, runReveal);
    } else {
      runReveal();
    }
  }
  function applySanitizedSvg(card, entry, hash, opts = {}) {
    const stage = card.querySelector?.(".rv-svg-stage");
    if (!stage || !entry?.node) return;
    withCalicoStreamScrollAnchor(card, () => {
      const imported = typeof document?.importNode === "function"
        ? document.importNode(entry.node, true)
        : entry.node.cloneNode(true);
      applyResponsiveSvgSizing(imported, "svg");
      if (typeof stage.replaceChildren === "function") stage.replaceChildren(imported);
      else { stage.innerHTML = ""; stage.appendChild(imported); }
      stage.classList.toggle("is-light-canvas", !!entry.lightCanvas);
      card.dataset.rvRendered = `svg:${hash}`;
      card.dataset.rvLightCanvas = entry.lightCanvas ? "1" : "0";
      const animated = !!entry.animated;
      if (animated) card.dataset.rvAnimated = "1";
      else delete card.dataset.rvAnimated;
      card.classList.remove("is-pending", "is-fallback");
      card.classList.add("is-ready");
      armRichDiagramReveal(card, stage, opts);
      const animBtn = card.querySelector?.("[data-rv-anim-toggle]");
      if (animBtn) animBtn.hidden = !animated;
      const expandBtn = card.querySelector?.('[data-rv-expand="svg"]');
      if (expandBtn) expandBtn.hidden = false;
      const acts = card.querySelector?.(".rv-float-acts, .rv-bar");
      if (acts) acts.hidden = false;
      const showSource = card.dataset.rvMode === "source";
      stage.hidden = showSource;
      const srcEl = card.querySelector?.(".rv-source");
      if (srcEl) srcEl.hidden = !showSource;
      if (animated) {
        syncSvgAnimState(card);
        observeAnimatedSvg(card);
      }
      bindRichStageScroll(card, stage);
    });
  }
  function fallbackSvgCard(card) {
    withCalicoStreamScrollAnchor(card, () => {
      card.classList.remove("is-pending", "is-ready", "is-acts-open");
      card.classList.add("is-fallback");
      card.dataset.rvRendered = "fallback";
      const acts = card.querySelector?.(".rv-float-acts, .rv-bar");
      if (acts) acts.hidden = true;
      const stage = card.querySelector?.(".rv-svg-stage");
      if (stage) stage.hidden = true;
      const srcEl = card.querySelector?.(".rv-source");
      if (srcEl) srcEl.hidden = false;
    });
  }
  function renderSvgCard(card) {
    if (!card || card.dataset?.rvKind !== "svg") return;
    const hash = card.dataset.rvHash || "";
    const sig = `svg:${hash}`;
    if (card.dataset.rvRendered === sig || card.dataset.rvRendered === "fallback") return;
    let entry = svgSanitizedCache.get(hash);
    if (entry === undefined) {
      const code = (card.querySelector?.(".rv-source code")?.textContent || "").trim();
      entry = sanitizeSvgElement(code) || null;
      if (svgSanitizedCache.size >= SVG_CACHE_MAX) {
        const oldest = svgSanitizedCache.keys().next().value;
        if (oldest !== undefined) svgSanitizedCache.delete(oldest);
      }
      svgSanitizedCache.set(hash, entry);
    }
    if (!entry) { fallbackSvgCard(card); return; }
    applySanitizedSvg(card, entry, hash);
  }
  const htmlFileInflight = new Map();
  const htmlFileDeferredSizes = new Map();
  const HTML_FILE_CACHE_MAX = 40;
  const HTML_FILE_CACHE_TTL_MS = 60000;
  const HTML_LARGE_INLINE_BYTES = 512 * 1024;
  const htmlCardFrames = new Map();
  const htmlCardByEl = typeof WeakMap === "function" ? new WeakMap() : null;
  let mermaidLoadPromise = null;
  let mermaidQueue = Promise.resolve();
  let mermaidRenderSeq = 0;
  let mermaidInitTheme = "";
  let rvFrameSeq = 0;
  let rvLastTheme = "";

  function rvRandToken() {
    if (typeof crypto !== "undefined" && typeof crypto.getRandomValues === "function") {
      const a = new Uint32Array(2);
      crypto.getRandomValues(a);
      return a[0].toString(36) + a[1].toString(36);
    }
    return Math.random().toString(36).slice(2) + Date.now().toString(36);
  }
  function mermaidConfig(isDark) {
    const sans = '-apple-system, BlinkMacSystemFont, "Inter", "PingFang SC", "Hiragino Sans GB", "Segoe UI", sans-serif';
    const bgCol = isDark ? "#111113" : "#ffffff";
    const inkCol = isDark ? "#ededeb" : "#111111";
    const edgeInk = isDark ? "#9e9e98" : "#63635d";
    const nodeStroke = isDark ? "#363640" : "#cecec8";
    const clusterStroke = isDark ? "#2c2c34" : "#dcdcd8";
    const linkCol = isDark ? "#747480" : "#787872";
    const arrowCol = isDark ? "#9c9ca8" : "#3f3f3a";
    const actorLineCol = isDark ? "#2c2c34" : "#dcdcd6";
    return {
      startOnLoad: false,
      securityLevel: "strict",
      suppressErrorRendering: true,
      logLevel: 5,
      fontFamily: sans,
      htmlLabels: false,
      theme: "base",
      themeVariables: isDark ? {
        darkMode: true,
        background: "#111113",
        fontFamily: sans,
        fontSize: "14px",
        primaryColor: "#1c1c21",
        primaryTextColor: "#ededeb",
        primaryBorderColor: "#363640",
        secondaryColor: "#222228",
        secondaryTextColor: "#ededeb",
        secondaryBorderColor: "#40404c",
        tertiaryColor: "#151518",
        tertiaryTextColor: "#ededeb",
        tertiaryBorderColor: "#2c2c34",
        lineColor: "#747480",
        textColor: "#ededeb",
        mainBkg: "#1c1c21",
        nodeBorder: "#363640",
        clusterBkg: "#151518",
        clusterBorder: "#2c2c34",
        defaultLinkColor: "#747480",
        titleColor: "#ededeb",
        edgeLabelBackground: "#111113",
        actorBkg: "#202026",
        actorBorder: "#40404c",
        actorTextColor: "#ededeb",
        actorLineColor: "#2c2c34",
        signalColor: "#9c9ca8",
        signalTextColor: "#ededeb",
        labelBoxBkgColor: "#151518",
        labelBoxBorderColor: "#2c2c34",
        labelTextColor: "#ededeb",
        loopTextColor: "#9e9e98",
        noteBkgColor: "#18181d",
        noteBorderColor: "#32323b",
        noteTextColor: "#ededeb",
        activationBkgColor: "#26262f",
        activationBorderColor: "#555562",
        sequenceNumberColor: "#111113",
        pie1: "#dcdcd9", pie2: "#a8a8a3", pie3: "#76767a", pie4: "#4d4d55", pie5: "#34343b", pie6: "#232329",
        pieStrokeColor: "#111113", pieStrokeWidth: "1px", pieOpacity: "0.95",
        pieSectionTextColor: "#111113", pieTitleTextColor: "#ededeb", pieLegendTextColor: "#c8c8c3",
        cScale0: "#1c1c21", cScale1: "#222228", cScale2: "#292932", cScale3: "#34343f",
        cScaleLabel0: "#ededeb", cScaleLabel1: "#ededeb", cScaleLabel2: "#ededeb", cScaleLabel3: "#ededeb",
      } : {
        darkMode: false,
        background: "#ffffff",
        fontFamily: sans,
        fontSize: "14px",
        primaryColor: "#ffffff",
        primaryTextColor: "#111111",
        primaryBorderColor: "#cecec8",
        secondaryColor: "#f5f5f3",
        secondaryTextColor: "#111111",
        secondaryBorderColor: "#b8b8b0",
        tertiaryColor: "#f7f7f6",
        tertiaryTextColor: "#111111",
        tertiaryBorderColor: "#dcdcd8",
        lineColor: "#787872",
        textColor: "#111111",
        mainBkg: "#ffffff",
        nodeBorder: "#cecec8",
        clusterBkg: "#f7f7f6",
        clusterBorder: "#dcdcd8",
        defaultLinkColor: "#787872",
        titleColor: "#111111",
        edgeLabelBackground: "#ffffff",
        actorBkg: "#f4f4f2",
        actorBorder: "#b8b8b0",
        actorTextColor: "#111111",
        actorLineColor: "#dcdcd6",
        signalColor: "#3f3f3a",
        signalTextColor: "#111111",
        labelBoxBkgColor: "#ffffff",
        labelBoxBorderColor: "#dcdcd8",
        labelTextColor: "#111111",
        loopTextColor: "#63635d",
        noteBkgColor: "#f7f7f5",
        noteBorderColor: "#dcdcd6",
        noteTextColor: "#111111",
        activationBkgColor: "#efefec",
        activationBorderColor: "#a8a8a0",
        sequenceNumberColor: "#ffffff",
        pie1: "#27272a", pie2: "#52525b", pie3: "#8e8e88", pie4: "#bdbdb7", pie5: "#dcdcd8", pie6: "#efefed",
        pieStrokeColor: "#ffffff", pieStrokeWidth: "1px", pieOpacity: "0.95",
        pieSectionTextColor: "#ffffff", pieTitleTextColor: "#111111", pieLegendTextColor: "#3f3f46",
        cScale0: "#ffffff", cScale1: "#f5f5f3", cScale2: "#ecece8", cScale3: "#dcdcd8",
        cScaleLabel0: "#111111", cScaleLabel1: "#111111", cScaleLabel2: "#111111", cScaleLabel3: "#111111",
      },
      themeCSS: [
        `:where(svg) { background: transparent; }`,
        `:where(.node rect, .node circle, .node ellipse, .node polygon, .node path, rect.actor, .note) { stroke: ${nodeStroke}; stroke-width: 1px; }`,
        `:where(.node rect, rect.actor, .note) { rx: 8px; ry: 8px; }`,
        `:where(.cluster rect) { stroke: ${clusterStroke}; stroke-width: 1px; stroke-dasharray: 4 3; rx: 10px; ry: 10px; }`,
        `:where(.flowchart-link, .edgePath path, .messageLine0, .messageLine1) { stroke: ${linkCol}; stroke-width: 1.25px; }`,
        `:where(.arrowheadPath, .marker) { fill: ${arrowCol}; stroke: ${arrowCol}; }`,
        `:where(.actor-line) { stroke: ${actorLineCol}; stroke-width: 1px; stroke-dasharray: 3 3; }`,
        `:where(.nodeLabel, .label, .node text, .node tspan, text.actor > tspan) { font-weight: 500; font-size: 14px; fill: ${inkCol}; }`,
        `:where(.edgeLabel, .edgeLabel p, .edgeLabel text, .edgeLabel tspan, .messageText) { font-weight: 400; font-size: 12.5px; color: ${edgeInk}; fill: ${edgeInk}; }`,
        `:where(.edgeLabel rect, .labelBkg) { fill: ${bgCol}; opacity: 1; rx: 4px; ry: 4px; }`,
        `:where(.cluster-label .nodeLabel, .cluster-label text, .cluster-label tspan) { font-weight: 500; font-size: 12px; color: ${edgeInk}; fill: ${edgeInk}; }`,
      ].join("\n"),
      flowchart: { htmlLabels: false, curve: "basis", padding: 12, nodeSpacing: 24, rankSpacing: 36, useMaxWidth: false },
      sequence: { useMaxWidth: false, diagramMarginX: 12, diagramMarginY: 10, boxMargin: 10, actorMargin: 40, messageMargin: 32, mirrorActors: false },
      gantt: { useMaxWidth: false },
      er: { useMaxWidth: false },
      state: { useMaxWidth: false },
      class: { useMaxWidth: false },
    };
  }
  function loadMermaid() {
    const existing = typeof mermaid !== "undefined" ? mermaid : globalThis.mermaid;
    if (existing && typeof existing.render === "function") return Promise.resolve(existing);
    if (mermaidLoadPromise) return mermaidLoadPromise;
    if (typeof document === "undefined" || !document.head) return Promise.reject(new Error("mermaid DOM unavailable"));
    mermaidLoadPromise = new Promise((resolve, reject) => {
      const s = document.createElement("script");
      s.src = RV_MERMAID_SCRIPT;
      s.async = true;
      s.onload = () => {
        const m = typeof mermaid !== "undefined" ? mermaid : globalThis.mermaid;
        if (m && typeof m.render === "function") resolve(m);
        else { mermaidLoadPromise = null; reject(new Error("mermaid unavailable")); }
      };
      s.onerror = () => {
        mermaidLoadPromise = null;
        reject(new Error("mermaid script load failed"));
      };
      document.head.appendChild(s);
    });
    return mermaidLoadPromise;
  }
  function isMobileMermaidViewport() {
    return typeof innerWidth === "number" && innerWidth <= 760;
  }
  function mermaidLayoutKey() {
    return isMobileMermaidViewport() ? "m" : "d";
  }
  function rewriteMermaidLrToTd(code) {
    const lines = String(code || "").split("\n");
    let inFrontmatter = false;
    for (let i = 0; i < lines.length; i++) {
      const trimmed = lines[i].trim();
      if (i === 0 && trimmed === "---") { inFrontmatter = true; continue; }
      if (inFrontmatter) { if (trimmed === "---") inFrontmatter = false; continue; }
      if (!trimmed || trimmed.startsWith("%%")) continue;
      const m = lines[i].match(/^(\s*(?:flowchart|graph)\s+)LR(\b.*)$/i);
      if (!m) return null;
      lines[i] = m[1] + "TD" + m[2];
      return lines.join("\n");
    }
    return null;
  }
  function extractSvgViewBoxWidth(svgHtml) {
    const s = String(svgHtml || "");
    const m = s.match(/\bviewBox\s*=\s*["']\s*[-+0-9.eE]+[\s,]+[-+0-9.eE]+[\s,]+([-+0-9.eE]+)[\s,]+[-+0-9.eE]+\s*["']/i);
    if (m) {
      const w = parseFloat(m[1]);
      if (Number.isFinite(w) && w > 0) return w;
    }
    const wm = s.match(/<svg\b[^>]*\bwidth\s*=\s*["']\s*([0-9.]+)(?:px)?\s*["']/i);
    if (wm) {
      const w = parseFloat(wm[1]);
      if (Number.isFinite(w) && w > 0) return w;
    }
    return 0;
  }
  function applyMermaidSvg(card, svg, themeKey, hash, layoutKey = mermaidLayoutKey(), opts = {}) {
    const stage = card.querySelector?.(".rv-mermaid-stage");
    if (!stage) return;
    withCalicoStreamScrollAnchor(card, () => {
      stage.innerHTML = svg;
      const svgEl = stage.querySelector?.("svg");
      if (svgEl) {
        applyResponsiveSvgSizing(svgEl, "mermaid");
        for (const rect of svgEl.querySelectorAll?.(".node rect, rect.actor, .cluster rect") || []) {
          const w = parseFloat(rect.getAttribute?.("width") || "0");
          const h = parseFloat(rect.getAttribute?.("height") || "0");
          if ((!w || w >= 18) && (!h || h >= 18)) {
            const r = rect.closest?.(".cluster") ? "10" : "8";
            rect.setAttribute?.("rx", r);
            rect.setAttribute?.("ry", r);
          }
        }
      }
      stage.style.minHeight = "";
      card.dataset.rvRendered = `${themeKey}:${layoutKey}:${hash}`;
      card.dataset.rvTheme = themeKey;
      card.dataset.rvLayout = layoutKey;
      card.classList.remove("is-pending", "is-fallback");
      card.classList.add("is-ready");
      armRichDiagramReveal(card, stage, opts);
      const expandBtn = card.querySelector?.('[data-rv-expand="mermaid"]');
      if (expandBtn) expandBtn.hidden = false;
      const acts = card.querySelector?.(".rv-float-acts, .rv-bar");
      if (acts) acts.hidden = false;
      const showSource = card.dataset.rvMode === "source";
      stage.hidden = showSource;
      const srcEl = card.querySelector?.(".rv-source");
      if (srcEl) srcEl.hidden = !showSource;
      if (!showSource) {
        const mh = Math.round(stage.offsetHeight || 0);
        if (mh > 40) rememberRvHeight(card, mh);
      }
      bindRichStageScroll(card, stage);
    });
  }
  function fallbackMermaidCard(card) {
    withCalicoStreamScrollAnchor(card, () => {
      card.classList.remove("is-pending", "is-ready", "is-acts-open");
      card.classList.add("is-fallback");
      card.dataset.rvRendered = "fallback";
      const acts = card.querySelector?.(".rv-float-acts, .rv-bar");
      if (acts) acts.hidden = true;
      const stage = card.querySelector?.(".rv-mermaid-stage");
      if (stage) { stage.hidden = true; stage.style.minHeight = ""; }
      const srcEl = card.querySelector?.(".rv-source");
      if (srcEl) srcEl.hidden = false;
    });
  }
  function renderMermaidCard(card, opts = {}) {
    if (!card || card.dataset?.rvKind !== "mermaid") return;
    const hash = card.dataset.rvHash || "";
    const themeKey = currentVisualTheme();
    const layoutKey = mermaidLayoutKey();
    const cacheKey = `${themeKey}:${layoutKey}:${hash}`;
    if (!opts.force && card.dataset.rvRendered === cacheKey) return;
    if (!opts.force && card.dataset.rvRendered === "fallback") return;
    const cachedSvg = mermaidSvgCache.get(cacheKey);
    if (cachedSvg) {
      applyMermaidSvg(card, cachedSvg, themeKey, hash, layoutKey, opts);
      return;
    }
    if (card.dataset.rvRendering === cacheKey) return;
    const code = (card.querySelector?.(".rv-source code")?.textContent || "").trim();
    if (!code) { fallbackMermaidCard(card); return; }
    card.dataset.rvRendering = cacheKey;
    const stage = card.querySelector?.(".rv-mermaid-stage");
    if (stage && card.classList.contains("is-ready")) {
      const h = stage.offsetHeight || 0;
      if (h > 40) stage.style.minHeight = h + "px";
    }
    mermaidQueue = mermaidQueue.then(async () => {
      if (!card.isConnected) return;
      const curTheme = currentVisualTheme();
      const curLayout = mermaidLayoutKey();
      const curKey = `${curTheme}:${curLayout}:${hash}`;
      const hitNow = mermaidSvgCache.get(curKey);
      if (hitNow) {
        applyMermaidSvg(card, hitNow, curTheme, hash, curLayout, opts);
        return;
      }
      let m;
      try {
        m = await loadMermaid();
      } catch {
        if (card.isConnected) fallbackMermaidCard(card);
        return;
      }
      if (!card.isConnected) return;
      if (mermaidInitTheme !== curTheme) {
        m.initialize(mermaidConfig(curTheme === "dark"));
        mermaidInitTheme = curTheme;
      }
      const rid = `calico-mmd-${++mermaidRenderSeq}`;
      let ridTd = "";
      let tempHost = null;
      const cleanMermaidId = (id) => {
        if (!id) return;
        document.getElementById?.("d" + id)?.remove?.();
        const sEl = document.getElementById?.(id);
        if (sEl && !sEl.closest?.(".rv-mermaid-stage")) sEl.remove?.();
      };
      try {
        if (typeof m.parse === "function") {
          const valid = await m.parse(code, { suppressErrors: true });
          if (valid === false) {
            if (card.isConnected) fallbackMermaidCard(card);
            return;
          }
        }
        if (typeof document?.createElement === "function" && document.body) {
          tempHost = document.createElement("div");
          tempHost.style.cssText = "position:fixed;left:-99999px;top:0;width:820px;visibility:hidden;pointer-events:none;";
          document.body.appendChild(tempHost);
        }
        const res = await m.render(rid, code, tempHost || undefined);
        let svg = typeof res === "string" ? res : (res?.svg || "");
        cleanMermaidId(rid);
        if (!svg || !svg.includes("<svg")) {
          if (card.isConnected) fallbackMermaidCard(card);
          return;
        }
        if (curLayout === "m") {
          const tdCode = rewriteMermaidLrToTd(code);
          if (tdCode) {
            const lrW = extractSvgViewBoxWidth(svg);
            const containerW = (stage?.clientWidth > 0 ? stage.clientWidth : 0) || Math.max(280, (typeof innerWidth === "number" ? innerWidth : 390) - 34);
            if (lrW > containerW * 1.25) {
              try {
                ridTd = `calico-mmd-${++mermaidRenderSeq}`;
                const tdRes = await m.render(ridTd, tdCode, tempHost || undefined);
                const tdSvg = typeof tdRes === "string" ? tdRes : (tdRes?.svg || "");
                cleanMermaidId(ridTd);
                if (tdSvg && tdSvg.includes("<svg")) {
                  const tdW = extractSvgViewBoxWidth(tdSvg);
                  if (tdW > 0 && tdW < lrW * 0.9) svg = tdSvg;
                }
              } catch {}
            }
          }
        }
        if (tempHost) { tempHost.remove(); tempHost = null; }
        if (mermaidSvgCache.size >= MERMAID_CACHE_MAX) {
          const oldest = mermaidSvgCache.keys().next().value;
          if (oldest !== undefined) mermaidSvgCache.delete(oldest);
        }
        mermaidSvgCache.set(curKey, svg);
        if (card.isConnected) applyMermaidSvg(card, svg, curTheme, hash, curLayout, opts);
      } catch {
        if (card.isConnected) fallbackMermaidCard(card);
      } finally {
        if (card.dataset.rvRendering === cacheKey) delete card.dataset.rvRendering;
        if (tempHost) tempHost.remove();
        cleanMermaidId(rid);
        cleanMermaidId(ridTd);
        if (typeof requestAnimationFrame === "function") {
          await new Promise((r) => requestAnimationFrame(r));
        }
      }
    });
  }
  function fmtHtmlCardSize(bytes) {
    const n = Number(bytes) || 0;
    if (n >= 1048576) return (n / 1048576).toFixed(1) + " MB";
    if (n >= 1024) return Math.round(n / 1024) + " KB";
    return n > 0 ? n + " B" : "";
  }
  function rememberDeferredHtmlSize(path, size) {
    if (!path || !(size > 0)) return;
    if (htmlFileDeferredSizes.size >= 64 && !htmlFileDeferredSizes.has(path)) {
      const oldest = htmlFileDeferredSizes.keys().next().value;
      if (oldest !== undefined) htmlFileDeferredSizes.delete(oldest);
    }
    htmlFileDeferredSizes.set(path, size);
  }
  function deferLargeHtmlCard(card, stage, title, size) {
    if (!card || !stage) return;
    const hash = card.dataset?.rvHash || "";
    const szText = fmtHtmlCardSize(size);
    const actLabel = tx("rv.htmlTapPreview", "点击加载预览");
    card.classList.remove("is-pending", "is-error", "is-ready");
    card.classList.add("is-deferred");
    card.dataset.rvDeferredHash = hash;
    if (size > 0) card.dataset.rvDeferredSize = String(size);
    delete card.dataset.rvMounting;
    if (stage.style) stage.style.height = "";
    const infoHtml = `<span class="rv-html-defer-ico" aria-hidden="true">${ICON_RV_VISUAL}</span>`
      + `<span class="rv-html-defer-name">${esc(title)}</span>`
      + (szText ? `<span class="rv-html-defer-sep" aria-hidden="true">·</span><span class="rv-html-defer-size">${esc(szText)}</span>` : "");
    stage.innerHTML = `<button type="button" class="rv-html-defer" data-rv-load-html aria-label="${esc(tx("rv.htmlTapPreviewAria", "加载 {name} 的内联预览", { name: title }))}"><span class="rv-html-defer-meta">${infoHtml}</span><span class="rv-html-defer-act">${esc(actLabel)}</span></button>`;
  }
  async function getCachedHtmlFile(path, opts = null) {
    const maxAutoBytes = opts && opts.maxAutoBytes > 0 ? opts.maxAutoBytes : 0;
    const now = Date.now();
    const hit = htmlFileCache.get(path);
    if (hit && now - hit.at < HTML_FILE_CACHE_TTL_MS) return hit.data;
    const inflightKey = (maxAutoBytes > 0 ? "auto:" : "full:") + path;
    let p = htmlFileInflight.get(inflightKey);
    if (!p) {
      p = fetchHtmlFile(path, fileTries(), "", maxAutoBytes > 0 ? { maxAutoBytes } : null).then((data) => {
        htmlFileInflight.delete(inflightKey);
        if (data?.deferred) {
          rememberDeferredHtmlSize(path, data.size);
          return data;
        }
        if (data && typeof data.htmlText === "string") {
          if (htmlFileCache.size >= HTML_FILE_CACHE_MAX) {
            const oldest = htmlFileCache.keys().next().value;
            if (oldest !== undefined) htmlFileCache.delete(oldest);
          }
          htmlFileCache.set(path, { data, at: Date.now() });
        }
        return data;
      }).catch((err) => {
        htmlFileInflight.delete(inflightKey);
        throw err;
      });
      htmlFileInflight.set(inflightKey, p);
    }
    return p;
  }
  function disposeHtmlCardRec(rec) {
    if (!rec) return;
    rec.detach?.();
    clearTimeout(rec.revealFallbackTimer);
    clearTimeout(rec.heightRevealTimer);
    clearTimeout(rec.settleTimer);
    if (rec.raf1 && typeof cancelAnimationFrame === "function") cancelAnimationFrame(rec.raf1);
    if (rec.raf2 && typeof cancelAnimationFrame === "function") cancelAnimationFrame(rec.raf2);
    rec.revealFallbackTimer = rec.heightRevealTimer = rec.settleTimer = rec.raf1 = rec.raf2 = 0;
    if (rec.frameId) htmlCardFrames.delete(rec.frameId);
    _pendingHtmlCardHeights.delete(rec);
    if (rec.card && htmlCardByEl?.get(rec.card) === rec) htmlCardByEl.delete(rec.card);
  }
  function disposeHtmlCard(card) {
    if (!card) return;
    cancelHtmlDwellTimer(card);
    card._rvMountSeq = (card._rvMountSeq || 0) + 1;
    if (card.dataset) delete card.dataset.rvMounting;
    rvRevealCallbacks?.delete(card);
    const rec = htmlCardByEl?.get(card);
    if (rec) {
      disposeHtmlCardRec(rec);
      return;
    }
    for (const [, r] of htmlCardFrames) {
      if (r?.card === card) disposeHtmlCardRec(r);
    }
  }
  function hasMountedHtmlCardIn(root) {
    if (!root || !htmlCardFrames.size) return false;
    for (const rec of htmlCardFrames.values()) {
      const c = rec?.card;
      if (c && c.isConnected !== false && (root === c || root.contains?.(c))) return true;
    }
    return false;
  }
  function pruneDisconnectedHtmlFrames() {
    for (const [id, rec] of [...htmlCardFrames.entries()]) {
      if (!rec?.iframe?.isConnected) {
        htmlCardFrames.delete(id);
        disposeHtmlCardRec(rec);
      }
    }
  }
  async function mountHtmlCard(card, opts = null) {
    if (!card) return;
    const kind = card.dataset?.rvKind;
    if (kind !== "html-file" && kind !== "html-code") return;
    const force = !!(opts && opts.force);
    const hash = card.dataset.rvHash || "";
    const stage = card.querySelector?.("[data-rv-stage]");
    if (!stage) return;
    const existingFrame = stage.querySelector?.("iframe") || null;
    if (card.dataset.rvMountedHash === hash && existingFrame) {
      const keepSk = !card.classList?.contains("is-ready");
      let keptSk = false;
      for (const ch of [...(stage.children || [])]) {
        if (ch === existingFrame) continue;
        if (keepSk && !keptSk && ch.classList?.contains("rv-html-skeleton")) { keptSk = true; continue; }
        ch.remove?.();
      }
      return;
    }
    if (!force && card.dataset.rvDeferredHash === hash && card.classList?.contains("is-deferred")) return;
    if (card.dataset.rvMounting === hash) return;
    const hKey = rvHeightKey(card);
    const prevH = hKey ? rvHeightCache.get(hKey) : 0;
    if (prevH && !stage.style.height) stage.style.height = prevH + "px";

    disposeHtmlCard(card);
    if (force && card.classList?.contains("is-deferred")) {
      card.classList.remove("is-deferred");
      card.classList.add("is-pending");
      delete card.dataset.rvDeferredHash;
      delete card.dataset.rvDeferredSize;
      stage.innerHTML = `<div class="rv-html-skeleton" aria-hidden="true"><span>${esc(kind === "html-file" ? tx("file.snapLoading", "加载预览中…") : tx("rv.htmlLoading", "渲染卡片中…"))}</span></div>`;
    }
    const mountSeq = (card._rvMountSeq = (card._rvMountSeq || 0) + 1);
    card.dataset.rvMounting = hash;
    const allowDefer = !force && card.dataset.rvRevealed !== "1";
    // A reply uses the project review frame, including its network and navigation restrictions.
    const machine = card.dataset.outputMachine;
    const output = kind === "html-file" && machine !== undefined;
    let rawHtml = "";
    let title = card.dataset.rvTitle || tx("file.htmlPreviewTitle", "HTML 预览");
    if (kind === "html-file") {
      const path = card.dataset.rvPath || "";
      title = baseFileName(path);
      if (allowDefer && !output) {
        const knownDef = htmlFileDeferredSizes.get(path);
        if (knownDef > HTML_LARGE_INLINE_BYTES) {
          deferLargeHtmlCard(card, stage, title, knownDef);
          return;
        }
        const hit = htmlFileCache.get(path);
        const hitSize = hit && Date.now() - hit.at < HTML_FILE_CACHE_TTL_MS
          ? Math.max(hit.data?.size || 0, hit.data?.htmlText?.length || 0)
          : 0;
        if (hitSize > HTML_LARGE_INLINE_BYTES) {
          rememberDeferredHtmlSize(path, hitSize);
          deferLargeHtmlCard(card, stage, title, hitSize);
          return;
        }
      }
      try {
        // A reply belongs to one machine. Never reuse another session's path-only cache.
        const limits = allowDefer ? { maxAutoBytes: HTML_LARGE_INLINE_BYTES } : null;
        const hf = output ? await fetchHtmlFile(path, [machine], EXACT_QS, limits) : await getCachedHtmlFile(path, limits);
        if (!card.isConnected || card._rvMountSeq !== mountSeq) {
          if (card.dataset.rvMounting === hash) delete card.dataset.rvMounting;
          return;
        }
        if (hf?.deferred) {
          deferLargeHtmlCard(card, stage, title, hf.size);
          return;
        }
        if (!hf || typeof hf.htmlText !== "string") {
          withCalicoStreamScrollAnchor(card, () => {
            card.classList.remove("is-pending");
            card.classList.add("is-error");
            const missing = output ? tx("rv.htmlOutputMissing", "未找到这个 HTML 文件，可点击下方标题重试。")
              : tx("rv.htmlNotFound", "未找到这个 HTML 文件，可点下方「在抽屉打开」重试。");
            stage.innerHTML = `<div class="rv-html-err">${esc(missing)}</div>`;
            stage.style.height = "auto";
          });
          delete card.dataset.rvMounting;
          return;
        }
        const fileSize = Math.max(hf.size || 0, hf.htmlText.length);
        if (allowDefer && fileSize > HTML_LARGE_INLINE_BYTES) {
          if (!output) rememberDeferredHtmlSize(path, fileSize);
          deferLargeHtmlCard(card, stage, title, fileSize);
          return;
        }
        rawHtml = hf.htmlText;
      } catch (err) {
        if (!card.isConnected || card._rvMountSeq !== mountSeq) {
          if (card.dataset.rvMounting === hash) delete card.dataset.rvMounting;
          return;
        }
        withCalicoStreamScrollAnchor(card, () => {
          card.classList.remove("is-pending");
          card.classList.add("is-error");
          stage.innerHTML = `<div class="rv-html-err">${esc(err?.message || tx("rv.htmlLoadErr", "加载 HTML 预览失败"))}</div>`;
          stage.style.height = "auto";
        });
        delete card.dataset.rvMounting;
        return;
      }
    } else {
      rawHtml = card.querySelector?.(".rv-source code")?.textContent || "";
      if (allowDefer && rawHtml.length > HTML_LARGE_INLINE_BYTES) {
        deferLargeHtmlCard(card, stage, title, rawHtml.length);
        return;
      }
    }
    if (!card.isConnected || card._rvMountSeq !== mountSeq) {
      if (card.dataset.rvMounting === hash) delete card.dataset.rvMounting;
      return;
    }
    pruneDisconnectedHtmlFrames();
    const frameId = `rvf-${++rvFrameSeq}`;
    const token = rvRandToken();
    const curTheme = currentVisualTheme();
    const instantReveal = card.dataset.rvRevealed === "1" || prefersReducedMotion();
    const iframe = document.createElement("iframe");
    iframe.className = instantReveal ? "rv-html-frame is-loading is-settled" : "rv-html-frame is-loading";
    iframe.setAttribute("sandbox", HTML_SANDBOX_ATTR);
    iframe.setAttribute("referrerpolicy", "no-referrer");
    iframe.setAttribute("allow", "focus-without-user-activation 'none'");
    iframe.setAttribute("title", title);
    if (iframe.style) iframe.style.colorScheme = curTheme;
    const pinnedOrigin = typeof Origin === "function" ? new Origin() : null;
    let keptSk = false;
    for (const ch of [...(stage.children || [])]) {
      if (!instantReveal && !keptSk && ch.classList?.contains("rv-html-skeleton")) { keptSk = true; continue; }
      ch.remove?.();
    }
    stage.appendChild(iframe);

    let frameArmed = instantReveal || typeof requestAnimationFrame !== "function";
    let pendingReveal = false;
    let revealScheduled = false;
    let revealed = false;

    const removeAllSkels = () => {
      for (const ch of [...(stage.children || [])]) {
        if (ch !== iframe && ch.classList?.contains("rv-html-skeleton")) ch.remove?.();
      }
    };
    const settleFrame = () => {
      clearTimeout(rec.settleTimer);
      rec.settleTimer = 0;
      if (card._rvMountSeq !== mountSeq || !iframe.isConnected) return;
      iframe.classList.add("is-settled");
      removeAllSkels();
    };
    const finishReveal = () => {
      if (revealed || card._rvMountSeq !== mountSeq) return;
      if (!card.isConnected || !iframe.isConnected) return;
      revealed = true;
      clearTimeout(rec.revealFallbackTimer);
      rec.revealFallbackTimer = 0;
      clearTimeout(rec.heightRevealTimer);
      rec.heightRevealTimer = 0;
      rec.revealed = true;
      card.dataset.rvRevealed = "1";
      card.classList.remove("is-pending", "is-error");
      card.classList.add("is-ready");
      iframe.classList.remove("is-loading");
      iframe.classList.add("is-loaded");
      if (instantReveal) {
        settleFrame();
        return;
      }
      const sk = stage.querySelector?.(".rv-html-skeleton");
      if (sk) fadeOutAndRemoveEl(sk, 220);
      if (typeof iframe.addEventListener === "function") {
        const onEnd = (ev) => {
          if (ev && ev.target !== iframe) return;
          iframe.removeEventListener?.("transitionend", onEnd);
          settleFrame();
        };
        iframe.addEventListener("transitionend", onEnd);
      }
      rec.settleTimer = setTimeout(settleFrame, 260);
    };
    const triggerReveal = () => {
      if (revealed || revealScheduled || card._rvMountSeq !== mountSeq) return;
      revealScheduled = true;
      clearTimeout(rec.revealFallbackTimer);
      rec.revealFallbackTimer = 0;
      clearTimeout(rec.heightRevealTimer);
      rec.heightRevealTimer = 0;
      if (!frameArmed) {
        pendingReveal = true;
        return;
      }
      scheduleRichReveal(card, finishReveal);
    };
    const rec = {
      frameId, iframe, card, stage, hash, token,
      pinnedOrigin, originPinned: false,
      updates: 0, lastH: prevH || 0,
      revealed: false,
      triggerReveal,
      heightRevealTimer: 0,
      revealFallbackTimer: 0,
      settleTimer: 0,
      raf1: 0,
      raf2: 0,
    };
    htmlCardFrames.set(frameId, rec);
    htmlCardByEl?.set(card, rec);
    if (!frameArmed) {
      rec.raf1 = requestAnimationFrame(() => {
        rec.raf1 = 0;
        if (card._rvMountSeq !== mountSeq) return;
        frameArmed = true;
        if (pendingReveal && !revealed && card.isConnected) {
          pendingReveal = false;
          rec.raf2 = requestAnimationFrame(() => {
            rec.raf2 = 0;
            if (!revealed && card._rvMountSeq === mountSeq && card.isConnected) scheduleRichReveal(card, finishReveal);
          });
        }
      });
    }
    iframe.addEventListener?.("load", () => {
      if (card._rvMountSeq !== mountSeq || !iframe.isConnected) return;
      const liveTheme = currentVisualTheme();
      if (iframe.style) iframe.style.colorScheme = liveTheme;
      try { iframe.contentWindow?.postMessage({ type: "calico-theme", theme: liveTheme }, "*"); } catch {}
      triggerReveal();
    });
    rec.revealFallbackTimer = setTimeout(() => {
      rec.revealFallbackTimer = 0;
      triggerReveal();
    }, 2400);
    const srcdoc = buildSandboxedCardSrcdoc(rawHtml, {
      frameId, token,
      isFragment: kind === "html-code", fit: output,
      isDark: curTheme === "dark",
    });
    if (output) rec.detach = porReplyFrame(rec, srcdoc);
    else iframe.srcdoc = srcdoc;
    card.dataset.rvMountedHash = hash;
    delete card.dataset.rvMounting;
  }
  function isCoarseRvPointer() {
    try {
      if (typeof matchMedia === "function" && matchMedia("(pointer: coarse)").matches) return true;
    } catch {}
    return typeof innerWidth === "number" && innerWidth <= 760;
  }
  function closeOtherRvFloatActs(exceptCard) {
    for (const open of document.querySelectorAll?.(".rv-card.is-acts-open") || []) {
      if (open !== exceptCard) open.classList.remove("is-acts-open");
    }
  }
  const _pendingHtmlCardHeights = new Map();
  function applyHtmlCardHeight(rec, clamped, opts = {}) {
    if (!rec?.iframe?.isConnected || !rec.stage) return;
    withCalicoStreamScrollAnchor(rec.card, () => {
      rec.lastH = clamped;
      rec.stage.style.height = clamped + "px";
      rememberRvHeight(rec.card, clamped);
    }, { skipStick: !!opts.skipStick });
  }
  function handleRichCardMessage(ev) {
    const data = ev?.data;
    if (!data || typeof data !== "object") return;
    const isBridge = data.type === "calico:card-height";
    const isCardTap = data.type === "calico:card-tap";
    const isUserResize = data.type === "calico:resize";
    if (!isBridge && !isCardTap && !isUserResize) return;
    let rec = null;
    if ((isBridge || isCardTap) && typeof data.id === "string") {
      rec = htmlCardFrames.get(data.id) || null;
      if (!rec || data.token !== rec.token) return;
    } else if (isUserResize) {
      for (const r of htmlCardFrames.values()) {
        if (r?.iframe?.contentWindow && ev.source === r.iframe.contentWindow) { rec = r; break; }
      }
    }
    if (!rec || !rec.iframe?.isConnected || !rec.iframe.contentWindow || ev.source !== rec.iframe.contentWindow) return;
    if (typeof Origin === "function" && typeof Origin.from === "function") {
      try {
        const senderOrigin = Origin.from(ev);
        if (!rec.originPinned) {
          rec.pinnedOrigin = senderOrigin;
          rec.originPinned = true;
        } else if (!senderOrigin.isSameOrigin(rec.pinnedOrigin)) {
          return;
        }
      } catch {
      }
    }
    if (isCardTap) {
      if (isCoarseRvPointer() && rec.card) {
        const next = !rec.card.classList.contains("is-acts-open");
        closeOtherRvFloatActs(next ? rec.card : null);
        rec.card.classList.toggle("is-acts-open", next);
      }
      return;
    }
    const rawH = Number(data.height);
    if (!Number.isFinite(rawH) || rawH <= 0) return;
    if (rec.stage?.hidden || rec.card?.dataset?.rvMode === "source" || rec.card?.closest?.(".is-parked, .is-layout-parked")) return;
    if (!rec.revealed && !rec.heightRevealTimer && typeof rec.triggerReveal === "function") {
      rec.heightRevealTimer = setTimeout(() => {
        rec.heightRevealTimer = 0;
        rec.triggerReveal();
      }, 220);
    }
    if (rec.updates >= 24) return;
    if (isBridge && rec.fit && !rec.fit(data)) return;
    const maxH = rvHeightMax(rec.card);
    const clamped = Math.round(Math.max(64, Math.min(maxH, rawH * (rec.scale || 1) + 2)));
    if (Math.abs(clamped - (rec.lastH || 0)) < 4) return;
    rec.updates++;
    if (isLayoutGliding()) {
      _pendingHtmlCardHeights.set(rec, clamped);
      return;
    }
    applyHtmlCardHeight(rec, clamped);
  }
  if (typeof addEventListener === "function") {
    addEventListener("message", handleRichCardMessage);
  }

  function flushRichVisuals() {
    if (_rvStagePending.size) {
      if (_rvStageRAF && typeof cancelAnimationFrame === "function") { cancelAnimationFrame(_rvStageRAF); _rvStageRAF = 0; }
      const batch = [..._rvStagePending];
      _rvStagePending.clear();
      for (const c of batch) if (c.isConnected) syncRichStageScroll(c);
    }
    if (_pendingHtmlCardHeights.size) {
      const entries = [..._pendingHtmlCardHeights.entries()];
      _pendingHtmlCardHeights.clear();
      for (const [rec, h] of entries) applyHtmlCardHeight(rec, h, { skipStick: true });
    }
  }
  // Carry an already painted card to its replacement, or reuse a diagram
  // from a previous render before scheduling the observer.
  function restoreDiagram(card, prev) {
    const { rvKind: kind, rvHash: hash = "" } = card.dataset;
    if (kind === "mermaid") {
      const theme = currentVisualTheme(), layout = mermaidLayoutKey();
      const key = `${theme}:${layout}:${hash}`, svg = mermaidSvgCache.get(key);
      if (!svg || (!prev && card.dataset.rvRendered === key)) return false;
      applyMermaidSvg(card, svg, theme, hash, layout, { noReveal: !!prev });
    } else {
      const entry = svgSanitizedCache.get(hash);
      if (!entry || (!prev && card.dataset.rvRendered === `svg:${hash}`)) return false;
      if (prev?.classList?.contains("is-anim-paused")) card.classList.add("is-anim-paused");
      applySanitizedSvg(card, entry, hash, { noReveal: !!prev });
    }
    return true;
  }
  function renderRichCard(card) {
    const kind = card.dataset?.rvKind;
    if (kind === "mermaid") renderMermaidCard(card);
    else if (kind === "svg") renderSvgCard(card);
    else if (kind === "html-file" || kind === "html-code") mountHtmlCard(card);
  }
  let rvThemeMermaidRAF = 0;
  function isRichCardHiddenOrParked(card) {
    if (!card) return true;
    return !!card.closest?.(".is-parked, .is-layout-parked, [hidden]");
  }
  function flushVisibleMermaidTheme() {
    rvThemeMermaidRAF = 0;
    const liveTheme = currentVisualTheme();
    for (const card of document.querySelectorAll?.(".rv-mermaid.is-ready") || []) {
      if (card.dataset?.rvTheme !== liveTheme && !isRichCardHiddenOrParked(card)) {
        renderMermaidCard(card, { force: true, noReveal: true });
      }
    }
  }
  function onRichVisualThemeChange() {
    const nextTheme = currentVisualTheme();
    if (nextTheme === rvLastTheme) return;
    rvLastTheme = nextTheme;
    if (typeof requestAnimationFrame === "function") {
      if (rvThemeMermaidRAF) cancelAnimationFrame(rvThemeMermaidRAF);
      rvThemeMermaidRAF = requestAnimationFrame(flushVisibleMermaidTheme);
    } else {
      flushVisibleMermaidTheme();
    }
    pruneDisconnectedHtmlFrames();
    for (const rec of htmlCardFrames.values()) {
      if (isRichCardHiddenOrParked(rec.card)) continue;
      if (rec.iframe?.style) rec.iframe.style.colorScheme = nextTheme;
      try {
        rec.iframe?.contentWindow?.postMessage({ type: "calico-theme", theme: nextTheme }, "*");
      } catch {}
    }
    for (const frame of document.querySelectorAll?.("iframe.fv-html-sandbox") || []) {
      if (isRichCardHiddenOrParked(frame)) continue;
      if (frame?.style) frame.style.colorScheme = nextTheme;
      try {
        frame.contentWindow?.postMessage({ type: "calico-theme", theme: nextTheme }, "*");
      } catch {}
    }
  }
  function syncHtmlCardsOnShow(root) {
    pruneDisconnectedHtmlFrames();
    const liveTheme = currentVisualTheme();
    const scope = root && typeof root.querySelectorAll === "function" ? root : document;
    for (const card of scope.querySelectorAll?.(".rv-mermaid.is-ready") || []) {
      if (card.dataset?.rvTheme !== liveTheme && !isRichCardHiddenOrParked(card)) {
        renderMermaidCard(card, { force: true, noReveal: true });
      }
    }
    for (const rec of htmlCardFrames.values()) {
      if (root && rec.card && typeof root.contains === "function" && !root.contains(rec.card)) continue;
      if (rec.iframe?.style) rec.iframe.style.colorScheme = liveTheme;
      if (rec.revealed && rec.stage) {
        for (const ch of [...(rec.stage.children || [])]) {
          if (ch !== rec.iframe && ch.classList?.contains("rv-html-skeleton")) ch.remove?.();
        }
        rec.iframe?.classList?.add("is-settled");
      }
      if (!rec.stage?.hidden && rec.card?.dataset?.rvMode !== "source") {
        try { rec.iframe?.contentWindow?.postMessage({ type: "calico-theme", theme: liveTheme }, "*"); } catch {}
      }
    }
  }
  function onRichVisualViewportChange() {
    const nextLayout = mermaidLayoutKey();
    for (const card of document.querySelectorAll?.(".rv-mermaid.is-ready") || []) {
      if (card.dataset?.rvLayout !== nextLayout) renderMermaidCard(card, { force: true, noReveal: true });
    }
    pruneDisconnectedHtmlFrames();
    for (const rec of htmlCardFrames.values()) {
      const maxH = rvHeightMax(rec.card);
      if (rec.lastH > maxH) applyHtmlCardHeight(rec, maxH, { skipStick: true });
    }
  }
  if (typeof addEventListener === "function") {
    rvLastTheme = currentVisualTheme();
    addEventListener("calico:theme", onRichVisualThemeChange);
  }
  darkMQ?.addEventListener?.("change", onRichVisualThemeChange);
  rvReducedMotionMQ?.addEventListener?.("change", () => {
    for (const card of document.querySelectorAll?.('.rv-svg[data-rv-animated="1"]') || []) {
      syncSvgAnimState(card);
    }
  });
  try {
    const rvMobileMQ = typeof matchMedia === "function" ? matchMedia("(max-width: 760px)") : null;
    rvMobileMQ?.addEventListener?.("change", onRichVisualViewportChange);
  } catch {}
  document.addEventListener?.("click", (ev) => {
    const animBtn = ev.target?.closest?.("[data-rv-anim-toggle]");
    if (animBtn) {
      const card = animBtn.closest(".rv-svg");
      if (card) {
        ev.preventDefault();
        card.classList.toggle("is-anim-paused");
        syncSvgAnimState(card);
      }
      return;
    }
    const expandBtn = ev.target?.closest?.('[data-rv-expand="mermaid"], [data-rv-expand="svg"]');
    const stageClick = !expandBtn ? ev.target?.closest?.(".rv-mermaid.is-ready .rv-mermaid-stage, .rv-svg.is-ready .rv-svg-stage") : null;
    if (expandBtn || stageClick) {
      const card = (expandBtn || stageClick).closest(".rv-mermaid, .rv-svg");
      const isSvgCard = card?.dataset?.rvKind === "svg";
      const svgEl = card?.querySelector?.(isSvgCard ? ".rv-svg-stage svg" : ".rv-mermaid-stage svg");
      if (svgEl) {
        ev.preventDefault();
        closeOtherRvFloatActs(null);
        cancelParkedSuperTimer();
        openLightbox([{
          svgNode: svgEl.cloneNode(true),
          svgHtml: svgEl.outerHTML,
          lightCanvas: isSvgCard && card.dataset.rvLightCanvas === "1",
          title: isSvgCard ? tx("rv.svgChart", "SVG 图表") : tx("rv.mermaidChart", "Mermaid 图表"),
          alt: isSvgCard ? tx("rv.svgChart", "SVG 图表") : tx("rv.mermaidChart", "Mermaid 图表"),
          dlName: isSvgCard ? "diagram.svg" : "mermaid-diagram.svg",
        }], 0);
      }
      return;
    }
    if (!ev.target?.closest?.(".rv-card")) {
      closeOtherRvFloatActs(null);
    }
    const loadHtmlBtn = ev.target?.closest?.("[data-rv-load-html]");
    if (loadHtmlBtn) {
      const card = loadHtmlBtn.closest(".rv-html-card");
      if (card) {
        ev.preventDefault();
        mountHtmlCard(card, { force: true });
      }
      return;
    }
  });

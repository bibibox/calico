  // Snapshot markup is untrusted. Only the isolated srcdoc below runs it. Annotate real
  // start tags with their UTF-16 source offsets, skipping comments, quoted attributes
  // and raw text. The source itself, not a message from the page, supplies the locator.
  // Keep whitespace inside the lookahead so the match cannot backtrack
  // over spaces after "=" and misclassify a valid CSP as a redirect.
  const porOtherDirective = /(?<=[\s/"'])http-equiv\s*=(?!\s*(?:"\s*content-security-policy\s*"|'\s*content-security-policy\s*'|content-security-policy(?=[\s/>]|$)))/i;
  function porMarkup(text, mark = true) {
    const tags = new Map(), pieces = [], start = /<!--|<([a-z][\w:.-]*)(?=[\s/>])/ig;
    let last = 0, m;
    while ((m = start.exec(text))) {
      if (!m[1]) {
        // HTML also accepts abrupt <!--> and <!---> endings, and --!>.
        if (text.startsWith(">", start.lastIndex)) start.lastIndex++;
        else if (text.startsWith("->", start.lastIndex)) start.lastIndex += 2;
        else {
          const close = /--!?>/g;
          close.lastIndex = start.lastIndex;
          if (!close.exec(text)) break;
          start.lastIndex = close.lastIndex;
        }
        continue;
      }
      let quote = "", i = start.lastIndex;
      for (; i < text.length; i++) {
        const ch = text[i];
        if (quote) { if (ch === quote) quote = ""; }
        else if (ch === "'" || ch === '"') quote = ch;
        else if (ch === ">") break;
      }
      if (i === text.length) break;
      const tag = m[1].toLowerCase();
      if (/^(script|style|title|textarea|xmp|iframe|noembed|noframes)$/.test(tag)) {
        const close = new RegExp("</" + tag + "\\s*>", "ig");
        close.lastIndex = i + 1;
        if (!close.exec(text)) break;
        start.lastIndex = close.lastIndex;
        continue;
      }
      // Skip refresh directives (including entity-encoded attribute values)
      // without shifting any source offsets. Preserve restrictive CSP tags.
      if (tag === "meta" && porOtherDirective.test(text.slice(start.lastIndex, i))) {
        pieces.push(text.slice(last, m.index));
        last = i + 1;
      }
      if (mark && tag.length <= 60 && !/^(html|body|head|meta|link|base|br)$/.test(tag)) {
        pieces.push(text.slice(last, start.lastIndex), ` data-calico-src="${m.index}"`);
        last = start.lastIndex;
        const attr = text.slice(last, Math.min(i, last + 512));
        const id = /\sid\s*=\s*(?:"([^"]+)"|'([^']+)'|([^\s>]+))/i.exec(attr);
        const name = id && (id[1] || id[2] || id[3]);
        const label = name ? "#" + name : text.slice(i + 1, i + 201).split("<")[0].trim() || attr.trim();
        tags.set(m.index, { tag, offset: m.index, label: label.replace(/\s+/g, " ").slice(0, 100) });
      }
      start.lastIndex = i + 1;
    }
    pieces.push(text.slice(last));
    return { html: pieces.join(""), tags };
  }

  // Ambiguous or missing elements never silently jump to another element. Point
  // and rectangle notes keep their original coordinates on the original document.
  function porLocate(anchor, tags, original) {
    if (!anchor.tag) return original ? anchor : null;
    if (original) return tags.get(anchor.offset)?.tag === anchor.tag ? anchor : null;
    if (!anchor.label) return null;
    let match;
    for (const entry of tags.values()) {
      if (entry.tag !== anchor.tag || entry.label !== anchor.label) continue;
      if (match) return null;
      match = entry;
    }
    return match ? { ...anchor, ...match } : null;
  }

  // Runs before any page scripts. A private port carries geometry and pin numbers
  // only. The frame never receives the drafts, session identity or send capability.
  function porBridge(annotate) {
    const preventDefault = Function.prototype.call.bind(Event.prototype.preventDefault);
    const channel = new MessageChannel(), port = channel.port1;
    parent.postMessage("calico:review", "*", [channel.port2]);
    const tell = port.postMessage.bind(port);
    // The sandbox restricts the parent, not self-navigation. Stop ordinary
    // links and cancel navigations where supported. In other browsers tell
    // the host to discard the document as soon as the original leaves.
    addEventListener("click", (e) => {
      const a = e.target?.closest?.("a[href],area[href]");
      if (a && !a.getAttribute("href").startsWith("#")) preventDefault(e);
    }, true);
    window.navigation?.addEventListener("navigate", (e) => {
      if (!e.hashChange && e.cancelable) preventDefault(e);
    });
    addEventListener("pagehide", () => tell({ navigated: true }), { capture: true, once: true });
    if (!annotate) return;
    let tool = "", pins = [], start = null, highlight, layer, toolStyle;
    const dims = () => [Math.max(innerWidth, document.documentElement.scrollWidth), Math.max(innerHeight, document.documentElement.scrollHeight)];
    const xy = (e) => {
      const [w, h] = dims();
      return { x: Math.max(0, Math.min(1, (scrollX + e.clientX) / w)), y: Math.max(0, Math.min(1, (scrollY + e.clientY) / h)) };
    };
    const elem = (e) => e.target?.closest?.("[data-calico-src]");
    const style = (el, rules) => { el.style.cssText = rules; return el; };
    const box = (x, y, w, h) => `position:fixed;left:${x}px;top:${y}px;width:${w}px;height:${h}px;box-sizing:border-box;pointer-events:none;`;
    function draw() {
      if (!layer) return;
      layer.replaceChildren();
      const [w, h] = dims();
      const missing = [], counts = new Map();
      for (const p of pins) {
        let x = p.x * w - scrollX, y = p.y * h - scrollY;
        if (p.tag) {
          const el = document.querySelector(`[data-calico-src="${p.offset}"]`);
          if (!el || !el.getClientRects().length) { missing.push(p.i); continue; }
          const r = el.getBoundingClientRect();
          x = r.left >= 16 ? r.left - 3 : Math.min(innerWidth - 16, r.right + 3);
          y = r.top >= 16 ? r.top - 3 : r.top + Math.min(16, r.height);
          // Current notes are first. Lay subsequent pins along the edge, so
          // a relocated note on the same element never covers the first pin.
          const n = counts.get(p.offset) || 0, left = Math.max(0, Math.floor((x - 12) / 25));
          counts.set(p.offset, n + 1);
          x += 25 * (n <= left ? -n : n - left);
        }
        if (p.w && p.h) layer.append(style(document.createElement("div"), box(x, y, p.w * w, p.h * h) + "background:#ffb13730;border:2px solid #cc7600"));
        const pin = style(document.createElement("button"), `all:initial;${box(x - 11, y - 11, 24, 24)}background:#ffd477;border:2px solid white;box-shadow:0 1px 5px #0005;border-radius:50%;color:#321900;cursor:pointer;text-align:center;font:bold 12px/20px system-ui;pointer-events:auto`);
        if (tool) pin.style.pointerEvents = "none";
        pin.style.zIndex = 300 - p.i;
        pin.textContent = p.i + 1;
        pin.onclick = () => tell({ pin: p.i });
        layer.append(pin);
      }
      tell({ missing });
    }
    addEventListener("DOMContentLoaded", () => {
      const host = style(document.createElement("div"), "all:initial;position:fixed;inset:0;overflow:hidden;z-index:2147483647;pointer-events:none");
      const shadow = host.attachShadow({ mode: "closed" });
      highlight = document.createElement("div");
      layer = document.createElement("div");
      shadow.append(highlight, layer);
      document.documentElement.append(host);
      new ResizeObserver(draw).observe(document.documentElement);
      draw();
    });
    let drawing = false;
    const redraw = () => { if (!drawing) requestAnimationFrame(() => { drawing = false; draw(); }); drawing = true; };
    addEventListener("scroll", redraw, true);
    addEventListener("resize", redraw);
    addEventListener("load", redraw);
    port.onmessage = ({ data: d }) => {
      if (d.pins) { pins = d.pins; draw(); }
      if (d.tool !== undefined) {
        tool = d.tool;
        start = null;
        if (highlight) highlight.style.cssText = "";
        if (tool) {
          getSelection()?.removeAllRanges();
          const style = document.createElement("style");
          style.textContent = "*{cursor:crosshair!important;user-select:none!important;-webkit-user-select:none!important}" + (tool === "area" ? "*{touch-action:none!important}" : "");
          document.head.append(style);
          toolStyle?.remove();
          toolStyle = style;
        } else toolStyle?.remove();
        redraw();
      }
      if (d.focus) {
        const p = d.focus;
        if (p.tag) document.querySelector(`[data-calico-src="${p.offset}"]`)?.scrollIntoView({ block: "center" });
        else scrollTo(p.x * dims()[0] - innerWidth / 2, p.y * dims()[1] - innerHeight / 2);
      }
    };
    addEventListener("pointerdown", (e) => {
      if (!e.isTrusted || !tool || !e.isPrimary || e.button) return;
      start = { ...xy(e), left: e.clientX, top: e.clientY, offset: elem(e)?.getAttribute("data-calico-src") };
      preventDefault(e);
      e.stopImmediatePropagation();
      if (tool === "area") document.documentElement.setPointerCapture(e.pointerId);
    }, true);
    addEventListener("pointermove", (e) => {
      if (!tool || !highlight) return;
      const x = e.clientX, y = e.clientY, r = elem(e)?.getBoundingClientRect();
      const rect = tool === "area" && start ? box(Math.min(x, start.left), Math.min(y, start.top), Math.abs(x - start.left), Math.abs(y - start.top))
        : tool === "element" && r ? box(r.left, r.top, r.width, r.height) : box(x - 4, y - 4, 8, 8);
      highlight.style.cssText = rect + "border:2px solid #cf7900;background:#ffb13733";
    }, true);
    addEventListener("selectstart", (e) => { if (tool) preventDefault(e); }, true);
    addEventListener("pointercancel", () => { start = null; }, true);
    addEventListener("pointerup", (e) => {
      if (!e.isTrusted || !start || !tool || !e.isPrimary) return;
      e.stopImmediatePropagation();
      const end = xy(e), rect = tool === "area";
      const x = rect ? Math.min(start.x, end.x) : start.x, y = rect ? Math.min(start.y, end.y) : start.y;
      tell({ pick: { x, y, w: rect ? Math.abs(end.x - start.x) : 0, h: rect ? Math.abs(end.y - start.y) : 0,
        offset: tool === "element" && start.offset != null ? Number(start.offset) : null } });
      start = null;
    }, true);
    addEventListener("click", (e) => {
      if (tool) { preventDefault(e); e.stopImmediatePropagation(); }
    }, true);
  }

  function porFrame(frame, html, onPort) {
    frame.setAttribute("sandbox", "allow-scripts");
    frame.setAttribute("referrerpolicy", "no-referrer");
    frame.setAttribute("credentialless", "");
    const csp = "default-src 'none'; img-src data: blob:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; font-src data:; base-uri 'none'; form-action 'none'";
    let loaded = false, stopped = false, port;
    const host = frame.ownerDocument?.defaultView;
    const detach = () => {
      host?.removeEventListener("message", listen);
      frame.removeEventListener?.("load", onLoad);
      port?.close();
    };
    const stop = () => {
      if (stopped) return;
      stopped = true;
      detach();
      frame.setAttribute("sandbox", "");
      frame.srcdoc = "<!doctype html><meta charset=utf-8><p>" + esc(tx("review.redirect", "快照尝试跳转，已停止预览。")) + "</p>";
    };
    const onLoad = () => {
      if (loaded) stop();
      loaded = true;
    };
    const listen = (e) => {
      if (e.source !== frame.contentWindow || e.data !== "calico:review" || !e.ports[0]) return;
      host.removeEventListener("message", listen);
      port = e.ports[0];
      port.addEventListener("message", (m) => { if (m.data?.navigated) stop(); });
      port.start();
      onPort?.(port);
    };
    // Malformed end tags and foreign elements can fool the source scanner.
    // Use inert template content to report detected redirects. Never
    // attach these nodes to the live document.
    if (/<meta[\s/>]/i.test(html)) {
      if (!onPort) html = porMarkup(html, false).html;
      if (porOtherDirective.test(html)) {
        const template = frame.ownerDocument.createElement("template");
        template.innerHTML = html;
        for (const meta of template.content.querySelectorAll("meta[http-equiv]")) {
          if (meta.getAttribute("http-equiv").trim().toLowerCase() === "refresh") { stop(); return detach; }
        }
        // Fragment parsing differs from srcdoc (e.g. col and noscript).
        // Defang every remaining non-CSP name in this preview only. An
        // entity renders as a dash in text but stays literal in a name.
        html = html.replace(new RegExp(porOtherDirective.source, "gi"), (name) => name.replace("-", "&#45;"));
      }
    }
    host?.addEventListener("message", listen);
    if (!onPort && host) setTimeout(() => host.removeEventListener("message", listen), 10000);
    frame.addEventListener?.("load", onLoad);
    frame.srcdoc = `<!doctype html><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="${csp}">`
      + `<script>(${porBridge.toString()})(${!!onPort});<\/script>` + html;
    return detach;
  }

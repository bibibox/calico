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
  function porBridge(annotate, live, key = "") {
    const preventDefault = Function.prototype.call.bind(Event.prototype.preventDefault);
    const channel = new MessageChannel(), port = channel.port1;
    parent.postMessage("calico:review" + key, "*", [channel.port2]);
    const tell = port.postMessage.bind(port);
    // The sandbox restricts the parent, not self-navigation. Stop ordinary
    // links and cancel navigations where supported. In other browsers tell
    // the host to discard the document as soon as the original leaves.
    addEventListener("click", (e) => {
      const a = e.target?.closest?.("a[href],area[href]"), href = a?.getAttribute("href").trim();
      if (!a || href.startsWith("#")) return;
      // The page to use keeps its place: a web link gets a tab of its own, and a download is one.
      if (live && /^(https?:)?\/\//i.test(href)) {
        a.setAttribute("target", "_blank");
        a.setAttribute("rel", "noopener noreferrer");
      } else if (!live || !a.hasAttribute("download")) preventDefault(e);
    }, true);
    window.navigation?.addEventListener("navigate", (e) => {
      if (!e.hashChange && e.cancelable && !(live && e.downloadRequest != null)) preventDefault(e);
    });
    addEventListener("pagehide", (e) => { if (e.isTrusted) tell({ navigated: true, used: !!navigator.userActivation?.hasBeenActive }); }, true);
    // A form the page doesn't handle itself has nowhere to go, and would only start the page over.
    if (live) addEventListener("submit", (e) => {
      const kind = e.submitter?.getAttribute("formmethod") || e.target.getAttribute("method");
      if (e.target.getAttribute("target") !== "_blank" && !/^dialog$/i.test(kind)) preventDefault(e);
    });
    if (!annotate) return;
    let tool = "", pins = [], start = null, host, highlight, layer, toolStyle;
    const dims = () => [Math.max(innerWidth, document.documentElement.scrollWidth), Math.max(innerHeight, document.documentElement.scrollHeight)];
    const xy = (e) => {
      const [w, h] = dims();
      return { x: Math.max(0, Math.min(1, (scrollX + e.clientX) / w)), y: Math.max(0, Math.min(1, (scrollY + e.clientY) / h)) };
    };
    const elem = (e) => e.target?.closest?.("[data-calico-src]");
    // The "note" tool (07n) has no modes: a click takes the element under it, or the spot on a bare part of the
    // page, and a mouse drag an area. A button or a small icon counts as one element.
    const unit = (t) => {
      const icon = t.closest("svg");
      return t.closest("button") || (icon?.getBoundingClientRect().width <= 48 ? icon : t);
    };
    const bare = (el) => {
      if (el === document.documentElement || el === document.body) return true;
      const r = el.getBoundingClientRect(), empty = el.localName === "div" && !el.textContent.trim();
      return (el.childElementCount > 0 || empty) && r.width >= innerWidth * 0.8 && r.height >= innerHeight * 0.8;
    };
    const dragged = (e) => e.pointerType !== "touch" && Math.hypot(e.clientX - start.left, e.clientY - start.top) > 6;
    const rectOf = (e) => ({ left: Math.min(e.clientX, start.left), top: Math.min(e.clientY, start.top),
      width: Math.abs(e.clientX - start.left), height: Math.abs(e.clientY - start.top) });
    // The element an area is drawn around: the one that covers most of it and least besides.
    const around = (r) => {
      let best = null, most = 0;
      for (const el of document.querySelectorAll("[data-calico-src]")) {
        const b = el.getBoundingClientRect();
        const w = Math.min(b.right, r.left + r.width) - Math.max(b.left, r.left), h = Math.min(b.bottom, r.top + r.height) - Math.max(b.top, r.top);
        const share = w > 0 && h > 0 ? w * h / (r.width * r.height + b.width * b.height - w * h) : 0;
        if (share > most) { most = share; best = el; }
      }
      return best;
    };
    function note(e) {
      const area = dragged(e) && rectOf(e), spot = !area && bare(start.el);
      const el = area ? around(area) : spot ? null : start.el, src = el?.closest("[data-calico-src]");
      const r = area || (spot ? { left: start.left, top: start.top, width: 0, height: 0 } : el.getBoundingClientRect());
      const end = xy(e);
      tell({ pick: { area: !!area, x: Math.min(start.x, end.x), y: Math.min(start.y, end.y),
        w: area ? Math.abs(end.x - start.x) : 0, h: area ? Math.abs(end.y - start.y) : 0,
        offset: src ? Number(src.getAttribute("data-calico-src")) : null, own: src === el, tag: el?.localName || "",
        text: (el?.innerText || el?.textContent || el?.getAttribute("aria-label") || el?.getAttribute("alt") || "").trim().slice(0, 200),
        box: [r.left, r.top, r.width, r.height], width: innerWidth } });
    }
    const style = (el, rules) => { el.style.cssText = rules; return el; };
    const box = (x, y, w, h) => `position:fixed;left:${x}px;top:${y}px;width:${w}px;height:${h}px;box-sizing:border-box;pointer-events:none;`;
    function draw() {
      if (!layer) return;
      layer.replaceChildren();
      const [w, h] = dims();
      const missing = [], counts = new Map();
      for (const p of pins) {
        let x = p.x * w - scrollX, y = p.y * h - scrollY;
        const all = p.tag ? document.querySelectorAll(`[data-calico-src="${p.offset}"]`) : [];
        // Copies a script made of one element share its source: only the point tells them apart.
        if (p.tag && all.length < 2) {
          const el = all[0];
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
        if (p.w && p.h) layer.append(style(document.createElement("div"), box(x, y, p.w * w, p.h * h) + "background:#ffb13714;border:2px solid #cc7600"));
        const pin = style(document.createElement("button"), `all:initial;${box(x - 11, y - 11, 24, 24)}background:#ffd477;border:2px solid white;box-shadow:0 1px 5px #0005;border-radius:50%;color:#321900;cursor:pointer;text-align:center;font:bold 12px/20px system-ui;pointer-events:auto`);
        if (tool && tool !== "note") pin.style.pointerEvents = "none";
        pin.style.zIndex = 300 - p.i;
        pin.textContent = p.i + 1;
        pin.onclick = () => { const b = pin.getBoundingClientRect(); tell({ pin: p.i, box: [b.left, b.top, b.width, b.height] }); };
        layer.append(pin);
      }
      tell({ missing });
    }
    addEventListener("DOMContentLoaded", () => {
      host = style(document.createElement("div"), "all:initial;position:fixed;inset:0;overflow:hidden;z-index:2147483647;pointer-events:none");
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
    // The page itself can show another part of it.
    addEventListener("click", () => setTimeout(redraw, 50));
    addEventListener("transitionend", redraw);
    addEventListener("keydown", (e) => {
      if (!e.isTrusted || e.key !== "Escape" || e.isComposing || e.keyCode === 229) return;
      if (tool === "note") {
        preventDefault(e);
        tell({ escape: true });
      } else if (!tool) {
        // The page's own first: a dialog or a popover the key closes, or whatever the page changes on it.
        let own = !!document.querySelector("dialog[open]");
        try { own ||= [...document.querySelectorAll(":popover-open")].some((el) => el.popover !== "manual"); } catch {}
        const watch = new MutationObserver((list) => {
          own ||= list.some((m) => m.type !== "attributes" || m.target.getAttribute(m.attributeName) !== m.oldValue);
        });
        watch.observe(document, { subtree: true, childList: true, attributeOldValue: true });
        setTimeout(() => {
          watch.disconnect();
          if (!own && !e.defaultPrevented) tell({ escape: true });
        });
      }
    }, true);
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
        if (document.readyState === "loading") return addEventListener("DOMContentLoaded", () => port.onmessage({ data: { focus: d.focus } }), { once: true });
        const p = d.focus;
        if (p.tag) document.querySelector(`[data-calico-src="${p.offset}"]`)?.scrollIntoView({ block: "center" });
        else scrollTo(p.x * dims()[0] - innerWidth / 2, p.y * dims()[1] - innerHeight / 2);
      }
    };
    addEventListener("pointerdown", (e) => {
      if (!e.isTrusted || !tool || !e.isPrimary || e.button || e.target === host) return;
      start = { el: tool === "note" ? unit(e.target) : null, ...xy(e), left: e.clientX, top: e.clientY, offset: elem(e)?.getAttribute("data-calico-src") };
      preventDefault(e);
      e.stopImmediatePropagation();
      if (tool === "area" || tool === "note" && e.pointerType !== "touch") document.documentElement.setPointerCapture(e.pointerId);
    }, true);
    addEventListener("pointermove", (e) => {
      if (!tool || !highlight || e.target === host || tool === "note" && e.pointerType === "touch") return;
      const x = e.clientX, y = e.clientY;
      if (tool === "note") {
        const el = start ? start.el : unit(e.target);
        const b = start && dragged(e) ? rectOf(e) : bare(el) ? { left: x - 4, top: y - 4, width: 8, height: 8 } : el.getBoundingClientRect();
        highlight.style.cssText = box(b.left, b.top, b.width, b.height) + "border:2px solid #cf7900;background:#ffb13733";
        return;
      }
      const r = elem(e)?.getBoundingClientRect();
      const rect = tool === "area" && start ? box(Math.min(x, start.left), Math.min(y, start.top), Math.abs(x - start.left), Math.abs(y - start.top))
        : tool === "element" && r ? box(r.left, r.top, r.width, r.height) : box(x - 4, y - 4, 8, 8);
      highlight.style.cssText = rect + "border:2px solid #cf7900;background:#ffb13733";
    }, true);
    addEventListener("selectstart", (e) => { if (tool) preventDefault(e); }, true);
    addEventListener("pointercancel", () => { start = null; }, true);
    addEventListener("pointerup", (e) => {
      if (!e.isTrusted || !start || !tool || !e.isPrimary) return;
      e.stopImmediatePropagation();
      if (tool === "note") {
        note(e);
        start = null;
        return;
      }
      const end = xy(e), rect = tool === "area";
      const x = rect ? Math.min(start.x, end.x) : start.x, y = rect ? Math.min(start.y, end.y) : start.y;
      tell({ pick: { x, y, w: rect ? Math.abs(end.x - start.x) : 0, h: rect ? Math.abs(end.y - start.y) : 0,
        offset: tool === "element" && start.offset != null ? Number(start.offset) : null } });
      start = null;
    }, true);
    addEventListener("click", (e) => {
      if (tool && e.target !== host) { preventDefault(e); e.stopImmediatePropagation(); }
    }, true);
  }

  // live: the file to use, as its own preview shows it, with what it loads from elsewhere. Where a saved snapshot
  // stops for good once its page leaves, this one is shown afresh, and onPort gets the new page's port.
  function porFrame(frame, html, onPort, live = false) {
    frame.setAttribute("sandbox", live ? HTML_SANDBOX_ATTR : "allow-scripts");
    frame.setAttribute("referrerpolicy", "no-referrer");
    frame.setAttribute("credentialless", "");
    const csp = "default-src 'none'; img-src data: blob:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; font-src data:; base-uri 'none'; form-action 'none'";
    let loaded = false, stopped = false, port, key = "", shown = 0, depth = 0, left = 0;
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
      frame.srcdoc = "<!doctype html><meta charset=utf-8><p>" + esc(live ? tx("hn.stopped", "这个页面不停跳转，已停止显示。") : tx("review.redirect", "快照尝试跳转，已停止预览。")) + "</p>";
    };
    const show = () => {
      if (live) key = ":" + Math.random(); // answers to this showing alone, not to one on its way out
      loaded = false;
      shown = Date.now();
      depth = host?.history?.length;
      host?.addEventListener("message", listen);
      frame.srcdoc = `<!doctype html><meta charset="utf-8">` + (live ? "" : `<meta http-equiv="Content-Security-Policy" content="${csp}">`)
        + `<script>(${porBridge.toString()})(${!!onPort},${live},"${key}");<\/script>` + html;
    };
    // One that leaves by itself again and again is given up: at once, before it loaded, or for somewhere else (a step
    // in the history, which a reload is not). What someone pressed in it never counts.
    const leave = (used) => {
      if (stopped) return;
      port?.close();
      const alone = !used && (!loaded || Date.now() - shown < 1000 || host?.history?.length > depth);
      left = alone ? left + 1 : 0;
      if (!live || left > 3) stop();
      else show();
    };
    const onLoad = () => {
      if (loaded) return leave();
      loaded = true;
    };
    const listen = (e) => {
      if (e.source !== frame.contentWindow || e.data !== "calico:review" + key || !e.ports[0]) return;
      host.removeEventListener("message", listen);
      port = e.ports[0];
      port.addEventListener("message", (m) => { if (m.data?.navigated) leave(m.data.used); });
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
    if (!onPort && host) setTimeout(() => host.removeEventListener("message", listen), 10000);
    frame.addEventListener?.("load", onLoad);
    show();
    return detach;
  }

  // Keep responsive documents at the actual column width. Only a measurement
  // at 1:1 can request a wider viewport: 120vw must not keep growing the frame.
  function porReplyFrame(rec, html) {
    const { iframe, stage, card } = rec;
    const detach = porFrame(iframe, html);
    rec.scale = 1;
    let width = stage.clientWidth, natural = 0, fluid = 0, original = false, button, settle;
    function layout() {
      const wide = natural > width;
      const scale = rec.scale = wide && !original ? width / natural : 1;
      const zoom = scale < 1;
      Object.assign(iframe.style, {
        width: zoom ? natural + "px" : "", height: zoom ? 100 / scale + "%" : "",
        maxWidth: zoom ? "none" : "", transformOrigin: "0 0", transform: zoom ? "scale(" + scale + ")" : "",
      });
      if (wide && !button) {
        button = document.createElement("button");
        button.type = "button";
        button.className = "rv-ico reply-output-zoom";
        button.onclick = () => { original = !original; rec.updates = 0; layout(); };
        const foot = card.querySelector(".reply-output-foot");
        foot.insertBefore(button, foot.querySelector(".reply-output-note"));
      }
      if (!button) return;
      button.hidden = !wide;
      button.textContent = zoom ? Math.min(99, Math.round(100 * scale)) + "%" : "100%";
      button.title = original ? tx("rv.htmlFit", "适应宽度") : tx("rv.htmlActual", "原始大小");
      button.setAttribute("aria-label", button.textContent + " · " + button.title);
    }
    const resize = new ResizeObserver(() => {
      const w = stage.clientWidth;
      if (!w || w === width) return;
      width = w;
      rec.updates = 0;
      clearTimeout(settle);
      if (!natural) return;
      // Scale the same document during a drag. Check for a responsive
      // breakpoint once at the final column width, not on every frame.
      layout();
      if (rec.scale < 1) settle = setTimeout(() => {
        if (original) return;
        natural = 0;
        layout();
      }, 150);
    });
    resize.observe(stage);
    rec.fit = (data) => {
      // The frame's innerWidth and its parent's clientWidth can round in
      // opposite directions at fractional zoom. Reject stale sizes beyond that.
      const expected = rec.scale < 1 ? natural : width;
      if (!width || stage.clientWidth !== width || !Number.isFinite(data.viewport) || Math.abs(data.viewport - expected) > 1) return false;
      // A clipped carousel (e.g. 300vw) grows with the expanded viewport.
      // Remember that ratio so returning to 1:1 cannot start a resize loop.
      if (rec.scale < 1 && data.clipped && Number.isFinite(data.width) && data.width - data.viewport >= natural - width) {
        fluid = natural / width;
        natural = 0;
        layout();
      } else if (rec.scale === 1) {
        const threshold = Math.max(width, data.viewport) + 2;
        const w = Number.isFinite(data.width) && data.width > threshold && data.width <= 8192 ? data.width : 0;
        if (!data.clipped || Math.abs(w / width - fluid) > 0.1) fluid = 0;
        if (!fluid && natural !== w) { natural = w; layout(); }
      }
      // A 100vh layout describes our viewport, not an intrinsic page height.
      return data.height !== data.viewportHeight;
    };
    return () => { clearTimeout(settle); resize.disconnect(); button?.remove(); detach(); };
  }

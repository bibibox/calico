  // ───────────────────────────── local plugins: cards, sidebar pages & modals
  function pluginKindLabel(k) { return tx("plg.kind." + (k === "provider" || k === "bridge" ? k : "service")); }
  function pluginStateLabel(p) {
    const k = p?.kind === "provider" || p?.kind === "bridge" ? p.kind : "service", st = p?.state || "unconfigured";
    return st === "connected" ? tx(`plg.st.${k}.ok`) : (st === "connecting" || st === "error" || st === "unconfigured" ? tx("plg.st." + st) : tx(`plg.st.${k}.stop`));
  }
  function pluginCleanSummary(label, rawSummary) {
    let s = String(rawSummary || "").trim();
    const lbl = String(label || "").trim();
    if (!s || !lbl) return s;
    const lowS = s.toLowerCase(), lowL = lbl.toLowerCase();
    if (lowS === lowL) return "";
    if (lowS.startsWith(lowL)) {
      const rest = s.slice(lbl.length);
      if (/^\s*(?:[·•:：\-–—|,/]|\s)/.test(rest)) {
        s = rest.replace(/^\s*(?:[·•:：\-–—|,/]\s*)+/, "").trim();
      }
    }
    return s;
  }
  function pluginIconSVG(p, iconOverride = "") {
    const raw = String(iconOverride || p?.icon || "").trim().toLowerCase();
    const key = raw === "git" ? "gitforge" : raw;
    const glyph = pluginGlyphKey(!iconOverride && p?.kind === "bridge" ? p : { icon: raw });
    if (glyph !== "plugin" && (glyph !== "shell" || raw === "shell")) return GLYPHS[glyph];
    return (key && INT_ICONS[key]) || (p?.kind === "provider" ? INT_ICONS.gitforge : p?.kind === "bridge" ? INT_ICONS.cpu : INT_ICONS.plug);
  }
  function pluginIsEnabledForPage(p) {
    if (!p) return false;
    if (p.kind === "service" || p.capabilities?.start) return p.state === "connected";
    if (!p.readonly && p.capabilities?.toggle) return p.enabled === true && p.state !== "disabled" && p.state !== "error";
    return p.state !== "disabled" && p.state !== "error";
  }
  function pluginCanOpenWeb(p) {
    if (!p || !pluginOpenWebHref(p)) return false;
    return pluginIsEnabledForPage(p);
  }
  function pluginSourceTypeLabel(t) { return tx("plg.srcType." + (t === "git_https" || t === "git_ssh" ? t : "local")); }
  function parseSafePluginProxyUrl(rawUrl) {
    const raw = String(rawUrl || "").trim();
    if (!/^\/plugins\/[a-z0-9][a-z0-9_-]{0,31}\/$/.test(raw)) return "";
    return raw;
  }
  function parseSafePluginPageUrl(rawUrl) {
    const raw = String(rawUrl || "").trim();
    if (!raw || raw.length > 2048) return "";
    if (/[\u0000-\u0020\u007f\\]/.test(raw)) return "";
    if (raw.startsWith("/")) {
      if (raw.startsWith("//")) return "";
      const pathPart = raw.split(/[?#]/, 1)[0];
      if (/%5c/i.test(pathPart)) return "";
      if (pathPart.split("/").includes("..")) return "";
      let decoded = pathPart;
      try { decoded = decodeURIComponent(pathPart); } catch { return ""; }
      if (/[\u0000-\u0020\u007f\\]/.test(decoded) || decoded.startsWith("//") || decoded.split("/").includes("..")) return "";
      return raw;
    }
    const parsed = parseSafeExternalUrl(raw);
    if (!parsed || parsed.username || parsed.password) return "";
    return parsed.href;
  }
  function pluginOpenWebHref(p) {
    if (!p) return "";
    const direct = parseSafePluginProxyUrl(p.web_proxy_url) || parseSafeExternalUrl(p.web_url)?.href || "";
    if (direct) return direct;
    if (p.sidebar && typeof p.sidebar === "object" && p.sidebar.enabled !== false) {
      return parseSafePluginPageUrl(p.sidebar.url || p.sidebar.path);
    }
    return "";
  }
  function pluginSidebarEntry(p) {
    if (!p || !pluginIsEnabledForPage(p)) return null;
    const sb = p.sidebar && typeof p.sidebar === "object" ? p.sidebar : null;
    if (sb && sb.enabled === false) return null;
    let href = "";
    if (sb && typeof sb.url === "string" && sb.url.trim()) {
      href = parseSafePluginPageUrl(sb.url);
      if (!href) return null;
    } else if (sb && typeof sb.path === "string" && sb.path.trim()) {
      href = parseSafePluginPageUrl(sb.path);
      if (!href) return null;
    } else {
      href = pluginOpenWebHref(p);
    }
    if (!href) return null;
    const name = String(sb?.title || p.name || p.id || "").trim();
    if (!name) return null;
    const icon = String(sb?.icon || "").trim();
    return { id: String(p.id || name), name, href, icon, kind: p.kind || "service", p };
  }
  function sidePluginsGlyphSVG() {
    return `<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3.5" y="4.5" width="7.5" height="6.5" rx="1.5"/><rect x="13" y="4.5" width="7.5" height="6.5" rx="1.5"/><rect x="3.5" y="13" width="7.5" height="6.5" rx="1.5"/><rect x="13" y="13" width="7.5" height="6.5" rx="1.5"/></svg>`;
  }
  function sidePluginExtSVG() {
    return `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M5.25 10.75L10.75 5.25M6.25 5.25h4.5v4.5"/></svg>`;
  }
  function sidePluginChevSVG() {
    return `<svg viewBox="0 0 16 16" aria-hidden="true"><path d="M6.25 3.75L10.5 8l-4.25 4.25"/></svg>`;
  }
  var _sidePluginsSig = "";
  var _sidePluginsPopTrigger = null;
  var _sidePluginsPendingClose = null;
  var _sidePluginsWired = false;
  var _sidePluginsPopWired = false;
  var _sidePluginsCache = null;
  var _sidePluginsCacheLoaded = false;
  function readSidePluginsCache() {
    if (!_sidePluginsCacheLoaded) {
      _sidePluginsCacheLoaded = true;
      try {
        const raw = store.get("sidePlugins", null);
        _sidePluginsCache = Array.isArray(raw) ? raw : null;
      } catch {
        _sidePluginsCache = null;
      }
    }
    return _sidePluginsCache;
  }
  function writeSidePluginsCache(plg) {
    const items = sidebarWebPlugins(plg).map((it) => {
      const p = it.p || {};
      const out = {
        id: it.id,
        name: p.name || it.name,
        kind: it.kind || "service",
        icon: p.icon || "",
        state: p.state || "connected",
        enabled: p.enabled !== false,
        sidebar: {
          enabled: true,
          title: it.name,
          url: it.href,
          icon: it.icon || "",
        },
      };
      if (p.detect_as) out.detect_as = p.detect_as;
      if (p.readonly) out.readonly = true;
      if (p.capabilities && typeof p.capabilities === "object") {
        const caps = {};
        if (p.capabilities.start) caps.start = true;
        if (p.capabilities.toggle) caps.toggle = true;
        if (Object.keys(caps).length) out.capabilities = caps;
      }
      if (p.web_proxy_url) out.web_proxy_url = p.web_proxy_url;
      else if (p.web_url) out.web_url = p.web_url;
      return out;
    });
    _sidePluginsCache = items;
    _sidePluginsCacheLoaded = true;
    try {
      if (items.length) store.set("sidePlugins", items);
      else store.set("sidePlugins", null);
    } catch {}
  }
  function clearSidePluginsCache() {
    _sidePluginsCache = null;
    _sidePluginsCacheLoaded = true;
    try { store.set("sidePlugins", null); } catch {}
  }
  function hasCachedSidePlugins() {
    if ((sup?.plugins_summary?.total || 0) <= 0) return false;
    const cached = readSidePluginsCache();
    return Array.isArray(cached) && cached.length > 0;
  }
  function sidebarWebPlugins(plg = pluginsPayload) {
    let list = Array.isArray(plg?.plugins) ? plg.plugins : null;
    if (!list && plg == null && (sup?.plugins_summary?.total || 0) > 0) {
      const cached = readSidePluginsCache();
      if (Array.isArray(cached) && cached.length) list = cached;
    }
    if (!list) return [];
    const out = [];
    for (const p of list) {
      const entry = pluginSidebarEntry(p);
      if (entry) out.push(entry);
    }
    return out;
  }
  function isSidePluginsPopOpen(pop = $("#side-plugins-pop")) {
    return isPopoverOpen(pop);
  }
  function syncSidePluginsTriggerAria(open) {
    for (const btn of [$("#nav-plugins-btn"), $("#rail-plugins-btn")]) {
      if (!btn) continue;
      btn.setAttribute("aria-expanded", open && btn === _sidePluginsPopTrigger ? "true" : "false");
    }
  }
  function closeSidePluginsPop({ restoreFocus = false } = {}) {
    const pop = $("#side-plugins-pop");
    const prevTrigger = _sidePluginsPopTrigger;
    _sidePluginsPendingClose = null;
    if (pop && isSidePluginsPopOpen(pop)) {
      if (hasNativePopover && typeof pop.hidePopover === "function") {
        try { pop.hidePopover(); } catch { pop.classList?.remove(":popover-open"); }
      } else {
        pop.classList?.remove(":popover-open");
      }
    }
    _sidePluginsPopTrigger = null;
    syncSidePluginsTriggerAria(false);
    if (restoreFocus && prevTrigger && prevTrigger.isConnected) {
      try { prevTrigger.focus({ preventScroll: true }); } catch { try { prevTrigger.focus(); } catch {} }
    }
  }
  function renderSidePluginsPopBody(items = sidebarWebPlugins()) {
    const pop = $("#side-plugins-pop");
    if (!pop) return;
    const extSvg = sidePluginExtSVG();
    const rows = items.map((it) => {
      const tip = tx("side.pluginOpenTip", "新标签打开 {name}", { name: it.name });
      return `<li><a class="spp-item" href="${esc(it.href)}" target="_blank" rel="noopener noreferrer" data-side-plugin-id="${esc(it.id)}" title="${esc(tip)}" aria-label="${esc(tip)}"><span class="spp-ico" aria-hidden="true">${pluginIconSVG(it.p, it.icon)}</span><span class="spp-name">${esc(it.name)}</span><span class="spp-ext" aria-hidden="true">${extSvg}</span></a></li>`;
    }).join("");
    pop.innerHTML = `<ul class="spp-list" role="list">${rows}</ul><div class="spp-foot"><a class="spp-manage" id="spp-manage-link" href="#/auto?tab=integrations"><span>${esc(tx("common.manage", "管理 ›"))}</span></a></div>`;
  }
  function positionSidePluginsPop(pop, triggerEl) {
    if (!pop?.style) return;
    pop.style.top = "";
    pop.style.bottom = "";
    pop.style.left = "";
    pop.style.right = "";
    pop.style.width = "";
    pop.style.maxHeight = "";
    const vv = window.visualViewport;
    const vw = vv?.width > 0 ? vv.width : (typeof innerWidth === "number" && innerWidth > 0 ? innerWidth : 1280);
    const vh = vv?.height > 0 ? vv.height : (typeof innerHeight === "number" && innerHeight > 0 ? innerHeight : 800);
    const vtop = vv?.offsetTop > 0 ? vv.offsetTop : 0;
    const vbot = vtop + vh;
    const layH = typeof innerHeight === "number" && innerHeight > 0 ? innerHeight : vbot;
    const r = triggerEl?.getBoundingClientRect?.();
    const hasRect = !!(r && (r.width > 0 || r.height > 0));
    if (narrow()) {
      const w = Math.max(200, vw - 24);
      pop.style.left = "12px";
      pop.style.width = `${Math.round(w)}px`;
      if (hasRect) {
        const spaceBelow = vbot - r.bottom - 14;
        const spaceAbove = r.top - vtop;
        if (spaceBelow >= 156 || spaceAbove < vh * 0.55) {
          const top = Math.max(Math.round(vtop + 10), Math.round(r.bottom + 6));
          pop.style.top = `${top}px`;
          pop.style.maxHeight = `${Math.max(120, Math.min(360, Math.round(vbot - top - 12)))}px`;
        } else {
          const bottom = Math.max(12, Math.round(layH - r.top + 6));
          pop.style.bottom = `${bottom}px`;
          pop.style.maxHeight = `${Math.max(120, Math.min(360, Math.round(spaceAbove - 16)))}px`;
        }
      } else {
        pop.style.top = `${Math.round(vtop + 96)}px`;
        pop.style.maxHeight = `${Math.max(120, Math.min(360, Math.round(vh - 112)))}px`;
      }
      return;
    }
    const popW = Math.min(244, vw - 24);
    pop.style.width = `${Math.round(popW)}px`;
    if (hasRect) {
      const sideRect = triggerEl?.closest?.(".side-full")?.getBoundingClientRect?.() || triggerEl?.closest?.(".side")?.getBoundingClientRect?.();
      const anchorRight = sideRect && sideRect.width > 0 && sideRect.right >= r.right ? sideRect.right : r.right;
      const spaceAboveBottom = r.bottom - vtop;
      const spaceAboveTop = r.top - vtop;
      if (anchorRight + 8 + popW <= vw - 12) {
        pop.style.left = `${Math.round(anchorRight + 8)}px`;
        if (spaceAboveBottom > vh * 0.5) {
          const bottom = Math.max(12, Math.round(layH - r.bottom));
          pop.style.bottom = `${bottom}px`;
          pop.style.maxHeight = `${Math.max(120, Math.min(360, Math.round(spaceAboveBottom - 12)))}px`;
        } else {
          const top = Math.max(Math.round(vtop + 10), Math.min(Math.round(vbot - 128), Math.round(r.top - 4)));
          pop.style.top = `${top}px`;
          pop.style.maxHeight = `${Math.max(120, Math.min(360, Math.round(vbot - top - 12)))}px`;
        }
      } else {
        const left = Math.max(10, Math.min(vw - popW - 10, Math.round(r.left)));
        pop.style.left = `${left}px`;
        if (spaceAboveBottom > vh * 0.5) {
          const bottom = Math.max(12, Math.round(layH - r.top + 6));
          pop.style.bottom = `${bottom}px`;
          pop.style.maxHeight = `${Math.max(120, Math.min(360, Math.round(spaceAboveTop - 16)))}px`;
        } else {
          const top = Math.max(Math.round(vtop + 10), Math.min(Math.round(vbot - 128), Math.round(r.bottom + 6)));
          pop.style.top = `${top}px`;
          pop.style.maxHeight = `${Math.max(120, Math.min(360, Math.round(vbot - top - 12)))}px`;
        }
      }
    } else {
      pop.style.left = "12px";
      pop.style.top = `${Math.round(vtop + 96)}px`;
      pop.style.maxHeight = `${Math.max(120, Math.min(360, Math.round(vh - 112)))}px`;
    }
  }
  function navigateToPluginIntegrations(e) {
    closeSidePluginsPop();
    try { drawerShell().closeSidebarOverlay(); } catch {}
    autoTab = "integrations";
    store.set("autoTab", autoTab);
    scrollByRoute.delete("auto:integrations");
    if (location.hash === "#/auto?tab=integrations") {
      e?.preventDefault?.();
      if (view === "auto") {
        markProgrammaticScroll();
        const body = $("#auto-body");
        if (body) body.scrollTop = 0;
        openAuto();
      } else {
        route();
      }
      if (narrow()) document.body?.classList?.add("show-main");
    }
  }
  function wireSidePluginsPop() {
    if (_sidePluginsPopWired) return;
    const pop = $("#side-plugins-pop");
    if (!pop) return;
    _sidePluginsPopWired = true;
    pop.addEventListener("toggle", (ev) => {
      const open = ev.newState === "open";
      syncSidePluginsTriggerAria(open);
      if (!open) _sidePluginsPopTrigger = null;
    });
    pop.addEventListener("click", (ev) => {
      const manage = ev.target?.closest?.("#spp-manage-link");
      if (manage) {
        navigateToPluginIntegrations(ev);
        return;
      }
      const link = ev.target?.closest?.("a.spp-item");
      if (link) {
        closeSidePluginsPop();
        try { drawerShell().closeSidebarOverlay(); } catch {}
      }
    });
    pop.addEventListener("keydown", (ev) => {
      if (ev.key === "Escape") {
        ev.preventDefault();
        ev.stopPropagation();
        closeSidePluginsPop({ restoreFocus: true });
        return;
      }
      if (ev.key === "Tab") {
        closeSidePluginsPop();
        return;
      }
      if (ev.key === "ArrowDown" || ev.key === "ArrowUp" || ev.key === "Home" || ev.key === "End") {
        const links = [...(pop.querySelectorAll?.("a.spp-item, a.spp-manage") || [])];
        if (!links.length) return;
        const cur = links.indexOf(document.activeElement);
        const next = ev.key === "Home" ? 0
          : ev.key === "End" ? links.length - 1
          : cur < 0 ? 0
          : (cur + (ev.key === "ArrowUp" ? -1 : 1) + links.length) % links.length;
        ev.preventDefault();
        ev.stopPropagation();
        links[next]?.focus?.({ preventScroll: true });
      }
    });
    document.addEventListener("pointerup", (ev) => {
      if (_sidePluginsPendingClose && ev.target !== _sidePluginsPendingClose && !_sidePluginsPendingClose.contains?.(ev.target)) {
        _sidePluginsPendingClose = null;
      }
    });
    document.addEventListener("keydown", (ev) => {
      if (ev.key === "Escape" && !hasNativePopover && isSidePluginsPopOpen(pop)) {
        closeSidePluginsPop({ restoreFocus: true });
      }
    });
    document.addEventListener("click", (ev) => {
      if (!hasNativePopover && isSidePluginsPopOpen(pop)) {
        if (pop.contains?.(ev.target)) return;
        if (_sidePluginsPopTrigger && (ev.target === _sidePluginsPopTrigger || _sidePluginsPopTrigger.contains?.(ev.target))) return;
        closeSidePluginsPop();
      }
    });
    const repositionSidePlugins = () => {
      if (!isSidePluginsPopOpen(pop)) return;
      const trig = _sidePluginsPopTrigger;
      const r = trig?.getBoundingClientRect?.();
      if (!trig || !trig.isConnected || !r || !(r.width > 0 || r.height > 0)) {
        closeSidePluginsPop();
        return;
      }
      positionSidePluginsPop(pop, trig);
    };
    window.addEventListener("resize", repositionSidePlugins);
    window.visualViewport?.addEventListener("resize", repositionSidePlugins);
    window.visualViewport?.addEventListener("scroll", repositionSidePlugins);
  }
  function openSidePluginsPop(triggerEl, { fromPointer = false } = {}) {
    const items = sidebarWebPlugins();
    if (items.length < 3) {
      closeSidePluginsPop();
      return;
    }
    const pop = $("#side-plugins-pop");
    if (!pop || !triggerEl) return;
    wireSidePluginsPop();
    renderSidePluginsPopBody(items);
    _sidePluginsPopTrigger = triggerEl;
    positionSidePluginsPop(pop, triggerEl);
    if (hasNativePopover && typeof pop.showPopover === "function") {
      try {
        if (!isSidePluginsPopOpen(pop)) pop.showPopover();
      } catch {
        pop.classList?.add(":popover-open");
      }
    } else {
      pop.classList?.add(":popover-open");
    }
    syncSidePluginsTriggerAria(true);
    if (!fromPointer) {
      pop.querySelector?.("a.spp-item")?.focus?.({ preventScroll: true });
    }
  }
  function wireSidePluginsContainers() {
    if (_sidePluginsWired) return;
    const boxes = [$("#side-plugins"), $("#rail-plugins")].filter(Boolean);
    if (!boxes.length) return;
    _sidePluginsWired = true;
    window.addEventListener("calico:lang", () => { renderSidePluginPages(); });
    for (const box of boxes) {
      box.addEventListener("pointerdown", (ev) => {
        if (ev.isPrimary === false) return;
        if (ev.pointerType === "mouse" && ev.button !== 0) return;
        const btn = ev.target?.closest?.(".nav-plugin-trigger, .sr-plugin-trigger");
        if (!btn) return;
        const pop = $("#side-plugins-pop");
        _sidePluginsPendingClose = isSidePluginsPopOpen(pop) && _sidePluginsPopTrigger === btn ? btn : null;
      });
      box.addEventListener("keydown", (ev) => {
        if (ev.key === "Enter" || ev.key === " ") _sidePluginsPendingClose = null;
      });
      box.addEventListener("click", (ev) => {
        const btn = ev.target?.closest?.(".nav-plugin-trigger, .sr-plugin-trigger");
        if (btn) {
          ev.stopPropagation();
          if (_sidePluginsPendingClose === btn) {
            _sidePluginsPendingClose = null;
            closeSidePluginsPop();
            return;
          }
          _sidePluginsPendingClose = null;
          if (isSidePluginsPopOpen() && _sidePluginsPopTrigger === btn) {
            closeSidePluginsPop();
            return;
          }
          openSidePluginsPop(btn, { fromPointer: ev.detail > 0 });
          return;
        }
        const extLink = ev.target?.closest?.(".nav-plugin-link, .sr-plugin-link");
        if (extLink) {
          try { drawerShell().closeSidebarOverlay(); } catch {}
        }
      });
    }
  }
  function renderSidePluginPages() {
    if (typeof messageActions !== "undefined") messageActions.configure(pluginsPayload);
    const sideBox = $("#side-plugins");
    const railBox = $("#rail-plugins");
    if (!sideBox && !railBox) return;
    wireSidePluginsContainers();
    const items = sidebarWebPlugins();
    const lang = window.CalicoI18n?.getLang?.() || document.documentElement?.dataset?.lang || "";
    const mode = items.length === 0 ? "empty" : items.length <= 2 ? "inline" : "popover";
    const sig = `${lang}|${mode}|${items.map((x) => `${x.id}\0${x.name}\0${x.href}\0${x.icon}\0${x.kind}`).join("\x1f")}`;
    if (sig === _sidePluginsSig) return;
    _sidePluginsSig = sig;
    if (mode === "empty") {
      if (sideBox) {
        if (!sideBox.hidden) sideBox.hidden = true;
        if (sideBox.innerHTML) sideBox.innerHTML = "";
        if (sideBox.dataset?.mode) delete sideBox.dataset.mode;
      }
      if (railBox) {
        if (!railBox.hidden) railBox.hidden = true;
        if (railBox.innerHTML) railBox.innerHTML = "";
        if (railBox.dataset?.mode) delete railBox.dataset.mode;
      }
      closeSidePluginsPop();
      return;
    }
    if (mode === "inline") {
      closeSidePluginsPop();
      const extSvg = sidePluginExtSVG();
      if (sideBox) {
        sideBox.hidden = false;
        if (sideBox.dataset) sideBox.dataset.mode = "inline";
        sideBox.innerHTML = items.map((it) => {
          const tip = tx("side.pluginOpenTip", "新标签打开 {name}", { name: it.name });
          return `<a class="nav-item nav-plugin-link" href="${esc(it.href)}" target="_blank" rel="noopener noreferrer" data-side-plugin-id="${esc(it.id)}" title="${esc(tip)}" aria-label="${esc(tip)}"><span class="nav-ico-lite" aria-hidden="true">${pluginIconSVG(it.p, it.icon)}</span><span class="body"><span class="name">${esc(it.name)}</span></span><span class="nav-plugin-ext" aria-hidden="true">${extSvg}</span></a>`;
        }).join("");
      }
      if (railBox) {
        railBox.hidden = false;
        if (railBox.dataset) railBox.dataset.mode = "inline";
        railBox.innerHTML = items.map((it) => {
          const tip = tx("side.pluginOpenTip", "新标签打开 {name}", { name: it.name });
          return `<a class="sr-btn sr-plugin-link" href="${esc(it.href)}" target="_blank" rel="noopener noreferrer" data-side-plugin-id="${esc(it.id)}" title="${esc(tip)}" aria-label="${esc(tip)}">${pluginIconSVG(it.p, it.icon)}</a>`;
        }).join("");
      }
      return;
    }
    const wasPopOpen = isSidePluginsPopOpen();
    const prevTriggerId = _sidePluginsPopTrigger?.id || "";
    const pagesLabel = tx("side.pluginPages", "插件页面");
    const pagesTitle = tx("side.pluginPagesTitle", "已启用的插件页面");
    const glyphSvg = sidePluginsGlyphSVG();
    const chevSvg = sidePluginChevSVG();
    if (sideBox) {
      sideBox.hidden = false;
      if (sideBox.dataset) sideBox.dataset.mode = "popover";
      sideBox.innerHTML = `<button type="button" class="nav-item nav-plugin-trigger" id="nav-plugins-btn" aria-haspopup="dialog" aria-controls="side-plugins-pop" aria-expanded="${wasPopOpen && prevTriggerId === "nav-plugins-btn" ? "true" : "false"}" title="${esc(pagesTitle)}"><span class="nav-ico-lite" aria-hidden="true">${glyphSvg}</span><span class="body"><span class="name">${esc(pagesLabel)}</span></span><span class="nav-plugin-chev" aria-hidden="true">${chevSvg}</span></button>`;
    }
    if (railBox) {
      railBox.hidden = false;
      if (railBox.dataset) railBox.dataset.mode = "popover";
      railBox.innerHTML = `<button type="button" class="sr-btn sr-plugin-trigger" id="rail-plugins-btn" aria-haspopup="dialog" aria-controls="side-plugins-pop" aria-expanded="${wasPopOpen && prevTriggerId === "rail-plugins-btn" ? "true" : "false"}" title="${esc(pagesLabel)}" aria-label="${esc(pagesLabel)}">${glyphSvg}</button>`;
    }
    if (wasPopOpen) {
      _sidePluginsPopTrigger = prevTriggerId ? $("#" + prevTriggerId) : null;
      renderSidePluginsPopBody(items);
      syncSidePluginsTriggerAria(true);
    }
  }

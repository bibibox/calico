  // Local plugins supply data only. Calico owns every control and all markup.
  var messageActions = (() => {
    let actions = [], signature = "", panel = null, badgeTimer;
    const visible = new Set();
    let observer, lifecycle, positionRAF = 0;
    const entryID = id => typeof id === "string" && /^e[0-9]{1,20}$/.test(id);
    const text = (s, max = 160) => typeof s === "string" ? s.trim().slice(0, max) : "";
    const list = (v, max) => Array.isArray(v) ? v.slice(0, max) : [];

    function declarations(payload) {
      const result = [];
      for (const p of payload?.plugins || []) {
        if (!p?.enabled || p.state !== "connected" || !p.message_actions?.length) continue;
        const base = parseSafePluginProxyUrl(p.web_proxy_url);
        if (!base || base !== "/plugins/" + p.id + "/") continue;
        for (const a of list(p.message_actions, 4)) {
          if (typeof a?.id !== "string" || !/^[a-z][a-z0-9_-]{0,31}$/.test(a.id) || !text(a.title)
            || !["message", "topic"].includes(a.scope) || typeof a.path !== "string"
            || !/^(\/[A-Za-z0-9_-]+)+$/.test(a.path)) continue;
          result.push({
            id: a.id, url: base + a.path.slice(1), scope: a.scope,
            title: (curLang() === "zh" && text(a.title_zh)) || text(a.title),
            icon: ["cpu", "git", "chat", "terminal", "gauge", "chart", "activity"].includes(a.icon) ? a.icon : "plug",
            summary: a.scope === "topic" && a.summary === true,
          });
        }
      }
      return result;
    }

    async function request(action, ids, detail, owner = lifecycle.signal) {
      const controller = new AbortController();
      const abort = () => controller.abort();
      owner.addEventListener("abort", abort);
      const timer = setTimeout(abort, 10000);
      const signal = controller.signal;
      let data = null;
      try {
        const params = new URLSearchParams({ view: detail ? "detail" : "summary", lang: curLang() });
        const headers = { "X-Calico-Message-Action": action.id };
        for (const id of ids) params.append(action.scope + "_id", id);
        const response = await fetch(action.url + "?" + params, {
          method: "GET", headers, credentials: "same-origin", mode: "same-origin",
          redirect: "error", referrerPolicy: "origin", cache: "no-store", signal,
        });
        if (!response.ok || !/^application\/json\s*(;|$)/i.test(response.headers.get("Content-Type") || "")) {
          controller.abort();
          return null;
        }
        const reader = response.body.getReader(), decoder = new TextDecoder();
        let raw = "", size = 0;
        for (;;) {
          const { value, done } = await reader.read();
          if (done) break;
          if ((size += value.length) > 256 * 1024) { controller.abort(); return null; }
          raw += decoder.decode(value, { stream: true });
        }
        data = JSON.parse(raw + decoder.decode());
        return data;
      } catch { return null; }
      finally {
        clearTimeout(timer);
        owner.removeEventListener("abort", abort);
        // Plugin changes normally arrive via plugins_summary. Recheck on failure,
        // but don't turn a persistently failing badge into a plugin probe loop.
        if (!data && !owner.aborted && !document.hidden && view === "calico" && (detail || !action.summaryFailed)) {
          fetchAutoPlugins();
        }
        if (!detail) action.summaryFailed = !data;
      }
    }

    function add(parent, tag, cls, value = "") {
      const el = document.createElement(tag);
      el.className = cls;
      el.textContent = value;
      parent.appendChild(el);
      return el;
    }
    function renderDetails(body, data) {
      const content = document.createDocumentFragment();
      function row(parent, item, cls) {
        const label = text(item?.label), value = text(item?.value);
        if (!label && !value) return;
        const el = add(parent, "div", cls);
        add(el, "span", "", label);
        const v = add(el, "strong", "", value);
        if (text(item.exact)) v.title = text(item.exact, 320);
      }
      const metrics = list(data?.metrics, 8);
      if (metrics.length) {
        const grid = add(content, "div", "ma-metrics");
        for (const metric of metrics) row(grid, metric, "ma-metric");
        if (!grid.childElementCount) grid.remove();
      }
      for (const group of list(data?.groups, 64)) {
        if (!text(group?.title)) continue;
        const fold = group.collapsed === true;
        const section = add(content, fold ? "details" : "section", "ma-group");
        const heading = fold ? add(section, "summary", "") : section;
        add(heading, "h4", "", text(group.title));
        if (text(group.subtitle)) add(heading, "p", "", text(group.subtitle, 320));
        for (const item of list(group.rows, 64)) row(section, item, "ma-row");
      }
      if (text(data?.note)) add(content, "p", "ma-note", text(data.note, 512));
      if (!content.childElementCount) add(content, "p", "ma-note", tx("common.loadFailed"));
      body.replaceChildren(content);
    }

    function cancelPosition() {
      if (!positionRAF) return;
      if (typeof cancelAnimationFrame === "function") cancelAnimationFrame(positionRAF);
      positionRAF = 0;
    }
    function schedulePosition() {
      if (!panel) return;
      if (typeof requestAnimationFrame !== "function") return position();
      if (positionRAF) return;
      const scheduled = panel;
      positionRAF = requestAnimationFrame(() => {
        positionRAF = 0;
        if (!panel || panel !== scheduled) return;
        position();
      });
    }
    function position() {
      cancelPosition();
      if (!panel) return;
      const { button, el, body } = panel;
      if (!button.isConnected) return close();
      // Read phase: measure anchor, bounds, and panel size before writing styles.
      const r = button.getBoundingClientRect();
      const vv = window.visualViewport;
      const left = vv?.offsetLeft || 0, top = vv?.offsetTop || 0;
      const width = vv?.width || window.innerWidth, height = vv?.height || window.innerHeight;
      const right = left + width, bottom = top + height;
      const outside = box => r.bottom <= box.top || r.top >= box.bottom || r.right <= box.left || r.left >= box.right;
      if (outside({ left, top, right, bottom }) || outside(viewScroller("calico").getBoundingClientRect())
        || outside(button.parentElement.getBoundingClientRect())) return close();

      const rawW = el.offsetWidth, rawH = el.offsetHeight;
      const hasBodyMetrics = body && typeof body.scrollHeight === "number" && typeof body.clientHeight === "number";
      const overflowH = hasBodyMetrics ? Math.max(0, body.scrollHeight - body.clientHeight) : 0;
      const pad = Math.min(12, width / 8, height / 8);
      const above = r.top - top - pad - 8, below = bottom - r.bottom - pad - 8;
      // Allow overlap with the anchor if neither side has room for a usable panel.
      const maxH = Math.min(592, height - 2 * pad, Math.max(120, above, below));
      const maxW = width - 2 * pad;
      const prevMaxW = panel.maxW || 0;
      let panelW = maxW;
      if (Number.isFinite(rawW) && rawW > 0) {
        const wasClampedW = prevMaxW > 0 && rawW >= prevMaxW - 0.5;
        if (!wasClampedW) panel.naturalW = rawW;
        panelW = (wasClampedW && maxW > prevMaxW)
          ? (panel.naturalW > 0 ? Math.min(panel.naturalW, maxW) : maxW)
          : Math.min(rawW, maxW);
      }
      const panelH = Number.isFinite(rawH) && rawH > 0 ? Math.min(rawH + overflowH, maxH) : maxH;
      const y = above > below ? r.top - panelH - 8 : r.bottom + 8;
      const nextLeft = Math.max(left + pad, Math.min(r.left, right - pad - panelW)) + "px";
      const nextTop = Math.max(top + pad, Math.min(y, bottom - pad - panelH)) + "px";
      const nextMaxH = maxH + "px";
      const nextMaxW = maxW + "px";
      panel.maxW = maxW;

      // Write phase: apply dimensions and coordinates without interleaved reads.
      if (el.style.maxHeight !== nextMaxH) el.style.maxHeight = nextMaxH;
      if (el.style.maxWidth !== nextMaxW) el.style.maxWidth = nextMaxW;
      if (el.style.left !== nextLeft) el.style.left = nextLeft;
      if (el.style.top !== nextTop) el.style.top = nextTop;
    }
    function close(restore = false) {
      cancelPosition();
      if (!panel) return;
      const { button, el, events } = panel;
      panel = null;
      const { action } = button._messageAction;
      if (action.detail?.expires === Infinity) action.detail = null;
      events.abort();
      paint(button);
      el.remove();
      if (restore) button.focus({ preventScroll: true });
    }
    function anchor(button) {
      if (panel.button !== button) {
        const previous = panel.button;
        panel.button = button;
        if (previous) paint(previous);
        paint(button);
      }
      position();
      panel?.dismiss.focus({ preventScroll: true });
    }
    async function open(button) {
      if (panel?.button === button) return close(true);
      const { action, target } = button._messageAction;
      // Move a shared topic panel without restarting its request.
      if (panel?.button._messageAction.action === action
        && action.detail?.target === target && Date.now() < action.detail.expires) {
        return anchor(button);
      }
      close();
      const el = add(document.body, "section", "ma-panel");
      el.setAttribute("role", "dialog");
      el.setAttribute("aria-labelledby", "ma-title");
      const head = add(el, "header", "");
      const title = add(head, "h3", "", action.title);
      title.id = "ma-title";
      const dismiss = add(head, "button", "", "×");
      dismiss.type = "button";
      dismiss.title = tx("common.closeEsc");
      dismiss.setAttribute("aria-label", dismiss.title);
      dismiss.onclick = () => close(true);
      const body = add(el, "div", "ma-body", tx("common.loading"));
      body.setAttribute("aria-live", "polite");
      body.tabIndex = 0;
      const events = new AbortController(), opts = { capture: true, signal: events.signal };
      const passiveOpts = { capture: true, passive: true, signal: events.signal };
      panel = { el, body, events, dismiss };
      document.addEventListener("pointerdown", e => {
        // Let the next button's click reuse an in-flight topic detail.
        if (!el.contains(e.target) && !e.target.closest?.(".ma-button")?._messageAction) close();
      }, opts);
      window.addEventListener("keydown", e => {
        if (e.key !== "Escape" || e.isComposing) return;
        e.preventDefault();
        e.stopPropagation();
        close(true);
      }, opts);
      window.addEventListener("resize", schedulePosition, passiveOpts);
      window.visualViewport?.addEventListener("resize", schedulePosition, passiveOpts);
      window.visualViewport?.addEventListener("scroll", schedulePosition, passiveOpts);
      window.addEventListener("scroll", e => {
        if (!panel) return;
        const { button } = panel;
        if (!button.isConnected) return close();
        if (e.target === document || e.target === window || e.target.contains?.(button)) schedulePosition();
      }, passiveOpts);
      el.addEventListener("toggle", schedulePosition, opts);
      anchor(button);
      if (!panel) return;
      // Retain just the latest detail per action. Shared topic buttons reuse the flight.
      if (action.detail?.target !== target || Date.now() >= action.detail.expires) {
        const detail = { target, expires: Infinity, result: request(action, [target], true, events.signal) };
        action.detail = detail;
        detail.result.then(data => { detail.expires = data ? Date.now() + 3000 : 0; });
      }
      const data = await action.detail.result;
      if (panel?.el !== el) return;
      title.textContent = text(data?.title) || action.title;
      renderDetails(body, data);
      position();
    }

    function paint(button) {
      const { action, target } = button._messageAction;
      const badge = action.badges?.[target];
      const value = text(badge?.value, 40);
      const label = action.title + (value ? " · " + (text(badge.exact) || value) : "");
      const expanded = panel?.button === button;
      if (button.getAttribute("aria-expanded") !== String(expanded)) button.setAttribute("aria-expanded", String(expanded));
      if (button.getAttribute("aria-label") !== label) button.setAttribute("aria-label", label);
      if (expanded) button.removeAttribute("title");
      else if (button.title !== label) button.title = label;
      if (button.lastElementChild.textContent !== value) button.lastElementChild.textContent = value;
    }

    function syncView() {
      // Parked chat can keep intersecting on WebKit, even after a long absence.
      if (document.hidden || view !== "calico") close();
      scheduleBadges(150);
    }
    function scheduleBadges(delay) {
      clearTimeout(badgeTimer);
      if (visible.size && !document.hidden && view === "calico") badgeTimer = setTimeout(refreshBadges, delay);
    }
    function refreshBadges() {
      if (document.hidden || view !== "calico") return;
      for (const action of actions) {
        if (!action.summary || action.pending) continue;
        const ids = new Set();
        for (const b of visible) if (b._messageAction.action === action) ids.add(b._messageAction.target);
        if (!ids.size) continue;
        const batch = [...ids].slice(0, 64);
        if (Date.now() < action.next && batch.every(id => action.batch.includes(id))) continue;
        action.pending = true;
        request(action, batch, false).then(data => {
          action.pending = false;
          if (!actions.includes(action)) return;
          // Slow down on idle topics. A newly visible topic bypasses this delay.
          const unchanged = action.batch && JSON.stringify(action.badges) === JSON.stringify(data?.badges);
          action.batch = batch;
          action.next = Date.now() + (data && !unchanged ? 9000 : 29000);
          action.badges = data?.badges;
          for (const b of visible) {
            if (b._messageAction.action !== action) continue;
            paint(b);
            if (batch.length < 64 && !batch.includes(b._messageAction.target)) scheduleBadges(150);
          }
        });
      }
      scheduleBadges(10000);
    }

    function hydrate(rows) {
      if (!actions.length) return;
      for (const row of rows) {
        if (!row.matches(".say, .mine")) continue;
        const bar = row.querySelector(":scope > .msg-acts, :scope > .msg.assistant > .msg-acts");
        if (!bar) continue;
        const id = bar.querySelector("[data-copy]")?.dataset.copy;
        const root = row.dataset.threadRoot;
        let slot = bar.querySelector(".ma-slot");
        const old = new Map([...(slot?.children || [])].map(b => [b._messageAction.action, b]));
        let before = null;
        for (let i = actions.length - 1; i >= 0; i--) {
          const action = actions[i], target = action.scope === "topic" ? root : id;
          if (!entryID(target) || !entryID(id)) continue;
          const current = old.get(action);
          if (current?._messageAction.target === target) {
            old.delete(action);
            before = current;
            continue;
          }
          const b = document.createElement("button");
          b.className = "ma-button";
          b.type = "button";
          b._messageAction = { action, target };
          b.setAttribute("aria-haspopup", "dialog");
          b.appendChild(parseSuperNode(pluginIconSVG(null, action.icon)));
          add(b, "span", "");
          paint(b);
          b.onclick = e => { e.stopPropagation(); open(b); };
          if (!slot) {
            slot = document.createElement("span");
            slot.className = "ma-slot";
            bar.insertBefore(slot, row.matches(".mine") ? null : bar.querySelector(".t"));
          }
          slot.insertBefore(b, before);
          before = b;
          if (action.summary) observer?.observe(b);
        }
        for (const b of old.values()) b.remove();
        if (slot && !slot.childElementCount) slot.remove();
      }
      for (const b of visible) if (!b.isConnected) { observer.unobserve(b); visible.delete(b); }
      if (panel && !panel.button.isConnected) close();
    }

    function configure(payload) {
      const next = declarations(payload);
      const key = next.length ? curLang() + JSON.stringify(next) : "";
      if (signature === key) return;
      signature = key;
      close();
      clearTimeout(badgeTimer);
      lifecycle?.abort();
      observer?.disconnect();
      visible.clear();
      const box = $("#super-thread");
      if (actions.length) box.querySelectorAll(".msg-acts .ma-slot").forEach(slot => slot.remove());
      actions = next;
      if (!actions.length) return;
      lifecycle = new AbortController();
      document.addEventListener("visibilitychange", () => {
        syncView();
        if (!document.hidden && view === "calico") fetchAutoPlugins();
      }, { signal: lifecycle.signal });
      if (actions.some(a => a.summary) && typeof IntersectionObserver === "function") {
        observer = new IntersectionObserver(entries => {
          for (const { target, isIntersecting } of entries) {
            if (isIntersecting && target.isConnected) {
              visible.add(target);
              paint(target);
            } else visible.delete(target);
          }
          scheduleBadges(150);
        });
      }
      hydrate(box.children);
    }
    return { configure, hydrate, syncView };
  })();

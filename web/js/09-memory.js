  // ───────────────────────────── memory: what Calico keeps between sessions
  let memDreamExpanded = false;
  let memInsUndo = null;
  const memFileInflight = new Map(); // path -> Promise<file>
  let memSearchTimer = 0;
  let memSearchAbort = null;
  let memRenderGen = 0;
  let memRenderRAF = 0;
  const MEM_SEARCH_OPEN_CAP = 12;
  const MEM_DONE_PAGE = 60;
  const MEM_SEARCH_HL = "mem-search";
  function cancelMemoryDeferredRender() {
    memRenderGen++;
    if (memRenderRAF && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(memRenderRAF);
      memRenderRAF = 0;
    }
  }
  function cancelMemorySearch() {
    clearTimeout(memSearchTimer);
    memSearchTimer = 0;
    if (memSearchAbort) {
      try { memSearchAbort.abort(); } catch {}
      memSearchAbort = null;
    }
  }
  const kbNum = (n) => (n / 1024).toFixed(1);
  const kbCap = (n) => (n % 1024 === 0 ? String(n / 1024) : (n / 1024).toFixed(1)) + " KB";
  const dayTime = (t) => {
    const d = new Date(t), today = new Date().toDateString(), tmr = new Date(Date.now() + 864e5).toDateString();
    const hm = d.toTimeString().slice(0, 5);
    return d.toDateString() === today ? tx("common.todayTime", "今天 {hm}", { hm }) : d.toDateString() === tmr ? tx("common.tomorrowTime", "明天 {hm}", { hm }) : tx("common.monthDayTime", "{m}月{d}日 {hm}", { m: d.getMonth() + 1, d: d.getDate(), hm });
  };

  function clearMemoryHighlights() {
    try {
      if (typeof CSS !== "undefined" && CSS.highlights) CSS.highlights.delete(MEM_SEARCH_HL);
    } catch {}
  }
  function clearMemInsUndo() {
    if (memInsUndo?.timer) clearTimeout(memInsUndo.timer);
    memInsUndo = null;
  }
  function memQueryTerms(q) {
    return String(q || "").trim().toLowerCase().split(/\s+/).filter(Boolean);
  }
  function countTermHits(haystackLower, terms) {
    let total = 0;
    for (const term of terms) {
      let pos = haystackLower.indexOf(term);
      while (pos !== -1) {
        total++;
        pos = haystackLower.indexOf(term, pos + term.length);
      }
    }
    return total;
  }
  function matchMemoryItem(title, path, text, terms) {
    if (!terms.length) return { matched: true, hits: 0, titleHit: false, bodyHit: false };
    const titleLower = String(title || "").toLowerCase();
    const pathLower = String(path || "").toLowerCase();
    const bodyLower = String(text || "").toLowerCase();
    const combined = titleLower + "\n" + pathLower + "\n" + bodyLower;
    for (const term of terms) {
      if (!combined.includes(term)) return { matched: false, hits: 0, titleHit: false, bodyHit: false };
    }
    const titleHits = countTermHits(titleLower, terms) + (pathLower !== titleLower ? countTermHits(pathLower, terms) : 0);
    const bodyHits = countTermHits(bodyLower, terms);
    return {
      matched: true,
      hits: Math.max(1, titleHits + bodyHits),
      titleHit: titleHits > 0,
      bodyHit: bodyHits > 0,
    };
  }
  function mergeTextRanges(ranges) {
    if (ranges.length <= 1) return ranges;
    ranges.sort((a, b) => a[0] - b[0] || b[1] - a[1]);
    const out = [ranges[0]];
    for (let i = 1; i < ranges.length; i++) {
      const prev = out[out.length - 1], cur = ranges[i];
      if (cur[0] <= prev[1]) prev[1] = Math.max(prev[1], cur[1]);
      else out.push(cur);
    }
    return out;
  }
  function findTermRanges(str, terms) {
    const low = String(str || "").toLowerCase();
    const ranges = [];
    for (const term of terms) {
      if (!term) continue;
      let pos = low.indexOf(term);
      while (pos !== -1) {
        ranges.push([pos, pos + term.length]);
        pos = low.indexOf(term, pos + term.length);
      }
    }
    return mergeTextRanges(ranges);
  }
  function highlightEscapedText(str, terms) {
    const raw = String(str || "");
    if (!terms.length || !raw) return esc(raw);
    const ranges = findTermRanges(raw, terms);
    if (!ranges.length) return esc(raw);
    let out = "", last = 0;
    for (const [s, e] of ranges) {
      out += esc(raw.slice(last, s)) + `<mark class="mem-hl">${esc(raw.slice(s, e))}</mark>`;
      last = e;
    }
    return out + esc(raw.slice(last));
  }
  function buildMemorySnippet(text, terms) {
    if (!terms.length) return "";
    const lines = String(text || "").replace(/\r\n?/g, "\n").split("\n");
    let bestLine = "", bestScore = 0;
    for (const rawLine of lines) {
      const clean = rawLine.replace(/^\s*(?:[#>*\-+]|\d+[.)])\s+/, "").replace(/`|\*\*|__/g, "").trim();
      if (!clean) continue;
      const low = clean.toLowerCase();
      let distinct = 0, total = 0;
      for (const term of terms) {
        let p = low.indexOf(term);
        if (p !== -1) {
          distinct++;
          while (p !== -1) { total++; p = low.indexOf(term, p + term.length); }
        }
      }
      if (distinct > 0) {
        const score = distinct * 100 + Math.min(total, 20);
        if (score > bestScore) { bestScore = score; bestLine = clean; }
      }
    }
    if (!bestLine) return "";
    const ranges = findTermRanges(bestLine, terms);
    const maxLen = 110;
    let slice = bestLine;
    if (bestLine.length > maxLen && ranges.length) {
      const first = ranges[0][0];
      const start = Math.max(0, first - 28);
      const end = Math.min(bestLine.length, start + maxLen);
      slice = (start > 0 ? "…" : "") + bestLine.slice(start, end) + (end < bestLine.length ? "…" : "");
    } else if (bestLine.length > maxLen) {
      slice = bestLine.slice(0, maxLen) + "…";
    }
    return highlightEscapedText(slice, terms);
  }
  function applyMemoryHighlights(root, terms) {
    clearMemoryHighlights();
    if (!root || !terms.length) return;
    if (typeof document.createTreeWalker !== "function" || typeof NodeFilter === "undefined") return;
    const targets = root.querySelectorAll?.(".mem-body, .mem-ins-list, .mem-dream-sum") || [];
    const useCustom = typeof CSS !== "undefined" && !!CSS.highlights && typeof Highlight === "function" && typeof Range === "function";
    const cssRanges = [];
    const MAX_RANGES = 500;
    for (const el of targets) {
      const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
      const nodes = [];
      for (let n = walker.nextNode(); n; n = walker.nextNode()) {
        const p = n.parentElement;
        if (!p || p.closest?.("form.mem-edit, textarea, button, mark.mem-hl, .mem-ins-acts, .mem-ins-tag, .katex-mathml, .rv-card")) continue;
        if (n.nodeValue && n.nodeValue.trim()) nodes.push(n);
      }
      for (const textNode of nodes) {
        const ranges = findTermRanges(textNode.nodeValue, terms);
        if (!ranges.length) continue;
        if (useCustom) {
          for (const [s, e] of ranges) {
            if (cssRanges.length >= MAX_RANGES) break;
            const r = new Range();
            r.setStart(textNode, s);
            r.setEnd(textNode, e);
            cssRanges.push(r);
          }
        } else {
          const frag = document.createDocumentFragment();
          const val = textNode.nodeValue;
          let last = 0;
          for (const [s, e] of ranges) {
            if (s > last) frag.append(val.slice(last, s));
            const mark = document.createElement("mark");
            mark.className = "mem-hl";
            mark.textContent = val.slice(s, e);
            frag.append(mark);
            last = e;
          }
          if (last < val.length) frag.append(val.slice(last));
          textNode.replaceWith(frag);
        }
      }
    }
    if (useCustom && cssRanges.length) {
      try { CSS.highlights.set(MEM_SEARCH_HL, new Highlight(...cssRanges)); } catch {}
    }
  }

  // Parse instructions.md list items without altering file format:
  // ordinary items = explicit rules from the human; items tagged (inferred) = inferred by Calico.
  const INS_INF_PREFIX = /^(?:\*\*|__|`|\s)*[(（\[]\s*inferred\s*[)）\]](?:\*\*|__|`)?\s*[:：\-—–]?\s*/i;
  const INS_INF_SUFFIX = /\s*(?:\*\*|__|`)?[(（\[]\s*inferred\s*[)）\]](?:\*\*|__|`)?\s*([。.;；]?)$/i;
  function stripInferredMarker(text) {
    const s = String(text || "");
    if (INS_INF_PREFIX.test(s)) {
      return { inferred: true, clean: s.replace(INS_INF_PREFIX, "").trim() };
    }
    const m = INS_INF_SUFFIX.exec(s);
    if (m) {
      const punct = m[1] || "";
      const head = s.slice(0, m.index).trimEnd();
      return { inferred: true, clean: (head + (punct && !/[。.;；]$/.test(head) ? punct : "")).trim() };
    }
    return { inferred: false, clean: s.trim() };
  }
  function parseInstructions(src) {
    const raw = String(src || "").replace(/\r\n?/g, "\n");
    const lines = raw.split("\n");
    const explicit = [];
    const inferred = [];
    const extraBlocks = [];
    let inFence = false;
    let curSection = "";
    let sectionIsInferred = false;
    let curProse = [];
    const flushProse = () => {
      const joined = curProse.join("\n").trim();
      if (joined) extraBlocks.push(joined);
      curProse = [];
    };
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      const trimmed = line.trim();
      if (/^```/.test(trimmed)) {
        inFence = !inFence;
        curProse.push(line);
        continue;
      }
      if (inFence) {
        curProse.push(line);
        continue;
      }
      if (!trimmed) {
        flushProse();
        continue;
      }
      if (/^#\s+/.test(trimmed)) {
        flushProse();
        continue;
      }
      const hm = /^#{2,6}\s+(.*)$/.exec(trimmed);
      if (hm) {
        flushProse();
        curSection = hm[1].trim();
        sectionIsInferred = /\binferred\b|推断/i.test(curSection);
        continue;
      }
      const lm = /^(\s{0,1})([-*+]|\d+[.)])\s+(.*)$/.exec(line);
      if (lm) {
        flushProse();
        const baseIndent = lm[1].length;
        const headRaw = lm[3];
        const subLines = [];
        let endLine = i;
        for (let j = i + 1; j < lines.length; j++) {
          const next = lines[j];
          if (!next.trim()) {
            let k = j + 1;
            while (k < lines.length && !lines[k].trim()) k++;
            if (k < lines.length && /^\s{2,}/.test(lines[k]) && !/^#{1,6}\s/.test(lines[k].trim())) {
              subLines.push("");
              continue;
            }
            break;
          }
          const nextIndent = next.match(/^(\s*)/)[1].length;
          if (nextIndent > baseIndent && !/^#{1,6}\s/.test(next.trim())) {
            subLines.push(next);
            endLine = j;
          } else {
            break;
          }
        }
        const parsed = stripInferredMarker(headRaw);
        const isInf = parsed.inferred || sectionIsInferred;
        const cleanHead = parsed.clean || headRaw.trim();
        const bodyMd = subLines.length
          ? cleanHead + "\n" + subLines.map((sl) => sl.replace(/^\s{2}/, "")).join("\n")
          : cleanHead;
        const item = {
          startLine: i,
          endLine,
          inferred: isInf,
          section: curSection,
          text: cleanHead,
          md: bodyMd,
          raw: lines.slice(i, endLine + 1).join("\n"),
        };
        if (isInf) inferred.push(item);
        else explicit.push(item);
        i = endLine;
        continue;
      }
      curProse.push(line);
    }
    flushProse();
    return { explicit, inferred, extraBlocks, total: explicit.length + inferred.length };
  }
  function removeInstructionLines(src, startLine, endLine) {
    const raw = String(src || "").replace(/\r\n?/g, "\n");
    const lines = raw.split("\n");
    const s = Number(startLine);
    const e = Number(endLine);
    if (!Number.isInteger(s) || !Number.isInteger(e) || s < 0 || s >= lines.length || e < s) return raw;
    const clampedEnd = Math.min(lines.length - 1, e);
    const next = [...lines.slice(0, s), ...lines.slice(clampedEnd + 1)];
    const collapsed = [];
    let blankRun = 0;
    for (const l of next) {
      if (!l.trim()) {
        blankRun++;
        if (blankRun <= 1) collapsed.push(l);
      } else {
        blankRun = 0;
        collapsed.push(l);
      }
    }
    const out = collapsed.join("\n").replace(/\n+$/, "");
    return out ? out + "\n" : "";
  }
  function lineRangeOffsets(src, startLine, endLine) {
    const raw = String(src || "").replace(/\r\n?/g, "\n");
    const lines = raw.split("\n");
    let offset = 0, start = 0, end = raw.length;
    for (let i = 0; i < lines.length; i++) {
      if (i === startLine) start = offset;
      const lineEnd = offset + lines[i].length;
      if (i === endLine) { end = lineEnd; break; }
      offset = lineEnd + 1;
    }
    return { start, end };
  }

  function formatDreamStamp(name) {
    const base = String(name || "").replace(/\.md$/i, "");
    const m = /^(\d{4}-\d{2}-\d{2})-(\d{2})(\d{2})$/.exec(base);
    return m ? `${m[1]} ${m[2]}:${m[3]}` : base;
  }
  function extractDreamSummary(dream) {
    if (!dream) return null;
    if (!dream.text) {
      const preview = String(dream.preview || "").trim();
      if (!preview) return null;
      const plainOne = stripThreadMarkdownLine(preview);
      return {
        name: dream.name,
        stamp: formatDreamStamp(dream.name),
        headline: preview,
        oneLine: plainOne,
        points: [],
        hasMore: true,
      };
    }
    const lines = String(dream.text).replace(/\r\n?/g, "\n").split("\n");
    let headline = "";
    const points = [];
    const extraProse = [];
    let meaningfulLines = 0;
    let inFence = false;
    for (const raw of lines) {
      const t = raw.trim();
      if (/^```/.test(t)) { inFence = !inFence; continue; }
      if (inFence || !t || /^#{1,6}\s+/.test(t) || /^[-*_]{3,}$/.test(t)) continue;
      meaningfulLines++;
      const bulletM = /^(?:[-*+]|\d+[.)])\s+(.*)$/.exec(t);
      if (bulletM) {
        const clean = bulletM[1].replace(/^>\s*/, "").trim();
        if (!clean) continue;
        if (!headline && points.length === 0) headline = clean;
        else if (points.length < 3) points.push(clean);
        continue;
      }
      const prose = t.replace(/^>\s*/, "").trim();
      if (!prose) continue;
      if (!headline) headline = prose;
      else if (extraProse.length < 2) extraProse.push(prose);
    }
    const items = points.length ? points : extraProse;
    if (!headline && !items.length) return null;
    const shownCount = (headline ? 1 : 0) + items.length;
    const plainOne = stripThreadMarkdownLine(headline || items[0] || "");
    return {
      name: dream.name,
      stamp: formatDreamStamp(dream.name),
      headline,
      oneLine: plainOne,
      points: items.slice(0, 3),
      hasMore: meaningfulLines > shownCount || /```|^#{1,6}\s/m.test(dream.text) || dream.text.length > 260,
    };
  }

  function renderInstructionItemHTML(item, terms) {
    const itemHit = terms.length > 0 && matchMemoryItem("", "", item.raw, terms).matched;
    const secTag = item.section && !/\binferred\b|推断/i.test(item.section)
      ? `<span class="mem-ins-sec">${esc(item.section)}</span>`
      : "";
    return `<li class="mem-ins-item${item.inferred ? " is-inferred" : ""}${itemHit ? " is-match" : ""}" data-line="${item.startLine}" data-end-line="${item.endLine}">
      ${item.inferred ? `<span class="mem-ins-tag">${esc(tx("mem.insInferredTag", "推断"))}</span>` : `<span class="mem-ins-bullet" aria-hidden="true"></span>`}
      <div class="mem-ins-main">
        <div class="mem-ins-text">${md(item.md)}</div>
        ${secTag}
      </div>
      <div class="mem-ins-acts">
        <button type="button" class="mem-ins-btn" data-act="mem-ins-edit" data-line="${item.startLine}" data-end-line="${item.endLine}" title="${esc(tx("mem.insEditTitle", "在原文中定位编辑"))}">${esc(tx("common.edit", "编辑"))}</button>
        ${item.inferred ? `<button type="button" class="mem-ins-btn is-del" data-act="mem-ins-del" data-line="${item.startLine}" data-end-line="${item.endLine}" title="${esc(tx("mem.insDelTitle", "删除这条推断习惯并保存"))}">${esc(tx("mem.insDelBtn", "删掉"))}</button>` : ""}
      </div>
    </li>`;
  }
  function instructionsPreviewParts(f, terms, firstLimit = 0) {
    const parsed = parseInstructions(f.text);
    const undoBar = memInsUndo ? `<div class="mem-ins-undo" role="status">
        <span class="mem-ins-undo-msg">${esc(tx("mem.insUndoMsg", "已移除「{label}」", { label: memInsUndo.label }))}</span>
        <button type="button" class="mem-ins-btn" data-act="mem-ins-undo">${esc(tx("common.undo", "撤销"))}</button>
      </div>` : "";
    if (!parsed.total) {
      if (parsed.extraBlocks.length) return { html: undoBar + md(f.text), deferred: [] };
      return { html: `${undoBar}<div class="mem-ins-empty muted">${esc(tx("mem.insEmptyDetail", "还没有长期约定。聊天里直接告诉 Calico「以后都……」，它会记在这里；也可以点下方「编辑」直接写。"))}</div>`, deferred: [] };
    }
    const expHeadHtml = parsed.explicit.length
      ? `<div class="mem-ins-gh"><span>${esc(tx("mem.insExplicitHeading", "你亲口说的"))}<span class="mem-ins-gh-cnt">${parsed.explicit.length}</span></span></div>`
      : "";
    const infHeadHtml = parsed.inferred.length
      ? `<div class="mem-ins-gh">
          <span>${esc(tx("mem.insInferredHeading", "Calico 从对话中推断的"))}<span class="mem-ins-gh-cnt">${parsed.inferred.length}</span></span>
        <span class="mem-ins-gh-note">${tx("mem.insInferredNoteHtml", "原文标有 <code>(inferred)</code> · 猜错可一键删掉或编辑")}</span>
        </div>`
      : "";
    if (!firstLimit || parsed.total <= firstLimit) {
      const explicitBlock = parsed.explicit.length ? `<section class="mem-ins-group" data-ins-group="explicit">${expHeadHtml}<ul class="mem-ins-list">${parsed.explicit.map((it) => renderInstructionItemHTML(it, terms)).join("")}</ul></section>` : "";
      const inferredBlock = parsed.inferred.length ? `<section class="mem-ins-group" data-ins-group="inferred">${infHeadHtml}<ul class="mem-ins-list">${parsed.inferred.map((it) => renderInstructionItemHTML(it, terms)).join("")}</ul></section>` : "";
      const extraBlock = parsed.extraBlocks.length ? `<div class="mem-ins-extra">${md(parsed.extraBlocks.join("\n\n"))}</div>` : "";
      return { html: `<div class="mem-ins-wrap">${undoBar}${explicitBlock}${inferredBlock}${extraBlock}</div>`, deferred: [] };
    }
    const CHUNK = 14;
    const expInit = parsed.explicit.slice(0, firstLimit);
    const expRest = parsed.explicit.slice(expInit.length);
    const infRoom = Math.max(0, firstLimit - expInit.length);
    const infInit = parsed.inferred.slice(0, infRoom);
    const infRest = parsed.inferred.slice(infInit.length);
    const explicitBlock = parsed.explicit.length
      ? `<section class="mem-ins-group" data-ins-group="explicit">${expHeadHtml}<ul class="mem-ins-list">${expInit.map((it) => renderInstructionItemHTML(it, terms)).join("")}</ul></section>`
      : "";
    const inferredMounted = infInit.length > 0;
    const inferredBlock = inferredMounted
      ? `<section class="mem-ins-group" data-ins-group="inferred">${infHeadHtml}<ul class="mem-ins-list">${infInit.map((it) => renderInstructionItemHTML(it, terms)).join("")}</ul></section>`
      : "";
    const deferred = [];
    for (let i = 0; i < expRest.length; i += CHUNK) {
      const slice = expRest.slice(i, i + CHUNK);
      deferred.push({ targetSel: '[data-ins-group="explicit"] > .mem-ins-list', build: () => slice.map((it) => renderInstructionItemHTML(it, terms)).join("") });
    }
    if (infRest.length) {
      if (!inferredMounted) {
        const firstInf = infRest.slice(0, CHUNK);
        deferred.push({ targetSel: ".mem-ins-wrap", build: () => `<section class="mem-ins-group" data-ins-group="inferred">${infHeadHtml}<ul class="mem-ins-list">${firstInf.map((it) => renderInstructionItemHTML(it, terms)).join("")}</ul></section>` });
        for (let i = CHUNK; i < infRest.length; i += CHUNK) {
          const slice = infRest.slice(i, i + CHUNK);
          deferred.push({ targetSel: '[data-ins-group="inferred"] > .mem-ins-list', build: () => slice.map((it) => renderInstructionItemHTML(it, terms)).join("") });
        }
      } else {
        for (let i = 0; i < infRest.length; i += CHUNK) {
          const slice = infRest.slice(i, i + CHUNK);
          deferred.push({ targetSel: '[data-ins-group="inferred"] > .mem-ins-list', build: () => slice.map((it) => renderInstructionItemHTML(it, terms)).join("") });
        }
      }
    }
    if (parsed.extraBlocks.length) {
      deferred.push({ targetSel: ".mem-ins-wrap", build: () => `<div class="mem-ins-extra">${md(parsed.extraBlocks.join("\n\n"))}</div>` });
    }
    return { html: `<div class="mem-ins-wrap">${undoBar}${explicitBlock}${inferredBlock}</div>`, deferred };
  }
  function instructionsPreviewHTML(f, terms) {
    return instructionsPreviewParts(f, terms, 0).html;
  }

  const DONE_WEEKDAY_KEYS = ["timer.weekdaySun", "timer.weekdayMon", "timer.weekdayTue", "timer.weekdayWed", "timer.weekdayThu", "timer.weekdayFri", "timer.weekdaySat"];
  const DONE_WEEKDAY_ZH = ["周日", "周一", "周二", "周三", "周四", "周五", "周六"];
  const doneWeekday = (idx) => tx(DONE_WEEKDAY_KEYS[idx] || "", DONE_WEEKDAY_ZH[idx] || "");
  function resolveDoneDate(f) {
    if (f?.mod) {
      const d = new Date(f.mod);
      if (!Number.isNaN(d.getTime())) return d;
    }
    const m = String(f?.name || "").match(/(20\d{2})[-_]?(\d{2})[-_]?(\d{2})/);
    if (m) {
      const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]));
      if (!Number.isNaN(d.getTime())) return d;
    }
    return null;
  }
  function bucketDoneMemoryItems(items, nowDate = new Date()) {
    const now = nowDate instanceof Date && !Number.isNaN(nowDate.getTime()) ? nowDate : new Date();
    const todayStart = new Date(now.getFullYear(), now.getMonth(), now.getDate());
    const nowY = now.getFullYear();
    const nowM = now.getMonth();
    const map = new Map();
    const list = [];
    for (const item of items || []) {
      const f = item?.f || item;
      const d = resolveDoneDate(f);
      let key = "done:unknown", label = tx("mem.bucketEarlier", "更早"), kind = "month";
      if (d) {
        const y = d.getFullYear(), m = d.getMonth(), day = d.getDate();
        const itemDay = new Date(y, m, day);
        const diffDays = Math.round((todayStart - itemDay) / 86400000);
        if (diffDays < 7) {
          kind = "day";
          key = `done:day:${y}-${pad2(m + 1)}-${pad2(day)}`;
          if (diffDays <= 0) label = tx("mem.bucketToday", "今天");
          else if (diffDays === 1) label = tx("mem.bucketYesterday", "昨天");
          else label = `${pad2(m + 1)}-${pad2(day)} ${doneWeekday(d.getDay())}`;
        } else if (y === nowY && m === nowM) {
          kind = "week";
          const weekIdx = Math.floor((day - 1) / 7) + 1;
          key = `done:week:${y}-${pad2(m + 1)}-w${weekIdx}`;
          label = tx("mem.bucketWeek", "{m} 月第 {w} 周", { y, m: m + 1, w: weekIdx });
        } else {
          kind = "month";
          key = `done:month:${y}-${pad2(m + 1)}`;
          label = tx("mem.bucketMonth", "{y} 年 {m} 月", { y, m: m + 1 });
        }
      }
      let bucket = map.get(key);
      if (!bucket) {
        bucket = { key, label, kind, items: [] };
        map.set(key, bucket);
        list.push(bucket);
      }
      bucket.items.push(item);
    }
    return list;
  }

  let _crewIdxWorkers = null;
  let _crewIdxLen = -1;
  let _crewIdxCache = null;
  function getCrewIndex() {
    const ws = typeof allKnownWorkers === "function" ? allKnownWorkers() : (__S.sup.workers || []);
    if (_crewIdxWorkers === ws && _crewIdxLen === ws.length && _crewIdxCache) return _crewIdxCache;
    const latest = new Map();
    const latestTs = new Map();
    for (const w of ws) {
      if (!w?.name) continue;
      const ts = Date.parse(w.created_at) || 0;
      const prev = latest.get(w.name);
      if (!prev
        || (prev.ended && !w.ended)
        || (!!prev.ended === !!w.ended && !!prev._indexOnly && !w._indexOnly)
        || (!!prev.ended === !!w.ended && !!prev._indexOnly === !!w._indexOnly && ts > (latestTs.get(w.name) || 0))) {
        latest.set(w.name, w);
        latestTs.set(w.name, ts);
      }
    }
    const wordMap = new Map();
    const special = [];
    for (const [name, w] of latest) {
      if (/^[\w-]+$/.test(name)) {
        wordMap.set(name, w);
      } else {
        special.push({ w, re: new RegExp(`(^|[^\\w-])${name.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}(?![\\w-])`) });
      }
    }
    _crewIdxWorkers = ws;
    _crewIdxLen = ws.length;
    _crewIdxCache = { wordMap, special };
    return _crewIdxCache;
  }

  function renderMemCrewHTML(text) {
    if (!text) return "";
    const { wordMap, special } = getCrewIndex();
    if (!wordMap.size && !special.length) return "";
    const matched = [];
    const seen = new Set();
    if (wordMap.size) {
      const tokens = String(text).match(/[\w-]+/g);
      if (tokens) {
        for (const tok of tokens) {
          if (seen.has(tok)) continue;
          const w = wordMap.get(tok);
          if (w) {
            seen.add(tok);
            matched.push(w);
          }
        }
      }
    }
    for (const sp of special) {
      if (!seen.has(sp.w.name) && sp.re.test(text)) {
        seen.add(sp.w.name);
        matched.push(sp.w);
      }
    }
    if (!matched.length) return "";
    return `<span class="mem-crew">${matched.map((w) => {
      const pane = !w.ended && paneOf(w.name), past = !pane && archiveForWorker(w);
      const href = pane ? `#/p/${encodeURIComponent(pane)}` : past ? `#/h/${encodeURIComponent(past.id)}` : `#/w/${encodeURIComponent(w.name)}`;
      const st = workerStatus(w);
      const disp = workerDisplayName(w);
      const lastErr = (st === "error" || st === "retrying") ? effectiveAgentLastError(getAgentByName().get(w.name), w) : "";
      const stLabel = (st !== "error" && st !== "failed" && isWorkerAborted(w, past)) ? tx("dispatch.stopped", "已中止") : (STATUS_LABEL[st] || st);
      const tip = [w.name, KIND_LABEL[w.kind] || w.kind, stLabel, lastErr].filter(Boolean).join(" · ");
      return `<a href="${href}" data-open-worker="${esc(w.name)}"${pane ? ` data-pane-id="${esc(pane)}"` : ""}${past ? ` data-hist-id="${esc(past.id)}"` : ""} title="${esc(tip)}"><span class="dot ${esc(st)}"></span>${esc(disp)}</a>`;
    }).join("")}</span>`;
  }

  function memoryTaskTargetState(name) {
    const p = String(name || "");
    if (/^tasks\/[^/]+\.md$/.test(p) && !/^tasks\/index\.md$/i.test(p)) return "done";
    if (/^tasks\/done\/[^/]+\.md$/.test(p) && !/^tasks\/done\/index\.md$/i.test(p)) return "active";
    return "";
  }

  function renderMemTaskStateBtnHTML(path, targetState, displayName, extraCls = "") {
    if (!path || (targetState !== "active" && targetState !== "done")) return "";
    const isRestore = targetState === "active";
    const text = isRestore ? tx("mem.taskRestoreBtn", "恢复到进行中") : tx("mem.taskArchiveBtn", "归档");
    const label = String(displayName || path.replace(/^tasks\/(?:done\/)?/, "")).trim();
    const aria = isRestore
      ? tx("mem.taskRestoreAria", "恢复到进行中：{name}", { name: label })
      : tx("mem.taskArchiveAria", "归档：{name}", { name: label });
    const cls = `mem-task-act${isRestore ? " is-restore" : " is-archive"}${extraCls ? " " + extraCls : ""}`;
    return `<button type="button" class="${cls}" data-act="mem-task-state" data-path="${esc(path)}" data-target-state="${targetState}" aria-label="${esc(aria)}">${esc(text)}</button>`;
  }

  function memToolsHTML(f, wantCrew) {
    const targetState = f && !f.legacy ? memoryTaskTargetState(f.name) : "";
    const displayName = f?.title || memTitleFromText(f?.text || "") || String(f?.name || "").replace(/^tasks\/(?:done\/)?/, "");
    const stateBtn = targetState ? renderMemTaskStateBtnHTML(f.name, targetState, displayName) : "";
    return `<div class="mem-tools">${wantCrew ? renderMemCrewHTML(f.text) : ""}<span class="muted grow">${esc(tx("mem.updatedAt", "{time} 更新", { time: dayTime(f.mod) }))}</span>${stateBtn}<button type="button" class="btn small" data-act="mem-edit">${esc(tx("common.edit", "编辑"))}</button></div>`;
  }

  function resolveCachedMemFile(path, kind = "file") {
    const key = kind === "dream" ? `dreams/${path}` : path;
    const cached = memFileCache.get(key);
    if (kind === "dream") {
      const d = (__S.memData?.dreams || []).find((x) => x.name === path)
        || (__S.memSearchRemote?.dreams || []).find((x) => x.name === path);
      if (cached) return { ...(d || { name: path }), ...cached, name: path, summary_only: false };
      return d || null;
    }
    const f = (__S.memData?.files || []).find((x) => x.name === path)
      || (memDoneState.files || []).find((x) => x.name === path)
      || (__S.memSearchRemote?.files || []).find((x) => x.name === path);
    if (cached) return { ...(f || { name: path }), ...cached, name: path, summary_only: false };
    return f || null;
  }

  function memFileHasBody(f) {
    if (!f || f.summary_only) return false;
    return typeof f.text === "string" ? (f.text.length > 0 || f.size === 0) : f.size === 0;
  }

  async function ensureMemFileText(path, kind = "file") {
    const existing = resolveCachedMemFile(path, kind);
    if (memFileHasBody(existing)) {
      return existing;
    }
    const reqPath = kind === "dream" ? `dreams/${path}` : path;
    const inflight = memFileInflight.get(reqPath);
    if (inflight) return inflight;
    const p = api(`/api/super/memory/file?path=${encodeURIComponent(reqPath)}`).then((res) => {
      const f = res?.file;
      if (!f) throw new Error(tx("mem.notFound", "未找到记忆文件"));
      const entry = {
        text: f.text || "",
        size: f.size ?? existing?.size ?? 0,
        mod: f.mod || existing?.mod,
        title: f.title || existing?.title || memTitleFromText(f.text || ""),
        preview: f.preview || existing?.preview || memFirstLine(f.text || "", ""),
      };
      memFileCache.set(reqPath, entry);
      if (existing) {
        existing.text = entry.text;
        existing.size = entry.size;
        existing.mod = entry.mod;
        existing.title = entry.title;
        existing.preview = entry.preview;
        existing.summary_only = false;
      }
      return { ...(existing || f), ...entry, name: kind === "dream" ? path : (f.name || path), summary_only: false };
    }).finally(() => {
      if (memFileInflight.get(reqPath) === p) memFileInflight.delete(reqPath);
    });
    memFileInflight.set(reqPath, p);
    return p;
  }

  function ensureMemoryEditForm(box, text) {
    if (!box) return null;
    let form = box.querySelector?.("form.mem-edit");
    if (!form) {
      form = document.createElement("form");
      form.className = "mem-edit";
      form.hidden = true;
      form.innerHTML = `<textarea name="text" spellcheck="false"></textarea>
        <div class="form-actions"><span class="muted grow">${esc(tx("mem.editEffectNote", "Calico 下次读这个文件时生效。"))}</span><button type="button" class="btn small" data-act="mem-cancel">${esc(tx("common.cancel", "取消"))}</button><button class="btn primary small">${esc(tx("common.save", "保存"))}</button></div>`;
      box.append(form);
    }
    const ta = form.querySelector?.("textarea");
    if (ta && typeof text === "string") ta.value = text;
    return form;
  }

  async function hydrateMemoryFold(detailsEl) {
    if (!detailsEl || !detailsEl.open) return;
    const viewEl = detailsEl.querySelector?.('[data-view][data-mem-lazy="1"]');
    if (!viewEl) return;
    const kind = viewEl.dataset?.memKind === "dream" ? "dream" : "file";
    const path = kind === "dream"
      ? String(detailsEl.dataset?.memKey || "").replace(/^dream:/, "")
      : String(detailsEl.dataset?.path || "");
    if (!path) return;
    const wantCrew = viewEl.dataset?.memCrew === "1";
    const wantEdit = viewEl.dataset?.memEdit === "1";
    const stripH1 = viewEl.dataset?.memStripH1 === "1";
    const customKind = viewEl.dataset?.memCustom || "";
    if (viewEl.dataset.memLoading === "1") return;
    const cached = resolveCachedMemFile(path, kind);
    const hasBody = memFileHasBody(cached);
    if (!hasBody) {
      viewEl.dataset.memLoading = "1";
      viewEl.innerHTML = `<div class="mem-lazy-hint muted">${esc(tx("mem.loadingBody", "加载正文…"))}</div>`;
    }
    let file = cached;
    try {
      if (!hasBody) file = await ensureMemFileText(path, kind);
    } catch (err) {
      delete viewEl.dataset.memLoading;
      if (detailsEl.isConnected) viewEl.innerHTML = `<div class="mem-lazy-hint muted">${esc(err.message || tx("common.loadFailed", "加载失败"))}</div>`;
      return;
    }
    delete viewEl.dataset.memLoading;
    if (!detailsEl.isConnected || !file) return;
    viewEl.removeAttribute("data-mem-lazy");
    const terms = memQueryTerms(__S.memQuery);
    if (customKind === "instructions") {
      viewEl.innerHTML = instructionsPreviewHTML(file, terms);
    } else {
      viewEl.innerHTML = md(stripH1 ? stripLeadingMemHeading(file.text || "") : (file.text || ""));
    }
    hydrateRichContent(viewEl);
    gmIn(viewEl, "is-gm-swap");
    if (wantEdit && !detailsEl.querySelector?.(".mem-tools")) {
      viewEl.insertAdjacentHTML?.("afterend", memToolsHTML(file, wantCrew));
    }
    if (terms.length) applyMemoryHighlights($("#mem-content"), terms);
  }

  function renderDoneBucketsInnerHTML(doneItems, doneTotal, hasMore, searching, terms, cardFn) {
    const doneBuckets = bucketDoneMemoryItems(doneItems);
    const bucketsHtml = doneBuckets.map((b, bi) => {
      const openBucket = searching || (bi === 0 && b.kind === "day");
      return `<details class="mem-done-bucket" ${openBucket ? "open" : ""} data-mem-key="${esc(b.key)}" data-done-bucket="${esc(b.kind)}"><summary><span class="mem-done-bname">${esc(b.label)}</span><span class="mem-done-bcnt">${esc(tx("mem.doneCount", "{n} 件", { n: b.items.length }))}</span></summary><div class="mem-done-blist">${b.items.map(({ f, hit }) => cardFn(f, { label: f.name.replace(/^tasks\/done\//, ""), crew: true }, hit)).join("")}</div></details>`;
    }).join("");
    const moreHtml = !searching && hasMore && doneTotal > doneItems.length
      ? `<div class="mem-more-row"><button type="button" class="btn small mem-more-btn" data-act="mem-done-more">${esc(tx("mem.doneLoadMore", "加载更早归档（已显示 {shown} / {total} 件）", { shown: doneItems.length, total: doneTotal }))}</button></div>`
      : "";
    return bucketsHtml + moreHtml;
  }

  async function loadMoreDoneMemory(detailsEl, { reset = false } = {}) {
    if (memDoneState.loading) return;
    memDoneState.loading = true;
    const container = detailsEl?.querySelector?.(".mem-done-buckets");
    const moreBtn = container?.querySelector?.('[data-act="mem-done-more"]');
    if (moreBtn) { moreBtn.disabled = true; moreBtn.textContent = tx("common.loading", "加载中…"); }
    else if (reset && container && !memDoneState.files.length) {
      container.innerHTML = `<div class="mem-lazy-hint muted">${esc(tx("mem.doneLoadingList", "加载归档列表…"))}</div>`;
    }
    const offset = reset ? 0 : memDoneState.files.length;
    try {
      const res = await api(`/api/super/memory/done?offset=${offset}&limit=${MEM_DONE_PAGE}`);
      const batch = Array.isArray(res?.files) ? res.files : [];
      if (reset) {
        memDoneState.files = batch;
      } else {
        const seen = new Set(memDoneState.files.map((x) => x.name));
        for (const f of batch) {
          if (!seen.has(f.name)) {
            seen.add(f.name);
            memDoneState.files.push(f);
          }
        }
      }
      memDoneState.total = Math.max(Number(res?.total) || 0, memDoneState.files.length);
      memDoneState.hasMore = !!res?.has_more;
      memDoneState.loaded = true;
      memDoneState.version = __S.memData?.version || "";
      if (detailsEl?.isConnected && container && __S.view === "auto" && __S.autoTab === "memory" && !__S.memQuery.trim()) {
        detailsEl.removeAttribute("data-done-lazy");
        const prevOpen = snapshotOpenMemoryKeys(container);
        const firstLoad = reset && offset === 0 && !prevOpen.size;
        const doneItems = memDoneState.files.map((f) => ({ f, hit: null }));
        const renderDoneCard = (f, o) => renderMemoryCardHTML(f, o, null, [], { searching: false, forceOpen: false });
        container.innerHTML = renderDoneBucketsInnerHTML(doneItems, memDoneState.total, memDoneState.hasMore, false, [], renderDoneCard);
        gmIn(container, "is-gm-swap");
        if (!firstLoad && prevOpen.size) {
          restoreOpenMemoryKeys(container, prevOpen);
          // Re-hydrate any already-open card inside the preserved buckets.
          for (const openFold of container.querySelectorAll?.("details.mem-fold[open]") || []) {
            hydrateMemoryFold(openFold);
          }
        }
      }
    } catch (err) {
      if (container && reset && !memDoneState.files.length) {
        container.innerHTML = `<div class="mem-lazy-hint muted">${esc(err.message || tx("common.loadFailed", "加载失败"))}</div>`;
      } else {
        toast(err.message || tx("mem.doneLoadFailed", "加载归档失败"), "attn");
      }
    } finally {
      memDoneState.loading = false;
      const btn = detailsEl?.querySelector?.('[data-act="mem-done-more"]');
      if (btn) {
        btn.disabled = false;
        btn.textContent = tx("mem.doneLoadMore", "加载更早归档（已显示 {shown} / {total} 件）", { shown: memDoneState.files.length, total: memDoneState.total });
      }
    }
  }

  function buildRemoteSearchMemoryView(base, remote) {
    return {
      ...base,
      files: remote.files || [],
      dreams: remote.dreams || [],
      done_count: (remote.files || []).filter((f) => f.name.startsWith("tasks/done/")).length,
      _isRemoteSearch: true,
      _searchTotalFiles: remote.totalFiles,
      _searchTotalHits: remote.totalHits,
      _searchTruncated: remote.truncated,
    };
  }

  function cleanMemInline(s) {
    return String(s || "")
      .replace(/\[([^\]\n]+)\]\((?:[^()\n]|\([^()\n]*\))+\)/g, "$1")
      .replace(/`|\*\*|__|~~/g, "")
      .replace(/\s+/g, " ")
      .trim();
  }

  function memTitleFromText(t) {
    const lines = String(t || "").replace(/^\uFEFF/, "").replace(/\r\n?/g, "\n").split("\n");
    for (const raw of lines) {
      const s = raw.trim();
      if (!s) continue;
      const m = /^#{1,2}[ \t]+(.+)$/.exec(s);
      if (!m) return "";
      return cleanMemInline(m[1].replace(/\s+#+\s*$/, ""));
    }
    return "";
  }

  function memFirstLine(t, dflt = "") {
    const lines = String(t || "").replace(/^\uFEFF/, "").replace(/\r\n?/g, "\n").split("\n");
    let inFence = false;
    let stubFallback = "";
    for (const raw of lines) {
      const s = raw.trim();
      if (/^(?:```|~~~)/.test(s)) { inFence = !inFence; continue; }
      if (inFence || !s || /^#/.test(s) || /^[-*_]{3,}$/.test(s)) continue;
      let line = s.replace(/^[>*\-+\s]+/, "").replace(/^\d+[.)]\s+/, "").replace(/^\[[ xX]\]\s*/, "");
      line = cleanMemInline(line);
      if (!line) continue;
      if (/[:：]$/.test(line) && Array.from(line).length <= 24) {
        if (!stubFallback) stubFallback = line;
        continue;
      }
      return line;
    }
    return stubFallback || dflt;
  }

  const memNormKey = (s) => String(s || "").toLowerCase().replace(/\.md$/i, "").replace(/[\s\-_./:：()（）\[\]【】]+/g, "");

  function isRedundantMemTitle(title, label, fileName) {
    const t = String(title || "").trim();
    if (!t) return true;
    const low = t.toLowerCase();
    if (/^(?:instructions from the human|what calico recently told the human\b)/.test(low)) return true;
    const tKey = memNormKey(t);
    if (!tKey) return true;
    const stem = String(label || fileName || "").replace(/^.*\//, "").replace(/\.md$/i, "");
    if (stem && tKey === memNormKey(stem)) return true;
    return false;
  }

  function stripLeadingMemHeading(text) {
    const norm = String(text || "").replace(/^\uFEFF/, "").replace(/\r\n?/g, "\n");
    const lines = norm.split("\n");
    let i = 0;
    while (i < lines.length && !lines[i].trim()) i++;
    if (i >= lines.length) return norm;
    const first = lines[i].trim();
    if (!/^#{1,2}[ \t]+.+$/.test(first)) return norm;
    if (/\]\([^)]+\)/.test(first)) return norm;
    let j = i + 1;
    while (j < lines.length && !lines[j].trim()) j++;
    const rest = lines.slice(j).join("\n");
    return rest.trim() ? rest : norm;
  }

  function resolveMemoryCardTitle(fUse, label, o = {}) {
    if (o.sub !== undefined) {
      return { subText: String(o.sub), usedHeadingTitle: false };
    }
    const bodyPreview = (fUse.preview != null && fUse.preview !== "") ? fUse.preview : memFirstLine(fUse.text || "", "");
    if (o.preferPreview) {
      return { subText: bodyPreview, usedHeadingTitle: false };
    }
    const rawTitle = (fUse.title != null && fUse.title !== "") ? fUse.title : memTitleFromText(fUse.text || "");
    if (rawTitle && !isRedundantMemTitle(rawTitle, label, fUse.name)) {
      return { subText: rawTitle, usedHeadingTitle: true };
    }
    return { subText: bodyPreview, usedHeadingTitle: false };
  }

  function renderMemoryCardHTML(f, o = {}, hit = null, terms = [], ctx = {}) {
    const searching = !!ctx.searching;
    const edit = !f.legacy && o.edit !== false;
    const label = o.label || f.name;
    const resolved = memFileCache.get(f.name);
    const fUse = resolved ? { ...f, ...resolved, name: f.name, summary_only: false } : f;
    const hasBody = memFileHasBody(fUse);
    const { subText, usedHeadingTitle } = resolveMemoryCardTitle(fUse, label, o);
    const titleMatches = !!(searching && subText && findTermRanges(subText, terms).length);
    const snipFallback = fUse.snippet || fUse.preview || "";
    const snipHtml = searching && !titleMatches && hit?.bodyHit
      ? (buildMemorySnippet(fUse.text || snipFallback, terms) || (snipFallback ? highlightEscapedText(snipFallback, terms) : ""))
      : "";
    const subHtml = snipHtml ? snipHtml : (searching ? highlightEscapedText(subText, terms) : esc(subText));
    const labelHtml = searching ? highlightEscapedText(label, terms) : esc(label);
    const hitBadge = searching && hit ? `<span class="mem-hit-cnt">${esc(tx("mem.hitSpots", "{n} 处", { n: hit.hits }))}</span>` : "";
    const modText = o.showMod && fUse.mod && !Number.isNaN(new Date(fUse.mod).getTime()) ? dayTime(fUse.mod) : "";
    const modHtml = modText ? `<span class="muted mem-mod">${esc(modText)}</span>` : "";
    const chevHtml = o.showChevron ? `<svg class="mem-chev" viewBox="0 0 16 16" aria-hidden="true"><path d="M4.25 6.25L8 10l3.75-3.75"/></svg>` : "";
    const stripH1 = !o.customBody && usedHeadingTitle && !snipHtml;
    const isLabelOnly = !subHtml;
    const wantOpen = ctx.forceOpen !== undefined ? !!ctx.forceOpen : (searching ? true : !!o.open);
    const foldCls = `mem-fold${isLabelOnly ? " is-label-only" : ""}${o.plain ? " is-plain" : ""}`;
    const summaryHtml = `<summary><span class="grow mem-sub${snipHtml ? " is-snip" : ""}">${subHtml}</span><span class="mem-name" title="${esc(fUse.name)}">${labelHtml}</span><span class="mem-meta-r">${hitBadge}<span class="muted mem-size">${kb(fUse.size)}</span>${modHtml}${chevHtml}</span></summary>`;
    const taskTargetState = !f.legacy ? memoryTaskTargetState(fUse.name) : "";
    const rowActionHtml = taskTargetState ? renderMemTaskStateBtnHTML(fUse.name, taskTargetState, subText || label, "mem-task-row-act") : "";
    const customAttr = o.customKind ? ` data-mem-custom="${esc(o.customKind)}"` : "";
    const detailsHtml = wantOpen && hasBody
      ? `<details class="${foldCls}" open data-path="${esc(fUse.name)}" data-mem-key="file:${esc(fUse.name)}">${summaryHtml}
        <div class="mem-body msg assistant" data-view>${o.customBody ? o.customBody(fUse) : md(stripH1 ? stripLeadingMemHeading(fUse.text || "") : (fUse.text || ""))}</div>
        ${edit ? memToolsHTML(fUse, !!o.crew) : ""}
      </details>`
      : wantOpen
      ? `<details class="${foldCls}" open data-path="${esc(fUse.name)}" data-mem-key="file:${esc(fUse.name)}">${summaryHtml}
      <div class="mem-body msg assistant" data-view data-mem-lazy="1" data-mem-crew="${o.crew ? "1" : ""}" data-mem-edit="${edit ? "1" : ""}" data-mem-strip-h1="${stripH1 ? "1" : ""}"${customAttr} data-mem-kind="file"><div class="mem-lazy-hint muted">${esc(tx("mem.loadingBody", "加载正文…"))}</div></div>
    </details>`
      : `<details class="${foldCls}" data-path="${esc(fUse.name)}" data-mem-key="file:${esc(fUse.name)}">${summaryHtml}
      <div class="mem-body msg assistant" data-view data-mem-lazy="1" data-mem-crew="${o.crew ? "1" : ""}" data-mem-edit="${edit ? "1" : ""}" data-mem-strip-h1="${stripH1 ? "1" : ""}"${customAttr} data-mem-kind="file"></div>
    </details>`;
    return rowActionHtml ? `<div class="mem-task-row">${detailsHtml}${rowActionHtml}</div>` : detailsHtml;
  }

  function renderDreamOutcome(outcome) {
    let label;
    switch (outcome) {
      case "ok": label = tx("mem.dreamOutcomeOK", "成功"); break;
      case "skipped": label = tx("mem.dreamOutcomeSkipped", "跳过"); break;
      case "failed": label = tx("mem.dreamOutcomeFailed", "失败"); break;
      case "recovered":
        label = tx("mem.dreamOutcomeInterrupted", "已中断");
        outcome = "failed";
        break;
      default: return "";
    }
    return `<span class="mem-dream-outcome is-${outcome}">${esc(label)}</span>`;
  }

  function renderMemoryHTML(r, query = "", opts = null) {
    const staged = !!opts?.staged;
    const files = r.files || [];
    const dreams = r.dreams || [];
    const terms = memQueryTerms(query);
    const searching = terms.length > 0;
    const by = (f) => files.filter(f);
    const dreamOutcome = renderDreamOutcome(r.last_dream_outcome);
    const lastDreamTime = r.last_dream && !["failed", "recovered"].includes(r.last_dream_outcome) ? dayTime(r.last_dream) : "";
    const lastDream = [esc(lastDreamTime), dreamOutcome].filter(Boolean).join(" ") || esc(tx("mem.dreamNever", "还没有"));
    const nextDream = r.next_dream ? tx("mem.dreamNextNote", "{time}（当天有新对话才会做）", { time: dayTime(r.next_dream) }) : tx("mem.dreamOff", "已关闭");
    const dream = r.dreaming ? tx("mem.dreamingBanner", "<b>Calico 正在做梦</b>：回顾最近的对话，整理记忆。整理完会自己醒来，期间的消息会先攒着。")
      : `${esc(tx("mem.dreamLastLabel", "上次做梦："))}${lastDream}${esc(tx("mem.dreamNext", "　·　下次：{next}", { next: nextDream }))}`;
    let matchedFiles = 0;
    let totalHits = 0;
    let searchOpenRemaining = MEM_SEARCH_OPEN_CAP;
    const isRemoteSearch = !!r._isRemoteSearch;
    const card = (f, o = {}, hit = null) => {
      let forceOpen;
      if (searching) {
        const resolved = memFileCache.get(f.name);
        const fEff = resolved ? { ...f, ...resolved, summary_only: false } : f;
        const hasBody = memFileHasBody(fEff);
        if (hasBody && searchOpenRemaining > 0) {
          searchOpenRemaining--;
          forceOpen = true;
        } else {
          forceOpen = false;
        }
      }
      return renderMemoryCardHTML(f, o, hit, terms, { searching, forceOpen });
    };
    const filterFiles = (list, labelOf) => {
      if (!searching) return list.map((f) => ({ f, hit: null }));
      const out = [];
      for (const f of list) {
        const lbl = labelOf ? labelOf(f) : f.name;
        const cached = memFileCache.get(f.name);
        const snippetText = f.snippet || f.preview || "";
        const text = cached ? cached.text : (f.text || [f.title, snippetText].filter(Boolean).join("\n") || "");
        let hit = matchMemoryItem(lbl, f.name, text, terms);
        if (!hit.matched && isRemoteSearch && f.summary_only && !cached) {
          const titleHit = findTermRanges(lbl, terms).length > 0
            || findTermRanges(f.name, terms).length > 0
            || findTermRanges(f.title || "", terms).length > 0;
          hit = {
            matched: true,
            hits: Math.max(1, Number(f.hits) || 1),
            titleHit,
            bodyHit: !!snippetText || !titleHit,
          };
        } else if (hit.matched && f.summary_only && !cached) {
          hit = {
            ...hit,
            hits: Math.max(hit.hits, Number(f.hits) || 1),
            bodyHit: hit.bodyHit || !!snippetText,
          };
        }
        if (hit.matched) {
          matchedFiles++;
          totalHits += hit.hits;
          out.push({ f: cached ? { ...f, ...cached, name: f.name, summary_only: false } : f, hit });
        }
      }
      return out;
    };
    const group = (title, note, list, o = {}) => {
      const labelOf = (f, i) => {
        const cfg = typeof o.card === "function" ? o.card(f, i) : o.card || {};
        return cfg.label || f.name;
      };
      const items = filterFiles(list, labelOf);
      if (searching && !items.length) return "";
      if (!items.length && !o.always) return "";
      const noteText = searching ? tx("mem.hitFiles", "命中 {n} 项", { n: items.length }) : note;
      const cardCls = o.deferFolds && !searching ? "card mem-defer-card" : "card";
      const secAttr = o.secKey ? ` data-mem-sec="${esc(o.secKey)}"` : "";
      return `<h4 class="mem-h">${title}<span class="muted">${noteText}</span></h4>
      <div class="${cardCls}"${secAttr}>${items.length ? items.map(({ f, hit }, i) => card(f, typeof o.card === "function" ? o.card(f, i) : o.card || {}, hit)).join("") : `<div class="empty-row">${esc(o.empty || tx("common.empty", "空"))}</div>`}</div>`;
    };
    const okrs = by((f) => f.name === "okr.md" && !f.legacy);
    const ins = by((f) => f.name === "instructions.md");
    const tasks = by((f) => /^tasks\/[^/]+\.md$/.test(f.name) && f.name !== "tasks/index.md");
    const notes = by((f) => f.name.startsWith("notes/")).sort((a, b) => (a.name === "notes/index.md" ? -1 : b.name === "notes/index.md" ? 1 : a.name.localeCompare(b.name)));
    let done = by((f) => f.name.startsWith("tasks/done/")).sort((a, b) => new Date(b.mod) - new Date(a.mod));
    const usingLazyDone = !searching && !done.length && r === __S.memData && memDoneState.loaded && memDoneState.files.length > 0;
    if (usingLazyDone) {
      done = memDoneState.files;
    }
    const doneTotal = Math.max(done.length, Number(r.done_count) || 0, usingLazyDone ? memDoneState.total : 0);
    const msgs = by((f) => f.name === "messages.md");
    const legacy = by((f) => f.legacy);
    const msgBytes = r.messages ?? msgs.reduce((s, f) => s + (f.size || 0), 0);
    const upFront = r.up_front ?? Math.max(0, (r.loaded || 0) - msgBytes);
    const budget = r.budget || (24 << 10);
    const over = upFront > budget;

    // Top Dream Status Card + Slim 1-Line Latest Dream Summary (click to expand full journal)
    let statusCard = "";
    if (!searching) {
      const latestDreamRaw = dreams[0] || null;
      const latestDream = latestDreamRaw ? (resolveCachedMemFile(latestDreamRaw.name, "dream") || latestDreamRaw) : null;
      const latestSum = latestDream ? extractDreamSummary(latestDream) : null;
      const latestDreamHasBody = memFileHasBody(latestDream);
      const dreamSumHtml = latestSum ? `<div class="mem-dream-sum" data-dream-name="${esc(latestDream.name)}">
          <button type="button" class="mem-dream-row" data-act="dream-sum-toggle" aria-expanded="${memDreamExpanded ? "true" : "false"}" aria-controls="mem-dream-full">
            <span class="mem-dream-sum-title">${esc(tx("mem.dreamSummaryTitle", "最近做梦摘要"))}<span class="mem-dream-sum-stamp">${esc(latestSum.stamp)}</span></span>
            <span class="mem-dream-one" title="${esc(latestSum.oneLine)}">${esc(latestSum.oneLine)}</span>
            <span class="mem-dream-chev"><span>${esc(memDreamExpanded ? tx("common.collapse", "收起") : tx("common.expandDetails", "展开详情"))}</span><svg viewBox="0 0 16 16" aria-hidden="true"><path d="M4.25 6.25L8 10l3.75-3.75"/></svg></span>
          </button>
          ${memDreamExpanded ? (latestDreamHasBody
            ? `<div id="mem-dream-full" class="mem-dream-full msg assistant">${md(latestDream.text)}</div>`
            : `<div id="mem-dream-full" class="mem-dream-full msg assistant" data-dream-lazy="${esc(latestDream.name)}"><div class="mem-lazy-hint muted">${esc(tx("mem.loadingBody", "加载正文…"))}</div></div>`) : ""}
        </div>` : "";
      statusCard = `<div class="card mem-status-card"><div class="mem-dream"><span class="dot ${r.dreaming ? "starting" : "asleep"}"></span><span class="grow">${dream}</span>
          <button type="button" class="btn small" data-act="dream-now" ${r.dreaming ? "disabled" : ""}>${esc(r.dreaming ? tx("mem.dreamingBtn", "做梦中…") : tx("mem.dreamNowBtn", "现在整理"))}</button></div>
          ${dreamSumHtml}
          <div class="mem-load">
            <div class="mem-load-row">
              <span class="mem-load-main" id="mem-front-label">${esc(tx("mem.frontLabel", "前置记忆"))} <b class="${over ? "warn" : ""}">${kbNum(upFront)}</b> / ${kbCap(budget)}${over ? `<span class="mem-warn-note">${esc(tx("mem.overBudget", "超出预算，做梦时会精简"))}</span>` : ""}</span>
        <span class="mem-load-msg">${esc(tx("mem.recentMsg", "近期消息"))} <b>${kb(msgBytes)}</b><span class="muted">${esc(tx("mem.autoRecorded", " · 自动记录"))}</span></span>
      </div>
      <progress class="mem-meter${over ? " warn" : ""}" max="${budget}" value="${Math.min(upFront, budget)}" aria-labelledby="mem-front-label"></progress>
      <div class="mem-load-sub muted">${tx("mem.budgetNoteHtml", "仅你的约定、笔记索引与进行中的事计入 {cap} 预算；<code>messages.md</code> 由 hub 自动维护，不占预算", { cap: esc(kbCap(budget)) })}</div>
          </div></div>`;
    }

    const buildDreamSection = () => {
      const dreamItems = searching
        ? dreams.map((d) => {
            const title = formatDreamStamp(d.name);
            const cached = memFileCache.get("dreams/" + d.name);
            const dUse = cached ? { ...d, ...cached, name: d.name, summary_only: false } : d;
            const snippetText = dUse.snippet || dUse.preview || "";
            let hit = matchMemoryItem(title, "dreams/" + d.name, dUse.text || snippetText, terms);
            if (!hit.matched && isRemoteSearch && dUse.summary_only && !cached) {
              const titleHit = findTermRanges(title, terms).length > 0 || findTermRanges(d.name, terms).length > 0;
              hit = {
                matched: true,
                hits: Math.max(1, Number(dUse.hits) || 1),
                titleHit,
                bodyHit: !!snippetText || !titleHit,
              };
            } else if (hit.matched && dUse.summary_only && !cached) {
              hit = {
                ...hit,
                hits: Math.max(hit.hits, Number(dUse.hits) || 1),
                bodyHit: hit.bodyHit || !!snippetText,
              };
            }
            if (!hit.matched) return null;
            matchedFiles++;
            totalHits += hit.hits;
            return { d: dUse, title, hit };
          }).filter(Boolean)
        : dreams.map((d) => ({ d, title: formatDreamStamp(d.name), hit: null }));
      return dreamItems.length ? `<h4 class="mem-h">${esc(tx("mem.dreamLogs", "做梦日志"))}<span class="muted">${esc(searching ? tx("mem.hitDreams", "命中 {n} 篇", { n: dreamItems.length }) : tx("mem.dreamLogsNote", "{n} 篇 · 夜间回顾与跨会话整理", { n: dreams.length }))}</span></h4>
        <div class="${searching ? "card" : "card mem-defer-card"}">${dreamItems.map(({ d, title, hit }) => {
          const snipFallback = d.snippet || d.preview || "";
          const snipHtml = searching && hit?.bodyHit
            ? (buildMemorySnippet(d.text || snipFallback, terms) || (snipFallback ? highlightEscapedText(snipFallback, terms) : ""))
            : "";
          const subText = snipFallback !== "" ? snipFallback : memFirstLine(d.text || "", d.name);
          const subHtml = snipHtml || (searching ? highlightEscapedText(subText, terms) : esc(subText));
          const nameHtml = searching ? highlightEscapedText(title, terms) : esc(title);
          const hitBadge = searching && hit ? `<span class="mem-hit-cnt">${esc(tx("mem.hitSpots", "{n} 处", { n: hit.hits }))}</span>` : "";
          const hasBody = memFileHasBody(d);
          const openDream = searching && hasBody && searchOpenRemaining > 0;
          const dreamSummary = `<summary><span class="grow mem-sub${snipHtml ? " is-snip" : ""}">${subHtml}</span><span class="muted mem-name">${nameHtml}</span>${hitBadge ? `<span class="mem-meta-r">${hitBadge}</span>` : ""}</summary>`;
          if (openDream) {
            searchOpenRemaining--;
            return `<details class="mem-fold" open data-mem-key="dream:${esc(d.name)}">${dreamSummary}<div class="mem-body msg assistant" data-view>${md(d.text || "")}</div></details>`;
          }
          return `<details class="mem-fold" data-mem-key="dream:${esc(d.name)}">${dreamSummary}<div class="mem-body msg assistant" data-view data-mem-lazy="1" data-mem-kind="dream"></div></details>`;
        }).join("")}</div>` : "";
    };

    const buildDoneSection = () => {
      const doneItems = filterFiles(done, (f) => f.name.replace(/^tasks\/done\//, ""));
      if (!searching && doneTotal > 0 && doneItems.length === 0) {
        return `<details class="mem-done" data-path="tasks/done/" data-mem-key="group:done" data-done-lazy="1"><summary class="mem-h">${esc(tx("mem.doneTitle", "已结束"))}<span class="muted">${esc(tx("mem.doneNote", "{n} 件 · 做完或放弃的事，不再先读", { n: doneTotal }))}</span></summary>
          <div class="mem-done-buckets"><div class="mem-lazy-hint muted">${esc(tx("mem.doneLazyHint", "展开后按时间分组加载归档…"))}</div></div></details>`;
      }
      if (doneItems.length) {
        const hasMoreDone = usingLazyDone ? memDoneState.hasMore : (doneTotal > doneItems.length);
        return `<details class="mem-done" ${searching ? "open" : ""} data-path="tasks/done/" data-mem-key="group:done"><summary class="mem-h">${esc(tx("mem.doneTitle", "已结束"))}<span class="muted">${esc(searching ? tx("mem.hitDone", "命中 {shown} / {total} 件", { shown: doneItems.length, total: doneTotal }) : tx("mem.doneNote", "{n} 件 · 做完或放弃的事，不再先读", { n: doneTotal }))}</span></summary>
          <div class="mem-done-buckets">${renderDoneBucketsInnerHTML(doneItems, doneTotal, hasMoreDone, searching, terms, card)}</div></details>`;
      }
      return "";
    };

    const buildNotesSection = () => group(tx("mem.notesTitle", "笔记"), tx("mem.notesNote", "只先读索引，其余需要时读"), notes, {
      card: (f) => ({ open: f.name === "notes/index.md", label: f.name.replace(/^notes\//, "") }),
      deferFolds: true,
    });
    const buildMsgsSection = () => group(tx("mem.msgsTitle", "最近说过的话"), tx("mem.msgsNote", "hub 自动记录最近 10 条，每次都读，避免重复"), msgs, {
      card: { edit: false, label: "messages.md", preferPreview: true },
    });

    // Progressive cold first-paint plan: mount above-the-fold sections synchronously so Frame-0
    // Layout stays well under 16ms, then stream below-the-fold sections in tiny rAF slices.
    if (staged && !searching) {
      const legacyHtml = legacy.length ? group(tx("mem.legacyTitle", "旧版记忆"), tx("mem.legacyNote", "等下次做梦或换会话时拆进 memory/"), legacy, { card: { open: true } }) : "";
      const okrHtml = group(tx("mem.okrTitle", "目标"), tx("mem.okrNote", "按需读"), okrs, {
        card: { label: "okr.md", sub: "", showMod: true, showChevron: true, plain: true },
      });
      const TASK_INIT = 10;
      const tasksInit = tasks.slice(0, TASK_INIT);
      const tasksRest = tasks.slice(TASK_INIT);
      const tasksHtml = group(tx("mem.tasksTitle", "进行中的事"), tx("mem.tasksNote", "一件事一个文件，每次都读"), tasksInit, {
        card: (f) => ({ label: f.name.replace(/^tasks\//, ""), crew: true }),
        always: true,
        empty: tx("mem.tasksEmpty", "没有进行中的事"),
        secKey: "tasks",
      });
      const deferred = [];
      for (let i = 0; i < tasksRest.length; i += 16) {
        const slice = tasksRest.slice(i, i + 16);
        deferred.push({
          targetSel: '[data-mem-sec="tasks"]',
          build: () => slice.map((f) => card(f, { label: f.name.replace(/^tasks\//, ""), crew: true })).join(""),
        });
      }
      let insHeadHtml = "";
      if (ins.length === 1) {
        const insResolved = memFileCache.get(ins[0].name);
        const insEff = insResolved ? { ...ins[0], ...insResolved, name: ins[0].name, summary_only: false } : ins[0];
        const insHasBody = memFileHasBody(insEff);
        const insInitCap = tasksInit.length <= 6 ? 10 : 14;
        const buildInsSection = () => {
          if (!insHasBody) {
            return {
              html: group(tx("mem.insTitle", "你的约定"), tx("mem.insNote", "每次都读 · 长期要求和偏好"), ins, {
                card: { open: true, label: "instructions.md", sub: "", customKind: "instructions", customBody: (f) => instructionsPreviewHTML(f, terms) },
                always: true,
                empty: tx("mem.insEmpty", "还没有"),
              }),
              tail: [],
            };
          }
          const parts = instructionsPreviewParts(insEff, terms, insInitCap);
          return {
            html: group(tx("mem.insTitle", "你的约定"), tx("mem.insNote", "每次都读 · 长期要求和偏好"), ins, {
              card: { open: true, label: "instructions.md", sub: "", customKind: "instructions", customBody: () => parts.html },
              always: true,
              empty: tx("mem.insEmpty", "还没有"),
            }),
            tail: parts.deferred,
          };
        };
        if (tasksInit.length <= 6) {
          const built = buildInsSection();
          insHeadHtml = built.html;
          for (const d of built.tail) deferred.push(d);
        } else {
          deferred.push({
            targetSel: null,
            expand: () => {
              const built = buildInsSection();
              return { html: built.html, followups: built.tail };
            },
          });
        }
      } else {
        const insEmptyHtml = group(tx("mem.insTitle", "你的约定"), tx("mem.insNote", "每次都读 · 长期要求和偏好"), ins, {
          card: { open: true, label: "instructions.md", sub: "", customKind: "instructions", customBody: (f) => instructionsPreviewHTML(f, terms) },
          always: true,
          empty: tx("mem.insEmpty", "还没有"),
        });
        if (tasksInit.length <= 6) insHeadHtml = insEmptyHtml;
        else if (insEmptyHtml) deferred.push({ targetSel: null, build: () => insEmptyHtml });
      }
      if (notes.length) {
        deferred.push({ targetSel: null, build: buildNotesSection, hydrate: true });
      }
      if (msgs.length || dreams.length || doneTotal > 0 || done.length) {
        deferred.push({
          targetSel: null,
          build: () => [buildMsgsSection(), buildDreamSection(), buildDoneSection()].filter(Boolean).join(""),
          hydrate: true,
        });
      }
      return {
        html: [statusCard, legacyHtml, okrHtml, tasksHtml, insHeadHtml].filter(Boolean).join(""),
        deferred,
        matchedFiles: 0,
        totalHits: 0,
        truncated: false,
        searching: false,
      };
    }

    const dreamSection = buildDreamSection();
    const doneSection = buildDoneSection();
    const bodySections = [
      legacy.length ? group(tx("mem.legacyTitle", "旧版记忆"), tx("mem.legacyNote", "等下次做梦或换会话时拆进 memory/"), legacy, { card: { open: true } }) : "",
      group(tx("mem.okrTitle", "目标"), tx("mem.okrNote", "按需读"), okrs, {
        card: {
          label: "okr.md",
          sub: "",
          showMod: true,
          showChevron: true,
          plain: true,
        },
      }),
      group(tx("mem.tasksTitle", "进行中的事"), tx("mem.tasksNote", "一件事一个文件，每次都读"), tasks, { card: (f) => ({ label: f.name.replace(/^tasks\//, ""), crew: true }), always: !searching, empty: tx("mem.tasksEmpty", "没有进行中的事") }),
      group(tx("mem.insTitle", "你的约定"), tx("mem.insNote", "每次都读 · 长期要求和偏好"), ins, {
        card: {
          open: true,
          label: "instructions.md",
          sub: "",
          customKind: "instructions",
          customBody: (f) => instructionsPreviewHTML(f, terms),
        },
        always: !searching,
        empty: tx("mem.insEmpty", "还没有"),
      }),
      buildNotesSection(),
      buildMsgsSection(),
      dreamSection,
      doneSection,
    ].filter(Boolean).join("");

    const emptySearch = searching && matchedFiles === 0 ? `<div class="card mem-empty">
        <svg class="mem-empty-ico" viewBox="0 0 24 24" aria-hidden="true"><circle cx="11" cy="11" r="7"/><path d="M20 20l-3.5-3.5"/></svg>
        <div class="mem-empty-title">${esc(tx("mem.searchEmptyTitle", "未找到包含「{q}」的记忆", { q: query.trim() }))}</div>
      <div class="mem-empty-sub">${esc(tx("mem.searchEmptySub", "试试换个关键词，可按标题、文件路径或正文检索约定、任务、笔记、已结束事项和做梦日志。"))}</div>
      <button type="button" class="btn small" data-act="mem-search-clear">${esc(tx("mem.searchClear", "清空搜索"))}</button>
      </div>` : "";

    return {
      html: statusCard + (emptySearch || bodySections),
      deferred: null,
      matchedFiles: typeof r._searchTotalFiles === "number" ? r._searchTotalFiles : matchedFiles,
      totalHits: typeof r._searchTotalHits === "number" ? r._searchTotalHits : totalHits,
      truncated: !!r._searchTruncated,
      searching,
    };
  }

  function snapshotOpenMemoryKeys(root) {
    const out = new Set();
    if (!root) return out;
    for (const d of root.querySelectorAll?.("details[open]") || []) {
      const k = d.dataset?.memKey || d.dataset?.path || d.querySelector?.("summary")?.textContent;
      if (k) out.add(k);
    }
    return out;
  }
  function restoreOpenMemoryKeys(root, openSet) {
    if (!root || !openSet) return;
    for (const d of root.querySelectorAll?.("details") || []) {
      const k = d.dataset?.memKey || d.dataset?.path || d.querySelector?.("summary")?.textContent;
      if (k) d.open = openSet.has(k);
    }
  }
  function ensureMemoryShell(body) {
    let wrap = body.querySelector?.(".mem-search-wrap");
    let content = body.querySelector?.("#mem-content");
    if (!wrap || !content) {
      body.innerHTML = `<div class="mem-search-wrap" role="search">
          <label for="mem-search-input" class="visually-hidden" data-i18n="mem.searchAria">${esc(tx("mem.searchAria", "搜索记忆"))}</label>
        <svg class="mem-search-ico" viewBox="0 0 24 24" aria-hidden="true"><circle cx="11" cy="11" r="7"/><path d="M20 20l-3.5-3.5"/></svg>
        <input id="mem-search-input" class="mem-search-input" type="search" data-i18n-placeholder="mem.searchPlaceholder" placeholder="${esc(tx("mem.searchPlaceholder", "搜索约定、任务、笔记、做梦日志…"))}" autocomplete="off" spellcheck="false" value="${esc(__S.memQuery)}">
        <span id="mem-search-meta" class="mem-search-meta" aria-live="polite" hidden></span>
        <button type="button" id="mem-search-clear" class="mem-search-clear" data-act="mem-search-clear" data-i18n-aria="mem.searchClear" data-i18n-title="mem.searchClear" aria-label="${esc(tx("mem.searchClear", "清空搜索"))}" title="${esc(tx("mem.searchClear", "清空搜索"))}"${__S.memQuery ? "" : " hidden"}><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M18 6L6 18M6 6l12 12"/></svg></button>
        </div>
        <div id="mem-content"></div>`;
      wrap = body.querySelector?.(".mem-search-wrap");
      content = body.querySelector?.("#mem-content");
      const inp = wrap?.querySelector?.("#mem-search-input");
      if (inp) {
        const ime = trackIME(inp);
        inp.addEventListener("input", () => setMemoryQuery(inp.value));
        inp.addEventListener("keydown", (ev) => {
          if (ev.key === "Enter") {
            if (isIMEComposing(ev, ime) || isPostCompositionSafariEnter(ev, ime)) return;
            ev.preventDefault();
          } else if (ev.key === "Escape") {
            if (isIMEComposing(ev, ime)) return;
            if (__S.memQuery) {
              ev.preventDefault();
              setMemoryQuery("", { syncInput: true, focus: true });
            } else {
              inp.blur?.();
            }
          }
        });
      }
    }
    return { wrap, content };
  }
  function renderMemoryView(body, r, opts = {}) {
    if (!body || !r) return;
    cancelMemoryDeferredRender();
    const { wrap, content } = ensureMemoryShell(body);
    if (!content) return;
    const soft = !!content.innerHTML && gmLive();
    const prevOpen = opts.preserveOpen ? snapshotOpenMemoryKeys(content) : null;
    const useStaged = !__S.memQuery.trim() && !pendingMemoryFocus && !soft && !opts.sync && !opts.preserveOpen && !opts.restorePreSearch
      && !(opts.restore?.scrollTop > 0) && typeof requestAnimationFrame === "function"
      && typeof content.insertAdjacentHTML === "function";
    const res = renderMemoryHTML(r, __S.memQuery, { staged: useStaged });
    gmKeyed(content, ".mem-ins-item", () => { content.innerHTML = res.html; }, soft && !__S.memQuery && content.querySelector?.(".mem-ins-item"));
    if (soft) gmIn(content.querySelector?.(".mem-ins-undo") || content, "is-gm-swap", 1);
    hydrateRichContent(content);
    const meta = wrap?.querySelector?.("#mem-search-meta");
    if (meta) {
      if (res.searching) {
        if (opts.remotePending) {
          meta.textContent = res.matchedFiles ? tx("mem.searchingCount", "{n} 项 · 全量检索中…", { n: res.matchedFiles }) : tx("mem.searchingFull", "全量检索中…");
        } else {
          const capNote = res.truncated ? tx("mem.searchCap", "（显示前 60 项）") : "";
      meta.textContent = res.matchedFiles ? tx("mem.searchMeta", "{files} 项 · {hits} 处{cap}", { files: res.matchedFiles, hits: res.totalHits, cap: capNote }) : tx("mem.searchZero", "0 项");
        }
        meta.hidden = false;
      } else {
        meta.textContent = "";
        meta.hidden = true;
      }
    }
    const clearBtn = wrap?.querySelector?.("#mem-search-clear");
    if (clearBtn) clearBtn.hidden = !__S.memQuery;
    if (opts.restorePreSearch && __S.memPreSearchOpen && !res.searching) {
      restoreOpenMemoryKeys(content, __S.memPreSearchOpen);
      __S.memPreSearchOpen = null;
    } else if (prevOpen && !res.searching) {
      restoreOpenMemoryKeys(content, prevOpen);
    }
    if (!res.searching) {
      for (const openFold of content.querySelectorAll?.("details.mem-fold[open]") || []) {
        hydrateMemoryFold(openFold);
      }
      const lazyDreamFull = content.querySelector?.("#mem-dream-full[data-dream-lazy]");
      const lazyDreamName = lazyDreamFull?.dataset?.dreamLazy || "";
      if (lazyDreamFull && lazyDreamName) {
        ensureMemFileText(lazyDreamName, "dream").then((file) => {
          if (!lazyDreamFull.isConnected || !file) return;
          lazyDreamFull.removeAttribute("data-dream-lazy");
          lazyDreamFull.innerHTML = md(file.text || "");
          hydrateRichContent(lazyDreamFull);
          gmIn(lazyDreamFull, "is-gm-swap");
        }).catch((err) => {
          if (lazyDreamFull.isConnected) {
            lazyDreamFull.innerHTML = `<div class="mem-lazy-hint muted">${esc(err?.message || tx("common.loadFailed", "加载失败"))}</div>`;
          }
        });
      }
    }
    applyMemoryHighlights(content, memQueryTerms(__S.memQuery));
    focusPendingMemoryCard(body);
    if (useStaged && Array.isArray(res.deferred) && res.deferred.length) {
      const queue = [...res.deferred];
      const gen = memRenderGen;
      const step = () => {
        memRenderRAF = 0;
        if (gen !== memRenderGen || !content.isConnected || __S.view !== "auto" || __S.autoTab !== "memory" || __S.memEditing || __S.memQuery.trim()) return;
        const job = queue.shift();
        if (!job) return;
        let html = "";
        if (typeof job.expand === "function") {
          const out = job.expand();
          html = out?.html || "";
          if (Array.isArray(out?.followups) && out.followups.length) {
            queue.unshift(...out.followups);
          }
        } else if (typeof job.build === "function") {
          html = job.build() || "";
        }
        if (html) {
          const host = job.targetSel ? content.querySelector?.(job.targetSel) : content;
          if (host && typeof host.insertAdjacentHTML === "function") {
            const beforeLen = host.children ? host.children.length : 0;
            host.insertAdjacentHTML("beforeend", html);
            if (job.hydrate && host.children) {
              for (let i = beforeLen; i < host.children.length; i++) {
                hydrateRichContent(host.children[i]);
              }
            }
            for (const openFold of host.querySelectorAll?.('details.mem-fold[open]:has([data-view][data-mem-lazy="1"])') || host.querySelectorAll?.("details.mem-fold[open]") || []) {
              if (openFold.querySelector?.('[data-view][data-mem-lazy="1"]')) hydrateMemoryFold(openFold);
            }
          }
        }
        if (queue.length) {
          memRenderRAF = requestAnimationFrame(step);
        }
      };
      memRenderRAF = requestAnimationFrame(step);
    }
  }
  function needsRemoteMemorySearch(data) {
    if (!data) return false;
    if (data.summary_mode) return true;
    const files = data.files || [];
    if (files.some((f) => f.summary_only)) return true;
    if ((data.dreams || []).some((d) => d.summary_only)) return true;
    const loadedDone = files.filter((f) => f.name.startsWith("tasks/done/")).length;
    return (Number(data.done_count) || 0) > loadedDone;
  }
  function setMemoryQuery(q, { syncInput = false, focus = false } = {}) {
    const body = $("#auto-body");
    const content = body?.querySelector?.("#mem-content");
    const wasSearching = !!__S.memQuery.trim();
    const next = String(q ?? "");
    const nowSearching = !!next.trim();
    cancelMemorySearch();
    if (!wasSearching && nowSearching && content) {
      __S.memPreSearchOpen = snapshotOpenMemoryKeys(content);
    }
    __S.memQuery = next;
    if (!nowSearching) __S.memSearchRemote = null;
    const inp = body?.querySelector?.("#mem-search-input");
    if (inp && syncInput && inp.value !== __S.memQuery) inp.value = __S.memQuery;
    if (inp && focus) inp.focus?.();
    if (!__S.memData || !body) return;

    if (nowSearching && needsRemoteMemorySearch(__S.memData)) {
      const trimmed = next.trim();
      renderMemoryView(body, __S.memData, { remotePending: true });
      memSearchTimer = setTimeout(async () => {
        memSearchTimer = 0;
        if (__S.memQuery.trim() !== trimmed || __S.view !== "auto" || __S.autoTab !== "memory") return;
        const ac = typeof AbortController !== "undefined" ? new AbortController() : null;
        memSearchAbort = ac;
        try {
          const res = await api(`/api/super/memory/search?q=${encodeURIComponent(trimmed)}&limit=60`, { signal: ac?.signal });
          if (__S.memQuery.trim() !== trimmed || __S.view !== "auto" || __S.autoTab !== "memory") return;
          __S.memSearchRemote = {
            query: trimmed,
            files: res.files || [],
            dreams: res.dreams || [],
            totalFiles: Number(res.total_files) || 0,
            totalHits: Number(res.total_hits) || 0,
            truncated: !!res.truncated,
          };
          for (const f of __S.memSearchRemote.files) {
            if (typeof f.text === "string" && !f.summary_only) {
              memFileCache.set(f.name, { text: f.text, size: f.size, mod: f.mod, title: f.title || memTitleFromText(f.text), preview: f.preview || memFirstLine(f.text, "") });
            }
          }
          for (const d of __S.memSearchRemote.dreams) {
            if (typeof d.text === "string" && !d.summary_only) {
              memFileCache.set("dreams/" + d.name, { text: d.text, size: d.size, mod: d.mod, title: d.title || memTitleFromText(d.text), preview: d.preview || memFirstLine(d.text, "") });
            }
          }
          renderMemoryView(body, buildRemoteSearchMemoryView(__S.memData, __S.memSearchRemote));
        } catch (err) {
          if (err?.aborted) return;
          if (__S.memQuery.trim() === trimmed) renderMemoryView(body, __S.memData);
        } finally {
          if (memSearchAbort === ac) memSearchAbort = null;
        }
      }, 120);
      return;
    }

    renderMemoryView(body, __S.memData, {
      preserveOpen: !wasSearching && !nowSearching,
      restorePreSearch: wasSearching && !nowSearching,
    });
  }

  var pendingMemoryFocus = null;
  function openMemoryFromSearch(hit, query = "") {
    const hitRoute = hit?.route || {};
    const rawPath = String(hitRoute.path || hit?.id || "").trim();
    if (!rawPath) return;
    const isDream = hit?.kind === "dream" || hitRoute.kind === "dream" || rawPath.startsWith("dreams/");
    const path = isDream ? rawPath.replace(/^dreams\//, "") : rawPath.replace(/^memory\//, "");
    pendingMemoryFocus = {
      key: (isDream ? "dream:" : "file:") + path,
      path,
      kind: isDream ? "dream" : "file",
      query: String(query || "").trim(),
    };
    __S.autoTab = "memory";
    store.set("autoTab", __S.autoTab);
    if (__S.view === "auto") {
      openAuto();
      focusPendingMemoryCard($("#auto-body"));
    } else {
      location.hash = "#/auto?tab=memory";
      route();
    }
  }
  function focusPendingMemoryCard(body) {
    const target = pendingMemoryFocus;
    if (!target || !body || __S.view !== "auto" || __S.autoTab !== "memory") return false;
    const escKey = typeof CSS !== "undefined" && CSS.escape ? CSS.escape(target.key) : target.key.replace(/["\\]/g, "\\$&");
    const card = body.querySelector?.(`details[data-mem-key="${escKey}"]`);
    if (card) {
      pendingMemoryFocus = null;
      card.open = true;
      hydrateMemoryFold(card);
      const reduced = typeof prefersReducedMotion === "function" && prefersReducedMotion();
      card.scrollIntoView?.({ behavior: reduced ? "auto" : "smooth", block: "center" });
      return true;
    }
    if (__S.memData && !__S.memQuery.trim() && (target.query || target.path)) {
      setMemoryQuery(target.query || target.path, { syncInput: true });
      return true;
    }
    return false;
  }


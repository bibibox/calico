  // ───────────────────────────── P2 streaming markdown freeze + in-place rich patching
  const STREAM_SAFE_PLAIN_RE = /^[^`\n\r*_~=\[\]()\\$<>&:|/#!]+$/;
  const STREAM_BLOCK_PREFIX_RE = /^\s*(?:[-*+•]|\d+[.)]?|#{1,4}|>|`{1,2}|~{1,2}|\$)\s*$/;
  const STREAM_DETAILS_OPEN_RE = /^\s*<details(?:\s+open(?:\s*=\s*(?:"(?:open)?"|'(?:open)?'|open)?)?)?\s*>/i;
  const STREAM_DETAILS_CLOSE_RE = /^\s*<\/details>\s*$/i;
  const STREAM_DETAILS_INLINE_RE = /^\s*<details(?:\s+open(?:\s*=\s*(?:"(?:open)?"|'(?:open)?'|open)?)?)?\s*>[\s\S]*<\/details>\s*$/i;
  const STREAM_TABLE_SEP_RE = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/;
  const STREAM_IMG_ONLY_RE = /^\s*(?:!\[[^\]\n]*\]\((?:<[^>\n]+>|(?:[^()\s"]|\([^()\s"]*\))+)(?:\s+(?:"[^"\n]*"|'[^'\n]*'))?\)\s*)+$/;
  const STREAM_CODE_HL_THROTTLE_MS = 320;

  function isFenceClosingLine(line, ch, len, maxIndent = 3) {
    let i = 0;
    let cols = 0;
    while (i < line.length && (line[i] === " " || line[i] === "\t")) {
      cols += line[i] === "\t" ? (4 - (cols % 4)) : 1;
      if (cols > maxIndent) return false;
      i++;
    }
    let n = 0;
    while (line[i + n] === ch) n++;
    if (n < len) return false;
    for (let k = i + n; k < line.length; k++) {
      if (line[k] !== " " && line[k] !== "\t") return false;
    }
    return true;
  }

  function isRichSpecialFenceInfo(info) {
    const tag = String(info || "").trim().split(/[\s{:]/)[0].toLowerCase().replace(/^language-/, "");
    if (tag === "mermaid" || tag === "svg" || tag === "metrics" || tag === "steps") return true;
    return !!parseHtmlCardInfo(info);
  }

  function splitSafeMarkdownStream(rawSrc) {
    const normalized = String(rawSrc || "").replace(/\r\n?/g, "\n").replace(/[\u0000\u0001]/g, "");
    const lines = normalized.split("\n");
    let fence = null;
    let mathDelim = null;
    let detailsDepth = 0;
    let inTable = false;
    let listContentIndent = 0;
    let prevBlockImageOnly = false;
    let seenNonBlank = false;
    let lastSafeSplit = 0;
    let pos = 0;

    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      const nextPos = pos + line.length + (i < lines.length - 1 ? 1 : 0);
      const trimmed = line.trim();

      if (fence) {
        const maxCloseIndent = Math.max(3, fence.indent);
        if (fence.isMarkdown) {
          const top = fence.nestedStack.length ? fence.nestedStack[fence.nestedStack.length - 1] : null;
          if (!top || top.isMd) {
            const nestedOpen = matchNestedFenceOpen(line, fence.ch, top ? top.len : fence.len, maxCloseIndent);
            if (nestedOpen) {
              fence.nestedStack.push(nestedOpen);
              pos = nextPos;
              continue;
            }
          }
          if (fence.nestedStack.length > 0) {
            if (isFenceClosingLine(line, fence.ch, fence.nestedStack[fence.nestedStack.length - 1].len, maxCloseIndent)) {
              fence.nestedStack.pop();
            }
            pos = nextPos;
            continue;
          }
        }
        if (isFenceClosingLine(line, fence.ch, fence.len, maxCloseIndent)) {
          fence = null;
          prevBlockImageOnly = false;
          seenNonBlank = true;
        }
        pos = nextPos;
        continue;
      }

      if (mathDelim) {
        const rt = line.trimEnd();
        if (rt.endsWith(mathDelim) && !isEscapedAt(rt, rt.length - mathDelim.length)) {
          mathDelim = null;
          prevBlockImageOnly = false;
          seenNonBlank = true;
        }
        pos = nextPos;
        continue;
      }

      if (!trimmed) {
        inTable = false;
        if (detailsDepth === 0 && seenNonBlank && !prevBlockImageOnly && i < lines.length - 1) {
          let nextNonBlank = "";
          for (let k = i + 1; k < lines.length; k++) {
            if (lines[k].trim()) { nextNonBlank = lines[k]; break; }
          }
          const nextIndent = nextNonBlank ? measureMdIndent((nextNonBlank.match(/^[ \t]*/) || [""])[0]) : 0;
          const isNextHr = nextNonBlank && /^\s{0,3}([-*_])(\s*\1){2,}\s*$/.test(nextNonBlank);
          const continuesList =
            /^[ \t]+(?:[-*+•]\s+|\d+[.)]\s+|`{3,}|~{3,})/.test(nextNonBlank) ||
            (listContentIndent > 0 && (!nextNonBlank || (nextIndent >= 2 && !isNextHr)));
          if (!continuesList) {
            lastSafeSplit = nextPos;
            listContentIndent = 0;
          }
        }
        pos = nextPos;
        continue;
      }

      const fm = line.match(/^([ \t]*)(`{3,}|~{3,})(.*)$/);
      if (fm && !(fm[2][0] === "`" && fm[3].includes("`"))) {
        const fCols = measureMdIndent(fm[1]);
        const allowedIndent = listContentIndent > 0 ? listContentIndent + 3 : 3;
        if (fCols <= allowedIndent) {
          fence = {
            ch: fm[2][0],
            len: fm[2].length,
            indent: fCols,
            info: fm[3],
            isMarkdown: isMarkdownFenceInfo(fm[3]),
            nestedStack: [],
            openLineOffset: pos,
            bodyStartOffset: nextPos,
          };
          inTable = false;
          prevBlockImageOnly = false;
          seenNonBlank = true;
          pos = nextPos;
          continue;
        }
      }
      const liCol = listItemContentIndent(line);
      if (liCol > 0) listContentIndent = liCol;
      else if (measureMdIndent((line.match(/^[ \t]*/) || [""])[0]) === 0) listContentIndent = 0;

      if (trimmed.startsWith("$$")) {
        const singleClosed = trimmed.length > 4 && trimmed.endsWith("$$") && !isEscapedAt(trimmed, trimmed.length - 2);
        if (!singleClosed && !hasUnescapedToken(trimmed.slice(2), "$$")) {
          mathDelim = "$$";
        }
        inTable = false;
        prevBlockImageOnly = false;
        seenNonBlank = true;
        pos = nextPos;
        continue;
      }
      if (trimmed.startsWith("\\[")) {
        const singleClosed = trimmed.length > 4 && trimmed.endsWith("\\]") && !isEscapedAt(trimmed, trimmed.length - 2);
        if (!singleClosed && !hasUnescapedToken(trimmed.slice(2), "\\]")) {
          mathDelim = "\\]";
        }
        inTable = false;
        prevBlockImageOnly = false;
        seenNonBlank = true;
        pos = nextPos;
        continue;
      }

      if (!STREAM_DETAILS_INLINE_RE.test(line)) {
        if (STREAM_DETAILS_OPEN_RE.test(line) && !/<\/details>/i.test(line)) {
          detailsDepth++;
        } else if (STREAM_DETAILS_CLOSE_RE.test(line) && detailsDepth > 0) {
          detailsDepth--;
        }
      }

      if (!inTable && line.includes("|") && i + 1 < lines.length && STREAM_TABLE_SEP_RE.test(lines[i + 1]) && lines[i + 1].includes("|") && lines[i + 1].includes("-")) {
        inTable = true;
      } else if (inTable && !line.includes("|")) {
        inTable = false;
      }

      prevBlockImageOnly = line.includes("![") && STREAM_IMG_ONLY_RE.test(line);
      seenNonBlank = true;
      pos = nextPos;
    }

    return {
      normalized,
      splitAt: lastSafeSplit,
      frozenPrefix: lastSafeSplit > 0 ? normalized.slice(0, lastSafeSplit) : "",
      activeTail: lastSafeSplit > 0 ? normalized.slice(lastSafeSplit) : normalized,
      openFence: fence ? {
        ch: fence.ch,
        len: fence.len,
        indent: fence.indent,
        info: fence.info,
        isRichSpecial: isRichSpecialFenceInfo(fence.info),
        bodyStartAbs: fence.bodyStartOffset,
      } : null,
      inTable,
    };
  }

  function selectionIntersectsNode(node) {
    if (!node || typeof window === "undefined" || typeof window.getSelection !== "function") return false;
    try {
      const sel = window.getSelection();
      if (!sel || sel.isCollapsed || !sel.rangeCount) return false;
      if (typeof sel.containsNode === "function") return !!sel.containsNode(node, true);
    } catch {}
    return false;
  }

  function appendToTextNode(tn, delta) {
    if (typeof tn.appendData === "function") tn.appendData(delta);
    else tn.nodeValue = String(tn.nodeValue || "") + delta;
  }

  function patchTableCardInPlace(curCard, nextCard, dirtyNodes = null) {
    if (!curCard || !nextCard) return false;
    if (!curCard.classList?.contains?.("md-table-card") || !nextCard.classList?.contains?.("md-table-card")) return false;
    if (curCard.dataset?.cols !== nextCard.dataset?.cols) return false;
    const curThead = curCard.querySelector?.("table > thead") || curCard.querySelector?.("thead");
    const nextThead = nextCard.querySelector?.("table > thead") || nextCard.querySelector?.("thead");
    const curTbody = curCard.querySelector?.("table > tbody") || curCard.querySelector?.("tbody");
    const nextTbody = nextCard.querySelector?.("table > tbody") || nextCard.querySelector?.("tbody");
    if (!curThead || !nextThead || !curTbody || !nextTbody || !curTbody.children || !nextTbody.children || typeof curTbody.appendChild !== "function") {
      return false;
    }
    curCard.classList.toggle("is-last-num", nextCard.classList.contains("is-last-num"));
    curCard.classList.toggle("has-status-stack", nextCard.classList.contains("has-status-stack"));
    const curTblBox = curCard.querySelector?.(".md-table");
    const nextTblBox = nextCard.querySelector?.(".md-table");
    if (curTblBox && nextTblBox) {
      const nextAria = nextTblBox.getAttribute?.("aria-label") || "";
      if (nextAria && curTblBox.getAttribute?.("aria-label") !== nextAria) {
        curTblBox.setAttribute?.("aria-label", nextAria);
      }
    }
    const nextTheadRaw = nextThead.innerHTML;
    if ((curThead._rawInnerHtml ?? curThead.innerHTML) !== nextTheadRaw) {
      curThead.innerHTML = nextTheadRaw;
      curThead._rawInnerHtml = nextTheadRaw;
      if (curCard._richHydrated) dirtyNodes?.push(curThead);
    }
    const curRows = Array.from(curTbody.children);
    const nextRows = Array.from(nextTbody.children);
    let rPrefix = 0;
    const minRows = Math.min(curRows.length, nextRows.length);
    while (rPrefix < minRows) {
      const cRaw = curRows[rPrefix]._rawOuterHtml !== undefined ? curRows[rPrefix]._rawOuterHtml : curRows[rPrefix].outerHTML;
      const nRaw = nextRows[rPrefix].outerHTML;
      if (cRaw !== nRaw) break;
      if (curRows[rPrefix]._rawOuterHtml === undefined) curRows[rPrefix]._rawOuterHtml = nRaw;
      rPrefix++;
    }
    let startRow = rPrefix;
    if (rPrefix < curRows.length && rPrefix < nextRows.length) {
      const cRow = curRows[rPrefix];
      const nRow = nextRows[rPrefix];
      const cCells = cRow.children ? Array.from(cRow.children) : null;
      const nCells = nRow.children ? Array.from(nRow.children) : null;
      if (cCells && nCells && cCells.length === nCells.length && cCells.length > 0) {
        for (let ci = 0; ci < cCells.length; ci++) {
          const cc = cCells[ci];
          const nc = nCells[ci];
          const ncRaw = nc.outerHTML;
          const ccRaw = cc._rawOuterHtml !== undefined ? cc._rawOuterHtml : cc.outerHTML;
          if (ccRaw === ncRaw) {
            if (cc._rawOuterHtml === undefined) cc._rawOuterHtml = ncRaw;
            continue;
          }
          if (String(cc.tagName || "").toUpperCase() === String(nc.tagName || "").toUpperCase()) {
            cc.className = nc.className;
            const nLabel = nc.getAttribute?.("data-label");
            if (nLabel) cc.setAttribute?.("data-label", nLabel);
            else cc.removeAttribute?.("data-label");
            const nStyle = nc.getAttribute?.("style") || "";
            if (nStyle) cc.setAttribute?.("style", nStyle);
            else cc.removeAttribute?.("style");
            if (cc.innerHTML !== nc.innerHTML) cc.innerHTML = nc.innerHTML;
            cc._rawOuterHtml = ncRaw;
            if (curCard._richHydrated) dirtyNodes?.push(cc);
          } else {
            nc._rawOuterHtml = ncRaw;
            cc.replaceWith?.(nc);
            if (curCard._richHydrated) dirtyNodes?.push(nc);
          }
        }
        cRow.className = nRow.className;
        cRow._rawOuterHtml = nRow.outerHTML;
        startRow = rPrefix + 1;
      }
    }
    for (let i = curRows.length - 1; i >= startRow; i--) {
      curRows[i].remove?.();
    }
    for (let i = startRow; i < nextRows.length; i++) {
      const nr = nextRows[i];
      nr._rawOuterHtml = nr.outerHTML;
      if (nr.children) {
        for (const cell of Array.from(nr.children)) {
          if (typeof cell.outerHTML === "string" && cell.outerHTML !== "") cell._rawOuterHtml = cell.outerHTML;
        }
      }
      curTbody.appendChild(nr);
      if (curCard._richHydrated) dirtyNodes?.push(nr);
    }
    curCard._rawOuterHtml = nextCard.outerHTML;
    if (!curCard._richHydrated) {
      dirtyNodes?.push(curCard);
    } else if (typeof scheduleTableSync === "function" && !isMobileWrappedTable(curCard)) {
      scheduleTableSync([curCard]);
    }
    return true;
  }

  function patchCodeBlockInPlace(curBlock, nextBlock, dirtyNodes = null) {
    if (!curBlock || !nextBlock) return false;
    if (!curBlock.classList?.contains?.("md-code") || !nextBlock.classList?.contains?.("md-code")) return false;
    const curFold = curBlock.hasAttribute?.("data-foldable");
    const nextFold = nextBlock.hasAttribute?.("data-foldable");
    if (curFold !== nextFold) return false;
    if (curBlock.classList.contains("is-diff") !== nextBlock.classList.contains("is-diff")) return false;
    const curCode = curBlock.querySelector?.("pre > code") || curBlock.querySelector?.("code");
    const nextCode = nextBlock.querySelector?.("pre > code") || nextBlock.querySelector?.("code");
    if (!curCode || !nextCode) return false;

    const nextOpen = nextBlock.getAttribute?.("data-stream-open-fence");
    if (nextOpen) curBlock.setAttribute?.("data-stream-open-fence", nextOpen);
    else curBlock.removeAttribute?.("data-stream-open-fence");

    const nextLang = nextCode.getAttribute?.("data-lang");
    if (nextLang) curCode.setAttribute?.("data-lang", nextLang);
    else curCode.removeAttribute?.("data-lang");

    const curBar = curBlock.querySelector?.(".md-code-bar");
    const nextBar = nextBlock.querySelector?.(".md-code-bar");
    if (curBar && nextBar && (curBar._rawInnerHtml ?? curBar.innerHTML) !== nextBar.innerHTML) {
      curBlock.classList.toggle("has-tag", nextBlock.classList.contains("has-tag"));
      curBar.innerHTML = nextBar.innerHTML;
      curBar._rawInnerHtml = nextBar.innerHTML;
    }

    if (nextFold) {
      const total = nextBlock.getAttribute?.("data-total-lines") || "";
      if (total) curBlock.setAttribute?.("data-total-lines", total);
      const curLbl = curBlock.querySelector?.("[data-fold-label]");
      const nextLbl = nextBlock.querySelector?.("[data-fold-label]");
      if (curLbl && nextLbl && curLbl.textContent !== nextLbl.textContent) {
        curLbl.textContent = nextLbl.textContent;
      }
    }

    const nextCodeHtml = nextCode.innerHTML;
    if (curCode.innerHTML !== nextCodeHtml) {
      curCode.innerHTML = nextCodeHtml;
    }
    curBlock._rawOuterHtml = nextBlock.outerHTML;
    if (nextFold && !curBlock._richHydrated) dirtyNodes?.push(curBlock);
    return true;
  }

  function tryAppendPlainTailTextNode(assistantEl, prevText, nextText, openFence = null) {
    if (!assistantEl || !prevText || nextText.length <= prevText.length || !nextText.startsWith(prevText)) {
      return false;
    }
    const lastBlock = assistantEl.lastElementChild;
    if (!lastBlock) return false;
    const delta = nextText.slice(prevText.length);
    if (!delta) return false;

    if (openFence) {
      if (openFence.indent > 0 || openFence.bodyStartAbs > prevText.length) return false;
      if (lastBlock.getAttribute?.("data-stream-open-fence") !== "1") return false;
      if (delta.includes(openFence.ch)) return false;
      const codeEl = lastBlock.querySelector?.("pre > code") || lastBlock.querySelector?.("code");
      if (!codeEl || !codeEl.childNodes) return false;
      const lastChild = codeEl.lastChild;
      if (lastChild && lastChild.nodeType === 3) {
        appendToTextNode(lastChild, delta);
      } else if (typeof document?.createTextNode === "function" && typeof codeEl.appendChild === "function") {
        codeEl.appendChild(document.createTextNode(delta));
      } else {
        return false;
      }
      delete assistantEl._rawInnerHtml;
      delete lastBlock._rawOuterHtml;
      const langId = codeEl.dataset?.lang || "";
      if (langId && typeof highlightCode === "function" && !selectionIntersectsNode(codeEl)) {
        const now = typeof performance !== "undefined" ? performance.now() : Date.now();
        if (!codeEl._lastStreamHlAt) {
          codeEl._lastStreamHlAt = now;
        } else if ((now - codeEl._lastStreamHlAt) >= STREAM_CODE_HL_THROTTLE_MS) {
          const rawCode = nextText.slice(openFence.bodyStartAbs);
          codeEl.innerHTML = highlightCode(rawCode, langId);
          codeEl._lastStreamHlAt = now;
        }
      }
      return true;
    }

    if (!STREAM_SAFE_PLAIN_RE.test(delta)) return false;
    const nlIdx = prevText.lastIndexOf("\n");
    const curLine = nlIdx >= 0 ? prevText.slice(nlIdx + 1) : prevText;
    if (!curLine.trim() || STREAM_BLOCK_PREFIX_RE.test(curLine)) return false;

    const topTag = String(lastBlock.tagName || "").toUpperCase();
    let targetEl = null;
    let dirtyLi = null;
    if (topTag === "P" || topTag === "H2" || topTag === "H3" || topTag === "H4") {
      targetEl = lastBlock;
    } else if (topTag === "UL" || topTag === "OL") {
      const li = lastBlock.lastElementChild;
      if (li && String(li.tagName || "").toUpperCase() === "LI") {
        dirtyLi = li;
        targetEl = li.classList?.contains?.("md-task-item")
          ? (li.querySelector?.(".md-task-text") || null)
          : li;
      }
    } else if (topTag === "BLOCKQUOTE") {
      const p = lastBlock.lastElementChild;
      if (p && String(p.tagName || "").toUpperCase() === "P") targetEl = p;
    }
    if (!targetEl || !targetEl.childNodes) return false;
    const tn = targetEl.lastChild;
    if (!tn || tn.nodeType !== 3) return false;

    appendToTextNode(tn, delta);
    if (topTag === "BLOCKQUOTE" && lastBlock.dataset?.quoteSrc != null) lastBlock.dataset.quoteSrc += delta;
    delete assistantEl._rawInnerHtml;
    delete lastBlock._rawOuterHtml;
    if (dirtyLi) delete dirtyLi._rawOuterHtml;
    return true;
  }

  function stampRawBlockTree(node) {
    if (!node || typeof node.outerHTML !== "string" || node.outerHTML === "") return;
    node._rawOuterHtml = node.outerHTML;
    const tag = String(node.tagName || "").toUpperCase();
    if ((tag === "UL" || tag === "OL") && node.children) {
      for (const li of Array.from(node.children)) {
        if (typeof li.outerHTML === "string" && li.outerHTML !== "") li._rawOuterHtml = li.outerHTML;
      }
    } else if (node.classList?.contains?.("md-table-card")) {
      const tbody = node.querySelector?.("tbody");
      if (tbody?.children) {
        for (const tr of Array.from(tbody.children)) {
          if (typeof tr.outerHTML === "string" && tr.outerHTML !== "") tr._rawOuterHtml = tr.outerHTML;
          if (tr.children) {
            for (const cell of Array.from(tr.children)) {
              if (typeof cell.outerHTML === "string" && cell.outerHTML !== "") cell._rawOuterHtml = cell.outerHTML;
            }
          }
        }
      }
    }
  }

  function patchHtmlCardInPlace(curBlock, nextBlock) {
    if (!curBlock || !nextBlock) return false;
    if (!curBlock.classList?.contains?.("rv-html-card") || !nextBlock.classList?.contains?.("rv-html-card")) return false;
    const kind = curBlock.dataset?.rvKind || "";
    const hash = curBlock.dataset?.rvHash || "";
    if (!kind || !hash || kind !== (nextBlock.dataset?.rvKind || "") || hash !== (nextBlock.dataset?.rvHash || "")) return false;
    const nt = nextBlock.dataset?.rvTitle;
    if (nt !== undefined && curBlock.dataset?.rvTitle !== nt) curBlock.dataset.rvTitle = nt;
    const nal = nextBlock.getAttribute?.("aria-label");
    if (nal && curBlock.getAttribute?.("aria-label") !== nal) curBlock.setAttribute("aria-label", nal);
    curBlock._rawOuterHtml = nextBlock.outerHTML;
    return true;
  }

  function patchAssistantBlocksFrom(curEl, fromIdx, nextSlice, dirtyNodes = null, animateNew = false) {
    if (!curEl || !curEl.children || typeof curEl.appendChild !== "function") return false;
    const allCurKids = Array.from(curEl.children);
    const curKids = fromIdx > 0 ? allCurKids.slice(fromIdx) : allCurKids;
    const nextKids = Array.isArray(nextSlice) ? nextSlice : [];
    const prevLen = curKids.length;
    const minLen = Math.min(prevLen, nextKids.length);
    let prefix = 0;
    while (prefix < minLen) {
      if (patchHtmlCardInPlace(curKids[prefix], nextKids[prefix])) {
        prefix++;
        continue;
      }
      const curRaw = curKids[prefix]._rawOuterHtml !== undefined
        ? curKids[prefix]._rawOuterHtml
        : curKids[prefix].outerHTML;
      const nextBlockRaw = nextKids[prefix].outerHTML;
      if (curRaw !== nextBlockRaw) break;
      if (curKids[prefix]._rawOuterHtml === undefined) {
        curKids[prefix]._rawOuterHtml = nextBlockRaw;
      }
      prefix++;
    }
    if (prefix === prevLen && prefix === nextKids.length) {
      return true;
    }

    let startIdx = prefix;
    let streamIdx = 0;
    if (prefix < prevLen && prefix < nextKids.length) {
      const curBlk = curKids[prefix];
      const nextBlk = nextKids[prefix];
      const curTag = String(curBlk.tagName || "").toUpperCase();
      const nextTag = String(nextBlk.tagName || "").toUpperCase();
      if ((curTag === "UL" || curTag === "OL") && curTag === nextTag && curBlk.children && nextBlk.children && typeof curBlk.appendChild === "function") {
        const curLis = Array.from(curBlk.children);
        const nextLis = Array.from(nextBlk.children);
        if (
          curLis.length > 0 &&
          nextLis.length >= curLis.length &&
          curLis.every((li) => String(li.tagName || "").toUpperCase() === "LI") &&
          nextLis.every((li) => String(li.tagName || "").toUpperCase() === "LI")
        ) {
          let liPrefix = 0;
          while (liPrefix < curLis.length) {
            const cRaw = curLis[liPrefix]._rawOuterHtml !== undefined ? curLis[liPrefix]._rawOuterHtml : curLis[liPrefix].outerHTML;
            const nRaw = nextLis[liPrefix].outerHTML;
            if (cRaw !== nRaw) break;
            if (curLis[liPrefix]._rawOuterHtml === undefined) curLis[liPrefix]._rawOuterHtml = nRaw;
            liPrefix++;
          }
          if (liPrefix > 0 || nextLis.length > curLis.length) {
            const prevLiLen = curLis.length;
            for (let j = prevLiLen - 1; j >= liPrefix; j--) curLis[j].remove?.();
            for (let j = liPrefix; j < nextLis.length; j++) {
              const nLi = nextLis[j];
              nLi._rawOuterHtml = nLi.outerHTML;
              curBlk.appendChild(nLi);
              dirtyNodes?.push(nLi);
              if (animateNew && j >= prevLiLen) markStreamBlockEntering(nLi, streamIdx++);
            }
            curBlk._rawOuterHtml = nextBlk.outerHTML;
            startIdx = prefix + 1;
          }
        }
      } else if (patchTableCardInPlace(curBlk, nextBlk, dirtyNodes)) {
        startIdx = prefix + 1;
      } else if (patchCodeBlockInPlace(curBlk, nextBlk, dirtyNodes)) {
        startIdx = prefix + 1;
      } else if (patchHtmlCardInPlace(curBlk, nextBlk)) {
        startIdx = prefix + 1;
      }
    }

    for (let i = prevLen - 1; i >= startIdx; i--) {
      disposeHtmlCardsIn(curKids[i]);
      curKids[i].remove?.();
    }
    for (let i = startIdx; i < nextKids.length; i++) {
      const nb = nextKids[i];
      stampRawBlockTree(nb);
      curEl.appendChild(nb);
      dirtyNodes?.push(nb);
      if (animateNew && i >= prevLen) {
        markStreamBlockEntering(nb, streamIdx++);
      }
    }
    return true;
  }

  function resetAssistantStreamFreeze(assistantEl) {
    if (!assistantEl) return;
    assistantEl._streamFrozenLen = 0;
    assistantEl._streamFrozenPrefix = "";
    assistantEl._streamFrozenChildCount = 0;
  }

  function commitAssistantStreamText(assistantEl, nextText, opts = null) {
    if (!assistantEl) return { changed: false, fastPath: false };
    const text = String(nextText || "");
    const streaming = opts?.streaming !== false;
    const animateNew = !!opts?.animateNew;
    const basePath = opts?.basePath || "";
    const dirtyNodes = opts?.dirtyNodes || null;
    const prevText = typeof assistantEl._streamCommittedText === "string" ? assistantEl._streamCommittedText : "";

    if (!streaming) {
      const mdOpts = basePath ? { basePath } : null;
      const finalHtml = md(text, mdOpts);
      const nextNodes = parseHtmlNodes(finalHtml) || [];
      if (nextNodes.length && assistantEl.children && typeof assistantEl.appendChild === "function") {
        patchAssistantBlocksFrom(assistantEl, 0, nextNodes, dirtyNodes, false);
        assistantEl._rawInnerHtml = finalHtml;
      } else if (assistantEl.innerHTML !== finalHtml) {
        disposeHtmlCardsIn(assistantEl);
        assistantEl.innerHTML = finalHtml;
        stampAssistantRawBlocks(assistantEl);
        dirtyNodes?.push(assistantEl);
      }
      resetAssistantStreamFreeze(assistantEl);
      assistantEl._streamCommittedText = text;
      return { changed: true, fastPath: false };
    }

    if (text === prevText && !opts?.force) {
      return { changed: false, fastPath: false };
    }

    const split = splitSafeMarkdownStream(text);
    const prevFrozenLen = assistantEl._streamFrozenLen || 0;
    const prevFrozenCount = assistantEl._streamFrozenChildCount || 0;

    if (prevText.length > 0 && split.splitAt === prevFrozenLen && text.startsWith(prevText)) {
      if (tryAppendPlainTailTextNode(assistantEl, prevText, text, split.openFence)) {
        assistantEl._streamCommittedText = text;
        return { changed: true, fastPath: true };
      }
    }

    const baseOpts = basePath ? { basePath, noCache: true } : { noCache: true };
    const tailOpts = basePath ? { basePath, noCache: true, streaming: true } : { noCache: true, streaming: true };
    const canReuseFrozen = !!(
      prevFrozenLen > 0 &&
      prevFrozenCount > 0 &&
      assistantEl.children &&
      prevFrozenCount <= assistantEl.children.length &&
      split.splitAt >= prevFrozenLen &&
      split.normalized.startsWith(assistantEl._streamFrozenPrefix || "")
    );

    if (canReuseFrozen) {
      let frozenIdx = prevFrozenCount;
      let patchNodes = [];
      if (split.splitAt > prevFrozenLen) {
        const newlyFrozen = split.normalized.slice(prevFrozenLen, split.splitAt);
        const newlyFrozenNodes = newlyFrozen.trim() ? (parseHtmlNodes(md(newlyFrozen, baseOpts)) || []) : [];
        const tailNodes = split.activeTail.trim() ? (parseHtmlNodes(md(split.activeTail, tailOpts)) || []) : [];
        patchNodes = newlyFrozenNodes.concat(tailNodes);
        patchAssistantBlocksFrom(assistantEl, frozenIdx, patchNodes, dirtyNodes, animateNew);
        assistantEl._streamFrozenLen = split.splitAt;
        assistantEl._streamFrozenPrefix = split.frozenPrefix;
        assistantEl._streamFrozenChildCount = frozenIdx + newlyFrozenNodes.length;
      } else {
        const tailNodes = split.activeTail.trim() ? (parseHtmlNodes(md(split.activeTail, tailOpts)) || []) : [];
        patchAssistantBlocksFrom(assistantEl, frozenIdx, tailNodes, dirtyNodes, animateNew);
      }
    } else if (split.splitAt > 0) {
      const frozenNodes = split.frozenPrefix.trim() ? (parseHtmlNodes(md(split.frozenPrefix, baseOpts)) || []) : [];
      const tailNodes = split.activeTail.trim() ? (parseHtmlNodes(md(split.activeTail, tailOpts)) || []) : [];
      const combined = frozenNodes.concat(tailNodes);
      if (combined.length && assistantEl.children && typeof assistantEl.appendChild === "function") {
        patchAssistantBlocksFrom(assistantEl, 0, combined, dirtyNodes, animateNew);
      } else {
        const fullHtml = (split.frozenPrefix.trim() ? md(split.frozenPrefix, baseOpts) : "")
          + (split.activeTail.trim() ? md(split.activeTail, tailOpts) : "");
        disposeHtmlCardsIn(assistantEl);
        assistantEl.innerHTML = fullHtml;
        stampAssistantRawBlocks(assistantEl);
        dirtyNodes?.push(assistantEl);
      }
      assistantEl._streamFrozenLen = split.splitAt;
      assistantEl._streamFrozenPrefix = split.frozenPrefix;
      assistantEl._streamFrozenChildCount = frozenNodes.length;
    } else {
      const tailHtml = split.activeTail.trim() ? md(split.activeTail, tailOpts) : "";
      const tailNodes = tailHtml ? (parseHtmlNodes(tailHtml) || []) : [];
      if (tailNodes.length && assistantEl.children && typeof assistantEl.appendChild === "function") {
        patchAssistantBlocksFrom(assistantEl, 0, tailNodes, dirtyNodes, animateNew);
      } else if (assistantEl.innerHTML !== tailHtml) {
        disposeHtmlCardsIn(assistantEl);
        assistantEl.innerHTML = tailHtml;
        stampAssistantRawBlocks(assistantEl);
        dirtyNodes?.push(assistantEl);
      }
      resetAssistantStreamFreeze(assistantEl);
    }

    delete assistantEl._rawInnerHtml;
    assistantEl._streamCommittedText = text;
    return { changed: true, fastPath: false };
  }

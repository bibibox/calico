"use strict";

// The code of the topic view (js/17-topic-view.js) for a page stubbed in node: its functions and one-line helpers,
// without its wiring to the page. skip: those the page stubs itself.
const fs = require("node:fs");
const path = require("node:path");

module.exports = function topicViewCode(skip = {}) {
  const lines = fs.readFileSync(path.join(__dirname, "..", "js", "17-topic-view.js"), "utf8").split("\n");
  const out = [];
  for (let i = 0; i < lines.length; i++) {
    const m = lines[i].match(/^  (?:(?:async )?function|const) ([\w$]+)(?:\(| = (?:\(|\w+ =>))/);
    if (!m) continue;
    const from = i;
    if (!/[};]$/.test(lines[i].replace(/ \/\/ .*$/, ""))) while (!/^  }/.test(lines[i])) i++;
    if (!(m[1] in skip)) out.push(lines.slice(from, i + 1).join("\n").replace(/^  const /, "  var "));
  }
  return out.join("\n");
};

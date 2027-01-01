  // Project links are also used in the notebook. Reviews and the file viewer
  // need the selected outputs even when the project's page is no longer open.
  const paBase = (p) => String(p).replace(/[\\/]+$/, "").split(/[\\/]/).pop() || p;
  const PLK_TITLE_MAX = 100, PLK_URL_MAX = 4096;
  const plkSvg = (d) => `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="${d}"/></svg>`;
  const PLK_ART = {
    repo: "M5 3h14v18H5V3zm0 14h14M9 3v14M12 7h4",
    doc: "M5 3h9l5 5v13H5zM14 3v6h5M9 13h6M9 17h5",
    stats: "M4 4v16h16M8 16v-4m5 4V6m5 10V9",
    link: "M10 14a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-2 2M14 10a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l2-2",
  };
  // Roughly what a link is, by host and path: a Git repo, a document, a board, or anything else.
  function plkKind(url) {
    let u;
    try { u = new URL(url); } catch { return "link"; }
    const h = u.hostname.toLowerCase(), s = h + u.pathname.toLowerCase();
    if (/(^|\.)(github|gitlab|gitee|bitbucket|codeberg)\.|^(git|code)\./.test(h) || s.endsWith(".git")) return "repo";
    if (/\bdoc[sx]?\b|wiki|notion|confluence|readme|\.md$/.test(s)) return "doc";
    if (/dashboard|grafana|kanban|\bboards?\b|jira|trello|metabase|analytics/.test(s)) return "stats";
    return "link";
  }

  // Not a whole http(s) address without credentials (also 07k's outputs).
  function plkUrlBad(url) {
    let u = null;
    try { u = new URL(url); } catch { u = null; }
    return !u || projLen(url) > PLK_URL_MAX || /[\u0000-\u001f\u007f]/.test(url) || !/^https?:$/.test(u.protocol) || !u.hostname || !!u.username || !!u.password;
  }

  const po = { pid: "", key: "", seq: 0, gen: 0, list: null, removed: null, rmv: false, err: "", busy: false, saving: false, dseq: 0, from: null, gsrc: null, groups: [], gix: new Map() };
  const poPath = (pid = po.pid) => "/api/super/projects/" + encodeURIComponent(pid) + "/artifacts";
  const poName = (x) => x.title || x.url || paBase(x.path);
  const poFind = (id) => po.list?.find((x) => x.id === id) || po.removed?.find((x) => x.id === id) || null;
  const reviewableFile = (path) => /\.(?:html?|md|markdown|txt|csv|tsv|png|jpe?g|webp|gif|svg)$/i.test(path);

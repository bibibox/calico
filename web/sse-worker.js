/* Calico — one /api/events connection for every tab (openEvents in web/js/00-core-api-pickers.js):
   a browser allows six HTTP/1.1 connections to one origin, and each tab would hold one for good. */
"use strict";
const TYPES = ["ping", "super", "state", "state_delta", "quota"];
const streams = new Map(); // url -> { es, timer, ports: Map(port -> { tag, on, up }) }

// A stream's first frames are whole and the rest build on them, so a tab joining opens it anew for
// all: the others take the whole frames as after any reconnect, and hear nothing of it otherwise. Until
// it is open (on) the new tab hears nothing: the stream before builds on frames it never had.
function open(url, s) {
  s.es?.close();
  for (const tab of s.ports.values()) tab.on = true;
  const tag = s.ports.size === 1 ? [...s.ports.values()][0].tag : ""; // super_etag vouches for one tab's copy
  for (const tab of s.ports.values()) tab.tag = ""; // of when it joined: from here on it has the stream's
  const es = s.es = new EventSource(tag ? url + (url.includes("?") ? "&" : "?") + "super_etag=" + encodeURIComponent(tag) : url);
  const tell = (m) => { for (const [port, tab] of s.ports) if (tab.on) port.postMessage(m); };
  es.onopen = () => {
    for (const [port, tab] of s.ports) if (tab.on && !tab.up) { tab.up = true; port.postMessage({ type: "open" }); }
  };
  es.onerror = () => {
    for (const tab of s.ports.values()) tab.up = false;
    tell({ type: "error", state: es.readyState });
  };
  for (const type of TYPES) es.addEventListener(type, (e) => tell({ type, data: e.data, lastEventId: e.lastEventId }));
}

onconnect = ({ ports: [port] }) => {
  let url = "";
  const leave = () => {
    const s = streams.get(url);
    if (!s?.ports.delete(port) || s.ports.size) return;
    clearTimeout(s.timer);
    s.es?.close();
    streams.delete(url);
  };
  port.onmessage = ({ data }) => {
    if (!data.url) return leave();
    url = data.url;
    let s = streams.get(url);
    if (!s) streams.set(url, s = { es: null, timer: 0, ports: new Map() });
    s.ports.set(port, { tag: data.tag, on: false, up: false });
    clearTimeout(s.timer); // tabs restored together join as one
    s.timer = setTimeout(() => open(url, s), 20);
  };
  port.onclose = leave; // a tab that crashed, where browsers tell of it
};

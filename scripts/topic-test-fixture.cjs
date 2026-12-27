"use strict";

const { spawnSync } = require("node:child_process");

const fixture = process.env.CALICO_TOPIC_TEST_BINARY;
if (!fixture) throw new Error("A calico test binary is required for topic fixtures");

function project(input) {
  const result = spawnSync(fixture, ["-test.run=^TestTopicProjectionFixture$"], {
    input: JSON.stringify(input) + "\n",
    maxBuffer: 4 * 1024 * 1024,
    timeout: 5000,
    encoding: "utf8",
    env: { ...process.env, GORACE: `${process.env.GORACE || ""} atexit_sleep_ms=0`, CALICO_TOPIC_FIXTURE: "1" },
  });
  if (result.error || result.status !== 0) {
    throw new Error(result.error || result.stdout + result.stderr);
  }
  return JSON.parse(result.stdout.split("\n", 1)[0]);
}

// The VM tests supply synthetic messages and worker state. Project that fixture
// with Go before exercising the browser; the browser bundle is unchanged.
function install(ctx) {
  let cachedKey, cachedBody, cached;
  ctx.projectTopicFixture = (input) => {
    const key = JSON.stringify(input);
    if (key !== cachedKey) {
      const result = project(input);
      const body = JSON.stringify(result);
      if (body !== cachedBody) {
        cached = result;
        cachedBody = body;
      }
      cachedKey = key;
    }
    return cached;
  };
}

const setup = `
  function withTopicFixture(snapshot, entries, tasks = null) {
    const workers = new Map((snapshot.workers || []).filter(Boolean).map(w => [w.name, w]));
    for (const a of state.agents || []) {
      if (workers.has(a.name)) workers.set(a.name, { ...workers.get(a.name), status: a.status || workers.get(a.name).status });
    }
    const fixture = projectTopicFixture({
      entries, workers: [...workers.values()], pending: snapshot.hasPending ? snapshot.pending : undefined,
      pins: snapshot.pinned_topics?.filter((p) => typeof p === "string"), closed: snapshot.closed_topics, timers: snapshot.waiting_timers,
      processing: Object.fromEntries(Object.entries(snapshot.msg_states || {}).map(([id, ms]) => [id, ms.state === "processing"])),
      read: snapshot.last_read_entry_id, floor: snapshot.topic_read_floor, cursors: snapshot.topic_read_cursors, tasks, nowMillis: Math.floor(Date.now() / 1000) * 1000,
    });
    if (!snapshot.topics?.length) {
      return { ...snapshot, topics: fixture.topics, threads: fixture.threads, pending: snapshot.hasPending ? snapshot.pending : fixture.pending || [] };
    }
    const wire = (snapshot.topics || []).filter((t) => t.entry_ids);
    const known = new Set(wire.flatMap((t) => [t.root_id, ...t.entry_ids]));
    const unmapped = (t) => !known.has(t.root_id) && !t.entry_ids?.some((id) => known.has(id));
    const topics = [...wire, ...(fixture.topics || []).filter(unmapped)];
    const ids = new Set(topics.flatMap((t) => t.entry_ids || []));
    for (const t of snapshot.topics || []) {
      if (t.entry_ids || topics.some((row) => row.root_id === t.root_id || (row.topic && row.topic === t.topic)) || ids.has(t.latest_id)) continue;
      topics.push(t);
    }
    return { ...snapshot, topics, threads: (fixture.threads || []).filter(unmapped), pending: snapshot.hasPending ? snapshot.pending : fixture.pending || [] };
  }
`;

// Only test bundles opt into fixture projection. Dedicated snapshot consumers
// can pass literal wire fixtures or call project() directly.
function instrument(source) {
  return source.replace("  function computeReplyThreads(allEntries) {", setup + `
  function computeReplyThreads(allEntries) {
    const prev = sup;
    sup = withTopicFixture(sup, allEntries || []);
    try { return consumeTopicFixture(allEntries); }
    finally { sup = prev; }
  }
  function consumeTopicFixture(allEntries) {`
  ).replace("  function renderCalicoThreadsMenu(threadInfo, allEntries) {", `
  function renderCalicoThreadsMenu(threadInfo, allEntries) {
    const prev = sup;
    sup = withTopicFixture(sup, allEntries || allKnownEntries(), notebookData?.tasks);
    try { return renderTopicFixture(threadInfo, allEntries); }
    finally { sup = prev; }
  }
  function renderTopicFixture(threadInfo, allEntries) {`
  ).replace("  function computeWorkerThreadMap() {", `
  function computeWorkerThreadMap(info, entries) {
    const prev = sup;
    sup = withTopicFixture(sup, entries || allKnownEntries());
    try { return workerMapFixture(); }
    finally { sup = prev; }
  }
  function workerMapFixture() {`);
}
module.exports = { project, install, instrument };

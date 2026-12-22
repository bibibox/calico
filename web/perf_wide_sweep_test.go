package web

import (
	"strings"
	"testing"
)

// TestWidePerfFrontendKey verifies topicRenderKey / hashTopicValue emits
// compact (<80B) deterministic dual-hash keys instead of 100KB+
// JSON.stringify blobs, while detecting any nested mutation.
func TestWidePerfFrontendKey(t *testing.T) {
	t.Parallel()

	threadsJS, err := rawFS.ReadFile("js/04c-calico-chat-threads.js")
	if err != nil {
		t.Fatalf("read 04c-calico-chat-threads.js: %v", err)
	}
	if !strings.Contains(string(threadsJS), "function hashTopicValue(") {
		t.Fatalf("expected hashTopicValue in js/04c-calico-chat-threads.js")
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");

const threadsSrc = fs.readFileSync("js/04c-calico-chat-threads.js", "utf8");
const mHash = threadsSrc.match(/function hashTopicValue\(st, v\)[\s\S]*?function topicRenderKey\(\)[\s\S]*?\n  \}/);
assert.ok(mHash, "could not extract hashTopicValue + topicRenderKey");

let sup = { topics: [], threads: [] };
let detail = null;
const envTopic = new Function(
  "getSup", "activeThreadTopic",
  "var _topicInfoCache, _topicRenderKeyCache;\n" +
  mHash[0].replace(/sup\?\./g, "getSup()?.") +
  "\nreturn { hashTopicValue, topicRenderKey };"
)(() => sup, () => detail);

const topics = [];
for (let i = 0; i < 30; i++) {
  const wlinks = {};
  for (let j = 0; j < 20; j++) {
    wlinks["w-" + i + "-" + j] = { name: "w-" + i + "-" + j, label: "L" + j, status: j === 0 ? "working" : "gone", ended: j !== 0, score: j * 0.5 };
  }
  topics.push({ root_id: "e" + (1000 + i), latest_id: "e" + (2000 + i), topic: "T" + i, total_count: 10, worker_links: wlinks });
}
sup = { topics, threads: topics.slice(0, 5) };
detail = topics[0];

const k1 = envTopic.topicRenderKey();
assert.ok(k1.length > 10 && k1.length < 80, "expected compact key, got len=" + k1.length);

// Identical deep clone produces identical key despite new array/object references.
const cloneTopics = JSON.parse(JSON.stringify(topics));
sup = { topics: cloneTopics, threads: JSON.parse(JSON.stringify(topics.slice(0, 5))) };
detail = JSON.parse(JSON.stringify(topics[0]));
const kClone = envTopic.topicRenderKey();
assert.equal(kClone, k1, "deep clone must yield identical topicRenderKey");

// Undefined property ignored just like JSON.stringify.
const cloneWithUndef = JSON.parse(JSON.stringify(topics));
cloneWithUndef[0].extraUndef = undefined;
sup = { topics: cloneWithUndef, threads: sup.threads };
assert.equal(envTopic.topicRenderKey(), k1, "undefined property must not alter topicRenderKey");

// Nested mutations must change key.
const mutations = [
  (arr) => { arr[29].worker_links["w-29-19"].status = "error"; },
  (arr) => { arr[29].worker_links["w-29-19"].ended = false; },
  (arr) => { arr[29].worker_links["w-29-19"].score = 9.75; },
  (arr) => { arr[15].total_count = 11; },
  (arr) => { arr[0].extra = null; },
  (arr) => { arr.push({ root_id: "e9999" }); },
];
for (let i = 0; i < mutations.length; i++) {
  const mutated = JSON.parse(JSON.stringify(topics));
  mutations[i](mutated);
  sup = { topics: mutated, threads: JSON.parse(JSON.stringify(topics.slice(0, 5))) };
  detail = JSON.parse(JSON.stringify(topics[0]));
  const km = envTopic.topicRenderKey();
  assert.notEqual(km, k1, "mutation #" + i + " must invalidate topicRenderKey");
}

console.log("WIDE_PERF_FRONTEND_OK");
`

	out, err := runNodeScript(t, ".", script)
	if err != nil {
		t.Fatalf("node verification failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "WIDE_PERF_FRONTEND_OK") {
		t.Fatalf("unexpected node output: %s", string(out))
	}
}

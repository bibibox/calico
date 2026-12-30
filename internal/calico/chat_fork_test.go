package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeForkLog(t *testing.T, name string, lines ...string) (string, []int64) {
	t.Helper()
	var b strings.Builder
	offs := make([]int64, len(lines))
	for i, l := range lines {
		offs[i] = int64(b.Len())
		b.WriteString(l)
		b.WriteByte('\n')
	}
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return p, offs
}

func forkChainUUIDs(t *testing.T, path string, chain []claudeForkEntry) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range chain {
		var e struct {
			UUID string `json:"uuid"`
		}
		json.Unmarshal(b[c.off:c.off+int64(c.n)], &e)
		out = append(out, e.UUID)
	}
	return out
}

func TestClaudeForkKeepsParallelToolCalls(t *testing.T) {
	const src, fork = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	line := func(m map[string]any) string {
		m["sessionId"], m["cwd"] = src, "/w"
		b, _ := json.Marshal(m)
		return string(b)
	}
	user := func(id string, parent any, s string) string {
		return line(map[string]any{"type": "user", "uuid": id, "parentUuid": parent, "message": map[string]any{"role": "user", "content": s}})
	}
	result := func(id, parent, tool string) string { // Claude Code parents each result to its own call
		return line(map[string]any{"type": "user", "uuid": id, "parentUuid": parent, "sourceToolAssistantUUID": parent,
			"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": tool, "content": "ok"}}}})
	}
	asst := func(id, parent, msgID string, block map[string]any) string {
		return line(map[string]any{"type": "assistant", "uuid": id, "parentUuid": parent, "message": map[string]any{"id": msgID, "role": "assistant", "content": []any{block}}})
	}
	use := func(id string) map[string]any {
		return map[string]any{"type": "tool_use", "id": id, "name": "Bash", "input": map[string]any{"command": "true"}}
	}
	text := func(s string) map[string]any { return map[string]any{"type": "text", "text": s} }
	results := map[string]string{"r1": result("r1", "p1", "t1"), "r2": result("r2", "p2", "t2")}
	for _, tc := range []struct {
		name string
		done []string // results in the order the calls finished
	}{
		{"first call finishes first", []string{"r1", "r2"}},
		{"second call finishes first", []string{"r2", "r1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, offs := writeForkLog(t, src+".jsonl",
				user("u1", nil, "first"),
				asst("a1", "u1", "m1", text("one")),
				user("x1", "a1", "abandoned"), // rewound away, with a call of its own
				asst("x2", "x1", "m9", use("t9")),
				result("x3", "x2", "t9"),
				user("u2", "a1", "second"),
				asst("p1", "u2", "m2", use("t1")), // one response, two parallel calls
				asst("p2", "p1", "m2", use("t2")),
				results[tc.done[0]],
				results[tc.done[1]],
				asst("a2", tc.done[1], "m3", text("done")), // goes on from the last result
				user("u3", "a2", "third"),
			)
			_, chain, err := claudeForkPoint(p, offs[11], true, "third")
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"u1", "a1", "u2", "p1", "p2", tc.done[0], tc.done[1], "a2"}
			if got := forkChainUUIDs(t, p, chain); !slices.Equal(got, want) {
				t.Fatalf("chain = %v, want %v", got, want)
			}
			if _, err := writeClaudeFork(p, chain, src, fork, "分支"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestClaudeForkKeepsItsBranchUpToThePoint(t *testing.T) {
	const src, fork = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	line := func(m map[string]any) string {
		m["sessionId"] = src
		b, _ := json.Marshal(m)
		return string(b)
	}
	user := func(id string, parent any, text string) string {
		return line(map[string]any{"type": "user", "uuid": id, "parentUuid": parent, "cwd": "/w", "message": map[string]any{"role": "user", "content": text}})
	}
	asst := func(id, parent, msgID string, block map[string]any) string {
		return line(map[string]any{"type": "assistant", "uuid": id, "parentUuid": parent, "cwd": "/w", "message": map[string]any{"id": msgID, "role": "assistant", "content": []any{block}}})
	}
	text := func(s string) map[string]any { return map[string]any{"type": "text", "text": s} }
	p, offs := writeForkLog(t, src+".jsonl",
		user("u1", nil, "first"),                                                      // 0
		asst("a1", "u1", "m1", text("one")),                                           // 1
		user("x1", "a1", "abandoned"),                                                 // 2: rewound away
		asst("xa1", "x1", "mx", text("abandoned reply")),                              // 3
		user("u2", "a1", "second"),                                                    // 4
		asst("a2", "u2", "m2", map[string]any{"type": "thinking", "thinking": "hmm"}), // 5
		asst("a3", "a2", "m2", map[string]any{"type": "tool_use", "id": "T1", "name": "Bash", "input": map[string]any{"command": "ls"}}),                                                                                 // 6
		line(map[string]any{"type": "user", "uuid": "r1", "parentUuid": "a3", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "T1", "content": "ok"}}}}), // 7
		asst("a4", "r1", "m3", text("done two")),                                                                                          // 8
		line(map[string]any{"type": "custom-title", "customTitle": "alias"}),                                                              // 9
		line(map[string]any{"type": "system", "subtype": "compact_boundary", "uuid": "b1", "parentUuid": nil, "logicalParentUuid": "a4"}), // 10
		line(map[string]any{"type": "user", "uuid": "c1", "parentUuid": "b1", "isCompactSummary": true, "message": map[string]any{"role": "user", "content": "This session is being continued from a previous conversation that ran out of context. Summary."}}), // 11
		user("u3", "c1", "third"),             // 12
		asst("a5", "u3", "m5", text("three")), // 13
		line(map[string]any{"type": "attachment", "uuid": "q1", "parentUuid": "a5", "attachment": map[string]any{"type": "queued_command", "prompt": "queued", "origin": map[string]any{"kind": "human"}}}), // 14
	)

	// A reply: its own branch only, without the rewound turn or the title.
	pt, chain, err := claudeForkPoint(p, offs[4], false, "done two")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := forkChainUUIDs(t, p, chain), []string{"u1", "a1", "u2", "a2", "a3", "r1", "a4"}; !slices.Equal(got, want) || pt.upTo != "a4" {
		t.Fatalf("chain %v upTo %q, want %v", got, pt.upTo, want)
	}
	dst, err := writeClaudeFork(p, chain, src, fork, "分支")
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dst); err != nil || filepath.Dir(dst) != filepath.Dir(p) || filepath.Base(dst) != fork+".jsonl" || fi.Mode().Perm() != 0o600 {
		t.Fatalf("fork log %s: %v %v", dst, fi, err)
	}
	if title := claudeTitleOf(t, filepath.Dir(dst), fork); title != "分支" {
		t.Fatalf("the fork is titled %q", title)
	}
	f, _ := os.Open(dst)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.Contains(sc.Text(), `"custom-title"`) {
			continue
		}
		var e struct {
			UUID, ParentUUID, SessionID string
			ForkedFrom                  struct{ SessionID, MessageUUID string }
		}
		json.Unmarshal(sc.Bytes(), &e) // field names match case-insensitively
		if e.SessionID != fork || e.ForkedFrom.SessionID != src || e.ForkedFrom.MessageUUID != e.UUID {
			t.Fatalf("rewritten entry: %s", sc.Text())
		}
	}
	f.Close()
	tr := newTranscript(dst, "claude")
	tr.update()
	var users []string
	for _, m := range tr.msgs {
		if m.Kind == "user" {
			users = append(users, m.Text)
		}
	}
	if last := tr.msgs[len(tr.msgs)-1]; !slices.Equal(users, []string{"first", "second"}) || last.Kind != "assistant" || last.Text != "done two" {
		t.Fatalf("fork reads back as %v ending %+v", users, last)
	}
	if _, err := writeClaudeFork(p, chain, src, fork, "分支"); err == nil {
		t.Fatal("a fork must never write over an existing log")
	}
	broken := slices.DeleteFunc(slices.Clone(chain), func(c claudeForkEntry) bool { return c.off == offs[7] })
	if _, err := writeClaudeFork(p, broken, src, "33333333-3333-4333-8333-333333333333", "分支"); !errors.Is(err, errForkTools) {
		t.Fatalf("a tool call without its result: %v", err)
	}

	// Across a compaction: the boundary's logical parent carries the branch on.
	pt, chain, err = claudeForkPoint(p, offs[12], false, "three")
	if got, want := forkChainUUIDs(t, p, chain), []string{"u1", "a1", "u2", "a2", "a3", "r1", "a4", "b1", "c1", "u3", "a5"}; err != nil || !slices.Equal(got, want) || pt.last {
		t.Fatalf("chain %v last %v err %v, want %v", got, pt.last, err, want)
	}

	// Before a question: up to its parent; before the first one, a fresh session.
	if pt, chain, err = claudeForkPoint(p, offs[4], true, "second"); err != nil || pt.fresh || pt.upTo != "a1" || len(chain) != 2 {
		t.Fatalf("before second: %+v %d %v", pt, len(chain), err)
	}
	if pt, _, err = claudeForkPoint(p, offs[0], true, "first"); err != nil || !pt.fresh {
		t.Fatalf("before first: %+v %v", pt, err)
	}
	for _, c := range []struct {
		at   int64
		user bool
		text string
		err  error
	}{
		{offs[14], true, "queued", errForkQueued},
		{offs[4], true, "edited since", errForkChanged},
		{offs[4], false, "one", errForkChanged},
		{offs[5], true, "hmm", errForkGone},
	} {
		if _, _, err := claudeForkPoint(p, c.at, c.user, c.text); !errors.Is(err, c.err) {
			t.Errorf("at %d user %v: %v, want %v", c.at, c.user, err, c.err)
		}
	}

	// A branch whose links break off (an entry the log lacks, or a loop) is refused, never cut
	// short: before "orphan" it would otherwise pass for a fresh session.
	p, offs = writeForkLog(t, src+".jsonl",
		user("o1", "missing", "orphan"),          // 0
		asst("oa", "o1", "mo", text("orphaned")), // 1
		user("l1", "la", "loop"),                 // 2
		asst("la", "l1", "ml", text("looped")),   // 3
	)
	for _, c := range []struct {
		at   int64
		user bool
		text string
	}{{offs[0], true, "orphan"}, {offs[0], false, "orphaned"}, {offs[2], false, "looped"}} {
		if pt, _, err := claudeForkPoint(p, c.at, c.user, c.text); !errors.Is(err, errForkBroken) {
			t.Errorf("%q: %+v %v, want a broken log", c.text, pt, err)
		}
	}
}

func TestCodexForkPointMapsNativeTurns(t *testing.T) {
	ev := func(typ, turn string) string {
		return `{"type":"event_msg","payload":{"type":"` + typ + `","turn_id":"` + turn + `"}}`
	}
	msg := func(role, text string) string {
		b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "role": role, "content": []any{map[string]any{"type": "input_text", "text": text}}}})
		return string(b)
	}
	p, offs := writeForkLog(t, "rollout-2026-12-17T00-00-00-x.jsonl",
		`{"type":"session_meta","payload":{"id":"x"}}`,                  // 0
		ev("task_started", "t1"),                                        // 1
		`{"type":"turn_context","payload":{"turn_id":"t1","cwd":"/w"}}`, // 2
		msg("user", "<environment_context>x</environment_context>"),     // 3
		msg("user", "first"),                                            // 4
		msg("assistant", "one"),                                         // 5
		ev("task_complete", "t1"),                                       // 6
		ev("task_started", "t2"),                                        // 7
		msg("user", "second"),                                           // 8
		msg("assistant", "two"),                                         // 9
		msg("user", "steer"),                                            // 10: went into the running t2
		msg("assistant", "two more"),                                    // 11
		ev("task_complete", "t2"),                                       // 12
		ev("task_started", "t3"),                                        // 13
		msg("user", "third"),                                            // 14
		msg("assistant", "three"),                                       // 15: t3 still running
	)
	for _, c := range []struct {
		name  string
		line  int
		user  bool
		text  string
		turn  string
		tail  string // the last native turn the fork keeps
		fresh bool
		err   error
	}{
		{"before the first question", 4, true, "first", "", "", true, nil},
		{"before a question", 8, true, "second", "t2", "t1", false, nil},
		{"after a reply", 4, false, "one", "t1", "t1", false, nil},
		{"after the reply that ends a steered turn", 10, false, "two more", "t2", "t2", false, nil},
		{"before a steered question", 10, true, "steer", "", "", false, errForkQueued},
		{"after a reply a steered question follows", 8, false, "two", "", "", false, errForkQueued},
		{"a turn still running", 14, false, "three", "", "", false, errForkRunning},
		{"edited text", 8, true, "other", "", "", false, errForkChanged},
		{"not a question", 5, true, "one", "", "", false, errForkGone},
	} {
		pt, err := codexForkPoint(p, offs[c.line], c.user, c.text)
		if !errors.Is(err, c.err) {
			t.Errorf("%s: %v, want %v", c.name, err, c.err)
			continue
		}
		if c.err == nil && (pt.fresh != c.fresh || (!c.fresh && (pt.turn != c.turn || pt.tail != c.tail))) {
			t.Errorf("%s: %+v", c.name, pt)
		}
	}

	// A turn that ended on commentary (a mid-turn note) has no final reply to fork after.
	p, offs = writeForkLog(t, "rollout-2026-12-17T00-00-01-y.jsonl",
		`{"type":"session_meta","payload":{"id":"y"}}`, // 0
		ev("task_started", "t1"),                       // 1
		msg("user", "ask"),                             // 2
		`{"type":"response_item","payload":{"type":"message","role":"assistant","phase":"commentary","content":[{"type":"output_text","text":"looking"}]}}`, // 3
		ev("task_complete", "t1"), // 4
	)
	if pt, err := codexForkPoint(p, offs[2], false, "looking"); !errors.Is(err, errForkNoReply) {
		t.Fatalf("after commentary: %+v %v, want no final reply", pt, err)
	}
}

func TestCodexAppServerCallForksWithExperimentalAPI(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "codex")
	script := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"id":1'*) case "$line" in *'"experimentalApi":true'*) echo '{"id":1,"result":{}}' ;; *) echo '{"id":1,"error":{"message":"experimental off"}}' ;; esac ;;
    *'"id":2'*) case "$line" in *'"method":"thread/fork"'*'"beforeTurnId":"t2"'*) echo '{"method":"thread/started","params":{}}'; echo '{"id":2,"result":{"thread":{"id":"22222222-2222-4222-8222-222222222222"}}}' ;; *) echo '{"id":2,"error":{"message":"bad request"}}' ;; esac ;;
  esac
done
`
	if err := writeExecFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, err := codexAppServerCall(ctx, bin, true, "thread/fork", map[string]any{"threadId": "x", "beforeTurnId": "t2"})
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Thread struct{ ID string }
	}
	json.Unmarshal(raw, &res)
	if res.Thread.ID != "22222222-2222-4222-8222-222222222222" {
		t.Fatalf("result %s", raw)
	}
	if _, err := codexAppServerCall(ctx, bin, false, "thread/fork", map[string]any{"threadId": "x", "beforeTurnId": "t2"}); err == nil {
		t.Fatal("without the experimental API the fake refuses; the error must come back")
	}
}

// Fork the first question from an ended Codex log: only a new session
// starts. A changed record or point must not start anything.
func TestHistoryFork(t *testing.T) {
	h, fake := sessionCommandHub(t)
	fakeAgentBins(t, "codex")
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	e := &Ended{ID: "off", Kind: "codex", Session: actionsTestSession, Cwd: h.dir, CalicoBorn: true, Reason: "off_duty", Ended: time.Now()}
	history.Lock()
	history.list, history.loaded = []*Ended{e}, true
	history.Unlock()
	path := writeCodexRolloutWithPrompt(t, root, e.Session, h.dir, e.Ended, e.Ended, "", nil)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"first"}]}}
`)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	msgs, _, _, err := h.srv.transcriptPage(e.Kind, e.Session, e.Cwd, 0, 0, 10, false)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("history: %v %v", msgs, err)
	}
	row := h.srv.endedViews([]*Ended{e})[0]
	if !row.Actions.Fork {
		t.Fatal("missing history action")
	}
	target := map[string]any{"id": e.ID, "sid": row.SID, "machine": "", "kind": e.Kind, "session": e.Session}
	input := map[string]any{"msg": "user", "session": e.Session, "turn_id": msgs[0].TurnID, "text": "edited"}
	check := func(want int) {
		t.Helper()
		code, body := postSessionCommand(h, "fork-history", target, input)
		if code != want || want == 200 && (body["sid"] == row.SID || body["pane_id"] != "w1:p1") {
			t.Fatalf("fork: %d %v", code, body)
		}
	}
	check(409)
	input["text"] = "first"
	target["sid"] = "stale"
	check(409)
	target["sid"] = row.SID
	sp := h.srv.sup
	sp.mu.Lock()
	sp.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{"codex": {Command: "custom-codex"}}
	sp.mu.Unlock()
	if h.srv.endedViews([]*Ended{e})[0].Actions.Fork {
		t.Fatal("custom launcher offered a history fork")
	}
	check(409)
	sp.mu.Lock()
	sp.st.Settings.EngineOverrides = nil
	sp.mu.Unlock()
	// A stale history row must not allow a fork while its native run is live.
	run := personalRun{Kind: e.Kind, Session: e.Session, Cwd: h.dir}
	if err := h.srv.registerPersonal(&launchSID{sid: row.SID}, &run); err != nil {
		t.Fatal(err)
	}
	check(409)
	if err := h.srv.updatePersonal(run, nil); err != nil {
		t.Fatal(err)
	}
	check(200)
	if runs := fake.started(); len(runs) != 1 || slices.Contains(runs[0], e.Session) || len(fake.prompted()) != 0 || h.srv.endedTarget(commandTarget{ID: e.ID, SID: row.SID, Kind: e.Kind, Session: e.Session}) == nil {
		t.Fatalf("original was resumed or changed: %v", runs)
	}
}

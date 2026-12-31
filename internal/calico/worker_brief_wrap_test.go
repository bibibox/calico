package calico

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestWorkerBriefIsTaskFirstAndInjectionShapedFree locks the Phase-1 fix for
// the safety-classifier false positive: the spawn brief leads with the human
// task and closes with plain local CLI collaboration notes, never the legacy
// role-override sentence or the fake system event envelope.
func TestWorkerBriefIsTaskFirstAndInjectionShapedFree(t *testing.T) {
	t.Parallel()

	task := "Refactor the worker brief wrapper so the task body is delivered first."
	w := &Worker{Name: "fix-worker-brief-wrap", Thread: mainThread, Task: task}
	brief := workerBrief("calico", w)

	if !strings.HasPrefix(brief, task+"\n\n") {
		t.Fatalf("brief must lead with the task followed by a blank line:\n%s", brief)
	}
	for _, want := range []string{
		workerBriefFooterHeading + ` for worker "fix-worker-brief-wrap" (thread ` + mainThread + `):`,
		"`calico report`",
		"BLOCKED:",
	} {
		if !strings.Contains(brief, want) {
			t.Fatalf("workerBrief missing %q:\n%s", want, brief)
		}
	}
	for _, banned := range []string{
		"You are worker",
		"managed by Calico",
		"Calico relays between you and the human",
		"system · from calico",
		"How this works:",
		"Your task:",
		"starting with `[calico]`",
		"what you found or changed",
		"Calico decides or asks the human",
	} {
		if strings.Contains(brief, banned) {
			t.Fatalf("workerBrief must not contain injection-shaped legacy copy %q:\n%s", banned, brief)
		}
	}

	// The lone initial trigger is delivered as the clean brief itself (outer
	// trimming only) with no [calico] event envelope wrapped around it.
	trig := &Trigger{
		ID: "t16309", Source: "system", Thread: mainThread, From: routerName,
		Text: brief, At: time.Date(2026, 11, 30, 13, 59, 0, 0, time.Local),
	}
	got := formatDeliverPrompt(w.Name, false, "", 200, "calico", []*Trigger{trig})
	if want := strings.TrimSpace(brief); got != want {
		t.Fatalf("initial brief delivery must equal the clean brief verbatim\ngot:\n%s\nwant:\n%s", got, want)
	}
	if strings.HasPrefix(got, "[calico]") {
		t.Fatalf("initial worker brief must not carry a [calico] envelope header:\n%s", got)
	}
}

// TestWorkerBriefOversizedSpillPreservesReportFooter covers the >workerBriefDeliverSpillRunes
// brief path: only the task head is sliced, the spill note carries the target
// bin and trigger id, and the trailing report/BLOCKED footer survives.
func TestWorkerBriefOversizedSpillPreservesReportFooter(t *testing.T) {
	t.Parallel()

	task := strings.Repeat("Keep the task specification detailed and unambiguous. ", 250)
	w := &Worker{Name: "wk-spill", Thread: mainThread, Task: task}
	brief := workerBrief("/usr/local/bin/calico", w)
	if len([]rune(brief)) <= workerBriefDeliverSpillRunes {
		t.Fatalf("fixture brief = %d runes, want > %d", len([]rune(brief)), workerBriefDeliverSpillRunes)
	}
	trig := &Trigger{ID: "t16310", Source: "system", Thread: mainThread, From: routerName, Text: brief, At: time.Now()}
	got := formatDeliverPrompt(w.Name, false, "", 200, "/usr/local/bin/calico", []*Trigger{trig})

	if !strings.Contains(got, "[spilled; run `/usr/local/bin/calico show t16310`]") {
		t.Fatalf("missing spill note with target bin and trigger id:\n%s", got)
	}
	for _, want := range []string{
		workerBriefFooterHeading,
		"`/usr/local/bin/calico report`",
		"BLOCKED:",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("spilled brief lost trailing collaboration note %q:\n%s", want, got)
		}
	}
	spillAt := strings.Index(got, "[spilled;")
	footAt := strings.Index(got, workerBriefFooterMarker)
	if spillAt < 0 || footAt < 0 || spillAt > footAt {
		t.Fatalf("spill note must precede the preserved footer marker (spill=%d foot=%d)", spillAt, footAt)
	}
	if !strings.HasSuffix(got, "prefixed with BLOCKED: and your suggested option.") {
		t.Fatalf("the collaboration footer must remain the trailing content, tail=%q", tailRunes(got, 120))
	}
}

func tailRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

// TestRouterEventEnvelopeFormatRemainsUnchanged guards the compatibility
// contract: the Router's "[calico] N new event(s)" batch format with the full
// "#id · thread · source · from" header is untouched, while Worker follow-ups
// use the new metadata-free light header.
func TestRouterEventEnvelopeFormatRemainsUnchanged(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 30, 13, 59, 0, 0, time.Local)
	routerTrig := &Trigger{ID: "t16309", Source: "system", Thread: mainThread, From: routerName, Text: "Please review the brief-wrap change.", At: at}
	got := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{routerTrig})
	wantHeader := "[calico] 1 new event\n\n#t16309 · chat:main · system · from calico · 13:59\n"
	if !strings.HasPrefix(got, wantHeader) {
		t.Fatalf("router single-event envelope header changed:\nwant prefix %q\ngot:\n%s", wantHeader, got)
	}
	if !strings.Contains(got, "  Please review the brief-wrap change.") {
		t.Fatalf("router event body must keep its two-space indent:\n%s", got)
	}
	if strings.Contains(got, "only when the human needs a response") {
		t.Fatalf("router delivery must not append redundant per-turn reply tail:\n%s", got)
	}

	batch := []*Trigger{
		{ID: "t16309", Source: "system", Thread: mainThread, From: routerName, Text: "first event", At: at},
		{ID: "t16311", Source: "webhook:github", Thread: "github:org/repo#12", From: "github", Text: "second event", At: at.Add(2 * time.Minute)},
	}
	batchGot := formatDeliverPrompt(routerName, false, "", 200, "calico", batch)
	if !strings.HasPrefix(batchGot, "[calico] 2 new events (batched)\n") {
		t.Fatalf("router batch header changed:\n%s", batchGot)
	}
	for _, want := range []string{
		"#t16309 · chat:main · system · from calico · 13:59",
		"#t16311 · github:org/repo#12 · webhook:github · from github · 14:01",
	} {
		if !strings.Contains(batchGot, want) {
			t.Fatalf("router batch must keep the full source/from header %q:\n%s", want, batchGot)
		}
	}

	// A later Worker send follow-up gets a clean bracket-free header carrying
	// only the trigger ref, never [calico] or source/from metadata.
	follow := &Trigger{ID: "t16320", Source: "router", Thread: mainThread, Text: "Please also add the regression test.", At: at.Add(5 * time.Minute)}
	followGot := formatDeliverPrompt("fix-worker-brief-wrap", false, "", 200, "calico", []*Trigger{follow})
	if !strings.HasPrefix(followGot, "Follow-up (ref #t16320):\n") {
		t.Fatalf("worker follow-up header changed:\n%s", followGot)
	}
	for _, banned := range []string{"[calico]", "· system", "from calico", "· router ·"} {
		if strings.Contains(followGot, banned) {
			t.Fatalf("worker follow-up must not carry bracket/event metadata %q:\n%s", banned, followGot)
		}
	}

	// A batched worker follow-up list uses the plural header and per-trigger
	// Ref headings without bracketed control tokens.
	batchFollow := formatWorkerDeliverPrompt("fix-worker-brief-wrap", "calico", []*Trigger{
		{ID: "t16320", Source: "router", At: at.Add(5 * time.Minute), Text: "one"},
		{ID: "t16321", Source: "router", At: at.Add(6 * time.Minute), Text: "two"},
	})
	if !strings.HasPrefix(batchFollow, "Follow-ups (2):\n\nRef #t16320:\none\n\nRef #t16321:\ntwo\n") {
		t.Fatalf("worker batch follow-up header changed:\n%s", batchFollow)
	}
	if strings.Contains(batchFollow, "[calico]") || strings.Contains(batchFollow, "system ·") || strings.Contains(batchFollow, "from calico") {
		t.Fatalf("worker batch follow-ups must not carry bracket/envelope metadata:\n%s", batchFollow)
	}
}

// TestAgyTranscriptMetaRecognizesTaskFirstBrief ensures Antigravity transcript
// pairing still identifies the worker from the new footer marker, while the
// legacy role-override regex keeps pairing transcripts already on disk.
func TestAgyTranscriptMetaRecognizesTaskFirstBrief(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	brain := filepath.Join(dir, "brain")
	firstLine := func(content string) string {
		b, err := json.Marshal(map[string]any{
			"step_index": 0,
			"type":       "USER_INPUT",
			"source":     "USER_EXPLICIT",
			"created_at": time.Now().Format(time.RFC3339Nano),
			"content":    content,
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	newBrief := workerBrief("calico", &Worker{Name: "fix-worker-brief-wrap", Thread: mainThread, Task: "Refactor the brief wrapper."})
	pNew := writeAgyTranscript(t, brain, "conv-new-brief", firstLine("<USER_REQUEST>\n"+newBrief+"\n</USER_REQUEST>"))
	mNew := agyTranscriptMeta(pNew)
	if mNew.workerName != "fix-worker-brief-wrap" {
		t.Fatalf("new-format brief meta.workerName = %q, want fix-worker-brief-wrap", mNew.workerName)
	}
	if mNew.subagent {
		t.Fatalf("worker brief transcript must not be flagged as a subagent")
	}

	legacyContent := "<USER_REQUEST>\n[calico] 1 new event\n  You are worker \"legacy-worker\", managed by Calico (thread chat:main). Your task: old\n</USER_REQUEST>"
	pLegacy := writeAgyTranscript(t, brain, "conv-legacy-brief", firstLine(legacyContent))
	if mLegacy := agyTranscriptMeta(pLegacy); mLegacy.workerName != "legacy-worker" {
		t.Fatalf("legacy brief meta.workerName = %q, want legacy-worker", mLegacy.workerName)
	}

	pPlain := writeAgyTranscript(t, brain, "conv-plain", firstLine("Can you help me debug this flaky test?"))
	if mPlain := agyTranscriptMeta(pPlain); mPlain.workerName != "" {
		t.Fatalf("plain human transcript must not yield a worker name, got %q", mPlain.workerName)
	}
}

// TestCalicoTranscriptMarkedClassifiesBriefs verifies the external-session
// filter can recognise Calico-owned transcripts whose first line is now the
// bare task body (no [calico] title prefix), and leaves ordinary human
// transcripts alone.
func TestCalicoTranscriptMarkedClassifiesBriefs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFile := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	newBrief := workerBrief("calico", &Worker{Name: "w-new", Thread: mainThread, Task: "Do the thing."})
	cases := []struct {
		name    string
		content string
		want    bool
	}{
		{"new-task-first-brief.txt", newBrief, true},
		{"legacy-role-brief.txt", `You are worker "w-old", managed by Calico (thread chat:main). Your task: old`, true},
		{"router-single-envelope.txt", "[calico] 1 new event\n\n#t1 · chat:main · system · from calico · 10:00", true},
		{"router-batch-envelope.txt", "[calico] 3 new events (batched)\n", true},
		{"router-start.txt", "[calico] Session start. Read ROUTER.md", true},
		{"worker-followup.txt", "[calico] Follow-up for this task\n\n#t9 · 10:05\nkeep going", true},
		{"human-chat.txt", "please review my pull request and explain the test failure", false},
		{"unrelated.json", `{"title":"shopping list","messages":["milk","eggs"]}`, false},
	}
	for _, c := range cases {
		if got := calicoTranscriptMarked(writeFile(c.name, c.content)); got != c.want {
			t.Errorf("calicoTranscriptMarked(%s) = %v, want %v", c.name, got, c.want)
		}
	}
	if calicoTranscriptMarked(filepath.Join(dir, "does-not-exist.txt")) {
		t.Fatalf("missing transcript must not be marked as Calico")
	}

	// Title-based recognition keeps its legacy contract.
	if !calicoSession("[calico] 1 new event") {
		t.Fatalf("calicoSession must still recognise [calico] titles")
	}
	if !calicoSession(`You are worker "x", managed by Calico`) {
		t.Fatalf("calicoSession must still recognise legacy worker titles")
	}
	if calicoSession("Refactor the worker brief wrapper so the task body comes first.") {
		t.Fatalf("bare task title must not be classified by title alone")
	}
}

// What a transcript's first line said is read once, till the file is another.
func TestAgyTranscriptMetaFollowsTheFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	write := func(typ string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(`{"type":"`+typ+`","content":"hi"}`+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	write("SYSTEM_MESSAGE", at)
	if !agyTranscriptMeta(path).subagent {
		t.Fatal("a system message first is a subagent's")
	}
	write("USER_INPUT_NEW", at) // as long, at the same time, in the same file: taken for unchanged
	if !agyTranscriptMeta(path).subagent {
		t.Fatal("an unchanged file was read again")
	}
	write("USER_INPUT", at.Add(time.Second))
	if m := agyTranscriptMeta(path); m.subagent || m.firstPrompt != "hi" {
		t.Fatalf("a changed file kept its old meta: %+v", m)
	}
	os.Remove(path)
	if agyTranscriptMeta(path).parsed {
		t.Fatal("a deleted file kept its meta")
	}
	if os.Getuid() == 0 {
		return // reads everything
	}
	write("SYSTEM_MESSAGE", at)
	os.Chmod(path, 0)
	if agyTranscriptMeta(path).parsed {
		t.Fatal("read a file it may not")
	}
	os.Chmod(path, 0o600)
	if !agyTranscriptMeta(path).subagent {
		t.Fatal("a read that failed once was kept")
	}
}

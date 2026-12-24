package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestReplyReLocksExistingExplicitTopicAndPreservesUntaggedNaming(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Now().UTC().Truncate(time.Second)

	sp.mu.Lock()
	// 1) Untagged user entry: accepts a brand-new --topic cleanly.
	uUntagged := sp.addEntryLocked("user", mainThread, "Please check this alert", "", "")
	// 2) Explicitly tagged user entry (Topic Alpha) + untagged child reply quoting it.
	uAlpha := sp.addEntryLocked("user", mainThread, "Investigate login latency", "", "")
	uAlpha.Topic = "Topic Alpha"
	uAlphaChild := sp.addEntryReLocked("user", mainThread, "Also check timeout config", "", "", &Quote{Entry: uAlpha.ID, Who: "你", Text: uAlpha.Text})
	tChatAlpha := sp.ingestLocked("chat", mainThread, "you", uAlpha.Text, "", "", uAlpha.ID)
	tChatAlpha.Topic = "Topic Alpha"
	tChatAlpha.Status = "delivered"

	// 3) Worker in Topic Alpha (without OriginEntry) + real report trigger and hidden turn trigger.
	sp.st.Workers["wk-alpha"] = &Worker{
		ID:        "w-alpha",
		Name:      "wk-alpha",
		Kind:      "claude",
		Thread:    mainThread,
		Topic:     "Topic Alpha",
		Status:    "done",
		CreatedAt: now.Add(-2 * time.Minute),
	}
	tHiddenWorkerAlpha := sp.ingestLocked("worker", mainThread, "wk-alpha", "worker wk-alpha finished turn", "", "", "wk-alpha")
	tHiddenWorkerAlpha.Status = "delivered"
	tHiddenWorkerAlpha.Meta = map[string]string{
		triggerMetaWorkerID: "w-alpha",
		triggerMetaKind:     workerTriggerTurn,
		triggerMetaSummary:  "finished turn",
	}

	// 4) Timer trigger carrying Topic Alpha.
	tTimerAlpha := sp.ingestLocked("timer", mainThread, "timer", "nightly alpha check", "", "", "m1")
	tTimerAlpha.Topic = "Topic Alpha"
	tTimerAlpha.Status = "delivered"

	// 5) Cold SQLite entry in Topic Cold (evicted outside 600-entry hot window).
	uCold := &Entry{ID: "e9000", Role: "user", Thread: mainThread, Topic: "Topic Cold", Text: "Old cold message", At: now.Add(-3 * time.Hour)}
	if err := upsertEntryData(env.db, uCold); err != nil {
		sp.mu.Unlock()
		t.Fatal(err)
	}
	sp.mu.Unlock()

	if err := sp.Report("wk-alpha", "checked"); err != nil {
		t.Fatalf("Report wk-alpha: %v", err)
	}
	sp.mu.Lock()
	tWorkerAlpha := sp.st.Triggers[len(sp.st.Triggers)-1]
	tWorkerAlpha.Status = "delivered"
	sp.mu.Unlock()

	// A) Untagged entry accepts new --topic with no warning and backbinds source.
	rNew, warnNew := sp.ReplyWithTopic(mainThread, "Created a fresh topic.", uUntagged.ID, nil, false, nil, SourceMeta{}, false, "Fresh Topic")
	if warnNew != "" || rNew.Topic != "Fresh Topic" {
		t.Fatalf("untagged reply = (topic=%q, warn=%q), want (Fresh Topic, empty)", rNew.Topic, warnNew)
	}
	sp.mu.Lock()
	if got := sp.findEntryLocked(uUntagged.ID); got == nil || got.Topic != "Fresh Topic" {
		sp.mu.Unlock()
		t.Fatalf("untagged entry not backbound: %+v", got)
	}
	sp.mu.Unlock()

	// B) Replying to Topic Alpha with conflicting --topic Topic Beta locks to Topic Alpha + warning.
	rLock, warnLock := sp.ReplyWithTopic(mainThread, "Found the latency cause.", uAlpha.ID, nil, false, nil, SourceMeta{}, false, "Topic Beta")
	if rLock.Topic != "Topic Alpha" {
		t.Fatalf("locked reply topic = %q, want Topic Alpha", rLock.Topic)
	}
	if !strings.Contains(warnLock, "already belongs to topic") || !strings.Contains(warnLock, "Topic Alpha") || !strings.Contains(warnLock, "Topic Beta") {
		t.Fatalf("expected clear topic lock warning, got %q", warnLock)
	}

	// C) Replying to untagged child of Topic Alpha with conflicting --topic Topic Beta locks to Topic Alpha
	//    and backbinds Topic Alpha (not Topic Beta) onto the untagged child.
	rChild, warnChild := sp.ReplyWithTopic(mainThread, "Timeout config verified.", uAlphaChild.ID, nil, false, nil, SourceMeta{}, false, "Topic Beta")
	if rChild.Topic != "Topic Alpha" || !strings.Contains(warnChild, "already belongs to topic") {
		t.Fatalf("child lock = (topic=%q, warn=%q), want (Topic Alpha, warning)", rChild.Topic, warnChild)
	}
	sp.mu.Lock()
	if got := sp.findEntryLocked(uAlphaChild.ID); got == nil || got.Topic != "Topic Alpha" {
		sp.mu.Unlock()
		t.Fatalf("child entry backbound wrong topic: %+v", got)
	}
	sp.mu.Unlock()

	// D) Case-variant of the same topic normalizes to canonical casing with NO warning.
	rCase, warnCase := sp.ReplyWithTopic(mainThread, "Same topic lowercase.", uAlpha.ID, nil, false, nil, SourceMeta{}, false, "topic alpha")
	if warnCase != "" || rCase.Topic != "Topic Alpha" {
		t.Fatalf("case-variant reply = (topic=%q, warn=%q), want (Topic Alpha, empty)", rCase.Topic, warnCase)
	}

	// E) Omitting --topic keeps stored Entry.Topic empty (preserves dynamic inheritance contract).
	rOmit, warnOmit := sp.ReplyWithTopic(mainThread, "No topic flag.", uAlpha.ID, nil, false, nil, SourceMeta{}, false, "")
	if warnOmit != "" || rOmit.Topic != "" {
		t.Fatalf("omitted-topic reply = (topic=%q, warn=%q), want (empty, empty)", rOmit.Topic, warnOmit)
	}

	// F) Trigger references (chat, worker report, hidden worker event, timer) and cold SQLite entry all lock to their explicit topic.
	for _, tc := range []struct {
		name string
		reID string
		want string
	}{
		{"chat-trigger", tChatAlpha.ID, "Topic Alpha"},
		{"worker-trigger", "#" + tWorkerAlpha.ID, "Topic Alpha"},
		{"hidden-worker-trigger", tHiddenWorkerAlpha.ID, "Topic Alpha"},
		{"timer-trigger", tTimerAlpha.ID, "Topic Alpha"},
		{"cold-entry", uCold.ID, "Topic Cold"},
	} {
		rep, warn := sp.ReplyWithTopic(mainThread, "Checked "+tc.name, tc.reID, nil, false, nil, SourceMeta{}, false, "Topic Beta")
		if rep.Topic != tc.want {
			t.Fatalf("%s: topic = %q, want %q (warn=%q)", tc.name, rep.Topic, tc.want, warn)
		}
		if !strings.Contains(warn, "already belongs to topic") {
			t.Fatalf("%s: expected lock warning, got %q", tc.name, warn)
		}
	}

	// G) Unquoted reply (no --re) can still freely start a new topic.
	rStandalone, warnStandalone := sp.ReplyWithTopic(mainThread, "Standalone new topic.", "", nil, false, nil, SourceMeta{}, false, "Topic Beta")
	if warnStandalone != "" || rStandalone.Topic != "Topic Beta" {
		t.Fatalf("standalone reply = (topic=%q, warn=%q), want (Topic Beta, empty)", rStandalone.Topic, warnStandalone)
	}

	// H) HTTP /api/super/reply surfaces both locked topic and warning cleanly.
	rec := env.call(http.MethodPost, "/api/super/reply", map[string]any{
		"re":    uAlpha.ID,
		"topic": "Topic Gamma",
		"text":  "HTTP reply check.",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/super/reply = %d: %s", rec.Code, rec.Body)
	}
	var httpResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &httpResp); err != nil {
		t.Fatal(err)
	}
	if httpResp["topic"] != "Topic Alpha" {
		t.Fatalf("HTTP reply topic = %v, want Topic Alpha", httpResp["topic"])
	}
	if w, _ := httpResp["warning"].(string); !strings.Contains(w, "already belongs to topic") {
		t.Fatalf("HTTP reply warning = %q, want lock warning", w)
	}
}

func TestSpawnOriginLocksExistingExplicitTopicAndPreservesUntaggedAndResume(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	workDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	localBin := filepath.Join(dir, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeExecFile(filepath.Join(localBin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Settings.WorkerKind = "claude"
	st.Settings.WorkerCwd = workDir

	var mu sync.Mutex
	var wsSeq int
	mockDial := func(ctx context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go func() {
			defer c2.Close()
			rd := bufio.NewReader(c2)
			line, err := rd.ReadBytes('\n')
			if err != nil {
				return
			}
			var req struct {
				ID     string `json:"id"`
				Method string `json:"method"`
			}
			if json.Unmarshal(line, &req) != nil {
				return
			}
			var res any
			mu.Lock()
			switch req.Method {
			case "workspace.create":
				wsSeq++
				res = map[string]any{
					"workspace": map[string]any{"workspace_id": fmt.Sprintf("w%d", wsSeq)},
					"root_pane": map[string]any{"pane_id": fmt.Sprintf("w%d:p1", wsSeq)},
				}
			case "workspace.list":
				res = map[string]any{"workspaces": []any{}}
			case "pane.list":
				res = map[string]any{"panes": []any{}}
			case "agent.list":
				res = map[string]any{"agents": []any{}}
			default:
				res = map[string]any{"ok": true}
			}
			mu.Unlock()
			resp, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
			_, _ = c2.Write(append(resp, '\n'))
		}()
		return c1, nil
	}

	herdr := newHerdr(filepath.Join(dir, "mock-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = mockDial
	srv := &Server{herdr: herdr, token: "test-tok", home: dir, web: fstest.MapFS{}, auths: newAuth(db, "test-tok")}
	sp := &Super{s: srv, db: db, dir: dir, bin: "calico", st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	mux := http.NewServeMux()
	srv.superRoutes(mux)

	postJSON := func(path string, body map[string]any) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// Seed: untagged entry, tagged Topic Alpha entry + untagged child + triggers.
	sp.mu.Lock()
	uUntagged := sp.addEntryLocked("user", mainThread, "Untagged task", "", "")
	uAlpha := sp.addEntryLocked("user", mainThread, "Alpha work", "", "")
	uAlpha.Topic = "Topic Alpha"
	uAlphaChild := sp.addEntryReLocked("user", mainThread, "Alpha follow-up", "", "", &Quote{Entry: uAlpha.ID, Who: "你", Text: uAlpha.Text})
	tAlpha := sp.ingestLocked("chat", mainThread, "you", uAlpha.Text, "", "", uAlpha.ID)
	tAlpha.Topic = "Topic Alpha"
	tAlpha.Status = "delivered"
	tTimer := sp.ingestLocked("timer", mainThread, "timer", "Periodic alpha job", "", "", "m9")
	tTimer.Topic = "Topic Alpha"
	tTimer.Status = "delivered"
	sp.mu.Unlock()

	// 1) Untagged --origin accepts new --topic with no warning and backbinds source.
	code, resNew := postJSON("/api/super/spawn", map[string]any{
		"name":   "wk-new",
		"origin": uUntagged.ID,
		"topic":  "Fresh Topic",
		"task":   "Handle untagged task",
	})
	if code != http.StatusAccepted || resNew["topic"] != "Fresh Topic" || resNew["warning"] != nil {
		t.Fatalf("untagged spawn = (%d, %+v)", code, resNew)
	}
	sp.mu.Lock()
	if got := sp.findEntryLocked(uUntagged.ID); got == nil || got.Topic != "Fresh Topic" {
		sp.mu.Unlock()
		t.Fatalf("untagged origin not backbound: %+v", got)
	}
	sp.mu.Unlock()

	// 2) Explicit --origin pointing to Topic Alpha (entry, child entry, chat trigger, timer trigger)
	//    must lock worker & spawn event to Topic Alpha and warn when conflicting --topic is passed.
	for _, tc := range []struct {
		worker string
		origin string
	}{
		{"wk-lock-entry", uAlpha.ID},
		{"wk-lock-child", uAlphaChild.ID},
		{"wk-lock-chat-trig", tAlpha.ID},
		{"wk-lock-timer-trig", tTimer.ID},
	} {
		code, res := postJSON("/api/super/spawn", map[string]any{
			"name":   tc.worker,
			"origin": tc.origin,
			"topic":  "Topic Beta",
			"task":   "Work for " + tc.worker,
		})
		if code != http.StatusAccepted {
			t.Fatalf("%s: status=%d body=%+v", tc.worker, code, res)
		}
		if res["topic"] != "Topic Alpha" {
			t.Fatalf("%s: topic = %v, want Topic Alpha (body=%+v)", tc.worker, res["topic"], res)
		}
		if warn, _ := res["warning"].(string); !strings.Contains(warn, "already belongs to topic") {
			t.Fatalf("%s: warning = %q, want lock warning", tc.worker, warn)
		}
		sp.mu.Lock()
		w := sp.st.Workers[tc.worker]
		var spawnEv *Entry
		for i := len(sp.st.Entries) - 1; i >= 0; i-- {
			e := sp.st.Entries[i]
			if e != nil && e.Role == "event" && e.Tone == "spawn" && e.Ref == tc.worker {
				spawnEv = e
				break
			}
		}
		sp.mu.Unlock()
		if w == nil || w.Topic != "Topic Alpha" {
			t.Fatalf("%s: worker stored topic = %+v, want Topic Alpha", tc.worker, w)
		}
		if spawnEv == nil || spawnEv.Topic != "Topic Alpha" {
			t.Fatalf("%s: spawn event topic = %+v, want Topic Alpha", tc.worker, spawnEv)
		}
	}

	// 3) Spawn without --origin still freely creates a fresh topic.
	code, resFree := postJSON("/api/super/spawn", map[string]any{
		"name":  "wk-free",
		"topic": "Topic Beta",
		"task":  "Independent new topic work",
	})
	if code != http.StatusAccepted || resFree["topic"] != "Topic Beta" || resFree["warning"] != nil {
		t.Fatalf("independent spawn = (%d, %+v)", code, resFree)
	}
}

func TestTopicCLIGuardsOverwriteRequiresForceAndKeepsWebUIUnharmed(t *testing.T) {
	env := newTopicPinTestEnv(t)
	sp := env.sp
	now := time.Now().UTC().Truncate(time.Second)

	sp.st.Entries = []*Entry{
		{ID: "e1", Role: "user", Topic: "Topic Alpha", Thread: mainThread, Text: "Alpha root", At: now.Add(-5 * time.Minute)},
		{ID: "e2", Role: "calico", Topic: "", Thread: mainThread, Text: "Alpha untagged reply", Re: &Quote{Entry: "e1"}, At: now.Add(-4 * time.Minute)},
		{ID: "e3", Role: "user", Topic: "", Thread: mainThread, Text: "Standalone untagged", At: now.Add(-3 * time.Minute)},
		{ID: "e4", Role: "user", Topic: "Topic Gamma", Thread: mainThread, Text: "Gamma root", At: now.Add(-2 * time.Minute)},
		{ID: "e5", Role: "user", Topic: "", Thread: mainThread, Text: "Web unnamed thread", At: now.Add(-time.Minute)},
	}
	sp.st.Workers["wk-alpha"] = &Worker{Name: "wk-alpha", Thread: mainThread, Topic: "Topic Alpha", CreatedAt: now.Add(-5 * time.Minute)}
	sp.st.Workers["wk-alpha-orig"] = &Worker{Name: "wk-alpha-orig", Thread: mainThread, OriginEntry: "e1", CreatedAt: now.Add(-4 * time.Minute)}
	sp.st.Workers["wk-free"] = &Worker{Name: "wk-free", Thread: mainThread, CreatedAt: now.Add(-3 * time.Minute)}
	sp.st.Timers = []*Timer{
		{ID: "m6", Thread: mainThread, Topic: "Topic Alpha", NextRun: now.Add(time.Hour), Enabled: true},
		{ID: "m7", Thread: mainThread, Topic: "", NextRun: now.Add(time.Hour), Enabled: true},
	}
	sp.st.PinnedTopics = []string{"Topic Alpha", "PinOnly"}
	sp.st.Seq = 7
	sp.markDirtyLocked()
	if err := sp.flushErr(); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(env.mux)
	defer server.Close()
	t.Setenv("CALICO_HOME", env.dir)
	for name, value := range map[string]string{"addr": server.URL, "token": "test-tok"} {
		if err := os.WriteFile(filepath.Join(env.dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var out, errOut bytes.Buffer
	run := func(args ...string) error {
		t.Helper()
		out.Reset()
		errOut.Reset()
		return runTopicCLI(args, cliCall, &out, &errOut)
	}

	// 1) CLI `topic set` on completely untagged entry/worker/timer succeeds WITHOUT --force.
	if err := run("set", "Fresh Topic", "--entry", "e3", "--worker", "wk-free", "--timer", "m7"); err != nil {
		t.Fatalf("topic set on untagged items failed: %v", err)
	}
	if loadEntryByID(env.db, "e3").Topic != "Fresh Topic" || sp.st.Workers["wk-free"].Topic != "Fresh Topic" || sp.st.Timers[1].Topic != "Fresh Topic" {
		t.Fatalf("untagged topic set did not persist")
	}

	// 2) CLI `topic set` WITHOUT --force refuses overwriting explicit entry, inherited child entry,
	//    worker (direct or via OriginEntry), timer, and mixed batch (zero partial mutations).
	revBefore := sp.st.ChatRevision
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"explicit-entry", []string{"set", "Topic Beta", "--entry", "e1"}},
		{"inherited-child-entry", []string{"set", "Topic Beta", "--entry", "e2"}},
		{"mixed-batch", []string{"set", "Topic Beta", "--entry", "e5,e1"}},
		{"direct-worker", []string{"set", "Topic Beta", "--worker", "wk-alpha"}},
		{"origin-worker", []string{"set", "Topic Beta", "--worker", "wk-alpha-orig"}},
		{"explicit-timer", []string{"set", "Topic Beta", "--timer", "m6"}},
		{"mv-existing", []string{"mv", "Topic Alpha", "Topic Beta"}},
		{"mv-pin-only", []string{"mv", "PinOnly", "Topic Beta"}},
	} {
		err := run(tc.args...)
		if err == nil {
			t.Fatalf("%s: expected overwrite refusal without --force, succeeded with out=%q", tc.name, out.String())
		}
		if !strings.Contains(err.Error(), "refusing to overwrite existing topic") || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("%s: unexpected error = %v", tc.name, err)
		}
	}
	if sp.st.ChatRevision != revBefore {
		t.Fatalf("refused CLI calls incremented chat revision: %d -> %d", revBefore, sp.st.ChatRevision)
	}
	if loadEntryByID(env.db, "e1").Topic != "Topic Alpha" || loadEntryByID(env.db, "e5").Topic != "" ||
		sp.st.Workers["wk-alpha"].Topic != "Topic Alpha" || sp.st.Timers[0].Topic != "Topic Alpha" ||
		!slices.Contains(sp.st.PinnedTopics, "PinOnly") {
		t.Fatal("refused CLI calls mutated state")
	}

	// 3) CLI `topic set` tagging untagged child e2 with its OWN inherited topic succeeds WITHOUT --force.
	if err := run("set", "Topic Alpha", "--entry", "e2"); err != nil {
		t.Fatalf("topic set matching inherited topic failed: %v", err)
	}
	if loadEntryByID(env.db, "e2").Topic != "Topic Alpha" {
		t.Fatalf("e2 topic = %q, want Topic Alpha", loadEntryByID(env.db, "e2").Topic)
	}

	// 4) CLI `topic set --force` and `topic mv --force` explicitly allow overwriting.
	if err := run("set", "Topic Reassigned", "--entry", "e2", "--force"); err != nil {
		t.Fatalf("topic set --force failed: %v", err)
	}
	if loadEntryByID(env.db, "e2").Topic != "Topic Reassigned" {
		t.Fatalf("e2 topic after --force = %q, want Topic Reassigned", loadEntryByID(env.db, "e2").Topic)
	}
	if err := run("mv", "PinOnly", "PinRenamed", "--force"); err != nil {
		t.Fatalf("topic mv --force pin-only failed: %v", err)
	}
	if !slices.Contains(sp.st.PinnedTopics, "PinRenamed") || slices.Contains(sp.st.PinnedTopics, "PinOnly") {
		t.Fatalf("pins after mv --force = %v", sp.st.PinnedTopics)
	}

	// 5) Web UI HTTP API (/api/super/topics/organize without reject_overwrite) remains 100% unblocked:
	//    rename existing topic, merge existing topic, and name unnamed thread via thread_root.
	renameRec := env.call(http.MethodPost, topicOrganizePath, map[string]any{
		"from":         "Topic Alpha",
		"to":           "Topic Alpha Renamed",
		"reject_merge": true,
	})
	if renameRec.Code != http.StatusOK {
		t.Fatalf("Web UI rename status=%d body=%s", renameRec.Code, renameRec.Body)
	}
	if loadEntryByID(env.db, "e1").Topic != "Topic Alpha Renamed" || sp.st.Workers["wk-alpha"].Topic != "Topic Alpha Renamed" {
		t.Fatal("Web UI rename did not update topic")
	}

	mergeRec := env.call(http.MethodPost, topicOrganizePath, map[string]any{
		"from": "Topic Alpha Renamed",
		"to":   "Topic Gamma",
	})
	if mergeRec.Code != http.StatusOK {
		t.Fatalf("Web UI merge status=%d body=%s", mergeRec.Code, mergeRec.Body)
	}
	if loadEntryByID(env.db, "e1").Topic != "Topic Gamma" {
		t.Fatal("Web UI merge did not update topic")
	}

	nameUnnamedRec := env.call(http.MethodPost, topicOrganizePath, map[string]any{
		"thread_root":  "e5",
		"to":           "Web Named Thread",
		"reject_merge": true,
	})
	if nameUnnamedRec.Code != http.StatusOK {
		t.Fatalf("Web UI unnamed thread naming status=%d body=%s", nameUnnamedRec.Code, nameUnnamedRec.Body)
	}
	if loadEntryByID(env.db, "e5").Topic != "Web Named Thread" {
		t.Fatal("Web UI unnamed thread naming did not persist topic")
	}
}

func TestTopicOrganizeRejectOverwriteCatchesConcurrentBackbindOnStaleReplan(t *testing.T) {
	t.Parallel()
	env := newTopicPinTestEnv(t)
	sp := env.sp
	cold := &Entry{ID: "e1", Role: "user", Thread: mainThread, Text: "Untagged cold entry", At: time.Now()}
	if err := upsertEntryData(env.db, cold); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := sp.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	sp.searchSyncMu.Lock()
	unlockSearch := sync.OnceFunc(sp.searchSyncMu.Unlock)
	defer unlockSearch()

	started := sp.db.Stats().WaitCount
	type outcome struct {
		result topicOrganizeResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := sp.organizeTopics(ctx, topicOrganizeRequest{
			To:              "Topic Beta",
			Entries:         []string{cold.ID},
			RejectOverwrite: true,
		})
		done <- outcome{result, err}
	}()
	for sp.db.Stats().WaitCount == started {
		select {
		case <-ctx.Done():
			t.Fatal("organizer did not start the history scan")
		case <-time.After(time.Millisecond):
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := sp.db.ExecContext(ctx, "SELECT 1"); err != nil {
		t.Fatal(err)
	}
	// Concurrent reply backbinds cold entry to Topic Alpha AFTER the initial scan saw it untagged.
	sp.mu.Lock()
	bound := sp.bindEntryTopicLocked(cold.ID, "Topic Alpha")
	sp.mu.Unlock()
	if !bound {
		t.Fatal("cold entry was not bound")
	}
	unlockSearch()

	select {
	case got := <-done:
		if got.err == nil || !strings.Contains(got.err.Error(), "refusing to overwrite existing topic") {
			t.Fatalf("stale replan did not reject concurrent overwrite: res=%+v err=%v", got.result, got.err)
		}
		if !got.result.DryRun || got.result.OverwriteCount != 1 {
			t.Fatalf("unexpected conflict result = %+v", got.result)
		}
	case <-ctx.Done():
		t.Fatal("organizer did not finish")
	}
	if got := loadEntryByID(sp.db, cold.ID); got == nil || got.Topic != "Topic Alpha" {
		t.Fatalf("concurrently bound topic was overwritten: %+v", got)
	}
}

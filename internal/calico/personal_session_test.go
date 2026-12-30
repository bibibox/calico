package calico

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// The new-session page, commands, the duty pass, and resume-send should
// all recognize one session, without ever manufacturing a terminal.
func TestPersonalCodexRoundTrip(t *testing.T) {
	h, f := sessionCommandHub(t)
	fakeAgentBins(t, "codex")
	s := h.srv
	thread := actionsTestSession
	calls := fakeNativeCodex(t, s, thread)
	resp, raw := h.doOwner(http.MethodPost, projectLaunchAPI, withLaunch(projectLaunchBody("", "codex", "原生会话", "", h.dir), "model", "gpt-x", "effort", "high", "prompt", "第一条", "early", true))
	var reply map[string]any
	if resp.StatusCode != 200 || json.Unmarshal(raw, &reply) != nil || reply["pane_id"] != nil || reply["backend"] != "codex" || reply["sent"] != true || reply["session"] != thread {
		t.Fatalf("launch %d %s, daemon %v", resp.StatusCode, raw, calls())
	}
	sid := reply["sid"].(string)
	id, binding := personalID(sid), reply["binding"].(string)
	if reply["id"] != id || binding == "" {
		t.Fatal(reply)
	}
	if launches, err := loadProjectLaunches(s.sup.db); err != nil || len(launches) != 1 || launches[0].sid != sid || launches[0].session != thread {
		t.Fatalf("project launch %+v %v", launches, err)
	}
	target := map[string]any{"id": id, "machine": "", "sid": sid, "binding": binding}
	status, r := postSessionCommand(h, "model", target, map[string]any{"model": "gpt-y", "permission": "auto"})
	if status != 200 {
		t.Fatalf("change model %d %v", status, r)
	}
	copyServer := &Server{sup: s.sup}
	if run := copyServer.personalByID(id); run == nil || run.Model != "gpt-y" || run.Effort != "high" || run.Permission != "auto" || run.Binding != binding {
		t.Fatalf("after restart %+v", run)
	}
	writeCodexRolloutWithPrompt(t, os.Getenv("CODEX_HOME"), thread, h.dir, time.Now(), time.Now(), "第一条", nil)
	if tr := s.personalTranscript(*s.personalByID(id)); tr == nil || codexSessionID(tr.path) != thread {
		t.Fatalf("transcript %+v", tr)
	}
	if src, err := s.forkSource(t.Context(), id); err != nil || src.session != thread {
		t.Fatalf("fork source %+v %v", src, err)
	}
	if ext := s.withoutPersonal([]*External{{Kind: "codex", Session: thread, Live: true}, {Kind: "claude", Session: thread}}); len(ext) != 1 || ext[0].Kind != "claude" {
		t.Fatalf("external discovery %+v", ext)
	}
	status, r = postSessionCommand(h, "keys", target, map[string]any{"keys": []string{"ctrl+c"}})
	if status != 409 {
		t.Fatalf("keys %d %v", status, r)
	}
	op := opID(378)
	n := len(calls())
	for range 2 {
		status, r = postOp(h, op, "prompt", target, map[string]any{"text": "第二条"})
		if status != 200 {
			t.Fatalf("delivery %d %v", status, r)
		}
	}
	count := 0
	for _, call := range calls()[n:] {
		if call == "turn/start" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("replayed turn %v", calls())
	}
	s.nativeCodexChanged(thread, workerStatusWorking)
	if status, r = postSessionCommand(h, "close", target, map[string]any{}); status != 409 {
		t.Fatalf("closed busy %d %v", status, r)
	}
	s.nativeCodexChanged(thread, workerStatusIdle)
	now := time.Now()
	st := s.stateFromSnapshotWithWorkers(t.Context(), herdrSnapshot{at: now}, true, workerStateSnap{}, now)
	if len(st.Agents) != 1 {
		t.Fatalf("state %+v", st)
	}
	a := st.Agents[0]
	if a.ID != id || a.PaneID != "" || a.WorkspaceID != "" || a.Actions.Terminal || !a.Actions.Interrupt || a.Actions.Model != modelLive || a.Actions.Send != sendPrompt || a.Binding != binding || a.SentAt == nil {
		t.Fatalf("view %+v actions %+v", a, a.Actions)
	}
	s.advanceLifecycle(&st, nil, now.Add(-48*time.Hour))
	prev := st
	st = s.stateFromSnapshotWithWorkers(t.Context(), herdrSnapshot{at: now, wsErr: errors.New("Herdr unavailable")}, true, workerStateSnap{}, now)
	if st.OK || len(st.Agents) != 1 || st.Agents[0].ID != id {
		t.Fatalf("native state during outage %+v", st)
	}
	s.advanceLifecycle(&st, &prev, now)
	if st.Agents[0].Duty != "off" {
		t.Fatalf("clock %+v", st.Agents[0])
	}
	s.observeEndings(t.Context(), st, map[string]*endingSeen{}, map[string]time.Time{})
	ended := s.endedViews(s.endedSessions())
	if s.personalByID(id) != nil || len(ended) != 1 || ended[0].Reason != "off_duty" || ended[0].SID != sid || !slices.Contains(calls(), "thread/unsubscribe") {
		t.Fatalf("release: run %+v, history %+v, calls %v", s.personalByID(id), ended, calls())
	}
	n = len(calls())
	h.doOwner(http.MethodGet, "/api/history", nil)
	if slices.Contains(calls()[n:], "thread/resume") {
		t.Fatal("history woke Codex")
	}
	old := map[string]any{"id": ended[0].ID, "sid": sid, "machine": "", "kind": "codex", "session": thread}
	f.set(func(f *sessionHerdr) { f.down = true })
	// The pane could still be there before the first list after a restart.
	if _, err := s.sup.db.Exec(`INSERT INTO session_bindings(pane,sid,binding,at,made) VALUES ('w1:p1',?,'old',0,0)`, sid); err != nil {
		t.Fatal(err)
	}
	if status, r = postSessionCommand(h, "resume-send", old, map[string]any{"prompt": "继续"}); status != 502 || slices.Contains(calls()[n:], "thread/resume") {
		t.Fatalf("restored over a binding %d %v", status, r)
	}
	if _, err := s.sup.db.Exec("DELETE FROM session_bindings WHERE pane='w1:p1'"); err != nil {
		t.Fatal(err)
	}
	status, r = postSessionCommand(h, "resume-send", old, map[string]any{"prompt": "继续"})
	if status != 200 || r["id"] != id || r["sent"] != true || r["binding"] == binding || !slices.Contains(calls()[n:], "thread/resume") {
		t.Fatalf("resume %d %v calls %v", status, r, calls())
	}
	if status, rejected := postSessionCommand(h, "prompt", target, map[string]any{"text": "过期"}); status != 409 || rejected["code"] != "target_changed" {
		t.Fatalf("stale binding %d %v", status, rejected)
	}
	if resp, b := h.doOwner("POST", "/api/panes/"+id+"/close?binding="+r["binding"].(string), map[string]any{"archive": true}); resp.StatusCode != 200 || s.personalByID(id) != nil {
		t.Fatalf("peer close %d %s", resp.StatusCode, b)
	}
	if _, archived := s.archivedNow()[newSessionKey("codex", thread, "")]; !archived {
		t.Fatal("close did not archive")
	}
	if len(f.started()) != 0 || len(f.prompted()) != 0 {
		t.Fatalf("used Herdr %v %v", f.started(), f.prompted())
	}
}

// The peer's public routes need the same generation check. Opening a side
// chat while the parent runs must never send its question to the parent.
func TestPersonalCodexSideAndPeer(t *testing.T) {
	h, f := sessionCommandHub(t)
	fakeAgentBins(t, "codex")
	s := h.srv
	s.native.ctx = t.Context()
	s.isolated = true
	const parent = actionsTestSession
	const fork = "0193f0a2-1111-7222-8333-555555555555"
	var sent []string
	var changed map[string]any
	_, _, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/start":
			return map[string]any{"model": "gpt-y", "reasoningEffort": "high", "sandbox": map[string]any{"type": "workspaceWrite"}, "approvalPolicy": "on-request", "thread": map[string]any{"id": parent, "status": map[string]any{"type": "idle"}}}
		case "thread/settings/update":
			if p["threadId"] == parent {
				changed = p
			}
		case "thread/backgroundTerminals/list":
			return map[string]any{"data": []any{map[string]any{"id": "bg"}}}
		case "thread/fork":
			return map[string]any{"thread": map[string]any{"id": fork, "forkedFromId": parent}}
		case "thread/resume", "thread/read":
			return map[string]any{"thread": map[string]any{"id": p["threadId"], "status": map[string]any{"type": "idle"}}}
		case "turn/start":
			sent = append(sent, p["threadId"].(string))
			return map[string]any{"turn": map[string]any{"id": "turn"}}
		}
		return map[string]any{}
	})
	for _, thread := range []string{parent, fork} {
		writeCodexRolloutWithPrompt(t, os.Getenv("CODEX_HOME"), thread, h.dir, time.Now(), time.Now(), "", nil)
	}
	code, opened := postSessionCommand(h, "launch", map[string]any{"machine": ""}, map[string]any{"kind": "codex", "cwd": h.dir})
	if code != 200 || opened["session"] != parent {
		t.Fatalf("open %d %v", code, opened)
	}
	run := s.personalByID(opened["id"].(string))
	if run.Permission != "" || s.personalPermission(*run) != "auto" || run.options().Permission != "" || run.Model != "gpt-y" || run.Effort != "high" || s.personalTitle(*run) != "新对话" {
		t.Fatalf("defaults %+v", run)
	}
	peer := "/api/agents/" + personalID(run.SID) + "/prompt?binding="
	if resp, b := h.doOwner("POST", peer+"expired", map[string]any{"text": "过期"}); resp.StatusCode != 409 {
		t.Fatalf("peer stale %d %s", resp.StatusCode, b)
	}
	if resp, b := h.doOwner("POST", peer+run.Binding, map[string]any{"text": "首问"}); resp.StatusCode != 200 {
		t.Fatalf("peer %d %s", resp.StatusCode, b)
	}
	target := map[string]any{"id": personalID(run.SID), "binding": run.Binding, "sid": run.SID, "machine": ""}
	if status, v := postSessionCommand(h, "model", target, map[string]any{"model": "gpt-z"}); status != 200 {
		t.Fatalf("model %d %v", status, v)
	}
	mu.Lock()
	update := changed
	mu.Unlock()
	if len(update) != 2 || update["model"] != "gpt-z" || update["threadId"] != parent {
		t.Fatalf("model-only change rewrote other settings: %v", update)
	}
	if status, v := postSessionCommand(h, "close", target, map[string]any{}); status != 409 || v["code"] != "background_running" || s.personalByID(personalID(run.SID)) == nil || len(s.endedSessions()) != 0 {
		t.Fatalf("closed session with background work %d %v", status, v)
	}
	s.nativeCodexChanged(parent, workerStatusWorking)
	code, branch := postSessionCommand(h, "side", target, map[string]any{"text": "侧聊的问题"})
	if code != 200 || branch["session"] != fork || branch["sent"] != true || branch["sid"] == run.SID {
		t.Fatalf("side %d %v", code, branch)
	}
	mu.Lock()
	got := slices.Clone(sent)
	mu.Unlock()
	if !slices.Equal(got, []string{parent, fork}) || len(f.started()) > 0 {
		t.Fatalf("sent %v, panes %v", got, f.started())
	}
	views := s.personalViews(time.Now())
	if len(views) != 2 || views[0].Topic != "首问" || views[0].Status != workerStatusWorking || !views[1].sideChat() || views[1].Perm != sideCodexPermission || views[1].Actions.Permissions != nil {
		t.Fatalf("views %+v", views)
	}
}

// A Hub restart can make the first resume race the first state snapshot.
// The live Herdr agent still has the only right to write this conversation.
func TestPersonalCodexRespectsLivePane(t *testing.T) {
	isolateHistory(t)
	resetTitlesForTest(t)
	h := newTestAPIHub(t, "hub")
	fakeAgentBins(t, "codex")
	calls := fakeNativeCodex(t, h.srv, actionsTestSession)
	startFakeHerdrSocket(t, filepath.Join(h.dir, "herdr.sock"), func(method string, p map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "pane.list":
			return map[string]any{"panes": []any{map[string]any{"pane_id": "w1:p1", "agent": "codex"}}}, nil, false
		case "agent.list":
			return map[string]any{"agents": []any{map[string]any{"pane_id": "w1:p1", "agent": "codex", "agent_session": map[string]string{"kind": "id", "value": actionsTestSession}}}}, nil, false
		}
		return map[string]any{}, nil, false
	})
	e := &Ended{Kind: "codex", CalicoBorn: true, Session: actionsTestSession, Reason: "off_duty", Ended: time.Now(), Cwd: h.dir}
	h.srv.remember(e)
	view := h.srv.endedViews([]*Ended{e})[0]
	code, v := postSessionCommand(h, "resume-send", map[string]any{"machine": "", "sid": view.SID, "id": view.ID, "session": view.Session, "kind": "codex"}, map[string]any{"prompt": "继续"})
	if code != 409 || v["code"] != "session_live" || v["pane_id"] != "w1:p1" || slices.Contains(calls(), "thread/resume") {
		t.Fatalf("old pane displaced %d %v %v", code, v, calls())
	}
}

func TestPersonalCodexExternalOwnership(t *testing.T) {
	h, _ := sessionCommandHub(t)
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	s := h.srv
	s.native.ctx = t.Context()
	s.isolated = true
	const own = actionsTestSession
	const ext = "0193f0a2-1111-7222-8333-555555555555"
	now := time.Now()
	writeRollout(t, root, ext, h.dir, now, now, "")
	writeRollout(t, root, own, h.dir, now, now.Add(time.Second), "")
	id, err := s.reserveLaunch(newSessionKey("codex", own, ""), "own")
	if err != nil {
		t.Fatal(err)
	}
	defer id.settle()
	p := personalRun{Kind: "codex", Session: own, Cwd: h.dir}
	if err := s.registerPersonal(id, &p); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		terminal := &External{Cwd: h.dir, Kind: "codex", Started: now.Add(-time.Minute)}
		s.locateExternalCodex([]*External{terminal}, nil)
		if terminal.Session != ext || !terminal.guessed {
			t.Fatalf("wrong thread guessed for unrelated terminal %+v", terminal)
		}
	}
	check()
	if err := s.updatePersonal(p, nil); err != nil {
		t.Fatal(err)
	}
	s.remember(&Ended{Kind: "codex", Session: own, CalicoBorn: true, Ended: now})
	check()
	terminal := &External{Kind: "codex", Cwd: h.dir, Live: true}
	if !s.locateResumedCodex(terminal, &proc{args: []string{"codex", "resume", own}}) || terminal.Session != own || terminal.guessed {
		t.Fatalf("missed a real external resume %+v", terminal)
	}
	guessed := &External{Kind: "codex", Session: own, Live: true, guessed: true}
	prev := externalCache.snapshot.Swap(&externalSnapshot{at: time.Now(), list: []*External{guessed}})
	defer externalCache.snapshot.Store(prev)
	if s.externalCodexWriter(t.Context(), own) {
		t.Fatal("directory guess blocked resume")
	}
	release := holdCodexLock(t, own)
	defer release()
	a := agentRun{id: id, canon: "codex", born: true, cwd: h.dir, fork: &Ended{Kind: "codex", Session: own, Draft: "fork draft"}}
	var status int
	var result map[string]any
	if !s.startPersonal(t.Context(), a, own, func(code int, v map[string]any) { status, result = code, v }, nil) || status != 409 || result["code"] != "fork_unwritable" {
		t.Fatalf("unprotected external writer %d %v", status, result)
	}
	if entries := s.endedSessions(); len(entries) != 1 || entries[0].ID != result["history_id"] || entries[0].Draft != "fork draft" {
		t.Fatalf("lost rejected fork %+v", entries)
	}
}

func TestPersonalCodexResumeAfterCrash(t *testing.T) {
	h, _ := sessionCommandHub(t)
	fakeAgentBins(t, "codex")
	s := h.srv
	s.native.ctx, s.isolated = t.Context(), true
	const thread = actionsTestSession
	_, calls, _ := fakeCodexDaemon(t, func(method string, _ map[string]any) any {
		switch method {
		case "thread/resume":
			return map[string]any{"thread": map[string]any{"id": thread, "status": map[string]any{"type": "idle"}}}
		case "thread/loaded/list":
			return map[string]any{"data": []string{}}
		}
		return map[string]any{}
	})
	now := time.Now()
	path := writeRollout(t, s.codexHome(), thread, h.dir, now, now, codexTurnLine("task_started", "t1"))
	live, _, _, _ := codexTurn(path, time.Minute)
	if !live {
		t.Fatal("unfinished rollout must look active")
	}
	s.remember(&Ended{Kind: "codex", Session: thread, CalicoBorn: true, LaunchBackend: "codex", Cwd: h.dir, Ended: now})
	e := s.endedViews(s.endedSessions())[0]
	row := &External{ID: "cx-" + thread, Kind: "codex", Session: thread, desktop: true, Live: live, path: path}
	prev := externalCache.snapshot.Swap(&externalSnapshot{at: now, list: []*External{row}})
	defer externalCache.snapshot.Store(prev)
	if !s.externalCodexWriter(t.Context(), thread) {
		t.Fatal("old Codex without writer locks must respect a running desktop turn")
	}
	release := holdCodexLock(t, thread)
	if !s.externalCodexWriter(t.Context(), thread) || len(s.filterCalicoOwnedExternal(s.externalSessions())) != 1 {
		release()
		t.Fatal("ignored a real desktop writer")
	}
	release()
	if ext := s.filterCalicoOwnedExternal(s.externalSessions()); len(ext) != 0 {
		t.Fatalf("crashed rollout duplicated as external %+v", ext)
	}
	target := map[string]any{"machine": "", "sid": e.SID, "id": e.ID, "session": thread, "kind": "codex"}
	if code, v := postSessionCommand(h, "resume", target, map[string]any{}); code != 200 || v["session"] != thread || !slices.Contains(calls(), "thread/resume") {
		t.Fatalf("resume after crash %d %v, daemon %v", code, v, calls())
	}
}

func TestPersonalCodexResumeDoesNotApplyInferredPermission(t *testing.T) {
	h, _ := sessionCommandHub(t)
	fakeAgentBins(t, "codex")
	s := h.srv
	s.native.ctx = t.Context()
	s.isolated = true
	const thread = actionsTestSession
	var wrote bool
	_, _, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/settings/update", "thread/resume":
			if p["approvalPolicy"] != nil || p["sandbox"] != nil || p["sandboxPolicy"] != nil {
				wrote = true
			}
			return map[string]any{"thread": map[string]any{"id": thread, "status": map[string]any{"type": "idle"}}}
		case "turn/start":
			return map[string]any{"turn": map[string]any{"id": "run"}}
		}
		return map[string]any{}
	})
	p := personalRun{Kind: "codex", Session: thread, Cwd: h.dir, DisplayPermission: "auto", Status: workerStatusIdle, Created: time.Now()}
	id, err := s.reserveLaunch(newSessionKey("codex", thread, ""), "own")
	if err != nil {
		t.Fatal(err)
	}
	defer id.settle()
	if err = s.registerPersonal(id, &p); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-time.Hour)
	s.seen.mu.Lock()
	s.seen.ensureMapsLocked()
	s.seen.setDutyLocked(personalID(p.SID), paneDuty{Active: at, Since: at, Off: true})
	s.seen.mu.Unlock()
	if err = s.closePersonal(t.Context(), p, &at, false); err != nil {
		t.Fatal(err)
	}
	e := s.endedViews(s.endedSessions())[0]
	if !e.PermissionInferred || e.Perm == nil || *e.Perm != "auto" {
		t.Fatalf("lost displayed default %+v", e)
	}
	code, v := postSessionCommand(h, "resume-send", map[string]any{"machine": "", "sid": e.SID, "id": e.ID, "session": e.Session, "kind": "codex"}, map[string]any{"prompt": "继续", "model": "gpt-x"})
	mu.Lock()
	defer mu.Unlock()
	if code != 200 || v["sent"] != true || wrote {
		t.Fatalf("inferred mode written=%v resume %d %v", wrote, code, v)
	}
}

package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func fakeNativeCodex(t *testing.T, s *Server, thread string, after ...map[string]any) func() []string {
	t.Helper()
	s.native.ctx = t.Context()
	s.isolated = true
	_, calls, _ := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/loaded/list":
			return map[string]any{"data": []string{thread}}
		case "thread/resume", "thread/start", "thread/read":
			reply := map[string]any{"thread": map[string]any{"id": thread, "status": map[string]any{"type": "idle"}}}
			if len(after) > 0 && method != "thread/read" {
				reply["thread"].(map[string]any)["status"] = map[string]any{"type": "active"}
				return codexReplayed{result: reply, after: after}
			}
			return reply
		case "turn/start":
			return map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress"}}
		case "thread/turns/list":
			return map[string]any{"data": []any{map[string]any{"id": "turn-1", "status": "inProgress"}}}
		case "thread/backgroundTerminals/list":
			return map[string]any{"data": []any{}}
		case "thread/unsubscribe":
			return map[string]any{"status": "unsubscribed"}
		}
		return map[string]any{}
	})
	return calls
}

func nativeTestRun(t *testing.T, rig *bindingRig, status string) string {
	t.Helper()
	p := personalRun{Kind: "codex", Session: codexTestThread, Status: status}
	err := rig.s.registerPersonal(&launchSID{sid: rig.reserve("codex", "")}, &p)
	if err != nil {
		t.Fatal(err)
	}
	return personalID(p.SID)
}

func nativeWait(t *testing.T, f func() bool) {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for !f() {
		if time.Now().After(until) {
			t.Fatal("no Codex event")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestNativeCodexReclaimsApprovalAndQuestion(t *testing.T) {
	rig := newBindingRig(t)
	id := nativeTestRun(t, rig, workerStatusWorking)
	rig.restart()
	s := rig.s
	run := map[string]any{"id": 81, "method": "item/commandExecution/requestApproval", "params": map[string]any{"threadId": codexTestThread, "itemId": "sh", "command": "pwd"}}
	question := map[string]any{"id": 82, "method": codexAskMethod, "params": map[string]any{"threadId": codexTestThread, "itemId": "q", "questions": []any{map[string]any{"id": "p", "question": "Which one?"}}}}
	calls := fakeNativeCodex(t, s, codexTestThread, run, question)
	s.reclaimNativeCodex(t.Context())
	nativeWait(t, func() bool { return s.agentAskOf(id) != nil && len(s.nativeCodexQuestions(id)) == 1 })
	if p := s.personalByID(id); p == nil || p.Status != workerStatusBlocked {
		t.Fatalf("reclaimed run: %+v", p)
	}
	a, err := s.dialogNow(t.Context(), id, "codex")
	if err != nil || a == nil || a.Call.Detail != "pwd" {
		t.Fatalf("approval: %+v %v", a, err)
	}
	if _, err := s.answerDialog(t.Context(), id, a.Interaction.ID, "", askPick{key: "esc"}, nil); err != nil {
		t.Fatal(err)
	}
	q := s.nativeCodexQuestions(id)[0]
	body := fmt.Sprintf(`{"call":%q,"interaction":%q,"answers":[{"index":0,"answer":"first"}]}`, q.Call, q.Interaction.ID)
	req := httptest.NewRequest("POST", "/", bytes.NewBufferString(body))
	req.SetPathValue("id", id)
	w := httptest.NewRecorder()
	s.answerCodexQuestions(w, req)
	if w.Code != 200 {
		t.Fatalf("answer: %d %s", w.Code, w.Body)
	}
	nativeWait(t, func() bool {
		return slices.Equal(calls(), []string{"initialize", "thread/loaded/list", "thread/resume", "", ""})
	})
	if s.agentAskOf(id) != nil || len(s.nativeCodexQuestions(id)) != 0 {
		t.Fatal("answered requests still open")
	}
	// No real prompt or terminal is involved, even after reconnecting.
	old := s.native.current(codexTestThread)
	old.over()
	nativeWait(t, func() bool { return s.native.current(codexTestThread) != old && s.agentAskOf(id) != nil })
	if _, err := s.answerDialog(t.Context(), id, a.Interaction.ID, "", askPick{key: "esc"}, nil); err == nil {
		t.Fatal("accepted stale approval after reconnect")
	}
}

func TestNativeCodexDriverAndLifecycle(t *testing.T) {
	rig := newBindingRig(t)
	s := rig.s
	ctx := t.Context()
	calls := fakeNativeCodex(t, s, codexTestThread)
	thread, err := s.openNativeCodex(ctx, "", nativeCodexOptions{Name: "empty thread"})
	if err != nil || thread != codexTestThread {
		t.Fatalf("open: %q %v", thread, err)
	}
	id := nativeTestRun(t, rig, workerStatusIdle)
	s.activateNativeCodex(thread)
	d := s.driverFor(ctx, id, "/test")
	if _, err := d.SendNow(ctx); !errors.Is(err, errNoneQueued) {
		t.Fatalf("empty queue: %v", err)
	}
	for _, text := range []string{"/new", " !git status", sideChatRules + "!uname -a"} {
		if err := d.Send(ctx, text); err == nil {
			t.Fatalf("sent terminal command %q to the model", text)
		}
	}
	if err := d.Send(ctx, "/compact"); err != nil {
		t.Fatal(err)
	}
	messages := []string{"/tmp/path", "![图](/tmp/image.png) 请看"}
	for _, text := range messages {
		if err := d.Send(ctx, text); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.setNativeCodex(ctx, thread, nativeCodexOptions{Model: "gpt", Effort: "high", Permission: "auto"}); err != nil {
		t.Fatal(err)
	}
	left, err := d.Stop(ctx, true)
	if err != nil || !slices.Equal(left, messages) {
		t.Fatalf("stop: %v %v", left, err)
	}
	if err := s.releaseNativeCodex(ctx, thread); err != nil {
		t.Fatal(err)
	}
	want := []string{"initialize", "config/read", "thread/start", "thread/name/set", "thread/compact/start", "turn/start", "turn/start", "config/read", "thread/settings/update", "thread/turns/list", "turn/interrupt", "initialize", "thread/turns/list", "thread/read", "thread/backgroundTerminals/list", "thread/unsubscribe"}
	if !slices.Equal(calls(), want) {
		t.Fatalf("daemon calls: %q", calls())
	}
}

func TestNativeCodexAmbiguousStartCannotFallBack(t *testing.T) {
	s := &Server{isolated: true}
	t.Setenv("CODEX_HOME", t.TempDir())
	s.native.ctx = t.Context()
	if _, err := s.openNativeCodex(t.Context(), "", nativeCodexOptions{}); !errors.Is(err, errNativeUnavailable) {
		t.Fatalf("preflight: %v", err)
	}
	gone, stop := context.WithCancel(t.Context())
	stop()
	if _, err := s.openNativeCodex(gone, "", nativeCodexOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("retried a canceled launch: %v", err)
	}
	_, _, _ = fakeCodexDaemon(t, func(method string, p map[string]any) any {
		if method == "thread/start" {
			config, _ := p["config"].(map[string]any)
			if p["approvalPolicy"] != "on-request" || p["sandbox"] != "workspace-write" || p["approvalsReviewer"] != "auto_review" || p["model"] != "gpt" || config["model_reasoning_effort"] != "high" || config["tools.update_plan.enabled"] != true {
				t.Errorf("thread settings: %+v", p)
			}
			return map[string]any{}
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := s.openNativeCodex(ctx, "", nativeCodexOptions{Model: "gpt", Effort: "high", Permission: "auto-review"}); err == nil || errors.Is(err, errNativeUnavailable) {
		t.Fatalf("ambiguous reply: %v", err)
	}
}

// A turn can finish while the Hub is down. Catch up its outcome but never
// restart a turn, drop an unread completion, or release a background job.
func TestNativeCodexFinishedWhileDisconnected(t *testing.T) {
	for _, tc := range []struct {
		status string
		loaded bool
	}{{"completed", true}, {"failed", true}, {"completed", false}, {"inProgress", false}} {
		t.Run(fmt.Sprint(tc.status, tc.loaded), func(t *testing.T) {
			rig := newBindingRig(t)
			id := nativeTestRun(t, rig, workerStatusWorking)
			s := rig.s
			s.native.ctx = t.Context()
			s.isolated = true
			_, calls, _ := fakeCodexDaemon(t, func(method string, p map[string]any) any {
				switch method {
				case "thread/loaded/list":
					if !tc.loaded {
						return map[string]any{"data": []string{}}
					}
					return map[string]any{"data": []string{codexTestThread}}
				case "thread/read", "thread/resume":
					return map[string]any{"thread": map[string]any{"id": codexTestThread, "status": map[string]any{"type": "idle"}}}
				case "thread/turns/list":
					return map[string]any{"data": []any{map[string]any{"id": "turn", "status": tc.status}}}
				case "thread/backgroundTerminals/list":
					return map[string]any{"data": []any{map[string]any{"processId": "p"}}}
				}
				return map[string]any{}
			})
			s.reclaimNativeCodex(t.Context())
			want := workerStatusDone
			if tc.status != "completed" {
				want = workerStatusError
			}
			nativeWait(t, func() bool {
				return s.personalByID(id).Status == want && s.nativeCodexBackground(codexTestThread) == tc.loaded
			})
			if !tc.loaded {
				if !slices.Equal(calls(), []string{"initialize", "thread/loaded/list", "thread/turns/list"}) {
					t.Fatalf("reloaded dormant thread %q", calls())
				}
				return
			}
			if err := s.releaseNativeCodex(t.Context(), codexTestThread); !errors.Is(err, errNativeBackgroundRunning) || slices.Contains(calls(), "thread/unsubscribe") || slices.Contains(calls(), "turn/start") {
				t.Fatalf("release with background job: %v %q", err, calls())
			}
		})
	}
}

func TestNativeCodexRejectsActiveWriter(t *testing.T) {
	s := &Server{}
	calls := fakeNativeCodex(t, s, codexTestThread, map[string]any{"method": "turn/started"})
	_, err := s.openNativeCodex(t.Context(), codexTestThread, nativeCodexOptions{Permission: "auto"})
	if err == nil || errors.Is(err, errNativeUnavailable) || s.native.current(codexTestThread) != nil || !slices.Equal(calls(), []string{"initialize", "config/read", "thread/resume"}) {
		t.Fatalf("active writer: %v %q", err, calls())
	}
}

func TestNativeCodexStaleSocketClose(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "stale")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("CODEX_HOME", dir)
	socketDir := filepath.Join(dir, "app-server-control")
	if err := os.Mkdir(socketDir, 0700); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: filepath.Join(socketDir, "app-server-control.sock")})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	l.Close()
	s := &Server{isolated: true}
	s.native.ctx = t.Context()
	if s.codexDaemonSock() == "" {
		t.Fatal("missing stale socket")
	}
	if err := s.releaseNativeCodex(t.Context(), codexTestThread); err != nil {
		t.Fatal(err)
	}
}

func TestNativeCodexMCPAndUnknownRequest(t *testing.T) {
	rig := newBindingRig(t)
	id := nativeTestRun(t, rig, workerStatusWorking)
	s := rig.s
	other := map[string]any{"id": 71, "method": "other/unsupported", "params": map[string]any{"threadId": "elsewhere"}}
	unknown := map[string]any{"id": 72, "method": "unknown/method", "params": map[string]any{"threadId": codexTestThread}}
	form := map[string]any{"threadId": codexTestThread, "mode": "form", "serverName": "qa", "_meta": map[string]any{"tool_name": "confirm_qa", "tool_params": map[string]string{"name": "test"}}, "message": "Run action?", "requestedSchema": map[string]any{"type": "object", "properties": map[string]any{}}}
	mcp := map[string]any{"id": 73, "method": codexMCPRequest, "params": form}
	calls := fakeNativeCodex(t, s, codexTestThread, other, unknown, mcp)
	s.reclaimNativeCodex(t.Context())
	nativeWait(t, func() bool { return s.agentAskOf(id) != nil })
	a := s.agentAskOf(id)
	if len(a.choices) != 2 || a.choices[0].Act != askAllow || a.choices[1].Act != askRefuse || a.call.What != "MCP · qa · confirm_qa" || a.call.Detail != "Run action?\n"+`{"name":"test"}` {
		t.Fatalf("MCP approval %+v", a)
	}
	for i, want := range []string{`{"action":"accept","content":{}}`, `{"action":"decline"}`} {
		if got := string(jsonNoEscape(a.choices[i].reply)); got != want {
			t.Fatalf("%s != %s", got, want)
		}
	}
	card, err := s.dialogNow(t.Context(), id, "codex")
	if err != nil || card == nil {
		t.Fatalf("MCP dialog %v %v", card, err)
	}
	if _, err := s.answerDialog(t.Context(), id, card.Interaction.ID, "", askPick{named: "1"}, nil); err != nil {
		t.Fatal(err)
	}
	nativeWait(t, func() bool {
		return slices.Equal(calls(), []string{"initialize", "thread/loaded/list", "thread/resume", "", ""})
	})
	raw := json.RawMessage(`{"mode":"form","serverName":"qa","message":"?", "requestedSchema":{"type":"object","properties":{"name":{"type":"string"}}}}`)
	var unsupported agentAsk
	unsupported.elicitation(raw)
	if len(unsupported.choices) != 1 || unsupported.choices[0].Act != askRefuse {
		t.Fatal("unsupported form offered approval")
	}
}

func TestNativeCodexReconcileTakenOnRejoin(t *testing.T) {
	rig := newBindingRig(t)
	id := nativeTestRun(t, rig, workerStatusWorking)
	s := rig.s
	s.native.ctx = t.Context()
	s.isolated = true
	taken := s.threads.sending(codexTestThread, "taken")
	waiting := s.threads.sending(codexTestThread, "still waiting")
	s.threads.into(codexTestThread, s.threads.sending(codexTestThread, "its turn is over since"), "turn-1")
	_, _, _ = fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/loaded/list":
			return map[string]any{"data": []string{codexTestThread}}
		case "thread/resume":
			return map[string]any{
				"thread":                  map[string]any{"id": codexTestThread, "status": map[string]any{"type": "active"}},
				"activePermissionProfile": map[string]any{"id": "project", "extends": ":workspace"},
				"approvalPolicy":          "on-request", "sandbox": map[string]any{"type": "workspaceWrite"},
			}
		case "thread/turns/list":
			return map[string]any{"data": []any{map[string]any{"items": []any{map[string]any{"clientId": taken.id}}}}}
		}
		return map[string]any{}
	})
	s.rejoinCodex(t.Context(), codexTestThread)
	if mode := s.nativeCodexDefaults(codexTestThread).Permission; mode != codexCustom {
		t.Fatalf("lost custom permission profile: %s", mode)
	}
	if left := s.threads.waiting(codexTestThread); !slices.Equal(left, []codexSent{waiting}) || s.personalByID(id).Status != workerStatusWorking {
		t.Fatalf("left %+v", left)
	}
}

func TestNativeCodexResumeStatus(t *testing.T) {
	for _, status := range []string{workerStatusIdle, workerStatusDone} {
		rig := newBindingRig(t)
		id := nativeTestRun(t, rig, status)
		r := &nativeCodexRun{status: status, resumed: true}
		for _, typ := range []string{"notLoaded", "idle"} {
			r.event(rig.s, "thread/status/changed", nativeCodexEvent{Thread: codexTestThread, Status: codexThreadStatus{Type: typ}})
			if got := rig.s.personalByID(id).Status; got != status {
				t.Fatalf("resume %s: %s changed the session to %s", status, typ, got)
			}
		}
	}
}

func TestNativeCodexApplyOnResume(t *testing.T) {
	for _, status := range []string{"idle", "systemError", "unknown"} {
		t.Run(status, func(t *testing.T) {
			s := &Server{isolated: true}
			s.native.ctx = t.Context()
			_, calls, _ := fakeCodexDaemon(t, func(method string, p map[string]any) any {
				switch method {
				case "thread/resume":
					if config, _ := p["config"].(map[string]any); config["tools.update_plan.enabled"] != true {
						t.Errorf("resume without plan tool: %v", p)
					}
					return map[string]any{"thread": map[string]any{"id": codexTestThread, "status": map[string]any{"type": status}}}
				case "thread/settings/update":
					policy, _ := p["sandboxPolicy"].(map[string]any)
					if p["model"] != "gpt-x" || p["approvalPolicy"] != "on-request" || policy["type"] != "readOnly" {
						t.Errorf("settings %+v", p)
					}
				}
				return map[string]any{}
			})
			_, err := s.openNativeCodex(t.Context(), codexTestThread, nativeCodexOptions{Model: "gpt-x", Permission: "read-only"})
			set := slices.Contains(calls(), "thread/settings/update")
			if status == "unknown" {
				if err == nil || errors.Is(err, errNativeUnavailable) || set {
					t.Fatalf("unknown state accepted: %v %v", err, calls())
				}
			} else if err != nil || !set {
				t.Fatalf("overrides ignored: %v %v", err, calls())
			}
		})
	}
}

// The prompt that fills the progress card must not cost the user their own.
func TestNativeCodexPlanPrompt(t *testing.T) {
	for _, thread := range []string{"", codexTestThread} {
		for _, own := range []any{nil, "Answer in French.", codexRefusal("unreadable")} {
			want := codexPlanPrompt
			switch own := own.(type) {
			case string:
				want = own + "\n\n" + want
			case codexRefusal:
				want = "" // the user's own stay in force
			}
			s := &Server{isolated: true}
			s.native.ctx = t.Context()
			opened := false
			_, _, _ = fakeCodexDaemon(t, func(method string, p map[string]any) any {
				switch method {
				case "config/read":
					if _, refused := own.(codexRefusal); refused {
						return own
					}
					if p["cwd"] != "/repo" {
						t.Errorf("read another folder's settings: %v", p)
					}
					return map[string]any{"config": map[string]any{"developer_instructions": own}}
				case "thread/start", "thread/resume":
					opened = true
					if got, _ := p["developerInstructions"].(string); got != strings.TrimSpace(want) {
						t.Errorf("%s with own %v: %q", method, own, got)
					}
					return map[string]any{"thread": map[string]any{"id": codexTestThread, "status": map[string]any{"type": "idle"}}}
				}
				return map[string]any{}
			})
			if _, err := s.openNativeCodex(t.Context(), thread, nativeCodexOptions{Cwd: "/repo"}); err != nil || !opened {
				t.Fatalf("open %q: %v", thread, err)
			}
		}
	}
}

// The daemon's nested plan tool never appears as such in the rollout.
func TestNativeCodexPlan(t *testing.T) {
	rig := newBindingRig(t)
	s, thread := rig.s, codexTestThread
	id := nativeTestRun(t, rig, workerStatusWorking)
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	writeCodexRolloutWithPrompt(t, home, thread, home, time.Now(), time.Now(), "go", nil)
	f := &codexFollow{s: s, joined: map[string]string{thread: id}}
	r := &nativeCodexRun{codexFollow: f, status: workerStatusWorking}
	f.native = r
	s.native.runs.Store(thread, r)
	take := func(method, fields string) {
		t.Helper()
		if !f.take(codexHeard{method: method, params: fmt.Appendf(nil, `{"threadId":%q,%s}`, thread, fields)}) {
			t.Fatalf("rejected %s: %s", method, fields)
		}
	}
	const first = `"turnId":"one","plan":[{"step":"Read","status":"inProgress"},{"step":"Check","status":"pending"}]`
	take("turn/plan/updated", first) // attaching to active work after turn/started
	old := s.native.plan(thread)
	if old == nil || len(old.PlanSteps) != 2 || old.PlanSteps[0].StartedAt == 0 {
		t.Fatalf("initial plan %+v", old)
	}

	// Reopening the page sees the current plan. Later changes send only the
	// plan patch, even with the rollout untouched.
	ctx, cancel := context.WithCancel(t.Context())
	req := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
	req.SetPathValue("id", id)
	rec, done := newSSETestRecorder(), make(chan struct{})
	go func() { defer close(done); s.streamChat(rec, req) }()
	defer func() { cancel(); <-done }()
	patch := func(seq float64) map[string]any {
		t.Helper()
		var data map[string]any
		nativeWait(t, func() bool {
			for _, e := range rec.events() {
				if e.Event == "patch" && e.Data["seq"] == seq {
					data = e.Data
					return true
				}
			}
			return false
		})
		return data
	}
	if p := patch(1); p["plan"] == nil || len(p["msgs"].([]any)) != 1 {
		t.Fatalf("reopen %+v", p)
	}
	take("turn/plan/updated", `"turnId":"one","plan":[{"step":"Read","status":"completed"},{"step":"Check","status":"inProgress"}]`)
	p := patch(2)
	var m Message
	if json.Unmarshal(jsonNoEscape(p["plan"]), &m) != nil || m.Name != "turn/plan/updated" || len(p["msgs"].([]any)) != 0 || len(m.PlanSteps) != 2 ||
		m.PlanSteps[0].StartedAt != old.PlanSteps[0].StartedAt || m.PlanSteps[0].EndedAt == 0 || m.PlanSteps[1].Status != "in_progress" || old.PlanSteps[0].Status != "in_progress" {
		t.Fatalf("advance %+v", p)
	}
	if todo := s.personalViews(time.Now())[0].Todo; todo == nil || todo.Done != 1 || todo.Current != "Check" {
		t.Fatalf("sidebar %+v", todo)
	}
	take("turn/plan/updated", `"turnId":"one","plan":[]`)
	if plan, ok := patch(3)["plan"]; !ok || plan != nil {
		t.Fatal("missing plan:null on clear")
	}
	take("turn/plan/updated", first)
	take("item/started", `"turnId":"one","item":{"type":"userMessage"}`)
	if s.native.plan(thread) != nil {
		t.Fatal("a steer kept the previous plan")
	}
	take("turn/plan/updated", first)
	take("turn/completed", `"turn":{"id":"one","status":"interrupted"}`)
	if s.native.plan(thread) != nil {
		t.Fatal("interrupted plan remained")
	}
	if got, _ := s.native.ran(thread); got != "" {
		t.Fatalf("a turn joined late, or over, says it ran %q", got)
	}
	take("turn/started", `"turn":{"id":"two"}`)
	r.began.Add(-62_000)
	nativeWait(t, func() bool { // no screen to read a clock off: the page is told the turn's
		return slices.ContainsFunc(rec.events(), func(e parsedSSEEvent) bool {
			meta, _ := e.Data["meta"].(string)
			return e.Event == "live" && strings.HasPrefix(meta, "1m2s")
		})
	})
	// It reasons from that item's start to its end, or another's start. What it waits for me is not its time.
	thinks := func(want bool) {
		t.Helper()
		if _, got := s.native.ran(thread); got != want {
			t.Fatalf("thinks = %v", got)
		}
	}
	thinks(false)
	take("item/started", `"turnId":"two","item":{"type":"reasoning","id":"r1"}`)
	thinks(true)
	take("item/completed", `"turnId":"two","item":{"type":"reasoning","id":"r1"}`)
	thinks(false)
	take("item/started", `"turnId":"two","item":{"type":"reasoning","id":"r2"}`)
	take("item/started", `"turnId":"two","item":{"type":"commandExecution","id":"c1"}`)
	thinks(false)
	take("thread/status/changed", `"status":{"type":"active","activeFlags":["waitingOnApproval"]}`)
	r.began.Add(-300_000)
	r.asked = r.asked.Add(-300 * time.Second)
	take("thread/status/changed", `"status":{"type":"active"}`)
	if got, _ := s.native.ran(thread); !strings.HasPrefix(got, "1m") {
		t.Fatalf("after a five-minute wait it says it ran %q", got)
	}
	take("turn/plan/updated", first)
	if s.native.plan(thread) != nil {
		t.Fatal("late plan from an earlier turn")
	}

	// A system error can precede the failed completion. Keep the last
	// step on the failed chat, only until the daemon starts working again.
	take("turn/plan/updated", `"turnId":"two","plan":[{"step":"Retry","status":"inProgress"}]`)
	failed := s.native.plan(thread)
	take("thread/status/changed", `"status":{"type":"systemError"}`)
	take("turn/completed", `"turn":{"id":"two","status":"failed"}`)
	take("thread/status/changed", `"status":{"type":"idle"}`)
	if failed == nil || s.native.plan(thread) != failed || r.status != workerStatusError {
		t.Fatal("lost the failed turn's plan")
	}
	take("thread/status/changed", `"status":{"type":"active"}`)
	if s.native.plan(thread) != nil {
		t.Fatal("failed plan carried into the next turn")
	}
	take("turn/started", `"turn":{"id":"three"}`)
	take("turn/plan/updated", `"turnId":"three","plan":[{"step":"Ship","status":"pending"}]`)
	take("thread/status/changed", `"status":{"type":"idle"}`)
	take("turn/completed", `"turn":{"id":"three","status":"completed"}`)
	if s.native.plan(thread) != nil {
		t.Fatal("completed plan remained")
	}
}

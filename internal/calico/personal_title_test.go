package calico

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

func lightCatalog(t *testing.T) {
	t.Helper()
	modelCache.Lock()
	old, found := modelCache.m["codex"]
	modelCache.m["codex"] = modelMark{at: time.Now(), info: &ModelInfo{Models: []ModelOpt{{ID: "gpt-6-luna", Efforts: []string{"low"}}}}}
	modelCache.Unlock()
	t.Cleanup(func() {
		modelCache.Lock()
		defer modelCache.Unlock()
		if found {
			modelCache.m["codex"] = old
		} else {
			delete(modelCache.m, "codex")
		}
	})
}

func titleReply(title string) codexReplayed {
	turn := map[string]any{"id": "title-turn", "status": "completed", "items": []any{map[string]any{"type": "agentMessage", "text": title}}}
	return codexReplayed{
		result: map[string]any{"turn": map[string]any{"id": "title-turn"}},
		after:  []map[string]any{{"method": "turn/completed", "params": map[string]any{"threadId": "temporary", "turn": turn}}},
	}
}

func TestPersonalCodexAutoTitle(t *testing.T) {
	for _, first := range []string{"launch", "restart", "resume"} {
		t.Run(first, func(t *testing.T) { testPersonalCodexAutoTitle(t, first) })
	}
}

func testPersonalCodexAutoTitle(t *testing.T, first string) {
	h, _ := sessionCommandHub(t)
	fakeAgentBins(t, "codex")
	lightCatalog(t)
	s := h.srv
	s.native.ctx, s.isolated = t.Context(), true
	const thread, prompt, title = actionsTestSession, "看看这个问题\n打开新对话时标题显示了整个问题。", "修复新对话标题"
	var names, sent []string
	ready := make(chan struct{})
	_, calls, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/loaded/list":
			return map[string]any{"data": []string{thread}}
		case "thread/start", "thread/resume":
			if p["ephemeral"] == true {
				if p["model"] != "gpt-6-luna" || p["sandbox"] != "read-only" || p["isolatedDynamicTools"] != true || p["approvalPolicy"] != "never" ||
					p["environments"] == nil || p["selectedCapabilityRoots"] == nil || p["dynamicTools"] == nil ||
					p["baseInstructions"] != codexTitleInstructions || p["developerInstructions"] != "Do not call tools." {
					t.Errorf("unsafe title request: %v", p)
				}
				return map[string]any{"thread": map[string]any{"id": "temporary", "ephemeral": true}, "isolatedDynamicTools": true, "sandbox": map[string]string{"type": "readOnly"}}
			}
			return map[string]any{"thread": map[string]any{"id": thread, "status": map[string]any{"type": "idle"}}}
		case "thread/name/set":
			if p["threadId"] != thread {
				t.Errorf("named the wrong thread: %v", p)
			}
			names = append(names, p["name"].(string))
		case "thread/read":
			return map[string]any{"thread": map[string]any{"id": thread, "name": names[0], "status": map[string]any{"type": "idle"}}}
		case "turn/start":
			sent = append(sent, p["threadId"].(string))
			if p["threadId"] == "temporary" {
				select {
				case <-ready:
				case <-time.After(3 * time.Second):
					t.Error("title generation delayed the launch answer")
				}
				return titleReply(title)
			}
			return map[string]any{"turn": map[string]any{"id": "main-turn"}}
		case "thread/unsubscribe":
			if p["threadId"] != "temporary" && first != "resume" {
				t.Errorf("unsubscribed from %v", p)
			}
		}
		return map[string]any{}
	})
	task, provisional := prompt, "看看这个问题"
	if first != "launch" {
		task, provisional = "", "新对话"
	}
	resp, raw := h.doOwner("POST", projectLaunchAPI, withLaunch(projectLaunchBody("", "codex", "", "", h.dir), "prompt", task))
	var v struct{ ID string }
	if resp.StatusCode != 200 || json.Unmarshal(raw, &v) != nil || v.ID == "" {
		t.Fatalf("launch %d %s", resp.StatusCode, raw)
	}
	switch first {
	case "restart":
		s = &Server{sup: s.sup, isolated: true}
		s.native.ctx = t.Context()
		s.rejoinCodex(t.Context(), thread)
	case "resume":
		if err := s.closePersonal(t.Context(), *s.personalByID(v.ID), nil, false); err != nil {
			t.Fatal(err)
		}
		isolateHistory(t) // load the persisted entry
		e := s.endedViews(s.endedSessions())[0]
		target := map[string]any{"machine": "", "sid": e.SID, "id": e.ID, "session": e.Session, "kind": e.Kind}
		if code, resp := postSessionCommand(h, "resume", target, map[string]any{"label": e.Title}); code != 200 || resp["id"] != v.ID {
			t.Fatalf("resume %d %v", code, resp)
		}
	}
	if first != "launch" {
		if err := s.driverFor(t.Context(), v.ID, prompt).Send(t.Context(), prompt); err != nil {
			t.Fatal(err)
		}
	}
	fallback := (&Server{sup: s.sup}).personalByID(v.ID)
	close(ready)
	if fallback == nil || fallback.TitleOnSend || fallback.Label != "看看这个问题" {
		t.Fatalf("before inference finishes: %+v", fallback)
	}
	nativeWait(t, func() bool { return s.personalByID(v.ID).Label == title })
	run := (&Server{sup: s.sup}).personalByID(v.ID)
	if run == nil || run.TitleOnSend || run.Label != title || run.Session != thread {
		t.Fatalf("after restart: %+v", run)
	}
	if !slices.Contains(calls(), "thread/unsubscribe") {
		t.Fatalf("one shot, then release: %v", calls())
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(names, []string{provisional, title}) || !slices.Equal(sent, []string{thread, "temporary"}) {
		t.Fatalf("names %v, turns %v", names, sent)
	}
}

func TestPersonalCodexTitlePunctuation(t *testing.T) {
	for text, want := range map[string]string{
		"“登录”按钮无响应": "“登录”按钮无响应", "修复“登录”": "修复“登录”",
		"《三体》读后感": "《三体》读后感", ".env 泄漏排查": ".env 泄漏排查",
		"“登录”与“注册”": "“登录”与“注册”", " “修复登录” ": "修复登录",
		"Codex": "", "标题\n多余的回复": "", "/tmp/project": "", "...": "",
	} {
		if got := cleanCodexTitle(text); got != want {
			t.Errorf("title %q: got %q, want %q", text, got, want)
		}
	}
}

func TestPersonalCodexKeepsExistingTitle(t *testing.T) {
	rig := newBindingRig(t)
	s := rig.s
	s.native.ctx = t.Context()
	id := nativeTestRun(t, rig, workerStatusIdle)
	run := *s.personalByID(id)
	isolated := false
	_, calls, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/start":
			return map[string]any{"thread": map[string]any{"id": "temporary", "ephemeral": true}, "isolatedDynamicTools": isolated, "sandbox": map[string]string{"type": "readOnly"}}
		case "turn/start":
			return titleReply("生成的标题")
		case "thread/read":
			return map[string]any{"thread": map[string]any{"id": run.Session, "name": "手动标题"}}
		}
		return map[string]any{}
	})
	s.namePersonalCodex(run, "第一句")
	if slices.Contains(calls(), "turn/start") {
		t.Fatalf("used an unisolated daemon: %v", calls())
	}
	mu.Lock()
	isolated = true
	mu.Unlock()
	s.namePersonalCodex(run, "第一句")
	if !slices.Contains(calls(), "thread/read") || slices.Contains(calls(), "thread/name/set") || *s.personalByID(id) != run {
		t.Fatalf("changed a manual name: %v", calls())
	}
	stale := run
	stale.Binding = "previous"
	n := len(calls())
	s.namePersonalCodex(stale, "第一句")
	if slices.Contains(calls()[n:], "thread/read") || slices.Contains(calls(), "thread/name/set") {
		t.Fatalf("addressed another run: %v", calls())
	}
}

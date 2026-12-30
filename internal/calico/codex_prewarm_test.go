package calico

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"
)

func warmHooks(cwd, event string) any {
	return map[string]any{"data": []any{map[string]any{
		"cwd": cwd, "errors": []any{}, "warnings": []string{}, "hooks": []any{map[string]any{"eventName": event}},
	}}}
}

func warmConfig(version string) any {
	return map[string]any{"layers": []any{map[string]any{"name": map[string]string{"type": "user"}, "version": version}}}
}

// The first send takes the connection even while thread/start is in flight.
// The earlier request has no name, message, sidebar row or project record.
func TestCodexPrewarmFirstSend(t *testing.T) {
	h, _ := sessionCommandHub(t)
	fakeAgentBins(t, "codex")
	s := h.srv
	s.native.ctx, s.isolated = t.Context(), true
	start, release := make(chan struct{}, 1), make(chan struct{})
	_, calls, _ := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "hooks/list":
			return warmHooks(h.dir, "sessionStart")
		case "config/read":
			if p["cwd"] != h.dir {
				t.Errorf("configuration check: %v", p)
			}
			return warmConfig("v1")
		case "thread/start":
			config, _ := p["config"].(map[string]any)
			if p["model"] != "gpt" || p["cwd"] != h.dir || p["approvalsReviewer"] != "auto_review" || p["ephemeral"] != nil || config["tools.update_plan.enabled"] != true || p["developerInstructions"] == nil {
				t.Errorf("preparing %v", p)
			}
			start <- struct{}{}
			select {
			case <-release:
			case <-time.After(3 * time.Second):
				t.Error("prewarm held up the request")
			}
			fallthrough
		case "thread/read":
			return map[string]any{"thread": map[string]any{"id": actionsTestSession, "status": map[string]string{"type": "idle"}}}
		case "turn/start":
			if p["threadId"] != actionsTestSession || p["input"].([]any)[0].(map[string]any)["text"] != "首问" {
				t.Errorf("first turn %v", p)
			}
			return map[string]any{"turn": map[string]string{"id": "one"}}
		}
		return map[string]any{}
	})
	body := withLaunch(projectLaunchBody("", "codex", "", "", "~"), "model", "gpt", "permission", "auto-review", "warm", "1234567890000.0123456789abcdef0123456789abcdef")
	for range 2 { // opening, then renewing the same draft
		resp, raw := h.doOwner("POST", "/api/super/project-sessions/prewarm", body)
		var r struct{ Accepted bool }
		if resp.StatusCode != 200 || json.Unmarshal(raw, &r) != nil || !r.Accepted {
			t.Fatalf("prewarm: %d %s", resp.StatusCode, raw)
		}
	}
	select {
	case <-start:
	case <-time.After(3 * time.Second):
		t.Fatal("did not prepare a thread")
	}
	if len(s.personalList()) != 0 || countProjectLaunches(t, s.sup.db) != 0 || s.native.current(actionsTestSession) != nil {
		t.Fatal("published an unsent draft")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp, raw := h.doOwner("POST", projectLaunchAPI, withLaunch(body, "prompt", "首问", "title", "指定标题"))
		var r struct{ Sent bool }
		if resp.StatusCode != 200 || json.Unmarshal(raw, &r) != nil || !r.Sent {
			t.Errorf("first send: %d %s", resp.StatusCode, raw)
		}
	}()
	p := &s.native.warm
	nativeWait(t, func() bool {
		p.Lock()
		defer p.Unlock()
		return len(p.m) == 0
	})
	close(release)
	<-done
	if !slices.Equal(calls(), []string{"initialize", "hooks/list", "config/read", "config/read", "thread/start", "thread/read", "config/read", "thread/name/set", "turn/start"}) ||
		len(s.personalList()) != 1 || countProjectLaunches(t, s.sup.db) != 1 {
		t.Fatalf("first send: %v", calls())
	}
}

func TestCodexPrewarmFallsBack(t *testing.T) {
	for _, reason := range []string{"config edited", "slow probe"} {
		t.Run(reason, func(t *testing.T) {
			s := &Server{isolated: true}
			s.native.ctx = t.Context()
			starts := 0
			_, _, _ = fakeCodexDaemon(t, func(method string, p map[string]any) any {
				switch method {
				case "hooks/list":
					return warmHooks("/repo", "sessionStart")
				case "config/read":
					if starts > 0 && reason == "config edited" {
						return warmConfig("v2")
					}
					return warmConfig("v1")
				case "thread/start":
					starts++
					fallthrough
				case "thread/read":
					if method == "thread/read" && reason == "slow probe" {
						time.Sleep(1500 * time.Millisecond) // longer than adoption, well within a normal launch
					}
					return map[string]any{"thread": map[string]any{"id": fmt.Sprint(starts), "status": map[string]string{"type": "idle"}}}
				case "thread/name/set":
					if p["threadId"] != "2" {
						t.Errorf("named discarded thread: %v", p)
					}
				}
				return map[string]any{}
			})
			o := nativeCodexOptions{Cwd: "/repo", draft: launchDraft{token: "one"}}
			s.prewarmCodex(o)
			<-s.native.warm.m[o].ready
			if id, err := s.openNativeCodex(t.Context(), "", o); err != nil || id != "2" {
				t.Fatalf("fallback: %q %v", id, err)
			}
		})
	}
}

func TestCodexPrewarmConnectionOnly(t *testing.T) {
	for _, kind := range []string{"scratch", "sessionEnd", "unknown"} {
		t.Run(kind, func(t *testing.T) {
			s := &Server{isolated: true}
			s.native.ctx = t.Context()
			_, calls, _ := fakeCodexDaemon(t, func(method string, p map[string]any) any {
				switch method {
				case "hooks/list":
					if kind == "unknown" {
						return codexRefusal("unsupported")
					}
					return warmHooks("/repo", "sessionEnd")
				case "thread/start":
					if p["cwd"] != "/repo" {
						t.Errorf("actual cwd: %v", p)
					}
					return map[string]any{"thread": map[string]any{"id": actionsTestSession, "status": map[string]string{"type": "idle"}}}
				}
				return map[string]any{}
			})
			o := nativeCodexOptions{Cwd: "/repo", draft: launchDraft{token: "draft", scratch: kind == "scratch"}}
			want := []string{"initialize"}
			if o.draft.scratch {
				o.Cwd = ""
			} else {
				want = append(want, "hooks/list")
			}
			s.prewarmCodex(o)
			w := s.native.warm.m[o]
			<-w.ready
			if !slices.Equal(calls(), want) {
				t.Fatalf("premature open: %v", calls())
			}
			o.Cwd = "/repo"
			if _, err := s.openNativeCodex(t.Context(), "", o); err != nil || !slices.Equal(calls(), append(want, "config/read", "thread/start", "thread/name/set")) {
				t.Fatalf("connection reuse: %v %v", calls(), err)
			}
		})
	}
}

func TestCodexPrewarmMismatchAndExpiry(t *testing.T) {
	s := &Server{}
	calls := fakeNativeCodex(t, s, actionsTestSession)
	o := nativeCodexOptions{draft: launchDraft{token: "one", scratch: true}}
	s.prewarmCodex(o)
	p := &s.native.warm
	w := p.m[o]
	<-w.ready
	w.follow.conn.ws.CloseNow() // daemon gone: renewing must prepare a fresh connection
	nativeWait(t, func() bool { return w.follow.conn.closed.Load() })
	s.prewarmCodex(o)
	if p.m[o] == w {
		t.Fatal("renewed a dead connection")
	}
	w = p.m[o]
	<-w.ready
	for _, change := range []func(*nativeCodexOptions){
		func(o *nativeCodexOptions) { o.draft.token = "other-tab" },
		func(o *nativeCodexOptions) { o.draft.project = "other-project" },
		func(o *nativeCodexOptions) { o.Model = "other-model" },
		func(o *nativeCodexOptions) { o.Effort = "high" },
		func(o *nativeCodexOptions) { o.Permission = "full-access" },
	} {
		b := o
		change(&b)
		if f, _ := p.take(t.Context(), b); f != nil {
			t.Fatalf("accepted mismatched %+v", b)
		}
	}
	w.expiry.Reset(0)
	nativeWait(t, func() bool { return w.follow.conn.ctx.Err() != nil })
	if f, _ := p.take(t.Context(), o); f != nil || !slices.Equal(calls(), []string{"initialize", "initialize"}) {
		t.Fatal("expired connection still available")
	}
}

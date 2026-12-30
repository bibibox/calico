package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func launchRequest(h *testAPIHub, op string, body map[string]any) *http.Request {
	method, path := "GET", "/api/super/project-sessions/launch"
	var data []byte
	if body != nil {
		method, path = "POST", projectLaunchAPI
		data, _ = json.Marshal(body)
	}
	req, _ := http.NewRequest(method, h.http.URL+path, bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set(opHeader, op)
	return req
}

func launchOp(t *testing.T, h *testAPIHub, op string, body map[string]any, code int, delivery string) map[string]any {
	t.Helper()
	resp, err := h.client.Do(launchRequest(h, op, body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var v map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil || resp.StatusCode != code || v["delivery"] != delivery {
		t.Fatalf("%d %v (%v), want %d %s", resp.StatusCode, v, err, code, delivery)
	}
	if body == nil && resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("cacheable launch receipt")
	}
	return v
}

// Drop the page after the first line. A second request under the same ID
// waits for this launch and gets both lines, not another pane or first turn.
func TestProjectLaunchEarlyOperation(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	fakeAgentBins(t, "codex")
	h := newTestAPIHub(t, "hub")
	op := opID(1)
	body := map[string]any{"kind": "codex", "early": true, "cwd": "~", "prompt": "hi"}
	var starts, prompts atomic.Int32
	wait := make(chan struct{})
	release := sync.OnceFunc(func() { close(wait) })
	t.Cleanup(release)
	startFakeHerdrSocket(t, filepath.Join(h.dir, "herdr.sock"), func(method string, p map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "workspace.create":
			starts.Add(1)
			return map[string]any{"workspace": map[string]any{"workspace_id": "w1"}, "root_pane": map[string]any{"pane_id": "w1:p1"}}, nil, false
		case "agent.prompt":
			prompts.Add(1)
			<-wait
		}
		return map[string]any{}, nil, false
	})
	launchOp(t, h, op, nil, 200, "unknown") // looking one up must never issue or reserve it
	resp, err := h.client.Do(launchRequest(h, op, body))
	if err != nil {
		t.Fatal(err)
	}
	var first map[string]any
	err = json.NewDecoder(resp.Body).Decode(&first)
	resp.Body.Close()
	if err != nil || first["delivery"] != "accepted" || first["pane_id"] != "w1:p1" || first["sid"] == nil || first["binding"] == nil {
		t.Fatalf("first: %v (%v)", first, err)
	}
	if v := launchOp(t, h, op, nil, 200, "accepted"); v["binding"] != first["binding"] || v["starting"] != true {
		t.Fatalf("while starting: %v", v)
	}
	// A new Hub before the final line sees the same launch. It knows
	// the session, but cannot claim either success or refusal.
	restart := &Server{sup: h.sup}
	lookup := func() map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		restart.superProjectLaunch(w, launchRequest(h, op, nil))
		var v map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v["sid"] != first["sid"] {
			t.Fatalf("receipt after restart: %s (%v)", w.Body.String(), err)
		}
		return v
	}
	restart.syncBindings(time.Now(), map[string]paneRun{"w1:p1": {kind: "codex", agent: true}}, func(string) bool { return true })
	if v := lookup(); v["delivery"] != "unknown" || v["binding"] != first["binding"] || v["sent"] != nil {
		t.Fatalf("restart during launch: %v", v)
	}
	got := make(chan *http.Response, 1)
	go func() {
		r, _ := h.client.Do(launchRequest(h, op, body))
		got <- r
	}()
	c := &h.srv.commands
	waitUntil(t, 3*time.Second, "the replay to wait", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		turn := c.m["write "+op]
		return turn != nil && turn.users == 2
	})
	release()
	replay := <-got
	if replay == nil {
		t.Fatal("lost replay")
	}
	defer replay.Body.Close()
	dec := json.NewDecoder(replay.Body)
	var early, last map[string]any
	if dec.Decode(&early) != nil || dec.Decode(&last) != nil || early["delivery"] != "accepted" || last["delivery"] != "written" ||
		early["binding"] != first["binding"] || last["binding"] != first["binding"] || last["sent"] != true || starts.Load() != 1 || prompts.Load() != 1 {
		t.Fatalf("replay: %v / %v, starts %d prompts %d", early, last, starts.Load(), prompts.Load())
	}
	if v := launchOp(t, h, op, nil, 200, "written"); v["sid"] != first["sid"] || v["pane_id"] != first["pane_id"] {
		t.Fatalf("lost launch: %v", v)
	}
	other, err := restart.reserveLaunch(newSessionKey("claude", "", ""), "other")
	if err != nil {
		t.Fatal(err)
	}
	other.keep("w1:p1")
	if v := lookup(); v["delivery"] != "written" || v["pane_id"] != nil || v["binding"] != nil {
		t.Fatalf("followed a reused pane: %v", v)
	}
	if _, err := restart.attachSession("w2:p1", "reopened", first["sid"].(string), 0); err != nil {
		t.Fatal(err)
	}
	if v := lookup(); v["pane_id"] != nil || v["binding"] != nil {
		t.Fatalf("mistook a later run for this launch: %v", v)
	}
}

func TestProjectLaunchOperation(t *testing.T) {
	h, _ := sessionCommandHub(t)
	fakeAgentBins(t, "codex")
	calls := fakeNativeCodex(t, h.srv, actionsTestSession)
	op, bad := opID(1), opID(2)
	body := map[string]any{"kind": "codex", "title": "test", "prompt": "hi", "cwd": "~"}
	first := launchOp(t, h, op, body, 200, "written")
	launchOp(t, h, op, body, 200, "written")
	launchOp(t, h, op, with(body, "prompt", "other"), 409, "rejected")
	launchOp(t, h, bad, with(body, "permission", "--bad"), 400, "rejected")

	// The short-lived reply cache is gone. Only a read is needed to
	// recover the session. The same POST can no longer execute.
	h.srv.ops.mu.Lock()
	h.srv.ops.m = nil
	h.srv.ops.mu.Unlock()
	launchOp(t, h, op, body, 409, "unknown")
	if v := launchOp(t, h, op, nil, 200, "written"); v["backend"] != "codex" || v["binding"] != first["binding"] || v["id"] != first["id"] || v["sent"] != true {
		t.Fatalf("after restart: %v, had %v", v, first)
	}
	if v := launchOp(t, h, bad, nil, 200, "rejected"); v["sid"] != nil || v["error"] == nil {
		t.Fatalf("failed launch: %v", v)
	}
	if n := strings.Count(strings.Join(calls(), " "), "turn/start"); n != 1 || countProjectLaunches(t, h.sup.db) != 1 {
		t.Fatalf("repeated launch: %v", calls())
	}
}

func TestProjectLaunchOperationOnNode(t *testing.T) {
	h := newTestAPIHub(t, "hub")
	var starts atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		switch starts.Add(1) {
		case 1:
			return nil, io.ErrUnexpectedEOF
		case 2:
			return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":"unsupported permission mode"}`))}, nil
		default:
			return &http.Response{StatusCode: 502, Body: io.NopCloser(strings.NewReader(`{"error":"bad gateway"}`))}, nil
		}
	})}
	h.srv.herdr.attach(&Machine{ID: "mac", Name: "mac", Home: "/Users/m", Online: true, client: client})
	op := opID(1)
	body := map[string]any{"kind": "agy", "machine": "mac", "prompt": "hi"}
	// The page vanished after posting its body, before the operation lock.
	// The node still received the launch, but its own reply was lost.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	h.srv.superNewProjectSession(w, launchRequest(h, op, body).WithContext(ctx))
	if w.Code != 502 || starts.Load() != 1 {
		t.Fatalf("page gone after submit: %d %s", w.Code, w.Body.String())
	}
	launchOp(t, h, op, body, 502, "unknown")
	if v := launchOp(t, h, op, nil, 200, "unknown"); v["sent"] != nil || v["sid"] != nil || starts.Load() != 1 {
		t.Fatalf("lost node reply: %v after %d starts", v, starts.Load())
	}
	// An explicit refusal before launch and a gateway failure are both
	// transported as 502 by the Hub. Only the first is safe to retry.
	bad, lost := opID(2), opID(3)
	launchOp(t, h, bad, body, 502, "rejected")
	if v := launchOp(t, h, bad, nil, 200, "rejected"); v["error"] != "unsupported permission mode" || v["sid"] != nil || v["sent"] != false {
		t.Fatalf("node refusal: %v", v)
	}
	launchOp(t, h, lost, body, 502, "unknown")
	launchOp(t, h, lost, nil, 200, "unknown")
}

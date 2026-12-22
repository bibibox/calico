package calico

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// waitRouterFilesSettled waits for the handler's fire-and-forget
// writeRouterFiles goroutine to finish: router/.claude/settings.json is the
// last file it writes, and its mtime must stay unchanged across several
// polls so no earlier switch goroutine is still landing writes. This keeps
// t.TempDir cleanup from racing the async side effect.
func waitRouterFilesSettled(t *testing.T, dir string) {
	t.Helper()
	marker := filepath.Join(dir, "router", ".claude", "settings.json")
	deadline := time.Now().Add(5 * time.Second)
	var lastMod time.Time
	stable := 0
	for time.Now().Before(deadline) {
		if fi, err := os.Stat(marker); err == nil {
			if !fi.ModTime().Equal(lastMod) {
				lastMod = fi.ModTime()
				stable = 0
			} else {
				stable++
				if stable >= 6 {
					return
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("router files did not settle at %s", marker)
}

// engineTestLookup builds a deterministic binary resolver from a set of
// installed canonical bin names.
func engineTestLookup(installed ...string) func(string) string {
	have := map[string]bool{}
	for _, b := range installed {
		have[b] = true
	}
	return func(name string) string {
		if have[name] {
			return "/fake/bin/" + name
		}
		return ""
	}
}

func engineSwitchRequest(t *testing.T, srv *Server, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	srv.superRoutes(mux)
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Authorization", "Bearer handover-test-tok")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r)
	return rec
}

func decodeEngineBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return out
}

func TestRouterEngineViewsDetection(t *testing.T) {
	t.Parallel()

	views := routerEngineViews(engineTestLookup("agy", "claude", "cursor-agent", "pi", "omp"))
	if len(views) != 6 {
		t.Fatalf("views len = %d, want 6 (fixed web-kind order)", len(views))
	}
	wantKinds := []string{"claude", "codex", "antigravity", "cursor", "pi", "omp"}
	for i, want := range wantKinds {
		if views[i].Kind != want {
			t.Fatalf("views[%d].Kind = %q, want %q", i, views[i].Kind, want)
		}
	}
	byKind := map[string]RouterEngineView{}
	for _, v := range views {
		byKind[v.Kind] = v
	}
	if !byKind["claude"].Installed || byKind["claude"].Bin != "/fake/bin/claude" {
		t.Fatalf("claude view wrong: %+v", byKind["claude"])
	}
	if byKind["codex"].Installed {
		t.Fatalf("codex should be missing: %+v", byKind["codex"])
	}
	if !byKind["antigravity"].Installed || byKind["antigravity"].Label != "Antigravity" {
		t.Fatalf("antigravity view wrong: %+v", byKind["antigravity"])
	}
	if !byKind["cursor"].Installed || byKind["cursor"].Bin != "/fake/bin/cursor-agent" || byKind["cursor"].Label != "Cursor" {
		t.Fatalf("cursor view wrong: %+v", byKind["cursor"])
	}
	if !byKind["pi"].Installed || byKind["pi"].Bin != "/fake/bin/pi" || byKind["pi"].Label != "Pi" {
		t.Fatalf("pi view wrong: %+v", byKind["pi"])
	}
	if !byKind["omp"].Installed || byKind["omp"].Bin != "/fake/bin/omp" || byKind["omp"].Label != "Oh My Pi" {
		t.Fatalf("omp view wrong: %+v", byKind["omp"])
	}

	// A nil lookup must not panic and reports nothing installed.
	for _, v := range routerEngineViews(nil) {
		if v.Installed {
			t.Fatalf("nil lookup reported installed %+v", v)
		}
	}
}

func TestSuperRouterEnginesEndpoint(t *testing.T) {
	t.Parallel()

	srv, sp := newHandoverTestSuper(t)
	srv.engineLookup = engineTestLookup("agy", "claude", "codex", "cursor-agent", "pi", "omp")
	sp.st.Settings.RouterKind = "antigravity"

	rec := engineSwitchRequest(t, srv, http.MethodGet, "/api/super/engines", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET engines status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeEngineBody(t, rec)
	if body["current"] != "antigravity" {
		t.Fatalf("current = %v, want antigravity", body["current"])
	}
	engines, ok := body["engines"].([]any)
	if !ok || len(engines) != 6 {
		t.Fatalf("engines = %#v, want 6 installed", body["engines"])
	}
	first := engines[0].(map[string]any)
	if first["kind"] != "claude" || first["installed"] != true {
		t.Fatalf("first engine = %#v", first)
	}
	fifth := engines[4].(map[string]any)
	if fifth["kind"] != "pi" || fifth["label"] != "Pi" || fifth["installed"] != true {
		t.Fatalf("fifth engine = %#v", fifth)
	}
	last := engines[5].(map[string]any)
	if last["kind"] != "omp" || last["label"] != "Oh My Pi" || last["installed"] != true {
		t.Fatalf("last engine = %#v", last)
	}

	// Only one installed -> the UI contract is a static label; the API still
	// returns the single view so the frontend can branch on length.
	srv.engineLookup = engineTestLookup("cursor-agent")
	rec = engineSwitchRequest(t, srv, http.MethodGet, "/api/super/engines", "")
	body = decodeEngineBody(t, rec)
	engines = body["engines"].([]any)
	if len(engines) != 1 || engines[0].(map[string]any)["kind"] != "cursor" {
		t.Fatalf("single-engine list = %#v", body["engines"])
	}
}

func TestSuperSwitchRouterEngineValidation(t *testing.T) {
	t.Parallel()

	srv, _ := newHandoverTestSuper(t)
	srv.engineLookup = engineTestLookup("agy", "claude", "codex", "cursor-agent", "pi", "omp")

	// Unknown / worker-only bridge kinds are rejected as invalid_engine.
	for _, kind := range []string{"", "doubao", "windows-codex", "gemini", "cursor-agent"} {
		rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
			`{"kind":"`+kind+`","confirm":true}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("kind %q: status = %d, want 400", kind, rec.Code)
		}
		if code := decodeEngineBody(t, rec)["code"]; code != "invalid_engine" {
			t.Fatalf("kind %q: code = %v, want invalid_engine", kind, code)
		}
	}

	// Missing explicit confirmation is a 409 confirm_required and must be
	// checked before the installed gate.
	rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","confirm":false}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("no-confirm status = %d, want 409", rec.Code)
	}
	if code := decodeEngineBody(t, rec)["code"]; code != "confirm_required" {
		t.Fatalf("no-confirm code = %v, want confirm_required", code)
	}

	// An engine not present on this machine is rejected.
	srv.engineLookup = engineTestLookup("claude")
	for _, missing := range []string{"codex", "cursor", "pi", "omp", "oh-my-pi"} {
		rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
			`{"kind":"`+missing+`","model":"gpt-5","confirm":true}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("not-installed %s status = %d, want 400 body=%s", missing, rec.Code, rec.Body.String())
		}
		if code := decodeEngineBody(t, rec)["code"]; code != "engine_not_installed" {
			t.Fatalf("not-installed %s code = %v, want engine_not_installed", missing, code)
		}
	}

	// Malformed JSON is a 400 from decode.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine", `{not json`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", rec.Code)
	}
}

func TestSuperSwitchRouterEnginePersistsAndRestarts(t *testing.T) {
	t.Parallel()

	srv, sp := newHandoverTestSuper(t)
	srv.engineLookup = engineTestLookup("agy", "claude", "codex", "cursor-agent")
	sp.st.Settings.RouterKind = "antigravity"
	sp.st.Settings.RouterModel = "agy-old-model"

	// Fresh fixture has no herdr -> preflight is router_down: settings persist
	// and the handler takes the non-blocking direct-restart mode.
	rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.1","effort":"high","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("switch status = %d, want 202 body=%s", rec.Code, rec.Body.String())
	}
	body := decodeEngineBody(t, rec)
	if body["mode"] != "restart" || body["switched"] != true {
		t.Fatalf("response = %#v, want mode restart switched true", body)
	}
	if body["kind"] != "codex" || body["current"] != "codex" {
		t.Fatalf("response kind/current = %v/%v", body["kind"], body["current"])
	}

	sp.mu.Lock()
	got := sp.st.Settings
	sp.mu.Unlock()
	if got.RouterKind != "codex" {
		t.Fatalf("persisted RouterKind = %q, want codex", got.RouterKind)
	}
	if got.RouterModel != "gpt-5.1" {
		t.Fatalf("persisted RouterModel = %q, want gpt-5.1", got.RouterModel)
	}
	if got.RouterEffort != effectiveEffort("codex", "gpt-5.1", "high") {
		t.Fatalf("persisted RouterEffort = %q, want normalized high", got.RouterEffort)
	}

	// Switching to Cursor persists parameterized model and clears effort.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"cursor","model":"claude-opus-4-8[context=1m,effort=high,fast=false]","effort":"high","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("cursor switch status = %d body=%s", rec.Code, rec.Body.String())
	}
	body = decodeEngineBody(t, rec)
	if body["kind"] != "cursor" || body["current"] != "cursor" || body["switched"] != true {
		t.Fatalf("cursor switch response = %#v", body)
	}
	sp.mu.Lock()
	got = sp.st.Settings
	sp.mu.Unlock()
	if got.RouterKind != "cursor" || got.RouterModel != "claude-opus-4-8[context=1m,effort=high,fast=false]" || got.RouterEffort != "" {
		t.Fatalf("cursor persist = kind %q model %q effort %q", got.RouterKind, got.RouterModel, got.RouterEffort)
	}

	// An empty model selects the engine default rather than a stale model.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"claude","model":"","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("second switch status = %d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	got = sp.st.Settings
	sp.mu.Unlock()
	if got.RouterKind != "claude" || got.RouterModel != "" {
		t.Fatalf("default-model persist = kind %q model %q", got.RouterKind, got.RouterModel)
	}

	// Same-kind request is a model-only update: 200 mode=model, no restart.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"claude","model":"claude-sonnet-4-5","confirm":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-kind status = %d, want 200 body=%s", rec.Code, rec.Body.String())
	}
	body = decodeEngineBody(t, rec)
	if body["mode"] != "model" || body["switched"] != false {
		t.Fatalf("same-kind response = %#v", body)
	}

	waitRouterFilesSettled(t, sp.dir)
}

func TestSuperSwitchRouterEnginePiAndOmpAlias(t *testing.T) {
	t.Parallel()

	srv, sp := newHandoverTestSuper(t)
	srv.engineLookup = engineTestLookup("claude", "pi", "omp")
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterModel = "sonnet"
	sp.st.Settings.RouterEffort = "high"

	// 1) Switching via oh-my-pi alias normalizes to omp and accepts auto effort.
	rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"oh-my-pi","model":"openai/gpt-5.4","effort":"auto","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("oh-my-pi switch status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeEngineBody(t, rec)
	if body["kind"] != "omp" || body["current"] != "omp" || body["switched"] != true {
		t.Fatalf("oh-my-pi switch response = %#v", body)
	}
	sp.mu.Lock()
	got := sp.st.Settings
	sp.mu.Unlock()
	if got.RouterKind != "omp" || got.RouterModel != "openai/gpt-5.4" || got.RouterEffort != "auto" {
		t.Fatalf("omp persisted settings = %+v", got)
	}

	// 2) Cross-engine switch from omp (effort=auto) to pi without explicit effort
	// drops omp-only "auto" so pi never starts with an invalid --thinking auto flag.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"pi","model":"anthropic/claude-sonnet-4-5","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("pi switch status = %d body=%s", rec.Code, rec.Body.String())
	}
	body = decodeEngineBody(t, rec)
	if body["kind"] != "pi" || body["current"] != "pi" || body["switched"] != true {
		t.Fatalf("pi switch response = %#v", body)
	}
	sp.mu.Lock()
	got = sp.st.Settings
	sp.mu.Unlock()
	if got.RouterKind != "pi" || got.RouterModel != "anthropic/claude-sonnet-4-5" || got.RouterEffort != "" {
		t.Fatalf("pi persisted settings = %+v (want empty effort after dropping auto)", got)
	}

	// 3) Pi with :thinking suffix suppresses independent effort, while plain model keeps minimal.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"pi","model":"anthropic/claude-sonnet-4-5","effort":"minimal","confirm":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("pi same-kind effort update status = %d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	got = sp.st.Settings
	sp.mu.Unlock()
	if got.RouterEffort != "minimal" {
		t.Fatalf("pi minimal effort = %q, want minimal", got.RouterEffort)
	}

	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"pi","model":"anthropic/claude-sonnet-4-5:high","effort":"minimal","confirm":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("pi suffixed model update status = %d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	got = sp.st.Settings
	sp.mu.Unlock()
	if got.RouterModel != "anthropic/claude-sonnet-4-5:high" || got.RouterEffort != "" {
		t.Fatalf("pi suffixed model = %q effort = %q, want empty effort", got.RouterModel, got.RouterEffort)
	}

	waitRouterFilesSettled(t, sp.dir)
}

func TestBridgeKindCursorIgnoresEngineOverride(t *testing.T) {
	t.Parallel()

	srv, sp := newHandoverTestSuper(t)
	// Configure both a Settings EngineOverride and a file-based TUI override for cursor.
	sp.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{
		"cursor": {Command: "my-cursor-wrapper"},
	}
	agentsDir := filepath.Join(sp.dir, "agents")
	if err := os.MkdirAll(agentsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "cursor.json"),
		[]byte(`{"id":"cursor","protocol":"tui","command":"file-cursor-wrapper"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1) Wrapper commands exist, but real cursor-agent is absent:
	// cursor must NOT appear installed and switching must return engine_not_installed.
	srv.engineLookup = engineTestLookup("claude", "my-cursor-wrapper", "file-cursor-wrapper")
	rec := engineSwitchRequest(t, srv, http.MethodGet, "/api/super/engines", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET engines = %d body=%s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Engines []RouterEngineView `json:"engines"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	for _, e := range listResp.Engines {
		if e.Kind == "cursor" {
			t.Fatalf("cursor must not resolve via TUI override when cursor-agent is absent: %+v", e)
		}
	}
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"cursor","confirm":true}`)
	if rec.Code != http.StatusBadRequest || decodeEngineBody(t, rec)["code"] != "engine_not_installed" {
		t.Fatalf("switch cursor without cursor-agent = %d %s, want 400 engine_not_installed", rec.Code, rec.Body.String())
	}

	// 2) Real cursor-agent IS installed: cursor appears with real bin and Custom=false,
	// and switching succeeds without consulting effectiveEngineOverride.
	srv.engineLookup = engineTestLookup("claude", "cursor-agent")
	rec = engineSwitchRequest(t, srv, http.MethodGet, "/api/super/engines", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET engines with cursor-agent = %d body=%s", rec.Code, rec.Body.String())
	}
	listResp.Engines = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	var curView *RouterEngineView
	for i := range listResp.Engines {
		if listResp.Engines[i].Kind == "cursor" {
			curView = &listResp.Engines[i]
			break
		}
	}
	if curView == nil || !curView.Installed || curView.Bin != "/fake/bin/cursor-agent" || curView.Custom || curView.OverrideCommand != "" {
		t.Fatalf("cursor view with real cursor-agent wrong: %+v", curView)
	}
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"cursor","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("switch cursor with cursor-agent = %d body=%s, want 202", rec.Code, rec.Body.String())
	}
	waitRouterFilesSettled(t, sp.dir)
}

func TestSuperSwitchRouterEngineBusyPreventsMutation(t *testing.T) {
	t.Parallel()

	srv, sp := newHandoverTestSuper(t)
	srv.engineLookup = engineTestLookup("agy", "claude", "codex")
	sp.st.Settings.RouterKind = "antigravity"
	sp.st.Settings.RouterModel = "keep-me"

	// An in-flight handover is rejected by preflight BEFORE persistence.
	sp.handover = &handover{at: time.Now(), kind: "agy", session: "s", pct: 10}
	rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5","confirm":true}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("busy status = %d, want 409 body=%s", rec.Code, rec.Body.String())
	}
	body := decodeEngineBody(t, rec)
	if body["code"] != "handover_in_progress" {
		t.Fatalf("busy code = %v, want handover_in_progress", body["code"])
	}
	sp.mu.Lock()
	got := sp.st.Settings
	sp.mu.Unlock()
	if got.RouterKind != "antigravity" || got.RouterModel != "keep-me" {
		t.Fatalf("settings mutated under busy guard: %+v", got)
	}

	// Hub self-update window maps to 503 hub_updating and also leaves settings.
	sp.handover = nil
	sp.hubUpdating = true
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","confirm":true}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("updating status = %d, want 503", rec.Code)
	}
	if code := decodeEngineBody(t, rec)["code"]; code != "hub_updating" {
		t.Fatalf("updating code = %v, want hub_updating", code)
	}
	sp.mu.Lock()
	got = sp.st.Settings
	sp.mu.Unlock()
	if got.RouterKind != "antigravity" {
		t.Fatalf("settings mutated under hub-updating guard: %+v", got)
	}
}

func TestWriteHandoverErrorMapping(t *testing.T) {
	t.Parallel()

	cases := []struct {
		err    error
		code   string
		status int
	}{
		{ErrHandoverInProgress, "handover_in_progress", http.StatusConflict},
		{ErrHandoverRouterBusy, "router_busy", http.StatusConflict},
		{ErrHandoverHubUpdating, "hub_updating", http.StatusServiceUnavailable},
		{ErrHandoverRouterDown, "router_down", http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		writeHandoverError(rec, tc.err)
		if rec.Code != tc.status {
			t.Fatalf("%v: status = %d, want %d", tc.err, rec.Code, tc.status)
		}
		body := decodeEngineBody(t, rec)
		if body["code"] != tc.code {
			t.Fatalf("%v: code = %v, want %s", tc.err, body["code"], tc.code)
		}
	}

	// An unwrapped generic failure maps to 502 handover_failed.
	rec := httptest.NewRecorder()
	writeHandoverError(rec, errors.New("deliver prompt: boom"))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("generic status = %d, want 502", rec.Code)
	}
	if code := decodeEngineBody(t, rec)["code"]; code != "handover_failed" {
		t.Fatalf("generic code = %v, want handover_failed", code)
	}
}

func TestSuperSwitchRouterEngineForceBusyEscape(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	sockPath := filepath.Join(dir, "herdr.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var (
		mu            sync.Mutex
		routerStatus  = "working"
		routerKind    = "claude"
		promptTargets []string
		closedWS      []string
	)

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				dec := json.NewDecoder(conn)
				enc := json.NewEncoder(conn)
				for {
					var req struct {
						ID     string         `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					if err := dec.Decode(&req); err != nil {
						return
					}
					switch req.Method {
					case "agent.list":
						mu.Lock()
						st, rk := routerStatus, routerKind
						mu.Unlock()
						agents := []map[string]any{{
							"pane_id":      "w1:p1",
							"name":         routerName,
							"agent":        rk,
							"agent_status": st,
							"ready":        true,
						}}
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{"agents": agents}})
					case "agent.prompt":
						target, _ := req.Params["target"].(string)
						mu.Lock()
						promptTargets = append(promptTargets, target)
						mu.Unlock()
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
					case "pane.get":
						_ = enc.Encode(map[string]any{
							"id": req.ID, "ok": true,
							"result": map[string]any{"pane": map[string]any{"pane_id": "w1:p1", "workspace_id": "ws-router-1"}},
						})
					case "workspace.list":
						_ = enc.Encode(map[string]any{
							"id": req.ID, "ok": true,
							"result": map[string]any{"workspaces": []map[string]any{{"workspace_id": "ws-router-1", "label": routerLabel}}},
						})
					case "workspace.close":
						wsID, _ := req.Params["workspace_id"].(string)
						mu.Lock()
						closedWS = append(closedWS, wsID)
						mu.Unlock()
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
					case "workspace.create":
						// Fail fast in test so ensureRouter exits without spawning real CLIs.
						_ = enc.Encode(map[string]any{
							"id": req.ID, "ok": false,
							"error": map[string]any{"code": "test_stop", "message": "test stub"},
						})
					default:
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
					}
				}
			}(c)
		}
	}()

	srv, sp := newHandoverTestSuper(t)
	srv.herdr = newHerdr(sockPath, "test-hub", dir)
	srv.engineLookup = engineTestLookup("agy", "claude", "codex", "cursor-agent")
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterModel = "claude-sonnet-4-5"

	// 1) Busy router without force (omitted and force:false) -> 202 queued (settings untouched until idle).
	for _, payload := range []string{
		`{"kind":"codex","model":"gpt-5.4","confirm":true}`,
		`{"kind":"codex","model":"gpt-5.4","confirm":true,"force":false}`,
	} {
		rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine", payload)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("payload %s = %d %s, want 202 queued", payload, rec.Code, rec.Body.String())
		}
		qBody := decodeEngineBody(t, rec)
		if qBody["queued"] != true || qBody["mode"] != "queued" || qBody["switched"] != false {
			t.Fatalf("payload %s response = %#v, want queued=true mode=queued switched=false", payload, qBody)
		}
		sp.mu.Lock()
		got := sp.st.Settings
		ps := sp.pendingEngineSwitch
		sp.mu.Unlock()
		if got.RouterKind != "claude" || got.RouterModel != "claude-sonnet-4-5" {
			t.Fatalf("settings mutated while queued behind busy router: %+v", got)
		}
		if ps == nil || ps.Kind != "codex" || ps.Model != "gpt-5.4" {
			t.Fatalf("pendingEngineSwitch = %+v, want codex/gpt-5.4", ps)
		}
	}
	// Clear queue before testing busy guards below.
	rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine/cancel", `{}`)
	if rec.Code != http.StatusOK || decodeEngineBody(t, rec)["canceled"] != true {
		t.Fatalf("cancel queued switch = %d %s, want 200 canceled=true", rec.Code, rec.Body.String())
	}

	// 2) force:true without confirm:true still returns 409 confirm_required.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","confirm":false,"force":true}`)
	if rec.Code != http.StatusConflict || decodeEngineBody(t, rec)["code"] != "confirm_required" {
		t.Fatalf("force without confirm = %d %s, want 409 confirm_required", rec.Code, rec.Body.String())
	}

	// 3) force:true MUST still be blocked during an active handover (409 handover_in_progress).
	sp.mu.Lock()
	sp.handover = &handover{at: time.Now(), kind: "claude", session: "s-active", pct: 30}
	sp.mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","confirm":true,"force":true}`)
	if rec.Code != http.StatusConflict || decodeEngineBody(t, rec)["code"] != "handover_in_progress" {
		t.Fatalf("force during handover = %d %s, want 409 handover_in_progress", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	if sp.st.Settings.RouterKind != "claude" {
		sp.mu.Unlock()
		t.Fatalf("settings mutated under force+handover_in_progress: %+v", sp.st.Settings)
	}
	sp.handover = nil
	// Also blocked during active dream (409 handover_in_progress).
	sp.dream = &dreamRun{at: time.Now()}
	sp.mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","confirm":true,"force":true}`)
	if rec.Code != http.StatusConflict || decodeEngineBody(t, rec)["code"] != "handover_in_progress" {
		t.Fatalf("force during dream = %d %s, want 409 handover_in_progress", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	sp.dream = nil
	// 4) force:true MUST still be blocked during hub self-update (503 hub_updating).
	sp.hubUpdating = true
	sp.mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","confirm":true,"force":true}`)
	if rec.Code != http.StatusServiceUnavailable || decodeEngineBody(t, rec)["code"] != "hub_updating" {
		t.Fatalf("force during hub update = %d %s, want 503 hub_updating", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	if sp.st.Settings.RouterKind != "claude" {
		sp.mu.Unlock()
		t.Fatalf("settings mutated under force+hub_updating: %+v", sp.st.Settings)
	}
	sp.hubUpdating = false
	sp.mu.Unlock()
	mu.Lock()
	if len(closedWS) != 0 || len(promptTargets) != 0 {
		mu.Unlock()
		t.Fatalf("guards must not restart or prompt: closed=%v prompts=%v", closedWS, promptTargets)
	}
	mu.Unlock()

	// 5) force:true with busy router ("working") bypasses memory handover,
	//    persists the new engine, and takes the direct RestartRouter path (202 mode=restart).
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"high","confirm":true,"force":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("force busy switch status = %d, want 202 body=%s", rec.Code, rec.Body.String())
	}
	body := decodeEngineBody(t, rec)
	if body["ok"] != true || body["switched"] != true || body["mode"] != "restart" || body["kind"] != "codex" || body["current"] != "codex" {
		t.Fatalf("force busy switch response = %#v, want ok=true switched=true mode=restart kind=codex", body)
	}
	waitRouterLaunchDone(t, sp)
	sp.mu.Lock()
	got := sp.st.Settings
	inHandover := sp.handover != nil
	sp.mu.Unlock()
	if got.RouterKind != "codex" || got.RouterModel != "gpt-5.4" {
		t.Fatalf("persisted settings after force switch = %+v, want codex/gpt-5.4", got)
	}
	if inHandover {
		t.Fatal("force busy switch must skip memory handover and not set sp.handover")
	}
	mu.Lock()
	if len(promptTargets) != 0 {
		mu.Unlock()
		t.Fatalf("force busy switch must not deliver handover prompt, got %v", promptTargets)
	}
	if len(closedWS) == 0 {
		mu.Unlock()
		t.Fatal("force busy switch must invoke RestartRouter and close old router workspace")
	}
	closedAfterFirst := len(closedWS)
	mu.Unlock()

	// 6) Blocked router (e.g. stuck on trust/login prompt) also succeeds via force:true.
	mu.Lock()
	routerKind = "codex"
	routerStatus = "blocked"
	mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"antigravity","model":"","confirm":true,"force":true}`)
	if rec.Code != http.StatusAccepted || decodeEngineBody(t, rec)["mode"] != "restart" {
		t.Fatalf("force blocked switch = %d %s, want 202 mode=restart", rec.Code, rec.Body.String())
	}
	waitRouterLaunchDone(t, sp)
	mu.Lock()
	if len(closedWS) <= closedAfterFirst {
		mu.Unlock()
		t.Fatal("force blocked switch must restart router")
	}
	mu.Unlock()
	sp.mu.Lock()
	if sp.st.Settings.RouterKind != "antigravity" {
		sp.mu.Unlock()
		t.Fatalf("persisted RouterKind = %q, want antigravity", sp.st.Settings.RouterKind)
	}
	sp.mu.Unlock()

	// 7) Normal idle router without force still takes the memory handover path (202 mode=handover).
	mu.Lock()
	routerKind = "agy"
	routerStatus = "idle"
	mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"claude","model":"claude-opus-4-6","confirm":true}`)
	if rec.Code != http.StatusAccepted || decodeEngineBody(t, rec)["mode"] != "handover" {
		t.Fatalf("idle switch = %d %s, want 202 mode=handover", rec.Code, rec.Body.String())
	}
	mu.Lock()
	if len(promptTargets) != 1 {
		mu.Unlock()
		t.Fatalf("idle switch must deliver handover prompt, got %v", promptTargets)
	}
	mu.Unlock()

	waitRouterFilesSettled(t, sp.dir)
}

func TestSuperSwitchRouterEngineEffortHandling(t *testing.T) {
	t.Parallel()

	srv, sp := newHandoverTestSuper(t)
	srv.engineLookup = engineTestLookup("agy", "claude", "codex", "cursor-agent", "plugin-with-effort", "plugin-no-effort")

	// Register two local standalone plugins: one supporting efforts and one without effort support.
	agentsDir := filepath.Join(sp.dir, "agents")
	if err := os.MkdirAll(agentsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "plugin-effort.json"),
		[]byte(`{"id":"plugin-effort","label":"Plugin Effort","protocol":"acp","command":"plugin-with-effort","efforts":["low","medium","high"],"effort_flag":"--effort"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "plugin-plain.json"),
		[]byte(`{"id":"plugin-plain","label":"Plugin Plain","protocol":"acp","command":"plugin-no-effort"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1) Atomic switch with explicit effort persists kind + model + effort together.
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterModel = "claude-opus-4-6"
	sp.st.Settings.RouterEffort = "max"
	sp.mu.Unlock()

	rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"low","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("explicit effort switch status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := decodeEngineBody(t, rec)
	settingsMap, _ := body["settings"].(map[string]any)
	if settingsMap["router_kind"] != "codex" || settingsMap["router_model"] != "gpt-5.4" || settingsMap["router_effort"] != "low" {
		t.Fatalf("explicit effort response settings = %#v", settingsMap)
	}

	// 2) Explicit default (effort: "" + effort_explicit: true) clears prev RouterEffort instead of inheriting.
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterModel = "claude-opus-4-6"
	sp.st.Settings.RouterEffort = "high"
	sp.mu.Unlock()

	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"","effort_explicit":true,"confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("explicit default switch status = %d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	got := sp.st.Settings
	sp.mu.Unlock()
	if got.RouterKind != "codex" || got.RouterModel != "gpt-5.4" || got.RouterEffort != "" {
		t.Fatalf("explicit default persisted = (%q, %q, %q), want (codex, gpt-5.4, \"\")", got.RouterKind, got.RouterModel, got.RouterEffort)
	}

	// 3) Sentinel "default" also explicitly clears prev RouterEffort.
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterEffort = "high"
	sp.mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"default","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("default sentinel switch status = %d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	got = sp.st.Settings
	sp.mu.Unlock()
	if got.RouterEffort != "" {
		t.Fatalf("default sentinel persisted RouterEffort = %q, want empty", got.RouterEffort)
	}

	// 4) Legacy callers omitting effort or sending effort:"" without effort_explicit still inherit & clamp prev effort.
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterModel = "claude-opus-4-6"
	sp.st.Settings.RouterEffort = "max"
	sp.mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("legacy inherit switch status = %d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	got = sp.st.Settings
	sp.mu.Unlock()
	if got.RouterEffort != "max" {
		t.Fatalf("legacy inherit RouterEffort = %q, want max", got.RouterEffort)
	}

	// 5) Standalone plugin with efforts: explicit effort persists; legacy inherit clamps smoothly; explicit default clears.
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterEffort = "max"
	sp.mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"plugin-effort","model":"m1","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("plugin inherit switch status = %d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	got = sp.st.Settings
	sp.mu.Unlock()
	if got.RouterKind != "plugin-effort" || got.RouterEffort != "high" {
		t.Fatalf("plugin inherit = (%q, %q), want (plugin-effort, high)", got.RouterKind, got.RouterEffort)
	}

	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"plugin-effort","model":"m1","effort":"medium","confirm":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("plugin explicit effort status = %d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	got = sp.st.Settings
	sp.mu.Unlock()
	if got.RouterEffort != "medium" {
		t.Fatalf("plugin explicit effort = %q, want medium", got.RouterEffort)
	}

	// 6) Standalone plugin without effort support always clears RouterEffort.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"plugin-plain","model":"p1","effort":"high","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("plain plugin switch status = %d body=%s", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	got = sp.st.Settings
	sp.mu.Unlock()
	if got.RouterKind != "plugin-plain" || got.RouterEffort != "" {
		t.Fatalf("plain plugin persisted = (%q, %q), want (plugin-plain, \"\")", got.RouterKind, got.RouterEffort)
	}

	waitRouterFilesSettled(t, sp.dir)
}

func TestSuperSwitchRouterEngineBusyQueueLifecycle(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	sockPath := filepath.Join(dir, "herdr.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var (
		mu            sync.Mutex
		routerAlive   = true
		routerStatus  = "working"
		routerKind    = "claude"
		promptFail    = false
		promptTargets []string
		closedWS      []string
	)

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				dec := json.NewDecoder(conn)
				enc := json.NewEncoder(conn)
				for {
					var req struct {
						ID     string         `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					if err := dec.Decode(&req); err != nil {
						return
					}
					switch req.Method {
					case "agent.list":
						mu.Lock()
						al, st, rk := routerAlive, routerStatus, routerKind
						mu.Unlock()
						var agents []map[string]any
						if al {
							agents = []map[string]any{{
								"pane_id":      "w1:p1",
								"name":         routerName,
								"agent":        rk,
								"agent_status": st,
								"ready":        true,
							}}
						}
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{"agents": agents}})
					case "agent.prompt":
						target, _ := req.Params["target"].(string)
						mu.Lock()
						fail := promptFail
						if !fail {
							promptTargets = append(promptTargets, target)
						}
						mu.Unlock()
						if fail {
							_ = enc.Encode(map[string]any{"id": req.ID, "ok": false, "error": map[string]any{"code": "rpc_err", "message": "prompt failed"}})
						} else {
							_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
						}
					case "pane.get":
						_ = enc.Encode(map[string]any{
							"id": req.ID, "ok": true,
							"result": map[string]any{"pane": map[string]any{"pane_id": "w1:p1", "workspace_id": "ws-router-1"}},
						})
					case "workspace.list":
						_ = enc.Encode(map[string]any{
							"id": req.ID, "ok": true,
							"result": map[string]any{"workspaces": []map[string]any{{"workspace_id": "ws-router-1", "label": routerLabel}}},
						})
					case "workspace.close":
						wsID, _ := req.Params["workspace_id"].(string)
						mu.Lock()
						closedWS = append(closedWS, wsID)
						mu.Unlock()
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
					case "workspace.create":
						_ = enc.Encode(map[string]any{
							"id": req.ID, "ok": false,
							"error": map[string]any{"code": "test_stop", "message": "test stub"},
						})
					default:
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
					}
				}
			}(c)
		}
	}()

	srv, sp := newHandoverTestSuper(t)
	srv.herdr = newHerdr(sockPath, "test-hub", dir)
	srv.engineLookup = engineTestLookup("agy", "claude", "codex", "cursor-agent")
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterModel = "claude-opus-4-6"
	sp.st.Settings.RouterEffort = "high"
	sp.mu.Unlock()

	// 1) Busy switch queues cleanly with effort preserved and surfaces in superState snapshot.
	rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"low","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("queue switch = %d %s, want 202", rec.Code, rec.Body.String())
	}
	body := decodeEngineBody(t, rec)
	if body["queued"] != true || body["mode"] != "queued" || body["current"] != "claude" || body["kind"] != "codex" {
		t.Fatalf("queue response = %#v", body)
	}
	snap := srv.superState(t.Context())
	if snap.Router.PendingSwitch == nil || snap.Router.PendingSwitch.Kind != "codex" || snap.Router.PendingSwitch.Model != "gpt-5.4" || snap.Router.PendingSwitch.Effort != "low" {
		t.Fatalf("superState PendingSwitch = %+v, want codex/gpt-5.4/low", snap.Router.PendingSwitch)
	}

	// 2) Subsequent switch while queued overwrites target (last-write-wins), preserving effort_explicit.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"antigravity","model":"claude-sonnet-4-6","effort":"","effort_explicit":true,"confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("overwrite switch = %d %s, want 202", rec.Code, rec.Body.String())
	}
	snap = srv.superState(t.Context())
	if snap.Router.PendingSwitch == nil || snap.Router.PendingSwitch.Kind != "antigravity" || snap.Router.PendingSwitch.Model != "claude-sonnet-4-6" || snap.Router.PendingSwitch.Effort != "" || !snap.Router.PendingSwitch.EffortExplicit {
		t.Fatalf("overwritten PendingSwitch = %+v, want antigravity/claude-sonnet-4-6/explicit-default", snap.Router.PendingSwitch)
	}

	// 3) Switching back to the currently running engine while busy cancels the queue.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"claude","model":"","confirm":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-engine cancel = %d %s, want 200", rec.Code, rec.Body.String())
	}
	body = decodeEngineBody(t, rec)
	if body["canceled"] != true || body["queued"] != false || body["mode"] != "canceled" {
		t.Fatalf("same-engine cancel response = %#v", body)
	}
	if srv.superState(t.Context()).Router.PendingSwitch != nil {
		t.Fatal("PendingSwitch must be nil after same-engine cancel")
	}

	// 4) Dedicated cancel endpoint and cancel:true flag both cancel cleanly and are idempotent.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"medium","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("re-queue = %d %s", rec.Code, rec.Body.String())
	}
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine/cancel", `{}`)
	if rec.Code != http.StatusOK || decodeEngineBody(t, rec)["canceled"] != true {
		t.Fatalf("cancel endpoint = %d %s, want canceled=true", rec.Code, rec.Body.String())
	}
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine/cancel", `{}`)
	if rec.Code != http.StatusOK || decodeEngineBody(t, rec)["canceled"] != false {
		t.Fatalf("idempotent cancel = %d %s, want canceled=false", rec.Code, rec.Body.String())
	}
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"low","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("queue before cancel flag = %d", rec.Code)
	}
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine", `{"cancel":true}`)
	if rec.Code != http.StatusOK || decodeEngineBody(t, rec)["canceled"] != true {
		t.Fatalf("cancel:true flag = %d %s, want canceled=true", rec.Code, rec.Body.String())
	}

	// 5) Busy -> enqueue -> turn finishes (idle) -> checkHandoverAt seamlessly runs handover with effort preserved.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"low","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("queue for idle drain = %d %s", rec.Code, rec.Body.String())
	}
	liveWorking, _ := sp.liveAgents(t.Context())
	sp.checkHandoverAt(t.Context(), liveWorking, false, time.Now())
	sp.mu.Lock()
	if sp.pendingEngineSwitch == nil || sp.handover != nil || sp.st.Settings.RouterKind != "claude" {
		sp.mu.Unlock()
		t.Fatalf("switch fired prematurely while busy: pending=%+v handover=%+v kind=%q", sp.pendingEngineSwitch, sp.handover, sp.st.Settings.RouterKind)
	}
	sp.mu.Unlock()

	mu.Lock()
	routerStatus = "idle"
	mu.Unlock()
	liveIdle, _ := sp.liveAgents(t.Context())
	sp.checkHandoverAt(t.Context(), liveIdle, false, time.Now())
	sp.mu.Lock()
	gotSettings := sp.st.Settings
	gotHandover := sp.handover
	gotPending := sp.pendingEngineSwitch
	sp.handover = nil
	sp.mu.Unlock()
	if gotPending != nil {
		t.Fatalf("PendingSwitch not cleared after auto-handover: %+v", gotPending)
	}
	if gotHandover == nil {
		t.Fatal("auto-drain on idle router must start handover")
	}
	if gotSettings.RouterKind != "codex" || gotSettings.RouterModel != "gpt-5.4" || gotSettings.RouterEffort != "low" {
		t.Fatalf("auto-drained settings = (%q, %q, %q), want (codex, gpt-5.4, low)", gotSettings.RouterKind, gotSettings.RouterModel, gotSettings.RouterEffort)
	}
	mu.Lock()
	if len(promptTargets) != 1 {
		mu.Unlock()
		t.Fatalf("promptTargets = %v, want 1 handover prompt", promptTargets)
	}
	mu.Unlock()

	// 6) Explicit default (effort_explicit: true) survives queueing and clears previous RouterEffort on auto-drain.
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterModel = "claude-opus-4-6"
	sp.st.Settings.RouterEffort = "high"
	sp.mu.Unlock()
	mu.Lock()
	routerKind = "claude"
	routerStatus = "working"
	mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"","effort_explicit":true,"confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("queue explicit default = %d %s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	routerStatus = "idle"
	mu.Unlock()
	liveIdle, _ = sp.liveAgents(t.Context())
	sp.checkHandoverAt(t.Context(), liveIdle, false, time.Now())
	sp.mu.Lock()
	gotSettings = sp.st.Settings
	sp.handover = nil
	sp.mu.Unlock()
	if gotSettings.RouterKind != "codex" || gotSettings.RouterModel != "gpt-5.4" || gotSettings.RouterEffort != "" {
		t.Fatalf("explicit-default auto-drain settings = (%q, %q, %q), want (codex, gpt-5.4, \"\")", gotSettings.RouterKind, gotSettings.RouterModel, gotSettings.RouterEffort)
	}

	// 7) Handover RPC failure clears queue and leaves original settings uncorrupted (never jams).
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterModel = "claude-opus-4-6"
	sp.st.Settings.RouterEffort = "high"
	sp.mu.Unlock()
	mu.Lock()
	routerStatus = "working"
	promptFail = true
	mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"low","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("queue before failure = %d", rec.Code)
	}
	mu.Lock()
	routerStatus = "idle"
	mu.Unlock()
	liveIdle, _ = sp.liveAgents(t.Context())
	sp.checkHandoverAt(t.Context(), liveIdle, false, time.Now())
	sp.mu.Lock()
	if sp.pendingEngineSwitch != nil || sp.handover != nil || sp.st.Settings.RouterKind != "claude" || sp.st.Settings.RouterEffort != "high" {
		sp.mu.Unlock()
		t.Fatalf("failed auto-drain corrupted or stuck state: pending=%+v handover=%+v settings=%+v", sp.pendingEngineSwitch, sp.handover, sp.st.Settings)
	}
	sp.mu.Unlock()

	// 8) Force switch while queued clears pendingEngineSwitch and restarts immediately.
	mu.Lock()
	promptFail = false
	routerStatus = "working"
	mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"medium","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("queue before force = %d", rec.Code)
	}
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"medium","confirm":true,"force":true}`)
	if rec.Code != http.StatusAccepted || decodeEngineBody(t, rec)["mode"] != "restart" {
		t.Fatalf("force switch while queued = %d %s, want 202 restart", rec.Code, rec.Body.String())
	}
	waitRouterLaunchDone(t, sp)
	sp.mu.Lock()
	if sp.pendingEngineSwitch != nil || sp.st.Settings.RouterKind != "codex" || sp.st.Settings.RouterEffort != "medium" {
		sp.mu.Unlock()
		t.Fatalf("force switch did not clear queue or persist target: pending=%+v settings=%+v", sp.pendingEngineSwitch, sp.st.Settings)
	}
	sp.mu.Unlock()

	// 9) Router dies while queued -> auto-drain triggers direct RestartRouter and clears queue.
	sp.mu.Lock()
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterEffort = "high"
	sp.mu.Unlock()
	mu.Lock()
	routerKind = "claude"
	routerStatus = "working"
	closedBefore := len(closedWS)
	mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
		`{"kind":"codex","model":"gpt-5.4","effort":"xhigh","confirm":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("queue before router crash = %d", rec.Code)
	}
	mu.Lock()
	routerAlive = false
	mu.Unlock()
	liveDown, _ := sp.liveAgents(t.Context())
	sp.checkHandoverAt(t.Context(), liveDown, false, time.Now())
	waitRouterLaunchDone(t, sp)
	sp.mu.Lock()
	if sp.pendingEngineSwitch != nil || sp.st.Settings.RouterKind != "codex" || sp.st.Settings.RouterEffort != "xhigh" {
		sp.mu.Unlock()
		t.Fatalf("down-router auto-drain state = pending:%+v settings:%+v", sp.pendingEngineSwitch, sp.st.Settings)
	}
	sp.mu.Unlock()
	mu.Lock()
	if len(closedWS) <= closedBefore {
		mu.Unlock()
		t.Fatal("down-router auto-drain must invoke RestartRouter")
	}
	mu.Unlock()

	// 10) Concurrent queue / overwrite / cancel / snapshot race check.
	mu.Lock()
	routerAlive = true
	routerStatus = "working"
	mu.Unlock()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			switch idx % 3 {
			case 0:
				_ = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine",
					`{"kind":"codex","model":"gpt-5.4","effort":"low","confirm":true}`)
			case 1:
				_ = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine/cancel", `{}`)
			default:
				_ = srv.superState(t.Context())
			}
		}(i)
	}
	wg.Wait()

	waitRouterFilesSettled(t, sp.dir)
}

func TestQueuedEngineSwitchDrainsStaleRouterWithoutLosingReports(t *testing.T) {
	overrideDreamTestTimings(t)
	promptPasteEnterDelay = 0
	ctx := t.Context()
	srv, sp, mock, _ := newRouterAckTestEnv(t, "claude", "working", "· Thinking…", false)
	t.Setenv("CODEX_HOME", filepath.Join(sp.dir, ".codex"))
	srv.token = "handover-test-tok"
	srv.engineLookup = engineTestLookup("claude", "codex")
	sp.st.Settings.AskPermissions = true
	mock.promptErr = &HerdrError{Code: "agent_blocked", Message: "agent is working"}
	now := time.Now()
	sp.nowFn = func() time.Time { return now }
	worker := &Worker{Name: "worker", Thread: mainThread, Status: workerStatusIdle}
	sp.st.Workers[worker.Name] = worker
	if err := sp.Report(worker.Name, "report before engine switch"); err != nil {
		t.Fatal(err)
	}
	before := sp.st.Triggers[len(sp.st.Triggers)-1]
	rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/engine", `{"kind":"codex","confirm":true}`)
	if rec.Code != http.StatusAccepted || decodeEngineBody(t, rec)["queued"] != true {
		t.Fatalf("busy switch request: got %d %s, want queued", rec.Code, rec.Body.String())
	}
	sp.tickRouter(ctx)
	if sp.pendingEngineSwitch == nil || sp.handover != nil || mock.promptCount() != 0 || before.Status != "queued" {
		t.Fatal("a genuinely busy router must keep the switch and worker report queued")
	}

	mock.setStatusScreen("working", "❯ \n  ? for shortcuts")
	now = now.Add(routerStaleObserveWindow)
	sp.tickRouter(ctx)
	now = now.Add(max(routerStaleScreenSettle, routerStaleReadInterval))
	sp.tickRouter(ctx)
	if sp.pendingEngineSwitch != nil || sp.handover == nil || sp.st.Settings.RouterKind != "codex" {
		t.Fatalf("stale router did not start the switch: stale=%v pending=%+v handover=%+v kind=%q",
			sp.routerStaleWorking, sp.pendingEngineSwitch, sp.handover, sp.st.Settings.RouterKind)
	}
	if len(mock.pastes) != 1 || mock.enterCount() != 1 || mock.pastes[0].pane != mock.pane.paneID ||
		!strings.Contains(mock.pastes[0].text, "[calico] Handover.") || before.Status != "queued" {
		t.Fatal("the old pane must receive only the handover prompt while the report stays queued")
	}
	if err := sp.Report(worker.Name, "report during handover"); err != nil {
		t.Fatal(err)
	}
	during := sp.st.Triggers[len(sp.st.Triggers)-1]
	sp.tickRouter(ctx)
	if before.Status != "queued" || during.Status != "queued" || mock.promptCount() != 1 {
		t.Fatal("reports must stay queued while the old pane is handing over")
	}

	// Herdr exposes a new canonical pane after relaunch. Router reconciliation
	// must clear the old marker and deliver the queued reports to this pane.
	mock.mu.Lock()
	mock.pane.paneID, mock.pane.wsID, mock.pane.kind, mock.pane.status = "r2:p1", "r2", "codex", "idle"
	mock.pane.screen, mock.promptErr = "› \n  ? for shortcuts", nil
	mock.mu.Unlock()
	sp.tickRouter(ctx)
	if sp.handover != nil || before.Status != "delivered" || during.Status != "delivered" || mock.promptCount() != 2 {
		t.Fatalf("after switch: handover=%+v reports=%s/%s prompts=%d", sp.handover, before.Status, during.Status, mock.promptCount())
	}
	prompt := mock.prompts[1]
	if prompt.target != "r2:p1" || strings.Count(prompt.text, "#"+before.ID+" ·") != 1 || strings.Count(prompt.text, "#"+during.ID+" ·") != 1 {
		t.Fatalf("new engine did not receive each report once: %+v", prompt)
	}
}

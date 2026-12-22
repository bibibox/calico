package calico

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCLIOpsRegistrationHelpAndSecurityRedLines(t *testing.T) {
	t.Parallel()

	for _, cmd := range []string{"pin", "dismiss", "quota", "engines", "rename"} {
		if cliCommands[cmd] == nil {
			t.Fatalf("cliCommands[%q] is nil", cmd)
		}
		if !strings.Contains(serveUsageHeader, "|"+cmd+"|") && !strings.Contains(serveUsageHeader, "|"+cmd+" ") {
			t.Fatalf("serveUsageHeader missing %q in summary line:\n%s", cmd, serveUsageHeader)
		}
	}
	for _, want := range []string{
		"calico pin ",
		"calico dismiss ",
		"calico quota ",
		"calico engines ",
		"calico rename ",
	} {
		if !strings.Contains(serveUsageHeader, want) {
			t.Fatalf("serveUsageHeader missing %q:\n%s", want, serveUsageHeader)
		}
	}

	// Security red line: sensitive write domains must NEVER be exposed as CLI commands.
	for _, forbidden := range []string{
		"settings", "config", "permissions", "permission", "model", "models",
		"token", "tokens", "credentials", "secret", "secrets",
		"allowlist", "whitelist", "engine",
	} {
		if cliCommands[forbidden] != nil {
			t.Fatalf("sensitive command %q must not be registered in cliCommands", forbidden)
		}
	}
}

func TestSuperPinsEndpointAndAuthBoundaries(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "cli-ops-auth")
	// Use a fresh in-memory quota manager for this authorization test so
	// no background refresh writes race with TempDir cleanup.
	hub.srv.quota = newQuotaManager(hub.dir, "")
	hub.srv.quota.fetchedAt = time.Now()
	hub.srv.quota.tokenUsage = nil
	h := hub.srv.Routes()
	ownerAuth := "Bearer " + hub.token

	code, _ := hub.srv.auths.newCode("machine")
	machineDev, machineToken, err := hub.srv.auths.redeem(code, "machine", "mac-node", "darwin")
	if err != nil {
		t.Fatal(err)
	}
	machineAuth := "Bearer " + machineToken

	// Empty GET /api/super/pins returns non-null arrays and supports ETag 304.
	rEmpty := doJSONReq(t, h, http.MethodGet, "/api/super/pins", nil, ownerAuth)
	if rEmpty.Code != http.StatusOK {
		t.Fatalf("GET /api/super/pins empty: HTTP %d %s", rEmpty.Code, rEmpty.Body)
	}
	etag := rEmpty.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag header on GET /api/super/pins")
	}
	var emptyView superPinsView
	if err := json.Unmarshal(rEmpty.Body.Bytes(), &emptyView); err != nil {
		t.Fatalf("decode empty pins: %v", err)
	}
	if emptyView.Pinned == nil || emptyView.PinnedTopics == nil || emptyView.Pending == nil {
		t.Fatalf("expected non-null empty arrays, got %+v", emptyView)
	}

	req304 := httptest.NewRequest(http.MethodGet, "/api/super/pins", nil)
	req304.Header.Set("Authorization", ownerAuth)
	req304.Header.Set("If-None-Match", etag)
	rec304 := httptest.NewRecorder()
	h.ServeHTTP(rec304, req304)
	if rec304.Code != http.StatusNotModified {
		t.Fatalf("expected 304 on matching ETag, got %d", rec304.Code)
	}

	// Populate one pinned message, one pinned topic, and one pending reminder.
	now := time.Now()
	hub.sup.mu.Lock()
	hub.sup.st.Entries = append(hub.sup.st.Entries,
		&Entry{ID: "e1", At: now, Role: "calico", Thread: mainThread, Topic: "Release", Text: "Ship v0.5"},
		&Entry{ID: "e2", At: now, Role: "calico", Thread: mainThread, Topic: "Review", Text: "Pick an option", Options: []string{"Go", "Wait"}},
	)
	hub.sup.st.PendingIDs = append(hub.sup.st.PendingIDs, "e2")
	hub.sup.mu.Unlock()

	if err := hub.sup.Pin("e1", true); err != nil {
		t.Fatalf("Pin(e1): %v", err)
	}
	wantPin := true
	if _, _, err := hub.sup.PinTopic("Release", &wantPin); err != nil {
		t.Fatalf("PinTopic(Release): %v", err)
	}

	// Paired machine can read safe read-only endpoints.
	for _, path := range []string{"/api/super/pins", "/api/super/engines", "/api/identity", "/api/quota"} {
		r := doJSONReq(t, h, http.MethodGet, path, nil, machineAuth)
		if r.Code != http.StatusOK {
			t.Fatalf("machine GET %s: HTTP %d %s", path, r.Code, r.Body)
		}
	}

	// Verify /api/super/pins content via machine token too.
	rPins := doJSONReq(t, h, http.MethodGet, "/api/super/pins", nil, machineAuth)
	var view superPinsView
	if err := json.Unmarshal(rPins.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode pins: %v", err)
	}
	if len(view.Pinned) != 1 || view.Pinned[0].ID != "e1" {
		t.Fatalf("pinned = %+v, want [e1]", view.Pinned)
	}
	if len(view.PinnedTopics) != 1 || view.PinnedTopics[0] != "Release" {
		t.Fatalf("pinned_topics = %+v, want [Release]", view.PinnedTopics)
	}
	if len(view.Pending) != 1 || view.Pending[0].ID != "e2" {
		t.Fatalf("pending = %+v, want [e2]", view.Pending)
	}

	// Owner-only mutations remain strictly blocked (401) for paired machine tokens.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/super/pin", map[string]any{"id": "e1", "pinned": false}},
		{http.MethodPost, "/api/super/topics/pin", map[string]any{"topic": "Release", "pinned": false}},
		{http.MethodPost, "/api/super/dismiss", map[string]any{"id": "e2"}},
		{http.MethodPost, "/api/super/dismiss-all", map[string]any{}},
		{http.MethodPost, "/api/identity", map[string]any{"assistant_name": "Rogue"}},
		{http.MethodPost, "/api/machine/rename", map[string]any{"id": "", "alias": "Rogue"}},
		{http.MethodPost, "/api/devices/" + machineDev.ID + "/rename", map[string]any{"alias": "Rogue"}},
		{http.MethodGet, "/api/devices", nil},
		{http.MethodPost, "/api/super/settings", map[string]any{}},
	} {
		r := doJSONReq(t, h, tc.method, tc.path, tc.body, machineAuth)
		if r.Code != http.StatusUnauthorized {
			t.Fatalf("machine %s %s: HTTP %d %s (want 401)", tc.method, tc.path, r.Code, r.Body)
		}
	}
}

func makeTestHubCaller(t *testing.T, srv *Server, token string) (cliAPICaller, cliAPITimeoutCaller) {
	t.Helper()
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)
	doCall := func(method, path string, body any, timeout time.Duration) ([]byte, error) {
		var rd io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				return nil, err
			}
			rd = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, ts.URL+path, rd)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		client := &http.Client{Timeout: timeout}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		out, err := io.ReadAll(resp.Body)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 300 {
			return nil, cliHubResponseError(resp, out)
		}
		return out, nil
	}
	return func(method, path string, body any) ([]byte, error) {
		return doCall(method, path, body, 10*time.Second)
	}, doCall
}

func TestCLPinAndDismissEndToEnd(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "cli-pin-e2e")
	now := time.Now()
	hub.sup.mu.Lock()
	hub.sup.st.Entries = append(hub.sup.st.Entries,
		&Entry{ID: "m1", At: now, Role: "calico", Thread: mainThread, Topic: "Deploy", Text: "Checklist ready"},
		&Entry{ID: "m2", At: now, Role: "calico", Thread: mainThread, Topic: "Deploy", Text: "Approve deploy?", Options: []string{"Yes", "No"}},
		&Entry{ID: "m3", At: now, Role: "calico", Thread: mainThread, Topic: "Ops", Text: "Check logs", Check: true},
	)
	hub.sup.st.PendingIDs = append(hub.sup.st.PendingIDs, "m2", "m3")
	hub.sup.mu.Unlock()

	call, _ := makeTestHubCaller(t, hub.srv, hub.token)

	// Help output.
	var out, errOut bytes.Buffer
	if err := runPinCLI([]string{"--help"}, call, &out, &errOut); err != nil {
		t.Fatalf("pin --help: %v", err)
	}
	if !strings.Contains(out.String(), "calico pin") || !strings.Contains(out.String(), "dismiss") {
		t.Fatalf("unexpected pin --help output:\n%s", out.String())
	}

	// Pin message m1.
	out.Reset()
	if err := runPinCLI([]string{"m1"}, call, &out, &errOut); err != nil {
		t.Fatalf("pin m1: %v", err)
	}
	if !strings.Contains(out.String(), "pinned message: m1") {
		t.Fatalf("unexpected output: %q", out.String())
	}

	// Pin topic "Deploy".
	out.Reset()
	if err := runPinCLI([]string{"--topic", "Deploy"}, call, &out, &errOut); err != nil {
		t.Fatalf("pin --topic Deploy: %v", err)
	}
	if !strings.Contains(out.String(), "pinned topic: Deploy") {
		t.Fatalf("unexpected output: %q", out.String())
	}

	// List pins & pending.
	out.Reset()
	if err := runPinCLI([]string{"ls"}, call, &out, &errOut); err != nil {
		t.Fatalf("pin ls: %v", err)
	}
	txt := out.String()
	for _, want := range []string{"Pinned messages (1):", "m1", "Pinned topics (1):", "- Deploy", "Pending reminders (2):", "m2", "m3"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("pin ls missing %q:\n%s", want, txt)
		}
	}

	// Toggle topic off via `pin topic --toggle`.
	out.Reset()
	if err := runPinCLI([]string{"topic", "--toggle", "Deploy"}, call, &out, &errOut); err != nil {
		t.Fatalf("pin topic --toggle Deploy: %v", err)
	}
	if !strings.Contains(out.String(), "unpinned topic: Deploy") {
		t.Fatalf("unexpected toggle output: %q", out.String())
	}

	// Unpin message m1 via `pin --off m1`.
	out.Reset()
	if err := runPinCLI([]string{"--off", "m1"}, call, &out, &errOut); err != nil {
		t.Fatalf("pin --off m1: %v", err)
	}
	if !strings.Contains(out.String(), "unpinned message: m1") {
		t.Fatalf("unexpected unpin output: %q", out.String())
	}

	// Dismiss single reminder m2 via `calico pin dismiss m2`.
	out.Reset()
	if err := runPinCLI([]string{"dismiss", "m2"}, call, &out, &errOut); err != nil {
		t.Fatalf("pin dismiss m2: %v", err)
	}
	if !strings.Contains(out.String(), "dismissed reminder: m2") {
		t.Fatalf("unexpected dismiss output: %q", out.String())
	}

	// Dismiss remaining reminders via top-level `calico dismiss --all`.
	out.Reset()
	if err := runDismissCLI([]string{"--all"}, call, &out, &errOut); err != nil {
		t.Fatalf("dismiss --all: %v", err)
	}
	if !strings.Contains(out.String(), "dismissed 1 reminder: m3") {
		t.Fatalf("unexpected dismiss --all output: %q", out.String())
	}

	// Verify list is now completely empty.
	out.Reset()
	if err := runPinCLI([]string{"ls", "--json"}, call, &out, &errOut); err != nil {
		t.Fatalf("pin ls --json: %v", err)
	}
	var finalView superPinsView
	if err := json.Unmarshal(out.Bytes(), &finalView); err != nil {
		t.Fatalf("decode final json: %v", err)
	}
	if len(finalView.Pinned) != 0 || len(finalView.PinnedTopics) != 0 || len(finalView.Pending) != 0 {
		t.Fatalf("expected all pins/pending cleared, got %+v", finalView)
	}

	// Validation errors.
	if err := runPinCLI([]string{"--toggle", "m1"}, call, &out, &errOut); err == nil {
		t.Fatal("expected error for --toggle without --topic")
	}
	if err := runPinCLI([]string{"--topic", "--toggle", "--off", "Deploy"}, call, &out, &errOut); err == nil {
		t.Fatal("expected error for --toggle with --off")
	}
	if err := runDismissCLI([]string{"--all", "m2"}, call, &out, &errOut); err == nil {
		t.Fatal("expected error for --all combined with explicit ids")
	}
}

func TestCLIQuotaReadOnly(t *testing.T) {
	t.Parallel()
	resetAt := "2026-12-11T06:00:00Z"
	sampleSnap := QuotaSnapshot{
		UpdatedAt: "2026-12-11T01:00:00Z",
		Agents: []AgentQuota{
			{
				Kind:   "codex",
				Name:   "Codex",
				Plan:   "pro",
				Status: "ok",
				Source: "app-server",
				Pools: []QuotaPool{{
					Windows: []QuotaWindow{
						{ID: "5h", Label: "5h window", RemainingPct: 82, ResetsAt: &resetAt},
					},
				}},
			},
			{
				Kind:   "agy",
				Name:   "Antigravity",
				Status: "ok",
				Pools: []QuotaPool{{
					Group:  "Gemini",
					Models: []string{"gemini-4-neon"},
					Windows: []QuotaWindow{
						{ID: "rolling", Label: "5h", RemainingPct: 65, Enforcing: true},
					},
				}},
				Note: "healthy",
			},
		},
		TokenUsage: &QuotaTokenUsage{TodayTokens: 125_400, WeekTokens: 2_340_000},
	}

	var gotMethod, gotPath string
	var gotTimeout time.Duration
	stubCall := func(method, path string, body any, timeout time.Duration) ([]byte, error) {
		gotMethod, gotPath, gotTimeout = method, path, timeout
		if body != nil {
			t.Fatalf("quota must never send a request body, got %#v", body)
		}
		if strings.Contains(path, "machine=all") {
			multi := QuotaSnapshot{
				Machines: []MachineQuota{
					{Machine: "", Name: "devbox", Local: true, Online: true, Agents: sampleSnap.Agents, TokenUsage: sampleSnap.TokenUsage},
					{Machine: "mac-1", Name: "Mac Studio", Online: false, Error: "offline", Agents: []AgentQuota{}},
				},
			}
			return json.Marshal(multi)
		}
		return json.Marshal(sampleSnap)
	}

	// --help
	var out, errOut bytes.Buffer
	if err := runQuotaCLI([]string{"--help"}, stubCall, &out, &errOut); err != nil {
		t.Fatalf("quota --help: %v", err)
	}
	if !strings.Contains(out.String(), "strictly read-only") {
		t.Fatalf("quota --help missing read-only note:\n%s", out.String())
	}

	// Default local call.
	out.Reset()
	if err := runQuotaCLI(nil, stubCall, &out, &errOut); err != nil {
		t.Fatalf("quota: %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/api/quota" {
		t.Fatalf("call = %s %s, want GET /api/quota", gotMethod, gotPath)
	}
	for _, want := range []string{"Codex  [ok · plan=pro · source=app-server]", "82% remaining", "Antigravity (agy)", "65% remaining", "today 125.4K · week 2.34M"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("quota output missing %q:\n%s", want, out.String())
		}
	}

	// --agent antigravity alias + --sync + --json.
	out.Reset()
	if err := runQuotaCLI([]string{"--agent", "antigravity", "--sync", "--json"}, stubCall, &out, &errOut); err != nil {
		t.Fatalf("quota --agent antigravity --sync --json: %v", err)
	}
	if gotPath != "/api/quota?sync=1" || gotTimeout <= 30*time.Second {
		t.Fatalf("sync call path=%q timeout=%v", gotPath, gotTimeout)
	}
	var filtered QuotaSnapshot
	if err := json.Unmarshal(out.Bytes(), &filtered); err != nil {
		t.Fatalf("decode filtered json: %v", err)
	}
	if len(filtered.Agents) != 1 || filtered.Agents[0].Kind != "agy" {
		t.Fatalf("filtered agents = %+v, want [agy]", filtered.Agents)
	}

	// --all multi-machine formatting.
	out.Reset()
	if err := runQuotaCLI([]string{"--all"}, stubCall, &out, &errOut); err != nil {
		t.Fatalf("quota --all: %v", err)
	}
	if gotPath != "/api/quota?machine=all" {
		t.Fatalf("gotPath = %q, want /api/quota?machine=all", gotPath)
	}
	if !strings.Contains(out.String(), "=== devbox (local, online) ===") || !strings.Contains(out.String(), "=== Mac Studio (offline) ===") {
		t.Fatalf("unexpected multi-machine output:\n%s", out.String())
	}

	// --machine hub normalizes to local /api/quota.
	out.Reset()
	if err := runQuotaCLI([]string{"--machine", "hub"}, stubCall, &out, &errOut); err != nil {
		t.Fatalf("quota --machine hub: %v", err)
	}
	if gotPath != "/api/quota" {
		t.Fatalf("gotPath = %q, want /api/quota", gotPath)
	}

	// Rejects positional arguments / mutating attempts & conflicting flags.
	if err := runQuotaCLI([]string{"refresh"}, stubCall, &out, &errOut); err == nil {
		t.Fatal("expected read-only error for positional arg")
	}
	if err := runQuotaCLI([]string{"--all", "--machine", "mac-1"}, stubCall, &out, &errOut); err == nil {
		t.Fatal("expected error for --all with specific --machine")
	}
}

func TestCLIEnginesReadOnly(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "cli-engines-e2e")
	hub.srv.engineLookup = func(bin string) string {
		switch bin {
		case "claude":
			return "/usr/local/bin/claude"
		case "codex":
			return "/usr/local/bin/codex"
		default:
			return ""
		}
	}
	hub.sup.mu.Lock()
	hub.sup.st.Settings.RouterKind = "codex"
	hub.sup.mu.Unlock()

	call, _ := makeTestHubCaller(t, hub.srv, hub.token)

	// --help
	var out, errOut bytes.Buffer
	if err := runEnginesCLI([]string{"--help"}, call, &out, &errOut); err != nil {
		t.Fatalf("engines --help: %v", err)
	}
	if !strings.Contains(out.String(), "strictly read-only") {
		t.Fatalf("engines --help missing read-only statement:\n%s", out.String())
	}

	// Default list via real Hub /api/super/engines.
	out.Reset()
	if err := runEnginesCLI(nil, call, &out, &errOut); err != nil {
		t.Fatalf("engines: %v", err)
	}
	txt := out.String()
	if !strings.Contains(txt, "Active router engine: codex") || !strings.Contains(txt, "* codex") || !strings.Contains(txt, "claude") {
		t.Fatalf("unexpected engines output:\n%s", txt)
	}

	// JSON list.
	out.Reset()
	if err := runEnginesCLI([]string{"ls", "--json"}, call, &out, &errOut); err != nil {
		t.Fatalf("engines ls --json: %v", err)
	}
	var resp routerEnginesResponse
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode engines json: %v", err)
	}
	if resp.Current != "codex" || len(resp.Engines) != 2 {
		t.Fatalf("unexpected engines json: %+v", resp)
	}

	// `engines models <kind>` using stubbed response.
	var modelsPath string
	stubCall := func(method, path string, body any) ([]byte, error) {
		if method != http.MethodGet || body != nil {
			t.Fatalf("engines models must be read-only GET, got %s %s %#v", method, path, body)
		}
		modelsPath = path
		return json.Marshal(ModelInfo{
			Kind:          "codex",
			Default:       "gpt-5.4",
			DefaultEffort: "high",
			Efforts:       []string{"low", "medium", "high", "xhigh", "max"},
			Models: []ModelOpt{
				{ID: "gpt-5.4", Label: "GPT-5.4", ContextWindow: 400000},
				{ID: "gpt-5.4-mini", Note: "fast", Efforts: []string{"low", "medium"}},
			},
		})
	}
	out.Reset()
	if err := runEnginesCLI([]string{"models", "codex", "--refresh"}, stubCall, &out, &errOut); err != nil {
		t.Fatalf("engines models codex: %v", err)
	}
	if modelsPath != "/api/models?kind=codex&refresh=1" {
		t.Fatalf("modelsPath = %q", modelsPath)
	}
	for _, want := range []string{"Engine: codex", "Default model: gpt-5.4", "* gpt-5.4", "ctx=400k", "efforts=low/medium"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("models output missing %q:\n%s", want, out.String())
		}
	}

	// Rejects every mutating subcommand cleanly.
	for _, bad := range []string{"switch", "set", "use", "default", "override", "config"} {
		err := runEnginesCLI([]string{bad, "claude"}, stubCall, &out, &errOut)
		if err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("engines %s err = %v, want read-only rejection", bad, err)
		}
	}
}

func TestCLIRenameEndToEnd(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "cli-rename-e2e")

	// Pair one remote machine and one browser device.
	mCode, _ := hub.srv.auths.newCode("machine")
	machDev, _, err := hub.srv.auths.redeem(mCode, "machine", "macbook-pro", "darwin")
	if err != nil {
		t.Fatal(err)
	}
	bCode, _ := hub.srv.auths.newCode("browser")
	phoneDev, _, err := hub.srv.auths.redeem(bCode, "browser", "Safari on iPhone", "iOS")
	if err != nil {
		t.Fatal(err)
	}

	// Store a custom avatar beforehand to verify `calico rename assistant` preserves it.
	const tinyPNGDataURL = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO7Z0s0AAAAASUVORK5CYII="
	if err := hub.sup.saveKV(kvIdentityAvatar, tinyPNGDataURL); err != nil {
		t.Fatal(err)
	}

	call, _ := makeTestHubCaller(t, hub.srv, hub.token)
	var out, errOut bytes.Buffer

	// --help
	if err := runRenameCLI([]string{"--help"}, call, &out, &errOut); err != nil {
		t.Fatalf("rename --help: %v", err)
	}
	if !strings.Contains(out.String(), "never changes routing IDs") {
		t.Fatalf("rename --help missing safety boundary note:\n%s", out.String())
	}

	// Rename assistant (multi-word) & verify avatar stays intact.
	out.Reset()
	if err := runRenameCLI([]string{"assistant", "Mochi", "Calico"}, call, &out, &errOut); err != nil {
		t.Fatalf("rename assistant: %v", err)
	}
	if !strings.Contains(out.String(), `"Mochi Calico"`) {
		t.Fatalf("unexpected assistant rename output: %q", out.String())
	}
	ident := hub.srv.identityView()
	if ident.Name != "Mochi Calico" || ident.AssistantAvatar != tinyPNGDataURL {
		t.Fatalf("identity after rename = %+v, want Name='Mochi Calico' and preserved avatar", ident)
	}

	// Rename hub computer alias.
	out.Reset()
	if err := runRenameCLI([]string{"hub", "Main", "Devbox"}, call, &out, &errOut); err != nil {
		t.Fatalf("rename hub: %v", err)
	}
	if got := hub.srv.herdr.MachineAlias(""); got != "Main Devbox" {
		t.Fatalf("hub alias = %q, want 'Main Devbox'", got)
	}

	// Rename paired machine alias.
	out.Reset()
	if err := runRenameCLI([]string{"machine", machDev.ID, "Office Mac"}, call, &out, &errOut); err != nil {
		t.Fatalf("rename machine: %v", err)
	}
	if got := hub.srv.herdr.MachineAlias(machDev.ID); got != "Office Mac" {
		t.Fatalf("machine alias = %q, want 'Office Mac'", got)
	}

	// Rename paired browser device alias.
	out.Reset()
	if err := runRenameCLI([]string{"device", phoneDev.ID, "My iPhone"}, call, &out, &errOut); err != nil {
		t.Fatalf("rename device: %v", err)
	}
	if d := hub.srv.auths.get(phoneDev.ID); d == nil || d.Alias != "My iPhone" {
		t.Fatalf("device alias = %+v, want 'My iPhone'", d)
	}

	// `rename show` displays all updated names.
	out.Reset()
	if err := runRenameCLI([]string{"show"}, call, &out, &errOut); err != nil {
		t.Fatalf("rename show: %v", err)
	}
	showTxt := out.String()
	for _, want := range []string{"Assistant: Mochi Calico (custom)", "Hub:       Main Devbox", "Office Mac", "My iPhone"} {
		if !strings.Contains(showTxt, want) {
			t.Fatalf("rename show missing %q:\n%s", want, showTxt)
		}
	}

	// Clear aliases & assistant nickname cleanly.
	out.Reset()
	if err := runRenameCLI([]string{"assistant", "--clear"}, call, &out, &errOut); err != nil {
		t.Fatalf("rename assistant --clear: %v", err)
	}
	if ident := hub.srv.identityView(); ident.Name != DefaultAssistantName || ident.AssistantAvatar != tinyPNGDataURL {
		t.Fatalf("identity after clear = %+v", ident)
	}
	if err := runRenameCLI([]string{"hub", "--clear"}, call, &out, &errOut); err != nil {
		t.Fatalf("rename hub --clear: %v", err)
	}
	if err := runRenameCLI([]string{"device", "--clear", phoneDev.ID}, call, &out, &errOut); err != nil {
		t.Fatalf("rename device --clear: %v", err)
	}
	if hub.srv.herdr.MachineAlias("") != "" || hub.srv.auths.get(phoneDev.ID).Alias != "" {
		t.Fatalf("aliases not cleared")
	}

	// Validation guards.
	if err := runRenameCLI([]string{"assistant", strings.Repeat("a", MaxAssistantNameRunes+1)}, call, &out, &errOut); err == nil {
		t.Fatal("expected error for overly long assistant name")
	}
	if err := runRenameCLI([]string{"hub", strings.Repeat("b", MaxDeviceAliasRunes+1)}, call, &out, &errOut); err == nil {
		t.Fatal("expected error for overly long hub alias")
	}
	if err := runRenameCLI([]string{"hub", "--clear", "nope"}, call, &out, &errOut); err == nil {
		t.Fatal("expected error for --clear with alias")
	}
	if err := runRenameCLI([]string{"settings", "foo"}, call, &out, &errOut); err == nil {
		t.Fatal("expected error for unknown rename target")
	}
}

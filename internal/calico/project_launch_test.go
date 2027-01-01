package calico

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const projectLaunchAPI = "/api/super/project-sessions/new"

// projectLaunchTempDir is a temporary directory spelled as project links store it.
func projectLaunchTempDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return projectDirShortPath(d)
}

func projectLaunchBody(project, kind, title, machine, cwd string) map[string]any {
	return map[string]any{"project": project, "kind": kind, "title": title, "machine": machine, "cwd": cwd}
}

// withLaunch adds the new-session page's fields (model, effort, permission, prompt, early) to a body.
func withLaunch(body map[string]any, kv ...any) map[string]any {
	for i := 0; i+1 < len(kv); i += 2 {
		body[kv[i].(string)] = kv[i+1]
	}
	return body
}

type projectLaunchReply struct {
	PaneID  string `json:"pane_id"`
	SID     string `json:"sid"`
	Warning string `json:"warning"`
	Error   string `json:"error"`
}

func countProjectLaunches(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM project_launches`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestProjectLaunchRejectsBeforeStarting(t *testing.T) {
	base := projectLaunchTempDir(t)
	app, other := filepath.Join(base, "app"), filepath.Join(base, "other")
	swap, gone := filepath.Join(base, "swap"), filepath.Join(base, "gone")
	for _, d := range []string{app, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(app, swap); err != nil { // linked as a folder, since replaced by a link
		t.Fatal(err)
	}
	h := newTestAPIHub(t, "hub")
	h.srv.herdr.attach(&Machine{ID: "mac", Name: "mac", Home: "/Users/m"}) // known, offline
	db := h.srv.sup.db
	one, err1 := createHubProject(db, hubProjectRequest{Name: "One", Directories: []projectDirectory{{"", app}, {"", swap}, {"", gone}, {"mac", "/Users/m/app"}}})
	_, err2 := createHubProject(db, hubProjectRequest{Name: "Two", Directories: []projectDirectory{{"", other}}})
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		why  string
		body map[string]any
		code int
	}{
		{"shell", projectLaunchBody(one.ID, "shell", "t", "", app), 400},
		{"plugin engine", projectLaunchBody(one.ID, "gemini", "t", "", app), 400},
		{"long title", projectLaunchBody(one.ID, "claude", strings.Repeat("题", 41), "", app), 400},
		{"newline", projectLaunchBody(one.ID, "claude", "a\nb", "", app), 400},
		{"control", projectLaunchBody(one.ID, "claude", "a\x1bb", "", app), 400},
		{"bad model", withLaunch(projectLaunchBody(one.ID, "claude", "", "", app), "model", "a b"), 400},
		{"a flag as the model", withLaunch(projectLaunchBody(one.ID, "claude", "", "", app), "model", "--dangerously-skip-permissions"), 400},
		{"a flag as the effort", withLaunch(projectLaunchBody(one.ID, "agy", "", "", app), "effort", "--dangerously-skip-permissions"), 400},
		{"a flag as the model for a node", withLaunch(projectLaunchBody(one.ID, "claude", "t", "mac", "/Users/m/app"), "model", "-x"), 400},
		{"another agent's mode", withLaunch(projectLaunchBody(one.ID, "codex", "", "", app), "permission", "plan"), 400},
		{"a flag as the mode", withLaunch(projectLaunchBody(one.ID, "claude", "", "", app), "permission", "--dangerously-skip-permissions"), 400},
		{"no modes there", withLaunch(projectLaunchBody(one.ID, "windows-codex", "", "", app), "permission", "bypass"), 400},
		{"no directory on an offline node", projectLaunchBody(one.ID, "claude", "t", "mac", ""), 409},
		{"unknown project", projectLaunchBody("nope", "claude", "t", "", ""), 404},
		{"same path, other machine", projectLaunchBody(one.ID, "claude", "t", "mac", app), 409},
		{"node link on this machine", projectLaunchBody(one.ID, "claude", "t", "", "/Users/m/app"), 409},
		{"vanished", projectLaunchBody(one.ID, "codex", "t", "", gone), 409},
		{"swapped for a link", projectLaunchBody(one.ID, "codex", "t", "", swap), 409},
		{"offline", projectLaunchBody(one.ID, "codex", "t", "mac", "/Users/m/app"), 409},
	} {
		resp, raw := h.doOwner(http.MethodPost, projectLaunchAPI, tc.body)
		var r projectLaunchReply
		_ = json.Unmarshal(raw, &r)
		if resp.StatusCode != tc.code || r.Error == "" || r.PaneID != "" {
			t.Errorf("%s: %d %s, want %d with an error", tc.why, resp.StatusCode, raw, tc.code)
		}
	}
	if n := countProjectLaunches(t, db); n != 0 {
		t.Fatalf("%d launches recorded, want none", n)
	}
}

// fakeAgentBins makes the named agent CLIs findable for the test.
func fakeAgentBins(t *testing.T, names ...string) {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		prev, had := binCache.Load(n)
		binCache.Store(n, writeExecutable(t, dir, n, "#!/bin/sh\nexit 0\n"))
		t.Cleanup(func() {
			if had {
				binCache.Store(n, prev)
			} else {
				binCache.Delete(n)
			}
		})
	}
}

// fakeClaudeStdin runs the launcher in a shell that can find only this fake
// Claude. It reports its arguments before reading the real FIFO; the caller
// receives the input once the launch has sent its message or closed the pipe.
func fakeClaudeStdin(t *testing.T) func(*Server, map[string]any) ([]string, <-chan string, error) {
	t.Helper()
	bin := t.TempDir()
	t.Setenv("TMPDIR", bin) // clean up the FIFO directory: the fake runs no SessionStart hook
	named := "0"
	if runtime.GOOS == "darwin" { // the real one hangs on a FIFO that has a name, a link (claudeLaunchInput.start)
		named = "$(/usr/bin/stat -f %l /dev/fd/0)"
	}
	writeExecutable(t, bin, "claude", `#!/bin/sh
named=`+named+`
printf '%s\000' "$@"
echo
[ "$named" = 0 ] || echo "hangs on a named FIFO:"
exec /bin/cat
`)
	return func(s *Server, p map[string]any) ([]string, <-chan string, error) {
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", p["text"].(string))
		cmd.Dir, cmd.Env = bin, []string{"PATH=" + bin}
		out, err := cmd.StdoutPipe()
		if err != nil {
			return nil, nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, nil, err
		}
		r := bufio.NewReader(out)
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, nil, errors.Join(err, cmd.Wait())
		}
		input := make(chan string, 1)
		go func() {
			b, err := io.ReadAll(r)
			if err := errors.Join(err, cmd.Wait()); err != nil {
				t.Errorf("reading Claude stdin: %v", err)
			}
			if s != nil && len(b) != 0 {
				s.claudeTold(claudeRequest{Pane: p["pane_id"].(string), Event: "UserPromptSubmit"})
			}
			input <- string(b)
		}()
		return strings.Split(strings.TrimSuffix(line, "\x00\n"), "\x00"), input, nil
	}
}

func fakeClaudeAgent(id string) map[string]any {
	return map[string]any{"agent": map[string]any{"agent": "claude", "agent_session": map[string]string{"kind": "id", "value": id}}}
}

// TestProjectLaunchLocal starts sessions on the hub's own machine as the
// new-session page does: any agent by its alias, with its model, effort and a
// whitelisted mode that never writes folder trust, the first message typed in
// once, filed by hand only where the directory would not give the project,
// and the model kept for next time only by sessions whose first message went in.
func TestProjectLaunchLocal(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir()) // no shared Codex daemon to join
	fakeAgentBins(t, "claude", "codex", "agy")
	h := newTestAPIHub(t, "hub")
	db := h.srv.sup.db
	base := projectLaunchTempDir(t)
	app, other := filepath.Join(base, "app"), filepath.Join(base, "other")
	for _, d := range []string{app, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	one, err := createHubProject(db, hubProjectRequest{Name: "One", Directories: []projectDirectory{{"", app}}})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var panes int
	var prompts []string
	claude := fakeClaudeStdin(t)
	var input <-chan string
	var launchDir string
	started, failPrompt := map[string][]string{}, false
	startFakeHerdrSocket(t, filepath.Join(h.dir, "herdr.sock"), func(method string, p map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "workspace.create":
			env, _ := p["env"].(map[string]any)
			launchDir, _ = env[claudeToolDirEnv].(string)
			panes++
			ws := "w" + string(rune('0'+panes))
			return map[string]any{"workspace": map[string]any{"workspace_id": ws}, "root_pane": map[string]any{"pane_id": ws + ":p1"}}, nil, false
		case "agent.start":
			args, _ := p["args"].([]any)
			for _, a := range args {
				started[p["pane_id"].(string)] = append(started[p["pane_id"].(string)], a.(string))
			}
		case "pane.send_input":
			args, stdin, err := claude(h.srv, p)
			if err != nil {
				return nil, &HerdrError{Code: "failed", Message: err.Error()}, false
			}
			started[p["pane_id"].(string)], input = args, stdin
		case "agent.rename":
			if input != nil { // stdin is open, before EOF can start SessionStart
				if files, err := os.ReadDir(launchDir); err != nil || len(files) != 0 {
					t.Errorf("expected an empty directory for the MCP hook, found %v (%v)", files, err)
				}
			}
		case "agent.get":
			if id := claudeSessionArg(started[p["target"].(string)]); id != "" {
				return fakeClaudeAgent(id), nil, false
			}
		case "pane.read": // No AGY input box here: send it through agent.prompt.
			return nil, &HerdrError{Code: "unavailable", Message: "no screen"}, false
		case "agent.prompt":
			if failPrompt {
				return nil, &HerdrError{Code: "input_gone", Message: "输入框不见了"}, false
			}
			prompts = append(prompts, p["text"].(string))
		}
		return map[string]any{}, nil, false
	})
	post := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		resp, raw := h.doOwner(http.MethodPost, projectLaunchAPI, body)
		var r map[string]any
		_ = json.Unmarshal(raw, &r)
		return resp.StatusCode, r
	}
	type row struct {
		kind, cwd, project string
		manual             bool
	}
	recorded := func(pane string) row {
		t.Helper()
		var r row
		if err := db.QueryRow(`SELECT kind, cwd, project, manual FROM project_launches WHERE pane = ?`, pane).Scan(&r.kind, &r.cwd, &r.project, &r.manual); err != nil {
			t.Fatalf("launch in %s: %v", pane, err)
		}
		return r
	}
	argsOf := func(pane string) []string {
		mu.Lock()
		defer mu.Unlock()
		return started[pane]
	}
	sentTexts := func() []string {
		mu.Lock()
		defer mu.Unlock()
		if input != nil {
			prompts, input = append(prompts, <-input), nil
		}
		return slices.Clone(prompts)
	}
	has := func(args []string, want ...string) bool {
		for i := range args {
			if slices.Equal(args[i:min(i+len(want), len(args))], want) {
				return true
			}
		}
		return false
	}

	// Claude Code in the project's own directory, in plan mode: filed by that directory.
	code, r := post(withLaunch(projectLaunchBody(one.ID, "claude", "", "", app), "model", "opus", "effort", "high", "permission", "plan", "prompt", " 修复登录 "))
	pane, _ := r["pane_id"].(string)
	if args := argsOf(pane); code != http.StatusOK || r["sent"] != true || !has(args, "--model", "opus", "--effort", "high") ||
		!has(args, "--permission-mode", "plan") || slices.Contains(args, "--dangerously-skip-permissions") ||
		!strings.Contains(strings.Join(args, " "), "_tools wait") || strings.Contains(strings.Join(args, " "), "修复登录") {
		t.Fatalf("claude launch = %d %v, args %q", code, r, args)
	}
	if got := sentTexts(); !slices.Equal(got, []string{"修复登录"}) || recorded(pane) != (row{"claude", app, one.ID, false}) ||
		h.srv.herdr.Perm(pane) != "plan" || !h.srv.herdr.Born(pane) {
		t.Fatalf("prompts %q, recorded %+v, perm %q", got, recorded(pane), h.srv.herdr.Perm(pane))
	}

	// Antigravity by its alias, unclassified, bypassing in another directory: no folder
	// trust is written, and the session goes by its directory.
	code, r = post(withLaunch(projectLaunchBody("", "antigravity", "", "", other), "permission", "bypass", "prompt", "看日志"))
	pane, _ = r["pane_id"].(string)
	if code != http.StatusOK || !has(argsOf(pane), "--dangerously-skip-permissions") || recorded(pane) != (row{"agy", other, "", false}) {
		t.Fatalf("agy launch = %d %v, args %q", code, r, argsOf(pane))
	}
	if _, err := os.Stat(agySettings(h.dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a bypass picked for one launch trusted the folder: %v", err)
	}

	// Codex picked for the project in a directory it does not link: filed by hand. Its
	// first message not in: still the pane (202, sent false), never started again, and
	// the model Codex last started with here stays.
	if err := rememberLaunchModel(db, "", "codex", "gpt-5.2", "high"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	failPrompt = true
	mu.Unlock()
	code, r = post(withLaunch(projectLaunchBody(one.ID, "codex", "", "", other), "model", "gpt-5.5", "effort", "low", "permission", "full-access", "prompt", "跑测试"))
	pane, _ = r["pane_id"].(string)
	if w, _ := r["warning"].(string); code != http.StatusAccepted || r["sent"] != false || !strings.Contains(w, "第一个任务发送失败") ||
		!has(argsOf(pane), "--sandbox", "danger-full-access", "--ask-for-approval", "never") || recorded(pane) != (row{"codex", other, one.ID, true}) {
		t.Fatalf("codex launch = %d %v, args %q", code, r, argsOf(pane))
	}
	mu.Lock()
	failPrompt = false
	mu.Unlock()

	// Early, as for a local Claude Code: the pane first, then how it went. No directory: a new folder of its
	// own (newScratchDir), named in the first line too, filed by hand.
	resp, raw := h.doOwner(http.MethodPost, projectLaunchAPI, withLaunch(projectLaunchBody("", "claude", "", "", ""), "prompt", "你好", "early", true))
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var first, last map[string]any
	if len(lines) == 2 {
		_ = json.Unmarshal([]byte(lines[0]), &first)
		_ = json.Unmarshal([]byte(lines[1]), &last)
	}
	if pane, _ = first["pane_id"].(string); !strings.Contains(resp.Header.Get("Content-Type"), "ndjson") || first["starting"] != true ||
		last["pane_id"] != pane || last["sent"] != true || h.srv.herdr.Perm(pane) != "" {
		t.Fatalf("early launch: %s", raw)
	}
	if got := sentTexts(); !slices.Equal(got, []string{"修复登录", "看日志", "你好"}) {
		t.Fatalf("first messages: %q", got)
	}
	scratch := filepath.Join(h.dir, "Documents", "Calico", time.Now().Format(time.DateOnly), "new-chat")
	if got := recorded(pane); got != (row{"claude", scratch, "", true}) || !isDir(scratch) || first["cwd"] != scratch {
		t.Fatalf("no directory: recorded %+v, first line %v, want a new %s", got, first, scratch)
	}
	// Its sid from the first line on, the pane bound to it and the launch recorded with it.
	var recordedSID string
	if err := db.QueryRow(`SELECT sid FROM project_launches WHERE pane = ?`, pane).Scan(&recordedSID); err != nil ||
		first["sid"] == nil || last["sid"] != first["sid"] || recordedSID != first["sid"] || paneSID(t, db, pane) != recordedSID {
		t.Fatalf("early launch's sid: %s; recorded %q (%v)", raw, recordedSID, err)
	}

	// A directory goes as written for this machine: "~" is home, linked as home is to a project and filed by it,
	// unchecked; with no home known, nothing reads "~" and nothing starts.
	homeProject, err := createHubProject(db, hubProjectRequest{Name: "Home", Directories: []projectDirectory{{"", h.dir}}})
	if err != nil {
		t.Fatal(err)
	}
	code, r = post(projectLaunchBody(homeProject.ID, "claude", "", "", "~"))
	if pane, _ = r["pane_id"].(string); code != http.StatusOK || recorded(pane) != (row{"claude", h.dir, homeProject.ID, false}) {
		t.Fatalf("home launch = %d %v, recorded %+v", code, r, recorded(pane))
	}
	n := countProjectLaunches(t, db)
	h.srv.home = ""
	code, r = post(projectLaunchBody("", "claude", "", "", "~"))
	h.srv.home = h.dir
	if code != http.StatusBadRequest || countProjectLaunches(t, db) != n {
		t.Fatalf("~ with no home = %d %v", code, r)
	}

	// A refusal changes nothing; each agent keeps the model of its last session here whose first message went in.
	if code, _ := post(withLaunch(projectLaunchBody(one.ID, "claude", "", "", app), "model", "sonnet", "permission", "--yolo", "prompt", "x")); code != http.StatusBadRequest {
		t.Fatalf("unknown mode: %d", code)
	}
	resp, raw = h.doOwner(http.MethodGet, "/api/super/launch-prefs", nil)
	var prefs struct {
		Models  []launchModel `json:"models"`
		Actions map[string]map[string]struct {
			Permissions []string `json:"permissions"`
		} `json:"actions"`
		Permissions json.RawMessage `json:"permissions"` // each agent's modes are its actions' alone
	}
	if err := json.Unmarshal(raw, &prefs); err != nil || resp.StatusCode != http.StatusOK || len(prefs.Models) != 3 ||
		!hasLaunchModel(prefs.Models, "", "claude", "", "") || !hasLaunchModel(prefs.Models, "", "agy", "", "") ||
		!hasLaunchModel(prefs.Models, "", "codex", "gpt-5.2", "high") || prefs.Permissions != nil ||
		!slices.Equal(prefs.Actions[""]["claude"].Permissions, []string{"default", "acceptEdits", "plan", "auto", "bypassPermissions"}) ||
		!slices.Equal(prefs.Actions[""]["agy"].Permissions, []string{"request-review", "auto", "bypass"}) {
		t.Fatalf("launch prefs = %d %s", resp.StatusCode, raw)
	}

	// The page starts with the agent used last: first here. One kept before the time was goes after them all.
	for kind, v := range map[string]string{"agy": `["gemini",""]`, "claude": `["","","1700000000001"]`, "codex": `["gpt","low","1700000000000"]`} {
		if _, err := db.Exec(`UPDATE kv SET v=? WHERE k=?`, v, launchModelPrefix+"\n"+kind); err != nil {
			t.Fatal(err)
		}
	}
	want := []launchModel{{"", "claude", "", "", "1700000000001"}, {"", "codex", "gpt", "low", "1700000000000"}, {"", "agy", "gemini", "", ""}}
	if got, err := loadLaunchModels(db); err != nil || !slices.Equal(got, want) {
		t.Fatalf("last used first: %v %v", got, err)
	}
	if err := rememberLaunchModel(db, "", "agy", "", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := loadLaunchModels(db); len(got) != 3 || got[0].Kind != "agy" || got[0].At == "" {
		t.Fatalf("used again: %v", got)
	}
}

func TestLaunchPrefsLocalCatalog(t *testing.T) {
	h := newTestAPIHub(t, "hub")
	if err := rememberLaunchModel(h.srv.sup.db, "", "codex", "gpt", "high"); err != nil {
		t.Fatal(err)
	}
	modelCache.Lock()
	prev, had := modelCache.m["codex"]
	modelCache.Unlock()
	t.Cleanup(func() {
		modelCache.Lock()
		defer modelCache.Unlock()
		if had {
			modelCache.m["codex"] = prev
		} else {
			delete(modelCache.m, "codex")
		}
	})
	for _, age := range []time.Duration{0, modelCacheTTL + time.Second} {
		modelCache.Lock()
		modelCache.m["codex"] = modelMark{at: time.Now().Add(-age), info: &ModelInfo{Kind: "codex", Models: []ModelOpt{{ID: "gpt"}}}}
		modelCache.Unlock()
		resp, raw := h.doOwner(http.MethodGet, "/api/super/launch-prefs", nil)
		var prefs struct{ Info *ModelInfo }
		if resp.StatusCode != 200 || json.Unmarshal(raw, &prefs) != nil || (prefs.Info != nil) != (age == 0) ||
			(prefs.Info != nil && (prefs.Info.Kind != "codex" || len(prefs.Info.Models) != 1 || prefs.Info.Models[0].ID != "gpt")) {
			t.Fatalf("catalog age %s: %s", age, raw)
		}
	}
}

// Whether models has that pick, at any time.
func hasLaunchModel(models []launchModel, machine, kind, model, effort string) bool {
	return slices.ContainsFunc(models, func(m launchModel) bool { return m.At != "" && m == launchModel{machine, kind, model, effort, m.At} })
}

// A node's own launchAgent takes a mode only from the whitelist, for a fresh
// start, and never trusts the folder for it; nor a flag for a model or effort.
func TestLaunchAgentPermission(t *testing.T) {
	home := t.TempDir()
	fakeAgentBins(t, "agy")
	var mu sync.Mutex
	var args []string
	var cwd string
	sock := filepath.Join(home, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, p map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "workspace.create":
			cwd, _ = p["cwd"].(string)
			return map[string]any{"workspace": map[string]any{"workspace_id": "w1"}, "root_pane": map[string]any{"pane_id": "w1:p1"}}, nil, false
		case "agent.start":
			args = nil
			list, _ := p["args"].([]any)
			for _, a := range list {
				args = append(args, a.(string))
			}
		}
		return map[string]any{}, nil, false
	})
	s := &Server{node: true, herdr: newHerdr(sock, "local", home), home: home, dataDir: filepath.Join(home, ".calico")}
	launch := func(body string) int {
		rec := httptest.NewRecorder()
		s.launchAgent(rec, httptest.NewRequest(http.MethodPost, "/api/agents", strings.NewReader(body)))
		return rec.Code
	}
	for _, body := range []string{
		`{"kind":"agy","cwd":"~","permission":"--yolo"}`,
		`{"kind":"agy","cwd":"~","permission":"bypassPermissions"}`,
		`{"kind":"agy","cwd":"~","permission":"bypass","args":["--conversation","c1"]}`,
		`{"kind":"agy","cwd":"~","model":"--dangerously-skip-permissions"}`,
		`{"kind":"agy","cwd":"~","effort":"--dangerously-skip-permissions"}`,
	} {
		if code := launch(body); code != http.StatusBadRequest {
			t.Fatalf("%s: %d, want refused", body, code)
		}
	}
	if _, err := os.Stat(agySettings(home)); args != nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused launch started %q or trusted the folder: %v", args, err)
	}
	if code := launch(`{"kind":"antigravity","cwd":"~","permission":"bypass"}`); code != http.StatusOK || !slices.Contains(args, "--dangerously-skip-permissions") || s.herdr.Perm("w1:p1") != "bypass" {
		t.Fatalf("bypass launch = %d, args %q, perm %q", code, args, s.herdr.Perm("w1:p1"))
	}
	if _, err := os.Stat(agySettings(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("trusted the folder: %v", err)
	}
	for mode, want := range map[string]string{"request-review": `--settings {"agentMode":"","toolPermission":"request-review"}`, "auto": "--mode auto"} {
		if code := launch(`{"kind":"agy","cwd":"~","permission":"` + mode + `"}`); code != http.StatusOK || !strings.Contains(strings.Join(args, " "), want) ||
			slices.Contains(args, "--dangerously-skip-permissions") || s.herdr.Perm("w1:p1") != mode {
			t.Fatalf("%s launch = %d, args %q, perm %q", mode, code, args, s.herdr.Perm("w1:p1"))
		}
	}
	// The pane id comes back for a start in the agent's own mode: the old mode goes.
	if code := launch(`{"kind":"agy","cwd":"~"}`); code != http.StatusOK || slices.Contains(args, "--dangerously-skip-permissions") || s.herdr.Perm("w1:p1") != "" {
		t.Fatalf("default launch = %d, args %q, perm %q", code, args, s.herdr.Perm("w1:p1"))
	}
	// No directory, from a Hub that asks for a new one: made here, under this node's home.
	want := filepath.Join(home, "Documents", "Calico", time.Now().Format(time.DateOnly), "fix-it")
	if code := launch(`{"kind":"agy","cwd":"","scratch":true,"prompt":"Fix it"}`); code != http.StatusOK || cwd != want || !isDir(want) {
		t.Fatalf("scratch launch = %d in %q, want a new %s", code, cwd, want)
	}
}

// TestProjectLaunchOnNode starts sessions through a fake node: it checks the
// linked directory there, then answers POST /api/agents by title ("" when the
// workspace goes by the session's own name).
func TestProjectLaunchOnNode(t *testing.T) {
	nodeHome := projectLaunchTempDir(t)
	app := filepath.Join(nodeHome, "app")
	if err := os.Mkdir(app, 0o755); err != nil {
		t.Fatal(err)
	}
	replies := map[string]struct {
		code int
		pane string
	}{"修复登录": {200, "w1:p1"}, "对话框": {202, "w2:p1"}, "坏了": {500, ""}, "无窗口": {200, ""}, "": {200, "w3:p1"}}
	bodies := make(chan map[string]any, 8)
	mux := http.NewServeMux()
	mux.Handle("/", (&Server{node: true, home: nodeHome}).NodeRoutes())
	mux.HandleFunc("POST /api/agents", func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies <- b
		label, _ := b["label"].(string)
		if label == b["name"] {
			label = ""
		}
		rep := replies[label]
		res := map[string]any{"pane_id": rep.pane, "error": "节点启动失败"}
		switch p, _ := b["prompt"].(string); p {
		case "":
		case "掉了": // up, the first message not in
			writeJSON(w, http.StatusAccepted, map[string]any{"pane_id": "w4:p1", "warning": "已启动，但第一个任务发送失败：x", "sent": false})
			return
		default:
			res["sent"] = true
		}
		writeJSON(w, rep.code, res)
	})
	node := httptest.NewServer(mux)
	t.Cleanup(node.Close)

	h := newTestAPIHub(t, "hub")
	noHerdr := func(context.Context) (net.Conn, error) { return nil, errors.New("no herdr in this test") }
	h.srv.herdr.attach(&Machine{ID: "mac", Name: "mac", Home: nodeHome, Online: true, conn: &herdrConn{dial: noHerdr}, client: projectDirTestClient(node)})
	one, err := createHubProject(h.srv.sup.db, hubProjectRequest{Name: "One", Directories: []projectDirectory{{"mac", app}}})
	if err != nil {
		t.Fatal(err)
	}
	post := func(kind, title string, code int) (projectLaunchReply, map[string]any) {
		t.Helper()
		resp, raw := h.doOwner(http.MethodPost, projectLaunchAPI, projectLaunchBody(one.ID, kind, title, "mac", app))
		var r projectLaunchReply
		_ = json.Unmarshal(raw, &r)
		if resp.StatusCode != code || (r.Error == "") != (code < 300) || (r.PaneID == "") != (code >= 300) || (r.Warning == "") != (code != 202) ||
			(r.SID == "") != (code >= 300) || r.SID != "" && paneSID(t, h.srv.sup.db, r.PaneID) != r.SID {
			t.Fatalf("%s: %d %s, want %d", title, resp.StatusCode, raw, code)
		}
		return r, <-bodies
	}
	type row struct {
		pane, kind, machine, cwd, title, project string
		manual                                   bool
	}
	recorded := func(name string) row {
		t.Helper()
		var r row
		err := h.srv.sup.db.QueryRow(`SELECT pane, kind, machine, cwd, title, project, manual FROM project_launches WHERE name = ?`, name).
			Scan(&r.pane, &r.kind, &r.machine, &r.cwd, &r.title, &r.project, &r.manual)
		if err != nil {
			t.Fatalf("launch %s: %v", name, err)
		}
		return r
	}

	// The node gets a fresh random name and the title as label only: no prompt, args or project.
	r, sent := post("codex", "  修复登录 ", http.StatusOK)
	name, _ := sent["name"].(string)
	if !regexp.MustCompile(`^ps-[a-z2-7]{12}$`).MatchString(name) || !nameRe.MatchString(name) ||
		sent["kind"] != "codex" || sent["label"] != "修复登录" || sent["cwd"] != app || sent["prompt"] != nil || sent["args"] != nil || sent["project"] != nil {
		t.Fatalf("node got %v", sent)
	}
	if r.PaneID != join("w1:p1", "mac") {
		t.Fatalf("pane %q, want the node's with its machine", r.PaneID)
	}
	if got, want := recorded(name), (row{r.PaneID, "codex", "mac", app, "修复登录", one.ID, false}); got != want {
		t.Fatalf("recorded %+v, want %+v", got, want)
	}

	// Up but on a dialog: the page goes to the pane, and it's recorded.
	r, sent = post("claude", "对话框", http.StatusAccepted)
	if name2, _ := sent["name"].(string); name2 == name || recorded(name2).pane != join("w2:p1", "mac") || r.PaneID != join("w2:p1", "mac") {
		t.Fatalf("dialog launch %+v as %q", r, name2)
	}

	// No title, as the page now sends: the workspace goes by its own unique name.
	r, sent = post("claude", "  ", http.StatusOK)
	if name3, _ := sent["name"].(string); name3 == name || sent["label"] != name3 || r.PaneID != join("w3:p1", "mac") ||
		recorded(name3) != (row{r.PaneID, "claude", "mac", app, "", one.ID, false}) {
		t.Fatalf("untitled launch %+v: node got %v", r, sent)
	}

	// A failed start, or one without a pane, records nothing.
	post("codex", "坏了", http.StatusBadGateway)
	post("codex", "无窗口", http.StatusBadGateway)
	if n := countProjectLaunches(t, h.srv.sup.db); n != 3 {
		t.Fatalf("%d launches recorded, want 3", n)
	}

	// The new-session page. A mode for a node too old to take one, another node's
	// plugin, or a flag for the model it would pass on, is refused before anything starts.
	db := h.srv.sup.db
	postNew := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		resp, raw := h.doOwner(http.MethodPost, projectLaunchAPI, body)
		var r map[string]any
		_ = json.Unmarshal(raw, &r)
		return resp.StatusCode, r
	}
	n := countProjectLaunches(t, db)
	if code, r := postNew(withLaunch(projectLaunchBody("", "codex", "", "mac", ""), "permission", "auto")); code != http.StatusConflict ||
		r["error"] != "这台电脑上的 Calico 版本较旧，还不能选权限模式，请先更新" {
		t.Fatalf("a mode for an old node: %d %v", code, r)
	}
	if code, _ := postNew(withLaunch(projectLaunchBody("", "codex", "", "mac", ""), "permission", "plan")); code != http.StatusBadRequest {
		t.Fatalf("a mode the agent has none of, on an old node: %d", code)
	}
	for _, body := range []map[string]any{
		withLaunch(projectLaunchBody("", "codex", "", "mac", ""), "permission", "auto", "prompt", "hi"),
		withLaunch(projectLaunchBody("", "their-acp", "", "mac", ""), "prompt", "hi"),
		withLaunch(projectLaunchBody("", "claude", "", "mac", ""), "model", "--dangerously-skip-permissions", "prompt", "hi"),
	} {
		if code, r := postNew(body); code < 400 || r["error"] == nil || countProjectLaunches(t, db) != n || len(bodies) != 0 {
			t.Fatalf("%v: %d %v, want refused before starting", body, code, r)
		}
	}
	h.srv.herdr.mu.Lock()
	h.srv.herdr.remote["mac"].LaunchPerm = true
	h.srv.herdr.remote["mac"].PluginAgents = []string{"my-acp"}
	h.srv.herdr.mu.Unlock()

	// It can now: the node gets the agent by its canonical kind, the mode, the first
	// message, the model, and, with no directory picked, a new folder to make for it.
	code, res := postNew(withLaunch(projectLaunchBody("", "Antigravity", "", "mac", ""), "permission", "bypass", "prompt", " 看看日志 ", "model", "gemini-x"))
	sent = <-bodies
	if code != http.StatusOK || res["sent"] != true || res["pane_id"] != join("w3:p1", "mac") ||
		sent["kind"] != "agy" || sent["permission"] != "bypass" || sent["prompt"] != "看看日志" || sent["cwd"] != "" || sent["scratch"] != true || sent["model"] != "gemini-x" {
		t.Fatalf("new-page launch = %d %v; node got %v", code, res, sent)
	}
	if got := recorded(sent["name"].(string)); got != (row{res["pane_id"].(string), "agy", "mac", "", "", "", true}) {
		t.Fatalf("recorded %+v", got)
	}
	// "~" is the node's home: no folder asked for, no check (an older node can't answer one), filed by it.
	code, res = postNew(projectLaunchBody("", "claude", "", "mac", "~"))
	sent = <-bodies
	if code != http.StatusOK || sent["cwd"] != nodeHome || sent["scratch"] != nil ||
		recorded(sent["name"].(string)) != (row{res["pane_id"].(string), "claude", "mac", nodeHome, "", "", false}) {
		t.Fatalf("home launch = %d %v; node got %v", code, res, sent)
	}
	// Its plugin, in a directory there: the first message not in comes back as such, the
	// pane still filed, its model not kept.
	code, res = postNew(withLaunch(projectLaunchBody(one.ID, "my-acp", "", "mac", app), "prompt", "掉了", "model", "acp-x"))
	sent = <-bodies
	if w, _ := res["warning"].(string); code != http.StatusAccepted || res["sent"] != false || !strings.Contains(w, "第一个任务发送失败") ||
		sent["kind"] != "my-acp" || recorded(sent["name"].(string)) != (row{join("w4:p1", "mac"), "my-acp", "mac", app, "", one.ID, false}) {
		t.Fatalf("unsent launch = %d %v; node got %v", code, res, sent)
	}
	if models, err := loadLaunchModels(db); err != nil || len(models) != 1 || !hasLaunchModel(models, "mac", "agy", "gemini-x", "") {
		t.Fatalf("remembered %v %v", models, err)
	}

	// Started but not recorded: still the pane, with a warning, so it isn't started again.
	if _, err := h.srv.sup.db.Exec(`DROP TABLE project_launches`); err != nil {
		t.Fatal(err)
	}
	if r, _ = post("codex", "修复登录", http.StatusAccepted); r.PaneID != join("w1:p1", "mac") {
		t.Fatalf("unrecorded launch %+v", r)
	}
}

// A folder of its own is new each time: named by the first message's ASCII
// words (else new-chat), numbered while the name is taken.
func TestNewScratchDir(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 12, 21, 23, 59, 0, 0, time.Local)
	day := filepath.Join(home, "Documents", "Calico", "2026-12-21")
	for _, c := range []struct{ prompt, want string }{
		{"修一下登录", "new-chat"},
		{"  ", "new-chat-2"},
		{"看看 Login 的 bug #42", "login-bug-42"},
		{"Refactor the session-store cache layer please", "refactor-the-session-sto"},
		{"看看 login bug 42", "login-bug-42-2"},
	} {
		dir, err := newScratchDir(home, c.prompt, now)
		if err != nil || dir != filepath.Join(day, c.want) || !isDir(dir) {
			t.Fatalf("%q: %q %v, want a new %s", c.prompt, dir, err, c.want)
		}
	}
}

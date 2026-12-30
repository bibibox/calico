package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
)

func TestParseClaudePromptSuggestion(t *testing.T) {
	const p = "❯\u00a0"
	for line, want := range map[string]string{
		p + "\x1b[0m\x1b[2m把输入框占位符也改成昵称\x1b[0m":                          "把输入框占位符也改成昵称",   // as herdr reads an unfocused pane
		p + "\x1b[0m\x1b[7m现\x1b[0m\x1b[2m在讨论撤销，给两条简短建议\x1b[0m":          "现在讨论撤销，给两条简短建议", // the cursor on its first character
		p + "现在讨论撤销，给两条简短建议\x1b[0m\x1b[7m \x1b[0m":                       "",               // typed by the user
		p + "\x1b[0m\x1b[7mT\x1b[0m\x1b[2mry \"fix lint errors\"\x1b[0m": "",               // stock hint
		p + "\x1b[0m\x1b[7m \x1b[0m":                                     "",               // empty prompt
	} {
		if got := parseClaudePromptSuggestion(inputBoxScreen(line)); got != want {
			t.Errorf("parse(%q) = %q, want %q", line, got, want)
		}
	}
}

// codexReplayed is a fakeCodexDaemon reply that sends more messages after its result.
type codexReplayed struct {
	result any
	after  []map[string]any
}

// codexRefusal is an error for an answer.
type codexRefusal string

// fakeCodexDaemon serves the shared daemon's socket under a fresh CODEX_HOME,
// answering each request from reply (called under a lock) and recording the
// methods called ("" for an answer to one of its own requests).
func fakeCodexDaemon(t *testing.T, reply func(method string, params map[string]any) any) (sock string, calls func() []string, mu *sync.Mutex) {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "cx") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("CODEX_HOME", home)
	sock = filepath.Join(home, "app-server-control", "app-server-control.sock")
	os.MkdirAll(filepath.Dir(sock), 0o700)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mu = &sync.Mutex{}
	var methods []string
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			_, b, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			var m struct {
				ID     *int64         `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if json.Unmarshal(b, &m) != nil || m.ID == nil {
				continue
			}
			mu.Lock()
			methods = append(methods, m.Method)
			res := reply(m.Method, m.Params)
			mu.Unlock()
			more, _ := res.(codexReplayed)
			if more.after != nil {
				res = more.result
			}
			answer := map[string]any{"id": *m.ID, "result": res}
			if why, ok := res.(codexRefusal); ok {
				answer = map[string]any{"id": *m.ID, "error": map[string]any{"code": -32603, "message": string(why)}}
			}
			for _, msg := range append([]map[string]any{answer}, more.after...) {
				out, _ := json.Marshal(msg)
				ws.Write(r.Context(), websocket.MessageText, out)
			}
		}
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return sock, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), methods...)
	}, mu
}

func TestCodexSuggestionSamplesLatestTurnOnly(t *testing.T) {
	lightCatalog(t)
	codexSuggested.Lock()
	clear(codexSuggested.m)
	codexSuggested.Unlock()
	latest, sourceTurn, broken := "turn-9", "turn-9", ""
	var sampled map[string]any
	_, calls, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case broken:
			return "x" // no shape the step can read
		case "thread/loaded/list":
			return map[string]any{"data": []string{"T1"}}
		case "thread/turns/list":
			return map[string]any{"data": []map[string]any{{"id": latest, "status": "completed"}}}
		case "thread/sample":
			sampled = p
			return map[string]any{"sourceTurnId": sourceTurn, "text": " 再跑一遍测试 \n"}
		}
		return map[string]any{}
	})
	s := &Server{home: t.TempDir()}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if got, why := s.codexSuggestion(ctx, "T1"); got != "再跑一遍测试" || why != "" {
		t.Fatalf("suggestion = %q (%s)", got, why)
	}
	mu.Lock()
	if sampled["expectedTurnId"] != "turn-9" || sampled["threadId"] != "T1" || sampled["threadSource"] != "composer_predictions" || sampled["disableMcp"] != true || sampled["effort"] != "low" || sampled["model"] != "gpt-6-luna" {
		t.Errorf("sample params = %v", sampled)
	}
	mu.Unlock()
	want := []string{"initialize", "thread/loaded/list", "thread/turns/list", "thread/sample"}
	if got := calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v (never resume or start a turn)", got, want)
	}
	if got, why := s.codexSuggestion(ctx, "T1"); got != "再跑一遍测试" || why != "" || len(calls()) != 2*len(want)-1 {
		t.Fatalf("same turn again: %q (%s), calls %v: want the kept answer, no second sample", got, why, calls())
	}

	mu.Lock()
	latest, sourceTurn = "turn-10", "turn-8" // a new turn, but the answer is for another
	mu.Unlock()
	if got, why := s.codexSuggestion(ctx, "T1"); got != "" || why != "missed_turn" {
		t.Fatalf("stale sample used: %q (%s)", got, why)
	}
	n := len(calls())
	if got, why := s.codexSuggestion(ctx, "T2"); got != "" || why != "not_loaded" || len(calls()) != n+2 { // initialize + loaded list only
		t.Fatalf("unloaded thread: %q (%s), calls %v", got, why, calls()[n:])
	}
	for method, want := range map[string]string{"thread/loaded/list": "loaded_failed", "thread/turns/list": "turns_failed", "thread/sample": "sample_failed"} {
		mu.Lock()
		broken = method
		mu.Unlock()
		if got, why := s.codexSuggestion(ctx, "T1"); got != "" || why != want {
			t.Errorf("%s failing: %q (%s), want %s", method, got, why, want)
		}
	}
}

func TestCodexSuggestionConcurrentTabs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const thread = "shared-prediction"
		first, finish := make(chan string), make(chan string)
		start := func(turn, result string) {
			go func() {
				text, _ := codexPrediction(t.Context(), thread, turn, func() (string, string) {
					first <- turn
					return result, <-finish
				})
				if text != result {
					t.Errorf("%s got %q", turn, text)
				}
			}()
		}
		start("one", "")
		<-first
		start("one", "")
		synctest.Wait()
		finish <- ""
		synctest.Wait()
		if text, why := codexPrediction(t.Context(), thread, "one", func() (string, string) {
			t.Fatal("resampled an empty answer")
			return "", ""
		}); text != "" || why != "" {
			t.Fatalf("empty suggestion: %q %q", text, why)
		}
		start("two", "")
		<-first
		start("two", "下一步")
		synctest.Wait()
		finish <- "canceled"
		<-first // one tab went away, the other still gets its answer
		finish <- ""
	})
}

// The hub log tells why a suggestion was or wasn't offered and what the chat
// view did with it, by fixed names only: never the suggestion itself.
func TestPaneSuggestionLogsOnlyNames(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ps") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	const secret = "把输入框占位符也改成昵称"
	var mu sync.Mutex
	status := "idle"
	sock := filepath.Join(dir, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, _ map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "agent.get":
			return map[string]any{"agent": map[string]any{"agent": "claude", "agent_status": status}}, nil, false
		case "pane.read":
			return map[string]any{"read": map[string]any{"text": inputBoxScreen("❯\u00a0\x1b[0m\x1b[2m" + secret + "\x1b[0m")}}, nil, false
		}
		return map[string]any{}, nil, false
	})
	var logs bytes.Buffer
	orig := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(orig) })
	mux := http.NewServeMux()
	(&Server{herdr: newHerdr(sock, "hub", dir)}).machineRoutes(mux, func(h http.HandlerFunc) http.Handler { return h })
	post := func(path, body string) (int, map[string]any) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	code, out := post("/api/panes/w1:p1/suggestion", `{}`)
	req, _ := out["req"].(float64)
	if code != 200 || out["text"] != secret || req == 0 {
		t.Fatalf("suggestion: %d %v", code, out)
	}
	mu.Lock()
	status = "working"
	mu.Unlock()
	post("/api/panes/w1:p1/suggestion", `{}`)
	for _, body := range []string{fmt.Sprintf(`{"outcome":"shown","req":%d}`, int(req)), `{"outcome":"blocked"}`} {
		if code, _ := post("/api/panes/w1:p1/suggestion/outcome", body); code != 200 {
			t.Fatalf("outcome %s: %d", body, code)
		}
	}
	if code, _ := post("/api/panes/w1:p1/suggestion/outcome", `{"outcome":"`+secret+`"}`); code != 400 {
		t.Fatalf("free-text outcome taken: %d", code)
	}

	got := logs.String()
	for _, want := range []string{
		fmt.Sprintf(`req=%d pane="w1:p1" kind=claude result=ok `, int(req)),
		`kind=claude result=busy `,
		fmt.Sprintf(`req=%d pane="w1:p1" view=shown`, int(req)),
		`req=0 pane="w1:p1" view=blocked`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("log lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, secret) || strings.Count(got, "pane suggestion ") != 4 { // other tests' stray lines aside
		t.Errorf("log leaks or spams:\n%s", got)
	}
}

func TestFreshNativeLaunch(t *testing.T) {
	sock, _, _ := fakeCodexDaemon(t, func(string, map[string]any) any { return map[string]any{} })
	s := &Server{home: t.TempDir()}
	ctx := context.Background()
	base := []string{"-m", "gpt-5.5", "-c", `model_reasoning_effort="xhigh"`}
	if args, env := s.freshNativeLaunch(ctx, "codex", base); !reflect.DeepEqual(args, append(base, "--remote", "unix://"+sock, "-c", `tui.terminal_title=["spinner","project","thread-id"]`)) || env != nil {
		t.Fatalf("codex with daemon: %v %v", args, env)
	}
	os.Remove(sock)
	os.WriteFile(sock, nil, 0o600) // present but nobody answers: keep the plain command
	if args, _ := s.freshNativeLaunch(ctx, "codex", base); !reflect.DeepEqual(args, base) {
		t.Fatalf("codex without daemon: %v", args)
	}

	cfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t.Setenv(claudePromptSuggestionEnv, "")
	if _, env := s.freshNativeLaunch(ctx, "claude", nil); env[claudePromptSuggestionEnv] != "true" {
		t.Fatalf("claude env = %v", env)
	}
	for _, settings := range []string{`{"env":{"CLAUDE_CODE_ENABLE_PROMPT_SUGGESTION":"false"}}`, `{"promptSuggestionEnabled":false}`} {
		os.WriteFile(filepath.Join(cfg, "settings.json"), []byte(settings), 0o600)
		if _, env := s.freshNativeLaunch(ctx, "claude", nil); env != nil {
			t.Fatalf("overrode %s: %v", settings, env)
		}
	}
}

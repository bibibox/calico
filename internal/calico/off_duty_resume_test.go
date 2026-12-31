package calico

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Reopening a Codex thread Calico started joins the shared daemon that still
// holds it (global flags ahead of `resume`), only while the daemon answers and
// never for one taken over; its first task waits for a clear input box and is
// handed back, untyped, when a dialog, the thread lock or a draft is there.
func TestOffDutyCodexResume(t *testing.T) {
	const born, taken = "0b6f3c2e-1111-4222-8333-777788889999", "0b6f3c2e-2222-4222-8333-777788889999"
	daemon, _, _ := fakeCodexDaemon(t, func(string, map[string]any) any { return map[string]any{} })
	home := t.TempDir()
	prev, had := binCache.Load("codex")
	binCache.Store("codex", writeExecutable(t, home, "codex", "#!/bin/sh\nexit 0\n"))
	history.Lock()
	orig, origLoaded := history.list, history.loaded
	history.list, history.loaded = []*Ended{{Kind: "codex", Session: born, CalicoBorn: true}, {Kind: "codex", Session: taken}}, true
	history.Unlock()
	t.Cleanup(func() {
		if had {
			binCache.Store("codex", prev)
		} else {
			binCache.Delete("codex")
		}
		history.Lock()
		history.list, history.loaded = orig, origLoaded
		history.Unlock()
	})

	var mu sync.Mutex
	var started, prompts, keys []string
	screen := ""
	sock := filepath.Join(home, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, p map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "workspace.create":
			return map[string]any{"workspace": map[string]any{"workspace_id": "w1"}, "root_pane": map[string]any{"pane_id": "w1:p1"}}, nil, false
		case "agent.start":
			started = started[:0]
			for _, a := range p["args"].([]any) {
				started = append(started, a.(string))
			}
		case "agent.get":
			return map[string]any{"agent": map[string]any{"agent": "codex", "agent_status": "idle"}}, nil, false
		case "pane.read":
			return map[string]any{"read": map[string]any{"text": screen}}, nil, false
		case "agent.prompt":
			prompts = append(prompts, p["text"].(string))
		case "pane.send_text", "pane.send_keys":
			keys = append(keys, method)
		}
		return map[string]any{}, nil, false
	})
	s := &Server{herdr: newHerdr(sock, "local", home), home: home, dataDir: filepath.Join(home, ".calico")}
	// launch returns the reply, then the args the agent started with and the prompts sent.
	launch := func(sess, model, prompt, scr string) (int, map[string]any, []string, []string) {
		t.Helper()
		mu.Lock()
		screen, prompts = scr, nil
		mu.Unlock()
		body, _ := json.Marshal(map[string]any{"kind": "codex", "cwd": home, "args": resumeArgs("codex", sess), "model": model, "effort": "high", "prompt": prompt})
		rec := httptest.NewRecorder()
		s.launchAgent(rec, httptest.NewRequest(http.MethodPost, "/api/agents", bytes.NewReader(body)))
		var res map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		mu.Lock()
		defer mu.Unlock()
		return rec.Code, res, slices.Clone(started), slices.Clone(prompts)
	}
	idle := inputBoxScreen("› ")

	join := []string{"--remote", "unix://" + daemon, "-c", codexThreadTitleArg}
	// Every Codex launch turns off the startup update prompt (withCodexNoUpdateCheck).
	want := withCodexNoUpdateCheck(slices.Concat(modelArgs("codex", "gpt-5.5", "high"), join, resumeArgs("codex", born)))
	if code, res, started, prompts := launch(born, "gpt-5.5", "继续", idle); code != 200 || !slices.Equal(started, want) || !slices.Equal(prompts, []string{"继续"}) {
		t.Fatalf("born resume = %d %v, started %q, prompts %q; want %q", code, res, started, prompts, want)
	}
	if !s.herdr.Born("w1:p1") || s.boundSessionFor("codex", "w1:p1") != born {
		t.Fatalf("born %v, bound %q", s.herdr.Born("w1:p1"), s.boundSessionFor("codex", "w1:p1"))
	}
	plain := func(sess string) []string {
		return withCodexNoUpdateCheck(slices.Concat(modelArgs("codex", "", "high"), resumeArgs("codex", sess)))
	}
	if _, _, started, _ := launch(taken, "", "", idle); !slices.Equal(started, plain(taken)) {
		t.Fatalf("taken-over resume joined the daemon: %q", started)
	}

	for _, tc := range []struct{ name, screen, why string }{
		{"thread lock", "■ This conversation is open in another app.\n", "另一个应用"},
		{"hooks review", "  Hooks need review\n› 1. Review hooks\n  2. Trust all and continue", "对话框"},
		{"draft", inputBoxScreen("› 草稿"), "草稿"},
		{"shell mode", inputBoxScreen("!"), "shell 模式"},
	} {
		code, res, _, prompts := launch(born, "", "继续", tc.screen)
		if w, _ := res["warning"].(string); code != 202 || res["pane_id"] != "w1:p1" || !strings.Contains(w, tc.why) || len(prompts) != 0 {
			t.Fatalf("%s: %d %v, prompts %q", tc.name, code, res, prompts)
		}
	}
	mu.Lock()
	pressed := slices.Clone(keys)
	mu.Unlock()
	if len(pressed) != 0 {
		t.Fatalf("pressed keys on the pane: %q", pressed)
	}

	os.Remove(daemon)
	os.WriteFile(daemon, nil, 0o600) // present but nobody answers: Codex's own fallback
	if _, _, started, _ := launch(born, "", "", idle); !slices.Equal(started, plain(born)) {
		t.Fatalf("without the daemon: %q", started)
	}
}

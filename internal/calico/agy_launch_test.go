package calico

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestAgyStartupPrompt(t *testing.T) {
	const native = "33333333-3333-4333-8333-333333333333"
	const rule = "────────────────────────────────────────\n"
	const idle = "Antigravity CLI 1.6.5\nGemini API key\n" + rule + ">\n" + rule + "? for shortcuts    Gemini 4 Neon · medium\n"
	const typed = rule + "> sample\n  中文\n" + rule + "    Gemini 4 Neon · medium\n"
	const task = "sample\n中文"
	const list = "1. 修复登录\n2. 补测试"
	orig := promptPasteEnterDelay
	promptPasteEnterDelay = 0
	t.Cleanup(func() { promptPasteEnterDelay = orig })
	for _, tc := range []struct{ name, resume, want string }{
		{"fresh", "", "written"},
		{"resume", native, "written"},
		{"numbered task", native, "written"},
		{"auto and delayed paste", "", "written"},
		{"wrong session", native, "fallback"},
		{"shell", "", "fallback"},
		{"draft", "", "refused"},
		{"changed PID", native, "unsure"},
		{"approval after paste", "", "unsure"},
		{"blocked after paste", "", "unsure"},
		{"menu after paste", "", "unsure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			sock := filepath.Join(dir, "herdr.sock")
			r := newBindingRig(t)
			s := r.s
			s.herdr = newHerdr(sock, "hub", dir)
			var mu sync.Mutex
			var sent string
			unnamed := tc.name == "fresh"
			delayed := tc.name == "auto and delayed paste"
			msg := task
			if tc.name == "numbered task" {
				msg = list
			}
			startFakeHerdrSocket(t, sock, func(method string, p map[string]any) (any, *HerdrError, bool) {
				mu.Lock()
				defer mu.Unlock()
				switch method {
				case "agent.get":
					if unnamed { // the empty box is drawn first
						unnamed = false
						return map[string]any{}, nil, false
					}
					status := "unknown"
					if tc.name == "blocked after paste" && sent != "" {
						status = "blocked"
					}
					return map[string]any{"agent": map[string]any{"pane_id": "w1:p1", "agent": "agy", "agent_status": status, "launch_pending": true}}, nil, false
				case "pane.process_info":
					proc := PaneProcess{PID: 324, Name: "agy", Argv: []string{"agy"}}
					if tc.resume != "" && tc.name != "wrong session" {
						proc.Argv = append(proc.Argv, "--conversation", native)
					}
					if tc.name == "shell" {
						proc = PaneProcess{PID: 311, Name: "bash", Argv: []string{"bash"}}
					} else if tc.name == "changed PID" && sent != "" {
						proc.PID++
					}
					pi := PaneProcessInfo{ShellPID: 311, ForegroundGroupID: proc.PID, ForegroundProcesses: []PaneProcess{proc}}
					if tc.name == "resume" && sent != "" {
						pi.ForegroundProcesses = append([]PaneProcess{{PID: 401, Name: "git"}}, proc)
					}
					return map[string]any{"process_info": pi}, nil, false
				case "pane.read":
					screen := idle
					switch {
					case delayed:
						screen = strings.Replace(idle, ">\n", "> Auto mode: edits & safe commands auto-approved (shift+tab to cycle)\n", 1)
						delayed = sent == ""
					case sent != "" && tc.name == "approval after paste":
						screen = agyTrust
					case sent != "" && tc.name == "menu after paste":
						screen = rule + "> 1. Allow\n  2. Deny\n" + rule + "    Gemini 4 Neon · medium\n"
					case sent != "" && tc.name == "numbered task":
						screen = rule + "> 1. 修复登录\n  2. 补测试\n" + rule + "    Gemini 4 Neon · medium\n"
					case sent != "" || tc.name == "draft":
						screen = typed
					}
					return map[string]any{"read": ReadResult{Text: screen}}, nil, false
				case "pane.send_text":
					sent += p["text"].(string)
				case "pane.send_keys":
					sent += p["keys"].([]any)[0].(string)
				}
				return map[string]any{}, nil, false
			})
			n := &opNote{}
			ctx := context.WithValue(t.Context(), opNoteKey{}, n)
			run := &agentRun{id: &launchSID{s: s, sid: r.reserve("agy", "")}, resumed: resumeSend{session: tc.resume}}
			handled, err := s.agyStartupPrompt(ctx, "w1:p1", msg, run)
			if handled {
				opSent(ctx, err)
			}
			mu.Lock()
			defer mu.Unlock()
			paste := "\x1b[200~" + msg + "\x1b[201~"
			if handled != (tc.want != "fallback") || (err != nil) != (tc.want == "refused" || tc.want == "unsure") ||
				sent != map[string]string{"written": paste + "enter", "unsure": paste}[tc.want] ||
				n.get() != map[string]string{"written": "written", "unsure": "unsure"}[tc.want] {
				t.Fatalf("handled %v, err %v, sent %q, delivery %q, want %s", handled, err, sent, n.get(), tc.want)
			}
		})
	}
	if empty, ok := agyInputBox(strings.Replace(typed, "sample\n  中文", "[Pasted text #1 2000 chars]", 1), strings.Repeat("x", 2000)); !ok || empty {
		t.Fatal("collapsed paste not recognized")
	}
}

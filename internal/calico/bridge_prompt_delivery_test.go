package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func boolPtr(v bool) *bool { return &v }

func TestShouldFallbackBridgePromptMatrix(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		kind          string
		status        string
		title         string
		errMsg        string
		launchPending bool
		ready         *bool
		want          bool
	}{
		{
			name:   "standalone ACP plugin with herdr 0.9+ refusal and bridge title",
			kind:   "custom-acp",
			status: "idle",
			title:  "/usr/local/bin/calico _bridge custom-acp --name wk-custom -y",
			errMsg: "agent wk-custom is not an active named agent",
			want:   true,
		},
		{
			name:   "standalone ACP plugin with truncated title still matches refusal message",
			kind:   "custom-acp",
			status: "idle",
			title:  "calico",
			errMsg: "agent w1:p1 is not an active named agent",
			want:   true,
		},
		{
			name:   "built-in cursor bridge refused as non-foreground process",
			kind:   "cursor",
			status: "idle",
			title:  "/usr/local/bin/calico _bridge cursor --name wk-cursor -y",
			errMsg: "agent wk-cursor is no longer the pane foreground process",
			want:   true,
		},
		{
			name:   "built-in doubao bridge idle without interactive_ready",
			kind:   "doubao",
			status: "idle",
			title:  "",
			errMsg: "agent not ready",
			ready:  nil,
			want:   true,
		},
		{
			name:   "built-in pi bridge done without interactive_ready",
			kind:   "pi",
			status: "done",
			title:  "",
			errMsg: "agent not ready",
			ready:  nil,
			want:   true,
		},
		{
			name:   "built-in omp bridge with explicit bridge title",
			kind:   "omp",
			status: "idle",
			title:  "calico _bridge omp -y",
			errMsg: "agent wk-omp is no longer the pane foreground process",
			want:   true,
		},
		{
			name:          "bridge with launch_pending never falls back",
			kind:          "custom-acp",
			status:        "idle",
			title:         "calico _bridge custom-acp -y",
			errMsg:        "agent wk-custom is not an active named agent",
			launchPending: true,
			want:          false,
		},
		{
			name:   "bridge while working never falls back",
			kind:   "custom-acp",
			status: "working",
			title:  "calico _bridge custom-acp -y",
			errMsg: "agent wk-custom is not an active named agent",
			want:   false,
		},
		{
			name:   "bridge while blocked never falls back",
			kind:   "custom-acp",
			status: "blocked",
			title:  "calico _bridge custom-acp -y",
			errMsg: "agent wk-custom is not an active named agent",
			want:   false,
		},
		{
			name:   "bridge while starting never falls back",
			kind:   "custom-acp",
			status: "starting",
			title:  "calico _bridge custom-acp -y",
			errMsg: "agent wk-custom is not an active named agent",
			want:   false,
		},
		{
			name:   "empty agent kind (plain shell) never falls back",
			kind:   "",
			status: "idle",
			title:  "calico _bridge custom-acp -y",
			errMsg: "agent w1:p1 is not an active named agent",
			want:   false,
		},
		{
			name:   "native codex idle not ready never falls back",
			kind:   "codex",
			status: "idle",
			title:  "codex --model o3",
			errMsg: "codex TUI still starting",
			ready:  boolPtr(false),
			want:   false,
		},
		{
			name:   "native codex exited to shell never falls back",
			kind:   "codex",
			status: "idle",
			title:  "zsh",
			errMsg: "agent wk-codex is no longer the pane foreground process",
			want:   false,
		},
		{
			name:   "native claude never falls back",
			kind:   "claude",
			status: "idle",
			title:  "claude",
			errMsg: "agent wk-claude is no longer the pane foreground process",
			want:   false,
		},
		{
			name:   "native agy never falls back",
			kind:   "agy",
			status: "idle",
			title:  "agy",
			errMsg: "agent wk-agy is not an active named agent",
			want:   false,
		},
		{
			name:   "native gemini never falls back",
			kind:   "gemini",
			status: "idle",
			title:  "gemini",
			errMsg: "agent wk-gemini is not an active named agent",
			want:   false,
		},
		{
			name:   "generic non-bridge agent with launch pending message does not fall back",
			kind:   "fake-cli",
			status: "idle",
			title:  "fake-cli",
			errMsg: "launch pending",
			want:   false,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := shouldFallbackBridgePrompt(tc.kind, tc.status, tc.title, tc.errMsg, tc.launchPending, tc.ready)
			if got != tc.want {
				t.Fatalf("shouldFallbackBridgePrompt(%q, %q, %q, %q, %v, %v) = %v, want %v",
					tc.kind, tc.status, tc.title, tc.errMsg, tc.launchPending, tc.ready, got, tc.want)
			}
		})
	}
}

func TestHerdrPromptBridgeFallbackAndGuards(t *testing.T) {
	oldDelay := promptPasteEnterDelay
	promptPasteEnterDelay = 5 * time.Millisecond
	t.Cleanup(func() { promptPasteEnterDelay = oldDelay })

	newMockConn := func(handler func(method string, params map[string]any) (any, *HerdrError)) *herdrConn {
		return &herdrConn{
			dial: func(ctx context.Context) (net.Conn, error) {
				c1, c2 := net.Pipe()
				go func() {
					defer c2.Close()
					line, err := bufio.NewReader(c2).ReadBytes('\n')
					if err != nil {
						return
					}
					var req struct {
						ID     string         `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					_ = json.Unmarshal(line, &req)
					res, rpcErr := handler(req.Method, req.Params)
					env := map[string]any{"id": req.ID}
					if rpcErr != nil {
						env["error"] = rpcErr
					} else {
						env["result"] = res
					}
					b, _ := json.Marshal(env)
					_, _ = c2.Write(append(b, '\n'))
				}()
				return c1, nil
			},
		}
	}

	t.Run("standalone ACP plugin delivers long multiline UTF-8 brief via bracketed paste", func(t *testing.T) {
		var mu sync.Mutex
		var sentTexts []string
		var sentKeys [][]string
		var gotPane string

		h := newHerdr(filepath.Join(t.TempDir(), "unused.sock"), "local", t.TempDir())
		h.local.conn = newMockConn(func(method string, params map[string]any) (any, *HerdrError) {
			switch method {
			case "agent.prompt":
				return nil, &HerdrError{Code: "agent_not_ready", Message: "agent wk-acp is not an active named agent"}
			case "agent.get":
				return map[string]any{
					"agent": map[string]any{
						"pane_id":                 "w9:p1",
						"name":                    "wk-acp",
						"agent":                   "custom-acp",
						"agent_status":            "idle",
						"terminal_title_stripped": "/usr/local/bin/calico _bridge custom-acp --name wk-acp -y",
					},
				}, nil
			case "pane.read":
				return map[string]any{
					"read": map[string]any{
						"text":     "CustomACP (model-a · bypass · ready · abcd1234)\n❯ ",
						"revision": 2,
					},
				}, nil
			case "pane.send_text":
				mu.Lock()
				gotPane, _ = params["pane_id"].(string)
				txt, _ := params["text"].(string)
				sentTexts = append(sentTexts, txt)
				mu.Unlock()
				return map[string]any{}, nil
			case "pane.send_keys":
				var ks []string
				if raw, ok := params["keys"].([]any); ok {
					for _, k := range raw {
						if s, ok := k.(string); ok {
							ks = append(ks, s)
						}
					}
				}
				mu.Lock()
				sentKeys = append(sentKeys, ks)
				mu.Unlock()
				return map[string]any{}, nil
			default:
				return map[string]any{}, nil
			}
		})
		h.Remember("w9:p1", "wk-acp")

		longBrief := "### 任务目标\n第一行中文说明\n" + strings.Repeat("多行任务内容验证；", 260) + "\n结尾行"
		if err := h.Prompt(context.Background(), "wk-acp", longBrief); err != nil {
			t.Fatalf("Prompt failed for idle standalone ACP bridge: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if gotPane != "w9:p1" {
			t.Fatalf("pane_id = %q, want w9:p1", gotPane)
		}
		wantText := "\x1b[200~" + longBrief + "\x1b[201~"
		if len(sentTexts) != 1 || sentTexts[0] != wantText {
			t.Fatalf("sentTexts count=%d match=%v", len(sentTexts), len(sentTexts) == 1 && sentTexts[0] == wantText)
		}
		if len(sentKeys) != 1 || !slices.Equal(sentKeys[0], []string{"enter"}) {
			t.Fatalf("sentKeys = %#v, want [[enter]]", sentKeys)
		}
	})

	t.Run("built-in cursor bridge refused as non-foreground falls back cleanly", func(t *testing.T) {
		var mu sync.Mutex
		var sentTexts []string
		var sentKeys [][]string

		h := newHerdr(filepath.Join(t.TempDir(), "unused.sock"), "local", t.TempDir())
		h.local.conn = newMockConn(func(method string, params map[string]any) (any, *HerdrError) {
			switch method {
			case "agent.prompt":
				return nil, &HerdrError{Code: "agent_not_ready", Message: "agent w3:p1 is no longer the pane foreground process"}
			case "agent.get":
				return map[string]any{
					"agent": map[string]any{
						"pane_id":                 "w3:p1",
						"name":                    "wk-cursor",
						"agent":                   "cursor",
						"agent_status":            "idle",
						"terminal_title_stripped": "/usr/local/bin/calico _bridge cursor --name wk-cursor -y",
					},
				}, nil
			case "pane.read":
				return map[string]any{"read": map[string]any{"text": "Cursor (auto · bypass · ready · 11111111)\n❯ ", "revision": 1}}, nil
			case "pane.send_text":
				mu.Lock()
				sentTexts = append(sentTexts, params["text"].(string))
				mu.Unlock()
				return map[string]any{}, nil
			case "pane.send_keys":
				mu.Lock()
				sentKeys = append(sentKeys, []string{"enter"})
				mu.Unlock()
				return map[string]any{}, nil
			default:
				return map[string]any{}, nil
			}
		})
		if err := h.Prompt(context.Background(), "w3:p1", "run tests"); err != nil {
			t.Fatalf("Prompt failed for cursor bridge: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(sentTexts) != 1 || sentTexts[0] != "\x1b[200~run tests\x1b[201~" || len(sentKeys) != 1 {
			t.Fatalf("unexpected fallback delivery: texts=%#v keys=%#v", sentTexts, sentKeys)
		}
	})

	t.Run("bridge showing active permission menu refuses paste with agent_blocked", func(t *testing.T) {
		var sendCalls int
		menu, _ := renderBridgeMenu("CustomACP 请求执行权限：Bash", "rm -rf /tmp/x", []string{"Allow once", "Reject"})
		h := newHerdr(filepath.Join(t.TempDir(), "unused.sock"), "local", t.TempDir())
		h.local.conn = newMockConn(func(method string, params map[string]any) (any, *HerdrError) {
			switch method {
			case "agent.prompt":
				return nil, &HerdrError{Code: "agent_not_ready", Message: "agent w4:p1 is not an active named agent"}
			case "agent.get":
				return map[string]any{
					"agent": map[string]any{
						"pane_id":                 "w4:p1",
						"agent":                   "custom-acp",
						"agent_status":            "idle",
						"terminal_title_stripped": "calico _bridge custom-acp",
					},
				}, nil
			case "pane.read":
				return map[string]any{"read": map[string]any{"text": menu, "revision": 3}}, nil
			case "pane.send_text", "pane.send_keys":
				sendCalls++
				return map[string]any{}, nil
			default:
				return map[string]any{}, nil
			}
		})
		err := h.Prompt(context.Background(), "w4:p1", "do not paste over dialog")
		var he *HerdrError
		if !errors.As(err, &he) || he.Code != "agent_blocked" {
			t.Fatalf("expected agent_blocked when permission menu visible, got: %v", err)
		}
		if sendCalls != 0 {
			t.Fatalf("must not send text/keys over interactive menu, sendCalls=%d", sendCalls)
		}
	})

	t.Run("native codex idle with interactive_ready=false still never falls back", func(t *testing.T) {
		var sendCalls int
		h := newHerdr(filepath.Join(t.TempDir(), "unused.sock"), "local", t.TempDir())
		h.local.conn = newMockConn(func(method string, params map[string]any) (any, *HerdrError) {
			switch method {
			case "agent.prompt":
				return nil, &HerdrError{Code: "agent_not_ready", Message: "codex TUI not ready"}
			case "agent.get":
				return map[string]any{
					"agent": map[string]any{
						"pane_id":           "w5:p1",
						"agent":             "codex",
						"agent_status":      "idle",
						"interactive_ready": false,
						"launch_pending":    false,
					},
				}, nil
			case "pane.send_text", "pane.send_keys":
				sendCalls++
				return map[string]any{}, nil
			default:
				return map[string]any{}, nil
			}
		})
		err := h.Prompt(context.Background(), "w5:p1", "hello codex")
		var he *HerdrError
		if !errors.As(err, &he) || he.Code != "agent_not_ready" {
			t.Fatalf("expected agent_not_ready for native codex, got: %v", err)
		}
		if sendCalls != 0 {
			t.Fatalf("native codex must not fall back to paste, sendCalls=%d", sendCalls)
		}
	})

	t.Run("remote node bridge resolves @machine and delivers bracketed paste to node", func(t *testing.T) {
		var mu sync.Mutex
		var remoteTexts []string
		var remoteKeys [][]string
		var remotePane string

		h := newHerdr(filepath.Join(t.TempDir(), "unused.sock"), "local", t.TempDir())
		h.local.conn = newMockConn(func(method string, params map[string]any) (any, *HerdrError) {
			return map[string]any{}, nil
		})
		remoteConn := newMockConn(func(method string, params map[string]any) (any, *HerdrError) {
			switch method {
			case "agent.prompt":
				return nil, &HerdrError{Code: "agent_not_ready", Message: "agent w7:p1 is not an active named agent"}
			case "agent.get":
				return map[string]any{
					"agent": map[string]any{
						"pane_id":                 "w7:p1",
						"name":                    "wk-remote-acp",
						"agent":                   "custom-acp",
						"agent_status":            "idle",
						"terminal_title_stripped": "/usr/local/bin/calico _bridge custom-acp --name wk-remote-acp -y",
					},
				}, nil
			case "pane.read":
				return map[string]any{"read": map[string]any{"text": "CustomACP (m1 · bypass · ready · 12345678)\n❯ ", "revision": 1}}, nil
			case "pane.send_text":
				mu.Lock()
				remotePane, _ = params["pane_id"].(string)
				remoteTexts = append(remoteTexts, params["text"].(string))
				mu.Unlock()
				return map[string]any{}, nil
			case "pane.send_keys":
				mu.Lock()
				remoteKeys = append(remoteKeys, []string{"enter"})
				mu.Unlock()
				return map[string]any{}, nil
			default:
				return map[string]any{}, nil
			}
		})
		h.mu.Lock()
		h.remote["node1"] = &Machine{ID: "node1", Name: "node1", Online: true, conn: remoteConn}
		h.mu.Unlock()
		h.Remember("w7:p1@node1", "wk-remote-acp")

		if err := h.Prompt(context.Background(), "wk-remote-acp", "remote hello"); err != nil {
			t.Fatalf("remote Prompt failed: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if remotePane != "w7:p1" || len(remoteTexts) != 1 || remoteTexts[0] != "\x1b[200~remote hello\x1b[201~" || len(remoteKeys) != 1 {
			t.Fatalf("remote delivery mismatch: pane=%q texts=%#v keys=%#v", remotePane, remoteTexts, remoteKeys)
		}
	})
}

func TestSuperDeliverFirstPromptToBridgePluginWorker(t *testing.T) {
	oldDelay := promptPasteEnterDelay
	promptPasteEnterDelay = 5 * time.Millisecond
	t.Cleanup(func() { promptPasteEnterDelay = oldDelay })

	var mu sync.Mutex
	var sentTexts []string
	var sentKeys [][]string
	var agentPromptCalls int

	dir := t.TempDir()
	conn := &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				line, err := bufio.NewReader(c2).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				_ = json.Unmarshal(line, &req)
				env := map[string]any{"id": req.ID}
				switch req.Method {
				case "agent.list":
					env["result"] = map[string]any{
						"agents": []map[string]any{
							{
								"pane_id":                 "w12:p1",
								"workspace_id":            "w12",
								"name":                    "wk-custom-acp",
								"agent":                   "custom-acp",
								"agent_status":            "idle",
								"terminal_title_stripped": "/usr/local/bin/calico _bridge custom-acp --name wk-custom-acp -y",
								"cwd":                     dir,
							},
						},
					}
				case "agent.get":
					env["result"] = map[string]any{
						"agent": map[string]any{
							"pane_id":                 "w12:p1",
							"workspace_id":            "w12",
							"name":                    "wk-custom-acp",
							"agent":                   "custom-acp",
							"agent_status":            "idle",
							"terminal_title_stripped": "/usr/local/bin/calico _bridge custom-acp --name wk-custom-acp -y",
							"cwd":                     dir,
						},
					}
				case "agent.prompt":
					mu.Lock()
					agentPromptCalls++
					mu.Unlock()
					env["error"] = map[string]any{
						"code":    "agent_not_ready",
						"message": "agent wk-custom-acp is not an active named agent",
					}
				case "pane.read":
					env["result"] = map[string]any{
						"read": map[string]any{
							"text":     "CustomACP (model-x · bypass · ready · 859d94bc)\n❯ ",
							"revision": 2,
						},
					}
				case "pane.send_text":
					mu.Lock()
					txt, _ := req.Params["text"].(string)
					sentTexts = append(sentTexts, txt)
					mu.Unlock()
					env["result"] = map[string]any{}
				case "pane.send_keys":
					mu.Lock()
					sentKeys = append(sentKeys, []string{"enter"})
					mu.Unlock()
					env["result"] = map[string]any{}
				default:
					env["result"] = map[string]any{}
				}
				b, _ := json.Marshal(env)
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}

	srv := &Server{
		herdr: newHerdr(filepath.Join(dir, "herdr.sock"), "local", dir),
		token: "tok",
		home:  dir,
	}
	srv.herdr.local.conn = conn
	sp, err := newSuper(srv, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() { _ = sp.db.Close() })
	srv.sup = sp

	brief := "### 目标\n第一行中文指令\n第二行多行内容\n" + strings.Repeat("详细验收要求。", 120)
	sp.mu.Lock()
	disableRoutinesForTest(&sp.st.Settings)
	sp.st.Workers["wk-custom-acp"] = &Worker{
		Name:      "wk-custom-acp",
		Kind:      "custom-acp",
		PaneID:    "w12:p1",
		Thread:    mainThread,
		Status:    "idle",
		CreatedAt: time.Now(),
	}
	sp.ingestLocked("system", mainThread, routerName, brief, "", "wk-custom-acp", "wk-custom-acp")
	sp.mu.Unlock()

	sp.tick(context.Background())

	mu.Lock()
	gotCalls, gotTexts, gotKeys := agentPromptCalls, append([]string(nil), sentTexts...), len(sentKeys)
	mu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("expected 1 native agent.prompt probe before fallback, got %d", gotCalls)
	}
	if len(gotTexts) != 1 || !strings.HasPrefix(gotTexts[0], "\x1b[200~") || !strings.HasSuffix(gotTexts[0], "\x1b[201~") || !strings.Contains(gotTexts[0], brief) {
		t.Fatalf("expected bracketed paste containing full brief, got %#v", gotTexts)
	}
	if gotKeys != 1 {
		t.Fatalf("expected 1 Enter key submission, got %d", gotKeys)
	}

	sp.mu.Lock()
	defer sp.mu.Unlock()
	if len(sp.st.Triggers) != 1 || sp.st.Triggers[0].Status != "delivered" {
		t.Fatalf("trigger should be marked delivered after bridge fallback, got %+v", sp.st.Triggers)
	}
	if _, ok := sp.workerPendingAck["wk-custom-acp"]; !ok {
		t.Fatalf("workerPendingAck should track delivered bridge prompt")
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func TestACPBridgeStartupOrderingBannerMetaInputBeforeIdleReport(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	fakeSock := filepath.Join(tmp, "herdr.sock")
	transcriptDir := filepath.Join(tmp, "transcripts", "custom-acp")

	ln, err := net.Listen("unix", fakeSock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	pr, pw := io.Pipe()
	var outBuf syncBuffer
	longPrompt := "第一行中文首条指令\n第二行测试\n" + strings.Repeat("长多行中文内容验收测试；", 220) + "\n最后一行"

	var (
		rpcMu        sync.Mutex
		events       []string
		idleCheckErr error
		wrotePrompt  bool
		receivedText string
	)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				line, err := bufio.NewReader(c).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				if json.Unmarshal(line, &req) != nil {
					return
				}
				tag := req.Method
				if st, ok := req.Params["state"].(string); ok && st != "" {
					tag += ":" + st
				}

				var triggerWrite bool
				rpcMu.Lock()
				events = append(events, tag)
				if tag == "pane.report_agent:idle" && !wrotePrompt {
					wrotePrompt = true
					triggerWrite = true
					// At the exact instant the bridge advertises idle readiness to
					// Herdr, both local pane metadata and the ready banner must
					// already exist.
					meta, ok := readACPPaneMeta(transcriptDir, "w42:p1")
					if !ok || meta.SessionID != "sess-startup-order-1" {
						idleCheckErr = errors.New("pane metadata not yet written when initial idle was reported")
					} else if !strings.Contains(outBuf.String(), "ready · sess-sta") || !strings.Contains(outBuf.String(), "❯ ") {
						idleCheckErr = errors.New("ready banner not yet printed when initial idle was reported")
					}
				}
				rpcMu.Unlock()

				if triggerWrite {
					// Simulate the fastest possible immediate first-prompt arrival
					// into stdin before reportAgent even returns. Because stdin
					// reading started before reportAgent("idle"), writing >5KB here
					// must not block or drop bytes.
					go func() {
						_, _ = pw.Write([]byte("\x1b[200~" + longPrompt + "\x1b[201~\r"))
						_ = pw.Close()
					}()
				}

				resp, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{"type": "ok"}})
				_, _ = c.Write(append(resp, '\n'))
			}(conn)
		}
	}()

	fakeACP := filepath.Join(tmp, "fake-acp")
	promptDump := filepath.Join(tmp, "prompt-received.txt")
	script := `#!/usr/bin/env python3
import json, sys

sid = "sess-startup-order-1"
dump_path = ` + `"` + promptDump + `"` + `

def send(obj):
    sys.stdout.write(json.dumps(obj, ensure_ascii=False) + "\n")
    sys.stdout.flush()

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    mid = msg.get("id")
    method = msg.get("method", "")
    params = msg.get("params") or {}
    if method == "initialize":
        send({"jsonrpc": "2.0", "id": mid, "result": {"protocolVersion": 1, "agentInfo": {"name": "mock-acp", "version": "1.0"}}})
    elif method == "session/new":
        send({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": sid, "models": {"currentModelId": "m-test", "availableModels": [{"modelId": "m-test", "name": "TestModel"}]}}})
    elif method == "session/prompt":
        text = "".join(b.get("text", "") for b in (params.get("prompt") or []) if b.get("type") == "text")
        with open(dump_path, "w", encoding="utf-8") as f:
            f.write(text)
        send({"jsonrpc": "2.0", "method": "session/update", "params": {"sessionId": sid, "update": {"sessionUpdate": "agent_message_chunk", "messageId": "m1", "content": {"type": "text", "text": "ACK_OK"}}}})
        send({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
`
	if err := writeExecFile(fakeACP, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	spec := &AgentPluginSpec{
		ID:       "custom-acp",
		Label:    "CustomACP",
		Protocol: "acp",
		Command:  fakeACP,
	}
	b := &acpBridge{
		provider: &pluginProvider{spec: spec, home: tmp, calicoHome: tmp},
		cfg: acpBridgeConfig{
			Bin:    fakeACP,
			Cwd:    tmp,
			Bypass: true,
		},
		herdrSock:     fakeSock,
		paneID:        "w42:p1",
		transcriptDir: transcriptDir,
		stdin:         pr,
		stdout:        &outBuf,
		stderr:        &outBuf,
		tty:           false,
		pending:       map[int64]chan rpcFrame{},
		promptQueue:   make(chan string, 16),
		permReply:     make(chan string, 4),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := b.run(ctx); err != nil {
		t.Fatalf("acpBridge.run failed: %v\noutput:\n%s", err, outBuf.String())
	}

	rpcMu.Lock()
	gotEvents := append([]string(nil), events...)
	checkErr := idleCheckErr
	rpcMu.Unlock()
	if checkErr != nil {
		t.Fatal(checkErr)
	}

	rawGot, err := os.ReadFile(promptDump)
	if err != nil {
		t.Fatalf("ACP server never received session/prompt: %v", err)
	}
	receivedText = string(rawGot)
	if receivedText != longPrompt {
		t.Fatalf("received prompt length=%d want=%d", len(receivedText), len(longPrompt))
	}

	// Verify deterministic lifecycle sequence: initial idle + session always
	// precede the first working report even when prompt arrived immediately.
	wantPrefix := []string{"pane.report_agent:idle", "pane.report_agent_session", "pane.report_agent:working"}
	if len(gotEvents) < len(wantPrefix) || !slices.Equal(gotEvents[:len(wantPrefix)], wantPrefix) {
		t.Fatalf("herdr lifecycle events = %v, want prefix %v", gotEvents, wantPrefix)
	}
	if !strings.Contains(outBuf.String(), "ACK_OK") {
		t.Fatalf("missing assistant reply in stdout: %s", outBuf.String())
	}
}

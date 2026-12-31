package calico

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPaneWorkDescendants(t *testing.T) {
	t.Parallel()
	srv := &Server{}
	info := PaneProcessInfo{
		ShellPID: 10, ForegroundGroupID: 20,
		ForegroundProcesses: []PaneProcess{{PID: 21, Argv: []string{"node", "claude"}}},
	}
	tree := []procTreeEntry{
		{PID: 20, PPID: 10, PGID: 20}, // agent launcher
		{PID: 21, PPID: 20, PGID: 20}, // CLI
		{PID: 30, PPID: 21, PGID: 20}, // idle shell
		{PID: 40, PPID: 21, PGID: 40}, // MCP launcher shell
		{PID: 41, PPID: 40, PGID: 40}, // MCP server
		{PID: 42, PPID: 41, PGID: 40}, // daemon child
	}
	args := map[int][]string{
		20: {"launcher"}, 21: {"node", "claude"}, 30: {"bash", "--rcfile", "test.sh", "-i"},
		40: {"sh", "-c", "npx -y @modelcontextprotocol/server-filesystem"},
		41: {"npm exec @modelcontextprotocol/server-filesystem"}, 42: {"daemon-helper"},
	}
	if srv.paneHasWorkDescendant(info, "claude", tree, args) {
		t.Fatal("pane with idle shell and MCP subtree has no outstanding work")
	}
	args[41] = []string{"python3", "-m", "mcp_server_example"}
	if srv.paneHasWorkDescendant(info, "claude", tree, args) {
		t.Fatal("pane with a Python MCP daemon has no outstanding work")
	}
	tree = append(tree, procTreeEntry{PID: 50, PPID: 30, PGID: 20})
	args[50] = []string{"tail", "-f", "job.log"}
	if !srv.paneHasWorkDescendant(info, "claude", tree, args) {
		t.Fatal("command below a shell must count even in the foreground process group")
	}
	args[50] = []string{"sh", "-c", "while :; do :; done"}
	if !srv.paneHasWorkDescendant(info, "claude", tree, args) {
		t.Fatal("shell executing builtins must count without an external child")
	}
}

func TestPaneWorkDescendantsMCPEntrypoints(t *testing.T) {
	t.Parallel()
	srv := &Server{}
	info := PaneProcessInfo{ShellPID: 10, ForegroundGroupID: 20}
	tree := []procTreeEntry{
		{PID: 20, PPID: 10, PGID: 20},
		{PID: 30, PPID: 20, PGID: 30}, // MCP entry point
		{PID: 31, PPID: 30, PGID: 30}, // child server
		{PID: 32, PPID: 31, PGID: 32}, // daemon
	}
	for _, tc := range []struct {
		name string
		argv []string
		mcp  bool
	}{
		{"server", []string{"/usr/bin/node", "./mcp/server.mjs"}, true},
		{"launcher", []string{"nodejs", "./mcp/launch.mjs", "--stdio"}, true},
		{"absolute", []string{"node", "/opt/plugin/mcp/server.mjs", "--stdio"}, true},
		{"parent traversal", []string{"node", "scripts/../mcp/server.mjs"}, true},
		{"clean path", []string{"bun", "mcp/tmp/../launch.ts"}, true},
		{"another runtime", []string{"python3", "mcp/server.py"}, true},
		{"executable", []string{"/opt/plugin/mcp/launch.sh", "--stdio"}, true},
		{"plain server", []string{"node", "./server.mjs"}, false},
		{"plain launcher", []string{"node", "./launch.mjs"}, false},
		{"other script", []string{"node", "./mcp/build.mjs"}, false},
		{"other directory", []string{"node", "./notmcp/server.mjs"}, false},
		{"outside mcp", []string{"node", "./mcp/../server.mjs"}, false},
		{"non-runtime", []string{"cat", "./mcp/server.mjs"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := paneMCPServer(tc.argv); got != tc.mcp {
				t.Fatalf("paneMCPServer(%q) = %v, want %v", tc.argv, got, tc.mcp)
			}
			args := map[int][]string{
				20: {"claude"}, 30: slices.Clone(tc.argv), 31: {"node", "dist/server.mjs"}, 32: {"daemon"},
			}
			wantWork := !tc.mcp
			if got := srv.paneHasWorkDescendant(info, "claude", tree, args); got != wantWork {
				t.Fatalf("work below %q = %v, want %v", tc.argv, got, wantWork)
			}
		})
	}
}

func TestPaneWorkDescendantsCodexHelpers(t *testing.T) {
	t.Parallel()
	srv := &Server{}
	info := PaneProcessInfo{ShellPID: 10, ForegroundGroupID: 20}
	tree := []procTreeEntry{
		{PID: 20, PPID: 10, PGID: 20},
		{PID: 30, PPID: 20, PGID: 30},
	}
	for _, tc := range []struct {
		name string
		opts []string
		work bool
	}{
		{"default", nil, false},
		{"grpc stdio URL", []string{"--listen", "grpc+stdio://"}, false},
		{"grpc stdio URL joined", []string{"--listen=grpc+stdio://"}, false},
		{"stdio URL", []string{"--listen", "stdio://"}, false},
		{"stdio URL joined", []string{"--listen=stdio://"}, false},
		{"stdio", []string{"--listen", "stdio"}, false},
		{"stdio joined", []string{"--listen=stdio"}, false},
		{"bare grpc stdio", []string{"--listen", "grpc+stdio"}, true},
		{"bare grpc stdio joined", []string{"--listen=grpc+stdio"}, true},
		{"other transport", []string{"--listen", "tcp"}, true},
		{"other endpoint", []string{"--listen=grpc+stdio://job"}, true},
		{"missing flag", []string{"stdio"}, true},
		{"missing value", []string{"--listen"}, true},
		{"extra argument", []string{"--listen", "grpc+stdio://", "--other"}, true},
		{"extra argument joined", []string{"--listen=stdio", "job"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := map[int][]string{
				20: {"/opt/bin/codex", "resume"},
				30: append([]string{"/opt/bin/codex-code-mode-host"}, tc.opts...),
			}
			if got := srv.paneHasWorkDescendant(info, "codex", tree, args); got != tc.work {
				t.Fatalf("work for %q = %v, want %v", args[30], got, tc.work)
			}
		})
	}
	args := map[int][]string{20: {"codex"}, 30: {"codex-code-mode-host", "--listen", "grpc+stdio://"}}
	if !srv.paneHasWorkDescendant(info, "claude", tree, args) {
		t.Fatal("the Code Mode Host exception is specific to Codex")
	}
	args[20] = []string{"bash"}
	if !srv.paneHasWorkDescendant(info, "codex", tree, args) {
		t.Fatal("helpers started by a launcher shell must still count as work")
	}
}

func TestPaneWorkDescendantsCodexLauncher(t *testing.T) {
	t.Parallel()
	srv := &Server{}
	info := PaneProcessInfo{
		ShellPID: 10, ForegroundGroupID: 20,
		ForegroundProcesses: []PaneProcess{{PID: 21, Name: "codex"}},
	}
	tree := []procTreeEntry{
		{PID: 20, PPID: 10, PGID: 20},
		{PID: 21, PPID: 20, PGID: 20},
		{PID: 30, PPID: 21, PGID: 30},
		{PID: 31, PPID: 21, PGID: 31},
		{PID: 32, PPID: 21, PGID: 32},
	}
	args := map[int][]string{
		20: {"node", "/opt/bin/codex.js"}, 21: {"/opt/bin/codex", "resume"},
		30: {"codex-code-mode-host", "--listen", "grpc+stdio://"},
		31: {"node", "./mcp/server.mjs"}, 32: {"node", "./mcp/launch.mjs"},
	}
	if srv.paneHasWorkDescendant(info, "codex", tree, args) {
		t.Fatal("the npm wrapper, foreground CLI and persistent helpers should be idle")
	}
	for _, tc := range []struct {
		name string
		ppid int
	}{
		{"sibling job", 21},
		{"code mode job", 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withJob := append(slices.Clone(tree), procTreeEntry{PID: 40, PPID: tc.ppid, PGID: 40})
			withArgs := make(map[int][]string, len(args)+1)
			for pid, argv := range args {
				withArgs[pid] = slices.Clone(argv)
			}
			withArgs[40] = []string{"go", "test", "./..."}
			if !srv.paneHasWorkDescendant(info, "codex", withJob, withArgs) {
				t.Fatalf("missed background job under PID %d", tc.ppid)
			}
		})
	}
}

func TestPaneWorkDescendantsCodexProfile(t *testing.T) {
	t.Parallel()
	const profile = "custom-cli"
	srv := &Server{dataDir: t.TempDir()}
	writeTestBridgeTUIPlugin(t, srv.dataDir, profile, profile, "codex")
	for _, tc := range []struct {
		name string
		cli  PaneProcess
	}{
		{"native CLI", PaneProcess{PID: 21, Argv: []string{"node", "/opt/bin/codex"}}},
		{"profile binary", PaneProcess{PID: 21, Argv: []string{"/opt/bin/" + profile}}},
		{"profile title", PaneProcess{PID: 21, Name: profile, Argv: []string{"node", "wrapper.js"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := PaneProcessInfo{
				ShellPID: 10, ForegroundGroupID: 20,
				ForegroundProcesses: []PaneProcess{tc.cli},
			}
			tree := []procTreeEntry{
				{PID: 20, PPID: 10, PGID: 20},
				{PID: 21, PPID: 20, PGID: 20},
				{PID: 30, PPID: 21, PGID: 30},
			}
			args := map[int][]string{20: {"sh"}, 21: slices.Clone(tc.cli.Argv), 30: {"codex-code-mode-host"}}
			if srv.paneHasWorkDescendant(info, profile, tree, args) {
				t.Fatal("a detect_as codex profile should settle with only its Code Mode Host")
			}
			tree = append(tree, procTreeEntry{PID: 40, PPID: 30, PGID: 40})
			args[40] = []string{"sleep", "30"}
			if !srv.paneHasWorkDescendant(info, profile, tree, args) {
				t.Fatal("missed a job launched by the profile's Code Mode Host")
			}
		})
	}
}

func TestWorkerGCLocalProcessAndExplicitStop(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("requires local Unix process inspection")
	}
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "sh", "-c", "sleep 30 & child=$!; echo \"$child\"; read _; kill \"$child\"; wait \"$child\"")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || pid <= 1 {
		t.Fatalf("test command did not report a child PID: %q", line)
	}

	now := time.Now().UTC()
	old := now.Add(-3 * time.Hour)
	const pane = "w1:p1"
	node := &gcMockNode{
		panes: []gcMockPane{{
			name: "worker", paneID: pane, wsID: "w1", kind: "claude", status: "idle", sess: "session", screen: "❯ ",
		}},
		processInfo: map[string]PaneProcessInfo{pane: {ShellPID: cmd.Process.Pid}},
	}
	srv, sp := newWorkerGCTestEnv(t, node, nil)
	w := &Worker{
		Name: "worker", PaneID: pane, WorkspaceID: "w1", Kind: "claude", Status: workerStatusIdle,
		CreatedBy: routerName, CreatedAt: old, IdleSince: &old, Session: "session", Thread: mainThread,
	}
	sp.st.Workers[w.Name] = w
	live := map[string]liveAgent{w.Name: {Pane: pane, Status: "idle"}}
	answered := map[string]bool{"": true}

	if got := sp.runWorkerGCSweep(ctx, live, answered, now); got != 0 || w.Ended || len(node.closedWS) != 0 {
		t.Fatalf("GC closed a live child: closed=%v worker=%+v", node.closedWS, w)
	}
	if got := sp.runEmergencyWorkerGCSweep(ctx, live, answered, "", time.Minute, "memory", now); got != 0 || w.Ended {
		t.Fatalf("emergency hibernation closed a live child: closed=%v worker=%+v", node.closedWS, w)
	}

	sp.mu.Lock()
	w.Status = workerStatusWorking
	sp.initWorkerRetryMapsLocked()
	sp.workerBaseline[w.Name] = workerTurnBaseline{deliveredAt: now, resumed: true}
	sp.workerTurnAt[w.Name] = now
	sp.mu.Unlock()
	sp.testSettleWorker(ctx, w, false, workerStatusIdle, false)
	if w.Status != workerStatusWaiting || len(sp.st.Triggers) != 0 {
		t.Fatalf("settled with a live child: status=%s triggers=%+v", w.Status, sp.st.Triggers)
	}
	probes := node.processCalls
	if status, result := srv.stopWorker(ctx, w.Name, false); status != 200 || !w.Stopped || len(node.closedWS) != 1 {
		t.Fatalf("explicit stop failed: status=%d result=%+v closed=%v", status, result, node.closedWS)
	}
	if node.processCalls != probes {
		t.Fatalf("explicit stop consulted background process check: calls=%d, want %d", node.processCalls, probes)
	}
}

func TestPaneWorkDescendantsPersistentHelpersAndFalsePositives(t *testing.T) {
	t.Parallel()
	srv := &Server{}

	t.Run("CLI MCP subcommands, versioned runtimes, package paths, LSPs, stdio servers, and gitstatusd stay idle", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			kind string
			argv []string
		}{
			{"cli mcp subcommand", "claude", []string{"agent-browser", "mcp"}},
			{"cli mcp single title", "claude", []string{"agent-browser mcp"}},
			{"cli mcp with flag", "claude", []string{"agent-browser", "mcp", "--headless"}},
			{"cli mcp serve", "codex", []string{"/usr/local/bin/tool-cli", "mcp", "serve"}},
			{"docker mcp gateway", "claude", []string{"docker", "mcp", "gateway", "run"}},
			{"cli start-mcp-server", "claude", []string{"serena", "start-mcp-server"}},
			{"cli --mcp flag", "claude", []string{"/opt/bin/custom-cli", "--mcp"}},
			{"env wrapped cli mcp", "claude", []string{"env", "FOO=1", "agent-browser", "mcp"}},
			{"env -S wrapped cli mcp", "claude", []string{"env", "-S", "FOO=1 agent-browser mcp"}},
			{"python3.11 mcp module", "claude", []string{"python3.11", "-m", "mcp_server_example"}},
			{"node scoped playwright mcp cli", "claude", []string{"node", "/home/u/.npm/_npx/123/node_modules/@playwright/mcp/cli.js"}},
			{"node scoped context7 mcp dist", "claude", []string{"node", "/home/u/.npm/_npx/123/node_modules/@upstash/context7-mcp/dist/index.js"}},
			{"python site-packages mcp server", "codex", []string{"python3.12", "/opt/venv/lib/python3.12/site-packages/mcp_server_git/server.py"}},
			{"gopls lsp binary", "claude", []string{"gopls"}},
			{"gopls serve", "claude", []string{"/usr/local/bin/gopls", "serve"}},
			{"rust-analyzer lsp", "claude", []string{"rust-analyzer"}},
			{"clangd lsp", "claude", []string{"clangd"}},
			{"node typescript language server", "claude", []string{"node", "/opt/bin/typescript-language-server", "--stdio"}},
			{"python pyright langserver", "claude", []string{"python3.11", "/opt/bin/pyright-langserver", "--stdio"}},
			{"deno lsp subcommand", "claude", []string{"deno", "lsp"}},
			{"ruff server subcommand", "claude", []string{"ruff", "server"}},
			{"custom stdio server flag", "claude", []string{"node", "/opt/custom-plugin/index.js", "--stdio"}},
			{"custom transport stdio flag", "codex", []string{"/usr/local/bin/custom-bridge", "--transport", "stdio"}},
			{"zsh gitstatusd helper", "claude", []string{"/home/u/.cache/gitstatus/gitstatusd-linux-x86_64", "-G", "v1.5.4"}},
			{"calico turn tools", "claude", []string{"/home/u/.local/bin/calico", "_tools", "turn"}},
			{"calico session tools", "claude", []string{"calico", "_tools", "session", "/home/u/.calico/asks.sock"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				info := PaneProcessInfo{
					ShellPID: 10, ForegroundGroupID: 20,
					ForegroundProcesses: []PaneProcess{{PID: 20, Name: tc.kind, Argv: []string{tc.kind}}},
				}
				tree := []procTreeEntry{
					{PID: 20, PPID: 10, PGID: 20},
					{PID: 30, PPID: 20, PGID: 20},
					{PID: 31, PPID: 30, PGID: 30}, // helper child daemon
				}
				args := map[int][]string{
					20: {tc.kind},
					30: tc.argv,
					31: {"helper-worker"},
				}
				if srv.paneHasWorkDescendant(info, tc.kind, tree, args) {
					t.Fatalf("persistent helper %q falsely counted as active work", tc.argv)
				}
			})
		}
	})

	t.Run("real jobs mentioning mcp/lsp in env or args still count as active work", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			argv []string
		}{
			{"env var with mcp prefix running sleep", []string{"env", "MCP_DEBUG=1", "sleep", "30"}},
			{"grep searching for mcp", []string{"grep", "mcp", "app.log"}},
			{"go test mcp package", []string{"go", "test", "./mcp/..."}},
			{"cat mcp script", []string{"cat", "./mcp/server.mjs"}},
			{"git log mentioning mcp", []string{"git", "log", "--grep", "mcp"}},
			{"background sleep job", []string{"sleep", "60"}},
			{"plain server without stdio", []string{"node", "./server.mjs"}},
			{"calico itself", []string{"/home/u/.local/bin/calico", "serve"}},
			{"calico tools of no such kind", []string{"calico", "_tools", "run"}},
			{"calico turn tools with more", []string{"calico", "_tools", "turn", "x"}},
			{"calico session tools with no socket", []string{"calico", "_tools", "session"}},
			{"another program's _tools", []string{"/opt/calico/build", "_tools", "turn"}},
			{"a shell naming them", []string{"sh", "-c", "calico _tools turn"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				info := PaneProcessInfo{
					ShellPID: 10, ForegroundGroupID: 20,
					ForegroundProcesses: []PaneProcess{{PID: 20, Name: "claude", Argv: []string{"claude"}}},
				}
				tree := []procTreeEntry{
					{PID: 20, PPID: 10, PGID: 20},
					{PID: 30, PPID: 20, PGID: 30},
				}
				args := map[int][]string{20: {"claude"}, 30: tc.argv}
				if !srv.paneHasWorkDescendant(info, "claude", tree, args) {
					t.Fatalf("real background job %q was missed", tc.argv)
				}
			})
		}
	})

	t.Run("flag and env wrapped native agent launchers settle cleanly", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			kind string
			argv []string
		}{
			{"node flags before claude", "claude", []string{"node", "--no-warnings", "--max-old-space-size=4096", "/usr/local/bin/claude", "--resume", "abc"}},
			{"env and node flags before claude", "claude", []string{"env", "FOO=1", "node", "--no-warnings", "/usr/local/bin/claude"}},
			{"claude.exe symlink target", "claude", []string{"/opt/lib/node_modules/@anthropic-ai/claude-code/bin/claude.exe"}},
			{"claude-code cli.js", "claude", []string{"node", "/opt/lib/node_modules/@anthropic-ai/claude-code/cli.js"}},
			{"node codex.js wrapper", "codex", []string{"node", "--no-warnings", "/opt/bin/codex.js", "resume"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				info := PaneProcessInfo{
					ShellPID: 10, ForegroundGroupID: 20,
					ForegroundProcesses: []PaneProcess{{PID: 21, Name: "node", Argv: tc.argv}},
				}
				tree := []procTreeEntry{
					{PID: 20, PPID: 10, PGID: 20}, // wrapper shell
					{PID: 21, PPID: 20, PGID: 20}, // wrapped native agent
					{PID: 30, PPID: 21, PGID: 20}, // persistent MCP server
				}
				args := map[int][]string{
					20: {"sh", "/opt/bin/launch.sh"},
					21: tc.argv,
					30: {"agent-browser", "mcp"},
				}
				if srv.paneHasWorkDescendant(info, tc.kind, tree, args) {
					t.Fatalf("wrapped native agent %q falsely counted as work", tc.argv)
				}
			})
		}
		if matchesNativeAgentProcess("claude", PaneProcess{Name: "node", Argv: []string{"node", "-e", "console.log('claude')"}}) {
			t.Fatal("node -e inline script must not match native claude process")
		}
	})

	t.Run("real background shell alongside MCP and LSP still counts as active work", func(t *testing.T) {
		t.Parallel()
		info := PaneProcessInfo{
			ShellPID: 10, ForegroundGroupID: 20,
			ForegroundProcesses: []PaneProcess{{PID: 20, Name: "claude", Argv: []string{"claude"}}},
		}
		tree := []procTreeEntry{
			{PID: 20, PPID: 10, PGID: 20}, // claude
			{PID: 30, PPID: 20, PGID: 20}, // agent-browser mcp
			{PID: 31, PPID: 20, PGID: 20}, // gopls
			{PID: 40, PPID: 20, PGID: 40}, // background zsh -c
			{PID: 41, PPID: 40, PGID: 40}, // sleep 5
		}
		args := map[int][]string{
			20: {"claude"},
			30: {"agent-browser", "mcp"},
			31: {"gopls"},
			40: {"/usr/bin/zsh", "-c", "sleep 5"},
			41: {"sleep", "5"},
		}
		if !srv.paneHasWorkDescendant(info, "claude", tree, args) {
			t.Fatal("active background shell alongside MCP/LSP must still count as work")
		}
	})
}

func TestPaneWorkDescendantsClaudeGitWatcher(t *testing.T) {
	t.Parallel()
	srv := &Server{}
	info := PaneProcessInfo{
		ShellPID: 10, ForegroundGroupID: 20,
		ForegroundProcesses: []PaneProcess{{PID: 20, Name: "claude", Argv: []string{"claude"}}},
	}
	// Abridged from a live Claude Code session.
	git := []string{"/usr/bin/git", "-c", "protocol.ext.allow=never",
		"-c", `core.alternateRefsCommand=f() { git --git-dir="$1" for-each-ref --format='%(objectname)'; }; f`,
		"-c", "gc.auto=0", "--literal-pathspecs", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=",
		"-c", "core.safecrlf=false"}
	gitCmd := func(sub ...string) []string { return append(slices.Clone(git), sub...) }
	watch := func(script string, cmd ...string) []string {
		return append([]string{"/bin/sh", "-c", script, "sh"}, cmd...)
	}
	daemon := gitCmd("fsmonitor--daemon", "run")
	watcher := watch(claudeGitWatchScript, daemon...)
	forms := map[string]func([]string) []string{
		"proc argv":  slices.Clone[[]string],
		"ps command": func(argv []string) []string { return strings.Fields(strings.Join(argv, " ")) },
	}
	for form, argvOf := range forms {
		t.Run(form, func(t *testing.T) {
			tree := []procTreeEntry{
				{PID: 20, PPID: 10, PGID: 20}, // claude
				{PID: 30, PPID: 20, PGID: 30}, // watchdog shell
				{PID: 31, PPID: 30, PGID: 30}, // stopper subshell, same argv
				{PID: 32, PPID: 30, PGID: 30}, // git fsmonitor--daemon run
			}
			args := map[int][]string{20: {"claude"}, 30: argvOf(watcher), 31: argvOf(watcher), 32: argvOf(daemon)}
			if srv.paneHasWorkDescendant(info, "claude", tree, args) {
				t.Fatal("Claude's Git file watcher subtree counted as work")
			}
			for _, tc := range []struct {
				name string
				argv []string
			}{
				{"watchdog around git fetch", watch(claudeGitWatchScript, gitCmd("fetch", "origin")...)},
				{"watchdog around git log grep", watch(claudeGitWatchScript, gitCmd("log", "--grep", "fsmonitor--daemon run")...)},
				{"watchdog around another command", watch(claudeGitWatchScript, "make", "-c", "x=1", "fsmonitor--daemon", "run")},
				{"extended watchdog script", watch(claudeGitWatchScript+"; sleep 60", daemon...)},
				{"script quoting the watcher", []string{"/bin/zsh", "-lc", "echo '" + strings.Join(watcher, " ") + "'; sleep 60"}},
				{"git job with Claude's options", gitCmd("fetch", "origin")},
				{"search for the watcher", []string{"rg", "-F", "fsmonitor--daemon run", "."}},
			} {
				job := map[int][]string{20: {"claude"}, 30: argvOf(tc.argv)}
				if !srv.paneHasWorkDescendant(info, "claude", tree[:2], job) {
					t.Errorf("%s: job %q was treated as the Git file watcher", tc.name, job[30])
				}
			}
		})
	}
}

func TestPaneHelperProcess(t *testing.T) {
	if os.Getenv("CALICO_TEST_PANE_HELPER") != "1" {
		return
	}
	fmt.Println(os.Getpid())
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func TestWorkerSettleWithRealPersistentHelperAndQuietLegitWaiting(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("requires local Unix process inspection")
	}
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	goplsLink := filepath.Join(t.TempDir(), "gopls")
	if err := os.Symlink(testBin, goplsLink); err != nil {
		t.Fatal(err)
	}

	// Start a pane shell holding a real persistent `gopls` child (no work jobs).
	// It runs in the foreground: dash gives a background job /dev/null as stdin.
	shellCmd := exec.CommandContext(ctx, "sh", "-c",
		`CALICO_TEST_PANE_HELPER=1 "$1" -test.run=^TestPaneHelperProcess$; :`,
		"sh", goplsLink,
	)
	stdin, err := shellCmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := shellCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := shellCmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = shellCmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if pid, perr := strconv.Atoi(strings.TrimSpace(line)); perr != nil || pid <= 1 {
		t.Fatalf("helper child PID = %q, err=%v", line, perr)
	}
	if n := len(listDescendantProcs(shellCmd.Process.Pid)); n != 1 {
		t.Fatalf("pane shell has %d live descendants, want gopls", n)
	}

	t0 := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	var clkMu sync.Mutex
	curNow := t0
	setNow := func(ts time.Time) { clkMu.Lock(); curNow = ts; clkMu.Unlock() }

	const pane = "w1:p1"
	node := &gcMockNode{
		panes: []gcMockPane{{
			name: "wk-lsp", paneID: pane, wsID: "w1", kind: "claude", status: "done",
			screen: "Audit complete; ready for review.\n❯\u00a0Try \"ask a follow-up\"\n  ⏵⏵ bypass permissions on (shift+tab to cycle)\n",
		}},
		processInfo: map[string]PaneProcessInfo{pane: {ShellPID: shellCmd.Process.Pid}},
	}
	_, sp := newWorkerGCTestEnv(t, node, nil)
	sp.nowFn = func() time.Time { clkMu.Lock(); defer clkMu.Unlock(); return curNow }
	sp.workerBgRecheckInterval = 5 * time.Second
	sp.st.Workers["wk-lsp"] = &Worker{
		Name: "wk-lsp", Kind: "claude", Cwd: "/tmp", Task: "audit code",
		Thread: mainThread, PaneID: pane, WorkspaceID: "w1",
		CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: workerStatusWorking,
	}

	// 1. Worker with only persistent gopls settles immediately to done and notifies Router.
	sp.tick(ctx)
	sp.mu.Lock()
	if got := sp.st.Workers["wk-lsp"].Status; got != workerStatusDone {
		sp.mu.Unlock()
		t.Fatalf("worker with only persistent gopls settled to %q, want done", got)
	}
	if len(sp.st.Triggers) != 1 || !strings.Contains(sp.st.Triggers[0].Text, "finished a turn") {
		sp.mu.Unlock()
		t.Fatalf("expected immediate finished-a-turn trigger, got %+v", sp.st.Triggers)
	}
	sp.mu.Unlock()

	// 2. Worker with a legitimate background footer stays quietly in waiting well past 30s
	//    (no premature waiting reminder), then notifies once background finishes.
	_, spBg, mockBg := newWorkerErrTestEnv(t, []workerErrMockPane{
		{name: "wk-bg", paneID: "w2:p1", wsID: "w2", kind: "codex", status: "working", cwd: "/tmp", screen: "Launching tests..."},
	})
	spBg.nowFn = func() time.Time { clkMu.Lock(); defer clkMu.Unlock(); return curNow }
	spBg.workerBgRecheckInterval = 5 * time.Second
	spBg.st.Workers["wk-bg"] = &Worker{
		Name: "wk-bg", Kind: "codex", Cwd: "/tmp", Task: "run long suite",
		Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2",
		CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: workerStatusWorking,
	}
	mockBg.setPane("wk-bg", "done", "Suite running in background.\n› \n  1 background terminal running · /ps to view\n  gpt-5 · 90% left · ~/repo\n")
	spBg.tick(ctx)
	for _, dt := range []time.Duration{35 * time.Second, 90 * time.Second, 5 * time.Minute} {
		setNow(t0.Add(dt))
		spBg.tick(ctx)
		spBg.mu.Lock()
		if spBg.st.Workers["wk-bg"].Status != workerStatusWaiting || len(spBg.st.Triggers) != 0 {
			spBg.mu.Unlock()
			t.Fatalf("legitimate background wait after %s must stay quiet in waiting: status=%q triggers=%+v",
				dt, spBg.st.Workers["wk-bg"].Status, spBg.st.Triggers)
		}
		spBg.mu.Unlock()
	}
	setNow(t0.Add(6 * time.Minute))
	mockBg.setPane("wk-bg", "done", "Suite passed.\n› \n  gpt-5 · 90% left · ~/repo\n")
	spBg.tick(ctx)
	// Beat 1 holds silently; Beat 2 (+4s) confirms settle and wakes Router.
	setNow(t0.Add(6*time.Minute + 4*time.Second))
	spBg.tick(ctx)
	spBg.mu.Lock()
	defer spBg.mu.Unlock()
	if spBg.st.Workers["wk-bg"].Status != workerStatusDone {
		t.Fatalf("status after background cleared = %q, want done", spBg.st.Workers["wk-bg"].Status)
	}
	if len(spBg.st.Triggers) != 1 || !strings.Contains(spBg.st.Triggers[0].Text, "Suite passed.") {
		t.Fatalf("expected 1 finished-a-turn trigger once background cleared, got %+v", spBg.st.Triggers)
	}
}

func TestPaneWorkDescendantsCodexAppServer(t *testing.T) {
	t.Parallel()
	srv := &Server{}
	info := PaneProcessInfo{
		ShellPID: 10, ForegroundGroupID: 20,
		ForegroundProcesses: []PaneProcess{{PID: 20, Name: "codex", Argv: []string{"/opt/bin/codex"}}},
	}

	t.Run("daemon and managed app-server chain stays idle", func(t *testing.T) {
		tree := []procTreeEntry{
			{PID: 20, PPID: 10, PGID: 20},
			{PID: 30, PPID: 20, PGID: 30},
			{PID: 31, PPID: 30, PGID: 31},
		}
		args := map[int][]string{
			20: {"/opt/bin/codex"},
			30: {"/opt/bin/codex", "app-server", "daemon", "pid-update-loop"},
			31: {"/opt/bin/codex", "app-server", "--listen", "unix://", "--analytics-default-enabled", "--managed-daemon"},
		}
		if srv.paneHasWorkDescendant(info, "codex", tree, args) {
			t.Fatal("codex app-server daemon chain should be treated as idle")
		}
	})

	t.Run("node wrapped codex app-server stays idle", func(t *testing.T) {
		tree := []procTreeEntry{
			{PID: 20, PPID: 10, PGID: 20},
			{PID: 30, PPID: 20, PGID: 30},
		}
		args := map[int][]string{
			20: {"/opt/bin/codex"},
			30: {"node", "/opt/bin/codex.js", "app-server", "--listen", "stdio://"},
		}
		if srv.paneHasWorkDescendant(info, "codex", tree, args) {
			t.Fatal("node-wrapped codex app-server should be treated as idle")
		}
	})

	t.Run("real job below app-server still counts as work", func(t *testing.T) {
		tree := []procTreeEntry{
			{PID: 20, PPID: 10, PGID: 20},
			{PID: 30, PPID: 20, PGID: 30},
			{PID: 40, PPID: 30, PGID: 40},
		}
		args := map[int][]string{
			20: {"/opt/bin/codex"},
			30: {"/opt/bin/codex", "app-server", "--listen", "unix://"},
			40: {"go", "test", "./..."},
		}
		if !srv.paneHasWorkDescendant(info, "codex", tree, args) {
			t.Fatal("background job under codex app-server must still count as work")
		}
	})

	t.Run("codex exec still counts as work", func(t *testing.T) {
		tree := []procTreeEntry{
			{PID: 20, PPID: 10, PGID: 20},
			{PID: 30, PPID: 20, PGID: 30},
		}
		args := map[int][]string{
			20: {"/opt/bin/codex"},
			30: {"/opt/bin/codex", "exec", "run tests"},
		}
		if !srv.paneHasWorkDescendant(info, "codex", tree, args) {
			t.Fatal("codex exec subcommand must still count as active work")
		}
	})

	t.Run("app-server under shell or non-codex agent still counts as work", func(t *testing.T) {
		tree := []procTreeEntry{
			{PID: 20, PPID: 10, PGID: 20},
			{PID: 30, PPID: 20, PGID: 30},
		}
		shellArgs := map[int][]string{
			20: {"bash"},
			30: {"/opt/bin/codex", "app-server", "--listen", "stdio://"},
		}
		shellInfo := PaneProcessInfo{ShellPID: 10, ForegroundGroupID: 20}
		if !srv.paneHasWorkDescendant(shellInfo, "codex", tree, shellArgs) {
			t.Fatal("app-server launched by a shell must still count as work")
		}
		codexArgs := map[int][]string{
			20: {"/opt/bin/codex"},
			30: {"/opt/bin/codex", "app-server", "--listen", "stdio://"},
		}
		if !srv.paneHasWorkDescendant(info, "claude", tree, codexArgs) {
			t.Fatal("app-server exception must be specific to codex workers")
		}
	})
}

func TestCodexOneShotSettlesAndHibernatesWithAppServer(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("requires local Unix process inspection")
	}
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tmpDir := t.TempDir()
	stubSrc := filepath.Join(tmpDir, "stub.go")
	codexBin := filepath.Join(tmpDir, "codex")
	// Run bare, the stub is the TUI: it starts its app-server, then reports its PID.
	if err := os.WriteFile(stubSrc, []byte(`package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
)

func main() {
	if len(os.Args) == 1 {
		srv := exec.Command(os.Args[0], "app-server", "--listen", "unix://", "--managed-daemon")
		srv.Stdin = os.Stdin
		if err := srv.Start(); err != nil {
			panic(err)
		}
		fmt.Println(os.Getpid())
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", codexBin, stubSrc).CombinedOutput(); err != nil {
		t.Fatalf("build codex stub: %v\n%s", err, out)
	}

	// A pane shell hosts the foreground `codex`, which keeps a persistent
	// `codex app-server` child. The `:` stops sh from replacing itself with codex.
	shellCmd := exec.CommandContext(ctx, "sh", "-c", `"$1"; :`, "sh", codexBin)
	stdin, err := shellCmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := shellCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := shellCmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = shellCmd.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	codexPID, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || codexPID <= 1 {
		t.Fatalf("codex PID = %q, err=%v", line, err)
	}
	if n := len(listDescendantProcs(shellCmd.Process.Pid)); n != 2 {
		t.Fatalf("pane shell has %d live descendants, want codex and its app-server", n)
	}

	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	const pane = "w-codex-os:p1"
	const ws = "w-codex-os"
	const sess = "019c0000-0000-7000-8000-000000000001"
	node := &gcMockNode{
		panes: []gcMockPane{{
			name: "wk-codex-os", paneID: pane, wsID: ws, kind: "codex", status: "working", sess: sess,
			screen: "› Working...\n",
		}},
		processInfo: map[string]PaneProcessInfo{pane: {
			ShellPID:          shellCmd.Process.Pid,
			ForegroundGroupID: codexPID,
			ForegroundProcesses: []PaneProcess{{
				PID:  codexPID,
				Name: "codex",
				Argv: []string{codexBin},
			}},
		}},
	}
	_, sp := newWorkerGCTestEnv(t, node, nil)
	sp.nowFn = func() time.Time { return t0 }
	sp.workerOneShotGrace = 40 * time.Millisecond
	stopDrainTimingsMu.Lock()
	stopDrainTimingsOverride[sp] = stopDrainTimings{
		freshWindow: 90 * time.Second,
		maxWait:     250 * time.Millisecond,
		poll:        10 * time.Millisecond,
		idleSettle:  15 * time.Millisecond,
		escSettle:   10 * time.Millisecond,
	}
	stopDrainTimingsMu.Unlock()
	t.Cleanup(func() {
		sp.cancelAllWorkerOneShotRetires()
		stopDrainTimingsMu.Lock()
		delete(stopDrainTimingsOverride, sp)
		stopDrainTimingsMu.Unlock()
	})

	w := &Worker{
		Name: "wk-codex-os", Kind: "codex", Cwd: sp.dir, Task: "fix codex waiting",
		Thread: mainThread, PaneID: pane, WorkspaceID: ws, Session: sess,
		CreatedBy: routerName, CreatedAt: t0.Add(-time.Minute), Status: workerStatusWorking,
		OneShot: true,
	}
	sp.mu.Lock()
	sp.installWorkerGenerationLocked(w)
	sp.workerTurnAt[w.Name] = t0.Add(-30 * time.Second)
	sp.mu.Unlock()

	if err := sp.reportWorkerWithOpts(w.Name, pane, "all checks green", true); err != nil {
		t.Fatalf("reportWorkerWithOpts: %v", err)
	}

	node.mu.Lock()
	node.panes[0].status = "idle"
	node.panes[0].screen = "Done.\n› \n  gpt-5 · 90% left · ~/repo\n"
	node.mu.Unlock()

	sp.testSettleWorker(ctx, w, false, workerStatusIdle, false)

	sp.mu.Lock()
	settled := sp.st.Workers[w.Name].Status
	sp.mu.Unlock()
	if settled != workerStatusDone {
		t.Fatalf("settled status with persistent codex app-server = %q, want done", settled)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sp.mu.Lock()
		cur := sp.st.Workers[w.Name]
		done := cur != nil && cur.Ended && !cur.Hibernating && cur.WorkspaceID == "" && cur.Session == sess
		sp.mu.Unlock()
		if done {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	t.Fatalf("codex --oneshot worker did not auto-hibernate: %+v", sp.st.Workers[w.Name])
}

func TestHarness1221PaneHasLocalWorkACPBridge(t *testing.T) {
	t.Parallel()
	srv := &Server{}

	t.Run("idle ACP bridge panes with managed server and service hosts settle cleanly", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			kind string
			info PaneProcessInfo
			tree []procTreeEntry
			args map[int][]string
		}{
			{
				name: "doubao bridge with acp serve, file_utils_host, --type=service, and MCP",
				kind: "doubao",
				info: PaneProcessInfo{
					ShellPID: 10, ForegroundGroupID: 20,
					ForegroundProcesses: []PaneProcess{{PID: 20, Name: "calico", Argv: []string{"/home/u/.local/bin/calico", "_bridge", "doubao", "--name", "wk-db", "-y"}}},
				},
				tree: []procTreeEntry{
					{PID: 20, PPID: 10, PGID: 20},
					{PID: 30, PPID: 20, PGID: 30}, // doubao acp serve (separate PGID)
					{PID: 31, PPID: 30, PGID: 30}, // file_utils_host
					{PID: 32, PPID: 30, PGID: 30}, // doubao --type=service
					{PID: 33, PPID: 30, PGID: 33}, // persistent MCP helper
				},
				args: map[int][]string{
					20: {"/home/u/.local/bin/calico", "_bridge", "doubao", "--name", "wk-db", "-y"},
					30: {"/usr/local/bin/doubao", "acp", "serve", "-y", "--model", "auto"},
					31: {"/opt/doubao/file_utils_host"},
					32: {"/usr/local/bin/doubao", "--type=service"},
					33: {"node", "/opt/plugins/mcp/server.mjs", "--stdio"},
				},
			},
			{
				name: "cursor bridge with wrapper shell -> node cursor-agent acp -> node file_utils_host",
				kind: "cursor",
				info: PaneProcessInfo{ShellPID: 10, ForegroundGroupID: 20},
				tree: []procTreeEntry{
					{PID: 20, PPID: 10, PGID: 20},
					{PID: 30, PPID: 20, PGID: 30},
					{PID: 31, PPID: 30, PGID: 30},
					{PID: 32, PPID: 31, PGID: 30},
				},
				args: map[int][]string{
					20: {"calico", "_bridge", "cursor", "--name", "wk-cur", "--force"},
					30: {"/bin/sh", "/usr/local/bin/cursor-agent", "--force", "acp"},
					31: {"node", "/opt/cursor/index.js", "--force", "acp"},
					32: {"node", "/opt/cursor/dist/file_utils_host.js", "--type", "service"},
				},
			},
			{
				name: "pi bridge with pi --mode rpc",
				kind: "pi",
				info: PaneProcessInfo{ShellPID: 10, ForegroundGroupID: 20},
				tree: []procTreeEntry{
					{PID: 20, PPID: 10, PGID: 20},
					{PID: 30, PPID: 20, PGID: 30},
					{PID: 31, PPID: 30, PGID: 30},
				},
				args: map[int][]string{
					20: {"calico", "_bridge", "pi", "--approve"},
					30: {"/bin/sh", "/usr/local/bin/pi", "--mode", "rpc"},
					31: {"node", "/opt/pi/cli.js", "--mode", "rpc", "--approve"},
				},
			},
			{
				name: "env-wrapped custom ACP plugin bridge",
				kind: "custom-acp",
				info: PaneProcessInfo{ShellPID: 10, ForegroundGroupID: 20},
				tree: []procTreeEntry{
					{PID: 20, PPID: 10, PGID: 20},
					{PID: 30, PPID: 20, PGID: 30},
					{PID: 31, PPID: 30, PGID: 30},
				},
				args: map[int][]string{
					20: {"env", "FOO=1", "calico", "_bridge", "custom-acp", "--name", "wk-x"},
					30: {"/bin/sh", "/opt/custom/launcher.sh"},
					31: {"/opt/custom/custom-acp", "--acp"},
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if srv.paneHasWorkDescendant(tc.info, tc.kind, tc.tree, tc.args) {
					t.Fatalf("idle ACP bridge pane %q falsely reported active work", tc.name)
				}
			})
		}
	})

	t.Run("real user background jobs under ACP bridge or service host still count as active work", func(t *testing.T) {
		t.Parallel()
		baseInfo := PaneProcessInfo{
			ShellPID: 10, ForegroundGroupID: 20,
			ForegroundProcesses: []PaneProcess{{PID: 20, Name: "calico", Argv: []string{"calico", "_bridge", "doubao", "-y"}}},
		}
		baseTree := []procTreeEntry{
			{PID: 20, PPID: 10, PGID: 20},
			{PID: 30, PPID: 20, PGID: 30}, // doubao acp serve
			{PID: 31, PPID: 30, PGID: 30}, // file_utils_host
		}
		baseArgs := map[int][]string{
			20: {"calico", "_bridge", "doubao", "-y"},
			30: {"doubao", "acp", "serve", "-y"},
			31: {"/opt/doubao/file_utils_host"},
		}
		jobs := []struct {
			name string
			ppid int
			argv []string
		}{
			{"shell sleep under acp server", 30, []string{"sh", "-c", "sleep 60"}},
			{"go test under acp server", 30, []string{"go", "test", "./..."}},
			{"grep --type=service under acp server", 30, []string{"grep", "--type=service", "app.log"}},
			{"cat file_utils_host under acp server", 30, []string{"cat", "./file_utils_host"}},
			{"real command spawned beneath file_utils_host", 31, []string{"sleep", "30"}},
		}
		for _, tc := range jobs {
			t.Run(tc.name, func(t *testing.T) {
				tree := append(slices.Clone(baseTree), procTreeEntry{PID: 40, PPID: tc.ppid, PGID: 40})
				args := make(map[int][]string, len(baseArgs)+1)
				for k, v := range baseArgs {
					args[k] = slices.Clone(v)
				}
				args[40] = tc.argv
				if !srv.paneHasWorkDescendant(baseInfo, "doubao", tree, args) {
					t.Fatalf("real background job %q under ACP bridge was missed", tc.argv)
				}
			})
		}
	})
}

// A bridge that a job of the pane's agent runs must not make the job read as idle.
func TestPaneWorkBridgeUnderAJob(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"claude", "pi"} {
		agent := []string{"claude"}
		tree := []procTreeEntry{{PID: 20, PPID: 10}, {PID: 30, PPID: 20}, {PID: 40, PPID: 30}, {PID: 50, PPID: 40}, {PID: 60, PPID: 50}}
		if kind == "pi" {
			agent = []string{"calico", "_bridge", "pi"}
		}
		args := map[int][]string{
			20: agent, 30: {"pi", "--mode", "rpc"}, 40: {"bash", "-c", "go test ./..."}, 50: {"go", "test", "./..."}, 60: {"calico", "_bridge", "pi"},
		}
		if kind == "claude" {
			args[30] = []string{"bash", "-c", "make check"}
		}
		if !(&Server{}).paneHasWorkDescendant(PaneProcessInfo{ShellPID: 10, ForegroundGroupID: 20}, kind, tree, args) {
			t.Errorf("%s: a running job that starts a bridge reads as idle", kind)
		}
	}
}

// An idle session keeps its MCP servers, also those whose file name ends in a
// version; the same binary asked for one thing is work.
func TestVersionedMCPServerAndOneShots(t *testing.T) {
	t.Parallel()
	const mcp = "codebase-memory-mcp-0.13.0"
	for _, tc := range []struct {
		argv   []string
		server bool
	}{
		{[]string{mcp}, true},
		{[]string{"/opt/bin/codebase-memory-mcp-v1.2.3"}, true},
		{[]string{"/opt/bin/codebase-memory-mcp_1.0.0"}, true},
		{[]string{mcp + ".exe"}, true},
		{[]string{"env", "FOO=1", mcp, "--db", "/tmp/a.db", "--no-telemetry"}, true},
		{[]string{mcp, "mcp", "start"}, true},
		{[]string{mcp, "config"}, true},
		{[]string{mcp, "--db", "cli"}, true},
		{[]string{mcp, "--", "--help"}, true},
		{[]string{"mcp-server-git", "-v", "--repository", "/repo"}, true},
		{[]string{"node", "/opt/bin/foo-mcp-1.2.3.js", "--db", "/tmp/a.db"}, true},
		{[]string{"node", "/opt/bin/foo-mcp-1.2.3.js", "--", "cli"}, true},
		{[]string{"bun", "/opt/bin/foo-mcp-1.2.3.cjs", "--", "--", "cli"}, true},

		{[]string{mcp, "--help"}, false},
		{[]string{mcp, "-V"}, false},
		{[]string{mcp, "cli", "search_graph"}, false},
		{[]string{mcp, "cli", "--mcp"}, false},
		{[]string{mcp, "config", "get", "auto_watch"}, false},
		{[]string{mcp, "--db=test", "cli"}, false},
		{[]string{mcp, "--db", "test", "cli"}, false},
		{[]string{mcp, "-vv", "cli"}, false},
		{[]string{mcp, "--dry-run", "cli"}, false},
		{[]string{mcp, "-Hlocalhost", "cli"}, false},
		{[]string{"codebase-memory-mcp", "cli"}, false},
		{[]string{"node", "/opt/bin/foo-mcp-1.2.3.js", "cli", "--stdio"}, false},
		{[]string{"bun", "/opt/bin/foo-mcp-1.2.3.cjs", "--", "cli"}, false},
		{[]string{"node", "--title", "/opt/bin/foo-mcp-1.2.3.js", "/opt/bin/foo-mcp-1.2.3.js", "cli"}, false},
		{[]string{"foo-mcp-1"}, false},
		{[]string{"foo-mcp-1.2.3-beta"}, false},
		{[]string{"python3", "./worker.py", "--input", "foo-mcp-1.2.3"}, false},
	} {
		tree := []procTreeEntry{{PID: 20, PPID: 10}, {PID: 30, PPID: 20}}
		info := PaneProcessInfo{ShellPID: 10, ForegroundGroupID: 20, ForegroundProcesses: []PaneProcess{{PID: 20, Name: "claude", Argv: []string{"claude"}}}}
		work := (&Server{}).paneHasWorkDescendant(info, "claude", tree, map[int][]string{20: {"claude"}, 30: tc.argv})
		if paneMCPServer(tc.argv) != tc.server || panePersistentHelper(tc.argv) != tc.server || work == tc.server {
			t.Errorf("%q: mcp=%v helper=%v work=%v, want server=%v", tc.argv, paneMCPServer(tc.argv), panePersistentHelper(tc.argv), work, tc.server)
		}
	}
	shell := []string{"/bin/sh", "-c", "x"}
	if bridgedServer([]string{"my-agent", "--project", "acp"}, "custom-acp", shell) || !bridgedServer([]string{"my-agent", "--project", "demo", "acp"}, "custom-acp", shell) {
		t.Error("acp is the server's mode, not a flag's value")
	}
}

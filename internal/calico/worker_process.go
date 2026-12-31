package calico

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type localPaneWorkState int

const (
	// localPaneWorkQuiet means the local process tree was probed cleanly and
	// confirmed idle, or the pane is remote (where hub-local PID inspection
	// does not apply).
	localPaneWorkQuiet localPaneWorkState = iota
	// localPaneWorkActive means an active descendant job was detected.
	localPaneWorkActive
	// localPaneWorkUncertain means the pane is hub-local, but process
	// inspection failed (RPC error, invalid ShellPID, process-table error, or
	// timeout/cancellation) so shutdown paths must fail closed and not assume
	// quietness.
	localPaneWorkUncertain
)

// probeLocalPaneWork inspects the hub-local PTY shell process tree and returns
// a tri-state result so shutdown paths can refuse to close when local process
// inspection fails or times out, while remote panes retain their existing
// non-applicable semantics.
func (s *Server) probeLocalPaneWork(ctx context.Context, paneID, kind string) localPaneWorkState {
	if !isHubLocalPane(paneID) {
		return localPaneWorkQuiet
	}
	if s == nil || s.herdr == nil {
		return localPaneWorkUncertain
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// Long enough for a machine short of memory, where hibernating matters most.
	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()

	info, err := s.herdr.ProcessInfo(probeCtx, paneID)
	if err != nil || info.ShellPID <= 1 || probeCtx.Err() != nil {
		return localPaneWorkUncertain
	}
	descendants, err := listDescendantProcsErr(probeCtx, info.ShellPID)
	if err != nil || probeCtx.Err() != nil {
		return localPaneWorkUncertain
	}
	if len(descendants) == 0 {
		return localPaneWorkQuiet
	}
	args, err := paneProcessArgsErr(probeCtx, descendants)
	if err != nil || probeCtx.Err() != nil {
		return localPaneWorkUncertain
	}
	if s.paneHasWorkDescendantWithMode(info, kind, descendants, args, true) {
		return localPaneWorkActive
	}
	return localPaneWorkQuiet
}

// paneHasLocalWork checks the process tree rooted at the pane's own PTY
// shell. It is a best-effort probe for settlement and watchdog checks.
// Shutdown paths must use probeLocalPaneWork so probe failures are never
// treated as confirmed quietness.
func (s *Server) paneHasLocalWork(ctx context.Context, paneID, kind string) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return s.probeLocalPaneWork(ctx, paneID, kind) == localPaneWorkActive
}

func paneProcessArgs(ctx context.Context, descendants []procTreeEntry) map[int][]string {
	args, _ := paneProcessArgsErr(ctx, descendants)
	return args
}

// procCmdlineReader reads /proc/<pid>/cmdline on Linux. It is a seam so tests
// can simulate non-ENOENT read failures without spawning special processes.
var procCmdlineReader = func(pid int) ([]byte, error) {
	return os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
}

func paneProcessArgsErr(ctx context.Context, descendants []procTreeEntry) (map[int][]string, error) {
	args := make(map[int][]string, len(descendants))
	if runtime.GOOS == "linux" {
		for _, proc := range descendants {
			if ctx != nil && ctx.Err() != nil {
				return args, ctx.Err()
			}
			raw, err := procCmdlineReader(proc.PID)
			if err != nil {
				// ENOENT, or ESRCH once open, means the process exited between the
				// process-table scan and the cmdline read. Any other failure (EACCES/EPERM,
				// hidepid, ...) must surface so probeLocalPaneWork fails
				// closed as uncertain instead of treating a missing argv as
				// an idle tree.
				if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
					continue
				}
				return args, err
			}
			if len(raw) > 0 {
				args[proc.PID] = strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
			}
		}
		return args, nil
	}
	pids := make([]string, 0, len(descendants))
	for _, proc := range descendants {
		pids = append(pids, strconv.Itoa(proc.PID))
	}
	out, err := exec.CommandContext(ctx, "ps", "-ww", "-p", strings.Join(pids, ","), "-o", "pid=,command=").Output()
	if err != nil {
		return args, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			if pid, err := strconv.Atoi(fields[0]); err == nil {
				args[pid] = fields[1:]
			}
		}
	}
	return args, nil
}

func (s *Server) paneHasWorkDescendant(info PaneProcessInfo, kind string, descendants []procTreeEntry, args map[int][]string) bool {
	return s.paneHasWorkDescendantWithMode(info, kind, descendants, args, false)
}

func (s *Server) paneHasWorkDescendantWithMode(info PaneProcessInfo, kind string, descendants []procTreeEntry, args map[int][]string, liveFS bool) bool {
	parents := make(map[int]int, len(descendants))
	hasChild := make(map[int]bool, len(descendants))
	for _, proc := range descendants {
		parents[proc.PID] = proc.PPID
		hasChild[proc.PPID] = true
	}
	launchers := map[int]bool{}
	addLauncher := func(pid int) {
		for parents[pid] != 0 && !launchers[pid] {
			launchers[pid] = true
			pid = parents[pid]
		}
	}
	addLauncher(info.ForegroundGroupID)

	// A TUI profile can use its own name or the native CLI named by detect_as.
	detectKind := s.resolveTranscriptKind(kind)
	agentNames := agentTitleTokens(kind)
	if detectKind != kind {
		agentNames = append(agentNames, agentTitleTokens(detectKind)...)
	}
	isAgent := func(proc PaneProcess) bool {
		proc.Argv = processArgv(proc)
		return matchesNativeAgentProcess(detectKind, proc) ||
			slices.Contains(agentNames, paneCommandName(proc.Name)) ||
			(len(proc.Argv) > 0 && slices.Contains(agentNames, paneCommandName(proc.Argv[0])))
	}
	agents := map[int]bool{}
	// bridged is the provider of each `calico _bridge` and of the agent server
	// it runs, by pid.
	bridged := map[int]string{}
	for _, proc := range info.ForegroundProcesses {
		if isAgent(proc) {
			agents[proc.PID] = true
			addLauncher(proc.PID)
		}
	}

	for _, proc := range descendants {
		// The pane's own bridge comes first; one a job of its agent runs is work.
		if provider := calicoBridgeProvider(args[proc.PID]); provider != "" && provider == detectKind {
			bridged[proc.PID] = provider
			addLauncher(proc.PID)
			break
		}
	}

	// listDescendantProcs visits parents before their children. The launcher
	// chain and idle shells can contain jobs, so keep examining their children.
	codexHelpers := map[int]bool{}
	allowedShells := map[int]bool{}
	ignored := map[int]bool{}
	for _, proc := range descendants {
		argv := args[proc.PID]
		// The server a bridge runs stays between turns, as do its wrappers and
		// helper hosts; only what else runs under them is work.
		if provider := bridged[proc.PPID]; provider != "" && len(argv) > 0 &&
			(calicoBridgeProvider(args[proc.PPID]) == provider || bridgedServer(argv, provider, args[proc.PPID])) {
			launchers[proc.PID], bridged[proc.PID] = true, provider
		} else if launchers[proc.PPID] && agentServiceHost(argv) {
			launchers[proc.PID] = true
		}
		if launchers[proc.PID] || len(argv) == 0 {
			continue
		}
		if isAgyRelayCmd(argv) {
			if detectKind == "agy" && isAgyRelayArg(argv) && paneAgyRelayUnderAgent(proc.PID, proc.PPID, info.ShellPID, parents, launchers, agents, args) {
				// The agy TUI spawns its built-in bare `agy-relay` protocol sidecar
				// directly beneath itself. Exempt only the relay process itself on
				// that agent-owned chain (stopping at any user shell) and never mark
				// its subtree ignored so child jobs remain visible.
				continue
			}
			// Rejected agy-relay form (extra flags, non-agy kind, user shell,
			// or unrecognized/ignored parent): never fall through to generic
			// helper or ignored-parent exemption.
			return true
		}
		if paneAgentMemorySidecarArgvWithMode(argv, liveFS) {
			if proc.PPID == info.ShellPID || launchers[proc.PPID] || codexHelpers[proc.PPID] || allowedShells[proc.PPID] || ignored[proc.PPID] {
				// Agent-owned persistent MCP bundle (agentmemory/dist/standalone.*).
				// Skip ONLY the sidecar process itself — never add it to ignored
				// even when its parent is ignored — so real background jobs spawned
				// beneath it always remain detected as active work.
				continue
			}
			return true
		}
		if ignored[proc.PPID] || panePersistentHelperWithMode(argv, liveFS) {
			ignored[proc.PID] = true
			continue
		}
		// The foreground group leader can be a shell or an npm wrapper.
		if detectKind == "codex" && paneCodexHelper(argv) && (codexHelpers[proc.PPID] ||
			launchers[proc.PPID] && (agents[proc.PPID] || isAgent(PaneProcess{Argv: args[proc.PPID]}))) {
			codexHelpers[proc.PID] = true
			continue
		}
		if shellNamesSet[paneCommandName(argv[0])] && (hasChild[proc.PID] || !paneShellRunsCommand(argv[1:])) {
			allowedShells[proc.PID] = true
			continue
		}
		return true
	}
	return false
}

// calicoBridgeProvider is the provider argv, a `calico _bridge <provider>`, runs, or "".
func calicoBridgeProvider(argv []string) string {
	argv = normalizePaneArgv(argv)
	if len(argv) < 3 || strings.TrimSuffix(paneCommandName(argv[0]), ".exe") != "calico" || argv[1] != "_bridge" ||
		strings.HasPrefix(argv[2], "-") {
		return ""
	}
	return strings.ToLower(argv[2])
}

// bridgedServer reports whether argv, run by the shell or script wrapper a
// bridge started, is the agent server itself: by its ACP or RPC mode, or by
// the provider's name.
func bridgedServer(argv []string, provider string, parent []string) bool {
	argv, parent = normalizePaneArgv(argv), normalizePaneArgv(parent)
	if len(argv) == 0 || isNonServerUtility(paneCommandName(argv[0])) ||
		len(parent) == 0 || !shellNamesSet[paneCommandName(parent[0])] && !isScriptRuntime(paneCommandName(parent[0])) {
		return false
	}
	for i, arg := range argv[1:] {
		switch strings.ToLower(arg) {
		case "acp":
			if i == 0 || !takesValue(argv[i]) { // not the value of --project and the like
				return true
			}
		case "--acp", "--mode=rpc":
			return true
		case "--mode":
			if i+2 < len(argv) && strings.EqualFold(argv[i+2], "rpc") {
				return true
			}
		}
	}
	name, want := normalizedToolToken(argv[0]), normalizedToolToken(provider)
	return name == want || name == want+"-agent" || name == want+"-cli"
}

// agentServiceHost reports whether argv is a helper host an agent keeps
// between turns: file_utils_host, or its own binary with --type=service.
func agentServiceHost(argv []string) bool {
	argv = normalizePaneArgv(argv)
	if len(argv) == 0 || isNonServerUtility(paneCommandName(argv[0])) {
		return false
	}
	host := func(arg string) bool { return normalizedToolToken(arg) == "file-utils-host" }
	if host(argv[0]) || isScriptRuntime(paneCommandName(argv[0])) && slices.ContainsFunc(argv[1:], host) {
		return true
	}
	i := slices.Index(argv, "--type")
	return slices.Contains(argv, "--type=service") || i >= 0 && i+1 < len(argv) && argv[i+1] == "service"
}

// Codex keeps its stdio Code Mode Host and app-server daemon alive between
// turns. Their children can run jobs, so skip only the helpers themselves.
func paneCodexHelper(argv []string) bool {
	argv = normalizePaneArgv(argv)
	if len(argv) == 0 {
		return false
	}
	if paneCommandName(argv[0]) != "codex-code-mode-host" {
		if !matchesNativeAgentProcess("codex", PaneProcess{Argv: argv}) {
			return false
		}
		args := argv[1:]
		if isScriptRuntime(paneCommandName(argv[0])) { // node or bun running codex.js
			args = args[slices.Index(args, nodeScriptArg(args))+1:]
		}
		return len(args) > 0 && args[0] == "app-server"
	}
	var endpoint string
	switch {
	case len(argv) == 1:
		return true
	case len(argv) == 2 && strings.HasPrefix(argv[1], "--listen="):
		endpoint = strings.TrimPrefix(argv[1], "--listen=")
	case len(argv) == 3 && argv[1] == "--listen":
		endpoint = argv[2]
	default:
		return false
	}
	return endpoint == "grpc+stdio://" || endpoint == "stdio://" || endpoint == "stdio"
}

func paneCommandName(arg string) string {
	return strings.ToLower(strings.TrimLeft(filepath.Base(arg), "-"))
}

func isVersionedCommand(cmd, prefix string) bool {
	if !strings.HasPrefix(cmd, prefix) || len(cmd) <= len(prefix) {
		return false
	}
	for _, r := range cmd[len(prefix):] {
		if (r < '0' || r > '9') && r != '.' {
			return false
		}
	}
	return true
}

// unwrapEnvArgv is the command an env runs: past env's options (GNU's and BSD's; one taking a value has it next,
// attached, or ends a group of short ones), its NAME=value words, and the words of an -S string, split as a shell does.
func unwrapEnvArgv(argv []string) []string {
	for len(argv) > 0 && paneCommandName(argv[0]) == "env" {
		args := argv[1:]
		var next []string
	scan:
		for i := 0; i < len(args); i++ {
			arg := args[i]
			var name, val string
			var attached bool
			switch {
			case arg == "--":
				next = args[i+1:]
				for len(next) > 0 && strings.Contains(next[0], "=") { // assignments still come ahead of the command
					next = next[1:]
				}
				break scan
			case strings.HasPrefix(arg, "--"):
				if name, val, attached = strings.Cut(arg, "="); !slices.Contains([]string{"--unset", "--chdir", "--split-string", "--argv0"}, name) {
					continue
				}
			case strings.HasPrefix(arg, "-"):
				j := strings.IndexAny(arg[1:], "aCLPSUu") + 1 // the short options that take a value
				if j == 0 {
					continue
				}
				name, val, attached = "-"+arg[j:j+1], arg[j+1:], j+1 < len(arg)
			case strings.Contains(arg, "="):
				continue
			default:
				next = args[i:]
				break scan
			}
			if !attached {
				if i++; i >= len(args) {
					return nil
				}
				val = args[i]
			}
			if name == "-S" || name == "--split-string" {
				args, i = append(splitShellTokens(val), args[i+1:]...), -1
			}
		}
		argv = next
	}
	return argv
}

func normalizePaneArgv(argv []string) []string {
	if len(argv) == 1 {
		// Package runners and CLIs can replace argv[0] with a single title string
		// such as "npm exec @modelcontextprotocol/server-filesystem".
		argv = strings.Fields(argv[0])
	}
	return unwrapEnvArgv(argv)
}

func paneShellRunsCommand(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--rcfile", "--init-file", "-o", "+o", "-O", "+O":
			i++
			continue
		case "--":
			return i+1 < len(args)
		case "--command":
			return true
		}
		if !strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "+") ||
			(strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.Contains(arg, "c")) {
			return true
		}
	}
	return false
}

func isNonServerUtility(cmd string) bool {
	switch cmd {
	case "cat", "grep", "egrep", "fgrep", "rg", "find", "ls", "rm", "cp", "mv", "echo", "git":
		return true
	}
	return shellNamesSet[cmd]
}

func isScriptRuntime(cmd string) bool {
	switch cmd {
	case "node", "nodejs", "bun", "bunx", "deno", "python", "python3",
		"uv", "uvx", "pipx", "npm", "npx", "pnpm", "pnpx", "yarn",
		"tsx", "ts-node", "docker", "podman":
		return true
	}
	return isVersionedCommand(cmd, "python") || isVersionedCommand(cmd, "node")
}

func normalizedToolToken(arg string) string {
	name := strings.ReplaceAll(paneCommandName(arg), "_", "-")
	name, _, _ = strings.Cut(name, "@")
	switch ext := filepath.Ext(name); ext {
	case ".js", ".mjs", ".cjs", ".py", ".ts", ".exe":
		name = strings.TrimSuffix(name, ext)
	}
	return name
}

func packageNameFromPath(cleanSlashPath string) string {
	for _, root := range []string{"/node_modules/", "/site-packages/"} {
		if idx := strings.LastIndex(cleanSlashPath, root); idx >= 0 {
			parts := strings.Split(cleanSlashPath[idx+len(root):], "/")
			if len(parts) >= 2 && strings.HasPrefix(parts[0], "@") {
				return parts[1]
			}
			if len(parts) >= 1 {
				return parts[0]
			}
		}
	}
	return ""
}

func isMCPName(name string) bool {
	return name == "mcp" || strings.HasPrefix(name, "mcp-") ||
		strings.HasSuffix(name, "-mcp-server") || strings.HasSuffix(name, "-mcp") ||
		strings.HasSuffix(name, "-mcp-helper")
}

// mcpVersionRe is the version a server's file name can end in: codebase-memory-mcp-0.13.0.
var mcpVersionRe = regexp.MustCompile(`-v?\d+(?:\.\d+)+$`)

// isMCPArg reports whether arg names an MCP server.
func isMCPArg(arg string) bool {
	// Plugin entry points can launch a persistent server of their own.
	clean := filepath.Clean(arg)
	dir, file := filepath.Split(clean)
	if filepath.Base(dir) == "mcp" {
		stem, ext, _ := strings.Cut(file, ".")
		if (stem == "server" || stem == "launch") && ext != "" {
			return true
		}
	}
	slash := filepath.ToSlash(clean)
	if strings.HasPrefix(arg, "@modelcontextprotocol/") || strings.Contains(slash, "/@modelcontextprotocol/") {
		return true
	}
	if pkg := packageNameFromPath(slash); pkg != "" && isMCPName(normalizedToolToken(pkg)) {
		return true
	}
	return isMCPName(normalizedToolToken(arg))
}

// mcpEntryArgs is what argv hands the MCP server it runs by name, as its
// command or its script. ok is false when it runs none. Only here may the name
// end in a version: elsewhere foo-mcp-1.2.3 can be a file a job works on.
func mcpEntryArgs(argv []string, liveFS bool) (args []string, ok bool) {
	named := func(arg string) bool {
		return isMCPArg(arg) || isMCPName(mcpVersionRe.ReplaceAllString(normalizedToolToken(arg), ""))
	}
	cmd := paneCommandName(argv[0])
	if !isJSRuntimeCmd(cmd) {
		return argv[1:], named(argv[0])
	}
	i, _ := nodeScriptIndex(argv[1:])
	if i < 0 {
		return nil, false
	}
	script, args := argv[i+1], argv[i+2:]
	// It need not still exist: an update may have removed it. A bin shim
	// (npm/Homebrew/nvm/fnm) can name the server only where it leads.
	if !named(script) {
		if resolved, ok := resolveJSEntrypointPath(script, liveFS); !ok || !named(resolved) {
			return nil, false
		}
	}
	if cmd == "bun" && len(args) > 0 && args[0] == "--" { // Bun drops the first; a second is the script's own
		args = args[1:]
	}
	return args, true
}

// takesValue reports whether flag is a common one whose value is the next argument.
func takesValue(flag string) bool {
	switch flag {
	case "-p", "-C", "-m", "-f", "-o", "-H":
		return true
	}
	switch strings.ToLower(flag) {
	case "--project", "--profile", "--workspace", "--config", "--db", "--root",
		"--cwd", "--dir", "--workdir", "--data-dir", "--model", "--name",
		"--output", "--log-level", "--log", "--log-file", "--host", "--port",
		"--listen", "--addr", "--address", "--transport", "--file", "--target",
		"--env", "--session", "--thread", "--format", "--repo", "--socket":
		return true
	}
	return false
}

// mcpOneShot reports whether args have an MCP binary do one thing and exit: a
// cli, help or version subcommand, `config get`, or a help or version flag.
// -v is verbose, and -H a host.
func mcpOneShot(args []string) bool {
	if i := slices.Index(args, "--"); i >= 0 {
		args = args[:i]
	}
	seen := false // the first word is the subcommand
	for i := 0; i < len(args); i++ {
		arg := args[i]
		lower := strings.ToLower(arg)
		name, _, hasValue := strings.Cut(lower, "=")
		switch {
		case arg == "":
		case arg == "-h" || arg == "-V" || arg == "-?" || name == "--help" || name == "--version" || name == "--usage":
			return true
		case strings.HasPrefix(arg, "-"):
			switch lower {
			case "--quiet", "--verbose", "--debug", "--no-telemetry", "--stdio",
				"--mcp", "--mcp-server", "--headless", "--json", "--readonly", "--read-only":
				continue
			}
			short := !strings.HasPrefix(arg, "--")
			if hasValue || short && (strings.Trim(arg[1:], "qv") == "" || len(arg) > 2 && takesValue(arg[:2])) {
				continue
			}
			// An unknown flag's next word is taken for its value, but not cli.
			if takesValue(arg) || i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && !strings.EqualFold(args[i+1], "cli") {
				i++
			}
		case !seen:
			seen = true
			if lower == "cli" || lower == "help" || lower == "version" ||
				lower == "config" && i+1 < len(args) && (strings.EqualFold(args[i+1], "get") || strings.EqualFold(args[i+1], "list")) {
				return true
			}
		}
	}
	return false
}

func matchesServerSubcommand(args []string, verb string, follow ...string) bool {
	if len(args) == 0 || strings.ToLower(args[0]) != verb {
		return false
	}
	return len(args) == 1 || strings.HasPrefix(args[1], "-") || slices.Contains(follow, strings.ToLower(args[1]))
}

func paneMCPServer(argv []string) bool {
	return paneMCPServerArgv(normalizePaneArgv(argv))
}

func paneMCPServerArgv(argv []string) bool {
	return paneMCPServerArgvWithMode(argv, false)
}

// serverFlagArgs is the arguments of argv that may tell it is a server. Those
// after `--` are data, but a package launcher hands them to what it runs.
func serverFlagArgs(argv []string) []string {
	args := argv[1:]
	if i := slices.Index(args, "--"); i >= 0 && !slices.ContainsFunc(argv[:2], isPackageLauncher) {
		return args[:i]
	}
	return args
}

func isPackageLauncher(arg string) bool {
	stem, _, _ := strings.Cut(paneCommandName(arg), ".")
	return slices.Contains([]string{"npm", "npx", "pnpm", "pnpx", "yarn", "bunx", "corepack"}, strings.TrimSuffix(stem, "-cli"))
}

func paneMCPServerArgvWithMode(argv []string, liveFS bool) bool {
	if len(argv) == 0 {
		return false
	}
	cmd := paneCommandName(argv[0])
	if cmd == "codex-code-mode-host" || cmd == "agy-relay" {
		return false
	}
	if isJSRuntimeCmd(cmd) {
		// Non-script JS execution modes (stdin `-`, `-e`/`--eval`, `-p`/`--print`,
		// `-c`/`--check`, `--test`, `--run`, REPL, etc.) never qualify as a
		// persistent MCP server regardless of any trailing data arguments.
		script := nodeScriptArg(argv[1:])
		if script == "" {
			return false
		}
		// The agentmemory standalone bundle is the only helper exempted on a
		// parent-sensitive basis. A lexically bundle-shaped argument, including a
		// relative one, must never fall through to generic name or protocol-flag
		// matching, which would ignore the bundle's subtree.
		if isAgentMemoryStandalonePath(filepath.Clean(script)) {
			return paneAgentMemorySidecarArgvWithMode(argv, liveFS)
		}
	} else if paneAgentMemorySidecarArgvWithMode(argv, liveFS) {
		return true
	}
	if args, ok := mcpEntryArgs(argv, liveFS); ok {
		return !mcpOneShot(args)
	}
	// Any argument, not the script alone: launchers (tsx, pnpm dlx, bun x) take the
	// server as theirs. A flag after `--` is data.
	args := argv[1:]
	if i := slices.Index(args, "--"); i >= 0 {
		args = append(slices.Clone(args[:i]), slices.DeleteFunc(slices.Clone(args[i+1:]), func(a string) bool { return strings.HasPrefix(a, "-") })...)
	}
	if isScriptRuntime(cmd) && slices.ContainsFunc(args, isMCPArg) {
		return true
	}
	// Calico's own, beside each session it gives them (runTools).
	if cmd == "calico" && (slices.Equal(argv[1:], []string{"_tools", "turn"}) || len(argv) == 4 && slices.Equal(argv[1:3], []string{"_tools", "session"})) {
		return true
	}
	if isNonServerUtility(cmd) || len(argv) < 2 {
		return false
	}
	flagArgs := serverFlagArgs(argv)
	if len(flagArgs) == 0 {
		return false
	}
	switch strings.ToLower(flagArgs[0]) {
	case "mcp-server", "mcp_server", "serve-mcp", "start-mcp-server", "run-mcp-server":
		return true
	}
	if matchesServerSubcommand(flagArgs, "mcp", "serve", "start", "run", "stdio", "server", "gateway") {
		return true
	}
	return slices.Contains(flagArgs, "--mcp") || slices.Contains(flagArgs, "--mcp-server")
}

func isLSPName(arg string) bool {
	name := normalizedToolToken(arg)
	switch name {
	case "gopls", "rust-analyzer", "clangd", "jdtls", "zls", "vtsls", "solargraph",
		"intelephense", "pylsp", "omnisharp", "marksman", "tinymist", "csharp-ls",
		"terraform-ls", "haskell-language-server-wrapper":
		return true
	}
	return strings.HasSuffix(name, "-language-server") || strings.HasSuffix(name, "-languageserver") ||
		strings.HasSuffix(name, "-langserver") || strings.HasSuffix(name, "-lsp") || strings.HasPrefix(name, "lsp-")
}

// Claude Code runs its Git file watcher, `git … fsmonitor--daemon run`, under
// this parent-death watchdog. The stopper subshell keeps the same argv.
const claudeGitWatchScript = `exec 3<&0; "$@" & watcher=$!; (read -r _ <&3; kill 0) & stopper=$!; wait $watcher; kill $stopper`

func isJSRuntimeCmd(cmd string) bool {
	return cmd == "node" || cmd == "nodejs" || cmd == "bun" || isVersionedCommand(cmd, "node")
}

// isAgentMemoryStandalonePath reports whether arg ends with the exact three
// path segments "agentmemory/dist/standalone.{mjs,js,cjs}". It preserves exact
// path bytes (no whitespace trimming) so trailing-space filenames never alias.
func isAgentMemoryStandalonePath(arg string) bool {
	if arg == "" || strings.HasSuffix(filepath.ToSlash(arg), "/") {
		return false
	}
	clean := filepath.ToSlash(filepath.Clean(arg))
	if clean == "" || clean == "." || clean == "/" {
		return false
	}
	parts := strings.Split(strings.TrimSuffix(clean, "/"), "/")
	if len(parts) < 3 {
		return false
	}
	n := len(parts)
	base := strings.ToLower(parts[n-1])
	if base != "standalone.mjs" && base != "standalone.js" && base != "standalone.cjs" {
		return false
	}
	return strings.EqualFold(parts[n-3], "agentmemory") && strings.EqualFold(parts[n-2], "dist")
}

func pathHasParentTraversal(p string) bool {
	for _, seg := range strings.Split(filepath.ToSlash(p), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// resolveExistingRegularFile resolves absPath via EvalSymlinks and verifies
// that the resolved target currently exists and is a regular file (rejecting
// directories such as folder/index.js packages, deleted/dangling symlinks,
// symlink loops, and non-regular files).
func resolveExistingRegularFile(absPath string) (string, bool) {
	resolved, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return "", false
	}
	fi, err := os.Stat(resolved)
	if err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	return resolved, true
}

// resolveAbsolutePathNoDangling resolves an absolute path and verifies it is
// an existing regular file. In live process inspection ordinary symlinks
// (macOS /tmp -> /private/tmp, Homebrew/nvm/fnm shims, a symlinked home
// directory) are normal and resolve through EvalSymlinks rather than rejecting
// the path; the resolved target must still be an existing regular file, and
// callers additionally compare raw vs cleaned ".." resolution and exact
// agentmemory path segments. Offline classifier tests may use nonexistent
// synthetic paths, so their deepest existing ancestor is resolved to prevent
// parent-symlink spoofing.
func resolveAbsolutePathNoDangling(absPath string, liveFS bool) (string, bool) {
	if liveFS {
		return resolveExistingRegularFile(absPath)
	}
	resolved, err := filepath.EvalSymlinks(absPath)
	if err == nil {
		fi, serr := os.Stat(resolved)
		if serr != nil || !fi.Mode().IsRegular() {
			return "", false
		}
		return resolved, true
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if _, lerr := os.Lstat(absPath); lerr == nil {
		// Dangling symlink at target itself.
		return "", false
	}
	if pathHasParentTraversal(absPath) {
		return "", false
	}
	cur := absPath
	var tail []string
	for {
		_, lerr := os.Lstat(cur)
		if lerr == nil {
			break
		}
		if !errors.Is(lerr, fs.ErrNotExist) {
			return "", false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
	resolvedPrefix, perr := filepath.EvalSymlinks(cur)
	if perr != nil {
		return "", false
	}
	slices.Reverse(tail)
	return filepath.Join(append([]string{resolvedPrefix}, tail...)...), true
}

// resolveJSEntrypointPath resolves a JS runtime entrypoint while preserving
// exact script argument bytes (never trimming whitespace). When liveFS is true
// (live process probe), absolute paths must resolve to a verified existing
// regular file with lexical/OS agreement on any ".." segments. Relative paths
// are returned lexically without FS verification: /proc/<pid>/cwd reflects the
// current cwd rather than launch-time cwd (a job can call process.chdir), so
// generic helper callers rely on lexical names and explicit protocol flags,
// while the parent-sensitive agentmemory standalone classifier rejects relative
// paths itself via isAgentMemoryStandaloneArgWithMode.
func resolveJSEntrypointPath(script string, liveFS bool) (string, bool) {
	if script == "" || strings.HasSuffix(filepath.ToSlash(script), "/") {
		return "", false
	}
	if filepath.IsAbs(script) {
		if pathHasParentTraversal(script) {
			evalRaw, okRaw := resolveAbsolutePathNoDangling(script, liveFS)
			evalClean, okClean := resolveAbsolutePathNoDangling(filepath.Clean(script), liveFS)
			if !okRaw || !okClean || evalRaw != evalClean {
				return "", false
			}
			return evalClean, true
		}
		return resolveAbsolutePathNoDangling(script, liveFS)
	}
	// Relative entrypoints are returned lexically without FS verification:
	// the live cwd may differ from launch cwd after process.chdir, and the
	// generic helper classifiers match the lexical name/protocol flags. The
	// standalone bundle classifier rejects relative paths before calling this.
	return filepath.Clean(script), true
}

// isAgentMemoryStandaloneArg reports whether arg is the agentmemory standalone
// MCP bundle ("<prefix>/agentmemory/dist/standalone.{mjs,js,cjs}").
func isAgentMemoryStandaloneArg(arg string) bool {
	return isAgentMemoryStandaloneArgWithMode(arg, false)
}

func isAgentMemoryStandaloneArgWithMode(arg string, liveFS bool) bool {
	if !filepath.IsAbs(arg) {
		return false
	}
	resolved, ok := resolveJSEntrypointPath(arg, liveFS)
	if !ok || !filepath.IsAbs(resolved) {
		return false
	}
	if liveFS && !isAgentMemoryStandalonePath(filepath.Clean(arg)) {
		// Post-launch EvalSymlinks alone cannot prove what a non-bundle alias
		// pointed to when the process loaded its script.
		return false
	}
	return isAgentMemoryStandalonePath(resolved)
}

// isAgyRelayCmd reports whether argv invokes the agy-relay binary (with or
// without arguments).
func isAgyRelayCmd(argv []string) bool {
	norm := normalizePaneArgv(argv)
	return len(norm) > 0 && paneCommandName(norm[0]) == "agy-relay"
}

// isAgyRelayArg reports the bare native agy sidecar relay binary (argv0 is
// "agy-relay" or a path ending in it, with no extra command flags/arguments).
// It is a persistent protocol helper spawned by the agy TUI across idle turns.
func isAgyRelayArg(argv []string) bool {
	norm := normalizePaneArgv(argv)
	return len(norm) == 1 && paneCommandName(norm[0]) == "agy-relay"
}

// paneAgyRelayUnderAgent reports whether the agy-relay process at relayPID is
// directly owned by a recognized agy/Antigravity agent on its launcher chain.
// Walking stops immediately at the pane shell, any user shell (e.g. bash -c),
// missing argv, or any non-launcher process so user-launched relay commands
// remain classified as active work. `agents` contains foreground processes
// recognized through the worker kind's agent titles (including custom
// detect_as: agy plugin names), aligning this check with the codex path.
func paneAgyRelayUnderAgent(relayPID, ppid, shellPID int, parents map[int]int, launchers, agents map[int]bool, args map[int][]string) bool {
	pid := ppid
	seen := map[int]bool{relayPID: true}
	for depth := 0; pid > 0 && pid != shellPID && depth < 12; depth++ {
		if seen[pid] {
			break
		}
		seen[pid] = true
		pnorm := normalizePaneArgv(args[pid])
		if len(pnorm) == 0 {
			return false
		}
		if shellNamesSet[paneCommandName(pnorm[0])] {
			return false
		}
		if matchesNativeAgentProcess("agy", PaneProcess{Argv: pnorm}) || agents[pid] {
			return true
		}
		if !launchers[pid] {
			return false
		}
		next, ok := parents[pid]
		if !ok {
			break
		}
		pid = next
	}
	return false
}

// paneAgentMemorySidecarArgv reports an agentmemory standalone stdio MCP bundle
// ("<prefix>/agentmemory/dist/standalone.{mjs,js,cjs}"), either as argv0 or as
// the resolved JS entry point of a Node/Bun runtime (skipping leading runtime
// flags via nodeScriptArg, and never matching data arguments to other scripts
// or syntax checks such as `node --check`).
func paneAgentMemorySidecarArgv(argv []string) bool {
	return paneAgentMemorySidecarArgvWithMode(argv, false)
}

func paneAgentMemorySidecarArgvWithMode(argv []string, liveFS bool) bool {
	norm := normalizePaneArgv(argv)
	if len(norm) == 0 {
		return false
	}
	if isAgentMemoryStandaloneArgWithMode(norm[0], liveFS) {
		return true
	}
	if isJSRuntimeCmd(paneCommandName(norm[0])) {
		if script, sure := nodeScript(norm[1:]); sure && script != "" {
			return isAgentMemoryStandaloneArgWithMode(script, liveFS)
		}
	}
	return false
}

// claudeGitWatcher compares whitespace fields because macOS ps joins argv with
// spaces, which also splits Claude's -c values. Claude ends its global options
// with `-c key=value`, so `git log --grep …` and other subcommands never match.
func claudeGitWatcher(argv []string) bool {
	script := strings.Fields(claudeGitWatchScript)
	fields := strings.Fields(strings.Join(argv, " "))
	// sh -c <script> <$0> git … -c <key=value> fsmonitor--daemon run
	if len(fields) < len(script)+8 || paneCommandName(fields[0]) != "sh" || fields[1] != "-c" ||
		!slices.Equal(fields[2:2+len(script)], script) {
		return false
	}
	git := fields[3+len(script):]
	n := len(git)
	return paneCommandName(git[0]) == "git" && git[n-4] == "-c" && strings.Contains(git[n-3], "=") &&
		git[n-2] == "fsmonitor--daemon" && git[n-1] == "run"
}

// panePersistentHelper reports whether argv starts a persistent agent or shell
// infrastructure subtree (MCP server, LSP server, stdio protocol server, shell
// prompt daemon, or Claude's Git file watcher) that stays alive across idle turns.
func panePersistentHelper(argv []string) bool {
	return panePersistentHelperWithMode(argv, false)
}

func panePersistentHelperWithMode(argv []string, liveFS bool) bool {
	norm := normalizePaneArgv(argv)
	if len(norm) == 0 {
		return false
	}
	cmd := paneCommandName(norm[0])
	if cmd == "codex-code-mode-host" || cmd == "agy-relay" {
		return false
	}
	if isJSRuntimeCmd(cmd) {
		script := nodeScriptArg(norm[1:])
		if script == "" {
			return false
		}
		if isAgentMemoryStandalonePath(filepath.Clean(script)) {
			return paneAgentMemorySidecarArgvWithMode(norm, liveFS)
		}
		if resolved, ok := resolveJSEntrypointPath(script, liveFS); ok && isLSPName(resolved) {
			return true
		}
	}
	if args, ok := mcpEntryArgs(norm, liveFS); ok {
		return !mcpOneShot(args)
	}
	if cmd == "gitstatusd" || strings.HasPrefix(cmd, "gitstatusd-") || paneMCPServerArgvWithMode(norm, liveFS) || claudeGitWatcher(norm) {
		return true
	}
	// Note: the bare `agy-relay` sidecar is deliberately NOT matched here by
	// argv alone; paneHasWorkDescendant exempts it only beneath an agy agent
	// parent (see paneAgyRelayUnderAgent), mirroring the parent-restricted codex
	// helper handling so a plain shell running `agy-relay` stays real work.
	if isLSPName(norm[0]) || ((isScriptRuntime(cmd) || cmd == "java") && slices.ContainsFunc(norm[1:], isLSPName)) {
		return true
	}
	if isNonServerUtility(cmd) || len(norm) < 2 {
		return false
	}
	flagArgs := serverFlagArgs(norm)
	if len(flagArgs) == 0 {
		return false
	}
	sub := strings.ToLower(flagArgs[0])
	if sub == "lsp-proxy" || ((cmd == "ruff" || cmd == "ty") && sub == "server") ||
		matchesServerSubcommand(flagArgs, "lsp", "stdio", "serve", "start", "run") {
		return true
	}
	for i := 0; i < len(flagArgs); i++ {
		if flagArgs[i] == "--stdio" || flagArgs[i] == "--transport=stdio" ||
			(flagArgs[i] == "--transport" && i+1 < len(flagArgs) && flagArgs[i+1] == "stdio") {
			return true
		}
	}
	return false
}

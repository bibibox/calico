package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

// Windows Codex is a separate worker kind. A Windows executable can exchange
// stdio with WSL, but it cannot use a Linux PTY as a Windows console. Run the
// native Windows app-server and use the Linux Codex TUI as its remote client.
// The socket is private to this one pane; no TCP port or long-lived daemon is
// required, and the native Codex security/Computer Use settings are retained.
const windowsCodexKind = "windows-codex"
const windowsCodexSource = "calico:windows-codex"

func isWSL() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	b, err := os.ReadFile("/proc/sys/kernel/osrelease")
	return err == nil && strings.Contains(strings.ToLower(string(b)), "microsoft")
}

// WSLENV may explicitly export the Linux CODEX_HOME to Windows. The Windows
// backend must use its own user config and credentials, never the Linux store.
func windowsCodexEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		key, val, _ := strings.Cut(e, "=")
		switch key {
		case "CODEX_HOME":
			continue
		case "WSLENV":
			var entries []string
			for _, item := range strings.Split(val, ":") {
				name, _, _ := strings.Cut(item, "/")
				if name != "CODEX_HOME" && item != "" {
					entries = append(entries, item)
				}
			}
			e = "WSLENV=" + strings.Join(entries, ":")
		}
		out = append(out, e)
	}
	return out
}

// The worker's optional Calico report can explicitly target the originating
// WSL distro and Calico data directory instead of assuming the Windows
// user's default distro. These are paths/names, not credentials. Calling
// wsl.exe from a Codex turn remains subject to its normal permissions.
func windowsCodexBackendEnv(base []string, distro, calicoHome string) []string {
	env := windowsCodexEnv(base)
	out := make([]string, 0, len(env)+3)
	var exported []string
	for _, e := range env {
		key, value, _ := strings.Cut(e, "=")
		switch key {
		case "CALICO_WSL_DISTRO", "CALICO_WSL_HOME":
			continue
		case "WSLENV":
			for _, entry := range strings.Split(value, ":") {
				name, _, _ := strings.Cut(entry, "/")
				if entry != "" && name != "CALICO_WSL_DISTRO" && name != "CALICO_WSL_HOME" {
					exported = append(exported, entry)
				}
			}
		default:
			out = append(out, e)
		}
	}
	if distro != "" {
		out = append(out, "CALICO_WSL_DISTRO="+distro)
		exported = append(exported, "CALICO_WSL_DISTRO/w")
	}
	if calicoHome != "" {
		out = append(out, "CALICO_WSL_HOME="+calicoHome)
		exported = append(exported, "CALICO_WSL_HOME/w")
	}
	return append(out, "WSLENV="+strings.Join(exported, ":"))
}

func windowsCodexDistro(ctx context.Context) string {
	if distro := os.Getenv("WSL_DISTRO_NAME"); distro != "" {
		return distro
	}
	// systemd user services may not inherit WSL_DISTRO_NAME.
	root, err := wslCodexPath(ctx, "-w", "/")
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(root, `\`), `\`)
	if len(parts) >= 2 && (strings.EqualFold(parts[0], "wsl.localhost") || strings.EqualFold(parts[0], "wsl$")) {
		return parts[1]
	}
	return ""
}

func wslCodexPath(ctx context.Context, mode, path string) (string, error) {
	if path == "" {
		return "", errors.New("empty path")
	}
	b, err := exec.CommandContext(ctx, "wslpath", mode, path).Output()
	if err != nil {
		return "", fmt.Errorf("wslpath %s: %w", mode, err)
	}
	return strings.TrimSpace(string(b)), nil
}

// The Store package itself is often not executable outside its package. The
// desktop app installs a runnable copy under LocalAppData/OpenAI/Codex/bin.
// Discover it via the Windows user environment instead of assuming C: or a
// particular version/hash. A standalone codex.exe on Windows PATH also works.
const windowsCodexDiscoveryPS = `
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$ErrorActionPreference = 'SilentlyContinue'
$root = Join-Path $env:LOCALAPPDATA 'OpenAI\Codex\bin'
Get-ChildItem -LiteralPath $root -Directory | Sort-Object LastWriteTime -Descending | ForEach-Object {
  $exe = Join-Path $_.FullName 'codex.exe'
  if (Test-Path -LiteralPath $exe -PathType Leaf) { $exe }
}
Get-Command codex.exe -CommandType Application -All | ForEach-Object { $_.Source }
exit 0
`

func windowsCodexCandidates(ctx context.Context) []string {
	if p := strings.TrimSpace(os.Getenv("CALICO_WINDOWS_CODEX")); p != "" {
		if !filepath.IsAbs(p) {
			p, _ = wslCodexPath(ctx, "-u", p)
		}
		return []string{p}
	}
	ps, err := exec.LookPath("powershell.exe")
	if err != nil {
		ps = "/mnt/c/Windows/System32/WindowsPowerShell/v1.0/powershell.exe"
	}
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", windowsCodexDiscoveryPS)
	cmd.Env = windowsCodexEnv(os.Environ())
	b, err := cmd.Output()
	if err != nil {
		return nil
	}
	var candidates []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if p, err := wslCodexPath(ctx, "-u", line); err == nil && filepath.IsAbs(p) {
			candidates = append(candidates, p)
		}
	}
	return candidates
}

func windowsCodexFeatureEnabled(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[0] == "computer_use" && fields[len(fields)-1] == "true" {
			return true
		}
	}
	return false
}

type windowsCodexInstallation struct {
	bin, version, tui string
}

func discoverWindowsCodex(home string) (windowsCodexInstallation, error) {
	if !isWSL() {
		return windowsCodexInstallation{}, errors.New("Windows Codex requires WSL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	tui := findBin("codex", home)
	if tui == "" {
		return windowsCodexInstallation{}, errors.New("Linux Codex CLI is needed as the remote terminal client")
	}
	help, err := exec.CommandContext(ctx, tui, "--help").Output()
	if err != nil || !strings.Contains(string(help), "--remote") {
		return windowsCodexInstallation{}, errors.New("Linux Codex CLI does not support --remote")
	}
	for _, bin := range windowsCodexCandidates(ctx) {
		if !filepath.IsAbs(bin) || !strings.EqualFold(filepath.Ext(bin), ".exe") {
			continue
		}
		cmd := exec.CommandContext(ctx, bin, "--version")
		cmd.Env = windowsCodexEnv(os.Environ())
		v, err := cmd.Output()
		if err != nil || !strings.HasPrefix(strings.TrimSpace(string(v)), "codex-cli ") {
			continue
		}
		cmd = exec.CommandContext(ctx, bin, "features", "list")
		cmd.Env = windowsCodexEnv(os.Environ())
		features, err := cmd.Output()
		if err != nil || !windowsCodexFeatureEnabled(string(features)) {
			continue
		}
		cmd = exec.CommandContext(ctx, bin, "app-server", "--help")
		cmd.Env = windowsCodexEnv(os.Environ())
		serverHelp, err := cmd.Output()
		if err == nil && strings.Contains(string(serverHelp), "--listen") && strings.Contains(string(serverHelp), "stdio://") {
			return windowsCodexInstallation{bin: bin, version: strings.TrimSpace(string(v)), tui: tui}, nil
		}
	}
	return windowsCodexInstallation{}, errors.New("no runnable Windows Codex CLI with computer_use enabled (set CALICO_WINDOWS_CODEX if installed outside the standard paths)")
}

var (
	findWindowsCodexMu sync.RWMutex
	findWindowsCodexFn = discoverWindowsCodex
)

func findWindowsCodex(home string) (windowsCodexInstallation, error) {
	findWindowsCodexMu.RLock()
	fn := findWindowsCodexFn
	findWindowsCodexMu.RUnlock()
	return fn(home)
}

func setFindWindowsCodex(fn func(string) (windowsCodexInstallation, error)) func() {
	findWindowsCodexMu.Lock()
	old := findWindowsCodexFn
	findWindowsCodexFn = fn
	findWindowsCodexMu.Unlock()
	return func() {
		findWindowsCodexMu.Lock()
		findWindowsCodexFn = old
		findWindowsCodexMu.Unlock()
	}
}

func windowsCodexStderrLogPath(dir, paneID string) string {
	if dir == "" {
		return ""
	}
	name := strings.TrimSpace(paneID)
	if name == "" {
		name = fmt.Sprintf("pid-%d", os.Getpid())
	}
	safe := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "@", "_").Replace(name)
	return filepath.Join(dir, ".logs", safe+".stderr.log")
}

func openWindowsCodexStderrLog(dir, paneID string) (*os.File, string) {
	p := windowsCodexStderrLogPath(dir, paneID)
	if p == "" {
		return nil, ""
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return nil, ""
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, ""
	}
	return f, p
}

func windowsCodexTUIArgs(cfg acpBridgeConfig, socket, windowsCwd string) []string {
	var args []string
	if cfg.Resume != "" {
		args = append(args, "resume", cfg.Resume)
	}
	args = append(args, "--remote", "unix://"+socket, "-C", windowsCwd, "--no-alt-screen", "-c", "check_for_update_on_startup=false")
	// Codex rejects any permission override when resuming a remote task.
	// Keep the existing session policy instead of trying to change it.
	if cfg.Resume == "" {
		args = append(args, "-a", "on-request")
	}
	if cfg.Model != "" {
		args = append(args, "-m", cfg.Model)
	}
	if cfg.Effort != "" {
		args = append(args, "-c", "model_reasoning_effort="+strconvQuote(cfg.Effort))
	}
	// In particular do not inherit Calico's auto-bypass behavior for native
	// codex workers: Windows' foreground desktop access must not be widened.
	return args
}

// A small observer extracts just the session/lifecycle metadata Calico needs.
// All messages (including approval requests and replies) pass unchanged to the
// official Codex TUI; Calico does not implement or auto-answer those requests.
type windowsCodexObserver struct {
	mu                   sync.Mutex
	cfg                  acpBridgeConfig
	sock, pane, dir      string
	seq                  atomic.Int64
	session, path, state string
	pendingApprovals     map[string]bool
	threadRequests       map[string]bool
}

type windowsCodexFrame struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		ThreadID string `json:"threadId"`
		Status   struct {
			Type        string
			ActiveFlags []string `json:"activeFlags"`
		} `json:"status"`
	} `json:"params"`
	Result struct {
		Thread struct{ ID, Path, Name string } `json:"thread"`
	} `json:"result"`
}

func (o *windowsCodexObserver) report(state, msg string) {
	if o.state == state && msg == "" {
		return
	}
	o.state = state
	var argv []string
	if o.session != "" {
		argv = []string{"calico", "_bridge", windowsCodexKind, "--resume", o.session}
		if o.cfg.Model != "" {
			argv = append(argv, "--model", o.cfg.Model)
		}
		if o.cfg.Effort != "" {
			argv = append(argv, "--effort", o.cfg.Effort)
		}
	}
	reportBridgeAgent(nil, o.sock, o.pane, windowsCodexSource, windowsCodexKind, state, msg, o.session, "", argv, &o.seq, nil)
}

// Keep a stable reference to the Windows rollout, never a guess based on a
// Linux working directory. History can still resolve this exact session after
// the pane exits, without searching or importing unrelated Windows chats.
func linkWindowsCodexRollout(dir, session, path string) error {
	if !uuidRe.MatchString(session) || len(session) != 36 || !filepath.IsAbs(path) || !strings.HasSuffix(filepath.Base(path), session+".jsonl") {
		return errors.New("invalid Windows Codex rollout path or session")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	link := filepath.Join(dir, session+".jsonl")
	if existing, err := os.Readlink(link); err == nil && existing == path {
		return nil
	}
	return os.Symlink(path, link)
}

func (o *windowsCodexObserver) observe(ctx context.Context, b []byte, fromServer bool) {
	var f windowsCodexFrame
	if json.Unmarshal(b, &f) != nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !fromServer {
		switch f.Method {
		case "thread/start", "thread/resume", "thread/fork":
			if len(f.ID) > 0 {
				if o.threadRequests == nil {
					o.threadRequests = map[string]bool{}
				}
				o.threadRequests[string(f.ID)] = true
			}
		}
		if f.Method == "" && o.pendingApprovals[string(f.ID)] {
			delete(o.pendingApprovals, string(f.ID))
			if len(o.pendingApprovals) == 0 && o.session != "" {
				o.report("working", "")
			}
		}
		return
	}
	// Only bind to a response to an actual TUI thread/start|resume|fork
	// request. A thread/started notification could describe a sub-agent.
	thread := f.Result.Thread
	id := string(f.ID)
	if f.Method == "" && o.threadRequests[id] {
		delete(o.threadRequests, id)
		if thread.ID != "" {
			first := o.session != thread.ID
			o.session = thread.ID
			o.path = ""
			clear(o.pendingApprovals)
			if thread.Path != "" {
				pathCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
				p, err := wslCodexPath(pathCtx, "-u", thread.Path)
				cancel()
				if err == nil && linkWindowsCodexRollout(o.dir, thread.ID, p) == nil {
					o.path = p
				}
			}
			_ = writeACPPaneMeta(o.dir, acpPaneMeta{PaneID: o.pane, SessionID: o.session, Path: o.path, Cwd: o.cfg.Cwd, Title: thread.Name, Model: o.cfg.Model, Effort: o.cfg.Effort, PID: os.Getpid()})
			if first {
				o.state = "" // report the new exact session even if already idle
				o.report("idle", "")
			}
		}
	}
	if o.session == "" || (f.Params.ThreadID != "" && f.Params.ThreadID != o.session) {
		return
	}
	switch f.Method {
	case "turn/started":
		o.report("working", "")
	case "turn/completed":
		clear(o.pendingApprovals)
		o.report("idle", "")
	case "thread/status/changed":
		switch f.Params.Status.Type {
		case "idle":
			o.report("idle", "")
		case "active":
			for _, flag := range f.Params.Status.ActiveFlags {
				if flag == "waitingOnApproval" || flag == "waitingOnUserInput" {
					o.report("blocked", "Windows Codex needs input")
					return
				}
			}
			o.report("working", "")
		}
	default:
		if len(f.ID) > 0 && f.Method != "" {
			if o.pendingApprovals == nil {
				o.pendingApprovals = map[string]bool{}
			}
			o.pendingApprovals[string(f.ID)] = true
			o.report("blocked", "Windows Codex needs input")
		}
	}
}

// relayWindowsCodex connects a single WebSocket to the official app-server
// stdio stream. Limit frames in both directions and close stdin on disconnect;
// the process belongs to this pane only, never the desktop app's daemon.
func relayWindowsCodex(ctx context.Context, ws *websocket.Conn, cmd *exec.Cmd, observe func([]byte, bool)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ws.SetReadLimit(64 << 20)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return err
	}
	// EOF is the normal shutdown path for app-server; fall back to killing
	// only this child if it fails to exit. Closing stdout unblocks the scanner
	// even when a WSL interop proxy has stopped forwarding bytes.
	processDone := make(chan struct{})
	go func() {
		select {
		case <-processDone:
			return
		case <-ctx.Done():
		}
		_ = in.Close()
		select {
		case <-processDone:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			_ = out.Close()
		}
	}()
	defer func() {
		cancel()
		_ = in.Close()
		_ = out.Close()
		_ = cmd.Wait()
		close(processDone)
	}()
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer in.Close()
		defer cancel()
		for {
			typ, b, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if typ != websocket.MessageText || !json.Valid(b) {
				return
			}
			if observe != nil {
				observe(b, false)
			}
			// Compact JSON: a WebSocket message can contain formatting newlines,
			// whereas the app-server stdio transport uses one message per line.
			var compact bytes.Buffer
			if err := json.Compact(&compact, b); err != nil {
				return
			}
			compact.WriteByte('\n')
			if _, err := in.Write(compact.Bytes()); err != nil {
				return
			}
		}
	}()
	defer func() { cancel(); _ = ws.CloseNow(); in.Close(); <-readerDone }()
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 64<<10), 64<<20)
	for scan.Scan() {
		b := scan.Bytes()
		if !json.Valid(b) {
			return errors.New("invalid app-server JSON")
		}
		if err := ws.Write(ctx, websocket.MessageText, b); err != nil {
			return err
		}
		if observe != nil {
			observe(b, true)
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	return errors.New("Windows Codex app-server closed its stdio")
}

func runWindowsCodex(ctx context.Context, cfg acpBridgeConfig, install windowsCodexInstallation) error {
	if cfg.Bypass {
		return errors.New("windows-codex does not support bypassing approvals")
	}
	cwd, err := filepath.Abs(cfg.Cwd)
	if err != nil {
		return err
	}
	cfg.Cwd = cwd
	pathCtx, cancelPath := context.WithTimeout(ctx, 3*time.Second)
	winCwd, err := wslCodexPath(pathCtx, "-w", cwd)
	distro := windowsCodexDistro(pathCtx)
	cancelPath()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "calico-win-codex-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "rpc.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	obs := &windowsCodexObserver{cfg: cfg, sock: os.Getenv("HERDR_SOCKET_PATH"), pane: os.Getenv("HERDR_PANE_ID"), dir: filepath.Join(cfg.CalicoHome, "transcripts", windowsCodexKind)}
	defer func() {
		obs.mu.Lock()
		defer obs.mu.Unlock()
		reportBridgeRelease(nil, obs.sock, obs.pane, windowsCodexSource, windowsCodexKind, &obs.seq)
		removeACPPaneMeta(obs.dir, obs.pane, os.Getpid())
	}()
	var accepted atomic.Bool
	finished := make(chan error, 1)
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !accepted.CompareAndSwap(false, true) {
			http.Error(w, "one Codex client per pane", http.StatusConflict)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			finished <- err
			return
		}
		defer ws.CloseNow()
		cmd := exec.Command(install.bin, "app-server", "--listen", "stdio://")
		cmd.Dir = cwd
		cmd.Env = stripHerdrHookEnv(windowsCodexBackendEnv(os.Environ(), distro, cfg.CalicoHome))
		// Redirect backend stderr to a per-pane log file so upstream app-server
		// warnings never corrupt the shared Linux Codex TUI PTY.
		var logPath string
		if logFile, lp := openWindowsCodexStderrLog(obs.dir, obs.pane); logFile != nil {
			cmd.Stderr = logFile
			logPath = lp
			defer logFile.Close()
		}
		err = relayWindowsCodex(ctx, ws, cmd, func(b []byte, fromServer bool) { obs.observe(ctx, b, fromServer) })
		if err != nil && !errors.Is(err, context.Canceled) && logPath != "" {
			err = fmt.Errorf("%w (backend stderr log: %s)", err, logPath)
		}
		finished <- err
	})}
	defer srv.Close()
	go srv.Serve(listener)
	// An untrusted working directory or an authentication wall can block the
	// TUI before a thread is created. Give it time to start, then expose the
	// pane for the user to resolve the native dialog rather than timing out.
	startup := time.AfterFunc(12*time.Second, func() {
		obs.mu.Lock()
		defer obs.mu.Unlock()
		if obs.session == "" && ctx.Err() == nil {
			obs.report("blocked", "Check Windows Codex terminal for startup/trust dialog")
		}
	})
	defer startup.Stop()
	fmt.Fprintf(os.Stderr, "[windows-codex-bridge] Windows backend: %s (%s)\n", install.bin, install.version)
	tui := exec.CommandContext(ctx, install.tui, windowsCodexTUIArgs(cfg, socket, winCwd)...)
	tui.Dir = cwd
	tui.Env = stripHerdrHookEnv(os.Environ())
	tui.Stdin = os.Stdin
	tui.Stdout = os.Stdout
	tui.Stderr = os.Stderr
	if err := tui.Start(); err != nil {
		return err
	}
	tuiDone := make(chan error, 1)
	go func() { tuiDone <- tui.Wait() }()
	select {
	case err := <-tuiDone:
		cancel()
		if accepted.Load() {
			<-finished
		}
		return err
	case err := <-finished:
		if err != nil && !errors.Is(err, context.Canceled) {
			cancel()
			<-tuiDone
			return err
		}
		// A failed TUI may disconnect before Wait returns. Preserve its
		// error instead of silently treating a failed resume as a shutdown.
		select {
		case tuiErr := <-tuiDone:
			return tuiErr
		case <-ctx.Done():
			<-tuiDone
			return ctx.Err()
		case <-time.After(2 * time.Second):
			cancel()
			<-tuiDone
			return errors.New("Windows Codex connection closed")
		}
	case <-ctx.Done():
		<-tuiDone
		if accepted.Load() {
			<-finished
		}
		return ctx.Err()
	}
}

func runWindowsCodexBridge(args []string) {
	cfg, err := parseACPBridgeArgs(args, "")
	if err == nil {
		if cfg.Cwd == "" {
			cfg.Cwd, _ = os.Getwd()
		}
		if cfg.CalicoHome == "" {
			cfg.CalicoHome = calicoDir()
		}
		home, _ := os.UserHomeDir()
		var inst windowsCodexInstallation
		inst, err = findWindowsCodex(home)
		if err == nil {
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
			defer stop()
			err = runWindowsCodex(ctx, cfg, inst)
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "[windows-codex-bridge] fatal: %v\n", err)
		os.Exit(1)
	}
}

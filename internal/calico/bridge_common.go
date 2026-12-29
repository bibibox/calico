package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"
)

// Shared bridge runtime helpers for `calico _bridge <doubao|cursor|pi|omp> [flags]`.
// Protocol drivers (ACP v1 in acp_bridge.go and Pi JSONL RPC in pi_rpc_bridge.go)
// reuse this foundation for CLI argument parsing, PTY raw/bracketed-paste input,
// local .panes metadata, incremental JSONL transcripts, Herdr socket lifecycle
// reporting, and numbered approval menus matching Calico's parseApproval().

const (
	bridgePromptPreviewBytes   = 120
	defaultBridgeCancelTimeout = 10 * time.Second
)

// isBridgeKind reports whether a canonical herdr kind runs via `calico _bridge`.
func isBridgeKind(kind string) bool {
	switch kind {
	case "doubao", "cursor", "pi", "omp", windowsCodexKind:
		return true
	}
	return false
}

// acpBridgeConfig holds parsed options for `calico _bridge <kind>`.
type acpBridgeConfig struct {
	Model          string
	Effort         string
	Bypass         bool
	PermissionMode string
	Resume         string
	Cwd            string
	CalicoHome     string
	Name           string
	Bin            string
}

func parseACPBridgeArgs(args []string, binFlag string) (acpBridgeConfig, error) {
	var cfg acpBridgeConfig
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func(flagName string) (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("missing value for %s", flagName)
			}
			i++
			return args[i], nil
		}
		switch {
		case a == "-y" || a == "--yolo" || a == "-f" || a == "--force" ||
			a == "-a" || a == "--approve" || a == "--auto-approve" ||
			a == "--dangerously-bypass-approvals-and-sandbox" || a == "--dangerously-skip-permissions":
			cfg.Bypass = true
		case a == "--approve-mcps":
			// Accepted and ignored; providers add it when Bypass is active.
		case a == "--approval-mode":
			v, err := next(a)
			if err != nil {
				return cfg, err
			}
			applyApprovalMode(&cfg, v)
		case strings.HasPrefix(a, "--approval-mode="):
			applyApprovalMode(&cfg, strings.TrimPrefix(a, "--approval-mode="))
		case a == "--model" || a == "-m":
			v, err := next(a)
			if err != nil {
				return cfg, err
			}
			cfg.Model = strings.TrimSpace(v)
		case strings.HasPrefix(a, "--model="):
			cfg.Model = strings.TrimSpace(strings.TrimPrefix(a, "--model="))
		case a == "--effort" || a == "--thinking":
			v, err := next(a)
			if err != nil {
				return cfg, err
			}
			cfg.Effort = strings.TrimSpace(v)
		case strings.HasPrefix(a, "--effort="):
			cfg.Effort = strings.TrimSpace(strings.TrimPrefix(a, "--effort="))
		case strings.HasPrefix(a, "--thinking="):
			cfg.Effort = strings.TrimSpace(strings.TrimPrefix(a, "--thinking="))
		case a == "--permission-mode":
			v, err := next(a)
			if err != nil {
				return cfg, err
			}
			cfg.PermissionMode = strings.TrimSpace(v)
		case strings.HasPrefix(a, "--permission-mode="):
			cfg.PermissionMode = strings.TrimSpace(strings.TrimPrefix(a, "--permission-mode="))
		case a == "--resume" || a == "--session":
			v, err := next(a)
			if err != nil {
				return cfg, err
			}
			cfg.Resume = strings.TrimSpace(v)
		case strings.HasPrefix(a, "--resume="):
			cfg.Resume = strings.TrimSpace(strings.TrimPrefix(a, "--resume="))
		case strings.HasPrefix(a, "--session="):
			cfg.Resume = strings.TrimSpace(strings.TrimPrefix(a, "--session="))
		case a == "-C" || a == "--cwd":
			v, err := next(a)
			if err != nil {
				return cfg, err
			}
			cfg.Cwd = strings.TrimSpace(v)
		case strings.HasPrefix(a, "--cwd="):
			cfg.Cwd = strings.TrimSpace(strings.TrimPrefix(a, "--cwd="))
		case a == "--calico-home":
			v, err := next(a)
			if err != nil {
				return cfg, err
			}
			cfg.CalicoHome = strings.TrimSpace(v)
		case strings.HasPrefix(a, "--calico-home="):
			cfg.CalicoHome = strings.TrimSpace(strings.TrimPrefix(a, "--calico-home="))
		case a == "--name":
			v, err := next(a)
			if err != nil {
				return cfg, err
			}
			cfg.Name = strings.TrimSpace(v)
		case strings.HasPrefix(a, "--name="):
			cfg.Name = strings.TrimSpace(strings.TrimPrefix(a, "--name="))
		case a == "--bin" || (binFlag != "" && a == binFlag):
			v, err := next(a)
			if err != nil {
				return cfg, err
			}
			cfg.Bin = strings.TrimSpace(v)
		case strings.HasPrefix(a, "--bin="):
			cfg.Bin = strings.TrimSpace(strings.TrimPrefix(a, "--bin="))
		case binFlag != "" && strings.HasPrefix(a, binFlag+"="):
			cfg.Bin = strings.TrimSpace(strings.TrimPrefix(a, binFlag+"="))
		}
	}
	return cfg, nil
}

func applyApprovalMode(cfg *acpBridgeConfig, raw string) {
	v := strings.TrimSpace(raw)
	if strings.EqualFold(v, "yolo") {
		cfg.Bypass = true
		cfg.PermissionMode = ""
		return
	}
	cfg.Bypass = false
	cfg.PermissionMode = v
}

func enterBridgeRawMode() (func(), bool) {
	if !isTerminal(os.Stdin) {
		return func() {}, false
	}
	restore, rawOK := makeRawInput(os.Stdin)
	if !rawOK {
		return func() {}, false
	}
	// Enable bracketed paste mode so Herdr.Prompt multi-line paste stays framed.
	_, _ = os.Stdout.WriteString("\x1b[?2004h")
	return func() {
		_, _ = os.Stdout.WriteString("\x1b[?2004l")
		restore()
	}, true
}

func peekBridgeCalicoHome(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "--calico-home" && i+1 < len(args) {
			return strings.TrimSpace(args[i+1])
		}
		if strings.HasPrefix(args[i], "--calico-home=") {
			return strings.TrimSpace(strings.TrimPrefix(args[i], "--calico-home="))
		}
	}
	return ""
}

func runBridge(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: calico _bridge <doubao|cursor|pi|omp|windows-codex|plugin-id> [flags]")
		os.Exit(2)
	}
	kind := args[0]
	if kind == "oh-my-pi" {
		kind = "omp"
	}
	if kind == windowsCodexKind {
		runWindowsCodexBridge(args[1:])
		return
	}
	if kind == "pi" {
		runPiBridgeCLI(args[1:])
		return
	}
	home, _ := os.UserHomeDir()
	provider := acpProviderFor(kind)
	if provider == nil {
		chome := peekBridgeCalicoHome(args[1:])
		if chome == "" {
			chome = calicoDir()
		}
		provider = pluginACPProviderForKind(kind, chome, home)
	}
	if provider == nil {
		fmt.Fprintln(os.Stderr, "usage: calico _bridge <doubao|cursor|pi|omp|windows-codex|plugin-id> [flags]")
		os.Exit(2)
	}
	cfg, err := parseACPBridgeArgs(args[1:], provider.BinFlag())
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s fatal: %v\n", provider.LogPrefix(), err)
		os.Exit(2)
	}
	if cfg.Cwd == "" {
		cfg.Cwd, _ = os.Getwd()
	}
	if cfg.CalicoHome == "" {
		cfg.CalicoHome = calicoDir()
	}
	if cfg.Bin == "" {
		cfg.Bin = resolvePluginCommand(provider.BinName(), home)
	}
	if cfg.Bin == "" {
		fmt.Fprintf(os.Stderr, "%s fatal: %s command not found in PATH\n", provider.LogPrefix(), provider.BinName())
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	restore, rawOK := enterBridgeRawMode()
	if rawOK {
		defer restore()
	}

	b := &acpBridge{
		provider:      provider,
		cfg:           cfg,
		herdrSock:     os.Getenv("HERDR_SOCKET_PATH"),
		paneID:        os.Getenv("HERDR_PANE_ID"),
		transcriptDir: filepath.Join(cfg.CalicoHome, "transcripts", provider.Kind()),
		stdin:         os.Stdin,
		stdout:        os.Stdout,
		stderr:        os.Stderr,
		tty:           rawOK,
		pending:       map[int64]chan rpcFrame{},
		promptQueue:   make(chan string, 64),
		permReply:     make(chan string, 4),
	}
	if err := b.run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "\n%s fatal: %v\n", provider.LogPrefix(), err)
		os.Exit(1)
	}
}

// ---------------------------------------------------------------- local pane metadata

type acpPaneMeta struct {
	PaneID    string `json:"pane_id"`
	SessionID string `json:"session_id"`
	Path      string `json:"path"`
	Cwd       string `json:"cwd,omitempty"`
	Title     string `json:"title,omitempty"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
	PID       int    `json:"pid,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	// Asks: bridgeAsksVersion, it tells its requests here: the one it holds
	// open (Ask) and how the last one ended (AskEnd).
	Asks   int           `json:"asks,omitempty"`
	Ask    *bridgeAsk    `json:"ask,omitempty"`
	AskEnd *bridgeAskEnd `json:"ask_end,omitempty"`
}

// A bridge that tells its requests writes the one it holds open to its pane
// meta as it raises it, before its menu shows, and how it ended once it
// does; Calico reads the pane's dialogs there, not on its screen
// (interactions.go). It takes Calico's answer only by that request's process
// and sequence (bridgeAnswer), and only a choice it has: one sent for a
// request since answered, cancelled or followed by another, or for a bridge
// before it in the pane, which counted its own from 1 too, lands on none. The
// human still answers in its terminal, a number or Esc. Version 1 took
// answers by sequence alone: Calico reads such a bridge by its screen.
const bridgeAsksVersion = 2

// bridgeAsk is a request a bridge holds open: Seq its own count of them, ID
// the agent's (ACP's JSON-RPC id, Pi's dialog id), and its menu's parts.
type bridgeAsk struct {
	Seq     int64    `json:"seq"`
	ID      string   `json:"id"`
	Header  string   `json:"header"`
	Detail  string   `json:"detail,omitempty"`
	Options []string `json:"options"`
}

// bridgeAskEnd is how request Seq ended: By whom it was answered, "" when it
// went unanswered (its bridge or turn ended).
type bridgeAskEnd struct {
	Seq int64  `json:"seq"`
	By  string `json:"by,omitempty"`
}

const (
	bridgeByCalico   = "calico"   // an answer Calico sent for it (bridgeAnswer)
	bridgeByTerminal = "terminal" // a key typed in its terminal
)

// bridgeAnswer is Calico's answer to request seq of the bridge process pid, a
// number or "esc", as the bridge's input takes it: an APC string, which no
// key typed makes.
func bridgeAnswer(pid int, seq int64, choice string) string {
	return "\x1b_" + bridgeAnswerTag + bridgeAskKey(pid, seq) + ";" + choice + "\x1b\\"
}

func bridgeAskKey(pid int, seq int64) string {
	return strconv.Itoa(pid) + "." + strconv.FormatInt(seq, 10)
}

const (
	bridgeAnswerTag   = "calico-answer;"
	bridgeCalicoReply = "\x00calico;" // a reply the input loop passes on from bridgeAnswer: pid.seq;choice
)

// bridgeReply reads a reply its input loop passed request seq of this
// process: a key typed in the terminal, or Calico's answer, ok only for this
// very request and a choice it takes (valid); anything else leaves it open.
func bridgeReply(raw string, seq int64, valid func(choice string) bool) (choice, by string, ok bool) {
	rest, calico := strings.CutPrefix(raw, bridgeCalicoReply)
	if !calico {
		return raw, bridgeByTerminal, raw == "esc" || valid(raw)
	}
	key, choice, _ := strings.Cut(rest, ";")
	return choice, bridgeByCalico, key == bridgeAskKey(os.Getpid(), seq) && (choice == "esc" || valid(choice))
}

// bridgeNumber is choice as an option number of n, 1-based.
func bridgeNumber(choice string, n int) (int, bool) {
	i, err := strconv.Atoi(choice)
	return i, err == nil && i >= 1 && i <= n
}

func acpPaneMetaPath(transcriptDir, paneID string) string {
	safe := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "@", "_").Replace(paneID)
	return filepath.Join(transcriptDir, ".panes", safe+".json")
}

func writeACPPaneMeta(transcriptDir string, m acpPaneMeta) error {
	if transcriptDir == "" || m.PaneID == "" {
		return nil
	}
	p := acpPaneMetaPath(transcriptDir, m.PaneID)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	m.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := p + ".tmp." + strconv.Itoa(os.Getpid())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func readACPPaneMeta(transcriptDir, paneID string) (acpPaneMeta, bool) {
	var m acpPaneMeta
	if transcriptDir == "" || paneID == "" {
		return m, false
	}
	b, err := os.ReadFile(acpPaneMetaPath(transcriptDir, paneID))
	if err != nil || json.Unmarshal(b, &m) != nil || m.SessionID == "" {
		return acpPaneMeta{}, false
	}
	return m, true
}

func removeACPPaneMeta(transcriptDir, paneID string, pid int) {
	if transcriptDir == "" || paneID == "" {
		return
	}
	p := acpPaneMetaPath(transcriptDir, paneID)
	if pid > 0 {
		if cur, ok := readACPPaneMeta(transcriptDir, paneID); ok && cur.PID != 0 && cur.PID != pid {
			return
		}
	}
	_ = os.Remove(p)
}

// ---------------------------------------------------------------- JSONL transcript & formatting

type acpLogEntry struct {
	Type         string   `json:"type"` // user | assistant_chunk | thought_chunk | tool | error | usage | turn_end
	ID           string   `json:"id,omitempty"`
	Text         string   `json:"text,omitempty"`
	Title        string   `json:"title,omitempty"`
	Kind         string   `json:"kind,omitempty"`
	Status       string   `json:"status,omitempty"`
	Locations    []string `json:"locations,omitempty"`
	Input        string   `json:"input,omitempty"`
	Output       string   `json:"output,omitempty"`
	Diff         string   `json:"diff,omitempty"`
	Error        bool     `json:"error,omitempty"`
	Model        string   `json:"model,omitempty"`
	Used         int      `json:"used,omitempty"`
	Window       int      `json:"window,omitempty"`
	InputTokens  int      `json:"input_tokens,omitempty"`
	OutputTokens int      `json:"output_tokens,omitempty"`
	TS           int64    `json:"ts,omitempty"`
}

func marshalBridgeLogEntry(e acpLogEntry) ([]byte, error) {
	e.TS = time.Now().UnixMilli()
	raw, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func formatACPToolInput(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || bytes.Equal(trimmed, []byte("{}")) {
		return ""
	}
	return toolSummary("", trimmed)
}

// A one-line input summary loses lists. Save just their normalized steps in
// the array form older bridge log readers already understand.
func bridgeLogInput(title string, raw json.RawMessage, summary string) string {
	if !isPlanToolName(title) {
		return summary
	}
	steps := buildToolMessage("update_plan", raw).PlanSteps
	if len(steps) == 0 {
		return ""
	}
	for i := range steps {
		steps[i].Content = clip(steps[i].Content, maxInput)
	}
	data, _ := json.Marshal(steps)
	if len(data) > planScanACPOverlap/2 { // leave room for JSON escaping in a split tool update
		return ""
	}
	return string(data)
}

func fileNonEmpty(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Size() > 0
}

// ---------------------------------------------------------------- approval / dialog menu

// renderBridgeMenu formats a clean numbered approval or choice menu matching
// Calico's parseApproval() so Web UI and CLI approval flows work uniformly.
func renderBridgeMenu(header, detail string, options []string) (string, int) {
	var menu bytes.Buffer
	lines := 0
	writeLine := func(s string) {
		menu.WriteString(s)
		menu.WriteByte('\n')
		lines++
	}
	writeLine("────────────────────────────────────────")
	writeLine(header)
	if detail != "" {
		for _, cl := range strings.Split(clip(detail, 240), "\n") {
			writeLine("  " + cl)
		}
	}
	writeLine("")
	for i, opt := range options {
		writeLine(fmt.Sprintf("%d. %s", i+1, opt))
	}
	writeLine(fmt.Sprintf("Enter number (1-%d) to confirm · Esc to cancel", len(options)))
	return menu.String(), lines
}

func eraseBridgeMenuSeq(tty bool, lines int) string {
	if !tty || lines <= 0 {
		return ""
	}
	return fmt.Sprintf("\x1b[%dA\x1b[J", lines)
}

// ---------------------------------------------------------------- stdin / bracketed-paste parser

type bridgeInputEvent struct {
	kind string // "prompt" | "perm" | "answer" (Calico's: seq;choice) | "esc" | "ctrl_c" | "eof"
	text string
}

// startBridgeInput launches the stdin byte reader and bracketed-paste parser
// goroutines, waiting until the reader goroutine is scheduled before returning
// so early bytes written to the PTY can never outrace startup.
func startBridgeInput(r io.Reader, isPermActive func() bool, out chan<- bridgeInputEvent) {
	readerReady := make(chan struct{})
	byteCh := make(chan byte, 4096)
	go func() {
		defer close(byteCh)
		close(readerReady)
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			for i := 0; i < n; i++ {
				byteCh <- buf[i]
			}
			if err != nil {
				return
			}
		}
	}()
	<-readerReady
	go parseBridgeInput(byteCh, isPermActive, out)
}

// readBridgeInput parses PTY/pipe stdin into structured prompt, permission choice,
// Esc, Ctrl-C and EOF events, keeping Bracketed Paste (\x1b[200~...\x1b[201~)
// multi-line blocks intact as a single prompt.
func readBridgeInput(r io.Reader, isPermActive func() bool, out chan<- bridgeInputEvent) {
	byteCh := make(chan byte, 4096)
	go func() {
		defer close(byteCh)
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			for i := 0; i < n; i++ {
				byteCh <- buf[i]
			}
			if err != nil {
				return
			}
		}
	}()
	parseBridgeInput(byteCh, isPermActive, out)
}

func parseBridgeInput(byteCh <-chan byte, isPermActive func() bool, out chan<- bridgeInputEvent) {
	defer close(out)

	const (
		pasteStart = "\x1b[200~"
		pasteEnd   = "\x1b[201~"
	)
	pasteEndBytes := []byte(pasteEnd)

	var (
		inPaste      bool
		lineBuf      []byte
		pasteTail    []byte
		swallowNLUnt time.Time
	)

	flushPrompt := func() {
		s := strings.TrimSpace(string(lineBuf))
		lineBuf = lineBuf[:0]
		if s != "" {
			out <- bridgeInputEvent{kind: "prompt", text: s}
		}
	}

	nextByteTimeout := func(d time.Duration) (byte, bool, bool) {
		select {
		case c, ok := <-byteCh:
			if !ok {
				return 0, false, true
			}
			return c, true, false
		case <-time.After(d):
			return 0, false, false
		}
	}

	for {
		c, ok := <-byteCh
		if !ok {
			if len(lineBuf) > 0 {
				flushPrompt()
			}
			out <- bridgeInputEvent{kind: "eof"}
			return
		}

		if inPaste {
			pasteTail = append(pasteTail, c)
			if len(pasteTail) >= len(pasteEndBytes) && bytes.Equal(pasteTail[len(pasteTail)-len(pasteEndBytes):], pasteEndBytes) {
				chunk := pasteTail[:len(pasteTail)-len(pasteEndBytes)]
				chunk = bytes.ReplaceAll(chunk, []byte("\r\n"), []byte("\n"))
				chunk = bytes.ReplaceAll(chunk, []byte("\r"), []byte("\n"))
				lineBuf = append(lineBuf, chunk...)
				pasteTail = pasteTail[:0]
				inPaste = false
			}
			continue
		}

		// Handle ESC and ANSI CSI escape sequences (including bracketed paste start).
		if c == 0x1b {
			b1, got1, eof := nextByteTimeout(40 * time.Millisecond)
			if eof {
				out <- bridgeInputEvent{kind: "esc"}
				out <- bridgeInputEvent{kind: "eof"}
				return
			}
			if !got1 {
				out <- bridgeInputEvent{kind: "esc"}
				continue
			}
			if b1 == '_' { // an APC string: Calico's answer (bridgeAnswer), any other dropped
				var apc []byte
				ended := false
				for len(apc) < 256 && !ended {
					bn, gotn, eofn := nextByteTimeout(40 * time.Millisecond)
					if eofn || !gotn {
						break
					}
					apc = append(apc, bn)
					if ended = bn == 0x07 || bytes.HasSuffix(apc, []byte("\x1b\\")); ended {
						apc = bytes.TrimSuffix(bytes.TrimSuffix(apc, []byte{0x07}), []byte("\x1b\\"))
					}
				}
				if rest, ok := bytes.CutPrefix(apc, []byte(bridgeAnswerTag)); ended && ok {
					out <- bridgeInputEvent{kind: "answer", text: string(rest)}
				}
				continue
			}
			if b1 != '[' && b1 != 'O' {
				out <- bridgeInputEvent{kind: "esc"}
				// Process b1 in the normal flow if printable.
				if b1 >= 0x20 && b1 != 0x7f {
					lineBuf = append(lineBuf, b1)
				}
				continue
			}
			// Read CSI / SS3 sequence until final byte (0x40..0x7E).
			seq := []byte{0x1b, b1}
			for len(seq) < 32 {
				bn, gotn, eofn := nextByteTimeout(40 * time.Millisecond)
				if eofn || !gotn {
					break
				}
				seq = append(seq, bn)
				if bn >= 0x40 && bn <= 0x7e {
					break
				}
			}
			if string(seq) == pasteStart {
				inPaste = true
				pasteTail = pasteTail[:0]
			}
			continue
		}

		switch c {
		case 0x03: // Ctrl-C
			lineBuf = lineBuf[:0]
			out <- bridgeInputEvent{kind: "ctrl_c"}
			continue
		case 0x04: // Ctrl-D
			if len(lineBuf) == 0 {
				out <- bridgeInputEvent{kind: "eof"}
				return
			}
			continue
		case '\r', '\n':
			if !swallowNLUnt.IsZero() && time.Now().Before(swallowNLUnt) && len(lineBuf) == 0 {
				swallowNLUnt = time.Time{}
				continue
			}
			flushPrompt()
			continue
		case 0x7f, 0x08: // Backspace
			if len(lineBuf) > 0 {
				_, size := utf8.DecodeLastRune(lineBuf)
				if size > 0 && size <= len(lineBuf) {
					lineBuf = lineBuf[:len(lineBuf)-size]
				}
			}
			continue
		}

		// When an approval prompt is active, a bare digit or y/n answers immediately.
		if isPermActive != nil && isPermActive() && len(lineBuf) == 0 {
			if (c >= '1' && c <= '9') || c == 'y' || c == 'Y' || c == 'n' || c == 'N' {
				swallowNLUnt = time.Now().Add(250 * time.Millisecond)
				out <- bridgeInputEvent{kind: "perm", text: string(c)}
				continue
			}
		}

		if c >= 0x20 || c == '\t' {
			lineBuf = append(lineBuf, c)
		}
	}
}

// ---------------------------------------------------------------- Herdr socket reporting

// stripHerdrHookEnv removes HERDR_ENV and HERDR_SOCKET_PATH from a bridged
// child agent's environment so any CLI-level herdr integration hooks (such as
// antigravity_cli, cursor, pi, omp, kilo, opencode, hermes, codex) stay inert
// and cannot hijack the pane's herdr HookAuthority / reported_session owned by
// calico _bridge. HERDR_PANE_ID is intentionally preserved for `calico report`.
func stripHerdrHookEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok && (k == "HERDR_ENV" || k == "HERDR_SOCKET_PATH") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func buildBridgeResumeArgv(kind, bypassFlag string, supportsEffort bool, cfg acpBridgeConfig, sid string) []string {
	// Herdr requires resume_argv[0] to be a plain command name (no path separators).
	argv := []string{"calico", "_bridge", kind}
	if cfg.Bypass && bypassFlag != "" {
		argv = append(argv, bypassFlag)
	}
	if cfg.Model != "" {
		argv = append(argv, "--model", cfg.Model)
	}
	if supportsEffort && cfg.Effort != "" {
		argv = append(argv, "--effort", cfg.Effort)
	}
	if sid != "" {
		argv = append(argv, "--resume", sid)
	}
	return argv
}

func drainBridgeReplies(ch <-chan string) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

func reportBridgeAgent(mu *sync.Mutex, sock, paneID, source, kind, state, msg, sid, logPath string, resumeArgv []string, seq *atomic.Int64, allow func() bool) {
	if sock == "" || paneID == "" {
		return
	}
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	if allow != nil && !allow() {
		return
	}
	n := seq.Add(1)
	params := map[string]any{
		"pane_id": paneID,
		"source":  source,
		"agent":   kind,
		"state":   state,
		"seq":     n,
	}
	if msg != "" {
		params["message"] = clip(msg, 120)
	}
	if logPath != "" {
		params["agent_session_path"] = logPath
	} else if sid != "" {
		params["agent_session_id"] = sid
	}
	if sid != "" && len(resumeArgv) > 0 {
		params["resume_argv"] = resumeArgv
	}
	if err := callHerdrSocket(sock, kind, n, "pane.report_agent", params); err != nil {
		// Fallback with minimal required fields in case an older/stricter herdr
		// rejects optional session/resume metadata.
		n2 := seq.Add(1)
		_ = callHerdrSocket(sock, kind, n2, "pane.report_agent", map[string]any{
			"pane_id": paneID,
			"source":  source,
			"agent":   kind,
			"state":   state,
			"seq":     n2,
		})
	}
}

func reportBridgeSession(mu *sync.Mutex, sock, paneID, source, kind, sid, logPath string, resumeArgv []string, seq *atomic.Int64) {
	if sock == "" || paneID == "" || sid == "" {
		return
	}
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	n := seq.Add(1)
	params := map[string]any{
		"pane_id":     paneID,
		"source":      source,
		"agent":       kind,
		"seq":         n,
		"resume_argv": resumeArgv,
	}
	if logPath != "" {
		params["agent_session_path"] = logPath
	} else {
		params["agent_session_id"] = sid
	}
	_ = callHerdrSocket(sock, kind, n, "pane.report_agent_session", params)
}

func reportBridgeRelease(mu *sync.Mutex, sock, paneID, source, kind string, seq *atomic.Int64) {
	if sock == "" || paneID == "" {
		return
	}
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	n := seq.Add(1)
	_ = callHerdrSocket(sock, kind, n, "pane.release_agent", map[string]any{
		"pane_id": paneID,
		"source":  source,
		"agent":   kind,
		"seq":     n,
	})
}

func callHerdrSocket(sock, kind string, seq int64, method string, params map[string]any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	id := kind + "-" + strconv.FormatInt(seq, 10)
	req, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if _, err := conn.Write(append(req, '\n')); err != nil {
		return err
	}
	r := bufio.NewReaderSize(conn, 32*1024)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return err
	}
	var env struct {
		Error *HerdrError `json:"error"`
	}
	if json.Unmarshal(line, &env) == nil && env.Error != nil {
		return env.Error
	}
	return nil
}

// ---------------------------------------------------------------- process & shell helpers

// bridgeCancelWatchdog exits a wedged bridge if no streaming progress arrives
// for timeout after a cancel request; any streaming progress resets the timer.
type bridgeCancelWatchdog struct {
	mu       sync.Mutex
	active   bool
	turnSeq  int64
	timeout  time.Duration
	timer    *time.Timer
	onExpire func(time.Duration)
	timedOut atomic.Bool
}

func (w *bridgeCancelWatchdog) timeoutOrDefault(override time.Duration) time.Duration {
	if override > 0 {
		return override
	}
	return defaultBridgeCancelTimeout
}

func (w *bridgeCancelWatchdog) arm(turnSeq int64, override time.Duration, onExpire func(time.Duration)) {
	timeout := w.timeoutOrDefault(override)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active && w.turnSeq == turnSeq {
		return
	}
	w.active, w.turnSeq, w.timeout, w.onExpire = true, turnSeq, timeout, onExpire
	w.resetLocked()
}

func (w *bridgeCancelWatchdog) resetLocked() {
	if w.timer != nil {
		w.timer.Stop()
	}
	seq, timeout := w.turnSeq, w.timeout
	var t *time.Timer
	t = time.AfterFunc(timeout, func() {
		w.mu.Lock()
		if !w.active || w.turnSeq != seq || w.timer != t {
			w.mu.Unlock()
			return
		}
		w.active, w.timer = false, nil
		cb := w.onExpire
		w.mu.Unlock()
		w.timedOut.Store(true)
		if cb != nil {
			cb(timeout)
		}
	})
	w.timer = t
}

func (w *bridgeCancelWatchdog) noteProgress() {
	w.mu.Lock()
	if w.active {
		w.resetLocked()
	}
	w.mu.Unlock()
}

func (w *bridgeCancelWatchdog) disarm() {
	w.mu.Lock()
	w.active = false
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.mu.Unlock()
}

// armed reports whether a cancel was sent for the turn still running.
func (w *bridgeCancelWatchdog) armed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.active
}

func (w *bridgeCancelWatchdog) expired() bool { return w.timedOut.Load() }

// stopBridgeChildProcess closes stdin for graceful session flush on EOF, then
// escalates to SIGTERM and SIGKILL with single-owner Wait via childDone.
func stopBridgeChildProcess(cmd *exec.Cmd, stdin, stdout, stderr io.Closer, childDone <-chan struct{}, fastEOF bool) {
	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd == nil || cmd.Process == nil || childDone == nil {
		return
	}
	eofWait := 2 * time.Second
	if fastEOF {
		eofWait = 500 * time.Millisecond
	}
	select {
	case <-childDone:
	case <-time.After(eofWait):
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-childDone:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			if stdout != nil {
				_ = stdout.Close()
			}
			if stderr != nil {
				_ = stderr.Close()
			}
			<-childDone
		}
	}
}

// shellQuote quotes s safely for POSIX sh/zsh/bash command lines.
func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '/' || c == '.' || c == '_' || c == '-' || c == ':' || c == '=' || c == '@' || c == '+') {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

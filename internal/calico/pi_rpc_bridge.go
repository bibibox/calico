package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Pi RPC bridge for `calico _bridge pi [flags]` driving native `pi --mode rpc`
// over newline-delimited JSONL without requiring any third-party pi-acp wrapper.
// It shares PTY/paste input, .panes metadata, JSONL transcript format, Herdr
// lifecycle reporting, and numbered menus from bridge_common.go.

const (
	piBridgeSource         = "calico:pi"
	piBridgeLogPrefix      = "[pi-bridge]"
	defaultPiEndGraceDelay = 150 * time.Millisecond
)

func piEnv(base []string) []string {
	return append([]string(nil), base...)
}

func parsePiBridgeArgs(args []string) (acpBridgeConfig, error) {
	return parseACPBridgeArgs(args, "--pi-bin")
}

// piRPCArgs builds the argv for `pi --mode rpc ...`.
// `--approve` trusts project-local `.pi/` resources when Bypass=true.
// `--effort` is translated to `--thinking` unless the model already specifies
// a `:<thinking>` suffix. `--resume` maps to `--session`.
func piRPCArgs(cfg acpBridgeConfig) []string {
	args := []string{"--mode", "rpc"}
	if cfg.Bypass {
		args = append(args, "--approve")
	}
	if cfg.Model != "" {
		args = append(args, "--model", cfg.Model)
	}
	if eff := effectiveEffort("pi", cfg.Model, cfg.Effort); eff != "" {
		args = append(args, "--thinking", eff)
	}
	if cfg.Resume != "" {
		args = append(args, "--session", cfg.Resume)
	}
	return args
}

func runPiBridgeCLI(args []string) {
	cfg, err := parsePiBridgeArgs(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s fatal: %v\n", piBridgeLogPrefix, err)
		os.Exit(2)
	}
	if cfg.Cwd == "" {
		cfg.Cwd, _ = os.Getwd()
	}
	if cfg.CalicoHome == "" {
		cfg.CalicoHome = calicoDir()
	}
	home, _ := os.UserHomeDir()
	if cfg.Bin == "" {
		cfg.Bin = findBin("pi", home)
	}
	if cfg.Bin == "" {
		fmt.Fprintf(os.Stderr, "%s fatal: pi command not found in PATH\n", piBridgeLogPrefix)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	restore, rawOK := enterBridgeRawMode()
	if rawOK {
		defer restore()
	}

	b := &piRPCBridge{
		cfg:           cfg,
		herdrSock:     os.Getenv("HERDR_SOCKET_PATH"),
		paneID:        os.Getenv("HERDR_PANE_ID"),
		transcriptDir: filepath.Join(cfg.CalicoHome, "transcripts", "pi"),
		stdin:         os.Stdin,
		stdout:        os.Stdout,
		stderr:        os.Stderr,
		tty:           rawOK,
		pending:       map[string]chan piRPCResponse{},
		promptQueue:   make(chan string, 64),
		permReply:     make(chan string, 4),
	}
	if err := b.run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "\n%s fatal: %v\n", piBridgeLogPrefix, err)
		os.Exit(1)
	}
}

// ---------------------------------------------------------------- wire types

type piRPCResponse struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Command string          `json:"command"`
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data,omitempty"`
	Error   string          `json:"error,omitempty"`
}

type piExtDialog struct {
	ID      string
	Method  string // "select" | "confirm"
	Title   string
	Message string
	Options []string
	Lines   int
	Seq     int64 // its bridgeAsk's
}

type piUsagePayload struct {
	Used                     int `json:"used"`
	TotalTokens              int `json:"totalTokens"`
	TotalTokensSnake         int `json:"total_tokens"`
	Input                    int `json:"input"`
	InputTokens              int `json:"input_tokens"`
	InputTokensCamel         int `json:"inputTokens"`
	Output                   int `json:"output"`
	OutputTokens             int `json:"output_tokens"`
	OutputTokensCamel        int `json:"outputTokens"`
	CacheRead                int `json:"cacheRead"`
	CacheReadSnake           int `json:"cache_read_input_tokens"`
	CachedReadTokens         int `json:"cachedReadTokens"`
	CacheReadInputTokens     int `json:"cacheReadInputTokens"`
	CacheWrite               int `json:"cacheWrite"`
	CacheWriteSnake          int `json:"cache_creation_input_tokens"`
	CachedWriteTokens        int `json:"cachedWriteTokens"`
	CacheCreationInputTokens int `json:"cacheCreationInputTokens"`
	Window                   int `json:"window"`
	Size                     int `json:"size"`
	ContextWindow            int `json:"contextWindow"`
	ContextWindowSnake       int `json:"context_window"`
	ModelContextWindow       int `json:"model_context_window"`
}

func (u *piUsagePayload) extract(fallbackWindow int) (used, window, inTok, outTok int) {
	if u == nil {
		return 0, 0, 0, 0
	}
	inTok = firstPositive(u.Input, u.InputTokens, u.InputTokensCamel)
	cacheRead := firstPositive(u.CacheRead, u.CacheReadSnake, u.CachedReadTokens, u.CacheReadInputTokens)
	cacheWrite := firstPositive(u.CacheWrite, u.CacheWriteSnake, u.CachedWriteTokens, u.CacheCreationInputTokens)
	outTok = firstPositive(u.Output, u.OutputTokens, u.OutputTokensCamel)
	used = firstPositive(u.Used, u.TotalTokens, u.TotalTokensSnake, inTok+cacheRead+cacheWrite+outTok)
	window = firstPositive(u.Window, u.Size, u.ContextWindow, u.ContextWindowSnake, u.ModelContextWindow, fallbackWindow)
	return used, window, inTok, outTok
}

// ---------------------------------------------------------------- bridge runtime

type piRPCBridge struct {
	cfg           acpBridgeConfig
	herdrSock     string
	paneID        string
	transcriptDir string
	stdin         io.Reader
	stdout        io.Writer
	stderr        io.Writer
	tty           bool
	endGraceDelay time.Duration
	cancelTimeout time.Duration // optional test override (0 = defaultBridgeCancelTimeout)
	cancelWD      bridgeCancelWatchdog

	cmd      *exec.Cmd
	rpcIn    io.WriteCloser
	rpcOut   io.ReadCloser
	rpcErr   io.ReadCloser
	writeMu  sync.Mutex
	outMu    sync.Mutex
	metaMu   sync.Mutex // one pane meta write at a time, each of the state it read
	dialogMu sync.Mutex
	reportMu sync.Mutex
	nextID   atomic.Int64
	herdrSeq atomic.Int64

	requestWG sync.WaitGroup
	loopWG    sync.WaitGroup
	childDone chan struct{}
	childErr  error

	pendMu  sync.Mutex
	pending map[string]chan piRPCResponse
	// Guarded by pendMu.
	readClosed bool

	stateMu       sync.Mutex
	sessionID     string
	sessionTitle  string
	logPath       string
	logFile       *os.File
	modelLabel    string
	effortLabel   string
	contextWindow int
	working       bool
	streamedText  bool
	msgSeq        int64
	curMsgID      string
	activeDialog  *piExtDialog
	askSeq        int64         // requests raised so far
	ask           *bridgeAsk    // the one open, as its pane meta tells it
	askEnd        *bridgeAskEnd // how the last one ended
	toolNames     map[string]string
	lastCtrlC     time.Time
	lastStderr    string

	turnSeq  int64
	turnDone chan struct{}
	endTimer *time.Timer

	promptQueue chan string
	permReply   chan string
	done        chan struct{}
}

func (b *piRPCBridge) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	if b.pending == nil {
		b.pending = map[string]chan piRPCResponse{}
	}
	if b.promptQueue == nil {
		b.promptQueue = make(chan string, 64)
	}
	if b.permReply == nil {
		b.permReply = make(chan string, 4)
	}
	if b.endGraceDelay <= 0 {
		b.endGraceDelay = defaultPiEndGraceDelay
	}
	b.done = make(chan struct{})
	defer func() {
		cancel()
		close(b.done)
		if b.cmd != nil {
			b.cleanup()
		}
	}()

	if err := os.MkdirAll(b.transcriptDir, 0o700); err != nil {
		return fmt.Errorf("create transcript dir: %w", err)
	}
	b.toolNames = map[string]string{}

	if err := b.startPi(ctx); err != nil {
		return err
	}
	b.childDone = make(chan struct{})
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		b.copyStderr()
	}()
	go func() {
		b.readRPCLoop()
		<-stderrDone
		b.childErr = b.cmd.Wait()
		close(b.childDone)
	}()

	// 1) Handshake via get_state to obtain sessionId, model, thinkingLevel, sessionName.
	if err := b.initSession(ctx); err != nil {
		return err
	}

	// 2) Persist local pane metadata, render the ready banner, and start the
	//    stdin reader BEFORE advertising idle readiness to Herdr so an immediate
	//    first prompt written after startBridgeAgent returns can never outrace
	//    banner output, local transcript discovery, or the PTY input loop.
	b.writePaneMeta()
	b.printBanner()

	inputReady := make(chan struct{})
	b.loopWG.Add(1)
	go func() {
		defer b.loopWG.Done()
		b.inputLoop(ctx, cancel, inputReady)
	}()
	<-inputReady

	// 3) Report active agent & session metadata to Herdr, then run prompt loop.
	b.reportAgent("idle", "")
	b.reportSession()

	promptDone := make(chan struct{})
	b.loopWG.Add(1)
	go func() {
		defer b.loopWG.Done()
		defer close(promptDone)
		b.promptLoop(ctx)
	}()

	var runErr error
	select {
	case <-ctx.Done():
	case <-promptDone:
	case <-b.childDone:
		if b.childErr != nil && ctx.Err() == nil {
			runErr = fmt.Errorf("pi rpc exited: %w", b.childErr)
		}
	}
	cancel()
	select {
	case <-promptDone:
	case <-time.After(2 * time.Second):
	}
	if runErr == nil && b.cancelWD.expired() {
		runErr = fmt.Errorf("pi cancel timed out after %s", b.cancelWD.timeoutOrDefault(b.cancelTimeout))
	}
	return runErr
}

func (b *piRPCBridge) startPi(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rpcArgs := piRPCArgs(b.cfg)
	// The bridge owns shutdown: CommandContext would SIGKILL pi on cancel
	// before EOF/SIGTERM gives it a chance to flush session state.
	cmd := exec.Command(b.cfg.Bin, rpcArgs...)
	cmd.Dir = b.cfg.Cwd
	cmd.Env = stripHerdrHookEnv(piEnv(os.Environ()))
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	errPipe, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start pi rpc: %w", err)
	}
	if !isHubSystemName(b.cfg.Name) && cmd.Process != nil {
		bumpProcessOOMScoreAdj(cmd.Process.Pid, workerOOMScoreAdj)
	}
	b.cmd, b.rpcIn, b.rpcOut, b.rpcErr = cmd, in, out, errPipe
	return nil
}

func (b *piRPCBridge) copyStderr() {
	r := bufio.NewReaderSize(b.rpcErr, 64*1024)
	for {
		line, err := r.ReadString('\n')
		if s := strings.TrimSpace(stripANSI(line)); s != "" {
			b.stateMu.Lock()
			b.lastStderr = s
			b.stateMu.Unlock()
			b.printf("\x1b[33m%s\x1b[0m\n", s)
		}
		if err != nil {
			return
		}
	}
}

func (b *piRPCBridge) initSession(ctx context.Context) error {
	initCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	resp, err := b.callRPC(initCtx, "get_state", nil)
	if err != nil {
		b.stateMu.Lock()
		hint := b.lastStderr
		b.stateMu.Unlock()
		if b.cfg.Resume != "" && hint != "" {
			return fmt.Errorf("pi resume session %s failed (%s); start a fresh worker if cwd changed: %w", b.cfg.Resume, hint, err)
		}
		if hint != "" {
			return fmt.Errorf("pi get_state failed (%s): %w", hint, err)
		}
		return fmt.Errorf("pi get_state: %w", err)
	}

	var st struct {
		SessionID          string `json:"sessionId"`
		SessionFile        string `json:"sessionFile"`
		SessionName        string `json:"sessionName"`
		ThinkingLevel      string `json:"thinkingLevel"`
		ContextWindow      int    `json:"contextWindow"`
		ContextWindowSnake int    `json:"context_window"`
		Model              *struct {
			ID                 string `json:"id"`
			Name               string `json:"name"`
			Provider           string `json:"provider"`
			ContextWindow      int    `json:"contextWindow"`
			ContextWindowSnake int    `json:"context_window"`
		} `json:"model"`
	}
	_ = json.Unmarshal(resp.Data, &st)

	sid := strings.TrimSpace(st.SessionID)
	if sid == "" {
		sid = strings.TrimSpace(b.cfg.Resume)
	}
	if sid == "" {
		return errors.New("pi get_state returned empty sessionId")
	}

	lp := filepath.Join(b.transcriptDir, sid+".jsonl")
	hadExisting := fileNonEmpty(lp)
	f, err := os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open transcript %s: %w", lp, err)
	}

	modelLabel := ""
	ctxWin := firstPositive(st.ContextWindow, st.ContextWindowSnake)
	if st.Model != nil {
		modelLabel = orStr(strings.TrimSpace(st.Model.Name), strings.TrimSpace(st.Model.ID))
		ctxWin = firstPositive(st.Model.ContextWindow, st.Model.ContextWindowSnake, ctxWin)
	}
	effortLabel := strings.TrimSpace(st.ThinkingLevel)

	b.stateMu.Lock()
	b.sessionID = sid
	b.sessionTitle = strings.TrimSpace(st.SessionName)
	b.logPath = lp
	b.logFile = f
	b.modelLabel = modelLabel
	b.effortLabel = effortLabel
	if ctxWin > 0 {
		b.contextWindow = ctxWin
	}
	b.stateMu.Unlock()

	// If resuming without a local JSONL transcript, backfill history via get_messages.
	if b.cfg.Resume != "" && !hadExisting {
		b.backfillHistory(ctx)
	}
	return nil
}

func (b *piRPCBridge) backfillHistory(ctx context.Context) {
	msgCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := b.callRPC(msgCtx, "get_messages", nil)
	if err != nil {
		return
	}
	var data struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(resp.Data, &data) != nil {
		return
	}
	b.stateMu.Lock()
	defaultCtxWin := b.contextWindow
	b.stateMu.Unlock()
	for i, raw := range data.Messages {
		var m struct {
			Role               string          `json:"role"`
			Content            json.RawMessage `json:"content"`
			ToolCallID         string          `json:"toolCallId"`
			ToolName           string          `json:"toolName"`
			IsError            bool            `json:"isError"`
			StopReason         string          `json:"stopReason"`
			ErrorMessage       string          `json:"errorMessage"`
			ContextWindow      int             `json:"contextWindow"`
			ContextWindowSnake int             `json:"context_window"`
			Usage              *piUsagePayload `json:"usage"`
		}
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		switch m.Role {
		case "user":
			if text := extractPiMessageText(m.Content); text != "" {
				b.appendLog(acpLogEntry{Type: "user", ID: fmt.Sprintf("replay-u-%d", i), Text: text})
			}
		case "assistant":
			var blocks []struct {
				Type      string          `json:"type"`
				Text      string          `json:"text"`
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if json.Unmarshal(m.Content, &blocks) == nil {
				for j, bl := range blocks {
					switch bl.Type {
					case "text":
						if bl.Text != "" {
							b.appendLog(acpLogEntry{Type: "assistant_chunk", ID: fmt.Sprintf("replay-a-%d", i), Text: bl.Text})
						}
					case "toolCall":
						b.appendLog(acpLogEntry{
							Type:   "tool",
							ID:     orStr(bl.ID, fmt.Sprintf("replay-tc-%d-%d", i, j)),
							Title:  strings.TrimSpace(bl.Name),
							Status: "completed",
							Input:  bridgeLogInput(bl.Name, bl.Arguments, formatACPToolInput(bl.Arguments)),
						})
					}
				}
			} else if text := extractPiMessageText(m.Content); text != "" {
				b.appendLog(acpLogEntry{Type: "assistant_chunk", ID: fmt.Sprintf("replay-a-%d", i), Text: text})
			}
			if m.StopReason != "error" && m.StopReason != "aborted" && m.Usage != nil {
				winHint := firstPositive(m.ContextWindow, m.ContextWindowSnake, defaultCtxWin)
				if used, win, inTok, outTok := m.Usage.extract(winHint); used > 0 {
					b.stateMu.Lock()
					replayModel := b.modelLabel
					b.stateMu.Unlock()
					b.appendLog(acpLogEntry{
						Type:         "usage",
						Model:        replayModel,
						Used:         used,
						Window:       win,
						InputTokens:  inTok,
						OutputTokens: outTok,
					})
				}
			}
			if m.StopReason == "error" && strings.TrimSpace(m.ErrorMessage) != "" {
				b.appendLog(acpLogEntry{Type: "error", Text: strings.TrimSpace(m.ErrorMessage)})
			}
		case "toolResult":
			out := extractPiMessageText(m.Content)
			status := "completed"
			if m.IsError {
				status = "failed"
			}
			b.appendLog(acpLogEntry{
				Type:   "tool",
				ID:     m.ToolCallID,
				Title:  strings.TrimSpace(m.ToolName),
				Status: status,
				Output: out,
				Error:  m.IsError,
			})
		}
	}
}

func (b *piRPCBridge) printBanner() {
	b.stateMu.Lock()
	sid, model, effort := b.sessionID, b.modelLabel, b.effortLabel
	b.stateMu.Unlock()
	if model == "" {
		model = orStr(b.cfg.Model, "default")
	}
	if effort == "" {
		effort = effectiveEffort("pi", b.cfg.Model, b.cfg.Effort)
	}
	mode := "default"
	if b.cfg.Bypass {
		mode = "approve"
	}
	shortID := sid
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	action := "ready"
	if b.cfg.Resume != "" {
		action = "resumed"
	}
	if effort != "" {
		b.printf("\x1b[1mPi\x1b[0m \x1b[2m(%s · %s · %s · %s · %s)\x1b[0m\n❯ ", model, effort, mode, action, shortID)
	} else {
		b.printf("\x1b[1mPi\x1b[0m \x1b[2m(%s · %s · %s · %s)\x1b[0m\n❯ ", model, mode, action, shortID)
	}
}

func (b *piRPCBridge) cleanup() {
	b.cancelWD.disarm()
	b.stateMu.Lock()
	if b.endTimer != nil {
		b.endTimer.Stop()
		b.endTimer = nil
	}
	b.stateMu.Unlock()
	stopBridgeChildProcess(b.cmd, b.rpcIn, b.rpcOut, b.rpcErr, b.childDone, b.cancelWD.expired())
	b.loopWG.Wait()
	b.requestWG.Wait()
	b.reportRelease()
	removeACPPaneMeta(b.transcriptDir, b.paneID, os.Getpid())
	b.stateMu.Lock()
	if b.logFile != nil {
		_ = b.logFile.Close()
		b.logFile = nil
	}
	b.stateMu.Unlock()
}

// ---------------------------------------------------------------- JSONL transport

func (b *piRPCBridge) sendJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	if b.rpcIn == nil {
		return io.ErrClosedPipe
	}
	if f, ok := b.rpcIn.(*os.File); ok {
		if f.SetWriteDeadline(time.Now().Add(15*time.Second)) == nil {
			defer f.SetWriteDeadline(time.Time{})
		}
	}
	_, err = b.rpcIn.Write(append(raw, '\n'))
	return err
}

func (b *piRPCBridge) callRPC(ctx context.Context, cmdType string, extra map[string]any) (piRPCResponse, error) {
	if err := ctx.Err(); err != nil {
		return piRPCResponse{}, err
	}
	id := fmt.Sprintf("req-%d", b.nextID.Add(1))
	ch := make(chan piRPCResponse, 1)
	b.pendMu.Lock()
	if b.readClosed {
		b.pendMu.Unlock()
		return piRPCResponse{}, io.EOF
	}
	b.pending[id] = ch
	b.pendMu.Unlock()
	defer func() {
		b.pendMu.Lock()
		delete(b.pending, id)
		b.pendMu.Unlock()
	}()

	payload := map[string]any{"id": id, "type": cmdType}
	for k, v := range extra {
		payload[k] = v
	}
	if err := b.sendJSON(payload); err != nil {
		return piRPCResponse{}, err
	}
	select {
	case <-ctx.Done():
		return piRPCResponse{}, ctx.Err()
	case resp, ok := <-ch:
		if !ok {
			return piRPCResponse{}, io.EOF
		}
		if !resp.Success {
			return resp, errors.New(orStr(strings.TrimSpace(resp.Error), "pi rpc command failed: "+cmdType))
		}
		return resp, nil
	}
}

// readRPCLoop reads strict LF-delimited JSONL records using bufio.Reader.ReadBytes('\n')
// so arbitrarily large payloads never hit bufio.Scanner's 64KB token limit.
func (b *piRPCBridge) readRPCLoop() {
	r := bufio.NewReaderSize(b.rpcOut, 256*1024)
	defer func() {
		b.pendMu.Lock()
		b.readClosed = true
		for id, ch := range b.pending {
			close(ch)
			delete(b.pending, id)
		}
		b.pendMu.Unlock()
		b.finishActiveTurn()
	}()
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			line = bytes.TrimSuffix(line, []byte("\n"))
			line = bytes.TrimSuffix(line, []byte("\r"))
			if len(bytes.TrimSpace(line)) > 0 {
				b.dispatchLine(line)
			}
		}
		if err != nil {
			return
		}
	}
}

func (b *piRPCBridge) dispatchLine(raw []byte) {
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &head) != nil || head.Type == "" {
		return
	}
	if head.Type == "response" {
		var resp piRPCResponse
		if json.Unmarshal(raw, &resp) == nil && resp.ID != "" {
			b.pendMu.Lock()
			ch := b.pending[resp.ID]
			b.pendMu.Unlock()
			if ch != nil {
				select {
				case ch <- resp:
				default:
				}
			}
		}
		return
	}
	if head.Type == "extension_ui_request" {
		cp := append([]byte(nil), raw...)
		b.requestWG.Add(1)
		go func() {
			defer b.requestWG.Done()
			b.handleExtUIRequest(cp)
		}()
		return
	}
	b.handleEvent(head.Type, raw)
}

// ---------------------------------------------------------------- event handling

func (b *piRPCBridge) cancelEndTimerLocked() {
	if b.endTimer != nil {
		b.endTimer.Stop()
		b.endTimer = nil
	}
}

func (b *piRPCBridge) finishTurnLocked(expectedSeq int64) {
	if expectedSeq != 0 && b.turnSeq != expectedSeq {
		return
	}
	b.cancelEndTimerLocked()
	if b.turnDone != nil {
		close(b.turnDone)
		b.turnDone = nil
	}
}

func (b *piRPCBridge) finishActiveTurn() {
	b.stateMu.Lock()
	b.finishTurnLocked(0)
	b.stateMu.Unlock()
}

func (b *piRPCBridge) handleEvent(evType string, raw []byte) {
	switch evType {
	case "agent_start", "turn_start", "compaction_start", "summarization_retry_scheduled",
		"message_start", "message_update", "message_end",
		"tool_execution_start", "tool_execution_end",
		"auto_retry_start", "agent_end", "agent_settled":
		b.cancelWD.noteProgress()
	}
	switch evType {
	case "agent_start", "turn_start", "compaction_start", "summarization_retry_scheduled":
		b.stateMu.Lock()
		b.cancelEndTimerLocked()
		b.stateMu.Unlock()

	case "message_start":
		var ev struct {
			Message struct {
				Role string `json:"role"`
			} `json:"message"`
		}
		if json.Unmarshal(raw, &ev) == nil && ev.Message.Role == "assistant" {
			b.stateMu.Lock()
			b.cancelEndTimerLocked()
			b.msgSeq++
			b.curMsgID = fmt.Sprintf("m-%d", b.msgSeq)
			b.stateMu.Unlock()
		}

	case "message_update":
		var ev struct {
			AssistantMessageEvent struct {
				Type  string `json:"type"`
				Delta string `json:"delta"`
			} `json:"assistantMessageEvent"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		if ev.AssistantMessageEvent.Type == "text_delta" && ev.AssistantMessageEvent.Delta != "" {
			b.stateMu.Lock()
			b.cancelEndTimerLocked()
			if b.curMsgID == "" {
				b.msgSeq++
				b.curMsgID = fmt.Sprintf("m-%d", b.msgSeq)
			}
			msgID := b.curMsgID
			b.streamedText = true
			b.stateMu.Unlock()
			b.appendLog(acpLogEntry{Type: "assistant_chunk", ID: msgID, Text: ev.AssistantMessageEvent.Delta})
			b.printRaw(ev.AssistantMessageEvent.Delta)
		}

	case "model_select":
		var ev struct {
			Model *struct {
				ID                 string `json:"id"`
				Name               string `json:"name"`
				ContextWindow      int    `json:"contextWindow"`
				ContextWindowSnake int    `json:"context_window"`
			} `json:"model"`
			ContextWindow      int `json:"contextWindow"`
			ContextWindowSnake int `json:"context_window"`
		}
		if json.Unmarshal(raw, &ev) == nil {
			win := firstPositive(ev.ContextWindow, ev.ContextWindowSnake)
			lbl := ""
			if ev.Model != nil {
				win = firstPositive(ev.Model.ContextWindow, ev.Model.ContextWindowSnake, win)
				lbl = orStr(strings.TrimSpace(ev.Model.Name), strings.TrimSpace(ev.Model.ID))
			}
			if lbl != "" || win > 0 {
				b.stateMu.Lock()
				if lbl != "" {
					b.modelLabel = lbl
				}
				if win > 0 {
					b.contextWindow = win
				}
				b.stateMu.Unlock()
			}
		}

	case "message_end":
		var ev struct {
			ContextWindow      int `json:"contextWindow"`
			ContextWindowSnake int `json:"context_window"`
			Message            struct {
				Role               string          `json:"role"`
				StopReason         string          `json:"stopReason"`
				ErrorMessage       string          `json:"errorMessage"`
				ContextWindow      int             `json:"contextWindow"`
				ContextWindowSnake int             `json:"context_window"`
				Usage              *piUsagePayload `json:"usage"`
				Model              *struct {
					ContextWindow      int `json:"contextWindow"`
					ContextWindowSnake int `json:"context_window"`
				} `json:"model"`
			} `json:"message"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		if ev.Message.Role == "assistant" {
			evWin := firstPositive(ev.ContextWindow, ev.ContextWindowSnake, ev.Message.ContextWindow, ev.Message.ContextWindowSnake)
			if ev.Message.Model != nil {
				evWin = firstPositive(evWin, ev.Message.Model.ContextWindow, ev.Message.Model.ContextWindowSnake)
			}
			b.stateMu.Lock()
			hadStream := b.streamedText
			b.streamedText = false
			b.msgSeq++
			b.curMsgID = fmt.Sprintf("m-%d", b.msgSeq)
			if evWin > 0 {
				b.contextWindow = evWin
			}
			ctxWin := firstPositive(evWin, b.contextWindow)
			curModel := b.modelLabel
			b.stateMu.Unlock()
			if ev.Message.StopReason != "error" && ev.Message.StopReason != "aborted" && ev.Message.Usage != nil {
				if used, win, inTok, outTok := ev.Message.Usage.extract(ctxWin); used > 0 {
					b.appendLog(acpLogEntry{
						Type:         "usage",
						Model:        curModel,
						Used:         used,
						Window:       win,
						InputTokens:  inTok,
						OutputTokens: outTok,
					})
				}
			}
			if errMsg := strings.TrimSpace(ev.Message.ErrorMessage); ev.Message.StopReason == "error" && errMsg != "" {
				if hadStream {
					b.printRaw("\n")
				}
				b.appendLog(acpLogEntry{Type: "error", Text: errMsg})
				b.printf("\x1b[31m⚠ Error: %s\x1b[0m\n", errMsg)
			}
		}

	case "tool_execution_start":
		var ev struct {
			ToolCallID string          `json:"toolCallId"`
			ToolName   string          `json:"toolName"`
			Args       json.RawMessage `json:"args"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		title := orStr(strings.TrimSpace(ev.ToolName), "Tool")
		input := bridgeLogInput(title, ev.Args, formatACPToolInput(ev.Args))
		b.stateMu.Lock()
		b.cancelEndTimerLocked()
		hadStream := b.streamedText
		b.streamedText = false
		if ev.ToolCallID != "" {
			b.toolNames[ev.ToolCallID] = title
		}
		canReportWorking := b.working && b.activeDialog == nil
		b.stateMu.Unlock()
		if hadStream {
			b.printRaw("\n")
		}
		b.appendLog(acpLogEntry{
			Type:   "tool",
			ID:     ev.ToolCallID,
			Title:  title,
			Status: "in_progress",
			Input:  input,
		})
		b.printf("\x1b[2m● %s\x1b[0m\n", title)
		if canReportWorking {
			b.reportAgent("working", title)
		}

	case "tool_execution_end":
		var ev struct {
			ToolCallID string `json:"toolCallId"`
			ToolName   string `json:"toolName"`
			Result     struct {
				Content json.RawMessage `json:"content"`
			} `json:"result"`
			IsError bool `json:"isError"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		b.stateMu.Lock()
		prevName := b.toolNames[ev.ToolCallID]
		b.stateMu.Unlock()
		title := orStr(strings.TrimSpace(ev.ToolName), orStr(prevName, "Tool"))
		output := extractPiMessageText(ev.Result.Content)
		status := "completed"
		if ev.IsError {
			status = "failed"
		}
		b.appendLog(acpLogEntry{
			Type:   "tool",
			ID:     ev.ToolCallID,
			Title:  title,
			Status: status,
			Output: output,
			Error:  ev.IsError,
		})
		if ev.IsError {
			b.printf("\x1b[31m  ✗ %s\x1b[0m\n", title)
		} else {
			b.printf("\x1b[2m  ✓ %s\x1b[0m\n", title)
		}

	case "auto_retry_start":
		var ev struct {
			Attempt      int    `json:"attempt"`
			MaxAttempts  int    `json:"maxAttempts"`
			ErrorMessage string `json:"errorMessage"`
		}
		if json.Unmarshal(raw, &ev) == nil {
			b.stateMu.Lock()
			b.cancelEndTimerLocked()
			b.stateMu.Unlock()
			b.printf("\x1b[2m[retrying %d/%d: %s]\x1b[0m\n", ev.Attempt, ev.MaxAttempts, clip(oneLine(ev.ErrorMessage), 100))
		}

	case "auto_retry_end":
		var ev struct {
			Success    bool   `json:"success"`
			FinalError string `json:"finalError"`
		}
		if json.Unmarshal(raw, &ev) == nil && !ev.Success {
			if msg := strings.TrimSpace(ev.FinalError); msg != "" {
				b.appendLog(acpLogEntry{Type: "error", Text: msg})
				b.printf("\x1b[31m⚠ Error: %s\x1b[0m\n", msg)
			}
		}

	case "extension_error":
		var ev struct {
			Event string `json:"event"`
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &ev) == nil && strings.TrimSpace(ev.Error) != "" {
			b.printf("\x1b[33m[extension %s error: %s]\x1b[0m\n", orStr(ev.Event, "hook"), strings.TrimSpace(ev.Error))
		}

	case "agent_end":
		var ev struct {
			WillRetry bool `json:"willRetry"`
		}
		_ = json.Unmarshal(raw, &ev)
		b.stateMu.Lock()
		b.cancelEndTimerLocked()
		if !ev.WillRetry && b.turnDone != nil {
			seq := b.turnSeq
			delay := b.endGraceDelay
			b.endTimer = time.AfterFunc(delay, func() {
				b.stateMu.Lock()
				b.finishTurnLocked(seq)
				b.stateMu.Unlock()
			})
		}
		b.stateMu.Unlock()

	case "agent_settled":
		b.stateMu.Lock()
		b.finishTurnLocked(b.turnSeq)
		b.stateMu.Unlock()
	}
}

func extractPiMessageText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(trimmed, &blocks) == nil {
		var parts []string
		for _, bl := range blocks {
			if bl.Type == "text" && bl.Text != "" {
				parts = append(parts, bl.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

// ---------------------------------------------------------------- extension UI requests

func (b *piRPCBridge) handleExtUIRequest(raw []byte) {
	var req struct {
		ID         string   `json:"id"`
		Method     string   `json:"method"`
		Title      string   `json:"title"`
		Message    string   `json:"message"`
		Options    []string `json:"options"`
		NotifyType string   `json:"notifyType"`
	}
	if json.Unmarshal(raw, &req) != nil || req.Method == "" {
		return
	}

	switch req.Method {
	case "setTitle":
		if title := strings.TrimSpace(req.Title); title != "" {
			b.stateMu.Lock()
			changed := title != b.sessionTitle
			b.sessionTitle = title
			b.stateMu.Unlock()
			if changed {
				b.writePaneMeta()
			}
		}
	case "notify":
		if msg := strings.TrimSpace(req.Message); msg != "" {
			switch req.NotifyType {
			case "error":
				b.printf("\x1b[31m[pi] %s\x1b[0m\n", msg)
			case "warning":
				b.printf("\x1b[33m[pi] %s\x1b[0m\n", msg)
			default:
				b.printf("\x1b[2m[pi] %s\x1b[0m\n", msg)
			}
		}
	case "setStatus", "setWidget", "set_editor_text":
		// Fire-and-forget TUI-only methods: consume silently.
	case "input", "editor":
		// Headless bridge cannot open a free-form editor; cancel immediately so
		// extensions never deadlock waiting for stdin.
		_ = b.sendJSON(map[string]any{
			"type":      "extension_ui_response",
			"id":        req.ID,
			"cancelled": true,
		})
	case "confirm", "select":
		opts := req.Options
		if req.Method == "confirm" {
			opts = []string{"Yes", "No"}
		}
		if len(opts) == 0 {
			_ = b.sendJSON(map[string]any{
				"type":      "extension_ui_response",
				"id":        req.ID,
				"cancelled": true,
			})
			return
		}
		b.handleExtDialog(req.ID, req.Method, orStr(strings.TrimSpace(req.Title), "Confirm"), strings.TrimSpace(req.Message), opts)
	}
}

func (b *piRPCBridge) handleExtDialog(id, method, title, message string, options []string) {
	// Serialize interactive extension dialogs so concurrent requests queue
	// cleanly instead of overwriting activeDialog or racing on permReply.
	b.dialogMu.Lock()
	defer b.dialogMu.Unlock()
	select {
	case <-b.done:
		return
	default:
	}

	drainBridgeReplies(b.permReply)

	b.stateMu.Lock()
	hadStream := b.streamedText
	b.streamedText = false
	b.stateMu.Unlock()
	if hadStream {
		b.printRaw("\n")
	}

	header := "Pi 提问：" + title
	if method == "confirm" {
		header = "Pi 请求确认：" + title
	}
	menuText, menuLines := renderBridgeMenu(header, message, options)

	b.stateMu.Lock()
	b.askSeq++
	dlg := &piExtDialog{
		ID:      id,
		Method:  method,
		Title:   title,
		Message: message,
		Options: options,
		Lines:   menuLines,
		Seq:     b.askSeq,
	}
	b.ask = &bridgeAsk{Seq: dlg.Seq, ID: id, Header: header, Detail: message, Options: options}
	b.stateMu.Unlock()
	b.writePaneMeta() // before its menu shows: Calico reads it there

	b.stateMu.Lock()
	b.activeDialog = dlg
	b.stateMu.Unlock()
	b.printRaw(menuText)
	b.reportAgent("blocked", "Prompt: "+title)

	// A number of its options; y or n for a confirm.
	valid := func(c string) bool {
		_, ok := bridgeNumber(c, len(options))
		return ok || method == "confirm" && (strings.EqualFold(c, "y") || strings.EqualFold(c, "n"))
	}
	var choice, by string
	for ok := false; !ok; {
		select {
		case raw := <-b.permReply:
			choice, by, ok = bridgeReply(raw, dlg.Seq, valid)
		case <-b.done:
			b.endAsk(dlg.Seq, "")
			return
		}
	}

	stillWorking := b.endAsk(dlg.Seq, by)

	if seq := eraseBridgeMenuSeq(b.tty, menuLines); seq != "" {
		b.printRaw(seq)
	}

	reportResume := func(msg string) {
		if stillWorking {
			b.reportAgent("working", msg)
		} else {
			b.reportAgent("idle", "")
		}
	}

	if choice == "esc" {
		b.printf("\x1b[33m[✗ 已取消: %s]\x1b[0m\n", title)
		reportResume("Cancelled")
		_ = b.sendJSON(map[string]any{
			"type":      "extension_ui_response",
			"id":        id,
			"cancelled": true,
		})
		return
	}

	if method == "confirm" {
		confirmed := choice == "1" || strings.EqualFold(choice, "y")
		label := "No"
		if confirmed {
			label = "Yes"
		}
		b.printf("\x1b[32m[✓ 已选择: %s · %s]\x1b[0m\n", label, title)
		reportResume("Continuing…")
		_ = b.sendJSON(map[string]any{
			"type":      "extension_ui_response",
			"id":        id,
			"confirmed": confirmed,
		})
		return
	}

	idx, _ := bridgeNumber(choice, len(options)) // bridgeReply took only one it has
	picked := options[idx-1]
	b.printf("\x1b[32m[✓ 已选择: %s · %s]\x1b[0m\n", picked, title)
	reportResume("Continuing…")
	_ = b.sendJSON(map[string]any{
		"type":  "extension_ui_response",
		"id":    id,
		"value": picked,
	})
}

// ---------------------------------------------------------------- prompt & input loops

func (b *piRPCBridge) promptLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case text, ok := <-b.promptQueue:
			if !ok {
				return
			}
			b.executePrompt(ctx, text)
		}
	}
}

func (b *piRPCBridge) executePrompt(ctx context.Context, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}

	turnDone := make(chan struct{})
	b.stateMu.Lock()
	b.cancelEndTimerLocked()
	b.turnSeq++
	seq := b.turnSeq
	b.turnDone = turnDone
	b.working = true
	b.streamedText = false
	b.msgSeq++
	b.curMsgID = fmt.Sprintf("m-%d", b.msgSeq)
	b.stateMu.Unlock()

	b.appendLog(acpLogEntry{Type: "user", Text: text})
	b.printf("\n\x1b[1m> %s\x1b[0m\n", clip(oneLine(text), bridgePromptPreviewBytes))
	b.reportAgent("working", "Thinking…")

	params := map[string]any{"message": text}
	if imgs := b.buildPromptImages(text); len(imgs) > 0 {
		params["images"] = imgs
	}
	_, err := b.callRPC(ctx, "prompt", params)
	if err != nil {
		b.cancelWD.disarm()
		b.stateMu.Lock()
		b.finishTurnLocked(seq)
		b.streamedText = false
		b.working = false
		b.stateMu.Unlock()
		if ctx.Err() == nil {
			msg := err.Error()
			b.appendLog(acpLogEntry{Type: "error", Text: msg})
			b.printf("\x1b[31m⚠ Error: %s\x1b[0m\n", msg)
		}
		b.printRaw("\n❯ ")
		b.reportAgent("idle", "")
		return
	}

	select {
	case <-turnDone:
	case <-ctx.Done():
	}

	b.cancelWD.disarm()
	b.stateMu.Lock()
	b.cancelEndTimerLocked()
	if b.turnSeq == seq {
		b.turnDone = nil
	}
	hadStream := b.streamedText
	b.streamedText = false
	b.working = false
	b.stateMu.Unlock()

	if hadStream {
		b.printRaw("\n")
	}
	b.printRaw("\n❯ ")
	b.reportAgent("idle", "")
}

func (b *piRPCBridge) armCancelWatchdog(turnSeq int64, cancel context.CancelFunc) {
	b.cancelWD.arm(turnSeq, b.cancelTimeout, func(timeout time.Duration) {
		b.printf("\n\x1b[33m%s cancel timed out after %s; exiting bridge for clean restart\x1b[0m\n", piBridgeLogPrefix, timeout.Round(time.Millisecond))
		cancel()
	})
}

func (b *piRPCBridge) interruptTurnAsync(ctx context.Context) {
	b.requestWG.Add(1)
	go func() {
		defer b.requestWG.Done()
		ic, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_, _ = b.callRPC(ic, "clear_queue", nil)
		_, _ = b.callRPC(ic, "abort", nil)
	}()
}

func (b *piRPCBridge) inputLoop(ctx context.Context, cancel context.CancelFunc, ready chan<- struct{}) {
	evCh := make(chan bridgeInputEvent, 32)
	startBridgeInput(b.stdin, func() bool {
		b.stateMu.Lock()
		defer b.stateMu.Unlock()
		return b.activeDialog != nil
	}, evCh)
	if ready != nil {
		close(ready)
	}

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-evCh:
			if !ok {
				return
			}
			switch ev.kind {
			case "prompt":
				select {
				case b.promptQueue <- ev.text:
				case <-ctx.Done():
					return
				}
			case "perm", "answer":
				if ev.kind == "answer" {
					ev.text = bridgeCalicoReply + ev.text
				}
				select {
				case b.permReply <- ev.text:
				default:
				}
			case "esc":
				b.stateMu.Lock()
				hasDlg := b.activeDialog != nil
				working := b.working
				turnSeq := b.turnSeq
				b.stateMu.Unlock()
				if hasDlg {
					select {
					case b.permReply <- "esc":
					default:
					}
				} else if working {
					b.armCancelWatchdog(turnSeq, cancel)
					b.interruptTurnAsync(ctx)
				} else {
					b.reportAgent("idle", "")
				}
			case "ctrl_c":
				b.stateMu.Lock()
				hasDlg := b.activeDialog != nil
				working := b.working
				turnSeq := b.turnSeq
				prev := b.lastCtrlC
				b.lastCtrlC = time.Now()
				b.stateMu.Unlock()
				if hasDlg {
					select {
					case b.permReply <- "esc":
					default:
					}
				} else if working && time.Since(prev) > 2*time.Second {
					b.printf("\n\x1b[33m[Interrupting… press Ctrl-C again to exit]\x1b[0m\n")
					b.armCancelWatchdog(turnSeq, cancel)
					b.interruptTurnAsync(ctx)
				} else {
					cancel()
					return
				}
			case "eof":
				if !b.tty {
					close(b.promptQueue)
					return
				}
				cancel()
				return
			}
		}
	}
}

// ---------------------------------------------------------------- transcript, terminal & Herdr helpers

func (b *piRPCBridge) appendLog(e acpLogEntry) {
	raw, err := marshalBridgeLogEntry(e)
	if err != nil {
		return
	}
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	if b.logFile == nil {
		return
	}
	_, _ = b.logFile.Write(raw)
}

func (b *piRPCBridge) printRaw(s string) {
	b.outMu.Lock()
	defer b.outMu.Unlock()
	_, _ = io.WriteString(b.stdout, s)
}

func (b *piRPCBridge) printf(format string, args ...any) {
	b.printRaw(fmt.Sprintf(format, args...))
}

func (b *piRPCBridge) resumeArgv() []string {
	b.stateMu.Lock()
	sid := b.sessionID
	b.stateMu.Unlock()
	return buildBridgeResumeArgv("pi", "--approve", true, b.cfg, sid)
}

func (b *piRPCBridge) writePaneMeta() {
	if b.paneID == "" {
		return
	}
	b.metaMu.Lock()
	defer b.metaMu.Unlock()
	b.stateMu.Lock()
	sid, title, lp, model, effort, ask, end := b.sessionID, b.sessionTitle, b.logPath, b.modelLabel, b.effortLabel, b.ask, b.askEnd
	b.stateMu.Unlock()
	if sid == "" {
		return
	}
	_ = writeACPPaneMeta(b.transcriptDir, acpPaneMeta{
		PaneID:    b.paneID,
		SessionID: sid,
		Path:      lp,
		Cwd:       b.cfg.Cwd,
		Title:     title,
		Model:     model,
		Effort:    effort,
		PID:       os.Getpid(),
		Asks:      bridgeAsksVersion,
		Ask:       ask,
		AskEnd:    end,
	})
}

// endAsk ends request seq, answered by by ("" none), in its pane meta, and
// reports whether a turn still runs.
func (b *piRPCBridge) endAsk(seq int64, by string) (working bool) {
	b.stateMu.Lock()
	b.activeDialog, b.ask, b.askEnd = nil, nil, &bridgeAskEnd{Seq: seq, By: by}
	working = b.working
	b.stateMu.Unlock()
	b.writePaneMeta()
	return working
}

func (b *piRPCBridge) buildPromptImages(text string) []map[string]any {
	home, _ := os.UserHomeDir()
	return buildPromptImageBlocks(text, b.cfg.Cwd, home, b.cfg.CalicoHome)
}

func (b *piRPCBridge) reportAgent(state, msg string) {
	b.stateMu.Lock()
	sid, lp := b.sessionID, b.logPath
	b.stateMu.Unlock()
	var argv []string
	if sid != "" {
		argv = b.resumeArgv()
	}
	var allow func() bool
	switch state {
	case "working":
		allow = func() bool {
			b.stateMu.Lock()
			ok := b.working && b.activeDialog == nil
			b.stateMu.Unlock()
			return ok
		}
	case "idle":
		allow = func() bool {
			b.stateMu.Lock()
			ok := !b.working && b.activeDialog == nil
			b.stateMu.Unlock()
			return ok
		}
	}
	reportBridgeAgent(&b.reportMu, b.herdrSock, b.paneID, piBridgeSource, "pi", state, msg, sid, lp, argv, &b.herdrSeq, allow)
}

func (b *piRPCBridge) reportSession() {
	b.stateMu.Lock()
	sid, lp := b.sessionID, b.logPath
	b.stateMu.Unlock()
	if sid == "" {
		return
	}
	b.writePaneMeta()
	reportBridgeSession(&b.reportMu, b.herdrSock, b.paneID, piBridgeSource, "pi", sid, lp, b.resumeArgv(), &b.herdrSeq)
}

func (b *piRPCBridge) reportRelease() {
	reportBridgeRelease(&b.reportMu, b.herdrSock, b.paneID, piBridgeSource, "pi", &b.herdrSeq)
}

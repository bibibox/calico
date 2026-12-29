package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ACP v1 JSON-RPC 2.0 bridge runtime used by `calico _bridge <provider> [flags]`.
// Shared PTY/paste input, pane metadata, JSONL transcript helpers, Herdr socket
// reporting, and numbered approval menus live in bridge_common.go.

type acpProvider interface {
	Kind() string
	DisplayName() string
	Source() string
	LogPrefix() string
	BinName() string
	BinFlag() string
	BypassFlag() string
	SupportsEffort() bool
	BuildACPArgs(cfg acpBridgeConfig) []string
	BuildEnv(base []string, cfg acpBridgeConfig) []string
	FilterStderrLine(line string) (string, bool)
	PlaceholderToolTitle() string
	DefaultBannerModel(cfg acpBridgeConfig) string
	DefaultBannerEffort(cfg acpBridgeConfig) string
	FormatSessionOpenError(op string, err error) error
}

// acpModelSetter is optionally implemented by providers (such as local ACP
// plugins) that wish to apply the chosen model via ACP `session/set_config_option`
// when the server's reported model differs from the requested model.
type acpModelSetter interface {
	RequestedModel(cfg acpBridgeConfig) string
}

// acpEffortSetter opts a provider into ACP reasoning configuration.
type acpEffortSetter interface {
	RequestedEffort(cfg acpBridgeConfig) string
}

// ACP plugins without a launch-time effort transport can apply their declared
// effort through the session's advertised config options. Keep the opt-in
// alongside the protocol implementation; the plugin manifest is unchanged.
func (p *pluginProvider) RequestedEffort(cfg acpBridgeConfig) string {
	if p.spec.EffortFlag != "" || p.spec.EffortEnv != "" {
		return ""
	}
	return p.effectiveEffort(cfg)
}

func acpProviderFor(kind string) acpProvider {
	switch kind {
	case "doubao":
		return doubaoProvider{}
	case "cursor":
		return cursorProvider{}
	case "omp", "oh-my-pi":
		return ompProvider{}
	}
	return nil
}

// ---------------------------------------------------------------- JSON-RPC wire types

type rpcFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	if len(e.Data) > 0 && string(e.Data) != "null" {
		return fmt.Sprintf("rpc error %d: %s (%s)", e.Code, e.Message, string(e.Data))
	}
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

type acpPermOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type acpPermRequest struct {
	ID         json.RawMessage
	Title      string
	Kind       string
	Command    string
	IsQuestion bool
	Options    []acpPermOption
	Lines      int   // number of terminal lines printed for the prompt menu
	Seq        int64 // its bridgeAsk's
}

// ---------------------------------------------------------------- bridge runtime

type acpBridge struct {
	provider      acpProvider
	cfg           acpBridgeConfig
	herdrSock     string
	paneID        string
	transcriptDir string
	stdin         io.Reader
	stdout        io.Writer
	stderr        io.Writer
	tty           bool

	cmd      *exec.Cmd
	acpIn    io.WriteCloser
	acpOut   io.ReadCloser
	acpErr   io.ReadCloser
	writeMu  sync.Mutex
	outMu    sync.Mutex
	metaMu   sync.Mutex // one pane meta write at a time, each of the state it read
	permMu   sync.Mutex
	reportMu sync.Mutex
	nextID   atomic.Int64
	herdrSeq atomic.Int64

	pendMu     sync.Mutex
	pending    map[int64]chan rpcFrame
	readClosed bool
	requestWG  sync.WaitGroup
	loopWG     sync.WaitGroup

	childDone     chan struct{}
	childErr      error
	caps          acpAgentCapabilities
	sessionOpened bool
	maxFrameBytes int           // optional test override (0 = acpMaxFrameBytes)
	cancelTimeout time.Duration // optional test override (0 = defaultBridgeCancelTimeout)
	cancelWD      bridgeCancelWatchdog

	stateMu         sync.Mutex
	sessionID       string
	sessionTitle    string
	logPath         string
	logFile         *os.File
	modelLabel      string
	effortLabel     string
	replaying       bool
	skipReplayLog   bool
	working         bool
	streamedText    bool
	turnHadOutput   bool
	turnUsageSeen   bool
	turnSeq         int64
	msgSeq          int64
	curMsgID        string
	thoughtSeq      int64
	curThoughtID    string
	curThoughtRawID string
	activePerm      *acpPermRequest
	askSeq          int64         // requests raised so far
	ask             *bridgeAsk    // the one open, as its pane meta tells it
	askEnd          *bridgeAskEnd // how the last one ended
	toolTitles      map[string]string
	toolInputs      map[string]string
	lastCtrlC       time.Time

	promptQueue chan string
	permReply   chan string
	done        chan struct{}
}

func (b *acpBridge) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	if b.provider == nil {
		return errors.New("acp bridge missing provider")
	}
	// ACP session methods require an absolute working directory. Normalize it
	// once so child launch, session RPCs, and pane metadata all agree.
	cwd, err := filepath.Abs(b.cfg.Cwd)
	if err != nil {
		return fmt.Errorf("resolve acp cwd: %w", err)
	}
	b.cfg.Cwd = cwd
	if b.pending == nil {
		b.pending = map[int64]chan rpcFrame{}
	}
	if b.promptQueue == nil {
		b.promptQueue = make(chan string, 64)
	}
	if b.permReply == nil {
		b.permReply = make(chan string, 4)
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
	b.toolTitles = map[string]string{}
	b.toolInputs = map[string]string{}

	if err := b.startACP(ctx); err != nil {
		return err
	}
	b.childDone = make(chan struct{})
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		b.copyStderr()
	}()
	go func() {
		b.readACPLoop()
		<-stderrDone
		b.childErr = b.cmd.Wait()
		close(b.childDone)
	}()

	// 1) ACP initialize (must include non-empty clientInfo.name).
	// Intentionally skip `authenticate` and go straight to session/new|load:
	// pre-authenticated CLIs are already ready, while calling `authenticate`
	// when logged out can spawn a blocking browser OAuth flow.
	initCtx, initCancel := context.WithTimeout(ctx, 30*time.Second)
	initRaw, err := b.callACP(initCtx, "initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{},
		"clientInfo": map[string]any{
			"name":    "calico",
			"version": version,
		},
	})
	initCancel()
	if err != nil {
		return fmt.Errorf("acp initialize: %w", err)
	}

	var initResult struct {
		AgentCapabilities acpAgentCapabilities `json:"agentCapabilities"`
	}
	_ = json.Unmarshal(initRaw, &initResult)
	b.caps = initResult.AgentCapabilities

	// 2) session/new, session/load or session/resume
	if err := b.openSession(ctx); err != nil {
		return err
	}

	// 3) Persist local pane metadata, render the ready banner, and start the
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

	// 4) Report active agent first, then session metadata, to Herdr.
	//    Start promptLoop right after so the initial idle+session lifecycle
	//    reports always precede the first working report, even on pre-buffered stdin.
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
			runErr = fmt.Errorf("%s acp exited: %w", b.provider.Kind(), b.childErr)
		}
	}
	cancel()
	select {
	case <-promptDone:
	case <-time.After(2 * time.Second):
	}
	if runErr == nil && b.cancelWD.expired() {
		runErr = fmt.Errorf("%s cancel timed out after %s", b.provider.Kind(), b.cancelWD.timeoutOrDefault(b.cancelTimeout))
	}
	return runErr
}

func (b *acpBridge) startACP(ctx context.Context) error {
	acpArgs := b.provider.BuildACPArgs(b.cfg)
	if err := ctx.Err(); err != nil {
		return err
	}
	// The bridge owns shutdown: CommandContext would SIGKILL the child as
	// soon as the input loop cancels ctx, before close/EOF can flush sessions.
	cmd := exec.Command(b.cfg.Bin, acpArgs...)
	cmd.Dir = b.cfg.Cwd
	cmd.Env = stripHerdrHookEnv(b.provider.BuildEnv(os.Environ(), b.cfg))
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
		return fmt.Errorf("start %s acp: %w", b.provider.Kind(), err)
	}
	if !isHubSystemName(b.cfg.Name) && cmd.Process != nil {
		bumpProcessOOMScoreAdj(cmd.Process.Pid, workerOOMScoreAdj)
	}
	b.cmd, b.acpIn, b.acpOut, b.acpErr = cmd, in, out, errPipe
	return nil
}

func (b *acpBridge) copyStderr() {
	r := bufio.NewReaderSize(b.acpErr, 64*1024)
	for {
		line, err := r.ReadString('\n')
		if s := strings.TrimSpace(line); s != "" {
			if cleaned, ok := b.provider.FilterStderrLine(s); ok && cleaned != "" {
				b.printf("\x1b[33m%s\x1b[0m\n", cleaned)
			}
		}
		if err != nil {
			return
		}
	}
}

func (b *acpBridge) openSession(ctx context.Context) error {
	sessCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	var raw json.RawMessage
	var err error
	if b.cfg.Resume != "" {
		sid := b.cfg.Resume
		lp := filepath.Join(b.transcriptDir, sid+".jsonl")
		hadExisting := fileNonEmpty(lp)
		f, ferr := os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if ferr != nil {
			return fmt.Errorf("open transcript %s: %w", lp, ferr)
		}
		b.stateMu.Lock()
		b.sessionID = sid
		b.logPath = lp
		b.logFile = f
		method := "session/load"
		if b.caps.SessionCapabilities.Resume != nil {
			method = "session/resume"
		}
		b.replaying = method == "session/load"
		b.skipReplayLog = b.replaying && hadExisting
		b.stateMu.Unlock()

		params := map[string]any{
			"sessionId": sid, "cwd": b.cfg.Cwd, "mcpServers": []any{},
		}
		raw, err = b.callACP(sessCtx, method, params)
		if acpMethodMissing(err) {
			// Legacy agents may omit capabilities, and some agents advertise
			// a method they do not actually implement. Retry only when the
			// method is missing, never on a genuine session error.
			if method == "session/resume" {
				method = "session/load"
			} else {
				method = "session/resume"
			}
			b.stateMu.Lock()
			b.replaying = method == "session/load"
			b.skipReplayLog = b.replaying && hadExisting
			b.stateMu.Unlock()
			raw, err = b.callACP(sessCtx, method, params)
		}
		b.stateMu.Lock()
		b.replaying = false
		b.skipReplayLog = false
		b.curMsgID = ""
		b.curThoughtID = ""
		b.curThoughtRawID = ""
		b.stateMu.Unlock()
		if err != nil {
			return b.provider.FormatSessionOpenError(method+" "+sid, err)
		}
	} else {
		raw, err = b.callACP(sessCtx, "session/new", map[string]any{
			"cwd":        b.cfg.Cwd,
			"mcpServers": []any{},
		})
		if err != nil {
			return b.provider.FormatSessionOpenError("session/new", err)
		}
	}

	var res struct {
		SessionID string `json:"sessionId"`
		Models    *struct {
			CurrentModelID  string `json:"currentModelId"`
			AvailableModels []struct {
				ModelID string `json:"modelId"`
				Name    string `json:"name"`
			} `json:"availableModels"`
		} `json:"models"`
		ConfigOptions []acpConfigOption `json:"configOptions"`
	}
	_ = json.Unmarshal(raw, &res)

	b.stateMu.Lock()
	if b.sessionID == "" {
		b.sessionID = res.SessionID
	}
	if b.sessionID == "" {
		b.stateMu.Unlock()
		return errors.New("acp session/new returned empty sessionId")
	}
	b.sessionOpened = true
	if b.logFile == nil {
		lp := filepath.Join(b.transcriptDir, b.sessionID+".jsonl")
		f, ferr := os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if ferr != nil {
			b.stateMu.Unlock()
			return fmt.Errorf("open transcript %s: %w", lp, ferr)
		}
		b.logPath = lp
		b.logFile = f
	}
	// Resolve human-friendly model & effort labels for the banner.
	currentModelID := ""
	if res.Models != nil {
		currentModelID = res.Models.CurrentModelID
		b.modelLabel = res.Models.CurrentModelID
		for _, m := range res.Models.AvailableModels {
			if m.ModelID == res.Models.CurrentModelID && m.Name != "" {
				b.modelLabel = m.Name
				break
			}
		}
	}
	for _, opt := range res.ConfigOptions {
		if b.provider.SupportsEffort() && opt.isEffort() && opt.CurrentValue != "" {
			b.effortLabel = opt.CurrentValue
		}
		if (opt.ID == "model" || opt.Category == "model") && opt.CurrentValue != "" {
			if currentModelID == "" {
				currentModelID = opt.CurrentValue
			}
			if b.modelLabel == "" {
				b.modelLabel = opt.label(opt.CurrentValue)
			}
		}
	}
	sid := b.sessionID
	b.stateMu.Unlock()

	// Apply model before effort: a model change can replace the effort options.
	// Retain best-effort configuration for agents that use launch-time settings
	// or do not implement either config method.
	if ms, ok := b.provider.(acpModelSetter); ok {
		if want := strings.TrimSpace(ms.RequestedModel(b.cfg)); want != "" {
			modelOpt := acpConfigOption{ID: "model", CurrentValue: currentModelID}
			for _, opt := range res.ConfigOptions {
				if opt.isModel() {
					modelOpt = opt
					if modelOpt.CurrentValue == "" {
						modelOpt.CurrentValue = currentModelID
					}
					break
				}
			}
			value := resolveACPConfigValue(want, modelOpt)
			if value != modelOpt.CurrentValue {
				updated, err := b.setACPConfig(ctx, sid, modelOpt.ID, value)
				if err != nil {
					b.warnConfigSetError(modelOpt.ID, want, err)
				} else {
					label := modelOpt.label(value)
					if res.Models != nil {
						for _, m := range res.Models.AvailableModels {
							if m.ModelID == value && m.Name != "" {
								label = m.Name
								break
							}
						}
					}
					if len(updated) > 0 {
						res.ConfigOptions = updated
						for _, opt := range updated {
							if opt.isModel() && opt.CurrentValue != "" {
								label = opt.label(opt.CurrentValue)
							}
						}
					}
					b.stateMu.Lock()
					b.modelLabel = label
					b.stateMu.Unlock()
				}
			}
		}
	}
	if b.provider.SupportsEffort() {
		want := ""
		if es, ok := b.provider.(acpEffortSetter); ok {
			want = strings.TrimSpace(es.RequestedEffort(b.cfg))
		}
		// Use the effort option returned by the model setter, if any. Do not
		// guess a config ID when the agent has not advertised an effort option.
		for _, effortOpt := range res.ConfigOptions {
			if !effortOpt.isEffort() {
				continue
			}
			if value := resolveACPConfigValue(want, effortOpt); want != "" && value != effortOpt.CurrentValue {
				updated, err := b.setACPConfig(ctx, sid, effortOpt.ID, value)
				if err != nil {
					b.warnConfigSetError(effortOpt.ID, want, err)
				} else {
					effortOpt.CurrentValue = value
					for _, opt := range updated {
						if opt.isEffort() {
							effortOpt = opt
							break
						}
					}
				}
			}
			b.stateMu.Lock()
			b.effortLabel = effortOpt.CurrentValue
			b.stateMu.Unlock()
			break
		}
	}
	return nil
}

func (b *acpBridge) printBanner() {
	b.stateMu.Lock()
	sid, model, effort := b.sessionID, b.modelLabel, b.effortLabel
	b.stateMu.Unlock()
	if model == "" {
		model = b.provider.DefaultBannerModel(b.cfg)
	}
	if b.provider.SupportsEffort() {
		if effort == "" {
			effort = b.provider.DefaultBannerEffort(b.cfg)
		}
	} else {
		effort = ""
	}
	mode := "default"
	if b.cfg.Bypass {
		mode = "bypass"
	} else if b.cfg.PermissionMode != "" {
		mode = b.cfg.PermissionMode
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
		b.printf("\x1b[1m%s\x1b[0m \x1b[2m(%s · %s · %s · %s · %s)\x1b[0m\n❯ ", b.provider.DisplayName(), model, effort, mode, action, shortID)
	} else {
		b.printf("\x1b[1m%s\x1b[0m \x1b[2m(%s · %s · %s · %s)\x1b[0m\n❯ ", b.provider.DisplayName(), model, mode, action, shortID)
	}
}

func (b *acpBridge) cleanup() {
	b.cancelWD.disarm()
	if b.cmd != nil {
		timedOut := b.cancelWD.expired()
		if !timedOut && b.sessionOpened && b.caps.SessionCapabilities.Close != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			closed := make(chan struct{})
			go func() {
				defer close(closed)
				_, _ = b.callACP(ctx, "session/close", map[string]any{"sessionId": b.sessionID})
			}()
			select {
			case <-closed:
			case <-ctx.Done():
				// Closing the pipe also releases a blocked write if the
				// server has stopped reading (or another RPC holds writeMu).
				_ = b.acpIn.Close()
				<-closed
			}
			cancel()
		}
		stopBridgeChildProcess(b.cmd, b.acpIn, b.acpOut, b.acpErr, b.childDone, timedOut)
	}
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

// ---------------------------------------------------------------- ACP JSON-RPC transport

func (b *acpBridge) sendJSON(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	if b.acpIn == nil {
		return io.ErrClosedPipe
	}
	if f, ok := b.acpIn.(*os.File); ok {
		if f.SetWriteDeadline(time.Now().Add(15*time.Second)) == nil {
			defer f.SetWriteDeadline(time.Time{})
		}
	}
	_, err = b.acpIn.Write(append(raw, '\n'))
	return err
}

func (b *acpBridge) callACP(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := b.nextID.Add(1)
	ch := make(chan rpcFrame, 1)
	b.pendMu.Lock()
	if b.readClosed {
		b.pendMu.Unlock()
		return nil, io.EOF
	}
	b.pending[id] = ch
	b.pendMu.Unlock()
	defer func() {
		b.pendMu.Lock()
		delete(b.pending, id)
		b.pendMu.Unlock()
	}()
	if err := b.sendJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case resp, ok := <-ch:
		if !ok {
			return nil, io.EOF
		}
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	}
}

func (b *acpBridge) notifyACP(method string, params any) {
	_ = b.sendJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
}

const (
	acpReadBufBytes             = 256 * 1024
	acpMaxFrameBytes            = 16 * 1024 * 1024 // 16 MiB single-line frame limit (handles >=2 MiB tool outputs & multimodal payloads)
	acpOversizeHeadBytes        = 4096             // bounded header preview preserved when draining an oversize frame
	acpMaxPromptImages          = 8
	acpMaxPromptImageBytes      = 4 * 1024 * 1024
	acpMaxPromptImageTotalBytes = 10 * 1024 * 1024
	acpMaxInboundImageB64Bytes  = 8 * 1024 * 1024
)

// readACPLine reads one newline-delimited JSON-RPC frame up to maxBytes.
// If a frame exceeds maxBytes, the remainder of that line is drained cleanly
// and oversize=true is returned so the bridge stays alive instead of tearing down.
func readACPLine(r *bufio.Reader, maxBytes int) (line []byte, oversize bool, err error) {
	line, _, _, oversize, err = readACPLineWithMeta(r, maxBytes)
	return line, oversize, err
}

// readACPLineWithMeta reads one newline-delimited JSON-RPC frame up to maxBytes.
// When a frame exceeds maxBytes, it drains the remainder in bounded memory while
// returning a small prefix preview (head) and total byte count so the caller can
// fail pending RPC calls or reply to oversize server requests instead of hanging.
func readACPLineWithMeta(r *bufio.Reader, maxBytes int) (line []byte, head []byte, totalBytes int, oversize bool, err error) {
	if maxBytes <= 0 {
		maxBytes = acpMaxFrameBytes
	}
	for {
		frag, rerr := r.ReadSlice('\n')
		totalBytes += len(frag)
		if !oversize {
			if len(line)+len(frag) > maxBytes {
				oversize = true
				if len(line) > 0 {
					n := min(len(line), acpOversizeHeadBytes)
					head = append(head, line[:n]...)
				}
				if rem := acpOversizeHeadBytes - len(head); rem > 0 && len(frag) > 0 {
					head = append(head, frag[:min(len(frag), rem)]...)
				}
				line = nil
			} else if len(frag) > 0 {
				line = append(line, frag...)
			}
		} else if rem := acpOversizeHeadBytes - len(head); rem > 0 && len(frag) > 0 {
			head = append(head, frag[:min(len(frag), rem)]...)
		}
		if rerr == bufio.ErrBufferFull {
			continue
		}
		return line, head, totalBytes, oversize, rerr
	}
}

// extractOversizeRPCMeta scans a truncated JSON-RPC object prefix for top-level
// "id" and "method" fields so oversize responses/requests never deadlock callers.
func extractOversizeRPCMeta(head []byte) (id json.RawMessage, method string) {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(head)))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, ""
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, ""
	}
	skipValue := func() bool {
		t, err := dec.Token()
		if err != nil {
			return false
		}
		d, isDelim := t.(json.Delim)
		if !isDelim {
			return true
		}
		if d != '{' && d != '[' {
			return false
		}
		depth := 1
		for depth > 0 {
			nt, err := dec.Token()
			if err != nil {
				return false
			}
			if nd, ok := nt.(json.Delim); ok {
				switch nd {
				case '{', '[':
					depth++
				case '}', ']':
					depth--
				}
			}
		}
		return true
	}
	for {
		kt, err := dec.Token()
		if err != nil {
			return id, method
		}
		if d, ok := kt.(json.Delim); ok && d == '}' {
			return id, method
		}
		key, ok := kt.(string)
		if !ok {
			return id, method
		}
		switch key {
		case "id":
			vt, err := dec.Token()
			if err != nil {
				return id, method
			}
			switch v := vt.(type) {
			case json.Number:
				id = json.RawMessage(v.String())
			case string:
				if raw, merr := json.Marshal(v); merr == nil {
					id = raw
				}
			case nil:
				id = json.RawMessage("null")
			case json.Delim:
				return id, method
			}
		case "method":
			vt, err := dec.Token()
			if err != nil {
				return id, method
			}
			if s, ok := vt.(string); ok {
				method = s
			}
		default:
			if !skipValue() {
				return id, method
			}
		}
		if len(id) > 0 && method != "" {
			return id, method
		}
	}
}

// readACPLoop reads newline-delimited JSON-RPC frames up to acpMaxFrameBytes (16 MiB)
// so large tool outputs, diffs, and multimodal payloads never silently drop.
func (b *acpBridge) readACPLoop() {
	r := bufio.NewReaderSize(b.acpOut, acpReadBufBytes)
	maxBytes := b.maxFrameBytes
	if maxBytes <= 0 {
		maxBytes = acpMaxFrameBytes
	}
	defer func() {
		b.pendMu.Lock()
		b.readClosed = true
		for id, ch := range b.pending {
			close(ch)
			delete(b.pending, id)
		}
		b.pendMu.Unlock()
	}()
	for {
		line, head, totalBytes, oversize, err := readACPLineWithMeta(r, maxBytes)
		if oversize {
			b.handleOversizeFrame(head, totalBytes, maxBytes)
		} else if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var frame rpcFrame
				if json.Unmarshal(trimmed, &frame) == nil {
					b.dispatchACP(frame)
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (b *acpBridge) handleOversizeFrame(head []byte, totalBytes, maxBytes int) {
	msg := fmt.Sprintf("ACP frame exceeded %d bytes (%d bytes)", maxBytes, totalBytes)
	b.printf("\x1b[33m%s warning: %s\x1b[0m\n", b.provider.LogPrefix(), msg)
	id, method := extractOversizeRPCMeta(head)
	hasID := len(id) > 0 && string(id) != "null"
	switch {
	case hasID && method != "":
		_ = b.sendJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   map[string]any{"code": -32603, "message": msg},
		})
	case hasID && method == "":
		b.dispatchACP(rpcFrame{
			JSONRPC: "2.0",
			ID:      id,
			Error:   &rpcError{Code: -32001, Message: msg},
		})
	default:
		b.stateMu.Lock()
		skipLog := b.skipReplayLog
		b.stateMu.Unlock()
		if !skipLog {
			b.appendLog(acpLogEntry{Type: "error", Text: msg})
		}
	}
}

func (b *acpBridge) dispatchACP(f rpcFrame) {
	hasID := len(f.ID) > 0 && string(f.ID) != "null"
	if f.Method != "" && hasID {
		b.stateMu.Lock()
		working := b.working
		if working {
			b.turnHadOutput = true
		}
		b.stateMu.Unlock()
		if working {
			b.cancelWD.noteProgress()
		}
		b.requestWG.Add(1)
		go func() {
			defer b.requestWG.Done()
			b.handleServerRequest(f)
		}()
		return
	}
	if f.Method != "" {
		b.handleNotification(f)
		return
	}
	if hasID {
		var id int64
		if json.Unmarshal(f.ID, &id) == nil {
			b.pendMu.Lock()
			ch := b.pending[id]
			b.pendMu.Unlock()
			if ch != nil {
				select {
				case ch <- f:
				default:
				}
			}
		}
	}
}

// ---------------------------------------------------------------- ACP notifications & permissions

func (b *acpBridge) handleNotification(f rpcFrame) {
	if f.Method != "session/update" {
		return
	}
	var params struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
	}
	if json.Unmarshal(f.Params, &params) != nil || len(params.Update) == 0 {
		return
	}
	var head struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(params.Update, &head) != nil {
		return
	}
	// Never persist available_commands_update (~60KB) into transcripts.
	if head.SessionUpdate == "available_commands_update" {
		return
	}

	b.stateMu.Lock()
	replaying := b.replaying
	skipLog := b.skipReplayLog
	b.stateMu.Unlock()
	if !replaying {
		switch head.SessionUpdate {
		case "agent_message_chunk", "agent_thought_chunk", "usage_update", "tool_call", "tool_call_update":
			b.cancelWD.noteProgress()
		}
	}

	placeholder := b.provider.PlaceholderToolTitle()

	switch head.SessionUpdate {
	case "user_message_chunk":
		var u struct {
			MessageID string          `json:"messageId"`
			Content   acpContentBlock `json:"content"`
		}
		if json.Unmarshal(params.Update, &u) == nil {
			if rendered := b.renderACPContentBlock(u.Content); rendered != "" {
				b.stateMu.Lock()
				b.curMsgID = ""
				b.curThoughtID = ""
				b.curThoughtRawID = ""
				b.stateMu.Unlock()
				if !skipLog {
					b.appendLog(acpLogEntry{Type: "user", ID: u.MessageID, Text: rendered})
				}
			}
		}

	case "agent_message_chunk":
		var u struct {
			MessageID string          `json:"messageId"`
			Content   acpContentBlock `json:"content"`
		}
		if json.Unmarshal(params.Update, &u) == nil {
			if rendered := b.renderACPContentBlock(u.Content); rendered != "" {
				rawID := strings.TrimSpace(u.MessageID)
				b.stateMu.Lock()
				b.curThoughtID = ""
				b.curThoughtRawID = ""
				var mid string
				if !skipLog {
					if rawID != "" {
						mid = rawID
						b.curMsgID = ""
					} else {
						if b.curMsgID == "" {
							b.msgSeq++
							b.curMsgID = fmt.Sprintf("msg-%d-%d", b.turnSeq, b.msgSeq)
						}
						mid = b.curMsgID
					}
				}
				b.stateMu.Unlock()
				if !skipLog {
					b.appendLog(acpLogEntry{Type: "assistant_chunk", ID: mid, Text: rendered})
				}
				if !replaying {
					b.stateMu.Lock()
					b.streamedText = true
					b.turnHadOutput = true
					b.stateMu.Unlock()
					b.printRaw(rendered)
				}
			}
		}

	case "agent_thought_chunk":
		// Persist thought deltas as dedicated thought_chunk entries for the
		// execution timeline; never mix into assistant_chunk, PTY stdout, or
		// Router context.
		var u struct {
			MessageID string `json:"messageId"`
			Content   struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(params.Update, &u) == nil && u.Content.Text != "" {
			rawID := strings.TrimSpace(u.MessageID)
			b.stateMu.Lock()
			if !replaying {
				b.turnHadOutput = true
			}
			b.curMsgID = ""
			var tid string
			if !skipLog {
				// Some ACP engines reuse a fixed messageId for every thought block
				// within a turn. Allocate a fresh per-segment ID whenever a new
				// thought segment starts (after turn start / tool / assistant chunk)
				// or when the upstream messageId changes.
				if b.curThoughtID == "" || (rawID != "" && rawID != b.curThoughtRawID) {
					b.thoughtSeq++
					b.curThoughtRawID = rawID
					if rawID != "" {
						b.curThoughtID = fmt.Sprintf("%s-%d", rawID, b.thoughtSeq)
					} else {
						b.curThoughtID = fmt.Sprintf("th-%d-%d", b.turnSeq, b.thoughtSeq)
					}
				}
				tid = b.curThoughtID
			}
			b.stateMu.Unlock()
			if !skipLog {
				b.appendLog(acpLogEntry{Type: "thought_chunk", ID: tid, Text: u.Content.Text})
			}
		}

	case "usage_update":
		used, win, inTok, outTok := parseACPUsagePayload(params.Update)
		if used > 0 {
			b.stateMu.Lock()
			b.turnUsageSeen = true
			model := b.modelLabel
			b.stateMu.Unlock()
			if !skipLog {
				b.appendLog(acpLogEntry{
					Type:         "usage",
					Model:        model,
					Used:         used,
					Window:       win,
					InputTokens:  inTok,
					OutputTokens: outTok,
				})
			}
		}

	case "session_info_update":
		var u struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(params.Update, &u) == nil {
			if title := strings.TrimSpace(u.Title); title != "" {
				b.stateMu.Lock()
				changed := title != b.sessionTitle
				b.sessionTitle = title
				b.stateMu.Unlock()
				if changed {
					b.writePaneMeta()
				}
			}
		}

	case "tool_call", "tool_call_update":
		var u struct {
			ToolCallID string `json:"toolCallId"`
			Title      string `json:"title"`
			Kind       string `json:"kind"`
			Status     string `json:"status"`
			Locations  []struct {
				Path string `json:"path"`
			} `json:"locations"`
			RawInput  json.RawMessage `json:"rawInput"`
			RawOutput json.RawMessage `json:"rawOutput"`
			Content   json.RawMessage `json:"content"`
		}
		if json.Unmarshal(params.Update, &u) != nil {
			return
		}
		var locs []string
		for _, l := range u.Locations {
			if p := strings.TrimSpace(l.Path); p != "" {
				locs = append(locs, p)
			}
		}
		title := strings.TrimSpace(u.Title)
		input := formatACPToolInput(u.RawInput)
		output := b.extractACPToolOutput(u.RawOutput, u.Content)
		diff := extractACPToolDiff(u.Content)
		isErr := strings.EqualFold(u.Status, "failed") || strings.EqualFold(u.Status, "error")

		b.stateMu.Lock()
		prevTitle := b.toolTitles[u.ToolCallID]
		if title != "" && (!replaying || isPlanToolName(title)) {
			b.toolTitles[u.ToolCallID] = title
		}
		if !replaying {
			b.turnHadOutput = true
		}
		b.curMsgID = ""
		b.curThoughtID = ""
		b.curThoughtRawID = ""
		b.stateMu.Unlock()

		if !skipLog {
			b.appendLog(acpLogEntry{
				Type:      "tool",
				ID:        u.ToolCallID,
				Title:     title,
				Kind:      strings.TrimSpace(u.Kind),
				Status:    strings.TrimSpace(u.Status),
				Locations: locs,
				Input:     bridgeLogInput(orStr(title, prevTitle), u.RawInput, input),
				Output:    output,
				Diff:      diff,
				Error:     isErr,
			})
		}

		if !replaying {
			isPlaceholder := placeholder != "" && title == placeholder
			b.stateMu.Lock()
			hadStream := b.streamedText
			if input != "" {
				if b.toolInputs == nil {
					b.toolInputs = map[string]string{}
				}
				b.toolInputs[u.ToolCallID] = input
			}
			if hadStream {
				b.streamedText = false
			}
			canReportWorking := b.working && b.activePerm == nil
			b.stateMu.Unlock()

			if hadStream {
				b.printRaw("\n")
			}
			if title != "" && title != prevTitle && (!isPlaceholder || prevTitle == "") {
				if strings.EqualFold(u.Status, "completed") {
					suffix := ""
					if len(locs) > 0 {
						suffix = " (" + locs[0] + ")"
					}
					b.printf("\x1b[2m  ✓ %s%s\x1b[0m\n", title, suffix)
				} else if isErr {
					b.printf("\x1b[31m  ✗ %s\x1b[0m\n", title)
				} else {
					b.printf("\x1b[2m● %s\x1b[0m\n", title)
				}
				if !isPlaceholder && canReportWorking {
					b.reportAgent("working", title)
				}
			} else if strings.EqualFold(u.Status, "completed") {
				display := orStr(title, prevTitle)
				if display != "" && (placeholder == "" || display != placeholder) {
					suffix := ""
					if len(locs) > 0 {
						suffix = " (" + locs[0] + ")"
					}
					b.printf("\x1b[2m  ✓ %s%s\x1b[0m\n", display, suffix)
				}
			} else if isErr {
				display := orStr(title, prevTitle)
				b.printf("\x1b[31m  ✗ %s\x1b[0m\n", orStr(display, "tool failed"))
			}
		}
	}
}

type acpContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
	URI      string `json:"uri"`
}

func (b *acpBridge) saveACPImageToken(mimeType, b64Data string) string {
	mimeType = strings.ToLower(strings.TrimSpace(mimeType))
	if mimeType == "image/jpg" {
		mimeType = "image/jpeg"
	}
	b64Data = strings.TrimSpace(b64Data)
	if b64Data == "" || len(b64Data) > acpMaxInboundImageB64Bytes {
		return "[image]"
	}
	src := imageSource{Type: "base64", MediaType: mimeType, Data: b64Data}
	if b != nil && strings.TrimSpace(b.cfg.CalicoHome) != "" {
		dir := filepath.Join(b.cfg.CalicoHome, "images")
		prefix := "~/.calico/images/"
		if home, err := os.UserHomeDir(); err == nil && filepath.Clean(b.cfg.CalicoHome) != filepath.Clean(filepath.Join(home, ".calico")) {
			prefix = filepath.ToSlash(dir) + "/"
		}
		return imageTokenInDir(dir, prefix, src)
	}
	return imageToken(src)
}

func (b *acpBridge) renderACPContentBlock(c acpContentBlock) string {
	if strings.EqualFold(strings.TrimSpace(c.Type), "image") {
		if strings.TrimSpace(c.Data) != "" {
			return b.saveACPImageToken(c.MimeType, c.Data)
		}
		if uri := strings.TrimSpace(c.URI); uri != "" {
			return "[image:" + uri + "]"
		}
		return "[image]"
	}
	return c.Text
}

func (b *acpBridge) extractACPToolOutput(rawOutput, content json.RawMessage) string {
	if s := decodeACPValue(rawOutput); s != "" {
		return s
	}
	var blocks []struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		MimeType string          `json:"mimeType"`
		Data     string          `json:"data"`
		URI      string          `json:"uri"`
		Path     string          `json:"path"`
		Content  json.RawMessage `json:"content"`
	}
	if json.Unmarshal(content, &blocks) == nil {
		var parts []string
		for _, bl := range blocks {
			if strings.EqualFold(bl.Type, "image") {
				if tok := b.renderACPContentBlock(acpContentBlock{Type: bl.Type, MimeType: bl.MimeType, Data: bl.Data, URI: bl.URI}); tok != "" {
					parts = append(parts, tok)
				}
				continue
			}
			if bl.Text != "" {
				parts = append(parts, bl.Text)
				continue
			}
			if len(bl.Content) > 0 {
				var inner acpContentBlock
				if json.Unmarshal(bl.Content, &inner) == nil {
					if rendered := b.renderACPContentBlock(inner); rendered != "" {
						parts = append(parts, rendered)
						continue
					}
				}
				if s := decodeACPValue(bl.Content); s != "" {
					parts = append(parts, s)
					continue
				}
			}
			if bl.Type == "diff" && strings.TrimSpace(bl.Path) != "" {
				parts = append(parts, "diff "+strings.TrimSpace(bl.Path))
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

func extractACPToolOutput(rawOutput, content json.RawMessage) string {
	var zero *acpBridge
	return zero.extractACPToolOutput(rawOutput, content)
}

func extractACPToolDiff(content json.RawMessage) string {
	var blocks []struct {
		Type        string `json:"type"`
		Path        string `json:"path"`
		OldText     string `json:"oldText"`
		NewText     string `json:"newText"`
		Diff        string `json:"diff"`
		UnifiedDiff string `json:"unifiedDiff"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	for _, bl := range blocks {
		if bl.Type != "diff" {
			continue
		}
		if s := strings.TrimSpace(orStr(bl.UnifiedDiff, bl.Diff)); s != "" {
			return clip(s, maxDiff)
		}
		if bl.OldText != "" || bl.NewText != "" {
			if d, _ := buildUnifiedDiff(bl.OldText, bl.NewText, maxDiff); d != "" {
				return d
			}
		}
	}
	return ""
}

func decodeACPValue(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if json.Unmarshal(trimmed, &s) == nil {
		return s
	}
	return string(trimmed)
}

func isAskQuestionPerm(opts []acpPermOption) bool {
	for _, o := range opts {
		if o.OptionID == cursorAskQuestionSkipID {
			return true
		}
	}
	return false
}

func (b *acpBridge) handleServerRequest(f rpcFrame) {
	if f.Method != "session/request_permission" {
		_ = b.sendJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      f.ID,
			"error":   map[string]any{"code": -32601, "message": "method not supported: " + f.Method},
		})
		return
	}
	var p struct {
		SessionID string `json:"sessionId"`
		ToolCall  struct {
			ToolCallID string          `json:"toolCallId"`
			Title      string          `json:"title"`
			Kind       string          `json:"kind"`
			RawInput   json.RawMessage `json:"rawInput"`
			Content    json.RawMessage `json:"content"`
			Locations  []struct {
				Path string `json:"path"`
			} `json:"locations"`
		} `json:"toolCall"`
		Options []acpPermOption `json:"options"`
	}
	if json.Unmarshal(f.Params, &p) != nil {
		_ = b.sendJSON(map[string]any{
			"jsonrpc": "2.0",
			"id":      f.ID,
			"result":  map[string]any{"outcome": map[string]any{"outcome": "cancelled"}},
		})
		return
	}

	select {
	case <-b.done:
		b.sendPermOutcome(f.ID, "cancelled", "")
		return
	default:
	}
	isQuestion := isAskQuestionPerm(p.Options)

	// If bypass was enabled, approve tool permissions immediately without
	// blocking, but never auto-answer interactive model questions downgraded
	// from cursor/ask_question (marked with __ask_question_skip__).
	if b.cfg.Bypass && !isQuestion {
		if opt, ok := pickAllowOption(p.Options); ok {
			b.sendPermOutcome(f.ID, "selected", opt.OptionID)
			return
		}
	}

	if len(p.Options) == 0 {
		b.sendPermOutcome(f.ID, "cancelled", "")
		return
	}

	b.stateMu.Lock()
	cachedTitle := b.toolTitles[p.ToolCall.ToolCallID]
	cachedInput := b.toolInputs[p.ToolCall.ToolCallID]
	b.stateMu.Unlock()
	title := orStr(strings.TrimSpace(p.ToolCall.Title), orStr(cachedTitle, orStr(strings.TrimSpace(p.ToolCall.Kind), "Tool")))
	cmdSummary := orStr(formatACPToolInput(p.ToolCall.RawInput), cachedInput)
	if cmdSummary == "" {
		cmdSummary = strings.TrimSpace(extractACPToolOutput(nil, p.ToolCall.Content))
	}
	if cmdSummary == "" && len(p.ToolCall.Locations) > 0 {
		var locs []string
		for _, l := range p.ToolCall.Locations {
			if lp := strings.TrimSpace(l.Path); lp != "" {
				locs = append(locs, lp)
			}
		}
		cmdSummary = strings.Join(locs, ", ")
	}

	// Serialize interactive permission menus so concurrent requests queue
	// cleanly instead of overwriting activePerm or racing on permReply.
	b.permMu.Lock()
	defer b.permMu.Unlock()
	select {
	case <-b.done:
		b.sendPermOutcome(f.ID, "cancelled", "")
		return
	default:
	}

	// Drain any stale reply before waiting.
	drainBridgeReplies(b.permReply)

	b.stateMu.Lock()
	hadStream := b.streamedText
	b.streamedText = false
	b.stateMu.Unlock()
	if hadStream {
		b.printRaw("\n")
	}

	header := b.provider.DisplayName() + " 请求执行权限：" + title
	if isQuestion {
		header = b.provider.DisplayName() + " 提问：" + title
	}
	optLabels := make([]string, len(p.Options))
	for i, opt := range p.Options {
		optLabels[i] = orStr(strings.TrimSpace(opt.Name), opt.OptionID)
	}
	menuText, menuLines := renderBridgeMenu(header, cmdSummary, optLabels)

	b.stateMu.Lock()
	b.askSeq++
	req := &acpPermRequest{
		ID:         f.ID,
		Title:      title,
		Kind:       p.ToolCall.Kind,
		Command:    cmdSummary,
		IsQuestion: isQuestion,
		Options:    p.Options,
		Lines:      menuLines,
		Seq:        b.askSeq,
	}
	b.ask = &bridgeAsk{Seq: req.Seq, ID: decodeACPValue(f.ID), Header: header, Detail: cmdSummary, Options: optLabels}
	b.stateMu.Unlock()
	b.writePaneMeta() // before its menu shows: Calico reads it there

	b.stateMu.Lock()
	b.activePerm = req
	b.stateMu.Unlock()
	b.printRaw(menuText)
	if isQuestion {
		b.reportAgent("blocked", "Question: "+title)
	} else {
		b.reportAgent("blocked", "Permission required: "+title)
	}

	// A number of its options, y for its allow and n for its reject option.
	pick := func(choice string) (acpPermOption, bool) {
		if idx, ok := bridgeNumber(choice, len(p.Options)); ok {
			return p.Options[idx-1], true
		}
		switch {
		case strings.EqualFold(choice, "y") && !isQuestion:
			return pickAllowOption(p.Options)
		case strings.EqualFold(choice, "n"):
			return pickRejectOption(p.Options)
		}
		return acpPermOption{}, false
	}
	var choice, by string
	for ok := false; !ok; {
		select {
		case raw := <-b.permReply:
			choice, by, ok = bridgeReply(raw, req.Seq, func(c string) bool { _, ok := pick(c); return ok })
		case <-b.done:
			b.endAsk(req.Seq, "")
			b.sendPermOutcome(f.ID, "cancelled", "")
			return
		}
	}

	stillWorking := b.endAsk(req.Seq, by)

	// Erase the temporary approval menu so screenAsks() never false-triggers later.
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
		if opt, ok := pickRejectOption(p.Options); ok {
			b.printf("\x1b[33m[✗ 已拒绝: %s]\x1b[0m\n", title)
			reportResume("Permission rejected")
			b.sendPermOutcome(f.ID, "selected", opt.OptionID)
			return
		}
		b.printf("\x1b[33m[✗ 已取消: %s]\x1b[0m\n", title)
		reportResume("Permission cancelled")
		b.sendPermOutcome(f.ID, "cancelled", "")
		return
	}

	picked, _ := pick(choice) // bridgeReply took only one it has
	b.printf("\x1b[32m[✓ 已选择: %s · %s]\x1b[0m\n", orStr(picked.Name, picked.OptionID), title)
	reportResume("Continuing…")
	b.sendPermOutcome(f.ID, "selected", picked.OptionID)
}

func pickAllowOption(opts []acpPermOption) (acpPermOption, bool) {
	for _, o := range opts {
		if o.Kind == "allow_once" || o.Kind == "allow-once" || o.OptionID == "allow_once" || o.OptionID == "allow-once" {
			return o, true
		}
	}
	for _, o := range opts {
		if strings.HasPrefix(o.Kind, "allow") || strings.HasPrefix(o.OptionID, "allow") {
			return o, true
		}
	}
	return acpPermOption{}, false
}

func pickRejectOption(opts []acpPermOption) (acpPermOption, bool) {
	for _, o := range opts {
		if o.Kind == "reject_once" || o.Kind == "reject-once" || o.OptionID == "reject_once" || o.OptionID == "reject-once" {
			return o, true
		}
	}
	for _, o := range opts {
		if strings.HasPrefix(o.Kind, "reject") || strings.HasPrefix(o.OptionID, "reject") {
			return o, true
		}
	}
	return acpPermOption{}, false
}

func (b *acpBridge) sendPermOutcome(id json.RawMessage, outcome, optionID string) {
	out := map[string]any{"outcome": outcome}
	if optionID != "" {
		out["optionId"] = optionID
	}
	_ = b.sendJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  map[string]any{"outcome": out},
	})
}

// ---------------------------------------------------------------- prompt & input loops

func (b *acpBridge) promptLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case text, ok := <-b.promptQueue:
			if !ok || ctx.Err() != nil {
				return
			}
			b.executePrompt(ctx, text)
		}
	}
}

func (b *acpBridge) executePrompt(ctx context.Context, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	b.stateMu.Lock()
	sid := b.sessionID
	b.working = true
	b.streamedText = false
	b.turnHadOutput = false
	b.turnUsageSeen = false
	b.turnSeq++
	clear(b.toolTitles)
	clear(b.toolInputs)
	b.curMsgID = ""
	b.curThoughtID = ""
	b.curThoughtRawID = ""
	b.stateMu.Unlock()

	// Real-time session/prompt does not echo user_message_chunk, so bridge logs it.
	b.appendLog(acpLogEntry{Type: "user", Text: text})
	b.printf("\n\x1b[1m> %s\x1b[0m\n", clip(oneLine(text), bridgePromptPreviewBytes))
	b.reportAgent("working", "Thinking…")

	blocks := b.buildPromptBlocks(text)
	hasImages := len(blocks) > 1
	resRaw, err := b.callACP(ctx, "session/prompt", map[string]any{
		"sessionId": sid,
		"prompt":    blocks,
	})
	if err != nil && hasImages && ctx.Err() == nil && acpInternalError(err) {
		b.stateMu.Lock()
		hadOutput := b.turnHadOutput || b.streamedText || b.turnUsageSeen
		b.stateMu.Unlock()
		if !hadOutput && !b.cancelWD.armed() { // an Esc sent meanwhile ends the turn
			b.printf("\x1b[33m%s warning: multimodal prompt returned -32603 before output; retrying text-only once\x1b[0m\n", b.provider.LogPrefix())
			resRaw, err = b.callACP(ctx, "session/prompt", map[string]any{
				"sessionId": sid,
				"prompt":    []map[string]any{{"type": "text", "text": text}},
			})
		}
	}

	b.cancelWD.disarm()
	b.stateMu.Lock()
	hadStream := b.streamedText
	sawUsage := b.turnUsageSeen
	turnModel := b.modelLabel
	b.streamedText = false
	b.turnHadOutput = false
	b.working = false
	b.curMsgID = ""
	b.curThoughtID = ""
	b.curThoughtRawID = ""
	b.stateMu.Unlock()

	if err == nil && len(resRaw) > 0 && !sawUsage {
		if used, win, inTok, outTok := parseACPUsagePayload(resRaw); used > 0 {
			b.appendLog(acpLogEntry{
				Type:         "usage",
				Model:        turnModel,
				Used:         used,
				Window:       win,
				InputTokens:  inTok,
				OutputTokens: outTok,
			})
		}
	}

	if hadStream {
		b.printRaw("\n")
	}
	if err != nil {
		if ctx.Err() == nil {
			msg := err.Error()
			b.appendLog(acpLogEntry{Type: "error", Text: msg})
			b.printf("\x1b[31m⚠ Error: %s\x1b[0m\n", msg)
			b.appendLog(acpLogEntry{Type: "turn_end", Status: "error", Error: true})
		} else {
			b.appendLog(acpLogEntry{Type: "turn_end", Status: "canceled", Error: true})
		}
	} else {
		switch stopReason := parseACPStopReason(resRaw); stopReason {
		case "cancelled", "canceled":
			b.appendLog(acpLogEntry{Type: "turn_end", Status: "canceled", Error: true})
		case "refusal", "error", "failed":
			b.appendLog(acpLogEntry{Type: "turn_end", Status: stopReason, Error: true})
		default:
			b.appendLog(acpLogEntry{Type: "turn_end", Status: "done"})
		}
	}
	b.printRaw("\n❯ ")
	b.reportAgent("idle", "")
}

func parseACPStopReason(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var res struct {
		StopReason      string `json:"stopReason"`
		StopReasonSnake string `json:"stop_reason"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(firstNonEmpty(res.StopReason, res.StopReasonSnake)))
}

func (b *acpBridge) armCancelWatchdog(turnSeq int64, cancel context.CancelFunc) {
	b.cancelWD.arm(turnSeq, b.cancelTimeout, func(timeout time.Duration) {
		b.printf("\n\x1b[33m%s cancel timed out after %s; exiting bridge for clean restart\x1b[0m\n", b.provider.LogPrefix(), timeout.Round(time.Millisecond))
		cancel()
	})
}

func (b *acpBridge) sendCancelAsync(sid string) {
	b.requestWG.Add(1)
	go func() {
		defer b.requestWG.Done()
		b.notifyACP("session/cancel", map[string]any{"sessionId": sid})
	}()
}

func (b *acpBridge) inputLoop(ctx context.Context, cancel context.CancelFunc, ready chan<- struct{}) {
	evCh := make(chan bridgeInputEvent, 32)
	startBridgeInput(b.stdin, func() bool {
		b.stateMu.Lock()
		defer b.stateMu.Unlock()
		return b.activePerm != nil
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
				hasPerm := b.activePerm != nil
				working := b.working
				sid := b.sessionID
				turnSeq := b.turnSeq
				b.stateMu.Unlock()
				if hasPerm {
					select {
					case b.permReply <- "esc":
					default:
					}
				} else if working && sid != "" {
					b.armCancelWatchdog(turnSeq, cancel)
					b.sendCancelAsync(sid)
				} else if !working {
					b.reportAgent("idle", "")
				}
			case "ctrl_c":
				b.stateMu.Lock()
				hasPerm := b.activePerm != nil
				working := b.working
				sid := b.sessionID
				turnSeq := b.turnSeq
				prev := b.lastCtrlC
				b.lastCtrlC = time.Now()
				b.stateMu.Unlock()
				if hasPerm {
					select {
					case b.permReply <- "esc":
					default:
					}
				} else if working && time.Since(prev) > 2*time.Second && sid != "" {
					b.printf("\n\x1b[33m[Interrupting… press Ctrl-C again to exit]\x1b[0m\n")
					b.armCancelWatchdog(turnSeq, cancel)
					b.sendCancelAsync(sid)
				} else {
					cancel()
					return
				}
			case "eof":
				// In non-TTY test mode, wait briefly for queued prompts to finish before exiting.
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

func (b *acpBridge) appendLog(e acpLogEntry) {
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

func (b *acpBridge) printRaw(s string) {
	b.outMu.Lock()
	defer b.outMu.Unlock()
	_, _ = io.WriteString(b.stdout, s)
}

func (b *acpBridge) printf(format string, args ...any) {
	b.printRaw(fmt.Sprintf(format, args...))
}

func (b *acpBridge) resumeArgv() []string {
	b.stateMu.Lock()
	sid := b.sessionID
	b.stateMu.Unlock()
	return buildBridgeResumeArgv(b.provider.Kind(), b.provider.BypassFlag(), b.provider.SupportsEffort(), b.cfg, sid)
}

func (b *acpBridge) writePaneMeta() {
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
func (b *acpBridge) endAsk(seq int64, by string) (working bool) {
	b.stateMu.Lock()
	b.activePerm, b.ask, b.askEnd = nil, nil, &bridgeAskEnd{Seq: seq, By: by}
	working = b.working
	b.stateMu.Unlock()
	b.writePaneMeta()
	return working
}

func (b *acpBridge) reportAgent(state, msg string) {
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
			ok := b.working && b.activePerm == nil
			b.stateMu.Unlock()
			return ok
		}
	case "idle":
		allow = func() bool {
			b.stateMu.Lock()
			ok := !b.working && b.activePerm == nil
			b.stateMu.Unlock()
			return ok
		}
	}
	reportBridgeAgent(&b.reportMu, b.herdrSock, b.paneID, b.provider.Source(), b.provider.Kind(), state, msg, sid, lp, argv, &b.herdrSeq, allow)
}

func (b *acpBridge) reportSession() {
	b.stateMu.Lock()
	sid, lp := b.sessionID, b.logPath
	b.stateMu.Unlock()
	if sid == "" {
		return
	}
	// Persist local pane->session metadata so Calico resolves transcripts &
	// session IDs reliably even when herdr does not echo custom agent_session.
	b.writePaneMeta()
	reportBridgeSession(&b.reportMu, b.herdrSock, b.paneID, b.provider.Source(), b.provider.Kind(), sid, lp, b.resumeArgv(), &b.herdrSeq)
}

func (b *acpBridge) reportRelease() {
	reportBridgeRelease(&b.reportMu, b.herdrSock, b.paneID, b.provider.Source(), b.provider.Kind(), &b.herdrSeq)
}

// ACP capability objects are empty objects today; pointers distinguish
// advertising support ({}) from omitting it or returning null.
type acpAgentCapabilities struct {
	LoadSession        bool `json:"loadSession"`
	PromptCapabilities struct {
		Image           bool `json:"image"`
		Audio           bool `json:"audio"`
		EmbeddedContext bool `json:"embeddedContext"`
	} `json:"promptCapabilities"`
	SessionCapabilities struct {
		Resume *struct{} `json:"resume"`
		Close  *struct{} `json:"close"`
	} `json:"sessionCapabilities"`
}

var (
	acpPromptImgTokenRe    = regexp.MustCompile(`(?i)\[image:([^\[\]\r\n]+)\]`)
	acpPromptMdImgRe       = regexp.MustCompile(`!\[[^\]\r\n]*\]\(([^()\r\n]+)\)`)
	acpPromptQuoteAttRe    = regexp.MustCompile(`\[引用前文附件：([^\[\]\r\n]+)\]`)
	acpPromptBacktickImgRe = regexp.MustCompile("(?i)`((?:/|~/)[^`\\r\\n]+?\\.(?:png|jpe?g|gif|webp))`")
	// An attachment header: ending its line, or at a word's start with paths after it.
	acpPromptAttachLineRe = regexp.MustCompile(`(?i)(?:^|[\s，,；;（(])(?:附件\s*[：:]|attached\s+files?\s*:)\s*(\S.*)$|(?:附件\s*[：:]|attached\s+files?\s*:)\s*$`)
	acpPromptImgExtRe     = regexp.MustCompile(`(?i)\.(?:png|jpe?g|gif|webp)$`)
	acpSupportedImageMIME = map[string]bool{
		"image/png":  true,
		"image/jpeg": true,
		"image/gif":  true,
		"image/webp": true,
	}
)

func extractACPPromptImagePaths(text string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		p := strings.TrimSpace(raw)
		p = strings.Trim(p, "\"'<>`")
		if p == "" || seen[p] {
			return
		}
		low := strings.ToLower(p)
		if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "data:") {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, m := range acpPromptImgTokenRe.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 {
			add(m[1])
		}
	}
	for _, m := range acpPromptMdImgRe.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 {
			add(m[1])
		}
	}
	for _, m := range acpPromptQuoteAttRe.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 {
			for _, part := range strings.Split(m[1], ",") {
				add(part)
			}
		}
	}
	for _, m := range acpPromptBacktickImgRe.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 {
			add(m[1])
		}
	}
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	for i := 0; i < len(lines); i++ {
		m := acpPromptAttachLineRe.FindStringSubmatch(lines[i])
		if len(m) < 2 {
			continue
		}
		if inline := strings.TrimSpace(m[1]); inline != "" {
			for _, part := range strings.FieldsFunc(inline, func(r rune) bool {
				return r == ',' || r == '，' || r == '、'
			}) {
				cand := strings.TrimSpace(part)
				cand = strings.TrimRight(cand, "。；;）)")
				cand = strings.Trim(cand, "\"'<>`")
				if fields := strings.Fields(cand); len(fields) > 1 {
					first := strings.TrimRight(strings.Trim(fields[0], "\"'<>`"), "。；;）)")
					if (strings.HasPrefix(first, "/") || strings.HasPrefix(first, "~/")) && acpPromptImgExtRe.MatchString(first) {
						cand = first
					}
				}
				if strings.HasPrefix(cand, "/") || strings.HasPrefix(cand, "~/") {
					add(cand)
				}
			}
		}
		for j := i + 1; j < len(lines); j++ {
			trimmed := strings.TrimSpace(lines[j])
			if trimmed == "" {
				break
			}
			trimmed = strings.TrimPrefix(trimmed, "- ")
			trimmed = strings.TrimPrefix(trimmed, "• ")
			trimmed = strings.TrimSpace(trimmed)
			trimmed = strings.Trim(trimmed, "\"'<>`")
			if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "~/") {
				add(trimmed)
			} else {
				break
			}
		}
	}
	return out
}

func resolveACPLocalPath(raw, cwd, home, calicoHome string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "~/.calico/") && strings.TrimSpace(calicoHome) != "" {
		return filepath.Clean(filepath.Join(calicoHome, filepath.FromSlash(strings.TrimPrefix(p, "~/.calico/"))))
	}
	if strings.HasPrefix(p, "~/") {
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		if home == "" {
			return ""
		}
		return filepath.Clean(filepath.Join(home, filepath.FromSlash(p[2:])))
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	if cwd != "" {
		return filepath.Clean(filepath.Join(cwd, filepath.FromSlash(p)))
	}
	return ""
}

func buildPromptImageBlocks(text, cwd, home, calicoHome string) []map[string]any {
	paths := extractACPPromptImagePaths(text)
	if len(paths) == 0 {
		return nil
	}
	var images []map[string]any
	seenResolved := map[string]bool{}
	totalBytes := 0
	added := 0
	for _, raw := range paths {
		if added >= acpMaxPromptImages {
			break
		}
		resolved := resolveACPLocalPath(raw, cwd, home, calicoHome)
		if resolved == "" || seenResolved[resolved] {
			continue
		}
		seenResolved[resolved] = true
		fi, err := os.Stat(resolved)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > acpMaxPromptImageBytes {
			continue
		}
		if int64(totalBytes)+fi.Size() > acpMaxPromptImageTotalBytes {
			continue
		}
		data, err := os.ReadFile(resolved)
		if err != nil || len(data) == 0 || len(data) > acpMaxPromptImageBytes || totalBytes+len(data) > acpMaxPromptImageTotalBytes {
			continue
		}
		mimeType := http.DetectContentType(data)
		if !acpSupportedImageMIME[mimeType] {
			continue
		}
		totalBytes += len(data)
		added++
		images = append(images, map[string]any{
			"type":     "image",
			"mimeType": mimeType,
			"data":     base64.StdEncoding.EncodeToString(data),
		})
	}
	return images
}

func buildACPPromptBlocks(text, cwd, home, calicoHome string, supportsImage bool) []map[string]any {
	blocks := []map[string]any{
		{"type": "text", "text": text},
	}
	if !supportsImage {
		return blocks
	}
	return append(blocks, buildPromptImageBlocks(text, cwd, home, calicoHome)...)
}

func (b *acpBridge) buildPromptBlocks(text string) []map[string]any {
	home, _ := os.UserHomeDir()
	return buildACPPromptBlocks(text, b.cfg.Cwd, home, b.cfg.CalicoHome, b.caps.PromptCapabilities.Image)
}

type acpConfigChoice struct {
	Value string `json:"value"`
	Name  string `json:"name"`
	// ACP select choices may be grouped by provider rather than flat.
	Options []acpConfigChoice `json:"options"`
}

type acpConfigOption struct {
	ID           string            `json:"id"`
	Category     string            `json:"category"`
	CurrentValue string            `json:"currentValue"`
	Options      []acpConfigChoice `json:"options"`
}

func (o acpConfigOption) isModel() bool { return o.ID == "model" || o.Category == "model" }
func (o acpConfigOption) isEffort() bool {
	return o.ID == "effort" || o.ID == "thinking" || o.ID == "reasoning_effort" || o.Category == "thought_level"
}

func (o acpConfigOption) choices() []acpConfigChoice {
	var choices []acpConfigChoice
	for _, opt := range o.Options {
		if opt.Options != nil {
			choices = append(choices, opt.Options...)
		} else {
			choices = append(choices, opt)
		}
	}
	return choices
}

func acpModelTuple(value string) (provider, model string, ok bool) {
	var tuple []string
	if json.Unmarshal([]byte(value), &tuple) == nil && len(tuple) == 2 && tuple[0] != "" && tuple[1] != "" {
		return tuple[0], tuple[1], true
	}
	return "", "", false
}

func (o acpConfigOption) label(value string) string {
	for _, choice := range o.choices() {
		if choice.Value == value && choice.Name != "" {
			return choice.Name
		}
	}
	if o.isModel() {
		if provider, model, ok := acpModelTuple(value); ok {
			return provider + "/" + model
		}
	}
	return value
}

// Match the server's exact opaque value first, then its provider/model
// representation, then a short model ID (prefer the current provider if
// several providers advertise that ID). Legacy plain values pass through.
func resolveACPConfigValue(want string, opt acpConfigOption) string {
	choices := opt.choices()
	for _, choice := range choices {
		if choice.Value == want {
			return want
		}
	}
	if !opt.isModel() {
		return want
	}
	currentProvider, _, _ := acpModelTuple(opt.CurrentValue)
	shortMatch := ""
	ambiguous := false
	for _, choice := range choices {
		provider, model, ok := acpModelTuple(choice.Value)
		if !ok {
			continue
		}
		if provider+"/"+model == want {
			return choice.Value
		}
		if model == want {
			if provider == currentProvider {
				return choice.Value
			}
			if shortMatch != "" && shortMatch != choice.Value {
				ambiguous = true
			}
			shortMatch = choice.Value
		}
	}
	if !ambiguous && shortMatch != "" {
		return shortMatch
	}
	return want
}

func acpMethodMissing(err error) bool {
	var rpcErr *rpcError
	return errors.As(err, &rpcErr) && rpcErr.Code == -32601
}

func acpInternalError(err error) bool {
	var rpcErr *rpcError
	return errors.As(err, &rpcErr) && rpcErr.Code == -32603
}

func (b *acpBridge) setACPConfig(ctx context.Context, sid, id, value string) ([]acpConfigOption, error) {
	setCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	params := map[string]any{"sessionId": sid, "configId": id, "value": value}
	raw, err := b.callACP(setCtx, "session/set_config_option", params)
	if acpMethodMissing(err) {
		raw, err = b.callACP(setCtx, "session/config/set", params)
	}
	if err != nil {
		return nil, err
	}
	var result struct {
		ConfigOptions []acpConfigOption `json:"configOptions"`
	}
	_ = json.Unmarshal(raw, &result)
	return result.ConfigOptions, nil
}

func (b *acpBridge) warnConfigSetError(id, want string, err error) {
	if !acpMethodMissing(err) {
		b.printf("\x1b[33m%s warning: session/set_config_option %s=%s: %v\x1b[0m\n", b.provider.LogPrefix(), id, want, err)
	}
}
